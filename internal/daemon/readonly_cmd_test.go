package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// R-709 / D-14212 第 1 点：只读会话只放行单纯的 ks 命令，其余执行命令照旧拒绝。
func TestIsPlainKsCommand(t *testing.T) {
	allow := []string{
		"ks role reviewer",
		"ks",
		"  ks role advisor  ",
		"ks\trole\treviewer",
		"ks req get R-709",
		"ks wait",
		`ks req comment R-1 "看过了，结论：通过"`,
		"ks req comment R-1 '只读评审意见'",
		"ks team tell --to kitestring-claude --fyi 已完成",
		"~/.local/bin/ks role reviewer",
		"/Users/miose/.local/bin/ks role reviewer",
		"/usr/local/bin/ks req get R-1",
		"/ks role reviewer",
		"ks req get R-1 # 看一下",
		"ks req evidence R-1 --file /tmp/a*.png",
	}
	deny := []string{
		"",
		"   ",
		"ks x && rm -rf /",
		"ks x; rm -rf /",
		"ks x;rm",
		"ks x || rm",
		"ks x | sh",
		"ks x & rm",
		"ks x &",
		"ks $(rm -rf /)",
		"ks ${HOME}",
		"ks $HOME",
		"ks `rm -rf /`",
		"ks x > /etc/passwd",
		"ks x >> out.txt",
		"ks x 2>&1",
		"ks x < /etc/passwd",
		"ks x <(rm)",
		"ks x\nrm -rf /",
		"ks x\rrm -rf /",
		"ks x\x00rm",
		"ks x rm",
		"ks x\vrm",
		"ks (Remove-Item foo)",
		"ks {rm}",
		`ks x \; rm`,
		`k\s role reviewer`,
		"ksfoo role reviewer",
		"ks.sh role reviewer",
		"ks-evil role",
		"./ks role reviewer",
		"bin/ks role reviewer",
		"~root/ks role",
		"~/ks/../evil role",
		"/opt/evil/notks role",
		"/opt/ks/evil role",
		`"ks" role reviewer`,
		"'ks' role reviewer",
		"/opt/k*s role",
		"/opt/k?",
		"/opt/[k]s role",
		"FOO=1 ks role",
		"env ks role reviewer",
		"sh -c 'ks role reviewer'",
		"bash ks",
		"rm -rf / ks",
		"echo ks",
		"python -c 'import os'",
		"sudo ks role",
		"ks\u00a0role reviewer",
	}
	for _, c := range allow {
		if !isPlainKsCommand(c) {
			t.Errorf("应放行：%q", c)
		}
	}
	for _, c := range deny {
		if isPlainKsCommand(c) {
			t.Errorf("应拒绝：%q", c)
		}
	}
}

// R-715 / D-14372：只读会话放行一组只读命令，可用管道相连；拼接、替换、重定向和写或执行选项一律拒绝。
func TestIsReadOnlyPipeline(t *testing.T) {
	allow := []string{
		"grep -n foo internal/daemon/managed_sessions.go",
		`grep -rn "readOnly && isMutatingTool" internal`,
		`grep -n "a | b > c" x.go`,
		`grep -rn 'func (d \*Daemon) on.*(' internal/daemon`,
		`grep -E "^(foo|bar)" x`,
		"grep -n '^func' x.go",
		`grep -n "it's" x`,
		"grep -n foo *.go",
		"grep -rn 只读 internal | head -20",
		"rg -n 'isPlainKsCommand' internal",
		"rg -n --type go foo",
		"rg -g '*.go' foo",
		"cat internal/daemon/readonly_cmd.go",
		"cat /etc/hosts",
		"head -50 a.go",
		"tail -n 100 ~/.kitestring/logs/daemon.log",
		"ls -la",
		"ls",
		"wc -l internal/daemon/*.go",
		"find . -name '*.go' -type f",
		"find internal -name x.go | wc -l",
		"git log --oneline -20",
		"git -C /Users/miose/Projects/kitestring log --oneline -5",
		"git -C ../x --no-pager log -p -1",
		"git --no-pager diff main...HEAD -- internal/daemon",
		"git diff --stat",
		"git diff --text a b",
		"git diff --no-ext-diff",
		"git show HEAD:internal/daemon/readonly_cmd.go",
		"git status --short",
		"git blame -L 10,20 internal/daemon/readonly_cmd.go",
		"grep -rn a@b.c x",
		"git log --format='%h %s' -5",
		"git log --oneline | head -5",
		"ks req get R-715 | grep acceptance",
		"git diff | grep -n '^+' | wc -l",
		"ls|wc -l",
		"  grep  x  y  ",
		`grep "" x`,
		"grep a#b x",
	}
	deny := []string{
		`grep -n "func (d \*Daemon)" x.go`, // 双引号里的 \ 会被 shell 解释，宁可误拒，改用单引号
		`grep -E "^(foo|bar)$" x`,          // 双引号里的 $ 会展开
		// Windows cmd 不认单引号：单引号里的 | & < > " 会让 cmd 看到的命令和这里解析的不一样
		"grep -E '^(foo|bar)$' x",
		"grep 'a | del /q x' y",
		"grep 'a && b' x",
		"grep 'a > b' x",
		`grep '"' "| rm x"`,
		// PowerShell：a,-b 拆成两个参数、@x 展开变量
		"find . -name x,-delete",
		"find . -name x,'-delete'",
		`git log --oneline,"--output=f"`,
		"git log @args",
		"",
		"   ",
		"|",
		"grep x |",
		"| grep x",
		"grep x || rm f",
		"grep x | | wc",
		"grep x > f",
		"grep x >> f",
		"grep x 2> f",
		"grep x &> f",
		"grep x < f",
		"cat <(rm f)",
		"cat $(rm f)",
		`cat "$(rm f)"`,
		"cat `rm f`",
		`cat "` + "`rm f`" + `"`,
		"cat $HOME/x",
		"cat ${HOME}",
		`cat "$HOME"`,
		`grep "a\" | sh \"" x`,
		`grep a\ b x`,
		"find . -delete",
		"find . -exec rm {} \\;",
		"find . -exec rm {} +",
		"find . -execdir rm {} +",
		"find . -ok rm {} +",
		"find . -okdir rm {} +",
		"find . -fprint out",
		"find . -fprintf out %p",
		"find . -fls out",
		`find . "-delete"`,
		"find . '-exec' rm '{}' +",
		"find . --delete",
		"find . -name *.go",
		"find internal -name x.go | xargsless",
		"git diff --output=f",
		"git diff --output f",
		"git diff --out=f",
		"git log -p --output=/tmp/x",
		"git diff --ext-diff",
		"git diff --ext",
		"git log --textconv -p",
		"git -c core.pager=sh log",
		"git -c diff.external=sh diff",
		"git --git-dir=/x log",
		"git --exec-path=/x log",
		"git -p log",
		"git -C",
		"git -C --no-pager log",
		"git",
		"git push",
		"git commit -m x",
		"git checkout .",
		"git reset --hard",
		"git config core.pager sh",
		`git "log"`,
		"git diff *",
		"git log -- *",
		"rg --pre sh x",
		"rg --pre=sh x",
		"rg --pre-glob '*' --pre sh x",
		"rg -z x",
		"rg -nz x",
		"rg --search-zip x",
		"rg --hostname-bin=sh x",
		"rg x *",
		"ls; rm f",
		"ls;rm f",
		"ls && rm f",
		"ls & rm f",
		"tail -f x & rm f",
		"tail -f x &",
		`grep "a" | sh`,
		"grep a | bash",
		"grep a | xargs rm",
		"grep a | tee f",
		"grep a | sed -i s/a/b/ f",
		"cat x | python3",
		"ls\nrm f",
		"ls\rrm f",
		"ls\x00rm",
		"grep 'x",
		`grep "x`,
		`grep "x' y`,
		"grep x # | sh",
		"# grep x",
		"grep {a,b} x",
		"grep (x) y",
		"grep ^func x",
		"\"grep\" x",
		"'cat' x",
		"g*p x",
		"FOO=1 grep x",
		"env grep x",
		"sudo cat /etc/shadow",
		"sh -c 'grep x'",
		"bash -c ls",
		"rm -rf /",
		"echo hi",
		"/bin/cat x",
		"./grep x",
		"grep x | sh",
		"find . -delete",
		"find . –delete",
		"grep ‘x | sh’",
		"cat 'a’ | sh ‘b'",
		"grep x　y",
		"ks x | sh",
		"ks $(rm)",
	}
	for _, c := range allow {
		if !isReadOnlyPipeline(c) {
			t.Errorf("应放行：%q", c)
		}
	}
	for _, c := range deny {
		if isReadOnlyPipeline(c) {
			t.Errorf("应拒绝：%q", c)
		}
	}
}

func TestReadOnlyAllowsCommand(t *testing.T) {
	raw := func(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }
	for _, tc := range []struct {
		name string
		ev   relay.ACPPermEvent
		want bool
	}{
		{"agy_run_command", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "ks role reviewer", "BypassSandbox": true})}, true},
		{"kind_execute_only", relay.ACPPermEvent{ToolKind: "execute", RawInput: raw(map[string]any{"command": "ks req get R-1"})}, true},
		{"name_only", relay.ACPPermEvent{ToolName: "run_command", RawInput: raw(map[string]any{"cmd": "ks wait"})}, true},
		{"ks_with_comment", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "ks req get R-1 # 看一下"})}, true},
		{"grep_pipe", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": `grep -n "foo|bar" a.go | head -5`})}, true},
		{"git_C_log", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "git -C /repo log --oneline -3"})}, true},
		{"grep_redirect", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "grep x a > b"})}, false},
		{"grep_via_write_tool", relay.ACPPermEvent{ToolName: "write_file", ToolKind: "edit", RawInput: raw(map[string]any{"command": "grep x a"})}, false},
		{"chained", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "ks role reviewer && rm -rf /"})}, false},
		{"other_command", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "rm -rf /"})}, false},
		{"conflicting_fields", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "ks role reviewer", "command": "rm -rf /"})}, false},
		{"non_string_field", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"command": []string{"ks", "role"}})}, false},
		{"no_command", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"Cwd": "/tmp"})}, false},
		{"bad_json", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: "ks role reviewer"}, false},
		{"empty", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute"}, false},
		{"write_file_with_ks_text", relay.ACPPermEvent{ToolName: "write_file", ToolKind: "edit", RawInput: raw(map[string]any{"command": "ks role reviewer", "Path": "/tmp/x"})}, false},
		{"delete_kind", relay.ACPPermEvent{ToolName: "delete_file", ToolKind: "delete", RawInput: raw(map[string]any{"command": "ks role reviewer"})}, false},
	} {
		if got := readOnlyAllowsCommand(tc.ev); got != tc.want {
			t.Errorf("%s：got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestPickAllowOnceOption(t *testing.T) {
	opts := []protocol.PermOption{
		{OptionID: "always", Kind: "allow_always"},
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "deny", Kind: "reject_once"},
	}
	if got := pickAllowOnceOption(opts); got != "once" {
		t.Fatalf("应选仅本次允许，got %q", got)
	}
	if got := pickAllowOnceOption(opts[:1]); got != "" {
		t.Fatalf("只有总是允许时不应放行，got %q", got)
	}
	if got := pickAllowOnceOption([]protocol.PermOption{{OptionID: "allow"}}); got != "allow" {
		t.Fatalf("无 kind 的 allow 选项应可用，got %q", got)
	}
}

// 端到端：只读评审会话里，ks role 和只读命令（R-715）收到「仅本次允许」；带拼接、重定向的和其他命令照旧被拒。
func TestManagedAgy_ReadOnlyAllowsKsAndReadCommands(t *testing.T) {
	for _, tc := range []struct {
		name, cmd, want string
	}{
		{"ks_role", "ks role reviewer", "perm_reply=selected:allow"},
		{"ks_abs_path", "/Users/test/.local/bin/ks req get R-709", "perm_reply=selected:allow"},
		{"ks_chained", "ks role reviewer && rm -rf /", "perm_reply=selected:deny"},
		{"ks_subst", "ks $(rm -rf /)", "perm_reply=selected:deny"},
		{"other", "go test ./...", "perm_reply=selected:deny"},
		{"grep_pipe", "grep -n 'readOnly' internal/daemon/managed_sessions.go | head -5", "perm_reply=selected:allow"},
		{"grep_redirect", "grep -n x a.go > out.txt", "perm_reply=selected:deny"},
		{"find_delete", "find . -delete", "perm_reply=selected:deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, ws := t.TempDir(), t.TempDir()
			logf := filepath.Join(ws, "perm.log")
			d := makeTestDaemon(t, home)
			defer func() {
				d.shutdownManagedSessions()
				_ = d.q.close()
			}()
			// 选项里同时有「总是允许」：放行 ks 也只能给「仅本次允许」
			d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-ks", "KS_TEST_DAEMON_ACP_ASK_ALWAYS=1", "KS_TEST_DAEMON_ACP_ASK_CMD="+tc.cmd, "KS_TEST_DAEMON_ACP_LOG="+logf))
			res := d.handleStartSession(protocol.StartSessionReq{ReqID: "ks1", Tool: protocol.ToolAgy, Role: "reviewer", Cwd: ws, Mode: "plan", ReadOnly: true, Prompt: "review"})
			if !res.OK {
				t.Fatalf("start failed: %+v", res)
			}
			waitCond(t, "授权答复", 3*time.Second, func() bool {
				raw, _ := os.ReadFile(logf)
				return strings.Contains(string(raw), "perm_reply=")
			})
			raw, _ := os.ReadFile(logf)
			if !strings.Contains(string(raw), tc.want+"\n") {
				t.Fatalf("期望 %s，log:\n%s", tc.want, raw)
			}
			d.mu.Lock()
			n := len(d.pendingPerms)
			d.mu.Unlock()
			if n != 0 {
				t.Fatalf("只读会话的执行请求不应进待处理，got %d", n)
			}
		})
	}
}
