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

func TestReadOnlyAllowsKsCommand(t *testing.T) {
	raw := func(m map[string]any) string { b, _ := json.Marshal(m); return string(b) }
	for _, tc := range []struct {
		name string
		ev   relay.ACPPermEvent
		want bool
	}{
		{"agy_run_command", relay.ACPPermEvent{ToolName: "run_command", ToolKind: "execute", RawInput: raw(map[string]any{"CommandLine": "ks role reviewer", "BypassSandbox": true})}, true},
		{"kind_execute_only", relay.ACPPermEvent{ToolKind: "execute", RawInput: raw(map[string]any{"command": "ks req get R-1"})}, true},
		{"name_only", relay.ACPPermEvent{ToolName: "run_command", RawInput: raw(map[string]any{"cmd": "ks wait"})}, true},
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
		if got := readOnlyAllowsKsCommand(tc.ev); got != tc.want {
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

// 端到端：只读评审会话里，ks role 收到「仅本次允许」；带拼接的 ks 命令和其他命令照旧被拒。
func TestManagedAgy_ReadOnlyAllowsOnlyPlainKs(t *testing.T) {
	for _, tc := range []struct {
		name, cmd, want string
	}{
		{"ks_role", "ks role reviewer", "perm_reply=selected:allow"},
		{"ks_abs_path", "/Users/test/.local/bin/ks req get R-709", "perm_reply=selected:allow"},
		{"ks_chained", "ks role reviewer && rm -rf /", "perm_reply=selected:deny"},
		{"ks_subst", "ks $(rm -rf /)", "perm_reply=selected:deny"},
		{"other", "go test ./...", "perm_reply=selected:deny"},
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
