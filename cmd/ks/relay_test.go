package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/relay"
)

func startRelayFakeDaemon(t *testing.T, handler http.Handler) {
	t.Helper()
	// unix socket 路径长度受限于 sun_path（macOS 104 字节），用短临时目录
	dir, err := os.MkdirTemp("", "ksr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("KS_HOME", dir)
	ln, err := net.Listen("unix", daemon.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

func TestRunRelayAutoSpawnAndTakeover(t *testing.T) {
	var gotSpawned map[string]any
	var gotTakeover map[string]any
	syncCalled := false

	mux := http.NewServeMux()
	mux.HandleFunc("POST /context/sync", func(w http.ResponseWriter, r *http.Request) {
		syncCalled = true
		_ = json.NewEncoder(w).Encode(map[string]any{"used": 310000, "model": "gemini-4-neon-high"})
	})
	mux.HandleFunc("POST /agent/relay", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"handoff": map[string]any{
				"code":         "H-9",
				"from_session": "agy:11111111-aaaa-bbbb-cccc-000000000001",
				"from_tool":    "agy",
				"from_model":   "gemini-4-neon-high",
				"relay_seq":    1,
			},
			"reused":          false,
			"next_title":      "开发会话 · 接班 #1",
			"model":           "gemini-4-neon-high",
			"takeover_cmd":    "ks takeover --handoff H-9",
			"takeover_prompt": "运行 ks takeover --handoff H-9",
			"message":         "ok",
		})
	})
	mux.HandleFunc("POST /agent/relay/H-9/spawned", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotSpawned)
		_ = json.NewEncoder(w).Encode(map[string]any{"relay": map[string]any{"code": "H-9"}})
	})
	mux.HandleFunc("POST /agent/relay/H-9/takeover", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotTakeover)
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": "接棒成功输出", "message": "done"})
	})
	startRelayFakeDaemon(t, mux)

	// Mock Antigravity ConversationService/CreateConversation
	lsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/product.v1.ConversationService/CreateConversation" {
			t.Fatalf("unexpected LS path: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"conversation": map[string]any{
				"id":          "abcdef12-0000-1111-2222-333333333333",
				"annotations": map[string]any{"title": "开发会话 · 接班 #1"},
			},
		})
	}))
	defer lsSrv.Close()

	t.Setenv("ANTIGRAVITY_LS_ADDRESS", strings.TrimPrefix(lsSrv.URL, "http://"))
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "csrf-test")
	t.Setenv("ANTIGRAVITY_PROJECT_ID", "proj-test")

	// 测试 --file 解析 + ks relay 自动拉起
	handoffPath := filepath.Join(t.TempDir(), "relay.md")
	_ = os.WriteFile(handoffPath, []byte("## 做到一半的事\n完成 R-426 CLI\n## 注意事项\n别停 5199\n"), 0o600)

	origFactory := relayDriverFactory
	relayDriverFactory = relay.ForTool
	defer func() { relayDriverFactory = origFactory }()

	if err := runRelay([]string{"--session", "agy:11111111-aaaa-bbbb-cccc-000000000001", "--file", handoffPath}); err != nil {
		t.Fatalf("runRelay failed: %v", err)
	}
	if !syncCalled {
		t.Fatal("expected runRelay to call /context/sync first")
	}
	if gotSpawned["spawn_mode"] != "auto" || gotSpawned["to_conv_id"] != "abcdef12-0000-1111-2222-333333333333" {
		t.Fatalf("expected spawned callback recorded, got %+v", gotSpawned)
	}

	// 测试 ks takeover --handoff H-9
	if err := runTakeover([]string{"--handoff", "H-9", "--session", "agy:abcdef12-0000-1111-2222-333333333333"}); err != nil {
		t.Fatalf("runTakeover --handoff failed: %v", err)
	}
	if gotTakeover["session_key"] != "agy:abcdef12-0000-1111-2222-333333333333" || gotTakeover["conv_id"] != "abcdef12-0000-1111-2222-333333333333" {
		t.Fatalf("unexpected takeover payload: %+v", gotTakeover)
	}
}

func TestRunRelayFreshGitCheckAndSubcommands(t *testing.T) {
	// 1. 构建真实临时 git 仓库测试实时 git status --porcelain 检查
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\n"), 0o600)
	runGit("add", "a.txt")
	runGit("commit", "-q", "-m", "init")

	// 干净仓库：Checked=true, Clean=true
	if gs := checkLocalGitStatus(repo); !gs.Checked || !gs.Clean {
		t.Fatalf("expected clean git status, got %+v", gs)
	}
	// 非 git 目录：静默跳过 Checked=false, Clean=true
	nonGit := t.TempDir()
	if gs := checkLocalGitStatus(nonGit); gs.Checked || !gs.Clean {
		t.Fatalf("expected non-git dir silently skipped, got %+v", gs)
	}
	// 添加未跟踪文件：检出 untracked
	_ = os.WriteFile(filepath.Join(repo, "untracked.tmp"), []byte("x"), 0o600)
	if gs := checkLocalGitStatus(repo); !gs.Checked || gs.Clean || gs.UntrackedCount != 1 || !strings.Contains(gs.Summary, "未跟踪 1 个") {
		t.Fatalf("expected untracked detected, got %+v", gs)
	}
	// 修改已跟踪文件：同时检出 tracked + untracked
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("changed\n"), 0o600)
	if gs := checkLocalGitStatus(repo); !gs.Checked || gs.Clean || gs.TrackedCount != 1 || gs.UntrackedCount != 1 {
		t.Fatalf("expected tracked+untracked detected, got %+v", gs)
	}

	var gotRelayBody map[string]any
	var gotAuthBody map[string]any
	var gotExemptBody map[string]any
	standbyCalled := false

	mux := http.NewServeMux()
	mux.HandleFunc("POST /context/sync", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"used": 80000, "model": "gemini-4-neon-high"})
	})
	mux.HandleFunc("POST /agent/relay", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotRelayBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"handoff": map[string]any{
				"code":         "H-10",
				"from_session": "agy:dev-001",
				"from_tool":    "agy",
				"relay_seq":    1,
			},
			"next_title":      "开发 · 接班 #1",
			"takeover_cmd":    "ks takeover --handoff H-10",
			"takeover_prompt": "运行 ks takeover --handoff H-10",
			"message":         "ok",
		})
	})
	mux.HandleFunc("POST /agent/relay/H-10/spawned", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"relay": map[string]any{"code": "H-10"}})
	})
	mux.HandleFunc("POST /agent/relay/H-10/takeover", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": "干净接班输出", "standby_hint": true})
	})
	mux.HandleFunc("POST /relay/standby", func(w http.ResponseWriter, r *http.Request) {
		standbyCalled = true
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /agent/relay/auth", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotAuthBody)
		_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{"code": "RA-1"}, "command": "ks relay --fresh --auth RA-1", "message": "已签发 RA-1"})
	})
	mux.HandleFunc("POST /agent/relay/exempt", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotExemptBody)
		_ = json.NewEncoder(w).Encode(map[string]any{"relay_exempt_reason": "复杂重构"})
	})
	startRelayFakeDaemon(t, mux)

	// 2. --fresh 带非空 doing 必须本地拒绝
	if err := runRelay([]string{"--session", "agy:dev-001", "--fresh", "--doing", "未完任务", "--cwd", nonGit}); err == nil || !strings.Contains(err.Error(), "doing 为空") {
		t.Fatalf("expected error for --fresh with non-empty doing, got %v", err)
	}
	// 3. --fresh 在脏工作区无 --force 必须本地拒绝，且提示未跟踪和改用普通换班
	if err := runRelay([]string{"--session", "agy:dev-001", "--fresh", "--cwd", repo}); err == nil || !strings.Contains(err.Error(), "未跟踪") || !strings.Contains(err.Error(), "普通换班") {
		t.Fatalf("expected error for --fresh in dirty git repo, got %v", err)
	}
	// 4. --fresh 在脏工作区带 --force 允许通过（逃生口）
	if err := runRelay([]string{"--session", "agy:dev-001", "--fresh", "--force", "--no-spawn", "--cwd", repo}); err != nil {
		t.Fatalf("expected --fresh --force to bypass dirty check, got %v", err)
	}
	if gotRelayBody["fresh"] != true || gotRelayBody["git_clean"] != false {
		t.Fatalf("unexpected relay payload with --force: %+v", gotRelayBody)
	}
	// 5. 非 git 目录带 --auth 与 --task 的 --fresh 正常透传 git_clean=true
	gotRelayBody = nil
	if err := runRelay([]string{"--session", "agy:dev-001", "--fresh", "--auth", "RA-1", "--task", "接手 R-438", "--no-spawn", "--cwd", nonGit}); err != nil {
		t.Fatalf("expected --fresh in non-git dir to succeed, got %v", err)
	}
	if gotRelayBody["fresh"] != true || gotRelayBody["git_clean"] != true || gotRelayBody["auth"] != "RA-1" || gotRelayBody["task"] != "接手 R-438" {
		t.Fatalf("unexpected fresh payload: %+v", gotRelayBody)
	}
	// 6. ks takeover 收到 standby_hint=true 时通知 daemon /relay/standby
	if err := runTakeover([]string{"--handoff", "H-10", "--session", "agy:new-002"}); err != nil {
		t.Fatalf("runTakeover failed: %v", err)
	}
	if !standbyCalled {
		t.Fatal("expected /relay/standby called when standby_hint=true")
	}
	// 7. ks relay auth & ks relay exempt 子命令
	if err := runRelay([]string{"auth", "--session", "agy:pm-001", "--to", "agy:dev-001", "--task", "R-438", "--reason", "R-437 验收通过"}); err != nil {
		t.Fatalf("runRelay auth failed: %v", err)
	}
	if gotAuthBody["target_session"] != "agy:dev-001" || gotAuthBody["task"] != "R-438" {
		t.Fatalf("unexpected auth payload: %+v", gotAuthBody)
	}
	if err := runRelay([]string{"exempt", "--session", "agy:pm-001", "--to", "agy:dev-001", "--minutes", "180", "--reason", "复杂重构"}); err != nil {
		t.Fatalf("runRelay exempt failed: %v", err)
	}
	if gotExemptBody["target_session"] != "agy:dev-001" || gotExemptBody["reason"] != "复杂重构" {
		t.Fatalf("unexpected exempt payload: %+v", gotExemptBody)
	}
}
