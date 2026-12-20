package hub

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// TestPreToolUseAskPublishesItemNotTool 验证 #20：
// 主代理调用 AskUserQuestion / request_user_input / ExitPlanMode 时，
// 增量 SSE 推送为结构化 item（kind=ask）而非普通 tool，避免被埋入工具计数。
func TestPreToolUseAskPublishesItemNotTool(t *testing.T) {
	h, _, dev := newAgyCLITestHub(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	// 订阅 broker 事件通道
	sub := &sub{ch: make(chan string, 32)}
	h.broker.mu.Lock()
	h.broker.subs[sub] = struct{}{}
	h.broker.mu.Unlock()
	t.Cleanup(func() {
		h.broker.mu.Lock()
		delete(h.broker.subs, sub)
		h.broker.mu.Unlock()
	})

	if err := h.ingest(ctx, dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolClaude,
		SessionID: "sess-ask-20",
		Name:      "UserPromptSubmit",
		TurnID:    "t1",
		Prompt:    "开始任务",
		Time:      t0,
		Cwd:       "/repo/ask",
	}); err != nil {
		t.Fatalf("ingest prompt: %v", err)
	}

	// 主代理提问：应推 kind=item (ask)，不推 kind=tool
	askID := protocol.NewID()
	if err := h.ingest(ctx, dev, protocol.Event{
		ID:        askID,
		Tool:      protocol.ToolClaude,
		SessionID: "sess-ask-20",
		Name:      "PreToolUse",
		TurnID:    "t1",
		ToolName:  "AskUserQuestion",
		ToolBrief: "请确认是否执行迁移",
		Time:      t0.Add(2 * time.Second),
		Cwd:       "/repo/ask",
	}); err != nil {
		t.Fatalf("ingest ask: %v", err)
	}

	// 普通工具调用：应推 kind=tool
	if err := h.ingest(ctx, dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolClaude,
		SessionID: "sess-ask-20",
		Name:      "PreToolUse",
		TurnID:    "t1",
		ToolName:  "Read",
		ToolBrief: "README.md",
		Time:      t0.Add(3 * time.Second),
		Cwd:       "/repo/ask",
	}); err != nil {
		t.Fatalf("ingest read: %v", err)
	}

	var pushes []SessionMsgPush
	for {
		select {
		case raw := <-sub.ch:
			var p SessionMsgPush
			// SSE 帧格式: "event: session_msg\ndata: {...}\n\n"
			if len(raw) > 0 {
				var idx int
				for i := 0; i < len(raw); i++ {
					if raw[i] == '{' {
						idx = i
						break
					}
				}
				if idx > 0 && json.Unmarshal([]byte(raw[idx:]), &p) == nil && p.SessionKey != "" {
					pushes = append(pushes, p)
				}
			}
		default:
			goto done
		}
	}
done:

	var sawAskItem, sawAskAsTool, sawReadTool bool
	for _, p := range pushes {
		if p.Kind == "item" && p.Item != nil && p.Item.ID == askID && p.Item.Kind == ItemAsk && p.Item.Via == "AskUserQuestion" {
			sawAskItem = true
		}
		if p.Kind == "tool" && p.Tool != nil && p.Tool.Name == "AskUserQuestion" {
			sawAskAsTool = true
		}
		if p.Kind == "tool" && p.Tool != nil && p.Tool.Name == "Read" {
			sawReadTool = true
		}
	}
	if !sawAskItem {
		t.Fatalf("expected main-agent AskUserQuestion to publish kind=item(ask), got pushes=%+v", pushes)
	}
	if sawAskAsTool {
		t.Fatalf("main-agent AskUserQuestion must NOT publish kind=tool, got pushes=%+v", pushes)
	}
	if !sawReadTool {
		t.Fatalf("expected ordinary Read tool to publish kind=tool, got pushes=%+v", pushes)
	}
}

// TestAttachMidRepliesDoesNotSwallowSubstringShortReply 验证 B3：
// Stop 为「目前还没准备好，稍后继续。」时，较早的独立短答「好」绝不能因包含子串被吞掉；
// 仅当正文完全一致时才合并去重。
func TestAttachMidRepliesDoesNotSwallowSubstringShortReply(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	deliv1 := t0.Add(5 * time.Second)
	deliv2 := t0.Add(20 * time.Second)
	turn := &Turn{
		ID:    "t1",
		Start: t0,
		Reply: "目前还没准备好，稍后继续。",
		Inbox: []TurnItem{
			{ID: "w1", Web: true, DeliveredAt: &deliv1},
			{ID: "w2", Web: true, DeliveredAt: &deliv2},
		},
	}
	mids := []protocol.Event{
		{Name: protocol.EventMidReply, Time: t0.Add(6 * time.Second), LastReply: "好"},
		{Name: protocol.EventMidReply, Time: t0.Add(25 * time.Second), LastReply: "目前还没准备好，稍后继续。"},
	}
	attachMidReplies([]*Turn{turn}, mids, 3*time.Second)
	if len(turn.Notes) != 1 {
		t.Fatalf("expected independent short mid-reply preserved and exact-match Stop deduped, got notes=%+v", turn.Notes)
	}
	if turn.Notes[0].Text != "好" || turn.Notes[0].To != "w1" {
		t.Fatalf("unexpected note: %+v", turn.Notes[0])
	}
}

// TestMidReplyPushIncludesTargetAndPreservesShortReply 验证 P1-10：
// 1. hub.ingest 推送 mid_reply SSE 必须携带对应的 note.to（已送达网页消息 ID）；
// 2. 早期对 q1 的短答「好」在后续 q2 到达及同文 Stop「好」时，实时与历史均必须保留独立短答。
func TestMidReplyPushIncludesTargetAndPreservesShortReply(t *testing.T) {
	h, st, dev := newAgyCLITestHub(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	sid := "sess-p110"
	key := protocol.SessionKey(protocol.ToolAgy, sid)

	sub := &sub{ch: make(chan string, 64)}
	h.broker.mu.Lock()
	h.broker.subs[sub] = struct{}{}
	h.broker.mu.Unlock()
	t.Cleanup(func() {
		h.broker.mu.Lock()
		delete(h.broker.subs, sub)
		h.broker.mu.Unlock()
	})

	if err := h.ingest(ctx, dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolAgy,
		SessionID: sid,
		Name:      "UserPromptSubmit",
		TurnID:    "t-p110",
		Prompt:    "开始任务",
		Time:      t0,
		Cwd:       "/repo/p110",
	}); err != nil {
		t.Fatalf("ingest prompt: %v", err)
	}

	// 两条网页消息相继送达
	q1, err := st.CreateDecision(ctx, store.Decision{
		SessionKey: key,
		Kind:       store.KindNote,
		Question:   store.WebReplyQuestion,
		Answer:     "先确认一下",
	})
	if err != nil {
		t.Fatalf("create q1: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE decisions SET created_at = ? WHERE id = ?`, t0.Add(4*time.Second).Format(time.RFC3339Nano), q1.ID); err != nil {
		t.Fatalf("update q1 created_at: %v", err)
	}
	if _, err := st.MarkDelivered(ctx, q1.ID, key, "acp-prompt", t0.Add(5*time.Second)); err != nil {
		t.Fatalf("deliver q1: %v", err)
	}

	if err := h.ingest(ctx, dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolAgy,
		SessionID: sid,
		Name:      protocol.EventMidReply,
		TurnID:    "t-p110",
		Prompt:    "先确认一下",
		LastReply: "好",
		Time:      t0.Add(6 * time.Second),
		Cwd:       "/repo/p110",
	}); err != nil {
		t.Fatalf("ingest mid_reply: %v", err)
	}

	q2, err := st.CreateDecision(ctx, store.Decision{
		SessionKey: key,
		Kind:       store.KindNote,
		Question:   store.WebReplyQuestion,
		Answer:     "现在继续下一步",
	})
	if err != nil {
		t.Fatalf("create q2: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE decisions SET created_at = ? WHERE id = ?`, t0.Add(19*time.Second).Format(time.RFC3339Nano), q2.ID); err != nil {
		t.Fatalf("update q2 created_at: %v", err)
	}
	if _, err := st.MarkDelivered(ctx, q2.ID, key, "acp-prompt", t0.Add(20*time.Second)); err != nil {
		t.Fatalf("deliver q2: %v", err)
	}

	if err := h.ingest(ctx, dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolAgy,
		SessionID: sid,
		Name:      "Stop",
		TurnID:    "t-p110",
		LastReply: "好",
		Time:      t0.Add(25 * time.Second),
		Cwd:       "/repo/p110",
	}); err != nil {
		t.Fatalf("ingest stop: %v", err)
	}

	var midPush *TurnNote
	for {
		select {
		case raw := <-sub.ch:
			var p SessionMsgPush
			for i := 0; i < len(raw); i++ {
				if raw[i] == '{' {
					if json.Unmarshal([]byte(raw[i:]), &p) == nil && p.Kind == "mid_reply" && p.MidReply != nil {
						midPush = p.MidReply
					}
					break
				}
			}
		default:
			goto drained
		}
	}
drained:
	if midPush == nil {
		t.Fatalf("expected mid_reply SSE push")
	}
	if midPush.To != q1.ID {
		t.Fatalf("expected mid_reply SSE push to carry To=%q, got %+v", q1.ID, midPush)
	}

	// 历史回放接口同样保留对 q1 的独立短答「好」
	out, err := h.sessionTurns(ctx, key, time.Time{}, 12)
	if err != nil {
		t.Fatalf("sessionTurns: %v", err)
	}
	var foundNote *TurnNote
	for i := range out.Body.Turns {
		for j := range out.Body.Turns[i].Notes {
			n := out.Body.Turns[i].Notes[j]
			if n.To == q1.ID && n.Text == "好" {
				foundNote = &n
			}
		}
	}
	if foundNote == nil {
		t.Fatalf("expected history turns to preserve independent short mid_reply for q1 (%s), got turns=%+v", q1.ID, out.Body.Turns)
	}
}

// TestAttachMidRepliesNoToDoesNotSwallowByTextAlone 验证 P1-10：
// 无 note.to 的早期短答绝不仅凭与 Stop 文本相等就被删除；只有紧邻 Stop（<=15s）且无更新网页消息的末尾收尾回声才去重。
func TestAttachMidRepliesNoToDoesNotSwallowByTextAlone(t *testing.T) {
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	// 1. 无 to 且距 Stop 90 秒：必须保留
	endFar := t0.Add(95 * time.Second)
	turnFar := &Turn{
		ID:    "t-far",
		Start: t0,
		End:   &endFar,
		Reply: "好",
	}
	attachMidReplies([]*Turn{turnFar}, []protocol.Event{
		{Name: protocol.EventMidReply, Time: t0.Add(5 * time.Second), LastReply: "好"},
	}, 3*time.Second)
	if len(turnFar.Notes) != 1 || turnFar.Notes[0].Text != "好" {
		t.Fatalf("expected far no-to short reply preserved, got notes=%+v", turnFar.Notes)
	}

	// 2. 无 to 且紧邻 Stop（5 秒内）、无更新网页消息：属于同一收尾回声，正常去重
	endNear := t0.Add(10 * time.Second)
	turnNear := &Turn{
		ID:    "t-near",
		Start: t0,
		End:   &endNear,
		Reply: "好",
	}
	attachMidReplies([]*Turn{turnNear}, []protocol.Event{
		{Name: protocol.EventMidReply, Time: t0.Add(5 * time.Second), LastReply: "好"},
	}, 3*time.Second)
	if len(turnNear.Notes) != 0 {
		t.Fatalf("expected closing echo within 15s deduped, got notes=%+v", turnNear.Notes)
	}

	// 3. 同一轮有两次 mid_reply，前一条与 Stop 同文但后面还有另一条 note：绝不误删前一条
	turnMulti := &Turn{
		ID:    "t-multi",
		Start: t0,
		End:   &endNear,
		Reply: "好",
	}
	attachMidReplies([]*Turn{turnMulti}, []protocol.Event{
		{Name: protocol.EventMidReply, Time: t0.Add(4 * time.Second), LastReply: "好"},
		{Name: protocol.EventMidReply, Time: t0.Add(7 * time.Second), LastReply: "继续检查"},
	}, 3*time.Second)
	if len(turnMulti.Notes) != 2 {
		t.Fatalf("expected non-last mid_reply preserved, got notes=%+v", turnMulti.Notes)
	}
}
