package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/store"
)

// 讨论里引用分享内容（R-621 / D-10604）：
//
//   - 正文里的 R-x、P-x、A-x 在网页和访客页画成印记，点开在讨论页里看；素材在消息下方另有卡片（封面、标题、最新版本）。
//     网页按消息里出现的编号取一次引用信息（/refs）：所有者看全部，访客只拿到分享范围里的，范围外的编号画成虚线、点不开。
//   - 会话发言引用了分享范围外的内容时拒绝发送，提示写明哪些编号不在分享里、怎样申请（D-10604 第 2 点）。
//   - 申请修改分享范围：会话用 ks discuss scope T-x --add … --reason … 提申请，用户在审批卡上可增减后批准或拒绝；
//     批准后纸鸢只把内容加进讨论绑定的分享（不改邀请、有效期等别的设置），结果送回申请的会话。

const discussRefMax = 60 // 一次最多查的编号个数

// refCodes 找出正文里引用的需求、计划、素材编号（R-x / P-x / A-x），按出现顺序去重。
// 编号前后不能紧挨字母、数字、- 和 _（与网页的识别规则一致，「R-95-D」这类不算）。
func refCodes(text string) []string {
	var out []string
	b := []byte(text)
	for i := 0; i+2 < len(b); i++ {
		c := b[i]
		if (c != 'R' && c != 'P' && c != 'A') || b[i+1] != '-' || b[i+2] < '0' || b[i+2] > '9' {
			continue
		}
		if i > 0 && refWordByte(b[i-1]) {
			continue
		}
		j := i + 2
		for j < len(b) && b[j] >= '0' && b[j] <= '9' {
			j++
		}
		if j < len(b) && refWordByte(b[j]) {
			i = j
			continue
		}
		code := string(b[i:j])
		if !slices.Contains(out, code) {
			out = append(out, code)
		}
		i = j - 1
	}
	return out
}

func refWordByte(c byte) bool {
	return c == '-' || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// DiscussRef 是讨论正文里一个编号指向的内容（R-621）。
type DiscussRef struct {
	Code      string              `json:"code"`
	Kind      string              `json:"kind" enum:"req,plan,asset"`
	Title     string              `json:"title"`
	Status    string              `json:"status" doc:"需求 / 计划 / 素材的状态"`
	InScope   bool                `json:"in_scope" doc:"在讨论绑定的分享里（访客能点开）；访客接口只返回范围里的"`
	AssetKind string              `json:"asset_kind,omitempty" enum:",part,image,audio,font,doc" doc:"素材的种类"`
	Version   int                 `json:"version,omitempty" doc:"素材：最新版本号（访客看分享里的最新一版）"`
	Latest    *store.AssetVersion `json:"latest,omitempty" doc:"素材：最新版本（封面、文档开头一小段）"`
	Variant   string              `json:"variant,omitempty" doc:"素材：具名变体的名字"`
	Key       string              `json:"key,omitempty" doc:"素材：素材 id 或文件名"`
}

type discussRefsOut struct {
	Body struct {
		Refs []DiscussRef `json:"refs"`
	}
}

// splitCodes 整理查询参数里的编号（逗号分隔）：大写、去重、只留 R-x / P-x / A-x，最多 discussRefMax 个。
func splitCodes(s string) []string {
	var out []string
	for _, c := range strings.Split(s, ",") {
		c = strings.ToUpper(strings.TrimSpace(c))
		if len(c) < 3 || !slices.Contains([]string{"R-", "P-", "A-"}, c[:2]) || slices.Contains(out, c) {
			continue
		}
		if cs := refCodes(c); len(cs) == 1 && cs[0] == c {
			out = append(out, c)
		}
		if len(out) >= discussRefMax {
			break
		}
	}
	return out
}

// discussScope 是讨论绑定的分享现在的范围；没绑定分享（只有内部会话）时 ok = false。
func (h *Hub) discussScope(ctx context.Context, d store.Discussion) (store.ShareScope, store.Share, bool) {
	if d.ShareID == "" {
		return store.NewShareScope(), store.Share{}, false
	}
	x, err := h.store.GetShare(ctx, d.ShareID)
	if err != nil {
		return store.NewShareScope(), x, false
	}
	sc, err := h.store.ResolveShare(ctx, x.Items)
	if err != nil {
		return store.NewShareScope(), x, false
	}
	return sc, x, true
}

func assetDisplayName(a store.Asset) string {
	if a.Latest != nil && a.Latest.Name != "" {
		return a.Latest.Name
	}
	return a.Key
}

// assetKindZh 是素材种类的叫法（copywriting.md 5.12）。
var assetKindZh = map[string]string{"part": "零件", "image": "独立的图", "audio": "音效", "font": "字体", "doc": "文档"}

// lookupRef 按编号找内容（所有者看到的）；不存在时 ok = false。id 是需求 / 计划 / 素材的 ID。
func (h *Hub) lookupRef(ctx context.Context, code string) (ref DiscussRef, id string, ok bool) {
	switch {
	case strings.HasPrefix(code, "R-"):
		r, err := h.store.GetRequirement(ctx, code)
		if err != nil {
			return ref, "", false
		}
		return DiscussRef{Code: r.Code, Kind: store.ShareKindReq, Title: r.Title, Status: r.Status}, r.ID, true
	case strings.HasPrefix(code, "P-"):
		p, err := h.store.GetPlan(ctx, code)
		if err != nil {
			return ref, "", false
		}
		return DiscussRef{Code: p.Code, Kind: store.ShareKindPlan, Title: p.Title, Status: p.Status}, p.ID, true
	case strings.HasPrefix(code, "A-"):
		a, err := h.store.GetAsset(ctx, code)
		if err != nil {
			return ref, "", false
		}
		return DiscussRef{Code: a.Code, Kind: store.ShareKindAsset, Title: assetDisplayName(a.Asset), Status: a.Status, AssetKind: a.Kind, Version: a.Version, Latest: a.Latest, Variant: a.Variant, Key: a.Key}, a.ID, true
	}
	return ref, "", false
}

func refInScope(sc store.ShareScope, kind, id string) bool {
	switch kind {
	case store.ShareKindReq:
		return sc.Reqs[id]
	case store.ShareKindPlan:
		return sc.Plans[id]
	case store.ShareKindAsset:
		_, ok := sc.Assets[id]
		return ok
	}
	return false
}

// ownerRefs：所有者看到的引用信息，带「在不在分享里」。
func (h *Hub) ownerRefs(ctx context.Context, c *discussCtx, codes []string) []DiscussRef {
	sc, _, _ := h.discussScope(ctx, c.d)
	out := []DiscussRef{}
	for _, code := range codes {
		r, id, ok := h.lookupRef(ctx, code)
		if !ok {
			continue
		}
		r.InScope = refInScope(sc, r.Kind, id)
		out = append(out, r)
	}
	return out
}

// guestRefs：访客看到的引用信息，只有分享范围里的；素材按分享里的最新一版（没开「包含以后新增的」时到挂上时那一版）。
func (h *Hub) guestRefs(ctx context.Context, g *guestCtx, codes []string) []DiscussRef {
	out := []DiscussRef{}
	for _, code := range codes {
		r, id, ok := h.lookupRef(ctx, code)
		if !ok || !refInScope(g.scope, r.Kind, id) {
			continue
		}
		if r.Kind == store.ShareKindAsset {
			d, err := h.store.GetAsset(ctx, id)
			if err != nil {
				continue
			}
			v, ok := g.guestAsset(d)
			if !ok {
				continue
			}
			r.Version, r.Latest, r.Title = v.Version, v.Latest, assetDisplayName(v.Asset)
		}
		r.InScope = true
		out = append(out, r)
	}
	return out
}

// outOfScopeRefs：正文里引用了、但不在讨论绑定的分享里的编号（只算存在的内容）。讨论没绑定分享时不查。
func (h *Hub) outOfScopeRefs(ctx context.Context, c *discussCtx, text string) []string {
	codes := refCodes(text)
	if len(codes) == 0 || c.d.ShareID == "" {
		return nil
	}
	sc, _, ok := h.discussScope(ctx, c.d)
	if !ok {
		return nil
	}
	var bad []string
	for _, code := range codes {
		r, id, ok := h.lookupRef(ctx, code)
		if ok && !refInScope(sc, r.Kind, id) {
			bad = append(bad, code)
		}
	}
	return bad
}

// ---------- 分享内容的简写（--item / --add） ----------

// parseItemRefs 把会话写的分享内容换成挂载项（R-621）：R-x 需求、P-x 计划、A-x 素材（默认跟随新版本）、
// batch:名称 资源库批次、cat:名称 资源库类别（批次、类别默认包含以后新增的）。批次、类别在 projectID 里找。
func parseItemRefs(projectID string, refs []string) ([]shareItemIn, error) {
	out := []shareItemIn{}
	for _, raw := range refs {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		low := strings.ToLower(s)
		var it shareItemIn
		switch {
		case hasAnyPrefix(low, "batch:", "batch：", "批次:", "批次："):
			it = shareItemIn{Kind: store.ShareKindAssetBatch, Ref: store.AssetScopeRef(projectID, afterColon(s)), Auto: true}
		case hasAnyPrefix(low, "cat:", "cat：", "category:", "类别:", "类别："):
			it = shareItemIn{Kind: store.ShareKindAssetCat, Ref: store.AssetScopeRef(projectID, afterColon(s)), Auto: true}
		default:
			up := strings.ToUpper(s)
			cs := refCodes(up)
			if len(cs) != 1 || cs[0] != up {
				return nil, huma.Error400BadRequest(discussItemUnknown(s))
			}
			switch up[0] {
			case 'R':
				it = shareItemIn{Kind: store.ShareKindReq, Ref: up}
			case 'P':
				it = shareItemIn{Kind: store.ShareKindPlan, Ref: up}
			case 'A':
				it = shareItemIn{Kind: store.ShareKindAsset, Ref: up, Auto: true} // 素材默认跟随新版本（R-621）
			}
		}
		if (it.Kind == store.ShareKindAssetBatch || it.Kind == store.ShareKindAssetCat) && strings.HasSuffix(it.Ref, "/") {
			return nil, huma.Error400BadRequest(discussItemUnknown(s))
		}
		out = append(out, it)
	}
	return out, nil
}

func hasAnyPrefix(s string, ps ...string) bool {
	for _, p := range ps {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func afterColon(s string) string {
	if i := strings.IndexAny(s, ":："); i >= 0 {
		_, w := utf8.DecodeRuneInString(s[i:])
		return strings.TrimSpace(s[i+w:])
	}
	return s
}

// itemLabel 是挂载项的说明：「需求 R-12「标题」」「素材 A-3「名字」（跟随新版本）」「批次 G12（含以后新增的）」。
func (h *Hub) itemLabel(ctx context.Context, it store.ShareItem) string {
	switch it.Kind {
	case store.ShareKindReq:
		if r, err := h.store.GetRequirement(ctx, it.Ref); err == nil {
			return "需求 " + r.Code + "「" + brief(r.Title, 30) + "」"
		}
	case store.ShareKindPlan:
		if p, err := h.store.GetPlan(ctx, it.Ref); err == nil {
			s := "计划 " + p.Code + "「" + brief(p.Title, 30) + "」"
			if it.Auto {
				s += "（含以后新增的）"
			}
			return s
		}
	case store.ShareKindAsset:
		if a, err := h.store.GetAsset(ctx, it.Ref); err == nil {
			s := "素材 " + a.Code + "「" + brief(assetDisplayName(a.Asset), 30) + "」"
			if it.Auto {
				s += "（跟随新版本）"
			} else if it.Cap > 0 {
				s += fmt.Sprintf("（到第 %d 版）", it.Cap)
			}
			return s
		}
	case store.ShareKindAssetBatch, store.ShareKindAssetCat:
		_, name, _ := store.SplitAssetScopeRef(it.Ref)
		s := "批次 " + name
		if it.Kind == store.ShareKindAssetCat {
			s = "类别 " + name
		}
		if it.Auto {
			s += "（含以后新增的）"
		}
		return s
	case store.ShareKindStage:
		return "阶段 " + it.Ref
	}
	return it.Ref
}

func (h *Hub) itemLabels(ctx context.Context, items []store.ShareItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, h.itemLabel(ctx, it))
	}
	return out
}

// ---------- 申请修改分享范围 ----------

// scopeRequest 是申请修改分享范围的内容，存在决策的 request_to 里（JSON）。批准后 Items / Labels 换成实际加进去的，Asked 留着申请时的说明。
type scopeRequest struct {
	Discussion   string            `json:"discussion"` // 讨论编号 T-x
	DiscussionID string            `json:"discussion_id"`
	Title        string            `json:"title"`
	Reason       string            `json:"reason"`
	Items        []store.ShareItem `json:"items"`
	Labels       []string          `json:"labels"`
	Asked        []string          `json:"asked,omitempty"`
}

func parseScopeRequest(d store.Decision) scopeRequest {
	var r scopeRequest
	_ = json.Unmarshal([]byte(d.RequestTo), &r)
	return r
}

// ScopeRequestView 是审批卡上看到的申请修改分享范围（R-621）。
type ScopeRequestView struct {
	Decision     string            `json:"decision"`
	Status       string            `json:"status" doc:"决策状态"`
	Verdict      string            `json:"verdict" enum:",approved,rejected"`
	Discussion   string            `json:"discussion" doc:"讨论编号 T-x"`
	DiscussionID string            `json:"discussion_id"`
	Title        string            `json:"title" doc:"讨论标题"`
	ShareID      string            `json:"share_id,omitempty"`
	ProjectID    string            `json:"project_id,omitempty"`
	Reason       string            `json:"reason"`
	Items        []store.ShareItem `json:"items" doc:"申请加进分享的内容（批准后是实际加进去的）"`
	Labels       []string          `json:"labels" doc:"与 items 一一对应的说明"`
	Asked        []string          `json:"asked,omitempty" doc:"批准后：申请时的内容说明（用户可能增减过）"`
	Scope        ShareScopeView    `json:"scope" doc:"分享现在的范围"`
	Active       bool              `json:"active" doc:"讨论进行中、分享生效中，能批准"`
}

func (h *Hub) scopeRequestView(ctx context.Context, d store.Decision) (ScopeRequestView, error) {
	r := parseScopeRequest(d)
	v := ScopeRequestView{Decision: d.Code, Status: d.Status, Verdict: d.Verdict, Discussion: r.Discussion, DiscussionID: r.DiscussionID, Title: r.Title,
		ProjectID: d.ProjectID, Reason: r.Reason, Items: r.Items, Labels: r.Labels, Asked: r.Asked, Scope: ShareScopeView{Nodes: []ShareNode{}}}
	if v.Items == nil {
		v.Items = []store.ShareItem{}
	}
	if v.Labels == nil {
		v.Labels = []string{}
	}
	x, err := h.store.GetDiscussion(ctx, r.DiscussionID)
	if err != nil {
		return v, nil
	}
	v.ShareID = x.ShareID
	sc, sh, ok := h.discussScope(ctx, x)
	if ok {
		if sv, err := h.scopeView(ctx, sc); err == nil {
			v.Scope = sv
		}
	}
	v.Active = ok && x.Status == store.DiscussActive && sh.Status == store.ShareActive
	return v, nil
}

func (h *Hub) scopeDecision(ctx context.Context, ref string) (store.Decision, error) {
	d, err := h.store.GetDecision(ctx, ref)
	if err != nil {
		return d, apiErr(err)
	}
	if d.RequestKind != store.RequestShareScope {
		return d, huma.Error404NotFound(scopeRequestNotFound)
	}
	return d, nil
}

// applyScopeItems 把内容加进讨论绑定的分享：已有的项不重复加（单独取消过的恢复），别的设置不动。返回实际新加进范围的项。
func (h *Hub) applyScopeItems(ctx context.Context, x store.Discussion, add []store.ShareItem) ([]store.ShareItem, error) {
	if x.ShareID == "" {
		return nil, huma.Error409Conflict(scopeNoShare)
	}
	sh, err := h.store.GetShare(ctx, x.ShareID)
	if err != nil {
		return nil, apiErr(err)
	}
	if x.Status != store.DiscussActive || sh.Status != store.ShareActive {
		return nil, huma.Error409Conflict(scopeInactive)
	}
	merged := slices.Clone(sh.Items)
	for _, it := range add {
		i := slices.IndexFunc(merged, func(m store.ShareItem) bool { return m.Kind == it.Kind && m.Ref == it.Ref })
		if i < 0 {
			merged = append(merged, it)
			continue
		}
		if merged[i].Excluded {
			merged[i].Excluded, merged[i].Auto = false, it.Auto
		} else if it.Auto {
			merged[i].Auto = true
		}
	}
	norm, err := h.store.NormShareItems(ctx, merged, sh.Items...)
	if err != nil {
		return nil, apiErr(err)
	}
	if _, err := h.store.UpdateShare(ctx, sh.ID, store.ShareUpdate{Items: norm}); err != nil {
		return nil, apiErr(err)
	}
	h.broker.publish("shares")
	return add, nil
}

// approveScope 批准申请：按（可能增减过的）内容改分享范围，记下实际加进去的，答复送回申请的会话，讨论里写一条纸鸢记录。
func (h *Hub) approveScope(ctx context.Context, d store.Decision, items []store.ShareItem, note string, answer bool) error {
	r := parseScopeRequest(d)
	x, err := h.store.GetDiscussion(ctx, r.DiscussionID)
	if err != nil {
		return huma.Error409Conflict(scopeInactive)
	}
	added, err := h.applyScopeItems(ctx, x, items)
	if err != nil {
		return err
	}
	labels := h.itemLabels(ctx, added)
	if r.Asked == nil {
		r.Asked = r.Labels
	}
	r.Items, r.Labels = added, labels
	if b, err := json.Marshal(r); err == nil {
		_ = h.store.SetRequestTo(ctx, d.ID, string(b))
	}
	if answer {
		text := "批准"
		if note = strings.TrimSpace(note); note != "" {
			text += "；" + note
		}
		dec, err := h.store.AnswerDecisionPoints(ctx, d.ID, text, nil, nil, nil, "", store.VerdictApproved)
		if err != nil {
			return apiErr(err)
		}
		h.awayUser(ctx, "answer", dec.ProjectID, dec.Code, dec.Question, "批准")
		h.decisionsChanged(ctx, dec)
	}
	if c, err := h.discussOf(ctx, x); err == nil {
		var codes []string
		for _, it := range added {
			codes = append(codes, h.itemShort(ctx, it))
		}
		h.addDiscussSys(ctx, c, store.SysScope, "", discussSysScope(codes))
		h.discussChanged(x.ID)
	}
	h.broker.publish("decisions", "discussions")
	return nil
}

// itemShort 是挂载项的简称：编号（R-12 / A-3），批次、类别写名称。
func (h *Hub) itemShort(ctx context.Context, it store.ShareItem) string {
	switch it.Kind {
	case store.ShareKindReq:
		if r, err := h.store.GetRequirement(ctx, it.Ref); err == nil {
			return r.Code
		}
	case store.ShareKindPlan:
		if p, err := h.store.GetPlan(ctx, it.Ref); err == nil {
			return p.Code
		}
	case store.ShareKindAsset:
		if a, err := h.store.GetAsset(ctx, it.Ref); err == nil {
			return a.Code
		}
	case store.ShareKindAssetBatch:
		_, name, _ := store.SplitAssetScopeRef(it.Ref)
		return "批次 " + name
	case store.ShareKindAssetCat:
		_, name, _ := store.SplitAssetScopeRef(it.Ref)
		return "类别 " + name
	}
	return it.Ref
}

// applyShareScopeRequest：在通用作答接口里批准（按申请原样）申请修改分享范围；拒绝不改。
func (h *Hub) applyShareScopeRequest(ctx context.Context, d store.Decision) {
	if d.RequestKind != store.RequestShareScope || !requestApproved(d) {
		return
	}
	if err := h.approveScope(ctx, d, parseScopeRequest(d).Items, "", false); err != nil {
		h.log.Warn("按申请修改分享范围失败", "decision", d.Code, "err", err)
	}
}

// shareScopeRequestText 是申请修改分享范围的答复（送回申请的会话）。
func shareScopeRequestText(d store.Decision) string {
	r := parseScopeRequest(d)
	what := "修改分享范围的申请"
	switch d.Verdict {
	case store.VerdictRejected:
		return rejectedText(what, answerNote(d.Answer, "拒绝")) + fmt.Sprintf("。讨论 %s 的分享范围没变，不要在讨论里引用这些编号。", r.Discussion)
	case store.VerdictApproved:
	default:
		return d.Answer
	}
	t := fmt.Sprintf("批准（用户批准了%s）。纸鸢已把 %s 加进讨论 %s 的分享，访客现在能点开；在讨论里直接写编号引用。", what, strings.Join(r.Labels, "、"), r.Discussion)
	var dropped []string
	for _, a := range r.Asked {
		if !slices.Contains(r.Labels, a) {
			dropped = append(dropped, a)
		}
	}
	if len(dropped) > 0 {
		t += "用户没有加：" + strings.Join(dropped, "、") + "，这些不要引用。"
	}
	if note := answerNote(d.Answer, "批准"); note != "" {
		t += "附言：" + note
	}
	return t
}

// ---------- 接口 ----------

func (h *Hub) registerDiscussRefsWeb(api huma.API) {
	tag := []string{"discussions"}
	huma.Register(api, huma.Operation{OperationID: "discussion-refs", Method: http.MethodGet, Path: "/api/discussions/{ref}/refs", Tags: tag,
		Summary: "讨论正文里引用的需求、计划、素材（R-621）：标题、状态、素材最新版本，以及在不在分享范围里"},
		func(ctx context.Context, in *struct {
			Ref   string `path:"ref"`
			Codes string `query:"codes" doc:"编号，逗号分隔（R-x / P-x / A-x），最多 60 个"`
		}) (*discussRefsOut, error) {
			c, err := h.discussRef(ctx, in.Ref)
			if err != nil {
				return nil, err
			}
			out := &discussRefsOut{}
			out.Body.Refs = h.ownerRefs(ctx, c, splitCodes(in.Codes))
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "get-scope-request", Method: http.MethodGet, Path: "/api/scope-requests/{ref}", Tags: tag,
		Summary: "申请修改分享范围（R-621）：申请的讨论、理由、要加进分享的内容和分享现在的范围"},
		func(ctx context.Context, in *struct {
			Ref string `path:"ref" doc:"决策编号 D-x"`
		}) (*struct{ Body ScopeRequestView }, error) {
			d, err := h.scopeDecision(ctx, in.Ref)
			if err != nil {
				return nil, err
			}
			v, err := h.scopeRequestView(ctx, d)
			if err != nil {
				return nil, err
			}
			return &struct{ Body ScopeRequestView }{v}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "approve-scope-request", Method: http.MethodPost, Path: "/api/scope-requests/{ref}/approve", Tags: tag,
		Summary: "批准申请修改分享范围（可增减内容）：纸鸢只把这些内容加进讨论绑定的分享，结果送回申请的会话"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				Items []shareItemIn `json:"items" doc:"实际加进分享的内容（审批卡上增减后）"`
				Note  string        `json:"note,omitempty" maxLength:"500" doc:"附言，随结果送达申请方"`
			}
		}) (*struct{ Body ScopeRequestView }, error) {
			d, err := h.scopeDecision(ctx, in.Ref)
			if err != nil {
				return nil, err
			}
			if d.Status != store.DecPending {
				return nil, huma.Error409Conflict(scopeRequestDone)
			}
			items, err := h.store.NormShareItems(ctx, toItems(in.Body.Items))
			if err != nil {
				return nil, apiErr(err)
			}
			if len(items) == 0 {
				return nil, huma.Error400BadRequest(scopeItemsEmpty)
			}
			if err := h.approveScope(ctx, d, items, in.Body.Note, true); err != nil {
				return nil, err
			}
			d, _ = h.store.GetDecision(ctx, d.ID)
			v, _ := h.scopeRequestView(ctx, d)
			return &struct{ Body ScopeRequestView }{v}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "reject-scope-request", Method: http.MethodPost, Path: "/api/scope-requests/{ref}/reject", Tags: tag,
		Summary: "拒绝申请修改分享范围（附言可选），分享范围不变，答复送回申请方"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				Note string `json:"note,omitempty" maxLength:"500"`
			}
		}) (*okBody, error) {
			d, err := h.scopeDecision(ctx, in.Ref)
			if err != nil {
				return nil, err
			}
			if d.Status != store.DecPending {
				return nil, huma.Error409Conflict(scopeRequestDone)
			}
			answer := "拒绝"
			if note := strings.TrimSpace(in.Body.Note); note != "" {
				answer += "；" + note
			}
			dec, err := h.store.AnswerDecisionPoints(ctx, d.ID, answer, nil, nil, nil, "", store.VerdictRejected)
			if err != nil {
				return nil, apiErr(err)
			}
			h.awayUser(ctx, "answer", dec.ProjectID, dec.Code, dec.Question, "拒绝")
			h.decisionsChanged(ctx, dec)
			h.broker.publish("decisions")
			return ok(), nil
		})
}

func (h *Hub) registerDiscussRefsGuest(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "guest-discussion-refs", Method: http.MethodGet, Path: "/api/share/{token}/discussion/refs", Tags: []string{"share-guest"},
		Summary: "访客：讨论正文里引用的需求、计划、素材（R-621），只返回分享范围里的；范围外的编号不返回（网页画成虚线、点不开）"},
		func(ctx context.Context, in *struct {
			Token  string `path:"token"`
			Cookie string `cookie:"ks_share"`
			Codes  string `query:"codes" doc:"编号，逗号分隔（R-x / P-x / A-x），最多 60 个"`
		}) (*discussRefsOut, error) {
			g, err := h.guestAuth(ctx, in.Token, in.Cookie)
			if err != nil {
				return nil, err
			}
			out := &discussRefsOut{}
			out.Body.Refs = h.guestRefs(ctx, g, splitCodes(in.Codes))
			return out, nil
		})
}

type agentScopeOut struct {
	Body struct {
		Decision string `json:"decision" doc:"申请的决策编号 D-x"`
		Message  string `json:"message"`
	}
}

func (h *Hub) registerDiscussRefsAgent(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-discussion-scope", Method: http.MethodPost, Path: "/api/agent/discussions/{ref}/scope", Tags: []string{"agent"},
		Summary: "会话申请修改分享范围（R-621）：把需求、计划、素材加进讨论绑定的分享，用户在审批卡上可增减后批准；只能加内容，不改邀请、有效期等别的设置"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				SessionKey string   `json:"session_key" minLength:"1"`
				Add        []string `json:"add,omitempty" doc:"要加进分享的内容：R-x、P-x、A-x（素材默认跟随新版本）、batch:批次名、cat:类别名"`
				Reason     string   `json:"reason,omitempty" maxLength:"300" doc:"一句理由（必填）：为什么要给访客看，用户在审批卡上看到"`
			}
		}) (*agentScopeOut, error) {
			b := in.Body
			c, m, err := h.agentDiscuss(ctx, b.SessionKey, in.Ref, true)
			if err != nil {
				return nil, err
			}
			if c.d.Status != store.DiscussActive {
				return nil, huma.Error409Conflict(discussEndedText)
			}
			if c.d.ShareID == "" {
				return nil, huma.Error409Conflict(scopeNoShare)
			}
			reason := strings.TrimSpace(b.Reason)
			if reason == "" {
				return nil, huma.Error400BadRequest(scopeReasonEmpty)
			}
			me := c.sessions[m.SessionKey]
			raw, err := parseItemRefs(c.d.ProjectID, b.Add)
			if err != nil {
				return nil, err
			}
			if len(raw) == 0 {
				return nil, huma.Error400BadRequest(scopeAddEmpty)
			}
			items, err := h.store.NormShareItems(ctx, toItems(raw))
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			sc, sh, _ := h.discussScope(ctx, c.d)
			if sh.Status != store.ShareActive {
				return nil, huma.Error409Conflict(scopeInactive)
			}
			// 已经在分享里的不再申请（批次、类别看是否已明确挂上）
			var need []store.ShareItem
			var have []string
			for _, it := range items {
				in := false
				switch it.Kind {
				case store.ShareKindAssetBatch:
					in = sc.AssetBatches[it.Ref]
				case store.ShareKindAssetCat:
					in = sc.AssetCats[it.Ref]
				default:
					in = refInScope(sc, it.Kind, it.Ref)
				}
				if in {
					have = append(have, h.itemShort(ctx, it))
					continue
				}
				need = append(need, it)
			}
			if len(need) == 0 {
				return nil, huma.Error400BadRequest(scopeAllIn(strings.Join(have, "、")))
			}
			labels := h.itemLabels(ctx, need)
			r := scopeRequest{Discussion: c.d.Code, DiscussionID: c.d.ID, Title: c.d.Title, Reason: reason, Items: need, Labels: labels}
			js, _ := json.Marshal(r)
			ctxText := fmt.Sprintf("理由：%s\n要加给访客看的内容：%s。\n只加这些内容，不改邀请、有效期等别的设置。", reason, strings.Join(labels, "；"))
			dec, err := h.store.CreateDecision(ctx, store.Decision{
				Kind: store.KindDecision, SessionKey: me.Key, OriginSession: me.Key, ProjectID: c.d.ProjectID,
				Question: fmt.Sprintf("申请修改分享范围：讨论 %s「%s」", c.d.Code, brief(c.d.Title, 30)), Context: ctxText,
				Approval: true, Options: []string{"批准", "拒绝"}, Hard: "permission", Risk: store.RiskHigh,
				RequestKind: store.RequestShareScope, RequestFrom: c.d.ID, RequestTo: string(js), FromRole: me.Role, Recommendation: "批准",
			})
			if err != nil {
				return nil, apiErr(err)
			}
			h.decisionsChanged(ctx, dec)
			h.onDecisionRaised(ctx, dec)
			out := &agentScopeOut{}
			out.Body.Decision = dec.Code
			out.Body.Message = scopeRequested(dec.Code, c.d.Code, labels, have)
			return out, nil
		})
}
