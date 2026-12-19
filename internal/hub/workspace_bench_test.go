package hub

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func seedWorkspaceBench(tb testing.TB, numSessions, repliesPerSession, textBytes int) (*Hub, *store.Store, []store.Session) {
	tb.Helper()
	st, err := store.Open(filepath.Join(tb.TempDir(), "bench.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	dev, err := st.CreateDevice(ctx, "bench-dev", "tok-bench")
	if err != nil {
		tb.Fatal(err)
	}
	h.mu.Lock()
	h.conns[dev.ID] = &deviceConn{
		dev:       dev,
		helloSeen: true,
		out:       make(chan protocol.Envelope, 8),
		caps:      map[string]bool{protocol.CapMessageClaim: true, protocol.CapCodexQueue: true, protocol.CapAgyCompact: true},
	}
	h.mu.Unlock()

	projID, err := st.ResolveProject(ctx, dev.ID, "/tmp/bench-proj", nil)
	if err != nil {
		tb.Fatal(err)
	}
	proj, err := st.GetProject(ctx, projID)
	if err != nil {
		tb.Fatal(err)
	}

	// 先初始化未读基线，让本次测试写入的历史与最近未读均在基线之后，稳定验证未读计数与摘要。
	_ = st.FillWorkspaceSummaries(ctx, "owner", []*store.Session{{Key: "init:baseline"}})
	payload := strings.Repeat("这是一段较长的会话历史答复正文用于测试摘要与未读统计开销。", max(1, textBytes/len("这是一段较长的会话历史答复正文用于测试摘要与未读统计开销。")))
	base := time.Now().UTC().Add(time.Second)
	list := make([]store.Session, 0, numSessions)
	for i := 0; i < numSessions; i++ {
		sid := fmt.Sprintf("11111111-2222-4333-8444-%012d", i+1)
		tool := protocol.ToolClaude
		launchMode := ""
		autoStarted := false
		if i%3 == 0 {
			tool = protocol.ToolCodex
			launchMode = protocol.LaunchRex
			autoStarted = true
		} else if i%3 == 1 {
			tool = protocol.ToolAgy
			launchMode = protocol.LaunchACP
			autoStarted = true
		}
		key := protocol.SessionKey(tool, sid)
		if err := st.SaveSession(ctx, store.Session{
			Key:         key,
			DeviceID:    dev.ID,
			DeviceName:  dev.Name,
			ProjectID:   proj.ID,
			ProjectName: proj.Name,
			Tool:        tool,
			SessionID:   sid,
			Cwd:         "/tmp/bench-proj",
			State:       store.StateIdle,
			AutoStarted: autoStarted,
			LaunchMode:  launchMode,
			StartedAt:   base,
		}); err != nil {
			tb.Fatal(err)
		}
		// 标定已读游标在倒数第 2 条之前，模拟典型「长历史 + 仅少量最新未读」场景
		cursor := base.Add(time.Duration(max(0, repliesPerSession-2)) * time.Second)
		if _, err := st.AdvanceSessionReadCursor(ctx, "owner", key, cursor); err != nil {
			tb.Fatal(err)
		}
		for r := 0; r < repliesPerSession; r++ {
			at := base.Add(time.Duration(r) * time.Second)
			turnID := fmt.Sprintf("turn-%d-%d", i, r)
			body := fmt.Sprintf("第 %d 轮回复 %s", r, payload)
			if err := st.SaveTurnReply(ctx, fmt.Sprintf("ev-%d-%d", i, r), key, turnID, body, at); err != nil {
				tb.Fatal(err)
			}
			if _, _, err := st.UpsertTurnMessage(ctx, store.TurnMessage{
				ID:         fmt.Sprintf("msg-%d-%d", i, r),
				SessionKey: key,
				TurnID:     turnID,
				SourceID:   fmt.Sprintf("src-%d-%d", i, r),
				Phase:      protocol.MsgPhaseFinal,
				Seq:        r + 1,
				At:         at.Add(50 * time.Millisecond),
				Text:       body,
				Origin:     protocol.MsgOriginLive,
			}); err != nil {
				tb.Fatal(err)
			}
		}
		x, err := st.GetSession(ctx, key)
		if err != nil {
			tb.Fatal(err)
		}
		list = append(list, x)
	}
	return h, st, list
}

func BenchmarkEnrichSessionsWorkspaceMulti60x60(b *testing.B) {
	h, _, seed := seedWorkspaceBench(b, 60, 60, 4096)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cp := append([]store.Session(nil), seed...)
		h.enrichSessionsWorkspace(ctx, cp)
		if len(cp) != 60 || cp[0].UnreadCount != 2 || cp[0].LastPreview == "" {
			b.Fatalf("unexpected summary: unread=%d preview=%q", cp[0].UnreadCount, cp[0].LastPreview)
		}
	}
}

func BenchmarkEnrichSessionWorkspaceLong1x400(b *testing.B) {
	h, _, seed := seedWorkspaceBench(b, 1, 400, 8192)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cp := seed[0]
		h.enrichSessionWorkspace(ctx, &cp)
		if cp.UnreadCount != 2 || cp.LastPreview == "" {
			b.Fatalf("unexpected summary: unread=%d preview=%q", cp.UnreadCount, cp.LastPreview)
		}
	}
}
