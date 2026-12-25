package hub

import (
	"context"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// logRoleChange 记录会话身份变动的结构化日志（R-643 验收标准 2）：包含会话、项目、改前、改后、来源与调用方。
func (h *Hub) logRoleChange(sessionKey, project, before, after, source, caller string, extra ...any) {
	if h == nil || h.log == nil {
		return
	}
	if source == "" {
		source = "api"
	}
	args := []any{
		"session", sessionKey,
		"project", project,
		"before", before,
		"after", after,
		"source", source,
		"caller", caller,
	}
	args = append(args, extra...)
	h.log.Info("会话身份变动", args...)
}

func (h *Hub) projectLabel(ctx context.Context, projectID, fallback string) string {
	if name := strings.TrimSpace(fallback); name != "" {
		return name
	}
	if projectID != "" {
		if p, err := h.store.GetProject(ctx, projectID); err == nil && strings.TrimSpace(p.Name) != "" {
			return strings.TrimSpace(p.Name)
		}
	}
	return projectID
}

func residentRoleAlertMeta(projectID, role string) (kind, dedupKey string, ok bool) {
	if projectID == "" {
		return "", "", false
	}
	switch role {
	case roles.PM:
		return store.AlertNoPM, noPMAlertKey(projectID), true
	case roles.Aide:
		return store.AlertNoAide, noAideAlertKey(projectID), true
	default:
		return "", "", false
	}
}

// isRoleChangeAlert 区分「在线常驻身份被异常改掉/清除」产生的告警与定时巡查告警。
// 异常身份变动告警在项目仍有待推进或进行中需求时保留，直到常驻身份重新上线、无待推进/进行中需求或被手动忽略。
func isRoleChangeAlert(a store.StallAlert) bool {
	return strings.Contains(a.Title, "已变更为") || strings.Contains(a.Title, "身份已清除")
}

// alertResidentRoleChanged 在在线常驻身份（主调度 / 主助理）被改为其他身份或清除身份导致空缺时，
// 若项目当前存在待开始（未锁定）或进行中的需求，复用 R-642 的 stall_alerts 机制（与 no_pm / no_aide 同去重键）
// 立即进「待处理」并推送；若项目无待推进或进行中的需求，不建推进受阻告警（仍保留结构化日志与团队通知）。
func (h *Hub) alertResidentRoleChanged(ctx context.Context, projectID, role, sessionTitle, newRoleName, projectName string) {
	if h.store == nil {
		return
	}
	kind, dedupKey, ok := residentRoleAlertMeta(projectID, role)
	if !ok {
		return
	}
	waitingCodes, hasWork := h.projectActiveWork(ctx, projectID)
	if !hasWork {
		return
	}
	now := time.Now()
	roleName := roles.Name(role)
	var codes []string
	if role == roles.PM {
		codes = waitingCodes
	}
	if role == roles.Aide {
		h.clearAideEnded(projectID)
	}
	alert, _, changed, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
		Kind:      kind,
		DedupKey:  dedupKey,
		ProjectID: projectID,
		Title:     alertResidentRoleChangedTitle(roleName, newRoleName),
		Summary:   alertResidentRoleChangedSummary(roleName, codes),
		Detail:    alertResidentRoleChangedDetail(sessionTitle, roleName, newRoleName, role == roles.PM, len(codes) > 0),
		ReqCodes:  codes,
	}, now)
	if err != nil {
		h.log.Warn("写入常驻身份变动告警失败", "project", projectID, "role", role, "err", err)
		return
	}
	if changed {
		h.broker.publish("alerts")
	}
	if alert.Status == store.AlertActive && alert.NotifiedAt == nil {
		if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
			h.sendNotify(projectID, notify.Message{
				Event: notify.EventProgressBlocked,
				Tag:   pushTagAlert(alert.ID),
				Title: pushBlockedProjectTitle(projectName),
				Body:  pushResidentRoleChangedBody(sessionTitle, roleName, newRoleName),
				Group: "kitestring",
			}, projPath(projectID, "?a=al:"+alert.ID))
		}
	}
}

// resolveResidentRoleAlert 在常驻身份（主调度 / 主助理）恢复在线时立即消除同项目的受阻告警（R-643）。
func (h *Hub) resolveResidentRoleAlert(ctx context.Context, projectID, role string) bool {
	if h.store == nil {
		return false
	}
	_, dedupKey, ok := residentRoleAlertMeta(projectID, role)
	if !ok {
		return false
	}
	h.clearStallSince(dedupKey)
	if role == roles.Aide {
		h.clearAideEnded(projectID)
	}
	prevAlert, prevErr := h.store.GetActiveAlertByKey(ctx, dedupKey)
	resolved, err := h.store.ResolveAlertByKey(ctx, dedupKey, time.Now())
	if err != nil {
		h.log.Warn("消除常驻身份告警失败", "project", projectID, "role", role, "err", err)
		return false
	}
	if resolved {
		if prevErr == nil && prevAlert.NotifiedAt != nil {
			h.dismissPush(projectID, notify.EventProgressBlocked, pushTagAlert(prevAlert.ID))
		}
		h.broker.publish("alerts")
	}
	return resolved
}

func (h *Hub) noteAideEnded(projectID string, now time.Time) {
	if projectID == "" {
		return
	}
	h.mu.Lock()
	if h.aideEnded == nil {
		h.aideEnded = map[string]time.Time{}
	}
	if _, exists := h.aideEnded[projectID]; !exists {
		h.aideEnded[projectID] = now
	}
	h.mu.Unlock()
}

func (h *Hub) clearAideEnded(projectID string) {
	if projectID == "" {
		return
	}
	h.mu.Lock()
	delete(h.aideEnded, projectID)
	h.mu.Unlock()
}

func (h *Hub) hasAideEnded(projectID string) bool {
	if projectID == "" {
		return false
	}
	h.mu.Lock()
	_, ok := h.aideEnded[projectID]
	h.mu.Unlock()
	return ok
}

func (h *Hub) aideEndedProjects() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.aideEnded) == 0 {
		return nil
	}
	out := make([]string, 0, len(h.aideEnded))
	for pid := range h.aideEnded {
		out = append(out, pid)
	}
	return out
}

// projectActiveWork 查询指定项目是否存在需要推进的活跃需求（未锁定且待指派/指派会话离线的待开始需求，或任一进行中需求），
// 并返回需要主调度推进的需求编号列表（未锁定待开始需求 + 无在线会话处理的进行中需求），与 stallSweep 口径一致。
func (h *Hub) projectActiveWork(ctx context.Context, projectID string) ([]string, bool) {
	if h.store == nil || projectID == "" {
		return nil, false
	}
	reqs, err := h.store.ListRequirements(ctx, projectID, []string{store.ReqReady, store.ReqInProgress})
	if err != nil || len(reqs) == 0 {
		return nil, false
	}
	keySet := map[string]bool{}
	var sessKeys []string
	addSess := func(k string) {
		if k != "" && !keySet[k] {
			keySet[k] = true
			sessKeys = append(sessKeys, k)
		}
	}
	for _, r := range reqs {
		for _, k := range r.Sessions {
			addSess(k)
		}
		addSess(r.OfferedTo)
	}
	var sessMap map[string]*store.Session
	if len(sessKeys) > 0 {
		sessMap, err = h.store.GetSessions(ctx, sessKeys)
		if err != nil {
			return nil, false
		}
	}
	var waiting []store.Requirement
	hasWork := false
	for _, r := range reqs {
		switch r.Status {
		case store.ReqReady:
			if r.StageStatus == store.StageLocked {
				continue
			}
			if r.OfferedTo == "" {
				hasWork = true
				waiting = append(waiting, r)
			} else if s := sessMap[r.OfferedTo]; s == nil || !presenceOnline(*s) {
				hasWork = true
				waiting = append(waiting, r)
			}
		case store.ReqInProgress:
			hasWork = true
			if hasLive, _, _ := noOwnerState(r, sessMap); !hasLive && r.PendingDecisions == 0 {
				waiting = append(waiting, r)
			}
		}
	}
	if len(waiting) == 0 {
		return nil, hasWork
	}
	sortQueue(waiting)
	codes := make([]string, 0, len(waiting))
	for _, r := range waiting {
		codes = append(codes, r.Code)
	}
	return codes, hasWork
}
