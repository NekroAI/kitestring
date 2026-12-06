package relay

import (
	"strings"
	"testing"
)

// R-643 复现测试：后台拉起 agy / codex 子进程时必须剥离跨工具会话环境变量，
// 防止新会话继承外层 Claude Code / DSH / Codex / Antigravity 会话 ID 导致认错会话。
func TestChildEnvStripsCrossToolSessionVars(t *testing.T) {
	dirty := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/tester",
		"KS_HOME=/tmp/ks-test",
		"CLAUDE_CONFIG_DIR=/Users/tester/.claude-work",
		"CODEX_HOME=/Users/tester/.codex",
		"CLAUDE_CODE_SESSION_ID=337ce623-9377-45a3-b25e-5ef73691010a",
		"CLAUDE_PID=19403",
		"CLAUDECODE=1",
		"CLAUDE_CODE_ENTRYPOINT=cli",
		"CLAUDE_CODE_SSE_PORT=55123",
		"ANTIGRAVITY_CONVERSATION_ID=1deea448-311d-40b1-8b4c-178a78edb410",
		"ANTIGRAVITY_LS_ADDRESS=127.0.0.1:43210",
		"ANTIGRAVITY_CSRF_TOKEN=secret-csrf",
		"CODEX_THREAD_ID=thread-1",
		"CODEX_SESSION_ID=codex-1",
		"DSH_KITESTRING_SESSION=dsh:s1",
		"DSH_KITESTRING_AGENT=ag-1",
		"DSH_SESSION_ID=dsh-raw",
	}
	forbidden := []string{
		"CLAUDE_CODE_SESSION_ID=",
		"CLAUDE_PID=",
		"CLAUDECODE=",
		"CLAUDE_CODE_ENTRYPOINT=",
		"CLAUDE_CODE_SSE_PORT=",
		"ANTIGRAVITY_",
		"CODEX_THREAD_ID=",
		"CODEX_SESSION_ID=",
		"DSH_KITESTRING_SESSION=",
		"DSH_KITESTRING_AGENT=",
		"DSH_SESSION_ID=",
	}
	preserved := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/Users/tester",
		"KS_HOME=/tmp/ks-test",
		"CLAUDE_CONFIG_DIR=/Users/tester/.claude-work",
		"CODEX_HOME=/Users/tester/.codex",
	}

	for name, fn := range map[string]func([]string) []string{
		"agyChildEnv":   agyChildEnv,
		"codexChildEnv": codexChildEnv,
	} {
		got := fn(dirty)
		for _, kv := range got {
			for _, bad := range forbidden {
				if strings.HasPrefix(kv, bad) {
					t.Errorf("%s 泄漏了跨工具会话环境变量：%s", name, kv)
				}
			}
		}
		gotSet := map[string]bool{}
		for _, kv := range got {
			gotSet[kv] = true
		}
		for _, keep := range preserved {
			if !gotSet[keep] {
				t.Errorf("%s 误删了应保留的配置变量：%s", name, keep)
			}
		}
	}
}
