package daemon

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

func TestFastExitWaitInlinesDeliveryOnStop(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)

	sid := "pm-fast"
	key := protocol.SessionKey(protocol.ToolClaude, sid)
	d.mu.Lock()
	d.roles = map[string]string{key: roles.PM}
	d.decisions = []protocol.Decision{
		{
			ID:         "dec-5256",
			Code:       "D-5256",
			SessionKey: key,
			Kind:       "decision",
			Question:   "导出采用同步还是异步任务？",
			Answer:     "选异步任务，完成后发团队消息并保留导出记录 7 天。",
		},
	}
	d.mu.Unlock()

	// 情形一：启动 ks wait 前决策已答复，ks wait 秒退拿走内容
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil)
	d.handleWait(rec, req)
	var wr WaitResult
	if err := json.Unmarshal(rec.Body.Bytes(), &wr); err != nil {
		t.Fatal(err)
	}
	if wr.Reason != "delivered" || !strings.Contains(wr.Text, "D-5256") {
		t.Fatalf("ks wait 应秒退并带出 D-5256：%+v", wr)
	}

	// 紧接着本轮触发 Stop hook：直接内联 D-5256 与完整答复正文
	stopEv := protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: sid}
	block1 := d.stopGuard(stopEv)
	if !strings.Contains(block1, "D-5256") || !strings.Contains(block1, "选异步任务，完成后发团队消息并保留导出记录 7 天。") {
		t.Fatalf("Stop hook 应直接内联刚送达的决策编号与完整答复：%q", block1)
	}
	if !strings.Contains(block1, "提前退出") {
		t.Fatalf("Stop hook 应明确说明后台 ks wait 已提前退出并提示先处理：%q", block1)
	}

	// 防死循环：同一批内容已带出过，再次 Stop 不得重复带出 D-5256
	block2 := d.stopGuard(stopEv)
	if strings.Contains(block2, "D-5256") {
		t.Fatalf("同一批内容不应在第二次 Stop 重复内联：%q", block2)
	}
	if !strings.Contains(block2, "需要常驻在线") {
		t.Fatalf("未挂新 ks wait 时第二次 Stop 应回退到正常常驻提示：%q", block2)
	}

	// 情形二：本轮内再次挂后台 ks wait，连上后 120ms 才收到新决策 D-5280 并秒退
	waitDone := make(chan WaitResult, 1)
	go func() {
		r2 := httptest.NewRecorder()
		d.handleWait(r2, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil))
		var out WaitResult
		_ = json.Unmarshal(r2.Body.Bytes(), &out)
		waitDone <- out
	}()
	// 等 ks wait 挂上
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		_, waiting := d.waiting[key]
		d.mu.Unlock()
		if waiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond)
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{
			{
				ID:         "dec-5280",
				Code:       "D-5280",
				SessionKey: key,
				Kind:       "decision",
				Question:   "灰度先开 10% 还是 20%？",
				Answer:     "先开 10% 观察两小时无报错再扩到 50%。",
			},
		},
	})
	wr2 := <-waitDone
	if wr2.Reason != "delivered" || !strings.Contains(wr2.Text, "D-5280") {
		t.Fatalf("第二次 ks wait 应收到 D-5280 并退出：%+v", wr2)
	}

	block3 := d.stopGuard(stopEv)
	if !strings.Contains(block3, "D-5280") || !strings.Contains(block3, "先开 10% 观察两小时无报错再扩到 50%。") {
		t.Fatalf("新秒退送达的 D-5280 应被 Stop hook 内联带出：%q", block3)
	}
	if strings.Contains(block3, "D-5256") {
		t.Fatalf("不应再次混入已消费的 D-5256：%q", block3)
	}

	// 处理完后正常挂起一个新的空闲 ks wait，再 Stop 应直接放行
	idleDone := make(chan WaitResult, 1)
	go func() {
		r3 := httptest.NewRecorder()
		d.handleWait(r3, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=500ms", nil))
		var out WaitResult
		_ = json.Unmarshal(r3.Body.Bytes(), &out)
		idleDone <- out
	}()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		_, waiting := d.waiting[key]
		d.mu.Unlock()
		if waiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := d.stopGuard(stopEv); got != "" {
		t.Fatalf("正常挂起空闲 ks wait 后 Stop 应放行，得到：%q", got)
	}
	// 待命期间送达的新决策 D-5299 属于正常唤醒下一轮，不应再在后续 Stop 重复内联
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{
			{
				ID:         "dec-5299",
				Code:       "D-5299",
				SessionKey: key,
				Kind:       "decision",
				Question:   "待命期间的问题",
				Answer:     "待命期间的答复正文",
			},
		},
	})
	wr3 := <-idleDone
	if wr3.Reason != "delivered" || !strings.Contains(wr3.Text, "D-5299") {
		t.Fatalf("待命期间应正常送达 D-5299：%+v", wr3)
	}
	// 即使还没收到 UserPromptSubmit，也因为该次等待已被 Stop 放行进入待命，不会误记入 pendingWaitDelivery
	d.mu.Lock()
	leftover := d.pendingWaitDelivery[key]
	d.mu.Unlock()
	if leftover != "" {
		t.Fatalf("已进入待命的 ks wait 唤醒不应记入 pendingWaitDelivery：%q", leftover)
	}
}

func TestFastExitWaitToolAndRoleMatrix(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)

	// 1. Codex 前台运行 ks wait：工具返回已直接看到正文，Stop 不应重复内联
	codexKey := protocol.SessionKey(protocol.ToolCodex, "cx-fast")
	d.mu.Lock()
	d.decisions = []protocol.Decision{
		{ID: "dec-cx", Code: "D-6001", SessionKey: codexKey, Kind: "decision", Question: "Codex 问题", Answer: "Codex 答复"},
	}
	d.mu.Unlock()
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+codexKey+"&timeout=1s", nil))
	if got := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolCodex, SessionID: "cx-fast"}); got != "" {
		t.Fatalf("Codex 前台 ks wait 不应被 Stop 重复内联：%q", got)
	}

	// 2. 无身份 Claude 会话后台 ks wait 秒退：第一次 Stop 内联正文，第二次 Stop 直接放行
	plainKey := protocol.SessionKey(protocol.ToolClaude, "plain-fast")
	d.mu.Lock()
	d.decisions = append(d.decisions, protocol.Decision{
		ID: "dec-plain", Code: "D-6002", SessionKey: plainKey, Kind: "decision", Question: "普通会话问题", Answer: "普通会话完整答复",
	})
	d.mu.Unlock()
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+plainKey+"&timeout=1s", nil))
	plainStop := protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: "plain-fast"}
	if got := d.stopGuard(plainStop); !strings.Contains(got, "D-6002") || !strings.Contains(got, "普通会话完整答复") {
		t.Fatalf("无身份会话秒退时第一次 Stop 应内联正文：%q", got)
	}
	if got := d.stopGuard(plainStop); got != "" {
		t.Fatalf("无身份会话消费后第二次 Stop 应直接放行：%q", got)
	}

	// 3. Antigravity 常驻会话后台 ks wait 秒退：Stop 内联正文并附 agy 参数指引
	agyKey := protocol.SessionKey(protocol.ToolAgy, "agy-fast")
	d.mu.Lock()
	d.roles = map[string]string{agyKey: roles.Dev}
	d.decisions = append(d.decisions, protocol.Decision{
		ID: "dec-agy", Code: "D-6003", SessionKey: agyKey, Kind: "decision", Question: "Agy 问题", Answer: "Agy 完整答复",
	})
	d.mu.Unlock()
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+agyKey+"&timeout=1s", nil))
	agyStop := protocol.Event{Name: "Stop", Tool: protocol.ToolAgy, SessionID: "agy-fast"}
	got := d.stopGuard(agyStop)
	if !strings.Contains(got, "D-6003") || !strings.Contains(got, "Agy 完整答复") || !strings.Contains(got, "WaitMsBeforeAsync=500") {
		t.Fatalf("Agy 秒退时 Stop 应内联正文并给 agy 后台指引：%q", got)
	}

	// 4. 新一轮 UserPromptSubmit 到来会清空未消费的 pendingWaitDelivery，不跨轮误报
	d.mu.Lock()
	d.pendingWaitDelivery[plainKey] = "旧轮次残留"
	d.mu.Unlock()
	d.stopGuard(protocol.Event{Name: "UserPromptSubmit", Tool: protocol.ToolClaude, SessionID: "plain-fast"})
	if got := d.stopGuard(plainStop); got != "" {
		t.Fatalf("新轮次开始后不应再带出旧轮次残留：%q", got)
	}
}

func TestStopWaitGraceCatchesConcurrentFastExit(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)

	sid := "pm-race"
	key := protocol.SessionKey(protocol.ToolClaude, sid)
	d.mu.Lock()
	d.roles = map[string]string{key: roles.PM}
	d.decisions = []protocol.Decision{
		{ID: "dec-race", Code: "D-6010", SessionKey: key, Kind: "decision", Question: "并发竞态问题", Answer: "并发竞态完整答复"},
	}
	d.mu.Unlock()

	// Stop 先进入 waitGrace，100ms 后后台 ks wait 才连上并秒退
	stopOut := make(chan string, 1)
	go func() {
		stopOut <- d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: sid})
	}()
	time.Sleep(100 * time.Millisecond)
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil))

	got := <-stopOut
	if !strings.Contains(got, "D-6010") || !strings.Contains(got, "并发竞态完整答复") {
		t.Fatalf("waitGrace 期间发生的 ks wait 秒退应被 Stop 捕获并内联正文：%q", got)
	}
}

func TestHomeEnvIsolation(t *testing.T) {
	t.Setenv("KS_HOME", "")
	t.Setenv("KITESTRING_HOME", "/tmp/ks-alias-home")
	if got := Home(); got != "/tmp/ks-alias-home" {
		t.Fatalf("Home() 应兼容 KITESTRING_HOME，得到 %q", got)
	}
	t.Setenv("KS_HOME", "/tmp/ks-primary-home")
	if got := Home(); got != "/tmp/ks-primary-home" {
		t.Fatalf("KS_HOME 应优先于 KITESTRING_HOME，得到 %q", got)
	}
	d := newKeepOnlineTestDaemon(t)
	if strings.HasSuffix(Home(), "/.kitestring") || strings.HasSuffix(Home(), `\.kitestring`) {
		t.Fatalf("newKeepOnlineTestDaemon 不得指向真实 ~/.kitestring：%q", Home())
	}
	_ = d
}

// R-474：验证两类场景：
//  1. 会话正常读到 ks wait 输出（此后主线程有业务工具调用或发起了新的 ks wait）时，Stop hook 不再原文重发同一段消息；
//  2. ks wait 秒退、输出被吞（仅伴随本次 ks wait 自身的 PostToolUse，或并行子代理工具调用）时，Stop hook 仍能补送（R-431）。
func TestR474WaitDeliveryClearedAfterReadAndKeptOnFastExit(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)

	postHook := func(req protocol.HookRequest) protocol.HookResponse {
		t.Helper()
		raw, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		d.handleHook(rec, httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(raw)))
		var resp protocol.HookResponse
		if rec.Body.Len() > 0 {
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		}
		return resp
	}

	// --- 场景 1a：常驻会话（Claude Code）读到 ks wait 输出后继续调用业务工具，Stop hook 不再重发原文 ---
	sid1 := "pm-read-tool"
	key1 := protocol.SessionKey(protocol.ToolClaude, sid1)
	d.mu.Lock()
	d.roles = map[string]string{key1: roles.PM}
	d.decisions = []protocol.Decision{
		{ID: "dec-7001", Code: "D-7001", SessionKey: key1, Kind: "decision", Question: "发布方式？", Answer: "直接走灰度发布。"},
	}
	d.mu.Unlock()

	rec1 := httptest.NewRecorder()
	d.handleWait(rec1, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key1+"&timeout=2s", nil))
	var wr1 WaitResult
	_ = json.Unmarshal(rec1.Body.Bytes(), &wr1)
	if wr1.Reason != "delivered" || !strings.Contains(wr1.Text, "D-7001") {
		t.Fatalf("ks wait 应输出 D-7001：%+v", wr1)
	}
	// 会话读到输出后调用业务工具（经真实 /hook HTTP 链路触发 PreToolUse & PostToolUse）
	postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PreToolUse",
		Payload: map[string]any{"session_id": sid1, "hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": "/tmp/a.go"}},
	})
	postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PostToolUse",
		Payload: map[string]any{"session_id": sid1, "hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": "/tmp/a.go"}},
	})
	stop1 := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "Stop",
		Payload: map[string]any{"session_id": sid1, "hook_event_name": "Stop"},
	})
	if strings.Contains(stop1.Block, "D-7001") || strings.Contains(stop1.Block, "直接走灰度发布") {
		t.Fatalf("已读到输出并调用后续工具后，Stop hook 不应再重发 D-7001：%q", stop1.Block)
	}
	if !strings.Contains(stop1.Block, "需要常驻在线") {
		t.Fatalf("常驻会话未挂新 ks wait 时应按常规提示挂待命：%q", stop1.Block)
	}

	// --- 场景 1b：无身份 agy 会话读到 ks wait 输出后仅触发非 ks wait 的 PostToolUse，Stop hook 应直接放行 ---
	sid1b := "agy-read-post"
	key1b := protocol.SessionKey(protocol.ToolAgy, sid1b)
	d.mu.Lock()
	d.decisions = append(d.decisions, protocol.Decision{
		ID: "dec-7001b", Code: "D-7001B", SessionKey: key1b, Kind: "decision", Question: "开关默认？", Answer: "默认关闭。",
	})
	d.mu.Unlock()
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+key1b+"&timeout=2s", nil))
	d.stopGuard(protocol.Event{Name: "PostToolUse", Tool: protocol.ToolAgy, SessionID: sid1b, ToolName: "run_command", ToolBrief: "go test ./..."})
	if got := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolAgy, SessionID: sid1b}); got != "" {
		t.Fatalf("后续业务工具执行完毕后，无身份会话 Stop 应直接放行不重发：%q", got)
	}

	// --- 场景 1c：读到输出后发起新的 ks wait（即使新 ks wait 超时或再次秒退，也不再重发旧消息） ---
	sid2 := "plain-new-wait"
	key2 := protocol.SessionKey(protocol.ToolClaude, sid2)
	d.mu.Lock()
	d.decisions = append(d.decisions, protocol.Decision{
		ID: "dec-7002", Code: "D-7002", SessionKey: key2, Kind: "decision", Question: "旧问题？", Answer: "旧答复正文。",
	})
	d.mu.Unlock()
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+key2+"&timeout=2s", nil))
	// 发起新的 ks wait（50ms 超时退出）
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+key2+"&timeout=50ms", nil))
	if got := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: sid2}); got != "" {
		t.Fatalf("发起新 ks wait 并超时后，Stop 不应重发旧的 D-7002：%q", got)
	}
	// 再测连续两次秒退：第一次输出 D-7002b，随后会话直接发起新 ks wait 且恰逢 D-7003 到达 -> Stop 只补送 D-7003，不拼入旧 D-7002b
	d.mu.Lock()
	d.decisions = append(d.decisions, protocol.Decision{
		ID: "dec-7002b", Code: "D-7002B", SessionKey: key2, Kind: "decision", Question: "前一条？", Answer: "前一条答复。",
	})
	d.mu.Unlock()
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+key2+"&timeout=2s", nil))
	d.mu.Lock()
	d.decisions = append(d.decisions, protocol.Decision{
		ID: "dec-7003", Code: "D-7003", SessionKey: key2, Kind: "decision", Question: "新一条？", Answer: "新一条答复。",
	})
	d.mu.Unlock()
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+key2+"&timeout=2s", nil))
	got3 := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: sid2})
	if !strings.Contains(got3, "D-7003") || strings.Contains(got3, "D-7002B") {
		t.Fatalf("新 ks wait 秒退时 Stop 应只补送新消息 D-7003、不重发旧 D-7002B：%q", got3)
	}

	// --- 场景 2：ks wait 秒退、输出被吞（伴随本次 ks wait 自身的 PostToolUse 及并发子代理工具调用）仍能补送（R-431） ---
	sid3 := "pm-swallowed"
	key3 := protocol.SessionKey(protocol.ToolClaude, sid3)
	d.mu.Lock()
	d.roles[key3] = roles.PM
	d.decisions = append(d.decisions, protocol.Decision{
		ID: "dec-7004", Code: "D-7004", SessionKey: key3, Kind: "decision", Question: "秒退问题？", Answer: "秒退必须补送的正文。",
	})
	d.mu.Unlock()

	// 启动 ks wait 的 PreToolUse 在 /wait 之前发生
	postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PreToolUse",
		Payload: map[string]any{"session_id": sid3, "hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "ks wait"}},
	})
	// ks wait 秒退拿走 D-7004
	d.handleWait(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/wait?session_key="+key3+"&timeout=2s", nil))
	// 本次 ks wait 自身的 PostToolUse 晚于 finishWaitDelivery 到达，且期间并发子代理也调用了工具
	postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PostToolUse",
		Payload: map[string]any{"session_id": sid3, "hook_event_name": "PostToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": "ks wait"}},
	})
	postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PreToolUse",
		Payload: map[string]any{"session_id": sid3, "agent_id": "sub-1", "hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": "/tmp/sub.go"}},
	})
	postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "PostToolUse",
		Payload: map[string]any{"session_id": sid3, "agent_id": "sub-1", "hook_event_name": "PostToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": "/tmp/sub.go"}},
	})
	// 紧接着本轮触发 Stop hook：必须完整补送 D-7004
	stop3 := postHook(protocol.HookRequest{
		Tool: protocol.ToolClaude, Event: "Stop",
		Payload: map[string]any{"session_id": sid3, "hook_event_name": "Stop"},
	})
	if !strings.Contains(stop3.Block, "D-7004") || !strings.Contains(stop3.Block, "秒退必须补送的正文") {
		t.Fatalf("ks wait 秒退被吞场景（含自身 PostToolUse 与子代理调用）Stop hook 仍必须补送 D-7004：%q", stop3.Block)
	}
}
