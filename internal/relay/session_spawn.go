package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// StartSessionOpts 描述后台直接开启新会话的参数（R-627）。
type StartSessionOpts struct {
	Tool        string
	Cwd         string
	Model       string
	Mode        string
	Prompt      string
	Tag         string // 日志文件名标记
	ReadOnly    bool
	LogDir      string
	InitWait    time.Duration
	Logf        func(format string, args ...any)
	AgyDriver   *AgyDriver
}

// StartSessionOut 是后台开启新会话的返回结果。
type StartSessionOut struct {
	Tool           string
	ConversationID string
	SessionKey     string
	LogPath        string
	PID            int
}

// StartManagedSession 在本机脱离终端窗口以后台进程启动 agy 或 codex 新会话（R-627）。
// Claude Code 永远拒绝自动启动。
func StartManagedSession(ctx context.Context, opts StartSessionOpts) (StartSessionOut, error) {
	tool := strings.ToLower(strings.TrimSpace(opts.Tool))
	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" {
		return StartSessionOut{}, errors.New("缺少启动提示词")
	}
	switch tool {
	case protocol.ToolAgy:
		return startAgySession(ctx, opts, prompt)
	case protocol.ToolCodex:
		return startCodexSession(ctx, opts, prompt)
	case protocol.ToolClaude:
		return StartSessionOut{}, errors.New("Claude Code 仅支持观察与手动开启，不支持自动开启会话")
	default:
		return StartSessionOut{}, fmt.Errorf("不支持自动开启工具 %q", tool)
	}
}

func startAgySession(ctx context.Context, opts StartSessionOpts, prompt string) (StartSessionOut, error) {
	drv := opts.AgyDriver
	if drv == nil {
		drv = &AgyDriver{
			LogDir:        opts.LogDir,
			SpawnInitWait: opts.InitWait,
			Logf:          opts.Logf,
		}
	}
	bin, err := drv.resolveAgyBin()
	if err != nil {
		return StartSessionOut{}, fmt.Errorf("未找到 agy 命令：%w", err)
	}
	ver, err := drv.AgyVersion(ctx, bin)
	if err != nil {
		return StartSessionOut{}, fmt.Errorf("读取 agy 版本失败：%w", err)
	}
	if !AgyVersionAtLeast(ver, agyHeadlessMinVersion) {
		return StartSessionOut{}, fmt.Errorf("本机 agy 版本 %s 低于最低要求 %s，请先更新 agy", ver, agyHeadlessMinVersion)
	}
	tag := opts.Tag
	if tag == "" {
		tag = "start"
	}
	res, err := drv.spawnHeadless(ctx, bin, SpawnRequest{
		HandoffCode: tag,
		Model:       opts.Model,
		Cwd:         opts.Cwd,
		Prompt:      prompt,
	})
	if err != nil {
		return StartSessionOut{}, err
	}
	return StartSessionOut{
		Tool:           protocol.ToolAgy,
		ConversationID: res.ConversationID,
		SessionKey:     protocol.SessionKey(protocol.ToolAgy, res.ConversationID),
	}, nil
}

// buildCodexExecArgs 组装非交互式 codex exec 启动参数（R-627）。
// 严格遵守安全边界：按是否只读定死 --sandbox，并用 -c approval_policy="never" 避免在无 TTY 下卡死。
func buildCodexExecArgs(prompt, cwd, model string, readOnly bool) []string {
	sandbox := "workspace-write"
	if readOnly {
		sandbox = "read-only"
	}
	args := []string{
		"exec",
		"--json",
		"-s", sandbox,
		"-c", `approval_policy="never"`,
	}
	if strings.TrimSpace(cwd) != "" {
		args = append(args, "-C", strings.TrimSpace(cwd))
	}
	if m := strings.TrimSpace(model); m != "" {
		args = append(args, "-m", m)
	}
	args = append(args, prompt)
	return args
}

func startCodexSession(ctx context.Context, opts StartSessionOpts, prompt string) (StartSessionOut, error) {
	bin, err := FindTool("codex")
	if err != nil {
		return StartSessionOut{}, fmt.Errorf("未找到 codex 命令：%w", err)
	}
	args := buildCodexExecArgs(prompt, opts.Cwd, opts.Model, opts.ReadOnly)
	dir := strings.TrimSpace(opts.LogDir)
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "kitestring-codex-spawn")
	} else {
		dir = filepath.Join(dir, "codex-spawn")
	}
	_ = os.MkdirAll(dir, 0o700)
	pruneOldLogs(dir, agySpawnLogKeep)
	tag := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return -1
	}, opts.Tag)
	if tag == "" {
		tag = "start"
	}
	logPath := filepath.Join(dir, fmt.Sprintf("%s-%s.jsonl", time.Now().Format("20060102-150405"), tag))
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return StartSessionOut{}, fmt.Errorf("创建 codex 记录文件失败：%w", err)
	}
	cmd := exec.Command(bin, args...)
	if cwd := strings.TrimSpace(opts.Cwd); cwd != "" {
		if st, serr := os.Stat(cwd); serr == nil && st.IsDir() {
			cmd.Dir = cwd
		}
	}
	cmd.Env = withToolDirInPath(codexChildEnv(os.Environ()), bin)
	cmd.Stdin = nil
	cmd.Stdout = f
	cmd.Stderr = f
	detachProc(cmd)
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		return StartSessionOut{}, fmt.Errorf("启动 codex 失败：%w", err)
	}
	_ = f.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	if opts.Logf != nil {
		opts.Logf("codex 新会话进程已启动 pid=%d 记录=%s", pid, logPath)
	}

	wait := opts.InitWait
	if wait <= 0 {
		wait = 20 * time.Second
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		tid, errMsg := scanCodexThreadID(logPath)
		if tid != "" {
			_ = cmd.Process.Release()
			return StartSessionOut{
				Tool:           protocol.ToolCodex,
				ConversationID: tid,
				SessionKey:     protocol.SessionKey(protocol.ToolCodex, tid),
				LogPath:        logPath,
				PID:            pid,
			}, nil
		}
		select {
		case werr := <-exited:
			tid, errMsg = scanCodexThreadID(logPath)
			if tid != "" {
				return StartSessionOut{
					Tool:           protocol.ToolCodex,
					ConversationID: tid,
					SessionKey:     protocol.SessionKey(protocol.ToolCodex, tid),
					LogPath:        logPath,
					PID:            pid,
				}, nil
			}
			if errMsg == "" {
				errMsg = oneLineClip(readHead(logPath, 400), 200)
			}
			return StartSessionOut{}, fmt.Errorf("codex 未建成新会话就退出（%v）：%s", werr, errMsg)
		case <-deadline.C:
			_ = cmd.Process.Kill()
			return StartSessionOut{}, fmt.Errorf("%s 内未收到 codex 新会话 ID", wait)
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return StartSessionOut{}, ctx.Err()
		case <-tick.C:
			if errMsg != "" {
				_ = cmd.Process.Kill()
				return StartSessionOut{}, fmt.Errorf("codex 返回错误：%s", errMsg)
			}
		}
	}
}

func codexChildEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "CODEX_THREAD_ID=") || strings.HasPrefix(kv, "ANTIGRAVITY_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func scanCodexThreadID(path string) (tid, errMsg string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	for i := 0; i < 60; i++ {
		line, rerr := br.ReadString('\n')
		if strings.HasSuffix(line, "\n") {
			id, em := parseCodexJSONLine(line)
			if id != "" {
				return id, ""
			}
			if em != "" {
				return "", em
			}
		}
		if rerr != nil {
			return "", ""
		}
	}
	return "", ""
}

func parseCodexJSONLine(line string) (tid, errMsg string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return "", ""
	}
	var ev struct {
		Type      string `json:"type"`
		ThreadID  string `json:"thread_id"`
		SessionID string `json:"session_id"`
		Message   string `json:"message"`
		Error     any    `json:"error"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil {
		return "", ""
	}
	if id := strings.TrimSpace(ev.ThreadID); id != "" {
		return id, ""
	}
	if id := strings.TrimSpace(ev.SessionID); id != "" {
		return id, ""
	}
	if ev.Type == "error" || ev.Type == "turn.failed" {
		if m := strings.TrimSpace(ev.Message); m != "" {
			return "", m
		}
		if s, ok := ev.Error.(string); ok && strings.TrimSpace(s) != "" {
			return "", strings.TrimSpace(s)
		}
	}
	return "", ""
}

// CreateIsolatedWorktree 在主仓库旁边的 .ks-worktrees 目录下创建独立 git worktree（R-627）。
// 避免多个写代码会话共享同一目录。
func CreateIsolatedWorktree(ctx context.Context, repoDir, projectName, shortID string) (string, error) {
	repoDir = strings.TrimSpace(repoDir)
	if repoDir == "" {
		return "", errors.New("缺少项目目录")
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	topOut, err := exec.CommandContext(cctx, "git", "-C", repoDir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("目录 %s 不是 git 仓库，无法创建独立工作目录：%w", repoDir, err)
	}
	top := strings.TrimSpace(string(topOut))
	if top == "" {
		return "", fmt.Errorf("无法确定 %s 的 git 仓库根目录", repoDir)
	}
	baseName := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.TrimSpace(projectName))
	if baseName == "" {
		baseName = filepath.Base(top)
	}
	if shortID == "" {
		shortID = strings.ToLower(protocol.NewID())
		if len(shortID) > 8 {
			shortID = shortID[len(shortID)-8:]
		}
	}
	wtRoot := filepath.Join(filepath.Dir(top), ".ks-worktrees")
	if err := os.MkdirAll(wtRoot, 0o755); err != nil {
		return "", fmt.Errorf("创建 worktree 父目录失败：%w", err)
	}
	wtPath := filepath.Join(wtRoot, baseName+"-"+shortID)
	cmd := exec.CommandContext(cctx, "git", "-C", top, "worktree", "add", "--detach", wtPath, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("创建独立工作目录失败：%v（%s）", err, oneLineClip(string(out), 200))
	}
	return wtPath, nil
}
