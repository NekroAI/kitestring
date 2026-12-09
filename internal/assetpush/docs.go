package assetpush

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/NekroAI/kitestring/internal/assetfmt"
	"github.com/NekroAI/kitestring/internal/protocol"
)

// 文档素材（R-586）：ks asset push <目录> --docs <命名空间> 把目录里的 Markdown、纯文本和 PDF 逐篇推成素材。
//   - 素材 id 是「命名空间:相对路径」（如 lore:势力/北境.md），网页按它解析文档间的相对链接；
//   - 类别、细类默认取前两级目录（势力/北境/王都.md → 类别「势力」、细类「北境」），放在目录根上的文档类别是目录名；
//   - Markdown 里用相对路径引用的图片（![](img/map.png)）一并推送，挂在这篇文档上，网页按路径显示；
//   - 中文名取 Markdown 的第一个一级标题，没有时取文件名（去扩展名）。
// 推送后和其它素材一样待审（--status wip 制作中、--baseline 申请标为已在用），重推有变记新版本。

// DocsHelp 是 ks asset help 里文档目录的写法。
const DocsHelp = `文档（R-586）：ks asset push <目录> --docs <命名空间>，目录里的 .md / .markdown / .txt / .pdf 每篇是一件素材。
  素材 id 是「命名空间:相对路径」（如 lore:factions/north.md；文件名可以是中文）；类别取第一级目录、细类取第二级目录，
  放在目录根上的文档类别是目录名。中文名取 Markdown 的第一个一级标题，没有时取文件名。
  Markdown 之间的相对链接（[北境](../factions/north.md)、[章节](north.md#历史)）在网页上点了直接跳到那篇；
  用相对路径引用的图片（![](img/map.png)）一并推送、在文档里显示。链接到的文档不在这次推送里时提示。
  推送后待审；设定资料可加 --status wip（制作中）或 --baseline（申请标为已在用）。重推有变的记新版本，删掉的文件不会自动删除素材。
  只想改某一篇的类别、细类或中文名时，单独写一个 asset.json：{"id": "lore:factions/north.md", "category": "...", "subtype": "...", "file": "north.md"}。`

// docExts：文档的扩展名（值是种类标签）。
var docLabel = map[string]string{".md": "MD", ".markdown": "MD", ".txt": "TXT", ".pdf": "PDF"}

// IsDocFile：按扩展名是不是文档。
func IsDocFile(file string) bool { return docLabel[strings.ToLower(filepath.Ext(file))] != "" }

var (
	mdImageRe = regexp.MustCompile(`!\[[^\]]*\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)
	mdLinkRe  = regexp.MustCompile(`(?:^|[^!])\[[^\]]*\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)
	mdH1Re    = regexp.MustCompile(`^#\s+(.+?)\s*#*\s*$`)
)

// checkDocFile 校验文档主文件：PDF 查文件头与结尾，文本查是文字；不是 UTF-8 时提示。
func checkDocFile(file string, c *Check) {
	mime := assetfmt.DocExts[strings.ToLower(filepath.Ext(file))]
	b, err := os.ReadFile(file)
	if err != nil {
		c.Errors = append(c.Errors, "读不到文档 "+filepath.Base(file)+"："+err.Error())
		return
	}
	if err := assetfmt.DocBytes(b, mime); err != nil {
		c.Errors = append(c.Errors, "文档 "+filepath.Base(file)+" 校验不过："+err.Error())
		return
	}
	if mime != assetfmt.MimePDF && !assetfmt.IsUTF8(b) {
		c.Warnings = append(c.Warnings, "文档 "+filepath.Base(file)+" 不是 UTF-8，网页按 GB18030 解码；乱码时请转成 UTF-8")
	}
}

// localRef 把 Markdown 里写的地址整理成相对路径：外链、站内绝对路径、纯锚点返回空；去掉 #锚点和 ?查询，解开 %xx。
func localRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "//") {
		return ""
	}
	if u, err := url.Parse(ref); err == nil && u.Scheme != "" {
		return ""
	}
	if i := strings.IndexAny(ref, "#?"); i >= 0 {
		ref = ref[:i]
	}
	if s, err := url.PathUnescape(ref); err == nil {
		ref = s
	}
	return ref
}

// joinRel 把 Markdown 里的相对路径接到文档所在目录（都是 / 分隔、相对推送目录）；跑出推送目录时返回空。
func joinRel(docRel, ref string) string {
	p := path.Clean(path.Join(path.Dir(docRel), ref))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return ""
	}
	return p
}

// mdRefs 取 Markdown 正文里的图片和链接（跳过 ``` 代码块）。
func mdRefs(text string) (images, links []string, title string) {
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	fence := false
	for sc.Scan() {
		line := sc.Text()
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if title == "" {
			if m := mdH1Re.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				title = strings.TrimSpace(m[1])
			}
		}
		for _, m := range mdImageRe.FindAllStringSubmatch(line, -1) {
			images = append(images, m[1])
		}
		for _, m := range mdLinkRe.FindAllStringSubmatch(line, -1) {
			links = append(links, m[1])
		}
	}
	return images, links, title
}

// docName：中文名——Markdown 的第一个一级标题（去掉行内标记），没有时取文件名（去扩展名）；超长、换行的不用。
func docName(title, file string) string {
	title = strings.NewReplacer("**", "", "__", "", "`", "").Replace(title)
	title = strings.TrimSpace(title)
	if title != "" && len([]rune(title)) <= MaxDisplayName {
		return title
	}
	stem := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	if len([]rune(stem)) <= MaxDisplayName {
		return stem
	}
	return ""
}

type docFile struct {
	abs, rel string // 本机路径；相对推送目录的路径（/ 分隔）
	root     string // 推送目录
}

// findDocs 在目录里找文档（跳过隐藏目录、隐藏文件和 node_modules），按相对路径排序。
func findDocs(dir string) ([]docFile, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	var out []docFile
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".") && p != root {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !IsDocFile(p) {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out = append(out, docFile{abs: p, rel: filepath.ToSlash(rel), root: root})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, err
}

// buildDocs 是 BuildByID 的文档目录写法（o.Docs 是命名空间）：每篇一件素材，逐件校验并报告。
func buildDocs(o IDOptions) (protocol.AssetPush, Report, error) {
	p := protocol.AssetPush{ByID: true, Status: o.Status, Project: o.Project, Requirement: o.Requirement, SessionKey: o.SessionKey, Branch: o.Branch, Commit: o.Commit}
	rep := Report{Paths: o.Paths, Items: []Check{}}
	ns := strings.TrimSpace(o.Docs)
	if msg := protocol.CheckDocID(ns + ":x"); msg != "" {
		return p, rep, fmt.Errorf("--docs 的命名空间「%s」不合格：只能用小写字母、数字和 _ . -，且以字母或数字开头", ns)
	}
	if len(o.Paths) == 0 {
		return p, rep, errors.New("要给放着文档的目录")
	}
	var docs []docFile
	for _, d := range o.Paths {
		st, err := os.Stat(d)
		if err != nil {
			return p, rep, fmt.Errorf("读不到 %s：%w", d, err)
		}
		if !st.IsDir() {
			return p, rep, fmt.Errorf("--docs 要给目录：%s", d)
		}
		found, err := findDocs(d)
		if err != nil {
			return p, rep, err
		}
		if len(found) == 0 {
			return p, rep, fmt.Errorf("%s 下面没有文档（.md、.markdown、.txt、.pdf）", d)
		}
		docs = append(docs, found...)
	}
	first := docs[0].root
	cfg, err := findConfig(first, gitRoot(first))
	if err != nil {
		return p, rep, err
	}
	rep.Config = cfg.path
	rep.Categories, rep.CatSource, rep.CatLegacyArray = cfg.Categories, cfg.path, cfg.CatLegacyArray
	if cfg.path != "" && cfg.CatObject {
		p.HasCategoryNames, p.CategoryNames = true, cfg.Names
		rep.CategoryNames = cfg.Names
	}
	if o.Categories != "" {
		keys, names, isObj, isArr, err := loadCategories(o.Categories)
		if err != nil {
			return p, rep, err
		}
		rep.Categories, rep.CatSource, rep.CatLegacyArray = keys, o.Categories, isArr
		if isObj {
			p.HasCategoryNames, p.CategoryNames = true, names
			rep.CategoryNames = names
		} else {
			p.HasCategoryNames, p.CategoryNames = false, nil
			rep.CategoryNames = nil
		}
	}
	batches := cleanList([]string{o.Batch})
	ids := map[string]bool{}
	for _, d := range docs {
		ids[ns+":"+d.rel] = true
	}
	byLower := map[string]string{}
	for _, d := range docs {
		id := ns + ":" + d.rel
		segs := strings.Split(d.rel, "/")
		cat, sub := filepath.Base(d.root), ""
		if len(segs) >= 2 {
			cat = segs[0]
		}
		if len(segs) >= 3 {
			sub = segs[1]
		}
		if !matchID(o.OnlyID, id) || o.OnlyCat != "" && cat != o.OnlyCat {
			rep.Filtered++
			continue
		}
		c := Check{ID: id, Source: d.abs, Category: cat, Subtype: sub, Kind: protocol.AssetDoc, File: d.rel, Batches: batches}
		if msg := protocol.CheckDocID(id); msg != "" {
			c.Errors = append(c.Errors, "素材 id "+msg+"（id 照抄相对路径，请改文件名或目录名）")
		} else if prev, ok := byLower[strings.ToLower(id)]; ok {
			c.Errors = append(c.Errors, "和 "+prev+" 只差大小写，Windows 上会同名")
		} else {
			byLower[strings.ToLower(id)] = id
			if msg := winPathProblem(d.rel); msg != "" {
				c.Errors = append(c.Errors, "路径"+msg)
			}
		}
		if msg := checkCategory(cat, rep.Categories); msg != "" {
			c.Errors = append(c.Errors, msg)
		}
		checkDocFile(d.abs, &c)
		it := protocol.AssetItem{Key: id, Kind: protocol.AssetDoc, Category: cat, Batches: batches, File: &protocol.AssetFile{Path: d.abs, Name: filepath.Base(d.abs)}}
		if sub != "" {
			it.Meta, _ = json.Marshal(map[string]string{"subtype": sub})
		}
		title := ""
		if docLabel[strings.ToLower(filepath.Ext(d.abs))] == "MD" && len(c.Errors) == 0 {
			b, _ := os.ReadFile(d.abs)
			images, links, h1 := mdRefs(string(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})))
			title = h1
			seen := map[string]bool{}
			for _, ref := range images {
				r := localRef(ref)
				if r == "" {
					continue
				}
				rel := joinRel(d.rel, r)
				abs := filepath.Join(d.root, filepath.FromSlash(rel))
				switch st, err := os.Stat(abs); {
				case rel == "":
					c.Warnings = append(c.Warnings, "图片 "+ref+" 在推送目录外面，没有带上")
				case err != nil || st.IsDir():
					c.Warnings = append(c.Warnings, "图片 "+ref+" 找不到")
				case !imageExt[strings.ToLower(filepath.Ext(abs))]:
					c.Warnings = append(c.Warnings, "图片 "+ref+" 不是 PNG、JPEG、WebP 或 GIF，没有带上")
				case seen[rel]:
				default:
					seen[rel] = true
					it.Previews = append(it.Previews, protocol.AssetFile{Path: abs, Name: filepath.Base(abs), View: rel})
				}
			}
			for _, ref := range links {
				r := localRef(ref)
				if r == "" || !IsDocFile(r) {
					continue
				}
				if rel := joinRel(d.rel, r); rel == "" || !ids[ns+":"+rel] {
					c.Warnings = append(c.Warnings, "链接 "+ref+" 指向的文档不在这次推送里，网页上点不开")
				}
			}
			if n := len(it.Previews); n > 0 {
				c.Hints = append(c.Hints, fmt.Sprintf("带上文档里引用的图片 %d 张", n))
			}
		}
		it.Name = docName(title, d.abs)
		c.Name = it.Name
		rep.Items = append(rep.Items, c)
		if len(c.Errors) == 0 {
			p.Items = append(p.Items, it)
		}
	}
	if p.Branch == "" || p.Commit == "" {
		br, cm := gitHead(first)
		if p.Branch == "" {
			p.Branch = br
		}
		if p.Commit == "" {
			p.Commit = cm
		}
	}
	return p, rep, nil
}
