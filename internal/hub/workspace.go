package hub

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 统一会话工作区服务端支持（R-905）：
// 1. 按真实能力（设备连接、启动方式、工具、授权、状态、待命到期）计算统一的 SessionDeliveryCap，顶栏/列表/详情/输入区共用；
// 2. 批量填充会话置顶、跨端单调已读游标、有效互动排序时间与预览，避免按行拉取时间线；
// 3. 提供排队网页消息的原子修改、撤回、领取竞争与客户端请求状态查询，旧端缺少安全能力位时保守降级为只读。

const (
	wsCapACPImmediateLabel   = "可直接发送"
	wsCapACPImmediateReason  = "发送后直接送入会话处理"
	wsCapACPBusyLabel        = "运行中可补充"
	wsCapACPBusyReason       = "发送后会补充到当前轮，待会话处理完当前步骤后回应"
	wsCapRexQueueLabel       = "可唤醒新一轮"
	wsCapRexQueueReason      = "发送后提交 Codex 队列唤醒，收到新轮次事件后确认开始处理"
	wsCapStandbyLabel        = "可唤醒会话"
	wsCapBusyLabel           = "本轮结束后送达"
	wsCapCompactPausedLabel    = "压缩中，暂缓送达"
	wsCapNextTurnLabel         = "未待命"
	wsCapWaitExpiredLabel      = "待命已到期"
	wsCapCodexNextTurnLabel    = "未待命"
	wsCapOfflineDeviceLabel    = "设备离线，消息仅暂存"
	wsCapTakeoverLabel         = "已下线，待新会话接任"
	wsCapTakeoverReason        = "会话已下线，消息已保存，新会话接任时转交"
	wsCapStoppingTakeoverLabel = "停下中，待新会话接任"
	wsCapStoppingLabel         = "停下中，暂存待恢复"
	wsCapStoppedLabel          = "已停下，暂存待恢复"
	wsCapOfflineLabel          = "已下线，暂存待恢复"
	wsCapRetiredLabel          = "已交接，只读"
	wsCapEndedLabel            = "已结束，只读"
	wsCapEndedReason           = "会话已结束，仅可阅读历史记录"
	wsCapRetiredReason         = "身份已由新会话接任，不可继续向原实例发送消息"
	wsOfflineUnparkedReason    = "设备离线且会话未待命，消息仅暂存；设备重连后需在终端继续对话或重新待命才送达"
	wsOfflineParkedReason      = "设备离线，无法确认会话是否仍在待命，消息仅暂存；设备重连且仍处于待命时才会送达"
	wsOfflineCodexReason       = "设备离线且 Codex 无法在后台接收，消息仅暂存；设备重连后需在终端继续对话或重新待命才送达"
	wsOfflineRexReason         = "设备离线，无法确认 Rex Codex 状态，消息仅暂存；设备重连并确认会话存活后才可继续投递"
	wsOfflineAgyReason         = "设备离线，托管连接已断开，消息仅暂存；设备重连并确认会话仍在运行后才能送达"
	wsOfflineDispatchedReason  = "已送入会话，但设备随后离线；恢复连接后核对执行结果"
	wsOfflineClaimedReason     = "已由设备领取，但设备随后离线；恢复连接后核对执行结果"
	wsQueueLegacyReason        = "当前设备的后台服务版本不支持安全修改或撤回，消息已按只读队列处理"
	wsQueueClaimedReason       = "消息已交给会话或已领取，不可再修改或撤回"
	wsQueueClosedReason        = "消息已撤回或关闭，不可再修改"
	wsQueueDeliveredReason     = "消息已送达会话，不可再修改或撤回"
	wsQueueWithdrawnToast      = "已撤回"
	wsQuoteMaxRunes            = 280
)

func workspaceCopyTexts(out map[string]string) {
	for k, v := range map[string]string{
		"wsCapACPImmediateLabel":     wsCapACPImmediateLabel,
		"wsCapACPImmediateReason":    wsCapACPImmediateReason,
		"wsCapACPBusyLabel":          wsCapACPBusyLabel,
		"wsCapACPBusyReason":         wsCapACPBusyReason,
		"wsCapRexQueueLabel":         wsCapRexQueueLabel,
		"wsCapRexQueueReason":        wsCapRexQueueReason,
		"wsCapStandbyLabel":          wsCapStandbyLabel,
		"wsCapBusyLabel":             wsCapBusyLabel,
		"wsCapCompactPausedLabel":    wsCapCompactPausedLabel,
		"wsCapNextTurnLabel":         wsCapNextTurnLabel,
		"wsCapWaitExpiredLabel":      wsCapWaitExpiredLabel,
		"wsCapCodexNextTurnLabel":    wsCapCodexNextTurnLabel,
		"wsCapOfflineDeviceLabel":    wsCapOfflineDeviceLabel,
		"wsCapTakeoverLabel":         wsCapTakeoverLabel,
		"wsCapTakeoverReason":        wsCapTakeoverReason,
		"wsCapStoppingTakeoverLabel": wsCapStoppingTakeoverLabel,
		"wsCapStoppingLabel":         wsCapStoppingLabel,
		"wsCapStoppedLabel":          wsCapStoppedLabel,
		"wsCapOfflineLabel":          wsCapOfflineLabel,
		"wsCapRetiredLabel":          wsCapRetiredLabel,
		"wsCapEndedLabel":            wsCapEndedLabel,
		"wsCapEndedReason":           wsCapEndedReason,
		"wsCapRetiredReason":         wsCapRetiredReason,
		"wsOfflineUnparkedReason":    wsOfflineUnparkedReason,
		"wsOfflineParkedReason":      wsOfflineParkedReason,
		"wsOfflineCodexReason":       wsOfflineCodexReason,
		"wsOfflineRexReason":         wsOfflineRexReason,
		"wsOfflineAgyReason":         wsOfflineAgyReason,
		"wsOfflineDispatchedReason":  wsOfflineDispatchedReason,
		"wsOfflineClaimedReason":     wsOfflineClaimedReason,
		"wsQueueLegacyReason":        wsQueueLegacyReason,
		"wsQueueClaimedReason":       wsQueueClaimedReason,
		"wsQueueClosedReason":        wsQueueClosedReason,
		"wsQueueDeliveredReason":     wsQueueDeliveredReason,
	} {
		out[k] = v
	}
}

// offlineDeviceDelivery 为设备离线或失联时的暂存场景给出统一能力标签与原因（R-905 §10）：
// 顶栏/输入区/详情/单条消息气泡严格共用此判定；无在线可验证自动唤醒能力时，绝不承诺「上线后自动送达」。
func offlineDeviceDelivery(x store.Session, now time.Time) (label, reason string) {
	label = wsCapOfflineDeviceLabel
	switch {
	case isManagedSession(x) && x.Tool == protocol.ToolAgy:
		return label, wsOfflineAgyReason
	case isRexCodexSession(x):
		return label, wsOfflineRexReason
	case x.Tool == protocol.ToolCodex:
		return label, wsOfflineCodexReason
	case x.Parked && !x.WaitExpired(now):
		return label, wsOfflineParkedReason
	default:
		return label, wsOfflineUnparkedReason
	}
}

// webPrincipal 返回当前登录主体标识；当前为单所有者模式，预留主体键以支持多账户隔离（R-905 §3.4）。
func webPrincipal(_ context.Context) string {
	return "owner"
}

// deviceOnlineAndCap 检查设备在线连接及是否具备安全领取能力位。
func (h *Hub) deviceConnState(deviceID string) (online bool, claimCap bool) {
	if h == nil || deviceID == "" {
		return false, false
	}
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil {
		return false, false
	}
	return true, c.supportsMessageClaim()
}

// deliveryCapBatch 为批量会话能力计算预加载的只读快照，避免按会话逐条查库产生 N+1 查询（S10）。
type deliveryCapBatch struct {
	compactingLoaded bool
	compacting       map[string]bool
	devicesLoaded    bool
	devices          map[string]store.Device
	projectsLoaded   bool
	projects         map[string]store.Project
}

func (h *Hub) newDeliveryCapBatch(ctx context.Context, list []store.Session) *deliveryCapBatch {
	if h == nil || h.store == nil || len(list) == 0 {
		return nil
	}
	b := &deliveryCapBatch{}
	if keys, err := h.store.CompactingSessionKeys(ctx); err == nil {
		b.compacting = keys
		b.compactingLoaded = true
	}
	needRexMeta := false
	for _, x := range list {
		if isRexCodexSession(x) && x.State != store.StateEnded && x.State != store.StateLost && x.OfflineAt == nil && x.StoppedAt == nil && x.RetiredAt == nil {
			needRexMeta = true
			break
		}
	}
	if needRexMeta {
		if devs, err := h.store.ListDevices(ctx); err == nil {
			b.devices = make(map[string]store.Device, len(devs))
			for _, d := range devs {
				b.devices[d.ID] = d
			}
			b.devicesLoaded = true
		}
		if projs, err := h.store.ListProjects(ctx); err == nil {
			b.projects = make(map[string]store.Project, len(projs))
			for _, p := range projs {
				b.projects[p.ID] = p
			}
			b.projectsLoaded = true
		}
	}
	return b
}

func (h *Hub) isSessionCompactingWithBatch(ctx context.Context, sessionKey string, batch *deliveryCapBatch) bool {
	if batch != nil && batch.compactingLoaded {
		return batch.compacting[sessionKey]
	}
	return h.isSessionCompacting(ctx, sessionKey)
}

// deliveryCapFor 计算会话此刻真实可达性、能否停止本轮以及排队消息能否安全变更（R-905 §5）。
func (h *Hub) deliveryCapFor(ctx context.Context, x store.Session, now time.Time) *store.SessionDeliveryCap {
	return h.deliveryCapForWithBatch(ctx, x, now, nil)
}

func (h *Hub) deliveryCapForWithBatch(ctx context.Context, x store.Session, now time.Time, batch *deliveryCapBatch) *store.SessionDeliveryCap {
	targetHint := sessionTargetHint(x)
	devConnOnline, claimCap := h.deviceConnState(x.DeviceID)
	canCancel := isManagedSession(x) && x.Tool == protocol.ToolAgy && devConnOnline &&
		(x.State == store.StateRunning || x.State == store.StateBackground || x.State == store.StateWaitApproval)

	// 队列可变更策略：
	// - 会话离线/停下/设备离线时消息留存在 Hub，尚未交由旧端本地消费，可安全原子修改与撤回；
	// - 在线设备上，仅当后台服务上报了 CapMessageClaim 才允许修改/撤回未领取消息；旧端保守降级为只读。
	queueMutableFor := func(heldOnHub bool) (bool, string) {
		if heldOnHub || !devConnOnline || claimCap {
			return true, ""
		}
		return false, wsQueueLegacyReason
	}

	if x.State == store.StateEnded {
		return &store.SessionDeliveryCap{
			Mode: "readonly", CanSend: false, CanWakeNow: false, CanCancelTurn: false,
			QueueMutable: false, QueueReadonlyReason: wsCapEndedReason,
			Label: wsCapEndedLabel, Reason: wsCapEndedReason, TargetHint: targetHint,
		}
	}
	if x.RetiredAt != nil {
		return &store.SessionDeliveryCap{
			Mode: "readonly", CanSend: false, CanWakeNow: false, CanCancelTurn: false,
			QueueMutable: false, QueueReadonlyReason: wsCapRetiredReason,
			Label: wsCapRetiredLabel, Reason: wsCapRetiredReason, TargetHint: targetHint,
		}
	}
	if x.OfflineAt != nil {
		var label, why string
		switch {
		case roles.Unique(x.Role):
			label, why = wsCapTakeoverLabel, wsCapTakeoverReason
		case x.StoppedAt != nil:
			label, why = wsCapStoppedLabel, "会话已停下，消息已保存，待下次激活或接班时送达"
		default:
			label, why = wsCapOfflineLabel, "会话已下线，消息已保存，待下次激活或接班时送达"
		}
		qm, qr := queueMutableFor(true)
		return &store.SessionDeliveryCap{
			Mode: "offline_queue", CanSend: true, CanWakeNow: false, CanCancelTurn: false,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: label, Reason: why, TargetHint: targetHint,
		}
	}
	if x.StoppedAt != nil {
		_, why := wakeAbilityAt(x, now)
		label := wsCapStoppingLabel
		if roles.Unique(x.Role) {
			label = wsCapStoppingTakeoverLabel
		}
		qm, qr := queueMutableFor(true)
		return &store.SessionDeliveryCap{
			Mode: "offline_queue", CanSend: true, CanWakeNow: false, CanCancelTurn: false,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: label, Reason: why, TargetHint: targetHint,
		}
	}
	if !devConnOnline || x.State == store.StateLost || sessionOffline(x) {
		label, why := offlineDeviceDelivery(x, now)
		qm, qr := queueMutableFor(true)
		return &store.SessionDeliveryCap{
			Mode: "offline_queue", CanSend: true, CanWakeNow: false, CanCancelTurn: false,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: label, Reason: why, TargetHint: targetHint,
		}
	}

	// 按申请压缩上下文进行中（R-904 / R-905 §5）：普通网页消息暂缓排队，完成后按序送达；压缩期间改由专用取消压缩动作处理
	if h.isSessionCompactingWithBatch(ctx, x.Key, batch) {
		qm, qr := queueMutableFor(false)
		if isManagedSession(x) && x.Tool == protocol.ToolAgy {
			qm, qr = false, wsQueueClaimedReason
		}
		return &store.SessionDeliveryCap{
			Mode: "compact_paused", CanSend: true, CanWakeNow: false, CanCancelTurn: false,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: wsCapCompactPausedLabel, Reason: compactPausedDeliveryReason, TargetHint: targetHint,
		}
	}

	// 托管 agy ACP（在线设备）
	if isManagedSession(x) && x.Tool == protocol.ToolAgy {
		avail := x.AvailabilityAt(now)
		// 托管 ACP 消息一旦提交即直接下发宿主，不可在队列中撤回；仅当未送入宿主时由单消息级判断覆盖
		if avail == store.AvailBusy {
			return &store.SessionDeliveryCap{
				Mode: "acp_immediate", CanSend: true, CanWakeNow: true, CanCancelTurn: canCancel,
				QueueMutable: false, QueueReadonlyReason: wsQueueClaimedReason,
				Label: wsCapACPBusyLabel, Reason: wsCapACPBusyReason, TargetHint: targetHint,
			}
		}
		return &store.SessionDeliveryCap{
			Mode: "acp_immediate", CanSend: true, CanWakeNow: true, CanCancelTurn: canCancel,
			QueueMutable: false, QueueReadonlyReason: wsQueueClaimedReason,
			Label: wsCapACPImmediateLabel, Reason: wsCapACPImmediateReason, TargetHint: targetHint,
		}
	}

	// 合格 Rex Codex（R-902）
	if isRexCodexSession(x) {
		avail := x.AvailabilityAt(now)
		if x.Parked && !x.WaitExpired(now) && avail == store.AvailStandby {
			_, why := wakeAbilityAt(x, now)
			qm, qr := queueMutableFor(false)
			return &store.SessionDeliveryCap{
				Mode: "standby_wake", CanSend: true, CanWakeNow: true, CanCancelTurn: false,
				QueueMutable: qm, QueueReadonlyReason: qr,
				Label: wsCapStandbyLabel, Reason: why, TargetHint: targetHint,
			}
		}
		ok, _, staticReason := h.codexQueueStaticCheckWithBatch(ctx, x, batch)
		if ok {
			if avail == store.AvailBusy {
				_, why := h.wakeAbilityForWithBatch(ctx, x, now, batch)
				qm, qr := queueMutableFor(false)
				return &store.SessionDeliveryCap{
					Mode: "busy_queue", CanSend: true, CanWakeNow: false, CanCancelTurn: false,
					QueueMutable: qm, QueueReadonlyReason: qr,
					Label: wsCapBusyLabel, Reason: why, TargetHint: targetHint,
				}
			}
			qm, qr := queueMutableFor(false)
			return &store.SessionDeliveryCap{
				Mode: "rex_queue", CanSend: true, CanWakeNow: true, CanCancelTurn: false,
				QueueMutable: qm, QueueReadonlyReason: qr,
				Label: wsCapRexQueueLabel, Reason: wsCapRexQueueReason, TargetHint: targetHint,
			}
		}
		qm, qr := queueMutableFor(false)
		return &store.SessionDeliveryCap{
			Mode: "next_turn_only", CanSend: true, CanWakeNow: false, CanCancelTurn: false,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: wsCapCodexNextTurnLabel, Reason: staticReason, TargetHint: targetHint,
		}
	}

	// 其他工具（Claude Code、手开桌面 Codex、DSH、托管 Codex exec 等）
	avail := x.AvailabilityAt(now)
	if x.WaitExpired(now) {
		qm, qr := queueMutableFor(false)
		return &store.SessionDeliveryCap{
			Mode: "next_turn_only", CanSend: true, CanWakeNow: false, CanCancelTurn: canCancel,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: wsCapWaitExpiredLabel, Reason: "待命已到期，未重新待命前等待下次对话时送达", TargetHint: targetHint,
		}
	}
	canNow, why := h.wakeAbilityForWithBatch(ctx, x, now, batch)
	if canNow {
		qm, qr := queueMutableFor(false)
		return &store.SessionDeliveryCap{
			Mode: "standby_wake", CanSend: true, CanWakeNow: true, CanCancelTurn: canCancel,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: wsCapStandbyLabel, Reason: why, TargetHint: targetHint,
		}
	}
	if avail == store.AvailBusy {
		qm, qr := queueMutableFor(false)
		return &store.SessionDeliveryCap{
			Mode: "busy_queue", CanSend: true, CanWakeNow: false, CanCancelTurn: canCancel,
			QueueMutable: qm, QueueReadonlyReason: qr,
			Label: wsCapBusyLabel, Reason: why, TargetHint: targetHint,
		}
	}
	nextLabel := wsCapNextTurnLabel
	if x.Tool == protocol.ToolCodex {
		nextLabel = wsCapCodexNextTurnLabel
	}
	qm, qr := queueMutableFor(false)
	return &store.SessionDeliveryCap{
		Mode: "next_turn_only", CanSend: true, CanWakeNow: false, CanCancelTurn: canCancel,
		QueueMutable: qm, QueueReadonlyReason: qr,
		Label: nextLabel, Reason: why, TargetHint: targetHint,
	}
}

func sessionTargetHint(x store.Session) string {
	var parts []string
	if name := strings.TrimSpace(x.Name); name != "" {
		parts = append(parts, name)
	} else if title := strings.TrimSpace(x.Title); title != "" {
		parts = append(parts, title)
	}
	if x.ProjectName != "" {
		parts = append(parts, x.ProjectName)
	}
	if x.DeviceName != "" {
		parts = append(parts, x.DeviceName)
	}
	return strings.Join(parts, " · ")
}

// fillQueueMutability 为单条网页消息的 WebDelivery 填充安全可编辑/可撤回边界（R-905 §5）。
func (h *Hub) fillQueueMutability(_ context.Context, dl *WebDelivery, a store.Act, x store.Session) {
	if dl == nil {
		return
	}
	if a.Status == store.DecClosed || a.WithdrawnAt != nil {
		dl.Mutable = false
		dl.ReadonlyReason = wsQueueClosedReason
		return
	}
	if a.Status == store.DecDelivered {
		dl.Mutable = false
		dl.ReadonlyReason = wsQueueDeliveredReason
		return
	}
	if a.ClaimedAt != nil || a.DeliveryStage == "dispatched" || a.DeliveryStage == "claimed" {
		dl.Mutable = false
		dl.ReadonlyReason = wsQueueClaimedReason
		return
	}
	if a.LegacySentAt != nil {
		dl.Mutable = false
		dl.ReadonlyReason = wsQueueLegacyReason
		return
	}
	if x.State == store.StateEnded {
		dl.Mutable = false
		dl.ReadonlyReason = wsCapEndedReason
		return
	}
	if x.RetiredAt != nil {
		dl.Mutable = false
		dl.ReadonlyReason = wsCapRetiredReason
		return
	}
	// 仅在可证明消息仍由 Hub 独占控制时允许修改或撤回：
	// - 未曾下发给旧端（LegacySentAt == nil）且设备离线、会话已停下（不会下发给旧端）、或在线设备已声明 CapMessageClaim。
	devOnline, claimCap := h.deviceConnState(x.DeviceID)
	if !devOnline || x.StoppedAt != nil || claimCap {
		dl.Mutable = true
		dl.ReadonlyReason = ""
		return
	}
	dl.Mutable = false
	dl.ReadonlyReason = wsQueueLegacyReason
}

// enrichSessionsWorkspace 批量填充会话列表的能力判定与工作区摘要（置顶、游标、未读、有效互动时间，零 N+1）。
func (h *Hub) enrichSessionsWorkspace(ctx context.Context, list []store.Session) {
	if h == nil || h.store == nil || len(list) == 0 {
		return
	}
	ptrs := make([]*store.Session, len(list))
	now := time.Now().UTC()
	batch := h.newDeliveryCapBatch(ctx, list)
	for i := range list {
		ptrs[i] = &list[i]
		list[i].DeliveryCap = h.deliveryCapForWithBatch(ctx, list[i], now, batch)
	}
	if err := h.store.FillWorkspaceSummaries(ctx, webPrincipal(ctx), ptrs); err != nil {
		h.log.Warn("填充工作区会话摘要失败", "err", err)
	}
}

func (h *Hub) enrichSessionWorkspace(ctx context.Context, x *store.Session) {
	if h == nil || h.store == nil || x == nil {
		return
	}
	x.DeliveryCap = h.deliveryCapFor(ctx, *x, time.Now().UTC())
	if err := h.store.FillWorkspaceSummaries(ctx, webPrincipal(ctx), []*store.Session{x}); err != nil {
		h.log.Warn("填充单个会话工作区摘要失败", "session", x.Key, "err", err)
	}
}

// sanitizeQuote 清洗引用回复，限制长度并过滤潜在内部提示标记，绝不将隐藏内部记录或凭据带进提示（R-905 §4）。
func sanitizeQuote(q *store.QuoteRef) *store.QuoteRef {
	if q == nil {
		return nil
	}
	preview := strings.TrimSpace(q.Preview)
	if preview == "" {
		return nil
	}
	// 压缩多余空白并移除系统标记前缀
	preview = strings.ReplaceAll(preview, "\r\n", "\n")
	lines := strings.Split(preview, "\n")
	clean := make([]string, 0, len(lines))
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "[Kitestring]") || strings.Contains(t, "ks secret") {
			continue
		}
		clean = append(clean, t)
	}
	preview = strings.Join(clean, " ")
	if preview == "" {
		return nil
	}
	if utf8.RuneCountInString(preview) > wsQuoteMaxRunes {
		r := []rune(preview)
		preview = string(r[:wsQuoteMaxRunes]) + "…"
	}
	role := q.Role
	if role != "user" && role != "assistant" {
		role = ""
	}
	return &store.QuoteRef{
		ID:      strings.TrimSpace(q.ID),
		Role:    role,
		Preview: preview,
	}
}

// formatQuotedPrompt 把引用片段与用户新增文字明确分开，供会话模型阅读（R-905 §4）。
func formatQuotedPrompt(text string, q *store.QuoteRef) string {
	if q == nil || q.Preview == "" {
		return text
	}
	if text == "" {
		return "（引用前文：" + q.Preview + "）"
	}
	return "（引用前文：" + q.Preview + "）\n\n" + text
}

type prefOut struct {
	Body struct {
		SessionKey   string     `json:"session_key"`
		Pinned       bool       `json:"pinned"`
		PinnedAt     *time.Time `json:"pinned_at,omitempty"`
		ReadCursorAt *time.Time `json:"read_cursor_at,omitempty"`
	}
}

type replyStatusOut struct {
	Body struct {
		Found    bool         `json:"found"`
		ID       string       `json:"id,omitempty"`
		Code     string       `json:"code,omitempty"`
		Text     string       `json:"text,omitempty"`
		Version  int          `json:"version,omitempty"`
		Delivery *WebDelivery `json:"delivery,omitempty"`
	}
}

type queuedMsgOut struct {
	Body struct {
		ID       string          `json:"id"`
		Code     string          `json:"code"`
		Text     string          `json:"text"`
		Files    []store.FileRef `json:"files,omitempty"`
		Version  int             `json:"version"`
		Delivery WebDelivery     `json:"delivery"`
	}
}

func (h *Hub) registerWorkspaceWeb(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "pin-session", Method: http.MethodPost, Path: "/api/sessions/{key}/pin", Tags: []string{"sessions"},
		Summary: "置顶或取消置顶会话（按登录主体与实例隔离，R-905）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Pinned bool `json:"pinned"`
			}
		}) (*prefOut, error) {
			if _, err := h.store.GetSession(ctx, in.Key); err != nil {
				return nil, apiErr(err)
			}
			pref, err := h.store.SetSessionPin(ctx, webPrincipal(ctx), in.Key, in.Body.Pinned)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("sessions")
			out := &prefOut{}
			out.Body.SessionKey = pref.SessionKey
			out.Body.Pinned = pref.Pinned
			out.Body.PinnedAt = pref.PinnedAt
			out.Body.ReadCursorAt = pref.ReadCursorAt
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "rename-session", Method: http.MethodPost, Path: "/api/sessions/{key}/name", Tags: []string{"sessions"},
		Summary: "在网页端重命名会话或恢复自动标题（与团队 --to 寻址名兼容）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Name  *string `json:"name,omitempty" doc:"自定义会话名（1-20 字，不含冒号，不和身份同名）"`
				Note  *string `json:"note,omitempty" doc:"一句话说明（40 字以内，空字符串清除）"`
				Reset bool    `json:"reset,omitempty" doc:"恢复自动标题（清除自定义名标记，恢复默认寻址代号）"`
			}
		}) (*struct {
			Body struct {
				SessionKey string `json:"session_key"`
				Name       string `json:"name"`
				NameCustom bool   `json:"name_custom"`
				Note       string `json:"note"`
				Suffixed   bool   `json:"suffixed"`
			}
		}, error) {
			if !in.Body.Reset && in.Body.Name == nil && in.Body.Note == nil {
				return nil, huma.Error400BadRequest("请填写会话名称或选择恢复自动标题")
			}
			suffixed := false
			if in.Body.Reset {
				if _, err := h.resetCustomName(ctx, in.Key, in.Body.Note); err != nil {
					return nil, apiErr(err)
				}
			} else {
				var err error
				if _, suffixed, err = h.setName(ctx, in.Key, in.Body.Name, in.Body.Note); err != nil {
					return nil, apiErr(err)
				}
			}
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			out := &struct {
				Body struct {
					SessionKey string `json:"session_key"`
					Name       string `json:"name"`
					NameCustom bool   `json:"name_custom"`
					Note       string `json:"note"`
					Suffixed   bool   `json:"suffixed"`
				}
			}{}
			out.Body.SessionKey = x.Key
			out.Body.Name = x.Name
			out.Body.NameCustom = x.NameCustom
			out.Body.Note = x.Note
			out.Body.Suffixed = suffixed
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "read-session", Method: http.MethodPost, Path: "/api/sessions/{key}/read", Tags: []string{"sessions"},
		Summary: "单调推进会话已读游标（跨端永不倒退，R-905）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				CursorAt string `json:"cursor_at,omitempty" doc:"已读到的最新时刻（RFC3339Nano），不传默认当前时间"`
			}
		}) (*prefOut, error) {
			if _, err := h.store.GetSession(ctx, in.Key); err != nil {
				return nil, apiErr(err)
			}
			cursor := time.Now().UTC()
			if strings.TrimSpace(in.Body.CursorAt) != "" {
				parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(in.Body.CursorAt))
				if err != nil {
					return nil, huma.Error400BadRequest("cursor_at 不是合法时间")
				}
				cursor = parsed.UTC()
			}
			pref, err := h.store.AdvanceSessionReadCursor(ctx, webPrincipal(ctx), in.Key, cursor)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("sessions")
			out := &prefOut{}
			out.Body.SessionKey = pref.SessionKey
			out.Body.Pinned = pref.Pinned
			out.Body.PinnedAt = pref.PinnedAt
			out.Body.ReadCursorAt = pref.ReadCursorAt
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "reply-session-status", Method: http.MethodGet, Path: "/api/sessions/{key}/reply-status", Tags: []string{"sessions"},
		Summary: "按客户端请求标识查询原消息状态（网络超时后先查不重发，R-905）"},
		func(ctx context.Context, in *struct {
			Key             string `path:"key"`
			ClientRequestID string `query:"client_request_id" required:"true"`
		}) (*replyStatusOut, error) {
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			d, ok, err := h.store.GetDecisionByClientReq(ctx, in.Key, strings.TrimSpace(in.ClientRequestID))
			if err != nil {
				return nil, apiErr(err)
			}
			out := &replyStatusOut{}
			if !ok {
				return out, nil
			}
			dl := h.webDeliveryFor(ctx, decisionToAct(d), x, false, false)
			out.Body.Found = true
			out.Body.ID = d.ID
			out.Body.Code = d.Code
			out.Body.Text = d.Answer
			out.Body.Version = d.Version
			out.Body.Delivery = dl
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "edit-queued-message", Method: http.MethodPatch, Path: "/api/sessions/{key}/messages/{id}", Tags: []string{"sessions"},
		Summary: "原子修改仍由纸鸢控制的待送网页消息，保持原排序（R-905）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			ID   string `path:"id"`
			Body struct {
				Comment         string   `json:"comment,omitempty"`
				Files           []string `json:"files,omitempty"`
				ExpectedVersion int      `json:"expected_version" minimum:"1"`
				ClientRequestID string   `json:"client_request_id,omitempty"`
			}
		}) (*queuedMsgOut, error) {
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			cur, err := h.store.GetDecision(ctx, in.ID)
			if err != nil {
				return nil, apiErr(err)
			}
			if cur.SessionKey != x.Key || cur.Kind != store.KindNote || cur.Question != store.WebReplyQuestion || cur.RequirementID != "" {
				return nil, huma.Error403Forbidden("仅允许修改当前会话的待送网页消息")
			}
			curDL := h.webDeliveryFor(ctx, decisionToAct(cur), x, false, false)
			if !curDL.Mutable {
				return nil, huma.Error409Conflict(curDL.ReadonlyReason)
			}
			var files []store.FileRef
			if in.Body.Files != nil {
				files, err = h.store.VerifyUserFiles(ctx, in.Body.Files)
				if err != nil {
					if errors.Is(err, store.ErrFileForbidden) {
						return nil, huma.Error403Forbidden(err.Error())
					}
					return nil, apiErr(err)
				}
			} else {
				files = cur.AnswerFiles
			}
			comment := strings.TrimSpace(in.Body.Comment)
			if comment == "" && len(files) == 0 {
				return nil, huma.Error400BadRequest("消息内容和附件不能同时为空")
			}
			updated, err := h.store.UpdateQueuedWebReply(ctx, x.Key, in.ID, in.Body.ExpectedVersion, comment, files)
			if err != nil {
				if errors.Is(err, store.ErrQueueConflict) {
					return nil, huma.Error409Conflict(err.Error())
				}
				return nil, apiErr(err)
			}
			h.decisionsChanged(ctx, updated)
			h.sessionChanged(x.Key)
			h.broker.publishSessionMsg(SessionMsgPush{SessionKey: x.Key, Kind: "sync"})
			dl := h.webDeliveryFor(ctx, decisionToAct(updated), x, false, false)
			out := &queuedMsgOut{}
			out.Body.ID = updated.ID
			out.Body.Code = updated.Code
			out.Body.Text = updated.Answer
			out.Body.Files = updated.AnswerFiles
			out.Body.Version = updated.Version
			out.Body.Delivery = *dl
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "withdraw-queued-message", Method: http.MethodPost, Path: "/api/sessions/{key}/messages/{id}/withdraw", Tags: []string{"sessions"},
		Summary: "原子撤回仍由纸鸢控制的待送网页消息（R-905）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			ID   string `path:"id"`
			Body struct {
				ExpectedVersion int    `json:"expected_version" minimum:"1"`
				ClientRequestID string `json:"client_request_id,omitempty"`
			}
		}) (*queuedMsgOut, error) {
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			cur, err := h.store.GetDecision(ctx, in.ID)
			if err != nil {
				return nil, apiErr(err)
			}
			if cur.SessionKey != x.Key || cur.Kind != store.KindNote || cur.Question != store.WebReplyQuestion || cur.RequirementID != "" {
				return nil, huma.Error403Forbidden("仅允许撤回当前会话的待送网页消息")
			}
			curDL := h.webDeliveryFor(ctx, decisionToAct(cur), x, false, false)
			if !curDL.Mutable {
				return nil, huma.Error409Conflict(curDL.ReadonlyReason)
			}
			withdrawn, err := h.store.WithdrawQueuedWebReply(ctx, x.Key, in.ID, in.Body.ExpectedVersion)
			if err != nil {
				if errors.Is(err, store.ErrQueueConflict) {
					return nil, huma.Error409Conflict(err.Error())
				}
				return nil, apiErr(err)
			}
			h.decisionsChanged(ctx, withdrawn)
			h.sessionChanged(x.Key)
			h.broker.publishSessionMsg(SessionMsgPush{SessionKey: x.Key, Kind: "sync"})
			dl := h.webDeliveryFor(ctx, decisionToAct(withdrawn), x, false, false)
			out := &queuedMsgOut{}
			out.Body.ID = withdrawn.ID
			out.Body.Code = withdrawn.Code
			out.Body.Text = withdrawn.Answer
			out.Body.Files = withdrawn.AnswerFiles
			out.Body.Version = withdrawn.Version
			out.Body.Delivery = *dl
			return out, nil
		})
}

func (h *Hub) registerWorkspaceAgent(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-claim-decision", Method: http.MethodPost, Path: "/api/agent/decisions/{id}/claim", Tags: []string{"agent"},
		Summary: "设备在投递网页消息前原子领取（核对设备与会话实例归属，与网页编辑/撤回竞争，返回最新正文、引用和附件，R-905）"},
		func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				SessionKey      string `json:"session_key" minLength:"1"`
				Instance        string `json:"instance,omitempty" doc:"发起投递的终端/进程实例标识"`
				ClaimToken      string `json:"claim_token,omitempty" doc:"本次领取的幂等令牌（响应丢失或重启后安全重领）"`
				ExpectedVersion int    `json:"expected_version,omitempty" doc:"可选：要求匹配指定版本；0 表示原子领取最新版本"`
			}
		}) (*struct {
			Body struct {
				Claimed         bool           `json:"claimed"`
				Status          string         `json:"status,omitempty"`
				Reason          string         `json:"reason,omitempty"`
				FormattedAnswer string         `json:"formatted_answer,omitempty"`
				Message         store.Decision `json:"message"`
			}
		}, error) {
			dev, ok := deviceFrom(ctx)
			if !ok {
				return nil, huma.Error401Unauthorized("缺少设备身份")
			}
			x, err := h.store.GetSession(ctx, in.Body.SessionKey)
			if err != nil {
				return nil, apiErr(err)
			}
			if x.DeviceID != dev.ID {
				return nil, huma.Error403Forbidden("无权领取其他设备上的会话消息")
			}
			out := &struct {
				Body struct {
					Claimed         bool           `json:"claimed"`
					Status          string         `json:"status,omitempty"`
					Reason          string         `json:"reason,omitempty"`
					FormattedAnswer string         `json:"formatted_answer,omitempty"`
					Message         store.Decision `json:"message"`
				}
			}{}
			if x.RetiredAt != nil || x.State == store.StateEnded {
				out.Body.Claimed = false
				out.Body.Reason = "session_unavailable"
				if d, gerr := h.store.GetDecision(ctx, in.ID); gerr == nil {
					out.Body.Status = d.Status
					out.Body.Message = d
				}
				return out, nil
			}
			if in.Body.Instance != "" && x.PrevInstance != "" && in.Body.Instance == x.PrevInstance && in.Body.Instance != x.Instance {
				out.Body.Claimed = false
				out.Body.Reason = "stale_instance"
				if d, gerr := h.store.GetDecision(ctx, in.ID); gerr == nil {
					out.Body.Status = d.Status
					out.Body.Message = d
				}
				return out, nil
			}
			res, err := h.store.ClaimDecisionWithMeta(ctx, store.ClaimDecisionOpts{
				ID:              in.ID,
				SessionKey:      in.Body.SessionKey,
				DeviceID:        dev.ID,
				Instance:        in.Body.Instance,
				ClaimToken:      strings.TrimSpace(in.Body.ClaimToken),
				ExpectedVersion: in.Body.ExpectedVersion,
				At:              time.Now().UTC(),
			})
			if err != nil {
				return nil, apiErr(err)
			}
			if res.Claimed {
				h.broker.publish("decisions", "sessions")
				h.sessionChanged(in.Body.SessionKey)
				h.broker.publishSessionMsg(SessionMsgPush{SessionKey: in.Body.SessionKey, Kind: "sync"})
				ansText := proxyText(res.Message)
				if res.Message.Kind == store.KindNote && res.Message.Quote != nil {
					ansText = formatQuotedPrompt(ansText, res.Message.Quote)
				}
				out.Body.FormattedAnswer = ansText
			}
			out.Body.Claimed = res.Claimed
			out.Body.Status = res.Message.Status
			out.Body.Reason = res.Reason
			out.Body.Message = res.Message
			return out, nil
		})
}

func decisionToAct(d store.Decision) store.Act {
	return store.Act{
		ID:            d.ID,
		Kind:          store.ActInbox,
		At:            d.CreatedAt,
		Text:          d.Answer,
		Status:        d.Status,
		DeliveredAt:   d.DeliveredAt,
		DeliveredTurn: d.DeliveredTurn,
		Web:           d.Kind == store.KindNote && d.RequirementID == "" && d.Question == store.WebReplyQuestion,
		Files:         d.AnswerFiles,
		Quote:         d.Quote,
		ClientReqID:   d.ClientReqID,
		Version:       d.Version,
		ClaimedAt:     d.ClaimedAt,
		WithdrawnAt:   d.WithdrawnAt,
		DeliveryStage: d.DeliveryStage,
		LegacySentAt:  d.LegacySentAt,
	}
}

// isUniqueRoleForHandoff 复用 roles.Unique（防止 unused import）。
var _ = roles.Unique
