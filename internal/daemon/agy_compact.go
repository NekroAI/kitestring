package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const (
	defaultCompactWaitTimeout    = 5 * time.Minute
	defaultCompactExecTimeout    = 2 * time.Minute
	defaultCompactRecoverTimeout = 30 * time.Second
	defaultCompactConfirmGrace   = 2 * time.Second
	compactPollInterval          = 50 * time.Millisecond
	compactWatchTick             = time.Second
	compactRecoveryRetryInterval = 2 * time.Second
)

// SetCompactTimeouts 供测试缩短压缩等待空闲、执行、确认与恢复超时。
func (d *Daemon) SetCompactTimeouts(wait, exec, recover, confirmGrace time.Duration) {
	d.mu.Lock()
	d.compactWaitTimeout = wait
	d.compactExecTimeout = exec
	d.compactRecoverTimeout = recover
	d.compactConfirmGrace = confirmGrace
	d.mu.Unlock()
}

// SetCompactStateNoteFetcher 供测试注入或模拟压缩后读取 Hub stateNote 失败/重试行为。
func (d *Daemon) SetCompactStateNoteFetcher(fn func(ctx context.Context, key, source string) (string, error)) {
	d.mu.Lock()
	d.compactStateNoteFn = fn
	d.mu.Unlock()
}

func (d *Daemon) compactDurations() (wait, exec, recover, confirmGrace time.Duration) {
	d.mu.Lock()
	wait = d.compactWaitTimeout
	exec = d.compactExecTimeout
	recover = d.compactRecoverTimeout
	confirmGrace = d.compactConfirmGrace
	d.mu.Unlock()
	if wait <= 0 {
		wait = defaultCompactWaitTimeout
	}
	if exec <= 0 {
		exec = defaultCompactExecTimeout
	}
	if recover <= 0 {
		recover = defaultCompactRecoverTimeout
	}
	if confirmGrace <= 0 {
		confirmGrace = defaultCompactConfirmGrace
	}
	return wait, exec, recover, confirmGrace
}

func acpInstanceID(pid int, pstart string) string {
	if pid > 0 && strings.TrimSpace(pstart) != "" {
		return fmt.Sprintf("%d@%s", pid, strings.TrimSpace(pstart))
	}
	return fmt.Sprintf("acp-%d@%s", pid, protocol.NewID())
}

// resolveManagedAgyTranscript 查找托管 agy 会话对应的本地对话记录路径（不修改文件）。
func (d *Daemon) resolveManagedAgyTranscript(key, convID string) string {
	d.mu.Lock()
	tp := ""
	if info := d.sessions[key]; info != nil {
		tp = info.transcript
	}
	d.mu.Unlock()
	if tp != "" {
		if fi, err := os.Stat(tp); err == nil && !fi.IsDir() {
			return tp
		}
	}
	if convID == "" {
		_, convID, _ = strings.Cut(key, ":")
	}
	if convID == "" {
		return ""
	}
	resolved := resolveAgyTranscript(convID, nil, nil)
	if resolved != "" {
		d.mu.Lock()
		if d.sessions[key] == nil {
			d.sessions[key] = &sessionInfo{}
		}
		if d.sessions[key].transcript == "" {
			d.sessions[key].transcript = resolved
		}
		d.mu.Unlock()
	}
	return resolved
}

func (d *Daemon) hasPendingPermLocked(key string) bool {
	for _, pp := range d.pendingPerms {
		if pp != nil && pp.sessionKey == key {
			return true
		}
	}
	return false
}

func (d *Daemon) pendingPermCountLocked(key string) int {
	n := 0
	for _, pp := range d.pendingPerms {
		if pp != nil && pp.sessionKey == key {
			n++
		}
	}
	return n
}

func (d *Daemon) stopReminderDeliveredLocked(key string) bool {
	for _, dec := range d.decisions {
		if dec.SessionKey == key && dec.Kind == "role" && dec.Question == protocol.StopQuestion && (dec.Delivered || d.q.wasDelivered(dec.ID, key)) {
			return true
		}
	}
	return false
}

func (d *Daemon) hasStopNoticeLocked(key string) bool {
	for _, dec := range d.decisions {
		if dec.SessionKey == key && dec.Kind == "role" && dec.Question == protocol.StopQuestion {
			return true
		}
	}
	return false
}

func (d *Daemon) isCompactRunningLocked(key string) bool {
	if d.compactRunning != nil && d.compactRunning[key] != "" {
		return true
	}
	if mp := d.managed[key]; mp != nil {
		mp.mu.Lock()
		c := mp.compacting
		mp.mu.Unlock()
		return c
	}
	return false
}

func (d *Daemon) isCompactRunning(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.isCompactRunningLocked(key)
}

func (d *Daemon) isCompactCancelRequested(reqID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.compactCancelled != nil && d.compactCancelled[reqID]
}

func (d *Daemon) markCompactCancelRequested(reqID string) {
	if reqID == "" {
		return
	}
	d.mu.Lock()
	if d.compactCancelled == nil {
		d.compactCancelled = map[string]bool{}
	}
	d.compactCancelled[reqID] = true
	d.mu.Unlock()
}

func (d *Daemon) clearCompactCancelRequested(reqID string) {
	if reqID == "" {
		return
	}
	d.mu.Lock()
	delete(d.compactCancelled, reqID)
	d.mu.Unlock()
}

// noteAgyFullyIdle 记录 agy 顶层 Stop 上报的 fullyIdle 状态，并在完全空闲时触发待执行的压缩调度（R-904）。
func (d *Daemon) noteAgyFullyIdle(key, instance string, fullyIdle bool) {
	d.mu.Lock()
	mp := d.managed[key]
	if mp != nil {
		mp.mu.Lock()
		if instance == "" || mp.instance == "" || mp.instance == instance {
			v := fullyIdle
			mp.lastFullyIdle = &v
			mp.lastFullyIdleAt = time.Now().UTC()
		}
		mp.mu.Unlock()
	}
	d.mu.Unlock()
	if fullyIdle {
		d.maybeScheduleCompact(key)
	}
}

// noteAgyTurnStarted 清除上一轮的 fullyIdle 快照，并确认最早一条在途 ACP prompt 已获宿主接受。
func (d *Daemon) noteAgyTurnStarted(key string) {
	d.mu.Lock()
	mp := d.managed[key]
	if mp != nil {
		mp.mu.Lock()
		mp.lastFullyIdle = nil
		mp.mu.Unlock()
	}
	d.mu.Unlock()
	d.confirmOldestManagedPromptAccepted(key)
}

// noteCompactStopHookLocked 记录受控裸 /compact 执行期间到达的 Stop hook 辅助信号。
func (d *Daemon) noteCompactStopHookLocked(key string, payload map[string]any) {
	if d.compactStopHooks == nil {
		d.compactStopHooks = map[string]string{}
	}
	d.compactStopHooks[key] = firstNonEmptyString(payload, "terminationReason", "termination_reason")
}

// evalCompactCap 在本机实时判定某个托管 agy ACP 会话的压缩能力（不依赖 Hub 缓存或 auto_started）。
func (d *Daemon) evalCompactCap(key string) protocol.CompactCapability {
	now := time.Now().UTC()
	cap := protocol.CompactCapability{
		SessionKey: key,
		UpdatedAt:  now,
	}
	shellsN := 0
	if d.shells != nil {
		shellsN, _ = d.shells.runningInfo(key)
	}

	d.mu.Lock()
	mp := d.managed[key]
	subN, _ := d.activeAgySubsLocked(key)
	pendingSubs := 0
	if mp != nil {
		pendingSubs = len(d.agyPendingSubs[mp.convID])
	}
	permN := d.pendingPermCountLocked(key)
	ksWait := d.hasActiveWaitLocked(key) || d.parkedWait[key] > 0 || d.waitDelivering[key] > 0 || d.pendingWaitDelivery[key] != ""
	var acp *relay.ACPClient
	var tool, convID, inst, model, mode string
	var completedReplies int
	if mp != nil {
		mp.mu.Lock()
		acp = mp.acp
		tool = mp.tool
		convID = mp.convID
		inst = mp.instance
		model = mp.model
		mode = mp.mode
		completedReplies = mp.completedReplies
		mp.mu.Unlock()
	}
	d.mu.Unlock()

	cap.Instance = inst
	cap.ActiveSubagents = subN + pendingSubs
	cap.RunningShells = shellsN
	cap.PendingPerms = permN
	cap.KsWaitActive = ksWait
	cap.Model = model
	cap.Mode = mode

	if mp == nil || tool != protocol.ToolAgy || acp == nil || !acp.Alive() {
		cap.Reason = "当前会话未由可达的 agy ACP 进程实际托管，仅支持手动 /compact"
		return cap
	}
	cap.ManagedACP = true
	cap.CanResume = true
	cap.HostVersion = strings.TrimSpace(acp.AgentVersion())
	cap.VersionOK = cap.HostVersion != "" && relay.AgyVersionAtLeast(cap.HostVersion, protocol.AgyACPCompactMinVersion)
	hasCmd, seenCmd, _ := acp.HasCompactCommand()
	cap.HasCompactCmd = hasCmd

	tp := d.resolveManagedAgyTranscript(key, convID)
	var meta agyMeta
	if tp != "" {
		meta = readAgyTranscriptMeta(tp)
		cap.CanVerify = true
	}
	cap.HasModelReply = completedReplies > 0 || meta.hasModelReply

	switch {
	case !cap.VersionOK:
		if cap.HostVersion == "" {
			cap.Reason = fmt.Sprintf("未能确认 agy ACP 版本（需要 %s 及以上已验证版本），仅支持手动 /compact", protocol.AgyACPCompactMinVersion)
		} else {
			cap.Reason = fmt.Sprintf("当前 agy 版本 %s 低于已验证版本 %s，仅支持手动 /compact", cap.HostVersion, protocol.AgyACPCompactMinVersion)
		}
		return cap
	case !hasCmd:
		if !seenCmd {
			cap.Reason = "尚未收到 agy ACP 的可用命令列表（compact），暂无法确认支持原生压缩"
		} else {
			cap.Reason = "当前 agy ACP 会话未公布 compact 命令，仅支持手动 /compact"
		}
		return cap
	case !cap.CanVerify:
		cap.Reason = "未找到当前会话的对话记录文件（transcript），无法核验压缩检查点，仅支持手动 /compact"
		return cap
	case !cap.HasModelReply:
		cap.Reason = "当前会话尚未完成至少一次模型回复，请先完成一轮对话后再申请压缩"
		return cap
	}

	cap.CanSendNative = true
	return cap
}

// reportCompactCaps 向 Hub 上报本机所有托管 agy ACP 会话的最新运行态压缩能力快照（覆盖式）。
func (d *Daemon) reportCompactCaps() {
	d.mu.Lock()
	connected := d.connected
	keys := make([]string, 0, len(d.managed))
	for k, mp := range d.managed {
		if mp != nil && mp.tool == protocol.ToolAgy {
			keys = append(keys, k)
		}
	}
	d.mu.Unlock()
	if !connected {
		return
	}
	caps := make([]protocol.CompactCapability, 0, len(keys))
	for _, k := range keys {
		caps = append(caps, d.evalCompactCap(k))
	}
	d.sendDirect(protocol.Envelope{
		Type:        protocol.MsgCompactCap,
		CompactCaps: caps,
	})
}

// handleCompactEligible 收到 Hub 下发的压缩授权会话集合；若某会话授权被撤销，立即取消其等待中的压缩申请。
func (d *Daemon) handleCompactEligible(eligible map[string]bool) {
	if eligible == nil {
		eligible = map[string]bool{}
	}
	d.mu.Lock()
	d.compactEligible = eligible
	d.hasCompactEligible = true
	d.mu.Unlock()

	if d.q == nil {
		return
	}
	for _, rec := range d.q.compactListActive() {
		if !eligible[rec.SessionKey] && (rec.Status == protocol.CompactWaitingIdle || rec.Status == protocol.CompactRunning) {
			d.handleCompactCancel(protocol.CompactCancelReq{
				RequestID:  rec.RequestID,
				SessionKey: rec.SessionKey,
				Reason:     "按申请压缩授权已关闭，已取消待执行的压缩申请",
			})
		}
	}
}

func (d *Daemon) isCompactAuthorizedLocked(key string) bool {
	if !d.hasCompactEligible {
		return true // 尚未收到覆盖集合前以 Hub 本次下发的 CompactSessionReq 授权为准
	}
	return d.compactEligible[key]
}

// handleCompactSession 处理 Hub 下发的受控压缩申请：实时核验运行态与互斥条件、持久化、登记单轮待命豁免并立即回传 Ack。
func (d *Daemon) handleCompactSession(req protocol.CompactSessionReq) {
	ack := protocol.CompactSessionAck{
		RequestID:          req.RequestID,
		SessionKey:         req.SessionKey,
		BaseCheckpointStep: -1,
		BaseMaxStep:        -1,
	}
	sendAck := func() {
		d.sendDirect(protocol.Envelope{
			Type:       protocol.MsgCompactAck,
			CompactAck: &ack,
		})
	}
	defer sendAck()

	if strings.TrimSpace(req.RequestID) == "" || strings.TrimSpace(req.SessionKey) == "" {
		ack.Reason = "缺少压缩请求编号或会话标识"
		return
	}
	if d.isShuttingDown() {
		ack.Reason = "设备后台服务正在重启，请稍后重试"
		return
	}

	cap := d.evalCompactCap(req.SessionKey)
	if !cap.CanSendNative || !cap.CanVerify || !cap.CanResume {
		ack.Instance = cap.Instance
		ack.Reason = cap.Reason
		if ack.Reason == "" {
			ack.Reason = "当前会话不满足自动压缩条件，仅支持手动 /compact"
		}
		return
	}
	if req.Instance != "" && cap.Instance != "" && req.Instance != cap.Instance {
		ack.Instance = cap.Instance
		ack.Reason = "会话实例已变化，请重新核对状态后再申请压缩"
		return
	}
	if cap.ActiveSubagents > 0 {
		ack.Instance = cap.Instance
		ack.Reason = "当前仍有活跃子任务在运行，第一期暂不支持带活跃子任务自动压缩，请等子任务全部结束后再申请"
		return
	}
	if cap.KsWaitActive {
		ack.Instance = cap.Instance
		ack.Reason = "当前会话已有运行中的待命等待（ks wait），第一期不强杀待命；请先等本次待命结束后再申请，或手动执行 /compact"
		return
	}
	if cap.PendingPerms > 0 {
		ack.Instance = cap.Instance
		ack.Reason = "当前会话有待处理的授权请求，请先完成审批后再申请压缩"
		return
	}

	d.mu.Lock()
	stopping := d.hasStopNoticeLocked(req.SessionKey)
	authOK := d.isCompactAuthorizedLocked(req.SessionKey)
	d.mu.Unlock()
	if stopping {
		ack.Instance = cap.Instance
		ack.Reason = "会话已收到停下提醒，停止意图优先，不再登记压缩申请"
		return
	}
	if !authOK {
		ack.Instance = cap.Instance
		ack.Reason = "设备或项目未开启按申请压缩上下文授权，仅支持手动 /compact"
		return
	}

	// 去重：同会话同实例已有未完成请求时直接返回已有请求，不重复登记。
	if existing, ok := d.q.compactActiveForSession(req.SessionKey); ok {
		if existing.Instance == cap.Instance {
			ack.Accepted = true
			ack.Deduplicated = true
			ack.RequestID = existing.RequestID
			ack.Status = existing.Status
			ack.Instance = existing.Instance
			ack.BaseCheckpointStep = existing.BaseCheckpointStep
			ack.BaseMaxStep = existing.BaseMaxStep
			return
		}
		// 旧实例残留未终结请求：先对账收口再接新申请
		d.reconcileStaleCompactInstance(existing, "原会话实例已更换，旧压缩申请已结束")
	}

	tp := d.resolveManagedAgyTranscript(req.SessionKey, "")
	meta := readAgyTranscriptMeta(tp)
	if !meta.hasModelReply {
		// 复核一次 completedReplies
		d.mu.Lock()
		mp := d.managed[req.SessionKey]
		cr := 0
		if mp != nil {
			mp.mu.Lock()
			cr = mp.completedReplies
			mp.mu.Unlock()
		}
		d.mu.Unlock()
		if cr <= 0 {
			ack.Instance = cap.Instance
			ack.Reason = "当前会话尚未完成至少一次模型回复，请先完成一轮对话后再申请压缩"
			return
		}
	}

	now := time.Now().UTC()
	waitDur, _, _, _ := d.compactDurations()
	rec := compactReqRec{
		RequestID:               req.RequestID,
		SessionKey:              req.SessionKey,
		Instance:                cap.Instance,
		ApplyTurn:               req.ApplyTurn,
		Status:                  protocol.CompactWaitingIdle,
		Source:                  protocol.CompactSourceAgent,
		Focus:                   req.Focus,
		KeepFiles:               append([]string(nil), req.KeepFiles...),
		NextStep:                req.NextStep,
		BaseCheckpointStep:      meta.checkpointStep,
		BaseMaxStep:             meta.maxStep,
		ConfirmedCheckpointStep: -1,
		ExemptionArmed:          true,
		ExemptionConsumed:       false,
		CreatedAt:               now,
		UpdatedAt:               now,
		WaitDeadline:            now.Add(waitDur),
		AckedStatus:             protocol.CompactWaitingIdle, // 紧接着的 CompactAck 已同步告知 waiting_idle
	}
	if err := d.q.compactUpsert(rec); err != nil {
		ack.Instance = cap.Instance
		ack.Reason = "持久化压缩申请失败：" + err.Error()
		return
	}

	ack.Accepted = true
	ack.Status = protocol.CompactWaitingIdle
	ack.Instance = rec.Instance
	ack.BaseCheckpointStep = rec.BaseCheckpointStep
	ack.BaseMaxStep = rec.BaseMaxStep

	// 若此刻已经完全空闲（如通过 CLI 在空闲态发起），异步尝试立即调度。
	d.goWatch(func() { d.maybeScheduleCompact(req.SessionKey) })
}

func (d *Daemon) reconcileStaleCompactInstance(rec compactReqRec, reason string) {
	now := time.Now().UTC()
	status := protocol.CompactCancelled
	if rec.Status == protocol.CompactRunning {
		status = protocol.CompactUnknown
	}
	rec.Status = status
	rec.ExemptionArmed = false
	rec.Reason = reason
	rec.UpdatedAt = now
	rec.AckedStatus = ""
	_ = d.q.compactUpsert(rec)
	d.sendCompactResult(rec)
}

// consumeCompactStopExemption 在 resident.go 的 stopGuard 中检查并消费单轮待命豁免（R-904）：
//   - 若当前正在执行受控裸 /compact，直接放行裸 /compact 自身的 Stop（绝不拦下要求挂 ks wait）；
//   - 若本实例有已接手且未消费的 waiting_idle 压缩申请，且本轮确实完全空闲（无后台任务/子任务/待审批/ks wait），
//     则原子消费本次单轮豁免并放行，使主轮干净收尾进入 fullyIdle。
func (d *Daemon) consumeCompactStopExemption(ev protocol.Event, fullyIdleKnown, fullyIdle bool) bool {
	if ev.Tool != protocol.ToolAgy || ev.AgentID != "" || ev.Name != "Stop" {
		return false
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	if d.isCompactRunning(key) {
		return true
	}
	if d.q == nil {
		return false
	}
	rec, ok := d.q.compactActiveForSession(key)
	if !ok || rec.Status != protocol.CompactWaitingIdle || !rec.ExemptionArmed || rec.ExemptionConsumed {
		return false
	}
	if ev.BgTasks > 0 || (fullyIdleKnown && !fullyIdle) {
		return false
	}
	d.mu.Lock()
	mp := d.managed[key]
	subN, _ := d.activeAgySubsLocked(key)
	permN := d.pendingPermCountLocked(key)
	ksWait := d.hasActiveWaitLocked(key) || d.parkedWait[key] > 0 || d.waitDelivering[key] > 0 || d.pendingWaitDelivery[key] != ""
	stopping := d.hasStopNoticeLocked(key)
	authOK := d.isCompactAuthorizedLocked(key)
	var alive bool
	var inst string
	if mp != nil {
		mp.mu.Lock()
		alive = mp.acp != nil && mp.acp.Alive()
		inst = mp.instance
		mp.mu.Unlock()
	}
	if !alive || inst != rec.Instance || (ev.Instance != "" && ev.Instance != rec.Instance) || subN > 0 || permN > 0 || ksWait || stopping || !authOK {
		d.mu.Unlock()
		return false
	}
	delete(d.stopBlocks, key)
	d.mu.Unlock()

	rec.ExemptionConsumed = true
	rec.UpdatedAt = time.Now().UTC()
	_ = d.q.compactUpsert(rec)
	return true
}

// maybeScheduleCompact 在同一短暂临界区内复核全部空闲条件并原子占用压缩执行槽位；不持锁调用模型或网络。
func (d *Daemon) maybeScheduleCompact(key string) {
	if d.q == nil || d.isShuttingDown() {
		return
	}
	rec, ok := d.q.compactActiveForSession(key)
	if !ok || rec.Status != protocol.CompactWaitingIdle {
		return
	}
	now := time.Now().UTC()
	if !rec.WaitDeadline.IsZero() && !now.Before(rec.WaitDeadline) {
		d.finishCompactTerminal(rec, protocol.CompactCancelled, protocol.CompactSourceAgent, "等待会话完全空闲超时，未执行压缩")
		return
	}
	shellsN := 0
	if d.shells != nil {
		shellsN, _ = d.shells.runningInfo(key)
	}
	if shellsN > 0 {
		return // 仍有后台 shell 在运行，等待其结束
	}

	var claimedMP *managedProc
	var cancelReason string

	// 严格加锁顺序：d.mu → mp.mu；只做内存状态检查与切换，不做任何 IO 或阻塞。
	d.mu.Lock()
	mp := d.managed[key]
	switch {
	case d.shuttingDown:
		// 正在退出，留给重启对账
	case !d.isCompactAuthorizedLocked(key):
		cancelReason = "按申请压缩授权已关闭，已取消待执行的压缩申请"
	case d.hasStopNoticeLocked(key):
		cancelReason = "会话已收到停下提醒，停止意图优先，已取消待执行的压缩申请"
	case mp == nil || mp.tool != protocol.ToolAgy:
		cancelReason = "托管 agy ACP 进程已不在，已取消待执行的压缩申请"
	default:
		subN, _ := d.activeAgySubsLocked(key)
		pendingSubs := len(d.agyPendingSubs[mp.convID])
		permN := d.pendingPermCountLocked(key)
		ksWait := d.hasActiveWaitLocked(key) || d.parkedWait[key] > 0 || d.waitDelivering[key] > 0 || d.pendingWaitDelivery[key] != ""
		stopInflight := d.agyStopInflight[key]

		mp.mu.Lock()
		acp := mp.acp
		alive := acp != nil && acp.Alive()
		sameInst := mp.instance == rec.Instance
		verOK := alive && relay.AgyVersionAtLeast(acp.AgentVersion(), protocol.AgyACPCompactMinVersion)
		hasCmd := false
		if alive {
			hasCmd, _, _ = acp.HasCompactCommand()
		}
		fullyIdle := mp.lastFullyIdle != nil && *mp.lastFullyIdle
		if !alive || !sameInst {
			cancelReason = "原 agy ACP 会话实例已退出或更换，已取消待执行的压缩申请"
		} else if !verOK || !hasCmd {
			cancelReason = "当前 agy ACP 会话不再支持原生 compact 命令，已取消待执行的压缩申请"
		} else if mp.prompts == 0 && !mp.inTurn && !mp.compacting && fullyIdle && !ksWait && subN == 0 && pendingSubs == 0 && permN == 0 && stopInflight == 0 {
			// 原子占用执行槽位并暂停普通消息投递
			mp.compacting = true
			mp.compactReqID = rec.RequestID
			mp.inTurn = true
			mp.prompts = 1
			mp.turnDone = make(chan struct{})
			if d.compactRunning == nil {
				d.compactRunning = map[string]string{}
			}
			d.compactRunning[key] = rec.RequestID
			claimedMP = mp
		}
		mp.mu.Unlock()
	}
	d.mu.Unlock()

	if cancelReason != "" {
		d.finishCompactTerminal(rec, protocol.CompactCancelled, protocol.CompactSourceAgent, cancelReason)
		return
	}
	if claimedMP == nil {
		return
	}
	d.goWatch(func() { d.runCompactAttempt(claimedMP, rec) })
}

func (d *Daemon) releaseCompactTurnSlot(mp *managedProc) {
	mp.mu.Lock()
	if mp.prompts > 0 {
		mp.prompts--
	}
	if mp.prompts <= 0 {
		mp.prompts = 0
		mp.inTurn = false
		if mp.turnDone != nil {
			close(mp.turnDone)
			mp.turnDone = nil
		}
	}
	mp.compactCancel = nil
	mp.mu.Unlock()
}

func (d *Daemon) releaseCompactPause(mp *managedProc, key string) {
	d.mu.Lock()
	delete(d.compactRunning, key)
	delete(d.compactStopHooks, key)
	d.mu.Unlock()
	if mp != nil {
		mp.mu.Lock()
		mp.compacting = false
		mp.compactReqID = ""
		mp.compactCancel = nil
		mp.mu.Unlock()
	}
}

func (d *Daemon) runCompactAttempt(mp *managedProc, rec compactReqRec) {
	key := rec.SessionKey
	d.clearCompactCancelRequested(rec.RequestID)

	mp.mu.Lock()
	acp := mp.acp
	convID := mp.convID
	cwd := mp.cwd
	mode := mp.mode
	inst := mp.instance
	completedReplies := mp.completedReplies
	mp.mu.Unlock()

	// 1. 发送前再次读盘基线：核对 ≥1 次模型回复与宿主/手动是否已先行压缩。
	tp := d.resolveManagedAgyTranscript(key, convID)
	meta := readAgyTranscriptMeta(tp)
	if tp == "" || (!meta.hasModelReply && completedReplies <= 0) {
		d.releaseCompactTurnSlot(mp)
		d.releaseCompactPause(mp, key)
		d.finishCompactTerminal(rec, protocol.CompactFailed, protocol.CompactSourceAgent, "压缩前核验失败：会话尚未完成至少一次模型回复或缺少对话记录")
		d.drainCompactPausedPrompts(key, false)
		return
	}
	if meta.checkpointStep >= 0 && meta.checkpointStep > rec.BaseCheckpointStep {
		// 宿主自动压缩或用户手动压缩已在下发前完成：撤销重复请求，单独记录来源。
		d.releaseCompactTurnSlot(mp)
		d.releaseCompactPause(mp, key)
		d.mu.Lock()
		d.ensureAgyMapsLocked()
		st := d.agyTurns[key]
		if st == nil {
			st = &agyTurnState{lastUserStep: -1, lastCheckpointStep: -1, lastWakeStep: -1}
			d.agyTurns[key] = st
		}
		emitHostPre := meta.checkpointStep > st.lastCheckpointStep
		if emitHostPre {
			st.lastCheckpointStep = meta.checkpointStep
			st.needsCompactRedeliver = true
		}
		d.mu.Unlock()
		if emitHostPre {
			d.enqueueManagedEvent(protocol.Event{
				ID:        eventID(),
				Time:      time.Now().UTC(),
				Tool:      protocol.ToolAgy,
				Name:      "PreCompact",
				SessionID: convID,
				Cwd:       cwd,
				PermMode:  mode,
				Source:    protocol.CompactSourceHost,
			})
		}
		rec.ConfirmedCheckpointStep = meta.checkpointStep
		d.finishCompactTerminal(rec, protocol.CompactCancelled, protocol.CompactSourceHost,
			fmt.Sprintf("检测到宿主或手动压缩已完成（检查点 step %d），已取消重复压缩申请", meta.checkpointStep))
		d.drainCompactPausedPrompts(key, false)
		return
	}

	attemptStart := time.Now().UTC()
	rec.Status = protocol.CompactRunning
	rec.BaseCheckpointStep = meta.checkpointStep
	rec.BaseMaxStep = meta.maxStep
	rec.StartedAt = attemptStart
	rec.UpdatedAt = attemptStart
	rec.AckedStatus = ""
	_ = d.q.compactUpsert(rec)
	d.sendCompactResult(rec)

	// 2. 不持锁执行独立纯文本裸 /compact（首字符为 /，不带附件、身份前缀或业务文本）。
	_, execDur, _, confirmGrace := d.compactDurations()
	execCtx, cancel := context.WithTimeout(context.Background(), execDur)
	mp.mu.Lock()
	mp.compactCancel = cancel
	mp.mu.Unlock()

	res, err := acp.Prompt(execCtx, "/compact", nil)
	cancel()

	// 释放本次 Prompt 占用的 inTurn/prompts，同时保持 mp.compacting=true 直到核验与恢复完成。
	d.releaseCompactTurnSlot(mp)

	if d.isShuttingDown() {
		// 正在优雅重启：保留 running 记录供重启后对账，不抢判成功或失败。
		return
	}

	// 若执行超时，发一次 session/cancel 避免子进程残留未决回合。
	timedOut := errors.Is(err, context.DeadlineExceeded)
	if timedOut && acp.Alive() {
		_ = acp.Cancel()
	}

	cancelled := d.isCompactCancelRequested(rec.RequestID) || res.StopReason == "cancelled"
	if cancelled {
		d.clearCompactCancelRequested(rec.RequestID)
		// 若取消时确认没有写入新检查点，按取消收口；不计压缩成功、不重发。
		d.releaseCompactPause(mp, key)
		d.finishCompactTerminal(rec, protocol.CompactCancelled, protocol.CompactSourceAgent, "压缩申请已取消")
		d.drainCompactPausedPrompts(key, false)
		return
	}
	if timedOut {
		d.releaseCompactPause(mp, key)
		d.finishCompactTerminal(rec, protocol.CompactUnknown, protocol.CompactSourceAgent, "压缩执行超时，结果未知，未计入压缩成功且未自动重发")
		// 超时释放暂停，但未确认宿主空闲时绝不把积压消息强行并入未知轮次。
		d.drainCompactPausedPrompts(key, true)
		return
	}
	if err != nil {
		d.releaseCompactPause(mp, key)
		if !acp.Alive() {
			d.finishCompactTerminal(rec, protocol.CompactUnknown, protocol.CompactSourceAgent, "压缩期间会话连接断开，结果未知，未计入压缩成功且未自动重发")
			return
		}
		d.finishCompactTerminal(rec, protocol.CompactFailed, protocol.CompactSourceAgent, "压缩命令执行失败："+err.Error())
		d.drainCompactPausedPrompts(key, false)
		return
	}
	if res.StopReason != "" && res.StopReason != "end_turn" {
		d.releaseCompactPause(mp, key)
		d.finishCompactTerminal(rec, protocol.CompactUnknown, protocol.CompactSourceAgent, fmt.Sprintf("压缩命令结束状态异常（%s），结果未知，未计入压缩成功", res.StopReason))
		d.drainCompactPausedPrompts(key, true)
		return
	}

	// 3. 硬判据核验：必须在同一实例的 transcript.jsonl 中找到归属本次尝试、step_index 递增的 SYSTEM/CHECKPOINT/DONE。
	cpStep, _, confirmed := d.pollConfirmedCheckpoint(tp, rec.BaseCheckpointStep, rec.BaseMaxStep, attemptStart, confirmGrace)
	mp.mu.Lock()
	stillSameInst := mp.instance == inst && mp.acp == acp
	mp.mu.Unlock()
	if !confirmed || !stillSameInst {
		d.releaseCompactPause(mp, key)
		why := "压缩命令已返回，但未核验到同实例递增的新检查点（SYSTEM/CHECKPOINT/DONE），结果未知，未计入压缩成功且未自动重发"
		if !stillSameInst {
			why = "压缩核验时会话实例已变化，无法归属结果，未计入压缩成功"
		}
		d.finishCompactTerminal(rec, protocol.CompactUnknown, protocol.CompactSourceAgent, why)
		d.drainCompactPausedPrompts(key, true)
		return
	}

	// 4. 阶段一确认（confirmed）：只计数一次、标记压后重投、向 Hub 分别确认压缩成功。
	latestMeta := readAgyTranscriptMeta(tp)
	d.mu.Lock()
	d.ensureAgyMapsLocked()
	st := d.agyTurns[key]
	if st == nil {
		st = &agyTurnState{lastUserStep: -1, lastCheckpointStep: -1, lastWakeStep: -1}
		d.agyTurns[key] = st
	}
	emitPre := cpStep > st.lastCheckpointStep
	if cpStep > st.lastCheckpointStep {
		st.lastCheckpointStep = cpStep
	}
	if latestMeta.userStep > st.lastUserStep {
		st.lastUserStep = latestMeta.userStep
	}
	st.lastUserInput = "/compact"
	st.needsCompactRedeliver = true
	delete(d.ctxRelayTier, key) // 压缩后按压后新样本重新评估提醒档位
	d.mu.Unlock()

	if emitPre {
		d.enqueueManagedEvent(protocol.Event{
			ID:        eventID(),
			Time:      time.Now().UTC(),
			Tool:      protocol.ToolAgy,
			Name:      "PreCompact",
			SessionID: convID,
			Cwd:       cwd,
			PermMode:  mode,
			Source:    protocol.CompactSourceAgent,
			Reason:    rec.RequestID,
		})
	}

	now := time.Now().UTC()
	rec.Status = protocol.CompactConfirmed
	rec.ConfirmedCheckpointStep = cpStep
	rec.ConfirmedAt = now
	rec.UpdatedAt = now
	rec.Reason = ""
	rec.AckedStatus = ""
	_ = d.q.compactUpsert(rec)
	d.sendCompactResult(rec)

	// 5. 阶段二恢复（confirmed → recovered）：独立确认，失败时只重试恢复，绝不重发 /compact。
	d.runCompactRecovery(mp, rec)
}

func (d *Daemon) pollConfirmedCheckpoint(tp string, baseCP, baseMax int, attemptStart time.Time, grace time.Duration) (int, time.Time, bool) {
	deadline := time.Now().Add(grace)
	for {
		if step, at, ok := findConfirmedAgyCheckpoint(tp, baseCP, baseMax, attemptStart); ok {
			return step, at, true
		}
		if !time.Now().Before(deadline) {
			return -1, time.Time{}, false
		}
		time.Sleep(compactPollInterval)
	}
}

// runCompactRecovery 执行阶段二恢复（仅针对已 confirmed 的请求，绝不重发 /compact）：
// 1. 核对原 ACP 通道仍可达；
// 2. 重读最新实时 stateNote（含身份、关联需求、待答决策、在跑子任务与当前安排）；
// 3. 准备结构化焦点恢复备注（若用户已要求停下或有新消息，新要求优先于旧 next_step）；
// 4. 确认恢复（recovered），解除消息暂停，按序释放暂缓消息或唤醒空闲 ACP 接收待送达消息；无事则保持空闲，不额外唤起模型，不强制重挂 ks wait。
func (d *Daemon) runCompactRecovery(mp *managedProc, rec compactReqRec) {
	key := rec.SessionKey
	_, _, recoverDur, _ := d.compactDurations()
	recoverDeadline := rec.ConfirmedAt.Add(recoverDur)
	if rec.ConfirmedAt.IsZero() {
		recoverDeadline = time.Now().UTC().Add(recoverDur)
	}

	if mp == nil {
		d.mu.Lock()
		mp = d.managed[key]
		d.mu.Unlock()
	}
	if mp == nil {
		d.releaseCompactPause(nil, key)
		d.finishCompactTerminal(rec, protocol.CompactFailed, rec.Source, "压缩已确认，但托管 agy ACP 会话已不可达，无法恢复收信")
		return
	}
	mp.mu.Lock()
	acp := mp.acp
	alive := acp != nil && acp.Alive()
	mp.mu.Unlock()
	if !alive {
		d.releaseCompactPause(mp, key)
		d.finishCompactTerminal(rec, protocol.CompactFailed, rec.Source, "压缩已确认，但托管 agy ACP 进程已退出，无法恢复收信")
		return
	}

	// 核对 Hub 实时 stateNote 可获取（短暂网络抖动在恢复期限内仅重试恢复，不重发 /compact）。
	for {
		if d.isShuttingDown() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		_, err := d.fetchCompactStateNote(ctx, key, "compact")
		cancel()
		if err == nil {
			break
		}
		if !time.Now().UTC().Before(recoverDeadline) {
			d.releaseCompactPause(mp, key)
			d.finishCompactTerminal(rec, protocol.CompactFailed, rec.Source, "压缩已确认，但恢复阶段拉取实时状态超时："+err.Error())
			d.drainCompactPausedPrompts(key, false)
			return
		}
		time.Sleep(min(compactRecoveryRetryInterval, time.Until(recoverDeadline)))
		mp.mu.Lock()
		alive = mp.acp != nil && mp.acp.Alive()
		mp.mu.Unlock()
		if !alive {
			d.releaseCompactPause(mp, key)
			d.finishCompactTerminal(rec, protocol.CompactFailed, rec.Source, "压缩已确认，但恢复期间会话进程退出，无法恢复收信")
			return
		}
	}

	d.mu.Lock()
	stopping := d.hasStopNoticeLocked(key)
	note := formatCompactRecoveryNote(rec, stopping)
	if note != "" {
		if d.compactRecoveryNote == nil {
			d.compactRecoveryNote = map[string]string{}
		}
		d.compactRecoveryNote[key] = note
	}
	d.mu.Unlock()

	now := time.Now().UTC()
	rec.Status = protocol.CompactRecovered
	rec.Reason = ""
	rec.UpdatedAt = now
	rec.AckedStatus = ""
	_ = d.q.compactUpsert(rec)
	d.releaseCompactPause(mp, key)
	d.sendCompactResult(rec)
	d.reportCompactCaps()

	// 按序释放暂停期间的普通消息；无暂停消息时仅在存在待行动纸鸢消息时唤醒，无事保持空闲，不强制重挂 ks wait。
	if !d.drainCompactPausedPrompts(key, false) {
		d.maybeWakeManagedAgyForDecisions(key)
	}
}

func (d *Daemon) fetchCompactStateNote(ctx context.Context, key, source string) (string, error) {
	d.mu.Lock()
	fn := d.compactStateNoteFn
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, key, source)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.currentHubURL()+"/api/agent/sessions/"+url.PathEscape(key)+"/state-note?source="+url.QueryEscape(source), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return "", err
	}
	return out.Message, nil
}

func formatCompactRecoveryNote(rec compactReqRec, stopping bool) string {
	var parts []string
	if f := strings.TrimSpace(rec.Focus); f != "" {
		parts = append(parts, "- 阶段焦点："+f)
	}
	if len(rec.KeepFiles) > 0 {
		parts = append(parts, "- 关键文件（工作区相对路径，请按需重读最新内容）："+strings.Join(rec.KeepFiles, "、"))
	}
	if ns := strings.TrimSpace(rec.NextStep); ns != "" && !stopping {
		parts = append(parts, "- 压前计划下一步（仅作参考，不授予新权限；如与最新用户消息或实时状态冲突，以最新要求为准）："+ns)
	}
	if len(parts) == 0 {
		return ""
	}
	return "[Kitestring] 上下文压缩前登记的结构化焦点（以下仅作参考，以实时状态与最新用户指令为准）：\n" + strings.Join(parts, "\n") + "\n"
}

// takeCompactRecoveryNote 取出并消费该会话在压后首个新轮次附带的结构化焦点备注（只注入一次）。
func (d *Daemon) takeCompactRecoveryNote(key string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.compactRecoveryNote == nil {
		return ""
	}
	note := d.compactRecoveryNote[key]
	delete(d.compactRecoveryNote, key)
	return note
}

func (d *Daemon) finishCompactTerminal(rec compactReqRec, status, source, reason string) {
	now := time.Now().UTC()
	rec.Status = status
	if source != "" {
		rec.Source = source
	}
	rec.ExemptionArmed = false
	rec.Reason = reason
	rec.UpdatedAt = now
	rec.AckedStatus = ""
	_ = d.q.compactUpsert(rec)
	d.sendCompactResult(rec)
}

func (d *Daemon) sendCompactResult(rec compactReqRec) {
	res := protocol.CompactResult{
		RequestID:               rec.RequestID,
		SessionKey:              rec.SessionKey,
		Instance:                rec.Instance,
		Status:                  rec.Status,
		Source:                  rec.Source,
		BaseCheckpointStep:      rec.BaseCheckpointStep,
		BaseMaxStep:             rec.BaseMaxStep,
		ConfirmedCheckpointStep: rec.ConfirmedCheckpointStep,
		Reason:                  rec.Reason,
		At:                      rec.UpdatedAt,
	}
	d.sendDirect(protocol.Envelope{
		Type:          protocol.MsgCompactResult,
		CompactResult: &res,
	})
}

// resendCompactResults 在 WS 重连或定时刷盘时补传尚未收到 Hub 确认的压缩结果。
func (d *Daemon) resendCompactResults() {
	if d.q == nil {
		return
	}
	for _, rec := range d.q.compactUnacked() {
		d.sendCompactResult(rec)
	}
}

func (d *Daemon) ackCompactResults(keys []string) {
	if d.q == nil || len(keys) == 0 {
		return
	}
	d.q.compactMarkAcked(keys)
}

// handleCompactCancel 处理取消压缩（用户取消、停止本轮、停下会话、撤销授权）。
func (d *Daemon) handleCompactCancel(req protocol.CompactCancelReq) {
	if d.q == nil || strings.TrimSpace(req.SessionKey) == "" {
		return
	}
	rec, ok := d.q.compactActiveForSession(req.SessionKey)
	if !ok {
		return
	}
	if req.RequestID != "" && rec.RequestID != req.RequestID {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "压缩申请已取消"
	}
	switch rec.Status {
	case protocol.CompactWaitingIdle:
		d.finishCompactTerminal(rec, protocol.CompactCancelled, rec.Source, reason)
		d.drainCompactPausedPrompts(req.SessionKey, false)
	case protocol.CompactRunning:
		d.markCompactCancelRequested(rec.RequestID)
		d.mu.Lock()
		mp := d.managed[req.SessionKey]
		d.mu.Unlock()
		if mp != nil {
			mp.mu.Lock()
			cancelFn := mp.compactCancel
			acp := mp.acp
			mp.mu.Unlock()
			if acp != nil && acp.Alive() {
				_ = acp.Cancel()
			}
			if cancelFn != nil {
				cancelFn()
			}
		}
	case protocol.CompactConfirmed:
		// 已确认压缩后不再回退为取消；若用户要求停下，清除压前 next_step 避免自动续做。
		d.mu.Lock()
		delete(d.compactRecoveryNote, req.SessionKey)
		d.mu.Unlock()
	}
}

// pausePromptIfCompacting 在压缩执行与恢复期间将普通网页消息持久化入队，返回 true 表示已暂缓。
func (d *Daemon) pausePromptIfCompacting(req protocol.PromptSessionReq) bool {
	if d.q == nil || req.SessionKey == "" {
		return false
	}
	if !d.isCompactRunning(req.SessionKey) {
		return false
	}
	if err := d.q.compactPausedPush(req); err != nil {
		d.log.Warn("压缩期间暂缓网页消息落盘失败", "session", req.SessionKey, "err", err)
	}
	return true
}

// noteRecentPromptDecID 记录刚刚经 MsgPromptSession 直接下发给 ACP 的决策 ID，
// 避免紧接着的 PreInvocation(source="compact") 把刚发出的本条消息当成历史答复重复重投。
func (d *Daemon) noteRecentPromptDecID(key, decID string) {
	if key == "" || decID == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.compactRecentPromptDec == nil {
		d.compactRecentPromptDec = map[string]map[string]time.Time{}
	}
	if d.compactRecentPromptDec[key] == nil {
		d.compactRecentPromptDec[key] = map[string]time.Time{}
	}
	now := time.Now()
	for id, at := range d.compactRecentPromptDec[key] {
		if now.Sub(at) > 2*time.Minute {
			delete(d.compactRecentPromptDec[key], id)
		}
	}
	d.compactRecentPromptDec[key][decID] = now
}

func (d *Daemon) clearRecentPromptDecID(key, decID string) {
	if key == "" || decID == "" {
		return
	}
	d.mu.Lock()
	if m := d.compactRecentPromptDec[key]; m != nil {
		delete(m, decID)
	}
	d.mu.Unlock()
}

func (d *Daemon) isRecentPromptDecID(key, decID string) bool {
	if key == "" || decID == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	m := d.compactRecentPromptDec[key]
	if m == nil {
		return false
	}
	at, ok := m[decID]
	if !ok {
		return false
	}
	if time.Since(at) > 2*time.Minute {
		delete(m, decID)
		return false
	}
	return true
}

// drainCompactPausedPrompts 按持久化 FIFO 顺序释放暂停期间积压的普通网页消息，并按 decision_id 去重。
// requireIdle=true 时（例如压缩超时进入 unknown）只有在确认宿主非忙碌时才放行，绝不强行并入未知轮次。
// 严格串行：通过 mp.drainingPausedSeq 锁定队头，仅在 ACP/hook 实际接受后再删队头并记送达（失败时队头保留可重试，S6）。
// 返回是否已派发或正在派发队头消息。
func (d *Daemon) drainCompactPausedPrompts(key string, requireIdle bool) bool {
	if d.q == nil || d.isShuttingDown() {
		return false
	}
	rows := d.q.compactPausedList(key)
	if len(rows) == 0 {
		return false
	}
	d.mu.Lock()
	mp := d.managed[key]
	parked := d.waiting[key] > 0 || d.parkedWait[key] > 0
	d.mu.Unlock()
	if mp == nil || parked {
		return false
	}

	// 先过滤掉明确已送达的冗余项，定位真正的队头
	var head *compactPausedPromptRow
	for i := range rows {
		row := rows[i]
		if row.Req.DecisionID != "" && d.q.wasDelivered(row.Req.DecisionID, key) {
			d.q.compactPausedDelete(row.Seq)
			continue
		}
		head = &row
		break
	}
	if head == nil {
		return false
	}

	mp.mu.Lock()
	acp := mp.acp
	compacting := mp.compacting
	busy := mp.inTurn || mp.prompts > 0
	alreadyDraining := mp.drainingPausedSeq != 0
	if compacting || alreadyDraining || acp == nil || !acp.Alive() || (requireIdle && busy) {
		mp.mu.Unlock()
		return alreadyDraining
	}
	mp.drainingPausedSeq = head.Seq
	mp.mu.Unlock()

	d.dispatchManagedPrompt(mp, head.Req, head.Seq)
	return true
}

// maybeWakeManagedAgyForDecisions 当托管 agy ACP 会话空闲、未挂 ks wait、未压缩且有未送达的非静默非网页消息时，
// 通过原 ACP 进程直接唤醒一轮收信（复用现有 injectionFor / stateNote 与投递去重，不强制重挂 ks wait）。
func (d *Daemon) maybeWakeManagedAgyForDecisions(key string) {
	if d.isShuttingDown() || key == "" || !strings.HasPrefix(key, protocol.ToolAgy+":") {
		return
	}
	if d.q != nil && d.q.compactPausedCount(key) > 0 {
		if d.drainCompactPausedPrompts(key, true) {
			return
		}
	}
	d.mu.Lock()
	mp := d.managed[key]
	parked := d.hasActiveWaitLocked(key) || d.parkedWait[key] > 0 || d.waitDelivering[key] > 0
	if mp == nil || parked || d.isCompactRunningLocked(key) {
		d.mu.Unlock()
		return
	}
	// 仅针对未送达、非只告知、且非普通网页直发（网页回复走 MsgPromptSession）的消息触发 ACP 唤醒。
	var pendingIDs []string
	now := time.Now()
	for _, dec := range d.decisions {
		if dec.SessionKey != key || dec.Delivered || dec.Quiet || d.q.wasDelivered(dec.ID, key) {
			continue
		}
		if dec.Kind == "note" && dec.ReqCode == "" {
			continue // 网页直接回复由 MsgPromptSession 原文投递，不重复唤醒
		}
		if d.compactWakeSent != nil {
			if at, ok := d.compactWakeSent[dec.ID]; ok && now.Sub(at) < 30*time.Second {
				continue
			}
		}
		pendingIDs = append(pendingIDs, dec.ID)
	}
	if len(pendingIDs) == 0 {
		d.mu.Unlock()
		return
	}
	mp.mu.Lock()
	acp := mp.acp
	canWake := mp.tool == protocol.ToolAgy && acp != nil && acp.Alive() && !mp.inTurn && mp.prompts == 0 && !mp.compacting
	mp.mu.Unlock()
	if !canWake {
		d.mu.Unlock()
		return
	}
	if d.compactWakeSent == nil {
		d.compactWakeSent = map[string]time.Time{}
	}
	for _, id := range pendingIDs {
		d.compactWakeSent[id] = now
	}
	d.mu.Unlock()

	go d.runManagedAgyTurn(mp, "[Kitestring] 纸鸢送达新消息，请按附带的系统上下文处理。", nil, false)
}

// reconcileCompactOnStartup 在 daemon 重启并完成 recoverManagedSessions 后，对未终结的压缩申请做确定性对账（R-904）：
// - waiting_idle（旧实例）：取消，避免错接新实例；
// - running（旧实例）：核对 transcript 是否已有可归属的新 SYSTEM/CHECKPOINT/DONE；无则记为 unknown（绝不重发 /compact）；
// - confirmed（压后恢复中断）：仅重试阶段二恢复与释放暂停消息，绝不重发 /compact。
func (d *Daemon) reconcileCompactOnStartup() {
	if d.q == nil {
		return
	}
	list := d.q.compactListActive()
	for _, rec := range list {
		switch rec.Status {
		case protocol.CompactWaitingIdle:
			d.finishCompactTerminal(rec, protocol.CompactCancelled, rec.Source, "后台服务重启，会话实例已更换，待执行的压缩申请已取消")
			d.drainCompactPausedPrompts(rec.SessionKey, true)
		case protocol.CompactRunning:
			tp := d.resolveManagedAgyTranscript(rec.SessionKey, "")
			cpStep, _, ok := findConfirmedAgyCheckpoint(tp, rec.BaseCheckpointStep, rec.BaseMaxStep, rec.StartedAt)
			if !ok {
				d.finishCompactTerminal(rec, protocol.CompactUnknown, rec.Source, "后台服务在压缩执行期间重启，未核验到新检查点，结果未知，未计入压缩成功且未自动重发")
				d.drainCompactPausedPrompts(rec.SessionKey, true)
				continue
			}
			// 检查点已可靠落盘：确认压缩一次并转入阶段二恢复，绝不重发 /compact。
			_, convID, _ := strings.Cut(rec.SessionKey, ":")
			d.mu.Lock()
			d.ensureAgyMapsLocked()
			st := d.agyTurns[rec.SessionKey]
			if st == nil {
				st = &agyTurnState{lastUserStep: -1, lastCheckpointStep: -1, lastWakeStep: -1}
				d.agyTurns[rec.SessionKey] = st
			}
			emitPre := cpStep > st.lastCheckpointStep
			if cpStep > st.lastCheckpointStep {
				st.lastCheckpointStep = cpStep
			}
			st.needsCompactRedeliver = true
			d.mu.Unlock()
			if emitPre && convID != "" {
				d.enqueueManagedEvent(protocol.Event{
					ID:        eventID(),
					Time:      time.Now().UTC(),
					Tool:      protocol.ToolAgy,
					Name:      "PreCompact",
					SessionID: convID,
					Source:    rec.Source,
					Reason:    rec.RequestID,
				})
			}
			now := time.Now().UTC()
			rec.Status = protocol.CompactConfirmed
			rec.ConfirmedCheckpointStep = cpStep
			rec.ConfirmedAt = now
			rec.UpdatedAt = now
			rec.AckedStatus = ""
			_ = d.q.compactUpsert(rec)
			d.sendCompactResult(rec)
			d.goWatch(func() { d.runCompactRecovery(nil, rec) })
		case protocol.CompactConfirmed:
			d.goWatch(func() { d.runCompactRecovery(nil, rec) })
		}
	}
	// 重启前压缩已恢复完毕但暂缓队列中仍有未释放消息的托管会话，启动后立即按 FIFO 续排。
	d.mu.Lock()
	managedKeys := make([]string, 0, len(d.managed))
	for k, mp := range d.managed {
		if mp != nil && mp.tool == protocol.ToolAgy {
			managedKeys = append(managedKeys, k)
		}
	}
	d.mu.Unlock()
	for _, k := range managedKeys {
		if !d.isCompactRunning(k) && d.q.compactPausedCount(k) > 0 {
			d.drainCompactPausedPrompts(k, true)
		}
	}
}

// watchCompactRequests 后台巡查压缩申请的等待超时、推迟重试、暂停队列释放与恢复收口。
func (d *Daemon) watchCompactRequests(ctx context.Context) {
	t := time.NewTicker(compactWatchTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if d.q == nil || d.isShuttingDown() {
				continue
			}
			for _, rec := range d.q.compactListActive() {
				switch rec.Status {
				case protocol.CompactWaitingIdle:
					d.maybeScheduleCompact(rec.SessionKey)
				case protocol.CompactConfirmed:
					if !d.isCompactRunning(rec.SessionKey) {
						d.goWatch(func() { d.runCompactRecovery(nil, rec) })
					}
				}
			}
			// 检查非压缩中的托管会话是否有待释放的暂停网页消息（如 unknown 超时后等待原轮彻底结束再放行）。
			d.mu.Lock()
			keys := make([]string, 0, len(d.managed))
			for k, mp := range d.managed {
				if mp != nil && mp.tool == protocol.ToolAgy {
					keys = append(keys, k)
				}
			}
			d.mu.Unlock()
			for _, k := range keys {
				if !d.isCompactRunning(k) && d.q.compactPausedCount(k) > 0 {
					d.drainCompactPausedPrompts(k, true)
				}
			}
		}
	}
}
