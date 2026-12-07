package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestWaitCommandDiscardsOutput(t *testing.T) {
	pos := []string{
		"ks wait > /dev/null &",
		"ks wait >/dev/null 2>&1 &",
		"ks wait --timeout 30m > /dev/null",
		"ks wait &> /dev/null &",
		"ks wait 1>/dev/null",
		"ks wait >& /dev/null",
		"cd /tmp/p && ks wait &",
	}
	for _, c := range pos {
		if !waitCommandDiscardsOutput(c) {
			t.Errorf("%q 应判为输出被丢弃", c)
		}
	}
	neg := []string{
		"ks wait",
		"ks wait --timeout 30m",
		"ks wait 2>/dev/null",
		"ks wait 2>&1",
		"ks wait > /tmp/out.log",
		"cd /tmp/p && ks wait --on review",
		"ks req status R-1 review && ks wait",
		`rg "ks wait" internal/ > /dev/null`,
		"ks team sessions > /dev/null &",
	}
	for _, c := range neg {
		if waitCommandDiscardsOutput(c) {
			t.Errorf("%q 不应判为输出被丢弃", c)
		}
	}
}

func TestDiscardedWaitDenyAndStop(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)
	key := protocol.SessionKey(protocol.ToolClaude, "disc-1")

	// PreToolUse：拦下并给出 Claude Code 的正确挂法
	ev := protocol.Event{Name: "PreToolUse", Tool: protocol.ToolClaude, SessionID: "disc-1", ToolName: "Bash"}
	deny := d.discardedWaitDeny(ev, map[string]any{"tool_input": map[string]any{"command": "ks wait > /dev/null &"}})
	if !strings.Contains(deny, "run_in_background") {
		t.Fatalf("Claude 的提示应写 run_in_background：%q", deny)
	}
	if d.discardedWaitDeny(ev, map[string]any{"tool_input": map[string]any{"command": "ks wait"}}) != "" {
		t.Fatal("正常写法不应被拦")
	}
	codex := protocol.Event{Name: "PreToolUse", Tool: protocol.ToolCodex, SessionID: "c", ToolName: "shell"}
	if got := d.discardedWaitDeny(codex, map[string]any{"tool_input": map[string]any{"command": "ks wait &"}}); !strings.Contains(got, "前台") {
		t.Fatalf("Codex 的提示应写前台：%q", got)
	}

	// 进程自查：/wait?discarded=1 不挂等待、不取走消息
	rec := httptest.NewRecorder()
	d.handleWait(rec, httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&discarded=1", nil))
	var res WaitResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Reason != "discarded" || !strings.Contains(res.Text, "run_in_background") {
		t.Fatalf("unexpected: %+v", res)
	}
	d.mu.Lock()
	if d.waiting[key] != 0 || d.pendingWaitDelivery[key] != "" {
		t.Fatal("输出被丢弃的等待不应登记为在等，也不应记为已送达")
	}
	d.mu.Unlock()

	// Stop：拦下一次并写明正确挂法，之后不重复拦
	stop := protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: "disc-1"}
	if r := d.stopGuard(stop); !strings.Contains(r, "输出被丢弃") || !strings.Contains(r, "run_in_background") {
		t.Fatalf("Stop 应拦下并说明正确挂法：%q", r)
	}
	if r := d.stopGuard(stop); r != "" {
		t.Fatalf("普通会话第二次 Stop 应放行：%q", r)
	}
}
