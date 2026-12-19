package daemon

import (
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 常驻在线（R-83）：PM 与开发会话要一直挂着 ks wait，需求、答复才送得到。
// 它们结束一轮时如果没挂着 ks wait，Stop hook 拦下结束，提示 Agent 先挂上再结束；
// ks wait 超时后 Agent 被唤醒、再结束时同样会被拦下，于是自动续等。

const (
	// maxStopBlocks：连续拦下这么多次 Agent 仍不挂 ks wait，就放行，避免空转耗额度。
	maxStopBlocks = 2
	// waitGrace：Claude Code 刚在后台启动 ks wait 就结束本轮时，等待登记可能比 Stop 晚到一点。
	waitGrace = time.Second
	// waitDeliverGrace：后台 ks wait 正在执行投递（injection）时，Stop hook 最多多等这么久拿到正文，确保总耗时低于 hookcli.Timeout。
	waitDeliverGrace = 300 * time.Millisecond
)

// incWaitDeliveringLocked 标记某会话正在执行一次未进入待命的 ks wait 投递；调用方持有 d.mu。
func (d *Daemon) incWaitDeliveringLocked(key string) {
	if d.waitDelivering == nil {
		d.waitDelivering = map[string]int{}
	}
	d.waitDelivering[key]++
}

// finishWaitDelivery 结束一次未进入待命的 ks wait 投递，并记录待 Stop hook 内联带出的正文（R-431）。
// Codex 在前台运行 ks wait（输出直接回到工具返回）、DSH 由插件在回合间待命，均不走 Stop hook 内联。
func (d *Daemon) finishWaitDelivery(key, tool, text string) {
	d.mu.Lock()
	if d.waitDelivering[key] > 0 {
		d.waitDelivering[key]--
		if d.waitDelivering[key] == 0 {
			delete(d.waitDelivering, key)
		}
	}
	if tool != protocol.ToolCodex && tool != protocol.ToolDSH {
		if trimmed := strings.TrimSpace(text); trimmed != "" {
			if d.pendingWaitDelivery == nil {
				d.pendingWaitDelivery = map[string]string{}
			}
			if prev := d.pendingWaitDelivery[key]; prev != "" {
				trimmed = prev + "\n\n" + trimmed
			}
			d.pendingWaitDelivery[key] = summary.Truncate(trimmed, maxInjectChars)
		}
	}
	if d.toolCond != nil {
		d.toolCond.Broadcast()
	}
	d.mu.Unlock()
}

func (d *Daemon) markWaitParkedLocked(key string, seq int64) {
	if d.parkedWait == nil {
		d.parkedWait = map[string]int64{}
	}
	d.parkedWait[key] = seq
}

// popPendingWaitDeliveryLocked 取出并消费本轮内 ks wait 刚送达但尚未被后续新轮次消费的正文；调用方持有 d.mu。
// 消费后立即清空，确保同一批内容只会在 Stop hook 带出一次，绝不死循环。
func (d *Daemon) popPendingWaitDeliveryLocked(key string) string {
	text := d.pendingWaitDelivery[key]
	if text == "" {
		return ""
	}
	delete(d.pendingWaitDelivery, key)
	delete(d.stopBlocks, key)
	return text
}

// takePendingWaitDelivery 若本轮内有刚送达（或正在投递）的后台 ks wait 内容，等待投递收尾并一次性取出。
func (d *Daemon) takePendingWaitDelivery(key string, maxWait time.Duration) string {
	deadline := time.Now().Add(maxWait)
	for {
		d.mu.Lock()
		if text := d.popPendingWaitDeliveryLocked(key); text != "" {
			d.mu.Unlock()
			return text
		}
		delivering := d.waitDelivering[key] > 0
		d.mu.Unlock()
		if !delivering || !time.Now().Before(deadline) {
			return ""
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (d *Daemon) waitDeliveryStopReason(tool, key, delivered string) string {
	d.mu.Lock()
	role := d.roles[key]
	_, locked := d.keepOnlineUntilLocked(key, time.Now())
	d.mu.Unlock()
	needWait := locked || role == roles.Lite || roles.Resident(role)
	tail := "处理完成后再按需挂起 ks wait 或结束本轮"
	if needWait {
		how := "在后台运行 ks wait（Bash 工具设 run_in_background，工具超时设得比等待时间长）"
		if tool == protocol.ToolAgy {
			how = "在后台运行 ks wait（run_command 设 WaitMsBeforeAsync=500 且 BypassSandbox=true）"
		}
		tail = "处理完成后再" + how + "挂起待命并结束本轮"
	}
	return "[Kitestring] 刚才后台运行的 ks wait 在本轮结束前已收到以下答复/消息并提前退出，请先阅读并按内容处理（无需再去翻读临时 .output 文件），" + tail + "：\n\n" + strings.TrimSpace(delivered)
}

// clearsPendingWaitOnPost 判断一次主线程 PostToolUse / PostToolUseFailure 事件是否应清空 pendingWaitDelivery（R-474）：
// 真实 hook 路径中 PostToolUse 不填充 ToolBrief，因此 shell 工具且无 ToolBrief 时可能是本次秒退 ks wait 自身的返回，不能误清；
// 其它业务工具调用（非 shell，或明确带有非 ks wait 的 ToolBrief）可安全清空；新的 shell 工具调用已由其 PreToolUse 清空。
func clearsPendingWaitOnPost(ev protocol.Event) bool {
	if !isShellTool(ev.ToolName) {
		return true
	}
	if strings.TrimSpace(ev.ToolBrief) == "" {
		return false
	}
	if _, ok := parseDirectWaitCommand(ev.ToolBrief); ok {
		return false
	}
	return !strings.Contains(ev.ToolBrief, "ks wait")
}

// stopGuard 返回拦下结束的理由；不需要拦时返回空串。对每个 hook 事件调用。
func (d *Daemon) stopGuard(ev protocol.Event) string {
	return d.stopGuardWithIdle(ev, false, false)
}

func (d *Daemon) stopGuardWithIdle(ev protocol.Event, fullyIdleKnown, fullyIdle bool) string {
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	if ev.Name == "UserPromptSubmit" || ev.Name == "SessionStart" || ev.Name == "SessionEnd" {
		d.mu.Lock()
		delete(d.stopBlocks, key)
		delete(d.parkedWait, key)
		delete(d.pendingWaitDelivery, key)
		delete(d.discardedWait, key)
		if ev.Name == "SessionEnd" && d.waiting[key] != 0 {
			delete(d.waiting, key)
			delete(d.waitCtx, key)
			if d.toolCond != nil {
				d.toolCond.Broadcast()
			}
		}
		if ev.Name == "UserPromptSubmit" && ev.Source != protocol.SourceAuto && ev.Source != protocol.SourceRelay {
			delete(d.liteRound, key) // 你发了新消息：新的一轮，结束时再挂一轮 ks wait（R-359）；ks wait 结束带来的自动消息与自动开启首轮不算
		}
		d.mu.Unlock()
		return ""
	}
	// 会话主线程在 ks wait 输出之后又发起了新的工具调用（含新 ks wait 或任意业务工具），说明已读到 ks wait 输出并继续推进，
	// 清除 pendingWaitDelivery 避免本轮结束 Stop hook 再原文重发一遍（R-474）。
	// 子代理的工具调用（ev.AgentID != ""）与本次秒退 ks wait 自身的 PostToolUse 不清除，保留 R-431 秒退补送兜底。
	if ev.AgentID == "" && (ev.Name == "PreToolUse" || ((ev.Name == "PostToolUse" || ev.Name == "PostToolUseFailure") && clearsPendingWaitOnPost(ev))) {
		d.mu.Lock()
		delete(d.pendingWaitDelivery, key)
		d.mu.Unlock()
		return ""
	}
	if ev.Name != "Stop" {
		return ""
	}
	// DSH 的待命在 Host 插件里，不需要（也不能）用 ks wait 证明在线，Stop 一律放行；子代理 Stop 也不拦。
	if ev.Tool == protocol.ToolDSH || ev.AgentID != "" {
		return ""
	}
	// 合格的 Rex Codex 会话由原生 codex queue 触发下一轮，一轮结束可正常空闲，不再强制反复挂 ks wait（R-902）。
	if ev.Tool == protocol.ToolCodex && d.isCodexQueueEligible(key) {
		d.mu.Lock()
		delete(d.stopBlocks, key)
		delete(d.discardedWait, key)
		d.mu.Unlock()
		return ""
	}
	// 若此刻已有一个新的 ks wait 正在正常挂起等待，直接放行进入待命并清掉旧秒退记录（R-431）。
	d.mu.Lock()
	if seq, parked := d.activeWaitLocked(key); parked {
		d.markWaitParkedLocked(key, seq)
		delete(d.pendingWaitDelivery, key)
		delete(d.discardedWait, key)
		d.mu.Unlock()
		return ""
	}
	// 刚有一次输出被丢弃的 ks wait（R-666）：它没有挂上，拦下一次并给出所用工具的正确挂法；未取走的消息留给下一次 ks wait 送达。
	if d.discardedWait[key] {
		delete(d.discardedWait, key)
		d.mu.Unlock()
		return waitDiscardedText(ev.Tool)
	}
	d.mu.Unlock()
	// 正在停下且停下提醒已送达（R-291）：会话按提醒收尾、结束本轮，ks wait 刚带回的内容它已读过，不再拦下重送；
	// 否则这一轮的 Stop 被拦下不上送，会话一直停在「停下中」（R-749）。
	if d.stopReminderDelivered(key) {
		d.mu.Lock()
		delete(d.pendingWaitDelivery, key)
		d.mu.Unlock()
		return ""
	}
	// 本轮内后台 ks wait 刚收到答复/消息并秒退（当前已无运行中的 ks wait）：直接把正文内联带出，
	// 避免 Stop hook 只催促重挂 ks wait 导致答复漏读（R-431）。
	if ev.Tool != protocol.ToolCodex {
		if text := d.takePendingWaitDelivery(key, waitDeliverGrace); text != "" {
			return d.waitDeliveryStopReason(ev.Tool, key, text)
		}
	}
	// R-904：托管 agy ACP 已登记并由 daemon 接手受控压缩申请时，允许本轮跳过一次常驻 Stop 待命检查，让主轮完全空闲收尾后再执行裸 /compact。
	if d.consumeCompactStopExemption(ev, fullyIdleKnown, fullyIdle) {
		return ""
	}
	// 锁定在线（R-421）：锁定期内无论轻接入、无身份还是常驻身份，统一走 waitGrace + maxStopBlocks（2 次）兜底保护，不拦子代理。
	if _, locked := d.keepOnlineUntil(key, time.Now()); locked {
		return d.keepOnlineGuard(ev, key)
	}
	d.mu.Lock()
	role := d.roles[key]
	if role != roles.Lite && !roles.Resident(role) {
		if seq, parked := d.activeWaitLocked(key); parked {
			d.markWaitParkedLocked(key, seq)
			d.mu.Unlock()
			return ""
		}
		d.mu.Unlock()
		return ""
	}
	d.mu.Unlock()
	if role == roles.Lite {
		return d.liteGuard(ev, key)
	}
	deadline := time.Now().Add(waitGrace)
	deliverCap := deadline.Add(waitDeliverGrace)
	for {
		now := time.Now()
		d.mu.Lock()
		if ev.Tool != protocol.ToolCodex {
			if text := d.popPendingWaitDeliveryLocked(key); text != "" {
				d.mu.Unlock()
				return d.waitDeliveryStopReason(ev.Tool, key, text)
			}
		}
		seq, parked := d.activeWaitLocked(key)
		delivering := ev.Tool != protocol.ToolCodex && d.waitDelivering[key] > 0
		n := d.stopBlocks[key]
		if parked {
			d.markWaitParkedLocked(key, seq)
			d.mu.Unlock()
			return ""
		}
		if now.After(deadline) && (!delivering || !now.Before(deliverCap)) {
			if n >= maxStopBlocks {
				delete(d.stopBlocks, key)
				d.mu.Unlock()
				d.log.Info("常驻会话多次未挂 ks wait，放行结束", "session", key)
				return ""
			}
			d.stopBlocks[key] = n + 1
			d.mu.Unlock()
			return residentReason(ev.Tool, role)
		}
		d.mu.Unlock()
		if delivering {
			time.Sleep(20 * time.Millisecond)
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// keepOnlineUntil 返回会话 key 当前仍在生效的锁定在线截止时间（R-421）。
func (d *Daemon) keepOnlineUntil(key string, now time.Time) (time.Time, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.keepOnlineUntilLocked(key, now)
}

func (d *Daemon) keepOnlineUntilLocked(key string, now time.Time) (time.Time, bool) {
	until, ok := d.keepOnline[key]
	if !ok || !until.After(now) {
		return time.Time{}, false
	}
	return until, true
}

// keepOnlineGuard：锁定在线会话结束一轮时（R-421），未挂 ks wait 统一拦下提示待命，保留连续 2 次放行兜底。
func (d *Daemon) keepOnlineGuard(ev protocol.Event, key string) string {
	deadline := time.Now().Add(waitGrace)
	deliverCap := deadline.Add(waitDeliverGrace)
	for {
		now := time.Now()
		d.mu.Lock()
		if ev.Tool != protocol.ToolCodex {
			if text := d.popPendingWaitDeliveryLocked(key); text != "" {
				d.mu.Unlock()
				return d.waitDeliveryStopReason(ev.Tool, key, text)
			}
		}
		seq, parked := d.activeWaitLocked(key)
		delivering := ev.Tool != protocol.ToolCodex && d.waitDelivering[key] > 0
		until, locked := d.keepOnlineUntilLocked(key, now)
		n := d.stopBlocks[key]
		if parked {
			d.markWaitParkedLocked(key, seq)
			d.mu.Unlock()
			return ""
		}
		if !locked {
			d.mu.Unlock()
			return ""
		}
		if now.After(deadline) && (!delivering || !now.Before(deliverCap)) {
			if n >= maxStopBlocks {
				delete(d.stopBlocks, key)
				d.mu.Unlock()
				d.log.Info("锁定在线会话多次未挂 ks wait，放行结束", "session", key)
				return ""
			}
			d.stopBlocks[key] = n + 1
			d.mu.Unlock()
			return keepOnlineReason(ev.Tool, until, now)
		}
		d.mu.Unlock()
		if delivering {
			time.Sleep(20 * time.Millisecond)
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func keepOnlineReason(tool string, until, now time.Time) string {
	how := "在后台运行 ks wait（Bash 工具设 run_in_background，工具超时设得比单次待命时长长）"
	switch tool {
	case protocol.ToolCodex:
		how = "在前台运行 ks wait"
	case protocol.ToolAgy:
		how = "在后台运行 ks wait（run_command 设 WaitMsBeforeAsync=500 且 BypassSandbox=true）"
	}
	return "[Kitestring] 用户已将本会话锁定在线（至 " + formatLocalDeadline(until, now) + "）：先" + how + "挂起待命，再结束本轮。用户的需求、答复、留言会在你待命时送达；到期或用户取消锁定后恢复原规则。"
}

func formatLocalDeadline(until, now time.Time) string {
	u, n := until.Local(), now.Local()
	clock := u.Format("15:04")
	if u.Year() == n.Year() && u.YearDay() == n.YearDay() {
		return clock
	}
	if u.Year() == n.Year() {
		return fmt.Sprintf("%d 月 %d 日 %s", u.Month(), u.Day(), clock)
	}
	return fmt.Sprintf("%d 年 %d 月 %d 日 %s", u.Year(), u.Month(), u.Day(), clock)
}

// liteGuard：轻接入会话结束一轮时（R-359），没挂着 ks wait 就拦下一次，提示挂一轮再结束；
// 同一轮只提醒一次，这一轮已等到超时的不再拦（不续挂）。不做常驻：不反复拦，也不算空等下线。
func (d *Daemon) liteGuard(ev protocol.Event, key string) string {
	if ev.AgentID != "" {
		return "" // 子任务结束不算这一轮结束
	}
	deadline := time.Now().Add(waitGrace)
	deliverCap := deadline.Add(waitDeliverGrace)
	for {
		now := time.Now()
		d.mu.Lock()
		if ev.Tool != protocol.ToolCodex {
			if text := d.popPendingWaitDeliveryLocked(key); text != "" {
				d.mu.Unlock()
				return d.waitDeliveryStopReason(ev.Tool, key, text)
			}
		}
		seq, parked := d.activeWaitLocked(key)
		delivering := ev.Tool != protocol.ToolCodex && d.waitDelivering[key] > 0
		state := d.liteRound[key]
		if parked {
			d.markWaitParkedLocked(key, seq)
			d.mu.Unlock()
			return ""
		}
		if state != "" {
			d.mu.Unlock()
			return ""
		}
		if now.After(deadline) && (!delivering || !now.Before(deliverCap)) {
			d.liteRound[key] = "reminded"
			d.mu.Unlock()
			return liteReason(ev.Tool)
		}
		d.mu.Unlock()
		if delivering {
			time.Sleep(20 * time.Millisecond)
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// liteEndWait 记下轻接入会话这一轮 ks wait 的结果（R-359）：等到答复的清掉记录（处理完再结束时还挂一轮），
// 超时的记为 timeout（结束时不再拦、不续挂）。
func (d *Daemon) liteEndWait(key, reason string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.roles[key] != roles.Lite {
		return
	}
	switch reason {
	case "delivered":
		delete(d.liteRound, key)
	case "timeout":
		d.liteRound[key] = "timeout"
	}
}

func liteReason(tool string) string {
	how := "在后台运行 ks wait（Bash 工具设 run_in_background，工具超时设得比单次待命时长长）"
	switch tool {
	case protocol.ToolCodex:
		how = "在前台运行 ks wait"
	case protocol.ToolAgy:
		how = "在后台运行 ks wait（run_command 设 WaitMsBeforeAsync=500 且 BypassSandbox=true）"
	}
	return "[Kitestring] 轻接入：结束本轮前" + how + "，挂一轮等发给你的答复和消息（你提的决策被答复、发给你的团队消息），然后结束本轮。到了会唤醒你继续；超时就结束本轮，不再续挂。"
}

// emitBlockedStopReply 在 Stop 被常驻守卫或停下提醒拦下时立即持久化可见正文，绝不留在内存待吞（R-909）。
//   - 先同步扫描本会话 transcript，优先用真实 source_id 与源时间上报；
//   - 若无 transcript 或 transcript 中尚未出现相同正文，立即补发 stop_blocked 来源的 EventLiveMessage；
//   - EventLiveMessage 不改变会话状态（不闪「等你回复」），且不受后续 UserPromptSubmit、ks wait 或重启影响。
func (d *Daemon) emitBlockedStopReply(ev protocol.Event) {
	if ev.AgentID != "" {
		return
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	if d.liveMsgs != nil {
		d.liveMsgs.scanKeyNow(key)
	}
	reply := strings.TrimSpace(ev.Reply)
	if reply == "" {
		return
	}
	if d.liveMsgs != nil && d.liveMsgs.consumeRecentFinal(key, reply) {
		return
	}
	at := ev.Time.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	liveEv := protocol.Event{
		ID:        eventID(),
		Time:      at,
		Tool:      ev.Tool,
		Name:      protocol.EventLiveMessage,
		SessionID: ev.SessionID,
		Cwd:       ev.Cwd,
		Client:    ev.Client,
		Model:     ev.Model,
		TurnID:    ev.TurnID,
		Instance:  ev.Instance,
		Reply:     summary.Truncate(reply, protocol.ReplyMax),
		MsgPhase:  protocol.MsgPhaseFinal,
		MsgOrigin: protocol.MsgOriginStopBlocked,
	}
	if d.q != nil {
		if err := d.q.pushEvent(liveEv); err != nil {
			d.log.Warn("上报被拦 Stop 可见正文失败", "session", key, "err", err)
			return
		}
		d.wake()
	}
}

func residentReason(tool, role string) string {
	how := "在后台运行 ks wait（Bash 工具设 run_in_background，工具超时设得比等待时间长）"
	switch tool {
	case protocol.ToolCodex:
		how = "在前台运行 ks wait"
	case protocol.ToolAgy:
		how = "在后台运行 ks wait（run_command 设 WaitMsBeforeAsync=500 且 BypassSandbox=true）"
	}
	return "[Kitestring] 你是本项目的" + roles.Display(role) + "会话，需要常驻在线：先" + how + "挂起待命，再结束本轮。用户的需求、答复、留言会在你待命时送达。"
}

// resident：会话是否要求常驻在线。
func (d *Daemon) resident(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return roles.Resident(d.roles[key])
}

// 同一对话在多个终端同时运行（R-70）：以你最近发消息（或最近启动 / 恢复）的终端为准，
// 只有它领活（需求、答复、留言的送达，ks wait）；较早的终端被提醒一次，之后不再收到送达。

const staleText = "[Kitestring] 这个对话已经在另一个终端里继续了，本终端不再接收需求、答复和留言。请不要在这里继续改代码或提交，告诉用户关掉本终端，或在这里重新发一条消息把对话接回来。"

// noteInstance 登记事件所属终端，返回它是否是较早的终端（不领活）。
func (d *Daemon) noteInstance(key string, ev protocol.Event) bool {
	if ev.Instance == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	cur := d.latest[key]
	if cur == "" || cur == ev.Instance || ev.Name == "SessionStart" || (ev.Name == "UserPromptSubmit" && ev.Source != protocol.SourceAuto) {
		d.latest[key] = ev.Instance
		delete(d.staleWarn, ev.Instance)
		return false
	}
	return true
}

// isStale：该终端是否已被同一对话的更新终端取代。
func (d *Daemon) isStale(key, inst string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	cur := d.latest[key]
	return cur != "" && cur != inst
}

// staleNote：较早终端第一次触发 hook 时的提醒；之后返回空串。
func (d *Daemon) staleNote(inst string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.staleWarn[inst] {
		return ""
	}
	d.staleWarn[inst] = true
	return staleText + "\n"
}

// stopReminderDelivered：会话有已送达的停下提醒（R-291），即正在停下、已知道要收尾。
func (d *Daemon) stopReminderDelivered(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, dec := range d.decisions {
		if dec.SessionKey == key && dec.Kind == "role" && dec.Question == protocol.StopQuestion && (dec.Delivered || d.q.wasDelivered(dec.ID, key)) {
			return true
		}
	}
	return false
}

// stopNotice：会话这一轮结束（Stop）时，如果有还没送达的停下提醒（R-291），
// 拦下结束并把提醒作为理由送达，返回提醒文字；没有时返回空串。运行中的会话就这样在本轮结束时收到，不论身份；DSH 由插件待命接住，不在这里拦。
func (d *Daemon) stopNotice(ev protocol.Event) string {
	if ev.Name != "Stop" || ev.Tool == protocol.ToolDSH || ev.AgentID != "" {
		return ""
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	d.mu.Lock()
	var hit []protocol.Decision
	for _, dec := range d.decisions {
		if dec.SessionKey == key && dec.Kind == "role" && dec.Question == protocol.StopQuestion && !dec.Delivered && !d.q.wasDelivered(dec.ID, key) {
			hit = append(hit, dec)
		}
	}
	d.mu.Unlock()
	if len(hit) == 0 {
		return ""
	}
	now := time.Now().UTC()
	ds := make([]protocol.Delivery, 0, len(hit))
	for _, dec := range hit {
		ds = append(ds, protocol.Delivery{DecisionID: dec.ID, SessionKey: key, TurnID: "stop-hook", Time: now})
	}
	if err := d.q.pushDeliveries(ds); err != nil {
		d.log.Warn("记录停下提醒送达失败", "err", err)
	}
	d.handleCompactCancel(protocol.CompactCancelReq{SessionKey: key, Reason: "会话已收到停下提醒，停止意图优先，已取消压缩申请"})
	d.wake()
	return "[Kitestring] " + hit[len(hit)-1].Answer
}
