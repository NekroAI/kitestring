package install

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/profile"
)

// 临时 HOME + 假 claude 命令：只往 $CLAUDE_CONFIG_DIR/.claude.json（默认 $HOME/.claude.json）写注册，绝不碰真实配置。
func setup(t *testing.T) (home string) {
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows 的家目录看 USERPROFILE
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	bin := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), b, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home
}

// TestMain：测试程序复制成 claude 运行时，充当假的 claude 命令——
// 只往 $CLAUDE_CONFIG_DIR/.claude.json（默认 $HOME/.claude.json）写注册，绝不碰真实配置。
func TestMain(m *testing.M) {
	if name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"); name == "claude" {
		os.Exit(fakeClaude(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeClaude 实现 claude mcp remove|add --scope user kitestring [-- <ks> mcp]。
func fakeClaude(args []string) int {
	f := filepath.Join(os.Getenv("HOME"), ".claude.json")
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		f = filepath.Join(d, ".claude.json")
	}
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	if len(args) > 1 && args[1] == "remove" {
		_ = os.Remove(f)
		return 0
	}
	if len(args) < 7 {
		return 2
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"kitestring": map[string]any{"command": args[6]}}})
	if os.WriteFile(f, b, 0o644) != nil {
		return 1
	}
	return 0
}

func opts(dirs ...profile.Dir) (Options, *bytes.Buffer) {
	var out bytes.Buffer
	return Options{KS: "/opt/ks", Claude: true, ClaudeDirs: dirs, Out: &out}, &out
}

func hookCount(t *testing.T, path string) int {
	root, err := readJSON(path)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	hooks, _ := root["hooks"].(map[string]any)
	for _, g := range hooks {
		n += len(g.([]any))
	}
	return n
}

func TestInstallMultipleDirs(t *testing.T) {
	home := setup(t)
	x := filepath.Join(home, ".claude-x")
	o, _ := opts(profile.Dir{Path: x, Launcher: "claude-x"})
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(home, ".claude"), x} {
		if hookCount(t, filepath.Join(d, "settings.json")) != len(ClaudeEvents) {
			t.Fatalf("%s hook 数量不对", d)
		}
		root, _ := readJSON(filepath.Join(d, "settings.json"))
		if b, _ := json.Marshal(root["permissions"]); !strings.Contains(string(b), "mcp__kitestring") {
			t.Fatalf("%s 缺权限白名单", d)
		}
		st := dirStatus("/opt/ks", home, d)
		if !st.MCP || st.MCPStale || st.Hooks != len(ClaudeEvents) || !st.Allow {
			t.Fatalf("%s 状态不对：%+v", d, st)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); err != nil {
		t.Fatal("默认目录没注册 MCP")
	}
	// 不带参数重跑：记录里的目录一起更新，hook 不重复
	o, _ = opts()
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if hookCount(t, filepath.Join(x, "settings.json")) != len(ClaudeEvents) || hookCount(t, filepath.Join(home, ".claude", "settings.json")) != len(ClaudeEvents) {
		t.Fatal("重跑后 hook 重复或丢失")
	}
	list, _ := profile.Load(home)
	if len(list) != 1 || list[0].Launcher != "claude-x" {
		t.Fatalf("记录不对：%+v", list)
	}
}

func TestInstallPicksUpShellEnvDir(t *testing.T) {
	home := setup(t)
	e := filepath.Join(home, ".claude-env")
	t.Setenv("CLAUDE_CONFIG_DIR", e)
	o, _ := opts()
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if hookCount(t, filepath.Join(e, "settings.json")) != len(ClaudeEvents) {
		t.Fatal("当前 shell 的 CLAUDE_CONFIG_DIR 应一并接入")
	}
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); err != nil {
		t.Fatal("默认目录的 MCP 应注册在 ~/.claude.json，不受 shell 变量影响")
	}
}

func TestUninstallOneThenAll(t *testing.T) {
	home := setup(t)
	x := filepath.Join(home, ".claude-x")
	o, _ := opts(profile.Dir{Path: x})
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(home, ".claude", "settings.json")
	// dry-run 不写文件，按目录列出
	o, out := opts(profile.Dir{Path: x})
	o.DryRun = true
	before, _ := os.ReadFile(filepath.Join(x, "settings.json"))
	if err := Run(o, true); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(x, "settings.json"))
	if !bytes.Equal(before, after) || !strings.Contains(out.String(), "claude-x") || !strings.Contains(out.String(), "将备份") {
		t.Fatalf("dry-run 不应写文件且应列出目录：%s", out.String())
	}
	// 只卸一个目录
	o, _ = opts(profile.Dir{Path: x})
	if err := Run(o, true); err != nil {
		t.Fatal(err)
	}
	if hookCount(t, filepath.Join(x, "settings.json")) != 0 {
		t.Fatal("指定目录应被清掉")
	}
	if hookCount(t, def) != len(ClaudeEvents) {
		t.Fatal("默认目录不应被动")
	}
	if list, _ := profile.Load(home); len(list) != 0 {
		t.Fatal("卸载后应从记录里去掉")
	}
	if m, _ := filepath.Glob(filepath.Join(x, "settings.json.ks-bak-*")); len(m) == 0 {
		t.Fatal("改动前应备份")
	}
	// 再装回 x，然后全卸
	o, _ = opts(profile.Dir{Path: x})
	_ = Run(o, false)
	o, _ = opts()
	if err := Run(o, true); err != nil {
		t.Fatal(err)
	}
	if hookCount(t, def) != 0 || hookCount(t, filepath.Join(x, "settings.json")) != 0 {
		t.Fatal("不带参数卸载应清掉全部")
	}
}

func TestStatusReportsMissing(t *testing.T) {
	home := setup(t)
	def := filepath.Join(home, ".claude")
	_ = os.MkdirAll(filepath.Join(def, "agents"), 0o755)
	_ = os.WriteFile(filepath.Join(def, "CLAUDE.md"), []byte("x"), 0o644)
	x := filepath.Join(home, ".claude-x")
	o, _ := opts(profile.Dir{Path: x})
	_ = Run(o, false)
	o, out := opts()
	o.Status = true
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "claude-x") || !strings.Contains(s, "缺少 CLAUDE.md") || !strings.Contains(s, "缺少 agents") || strings.Contains(s, "缺少 skills") {
		t.Fatalf("状态输出不对：%s", s)
	}
	// ks 路径变了要提示
	o.KS = "/other/ks"
	out.Reset()
	_ = Run(o, false)
	if !strings.Contains(out.String(), "不一致") {
		t.Fatalf("应提示版本对不上：%s", out.String())
	}
}

func TestRelativeDirRejected(t *testing.T) {
	setup(t)
	o, _ := opts(profile.Dir{Path: "rel/dir"})
	if err := Run(o, false); err == nil {
		t.Fatal("相对路径应报错")
	}
}

func readAllowStrings(t *testing.T, settingsPath string) []string {
	t.Helper()
	root, err := readJSON(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	perms, _ := root["permissions"].(map[string]any)
	raw, _ := perms["allow"].([]any)
	out := make([]string, 0, len(raw))
	for _, a := range raw {
		if s, ok := a.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func countEntry(list []string, target string) int {
	n := 0
	for _, s := range list {
		if s == target {
			n++
		}
	}
	return n
}

// R-477：Claude Code 安装/重装/卸载权限白名单（mcp__kitestring + Bash(ks *)）与 ks install status 分项展示。
func TestClaudeAllowRulesInstallReinstallUninstallAndStatus(t *testing.T) {
	home := setup(t)
	defDir := filepath.Join(home, ".claude")
	settingsPath := filepath.Join(defDir, "settings.json")
	if err := os.MkdirAll(defDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 预先写入用户自定义规则 + 手动加过的 Bash(ks *)（模拟本机场景）
	initCfg := map[string]any{
		"model": "opus",
		"permissions": map[string]any{
			"allow": []string{"Bash(git status)", "Bash(ks *)", "Read(/tmp/**)"},
		},
	}
	if err := os.WriteFile(settingsPath, marshal(initCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 首次安装前，status 应分别显示 mcp__kitestring 未到位（✗）、Bash(ks *) 已到位（✓）
	var stOut bytes.Buffer
	if err := Run(Options{KS: "/opt/ks", Status: true, Out: &stOut}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stOut.String(), "✗ 权限（MCP）：permissions.allow 含 mcp__kitestring") ||
		!strings.Contains(stOut.String(), "✓ 权限（CLI）：permissions.allow 含 Bash(ks *)") {
		t.Fatalf("status 未分别准确显示两条规则（安装前）：\n%s", stOut.String())
	}

	// 2. 安装：两条规则均存在且不重复，原有规则与其它配置原样保留
	o, _ := opts()
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	allow := readAllowStrings(t, settingsPath)
	if countEntry(allow, "mcp__kitestring") != 1 || countEntry(allow, "Bash(ks *)") != 1 {
		t.Fatalf("安装后应各含一条 mcp__kitestring 与 Bash(ks *)：%v", allow)
	}
	if countEntry(allow, "Bash(git status)") != 1 || countEntry(allow, "Read(/tmp/**)") != 1 || len(allow) != 4 {
		t.Fatalf("安装后应原样保留其他规则：%v", allow)
	}
	root, _ := readJSON(settingsPath)
	if root["model"] != "opus" {
		t.Fatalf("安装后不应破坏其他设置项：%v", root)
	}

	// 3. 重复安装：幂等，不重复写入
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	allow2 := readAllowStrings(t, settingsPath)
	if len(allow2) != 4 || countEntry(allow2, "mcp__kitestring") != 1 || countEntry(allow2, "Bash(ks *)") != 1 {
		t.Fatalf("重复安装后出现重复或缺失：%v", allow2)
	}

	// 4. 安装后 status：两条规则均显示 ✓
	stOut.Reset()
	if err := Run(Options{KS: "/opt/ks", Status: true, Out: &stOut}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stOut.String(), "✓ 权限（MCP）：permissions.allow 含 mcp__kitestring") ||
		!strings.Contains(stOut.String(), "✓ 权限（CLI）：permissions.allow 含 Bash(ks *)") {
		t.Fatalf("status 未分别显示两条规则均到位：\n%s", stOut.String())
	}

	// 5. 仅含 mcp__kitestring 缺 Bash(ks *)（模拟旧版已装用户）-> status 分别标出 ✓ 和 ✗
	oldCfg := map[string]any{
		"permissions": map[string]any{
			"allow": []string{"mcp__kitestring", "Bash(git status)"},
		},
	}
	if err := os.WriteFile(settingsPath, marshal(oldCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	stOut.Reset()
	if err := Run(Options{KS: "/opt/ks", Status: true, Out: &stOut}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stOut.String(), "✓ 权限（MCP）：permissions.allow 含 mcp__kitestring") ||
		!strings.Contains(stOut.String(), "✗ 权限（CLI）：permissions.allow 含 Bash(ks *)") {
		t.Fatalf("status 未分别显示旧版缺 Bash(ks *)：\n%s", stOut.String())
	}

	// 6. 再装回完整版，然后卸载：两条均移除，原有其他规则原样保留
	if err := Run(o, false); err != nil {
		t.Fatal(err)
	}
	if err := Run(o, true); err != nil {
		t.Fatal(err)
	}
	afterUninstall := readAllowStrings(t, settingsPath)
	if countEntry(afterUninstall, "mcp__kitestring") != 0 || countEntry(afterUninstall, "Bash(ks *)") != 0 {
		t.Fatalf("卸载后两条规则应全部移除：%v", afterUninstall)
	}
	if len(afterUninstall) != 1 || afterUninstall[0] != "Bash(git status)" {
		t.Fatalf("卸载后应仅保留用户原有规则：%v", afterUninstall)
	}
	stOut.Reset()
	if err := Run(Options{KS: "/opt/ks", Status: true, Out: &stOut}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stOut.String(), "✗ 权限（MCP）：permissions.allow 含 mcp__kitestring") ||
		!strings.Contains(stOut.String(), "✗ 权限（CLI）：permissions.allow 含 Bash(ks *)") {
		t.Fatalf("卸载后 status 应分别显示两条均未到位：\n%s", stOut.String())
	}
}

// R-477：Codex 规则文件（rules/kitestring.rules）安装、重装、卸载、不碰用户 default.rules 及 status 展示。
func TestCodexRulesInstallReinstallUninstallAndStatus(t *testing.T) {
	home := setup(t)
	rulesDir := filepath.Join(codexHome(home), "rules")
	if err := os.MkdirAll(rulesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	userRulesPath := filepath.Join(rulesDir, "default.rules")
	userRulesBody := "prefix_rule(pattern=[\"npm\", \"test\"], decision=\"allow\")\n"
	if err := os.WriteFile(userRulesPath, []byte(userRulesBody), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	co := Options{KS: "/opt/ks", Codex: true, Out: &out}
	if err := Run(co, false); err != nil {
		t.Fatalf("codex install failed: %v\n%s", err, out.String())
	}
	ksRulesPath := codexRulesPath(home)
	b, err := os.ReadFile(ksRulesPath)
	if err != nil {
		t.Fatalf("expected codex kitestring.rules created: %v", err)
	}
	if !strings.Contains(string(b), codexAllowKSRule) {
		t.Fatalf("unexpected kitestring.rules content: %q", string(b))
	}
	// 如果本机装了 codex CLI，直接用官方 execpolicy check 验证规则合法且放行 ks 命令
	if codexBin, err := exec.LookPath("codex"); err == nil {
		chkOut, err := exec.Command(codexBin, "execpolicy", "check", "--rules", ksRulesPath, "--", "ks", "wait").CombinedOutput()
		if err != nil || !strings.Contains(string(chkOut), `"decision":"allow"`) {
			t.Fatalf("codex execpolicy check failed: err=%v out=%s", err, string(chkOut))
		}
	}

	// 重装幂等，且用户的 default.rules 原封不动
	if err := Run(co, false); err != nil {
		t.Fatal(err)
	}
	gotUser, _ := os.ReadFile(userRulesPath)
	if string(gotUser) != userRulesBody {
		t.Fatalf("codex default.rules must remain untouched: got %q", string(gotUser))
	}
	var stOut bytes.Buffer
	if err := Run(Options{KS: "/opt/ks", Status: true, Out: &stOut}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stOut.String(), "[Codex") || !strings.Contains(stOut.String(), "✓ 权限（CLI）：rules/kitestring.rules") {
		t.Fatalf("expected codex CLI rule in status output:\n%s", stOut.String())
	}

	// 卸载移除 kitestring.rules，保留 default.rules
	if err := Run(co, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ksRulesPath); !os.IsNotExist(err) {
		t.Fatalf("expected kitestring.rules removed after uninstall, stat err=%v", err)
	}
	gotUser2, _ := os.ReadFile(userRulesPath)
	if string(gotUser2) != userRulesBody {
		t.Fatalf("codex default.rules must remain untouched after uninstall: got %q", string(gotUser2))
	}
	stOut.Reset()
	if err := Run(Options{KS: "/opt/ks", Status: true, Out: &stOut}, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stOut.String(), "✗ 权限（CLI）：rules/kitestring.rules") {
		t.Fatalf("expected codex CLI rule marked missing after uninstall:\n%s", stOut.String())
	}
}
