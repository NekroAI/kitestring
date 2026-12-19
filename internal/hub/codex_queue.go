package hub

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// Codex 原生队列唤醒协调（R-902）：
// 仅面向已授权设备上由纸鸢通过 Rex 启动、仍存活且准确绑定（严格 UUID）的交互式 Codex 会话。
// Hub 侧负责权限与能力把关、并发去重、持久化状态与展示；设备侧负责执行 `codex queue` 并在匹配的 UserPromptSubmit 确认注入一次。

const (
	codexWakesKey        = "codex_queue_wakes_v1"
	codexWakeHubTTL      = 90 * time.Second // Hub 侧兜底超时（略长于 daemon 默认 60s，断线重连后由 daemon 回报精确收口）
	codexWakeRetain      = 24 * time.Hour
	codexQueueRolePrompt = "\n[Kitestring] 当前为纸鸢在 Rex 终端开启且已启用原生队列唤醒的 Codex 会话：本轮完成后可直接正常结束进入空闲，无需为了常驻而在前台反复运行 ks wait；纸鸢有网页消息、决策答复或需要行动的团队消息时，会通过 Codex 原生队列在当前会话触发下一轮。上面关于常驻必须挂 ks wait 的说明按本条执行；如需在本轮运行中临时前台等待仍可运行 ks wait。\n"
)

type codexWakeRec struct {
	WakeID      string    `json:"wake_id"`
	SessionKey  string    `json:"session_key"`
	DeviceID    string    `json:"device_id"`
	DecisionIDs []string  `json:"decision_ids,omitempty"`
	Status      string    `json:"status"` // dispatching | queued | confirmed | failed | busy | skipped | expired
	QueueID     string    `json:"queue_id,omitempty"`
	TurnID      string    `json:"turn_id,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func (c *deviceConn) supportsCodexQueue() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapCodexQueue]
}

func (c *deviceConn) supportsMessageClaim() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapMessageClaim]
}

func (c *deviceConn) supportsCodexQueueStatusAck() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapCodexQueueStatusAck]
}

func (h *Hub) restoreCodexWakes() {
	raw, err := h.store.GetSetting(context.Background(), codexWakesKey)
	if err != nil || raw == "" {
		return
	}
	var items map[string]*codexWakeRec
	if json.Unmarshal([]byte(raw), &items) != nil {
		return
	}
	h.codexWakeMu.Lock()
	defer h.codexWakeMu.Unlock()
	now := time.Now()
	for k, w := range items {
		if w == nil || now.Sub(w.UpdatedAt) > codexWakeRetain {
			continue
		}
		h.codexWakes[k] = w
		if w.WakeID != "" {
			h.codexWakesByID[w.WakeID] = w
		}
	}
}

// saveCodexWakesLocked 将当前 Codex 队列唤醒记录写入 settings；调用方须持有 h.codexWakeMu。
func (h *Hub) saveCodexWakesLocked(ctx context.Context) {
	if h.store == nil {
		return
	}
	now := time.Now()
	for k, w := range h.codexWakes {
		if w == nil || now.Sub(w.UpdatedAt) > codexWakeRetain {
			if w != nil {
				delete(h.codexWakesByID, w.WakeID)
			}
			delete(h.codexWakes, k)
		}
	}
	b, err := json.Marshal(h.codexWakes)
	if err != nil {
		return
	}
	if err := h.store.SetSetting(ctx, codexWakesKey, string(b)); err != nil {
		h.log.Warn("保存 Codex 队列唤醒记录失败", "err", err)
	}
}

// isRexCodexSession 判断是否为纸鸢通过 Rex 启动的交互式 Codex 会话。
func isRexCodexSession(x store.Session) bool {
	return x.Tool == protocol.ToolCodex && x.AutoStarted && x.LaunchMode == protocol.LaunchRex
}

// codexQueueStaticCheck 检查会话在配置、能力与生命周期层面是否合格走原生队列唤醒（不看本轮是否忙碌）。
// 返回 ok、原因代码与给界面看的中文说明。
func (h *Hub) codexQueueStaticCheck(ctx context.Context, x store.Session) (ok bool, code, reason string) {
	return h.codexQueueStaticCheckWithBatch(ctx, x, nil)
}

func (h *Hub) codexQueueStaticCheckWithBatch(ctx context.Context, x store.Session, batch *deliveryCapBatch) (ok bool, code, reason string) {
	if !isRexCodexSession(x) {
		return false, "not_rex", ""
	}
	if !relay.IsStrictUUID(x.SessionID) {
		return false, "bad_uuid", codexWakeBadUUIDReason
	}
	switch {
	case x.State == store.StateEnded:
		return false, "exited", "会话已结束"
	case x.State == store.StateLost:
		return false, "lost", "会话失联（设备断开）"
	case x.DoneAt != nil:
		return false, "done", "会话已归档"
	case x.RetiredAt != nil:
		return false, "retired", "身份已由新会话接任，不再接收消息"
	case x.OfflineAt != nil:
		return false, "offline", "会话已下线"
	}
	if h == nil || h.store == nil || x.DeviceID == "" {
		return false, "offline", codexWakeOfflineDeviceReason
	}
	var dev store.Device
	var err error
	if batch != nil && batch.devicesLoaded {
		var okDev bool
		dev, okDev = batch.devices[x.DeviceID]
		if !okDev {
			err = store.ErrNotFound
		}
	} else {
		dev, err = h.store.GetDevice(ctx, x.DeviceID)
	}
	if err != nil || dev.Revoked {
		return false, "revoked", codexWakeUnauthorizedReason
	}
	h.mu.Lock()
	c := h.conns[dev.ID]
	h.mu.Unlock()
	if !dev.Online || c == nil {
		return false, "offline", codexWakeOfflineDeviceReason
	}
	if !c.supportsCodexQueue() {
		return false, "old_daemon", codexWakeOldDaemonReason
	}
	info := findToolInfo(dev, protocol.ToolCodex)
	if info == nil || !info.Installed || !info.CodexQueue {
		return false, "no_capability", codexWakeNoCapReason
	}
	if !protocol.EffectiveToolAutoEnabled(protocol.ToolCodex, dev.ToolConfig) {
		return false, "unauthorized", codexWakeUnauthorizedReason
	}
	if x.ProjectID != "" {
		if batch != nil && batch.projectsLoaded {
			if proj, okProj := batch.projects[x.ProjectID]; okProj && proj.DisableAutoStart {
				return false, "project_disabled", codexWakeProjectBlockedReason
			}
		} else if proj, err := h.store.GetProject(ctx, x.ProjectID); err == nil && proj.DisableAutoStart {
			return false, "project_disabled", codexWakeProjectBlockedReason
		}
	}
	return true, "", ""
}

// codexQueueSessionEligible 判断会话当前是否属于合格的 Rex Codex（用于 Stop 放行空闲、角色提示、可达性判断）。
func (h *Hub) codexQueueSessionEligible(ctx context.Context, x store.Session) bool {
	ok, _, _ := h.codexQueueStaticCheck(ctx, x)
	return ok
}

// codexQueueCanWakeNow 在静态资格基础上检查会话此刻是否处于可入队唤醒的状态（空闲、非等待权限、非前台待命）。
func (h *Hub) codexQueueCanWakeNow(ctx context.Context, x store.Session, now time.Time) (ok bool, code, reason string) {
	if ok, code, reason = h.codexQueueStaticCheck(ctx, x); !ok {
		return false, code, reason
	}
	if x.Parked && !x.CodexWaitExpired(now) {
		return false, "parked", ""
	}
	switch {
	case x.State == store.StateWaitApproval:
		return false, "waiting_approval", codexWakeApprovalReason
	case x.State == store.StateWaitReply && x.WaitKind == store.WaitQuestion:
		return false, "waiting_answer", "等待回答，本轮结束后送达"
	case x.State == store.StateRunning || x.State == store.StateBackground:
		return false, "busy", "运行中，本轮结束后送达"
	}
	return true, "", ""
}

// pushCodexQueueEligible 把设备上所有获授权走原生队列唤醒的 Rex Codex 会话键下发给 daemon（覆盖式）。
func (h *Hub) pushCodexQueueEligible(ctx context.Context, deviceID string) {
	if h == nil || h.store == nil || deviceID == "" {
		return
	}
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil || !c.supportsCodexQueue() {
		return
	}
	list, err := h.store.AllLiveSessions(ctx)
	if err != nil {
		return
	}
	eligible := map[string]bool{}
	for _, x := range list {
		if x.DeviceID != deviceID || !isRexCodexSession(x) {
			continue
		}
		if h.codexQueueSessionEligible(ctx, x) {
			eligible[x.Key] = true
		}
	}
	c.send(protocol.Envelope{Type: protocol.MsgCodexQueueEligible, CodexQueueEligible: eligible})
}

func (h *Hub) pushAllCodexQueueEligible(ctx context.Context) {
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
		h.pushCodexQueueEligible(ctx, id)
	}
}

func (w *codexWakeRec) activeAt(now time.Time) bool {
	if w == nil {
		return false
	}
	if w.Status != protocol.CodexWakeDispatching && w.Status != protocol.CodexWakeQueued {
		return false
	}
	return w.ExpiresAt.IsZero() || now.Before(w.ExpiresAt)
}

func (w *codexWakeRec) hasDecision(id string) bool {
	if w == nil || id == "" {
		return false
	}
	for _, x := range w.DecisionIDs {
		if x == id {
			return true
		}
	}
	return false
}

func (w *codexWakeRec) addDecisionIDs(ids []string) bool {
	changed := false
	seen := map[string]bool{}
	for _, x := range w.DecisionIDs {
		seen[x] = true
	}
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			w.DecisionIDs = append(w.DecisionIDs, id)
			changed = true
		}
	}
	return changed
}

// maybeWakeCodexQueue 为合格且空闲的 Rex Codex 会话按需触发一次原生队列唤醒（R-902）。
// 仅在存在未送达且非只告知（Quiet=false）的消息时触发；同一会话已有进行中唤醒时合并，绝不重发第二条。
func (h *Hub) maybeWakeCodexQueue(ctx context.Context, sessionKey string) {
	if h == nil || h.store == nil || !strings.HasPrefix(sessionKey, protocol.ToolCodex+":") {
		return
	}
	x, err := h.store.GetSession(ctx, sessionKey)
	if err != nil || !isRexCodexSession(x) {
		return
	}
	now := time.Now().UTC()
	if ok, _, _ := h.codexQueueCanWakeNow(ctx, x, now); !ok {
		return
	}

	// 查询该会话当前确实需要唤醒的待送达记录（与 pushDecisions 口径完全一致：跳过已送达、只告知、停下过滤项与攒批中团队消息）
	list, err := h.store.DecisionsForDevice(ctx, x.DeviceID, now.Add(-redeliverWindow))
	if err != nil {
		return
	}
	heldTell := h.snapshotTellHold()
	var wakeIDs []string
	for _, d := range list {
		if d.SessionKey != x.Key || d.Status != store.DecAnswered {
			continue
		}
		if store.QuietKind(d.Kind) && d.FYI {
			continue // 只告知不唤醒（R-902 验收标准 1）
		}
		if x.StoppedAt != nil && !stoppedPasses(x, d) {
			continue
		}
		if isCoalescableTell(d) && heldTell[x.Key] {
			continue
		}
		wakeIDs = append(wakeIDs, d.ID)
	}
	if len(wakeIDs) == 0 {
		return
	}
	sort.Strings(wakeIDs)

	h.mu.Lock()
	c := h.conns[x.DeviceID]
	h.mu.Unlock()
	if c == nil || !c.supportsCodexQueue() {
		return
	}

	h.codexWakeMu.Lock()
	if cur := h.codexWakes[x.Key]; cur != nil {
		if cur.activeAt(now) {
			// 并发多条消息到达时并入当前进行中的唤醒，不重复执行 codex queue
			if cur.addDecisionIDs(wakeIDs) {
				cur.UpdatedAt = now
				h.saveCodexWakesLocked(ctx)
			}
			h.codexWakeMu.Unlock()
			return
		}
		if cur.Status == protocol.CodexWakeFailed || cur.Status == protocol.CodexWakeExpired {
			// 命令失败或超时后绝不对同一批消息自动重发（R-902 验收标准 2）；仅在有新到达消息时重新尝试。
			hasNew := false
			for _, id := range wakeIDs {
				if !cur.hasDecision(id) {
					hasNew = true
					break
				}
			}
			if !hasNew {
				h.codexWakeMu.Unlock()
				return
			}
		}
	}
	wakeID := protocol.NewID()
	rec := &codexWakeRec{
		WakeID:      wakeID,
		SessionKey:  x.Key,
		DeviceID:    x.DeviceID,
		DecisionIDs: wakeIDs,
		Status:      protocol.CodexWakeDispatching,
		CreatedAt:   now,
		UpdatedAt:   now,
		ExpiresAt:   now.Add(codexWakeHubTTL),
	}
	h.codexWakes[x.Key] = rec
	h.codexWakesByID[wakeID] = rec
	h.saveCodexWakesLocked(ctx)
	h.codexWakeMu.Unlock()

	c.send(protocol.Envelope{
		Type: protocol.MsgCodexQueueWake,
		CodexQueueWake: &protocol.CodexQueueWakeReq{
			WakeID:      wakeID,
			SessionKey:  x.Key,
			SessionID:   x.SessionID,
			DecisionIDs: wakeIDs,
		},
	})
	h.broker.publish("sessions", "decisions")
}

// handleCodexQueueResult 处理设备回传的 Codex 队列唤醒状态（R-902）。
// 强制单调状态迁移：已确认（confirmed）绝不被迟到的 queued / failed / expired 覆盖。
func (h *Hub) handleCodexQueueResult(ctx context.Context, dev store.Device, res protocol.CodexQueueWakeResult) bool {
	if res.WakeID == "" || res.SessionKey == "" {
		return false
	}
	x, err := h.store.GetSession(ctx, res.SessionKey)
	if err != nil || x.DeviceID != dev.ID {
		return false
	}
	now := res.At
	if now.IsZero() {
		now = time.Now().UTC()
	}

	h.codexWakeMu.Lock()
	rec := h.codexWakesByID[res.WakeID]
	if rec != nil && rec.SessionKey != res.SessionKey {
		h.codexWakeMu.Unlock()
		return false
	}
	if rec == nil {
		// Hub 重启后收到 daemon 补传的状态：按设备归属重建记录
		rec = &codexWakeRec{
			WakeID:     res.WakeID,
			SessionKey: res.SessionKey,
			DeviceID:   dev.ID,
			Status:     res.Status,
			QueueID:    res.QueueID,
			TurnID:     res.TurnID,
			Reason:     res.Reason,
			CreatedAt:  now,
			UpdatedAt:  now,
			ExpiresAt:  now.Add(codexWakeHubTTL),
		}
		h.codexWakesByID[res.WakeID] = rec
		if cur := h.codexWakes[res.SessionKey]; cur == nil || !cur.UpdatedAt.After(now) {
			h.codexWakes[res.SessionKey] = rec
		}
		h.saveCodexWakesLocked(ctx)
		h.codexWakeMu.Unlock()
		h.broker.publish("sessions", "decisions")
		return true
	}

	// 单调迁移保护：confirmed 为终态，任何乱序旧回报都不允许回退
	if rec.Status == protocol.CodexWakeConfirmed {
		h.codexWakeMu.Unlock()
		return true
	}
	switch res.Status {
	case protocol.CodexWakeQueued:
		if rec.Status == protocol.CodexWakeDispatching || rec.Status == protocol.CodexWakeQueued {
			rec.Status = protocol.CodexWakeQueued
			if res.QueueID != "" {
				rec.QueueID = res.QueueID
			}
			rec.Reason = res.Reason
			rec.UpdatedAt = now
			rec.ExpiresAt = now.Add(codexWakeHubTTL)
		}
	case protocol.CodexWakeConfirmed:
		rec.Status = protocol.CodexWakeConfirmed
		if res.QueueID != "" {
			rec.QueueID = res.QueueID
		}
		rec.TurnID = res.TurnID
		rec.Reason = ""
		rec.UpdatedAt = now
	case protocol.CodexWakeFailed, protocol.CodexWakeExpired:
		rec.Status = res.Status
		rec.Reason = res.Reason
		rec.UpdatedAt = now
	case protocol.CodexWakeBusy, protocol.CodexWakeSkipped:
		rec.Status = res.Status
		rec.Reason = res.Reason
		rec.UpdatedAt = now
		// 若这是当前会话的活动槽位，释放它，避免挡住本轮结束后的下一次唤醒
		if h.codexWakes[res.SessionKey] == rec {
			delete(h.codexWakes, res.SessionKey)
		}
	default:
		h.codexWakeMu.Unlock()
		return false
	}
	h.saveCodexWakesLocked(ctx)
	h.codexWakeMu.Unlock()
	h.broker.publish("sessions", "decisions")
	return true
}

func (h *Hub) latestCodexWake(sessionKey, decisionID string) *codexWakeRec {
	if h == nil || !strings.HasPrefix(sessionKey, protocol.ToolCodex+":") {
		return nil
	}
	h.codexWakeMu.Lock()
	defer h.codexWakeMu.Unlock()
	cur := h.codexWakes[sessionKey]
	if cur != nil && (decisionID == "" || cur.hasDecision(decisionID) || cur.activeAt(time.Now().UTC())) {
		cp := *cur
		return &cp
	}
	if decisionID != "" {
		var best *codexWakeRec
		for _, w := range h.codexWakesByID {
			if w.SessionKey == sessionKey && w.hasDecision(decisionID) {
				if best == nil || w.UpdatedAt.After(best.UpdatedAt) {
					best = w
				}
			}
		}
		if best != nil {
			cp := *best
			return &cp
		}
	}
	return nil
}

// wakeAbilityFor 在纯记录判断 wakeAbilityAt 基础上补齐合格 Rex Codex 的原生队列唤醒能力与明确退路说明（R-902）。
func (h *Hub) wakeAbilityFor(ctx context.Context, x store.Session, at time.Time) (now bool, why string) {
	return h.wakeAbilityForWithBatch(ctx, x, at, nil)
}

func (h *Hub) wakeAbilityForWithBatch(ctx context.Context, x store.Session, at time.Time, batch *deliveryCapBatch) (now bool, why string) {
	if h.isSessionCompactingWithBatch(ctx, x.Key, batch) {
		return false, compactPausedDeliveryReason
	}
	now, why = wakeAbilityAt(x, at)
	if !isRexCodexSession(x) {
		if !now && x.Tool == protocol.ToolAgy && x.StoppedAt == nil && x.OfflineAt == nil && x.RetiredAt == nil && !sessionOffline(x) && x.AvailabilityAt(at) == store.AvailOnline && h.managedAgyACPReachable(ctx, x) {
			return true, compactACPReachableReason
		}
		return now, why
	}
	// 已结束、失联、已下线、已停下、已交接、正在前台待命或等待授权/回答/运行中时，沿用原有精确原因；
	// 仅当会话空闲未挂 ks wait 时检查原生队列唤醒能力。
	if now || x.StoppedAt != nil || x.OfflineAt != nil || x.RetiredAt != nil || sessionOffline(x) {
		return now, why
	}
	switch x.AvailabilityAt(at) {
	case store.AvailBusy:
		if x.State == store.StateWaitApproval {
			return false, codexWakeApprovalReason
		}
		if x.State == store.StateWaitReply && x.WaitKind == store.WaitQuestion {
			return false, "等待回答，本轮结束后送达"
		}
		if ok, _, _ := h.codexQueueStaticCheckWithBatch(ctx, x, batch); ok {
			return false, "运行中，本轮结束后送达"
		}
		return false, why
	case store.AvailStandby:
		return now, why
	}
	ok, _, reason := h.codexQueueStaticCheckWithBatch(ctx, x, batch)
	if ok {
		return true, codexWakeReadyReason
	}
	if reason != "" {
		return false, reason
	}
	return false, why
}

// webDeliveryFor 计算网页消息的送达状态（R-902 / D-28368 / R-905）：
//   - 绝不凭「当前可唤醒」把未投递（DecAnswered）的消息推导成「已送达（woke）」。
//   - 合格 Rex Codex 入队（dispatching / queued）不算处理中，返回 status = queued；只有匹配新轮次并标记 delivered 后才算已送达/处理中。
//   - 未匹配到任何轮次的已送达历史记录（如旧版 Stop 后 ks wait 假唤醒）绝不标成处理中。
func (h *Hub) webDeliveryFor(ctx context.Context, a store.Act, x store.Session, turnOpen, standalone bool) *WebDelivery {
	now := time.Now().UTC()
	ver := a.Version
	if ver <= 0 {
		ver = 1
	}
	mk := func(status, stage, reason, cmd string) *WebDelivery {
		dl := &WebDelivery{
			Status:          status,
			Stage:           stage,
			Reason:          reason,
			Command:         cmd,
			Version:         ver,
			ClientRequestID: a.ClientReqID,
		}
		h.fillQueueMutability(ctx, dl, a, x)
		return dl
	}
	switch {
	case a.Status == store.DecClosed:
		if a.WithdrawnAt != nil || a.DeliveryStage == "cancelled" {
			return mk("closed", "cancelled", "已撤回，不再送达", "")
		}
		return mk("closed", "cancelled", "已关闭，不再送达", "")
	case a.Status == store.DecDelivered && turnOpen && !standalone:
		return mk("woke", "processing", "已送达，处理中", "")
	case a.Status == store.DecDelivered && standalone:
		return mk("delivered", "claimed", codexWebUnmatchedDeliveredReason, "")
	case a.Status == store.DecDelivered:
		return mk("delivered", "replied", "已送达", "")
	case x.State == store.StateEnded:
		return mk("offline", "cancelled", wsCapEndedReason, "")
	case x.RetiredAt != nil:
		return mk("offline", "cancelled", wsCapRetiredReason, "")
	case x.OfflineAt != nil && x.StoppedAt != nil && !roles.Unique(x.Role):
		return mk("offline", "saved", "会话已停下，消息已保存，待下次激活或接班时送达", "")
	case x.OfflineAt != nil && roles.Unique(x.Role):
		return mk("offline", "saved", wsCapTakeoverReason, takeoverCmd(x.Role))
	case x.OfflineAt != nil:
		return mk("offline", "saved", "会话已下线，消息已保存，待下次激活或接班时送达", "")
	case x.StoppedAt != nil:
		_, why := wakeAbilityAt(x, now)
		return mk("offline", "saved", why, "")
	}
	devConnOnline := true
	if h != nil && x.DeviceID != "" {
		devConnOnline, _ = h.deviceConnState(x.DeviceID)
	}
	if !devConnOnline || x.State == store.StateLost || sessionOffline(x) {
		// 恢复与断连绝不倒退已确认送入/已领取的阶段（R-905 §10）
		if a.DeliveryStage == "dispatched" {
			return mk("offline", "dispatched", wsOfflineDispatchedReason, "")
		}
		if a.ClaimedAt != nil {
			return mk("offline", "claimed", wsOfflineClaimedReason, "")
		}
		_, why := offlineDeviceDelivery(x, now)
		return mk("offline", "saved", why, "")
	}
	if h.isSessionCompacting(ctx, x.Key) {
		stage := "saved"
		if a.DeliveryStage == "dispatched" {
			stage = "dispatched"
		} else if a.ClaimedAt != nil {
			stage = "claimed"
		}
		return mk("queued", stage, compactPausedDeliveryReason, "")
	}
	if a.DeliveryStage == "dispatched" {
		return mk("queued", "dispatched", "已送入会话，等待确认处理", "")
	}
	if a.ClaimedAt != nil {
		return mk("queued", "claimed", "已领取，等待确认处理", "")
	}
	if isRexCodexSession(x) {
		// 保留运行中正常前台等待（ks wait）提示，但在真正收到 delivered 回执前仍标待送达，不提前冒充已送达（D-28368）
		if x.Parked && !x.WaitExpired(now) && x.AvailabilityAt(now) == store.AvailStandby {
			_, why := wakeAbilityAt(x, now)
			return mk("queued", "saved", "已保存待送（"+why+"）", "")
		}
		if ok, _, reason := h.codexQueueStaticCheck(ctx, x); !ok {
			if reason != "" {
				return mk("queued", "saved", reason, "")
			}
		} else {
			switch {
			case x.State == store.StateWaitApproval:
				return mk("queued", "saved", codexWakeApprovalReason, "")
			case x.State == store.StateWaitReply && x.WaitKind == store.WaitQuestion:
				return mk("queued", "saved", "等待回答，本轮结束后送达", "")
			case x.State == store.StateRunning || x.State == store.StateBackground:
				return mk("queued", "saved", "运行中，本轮结束后送达", "")
			}
			if w := h.latestCodexWake(x.Key, a.ID); w != nil {
				switch w.Status {
				case protocol.CodexWakeDispatching:
					if w.activeAt(now) {
						return mk("queued", "saved", codexWakeQueuedReason, "")
					}
					return mk("queued", "expired", codexWakeExpiredReason, "")
				case protocol.CodexWakeQueued:
					if w.activeAt(now) {
						return mk("queued", "dispatched", codexWakeQueuedReason, "")
					}
					return mk("queued", "expired", codexWakeExpiredReason, "")
				case protocol.CodexWakeExpired:
					return mk("queued", "expired", codexWakeExpiredReason, "")
				case protocol.CodexWakeFailed:
					if w.Reason != "" {
						return mk("queued", "failed", codexWakeFailedReason(w.Reason), "")
					}
					return mk("queued", "failed", codexWakeFailedFallbackReason, "")
				}
			}
			// 可以唤醒但尚未收到确认：一律算 queued，不算处理中
			return mk("queued", "saved", codexWakeQueuedReason, "")
		}
	}
	canNow, why := h.wakeAbilityFor(ctx, x, now)
	if canNow {
		return mk("queued", "saved", "已保存待送（"+why+"）", "")
	}
	return mk("queued", "saved", why, "")
}

// sessionQueueReachable 判断一个会话是否因合格 Rex Codex 或在线托管 agy ACP 而处于空闲可唤醒状态（用于常驻可达性与防误报无进展）。
func (h *Hub) sessionQueueReachable(ctx context.Context, x store.Session, now time.Time) bool {
	if x.StoppedAt != nil || x.OfflineAt != nil || x.RetiredAt != nil || sessionOffline(x) {
		return false
	}
	if x.Tool == protocol.ToolAgy && h.managedAgyACPReachable(ctx, x) {
		return true
	}
	if !isRexCodexSession(x) {
		return false
	}
	if !h.codexQueueSessionEligible(ctx, x) {
		return false
	}
	if w := h.latestCodexWake(x.Key, ""); w != nil && (w.Status == protocol.CodexWakeFailed || w.Status == protocol.CodexWakeExpired) {
		return false
	}
	return true
}
