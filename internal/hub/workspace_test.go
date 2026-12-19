package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// TestD28368LatePostToolUseAndExpiredWait 回归 D-28368：
// 1. 桌面 Codex app-server（auto_started=false）在 Stop 后紧随迟到 PostToolUse / PostToolUseFailure 时，不得把状态改回 running；
// 2. 任意工具超过 ParkedUntil 的过期待命不再算 standby；
// 3. wakeAbilityAt 区分 Rex Codex 与非 Rex Codex；
// 4. webDelivery / webDeliveryFor 绝不凭「可唤醒」把未送达消息（DecAnswered）标成「已送达（woke）」。
func TestD28368LatePostToolUseAndExpiredWait(t *testing.T) {
	base := time.Date(2026, 12, 18, 14, 38, 0, 0, time.UTC)
	s0 := applyEvent(nil, "dev-1", "proj-1", protocol.Event{
		ID: "e1", Time: base, Tool: protocol.ToolCodex, SessionID: "22222222-3333-4444-8555-666666666666",
		Name: "UserPromptSubmit", Prompt: "检查路由", Client: "Codex App",
	})
	if s0.State != store.StateRunning {
		t.Fatalf("expected running after UserPromptSubmit, got %s", s0.State)
	}
	s1 := applyEvent(&s0, "dev-1", "proj-1", protocol.Event{
		ID: "e2", Time: base.Add(32 * time.Second), Tool: protocol.ToolCodex, SessionID: s0.SessionID,
		Name: "Stop",
	})
	if s1.State != store.StateWaitReply {
		t.Fatalf("expected waiting_reply after Stop, got %s", s1.State)
	}
	// Stop 后紧随迟到的 PostToolUse 与 PostToolUseFailure
	s2 := applyEvent(&s1, "dev-1", "proj-1", protocol.Event{
		ID: "e3", Time: base.Add(33 * time.Second), Tool: protocol.ToolCodex, SessionID: s0.SessionID,
		Name: "PostToolUse", ToolName: "Bash",
	})
	if s2.State != store.StateWaitReply {
		t.Fatalf("D-28368 regression: late PostToolUse after Stop reverted state to %s", s2.State)
	}
	s3 := applyEvent(&s2, "dev-1", "proj-1", protocol.Event{
		ID: "e4", Time: base.Add(34 * time.Second), Tool: protocol.ToolCodex, SessionID: s0.SessionID,
		Name: "PostToolUseFailure", ToolName: "Bash",
	})
	if s3.State != store.StateWaitReply {
		t.Fatalf("D-28368 regression: late PostToolUseFailure after Stop reverted state to %s", s3.State)
	}

	// 过期待命：Codex 过期待命退出 AvailStandby 且不可唤醒；任意工具在 DeliveryCap 中超期也会重算为不可立即唤醒
	exp := base.Add(5 * time.Minute)
	codexExp := store.Session{Key: "codex:c1", Tool: protocol.ToolCodex, State: store.StateParked, Parked: true, ParkedUntil: &exp}
	if got := codexExp.AvailabilityAt(base.Add(6 * time.Minute)); got != store.AvailOnline {
		t.Fatalf("expired codex wait should be online, got %s", got)
	}
	if canNow, _ := wakeAbilityAt(codexExp, base.Add(6*time.Minute)); canNow {
		t.Fatalf("expired codex wait must not report wakeable")
	}
	claudeExp := store.Session{Key: "claude:c1", Tool: protocol.ToolClaude, State: store.StateParked, Parked: true, ParkedUntil: &exp}
	if !claudeExp.WaitExpired(base.Add(6 * time.Minute)) {
		t.Fatalf("expected claude WaitExpired=true after ParkedUntil")
	}

	// wakeAbilityAt 区分 Rex Codex 与非 Rex Codex 忙碌文案
	rexBusy := store.Session{Key: "codex:r1", Tool: protocol.ToolCodex, State: store.StateRunning, AutoStarted: true, LaunchMode: protocol.LaunchRex}
	deskBusy := store.Session{Key: "codex:d1", Tool: protocol.ToolCodex, State: store.StateRunning, AutoStarted: false}
	_, rexWhy := wakeAbilityAt(rexBusy, base)
	_, deskWhy := wakeAbilityAt(deskBusy, base)
	if rexWhy == deskWhy {
		t.Fatalf("expected distinct busy reason for Rex Codex vs desktop Codex, both got %q", rexWhy)
	}

	// webDelivery 绝不把未送达（DecAnswered）推导成 woke / 已送达
	future := base.Add(30 * time.Minute)
	parkedClaude := store.Session{Key: "claude:c2", Tool: protocol.ToolClaude, State: store.StateParked, Parked: true, ParkedUntil: &future}
	dl := webDelivery(store.Act{ID: "m1", Status: store.DecAnswered, Web: true, Version: 1}, parkedClaude, false)
	if dl.Status != "queued" || dl.Stage != "saved" {
		t.Fatalf("undelivered web message must not claim woke/delivered; got status=%s stage=%s reason=%s", dl.Status, dl.Stage, dl.Reason)
	}
}

// TestWorkspaceQueueRacePinCursorAndIdempotency 验证 R-905 §3/§4/§5 核心契约：
// - 置顶与跨端单调已读游标（不倒退）+ 首次上线未读基线
// - 幂等发送（client_request_id）与 reply-status 查询
// - 已结束/已交接实例拒绝发送（409），附件归属校验（403）
// - 两客户端并发编辑、撤回与领取的原子竞争（唯一赢家）
// - 旧端（无 CapMessageClaim）在线时队列保守降级只读（409）
func TestWorkspaceQueueRacePinCursorAndIdempotency(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(h.Handler(nil))
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar}

	reqJSON := func(method, path string, body any) (int, []byte) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, err := http.NewRequest(method, srv.URL+path, &buf)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	if code, body := reqJSON(http.MethodPost, "/api/auth/setup", map[string]any{"password": "password123"}); code != http.StatusOK {
		t.Fatalf("auth setup failed: %d %s", code, body)
	}
	dev, err := st.CreateDevice(ctx, "dev-ws", "hash-ws")
	if err != nil {
		t.Fatal(err)
	}
	devID := dev.ID
	projID, err := st.ResolveProject(ctx, devID, "/tmp/ws-proj", &protocol.Git{Available: true, Remote: "https://git.example.com/demo/ws-proj"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sessKey := "claude:ws-s1"
	if err := st.SaveSession(ctx, store.Session{
		Key: sessKey, Tool: protocol.ToolClaude, SessionID: "ws-s1",
		DeviceID: devID, ProjectID: projID, State: store.StateIdle,
		StartedAt: now.Add(-time.Hour), LastActiveAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	endedKey := "claude:ws-ended"
	endAt := now.Add(-10 * time.Minute)
	if err := st.SaveSession(ctx, store.Session{
		Key: endedKey, Tool: protocol.ToolClaude, SessionID: "ws-ended",
		DeviceID: devID, ProjectID: projID, State: store.StateEnded,
		StartedAt: now.Add(-2 * time.Hour), LastActiveAt: endAt, EndedAt: &endAt,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 首次上线未读基线：基线前的历史答复不计未读，基线后的新答复计 1，跨端游标只前进不倒退
	if err := st.SaveTurnReply(ctx, "ev-old", sessKey, "t0", "旧历史答复", now.Add(-20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetUnreadBaseline(ctx, now.Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTurnReply(ctx, "ev-new", sessKey, "t1", "新正式答复", now.Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s1, _ := st.GetSession(ctx, sessKey)
	list := []store.Session{s1}
	h.enrichSessionsWorkspace(ctx, list)
	if list[0].UnreadCount != 1 {
		t.Fatalf("expected 1 unread reply after baseline, got %d", list[0].UnreadCount)
	}

	// 置顶 + 单调游标：先推到 t+0，再传较旧时间 t-10m 绝不倒退
	if _, err := st.SetSessionPin(ctx, "owner", sessKey, true); err != nil {
		t.Fatal(err)
	}
	p1, err := st.AdvanceSessionReadCursor(ctx, "owner", sessKey, now)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.AdvanceSessionReadCursor(ctx, "owner", sessKey, now.Add(-10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if p2.ReadCursorAt == nil || !p2.ReadCursorAt.Equal(*p1.ReadCursorAt) {
		t.Fatalf("read cursor regressed: before=%v after=%v", p1.ReadCursorAt, p2.ReadCursorAt)
	}
	s1, _ = st.GetSession(ctx, sessKey)
	h.enrichSessionWorkspace(ctx, &s1)
	if !s1.WorkspacePinned || s1.UnreadCount != 0 {
		t.Fatalf("expected pinned=true unread=0 after advancing cursor, got pinned=%v unread=%d", s1.WorkspacePinned, s1.UnreadCount)
	}

	// 2. 已结束会话拒收（409）、非用户上传附件拒绝（403）、幂等 client_request_id、reply-status 查询
	if code, body := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(endedKey)+"/reply", map[string]any{"comment": "不应送入"}); code != http.StatusConflict {
		t.Fatalf("expected 409 for ended session, got %d: %s", code, body)
	}

	foreignFile, err := st.CreateFile(ctx, "secret.txt", "text/plain", "abc", 4, "device:"+devID)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(sessKey)+"/reply", map[string]any{"comment": "带越权附件", "files": []string{foreignFile.ID}}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign file, got %d: %s", code, body)
	}

	// 幂等发送 + 引用清洗（剥离内部标记）
	c1, b1 := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(sessKey)+"/reply", map[string]any{
		"comment":           "第一条排队消息",
		"client_request_id": "req-idem-1",
		"quote": map[string]any{
			"id":      "ev-new",
			"role":    "assistant",
			"preview": "[Kitestring] 内部提示\nks secret run S-1\n正常引用内容",
		},
	})
	if c1 != http.StatusOK {
		t.Fatalf("reply failed: %d %s", c1, b1)
	}
	var out1 struct {
		ID       string      `json:"id"`
		Delivery WebDelivery `json:"delivery"`
	}
	_ = json.Unmarshal(b1, &out1)
	if !out1.Delivery.Mutable || out1.Delivery.Version != 1 {
		t.Fatalf("expected offline-device queued msg mutable=true ver=1, got %+v", out1.Delivery)
	}
	// 相同 client_request_id 重复提交返回同一条记录
	_, b2 := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(sessKey)+"/reply", map[string]any{
		"comment":           "第一条排队消息",
		"client_request_id": "req-idem-1",
	})
	var out2 struct{ ID string `json:"id"` }
	_ = json.Unmarshal(b2, &out2)
	if out2.ID != out1.ID {
		t.Fatalf("idempotency broken: %s != %s", out2.ID, out1.ID)
	}
	dSaved, _ := st.GetDecision(ctx, out1.ID)
	if dSaved.Quote == nil || dSaved.Quote.Preview != "正常引用内容" {
		t.Fatalf("quote sanitization failed: %+v", dSaved.Quote)
	}

	// reply-status 查询
	cs, bs := reqJSON(http.MethodGet, "/api/sessions/"+url.PathEscape(sessKey)+"/reply-status?client_request_id=req-idem-1", nil)
	if cs != http.StatusOK || !bytes.Contains(bs, []byte(out1.ID)) {
		t.Fatalf("reply-status unexpected: %d %s", cs, bs)
	}

	// 原地修改保持版本递增
	if ce, be := reqJSON(http.MethodPatch, "/api/sessions/"+url.PathEscape(sessKey)+"/messages/"+out1.ID, map[string]any{
		"comment":          "修改后的内容",
		"expected_version": 1,
	}); ce != http.StatusOK {
		t.Fatalf("edit queued failed: %d %s", ce, be)
	}
	if ce, _ := reqJSON(http.MethodPatch, "/api/sessions/"+url.PathEscape(sessKey)+"/messages/"+out1.ID, map[string]any{
		"comment":          "过期版本写入",
		"expected_version": 1,
	}); ce != http.StatusConflict {
		t.Fatalf("expected 409 on stale version, got %d", ce)
	}

	// 3. 并发竞争：撤回 vs 领取，必须有且仅有一个赢家
	var wg sync.WaitGroup
	var withdrawOK, claimOK bool
	wg.Add(2)
	go func() {
		defer wg.Done()
		cw, _ := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(sessKey)+"/messages/"+out1.ID+"/withdraw", map[string]any{
			"expected_version": 2,
		})
		withdrawOK = cw == http.StatusOK
	}()
	go func() {
		defer wg.Done()
		ok, _, _ := st.ClaimDecision(ctx, out1.ID, sessKey, time.Now().UTC())
		claimOK = ok
	}()
	wg.Wait()
	if withdrawOK == claimOK {
		t.Fatalf("atomic race violated: withdrawOK=%v claimOK=%v (must have exactly one winner)", withdrawOK, claimOK)
	}
	if withdrawOK {
		if ok, _ := st.MarkDelivered(ctx, out1.ID, sessKey, "turn-x", time.Now().UTC()); ok {
			t.Fatalf("withdrawn message must never be marked delivered")
		}
	}

	// 4. 在线旧端（无 CapMessageClaim）时队列自动降级只读，撤回返回 409
	_, b3 := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(sessKey)+"/reply", map[string]any{
		"comment":           "旧端只读测试消息",
		"client_request_id": "req-legacy-1",
	})
	var out3 struct{ ID string `json:"id"` }
	_ = json.Unmarshal(b3, &out3)
	h.mu.Lock()
	h.conns[devID] = &deviceConn{dev: store.Device{ID: devID}, helloSeen: true, caps: map[string]bool{}}
	h.mu.Unlock()
	if cw, bw := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(sessKey)+"/messages/"+out3.ID+"/withdraw", map[string]any{
		"expected_version": 1,
	}); cw != http.StatusConflict {
		t.Fatalf("legacy online daemon without CapMessageClaim must reject withdraw with 409, got %d: %s", cw, bw)
	}

	// 5. R-904 × R-905 融合：压缩运行中时 delivery_cap 返回 compact_paused，网页消息返 queued 且附压缩原因、不可误撤回
	nowCmp := time.Now().UTC()
	agyKey := "agy:sess-ws-compact"
	if err := st.SaveSession(ctx, store.Session{
		Key: agyKey, Tool: protocol.ToolAgy, SessionID: "sess-ws-compact", DeviceID: devID, ProjectID: "",
		Name: "atlas-主调度", Role: "pm",
		State: store.StateRunning, StartedAt: nowCmp, LastActiveAt: nowCmp, StateSince: nowCmp,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `UPDATE sessions SET auto_started = 1, launch_mode = ? WHERE key = ?`, protocol.LaunchACP, agyKey); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.conns[devID] = &deviceConn{
		dev:       store.Device{ID: devID},
		helloSeen: true,
		out:       make(chan protocol.Envelope, 8),
		caps:      map[string]bool{protocol.CapMessageClaim: true, protocol.CapAgyCompact: true},
	}
	h.mu.Unlock()
	if _, err := st.CreateCompactRequest(ctx, store.CompactRequest{
		RequestID: "cmp-ws-1", SessionKey: agyKey, DeviceID: devID, ProjectID: "",
		Status: protocol.CompactRunning, Source: "agent", CreatedAt: nowCmp, UpdatedAt: nowCmp,
	}); err != nil {
		t.Fatal(err)
	}
	agySess, err := st.GetSession(ctx, agyKey)
	if err != nil {
		t.Fatal(err)
	}
	capDuringCompact := h.deliveryCapFor(ctx, agySess, nowCmp)
	if capDuringCompact.Mode != "compact_paused" || capDuringCompact.CanCancelTurn {
		t.Fatalf("expected compact_paused with CanCancelTurn=false during compact, got %+v", capDuringCompact)
	}
	codeCmp, bodyCmp := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(agyKey)+"/reply", map[string]any{
		"comment":           "压缩中发来的消息",
		"client_request_id": "req-cmp-1",
	})
	if codeCmp != http.StatusOK {
		t.Fatalf("reply during compact failed: %d %s", codeCmp, bodyCmp)
	}
	var cmpReply struct {
		ID       string      `json:"id"`
		Delivery WebDelivery `json:"delivery"`
	}
	_ = json.Unmarshal(bodyCmp, &cmpReply)
	if cmpReply.Delivery.Status != "queued" || !strings.Contains(cmpReply.Delivery.Reason, "压缩") || cmpReply.Delivery.Mutable {
		t.Fatalf("expected queued+compact reason+readonly after daemon defer dispatch, got %+v", cmpReply.Delivery)
	}

	// 6. 离线设备与等待用户回复区分：设备未连时 label 明确写出「设备离线」且绝不承诺上线后自动送达
	h.mu.Lock()
	delete(h.conns, devID)
	h.mu.Unlock()
	capOff := h.deliveryCapFor(ctx, agySess, nowCmp)
	if capOff.Mode != "offline_queue" || !strings.Contains(capOff.Label, "设备离线") || strings.Contains(capOff.Label, "上线后送达") {
		t.Fatalf("expected offline_queue with honest device offline label, got %+v", capOff)
	}
}

// TestWorkspaceOfflineAndDeliveryConsistency 验证 R-905 §10 核心状态一致性：
// 1. 离线设备上的 Claude（未待命/曾待命）、桌面 Codex、Rex Codex、托管 agy ACP，
//    deliveryCapFor 与 webDeliveryFor 复用同一判定，原因完全一致且不承诺「上线后送达」；
// 2. 明确区分设备离线、宿主未待命、需要接任、压缩暂停四类情形；
// 3. 恢复与迟到事件绝不倒退已确认投递（delivered / dispatched / claimed）。
func TestWorkspaceOfflineAndDeliveryConsistency(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	offD, err := st.CreateDevice(ctx, "dev-off-1", "tok-off-1")
	if err != nil {
		t.Fatal(err)
	}
	onD, err := st.CreateDevice(ctx, "dev-on-1", "tok-on-1")
	if err != nil {
		t.Fatal(err)
	}
	offDev, onDev := offD.ID, onD.ID
	h.mu.Lock()
	h.conns[onDev] = &deviceConn{
		dev:       store.Device{ID: onDev},
		helloSeen: true,
		out:       make(chan protocol.Envelope, 8),
		caps:      map[string]bool{protocol.CapMessageClaim: true, protocol.CapCodexQueue: true, protocol.CapAgyCompact: true},
	}
	h.mu.Unlock()

	parkedUntil := now.Add(30 * time.Minute)
	offAt := now.Add(-10 * time.Minute)
	pendingAct := store.Act{ID: "msg-1", Status: store.DecAnswered, Web: true, Version: 1, ClientReqID: "creq-1"}

	// 1. 四类工具在离线设备上的顶栏/输入区能力与气泡原因完全一致，且不承诺上线后自动送达
	offlineCases := []struct {
		name string
		sess store.Session
	}{
		{
			name: "claude-unparked-offline",
			sess: store.Session{Key: "claude:off-1", Tool: protocol.ToolClaude, DeviceID: offDev, State: store.StateWaitReply, Parked: false},
		},
		{
			name: "claude-parked-offline",
			sess: store.Session{Key: "claude:off-2", Tool: protocol.ToolClaude, DeviceID: offDev, State: store.StateParked, Parked: true, ParkedUntil: &parkedUntil},
		},
		{
			name: "desktop-codex-offline",
			sess: store.Session{Key: "codex:off-desktop", Tool: protocol.ToolCodex, DeviceID: offDev, State: store.StateIdle},
		},
		{
			name: "rex-codex-offline",
			sess: store.Session{Key: "codex:11111111-2222-4333-8444-555555555555", SessionID: "11111111-2222-4333-8444-555555555555", Tool: protocol.ToolCodex, DeviceID: offDev, AutoStarted: true, LaunchMode: protocol.LaunchRex, State: store.StateIdle},
		},
		{
			name: "agy-acp-offline",
			sess: store.Session{Key: "agy:off-acp", Tool: protocol.ToolAgy, DeviceID: offDev, AutoStarted: true, LaunchMode: protocol.LaunchACP, State: store.StateIdle},
		},
	}

	for _, tc := range offlineCases {
		t.Run(tc.name, func(t *testing.T) {
			capInfo := h.deliveryCapFor(ctx, tc.sess, now)
			dl := h.webDeliveryFor(ctx, pendingAct, tc.sess, false, false)
			if capInfo.Mode != "offline_queue" || !capInfo.CanSend || capInfo.CanWakeNow {
				t.Fatalf("unexpected cap: %+v", capInfo)
			}
			if dl.Status != "offline" || dl.Stage != "saved" || !dl.Mutable {
				t.Fatalf("unexpected webDelivery: %+v", dl)
			}
			if capInfo.Reason != dl.Reason {
				t.Fatalf("composer cap reason and bubble delivery reason diverged:\n  cap=%q\n  dl =%q", capInfo.Reason, dl.Reason)
			}
			for _, bad := range []string{"上线后送达", "上线后再送达", "自动送达"} {
				if strings.Contains(capInfo.Label, bad) || strings.Contains(capInfo.Reason, bad) || strings.Contains(dl.Reason, bad) {
					t.Fatalf("offline delivery must not promise %q: label=%q reason=%q", bad, capInfo.Label, capInfo.Reason)
				}
			}
		})
	}

	// 2. 在线但宿主未待命 vs 需要接任 明确区分
	onlineUnparkedClaude := store.Session{Key: "claude:on-idle", Tool: protocol.ToolClaude, DeviceID: onDev, State: store.StateIdle}
	capIdle := h.deliveryCapFor(ctx, onlineUnparkedClaude, now)
	dlIdle := h.webDeliveryFor(ctx, pendingAct, onlineUnparkedClaude, false, false)
	if capIdle.Mode != "next_turn_only" || dlIdle.Status != "queued" || dlIdle.Stage != "saved" || capIdle.Reason != dlIdle.Reason {
		t.Fatalf("online unparked claude mismatch: cap=%+v dl=%+v", capIdle, dlIdle)
	}

	pmTakeover := store.Session{Key: "claude:pm-off", Tool: protocol.ToolClaude, DeviceID: onDev, Role: "pm", State: store.StateIdle, OfflineAt: &offAt}
	capTake := h.deliveryCapFor(ctx, pmTakeover, now)
	dlTake := h.webDeliveryFor(ctx, pendingAct, pmTakeover, false, false)
	if capTake.Mode != "offline_queue" || !strings.Contains(capTake.Label, "接任") || dlTake.Command == "" || capTake.Reason != dlTake.Reason {
		t.Fatalf("takeover distinction mismatch: cap=%+v dl=%+v", capTake, dlTake)
	}

	// 3. 恢复与断连绝不倒退已确认投递（delivered / dispatched / claimed）
	deliveredAct := store.Act{ID: "msg-deliv", Status: store.DecDelivered, Web: true, Version: 2}
	dlAfterOffline := h.webDeliveryFor(ctx, deliveredAct, offlineCases[0].sess, false, false)
	if dlAfterOffline.Status != "delivered" || dlAfterOffline.Stage != "replied" {
		t.Fatalf("confirmed delivered must never downgrade when device goes offline: %+v", dlAfterOffline)
	}
	dispatchedAct := store.Act{ID: "msg-disp", Status: store.DecAnswered, DeliveryStage: "dispatched", Web: true, Version: 2}
	dlDispOffline := h.webDeliveryFor(ctx, dispatchedAct, offlineCases[4].sess, false, false)
	if dlDispOffline.Stage != "dispatched" || dlDispOffline.Mutable {
		t.Fatalf("dispatched stage must not downgrade to saved when device goes offline: %+v", dlDispOffline)
	}
	claimedAt := now.Add(-1 * time.Minute)
	claimedAct := store.Act{ID: "msg-claim", Status: store.DecAnswered, ClaimedAt: &claimedAt, DeliveryStage: "claimed", Web: true, Version: 2}
	dlClaimOffline := h.webDeliveryFor(ctx, claimedAct, offlineCases[0].sess, false, false)
	if dlClaimOffline.Stage != "claimed" || dlClaimOffline.Mutable {
		t.Fatalf("claimed stage must not downgrade to saved when device goes offline: %+v", dlClaimOffline)
	}
}

func TestSessionCustomNameFirstPromptAndWebRename(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "rename.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(h.Handler(nil))
	defer srv.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	reqJSON := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}
	if code, body := reqJSON(http.MethodPost, "/api/auth/setup", map[string]string{"password": "secret123"}); code != http.StatusOK {
		t.Fatalf("auth setup failed: %d %s", code, body)
	}

	dev, err := st.CreateDevice(ctx, "dev-name", HashToken("tok-name"))
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/tmp/kitestring", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 首条真实提问记入 first_prompt，后续轮次覆盖 last_prompt 但不覆盖 first_prompt
	t0 := time.Now().UTC().Add(-10 * time.Minute)
	s0 := applyEvent(nil, dev.ID, projID, protocol.Event{
		ID: "e1", Time: t0, Tool: protocol.ToolAgy, SessionID: "s-rename",
		Name: "UserPromptSubmit", Prompt: "/goal 重构纸鸢会话工作区表格与主题色", Cwd: "/tmp/kitestring",
	})
	if err := st.SaveSession(ctx, s0); err != nil {
		t.Fatal(err)
	}
	h.ensureName(ctx, s0)

	s1 := applyEvent(&s0, dev.ID, projID, protocol.Event{
		ID: "e2", Time: t0.Add(2 * time.Minute), Tool: protocol.ToolAgy, SessionID: "s-rename",
		Name: "UserPromptSubmit", Prompt: "继续", Cwd: "/tmp/kitestring",
	})
	if err := st.SaveSession(ctx, s1); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetSession(ctx, s0.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "kitestring-agy" || got.NameCustom {
		t.Fatalf("ensureName should set auto handle kitestring-agy with name_custom=false, got name=%q custom=%v", got.Name, got.NameCustom)
	}
	if got.FirstPrompt != "/goal 重构纸鸢会话工作区表格与主题色" || got.LastPrompt != "继续" {
		t.Fatalf("first_prompt should persist across turns: first=%q last=%q", got.FirstPrompt, got.LastPrompt)
	}

	// 2. 网页端重命名：设置自定义名且 name_custom=true，并保留冲突建议与校验
	if code, body := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(s0.Key)+"/name", map[string]any{"name": "工作区视觉重构"}); code != http.StatusOK {
		t.Fatalf("web rename failed: %d %s", code, body)
	}
	got, _ = st.GetSession(ctx, s0.Key)
	if got.Name != "工作区视觉重构" || !got.NameCustom {
		t.Fatalf("expected custom name after web rename, got name=%q custom=%v", got.Name, got.NameCustom)
	}

	// 3. 网页端「恢复自动标题」：重置 name_custom=false 并恢复默认寻址代号
	if code, body := reqJSON(http.MethodPost, "/api/sessions/"+url.PathEscape(s0.Key)+"/name", map[string]any{"reset": true}); code != http.StatusOK {
		t.Fatalf("web reset name failed: %d %s", code, body)
	}
	got, _ = st.GetSession(ctx, s0.Key)
	if got.Name != "kitestring-agy" || got.NameCustom {
		t.Fatalf("expected reset to restore kitestring-agy with name_custom=false, got name=%q custom=%v", got.Name, got.NameCustom)
	}

	// 4. 超过 200 字的长用户消息完整入库不被硬截断（PromptMax = 8000）
	longPrompt := strings.Repeat("这是一段较长的用户需求说明用于验证不被硬截断。", 18) // > 360 字
	if err := h.ingest(ctx, dev, protocol.Event{
		ID: "ev-long-prompt", Time: t0.Add(4 * time.Minute), Tool: protocol.ToolAgy, SessionID: "s-rename",
		Name: "UserPromptSubmit", Prompt: longPrompt, Cwd: "/tmp/kitestring",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetSession(ctx, s0.Key)
	if got.LastPrompt != longPrompt {
		t.Fatalf("long prompt truncated unexpectedly: got len=%d want len=%d", len([]rune(got.LastPrompt)), len([]rune(longPrompt)))
	}
}
