package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/roles"
)

const (
	startSessionTimeout  = 60 * time.Second
	startSessionInitWait = 35 * time.Second
)

// SetStartSessionHandler 供测试覆盖本机开启新会话执行逻辑（R-627）。
func (d *Daemon) SetStartSessionHandler(fn func(ctx context.Context, q protocol.StartSessionReq) protocol.StartSessionResult) {
	d.mu.Lock()
	d.startSessionFn = fn
	d.mu.Unlock()
}

// handleStartSession 在本机后台拉起新会话（R-627）：不依赖终端窗口，写代码会话自动保证同一目录仅有一个写会话。
func (d *Daemon) handleStartSession(q protocol.StartSessionReq) protocol.StartSessionResult {
	ctx, cancel := context.WithTimeout(context.Background(), startSessionTimeout)
	defer cancel()

	d.mu.Lock()
	fn := d.startSessionFn
	fakeACP := d.acpStarter != nil
	d.mu.Unlock()
	if fn != nil {
		res := fn(ctx, q)
		res.ReqID = q.ReqID
		return res
	}
	// 测试里禁止拉起真实会话（R-643）；注入了模拟 ACP 启动器的测试（R-639）或模拟 rex 的测试走的是假进程，放行
	if testing.Testing() && !fakeACP && !(q.Launch == protocol.LaunchRex && d.rexFaked()) {
		return protocol.StartSessionResult{
			ReqID: q.ReqID,
			OK:    false,
			Tool:  strings.ToLower(strings.TrimSpace(q.Tool)),
			Error: "测试环境禁止自动开启真实会话，请通过 SetStartSessionHandler 注入模拟实现",
		}
	}

	tool := strings.ToLower(strings.TrimSpace(q.Tool))
	launch := strings.TrimSpace(q.Launch)
	switch {
	case launch == protocol.LaunchRex && tool != protocol.ToolClaude && tool != protocol.ToolCodex:
		return protocol.StartSessionResult{ReqID: q.ReqID, Tool: tool, Error: fmt.Sprintf("%s 不能在 Rex 终端里开启", tool)}
	case tool == protocol.ToolClaude && launch != protocol.LaunchRex:
		// Claude Code 只走 Rex 交互终端；不经 -p / resume 等方式在后台驱动
		return protocol.StartSessionResult{ReqID: q.ReqID, Tool: tool, Error: "Claude Code 只能在 Rex 终端里开启"}
	case launch != "" && launch != protocol.LaunchRex && launch != protocol.LaunchExec && launch != protocol.LaunchACP:
		return protocol.StartSessionResult{ReqID: q.ReqID, Tool: tool, Error: fmt.Sprintf("不认识的运行方式 %q", launch)}
	}

	cwd := strings.TrimSpace(q.Cwd)
	if cwd == "" {
		return protocol.StartSessionResult{
			ReqID: q.ReqID,
			OK:    false,
			Tool:  tool,
			Error: "缺少项目目录，无法开启会话",
		}
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() {
		return protocol.StartSessionResult{
			ReqID: q.ReqID,
			OK:    false,
			Tool:  tool,
			Error: fmt.Sprintf("目录不存在或不可访问：%s", cwd),
		}
	}

	actualCwd := devicePath(cwd)
	var pending *rexLaunch
	if launch == protocol.LaunchRex {
		var replay *protocol.StartSessionResult
		pending, replay = d.reserveRex(q, actualCwd)
		if replay != nil {
			return *replay
		}
		defer d.finishReservation(pending)
	}
	wtCreated := false
	wtPath := ""
	// 同一目录同时只允许一个写代码的会话（D-11072 #8 / R-627 验收标准 6）：
	// 若显式要求 worktree，或开发身份遇到当前目录已被本机另一个活跃写会话占用，则自动建独立 worktree。
	// 轻接入等其他会话不自动建（R-744）：没加 --worktree 就开在项目目录本身。
	if !q.ReadOnly {
		needWT := d.needWorktreeExcept(q, actualCwd, pending)
		if needWT {
			createdWT, err := relay.CreateIsolatedWorktree(ctx, actualCwd, q.ProjectName, "")
			if err != nil {
				return protocol.StartSessionResult{
					ReqID: q.ReqID,
					OK:    false,
					Tool:  tool,
					Error: err.Error(),
				}
			}
			wtPath = devicePath(createdWT)
			actualCwd = wtPath
			wtCreated = true
		}
	}

	if launch == protocol.LaunchRex {
		return d.startRexSession(ctx, q, tool, actualCwd, wtCreated, pending)
	}

	var out relay.StartSessionOut
	var err error
	actualLaunch := protocol.LaunchExec
	if tool == protocol.ToolAgy {
		actualLaunch = protocol.LaunchACP
	}
	if tool == protocol.ToolAgy && d.canUseAgyACP(ctx) {
		out, err = d.startManagedAgyACP(ctx, q, actualCwd, wtPath)
	} else {
		logDir := Home()
		out, err = relay.StartManagedSession(ctx, relay.StartSessionOpts{
			Tool:     tool,
			Cwd:      actualCwd,
			Model:    q.Model,
			Mode:     q.Mode,
			Prompt:   q.Prompt,
			Tag:      q.ReqID,
			ReadOnly: q.ReadOnly,
			LogDir:   logDir,
			InitWait: startSessionInitWait,
			Logf: func(format string, args ...any) {
				d.log.Info(fmt.Sprintf(format, args...), "req_id", q.ReqID, "tool", tool)
			},
		})
		if err == nil && tool == protocol.ToolCodex {
			d.registerCodexManaged(context.Background(), out, q, actualCwd, wtPath)
		}
	}
	if err != nil {
		return protocol.StartSessionResult{
			ReqID:           q.ReqID,
			OK:              false,
			Tool:            tool,
			ActualCwd:       actualCwd,
			WorktreeCreated: wtCreated,
			Error:           err.Error(),
		}
	}

	if !q.ReadOnly && q.Role != roles.Lite && out.SessionKey != "" {
		d.markWriteDirOccupied(actualCwd, out.SessionKey)
	}

	return protocol.StartSessionResult{
		ReqID:           q.ReqID,
		OK:              true,
		Tool:            out.Tool,
		SessionKey:      out.SessionKey,
		ConversationID:  out.ConversationID,
		ActualCwd:       actualCwd,
		WorktreeCreated: wtCreated,
		Launch:          actualLaunch,
		Stage:           protocol.StageOnline,
	}
}

func (d *Daemon) sessionAlreadyActiveLocked(sessionKey string) bool {
	if sessionKey == "" {
		return false
	}
	if d.waiting != nil && d.waiting[sessionKey] != 0 {
		if wctx := d.waitCtx[sessionKey]; wctx == nil || wctx.Err() == nil {
			return true
		}
	}
	if st := d.agyTurns[sessionKey]; st != nil && st.inTurn {
		return true
	}
	return false
}

// needIsolatedWorktree 判断是否要为新会话建独立工作树（R-744）：
// 显式要求（--worktree）一定建；否则只有开发身份遇到目录被另一个写会话占用才自动建，
// 轻接入等其他会话开在项目目录本身。
func (d *Daemon) needIsolatedWorktree(q protocol.StartSessionReq, cwd string) bool {
	return d.needWorktreeExcept(q, cwd, nil)
}

func (d *Daemon) needWorktreeExcept(q protocol.StartSessionReq, cwd string, own *rexLaunch) bool {
	if q.Worktree {
		return true
	}
	if q.Role != roles.Dev {
		return false
	}
	if own != nil && own.isolate {
		return true
	}
	return (own == nil && d.pendingRexWriter(cwd)) || d.isWriteDirOccupied(cwd)
}

func (d *Daemon) isWriteDirOccupied(cwd string) bool {
	norm := strings.ToLower(filepath.Clean(cwd))
	d.mu.Lock()
	defer d.mu.Unlock()
	if key := d.writeDirs[norm]; key != "" {
		// 若该会话在本机仍有活跃进程或挂起 wait，视为占用
		if d.sessionAlreadyActiveLocked(key) || d.sessions[key] != nil {
			return true
		}
	}
	for key, si := range d.sessions {
		if si == nil || si.cwd == "" {
			continue
		}
		if strings.ToLower(filepath.Clean(si.cwd)) != norm {
			continue
		}
		// 跳过只读身份（评审 / 顾问 / 主助理 / 主调度）
		role := d.roles[key]
		if role == "reviewer" || role == "advisor" || role == "aide" || role == "pm" || role == roles.Lite {
			continue
		}
		if d.sessionAlreadyActiveLocked(key) {
			return true
		}
	}
	return false
}

func (d *Daemon) markWriteDirOccupied(cwd, sessionKey string) {
	norm := strings.ToLower(filepath.Clean(cwd))
	d.mu.Lock()
	if d.writeDirs == nil {
		d.writeDirs = map[string]string{}
	}
	d.writeDirs[norm] = sessionKey
	d.mu.Unlock()
}
