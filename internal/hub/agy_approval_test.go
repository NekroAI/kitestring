package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-644 / D-11334：终端 agy 主线程 PreToolUse 超过 2 分钟无结果且主线程无新事件时，
// 切为 waiting_approval + approval_inferred=true，按 EventWaitingApproval 推送一次；
// 子代理事件（含 PostToolUse）既不阻断判定、也不清除 approval_inferred；
// 主线程恢复进展后自动清除。
func TestAgyInferredApprovalLifecycleAndSubagentIsolation(t *testing.T) {
	e := newR627Env(t)
	ctx := e.ctx

	type barkPayload struct {
		Title string `json:"title"`
		Body  string `json:"body"`
		Group string `json:"group"`
	}
	var mu sync.Mutex
	var pushes []barkPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m barkPayload
		if json.NewDecoder(r.Body).Decode(&m) == nil {
			mu.Lock()
			pushes = append(pushes, m)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	settings, err := e.h.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings.NotifyDefault = store.NotifyConfig{
		Events: []string{notify.EventWaitingApproval},
		Bark:   &store.BarkConfig{Server: srv.URL, Key: "test-key"},
	}
	if err := e.h.SaveSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}

	sid := "conv-term-agy-1"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	t0 := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

	ingest := func(ev protocol.Event) {
		t.Helper()
		ev.Tool = protocol.ToolAgy
		ev.SessionID = sid
		if ev.ID == "" {
			ev.ID = protocol.NewID()
		}
		if err := e.h.ingest(ctx, e.dev, ev); err != nil {
			t.Fatalf("ingest %s: %v", ev.Name, err)
		}
	}

	ingest(protocol.Event{
		Name: "SessionStart", Time: t0, Cwd: "/Users/test/rollcall-squad", Terminal: "tmux main:agy-pm",
	})
	name := "agy-pm"
	if err := e.st.SetSessionName(ctx, key, &name, nil); err != nil {
		t.Fatal(err)
	}
	ingest(protocol.Event{
		Name: "UserPromptSubmit", Time: t0.Add(2 * time.Second), Prompt: "合并分支",
	})
	// 主线程发起需要终端确认的命令
	callAt := t0.Add(5 * time.Second)
	ingest(protocol.Event{
		Name: "PreToolUse", Time: callAt, ToolName: "run_command", ToolUseID: "call-merge-1", ToolBrief: "tools/check/merge.sh",
	})

	// 期间内置子代理持续活跃（SubagentStart + PreToolUse + PostToolUse），不应算作主线程有动静
	ingest(protocol.Event{
		Name: "SubagentStart", Time: callAt.Add(30 * time.Second), AgentID: "sub-1", AgentType: "self", ToolBrief: "检查合并状态",
	})
	ingest(protocol.Event{
		Name: "PreToolUse", Time: callAt.Add(60 * time.Second), AgentID: "sub-1", AgentType: "self", ToolName: "run_command", ToolUseID: "sub-call-1", ToolBrief: "git status",
	})
	ingest(protocol.Event{
		Name: "PostToolUse", Time: callAt.Add(90 * time.Second), AgentID: "sub-1", AgentType: "self", ToolName: "run_command", ToolUseID: "sub-call-1",
	})

	// 未满 2 分钟不应触发
	e.h.sweepAgyApprovals(ctx, callAt.Add(119*time.Second))
	s, err := e.st.GetSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if s.State != store.StateRunning || s.ApprovalInferred {
		t.Fatalf("未满 2 分钟不应触发推测：state=%s inferred=%v", s.State, s.ApprovalInferred)
	}

	// 满 2 分钟立即触发推测（尽管子代理在 90s 时刚有活动）
	e.h.sweepAgyApprovals(ctx, callAt.Add(2*time.Minute))
	s, err = e.st.GetSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if s.State != store.StateWaitApproval || !s.ApprovalInferred || s.WaitKind != store.WaitApproval {
		t.Fatalf("满 2 分钟应切为推测等待确认：state=%s inferred=%v wait_kind=%s", s.State, s.ApprovalInferred, s.WaitKind)
	}
	if s.StateDetail != "tools/check/merge.sh" || strings.Contains(s.StateDetail, "run_command") {
		t.Fatalf("state_detail 应只含命令内容不含工具名：%q", s.StateDetail)
	}
	if !s.StateSince.Equal(callAt) {
		t.Fatalf("state_since 应为发起时刻 %v，实际 %v", callAt, s.StateSince)
	}
	if s.Terminal != "tmux main:agy-pm" {
		t.Fatalf("session.Terminal 应为 tmux main:agy-pm，实际 %q", s.Terminal)
	}

	// 验证异步推送内容符合 D-11334 且只推一次
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(pushes)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	if len(pushes) != 1 {
		mu.Unlock()
		t.Fatalf("应收到 1 条推送，实际 %d", len(pushes))
	}
	gotPush := pushes[0]
	mu.Unlock()
	if gotPush.Title != "agy-pm 可能需要你在终端里确认" {
		t.Fatalf("推送标题不符 D-11334：%q", gotPush.Title)
	}
	for _, want := range []string{"tools/check/merge.sh", e.dev.Name, "tmux main:agy-pm", inferredApprovalNote} {
		if !strings.Contains(gotPush.Body, want) {
			t.Fatalf("推送正文缺少 %q：%q", want, gotPush.Body)
		}
	}
	if strings.Contains(gotPush.Body, "run_command") {
		t.Fatalf("推送正文不应含内部工具名 run_command：%q", gotPush.Body)
	}

	// 再次扫描不应重复推送
	e.h.sweepAgyApprovals(ctx, callAt.Add(3*time.Minute))
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	if len(pushes) != 1 {
		mu.Unlock()
		t.Fatalf("重复扫描不应重复推送，实际 %d", len(pushes))
	}
	mu.Unlock()

	// 推测生效后，子代理的 PreToolUse / PostToolUse / SubagentStop 绝不得清除 approval_inferred
	ingest(protocol.Event{
		Name: "PreToolUse", Time: callAt.Add(150 * time.Second), AgentID: "sub-1", AgentType: "self", ToolName: "run_command", ToolUseID: "sub-call-2", ToolBrief: "git diff",
	})
	ingest(protocol.Event{
		Name: "PostToolUse", Time: callAt.Add(160 * time.Second), AgentID: "sub-1", AgentType: "self", ToolName: "run_command", ToolUseID: "sub-call-2",
	})
	ingest(protocol.Event{
		Name: "SubagentStop", Time: callAt.Add(170 * time.Second), AgentID: "sub-1", AgentType: "self",
	})
	s, _ = e.st.GetSession(ctx, key)
	if s.State != store.StateWaitApproval || !s.ApprovalInferred {
		t.Fatalf("子代理 PostToolUse/SubagentStop 不得清除主线程推测等待确认：state=%s inferred=%v", s.State, s.ApprovalInferred)
	}

	// 用户在终端批准后，主线程收到 PostToolUse 自动恢复为运行中并清除推测标记
	ingest(protocol.Event{
		Name: "PostToolUse", Time: callAt.Add(4 * time.Minute), ToolName: "run_command", ToolUseID: "call-merge-1",
	})
	s, _ = e.st.GetSession(ctx, key)
	if s.State != store.StateRunning || s.ApprovalInferred || s.StateDetail != "" {
		t.Fatalf("主线程 PostToolUse 后应自动恢复：state=%s inferred=%v detail=%q", s.State, s.ApprovalInferred, s.StateDetail)
	}
}

// R-644 / D-11334：排除纸鸢自动开启会话、ks wait、提问工具、派子代理/工作流，以及非 agy 工具。
func TestAgyInferredApprovalExclusions(t *testing.T) {
	e := newR627Env(t)
	ctx := e.ctx
	t0 := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/Users/test/proj-excl", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. auto_started=true 的纸鸢托管 agy 会话不走推测
	autoSID := "conv-auto-1"
	autoKey := protocol.SessionKey(protocol.ToolAgy, autoSID)
	if err := e.st.MarkSessionAutoStarted(ctx, autoKey, protocol.ToolAgy, autoSID, e.dev.ID, pid, "/Users/test/proj-excl", roles.Dev); err != nil {
		t.Fatal(err)
	}
	_ = e.h.ingest(ctx, e.dev, protocol.Event{
		ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: autoSID, Name: "PreToolUse",
		Time: t0, ToolName: "run_command", ToolUseID: "auto-call-1", ToolBrief: "make test",
	})

	// 2. 终端 agy 但调用被排除的工具（ks wait、ask_question、invoke_subagent、run_workflow）
	exclSID := "conv-excl-1"
	exclKey := protocol.SessionKey(protocol.ToolAgy, exclSID)
	for i, tc := range []struct {
		tool, brief string
	}{
		{"run_command", "ks wait --timeout 30m"},
		{"invoke_subagent", "代码调研"},
		{"run_workflow", "批量检查"},
		{"schedule", "5m"},
	} {
		_ = e.h.ingest(ctx, e.dev, protocol.Event{
			ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: exclSID, Name: "PreToolUse",
			Time: t0.Add(time.Duration(i) * time.Second), ToolName: tc.tool, ToolUseID: "excl-" + tc.tool, ToolBrief: tc.brief,
		})
	}

	// 3. Claude Code 会话不受 agy 推测影响
	claudeSID := "conv-claude-1"
	claudeKey := protocol.SessionKey(protocol.ToolClaude, claudeSID)
	_ = e.h.ingest(ctx, e.dev, protocol.Event{
		ID: protocol.NewID(), Tool: protocol.ToolClaude, SessionID: claudeSID, Name: "PreToolUse",
		Time: t0, ToolName: "Bash", ToolUseID: "cl-call-1", ToolBrief: "make test",
	})

	e.h.sweepAgyApprovals(ctx, t0.Add(5*time.Minute))

	for _, k := range []string{autoKey, exclKey, claudeKey} {
		s, err := e.st.GetSession(ctx, k)
		if err != nil {
			t.Fatalf("GetSession %s: %v", k, err)
		}
		if s.ApprovalInferred || s.State == store.StateWaitApproval {
			t.Fatalf("会话 %s 不应被标记为推测等待确认：state=%s inferred=%v", k, s.State, s.ApprovalInferred)
		}
	}
}
