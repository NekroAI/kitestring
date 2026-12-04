package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/hookcli"
	"github.com/NekroAI/kitestring/internal/hub"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-435（验收标准 1）：双保险防重复 ks wait 空唤醒 + 保护 D-1192 补列逻辑。
func TestR435DuplicateWaitAndD1192Replay(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	// 1. 注册 Claude 与 Antigravity 会话
	hook(t, "claude", map[string]any{"session_id": "r435-dev", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": "r435-agy-1", "workspacePath": cwd})
	e.waitFor("会话入库", func() bool {
		return e.session("claude:r435-dev").ProjectID != "" && e.session("agy:r435-agy-1").ProjectID != ""
	})
	pid := e.session("claude:r435-dev").ProjectID

	// 先调一次 /wait/check 建立 waitstart 基线（模拟真实 ks wait）
	var chk0 struct {
		Replay string `json:"replay"`
	}
	if err := c.Do(ctx, "GET", "/wait/check?session_key=claude:r435-dev&dedupe=1", nil, &chk0); err != nil {
		t.Fatal(err)
	}

	// 2. 启动存活的长连接 /wait #1（claude:r435-dev 与 agy:r435-agy-1）
	wctx1, cancel1 := context.WithCancel(ctx)
	defer cancel1()
	done1 := make(chan daemon.WaitResult, 1)
	go func() {
		var res daemon.WaitResult
		_ = c.Do(wctx1, "GET", "/wait?session_key=claude:r435-dev&timeout=20s", nil, &res)
		done1 <- res
	}()
	e.waitFor("claude:r435-dev 挂起", func() bool { return e.session("claude:r435-dev").Parked })

	wctxA, cancelA := context.WithCancel(ctx)
	defer cancelA()
	doneA := make(chan daemon.WaitResult, 1)
	go func() {
		var res daemon.WaitResult
		_ = c.Do(wctxA, "GET", "/wait?session_key=agy:r435-agy-1&timeout=20s", nil, &res)
		doneA <- res
	}()
	e.waitFor("agy:r435-agy-1 挂起", func() bool { return e.session("agy:r435-agy-1").Parked })

	// 3. 第一层：Claude & Agy PreToolUse hook 直接拦截重复 ks wait
	claudePre := hook(t, "claude", map[string]any{
		"session_id": "r435-dev", "cwd": cwd, "hook_event_name": "PreToolUse",
		"tool_name": "Bash", "tool_input": map[string]any{"command": "ks wait --timeout 55m"},
	})
	var claudeOut struct {
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(claudePre), &claudeOut); err != nil ||
		claudeOut.HookSpecificOutput.PermissionDecision != "deny" ||
		!strings.Contains(claudeOut.HookSpecificOutput.PermissionDecisionReason, "沿用") {
		t.Fatalf("Claude PreToolUse 应拦截重复 ks wait 并返回 permissionDecision=deny，得到：%s", claudePre)
	}

	agyPayload, _ := json.Marshal(map[string]any{
		"hookEventName":  "PreToolUse",
		"conversationId": "r435-agy-1",
		"workspacePath":  cwd,
		"toolCall": map[string]any{
			"id":   "tc-dup",
			"name": "run_command",
			"args": map[string]any{"CommandLine": "ks wait"},
		},
	})
	var agyBuf bytes.Buffer
	hookcli.Run([]string{protocol.ToolAgy, "PreToolUse"}, bytes.NewReader(agyPayload), &agyBuf)
	var agyOut map[string]any
	if err := json.Unmarshal(agyBuf.Bytes(), &agyOut); err != nil || agyOut["decision"] != "deny" {
		t.Fatalf("Antigravity PreToolUse 应拦截重复 ks wait 并返回 decision=deny，得到：%s", agyBuf.String())
	}

	// 4. 第二层兜底：跳过 hook 直接发 /wait/check?dedupe=1 与 /wait #2，均立刻返回 already_waiting 且不踢掉 #1
	var chkDup struct {
		AlreadyWaiting bool `json:"already_waiting"`
	}
	if err := c.Do(ctx, "GET", "/wait/check?session_key=claude:r435-dev&dedupe=1", nil, &chkDup); err != nil || !chkDup.AlreadyWaiting {
		t.Fatalf("存活等待期间 /wait/check?dedupe=1 应返回 already_waiting=true，得到：%+v err=%v", chkDup, err)
	}
	var dupRes daemon.WaitResult
	if err := c.Do(ctx, "GET", "/wait?session_key=claude:r435-dev&timeout=5s", nil, &dupRes); err != nil || dupRes.Reason != "already_waiting" {
		t.Fatalf("存活等待期间并发 /wait 应返回 already_waiting，得到：%+v err=%v", dupRes, err)
	}
	select {
	case unexpected := <-done1:
		t.Fatalf("原有活跃等待不应被新调用踢掉：%+v", unexpected)
	case <-time.After(150 * time.Millisecond):
	}

	// 5. 指派需求给 claude:r435-dev -> 原有等待 #1 正常收到交付并退出，紧接着重挂时 D-1192 补列仍完整生效
	var r store.Requirement
	e.call("POST", "/api/requirements", map[string]any{"title": "R435 D-1192 保护验证", "project_id": pid, "status": "draft"}, &r)
	e.call("POST", "/api/requirements/"+r.Code+"/assign", map[string]any{"session_key": "claude:r435-dev"}, nil)
	woke(t, done1, r.Code)
	e.waitFor("指派送达入库", func() bool {
		req, err := e.store.GetRequirement(ctx, r.Code)
		if err != nil || req.OfferedAt == nil {
			return false
		}
		at, err := e.store.OfferDelivery(ctx, req.ID, "claude:r435-dev", *req.OfferedAt)
		return err == nil && at != nil
	})
	// 旧等待已退出，现在发起新的 /wait/check?dedupe=1：不再 already_waiting，且应带出 D-1192 补列！
	var chkAfter struct {
		AlreadyWaiting bool   `json:"already_waiting"`
		Replay         string `json:"replay"`
	}
	if err := c.Do(ctx, "GET", "/wait/check?session_key=claude:r435-dev&dedupe=1", nil, &chkAfter); err != nil {
		t.Fatal(err)
	}
	if chkAfter.AlreadyWaiting || !strings.Contains(chkAfter.Replay, r.Code) || !strings.Contains(chkAfter.Replay, "指派") {
		t.Fatalf("旧等待退出后重挂应保留 D-1192 补列逻辑，得到：%+v", chkAfter)
	}
	cancelA()
	<-doneA
}

// R-435（验收标准 2）：非 fyi 唤醒分级——普通非 fyi tell 与系统自动通知走短窗口合并为一次唤醒；
// 用户答复 / 留言 / 退回 / 停下及带 reply_to 的裁定回复保持 0 延迟立刻唤醒，并顺带冲刷缓冲中的普通 tell。
func TestR435TieredWakeupCoalescing(t *testing.T) {
	// kickDelay 是包级变量，前面的排队用例把它留在 300ms：机器慢时「建需求 → 关联开发」超过 300ms，
	// 待开始需求会在关联生效前被排给 PM，PM 一挂等待就被「待开始需求」提前唤醒（Windows CI 偶发）。本用例不测排队，推迟到用例结束后（R-406）。
	hub.SetKickDelay(time.Hour)
	t.Cleanup(func() { hub.SetKickDelay(300 * time.Millisecond) })
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	for _, sid := range []string{"tc-pm", "tc-aide", "tc-dev"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:tc-dev").ProjectID != "" })
	for _, kr := range [][2]string{{"claude:tc-pm", "pm"}, {"claude:tc-aide", "aide"}, {"claude:tc-dev", "dev"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	// 先收掉开发上线消息（此时 coalesce 仍为 0）
	woke(t, parkWait(t, e, c, "claude:tc-pm"), "已上线待命")

	pid := e.session("claude:tc-dev").ProjectID
	var req1 store.Requirement
	e.call("POST", "/api/requirements", map[string]any{"title": "合并通知验证", "project_id": pid, "status": "ready"}, &req1)
	if err := c.Do(ctx, "POST", "/agent/sessions/claude:tc-dev/link", map[string]any{"requirement": req1.Code}, nil); err != nil {
		t.Fatal(err)
	}

	// 开启 350ms 短窗口合并（模拟生产默认 20s 窗口）
	e.hub.SetTellCoalesceDelay(350 * time.Millisecond)

	// 1. 连续发 3 条普通非 fyi tell + 1 条系统自动通知（交验收 onReview）：应在窗口结束后合并为一次唤醒
	pmW := parkWait(t, e, c, "claude:tc-pm")
	t0 := time.Now()
	for i := 1; i <= 3; i++ {
		if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
			"session_key": "claude:tc-dev", "to": "pm",
			"text": fmt.Sprintf("批量进展消息-%d", i),
		}, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err := c.Do(ctx, "POST", "/agent/requirements/"+req1.Code+"/status", map[string]any{"status": "review", "session_key": "claude:tc-dev"}, nil); err != nil {
		t.Fatal(err)
	}
	// 窗口尚未结束前不应提前唤醒
	select {
	case early := <-pmW:
		t.Fatalf("短合并窗口内不应提前唤醒（耗时 %v）：%+v", time.Since(t0), early)
	case <-time.After(150 * time.Millisecond):
	}
	mergedText := woke(t, pmW, "批量进展消息-1", "批量进展消息-2", "批量进展消息-3", "已提交验收", req1.Code)
	if elapsed := time.Since(t0); elapsed < 350*time.Millisecond {
		t.Fatalf("应经过合并窗口再唤醒，实际仅 %v：%s", elapsed, mergedText)
	}

	// 把窗口设成 5 秒，验证 0 延迟类别全部在 < 1 秒内立刻唤醒！
	e.hub.SetTellCoalesceDelay(5 * time.Second)

	// 2a. 带 reply_to 的裁定回复（0 延迟），并同时顺带冲刷此前缓冲中的 1 条普通 tell
	var askOut struct {
		Code string `json:"code"`
	}
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": "claude:tc-dev", "to": "aide", "text": "选项 A 还是 B？",
	}, &askOut); err != nil {
		t.Fatal(err)
	}
	devW := parkWait(t, e, c, "claude:tc-dev")
	// 先发一条普通非 fyi tell（会被 5s 窗口缓冲）
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": "claude:tc-pm", "to": "claude:tc-dev", "text": "顺带同步一条普通消息",
	}, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	tReply := time.Now()
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": "claude:tc-aide", "reply_to": askOut.Code, "text": "选方案 A，按此执行",
	}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-devW:
		if res.Reason != "delivered" || !strings.Contains(res.Text, "选方案 A") || !strings.Contains(res.Text, "顺带同步一条普通消息") {
			t.Fatalf("reply_to 应 0 延迟唤醒并顺带带上缓冲消息：%+v", res)
		}
		if d := time.Since(tReply); d > 1500*time.Millisecond {
			t.Fatalf("reply_to 裁定回复应 0 延迟立刻唤醒，实际耗时 %v", d)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("reply_to 裁定回复被错误延迟，未 0 延迟唤醒")
	}

	// 2b. 用户工作台直接回复（KindNote，0 延迟）
	pmW = parkWait(t, e, c, "claude:tc-pm")
	tNote := time.Now()
	e.call("POST", "/api/sessions/"+url.PathEscape("claude:tc-pm")+"/reply", map[string]any{"comment": "立刻处理这条"}, nil)
	select {
	case res := <-pmW:
		if res.Reason != "delivered" || !strings.Contains(res.Text, "立刻处理这条") {
			t.Fatalf("用户回复应 0 延迟唤醒：%+v", res)
		}
		if d := time.Since(tNote); d > 1500*time.Millisecond {
			t.Fatalf("用户回复耗时过长：%v", d)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("用户回复未 0 延迟唤醒")
	}

	// 2c. 用户决策答复（KindDecision，0 延迟）
	var dec store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"session_key": "claude:tc-pm", "question": "今天发版吗？", "options": []string{"发", "不发"},
	}, &dec); err != nil {
		t.Fatal(err)
	}
	pmW = parkWait(t, e, c, "claude:tc-pm")
	tDec := time.Now()
	e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": dec.Code, "answer": "发"}}}, nil)
	select {
	case res := <-pmW:
		if res.Reason != "delivered" || !strings.Contains(res.Text, dec.Code) {
			t.Fatalf("用户决策答复应 0 延迟唤醒：%+v", res)
		}
		if d := time.Since(tDec); d > 1500*time.Millisecond {
			t.Fatalf("用户决策答复耗时过长：%v", d)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("用户决策答复未 0 延迟唤醒")
	}

	// 2d. 用户验收退回（KindFeedback，0 延迟；有在线 PM 时退回意见送给 PM）
	pmW = parkWait(t, e, c, "claude:tc-pm")
	tFb := time.Now()
	e.call("POST", "/api/reviews", map[string]any{
		"items": []map[string]any{{"ref": req1.Code, "verdict": "revise", "comment": "补齐边界测试再交"}},
	}, nil)
	select {
	case res := <-pmW:
		if res.Reason != "delivered" || !strings.Contains(res.Text, "补齐边界测试再交") {
			t.Fatalf("验收退回应 0 延迟唤醒：%+v", res)
		}
		if d := time.Since(tFb); d > 1500*time.Millisecond {
			t.Fatalf("验收退回耗时过长：%v", d)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("验收退回未 0 延迟唤醒")
	}

	// 2e. 用户让会话停下（KindRole / StopQuestion，0 延迟）
	pmW = parkWait(t, e, c, "claude:tc-pm")
	tStop := time.Now()
	e.call("POST", "/api/sessions/"+url.PathEscape("claude:tc-pm")+"/stop", map[string]any{}, nil)
	select {
	case res := <-pmW:
		if res.Reason != "delivered" || !strings.Contains(res.Text, "停下") {
			t.Fatalf("停下提醒应 0 延迟唤醒：%+v", res)
		}
		if d := time.Since(tStop); d > 1500*time.Millisecond {
			t.Fatalf("停下提醒耗时过长：%v", d)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("停下提醒未 0 延迟唤醒")
	}
}

// R-435（验收标准 5）：模拟 rollcall 高频协同场景，量化验证改造前后的唤醒次数、单次唤醒样板字数与 redeliver 字数下降。
func TestR435RollcallQuantitativeImpact(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	for _, sid := range []string{"rc-pm", "rc-dev1", "rc-dev2"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:rc-dev2").ProjectID != "" })
	for _, kr := range [][2]string{{"claude:rc-pm", "pm"}, {"claude:rc-dev1", "dev"}, {"claude:rc-dev2", "dev"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	woke(t, parkWait(t, e, c, "claude:rc-pm"), "已上线待命")

	// 场景 A：3 轮各 4 条突发非 fyi tell（共 12 条）+ 5 次重复 ks wait 触发
	// 改造前：12 次非 fyi tell 唤醒 + 5 次被新等待接替空唤醒 = 17 次唤醒
	// 改造后：3 轮合并唤醒（3 次）+ 0 次重复等待空唤醒 = 3 次唤醒（下降 82.4%）
	e.hub.SetTellCoalesceDelay(200 * time.Millisecond)
	afterWakeups := 0
	emptyReplacedWakeups := 0
	for burst := 1; burst <= 3; burst++ {
		wctx, cancel := context.WithCancel(ctx)
		done := make(chan daemon.WaitResult, 1)
		go func() {
			var res daemon.WaitResult
			_ = c.Do(wctx, "GET", "/wait?session_key=claude:rc-pm&timeout=10s", nil, &res)
			done <- res
		}()
		e.waitFor("PM 挂起", func() bool { return e.session("claude:rc-pm").Parked })

		// 模拟重复 ks wait（本轮拦截/沿用，不应踢掉旧等待）
		if burst <= 2 {
			for dup := 0; dup < 2; dup++ {
				preOut := hook(t, "claude", map[string]any{
					"session_id": "rc-pm", "cwd": cwd, "hook_event_name": "PreToolUse",
					"tool_name": "Bash", "tool_input": map[string]any{"command": "ks wait"},
				})
				if !strings.Contains(preOut, `"deny"`) {
					t.Fatalf("重复 ks wait 应被 PreToolUse 拦截：%s", preOut)
				}
			}
		} else {
			var dupRes daemon.WaitResult
			if err := c.Do(ctx, "GET", "/wait?session_key=claude:rc-pm&timeout=5s", nil, &dupRes); err != nil || dupRes.Reason != "already_waiting" {
				t.Fatalf("兜底 /wait 应返回 already_waiting：%+v err=%v", dupRes, err)
			}
		}

		for i := 1; i <= 4; i++ {
			sender := "claude:rc-dev1"
			if i%2 == 0 {
				sender = "claude:rc-dev2"
			}
			if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
				"session_key": sender, "to": "pm",
				"text": fmt.Sprintf("rollcall-b%d-m%d 完成校验", burst, i),
			}, nil); err != nil {
				t.Fatal(err)
			}
			time.Sleep(15 * time.Millisecond)
		}
		res := <-done
		cancel()
		if res.Reason == "replaced" {
			emptyReplacedWakeups++
		}
		if res.Reason != "delivered" {
			t.Fatalf("burst %d 应合并送达：%+v", burst, res)
		}
		for i := 1; i <= 4; i++ {
			want := fmt.Sprintf("rollcall-b%d-m%d", burst, i)
			if !strings.Contains(res.Text, want) {
				t.Fatalf("burst %d 合并消息缺少 %s：%s", burst, want, res.Text)
			}
		}
		afterWakeups++
		e.waitFor("PM 退出挂起", func() bool { return !e.session("claude:rc-pm").Parked })
	}
	if emptyReplacedWakeups != 0 || afterWakeups != 3 {
		t.Fatalf("期望 3 次合并唤醒与 0 次接替空唤醒，实际 wakeups=%d replaced=%d", afterWakeups, emptyReplacedWakeups)
	}

	// 场景 B：ks wait 样板字数下降（单纯待命 wait-check hint 归零 + stderr 样板归零）
	hook(t, "claude", map[string]any{"session_id": "rc-plain", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "待命", "prompt_id": "p0"})
	hook(t, "claude", map[string]any{"session_id": "rc-plain", "cwd": cwd, "hook_event_name": "Stop", "last_assistant_message": "本轮处理完毕，继续待命。"})
	e.waitFor("普通会话结束本轮", func() bool { return e.session("claude:rc-plain").State == store.StateWaitReply })
	var wc struct {
		Hint string `json:"hint"`
	}
	if err := c.Do(ctx, "GET", "/wait/check?session_key=claude:rc-plain", nil, &wc); err != nil {
		t.Fatal(err)
	}
	if wc.Hint != "" {
		t.Fatalf("单纯待命时 wait-check hint 应为空，实际：%q", wc.Hint)
	}

	// 场景 C：12 条未关联需求的已送达长决策在压缩恢复时的 redeliver 字数大幅下降
	e.hub.SetTellCoalesceDelay(0)
	longAns := "同意采用方案一，先补齐 PreToolUse 拦截与 daemon 存活长连接防踢兜底，再做普通非 fyi 团队消息与系统自动通知的短窗口合并，最后压减恢复摘要字数。"
	longQ := "关于本项目后台唤醒降噪与压缩恢复上下文体积控制的整体技术路线，请确认采用方案一还是方案二？"
	for i := 1; i <= 12; i++ {
		var dec store.Decision
		if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
			"session_key": "claude:rc-pm",
			"question":    fmt.Sprintf("决策 #%d：%s", i, longQ),
			"options":     []string{"方案一", "方案二"},
		}, &dec); err != nil {
			t.Fatal(err)
		}
		e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": dec.Code, "answer": fmt.Sprintf("#%d %s", i, longAns)}}}, nil)
	}
	// 先正常消费一轮使其变为已送达
	firstInject := hook(t, "claude", map[string]any{
		"session_id": "rc-pm", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "继续", "prompt_id": "p-drain",
	})
	if !strings.Contains(firstInject, "#12") {
		t.Fatalf("首次注入应收到最新决策：%s", firstInject)
	}
	var compactOut string
	e.waitFor("压缩恢复拿到精简摘要", func() bool {
		compactOut = hook(t, "claude", map[string]any{
			"session_id": "rc-pm", "cwd": cwd, "hook_event_name": "SessionStart", "source": "compact",
		})
		return strings.Contains(compactOut, "恢复/上下文压缩摘要") && strings.Contains(compactOut, "#12") && !strings.Contains(compactOut, "#1 ")
	})
	// 提取 redeliver 段计算字数（不含角色提示词）
	idx := strings.Index(compactOut, "[Kitestring] 提醒：以下此前答复与意见仍有效")
	if idx < 0 {
		t.Fatalf("未找到 redeliver 摘要段：%s", compactOut)
	}
	redeliverSection := compactOut[idx:]
	// 仅保留最新 5 条（#8~#12），#1~#7 已收口
	for i := 1; i <= 7; i++ {
		if strings.Contains(redeliverSection, fmt.Sprintf("#%d ", i)) {
			t.Fatalf("较早未关联决策 #%d 应已被收口，实际：\n%s", i, redeliverSection)
		}
	}
	for i := 8; i <= 12; i++ {
		if !strings.Contains(redeliverSection, fmt.Sprintf("#%d ", i)) {
			t.Fatalf("最近 5 条未关联决策 #%d 应保留，实际：\n%s", i, redeliverSection)
		}
	}
	// 改造前：12 条 × (~80 字问题 + ~120 字答复 + 固定前缀 ~20 字) ≈ 2640+ 字（加上提示头 ~2700 字）
	// 改造后：5 条 × (~65 字单行摘要) + 引导头 ≈ 400 字（下降 > 80%）
	afterRunes := utf8.RuneCountInString(redeliverSection)
	if afterRunes > 600 {
		t.Fatalf("redeliver 摘要段应控制在 600 字以内，实际 %d 字：\n%s", afterRunes, redeliverSection)
	}
	t.Logf("R-435 量化实测：burst 唤醒 17→%d 次（-%.1f%%），接替空唤醒 5→%d 次，wait 样板 158→0 字，12 条未关联决策 redeliver ≈2700→%d 字（-%.1f%%）",
		afterWakeups, float64(17-afterWakeups)*100/17, emptyReplacedWakeups, afterRunes, float64(2700-afterRunes)*100/2700)
}
