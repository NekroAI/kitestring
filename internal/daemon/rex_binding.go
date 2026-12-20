package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/roles"
)

// 识别 macOS /var 与 /private/var 等指向同一目录的别名。
func sameRexDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(devicePath(a)) == filepath.Clean(devicePath(b)) {
		return true
	}
	x, err := os.Stat(a)
	if err != nil {
		return false
	}
	y, err := os.Stat(b)
	return err == nil && os.SameFile(x, y)
}

func (r *rexRuntime) pendingWriterLocked(cwd string) bool {
	for _, l := range r.state.Launches {
		if !l.ReadOnly && l.Role != roles.Lite && !l.Bound && !l.TimedOut && time.Since(l.Created) < rexBindTimeout && sameRexDir(l.Cwd, cwd) {
			return true
		}
	}
	return false
}

func (d *Daemon) pendingRexWriter(cwd string) bool {
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	d.rex.loadLocked()
	return d.rex.pendingWriterLocked(cwd)
}

// 首次决定是否隔离目录与预留在同一把锁下完成。先查请求，避免重放时多建工作树。
func (d *Daemon) reserveRex(q protocol.StartSessionReq, cwd string) (*rexLaunch, *protocol.StartSessionResult) {
	if q.ReqID == "" {
		res := rexFail(q, q.Tool, cwd, false, "缺少开启请求编号")
		return nil, &res
	}
	r := &d.rex
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loadLocked()
	for _, l := range r.state.Launches {
		if l.ReqID != q.ReqID || time.Since(l.Created) > rexLaunchKeep {
			continue
		}
		if l.started != nil {
			started := l.started
			r.mu.Unlock()
			<-started
			r.mu.Lock()
			if r.state.Launches[l.LaunchID] != l {
				res := rexFail(q, q.Tool, cwd, false, "上一次开启失败")
				return nil, &res
			}
		}
		res := l.resultLocked()
		if l.Tool != q.Tool || l.ProjectID != q.ProjectID || l.Role != q.Role || (l.OriginalCwd != "" && !sameRexDir(l.OriginalCwd, cwd)) {
			res = rexFail(q, q.Tool, cwd, false, "开启请求与先前记录不一致")
		} else if l.spawning || (!l.Bound && l.RexSession == "") {
			res = rexFail(q, q.Tool, cwd, false, "已有相同请求，请先核对 Rex 终端")
		}
		return nil, &res
	}
	fullAccess := q.Tool == protocol.ToolCodex && q.CodexFullAccess && !q.ReadOnly && !strings.EqualFold(strings.TrimSpace(q.Mode), protocol.SessionModePlan)
	l := &rexLaunch{LaunchID: q.ReqID, ReqID: q.ReqID, Tool: q.Tool, ProjectID: q.ProjectID, Role: q.Role,
		Cwd: cwd, OriginalCwd: cwd, ReadOnly: q.ReadOnly, FullAccess: fullAccess, Created: time.Now(), done: make(chan struct{}), spawning: true, started: make(chan struct{}),
		isolate: r.pendingWriterLocked(cwd)}
	if q.Tool == protocol.ToolClaude {
		l.ExpectSID = newUUID()
	}
	r.state.Launches[l.LaunchID] = l
	return l, nil
}

func (d *Daemon) finishReservation(l *rexLaunch) {
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	if l.started != nil {
		close(l.started)
		l.started = nil
	}
	if l.spawning {
		delete(d.rex.state.Launches, l.LaunchID)
		d.rex.saveLocked()
	}
}

func (l *rexLaunch) resultLocked() protocol.StartSessionResult {
	res := protocol.StartSessionResult{ReqID: l.ReqID, OK: true, Tool: l.Tool, ActualCwd: l.Cwd, WorktreeCreated: l.WorktreeCreated, Launch: protocol.LaunchRex, LaunchID: l.LaunchID, Terminal: l.Terminal, FullAccess: l.FullAccess, Stage: protocol.StageTerminal}
	if l.Bound {
		res.Stage, res.SessionKey, res.ConversationID = protocol.StageOnline, l.SessionKey, l.CID
	} else if l.TimedOut {
		res.Stage = protocol.StageNeedsUser
	} else if l.ExpectSID != "" {
		res.SessionKey, res.ConversationID = protocol.SessionKey(l.Tool, l.ExpectSID), l.ExpectSID
	}
	return res
}

func (l *rexLaunch) bindLocked(sid, inst string) {
	l.Bound = true
	l.CID = sid
	l.SessionKey = protocol.SessionKey(l.Tool, sid)
	if inst != "" {
		l.Instance = inst
	}
	close(l.done)
}

func (l *rexLaunch) messageLocked() protocol.Envelope {
	b := &protocol.LaunchBound{ReqID: l.ReqID, LaunchID: l.LaunchID, Tool: l.Tool, OK: l.Bound, Stage: protocol.StageOnline, SessionKey: l.SessionKey, ConversationID: l.CID, ProjectID: l.ProjectID, Role: l.Role, Cwd: l.Cwd, Terminal: l.Terminal, FullAccess: l.FullAccess}
	if !l.Bound {
		b.Stage = protocol.StageNeedsUser
		b.Error = "终端已开出，会话尚未连接。请在目标设备检查工作区信任、登录、权限和纸鸢 hooks"
	}
	return protocol.Envelope{Type: protocol.MsgLaunchBound, LaunchBound: b}
}

func (d *Daemon) watchRexIfNeededLocked(l *rexLaunch) {
	if l.watching || l.Bound || l.TimedOut || !l.returned {
		return
	}
	if !d.goWatch(func() { d.watchRexBind(l) }) {
		return
	}
	l.watching = true
}

func (d *Daemon) watchRexBind(l *rexLaunch) {
	timer := time.NewTimer(time.Until(l.Created.Add(rexBindTimeout)))
	defer timer.Stop()
	select {
	case <-l.done:
		return
	case <-d.closedCh:
		return
	case <-timer.C:
	}
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	if l.Bound || l.TimedOut || d.isClosed() {
		return
	}
	l.TimedOut = true
	d.rex.saveLocked()
	d.sendDirect(l.messageLocked())
}

func (d *Daemon) noteRexLaunchHook(req protocol.HookRequest, ev protocol.Event) {
	lid := strings.TrimSpace(req.Env[relay.LaunchIDEnv])
	if lid == "" || ev.AgentID != "" || ev.SessionID == "" {
		return
	}
	d.rex.mu.Lock()
	d.rex.loadLocked()
	l := d.rex.state.Launches[lid]
	if l == nil || l.Tool != ev.Tool {
		d.rex.mu.Unlock()
		return
	}
	block := req.Env["REX_BLOCK"]
	// 已绑定的 Rex 会话后续 hook 顺带补全/刷新实例标识（R-902，不改变绑定会话）。
	if l.Bound {
		if l.CID == ev.SessionID && ev.Instance != "" && l.Instance != ev.Instance && (l.BlockID == "" || l.BlockID == block) {
			l.Instance = ev.Instance
			_ = d.rex.saveLocked()
		}
		d.rex.mu.Unlock()
		return
	}
	if (ev.Name != "SessionStart" && ev.Name != "UserPromptSubmit") || time.Since(l.Created) > rexLaunchKeep || (l.ExpectSID != "" && ev.SessionID != l.ExpectSID) || !sameRexDir(l.Cwd, ev.Cwd) {
		d.rex.mu.Unlock()
		return
	}
	if l.spawning {
		// hook 可能先于 rex new 的 JSON 返回，不能在 hook 内等待外部命令。
		if l.early == nil {
			l.early = make(map[string]earlyBind)
		}
		if block != "" && l.early[block].sid == "" {
			l.early[block] = earlyBind{sid: ev.SessionID, inst: ev.Instance}
		}
		d.rex.mu.Unlock()
		return
	}
	if l.BlockID != "" && l.BlockID != block {
		d.rex.mu.Unlock()
		return
	}
	l.bindLocked(ev.SessionID, ev.Instance)
	d.rex.saveLocked()
	b := l.messageLocked()
	send := l.returned
	d.rex.mu.Unlock()
	if !l.ReadOnly && l.Role != roles.Lite {
		d.markWriteDirOccupied(l.Cwd, l.SessionKey)
	}
	if send {
		d.sendDirect(b)
	}
}

// rexBoundCodex 返回已准确绑定到当前 Rex 终端的 Codex 启动记录副本（R-902）。
func (d *Daemon) rexBoundCodex(key string) (*rexLaunch, bool) {
	if !strings.HasPrefix(key, protocol.ToolCodex+":") {
		return nil, false
	}
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	d.rex.loadLocked()
	var best *rexLaunch
	for _, l := range d.rex.state.Launches {
		if l == nil || !l.Bound || l.Tool != protocol.ToolCodex || l.SessionKey != key || !relay.IsStrictUUID(l.CID) {
			continue
		}
		if best == nil || l.Created.After(best.Created) {
			best = l
		}
	}
	if best == nil {
		return nil, false
	}
	cp := *best
	return &cp, true
}

// isRexCodexFullAccess 判断该会话是否为本机以完整访问权限启动的 Rex Codex 会话。
func (d *Daemon) isRexCodexFullAccess(key string) bool {
	if !strings.HasPrefix(key, protocol.ToolCodex+":") {
		return false
	}
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	d.rex.loadLocked()
	var best *rexLaunch
	for _, l := range d.rex.state.Launches {
		if l == nil || !l.Bound || l.Tool != protocol.ToolCodex || l.SessionKey != key {
			continue
		}
		if best == nil || l.Created.After(best.Created) {
			best = l
		}
	}
	return best != nil && best.FullAccess
}

// direct 只是内存队列，只有 Hub 确认写入才停止重发。
func (d *Daemon) ackRexBinds(ids []string) {
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	changed := false
	for _, id := range ids {
		if l := d.rex.state.Launches[id]; l != nil && l.Bound && !l.Acked {
			l.Acked = true
			changed = true
		}
	}
	if changed {
		d.rex.saveLocked()
	}
}

func (d *Daemon) resendRexBinds() {
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	d.rex.loadLocked()
	for _, l := range d.rex.state.Launches {
		if time.Since(l.Created) > rexLaunchKeep {
			continue
		}
		d.watchRexIfNeededLocked(l)
		if l.returned && l.Bound && !l.Acked {
			d.sendDirect(l.messageLocked())
		}
	}
}
