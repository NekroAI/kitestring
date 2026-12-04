package assetpush

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// R-586：ks asset push <目录> --docs <命名空间>：每篇文档一件素材，id 是「命名空间:相对路径」，类别 / 细类取前两级目录；
// Markdown 里相对引用的图片一并推送（按路径记下），链接到不在这次推送里的文档时提示。
func TestBuildDocs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "lore")
	writeFiles(t, dir, map[string]string{
		"README.md":              "# 世界观总览\n\n- [北境](势力/北境.md)\n- [精灵](races/elf.md#习俗)\n- [外链](https://example.com/x.md)\n",
		"势力/北境.md":              "# 北境王国\n\n![地图](img/map.png)\n![外链图](https://example.com/a.png)\n回到 [总览](../README.md)，另见 [丢了的](南境.md)。\n```\n[代码里的](不算.md)\n```\n",
		"势力/img/map.png":         "\x89PNG\r\n\x1a\nfake",
		"races/elf.md":           "精灵没有一级标题\n",
		"races/elves/customs.md": "# 习俗\n",
		"maps/world.pdf":         "%PDF-1.4\n%%EOF\n",
		"notes.txt":              "纯文本\n",
		".hidden/x.md":           "# 隐藏\n",
		"bad#1.md":               "# 坏名字\n",
		"img/unused.png":         "x",
	})
	p, rep, err := BuildByID(IDOptions{Paths: []string{dir}, Docs: "lore", Status: "wip"})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Check{}
	for _, c := range rep.Items {
		byID[c.ID] = c
	}
	if len(rep.Items) != 7 {
		t.Fatalf("应找到 7 篇（跳过隐藏目录和图片）：%+v", rep.Items)
	}
	if c := byID["lore:bad#1.md"]; len(c.Errors) == 0 {
		t.Fatalf("文件名不能做 id 的要报错：%+v", c)
	}
	if len(p.Items) != 6 || rep.Bad() != 1 {
		t.Fatalf("合格 6 篇：%d，有错 %d", len(p.Items), rep.Bad())
	}
	items := map[string]protocol.AssetItem{}
	for _, it := range p.Items {
		items[it.Key] = it
		if it.Kind != protocol.AssetDoc {
			t.Fatalf("种类：%+v", it)
		}
	}
	north := items["lore:势力/北境.md"]
	if north.Category != "势力" || north.Name != "北境王国" || len(north.Previews) != 1 || north.Previews[0].View != "势力/img/map.png" || len(north.Meta) != 0 {
		t.Fatalf("北境：%+v", north)
	}
	if c := byID["lore:势力/北境.md"]; len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], "南境.md") {
		t.Fatalf("链接到不在推送里的文档要提示（代码块里的不算）：%+v", c.Warnings)
	}
	if c := byID["lore:README.md"]; c.Category != "lore" || len(c.Warnings) != 0 {
		t.Fatalf("根上的文档类别是目录名，锚点链接解析到文档：%+v", c)
	}
	customs := items["lore:races/elves/customs.md"]
	if customs.Category != "races" || string(customs.Meta) != `{"subtype":"elves"}` || customs.Name != "习俗" {
		t.Fatalf("细类取第二级目录：%+v", customs)
	}
	if items["lore:races/elf.md"].Name != "elf" || items["lore:maps/world.pdf"].Name != "world" || items["lore:notes.txt"].Category != "lore" {
		t.Fatal("没有一级标题时中文名取文件名")
	}
	text := ReportText(rep)
	for _, want := range []string{"文档 · MD", "文档 · PDF", "细类 elves", "带上文档里引用的图片 1 张"} {
		if !strings.Contains(text, want) {
			t.Fatalf("报告里要有「%s」：\n%s", want, text)
		}
	}

	// --category / --id 只推一部分
	p, rep, _ = BuildByID(IDOptions{Paths: []string{dir}, Docs: "lore", OnlyCat: "races"})
	if len(p.Items) != 2 || rep.Filtered != 5 {
		t.Fatalf("--category：%d 篇，过滤 %d", len(p.Items), rep.Filtered)
	}
	// 命名空间不合格、目录里没有文档
	if _, _, err := BuildByID(IDOptions{Paths: []string{dir}, Docs: "Lore"}); err == nil {
		t.Fatal("命名空间要小写")
	}
	empty := t.TempDir()
	if _, _, err := BuildByID(IDOptions{Paths: []string{empty}, Docs: "lore"}); err == nil {
		t.Fatal("没有文档的目录要报错")
	}
	// 不加 --docs 推文档目录：提示加 --docs
	if _, _, err := BuildByID(IDOptions{Paths: []string{dir}}); err == nil || !strings.Contains(err.Error(), "--docs") {
		t.Fatalf("提示加 --docs：%v", err)
	}
}

// 单独写 asset.json 的文档：可改类别、细类、中文名。
func TestAssetJSONDoc(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"north.md":   "# 北境\n",
		"asset.json": `{"id": "lore:factions/north.md", "category": "factions", "subtype": "kingdoms", "file": "north.md", "display": {"name": "北境"}}`,
	})
	p, rep, err := BuildByID(IDOptions{Paths: []string{dir}})
	if err != nil || rep.Bad() != 0 || len(p.Items) != 1 {
		t.Fatalf("%v %+v", err, rep.Items)
	}
	if it := p.Items[0]; it.Kind != protocol.AssetDoc || it.Name != "北境" || rep.Items[0].Subtype != "kingdoms" {
		t.Fatalf("%+v", it)
	}
}
