package daemon

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-438：验证 daemon 侧两处关键机制：
//  1. agy.go 折叠 relay 自动拉起首轮 prompt 标记为 SourceRelay、/resume 标记为 resume，避免误写 last_user_input_at；
//  2. stopNotice 在运行中会话结束本轮（Stop）时拦截并喂入未送达的换班指令（KindRole / RelayDirectiveQuestion），
//     且记录送达后第二次 Stop 不再重复拦截。
func TestDaemonR438AgyRelayPromptAndStopNotice(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "daemon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()
	d := &Daemon{
		q:      q,
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		kick:   make(chan struct{}, 2),
		roles:  map[string]string{},
		latest: map[string]string{},
	}

	// 1. agy relay 自动拉起首轮 prompt -> SourceRelay
	key1 := "agy:11111111-2222-3333-4444-555555555555"
	relayPrompt := "你是「研发-1 · 接班 #1」的干净接班会话（定向交接单 H-42，--fresh 模式）。请立即执行以下命令完成接棒：\nks takeover --handoff H-42"
	d.mu.Lock()
	fold1 := d.foldAgyPreInvocationLocked(key1, "100@t1", map[string]any{"prompt": relayPrompt}, "")
	d.mu.Unlock()
	if fold1.event != "UserPromptSubmit" || fold1.source != protocol.SourceRelay {
		t.Fatalf("expected relay auto-spawn first prompt folded as SourceRelay, got %+v", fold1)
	}

	// /resume 命令 -> source=resume
	key2 := "agy:22222222-2222-3333-4444-555555555555"
	d.mu.Lock()
	fold2 := d.foldAgyPreInvocationLocked(key2, "101@t1", map[string]any{"prompt": "/resume 12345678"}, "")
	d.mu.Unlock()
	if fold2.event != "UserPromptSubmit" || fold2.source != "resume" {
		t.Fatalf("expected /resume folded as source=resume, got %+v", fold2)
	}

	// 2. stopNotice 拦截运行中会话的换班指令且仅拦截一次
	key3 := "agy:33333333-2222-3333-4444-555555555555"
	d.decisions = []protocol.Decision{
		{
			ID:         "dec-relay-1",
			Code:       "D-900",
			SessionKey: key3,
			Kind:       "role",
			Question:   protocol.RelayDirectiveQuestion + " RA-7",
			Answer:     "主调度「主调度」发起了换班指令（RA-7，干净换班）。请执行 ks relay --fresh --auth RA-7。",
			Delivered:  false,
		},
	}
	stopEv := protocol.Event{
		Tool:      protocol.ToolAgy,
		SessionID: "33333333-2222-3333-4444-555555555555",
		Name:      "Stop",
	}
	block1 := d.stopNotice(stopEv)
	if !strings.Contains(block1, "RA-7") || !strings.Contains(block1, "ks relay --fresh --auth RA-7") {
		t.Fatalf("expected Stop hook to intercept with relay directive text, got %q", block1)
	}
	// 第二次 Stop 应放行（已记录送达）
	block2 := d.stopNotice(stopEv)
	if block2 != "" {
		t.Fatalf("second Stop must not re-block already delivered directive, got %q", block2)
	}
}

// R-470：验证 daemon 侧处理 MsgWakeSession 与换班唤醒 prompt 折叠为 SourceRelay。
func TestDaemonR470WakeSessionAndFoldRelayWakePrompt(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "daemon-r470.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()
	d := &Daemon{
		q:      q,
		log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		kick:   make(chan struct{}, 2),
		roles:  map[string]string{},
		latest: map[string]string{},
	}

	// 1. 唤醒提示词前缀应折叠为 SourceRelay，不误记用户输入
	wakeKey := "agy:44444444-2222-3333-4444-555555555555"
	wakePrompt := protocol.RelayWakePrefix + " 主调度「主调度」发起了换班指令（RA-12，干净换班）。请执行 ks relay --fresh --auth RA-12。"
	d.mu.Lock()
	fold := d.foldAgyPreInvocationLocked(wakeKey, "200@t1", map[string]any{"prompt": wakePrompt}, "")
	d.mu.Unlock()
	if fold.event != "UserPromptSubmit" || fold.source != protocol.SourceRelay {
		t.Fatalf("expected relay wake prompt folded as SourceRelay, got %+v", fold)
	}

	// 2. 不支持唤醒的工具直接返回 OK=false 且说明「对方空闲未挂 ks wait，送不到」
	resClaude := d.handleWakeSession(protocol.WakeSession{
		ReqID:      "req-c",
		SessionKey: "claude:idle-1",
		Tool:       protocol.ToolClaude,
		SessionID:  "idle-1",
		Prompt:     wakePrompt,
		AuthCode:   "RA-12",
	})
	if resClaude.OK || resClaude.ReqID != "req-c" || !strings.Contains(resClaude.Detail, "对方空闲未挂 ks wait，送不到") {
		t.Fatalf("unexpected claude wake result: %+v", resClaude)
	}

	// 3. 注入唤醒钩子时透传 agy 唤醒请求并返回结果
	var got protocol.WakeSession
	d.SetWakeHandler(func(_ context.Context, q protocol.WakeSession) protocol.WakeResult {
		got = q
		return protocol.WakeResult{OK: true}
	})
	resAgy := d.handleWakeSession(protocol.WakeSession{
		ReqID:      "req-a",
		SessionKey: wakeKey,
		Tool:       protocol.ToolAgy,
		SessionID:  "44444444-2222-3333-4444-555555555555",
		Cwd:        "/repo/kitestring",
		Prompt:     wakePrompt,
		AuthCode:   "RA-12",
	})
	if !resAgy.OK || resAgy.ReqID != "req-a" || got.SessionKey != wakeKey || got.AuthCode != "RA-12" {
		t.Fatalf("unexpected agy wake result: res=%+v got=%+v", resAgy, got)
	}
}
