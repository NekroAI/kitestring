package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

// TestDecisionPoints：一个决策有两个要决策的点，分别作答后逐点注入 Agent 的上下文（R-112）；
// 批准类可整体拒绝；没选全时拒绝提交；旧的单选决策照常作答。
func TestDecisionPoints(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	prompt := func(turn string) string {
		return hook(t, "claude", map[string]any{"session_id": "pt-1", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "继续", "prompt_id": turn})
	}
	prompt("p0")
	c := client.New(5 * time.Second)
	ctx := context.Background()
	key := "claude:pt-1"

	var d struct {
		store.Decision
		BlockWarnings []string `json:"block_warnings"`
	}
	err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"question": "阶段 1 按这个方案做吗？", "approval": true, "session_key": key,
		"summary": []string{"R-82 新命令 ks role，提示词压缩后由 hook 补发", "R-83 没挂 ks wait 就拦下结束"},
		"points": []any{
			map[string]any{"question": "旧 PM 被接管后变成什么？", "options": []any{
				map[string]any{"label": "无身份", "desc": "交接干净", "recommended": true},
				map[string]any{"label": "降为开发", "desc": "工人池会变大"}}},
			map[string]any{"question": "每轮拦几次就放行？", "options": []any{
				map[string]any{"label": "2 次", "recommended": true},
				map[string]any{"label": "不限"}}},
		},
	}, &d)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Points) != 2 || d.Points[0].Title != "旧 PM 被接管后变成什么？" || !d.Points[0].Items[0].Recommended || len(d.Summary) != 2 || len(d.BlockWarnings) != 0 {
		t.Fatalf("要决策的点保存不对：%+v %v", d.Points, d.BlockWarnings)
	}

	// 没选全：拒绝提交并说明
	if code, body := e.try("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": d.Code, "answer": "", "choices": []int{0, -1}}}}); code != 400 || !strings.Contains(body, "还没选") {
		t.Fatalf("没选全应被拒绝：%d %s", code, body)
	}
	// 逐点作答：第 1 点选第二个（不按推荐），第 2 点选推荐，附言
	e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": d.Code, "answer": "其余按方案来", "choices": []int{1, 0}}}}, nil)
	var out string
	e.waitFor("多点答复送达", func() bool { out = prompt("p1"); return strings.Contains(out, d.Code) })
	for _, want := range []string{"用户答复：批准，按以下选择：", "    1. 旧 PM 被接管后变成什么？ → 降为开发", "    2. 每轮拦几次就放行？ → 2 次", "    附言：其余按方案来"} {
		if !strings.Contains(out, want) {
			t.Fatalf("注入里缺少「%s」：\n%s", want, out)
		}
	}
	var got store.Decision
	if err := c.Do(ctx, "GET", "/agent/decisions/"+d.Code, nil, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Choices) != 2 || got.Choices[0] != 1 || got.Choices[1] != 0 {
		t.Fatalf("逐点选择应保存：%v", got.Choices)
	}

	// 批准类多点决策可以整体拒绝
	var d2 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{"question": "按这个方案做吗？", "approval": true, "session_key": key,
		"points": []any{map[string]any{"question": "用哪个？", "options": []any{map[string]any{"label": "甲"}, map[string]any{"label": "乙"}}}}}, &d2); err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": d2.Code, "answer": "方向不对", "reject": true}}}, nil)
	e.waitFor("拒绝送达", func() bool { out = prompt("p2"); return strings.Contains(out, d2.Code) })
	if !strings.Contains(out, "用户答复：拒绝（用户明确拒绝了这个请求）。附言：方向不对") {
		t.Fatalf("拒绝应注入：\n%s", out)
	}

	// 批准类单点决策（R-176）：网页发「拒绝；附言」，送给 Agent 时写明是用户明确拒绝，不是退回修改、不是超时
	var d4 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{"question": "开一个独立开发会话做这件事吗？", "approval": true, "session_key": key}, &d4); err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": d4.Code, "answer": "拒绝；先在当前会话做"}}}, nil)
	e.waitFor("单点拒绝送达", func() bool { out = prompt("p4"); return strings.Contains(out, d4.Code) })
	if !strings.Contains(out, "用户答复：拒绝（用户明确拒绝了这个请求）。附言：先在当前会话做") || strings.Contains(out, "超时") {
		t.Fatalf("单点拒绝应写明是用户拒绝：\n%s", out)
	}

	// 旧的单选决策：照常按文字作答（带 choices 也忽略）
	var d3 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{"question": "用哪种颜色？", "options": []string{"红", "蓝"}, "session_key": key}, &d3); err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": d3.Code, "answer": "蓝", "choices": []int{0}}}}, nil)
	e.waitFor("单选送达", func() bool { out = prompt("p3"); return strings.Contains(out, d3.Code) })
	if !strings.Contains(out, "用户答复：蓝") {
		t.Fatalf("旧决策应照常注入：\n%s", out)
	}

	// R-433：新格式 points（子点说明 desc/context + 最多 6 个选项 + approval: true 混排 + 逐点附言 point_notes）
	var d5 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"question": "发布前多项确认", "session_key": key,
		"points": []any{
			map[string]any{
				"question": "灰度比例选哪档？",
				"desc":     "当前日活 2 万，首轮建议小流量观察",
				"options": []any{
					map[string]any{"label": "5%", "recommended": true},
					map[string]any{"label": "10%"},
					map[string]any{"label": "20%"},
					map[string]any{"label": "30%"},
					map[string]any{"label": "50%"},
				},
			},
			map[string]any{
				"question": "顺带清理旧缓存索引？",
				"context":  "清理耗时约 10 秒，期间短暂降级",
				"approval": true,
			},
		},
	}, &d5); err != nil {
		t.Fatal(err)
	}
	if len(d5.Points) != 2 || d5.Points[0].Caption != "当前日活 2 万，首轮建议小流量观察" || len(d5.Points[0].Items) != 5 ||
		!d5.Points[1].Approval || d5.Points[1].Caption != "清理耗时约 10 秒，期间短暂降级" || len(d5.Points[1].Items) != 2 {
		t.Fatalf("新格式 points 保存不对：%+v", d5.Points)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{
			"ref":         d5.Code,
			"answer":      "灰度稳定后再全量",
			"choices":     []int{1, 1},
			"point_notes": []string{"首小时盯错误率", "等低峰期再清"},
		}},
	}, nil)
	e.waitFor("带逐点附言的多点答复送达", func() bool { out = prompt("p5"); return strings.Contains(out, d5.Code) })
	for _, want := range []string{
		"用户答复：按以下选择：",
		"    1. 灰度比例选哪档？ → 10%（附言：首小时盯错误率）",
		"    2. 顺带清理旧缓存索引？ → 拒绝（附言：等低峰期再清）",
		"    附言：灰度稳定后再全量",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("带逐点附言的注入缺少「%s」：\n%s", want, out)
		}
	}
	var got5 store.Decision
	if err := c.Do(ctx, "GET", "/agent/decisions/"+d5.Code, nil, &got5); err != nil {
		t.Fatal(err)
	}
	if len(got5.PointNotes) != 2 || got5.PointNotes[0] != "首小时盯错误率" || got5.PointNotes[1] != "等低峰期再清" {
		t.Fatalf("逐点附言应持久化：%v", got5.PointNotes)
	}
}

// R-472：points 任一点不合格时整条决策不保存，返回 400 并逐点说明；选项写成字符串时写明正确格式。
func TestDecisionPointsRejectWhole(t *testing.T) {
	e := setup(t)
	_ = e
	cwd, _ := os.Getwd()
	hook(t, "claude", map[string]any{"session_id": "pt-2", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "继续", "prompt_id": "q0"})
	c := client.New(5 * time.Second)
	ctx := context.Background()
	key := "claude:pt-2"
	good := map[string]any{"question": "合格的点", "options": []any{map[string]any{"label": "甲"}, map[string]any{"label": "乙"}}}
	for name, tc := range map[string]struct {
		bad  map[string]any
		want []string
	}{
		"选项写成字符串":    {map[string]any{"question": "坏点", "options": []any{"甲", "乙"}}, []string{"第 2 个要决策的点", "第 1 项写成了字符串", `{"label"`, "第 2 项写成了字符串", "整条决策没有保存"}},
		"缺 question": {map[string]any{"options": []any{map[string]any{"label": "甲"}, map[string]any{"label": "乙"}}}, []string{"缺少 question", "整条决策没有保存"}},
		"选项不足":       {map[string]any{"question": "坏点", "options": []any{map[string]any{"label": "唯一"}}}, []string{"第 2 个要决策的点至少要 2 个有效选项", "整条决策没有保存"}},
	} {
		err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{"question": "打包 " + name, "session_key": key, "points": []any{good, tc.bad}}, nil)
		if err == nil {
			t.Fatalf("%s：应被拒绝，实际保存成功", name)
		}
		body := err.Error()
		t.Logf("%s：%s", name, body)
		for _, w := range tc.want {
			if !strings.Contains(body, w) {
				t.Fatalf("%s：报错缺少 %q：%s", name, w, body)
			}
		}
		if strings.Contains(body, "没有保存\n") || strings.Contains(body, "，没有保存\"") {
			t.Fatalf("%s：逐点说明不该再重复「没有保存」：%s", name, body)
		}
	}
	// 一条都没落库：重提不会出现重复决策
	var list struct {
		Decisions []struct{ Question string } `json:"decisions"`
	}
	if err := c.Do(ctx, "GET", "/agent/decisions?session_key="+key, nil, &list); err != nil {
		t.Fatal(err)
	}
	for _, d := range list.Decisions {
		if strings.HasPrefix(d.Question, "打包 ") {
			t.Fatalf("被拒绝的决策不该入库：%+v", d)
		}
	}
}
