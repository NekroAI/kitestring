package daemon

import (
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func boolPtr(b bool) *bool { return &b }

func TestKillSessionVerificationAndForce(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	t.Cleanup(func() { d.q.close() })
	d.killSess.grace = 200 * time.Millisecond
	d.killSess.bgKillGrace = 200 * time.Millisecond
	d.killSess.envs = func([]proc) map[int]procEnv { return nil }

	var mu sync.Mutex
	procs := []proc{
		{pid: 100, ppid: 1, start: t1, cmd: "claude --resume"},
		{pid: 101, ppid: 100, start: t2, cmd: "/bin/zsh -c pnpm dev"},
		{pid: 200, ppid: 1, start: t2, cmd: "node other-app"},
		{pid: 300, ppid: 1, start: t1, cmd: "/Applications/Antigravity.app/Contents/MacOS/Antigravity"},
	}
	var killed []struct {
		pid   int
		force bool
	}
	stubborn := map[int]bool{100: true}
	d.killSess.snap = func() ([]proc, error) {
		mu.Lock()
		defer mu.Unlock()
		cp := make([]proc, len(procs))
		copy(cp, procs)
		return cp, nil
	}
	d.killSess.kill = func(pid int, force bool) error {
		mu.Lock()
		defer mu.Unlock()
		killed = append(killed, struct {
			pid   int
			force bool
		}{pid, force})
		if stubborn[pid] && !force {
			return nil
		}
		keep := procs[:0]
		for _, p := range procs {
			if p.pid != pid {
				keep = append(keep, p)
			}
		}
		procs = keep
		return nil
	}

	// 1. 启动时间不匹配：拒绝，不发任何信号，也不结束后台任务
	res := d.killSession(protocol.KillSession{
		SessionKey:  "claude:s1",
		Targets:     []protocol.KillSessionTarget{{Instance: "100@" + t3, Pid: 100, Start: t3}},
		KillBgTasks: true,
	})
	if res.Result != protocol.StopRefused || len(killed) != 0 {
		t.Fatalf("启动时间不匹配应拒绝且不发信号：res=%+v killed=%v", res, killed)
	}

	// 2. 非 Agent 进程：拒绝
	res = d.killSession(protocol.KillSession{
		SessionKey: "claude:s2",
		Targets:    []protocol.KillSessionTarget{{Instance: "200@" + t2, Pid: 200, Start: t2}},
	})
	if res.Result != protocol.StopRefused || len(killed) != 0 {
		t.Fatalf("非 Agent 进程应拒绝：res=%+v killed=%v", res, killed)
	}

	// 3. 多会话桌面宿主（Antigravity.app）：拒绝
	res = d.killSession(protocol.KillSession{
		SessionKey: "agy:s3",
		Targets:    []protocol.KillSessionTarget{{Instance: "300@" + t1, Pid: 300, Start: t1}},
	})
	if res.Result != protocol.StopRefused || len(killed) != 0 {
		t.Fatalf("多会话桌面宿主应拒绝：res=%+v killed=%v", res, killed)
	}

	// 4. 正常停止超时：返回 running；随后强制结束（force=true）返回 killed，且未勾选 KillBgTasks 时子进程记入 daemon.db 供残留列表使用
	res = d.killSession(protocol.KillSession{
		SessionKey: "claude:s1",
		Targets:    []protocol.KillSessionTarget{{Instance: "100@" + t1, Pid: 100, Start: t1}},
	})
	if res.Result != protocol.StopRunning {
		t.Fatalf("SIGTERM 未退出应返回 running：%+v", res)
	}
	res = d.killSession(protocol.KillSession{
		SessionKey: "claude:s1",
		Targets:    []protocol.KillSessionTarget{{Instance: "100@" + t1, Pid: 100, Start: t1}},
		Force:      true,
	})
	if res.Result != protocol.StopKilled {
		t.Fatalf("强制结束应返回 killed：%+v", res)
	}
	live := d.q.procsLive()
	if _, ok := live[procID(101, t2)]; !ok {
		t.Fatalf("未勾选同时结束后台任务时，子进程应记录到 daemon.db 转入残留进程列表：%v", live)
	}
}

func TestKillSessionTerminalCloseBoundaries(t *testing.T) {
	// 1. tmux 窗格内只有 shell -> agent：关闭那一格
	t.Run("tmux clean pane", func(t *testing.T) {
		d := newQDaemon(t, t.TempDir())
		t.Cleanup(func() { d.q.close() })
		d.killSess.grace = 150 * time.Millisecond
		d.killSess.supportsTerm = boolPtr(true)
		d.killSess.envs = func([]proc) map[int]procEnv { return nil }
		procs := []proc{
			{pid: 50, ppid: 1, start: t1, cmd: "-zsh"},
			{pid: 100, ppid: 50, start: t1, cmd: "claude"},
		}
		var tmuxKilled []string
		d.killSess.snap = func() ([]proc, error) { return append([]proc(nil), procs...), nil }
		d.killSess.procEnv = func(pid int, keys ...string) map[string]string {
			return map[string]string{"TMUX": "/tmp/tmux-501/default,123,0", "TMUX_PANE": "%25"}
		}
		d.killSess.tmuxPid = func(socket, pane string) (int, bool) { return 50, true }
		d.killSess.tmuxKill = func(socket, pane string) error {
			tmuxKilled = append(tmuxKilled, socket+"|"+pane)
			return nil
		}
		d.killSess.kill = func(pid int, force bool) error {
			procs = []proc{{pid: 50, ppid: 1, start: t1, cmd: "-zsh"}}
			return nil
		}
		res := d.killSession(protocol.KillSession{
			SessionKey:    "claude:tmux1",
			Targets:       []protocol.KillSessionTarget{{Instance: "100@" + t1, Pid: 100, Start: t1}},
			CloseTerminal: true,
		})
		if res.Result != protocol.StopExited || res.Terminal != protocol.TermClosed || len(tmuxKilled) != 1 || tmuxKilled[0] != "/tmp/tmux-501/default|%25" {
			t.Fatalf("tmux 干净窗格应关闭对应 pane：res=%+v killed=%v", res, tmuxKilled)
		}
	})

	// 2. tmux 窗格内还有其他进程：只结束 Agent，保留窗格并写明原因
	t.Run("tmux busy pane kept", func(t *testing.T) {
		d := newQDaemon(t, t.TempDir())
		t.Cleanup(func() { d.q.close() })
		d.killSess.grace = 150 * time.Millisecond
		d.killSess.supportsTerm = boolPtr(true)
		d.killSess.envs = func([]proc) map[int]procEnv { return nil }
		procs := []proc{
			{pid: 50, ppid: 1, start: t1, cmd: "-zsh"},
			{pid: 100, ppid: 50, start: t1, cmd: "claude"},
			{pid: 102, ppid: 50, start: t2, cmd: "vim notes.md"},
		}
		tmuxCalled := false
		d.killSess.snap = func() ([]proc, error) { return append([]proc(nil), procs...), nil }
		d.killSess.procEnv = func(pid int, keys ...string) map[string]string {
			return map[string]string{"TMUX": "/tmp/tmux-501/default,123,0", "TMUX_PANE": "%25"}
		}
		d.killSess.tmuxPid = func(socket, pane string) (int, bool) { return 50, true }
		d.killSess.tmuxKill = func(socket, pane string) error { tmuxCalled = true; return nil }
		d.killSess.kill = func(pid int, force bool) error {
			procs = []proc{{pid: 50, ppid: 1, start: t1, cmd: "-zsh"}, {pid: 102, ppid: 50, start: t2, cmd: "vim notes.md"}}
			return nil
		}
		res := d.killSession(protocol.KillSession{
			SessionKey:    "claude:tmux2",
			Targets:       []protocol.KillSessionTarget{{Instance: "100@" + t1, Pid: 100, Start: t1}},
			CloseTerminal: true,
		})
		if res.Result != protocol.StopExited || res.Terminal != protocol.TermKept || tmuxCalled || res.TerminalDetail == "" {
			t.Fatalf("tmux 有其他进程时应保留窗格并写明原因：res=%+v tmuxCalled=%v", res, tmuxCalled)
		}
	})

	// 3. 非 tmux 交互式 shell：结束 Agent 后发 SIGHUP 关闭 shell
	t.Run("non-tmux interactive shell", func(t *testing.T) {
		d := newQDaemon(t, t.TempDir())
		t.Cleanup(func() { d.q.close() })
		d.killSess.grace = 150 * time.Millisecond
		d.killSess.shellGrace = 200 * time.Millisecond
		d.killSess.supportsTerm = boolPtr(true)
		d.killSess.envs = func([]proc) map[int]procEnv { return nil }
		procs := []proc{
			{pid: 60, ppid: 1, start: t1, cmd: "-zsh"},
			{pid: 100, ppid: 60, start: t1, cmd: "codex"},
		}
		shellKilled := 0
		d.killSess.snap = func() ([]proc, error) { return append([]proc(nil), procs...), nil }
		d.killSess.procEnv = func(pid int, keys ...string) map[string]string { return map[string]string{} }
		d.killSess.kill = func(pid int, force bool) error {
			procs = []proc{{pid: 60, ppid: 1, start: t1, cmd: "-zsh"}}
			return nil
		}
		d.killSess.killShell = func(pid int) error {
			shellKilled = pid
			procs = nil
			return nil
		}
		res := d.killSession(protocol.KillSession{
			SessionKey:    "codex:sh1",
			Targets:       []protocol.KillSessionTarget{{Instance: "100@" + t1, Pid: 100, Start: t1}},
			CloseTerminal: true,
		})
		if res.Result != protocol.StopExited || res.Terminal != protocol.TermClosed || shellKilled != 60 {
			t.Fatalf("非 tmux 交互 shell 应发 SIGHUP 关闭：res=%+v shellKilled=%d", res, shellKilled)
		}
	})

	// 4. 上一级不是交互 shell（如 sshd）：保留终端并写明原因；Windows 返回 unsupported
	t.Run("non-interactive parent and windows", func(t *testing.T) {
		d := newQDaemon(t, t.TempDir())
		t.Cleanup(func() { d.q.close() })
		d.killSess.grace = 150 * time.Millisecond
		d.killSess.supportsTerm = boolPtr(true)
		d.killSess.envs = func([]proc) map[int]procEnv { return nil }
		procs := []proc{
			{pid: 70, ppid: 1, start: t1, cmd: "/usr/sbin/sshd"},
			{pid: 100, ppid: 70, start: t1, cmd: "agy"},
		}
		d.killSess.snap = func() ([]proc, error) { return append([]proc(nil), procs...), nil }
		d.killSess.procEnv = func(pid int, keys ...string) map[string]string { return map[string]string{} }
		d.killSess.kill = func(pid int, force bool) error {
			procs = []proc{{pid: 70, ppid: 1, start: t1, cmd: "/usr/sbin/sshd"}}
			return nil
		}
		res := d.killSession(protocol.KillSession{
			SessionKey:    "agy:sh2",
			Targets:       []protocol.KillSessionTarget{{Instance: "100@" + t1, Pid: 100, Start: t1}},
			CloseTerminal: true,
		})
		if res.Result != protocol.StopExited || res.Terminal != protocol.TermKept {
			t.Fatalf("非交互式上级应保留终端：%+v", res)
		}

		// Windows 不关终端窗口
		d.killSess.supportsTerm = boolPtr(false)
		procs = []proc{{pid: 100, ppid: 70, start: t1, cmd: "claude"}}
		d.killSess.kill = func(pid int, force bool) error { procs = nil; return nil }
		res = d.killSession(protocol.KillSession{
			SessionKey:    "claude:win1",
			Targets:       []protocol.KillSessionTarget{{Instance: "100@" + t1, Pid: 100, Start: t1}},
			CloseTerminal: true,
		})
		if res.Result != protocol.StopExited || res.Terminal != protocol.TermUnsupported {
			t.Fatalf("Windows 应返回 unsupported 且结束进程：%+v", res)
		}
	})
}

func TestKillSessionMultiTerminalAndBgTasks(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	t.Cleanup(func() { d.q.close() })
	d.killSess.grace = 150 * time.Millisecond
	d.killSess.bgKillGrace = 200 * time.Millisecond

	var mu sync.Mutex
	procs := []proc{
		{pid: 100, ppid: 1, start: t1, cmd: "claude --resume"},                  // 主终端
		{pid: 101, ppid: 1, start: t2, cmd: "claude --resume"},                  // 旧终端 PrevInstance
		{pid: 201, ppid: 100, start: t2, cmd: "/bin/zsh -c pnpm dev"},           // 后台任务 1（正常退出）
		{pid: 202, ppid: 201, start: t2, cmd: "node vite"},                      // 后台任务 1 子进程
		{pid: 203, ppid: 100, start: t2, cmd: "/bin/zsh -c sleep 600"},          // 后台任务 2（忽略 SIGTERM，靠自动强制结束）
		{pid: 204, ppid: 100, start: t2, cmd: "/bin/zsh -c ks wait --timeout"},  // ks wait：不算后台任务、不应被杀
		{pid: 205, ppid: 1, start: t2, cmd: "python3 -m http.server --port 99"}, // 已脱离的后台任务 3（CLAUDE_PID=100）
	}
	d.killSess.envs = func([]proc) map[int]procEnv {
		return map[int]procEnv{
			205: {claudePid: 100, session: "multi1", pwd: "/tmp/demo"},
		}
	}
	stubborn := map[int]bool{203: true}
	var sigLog []struct {
		pid   int
		force bool
	}
	d.killSess.snap = func() ([]proc, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]proc(nil), procs...), nil
	}
	d.killSess.kill = func(pid int, force bool) error {
		mu.Lock()
		defer mu.Unlock()
		sigLog = append(sigLog, struct {
			pid   int
			force bool
		}{pid, force})
		if stubborn[pid] && !force {
			return nil
		}
		keep := procs[:0]
		for _, p := range procs {
			if p.pid != pid {
				keep = append(keep, p)
			}
		}
		procs = keep
		return nil
	}

	res := d.killSession(protocol.KillSession{
		SessionKey: "claude:multi1",
		Targets: []protocol.KillSessionTarget{
			{Instance: "100@" + t1, Pid: 100, Start: t1},
			{Instance: "101@" + t2, Pid: 101, Start: t2},
		},
		KillBgTasks: true,
	})
	if res.Result != protocol.StopExited {
		t.Fatalf("多终端应全部结束：%+v", res)
	}
	if res.BgTotal != 3 || res.BgKilled != 3 || res.BgRemain != 0 {
		t.Fatalf("应结束 3 个后台任务（2 个子任务树 + 1 个已脱离，ks wait 不算）：%+v", res)
	}
	// 验证 ks wait（204）没被发信号，且顽固后台任务 203 先收 SIGTERM 再收 SIGKILL
	got203Term, got203Kill := false, false
	for _, s := range sigLog {
		if s.pid == 204 {
			t.Fatalf("ks wait 不应被作为后台任务结束：%v", sigLog)
		}
		if s.pid == 203 && !s.force {
			got203Term = true
		}
		if s.pid == 203 && s.force {
			got203Kill = true
		}
	}
	if !got203Term || !got203Kill {
		t.Fatalf("顽固后台任务应先 SIGTERM 再自动 SIGKILL：sigLog=%v", sigLog)
	}
}
