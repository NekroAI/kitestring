package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-421：工作台会话右键锁定在线与续期（全工具与轻接入通用）。
// 覆盖：Claude 轻接入、Codex 无身份、Antigravity（agy）无身份、常驻 PM 豁免空等下线、续期、取消、停下自动清除、DSH 拒绝。
func TestKeepOnlineSession(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	// 准备 4 个会话：Claude 轻接入、Codex 无身份、Antigravity 无身份、Claude PM
	hook(t, "claude", map[string]any{"session_id": "ko-lite", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "干活", "prompt_id": "p0"})
	hook(t, "codex", map[string]any{"session_id": "ko-codex", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "干活", "turn_id": "t0"})
	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": "ko-agy", "workspacePath": cwd, "client": "cli"})
	hookAgy(t, "PreInvocation", map[string]any{"hookEventName": "PreInvocation", "conversationId": "ko-agy", "workspacePath": cwd, "initialNumSteps": 1})
	hook(t, "claude", map[string]any{"session_id": "ko-pm", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})

	e.waitFor("会话入库", func() bool {
		return e.session("claude:ko-lite").ProjectID != "" &&
			e.session("codex:ko-codex").ProjectID != "" &&
			e.session("agy:ko-agy").ProjectID != "" &&
			e.session("claude:ko-pm").ProjectID != ""
	})
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:ko-lite", "role": "lite"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:ko-pm", "role": "pm"}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. 轻接入 Claude 会话：锁定在线后，Stop 连续 2 次拦下（跳过轻接入每轮只拦一次），ks wait 超时带 KeepOnlineUntil
	var koOut struct {
		KeepOnlineUntil time.Time `json:"keep_online_until"`
		NextTurn        bool      `json:"next_turn"`
	}
	e.call("POST", "/api/sessions/claude:ko-lite/keep-online", map[string]any{"minutes": 120}, &koOut)
	if koOut.KeepOnlineUntil.IsZero() {
		t.Fatal("锁定后应返回 KeepOnlineUntil")
	}
	var out string
	e.waitFor("轻接入锁定同步到 daemon 并拦 Stop", func() bool {
		out = hook(t, "claude", map[string]any{"session_id": "ko-lite", "cwd": cwd, "hook_event_name": "Stop"})
		return strings.Contains(out, `"decision":"block"`) && strings.Contains(out, "锁定在线")
	})
	// 第 2 次 Stop 仍然被拦（证明跳过轻接入单次限制）
	out2 := hook(t, "claude", map[string]any{"session_id": "ko-lite", "cwd": cwd, "hook_event_name": "Stop"})
	if !strings.Contains(out2, `"decision":"block"`) || !strings.Contains(out2, "锁定在线") {
		t.Fatalf("锁定期内轻接入第 2 次 Stop 应继续被拦：%s", out2)
	}
	// 续期 4 小时
	firstUntil := koOut.KeepOnlineUntil
	e.call("POST", "/api/sessions/claude:ko-lite/keep-online", map[string]any{"minutes": 240, "extend": true}, &koOut)
	if diff := koOut.KeepOnlineUntil.Sub(firstUntil); diff < 3*time.Hour+59*time.Minute || diff > 4*time.Hour+time.Minute {
		t.Fatalf("续期 4 小时后截止时间不对：first=%v next=%v", firstUntil, koOut.KeepOnlineUntil)
	}
	// ks wait 超时后返回 KeepOnlineUntil
	var waitRes daemon.WaitResult
	if err := c.Do(ctx, "GET", "/wait?session_key=claude:ko-lite&timeout=1s", nil, &waitRes); err != nil {
		t.Fatal(err)
	}
	if waitRes.Reason != "timeout" || waitRes.KeepOnlineUntil == "" {
		t.Fatalf("锁定期内 /wait 超时应返回 KeepOnlineUntil：%+v", waitRes)
	}
	// 取消锁定后，轻接入恢复原规则（本轮已超时，Stop 放行）
	e.call("POST", "/api/sessions/claude:ko-lite/keep-online", map[string]any{"clear": true}, nil)
	e.waitFor("取消锁定同步到 daemon 后 Stop 放行", func() bool {
		return !strings.Contains(hook(t, "claude", map[string]any{"session_id": "ko-lite", "cwd": cwd, "hook_event_name": "Stop"}), `"decision":"block"`)
	})

	// 2. Codex 无身份会话：锁定在线返回 decision: block（前台运行 ks wait）
	e.call("POST", "/api/sessions/codex:ko-codex/keep-online", map[string]any{"minutes": 120}, nil)
	e.waitFor("Codex 无身份锁定后 Stop 拦下", func() bool {
		out = hook(t, "codex", map[string]any{"session_id": "ko-codex", "cwd": cwd, "hook_event_name": "Stop"})
		return strings.Contains(out, `"decision":"block"`) && strings.Contains(out, "在前台运行 ks wait")
	})

	// 3. Antigravity（agy）无身份会话：锁定在线返回 decision: continue（带 run_command 后台指引），取消后放行 allow
	e.call("POST", "/api/sessions/agy:ko-agy/keep-online", map[string]any{"minutes": 120}, nil)
	e.waitFor("Antigravity 锁定后 Stop 返回 decision:continue", func() bool {
		out = hookAgy(t, "Stop", map[string]any{"hookEventName": "Stop", "conversationId": "ko-agy", "workspacePath": cwd})
		return strings.Contains(out, `"decision":"continue"`) && strings.Contains(out, "WaitMsBeforeAsync=500")
	})
	e.call("POST", "/api/sessions/agy:ko-agy/keep-online", map[string]any{"clear": true}, nil)
	e.waitFor("Antigravity 取消锁定后 Stop 返回 allow", func() bool {
		out = hookAgy(t, "Stop", map[string]any{"hookEventName": "Stop", "conversationId": "ko-agy", "workspacePath": cwd})
		return strings.Contains(out, `"decision":"allow"`)
	})

	// 4. 常驻 PM 锁定在线后：豁免空等下线；停下会话时自动清除锁定并同步给 daemon
	e.call("POST", "/api/sessions/claude:ko-pm/keep-online", map[string]any{"minutes": 120}, nil)
	if err := e.store.MarkIdleWait(ctx, "claude:ko-pm", time.Now().Add(-8*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var wc struct {
		Offline         bool   `json:"offline"`
		KeepOnlineUntil string `json:"keep_online_until"`
	}
	if err := c.Do(ctx, "GET", "/wait/check?session_key=claude:ko-pm&after=timeout", nil, &wc); err != nil {
		t.Fatal(err)
	}
	if wc.Offline || wc.KeepOnlineUntil == "" {
		t.Fatalf("常驻 PM 锁定期内应豁免空等下线：%+v", wc)
	}
	e.call("POST", "/api/sessions/claude:ko-pm/stop", nil, nil)
	if pm := e.session("claude:ko-pm"); pm.StoppedAt == nil || pm.KeepOnlineUntil != nil {
		t.Fatalf("停下会话应自动清除 keep_online_until：stopped=%v keep=%v", pm.StoppedAt, pm.KeepOnlineUntil)
	}

	// 5. DSH 会话拒绝锁定在线
	dev, _ := e.store.ListDevices(ctx)
	now := time.Now().UTC()
	if err := e.store.SaveSession(ctx, store.Session{
		Key: "dsh:ko-dsh", Tool: "dsh", SessionID: "ko-dsh", DeviceID: dev[0].ID,
		State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now,
	}); err != nil {
		t.Fatal(err)
	}
	if code := e.callStatus("POST", "/api/sessions/dsh:ko-dsh/keep-online", map[string]any{"minutes": 120}); code != 400 {
		t.Fatalf("DSH 会话锁定应返回 400：%d", code)
	}
}
