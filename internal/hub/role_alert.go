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
// 异常身份变动告警即使当下没有等待需求也会保留，直到常驻身份重新上线才自动消失（R-643 / D-11462）。
func isRoleChangeAlert(a store.StallAlert) bool {
	return strings.Contains(a.Title, "已变更为") || strings.Contains(a.Title, "身份已清除")
}

// alertResidentRoleChanged 在在线常驻身份（主调度 / 主助理）被改为其他身份或清除身份导致空缺时，
// 复用 R-642 的 stall_alerts 机制（与 no_pm / no_aide 同去重键）立即进「待处理」并推送，
// 常驻身份恢复在线后自动消失，不另开单选决策（R-643 / D-11441 / D-11462）。
func (h *Hub) alertResidentRoleChanged(ctx context.Context, projectID, role, sessionTitle, newRoleName, projectName string) {
	if h.store == nil {
		return
	}
	kind, dedupKey, ok := residentRoleAlertMeta(projectID, role)
	if !ok {
		return
	}
	now := time.Now()
	roleName := roles.Name(role)
	var codes []string
	if role == roles.PM {
		codes = h.projectWaitingReqCodes(ctx, projectID)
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
	if alert.NotifiedAt == nil {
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

// projectWaitingReqCodes 查询指定项目当前处于待开始（未锁定且未指派/指派会话离线）或无在线会话处理的进行中需求编号。
func (h *Hub) projectWaitingReqCodes(ctx context.Context, projectID string) []string {
	if h.store == nil || projectID == "" {
		return nil
	}
	reqs, err := h.store.ListRequirements(ctx, projectID, []string{store.ReqReady, store.ReqInProgress})
	if err != nil || len(reqs) == 0 {
		return nil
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
			return nil
		}
	}
	var waiting []store.Requirement
	for _, r := range reqs {
		switch r.Status {
		case store.ReqReady:
			if r.StageStatus == store.StageLocked {
				continue
			}
			if r.OfferedTo == "" {
				waiting = append(waiting, r)
			} else if s := sessMap[r.OfferedTo]; s == nil || !presenceOnline(*s) {
				waiting = append(waiting, r)
			}
		case store.ReqInProgress:
			if hasLive, _, _ := noOwnerState(r, sessMap); !hasLive && r.PendingDecisions == 0 {
				waiting = append(waiting, r)
			}
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	sortQueue(waiting)
	codes := make([]string, 0, len(waiting))
	for _, r := range waiting {
		codes = append(codes, r.Code)
	}
	return codes
}
