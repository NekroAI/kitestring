// Package blocks 是表达块（R-97）：Agent 交证据、提决策、交阶段小结时可以附的结构化图示。
// 块的种类是固定的一套（清单、对比、截图、流程、指标、改动范围、选项、小表格），由纸鸢统一渲染，
// 不接受任意 HTML 或脚本。解析是宽松的：不合法的块丢掉并给出清楚的提示，能用的块照常保存，
// 证据 / 决策本身不会因为某个块写错而交不上去。
package blocks

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 块类型。
const (
	Checklist = "checklist"
	Compare   = "compare"
	Figure    = "figure"
	Flow      = "flow"
	Metrics   = "metrics"
	Scope     = "scope"
	Options   = "options"
	Table     = "table"
)

// Types 是全部块类型，按说明里的顺序。
var Types = []string{Checklist, Compare, Figure, Flow, Metrics, Scope, Options, Table}

// 清单项的判定。
const (
	Pass = "pass" // 达标
	Fail = "fail" // 未达标
	Ask  = "ask"  // 要你看
)

// 上限：字段超长或条数超限时整条拒绝并返回 400（R-513），不再静默截断。
const (
	MaxBlocks      = 12
	MaxChecks      = 12
	MaxMetrics     = 4
	MaxScope       = 10
	MaxOptions     = 6
	MaxColumns     = 6
	MaxRows        = 20
	MaxMermaid     = 8000  // 原 4000
	MaxTrend       = 24
	MaxBlockTitle  = 120   // 原 60：块标题 / 多点决策分点标题
	MaxOptionLabel = 80    // 原 40：选项名（细节放 desc）
	MaxOptionDesc  = 300   // 原 120：选项说明
	MaxCheckText   = 240   // 原 120：清单项文字
	MaxMetricLabel = 80    // 原 40：指标名
	MaxMetricValue = 48    // 原 24：指标数值
	MaxMetricUnit  = 32    // 原 16：指标单位
	MaxScopeLabel  = 80    // 原 30：改动范围模块名
	MaxItemNote    = 200   // 原 80：指标 / 改动范围补充说明
	MaxColumnLabel = 80    // 原 40：表格表头
	MaxText        = 600   // 原 300：短文本字段（图注、分点说明、依据、单元格、todo/aside 单项）
	MaxListItems   = 16    // 原 8：todo / aside 最多条数
	MaxVerdict     = 400   // 原 200：一句结论硬上限（建议 ≤40 字）
	MaxDetailsText = 12000 // 原 4000：实现细节
)

// File 是块里引用的附件（与 store.FileRef 同形）。
type File struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
	Size int64  `json:"size"`
	W    int    `json:"w,omitempty" doc:"图片宽（像素）；未知时缺省"`
	H    int    `json:"h,omitempty" doc:"图片高（像素）；未知时缺省"`
	// Title / Boxes：截图的一句话标题与改动框（R-183），旧数据没有
	Title string `json:"title,omitempty" doc:"一句话标题"`
	Boxes []Box  `json:"boxes,omitempty" doc:"改动框：按图片原始尺寸的比例坐标（0～1）"`
}

// Item 是块里的一项，按块类型使用不同字段：
// checklist 用 criterion / text / result / why / see；metrics 用 label / value / unit / note / trend；
// scope 用 label（模块）/ count / note；options 用 label / desc / recommended / image。
type Item struct {
	Criterion   int        `json:"criterion,omitempty" doc:"checklist：对应第几条验收标准（从 1 开始）"`
	Text        string     `json:"text,omitempty" doc:"checklist：这一项验收标准"`
	Result      string     `json:"result,omitempty" enum:"pass,fail,ask" doc:"checklist：pass 达标 / fail 未达标 / ask 要你看"`
	Why         string     `json:"why,omitempty" doc:"checklist：一句依据"`
	See         string     `json:"see,omitempty" doc:"checklist：关联的块 id，点这一项会跳到那个块"`
	Label       string     `json:"label,omitempty" doc:"metrics：指标名；scope：模块名；options：选项名"`
	Value       string     `json:"value,omitempty" doc:"metrics：数值"`
	Unit        string     `json:"unit,omitempty" doc:"metrics：单位"`
	Note        string     `json:"note,omitempty" doc:"metrics / scope：一句补充"`
	Trend       []float64  `json:"trend,omitempty" doc:"metrics：小趋势线的数据点"`
	Count       int        `json:"count,omitempty" doc:"scope：改动数"`
	Desc        string     `json:"desc,omitempty" doc:"options：一句说明"`
	Recommended bool       `json:"recommended,omitempty" doc:"options：是否推荐"`
	Verdict     string     `json:"verdict,omitempty" enum:"approved,rejected" doc:"options（批准型子点）：approved 批准 / rejected 拒绝（R-433）"`
	Image       *File      `json:"image,omitempty" doc:"options：效果图"`
	Prototype   *Prototype `json:"prototype,omitempty" doc:"options（要决策的点）：这个选项的可交互原型（R-197）"`
}

// Block 是一个表达块。
type Block struct {
	ID       string     `json:"id"`
	Type     string     `json:"type" enum:"checklist,compare,figure,flow,metrics,scope,options,table"`
	Title    string     `json:"title,omitempty" doc:"块的小标题"`
	Caption     string     `json:"caption,omitempty" doc:"图注 / 说明"`
	Approval    bool       `json:"approval,omitempty" doc:"options（要决策的点）：批准/拒绝型子点，自动生成「批准 / 拒绝」两项（R-433）"`
	Requirement string     `json:"requirement,omitempty" doc:"options（要决策的点）：关联的需求编号（如 R-x），未填时继承顶层决策的关联需求（R-471）"`
	Items       []Item     `json:"items,omitempty"`
	Image   *File      `json:"image,omitempty" doc:"figure：截图或录屏"`
	Before  *File      `json:"before,omitempty" doc:"compare：改之前"`
	After   *File      `json:"after,omitempty" doc:"compare：改之后"`
	Mermaid string     `json:"mermaid,omitempty" doc:"flow：mermaid 源码"`
	Columns []string   `json:"columns,omitempty" doc:"table：表头（最多 6 列）"`
	Rows    [][]string `json:"rows,omitempty" doc:"table：行"`
}

// Payload 是证据的结构化部分（原型 ⑤）：一句结论、要你做的、表达块、默认折叠的实现细节与顺带改动。
type Payload struct {
	Verdict string   `json:"verdict,omitempty" doc:"一句结论（40 字以内）"`
	Todo    []string `json:"todo,omitempty" doc:"要你做的：只写机器验证不了的事"`
	Blocks  []Block  `json:"blocks,omitempty"`
	Details string   `json:"details,omitempty" doc:"实现细节（给工程师，默认折叠）"`
	Aside   []string `json:"aside,omitempty" doc:"顺带改动（默认折叠）"`
}

// Empty 判断是否没有任何结构化内容。
func (p *Payload) Empty() bool {
	return p == nil || p.Verdict == "" && len(p.Todo) == 0 && len(p.Blocks) == 0 && p.Details == "" && len(p.Aside) == 0
}

// Checklist 返回第一个清单块（没有时为 nil）。
func (p *Payload) Checklist() *Block { return FindChecklist(p.blockList()) }

// BlockList 返回全部块（nil 时为空）。
func (p *Payload) BlockList() []Block { return p.blockList() }

func (p *Payload) blockList() []Block {
	if p == nil {
		return nil
	}
	return p.Blocks
}

// FindChecklist 返回第一个清单块。
func FindChecklist(bs []Block) *Block {
	for i := range bs {
		if bs[i].Type == Checklist {
			return &bs[i]
		}
	}
	return nil
}

// Files 返回块里引用的全部附件（去重，按出现顺序）。
func Files(bs []Block) []File {
	var out []File
	seen := map[string]bool{}
	add := func(f *File) {
		if f != nil && f.ID != "" && !seen[f.ID] {
			seen[f.ID] = true
			out = append(out, *f)
		}
	}
	for _, b := range bs {
		add(b.Image)
		add(b.Before)
		add(b.After)
		for _, it := range b.Items {
			add(it.Image)
		}
	}
	return out
}

// Resolver 把块里写的图片引用（附件 ID）解析成附件；找不到时 ok = false。
type Resolver func(ref string) (f File, ok bool)

// Parse 解析 Agent 交来的块列表（JSON 解出的 []any）。
// 结构不合法的块丢掉并写进 warnings；字段超长或数量超限写进 rejects（调用方整条拒绝并返回 400，R-513），不再静默截断。
func Parse(raw []any, resolve Resolver) (out []Block, warnings []string, rejects []string) {
	return parse(raw, resolve, nil)
}

func parse(raw []any, resolve Resolver, proto ProtoResolver) (out []Block, warnings []string, rejects []string) {
	p := parser{resolve: resolve, proto: proto}
	p.checkCount("表达块数量", len(raw), MaxBlocks, fmt.Sprintf("请合并或精简到 %d 个以内", MaxBlocks))
	ids := map[string]bool{}
	for i, r := range raw {
		p.at = fmt.Sprintf("第 %d 个块", i+1)
		m, ok := r.(map[string]any)
		if !ok {
			p.warn(p.at + "不是对象，没有保存")
			continue
		}
		b, ok := p.block(m)
		if !ok {
			continue
		}
		if b.ID == "" || ids[b.ID] {
			if b.ID != "" {
				p.warn(fmt.Sprintf("%s的 id「%s」重复，改成了自动编号", p.at, b.ID))
			}
			b.ID = fmt.Sprintf("b%d", i+1)
			for ids[b.ID] {
				b.ID += "x"
			}
		}
		ids[b.ID] = true
		out = append(out, b)
	}
	// 清单项的 see 要指向存在的块
	for bi := range out {
		for ii := range out[bi].Items {
			it := &out[bi].Items[ii]
			if it.See != "" && !ids[it.See] {
				p.warn(fmt.Sprintf("清单第 %d 项的 see「%s」找不到对应的块，已去掉", ii+1, it.See))
				it.See = ""
			}
		}
	}
	return out, p.warnings, p.rejects
}

// ParsePayload 解析证据的结构化部分；字段超长或条数超限时写进 rejects（调用方整条拒绝并返回 400，R-513）。
func ParsePayload(verdict string, todo []string, details string, aside []string, raw []any, resolve Resolver) (*Payload, []string, []string) {
	bs, warns, rejects := Parse(raw, resolve)
	cp := parser{rejects: rejects}
	v := cp.checkLen("一句结论（verdict）", verdict, MaxVerdict, fmt.Sprintf("请精简到 %d 字以内（建议 40 字以内），细节写进 details", MaxVerdict))
	d := cp.checkLen("实现细节（details）", details, MaxDetailsText, fmt.Sprintf("请精简到 %d 字以内，过长日志请精简或附文件", MaxDetailsText))
	td := cp.cleanList("todo", todo)
	as := cp.cleanList("aside", aside)
	p := &Payload{
		Verdict: v,
		Todo:    td,
		Blocks:  bs,
		Details: d,
		Aside:   as,
	}
	if p.Empty() {
		return nil, warns, cp.rejects
	}
	return p, warns, cp.rejects
}

// Decode 从数据库里存的 JSON 读回；空串或坏数据返回 nil。
func Decode[T any](s string) *T {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var v T
	if json.Unmarshal([]byte(s), &v) != nil {
		return nil
	}
	return &v
}

// Encode 存成 JSON；nil / 空返回空串。
func Encode(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" || string(b) == "[]" {
		return ""
	}
	return string(b)
}

type parser struct {
	resolve  Resolver
	proto    ProtoResolver
	at       string
	warnings []string
	rejects  []string
}

func (p *parser) warn(s string)   { p.warnings = append(p.warnings, s) }
func (p *parser) reject(s string) { p.rejects = append(p.rejects, s) }

func (p *parser) checkLen(field, s string, max int, how string) string {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n > max {
		msg := fmt.Sprintf("%s超长（实际 %d 字，上限 %d 字）", field, n, max)
		if how != "" {
			msg += "：" + how
		}
		p.reject(msg)
	}
	return s
}

func (p *parser) checkCount(field string, actual, max int, how string) {
	if actual > max {
		msg := fmt.Sprintf("%s超出上限（实际 %d 项，上限 %d 项）", field, actual, max)
		if how != "" {
			msg += "：" + how
		}
		p.reject(msg)
	}
}

func (p *parser) block(m map[string]any) (Block, bool) {
	typ := strings.ToLower(str(m["type"]))
	at := p.at
	if typ != "" {
		at += "（" + typ + "）"
	}
	b := Block{
		ID:      str(m["id"]),
		Type:    typ,
		Title:   p.checkLen(at+"的标题（title）", str(m["title"]), MaxBlockTitle, fmt.Sprintf("请精简到 %d 字以内，背景说明写进 desc / caption", MaxBlockTitle)),
		Caption: p.checkLen(at+"的说明（caption）", str(m["caption"]), MaxText, fmt.Sprintf("请精简到 %d 字以内，更长背景写进正文或需求留言", MaxText)),
	}
	switch typ {
	case "":
		p.warn(at + "缺少 type，没有保存。可用的类型：" + strings.Join(Types, "、"))
		return b, false
	case Checklist:
		items := list(m, "items", "checks")
		p.checkCount(at+"的清单项", len(items), MaxChecks, fmt.Sprintf("请合并到 %d 项以内", MaxChecks))
		for j, x := range items {
			o, _ := x.(map[string]any)
			it := Item{
				Criterion: num(o["criterion"]),
				Text:      p.checkLen(fmt.Sprintf("%s第 %d 项的 text", at, j+1), firstStr(o, "text", "title", "label"), MaxCheckText, fmt.Sprintf("请精简到 %d 字以内，依据写进 why", MaxCheckText)),
				Why:       p.checkLen(fmt.Sprintf("%s第 %d 项的 why", at, j+1), str(o["why"]), MaxText, fmt.Sprintf("请精简到 %d 字以内，更多细节写进 details", MaxText)),
				See:       str(o["see"]),
			}
			if it.Text == "" && it.Criterion == 0 {
				p.warn(fmt.Sprintf("%s第 %d 项既没有 text 也没有 criterion，没有保存", at, j+1))
				continue
			}
			res, ok := result(str(o["result"]))
			if !ok {
				p.warn(fmt.Sprintf("%s第 %d 项的 result「%s」不认识（可用 pass / fail / ask），按 ask（要你看）保存", at, j+1, str(o["result"])))
			}
			it.Result = res
			b.Items = append(b.Items, it)
		}
		if len(b.Items) == 0 {
			p.warn(at + "没有有效的清单项，没有保存")
			return b, false
		}
	case Compare:
		b.Before = p.file(m["before"], at+"的 before")
		b.After = p.file(m["after"], at+"的 after")
		if b.Before == nil || b.After == nil {
			p.warn(at + "需要 before 和 after 两张图，没有保存")
			return b, false
		}
		// 改动框画在改后的图上（默认显示改后 + 框，点一下切到改前）
		b.After.Boxes = p.boxes(m["boxes"], at)
		b.After.Title = shotTitle(b)
		b.Before.Title = b.After.Title
	case Figure:
		v := m["image"]
		if v == nil {
			v = m["file"]
		}
		if v == nil {
			v = m["video"]
		}
		if b.Image = p.file(v, at+"的 image"); b.Image == nil {
			p.warn(at + "需要 image（截图或录屏），没有保存")
			return b, false
		}
		b.Image.Boxes = p.boxes(m["boxes"], at)
		b.Image.Title = shotTitle(b)
	case Flow:
		b.Mermaid = strings.TrimSpace(firstStr(m, "mermaid", "source", "code"))
		if b.Mermaid == "" {
			p.warn(at + "需要 mermaid 源码，没有保存")
			return b, false
		}
		p.checkLen(at+"的 mermaid", b.Mermaid, MaxMermaid, fmt.Sprintf("请拆小或精简到 %d 字以内，只画关键路径", MaxMermaid))
	case Metrics:
		items := list(m, "items", "metrics")
		for j, x := range items {
			o, _ := x.(map[string]any)
			it := Item{
				Label: p.checkLen(fmt.Sprintf("%s第 %d 项的指标名（label）", at, j+1), firstStr(o, "label", "name"), MaxMetricLabel, fmt.Sprintf("请精简到 %d 字以内，补充写进 note", MaxMetricLabel)),
				Value: p.checkLen(fmt.Sprintf("%s第 %d 项的数值（value）", at, j+1), str(o["value"]), MaxMetricValue, fmt.Sprintf("请精简到 %d 字以内，单位放进 unit", MaxMetricValue)),
				Unit:  p.checkLen(fmt.Sprintf("%s第 %d 项的单位（unit）", at, j+1), str(o["unit"]), MaxMetricUnit, fmt.Sprintf("请精简到 %d 字以内", MaxMetricUnit)),
				Note:  p.checkLen(fmt.Sprintf("%s第 %d 项的补充（note）", at, j+1), firstStr(o, "note", "desc"), MaxItemNote, fmt.Sprintf("请精简到 %d 字以内", MaxItemNote)),
			}
			if it.Label == "" || it.Value == "" {
				p.warn(fmt.Sprintf("%s第 %d 项需要 label 和 value，没有保存", at, j+1))
				continue
			}
			for _, t := range anyList(o["trend"]) {
				if f, ok := float(t); ok {
					it.Trend = append(it.Trend, f)
				}
			}
			p.checkCount(fmt.Sprintf("%s第 %d 项的 trend", at, j+1), len(it.Trend), MaxTrend, fmt.Sprintf("请采样到 %d 个点以内", MaxTrend))
			b.Items = append(b.Items, it)
		}
		p.checkCount(at+"的指标", len(b.Items), MaxMetrics, fmt.Sprintf("请只保留最关键的 %d 个指标", MaxMetrics))
		if len(b.Items) == 0 {
			p.warn(at + "没有有效的指标，没有保存")
			return b, false
		}
	case Scope:
		items := list(m, "items", "modules")
		for j, x := range items {
			o, _ := x.(map[string]any)
			it := Item{
				Label: p.checkLen(fmt.Sprintf("%s第 %d 项的模块名（module）", at, j+1), firstStr(o, "module", "label", "name"), MaxScopeLabel, fmt.Sprintf("请精简到 %d 字以内，补充写进 note", MaxScopeLabel)),
				Count: num(o["count"]),
				Note:  p.checkLen(fmt.Sprintf("%s第 %d 项的补充（note）", at, j+1), str(o["note"]), MaxItemNote, fmt.Sprintf("请精简到 %d 字以内", MaxItemNote)),
			}
			if it.Label == "" {
				p.warn(fmt.Sprintf("%s第 %d 项缺少 module，没有保存", at, j+1))
				continue
			}
			if it.Count < 0 {
				it.Count = 0
			}
			b.Items = append(b.Items, it)
		}
		p.checkCount(at+"的模块", len(b.Items), MaxScope, fmt.Sprintf("请合并到 %d 个模块以内", MaxScope))
		if len(b.Items) == 0 {
			p.warn(at + "没有有效的模块，没有保存")
			return b, false
		}
	case Options:
		b.Approval = truthy(m["approval"])
		b.Requirement = normReqCode(firstStr(m, "requirement", "req"))
		items := list(m, "items", "options")
		for j, x := range items {
			o, isObj := x.(map[string]any)
			if !isObj {
				p.warn(fmt.Sprintf("%s第 %d 项写成了%s，选项要写成对象 {\"label\": 选项名, \"desc\": 一句说明}", at, j+1, jsonKind(x)))
				continue
			}
			it := Item{
				Label:       p.checkLen(fmt.Sprintf("%s第 %d 项的选项名（label）", at, j+1), firstStr(o, "label", "title", "name"), MaxOptionLabel, fmt.Sprintf("选项名不超过 %d 字，细节写进 desc", MaxOptionLabel)),
				Desc:        p.checkLen(fmt.Sprintf("%s第 %d 项的选项说明（desc）", at, j+1), firstStr(o, "desc", "description"), MaxOptionDesc, fmt.Sprintf("选项说明不超过 %d 字，更长背景写进决策 context 或需求留言", MaxOptionDesc)),
				Recommended: truthy(o["recommended"]),
			}
			if v := strings.ToLower(str(o["verdict"])); v == "approved" || v == "rejected" {
				it.Verdict = v
			}
			if it.Label == "" {
				p.warn(fmt.Sprintf("%s第 %d 项缺少 label，选项要写成对象 {\"label\": 选项名, \"desc\": 一句说明}，没有保存", at, j+1))
				continue
			}
			if v := o["image"]; v != nil && str(v) != "" {
				it.Image = p.file(v, fmt.Sprintf("%s第 %d 项的 image", at, j+1))
			}
			if id := str(o["prototype"]); id != "" && p.proto != nil {
				if x, ok := p.proto(id); ok {
					it.Prototype = &x
				} else {
					p.warn(fmt.Sprintf("%s第 %d 项的 prototype 找不到（%s），没有挂上原型", at, j+1, id))
				}
			}
			b.Items = append(b.Items, it)
		}
		p.checkCount(at+"的选项", len(b.Items), MaxOptions, fmt.Sprintf("请合并或拆点，每点最多 %d 个选项", MaxOptions))
		if len(b.Items) < 2 {
			p.warn(at + "至少要 2 个有效选项，没有保存")
			return b, false
		}
	case Table:
		for ci, c := range anyList(m["columns"]) {
			b.Columns = append(b.Columns, p.checkLen(fmt.Sprintf("%s第 %d 列表头", at, ci+1), str(c), MaxColumnLabel, fmt.Sprintf("请精简表头到 %d 字以内", MaxColumnLabel)))
		}
		if len(b.Columns) == 0 {
			p.warn(at + "需要 columns（表头），没有保存")
			return b, false
		}
		p.checkCount(at+"的列数", len(b.Columns), MaxColumns, fmt.Sprintf("请合并到 %d 列以内", MaxColumns))
		rows := anyList(m["rows"])
		p.checkCount(at+"的行数", len(rows), MaxRows, fmt.Sprintf("请精简或拆表到 %d 行以内", MaxRows))
		for ri, r := range rows {
			cells := anyList(r)
			row := make([]string, len(b.Columns))
			for k := range row {
				if k < len(cells) {
					row[k] = p.checkLen(fmt.Sprintf("%s第 %d 行第 %d 列单元格", at, ri+1, k+1), str(cells[k]), MaxText, fmt.Sprintf("请精简单元格到 %d 字以内", MaxText))
				}
			}
			b.Rows = append(b.Rows, row)
		}
		if len(b.Rows) == 0 {
			p.warn(at + "没有行，没有保存")
			return b, false
		}
	default:
		p.warn(fmt.Sprintf("%s的类型「%s」不认识，没有保存。可用的类型：%s", p.at, typ, strings.Join(Types, "、")))
		return b, false
	}
	return b, true
}

// shotTitle：图片自己的标题（看大图时显示），取块的 title，没有时取 caption（不再截断，R-513）。
func shotTitle(b Block) string {
	if b.Title != "" {
		return b.Title
	}
	return b.Caption
}

// file 解析一个图片引用：字符串（附件 ID）或 {id: ...}。
func (p *parser) file(v any, what string) *File {
	ref := str(v)
	if o, ok := v.(map[string]any); ok {
		ref = str(o["id"])
	}
	if ref == "" {
		return nil
	}
	if p.resolve != nil {
		if f, ok := p.resolve(ref); ok {
			return &f
		}
	}
	p.warn(fmt.Sprintf("%s「%s」找不到（MCP / ks 命令会自动上传本机路径；直接调接口要先上传到 /api/agent/files，填附件 ID）", what, ref))
	return nil
}

// ImageRefs 列出块里所有图片字段的当前值（MCP / ks 命令用来找出要上传的本机路径）。
// set 把某个字段改成新值（上传后的附件 ID）。
func ImageRefs(raw []any, visit func(ref string, set func(string))) {
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		for _, k := range []string{"image", "file", "video", "before", "after"} {
			if s, ok := m[k].(string); ok && s != "" {
				visit(s, func(v string) { m[k] = v })
			}
		}
		for _, x := range list(m, "items", "options") {
			if o, ok := x.(map[string]any); ok {
				if s, ok := o["image"].(string); ok && s != "" {
					visit(s, func(v string) { o["image"] = v })
				}
			}
		}
	}
}

func result(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pass", "ok", "passed", "yes", "true", "通过", "达标":
		return Pass, true
	case "fail", "failed", "no", "false", "未通过", "未达标", "不通过":
		return Fail, true
	case "ask", "manual", "check", "需你确认", "要你看", "待确认":
		return Ask, true
	}
	return Ask, false
}

func str(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	}
	return ""
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := str(m[k]); s != "" {
			return s
		}
	}
	return ""
}

func num(v any) int {
	f, ok := float(v)
	if !ok {
		return 0
	}
	return int(math.Round(f))
}

func float(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, !math.IsNaN(x) && !math.IsInf(x, 0)
	case int:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "true" || x == "yes" || x == "推荐"
	}
	return false
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func list(m map[string]any, keys ...string) []any {
	for _, k := range keys {
		if l := anyList(m[k]); len(l) > 0 {
			return l
		}
	}
	return nil
}

func (p *parser) cleanList(field string, in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, p.checkLen(fmt.Sprintf("%s 第 %d 项", field, len(out)+1), s, MaxText, fmt.Sprintf("请精简到 %d 字以内", MaxText)))
		}
	}
	p.checkCount(field, len(out), MaxListItems, fmt.Sprintf("请合并或删减到 %d 条以内", MaxListItems))
	return out
}

var resultWord = map[string]string{Pass: "达标", Fail: "未达标", Ask: "要你看"}

// Text 把结构化证据拼成纯文本：没写 summary 时用作证据正文，旧界面、通知和 req_get 都读它。
func (p *Payload) Text() string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	line := func(s string) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
	}
	if p.Verdict != "" {
		line(p.Verdict)
	}
	if c := p.Checklist(); c != nil {
		for _, it := range c.Items {
			label := it.Text
			if label == "" {
				label = fmt.Sprintf("验收标准 %d", it.Criterion)
			}
			s := fmt.Sprintf("- %s：%s", label, resultWord[it.Result])
			if it.Why != "" {
				s += "，" + it.Why
			}
			line(s)
		}
	}
	for _, t := range p.Todo {
		line("要你做的：" + t)
	}
	for _, a := range p.Aside {
		line("顺带改动：" + a)
	}
	if p.Details != "" {
		line("实现细节：" + p.Details)
	}
	return b.String()
}

// Score 统计清单：达标数与总数。
func (p *Payload) Score() (pass, total int) {
	if c := p.Checklist(); c != nil {
		for _, it := range c.Items {
			total++
			if it.Result == Pass {
				pass++
			}
		}
	}
	return
}

// Localize 把块里写成本机路径的图片上传，换成附件 ID（MCP 与 ks 命令共用）。
// 不是本机文件的值（已经是附件 ID）原样留给 hub 解析；同一路径只上传一次，cache 可与 images 共用。
func Localize(raw []any, cache map[string]string, upload func(path string) (string, error)) error {
	var err error
	ImageRefs(raw, func(ref string, set func(string)) {
		if err != nil {
			return
		}
		if id, ok := cache[ref]; ok {
			set(id)
			return
		}
		if st, e := os.Stat(ref); e != nil || st.IsDir() {
			return
		}
		id, e := upload(ref)
		if e != nil {
			err = e
			return
		}
		cache[ref] = id
		set(id)
	})
	return err
}

// FromMaps 把 MCP 收到的 []map[string]any 转成 Parse / Localize 用的 []any。
func FromMaps(in []map[string]any) []any {
	out := make([]any, len(in))
	for i, m := range in {
		out[i] = m
	}
	return out
}

// PointsToRaw 把决策里“要决策的点”（[{question, desc/context?, requirement/req?, approval?, options:[{label, desc, recommended, image}]}]）转成 options 块（R-112、R-433、R-471），
// 之后与其它块一样走 Parse / Localize：每个点就是一个标题为问题的 options 块。
// 支持 desc / context 映射到 Block.Caption（上限 MaxText = 300 字）；requirement / req 映射到 Block.Requirement（规范为 R-x）；
// approval: true 自动生成固定「批准（推荐）/ 拒绝」两项并保留批准语义标记。
func PointsToRaw(points []any) []any {
	out := make([]any, 0, len(points))
	for _, p := range points {
		m, ok := p.(map[string]any)
		if !ok {
			out = append(out, p)
			continue
		}
		b := map[string]any{"type": Options, "title": firstStr(m, "question", "title")}
		if id := str(m["id"]); id != "" {
			b["id"] = id
		}
		if cap := firstStr(m, "desc", "context", "caption"); cap != "" {
			b["caption"] = cap
		}
		if req := firstStr(m, "requirement", "req"); req != "" {
			b["requirement"] = req
		}
		if truthy(m["approval"]) {
			b["approval"] = true
			b["items"] = []any{
				map[string]any{"label": "批准", "recommended": true, "verdict": "approved"},
				map[string]any{"label": "拒绝", "verdict": "rejected"},
			}
		} else {
			b["items"] = list(m, "options", "items")
		}
		out = append(out, b)
	}
	return out
}

// normReqCode 把 "r-12" / "R-12" / "12" 规范为 "R-12"；其它非空写法（如内部 ID 或待 Hub 校验的非法值）去空白后原样保留。
func normReqCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) >= 2 && (s[0] == 'R' || s[0] == 'r') && s[1] == '-' {
		if n, err := strconv.Atoi(s[2:]); err == nil && n > 0 {
			return "R-" + strconv.Itoa(n)
		}
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return "R-" + strconv.Itoa(n)
	}
	return s
}

// jsonKind 给提示用：值是什么类型的 JSON。
func jsonKind(v any) string {
	switch v.(type) {
	case string:
		return "字符串"
	case []any:
		return "数组"
	case nil:
		return "空值"
	case bool:
		return "布尔值"
	case float64, int, int64:
		return "数字"
	}
	return "非对象"
}

// ParsePoints 解析要决策的点：每个点要有问题和至少 2 个选项；不合法的点丢掉并说明。
// 提出决策时不能容忍坏点：调用方（Hub）在 warnings 非空时整条拒绝（R-472）。
func ParsePoints(points []any, resolve Resolver) (out []Block, warnings []string) {
	return parsePoints(points, resolve, nil)
}

func parsePoints(points []any, resolve Resolver, proto ProtoResolver) (out []Block, warnings []string) {
	bs, warns, rejects := parse(PointsToRaw(points), resolve, proto)
	warns = append(warns, rejects...)
	for _, b := range bs {
		if strings.TrimSpace(b.Title) == "" {
			var labels []string
			for _, it := range b.Items {
				labels = append(labels, it.Label)
			}
			warns = append(warns, fmt.Sprintf("选项为「%s」的要决策的点缺少 question，没有保存", strings.Join(labels, " / ")))
			continue
		}
		out = append(out, b)
	}
	repl := strings.NewReplacer(
		"个块（options）", "个要决策的点",
		"个块", "个要决策的点",
		"表达块数量", "要决策的点数量",
		"的标题（title）", "的问题（question）",
		"的说明（caption）", "的说明（desc）",
	)
	for i := range warns {
		warns[i] = repl.Replace(warns[i])
	}
	return out, warns
}

// RejectMessage 超长 / 超限导致整条写入拒绝时的统一错误文案（R-513），列出每一项错在哪与改法。
func RejectMessage(what string, errs []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s有 %d 处超出上限，整条内容没有保存（禁止静默截断），请修改后重提：", what, len(errs))
	for _, e := range errs {
		e = strings.TrimSuffix(strings.TrimSpace(e), "，没有保存")
		sb.WriteString("\n- " + e)
	}
	return sb.String()
}

// PointsRejectMessage 要决策的点有不合格的：整条决策都不保存，逐点说明错在哪（R-472、R-513）。
func PointsRejectMessage(warns []string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "要决策的点有 %d 处不合格，整条决策没有保存，改正后重新提出：", len(warns))
	for _, w := range warns {
		w = strings.TrimSuffix(strings.TrimSpace(w), "，没有保存")
		sb.WriteString("\n- " + w)
	}
	return sb.String()
}
