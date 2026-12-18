package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// TestHelperDaemonACP 是供 daemon 托管会话重启接回单测使用的模拟 agy acp 子进程。
func TestHelperDaemonACP(t *testing.T) {
	if os.Getenv("KS_TEST_DAEMON_ACP") != "1" {
		return
	}
	sid := os.Getenv("KS_TEST_DAEMON_ACP_SID")
	if sid == "" {
		sid = "conv-restart-1"
	}
	logFile := os.Getenv("KS_TEST_DAEMON_ACP_LOG")
	blockFirst := os.Getenv("KS_TEST_DAEMON_ACP_BLOCK") == "1"
	// supersede：同真实 agy（R-678 实测）——一轮进行中又来 session/prompt 时，前一个立即以 end_turn 返回，新的接着跑
	supersede := os.Getenv("KS_TEST_DAEMON_ACP_SUPERSEDE") == "1"
	var supMu sync.Mutex
	var supStop chan struct{}
	askEdit := os.Getenv("KS_TEST_DAEMON_ACP_ASK_EDIT") == "1"
	askAlways := os.Getenv("KS_TEST_DAEMON_ACP_ASK_ALWAYS") == "1"
	// askCmd：本轮先发一条 run_command 授权请求，命令行取这个值（R-709：只读会话放行 ks 命令）
	askCmd := os.Getenv("KS_TEST_DAEMON_ACP_ASK_CMD")
	// waitFile：本轮回复一段正文后，等这个文件出现才以 end_turn 返回（R-710：控制 prompt 返回时机）
	waitFile := os.Getenv("KS_TEST_DAEMON_ACP_WAIT_FILE")
	// exitOnPrompt：收到 prompt 后进程直接退出（R-710：进程退出走 SessionEnd，不补发 Stop）
	exitOnPrompt := os.Getenv("KS_TEST_DAEMON_ACP_EXIT_ON_PROMPT") == "1"
	// errOnPrompt：prompt 以 JSON-RPC 错误返回，进程仍在（R-710）
	errOnPrompt := os.Getenv("KS_TEST_DAEMON_ACP_ERR_ON_PROMPT") == "1"
	permOptions := []map[string]any{
		{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
		{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
	}
	if askAlways {
		permOptions = []map[string]any{
			{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			{"optionId": "allow-always", "name": "Always allow", "kind": "allow_always"},
			{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		}
	}

	appendLog := func(s string) {
		if logFile == "" {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(f, s)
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
	permReplyCh := make(chan string, 4)

	br := bufio.NewReaderSize(os.Stdin, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
			}
			if json.Unmarshal(line, &msg) == nil {
				if msg.Method == "" && len(msg.ID) > 0 {
					var r struct {
						Outcome struct {
							Outcome  string `json:"outcome"`
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					}
					_ = json.Unmarshal(msg.Result, &r)
					val := r.Outcome.Outcome + ":" + r.Outcome.OptionID
					appendLog("perm_reply=" + val)
					permReplyCh <- val
					continue
				}
				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result": map[string]any{
							"protocolVersion": 1,
							"agentCapabilities": map[string]any{
								"loadSession":         true,
								"sessionCapabilities": map[string]any{"resume": map[string]any{}},
							},
						},
					})
				case "session/new":
					appendLog("new:" + sid)
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": sid}})
				case "session/resume":
					appendLog("resume:" + sid)
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"sessionId": sid}})
				case "session/set_mode":
					var p struct {
						ModeID string `json:"modeId"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					appendLog("mode:" + p.ModeID)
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
					appendLog("prompt:" + strings.ReplaceAll(txt, "\n", " "))
					if exitOnPrompt {
						os.Exit(0)
					}
					go func(reqID json.RawMessage) {
						if errOnPrompt {
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "error": map[string]any{"code": -32603, "message": "model overloaded"}})
							return
						}
						if waitFile != "" {
							send(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
								"sessionId": sid,
								"update":    map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "本轮完成"}},
							}})
							for {
								if _, err := os.Stat(waitFile); err == nil {
									break
								}
								time.Sleep(20 * time.Millisecond)
							}
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							return
						}
						if askCmd != "" {
							send(map[string]any{
								"jsonrpc": "2.0",
								"id":      8,
								"method":  "session/request_permission",
								"params": map[string]any{
									"sessionId": sid,
									"toolCall": map[string]any{
										"toolCallId": "c-cmd",
										"name":       "run_command",
										"kind":       "execute",
										"args":       map[string]any{"CommandLine": askCmd, "Cwd": "/tmp", "BypassSandbox": true},
									},
									"options": permOptions,
								},
							})
							<-permReplyCh
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							return
						}
						if askEdit {
							send(map[string]any{
								"jsonrpc": "2.0",
								"id":      7,
								"method":  "session/request_permission",
								"params": map[string]any{
									"sessionId": sid,
									"toolCall": map[string]any{
										"toolCallId": "c-ro",
										"name":       "write_file",
										"kind":       "edit",
										"args":       map[string]any{"Path": "/tmp/hack.txt"},
									},
									"options": permOptions,
								},
							})
							<-permReplyCh
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							return
						}
						if supersede {
							stop := make(chan struct{})
							supMu.Lock()
							if supStop != nil {
								close(supStop)
							}
							supStop = stop
							supMu.Unlock()
							select {
							case <-stop:
								send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							case <-cancelCh:
								send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
							case <-time.After(15 * time.Second):
								send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							}
							return
						}
						if blockFirst {
							select {
							case <-cancelCh:
								send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
							case <-time.After(15 * time.Second):
								send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							}
							return
						}
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
					}(append(json.RawMessage(nil), msg.ID...))
				}
			}
		}
		if err != nil {
			break
		}
	}
	os.Exit(0)
}

func makeTestDaemon(t *testing.T, home string) *Daemon {
	t.Helper()
	t.Setenv("KITESTRING_HOME", home)
	d, err := New(Config{HubURL: "http://127.0.0.1:19999", Token: "kst_test"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	d.SetManagedShutdownGrace(80*time.Millisecond, 200*time.Millisecond)
	t.Cleanup(func() {
		d.shutdownManagedSessions()
		_ = d.Close()
	})
	return d
}

func testDaemonACPStarter(t *testing.T, extraEnv ...string) func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
	t.Helper()
	return func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		opts.CmdFactory = func(c context.Context, cwd string) (*exec.Cmd, error) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperDaemonACP$")
			cmd.Dir = cwd
			cmd.Env = append(os.Environ(), append([]string{"KS_TEST_DAEMON_ACP=1"}, extraEnv...)...)
			return cmd, nil
		}
		return relay.StartACP(ctx, opts)
	}
}

func TestManagedAgy_RestartRecovery_RunningTwiceAndParkedSilent(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	logRun := filepath.Join(ws, "run.log")
	logPark := filepath.Join(ws, "park.log")

	// === 启动 1：起一个正在干活（阻塞回合）的开发会话 + 一个已待命的会话 ===
	d1 := makeTestDaemon(t, home)
	d1.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		if opts.ResumeSessionID == "" && opts.Mode == "auto" {
			return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-working", "KS_TEST_DAEMON_ACP_BLOCK=1", "KS_TEST_DAEMON_ACP_LOG="+logRun)(ctx, opts)
		}
		return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-parked", "KS_TEST_DAEMON_ACP_LOG="+logPark)(ctx, opts)
	})

	resRun := d1.handleStartSession(protocol.StartSessionReq{
		ReqID: "r1", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "auto", Prompt: "build feature X",
	})
	if !resRun.OK || resRun.SessionKey != "agy:conv-working" {
		t.Fatalf("start working failed: %+v", resRun)
	}
	resPark := d1.handleStartSession(protocol.StartSessionReq{
		ReqID: "r2", Tool: protocol.ToolAgy, Role: "reviewer", Cwd: ws, Mode: "plan", ReadOnly: true, Prompt: "standby review",
	})
	if !resPark.OK || resPark.SessionKey != "agy:conv-parked" {
		t.Fatalf("start parked failed: %+v", resPark)
	}

	// 等 parked 会话的首轮结束，working 会话仍在跑
	time.Sleep(350 * time.Millisecond)
	d1.q.managedUpdateState("agy:conv-parked", "parked", true, true)

	// 优雅重启 #1
	d1.shutdownManagedSessions()
	_ = d1.q.close()

	// === 重启 #1 后新 daemon 启动 ===
	d2 := makeTestDaemon(t, home)
	d2.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		if opts.ResumeSessionID == "conv-working" {
			return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-working", "KS_TEST_DAEMON_ACP_BLOCK=1", "KS_TEST_DAEMON_ACP_LOG="+logRun)(ctx, opts)
		}
		return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-parked", "KS_TEST_DAEMON_ACP_LOG="+logPark)(ctx, opts)
	})
	d2.recoverManagedSessions(context.Background())
	time.Sleep(350 * time.Millisecond)

	// 验证重启 #1：
	// 1) working 会话被 resume + set_mode(auto) 并收到 RestartResumePrompt
	bRun, _ := os.ReadFile(logRun)
	if !strings.Contains(string(bRun), "resume:conv-working") || !strings.Contains(string(bRun), "prompt:"+RestartResumePrompt) {
		t.Fatalf("restart #1 working session should resume and get resume prompt, log:\n%s", string(bRun))
	}
	// 2) parked 会话被静默 resume + set_mode(plan)，没有收到新的 prompt
	bPark, _ := os.ReadFile(logPark)
	if !strings.Contains(string(bPark), "resume:conv-parked") || !strings.Contains(string(bPark), "mode:plan") {
		t.Fatalf("restart #1 parked session should silently resume in plan mode, log:\n%s", string(bPark))
	}
	if strings.Count(string(bPark), "prompt:") != 1 {
		t.Fatalf("parked session must NOT receive extra prompt on restart, log:\n%s", string(bPark))
	}

	// === 优雅重启 #2（验证连续第 2 次重启同样接回并提示继续） ===
	d2.shutdownManagedSessions()
	_ = d2.q.close()

	d3 := makeTestDaemon(t, home)
	d3.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		if opts.ResumeSessionID == "conv-working" {
			return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-working", "KS_TEST_DAEMON_ACP_LOG="+logRun)(ctx, opts)
		}
		return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-parked", "KS_TEST_DAEMON_ACP_LOG="+logPark)(ctx, opts)
	})
	d3.recoverManagedSessions(context.Background())
	time.Sleep(350 * time.Millisecond)
	defer func() {
		d3.shutdownManagedSessions()
		_ = d3.q.close()
	}()

	bRun2, _ := os.ReadFile(logRun)
	if got := strings.Count(string(bRun2), "prompt:"+RestartResumePrompt); got != 2 {
		t.Fatalf("expected 2 restart resume prompts across 2 restarts, got %d, log:\n%s", got, string(bRun2))
	}
	bPark2, _ := os.ReadFile(logPark)
	if got := strings.Count(string(bPark2), "resume:conv-parked"); got != 2 {
		t.Fatalf("expected 2 silent resumes for parked session, got %d, log:\n%s", got, string(bPark2))
	}
	if strings.Count(string(bPark2), "prompt:") != 1 {
		t.Fatalf("parked session must remain silent across 2 restarts, log:\n%s", string(bPark2))
	}
}

func TestManagedAgy_ReadOnlyAutoDeniesMutatingTool(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	logRO := filepath.Join(ws, "ro.log")

	d := makeTestDaemon(t, home)
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	innerRO := testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-ro", "KS_TEST_DAEMON_ACP_ASK_EDIT=1", "KS_TEST_DAEMON_ACP_ASK_ALWAYS=1", "KS_TEST_DAEMON_ACP_LOG="+logRO)
	var roMu sync.Mutex
	roSkip := true
	d.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		roMu.Lock()
		roSkip = opts.SkipPermissions
		roMu.Unlock()
		return innerRO(ctx, opts)
	})

	res := d.handleStartSession(protocol.StartSessionReq{
		ReqID: "ro1", Tool: protocol.ToolAgy, Role: "reviewer", Cwd: ws, Mode: "plan", ReadOnly: true, Prompt: "review code",
	})
	if !res.OK {
		t.Fatalf("start readonly failed: %+v", res)
	}
	time.Sleep(400 * time.Millisecond)

	raw, _ := os.ReadFile(logRO)
	if !strings.Contains(string(raw), "perm_reply=selected:deny") {
		t.Fatalf("readonly session must auto-deny mutating write_file, log:\n%s", string(raw))
	}
	d.mu.Lock()
	nPending := len(d.pendingPerms)
	d.mu.Unlock()
	if nPending != 0 {
		t.Fatalf("readonly auto-denied tool must not stay in pendingPerms, got %d", nPending)
	}
	roMu.Lock()
	defer roMu.Unlock()
	if roSkip {
		t.Fatal("readonly session must not start agy acp with SkipPermissions (R-652)")
	}
}

// R-652：开发等可写托管会话启动时带跳过确认参数；agy 仍发来的授权请求由 daemon 自动批准（优先 allow_always），不推授权卡。
func TestManagedAgy_DevAutoApprovesPermission(t *testing.T) {
	for _, tc := range []struct {
		name, env, want string
	}{
		{"prefers_allow_always", "KS_TEST_DAEMON_ACP_ASK_ALWAYS=1", "perm_reply=selected:allow-always"},
		{"falls_back_allow_once", "", "perm_reply=selected:allow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			ws := t.TempDir()
			logDev := filepath.Join(ws, "dev.log")

			d := makeTestDaemon(t, home)
			defer func() {
				d.shutdownManagedSessions()
				_ = d.q.close()
			}()
			env := []string{"KS_TEST_DAEMON_ACP_SID=conv-dev", "KS_TEST_DAEMON_ACP_ASK_EDIT=1", "KS_TEST_DAEMON_ACP_LOG=" + logDev}
			if tc.env != "" {
				env = append(env, tc.env)
			}
			inner := testDaemonACPStarter(t, env...)
			var mu sync.Mutex
			var gotSkip, called bool
			d.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
				mu.Lock()
				gotSkip, called = opts.SkipPermissions, true
				mu.Unlock()
				return inner(ctx, opts)
			})

			res := d.handleStartSession(protocol.StartSessionReq{
				ReqID: "dev1", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "auto", Prompt: "implement",
			})
			if !res.OK {
				t.Fatalf("start dev failed: %+v", res)
			}
			deadline := time.Now().Add(3 * time.Second)
			var raw []byte
			for time.Now().Before(deadline) {
				raw, _ = os.ReadFile(logDev)
				if strings.Contains(string(raw), "perm_reply=") {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			found := false
			for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if l == tc.want {
					found = true
				}
			}
			if !found {
				t.Fatalf("dev session must auto-approve with %q, log:\n%s", tc.want, string(raw))
			}
			mu.Lock()
			if !called || !gotSkip {
				mu.Unlock()
				t.Fatalf("dev session must start agy acp with SkipPermissions, called=%v skip=%v", called, gotSkip)
			}
			mu.Unlock()
			d.mu.Lock()
			nPending := len(d.pendingPerms)
			d.mu.Unlock()
			if nPending != 0 {
				t.Fatalf("dev auto-approved permission must not become a card (pendingPerms), got %d", nPending)
			}
		})
	}
}

func TestManagedCodex_RestartContinuesReadingOutput(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	codexLog := filepath.Join(ws, "codex-1.jsonl")
	if err := os.WriteFile(codexLog, []byte("{\"type\":\"thread.started\",\"thread_id\":\"th-99\"}\n{\"type\":\"item.started\",\"item\":{\"id\":\"cmd1\",\"type\":\"command_execution\",\"command\":\"go test ./...\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	alive := true
	var amu sync.Mutex
	isAlive := func(int, string) bool {
		amu.Lock()
		defer amu.Unlock()
		return alive
	}

	// Daemon 1 启动尾读并读完第一批，然后重启（不杀 Codex 进程）
	d1 := makeTestDaemon(t, home)
	d1.SetProcAliveCheck(isAlive)
	d1.registerCodexManaged(context.Background(), relay.StartSessionOut{
		Tool:           protocol.ToolCodex,
		ConversationID: "th-99",
		SessionKey:     "codex:th-99",
		LogPath:        codexLog,
		PID:            424242,
	}, protocol.StartSessionReq{Role: "dev", Cwd: ws}, ws, "")
	time.Sleep(200 * time.Millisecond)
	d1.shutdownManagedSessions()
	_ = d1.q.close()

	// 模拟重启间隙 Codex 进程继续输出并完成本轮
	f, err := os.OpenFile(codexLog, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{\"type\":\"item.completed\",\"item\":{\"id\":\"cmd1\",\"type\":\"command_execution\",\"command\":\"go test ./...\"}}\n{\"type\":\"item.completed\",\"item\":{\"id\":\"m1\",\"type\":\"agent_message\",\"text\":\"codex finished cleanly\"}}\n{\"type\":\"turn.completed\"}\n")
	_ = f.Close()
	amu.Lock()
	alive = false
	amu.Unlock()

	// Daemon 2 启动接回，从上次字节偏移续读剩余输出
	d2 := makeTestDaemon(t, home)
	d2.SetProcAliveCheck(isAlive)
	d2.recoverManagedSessions(context.Background())

	// 续读是异步的，Windows CI 上偶尔超过固定的 350ms；轮询到 Stop 出现或 5 秒超时
	var preCount, postCount, stopCount int
	var stopReply string
	for deadline := time.Now().Add(5 * time.Second); ; {
		evs, _, err := d2.q.pending(100)
		if err != nil {
			t.Fatal(err)
		}
		preCount, postCount, stopCount, stopReply = 0, 0, 0, ""
		for _, ev := range evs {
			if ev.SessionID != "th-99" {
				continue
			}
			switch ev.Name {
			case "PreToolUse":
				preCount++
			case "PostToolUse":
				postCount++
			case "Stop":
				stopCount++
				stopReply = ev.Reply
			}
		}
		if stopCount > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = d2.q.close()
	if preCount != 1 || postCount != 1 || stopCount != 1 || stopReply != "codex finished cleanly" {
		t.Fatalf("expected 1 PreToolUse, 1 PostToolUse, 1 Stop('codex finished cleanly'), got pre=%d post=%d stop=%d reply=%q", preCount, postCount, stopCount, stopReply)
	}
}

func TestCheckInstances_SkipsActiveManagedSession(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	d := makeTestDaemon(t, home)
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-alive"))

	res := d.handleStartSession(protocol.StartSessionReq{
		ReqID: "r-alive", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "auto", Prompt: "stay alive",
	})
	if !res.OK {
		t.Fatalf("start failed: %+v", res)
	}
	// 模拟 Hub 下发了重启前旧进程的过期 instance
	d.seedInstances([]protocol.SessionInstance{{Key: res.SessionKey, Instance: "999999@old-start"}})
	d.checkInstances(func(string) bool { return false })

	evs, _, err := d.q.pending(100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Name == "SessionEnd" && ev.Reason == "process_gone" {
			t.Fatalf("checkInstances must not emit SessionEnd for active managed session: %+v", ev)
		}
	}
}

func TestPickAutoAllowOption(t *testing.T) {
	opts := []protocol.PermOption{
		{OptionID: "a1", Kind: "allow_once"},
		{OptionID: "a2", Kind: "allow_always"},
		{OptionID: "r1", Kind: "reject_once"},
	}
	if got := pickAutoAllowOption(opts); got != "a2" {
		t.Fatalf("want allow_always a2, got %q", got)
	}
	if got := pickAutoAllowOption(opts[:1]); got != "a1" {
		t.Fatalf("want allow_once a1, got %q", got)
	}
	if got := pickAutoAllowOption(nil); got != "allow" {
		t.Fatalf("want fallback allow, got %q", got)
	}
}

// R-656：直接结束托管会话——待命的会话不再收到任何 prompt，运行中的立即中止；记为 ended，重启后不接回。
func TestManagedAgy_EndSessionNoNewTurn(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	logIdle := filepath.Join(ws, "idle.log")
	logBusy := filepath.Join(ws, "busy.log")
	d := makeTestDaemon(t, home)
	d.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		if opts.Mode == "auto" {
			return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-busy", "KS_TEST_DAEMON_ACP_BLOCK=1", "KS_TEST_DAEMON_ACP_LOG="+logBusy)(ctx, opts)
		}
		return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-idle", "KS_TEST_DAEMON_ACP_LOG="+logIdle)(ctx, opts)
	})
	if r := d.handleStartSession(protocol.StartSessionReq{ReqID: "r1", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "plan", Prompt: "done"}); !r.OK {
		t.Fatalf("start idle: %+v", r)
	}
	if r := d.handleStartSession(protocol.StartSessionReq{ReqID: "r2", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "auto", Prompt: "work"}); !r.OK {
		t.Fatalf("start busy: %+v", r)
	}
	time.Sleep(350 * time.Millisecond)
	// 待命：模拟挂着 ks wait
	d.mu.Lock()
	if d.waiting == nil {
		d.waiting = map[string]int64{}
	}
	d.waiting["agy:conv-idle"] = 99
	idle := d.managed["agy:conv-idle"]
	d.mu.Unlock()
	if res := d.endManagedSession("agy:conv-idle"); res.Result != protocol.StopExited {
		t.Fatalf("待命的托管会话应结束：%+v", res)
	}
	if idle.acp.Alive() || d.hasActiveManaged("agy:conv-idle") || d.isSessionParked("agy:conv-idle") {
		t.Fatal("结束后托管进程应已关闭、待命已放开")
	}
	if res := d.endManagedSession("agy:conv-busy"); res.Result != protocol.StopExited {
		t.Fatalf("运行中的托管会话应立即中止：%+v", res)
	}
	if res := d.endManagedSession("agy:conv-busy"); res.Result != protocol.StopGone {
		t.Fatalf("再结束一次应返回已不在：%+v", res)
	}
	time.Sleep(200 * time.Millisecond)
	for _, f := range []string{logIdle, logBusy} {
		b, _ := os.ReadFile(f)
		if n := strings.Count(string(b), "prompt:"); n != 1 {
			t.Fatalf("结束后不应再有新的一轮（%s）：\n%s", f, b)
		}
	}
	d.shutdownManagedSessions()
	_ = d.q.close()
	// 重启后不接回
	d2 := makeTestDaemon(t, home)
	d2.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		t.Errorf("已结束的托管会话不应被接回：%+v", opts.ResumeSessionID)
		return nil, context.Canceled
	})
	d2.recoverManagedSessions(context.Background())
	_ = d2.q.close()
}

// R-678：一轮进行中网页再发消息，agy 把它并进这一轮、先发的 prompt 随即返回；daemon 仍应记为在跑，
// 停止本轮后才记空闲。
func TestManagedAgy_MidTurnPromptKeepsRunning(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	logf := filepath.Join(ws, "acp.log")
	d := makeTestDaemon(t, home)
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-mid", "KS_TEST_DAEMON_ACP_SUPERSEDE=1", "KS_TEST_DAEMON_ACP_LOG="+logf))
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	res := d.handleStartSession(protocol.StartSessionReq{ReqID: "r1", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "auto", Prompt: "build feature X"})
	if !res.OK {
		t.Fatalf("start failed: %+v", res)
	}
	key := res.SessionKey
	state := func() string {
		r, _ := d.q.managedGet(key)
		return r.State
	}
	inTurn := func() bool {
		d.mu.Lock()
		mp := d.managed[key]
		d.mu.Unlock()
		mp.mu.Lock()
		defer mp.mu.Unlock()
		return mp.inTurn
	}
	waitUntil := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				b, _ := os.ReadFile(logf)
				t.Fatalf("等不到%s（state=%s inTurn=%v）log:\n%s", what, state(), inTurn(), b)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitUntil("首轮开始", func() bool { return state() == "running" && inTurn() })

	d.handlePromptSession(protocol.PromptSessionReq{SessionKey: key, DecisionID: "dec-mid", Text: "你还在工作吗"})
	waitUntil("插话送进 agy", func() bool {
		b, _ := os.ReadFile(logf)
		return strings.Contains(string(b), "prompt:你还在工作吗")
	})
	if !d.q.wasDelivered("dec-mid", key) {
		t.Fatal("插话发出后应记为已送达")
	}
	// 先发的 prompt 已返回，但会话还在跑
	time.Sleep(300 * time.Millisecond)
	if state() != "running" || !inTurn() {
		t.Fatalf("插话后会话仍在跑，不应记为空闲：state=%s inTurn=%v", state(), inTurn())
	}

	d.handleCancelTurn(protocol.CancelTurnReq{SessionKey: key})
	waitUntil("停止本轮后记为空闲", func() bool { return state() == "idle" && !inTurn() })
}
