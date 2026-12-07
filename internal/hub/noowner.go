package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 进行中需求无会话处理提醒（R-537）：进行中的需求所关联的处理会话全部结束 / 下线 / 退场超过 30 分钟、
// 且无人接任时：
//   - 项目有在线主调度：给主调度发「要动手」提醒（非 fyi），有在线主助理时发只告知（fyi）；
//   - 项目没有在线主调度：在需求上记下 no_owner_overdue_at 进入用户的「待处理」（照 R-278 未开始的做法，不建决策），
//     有在线主助理时同样发只告知（fyi）。
// 需求被接任 / 重新关联在线处理会话、或离开进行中状态时，记录清空，未送达的提醒直接关闭。

const (
	// NoOwnerDefault 是进行中需求关联会话全部结束后的提醒等待时长（R-537，固定 30 分钟）。
	NoOwnerDefault = 30 * time.Minute

	noOwnerQ      = "进行中无会话处理"
	noOwnerClosed = "需求已有会话接手或状态已变化，提醒不再送"
)

// isHandlingRole 判断该身份是否算进行中需求的处理会话（与前端 ownership.tsx 一致：主助理 / 顾问 / 评审不作为处理方）。
func isHandlingRole(role string) bool {
	return role != roles.Aide && role != roles.Advisor && role != roles.Reviewer
}

// wentInactiveAt 返回不在线会话停止处理的最早时刻；各时间戳都缺失时回退 StateSince / LastActiveAt。
func wentInactiveAt(x store.Session) time.Time {
	var earliest time.Time
	pick := func(t *time.Time) {
		if t == nil || t.IsZero() {
			return
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = *t
		}
	}
	pick(x.EndedAt)
	pick(x.OfflineAt)
	pick(x.StoppedAt)
	pick(x.RetiredAt)
	pick(x.DoneAt)
	if !earliest.IsZero() {
		return earliest
	}
	if !x.StateSince.IsZero() {
		return x.StateSince
	}
	return x.LastActiveAt
}

// noOwnerState 检查一条进行中需求是否还有在线处理会话、以及是否关联会话已全部结束。
func noOwnerState(r store.Requirement, sess map[string]*store.Session) (hasLive, allEnded bool, endedAt time.Time) {
	if len(r.Sessions) == 0 {
		return false, false, time.Time{}
	}
	handlingCount := 0
	var maxHandlingEnded, maxAnyEnded time.Time
	anyLive := false
	for _, k := range r.Sessions {
		s := sess[k]
		if s == nil {
			continue
		}
		online := presenceOnline(*s)
		if online {
			anyLive = true
		}
		if isHandlingRole(s.Role) {
			handlingCount++
			if online {
				return true, false, time.Time{}
			}
			if at := wentInactiveAt(*s); at.After(maxHandlingEnded) {
				maxHandlingEnded = at
			}
		} else if !online {
			if at := wentInactiveAt(*s); at.After(maxAnyEnded) {
				maxAnyEnded = at
			}
		}
	}
	if handlingCount > 0 {
		if maxHandlingEnded.IsZero() {
			maxHandlingEnded = r.UpdatedAt
		}
		return false, true, maxHandlingEnded
	}
	if !anyLive {
		if maxAnyEnded.IsZero() {
			maxAnyEnded = r.UpdatedAt
		}
		return false, true, maxAnyEnded
	}
	return false, false, time.Time{}
}

// onlineRole 返回项目里身份为 role 且当前真正在线（非结束 / 失联 / 下线 / 停下 / 退场）的最近活跃会话键。
func (h *Hub) onlineRole(ctx context.Context, projectID, role string) string {
	if projectID == "" {
		return ""
	}
	list, err := h.store.RoleSessions(ctx, projectID)
	if err != nil {
		return ""
	}
	for _, x := range list {
		if x.Role == role && presenceOnline(x) {
			return x.Key
		}
	}
	return ""
}

// unownedInProgress 返回项目内当前无在线处理会话的进行中需求（按优先级、编号排序，R-624）。
// 用于新开发上线报到（devUp）时顺带提醒主调度核对并重新指派，不修改无会话处理计时或标记。
func (h *Hub) unownedInProgress(ctx context.Context, projectID string) []store.Requirement {
	if projectID == "" {
		return nil
	}
	reqs, err := h.store.ListRequirements(ctx, projectID, []string{store.ReqInProgress})
	if err != nil || len(reqs) == 0 {
		return nil
	}
	keySet := map[string]bool{}
	var keys []string
	for _, r := range reqs {
		for _, k := range r.Sessions {
			if k != "" && !keySet[k] {
				keySet[k] = true
				keys = append(keys, k)
			}
		}
	}
	var sessMap map[string]*store.Session
	if len(keys) > 0 {
		sessMap, err = h.store.GetSessions(ctx, keys)
		if err != nil {
			h.log.Warn("批量查需求关联会话失败", "err", err)
			return nil
		}
	}
	var out []store.Requirement
	for _, r := range reqs {
		hasLive, allEnded, _ := noOwnerState(r, sessMap)
		if !hasLive && (allEnded || len(r.Sessions) == 0) {
			out = append(out, r)
		}
	}
	sortQueue(out)
	return out
}

// noOwnerWatch 每分钟查一次进行中但关联会话全部结束的需求。
func (h *Hub) noOwnerWatch(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.noOwnerSweep(ctx, time.Now())
		}
	}
}

// NoOwnerSweep 供测试按指定时间跑一次巡查。
func (h *Hub) NoOwnerSweep(ctx context.Context, now time.Time) { h.noOwnerSweep(ctx, now) }

func (h *Hub) noOwnerSweep(ctx context.Context, now time.Time) {
	reqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqInProgress})
	if err != nil {
		h.log.Warn("查进行中需求失败", "err", err)
		return
	}
	keySet := map[string]bool{}
	var keys []string
	for _, r := range reqs {
		for _, k := range r.Sessions {
			if k != "" && !keySet[k] {
				keySet[k] = true
				keys = append(keys, k)
			}
		}
	}
	var sessMap map[string]*store.Session
	if len(keys) > 0 {
		sessMap, err = h.store.GetSessions(ctx, keys)
		if err != nil {
			h.log.Warn("批量查需求关联会话失败", "err", err)
			return
		}
	}
	changed := false
	for _, r := range reqs {
		hasLive, allEnded, endedAt := noOwnerState(r, sessMap)
		if hasLive {
			if r.NoOwnerNotifiedAt != nil || r.NoOwnerOverdueAt != nil {
				if ok, _ := h.store.ClearNoOwner(ctx, r.ID); ok {
					changed = true
				}
			}
			continue
		}
		if !allEnded || endedAt.IsZero() || now.Sub(endedAt) < NoOwnerDefault {
			continue
		}
		if r.Stall.Active() {
			continue // 已按无进展提醒（R-679），每 10 分钟再提醒，不另提醒
		}
		waited := now.Sub(endedAt)
		pm := h.onlineRole(ctx, r.ProjectID, roles.PM)
		aide := h.onlineRole(ctx, r.ProjectID, roles.Aide)
		if pm != "" {
			if r.NoOwnerNotifiedAt == nil {
				ok, err := h.store.SetNoOwnerStage(ctx, r.ID, "no_owner_notified_at", now)
				if err != nil || !ok {
					continue
				}
				changed = true
				if _, err := h.noOwnerTellPM(ctx, r, pm, waited); err != nil {
					h.log.Warn("提醒主调度进行中需求无会话处理失败", "err", err, "req", r.Code)
				}
				if aide != "" && r.NoOwnerOverdueAt == nil {
					if _, err := h.noOwnerTellAide(ctx, r, aide, waited, true); err != nil {
						h.log.Warn("只告知主助理进行中需求无会话处理失败", "err", err, "req", r.Code)
					}
				}
			}
		} else {
			if r.NoOwnerOverdueAt == nil {
				ok, err := h.store.SetNoOwnerStage(ctx, r.ID, "no_owner_overdue_at", now)
				if err != nil || !ok {
					continue
				}
				changed = true
				if !h.hasActiveNoPMAlert(ctx, r.ProjectID) {
					h.sendNotify(r.ProjectID, notify.Message{
						Event: notify.EventProgressBlocked,
						Tag:   pushTagNoOwner(r.Code),
						Title: pushBlockedReqTitle(r.Code),
						Body:  pushNoOwnerOverdueBody(r.Code),
						Group: "kitestring",
					}, projPath(r.ProjectID, "?a=n:"+r.Code))
				}
				if aide != "" && r.NoOwnerNotifiedAt == nil {
					if _, err := h.noOwnerTellAide(ctx, r, aide, waited, false); err != nil {
						h.log.Warn("只告知主助理进行中需求进用户待处理失败", "err", err, "req", r.Code)
					}
				}
			}
		}
	}
	if h.closeStaleNoOwner(ctx, "") > 0 {
		changed = true
	}
	if changed {
		h.broker.publish("requirements", "decisions")
	}
}

// noOwnerTellPM 用「要动手」档（非 fyi）提醒主调度处理无人负责的进行中需求。
func (h *Hub) noOwnerTellPM(ctx context.Context, r store.Requirement, to string, waited time.Duration) (store.Decision, error) {
	text := fmt.Sprintf("纸鸢提醒（no_owner · 无会话处理）：%s「%s」处于进行中，关联会话已全部结束 %s 且无人接任。请核对进展：继续推进用 session_link_req %s 关联或 req_assign 改派；已完成或暂不处理请更新状态。",
		r.Code, brief(r.Title, 40), humanMinutes(waited), r.Code)
	d, err := h.store.CreateDecision(ctx, store.Decision{
		Kind: store.KindTell, SessionKey: to, ProjectID: r.ProjectID, RequirementID: r.ID, Question: noOwnerQ, Answer: text,
	})
	if err != nil {
		return d, err
	}
	h.decisionsChanged(ctx, d)
	return d, nil
}

// noOwnerTellAide 用「只告知」档（fyi）通知主助理。
func (h *Hub) noOwnerTellAide(ctx context.Context, r store.Requirement, to string, waited time.Duration, hasPM bool) (store.Decision, error) {
	tail := "已提醒主调度处理。"
	if !hasPM {
		tail = "项目暂无在线主调度，已转入用户「待处理」。"
	}
	text := fmt.Sprintf("纸鸢提醒（no_owner · 无会话处理）：%s「%s」处于进行中，关联会话已全部结束 %s 且无人接任，%s 只是告知，不必回复；细节见 ks req get %s。",
		r.Code, brief(r.Title, 40), humanMinutes(waited), tail, r.Code)
	return h.tellQuiet(ctx, to, r.ProjectID, r.ID, text)
}

// closeStaleNoOwner 关掉还没送达、但需求已离开进行中或已有在线处理会话的提醒；reqID 非空时仅查该需求。
func (h *Hub) closeStaleNoOwner(ctx context.Context, reqID string) int {
	list, err := h.store.ListDecisionsKind(ctx, []string{store.DecAnswered}, 1000, store.KindTell)
	if err != nil {
		return 0
	}
	n := 0
	for _, d := range list {
		if d.Kind != store.KindTell || d.Question != noOwnerQ || d.RequirementID == "" {
			continue
		}
		if reqID != "" && d.RequirementID != reqID {
			continue
		}
		r, err := h.store.GetRequirement(ctx, d.RequirementID)
		if err == nil && r.Status == store.ReqInProgress {
			sessMap, serr := h.store.GetSessions(ctx, r.Sessions)
			if serr == nil {
				hasLive, _, _ := noOwnerState(r, sessMap)
				if !hasLive {
					continue
				}
			}
		}
		if c, err := h.store.CloseDecision(ctx, d.ID, noOwnerClosed, ""); err == nil {
			n++
			h.decisionsChanged(ctx, c)
		}
	}
	return n
}

// clearNoOwnerOnLink 在在线处理会话关联到需求时立刻清除无会话处理标记与未送达提醒（R-537）。
func (h *Hub) clearNoOwnerOnLink(ctx context.Context, reqID, sessionKey string) {
	if reqID == "" || sessionKey == "" {
		return
	}
	x, err := h.store.GetSession(ctx, sessionKey)
	if err != nil || !isHandlingRole(x.Role) || !presenceOnline(x) {
		return
	}
	prevReq, prevErr := h.store.GetRequirement(ctx, reqID)
	cleared, _ := h.store.ClearNoOwner(ctx, reqID)
	closed := h.closeStaleNoOwner(ctx, reqID)
	if cleared && prevErr == nil && prevReq.NoOwnerOverdueAt != nil {
		h.dismissPush(prevReq.ProjectID, notify.EventProgressBlocked, pushTagNoOwner(prevReq.Code))
	}
	if cleared || closed > 0 {
		h.broker.publish("requirements", "decisions")
	}
}

// clearNoOwnerOnStatus 在需求离开进行中时立刻关掉还没送达的无会话处理提醒（R-537）。
func (h *Hub) clearNoOwnerOnStatus(ctx context.Context, r store.Requirement, before string) {
	if before != store.ReqInProgress || r.Status == store.ReqInProgress {
		return
	}
	if h.closeStaleNoOwner(ctx, r.ID) > 0 {
		h.broker.publish("decisions")
	}
}
