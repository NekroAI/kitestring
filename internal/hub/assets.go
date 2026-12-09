package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/assetfmt"
	"github.com/NekroAI/kitestring/internal/audiometa"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 资源库（R-351）第 2 步：数据与推送。
//
// 推送分三步，都由 daemon 发起（CLI / MCP 只把本机路径交给 daemon，见 internal/daemon/assets.go）：
//  1. POST /api/agent/assets/have：给出 sha256 列表，返回 Hub 已有的附件，这些不再重传（按 sha256 去重）；
//  2. POST /api/agent/assets/files：逐个传缺的文件（multipart 字段 file）；GLB 按设置里单独的上限，图片按图片上限；
//  3. POST /api/agent/assets/push：提交这一批（文件写成附件 ID），按 push_id 幂等。
//
// 文件和其它附件一样放在附件目录（R-353，可指定到外置硬盘）；目录不可用时三步都返回 503 和原因，不收。
// 网页（第 3 步）读 GET /api/assets、GET /api/assets/{ref}；文件本身走 /api/files/{id}。

const glbMime = "model/gltf-binary"

// svgMime / svgCSP：SVG 素材（R-387）的类型和返回它时带的内容安全策略（sandbox 不含 allow-scripts，script-src 落到 default-src 'none'）。
const (
	svgMime = assetfmt.MimeSVG
	svgCSP  = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:"
)

func (u UploadLimits) glbBytes() int64 {
	v := u.GLBMB
	if v <= 0 {
		v = defaultGLBMB
	}
	return int64(min(v, maxUploadMB)) << 20
}

// assetFileMime 认资源库收的文件：GLB（文件头 glTF）、图片、音效（OGG / WAV，R-381）、字体（TTF / OTF / WOFF2）或 SVG（R-387）；别的返回空。
// 字体和 SVG 这里只按开头认，存下后再用 checkAssetFile 完整校验。
func assetFileMime(head []byte) string {
	if len(head) >= 4 && bytes.Equal(head[:4], []byte("glTF")) {
		return glbMime
	}
	if m := audiometa.Mime(head); m != "" {
		return m
	}
	if m := assetfmt.FontMime(head); m != "" {
		return m
	}
	if assetfmt.LooksSVG(head) {
		return assetfmt.MimeSVG
	}
	if m := sniff(head); protocol.IsImage(m) {
		return m
	}
	return ""
}

// checkAssetFile 完整校验存下的字体 / SVG（R-387）：字体查表目录，SVG 查是根元素为 <svg> 的 XML；别的类型不查。
func checkAssetFile(path, mime string) error {
	switch {
	case assetfmt.IsFontMime(mime):
		_, err := assetfmt.Font(path)
		return err
	case mime == assetfmt.MimeSVG:
		_, err := assetfmt.SVGFile(path)
		return err
	case assetfmt.IsDocMime(mime): // 文档（R-586）：PDF 查文件头与结尾，文本查不含二进制内容
		return assetfmt.Doc(path, mime)
	}
	return nil
}

// docFileOK：已存的附件按文件名 name 能不能当文档（R-586）——内容同 sha256 的附件被复用时，原来记的类型可能不是文档类型。
func (h *Hub) docFileOK(name, fileID string) error {
	b, err := os.ReadFile(h.readPath(fileID))
	if err != nil {
		return err
	}
	m := assetfmt.DocMime(name, b[:min(len(b), 512)])
	if m == "" {
		return errors.New("不是文档")
	}
	return assetfmt.DocBytes(b, m)
}

// docExcerpt：文档开头一小段（R-586），图片墙封面用；只读文件开头 64KB，读不到时为空。
func (h *Hub) docExcerpt(name string, f store.FileRef) string {
	fh, err := os.Open(h.readPath(f.ID))
	if err != nil {
		return ""
	}
	defer fh.Close()
	b, _ := io.ReadAll(io.LimitReader(fh, 64<<10))
	m := f.Mime
	if !assetfmt.IsDocMime(m) {
		m = assetfmt.DocMime(name, b[:min(len(b), 512)])
	}
	return assetfmt.DocExcerpt(b, m)
}

// isAssetImage：独立的图的主文件——能直接显示的图片，或 SVG（R-387，网页上只用 <img> 加载）。
func isAssetImage(mime string) bool { return protocol.IsImage(mime) || mime == assetfmt.MimeSVG }

// storageGate 检查附件目录（R-353），不可用时返回 503 和原因。
func (h *Hub) storageGate() error {
	if err := h.checkFiles(); err != nil {
		return huma.Error503ServiceUnavailable("资源库暂不收素材：" + err.Error())
	}
	return nil
}

type assetFileOut struct {
	store.FileRef
	Reused bool `json:"reused" doc:"Hub 已有同样内容的文件，没有另存一份"`
}

// handleAssetFile 接收资源库的一个文件（multipart 字段 file）。同样内容（sha256 与类型都相同）的已有附件直接返回，不另存。
func (h *Hub) handleAssetFile(w http.ResponseWriter, r *http.Request) {
	if err := h.checkFiles(); err != nil {
		h.noteStorageWaiter(sessionKeyFromReq(r))
		writeErr(w, http.StatusServiceUnavailable, "资源库暂不收素材："+err.Error())
		return
	}
	set, err := h.Settings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	maxImage, _, maxFile := set.Upload.bytes()
	maxGLB := set.Upload.glbBytes()
	tooBig := func(mime string) string {
		switch {
		case mime == glbMime:
			return fmt.Sprintf("GLB 模型不能超过 %d MB（可在设置里调整）", maxGLB>>20)
		case audiometa.IsAudioMime(mime):
			return fmt.Sprintf("音效不能超过 %d MB（按设置里的其他文件上限）", maxFile>>20)
		case assetfmt.IsFontMime(mime):
			return fmt.Sprintf("字体不能超过 %d MB（按设置里的其他文件上限）", maxFile>>20)
		case assetfmt.IsDocMime(mime):
			return fmt.Sprintf("文档不能超过 %d MB（按设置里的其他文件上限）", maxFile>>20)
		}
		return fmt.Sprintf("图片不能超过 %d MB（可在设置里调整）", maxImage>>20)
	}
	r.Body = http.MaxBytesReader(w, r.Body, max(maxImage, maxGLB, maxFile)+1<<20)
	f, hdr, err := r.FormFile("file")
	if err != nil {
		var mb *http.MaxBytesError
		if errors.As(err, &mb) {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("文件太大：GLB 模型不能超过 %d MB、图片 %d MB（可在设置里调整）", maxGLB>>20, maxImage>>20))
			return
		}
		writeErr(w, http.StatusBadRequest, "没有收到文件")
		return
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	typ := assetFileMime(head)
	if typ == "" {
		typ = assetfmt.DocMime(hdr.Filename, head) // 文档（R-586）：PDF 看文件头，Markdown / 纯文本按扩展名再查是文字
	}
	if typ == "" {
		writeErr(w, http.StatusBadRequest, "资源库只收 GLB 模型、图片（PNG、JPEG、WebP、GIF、SVG）、音效（OGG、WAV）、字体（TTF、OTF、WOFF2）和文档（MD、TXT、PDF）："+filepath.Base(hdr.Filename))
		return
	}
	limit := maxImage
	switch {
	case typ == glbMime:
		limit = maxGLB
	case audiometa.IsAudioMime(typ), assetfmt.IsFontMime(typ), assetfmt.IsDocMime(typ):
		limit = maxFile
	}
	tmp, err := os.CreateTemp(h.filesDir, "upload-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, sum), io.MultiReader(bytes.NewReader(head), io.LimitReader(f, limit+1)))
	tmp.Close()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "读取文件失败")
		return
	}
	if size > limit {
		writeErr(w, http.StatusRequestEntityTooLarge, filepath.Base(hdr.Filename)+"："+tooBig(typ))
		return
	}
	if err := checkAssetFile(tmp.Name(), typ); err != nil {
		writeErr(w, http.StatusBadRequest, filepath.Base(hdr.Filename)+" 校验不过："+err.Error())
		return
	}
	sha := hex.EncodeToString(sum.Sum(nil))
	w.Header().Set("Content-Type", "application/json")
	if old, err := h.store.FileBySHA(r.Context(), sha, typ); err == nil && fileExists(h.readPath(old.ID)) {
		_ = json.NewEncoder(w).Encode(assetFileOut{FileRef: old, Reused: true})
		return
	}
	name := filepath.Base(hdr.Filename)
	if name == "." || name == "/" || name == "" {
		name = "asset" + protocol.MediaExt(typ)
	}
	d, _ := deviceFrom(r.Context())
	ref, err := h.store.CreateFile(r.Context(), name, typ, sha, size, "device:"+d.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.Rename(tmp.Name(), h.filePath(ref.ID)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(assetFileOut{FileRef: ref})
}

type assetHaveIn struct {
	SessionHeader string `header:"X-KS-Session" doc:"调用方会话键（可选，用于附件目录恢复后通知重试）"`
	Body          struct {
		SHA256 []string `json:"sha256" maxItems:"2000" doc:"要查的文件 sha256"`
	}
}

type assetHaveOut struct {
	Body struct {
		Files map[string]store.FileRef `json:"files" doc:"Hub 已有的文件：sha256 → 附件"`
	}
}

type assetPushIn struct {
	Body protocol.AssetPush
}

type assetPushOut struct {
	Body protocol.AssetPushResult
}

// AssetListView 是资源库列表。
type AssetListView struct {
	Assets   []store.Asset     `json:"assets"`
	Facets   store.AssetFacets `json:"facets" doc:"这个项目全部素材的批次、类别和各状态数量（不受筛选影响）"`
	Statuses []string          `json:"statuses" doc:"素材状态全集，按展示顺序"`
	Total    int               `json:"total" doc:"符合筛选的素材总数（R-391；Assets 可能只是其中一页）"`
}

type assetListIn struct {
	Project    string `query:"project" doc:"项目 ID；不写列出全部项目"`
	ProjectID  string `query:"project_id" doc:"单个项目 ID（同 project，R-510）"`
	ProjectIDs string `query:"project_ids" doc:"多个项目 ID（逗号分隔，R-510）"`
	SpaceID    string `query:"space_id" doc:"工作空间 ID（R-510）"`
	Batch      string `query:"batch"`
	Category   string `query:"category"`
	Status     string `query:"status" enum:"wip,pending,approved,rework,"`
	Kind       string `query:"kind" enum:"part,image,audio,font,doc,"`
	Q          string `query:"q" doc:"R-400：关键字，按素材 id 和中文名找（不分大小写）"`
	ID         string `query:"id" doc:"R-376：素材 id（如 core:weapon.carbine）或编号 A-x；末尾带 * 按前缀查（如 core:weapon.*）"`
	SessionKey string `query:"session_key" doc:"Agent 用：不写 project 时列会话所在项目"`
	CwdRemote  string `query:"cwd_remote" doc:"Agent 用：当前目录的 git remote；不写 project 时先按它找项目，找不到再按会话所在项目（R-391）"`
	Limit      int    `query:"limit" minimum:"0" doc:"R-391：最多返回几条，0 或不写不限"`
	Offset     int    `query:"offset" minimum:"0" doc:"R-391：跳过前几条（分页）"`
	Sort       string `query:"sort" enum:"recent,name,seq," doc:"R-410：recent 最近更新在前（最新版本的推送时间，变体算进素材本身）/ name 名称自然排序 / seq 编号（推送先后）；不写按批次、编号"`
}

type assetListOut struct{ Body AssetListView }

type assetGetOut struct{ Body store.AssetDetail }

type agentAssetGetIn struct {
	Ref        string `path:"ref" doc:"编号 A-x、素材 ID 或素材 id（如 core:weapon.carbine）"`
	Project    string `query:"project" doc:"项目名或 ID：按素材 id 找时限定项目"`
	SessionKey string `query:"session_key" doc:"不写 project 时按会话所在项目找"`
	CwdRemote  string `query:"cwd_remote" doc:"当前目录的 git remote（R-391）"`
}

// agentAssetProject 决定 Agent 查询资源库时看哪个项目（R-391）：
// --project（项目名、ID 或 git remote）> 当前目录的 git remote 对应的项目 > 会话所在项目；都没有返回空（全部项目）。
// 会话所在项目排在目录之后：会话可能是在别的项目里启动、再进到这个目录干活的。
func (h *Hub) agentAssetProject(ctx context.Context, project, cwdRemote, sessionKey string) (string, error) {
	if q := strings.TrimSpace(project); q != "" {
		p, err := h.findProject(ctx, q, "未查询素材")
		if err != nil {
			return "", huma.Error400BadRequest(err.Error())
		}
		return p.ID, nil
	}
	if q := strings.TrimSpace(cwdRemote); q != "" {
		if p, err := h.findProject(ctx, q, ""); err == nil {
			return p.ID, nil
		}
	}
	if sessionKey != "" {
		if x, err := h.store.GetSession(ctx, sessionKey); err == nil {
			return x.ProjectID, nil
		}
	}
	return "", nil
}

type assetSummaryOut struct {
	Body protocol.AssetSummary
}

func (h *Hub) listAssets(ctx context.Context, in *assetListIn, project string) (*assetListOut, error) {
	pids, restricted, err := h.resolveScopeProjects(ctx, project, in.ProjectIDs, in.SpaceID)
	if err != nil {
		return nil, err
	}
	out := &assetListOut{}
	out.Body.Statuses = store.AssetStatuses
	if restricted && len(pids) == 0 {
		out.Body.Assets = []store.Asset{}
		out.Body.Facets = store.AssetFacets{Batches: []string{}, Categories: []string{}, Counts: map[string]int{}, CategoryCounts: map[string]int{}}
		for _, st := range store.AssetStatuses {
			out.Body.Facets.Counts[st] = 0
		}
		return out, nil
	}
	f := store.AssetFilter{ProjectIDs: pids, Batch: in.Batch, Category: in.Category, Status: in.Status, Kind: in.Kind, ID: in.ID, Q: in.Q, Sort: in.Sort}
	if out.Body.Total, err = h.store.CountAssets(ctx, f); err != nil {
		return nil, err
	}
	f.Limit, f.Offset = in.Limit, in.Offset
	out.Body.Assets, err = h.store.ListAssets(ctx, f)
	if err != nil {
		return nil, err
	}
	if out.Body.Assets == nil {
		out.Body.Assets = []store.Asset{}
	}
	if out.Body.Facets, err = h.store.ListAssetFacetsIn(ctx, pids); err != nil {
		return nil, err
	}
	return out, nil
}

func (h *Hub) registerAssetsWeb(api huma.API) {
	tag := []string{"assets"}
	huma.Register(api, huma.Operation{OperationID: "list-assets", Method: http.MethodGet, Path: "/api/assets", Tags: tag, Summary: "资源库素材列表（带最新版本），可按项目、批次、类别、状态、类型筛选"},
		func(ctx context.Context, in *assetListIn) (*assetListOut, error) {
			proj := in.Project
			if proj == "" {
				proj = in.ProjectID
			}
			return h.listAssets(ctx, in, proj)
		})
	huma.Register(api, huma.Operation{OperationID: "get-asset", Method: http.MethodGet, Path: "/api/assets/{ref}", Tags: tag, Summary: "一条素材和它的全部版本（新的在前）"},
		func(ctx context.Context, in *refPath) (*assetGetOut, error) {
			d, err := h.store.GetAsset(ctx, in.Ref)
			if err == nil {
				h.fillCompose(ctx, &d)
			}
			return &assetGetOut{Body: d}, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "set-asset-auto-thumb", Method: http.MethodPost, Path: "/api/assets/{ref}/auto-thumb", Tags: tag,
		Summary: "记下网页把模型渲染成的缩略图（R-383）：只给有 GLB、没有预览图的零件；已有时不覆盖"},
		func(ctx context.Context, in *autoThumbIn) (*autoThumbOut, error) {
			f, err := h.store.GetFile(ctx, in.Body.File)
			if err != nil {
				return nil, huma.Error400BadRequest("缩略图文件不存在：" + in.Body.File)
			}
			if f.Mime != "image/png" && f.Mime != "image/webp" && f.Mime != "image/jpeg" {
				return nil, huma.Error400BadRequest("缩略图要是 PNG、WebP 或 JPEG")
			}
			set, err := h.store.SetAssetAutoThumb(ctx, in.Ref, in.Body.Version, f.ID)
			if errors.Is(err, store.ErrAutoThumbNotNeeded) {
				return nil, huma.Error409Conflict(err.Error())
			}
			if err != nil {
				return nil, apiErr(err)
			}
			if set {
				h.broker.publish("assets")
			}
			out := &autoThumbOut{}
			out.Body.Saved = set
			return out, nil
		})
}

type autoThumbIn struct {
	Ref  string `path:"ref" doc:"编号 A-x 或素材 ID"`
	Body struct {
		Version int    `json:"version" minimum:"1" doc:"第几版"`
		File    string `json:"file" doc:"已上传的缩略图附件 ID（POST /api/files）"`
	}
}

type autoThumbOut struct {
	Body struct {
		Saved bool `json:"saved" doc:"这次记下了；false 表示这一版已经有自动缩略图，没有覆盖"`
	}
}

func (h *Hub) registerAssetsAgent(api huma.API) {
	tag := []string{"agent"}
	huma.Register(api, huma.Operation{OperationID: "agent-asset-have", Method: http.MethodPost, Path: "/api/agent/assets/have", Tags: tag, Summary: "按 sha256 查 Hub 已有的文件（推送前去重）"},
		func(ctx context.Context, in *assetHaveIn) (*assetHaveOut, error) {
			if err := h.storageGate(); err != nil {
				h.noteStorageWaiter(in.SessionHeader)
				return nil, err
			}
			out := &assetHaveOut{}
			out.Body.Files = map[string]store.FileRef{}
			for _, sha := range in.Body.SHA256 {
				if f, err := h.store.FileBySHA(ctx, sha, ""); err == nil && fileExists(h.readPath(f.ID)) {
					out.Body.Files[sha] = f
				}
			}
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-asset-push", Method: http.MethodPost, Path: "/api/agent/assets/push", Tags: tag, Summary: "提交一批素材（文件先传好）；同一 push_id 重复提交返回第一次的结果"},
		func(ctx context.Context, in *assetPushIn) (*assetPushOut, error) {
			if err := h.storageGate(); err != nil {
				h.noteStorageWaiter(in.Body.SessionKey)
				return nil, err
			}
			res, err := h.pushAssets(ctx, in.Body)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("assets")
			return &assetPushOut{Body: res}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-list-assets", Method: http.MethodGet, Path: "/api/agent/assets", Tags: tag, Summary: "资源库素材列表（默认会话所在项目）"},
		func(ctx context.Context, in *assetListIn) (*assetListOut, error) {
			project, err := h.agentAssetProject(ctx, in.Project, in.CwdRemote, in.SessionKey)
			if err != nil {
				return nil, err
			}
			return h.listAssets(ctx, in, project)
		})
	huma.Register(api, huma.Operation{OperationID: "agent-assets-summary", Method: http.MethodGet, Path: "/api/agent/assets-summary", Tags: tag, Summary: "资源库统计：总数、各状态和各类别的数量、批次（R-391）"},
		func(ctx context.Context, in *assetListIn) (*assetSummaryOut, error) {
			project, err := h.agentAssetProject(ctx, in.Project, in.CwdRemote, in.SessionKey)
			if err != nil {
				return nil, err
			}
			f, err := h.store.ListAssetFacets(ctx, project)
			if err != nil {
				return nil, err
			}
			out := &assetSummaryOut{}
			out.Body = protocol.AssetSummary{Statuses: f.Counts, Categories: f.CategoryCounts, CategoryNames: f.CategoryNames, Batches: f.Batches}
			for _, n := range f.Counts {
				out.Body.Total += n
			}
			if project != "" {
				if p, err := h.store.GetProject(ctx, project); err == nil {
					out.Body.Project = p.Name
				}
			}
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-get-asset", Method: http.MethodGet, Path: "/api/agent/assets/{ref}", Tags: tag, Summary: "一条素材和它的全部版本；ref 是编号 A-x 或素材 id（按 id 时默认在会话所在项目里找）"},
		func(ctx context.Context, in *agentAssetGetIn) (*assetGetOut, error) {
			project, err := h.agentAssetProject(ctx, in.Project, in.CwdRemote, in.SessionKey)
			if err != nil {
				return nil, err
			}
			d, err := h.store.FindAsset(ctx, project, in.Ref)
			if errors.Is(err, store.ErrAssetAmbiguous) {
				return nil, huma.Error409Conflict(err.Error() + "（--project）")
			}
			return &assetGetOut{Body: d}, apiErr(err)
		})
}

// pushAssets 校验一批素材（项目、需求、文件类型）后入库。
func (h *Hub) pushAssets(ctx context.Context, p protocol.AssetPush) (protocol.AssetPushResult, error) {
	var res protocol.AssetPushResult
	batch := strings.TrimSpace(p.Batch)
	if p.ByID {
		batch = "" // 按 asset.json 推送：批次写在每条素材的 batches 里
	} else if batch == "" {
		return res, errors.New("要写批次（batch），例如 G11e1")
	}
	if len(p.Items) == 0 {
		return res, errors.New("这一批没有素材")
	}
	if p.Baseline && p.Status == store.AssetWIP {
		return res, errors.New("--baseline（申请标为已在用）不能和 --status wip 一起用")
	}
	var proj store.Project
	if q := strings.TrimSpace(p.Project); q != "" {
		var err error
		if proj, err = h.targetProject(ctx, q); err != nil {
			return res, huma.Error400BadRequest(strings.Replace(err.Error(), "未记下需求", "未推送素材", 1))
		}
	} else {
		x, err := h.store.GetSession(ctx, p.SessionKey)
		if err != nil || x.ProjectID == "" {
			return res, errors.New("无法确定项目：会话不属于任何项目，用 --project 指定")
		}
		if proj, err = h.store.GetProject(ctx, x.ProjectID); err != nil {
			return res, err
		}
	}
	reqID := ""
	if ref := strings.TrimSpace(p.Requirement); ref != "" {
		r, err := h.store.GetRequirement(ctx, ref)
		if err != nil {
			return res, errors.New("关联需求不存在：" + ref)
		}
		reqID = r.ID
	}
	if p.HasCategoryNames {
		if !p.ByID {
			return res, errors.New("类别中文名只用于按 asset.json 推送")
		}
		if err := checkCategoryNames(p.CategoryNames); err != nil {
			return res, err
		}
	}
	seen := map[string]bool{}
	for i, it := range p.Items {
		it.Key = strings.TrimSpace(it.Key)
		if it.Key == "" {
			return res, fmt.Errorf("第 %d 条素材没有 key", i+1)
		}
		if seen[it.Key] {
			return res, fmt.Errorf("素材 %s 在这一批里出现了两次", it.Key)
		}
		seen[it.Key] = true
		if p.ByID {
			if err := checkVariantItem(it); err != nil {
				return res, err
			}
			if it.Parent != "" {
				// 变体（R-380）：key 是「素材 id@变体名」，按素材 id 校验
			} else if msg := protocol.CheckKindID(it.Kind, it.Key); msg != "" {
				return res, fmt.Errorf("素材 id %s %s", it.Key, msg)
			}
			if strings.TrimSpace(it.Category) == "" {
				return res, fmt.Errorf("素材 %s 没写类别（category）", it.Key)
			}
			if len(it.Variants) > 0 && !json.Valid(it.Variants) {
				it.Variants = nil
			}
			it.Name = strings.TrimSpace(it.Name)
			if strings.ContainsAny(it.Name, "\r\n") || len([]rune(it.Name)) > 64 {
				return res, fmt.Errorf("素材 %s 的中文名（display.name）不能换行，最多 64 个字", it.Key)
			}
			it.VariantLabel = strings.TrimSpace(it.VariantLabel)
			if strings.ContainsAny(it.VariantLabel, "\r\n") || len([]rune(it.VariantLabel)) > 64 {
				return res, fmt.Errorf("素材 %s 的变体短名（label）不能换行，最多 64 个字", it.Key)
			}
			it.VariantNote = strings.TrimSpace(it.VariantNote)
			if strings.ContainsAny(it.VariantNote, "\r\n") || len([]rune(it.VariantNote)) > 200 {
				return res, fmt.Errorf("素材 %s 的变体差异说明（note）不能换行，最多 200 个字", it.Key)
			}
		} else if it.Name != "" || len(it.Batches) > 0 || it.Source != "" || it.License != "" || len(it.Variants) > 0 || it.Variant != "" || it.VariantLabel != "" || it.VariantNote != "" || it.Parent != "" {
			return res, fmt.Errorf("素材 %s：batches / source / license / variants / 中文名只用于按 asset.json 推送", it.Key)
		}
		if it.File == nil || it.File.ID == "" {
			return res, fmt.Errorf("素材 %s 没有主文件", it.Key)
		}
		f, err := h.store.GetFile(ctx, it.File.ID)
		if err != nil {
			return res, fmt.Errorf("素材 %s 的文件不存在：%s", it.Key, it.File.ID)
		}
		switch it.Kind {
		case protocol.AssetPart:
			if f.Mime != glbMime {
				return res, fmt.Errorf("零件 %s 的主文件要是 GLB：%s", it.Key, f.Name)
			}
		case protocol.AssetImage:
			if !isAssetImage(f.Mime) {
				return res, fmt.Errorf("图 %s 的主文件要是图片：%s", it.Key, f.Name)
			}
			if len(it.Previews) > 0 {
				return res, fmt.Errorf("独立的图 %s 不挂预览图", it.Key)
			}
		case protocol.AssetAudio:
			if !audiometa.IsAudioMime(f.Mime) {
				return res, fmt.Errorf("音效 %s 的主文件要是 OGG 或 WAV：%s", it.Key, f.Name)
			}
			it.Audio = h.assetAudio(it.Audio, f.ID)
		case protocol.AssetFont:
			if !assetfmt.IsFontMime(f.Mime) {
				return res, fmt.Errorf("字体 %s 的主文件要是 TTF、OTF 或 WOFF2：%s", it.Key, f.Name)
			}
		case protocol.AssetDoc:
			if !p.ByID {
				return res, fmt.Errorf("文档 %s 只能按素材 id 推送（ks asset push --docs）", it.Key)
			}
			// 推送前按 sha256 去重时可能复用了内容相同的别的附件（类型记成别的），按推送的文件名再认一次
			if !assetfmt.IsDocMime(f.Mime) && h.docFileOK(it.File.Name, f.ID) != nil {
				return res, fmt.Errorf("文档 %s 的主文件要是 Markdown、纯文本或 PDF：%s", it.Key, f.Name)
			}
			it.Excerpt = h.docExcerpt(it.File.Name, f)
		default:
			return res, fmt.Errorf("素材 %s 的类型只能是 part（GLB 零件）、image（独立的图）、audio（音效）、font（字体）或 doc（文档）", it.Key)
		}
		if it.Kind != protocol.AssetAudio {
			it.Audio = nil
		}
		for _, pv := range it.Previews {
			pf, err := h.store.GetFile(ctx, pv.ID)
			if err != nil || !protocol.IsImage(pf.Mime) {
				return res, fmt.Errorf("零件 %s 的预览图不存在或不是图片：%s", it.Key, pv.Name)
			}
		}
		if len(it.Meta) > 16<<10 {
			it.Meta = nil // manifest 原文过长时不存，面数、尺寸等已单独记下
		}
		if len(it.Meta) > 0 && !json.Valid(it.Meta) {
			it.Meta = nil
		}
		p.Items[i] = it
	}
	// 提交者：Agent 推送一律是会话（键 + 当时的会话标题）；网页上传（user）和分享页访客（guest，R-365）以后接这里
	sub := store.AssetSubmitter{Kind: store.SubmitterSession, Ref: p.SessionKey}
	if x, err := h.store.GetSession(ctx, p.SessionKey); err == nil {
		sub.Name = x.Title
	}
	out, err := h.store.PushAssets(ctx, store.NewAssetPush{PushID: p.PushID, ProjectID: proj.ID, ProjectName: proj.Name, Submitter: sub,
		RequirementID: reqID, Batch: batch, Branch: p.Branch, Commit: p.Commit, Status: p.Status, Items: p.Items, ByID: p.ByID})
	if err == nil && p.HasCategoryNames {
		err = h.store.SetAssetCategoryNames(ctx, proj.ID, p.CategoryNames)
	}
	if err == nil {
		h.broker.publish("assets") // 资源库页（R-351 第 3 步）收到后重新拉列表
		h.refreshReviewTargets(ctx, out)
		if p.Baseline {
			out.Baseline = h.startAssetBaseline(ctx, p, proj, sub, out)
		}
		out.Warnings = h.eventSoundWarnings(ctx, proj.ID, p.Items)
	}
	return out, err
}

// assetAudio 整理音效的音频信息（R-381）：推送端没读（旧版 ks）时 Hub 自己读文件头（不解码 OGG）；
// 推送端给的值做范围检查，不合理的丢掉，波形最多 256 段、每段夹在 0–100。
func (h *Hub) assetAudio(a *protocol.AssetAudioInfo, fileID string) *protocol.AssetAudioInfo {
	if a == nil {
		info, err := audiometa.Read(h.readPath(fileID), audiometa.Options{})
		if err != nil {
			return nil
		}
		a = &info
	}
	x := *a
	if math.IsNaN(x.Duration) || x.Duration < 0 || x.Duration > 24*3600 {
		x.Duration = 0
	}
	if x.Channels < 0 || x.Channels > 64 {
		x.Channels = 0
	}
	if x.SampleRate < 0 || x.SampleRate > 768000 {
		x.SampleRate = 0
	}
	if x.Loudness != nil && (math.IsNaN(*x.Loudness) || *x.Loudness < -100 || *x.Loudness > 10) {
		x.Loudness = nil
	}
	if x.Peak != nil && (math.IsNaN(*x.Peak) || *x.Peak < -200 || *x.Peak > 10) {
		x.Peak = nil
	}
	if len(x.Wave) > 256 {
		x.Wave = x.Wave[:256]
	}
	wave := make([]int, len(x.Wave))
	for i, v := range x.Wave {
		wave[i] = min(100, max(0, v))
	}
	x.Wave = wave
	if len(x.Wave) == 0 {
		x.Wave = nil
	}
	if len(x.Codec) > 16 {
		x.Codec = ""
	}
	if len(x.Declared) > 8 {
		x.Declared = x.Declared[:8]
	}
	return &x
}

// checkCategoryNames 校验类别 / 细类中文名（R-411，规则同素材的 display.name：不换行、最多 64 个字）。
func checkCategoryNames(m map[string]protocol.AssetCategoryName) error {
	bad := func(s string) bool { return strings.ContainsAny(s, "\r\n") || len([]rune(s)) > 64 }
	for k, v := range m {
		if bad(v.Name) {
			return fmt.Errorf("类别 %s 的中文名不能换行，最多 64 个字", k)
		}
		for sk, sv := range v.Subtypes {
			if bad(sv) {
				return fmt.Errorf("类别 %s 的细类 %s 的中文名不能换行，最多 64 个字", k, sk)
			}
		}
	}
	return nil
}
