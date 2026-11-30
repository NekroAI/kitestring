package main

import (
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-272、R-419：按 Harness（tool）分别应用全局设置的单次待命时长和允许上限；
// --timeout 超过当前工具上限按上限截断并提示；常驻会话最后一段空等只等到空等下线的时刻。
func TestWaitTimeout(t *testing.T) {
	m := time.Minute
	h := time.Hour
	cases := []struct {
		name            string
		tool            string
		want, max, left time.Duration
		got, limit      time.Duration
		clipped         bool
	}{
		// Claude Code：默认 55m，允许上限 720m（12h）
		{"claude 不填按默认 55 分钟", protocol.ToolClaude, 0, 0, 0, 55 * m, 55 * m, false},
		{"claude 离线兜底 --timeout 3h 截到默认 55 分钟", protocol.ToolClaude, 3 * h, 0, 0, 55 * m, 55 * m, true},
		{"claude --timeout 12h 超过全局 55 分钟截到 55 分钟", protocol.ToolClaude, 12 * h, 55 * m, 0, 55 * m, 55 * m, true},
		{"claude --timeout 20m 照用", protocol.ToolClaude, 20 * m, 0, 0, 20 * m, 55 * m, false},
		{"claude 全局设成 30 分钟", protocol.ToolClaude, 0, 30 * m, 0, 30 * m, 30 * m, false},
		{"claude 全局设成 120 分钟放行", protocol.ToolClaude, 0, 120 * m, 0, 120 * m, 120 * m, false},
		{"claude 全局超过上限 720m 截到 12h", protocol.ToolClaude, 0, 900 * m, 0, 12 * h, 12 * h, false},
		{"claude --timeout 超过全局上限", protocol.ToolClaude, 40 * m, 30 * m, 0, 30 * m, 30 * m, true},
		{"claude 常驻离空等下线只剩 10 分钟", protocol.ToolClaude, 0, 0, 10 * m, 10 * m, 55 * m, false},
		{"claude 常驻离空等下线还早", protocol.ToolClaude, 0, 0, 4 * h, 55 * m, 55 * m, false},

		// Codex：默认 480m（8h），允许上限 1440m（24h）
		{"codex 不填按默认 8 小时", protocol.ToolCodex, 0, 0, 0, 8 * h, 8 * h, false},
		{"codex 全局设成 10 小时", protocol.ToolCodex, 0, 10 * h, 0, 10 * h, 10 * h, false},
		{"codex 全局超过上限 24h 截到 24h", protocol.ToolCodex, 0, 30 * h, 0, 24 * h, 24 * h, false},
		{"codex --timeout 12h 超过全局 8h 截到 8h", protocol.ToolCodex, 12 * h, 8 * h, 0, 8 * h, 8 * h, true},
		{"codex 常驻受空等下线 4h 约束", protocol.ToolCodex, 0, 8 * h, 4 * h, 4 * h, 8 * h, false},

		// Antigravity（agy）：默认 480m（8h），允许上限 1440m（24h）
		{"agy 不填按默认 8 小时", protocol.ToolAgy, 0, 0, 0, 8 * h, 8 * h, false},
		{"agy 轻接入吃满全局 12 小时", protocol.ToolAgy, 0, 12 * h, 0, 12 * h, 12 * h, false},
		{"agy 常驻受空等下线 2h 约束", protocol.ToolAgy, 0, 8 * h, 2 * h, 2 * h, 8 * h, false},
		{"agy --timeout 30h 截到全局上限 24h", protocol.ToolAgy, 30 * h, 24 * h, 0, 24 * h, 24 * h, true},
	}
	for _, c := range cases {
		got, limit, clipped := waitTimeout(c.tool, c.want, c.max, c.left)
		if got != c.got || limit != c.limit || clipped != c.clipped {
			t.Errorf("%s：得到 %v / %v / %v，应为 %v / %v / %v", c.name, got, limit, clipped, c.got, c.limit, c.clipped)
		}
	}
}
