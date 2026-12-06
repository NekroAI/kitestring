package hub

import (
	"context"
	"strings"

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

// alertResidentRole 在常驻身份（主调度 / 主助理）被更换、变更或意外结束导致空缺时，
// 在「待处理」创建一条带硬规则与高风险标记的提醒决策并立即推送给用户（R-643 验收标准 3）。
// 同一项目同一常驻身份的相同事件去重；已有旧的同类待处理提醒时先关闭再建新的，避免重复堆积。
func (h *Hub) alertResidentRole(ctx context.Context, projectID, role, aboutKey, question, contextText string) {
	if projectID == "" || !roles.Unique(role) || strings.TrimSpace(question) == "" {
		return
	}
	pending, err := h.store.ListDecisionsKind(ctx, []string{store.DecPending}, 200, store.KindDecision)
	if err == nil {
		for _, old := range pending {
			if old.ProjectID != projectID || old.AboutRole != role {
				continue
			}
			if old.AboutKey == aboutKey && old.Question == question {
				return
			}
			if closed, cerr := h.store.CloseDecision(ctx, old.ID, "已有更新的常驻身份变动提醒", ""); cerr == nil {
				h.decisionsChanged(ctx, closed)
			}
		}
	}
	d, err := h.store.CreateDecision(ctx, store.Decision{
		Kind:      store.KindDecision,
		ProjectID: projectID,
		Question:  question,
		Context:   contextText,
		Options:   []string{residentRoleAckOption},
		RecOption: 0,
		Risk:      store.RiskHigh,
		Hard:      "gate",
		AboutKey:  aboutKey,
		AboutRole: role,
	})
	if err != nil {
		h.log.Warn("创建常驻身份变动待处理提醒失败", "project", projectID, "role", role, "err", err)
		return
	}
	h.broker.publish("decisions")
	h.sendNotify(d.ProjectID, notify.Message{
		Event: notify.EventDecisionRaised,
		Title: pushDecisionTitle(d.Code),
		Body:  d.Question,
		Group: "kitestring",
	}, decisionPath(d), h.decisionPush(ctx, d))
}

// closeResidentRoleAlerts 在常驻身份恢复在线时自动关闭同项目同身份的未确认提醒，不留孤儿。
func (h *Hub) closeResidentRoleAlerts(ctx context.Context, projectID, role, reason string) int {
	if projectID == "" || !roles.Unique(role) {
		return 0
	}
	pending, err := h.store.ListDecisionsKind(ctx, []string{store.DecPending}, 200, store.KindDecision)
	if err != nil {
		return 0
	}
	n := 0
	for _, d := range pending {
		if d.ProjectID != projectID || d.AboutRole != role {
			continue
		}
		if closed, cerr := h.store.CloseDecision(ctx, d.ID, reason, ""); cerr == nil {
			h.decisionsChanged(ctx, closed)
			n++
		}
	}
	if n > 0 {
		h.broker.publish("decisions")
	}
	return n
}

// applyResidentRoleAlert 在用户确认常驻身份变动提醒后立即将其关闭，避免停留在已答复态产生待转交孤儿（R-643）。
func (h *Hub) applyResidentRoleAlert(ctx context.Context, d store.Decision) store.Decision {
	if d.Kind != store.KindDecision || !roles.Unique(d.AboutRole) {
		return d
	}
	if closed, err := h.store.CloseDecision(ctx, d.ID, residentRoleAckCloseReason, ""); err == nil {
		return closed
	}
	return d
}
