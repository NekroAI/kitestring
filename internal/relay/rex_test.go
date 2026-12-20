package relay

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestBuildInteractiveArgv_ClaudeAndCodex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 路径用例")
	}
	tricky := "-leading 中文 空格 \"引号\" $HOME `id`\n第二行"
	a, err := BuildInteractiveArgv(InteractiveLaunch{Tool: protocol.ToolClaude, Bin: "/x/claude", SessionID: "u-1", Model: "opus", Mode: "accept_edits", Prompt: tricky})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/x/claude", "--session-id", "u-1", "--model", "opus", "--permission-mode", "acceptEdits", "--", tricky}
	if !slices.Equal(a, want) {
		t.Fatalf("claude argv %q", a)
	}
	// 只读用计划模式；「自动处理」不传模式，沿用本机设置
	a, _ = BuildInteractiveArgv(InteractiveLaunch{Tool: protocol.ToolClaude, Bin: "/x/claude", SessionID: "u", Mode: "auto", ReadOnly: true, Prompt: "p"})
	if !slices.Contains(a, "plan") {
		t.Fatalf("readonly claude should use plan: %q", a)
	}
	a, _ = BuildInteractiveArgv(InteractiveLaunch{Tool: protocol.ToolClaude, Bin: "/x/claude", SessionID: "u", Mode: "auto", Prompt: "p"})
	if slices.Contains(a, "--permission-mode") {
		t.Fatalf("auto mode should not pass a permission mode: %q", a)
	}
	a, err = BuildInteractiveArgv(InteractiveLaunch{Tool: protocol.ToolCodex, Bin: "/x/codex", Cwd: "/w d", ReadOnly: true, Prompt: tricky})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"/x/codex", "--no-daemon", "-C", "/w d", "-s", "read-only", "--", tricky}
	if !slices.Equal(a, want) {
		t.Fatalf("codex argv %q", a)
	}
	// 绝不带跳过确认 / 信任的参数
	for _, tool := range []string{protocol.ToolClaude, protocol.ToolCodex} {
		for _, mode := range []string{"auto", "default", "plan", "accept_edits", "bypassPermissions", "dontAsk"} {
			a, _ := BuildInteractiveArgv(InteractiveLaunch{Tool: tool, Bin: "/x/" + tool, SessionID: "u", Mode: mode, Prompt: "p"})
			joined := strings.Join(a, " ")
			for _, bad := range []string{"dangerously", "bypass", "--yolo", "never", "dontAsk"} {
				if strings.Contains(joined[:strings.LastIndex(joined, " -- ")], bad) {
					t.Fatalf("%s mode %s leaked %q: %q", tool, mode, bad, a)
				}
			}
		}
	}
	if _, err := BuildInteractiveArgv(InteractiveLaunch{Tool: protocol.ToolClaude, Bin: "/x/claude", Prompt: "p"}); err == nil {
		t.Fatal("claude without session id should fail")
	}
	if _, err := BuildInteractiveArgv(InteractiveLaunch{Tool: protocol.ToolAgy, Bin: "/x/agy", Prompt: "p"}); err == nil {
		t.Fatal("agy must not launch in rex")
	}
	// Windows 批处理包装会重新解析参数：拒绝
	if _, err := BuildInteractiveArgv(InteractiveLaunch{Tool: protocol.ToolCodex, Bin: `C:\npm\codex.cmd`, Prompt: "p"}); err == nil || !strings.Contains(err.Error(), ".exe") {
		t.Fatalf(".cmd wrapper should be refused, got %v", err)
	}
}

func TestRexLabel(t *testing.T) {
	cases := map[string][]string{
		"纸鸢·my-repo":               {"纸鸢", "my repo"},
		"纸鸢·rm--rf":                {"纸鸢", "$(rm -rf)"},
		"开发·claude":                {"开发", "claude"},
		"kitestring":               {"", "!!"},
		"aaaaaaaaaaaaaaaaaaaaaaaa": {strings.Repeat("a", 40)},
	}
	for want, in := range cases {
		if got := RexLabel(in...); got != want {
			t.Errorf("RexLabel(%q) = %q want %q", in, got, want)
		}
	}
}

func fakeRex(t *testing.T, handler func(args []string) ([]byte, string, error)) (*RexCLI, *[][]string) {
	var calls [][]string
	return &RexCLI{Bin: "/fake/rex", Server: "unix:///tmp/iso.sock", Run: func(ctx context.Context, bin string, args ...string) ([]byte, string, error) {
		calls = append(calls, args)
		return handler(args)
	}}, &calls
}

func TestRexCLI_NewSessionWindowAndStatus(t *testing.T) {
	cli, calls := fakeRex(t, func(args []string) ([]byte, string, error) {
		i := slices.Index(args, "--timeout") + 2
		switch args[i] {
		case "new":
			return []byte(`{"session_id":"session:s1","initial_windows":[{"window_id":"window:w1","block_ids":["block:b1"]}]}`), "", nil
		case "window":
			if args[i+3] == "session:gone" {
				return nil, `session target "session:gone" not found`, errors.New("exit 3")
			}
			return []byte(`{"window_id":"window:w2","block_ids":["block:b2"]}`), "", nil
		case "server":
			return nil, "Error: rex server is not running", errors.New("exit 1")
		case "session":
			return []byte(`{"sessions":[{"session_id":"session:s1","label":"x"}]}`), "", nil
		}
		return nil, "", errors.New("unexpected")
	})
	ctx := context.Background()
	term, err := cli.NewSession(ctx, RexSpawn{SessionLabel: "纸鸢·repo", WindowLabel: "开发·claude", Cwd: "/w", Env: []string{"KS_LAUNCH_ID=abc"}, Argv: []string{"/x/claude", "--", "-p"}})
	if err != nil || term.SessionID != "session:s1" || term.BlockID != "block:b1" {
		t.Fatalf("new session %+v %v", term, err)
	}
	args := (*calls)[0]
	// 指定端点、不自动拉起服务、参数数组原样放在 -- 之后
	if args[0] != "-S" || !slices.Contains(args, "--autostart=false") || args[len(args)-1] != "-p" || args[len(args)-2] != "--" {
		t.Fatalf("args %q", args)
	}
	if _, err := cli.NewWindow(ctx, "session:gone", RexSpawn{Argv: []string{"x"}}); !errors.Is(err, ErrRexSessionGone) {
		t.Fatalf("want gone, got %v", err)
	}
	w, err := cli.NewWindow(ctx, "session:s1", RexSpawn{WindowLabel: "a", Argv: []string{"x"}})
	if err != nil || w.WindowID != "window:w2" {
		t.Fatalf("window %+v %v", w, err)
	}
	if !slices.Contains((*calls)[len(*calls)-1], "--focus=false") {
		t.Fatal("new window must not steal focus")
	}
	if st, _ := cli.ServerStatus(ctx); st != protocol.RexStopped {
		t.Fatalf("status %s", st)
	}
	ok, err := cli.SessionExists(ctx, "session:s1")
	if err != nil || !ok {
		t.Fatal("session should exist")
	}
	for _, c := range *calls {
		if slices.Contains(c, "send") || slices.Contains(c, "send-key") {
			t.Fatal("must never send input")
		}
	}
}

func TestRexEnvStripsInheritedTargets(t *testing.T) {
	env := rexEnv([]string{"REX_BLOCK=block:x", "REX_SERVER=unix:///other", "PATH=/bin", "REX_AUTOSTART=1"}, "")
	if slices.Contains(env, "REX_BLOCK=block:x") || slices.Contains(env, "REX_SERVER=unix:///other") || !slices.Contains(env, "REX_AUTOSTART=0") || !slices.Contains(env, "PATH=/bin") {
		t.Fatalf("env %q", env)
	}
}

// —— 安装 ——

func makeZip(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0o755)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func rexReleaseServer(t *testing.T, archive []byte, sum string) (*httptest.Server, *RexInstaller, string) {
	mux := http.NewServeMux()
	srv := httptest.NewTLSServer(mux)
	u, _ := url.Parse(srv.URL)
	mux.HandleFunc("/api/releases/rex/stable", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"channel": "stable", "version": "1.0.1", "artifacts": []map[string]any{
			{"os": "linux", "arch": "amd64", "filename": "rex-linux-amd64.zip", "size": len(archive), "sha256": sum, "downloadUrl": srv.URL + "/dl/rex-linux-amd64.zip"},
			{"os": "linux", "arch": "amd64", "filename": "rex-linux-amd64-musl.zip", "size": 1, "sha256": strings.Repeat("0", 64), "downloadUrl": srv.URL + "/dl/musl.zip"},
		}})
	})
	mux.HandleFunc("/dl/rex-linux-amd64.zip", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) })
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	musl := false
	inst := &RexInstaller{
		HTTP: srv.Client(), ManifestURL: srv.URL + "/api/releases/rex/stable", AllowHosts: []string{u.Hostname()},
		InstallDir: dir, GOOS: "linux", GOARCH: "amd64", Musl: &musl,
		RunRex: func(ctx context.Context, bin string, args ...string) ([]byte, string, error) {
			if slices.Contains(args, "version") {
				return []byte(`{"rex_version":"1.0.1"}`), "", nil
			}
			return nil, "", nil
		},
	}
	return srv, inst, dir
}

func TestRexInstaller_VerifiesAndInstalls(t *testing.T) {
	archive := makeZip(t, map[string]string{"rex": "#!/bin/sh\n"})
	h := sha256.Sum256(archive)
	_, inst, dir := rexReleaseServer(t, archive, hex.EncodeToString(h[:]))
	// 已有同名旧文件：先备份，成功后替换
	_ = os.WriteFile(filepath.Join(dir, "rex"), []byte("old"), 0o755)
	var phases []string
	inst.Progress = func(p, _ string) { phases = append(phases, p) }
	p, v, err := inst.Install(context.Background())
	if err != nil || v != "1.0.1" || p != filepath.Join(dir, "rex") {
		t.Fatalf("install %q %q %v", p, v, err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "#!/bin/sh\n" {
		t.Fatal("binary not replaced")
	}
	if !slices.Contains(phases, protocol.RexPhaseVerifying) {
		t.Fatalf("phases %v", phases)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".rex-install-*")); len(m) > 0 {
		t.Fatal("staging dir left behind")
	}
}

func TestRexInstaller_RejectsBadChecksumHostAndArchive(t *testing.T) {
	archive := makeZip(t, map[string]string{"rex": "x"})
	_, inst, dir := rexReleaseServer(t, archive, strings.Repeat("a", 64))
	if _, _, err := inst.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "校验") {
		t.Fatalf("want checksum error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "rex")); err == nil {
		t.Fatal("nothing should be installed after checksum failure")
	}
	// 非官方域名
	_, inst2, _ := rexReleaseServer(t, archive, strings.Repeat("a", 64))
	inst2.AllowHosts = []string{"blob.superlogical.com"}
	if _, _, err := inst2.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "官方") {
		t.Fatalf("want host error, got %v", err)
	}
	// 包里有目录穿越或不认识的文件
	for _, bad := range []map[string]string{{"../rex": "x"}, {"evil.sh": "x"}, {"sub/rex": "x"}} {
		arc := makeZip(t, bad)
		h := sha256.Sum256(arc)
		_, inst3, dir3 := rexReleaseServer(t, arc, hex.EncodeToString(h[:]))
		if _, _, err := inst3.Install(context.Background()); err == nil {
			t.Fatalf("archive %v should be rejected", bad)
		}
		if m, _ := filepath.Glob(filepath.Join(filepath.Dir(dir3), "rex")); len(m) > 0 {
			t.Fatal("file escaped install dir")
		}
	}
	// 没有本平台的包
	_, inst4, _ := rexReleaseServer(t, archive, strings.Repeat("a", 64))
	inst4.GOOS = "plan9"
	if _, _, err := inst4.Install(context.Background()); err == nil {
		t.Fatal("unsupported platform should fail")
	}
}

func TestRexInstaller_StartServerPlatforms(t *testing.T) {
	var got [][]string
	inst := &RexInstaller{GOOS: "windows", RunRex: func(ctx context.Context, bin string, args ...string) ([]byte, string, error) {
		got = append(got, args)
		return nil, "", nil
	}}
	persisted, _, err := inst.StartRexServer(context.Background(), "rex.exe", true)
	if err != nil || !persisted || !slices.Equal(got[0], []string{"server", "install", "--user"}) {
		t.Fatalf("windows persist %v %v %q", persisted, err, got)
	}
	got = nil
	inst.GOOS = "darwin"
	persisted, note, err := inst.StartRexServer(context.Background(), "rex", true)
	if err != nil || persisted || note == "" || !slices.Equal(got[0], []string{"server", "start"}) {
		t.Fatalf("darwin %v %q %v %q", persisted, note, err, got)
	}
	cmds, doc := RexManualSteps("linux", protocol.RexActionInstall)
	if len(cmds) != 3 || !strings.Contains(cmds[0], "https://pkgs.superlogical.com/rex/install.sh") || strings.Contains(cmds[0], "|") || cmds[2] != "sh rex-install.sh --user" || doc == "" {
		t.Fatalf("linux manual steps %q", cmds)
	}
}

// TestProbeRexLocal 只读检测本机真实 Rex（不自动拉起服务、不建终端）；默认跳过，设 KS_PROBE_LOCAL_REX=1 手动运行。
func TestProbeRexLocal(t *testing.T) {
	if os.Getenv("KS_PROBE_LOCAL_REX") == "" {
		t.Skip("设 KS_PROBE_LOCAL_REX=1 手动运行")
	}
	loc, ok := FindRex()
	t.Logf("FindRex: %+v found=%v", loc, ok)
	info := ProbeRex(context.Background(), nil)
	t.Logf("ProbeRex: state=%s version=%s source=%s in_path=%v installable=%v note=%q", info.State, info.Version, info.Source, info.InPath, info.Installable, info.Note)
}

func TestRexInstallerRedirects(t *testing.T) {
	for _, location := range []string{"http://127.0.0.1/dl", "https://example.invalid/dl"} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, location, http.StatusFound) }))
		u, _ := url.Parse(srv.URL)
		inst := RexInstaller{HTTP: srv.Client(), ManifestURL: srv.URL, AllowHosts: []string{u.Hostname()}}
		_, err := inst.fetchManifest(context.Background())
		srv.Close()
		if err == nil || (!strings.Contains(err.Error(), "只接受") && !strings.Contains(err.Error(), "官方域名")) {
			t.Fatalf("redirect not checked: %v", err)
		}
	}
}

func TestCodexNoDaemonOnlyForRex(t *testing.T) {
	for _, tc := range []struct {
		help string
		err  error
		want bool
	}{
		{"  --no-daemon\r\n", nil, true},
		{"  --no-daemon   Run without the shared server", nil, true},
		{"  --no-daemon-extra", nil, false},
		{"See --no-daemon", nil, false},
		{"  --no-daemon", errors.New("failed"), false},
	} {
		r := &ToolProbeRunner{Run: func(_ context.Context, bin string, args ...string) ([]byte, string, error) {
			if bin != "my-codex" || !slices.Equal(args, []string{"--help"}) {
				t.Fatalf("unexpected probe: %q %v", bin, args)
			}
			return []byte(tc.help), "", tc.err
		}}
		if got := supportsCodexNoDaemon(context.Background(), r, "my-codex"); got != tc.want {
			t.Fatalf("%q: got %t", tc.help, got)
		}
	}
	if slices.Contains(buildCodexExecArgs("test", "dir", "", true), codexNoDaemonFlag) {
		t.Fatal("exec must keep its own launch options")
	}
}

func TestBuildInteractiveArgv_CodexFullAccessAndAutoCompact(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("类 Unix 路径用例")
	}
	// 1. 开关关闭且未设阈值：完全沿用原有行为，不传审批/沙箱/配置覆盖参数
	a, err := BuildInteractiveArgv(InteractiveLaunch{
		Tool:   protocol.ToolCodex,
		Bin:    "/x/codex",
		Cwd:    "/repo",
		Prompt: "hi",
	})
	if err != nil {
		t.Fatal(err)
	}
	wantOff := []string{"/x/codex", "--no-daemon", "-C", "/repo", "--", "hi"}
	if !slices.Equal(a, wantOff) {
		t.Fatalf("default off argv = %q, want %q", a, wantOff)
	}

	// 2. 开关开启 + 可写会话 + 自动压缩阈值 250000：传入 -c model_auto_compact_token_limit=250000 与 -a never -s danger-full-access
	a, err = BuildInteractiveArgv(InteractiveLaunch{
		Tool:                       protocol.ToolCodex,
		Bin:                        "/x/codex",
		Cwd:                        "/repo",
		Model:                      "gpt-5.4",
		CodexFullAccess:            true,
		CodexAutoCompactTokenLimit: 250000,
		Prompt:                     "do work",
	})
	if err != nil {
		t.Fatal(err)
	}
	wantOn := []string{
		"/x/codex", "--no-daemon", "-C", "/repo", "-m", "gpt-5.4",
		"-c", "model_auto_compact_token_limit=250000",
		"-a", "never", "-s", "danger-full-access",
		"--", "do work",
	}
	if !slices.Equal(a, wantOn) {
		t.Fatalf("full access + compact argv = %q, want %q", a, wantOn)
	}

	// 3. 开关开启但为只读会话（ReadOnly=true 或 Mode=plan）：强制只读 -s read-only，绝不传 never / danger-full-access
	for _, tc := range []InteractiveLaunch{
		{Tool: protocol.ToolCodex, Bin: "/x/codex", Cwd: "/repo", ReadOnly: true, CodexFullAccess: true, CodexAutoCompactTokenLimit: 250000, Prompt: "review"},
		{Tool: protocol.ToolCodex, Bin: "/x/codex", Cwd: "/repo", Mode: protocol.SessionModePlan, CodexFullAccess: true, CodexAutoCompactTokenLimit: 250000, Prompt: "plan"},
	} {
		a, err := BuildInteractiveArgv(tc)
		if err != nil {
			t.Fatal(err)
		}
		wantRO := []string{
			"/x/codex", "--no-daemon", "-C", "/repo",
			"-c", "model_auto_compact_token_limit=250000",
			"-s", "read-only",
			"--", tc.Prompt,
		}
		if !slices.Equal(a, wantRO) {
			t.Fatalf("readonly argv = %q, want %q", a, wantRO)
		}
		pre := a[:slices.Index(a, "--")]
		if slices.Contains(pre, "never") || slices.Contains(pre, "danger-full-access") || slices.Contains(pre, "-a") {
			t.Fatalf("readonly session leaked full access flags: %q", a)
		}
	}

	// 4. 仅设置自动压缩阈值、开关关闭：只传 -c，不改权限
	a, err = BuildInteractiveArgv(InteractiveLaunch{
		Tool:                       protocol.ToolCodex,
		Bin:                        "/x/codex",
		Cwd:                        "/repo",
		CodexAutoCompactTokenLimit: 250000,
		Prompt:                     "compact only",
	})
	if err != nil {
		t.Fatal(err)
	}
	wantCompactOnly := []string{
		"/x/codex", "--no-daemon", "-C", "/repo",
		"-c", "model_auto_compact_token_limit=250000",
		"--", "compact only",
	}
	if !slices.Equal(a, wantCompactOnly) {
		t.Fatalf("compact only argv = %q, want %q", a, wantCompactOnly)
	}

	// 5. Claude 绝不受 Codex 配置影响
	a, err = BuildInteractiveArgv(InteractiveLaunch{
		Tool:                       protocol.ToolClaude,
		Bin:                        "/x/claude",
		SessionID:                  "u-1",
		CodexFullAccess:            true,
		CodexAutoCompactTokenLimit: 250000,
		Prompt:                     "claude",
	})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(a, "danger-full-access") || slices.Contains(a, "model_auto_compact_token_limit=250000") {
		t.Fatalf("claude leaked codex flags: %q", a)
	}

	// 6. 非法自动压缩阈值直接报错
	if _, err := BuildInteractiveArgv(InteractiveLaunch{
		Tool:                       protocol.ToolCodex,
		Bin:                        "/x/codex",
		CodexAutoCompactTokenLimit: 500,
		Prompt:                     "bad",
	}); err == nil {
		t.Fatal("expected invalid compact token limit to fail")
	}
}

func TestParseCodexHelpCaps(t *testing.T) {
	fullHelp := `Usage: codex [OPTIONS] [PROMPT]
Options:
  -c, --config <key=value>
  -s, --sandbox <SANDBOX_MODE>
      [possible values: read-only, workspace-write, danger-full-access]
  -a, --ask-for-approval <APPROVAL_POLICY>
      - on-request: ask
      - never: never ask
      --no-daemon
`
	caps := parseCodexHelpCaps(fullHelp)
	if !caps.noDaemon || !caps.fullAccess || !caps.autoCompact {
		t.Fatalf("expected all caps true, got %+v", caps)
	}

	minimalHelp := `Usage: codex [OPTIONS]
Options:
      --no-daemon
`
	caps2 := parseCodexHelpCaps(minimalHelp)
	if !caps2.noDaemon || caps2.fullAccess || caps2.autoCompact {
		t.Fatalf("unexpected caps for minimal help: %+v", caps2)
	}
}
