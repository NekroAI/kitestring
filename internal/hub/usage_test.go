package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// models.dev 同步、解析优先级（手动覆盖 > 精确 ID > 归一化匹配）、Claude cw1h 按 2× input 折算、离线缓存兜底与恢复同步价（R-422）。
func TestPricingSyncNormalizeAndOverride(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))

	failMode := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode {
			http.Error(w, "upstream down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{
			"openrouter": {
				"id": "openrouter",
				"models": {
					"claude-opus-5-5": {"id": "claude-opus-5-5", "cost": {"input": 99, "output": 999}}
				}
			},
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-opus-5-5": {"id": "claude-opus-5-5", "cost": {"input": 4, "output": 20, "cache_write": 5, "cache_read": 0.2}},
					"claude-sonnet-4-6": {"id": "claude-sonnet-4-6", "cost": {"input": 3, "output": 15, "cache_write": 3.75, "cache_read": 0.3}}
				}
			},
			"google": {
				"id": "google",
				"models": {
					"gemini-4-neon": {"id": "gemini-4-neon", "cost": {"input": 3, "output": 15, "cache_read": 0.15}},
					"gemini-4-hydrogen": {"id": "gemini-4-hydrogen", "cost": {"input": 1.5, "output": 7.5, "cache_read": 0.075}}
				}
			},
			"openai": {
				"id": "openai",
				"models": {
					"gpt-6.1-sol": {"id": "gpt-6.1-sol", "cost": {"input": 2, "output": 10, "cache_write": 2.5, "cache_read": 0.1}}
				}
			}
		}`))
	}))
	defer srv.Close()
	h.pricingURL = srv.URL

	ctx := context.Background()
	cat, err := h.syncModelsDev(ctx)
	if err != nil {
		t.Fatalf("syncModelsDev 失败：%v", err)
	}
	if len(cat.Models) != 5 {
		t.Fatalf("解析模型数 = %d，期望 5：%+v", len(cat.Models), cat.Models)
	}
	// 一手供应商 anthropic 优先于聚合商 openrouter
	if opus := cat.Models["claude-opus-5-5"]; opus.Provider != "anthropic" || opus.In != 4 || opus.CW != 5 {
		t.Fatalf("anthropic 应优先于 openrouter：%+v", opus)
	}
	// models.dev 缺省 cache_write 时回落到 input
	if gem := cat.Models["gemini-4-neon"]; gem.CW != 3 || gem.CR != 0.15 {
		t.Fatalf("gemini-4-neon 缺省 cache_write 应等于 input：%+v", gem)
	}

	// 离线 / 上游失败时保留上次本地缓存
	failMode = true
	if _, err := h.syncModelsDev(ctx); err == nil {
		t.Fatal("上游 503 时应返回错误")
	}
	res, _, err := h.buildPriceResolver(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 1. 精确匹配
	if r := res.Resolve("claude-opus-5-5"); r.Source != PriceSourceSynced || *r.In != 4 || *r.Out != 20 {
		t.Fatalf("精确匹配失败：%+v", r)
	}
	// 2. 归一化匹配：厂商前缀 + 日期后缀 + 档位后缀 + 点号连字符
	cases := []struct {
		raw      string
		wantID   string
		wantIn   float64
		wantSrc  string
	}{
		{"anthropic/claude-sonnet-4-6-20260101", "claude-sonnet-4-6", 3, PriceSourceSynced},
		{"us.anthropic.claude-sonnet-4.6-20260101-v1:0", "claude-sonnet-4-6", 3, PriceSourceSynced},
		{"gemini-4-neon-high", "gemini-4-neon", 3, PriceSourceSynced},
		{"gemini-4-hydrogen-tiered-high", "gemini-4-hydrogen", 1.5, PriceSourceSynced},
		{"custom-private-model-v9", "", 0, PriceSourceUnpriced},
	}
	for _, tc := range cases {
		got := res.Resolve(tc.raw)
		if got.Source != tc.wantSrc || (tc.wantSrc == PriceSourceSynced && (got.MatchedID != tc.wantID || *got.In != tc.wantIn)) {
			t.Fatalf("Resolve(%q) = %+v，期望 source=%s id=%s in=%v", tc.raw, got, tc.wantSrc, tc.wantID, tc.wantIn)
		}
	}

	// 3. 用户手动覆盖优先级最高，且再次同步绝不被覆盖；清空后恢复同步价
	f := func(v float64) *float64 { return &v }
	if _, err := h.putTokenPrices(ctx, &struct{ Body TokenPrices }{
		Body: TokenPrices{
			Currency: "¥",
			Prices:   []TokenPrice{{Model: "gpt-6.1-sol", In: f(1.5), Out: f(8), CW: f(1.5), CR: f(0.05)}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	failMode = false
	if _, err := h.syncModelsDev(ctx); err != nil {
		t.Fatal(err)
	}
	res, _, err = h.buildPriceResolver(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotManual := res.Resolve("gpt-6.1-sol")
	if gotManual.Source != PriceSourceManual || *gotManual.In != 1.5 || gotManual.SyncBase == nil || gotManual.SyncBase.In != 2 {
		t.Fatalf("手动覆盖应优先且保留 sync_base：%+v", gotManual)
	}
	// 清空手动覆盖 -> 恢复同步价
	if _, err := h.putTokenPrices(ctx, &struct{ Body TokenPrices }{Body: TokenPrices{Currency: "$", Prices: []TokenPrice{}}}); err != nil {
		t.Fatal(err)
	}
	res, _, _ = h.buildPriceResolver(ctx)
	if gotRestored := res.Resolve("gpt-6.1-sol"); gotRestored.Source != PriceSourceSynced || *gotRestored.In != 2 {
		t.Fatalf("清除覆盖后应恢复同步价：%+v", gotRestored)
	}

	// 4. Claude 1h 写缓存（cw1h）按 2× input 折算，5m 写缓存按 cw 单价
	// in=1M($4) + cw5m=1M($5) + cw1h=1M(2×$4=$8) + cr=1M($0.2) + out=1M($20) = $37.20
	cost := calcTokenCost(1_000_000, 2_000_000, 1_000_000, 1_000_000, 1_000_000, PriceQuartet{In: 4, Out: 20, CW: 5, CR: 0.2})
	if cost < 37.199 || cost > 37.201 {
		t.Fatalf("Claude cw1h 折算错误：got=%.4f, want=37.20", cost)
	}
}

// 用量统计聚合与下钻接口（R-422）：多设备 / Harness（含 profile）/ 五维归因 / 主子任务拆分 / 浪费诊断 / 未定价提示 / 下钻明细。
func TestUsageAggregateAndDrilldown(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	// 预置同步价格缓存（含 claude-opus-5-5、gpt-6.1-sol，不含 private-model 以测试未定价提示）
	if err := h.savePricingCatalog(ctx, SyncedPriceCatalog{
		Source:   "models.dev",
		SyncedAt: time.Now().UTC().Format(time.RFC3339),
		Models: map[string]SyncedModel{
			"claude-opus-5-5": {Provider: "anthropic", In: 4, Out: 20, CW: 5, CR: 0.2},
			"gpt-6.1-sol":     {Provider: "openai", In: 2, Out: 10, CW: 2.5, CR: 0.1},
		},
	}); err != nil {
		t.Fatal(err)
	}

	dev1, _ := st.CreateDevice(ctx, "nexus-mini", "h1")
	dev2, _ := st.CreateDevice(ctx, "macbook-pro", "h2")
	_ = st.SetDeviceOnline(ctx, dev1.ID, true, nil)
	p1, err := st.ResolveProject(ctx, dev1.ID, "/repo/ks", nil)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.ResolveProject(ctx, dev2.ID, "/repo/docs", nil)
	if err != nil {
		t.Fatal(err)
	}
	req1, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "用量统计页", Status: store.ReqInProgress, Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	hourMin := now.Unix() / 60

	// 会话 1：dev1, claude + profile claude-x, 关联 req1，有主会话 + 子任务 + 2 次缓存未命中冷启动（idle & compact）+ 1 次 start（不应算入浪费）
	if err := st.SaveSession(ctx, store.Session{
		Key: "claude:s1", Tool: "claude", Profile: "claude-x", SessionID: "s1", DeviceID: dev1.ID, ProjectID: p1,
		Title: "用量后端实现", State: "running", StartedAt: now.Add(-2 * time.Hour), LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.LinkSession(ctx, req1.ID, "claude:s1"); err != nil {
		t.Fatal(err)
	}
	// 会话 2：dev2, codex, p2, 使用未定价模型 private-model + gpt-6.1-sol
	if err := st.SaveSession(ctx, store.Session{
		Key: "codex:s2", Tool: "codex", SessionID: "s2", DeviceID: dev2.ID, ProjectID: p2,
		Title: "文档索引优化", State: "idle", StartedAt: now.Add(-time.Hour), LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := st.ApplyUsageForDevice(ctx, dev1.ID, []protocol.UsageMinute{
		{Key: "claude:s1", Agent: "", Model: "claude-opus-5-5", Minute: hourMin, Input: 200_000, CacheW: 800_000, CacheW1h: 400_000, CacheR: 9_000_000, Output: 100_000, Requests: 50},
		{Key: "claude:s1", Agent: "sub1", Model: "claude-opus-5-5", Minute: hourMin, Input: 100_000, CacheW: 200_000, CacheW1h: 0, CacheR: 1_000_000, Output: 50_000, Requests: 10},
	}, []protocol.ColdStart{
		{Key: "claude:s1", At: hourMin*60000 - 3000, Model: "claude-opus-5-5", Tokens: 100_000, Cause: protocol.ColdFirst},
		{Key: "claude:s1", At: hourMin*60000 - 2000, Model: "claude-opus-5-5", Tokens: 200_000, Cause: protocol.ColdIdle, IdleMin: 65},
		{Key: "claude:s1", At: hourMin*60000 - 1000, Model: "claude-opus-5-5", Tokens: 100_000, Cause: protocol.ColdCompact},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ApplyUsageForDevice(ctx, dev2.ID, []protocol.UsageMinute{
		{Key: "codex:s2", Agent: "", Model: "gpt-6.1-sol", Minute: hourMin, Input: 100_000, CacheW: 0, CacheR: 900_000, Output: 50_000, Requests: 10},
		{Key: "codex:s2", Agent: "csub1", Model: "private-model", Minute: hourMin, Input: 50_000, CacheW: 0, CacheR: 50_000, Output: 25_000, Requests: 5},
	}, nil, now); err != nil {
		t.Fatal(err)
	}

	// 1. 全量查询（近 7 天）
	out, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "7d"}, GroupBy: "harness"})
	if err != nil {
		t.Fatalf("getUsage 失败：%v", err)
	}
	b := out.Body
	if b.UnpricedModelsCount != 1 {
		t.Fatalf("未定价模型数 = %d，期望 1", b.UnpricedModelsCount)
	}
	if !b.Overview.HasUnpriced || b.Overview.UnpricedFreshTokens != 75_000 || len(b.Overview.UnpricedModels) != 1 || b.Overview.UnpricedModels[0] != "private-model" {
		t.Fatalf("未定价提示不对：%+v", b.Overview)
	}
	if b.Overview.EstimatedCost == nil || *b.Overview.EstimatedCost <= 0 {
		t.Fatalf("已定价部分应有估算费用：%+v", b.Overview)
	}
	// 冷启动浪费排除 start，仅计 idle(200k) + compact(100k) = 2 次 / 300k
	if b.Overview.ColdStarts != 2 || b.Overview.ColdTokens != 300_000 || b.Overview.TopColdCause != protocol.ColdIdle {
		t.Fatalf("冷启动统计不对：%+v", b.Overview)
	}
	if len(b.Dimensions.Device) != 2 || len(b.Dimensions.Harness) != 2 || len(b.Dimensions.Model) != 3 || len(b.Dimensions.Project) != 2 {
		t.Fatalf("五维归因数量不对：dev=%d har=%d mod=%d proj=%d req=%d",
			len(b.Dimensions.Device), len(b.Dimensions.Harness), len(b.Dimensions.Model), len(b.Dimensions.Project), len(b.Dimensions.Req))
	}
	// Harness 维度应保留 profile
	var foundProfile bool
	for _, hr := range b.Dimensions.Harness {
		if hr.Key == "claude:claude-x" && hr.Profile == "claude-x" && hr.MainFreshTokens == 1_100_000 && hr.SubFreshTokens == 350_000 {
			foundProfile = true
		}
	}
	if !foundProfile {
		t.Fatalf("Harness profile 与主/子拆分不对：%+v", b.Dimensions.Harness)
	}
	// 胖上下文榜：claude:s1 平均上下文 = (200k+800k+9000k)/50 = 200k -> advice="split"
	if len(b.Waste.FatSessions) < 1 || b.Waste.FatSessions[0].SessionKey != "claude:s1" || b.Waste.FatSessions[0].AvgContext != 200_000 || b.Waste.FatSessions[0].Advice != "split" {
		t.Fatalf("胖上下文榜不对：%+v", b.Waste.FatSessions)
	}

	// 2. 筛选测试：按 harness=claude:claude-x 筛选，只剩 claude:s1 且无未定价模型
	filtered, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "today", Harness: "claude:claude-x"}, GroupBy: "device"})
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Body.Overview.Sessions != 1 || filtered.Body.Overview.HasUnpriced {
		t.Fatalf("筛选结果不对：%+v", filtered.Body.Overview)
	}

	// 3. 自定义时间范围校验
	todayStr := now.Format("2006-01-02")
	customOut, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "custom", From: todayStr, To: todayStr}})
	if err != nil || customOut.Body.Overview.Sessions != 2 {
		t.Fatalf("自定义范围查询失败：err=%v sessions=%d", err, customOut.Body.Overview.Sessions)
	}

	// 4. 下钻 API：按模型 private-model 下钻，应明确标未定价且列出 codex:s2
	dd, err := h.getUsageDrilldown(ctx, &usageDrilldownIn{
		UsageFilterIn: UsageFilterIn{Range: "7d"},
		Dim:           "model",
		Key:           "private-model",
	})
	if err != nil {
		t.Fatalf("getUsageDrilldown 失败：%v", err)
	}
	if dd.Body.Summary.EstimatedCost != nil || !dd.Body.Summary.HasUnpriced || len(dd.Body.Sessions) != 1 || dd.Body.Sessions[0].SessionKey != "codex:s2" || dd.Body.Sessions[0].SubagentCount != 1 {
		t.Fatalf("未定价模型下钻结果不对：%+v", dd.Body)
	}

	// 5. E2E HTTP 路由校验（/api/usage & /api/token-prices）
	if err := h.SetPassword(ctx, "test-pass-123"); err != nil {
		t.Fatal(err)
	}
	cookie, err := h.newWebSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h.Handler(nil))
	defer ts.Close()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/usage?range=7d", nil)
	req.AddCookie(&cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/usage HTTP %d", resp.StatusCode)
	}
	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload["currency"] != "$" {
		t.Fatalf("HTTP /api/usage currency = %v", payload["currency"])
	}
}

// 用量统计扩展（R-423）：90d / all 长跨度分桶（按周/按月）、token_kind / project / role 趋势分组、
// model / role / scope 全局筛选与 facets、8 维归因（含 device_harness / role / session）及新维度下钻与 E2E。
func TestUsageExpansionR423(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	if err := h.savePricingCatalog(ctx, SyncedPriceCatalog{
		Source:   "models.dev",
		SyncedAt: time.Now().UTC().Format(time.RFC3339),
		Models: map[string]SyncedModel{
			"claude-opus-5-5": {Provider: "anthropic", In: 4, Out: 20, CW: 5, CR: 0.2},
			"gpt-6.1-sol":     {Provider: "openai", In: 2, Out: 10, CW: 2.5, CR: 0.1},
		},
	}); err != nil {
		t.Fatal(err)
	}

	dev1, _ := st.CreateDevice(ctx, "nexus-mini", "h1")
	dev2, _ := st.CreateDevice(ctx, "macbook-pro", "h2")
	p1, err := st.ResolveProject(ctx, dev1.ID, "/repo/ks", nil)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := st.ResolveProject(ctx, dev2.ID, "/repo/docs", nil)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	minNow := now.Unix() / 60
	// 210 天前的数据，用于验证 range=all 自动按月分桶
	minOld := now.AddDate(0, 0, -210).Unix() / 60

	if err := st.SaveSession(ctx, store.Session{
		Key: "claude:pm1", Tool: "claude", Profile: "claude-x", SessionID: "pm1", DeviceID: dev1.ID, ProjectID: p1,
		Title: "主调度看板", State: "running", StartedAt: now.AddDate(0, 0, -210), LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, "claude:pm1", "pm"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(ctx, store.Session{
		Key: "codex:norole", Tool: "codex", SessionID: "norole", DeviceID: dev2.ID, ProjectID: p2,
		Title: "无身份会话", State: "idle", StartedAt: now.Add(-time.Hour), LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// 注意：ApplyUsageForDevice 对 minute 会清理超过 36h 的 lane_tokens，但 lane_token_hours 会保留并被重建；
	// 用两批写入（分别传入对应时刻作为 now），确保 210 天前和当前小时都写入 lane_token_hours。
	if _, _, err := st.ApplyUsageForDevice(ctx, dev1.ID, []protocol.UsageMinute{
		{Key: "claude:pm1", Agent: "", Model: "claude-opus-5-5", Minute: minOld, Input: 500_000, CacheW: 500_000, CacheW1h: 200_000, CacheR: 2_000_000, Output: 100_000, Requests: 12},
	}, nil, now.AddDate(0, 0, -210)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ApplyUsageForDevice(ctx, dev1.ID, []protocol.UsageMinute{
		{Key: "claude:pm1", Agent: "", Model: "claude-opus-5-5", Minute: minNow, Input: 100_000, CacheW: 400_000, CacheW1h: 200_000, CacheR: 4_000_000, Output: 50_000, Requests: 20},
		{Key: "claude:pm1", Agent: "sub1", Model: "claude-opus-5-5", Minute: minNow, Input: 50_000, CacheW: 100_000, CacheW1h: 0, CacheR: 500_000, Output: 25_000, Requests: 5},
	}, []protocol.ColdStart{
		{Key: "claude:pm1", Agent: "", At: minNow*60000 - 1000, Model: "claude-opus-5-5", Tokens: 120_000, Cause: protocol.ColdIdle},
		{Key: "claude:pm1", Agent: "sub1", At: minNow*60000 - 500, Model: "claude-opus-5-5", Tokens: 40_000, Cause: protocol.ColdCompact},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ApplyUsageForDevice(ctx, dev2.ID, []protocol.UsageMinute{
		{Key: "codex:norole", Agent: "", Model: "gpt-6.1-sol", Minute: minNow, Input: 80_000, CacheW: 0, CacheR: 800_000, Output: 40_000, Requests: 8},
	}, nil, now); err != nil {
		t.Fatal(err)
	}

	// 1. range=90d 应按周分桶，且不含 210 天前记录
	out90, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "90d"}, GroupBy: "token_kind"})
	if err != nil {
		t.Fatalf("getUsage 90d 失败：%v", err)
	}
	if out90.Body.Trend.Granularity != "week" {
		t.Fatalf("90d 分桶粒度 = %q，期望 week", out90.Body.Trend.Granularity)
	}
	// 90d 范围内总请求 = 20 + 5 + 8 = 33；token_kind 4 项序列且不重复叠加请求数
	if out90.Body.Overview.Requests != 33 {
		t.Fatalf("90d 总请求 = %d，期望 33", out90.Body.Overview.Requests)
	}
	if len(out90.Body.Trend.Series) != 4 || out90.Body.Trend.Series[0].Key != "input" || out90.Body.Trend.Series[3].Key != "cache_read" {
		t.Fatalf("token_kind 趋势序列顺序不对：%+v", out90.Body.Trend.Series)
	}
	var bucketReqSum int
	var bucketTotalSum int64
	for _, b := range out90.Body.Trend.Buckets {
		bucketReqSum += b.Requests
		bucketTotalSum += b.TotalTokens
	}
	if bucketReqSum != 33 || bucketTotalSum != out90.Body.Overview.TotalTokens {
		t.Fatalf("token_kind 分桶汇总不对：reqs=%d(want 33) total=%d(want %d)", bucketReqSum, bucketTotalSum, out90.Body.Overview.TotalTokens)
	}
	// 8 维归因检查（含 device_harness / role / session）
	if len(out90.Body.Dimensions.DeviceHarness) != 2 || len(out90.Body.Dimensions.Role) != 2 || len(out90.Body.Dimensions.Session) != 2 {
		t.Fatalf("8 维归因条数不对：dh=%d role=%d sess=%d",
			len(out90.Body.Dimensions.DeviceHarness), len(out90.Body.Dimensions.Role), len(out90.Body.Dimensions.Session))
	}
	if len(out90.Body.Facets.Models) != 2 || len(out90.Body.Facets.Roles) != 2 {
		t.Fatalf("facets models/roles 不对：models=%+v roles=%+v", out90.Body.Facets.Models, out90.Body.Facets.Roles)
	}

	// 2. range=all 包含 210 天前记录，且自动按月分桶（granularity=month）
	outAll, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "all"}, GroupBy: "role"})
	if err != nil {
		t.Fatalf("getUsage all 失败：%v", err)
	}
	if outAll.Body.Trend.Granularity != "month" {
		t.Fatalf("all（>180天）分桶粒度 = %q，期望 month", outAll.Body.Trend.Granularity)
	}
	if outAll.Body.Overview.Requests != 45 {
		t.Fatalf("all 历史累计总请求 = %d，期望 45", outAll.Body.Overview.Requests)
	}

	// 3. scope=subagent 仅统计子任务（主会话冷启动不计入，胖上下文为空）
	outSub, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "7d", Scope: "subagent"}, GroupBy: "project"})
	if err != nil {
		t.Fatalf("getUsage subagent 失败：%v", err)
	}
	if outSub.Body.Overview.Requests != 5 || outSub.Body.Overview.ColdStarts != 1 || len(outSub.Body.Waste.FatSessions) != 0 {
		t.Fatalf("scope=subagent 统计不对：ov=%+v fat=%d", outSub.Body.Overview, len(outSub.Body.Waste.FatSessions))
	}

	// 4. role=__none__ & model 筛选联动
	outNoRole, err := h.getUsage(ctx, &usageIn{UsageFilterIn: UsageFilterIn{Range: "7d", Role: usageNoneKey, Model: "gpt-6.1-sol"}})
	if err != nil {
		t.Fatalf("getUsage role=__none__ 失败：%v", err)
	}
	if outNoRole.Body.Overview.Sessions != 1 || outNoRole.Body.Overview.Requests != 8 {
		t.Fatalf("role=__none__ + model 筛选不对：%+v", outNoRole.Body.Overview)
	}

	// 5. device_harness 与 role 下钻（含四项 Token 构成明细）
	dhKey := deviceHarnessKey(dev1.ID, "claude:claude-x")
	ddDH, err := h.getUsageDrilldown(ctx, &usageDrilldownIn{
		UsageFilterIn: UsageFilterIn{Range: "7d", Scope: "main"},
		Dim:           "device_harness",
		Key:           dhKey,
	})
	if err != nil {
		t.Fatalf("device_harness 下钻失败：%v", err)
	}
	if ddDH.Body.Label != "nexus-mini" || ddDH.Body.SubLabel != "Claude Code" || ddDH.Body.Profile != "claude-x" || ddDH.Body.Summary.Requests != 20 {
		t.Fatalf("device_harness 下钻结果不对：%+v", ddDH.Body)
	}
	if len(ddDH.Body.Models) != 1 || ddDH.Body.Models[0].InputTokens != 100_000 || ddDH.Body.Models[0].CacheWrite1hTokens != 200_000 {
		t.Fatalf("下钻模型四项明细不对：%+v", ddDH.Body.Models)
	}

	ddRole, err := h.getUsageDrilldown(ctx, &usageDrilldownIn{
		UsageFilterIn: UsageFilterIn{Range: "7d"},
		Dim:           "role",
		Key:           "pm",
	})
	if err != nil {
		t.Fatalf("role 下钻失败：%v", err)
	}
	if ddRole.Body.Label != "主调度" || ddRole.Body.Summary.Requests != 25 || len(ddRole.Body.Sessions) != 1 || ddRole.Body.Sessions[0].RoleLabel != "主调度" {
		t.Fatalf("role 下钻结果不对：%+v", ddRole.Body)
	}

	// 6. E2E HTTP 校验新参数真正被 Huma 绑定生效（range=all, group_by=token_kind, scope=main, dim=device_harness）
	if err := h.SetPassword(ctx, "test-pass-123"); err != nil {
		t.Fatal(err)
	}
	cookie, err := h.newWebSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h.Handler(nil))
	defer ts.Close()

	doJSON := func(path string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.AddCookie(&cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s 失败：%v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s HTTP %d", path, resp.StatusCode)
		}
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode %s 失败：%v", path, err)
		}
		return body
	}

	allBody := doJSON("/api/usage?range=all&group_by=token_kind&scope=main")
	if allBody["range"] != "all" {
		t.Fatalf("HTTP /api/usage range = %v，期望 all", allBody["range"])
	}
	allTrend := allBody["trend"].(map[string]any)
	if allTrend["granularity"] != "month" || allTrend["group_by"] != "token_kind" {
		t.Fatalf("HTTP /api/usage trend = %+v", allTrend)
	}
	allOv := allBody["overview"].(map[string]any)
	// scope=main 排除 5 次子任务请求：12 + 20 + 8 = 40
	if int(allOv["requests"].(float64)) != 40 {
		t.Fatalf("HTTP /api/usage?range=all&scope=main requests = %v，期望 40", allOv["requests"])
	}

	roleDD := doJSON("/api/usage/drilldown?range=90d&dim=role&key=pm")
	if roleDD["label"] != "主调度" {
		t.Fatalf("HTTP drilldown role label = %v", roleDD["label"])
	}
	dhDD := doJSON("/api/usage/drilldown?range=7d&scope=main&dim=device_harness&key=" + dhKey)
	dhSum := dhDD["summary"].(map[string]any)
	if int(dhSum["requests"].(float64)) != 20 {
		t.Fatalf("HTTP drilldown device_harness scope=main requests = %v，期望 20", dhSum["requests"])
	}
}
