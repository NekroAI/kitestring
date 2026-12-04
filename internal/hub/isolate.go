package hub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/proto"
	"github.com/NekroAI/kitestring/internal/store"
)

// 「在隔离环境打开」HTML 附件（R-585）。
//
// 查看器默认只显示 HTML 的源码；要看效果时，复用原型的隔离路径 /p/…（R-197）：地址是
// /p/f/<范围>/<过期时刻>/<签名>/<附件 ID>/<文件名>，响应带和原型相同的 CSP sandbox（无来源、读不到纸鸢的 cookie、
// 本机存储和接口），HTML 注入同一段外链提示脚本。下载接口 /api/files/{id} 不变（R-221），仍是 attachment + sandbox。
//
// 签名链接由三个已鉴权的接口签发（登录的网页、访客页的分享附件、访客页的讨论附件），签发前按各自原有的规则判断能不能取这个文件；
// 范围与派生密钥沿用加速地址的做法（accelScopeCtx、accelDerive）：访客范围绑定链接 ID 和分享密码哈希，撤回链接、改密码后立即失效；
// 链接 1～2 小时后过期。只放行 HTML 文件。

const isolatePre = "/p/f/"

// isolateSig：对附件 ID 的签名，密钥按「isolate + 范围 + 过期时刻 + 访客密码哈希」派生
func isolateSig(master []byte, scope string, exp int64, extra, id string) string {
	m := hmac.New(sha256.New, accelDerive(master, "isolate\x00"+scope, exp, extra))
	m.Write([]byte(id))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

func isolateURL(master []byte, scope string, exp int64, extra string, ref store.FileRef) string {
	return isolatePre + url.PathEscape(scope) + "/" + strconv.FormatInt(exp, 10) + "/" + isolateSig(master, scope, exp, extra, ref.ID) + "/" + url.PathEscape(ref.ID) + "/" + url.PathEscape(ref.Name)
}

// isHTMLFile：按文件名或类型认 HTML
func isHTMLFile(ref store.FileRef) bool {
	m := strings.ToLower(strings.TrimSpace(strings.Split(ref.Mime, ";")[0]))
	e := strings.ToLower(path.Ext(ref.Name))
	return m == "text/html" || m == "application/xhtml+xml" || e == ".html" || e == ".htm" || e == ".xhtml"
}

// writeIsolated 签发隔离地址：r.PathValue("id") 已由调用方确认可取。
func (h *Hub) writeIsolated(w http.ResponseWriter, r *http.Request, scope, extra string) {
	ctx := r.Context()
	ref, err := h.store.GetFile(ctx, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "附件不存在")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !isHTMLFile(ref) {
		writeErr(w, http.StatusBadRequest, "只有 HTML 文件能在隔离环境打开")
		return
	}
	master, err := h.accelMaster(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{"url": isolateURL(master, scope, accelExp(time.Now()), extra, ref)})
}

// handleFileIsolated：GET /api/files/{id}/isolated（已登录）
func (h *Hub) handleFileIsolated(w http.ResponseWriter, r *http.Request) {
	h.writeIsolated(w, r, accelScopeUser, "")
}

// handleGuestFileIsolated：GET /api/share/{token}/files/{id}/isolated（访客，按分享范围）
func (h *Hub) handleGuestFileIsolated(w http.ResponseWriter, r *http.Request) {
	g := h.guestAuthHTTP(w, r)
	if g == nil || !h.guestFileOK(w, r, g) {
		return
	}
	h.writeIsolated(w, r, accelSharePre+g.link.ID, g.share.PasswordHash)
}

// handleGuestDiscussFileIsolated：GET /api/share/{token}/discussion/files/{id}/isolated（访客，讨论里的附件）
func (h *Hub) handleGuestDiscussFileIsolated(w http.ResponseWriter, r *http.Request) {
	g := h.guestAuthHTTP(w, r)
	if g == nil || !h.guestDiscussFileOK(w, r, g, false) {
		return
	}
	h.writeIsolated(w, r, accelSharePre+g.link.ID, g.share.PasswordHash)
}

// handleIsolated：GET /p/f/{scope}/{exp}/{sig}/{id}/{name}，校验签名后按原型的隔离方式返回 HTML 附件。
func (h *Hub) handleIsolated(w http.ResponseWriter, r *http.Request) {
	protoHeaders(w)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		protoErr(w, http.StatusMethodNotAllowed, "只能读")
		return
	}
	ctx := r.Context()
	scope, id, sig := r.PathValue("scope"), r.PathValue("id"), r.PathValue("sig")
	exp, err := strconv.ParseInt(r.PathValue("exp"), 10, 64)
	now := time.Now()
	if err != nil || len(sig) != 32 || now.Unix() >= exp || time.Unix(exp, 0).Sub(now) > accelMaxAhead {
		protoErr(w, http.StatusForbidden, accelExpired)
		return
	}
	_, extra, ok := h.accelScopeCtx(w, ctx, scope)
	if !ok {
		return
	}
	master, err := h.accelMaster(ctx)
	if err != nil {
		protoErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !hmac.Equal([]byte(isolateSig(master, scope, exp, extra, id)), []byte(sig)) {
		protoErr(w, http.StatusForbidden, accelBadLink)
		return
	}
	ref, err := h.store.GetFile(ctx, id)
	// 文件名对不上（页面里的相对地址）一律 404，不把这个 HTML 当成别的资源返回
	if err != nil || !isHTMLFile(ref) || r.PathValue("name") != ref.Name {
		protoErr(w, http.StatusNotFound, "附件不存在")
		return
	}
	f, err := os.Open(h.readPath(ref.ID))
	if err != nil {
		protoErr(w, http.StatusNotFound, "附件文件丢失")
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(proto.MaxUnpacked)))
	if err != nil {
		protoErr(w, http.StatusInternalServerError, "读不出附件")
		return
	}
	// 编码：UTF-8 能解就按 UTF-8，否则按 GB18030（与查看器的文本解码一致）
	ctype := "text/html; charset=utf-8"
	if !utf8.Valid(b) {
		ctype = "text/html; charset=gb18030"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(proto.Inject(b))
}
