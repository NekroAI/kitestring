package relay

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestProbeAllTools_AutoAndLoggedOutAndUnknown(t *testing.T) {
	now := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
	r := &ToolProbeRunner{
		Now: func() time.Time { return now },
		LookPath: func(file string) (string, error) {
			return "/usr/local/bin/" + file, nil
		},
		Run: func(_ context.Context, bin string, args ...string) ([]byte, string, error) {
			cmd := strings.Join(args, " ")
			switch {
			case strings.HasSuffix(bin, "/agy") && cmd == "--version":
				return []byte("1.5.25\n"), "", nil
			case strings.HasSuffix(bin, "/agy") && cmd == "usage --json":
				return []byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.92}]}]}}}`), "", nil
			case strings.HasSuffix(bin, "/codex") && cmd == "--version":
				return []byte("codex-cli 0.173.0\n"), "", nil
			case strings.HasSuffix(bin, "/codex") && cmd == "--help":
				return []byte("Options:\n      --no-daemon\n          Run without the shared background server\n"), "", nil
			case strings.HasSuffix(bin, "/codex") && cmd == "login status":
				return []byte("Logged in using ChatGPT\n"), "", nil
			case strings.HasSuffix(bin, "/claude") && cmd == "--version":
				return []byte("2.1.326 (Claude Code)\n"), "", nil
			case strings.HasSuffix(bin, "/claude") && cmd == "auth status --json":
				return []byte(`{"loggedIn":true,"authMethod":"claude.ai","email":"secret@example.com"}`), "", nil
			default:
				return nil, "", errors.New("unexpected")
			}
		},
	}

	tools, quota := ProbeAllTools(context.Background(), r)
	if len(tools) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(tools))
	}
	if quota == nil || len(quota.Groups) != 1 || quota.Groups[0].Buckets[0].Remaining != 0.92 {
		t.Fatalf("unexpected quota: %+v", quota)
	}
	if tools[0].Tool != protocol.ToolAgy || !tools[0].Installed || !tools[0].MinVersionOK || tools[0].AuthState != protocol.AuthLoggedIn {
		t.Fatalf("unexpected agy info: %+v", tools[0])
	}
	if !tools[1].CodexNoDaemon || tools[1].Tool != protocol.ToolCodex || !tools[1].Installed || !tools[1].MinVersionOK || tools[1].AuthState != protocol.AuthLoggedIn || tools[1].AuthNote != "ChatGPT 账号" {
		t.Fatalf("unexpected codex info: %+v", tools[1])
	}
	if tools[2].Tool != protocol.ToolClaude || !tools[2].Installed || tools[2].AuthState != protocol.AuthLoggedIn || strings.Contains(tools[2].AuthNote, "@") {
		t.Fatalf("unexpected claude info (must not leak email): %+v", tools[2])
	}

	// 测试未登录与检测失败
	r2 := &ToolProbeRunner{
		Now: func() time.Time { return now },
		LookPath: func(file string) (string, error) {
			if file == "codex" {
				return "", errors.New("not found")
			}
			return "/usr/local/bin/" + file, nil
		},
		Run: func(_ context.Context, bin string, args ...string) ([]byte, string, error) {
			cmd := strings.Join(args, " ")
			switch {
			case strings.HasSuffix(bin, "/agy") && cmd == "--version":
				return []byte("1.5.25"), "", nil
			case strings.HasSuffix(bin, "/agy") && cmd == "usage --json":
				return nil, "Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.", errors.New("exit 1")
			case strings.HasSuffix(bin, "/claude") && cmd == "--version":
				return []byte("2.1.326"), "", nil
			case strings.HasSuffix(bin, "/claude") && cmd == "auth status --json":
				return nil, "network timeout", errors.New("exit 1")
			default:
				return nil, "", errors.New("unexpected")
			}
		},
	}
	tools2, quota2 := ProbeAllTools(context.Background(), r2)
	if quota2 != nil {
		t.Fatalf("expected nil quota when logged out, got %+v", quota2)
	}
	if tools2[0].AuthState != protocol.AuthLoggedOut {
		t.Fatalf("expected agy logged_out, got %+v", tools2[0])
	}
	if tools2[1].Installed {
		t.Fatalf("expected codex not installed, got %+v", tools2[1])
	}
	if tools2[2].AuthState != protocol.AuthUnknown {
		t.Fatalf("expected claude unknown on network error, got %+v", tools2[2])
	}
}

func TestStartManagedSession_RejectsClaudeAndBuildsCodexSandbox(t *testing.T) {
	if _, err := StartManagedSession(context.Background(), StartSessionOpts{
		Tool:   protocol.ToolClaude,
		Cwd:    "/tmp",
		Prompt: "hi",
	}); err == nil {
		t.Fatal("expected claude auto start to be rejected")
	}

	devArgs := buildCodexExecArgs("implement R-627", "/tmp/repo", "gpt-5", false)
	joinedDev := strings.Join(devArgs, " ")
	if !strings.Contains(joinedDev, "-s workspace-write") || !strings.Contains(joinedDev, `approval_policy="never"`) || !strings.Contains(joinedDev, "-C /tmp/repo") {
		t.Fatalf("unexpected codex dev args: %v", devArgs)
	}
	roArgs := buildCodexExecArgs("review R-627", "/tmp/repo", "", true)
	if !strings.Contains(strings.Join(roArgs, " "), "-s read-only") {
		t.Fatalf("expected read-only sandbox for readonly role, got: %v", roArgs)
	}
}
