package e2e

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-429：验证 Antigravity 子任务在首条 PreInvocation 带 prompt 抢跑、share/branch worktree、
// 以及携带 rootConversationId 时均不会泄露成工作台顶层会话，且极端抢跑误建空壳后收到 SubagentStart 能自动回收。
func TestAgySubagentNoLeakAndReclaimE2E(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(10 * time.Second)
	ctx := context.Background()

	sendAgy := func(event string, payload map[string]any, env map[string]string) {
		t.Helper()
		var resp protocol.HookResponse
		if err := c.Do(ctx, "POST", "/hook", protocol.HookRequest{
			Tool: protocol.ToolAgy, Event: event, Payload: payload, Env: env,
		}, &resp); err != nil {
			t.Fatal(err)
		}
	}

	parentCID := "11111111-2222-3333-4444-555555555500"
	parentKey := protocol.SessionKey(protocol.ToolAgy, parentCID)
	childRace := "11111111-2222-3333-4444-555555555501"
	childWT := "11111111-2222-3333-4444-555555555502"
	childRoot := "11111111-2222-3333-4444-555555555503"

	// 1. 父会话启动
	sendAgy("SessionStart", map[string]any{"conversationId": parentCID, "cwd": cwd}, nil)
	sendAgy("PreInvocation", map[string]any{"conversationId": parentCID, "cwd": cwd, "lastUserInput": "开始派发子任务"}, nil)
	e.waitFor("父会话入库", func() bool { return e.session(parentKey).State == store.StateRunning })
	origProjectID := e.session(parentKey).ProjectID
	origCwd := e.session(parentKey).Cwd

	// 2. 派发子任务 #1（share/branch worktree 竞态：无 rootConversationId，子任务带 prompt 抢跑先于 PostToolUse 到达）
	sendAgy("PreToolUse", map[string]any{
		"conversationId": parentCID, "cwd": cwd,
		"toolCall": map[string]any{
			"id":   "call_sub_race",
			"name": "invoke_subagent",
			"args": map[string]any{"Role": "Worktree Worker", "TypeName": "self", "Workspace": "share", "Prompt": "在独立 worktree 中修复缺陷"},
		},
	}, nil)
	sendAgy("SessionStart", map[string]any{"conversationId": childRace, "cwd": "/tmp/some-worktree"}, nil)
	sendAgy("PreInvocation", map[string]any{
		"conversationId": childRace, "cwd": "/tmp/some-worktree",
		"prompt": "在独立 worktree 中修复缺陷", "initialNumSteps": float64(1),
	}, nil)
	sendAgy("PostToolUse", map[string]any{
		"conversationId": parentCID, "cwd": cwd,
		"toolCall": map[string]any{"id": "call_sub_race", "name": "invoke_subagent", "args": map[string]any{"Role": "Worktree Worker"}},
	}, nil)

	// 3. 派发子任务 #2（ANTIGRAVITY_ROOT_CONVERSATION_ID 黄金信号）
	sendAgy("SessionStart", map[string]any{"conversationId": childRoot, "cwd": cwd}, map[string]string{"ANTIGRAVITY_ROOT_CONVERSATION_ID": parentCID})
	sendAgy("PreInvocation", map[string]any{"conversationId": childRoot, "cwd": cwd, "prompt": "带 rootConversationId 的任务"}, map[string]string{"ANTIGRAVITY_ROOT_CONVERSATION_ID": parentCID})

	// 4. 派发子任务 #3（worktree 路径嵌含父会话 UUID，无 pending 无 rootConversationId）
	sendAgy("PreInvocation", map[string]any{
		"conversationId": childWT,
		"cwd":            "/Users/test/.gemini/antigravity-cli/worktrees/" + parentCID + "/subagent-Branch-Worker-self-1",
		"prompt":         "branch worktree 任务",
	}, nil)

	e.waitFor("三个子任务均归属父会话", func() bool {
		return e.session(parentKey).Subagents == 3
	})

	// 校验工作台活跃列表仅包含父会话，绝不包含任何泄露子任务顶层卡片，且父会话项目/目录未被 worktree 子任务覆盖
	list, err := e.store.ListSessions(ctx, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Key != parentKey {
		t.Fatalf("expected only parent session in workbench list, got %d sessions: %+v", len(list), list)
	}
	if list[0].ProjectID != origProjectID || list[0].Cwd != origCwd {
		t.Fatalf("worktree subagent must NOT overwrite parent project/cwd: got (%q, %q), want (%q, %q)", list[0].ProjectID, list[0].Cwd, origProjectID, origCwd)
	}

	// 5. 兜底验证：若外部极端抢跑先建了一个无角色空壳顶层会话，收到父会话 SubagentStart 后 Hub 自动回收
	leakedCID := "11111111-2222-3333-4444-555555555504"
	leakedKey := protocol.SessionKey(protocol.ToolAgy, leakedCID)
	sendAgy("SessionStart", map[string]any{"conversationId": leakedCID, "cwd": cwd}, nil)
	sendAgy("PreInvocation", map[string]any{"conversationId": leakedCID, "cwd": cwd, "lastUserInput": "极端抢跑空壳"}, nil)
	e.waitFor("极端空壳先入库", func() bool { return e.session(leakedKey).State == store.StateRunning })

	// 随后父会话确认该 child 归属并上报 SubagentStart
	sendAgy("PreToolUse", map[string]any{
		"conversationId": parentCID, "cwd": cwd,
		"toolCall": map[string]any{
			"id":   "call_sub_reclaim",
			"name": "invoke_subagent",
			"args": map[string]any{"Role": "Reclaim Check", "TypeName": "self"},
		},
	}, nil)
	sendAgy("PostToolUse", map[string]any{
		"conversationId": parentCID, "cwd": cwd,
		"toolCall":      map[string]any{"id": "call_sub_reclaim", "name": "invoke_subagent", "args": map[string]any{"Role": "Reclaim Check"}},
		"tool_response": map[string]any{"conversationId": leakedCID},
	}, nil)

	e.waitFor("Hub 自动回收泄露空壳", func() bool {
		s, err := e.store.GetSession(ctx, leakedKey)
		return err == nil && s.Background && s.State == store.StateEnded
	})

	listAfter, err := e.store.ListSessions(ctx, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(listAfter) != 1 || listAfter[0].Key != parentKey {
		t.Fatalf("expected reclaimed shell gone from workbench list, got %d sessions", len(listAfter))
	}
}
