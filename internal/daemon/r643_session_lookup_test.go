package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestAgentCommandToolAndStartSessionBlockedInTests(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"/Users/miose/.local/bin/agy", "-p", "hi"}, protocol.ToolAgy},
		{[]string{"node", "/opt/homebrew/lib/node_modules/@anthropic-ai/claude-code/cli.js"}, protocol.ToolClaude},
		{[]string{"claude", "--resume", "abc"}, protocol.ToolClaude},
		{[]string{"codex", "exec", "hi"}, protocol.ToolCodex},
		{[]string{"node", "/usr/local/lib/node_modules/@openai/codex/bin/codex.js"}, protocol.ToolCodex},
		{[]string{"/bin/zsh", "-lc", "ks role dev"}, ""},
	}
	for _, tc := range cases {
		if got := agentCommandTool(tc.args); got != tc.want {
			t.Errorf("agentCommandTool(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}

	// R-643：测试环境下未注入 SetStartSessionHandler 时，handleStartSession 必须拒绝拉起宿主机真实 agy / codex 进程
	d := &Daemon{}
	res := d.handleStartSession(protocol.StartSessionReq{
		ReqID:  "req-test-guard",
		Tool:   protocol.ToolAgy,
		Cwd:    t.TempDir(),
		Prompt: "do not spawn real agy",
	})
	if res.OK || !strings.Contains(res.Error, "测试环境禁止") {
		t.Fatalf("测试环境未 mock 时应拦截真实自动开会话，得到 %+v", res)
	}

	// 验证 /session 查询在无宿主进程树限制时仍能通过 agy_cid 找到已登记 agy 会话
	d2 := &Daemon{
		sessions: map[string]*sessionInfo{
			"agy:cid-r643": {client: "cli"},
		},
		agyTurns: map[string]*agyTurnState{},
	}
	req := httptest.NewRequest(http.MethodGet, "/session?agy_cid=cid-r643", nil)
	w := httptest.NewRecorder()
	d2.handleSessionLookup(w, req)
	var out map[string]string
	_ = json.NewDecoder(w.Body).Decode(&out)
	if out["session_key"] != "agy:cid-r643" {
		t.Fatalf("expected agy:cid-r643, got %+v", out)
	}
	_ = context.Background()
}
