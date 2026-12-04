package hub

import (
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/assetfmt"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

const testPDF = "%PDF-1.4\n1 0 obj<</Type/Catalog>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"

// R-586：资源库收文档（Markdown、纯文本、PDF）。Hub 按文件名和内容认类型（PDF 看文件头和结尾，文本查不含二进制）；
// 文档 id 是「命名空间:相对路径」，可以有中文；审核、版本、分享和别的素材一样。
func TestPushDocHub(t *testing.T) {
	e := newShareEnv(t)
	e.pushFixture()

	code, mdOut, raw := postAssetFile(t, e.h, "north.md", []byte("# 北境\n\n见 [精灵](../races/elf.md)。\n"))
	if code != 200 || mdOut.Mime != assetfmt.MimeMarkdown {
		t.Fatalf("收 Markdown：%d %s", code, raw)
	}
	code, pdfOut, raw := postAssetFile(t, e.h, "map.pdf", []byte(testPDF))
	if code != 200 || pdfOut.Mime != assetfmt.MimePDF {
		t.Fatalf("收 PDF：%d %s", code, raw)
	}
	if code, _, raw := postAssetFile(t, e.h, "bad.pdf", []byte("%PDF-1.4\ntruncated")); code != 400 || !strings.Contains(raw, "校验不过") {
		t.Fatalf("不完整的 PDF 要拒收：%d %s", code, raw)
	}
	if code, _, _ := postAssetFile(t, e.h, "bin.md", []byte("# x\x00\x01\x02")); code != 400 {
		t.Fatal("含二进制的 .md 要拒收")
	}
	if code, _, _ := postAssetFile(t, e.h, "page.html", []byte("<html><body>hi</body></html>")); code != 400 {
		t.Fatal("HTML 不收")
	}

	md := protocol.AssetFile{ID: mdOut.ID, Name: mdOut.Name, Size: mdOut.Size}
	pdf := protocol.AssetFile{ID: pdfOut.ID, Name: pdfOut.Name, Size: pdfOut.Size}
	res, err := e.h.pushAssets(e.ctx, protocol.AssetPush{ByID: true, Project: "p1", SessionKey: e.dev1, Status: store.AssetWIP, Items: []protocol.AssetItem{
		{Key: "lore:势力/北境.md", Kind: protocol.AssetDoc, Category: "势力", File: &md, Name: "北境"},
		{Key: "lore:maps/world map.pdf", Kind: protocol.AssetDoc, Category: "maps", File: &pdf},
	}})
	if err != nil || len(res.Items) != 2 {
		t.Fatalf("推送文档：%+v %v", res, err)
	}
	if _, err := e.h.pushAssets(e.ctx, protocol.AssetPush{ByID: true, Project: "p1", Items: []protocol.AssetItem{{Key: "core:势力", Kind: protocol.AssetFont, Category: "ui", File: &md}}}); err == nil {
		t.Fatal("别的种类的 id 仍不能有中文")
	}
	if _, err := e.h.pushAssets(e.ctx, protocol.AssetPush{ByID: true, Project: "p1", Items: []protocol.AssetItem{{Key: "lore:x.md", Kind: protocol.AssetImage, Category: "x", File: &md}}}); err == nil {
		t.Fatal("文档不能当图推")
	}
	if _, err := e.h.pushAssets(e.ctx, protocol.AssetPush{Batch: "B1", Project: "p1", Items: []protocol.AssetItem{{Key: "x", Kind: protocol.AssetDoc, Category: "x", File: &md}}}); err == nil {
		t.Fatal("文档只能按素材 id 推送")
	}
	north, err := e.st.FindAsset(e.ctx, "p1", "lore:势力/北境.md")
	if err != nil || north.Kind != protocol.AssetDoc || north.Status != store.AssetWIP || north.Latest.File.Mime != assetfmt.MimeMarkdown {
		t.Fatalf("存下的文档：%+v %v", north.Asset, err)
	}
	if north.Latest.Excerpt != "见 精灵。" {
		t.Fatalf("开头一小段：%q", north.Latest.Excerpt)
	}

	// 内容相同的附件被复用（类型记成别的）也能当文档
	other := e.assetFile("notes.md", "application/octet-stream", []byte("# 南境\n"))
	if _, err := e.h.pushAssets(e.ctx, protocol.AssetPush{ByID: true, Project: "p1", Items: []protocol.AssetItem{{Key: "lore:势力/南境.md", Kind: protocol.AssetDoc, Category: "势力", File: &protocol.AssetFile{ID: other.ID, Name: "南境.md"}}}}); err != nil {
		t.Fatalf("复用的附件按文件名认文档：%v", err)
	}

	// 重推有变记新版本、回到待审；审核和别的素材一样
	code, md2, _ := postAssetFile(t, e.h, "north.md", []byte("# 北境\n\n改过了。\n"))
	if code != 200 {
		t.Fatal("收第二版")
	}
	if _, err := e.h.pushAssets(e.ctx, protocol.AssetPush{ByID: true, Project: "p1", SessionKey: e.dev1, Items: []protocol.AssetItem{
		{Key: "lore:势力/北境.md", Kind: protocol.AssetDoc, Category: "势力", File: &protocol.AssetFile{ID: md2.ID, Name: md2.Name}, Name: "北境"}}}); err != nil {
		t.Fatal(err)
	}
	north, _ = e.st.FindAsset(e.ctx, "p1", "lore:势力/北境.md")
	if north.Version != 2 || north.Status != store.AssetPending {
		t.Fatalf("第二版：%+v", north.Asset)
	}
	e.do(e.owner, "POST", "/api/assets/"+north.Code+"/review", map[string]any{"verdict": "rework", "comment": "补上北境的气候", "version": 2}, nil, 200)
	north, _ = e.st.FindAsset(e.ctx, "p1", "lore:势力/北境.md")
	if north.Status != store.AssetRework || north.Reviews[0].Comment != "补上北境的气候" {
		t.Fatalf("审核：%+v", north.Reviews)
	}

	// 分享：挂类别，访客能看文档并取文件内容（fetch，不算下载）
	v := e.createShare(map[string]any{"name": "设定", "links": []string{"小李"}, "items": []map[string]any{{"kind": "asset_cat", "ref": "p1/势力", "auto": true}}})
	l := linkByName(v, "小李")
	g := e.guest()
	base := "/api/share/" + l.Token
	var got store.AssetDetail
	e.do(g, "GET", base+"/assets/"+north.Code, nil, &got, 200)
	if got.Kind != protocol.AssetDoc || got.Latest == nil || got.Latest.File == nil {
		t.Fatalf("访客看文档：%+v", got.Asset)
	}
	e.do(g, "GET", base+"/files/"+got.Latest.File.ID, nil, nil, 200, "Sec-Fetch-Dest", "empty")
}

func TestCheckDocID(t *testing.T) {
	for id, ok := range map[string]bool{
		"lore:势力/北境.md": true, "lore:maps/world map.pdf": true, "lore:a.md": true,
		"lore:../x.md": false, "lore:.hidden/x.md": false, "lore:a//b.md": false, "Lore:a.md": false, "lore:a/": false, "lore: a.md": false, "lore:a /b.md": false, "lore:a@b.md": false, "a.md": false,
	} {
		if got := protocol.CheckDocID(id) == ""; got != ok {
			t.Errorf("CheckDocID(%q) = %v，应为 %v（%s）", id, got, ok, protocol.CheckDocID(id))
		}
	}
}
