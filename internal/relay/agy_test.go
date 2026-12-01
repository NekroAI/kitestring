package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestAgyDriverSpawnSuccess(t *testing.T) {
	var paths []string
	var gotCSRF, gotProto string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		gotCSRF = r.Header.Get("x-antigravity-csrf-token")
		gotProto = r.Header.Get("Connect-Protocol-Version")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"conversation":{"id":"deadbeef-1111-2222-3333-444444444444","annotations":{"title":"主线研发 · 接班 #1"}}}`))
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	drv := &AgyDriver{
		Getenv: func(k string) string {
			switch k {
			case "ANTIGRAVITY_LS_ADDRESS":
				return addr
			case "ANTIGRAVITY_CSRF_TOKEN":
				return "csrf-xyz"
			case "ANTIGRAVITY_PROJECT_ID":
				return "proj-abc"
			case "ANTIGRAVITY_ENVIRONMENT_ID":
				return "env-default"
			}
			return ""
		},
	}

	res, err := drv.Spawn(context.Background(), SpawnRequest{
		HandoffCode: "H-1",
		FromSession: "agy:old-1",
		Title:       "主线研发 · 接班 #1",
		Model:       "gemini-4-neon-high",
		Prompt:      "请运行 ks takeover --handoff H-1",
		RelaySeq:    1,
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	if !res.Supported || res.ConversationID != "deadbeef-1111-2222-3333-444444444444" || res.Title != "主线研发 · 接班 #1" {
		t.Fatalf("unexpected SpawnResult: %+v", res)
	}
	if len(paths) != 1 || paths[0] != "/product.v1.ConversationService/CreateConversation" || gotCSRF != "csrf-xyz" || gotProto != "1" {
		t.Fatalf("unexpected request metadata: paths=%v csrf=%q proto=%q", paths, gotCSRF, gotProto)
	}
	if gotBody["projectId"] != "proj-abc" || gotBody["environmentId"] != "env-default" || gotBody["model"] != "gemini-4-neon-high" || gotBody["title"] != "主线研发 · 接班 #1" {
		t.Fatalf("unexpected CreateConversation body: %+v", gotBody)
	}
	prompts, _ := gotBody["prompt"].([]any)
	if len(prompts) != 1 {
		t.Fatalf("expected 1 prompt item, got %+v", gotBody["prompt"])
	}
}

func TestAgyDriverSpawnFallbackProjectFromGetConversationAndRenameTitle(t *testing.T) {
	var paths []string
	var getBody, createBody, updateBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/product.v1.ConversationService/GetConversation":
			_ = json.NewDecoder(r.Body).Decode(&getBody)
			_, _ = w.Write([]byte(`{"id":"old-conv-1","metadata":{"projectId":"proj-from-caller","environmentId":"env-from-caller"},"annotations":{"title":"原会话","conversationGroupId":"grp-42"}}`))
		case "/product.v1.ConversationService/CreateConversation":
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			// 模拟 CreateConversation 响应未写入 annotations.title
			_, _ = w.Write([]byte(`{"conversation":{"id":"new-conv-9","metadata":{"projectId":"proj-from-caller"},"annotations":{}}}`))
		case "/product.v1.ConversationService/UpdateConversation":
			_ = json.NewDecoder(r.Body).Decode(&updateBody)
			_, _ = w.Write([]byte(`{"id":"new-conv-9","annotations":{"title":"纸鸢主调度 · 接班 #1","conversationGroupId":"grp-42"}}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	drv := &AgyDriver{
		Getenv: func(k string) string {
			switch k {
			case "ANTIGRAVITY_LS_ADDRESS":
				return addr
			case "ANTIGRAVITY_CSRF_TOKEN":
				return "csrf-fallback"
			case "ANTIGRAVITY_CONVERSATION_ID":
				return "old-conv-1"
			}
			return ""
		},
	}

	res, err := drv.Spawn(context.Background(), SpawnRequest{
		HandoffCode: "H-7",
		FromSession: "agy:old-conv-1",
		Title:       "纸鸢主调度 · 接班 #1",
		Model:       "gemini-4-neon-high",
		Prompt:      "请运行 ks takeover --handoff H-7",
		RelaySeq:    1,
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	if !res.Supported || res.ConversationID != "new-conv-9" || res.Title != "纸鸢主调度 · 接班 #1" {
		t.Fatalf("unexpected SpawnResult: %+v", res)
	}
	if len(paths) != 3 ||
		paths[0] != "/product.v1.ConversationService/GetConversation" ||
		paths[1] != "/product.v1.ConversationService/CreateConversation" ||
		paths[2] != "/product.v1.ConversationService/UpdateConversation" {
		t.Fatalf("unexpected call sequence: %v", paths)
	}
	if getBody["conversationId"] != "old-conv-1" {
		t.Fatalf("unexpected GetConversation body: %+v", getBody)
	}
	if createBody["projectId"] != "proj-from-caller" || createBody["environmentId"] != "env-from-caller" || createBody["title"] != "纸鸢主调度 · 接班 #1" {
		t.Fatalf("unexpected CreateConversation body: %+v", createBody)
	}
	if updateBody["conversationId"] != "new-conv-9" {
		t.Fatalf("unexpected UpdateConversation body: %+v", updateBody)
	}
	ann, _ := updateBody["annotations"].(map[string]any)
	if ann["title"] != "纸鸢主调度 · 接班 #1" || ann["conversationGroupId"] != "grp-42" {
		t.Fatalf("unexpected UpdateConversation annotations: %+v", ann)
	}
}

func TestAgyDriverSpawnRenameFailureDegradesGracefully(t *testing.T) {
	updateCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/product.v1.ConversationService/CreateConversation":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"conversation":{"id":"new-conv-10","annotations":{}}}`))
		case "/product.v1.ConversationService/UpdateConversation":
			updateCalled = true
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`internal error`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	drv := &AgyDriver{
		LSAddress: strings.TrimPrefix(srv.URL, "http://"),
		CSRFToken: "csrf-ok",
		ProjectID: "default-cli-project",
	}
	res, err := drv.Spawn(context.Background(), SpawnRequest{
		HandoffCode: "H-8",
		Title:       "纸鸢主调度 · 接班 #2",
		Prompt:      "请运行 ks takeover --handoff H-8",
	})
	if err != nil {
		t.Fatalf("UpdateConversation failure should degrade gracefully, got err: %v", err)
	}
	if !updateCalled {
		t.Fatal("expected fallback UpdateConversation call when CreateConversation omits annotations.title")
	}
	if !res.Supported || res.ConversationID != "new-conv-10" || res.Title != "纸鸢主调度 · 接班 #2" {
		t.Fatalf("unexpected degraded SpawnResult: %+v", res)
	}
}

func TestAgyDriverGracefulDegradationWithoutLS(t *testing.T) {
	drv := &AgyDriver{Getenv: func(string) string { return "" }}
	res, err := drv.Spawn(context.Background(), SpawnRequest{HandoffCode: "H-2"})
	if err != nil {
		t.Fatalf("missing LS env should degrade gracefully without error, got: %v", err)
	}
	if res.Supported || !strings.Contains(res.DegradedReason, "ks takeover --handoff H-2") {
		t.Fatalf("unexpected degraded result: %+v", res)
	}
}

func TestFallbackDrivers(t *testing.T) {
	for _, tool := range []string{protocol.ToolClaude, protocol.ToolCodex, protocol.ToolDSH} {
		drv := ForTool(tool)
		if drv.SupportsAutoSpawn() {
			t.Fatalf("%s should not claim auto spawn support", tool)
		}
		res, err := drv.Spawn(context.Background(), SpawnRequest{HandoffCode: "H-3"})
		if err != nil || res.Supported || !strings.Contains(res.DegradedReason, "H-3") {
			t.Fatalf("%s fallback unexpected: res=%+v err=%v", tool, res, err)
		}
	}
}
