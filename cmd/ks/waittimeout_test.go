package main

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/daemon"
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

func TestWaitTimeoutMessageKeepOnline(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local)
	sameDay := time.Date(2026, 12, 1, 18, 30, 0, 0, time.Local).UTC().Format(time.RFC3339)
	nextDay := time.Date(2026, 12, 2, 9, 15, 0, 0, time.Local).UTC().Format(time.RFC3339)

	// 1. Claude 轻接入锁定期内超时：优先要求续挂，不走轻接入结束逻辑
	msg := waitTimeoutMessage(daemon.WaitResult{
		Reason: "timeout", Session: "claude:s1", Lite: true, KeepOnlineUntil: sameDay,
	}, protocol.ToolClaude, "55 分钟", now, nil)
	if !strings.Contains(msg, "已锁定在线至 18:30") || !strings.Contains(msg, "在后台运行 ks wait") || !strings.Contains(msg, "不要结束本轮") {
		t.Fatalf("Claude 锁定在线超时提示不对：%s", msg)
	}

	// 2. Codex 跨天锁定超时：前台运行 ks wait + 跨天格式
	msg = waitTimeoutMessage(daemon.WaitResult{
		Reason: "timeout", Session: "codex:s2", KeepOnlineUntil: nextDay,
	}, protocol.ToolCodex, "8 小时", now, nil)
	if !strings.Contains(msg, "已锁定在线至 12 月 2 日 09:15") || !strings.Contains(msg, "在前台运行 ks wait") {
		t.Fatalf("Codex 锁定在线超时提示不对：%s", msg)
	}

	// 3. Antigravity 锁定超时：带 run_command 后台参数
	msg = waitTimeoutMessage(daemon.WaitResult{
		Reason: "timeout", Session: "agy:s3", Resident: true, KeepOnlineUntil: sameDay,
	}, protocol.ToolAgy, "8 小时", now, func() string { return "SHOULD_NOT_OFFLINE" })
	if !strings.Contains(msg, "WaitMsBeforeAsync=500") || !strings.Contains(msg, "BypassSandbox=true") || strings.Contains(msg, "SHOULD_NOT_OFFLINE") {
		t.Fatalf("Antigravity 锁定在线超时提示不对：%s", msg)
	}

	// 4. 未锁定时恢复原有轻接入 / 常驻规则
	msg = waitTimeoutMessage(daemon.WaitResult{
		Reason: "timeout", Session: "claude:s1", Lite: true,
	}, protocol.ToolClaude, "55 分钟", now, nil)
	if !strings.Contains(msg, "不要再运行 ks wait 续等") {
		t.Fatalf("未锁定轻接入应恢复原逻辑：%s", msg)
	}
	msg = waitTimeoutMessage(daemon.WaitResult{
		Reason: "timeout", Session: "claude:pm", Resident: true,
	}, protocol.ToolClaude, "55 分钟", now, func() string { return "OFFLINE_HINT" })
	if msg != "OFFLINE_HINT" {
		t.Fatalf("未锁定常驻超时应走空等下线检查：%s", msg)
	}

	// 5. R-436：未锁定的轻接入与无身份会话超时同样复查空等下线
	msg = waitTimeoutMessage(daemon.WaitResult{
		Reason: "timeout", Session: "agy:lite1", Lite: true,
	}, protocol.ToolAgy, "4 小时", now, func() string { return "LITE_OFFLINE_HINT" })
	if msg != "LITE_OFFLINE_HINT" {
		t.Fatalf("未锁定轻接入超时满门槛应返回空等下线提示：%s", msg)
	}
	msg = waitTimeoutMessage(daemon.WaitResult{
		Reason: "timeout", Session: "agy:plain1",
	}, protocol.ToolAgy, "4 小时", now, func() string { return "PLAIN_OFFLINE_HINT" })
	if msg != "PLAIN_OFFLINE_HINT" {
		t.Fatalf("未锁定无身份超时满门槛应返回空等下线提示：%s", msg)
	}
}
