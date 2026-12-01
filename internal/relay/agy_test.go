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
	var gotPath, gotCSRF, gotProto string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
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
	if gotPath != "/product.v1.ConversationService/CreateConversation" || gotCSRF != "csrf-xyz" || gotProto != "1" {
		t.Fatalf("unexpected request metadata: path=%q csrf=%q proto=%q", gotPath, gotCSRF, gotProto)
	}
	if gotBody["projectId"] != "proj-abc" || gotBody["model"] != "gemini-4-neon-high" || gotBody["title"] != "主线研发 · 接班 #1" {
		t.Fatalf("unexpected CreateConversation body: %+v", gotBody)
	}
	prompts, _ := gotBody["prompt"].([]any)
	if len(prompts) != 1 {
		t.Fatalf("expected 1 prompt item, got %+v", gotBody["prompt"])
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
