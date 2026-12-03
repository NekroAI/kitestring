package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-513：全局禁止静默截断——放宽上限内的文本完整保存不截断；超限时整条拒绝并返回 400（含字段、上限、实际长度与改法），不落库。
func TestNoSilentTruncation(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	hook(t, "claude", map[string]any{"session_id": "nt-pm", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "开工", "prompt_id": "q0"})
	hook(t, "claude", map[string]any{"session_id": "nt-aide", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "值班", "prompt_id": "q1"})
	c := client.New(5 * time.Second)
	ctx := context.Background()
	pmKey := "claude:nt-pm"
	aideKey := "claude:nt-aide"

	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": pmKey, "role": "pm"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": aideKey, "role": "aide"}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. 放宽上限内的多点决策（label 75 字、desc 280 字、question 110 字、point desc 550 字）应完整保存，不截断成省略号
	longLabel := "你在 Mac 上走一遍：浏览器下载 zip（我放到 nexus-win 网盘共享目录里，确认校验和并保留完整构建产物，然后回填安装日志与启动耗时）"
	if n := len([]rune(longLabel)); n <= 40 || n > blocks.MaxOptionLabel {
		t.Fatalf("测试样例长度不对：%d", n)
	}
	longDesc := strings.Repeat("细", 260)
	longQ := strings.Repeat("问", 105)
	longCap := strings.Repeat("背", 520)

	var raised struct {
		store.Decision
	}
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"question":    "测试放宽后的长选项完整保存",
		"session_key": pmKey,
		"points": []any{
			map[string]any{
				"question": longQ,
				"desc":     longCap,
				"options": []any{
					map[string]any{"label": longLabel, "desc": longDesc, "recommended": true},
					map[string]any{"label": "方案 B"},
				},
			},
		},
	}, &raised); err != nil {
		t.Fatalf("放宽上限内应保存成功：%v", err)
	}
	if len(raised.Points) != 1 {
		t.Fatalf("应保存 1 个分点，得到 %d", len(raised.Points))
	}
	pt := raised.Points[0]
	if pt.Title != longQ || pt.Caption != longCap || pt.Items[0].Label != longLabel || pt.Items[0].Desc != longDesc {
		t.Fatalf("放宽上限内的内容被意外截断：title=%d cap=%d label=%d desc=%d",
			len([]rune(pt.Title)), len([]rune(pt.Caption)), len([]rune(pt.Items[0].Label)), len([]rune(pt.Items[0].Desc)))
	}

	// 2. 超长 points：整条 400 拒绝，写明字段、实际长度、上限与改法，且不新增决策
	err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"question":    "应被拒的超长多点决策",
		"session_key": pmKey,
		"points": []any{
			map[string]any{
				"question": strings.Repeat("题", blocks.MaxBlockTitle+4),
				"desc":     strings.Repeat("说", blocks.MaxText+5),
				"options": []any{
					map[string]any{"label": strings.Repeat("选", blocks.MaxOptionLabel+6), "desc": strings.Repeat("详", blocks.MaxOptionDesc+9)},
					map[string]any{"label": "备选"},
				},
			},
		},
	}, nil)
	if err == nil {
		t.Fatal("超长 points 应被拒绝")
	}
	for _, want := range []string{"整条决策没有保存", "124 字，上限 120 字", "605 字，上限 600 字", "86 字，上限 80 字", "细节写进 desc", "309 字，上限 300 字"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("points 超长报错缺少 %q：%s", want, err.Error())
		}
	}

	// 确认决策列表里只有刚成功的那 1 条（不含被拒的）
	var decList struct {
		Decisions []struct{ Question string } `json:"decisions"`
	}
	if err := c.Do(ctx, "GET", "/agent/decisions?session_key="+pmKey, nil, &decList); err != nil {
		t.Fatal(err)
	}
	for _, d := range decList.Decisions {
		if d.Question == "应被拒的超长多点决策" {
			t.Fatal("被拒的决策不应落库")
		}
	}

	// 3. 决策 blocks 与 summary 超限拒收
	err = c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"question":    "超长表格块",
		"session_key": pmKey,
		"blocks": []any{
			map[string]any{"type": "table", "title": strings.Repeat("表", blocks.MaxBlockTitle+2), "columns": []string{"列1"}, "rows": [][]string{{strings.Repeat("格", blocks.MaxText+3)}}},
		},
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "122 字，上限 120 字") || !strings.Contains(err.Error(), "603 字，上限 600 字") {
		t.Fatalf("决策 blocks 超长应返回 400 逐项说明：%v", err)
	}
	tooManySummary := make([]string, 17)
	for i := range tooManySummary {
		tooManySummary[i] = "要点"
	}
	err = c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"question":    "过多 summary",
		"session_key": pmKey,
		"summary":     tooManySummary,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "实际 17 条，上限 16 条") {
		t.Fatalf("summary 超限应拒绝：%v", err)
	}

	// 4. 新建需求后测证据、留言、状态原因、作废理由
	var reqCreated struct {
		store.Requirement
	}
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{
		"title": "验证不静默截断", "session_key": pmKey,
	}, &reqCreated); err != nil {
		t.Fatal(err)
	}
	rc := reqCreated.Code

	// 证据 verdict 超长拒收
	err = c.Do(ctx, "POST", "/agent/requirements/"+rc+"/evidence", map[string]any{
		"kind": "test", "session_key": pmKey, "verdict": strings.Repeat("结", blocks.MaxVerdict+5),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "405 字，上限 400 字") {
		t.Fatalf("证据 verdict 超长应拒绝：%v", err)
	}

	// 正常证据通过（放宽后的 verdict 250 字不截断）
	okVerdict := strings.Repeat("结", 250)
	var evOut struct {
		EvidenceID string `json:"evidence_id"`
	}
	if err := c.Do(ctx, "POST", "/agent/requirements/"+rc+"/evidence", map[string]any{
		"kind": "test", "session_key": pmKey, "verdict": okVerdict,
	}, &evOut); err != nil {
		t.Fatalf("放宽后的 verdict 应通过：%v", err)
	}
	var gotReq store.Requirement
	if err := c.Do(ctx, "GET", "/agent/requirements/"+rc, nil, &gotReq); err != nil {
		t.Fatal(err)
	}
	if len(gotReq.Evidence) != 1 || gotReq.Evidence[0].Payload == nil || gotReq.Evidence[0].Payload.Verdict != okVerdict {
		t.Fatalf("证据 verdict 不应截断：%+v", gotReq.Evidence)
	}

	// 作废证据 reason 超 500 字拒绝
	err = c.Do(ctx, "POST", "/agent/evidence/"+evOut.EvidenceID+"/void", map[string]any{
		"session_key": pmKey, "reason": strings.Repeat("作", store.ReasonMax+3),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "503 字，上限 500 字") {
		t.Fatalf("作废证据 reason 超长应拒绝：%v", err)
	}

	// 需求留言 blocks 超长拒绝
	err = c.Do(ctx, "POST", "/agent/requirements/"+rc+"/comments", map[string]any{
		"session_key": pmKey, "text": "附表",
		"blocks": []any{map[string]any{"type": "scope", "items": []any{map[string]any{"module": strings.Repeat("模", blocks.MaxScopeLabel+4), "count": 1}}}},
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "84 字，上限 80 字") {
		t.Fatalf("留言 blocks 超长应拒绝：%v", err)
	}

	// 需求受阻 / 搁置 reason：450 字完整保存，501 字拒绝
	err = c.Do(ctx, "POST", "/agent/requirements/"+rc+"/status", map[string]any{
		"status": "blocked", "session_key": pmKey, "reason": strings.Repeat("阻", store.ReasonMax+1),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "501 字，上限 500 字") {
		t.Fatalf("受阻 reason 超 500 字应拒绝：%v", err)
	}
	okReason := strings.Repeat("阻", 420)
	var blockedReq store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements/"+rc+"/status", map[string]any{
		"status": "blocked", "session_key": pmKey, "reason": okReason,
	}, &blockedReq); err != nil {
		t.Fatalf("420 字受阻原因应完整保存：%v", err)
	}
	if blockedReq.BlockedReason != okReason {
		t.Fatalf("420 字受阻原因被截断：got %d", len([]rune(blockedReq.BlockedReason)))
	}

	// 5. 交接 handoff：超 8000 字拒绝，5000 字完整保存
	err = c.Do(ctx, "POST", "/agent/handoff", map[string]any{
		"session_key": pmKey, "doing": strings.Repeat("交", 8005),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "8005 字，上限 8000 字") {
		t.Fatalf("交接 doing 超 8000 字应拒绝：%v", err)
	}
	if err := c.Do(ctx, "POST", "/agent/handoff", map[string]any{
		"session_key": pmKey, "doing": strings.Repeat("交", 5000),
	}, nil); err != nil {
		t.Fatalf("放宽后的 5000 字交接应通过：%v", err)
	}

	// 6. PM 简报 brief 与 Aide 离开期间总述 morning：超 4000 字拒绝，3000 字通过
	err = c.Do(ctx, "POST", "/agent/brief", map[string]any{
		"session_key": pmKey, "text": strings.Repeat("简", 4002),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "4002 字，上限 4000 字") {
		t.Fatalf("简报 text 超 4000 字应拒绝：%v", err)
	}
	if err := c.Do(ctx, "POST", "/agent/brief", map[string]any{
		"session_key": pmKey, "text": strings.Repeat("简", 3000),
	}, nil); err != nil {
		t.Fatalf("放宽后的 3000 字简报应通过：%v", err)
	}

	err = c.Do(ctx, "POST", "/agent/morning", map[string]any{
		"session_key": aideKey, "text": strings.Repeat("总", 4003),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "4003 字，上限 4000 字") {
		t.Fatalf("离开期间总述超 4000 字应拒绝：%v", err)
	}
	if err := c.Do(ctx, "POST", "/agent/morning", map[string]any{
		"session_key": aideKey, "text": strings.Repeat("总", 3000),
	}, nil); err != nil {
		t.Fatalf("放宽后的 3000 字总述应通过：%v", err)
	}
	_ = e
}
