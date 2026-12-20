package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

const (
	// CodexMinVersion 是支持 codex exec --json 与 login status 的最低版本（R-627）。
	CodexMinVersion = protocol.CodexMinVersion
)

// ToolProbeRunner 允许单测替换外部 CLI 命令执行。
type ToolProbeRunner struct {
	LookPath func(file string) (string, error)
	Run      func(ctx context.Context, bin string, args ...string) (stdout []byte, stderr string, err error)
	Now      func() time.Time
	// Logf 可选：记下读不到版本等检测失败的原因（R-731），便于事后排查。
	Logf func(format string, args ...any)
}

// probeVersionAttempts / probeVersionTimeout：读 --version 的尝试次数与单次超时（R-731）。
// --version 平时零点几秒返回；偶发卡住时（实测 daemon 日志里 agy --version 被 20 秒超时杀掉）再试一次，
// 不让一次卡顿把已装好的工具报成「版本过低」。
const (
	probeVersionAttempts = 2
	probeVersionTimeout  = 8 * time.Second
)

func (r *ToolProbeRunner) logf(format string, args ...any) {
	if r != nil && r.Logf != nil {
		r.Logf(format, args...)
	}
}

// readVersion 运行 <bin> --version 取 x.y.z，失败或读不出版本号时重试；都失败返回最后一次的原因。
func (r *ToolProbeRunner) readVersion(ctx context.Context, bin string) (string, error) {
	var lastErr error
	for i := 0; i < probeVersionAttempts; i++ {
		if ctx.Err() != nil {
			break
		}
		vctx, cancel := context.WithTimeout(ctx, probeVersionTimeout)
		out, stderr, err := r.run(vctx, bin, "--version")
		cancel()
		if err == nil {
			if v := ParseAgyVersion(string(out)); v != "" {
				return v, nil
			}
			lastErr = fmt.Errorf("输出里没有版本号：%s", oneLineClip(string(out), 80))
			continue
		}
		if msg := oneLineClip(stderr, 200); msg != "" {
			lastErr = fmt.Errorf("%v：%s", err, msg)
		} else {
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	return "", lastErr
}

func (r *ToolProbeRunner) lookPath(file string) (string, error) {
	if r != nil && r.LookPath != nil {
		return r.LookPath(file)
	}
	return FindTool(file)
}

func (r *ToolProbeRunner) run(ctx context.Context, bin string, args ...string) ([]byte, string, error) {
	if r != nil && r.Run != nil {
		return r.Run(ctx, bin, args...)
	}
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Env = withToolDirInPath(agyChildEnv(os.Environ()), bin)
	stderr := &limitedBuffer{max: 2048}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	return out, stderr.String(), err
}

func (r *ToolProbeRunner) now() time.Time {
	if r != nil && r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// ProbeAllTools 检测本机 Antigravity、Codex、Claude Code 的安装状态、版本与登录态（R-627）。
// 同时复用 agy usage --json 输出返回 AgyQuota，避免重复调用。
// 绝不读取或上报任何账号邮箱、Token 或凭据原文。
func ProbeAllTools(ctx context.Context, runner *ToolProbeRunner) ([]protocol.DeviceToolInfo, *protocol.AgyQuota) {
	now := runner.now()
	agyInfo, quota := probeAgy(ctx, runner, now)
	codexInfo := probeCodex(ctx, runner, now)
	claudeInfo := probeClaude(ctx, runner, now)
	return []protocol.DeviceToolInfo{agyInfo, codexInfo, claudeInfo}, quota
}

func probeAgy(ctx context.Context, r *ToolProbeRunner, now time.Time) (protocol.DeviceToolInfo, *protocol.AgyQuota) {
	info := protocol.DeviceToolInfo{
		Tool:       protocol.ToolAgy,
		AuthState:  protocol.AuthUnknown,
		AuthSource: protocol.AuthSourceAuto,
		CheckedAt:  now,
	}
	bin, err := r.lookPath("agy")
	if err != nil {
		return info, nil
	}
	info.Installed = true
	if v, verr := r.readVersion(ctx, bin); verr == nil {
		info.Version = v
		info.MinVersionOK = AgyVersionAtLeast(info.Version, agyHeadlessMinVersion)
	} else {
		r.logf("读不到 agy 版本：%v", verr)
	}
	if !AgyVersionAtLeast(info.Version, AgyUsageMinVersion) {
		return info, nil
	}
	out, stderr, uerr := r.run(ctx, bin, "usage", "--json")
	if uerr == nil {
		if q, perr := ParseAgyUsageJSON(out, now); perr == nil && q != nil {
			info.AuthState = protocol.AuthLoggedIn
			return info, q
		}
	}
	combined := strings.ToLower(string(out) + " " + stderr)
	if uerr != nil {
		combined += " " + strings.ToLower(uerr.Error())
	}
	if looksLoggedOut(combined) {
		info.AuthState = protocol.AuthLoggedOut
		return info, nil
	}
	info.AuthState = protocol.AuthUnknown
	return info, nil
}

// ProbeInteractiveTool 只检查即将启动的那个程序，防止拿其他路径的登录快照放行。
func ProbeInteractiveTool(ctx context.Context, tool, bin string) protocol.DeviceToolInfo {
	r := &ToolProbeRunner{LookPath: func(string) (string, error) { return bin, nil }}
	if tool == protocol.ToolCodex {
		return probeCodex(ctx, r, r.now())
	}
	return probeClaude(ctx, r, r.now())
}

type codexHelpCaps struct {
	noDaemon    bool
	fullAccess  bool
	autoCompact bool
}

func hasOptionFlag(fields []string, longFlag string) bool {
	if len(fields) == 0 {
		return false
	}
	if fields[0] == longFlag {
		return true
	}
	return len(fields) >= 2 && strings.HasPrefix(fields[0], "-") && strings.HasSuffix(fields[0], ",") && fields[1] == longFlag
}

func parseCodexHelpCaps(help string) codexHelpCaps {
	var caps codexHelpCaps
	var hasApproval, hasSandbox, hasConfig bool
	for _, line := range strings.Split(help, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == codexNoDaemonFlag {
			caps.noDaemon = true
		}
		if hasOptionFlag(fields, "--ask-for-approval") {
			hasApproval = true
		}
		if hasOptionFlag(fields, "--sandbox") {
			hasSandbox = true
		}
		if hasOptionFlag(fields, "--config") {
			hasConfig = true
		}
	}
	caps.fullAccess = hasApproval && hasSandbox && strings.Contains(help, "danger-full-access") && strings.Contains(help, "never")
	caps.autoCompact = hasConfig
	return caps
}

// 以本机 CLI 公布的顶层选项为准，不凭版本号假定发行渠道支持这些参数。
func probeCodexHelpCaps(ctx context.Context, r *ToolProbeRunner, bin string) codexHelpCaps {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, _, err := r.run(cctx, bin, "--help")
	if err != nil {
		return codexHelpCaps{}
	}
	return parseCodexHelpCaps(string(out))
}

func supportsCodexNoDaemon(ctx context.Context, r *ToolProbeRunner, bin string) bool {
	return probeCodexHelpCaps(ctx, r, bin).noDaemon
}

// supportsCodexQueue 只读检查本机 codex CLI 是否提供 `codex queue --thread --message` 子命令（R-902）。
// 不触碰登录态、凭据或远端接口。
func supportsCodexQueue(ctx context.Context, r *ToolProbeRunner, bin string) bool {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, _, err := r.run(cctx, bin, "queue", "--help")
	if err != nil {
		return false
	}
	text := string(out)
	return strings.Contains(text, "--thread") && strings.Contains(text, "--message")
}

// SupportsCodexQueue 检查指定 codex 可执行文件是否支持官方 queue --thread --message 子命令。
func SupportsCodexQueue(ctx context.Context, bin string) bool {
	if strings.TrimSpace(bin) == "" || interactiveWrapper(bin) {
		return false
	}
	r := &ToolProbeRunner{}
	return supportsCodexQueue(ctx, r, bin)
}

func probeCodex(ctx context.Context, r *ToolProbeRunner, now time.Time) protocol.DeviceToolInfo {
	info := protocol.DeviceToolInfo{
		Tool:       protocol.ToolCodex,
		AuthState:  protocol.AuthUnknown,
		AuthSource: protocol.AuthSourceAuto,
		CheckedAt:  now,
	}
	bin, err := r.lookPath("codex")
	if err != nil {
		return info
	}
	info.Installed = true
	info.WrapperOnly = interactiveWrapper(bin)
	if v, verr := r.readVersion(ctx, bin); verr == nil {
		info.Version = v
		info.MinVersionOK = AgyVersionAtLeast(info.Version, CodexMinVersion)
	} else {
		r.logf("读不到 codex 版本：%v", verr)
	}
	helpCaps := probeCodexHelpCaps(ctx, r, bin)
	info.CodexNoDaemon = helpCaps.noDaemon
	info.CodexFullAccess = helpCaps.fullAccess
	info.CodexAutoCompact = helpCaps.autoCompact
	info.CodexQueue = supportsCodexQueue(ctx, r, bin)
	out, stderr, lerr := r.run(ctx, bin, "login", "status")
	text := strings.TrimSpace(string(out))
	low := strings.ToLower(text + " " + stderr)
	if lerr == nil && strings.Contains(low, "logged in") && !looksLoggedOut(low) {
		info.AuthState = protocol.AuthLoggedIn
		switch {
		case strings.Contains(low, "chatgpt"):
			info.AuthNote = "ChatGPT 账号"
		case strings.Contains(low, "api key"):
			info.AuthNote = "API 密钥"
		}
		return info
	}
	if looksLoggedOut(low) || strings.Contains(low, "not logged in") {
		info.AuthState = protocol.AuthLoggedOut
		return info
	}
	info.AuthState = protocol.AuthUnknown
	return info
}

func probeClaude(ctx context.Context, r *ToolProbeRunner, now time.Time) protocol.DeviceToolInfo {
	info := protocol.DeviceToolInfo{
		Tool:       protocol.ToolClaude,
		AuthState:  protocol.AuthUnknown,
		AuthSource: protocol.AuthSourceAuto,
		CheckedAt:  now,
	}
	bin, err := r.lookPath("claude")
	if err != nil {
		return info
	}
	info.Installed = true
	info.WrapperOnly = interactiveWrapper(bin)
	if v, verr := r.readVersion(ctx, bin); verr == nil {
		info.Version = v
		// 在 Rex 终端里开启要用 --session-id 预先指定会话 ID
		info.MinVersionOK = AgyVersionAtLeast(info.Version, protocol.ClaudeMinVersion)
	} else {
		r.logf("读不到 claude 版本：%v", verr)
	}
	out, stderr, aerr := r.run(ctx, bin, "auth", "status", "--json")
	if len(out) > 0 {
		var raw struct {
			LoggedIn   *bool  `json:"loggedIn"`
			AuthMethod string `json:"authMethod"`
		}
		if json.Unmarshal(out, &raw) == nil && raw.LoggedIn != nil {
			if *raw.LoggedIn && aerr == nil {
				info.AuthState = protocol.AuthLoggedIn
				if m := strings.TrimSpace(raw.AuthMethod); m != "" && !strings.Contains(m, "@") && len(m) <= 32 {
					info.AuthNote = m
				}
			} else {
				info.AuthState = protocol.AuthLoggedOut
			}
			return info
		}
	}
	low := strings.ToLower(string(out) + " " + stderr)
	if looksLoggedOut(low) {
		info.AuthState = protocol.AuthLoggedOut
		return info
	}
	info.AuthState = protocol.AuthUnknown
	return info
}

func looksLoggedOut(s string) bool {
	for _, kw := range []string{
		"not logged in",
		"not signed in",
		"not authenticated",
		"unauthenticated",
		"unauthorized",
		"please log in",
		"please login",
		"please sign in",
		"sign in required",
		"run `agy login`",
		"run `codex login`",
		"login required",
		"no credentials",
		"missing credentials",
		"invalid_grant",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}
