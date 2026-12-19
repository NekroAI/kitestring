package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

func drainCodexQueueResults(d *Daemon, within time.Duration) []protocol.CodexQueueWakeResult {
	var out []protocol.CodexQueueWakeResult
	deadline := time.After(within)
	for {
		select {
		case e := <-d.direct:
			if e.Type == protocol.MsgCodexQueueResult && e.CodexQueueResult != nil {
				out = append(out, *e.CodexQueueResult)
			}
		case <-deadline:
			return out
		}
	}
}

func waitCodexQueueResult(t *testing.T, d *Daemon, status string, within time.Duration) protocol.CodexQueueWakeResult {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case e := <-d.direct:
			if e.Type == protocol.MsgCodexQueueResult && e.CodexQueueResult != nil && e.CodexQueueResult.Status == status {
				return *e.CodexQueueResult
			}
		case <-deadline:
			t.Fatalf("timed out waiting for MsgCodexQueueResult status=%q", status)
		}
	}
}

func postCodexHook(t *testing.T, d *Daemon, event, sid, cwd, prompt, turnID string, env map[string]string) protocol.HookResponse {
	t.Helper()
	payload := map[string]any{
		"hook_event_name": event,
		"session_id":      sid,
		"cwd":             cwd,
	}
	if prompt != "" {
		payload["prompt"] = prompt
	}
	if turnID != "" {
		payload["turn_id"] = turnID
	}
	if env == nil {
		env = map[string]string{}
	}
	b, _ := json.Marshal(protocol.HookRequest{Tool: protocol.ToolCodex, Event: event, Payload: payload, Env: env})
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest("POST", "/hook", bytes.NewReader(b)))
	var resp protocol.HookResponse
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	}
	return resp
}

func bindRexCodexForTest(t *testing.T, d *Daemon, f *fakeRexHost, ws, sid, inst string) string {
	t.Helper()
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	res := d.handleStartSession(protocol.StartSessionReq{
		ReqID: "rex-" + sid, Tool: protocol.ToolCodex, Launch: protocol.LaunchRex,
		Role: "dev", ProjectID: "p1", Cwd: ws, Prompt: "initial task",
	})
	if !res.OK || res.LaunchID == "" {
		t.Fatalf("start rex codex failed: %+v", res)
	}
	blockID := "block:b"
	d.rex.mu.Lock()
	if l := d.rex.state.Launches[res.LaunchID]; l != nil && l.BlockID != "" {
		blockID = l.BlockID
	}
	d.rex.mu.Unlock()
	env := map[string]string{relay.LaunchIDEnv: res.LaunchID, "REX_BLOCK": blockID}
	b, _ := json.Marshal(protocol.HookRequest{
		Tool: protocol.ToolCodex, Event: "SessionStart",
		Payload: map[string]any{"hook_event_name": "SessionStart", "session_id": sid, "cwd": ws, "source": "startup"},
		Env:     env,
	})
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest("POST", "/hook", bytes.NewReader(b)))
	if bound := drainBound(t, d, 2*time.Second); bound == nil || bound.SessionKey != key {
		t.Fatalf("expected rex codex bind for %s, got %+v", key, bound)
	}
	if inst != "" {
		d.rex.mu.Lock()
		if l := d.rex.state.Launches[res.LaunchID]; l != nil {
			l.Instance = inst
			_ = d.rex.saveLocked()
		}
		d.rex.mu.Unlock()
	}
	return key
}

func TestCodexQueue_EligibleStopAllowedAndRoleNoteAndSingleInjection(t *testing.T) {
	d, f, ws := setupRexDaemon(t)
	d.SetClaimDecisionForTest(func(_ context.Context, dec protocol.Decision, _, _, _ string) (protocol.Decision, bool, string, error) {
		return dec, true, "claimed", nil
	})
	d.procAliveFn = func(int, string) bool { return true }
	sid := "01a28738-1636-7892-ac81-e8e40814c937"
	key := bindRexCodexForTest(t, d, f, ws, sid, "4242@Fri Dec 18 11:00:00 2026")

	var mu sync.Mutex
	var calls []string
	var lastMsg string
	d.SetCodexQueueForTest(func(_ context.Context, bin, cwd, threadUUID, message string) (relay.CodexQueueOut, error) {
		mu.Lock()
		calls = append(calls, threadUUID)
		lastMsg = message
		mu.Unlock()
		return relay.CodexQueueOut{QueueID: "q-different-from-turn", ThreadID: threadUUID}, nil
	}, boolPtr(true), 2*time.Second)

	// Hub marks session as dev + eligible for codex queue.
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgRoles, Roles: map[string]string{key: "dev"}})
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgCodexQueueEligible, CodexQueueEligible: map[string]bool{key: true}})

	// 1. Stop hook is NOT blocked for eligible Rex Codex (no forced ks wait loop).
	stopResp := postCodexHook(t, d, "Stop", sid, ws, "", "t-1", nil)
	if stopResp.Block != "" {
		t.Fatalf("eligible Rex Codex Stop must not be blocked: %+v", stopResp)
	}

	// 2. Role prompt on compact/resume includes codexQueueRoleNote.
	b, _ := json.Marshal(protocol.HookRequest{
		Tool: protocol.ToolCodex, Event: "SessionStart",
		Payload: map[string]any{"hook_event_name": "SessionStart", "session_id": sid, "cwd": ws, "source": "compact"},
	})
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest("POST", "/hook", bytes.NewReader(b)))
	var compactResp protocol.HookResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &compactResp)
	if !strings.Contains(compactResp.Context, "无需为了常驻而在前台反复运行 ks wait") {
		t.Fatalf("expected codexQueueRoleNote on compact, got: %q", compactResp.Context)
	}

	// 3. Push sensitive web message to daemon cache and trigger MsgCodexQueueWake.
	secretBody := "敏感内容-TOKEN-999-请修改密码逻辑"
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{{
			ID: "dec-1", Code: "D-101", Kind: "note", SessionKey: key, Question: "工作台消息", Answer: secretBody,
		}},
	})
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{
		WakeID: "wake-test-0001", SessionKey: key, SessionID: sid, DecisionIDs: []string{"dec-1"},
	})
	resQueued := waitCodexQueueResult(t, d, protocol.CodexWakeQueued, time.Second)
	if resQueued.WakeID != "wake-test-0001" || resQueued.QueueID != "q-different-from-turn" {
		t.Fatalf("unexpected queued result: %+v", resQueued)
	}

	// 4. Non-sensitive marker ONLY in codex queue --message (zero sensitive body!).
	mu.Lock()
	queuedMarker := lastMsg
	callCount := len(calls)
	mu.Unlock()
	if callCount != 1 {
		t.Fatalf("expected 1 codex queue call, got %d", callCount)
	}
	if strings.Contains(queuedMarker, secretBody) || strings.Contains(queuedMarker, "TOKEN-999") {
		t.Fatalf("sensitive message body leaked into codex queue --message: %q", queuedMarker)
	}
	if tok, ok := protocol.ExtractCodexQueueWakeToken(queuedMarker); !ok || tok != "wake-test-0001" {
		t.Fatalf("expected wake-test-0001 marker in queued message, got (%q, %v) from %q", tok, ok, queuedMarker)
	}

	// 5. Idempotent WakeID & concurrent dedupe: re-sending wake-test-0001 or another wake-test-0002 while active must NOT run codex queue again.
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "wake-test-0001", SessionKey: key, SessionID: sid, DecisionIDs: []string{"dec-1"}})
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "wake-test-0002", SessionKey: key, SessionID: sid, DecisionIDs: []string{"dec-2"}})
	mu.Lock()
	if len(calls) != 1 {
		t.Fatalf("expected no duplicate codex queue calls, got %d", len(calls))
	}
	mu.Unlock()
	_ = drainCodexQueueResults(d, 50*time.Millisecond)

	// 6. Matching UserPromptSubmit confirms wake, cleans prompt echo, injects message ONCE.
	submitResp := postCodexHook(t, d, "UserPromptSubmit", sid, ws, queuedMarker, "turn-real-99", nil)
	resConf := waitCodexQueueResult(t, d, protocol.CodexWakeConfirmed, time.Second)
	if resConf.WakeID != "wake-test-0001" || resConf.TurnID != "turn-real-99" {
		t.Fatalf("unexpected confirmed result: %+v", resConf)
	}
	if !strings.Contains(submitResp.Context, secretBody) {
		t.Fatalf("expected matched UserPromptSubmit to inject real message body once, got: %+v", submitResp)
	}
	if strings.Count(submitResp.Context, secretBody) != 1 {
		t.Fatalf("expected single injection, got count=%d in %q", strings.Count(submitResp.Context, secretBody), submitResp.Context)
	}

	// 7. Subsequent UserPromptSubmit in same session MUST NOT double-inject dec-1!
	submit2 := postCodexHook(t, d, "UserPromptSubmit", sid, ws, "用户继续发问", "turn-100", nil)
	if strings.Contains(submit2.Context, secretBody) {
		t.Fatalf("double injection detected on second UserPromptSubmit: %q", submit2.Context)
	}

	// 8. Verify queued outbox event cleaned the prompt echo (Prompt="", Source=auto, Wake=kite).
	events, _, err := d.q.pending(50)
	if err != nil {
		t.Fatal(err)
	}
	var matchedEv *protocol.Event
	for i := range events {
		if events[i].Name == "UserPromptSubmit" && events[i].TurnID == "turn-real-99" {
			matchedEv = &events[i]
		}
	}
	if matchedEv == nil {
		t.Fatal("missing matched UserPromptSubmit event in outbox")
	}
	if matchedEv.Prompt != "" || matchedEv.Source != protocol.SourceAuto || matchedEv.Wake != protocol.WakeKite {
		t.Fatalf("wake prompt echo was not cleaned: %+v", matchedEv)
	}
}

func TestCodexQueue_UserInterjectionAndCrossSessionSpoofAndOutOfOrder(t *testing.T) {
	d, f, ws := setupRexDaemon(t)
	d.SetClaimDecisionForTest(func(_ context.Context, dec protocol.Decision, _, _, _ string) (protocol.Decision, bool, string, error) {
		return dec, true, "claimed", nil
	})
	d.procAliveFn = func(int, string) bool { return true }
	sidA := "11111111-1111-4111-8111-111111111111"
	sidB := "22222222-2222-4222-8222-222222222222"
	wsB := t.TempDir()
	keyA := bindRexCodexForTest(t, d, f, ws, sidA, "1001@Fri Dec 18 11:00:00 2026")
	_ = bindRexCodexForTest(t, d, f, wsB, sidB, "1002@Fri Dec 18 11:00:00 2026")

	calls := 0
	var lastMarker string
	d.SetCodexQueueForTest(func(_ context.Context, bin, cwd, threadUUID, message string) (relay.CodexQueueOut, error) {
		calls++
		lastMarker = message
		return relay.CodexQueueOut{QueueID: "q-1", ThreadID: threadUUID}, nil
	}, boolPtr(true), 2*time.Second)
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgCodexQueueEligible, CodexQueueEligible: map[string]bool{keyA: true}})
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{{
			ID: "dec-a", Code: "D-201", Kind: "note", SessionKey: keyA, Question: "工作台消息", Answer: "请只给会话 A 的消息",
		}},
	})

	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "wake-test-aaaa", SessionKey: keyA, SessionID: sidA, DecisionIDs: []string{"dec-a"}})
	waitCodexQueueResult(t, d, protocol.CodexWakeQueued, time.Second)

	// 1. Cross-session spoof: session B submits wake-test-aaaa's marker -> MUST NOT confirm wake-test-aaaa or steal dec-a!
	spoofResp := postCodexHook(t, d, "UserPromptSubmit", sidB, wsB, lastMarker, "turn-b", nil)
	if strings.Contains(spoofResp.Context, "请只给会话 A 的消息") {
		t.Fatalf("cross-session leak to session B: %q", spoofResp.Context)
	}
	if rec, ok := d.q.codexQueueWakeGet("wake-test-aaaa"); !ok || rec.Status != protocol.CodexWakeQueued {
		t.Fatalf("wake-test-aaaa must remain queued after cross-session spoof, got %+v", rec)
	}

	// 2. Human manually interjects in session A BEFORE queued prompt fires:
	//    - Must NOT confirm wake-test-aaaa
	//    - Must NOT steal dec-a into manual turn (reserved for queued turn)
	//    - Must NOT re-run codex queue
	manualResp := postCodexHook(t, d, "UserPromptSubmit", sidA, ws, "顺便问一句别的", "turn-manual", nil)
	if strings.Contains(manualResp.Context, "请只给会话 A 的消息") {
		t.Fatalf("manual interjection stole queued message before matched turn: %q", manualResp.Context)
	}
	if rec, ok := d.q.codexQueueWakeGet("wake-test-aaaa"); !ok || rec.Status != protocol.CodexWakeQueued {
		t.Fatalf("manual interjection must not confirm wake-test-aaaa: %+v", rec)
	}

	// 3. Manual turn stops -> extends wake-test-aaaa expiry, then Codex dequeues the marker and fires matching UserPromptSubmit!
	postCodexHook(t, d, "Stop", sidA, ws, "", "turn-manual", nil)
	matchResp := postCodexHook(t, d, "UserPromptSubmit", sidA, ws, lastMarker, "turn-queued-a", nil)
	resConf := waitCodexQueueResult(t, d, protocol.CodexWakeConfirmed, time.Second)
	if resConf.WakeID != "wake-test-aaaa" || resConf.TurnID != "turn-queued-a" {
		t.Fatalf("expected wake-test-aaaa confirmed on turn-queued-a, got %+v", resConf)
	}
	if !strings.Contains(matchResp.Context, "请只给会话 A 的消息") {
		t.Fatalf("expected dec-a injected on matched turn after manual interjection, got %+v", matchResp)
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 codex queue invocation, got %d", calls)
	}

	// 4. Out-of-order: UserPromptSubmit arrives BEFORE codex queue command returns!
	blockCh := make(chan struct{})
	startedCh := make(chan string, 1)
	d.SetCodexQueueForTest(func(_ context.Context, bin, cwd, threadUUID, message string) (relay.CodexQueueOut, error) {
		startedCh <- message
		<-blockCh
		return relay.CodexQueueOut{QueueID: "q-late", ThreadID: threadUUID}, nil
	}, boolPtr(true), 2*time.Second)
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{{
			ID: "dec-oo", Code: "D-202", Kind: "note", SessionKey: keyA, Question: "工作台消息", Answer: "乱序到达测试",
		}},
	})
	postCodexHook(t, d, "Stop", sidA, ws, "", "turn-queued-a", nil)
	doneWake := make(chan struct{})
	go func() {
		defer close(doneWake)
		d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "wake-test-oooo", SessionKey: keyA, SessionID: sidA, DecisionIDs: []string{"dec-oo"}})
	}()
	ooMarker := <-startedCh
	// Matching UserPromptSubmit fires while codex queue CLI is STILL running!
	postCodexHook(t, d, "UserPromptSubmit", sidA, ws, ooMarker, "turn-oo", nil)
	resOO := waitCodexQueueResult(t, d, protocol.CodexWakeConfirmed, time.Second)
	if resOO.WakeID != "wake-test-oooo" || resOO.TurnID != "turn-oo" {
		t.Fatalf("out-of-order confirm failed: %+v", resOO)
	}
	close(blockCh)
	<-doneWake
	// Monotonic check: late CLI return must NOT overwrite confirmed status back to queued!
	recOO, ok := d.q.codexQueueWakeGet("wake-test-oooo")
	if !ok || recOO.Status != protocol.CodexWakeConfirmed {
		t.Fatalf("late CLI return overwrote confirmed wake: %+v", recOO)
	}
}

func TestCodexQueue_FailUncertainExpiryRestartAndGuards(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	d := makeTestDaemon(t, home)
	f := &fakeRexHost{}
	d.SetRexForTest(f.cli, func(tool string) (string, error) { return "/fake/bin/" + tool, nil }, nil, nil)
	oldInit := rexInitWait
	rexInitWait = 50 * time.Millisecond
	t.Cleanup(func() { rexInitWait = oldInit })

	alive := true
	d.procAliveFn = func(int, string) bool { return alive }
	sid := "33333333-3333-4333-8333-333333333333"
	key := bindRexCodexForTest(t, d, f, ws, sid, "3003@Fri Dec 18 11:00:00 2026")
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgCodexQueueEligible, CodexQueueEligible: map[string]bool{key: true}})

	// 1. Definite failure -> reports failed, releases pending message for normal hook fallback.
	d.SetCodexQueueForTest(func(context.Context, string, string, string, string) (relay.CodexQueueOut, error) {
		return relay.CodexQueueOut{}, errors.New("thread unavailable")
	}, boolPtr(true), 2*time.Second)
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-fail", SessionKey: key, SessionID: sid})
	rFail := waitCodexQueueResult(t, d, protocol.CodexWakeFailed, time.Second)
	if !strings.Contains(rFail.Reason, "thread unavailable") {
		t.Fatalf("expected failure reason, got %+v", rFail)
	}

	// 2. Uncertain error (response lost/timeout) -> stays queued (never auto-retried), then expires cleanly.
	calls := 0
	d.SetCodexQueueForTest(func(context.Context, string, string, string, string) (relay.CodexQueueOut, error) {
		calls++
		return relay.CodexQueueOut{Uncertain: true}, errors.New("timeout waiting for response")
	}, boolPtr(true), 60*time.Millisecond)
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-uncertain", SessionKey: key, SessionID: sid})
	rUnc := waitCodexQueueResult(t, d, protocol.CodexWakeQueued, time.Second)
	if rUnc.WakeID != "w-uncertain" {
		t.Fatalf("expected queued on uncertain response, got %+v", rUnc)
	}
	// Duplicate wake while uncertain is still active must NOT invoke codex queue a second time!
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-uncertain-2", SessionKey: key, SessionID: sid})
	if calls != 1 {
		t.Fatalf("must not retry on uncertain response, calls=%d", calls)
	}
	time.Sleep(80 * time.Millisecond)
	expired := d.q.codexQueueWakeExpireDue(time.Now().UTC(), nil)
	if len(expired) != 1 || expired[0].WakeID != "w-uncertain" || expired[0].Status != protocol.CodexWakeExpired {
		t.Fatalf("expected w-uncertain to expire, got %+v", expired)
	}

	// 3. Waiting approval / busy / exited / non-UUID / non-Rex guards.
	d.SetCodexQueueForTest(func(context.Context, string, string, string, string) (relay.CodexQueueOut, error) {
		t.Error("runner must not be called when guarded")
		return relay.CodexQueueOut{}, nil
	}, boolPtr(true), 2*time.Second)

	// Non-UUID rejected.
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-name", SessionKey: "codex:same-name", SessionID: "same-name"})
	waitCodexQueueResult(t, d, protocol.CodexWakeFailed, time.Second)

	// Unbound / manually opened Codex rejected.
	manualUUID := "44444444-4444-4444-8444-444444444444"
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-manual", SessionKey: "codex:" + manualUUID, SessionID: manualUUID})
	waitCodexQueueResult(t, d, protocol.CodexWakeFailed, time.Second)

	// Waiting approval rejected as busy.
	postCodexHook(t, d, "PermissionRequest", sid, ws, "", "", nil)
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-perm-0001", SessionKey: key, SessionID: sid})
	rPerm := waitCodexQueueResult(t, d, protocol.CodexWakeBusy, time.Second)
	if !strings.Contains(rPerm.Reason, "权限确认") {
		t.Fatalf("expected approval wait reason, got %+v", rPerm)
	}
	postCodexHook(t, d, "Stop", sid, ws, "", "", nil)

	// Exited Rex Codex process rejected.
	alive = false
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-exited", SessionKey: key, SessionID: sid})
	rDead := waitCodexQueueResult(t, d, protocol.CodexWakeFailed, time.Second)
	if !strings.Contains(rDead.Reason, "已退出") {
		t.Fatalf("expected exited reason, got %+v", rDead)
	}
	alive = true

	// 4. Daemon restart persistence: queued wake survives restart and confirms on matching UserPromptSubmit, then ack stops resend.
	var restartMarker string
	d.SetCodexQueueForTest(func(_ context.Context, _, _, threadUUID, message string) (relay.CodexQueueOut, error) {
		restartMarker = message
		return relay.CodexQueueOut{QueueID: "q-rst", ThreadID: threadUUID}, nil
	}, boolPtr(true), 5*time.Second)
	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-restart", SessionKey: key, SessionID: sid})
	waitCodexQueueResult(t, d, protocol.CodexWakeQueued, time.Second)
	_ = d.Close()

	d2 := makeTestDaemon(t, home)
	d2.SetRexForTest(f.cli, func(tool string) (string, error) { return "/fake/bin/" + tool, nil }, nil, nil)
	d2.procAliveFn = func(int, string) bool { return true }
	d2.SetCodexQueueForTest(nil, boolPtr(true), 5*time.Second)

	// Unacked result replayed on reconnect.
	d2.resendCodexQueueResults()
	waitCodexQueueResult(t, d2, protocol.CodexWakeQueued, time.Second)

	// Matching UserPromptSubmit arrives after restart -> confirms persisted wake!
	postCodexHook(t, d2, "UserPromptSubmit", sid, ws, restartMarker, "turn-after-restart", nil)
	rConf := waitCodexQueueResult(t, d2, protocol.CodexWakeConfirmed, time.Second)
	if rConf.WakeID != "w-restart" || rConf.TurnID != "turn-after-restart" {
		t.Fatalf("restart confirm failed: %+v", rConf)
	}

	// Delayed legacy ACK matching the earlier queued send must NOT mark confirmed as acked (S7).
	d2.handleHubMsg(protocol.Envelope{Type: protocol.MsgCodexQueueAck, Ack: []string{"w-restart"}})
	if unacked := d2.q.codexQueueWakeUnacked(); len(unacked) == 0 {
		t.Fatal("stale bare ack for queued must not suppress pending confirmed result")
	}

	// Status-qualified Ack stops replay for w-restart (while unacked earlier results remain replayable until acked).
	d2.handleHubMsg(protocol.Envelope{Type: protocol.MsgCodexQueueAck, Ack: []string{"w-restart:confirmed", "w-fail:failed", "w-uncertain:expired"}})
	d2.resendCodexQueueResults()
	if extra := drainCodexQueueResults(d2, 50*time.Millisecond); len(extra) != 0 {
		t.Fatalf("unexpected resend after ack: %+v", extra)
	}
}

func TestCodexQueue_CancelZombieWaitOnStopAndPreserveForegroundWait(t *testing.T) {
	d, f, ws := setupRexDaemon(t)
	d.procAliveFn = func(int, string) bool { return true }
	sid := "55555555-5555-4555-8555-555555555555"
	key := bindRexCodexForTest(t, d, f, ws, sid, "5005@Fri Dec 18 11:00:00 2026")

	// Start a real foreground ks wait HTTP handler in background.
	waitDone := make(chan WaitResult, 1)
	go func() {
		rec := httptest.NewRecorder()
		d.handleWait(rec, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=5s", nil))
		var out WaitResult
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		waitDone <- out
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		active := d.waiting[key] != 0
		d.mu.Unlock()
		if active {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 1. While foreground ks wait is active, handleCodexQueueWake skips codex queue & preserves foreground wait.
	ranQueue := false
	d.SetCodexQueueForTest(func(context.Context, string, string, string, string) (relay.CodexQueueOut, error) {
		ranQueue = true
		return relay.CodexQueueOut{}, nil
	}, boolPtr(true), 2*time.Second)

	d.handleCodexQueueWake(protocol.CodexQueueWakeReq{WakeID: "w-fg", SessionKey: key, SessionID: sid})
	rSkip := waitCodexQueueResult(t, d, protocol.CodexWakeSkipped, time.Second)
	if ranQueue || rSkip.WakeID != "w-fg" {
		t.Fatalf("expected foreground ks wait to skip codex queue, ran=%v res=%+v", ranQueue, rSkip)
	}

	// 2. Stop arrives on Codex while that wait is lingering -> zombie wait is cancelled immediately without delivering.
	postCodexHook(t, d, "Stop", sid, ws, "", "t-stop", nil)
	select {
	case out := <-waitDone:
		if out.Reason == "delivered" {
			t.Fatalf("zombie ks wait cancelled on Codex Stop must NOT report delivered: %+v", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected Codex Stop to cancel lingering zombie ks wait")
	}
}
