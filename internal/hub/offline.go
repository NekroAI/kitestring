package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 空等下线（R-272、R-436）：单次待命时长由 Hub 全局设置按工具配置（R-419），空等下线时长按
// 「项目级覆盖 > 全局按工具默认（默认 4 小时）」分层配置，覆盖常驻身份、轻接入（lite）与无身份会话（DSH 除外）。
// 锁定在线（KeepOnlineActive，D-5932）仍豁免空等下线。
// 连续空等累计超过阈值后，在那次 ks wait 超时醒来时：
//   - 有身份会话（Member）：纸鸢叫它写交接（handoff_write）并下线，不再挂 ks wait，Stop hook 不拦；点名给它的消息照常入队，新会话 ks takeover <身份> 接任时转交。
//   - 轻接入 / 无身份会话：不再要求 handoff_write，提示停止挂 ks wait 并直接结束本轮下线；下线期间的消息照常入队，待下次激活时送达。
//
// 「连续空等」的起点记在 sessions.idle_wait_since：
//   - 挂上 ks wait 时没有起点就记下（一段空等开始）；
//   - ks wait 被要动手的事唤醒（delivered）、你在终端发消息时清除；
//   - 上一个 ks wait 还挂着就又挂了一个（被子任务交回等唤醒、干了活再挂）时从这次重新算；
//   - 手上有在跑的子任务时不算空等（主调度在等子任务交回）；
//   - 主调度名下还有别的活跃会话在做的进行中需求（没到待验收）时不算空等，不累计空等（R-447）。
// 只告知的消息（fyi、settings 等）不唤醒，也就不打断空等。

// idleSlack：判断累计空等是否到点时的余量。最后一次等待按剩余时长截短，醒来时差几秒也算到点。
const idleSlack = time.Minute

// trackIdleWait 按事件更新会话的空等起点；用户在终端重新发消息给空等下线的会话时清除下线标记恢复在线（R-436）。
// prev 是事件前的会话（可能为空），next 是事件后的。
func (h *Hub) trackIdleWait(ctx context.Context, prev *store.Session, next store.Session, ev protocol.Event) {
	if next.Background || next.Tool == protocol.ToolDSH || next.StoppedAt != nil || next.RetiredAt != nil {
		return
	}
	// 空等下线的会话收到用户主动发的新消息：解除下线状态、重推身份并清零空等起点（R-436）
	if ev.Name == "UserPromptSubmit" && ev.Source != protocol.SourceAuto && next.OfflineAt != nil {
		if changed, err := h.store.SetOffline(ctx, next.Key, nil); err != nil {
			h.log.Warn("清除会话空等下线状态失败", "err", err, "session", next.Key)
		} else if changed {
			if roles.Unique(next.Role) && next.ProjectID != "" {
				h.resolveResidentRoleAlert(ctx, next.ProjectID, next.Role)
			}
			h.pushRoles(ctx, next.DeviceID)
			h.sessionChanged(next.Key)
			h.broker.publish("sessions")
		}
		return
	}
	if next.OfflineAt != nil || next.KeepOnlineActive(ev.Time) {
		return
	}
	// 协作会话结束时，同步本项目主调度的空等起点（R-447）
	if ev.Name == "SessionEnd" && next.ProjectID != "" && next.Role != roles.PM {
		h.syncPMIdleWait(ctx, next.ProjectID, ev.Time)
		return
	}
	var err error
	switch {
	case ev.Name == protocol.EventWait && !h.idleOfflineEnabled(ctx, next.ProjectID):
		// 项目已关闭空等下线（R-475 / D-6559）：不累计空等，若此前已有起点则清零
		if next.IdleWaitSince != nil {
			err = h.store.ResetIdleWait(ctx, next.Key, time.Time{})
		}
	case ev.Name == protocol.EventWait && h.pmHasDelegatedInProgress(ctx, next):
		// 主调度名下还有别的会话在做的进行中需求：不累计空等，若此前已有起点则清零（R-447）
		if next.IdleWaitSince != nil {
			err = h.store.ResetIdleWait(ctx, next.Key, time.Time{})
		}
	case ev.Name == protocol.EventWait && prev != nil && prev.Parked:
		err = h.store.ResetIdleWait(ctx, next.Key, ev.Time) // 上一个等待没结束就又挂上：中间被别的事唤醒干过活
	case ev.Name == protocol.EventWait:
		err = h.store.MarkIdleWait(ctx, next.Key, ev.Time)
	case ev.Name == protocol.EventWaitEnd && ev.Reason == "delivered",
		ev.Name == "UserPromptSubmit" && ev.Source != protocol.SourceAuto:
		err = h.store.ResetIdleWait(ctx, next.Key, time.Time{})
	}
	if err != nil {
		h.log.Warn("记录空等起点失败", "err", err, "session", next.Key)
	}
}

// idleOfflineEnabled 返回项目是否启用空等下线（R-475 / D-6559）；无项目归属或读取失败默认开启。
func (h *Hub) idleOfflineEnabled(ctx context.Context, projectID string) bool {
	if projectID == "" {
		return true
	}
	if p, err := h.store.GetProject(ctx, projectID); err == nil {
		return p.IdleOfflineEnabled
	}
	return true
}

// idleState 算出会话现在的累计空等时长和下线时长；不适用（后台任务、DSH、已下线/停下/退场、锁定在线、项目关闭空等下线、有在跑的子任务、主调度名下有别的会话在做进行中需求）时 ok 为假。
func (h *Hub) idleState(ctx context.Context, x store.Session, now time.Time) (idle, limit time.Duration, ok bool) {
	if x.Background || x.Tool == protocol.ToolDSH || x.OfflineAt != nil || x.StoppedAt != nil || x.RetiredAt != nil || x.KeepOnlineActive(now) {
		return 0, 0, false
	}
	if !h.idleOfflineEnabled(ctx, x.ProjectID) {
		return 0, 0, false
	}
	limit = h.idleOfflineFor(ctx, x.Tool, x.ProjectID)
	if len(liveAgents(x)) > 0 {
		return 0, limit, false
	}
	if h.pmHasDelegatedInProgress(ctx, x) {
		return 0, limit, false
	}
	if x.IdleWaitSince != nil {
		idle = max(now.Sub(*x.IdleWaitSince), 0)
	}
	return idle, limit, true
}

// pmHasDelegatedInProgress 判断主调度名下是否还有别的活跃会话在做的进行中需求（R-447）：
// 仅对主调度生效；只认本项目 status = in_progress（不含待验收 / 已完成 / 已搁置 / 受阻）且有除主调度外的
// 活跃会话在处理的需求。主助理 / 顾问 / 评审仅因创建或放行而关联的不算，除非被显式指派（KindAssign）。
func (h *Hub) pmHasDelegatedInProgress(ctx context.Context, x store.Session) bool {
	if x.Role != roles.PM || x.ProjectID == "" {
		return false
	}
	reqs, err := h.store.ListRequirements(ctx, x.ProjectID, []string{store.ReqInProgress})
	if err != nil || len(reqs) == 0 {
		return false
	}
	keySet := map[string]bool{}
	var otherKeys []string
	for _, r := range reqs {
		for _, sk := range r.Sessions {
			if sk == "" || sk == x.Key || keySet[sk] {
				continue
			}
			keySet[sk] = true
			otherKeys = append(otherKeys, sk)
		}
	}
	if len(otherKeys) == 0 {
		return false
	}
	sessions, err := h.store.GetSessions(ctx, otherKeys)
	if err != nil {
		return false
	}
	for _, r := range reqs {
		var judging []string
		for _, sk := range r.Sessions {
			if sk == "" || sk == x.Key {
				continue
			}
			s := sessions[sk]
			if s == nil || !presenceOnline(*s) {
				continue
			}
			switch s.Role {
			case roles.Dev, roles.Lite, "":
				return true
			case roles.Aide, roles.Advisor, roles.Reviewer:
				judging = append(judging, sk)
			}
		}
		if len(judging) > 0 {
			full, err := h.store.GetRequirement(ctx, r.ID)
			if err != nil {
				continue
			}
			for _, d := range full.Feedback { // 时间倒序，看最近一次显式指派
				if d.Kind == store.KindAssign {
					for _, sk := range judging {
						if d.SessionKey == sk {
							return true
						}
					}
					break
				}
			}
		}
	}
	return false
}

// syncPMIdleWait 在需求进入/离开进行中或协作会话状态变化时，同步本项目主调度的空等起点（R-447）：
//   - 还有别的活跃会话在做的进行中需求时，清除主调度空等起点（不累计空等）；
//   - 这些需求都交回、搁置或不再有活跃会话处理后，若主调度正挂着 ks wait 且尚未开始计时，照常开始累计。
func (h *Hub) syncPMIdleWait(ctx context.Context, projectID string, now time.Time) {
	if projectID == "" {
		return
	}
	pmKey := h.liveRole(ctx, projectID, roles.PM)
	if pmKey == "" {
		return
	}
	pm, err := h.store.GetSession(ctx, pmKey)
	if err != nil || pm.Background || pm.Tool == protocol.ToolDSH || pm.OfflineAt != nil || pm.StoppedAt != nil || pm.RetiredAt != nil || pm.KeepOnlineActive(now) {
		return
	}
	if !h.idleOfflineEnabled(ctx, projectID) {
		if pm.IdleWaitSince != nil {
			if err := h.store.ResetIdleWait(ctx, pm.Key, time.Time{}); err != nil {
				h.log.Warn("清除主调度空等起点失败", "err", err, "session", pm.Key)
			}
		}
		return
	}
	if h.pmHasDelegatedInProgress(ctx, pm) {
		if pm.IdleWaitSince != nil {
			if err := h.store.ResetIdleWait(ctx, pm.Key, time.Time{}); err != nil {
				h.log.Warn("清除主调度空等起点失败", "err", err, "session", pm.Key)
			}
		}
		return
	}
	if pm.Parked && pm.IdleWaitSince == nil && len(liveAgents(pm)) == 0 {
		if err := h.store.MarkIdleWait(ctx, pm.Key, now); err != nil {
			h.log.Warn("恢复主调度空等起点失败", "err", err, "session", pm.Key)
		}
	}
}

// goOffline 记下会话空等下线：身份不再下发给 daemon（Stop hook 不拦），有身份会话同时告诉另一位常驻成员一声（只告知）。
func (h *Hub) goOffline(ctx context.Context, x store.Session, idle time.Duration, now time.Time) {
	changed, err := h.store.SetOffline(ctx, x.Key, &now)
	if err != nil {
		h.log.Warn("记录空等下线失败", "err", err, "session", x.Key)
		return
	}
	if !changed {
		return
	}
	h.log.Info("会话空等到时，自动下线", "session", x.Key, "role", x.Role, "tool", x.Tool, "idle", idle.String())
	h.pushRoles(ctx, x.DeviceID)
	h.sessionChanged(x.Key)
	h.broker.publish("sessions")
	if x.ProjectID != "" && x.Role != roles.PM {
		h.syncPMIdleWait(ctx, x.ProjectID, now)
	}
	// 只告知另一位常驻成员及本项目其他在线会话（R-319）；轻接入 / 无身份不发团队动态
	if roles.Member(x.Role) && x.ProjectID != "" {
		to := h.liveRoleExcept(ctx, x.ProjectID, roles.PM, x.Key)
		if x.Role == roles.PM {
			to = h.liveRoleExcept(ctx, x.ProjectID, roles.Aide, x.Key)
		}
		var text string
		if roles.Unique(x.Role) {
			text = fmt.Sprintf("%s%s 已连续待命 %s，按项目设置写交接后下线。点名给这个会话的消息照常排队，用户开新会话（%s）接任时转给新会话。", roles.Name(x.Role), sessionName(x), humanMinutes(idle), takeoverCmd(x.Role))
		} else {
			text = fmt.Sprintf("%s%s 已连续待命 %s，按项目设置自动下线。名下若有进行中需求，由主调度核对并重新指派。", roles.Name(x.Role), sessionName(x), humanMinutes(idle))
		}
		h.announcePresence(ctx, x, x.Role, presenceDown, text, []string{to}, nil)
	}
	// R-687：纸鸢托管会话空等下线必须真正关闭进程，不留僵尸占用并发名额
	if isManagedSession(x) && x.State != store.StateEnded && x.State != store.StateLost {
		if x.AvailabilityAt(now) != store.AvailBusy && len(liveAgents(x)) == 0 {
			reason := fmt.Sprintf("连续待命 %s 空等下线，自动关闭托管会话", humanMinutes(idle))
			if closed, _ := h.silentCloseManagedSession(ctx, x, reason, now); !closed {
				_ = h.store.SetKillAfterStop(ctx, x.Key, true, false, false)
			}
		} else {
			_ = h.store.SetKillAfterStop(ctx, x.Key, true, false, false)
		}
	}
}

// offlineHint：叫会话下线的指示（ks wait 超时醒来时输出）。
// 唯一身份（主调度 / 主助理）要求先 handoff_write 写交接再下线；开发等非唯一身份下线不再等新会话按身份接任，由主调度重新指派（R-624）；
// 轻接入 / 无身份会话禁止调用 handoff_write，直接提示停挂 ks wait 结束本轮（R-436）。
func offlineHint(role string, idle time.Duration) string {
	if !roles.Member(role) {
		return fmt.Sprintf("[Kitestring] 你已连续空等 %s（期间没有要动手的事，用户也没发消息），已达到空等下线时长。请停止挂 ks wait，用一两句话收尾后直接结束本轮下线；结束时纸鸢不会再拦你。\n"+
			"下线期间发给你的消息会照常入队保留，待下次激活时送达。\n", humanMinutes(idle))
	}
	if !roles.Unique(role) {
		return fmt.Sprintf("[Kitestring] 你已连续空等 %s（期间没有要动手的事，用户也没发消息），按设置自动下线。请停止挂 ks wait，用一两句话说明已下线后直接结束本轮；结束时纸鸢不会再拦你。\n"+
			"名下若有未完成的进行中需求，请在需求留言写清进展，由主调度核对并重新指派。\n", humanMinutes(idle))
	}
	pm := ""
	if role == roles.PM {
		pm = "（子任务都交完了才能写；还有在跑的就等它们交回）"
	}
	return fmt.Sprintf("[Kitestring] 你已连续空等 %s（期间没有要动手的事，用户也没发消息），按设置交接下线——再续等，每次醒来都要重写一遍上下文缓存。请按顺序做：\n"+
		"1）用 handoff_write 写交接%s，只写纸鸢里没有的三栏，几行即可：doing 做到一半的事、agreements 口头约定、caveats 注意事项；没有 handoff_write 工具时用命令 ks handoff --doing … --caveats …；\n"+
		"2）用一两句话说明已交接下线，然后结束本轮。不要再运行 ks wait；结束时纸鸢不会再拦你。\n"+
		"下线后点名给你的消息照常入队；用户回来后在项目目录运行 %s 开新会话接任，交接、接手概览和积压的消息都会交给新会话。\n", humanMinutes(idle), pm, takeoverCmd(role))
}

// offlineDoneHint：已经下线的会话又运行 ks wait 时的提示。
func offlineDoneHint(role string, handed bool) string {
	if !roles.Member(role) {
		return "[Kitestring] 你已空等下线，不要再挂 ks wait：用一两句话收尾后直接结束本轮。下线期间的消息会入队保留，待下次激活时送达。\n"
	}
	if !roles.Unique(role) {
		return "[Kitestring] 你已空等下线，不要再挂 ks wait：用一两句话说明后直接结束本轮。名下若有未完成的进行中需求，由主调度核对并重新指派。\n"
	}
	if handed {
		return "[Kitestring] 你已交接下线，不要再挂 ks wait：用一两句话收尾后结束本轮。用户回来后会运行 " + takeoverCmd(role) + " 开新会话接任。\n"
	}
	return "[Kitestring] 你已空等下线，还没写交接：先用 handoff_write 写交接（doing / agreements / caveats 三栏），再用一两句话收尾、结束本轮；不要再挂 ks wait。用户回来后会运行 " + takeoverCmd(role) + " 开新会话接任。\n"
}

// handedOff：会话有没有写好、还没被接任的交接。
func (h *Hub) handedOff(ctx context.Context, x store.Session) bool {
	list, err := h.store.HandoffsOf(ctx, x.Key)
	if err != nil {
		return false
	}
	for _, hd := range list {
		if hd.FromSession == x.Key && hd.Role == x.Role && hd.Status == store.HandoffWritten {
			return true
		}
	}
	return false
}

// takeOverOffline：新会话 to 接任时，把下线会话 from 积压的点名消息和它提的未答决策转给 to（R-272）。返回转了几条。
func (h *Hub) takeOverOffline(ctx context.Context, from store.Session, to store.Session) int {
	if from.OfflineAt == nil && from.StoppedAt == nil { // 空等下线（R-272）或停下（R-291）
		return 0
	}
	n, err := h.store.MoveUndelivered(ctx, from.Key, to.Key)
	if err != nil {
		h.log.Warn("转交下线会话积压的消息失败", "err", err)
	}
	if dup, err := h.store.CloseDupBroadcasts(ctx, to.Key); err != nil { // 接任前已作为在线会话收到过的同一条广播不再重复送（R-319）
		h.log.Warn("关闭重复的广播失败", "err", err)
	} else {
		n = max(n-dup, 0)
	}
	if _, err := h.store.SetOffline(ctx, from.Key, nil); err != nil {
		h.log.Warn("清除下线标记失败", "err", err)
	}
	if n > 0 {
		h.pushDecisions(ctx, to.DeviceID)
		if from.DeviceID != "" && from.DeviceID != to.DeviceID {
			h.pushDecisions(ctx, from.DeviceID)
		}
		h.broker.publish("decisions")
	}
	return n
}

// offlineBacklogNote：接任时附在身份提示词后的一句——积压的消息已转过来。
func offlineBacklogNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("\n[Kitestring] 上一任下线期间积压的 %d 条点名消息（团队消息、答复、指派等）和它提的未答决策已转给你，稍后随下一条消息或 ks wait 送达。\n", n)
}
