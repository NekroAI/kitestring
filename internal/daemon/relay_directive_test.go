package daemon

import (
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
