package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

func TestParseDirectWaitCommand(t *testing.T) {
	pos := []struct {
		cmd     string
		wantSes string
	}{
		{"ks wait", ""},
		{"ks wait --timeout 30m", ""},
		{"/Users/miose/.local/bin/ks wait --on review,blocked", ""},
		{"cd /tmp/proj && ks wait", ""},
		{"KS_HOME=/tmp/x ks wait --session claude:s1", "claude:s1"},
		{"env FOO=1 ks wait --session=agy:c1", "agy:c1"},
		{"nice -n 5 ks wait 2>&1", ""},
		{`cd "/tmp/my dir" && exec ks wait --timeout 480m`, ""},
	}
	for _, tc := range pos {
		gotSes, ok := parseDirectWaitCommand(tc.cmd)
		if !ok || gotSes != tc.wantSes {
			t.Errorf("parseDirectWaitCommand(%q) = (%q, %v), want (%q, true)", tc.cmd, gotSes, ok, tc.wantSes)
		}
	}

	neg := []string{
		"",
		"ks wait --help",
		"ks wait -h",
		`rg "ks wait" internal/`,
		`git commit -m "修复重复 ks wait 空唤醒"`,
		`ks req comment R-435 "拦截重复 ks wait"`,
		`ks req status R-1 review && ks wait`,
		`echo "ks wait" | cat`,
		`ks role pm`,
		`ks team tell "请挂 ks wait"`,
	}
	for _, cmd := range neg {
		if ses, ok := parseDirectWaitCommand(cmd); ok {
			t.Errorf("parseDirectWaitCommand(%q) should NOT match, got (%q, true)", cmd, ses)
		}
	}
}

func TestDuplicateWaitDoubleProtection(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)

	sid := "dup-pm"
	key := protocol.SessionKey(protocol.ToolClaude, sid)
	d.mu.Lock()
	d.roles = map[string]string{key: roles.PM}
	d.mu.Unlock()

	// 1. 启动第一条长连接 /wait
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	done1 := make(chan WaitResult, 1)
	go func() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil).WithContext(ctx1)
		d.handleWait(rec, req)
		var res WaitResult
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		done1 <- res
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		active := d.hasActiveWaitLocked(key)
		d.mu.Unlock()
		if active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.mu.Lock()
	if !d.hasActiveWaitLocked(key) {
		d.mu.Unlock()
		t.Fatal("第一条 /wait 未登记为活跃等待")
	}
	d.mu.Unlock()

	// 2. 第一层：PreToolUse hook 拦截同会话重复 ks wait（Claude & Agy），但放行非 wait 命令与指定其他会话
	postHook := func(req protocol.HookRequest) protocol.HookResponse {
		t.Helper()
		b, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		d.handleHook(rec, httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(b)))
		var resp protocol.HookResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp
	}
	resp := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PreToolUse",
		Payload: map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      sid,
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": "ks wait --timeout 55m"},
		},
	})
	if resp.Deny == "" {
		t.Fatalf("同会话已有活跃 ks wait 时，PreToolUse 应返回 Deny，得到：%+v", resp)
	}

	// 非 wait 命令（如 rg "ks wait"）不得误拦
	safeResp := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PreToolUse",
		Payload: map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      sid,
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `rg "ks wait" internal/`},
		},
	})
	if safeResp.Deny != "" {
		t.Fatalf("非 ks wait 命令不应被误拦：%q", safeResp.Deny)
	}

	// 显式指定其他会话的 ks wait 不得误拦
	otherResp := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PreToolUse",
		Payload: map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      sid,
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": "ks wait --session claude:other"},
		},
	})
	if otherResp.Deny != "" {
		t.Fatalf("指定其他会话的 ks wait 不应被拦截：%q", otherResp.Deny)
	}

	// 3. 第二层兜底：/wait/check?dedupe=1 直接返回 already_waiting，/wait 直接返回 already_waiting 且绝不踢掉旧等待
	chkRec := httptest.NewRecorder()
	d.handleWaitCheck(chkRec, httptest.NewRequest(http.MethodGet, "/wait/check?session_key="+key+"&dedupe=1", nil))
	var chk struct {
		AlreadyWaiting bool `json:"already_waiting"`
	}
	if err := json.Unmarshal(chkRec.Body.Bytes(), &chk); err != nil || !chk.AlreadyWaiting {
		t.Fatalf("/wait/check?dedupe=1 应返回 already_waiting=true，得到：%s", chkRec.Body.String())
	}

	dupRec := httptest.NewRecorder()
	d.handleWait(dupRec, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil))
	var dupRes WaitResult
	if err := json.Unmarshal(dupRec.Body.Bytes(), &dupRes); err != nil {
		t.Fatal(err)
	}
	if dupRes.Reason != "already_waiting" {
		t.Fatalf("第二条并发 /wait 应返回 already_waiting 沿用旧等待，得到：%+v", dupRes)
	}
	select {
	case unexpected := <-done1:
		t.Fatalf("旧等待不应被新调用踢掉，收到：%+v", unexpected)
	case <-time.After(60 * time.Millisecond):
	}

	// 4. 给旧等待下发一条真实决策：旧等待仍存活并正常收到 delivered
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{
			{ID: "d-live", Code: "D-9001", SessionKey: key, Kind: "decision", Question: "继续吗", Answer: "继续"},
		},
	})
	select {
	case res1 := <-done1:
		if res1.Reason != "delivered" || !strings.Contains(res1.Text, "D-9001") {
			t.Fatalf("旧等待应正常收到 D-9001：%+v", res1)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("旧等待未收到交付消息")
	}

	// 5. 旧连接已断（cancel）后，新 /wait 可以正常接替
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan WaitResult, 1)
	go func() {
		rec := httptest.NewRecorder()
		d.handleWait(rec, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil).WithContext(ctx2))
		var res WaitResult
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		done2 <- res
	}()
	time.Sleep(40 * time.Millisecond)
	cancel2()
	res2 := <-done2
	if res2.Reason != "canceled" {
		t.Fatalf("断线旧等待应以 canceled 退出，得到：%+v", res2)
	}

	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	done3 := make(chan WaitResult, 1)
	go func() {
		rec := httptest.NewRecorder()
		d.handleWait(rec, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil).WithContext(ctx3))
		var res WaitResult
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		done3 <- res
	}()
	time.Sleep(40 * time.Millisecond)
	d.mu.Lock()
	active3 := d.hasActiveWaitLocked(key)
	d.mu.Unlock()
	if !active3 {
		t.Fatal("旧连接已断后新 /wait 应成功接替并成为活跃等待")
	}
	cancel3()
	<-done3

	// 6. Antigravity PreToolUse 同样拦截 run_command 中的重复 ks wait
	agySID := "agy-dup-1"
	agyKey := protocol.SessionKey(protocol.ToolAgy, agySID)
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	doneA := make(chan WaitResult, 1)
	go func() {
		rec := httptest.NewRecorder()
		d.handleWait(rec, httptest.NewRequest(http.MethodGet, "/wait?session_key="+agyKey+"&timeout=5s", nil).WithContext(ctxA))
		var res WaitResult
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		doneA <- res
	}()
	time.Sleep(40 * time.Millisecond)
	agyResp := postHook(protocol.HookRequest{
		Tool: protocol.ToolAgy, Event: "PreToolUse",
		Payload: map[string]any{
			"hookEventName":  "PreToolUse",
			"conversationId": agySID,
			"toolCall": map[string]any{
				"id":   "tc-1",
				"name": "run_command",
				"args": map[string]any{"CommandLine": "ks wait"},
			},
		},
	})
	if agyResp.Deny == "" {
		t.Fatalf("Antigravity PreToolUse 重复 ks wait 应返回 Deny，得到：%+v", agyResp)
	}
	cancelA()
	<-doneA
}

func TestRedeliverSummaryCompact(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	defer d.q.close()
	key := protocol.SessionKey(protocol.ToolClaude, "compact-1")
	longAnswer := "批准方案一，先把 PreToolUse 拦截重复等待与 daemon 长连接防踢兜底一起上，再做非 fyi 分级合并，压缩恢复时仅保留短摘要并引导按需回查完整原文。"
	longAdvice := "主助理的验收建议（不是用户原话）：建议退回，理由：1）暗色模式下表格边框对比度偏低；2）移动端宽度 375px 下按钮换行后与状态徽章重叠；3）补充真实数据截图。"
	d.decisions = []protocol.Decision{
		{
			ID: "d1", Code: "D-5101", SessionKey: key, Kind: "decision", ReqCode: "R-435",
			Question: "唤醒降噪采用双保险还是仅 PreToolUse，且非 fyi 是否分级合并？",
			Answer:   longAnswer,
			Files:    []protocol.File{{ID: "f1", Name: "shot.png", Mime: "image/png"}},
			Delivered: true,
		},
		{
			ID: "d2", Code: "D-5102", SessionKey: key, Kind: "feedback", ReqCode: "R-435", ReqTitle: "唤醒降噪改造",
			Answer: "请按主助理建议修正样式与截断问题后再交验收，顺便核对一下移动端效果",
			Advice: longAdvice,
			Delivered: true,
		},
	}

	got := d.injection(protocol.Event{Tool: protocol.ToolClaude, SessionID: "compact-1", Name: "SessionStart", Source: "compact"})
	for _, want := range []string{"恢复/上下文压缩", "ks decision get", "req_get", "D-5101", "R-435", "D-5102"} {
		if !strings.Contains(got, want) {
			t.Fatalf("redeliver 摘要应包含 %q，实际：\n%s", want, got)
		}
	}
	if strings.Contains(got, "shot.png") || strings.Contains(got, "问题：") || strings.Contains(got, "用户答复：") {
		t.Fatalf("redeliver 摘要不应展开旧版多行问答与附件行：\n%s", got)
	}
	// 每条摘要行本身应紧凑（结论已截断在 40~60 字档）
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 3 {
		t.Fatalf("应为 1 行引导 + 2 行摘要，实际 %d 行：\n%s", len(lines), got)
	}
	if utf8.RuneCountInString(lines[1]) > 90 {
		t.Fatalf("决策摘要行过长（%d 字）：%s", utf8.RuneCountInString(lines[1]), lines[1])
	}
	if utf8.RuneCountInString(lines[2]) > 140 {
		t.Fatalf("退回摘要行过长（%d 字）：%s", utf8.RuneCountInString(lines[2]), lines[2])
	}
}

// R-488：会话挂着活跃后台 ks wait 时用户发话，UserPromptSubmit 注入提示告知不用再挂；
// 无活跃等待、等待结束后或子任务事件不加这句；重复调用 ks wait 仍被 PreToolUse 拦截兜底。
func TestUserPromptActiveWaitHintR488(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)

	sid := "r488-pm"
	key := protocol.SessionKey(protocol.ToolClaude, sid)
	d.mu.Lock()
	d.roles = map[string]string{key: roles.PM}
	d.mu.Unlock()

	postHook := func(req protocol.HookRequest) protocol.HookResponse {
		t.Helper()
		b, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		d.handleHook(rec, httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(b)))
		var resp protocol.HookResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp
	}

	// 1. 无活跃等待时：UserPromptSubmit 不应附带「ks wait 仍在后台运行」提示
	rNoWait := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "UserPromptSubmit",
		Payload: map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      sid,
			"prompt":          "当前状态怎样",
		},
	})
	if strings.Contains(rNoWait.Context, "ks wait 仍在后台运行") {
		t.Fatalf("无活跃等待时不应注入提示：%q", rNoWait.Context)
	}

	// 2. 启动活跃后台 ks wait
	ctxW, cancelW := context.WithCancel(context.Background())
	defer cancelW()
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil).WithContext(ctxW)
		d.handleWait(rec, req)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		active := d.hasActiveWaitLocked(key)
		d.mu.Unlock()
		if active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	d.mu.Lock()
	if !d.hasActiveWaitLocked(key) {
		d.mu.Unlock()
		t.Fatal("后台 /wait 未登记为活跃等待")
	}
	d.mu.Unlock()

	// 3. 有活跃等待时用户发话：UserPromptSubmit 应注入提示告知等待仍在运行、本轮不用再挂
	rWithWait := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "UserPromptSubmit",
		Payload: map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      sid,
			"prompt":          "顺便帮我看下日志",
		},
	})
	if !strings.Contains(rWithWait.Context, "ks wait 仍在后台运行") || !strings.Contains(rWithWait.Context, "本轮结束前不用再挂") {
		t.Fatalf("有活跃等待时 UserPromptSubmit 应注入等待仍在运行提示，实际：%q", rWithWait.Context)
	}

	// 4. 同会话已有活跃等待时若仍重复调用 ks wait，PreToolUse 拦截兜底保留
	rDup := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PreToolUse",
		Payload: map[string]any{
			"hook_event_name": "PreToolUse",
			"session_id":      sid,
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": "ks wait --timeout 55m"},
		},
	})
	if rDup.Deny != duplicateWaitDenyReason {
		t.Fatalf("重复调用 ks wait 仍应被 PreToolUse 拦截，得到：%+v", rDup)
	}

	// 5. 子任务事件不应收到该提示
	rSub := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "UserPromptSubmit",
		Payload: map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      sid,
			"agent_id":        "sub-1",
			"prompt":          "子任务提示",
		},
	})
	if strings.Contains(rSub.Context, "ks wait 仍在后台运行") {
		t.Fatalf("子任务不应收到主会话的后台等待提示：%q", rSub.Context)
	}

	// 6. 活跃等待结束后，用户再发话不再注入提示
	cancelW()
	select {
	case <-waitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后台 /wait 后未及时退出")
	}
	rAfterEnd := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "UserPromptSubmit",
		Payload: map[string]any{
			"hook_event_name": "UserPromptSubmit",
			"session_id":      sid,
			"prompt":          "等待结束后再问一句",
		},
	})
	if strings.Contains(rAfterEnd.Context, "ks wait 仍在后台运行") {
		t.Fatalf("等待结束后 UserPromptSubmit 不应再注入提示：%q", rAfterEnd.Context)
	}
}
