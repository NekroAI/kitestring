package e2e

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
)

// R-426：通用上下文分级预警与自主换班接力端到端测试。
// 覆盖：usageScanner 实时上下文同步、低于预警线硬门禁、3 档去重提醒、定向交接单 H-x、
// 轻接入 lite 原子过户（身份/会话名/锁定在线/待送达消息）、旧会话退场解除 Stop 拦截、旧键重定向。
func TestContextRelayE2E(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	oldCID := "11223344-aaaa-bbbb-cccc-000000000001"
	newCID := "55667788-aaaa-bbbb-cccc-000000000002"
	oldKey := "agy:" + oldCID
	newKey := "agy:" + newCID
	peerKey := "claude:relay-peer"

	tp := filepath.Join(t.TempDir(), "transcript.jsonl")
	appendAgyStep := func(step, in, cr, cw int) {
		t.Helper()
		f, err := os.OpenFile(tp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		line, _ := json.Marshal(map[string]any{
			"step_index":         step,
			"source":             "MODEL",
			"type":               "RESPONSE",
			"model":              "gemini-4-neon-high",
			"created_at":         time.Now().UTC().Format(time.RFC3339Nano),
			"input_tokens":       in,
			"cache_read_tokens":  cr,
			"cache_write_tokens": cw,
			"output_tokens":      200,
		})
		_, _ = f.Write(append(line, '\n'))
	}

	// 启动旧会话（agy）、新会话（agy）与同伴会话（claude）
	appendAgyStep(1, 50_000, 100_000, 10_000) // 160k < 240k 预警线
	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": oldCID, "workspacePath": cwd, "transcriptPath": tp, "client": "cli"})
	hookAgy(t, "PreInvocation", map[string]any{"hookEventName": "PreInvocation", "conversationId": oldCID, "workspacePath": cwd, "transcriptPath": tp, "initialNumSteps": 1})
	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": newCID, "workspacePath": cwd, "client": "cli"})
	hookAgy(t, "PreInvocation", map[string]any{"hookEventName": "PreInvocation", "conversationId": newCID, "workspacePath": cwd, "initialNumSteps": 1})
	hook(t, "claude", map[string]any{"session_id": "relay-peer", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "协作", "prompt_id": "p0"})

	e.waitFor("会话入库", func() bool {
		return e.session(oldKey).ProjectID != "" && e.session(newKey).ProjectID != "" && e.session(peerKey).ProjectID != ""
	})

	// 旧会话设轻接入 lite + 名字 + 锁定在线
	name := "接力主线"
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": oldKey, "role": "lite", "name": name}, nil); err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/sessions/"+oldKey+"/keep-online", map[string]any{"minutes": 180}, nil)

	// 1. 触发一次本地 context sync（160k < 240k）-> Hub 收到实时上下文，但硬门禁拒绝自主换班
	if err := c.Do(ctx, "POST", "/context/sync?session="+url.QueryEscape(oldKey), nil, nil); err != nil {
		t.Fatal(err)
	}
	e.waitFor("Hub 同步到 160k 上下文", func() bool {
		return e.session(oldKey).ContextTokens == 160_000
	})
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{"session_key": oldKey, "doing": "过早换班"}, nil); err == nil || !strings.Contains(err.Error(), "240000") {
		t.Fatalf("低于预警线应被硬门禁拒绝，收到：%v", err)
	}

	// 2. 上下文跨过建议线（310k）：同步后 hook 注入建议线提醒（第 2 级），同级去重，永不阻断
	appendAgyStep(2, 20_000, 280_000, 10_000) // 310k
	if err := c.Do(ctx, "POST", "/context/sync?session="+url.QueryEscape(oldKey), nil, nil); err != nil {
		t.Fatal(err)
	}
	e.waitFor("Hub 同步到 310k 上下文", func() bool {
		return e.session(oldKey).ContextTokens == 310_000
	})
	hookOut := hookAgy(t, "PostInvocation", map[string]any{"hookEventName": "PostInvocation", "conversationId": oldCID, "workspacePath": cwd})
	if !strings.Contains(hookOut, "上下文换班建议") {
		t.Fatalf("达到建议线应注入第 2 级提醒，收到：%s", hookOut)
	}
	hookOut2 := hookAgy(t, "PostInvocation", map[string]any{"hookEventName": "PostInvocation", "conversationId": oldCID, "workspacePath": cwd})
	if strings.Contains(hookOut2, "上下文换班建议") {
		t.Fatalf("同级提醒应去重，收到：%s", hookOut2)
	}

	// 3. 发起定向交接单 H-1 成功
	var created struct {
		Handoff struct {
			Code string `json:"code"`
		} `json:"handoff"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{
		"session_key": oldKey,
		"doing":       "完成端到端换班测试",
		"caveats":     "勿关闭旧窗口",
	}, &created); err != nil {
		t.Fatalf("发起交接单失败：%v", err)
	}
	if created.Handoff.Code != "H-1" {
		t.Fatalf("期望 H-1，收到 %q", created.Handoff.Code)
	}

	// 4. 新会话接棒 H-1
	var taken struct {
		Role          string `json:"role"`
		Name          string `json:"name"`
		KeepOnlineSet bool   `json:"keep_online_set"`
		Prompt        string `json:"prompt"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/H-1/takeover", map[string]any{
		"session_key": newKey,
		"conv_id":     newCID,
		"title":       "接力主线 · 接班 #1",
		"tool":        "agy",
	}, &taken); err != nil {
		t.Fatalf("接棒失败：%v", err)
	}
	if taken.Role != "lite" || taken.Name != name || !taken.KeepOnlineSet {
		t.Fatalf("接棒过户不完整：%+v", taken)
	}

	// 5. 旧会话已卸下身份与锁定在线，Stop hook 不再拦截（放行 allow）
	e.waitFor("旧会话状态已退场且 Stop 不再拦截", func() bool {
		out := hookAgy(t, "Stop", map[string]any{"hookEventName": "Stop", "conversationId": oldCID, "workspacePath": cwd})
		return strings.Contains(out, `"decision":"allow"`)
	})

	// 6. 同伴继续发给旧会话键 -> 自动重定向给新会话
	var tellOut struct {
		To      string `json:"to"`
		Message string `json:"message"`
	}
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": peerKey,
		"to":          oldKey,
		"text":        "接班后继续推进",
	}, &tellOut); err != nil {
		t.Fatalf("旧键重定向 team_tell 失败：%v", err)
	}
	if tellOut.To != newKey || !strings.Contains(tellOut.Message, "已自动重定向") {
		t.Fatalf("期望重定向给 %s，收到 %+v", newKey, tellOut)
	}
}
