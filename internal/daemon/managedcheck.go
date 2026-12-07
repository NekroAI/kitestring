package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 纸鸢已记为结束的托管会话，后台服务重启后不再接回（R-677）。
//
// 本机托管记录（daemon.db managed_sessions）没标 ended 的，后台服务重启时都会被接回。两处补上：
//  1. daemon 自己补发会话结束（进程不在 / 失联核对已不在）时，同时把托管记录标为结束（endManagedRecord）；
//     重启接回还没做完时，定时核对不替正在接回的托管会话补发结束（awaitingRecover），免得把正在接回的会话收掉。
//  2. 已经被接回的：连上 Hub 且接回做完后，把本次启动接回的托管会话键发给 Hub（MsgManagedCheck），
//     Hub 只回其中明确记为已结束的（MsgManagedEnded），daemon 关掉这些会话自己开的进程并标记结束，时间线写明原因。
//     Hub 没有记录或还没结束的不回，照常保留；本次运行中新开的托管会话不在这批里，不受影响。

// noteRecoverKeys 记下这次启动要接回的托管会话（在接回协程开始前同步调用）。
func (d *Daemon) noteRecoverKeys(recs []managedSessionRec) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.recoverKeys == nil {
		d.recoverKeys = map[string]bool{}
	}
	for _, r := range recs {
		if r.SessionKey != "" {
			d.recoverKeys[r.SessionKey] = true
		}
	}
}

// dropRecoverKey：会话已结束或本次运行重新开了同一会话，不再归“重启接回的”这批。
func (d *Daemon) dropRecoverKey(key string) {
	d.mu.Lock()
	delete(d.recoverKeys, key)
	d.mu.Unlock()
}

// recovering：重启后接回托管会话是否还没做完。
func (d *Daemon) recovering() bool {
	if d.recovered == nil {
		return false
	}
	select {
	case <-d.recovered:
		return false
	default:
		return true
	}
}

// awaitingRecover：这个会话是本次启动要接回的托管会话，且接回还没做完。
func (d *Daemon) awaitingRecover(key string) bool {
	if !d.recovering() {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.recoverKeys[key]
}

// endManagedRecord：daemon 补发了会话结束（托管进程已不在），把本机托管记录一并标为结束，重启后不再接回。
// 仍在托管中的不动（调用方已核对过，这里再防一次）。
func (d *Daemon) endManagedRecord(key string) {
	if d.hasActiveManaged(key) {
		return
	}
	if _, ok := d.q.managedGet(key); !ok {
		return
	}
	d.closeManagedSession(key)
	d.log.Info("会话已补记结束，托管记录一并标为结束", "session", key)
}

// recoveredManagedKeys 返回本次启动接回、还没结束的托管会话键。
func (d *Daemon) recoveredManagedKeys() []string {
	d.mu.Lock()
	keys := make([]string, 0, len(d.recoverKeys))
	for k := range d.recoverKeys {
		keys = append(keys, k)
	}
	d.mu.Unlock()
	out := keys[:0]
	for _, k := range keys {
		if rec, ok := d.q.managedGet(k); ok && rec.State != "ended" {
			out = append(out, k)
		}
	}
	return out
}

// checkManagedAfterRecover：连上 Hub 后等接回做完，请 Hub 核对接回的托管会话是否已结束。
func (d *Daemon) checkManagedAfterRecover(ctx context.Context) {
	if d.recovered != nil {
		select {
		case <-d.recovered:
		case <-ctx.Done():
			return
		}
	}
	keys := d.recoveredManagedKeys()
	if len(keys) == 0 {
		return
	}
	d.sendDirect(protocol.Envelope{Type: protocol.MsgManagedCheck, ManagedKeys: keys})
}

// handleManagedEnded：Hub 回了接回的托管会话里已记为结束的，逐条关掉会话自己开的进程并标记结束。
// 只认本次启动接回的那批：本次运行中又开了同一会话的（dropRecoverKey 过）不动。
func (d *Daemon) handleManagedEnded(keys []string) {
	for _, key := range keys {
		d.mu.Lock()
		mine := d.recoverKeys[key]
		d.mu.Unlock()
		if !mine {
			continue
		}
		d.reapManaged(key)
	}
}

// reapManaged 关掉一条 Hub 已记为结束、却被接回的托管会话。
// 只关本 daemon 自己开的那个进程：agy 经本 daemon 持有的 acp 子进程句柄关闭（不会按进程号误伤别的进程）；
// Codex 由 endManagedSession 按进程号 + 启动时间核对后才结束。
// 真的关掉了进程才补发一条 SessionEnd（reason = managed_reaped），只为在时间线写明原因；Hub 上会话本来就已结束，不改结束时间。
func (d *Daemon) reapManaged(key string) {
	res := d.endManagedSession(key)
	d.dropRecoverKey(key)
	if res.Result == protocol.StopGone || res.Result == protocol.StopRefused {
		d.log.Info("纸鸢已记为结束的托管会话，本机进程已不在，托管记录标为结束", "session", key)
		return
	}
	d.log.Info("纸鸢已记为结束的托管会话被重启接回，已关闭", "session", key, "result", res.Result)
	tool, sid, ok := strings.Cut(key, ":")
	if !ok {
		return
	}
	ev := protocol.Event{ID: eventID(), Time: time.Now().UTC(), Tool: tool, Name: "SessionEnd", SessionID: sid, Reason: protocol.EndManagedReaped}
	if err := d.q.pushEvent(ev); err != nil {
		d.log.Warn("记录托管会话关闭原因失败", "session", key, "err", err)
		return
	}
	d.wake()
}

// awaitingRecoverAny：这组会话里有没有正在等重启接回的托管会话。
func (d *Daemon) awaitingRecoverAny(keys map[string]bool) bool {
	for k := range keys {
		if d.awaitingRecover(k) {
			return true
		}
	}
	return false
}
