package daemon

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/install"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const (
	deviceToolsInterval = 15 * time.Minute
	probeToolsThrottle  = 10 * time.Second
	// probeToolsTimeout：Hub 要求立即重新检测时的总时限，留出 --version 重试的余量，仍短于 Hub 的 35 秒等待（R-731）。
	probeToolsTimeout = 30 * time.Second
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
	ctx, cancel := context.WithTimeout(context.Background(), probeToolsTimeout)
	defer cancel()
	d.probeAndReportTools(ctx, false)
}

func (d *Daemon) probeAndReportTools(ctx context.Context, bypassThrottle bool) {
	d.mu.Lock()
	if !bypassThrottle && !d.lastToolsProbe.IsZero() && time.Since(d.lastToolsProbe) < probeToolsThrottle && len(d.lastToolsSnap) > 0 {
		snap := append([]protocol.DeviceToolInfo(nil), d.lastToolsSnap...)
		d.mu.Unlock()
		d.sendDirect(protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: snap})
		d.reportRex(ctx)
		return
	}
	fn := d.probeToolsFn
	d.mu.Unlock()

	var tools []protocol.DeviceToolInfo
	var quota *protocol.AgyQuota
	if fn != nil {
		tools, quota = fn(ctx)
	} else if testing.Testing() {
		// 集成测试使用隔离的设备，禁止探测宿主机账号或订阅。
		return
	} else {
		tools, quota = relay.ProbeAllTools(ctx, &relay.ToolProbeRunner{
			Logf: func(format string, args ...any) { d.log.Warn(fmt.Sprintf(format, args...)) },
		})
		tools = append(tools, install.ProbeDSH(time.Now().UTC()))
	}

	d.mu.Lock()
	tools = keepKnownToolVersions(tools, d.lastToolsSnap, func(tool, ver string) {
		d.log.Info("本次读不到工具版本，沿用上次检测到的版本", "tool", tool, "version", ver)
	})
	d.lastToolsProbe = time.Now()
	d.lastToolsSnap = append([]protocol.DeviceToolInfo(nil), tools...)
	d.mu.Unlock()

	if len(tools) > 0 {
		d.sendDirect(protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: tools})
	}
	if quota != nil {
		d.sendDirect(protocol.Envelope{Type: protocol.MsgAgyQuota, AgyQuota: quota})
	}
	// Rex 是整台设备共享的终端能力，与工具一起检测上报
	d.reportRex(ctx)
}

// keepKnownToolVersions：工具仍装着、只是这次读不到版本（--version 偶发卡住或超时）时，沿用上次检测到的版本和登录态（R-731），
// 不让一次失败把可用的工具报成「版本过低」。上次也没读到，或这次已读到，都按这次的结果。
func keepKnownToolVersions(cur, prev []protocol.DeviceToolInfo, onKeep func(tool, ver string)) []protocol.DeviceToolInfo {
	if len(prev) == 0 {
		return cur
	}
	out := append([]protocol.DeviceToolInfo(nil), cur...)
	for i := range out {
		if !out[i].Installed || out[i].Version != "" {
			continue
		}
		for _, p := range prev {
			if p.Tool == out[i].Tool && p.Installed && p.Version != "" {
				out[i].Version = p.Version
				out[i].MinVersionOK = p.MinVersionOK
				// 读不到版本时 agy 不再查登录态（usage 要看版本），登录态也沿用上次的
				if out[i].AuthState == protocol.AuthUnknown && p.AuthState != protocol.AuthUnknown {
					out[i].AuthState = p.AuthState
					out[i].AuthNote = p.AuthNote
				}
				if onKeep != nil {
					onKeep(p.Tool, p.Version)
				}
				break
			}
		}
	}
	return out
}
