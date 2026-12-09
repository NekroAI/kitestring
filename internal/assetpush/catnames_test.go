package assetpush

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCategories(t *testing.T) {
	// 旧写法：字符串数组
	keys, names, err := parseCategories(json.RawMessage(`["prop", "vehicle", "prop"]`))
	if err != nil || len(keys) != 2 || names != nil {
		t.Fatalf("字符串数组应照旧可用：%v %v %v", keys, names, err)
	}
	// 对象写法
	keys, names, err = parseCategories(json.RawMessage(`{"vehicle": {}, "prop": {"name": " 道具 ", "subtypes": {"crate": "箱子"}}}`))
	if err != nil || strings.Join(keys, ",") != "prop,vehicle" {
		t.Fatalf("对象写法：%v %v", keys, err)
	}
	if names["prop"].Name != "道具" || names["prop"].Subtypes["crate"] != "箱子" {
		t.Errorf("中文名没读出来：%+v", names)
	}
	if _, ok := names["vehicle"]; ok {
		t.Errorf("没写中文名的类别不该在表里：%+v", names)
	}
	// 没写 categories
	if keys, names, err = parseCategories(nil); err != nil || keys != nil || names != nil {
		t.Errorf("没写应为空：%v %v %v", keys, names, err)
	}
}

func TestParseCategoriesInvalid(t *testing.T) {
	long := strings.Repeat("字", MaxDisplayName+1)
	for name, raw := range map[string]string{
		"不是数组也不是对象":     `"prop"`,
		"类别不是对象":        `{"prop": "道具"}`,
		"name 不是字符串":    `{"prop": {"name": 3}}`,
		"name 换行":       `{"prop": {"name": "道\n具"}}`,
		"name 太长":       `{"prop": {"name": "` + long + `"}}`,
		"subtypes 不是对象": `{"prop": {"subtypes": ["箱子"]}}`,
		"细类名不是字符串":      `{"prop": {"subtypes": {"crate": 1}}}`,
		"细类名太长":         `{"prop": {"subtypes": {"crate": "` + long + `"}}}`,
		"不认识的字段":        `{"prop": {"title": "道具"}}`,
	} {
		_, _, err := parseCategories(json.RawMessage(raw))
		if err == nil {
			t.Errorf("%s 应报错：%s", name, raw)
		}
	}
}

// R-701：旧数组写法不覆盖清空 Hub 已有类别中文名；--categories 保留对象格式中文名；推送报告在未配中文名或用旧数组时明确提示。
func TestCategoryNamesLegacyAndFlag(t *testing.T) {
	dir := fixture(t, `{"id": "core:prop.crate", "category": "prop", "file": "crate.glb"}`, "crate.glb")
	cfgPath := filepath.Join(dir, ConfigFile)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	// 1. 仓库无 .kitestring/assets.json：报告应提示未配置类别中文名，且不置 HasCategoryNames
	p, rep, err := BuildByID(IDOptions{Paths: []string{filepath.Join(dir, "asset.json")}})
	if err != nil {
		t.Fatal(err)
	}
	if p.HasCategoryNames || len(p.CategoryNames) != 0 {
		t.Fatalf("无配置文件时不应覆盖 Hub 类别中文名：has=%v names=%+v", p.HasCategoryNames, p.CategoryNames)
	}
	if txt := ReportText(rep); !strings.Contains(txt, "未配置 .kitestring/assets.json 类别中文名") {
		t.Fatalf("无配置文件时报告应提示配置类别中文名：\n%s", txt)
	}

	// 2. .kitestring/assets.json 使用旧字符串数组写法：不应设 HasCategoryNames=true（防止静默清空 Hub 中文名），报告给明确提示
	if err := os.WriteFile(cfgPath, []byte(`{"categories": ["prop", "vehicle"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, rep, err = BuildByID(IDOptions{Paths: []string{filepath.Join(dir, "asset.json")}})
	if err != nil {
		t.Fatal(err)
	}
	if p.HasCategoryNames || !rep.CatLegacyArray {
		t.Fatalf("旧数组写法不应清空 Hub 中文名：has=%v legacy=%v", p.HasCategoryNames, rep.CatLegacyArray)
	}
	if txt := ReportText(rep); !strings.Contains(txt, "旧数组写法") || !strings.Contains(txt, "不会覆盖 Hub") {
		t.Fatalf("旧数组写法报告应提示：\n%s", txt)
	}

	// 3. --categories 传入对象格式（{"categories": {...}}）应保留中文名
	catObjFile := writeTemp(t, `{"categories": {"prop": {"name": "道具", "subtypes": {"crate": "箱子"}}}}`)
	p, rep, err = BuildByID(IDOptions{Paths: []string{filepath.Join(dir, "asset.json")}, Categories: catObjFile})
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasCategoryNames || p.CategoryNames["prop"].Name != "道具" || p.CategoryNames["prop"].Subtypes["crate"] != "箱子" {
		t.Fatalf("--categories 对象格式应保留中文名：has=%v names=%+v", p.HasCategoryNames, p.CategoryNames)
	}
	if txt := ReportText(rep); !strings.Contains(txt, "类别中文名：1 个类别写了中文名") {
		t.Fatalf("报告应显示带上的类别中文名数量：\n%s", txt)
	}

	// 4. --categories 传入直接对象格式（{"prop": {"name": "道具"}}）也应保留中文名
	catDirectObj := writeTemp(t, `{"prop": {"name": "场景道具"}}`)
	p, _, err = BuildByID(IDOptions{Paths: []string{filepath.Join(dir, "asset.json")}, Categories: catDirectObj})
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasCategoryNames || p.CategoryNames["prop"].Name != "场景道具" {
		t.Fatalf("--categories 直接对象格式应保留中文名：has=%v names=%+v", p.HasCategoryNames, p.CategoryNames)
	}

	// 5. 仓库对象格式配置 + --categories 旧数组覆盖：同样不应清空 Hub 已有中文名
	if err := os.WriteFile(cfgPath, []byte(`{"categories": {"prop": {"name": "道具"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, rep, err = BuildByID(IDOptions{Paths: []string{filepath.Join(dir, "asset.json")}, Categories: writeTemp(t, `["prop"]`)})
	if err != nil {
		t.Fatal(err)
	}
	if p.HasCategoryNames || !rep.CatLegacyArray {
		t.Fatalf("--categories 旧数组写法不应清空 Hub 中文名：has=%v legacy=%v", p.HasCategoryNames, rep.CatLegacyArray)
	}
}
