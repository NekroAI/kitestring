package hub

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 改需求内容（R-134）：Agent 可以改标题、描述、验收标准、优先级、类型。规则：
//   - 谁能改：关联了这条需求的会话（创建者建需求时自动关联）、同项目的 主调度 / 主助理；其他会话（包括没关联的 Dev）拒绝；
//   - 已完成、已搁置的需求不能改；
//   - 进行中 / 阻塞 / 待验收时改验收标准要有用户本人的依据（R-593）：user_said = 用户原话（本会话 30 分钟内有用户亲手输入），
//     或 approval = 用户本人答过、挂在这条需求上的决策；都没有就先请用户批准，免得 Agent 悄悄放宽验收标准；
//     按依据改的修改在时间线上标明依据，用户可以一键撤回；草稿 / 待开始可以直接改；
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
		Approval   string  `json:"approval,omitempty" doc:"进行中 / 受阻 / 待验收时改验收标准的依据之一：用户本人答过、挂在该需求上的决策编号（D-x，不限批准类，含多点决策与附言；R-471、R-593）；与 user_said 二选一"`
		UserSaid   string  `json:"user_said,omitempty" doc:"进行中 / 受阻 / 待验收时改验收标准的依据之一：用户在对话里说这次改动的原话（R-593，最长 1000 字）；要求本会话 30 分钟内有用户亲手输入；与 approval 二选一"`
		// R-241：这次修改依据的决策，时间线上连在那条决策下面（因此改了…）；带了 approval 时就是它，可不写
		FromDecision string `json:"from_decision,omitempty" doc:"这次修改是按哪条决策的答复改的（D-x）：时间线上连在那条决策下面；带了 approval 时默认就是它"`
	}
}

// editApprovalHint 是进行中之后改验收标准被拒时给的下一步：三种依据的用法（R-593，D-9957）。
func editApprovalHint(r store.Requirement) string {
	return fmt.Sprintf(`改验收标准要有用户本人的依据，三选一：
① 用户在对话里说清了怎么改：带上用户原话改，req_edit {"ref": "%s", "acceptance": "……", "user_said": "用户原话"}（ks：ks req edit %s --acceptance ... --user-said "用户原话"）；要求本会话 %d 分钟内有用户亲手输入（自动消息、resume、compact、换班首轮不算），只摘用户说这次改动的原话，不要转述或补充；
② 用户在挂在 %s 上的决策里答过（不限批准类，含多点决策和附言；主助理代答、已撤回、用户拒绝的不算）：approval 填该决策编号，req_edit {"ref": "%s", "acceptance": "……", "approval": "D-x"}（ks：--approval D-x）；
③ 都没有（包括会话自己想改、用户没说过的）：先请用户批准，decision_raise {"requirement": "%s", "approval": true, "question": "%s 的验收标准要改成下面这样，批准吗？", "context": "原验收标准：……\n新验收标准：……\n为什么改：……"}（多点决策可用批准子点，跨需求时子点写 "requirement": "%s"），用户批准后按 ② 带 approval 再改。
按 ①② 改的会在时间线上标明依据，用户可以一键撤回。`,
		r.Code, r.Code, int(editSaidWindow/time.Minute), r.Code, r.Code, r.Code, r.Code, r.Code)
}

// 按用户原话改（R-593，D-9957）：会话带上用户原话，Hub 只认本会话 editSaidWindow 内有用户亲手输入
// （sessions.last_user_input_at，R-438：已排除自动消息、resume、compact、换班首轮）；原话最长 editSaidMax 字，超了整条拒收（原则 13）。
const (
	editSaidWindow = 30 * time.Minute
	editSaidMax    = 1000
)

// editUserSaid 检查调用会话 x 能不能凭 said 改验收标准。
func editUserSaid(r store.Requirement, x store.Session, said string, now time.Time) error {
	if n := utf8.RuneCountInString(said); n > editSaidMax {
		return huma.Error400BadRequest(fmt.Sprintf("user_said 最长 %d 字，这次 %d 字：只摘用户说这次改动的那几句原话", editSaidMax, n))
	}
	at := x.LastUserInputAt
	switch {
	case at == nil || at.IsZero():
		return huma.Error403Forbidden(fmt.Sprintf("本会话没有用户亲手输入的记录（自动消息、resume、compact、换班首轮不算），不能按用户原话改 %s 的验收标准。\n%s", r.Code, editApprovalHint(r)))
	case at.After(now.Add(time.Minute)):
		return huma.Error403Forbidden(fmt.Sprintf("本会话最近一次用户输入的时间晚于现在，无法核实，不能按用户原话改 %s 的验收标准。\n%s", r.Code, editApprovalHint(r)))
	case now.Sub(*at) > editSaidWindow:
		return huma.Error403Forbidden(fmt.Sprintf("本会话最近一次用户亲手输入在 %d 分钟前，超过 %d 分钟，不能按用户原话改 %s 的验收标准；用户重新说过后再改，或按下面其他依据改。\n%s",
			int(now.Sub(*at)/time.Minute), int(editSaidWindow/time.Minute), r.Code, editApprovalHint(r)))
	}
	return nil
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

// editApproved 检查 ref 能不能作为 r 进行中之后改验收标准的依据（R-134、R-471、R-593）：
// 必须是用户本人答过、挂在 r 上的决策（不限批准类，含多点决策与附言）；主助理代答（未被用户推翻）、
// 已撤回 / 关闭 / 超时 / 作废、用户拒绝的不算；修改、放行、团队消息等记录和各类申请（凭据、改状态等）不是决策，不算。
//   - 单点决策：挂在 r 上，用户已答复；批准类须用户批准（verdict = approved），其它类不能被拒绝；
//   - 多点决策：至少一个子点指向 r（子点写了 requirement 只认它，没写继承顶层）；整条未被拒绝；
//     指向 r 的批准子点中无一被拒绝，有批准子点时至少一个已明确批准。
func (h *Hub) editApproved(ctx context.Context, r store.Requirement, ref string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return huma.Error403Forbidden(fmt.Sprintf("%s 已在%s，改验收标准要有用户的依据。\n%s", r.Code, map[string]string{store.ReqInProgress: "进行中", store.ReqBlocked: "受阻", store.ReqReview: "待验收"}[r.Status], editApprovalHint(r)))
	}
	d, err := h.store.GetDecision(ctx, ref)
	if err != nil {
		return huma.Error400BadRequest(fmt.Sprintf("找不到决策 %s。\n%s", ref, editApprovalHint(r)))
	}
	if d.Kind != store.KindDecision {
		return huma.Error403Forbidden(fmt.Sprintf("%s 不是用户答复的决策（是修改、放行、留言或消息记录），不能作为改验收标准的依据。\n%s", d.Code, editApprovalHint(r)))
	}
	if d.RequestKind != "" {
		return huma.Error403Forbidden(fmt.Sprintf("%s 是会话的申请（凭据、改状态、开会话等），不是对需求内容的决策，不能作为改验收标准的依据。\n%s", d.Code, editApprovalHint(r)))
	}
	if r.ProjectID != "" && d.ProjectID != "" && d.ProjectID != r.ProjectID {
		return huma.Error403Forbidden(fmt.Sprintf("%s 不属于 %s 所在的项目，不能作为改验收标准的依据。\n%s", d.Code, r.Code, editApprovalHint(r)))
	}
	switch {
	case len(d.Points) == 0 && d.RequirementID != r.ID:
		return huma.Error403Forbidden(fmt.Sprintf("%s 不是 %s 上的决策，不能作为改验收标准的依据。\n%s", d.Code, r.Code, editApprovalHint(r)))
	case d.Status == store.DecPending:
		return huma.Error403Forbidden(fmt.Sprintf("%s 用户还没答复，等用户答复后再改", d.Code))
	case d.Status == store.DecClosed || d.TimedOut || d.Voided || d.AnsweredAt == nil:
		return huma.Error403Forbidden(fmt.Sprintf("%s 已撤回、关闭或失效，不能作为改验收标准的依据。\n%s", d.Code, editApprovalHint(r)))
	case d.ProxyBy != "" && d.OverriddenAt == nil:
		return huma.Error403Forbidden(fmt.Sprintf("%s 是主助理代答的，改验收标准要用户本人答过的决策。\n%s", d.Code, editApprovalHint(r)))
	case d.Verdict == store.VerdictRejected:
		return huma.Error403Forbidden(fmt.Sprintf("用户没有批准 %s（答复：%s），不能改验收标准", d.Code, brief(d.Answer, 60)))
	}
	if len(d.Points) == 0 {
		if d.Approval && d.Verdict != store.VerdictApproved { // 批准类读结论字段，不看答复文字（R-239）
			return huma.Error403Forbidden(fmt.Sprintf("用户没有批准 %s（答复：%s），不能改验收标准", d.Code, brief(d.Answer, 60)))
		}
		return nil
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
	switch {
	case !matchedAny:
		return huma.Error403Forbidden(fmt.Sprintf("%s 中没有指向 %s 的子点，不能作为改验收标准的依据。\n%s", d.Code, r.Code, editApprovalHint(r)))
	case rejectedTitle != "":
		return huma.Error403Forbidden(fmt.Sprintf("%s 中指向 %s 的批准子点「%s」已被用户拒绝，不能改验收标准", d.Code, r.Code, brief(rejectedTitle, 40)))
	case matchedApproval && approvedCount == 0:
		return huma.Error403Forbidden(fmt.Sprintf("%s 中指向 %s 的批准子点尚未获用户批准，不能改验收标准。\n%s", d.Code, r.Code, editApprovalHint(r)))
	}
	return nil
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
			approval, said := strings.TrimSpace(b.Approval), strings.TrimSpace(b.UserSaid)
			if approval != "" && said != "" {
				return nil, huma.Error400BadRequest("approval 和 user_said 只填一个：用户在对话里说的带原话（user_said），用户在决策里答过的带决策编号（approval）")
			}
			var basis store.EditBasis
			if next.Acceptance != cur.Acceptance && (cur.Status == store.ReqInProgress || cur.Status == store.ReqBlocked || cur.Status == store.ReqReview) {
				if said != "" {
					if err := editUserSaid(cur, x, said, time.Now().UTC()); err != nil {
						return nil, err
					}
					basis = store.EditBasis{Kind: store.EditBasisSaid, Said: said}
				} else {
					if err := h.editApproved(ctx, cur, approval); err != nil {
						return nil, err
					}
					if d, err := h.store.GetDecision(ctx, approval); err == nil {
						approval = d.Code
					}
					basis = store.EditBasis{Kind: store.EditBasisDecision, Decision: approval}
				}
			} else {
				approval = "" // 不需要依据时不记（沿用 R-134：草稿 / 待开始、没改验收标准时 approval 不起作用）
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
			switch basis.Kind {
			case store.EditBasisDecision:
				note += "（按 " + approval + " 改）"
				if from == "" {
					from = approval
				}
			case store.EditBasisSaid:
				note += "（按用户原话改）"
			}
			if _, err := h.store.CreateEdit(ctx, cur, x.Key, x.Role, note, from, changes, basis); err != nil {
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

// editWithdrawnReason 是用户撤回修改后写在那条修改记录上的说明（R-593）。
const editWithdrawnReason = "用户撤回，已恢复改前的内容"

// registerEditWithdraw：用户在需求时间线上一键撤回按依据（用户原话 / 用户答过的决策）改的修改（R-593）。
// 只在网页路由上挂：会话不能替用户撤回。改后的字段之后又被改过时拒绝，免得覆盖掉后来的修改。
func (h *Hub) registerEditWithdraw(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "withdraw-requirement-edit", Method: http.MethodPost, Path: "/api/requirements/{ref}/edits/{code}/withdraw", Tags: []string{"requirements"},
		Summary: "撤回会话按你的原话或决策做的修改：恢复改前的内容，修改记录标为已撤回，并通知改的会话（R-593）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Code string `path:"code" doc:"修改记录的编号（D-x）"`
		}) (*reqOut, error) {
			r, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			d, err := h.store.GetDecision(ctx, in.Code)
			if err != nil || d.Kind != store.KindEdit || d.RequirementID != r.ID {
				return nil, huma.Error404NotFound(fmt.Sprintf("%s 上没有修改记录 %s", r.Code, in.Code))
			}
			basis, ok := store.EditBasisOf(d)
			if !ok {
				return nil, huma.Error400BadRequest(fmt.Sprintf("%s 不是按原话或决策做的修改，不能一键撤回，可直接编辑需求", d.Code))
			}
			if d.CloseReason != "" {
				return nil, huma.Error409Conflict(fmt.Sprintf("%s 已撤回", d.Code))
			}
			changes := store.EditChanges(d)
			next := r
			next.Status = "" // 只改内容，不动状态
			var names []string
			for _, c := range changes {
				var now string
				switch c.Field {
				case "title":
					now, next.Title = r.Title, c.Before
				case "detail":
					now, next.Detail = r.Detail, c.Before
				case "acceptance":
					now, next.Acceptance = r.Acceptance, c.Before
				case "priority":
					now, next.Priority = r.Priority, c.Before
				case "kind":
					now = kindLabel(r.Kind)
					next.Kind = "feature"
					if c.Before == kindLabel("design") {
						next.Kind = "design"
					}
				default:
					continue
				}
				if now != c.After {
					return nil, huma.Error409Conflict(fmt.Sprintf("%s之后又改过，不能一键撤回 %s，可直接编辑需求", c.Label, d.Code))
				}
				names = append(names, c.Label)
			}
			if len(names) == 0 {
				return nil, huma.Error400BadRequest(fmt.Sprintf("%s 没有可恢复的内容", d.Code))
			}
			if ok, err := h.store.WithdrawEdit(ctx, d.ID, editWithdrawnReason); err != nil {
				return nil, apiErr(err)
			} else if !ok {
				return nil, huma.Error409Conflict(fmt.Sprintf("%s 已撤回", d.Code))
			}
			if _, err := h.store.UpdateRequirement(ctx, next); err != nil {
				return nil, apiErr(err)
			}
			r2, err := h.store.GetRequirement(ctx, r.ID)
			if err != nil {
				return nil, apiErr(err)
			}
			h.tellEditWithdrawn(ctx, r2, d, basis, names)
			ev := evDetail
			if r2.Acceptance != r.Acceptance {
				ev = evAcceptance
			}
			h.reqEvent(ctx, r2, ev, d.AssignedBy, "撤回了 "+d.Code+" 的修改，"+strings.Join(names, "、")+"恢复为改前的内容")
			h.broker.publish("requirements", "sessions", "decisions", "plans")
			return &reqOut{Body: r2}, nil
		})
}

// tellEditWithdrawn：告诉改的会话（以及在做这条需求的其他会话）修改被用户撤回了，按恢复后的内容做。
func (h *Hub) tellEditWithdrawn(ctx context.Context, r store.Requirement, d store.Decision, basis store.EditBasis, names []string) {
	how := "按用户原话"
	if basis.Kind == store.EditBasisDecision {
		how = "按 " + basis.Decision
	}
	fields := strings.Join(names, "、")
	told := map[string]bool{}
	if k := d.AssignedBy; k != "" {
		told[k] = true
		msg := fmt.Sprintf("%s「%s」：用户撤回了你%s做的修改 %s，%s已恢复为改前的内容。按恢复后的内容做，不要再按那次修改改回去；要改先和用户确认（req_get %s 查看）。", r.Code, brief(r.Title, 40), how, d.Code, fields, r.Code)
		if _, err := h.tell(ctx, k, r.ProjectID, r.ID, msg); err != nil {
			h.log.Warn("通知修改被撤回失败", "err", err)
		}
	}
	if r.Status != store.ReqInProgress && r.Status != store.ReqBlocked {
		return
	}
	msg := fmt.Sprintf("%s「%s」：用户撤回了 %s（%s改），%s已恢复为改前的内容，按恢复后的内容做（req_get %s 查看）。", r.Code, brief(r.Title, 40), d.Code, how, fields, r.Code)
	for _, k := range r.Sessions {
		if told[k] {
			continue
		}
		s, err := h.store.GetSession(ctx, k)
		if err != nil || s.State == store.StateEnded || s.State == store.StateLost || s.DoneAt != nil {
			continue
		}
		if _, err := h.tell(ctx, k, r.ProjectID, r.ID, msg); err != nil {
			h.log.Warn("通知修改被撤回失败", "err", err)
		}
	}
}
