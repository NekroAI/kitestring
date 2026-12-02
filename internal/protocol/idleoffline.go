package protocol

import "time"

// IdleOfflineLimit 定义某个 Harness（工具）的全局默认空等下线时长与允许范围（单位：分钟，R-436）。
type IdleOfflineLimit struct {
	Default int
	Min     int
	Max     int
}

const (
	// IdleOfflineDefaultMinutes 是各工具空等下线默认时长（4 小时）。
	IdleOfflineDefaultMinutes = 240
	// IdleOfflineMin 是允许设置的最小空等下线时长（1 小时）。
	IdleOfflineMin = 60
	// IdleOfflineMax 是允许设置的最大空等下线时长（24 小时）。
	IdleOfflineMax = 1440
)

// IdleOfflineTools 是支持单独配置全局默认空等下线时长的工具列表（按展示顺序，DSH 由插件自动待命不在此列）。
var IdleOfflineTools = []string{ToolClaude, ToolCodex, ToolAgy}

// IdleOfflineLimits 是各 Harness 的空等下线默认与允许范围（分钟）。
var IdleOfflineLimits = map[string]IdleOfflineLimit{
	ToolClaude: {Default: IdleOfflineDefaultMinutes, Min: IdleOfflineMin, Max: IdleOfflineMax},
	ToolCodex:  {Default: IdleOfflineDefaultMinutes, Min: IdleOfflineMin, Max: IdleOfflineMax},
	ToolAgy:    {Default: IdleOfflineDefaultMinutes, Min: IdleOfflineMin, Max: IdleOfflineMax},
}

// IdleOfflineDefault 返回工具 tool 的默认空等下线时长；未单列工具回落到 4 小时。
func IdleOfflineDefault(tool string) time.Duration {
	if lim, ok := IdleOfflineLimits[tool]; ok {
		return time.Duration(lim.Default) * time.Minute
	}
	return time.Duration(IdleOfflineDefaultMinutes) * time.Minute
}

// DefaultIdleOfflineByTool 返回完整的各工具默认空等下线时长映射（分钟）。
func DefaultIdleOfflineByTool() map[string]int {
	out := make(map[string]int, len(IdleOfflineTools))
	for _, tool := range IdleOfflineTools {
		out[tool] = IdleOfflineLimits[tool].Default
	}
	return out
}
