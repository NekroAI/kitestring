package relay

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

const (
	// CodexMinVersion 是支持 codex exec --json 与 login status 的最低版本（R-627）。
	CodexMinVersion = "0.1.0"
)

// ToolProbeRunner 允许单测替换外部 CLI 命令执行。
type ToolProbeRunner struct {
	LookPath func(file string) (string, error)
	Run      func(ctx context.Context, bin string, args ...string) (stdout []byte, stderr string, err error)
	Now      func() time.Time
}

func (r *ToolProbeRunner) lookPath(file string) (string, error) {
	if r != nil && r.LookPath != nil {
		return r.LookPath(file)
	}
	return exec.LookPath(file)
}

func (r *ToolProbeRunner) run(ctx context.Context, bin string, args ...string) ([]byte, string, error) {
	if r != nil && r.Run != nil {
		return r.Run(ctx, bin, args...)
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Env = agyChildEnv(os.Environ())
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
	if out, _, verr := r.run(ctx, bin, "--version"); verr == nil {
		info.Version = ParseAgyVersion(string(out))
		info.MinVersionOK = AgyVersionAtLeast(info.Version, agyHeadlessMinVersion)
	}
	if !AgyVersionAtLeast(info.Version, AgyUsageMinVersion) {
		return info, nil
	}
	out, stderr, uerr := r.run(ctx, bin, "usage", "--json")
	if uerr == nil {
		if q, perr := ParseAgyUsageJSON(out, now); perr == nil && q != nil {
			info.AuthState = protocol.AuthLoggedIn
			info.AuthNote = "已登录"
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
	if out, _, verr := r.run(ctx, bin, "--version"); verr == nil {
		info.Version = ParseAgyVersion(string(out))
		info.MinVersionOK = info.Version != "" && AgyVersionAtLeast(info.Version, CodexMinVersion)
	}
	out, stderr, lerr := r.run(ctx, bin, "login", "status")
	text := strings.TrimSpace(string(out))
	low := strings.ToLower(text + " " + stderr)
	if lerr == nil && strings.Contains(low, "logged in") {
		info.AuthState = protocol.AuthLoggedIn
		switch {
		case strings.Contains(low, "chatgpt"):
			info.AuthNote = "ChatGPT 账号"
		case strings.Contains(low, "api key"):
			info.AuthNote = "API 密钥"
		default:
			info.AuthNote = "已登录"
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
	if out, _, verr := r.run(ctx, bin, "--version"); verr == nil {
		info.Version = ParseAgyVersion(string(out))
		info.MinVersionOK = true // Claude Code 仅观察，不驱动
	}
	out, stderr, aerr := r.run(ctx, bin, "auth", "status", "--json")
	if aerr == nil && len(out) > 0 {
		var raw struct {
			LoggedIn   *bool  `json:"loggedIn"`
			AuthMethod string `json:"authMethod"`
		}
		if json.Unmarshal(out, &raw) == nil && raw.LoggedIn != nil {
			if *raw.LoggedIn {
				info.AuthState = protocol.AuthLoggedIn
				if m := strings.TrimSpace(raw.AuthMethod); m != "" && !strings.Contains(m, "@") && len(m) <= 32 {
					info.AuthNote = m
				} else {
					info.AuthNote = "已登录"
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
