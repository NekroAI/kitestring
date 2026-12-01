package hub

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 用量统计与多维聚合接口（R-422）：
//   - GET /api/usage：按时间范围与设备 / Harness（含配置目录 profile）/ 项目筛选，输出概览、趋势、五维归因与浪费诊断。
//   - GET /api/usage/drilldown：点击任意归因行，返回该维度下的汇总、模型拆解与高耗会话明细（含主会话 / 子任务拆分）。
// 口径：仅统计已接入纸鸢的会话与子任务；未定价模型不静默按 0 估算，明确标「未定价」并列出未定价 token 量。

const (
	usageNoneKey = "__none__"
)

// ---------- 请求与响应结构 ----------

type usageFilterIn struct {
	Range     string `query:"range" enum:"today,7d,30d,month,custom" default:"7d" doc:"时间范围：today 今日 / 7d 近 7 天 / 30d 近 30 天 / month 本月 / custom 自定义"`
	From      string `query:"from" doc:"自定义起点（YYYY-MM-DD 或 RFC3339），range=custom 时使用"`
	To        string `query:"to" doc:"自定义终点（YYYY-MM-DD 含当天，或 RFC3339），range=custom 时使用"`
	TzOffset  int    `query:"tz_offset" default:"0" doc:"浏览器时区相对 UTC 的偏移分钟数（如东八区为 480）"`
	DeviceID  string `query:"device_id" doc:"按设备 ID 筛选"`
	Harness   string `query:"harness" doc:"按 Harness 筛选（如 claude / claude:claude-x / codex / agy / dsh）"`
	ProjectID string `query:"project_id" doc:"按项目 ID 筛选（__none__ 表示未归属项目）"`
}

type usageIn struct {
	usageFilterIn
	GroupBy string `query:"group_by" enum:"device,harness,model" default:"harness" doc:"趋势图着色分组维度"`
}

type usageDrilldownIn struct {
	usageFilterIn
	Dim string `query:"dim" enum:"device,harness,model,project,req" required:"true" doc:"下钻维度"`
	Key string `query:"key" required:"true" doc:"维度条目键"`
}

type UsageFacetDevice struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

type UsageFacetHarness struct {
	Key     string `json:"key"`
	Tool    string `json:"tool"`
	Profile string `json:"profile,omitempty"`
	Label   string `json:"label"`
}

type UsageFacetProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type UsageFacets struct {
	Devices   []UsageFacetDevice  `json:"devices"`
	Harnesses []UsageFacetHarness `json:"harnesses"`
	Projects  []UsageFacetProject `json:"projects"`
}

type UsageOverview struct {
	TotalTokens         int64    `json:"total_tokens"`
	FreshTokens         int64    `json:"fresh_tokens"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheWriteTokens    int64    `json:"cache_write_tokens"`
	CacheWrite1hTokens  int64    `json:"cache_write_1h_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	MainFreshTokens     int64    `json:"main_fresh_tokens"`
	SubFreshTokens      int64    `json:"sub_fresh_tokens"`
	Requests            int      `json:"requests"`
	Sessions            int      `json:"sessions"`
	CacheHitRate        *float64 `json:"cache_hit_rate,omitempty"`
	EstimatedCost       *float64 `json:"estimated_cost,omitempty"`
	HasUnpriced         bool     `json:"has_unpriced"`
	UnpricedFreshTokens int64    `json:"unpriced_fresh_tokens"`
	UnpricedTotalTokens int64    `json:"unpriced_total_tokens"`
	UnpricedModels      []string `json:"unpriced_models"`
	ColdStarts          int      `json:"cold_starts"`
	ColdTokens          int64    `json:"cold_tokens"`
	ColdExtraCost       *float64 `json:"cold_extra_cost,omitempty"`
	TopColdCause        string   `json:"top_cold_cause,omitempty"`
}

type UsageTrendSeries struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Tool        string   `json:"tool,omitempty"`
	FreshTokens int64    `json:"fresh_tokens"`
	TotalTokens int64    `json:"total_tokens"`
	Requests    int      `json:"requests"`
	Cost        *float64 `json:"cost,omitempty"`
	HasUnpriced bool     `json:"has_unpriced"`
}

type UsageTrendSegment struct {
	Key         string   `json:"key"`
	FreshTokens int64    `json:"fresh_tokens"`
	TotalTokens int64    `json:"total_tokens"`
	Requests    int      `json:"requests"`
	Cost        *float64 `json:"cost,omitempty"`
}

type UsageTrendBucket struct {
	StartMs     int64               `json:"start_ms"`
	EndMs       int64               `json:"end_ms"`
	Label       string              `json:"label"`
	FreshTokens int64               `json:"fresh_tokens"`
	TotalTokens int64               `json:"total_tokens"`
	Requests    int                 `json:"requests"`
	Cost        *float64            `json:"cost,omitempty"`
	Segments    []UsageTrendSegment `json:"segments"`
}

type UsageTrend struct {
	Granularity string             `json:"granularity" enum:"hour,day,week"`
	GroupBy     string             `json:"group_by" enum:"device,harness,model"`
	Series      []UsageTrendSeries `json:"series"`
	Buckets     []UsageTrendBucket `json:"buckets"`
}

type UsageDimRow struct {
	Key                 string   `json:"key"`
	Label               string   `json:"label"`
	SubLabel            string   `json:"sub_label,omitempty"`
	Tool                string   `json:"tool,omitempty"`
	Profile             string   `json:"profile,omitempty"`
	Online              *bool    `json:"online,omitempty"`
	Priced              bool     `json:"priced"`
	HasUnpriced         bool     `json:"has_unpriced"`
	TotalTokens         int64    `json:"total_tokens"`
	FreshTokens         int64    `json:"fresh_tokens"`
	InputTokens         int64    `json:"input_tokens"`
	OutputTokens        int64    `json:"output_tokens"`
	CacheWriteTokens    int64    `json:"cache_write_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	MainFreshTokens     int64    `json:"main_fresh_tokens"`
	SubFreshTokens      int64    `json:"sub_fresh_tokens"`
	Requests            int      `json:"requests"`
	Sessions            int      `json:"sessions"`
	CacheHitRate        *float64 `json:"cache_hit_rate,omitempty"`
	EstimatedCost       *float64 `json:"estimated_cost,omitempty"`
	ColdStarts          int      `json:"cold_starts"`
	ColdTokens          int64    `json:"cold_tokens"`
}

type UsageDimensions struct {
	Device  []UsageDimRow `json:"device"`
	Harness []UsageDimRow `json:"harness"`
	Model   []UsageDimRow `json:"model"`
	Project []UsageDimRow `json:"project"`
	Req     []UsageDimRow `json:"req"`
}

type UsageColdCauseStat struct {
	Cause     string   `json:"cause"`
	Count     int      `json:"count"`
	Tokens    int64    `json:"tokens"`
	ExtraCost *float64 `json:"extra_cost,omitempty"`
}

type UsageColdSummary struct {
	TotalColds         int                  `json:"total_colds"`
	TotalTokens        int64                `json:"total_tokens"`
	EstimatedExtraCost *float64             `json:"estimated_extra_cost,omitempty"`
	TopCause           string               `json:"top_cause,omitempty"`
	ByCause            []UsageColdCauseStat `json:"by_cause"`
}

type UsageColdSession struct {
	SessionKey string   `json:"session_key"`
	Title      string   `json:"title"`
	DeviceID   string   `json:"device_id,omitempty"`
	DeviceName string   `json:"device_name,omitempty"`
	Harness    string   `json:"harness"`
	Tool       string   `json:"tool"`
	Profile    string   `json:"profile,omitempty"`
	Model      string   `json:"model,omitempty"`
	ReqCode    string   `json:"req_code,omitempty"`
	Colds      int      `json:"colds"`
	ColdTokens int64    `json:"cold_tokens"`
	TopCause   string   `json:"top_cause"`
	ExtraCost  *float64 `json:"extra_cost,omitempty"`
	Priced     bool     `json:"priced"`
}

type UsageFatSession struct {
	SessionKey    string   `json:"session_key"`
	Title         string   `json:"title"`
	DeviceID      string   `json:"device_id,omitempty"`
	DeviceName    string   `json:"device_name,omitempty"`
	Harness       string   `json:"harness"`
	Tool          string   `json:"tool"`
	Profile       string   `json:"profile,omitempty"`
	Model         string   `json:"model,omitempty"`
	ReqCode       string   `json:"req_code,omitempty"`
	AvgContext    int64    `json:"avg_context"`
	Requests      int      `json:"requests"`
	FreshTokens   int64    `json:"fresh_tokens"`
	CacheHitRate  *float64 `json:"cache_hit_rate,omitempty"`
	EstimatedCost *float64 `json:"estimated_cost,omitempty"`
	Priced        bool     `json:"priced"`
	Advice        string   `json:"advice,omitempty" enum:",compact,split"`
}

type UsageWaste struct {
	ColdSummary  UsageColdSummary   `json:"cold_summary"`
	ColdSessions []UsageColdSession `json:"cold_sessions"`
	FatSessions  []UsageFatSession  `json:"fat_sessions"`
}

type usageOut struct {
	Body struct {
		Range               string          `json:"range"`
		FromMs              int64           `json:"from_ms"`
		ToMs                int64           `json:"to_ms"`
		Currency            string          `json:"currency"`
		UnpricedModelsCount int             `json:"unpriced_models_count"`
		Facets              UsageFacets     `json:"facets"`
		Overview            UsageOverview   `json:"overview"`
		Trend               UsageTrend      `json:"trend"`
		Dimensions          UsageDimensions `json:"dimensions"`
		Waste               UsageWaste      `json:"waste"`
	}
}

type UsageModelBreakdown struct {
	Model         string   `json:"model"`
	FreshTokens   int64    `json:"fresh_tokens"`
	TotalTokens   int64    `json:"total_tokens"`
	EstimatedCost *float64 `json:"estimated_cost,omitempty"`
	Priced        bool     `json:"priced"`
}

type UsageSessionRow struct {
	SessionKey      string   `json:"session_key"`
	Title           string   `json:"title"`
	DeviceID        string   `json:"device_id,omitempty"`
	DeviceName      string   `json:"device_name,omitempty"`
	Harness         string   `json:"harness"`
	Tool            string   `json:"tool"`
	Profile         string   `json:"profile,omitempty"`
	ProjectID       string   `json:"project_id,omitempty"`
	ProjectName     string   `json:"project_name,omitempty"`
	ReqCode         string   `json:"req_code,omitempty"`
	Model           string   `json:"model,omitempty"`
	Models          []string `json:"models"`
	FreshTokens     int64    `json:"fresh_tokens"`
	TotalTokens     int64    `json:"total_tokens"`
	CacheReadTokens int64    `json:"cache_read_tokens"`
	MainFreshTokens int64    `json:"main_fresh_tokens"`
	SubFreshTokens  int64    `json:"sub_fresh_tokens"`
	SubagentCount   int      `json:"subagent_count"`
	Requests        int      `json:"requests"`
	CacheHitRate    *float64 `json:"cache_hit_rate,omitempty"`
	EstimatedCost   *float64 `json:"estimated_cost,omitempty"`
	Priced          bool     `json:"priced"`
	HasUnpriced     bool     `json:"has_unpriced"`
	ColdStarts      int      `json:"cold_starts"`
	ColdTokens      int64    `json:"cold_tokens"`
	LastActiveAt    string   `json:"last_active_at,omitempty"`
}

type usageDrilldownOut struct {
	Body struct {
		Dim      string                `json:"dim"`
		Key      string                `json:"key"`
		Label    string                `json:"label"`
		SubLabel string                `json:"sub_label,omitempty"`
		Tool     string                `json:"tool,omitempty"`
		Profile  string                `json:"profile,omitempty"`
		Currency string                `json:"currency"`
		FromMs   int64                 `json:"from_ms"`
		ToMs     int64                 `json:"to_ms"`
		Summary  UsageOverview         `json:"summary"`
		Models   []UsageModelBreakdown `json:"models"`
		Sessions []UsageSessionRow     `json:"sessions"`
	}
}

// ---------- 时间范围与分桶 ----------

type usageWindow struct {
	rangeName   string
	from        time.Time
	to          time.Time
	loc         *time.Location
	granularity string // hour | day | week
	buckets     []usageBucketSpec
}

type usageBucketSpec struct {
	start time.Time
	end   time.Time
	label string
}

func resolveUsageWindow(in usageFilterIn, now time.Time) (usageWindow, error) {
	tz := in.TzOffset
	if tz < -12*60 {
		tz = -12 * 60
	}
	if tz > 14*60 {
		tz = 14 * 60
	}
	loc := time.FixedZone("client", tz*60)
	localNow := now.In(loc)
	todayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc)
	tomorrowStart := todayStart.AddDate(0, 0, 1)

	r := in.Range
	if r == "" {
		r = "7d"
	}
	var from, to time.Time
	switch r {
	case "today":
		from, to = todayStart, tomorrowStart
	case "7d":
		from, to = todayStart.AddDate(0, 0, -6), tomorrowStart
	case "30d":
		from, to = todayStart.AddDate(0, 0, -29), tomorrowStart
	case "month":
		from = time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, loc)
		to = tomorrowStart
	case "custom":
		if strings.TrimSpace(in.From) == "" || strings.TrimSpace(in.To) == "" {
			return usageWindow{}, huma.Error400BadRequest("自定义范围需要填写起止日期")
		}
		var err error
		from, _, err = parseUsageBound(in.From, loc)
		if err != nil {
			return usageWindow{}, huma.Error400BadRequest("起始日期格式无效")
		}
		var toDateOnly bool
		to, toDateOnly, err = parseUsageBound(in.To, loc)
		if err != nil {
			return usageWindow{}, huma.Error400BadRequest("结束日期格式无效")
		}
		if toDateOnly {
			to = to.AddDate(0, 0, 1)
		}
		if !from.Before(to) {
			return usageWindow{}, huma.Error400BadRequest("起始时间需要早于结束时间")
		}
		if to.Sub(from) > 366*24*time.Hour {
			return usageWindow{}, huma.Error400BadRequest("自定义范围最长支持 366 天")
		}
	default:
		return usageWindow{}, huma.Error400BadRequest("不支持的时间范围")
	}

	span := to.Sub(from)
	var gran string
	var buckets []usageBucketSpec
	switch {
	case r == "today" || span <= 48*time.Hour:
		gran = "hour"
		step := 2 * time.Hour
		if span > 24*time.Hour {
			step = 4 * time.Hour
		}
		for cur := from; cur.Before(to); cur = cur.Add(step) {
			end := cur.Add(step)
			if end.After(to) {
				end = to
			}
			lbl := cur.Format("15:04")
			if span > 24*time.Hour {
				lbl = cur.Format("01/02 15:04")
			}
			buckets = append(buckets, usageBucketSpec{start: cur, end: end, label: lbl})
		}
	case span <= 45*24*time.Hour:
		gran = "day"
		for cur := from; cur.Before(to); cur = cur.AddDate(0, 0, 1) {
			end := cur.AddDate(0, 0, 1)
			if end.After(to) {
				end = to
			}
			lbl := cur.Format("01/02")
			if cur.Year() == todayStart.Year() && cur.Month() == todayStart.Month() && cur.Day() == todayStart.Day() {
				lbl = "今日"
			}
			buckets = append(buckets, usageBucketSpec{start: cur, end: end, label: lbl})
		}
	default:
		gran = "week"
		for cur := from; cur.Before(to); cur = cur.AddDate(0, 0, 7) {
			end := cur.AddDate(0, 0, 7)
			if end.After(to) {
				end = to
			}
			buckets = append(buckets, usageBucketSpec{start: cur, end: end, label: cur.Format("01/02")})
		}
	}

	return usageWindow{
		rangeName:   r,
		from:        from,
		to:          to,
		loc:         loc,
		granularity: gran,
		buckets:     buckets,
	}, nil
}

func parseUsageBound(raw string, loc *time.Location) (time.Time, bool, error) {
	s := strings.TrimSpace(raw)
	if len(s) == 10 {
		if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
			return t, true, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(loc), false, nil
	}
	return time.Time{}, false, fmt.Errorf("invalid date: %s", s)
}

func (w usageWindow) bucketIndex(atMs int64) int {
	t := time.UnixMilli(atMs)
	if len(w.buckets) == 0 {
		return -1
	}
	// 二分查找对应分桶
	lo, hi := 0, len(w.buckets)-1
	for lo <= hi {
		mid := (lo + hi) / 2
		b := w.buckets[mid]
		if t.Before(b.start) {
			hi = mid - 1
		} else if !t.Before(b.end) {
			lo = mid + 1
		} else {
			return mid
		}
	}
	return -1
}

// ---------- 维度与元数据解析 ----------

func harnessToolLabel(tool string) string {
	switch tool {
	case protocol.ToolClaude:
		return "Claude Code"
	case protocol.ToolCodex:
		return "Codex"
	case protocol.ToolAgy:
		return "Antigravity"
	case protocol.ToolDSH:
		return "DSH"
	default:
		if tool == "" {
			return "其他"
		}
		return tool
	}
}

func harnessInfo(tool, profile string) (key, label string) {
	if tool == "" {
		tool = "other"
	}
	base := harnessToolLabel(tool)
	if profile != "" {
		return tool + ":" + profile, base + " · " + profile
	}
	return tool, base
}

func toolFromSessionKey(key string) string {
	if i := strings.IndexByte(key, ':'); i > 0 {
		return key[:i]
	}
	return ""
}

type resolvedRowMeta struct {
	sessionKey   string
	sessionTitle string
	deviceID     string
	deviceName   string
	deviceOnline *bool
	tool         string
	profile      string
	harnessKey   string
	harnessLabel string
	projectID    string
	projectName  string
	reqCode      string
	reqTitle     string
}

func resolveSessionMeta(snap *store.UsageSnapshot, sessionKey, rowDeviceID string, atMs int64) resolvedRowMeta {
	s, ok := snap.Sessions[sessionKey]
	tool := s.Tool
	if tool == "" {
		tool = toolFromSessionKey(sessionKey)
	}
	hKey, hLabel := harnessInfo(tool, s.Profile)
	devID := rowDeviceID
	if devID == "" {
		devID = s.DeviceID
	}
	devName := devID
	var devOnline *bool
	if devID == "" {
		devID = usageNoneKey
		devName = "未知设备"
	} else if d, ok := snap.Devices[devID]; ok {
		devName = d.Name
		on := d.Online
		devOnline = &on
	}
	projID := s.ProjectID
	projName := s.ProjectName
	if projID == "" {
		projID = usageNoneKey
		projName = "未归属项目"
	} else if projName == "" {
		if p, ok := snap.Projects[projID]; ok {
			projName = p.Name
		} else {
			projName = projID
		}
	}
	title := s.Title
	if !ok || strings.TrimSpace(title) == "" {
		title = sessionKey
	}
	reqCode, reqTitle := pickReqForTime(snap.ReqLinks[sessionKey], atMs)
	return resolvedRowMeta{
		sessionKey:   sessionKey,
		sessionTitle: title,
		deviceID:     devID,
		deviceName:   devName,
		deviceOnline: devOnline,
		tool:         tool,
		profile:      s.Profile,
		harnessKey:   hKey,
		harnessLabel: hLabel,
		projectID:    projID,
		projectName:  projName,
		reqCode:      reqCode,
		reqTitle:     reqTitle,
	}
}

func pickReqForTime(links []store.UsageReqLink, atMs int64) (code, title string) {
	if len(links) == 0 {
		return usageNoneKey, "未关联需求"
	}
	if len(links) == 1 {
		return links[0].ReqCode, links[0].ReqTitle
	}
	chosen := links[0]
	for _, l := range links {
		if l.LinkedMs == 0 || l.LinkedMs <= atMs {
			chosen = l
		} else {
			break
		}
	}
	return chosen.ReqCode, chosen.ReqTitle
}

func latestReqCode(links []store.UsageReqLink) string {
	if len(links) == 0 {
		return ""
	}
	return links[len(links)-1].ReqCode
}

func matchesUsageFilter(m resolvedRowMeta, in usageFilterIn) bool {
	if in.DeviceID != "" && m.deviceID != in.DeviceID {
		return false
	}
	if in.Harness != "" && m.harnessKey != in.Harness {
		return false
	}
	if in.ProjectID != "" && m.projectID != in.ProjectID {
		return false
	}
	return true
}

func ptrFloat(v float64) *float64 {
	r := math.Round(v*10000) / 10000
	return &r
}

func calcHitRatePtr(in, cw, cr int64) *float64 {
	denom := in + cw + cr
	if denom <= 0 {
		return nil
	}
	r := float64(cr) / float64(denom)
	return &r
}

// ---------- 聚合计算 ----------

type dimAcc struct {
	row      UsageDimRow
	costSum  float64
	sessions map[string]bool
}

func (a *dimAcc) add(r store.UsageHourRow, priced bool, cost float64) {
	fresh := r.In + r.CW + r.Out
	total := fresh + r.CR
	a.row.FreshTokens += fresh
	a.row.TotalTokens += total
	a.row.InputTokens += r.In
	a.row.OutputTokens += r.Out
	a.row.CacheWriteTokens += r.CW
	a.row.CacheReadTokens += r.CR
	if r.AgentID == "" {
		a.row.MainFreshTokens += fresh
	} else {
		a.row.SubFreshTokens += fresh
	}
	a.row.Requests += r.N
	a.sessions[r.SessionKey] = true
	if priced {
		a.costSum += cost
		a.row.Priced = true
	} else if total > 0 {
		a.row.HasUnpriced = true
	}
}

func (a *dimAcc) finish() UsageDimRow {
	out := a.row
	out.Sessions = len(a.sessions)
	out.CacheHitRate = calcHitRatePtr(out.InputTokens, out.CacheWriteTokens, out.CacheReadTokens)
	if out.Priced {
		out.EstimatedCost = ptrFloat(a.costSum)
	}
	return out
}

func sortDimRows(m map[string]*dimAcc) []UsageDimRow {
	out := make([]UsageDimRow, 0, len(m))
	for _, a := range m {
		out = append(out, a.finish())
	}
	sort.Slice(out, func(i, j int) bool {
		ci, cj := -1.0, -1.0
		if out[i].EstimatedCost != nil {
			ci = *out[i].EstimatedCost
		}
		if out[j].EstimatedCost != nil {
			cj = *out[j].EstimatedCost
		}
		if ci != cj {
			return ci > cj
		}
		if out[i].FreshTokens != out[j].FreshTokens {
			return out[i].FreshTokens > out[j].FreshTokens
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// ---------- GET /api/usage ----------

func (h *Hub) getUsage(ctx context.Context, in *usageIn) (*usageOut, error) {
	now := time.Now()
	win, err := resolveUsageWindow(in.usageFilterIn, now)
	if err != nil {
		return nil, err
	}
	snap, err := h.store.UsageData(ctx, win.from.Unix()/60, (win.to.Unix()+59)/60)
	if err != nil {
		return nil, err
	}
	resolver, tp, err := h.buildPriceResolver(ctx)
	if err != nil {
		return nil, err
	}
	allModels, err := h.store.AllUsageModels(ctx)
	if err != nil {
		return nil, err
	}
	resolvedAll := h.resolvedPricesList(ctx, allModels, tp, resolver)
	unpricedAllCount := 0
	for _, rp := range resolvedAll {
		if rp.Source == PriceSourceUnpriced {
			unpricedAllCount++
		}
	}

	groupBy := in.GroupBy
	if groupBy == "" {
		groupBy = "harness"
	}

	// 构建筛选器候选项（基于当前时间窗 + 已登记设备/项目）
	facetDevMap := map[string]UsageFacetDevice{}
	for _, d := range snap.Devices {
		if !d.Revoked {
			facetDevMap[d.ID] = UsageFacetDevice{ID: d.ID, Name: d.Name, Online: d.Online}
		}
	}
	facetHarnessMap := map[string]UsageFacetHarness{}
	facetProjMap := map[string]UsageFacetProject{}
	for _, p := range snap.Projects {
		facetProjMap[p.ID] = UsageFacetProject{ID: p.ID, Name: p.Name}
	}

	// 聚合容器
	ov := UsageOverview{UnpricedModels: []string{}}
	ovSessions := map[string]bool{}
	ovUnpricedModels := map[string]bool{}
	var ovCost float64
	var ovAnyPriced bool

	dimDev := map[string]*dimAcc{}
	dimHar := map[string]*dimAcc{}
	dimMod := map[string]*dimAcc{}
	dimPro := map[string]*dimAcc{}
	dimReq := map[string]*dimAcc{}

	getAcc := func(m map[string]*dimAcc, key string, init func() UsageDimRow) *dimAcc {
		if a, ok := m[key]; ok {
			return a
		}
		a := &dimAcc{row: init(), sessions: map[string]bool{}}
		m[key] = a
		return a
	}

	// 趋势分桶容器
	type segAcc struct {
		fresh   int64
		total   int64
		reqs    int
		cost    float64
		priced  bool
		unprice bool
	}
	type seriesMeta struct {
		label string
		tool  string
		acc   segAcc
	}
	seriesMap := map[string]*seriesMeta{}
	bucketSegs := make([]map[string]*segAcc, len(win.buckets))
	for i := range bucketSegs {
		bucketSegs[i] = map[string]*segAcc{}
	}

	// 胖上下文会话累计（仅主会话 agent_id == ""）
	type fatAcc struct {
		meta         resolvedRowMeta
		mainInputAll int64 // inp + cw + cr
		mainN        int
		fresh        int64
		in           int64
		cw           int64
		cr           int64
		cost         float64
		priced       bool
		modelTok     map[string]int64
	}
	fatMap := map[string]*fatAcc{}

	for _, r := range snap.Hours {
		atMs := r.Minute * 60000
		meta := resolveSessionMeta(snap, r.SessionKey, r.DeviceID, atMs+3600000)

		// 收集筛选器候选项（不受当前筛选条件限制，确保下拉可选全部项）
		if meta.deviceID != usageNoneKey {
			if _, ok := facetDevMap[meta.deviceID]; !ok {
				on := meta.deviceOnline != nil && *meta.deviceOnline
				facetDevMap[meta.deviceID] = UsageFacetDevice{ID: meta.deviceID, Name: meta.deviceName, Online: on}
			}
		}
		if _, ok := facetHarnessMap[meta.harnessKey]; !ok {
			facetHarnessMap[meta.harnessKey] = UsageFacetHarness{Key: meta.harnessKey, Tool: meta.tool, Profile: meta.profile, Label: meta.harnessLabel}
		}
		if meta.projectID != usageNoneKey {
			if _, ok := facetProjMap[meta.projectID]; !ok {
				facetProjMap[meta.projectID] = UsageFacetProject{ID: meta.projectID, Name: meta.projectName}
			}
		}

		if !matchesUsageFilter(meta, in.usageFilterIn) {
			continue
		}

		modelKey := strings.TrimSpace(r.Model)
		if modelKey == "" {
			modelKey = "unknown"
		}
		price, priced := resolver.PriceOf(modelKey)
		var cost float64
		if priced {
			cost = calcTokenCost(r.In, r.CW, r.CW1h, r.CR, r.Out, price)
		}

		fresh := r.In + r.CW + r.Out
		total := fresh + r.CR

		// 概览累计
		ov.FreshTokens += fresh
		ov.TotalTokens += total
		ov.InputTokens += r.In
		ov.OutputTokens += r.Out
		ov.CacheWriteTokens += r.CW
		ov.CacheWrite1hTokens += r.CW1h
		ov.CacheReadTokens += r.CR
		if r.AgentID == "" {
			ov.MainFreshTokens += fresh
		} else {
			ov.SubFreshTokens += fresh
		}
		ov.Requests += r.N
		ovSessions[r.SessionKey] = true
		if priced {
			ovCost += cost
			ovAnyPriced = true
		} else if total > 0 {
			ov.HasUnpriced = true
			ov.UnpricedFreshTokens += fresh
			ov.UnpricedTotalTokens += total
			ovUnpricedModels[modelKey] = true
		}

		// 五维归因
		getAcc(dimDev, meta.deviceID, func() UsageDimRow {
			return UsageDimRow{Key: meta.deviceID, Label: meta.deviceName, Online: meta.deviceOnline}
		}).add(r, priced, cost)

		getAcc(dimHar, meta.harnessKey, func() UsageDimRow {
			return UsageDimRow{Key: meta.harnessKey, Label: harnessToolLabel(meta.tool), Tool: meta.tool, Profile: meta.profile}
		}).add(r, priced, cost)

		getAcc(dimMod, modelKey, func() UsageDimRow {
			return UsageDimRow{Key: modelKey, Label: modelKey}
		}).add(r, priced, cost)

		getAcc(dimPro, meta.projectID, func() UsageDimRow {
			return UsageDimRow{Key: meta.projectID, Label: meta.projectName}
		}).add(r, priced, cost)

		getAcc(dimReq, meta.reqCode, func() UsageDimRow {
			sub := ""
			if meta.reqCode != usageNoneKey {
				sub = meta.reqCode
			}
			return UsageDimRow{Key: meta.reqCode, Label: meta.reqTitle, SubLabel: sub}
		}).add(r, priced, cost)

		// 趋势图分桶
		var gKey, gLabel, gTool string
		switch groupBy {
		case "device":
			gKey, gLabel = meta.deviceID, meta.deviceName
		case "model":
			gKey, gLabel = modelKey, modelKey
		default:
			gKey, gLabel, gTool = meta.harnessKey, meta.harnessLabel, meta.tool
		}
		sm := seriesMap[gKey]
		if sm == nil {
			sm = &seriesMeta{label: gLabel, tool: gTool}
			seriesMap[gKey] = sm
		}
		sm.acc.fresh += fresh
		sm.acc.total += total
		sm.acc.reqs += r.N
		if priced {
			sm.acc.cost += cost
			sm.acc.priced = true
		} else if total > 0 {
			sm.acc.unprice = true
		}
		if bi := win.bucketIndex(atMs); bi >= 0 {
			seg := bucketSegs[bi][gKey]
			if seg == nil {
				seg = &segAcc{}
				bucketSegs[bi][gKey] = seg
			}
			seg.fresh += fresh
			seg.total += total
			seg.reqs += r.N
			if priced {
				seg.cost += cost
				seg.priced = true
			} else if total > 0 {
				seg.unprice = true
			}
		}

		// 胖上下文统计（主会话）
		fa := fatMap[r.SessionKey]
		if fa == nil {
			fa = &fatAcc{meta: meta, modelTok: map[string]int64{}}
			fatMap[r.SessionKey] = fa
		}
		fa.fresh += fresh
		fa.in += r.In
		fa.cw += r.CW
		fa.cr += r.CR
		if priced {
			fa.cost += cost
			fa.priced = true
		}
		fa.modelTok[modelKey] += fresh
		if r.AgentID == "" && r.N > 0 {
			fa.mainInputAll += r.In + r.CW + r.CR
			fa.mainN += r.N
		}
	}

	// 冷启动诊断（过滤掉 start，仅统计真正的缓存未命中重建：idle / compact / model / other）
	type causeAcc struct {
		count  int
		tokens int64
		cost   float64
		priced bool
	}
	type coldSessAcc struct {
		meta     resolvedRowMeta
		colds    int
		tokens   int64
		cost     float64
		priced   bool
		causes   map[string]int64
		modelTok map[string]int64
	}
	coldCauses := map[string]*causeAcc{}
	coldSessMap := map[string]*coldSessAcc{}
	var totalColdExtra float64
	var anyColdPriced bool

	for _, c := range snap.Colds {
		if c.Cause == protocol.ColdFirst {
			continue
		}
		meta := resolveSessionMeta(snap, c.SessionKey, c.DeviceID, c.At)
		if !matchesUsageFilter(meta, in.usageFilterIn) {
			continue
		}
		cause := c.Cause
		if cause == "" {
			cause = protocol.ColdOther
		}
		price, priced := resolver.PriceOf(c.Model)
		var extra float64
		if priced {
			extra = calcColdExtraCost(c.Tokens, price)
		}
		ov.ColdStarts++
		ov.ColdTokens += c.Tokens
		if priced {
			totalColdExtra += extra
			anyColdPriced = true
		}

		// 回填五维归因里的冷启动次数
		if a, ok := dimDev[meta.deviceID]; ok {
			a.row.ColdStarts++
			a.row.ColdTokens += c.Tokens
		}
		if a, ok := dimHar[meta.harnessKey]; ok {
			a.row.ColdStarts++
			a.row.ColdTokens += c.Tokens
		}
		modelKey := strings.TrimSpace(c.Model)
		if modelKey == "" {
			modelKey = "unknown"
		}
		if a, ok := dimMod[modelKey]; ok {
			a.row.ColdStarts++
			a.row.ColdTokens += c.Tokens
		}
		if a, ok := dimPro[meta.projectID]; ok {
			a.row.ColdStarts++
			a.row.ColdTokens += c.Tokens
		}
		if a, ok := dimReq[meta.reqCode]; ok {
			a.row.ColdStarts++
			a.row.ColdTokens += c.Tokens
		}

		ca := coldCauses[cause]
		if ca == nil {
			ca = &causeAcc{}
			coldCauses[cause] = ca
		}
		ca.count++
		ca.tokens += c.Tokens
		if priced {
			ca.cost += extra
			ca.priced = true
		}

		cs := coldSessMap[c.SessionKey]
		if cs == nil {
			cs = &coldSessAcc{meta: meta, causes: map[string]int64{}, modelTok: map[string]int64{}}
			coldSessMap[c.SessionKey] = cs
		}
		cs.colds++
		cs.tokens += c.Tokens
		cs.causes[cause] += c.Tokens
		if modelKey != "unknown" {
			cs.modelTok[modelKey] += c.Tokens
		}
		if priced {
			cs.cost += extra
			cs.priced = true
		}
	}

	// 完成概览
	ov.Sessions = len(ovSessions)
	ov.CacheHitRate = calcHitRatePtr(ov.InputTokens, ov.CacheWriteTokens, ov.CacheReadTokens)
	if ovAnyPriced {
		ov.EstimatedCost = ptrFloat(ovCost)
	}
	if anyColdPriced {
		ov.ColdExtraCost = ptrFloat(totalColdExtra)
	}
	for m := range ovUnpricedModels {
		ov.UnpricedModels = append(ov.UnpricedModels, m)
	}
	sort.Strings(ov.UnpricedModels)

	// 完成冷启动归因汇总
	byCause := make([]UsageColdCauseStat, 0, len(coldCauses))
	for cause, ca := range coldCauses {
		st := UsageColdCauseStat{Cause: cause, Count: ca.count, Tokens: ca.tokens}
		if ca.priced {
			st.ExtraCost = ptrFloat(ca.cost)
		}
		byCause = append(byCause, st)
	}
	sort.Slice(byCause, func(i, j int) bool {
		if byCause[i].Tokens != byCause[j].Tokens {
			return byCause[i].Tokens > byCause[j].Tokens
		}
		return byCause[i].Count > byCause[j].Count
	})
	if len(byCause) > 0 {
		ov.TopColdCause = byCause[0].Cause
	}

	coldSessions := make([]UsageColdSession, 0, len(coldSessMap))
	for _, cs := range coldSessMap {
		topCause := protocol.ColdOther
		var maxTok int64 = -1
		for c, tok := range cs.causes {
			if tok > maxTok {
				maxTok = tok
				topCause = c
			}
		}
		row := UsageColdSession{
			SessionKey: cs.meta.sessionKey,
			Title:      cs.meta.sessionTitle,
			DeviceID:   zeroNone(cs.meta.deviceID),
			DeviceName: cs.meta.deviceName,
			Harness:    cs.meta.harnessLabel,
			Tool:       cs.meta.tool,
			Profile:    cs.meta.profile,
			Model:      topMapKey(cs.modelTok),
			ReqCode:    latestReqCode(snap.ReqLinks[cs.meta.sessionKey]),
			Colds:      cs.colds,
			ColdTokens: cs.tokens,
			TopCause:   topCause,
			Priced:     cs.priced,
		}
		if cs.priced {
			row.ExtraCost = ptrFloat(cs.cost)
		}
		coldSessions = append(coldSessions, row)
	}
	sort.Slice(coldSessions, func(i, j int) bool {
		ci, cj := -1.0, -1.0
		if coldSessions[i].ExtraCost != nil {
			ci = *coldSessions[i].ExtraCost
		}
		if coldSessions[j].ExtraCost != nil {
			cj = *coldSessions[j].ExtraCost
		}
		if ci != cj {
			return ci > cj
		}
		return coldSessions[i].ColdTokens > coldSessions[j].ColdTokens
	})
	if len(coldSessions) > 10 {
		coldSessions = coldSessions[:10]
	}

	// 完成胖上下文会话榜
	fatSessions := make([]UsageFatSession, 0, len(fatMap))
	for _, fa := range fatMap {
		if fa.mainN <= 0 {
			continue
		}
		avgCtx := fa.mainInputAll / int64(fa.mainN)
		advice := ""
		if avgCtx >= 145000 {
			advice = "split"
		} else if avgCtx >= 80000 || fa.mainN >= 40 {
			advice = "compact"
		}
		row := UsageFatSession{
			SessionKey:   fa.meta.sessionKey,
			Title:        fa.meta.sessionTitle,
			DeviceID:     zeroNone(fa.meta.deviceID),
			DeviceName:   fa.meta.deviceName,
			Harness:      fa.meta.harnessLabel,
			Tool:         fa.meta.tool,
			Profile:      fa.meta.profile,
			Model:        topMapKey(fa.modelTok),
			ReqCode:      latestReqCode(snap.ReqLinks[fa.meta.sessionKey]),
			AvgContext:   avgCtx,
			Requests:     fa.mainN,
			FreshTokens:  fa.fresh,
			CacheHitRate: calcHitRatePtr(fa.in, fa.cw, fa.cr),
			Priced:       fa.priced,
			Advice:       advice,
		}
		if fa.priced {
			row.EstimatedCost = ptrFloat(fa.cost)
		}
		fatSessions = append(fatSessions, row)
	}
	sort.Slice(fatSessions, func(i, j int) bool {
		si := fatSessions[i].AvgContext * int64(fatSessions[i].Requests)
		sj := fatSessions[j].AvgContext * int64(fatSessions[j].Requests)
		if si != sj {
			return si > sj
		}
		return fatSessions[i].FreshTokens > fatSessions[j].FreshTokens
	})
	if len(fatSessions) > 10 {
		fatSessions = fatSessions[:10]
	}

	// 完成趋势序列与分桶
	series := make([]UsageTrendSeries, 0, len(seriesMap))
	for k, sm := range seriesMap {
		s := UsageTrendSeries{
			Key:         k,
			Label:       sm.label,
			Tool:        sm.tool,
			FreshTokens: sm.acc.fresh,
			TotalTokens: sm.acc.total,
			Requests:    sm.acc.reqs,
			HasUnpriced: sm.acc.unprice,
		}
		if sm.acc.priced {
			s.Cost = ptrFloat(sm.acc.cost)
		}
		series = append(series, s)
	}
	sort.Slice(series, func(i, j int) bool {
		ci, cj := -1.0, -1.0
		if series[i].Cost != nil {
			ci = *series[i].Cost
		}
		if series[j].Cost != nil {
			cj = *series[j].Cost
		}
		if ci != cj {
			return ci > cj
		}
		if series[i].FreshTokens != series[j].FreshTokens {
			return series[i].FreshTokens > series[j].FreshTokens
		}
		return series[i].Key < series[j].Key
	})

	buckets := make([]UsageTrendBucket, len(win.buckets))
	for i, spec := range win.buckets {
		b := UsageTrendBucket{
			StartMs:  spec.start.UnixMilli(),
			EndMs:    spec.end.UnixMilli(),
			Label:    spec.label,
			Segments: []UsageTrendSegment{},
		}
		var bCost float64
		var bPriced bool
		for _, s := range series {
			seg, ok := bucketSegs[i][s.Key]
			if !ok {
				continue
			}
			ts := UsageTrendSegment{
				Key:         s.Key,
				FreshTokens: seg.fresh,
				TotalTokens: seg.total,
				Requests:    seg.reqs,
			}
			if seg.priced {
				ts.Cost = ptrFloat(seg.cost)
				bCost += seg.cost
				bPriced = true
			}
			b.FreshTokens += seg.fresh
			b.TotalTokens += seg.total
			b.Requests += seg.reqs
			b.Segments = append(b.Segments, ts)
		}
		if bPriced {
			b.Cost = ptrFloat(bCost)
		}
		buckets[i] = b
	}

	// 整理 Facets 排序
	facets := UsageFacets{
		Devices:   make([]UsageFacetDevice, 0, len(facetDevMap)),
		Harnesses: make([]UsageFacetHarness, 0, len(facetHarnessMap)),
		Projects:  make([]UsageFacetProject, 0, len(facetProjMap)),
	}
	for _, d := range facetDevMap {
		facets.Devices = append(facets.Devices, d)
	}
	sort.Slice(facets.Devices, func(i, j int) bool {
		if facets.Devices[i].Online != facets.Devices[j].Online {
			return facets.Devices[i].Online
		}
		return facets.Devices[i].Name < facets.Devices[j].Name
	})
	for _, hr := range facetHarnessMap {
		facets.Harnesses = append(facets.Harnesses, hr)
	}
	sort.Slice(facets.Harnesses, func(i, j int) bool { return facets.Harnesses[i].Label < facets.Harnesses[j].Label })
	for _, p := range facetProjMap {
		facets.Projects = append(facets.Projects, p)
	}
	sort.Slice(facets.Projects, func(i, j int) bool { return facets.Projects[i].Name < facets.Projects[j].Name })

	out := &usageOut{}
	out.Body.Range = win.rangeName
	out.Body.FromMs = win.from.UnixMilli()
	out.Body.ToMs = win.to.UnixMilli()
	out.Body.Currency = resolver.Currency()
	out.Body.UnpricedModelsCount = unpricedAllCount
	out.Body.Facets = facets
	out.Body.Overview = ov
	out.Body.Trend = UsageTrend{
		Granularity: win.granularity,
		GroupBy:     groupBy,
		Series:      series,
		Buckets:     buckets,
	}
	out.Body.Dimensions = UsageDimensions{
		Device:  sortDimRows(dimDev),
		Harness: sortDimRows(dimHar),
		Model:   sortDimRows(dimMod),
		Project: sortDimRows(dimPro),
		Req:     sortDimRows(dimReq),
	}
	out.Body.Waste = UsageWaste{
		ColdSummary: UsageColdSummary{
			TotalColds:         ov.ColdStarts,
			TotalTokens:        ov.ColdTokens,
			EstimatedExtraCost: ov.ColdExtraCost,
			TopCause:           ov.TopColdCause,
			ByCause:            byCause,
		},
		ColdSessions: coldSessions,
		FatSessions:  fatSessions,
	}
	return out, nil
}

// ---------- GET /api/usage/drilldown ----------

func (h *Hub) getUsageDrilldown(ctx context.Context, in *usageDrilldownIn) (*usageDrilldownOut, error) {
	now := time.Now()
	win, err := resolveUsageWindow(in.usageFilterIn, now)
	if err != nil {
		return nil, err
	}
	snap, err := h.store.UsageData(ctx, win.from.Unix()/60, (win.to.Unix()+59)/60)
	if err != nil {
		return nil, err
	}
	resolver, _, err := h.buildPriceResolver(ctx)
	if err != nil {
		return nil, err
	}

	matchesDim := func(m resolvedRowMeta, modelKey string) bool {
		switch in.Dim {
		case "device":
			return m.deviceID == in.Key
		case "harness":
			return m.harnessKey == in.Key
		case "model":
			return modelKey == in.Key
		case "project":
			return m.projectID == in.Key
		case "req":
			return m.reqCode == in.Key
		default:
			return false
		}
	}

	var label, subLabel, tool, profile string
	setHeader := func(m resolvedRowMeta, modelKey string) {
		if label != "" {
			return
		}
		switch in.Dim {
		case "device":
			label = m.deviceName
		case "harness":
			label = harnessToolLabel(m.tool)
			tool = m.tool
			profile = m.profile
		case "model":
			label = modelKey
		case "project":
			label = m.projectName
		case "req":
			label = m.reqTitle
			if m.reqCode != usageNoneKey {
				subLabel = m.reqCode
			}
		}
	}

	summary := UsageOverview{UnpricedModels: []string{}}
	var sumCost float64
	var sumPriced bool
	unpricedModels := map[string]bool{}

	type modAcc struct {
		fresh  int64
		total  int64
		cost   float64
		priced bool
	}
	modMap := map[string]*modAcc{}

	type sessAcc struct {
		meta      resolvedRowMeta
		fresh     int64
		total     int64
		in        int64
		cw        int64
		cr        int64
		mainFresh int64
		subFresh  int64
		subAgents map[string]bool
		reqs      int
		cost      float64
		priced    bool
		unpriced  bool
		colds     int
		coldTok   int64
		modelTok  map[string]int64
		lastAt    time.Time
	}
	sessMap := map[string]*sessAcc{}

	for _, r := range snap.Hours {
		atMs := r.Minute * 60000
		meta := resolveSessionMeta(snap, r.SessionKey, r.DeviceID, atMs+3600000)
		if !matchesUsageFilter(meta, in.usageFilterIn) {
			continue
		}
		modelKey := strings.TrimSpace(r.Model)
		if modelKey == "" {
			modelKey = "unknown"
		}
		if !matchesDim(meta, modelKey) {
			continue
		}
		setHeader(meta, modelKey)

		price, priced := resolver.PriceOf(modelKey)
		var cost float64
		if priced {
			cost = calcTokenCost(r.In, r.CW, r.CW1h, r.CR, r.Out, price)
		}
		fresh := r.In + r.CW + r.Out
		total := fresh + r.CR

		summary.FreshTokens += fresh
		summary.TotalTokens += total
		summary.InputTokens += r.In
		summary.OutputTokens += r.Out
		summary.CacheWriteTokens += r.CW
		summary.CacheWrite1hTokens += r.CW1h
		summary.CacheReadTokens += r.CR
		if r.AgentID == "" {
			summary.MainFreshTokens += fresh
		} else {
			summary.SubFreshTokens += fresh
		}
		summary.Requests += r.N
		if priced {
			sumCost += cost
			sumPriced = true
		} else if total > 0 {
			summary.HasUnpriced = true
			summary.UnpricedFreshTokens += fresh
			summary.UnpricedTotalTokens += total
			unpricedModels[modelKey] = true
		}

		ma := modMap[modelKey]
		if ma == nil {
			ma = &modAcc{}
			modMap[modelKey] = ma
		}
		ma.fresh += fresh
		ma.total += total
		if priced {
			ma.cost += cost
			ma.priced = true
		}

		sa := sessMap[r.SessionKey]
		if sa == nil {
			var lastAt time.Time
			if s, ok := snap.Sessions[r.SessionKey]; ok {
				lastAt = s.LastActiveAt
			}
			sa = &sessAcc{meta: meta, subAgents: map[string]bool{}, modelTok: map[string]int64{}, lastAt: lastAt}
			sessMap[r.SessionKey] = sa
		}
		sa.fresh += fresh
		sa.total += total
		sa.in += r.In
		sa.cw += r.CW
		sa.cr += r.CR
		if r.AgentID == "" {
			sa.mainFresh += fresh
		} else {
			sa.subFresh += fresh
			sa.subAgents[r.AgentID] = true
		}
		sa.reqs += r.N
		sa.modelTok[modelKey] += fresh
		if priced {
			sa.cost += cost
			sa.priced = true
		} else if total > 0 {
			sa.unpriced = true
		}
	}

	for _, c := range snap.Colds {
		if c.Cause == protocol.ColdFirst {
			continue
		}
		meta := resolveSessionMeta(snap, c.SessionKey, c.DeviceID, c.At)
		if !matchesUsageFilter(meta, in.usageFilterIn) {
			continue
		}
		modelKey := strings.TrimSpace(c.Model)
		if modelKey == "" {
			modelKey = "unknown"
		}
		if !matchesDim(meta, modelKey) {
			continue
		}
		summary.ColdStarts++
		summary.ColdTokens += c.Tokens
		if sa, ok := sessMap[c.SessionKey]; ok {
			sa.colds++
			sa.coldTok += c.Tokens
		}
	}

	if label == "" {
		label = fallbackDimLabel(snap, in.Dim, in.Key)
		if in.Dim == "req" && in.Key != usageNoneKey {
			subLabel = in.Key
		}
	}

	summary.Sessions = len(sessMap)
	summary.CacheHitRate = calcHitRatePtr(summary.InputTokens, summary.CacheWriteTokens, summary.CacheReadTokens)
	if sumPriced {
		summary.EstimatedCost = ptrFloat(sumCost)
	}
	for m := range unpricedModels {
		summary.UnpricedModels = append(summary.UnpricedModels, m)
	}
	sort.Strings(summary.UnpricedModels)

	models := make([]UsageModelBreakdown, 0, len(modMap))
	for m, ma := range modMap {
		b := UsageModelBreakdown{Model: m, FreshTokens: ma.fresh, TotalTokens: ma.total, Priced: ma.priced}
		if ma.priced {
			b.EstimatedCost = ptrFloat(ma.cost)
		}
		models = append(models, b)
	}
	sort.Slice(models, func(i, j int) bool {
		ci, cj := -1.0, -1.0
		if models[i].EstimatedCost != nil {
			ci = *models[i].EstimatedCost
		}
		if models[j].EstimatedCost != nil {
			cj = *models[j].EstimatedCost
		}
		if ci != cj {
			return ci > cj
		}
		return models[i].FreshTokens > models[j].FreshTokens
	})

	sessions := make([]UsageSessionRow, 0, len(sessMap))
	for _, sa := range sessMap {
		ms := make([]string, 0, len(sa.modelTok))
		for m := range sa.modelTok {
			ms = append(ms, m)
		}
		sort.Slice(ms, func(i, j int) bool { return sa.modelTok[ms[i]] > sa.modelTok[ms[j]] })
		primaryModel := ""
		if len(ms) > 0 {
			primaryModel = ms[0]
		}
		row := UsageSessionRow{
			SessionKey:      sa.meta.sessionKey,
			Title:           sa.meta.sessionTitle,
			DeviceID:        zeroNone(sa.meta.deviceID),
			DeviceName:      sa.meta.deviceName,
			Harness:         sa.meta.harnessLabel,
			Tool:            sa.meta.tool,
			Profile:         sa.meta.profile,
			ProjectID:       zeroNone(sa.meta.projectID),
			ProjectName:     sa.meta.projectName,
			ReqCode:         latestReqCode(snap.ReqLinks[sa.meta.sessionKey]),
			Model:           primaryModel,
			Models:          ms,
			FreshTokens:     sa.fresh,
			TotalTokens:     sa.total,
			CacheReadTokens: sa.cr,
			MainFreshTokens: sa.mainFresh,
			SubFreshTokens:  sa.subFresh,
			SubagentCount:   len(sa.subAgents),
			Requests:        sa.reqs,
			CacheHitRate:    calcHitRatePtr(sa.in, sa.cw, sa.cr),
			Priced:          sa.priced,
			HasUnpriced:     sa.unpriced,
			ColdStarts:      sa.colds,
			ColdTokens:      sa.coldTok,
		}
		if sa.priced {
			row.EstimatedCost = ptrFloat(sa.cost)
		}
		if !sa.lastAt.IsZero() {
			row.LastActiveAt = sa.lastAt.UTC().Format(time.RFC3339)
		}
		sessions = append(sessions, row)
	}
	sort.Slice(sessions, func(i, j int) bool {
		ci, cj := -1.0, -1.0
		if sessions[i].EstimatedCost != nil {
			ci = *sessions[i].EstimatedCost
		}
		if sessions[j].EstimatedCost != nil {
			cj = *sessions[j].EstimatedCost
		}
		if ci != cj {
			return ci > cj
		}
		return sessions[i].FreshTokens > sessions[j].FreshTokens
	})
	if len(sessions) > 50 {
		sessions = sessions[:50]
	}

	out := &usageDrilldownOut{}
	out.Body.Dim = in.Dim
	out.Body.Key = in.Key
	out.Body.Label = label
	out.Body.SubLabel = subLabel
	out.Body.Tool = tool
	out.Body.Profile = profile
	out.Body.Currency = resolver.Currency()
	out.Body.FromMs = win.from.UnixMilli()
	out.Body.ToMs = win.to.UnixMilli()
	out.Body.Summary = summary
	out.Body.Models = models
	out.Body.Sessions = sessions
	return out, nil
}

func zeroNone(k string) string {
	if k == usageNoneKey {
		return ""
	}
	return k
}

func topMapKey(m map[string]int64) string {
	best := ""
	var bestV int64 = -1
	for k, v := range m {
		if v > bestV || (v == bestV && k < best) {
			best = k
			bestV = v
		}
	}
	return best
}

func fallbackDimLabel(snap *store.UsageSnapshot, dim, key string) string {
	switch dim {
	case "device":
		if key == usageNoneKey {
			return "未知设备"
		}
		if d, ok := snap.Devices[key]; ok {
			return d.Name
		}
	case "project":
		if key == usageNoneKey {
			return "未归属项目"
		}
		if p, ok := snap.Projects[key]; ok {
			return p.Name
		}
	case "req":
		if key == usageNoneKey {
			return "未关联需求"
		}
	case "harness":
		if i := strings.IndexByte(key, ':'); i > 0 {
			_, lbl := harnessInfo(key[:i], key[i+1:])
			return lbl
		}
		return harnessToolLabel(key)
	}
	return key
}

func (h *Hub) registerUsageWeb(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "get-usage", Method: http.MethodGet, Path: "/api/usage", Tags: []string{"usage"},
		Summary: "用量统计看板聚合：概览、趋势、五维归因与缓存未命中/胖上下文浪费诊断（R-422）"}, h.getUsage)
	huma.Register(api, huma.Operation{OperationID: "get-usage-drilldown", Method: http.MethodGet, Path: "/api/usage/drilldown", Tags: []string{"usage"},
		Summary: "用量归因维度下钻：该维度下的模型拆解与高耗会话列表（含主会话与子任务拆分，R-422）"}, h.getUsageDrilldown)
}
