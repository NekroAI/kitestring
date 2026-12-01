package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-431（修复一）：后台 ks wait 秒退（启动前已答复、连上后短时答复、团队消息）遇 Stop hook 拦截时，
// Stop hook 直接内联刚送达的决策编号与完整答复正文，且消费后不重复带出、不死循环。
func TestWaitFastExitStopHookInlinesDelivery(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	prompt := func(sid, id, text string) {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": text, "prompt_id": id})
	}
	stop := func(sid string) string {
		return hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "Stop"})
	}
	blocked := func(out string) bool { return strings.Contains(out, `"decision":"block"`) }

	prompt("r431-pm", "p0", "推进 R-431")
	prompt("r431-dev", "p0", "协助")
	e.waitFor("会话入库", func() bool {
		return e.session("claude:r431-pm").ProjectID != "" && e.session("claude:r431-dev").ProjectID != ""
	})
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:r431-pm", "role": "pm"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:r431-dev", "role": "dev"}, nil); err != nil {
		t.Fatal(err)
	}
	// 等身份同步到 daemon
	e.waitFor("PM 身份同步到 daemon", func() bool { return blocked(stop("r431-pm")) })
	// 新轮次，先把上线通知等清掉，保证后续测试只测目标决策
	prompt("r431-pm", "p1", "准备提问")
	// 吸走已有的团队上线通知（如有）
	for i := 0; i < 3; i++ {
		var tmp daemon.WaitResult
		_ = c.Do(ctx, "GET", "/wait?session_key=claude:r431-pm&timeout=100ms", nil, &tmp)
		if tmp.Reason != "delivered" {
			break
		}
	}
	prompt("r431-pm", "p2", "开始测试情形一")

	// 情形一：启动 ks wait 前决策已答复 -> ks wait 秒退 -> Stop hook 直接内联编号与完整答复正文
	var d1 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"session_key": "claude:r431-pm",
		"question":    "导出任务采用同步还是异步？",
		"options":     []string{"同步", "异步"},
	}, &d1); err != nil {
		t.Fatal(err)
	}
	ans1 := "选异步队列，完成后通过团队消息回传结果链接。"
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": d1.Code, "answer": ans1}},
	}, nil)

	// 等答复推到 daemon 后立刻调 /wait，模拟“启动前已答复、后台 ks wait 秒退”
	var res1 daemon.WaitResult
	e.waitFor("ks wait 秒退拿到 D1 答复", func() bool {
		if err := c.Do(ctx, "GET", "/wait?session_key=claude:r431-pm&timeout=200ms", nil, &res1); err != nil {
			return false
		}
		return res1.Reason == "delivered" && strings.Contains(res1.Text, d1.Code)
	})
	e.waitFor("D1 已记为 ks-wait 送达", func() bool {
		var cur store.Decision
		_ = c.Do(ctx, "GET", "/agent/decisions/"+d1.Code+"?session_key=claude:r431-pm", nil, &cur)
		return cur.Status == store.DecDelivered && cur.DeliveredTurn == "ks-wait"
	})

	// 紧接着触发 Stop hook：应拦下并直接内联 D1 编号与完整答复正文
	stopOut1 := stop("r431-pm")
	if !blocked(stopOut1) {
		t.Fatalf("秒退后 Stop hook 应拦下并带出答复：%s", stopOut1)
	}
	if !strings.Contains(stopOut1, d1.Code) || !strings.Contains(stopOut1, ans1) {
		t.Fatalf("Stop hook 拦截理由应直接内联 %s 与完整答复 %q，实际：%s", d1.Code, ans1, stopOut1)
	}

	// 处理完后挂上新的空闲 ks wait，再触发 Stop 应正常放行，不重复带出也不死循环
	idleDone := make(chan daemon.WaitResult, 1)
	go func() {
		var r daemon.WaitResult
		_ = c.Do(ctx, "GET", "/wait?session_key=claude:r431-pm&timeout=2s", nil, &r)
		idleDone <- r
	}()
	e.waitFor("新 ks wait 已挂起", func() bool { return e.session("claude:r431-pm").Parked })
	if out := stop("r431-pm"); blocked(out) {
		t.Fatalf("二次处理后挂起新 ks wait 应正常放行：%s", out)
	}
	e.waitFor("进入待命态", func() bool { return e.session("claude:r431-pm").State == store.StateParked })
	<-idleDone

	// 情形二：ks wait 连上后短时（~150ms）才答复 -> ks wait 秒退 -> Stop hook 内联正文 -> 二次 Stop 不重复带出
	prompt("r431-pm", "p3", "开始测试情形二")
	var d2 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"session_key": "claude:r431-pm",
		"question":    "是否开启灰度开关？",
		"options":     []string{"开 10%", "先不开"},
	}, &d2); err != nil {
		t.Fatal(err)
	}
	ans2 := "先开 10% 灰度并观察 30 分钟错误率。"
	wait2 := make(chan daemon.WaitResult, 1)
	go func() {
		var r daemon.WaitResult
		_ = c.Do(ctx, "GET", "/wait?session_key=claude:r431-pm&timeout=5s", nil, &r)
		wait2 <- r
	}()
	e.waitFor("第二次 ks wait 已连上", func() bool { return e.session("claude:r431-pm").Parked })
	time.Sleep(120 * time.Millisecond)
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": d2.Code, "answer": ans2}},
	}, nil)
	res2 := <-wait2
	if res2.Reason != "delivered" || !strings.Contains(res2.Text, d2.Code) {
		t.Fatalf("连上后短时答复应唤醒 ks wait：%+v", res2)
	}

	stopOut2 := stop("r431-pm")
	if !blocked(stopOut2) || !strings.Contains(stopOut2, d2.Code) || !strings.Contains(stopOut2, ans2) {
		t.Fatalf("连上瞬间答复秒退后，Stop hook 应内联 %s 与 %q，实际：%s", d2.Code, ans2, stopOut2)
	}
	// 再调一次 Stop（不挂新 ks wait）：不得重复带出 D2，应走常规常驻拦截，连拦 2 次后第 3 次放行不死循环
	stopOut2Again := stop("r431-pm")
	if strings.Contains(stopOut2Again, d2.Code) || strings.Contains(stopOut2Again, ans2) {
		t.Fatalf("已内联过的 D2 不得在后续 Stop 重复带出：%s", stopOut2Again)
	}
	if !blocked(stopOut2Again) {
		t.Fatalf("常驻会话未挂 ks wait 应回退到常规拦下：%s", stopOut2Again)
	}
	if !blocked(stop("r431-pm")) {
		t.Fatal("常驻第 2 次未挂 ks wait 应继续常规拦下")
	}
	if blocked(stop("r431-pm")) {
		t.Fatal("常驻连续常规拦下 2 次后应放行，绝不死循环")
	}

	// 情形三：团队消息触发后台 ks wait 秒退，同样由 Stop hook 内联带出
	prompt("r431-pm", "p4", "测试团队消息秒退")
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": "claude:r431-dev",
		"to":          "pm",
		"text":        "R-431 单测已全绿，准备交验收",
	}, nil); err != nil {
		t.Fatal(err)
	}
	var res3 daemon.WaitResult
	e.waitFor("ks wait 秒退拿到团队消息", func() bool {
		if err := c.Do(ctx, "GET", "/wait?session_key=claude:r431-pm&timeout=200ms", nil, &res3); err != nil {
			return false
		}
		return res3.Reason == "delivered" && strings.Contains(res3.Text, "R-431 单测已全绿")
	})
	stopOut3 := stop("r431-pm")
	if !blocked(stopOut3) || !strings.Contains(stopOut3, "R-431 单测已全绿，准备交验收") {
		t.Fatalf("团队消息秒退后 Stop hook 应直接内联消息正文：%s", stopOut3)
	}
}

// R-431（修复二）：Agent 决策回查 API（单条按编号/ID 查询、列表按状态/需求/条数筛选）与严格同项目权限隔离。
func TestDecisionGetAndListProjectIsolation(t *testing.T) {
	e := setup(t)
	c := client.New(30 * time.Second)
	ctx := context.Background()

	dirA := filepath.Join(t.TempDir(), "proj-alpha")
	dirB := filepath.Join(t.TempDir(), "proj-beta")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	hook(t, "claude", map[string]any{"session_id": "alpha-1", "cwd": dirA, "hook_event_name": "UserPromptSubmit", "prompt": "alpha 工作", "prompt_id": "a0"})
	hook(t, "claude", map[string]any{"session_id": "beta-1", "cwd": dirB, "hook_event_name": "UserPromptSubmit", "prompt": "beta 工作", "prompt_id": "b0"})
	e.waitFor("两个项目会话均已入库", func() bool {
		sa, sb := e.session("claude:alpha-1"), e.session("claude:beta-1")
		return sa.ProjectID != "" && sb.ProjectID != "" && sa.ProjectID != sb.ProjectID
	})

	// 在项目 A、B 分别建需求与决策
	var reqA, reqB store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"session_key": "claude:alpha-1", "title": "Alpha 需求"}, &reqA); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"session_key": "claude:beta-1", "title": "Beta 需求"}, &reqB); err != nil {
		t.Fatal(err)
	}

	var dA1, dA2, dB1 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"session_key":        "claude:alpha-1",
		"requirement":        reqA.Code,
		"question":           "Alpha 用方案一还是方案二？",
		"options":            []string{"方案一", "方案二"},
		"recommended_option": 1,
		"recommendation":     "方案二更稳妥",
	}, &dA1); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"session_key": "claude:alpha-1",
		"requirement": "none",
		"question":    "Alpha 临时待答问题？",
		"options":     []string{"要", "不要"},
	}, &dA2); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"session_key": "claude:beta-1",
		"requirement": reqB.Code,
		"question":    "Beta 机密决策？",
		"options":     []string{"X", "Y"},
	}, &dB1); err != nil {
		t.Fatal(err)
	}

	// 回答 dA1 与 dB1，并给 Alpha 写一条需求留言（kind=comment）确认不会混进 decision list
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{
			{"ref": dA1.Code, "answer": "选方案二，并保留回退开关", "reason": "降低线上风险"},
			{"ref": dB1.Code, "answer": "Beta 机密答复内容"},
		},
	}, nil)
	if err := c.Do(ctx, "POST", "/agent/requirements/"+reqA.Code+"/comments", map[string]any{
		"session_key": "claude:alpha-1",
		"text":        "普通留言不应出现在 decision list",
	}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. 同项目按编号与 ID 查询单条均成功，且返回完整答复与附言
	var got store.Decision
	if err := c.Do(ctx, "GET", "/agent/decisions/"+dA1.Code+"?session_key=claude:alpha-1", nil, &got); err != nil {
		t.Fatalf("同项目按编号查单条应成功：%v", err)
	}
	if got.Answer != "选方案二，并保留回退开关" || got.AnswerReason != "降低线上风险" || got.RequirementCode != reqA.Code {
		t.Fatalf("单条决策详情字段不对：%+v", got)
	}
	var gotByID store.Decision
	if err := c.Do(ctx, "GET", "/agent/decisions/"+dA1.ID+"?session_key=claude:alpha-1", nil, &gotByID); err != nil || gotByID.Code != dA1.Code {
		t.Fatalf("同项目按 ID 查单条应成功：err=%v got=%+v", err, gotByID)
	}

	// 2. 跨项目按编号/ID 查询单条必须被拒（不泄露其他项目决策）
	if err := c.Do(ctx, "GET", "/agent/decisions/"+dB1.Code+"?session_key=claude:alpha-1", nil, &got); err == nil || !strings.Contains(err.Error(), "不属于你所在的项目") {
		t.Fatalf("跨项目查询单条决策应被拒绝，实际：%v", err)
	}
	if err := c.Do(ctx, "GET", "/agent/decisions/"+dB1.ID+"?session_key=claude:alpha-1", nil, &got); err == nil || !strings.Contains(err.Error(), "不属于你所在的项目") {
		t.Fatalf("跨项目按 ID 查询单条决策应被拒绝，实际：%v", err)
	}

	// 3. 列表查询只返回本项目的 kind=decision，支持按状态 / 需求 / 条数筛选
	var list struct {
		Decisions []store.Decision `json:"decisions"`
	}
	if err := c.Do(ctx, "GET", "/agent/decisions?session_key=claude:alpha-1", nil, &list); err != nil {
		t.Fatalf("查询本项目决策列表失败：%v", err)
	}
	if len(list.Decisions) != 2 || list.Decisions[0].Code != dA2.Code || list.Decisions[1].Code != dA1.Code {
		t.Fatalf("应按编号倒序只返回本项目 2 条 decision（不含 Beta 与 comment），得到：%d 条 %+v", len(list.Decisions), list.Decisions)
	}

	// 按状态过滤
	list.Decisions = nil
	if err := c.Do(ctx, "GET", "/agent/decisions?session_key=claude:alpha-1&status=pending", nil, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Decisions) != 1 || list.Decisions[0].Code != dA2.Code {
		t.Fatalf("按 status=pending 应只返回 %s，得到：%+v", dA2.Code, list.Decisions)
	}

	// 按关联需求过滤
	list.Decisions = nil
	if err := c.Do(ctx, "GET", "/agent/decisions?session_key=claude:alpha-1&requirement="+reqA.Code, nil, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Decisions) != 1 || list.Decisions[0].Code != dA1.Code {
		t.Fatalf("按 requirement=%s 应只返回 %s，得到：%+v", reqA.Code, dA1.Code, list.Decisions)
	}

	// 按 limit 限制条数
	list.Decisions = nil
	if err := c.Do(ctx, "GET", "/agent/decisions?session_key=claude:alpha-1&limit=1", nil, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Decisions) != 1 || list.Decisions[0].Code != dA2.Code {
		t.Fatalf("limit=1 应只返回最新一条 %s，得到：%+v", dA2.Code, list.Decisions)
	}

	// 跨项目按 requirement 过滤必须被拒
	if err := c.Do(ctx, "GET", "/agent/decisions?session_key=claude:alpha-1&requirement="+reqB.Code, nil, &list); err == nil || !strings.Contains(err.Error(), "不属于你所在的项目") {
		t.Fatalf("跨项目按需求过滤应被拒绝，实际：%v", err)
	}

	// 缺少 session_key 查询列表必须被拒
	if err := c.Do(ctx, "GET", "/agent/decisions", nil, &list); err == nil {
		t.Fatal("缺少 session_key 查询列表应返回错误")
	}
}
