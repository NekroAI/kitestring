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

	// 1. 低于预警线（120k < 150k）：实时同步 context，但不注入提醒
	writeStep(1, 30_000, 80_000, 10_000)
	d.usage.scan()
	env, ok := d.usage.pending()
	if !ok || len(env.Contexts) != 1 || env.Contexts[0].Used != 120_000 || env.Contexts[0].Model != "gemini-4-neon-high" {
		t.Fatalf("expected realtime context 120000, got ok=%v contexts=%+v", ok, env.Contexts)
	}
	if rem := d.contextRelayReminder(key, protocol.ToolAgy); rem != "" {
		t.Fatalf("below warn must not remind, got %q", rem)
	}

	// 2. 跨入预警线（160k >= 150k）：发第 1 级温和提醒，且同级去重
	writeStep(2, 50_000, 100_000, 10_000)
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
	writeStep(6, 50_000, 110_000, 10_000)
	d.usage.scan()
	if rem := d.contextRelayReminder(key, protocol.ToolAgy); !strings.Contains(rem, "上下文预警") {
		t.Fatalf("expected tier 1 reminder again after reset, got %q", rem)
	}

	// 6. 长任务豁免期间不发任何换班催促（含上限线 450k），解除或过期后恢复提醒（R-437 / D-5932）
	d.handleHubMsg(protocol.Envelope{
		Type:        protocol.MsgRelayExempt,
		RelayExempt: map[string]time.Time{key: time.Now().Add(2 * time.Hour)},
	})
	writeStep(7, 30_000, 410_000, 10_000)
	d.usage.scan()
	if rem := d.contextRelayReminder(key, protocol.ToolAgy); rem != "" {
		t.Fatalf("relay exempt session must not receive tier reminders, got %q", rem)
	}
	// 取消豁免后立刻恢复上限线提醒
	d.handleHubMsg(protocol.Envelope{
		Type:        protocol.MsgRelayExempt,
		RelayExempt: map[string]time.Time{},
	})
	if rem := d.contextRelayReminder(key, protocol.ToolAgy); !strings.Contains(rem, "上下文达上限强提示") {
		t.Fatalf("expected tier 3 reminder after exempt cleared, got %q", rem)
	}
}

func TestFreshStandbyLightweightStopGuard(t *testing.T) {
	t.Setenv("KS_HOME", t.TempDir())
	d, err := New(Config{HubURL: "http://127.0.0.1:19999", Token: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer d.q.close()

	key := "agy:fresh-plain-001"
	rec := httptest.NewRecorder()
	d.handleRelayStandby(rec, httptest.NewRequest(http.MethodPost, "/relay/standby?session="+key, nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
	ev := protocol.Event{Tool: protocol.ToolAgy, SessionID: "fresh-plain-001", Name: "Stop"}
	if block := d.stopGuard(ev); !strings.Contains(block, "--fresh") || !strings.Contains(block, "ks wait") {
		t.Fatalf("expected lightweight first-turn stop hint for fresh plain session, got %q", block)
	}
	// 仅首轮提醒一次，第二次 Stop 必须放行
	if block := d.stopGuard(ev); block != "" {
		t.Fatalf("expected second stop allowed after one-shot hint, got %q", block)
	}
}

func TestUsageScannerContextsDecoupledAndRetried(t *testing.T) {
	t.Setenv("KS_HOME", t.TempDir())
	d, err := New(Config{HubURL: "http://127.0.0.1:19999", Token: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer d.q.close()

	base := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	now := base
	d.usage.now = func() time.Time { return now }

	// 1. 先构造一个在途的 usage 批次（未获 ACK，处于 usageAckWait 窗口内）
	if err := d.usage.record("claude:u1", "", "claude-sonnet-4-6", base, 1000, 0, 0, 100, 1); err != nil {
		t.Fatal(err)
	}
	env1, ok := d.usage.pending()
	if !ok || len(env1.Usage) != 1 || env1.Batch == "" {
		t.Fatalf("expected initial usage batch, got ok=%v env=%+v", ok, env1)
	}

	// 2. 即使 u.batches 在途且未超时，实时上下文必须立刻可发送（与 u.batches 解耦，R-427 #3）
	d.usage.noteContext(protocol.SessionContext{Key: "agy:s1", Used: 250_000, Max: 1_000_000, Model: "gemini-4-neon-high"})
	env2, ok := d.usage.pending()
	if !ok || len(env2.Usage) != 0 || len(env2.Contexts) != 1 || env2.Contexts[0].Used != 250_000 || env2.Batch == "" {
		t.Fatalf("expected decoupled context envelope while usage batch in-flight, got ok=%v env=%+v", ok, env2)
	}

	// 3. 发送失败/通道满触发 requeueBatch -> 下次 pending 必须重试不丢失
	d.usage.requeueBatch(env2.Batch)
	env3, ok := d.usage.pending()
	if !ok || len(env3.Contexts) != 1 || env3.Contexts[0].Used != 250_000 {
		t.Fatalf("expected requeued context to be retried, got ok=%v env=%+v", ok, env3)
	}

	// 4. 断线重连 reset() -> 未获 ACK 的上下文重新排队
	d.usage.reset()
	env4, ok := d.usage.pending()
	if !ok || len(env4.Contexts) != 1 || env4.Contexts[0].Used != 250_000 {
		t.Fatalf("expected unacked context re-emitted after reset, got ok=%v env=%+v", ok, env4)
	}

	// 5. 新上下文 320k 到达并在旧批次超时前获 ACK -> 旧批次超时不会用旧值覆盖新值
	d.usage.noteContext(protocol.SessionContext{Key: "agy:s1", Used: 320_000, Max: 1_000_000, Model: "gemini-4-neon-high"})
	env5, ok := d.usage.pending()
	if !ok || len(env5.Contexts) != 1 || env5.Contexts[0].Used != 320_000 {
		t.Fatalf("expected newer context 320k, got ok=%v env=%+v", ok, env5)
	}
	d.usage.acked([]string{env5.Batch})
	// 推进时钟越过 usageAckWait，旧批次 env4 超时但已被更新版本覆盖，不应再发出旧 250k
	now = now.Add(usageAckWait + time.Second)
	env6, _ := d.usage.pending()
	if len(env6.Contexts) != 0 {
		t.Fatalf("stale unacked context must not be re-emitted after newer version acked, got %+v", env6.Contexts)
	}
}

func TestHandleContextSyncSynchronousHubDelivery(t *testing.T) {
	var gotAuth string
	var gotSC protocol.SessionContext
	hits := 0
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/device/context" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotSC)
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"changed":true}`))
	}))
	defer hubSrv.Close()

	t.Setenv("KS_HOME", t.TempDir())
	d, err := New(Config{HubURL: hubSrv.URL, Token: "dev-tok-123"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer d.q.close()

	key := "agy:22223333-4444-5555-6666-777788889999"
	// 模拟已扫描过（liveCtx 已有值，transcript 无新行）
	d.noteContext(protocol.SessionContext{Key: key, Used: 280_000, Max: 1_000_000, Model: "gemini-4-neon-high"})

	rec := httptest.NewRecorder()
	d.handleContextSync(rec, httptest.NewRequest(http.MethodPost, "/context/sync?session="+key, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Used   int    `json:"used"`
		Model  string `json:"model"`
		Synced bool   `json:"synced"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Synced || out.Used != 280_000 || out.Model != "gemini-4-neon-high" {
		t.Fatalf("unexpected sync response: %+v", out)
	}
	if hits != 1 || gotAuth != "Bearer dev-tok-123" || gotSC.Key != key || gotSC.Used != 280_000 {
		t.Fatalf("expected synchronous POST /api/device/context, got hits=%d auth=%q sc=%+v", hits, gotAuth, gotSC)
	}
}
