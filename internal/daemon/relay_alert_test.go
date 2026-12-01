package daemon

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestUsageScannerRealtimeContextAndTieredReminder(t *testing.T) {
	t.Setenv("KS_HOME", t.TempDir())
	d, err := New(Config{HubURL: "http://127.0.0.1:19999", Token: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer d.q.close()

	key := "agy:11111111-aaaa-bbbb-cccc-000000000001"
	tp := filepath.Join(t.TempDir(), "transcript.jsonl")
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	writeStep := func(step int, in, cr, cw int) {
		t.Helper()
		f, err := os.OpenFile(tp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		line, _ := json.Marshal(map[string]any{
			"step_index":         step,
			"source":             "MODEL",
			"type":               "RESPONSE",
			"model":              "gemini-4-neon-high",
			"created_at":         nowStr,
			"input_tokens":       in,
			"cache_read_tokens":  cr,
			"cache_write_tokens": cw,
			"output_tokens":      500,
		})
		_, _ = f.Write(append(line, '\n'))
	}

	d.usage.track(key, tp)

	// 1. 低于预警线（200k < 240k）：实时同步 context，但不注入提醒
	writeStep(1, 50_000, 140_000, 10_000)
	d.usage.scan()
	env, ok := d.usage.pending()
	if !ok || len(env.Contexts) != 1 || env.Contexts[0].Used != 200_000 || env.Contexts[0].Model != "gemini-4-neon-high" {
		t.Fatalf("expected realtime context 200000, got ok=%v contexts=%+v", ok, env.Contexts)
	}
	if rem := d.contextRelayReminder(key, protocol.ToolAgy); rem != "" {
		t.Fatalf("below warn must not remind, got %q", rem)
	}

	// 2. 跨入预警线（250k）：发第 1 级温和提醒，且同级去重
	writeStep(2, 50_000, 190_000, 10_000)
	d.usage.scan()
	rem1 := d.contextRelayReminder(key, protocol.ToolAgy)
	if !strings.Contains(rem1, "上下文预警") || !strings.Contains(rem1, "ks relay") {
		t.Fatalf("expected tier 1 warn reminder, got %q", rem1)
	}
	if dup := d.contextRelayReminder(key, protocol.ToolAgy); dup != "" {
		t.Fatalf("expected tier 1 dedup, got %q", dup)
	}

	// 3. 跨入建议线（310k）：发第 2 级明确建议，且同级去重
	writeStep(3, 10_000, 290_000, 10_000)
	d.usage.scan()
	rem2 := d.contextRelayReminder(key, protocol.ToolAgy)
	if !strings.Contains(rem2, "上下文换班建议") {
		t.Fatalf("expected tier 2 advise reminder, got %q", rem2)
	}
	if dup := d.contextRelayReminder(key, protocol.ToolAgy); dup != "" {
		t.Fatalf("expected tier 2 dedup, got %q", dup)
	}

	// 4. 跨入上限线（420k）：通过 Antigravity PostInvocation hook 注入第 3 级强提示，不拦不杀
	writeStep(4, 20_000, 390_000, 10_000)
	d.usage.scan()
	body, _ := json.Marshal(protocol.HookRequest{
		Tool:  protocol.ToolAgy,
		Event: "PostInvocation",
		Payload: map[string]any{
			"conversationId": "11111111-aaaa-bbbb-cccc-000000000001",
			"hookEventName":  "PostInvocation",
		},
	})
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on PostInvocation with tier 3 alert, got %d", rec.Code)
	}
	var hr protocol.HookResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hr); err != nil {
		t.Fatal(err)
	}
	if hr.Block != "" {
		t.Fatalf("context relay reminder must never block/kill, got block=%q", hr.Block)
	}
	if !strings.Contains(hr.Context, "上下文达上限强提示") {
		t.Fatalf("expected tier 3 limit reminder in hook context, got %q", hr.Context)
	}

	// 5. 压缩后上下文回落到预警线以下（100k）：档位重置，后续再次跨过预警线可重新提醒
	writeStep(5, 10_000, 80_000, 10_000)
	d.usage.scan()
	if rem := d.contextRelayReminder(key, protocol.ToolAgy); rem != "" {
		t.Fatalf("expected no reminder after drop, got %q", rem)
	}
	writeStep(6, 50_000, 190_000, 10_000)
	d.usage.scan()
	if rem := d.contextRelayReminder(key, protocol.ToolAgy); !strings.Contains(rem, "上下文预警") {
		t.Fatalf("expected tier 1 reminder again after reset, got %q", rem)
	}
}
