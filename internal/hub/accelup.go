package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
	"github.com/danielgtaylor/huma/v2"
)

// 加速地址的使用范围（R-554）：加速地址分三条链路，每条一个开关，默认全开——
//   - 网页下载：静态文件、附件、缩略图、原型、资源库文件（R-369 原有的部分）；
//   - 设备上传下载文件：ks 交证据、附图、原型、资源库文件，取用户附的文件（daemon 按 Hub 下发的 accel_url 走，带设备令牌请求头）；
//   - 网页上传：所有者上传（POST /api/files）与访客上传（POST /api/share/{token}/uploads）。
// 接口 JSON、实时推送、设备长连接始终走主地址。任一链路请求加速地址失败或超时，由发起方（网页、daemon）改用主地址重试，
// 并在本机记下约 10 分钟内不再用加速地址。
//
// 网页上传经加速地址时带不了登录 cookie，改用短期签名上传凭据：
//   - 页面向主地址取凭据（POST /api/accel/up-token，要登录；访客 POST /api/share/{token}/accel-up，要通过访客校验），
//     凭据 = 范围 c、过期时刻 e、页面来源 o、签名 s = HMAC(主密钥, 上传版本 | 范围 | 过期时刻 | 来源 | 附加值)，15 分钟后过期；
//   - 上传到 {加速地址}/api/accel/up?c=&e=&o=&s=，Hub 重算签名校验，过期、伪造、来源不符的拒绝；
//   - 版本号与下载签名不同，下载链接的签名不能拿来上传，上传凭据也不能拿来下载；
//   - CORS 只放行凭据里写的来源（就是取凭据的主地址页面），不带凭据（cookie）。

const (
	accelUpVersion  = "ks-accel-up-v1"
	accelUpTTL      = 15 * time.Minute
	accelUpMaxAhead = 20 * time.Minute
	accelUpPath     = "/api/accel/up"
	accelUpOff      = "网页上传已关闭加速线路"
)

// 三条链路
const (
	accelLinkWebDownload = "web_download"
	accelLinkDevice      = "device"
	accelLinkWebUpload   = "web_upload"
)

// AccelOff 是存进设置的关闭开关：零值表示全开，老设置读出来就是全开。
type AccelOff struct {
	WebDownload bool `json:"web_download,omitempty"`
	Device      bool `json:"device,omitempty"`
	WebUpload   bool `json:"web_upload,omitempty"`
}

// AccelUse 是给网页看的开关（开着为 true）。
type AccelUse struct {
	WebDownload bool `json:"web_download" doc:"网页下载（静态文件、附件、缩略图、原型、资源库文件）走加速地址"`
	Device      bool `json:"device" doc:"设备上传下载文件（证据、附图、原型、资源库文件）走加速地址"`
	WebUpload   bool `json:"web_upload" doc:"网页上传与访客上传走加速地址"`
}

func (o AccelOff) use() AccelUse {
	return AccelUse{WebDownload: !o.WebDownload, Device: !o.Device, WebUpload: !o.WebUpload}
}

func (u AccelUse) off() AccelOff {
	return AccelOff{WebDownload: !u.WebDownload, Device: !u.Device, WebUpload: !u.WebUpload}
}

// accelFor 返回某条链路生效的加速地址：没设加速地址或这条链路关了时为空。
func (s Settings) accelFor(link string) string {
	if s.AccelURL == "" {
		return ""
	}
	u := s.AccelOff.use()
	switch link {
	case accelLinkWebDownload:
		if u.WebDownload {
			return s.AccelURL
		}
	case accelLinkDevice:
		if u.Device {
			return s.AccelURL
		}
	case accelLinkWebUpload:
		if u.WebUpload {
			return s.AccelURL
		}
	}
	return ""
}

func (h *Hub) accelLink(ctx context.Context, link string) string {
	s, err := h.Settings(ctx)
	if err != nil {
		return ""
	}
	return s.accelFor(link)
}

// effectiveDeviceAccelURL 按「单设备配置 > 全局配置」计算设备最终生效的加速地址（R-554）：
//   - off（不使用）：始终返回空；
//   - custom（自定义地址）：使用该设备自定义加速地址（即使全局未配或全局设备开关关闭）；
//   - follow / 空（跟随全局）：跟随全局加速地址与全局「设备上传下载文件」开关。
func effectiveDeviceAccelURL(s Settings, rc *protocol.DeviceRouteConfig) string {
	if rc != nil {
		switch rc.AccelMode {
		case protocol.DeviceAccelOff:
			return ""
		case protocol.DeviceAccelCustom:
			return rc.AccelURL
		}
	}
	return s.accelFor(accelLinkDevice)
}

// accelUpSig 算上传凭据的签名。
func accelUpSig(master []byte, scope string, exp int64, origin, extra string) string {
	m := hmac.New(sha256.New, master)
	m.Write([]byte(accelUpVersion + "\x00" + scope + "\x00" + strconv.FormatInt(exp, 10) + "\x00" + origin + "\x00" + extra))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// accelUpURL 拼上传地址（不含加速地址前缀）。
func accelUpURL(master []byte, scope string, exp int64, origin, extra string) string {
	v := url.Values{}
	v.Set("c", scope)
	v.Set("e", strconv.FormatInt(exp, 10))
	v.Set("o", origin)
	v.Set("s", accelUpSig(master, scope, exp, origin, extra))
	return accelUpPath + "?" + v.Encode()
}

// normOrigin 只认 http(s)://主机[:端口]。
func normOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// pageOrigin 取发请求的页面来源：浏览器 POST 都带 Origin；没带时按请求的主机推断（反向代理后看 X-Forwarded-Proto）。
func pageOrigin(r *http.Request) string {
	if o := r.Header.Get("Origin"); o != "" {
		return normOrigin(o)
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return normOrigin(scheme + "://" + r.Host)
}

type accelUpView struct {
	Base string `json:"base"`
	URL  string `json:"url,omitempty"`
	Exp  int64  `json:"exp,omitempty"`
}

func (h *Hub) writeAccelUp(w http.ResponseWriter, r *http.Request, scope, extra string) {
	v := accelUpView{Base: h.accelLink(r.Context(), accelLinkWebUpload)}
	if origin := pageOrigin(r); v.Base != "" && origin != "" {
		master, err := h.accelMaster(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		v.Exp = time.Now().Add(accelUpTTL).Unix()
		v.URL = accelUpURL(master, scope, v.Exp, origin, extra)
	} else {
		v.Base = ""
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// handleAccelUpToken：已登录的页面取上传凭据（范围 user）。
func (h *Hub) handleAccelUpToken(w http.ResponseWriter, r *http.Request) {
	h.writeAccelUp(w, r, accelScopeUser, "")
}

// handleGuestAccelUp：访客页取上传凭据（范围 share:<链接 ID>），要通过访客校验且链接可上传。
func (h *Hub) handleGuestAccelUp(w http.ResponseWriter, r *http.Request) {
	g := h.guestAuthHTTP(w, r)
	if g == nil {
		return
	}
	if store.PermRank(g.link.Perm) < store.PermRank(store.PermUpload) {
		writeErr(w, http.StatusForbidden, shareUploadNoPerm)
		return
	}
	if h.onShareHost(r) || !shareUsesAccel(g.share.Addr) { // 分享地址上不给加速地址（R-622）；分享没选加速地址时也不给（R-636）
		writeNoAccel(w)
		return
	}
	h.writeAccelUp(w, r, accelSharePre+g.link.ID, g.share.PasswordHash)
}

// accelScopeCtx 按签名里的范围找出访客上下文和附加值（登录范围返回 nil、""）。出错时已写好响应。
func (h *Hub) accelScopeCtx(w http.ResponseWriter, ctx context.Context, scope string) (*guestCtx, string, bool) {
	switch {
	case scope == accelScopeUser:
		return nil, "", true
	case strings.HasPrefix(scope, accelSharePre):
		l, err := h.store.ShareLinkByID(ctx, strings.TrimPrefix(scope, accelSharePre))
		if err != nil {
			writeErr(w, http.StatusForbidden, accelBadLink)
			return nil, "", false
		}
		x, l, err := h.linkShare(ctx, l)
		if err != nil {
			var se huma.StatusError
			if errors.As(err, &se) {
				writeErr(w, se.GetStatus(), se.Error())
			} else {
				writeErr(w, http.StatusForbidden, accelBadLink)
			}
			return nil, "", false
		}
		sc, err := h.store.ResolveShare(ctx, x.Items)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return nil, "", false
		}
		return &guestCtx{share: x, link: l, scope: sc}, x.PasswordHash, true
	}
	writeErr(w, http.StatusForbidden, accelBadLink)
	return nil, "", false
}

// accelUpCheck 校验上传凭据；通过时已写好 CORS 头，返回访客上下文（登录范围为 nil）。
func (h *Hub) accelUpCheck(w http.ResponseWriter, r *http.Request) (*guestCtx, bool) {
	ctx := r.Context()
	q := r.URL.Query()
	scope, origin := q.Get("c"), q.Get("o")
	exp, err := strconv.ParseInt(q.Get("e"), 10, 64)
	// 来源：凭据里写的来源必须规范，浏览器带的 Origin 必须与它一致；只给它放行 CORS
	if err != nil || scope == "" || len(q.Get("s")) != 32 || origin == "" || normOrigin(origin) != origin {
		writeErr(w, http.StatusForbidden, accelBadLink)
		return nil, false
	}
	if o := r.Header.Get("Origin"); o != "" {
		if o != origin {
			writeErr(w, http.StatusForbidden, accelBadLink)
			return nil, false
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Add("Vary", "Origin")
	}
	if h.accelLink(ctx, accelLinkWebUpload) == "" {
		writeErr(w, http.StatusForbidden, accelUpOff)
		return nil, false
	}
	g, extra, ok := h.accelScopeCtx(w, ctx, scope)
	if !ok {
		return nil, false
	}
	master, err := h.accelMaster(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil, false
	}
	if !hmac.Equal([]byte(accelUpSig(master, scope, exp, origin, extra)), []byte(q.Get("s"))) {
		writeErr(w, http.StatusForbidden, accelBadLink)
		return nil, false
	}
	now := time.Now()
	if now.Unix() >= exp {
		writeErr(w, http.StatusForbidden, accelExpired)
		return nil, false
	}
	if time.Unix(exp, 0).Sub(now) > accelUpMaxAhead {
		writeErr(w, http.StatusForbidden, accelBadLink)
		return nil, false
	}
	return g, true
}

// handleAccelUpPreflight：网页带上传进度时浏览器先发 OPTIONS；凭据有效才放行。
func (h *Hub) handleAccelUpPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") == "" {
		writeErr(w, http.StatusForbidden, accelBadLink)
		return
	}
	if _, ok := h.accelUpCheck(w, r); !ok {
		return
	}
	w.Header().Set("Access-Control-Allow-Methods", "POST")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// handleAccelUpload：经加速地址的网页上传。登录范围同 POST /api/files，访客范围同 POST /api/share/{token}/uploads。
func (h *Hub) handleAccelUpload(w http.ResponseWriter, r *http.Request) {
	g, ok := h.accelUpCheck(w, r)
	if !ok {
		return
	}
	if g != nil {
		h.guestUpload(w, r, g)
		return
	}
	r = r.WithContext(store.WithActor(r.Context(), store.Actor{Kind: store.ActorUser, Via: "web"}))
	h.handleUpload(func(*http.Request) string { return "user" }).ServeHTTP(w, r)
}
