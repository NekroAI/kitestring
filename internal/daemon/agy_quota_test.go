package daemon

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// R-626：连上 Hub 后立即读取并上报 Antigravity 额度；本机不支持时不上报。
func TestWatchAgyQuota(t *testing.T) {
	d := &Daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), direct: make(chan protocol.Envelope, 4)}
	d.fetchAgyQuota = func(context.Context) (*protocol.AgyQuota, error) {
		return &protocol.AgyQuota{Groups: []protocol.AgyQuotaGroup{{Name: "Gemini Models", Buckets: []protocol.AgyQuotaBucket{{Window: "5h", Remaining: 0.5}}}}}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.watchAgyQuota(ctx); close(done) }()
	select {
	case e := <-d.direct:
		if e.Type != protocol.MsgAgyQuota || e.AgyQuota == nil || e.AgyQuota.Groups[0].Buckets[0].Remaining != 0.5 {
			t.Fatalf("unexpected envelope: %+v", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected quota sent right after connect")
	}
	cancel()
	<-done

	d2 := &Daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), direct: make(chan protocol.Envelope, 4)}
	d2.fetchAgyQuota = func(context.Context) (*protocol.AgyQuota, error) {
		return nil, fmt.Errorf("%w：未找到 agy", relay.ErrAgyUsageUnavailable)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { d2.watchAgyQuota(ctx2); close(done2) }()
	time.Sleep(100 * time.Millisecond)
	cancel2()
	<-done2
	if len(d2.direct) != 0 {
		t.Fatal("unsupported agy must not report quota")
	}
}
