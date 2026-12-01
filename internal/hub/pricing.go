package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

// 模型定价与 models.dev 自动同步（R-422）：
//   - 价格源：https://models.dev/api.json（每百万 token 的 input / output / cache_write / cache_read，USD）。
//   - 同步策略：Hub 启动后若缓存缺失或超过 24 小时在后台静默刷新，之后每 24 小时自动刷新；也支持手动一键同步。
//     所有同步结果持久化到 settings 表的 models_dev_cache，离线或上游异常时照常使用上次缓存。
//   - 解析优先级：用户手动覆盖 > 精确模型 ID > 归一化匹配（去厂商前缀 / 日期后缀 / 档位后缀等）。
//   - Claude 1 小时写缓存（cw1h）按 2× input 折算；未定价模型明示「未定价」，不静默按 0 估算。

const (
	modelsDevCacheKey     = "models_dev_cache"
	defaultModelsDevURL   = "https://models.dev/api.json"
	modelsDevSyncInterval = 24 * time.Hour
	modelsDevTimeout      = 15 * time.Second
	modelsDevMaxBytes     = 24 << 20 // 24 MB 上限，防止上游异常撑爆内存
)

// PriceSource 标识某个模型的生效单价来源。
const (
	PriceSourceManual   = "manual"
	PriceSourceSynced   = "synced"
	PriceSourceUnpriced = "unpriced"
)

// PriceQuartet 是一组完整的四项单价（每百万 token）。
type PriceQuartet struct {
	In  float64 `json:"in" minimum:"0"`
	Out float64 `json:"out" minimum:"0"`
	CW  float64 `json:"cw" minimum:"0"`
	CR  float64 `json:"cr" minimum:"0"`
}

// SyncedModel 是从 models.dev 解析出的单条模型单价。
type SyncedModel struct {
	Provider string  `json:"provider,omitempty"`
	In       float64 `json:"in"`
	Out      float64 `json:"out"`
	CW       float64 `json:"cw"`
	CR       float64 `json:"cr"`
}

// SyncedPriceCatalog 是持久化在本地数据库里的 models.dev 价格缓存。
type SyncedPriceCatalog struct {
	Source    string                 `json:"source"`
	SyncedAt  string                 `json:"synced_at,omitempty"`
	LastError string                 `json:"last_error,omitempty"`
	Models    map[string]SyncedModel `json:"models"`
}

// PriceSyncStatus 返回给前端的同步状态摘要。
type PriceSyncStatus struct {
	Source       string `json:"source"`
	SyncedAt     string `json:"synced_at,omitempty"`
	CatalogCount int    `json:"catalog_count"`
	LastError    string `json:"last_error,omitempty"`
}

// ResolvedModelPrice 是按优先级解析后的单条模型价格视图（供定价抽屉与用量折算共用）。
type ResolvedModelPrice struct {
	Model     string        `json:"model"`
	Source    string        `json:"source" enum:"manual,synced,unpriced"`
	MatchedID string        `json:"matched_id,omitempty"`
	Provider  string        `json:"provider,omitempty"`
	In        *float64      `json:"in,omitempty"`
	Out       *float64      `json:"out,omitempty"`
	CW        *float64      `json:"cw,omitempty"`
	CR        *float64      `json:"cr,omitempty"`
	SyncBase  *PriceQuartet `json:"sync_base,omitempty"`
}

// modelPriceResolver 封装一次查询周期内的完整价格解析器（手动覆盖 + 同步缓存）。
type modelPriceResolver struct {
	currency   string
	manual     map[string]PriceQuartet
	manualNorm map[string]PriceQuartet
	synced     map[string]SyncedModel
	syncedNorm map[string]string // 归一化键 -> 原始 catalog key
	syncStatus PriceSyncStatus
}

func (r *modelPriceResolver) Currency() string {
	if r.currency != "" {
		return r.currency
	}
	return "$"
}

// Resolve 按「用户手动覆盖 > 精确模型 ID > 归一化匹配」解析模型单价。
func (r *modelPriceResolver) Resolve(model string) ResolvedModelPrice {
	raw := strings.TrimSpace(model)
	low := strings.ToLower(raw)
	out := ResolvedModelPrice{Model: raw, Source: PriceSourceUnpriced}

	// 先查同步基价（用于手动覆盖时提供「恢复同步价」按钮）
	var syncMatchedID string
	var syncHit *SyncedModel
	if m, ok := r.synced[low]; ok {
		syncMatchedID = low
		cp := m
		syncHit = &cp
	} else {
		for _, cand := range normalizeModelCandidates(raw) {
			if m, ok := r.synced[cand]; ok {
				syncMatchedID = cand
				cp := m
				syncHit = &cp
				break
			}
			if orig, ok := r.syncedNorm[cand]; ok {
				if m, ok2 := r.synced[orig]; ok2 {
					syncMatchedID = orig
					cp := m
					syncHit = &cp
					break
				}
			}
		}
	}
	if syncHit != nil {
		out.SyncBase = &PriceQuartet{In: syncHit.In, Out: syncHit.Out, CW: syncHit.CW, CR: syncHit.CR}
	}

	setPrice := func(p PriceQuartet) {
		in, o, cw, cr := p.In, p.Out, p.CW, p.CR
		out.In, out.Out, out.CW, out.CR = &in, &o, &cw, &cr
	}

	// 1. 用户手动覆盖（精确匹配）
	if p, ok := r.manual[low]; ok {
		out.Source = PriceSourceManual
		setPrice(p)
		if syncHit != nil {
			out.MatchedID = syncMatchedID
			out.Provider = syncHit.Provider
		}
		return out
	}
	// 2. 精确模型 ID（同步缓存）
	if syncHit != nil && syncMatchedID == low {
		out.Source = PriceSourceSynced
		out.MatchedID = syncMatchedID
		out.Provider = syncHit.Provider
		setPrice(PriceQuartet{In: syncHit.In, Out: syncHit.Out, CW: syncHit.CW, CR: syncHit.CR})
		return out
	}
	// 3. 用户手动覆盖（归一化匹配）
	for _, cand := range normalizeModelCandidates(raw) {
		if p, ok := r.manual[cand]; ok {
			out.Source = PriceSourceManual
			setPrice(p)
			return out
		}
		if p, ok := r.manualNorm[cand]; ok {
			out.Source = PriceSourceManual
			setPrice(p)
			return out
		}
	}
	// 4. 归一化匹配（同步缓存）
	if syncHit != nil {
		out.Source = PriceSourceSynced
		out.MatchedID = syncMatchedID
		out.Provider = syncHit.Provider
		setPrice(PriceQuartet{In: syncHit.In, Out: syncHit.Out, CW: syncHit.CW, CR: syncHit.CR})
		return out
	}
	return out
}

func (r *modelPriceResolver) PriceOf(model string) (PriceQuartet, bool) {
	res := r.Resolve(model)
	if res.Source == PriceSourceUnpriced || res.In == nil || res.Out == nil || res.CW == nil || res.CR == nil {
		return PriceQuartet{}, false
	}
	return PriceQuartet{In: *res.In, Out: *res.Out, CW: *res.CW, CR: *res.CR}, true
}

// calcTokenCost 按四项单价折算费用；Claude 1h 写缓存（cw1h）按 2× input 折算，其余写缓存按 cw 单价。
func calcTokenCost(in, cw, cw1h, cr, out int64, p PriceQuartet) float64 {
	if cw1h < 0 {
		cw1h = 0
	}
	if cw1h > cw {
		cw1h = cw
	}
	cw5m := cw - cw1h
	return (float64(in)*p.In +
		float64(out)*p.Out +
		float64(cw5m)*p.CW +
		float64(cw1h)*(2*p.In) +
		float64(cr)*p.CR) / 1e6
}

// calcColdExtraCost 估算单次缓存未命中重算比命中缓存多花的差价。
func calcColdExtraCost(tokens int64, p PriceQuartet) float64 {
	diff := p.CW - p.CR
	if diff <= 0 || tokens <= 0 {
		return 0
	}
	return float64(tokens) * diff / 1e6
}

// ---------- 模型名称归一化 ----------

var (
	reModelBracket = regexp.MustCompile(`\[[^\]]+\]$`)
	reModelColon   = regexp.MustCompile(`:[a-z0-9._-]+$`)
	reModelAt      = regexp.MustCompile(`@[a-z0-9._-]+$`)
	reBedrockVer   = regexp.MustCompile(`-v\d+(?::\d+)?$`)
	reCloudPrefix  = regexp.MustCompile(`^(?:(?:us|eu|ap|global)\.)?(?:anthropic|openai|google|deepseek|meta|mistral|cohere|xai)\.`)
	reDateISO      = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)
	reDateCompact  = regexp.MustCompile(`-\d{8}$`)
	reDateMMYYYY   = regexp.MustCompile(`-\d{2}-\d{4}$`)
	reClaudeDot    = regexp.MustCompile(`^(claude-[a-z]+-\d+)\.(\d+)$`)
	reClaudeDash   = regexp.MustCompile(`^(claude-[a-z]+-\d+)-(\d+)$`)
)

var modelTrimSuffixes = []string{
	"-tiered-xhigh",
	"-tiered-high",
	"-tiered-medium",
	"-tiered-low",
	"-tiered",
	"-customtools",
	"-xhigh",
	"-high",
	"-medium",
	"-low",
	"-minimal",
	"-thinking",
	"-fast",
	"-latest",
	"-preview",
	"-experimental",
	"-exp",
}

// normalizeModelCandidates 返回按具体度从高到低排列的归一化候选模型名（不含原串自身，除非去空格/小写后有变化）。
func normalizeModelCandidates(model string) []string {
	s := strings.ToLower(strings.TrimSpace(model))
	if s == "" {
		return nil
	}
	seen := map[string]bool{s: true}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}

	cur := s
	// 1. 去掉方括号、冒号、@ 后缀（如 [1m]、:thinking、@20250514）
	for {
		next := reModelBracket.ReplaceAllString(cur, "")
		next = reModelColon.ReplaceAllString(next, "")
		next = reModelAt.ReplaceAllString(next, "")
		if next == cur {
			break
		}
		cur = next
		add(cur)
	}
	// 2. 去掉厂商/网关前缀（如 anthropic/、openrouter/anthropic/、us.anthropic.）
	if i := strings.LastIndex(cur, "/"); i >= 0 && i+1 < len(cur) {
		cur = cur[i+1:]
		add(cur)
	}
	if stripped := reCloudPrefix.ReplaceAllString(cur, ""); stripped != cur {
		cur = stripped
		add(cur)
	}
	if stripped := reBedrockVer.ReplaceAllString(cur, ""); stripped != cur {
		cur = stripped
		add(cur)
	}

	// 3. 反复去掉日期后缀与档位/别名后缀
	stripPass := func(in string) []string {
		var res []string
		x := in
		for {
			changed := false
			for _, re := range []*regexp.Regexp{reDateISO, reDateCompact, reDateMMYYYY} {
				if n := re.ReplaceAllString(x, ""); n != x && n != "" {
					x = n
					res = append(res, x)
					changed = true
				}
			}
			for _, suf := range modelTrimSuffixes {
				if strings.HasSuffix(x, suf) && len(x) > len(suf) {
					x = strings.TrimSuffix(x, suf)
					res = append(res, x)
					changed = true
					break
				}
			}
			if !changed {
				break
			}
		}
		return res
	}
	for _, c := range stripPass(cur) {
		add(c)
	}
	// 4. 点号/连字符互转（如 claude-sonnet-4.5 <-> claude-sonnet-4-5）
	snap := append([]string{s}, out...)
	for _, c := range snap {
		if m := reClaudeDot.FindStringSubmatch(c); len(m) == 3 {
			add(m[1] + "-" + m[2])
		} else if m := reClaudeDash.FindStringSubmatch(c); len(m) == 3 {
			add(m[1] + "." + m[2])
		}
	}
	return out
}

// ---------- models.dev 拉取与解析 ----------

// modelsDevProviderRank 越小越优先：官方一手供应商 > 主流云平台 > 聚合商/转发商。
func modelsDevProviderRank(provider, modelID string) int {
	p := strings.ToLower(provider)
	m := strings.ToLower(modelID)
	// 模型家族与一手供应商精确对应时最高优先
	switch {
	case p == "anthropic" && strings.HasPrefix(m, "claude"):
		return 0
	case p == "openai" && (strings.HasPrefix(m, "gpt-") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4") || strings.HasPrefix(m, "chatgpt-")):
		return 0
	case p == "google" && (strings.HasPrefix(m, "gemini-") || strings.HasPrefix(m, "gemma-")):
		return 0
	case p == "deepseek" && strings.HasPrefix(m, "deepseek-"):
		return 0
	case p == "xai" && strings.HasPrefix(m, "grok-"):
		return 0
	case p == "mistral" && (strings.HasPrefix(m, "mistral-") || strings.HasPrefix(m, "codestral") || strings.HasPrefix(m, "devstral")):
		return 0
	case (p == "alibaba" || p == "qwen") && strings.HasPrefix(m, "qwen"):
		return 0
	case p == "moonshotai" && (strings.HasPrefix(m, "kimi") || strings.HasPrefix(m, "moonshot")):
		return 0
	case p == "zhipuai" && strings.HasPrefix(m, "glm"):
		return 0
	case p == "minimax" && strings.HasPrefix(m, "minimax"):
		return 0
	}
	switch p {
	case "anthropic", "openai", "google", "deepseek", "xai", "mistral", "cohere", "alibaba", "qwen", "zhipuai", "moonshotai", "minimax", "perplexity", "meta":
		return 1
	case "google-vertex", "google-vertex-anthropic", "amazon-bedrock", "azure", "azure-cognitive-services":
		return 2
	default:
		return 3
	}
}

type rawModelsDevProvider struct {
	ID     string                       `json:"id"`
	Models map[string]rawModelsDevModel `json:"models"`
}

type rawModelsDevModel struct {
	ID   string             `json:"id"`
	Cost *rawModelsDevCost  `json:"cost"`
}

type rawModelsDevCost struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

// parseModelsDevJSON 解析 models.dev/api.json 为每百万 token 的四项单价映射。
func parseModelsDevJSON(raw []byte) (map[string]SyncedModel, error) {
	var providers map[string]rawModelsDevProvider
	if err := json.Unmarshal(raw, &providers); err != nil {
		return nil, err
	}
	type ranked struct {
		model     SyncedModel
		rank      int
		hasCache  int // 显式提供 cache_write / cache_read 字段时优先
	}
	best := map[string]ranked{}
	put := func(key string, m SyncedModel, rank, hasCache int) {
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			return
		}
		if cur, ok := best[key]; ok {
			if rank > cur.rank || (rank == cur.rank && hasCache <= cur.hasCache) {
				return
			}
		}
		best[key] = ranked{model: m, rank: rank, hasCache: hasCache}
	}

	// 按 provider 排序确保同优先级时结果确定
	pids := make([]string, 0, len(providers))
	for pid := range providers {
		pids = append(pids, pid)
	}
	sort.Strings(pids)

	for _, pid := range pids {
		prov := providers[pid]
		mids := make([]string, 0, len(prov.Models))
		for mid := range prov.Models {
			mids = append(mids, mid)
		}
		sort.Strings(mids)
		for _, mid := range mids {
			rm := prov.Models[mid]
			if rm.Cost == nil || rm.Cost.Input == nil || rm.Cost.Output == nil {
				continue
			}
			in, out := *rm.Cost.Input, *rm.Cost.Output
			if in < 0 || out < 0 {
				continue
			}
			cw := in
			cr := in
			hasCache := 0
			if rm.Cost.CacheWrite != nil && *rm.Cost.CacheWrite >= 0 {
				cw = *rm.Cost.CacheWrite
				hasCache++
			}
			if rm.Cost.CacheRead != nil && *rm.Cost.CacheRead >= 0 {
				cr = *rm.Cost.CacheRead
				hasCache++
			}
			id := strings.TrimSpace(mid)
			if id == "" {
				id = strings.TrimSpace(rm.ID)
			}
			sm := SyncedModel{Provider: pid, In: in, Out: out, CW: cw, CR: cr}
			rank := modelsDevProviderRank(pid, id)
			put(id, sm, rank, hasCache)
			// 带厂商前缀的 key（如 anthropic/claude-opus-4-6）同时也索引裸模型名，优先级低一档
			if i := strings.LastIndex(id, "/"); i >= 0 && i+1 < len(id) {
				bare := id[i+1:]
				put(bare, sm, rank+2, hasCache)
			}
		}
	}

	out := make(map[string]SyncedModel, len(best))
	for k, v := range best {
		out[k] = v.model
	}
	return out, nil
}

// ---------- Hub 定价缓存与同步 ----------

func (h *Hub) loadPricingCatalog(ctx context.Context) (SyncedPriceCatalog, error) {
	cat := SyncedPriceCatalog{Source: "models.dev", Models: map[string]SyncedModel{}}
	raw, err := h.store.GetSetting(ctx, modelsDevCacheKey)
	if err != nil || raw == "" {
		return cat, err
	}
	if err := json.Unmarshal([]byte(raw), &cat); err != nil {
		return SyncedPriceCatalog{Source: "models.dev", Models: map[string]SyncedModel{}}, nil
	}
	if cat.Source == "" {
		cat.Source = "models.dev"
	}
	if cat.Models == nil {
		cat.Models = map[string]SyncedModel{}
	}
	return cat, nil
}

func (h *Hub) savePricingCatalog(ctx context.Context, cat SyncedPriceCatalog) error {
	if cat.Source == "" {
		cat.Source = "models.dev"
	}
	b, err := json.Marshal(cat)
	if err != nil {
		return err
	}
	return h.store.SetSetting(ctx, modelsDevCacheKey, string(b))
}

// SetPricingURL 覆盖 models.dev 价格源地址（测试用）。
func (h *Hub) SetPricingURL(u string) {
	h.pricingMu.Lock()
	h.pricingURL = u
	h.pricingMu.Unlock()
}

func (h *Hub) modelsDevEndpoint() string {
	if h.pricingURL != "" {
		return h.pricingURL
	}
	return defaultModelsDevURL
}

// syncModelsDev 从 models.dev 拉取最新价格表并持久化到本地缓存；失败时保留已有缓存。
func (h *Hub) syncModelsDev(ctx context.Context) (SyncedPriceCatalog, error) {
	h.pricingMu.Lock()
	defer h.pricingMu.Unlock()

	cur, _ := h.loadPricingCatalog(ctx)
	reqCtx, cancel := context.WithTimeout(ctx, modelsDevTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, h.modelsDevEndpoint(), nil)
	if err != nil {
		return cur, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "kitestring-hub")
	client := h.pricingClient
	if client == nil {
		client = &http.Client{Timeout: modelsDevTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		cur.LastError = err.Error()
		_ = h.savePricingCatalog(ctx, cur)
		return cur, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("HTTP %d", resp.StatusCode)
		cur.LastError = err.Error()
		_ = h.savePricingCatalog(ctx, cur)
		return cur, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, modelsDevMaxBytes))
	if err != nil {
		cur.LastError = err.Error()
		_ = h.savePricingCatalog(ctx, cur)
		return cur, err
	}
	models, err := parseModelsDevJSON(body)
	if err != nil {
		cur.LastError = err.Error()
		_ = h.savePricingCatalog(ctx, cur)
		return cur, err
	}
	if len(models) == 0 {
		err := fmt.Errorf("返回的价格表为空")
		cur.LastError = err.Error()
		_ = h.savePricingCatalog(ctx, cur)
		return cur, err
	}
	next := SyncedPriceCatalog{
		Source:   "models.dev",
		SyncedAt: time.Now().UTC().Format(time.RFC3339),
		Models:   models,
	}
	if err := h.savePricingCatalog(ctx, next); err != nil {
		return cur, err
	}
	h.broker.publish("settings")
	return next, nil
}

// pricingLoop 在 Hub 后台每日静默同步 models.dev 价格表（不阻塞启动）。
func (h *Hub) pricingLoop(ctx context.Context) {
	cat, _ := h.loadPricingCatalog(ctx)
	needSync := len(cat.Models) == 0 || cat.SyncedAt == ""
	if !needSync {
		if t, err := time.Parse(time.RFC3339, cat.SyncedAt); err != nil || time.Since(t) >= modelsDevSyncInterval {
			needSync = true
		}
	}
	if needSync {
		if _, err := h.syncModelsDev(ctx); err != nil && ctx.Err() == nil {
			h.log.Warn("后台同步模型价格失败，继续使用本地缓存", "err", err)
		}
	}
	ticker := time.NewTicker(modelsDevSyncInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := h.syncModelsDev(ctx); err != nil && ctx.Err() == nil {
				h.log.Warn("定时同步模型价格失败，继续使用本地缓存", "err", err)
			}
		}
	}
}

// buildPriceResolver 组装当前生效的价格解析器（手动覆盖 + 本地同步缓存）。
func (h *Hub) buildPriceResolver(ctx context.Context) (*modelPriceResolver, TokenPrices, error) {
	tp, err := h.tokenPrices(ctx)
	if err != nil {
		return nil, tp, err
	}
	cat, err := h.loadPricingCatalog(ctx)
	if err != nil {
		return nil, tp, err
	}
	res := &modelPriceResolver{
		currency:   tp.Currency,
		manual:     map[string]PriceQuartet{},
		manualNorm: map[string]PriceQuartet{},
		synced:     cat.Models,
		syncedNorm: map[string]string{},
		syncStatus: PriceSyncStatus{
			Source:       cat.Source,
			SyncedAt:     cat.SyncedAt,
			CatalogCount: len(cat.Models),
			LastError:    cat.LastError,
		},
	}
	for _, p := range tp.Prices {
		if p.In == nil || p.Out == nil || p.CW == nil || p.CR == nil {
			continue
		}
		q := PriceQuartet{In: *p.In, Out: *p.Out, CW: *p.CW, CR: *p.CR}
		low := strings.ToLower(strings.TrimSpace(p.Model))
		if low == "" {
			continue
		}
		res.manual[low] = q
		for _, c := range normalizeModelCandidates(low) {
			if _, exists := res.manualNorm[c]; !exists {
				res.manualNorm[c] = q
			}
		}
	}
	// 为同步表构建归一化反查索引（按字母序保证确定性）
	keys := make([]string, 0, len(cat.Models))
	for k := range cat.Models {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, c := range normalizeModelCandidates(k) {
			if _, exact := cat.Models[c]; exact {
				continue
			}
			if _, exists := res.syncedNorm[c]; !exists {
				res.syncedNorm[c] = k
			}
		}
	}
	return res, tp, nil
}

// resolvedPricesList 汇总近 30 天（及历史）出现过的模型与用户手动配置的模型，输出解析后的价格列表。
func (h *Hub) resolvedPricesList(ctx context.Context, models []string, tp TokenPrices, res *modelPriceResolver) []ResolvedModelPrice {
	seen := map[string]bool{}
	var all []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			return
		}
		seen[m] = true
		all = append(all, m)
	}
	for _, m := range models {
		add(m)
	}
	for _, p := range tp.Prices {
		add(p.Model)
	}
	sort.Strings(all)
	out := make([]ResolvedModelPrice, 0, len(all))
	for _, m := range all {
		out = append(out, res.Resolve(m))
	}
	return out
}

func (h *Hub) syncTokenPrices(ctx context.Context, _ *struct{}) (*tokenPricesOut, error) {
	if _, err := h.syncModelsDev(ctx); err != nil {
		return nil, huma.Error502BadGateway("同步模型价格失败：" + err.Error())
	}
	return h.getTokenPrices(ctx, nil)
}
