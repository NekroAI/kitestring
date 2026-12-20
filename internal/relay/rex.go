package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// Rex 集成：只用 rex 的文档化命令（new / window new / session ls / server status / version），
// 用参数数组调用，不经 shell；绝不用 rex send / send-key 往终端里打字。

// RexServerEnv 可指定 daemon 连接的 Rex 服务端点（如隔离测试用的 unix:///tmp/x.sock）；不设则用 rex 的本机默认端点。
const RexServerEnv = "KS_REX_SERVER"

// LaunchIDEnv 是纸鸢在 Rex 终端里开会话时传入的短标识：只用来把终端里的会话和开启请求对上，不能用于授权。
const LaunchIDEnv = "KS_LAUNCH_ID"

const (
	rexProbeTimeout  = 6 * time.Second
	rexActionTimeout = 20 * time.Second
)

// RexLocation 是找到的 rex 命令。
type RexLocation struct {
	Path   string
	Source string // path | app | user | known
	InPath bool
}

// rexSearchHook 供单测替换查找逻辑。
var rexSearchHook func() (RexLocation, bool)

// RexInstallDir 返回纸鸢一键安装 Rex 时使用的当前用户目录（与官方 --user 安装一致：类 Unix 为 ~/.local/bin）。
func RexInstallDir() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "Programs", "Rex")
	}
	return filepath.Join(home, ".local", "bin")
}

// rexCandidates 列出 PATH 之外的已知位置（官方 App、官方 --user 安装、WinGet 用户级包、纸鸢安装目录）。
func rexCandidates() []RexLocation {
	home, _ := os.UserHomeDir()
	var out []RexLocation
	add := func(p, src string) { out = append(out, RexLocation{Path: p, Source: src}) }
	switch runtime.GOOS {
	case "darwin":
		for _, apps := range []string{"/Applications", filepath.Join(home, "Applications")} {
			add(filepath.Join(apps, "Rex.app", "Contents", "Helpers", "Rex Server.rex", "Contents", "MacOS", "rex"), "app")
			add(filepath.Join(apps, "Rex.app", "Contents", "MacOS", "rex"), "app")
		}
		add(filepath.Join(home, "Library", "Application Support", "com.superlogical.rex", "RexServer", "Versions", "Current", "Rex Server.app", "Contents", "MacOS", "rex"), "app")
		add(filepath.Join(RexInstallDir(), "rex"), "user")
		add("/usr/local/bin/rex", "known")
		add("/opt/homebrew/bin/rex", "known")
	case "windows":
		add(filepath.Join(RexInstallDir(), "rex.exe"), "user")
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			if m, _ := filepath.Glob(filepath.Join(la, "Microsoft", "WinGet", "Packages", "Superlogical.RexServer_*", "rex.exe")); len(m) > 0 {
				add(m[0], "known")
			}
			add(filepath.Join(la, "Microsoft", "WinGet", "Links", "rex.exe"), "known")
		}
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			add(filepath.Join(pf, "Rex Server", "rex.exe"), "known")
		}
	default:
		add(filepath.Join(RexInstallDir(), "rex"), "user")
		add("/usr/local/bin/rex", "known")
		add("/usr/bin/rex", "known")
	}
	return out
}

// FindRex 找本机 rex：先 PATH，再官方 App 与常见安装位置。PATH 里没有不等于没装。
func FindRex() (RexLocation, bool) {
	if rexSearchHook != nil {
		return rexSearchHook()
	}
	var inPath string
	if p, err := exec.LookPath("rex"); err == nil && p != "" {
		inPath = p
	}
	if inPath != "" {
		return RexLocation{Path: inPath, Source: "path", InPath: true}, true
	}
	for _, c := range rexCandidates() {
		if st, err := os.Stat(c.Path); err == nil && !st.IsDir() {
			if runtime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0 {
				continue
			}
			return c, true
		}
	}
	return RexLocation{}, false
}

// RexCLI 调用本机 rex。Run 可在单测里替换。
type RexCLI struct {
	Bin    string
	Server string // 为空时读 KS_REX_SERVER，再为空用 rex 默认的本机端点
	Run    func(ctx context.Context, bin string, args ...string) (stdout []byte, stderr string, err error)
}

func (c *RexCLI) server() string {
	if c.Server != "" {
		return c.Server
	}
	return strings.TrimSpace(os.Getenv(RexServerEnv))
}

// globalArgs：只连指定的本机端点、不自动拉起服务（自动拉起的服务在最后一个客户端断开后就会退出）。
func (c *RexCLI) globalArgs(timeout time.Duration) []string {
	args := []string{"--autostart=false", "--color", "never", "--timeout", fmt.Sprintf("%ds", int(timeout/time.Second))}
	if s := c.server(); s != "" {
		args = append([]string{"-S", s}, args...)
	}
	return args
}

func (c *RexCLI) run(ctx context.Context, timeout time.Duration, args ...string) ([]byte, string, error) {
	full := append(c.globalArgs(timeout), args...)
	cctx, cancel := context.WithTimeout(ctx, timeout+5*time.Second)
	defer cancel()
	if c.Run != nil {
		return c.Run(cctx, c.Bin, full...)
	}
	cmd := exec.CommandContext(cctx, c.Bin, full...)
	cmd.Env = rexEnv(os.Environ(), c.server())
	stderr := &limitedBuffer{max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	return out, stderr.String(), err
}

// rexEnv：daemon 自己可能运行在某个 Rex 终端里（继承了 REX_BLOCK 等），不能让 rex 据此选目标。
func rexEnv(env []string, server string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		switch strings.ToUpper(k) {
		case "REX_BLOCK", "REX_SESSION", "REX_WINDOW", "REX_CLIENT", "REX_SERVER":
			continue
		case "REX_AUTOSTART":
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "REX_AUTOSTART=0")
	if server != "" {
		out = append(out, "REX_SERVER="+server)
	}
	return out
}

// RexVersion 读 rex version --json；读到的不是 Rex（如 Debian 上同名的 (R)?ex 包）时报错。
func (c *RexCLI) Version(ctx context.Context) (string, string, error) {
	cctx, cancel := context.WithTimeout(ctx, rexProbeTimeout)
	defer cancel()
	var out []byte
	var stderr string
	var err error
	if c.Run != nil {
		out, stderr, err = c.Run(cctx, c.Bin, "version", "--json")
	} else {
		cmd := exec.CommandContext(cctx, c.Bin, "version", "--json")
		cmd.Env = rexEnv(os.Environ(), "")
		buf := &limitedBuffer{max: 2048}
		cmd.Stderr = buf
		out, err = cmd.Output()
		stderr = buf.String()
	}
	if err != nil {
		return "", "", fmt.Errorf("rex version 失败：%v %s", err, oneLineClip(stderr, 120))
	}
	var v struct {
		Version     string `json:"rex_version"`
		Platform    string `json:"platform"`
		APIRevision int    `json:"api_revision"`
	}
	if json.Unmarshal(out, &v) != nil || strings.TrimSpace(v.Version) == "" {
		return "", "", errors.New("找到的 rex 命令不是 Rex 终端（读不出版本）")
	}
	return strings.TrimSpace(v.Version), strings.TrimSpace(v.Platform), nil
}

// ServerStatus 检查服务是否在跑并能连上。
func (c *RexCLI) ServerStatus(ctx context.Context) (state, note string) {
	out, stderr, err := c.run(ctx, rexProbeTimeout, "server", "status", "--json")
	if err == nil {
		var st struct {
			Version string `json:"rex_version"`
		}
		if json.Unmarshal(out, &st) == nil && st.Version != "" {
			return protocol.RexReady, ""
		}
		return protocol.RexUnreachable, "服务返回的内容读不懂"
	}
	low := strings.ToLower(stderr + " " + err.Error())
	switch {
	case strings.Contains(low, "not running"), strings.Contains(low, "no such file"), strings.Contains(low, "connection refused"), strings.Contains(low, "cannot find the file"):
		return protocol.RexStopped, "Rex 服务没有运行"
	case strings.Contains(low, "deadline"), strings.Contains(low, "timeout"), strings.Contains(low, "killed"):
		return protocol.RexUnreachable, "连接 Rex 服务超时"
	case strings.Contains(low, "permission denied"), strings.Contains(low, "access is denied"):
		return protocol.RexUnreachable, "没有权限连接 Rex 服务"
	}
	return protocol.RexUnreachable, "无法连接 Rex 服务：" + oneLineClip(stderr, 100)
}

// ProbeRex 用 daemon 的真实账号与环境检测 Rex：找命令、读版本、只读检查服务（不自动拉起）。
func ProbeRex(ctx context.Context, cli *RexCLI) protocol.RexInfo {
	info := protocol.RexInfo{
		CheckedAt:   time.Now().UTC(),
		Platform:    runtime.GOOS + "_" + runtime.GOARCH,
		Installable: RexInstallSupported(),
	}
	if cli == nil || cli.Bin == "" {
		loc, ok := FindRex()
		if !ok {
			info.State = protocol.RexNotInstalled
			info.Note = "找不到 rex 命令"
			return info
		}
		if cli == nil {
			cli = &RexCLI{}
		}
		cli.Bin = loc.Path
		info.Source = loc.Source
		info.InPath = loc.InPath
	}
	ver, _, err := cli.Version(ctx)
	if err != nil {
		info.State = protocol.RexUnsupported
		info.Note = oneLineClip(err.Error(), 120)
		return info
	}
	info.Version = ver
	if !AgyVersionAtLeast(ver, protocol.RexMinVersion) {
		info.State = protocol.RexUnsupported
		info.Note = fmt.Sprintf("Rex 版本 %s 过低，需要 %s 或更高", ver, protocol.RexMinVersion)
		return info
	}
	info.State, info.Note = cli.ServerStatus(ctx)
	return info
}

// RexInstallSupported：纸鸢能否在本平台一键安装 Rex（官方提供 zip 包的平台与架构）。
func RexInstallSupported() bool {
	switch runtime.GOOS {
	case "darwin", "linux", "windows":
	default:
		return false
	}
	return runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64"
}

// RexTerminal 是新建终端的位置；只留在设备端，不上报 Hub。
type RexTerminal struct {
	SessionID string
	WindowID  string
	BlockID   string
}

// RexSpawn 描述在 Rex 里开一个运行指定命令的终端。
type RexSpawn struct {
	SessionLabel string // 新建 rex session 时用
	WindowLabel  string
	Cwd          string
	Env          []string // NAME=VALUE，只放不敏感的短标识（会随终端保存）
	Argv         []string // 要运行的程序与参数（参数数组，不经 shell 拼接）
}

func (c *RexCLI) spawnArgs(sp RexSpawn) []string {
	var a []string
	if sp.Cwd != "" {
		a = append(a, "--cwd", sp.Cwd)
	}
	for _, kv := range sp.Env {
		a = append(a, "--env", kv)
	}
	a = append(a, "--keep-open", "--json")
	return a
}

// 命令超时或回包损坏时，服务端可能已经创建了终端。
var ErrRexUncertain = errors.New("无法确认是否已创建 Rex 终端")

func rexSpawnError(err error, stderr string) error {
	s := strings.ToLower(stderr + " " + err.Error())
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || strings.Contains(s, "timeout") || strings.Contains(s, "timed out") || strings.Contains(s, "signal: killed") || strings.Contains(s, "eof") {
		return ErrRexUncertain
	}
	return fmt.Errorf("在 Rex 里创建终端失败：%v %s", err, oneLineClip(stderr, 160))
}

// NewSession 新建 rex session，首个窗口直接运行命令。没有图形客户端、没有已打开的标签页也能建。
func (c *RexCLI) NewSession(ctx context.Context, sp RexSpawn) (RexTerminal, error) {
	args := []string{"new", sp.SessionLabel}
	if sp.WindowLabel != "" {
		args = append(args, "--window", sp.WindowLabel)
	}
	args = append(args, c.spawnArgs(sp)...)
	args = append(args, "--")
	args = append(args, sp.Argv...)
	out, stderr, err := c.run(ctx, rexActionTimeout, args...)
	if err != nil {
		return RexTerminal{}, rexSpawnError(err, stderr)
	}
	var r struct {
		SessionID string `json:"session_id"`
		Windows   []struct {
			WindowID string   `json:"window_id"`
			BlockIDs []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if json.Unmarshal(out, &r) != nil || r.SessionID == "" || len(r.Windows) == 0 {
		return RexTerminal{}, ErrRexUncertain
	}
	t := RexTerminal{SessionID: r.SessionID, WindowID: r.Windows[0].WindowID}
	if len(r.Windows[0].BlockIDs) > 0 {
		t.BlockID = r.Windows[0].BlockIDs[0]
	}
	return t, nil
}

// NewWindow 在已有 session（用完整 ID 指定）里新建窗口运行命令，不抢当前焦点。
func (c *RexCLI) NewWindow(ctx context.Context, sessionID string, sp RexSpawn) (RexTerminal, error) {
	args := []string{"window", "new", "-s", sessionID}
	if sp.WindowLabel != "" {
		args = append(args, sp.WindowLabel)
	}
	args = append(args, "--focus=false")
	args = append(args, c.spawnArgs(sp)...)
	args = append(args, "--")
	args = append(args, sp.Argv...)
	out, stderr, err := c.run(ctx, rexActionTimeout, args...)
	if err != nil {
		low := strings.ToLower(stderr)
		if strings.Contains(low, "not found") || strings.Contains(low, "not a valid session") {
			return RexTerminal{}, ErrRexSessionGone
		}
		return RexTerminal{}, rexSpawnError(err, stderr)
	}
	var r struct {
		WindowID string   `json:"window_id"`
		BlockIDs []string `json:"block_ids"`
	}
	if json.Unmarshal(out, &r) != nil || r.WindowID == "" {
		return RexTerminal{}, ErrRexUncertain
	}
	t := RexTerminal{SessionID: sessionID, WindowID: r.WindowID}
	if len(r.BlockIDs) > 0 {
		t.BlockID = r.BlockIDs[0]
	}
	return t, nil
}

// ErrRexSessionGone 表示记下的 rex session 已不存在（被用户关掉或 Rex 重启没恢复）。
var ErrRexSessionGone = errors.New("Rex session 已不存在")

// SessionExists 按完整 ID 核对 session 仍在。
func (c *RexCLI) SessionExists(ctx context.Context, id string) (bool, error) {
	out, stderr, err := c.run(ctx, rexProbeTimeout, "session", "ls", "--json")
	if err != nil {
		return false, fmt.Errorf("读取 Rex 会话列表失败：%v %s", err, oneLineClip(stderr, 120))
	}
	var r struct {
		Sessions []struct {
			ID string `json:"session_id"`
		} `json:"sessions"`
	}
	if json.Unmarshal(out, &r) != nil {
		return false, errors.New("读不懂 Rex 会话列表")
	}
	for _, s := range r.Sessions {
		if s.ID == id {
			return true, nil
		}
	}
	return false, nil
}

// RexLabel 把项目名、身份等规整成简短可辨认的标签：只留字母数字、中日韩文字与 - _ ·，最长 24 个字符。
func RexLabel(parts ...string) string {
	var segs []string
	for _, p := range parts {
		clean := strings.Map(func(r rune) rune {
			switch {
			case r == '-' || r == '_' || r == '·':
				return r
			case unicode.IsLetter(r) || unicode.IsDigit(r):
				return r
			case unicode.IsSpace(r):
				return '-'
			}
			return -1
		}, strings.TrimSpace(p))
		clean = strings.Trim(clean, "-_·")
		if clean != "" {
			segs = append(segs, clean)
		}
	}
	s := strings.Join(segs, "·")
	r := []rune(s)
	if len(r) > 24 {
		s = string(r[:24])
	}
	if s == "" {
		s = "kitestring"
	}
	return s
}

// Codex 的共享 app-server 复用已有进程，hook 继承不到 Rex 窗格和启动标识。
// 只在纸鸢新开的交互终端里使用独立进程，不动用户的共享服务和 codex exec。
const codexNoDaemonFlag = "--no-daemon"

// InteractiveLaunch 描述在交互终端里启动官方 CLI 的参数。
type InteractiveLaunch struct {
	Tool                       string
	Bin                        string
	SessionID                  string // Claude Code：用 --session-id 预先指定会话 ID
	Cwd                        string
	Model                      string
	Mode                       string
	ReadOnly                   bool
	CodexFullAccess            bool // 仅设备所有者开启默认完整访问且非只读 Codex Rex 会话时生效
	CodexAutoCompactTokenLimit int  // >0 时通过 Codex 原生 -c model_auto_compact_token_limit=<N> 传入
	Prompt                     string
}

// claudePermissionMode 把会话执行模式规整为 claude --permission-mode 的取值；
// 「自动处理」与未指定都不传，沿用用户本机设置，绝不传跳过确认的模式。
func claudePermissionMode(mode string, readOnly bool) string {
	if readOnly {
		return "plan"
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "plan":
		return "plan"
	case "accept_edits", "accept-edits", "acceptedits":
		return "acceptEdits"
	case "default":
		return "default"
	}
	return ""
}

// BuildInteractiveArgv 组装官方交互式启动语法：首条指令作为启动参数（不是送键），放在 -- 之后，
// 前导连字符、引号、换行都按原样传入；默认不传跳过权限确认参数，仅在设备所有者开启默认完整访问且非只读的 Codex Rex 会话中传入 -a never -s danger-full-access。
func BuildInteractiveArgv(l InteractiveLaunch) ([]string, error) {
	if strings.TrimSpace(l.Bin) == "" {
		return nil, errors.New("缺少可执行文件")
	}
	if interactiveWrapper(l.Bin) {
		return nil, fmt.Errorf("本机的 %s 是脚本包装（%s），不能安全地传入首条任务；请安装官方原生版本（.exe）", l.Tool, filepath.Base(l.Bin))
	}
	prompt := l.Prompt
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("缺少首条指令")
	}
	argv := []string{l.Bin}
	switch l.Tool {
	case protocol.ToolClaude:
		if l.SessionID == "" {
			return nil, errors.New("缺少会话 ID")
		}
		argv = append(argv, "--session-id", l.SessionID)
		if m := strings.TrimSpace(l.Model); m != "" {
			argv = append(argv, "--model", m)
		}
		if pm := claudePermissionMode(l.Mode, l.ReadOnly); pm != "" {
			argv = append(argv, "--permission-mode", pm)
		}
	case protocol.ToolCodex:
		argv = append(argv, codexNoDaemonFlag)
		if cwd := strings.TrimSpace(l.Cwd); cwd != "" {
			argv = append(argv, "-C", cwd)
		}
		if m := strings.TrimSpace(l.Model); m != "" {
			argv = append(argv, "-m", m)
		}
		if l.CodexAutoCompactTokenLimit > 0 {
			if err := protocol.ValidateCodexAutoCompactTokenLimit(l.CodexAutoCompactTokenLimit); err != nil {
				return nil, err
			}
			argv = append(argv, "-c", fmt.Sprintf("model_auto_compact_token_limit=%d", l.CodexAutoCompactTokenLimit))
		}
		if l.ReadOnly || strings.EqualFold(strings.TrimSpace(l.Mode), protocol.SessionModePlan) {
			// 只读身份和计划模式强制使用 Codex 自带的只读沙箱，绝不因完整访问开关放宽权限
			argv = append(argv, "-s", "read-only")
		} else if l.CodexFullAccess {
			argv = append(argv, "-a", "never", "-s", "danger-full-access")
		}
	default:
		return nil, fmt.Errorf("不支持在 Rex 终端里开启 %q", l.Tool)
	}
	argv = append(argv, "--", prompt)
	return argv, nil
}

func interactiveWrapper(bin string) bool {
	switch strings.ToLower(filepath.Ext(bin)) {
	case ".cmd", ".bat", ".ps1":
		return true
	}
	return false
}
