package e2e

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-470 端到端测试（真实 Hub + 真实 Daemon + WS）：
//  1. 空闲未挂 ks wait 的 agy 会话按会话名收到换班指令 -> Hub 经 WS 发 MsgWakeSession -> Daemon 触发唤醒并回执 ->
//     被唤醒会话执行 PreInvocation 收到换班指令且不误写 LastUserInputAt；
//  2. 空闲未挂 ks wait 的 Claude 会话收到换班指令 -> 明确返回「对方空闲未挂 ks wait，送不到」并进网页「待处理」；
//  3. 按不存在的会话名下发换班指令与 team tell 一致：写明未匹配名字并列出本项目可选会话名与键。
func TestRelayR470IdleWakeAndTargetNameErrorE2E(t *testing.T) {
	e := setup(t)
	cwd := t.TempDir()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	pmCID := "47000001-aaaa-bbbb-cccc-000000000001"
	idleAgyCID := "47000002-aaaa-bbbb-cccc-000000000002"
	pmKey := "agy:" + pmCID
	idleAgyKey := "agy:" + idleAgyCID
	idleClaudeKey := "claude:r470-idle-claude"
	idleClaude2Key := "claude:r470-idle-claude-2"

	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": pmCID, "workspacePath": cwd, "client": "cli"})
	hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": idleAgyCID, "workspacePath": cwd, "client": "cli"})
	hook(t, "claude", map[string]any{"session_id": "r470-idle-claude", "cwd": cwd, "hook_event_name": "SessionStart"})
	hook(t, "claude", map[string]any{"session_id": "r470-idle-claude-2", "cwd": cwd, "hook_event_name": "SessionStart"})

	e.waitFor("会话入库", func() bool {
		return e.session(pmKey).ProjectID != "" &&
			e.session(idleAgyKey).ProjectID != "" &&
			e.session(idleClaudeKey).ProjectID != "" &&
			e.session(idleClaude2Key).ProjectID != ""
	})

	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": pmKey, "role": "pm", "name": "R470主调度"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": idleAgyKey, "role": "lite", "name": "R470空闲Agy"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": idleClaudeKey, "role": "dev", "name": "R470空闲Claude"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": idleClaude2Key, "role": "dev", "name": "R470空闲Claude2"}, nil); err != nil {
		t.Fatal(err)
	}
	// 确保目标会话均处于空闲未挂 ks wait（AvailOnline）
	e.waitFor("目标会话处于空闲未待命", func() bool {
		a := e.session(idleAgyKey)
		cl := e.session(idleClaudeKey)
		cl2 := e.session(idleClaude2Key)
		return a.Name == "R470空闲Agy" && !a.Parked && a.Availability() == store.AvailOnline &&
			cl.Name == "R470空闲Claude" && !cl.Parked && cl.Availability() == store.AvailOnline &&
			cl2.Name == "R470空闲Claude2" && !cl2.Parked && cl2.Availability() == store.AvailOnline
	})

	// 1. 注入 daemon 侧唤醒钩子，验证 Hub → WS → Daemon 完整唤醒链路
	var mu sync.Mutex
	var woke []protocol.WakeSession
	e.daemon.SetWakeHandler(func(_ context.Context, q protocol.WakeSession) protocol.WakeResult {
		mu.Lock()
		woke = append(woke, q)
		mu.Unlock()
		return protocol.WakeResult{OK: true}
	})

	var agyResp struct {
		Auth struct {
			Code string `json:"code"`
		} `json:"auth"`
		Delivered     bool   `json:"delivered"`
		Woken         bool   `json:"woken"`
		Undeliverable bool   `json:"undeliverable"`
		Message       string `json:"message"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": "R470空闲Agy",
		"fresh":          true,
		"reason":         "R-470 端到端唤醒测试",
	}, &agyResp); err != nil {
		t.Fatalf("relay auth to idle agy failed: %v", err)
	}
	if !agyResp.Delivered || !agyResp.Woken || agyResp.Undeliverable {
		t.Fatalf("expected idle agy woken, got %+v", agyResp)
	}
	mu.Lock()
	if len(woke) != 1 || woke[0].SessionKey != idleAgyKey || woke[0].SessionID != idleAgyCID || !strings.Contains(woke[0].Prompt, agyResp.Auth.Code) {
		t.Fatalf("unexpected daemon wake calls: %+v", woke)
	}
	wakePrompt := woke[0].Prompt
	mu.Unlock()

	// 模拟 agy -r -p 唤醒后触发 PreInvocation hook，确认换班指令通过 hook 送达且不误写 LastUserInputAt
	injected := hookAgy(t, "PreInvocation", map[string]any{
		"hookEventName":  "PreInvocation",
		"conversationId": idleAgyCID,
		"workspacePath":  cwd,
		"prompt":         wakePrompt,
	})
	if !strings.Contains(injected, agyResp.Auth.Code) {
		t.Fatalf("expected woken agy PreInvocation to receive relay directive %s, got %q", agyResp.Auth.Code, injected)
	}
	e.waitFor("被唤醒会话进入运行中且未误写 LastUserInputAt", func() bool {
		s := e.session(idleAgyKey)
		return s.State == store.StateRunning && s.LastUserInputAt == nil
	})

	// 2. 空闲未挂 ks wait 的 Claude 会话 -> 明确告知「对方空闲未挂 ks wait，送不到」并进网页待处理
	var claudeResp struct {
		Auth struct {
			Code string `json:"code"`
		} `json:"auth"`
		Delivered     bool   `json:"delivered"`
		Undeliverable bool   `json:"undeliverable"`
		InboxCode     string `json:"inbox_code"`
		Message       string `json:"message"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": "R470空闲Claude",
		"fresh":          true,
		"reason":         "无法自动唤醒测试",
	}, &claudeResp); err != nil {
		t.Fatalf("relay auth to idle claude failed: %v", err)
	}
	if claudeResp.Delivered || !claudeResp.Undeliverable || claudeResp.InboxCode == "" || !strings.Contains(claudeResp.Message, "对方空闲未挂 ks wait，送不到") {
		t.Fatalf("expected explicit undeliverable response for idle claude, got %+v", claudeResp)
	}
	var decResp struct {
		Decisions []store.Decision `json:"decisions"`
	}
	e.call("GET", "/api/decisions?status=pending", nil, &decResp)
	foundInbox := false
	for _, d := range decResp.Decisions {
		if d.Code == claudeResp.InboxCode && d.RequestKind == store.RequestRelayUndeliverable && strings.Contains(d.Question, claudeResp.Auth.Code) {
			foundInbox = true
			break
		}
	}
	if !foundInbox {
		t.Fatalf("expected undeliverable decision %s (request_kind=%s) in pending inbox, got %+v", claudeResp.InboxCode, store.RequestRelayUndeliverable, decResp.Decisions)
	}

	// 用户在待处理中选「暂不换班」-> 拒绝换班授权并撤回已下发的 KindRole 指令，目标会话随后发消息不再收到换班指令
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": claudeResp.InboxCode, "answer": "暂不换班"}},
	}, nil)
	e.waitFor("暂不换班后撤回下行换班指令", func() bool {
		var d store.Decision
		e.call("GET", "/api/decisions/"+claudeResp.InboxCode, nil, &d)
		return d.Status == store.DecAnswered
	})
	claudeCtxAfterReject := hook(t, "claude", map[string]any{
		"session_id":      "r470-idle-claude",
		"cwd":             cwd,
		"hook_event_name": "UserPromptSubmit",
		"prompt":          "继续原本的工作",
		"prompt_id":       "p-after-reject",
	})
	if strings.Contains(claudeCtxAfterReject, claudeResp.Auth.Code) {
		t.Fatalf("retracted relay directive %s must not be injected after user chose 暂不换班, got %q", claudeResp.Auth.Code, claudeCtxAfterReject)
	}
	// 再测目标会话自行换班后自动关闭待处理中的不可送达条目
	var claudeResp2 struct {
		Auth struct {
			Code string `json:"code"`
		} `json:"auth"`
		Undeliverable bool   `json:"undeliverable"`
		InboxCode     string `json:"inbox_code"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": "R470空闲Claude2",
		"fresh":          true,
		"reason":         "自行换班自动关闭测试",
	}, &claudeResp2); err != nil {
		t.Fatalf("second relay auth to idle claude2 failed: %v", err)
	}
	if !claudeResp2.Undeliverable || claudeResp2.InboxCode == "" {
		t.Fatalf("expected second undeliverable inbox code, got %+v", claudeResp2)
	}
	// Claude2 会话执行 ks relay --fresh --auth <code2>（自行换班）-> 自动关闭待处理决策
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{
		"session_key": idleClaude2Key,
		"fresh":       true,
		"auth":        claudeResp2.Auth.Code,
	}, nil); err != nil {
		t.Fatalf("self relay with auth failed: %v", err)
	}
	e.waitFor("自行换班后自动关闭不可送达待处理", func() bool {
		var d store.Decision
		e.call("GET", "/api/decisions/"+claudeResp2.InboxCode, nil, &d)
		return d.Status == store.DecClosed
	})

	// 3. 按不存在的会话名下发换班指令 & team tell -> 均写明没匹配上的名字并列出本项目可选会话名与键
	errRelay := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": "不存在的会话",
		"fresh":          true,
	}, nil)
	if errRelay == nil {
		t.Fatal("expected error for unknown relay target name")
	}
	for _, want := range []string{"没有叫「不存在的会话」的在线会话", "本项目可选会话", "R470空闲Agy", idleAgyKey, "R470空闲Claude", idleClaudeKey} {
		if !strings.Contains(errRelay.Error(), want) {
			t.Fatalf("relay unknown target error missing %q: %v", want, errRelay)
		}
	}

	errTell := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": pmKey,
		"to":          "不存在的会话",
		"text":        "测试一致性",
	}, nil)
	if errTell == nil {
		t.Fatal("expected error for unknown team tell target name")
	}
	for _, want := range []string{"没有叫「不存在的会话」的在线会话", "本项目可选会话", "R470空闲Agy", idleAgyKey, "R470空闲Claude", idleClaudeKey} {
		if !strings.Contains(errTell.Error(), want) {
			t.Fatalf("team tell unknown target error missing %q: %v", want, errTell)
		}
	}
}
