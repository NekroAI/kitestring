package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/summary"
)

// decStatusZh 严格遵循 docs/copywriting-rules.json 的 decision 术语集。
var decStatusZh = map[string]string{
	"pending":   "待答复",
	"answered":  "待送达",
	"delivered": "已送达",
	"closed":    "已关闭",
}

type decisionGetIn struct {
	Ref  string `json:"ref" jsonschema:"决策编号（如 D-12）或 ID"`
	Full bool   `json:"full,omitempty" jsonschema:"为 true 时返回完整 JSON（含全部元数据）；默认返回可读详情与完整答复正文"`
}

type decisionListIn struct {
	Status      []string `json:"status,omitempty" jsonschema:"按状态过滤：pending 待答复 / answered 待送达 / delivered 已送达 / closed 已关闭"`
	Requirement string   `json:"requirement,omitempty" jsonschema:"按关联需求编号（如 R-12）或 ID 过滤"`
	Limit       int      `json:"limit,omitempty" jsonschema:"最多返回条数，默认 20，最大 100"`
}

type decisionView struct {
	ID               string         `json:"id"`
	Code             string         `json:"code"`
	Kind             string         `json:"kind"`
	Status           string         `json:"status"`
	Question         string         `json:"question"`
	Context          string         `json:"context"`
	Summary          []string       `json:"summary"`
	Options          []string       `json:"options"`
	Approval         bool           `json:"approval"`
	Verdict          string         `json:"verdict"`
	RecOption        int            `json:"rec_option"`
	Recommendation   string         `json:"recommendation"`
	Points           []blocks.Block `json:"points"`
	Choices          []int          `json:"choices"`
	PointNotes       []string       `json:"point_notes"`
	Answer           string         `json:"answer"`
	AnswerReason     string         `json:"answer_reason"`
	AnswerFiles      []fileView     `json:"answer_files"`
	ContextFiles     []fileView     `json:"context_files"`
	RequirementCode  string         `json:"requirement_code"`
	RequirementTitle string         `json:"requirement_title"`
	PlanCode         string         `json:"plan_code"`
	SessionKey       string         `json:"session_key"`
	OriginSession    string         `json:"origin_session"`
	ByTitle          string         `json:"by_title"`
	FromRole         string         `json:"from_role"`
	Risk             string         `json:"risk"`
	Hard             string         `json:"hard"`
	FromDecision     string         `json:"from_decision"`
	Overturns        bool           `json:"overturns"`
	ReplacedBy       string         `json:"replaced_by"`
	CloseReason      string         `json:"close_reason"`
	ClosedBy         string         `json:"closed_by"`
	ProxyBy          string         `json:"proxy_by"`
	ProxyReason      string         `json:"proxy_reason"`
	ProxyRisk        string         `json:"proxy_risk"`
	ProxyAnswer      string         `json:"proxy_answer"`
	ProxyAt          *time.Time     `json:"proxy_at"`
	OverriddenAt     *time.Time     `json:"overridden_at"`
	TimedOut         bool           `json:"timed_out"`
	Voided           bool           `json:"voided"`
	CreatedAt        time.Time      `json:"created_at"`
	AnsweredAt       *time.Time     `json:"answered_at"`
	DeliveredAt      *time.Time     `json:"delivered_at"`
	DeliveredTurn    string         `json:"delivered_turn"`
	ExpiresAt        *time.Time     `json:"expires_at"`
}

func decStatusLabel(st string) string {
	if s := decStatusZh[st]; s != "" {
		return s
	}
	return st
}

func decVerdictLabel(v string) string {
	switch v {
	case "approved":
		return "批准"
	case "rejected":
		return "拒绝"
	}
	return ""
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func formatShortTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("01-02 15:04")
}

func decodeDecisionView(raw any) (decisionView, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return decisionView{}, err
	}
	var v decisionView
	v.RecOption = -1
	if err := json.Unmarshal(b, &v); err != nil {
		return decisionView{}, err
	}
	return v, nil
}

// FormatDecision 将单条决策（已本地化附件）格式化为可读文本，保留完整答复正文（R-431）。
func FormatDecision(raw any) (string, error) {
	d, err := decodeDecisionView(raw)
	if err != nil {
		return "", err
	}
	return d.detail(), nil
}

// FormatDecisionList 将决策列表格式化为紧凑清单（每条一行，R-431）。
func FormatDecisionList(rawList []any) (string, error) {
	if len(rawList) == 0 {
		return "本项目没有符合条件的决策。", nil
	}
	var lines []string
	for _, it := range rawList {
		d, err := decodeDecisionView(it)
		if err != nil {
			return "", err
		}
		lines = append(lines, d.listLine())
	}
	return strings.Join(lines, "\n"), nil
}

func (d decisionView) listLine() string {
	var parts []string
	parts = append(parts, fmt.Sprintf("%s [%s]", d.Code, decStatusLabel(d.Status)))
	if d.RequirementCode != "" {
		parts = append(parts, d.RequirementCode)
	}
	if v := decVerdictLabel(d.Verdict); v != "" {
		parts = append(parts, "("+v+")")
	}
	parts = append(parts, summary.Truncate(strings.Join(strings.Fields(d.Question), " "), 60))
	if ans := strings.TrimSpace(d.Answer); ans != "" {
		parts = append(parts, "→ "+summary.Truncate(strings.Join(strings.Fields(ans), " "), 60))
	} else if d.CloseReason != "" {
		parts = append(parts, "→ 关闭："+summary.Truncate(strings.Join(strings.Fields(d.CloseReason), " "), 40))
	}
	ts := d.CreatedAt
	if d.AnsweredAt != nil && !d.AnsweredAt.IsZero() {
		ts = *d.AnsweredAt
	}
	if s := formatShortTime(ts); s != "" {
		parts = append(parts, "("+s+")")
	}
	return strings.Join(parts, " ")
}

func (d decisionView) detail() string {
	var b strings.Builder
	var tags []string
	tags = append(tags, decStatusLabel(d.Status))
	if d.Approval {
		tags = append(tags, "批准类")
	}
	if v := decVerdictLabel(d.Verdict); v != "" {
		tags = append(tags, "结论："+v)
	}
	if d.TimedOut {
		tags = append(tags, "已超时")
	}
	if d.Voided {
		tags = append(tags, "已作废")
	}
	fmt.Fprintf(&b, "%s [%s] %s\n", d.Code, strings.Join(tags, " · "), d.Question)

	var meta []string
	if d.RequirementCode != "" {
		r := d.RequirementCode
		if d.RequirementTitle != "" {
			r += "「" + d.RequirementTitle + "」"
		}
		meta = append(meta, "关联需求："+r)
	}
	if d.PlanCode != "" {
		meta = append(meta, "关联计划："+d.PlanCode)
	}
	if d.FromDecision != "" {
		rel := "来源决策：" + d.FromDecision
		if d.Overturns {
			rel += "（推翻）"
		}
		meta = append(meta, rel)
	}
	if d.ReplacedBy != "" {
		meta = append(meta, "已被取代："+d.ReplacedBy)
	}
	if d.Risk != "" {
		r := "风险：" + d.Risk
		if d.Hard != "" {
			r += "（硬规则：" + d.Hard + "）"
		}
		meta = append(meta, r)
	} else if d.Hard != "" {
		meta = append(meta, "硬规则："+d.Hard)
	}
	who := d.ByTitle
	if who == "" {
		who = d.OriginSession
	}
	if who == "" {
		who = d.SessionKey
	}
	if who != "" {
		if d.FromRole != "" {
			who += "（" + roles.Name(d.FromRole) + "）"
		}
		meta = append(meta, "提问方："+who)
	}
	if len(meta) > 0 {
		b.WriteString(strings.Join(meta, " · ") + "\n")
	}

	if len(d.Summary) > 0 {
		b.WriteString("方案要点：\n")
		for _, s := range d.Summary {
			b.WriteString("  - " + s + "\n")
		}
	}
	if ctxText := strings.TrimSpace(d.Context); ctxText != "" {
		b.WriteString("背景说明：\n")
		for _, line := range strings.Split(ctxText, "\n") {
			b.WriteString("  " + line + "\n")
		}
	}
	if len(d.ContextFiles) > 0 {
		b.WriteString("问题附件：\n")
		filesBlock(&b, "  ", d.ContextFiles)
	}

	if len(d.Options) > 0 {
		b.WriteString("选项：\n")
		for i, opt := range d.Options {
			mark := ""
			if d.RecOption == i {
				mark = "［推荐］"
			}
			fmt.Fprintf(&b, "  %d. %s%s\n", i+1, opt, mark)
		}
	}
	if rec := strings.TrimSpace(d.Recommendation); rec != "" {
		fmt.Fprintf(&b, "推荐说明：%s\n", rec)
	}
	if len(d.Points) > 0 {
		b.WriteString("各分点：\n")
		for pi, pt := range d.Points {
			chosen := -1
			if pi < len(d.Choices) {
				chosen = d.Choices[pi]
			}
			title := pt.Title
			if title == "" {
				title = fmt.Sprintf("分点 %d", pi+1)
			}
			var ptTags []string
			if pt.Requirement != "" {
				ptTags = append(ptTags, pt.Requirement)
			}
			if pt.Approval {
				ptTags = append(ptTags, "批准 / 拒绝")
			}
			suffix := ""
			if len(ptTags) > 0 {
				suffix = "［" + strings.Join(ptTags, " · ") + "］"
			}
			fmt.Fprintf(&b, "  %d）%s%s\n", pi+1, title, suffix)
			if caption := strings.TrimSpace(pt.Caption); caption != "" {
				fmt.Fprintf(&b, "     说明：%s\n", caption)
			}
			for oi, it := range pt.Items {
				var flags []string
				if oi == chosen {
					flags = append(flags, "已选")
				}
				if it.Recommended {
					flags = append(flags, "推荐")
				}
				tag := ""
				if len(flags) > 0 {
					tag = "［" + strings.Join(flags, "·") + "］"
				}
				desc := ""
				if it.Desc != "" {
					desc = " — " + it.Desc
				}
				fmt.Fprintf(&b, "     - %s%s%s\n", it.Label, tag, desc)
			}
			if pi < len(d.PointNotes) {
				if pn := strings.TrimSpace(d.PointNotes[pi]); pn != "" {
					fmt.Fprintf(&b, "     附言：%s\n", pn)
				}
			}
		}
	}

	if ans := strings.TrimSpace(d.Answer); ans != "" {
		b.WriteString("答复正文：\n")
		for _, line := range strings.Split(ans, "\n") {
			b.WriteString("  " + line + "\n")
		}
	} else if d.Status == "pending" {
		b.WriteString("答复正文：（尚未答复）\n")
	}
	if reason := strings.TrimSpace(d.AnswerReason); reason != "" {
		fmt.Fprintf(&b, "答复附言：%s\n", reason)
	}
	if d.ProxyBy != "" {
		line := "代答记录：" + d.ProxyBy
		if d.ProxyRisk != "" {
			line += "（风险：" + d.ProxyRisk + "）"
		}
		if d.ProxyReason != "" {
			line += " · 理由：" + d.ProxyReason
		}
		if d.OverriddenAt != nil {
			line += " · 已被用户推翻"
			if d.ProxyAnswer != "" {
				line += "（原代答：" + summary.Truncate(strings.Join(strings.Fields(d.ProxyAnswer), " "), 80) + "）"
			}
		}
		b.WriteString(line + "\n")
	}
	if d.ClosedBy != "" {
		fmt.Fprintf(&b, "撤回人：%s\n", d.ClosedBy)
	}
	if d.CloseReason != "" {
		fmt.Fprintf(&b, "关闭/撤回原因：%s\n", d.CloseReason)
	}
	if len(d.AnswerFiles) > 0 {
		b.WriteString("答复附件：\n")
		filesBlock(&b, "  ", d.AnswerFiles)
	}

	var timeline []string
	if s := formatTime(d.CreatedAt); s != "" {
		timeline = append(timeline, "提出 "+s)
	}
	if d.AnsweredAt != nil {
		if s := formatTime(*d.AnsweredAt); s != "" {
			timeline = append(timeline, "作答 "+s)
		}
	}
	if d.DeliveredAt != nil {
		if s := formatTime(*d.DeliveredAt); s != "" {
			item := "送达 " + s
			if d.DeliveredTurn != "" {
				item += "（" + d.DeliveredTurn + "）"
			}
			timeline = append(timeline, item)
		}
	}
	if d.OverriddenAt != nil {
		if s := formatTime(*d.OverriddenAt); s != "" {
			timeline = append(timeline, "推翻 "+s)
		}
	}
	if d.ExpiresAt != nil {
		if s := formatTime(*d.ExpiresAt); s != "" {
			timeline = append(timeline, "截止 "+s)
		}
	}
	if len(timeline) > 0 {
		b.WriteString("时间线：" + strings.Join(timeline, " → ") + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (t *tools) registerDecisionQueries(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "decision_get",
		Description: "查看本项目单条决策详情：问题、关联需求、状态、选项 / 推荐 / 各分点、完整答复正文、附言附件与时间线要点。上下文压缩或需核对历史决策答复时用它。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in decisionGetIn) (*mcp.CallToolResult, any, error) {
		ref := strings.TrimSpace(in.Ref)
		if ref == "" {
			return nil, nil, fmt.Errorf("请提供决策编号（如 D-12）或 ID")
		}
		key := t.sessionKey(ctx, req)
		if key == "" {
			return nil, nil, fmt.Errorf("无法识别当前会话，无法校验所属项目范围")
		}
		q := url.Values{"session_key": {key}}
		var raw any
		if err := t.c.Do(ctx, "GET", "/agent/decisions/"+url.PathEscape(ref)+"?"+q.Encode(), nil, &raw); err != nil {
			return nil, nil, err
		}
		t.c.LocalizeFiles(ctx, raw)
		if in.Full {
			b, _ := json.MarshalIndent(raw, "", "  ")
			return text(string(b)), nil, nil
		}
		out, err := FormatDecision(raw)
		if err != nil {
			return nil, nil, err
		}
		return text(out), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "decision_list",
		Description: "列出本项目的决策（按编号倒序，支持按状态、关联需求与条数筛选），默认只列当前会话所在项目。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in decisionListIn) (*mcp.CallToolResult, any, error) {
		key := t.sessionKey(ctx, req)
		if key == "" {
			return nil, nil, fmt.Errorf("无法识别当前会话，无法校验所属项目范围")
		}
		q := url.Values{"session_key": {key}}
		for _, st := range in.Status {
			if st = strings.TrimSpace(st); st != "" {
				q.Add("status", st)
			}
		}
		if r := strings.TrimSpace(in.Requirement); r != "" {
			q.Set("requirement", r)
		}
		if in.Limit > 0 {
			q.Set("limit", strconv.Itoa(in.Limit))
		}
		var out struct {
			Decisions []any `json:"decisions"`
		}
		if err := t.c.Do(ctx, "GET", "/agent/decisions?"+q.Encode(), nil, &out); err != nil {
			return nil, nil, err
		}
		rendered, err := FormatDecisionList(out.Decisions)
		if err != nil {
			return nil, nil, err
		}
		return text(rendered), nil, nil
	})
}
