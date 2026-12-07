package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// highCtxReclaimDelay：高上下文托管开发空闲满该时长后，由后台服务静默回收释放并发名额（R-687）。
const highCtxReclaimDelay = 5 * time.Minute

// 待命超时的开发会话（R-229、R-687）：开发挂着 ks wait 待命超过项目设置的时长（默认 30 分钟）、手上没有排给它的需求
// （待开始 / 进行中 / 受阻）时：
//   - 纸鸢开启的托管开发会话（auto_started = 1 的 agy / codex），若项目开启 dev_idle_auto_stop（默认开启）且未锁定在线，
//     由后台服务直接静默结束进程（不唤醒、0 token），写系统结束记录并 --fyi 告知主调度；
//   - 终端手动开启的开发会话，或关闭 dev_idle_auto_stop / 锁定在线时，保持原状：标「待命超时」并通知主调度，不再送订阅事件。
//   - 另外，高上下文（≥ 对应 Harness 的 advise 阈值）且空闲满 5 分钟、无在手需求、未锁定在线的托管开发，也由后台服务静默回收。

// devIdleWatch 每分钟查一次待命超时与可自动回收的托管开发会话。
func (h *Hub) devIdleWatch(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.devIdleSweep(ctx, time.Now())
		}
	}
}

// hasWork：会话手上有没有排给它的需求（待开始 / 进行中 / 受阻）。待验收的不算：开发那边已经交了，退回会由主调度重新派。
func hasWork(x store.Session) bool {
	for _, r := range x.Requirements {
		switch r.Status {
		case store.ReqReady, store.ReqInProgress, store.ReqBlocked:
			return true
		}
	}
	return false
}

// idleStartTime 计算会话进入当前非运行空闲/待命状态的起点。
func idleStartTime(x store.Session) time.Time {
	since := x.StateSince
	if x.Parked && x.IdleWaitSince != nil && (since.IsZero() || x.IdleWaitSince.Before(since)) {
		since = *x.IdleWaitSince
	}
	if since.IsZero() {
		since = x.LastActiveAt
	}
	return since
}

// formatTokenCount 将 token 数格式化为简洁读数（如 300000 → 300k）。
func formatTokenCount(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// DevIdleSweep 供测试按指定时间跑一次待命超时与托管回收巡查。
func (h *Hub) DevIdleSweep(ctx context.Context, now time.Time) { h.devIdleSweep(ctx, now) }

// DevReclaimSweep 供测试按指定时间跑一次高上下文空闲托管开发与僵尸托管会话回收巡查（R-687）。
func (h *Hub) DevReclaimSweep(ctx context.Context, now time.Time) {
	h.devReclaimSweepWithSkip(ctx, now, nil)
}

// devIdleSweep：检查开发待命超时（托管开发默认静默关闭，终端或关开关时标 idle_at 通知主调度），随后执行高上下文与僵尸托管回收。
func (h *Hub) devIdleSweep(ctx context.Context, now time.Time) {
	list, err := h.store.ListSessions(ctx, 48*time.Hour, false)
	if err != nil {
		h.log.Warn("查待命开发会话失败", "err", err)
		return
	}
	type devIdleCfg struct {
		enabled  bool
		autoStop bool
		limit    time.Duration
	}
	cfgs := map[string]devIdleCfg{}
	getCfg := func(pid string) devIdleCfg {
		if c, ok := cfgs[pid]; ok {
			return c
		}
		c := devIdleCfg{enabled: true, autoStop: true, limit: store.DevIdleDefault}
		if p, err := h.store.GetProject(ctx, pid); err == nil {
			c.enabled = p.DevIdleEnabled
			c.autoStop = p.DevIdleAutoStop
			c.limit = p.DevIdleLimit()
		}
		cfgs[pid] = c
		return c
	}
	closedKeys := map[string]bool{}
	for _, x := range list {
		if x.Role != roles.Dev || x.ProjectID == "" || x.DoneAt != nil || x.State == store.StateEnded || x.State == store.StateLost {
			continue
		}
		cfg := getCfg(x.ProjectID)
		if !cfg.enabled {
			if x.IdleAt != nil {
				h.clearIdle(ctx, x.Key)
			}
			continue
		}
		if hasWork(x) {
			h.clearIdle(ctx, x.Key)
			continue
		}
		if x.State != store.StateParked {
			continue
		}
		if now.Sub(x.StateSince) < cfg.limit {
			continue
		}
		// R-687：纸鸢托管开发在待命超时且开启自动结束时，直接静默关闭进程释放并发名额
		if isManagedSession(x) && cfg.autoStop && !x.KeepOnlineActive(now) && x.AvailabilityAt(now) != store.AvailBusy && len(liveAgents(x)) == 0 {
			reason := fmt.Sprintf("待命超时（已待命 %s，无指派需求），自动结束释放并发名额", humanMinutes(now.Sub(x.StateSince)))
			if closed, _ := h.silentCloseManagedSession(ctx, x, reason, now); closed {
				closedKeys[x.Key] = true
				if pm := h.projectPM(ctx, x.ProjectID); pm != "" {
					text := fmt.Sprintf("开发 %s 已待命 %s 且无指派需求，已自动静默结束并释放并发名额。", sessionName(x), humanMinutes(now.Sub(x.StateSince)))
					if _, err := h.tellQuiet(ctx, pm, x.ProjectID, "", text); err != nil {
						h.log.Warn("通知主调度自动结束待命超时开发失败", "err", err)
					}
				}
				continue
			}
		}
		if x.IdleAt != nil {
			continue
		}
		if err := h.store.SetIdle(ctx, x.Key, now); err != nil {
			h.log.Warn("记下开发待命超时失败", "err", err)
			continue
		}
		h.sessionChanged(x.Key)
		if pm := h.projectPM(ctx, x.ProjectID); pm != "" {
			text := fmt.Sprintf("开发 %s 已待命 %s，没有指派的需求。纸鸢之后不再给这个会话送订阅事件（点名的消息、指派照常送到），泳道上标了「待命超时」。"+
				"近期没有要指派的需求，就请用户在这个会话的终端里结束；有新需求照常 req_assign，指派后自动恢复。", sessionName(x), humanMinutes(now.Sub(x.StateSince)))
			if _, err := h.tellQuiet(ctx, pm, x.ProjectID, "", text); err != nil {
				h.log.Warn("通知主调度开发待命超时失败", "err", err)
			}
		}
	}
	h.devReclaimSweepWithSkip(ctx, now, closedKeys)
}

// devReclaimSweepWithSkip 静默回收高上下文且空闲满 5 分钟的托管开发会话，并清理已下线/已交接/已预约结束但仍残留的托管会话（R-687）。
func (h *Hub) devReclaimSweepWithSkip(ctx context.Context, now time.Time, skip map[string]bool) {
	list, err := h.store.ListSessions(ctx, 48*time.Hour, false)
	if err != nil {
		h.log.Warn("查可回收托管会话失败", "err", err)
		return
	}
	settings, _ := h.Settings(ctx)
	for _, x := range list {
		if skip[x.Key] || !isManagedSession(x) || x.DoneAt != nil || x.State == store.StateEnded || x.State == store.StateLost {
			continue
		}
		if x.KeepOnlineActive(now) || x.AvailabilityAt(now) == store.AvailBusy || len(liveAgents(x)) > 0 {
			continue
		}
		// 1. 兜底清理已下线、已交接、已预约结束后残留的非运行托管会话
		if x.OfflineAt != nil || x.RetiredAt != nil || x.KillAfterStop {
			if x.StoppedAt != nil {
				if pending, perr := h.store.StopNoticePending(ctx, x.Key); perr != nil || pending {
					continue
				}
			}
			reason := "已预约结束后残留的托管会话，自动关闭释放并发名额"
			if x.OfflineAt != nil {
				reason = "已下线托管会话残留，自动关闭释放并发名额"
			} else if x.RetiredAt != nil {
				reason = "已交接托管会话残留，自动关闭释放并发名额"
			}
			_, _ = h.silentCloseManagedSession(ctx, x, reason, now)
			continue
		}
		// 2. 兜底清理历史遗留的无身份且长时间无活动的托管会话（非待命态、无需求、超项目空等下线时长）
		if x.Role == "" && !hasWork(x) && x.State != store.StateParked && h.idleOfflineEnabled(ctx, x.ProjectID) {
			since := idleStartTime(x)
			if !since.IsZero() && now.Sub(since) >= h.idleOfflineFor(ctx, x.Tool, x.ProjectID) {
				_, _ = h.silentCloseManagedSession(ctx, x, "无身份托管会话长时间无活动，自动关闭释放并发名额", now)
				continue
			}
		}
		// 3. 高上下文（≥ advise）且无在手需求的托管开发，空闲满 5 分钟自动静默回收
		if x.Role != roles.Dev || x.ProjectID == "" {
			continue
		}
		advise := settings.contextRelayFor(x.Tool).Advise
		if advise <= 0 || x.ContextTokens < advise {
			continue
		}
		if hasWork(x) {
			continue
		}
		since := idleStartTime(x)
		if since.IsZero() || now.Sub(since) < highCtxReclaimDelay {
			continue
		}
		idleDur := now.Sub(since)
		reason := fmt.Sprintf("高上下文（%s ≥ %s）且空闲满 %s，自动回收释放并发名额", formatTokenCount(x.ContextTokens), formatTokenCount(advise), humanMinutes(idleDur))
		if closed, _ := h.silentCloseManagedSession(ctx, x, reason, now); closed {
			if pm := h.projectPM(ctx, x.ProjectID); pm != "" {
				text := fmt.Sprintf("开发 %s 上下文已达 %s（≥ %s）且空闲 %s，无进行中需求，已自动静默结束并释放并发名额。", sessionName(x), formatTokenCount(x.ContextTokens), formatTokenCount(advise), humanMinutes(idleDur))
				if _, err := h.tellQuiet(ctx, pm, x.ProjectID, "", text); err != nil {
					h.log.Warn("通知主调度高上下文托管开发已自动回收失败", "err", err)
				}
			}
		}
	}
}

// clearIdle 清除会话的待命超时（R-229）：指派、点名给它的消息、你在终端给它发消息、它重新声明身份时。
func (h *Hub) clearIdle(ctx context.Context, key string) {
	if key == "" {
		return
	}
	if was, err := h.store.ClearIdle(ctx, key); err == nil && was {
		h.sessionChanged(key)
	}
}

// humanMinutes：45m → 45 分钟，90m → 1 小时 30 分钟。
func humanMinutes(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	if m < 60 {
		return fmt.Sprintf("%d 分钟", max(m, 1))
	}
	if m%60 == 0 {
		return fmt.Sprintf("%d 小时", m/60)
	}
	return fmt.Sprintf("%d 小时 %d 分钟", m/60, m%60)
}
