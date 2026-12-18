package daemon

import (
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 托管 agy 会话补发 Stop（R-710）。
//
// Hub 只在收到 Stop 时把会话从「运行中」转回待命。托管 agy 的 Stop 平时来自 agy 自己的 Stop hook，
// 但有些结束方式 agy 不触发 hook（如只读会话的工具被拒后模型直接结束本轮），会话就一直显示运行中，
// 直到进程退出补发 SessionEnd。这里在 session/prompt 返回时核对：本轮 hub 还没收到过 Stop，就由 daemon 补一条。
//
// 去重不依赖到达顺序：
//   - agy 的 Stop hook 是同步的（ks hook 等 daemon 应答，agy 等 hook 结束才收尾本轮），hook 请求一定先到 daemon，
//     prompt 才返回。daemon 在 hook 请求进门时记「在途」，真正上送 Stop/Interrupt 时记「已见」；
//   - prompt 返回时先看本轮是否已见；没见到就等一个短宽限期（hook 进程起得慢、或 hook 超时后 daemon 仍在处理时，
//     在途的会在这期间落定），在途的最多等 managedStopMaxWait；
//   - 等待期间若会话又开始了新的一轮，不再补发（新一轮的事件会接着更新状态）。
const (
	defaultManagedStopGrace   = time.Second
	defaultManagedStopMaxWait = 10 * time.Second
	managedStopPoll           = 50 * time.Millisecond
)

// isAgyTopStopEvent 判断是否为 agy 顶层会话（非子代理）的结束事件。
func isAgyTopStopEvent(ev protocol.Event) bool {
	return ev.Tool == protocol.ToolAgy && ev.AgentID == "" && (ev.Name == "Stop" || ev.Name == "Interrupt")
}

// agyStopBegin 记一次进门的 agy Stop hook（在途）。
func (d *Daemon) agyStopBegin(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.agyStopInflight == nil {
		d.agyStopInflight = map[string]int{}
	}
	d.agyStopInflight[key]++
}

// agyStopEnd 结束一次 agy Stop hook 的处理；pushed 表示 Stop/Interrupt 已上送 hub（被拦下继续的不算）。
func (d *Daemon) agyStopEnd(key string, pushed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.agyStopInflight != nil {
		if d.agyStopInflight[key] <= 1 {
			delete(d.agyStopInflight, key)
		} else {
			d.agyStopInflight[key]--
		}
	}
	if pushed {
		if d.agyStopSeq == nil {
			d.agyStopSeq = map[string]uint64{}
		}
		d.agyStopSeq[key]++
	}
}

// agyStopState 返回会话已上送的 Stop 计数与在途的 Stop hook 数。
func (d *Daemon) agyStopState(key string) (seq uint64, inflight int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.agyStopSeq[key], d.agyStopInflight[key]
}

// agyRoundBegin 记下 agy 顶层一个新回合开始时的 Stop 计数（R-749）。
func (d *Daemon) agyRoundBegin(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.agyRoundBase == nil {
		d.agyRoundBase = map[string]uint64{}
	}
	d.agyRoundBase[key] = d.agyStopSeq[key]
}

// agyRoundStart 返回 agy 顶层最近一个回合开始时的 Stop 计数；没记过时 ok 为 false。
func (d *Daemon) agyRoundStart(key string) (base uint64, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	base, ok = d.agyRoundBase[key]
	return base, ok
}

// awaitAgyHookStop 在 prompt 返回后判断本轮 hub 是否已（或即将）收到 agy hook 的 Stop。
// base 是本次 prompt 开始时的 Stop 计数。一次 prompt 里 agy 可能跑了多个回合（后台任务通知、ks wait 送来的消息都会开新回合，
// 每个回合各自发 Stop），前面回合上送过的 Stop 不能算作最后一个回合的结束：基准取 base 与最后一个回合开始时计数的较大者（R-749）。
// 返回 true 表示不用补发。
func (d *Daemon) awaitAgyHookStop(mp *managedProc, key string, base uint64) bool {
	grace, maxWait := d.managedStopGrace, d.managedStopMaxWait
	if grace <= 0 {
		grace = defaultManagedStopGrace
	}
	if maxWait < grace {
		maxWait = defaultManagedStopMaxWait
		if maxWait < grace {
			maxWait = grace
		}
	}
	start := time.Now()
	for {
		seq, inflight := d.agyStopState(key)
		if rb, ok := d.agyRoundStart(key); ok && rb > base {
			base = rb
		}
		if seq != base {
			return true
		}
		if d.isShuttingDown() {
			return true
		}
		mp.mu.Lock()
		busy := mp.inTurn
		alive := mp.acp != nil && mp.acp.Alive()
		mp.mu.Unlock()
		if busy || !alive {
			// 又开始了新的一轮，或进程已退出（退出由 SessionEnd 收尾）：不补发
			return true
		}
		el := time.Since(start)
		if el >= maxWait || (el >= grace && inflight == 0) {
			return false
		}
		time.Sleep(managedStopPoll)
	}
}

// fillManagedAgyStop 在本轮 hub 没收到 agy hook 的 Stop 时补发一条（R-710）。
func (d *Daemon) fillManagedAgyStop(mp *managedProc, base uint64, reply string) {
	mp.mu.Lock()
	key, convID, cwd, mode := mp.sessionKey, mp.convID, mp.cwd, mp.mode
	mp.mu.Unlock()
	if key == "" || d.awaitAgyHookStop(mp, key, base) {
		return
	}
	ev := protocol.Event{
		ID:        eventID(),
		Time:      time.Now().UTC(),
		Tool:      protocol.ToolAgy,
		Name:      "Stop",
		SessionID: convID,
		Cwd:       cwd,
		PermMode:  mode,
		Reply:     reply,
		LastReply: reply,
	}
	if d.liveMsgs != nil {
		d.liveMsgs.scanKeyNow(key)
	}
	d.mu.Lock()
	tp := ""
	if info := d.sessions[key]; info != nil {
		tp = info.transcript
	}
	d.finishAgyStopLocked(key, tp)
	d.mu.Unlock()
	ev.Tools = d.toolsForEvent(key)
	d.log.Info("托管 agy 会话本轮结束未收到 Stop，补发", "session", key)
	d.enqueueManagedEvent(ev)
}
