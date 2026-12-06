package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/timefmt"
	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 授权窗口（R-163）：你不在时在网页上授权主助理会话，到期前代你答复决策。规则：
//   - 窗口按项目开，同一项目同时只有一个；有到期时间（最长 24 小时）和范围（最高风险档：low 或 medium）；随时可撤销，到期自动失效。
//   - 只有被授权的那个主助理会话能代答，别的身份、别的会话一律拒绝；必须写理由，并给出自己的风险判断——
//     风险档只升不降：取提问方标的和参谋判断中更高的一档，超出窗口范围就拒绝。提问方没标风险档按 high 算。
//   - 硬规则永不代答（R-210 起见 hardrule.go）：批准方案 / 计划（approval）、设计选型（选项或要决策的点带效果图）、提问方标了 hard 的、
//     主助理 hard_check 没填 none 的、兜底词命中的（拿不准）、非决策类、已答复 / 已关闭、参谋自己提的；
//     要决策的点（points）整体判定，任何一点命中硬规则整条都不代答。验收、批准计划本来不走决策接口，代答碰不到。
//   - 代答留痕在决策上（谁、理由、风险档、原文、时间），网页标「主助理代答」；你可以推翻（重新作答），更正会送回提问方。
//   - 窗口开着时，参谋可以代答的决策先不推送通知（不吵醒你），但仍留在收件箱里；参谋答了就移走。

const grantMaxSpan = 24 * time.Hour

// proxyHard 返回 d 命中的硬规则或不能代答的原因；adv 是参谋的会话键。没命中时为空。
func proxyHard(d store.Decision, adv string) string {
	owner := d.OriginSession
	if owner == "" {
		owner = d.SessionKey
	}
	switch {
	case d.RequestKind == store.RequestToolPermission:
		return "越界操作授权请求仅限用户本人批准，主助理不可代批"
	case d.Kind != store.KindDecision:
		return "这不是决策，不能代答"
	case d.Status == store.DecClosed:
		return d.Code + " 已关闭"
	case d.Status != store.DecPending:
		return d.Code + " 已经答复过了，不能再代答"
	case owner != "" && owner == adv:
		return "参谋自己提的决策不能自己代答"
	}
	return hardOf(d)
}

// proxyQuiet：d 所在项目有生效中的窗口、d 不命中硬规则也不「拿不准」、提问方标的风险档在范围内——参谋可以代答，先不推送。
func (h *Hub) proxyQuiet(ctx context.Context, d store.Decision) bool {
	if d.ProjectID == "" {
		return false
	}
	g, err := h.proxyGrant(ctx, d.ProjectID)
	if err != nil {
		return false
	}
	return proxyHard(d, g.SessionKey) == "" && unsureOf(d) == "" && store.RiskRank(store.NormRisk(d.Risk)) <= store.RiskRank(g.MaxRisk)
}

// proxyCheck 检查 caller 能不能代答 d，返回生效的风险档（提问方与参谋判断中更高的一档）。
func (h *Hub) proxyCheck(ctx context.Context, d store.Decision, caller, advRisk, reason, hardCheck string) (store.Session, string, error) {
	if caller == "" {
		return store.Session{}, "", huma.Error400BadRequest("代答要知道是哪个会话：请带上 session_key")
	}
	x, err := h.store.GetSession(ctx, caller)
	if err != nil {
		return x, "", apiErr(err)
	}
	if x.Role != roles.Aide {
		return x, "", huma.Error403Forbidden(notAide("代答决策", x.Role) + "；要用户决策的事请等用户答复")
	}
	if d.ProjectID == "" || d.ProjectID != x.ProjectID {
		return x, "", huma.Error403Forbidden(d.Code + " 不属于你所在的项目，不能代答")
	}
	if a, aerr := h.store.ActiveAway(ctx); aerr == nil && a.Scope == store.AwayScopeNone {
		return x, "", huma.Error403Forbidden("用户正在离开，这次选的是「不代答」：决策都留给用户；待验收的需求照常写验收建议，要用户尽快看的用 ks away escalate 推给用户")
	}
	g, err := h.proxyGrant(ctx, d.ProjectID)
	if err != nil {
		return x, "", huma.Error403Forbidden("用户没有开授权窗口，或窗口已到期 / 已撤销：不能代答，等用户答复")
	}
	if g.SessionKey != caller {
		return x, "", huma.Error403Forbidden("用户的授权窗口给的是另一个会话，你不能代答")
	}
	if why := proxyHard(d, caller); why != "" {
		return x, "", huma.Error403Forbidden("硬规则，不能代答：" + why + "；留给用户")
	}
	if w := unsureOf(d); w != "" {
		return x, "", huma.Error403Forbidden(fmt.Sprintf("拿不准，不能代答：%s 的问题或选项里提到「%s」，可能涉及硬规则，留给用户", d.Code, w))
	}
	switch advRisk {
	case store.RiskLow, store.RiskMedium, store.RiskHigh:
	default:
		return x, "", huma.Error400BadRequest("代答要写你自己的风险判断：risk = low / medium / high（产品方向、设计选型、语义 / 接口 / 权限变更、不可逆或对外操作都是 high）")
	}
	eff := store.MaxRisk(d.Risk, advRisk)
	if store.RiskRank(eff) > store.RiskRank(g.MaxRisk) {
		src := "你的判断"
		if store.RiskRank(store.NormRisk(d.Risk)) >= store.RiskRank(advRisk) {
			src = "提问方标的"
			if d.Risk == "" {
				src = "提问方没标风险档，按高风险算"
			}
		}
		return x, "", huma.Error403Forbidden(fmt.Sprintf("超出授权范围：%s 按%s（%s），用户只授权代答到%s；留给用户", d.Code, riskZh[eff], src, riskZh[g.MaxRisk]))
	}
	if strings.TrimSpace(reason) == "" {
		return x, "", huma.Error400BadRequest("代答必须写理由：reason（ks 用 --reason），说明为什么这样答、为什么不必等用户")
	}
	switch hardCheck = strings.TrimSpace(hardCheck); {
	case hardCheck == "none":
	case hardKinds[hardCheck] != "":
		return x, "", huma.Error403Forbidden(fmt.Sprintf("硬规则，不能代答：你判断 %s 属于「%s」，只由用户决策；留给用户", d.Code, hardKinds[hardCheck]))
	default:
		return x, "", huma.Error400BadRequest("代答前要核对硬规则：hard_check = none 表示不属于以下任何一类；属于其中一类就不要代答，留给用户。旧版 MCP 没有 hard_check 参数：请用 ks decision answer --hard-check none，或用 /mcp 重连。" + hardKindsDoc)
	}
	return x, eff, nil
}

// proxyText 是送给提问方的答复：参谋代答时注明是代答；你推翻后写明更正、以你的为准。
// 批准类决策选了「拒绝」时写明是用户明确拒绝（R-176）。
func proxyText(d store.Decision) string {
	d.Answer = approvalText(d)
	if d.AnswerReason != "" && (d.ProxyBy == "" || d.OverriddenAt != nil) {
		d.Answer += "\n用户的理由：" + d.AnswerReason // 用户亲手作答时附的一句话理由（R-157），随答复送给 Agent
	}
	if d.ProxyBy == "" {
		return d.Answer
	}
	if d.OverriddenAt != nil {
		return fmt.Sprintf("更正：用户推翻了参谋的代答（原代答：%s），以此为准：%s", brief(d.ProxyAnswer, 80), d.Answer)
	}
	return fmt.Sprintf("（参谋代答）%s\n（用户开了授权窗口，由主助理代为答复；理由：%s。用户可能事后推翻，届时会送来更正）", d.Answer, brief(d.ProxyReason, 80))
}

type grantsOut struct {
	Body struct {
		Grants  []store.Grant    `json:"grants" doc:"授权窗口（新的在前）：生效中、已撤销、已到期都在"`
		Proxied []store.Decision `json:"proxied" doc:"参谋代答过的决策（新的在前）"`
	}
}

type grantOut struct{ Body store.Grant }

func (h *Hub) registerGrantWeb(api huma.API) {
	tag := []string{"grants"}
	huma.Register(api, huma.Operation{OperationID: "list-grants", Method: http.MethodGet, Path: "/api/grants", Tags: tag, Summary: "授权窗口与代答记录（R-163）"},
		func(ctx context.Context, in *struct {
			ProjectID  string `query:"project_id" doc:"只看这个项目；不填为全部"`
			ProjectIDs string `query:"project_ids" doc:"多个项目 ID（逗号分隔，R-510）"`
			SpaceID    string `query:"space_id" doc:"工作空间 ID（R-510）"`
		}) (*grantsOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			out := &grantsOut{}
			if restricted && len(pids) == 0 {
				out.Body.Grants, out.Body.Proxied = []store.Grant{}, []store.Decision{}
				return out, nil
			}
			single := ""
			if restricted && len(pids) == 1 {
				single = pids[0]
			}
			grants, err := h.store.ListGrants(ctx, single, 50)
			if err != nil {
				return nil, err
			}
			proxied, err := h.store.ProxiedDecisions(ctx, single, 100)
			if err != nil {
				return nil, err
			}
			if restricted && len(pids) > 1 {
				allow := toIDSet(pids)
				fg := make([]store.Grant, 0, len(grants))
				for _, g := range grants {
					if allow[g.ProjectID] {
						fg = append(fg, g)
					}
				}
				grants = fg
				fp := make([]store.Decision, 0, len(proxied))
				for _, d := range proxied {
					if allow[d.ProjectID] {
						fp = append(fp, d)
					}
				}
				proxied = fp
			}
			out.Body.Grants, out.Body.Proxied = grants, proxied
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "create-grant", Method: http.MethodPost, Path: "/api/grants", Tags: tag, Summary: "开一个授权窗口（R-163）"},
		func(ctx context.Context, in *struct {
			Body struct {
				ProjectID  string    `json:"project_id" minLength:"1"`
				SessionKey string    `json:"session_key" minLength:"1" doc:"被授权的主助理会话"`
				ExpiresAt  time.Time `json:"expires_at" doc:"到期时间（最长 24 小时后）"`
				MaxRisk    string    `json:"max_risk" enum:"low,medium" doc:"可代答的最高风险档"`
			}
		}) (*grantOut, error) {
			b := in.Body
			x, err := h.store.GetSession(ctx, b.SessionKey)
			if err != nil {
				return nil, huma.Error400BadRequest("找不到这个会话")
			}
			if x.Role != roles.Aide {
				return nil, huma.Error400BadRequest("只能授权本项目的主助理（ks role aide）；代答已从顾问移到主助理")
			}
			if x.ProjectID != b.ProjectID {
				return nil, huma.Error400BadRequest("这个主助理会话不在该项目里")
			}
			if x.State == store.StateEnded || x.State == store.StateLost || x.DoneAt != nil {
				return nil, huma.Error400BadRequest("这个主助理会话已结束")
			}
			now := time.Now()
			if !b.ExpiresAt.After(now) {
				return nil, huma.Error400BadRequest("到期时间要晚于现在")
			}
			if b.ExpiresAt.Sub(now) > grantMaxSpan+time.Minute {
				return nil, huma.Error400BadRequest("授权最长 24 小时")
			}
			g, err := h.openGrant(ctx, b.ProjectID, b.SessionKey, b.MaxRisk, b.ExpiresAt, "", "")
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			h.broker.publish("grants", "decisions")
			return &grantOut{Body: g}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "revoke-grant", Method: http.MethodPost, Path: "/api/grants/{ref}/revoke", Tags: tag, Summary: "撤销授权窗口（R-163）"},
		func(ctx context.Context, in *struct {
			Ref string `path:"ref"`
		}) (*grantOut, error) {
			g, err := h.store.RevokeGrant(ctx, in.Ref)
			if err != nil {
				if err == store.ErrNotFound {
					return nil, apiErr(err)
				}
				return nil, huma.Error400BadRequest(err.Error())
			}
			h.tellGrant(ctx, g, fmt.Sprintf("用户撤销了授权窗口 %s：从现在起不能再代答决策。", g.Code))
			h.onSettingsChanged(ctx, g.ProjectID, fmt.Sprintf("用户撤销了授权窗口 %s（授权给%s），不能再代答决策。", g.Code, h.actorName(ctx, g.SessionKey)), g.SessionKey)
			h.broker.publish("grants", "decisions")
			return &grantOut{Body: g}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "override-decision", Method: http.MethodPost, Path: "/api/decisions/{ref}/override", Tags: []string{"decisions"}, Summary: "推翻参谋的代答：以你的答复为准，更正送回提问方（R-163）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				Answer     string   `json:"answer" doc:"你的答复；有要决策的点时是附言，可空"`
				Files      []string `json:"files,omitempty" doc:"附件 ID"`
				Choices    []int    `json:"choices,omitempty" doc:"要决策的点：逐点选第几个（从 0 开始）"`
				PointNotes []string `json:"point_notes,omitempty" doc:"要决策的点：逐点附言（R-433）"`
				Reject     bool     `json:"reject,omitempty"`
				Reason     string   `json:"reason,omitempty" doc:"可选的一句话理由（R-157）"`
				Verdict    string   `json:"verdict,omitempty" enum:"approved,rejected" doc:"批准类决策：批准还是拒绝（R-239）"`
			}
		}) (*decisionOut, error) {
			d0, err := h.store.GetDecision(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			if d0.ProxyBy == "" {
				return nil, huma.Error400BadRequest(d0.Code + " 不是参谋代答的，直接作答即可")
			}
			if d0.Status == store.DecClosed {
				return nil, huma.Error400BadRequest(d0.Code + " 已关闭")
			}
			files, err := h.store.ResolveFiles(ctx, in.Body.Files)
			if err != nil {
				return nil, err
			}
			answer, choices, pointNotes := in.Body.Answer, []int(nil), []string(nil)
			if len(d0.Points) > 0 && (len(in.Body.Choices) > 0 || in.Body.Reject) {
				if answer, err = pointsAnswer(d0, in.Body.Choices, in.Body.PointNotes, in.Body.Answer, in.Body.Reject); err != nil {
					return nil, huma.Error400BadRequest(err.Error())
				}
				if !in.Body.Reject {
					choices = in.Body.Choices
					pointNotes = in.Body.PointNotes
				}
			}
			d, err := h.store.AnswerDecisionPoints(ctx, d0.ID, answer, files, choices, pointNotes, in.Body.Reason, answerVerdict(in.Body.Verdict, in.Body.Reject))
			if err != nil {
				return nil, apiErr(err)
			}
			h.decisionsChanged(ctx, d)
			h.awayUser(ctx, "override", d.ProjectID, d.Code, d.Question, brief(d.Answer, 80)) // 离开期间你在哪台设备上推翻的（R-210）
			h.watchDecisionAnswered(ctx, d, "")                                               // 用户推翻代答也是作答（R-249 P4）
			if x, err := h.store.GetSession(ctx, d.ProxyBy); err == nil && x.State != store.StateEnded && x.DoneAt == nil {
				if _, err := h.tellQuiet(ctx, x.Key, d.ProjectID, d.RequirementID, fmt.Sprintf("你代答的 %s「%s」被用户推翻了：你答的是「%s」，用户改为「%s」。更正已送给提问方。", d.Code, brief(d.Question, 40), brief(d.ProxyAnswer, 40), brief(d.Answer, 60))); err != nil {
					h.log.Warn("通知参谋代答被推翻失败", "err", err)
				}
			}
			return &decisionOut{Body: d}, nil
		})
}

// tellGrant 给被授权的主助理 会话送一句说明（走团队消息，不进你的收件箱）。
func (h *Hub) tellGrant(ctx context.Context, g store.Grant, text string) {
	if _, err := h.tellQuiet(ctx, g.SessionKey, g.ProjectID, "", text); err != nil { // 只告知（R-227）
		h.log.Warn("通知参谋授权变化失败", "err", err)
	}
}

type agentGrantOut struct {
	Body struct {
		Grant  *store.Grant `json:"grant,omitempty" doc:"会话所在项目当前生效中的授权窗口；没有时为空"`
		Mine   bool         `json:"mine" doc:"这个窗口是不是授权给调用者的"`
		Notice string       `json:"notice"`
	}
}

func (h *Hub) registerAgentGrant(api huma.API) {
	tag := []string{"agent"}
	huma.Register(api, huma.Operation{OperationID: "agent-get-grant", Method: http.MethodGet, Path: "/api/agent/grant", Tags: tag, Summary: "查看本项目当前的授权窗口（R-163）"},
		func(ctx context.Context, in *struct {
			SessionKey string `query:"session_key"`
		}) (*agentGrantOut, error) {
			out := &agentGrantOut{}
			x, err := h.store.GetSession(ctx, in.SessionKey)
			if err != nil {
				return nil, apiErr(err)
			}
			g, err := h.proxyGrant(ctx, x.ProjectID)
			if err != nil {
				out.Body.Notice = "本项目没有生效中的授权窗口：决策都等用户答复"
				return out, nil
			}
			out.Body.Grant, out.Body.Mine = &g, g.SessionKey == x.Key
			out.Body.Notice = fmt.Sprintf("授权窗口 %s 生效中：至 %s，可代答%s以内的决策", g.Code, timefmt.Abs(g.ExpiresAt), riskZh[g.MaxRisk])
			if !out.Body.Mine {
				out.Body.Notice += "（授权给的是另一个会话，你不能代答）"
			}
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-answer-decision", Method: http.MethodPost, Path: "/api/agent/decisions/{ref}/answer", Tags: tag, Summary: "参谋在用户的授权窗口内代答决策（R-163）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				SessionKey string `json:"session_key,omitempty"`
				Answer     string `json:"answer,omitempty" doc:"答复；有要决策的点时是附言，可空"`
				Reason     string `json:"reason" doc:"为什么这样答、为什么不必等用户（必填）"`
				Risk       string `json:"risk" doc:"你自己的风险判断：low / medium / high（必填）；取它和提问方标的中更高的一档"`
				Choices    []int    `json:"choices,omitempty" doc:"要决策的点：逐点选第几个（从 0 开始）"`
				PointNotes []string `json:"point_notes,omitempty" doc:"要决策的点：逐点附言（R-433）"`
				Verdict    string   `json:"verdict,omitempty" enum:"approved,rejected" doc:"批准类决策：代答批准还是拒绝（R-239）；不填时按答复开头的「批准 / 拒绝」记一次"`
				HardCheck  string   `json:"hard_check,omitempty" doc:"硬规则核对（必填，R-210）：none = 核对过，不属于硬规则；填 product / design / semantics / permission / gate / irreversible / acceptance 中的一类表示属于它，会被拒绝"`
			}
		}) (*decisionOut, error) {
			d0, err := h.store.GetDecision(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			b := in.Body
			x, eff, err := h.proxyCheck(ctx, d0, b.SessionKey, b.Risk, b.Reason, b.HardCheck)
			if err != nil {
				return nil, err
			}
			answer, choices, pointNotes := strings.TrimSpace(b.Answer), []int(nil), []string(nil)
			if len(d0.Points) > 0 {
				if answer, err = pointsAnswer(d0, b.Choices, b.PointNotes, b.Answer, false); err != nil {
					return nil, huma.Error400BadRequest(err.Error() + "（代答逐点决策要用 choices 每点选一个，从 0 开始）")
				}
				choices = b.Choices
				pointNotes = b.PointNotes
			}
			answer = store.FillApprovalAnswer(d0, answer, b.Verdict)
			if answer == "" {
				return nil, huma.Error400BadRequest("答复不能为空")
			}
			d, err := h.store.ProxyAnswerDecision(ctx, d0.ID, x.Key, answer, b.Reason, eff, choices, pointNotes, b.Verdict)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			h.decisionsChanged(ctx, d)
			h.watchDecisionAnswered(ctx, d, x.Key) // 主助理代答，告诉订阅了这条需求的会话（R-249 P4）
			h.broker.publish("grants")
			return &decisionOut{Body: d}, nil
		})
}

// scheduleGrantExpiry：窗口到期时告诉被授权的主助理 和订阅了 settings 的会话（PM 默认订阅）「授权窗口已到期」（R-171）。
// 只在窗口到点仍是生效状态时才送（中途撤销过的撤销时已经通知）；Hub 重启后由 resumeGrantExpiry 重新排。
func (h *Hub) scheduleGrantExpiry(g store.Grant) {
	time.AfterFunc(time.Until(g.ExpiresAt)+200*time.Millisecond, func() {
		ctx := context.Background()
		cur, err := h.store.GetGrant(ctx, g.ID)
		if err != nil || cur.Status != store.GrantExpired {
			return
		}
		h.tellGrant(ctx, cur, fmt.Sprintf("授权窗口 %s 已到期：从现在起不能再代答决策。", cur.Code))
		h.onSettingsChanged(ctx, cur.ProjectID, fmt.Sprintf("授权窗口 %s（授权给%s）已到期，不能再代答决策。", cur.Code, h.actorName(ctx, cur.SessionKey)), cur.SessionKey)
	})
}

// resumeGrantExpiry：Hub 启动时给还在生效的窗口重新排到期通知。
func (h *Hub) resumeGrantExpiry(ctx context.Context) {
	list, err := h.store.ListGrants(ctx, "", 50)
	if err != nil {
		return
	}
	for _, g := range list {
		if g.Status == store.GrantActive {
			h.scheduleGrantExpiry(g)
		}
	}
}
