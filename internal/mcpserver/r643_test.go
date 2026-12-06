package mcpserver

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-643 复现测试：client=agy 时即使环境里继承了外层 CLAUDE_CODE_SESSION_ID，
// 也绝不能退回认成 claude:<id> 会话。
func TestResolveCaller_AgyDoesNotFallbackToClaudeEnv(t *testing.T) {
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "337ce623-9377-45a3-b25e-5ef73691010a")

	tr := &tools{client: protocol.ToolAgy}
	key, agent := tr.resolveCaller(context.Background(), &mcp.CallToolRequest{})
	if key != "" || agent != "" {
		t.Fatalf("agy MCP 无 ANTIGRAVITY_CONVERSATION_ID 时不应退回 CLAUDE_CODE_SESSION_ID，得到 key=%q agent=%q", key, agent)
	}
}
