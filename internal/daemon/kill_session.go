package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 远程结束会话进程（R-592）：
// 由 Hub 转来会话记录的终端实例（Instance + PrevInstance），daemon 当场重扫进程表：
// 1. 逐个核对 pid 与启动时间（ps lstart 原文 / Windows 创建时间）、校验是单个 CLI Agent 进程且非多会话宿主（IDE / App / app-server / daemon）；
// 2. 结束前先记录 Agent 现有后台子进程进 daemon.db，避免 Agent 退出后 Codex / agy 的后台命令来不及被扫入残留进程列表；
// 3. 如勾选同时关闭终端，先在发信号前读取 Agent 进程的 TMUX / TMUX_PANE 与进程树，校验安全边界：
//    - tmux：只关对应一格 pane，若该 pane 除 Agent 及其子进程外还有其他进程则保留终端；若 Agent 本身是 pane 启动命令则随进程自关；
//    - 非 tmux：仅当上级是交互式 shell 且其下无其他进程时发 SIGHUP 关闭；
//    - Windows：不关闭终端窗口，只结束会话进程；
// 4. 先发 SIGTERM（force=false）等最多 stopGrace，未退出返回 running 供用户确认强制结束（SIGKILL）；
// 5. 退出后清理本机实例登记并立即触发残留进程重扫上报。

type killSessionHooks struct {
	snap         func() ([]proc, error)
	envs         func([]proc) map[int]procEnv
	procEnv      func(pid int, keys ...string) map[string]string
	kill         func(pid int, force bool) error
	killShell    func(pid int) error
	tmuxPid      func(socket, pane string) (int, bool)
	tmuxKill     func(socket, pane string) error
	grace        time.Duration
	bgKillGrace  time.Duration
	shellGrace   time.Duration
	supportsTerm *bool
}

const shellCloseGrace = time.Second

func (d *Daemon) handleKillSession(req protocol.KillSession) {
	if req.Managed {
		// 纸鸢开的托管会话（R-656）：直接关掉托管进程，不核对终端实例、不叫醒会话
		res := d.endManagedSession(req.SessionKey)
		res.ReqID = req.ReqID
		d.log.Info("结束托管会话", "session", req.SessionKey, "result", res.Result, "detail", res.Detail)
		d.sendDirect(protocol.Envelope{Type: protocol.MsgKillResult, KillResult: &res})
		d.resendOrphans()
		return
	}
	if req.SessionKey != "" {
		d.closeManagedSession(req.SessionKey)
	}
	res := d.killSession(req)
	res.ReqID = req.ReqID
	d.log.Info("远程结束会话进程", "session", req.SessionKey, "targets", len(req.Targets), "force", req.Force, "close_terminal", req.CloseTerminal, "kill_bg_tasks", req.KillBgTasks, "result", res.Result, "terminal", res.Terminal, "bg_total", res.BgTotal, "bg_killed", res.BgKilled, "detail", res.Detail)
	d.sendDirect(protocol.Envelope{Type: protocol.MsgKillResult, KillResult: &res})
	d.resendOrphans()
}

type termCloseKind int

const (
	termPlanNone termCloseKind = iota
	termPlanUnsupported
	termPlanKept
	termPlanTmuxDirect // Agent 就是 pane 的启动命令，进程退出后窗格自关
	termPlanTmuxPane   // 需在 Agent 退出后用 tmux -S <socket> kill-pane -t <pane> 关闭
	termPlanShell      // 非 tmux：需在 Agent 退出后给上级交互 shell 发 SIGHUP
)

type termClosePlan struct {
	kind      termCloseKind
	socket    string
	pane      string
	rootPid   int
	rootStart string
	detail    string
}

// isUnsafeMultiSessionCmd 识别一个进程承载多个会话的桌面 / IDE / 服务端宿主，daemon 侧二次兜底拒绝远程结束（R-592）。
func isUnsafeMultiSessionCmd(cmd string) bool {
	low := strings.ToLower(cmd)
	for _, kw := range []string{
		"antigravity.app",
		"antigravity ide",
		"antigravity 2",
		"antigravity app",
		"code helper",
		"electron",
		"app-server",
		"chatgpt.app",
		"codexcli.app",
		"openai.codex_",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// isInteractiveShell 判断命令行是否是交互式 shell（如 -zsh、/bin/zsh、/bin/bash -i、/opt/homebrew/bin/fish），
// 排除非交互脚本/命令执行（zsh -c ...、bash run.sh）与 sshd / IDE / launchd 等非 shell 进程（R-592）。
func isInteractiveShell(cmd string) bool {
	args := strings.Fields(cmd)
	if len(args) == 0 {
		return false
	}
	argv0 := args[0]
	login := strings.HasPrefix(argv0, "-")
	base := strings.ToLower(filepath.Base(strings.TrimPrefix(argv0, "-")))
	switch base {
	case "zsh", "bash", "fish", "sh", "dash", "ksh", "tcsh", "csh", "ash", "nu", "pwsh":
	default:
		return false
	}
	if len(args) == 1 {
		return true
	}
	interactiveFlag := login
	for _, a := range args[1:] {
		if a == "--" {
			return false
		}
		if !strings.HasPrefix(a, "-") {
			// 带脚本文件路径，不是交互终端
			return false
		}
		if strings.HasPrefix(a, "--") {
			switch a {
			case "--login", "--interactive":
				interactiveFlag = true
			case "--command":
				return false
			}
			continue
		}
		// 短参数组合（如 -ic / -lc / -c / -i / -l）
		flags := a[1:]
		if strings.ContainsRune(flags, 'c') {
			return false
		}
		if strings.ContainsAny(flags, "il") {
			interactiveFlag = true
		}
	}
	return interactiveFlag
}

// checkTermSubtree 检查终端根进程 rootPid 下的进程树：除从 rootPid 到 agentPid 的祖先链及 agentPid 自身子进程外，
// 是否还有其他进程在运行。有其他进程时返回 safe=false 与这些进程列表（R-592 安全边界）。
func checkTermSubtree(ps []proc, rootPid, agentPid int) (bool, []proc) {
	byPid, kids := procIndex(ps)
	if _, ok := byPid[rootPid]; !ok {
		return false, nil
	}
	// 找到从 agentPid 向上到 rootPid 的路径
	chain := map[int]bool{rootPid: true, agentPid: true}
	cur, ok := byPid[agentPid]
	if !ok {
		return false, nil
	}
	reached := agentPid == rootPid
	for i := 0; i < 64 && !reached; i++ {
		if cur.ppid == rootPid {
			reached = true
			break
		}
		next, exists := byPid[cur.ppid]
		if !exists || cur.ppid <= 1 {
			break
		}
		chain[next.pid] = true
		cur = next
	}
	if !reached {
		return false, nil
	}
	agentSub := map[int]bool{agentPid: true}
	for _, d := range descendants(agentPid, kids) {
		agentSub[d.pid] = true
	}
	var others []proc
	for _, p := range descendants(rootPid, kids) {
		if chain[p.pid] || agentSub[p.pid] {
			continue
		}
		others = append(others, p)
	}
	return len(others) == 0, others
}

func termKeptReason(others []proc, inTmux bool) string {
	where := "终端"
	if inTmux {
		where = "终端窗格"
	}
	if len(others) == 0 {
		return where + "内仍有其他进程运行，已保留终端"
	}
	return fmt.Sprintf("%s内仍有 %d 个其他进程运行，已保留终端", where, len(others))
}

func (d *Daemon) killSnap() ([]proc, error) {
	if d.killSess.snap != nil {
		return d.killSess.snap()
	}
	if d.orph.snap != nil {
		return d.orph.snap()
	}
	return listProcs()
}

func (d *Daemon) killEnvs(ps []proc) map[int]procEnv {
	if d.killSess.envs != nil {
		return d.killSess.envs(ps)
	}
	if d.orph.envs != nil {
		return d.orph.envs(ps)
	}
	return readEnvs(ps)
}

type bgTaskTree struct {
	root    proc
	members []proc
	agent   string
}

// collectNonIgnoredSubtree 从一个非忽略的根进程向下收集全部进程，跳过 ks wait / ks hook / ks mcp / MCP 服务 / daemon 及其子树。
func collectNonIgnoredSubtree(root proc, kids map[int][]proc, selfPid int, exclude map[int]bool) []proc {
	out := []proc{root}
	seen := map[int]bool{root.pid: true}
	queue := []int{root.pid}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range kids[cur] {
			if seen[c.pid] || c.pid == selfPid || c.pid <= 1 || exclude[c.pid] || ignoreProcRe.MatchString(c.cmd) || isKsDaemon(c.cmd) {
				continue
			}
			seen[c.pid] = true
			out = append(out, c)
			queue = append(queue, c.pid)
		}
	}
	return out
}

// collectSessionBgTrees 收集一个会话开出、仍在跑的非 ks wait 后台任务树（Agent 子进程 + 已脱离/残留进程，R-592 / D-9947）。
func (d *Daemon) collectSessionBgTrees(
	ps []proc,
	kids map[int][]proc,
	verifiedAgents map[int]string,
	allTargetInsts map[string]bool,
	sessionKey string,
	selfPid int,
) []bgTaskTree {
	var trees []bgTaskTree
	seenRoots := map[int]bool{}
	agentPids := make(map[int]bool, len(verifiedAgents))
	for pid := range verifiedAgents {
		agentPids[pid] = true
	}
	for pid, inst := range verifiedAgents {
		for _, c := range kids[pid] {
			if c.pid == selfPid || c.pid <= 1 || agentPids[c.pid] || seenRoots[c.pid] || ignoreProcRe.MatchString(c.cmd) || isKsDaemon(c.cmd) {
				continue
			}
			seenRoots[c.pid] = true
			trees = append(trees, bgTaskTree{
				root:    c,
				members: collectNonIgnoredSubtree(c, kids, selfPid, agentPids),
				agent:   inst,
			})
		}
	}
	var recs map[string]procRec
	if d.q != nil {
		recs = d.q.procsLive()
	}
	envs := d.killEnvs(ps)
	for _, it := range classifyOrphans(ps, envs, recs, selfPid) {
		match := (sessionKey != "" && it.key == sessionKey) || allTargetInsts[it.agent]
		if !match || seenRoots[it.root.pid] {
			continue
		}
		seenRoots[it.root.pid] = true
		trees = append(trees, bgTaskTree{
			root:    it.root,
			members: it.members,
			agent:   it.agent,
		})
	}
	return trees
}

func (d *Daemon) recordAgentChildren(now time.Time, ps []proc, sessionKey, instance string, agentPid int) {
	if d.q == nil {
		return
	}
	_, kids := procIndex(ps)
	self := os.Getpid()
	var desc []proc
	for _, c := range kids[agentPid] {
		if c.pid == self || c.pid <= 1 || ignoreProcRe.MatchString(c.cmd) || isKsDaemon(c.cmd) {
			continue
		}
		desc = append(desc, collectNonIgnoredSubtree(c, kids, self, nil)...)
	}
	if len(desc) == 0 {
		return
	}
	d.mu.Lock()
	cwd := ""
	if info := d.sessions[sessionKey]; info != nil {
		cwd = info.cwd
	}
	d.mu.Unlock()
	known := d.q.procsLive()
	var add []procRec
	for _, m := range desc {
		if _, ok := known[procID(m.pid, m.start)]; ok {
			continue
		}
		add = append(add, procRec{
			pid: m.pid, start: m.start, key: sessionKey, agent: instance,
			cwd: cwd, cmd: summary.Truncate(m.cmd, 500), source: "shell",
		})
	}
	if len(add) > 0 {
		d.q.procsAdd(now, add)
	}
}

func (d *Daemon) forgetSessionInstance(inst, key string) {
	if inst == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.instances != nil && d.instances[inst] == key {
		delete(d.instances, inst)
	}
	if d.seeded != nil {
		if ks := d.seeded[inst]; len(ks) > 0 {
			keep := ks[:0]
			for _, k := range ks {
				if k != key {
					keep = append(keep, k)
				}
			}
			if len(keep) == 0 {
				delete(d.seeded, inst)
			} else {
				d.seeded[inst] = keep
			}
		}
	}
	if d.latest != nil && d.latest[key] == inst {
		delete(d.latest, key)
	}
	if d.staleWarn != nil {
		delete(d.staleWarn, inst)
	}
}

func (d *Daemon) killSession(req protocol.KillSession) protocol.KillResult {
	if len(req.Targets) == 0 {
		return protocol.KillResult{Result: protocol.StopRefused, Detail: "缺少要结束的进程信息"}
	}
	ps, err := d.killSnap()
	if err != nil {
		return protocol.KillResult{Result: protocol.StopFailed, Detail: "无法读取进程表：" + err.Error()}
	}
	byPid, kids := procIndex(ps)
	procEnvFn := d.killSess.procEnv
	if procEnvFn == nil {
		procEnvFn = readProcEnvVars
	}
	killFn := d.killSess.kill
	if killFn == nil {
		killFn = killProc
	}
	killShellFn := d.killSess.killShell
	if killShellFn == nil {
		killShellFn = killTermShell
	}
	tmuxPidFn := d.killSess.tmuxPid
	if tmuxPidFn == nil {
		tmuxPidFn = tmuxPanePid
	}
	tmuxKillFn := d.killSess.tmuxKill
	if tmuxKillFn == nil {
		tmuxKillFn = tmuxKillPane
	}
	termOK := supportsTerminalClose
	if d.killSess.supportsTerm != nil {
		termOK = *d.killSess.supportsTerm
	}
	sigName, grace := stopSignalName, stopGrace
	if req.Force {
		sigName, grace = killSignalName, killGrace
	}
	if d.killSess.grace > 0 {
		grace = d.killSess.grace
	}
	bgKillGrace := killGrace
	if d.killSess.bgKillGrace > 0 {
		bgKillGrace = d.killSess.bgKillGrace
	}
	shellGrace := shellCloseGrace
	if d.killSess.shellGrace > 0 {
		shellGrace = d.killSess.shellGrace
	}

	type pendingTarget struct {
		idx      int
		target   protocol.KillSessionTarget
		proc     proc
		termPlan termClosePlan
	}

	results := make([]protocol.KillTargetResult, len(req.Targets))
	var pending []pendingTarget
	verifiedAgents := map[int]string{}
	allTargetInsts := map[string]bool{}
	goneCount, refusedCount := 0, 0
	now := time.Now()
	selfPid := os.Getpid()

	for i, tgt := range req.Targets {
		if tgt.Instance != "" {
			allTargetInsts[tgt.Instance] = true
		}
		tr := protocol.KillTargetResult{Instance: tgt.Instance, Pid: tgt.Pid}
		if tgt.Pid <= 1 || tgt.Start == "" {
			tr.Result, tr.Detail = protocol.StopRefused, "缺少进程号或启动时间，未执行结束"
			refusedCount++
			results[i] = tr
			continue
		}
		p, ok := byPid[tgt.Pid]
		if !ok {
			tr.Result, tr.Detail = protocol.StopGone, "进程已不存在"
			goneCount++
			d.forgetSessionInstance(tgt.Instance, req.SessionKey)
			results[i] = tr
			continue
		}
		if p.start != tgt.Start {
			tr.Result, tr.Detail = protocol.StopRefused, "进程启动时间不匹配，该进程号已复用于其他进程，未执行结束"
			refusedCount++
			results[i] = tr
			continue
		}
		if p.pid == selfPid || isKsDaemon(p.cmd) {
			tr.Result, tr.Detail = protocol.StopRefused, "不能结束后台服务进程"
			refusedCount++
			results[i] = tr
			continue
		}
		if isUnsafeMultiSessionCmd(p.cmd) {
			tr.Result, tr.Detail = protocol.StopRefused, "所在进程里还有其他会话，无法远程结束"
			refusedCount++
			results[i] = tr
			continue
		}
		if !isAgentCommand(strings.Fields(p.cmd)) {
			tr.Result, tr.Detail = protocol.StopRefused, "目标进程不是可远程结束的会话进程，未执行结束"
			refusedCount++
			results[i] = tr
			continue
		}

		// 发信号前先规划终端关闭与记录子进程
		var plan termClosePlan
		if req.CloseTerminal {
			plan = planTerminalClose(ps, byPid, p, termOK, procEnvFn, tmuxPidFn)
		}
		d.recordAgentChildren(now, ps, req.SessionKey, tgt.Instance, p.pid)
		verifiedAgents[p.pid] = tgt.Instance

		if err := killFn(p.pid, req.Force); err != nil {
			if errors.Is(err, errProcGone) {
				tr.Result, tr.Detail = protocol.StopGone, "进程已不存在"
				goneCount++
				d.forgetSessionInstance(tgt.Instance, req.SessionKey)
				results[i] = tr
				continue
			}
			tr.Result, tr.Detail = protocol.StopFailed, "发送结束信号失败："+err.Error()
			results[i] = tr
			continue
		}
		tr.Signal = sigName
		results[i] = tr
		pending = append(pending, pendingTarget{idx: i, target: tgt, proc: p, termPlan: plan})
	}

	// D-9947：勾选同时结束后台任务时，仅在至少核对通过一个目标（或目标已退出且无拒杀）时，对会话的非 ks wait 后台任务发信号（先请退出，几秒未退强制结束）
	var bgTrees []bgTaskTree
	if req.KillBgTasks && (len(pending) > 0 || (goneCount > 0 && refusedCount == 0)) {
		bgTrees = d.collectSessionBgTrees(ps, kids, verifiedAgents, allTargetInsts, req.SessionKey, selfPid)
		for _, bt := range bgTrees {
			for _, m := range bt.members {
				_ = killFn(m.pid, req.Force)
			}
		}
	}

	waitStart := time.Now()
	if len(pending) > 0 || len(bgTrees) > 0 {
		for {
			curPs, err := d.killSnap()
			if err != nil {
				break
			}
			curByPid, _ := procIndex(curPs)
			alive := 0
			for _, pt := range pending {
				if cur, ok := curByPid[pt.proc.pid]; ok && cur.start == pt.proc.start {
					alive++
				}
			}
			for _, bt := range bgTrees {
				for _, m := range bt.members {
					if cur, ok := curByPid[m.pid]; ok && cur.start == m.start {
						alive++
						break
					}
				}
			}
			if alive == 0 || time.Since(waitStart) >= grace {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
	}

	// 若勾选同时结束后台任务且正常退出宽限期后仍有后台任务未退出，自动补发强制结束（SIGKILL / TerminateProcess）
	var bgTotal, bgKilled, bgRemain int
	var bgDetail string
	if len(bgTrees) > 0 {
		bgTotal = len(bgTrees)
		bgForced := req.Force
		if !bgForced {
			if curPs, err := d.killSnap(); err == nil {
				curByPid, curKids := procIndex(curPs)
				var forcePids []proc
				seenForce := map[int]bool{}
				for i := range bgTrees {
					for _, m := range bgTrees[i].members {
						if cur, ok := curByPid[m.pid]; ok && cur.start == m.start {
							if !seenForce[cur.pid] {
								seenForce[cur.pid] = true
								forcePids = append(forcePids, cur)
							}
							for _, desc := range descendants(cur.pid, curKids) {
								if desc.pid == selfPid || desc.pid <= 1 || seenForce[desc.pid] || ignoreProcRe.MatchString(desc.cmd) || isKsDaemon(desc.cmd) {
									continue
								}
								seenForce[desc.pid] = true
								forcePids = append(forcePids, desc)
								bgTrees[i].members = append(bgTrees[i].members, desc)
							}
						}
					}
				}
				if len(forcePids) > 0 {
					bgForced = true
					for _, fp := range forcePids {
						_ = killFn(fp.pid, true)
					}
					fStart := time.Now()
					for time.Since(fStart) < bgKillGrace {
						fPs, err := d.killSnap()
						if err != nil {
							break
						}
						fByPid, _ := procIndex(fPs)
						still := 0
						for _, fp := range forcePids {
							if cur, ok := fByPid[fp.pid]; ok && cur.start == fp.start {
								still++
							}
						}
						if still == 0 {
							break
						}
						time.Sleep(150 * time.Millisecond)
					}
				}
			}
		}
		finalBgPs, _ := d.killSnap()
		finalBgByPid, _ := procIndex(finalBgPs)
		bgSig := stopSignalName
		if bgForced {
			bgSig = killSignalName
		}
		stopNow := time.Now()
		for _, bt := range bgTrees {
			treeAlive := false
			for _, m := range bt.members {
				if cur, ok := finalBgByPid[m.pid]; ok && cur.start == m.start {
					treeAlive = true
					break
				}
			}
			if treeAlive {
				bgRemain++
				if d.q != nil {
					d.q.procStopped(stopNow, bt.root.pid, bt.root.start, bgSig, protocol.StopFailed)
				}
			} else {
				bgKilled++
				resCode := protocol.StopExited
				if bgForced {
					resCode = protocol.StopKilled
				}
				if d.q != nil {
					d.q.procStopped(stopNow, bt.root.pid, bt.root.start, bgSig, resCode)
				}
				if d.shells != nil {
					d.shells.markStopped(bt.root.pid, bt.root.start)
				}
			}
		}
		if bgRemain > 0 {
			bgDetail = fmt.Sprintf("同时结束 %d 个后台任务，仍有 %d 个后台任务未退出", bgKilled, bgRemain)
		} else if bgKilled > 0 {
			bgDetail = fmt.Sprintf("已同时结束 %d 个后台任务", bgKilled)
		}
	}

	if len(pending) > 0 {
		finalPs, _ := d.killSnap()
		finalByPid, _ := procIndex(finalPs)
		for _, pt := range pending {
			tr := &results[pt.idx]
			if cur, ok := finalByPid[pt.proc.pid]; ok && cur.start == pt.proc.start {
				if req.Force {
					tr.Result, tr.Detail = protocol.StopFailed, "强制结束后进程仍在运行"
				} else {
					tr.Result, tr.Detail = protocol.StopRunning, "进程在等待时间内尚未退出"
				}
				continue
			}
			if req.Force {
				tr.Result = protocol.StopKilled
			} else {
				tr.Result = protocol.StopExited
			}
			d.forgetSessionInstance(pt.target.Instance, req.SessionKey)
			if req.CloseTerminal {
				tr.Terminal, tr.TerminalDetail = d.executeTerminalClose(pt.termPlan, tmuxPidFn, tmuxKillFn, killShellFn, shellGrace)
			}
		}
	}

	res := aggregateKillResults(results, sigName, int(time.Since(waitStart)/time.Millisecond))
	res.BgTotal = bgTotal
	res.BgKilled = bgKilled
	res.BgRemain = bgRemain
	res.BgDetail = bgDetail
	return res
}

func planTerminalClose(
	ps []proc,
	byPid map[int]proc,
	agent proc,
	termOK bool,
	procEnvFn func(int, ...string) map[string]string,
	tmuxPidFn func(string, string) (int, bool),
) termClosePlan {
	if !termOK {
		return termClosePlan{kind: termPlanUnsupported, detail: "Windows 仅结束会话进程，不关闭终端窗口"}
	}
	env := procEnvFn(agent.pid, "TMUX", "TMUX_PANE")
	if tmuxEnv, pane := env["TMUX"], env["TMUX_PANE"]; tmuxEnv != "" && pane != "" {
		socket, _, _ := strings.Cut(tmuxEnv, ",")
		panePid, ok := tmuxPidFn(socket, pane)
		if !ok {
			return termClosePlan{kind: termPlanKept, detail: "未找到对应的 tmux 窗格，已保留终端"}
		}
		if panePid == agent.pid {
			return termClosePlan{kind: termPlanTmuxDirect, socket: socket, pane: pane}
		}
		paneProc, ok := byPid[panePid]
		if !ok {
			return termClosePlan{kind: termPlanKept, detail: "未找到对应的 tmux 窗格进程，已保留终端"}
		}
		safe, others := checkTermSubtree(ps, panePid, agent.pid)
		if !safe {
			return termClosePlan{kind: termPlanKept, detail: termKeptReason(others, true)}
		}
		return termClosePlan{kind: termPlanTmuxPane, socket: socket, pane: pane, rootPid: panePid, rootStart: paneProc.start}
	}
	parent, ok := byPid[agent.ppid]
	if !ok || !isInteractiveShell(parent.cmd) {
		return termClosePlan{kind: termPlanKept, detail: "上级进程不是交互式终端，已仅结束会话进程"}
	}
	safe, others := checkTermSubtree(ps, parent.pid, agent.pid)
	if !safe {
		return termClosePlan{kind: termPlanKept, detail: termKeptReason(others, false)}
	}
	return termClosePlan{kind: termPlanShell, rootPid: parent.pid, rootStart: parent.start}
}

func (d *Daemon) executeTerminalClose(
	plan termClosePlan,
	tmuxPidFn func(string, string) (int, bool),
	tmuxKillFn func(string, string) error,
	killShellFn func(int) error,
	shellGrace time.Duration,
) (string, string) {
	switch plan.kind {
	case termPlanNone:
		return "", ""
	case termPlanUnsupported:
		return protocol.TermUnsupported, plan.detail
	case termPlanKept:
		return protocol.TermKept, plan.detail
	case termPlanTmuxDirect:
		if _, alive := tmuxPidFn(plan.socket, plan.pane); !alive {
			return protocol.TermClosed, "终端窗格已随会话进程关闭"
		}
		return protocol.TermKept, "会话进程已结束，窗格仍保持打开"
	case termPlanTmuxPane:
		// 再次核对窗格根进程未复用、且其下没有新起的其他进程
		ps, err := d.killSnap()
		if err == nil {
			byPid, kids := procIndex(ps)
			root, ok := byPid[plan.rootPid]
			if !ok {
				return protocol.TermClosed, "终端窗格已关闭"
			}
			if root.start != plan.rootStart {
				return protocol.TermKept, "终端窗格进程已变更，未关闭终端"
			}
			if rem := descendants(plan.rootPid, kids); len(rem) > 0 {
				return protocol.TermKept, termKeptReason(rem, true)
			}
		}
		if err := tmuxKillFn(plan.socket, plan.pane); err != nil {
			if _, alive := tmuxPidFn(plan.socket, plan.pane); !alive {
				return protocol.TermClosed, "已关闭对应 tmux 窗格"
			}
			return protocol.TermKept, "关闭 tmux 窗格失败：" + err.Error()
		}
		return protocol.TermClosed, "已关闭对应 tmux 窗格"
	case termPlanShell:
		ps, err := d.killSnap()
		if err == nil {
			byPid, kids := procIndex(ps)
			root, ok := byPid[plan.rootPid]
			if !ok {
				return protocol.TermClosed, "对应终端已关闭"
			}
			if root.start != plan.rootStart {
				return protocol.TermKept, "上级终端进程已变更，未关闭终端"
			}
			if rem := descendants(plan.rootPid, kids); len(rem) > 0 {
				return protocol.TermKept, termKeptReason(rem, false)
			}
		}
		if err := killShellFn(plan.rootPid); err != nil && !errors.Is(err, errProcGone) {
			return protocol.TermKept, "关闭交互式终端失败：" + err.Error()
		}
		deadline := time.Now().Add(shellGrace)
		for time.Now().Before(deadline) {
			curPs, err := d.killSnap()
			if err != nil {
				break
			}
			curByPid, _ := procIndex(curPs)
			if cur, ok := curByPid[plan.rootPid]; !ok || cur.start != plan.rootStart {
				return protocol.TermClosed, "已结束上级交互终端"
			}
			time.Sleep(100 * time.Millisecond)
		}
		return protocol.TermKept, "已通知上级交互终端退出，但终端尚未关闭"
	}
	return "", ""
}

func aggregateKillResults(targets []protocol.KillTargetResult, sigName string, waitedMs int) protocol.KillResult {
	res := protocol.KillResult{Targets: targets, Waited: waitedMs}
	var exited, killed, running, failed, refused, gone int
	var firstDetail string
	var termClosed, termKept, termUnsupported int
	var termDetails []string
	seenTermDetail := map[string]bool{}
	for _, tr := range targets {
		if tr.Detail != "" && firstDetail == "" {
			firstDetail = tr.Detail
		}
		switch tr.Result {
		case protocol.StopExited:
			exited++
		case protocol.StopKilled:
			killed++
		case protocol.StopRunning:
			running++
		case protocol.StopFailed:
			failed++
		case protocol.StopRefused:
			refused++
		case protocol.StopGone:
			gone++
		}
		switch tr.Terminal {
		case protocol.TermClosed:
			termClosed++
		case protocol.TermKept:
			termKept++
		case protocol.TermUnsupported:
			termUnsupported++
		}
		if tr.TerminalDetail != "" && !seenTermDetail[tr.TerminalDetail] {
			seenTermDetail[tr.TerminalDetail] = true
			termDetails = append(termDetails, tr.TerminalDetail)
		}
	}
	switch {
	case running > 0:
		res.Result, res.Signal = protocol.StopRunning, sigName
		res.Detail = firstDetail
	case failed > 0:
		res.Result, res.Signal = protocol.StopFailed, sigName
		res.Detail = firstDetail
	case refused > 0 && exited == 0 && killed == 0:
		res.Result = protocol.StopRefused
		res.Detail = firstDetail
	case killed > 0:
		res.Result, res.Signal = protocol.StopKilled, sigName
	case exited > 0:
		res.Result, res.Signal = protocol.StopExited, sigName
	case gone > 0:
		res.Result = protocol.StopGone
		res.Detail = firstDetail
	default:
		res.Result = protocol.StopFailed
		res.Detail = firstDetail
	}
	// 如果多终端里主终端退出但旧终端因 PID 复用被拒，记录详情供提示但不覆盖成功结果
	if refused > 0 && (exited > 0 || killed > 0) && res.Detail == "" {
		res.Detail = firstDetail
	}
	switch {
	case termKept > 0:
		res.Terminal = protocol.TermKept
	case termUnsupported > 0:
		res.Terminal = protocol.TermUnsupported
	case termClosed > 0:
		res.Terminal = protocol.TermClosed
	}
	if len(termDetails) > 0 {
		res.TerminalDetail = strings.Join(termDetails, "；")
	}
	return res
}
