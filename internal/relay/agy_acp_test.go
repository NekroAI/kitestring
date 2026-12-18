package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// TestHelperACPServer 是由测试子进程执行的轻量 JSON-RPC 2.0 ACP 模拟服务端。
func TestHelperACPServer(t *testing.T) {
	if os.Getenv("KS_TEST_ACP_HELPER") != "1" {
		return
	}
	mode := "default"
	sid := os.Getenv("KS_TEST_ACP_SID")
	if sid == "" {
		sid = "acp-test-conv-1"
	}
	wantPerm := os.Getenv("KS_TEST_ACP_PERM") == "1"
	blockTurn := os.Getenv("KS_TEST_ACP_BLOCK") == "1"
	logFile := os.Getenv("KS_TEST_ACP_LOG")
	logLine := func(s string) {
		if logFile == "" {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(f, s)
			_ = f.Close()
		}
	}

	var writeMu sync.Mutex
	send := func(v any) {
		b, _ := json.Marshal(v)
		writeMu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		writeMu.Unlock()
	}

	permReplyCh := make(chan string, 4)
	cancelCh := make(chan struct{}, 4)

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
					// Client reply to server's session/request_permission
					var r struct {
						Outcome struct {
							Outcome  string `json:"outcome"`
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					}
					_ = json.Unmarshal(msg.Result, &r)
					val := r.Outcome.Outcome + ":" + r.Outcome.OptionID
					logLine("perm_reply=" + val)
					permReplyCh <- val
					continue
				}
				switch msg.Method {
				case "initialize":
					logLine("initialize")
					res := map[string]any{
						"protocolVersion": 1,
						"agentCapabilities": map[string]any{
							"loadSession":         true,
							"promptCapabilities":  map[string]any{"image": true},
							"sessionCapabilities": map[string]any{"resume": map[string]any{}},
						},
					}
					if ver := os.Getenv("KS_TEST_ACP_VERSION"); ver != "" {
						res["agentInfo"] = map[string]any{"name": "agy", "version": ver}
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  res,
					})
				case "session/new":
					logLine("session/new")
					result := map[string]any{"sessionId": sid}
					if os.Getenv("KS_TEST_ACP_MODELS") == "1" {
						// 与 agy 1.5.28 实测返回的结构一致（R-731）
						result["models"] = map[string]any{
							"currentModelId": "gemini-4-neon-high",
							"availableModels": []map[string]any{
								{"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
								{"modelId": "gemini-4-neon-low", "name": "Gemini 4 Neon (Low)"},
								{"modelId": "gemini-4-carbon-medium", "name": "Gemini 4 Carbon (Medium)"},
								{"modelId": "gemini-4-carbon-high", "name": "Gemini 4 Carbon (High)"},
								{"modelId": "gemini-4-carbon-low", "name": "Gemini 4 Carbon (Low)"},
								{"modelId": "gemini-pro-orchestrator", "name": "Orchestrator (Carbon)"},
							},
						}
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  result,
					})
					if os.Getenv("KS_TEST_ACP_CMDS") == "1" {
						send(map[string]any{
							"jsonrpc": "2.0",
							"method":  "session/update",
							"params": map[string]any{
								"sessionId": sid,
								"update": map[string]any{
									"sessionUpdate": "available_commands_update",
									"availableCommands": []map[string]any{
										{"name": "compact", "description": "Compact context"},
										{"name": "help", "description": "Show help"},
									},
								},
							},
						})
					}
				case "session/set_model":
					var p struct {
						ModelID string `json:"modelId"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					logLine("set_model=" + p.ModelID)
					if strings.HasPrefix(p.ModelID, "gemini-") {
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
					} else {
						send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32602, "message": "Unknown model ID: " + p.ModelID}})
					}
				case "session/resume":
					mode = "default" // 模拟真实 agy acp 行为：resume 后重置为 default
					logLine("session/resume")
					if os.Getenv("KS_TEST_ACP_FAIL_RESUME") == "1" {
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      msg.ID,
							"error":   map[string]any{"code": -32601, "message": "resume unsupported"},
						})
						continue
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  map[string]any{"sessionId": sid},
					})
				case "session/load":
					mode = "default"
					logLine("session/load")
					res := map[string]any{"sessionId": sid}
					if os.Getenv("KS_TEST_ACP_MODELS") == "1" {
						res["models"] = map[string]any{
							"currentModelId": "gemini-4-neon-high",
							"availableModels": []map[string]any{
								{"modelId": "gemini-4-neon-high", "name": "Gemini 4 Neon (High)"},
								{"modelId": "gemini-4-hydrogen-low", "name": "Gemini 4 Hydrogen (Low)"},
							},
						}
					}
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      msg.ID,
						"result":  res,
					})
				case "session/set_mode":
					var p struct {
						ModeID string `json:"modeId"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					mode = p.ModeID
					logLine("set_mode=" + mode)
					send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				case "session/cancel":
					logLine("session/cancel")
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
					logLine("prompt=" + strings.ReplaceAll(txt, "\n", " "))
					go func(reqID json.RawMessage, curMode string) {
						if wantPerm {
							send(map[string]any{
								"jsonrpc": "2.0",
								"id":      99,
								"method":  "session/request_permission",
								"params": map[string]any{
									"sessionId": sid,
									"toolCall": map[string]any{
										"toolCallId": "call_1",
										"name":       "write_file",
										"kind":       "edit",
										"title":      "File /Users/test/.outside.txt",
										"args":       map[string]any{"Path": "/Users/test/.outside.txt", "Content": "x"},
										"rawInput":   map[string]any{"Path": "/Users/test/.outside.txt"},
									},
									"options": []map[string]any{
										{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
										{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
									},
									"_meta": map[string]any{
										"antigravity": map[string]any{
											"autoReview": map[string]any{
												"decision": "escalated",
												"mode":     curMode,
												"trigger":  map[string]any{"type": "default_grant", "detail": "write_file(/)"},
											},
										},
									},
								},
							})
							got := <-permReplyCh
							send(map[string]any{
								"jsonrpc": "2.0",
								"method":  "session/update",
								"params": map[string]any{
									"sessionId": sid,
									"update": map[string]any{
										"sessionUpdate": "agent_message_chunk",
										"content":       map[string]any{"type": "text", "text": "perm=" + got},
									},
								},
							})
							send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							return
						}
						if blockTurn {
							select {
							case <-cancelCh:
								send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "cancelled"}})
							case <-time.After(10 * time.Second):
								send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
							}
							return
						}
						send(map[string]any{
							"jsonrpc": "2.0",
							"method":  "session/update",
							"params": map[string]any{
								"sessionId": sid,
								"update": map[string]any{
									"sessionUpdate": "agent_message_chunk",
									"content":       map[string]any{"type": "text", "text": "ok mode=" + curMode},
								},
							},
						})
						send(map[string]any{"jsonrpc": "2.0", "id": reqID, "result": map[string]any{"stopReason": "end_turn"}})
					}(append(json.RawMessage(nil), msg.ID...), mode)
				}
			}
		}
		if err != nil {
			break
		}
	}
	os.Exit(0)
}

func fakeACPFactory(t *testing.T, extraEnv ...string) func(ctx context.Context, cwd string) (*exec.Cmd, error) {
	t.Helper()
	return func(ctx context.Context, cwd string) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperACPServer$")
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), append([]string{"KS_TEST_ACP_HELPER=1"}, extraEnv...)...)
		return cmd, nil
	}
}

func TestACPClient_PermissionAndResumeModeRestore(t *testing.T) {
	ws := t.TempDir()
	logPath := filepath.Join(ws, "acp.log")

	var gotPerm ACPPermEvent
	permCh := make(chan ACPPermEvent, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var client *ACPClient
	client, err := StartACP(ctx, StartACPOpts{
		Cwd:        ws,
		Mode:       protocol.SessionModeAuto,
		CmdFactory: fakeACPFactory(t, "KS_TEST_ACP_PERM=1", "KS_TEST_ACP_LOG="+logPath),
		OnPermission: func(ev ACPPermEvent) {
			permCh <- ev
			_ = client.ReplyPermission(ev.RPCID, "allow", false)
		},
	})
	if err != nil {
		t.Fatalf("StartACP failed: %v", err)
	}
	defer client.Close()

	if client.Mode() != "auto" {
		t.Fatalf("expected mode auto, got %q", client.Mode())
	}

	res, err := client.Prompt(ctx, "write outside file", nil)
	if err != nil {
		t.Fatalf("Prompt failed: %v", err)
	}
	gotPerm = <-permCh
	if gotPerm.ToolName != "write_file" || gotPerm.Summary != "/Users/test/.outside.txt" || gotPerm.Reason != "write_file(/)" {
		t.Fatalf("unexpected perm event: %+v", gotPerm)
	}
	if !strings.Contains(res.ReplyText, "perm=selected:allow") {
		t.Fatalf("expected perm=selected:allow in reply, got %q", res.ReplyText)
	}
	_ = client.Close()

	// 重启接回（session/resume）：验证 resume 后必须重发 session/set_mode 恢复原模式（plan / auto）
	logPath2 := filepath.Join(ws, "acp2.log")
	client2, err := StartACP(ctx, StartACPOpts{
		Cwd:             ws,
		Mode:            protocol.SessionModePlan,
		ReadOnly:        true,
		ResumeSessionID: client.SessionID(),
		CmdFactory:      fakeACPFactory(t, "KS_TEST_ACP_LOG="+logPath2),
	})
	if err != nil {
		t.Fatalf("StartACP resume failed: %v", err)
	}
	defer client2.Close()

	res2, err := client2.Prompt(ctx, "check mode", nil)
	if err != nil {
		t.Fatalf("Prompt after resume failed: %v", err)
	}
	if res2.ReplyText != "ok mode=plan" {
		t.Fatalf("expected mode=plan restored after resume, got %q", res2.ReplyText)
	}
	rawLog, _ := os.ReadFile(logPath2)
	sLog := string(rawLog)
	if !strings.Contains(sLog, "session/resume") || !strings.Contains(sLog, "set_mode=plan") {
		t.Fatalf("expected resume + set_mode=plan in log, got:\n%s", sLog)
	}
}

func TestACPClient_CancelTurn(t *testing.T) {
	ws := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := StartACP(ctx, StartACPOpts{
		Cwd:        ws,
		Mode:       protocol.SessionModeAuto,
		CmdFactory: fakeACPFactory(t, "KS_TEST_ACP_BLOCK=1"),
	})
	if err != nil {
		t.Fatalf("StartACP failed: %v", err)
	}
	defer client.Close()

	resCh := make(chan ACPPromptResult, 1)
	go func() {
		r, _ := client.Prompt(ctx, "long task", nil)
		resCh <- r
	}()
	time.Sleep(150 * time.Millisecond)
	if err := client.Cancel(); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	select {
	case r := <-resCh:
		if r.StopReason != "cancelled" {
			t.Fatalf("expected stopReason=cancelled, got %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cancelled turn")
	}
}

// R-652：可写托管会话带 --dangerously-skip-permissions 启动 agy acp，只读会话不带。
func TestAgyACPArgs(t *testing.T) {
	if got := strings.Join(agyACPArgs(true), " "); got != "acp --stdio --dangerously-skip-permissions" {
		t.Fatalf("skip perms args = %q", got)
	}
	if got := strings.Join(agyACPArgs(false), " "); got != "acp --stdio" {
		t.Fatalf("default args = %q", got)
	}
}

func TestReadCodexLogFrom_OffsetResume(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "codex.jsonl")
	part1 := "{\"type\":\"thread.started\",\"thread_id\":\"th-1\"}\n{\"type\":\"item.started\",\"item\":{\"id\":\"i1\",\"type\":\"command_execution\",\"command\":\"go test\"}}\n{\"type\":\"part"
	if err := os.WriteFile(logPath, []byte(part1), 0o600); err != nil {
		t.Fatal(err)
	}

	evs1, off1, err := ReadCodexLogFrom(logPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs1) != 2 || evs1[0].ThreadID != "th-1" || evs1[1].Command != "go test" {
		t.Fatalf("unexpected part1 events: %+v", evs1)
	}

	// 追加补全半行 + turn.completed
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("ial\"}\n{\"type\":\"item.completed\",\"item\":{\"id\":\"i2\",\"type\":\"agent_message\",\"text\":\"all done\"}}\n{\"type\":\"turn.completed\"}\n")
	_ = f.Close()

	evs2, off2, err := ReadCodexLogFrom(logPath, off1)
	if err != nil {
		t.Fatal(err)
	}
	if off2 <= off1 || len(evs2) != 3 || evs2[1].Text != "all done" || evs2[2].Type != "turn.completed" {
		t.Fatalf("unexpected part2 events: off1=%d off2=%d evs=%+v", off1, off2, evs2)
	}
}

// R-904：验证 initialize agentInfo.version、available_commands_update（/compact）解析，
// 以及 session/resume 失败回退到 session/load 时仍重新应用 mode 与 model。
func TestACPClient_VersionCommandsAndLoadFallback(t *testing.T) {
	ws := t.TempDir()
	logPath := filepath.Join(ws, "acp-load.log")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := StartACP(ctx, StartACPOpts{
		Cwd:             ws,
		Mode:            protocol.SessionModeAcceptEdits,
		Model:           "gemini-4-hydrogen-low",
		ResumeSessionID: "acp-load-conv-1",
		CmdFactory: fakeACPFactory(t,
			"KS_TEST_ACP_SID=acp-load-conv-1",
			"KS_TEST_ACP_VERSION=1.6.0",
			"KS_TEST_ACP_CMDS=1",
			"KS_TEST_ACP_MODELS=1",
			"KS_TEST_ACP_FAIL_RESUME=1",
			"KS_TEST_ACP_LOG="+logPath,
		),
	})
	if err != nil {
		t.Fatalf("StartACP load fallback failed: %v", err)
	}
	defer client.Close()

	if client.AgentName() != "agy" || client.AgentVersion() != "1.6.0" {
		t.Fatalf("unexpected agent info: name=%q version=%q", client.AgentName(), client.AgentVersion())
	}
	rawLog, _ := os.ReadFile(logPath)
	sLog := string(rawLog)
	if !strings.Contains(sLog, "session/load") || !strings.Contains(sLog, "set_mode=accept-edits") || !strings.Contains(sLog, "set_model=gemini-4-hydrogen-low") {
		t.Fatalf("expected session/load + set_mode + set_model in log, got:\n%s", sLog)
	}

	// 新建会话场景下收到 available_commands_update 后，HasCompactCommand 变为 true。
	cmdCh := make(chan ACPUpdateEvent, 2)
	client2, err := StartACP(ctx, StartACPOpts{
		Cwd:        ws,
		Mode:       protocol.SessionModeAuto,
		CmdFactory: fakeACPFactory(t, "KS_TEST_ACP_VERSION=1.6.0", "KS_TEST_ACP_CMDS=1"),
		OnUpdate: func(ev ACPUpdateEvent) {
			if ev.Kind == "available_commands_update" {
				select {
				case cmdCh <- ev:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("StartACP new failed: %v", err)
	}
	defer client2.Close()

	select {
	case ev := <-cmdCh:
		if !ev.HasCompactCmd {
			t.Fatalf("expected ev.HasCompactCmd=true, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for available_commands_update")
	}
	if has, seen, _ := client2.HasCompactCommand(); !seen || !has {
		t.Fatalf("expected HasCompactCommand()=(true, true), got (%v, %v)", has, seen)
	}
}
