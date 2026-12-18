package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-904 第一期：已验证的纸鸢托管 agy 1.6.0 ACP 按申请压缩上下文与恢复收信（Hub 编排与鉴权）。
//
// 职责划分：
//   - Hub：持久化请求与状态迁移、按设备所有者显式开启与项目单向收紧做授权把关、并发去重、对外暴露 supports_auto_compact 与只读状态；
//   - Daemon：实时判定运行通道/版本/命令可用性、单轮待命豁免、完全空闲复核、独立裸 /compact 执行、检查点落盘核验与消息暂缓有序恢复。

const compactAckTimeout = 6 * time.Second

func (c *deviceConn) supportsAgyCompact() bool {
	if c == nil {
		return false
	}
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapAgyCompact]
}

// compactDeviceSupport 计算设备在「设置 → 设备 / Harness」上的 agy 按申请压缩配置与能力状态（R-904）。
func compactDeviceSupport(dev store.Device, tool string, f harnessFacts) (enabled, supported bool, reason string) {
	if tool != protocol.ToolAgy {
		return false, false, ""
	}
	enabled = protocol.EffectiveToolAutoCompactEnabled(protocol.ToolAgy, dev.ToolConfig)
	if dev.Revoked {
		return enabled, false, compactDeviceRevokedReason
	}
	if !f.online {
		return enabled, false, compactDeviceOfflineReason
	}
	if !f.agyCompact {
		return enabled, false, compactOldDaemonReason
	}
	info := findToolInfo(dev, protocol.ToolAgy)
	if info == nil || !info.Installed {
		return enabled, false, compactNotInstalledReason
	}
	if strings.TrimSpace(info.Version) == "" || !relay.AgyVersionAtLeast(info.Version, protocol.AgyACPCompactMinVersion) {
		return enabled, false, compactLowVersionReason(info.Version)
	}
	return enabled, true, ""
}

// handleCompactCaps 保存设备上报的托管 agy ACP 压缩运行态能力快照（覆盖该设备名下条目）。
func (h *Hub) handleCompactCaps(dev store.Device, caps []protocol.CompactCapability) {
	h.compactMu.Lock()
	for k, did := range h.compactCapDev {
		if did == dev.ID {
			delete(h.compactCapDev, k)
			delete(h.compactCaps, k)
		}
	}
	for _, cap := range caps {
		if cap.SessionKey == "" {
			continue
		}
		cp := cap
		h.compactCaps[cap.SessionKey] = cp
		h.compactCapDev[cap.SessionKey] = dev.ID
	}
	h.compactMu.Unlock()
	h.broker.publish("sessions")
}

// clearCompactCapsForDevice 在设备断开时清除内存中的运行态能力快照，防止离线会话误报支持自动压缩。
func (h *Hub) clearCompactCapsForDevice(deviceID string) {
	h.compactMu.Lock()
	changed := false
	for k, did := range h.compactCapDev {
		if did == deviceID {
			delete(h.compactCapDev, k)
			delete(h.compactCaps, k)
			changed = true
		}
	}
	h.compactMu.Unlock()
	if changed {
		h.broker.publish("sessions")
	}
}

func (h *Hub) compactCapFor(sessionKey string) (protocol.CompactCapability, bool) {
	h.compactMu.Lock()
	defer h.compactMu.Unlock()
	cap, ok := h.compactCaps[sessionKey]
	return cap, ok
}

// evalSessionAutoCompact 按实际运行通道、宿主版本、会话实例、设备所有者授权与项目收紧策略综合计算 supports_auto_compact。
// 启动来源 auto_started、工具名称或允许自动开会话，均绝不足以单独开启自动压缩。
func (h *Hub) evalSessionAutoCompact(ctx context.Context, x store.Session) (supported bool, code, reason string) {
	if x.Tool != protocol.ToolAgy {
		return false, "unsupported_host", compactUnsupportedHostReason
	}
	if !isManagedSession(x) {
		return false, "not_managed_acp", compactNotManagedReason
	}
	switch {
	case x.State == store.StateEnded:
		return false, "ended", "会话已结束"
	case x.State == store.StateLost:
		return false, "lost", "会话失联"
	case x.DoneAt != nil:
		return false, "done", "会话已归档"
	case x.RetiredAt != nil:
		return false, "retired", "身份已由新会话接任"
	case x.StoppedAt != nil || x.OfflineAt != nil:
		return false, "stopped", "会话已停下或已下线"
	}
	if h == nil || h.store == nil || x.DeviceID == "" {
		return false, "offline", compactDeviceOfflineReason
	}
	dev, err := h.store.GetDevice(ctx, x.DeviceID)
	if err != nil || dev.Revoked {
		return false, "revoked", compactDeviceRevokedReason
	}
	h.mu.Lock()
	c := h.conns[dev.ID]
	h.mu.Unlock()
	if !dev.Online || c == nil {
		return false, "offline", compactDeviceOfflineReason
	}
	if !c.supportsAgyCompact() {
		return false, "old_daemon", compactOldDaemonReason
	}
	if !protocol.EffectiveToolAutoCompactEnabled(protocol.ToolAgy, dev.ToolConfig) {
		return false, "device_disabled", compactDeviceDisabledReason
	}
	if x.ProjectID != "" {
		if proj, err := h.store.GetProject(ctx, x.ProjectID); err == nil && proj.DisableAutoCompact {
			return false, "project_disabled", compactProjectDisabledReason
		}
	}
	cap, ok := h.compactCapFor(x.Key)
	if !ok || !cap.ManagedACP || !cap.CanResume {
		return false, "acp_unavailable", compactNoLiveACPReason
	}
	if !cap.VersionOK {
		if cap.Reason != "" {
			return false, "version", cap.Reason
		}
		return false, "version", compactLowVersionReason(cap.HostVersion)
	}
	if !cap.HasCompactCmd {
		if cap.Reason != "" {
			return false, "no_command", cap.Reason
		}
		return false, "no_command", compactNoCommandReason
	}
	if !cap.CanVerify {
		if cap.Reason != "" {
			return false, "no_verify", cap.Reason
		}
		return false, "no_verify", compactNoVerifyReason
	}
	if !cap.HasModelReply {
		if cap.Reason != "" {
			return false, "no_reply", cap.Reason
		}
		return false, "no_reply", compactNoReplyReason
	}
	if !cap.CanSendNative {
		if cap.Reason != "" {
			return false, "unavailable", cap.Reason
		}
		return false, "unavailable", compactNoLiveACPReason
	}
	return true, "", ""
}

// pushCompactEligible 把该设备上获设备授权且未被项目禁止按申请压缩的托管 agy 会话键下发给 daemon（覆盖式）。
func (h *Hub) pushCompactEligible(ctx context.Context, deviceID string) {
	if h == nil || h.store == nil || deviceID == "" {
		return
	}
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil || !c.supportsAgyCompact() {
		return
	}
	dev, err := h.store.GetDevice(ctx, deviceID)
	if err != nil || dev.Revoked {
		c.send(protocol.Envelope{Type: protocol.MsgCompactEligible, CompactEligible: map[string]bool{}})
		return
	}
	eligible := map[string]bool{}
	if protocol.EffectiveToolAutoCompactEnabled(protocol.ToolAgy, dev.ToolConfig) {
		list, err := h.store.AllLiveSessions(ctx)
		if err == nil {
			projBlocked := map[string]bool{}
			for _, x := range list {
				if x.DeviceID != deviceID || x.Tool != protocol.ToolAgy || !isManagedSession(x) {
					continue
				}
				if x.StoppedAt != nil || x.OfflineAt != nil || x.RetiredAt != nil || x.DoneAt != nil {
					continue
				}
				if x.ProjectID != "" {
					blocked, cached := projBlocked[x.ProjectID]
					if !cached {
						if p, perr := h.store.GetProject(ctx, x.ProjectID); perr == nil {
							blocked = p.DisableAutoCompact
						}
						projBlocked[x.ProjectID] = blocked
					}
					if blocked {
						continue
					}
				}
				eligible[x.Key] = true
			}
		}
	}
	c.send(protocol.Envelope{Type: protocol.MsgCompactEligible, CompactEligible: eligible})
}

func (h *Hub) pushAllCompactEligible(ctx context.Context) {
	if h == nil {
		return
	}
	h.mu.Lock()
	ids := make([]string, 0, len(h.conns))
	for id := range h.conns {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	for _, id := range ids {
		h.pushCompactEligible(ctx, id)
	}
}

// isSessionCompacting 判断会话此刻是否正处于压缩执行或压后恢复中（普通消息暂缓排队）。
func (h *Hub) isSessionCompacting(ctx context.Context, sessionKey string) bool {
	if h == nil || h.store == nil || sessionKey == "" {
		return false
	}
	r, err := h.store.ActiveCompactRequest(ctx, sessionKey)
	if err != nil {
		return false
	}
	return r.Status == protocol.CompactRunning || r.Status == protocol.CompactConfirmed
}

// hasActiveCompactRequest 判断会话是否有未进入终态的压缩申请（含 waiting_idle，供 Stop 状态归口）。
func (h *Hub) hasActiveCompactRequest(ctx context.Context, sessionKey string) bool {
	if h == nil || h.store == nil || sessionKey == "" {
		return false
	}
	_, err := h.store.ActiveCompactRequest(ctx, sessionKey)
	return err == nil
}

// managedAgyACPReachable 判断托管 agy ACP 会话是否在线且可直接通过 ACP 接收下一条消息（无需强制重挂 ks wait，R-904）。
func (h *Hub) managedAgyACPReachable(ctx context.Context, x store.Session) bool {
	if x.Tool != protocol.ToolAgy || !isManagedSession(x) {
		return false
	}
	if x.StoppedAt != nil || x.OfflineAt != nil || x.RetiredAt != nil || sessionOffline(x) {
		return false
	}
	h.mu.Lock()
	c := h.conns[x.DeviceID]
	h.mu.Unlock()
	if c == nil || !c.supportsAgyCompact() {
		return false
	}
	cap, ok := h.compactCapFor(x.Key)
	return ok && cap.ManagedACP && cap.CanResume
}

// enrichSessionsCompact 批量为会话填充 supports_auto_compact、auto_compact_reason 与最近压缩请求视图（R-904）。
func (h *Hub) enrichSessionsCompact(ctx context.Context, list []store.Session) {
	if h == nil || h.store == nil || len(list) == 0 {
		return
	}
	keys := make([]string, len(list))
	for i := range list {
		keys[i] = list[i].Key
	}
	latest, _ := h.store.LatestCompactRequestsBySession(ctx, keys)
	for i := range list {
		ok, _, reason := h.evalSessionAutoCompact(ctx, list[i])
		list[i].SupportsAutoCompact = ok
		if !ok && list[i].Tool == protocol.ToolAgy && isManagedSession(list[i]) && list[i].State != store.StateEnded {
			list[i].AutoCompactReason = reason
		} else {
			list[i].AutoCompactReason = ""
		}
		if r, exists := latest[list[i].Key]; exists {
			v := r.View()
			list[i].Compact = &v
		}
	}
}

func (h *Hub) enrichSessionCompact(ctx context.Context, x *store.Session) {
	if h == nil || h.store == nil || x == nil {
		return
	}
	ok, _, reason := h.evalSessionAutoCompact(ctx, *x)
	x.SupportsAutoCompact = ok
	if !ok && x.Tool == protocol.ToolAgy && isManagedSession(*x) && x.State != store.StateEnded {
		x.AutoCompactReason = reason
	} else {
		x.AutoCompactReason = ""
	}
	if r, err := h.store.LatestCompactRequest(ctx, x.Key); err == nil {
		v := r.View()
		x.Compact = &v
	}
}

// handleCompactAck 收到 daemon 对 CompactSessionReq 的同步接手回执。
func (h *Hub) handleCompactAck(dev store.Device, ack protocol.CompactSessionAck) {
	h.compactMu.Lock()
	ch := h.compactAckWaiters[ack.RequestID]
	delete(h.compactAckWaiters, ack.RequestID)
	h.compactMu.Unlock()
	if ch != nil {
		select {
		case ch <- ack:
		default:
		}
	}
}

func compactStatusRank(st string) int {
	switch st {
	case protocol.CompactRequested:
		return 0
	case protocol.CompactWaitingIdle:
		return 1
	case protocol.CompactRunning:
		return 2
	case protocol.CompactConfirmed:
		return 3
	case protocol.CompactRecovered:
		return 4
	default:
		return -1
	}
}

// handleCompactResult 接收 daemon 上报的压缩与恢复状态迁移，严格校验归属设备、实例与单调状态机，拒绝旧回报或逆向覆盖。
func (h *Hub) handleCompactResult(ctx context.Context, dev store.Device, res protocol.CompactResult) bool {
	if h == nil || h.store == nil || strings.TrimSpace(res.RequestID) == "" {
		return false
	}
	cur, err := h.store.GetCompactRequest(ctx, res.RequestID)
	if err != nil {
		return true // 未知历史编号直接确认，防止 daemon 无限重传
	}
	if cur.DeviceID != "" && cur.DeviceID != dev.ID {
		return false
	}
	if cur.SessionKey != res.SessionKey {
		return false
	}
	// 旧实例回执绝不改变新实例或已绑定实例的请求状态。
	if cur.Instance != "" && res.Instance != "" && cur.Instance != res.Instance {
		return true
	}
	// 终态不可被后续旧回报覆盖；相同状态幂等确认。
	if protocol.IsCompactTerminal(cur.Status) {
		return true
	}
	if cur.Status == res.Status {
		return true
	}

	now := res.At
	if now.IsZero() {
		now = time.Now().UTC()
	}

	switch res.Status {
	case protocol.CompactWaitingIdle, protocol.CompactRunning, protocol.CompactConfirmed, protocol.CompactRecovered:
		if compactStatusRank(res.Status) <= compactStatusRank(cur.Status) {
			return true // 乱序旧状态直接忽略并确认
		}
		if res.Status == protocol.CompactRecovered && cur.Status != protocol.CompactConfirmed && res.ConfirmedCheckpointStep < 0 {
			return true // 未经确认压缩不得直接标已恢复
		}
		cur.Status = res.Status
		if cur.Instance == "" && res.Instance != "" {
			cur.Instance = res.Instance
		}
		if res.Source != "" {
			cur.Source = res.Source
		}
		if res.BaseCheckpointStep >= 0 || cur.BaseCheckpointStep < 0 {
			cur.BaseCheckpointStep = res.BaseCheckpointStep
		}
		if res.BaseMaxStep >= 0 || cur.BaseMaxStep < 0 {
			cur.BaseMaxStep = res.BaseMaxStep
		}
		switch res.Status {
		case protocol.CompactWaitingIdle:
			cur.ExemptionArmed = true
			if cur.AcceptedAt == nil {
				t := now
				cur.AcceptedAt = &t
			}
		case protocol.CompactRunning:
			if cur.StartedAt == nil {
				t := now
				cur.StartedAt = &t
			}
		case protocol.CompactConfirmed:
			if res.ConfirmedCheckpointStep > cur.ConfirmedCheckpointStep {
				cur.ConfirmedCheckpointStep = res.ConfirmedCheckpointStep
			}
			cur.CompactionCounted = true
			if cur.ConfirmedAt == nil {
				t := now
				cur.ConfirmedAt = &t
			}
			cur.Reason = ""
		case protocol.CompactRecovered:
			if res.ConfirmedCheckpointStep > cur.ConfirmedCheckpointStep {
				cur.ConfirmedCheckpointStep = res.ConfirmedCheckpointStep
			}
			cur.CompactionCounted = true
			if cur.ConfirmedAt == nil {
				t := now
				cur.ConfirmedAt = &t
			}
			t := now
			cur.RecoveredAt = &t
			cur.ExemptionArmed = false
			cur.Reason = ""
		}
	case protocol.CompactCancelled:
		// 已确认压缩后不允许回退为 cancelled。
		if cur.Status == protocol.CompactConfirmed {
			return true
		}
		cur.Status = protocol.CompactCancelled
		cur.ExemptionArmed = false
		if res.Source != "" {
			cur.Source = res.Source
		}
		if res.ConfirmedCheckpointStep > cur.ConfirmedCheckpointStep {
			cur.ConfirmedCheckpointStep = res.ConfirmedCheckpointStep
		}
		cur.Reason = strings.TrimSpace(res.Reason)
	case protocol.CompactFailed, protocol.CompactUnknown:
		cur.Status = res.Status
		cur.ExemptionArmed = false
		if res.Source != "" {
			cur.Source = res.Source
		}
		cur.Reason = strings.TrimSpace(res.Reason)
	default:
		return true
	}

	cur.UpdatedAt = now
	if err := h.store.UpdateCompactRequest(ctx, cur); err != nil {
		h.log.Warn("更新压缩请求状态失败", "request_id", cur.RequestID, "status", cur.Status, "err", err)
		return false
	}
	h.sessionChanged(cur.SessionKey)
	h.broker.publish("sessions")
	return true
}

// cancelActiveCompactForSession 在用户停下、中止本轮或结束会话时联动取消进行中的压缩申请。
func (h *Hub) cancelActiveCompactForSession(ctx context.Context, sessionKey, reason string) {
	if h == nil || h.store == nil || sessionKey == "" {
		return
	}
	cur, err := h.store.ActiveCompactRequest(ctx, sessionKey)
	if err != nil {
		return
	}
	if cur.Status == protocol.CompactConfirmed {
		return // 压缩已确认落盘，不再改判取消
	}
	h.mu.Lock()
	c := h.conns[cur.DeviceID]
	h.mu.Unlock()
	if c != nil && c.supportsAgyCompact() {
		c.send(protocol.Envelope{
			Type: protocol.MsgCompactCancel,
			CompactCancel: &protocol.CompactCancelReq{
				RequestID:  cur.RequestID,
				SessionKey: cur.SessionKey,
				Reason:     reason,
			},
		})
	}
	if c == nil || cur.Status == protocol.CompactRequested {
		cur.Status = protocol.CompactCancelled
		cur.ExemptionArmed = false
		cur.Reason = reason
		cur.UpdatedAt = time.Now().UTC()
		_ = h.store.UpdateCompactRequest(ctx, cur)
		h.sessionChanged(cur.SessionKey)
		h.broker.publish("sessions")
	}
}

func manualCompactSuggestion(x store.Session) string {
	switch x.Tool {
	case protocol.ToolAgy, protocol.ToolCodex:
		return "/compact"
	default:
		return "/compact"
	}
}

type agentCompactIn struct {
	Body struct {
		SessionKey string   `json:"session_key" doc:"调用方自身会话键（不能指定其他会话）"`
		Target     string   `json:"target,omitempty" doc:"禁止使用：session_compact 仅允许为当前会话自身申请"`
		Force      bool     `json:"force,omitempty" doc:"禁止使用：第一期不支持强制压缩标志"`
		Command    string   `json:"command,omitempty" doc:"禁止使用：第一期由系统固定执行裸 /compact，不能自定义命令"`
		Focus      string   `json:"focus,omitempty" doc:"阶段结论、关键约束、已排除方向（最多 300 字）"`
		KeepFiles  []string `json:"keep_files,omitempty" doc:"工作区内的相对路径清单（最多 10 条，仅记录引用，不嵌入文件内容）"`
		NextStep   string   `json:"next_step,omitempty" doc:"后续意图简述（最多 300 字，不授予执行权限、不拼入压缩命令）"`
	}
}

type agentCompactOut struct {
	Body struct {
		Accepted            bool   `json:"accepted" doc:"压缩申请是否已持久化并由目标设备接手"`
		Deduplicated        bool   `json:"deduplicated,omitempty" doc:"是否命中当前会话已有未完成申请的去重结果"`
		SupportsAutoCompact bool   `json:"supports_auto_compact" doc:"当前会话是否支持按申请自动压缩"`
		RequestID           string `json:"request_id,omitempty" doc:"持久化压缩申请编号（未受理时为空）"`
		Status              string `json:"status" enum:"requested,waiting_idle,running,confirmed,recovered,manual_only,rejected"`
		ManualSuggestion    string `json:"manual_suggestion,omitempty" doc:"不可自动压缩时的手动压缩命令建议"`
		Reason              string `json:"reason,omitempty" doc:"不可用或拒绝原因"`
		Message             string `json:"message" doc:"给会话的清晰说明与本轮收尾指引"`
	}
}

func (h *Hub) registerSessionCompactAgent(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "agent-compact-session",
		Method:      http.MethodPost,
		Path:        "/api/agent/sessions/compact",
		Tags:        []string{"agent"},
		Summary:     "按申请压缩当前会话上下文（R-904 第一期）：仅对设备所有者明确开启、项目允许且已验证的托管 agy 1.6.0 ACP 会话受理",
	}, h.handleAgentCompactSession)
}

func (h *Hub) registerSessionCompactWeb(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "cancel-session-compact",
		Method:      http.MethodPost,
		Path:        "/api/sessions/{key}/compact/cancel",
		Tags:        []string{"sessions"},
		Summary:     "取消会话当前进行中的按申请上下文压缩（R-904，仅所有者可调用）",
	}, func(ctx context.Context, in *struct {
		Key string `path:"key"`
	}) (*okBody, error) {
		x, err := h.store.GetSession(ctx, in.Key)
		if err != nil {
			return nil, apiErr(err)
		}
		cur, err := h.store.ActiveCompactRequest(ctx, x.Key)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil, huma.Error409Conflict("当前没有进行中的上下文压缩申请")
			}
			return nil, apiErr(err)
		}
		if cur.Status == protocol.CompactConfirmed {
			return nil, huma.Error409Conflict("上下文压缩已确认完成，正在恢复，无法取消")
		}
		h.cancelActiveCompactForSession(ctx, x.Key, "用户取消了压缩申请")
		return ok(), nil
	})
}

func (h *Hub) handleAgentCompactSession(ctx context.Context, in *agentCompactIn) (*agentCompactOut, error) {
	b := in.Body
	if strings.TrimSpace(b.Target) != "" {
		return nil, huma.Error400BadRequest("session_compact 只能为当前会话自身申请，不能指定 target 或其他会话")
	}
	if b.Force {
		return nil, huma.Error400BadRequest("第一期不支持强制压缩标志（force），请在自然停顿点按申请压缩")
	}
	if strings.TrimSpace(b.Command) != "" {
		return nil, huma.Error400BadRequest("不能自定义压缩命令（command），第一期由纸鸢固定执行独立裸 /compact")
	}
	callerKey := strings.TrimSpace(b.SessionKey)
	if callerKey == "" {
		return nil, huma.Error403Forbidden("认不出当前调用会话：请在会话内调用 session_compact")
	}
	x, err := h.store.GetSession(ctx, callerKey)
	if err != nil {
		return nil, huma.Error403Forbidden("认不出调用的会话 " + callerKey)
	}
	if dev, ok := deviceFrom(ctx); ok && dev.ID != x.DeviceID {
		return nil, huma.Error403Forbidden("调用的会话 " + callerKey + " 不在这台设备上，不能代它申请压缩")
	}
	focus, keepFiles, nextStep, verr := protocol.ValidateCompactFields(b.Focus, b.KeepFiles, b.NextStep)
	if verr != nil {
		return nil, huma.Error400BadRequest(verr.Error())
	}

	out := &agentCompactOut{}
	supported, _, why := h.evalSessionAutoCompact(ctx, x)
	if !supported {
		out.Body.Accepted = false
		out.Body.SupportsAutoCompact = false
		out.Body.Status = "manual_only"
		out.Body.Reason = why
		out.Body.ManualSuggestion = manualCompactSuggestion(x)
		out.Body.Message = fmt.Sprintf("当前会话不支持按申请自动压缩上下文（%s）。未登记压缩请求，原待命方式不变；如需压缩请由用户在会话中手动执行 %s。", why, out.Body.ManualSuggestion)
		return out, nil
	}

	cap, _ := h.compactCapFor(x.Key)

	// 去重：同一会话实例已有未完成请求直接返回现有请求，不重复调用模型。
	if existing, err := h.store.ActiveCompactRequest(ctx, x.Key); err == nil {
		if existing.Instance == "" || cap.Instance == "" || existing.Instance == cap.Instance {
			out.Body.Accepted = true
			out.Body.Deduplicated = true
			out.Body.SupportsAutoCompact = true
			out.Body.RequestID = existing.RequestID
			out.Body.Status = existing.Status
			out.Body.Message = fmt.Sprintf("本会话已有进行中的压缩申请（%s，当前状态：%s），已复用原申请，不会重复压缩。请直接结束本轮，不要再启动新任务或挂 ks wait。", existing.RequestID, compactStatusLabel(existing.Status))
			return out, nil
		}
		// 实例已更换：把旧实例残留申请收口为 cancelled / unknown 后再登记新申请。
		if existing.Status == protocol.CompactRunning {
			existing.Status = protocol.CompactUnknown
		} else {
			existing.Status = protocol.CompactCancelled
		}
		existing.ExemptionArmed = false
		existing.Reason = "原会话实例已更换"
		existing.UpdatedAt = time.Now().UTC()
		_ = h.store.UpdateCompactRequest(ctx, existing)
	}

	h.mu.Lock()
	c := h.conns[x.DeviceID]
	h.mu.Unlock()
	if c == nil || !c.supportsAgyCompact() {
		out.Body.Accepted = false
		out.Body.SupportsAutoCompact = false
		out.Body.Status = "manual_only"
		out.Body.Reason = compactDeviceOfflineReason
		out.Body.ManualSuggestion = manualCompactSuggestion(x)
		out.Body.Message = fmt.Sprintf("无法向所在设备下发压缩申请（%s）。未登记压缩请求，原待命方式不变；如需压缩请手动执行 %s。", compactDeviceOfflineReason, out.Body.ManualSuggestion)
		return out, nil
	}

	now := time.Now().UTC()
	reqRec, err := h.store.CreateCompactRequest(ctx, store.CompactRequest{
		RequestID:               protocol.NewID(),
		SessionKey:              x.Key,
		DeviceID:                x.DeviceID,
		ProjectID:               x.ProjectID,
		Instance:                cap.Instance,
		ApplyTurn:               x.Turns,
		Status:                  protocol.CompactRequested,
		Source:                  protocol.CompactSourceAgent,
		Focus:                   focus,
		KeepFiles:               keepFiles,
		NextStep:                nextStep,
		BaseCheckpointStep:      -1,
		BaseMaxStep:             -1,
		ConfirmedCheckpointStep: -1,
		ExemptionArmed:          false,
		CreatedAt:               now,
		UpdatedAt:               now,
	})
	if err != nil {
		return nil, apiErr(err)
	}

	ackCh := make(chan protocol.CompactSessionAck, 1)
	h.compactMu.Lock()
	h.compactAckWaiters[reqRec.RequestID] = ackCh
	h.compactMu.Unlock()
	defer func() {
		h.compactMu.Lock()
		delete(h.compactAckWaiters, reqRec.RequestID)
		h.compactMu.Unlock()
	}()

	c.send(protocol.Envelope{
		Type: protocol.MsgCompactSession,
		CompactSession: &protocol.CompactSessionReq{
			RequestID:  reqRec.RequestID,
			SessionKey: x.Key,
			Instance:   cap.Instance,
			ApplyTurn:  x.Turns,
			Focus:      focus,
			KeepFiles:  keepFiles,
			NextStep:   nextStep,
		},
	})

	waitCtx, cancel := context.WithTimeout(ctx, compactAckTimeout)
	defer cancel()
	var ack protocol.CompactSessionAck
	var gotAck bool
	select {
	case ack = <-ackCh:
		gotAck = true
	case <-waitCtx.Done():
	}

	if !gotAck || !ack.Accepted {
		reason := ack.Reason
		if !gotAck {
			reason = "等待目标设备接手压缩申请超时，未开启单轮待命豁免"
		}
		if reason == "" {
			reason = "目标设备拒绝接手本次压缩申请"
		}
		reqRec.Status = protocol.CompactFailed
		reqRec.ExemptionArmed = false
		reqRec.Reason = reason
		reqRec.UpdatedAt = time.Now().UTC()
		_ = h.store.UpdateCompactRequest(ctx, reqRec)
		h.sessionChanged(x.Key)
		h.broker.publish("sessions")

		out.Body.Accepted = false
		out.Body.SupportsAutoCompact = false
		out.Body.Status = "rejected"
		out.Body.Reason = reason
		out.Body.ManualSuggestion = manualCompactSuggestion(x)
		out.Body.Message = fmt.Sprintf("未能受理压缩申请：%s。未改变原待命方式；如需压缩请由用户手动执行 %s。", reason, out.Body.ManualSuggestion)
		return out, nil
	}

	// 若 daemon 命中并发去重返回了另一条已有 request_id，则关闭本次多余记录并回报原记录。
	if ack.Deduplicated && ack.RequestID != "" && ack.RequestID != reqRec.RequestID {
		reqRec.Status = protocol.CompactCancelled
		reqRec.Reason = "已合并到现有压缩申请 " + ack.RequestID
		reqRec.UpdatedAt = time.Now().UTC()
		_ = h.store.UpdateCompactRequest(ctx, reqRec)
		out.Body.Accepted = true
		out.Body.Deduplicated = true
		out.Body.SupportsAutoCompact = true
		out.Body.RequestID = ack.RequestID
		out.Body.Status = ack.Status
		out.Body.Message = fmt.Sprintf("本会话已有进行中的压缩申请（%s），已复用原申请。请直接结束本轮，不要再挂 ks wait。", ack.RequestID)
		return out, nil
	}

	acceptedAt := time.Now().UTC()
	reqRec.Status = protocol.CompactWaitingIdle
	if ack.Status != "" {
		reqRec.Status = ack.Status
	}
	if ack.Instance != "" {
		reqRec.Instance = ack.Instance
	}
	reqRec.BaseCheckpointStep = ack.BaseCheckpointStep
	reqRec.BaseMaxStep = ack.BaseMaxStep
	reqRec.ExemptionArmed = true
	reqRec.AcceptedAt = &acceptedAt
	reqRec.UpdatedAt = acceptedAt
	_ = h.store.UpdateCompactRequest(ctx, reqRec)
	h.sessionChanged(x.Key)
	h.broker.publish("sessions")

	out.Body.Accepted = true
	out.Body.Deduplicated = ack.Deduplicated
	out.Body.SupportsAutoCompact = true
	out.Body.RequestID = reqRec.RequestID
	out.Body.Status = reqRec.Status
	out.Body.Message = fmt.Sprintf("已登记并由目标设备接手压缩申请（%s，状态：%s）。本轮结束时纸鸢已豁免一次常驻待命检查：请直接给出简短收尾回复并结束本轮，不要再运行 ks wait、后台命令或子任务；等本轮完全空闲后，纸鸢会在原会话单独执行裸 /compact，并在核验新检查点后恢复收信。", reqRec.RequestID, compactStatusLabel(reqRec.Status))
	return out, nil
}

func compactStatusLabel(st string) string {
	switch st {
	case protocol.CompactRequested:
		return compactStatusRequested
	case protocol.CompactWaitingIdle:
		return compactStatusWaitingIdle
	case protocol.CompactRunning:
		return compactStatusRunning
	case protocol.CompactConfirmed:
		return compactStatusConfirmed
	case protocol.CompactRecovered:
		return compactStatusRecovered
	case protocol.CompactFailed:
		return compactStatusFailed
	case protocol.CompactCancelled:
		return compactStatusCancelled
	case protocol.CompactUnknown:
		return compactStatusUnknown
	default:
		return st
	}
}
