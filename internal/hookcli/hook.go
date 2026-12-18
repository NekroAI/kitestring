// Package hookcli 实现 ks hook <tool> <event>：Claude Code / Codex 调用的薄客户端。
// 只与本机 daemon 通信，带硬超时；任何失败都静默放行，绝不阻塞或打断 agent（D12）。
package hookcli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
)

// Timeout 是 hook 等待 daemon 的上限。
const Timeout = 1500 * time.Millisecond

// reportedEnv 是 hook 唯一会上报的环境变量白名单（D13）：CLAUDE_CONFIG_DIR 与 ANTIGRAVITY_APP_DATA_DIR 只是目录路径（R-240），
// ANTIGRAVITY_ROOT_CONVERSATION_ID 仅是父会话 ID（不含参数与正文，R-429），TMUX / TMUX_PANE 仅用于本机 daemon 查窗口名（R-644，不上报 Hub）。
// ANTHROPIC_API_KEY / ANTHROPIC_BASE_URL / ANTIGRAVITY_CSRF_TOKEN / ANTIGRAVITY_LS_ADDRESS 等凭证与网关地址不在其中，也不得加入。
// KS_LAUNCH_ID 是纸鸢在 Rex 终端里开会话时传入的短标识，仅供本机 daemon 把终端里的会话和开启请求对上，不能用于授权。REX_BLOCK 仅在本机交叉核对，不上报 Hub。
var reportedEnv = []string{"CLAUDE_CODE_ENTRYPOINT", "TERM_PROGRAM", "TMUX", "TMUX_PANE", "CLAUDE_CONFIG_DIR", "ANTIGRAVITY_AGENT", "ANTIGRAVITY_APP_DATA_DIR", "ANTIGRAVITY_ROOT_CONVERSATION_ID", "KS_LAUNCH_ID", "REX_BLOCK"}

func collectEnv() map[string]string {
	return collectEnvForPayload(nil)
}

func collectEnvForPayload(payload map[string]any) map[string]string {
	env := map[string]string{}
	for _, k := range reportedEnv {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	if env["ANTIGRAVITY_ROOT_CONVERSATION_ID"] == "" {
		payloadCID := payloadConversationID(payload)
		if rootID := extractAgyRootIDFromSourceMetadata(os.Getenv("ANTIGRAVITY_SOURCE_METADATA"), payloadCID); rootID != "" {
			env["ANTIGRAVITY_ROOT_CONVERSATION_ID"] = rootID
		}
	}
	return env
}

func payloadConversationID(payload map[string]any) string {
	for _, k := range []string{"conversationId", "conversation_id", "sessionId", "session_id"} {
		if s, ok := payload[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// extractAgyRootIDFromSourceMetadata 仅从 ANTIGRAVITY_SOURCE_METADATA JSON 提取 rootConversationId（纯 ID，不透传 toolCall 参数等正文，D13 / R-429）。
// 当 metadata 带 conversationId 且与当前 hook 的 payloadCID 不一致时，说明该环境变量继承自外层子任务 shell（如接班拉起独立 agy 或测试），必须忽略。
func extractAgyRootIDFromSourceMetadata(raw, payloadCID string) string {
	if raw == "" {
		return ""
	}
	var meta struct {
		ConversationID       string `json:"conversationId"`
		ConversationIDSn     string `json:"conversation_id"`
		RootConversationID   string `json:"rootConversationId"`
		RootConversationIDSn string `json:"root_conversation_id"`
	}
	if json.Unmarshal([]byte(raw), &meta) != nil {
		return ""
	}
	metaCID := meta.ConversationID
	if metaCID == "" {
		metaCID = meta.ConversationIDSn
	}
	if payloadCID != "" && metaCID != "" && metaCID != payloadCID {
		return ""
	}
	id := meta.RootConversationID
	if id == "" {
		id = meta.RootConversationIDSn
	}
	if len(id) > 128 {
		return ""
	}
	return id
}

// Run 执行 hook，始终返回 0。
func Run(args []string, stdin io.Reader, stdout io.Writer) int {
	if len(args) < 1 {
		return 0
	}
	tool, event := args[0], ""
	if len(args) > 1 {
		event = args[1]
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
	if err != nil {
		writeAgyFallback(stdout, tool, event)
		return 0
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		writeAgyFallback(stdout, tool, event)
		return 0
	}
	if event == "" {
		event, _ = payload["hook_event_name"].(string)
		if event == "" {
			event, _ = payload["hookEventName"].(string)
		}
	}
	req := protocol.HookRequest{Tool: tool, Event: event, Payload: payload, PPID: os.Getppid(), Env: map[string]string{}}
	req.Env = collectEnvForPayload(payload)
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	var resp protocol.HookResponse
	if err := client.New(Timeout).Do(ctx, "POST", "/hook", req, &resp); err != nil {
		writeAgyFallback(stdout, tool, event)
		return 0
	}
	if tool == protocol.ToolAgy {
		writeAgyResponse(stdout, event, resp)
		return 0
	}
	if resp.Deny != "" {
		// PreToolUse hook 直接拒绝本次工具调用（如重复 ks wait，R-435）：Claude Code / Codex 均认 hookSpecificOutput.permissionDecision=deny
		name, _ := payload["hook_event_name"].(string)
		if name == "" {
			name = event
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":            name,
				"permissionDecision":       "deny",
				"permissionDecisionReason": resp.Deny,
			},
		})
		return 0
	}
	if resp.Block != "" {
		// Stop hook 拦下结束：Claude Code 与 Codex 都认 decision=block，reason 交给 Agent 继续处理（R-83）
		_ = json.NewEncoder(stdout).Encode(map[string]any{"decision": "block", "reason": resp.Block})
		return 0
	}
	if resp.Context == "" {
		return 0
	}
	name, _ := payload["hook_event_name"].(string)
	if name == "" {
		name = event
	}
	_ = json.NewEncoder(stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]any{"hookEventName": name, "additionalContext": resp.Context},
	})
	return 0
}

func writeAgyFallback(stdout io.Writer, tool, event string) {
	if tool != protocol.ToolAgy {
		return
	}
	if event == "PreToolUse" || event == "Stop" {
		_ = json.NewEncoder(stdout).Encode(map[string]any{"decision": "allow"})
		return
	}
	_, _ = io.WriteString(stdout, "{}\n")
}

func agySupportsInjectSteps(event string) bool {
	switch event {
	case "SessionStart", "PreInvocation", "PostInvocation":
		return true
	}
	return false
}

func writeAgyResponse(stdout io.Writer, event string, resp protocol.HookResponse) {
	if resp.Deny != "" && event == "PreToolUse" {
		// Antigravity 的 PreToolUse hook 使用 decision=deny + reason 硬拦截工具调用（R-435）。
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"decision": "deny",
			"reason":   resp.Deny,
		})
		return
	}
	if resp.Block != "" && event == "Stop" {
		// Antigravity 的 Stop hook 使用 decision=continue + reason 拦下结束并继续执行。
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"decision": "continue",
			"reason":   resp.Block,
		})
		return
	}
	if resp.Context != "" && agySupportsInjectSteps(event) {
		out := map[string]any{
			"injectSteps": []map[string]any{
				{"systemMessage": map[string]any{"systemMessage": resp.Context}},
			},
		}
		_ = json.NewEncoder(stdout).Encode(out)
		return
	}
	writeAgyFallback(stdout, protocol.ToolAgy, event)
}
