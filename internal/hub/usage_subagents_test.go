package hub

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 子任务统计（R-649）：身份 × 模型汇总、明细字段（派发信息、看不到、时长）、主会话按模型覆盖 agy 主线、跟随筛选。
func TestUsageSubagentStats(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	if err := h.savePricingCatalog(ctx, SyncedPriceCatalog{
		Source: "models.dev", SyncedAt: time.Now().UTC().Format(time.RFC3339),
		Models: map[string]SyncedModel{
			"claude-opus-5-5":   {Provider: "anthropic", In: 5, Out: 25, CW: 6.25, CR: 0.5},
			"claude-sonnet-5-5": {Provider: "anthropic", In: 3, Out: 15, CW: 3.75, CR: 0.3},
			"gemini-4-neon":     {Provider: "google", In: 3, Out: 15, CR: 0.15},
			"gemini-4-hydrogen": {Provider: "google", In: 1.5, Out: 7.5, CR: 0.075},
		},
	}); err != nil {
		t.Fatal(err)
	}
	dev, _ := st.CreateDevice(ctx, "nexus-mini", "h1")
	now := time.Now().UTC()
	m := now.Unix() / 60
	for _, s := range []store.Session{
		{Key: "claude:pm1", Tool: "claude", SessionID: "pm1", DeviceID: dev.ID, Role: "pm", Title: "主调度", State: "running", StartedAt: now.Add(-time.Hour), LastActiveAt: now},
		{Key: "agy:dev1", Tool: "agy", SessionID: "dev1", DeviceID: dev.ID, Role: "dev", Title: "开发一号", State: "running", StartedAt: now.Add(-time.Hour), LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.ApplyUsageForDevice(ctx, dev.ID, []protocol.UsageMinute{
		{Key: "claude:pm1", Model: "claude-opus-5-5", Minute: m, Input: 1000, CacheW: 1000, Output: 1000, Requests: 3},
		{Key: "claude:pm1", Agent: "a1", Model: "claude-sonnet-5-5", Minute: m, Input: 2000, Output: 1000, Requests: 2},
		{Key: "claude:pm1", Agent: "a2", Model: "claude-opus-5-5", Minute: m, Input: 50000, Output: 10000, Requests: 9},
		{Key: "claude:pm1", Agent: "a3", Model: "claude-sonnet-5-5", Minute: m, Input: 100, Output: 100, Requests: 1},
		{Key: "agy:dev1", Model: "gemini-4-neon-high", Minute: m, Input: 9000, Output: 900, Requests: 4},
		{Key: "agy:dev1", Agent: "g1", Model: "gemini-4-hydrogen-tiered-high", Minute: m, Input: 3000, Output: 300, Requests: 2},
	}, nil, now); err != nil {
		t.Fatal(err)
	}
	startMs := now.Add(-30 * time.Minute).UnixMilli()
	db := st.DB()
	if _, err := db.ExecContext(ctx, `UPDATE sessions SET role = CASE key WHEN 'claude:pm1' THEN 'pm' ELSE '' END, name = CASE key WHEN 'claude:pm1' THEN '主调度' ELSE '开发一号' END`); err != nil {
		t.Fatal(err)
	}
	// 开发会话结束后身份已清掉：统计按记录里它最后一次带的身份（改需求状态时存的快照）
	p1, err := st.ResolveProject(ctx, dev.ID, "/repo/ks", nil)
	if err != nil {
		t.Fatal(err)
	}
	req, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "统计", Status: store.ReqInProgress, Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO status_changes(id, requirement_id, from_status, to_status, actor, session_key, role, at) VALUES
		('sc1', ?, 'ready', 'in_progress', 'agent', 'agy:dev1', 'aide', ?), ('sc2', ?, 'in_progress', 'review', 'agent', 'agy:dev1', 'dev', ?)`,
		req.ID, now.Add(-50*time.Minute).Format(time.RFC3339Nano), req.ID, now.Add(-10*time.Minute).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO lane_agents(session_key, agent_id, label, agent_type, started_ms, ended_ms) VALUES
		('claude:pm1', 'a1', '搜采集链路', 'Explore', ?, ?), ('claude:pm1', 'a2', '实现统计', 'general-purpose', ?, NULL), ('agy:dev1', 'g1', '查样式', 'self', ?, ?)`,
		startMs, startMs+120000, startMs, startMs, startMs+60000); err != nil {
		t.Fatal(err)
	}
	if err := st.ApplyAgentMeta(ctx, []protocol.AgentMeta{
		{Key: "claude:pm1", Agent: "a1", Pick: protocol.AgentPickSet, Model: "sonnet", Tier: "sonnet（便宜档）", Reason: "只读搜索"},
		{Key: "claude:pm1", Agent: "a2", Pick: protocol.AgentPickInherit, Label: "实现统计接口"},
		{Key: "claude:pm1", Agent: "a3", Pick: "乱写", Label: "只在 meta 里有名字"},
	}, now); err != nil {
		t.Fatal(err)
	}

	out, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "7d"}})
	if err != nil {
		t.Fatal(err)
	}
	sub := out.Body.Subagents
	if sub.ItemsTotal != 4 || len(sub.Items) != 4 {
		t.Fatalf("子任务数 = %d %+v", sub.ItemsTotal, sub.Items)
	}
	items := map[string]UsageSubagentRow{}
	for _, it := range sub.Items {
		items[it.AgentID] = it
	}
	if sub.Items[0].AgentID != "a2" {
		t.Fatalf("默认应按费用从高到低：%+v", sub.Items[0])
	}
	a1 := items["a1"]
	if a1.SessionTitle != "主调度" || a1.Role != "pm" || a1.Label != "搜采集链路" || a1.Model != "claude-sonnet-5-5" || a1.Pick != "set" || a1.PickModel != "sonnet" ||
		a1.Tier != "sonnet（便宜档）" || a1.Reason != "只读搜索" || a1.DurationMs == nil || *a1.DurationMs != 120000 || a1.Running || a1.EstimatedCost == nil {
		t.Fatalf("a1 = %+v", a1)
	}
	if a2 := items["a2"]; a2.Pick != "inherit" || a2.Label != "实现统计接口" || a2.DurationMs != nil || !a2.Running || a2.Tier != "" {
		t.Fatalf("a2 = %+v", a2)
	}
	if a3 := items["a3"]; a3.Pick != "" || a3.Label != "只在 meta 里有名字" || a3.DurationMs != nil || a3.Running {
		t.Fatalf("a3（名单里没有、选模型乱写按看不到）= %+v", a3)
	}
	if g1 := items["g1"]; g1.Role != "dev" || g1.Tool != "agy" || g1.Pick != "" || g1.Tier != "" || g1.Reason != "" || g1.Model != "gemini-4-hydrogen-tiered-high" || g1.DurationMs == nil {
		t.Fatalf("agy 子任务应是看不到派发信息：%+v", g1)
	}
	groups := map[string]UsageSubagentGroup{}
	for _, g := range sub.Groups {
		groups[g.Key] = g
	}
	ps := groups["pm|claude-sonnet-5-5"]
	if ps.Count != 2 || ps.PickSet != 1 || ps.PickUnknown != 1 || ps.DurationCount != 1 || ps.AvgDurationMs == nil || *ps.AvgDurationMs != 120000 || ps.RoleLabel == "" {
		t.Fatalf("主调度 × sonnet = %+v", ps)
	}
	if po := groups["pm|claude-opus-5-5"]; po.Count != 1 || po.PickInherit != 1 || po.AvgDurationMs != nil {
		t.Fatalf("主调度 × opus = %+v", po)
	}
	if len(groups) != 3 {
		t.Fatalf("分组 = %+v", sub.Groups)
	}
	mains := map[string]UsageMainModelRow{}
	for _, mm := range sub.MainModels {
		mains[mm.Key] = mm
	}
	if d := mains["dev|gemini-4-neon-high"]; d.Sessions != 1 || len(d.Tools) != 1 || d.Tools[0] != "agy" || d.FreshTokens != 9900 {
		t.Fatalf("主会话按模型应含 agy 主线：%+v", sub.MainModels)
	}
	if len(mains) != 2 {
		t.Fatalf("主会话按模型不该含子任务：%+v", sub.MainModels)
	}
	for _, s := range out.Body.Dimensions.Session {
		if s.SessionKey == "agy:dev1" && (len(s.MainModels) != 1 || s.MainModels[0] != "gemini-4-neon-high") {
			t.Fatalf("会话主线模型 = %+v", s.MainModels)
		}
	}

	// 跟随筛选：只看主会话时没有子任务；按身份筛只剩开发的
	out, err = h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "7d", Scope: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Body.Subagents.Items) != 0 || len(out.Body.Subagents.Groups) != 0 || len(out.Body.Subagents.MainModels) != 2 {
		t.Fatalf("只看主会话 = %+v", out.Body.Subagents)
	}
	out, err = h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "7d", Role: "pm"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Body.Subagents.Items) != 3 || len(out.Body.Subagents.MainModels) != 1 {
		t.Fatalf("按身份筛 = %+v", out.Body.Subagents.Items)
	}
}
