package hub

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// TestS3_HubLiveMessageAtomicIngestAndPartialRecovery 验证 S3（Hub 侧）：
// 1. turn_messages 写入失败时 ingest 返回错误（不 ACK），重传相同事件 ID 可恢复落盘且不重复；
// 2. 即使历史上已存在「events 有行、turn_messages 无行」的残缺记录，重传同 ID 也能幂等补齐正文；
// 3. 实时消息写入更新 last_reply / 未读，但绝不改变运行中、待命或等待审批状态。
func TestS3_HubLiveMessageAtomicIngestAndPartialRecovery(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "dev-s3", "tok-s3")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.FillWorkspaceSummaries(ctx, "owner", []*store.Session{{Key: "init:baseline"}})

	sid := "s3-hub-1"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	base := time.Now().UTC().Add(time.Second)

	// 先建立处于 waiting_approval 状态的会话
	if err := h.ingest(ctx, dev, protocol.Event{
		ID: "ev-prompt", Time: base, Tool: protocol.ToolCodex, Name: "UserPromptSubmit", SessionID: sid, TurnID: "t1", Prompt: "跑测试",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.ingest(ctx, dev, protocol.Event{
		ID: "ev-perm", Time: base.Add(time.Second), Tool: protocol.ToolCodex, Name: "PermissionRequest", SessionID: sid, TurnID: "t1", ToolName: "Bash",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 注入 turn_messages 写入故障
	if _, err := st.DB().Exec(`CREATE TRIGGER fail_tm BEFORE INSERT ON turn_messages BEGIN SELECT RAISE(ABORT, 'tm write fail'); END`); err != nil {
		t.Fatal(err)
	}
	liveEv := protocol.Event{
		ID: "ev-live-1", Time: base.Add(2 * time.Second), Tool: protocol.ToolCodex, Name: protocol.EventLiveMessage,
		SessionID: sid, TurnID: "t1", Reply: "正在执行测试", MsgID: "src-1", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 1, MsgOrigin: protocol.MsgOriginLive,
	}
	if err := h.ingest(ctx, dev, liveEv); err == nil {
		t.Fatal("expected ingest to return error when turn_messages write fails")
	}
	// 移除故障并重传同一事件 ID
	if _, err := st.DB().Exec(`DROP TRIGGER fail_tm`); err != nil {
		t.Fatal(err)
	}
	if err := h.ingest(ctx, dev, liveEv); err != nil {
		t.Fatalf("retry ingest failed: %v", err)
	}
	msgs, err := st.TurnMessages(ctx, key, time.Time{}, time.Time{})
	if err != nil || len(msgs) != 1 || msgs[0].Text != "正在执行测试" {
		t.Fatalf("expected 1 message after retry, got %+v err=%v", msgs, err)
	}
	// 再次重复投递同一事件 ID：幂等不重复
	if err := h.ingest(ctx, dev, liveEv); err != nil {
		t.Fatalf("duplicate ingest failed: %v", err)
	}
	msgs, _ = st.TurnMessages(ctx, key, time.Time{}, time.Time{})
	if len(msgs) != 1 {
		t.Fatalf("duplicate event created extra message: %d", len(msgs))
	}

	// 核验会话仍保持 waiting_approval，未被 EventLiveMessage 改写状态，且摘要与未读正确
	x, err := st.GetSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if x.State != store.StateWaitApproval {
		t.Fatalf("EventLiveMessage must not alter waiting_approval state, got %s", x.State)
	}
	h.enrichSessionWorkspace(ctx, &x)
	if x.UnreadCount != 1 || x.LastPreview != "正在执行测试" {
		t.Fatalf("unexpected unread/preview: unread=%d preview=%q", x.UnreadCount, x.LastPreview)
	}

	// 2. 模拟已有残缺记录（events 表已有 ev-partial，但 turn_messages 缺失），重传同事件 ID 应补齐正文
	partialEv := protocol.Event{
		ID: "ev-partial", Time: base.Add(3 * time.Second), Tool: protocol.ToolCodex, Name: protocol.EventLiveMessage,
		SessionID: sid, TurnID: "t1", Reply: "残缺记录恢复正文", MsgID: "src-partial", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 2, MsgOrigin: protocol.MsgOriginLive,
	}
	if _, err := st.InsertEvent(ctx, dev.ID, partialEv); err != nil {
		t.Fatal(err)
	}
	if err := h.ingest(ctx, dev, partialEv); err != nil {
		t.Fatalf("partial record recovery ingest failed: %v", err)
	}
	msgs, _ = st.TurnMessages(ctx, key, time.Time{}, time.Time{})
	if len(msgs) != 2 || msgs[1].Text != "残缺记录恢复正文" {
		t.Fatalf("expected partial record recovered, got %+v", msgs)
	}
}

// TestS4_IdenticalTextMultiTurnSameTurnBackfillAndUnreadBoundary 验证 S4 & S10 未读边界：
// 1. 不同轮次与同轮内不同 source_id 的相同正文「收到」全部保留；
// 2. 缺失的第二条同文消息回补 dry-run 报告 missing，apply 插入 1 条，重复 apply 零新增；
// 3. 未读计数正确计入两条独立「收到」，而与已读 live 消息配对的晚到 Stop 不重复计未读。
func TestS4_IdenticalTextMultiTurnSameTurnBackfillAndUnreadBoundary(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "dev-s4", "tok-s4")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.FillWorkspaceSummaries(ctx, "owner", []*store.Session{{Key: "init:baseline"}})

	sid := "s4-hub-1"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	base := time.Now().UTC().Add(time.Second)

	// 轮 1：Prompt + 同轮两条不同 source_id 的「收到」
	_ = h.ingest(ctx, dev, protocol.Event{ID: "p1", Time: base, Tool: protocol.ToolCodex, Name: "UserPromptSubmit", SessionID: sid, TurnID: "t1", Prompt: "第一轮"})
	_ = h.ingest(ctx, dev, protocol.Event{
		ID: "lm1a", Time: base.Add(2 * time.Second), Tool: protocol.ToolCodex, Name: protocol.EventLiveMessage,
		SessionID: sid, TurnID: "t1", Reply: "收到", MsgID: "src-1a", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 1, MsgOrigin: protocol.MsgOriginLive,
	})
	_ = h.ingest(ctx, dev, protocol.Event{
		ID: "lm1b", Time: base.Add(4 * time.Second), Tool: protocol.ToolCodex, Name: protocol.EventLiveMessage,
		SessionID: sid, TurnID: "t1", Reply: "收到", MsgID: "src-1b", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 2, MsgOrigin: protocol.MsgOriginLive,
	})
	// 轮 2：Prompt（10 秒后）+ 同文「收到」缺失，稍后用回补补齐
	_ = h.ingest(ctx, dev, protocol.Event{ID: "p2", Time: base.Add(10 * time.Second), Tool: protocol.ToolCodex, Name: "UserPromptSubmit", SessionID: sid, TurnID: "t2", Prompt: "第二轮"})

	msgs, _ := st.TurnMessages(ctx, key, time.Time{}, time.Time{})
	if len(msgs) != 2 {
		t.Fatalf("same-turn two identical replies should both persist, got %d", len(msgs))
	}

	// 回补预演：轮 2 的「收到」（不同 source_id）确实缺失，绝不能返回 exists_message
	bfItem := []protocol.BackfillMessage{{
		SourceID: "src-2a", TurnID: "t2", Phase: protocol.MsgPhaseFinal, Seq: 3, At: base.Add(12 * time.Second), Text: "收到",
	}}
	dry, err := st.BackfillTurnMessages(ctx, key, bfItem, true)
	if err != nil || dry.MissingCount != 1 {
		t.Fatalf("expected dry-run MissingCount=1 for distinct identical reply, got %+v err=%v", dry, err)
	}
	applied1, err := st.BackfillTurnMessages(ctx, key, bfItem, false)
	if err != nil || applied1.InsertedCount != 1 {
		t.Fatalf("expected apply InsertedCount=1, got %+v err=%v", applied1, err)
	}
	applied2, err := st.BackfillTurnMessages(ctx, key, bfItem, false)
	if err != nil || applied2.InsertedCount != 0 {
		t.Fatalf("expected re-apply InsertedCount=0, got %+v err=%v", applied2, err)
	}

	// 3 条独立「收到」均应计入未读
	x, _ := st.GetSession(ctx, key)
	h.enrichSessionWorkspace(ctx, &x)
	if x.UnreadCount != 3 {
		t.Fatalf("expected UnreadCount=3 for 3 distinct '收到' replies, got %d", x.UnreadCount)
	}

	// S10 边界验证：用户已读到 base+13s，之后同轮 Stop 晚到写入 turn_replies（base+15s，同文「收到」，120s 窗口内），
	// 与已读的 src-2a（base+12s）1-对-1 配对，不应产生幽灵未读！
	if _, err := st.AdvanceSessionReadCursor(ctx, "owner", key, base.Add(13*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTurnReply(ctx, "stop-2a", key, "t2", "收到", base.Add(15*time.Second)); err != nil {
		t.Fatal(err)
	}
	x, _ = st.GetSession(ctx, key)
	h.enrichSessionWorkspace(ctx, &x)
	if x.UnreadCount != 0 {
		t.Fatalf("late Stop matching already-read live final within 120s must not create phantom unread, got %d", x.UnreadCount)
	}
}
