package daemon

import (
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-749：正在停下且停下提醒已送达时，ks wait 刚带回的内容不再在 Stop 时拦下重送，这一轮的 Stop 照常上送；
// 没在停下时保持 R-431 的行为（拦下并内联带出）。
func TestStopGuard_StoppingSessionSkipsWaitRedelivery(t *testing.T) {
	d := makeTestDaemon(t, t.TempDir())
	defer func() { _ = d.q.close() }()
	sid := "conv-stopping"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	ev := protocol.Event{Tool: protocol.ToolAgy, Name: "Stop", SessionID: sid}

	d.mu.Lock()
	d.pendingWaitDelivery = map[string]string{key: "[Kitestring] 主调度让你停下……"}
	d.mu.Unlock()
	if got := d.stopGuard(ev); !strings.Contains(got, "让你停下") {
		t.Fatalf("没在停下时应按 R-431 拦下并带出正文，得到 %q", got)
	}

	d.mu.Lock()
	d.pendingWaitDelivery = map[string]string{key: "[Kitestring] 主调度让你停下……"}
	d.decisions = []protocol.Decision{{ID: "D-stop", SessionKey: key, Kind: "role", Question: protocol.StopQuestion, Answer: "停下", Delivered: true}}
	d.mu.Unlock()
	if got := d.stopGuard(ev); got != "" {
		t.Fatalf("停下提醒已送达时不应再拦下，得到 %q", got)
	}
	d.mu.Lock()
	left := d.pendingWaitDelivery[key]
	d.mu.Unlock()
	if left != "" {
		t.Fatalf("暂存的 ks wait 正文应清掉，剩 %q", left)
	}
}
