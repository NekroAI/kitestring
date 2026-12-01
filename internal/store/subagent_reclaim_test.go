package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestReclaimLeakedSubagentSessionAndHistory(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	dev, err := st.CreateDevice(ctx, "mac-test", "tok-hash")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	parentKey := protocol.SessionKey(protocol.ToolAgy, "parent-1")
	if err := st.SaveSession(ctx, Session{
		Key: parentKey, Tool: protocol.ToolAgy, SessionID: "parent-1", DeviceID: dev.ID,
		State: StateRunning, Turns: 2, TurnTools: 5, StartedAt: now.Add(-time.Hour), LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	mkShell := func(sid string, state string, mutate func(*Session)) string {
		k := protocol.SessionKey(protocol.ToolAgy, sid)
		s := Session{
			Key: k, Tool: protocol.ToolAgy, SessionID: sid, DeviceID: dev.ID,
			State: state, Turns: 1, TurnTools: 0,
			StartedAt: now.Add(-10 * time.Minute), LastActiveAt: now.Add(-10*time.Minute + 42*time.Millisecond),
		}
		if mutate != nil {
			mutate(&s)
		}
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		_, _ = st.InsertEvent(ctx, dev.ID, protocol.Event{
			ID: "ev-start-" + sid, Time: s.StartedAt, Tool: protocol.ToolAgy, Name: "SessionStart", SessionID: sid,
		})
		_, _ = st.InsertEvent(ctx, dev.ID, protocol.Event{
			ID: "ev-prompt-" + sid, Time: s.LastActiveAt, Tool: protocol.ToolAgy, Name: "UserPromptSubmit", SessionID: sid,
		})
		return k
	}

	// 1. 实时兜底回收：纯空壳 -> 回收为 background=1, state=ended
	shellRealtime := mkShell("child-realtime", StateRunning, nil)
	got, err := st.ReclaimLeakedSubagentSession(ctx, parentKey, protocol.ToolAgy, "child-realtime")
	if err != nil || got != shellRealtime {
		t.Fatalf("expected realtime reclaim %q, got %q err=%v", shellRealtime, got, err)
	}
	reclaimedSess, err := st.GetSession(ctx, shellRealtime)
	if err != nil || !reclaimedSess.Background || reclaimedSess.State != StateEnded || reclaimedSess.EndedAt == nil {
		t.Fatalf("reclaimed session must be background=true ended: %+v err=%v", reclaimedSess, err)
	}

	// 2. 防误删保护：有独立角色、有工具调用、有关联决策、有关联需求的真实顶层会话绝不被回收
	withRole := mkShell("real-role", StateRunning, nil)
	if _, err := st.SetRole(ctx, withRole, "dev"); err != nil {
		t.Fatal(err)
	}
	if k, err := st.ReclaimLeakedSubagentSession(ctx, parentKey, protocol.ToolAgy, "real-role"); err != nil || k != "" {
		t.Fatalf("session with role must NOT be reclaimed: %q err=%v", k, err)
	}

	withTools := mkShell("real-tools", StateRunning, func(s *Session) { s.TurnTools = 1; s.LastTool = "read_file" })
	if k, err := st.ReclaimLeakedSubagentSession(ctx, parentKey, protocol.ToolAgy, "real-tools"); err != nil || k != "" {
		t.Fatalf("session with tools must NOT be reclaimed: %q err=%v", k, err)
	}

	withToolEv := mkShell("real-toolev", StateRunning, nil)
	_, _ = st.InsertEvent(ctx, dev.ID, protocol.Event{
		ID: "ev-pre-real-toolev", Time: now.Add(-9 * time.Minute), Tool: protocol.ToolAgy, Name: "PreToolUse", SessionID: "real-toolev", ToolName: "read_file",
	})
	if k, err := st.ReclaimLeakedSubagentSession(ctx, parentKey, protocol.ToolAgy, "real-toolev"); err != nil || k != "" {
		t.Fatalf("session with PreToolUse event must NOT be reclaimed: %q err=%v", k, err)
	}

	withDec := mkShell("real-dec", StateRunning, nil)
	if _, err := st.CreateDecision(ctx, Decision{SessionKey: withDec, Question: "确认方案？", Kind: KindDecision}); err != nil {
		t.Fatal(err)
	}
	if k, err := st.ReclaimLeakedSubagentSession(ctx, parentKey, protocol.ToolAgy, "real-dec"); err != nil || k != "" {
		t.Fatalf("session with decision must NOT be reclaimed: %q err=%v", k, err)
	}

	withReq := mkShell("real-req", StateRunning, nil)
	proj, err := st.ResolveProject(ctx, dev.ID, "/repo-test", &protocol.Git{Available: true, Root: "/repo-test"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := st.CreateRequirement(ctx, Requirement{ProjectID: proj, Title: "Test Req"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.LinkSession(ctx, req.ID, withReq); err != nil {
		t.Fatal(err)
	}
	if k, err := st.ReclaimLeakedSubagentSession(ctx, parentKey, protocol.ToolAgy, "real-req"); err != nil || k != "" {
		t.Fatalf("session linked to requirement must NOT be reclaimed: %q err=%v", k, err)
	}

	// 3. 历史幂等清理：
	// - hist-la：在 lane_agents 中有记录的僵尸空壳 -> 清理
	// - hist-ev：超过 lane_agents 保留期但 events 有 SubagentStart 且仍 running -> 清理
	// - normal-new：普通刚启动新会话（不在 lane_agents 也不在 SubagentStart）-> 保留
	histLA := mkShell("hist-la", StateRunning, nil)
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO lane_agents(session_key, agent_id, label, agent_type, started_ms) VALUES(?, ?, 'Worker', 'self', ?)`,
		parentKey, "hist-la", now.Add(-10*time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	histEv := mkShell("hist-ev", StateRunning, nil)
	_, _ = st.InsertEvent(ctx, dev.ID, protocol.Event{
		ID: "ev-substart-hist-ev", Time: now.Add(-10 * time.Minute), Tool: protocol.ToolAgy, Name: "SubagentStart", SessionID: "parent-1", AgentID: "hist-ev",
	})
	normalNew := mkShell("normal-new", StateRunning, nil)

	// 即使真实顶层会话（withTools）曾经被旧 bug 误写进 lane_agents，也不得被历史清理误删
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO lane_agents(session_key, agent_id, label, agent_type, started_ms) VALUES(?, ?, 'Misattributed', 'self', ?)`,
		parentKey, "real-tools", now.Add(-10*time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}

	keys, err := st.ReclaimLeakedSubagentSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	reclaimedSet := map[string]bool{}
	for _, k := range keys {
		reclaimedSet[k] = true
	}
	if len(keys) != 2 || !reclaimedSet[histLA] || !reclaimedSet[histEv] {
		t.Fatalf("expected exactly [hist-la, hist-ev] reclaimed, got %v", keys)
	}
	// 幂等二次执行应返回 0
	keys2, err := st.ReclaimLeakedSubagentSessions(ctx)
	if err != nil || len(keys2) != 0 {
		t.Fatalf("second ReclaimLeakedSubagentSessions must be idempotent (0), got %v err=%v", keys2, err)
	}

	// 验证工作台活跃列表不包含被回收的 3 个空壳，但包含普通会话与受保护的真实会话
	active, err := st.ListSessions(ctx, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	activeSet := map[string]bool{}
	for _, s := range active {
		activeSet[s.Key] = true
	}
	for _, gone := range []string{shellRealtime, histLA, histEv} {
		if activeSet[gone] {
			t.Fatalf("reclaimed shell %s must NOT appear in active ListSessions", gone)
		}
	}
	for _, kept := range []string{parentKey, withRole, withTools, withToolEv, withDec, withReq, normalNew} {
		if !activeSet[kept] {
			t.Fatalf("real/protected session %s must remain in active ListSessions", kept)
		}
	}
}
