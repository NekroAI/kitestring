package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// TestHelperDaemonCompactACP 是专为 R-904 daemon 受控压缩单测服务的轻量模拟 ACP 子进程。
func TestHelperDaemonCompactACP(t *testing.T) {
	if os.Getenv("KS_TEST_COMPACT_ACP") != "1" {
		return
	}
	sid := os.Getenv("KS_TEST_COMPACT_SID")
	if sid == "" {
		sid = "conv-compact-1"
	}
	ver := os.Getenv("KS_TEST_COMPACT_VER")
	if ver == "" {
		ver = "1.6.0"
	}
	tp := os.Getenv("KS_TEST_COMPACT_TP")
	logPath := os.Getenv("KS_TEST_COMPACT_LOG")
	// behavior: "done" (default) | "no_checkpoint" | "pending_only" | "block_cancel" | "delay_done"
	behavior := os.Getenv("KS_TEST_COMPACT_BEHAVIOR")
	if behavior == "" {
		behavior = "done"
	}
	delayMs := 0
	if behavior == "delay_done" {
		delayMs = 300
	}

	appendLog := func(s string) {
		if logPath == "" {
			return
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(f, s)
			_ = f.Close()
		}
	}
	var stepMu sync.Mutex
	stepCounter := 10
	appendStep := func(step map[string]any) {
		if tp == "" {
			return
		}
		_ = os.MkdirAll(filepath.Dir(tp), 0o755)
		b, _ := json.Marshal(step)
		f, err := os.OpenFile(tp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}

	var wmu sync.Mutex
	send := func(v any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		wmu.Unlock()
	}

	cancelCh := make(chan struct{}, 4)
	br := bufio.NewReaderSize(os.Stdin, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &msg) == nil {
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentInfo":       map[string]any{"name": "agy", "version": ver},
							"agentCapabilities": map[string]any{
								"loadSession":         true,
								"sessionCapabilities": map[string]any{"resume": map[string]any{}},
							},
						},
					})
				case "session/new":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"sessionId": sid},
					})
					send(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate":     "available_commands_update",
								"availableCommands": []map[string]any{{"name": "compact", "description": "Compact context"}},
							},
						},
					})
				case "session/resume", "session/load":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": sid}})
				case "session/set_mode", "session/set_model":
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				case "session/cancel":
					appendLog("cancel")
					select {
					case cancelCh <- struct{}{}:
					default:
					}
				case "session/prompt":
					var p struct {
						Prompt []struct {
							Type string `json:"type"`
							Text string `json:"text"`
						} `json:"prompt"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					txt := ""
					for _, b := range p.Prompt {
						if b.Type == "text" {
							txt += b.Text
						}
					}
					appendLog("prompt=" + strings.ReplaceAll(txt, "\n", "\\n"))
					go func(reqID json.RawMessage, promptText string) {
						if promptText == "/compact" {
							if behavior == "block_cancel" {
								select {
								case <-cancelCh:
									send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
								case <-time.After(10 * time.Second):
									send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
								}
								return
							}
							if delayMs > 0 {
								time.Sleep(time.Duration(delayMs) * time.Millisecond)
							}
							stepMu.Lock()
							stepCounter += 2
							st := stepCounter
							stepMu.Unlock()
							switch behavior {
							case "done", "delay_done":
								appendStep(map[string]any{
									"step_index": st,
									"source":     "SYSTEM",
									"type":       "CHECKPOINT",
									"status":     "DONE",
									"created_at": time.Now().UTC().Format(time.RFC3339Nano),
								})
							case "pending_only":
								appendStep(map[string]any{
									"step_index": st,
									"source":     "SYSTEM",
									"type":       "CHECKPOINT",
									"status":     "PENDING",
									"created_at": time.Now().UTC().Format(time.RFC3339Nano),
								})
							case "no_checkpoint":
							}
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							return
						}
						stepMu.Lock()
						stepCounter++
						uStep := stepCounter
						stepCounter++
						mStep := stepCounter
						stepMu.Unlock()
						appendStep(map[string]any{
							"step_index": uStep,
							"source":     "USER_EXPLICIT",
							"type":       "USER_INPUT",
							"content":    promptText,
							"created_at": time.Now().UTC().Format(time.RFC3339Nano),
						})
						appendStep(map[string]any{
							"step_index": mStep,
							"source":     "MODEL",
							"type":       "PLANNER_RESPONSE",
							"content":    "reply:" + promptText,
							"created_at": time.Now().UTC().Format(time.RFC3339Nano),
						})
						send(map[string]any{
							"jsonrpc": "2.0",
							"method":  "session/update",
							"params": map[string]any{
								"sessionId": sid,
								"update": map[string]any{
									"sessionUpdate": "agent_message_chunk",
									"content":       map[string]any{"type": "text", "text": "reply:" + promptText},
								},
							},
						})
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
					}(append(json.RawMessage(nil), msg.ID...), txt)
				}
			}
		}
		if err != nil {
			break
		}
	}
	os.Exit(0)
}

func compactACPStarter(t *testing.T, extraEnv ...string) func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
	t.Helper()
	return func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		opts.CmdFactory = func(c context.Context, cwd string) (*exec.Cmd, error) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperDaemonCompactACP$")
			cmd.Dir = cwd
			cmd.Env = append(os.Environ(), append([]string{"KS_TEST_COMPACT_ACP=1"}, extraEnv...)...)
			return cmd, nil
		}
		return relay.StartACP(ctx, opts)
	}
}

func newCompactTestDaemon(t *testing.T, sendSink func(protocol.Envelope)) *Daemon {
	t.Helper()
	d := makeTestDaemon(t, t.TempDir())
	d.mu.Lock()
	if d.roles == nil {
		d.roles = map[string]string{}
	}
	if d.sessions == nil {
		d.sessions = map[string]*sessionInfo{}
	}
	if d.parkedWait == nil {
		d.parkedWait = map[string]int64{}
	}
	d.mu.Unlock()
	d.SetCompactTimeouts(3*time.Second, 2*time.Second, 3*time.Second, 200*time.Millisecond)
	d.SetCompactStateNoteFetcher(func(ctx context.Context, key, source string) (string, error) {
		return "[Kitestring] 压缩后状态摘要：R-904 进行中", nil
	})
	stopDrain := make(chan struct{})
	t.Cleanup(func() { close(stopDrain) })
	go func() {
		for {
			select {
			case <-stopDrain:
				return
			case env := <-d.direct:
				if sendSink != nil {
					sendSink(env)
				}
			}
		}
	}()
	return d
}

func waitManagedBaselineReady(t *testing.T, d *Daemon, key string) (*managedProc, string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		mp := d.managed[key]
		d.mu.Unlock()
		if mp != nil {
			mp.mu.Lock()
			done := mp.prompts == 0 && !mp.inTurn && mp.completedReplies >= 1 && mp.acp != nil
			hasCmd := false
			seen := false
			if mp.acp != nil {
				hasCmd, seen, _ = mp.acp.HasCompactCommand()
			}
			inst := mp.instance
			mp.mu.Unlock()
			if done && seen && hasCmd {
				return mp, inst
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for managed baseline turn & commands for %s", key)
	return nil, ""
}

// 1. 观测修复回归：
// - PreInvocation 看到 /compact 前缀绝不触发 PreCompact；
// - agyReplyFromTail 遇到 CHECKPOINT 或 USER_INPUT 边界即停，裸 /compact 不抓上轮回复；
// - Stop 阶段立即确认新 SYSTEM/CHECKPOINT/DONE（消除滞后一轮），status != DONE 不认；
// - 下轮重投身份与状态摘要，且不重复发 PreCompact。
func TestAgyCompact_ObservationFixes(t *testing.T) {
	dir := t.TempDir()
	tp := filepath.Join(dir, "transcript.jsonl")
	writeLines := func(lines ...string) {
		if err := os.WriteFile(tp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now().UTC()
	writeLines(
		fmt.Sprintf(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"第一轮问题","created_at":%q}`, now.Add(-5*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","content":"第一轮详细回复内容","created_at":%q}`, now.Add(-4*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"/compact","created_at":%q}`, now.Add(-2*time.Second).Format(time.RFC3339Nano)),
	)

	// 1a. agyReplyFromTail 遇到 USER_INPUT 边界必须停下，不能抓到 step 1 的上轮回复
	if raw, _ := os.ReadFile(tp); agyReplyFromTail(raw) != "" {
		t.Fatalf("agyReplyFromTail must stop at USER_INPUT boundary, got %q", agyReplyFromTail(raw))
	}

	// 1b. PreInvocation 看到 /compact 前缀不得触发 PreCompact
	d := newCompactTestDaemon(t, nil)
	key := "agy:obs-1"
	d.mu.Lock()
	fold := d.foldAgyPreInvocationLocked(key, "100@1", map[string]any{
		"lastUserInput":  "/compact",
		"conversationId": "obs-1",
	}, tp)
	d.mu.Unlock()
	if fold.emitCompact {
		t.Fatal("PreInvocation seeing /compact prefix must NOT emit PreCompact")
	}

	// 1c. 非 DONE 检查点（PENDING）不能确认压缩
	writeLines(
		fmt.Sprintf(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"第一轮问题","created_at":%q}`, now.Add(-5*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","content":"第一轮详细回复内容","created_at":%q}`, now.Add(-4*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":2,"source":"SYSTEM","type":"CHECKPOINT","status":"PENDING","created_at":%q}`, now.Add(-1*time.Second).Format(time.RFC3339Nano)),
	)
	if _, _, ok := findConfirmedAgyCheckpoint(tp, -1, 1, now.Add(-2*time.Second)); ok {
		t.Fatal("PENDING checkpoint must NOT confirm compaction")
	}
	d.mu.Lock()
	_, pendingOK := d.checkAgyStopCheckpointLocked(key, "100@1", tp)
	d.mu.Unlock()
	if pendingOK {
		t.Fatal("Stop check must NOT confirm PENDING checkpoint")
	}

	// 1d. SYSTEM/CHECKPOINT/DONE 且 step_index 递增：agyReplyFromTail 返回空，Stop 阶段立即确认
	writeLines(
		fmt.Sprintf(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"第一轮问题","created_at":%q}`, now.Add(-5*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","content":"第一轮详细回复内容","created_at":%q}`, now.Add(-4*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":3,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":%q}`, now.Format(time.RFC3339Nano)),
	)
	if raw, _ := os.ReadFile(tp); agyReplyFromTail(raw) != "" {
		t.Fatalf("agyReplyFromTail must stop at SYSTEM/CHECKPOINT boundary, got %q", agyReplyFromTail(raw))
	}
	d.mu.Lock()
	cpStep, ok := d.checkAgyStopCheckpointLocked(key, "100@1", tp)
	d.mu.Unlock()
	if !ok || cpStep != 3 {
		t.Fatalf("expected Stop checkpoint confirmation at step 3, got step=%d ok=%v", cpStep, ok)
	}

	// 1e. 下一轮 PreInvocation 应设置 source=compact（触发重投身份与状态）但 emitCompact=false（不重复发 PreCompact）
	writeLines(
		fmt.Sprintf(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"第一轮问题","created_at":%q}`, now.Add(-5*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","content":"第一轮详细回复内容","created_at":%q}`, now.Add(-4*time.Second).Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":3,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":%q}`, now.Format(time.RFC3339Nano)),
		fmt.Sprintf(`{"step_index":4,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"压缩后的新消息","created_at":%q}`, now.Add(time.Second).Format(time.RFC3339Nano)),
	)
	d.mu.Lock()
	foldNext := d.foldAgyPreInvocationLocked(key, "100@1", map[string]any{
		"lastUserInput":  "压缩后的新消息",
		"conversationId": "obs-1",
	}, tp)
	d.mu.Unlock()
	if foldNext.emitCompact {
		t.Fatal("next turn after Stop-confirmed checkpoint must NOT emit duplicate PreCompact")
	}
	if foldNext.source != "compact" {
		t.Fatalf("next turn after Stop-confirmed checkpoint must carry source=compact, got %q", foldNext.source)
	}
}

// 2. 完整托管 agy ACP 受控压缩链路 + 多会话不互相阻塞：
// - 单轮待命豁免只消费一次；
// - 忙碌 / fullyIdle=false / 活跃 ks wait 均不插话；
// - 完全空闲后发送独立裸 /compact（绝不带 focus/keep_files/next_step）；
// - 压缩期间到达的多条网页消息落盘暂缓，恢复后按 FIFO 有序释放且 DecisionID 去重；
// - confirmed 与 recovered 分别上报；
// - 同机另一会话 B 在会话 A 压缩期间正常收发消息，不阻塞！
func TestAgyCompact_ManagedFlowIdleGatePauseFIFOAndIsolation(t *testing.T) {
	ws := t.TempDir()
	tpA := filepath.Join(ws, "transcript-a.jsonl")
	logA := filepath.Join(ws, "acp-a.log")
	sidA := "conv-flow-a"
	keyA := protocol.SessionKey(protocol.ToolAgy, sidA)

	tpB := filepath.Join(ws, "transcript-b.jsonl")
	logB := filepath.Join(ws, "acp-b.log")
	sidB := "conv-flow-b"
	keyB := protocol.SessionKey(protocol.ToolAgy, sidB)

	var mu sync.Mutex
	var results []protocol.CompactResult
	var acks []protocol.CompactSessionAck
	d := newCompactTestDaemon(t, func(env protocol.Envelope) {
		mu.Lock()
		defer mu.Unlock()
		switch env.Type {
		case protocol.MsgCompactAck:
			if env.CompactAck != nil {
				acks = append(acks, *env.CompactAck)
			}
		case protocol.MsgCompactResult:
			if env.CompactResult != nil {
				results = append(results, *env.CompactResult)
			}
		}
	})
	var startIdx atomic.Int32
	d.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		if startIdx.Add(1) == 1 {
			return compactACPStarter(t, "KS_TEST_COMPACT_SID="+sidA, "KS_TEST_COMPACT_TP="+tpA, "KS_TEST_COMPACT_LOG="+logA, "KS_TEST_COMPACT_BEHAVIOR=delay_done")(ctx, opts)
		}
		return compactACPStarter(t, "KS_TEST_COMPACT_SID="+sidB, "KS_TEST_COMPACT_TP="+tpB, "KS_TEST_COMPACT_LOG="+logB)(ctx, opts)
	})
	d.mu.Lock()
	d.roles[keyA] = "dev"
	d.sessions[keyA] = &sessionInfo{transcript: tpA}
	d.sessions[keyB] = &sessionInfo{transcript: tpB}
	d.mu.Unlock()

	wsB := t.TempDir()
	if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "st-a", Tool: protocol.ToolAgy, Cwd: ws, Role: "dev", Prompt: "首轮基线 A", Mode: protocol.SessionModeAuto}); !res.OK {
		t.Fatalf("start A failed: %+v", res)
	}
	if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "st-b", Tool: protocol.ToolAgy, Cwd: wsB, Role: "dev", Prompt: "首轮基线 B", Mode: protocol.SessionModeAuto}); !res.OK {
		t.Fatalf("start B failed: %+v", res)
	}

	mpA, instA := waitManagedBaselineReady(t, d, keyA)
	_, _ = waitManagedBaselineReady(t, d, keyB)

	// 模拟会话 A 仍在第 2 轮忙碌中
	mpA.mu.Lock()
	mpA.inTurn = true
	mpA.prompts = 1
	mpA.lastFullyIdle = nil
	mpA.mu.Unlock()

	d.handleCompactEligible(map[string]bool{keyA: true})
	reqID := "req-flow-a"
	d.handleCompactSession(protocol.CompactSessionReq{
		RequestID:  reqID,
		SessionKey: keyA,
		Instance:   instA,
		ApplyTurn:  2,
		Focus:      "阶段结论禁止拼入命令",
		KeepFiles:  []string{"internal/daemon/agy_compact.go"},
		NextStep:   "验证压后收信",
	})

	waitAck := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitAck) {
		mu.Lock()
		n := len(acks)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	if len(acks) != 1 || !acks[0].Accepted || acks[0].Status != protocol.CompactWaitingIdle {
		mu.Unlock()
		t.Fatalf("expected accepted waiting_idle ack, got %+v", acks)
	}
	mu.Unlock()

	// 忙碌状态绝不插话
	d.maybeScheduleCompact(keyA)
	if d.isCompactRunning(keyA) {
		t.Fatal("busy session must NOT start compaction")
	}

	// 单轮待命豁免校验
	if d.consumeCompactStopExemption(protocol.Event{Tool: protocol.ToolAgy, SessionID: sidA, Name: "Stop", Instance: instA}, true, false) {
		t.Fatal("fullyIdle=false must NOT consume compact stop exemption")
	}
	if !d.consumeCompactStopExemption(protocol.Event{Tool: protocol.ToolAgy, SessionID: sidA, Name: "Stop", Instance: instA}, true, true) {
		t.Fatal("expected single-turn compact stop exemption once")
	}
	if d.consumeCompactStopExemption(protocol.Event{Tool: protocol.ToolAgy, SessionID: sidA, Name: "Stop", Instance: instA}, true, true) {
		t.Fatal("compact stop exemption must NOT fire a second time")
	}

	// 活跃 ks wait 阻止启动压缩
	d.mu.Lock()
	d.parkedWait[keyA] = 1
	d.mu.Unlock()
	mpA.mu.Lock()
	mpA.inTurn = false
	mpA.prompts = 0
	mpA.mu.Unlock()
	d.noteAgyFullyIdle(keyA, instA, true)
	time.Sleep(40 * time.Millisecond)
	if d.isCompactRunning(keyA) {
		t.Fatal("active ks wait must block compaction")
	}

	// 释放 ks wait → 立即开始执行裸 /compact（耗时 300ms）
	d.mu.Lock()
	delete(d.parkedWait, keyA)
	d.mu.Unlock()
	d.maybeScheduleCompact(keyA)

	waitRun := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitRun) && !d.isCompactRunning(keyA) {
		time.Sleep(10 * time.Millisecond)
	}
	if !d.isCompactRunning(keyA) {
		t.Fatal("expected compaction to enter running once fully idle")
	}

	// 在 A 压缩执行期间：
	// 1. 会话 B 立刻正常处理新消息（不同会话不互相阻塞！）
	d.handlePromptSession(protocol.PromptSessionReq{ReqID: "pb-1", SessionKey: keyB, DecisionID: "dec-b1", Text: "会话B独立消息"})
	waitB := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitB) {
		rawB, _ := os.ReadFile(logB)
		if strings.Contains(string(rawB), "prompt=会话B独立消息") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if rawB, _ := os.ReadFile(logB); !strings.Contains(string(rawB), "prompt=会话B独立消息") {
		t.Fatalf("session B must NOT be blocked while session A is compacting; logB:\n%s", string(rawB))
	}

	// 2. 会话 A 收到 2 条并发普通消息 + 1 条重复 DecisionID → 落盘暂缓，恢复后 FIFO 且去重释放
	if !d.pausePromptIfCompacting(protocol.PromptSessionReq{ReqID: "p1", SessionKey: keyA, DecisionID: "dec-1", Text: "压中消息一"}) {
		t.Fatal("expected prompt 1 to be paused")
	}
	if !d.pausePromptIfCompacting(protocol.PromptSessionReq{ReqID: "p2", SessionKey: keyA, DecisionID: "dec-2", Text: "压中消息二"}) {
		t.Fatal("expected prompt 2 to be paused")
	}
	if !d.pausePromptIfCompacting(protocol.PromptSessionReq{ReqID: "p2-dup", SessionKey: keyA, DecisionID: "dec-2", Text: "压中消息二"}) {
		t.Fatal("expected duplicate prompt to be paused/deduped")
	}

	waitDone := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitDone) {
		mu.Lock()
		recovered := false
		for _, r := range results {
			if r.RequestID == reqID && r.Status == protocol.CompactRecovered {
				recovered = true
			}
		}
		mu.Unlock()
		if recovered {
			if rawA, _ := os.ReadFile(logA); strings.Contains(string(rawA), "prompt=压中消息二") {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}

	mu.Lock()
	var statuses []string
	for _, r := range results {
		if r.RequestID == reqID {
			statuses = append(statuses, r.Status)
		}
	}
	mu.Unlock()
	joined := strings.Join(statuses, "->")
	if !strings.Contains(joined, "running") || !strings.Contains(joined, "confirmed") || !strings.Contains(joined, "recovered") {
		t.Fatalf("expected running -> confirmed -> recovered, got %q", joined)
	}

	rawA, _ := os.ReadFile(logA)
	sLog := string(rawA)
	idxCompact := strings.Index(sLog, "prompt=/compact\n")
	idxM1 := strings.Index(sLog, "prompt=压中消息一\n")
	idxM2 := strings.Index(sLog, "prompt=压中消息二\n")
	if idxCompact < 0 || strings.Contains(sLog, "/compact ") {
		t.Fatalf("must send standalone bare /compact only, logA:\n%s", sLog)
	}
	if idxM1 < idxCompact || idxM2 < idxM1 {
		t.Fatalf("paused prompts must drain FIFO after /compact, logA:\n%s", sLog)
	}
	if strings.Count(sLog, "prompt=压中消息二") != 1 {
		t.Fatalf("duplicate DecisionID paused prompt must only be delivered once, logA:\n%s", sLog)
	}
}

// 3. 异常路径全覆盖：
// - HostAlreadyCompactedSkipsDuplicate: 宿主/手动已先行压缩 → 取消重复申请（source=host），不再发 /compact；
// - NoCheckpointMarksUnknownWithoutAutoRetry: /compact 返回但无新检查点 → 标 unknown，不计 PreCompact，不重发；
// - RecoveryRetriesOnlyStateNoteWithoutResendingCompact: 恢复阶段 stateNote 临时失败 → 保持 confirmed，仅重试恢复；
// - CancelDuringRunningNoDeadlock: 执行中收到 CompactCancel 控制操作 → 无死锁取消。
func TestAgyCompact_EdgeCasesAndFailures(t *testing.T) {
	t.Run("HostAlreadyCompactedSkipsDuplicate", func(t *testing.T) {
		ws := t.TempDir()
		tp := filepath.Join(ws, "transcript.jsonl")
		logPath := filepath.Join(ws, "acp.log")
		sid := "conv-host-cp"
		key := protocol.SessionKey(protocol.ToolAgy, sid)

		var mu sync.Mutex
		var lastRes protocol.CompactResult
		d := newCompactTestDaemon(t, func(env protocol.Envelope) {
			if env.Type == protocol.MsgCompactResult && env.CompactResult != nil {
				mu.Lock()
				lastRes = *env.CompactResult
				mu.Unlock()
			}
		})
		d.SetACPStarter(compactACPStarter(t, "KS_TEST_COMPACT_SID="+sid, "KS_TEST_COMPACT_TP="+tp, "KS_TEST_COMPACT_LOG="+logPath))
		d.mu.Lock()
		d.sessions[key] = &sessionInfo{transcript: tp}
		d.mu.Unlock()

		if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "s-host", Tool: protocol.ToolAgy, Cwd: ws, Prompt: "baseline", Mode: protocol.SessionModeAuto}); !res.OK {
			t.Fatalf("start failed: %+v", res)
		}
		mp, inst := waitManagedBaselineReady(t, d, key)
		mp.mu.Lock()
		mp.inTurn = true
		mp.prompts = 1
		mp.mu.Unlock()

		d.handleCompactEligible(map[string]bool{key: true})
		d.handleCompactSession(protocol.CompactSessionReq{RequestID: "req-host", SessionKey: key, Instance: inst, ApplyTurn: 1})

		// 等待空闲期间宿主/手动先行写入了新的 SYSTEM/CHECKPOINT/DONE
		f, _ := os.OpenFile(tp, os.O_WRONLY|os.O_APPEND, 0o600)
		_, _ = fmt.Fprintf(f, `{"step_index":99,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":%q}`+"\n", time.Now().UTC().Format(time.RFC3339Nano))
		_ = f.Close()

		mp.mu.Lock()
		mp.inTurn = false
		mp.prompts = 0
		mp.mu.Unlock()
		d.noteAgyFullyIdle(key, inst, true)

		wait := time.Now().Add(3 * time.Second)
		for time.Now().Before(wait) {
			mu.Lock()
			st := lastRes.Status
			mu.Unlock()
			if st != "" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		res := lastRes
		mu.Unlock()
		if res.Status != protocol.CompactCancelled || res.Source != protocol.CompactSourceHost || res.ConfirmedCheckpointStep != 99 {
			t.Fatalf("expected cancelled/host/step=99, got %+v", res)
		}
		rawLog, _ := os.ReadFile(logPath)
		if strings.Contains(string(rawLog), "prompt=/compact") {
			t.Fatalf("host already compacted must NOT send /compact again, log:\n%s", string(rawLog))
		}
	})

	t.Run("NoCheckpointMarksUnknownWithoutAutoRetry", func(t *testing.T) {
		ws := t.TempDir()
		tp := filepath.Join(ws, "transcript.jsonl")
		logPath := filepath.Join(ws, "acp.log")
		sid := "conv-unknown"
		key := protocol.SessionKey(protocol.ToolAgy, sid)

		var mu sync.Mutex
		var gotStatuses []string
		d := newCompactTestDaemon(t, func(env protocol.Envelope) {
			if env.Type == protocol.MsgCompactResult && env.CompactResult != nil {
				mu.Lock()
				gotStatuses = append(gotStatuses, env.CompactResult.Status)
				mu.Unlock()
			}
		})
		d.SetACPStarter(compactACPStarter(t, "KS_TEST_COMPACT_SID="+sid, "KS_TEST_COMPACT_TP="+tp, "KS_TEST_COMPACT_LOG="+logPath, "KS_TEST_COMPACT_BEHAVIOR=no_checkpoint"))
		d.mu.Lock()
		d.sessions[key] = &sessionInfo{transcript: tp}
		d.mu.Unlock()

		if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "s-unk", Tool: protocol.ToolAgy, Cwd: ws, Prompt: "baseline", Mode: protocol.SessionModeAuto}); !res.OK {
			t.Fatalf("start failed: %+v", res)
		}
		_, inst := waitManagedBaselineReady(t, d, key)

		d.handleCompactEligible(map[string]bool{key: true})
		d.noteAgyFullyIdle(key, inst, true)
		d.handleCompactSession(protocol.CompactSessionReq{RequestID: "req-unk", SessionKey: key, Instance: inst, ApplyTurn: 1})

		wait := time.Now().Add(3 * time.Second)
		for time.Now().Before(wait) {
			mu.Lock()
			done := len(gotStatuses) > 0 && gotStatuses[len(gotStatuses)-1] == protocol.CompactUnknown
			mu.Unlock()
			if done {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		mu.Lock()
		sts := append([]string(nil), gotStatuses...)
		mu.Unlock()
		if len(sts) == 0 || sts[len(sts)-1] != protocol.CompactUnknown {
			t.Fatalf("expected final status unknown, got %v", sts)
		}
		rawLog, _ := os.ReadFile(logPath)
		if strings.Count(string(rawLog), "prompt=/compact") != 1 {
			t.Fatalf("unknown must NOT auto-retry /compact, log:\n%s", string(rawLog))
		}
		evs, _, _ := d.q.pending(50)
		for _, ev := range evs {
			if ev.Name == "PreCompact" {
				t.Fatalf("unknown result must NOT emit PreCompact event: %+v", ev)
			}
		}
	})

	t.Run("RecoveryRetriesOnlyStateNoteWithoutResendingCompact", func(t *testing.T) {
		ws := t.TempDir()
		tp := filepath.Join(ws, "transcript.jsonl")
		logPath := filepath.Join(ws, "acp.log")
		sid := "conv-rec-retry"
		key := protocol.SessionKey(protocol.ToolAgy, sid)

		var mu sync.Mutex
		var gotStatuses []string
		d := newCompactTestDaemon(t, func(env protocol.Envelope) {
			if env.Type == protocol.MsgCompactResult && env.CompactResult != nil {
				mu.Lock()
				gotStatuses = append(gotStatuses, env.CompactResult.Status)
				mu.Unlock()
			}
		})
		var fetchAttempts atomic.Int32
		d.SetCompactStateNoteFetcher(func(ctx context.Context, k, src string) (string, error) {
			if fetchAttempts.Add(1) == 1 {
				return "", errors.New("hub temporary 503")
			}
			return "[Kitestring] 恢复状态摘要：已重连", nil
		})
		d.SetACPStarter(compactACPStarter(t, "KS_TEST_COMPACT_SID="+sid, "KS_TEST_COMPACT_TP="+tp, "KS_TEST_COMPACT_LOG="+logPath))
		d.mu.Lock()
		d.sessions[key] = &sessionInfo{transcript: tp}
		d.mu.Unlock()

		if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "s-rec", Tool: protocol.ToolAgy, Cwd: ws, Prompt: "baseline", Mode: protocol.SessionModeAuto}); !res.OK {
			t.Fatalf("start failed: %+v", res)
		}
		_, inst := waitManagedBaselineReady(t, d, key)

		d.handleCompactEligible(map[string]bool{key: true})
		d.noteAgyFullyIdle(key, inst, true)
		d.handleCompactSession(protocol.CompactSessionReq{RequestID: "req-rec", SessionKey: key, Instance: inst, ApplyTurn: 1})

		wait := time.Now().Add(6 * time.Second)
		for time.Now().Before(wait) {
			mu.Lock()
			done := len(gotStatuses) > 0 && gotStatuses[len(gotStatuses)-1] == protocol.CompactRecovered
			mu.Unlock()
			if done {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		if fetchAttempts.Load() < 2 {
			t.Fatalf("expected recovery stateNote retry >= 2, got %d", fetchAttempts.Load())
		}
		rawLog, _ := os.ReadFile(logPath)
		if strings.Count(string(rawLog), "prompt=/compact") != 1 {
			t.Fatalf("recovery retry must NEVER resend /compact, log:\n%s", string(rawLog))
		}
	})

	t.Run("CancelDuringRunningNoDeadlock", func(t *testing.T) {
		ws := t.TempDir()
		tp := filepath.Join(ws, "transcript.jsonl")
		logPath := filepath.Join(ws, "acp.log")
		sid := "conv-cancel"
		key := protocol.SessionKey(protocol.ToolAgy, sid)

		var mu sync.Mutex
		var finalStatus string
		d := newCompactTestDaemon(t, func(env protocol.Envelope) {
			if env.Type == protocol.MsgCompactResult && env.CompactResult != nil {
				mu.Lock()
				finalStatus = env.CompactResult.Status
				mu.Unlock()
			}
		})
		d.SetACPStarter(compactACPStarter(t, "KS_TEST_COMPACT_SID="+sid, "KS_TEST_COMPACT_TP="+tp, "KS_TEST_COMPACT_LOG="+logPath, "KS_TEST_COMPACT_BEHAVIOR=block_cancel"))
		d.mu.Lock()
		d.sessions[key] = &sessionInfo{transcript: tp}
		d.mu.Unlock()

		if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "s-can", Tool: protocol.ToolAgy, Cwd: ws, Prompt: "baseline", Mode: protocol.SessionModeAuto}); !res.OK {
			t.Fatalf("start failed: %+v", res)
		}
		_, inst := waitManagedBaselineReady(t, d, key)

		d.handleCompactEligible(map[string]bool{key: true})
		d.noteAgyFullyIdle(key, inst, true)
		d.handleCompactSession(protocol.CompactSessionReq{RequestID: "req-can", SessionKey: key, Instance: inst, ApplyTurn: 1})

		waitRun := time.Now().Add(2 * time.Second)
		for time.Now().Before(waitRun) && !d.isCompactRunning(key) {
			time.Sleep(15 * time.Millisecond)
		}
		if !d.isCompactRunning(key) {
			t.Fatal("expected running compact before cancel")
		}

		d.handleCompactCancel(protocol.CompactCancelReq{RequestID: "req-can", SessionKey: key, Reason: "用户取消"})

		waitEnd := time.Now().Add(3 * time.Second)
		for time.Now().Before(waitEnd) {
			mu.Lock()
			st := finalStatus
			mu.Unlock()
			if st == protocol.CompactCancelled {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		st := finalStatus
		mu.Unlock()
		if st != protocol.CompactCancelled {
			t.Fatalf("expected cancelled after CompactCancel, got %q", st)
		}
	})
}

// 4. 重启对账（reconcileCompactOnStartup）：
// - waiting_idle -> cancelled；
// - running 且无新检查点 -> unknown（不重发）；
// - running 且本地 transcript 已落盘新 SYSTEM/CHECKPOINT/DONE + 进程已接回 -> confirmed -> recovered（并释放暂缓消息）；
// - confirmed 且进程已接回 -> recovered；
// - confirmed 但进程不可达 -> failed（绝不误报 recovered）。
func TestAgyCompact_RestartReconciliation(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()

	tpNoCP := filepath.Join(dir, "nocp.jsonl")
	_ = os.WriteFile(tpNoCP, []byte(fmt.Sprintf(`{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","content":"hi","created_at":%q}`+"\n", now.Add(-10*time.Second).Format(time.RFC3339Nano))), 0o600)

	tpWithCP := filepath.Join(dir, "withcp.jsonl")
	_ = os.WriteFile(tpWithCP, []byte(
		fmt.Sprintf(`{"step_index":5,"source":"MODEL","type":"PLANNER_RESPONSE","content":"hi","created_at":%q}`+"\n", now.Add(-10*time.Second).Format(time.RFC3339Nano))+
			fmt.Sprintf(`{"step_index":8,"source":"SYSTEM","type":"CHECKPOINT","status":"DONE","created_at":%q}`+"\n", now.Add(-2*time.Second).Format(time.RFC3339Nano)),
	), 0o600)
	logWithCP := filepath.Join(dir, "withcp.log")

	d := newCompactTestDaemon(t, nil)
	var idx atomic.Int32
	d.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		if idx.Add(1) == 1 {
			return compactACPStarter(t, "KS_TEST_COMPACT_SID=rec-withcp", "KS_TEST_COMPACT_LOG="+logWithCP)(ctx, opts)
		}
		return compactACPStarter(t, "KS_TEST_COMPACT_SID=rec-conf")(ctx, opts)
	})
	// 模拟 daemon 启动时 recoverManagedSessions 已接回两个存活托管 ACP 会话
	if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "s-rc1", Tool: protocol.ToolAgy, Cwd: t.TempDir(), Prompt: "init1", Mode: protocol.SessionModeAuto}); !res.OK {
		t.Fatalf("start rec-withcp failed: %+v", res)
	}
	if res := d.handleStartSession(protocol.StartSessionReq{ReqID: "s-rc2", Tool: protocol.ToolAgy, Cwd: t.TempDir(), Prompt: "init2", Mode: protocol.SessionModeAuto}); !res.OK {
		t.Fatalf("start rec-conf failed: %+v", res)
	}
	_, instCP := waitManagedBaselineReady(t, d, "agy:rec-withcp")
	_, instConf := waitManagedBaselineReady(t, d, "agy:rec-conf")

	d.mu.Lock()
	d.sessions["agy:rec-nocp"] = &sessionInfo{transcript: tpNoCP}
	d.sessions["agy:rec-withcp"] = &sessionInfo{transcript: tpWithCP}
	d.mu.Unlock()

	// 为 agy:rec-withcp 写入一条重启前暂缓的网页消息，验证重启恢复后自动释放
	_ = d.q.compactPausedPush(protocol.PromptSessionReq{ReqID: "paused-after-restart", SessionKey: "agy:rec-withcp", DecisionID: "dec-rst-1", Text: "重启后待送消息"})

	_ = d.q.compactUpsert(compactReqRec{
		RequestID: "r-wait", SessionKey: "agy:rec-wait", Instance: "1@1", Status: protocol.CompactWaitingIdle,
		Source: protocol.CompactSourceAgent, BaseCheckpointStep: -1, BaseMaxStep: 5, CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
	})
	_ = d.q.compactUpsert(compactReqRec{
		RequestID: "r-run-nocp", SessionKey: "agy:rec-nocp", Instance: "2@2", Status: protocol.CompactRunning,
		Source: protocol.CompactSourceAgent, BaseCheckpointStep: -1, BaseMaxStep: 5, StartedAt: now.Add(-5 * time.Second), CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
	})
	_ = d.q.compactUpsert(compactReqRec{
		RequestID: "r-run-cp", SessionKey: "agy:rec-withcp", Instance: instCP, Status: protocol.CompactRunning,
		Source: protocol.CompactSourceAgent, BaseCheckpointStep: -1, BaseMaxStep: 5, StartedAt: now.Add(-5 * time.Second), CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
	})
	_ = d.q.compactUpsert(compactReqRec{
		RequestID: "r-conf", SessionKey: "agy:rec-conf", Instance: instConf, Status: protocol.CompactConfirmed,
		Source: protocol.CompactSourceAgent, BaseCheckpointStep: -1, BaseMaxStep: 5, ConfirmedCheckpointStep: 9, StartedAt: now.Add(-5 * time.Second), ConfirmedAt: now.Add(-2 * time.Second), CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
	})
	_ = d.q.compactUpsert(compactReqRec{
		RequestID: "r-conf-dead", SessionKey: "agy:rec-dead", Instance: "9@9", Status: protocol.CompactConfirmed,
		Source: protocol.CompactSourceAgent, BaseCheckpointStep: -1, BaseMaxStep: 5, ConfirmedCheckpointStep: 9, StartedAt: now.Add(-5 * time.Second), ConfirmedAt: now.Add(-2 * time.Second), CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
	})

	d.reconcileCompactOnStartup()

	wait := time.Now().Add(4 * time.Second)
	for time.Now().Before(wait) {
		r1, _ := d.q.compactGet("r-wait")
		r2, _ := d.q.compactGet("r-run-nocp")
		r3, _ := d.q.compactGet("r-run-cp")
		r4, _ := d.q.compactGet("r-conf")
		r5, _ := d.q.compactGet("r-conf-dead")
		rawCP, _ := os.ReadFile(logWithCP)
		if r1.Status == protocol.CompactCancelled &&
			r2.Status == protocol.CompactUnknown &&
			r3.Status == protocol.CompactRecovered &&
			r4.Status == protocol.CompactRecovered &&
			r5.Status == protocol.CompactFailed &&
			strings.Contains(string(rawCP), "prompt=重启后待送消息") {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	r1, _ := d.q.compactGet("r-wait")
	r2, _ := d.q.compactGet("r-run-nocp")
	r3, _ := d.q.compactGet("r-run-cp")
	r4, _ := d.q.compactGet("r-conf")
	r5, _ := d.q.compactGet("r-conf-dead")
	rawCP, _ := os.ReadFile(logWithCP)
	t.Fatalf("unexpected reconciled statuses: wait=%s run_nocp=%s run_cp=%s conf=%s dead=%s logCP=%q", r1.Status, r2.Status, r3.Status, r4.Status, r5.Status, string(rawCP))
}
