package protocol

import "time"

// WaitLimit 定义某个 Harness（工具）的 ks wait 单次待命时长默认值与允许范围（单位：分钟，R-419）。
type WaitLimit struct {
	Default int
	Min     int
	Max     int
}

// WaitTools 是支持单独配置 ks wait 单次待命时长的工具列表（按展示顺序）。
var WaitTools = []string{ToolClaude, ToolCodex, ToolAgy}

// WaitLimits 是各 Harness 的单次待命时长默认与允许范围（分钟）。
//   - Claude Code：默认 55 分钟（≤55 分钟可沿用 1 小时提示缓存），允许 5～720 分钟
//   - Codex：默认 480 分钟（8 小时，缓存有效期 >24 小时），允许 5～1440 分钟
//   - Antigravity：默认 480 分钟（8 小时，后台待命零消耗），允许 5～1440 分钟
//   - DSH：由 Host 插件自动静默待命，不在此表配置
var WaitLimits = map[string]WaitLimit{
	ToolClaude: {Default: 55, Min: 5, Max: 720},
	ToolCodex:  {Default: 480, Min: 5, Max: 1440},
	ToolAgy:    {Default: 480, Min: 5, Max: 1440},
}

// WaitDefault 返回工具 tool 的默认单次待命时长；未单列工具回落到 Claude Code 默认值（55 分钟）。
func WaitDefault(tool string) time.Duration {
	if lim, ok := WaitLimits[tool]; ok {
		return time.Duration(lim.Default) * time.Minute
	}
	return time.Duration(WaitLimits[ToolClaude].Default) * time.Minute
}

// WaitCap 返回工具 tool 允许的单次待命上限；未单列工具回落到 Claude Code 上限（720 分钟）。
func WaitCap(tool string) time.Duration {
	if lim, ok := WaitLimits[tool]; ok {
		return time.Duration(lim.Max) * time.Minute
	}
	return time.Duration(WaitLimits[ToolClaude].Max) * time.Minute
}

// WaitBounds 返回工具 tool 的默认单次待命时长与允许上限。
func WaitBounds(tool string) (def, cap time.Duration) {
	return WaitDefault(tool), WaitCap(tool)
}

// DefaultWaitMaxByTool 返回完整的各工具默认单次待命时长映射（分钟）。
func DefaultWaitMaxByTool() map[string]int {
	out := make(map[string]int, len(WaitTools))
	for _, tool := range WaitTools {
		out[tool] = WaitLimits[tool].Default
	}
	return out
}
