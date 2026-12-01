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

func TestHubIngestSubagentStartReclaimsLeakedShell(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	dev, err := st.CreateDevice(ctx, "mac-hub-test", "tok-hash")
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC()
	parentSID := "parent-hub-1"
	childSID := "child-hub-leaked-1"
	childKey := protocol.SessionKey(protocol.ToolAgy, childSID)

	// 1. 父会话启动
	if err := h.ingest(ctx, dev, protocol.Event{
		ID: "ev-p-start", Time: t0, Tool: protocol.ToolAgy, Name: "SessionStart", SessionID: parentSID, Cwd: "/repo",
	}); err != nil {
		t.Fatal(err)
	}

	// 2. 模拟极端抢跑：子任务先误建了顶层空壳会话（SessionStart + UserPromptSubmit）
	if err := h.ingest(ctx, dev, protocol.Event{
		ID: "ev-c-start", Time: t0.Add(10 * time.Millisecond), Tool: protocol.ToolAgy, Name: "SessionStart", SessionID: childSID, Cwd: "/repo",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.ingest(ctx, dev, protocol.Event{
		ID: "ev-c-prompt", Time: t0.Add(50 * time.Millisecond), Tool: protocol.ToolAgy, Name: "UserPromptSubmit", SessionID: childSID, Cwd: "/repo",
	}); err != nil {
		t.Fatal(err)
	}

	before, err := st.ListSessions(ctx, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	foundBefore := false
	for _, s := range before {
		if s.Key == childKey {
			foundBefore = true
		}
	}
	if !foundBefore {
		t.Fatalf("expected leaked shell %s visible before SubagentStart", childKey)
	}

	// 订阅 broker 验证回收后立刻广播 changed: sessions
	sseSub := &sub{ch: make(chan string, 16)}
	h.broker.mu.Lock()
	h.broker.subs[sseSub] = struct{}{}
	h.broker.mu.Unlock()
	defer func() {
		h.broker.mu.Lock()
		delete(h.broker.subs, sseSub)
		h.broker.mu.Unlock()
	}()

	// 3. 父会话收到 SubagentStart(agent_id = childSID) -> Hub 立即回收该顶层空壳会话
	if err := h.ingest(ctx, dev, protocol.Event{
		ID: "ev-p-substart", Time: t0.Add(120 * time.Millisecond), Tool: protocol.ToolAgy, Name: "SubagentStart",
		SessionID: parentSID, AgentID: childSID, AgentType: "self", ToolBrief: "Worker", Cwd: "/repo",
	}); err != nil {
		t.Fatal(err)
	}

	after, err := st.ListSessions(ctx, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range after {
		if s.Key == childKey {
			t.Fatalf("leaked shell %s must be reclaimed out of active ListSessions after SubagentStart", childKey)
		}
	}
	reclaimed, err := st.GetSession(ctx, childKey)
	if err != nil || !reclaimed.Background || reclaimed.State != store.StateEnded {
		t.Fatalf("reclaimed session expected background=true state=ended, got %+v err=%v", reclaimed, err)
	}
	parentSess, err := st.GetSession(ctx, protocol.SessionKey(protocol.ToolAgy, parentSID))
	if err != nil || parentSess.Subagents != 1 {
		t.Fatalf("parent session must keep subagent count=1, got %+v err=%v", parentSess, err)
	}

	gotSessionsChanged := false
	for {
		select {
		case msg := <-sseSub.ch:
			if msg == "event: changed\ndata: \"sessions\"\n\n" {
				gotSessionsChanged = true
			}
		default:
			goto doneDrain
		}
	}
doneDrain:
	if !gotSessionsChanged {
		t.Fatal("expected SSE changed=sessions broadcast when reclaiming leaked subagent shell")
	}
}
