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
)

// stopGuard 返回拦下结束的理由；不需要拦时返回空串。对每个 hook 事件调用。
func (d *Daemon) stopGuard(ev protocol.Event) string {
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	if ev.Name == "UserPromptSubmit" {
		d.mu.Lock()
		delete(d.stopBlocks, key)
		if ev.Source != protocol.SourceAuto {
			delete(d.liteRound, key) // 你发了新消息：新的一轮，结束时再挂一轮 ks wait（R-359）；ks wait 结束带来的自动消息不算
		}
		d.mu.Unlock()
		return ""
	}
	if ev.Name != "Stop" {
		return ""
	}
	// DSH 的待命在 Host 插件里，不需要（也不能）用 ks wait 证明在线，Stop 一律放行。
	if ev.Tool == protocol.ToolDSH {
		return ""
	}
	// 锁定在线（R-421）：锁定期内无论轻接入、无身份还是常驻身份，统一走 waitGrace + maxStopBlocks（2 次）兜底保护，不拦子代理。
	if ev.AgentID == "" {
		if _, locked := d.keepOnlineUntil(key, time.Now()); locked {
			return d.keepOnlineGuard(ev, key)
		}
	}
	d.mu.Lock()
	role := d.roles[key]
	d.mu.Unlock()
	if role == roles.Lite {
		return d.liteGuard(ev, key)
	}
	if !roles.Resident(role) {
		return ""
	}
	for deadline := time.Now().Add(waitGrace); ; {
		d.mu.Lock()
		_, parked := d.waiting[key]
		n := d.stopBlocks[key]
		if parked {
			d.mu.Unlock()
			return ""
		}
		if time.Now().After(deadline) {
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
		time.Sleep(100 * time.Millisecond)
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
	for deadline := time.Now().Add(waitGrace); ; {
		now := time.Now()
		d.mu.Lock()
		_, parked := d.waiting[key]
		until, locked := d.keepOnlineUntilLocked(key, now)
		n := d.stopBlocks[key]
		if parked || !locked {
			d.mu.Unlock()
			return ""
		}
		if now.After(deadline) {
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
		time.Sleep(100 * time.Millisecond)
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
	for deadline := time.Now().Add(waitGrace); ; {
		d.mu.Lock()
		_, parked := d.waiting[key]
		state := d.liteRound[key]
		if parked || state != "" {
			d.mu.Unlock()
			return ""
		}
		if time.Now().After(deadline) {
			d.liteRound[key] = "reminded"
			d.mu.Unlock()
			return liteReason(ev.Tool)
		}
		d.mu.Unlock()
		time.Sleep(100 * time.Millisecond)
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

// holdReply 留下被拦下的那次结束时的回复（R-109）。
func (d *Daemon) holdReply(ev protocol.Event) {
	if ev.Reply == "" {
		return
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	d.mu.Lock()
	defer d.mu.Unlock()
	if prev := d.heldReply[key]; prev != "" {
		ev.Reply = prev + "\n\n" + ev.Reply
	}
	d.heldReply[key] = summary.Truncate(ev.Reply, protocol.ReplyMax)
}

// mergeHeldReply 在这一轮真正结束时把留下的回复并到前面；你发新消息时丢弃（那一轮已经过去了）。
func (d *Daemon) mergeHeldReply(ev *protocol.Event) {
	if ev.Name != "Stop" && ev.Name != "UserPromptSubmit" {
		return
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	d.mu.Lock()
	held := d.heldReply[key]
	delete(d.heldReply, key)
	d.mu.Unlock()
	if held == "" || ev.Name != "Stop" {
		return
	}
	ev.Reply = summary.Truncate(strings.TrimSpace(held+"\n\n"+ev.Reply), protocol.ReplyMax)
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

// stopNotice：会话这一轮结束（Stop）时，如果有还没送达的停下提醒（R-291），拦下结束并把提醒作为理由送达，返回提醒文字；
// 没有时返回空串。运行中的会话就这样在本轮结束时收到，不论身份；DSH 由插件待命接住，不在这里拦。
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
	for _, dec := range hit {
		if err := d.q.pushDelivery(protocol.Delivery{DecisionID: dec.ID, SessionKey: key, TurnID: "stop-hook", Time: now}); err != nil {
			d.log.Warn("记录停下提醒送达失败", "err", err)
		}
	}
	d.wake()
	return "[Kitestring] " + hit[len(hit)-1].Answer
}
