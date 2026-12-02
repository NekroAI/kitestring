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
	appendAgyStep(1, 30_000, 80_000, 10_000) // 120k < 150k 预警线（D-5932）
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

	// 1. 触发一次本地 context sync（120k < 150k）-> 同步确认写入 Hub，无需 waitFor 碰运气，硬门禁立刻拒绝自主换班（R-427、D-5932）
	var sync1 struct {
		Used   int  `json:"used"`
		Synced bool `json:"synced"`
	}
	if err := c.Do(ctx, "POST", "/context/sync?session="+url.QueryEscape(oldKey), nil, &sync1); err != nil {
		t.Fatal(err)
	}
	if !sync1.Synced || sync1.Used != 120_000 || e.session(oldKey).ContextTokens != 120_000 {
		t.Fatalf("期望 /context/sync 同步确认 120k 落库，sync=%+v hub=%d", sync1, e.session(oldKey).ContextTokens)
	}
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{"session_key": oldKey, "doing": "过早换班"}, nil); err == nil || !strings.Contains(err.Error(), "150000") {
		t.Fatalf("低于预警线应被硬门禁拒绝，收到：%v", err)
	}

	// 2. 上下文跨过建议线（310k）：同步确认写入 Hub 后无需 waitFor 立刻可过门禁；hook 注入第 2 级建议提醒且同级去重
	appendAgyStep(2, 20_000, 280_000, 10_000) // 310k
	var sync2 struct {
		Used   int  `json:"used"`
		Synced bool `json:"synced"`
	}
	if err := c.Do(ctx, "POST", "/context/sync?session="+url.QueryEscape(oldKey), nil, &sync2); err != nil {
		t.Fatal(err)
	}
	if !sync2.Synced || sync2.Used != 310_000 || e.session(oldKey).ContextTokens != 310_000 {
		t.Fatalf("期望 /context/sync 同步确认 310k 落库，sync=%+v hub=%d", sync2, e.session(oldKey).ContextTokens)
	}
	hookOut := hookAgy(t, "PostInvocation", map[string]any{"hookEventName": "PostInvocation", "conversationId": oldCID, "workspacePath": cwd})
	if !strings.Contains(hookOut, "上下文换班建议") {
		t.Fatalf("达到建议线应注入第 2 级提醒，收到：%s", hookOut)
	}
	hookOut2 := hookAgy(t, "PostInvocation", map[string]any{"hookEventName": "PostInvocation", "conversationId": oldCID, "workspacePath": cwd})
	if strings.Contains(hookOut2, "上下文换班建议") {
		t.Fatalf("同级提醒应去重，收到：%s", hookOut2)
	}

	// 2.5 模拟残留子任务拦截与 manage_subagents kill_all 收口恢复（R-427）
	ghostCID := "99990000-aaaa-bbbb-cccc-000000000099"
	hookAgy(t, "PostToolUse", map[string]any{
		"hookEventName": "PostToolUse", "conversationId": oldCID, "workspacePath": cwd,
		"tool_name":     "invoke_subagent",
		"tool_input":    map[string]any{"Role": "幽灵排查子任务", "TypeName": "research"},
		"tool_response": map[string]any{"conversationId": ghostCID},
	})
	e.waitFor("Hub 记录子任务运行中", func() bool {
		return len(e.session(oldKey).Tasks) > 0
	})
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{"session_key": oldKey, "doing": "应被子任务拦截"}, nil); err == nil || !strings.Contains(err.Error(), "子任务") {
		t.Fatalf("活跃子任务应拦截普通交班，收到：%v", err)
	}
	hookAgy(t, "PostToolUse", map[string]any{
		"hookEventName": "PostToolUse", "conversationId": oldCID, "workspacePath": cwd,
		"tool_name":  "manage_subagents",
		"tool_input": map[string]any{"Action": "kill_all"},
	})
	e.waitFor("manage_subagents kill_all 清空 Hub 子任务", func() bool {
		return len(e.session(oldKey).Tasks) == 0
	})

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

func TestRelayFreshCardBoundaryAndExemptE2E(t *testing.T) {
	e := setup(t)
	cwd := t.TempDir()
	ctx := context.Background()
	c := client.New(10 * time.Second)

	pmCID := "aaaa1111-1111-1111-1111-000000000001"
	devCID := "bbbb2222-2222-2222-2222-000000000002"
	newCID := "cccc3333-3333-3333-3333-000000000003"
	pmKey := "agy:" + pmCID
	devKey := "agy:" + devCID
	newKey := "agy:" + newCID

	tp := filepath.Join(t.TempDir(), "new-transcript.jsonl")
	appendStep := func(step, in, cr, cw int) {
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
	appendStep(1, 20_000, 50_000, 10_000) // 80k < 150k

	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": pmCID, "workspacePath": cwd, "client": "cli"})
	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": devCID, "workspacePath": cwd, "client": "cli"})
	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": newCID, "workspacePath": cwd, "transcriptPath": tp, "client": "cli"})
	hookAgy(t, "PreInvocation", map[string]any{"hookEventName": "PreInvocation", "conversationId": newCID, "workspacePath": cwd, "transcriptPath": tp, "initialNumSteps": 1})

	e.waitFor("三个会话入库", func() bool {
		return e.session(pmKey).ProjectID != "" && e.session(devKey).ProjectID != "" && e.session(newKey).ProjectID != ""
	})

	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": pmKey, "role": "pm", "name": "总控-1"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": devKey, "role": "dev", "name": "开发-卡边界"}, nil); err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/sessions/"+devKey+"/keep-online", map[string]any{"minutes": 240}, nil)

	// 1. 开发自己无授权发起 --fresh（0 < 150k）：必须被门禁拦截
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{
		"session_key": devKey,
		"fresh":       true,
		"git_clean":   true,
	}, nil); err == nil || !strings.Contains(err.Error(), "150000") {
		t.Fatalf("无授权自发早换班应被拦截，收到：%v", err)
	}

	// 2. 主调度签发换班授权 RA-x -> 开发带授权发起 --fresh 合法免过门禁并记为 card_boundary
	var authOut struct {
		Auth struct {
			Code string `json:"code"`
		} `json:"auth"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": devKey,
		"fresh":          true,
		"task":           "执行下一张卡 R-438",
		"reason":         "R-437 已通过验收",
	}, &authOut); err != nil {
		t.Fatalf("主调度签发授权失败：%v", err)
	}
	var created struct {
		Handoff struct {
			Code   string `json:"code"`
			Reason string `json:"reason"`
			Fresh  bool   `json:"fresh"`
		} `json:"handoff"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{
		"session_key": devKey,
		"fresh":       true,
		"auth":        authOut.Auth.Code,
		"git_clean":   true,
	}, &created); err != nil {
		t.Fatalf("带主调度授权的 --fresh 应免过预警线门禁：%v", err)
	}
	if !created.Handoff.Fresh || created.Handoff.Reason != "card_boundary" {
		t.Fatalf("期望 fresh=true reason=card_boundary，收到：%+v", created.Handoff)
	}

	// 3. 新会话接棒：过户锁定在线并从旧会话解除，精简输出带新任务
	var taken struct {
		KeepOnlineSet bool   `json:"keep_online_set"`
		Prompt        string `json:"prompt"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/"+created.Handoff.Code+"/takeover", map[string]any{
		"session_key": newKey,
		"conv_id":     newCID,
		"tool":        "agy",
	}, &taken); err != nil {
		t.Fatalf("接棒失败：%v", err)
	}
	if !taken.KeepOnlineSet || !strings.Contains(taken.Prompt, "执行下一张卡 R-438") {
		t.Fatalf("接棒输出或锁定在线过户异常：keep=%v prompt=%s", taken.KeepOnlineSet, taken.Prompt)
	}
	if e.session(devKey).KeepOnlineUntil != nil || e.session(newKey).KeepOnlineUntil == nil {
		t.Fatalf("锁定在线应过户至新会话并从旧会话解除：old=%v new=%v", e.session(devKey).KeepOnlineUntil, e.session(newKey).KeepOnlineUntil)
	}

	// 4. 网页设置长任务豁免 -> 下发到 daemon -> 上下文涨到 420k 也不发换班催促；取消豁免后立刻恢复提醒
	e.call("POST", "/api/sessions/"+newKey+"/relay-exempt", map[string]any{"minutes": 180, "reason": "复杂跨模块长任务"}, nil)
	e.waitFor("Hub 写入长任务豁免", func() bool {
		return e.session(newKey).RelayExemptUntil != nil
	})
	appendStep(2, 20_000, 390_000, 10_000) // 420k >= 400k 上限线
	if err := c.Do(ctx, "POST", "/context/sync?session="+url.QueryEscape(newKey), nil, nil); err != nil {
		t.Fatal(err)
	}
	// 等待 WS 推送 MsgRelayExempt 生效后，PostInvocation 不应包含任何换班催促
	time.Sleep(150 * time.Millisecond)
	outExempt := hookAgy(t, "PostInvocation", map[string]any{"hookEventName": "PostInvocation", "conversationId": newCID, "workspacePath": cwd})
	if strings.Contains(outExempt, "上下文") && strings.Contains(outExempt, "ks relay") {
		t.Fatalf("长任务豁免期间不应发换班催促，收到：%s", outExempt)
	}

	// 取消长任务豁免后，下一次 PostInvocation 立即发出上限线提醒
	e.call("POST", "/api/sessions/"+newKey+"/relay-exempt", map[string]any{"clear": true}, nil)
	e.waitFor("取消豁免后恢复上限线提醒", func() bool {
		out := hookAgy(t, "PostInvocation", map[string]any{"hookEventName": "PostInvocation", "conversationId": newCID, "workspacePath": cwd})
		return strings.Contains(out, "上下文达上限强提示")
	})
}
