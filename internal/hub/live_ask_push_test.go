package hub

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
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
