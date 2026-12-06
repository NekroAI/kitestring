package daemon

import (
	"context"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const (
	deviceToolsInterval = 15 * time.Minute
	probeToolsThrottle  = 10 * time.Second
)

// watchDeviceTools 在连上 Hub 后异步检测一次本机工具（agy / codex / claude）并每 15 分钟刷新上报（R-627）。
// 同时把本次顺带读到的 agy 额度上报，避免与 agy usage 重复调用。
func (d *Daemon) watchDeviceTools(ctx context.Context) {
	tick := time.NewTicker(deviceToolsInterval)
	defer tick.Stop()
	for {
		d.probeAndReportTools(ctx, true)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (d *Daemon) handleProbeTools(q protocol.ProbeToolsReq) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d.probeAndReportTools(ctx, false)
}

func (d *Daemon) probeAndReportTools(ctx context.Context, bypassThrottle bool) {
	d.mu.Lock()
	if !bypassThrottle && !d.lastToolsProbe.IsZero() && time.Since(d.lastToolsProbe) < probeToolsThrottle && len(d.lastToolsSnap) > 0 {
		snap := append([]protocol.DeviceToolInfo(nil), d.lastToolsSnap...)
		d.mu.Unlock()
		d.sendDirect(protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: snap})
		return
	}
	fn := d.probeToolsFn
	d.mu.Unlock()

	var tools []protocol.DeviceToolInfo
	var quota *protocol.AgyQuota
	if fn != nil {
		tools, quota = fn(ctx)
	} else {
		tools, quota = relay.ProbeAllTools(ctx, nil)
	}

	d.mu.Lock()
	d.lastToolsProbe = time.Now()
	d.lastToolsSnap = append([]protocol.DeviceToolInfo(nil), tools...)
	d.mu.Unlock()

	if len(tools) > 0 {
		d.sendDirect(protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: tools})
	}
	if quota != nil {
		d.sendDirect(protocol.Envelope{Type: protocol.MsgAgyQuota, AgyQuota: quota})
	}
}
