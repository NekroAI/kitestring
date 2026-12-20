// Package install 负责把 ks 接入本机的 Claude Code 与 Codex（hook + MCP），并注册常驻服务。
// 所有改动前先备份；--dry-run 只打印将要做的事（D21）。
package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/profile"
)

// ClaudeEvents 是接入 Claude Code 的 hook 事件（见 hook-matrix.md）。
var ClaudeEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PermissionRequest", "Notification", "Stop", "SubagentStart", "SubagentStop", "PreCompact", "SessionEnd"}

// CodexEvents 是接入 Codex 的 hook 事件。
var CodexEvents = []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "Stop", "Interrupt", "SubagentStart", "SubagentStop", "PreCompact", "PostCompact"}

// MCPTools 是 ks mcp 提供的工具，Codex 需要逐个配置免审批。
var MCPTools = []string{"req_list", "req_get", "req_create", "req_update_status", "evidence_attach", "decision_raise", "decision_withdraw", "decision_answer", "away_set", "away_escalate", "morning_set", "session_link_req", "handoff_write"}

const (
	mcpName           = "kitestring"
	claudeAllowMCP    = "mcp__" + mcpName
	claudeAllowBashKS = "Bash(ks *)"
	codexRulesFile    = "kitestring.rules"
	codexAllowKSRule  = `prefix_rule(pattern=["ks"], decision="allow")`
	tomlBegin         = "# >>> kitestring (由 ks install 管理，请勿手改) >>>"
	tomlEnd           = "# <<< kitestring <<<"
	launchLabel       = "ai.nekro.kitestring"
)

// Options 控制安装范围。
type Options struct {
	KS          string // ks 可执行文件绝对路径
	Claude      bool
	Codex       bool
	Agy         bool // 接入 Google Antigravity（agy）
	DSH         bool // 接入 DeepSeek Harness（DSH）Host 插件
	DSHExplicit bool // 是否显式要求接入/移除 DSH（显式时缺少 DSH 会报错；隐式仅在检测到 DSH 时执行）
	DSHProfiles []string
	Daemon      bool // 注册 daemon 常驻服务
	Hub         bool // 注册 hub 常驻服务
	// NoAutostart：Windows 上注册服务但不随登录启动（任务计划程序不加登录触发器）
	NoAutostart bool
	// ClaudeDirs 是命令行指定的 Claude 配置目录（R-240）；安装时并入本机记录，卸载时只处理这些（为空则处理全部）
	ClaudeDirs  []profile.Dir
	Status      bool // 只列出各配置目录的接入状态
	HubAddr     string
	HubFilesDir string // hub 服务的 --files-dir（R-353）；空 = 沿用已安装 hub 服务里的目录，没有则用默认目录（R-354）
	// HubFilesDirDefault：显式改回默认附件目录（--hub-files-dir default，R-354）
	HubFilesDirDefault bool
	// HubLauncher：hub 服务经这个固定启动器运行（macOS，R-354），空 = 直接运行 ks
	HubLauncher string
	DryRun      bool
	Out         io.Writer
}

// Run 执行安装或卸载。
func Run(o Options, uninstall bool) error {
	if o.Out == nil {
		o.Out = os.Stdout
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if o.Status {
		return status(o, home)
	}
	var errs []error
	step := func(name string, fn func() error) {
		if err := fn(); err != nil {
			errs = append(errs, fmt.Errorf("%s：%w", name, err))
			fmt.Fprintf(o.Out, "✗ %s：%v\n", name, err)
		}
	}
	if o.Claude {
		dirs, err := claudeTargets(o, home, uninstall)
		if err != nil {
			return err
		}
		for _, d := range dirs {
			if len(dirs) > 1 || !profile.IsDefault(home, d) {
				fmt.Fprintf(o.Out, "\n[Claude 配置 %s]\n", configLabel(home, d))
			}
			step("Claude hooks（"+configLabel(home, d)+"）", func() error { return claudeHooks(o, d, uninstall) })
			step("Claude MCP（"+configLabel(home, d)+"）", func() error { return claudeMCP(o, home, d, uninstall) })
		}
	}
	if o.Codex {
		step("Codex hooks", func() error { return codexHooks(o, home, uninstall) })
		step("Codex MCP", func() error { return codexMCP(o, home, uninstall) })
		step("Codex 命令放行规则", func() error { return codexRules(o, home, uninstall) })
	}
	if o.Agy {
		step("Antigravity（agy）", func() error { return agyInstall(o, home, uninstall) })
	}
	if o.DSH {
		step("DeepSeek Harness（DSH）", func() error { return dshInstall(o, home, uninstall) })
	}
	if o.Daemon {
		step("daemon 服务", func() error { return service(o, home, "daemon", []string{o.KS, "daemon"}, uninstall) })
	}
	if o.Hub {
		step("hub 服务", func() error {
			if !uninstall {
				if note := resolveHubFilesDir(&o, runtime.GOOS, home); note != "" {
					fmt.Fprintln(o.Out, "  "+note)
				}
				if runtime.GOOS == "darwin" && o.HubLauncher == "" {
					o.HubLauncher = ensureLauncher(o, home) // R-354：缺失时先装，已有的不替换
				}
			}
			return service(o, home, "hub", hubArgv(o), uninstall)
		})
	}
	if o.Codex && !uninstall && !o.DryRun {
		fmt.Fprintln(o.Out, "\n下一步（Codex 安全要求，需要你亲自操作）：打开 codex，输入 /hooks，把 ks hook codex ... 的各条 hook 设为信任。")
	}
	return errors.Join(errs...)
}

// backup 在修改前复制一份带时间戳的备份。
func backup(o Options, path string) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	dst := fmt.Sprintf("%s.ks-bak-%s", path, time.Now().Format("20060102-150405"))
	if o.DryRun {
		fmt.Fprintf(o.Out, "  将备份 %s → %s\n", path, dst)
		return nil
	}
	fmt.Fprintf(o.Out, "  已备份 %s → %s\n", path, dst)
	return os.WriteFile(dst, b, 0o600)
}

func writeFile(o Options, path string, data []byte, perm os.FileMode) error {
	if o.DryRun {
		fmt.Fprintf(o.Out, "  将写入 %s（%d 字节）\n", path, len(data))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, perm)
}

func hookCommand(ks, tool, event string) string {
	return fmt.Sprintf("%s hook %s %s", shellQuote(ks), tool, event)
}

// hookGOOS 是写 hook 时按哪个系统的写法（测试里替换）。
var hookGOOS = runtime.GOOS

// hookEntry 是一条 ks 的 hook。macOS / Linux 写成一行 shell 命令。
// Windows 上 Claude Code 优先用 Git Bash 跑命令、没有时用 PowerShell，两者对路径和引号的规则不同：
// 写成 command（程序）加 args（参数），Claude Code 直接启动程序、不经过 shell。
// Codex 在 Windows 上用 cmd 跑 hook 命令：按 Windows 规则给路径加引号。
func hookEntry(ks, tool, event string) map[string]any {
	h := map[string]any{"type": "command", "timeout": 5}
	switch {
	case hookGOOS == "windows" && tool == "claude":
		h["command"], h["args"] = ks, []any{"hook", tool, event}
	case hookGOOS == "windows":
		h["command"] = fmt.Sprintf("%s hook %s %s", winQuote(ks), tool, event)
	default:
		h["command"] = hookCommand(ks, tool, event)
	}
	return h
}

// hookLine 把一条 hook 拼回一行（command 后面接上 args），用来认是不是 ks 写的、是不是最新的写法。
func hookLine(hm map[string]any) string {
	line, _ := hm["command"].(string)
	args, _ := hm["args"].([]any)
	for _, a := range args {
		if s, ok := a.(string); ok {
			line += " " + s
		}
	}
	return line
}

// unitContent 是 systemd --user 服务定义（parseServiceArgv 据此读回启动参数）。
func unitContent(role string, argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = shellQuote(a)
	}
	return fmt.Sprintf("[Unit]\nDescription=Kitestring %s\nAfter=network-online.target\n\n[Service]\nExecStart=%s\nRestart=always\nRestartSec=3\n\n[Install]\nWantedBy=default.target\n", role, strings.Join(quoted, " "))
}

func shellQuote(s string) string {
	if regexp.MustCompile(`^[A-Za-z0-9_./-]+$`).MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isOurs 判断一条 hook 命令是否由 ks 写入。
func isOurs(cmd, tool string) bool {
	return strings.Contains(cmd, " hook "+tool+" ") && strings.Contains(cmd, "ks")
}

// mergeHooks 在 Claude / Codex 共用的 hooks JSON 结构中替换 ks 的条目，保留用户的其他 hook。
func mergeHooks(root map[string]any, ks, tool string, events []string, remove bool) {
	hooks, _ := root["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for ev, groups := range hooks {
		list, _ := groups.([]any)
		var kept []any
		for _, g := range list {
			gm, _ := g.(map[string]any)
			inner, _ := gm["hooks"].([]any)
			var keptInner []any
			for _, hk := range inner {
				hm, _ := hk.(map[string]any)
				if isOurs(hookLine(hm), tool) {
					continue
				}
				keptInner = append(keptInner, hk)
			}
			if len(keptInner) > 0 {
				gm["hooks"] = keptInner
				kept = append(kept, gm)
			}
		}
		if len(kept) > 0 {
			hooks[ev] = kept
		} else {
			delete(hooks, ev)
		}
	}
	if !remove {
		for _, ev := range events {
			list, _ := hooks[ev].([]any)
			entry := map[string]any{"hooks": []any{hookEntry(ks, tool, ev)}}
			hooks[ev] = append(list, entry)
		}
	}
	if len(hooks) == 0 {
		delete(root, "hooks")
	} else {
		root["hooks"] = hooks
	}
}

func readJSON(path string) (map[string]any, error) {
	root := map[string]any{}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return root, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return root, nil
	}
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, fmt.Errorf("解析 %s 失败：%w", path, err)
	}
	return root, nil
}

func marshal(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return buf.Bytes()
}

func claudeHooks(o Options, dir string, remove bool) error {
	path := filepath.Join(dir, "settings.json")
	root, err := readJSON(path)
	if err != nil {
		return err
	}
	mergeHooks(root, o.KS, "claude", ClaudeEvents, remove)
	// 允许 agent 调用 kitestring 的 MCP 工具和 ks CLI 命令而不逐次询问（R-477）。
	perms, _ := root["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	allow, _ := perms["allow"].([]any)
	var kept []any
	for _, a := range allow {
		if a != claudeAllowMCP && a != claudeAllowBashKS {
			kept = append(kept, a)
		}
	}
	if !remove {
		kept = append(kept, claudeAllowMCP, claudeAllowBashKS)
	}
	if len(kept) > 0 {
		perms["allow"] = kept
	} else {
		delete(perms, "allow")
	}
	if len(perms) > 0 {
		root["permissions"] = perms
	} else {
		delete(root, "permissions")
	}
	if err := backup(o, path); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "✓ Claude hooks：%s\n", path)
	return writeFile(o, path, marshal(root), 0o644)
}

// claudeMCP 注册（或移除）user scope 的 MCP。非默认目录带上对应的 CLAUDE_CONFIG_DIR，默认目录则去掉它，
// 避免当前 shell 里的设置把默认目录的注册写到别处。
func claudeMCP(o Options, home, dir string, remove bool) error {
	bin, err := exec.LookPath("claude")
	if err != nil {
		return errors.New("未找到 claude 命令，跳过 MCP 注册")
	}
	prefix := ""
	if !profile.IsDefault(home, dir) {
		prefix = "CLAUDE_CONFIG_DIR=" + shellQuote(dir) + " "
	}
	env := claudeEnv(home, dir)
	args := []string{"mcp", "remove", "--scope", "user", mcpName}
	if o.DryRun {
		fmt.Fprintf(o.Out, "  将执行：%sclaude %s\n", prefix, strings.Join(args, " "))
	} else {
		c := exec.Command(bin, args...)
		c.Env = env
		_ = c.Run() // 不存在时报错，忽略
	}
	if !remove {
		args = []string{"mcp", "add", "--scope", "user", mcpName, "--", o.KS, "mcp"}
		if o.DryRun {
			fmt.Fprintf(o.Out, "  将执行：%sclaude %s\n", prefix, strings.Join(args, " "))
		} else {
			c := exec.Command(bin, args...)
			c.Env = env
			if out, err := c.CombinedOutput(); err != nil {
				return fmt.Errorf("%v：%s", err, strings.TrimSpace(string(out)))
			}
		}
	}
	fmt.Fprintln(o.Out, "✓ Claude MCP（user scope）")
	return nil
}

// claudeEnv 返回执行 claude 命令的环境：去掉继承来的 CLAUDE_CONFIG_DIR，非默认目录再显式设上。
func claudeEnv(home, dir string) []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") {
			env = append(env, e)
		}
	}
	if !profile.IsDefault(home, dir) {
		env = append(env, "CLAUDE_CONFIG_DIR="+dir)
	}
	return env
}

func configLabel(home, dir string) string {
	if profile.IsDefault(home, dir) {
		return "默认 " + dir
	}
	return profile.Name(dir) + " " + dir
}

// claudeTargets 算出这次要处理的 Claude 配置目录（默认目录排第一），并维护本机 claude-dirs.json。
// 安装：默认目录 + 本机记录 + 命令行指定 + 当前 shell 的 CLAUDE_CONFIG_DIR，合并后写回记录。
// 卸载：命令行指定了就只处理这些，否则处理全部；处理完从记录里去掉。
func claudeTargets(o Options, home string, uninstall bool) ([]string, error) {
	saved, err := profile.Load(home)
	if err != nil {
		return nil, fmt.Errorf("读取 %s：%w", profile.ListFile(home), err)
	}
	var explicit []profile.Dir
	for _, d := range o.ClaudeDirs {
		p, err := profile.Expand(home, d.Path)
		if err != nil {
			return nil, err
		}
		explicit = append(explicit, profile.Dir{Path: p, Launcher: d.Launcher})
	}
	var envDirs []profile.Dir
	if e := os.Getenv("CLAUDE_CONFIG_DIR"); e != "" {
		if p, err := profile.Expand(home, e); err == nil {
			envDirs = append(envDirs, profile.Dir{Path: p})
		}
	}
	var targets []profile.Dir
	if uninstall && len(explicit) > 0 {
		targets = explicit
	} else {
		targets = profile.Merge(profile.Merge(profile.Merge([]profile.Dir{{Path: profile.DefaultDir(home)}}, saved...), envDirs...), explicit...)
	}
	var out []string
	for _, t := range targets {
		out = append(out, t.Path)
	}
	// 维护记录（默认目录不记）
	if !o.DryRun {
		if uninstall {
			saved = profile.Remove(saved, out...)
		} else {
			var custom []profile.Dir
			for _, t := range targets {
				if !profile.IsDefault(home, t.Path) {
					custom = append(custom, t)
				}
			}
			saved = profile.Merge(saved, custom...)
		}
		if err := profile.Save(home, saved); err != nil {
			return nil, err
		}
	} else if !uninstall {
		fmt.Fprintf(o.Out, "将记录 Claude 配置目录到 %s\n", profile.ListFile(home))
	}
	return out, nil
}

func codexHooks(o Options, home string, remove bool) error {
	path := filepath.Join(codexHome(home), "hooks.json")
	root, err := readJSON(path)
	if err != nil {
		return err
	}
	mergeHooks(root, o.KS, "codex", CodexEvents, remove)
	if err := backup(o, path); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "✓ Codex hooks：%s\n", path)
	return writeFile(o, path, marshal(root), 0o644)
}

func codexHome(home string) string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	return filepath.Join(home, ".codex")
}

var tomlBlockRe = regexp.MustCompile(`(?s)\n?` + regexp.QuoteMeta(tomlBegin) + `.*?` + regexp.QuoteMeta(tomlEnd) + `\n?`)

// codexMCP 在 config.toml 末尾维护一个带标记的配置块：注册 MCP server，并为其工具配置免审批
// （审批策略为 never 时 Codex 会自动拒绝需要审批的 MCP 调用，见 hook-matrix.md）。
func codexMCP(o Options, home string, remove bool) error {
	path := filepath.Join(codexHome(home), "config.toml")
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := tomlBlockRe.ReplaceAllString(string(b), "\n")
	if strings.Contains(content, "[mcp_servers."+mcpName+"]") {
		return fmt.Errorf("%s 中已有手写的 [mcp_servers.%s]，请先删除", path, mcpName)
	}
	if !remove {
		var blk strings.Builder
		fmt.Fprintf(&blk, "\n%s\n[mcp_servers.%s]\ncommand = %q\nargs = [\"mcp\"]\n", tomlBegin, mcpName, o.KS)
		for _, t := range MCPTools {
			fmt.Fprintf(&blk, "\n[mcp_servers.%s.tools.%s]\napproval_mode = \"approve\"\n", mcpName, t)
		}
		blk.WriteString(tomlEnd + "\n")
		content = strings.TrimRight(content, "\n") + "\n" + blk.String()
	}
	if err := backup(o, path); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "✓ Codex MCP：%s\n", path)
	return writeFile(o, path, []byte(content), 0o600)
}

func codexRulesPath(home string) string {
	return filepath.Join(codexHome(home), "rules", codexRulesFile)
}

// codexRules 在 $CODEX_HOME/rules/kitestring.rules 中维护独立的 ks 命令放行规则，不改写用户自己的 default.rules（R-477）。
func codexRules(o Options, home string, remove bool) error {
	path := codexRulesPath(home)
	if remove {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err := backup(o, path); err != nil {
			return err
		}
		if o.DryRun {
			fmt.Fprintf(o.Out, "  将移除 %s\n", path)
		} else if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Fprintf(o.Out, "✓ 已移除 Codex 命令放行规则：%s\n", path)
		return nil
	}
	if err := backup(o, path); err != nil {
		return err
	}
	content := "# 由 ks install 管理，请勿手改（自动放行 ks 命令）\n" + codexAllowKSRule + "\n"
	fmt.Fprintf(o.Out, "✓ Codex 命令放行规则：%s\n", path)
	return writeFile(o, path, []byte(content), 0o644)
}

// service 注册常驻服务：macOS 用 launchd，Linux 用 systemd --user，Windows 用任务计划程序（见 schtasks.go）。
// hubArgv 是 hub 常驻服务的启动命令；指定了附件目录时带上 --files-dir（R-353）；
// 有固定启动器时放在最前面：<ks-launcher> <ks> hub serve …（R-354）。
func hubArgv(o Options) []string {
	argv := []string{o.KS, "hub", "serve", "--addr", o.HubAddr}
	if o.HubLauncher != "" {
		argv = append([]string{o.HubLauncher}, argv...)
	}
	if o.HubFilesDir != "" {
		argv = append(argv, "--files-dir", o.HubFilesDir)
	}
	return argv
}

func service(o Options, home, role string, argv []string, remove bool) error {
	switch runtime.GOOS {
	case "darwin":
		return launchd(o, home, role, argv, remove)
	case "linux":
		return systemd(o, home, role, argv, remove)
	case "windows":
		return schtask(o, home, role, argv, remove)
	default:
		return fmt.Errorf("暂不支持 %s 的常驻服务，请手动运行：%s", runtime.GOOS, strings.Join(argv, " "))
	}
}

func run(o Options, name string, args ...string) error {
	if o.DryRun {
		fmt.Fprintf(o.Out, "  将执行：%s %s\n", name, strings.Join(args, " "))
		return nil
	}
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s：%v %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func launchd(o Options, home, role string, argv []string, remove bool) error {
	label := launchLabel + "." + role
	path := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	if !o.DryRun {
		_, _ = launchctl("bootout", domain+"/"+label)
	}
	if remove {
		if o.DryRun {
			fmt.Fprintf(o.Out, "  将删除 %s\n", path)
		} else {
			_ = os.Remove(path)
		}
		fmt.Fprintf(o.Out, "✓ 已移除 %s 服务\n", role)
		return nil
	}
	logDir := filepath.Join(home, ".kitestring", "logs")
	if !o.DryRun {
		_ = os.MkdirAll(logDir, 0o700)
	}
	plist := plistContent(label, argv, filepath.Join(logDir, role+".log"), role == "hub")
	if err := writeFile(o, path, []byte(plist), 0o644); err != nil {
		return err
	}
	if err := bootstrap(o, domain, label, path); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "✓ %s 服务（launchd：%s）\n", role, label)
	return nil
}

// plistContent 是 launchd 服务定义（parseServiceArgv 据此读回启动参数）。
// interactive 为 true 时（Hub）加 ProcessType Interactive（R-382）：本机跑全量测试、构建时 Hub 和它们抢 CPU，
// 网页接口会慢到几秒；Interactive 让 launchd 按前台应用对待它、不加资源限制。不用 Nice -5：负的 nice 要 root，
// 用户级服务设了也不一定生效。scripts/deploy.sh 会给已装好的 plist 补上这一项（plistProcessType 要和这里一致）。
func plistContent(label string, argv []string, logFile string, interactive bool) string {
	var args strings.Builder
	for _, a := range argv {
		fmt.Fprintf(&args, "\t\t<string>%s</string>\n", xmlEscape(a))
	}
	processType := ""
	if interactive {
		processType = "\t<key>ProcessType</key>\n\t<string>" + plistProcessType + "</string>\n"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
%s	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
%s	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, label, args.String(), processType, logFile, logFile)
}

// plistProcessType 是 Hub 服务的 launchd ProcessType（R-382），见 plistContent。
const plistProcessType = "Interactive"

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

func systemd(o Options, home, role string, argv []string, remove bool) error {
	unit := "kitestring-" + role + ".service"
	path := filepath.Join(home, ".config", "systemd", "user", unit)
	if remove {
		_ = run(o, "systemctl", "--user", "disable", "--now", unit)
		if o.DryRun {
			fmt.Fprintf(o.Out, "  将删除 %s\n", path)
		} else {
			_ = os.Remove(path)
		}
		fmt.Fprintf(o.Out, "✓ 已移除 %s 服务\n", role)
		return nil
	}
	content := unitContent(role, argv)
	if err := writeFile(o, path, []byte(content), 0o644); err != nil {
		return err
	}
	if err := run(o, "systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := run(o, "systemctl", "--user", "enable", "--now", unit); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "✓ %s 服务（systemd --user：%s）\n", role, unit)
	return nil
}
