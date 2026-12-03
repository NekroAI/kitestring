package hub

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 改需求内容（R-134）：Agent 可以改标题、描述、验收标准、优先级、类型。规则：
//   - 谁能改：关联了这条需求的会话（创建者建需求时自动关联）、同项目的 主调度 / 主助理；其他会话（包括没关联的 Dev）拒绝；
//   - 已完成、已搁置的需求不能改；
//   - 进行中 / 阻塞 / 待验收时改验收标准，要带 approval = 这条需求上一条用户已批准的批准类决策（Adv 不能代答批准类），
//     免得 Agent 悄悄放宽验收标准；草稿 / 待开始可以直接改；
//   - 标题沿用 R-129 的清洗：去掉开头的编号前缀；
//   - 每次修改记成一条修改记录进时间线：谁、什么身份、改了哪些字段的改前改后、理由。

type editIn struct {
	Ref  string `path:"ref"`
	Body struct {
		SessionKey string  `json:"session_key" doc:"改需求的会话"`
		Title      *string `json:"title,omitempty" doc:"新标题；开头的编号前缀会被去掉（R-129）；不传表示不改"`
		Detail     *string `json:"detail,omitempty" doc:"新描述；不传表示不改"`
		Acceptance *string `json:"acceptance,omitempty" doc:"新验收标准；进行中之后改要带 approval；不传表示不改"`
		Priority   *string `json:"priority,omitempty" enum:"P0,P1,P2,P3" doc:"新优先级；不传表示不改"`
		Kind       *string `json:"kind,omitempty" enum:"feature,design" doc:"新类型：design = 设计类，feature = 普通；不传表示不改"`
		Reason     string  `json:"reason,omitempty" doc:"为什么改（建议写，会显示在时间线上）"`
		Approval   string  `json:"approval,omitempty" doc:"进行中 / 受阻 / 待验收时改验收标准必填：用户已批准的批准类决策编号（D-x），或包含指向该需求的已批准子点的多点决策编号（R-471）"`
		// R-241：这次修改依据的决策，时间线上连在那条决策下面（因此改了…）；带了 approval 时就是它，可不写
		FromDecision string `json:"from_decision,omitempty" doc:"这次修改是按哪条决策的答复改的（D-x）：时间线上连在那条决策下面；带了 approval 时默认就是它"`
	}
}

// editApprovalHint 是进行中之后改验收标准被拒时给的下一步。
func editApprovalHint(r store.Requirement) string {
	return fmt.Sprintf(`先请用户批准新的验收标准，批准后带上决策编号再改。可用单点批准决策（MCP）：decision_raise {"requirement": "%s", "approval": true, "question": "%s 的验收标准要改成下面这样，批准吗？", "context": "原验收标准：……\n新验收标准：……\n为什么改：……"}；也可用多点打包决策的批准子点（跨需求打包时在子点写 "requirement": "%s"，未填则继承顶层需求）：points: [{"question": "批准修改 %s 验收标准？", "approval": true, "requirement": "%s"}]。用户批准后：req_edit {"ref": "%s", "acceptance": "……", "approval": "D-x"}（ks：ks req edit %s --acceptance ... --approval D-x）`,
		r.Code, r.Code, r.Code, r.Code, r.Code, r.Code, r.Code)
}

// editCheck 检查 callerKey 能不能改 r，返回调用者会话。
func (h *Hub) editCheck(ctx context.Context, r store.Requirement, callerKey string) (store.Session, error) {
	if callerKey == "" {
		return store.Session{}, huma.Error400BadRequest("改需求要知道是哪个会话：请带上 session_key")
	}
	x, err := h.store.GetSession(ctx, callerKey)
	if err != nil {
		return x, apiErr(err)
	}
	if r.Status == store.ReqDone || r.Status == store.ReqShelved {
		return x, huma.Error400BadRequest(fmt.Sprintf("%s 已%s，Agent 不能再改它的内容；需要调整请新建需求，或请用户重新打开", r.Code, map[string]string{store.ReqDone: "完成", store.ReqShelved: "搁置"}[r.Status]))
	}
	if slices.Contains(r.Sessions, x.Key) {
		return x, nil
	}
	if (x.Role == roles.PM || x.Role == roles.Aide || x.Role == roles.Advisor) && r.ProjectID != "" && x.ProjectID == r.ProjectID {
		return x, nil
	}
	return x, huma.Error403Forbidden(fmt.Sprintf("只有关联了 %s 的会话（创建者、在做的会话）或项目主调度 / 主助理 / 顾问能改它；你没有关联这条需求。要改请告诉主调度（pm_notify），或先 session_link_req 接手", r.Code))
}

// pointTargetsReq 判断多点决策的子点 p 是否指向需求 r（R-471，D-6551 方案 A）：
// 子点显式填了 requirement 时只认该编号；未填时继承顶层决策的关联需求。
func pointTargetsReq(d store.Decision, p blocks.Block, r store.Requirement) bool {
	if req := strings.TrimSpace(p.Requirement); req != "" {
		return strings.EqualFold(req, r.Code)
	}
	return d.RequirementID != "" && d.RequirementID == r.ID
}

// pointChoiceVerdict 返回第 i 个子点被用户选中的结论（approved / rejected）；未选或无结论返回空。
func pointChoiceVerdict(d store.Decision, i int, p blocks.Block) string {
	if i < 0 || i >= len(d.Choices) {
		return ""
	}
	c := d.Choices[i]
	if c < 0 || c >= len(p.Items) {
		return ""
	}
	return p.Items[c].Verdict
}

// editApproved 检查 ref 是不是可用于放行 r 修改验收标准的用户已批准决策（R-134、R-471）：
//   - 单点决策（无 points）：要求挂在 r 上、approval = true 且用户本人批准（d.Verdict == approved）；
//   - 多点决策（含 points）：要求整条决策已答复、未关闭/失效、非主助理代答、未被整条拒绝，
//     且所有指向 r 的批准类子点（p.Approval == true）中无一被拒绝、至少有一个被明确选为批准。
func (h *Hub) editApproved(ctx context.Context, r store.Requirement, ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return huma.Error403Forbidden(fmt.Sprintf("%s 已在%s，改验收标准要用户批准。%s", r.Code, map[string]string{store.ReqInProgress: "进行中", store.ReqBlocked: "受阻", store.ReqReview: "待验收"}[r.Status], editApprovalHint(r)))
	}
	d, err := h.store.GetDecision(ctx, ref)
	if err != nil {
		return huma.Error400BadRequest(fmt.Sprintf("找不到决策 %s。%s", ref, editApprovalHint(r)))
	}
	if d.Kind != store.KindDecision {
		return huma.Error403Forbidden(fmt.Sprintf("%s 不是批准类决策（approval = true）。%s", d.Code, editApprovalHint(r)))
	}
	if r.ProjectID != "" && d.ProjectID != "" && d.ProjectID != r.ProjectID {
		return huma.Error403Forbidden(fmt.Sprintf("%s 不属于 %s 所在的项目，不能用来批准改验收标准。%s", d.Code, r.Code, editApprovalHint(r)))
	}
	if len(d.Points) == 0 {
		switch {
		case d.RequirementID != r.ID:
			return huma.Error403Forbidden(fmt.Sprintf("%s 不是 %s 上的决策，不能用来批准改验收标准。%s", d.Code, r.Code, editApprovalHint(r)))
		case !d.Approval:
			return huma.Error403Forbidden(fmt.Sprintf("%s 不是批准类决策（approval = true）。%s", d.Code, editApprovalHint(r)))
		case d.Status == store.DecPending:
			return huma.Error403Forbidden(fmt.Sprintf("%s 用户还没答复，等用户批准后再改", d.Code))
		case d.Status == store.DecClosed || d.TimedOut || d.Voided:
			return huma.Error403Forbidden(fmt.Sprintf("%s 已关闭或失效，不能用来批准改验收标准。%s", d.Code, editApprovalHint(r)))
		case d.ProxyBy != "" && d.OverriddenAt == nil:
			return huma.Error403Forbidden(fmt.Sprintf("%s 是主助理代答的，改验收标准要用户本人批准。%s", d.Code, editApprovalHint(r)))
		case d.Verdict != store.VerdictApproved: // 读结论字段，不看答复文字（R-239）
			return huma.Error403Forbidden(fmt.Sprintf("用户没有批准 %s（答复：%s），不能改验收标准", d.Code, brief(d.Answer, 60)))
		}
		return nil
	}
	switch {
	case d.Status == store.DecPending:
		return huma.Error403Forbidden(fmt.Sprintf("%s 用户还没答复，等用户批准后再改", d.Code))
	case d.Status == store.DecClosed || d.TimedOut || d.Voided:
		return huma.Error403Forbidden(fmt.Sprintf("%s 已关闭或失效，不能用来批准改验收标准。%s", d.Code, editApprovalHint(r)))
	case d.ProxyBy != "" && d.OverriddenAt == nil:
		return huma.Error403Forbidden(fmt.Sprintf("%s 是主助理代答的，改验收标准要用户本人批准。%s", d.Code, editApprovalHint(r)))
	case d.Verdict == store.VerdictRejected:
		return huma.Error403Forbidden(fmt.Sprintf("用户没有批准 %s（答复：%s），不能改验收标准", d.Code, brief(d.Answer, 60)))
	}
	var matchedAny, matchedApproval bool
	var approvedCount int
	var rejectedTitle string
	for i, p := range d.Points {
		if !pointTargetsReq(d, p, r) {
			continue
		}
		matchedAny = true
		if !p.Approval {
			continue
		}
		matchedApproval = true
		switch pointChoiceVerdict(d, i, p) {
		case store.VerdictRejected:
			if rejectedTitle == "" {
				rejectedTitle = p.Title
			}
		case store.VerdictApproved:
			approvedCount++
		}
	}
	if rejectedTitle != "" {
		return huma.Error403Forbidden(fmt.Sprintf("%s 中指向 %s 的批准子点「%s」已被用户拒绝，不能改验收标准", d.Code, r.Code, brief(rejectedTitle, 40)))
	}
	if approvedCount > 0 {
		return nil
	}
	if matchedApproval {
		return huma.Error403Forbidden(fmt.Sprintf("%s 中指向 %s 的批准子点尚未获用户批准，不能改验收标准。%s", d.Code, r.Code, editApprovalHint(r)))
	}
	if matchedAny {
		return huma.Error403Forbidden(fmt.Sprintf("%s 中指向 %s 的子点不是批准类（approval = true），不能用来批准改验收标准。%s", d.Code, r.Code, editApprovalHint(r)))
	}
	return huma.Error403Forbidden(fmt.Sprintf("%s 中没有指向 %s 的批准类子点，不能用来批准改验收标准。%s", d.Code, r.Code, editApprovalHint(r)))
}

var editLabels = map[string]string{"title": "标题", "detail": "描述", "acceptance": "验收标准", "priority": "优先级", "kind": "类型"}

func kindLabel(k string) string {
	if k == "design" {
		return "设计类"
	}
	return "普通"
}

func (h *Hub) registerAgentEdit(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-edit-requirement", Method: http.MethodPost, Path: "/api/agent/requirements/{ref}/edit", Tags: []string{"agent"},
		Summary: "Agent 改需求的标题 / 描述 / 验收标准 / 优先级 / 类型，时间线留下改前改后（R-134）"},
		func(ctx context.Context, in *editIn) (*reqOut, error) {
			cur, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			b := in.Body
			x, err := h.editCheck(ctx, cur, b.SessionKey)
			if err != nil {
				return nil, err
			}
			next := cur
			var changes []store.FieldChange
			add := func(field, before, after string) {
				if before != after {
					changes = append(changes, store.FieldChange{Field: field, Label: editLabels[field], Before: before, After: after})
				}
			}
			if b.Title != nil {
				t := store.CleanTitle(*b.Title)
				if t == "" {
					return nil, huma.Error400BadRequest("标题不能为空")
				}
				add("title", cur.Title, t)
				next.Title = t
			}
			if b.Detail != nil {
				add("detail", cur.Detail, *b.Detail)
				next.Detail = *b.Detail
			}
			if b.Acceptance != nil {
				add("acceptance", cur.Acceptance, *b.Acceptance)
				next.Acceptance = *b.Acceptance
			}
			if b.Priority != nil && *b.Priority != "" {
				add("priority", cur.Priority, *b.Priority)
				next.Priority = *b.Priority
			}
			if b.Kind != nil && *b.Kind != "" {
				k := ""
				if *b.Kind == "design" {
					k = "design"
				}
				if k != cur.Kind {
					changes = append(changes, store.FieldChange{Field: "kind", Label: editLabels["kind"], Before: kindLabel(cur.Kind), After: kindLabel(k)})
				}
				next.Kind = *b.Kind
			}
			if len(changes) == 0 {
				return nil, huma.Error400BadRequest(fmt.Sprintf("没有要改的内容：给出 title / detail / acceptance / priority / kind 中至少一项，且与 %s 现在的不同", cur.Code))
			}
			approval := ""
			if next.Acceptance != cur.Acceptance && (cur.Status == store.ReqInProgress || cur.Status == store.ReqBlocked || cur.Status == store.ReqReview) {
				if err := h.editApproved(ctx, cur, b.Approval); err != nil {
					return nil, err
				}
				approval = strings.TrimSpace(b.Approval)
			}
			from, err := h.fromDecision(ctx, b.FromDecision) // 依据的决策（R-241），先校验再改
			if err != nil {
				return nil, err
			}
			next.Status = "" // 只改内容，不动状态
			if _, err := h.store.UpdateRequirement(ctx, next); err != nil {
				return nil, apiErr(err)
			}
			names := make([]string, 0, len(changes))
			for _, c := range changes {
				names = append(names, c.Label)
			}
			note := "改了" + strings.Join(names, "、")
			if r := strings.TrimSpace(b.Reason); r != "" {
				note += "：" + r
			}
			if approval != "" {
				if d, err := h.store.GetDecision(ctx, approval); err == nil {
					approval = d.Code
				}
				note += "（验收标准已获用户批准 " + approval + "）"
				if from == "" {
					from = approval
				}
			}
			if _, err := h.store.CreateEdit(ctx, cur, x.Key, x.Role, note, from, changes); err != nil {
				return nil, apiErr(err)
			}
			r, err := h.store.GetRequirement(ctx, cur.ID)
			if err != nil {
				return nil, apiErr(err)
			}
			h.tellEdited(ctx, r, x, note)
			// 订阅了这条需求的会话（R-249 P4）：改了验收标准要动手，别的字段只告知；tellEdited 已告诉过的不重复送
			ev := evDetail
			if next.Acceptance != cur.Acceptance {
				ev = evAcceptance
			}
			h.reqEvent(ctx, r, ev, x.Key, "改了"+strings.Join(names, "、"))
			h.broker.publish("requirements", "sessions", "plans")
			return &reqOut{Body: r}, nil
		})
}

// tellEdited：需求有别的会话在做（进行中 / 阻塞）时，告诉它们内容被改了，按新的内容做。
func (h *Hub) tellEdited(ctx context.Context, r store.Requirement, by store.Session, note string) {
	if r.Status != store.ReqInProgress && r.Status != store.ReqBlocked {
		return
	}
	who := roles.Label(by.Role)
	if who == "" {
		who = "会话"
	}
	msg := fmt.Sprintf("%s「%s」被 %s %s %s，按新的内容做（req_get %s 查看）。", r.Code, brief(r.Title, 40), who, by.Key, note, r.Code)
	for _, k := range r.Sessions {
		if k == by.Key {
			continue
		}
		s, err := h.store.GetSession(ctx, k)
		if err != nil || s.State == store.StateEnded || s.State == store.StateLost || s.DoneAt != nil {
			continue
		}
		if _, err := h.tell(ctx, k, r.ProjectID, r.ID, msg); err != nil {
			h.log.Warn("通知需求被修改失败", "err", err)
		}
	}
}
