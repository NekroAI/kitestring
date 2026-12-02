package protocol

import (
	"fmt"
	"strings"
)

// 上下文分级提醒与自主换班策略（R-426）。
// 按 Harness（claude / codex / agy / dsh）独立开关与配置 3 档 token 阈值：
// 预警线（warn）< 建议线（advise）< 上限线（limit）。
// 低于预警线不提醒，且 Hub 服务端硬门禁拒绝自主换班（仅 --force 例外）。

const (
	ContextRelayWarnDefault    = 240_000
	ContextRelayAgyWarnDefault = 150_000
	ContextRelayAdviseDefault  = 300_000
	ContextRelayLimitDefault   = 400_000
	ContextRelayMaxTokens      = 10_000_000
)

// ContextRelayTools 是支持配置上下文分级换班阈值的 Harness 列表（按展示顺序）。
var ContextRelayTools = []string{ToolClaude, ToolCodex, ToolAgy, ToolDSH}

// ContextRelayPolicy 描述单个 Harness 的上下文分级阈值配置。
type ContextRelayPolicy struct {
	Enabled bool `json:"enabled" doc:"是否开启上下文分级提醒与自主换班"`
	Warn    int  `json:"warn" doc:"预警线（token）：低于此值不提醒，且服务端硬拒绝自主换班"`
	Advise  int  `json:"advise" doc:"建议线（token）：建议结束当前小步后尽快换班"`
	Limit   int  `json:"limit" doc:"上限线（token）：强提示在稳妥点立即交班，仍不强杀正在执行的任务"`
}

// ContextRelayAutoSpawn 返回该 Harness 是否已支持自动拉起接班新会话。
func ContextRelayAutoSpawn(tool string) bool {
	return strings.ToLower(strings.TrimSpace(tool)) == ToolAgy
}

// DefaultContextRelayPolicy 返回指定 Harness 的默认上下文分级策略。
// Antigravity 默认开启并预置建议值（150k / 300k / 400k，D-5932 只降预警线，后两档维持）；其余 Harness 预留配置位，默认关闭。
func DefaultContextRelayPolicy(tool string) ContextRelayPolicy {
	isAgy := strings.ToLower(strings.TrimSpace(tool)) == ToolAgy
	warn := ContextRelayWarnDefault
	if isAgy {
		warn = ContextRelayAgyWarnDefault
	}
	return ContextRelayPolicy{
		Enabled: isAgy,
		Warn:    warn,
		Advise:  ContextRelayAdviseDefault,
		Limit:   ContextRelayLimitDefault,
	}
}

// DefaultContextRelayByTool 返回完整的各 Harness 默认上下文分级策略映射。
func DefaultContextRelayByTool() map[string]ContextRelayPolicy {
	out := make(map[string]ContextRelayPolicy, len(ContextRelayTools))
	for _, tool := range ContextRelayTools {
		out[tool] = DefaultContextRelayPolicy(tool)
	}
	return out
}

// IsContextRelayTool 判断 tool 是否属于内置 4 个 Harness 之一。
func IsContextRelayTool(tool string) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case ToolClaude, ToolCodex, ToolAgy, ToolDSH:
		return true
	}
	return false
}

// ValidateContextRelayPolicy 严格校验 0 < warn < advise < limit <= ContextRelayMaxTokens。
func ValidateContextRelayPolicy(tool string, p ContextRelayPolicy) error {
	if p.Warn <= 0 || p.Advise <= 0 || p.Limit <= 0 {
		return fmt.Errorf("%s 上下文阈值须大于 0", tool)
	}
	if p.Limit > ContextRelayMaxTokens {
		return fmt.Errorf("%s 上下文上限不能超过 %d", tool, ContextRelayMaxTokens)
	}
	if !(p.Warn < p.Advise && p.Advise < p.Limit) {
		return fmt.Errorf("%s 上下文阈值须满足 预警线 < 建议线 < 上限线（收到 %d / %d / %d）", tool, p.Warn, p.Advise, p.Limit)
	}
	return nil
}

// ContextTier 计算实测上下文 tokens 落入的提醒档位：0 未达预警线、1 预警线、2 建议线、3 上限线。
func ContextTier(tokens int, p ContextRelayPolicy) int {
	if !p.Enabled || tokens <= 0 || p.Warn <= 0 {
		return 0
	}
	switch {
	case p.Limit > 0 && tokens >= p.Limit:
		return 3
	case p.Advise > 0 && tokens >= p.Advise:
		return 2
	case tokens >= p.Warn:
		return 1
	default:
		return 0
	}
}

// SessionContext 是 daemon 在 usageScanner 15s 增量扫描时同步给 Hub 的实时上下文估算值（R-426）。
type SessionContext struct {
	Key   string `json:"k"`
	Used  int    `json:"u"`
	Max   int    `json:"m,omitempty"`
	Model string `json:"model,omitempty"`
}
