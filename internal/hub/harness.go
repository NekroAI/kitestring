package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 每台设备 × 每个工具的状态在这里统一判断：网页两个设置入口、新建会话面板、Hub 开启前的把关都用同一份结果。

// toolProbeStale：检测结果超过这个时长视为过期，开启前先让设备重新检测（daemon 每 15 分钟上报一次）。
const toolProbeStale = 40 * time.Minute

var harnessTools = []string{protocol.ToolAgy, protocol.ToolCodex, protocol.ToolClaude}

func (c *deviceConn) supportsRexLaunch() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapRexLaunch]
}

func (c *deviceConn) supportsRexInstall() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapRexInstall]
}

func (c *deviceConn) supportsCodexRexLaunchOpts() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapCodexRexLaunchOpts]
}

// harnessFacts 是判断时需要的连接信息（从当前连接读，离线时为零值）。
type harnessFacts struct {
	online       bool
	autoSession  bool
	rexLaunch    bool
	agyCompact   bool
	codexRexOpts bool
	quota        *protocol.AgyQuota
	requireQuota bool
	model        string
}

func (h *Hub) factsFor(dev store.Device) harnessFacts {
	h.mu.Lock()
	c := h.conns[dev.ID]
	quota := h.agyQuota[dev.ID]
	h.mu.Unlock()
	f := harnessFacts{quota: quota}
	if c != nil && dev.Online {
		f.online = true
		f.autoSession = c.supportsAutoSession() || dev.SupportsAutoSession
		f.rexLaunch = c.supportsRexLaunch()
		f.agyCompact = c.supportsAgyCompact()
		f.codexRexOpts = c.supportsCodexRexLaunchOpts()
	}
	return f
}

func codexRexOptsSupport(dev store.Device, tool string, f harnessFacts) (fullAccess, fullSupported bool, fullReason string, compactLimit int, compactSupported bool, compactReason string) {
	if tool != protocol.ToolCodex {
		return false, false, "", 0, false, ""
	}
	fullAccess = protocol.EffectiveCodexFullAccess(dev.ToolConfig)
	compactLimit = protocol.EffectiveCodexAutoCompactTokenLimit(dev.ToolConfig)
	if dev.Revoked {
		return fullAccess, false, "设备已移除", compactLimit, false, "设备已移除"
	}
	if !f.online {
		const msg = "设备当前离线，上线后核对支持情况"
		return fullAccess, false, msg, compactLimit, false, msg
	}
	if !f.codexRexOpts {
		const msg = "设备上的后台服务版本较旧，更新后可用"
		return fullAccess, false, msg, compactLimit, false, msg
	}
	info := findToolInfo(dev, protocol.ToolCodex)
	if info == nil {
		const msg = "尚未检测设备上的 Codex，请先重新检测"
		return fullAccess, false, msg, compactLimit, false, msg
	}
	if !info.Installed {
		return fullAccess, false, "设备未安装 Codex", compactLimit, false, "设备未安装 Codex"
	}
	if info.WrapperOnly {
		const msg = "设备上的 Codex 需要安装原生 .exe 程序"
		return fullAccess, false, msg, compactLimit, false, msg
	}
	if !info.CodexNoDaemon {
		const msg = "设备上的 Codex 不支持在 Rex 终端中单独启动，请更新后重新检测"
		return fullAccess, false, msg, compactLimit, false, msg
	}
	fullSupported = info.CodexFullAccess
	if !fullSupported {
		fullReason = "设备上的 Codex 版本不支持完整访问参数，请更新后重新检测"
	}
	compactSupported = info.CodexAutoCompact
	if !compactSupported {
		compactReason = "设备上的 Codex 版本不支持传入自动压缩阈值，请更新后重新检测"
	}
	return fullAccess, fullSupported, fullReason, compactLimit, compactSupported, compactReason
}

func findToolInfo(dev store.Device, tool string) *protocol.DeviceToolInfo {
	for i := range dev.Tools {
		if dev.Tools[i].Tool == tool {
			return &dev.Tools[i]
		}
	}
	return nil
}

// rexReason 把设备上报的 Rex 状态写成给人看的原因。
func rexReason(devName string, ri *protocol.RexInfo) string {
	if ri == nil {
		return fmt.Sprintf("设备「%s」的 Rex 状态未检测，请在「设置 → 设备」重新检测", devName)
	}
	switch ri.State {
	case protocol.RexNotInstalled:
		return fmt.Sprintf("设备「%s」未安装 Rex，可在「设置 → 设备」安装", devName)
	case protocol.RexStopped:
		return fmt.Sprintf("设备「%s」上的 Rex 服务没有运行，可在「设置 → 设备」启动", devName)
	case protocol.RexUnsupported:
		if ri.Note != "" {
			return fmt.Sprintf("设备「%s」上的 Rex 不可用：%s", devName, ri.Note)
		}
		return fmt.Sprintf("设备「%s」上的 Rex 版本或平台不支持", devName)
	case protocol.RexInstalling:
		return fmt.Sprintf("设备「%s」正在安装 Rex", devName)
	case protocol.RexUnreachable:
		if ri.Note != "" {
			return fmt.Sprintf("设备「%s」上的 Rex 服务无法连接：%s", devName, ri.Note)
		}
		return fmt.Sprintf("设备「%s」上的 Rex 服务无法连接", devName)
	}
	return ""
}

// evalHarness 计算一台设备上一个工具的完整状态。顺序即优先级：先给出最该先处理的原因。
func evalHarness(dev store.Device, tool string, f harnessFacts) protocol.HarnessStatus {
	cfg := dev.ToolConfig
	st := protocol.HarnessStatus{
		Tool:        tool,
		MinVersion:  protocol.ToolMinVersion(tool),
		LaunchMode:  protocol.EffectiveLaunchMode(tool, cfg),
		LaunchModes: protocol.LaunchModes(tool),
		AutoEnabled: protocol.EffectiveToolAutoEnabled(tool, cfg),
		AuthState:   protocol.AuthUnknown,
		AuthSource:  protocol.AuthSourceAuto,
	}
	st.AutoIsDefault = true
	var tc protocol.ToolUserConfig
	if cfg != nil && cfg.Tools != nil {
		tc = cfg.Tools[tool]
	}
	if tc.AutoEnabled != nil {
		st.AutoIsDefault = false
	}
	st.ManualAuthState = tc.ManualAuthState
	st.LaunchModeSet = tool == protocol.ToolCodex && tc.LaunchMode != ""
	st.NeedsRex = st.LaunchMode == protocol.LaunchRex
	st.AutoCompactEnabled, st.AutoCompactSupported, st.AutoCompactReason = compactDeviceSupport(dev, tool, f)
	st.CodexFullAccess, st.CodexFullAccessSupported, st.CodexFullAccessReason, st.CodexAutoCompactTokenLimit, st.CodexAutoCompactSupported, st.CodexAutoCompactReason = codexRexOptsSupport(dev, tool, f)
	info := findToolInfo(dev, tool)
	if info != nil {
		st.Probed = true
		st.Installed = info.Installed
		st.Version = info.Version
		st.VersionOK = info.MinVersionOK
		st.CheckedAt = info.CheckedAt
		st.AuthNote = info.AuthNote
		st.AuthState, st.AuthSource = protocol.EffectiveToolAuthState(*info, cfg)
		st.ManualIgnored = tc.ManualAuthState == protocol.AuthLoggedIn && info.AuthState == protocol.AuthLoggedOut
	} else {
		st.AuthState, st.AuthSource = protocol.EffectiveToolAuthState(protocol.DeviceToolInfo{Tool: tool, AuthState: protocol.AuthUnknown}, cfg)
	}
	block := func(code, reason string) protocol.HarnessStatus {
		st.Ready, st.Block, st.Reason = false, code, reason
		return st
	}
	name := toolDisplayName(tool)
	switch {
	case !slices.Contains(harnessTools, tool):
		return block(protocol.BlockUnsupported, fmt.Sprintf("不支持自动开启工具 %q", tool))
	case dev.Revoked:
		return block(protocol.BlockRevoked, fmt.Sprintf("设备「%s」已移除", dev.Name))
	case !f.online:
		return block(protocol.BlockOffline, fmt.Sprintf("设备「%s」当前离线", dev.Name))
	case !f.autoSession:
		return block(protocol.BlockOldDaemon, fmt.Sprintf("设备「%s」上的纸鸢版本较旧，更新后可自动开启会话", dev.Name))
	case st.NeedsRex && !f.rexLaunch:
		return block(protocol.BlockOldDaemon, fmt.Sprintf("设备「%s」上的纸鸢版本较旧，不支持在 Rex 终端里开启 %s，请更新", dev.Name, name))
	case !st.AutoEnabled:
		return block(protocol.BlockDisabled, fmt.Sprintf("设备「%s」未开启 %s 自动开启，可在「设置 → 设备」打开", dev.Name, name))
	}
	if info == nil {
		if st.NeedsRex || tool == protocol.ToolClaude {
			// 新路径没有可信的检测结果不能放行
			return block(protocol.BlockNotProbed, fmt.Sprintf("设备「%s」上的 %s 未检测，请在「设置 → 设备」重新检测", dev.Name, name))
		}
		// 旧路径（agy ACP、codex exec）沿用原有规则：只看手动「未登录」标记
		if st.AuthState == protocol.AuthLoggedOut {
			return block(protocol.BlockLoggedOut, fmt.Sprintf("设备「%s」上的 %s 未登录", dev.Name, name))
		}
	} else {
		if !info.Installed {
			return block(protocol.BlockNotInstalled, fmt.Sprintf("设备「%s」未安装 %s", dev.Name, name))
		}
		if st.NeedsRex && info.WrapperOnly {
			return block(protocol.BlockUnsupported, fmt.Sprintf("设备「%s」上的 %s 需要安装原生 .exe 程序", dev.Name, name))
		}
		if !info.MinVersionOK {
			return block(protocol.BlockVersion, toolVersionNotice(dev.Name, tool, info.Version))
		}
		switch st.AuthState {
		case protocol.AuthLoggedIn:
		case protocol.AuthLoggedOut:
			return block(protocol.BlockLoggedOut, fmt.Sprintf("设备「%s」上的 %s 未登录", dev.Name, name))
		default:
			return block(protocol.BlockAuthUnknown, fmt.Sprintf("设备「%s」上的 %s 登录状态未知，请在「设置 → 设备」重新检测或手动标记", dev.Name, name))
		}
	}
	if st.NeedsRex && (dev.Rex == nil || dev.Rex.State != protocol.RexReady) {
		return block(protocol.BlockRexMissing, rexReason(dev.Name, dev.Rex))
	}
	if st.NeedsRex && (time.Since(info.CheckedAt) > toolProbeStale || time.Since(dev.Rex.CheckedAt) > toolProbeStale) {
		return block(protocol.BlockNotProbed, fmt.Sprintf("设备「%s」的检测结果已过期，请重新检测", dev.Name))
	}
	if st.NeedsRex && tool == protocol.ToolCodex && !info.CodexNoDaemon {
		return block(protocol.BlockUnsupported, protocol.CodexRexUnavailable)
	}
	if f.requireQuota && tool == protocol.ToolAgy && f.quota != nil {
		if low, group := agy5hLow(f.quota, f.model); low {
			if group != "" {
				return block(protocol.BlockQuota, fmt.Sprintf("设备「%s」的 Antigravity「%s」5 小时剩余额度不足 10%%，已暂停自动开启", dev.Name, group))
			}
			return block(protocol.BlockQuota, fmt.Sprintf("设备「%s」的 Antigravity 5 小时剩余额度不足 10%%，已暂停自动开启", dev.Name))
		}
	}
	st.Ready = true
	return st
}

// fillHarness 给设备列表填上每个工具的状态。
func (h *Hub) fillHarness(devs []store.Device) {
	for i := range devs {
		f := h.factsFor(devs[i])
		list := make([]protocol.HarnessStatus, 0, len(harnessTools))
		for _, t := range harnessTools {
			list = append(list, evalHarness(devs[i], t, f))
		}
		devs[i].Harness = list
	}
}

// readyDevicesFor 列出现在能开启某工具的设备名（附启动方式），用于提示调用方明确指定设备。
func (h *Hub) readyDevicesFor(ctx context.Context, tool, exceptID string) []string {
	devs, err := h.store.ListDevices(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range devs {
		if d.ID == exceptID || d.Revoked {
			continue
		}
		st := evalHarness(d, tool, h.factsFor(d))
		if st.Ready {
			out = append(out, fmt.Sprintf("%s（%s）", d.Name, launchModeName(st.LaunchMode)))
		}
	}
	return out
}

func launchModeName(m string) string {
	switch m {
	case protocol.LaunchRex:
		return "Rex 终端"
	case protocol.LaunchExec:
		return "后台 exec"
	case protocol.LaunchACP:
		return "后台 ACP"
	}
	return m
}

// reprobeIfStale 在检测结果缺失、过期或版本没读到时，让在线设备先重新检测一次再判断。
func (h *Hub) reprobeIfStale(ctx context.Context, dev store.Device, tool string) store.Device {
	if !protocol.EffectiveToolAutoEnabled(tool, dev.ToolConfig) {
		return dev // 没允许自动开启，重新检测也开不了
	}
	info := findToolInfo(dev, tool)
	stale := info == nil || time.Since(info.CheckedAt) > toolProbeStale || (info.Installed && strings.TrimSpace(info.Version) == "")
	if !stale && !info.Installed {
		return dev // 刚检测过、确实没装
	}
	if protocol.EffectiveLaunchMode(tool, dev.ToolConfig) == protocol.LaunchRex && (dev.Rex == nil || time.Since(dev.Rex.CheckedAt) > toolProbeStale || dev.Rex.State != protocol.RexReady) {
		stale = true // Rex 没就绪时再看一次：用户可能刚启动服务
	}
	if !stale || !dev.Online {
		return dev
	}
	h.mu.Lock()
	c := h.conns[dev.ID]
	h.mu.Unlock()
	if c == nil || (!c.supportsAutoSession() && !dev.SupportsAutoSession) {
		return dev
	}
	if err := h.probeDeviceToolsWait(ctx, dev.ID, c); err != nil {
		return dev
	}

	if updated, err := h.store.GetDevice(ctx, dev.ID); err == nil {
		return updated
	}
	return dev
}

func (h *Hub) handleDeviceRex(ctx context.Context, dev store.Device, ri *protocol.RexInfo) {
	if err := h.store.SetDeviceRex(ctx, dev.ID, ri); err != nil {
		h.log.Warn("更新设备 Rex 情况失败", "device", dev.Name, "err", err)
	}
	h.mu.Lock()
	ws := h.rexWaiters[dev.ID]
	delete(h.rexWaiters, dev.ID)
	h.mu.Unlock()
	for _, ch := range ws {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	h.broker.publish("devices")
}

// —— 网页接口：按项修改设备工具设置、安装 Rex ——

type deviceToolPatchBody struct {
	Tool                       string  `json:"tool,omitempty" enum:",agy,codex,claude"`
	Auto                       string  `json:"auto,omitempty" enum:",on,off,default" doc:"允许自动开启：on / off / default（恢复工具默认）；不传不改"`
	AutoCompact                string  `json:"auto_compact,omitempty" enum:",on,off" doc:"允许按申请压缩上下文（仅 agy 可选，默认关，与自动开启独立）：on / off；不传不改"`
	ManualAuth                 string  `json:"manual_auth,omitempty" enum:",logged_in,logged_out,auto" doc:"手动登录标记：logged_in / logged_out / auto（恢复自动检测）；不传不改"`
	LaunchMode                 string  `json:"launch_mode,omitempty" enum:",rex,exec" doc:"启动方式（仅 Codex 可选）；不传不改"`
	CodexFullAccess            string  `json:"codex_full_access,omitempty" enum:",on,off" doc:"Codex Rex 可写会话默认完整访问（仅 Codex 可选，默认关）：on / off；不传不改"`
	CodexAutoCompactTokenLimit *string `json:"codex_auto_compact_token_limit,omitempty" doc:"Codex 自动压缩上下文阈值（仅 Codex 可选，支持 250k、250000 等；传空字符串清空并沿用本机默认；不传不改）"`
	MaxConcurrent              int     `json:"max_concurrent,omitempty" doc:"设备同时运行上限；不传不改"`
}

type rexInstallBody struct {
	Action  string `json:"action" enum:"install,start_server"`
	Persist bool   `json:"persist,omitempty" doc:"设为登录或开机后自动运行（用户级，不需要管理员）"`
}

func (h *Hub) registerHarnessWeb(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "patch-device-tool",
		Method:      http.MethodPatch,
		Path:        "/api/devices/{id}/tool-settings",
		Tags:        []string{"devices"},
		Summary:     "按项修改单台设备上单个工具的授权、登录标记、启动方式，或设备并发上限；只改传入的项",
	}, func(ctx context.Context, in *struct {
		ID   string `path:"id"`
		Body deviceToolPatchBody
	}) (*struct{ Body store.Device }, error) {
		d, err := h.store.GetDevice(ctx, in.ID)
		if err != nil {
			return nil, apiErr(err)
		}
		if d.Revoked {
			return nil, huma.Error400BadRequest("设备已移除，无法修改工具配置")
		}
		b := in.Body
		if b.LaunchMode != "" && b.Tool != protocol.ToolCodex {
			return nil, huma.Error400BadRequest("只有 Codex 可以选择启动方式")
		}
		if b.AutoCompact != "" && b.Tool != protocol.ToolAgy {
			return nil, huma.Error400BadRequest("第一期仅 Antigravity 支持按申请压缩上下文")
		}
		if b.CodexFullAccess != "" && b.Tool != protocol.ToolCodex {
			return nil, huma.Error400BadRequest("只有 Codex 可以设置默认完整访问")
		}
		if b.CodexAutoCompactTokenLimit != nil && b.Tool != protocol.ToolCodex {
			return nil, huma.Error400BadRequest("只有 Codex 可以设置自动压缩阈值")
		}
		if _, err := h.store.PatchDeviceToolConfig(ctx, d.ID, store.ToolConfigPatch{
			Tool:                       b.Tool,
			Auto:                       b.Auto,
			AutoCompact:                b.AutoCompact,
			ManualAuth:                 b.ManualAuth,
			LaunchMode:                 b.LaunchMode,
			CodexFullAccess:            b.CodexFullAccess,
			CodexAutoCompactTokenLimit: b.CodexAutoCompactTokenLimit,
			MaxConcurrent:              b.MaxConcurrent,
		}); err != nil {
			if errors.Is(err, protocol.ErrBadCodexAutoCompactLimit) {
				return nil, huma.Error400BadRequest(err.Error())
			}
			if err == store.ErrBadToolPatch {
				return nil, huma.Error400BadRequest(fmt.Sprintf("设置项取值不对（同时运行上限需在 %d～%d 之间）", protocol.MinDeviceMaxConcurrent, protocol.MaxDeviceMaxConcurrent))
			}
			return nil, apiErr(err)
		}
		h.pushCodexQueueEligible(ctx, d.ID)
		h.pushCompactEligible(ctx, d.ID)
		h.broker.publish("devices")
		updated, err := h.store.GetDevice(ctx, d.ID)
		if err != nil {
			return nil, apiErr(err)
		}
		list := []store.Device{updated}
		h.fillAgyQuota(list)
		h.fillDeviceAutoCounts(ctx, list)
		return &struct{ Body store.Device }{Body: list[0]}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "install-device-rex",
		Method:      http.MethodPost,
		Path:        "/api/devices/{id}/rex",
		Tags:        []string{"devices"},
		Summary:     "在在线设备上执行固定的 Rex 官方安装或启动服务流程（仅所有者；不会开启任何工具的自动开启）",
	}, func(ctx context.Context, in *struct {
		ID   string `path:"id"`
		Body rexInstallBody
	}) (*struct{ Body store.Device }, error) {
		d, err := h.store.GetDevice(ctx, in.ID)
		if err != nil {
			return nil, apiErr(err)
		}
		if d.Revoked {
			return nil, huma.Error400BadRequest("设备已移除")
		}
		if in.Body.Action != protocol.RexActionInstall && in.Body.Action != protocol.RexActionStartServer {
			return nil, huma.Error400BadRequest("不认识的操作")
		}
		h.mu.Lock()
		c := h.conns[d.ID]
		h.mu.Unlock()
		if !d.Online || c == nil {
			// 离线不排队：设备上线后由用户再点一次
			return nil, huma.Error400BadRequest(fmt.Sprintf("设备「%s」当前离线，上线后再安装", d.Name))
		}
		if !c.supportsRexInstall() {
			return nil, huma.Error400BadRequest(fmt.Sprintf("设备「%s」上的纸鸢版本较旧，更新后才能从这里安装 Rex", d.Name))
		}
		if ri := d.Rex; ri != nil {
			if ri.State == protocol.RexInstalling {
				return nil, huma.Error409Conflict("这台设备正在安装 Rex，请等它完成")
			}
			if in.Body.Action == protocol.RexActionInstall && ri.State != protocol.RexNotInstalled {
				return nil, huma.Error409Conflict("这台设备已经找到 rex 命令，不需要重新安装；需要时可以启动服务")
			}
			if ri.State == protocol.RexReady && in.Body.Action == protocol.RexActionStartServer && !in.Body.Persist {
				return nil, huma.Error409Conflict("Rex 服务已经在运行")
			}
		}
		h.mu.Lock()
		if last, ok := h.rexInstallAt[d.ID]; ok && time.Since(last) < 5*time.Second {
			h.mu.Unlock()
			return nil, huma.Error409Conflict("刚刚已经发起过，请稍候查看进度")
		}
		h.rexInstallAt[d.ID] = time.Now()
		h.mu.Unlock()
		h.log.Info("所有者发起 Rex 安装", "device", d.Name, "action", in.Body.Action, "persist", in.Body.Persist)
		c.send(protocol.Envelope{Type: protocol.MsgRexInstall, RexInstall: &protocol.RexInstallReq{ReqID: protocol.NewID(), Action: in.Body.Action, Persist: in.Body.Persist}})
		list := []store.Device{d}
		h.fillAgyQuota(list)
		h.fillDeviceAutoCounts(ctx, list)
		return &struct{ Body store.Device }{Body: list[0]}, nil
	})
}
