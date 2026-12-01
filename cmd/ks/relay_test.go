package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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
