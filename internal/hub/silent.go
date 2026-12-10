package hub

import (
	"context"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 运行中无活动（R-714 / D-14254）：会话状态全靠事件推导，漏掉一轮结束的 Stop 时会长期显示运行中。
// 纸鸢巡查显示运行中的会话（有项目、不是桌面应用的后台任务），连续 20 分钟没有任何事件（后台服务定时上报的后台命令全集不算）即：
//   - 在会话上记 stuck_kind = silent、stuck_at = 最后一个事件的时间，网页标「无活动」；只标出，不改会话状态；
//   - 担任身份的会话（轻接入、无身份的只标出，D-14348）告知（只告知，不唤醒）项目的在线主调度；没有在线主调度时告知主助理；都不在时进用户「待处理」并推送。被标的会话自己不算；
//   - 最后一个事件是还没结束的工具调用（只有 PreToolUse）时，提醒里写正在运行什么、已运行多久，便于分辨长命令和异常；
//   - 同一次只提醒一次；一有新事件就清掉标记、告警和还没送达的提醒，之后再出现算新的一次。
// 阈值固定 20 分钟，不设设置项（用户改定：长命令期间也没有事件，10 分钟分不清）。
// 进程是否还在：纸鸢托管的会话进程退出时后台服务会补发会话结束，会话不会停在运行中，因此不另查进程。

var silentAfter = 20 * time.Minute

const (
	silentQ      = "会话运行中无活动"
	silentClosed = "会话已有新活动，提醒不再送"
)

func silentAlertKey(sessionKey string) string { return "silent:" + sessionKey }

// silentWatched：会话是否由这里盯（显示运行中、有项目、不是后台任务）。
func silentWatched(x store.Session) bool {
	return x.State == store.StateRunning && !x.Background && x.ProjectID != ""
}

// silentOf 判断会话此刻是否运行中无活动；是时返回无活动的起点（最后一个事件的时间）和最后一个事件。
func (h *Hub) silentOf(ctx context.Context, x store.Session, now time.Time) (bool, time.Time, *protocol.Event) {
	if !silentWatched(x) || now.Sub(x.LastActiveAt) < silentAfter {
		return false, time.Time{}, nil
	}
	since := x.LastActiveAt
	var last *protocol.Event
	// 中途回答等不改活跃时间的事件也算活动：以事件记录里最后一条为准（只查已超过阈值的少数会话）
	if evs, err := h.store.SessionEvents(ctx, x.Key, 1); err == nil && len(evs) > 0 {
		last = &evs[0]
		if last.Time.After(since) {
			since = last.Time
		}
	}
	if now.Sub(since) < silentAfter {
		return false, time.Time{}, nil
	}
	return true, since, last
}

// runningTool：最后一个事件是还没结束的工具调用时返回它的简述和开始时间。
func runningTool(last *protocol.Event) (string, time.Time, bool) {
	if last == nil || last.Name != "PreToolUse" {
		return "", time.Time{}, false
	}
	return toolLabel(last.ToolName, last.ToolBrief), last.Time, true
}

// silentSweep 巡查运行中无活动的会话，由 stuckSweep 持锁调用；返回是否有变化。
func (h *Hub) silentSweep(ctx context.Context, now time.Time, live []store.Session) bool {
	changed := false
	var names map[string]string
	for _, x := range live {
		if x.StuckKind != "" && x.StuckKind != store.StuckSilent {
			continue
		}
		silent, since, last := h.silentOf(ctx, x, now)
		if !silent {
			if x.StuckKind == store.StuckSilent && h.silentRecover(ctx, x) {
				changed = true
			}
			continue
		}
		if x.StuckKind == store.StuckSilent && x.StuckAt != nil && !since.After(*x.StuckAt) {
			continue // 同一次已提醒过
		}
		if x.StuckKind == store.StuckSilent {
			h.silentRecover(ctx, x) // 中间有过活动：上一次作废，算新的一次
		}
		if err := h.store.SetSessionStuck(ctx, x.Key, store.StuckSilent, since); err != nil {
			h.log.Warn("记下会话运行中无活动失败", "err", err, "session", x.Key)
			continue
		}
		changed = true
		if names == nil {
			names = map[string]string{}
			if projs, err := h.store.ListProjects(ctx); err == nil {
				for _, p := range projs {
					names[p.ID] = p.Name
				}
			}
		}
		h.silentNotify(ctx, x, since, last, names[x.ProjectID], now)
	}
	return changed
}

// silentRecover 清掉运行中无活动的标记、消掉告警与推送、关掉还没送达的提醒；原本有记录时返回 true。
func (h *Hub) silentRecover(ctx context.Context, x store.Session) bool {
	cleared := false
	if x.StuckKind == store.StuckSilent {
		ok, err := h.store.ClearSessionStuck(ctx, x.Key)
		if err != nil {
			h.log.Warn("清除会话运行中无活动标记失败", "err", err, "session", x.Key)
		}
		cleared = ok
	}
	key := silentAlertKey(x.Key)
	if prev, err := h.store.GetActiveAlertByKey(ctx, key); err == nil {
		if ok, _ := h.store.ResolveAlertByKey(ctx, key, time.Now()); ok {
			cleared = true
			if prev.NotifiedAt != nil {
				h.dismissPush(prev.ProjectID, notify.EventProgressBlocked, pushTagAlert(prev.ID))
			}
		}
	}
	if list, err := h.store.ListDecisionsKind(ctx, []string{store.DecAnswered}, 1000, store.KindTell); err == nil {
		for _, d := range list {
			if d.Question != silentQ || d.AboutKey != x.Key {
				continue
			}
			if c, err := h.store.CloseDecision(ctx, d.ID, silentClosed, ""); err == nil {
				h.decisionsChanged(ctx, c)
			}
		}
	}
	return cleared
}

// silentTarget 按三级顺序定提醒对象：在线主调度 → 在线主助理 → 用户（返回空）。被标的会话自己不算。
func (h *Hub) silentTarget(ctx context.Context, x store.Session) (key, role string) {
	for _, r := range []string{roles.PM, roles.Aide} {
		if k := h.onlineRole(ctx, x.ProjectID, r); k != "" && k != x.Key {
			return k, r
		}
	}
	return "", ""
}

// silentNotified：只有担任身份的会话（主调度、主助理、开发、评审、顾问）才发提醒；轻接入和无身份会话只标出（D-14348）。
func silentNotified(x store.Session) bool {
	switch x.Role {
	case roles.PM, roles.Aide, roles.Dev, roles.Reviewer, roles.Advisor:
		return true
	}
	return false
}

// silentNotify 发这一次运行中无活动的提醒：告知主调度，主调度不在时告知主助理，都不在时进用户「待处理」并推送。
func (h *Hub) silentNotify(ctx context.Context, x store.Session, since time.Time, last *protocol.Event, pname string, now time.Time) {
	if !silentNotified(x) {
		return
	}
	quiet := now.Sub(since)
	tool, toolAt, hasTool := runningTool(last)
	ran := now.Sub(toolAt)
	if to, _ := h.silentTarget(ctx, x); to != "" {
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind: store.KindTell, SessionKey: to, ProjectID: x.ProjectID, FYI: true,
			Question: silentQ, Answer: silentTell(x, quiet, tool, ran, hasTool), AboutKey: x.Key,
		})
		if err != nil {
			h.log.Warn("告知会话运行中无活动失败", "err", err, "session", x.Key)
			return
		}
		h.decisionsChanged(ctx, d)
		return
	}
	alert, _, _, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
		Kind:       store.AlertStuck,
		DedupKey:   silentAlertKey(x.Key),
		ProjectID:  x.ProjectID,
		SessionKey: x.Key,
		Title:      alertSilentTitle(x.DisplayName()),
		Summary:    alertSilentSummary(quiet, tool, ran, hasTool),
		Detail:     alertSilentDetail(hasTool, isManagedSession(x)),
	}, now)
	if err != nil {
		h.log.Warn("写入会话运行中无活动告警失败", "err", err, "session", x.Key)
		return
	}
	if alert.NotifiedAt == nil {
		if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
			h.sendNotify(x.ProjectID, notify.Message{
				Event: notify.EventProgressBlocked,
				Tag:   pushTagAlert(alert.ID),
				Title: pushBlockedProjectTitle(pname),
				Body:  pushSilentBody(x.DisplayName(), quiet, tool, ran, hasTool),
				Group: "kitestring",
			}, projPath(x.ProjectID, "?a=al:"+alert.ID))
		}
	}
}

// silentOnEvent 在会话收到新事件时立即撤掉运行中无活动的标记（不等下一轮巡查）。
func (h *Hub) silentOnEvent(ctx context.Context, prev *store.Session, ev protocol.Event) {
	if prev == nil || prev.StuckKind != store.StuckSilent || ev.Name == protocol.EventTasks {
		return
	}
	if h.silentRecover(ctx, *prev) {
		h.broker.publish("sessions", "alerts", "decisions")
	}
}
