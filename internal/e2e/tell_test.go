package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/store"
)

// closePrevWait 关闭测试里上一条尚未结束的模拟 parkWait（例如 asleep / drainQuiet 之后重开新等待时），
// 避免触发 R-435 同会话存活长连接防踢兜底。
func (e *env) closePrevWait(key string) {
	e.waitsMu.Lock()
	prev := e.waits[key]
	delete(e.waits, key)
	e.waitsMu.Unlock()
	if prev == nil {
		return
	}
	select {
	case <-prev.done:
		return
	default:
	}
	prev.cancel()
	<-prev.done
	// 等 daemon 侧收到连接关闭并清理 waiting 映射（通过 dedupe /wait/check 确认）
	c := client.New(2 * time.Second)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var chk struct {
			AlreadyWaiting bool `json:"already_waiting"`
		}
		if err := c.Do(context.Background(), "GET", "/wait/check?session_key="+key+"&dedupe=1", nil, &chk); err == nil && !chk.AlreadyWaiting {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *env) trackWait(key string) (context.Context, func()) {
	e.closePrevWait(key)
	wctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	tw := &activeTestWait{cancel: cancel, done: done}
	e.waitsMu.Lock()
	e.waits[key] = tw
	e.waitsMu.Unlock()
	e.t.Cleanup(cancel)
	return wctx, func() {
		cancel()
		close(done)
	}
}

// parkWait 让会话挂上 ks wait，返回结果通道。
func parkWait(t *testing.T, e *env, c *client.Client, key string) chan daemon.WaitResult {
	t.Helper()
	wctx, finish := e.trackWait(key)
	prev := e.session(key).ParkedUntil
	done := make(chan daemon.WaitResult, 1)
	go func() {
		defer finish()
		var res daemon.WaitResult
		_ = c.Do(wctx, "GET", "/wait?session_key="+key+"&timeout=20s", nil, &res)
		done <- res
	}()
	waitParked(e, key, prev, done) // 已有消息时会立刻返回
	return done
}

// waitParked 等 Hub 记下这一次新的 ks wait（或它已经返回）。只看 Parked 不够：上一次等待刚被唤醒时，
// 结束等待的事件还在 daemon 上送队列里，Hub 上 Parked 仍是 true，这时就当成已挂上，
// 新等待带的 --on 还没生效，紧接着的事件会按旧订阅送进来（10-24 CI 上 TestWaitSubscribe 偶发失败即此）。
// 每次等待的 parked_until 都不同，以它变了为准。
func waitParked(e *env, key string, prev *time.Time, done chan daemon.WaitResult) {
	e.waitFor(key+" 挂起", func() bool {
		if len(done) > 0 {
			return true
		}
		s := e.session(key)
		return s.Parked && s.ParkedUntil != nil && (prev == nil || !s.ParkedUntil.Equal(*prev))
	})
}

func woke(t *testing.T, done chan daemon.WaitResult, want ...string) string {
	t.Helper()
	select {
	case res := <-done:
		if res.Reason != "delivered" {
			t.Fatalf("应被消息唤醒：%+v", res)
		}
		for _, w := range want {
			if !strings.Contains(res.Text, w) {
				t.Fatalf("唤醒内容应包含 %q：%s", w, res.Text)
			}
		}
		return res.Text
	case <-time.After(10 * time.Second):
		t.Fatal("没有被唤醒")
	}
	return ""
}

// pendingCount 是用户收件箱里待决策的条数。
func pendingCount(e *env) int {
	var out struct {
		Decisions []store.Decision `json:"decisions"`
	}
	e.call("GET", "/api/decisions", nil, &out)
	n := 0
	for _, d := range out.Decisions {
		if d.Status == store.DecPending {
			n++
		}
	}
	return n
}

// 团队消息（R-135）：开发把 PM 派的需求设为待验收，挂着 ks wait 的 PM 立刻被唤醒，收到结论和达标数；
// 开发用 ks team tell 给 PM 留言，PM 收到；用户收件箱不多出决策；没有 PM 的项目不报错。
func TestTellPM(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()
	for _, sid := range []string{"pm", "dev"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:dev").Key != "" })

	// 还没有 PM：交验收、留言都不报错，也不送
	var r0 store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": "没 PM 的需求", "session_key": "claude:dev"}, &r0); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/requirements/"+r0.Code+"/status", map[string]any{"status": "review", "session_key": "claude:dev"}, nil); err != nil {
		t.Fatalf("没有 PM 时交验收不应报错：%v", err)
	}
	var tell struct {
		Delivered bool   `json:"delivered"`
		Message   string `json:"message"`
	}
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{"session_key": "claude:dev", "text": "在吗"}, &tell); err != nil {
		t.Fatalf("没有 PM 时留言不应报错：%v", err)
	}
	if tell.Delivered || tell.Message != "本项目当前没有主调度，消息未送达" {
		t.Fatalf("没有主调度时应返回「本项目当前没有主调度，消息未送达」且不报错：%+v", tell)
	}
	// 显式写 to=pm 和默认一样；ks team tell 与 MCP pm_notify 都走这个接口
	tell.Message = ""
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{"session_key": "claude:dev", "text": "在吗", "to": "主调度"}, &tell); err != nil || tell.Delivered || tell.Message != "本项目当前没有主调度，消息未送达" {
		t.Fatalf("to=主调度 也应返回未送达且不报错：%+v %v", tell, err)
	}
	if ds, _ := e.store.ListDecisions(ctx, nil, 100); func() bool {
		for _, d := range ds {
			if d.Kind == store.KindTell {
				return true
			}
		}
		return false
	}() {
		t.Fatal("没有主调度时不应有团队消息入队")
	}

	for _, kr := range [][2]string{{"claude:pm", "pm"}, {"claude:dev", "dev"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	woke(t, parkWait(t, e, c, "claude:pm"), "已上线待命") // 先收掉开发上线的消息（R-116）
	var r store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": "导出 CSV", "session_key": "claude:pm"}, &r); err != nil {
		t.Fatal(err)
	}
	e.allowRelease("claude:pm")
	drainQuiet(t, parkWait(t, e, c, "claude:pm"), "PM（改设置只告知）", "pm", "放行开关") // 用户打开放行开关，PM 默认订阅 settings（R-171），只告知（R-227），先收掉
	if err := c.Do(ctx, "POST", "/agent/requirements/"+r.Code+"/assign", map[string]any{"session_key": "claude:pm", "reason": "做法明确", "to": "claude:dev"}, nil); err != nil {
		t.Fatal(err)
	}
	c.Do(ctx, "POST", "/agent/sessions/claude:dev/link", map[string]any{"requirement": r.Code}, nil)
	if err := c.Do(ctx, "POST", "/agent/requirements/"+r.Code+"/evidence", map[string]any{"kind": "test", "session_key": "claude:dev", "verdict": "列表页能导出 CSV",
		"blocks": []any{map[string]any{"type": "checklist", "items": []any{
			map[string]any{"criterion": 1, "text": "能导出", "result": "pass"},
			map[string]any{"criterion": 2, "text": "表头冻结", "result": "pass"},
			map[string]any{"criterion": 3, "text": "大文件", "result": "ask"},
		}}}}, nil); err != nil {
		t.Fatal(err)
	}
	before := pendingCount(e)

	// PM 挂着 ks wait；开发交验收 → PM 被唤醒，看到结论和达标数
	done := parkWait(t, e, c, "claude:pm")
	if err := c.Do(ctx, "POST", "/agent/requirements/"+r.Code+"/status", map[string]any{"status": "review", "session_key": "claude:dev"}, nil); err != nil {
		t.Fatal(err)
	}
	text := woke(t, done, "团队消息", r.Code, "已提交验收", "列表页能导出 CSV", "达标 2 / 3")
	if strings.Contains(text, "用户已对你之前提出的决策") {
		t.Fatalf("团队消息不应写成用户答复：%s", text)
	}
	if n := pendingCount(e); n != before {
		t.Fatalf("用户收件箱不应多出决策：%d → %d", before, n)
	}

	// 开发给 PM 留言 → PM 被唤醒；用户收不到
	done = parkWait(t, e, c, "claude:pm")
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{"session_key": "claude:dev", "text": "接口文档没写分页，先按 50 条做了", "requirement": r.Code}, &tell); err != nil {
		t.Fatal(err)
	}
	if !tell.Delivered {
		t.Fatalf("应送给 PM：%+v", tell)
	}
	woke(t, done, "团队消息", "（开发）claude:dev", r.Code, "先按 50 条做了")
	if n := pendingCount(e); n != before {
		t.Fatalf("留言不应进用户收件箱：%d → %d", before, n)
	}
	var decs struct {
		Decisions []store.Decision `json:"decisions"`
	}
	e.call("GET", "/api/decisions", nil, &decs)
	tells := 0
	for _, d := range decs.Decisions {
		if d.Kind == store.KindTell && d.RequirementID != "" && d.Question != "需求订阅" { // 需求订阅提醒（R-249 P4，PM 建的需求因关联而订阅）另算
			tells++
			if d.SessionKey != "claude:pm" {
				t.Fatalf("团队消息只送给 PM：%+v", d)
			}
		}
	}
	if tells != 2 {
		t.Fatalf("应有 2 条团队消息，实际 %d", tells)
	}

	// PM 自己交验收不给自己发
	var r2 store.Requirement
	c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": "PM 自己做的", "session_key": "claude:pm"}, &r2)
	c.Do(ctx, "POST", "/agent/requirements/"+r2.Code+"/status", map[string]any{"status": "review", "session_key": "claude:pm"}, nil)
	e.call("GET", "/api/decisions", nil, &decs)
	for _, d := range decs.Decisions {
		if d.Kind == store.KindTell && d.RequirementID == r2.ID {
			t.Fatal("PM 自己交验收不应给自己发团队消息")
		}
	}
}

// tellCount 是送给 key 的团队消息条数。
func tellCount(e *env, key string) int {
	var out struct {
		Decisions []store.Decision `json:"decisions"`
	}
	e.call("GET", "/api/decisions", nil, &out)
	n := 0
	for _, d := range out.Decisions {
		// 身份变动通知（R-319，只告知）另由 presence_test.go 检查，这里不计
		if d.Kind == store.KindTell && d.SessionKey == key && !strings.HasPrefix(d.Answer, "身份变动（presence · ") {
			n++
		}
	}
	return n
}

// 开发上线通知 PM（R-116）：PM 挂着 ks wait 时，新开发 ks role dev，PM 几秒内被唤醒；
// 同一次在线再挂 ks wait 不重复报；你批准开开发会话后的接入语横幅因开发够数被清除时一并告诉 PM（R-169）；
// 开发离线后重新上线、第一次挂上 ks wait 时再报一次。
func TestDevOnlineTellsPM(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()
	for _, sid := range []string{"pm", "dev"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:dev").Key != "" })
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:pm", "role": "pm"}, nil); err != nil {
		t.Fatal(err)
	}
	// PM 推荐开 1 个开发、你批准（R-169）→ 项目页出现接入语横幅；PM 先收到「批准」
	var rec struct {
		Decision store.Decision `json:"decision"`
	}
	if err := c.Do(ctx, "POST", "/agent/team/recommend", map[string]any{"session_key": "claude:pm", "count": 1, "reason": "R-1 要和用户多轮看效果", "tool": "claude"}, &rec); err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": rec.Decision.Code, "answer": "批准"}}}, nil)
	woke(t, parkWait(t, e, c, "claude:pm"), "批准")
	before := pendingCount(e)

	// PM 挂着 ks wait；开发声明身份 → PM 被唤醒：开发上线 + 横幅已撤下
	done := parkWait(t, e, c, "claude:pm")
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:dev", "role": "dev"}, nil); err != nil {
		t.Fatal(err)
	}
	woke(t, done, "团队消息", "claude:dev", "已上线待命", "req_assign", "在线开发会话已达到用户批准的 1 个，接入语横幅已撤下")
	if n := pendingCount(e); n != before {
		t.Fatalf("上线通知不应进用户收件箱：%d → %d", before, n)
	}

	// 同一次在线，开发挂上 ks wait：不重复报
	parkWait(t, e, c, "claude:dev")
	time.Sleep(300 * time.Millisecond)
	if n := tellCount(e, "claude:pm"); n != 1 {
		t.Fatalf("同一次在线只报一次，实际 %d 条", n)
	}

	// 开发离线后重新上线：第一次挂上 ks wait 时再报
	hook(t, "claude", map[string]any{"session_id": "dev", "cwd": cwd, "hook_event_name": "SessionEnd"})
	e.waitFor("开发离线", func() bool { return e.session("claude:dev").State == store.StateEnded })
	hook(t, "claude", map[string]any{"session_id": "dev", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "继续", "prompt_id": "p1"})
	e.waitFor("开发回来", func() bool { return e.session("claude:dev").State == store.StateRunning })
	done = parkWait(t, e, c, "claude:pm")
	parkWait(t, e, c, "claude:dev")
	woke(t, done, "已上线待命", "claude:dev")
	if n := tellCount(e, "claude:pm"); n != 2 {
		t.Fatalf("重新上线应再报一次，实际 %d 条", n)
	}
}
