package hub

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/store"
)

// 会话申请改「项目工作方式」（R-493）：项目工作方式只有用户能改（R-481 / D-6859），会话要调整长期规矩时不再请用户手贴，
// 而是提一条申请——请求类审批（request_kind = working_style），RequestFrom 记申请时的全文、RequestTo 记申请改成的全文，
// 挂在申请会话所属的项目上。决策卡显示改前改后对比；用户批准后由纸鸢写入这条决策所属的项目（只写这一个项目），
// 记下修改时间与依据的 D-x，再按现有 settings 订阅通知各会话；拒绝不改。批准前项目工作方式被改动过，申请作废，结果送回申请方。
// 会话仍没有直接改的路：项目设置只走网页登录（requireWeb），设备 token 调不到。

// wsItemMark：条目开头的列表记号（「- 」「* 」「· 」「1. 」「1、」），比较条目时忽略。
var wsItemMark = regexp.MustCompile(`^\s*(?:[-*·•]|\d+\s*[.、)）])\s*`)

func wsItemKey(line string) string {
	return strings.TrimSpace(wsItemMark.ReplaceAllString(strings.TrimSpace(line), ""))
}

// workingStyleEdit 按申请算出新全文：clear 清空；text 非空为新全文；否则在 cur 上删去 remove 里的条目（按行比较，忽略列表记号）、
// 在末尾追加 add 里的条目（原样一行一条）。
func workingStyleEdit(cur, text string, clear bool, add, remove []string) (string, error) {
	text = strings.TrimSpace(text)
	if clear {
		if text != "" || len(add) > 0 || len(remove) > 0 {
			return "", fmt.Errorf("清空（clear）时不能同时写新全文或增删条目")
		}
		return "", nil
	}
	if text != "" {
		if len(add) > 0 || len(remove) > 0 {
			return "", fmt.Errorf("写了新全文（text）就不要再写增删条目（add / remove）；二选一")
		}
		return text, nil
	}
	if len(add) == 0 && len(remove) == 0 {
		return "", fmt.Errorf("要写改成什么：新全文（text，ks 用 --text 或 --file），或要增删的条目（add / remove，ks 用 --add / --remove，可写多次）；清空用 clear（ks 用 --clear）")
	}
	lines := strings.Split(strings.TrimSpace(cur), "\n")
	if strings.TrimSpace(cur) == "" {
		lines = nil
	}
	for _, r := range remove {
		k := wsItemKey(r)
		if k == "" {
			continue
		}
		hit := -1
		for i, l := range lines {
			if wsItemKey(l) == k {
				hit = i
				break
			}
		}
		if hit < 0 {
			return "", fmt.Errorf("要删的条目「%s」在现在的项目工作方式里找不到（按整行比较，忽略开头的 - / 1. 等记号）；先看准原文，或改用新全文（text）", strings.TrimSpace(r))
		}
		lines = append(lines[:hit], lines[hit+1:]...)
	}
	for _, a := range add {
		if a = strings.TrimSpace(a); a != "" {
			lines = append(lines, a)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")), nil
}

// workingStyleRequestText：改项目工作方式申请送给申请方的答复——批准 / 拒绝 / 作废三种写法分明。
func workingStyleRequestText(d store.Decision) string {
	what := "修改项目工作方式的申请"
	if d.Voided {
		return "已作废（项目工作方式在你申请后、用户批准前已被改动，这条申请没有执行；以现在的为准，需要的话按现在的全文重新申请）"
	}
	switch d.Verdict {
	case store.VerdictRejected:
		return rejectedText(what, answerNote(d.Answer, "拒绝")) + "。项目工作方式保持原样，不要再请用户手动改。"
	case store.VerdictApproved:
	default:
		return d.Answer
	}
	t := fmt.Sprintf("批准（用户批准了%s）。纸鸢已写入本项目的项目工作方式，不用你再改，也不用请用户手贴。", what)
	if note := answerNote(d.Answer, "批准"); note != "" {
		t += "附言：" + note
	}
	return t
}

// checkWorkingStyleRequest：用户答改项目工作方式申请前检查。全文没变时照常往下答（handled = false）；
// 已被改动时这条申请作废（handled = true，返回作废后的决策），与改状态申请（R-188）一致。
func (h *Hub) checkWorkingStyleRequest(ctx context.Context, d0 store.Decision) (store.Decision, bool, error) {
	if d0.RequestKind != store.RequestWorkingStyle {
		return d0, false, nil
	}
	if d0.Status != store.DecPending {
		return d0, false, huma.Error400BadRequest(d0.Code + " 这条申请已经处理过（批准、拒绝或作废），不能再答")
	}
	p, err := h.store.GetProject(ctx, d0.ProjectID)
	if err != nil {
		return d0, false, apiErr(err)
	}
	if p.WorkingStyle == d0.RequestFrom {
		return d0, false, nil
	}
	d, err := h.store.VoidWorkingStyleRequest(ctx, d0.ID)
	if err != nil {
		return d0, false, apiErr(err)
	}
	h.decisionsChanged(ctx, d)
	return d, true, nil
}

// applyWorkingStyleRequest：用户批准了改项目工作方式申请——由纸鸢写入这条决策所属的项目，记下依据的 D-x，按 settings 订阅通知各会话。
func (h *Hub) applyWorkingStyleRequest(ctx context.Context, d store.Decision) {
	if d.RequestKind != store.RequestWorkingStyle || !requestApproved(d) || d.ProjectID == "" {
		return
	}
	before, err := h.store.GetProject(ctx, d.ProjectID)
	if err != nil {
		return
	}
	ok, err := h.store.SetProjectWorkingStyleByDecision(ctx, d.ProjectID, d.RequestFrom, d.RequestTo, d.Code)
	if err != nil || !ok {
		h.log.Warn("按批准的申请写入项目工作方式失败", "err", err, "decision", d.Code, "written", ok)
		return
	}
	after := before
	after.WorkingStyle = d.RequestTo
	who := d.ByTitle
	if who == "" {
		who = d.SessionKey
	}
	for _, text := range projectSettingsChanges(before, after) {
		text = strings.Replace(text, "用户", fmt.Sprintf("用户批准了 %s（%s 的申请），纸鸢据此", d.Code, who), 1)
		h.onSettingsChanged(ctx, d.ProjectID, text, d.SessionKey) // 申请方从答复里知道结果，不重复送
	}
	h.broker.publish("projects", "sessions")
}

type workingStyleRequestOut struct {
	Body struct {
		Decision *store.Decision `json:"decision,omitempty"`
		Existing bool            `json:"existing" doc:"本项目已有在等用户批准的改项目工作方式申请，没有新建"`
		Message  string          `json:"message"`
	}
}

func (h *Hub) registerWorkingStyleRequest(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-request-working-style", Method: http.MethodPost, Path: "/api/agent/working-style-request", Tags: []string{"agent"},
		Summary: "会话申请改项目工作方式：用户批准后由纸鸢写入会话所属项目（R-493）"},
		func(ctx context.Context, in *struct {
			Body struct {
				SessionKey string   `json:"session_key" minLength:"1" doc:"申请的会话"`
				Text       string   `json:"text,omitempty" doc:"新全文（与 add / remove 二选一）"`
				Add        []string `json:"add,omitempty" doc:"要追加的条目（一行一条，追加在末尾）"`
				Remove     []string `json:"remove,omitempty" doc:"要删去的条目（按整行比较，忽略开头的 - / 1. 等记号）"`
				Clear      bool     `json:"clear,omitempty" doc:"清空项目工作方式"`
				Reason     string   `json:"reason,omitempty" doc:"一句理由（必填）：为什么要这样改（用户在审批里看到）"`
			}
		}) (*workingStyleRequestOut, error) {
			me, err := h.store.GetSession(ctx, in.Body.SessionKey)
			if err != nil {
				return nil, apiErr(err)
			}
			if me.ProjectID == "" {
				return nil, huma.Error400BadRequest("你还没有归到项目，不能申请改项目工作方式")
			}
			p, err := h.store.GetProject(ctx, me.ProjectID)
			if err != nil {
				return nil, apiErr(err)
			}
			reason := strings.TrimSpace(in.Body.Reason)
			if reason == "" {
				return nil, huma.Error400BadRequest("申请要写一句理由：reason（ks 用 --reason），说明为什么要这样改，用户在审批里看到")
			}
			next, err := workingStyleEdit(p.WorkingStyle, in.Body.Text, in.Body.Clear, in.Body.Add, in.Body.Remove)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			if next == strings.TrimSpace(p.WorkingStyle) {
				return nil, huma.Error400BadRequest("改完和现在的项目工作方式一样，不用申请")
			}
			if n := len([]rune(next)); n > store.ProjectWorkingStyleMax {
				return nil, huma.Error400BadRequest(fmt.Sprintf("改完的项目工作方式有 %d 字，超过 %d 字上限；请精简后再申请", n, store.ProjectWorkingStyleMax))
			}
			out := &workingStyleRequestOut{}
			if d, ok, err := h.store.PendingWorkingStyleRequest(ctx, p.ID); err != nil {
				return nil, apiErr(err)
			} else if ok {
				out.Body.Decision, out.Body.Existing = &d, true
				out.Body.Message = fmt.Sprintf("项目 %s 已有申请 %s 在等用户批准，没有重复提。要换内容，先撤回它（decision_withdraw / ks decision withdraw %s）再重新申请。", p.Name, d.Code, d.Code)
				return out, nil
			}
			d, err := h.store.CreateDecision(ctx, store.Decision{
				SessionKey: me.Key, ProjectID: p.ID, Kind: store.KindDecision,
				Question: "申请修改项目工作方式", Context: reason,
				Approval: true, Options: []string{"批准", "拒绝"}, Risk: store.RiskHigh,
				RequestKind: store.RequestWorkingStyle, RequestFrom: p.WorkingStyle, RequestTo: next,
				FromRole: me.Role,
			})
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("decisions", "sessions")
			out.Body.Decision = &d
			out.Body.Message = fmt.Sprintf("已申请（%s）：修改项目 %s 的项目工作方式，在用户的「待处理」里等待批准，卡片上显示改前改后对比。批准后纸鸢直接写入，不用你再改；拒绝或作废（批准前项目工作方式被改动）也会送到你这里。不要再请用户手动贴进项目设置。", d.Code, p.Name)
			return out, nil
		})
}
