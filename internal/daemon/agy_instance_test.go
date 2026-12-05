package daemon

import (
	"strings"
	"testing"
)

// R-597：agy 会话的进程实例只认 agy 本体；最近的 Agent 进程是 Claude Code / Codex 时不算。
func TestIsAgyCommand(t *testing.T) {
	cases := map[string]bool{
		"/usr/local/bin/agy":                       true,
		"agy --conversation=abc":                   true,
		"node /opt/antigravity-cli/bin/agy.js":     true,
		"/Users/x/.local/bin/claude --resume":      false,
		"node /usr/lib/@openai/codex/bin/codex.js": false,
		"codex": false,
	}
	for cmd, want := range cases {
		args := strings.Fields(cmd)
		if !isAgentCommand(args) {
			t.Fatalf("%q 应识别为 Agent 进程", cmd)
		}
		if got := isAgyCommand(args); got != want {
			t.Fatalf("isAgyCommand(%q) = %v，应为 %v", cmd, got, want)
		}
	}
}
