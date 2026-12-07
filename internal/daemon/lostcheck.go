package daemon

import (
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 设备重新连接后核对 Hub 标为失联的会话（R-674）。
//
// Hub 在设备断开超过宽限期后把设备上没结束的会话都标成失联；重连时随 MsgSessions 下发这些会话（Lost = true）。
// 本机逐条核对，只认明确的存活判断，不按时长猜：
//   - 纸鸢托管会话由本 daemon 托管中（agy acp 进程在 / Codex 进程号 + 启动时间对得上）→ 还在；
//   - 记着终端实例（进程号@启动时间）：最新或较早实例的进程还在 → 还在；最新实例的进程已不在 → 已不在；
//   - 其余（没有实例记录）判断不了，不回，Hub 保持失联。
//
// 还在的回 MsgLostAlive，Hub 恢复成失联前的状态；已不在的补发 SessionEnd（reason = lost_gone），走事件收掉，时间线写明原因。

// lostRecoverWait：等重启后接回托管会话的最长时间；超时照常核对（接回失败的托管会话按已不在处理）。
var lostRecoverWait = 2 * time.Minute

func (d *Daemon) markRecovered() {
	d.recoveredOnce.Do(func() { close(d.recovered) })
}

// queueLostCheck 记下待核对的失联会话，有新的返回 true。
func (d *Daemon) queueLostCheck(list []protocol.SessionInstance) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	added := false
	for _, x := range list {
		if !x.Lost || x.Key == "" {
			continue
		}
		if d.lostPending == nil {
			d.lostPending = map[string]protocol.SessionInstance{}
		}
		d.lostPending[x.Key] = x
		added = true
	}
	return added
}

// lostPendingAny：这组会话里有没有还在等失联核对的。
func (d *Daemon) lostPendingAny(keys map[string]bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for k := range keys {
		if _, ok := d.lostPending[k]; ok {
			return true
		}
	}
	return false
}

// checkLostAfterRecover 等接回托管会话做完再核对。
func (d *Daemon) checkLostAfterRecover() {
	select {
	case <-d.recovered:
	case <-time.After(lostRecoverWait):
	}
	d.checkLost(instanceAlive)
}

// lostVerdict 是一条失联会话的核对结果。
type lostVerdict int

const (
	lostUnknown lostVerdict = iota
	lostAlive
	lostGone
)

// judgeLost 核对一条失联会话是否还在（alive 判断“进程号@启动时间”对应的进程是否还在）。
func (d *Daemon) judgeLost(x protocol.SessionInstance, alive func(string) bool) lostVerdict {
	if d.hasActiveManaged(x.Key) {
		return lostAlive
	}
	if x.Instance != "" && alive(x.Instance) {
		return lostAlive
	}
	if x.PrevInstance != "" && alive(x.PrevInstance) {
		return lostAlive // 较早打开的终端还在：会话没走，保守保留
	}
	if x.Instance != "" {
		return lostGone
	}
	return lostUnknown
}

// checkLost 核对全部待核对的失联会话：还在的回 Hub，已不在的补发结束，判断不了的不动。
func (d *Daemon) checkLost(alive func(string) bool) {
	d.mu.Lock()
	list := make([]protocol.SessionInstance, 0, len(d.lostPending))
	for _, x := range d.lostPending {
		list = append(list, x)
	}
	d.mu.Unlock()
	var keep []string
	for _, x := range list {
		switch d.judgeLost(x, alive) {
		case lostAlive:
			keep = append(keep, x.Key)
		case lostGone:
			tool, sid, ok := strings.Cut(x.Key, ":")
			if !ok {
				break
			}
			ev := protocol.Event{ID: eventID(), Time: time.Now().UTC(), Tool: tool, Name: "SessionEnd", SessionID: sid, Reason: protocol.EndLostGone, Instance: x.Instance}
			if err := d.q.pushEvent(ev); err != nil {
				d.log.Warn("补发失联会话结束失败", "session", x.Key, "err", err)
				continue // 留在待核对里，下次重连再核对
			}
			d.log.Info("失联会话的进程已不在，补发会话结束", "session", x.Key)
			d.mu.Lock()
			d.dropSeededLocked(x.Instance, x.Key)
			d.mu.Unlock()
			d.endManagedRecord(x.Key) // 托管记录一并标为结束，重启后不再接回（R-677）
			d.wake()
		default:
			d.log.Info("失联会话无法核对是否还在，保持失联", "session", x.Key)
		}
		d.mu.Lock()
		if cur, ok := d.lostPending[x.Key]; ok && cur == x {
			delete(d.lostPending, x.Key)
		}
		d.mu.Unlock()
	}
	if len(keep) > 0 {
		d.sendDirect(protocol.Envelope{Type: protocol.MsgLostAlive, LostAlive: keep})
	}
}

// dropSeededLocked 从 Hub 下发的实例记录里去掉这个会话，checkInstances 不再替它补发结束。调用方持有 d.mu。
func (d *Daemon) dropSeededLocked(inst, key string) {
	ks := d.seeded[inst]
	out := ks[:0]
	for _, k := range ks {
		if k != key {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		delete(d.seeded, inst)
	} else {
		d.seeded[inst] = out
	}
}
