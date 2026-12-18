package relay

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestCodexQueue_StrictUUIDAndArgvGuards(t *testing.T) {
	valid := "01a28738-1636-7892-ac81-e8e40814c937"
	if !IsStrictUUID(valid) || !IsStrictUUID(strings.ToUpper(valid)) {
		t.Fatalf("expected valid UUID to pass")
	}
	for _, bad := range []string{
		"",
		"kitestring-codex",
		"my-session-name",
		"01a28738-1636-7892-ac81-e8e40814c93",   // short
		"01a28738-1636-7892-ac81-e8e40814c937x", // extra
		"01a28738-1636-7892-ac81-e8e40814c93g",  // non-hex
		"01a2873816367892ac81e8e40814c937",      // missing dashes
	} {
		if IsStrictUUID(bad) {
			t.Fatalf("expected non-UUID %q to be rejected", bad)
		}
		if _, err := BuildCodexQueueArgv("/usr/local/bin/codex", bad, "[Kitestring 唤醒:w1]"); err == nil {
			t.Fatalf("BuildCodexQueueArgv must reject %q", bad)
		}
	}

	// Reject script wrappers (.cmd/.bat/.ps1) and empty inputs.
	for _, badBin := range []string{"", "   ", `C:\tools\codex.cmd`, `C:\tools\codex.bat`, `/tmp/codex.ps1`} {
		if _, err := BuildCodexQueueArgv(badBin, valid, "[Kitestring 唤醒:w1]"); err == nil {
			t.Fatalf("BuildCodexQueueArgv must reject bin %q", badBin)
		}
	}
	if _, err := BuildCodexQueueArgv("/usr/local/bin/codex", valid, "   "); err == nil {
		t.Fatal("BuildCodexQueueArgv must reject empty message")
	}

	msg := protocol.FormatCodexQueueWakeMessage("wake-abc-123")
	argv, err := BuildCodexQueueArgv("/usr/local/bin/codex", valid, msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"/usr/local/bin/codex", "queue", "--thread", valid, "--message", msg}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv=%v, want %v", argv, want)
	}
	if slices.Contains(argv, "--resume") {
		t.Fatalf("codex queue argv must NEVER include --resume: %v", argv)
	}
}

func TestCodexQueue_ParseOutputAndWakePromptMarker(t *testing.T) {
	qid, tid := ParseCodexQueueOutput("Queued message 01a28738-1b81-7b62-bbb6-839e6b04b150 for thread 01a28738-1636-7892-ac81-e8e40814c937.\n")
	if qid != "01a28738-1b81-7b62-bbb6-839e6b04b150" || tid != "01a28738-1636-7892-ac81-e8e40814c937" {
		t.Fatalf("unexpected parsed output: qid=%q tid=%q", qid, tid)
	}
	if q, th := ParseCodexQueueOutput("some unrelated text"); q != "" || th != "" {
		t.Fatalf("expected empty parse on unrelated output, got q=%q th=%q", q, th)
	}

	// Marker roundtrip and echo cleaning (no sensitive body, CleanPrompt/AutoKind strip echo).
	marker := protocol.FormatCodexQueueWakeMessage("01KXYZWAKE")
	if got, ok := protocol.ExtractCodexQueueWakeToken(marker); !ok || got != "01KXYZWAKE" {
		t.Fatalf("ExtractCodexQueueWakeToken=(%q, %v), want ('01KXYZWAKE', true)", got, ok)
	}
	if !protocol.IsCodexQueueWakePrompt(marker) {
		t.Fatalf("IsCodexQueueWakePrompt returned false for %q", marker)
	}
	if clean, auto := protocol.CleanPrompt(marker); clean != "" || !auto {
		t.Fatalf("CleanPrompt(%q)=(%q, %v), want ('', true)", marker, clean, auto)
	}
	if wk, note := protocol.AutoKind(marker); wk != protocol.WakeKite || note != "" {
		t.Fatalf("AutoKind(%q)=(%q, %q), want (%q, '')", marker, wk, note, protocol.WakeKite)
	}
	if tok, ok := protocol.ExtractCodexQueueWakeToken("普通用户消息"); ok || tok != "" || protocol.IsCodexQueueWakePrompt("普通用户消息") {
		t.Fatal("ordinary user prompt must not match wake marker")
	}
}

func TestProbeAllTools_DetectsCodexQueueCapability(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	run := func(queueSupported bool) protocol.DeviceToolInfo {
		r := &ToolProbeRunner{
			Now:      func() time.Time { return now },
			LookPath: func(file string) (string, error) { return "/usr/local/bin/" + file, nil },
			Run: func(_ context.Context, bin string, args ...string) ([]byte, string, error) {
				cmd := strings.Join(args, " ")
				switch {
				case strings.HasSuffix(bin, "/codex") && cmd == "--version":
					return []byte("codex-cli 0.177.3\n"), "", nil
				case strings.HasSuffix(bin, "/codex") && cmd == "--help":
					return []byte("Options:\n      --no-daemon\n"), "", nil
				case strings.HasSuffix(bin, "/codex") && cmd == "queue --help":
					if queueSupported {
						return []byte("Queue a follow-up message for an existing thread\nUsage: codex queue [OPTIONS] --thread <THREAD> --message <TEXT>\n"), "", nil
					}
					return nil, "error: unrecognized subcommand 'queue'", errors.New("exit 2")
				case strings.HasSuffix(bin, "/codex") && cmd == "login status":
					return []byte("Logged in using ChatGPT\n"), "", nil
				default:
					return nil, "", errors.New("not needed")
				}
			},
		}
		tools, _ := ProbeAllTools(context.Background(), r)
		for _, info := range tools {
			if info.Tool == protocol.ToolCodex {
				return info
			}
		}
		t.Fatal("missing codex tool info")
		return protocol.DeviceToolInfo{}
	}

	if got := run(true); !got.CodexNoDaemon || !got.CodexQueue {
		t.Fatalf("expected CodexNoDaemon=true and CodexQueue=true, got %+v", got)
	}
	if got := run(false); !got.CodexNoDaemon || got.CodexQueue {
		t.Fatalf("expected CodexNoDaemon=true and CodexQueue=false, got %+v", got)
	}
}

func TestRunCodexQueue_SuccessFailUncertainAndCleanEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake codex helper only on Unix")
	}
	dir := t.TempDir()
	uuid := "01a28738-1636-7892-ac81-e8e40814c937"
	otherUUID := "11111111-2222-4333-8444-555555555555"
	envDump := filepath.Join(dir, "env.txt")
	argsDump := filepath.Join(dir, "args.txt")
	fakeBin := filepath.Join(dir, "fake-codex")
	script := `#!/bin/sh
mode="$KS_FAKE_MODE"
printf '%s\n' "$@" > "` + argsDump + `"
env > "` + envDump + `"
case "$mode" in
  ok)
    echo "Queued message 01a28738-1b81-7b62-bbb6-839e6b04b150 for thread ` + uuid + `."
    exit 0
    ;;
  mismatch)
    echo "Queued message 01a28738-1b81-7b62-bbb6-839e6b04b150 for thread ` + otherUUID + `."
    exit 0
    ;;
  fail)
    echo "Error: thread not found" >&2
    exit 1
    ;;
  timeout)
    sleep 5
    exit 0
    ;;
esac
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("REX_BLOCK", "block:leak")
	t.Setenv(LaunchIDEnv, "launch-leak")

	// 1. Success + clean env + exact argv (never --resume).
	t.Setenv("KS_FAKE_MODE", "ok")
	marker := protocol.FormatCodexQueueWakeMessage("w-ok-1")
	out, err := RunCodexQueue(context.Background(), fakeBin, dir, uuid, marker)
	if err != nil || out.Uncertain || out.QueueID != "01a28738-1b81-7b62-bbb6-839e6b04b150" || out.ThreadID != uuid {
		t.Fatalf("unexpected success result: out=%+v err=%v", out, err)
	}
	rawEnv, _ := os.ReadFile(envDump)
	if strings.Contains(string(rawEnv), "REX_BLOCK=") || strings.Contains(string(rawEnv), LaunchIDEnv+"=") {
		t.Fatalf("codex queue must strip REX_*/KS_LAUNCH_ID env vars:\n%s", rawEnv)
	}
	rawArgs, _ := os.ReadFile(argsDump)
	if strings.Contains(string(rawArgs), "--resume") || !strings.Contains(string(rawArgs), "--thread\n"+uuid) {
		t.Fatalf("unexpected argv passed to codex:\n%s", rawArgs)
	}

	// 2. Definite failure -> Uncertain=false.
	t.Setenv("KS_FAKE_MODE", "fail")
	out, err = RunCodexQueue(context.Background(), fakeBin, dir, uuid, marker)
	if err == nil || out.Uncertain || !strings.Contains(err.Error(), "thread not found") {
		t.Fatalf("expected definite failure, got out=%+v err=%v", out, err)
	}

	// 3. Thread mismatch -> Uncertain=true.
	t.Setenv("KS_FAKE_MODE", "mismatch")
	out, err = RunCodexQueue(context.Background(), fakeBin, dir, uuid, marker)
	if err == nil || !out.Uncertain {
		t.Fatalf("expected uncertain error on thread mismatch, got out=%+v err=%v", out, err)
	}

	// 4. Timeout / canceled -> Uncertain=true (caller must not auto-retry).
	t.Setenv("KS_FAKE_MODE", "timeout")
	cctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	out, err = RunCodexQueue(cctx, fakeBin, dir, uuid, marker)
	if err == nil || !out.Uncertain {
		t.Fatalf("expected uncertain error on timeout, got out=%+v err=%v", out, err)
	}
}
