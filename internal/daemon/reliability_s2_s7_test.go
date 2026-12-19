package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// TestS2_CodexExpireDueAndWaitNoDeadlock 确定性验证 S2：
// 1. codexQueueWakeExpireDue 在调用 skipSession 前关闭 rows，与持有 d.mu 的 hasFreshLocked / wasDelivered 交错绝不死锁；
// 2. 并发执行期间另一会话的投递与等待不受阻塞；
// 3. 在检查忙碌期间被延长或已确认的唤醒记录不会被条件更新误过期。
func TestS2_CodexExpireDueAndWaitNoDeadlock(t *testing.T) {
	home := t.TempDir()
	d := makeTestDaemon(t, home)
	key1 := "codex:11111111-1111-4111-8111-111111111111"
	key2 := "claude:other-session"
	now := time.Now().UTC()

	for _, w := range []codexQueueWakeRec{
		{
			WakeID: "w-expire", SessionKey: key1, SessionID: "11111111-1111-4111-8111-111111111111",
			Status: "queued", CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute), ExpiresAt: now.Add(-time.Second),
		},
		{
			WakeID: "w-extended", SessionKey: "codex:22222222-2222-4222-8222-222222222222", SessionID: "22222222-2222-4222-8222-222222222222",
			Status: "queued", CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute), ExpiresAt: now.Add(-time.Second),
		},
		{
			WakeID: "w-confirmed", SessionKey: "codex:33333333-3333-4333-8333-333333333333", SessionID: "33333333-3333-4333-8333-333333333333",
			Status: "queued", CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute), ExpiresAt: now.Add(-time.Second),
		},
	} {
		if ok, err := d.q.codexQueueWakeInsertIfAbsent(w); err != nil || !ok {
			t.Fatalf("insert %s failed: ok=%v err=%v", w.WakeID, ok, err)
		}
	}

	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{
			{ID: "d-1", SessionKey: key1, Kind: "decision", Answer: "ok"},
			{ID: "d-2", SessionKey: key2, Kind: "decision", Answer: "deliver other"},
		},
	})

	// 稳定交错屏障：skipSession 正在回调里时，另一协程持 d.mu 调用 hasFreshLocked 访问 SQLite。
	inSkip := make(chan struct{})
	proceedSkip := make(chan struct{})
	var once sync.Once
	var expired []codexQueueWakeRec
	expireDone := make(chan struct{})
	go func() {
		defer close(expireDone)
		expired = d.q.codexQueueWakeExpireDue(now, func(sk string) bool {
			if sk == key1 {
				once.Do(func() {
					close(inSkip)
					<-proceedSkip
				})
				return d.isSessionHookBusy(sk)
			}
			// 在 skipSession 窗口内并发修改另外两条记录：一条顺延，一条确认，验证 CAS 不误覆盖。
			if sk == "codex:22222222-2222-4222-8222-222222222222" {
				d.q.codexQueueWakeExtend(sk, now.Add(5*time.Minute), now.Add(30*time.Minute), now)
			}
			if sk == "codex:33333333-3333-4333-8333-333333333333" {
				_, _ = d.q.codexQueueWakeConfirm("w-confirmed", sk, "turn-race", now)
			}
			return false
		})
	}()

	<-inSkip
	waitDone := make(chan bool, 1)
	go func() {
		d.mu.Lock()
		fresh := d.hasFreshLocked(key1)
		d.mu.Unlock()
		waitDone <- fresh
	}()

	// 另一会话同时正常投递收信，不应被阻塞。
	otherText := d.injection(protocol.Event{Name: "UserPromptSubmit", Tool: protocol.ToolClaude, SessionID: "other-session", TurnID: "t-other"})
	if !strings.Contains(otherText, "deliver other") {
		t.Fatalf("parallel session delivery failed: %q", otherText)
	}

	select {
	case fresh := <-waitDone:
		if !fresh {
			t.Fatal("expected key1 to have fresh decision")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock: hasFreshLocked blocked while codexQueueWakeExpireDue ran skipSession")
	}
	close(proceedSkip)

	select {
	case <-expireDone:
	case <-time.After(2 * time.Second):
		t.Fatal("codexQueueWakeExpireDue did not finish")
	}
	if len(expired) != 1 || expired[0].WakeID != "w-expire" {
		t.Fatalf("expected only w-expire expired, got %+v", expired)
	}
	if r, ok := d.q.codexQueueWakeGet("w-extended"); !ok || r.Status != "queued" {
		t.Fatalf("extended wake must stay queued, got %+v", r)
	}
	if r, ok := d.q.codexQueueWakeGet("w-confirmed"); !ok || r.Status != protocol.CodexWakeConfirmed {
		t.Fatalf("confirmed wake must stay confirmed, got %+v", r)
	}
}

// TestS3_LiveMessagesAtomicCommitRetryAndConcurrentScan 验证 S3（daemon 侧）：
// 1. emit 失败时不推进 offset/Seen，重试与重启后可靠补发且只发一次；
// 2. 生产模式（emit==nil）在同一 SQLite 事务内原子提交 outbox 与 live_transcripts，写库失败时内存可重试；
// 3. 并发 scanPath / scanKeyNow 不重复发出同一条消息。
func TestS3_LiveMessagesAtomicCommitRetryAndConcurrentScan(t *testing.T) {
	home := t.TempDir()
	q, err := openQueue(filepath.Join(home, "daemon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()

	sid := "s3-session-1"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	path := filepath.Join(home, "rollout.jsonl")
	content := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q}}`+"\n"+
		`{"timestamp":"2026-12-18T10:00:01Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"m1","phase":"final","content":[{"type":"text","text":"可靠交付正文"}]}}}`+"\n", sid)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. 回调 emit 首次失败，重新打开采集器后仍能完整重试且只发一次。
	var failFirst atomic.Bool
	failFirst.Store(true)
	var emitted []protocol.Event
	w1, err := openLiveMessages(q.db, func(ev protocol.Event) error {
		if failFirst.Load() {
			return errors.New("simulated outbox write error")
		}
		emitted = append(emitted, ev)
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w1.track(key, protocol.ToolCodex, path, "inst-1", "SessionStart")
	if n := w1.scanPath(path); n != 0 {
		t.Fatalf("expected 0 emitted on failure, got %d", n)
	}
	w1.close()

	failFirst.Store(false)
	w2, err := openLiveMessages(q.db, func(ev protocol.Event) error {
		emitted = append(emitted, ev)
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := w2.scanPath(path); n != 1 || len(emitted) != 1 || emitted[0].Reply != "可靠交付正文" {
		t.Fatalf("expected 1 emitted after reopen retry, got n=%d emitted=%+v", n, emitted)
	}
	// 再次并发扫描绝不重复发出
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w2.scanKeyNow(key)
		}()
	}
	wg.Wait()
	if len(emitted) != 1 {
		t.Fatalf("concurrent rescan duplicated messages: %d", len(emitted))
	}
	w2.close()

	// 2. 生产模式（emit==nil）事务原子提交：注入 outbox 写失败触发器，验证失败后不推进偏移，移除触发器后原子落盘。
	q2, err := openQueue(filepath.Join(home, "daemon-tx.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q2.close()
	_, err = q2.db.Exec(`CREATE TRIGGER fail_outbox BEFORE INSERT ON outbox BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if err != nil {
		t.Fatal(err)
	}
	wTx, err := openLiveMessages(q2.db, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer wTx.close()
	wTx.track(key, protocol.ToolCodex, path, "inst-1", "SessionStart")
	if n := wTx.scanPath(path); n != 0 {
		t.Fatalf("expected 0 when outbox insert fails, got %d", n)
	}
	if _, err := q2.db.Exec(`DROP TRIGGER fail_outbox`); err != nil {
		t.Fatal(err)
	}
	if n := wTx.scanPath(path); n != 1 {
		t.Fatalf("expected atomic tx retry to commit 1 event, got %d", n)
	}
	evs, _, err := q2.pending(10)
	if err != nil || len(evs) != 1 || evs[0].Reply != "可靠交付正文" {
		t.Fatalf("expected 1 live message in outbox, got %+v err=%v", evs, err)
	}
}

// TestS4_ConsumeRecentFinalAndTurnReset 验证 S4（daemon 侧）：
// 同文「收到」按条消费且跨轮 UserPromptSubmit 重置，不吞掉第二轮或同轮第二条独立回复。
func TestS4_ConsumeRecentFinalAndTurnReset(t *testing.T) {
	home := t.TempDir()
	d := makeTestDaemon(t, home)
	sid := "s4-claude-1"
	key := protocol.SessionKey(protocol.ToolClaude, sid)

	// 模拟第 1 轮 transcript 已发出「收到」
	d.liveMsgs.mu.Lock()
	d.liveMsgs.noteRecentFinalLocked(key, "收到", time.Now())
	d.liveMsgs.mu.Unlock()

	// 第一次被拦 Stop：正好对应 transcript 那一条，被消费去重
	d.emitBlockedStopReply(protocol.Event{Tool: protocol.ToolClaude, SessionID: sid, Name: "Stop", Reply: "收到", Time: time.Now().UTC()})
	evs, _, _ := d.q.pending(20)
	if len(evs) != 0 {
		t.Fatalf("first blocked stop matching transcript final should dedup, got %d events", len(evs))
	}

	// 同轮第二条相同文本「收到」的被拦 Stop：此前记录已消费，不得再被吞
	d.emitBlockedStopReply(protocol.Event{Tool: protocol.ToolClaude, SessionID: sid, Name: "Stop", Reply: "收到", Time: time.Now().UTC()})
	evs, _, _ = d.q.pending(20)
	if len(evs) != 1 || evs[0].Reply != "收到" {
		t.Fatalf("second identical reply in same turn was swallowed: %+v", evs)
	}

	// 新一轮 UserPromptSubmit 应清空上一轮残留缓存
	d.liveMsgs.mu.Lock()
	d.liveMsgs.noteRecentFinalLocked(key, "收到", time.Now())
	d.liveMsgs.mu.Unlock()
	d.liveMsgs.noteTurnStart(key)
	d.emitBlockedStopReply(protocol.Event{Tool: protocol.ToolClaude, SessionID: sid, Name: "Stop", Reply: "收到", Time: time.Now().UTC()})
	evs, _, _ = d.q.pending(20)
	if len(evs) != 2 {
		t.Fatalf("new turn identical reply should emit independently, got %d events", len(evs))
	}
}

// TestS5_OversizeLineHalfLineRestartAndTruncation 验证 S5：
// 1. 超过 4 MiB 的工具输出行被有界内存跳过且绝不泄露原文；
// 2. 紧随其后的半行（无换行）不会丢失或被提前跳过，补全换行并重启采集器后可读；
// 3. 正常超长公开答复按 protocol.ReplyMax 截断且 ExtractBackfillMessages 同样安全跳过超长行。
func TestS5_OversizeLineHalfLineRestartAndTruncation(t *testing.T) {
	home := t.TempDir()
	q, err := openQueue(filepath.Join(home, "daemon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()

	sid := "s5-codex-1"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	path := filepath.Join(home, "rollout.jsonl")

	metaLine := fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q}}`+"\n", sid)
	oversizeToolLine := `{"type":"event_msg","payload":{"type":"tool_output","secret_blob":"` + strings.Repeat("SECRET_TOOL_", 400000) + `"}}` + "\n"
	halfPart1 := `{"timestamp":"2026-12-18T10:01:00Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"m-half","phase":"final","content":[{"type":"text","text":"半行续写`
	halfPart2 := `完整正文"}]}}}` + "\n"

	if err := os.WriteFile(path, []byte(metaLine+oversizeToolLine+halfPart1), 0o600); err != nil {
		t.Fatal(err)
	}

	var got []protocol.Event
	w1, err := openLiveMessages(q.db, func(ev protocol.Event) error {
		got = append(got, ev)
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w1.track(key, protocol.ToolCodex, path, "inst-1", "SessionStart")
	if n := w1.scanPath(path); n != 0 {
		t.Fatalf("expected 0 events while only oversize+half line exist, got %d (%+v)", n, got)
	}
	// 偏移应推进到半行开头（已跳过 >4MiB 行），绝不跳过未写完的半行
	wantOffset := int64(len(metaLine) + len(oversizeToolLine))
	w1.mu.Lock()
	curOffset := w1.files[path].offset
	w1.mu.Unlock()
	if curOffset != wantOffset {
		t.Fatalf("offset after oversize+half = %d, want %d", curOffset, wantOffset)
	}
	w1.close()

	// 补全半行并追加一条超长正常公开回复（> protocol.ReplyMax），重启采集器后继续扫描
	longReply := strings.Repeat("长答复", protocol.ReplyMax/2)
	longLine := fmt.Sprintf(`{"timestamp":"2026-12-18T10:01:05Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t2","item":{"type":"AgentMessage","id":"m-long","phase":"final","content":[{"type":"text","text":%q}]}}}`+"\n", longReply)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(halfPart2 + longLine); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	w2, err := openLiveMessages(q.db, func(ev protocol.Event) error {
		got = append(got, ev)
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w2.close()
	if n := w2.scanPath(path); n != 2 {
		t.Fatalf("expected 2 events after half-line completion + long reply, got %d (%+v)", n, got)
	}
	if got[0].Reply != "半行续写完整正文" {
		t.Fatalf("half-line reply mismatch: %q", got[0].Reply)
	}
	if strings.Contains(got[0].Reply, "SECRET_TOOL_") || strings.Contains(got[1].Reply, "SECRET_TOOL_") {
		t.Fatal("oversize tool output leaked into visible reply")
	}
	if len([]rune(got[1].Reply)) > protocol.ReplyMax+8 || !strings.HasPrefix(got[1].Reply, "长答复") {
		t.Fatalf("long reply truncation unexpected: runes=%d", len([]rune(got[1].Reply)))
	}

	// ExtractBackfillMessages 同样能跳过 >4MiB 行并准确抽取出后续 2 条消息
	bf, err := ExtractBackfillMessages(protocol.ToolCodex, sid, path, time.Time{}, time.Time{}, nil)
	if err != nil {
		t.Fatalf("ExtractBackfillMessages failed on oversize file: %v", err)
	}
	if len(bf) != 2 || bf[0].Text != "半行续写完整正文" {
		t.Fatalf("unexpected backfill messages: %+v", bf)
	}
}

// TestS6_AgyCompactPausedFIFOFullIntegration 用模拟 ACP + 真实决策快照 + hook 验证 S6 全链路：
// 1. 压缩期间两条消息 + 重复 decision_id + 附件入队；
// 2. 恢复释放第一条后，第一条的 UserPromptSubmit hook 绝不提前消费第二条；
// 3. 第一条结束后严格 FIFO 释放第二条（含附件路径）；
// 4. 另一并行会话在压缩/释放期间可正常收信；
// 5. ACP 拒绝/报错未接受时保留暂缓队头且不标已送达；重连/重启后队头按序续排。
func TestS6_AgyCompactPausedFIFOFullIntegration(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	log1 := filepath.Join(ws, "s1.log")
	log2 := filepath.Join(ws, "s2.log")
	gate1 := filepath.Join(ws, "gate1")

	d := makeTestDaemon(t, home)
	d.SetClaimDecisionForTest(func(_ context.Context, dec protocol.Decision, _, _, _ string) (protocol.Decision, bool, string, error) {
		return dec, true, "claimed", nil
	})
	d.SetACPStarter(func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		if strings.HasPrefix(opts.Cwd, ws) && !strings.HasSuffix(opts.Cwd, "other") {
			return testDaemonACPStarter(t,
				"KS_TEST_DAEMON_ACP_SID=conv-fifo-1",
				"KS_TEST_DAEMON_ACP_LOG="+log1,
				"KS_TEST_DAEMON_ACP_WAIT_FILE="+gate1,
			)(ctx, opts)
		}
		return testDaemonACPStarter(t,
			"KS_TEST_DAEMON_ACP_SID=conv-parallel-2",
			"KS_TEST_DAEMON_ACP_LOG="+log2,
		)(ctx, opts)
	})

	// 启动两个托管 agy 会话
	otherDir := filepath.Join(ws, "other")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 先放行 gate1 让首轮结束，随后删除 gate1 控制后续暂停消息的完成节奏
	_ = os.WriteFile(gate1, []byte("go"), 0o600)
	res1 := d.handleStartSession(protocol.StartSessionReq{ReqID: "r-s1", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "auto", Prompt: "init-1"})
	res2 := d.handleStartSession(protocol.StartSessionReq{ReqID: "r-s2", Tool: protocol.ToolAgy, Role: "dev", Cwd: otherDir, Mode: "auto", Prompt: "init-2"})
	if !res1.OK || !res2.OK {
		t.Fatalf("start sessions failed: %+v %+v", res1, res2)
	}
	key1, key2 := res1.SessionKey, res2.SessionKey

	waitUntil := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				b, _ := os.ReadFile(log1)
				t.Fatalf("timeout waiting for %s; log1:\n%s", what, b)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitUntil("s1 init idle", func() bool {
		r, _ := d.q.managedGet(key1)
		return r.State == "idle"
	})
	waitUntil("s2 init idle", func() bool {
		r, _ := d.q.managedGet(key2)
		return r.State == "idle"
	})
	_ = os.Remove(gate1)

	// 准备附件文件（直接落到本机附件缓存路径，无需访问真实网络）
	att := protocol.File{ID: "att-s6", Name: "spec.txt", Mime: "text/plain"}
	attPath := AttachmentPath(att)
	if err := os.MkdirAll(filepath.Dir(attPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attPath, []byte("attachment-content"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 进入压缩暂停态
	d.mu.Lock()
	mp1 := d.managed[key1]
	d.compactRunning = map[string]string{key1: "req-compact-1"}
	mp1.mu.Lock()
	mp1.compacting = true
	mp1.mu.Unlock()
	d.mu.Unlock()

	// 下发两条网页消息（含重复 decision_id 与附件），同时把决策快照同步进 daemon
	d.handleHubMsg(protocol.Envelope{
		Type: protocol.MsgDecisions,
		Decisions: []protocol.Decision{
			{ID: "d-first", SessionKey: key1, Kind: "note", Answer: "first-msg"},
			{ID: "d-second", SessionKey: key1, Kind: "note", Answer: "second-msg", Files: []protocol.File{att}},
			{ID: "d-other", SessionKey: key2, Kind: "note", Answer: "other-session-msg"},
		},
	})
	d.handlePromptSession(protocol.PromptSessionReq{ReqID: "p-1", SessionKey: key1, DecisionID: "d-first", Text: "first-msg"})
	d.handlePromptSession(protocol.PromptSessionReq{ReqID: "p-1-dup", SessionKey: key1, DecisionID: "d-first", Text: "first-msg"})
	d.handlePromptSession(protocol.PromptSessionReq{ReqID: "p-2", SessionKey: key1, DecisionID: "d-second", Text: "second-msg", Files: []protocol.File{att}})
	if got := d.q.compactPausedCount(key1); got != 2 {
		t.Fatalf("expected 2 deduped paused prompts, got %d", got)
	}

	// 并行会话 s2 在 s1 压缩期间可正常收信
	d.handlePromptSession(protocol.PromptSessionReq{ReqID: "p-other", SessionKey: key2, DecisionID: "d-other", Text: "other-session-msg"})
	waitUntil("s2 receives parallel prompt", func() bool {
		b, _ := os.ReadFile(log2)
		return strings.Contains(string(b), "prompt:other-session-msg")
	})

	// 退出压缩暂停并开始按 FIFO 释放队头 first-msg（gate1 阻塞其完成）
	d.releaseCompactPause(mp1, key1)
	if !d.drainCompactPausedPrompts(key1, false) {
		t.Fatal("expected drainCompactPausedPrompts to dispatch head")
	}
	waitUntil("s1 receives first-msg", func() bool {
		b, _ := os.ReadFile(log1)
		return strings.Contains(string(b), "prompt:first-msg")
	})

	// 在 first-msg 运行期间，宿主发来 UserPromptSubmit hook：
	// 1. 应确认 first-msg 已接受（删除队头、记送达）；
	// 2. 绝不可把仍在队里的 second-msg 提前注入或标为已送达！
	hookBody, _ := json.Marshal(protocol.HookRequest{
		Tool: protocol.ToolAgy, Event: "UserPromptSubmit",
		Payload: map[string]any{"hook_event_name": "UserPromptSubmit", "session_id": "conv-fifo-1", "cwd": ws, "prompt": "first-msg"},
	})
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(hookBody)))
	var hresp protocol.HookResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &hresp)
	if strings.Contains(hresp.Context, "second-msg") {
		t.Fatalf("S6 regression: second-msg leaked into first-msg hook context: %q", hresp.Context)
	}
	if d.q.wasDelivered("d-second", key1) {
		t.Fatal("S6 regression: d-second marked delivered before first-msg finished")
	}
	if !d.q.wasDelivered("d-first", key1) {
		t.Fatal("expected d-first marked delivered after hook acceptance")
	}
	// first-msg 仍在跑时追加第三条消息，应排在 second-msg 之后，不插队
	d.handlePromptSession(protocol.PromptSessionReq{ReqID: "p-3", SessionKey: key1, DecisionID: "d-third", Text: "third-msg"})
	if got := d.q.compactPausedCount(key1); got != 2 {
		t.Fatalf("expected [second, third] remaining in paused queue, got %d", got)
	}

	// 放行 gate1，等待 second-msg（带附件）和 third-msg 严格按 FIFO 顺序依次执行
	_ = os.WriteFile(gate1, []byte("go"), 0o600)
	waitUntil("s1 completes second and third in FIFO order", func() bool {
		b, _ := os.ReadFile(log1)
		s := string(b)
		i1 := strings.Index(s, "prompt:first-msg")
		i2 := strings.Index(s, "prompt:second-msg")
		i3 := strings.Index(s, "prompt:third-msg")
		return i1 >= 0 && i2 > i1 && i3 > i2 && strings.Contains(s, attPath) && d.q.compactPausedCount(key1) == 0
	})
	if !d.q.wasDelivered("d-second", key1) || !d.q.wasDelivered("d-third", key1) {
		t.Fatal("expected d-second and d-third delivered after FIFO drain")
	}

	// 失败恢复：ACP 返回 JSON-RPC error 未接受时，保留暂缓队头且不标已送达；重起后可继续按序投递。
	homeErr := t.TempDir()
	wsErr := t.TempDir()
	dErr := makeTestDaemon(t, homeErr)
	dErr.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-err-1", "KS_TEST_DAEMON_ACP_ERR_ON_PROMPT=1"))
	resErr := dErr.handleStartSession(protocol.StartSessionReq{ReqID: "r-err", Tool: protocol.ToolAgy, Role: "dev", Cwd: wsErr, Mode: "auto", Prompt: "init"})
	if !resErr.OK {
		t.Fatalf("start err session failed: %+v", resErr)
	}
	errKey := resErr.SessionKey
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r, ok := dErr.q.managedGet(errKey); ok && r.State == "idle" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = dErr.q.compactPausedPush(protocol.PromptSessionReq{ReqID: "p-fail", SessionKey: errKey, DecisionID: "d-fail", Text: "must-not-lose"})
	if !dErr.drainCompactPausedPrompts(errKey, false) {
		t.Fatal("expected drain attempt")
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		dErr.mu.Lock()
		mp := dErr.managed[errKey]
		dErr.mu.Unlock()
		mp.mu.Lock()
		dr := mp.drainingPausedSeq
		busy := mp.inTurn
		mp.mu.Unlock()
		if dr == 0 && !busy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if dErr.q.wasDelivered("d-fail", errKey) {
		t.Fatal("failed ACP prompt must NOT be marked delivered")
	}
	if dErr.q.compactPausedCount(errKey) != 1 {
		t.Fatalf("failed ACP prompt must remain in compact_paused_prompts for retry, got count=%d", dErr.q.compactPausedCount(errKey))
	}

	// 重启 daemon（换健康的 ACP starter）后 reconcileCompactOnStartup 自动续排剩余队头
	dErr.shutdownManagedSessions()
	_ = dErr.Close()
	logRecover := filepath.Join(wsErr, "recover.log")
	dRec := makeTestDaemon(t, homeErr)
	dRec.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-err-1", "KS_TEST_DAEMON_ACP_LOG="+logRecover))
	dRec.recoverManagedSessions(context.Background())
	dRec.reconcileCompactOnStartup()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(logRecover)
		if strings.Contains(string(b), "prompt:must-not-lose") && dRec.q.wasDelivered("d-fail", errKey) && dRec.q.compactPausedCount(errKey) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	b, _ := os.ReadFile(logRecover)
	t.Fatalf("restarted daemon did not drain preserved paused prompt; log:\n%s", b)
}

// TestS7_CodexWakeAckOutOfOrderReconnectAndLegacyCompat 验证 S7：
// 1. 新协议 wake_id:status 回执：迟到的 queued ACK 不误确认已推进的 confirmed，精准 confirmed ACK 停止补传；
// 2. 旧协议裸 wake_id 回执：按发送 FIFO 匹配，首条旧回执对应 queued 绝不吞掉 confirmed，第二条回执才确认 confirmed；
// 3. 重复回执、断线重连补传、failed/expired 状态均正确且 confirmed 永不倒退。
func TestS7_CodexWakeAckOutOfOrderReconnectAndLegacyCompat(t *testing.T) {
	home := t.TempDir()
	d := makeTestDaemon(t, home)
	sid := "77777777-7777-4777-8777-777777777777"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	now := time.Now().UTC()

	// 场景 A：新协议 status-qualified ACK 乱序
	_, _ = d.q.codexQueueWakeInsertIfAbsent(codexQueueWakeRec{
		WakeID: "w-new", SessionKey: key, SessionID: sid, Status: "running_cmd",
		CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Minute),
	})
	_, _ = d.q.codexQueueWakeSetQueued("w-new", "q1", "", now, now.Add(time.Minute))
	_, _ = d.q.codexQueueWakeConfirm("w-new", key, "turn-1", now.Add(time.Second))
	// 迟到的 queued ACK
	d.ackCodexQueueResults([]string{"w-new:queued"})
	if unacked := d.q.codexQueueWakeUnacked(); len(unacked) != 1 || unacked[0].Status != protocol.CodexWakeConfirmed {
		t.Fatalf("stale queued ACK wrongly suppressed confirmed: %+v", unacked)
	}
	// 精准 confirmed ACK + 重复 ACK
	d.ackCodexQueueResults([]string{"w-new:confirmed", "w-new:confirmed"})
	if unacked := d.q.codexQueueWakeUnacked(); len(unacked) != 0 {
		t.Fatalf("expected 0 unacked after confirmed ACK, got %+v", unacked)
	}

	// 场景 B：旧协议裸 wake_id ACK（先发 queued 再发 confirmed）
	_, _ = d.q.codexQueueWakeInsertIfAbsent(codexQueueWakeRec{
		WakeID: "w-old", SessionKey: key, SessionID: sid, Status: "running_cmd",
		CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Minute),
	})
	_, _ = d.q.codexQueueWakeSetQueued("w-old", "q2", "", now, now.Add(time.Minute))
	d.sendCodexQueueResult(protocol.CodexQueueWakeResult{WakeID: "w-old", SessionKey: key, Status: protocol.CodexWakeQueued, At: now})
	_, _ = d.q.codexQueueWakeConfirm("w-old", key, "turn-2", now.Add(time.Second))
	d.sendCodexQueueResult(protocol.CodexQueueWakeResult{WakeID: "w-old", SessionKey: key, Status: protocol.CodexWakeConfirmed, TurnID: "turn-2", At: now.Add(time.Second)})
	_ = drainCodexQueueResults(d, 20*time.Millisecond)

	// 第一条裸 ACK 对应 earlier queued，不能把 confirmed 标为已确认
	d.ackCodexQueueResults([]string{"w-old"})
	if unacked := d.q.codexQueueWakeUnacked(); len(unacked) != 1 || unacked[0].Status != protocol.CodexWakeConfirmed {
		t.Fatalf("legacy first bare ACK (for queued) suppressed confirmed: %+v", unacked)
	}
	// 第二条裸 ACK 对应 confirmed，此时应正常确认停止补传
	d.ackCodexQueueResults([]string{"w-old"})
	if unacked := d.q.codexQueueWakeUnacked(); len(unacked) != 0 {
		t.Fatalf("legacy second bare ACK should confirm current status, got %+v", unacked)
	}

	// 场景 C：断线重连后 resendCodexQueueResults 重发未确认的 expired/failed，confirmed 绝不倒退
	_, _ = d.q.codexQueueWakeInsertIfAbsent(codexQueueWakeRec{
		WakeID: "w-fail-s7", SessionKey: key, SessionID: sid, Status: "running_cmd",
		CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Minute),
	})
	_, _ = d.q.codexQueueWakeSetTerminal("w-fail-s7", protocol.CodexWakeFailed, "boom", now)
	// 已 confirmed 的 w-old 尝试写 failed 绝不倒退
	if changed, _ := d.q.codexQueueWakeSetTerminal("w-old", protocol.CodexWakeFailed, "late err", now); changed {
		t.Fatal("confirmed wake regressed to failed")
	}
	d.setConnected(false)
	d.setConnected(true)
	d.resendCodexQueueResults()
	got := waitCodexQueueResult(t, d, protocol.CodexWakeFailed, time.Second)
	if got.WakeID != "w-fail-s7" {
		t.Fatalf("unexpected resent wake: %+v", got)
	}
	d.ackCodexQueueResults([]string{"w-fail-s7:failed"})
	if unacked := d.q.codexQueueWakeUnacked(); len(unacked) != 0 {
		t.Fatalf("expected 0 unacked after failed ACK, got %+v", unacked)
	}
}
