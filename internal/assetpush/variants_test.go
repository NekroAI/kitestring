package assetpush

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// R-380：非默认变体各推一条（排在素材后面），带自己的文件和预览图；预览图也能按「<名字>@<变体名>__<机位>.png」归属；
// 变体有错时报在变体上；所属的素材有错时变体也不推。
func TestBuildVariants(t *testing.T) {
	dir := fixture(t, `{"assets": [
	    {"id": "core:weapon.carbine", "category": "weapon", "batches": ["G20"], "license": "CC0", "lod": 2,
	     "default_variant": "base",
	     "variants": {"base": {"files": {"model": "carbine.glb"}}, "desert": {"file": "carbine_desert.glb", "previews": [{"path": "shots/desert.png", "view": "front"}], "license": "自有"},
	                  "snow": {"file": "carbine_snow.glb"}, "bad name": {"file": "carbine.glb"}, "ghost": {"file": "nope.glb"}}},
	    {"id": "core:weapon.pistol", "category": "weapon", "variants": [{"name": "default", "file": "pistol.glb"}, {"name": "gold", "file": "pistol_gold.glb"}]},
	    {"id": "core:weapon.broken", "category": "weapon", "file": "missing.glb", "variants": {"default": {}, "x": {"file": "pistol.glb"}}}
	  ]}`,
		"carbine.glb", "carbine_desert.glb", "carbine_snow.glb", "pistol.glb", "pistol_gold.glb", "shots/desert.png", "previews/carbine@snow__side.png")
	p, rep, err := BuildByID(IDOptions{Paths: []string{filepath.Join(dir, "asset.json")}, SkipInvalid: true})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, it := range p.Items {
		keys = append(keys, it.Key)
	}
	want := []string{"core:weapon.carbine", "core:weapon.carbine@desert", "core:weapon.carbine@snow", "core:weapon.pistol", "core:weapon.pistol@gold"}
	if !slices.Equal(keys, want) {
		t.Fatalf("推送条目：%v，应为 %v\n%s", keys, want, ReportText(rep))
	}
	main, desert, snow := p.Items[0], p.Items[1], p.Items[2]
	if main.Variant != "base" || main.Parent != "" || filepath.Base(main.File.Path) != "carbine.glb" {
		t.Fatalf("素材本身是默认变体：%+v", main)
	}
	if desert.Parent != "core:weapon.carbine" || desert.Variant != "desert" || desert.License != "自有" || desert.Category != "weapon" || !slices.Equal(desert.Batches, []string{"G20"}) || string(desert.Meta) != string(main.Meta) {
		t.Fatalf("变体沿用素材的类别、批次、项目字段，许可可覆盖：%+v", desert)
	}
	if len(desert.Previews) != 1 || desert.Previews[0].View != "front" || len(snow.Previews) != 1 || snow.Previews[0].View != "side" || snow.License != "CC0" {
		t.Fatalf("变体的预览图：desert %+v，snow %+v", desert.Previews, snow.Previews)
	}
	errs := map[string][]string{}
	for _, c := range rep.Items {
		errs[c.ID] = c.Errors
	}
	if len(errs["core:weapon.carbine@ghost"]) == 0 || len(errs["core:weapon.carbine 的第 1 个变体"]) == 0 {
		t.Fatalf("有错的变体要报出来：%v", errs)
	}
	if len(errs["core:weapon.broken"]) == 0 || len(errs["core:weapon.broken@x"]) == 0 {
		t.Fatalf("所属素材有错时变体也不推：%v", errs)
	}
}

func TestParseSupersedeMap(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []SupersedePair
		bad  bool
	}{
		{in: "# 迁移\nG11e1/carbine  core:weapon.carbine\nA-12\tcore:weapon.carbine@desert\nA-13 → core:x\n", want: []SupersedePair{{"G11e1/carbine", "core:weapon.carbine"}, {"A-12", "core:weapon.carbine@desert"}, {"A-13", "core:x"}}},
		{in: `{"b": "core:b", "a": "core:a"}`, want: []SupersedePair{{"b", "core:b"}, {"a", "core:a"}}},
		{in: `[{"old": "A-1", "new": "core:a"}]`, want: []SupersedePair{{"A-1", "core:a"}}},
		{in: "A-1\n", bad: true},
		{in: `[{"old": "A-1"}]`, bad: true},
		{in: "  ", bad: true},
	} {
		got, err := ParseSupersedeMap(c.in)
		if c.bad != (err != nil) || !slices.Equal(got, c.want) {
			t.Errorf("%q：%v %v", c.in, got, err)
		}
	}
}

// R-701：variantSpec 支持独立中文短名（label）与差异说明（note）；推送报告检测同名系散落的独立 asset.json。
func TestVariantLabelNoteAndScatteredWarning(t *testing.T) {
	dir := fixture(t, `{"assets": [
	  {"id": "core:vehicle.drone", "category": "vehicle", "display": {"name": "C-2 货运无人机"},
	   "budget": {"triangles": 1200, "max_triangles": 1500}, "size": [1.2, 0.4, 1.2],
	   "variants": {
	     "default": {"label": "标准涂装", "note": "工业灰标准货舱", "file": "drone.glb"},
	     "desert": {"label": "沙漠涂装", "note": "沙色迷彩与防尘进气口", "file": "drone_desert.glb", "triangles": 1280, "size": [1.25, 0.42, 1.2]},
	     "badnote": {"label": "坏\n名", "note": "正常", "file": "drone_desert.glb"}
	   }},
	  {"id": "core:vehicle.drone_heavy", "category": "vehicle", "display": {"name": "重载款"}, "file": "drone_heavy.glb"}
	]}`, "drone.glb", "drone_desert.glb", "drone_heavy.glb")
	p, rep, err := BuildByID(IDOptions{Paths: []string{filepath.Join(dir, "asset.json")}, SkipInvalid: true})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]int{}
	for i, it := range p.Items {
		by[it.Key] = i
	}
	main := p.Items[by["core:vehicle.drone"]]
	desert := p.Items[by["core:vehicle.drone@desert"]]
	if main.VariantLabel != "标准涂装" || main.VariantNote != "工业灰标准货舱" {
		t.Fatalf("默认变体应保留 label / note：%+v", main)
	}
	if desert.VariantLabel != "沙漠涂装" || desert.VariantNote != "沙色迷彩与防尘进气口" || desert.Triangles != 1280 || desert.Budget != 1500 || len(desert.Size) != 3 {
		t.Fatalf("子变体应保留独立 label / note / 指标：%+v", desert)
	}
	var badErr, heavyWarn bool
	for _, c := range rep.Items {
		if c.ID == "core:vehicle.drone@badnote" && strings.Contains(strings.Join(c.Errors, " "), "label") {
			badErr = true
		}
		if c.ID == "core:vehicle.drone_heavy" && strings.Contains(strings.Join(c.Warnings, " "), "同名系的独立条目") {
			heavyWarn = true
		}
	}
	if !badErr {
		t.Fatalf("label 含换行应报错：\n%s", ReportText(rep))
	}
	if !heavyWarn {
		t.Fatalf("同名系散落独立 asset.json 应提示合并进 variants：\n%s", ReportText(rep))
	}
	if txt := ReportText(rep); !strings.Contains(txt, "变体「沙漠涂装」") || !strings.Contains(txt, "差异：沙色迷彩与防尘进气口") {
		t.Fatalf("报告应列出变体中文短名与差异说明：\n%s", txt)
	}
}
