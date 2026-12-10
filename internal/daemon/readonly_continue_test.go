package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func waitPromptCount(t *testing.T, logPath string, want int) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var s string
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(logPath)
		s = string(raw)
		if strings.Count(s, "prompt:") >= want {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // 再等一会，确认不会多发
	raw, _ := os.ReadFile(logPath)
	return string(raw)
}

// R-731：只读会话的命令被拒后 agy 直接结束本轮；daemon 自动续发提示让它改用只读方式继续，
// 被拒的命令仍然拒绝（只读不放松），连续自动续发最多 3 次。
func TestManagedAgy_ReadOnlyDeniedTurnAutoContinues(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	logPath := filepath.Join(ws, "ro.log")

	d := makeTestDaemon(t, home)
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-ro-cont", "KS_TEST_DAEMON_ACP_ASK_CMD=rm -rf build", "KS_TEST_DAEMON_ACP_LOG="+logPath))

	res := d.handleStartSession(protocol.StartSessionReq{
		ReqID: "roc1", Tool: protocol.ToolAgy, Role: "reviewer", Cwd: ws, Mode: "plan", ReadOnly: true, Prompt: "初始任务：审查代码",
	})
	if !res.OK {
		t.Fatalf("start readonly failed: %+v", res)
	}
	s := waitPromptCount(t, logPath, 1+readOnlyAutoContinueMax)
	if got := strings.Count(s, "prompt:"); got != 1+readOnlyAutoContinueMax {
		t.Fatalf("want 1 task prompt + %d auto continues, got %d prompts, log:\n%s", readOnlyAutoContinueMax, got, s)
	}
	if !strings.Contains(s, "prompt:纸鸢：刚才的命令「rm -rf build」在只读会话里被拒绝") {
		t.Fatalf("auto-continue prompt should name the denied command, log:\n%s", s)
	}
	if strings.Contains(s, "perm_reply=selected:allow") || strings.Count(s, "perm_reply=selected:deny") != 1+readOnlyAutoContinueMax {
		t.Fatalf("every denied command must stay denied, log:\n%s", s)
	}
}

// 没有被拒（只读命令放行）时照常结束本轮，不自动续发。
func TestManagedAgy_ReadOnlyNoDenialNoContinue(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	logPath := filepath.Join(ws, "ro2.log")

	d := makeTestDaemon(t, home)
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-ro-ok", "KS_TEST_DAEMON_ACP_ASK_CMD=ks role reviewer", "KS_TEST_DAEMON_ACP_LOG="+logPath))

	res := d.handleStartSession(protocol.StartSessionReq{
		ReqID: "roc2", Tool: protocol.ToolAgy, Role: "reviewer", Cwd: ws, Mode: "plan", ReadOnly: true, Prompt: "初始任务：审查代码",
	})
	if !res.OK {
		t.Fatalf("start readonly failed: %+v", res)
	}
	s := waitPromptCount(t, logPath, 2)
	if got := strings.Count(s, "prompt:"); got != 1 {
		t.Fatalf("no denial: want exactly 1 prompt, got %d, log:\n%s", got, s)
	}
	if !strings.Contains(s, "perm_reply=selected:allow") {
		t.Fatalf("ks command should be allowed, log:\n%s", s)
	}
}

func TestKeepKnownToolVersions(t *testing.T) {
	prev := []protocol.DeviceToolInfo{
		{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.28", MinVersionOK: true, AuthState: protocol.AuthLoggedIn},
		{Tool: protocol.ToolCodex, Installed: true, Version: "0.173.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn},
	}
	cur := []protocol.DeviceToolInfo{
		{Tool: protocol.ToolAgy, Installed: true, AuthState: protocol.AuthUnknown},
		{Tool: protocol.ToolCodex, Installed: true, Version: "0.174.0", MinVersionOK: true, AuthState: protocol.AuthLoggedOut},
		{Tool: protocol.ToolClaude, Installed: false},
	}
	var kept []string
	out := keepKnownToolVersions(cur, prev, func(tool, ver string) { kept = append(kept, tool+"@"+ver) })
	if out[0].Version != "1.5.28" || !out[0].MinVersionOK || out[0].AuthState != protocol.AuthLoggedIn {
		t.Fatalf("agy should keep last known version and login state, got %+v", out[0])
	}
	if out[1].Version != "0.174.0" || out[1].AuthState != protocol.AuthLoggedOut {
		t.Fatalf("codex read fine this time, must use current result, got %+v", out[1])
	}
	if out[2].Installed || out[2].Version != "" {
		t.Fatalf("claude not installed, must stay empty, got %+v", out[2])
	}
	if len(kept) != 1 || kept[0] != "agy@1.5.28" {
		t.Fatalf("unexpected keep log: %v", kept)
	}
	if cur[0].Version != "" {
		t.Fatal("input slice must not be modified")
	}
	// 上次也没读到：照这次的结果
	if out := keepKnownToolVersions(cur, nil, nil); out[0].Version != "" {
		t.Fatalf("no previous snapshot: want empty version, got %+v", out[0])
	}
}
