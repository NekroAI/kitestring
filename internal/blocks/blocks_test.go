package blocks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func decode(t *testing.T, s string) []any {
	t.Helper()
	var v []any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

var known = func(ref string) (File, bool) {
	if strings.HasPrefix(ref, "F") {
		return File{ID: ref, Name: ref + ".png", Mime: "image/png", Size: 1}, true
	}
	return File{}, false
}

func TestParseAllTypes(t *testing.T) {
	raw := decode(t, `[
	 {"type":"checklist","items":[{"criterion":1,"text":"能声明身份","result":"pass","why":"徽章可见","see":"fig1"},{"criterion":2,"result":"需你确认"}]},
	 {"id":"fig1","type":"figure","image":"F1","caption":"图 1"},
	 {"type":"compare","before":"F2","after":{"id":"F3"}},
	 {"type":"flow","mermaid":"flowchart LR; A-->B"},
	 {"type":"metrics","items":[{"label":"e2e","value":2,"unit":"个","trend":[1,"2",3]},{"label":"go test","value":"全过"}]},
	 {"type":"scope","items":[{"module":"hub","count":4},{"module":"daemon","count":2}]},
	 {"type":"options","items":[{"label":"无身份","recommended":true,"image":"F4"},{"label":"降为开发"}]},
	 {"type":"table","columns":["a","b"],"rows":[["1"],["2","3","extra"]]}
	]`)
	bs, warns, rejects := Parse(raw, known)
	if len(warns) != 0 || len(rejects) != 0 {
		t.Fatalf("不该有提示或拒绝：warns=%v rejects=%v", warns, rejects)
	}
	if len(bs) != 8 {
		t.Fatalf("应保存 8 个块，得到 %d", len(bs))
	}
	if bs[0].ID != "b1" || bs[1].ID != "fig1" {
		t.Fatalf("id 应自动编号并保留自定义：%s %s", bs[0].ID, bs[1].ID)
	}
	if bs[0].Items[1].Result != Ask || bs[0].Items[0].See != "fig1" {
		t.Fatalf("清单解析不对：%+v", bs[0].Items)
	}
	if bs[2].After == nil || bs[2].After.ID != "F3" {
		t.Fatalf("compare 的 {id} 写法应能解析")
	}
	if got := bs[4].Items[0]; got.Value != "2" || len(got.Trend) != 3 {
		t.Fatalf("指标解析不对：%+v", got)
	}
	if !bs[6].Items[0].Recommended || bs[6].Items[0].Image == nil {
		t.Fatalf("选项解析不对：%+v", bs[6].Items[0])
	}
	if r := bs[7].Rows; len(r[0]) != 2 || r[1][1] != "3" {
		t.Fatalf("表格行应按列数对齐：%v", r)
	}
	if fs := Files(bs); len(fs) != 4 {
		t.Fatalf("应收集 4 个附件，得到 %d", len(fs))
	}
}

// 写错的块丢掉并说明原因，其余块照常保存。
func TestParseLenient(t *testing.T) {
	raw := decode(t, `[
	 {"type":"chart","data":[1,2]},
	 "not an object",
	 {"title":"无类型"},
	 {"type":"figure","image":"/no/such.png"},
	 {"type":"compare","before":"F1"},
	 {"type":"metrics","items":[{"label":"a","value":1},{"label":"b","value":2},{"label":"c","value":3},{"label":"d","value":4},{"label":"e","value":5}]},
	 {"type":"checklist","items":[{"text":"x","result":"maybe","see":"nope"}]},
	 {"type":"options","items":[{"label":"only one"}]},
	 {"type":"flow","mermaid":"  "}
	]`)
	bs, warns, rejects := Parse(raw, known)
	if len(bs) != 2 || bs[0].Type != Metrics || bs[1].Type != Checklist {
		t.Fatalf("应只保存 metrics 和 checklist，得到 %+v", bs)
	}
	if len(rejects) != 1 || !strings.Contains(rejects[0], "上限 4 项") {
		t.Fatalf("指标超出 4 个应进入 rejects（禁止截断）：%v", rejects)
	}
	if bs[1].Items[0].Result != Ask || bs[1].Items[0].See != "" {
		t.Fatalf("不认识的 result 按 ask，坏 see 去掉：%+v", bs[1].Items[0])
	}
	all := strings.Join(warns, "\n")
	for _, want := range []string{"「chart」不认识", "可用的类型：checklist", "不是对象", "缺少 type", "/no/such.png", "before 和 after", "「maybe」不认识", "see「nope」", "至少要 2 个", "需要 mermaid"} {
		if !strings.Contains(all, want) {
			t.Errorf("提示里缺少「%s」：\n%s", want, all)
		}
	}
}

func TestPayloadText(t *testing.T) {
	raw := decode(t, `[{"type":"checklist","items":[{"text":"能声明身份","result":"pass","why":"徽章可见"},{"criterion":4,"result":"ask"}]}]`)
	p, warns, rejects := ParsePayload(" 会话可以声明身份 ", []string{"看一眼提示词", " "}, "", []string{"修了 --data"}, raw, known)
	if len(warns) != 0 || len(rejects) != 0 || p == nil {
		t.Fatalf("解析失败：warns=%v rejects=%v", warns, rejects)
	}
	if pass, total := p.Score(); pass != 1 || total != 2 {
		t.Fatalf("达标 %d/%d", pass, total)
	}
	want := "会话可以声明身份\n- 能声明身份：达标，徽章可见\n- 验收标准 4：要你看\n要你做的：看一眼提示词\n顺带改动：修了 --data"
	if got := p.Text(); got != want {
		t.Fatalf("纯文本不对：\n%s", got)
	}
	if p, _, _ := ParsePayload("", nil, "", nil, nil, known); p != nil {
		t.Fatal("什么都没写时应返回 nil")
	}
}

func TestEncodeDecode(t *testing.T) {
	bs, _, _ := Parse(decode(t, `[{"type":"flow","mermaid":"graph TD; A-->B"}]`), nil)
	s := Encode(bs)
	got := Decode[[]Block](s)
	if got == nil || len(*got) != 1 || (*got)[0].Mermaid != "graph TD; A-->B" {
		t.Fatalf("往返失败：%s", s)
	}
	if Encode([]Block(nil)) != "" || Decode[[]Block]("") != nil || Decode[[]Block]("{bad") != nil {
		t.Fatal("空值与坏数据应得到空")
	}
}

func TestLocalize(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "a.png")
	if err := os.WriteFile(png, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	q, _ := json.Marshal(png) // Windows 路径里的 \ 要转义
	raw := decode(t, `[{"type":"compare","before":`+string(q)+`,"after":`+string(q)+`},{"type":"figure","image":"F9"},{"type":"options","items":[{"label":"a","image":`+string(q)+`},{"label":"b"}]}]`)
	n := 0
	err := Localize(raw, map[string]string{}, func(p string) (string, error) { n++; return "F1", nil })
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("同一路径应只上传一次，实际 %d 次", n)
	}
	m := raw[0].(map[string]any)
	if m["before"] != "F1" || m["after"] != "F1" || raw[1].(map[string]any)["image"] != "F9" {
		t.Fatalf("路径应换成附件 ID，已有 ID 不动：%v %v", m, raw[1])
	}
	if raw[2].(map[string]any)["items"].([]any)[0].(map[string]any)["image"] != "F1" {
		t.Fatal("选项里的图也要上传")
	}
}

// 决策的要决策的点就是 options 块（R-112）：缺问题、选项不足的点丢掉并说明。
func TestParsePoints(t *testing.T) {
	raw := decode(t, `[
	 {"question":"旧 PM 变成什么？","options":[{"label":"无身份","recommended":true,"image":"F1"},{"label":"降为开发"}]},
	 {"options":[{"label":"甲"},{"label":"乙"}]},
	 {"question":"只有一个","options":[{"label":"唯一"}]}
	]`)
	ps, warns := ParsePoints(raw, known)
	if len(ps) != 1 || ps[0].Type != Options || ps[0].Title != "旧 PM 变成什么？" || !ps[0].Items[0].Recommended || ps[0].Items[0].Image == nil {
		t.Fatalf("要决策的点解析不对：%+v", ps)
	}
	all := strings.Join(warns, "\n")
	if !strings.Contains(all, "「甲 / 乙」的要决策的点缺少 question") || !strings.Contains(all, "第 3 个要决策的点至少要 2 个有效选项") {
		t.Fatalf("提示不对：\n%s", all)
	}
}

// R-433 / R-513：points 支持放宽后的子点说明（上限 600 字）、approval: true 批准型子点混排、最多 6 个选项；超长/超数直接拒绝不静默截断。
func TestParsePointsEnhanced(t *testing.T) {
	widenedTitle := strings.Repeat("题", 100) // 旧上限 60，新上限 120：应完整保留不截断
	widenedLabel := strings.Repeat("选", 75)  // 旧上限 40，新上限 80：应完整保留不截断
	widenedDesc := strings.Repeat("说", 280)  // 旧上限 120，新上限 300：应完整保留不截断
	widenedCap := strings.Repeat("背", 550)   // 旧上限 300，新上限 600：应完整保留不截断
	raw := decode(t, `[
	 {
	  "question":"`+widenedTitle+`",
	  "desc":"`+widenedCap+`",
	  "options":[{"label":"`+widenedLabel+`","desc":"`+widenedDesc+`","recommended":true},{"label":"B"},{"label":"C"},{"label":"D"},{"label":"E"},{"label":"F"}]
	 },
	 {
	  "question":"同步清理历史冷数据？",
	  "context":"预计释放 40% 磁盘空间",
	  "approval":true
	 }
	]`)
	ps, warns := ParsePoints(raw, known)
	if len(warns) != 0 || len(ps) != 2 {
		t.Fatalf("放宽上限内应无警告完整保留：len=%d warns=%v", len(ps), warns)
	}
	if ps[0].Title != widenedTitle || ps[0].Caption != widenedCap || ps[0].Items[0].Label != widenedLabel || ps[0].Items[0].Desc != widenedDesc {
		t.Fatalf("放宽上限内的文本不应被截断：title=%d cap=%d label=%d desc=%d",
			len([]rune(ps[0].Title)), len([]rune(ps[0].Caption)), len([]rune(ps[0].Items[0].Label)), len([]rune(ps[0].Items[0].Desc)))
	}
	if len(ps[0].Items) != 6 || ps[0].Approval {
		t.Fatalf("普通子点应允许 6 个选项且 Approval=false：%+v", ps[0])
	}
	if !ps[1].Approval || ps[1].Caption != "预计释放 40% 磁盘空间" || len(ps[1].Items) != 2 {
		t.Fatalf("批准型子点解析不对：%+v", ps[1])
	}
	if ps[1].Items[0].Label != "批准" || !ps[1].Items[0].Recommended || ps[1].Items[0].Verdict != "approved" ||
		ps[1].Items[1].Label != "拒绝" || ps[1].Items[1].Recommended || ps[1].Items[1].Verdict != "rejected" {
		t.Fatalf("批准型子点自动选项不对：%+v", ps[1].Items)
	}

	// 超长与超选项数必须逐项报错拒绝，不能截断成省略号
	overRaw := decode(t, `[
	 {
	  "question":"`+strings.Repeat("题", MaxBlockTitle+5)+`",
	  "desc":"`+strings.Repeat("背", MaxText+10)+`",
	  "options":[
	   {"label":"`+strings.Repeat("选", MaxOptionLabel+3)+`","desc":"`+strings.Repeat("说", MaxOptionDesc+7)+`"},
	   {"label":"2"},{"label":"3"},{"label":"4"},{"label":"5"},{"label":"6"},{"label":"7"}
	  ]
	 }
	]`)
	_, overWarns := ParsePoints(overRaw, known)
	all := strings.Join(overWarns, "\n")
	for _, want := range []string{
		"第 1 个要决策的点的问题（question）超长（实际 125 字，上限 120 字）",
		"第 1 个要决策的点的说明（desc）超长（实际 610 字，上限 600 字）",
		"第 1 个要决策的点第 1 项的选项名（label）超长（实际 83 字，上限 80 字）：选项名不超过 80 字，细节写进 desc",
		"第 1 个要决策的点第 1 项的选项说明（desc）超长（实际 307 字，上限 300 字）",
		"第 1 个要决策的点的选项超出上限（实际 7 项，上限 6 项）",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("超限报错缺少「%s」：\n%s", want, all)
		}
	}
}

// R-471：points 支持 requirement / req 字段并规范为 R-x 编号；非数字写法保留供 Hub 校验。
func TestParsePointsRequirement(t *testing.T) {
	raw := decode(t, `[
	 {"question":"批准追加验收？","requirement":" r-468 ","approval":true},
	 {"question":"兼容短键 req","req":"469","approval":true},
	 {"question":"纯数字规范","requirement":"012","options":[{"label":"A"},{"label":"B"}]},
	 {"question":"保留内部 ID 或非法值给 Hub 校验","requirement":"bad-ref","approval":true},
	 {"question":"未填继承顶层","approval":true}
	]`)
	ps, warns := ParsePoints(raw, known)
	if len(warns) != 0 || len(ps) != 5 {
		t.Fatalf("解析失败：len=%d warns=%v", len(ps), warns)
	}
	wants := []string{"R-468", "R-469", "R-12", "bad-ref", ""}
	for i, want := range wants {
		if ps[i].Requirement != want {
			t.Errorf("第 %d 个子点 Requirement = %q，want %q", i+1, ps[i].Requirement, want)
		}
	}
}
