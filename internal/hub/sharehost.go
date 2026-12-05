package hub

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// 分享地址（R-622）：给外人用的单独域名（如挂在 Cloudflare 上的域名），和自己平时访问的对外地址、加速地址隔离。
//   - 设置里填了分享地址后，给外人看的链接（分享链接、讨论邀请、访客 AI 的接口说明与纯文本接口、分享页元信息、外部事件接收地址的默认值）都用它；
//     给自己的推送、通知链接仍用对外地址。没填时照旧用对外地址。
//   - 后端不按域名限路由、不另开端口（D-10624 用户定）：所有者接口本来就要求登录（cookie 会话），与请求来自哪个域名无关。
//     从分享地址打开根路径或所有者页面时由网页自己判断，不显示登录页和所有者界面。
//   - 请求来自分享地址时（按 Host 判断）只做「少给」的事：网页入口不改写成经加速地址加载、访客取加速密钥和上传凭据时不给加速地址，
//     网页入口带上 <meta name="ks-share-host">，网页据此只显示访客页。伪造 Host 只会让自己少拿东西，不会多拿。
//   - 唯一「多信」的是 CF-Connecting-IP：只在 TCP 对端是本机或内网（cloudflared 等自己的代理）且 Host 是分享地址时采信；
//     这样记下的 IP 不用于所有者登录的错误计数，所有者登录经分享地址时共用一个计数桶，伪造这个头也绕不过限流。

const shareHostMeta = `<meta name="ks-share-host" content="1" />`

// shareLoginBucket 是经分享地址（采信了 CF-Connecting-IP）的所有者登录共用的错误计数键。
const shareLoginBucket = "share-host"

// normalizeShareURL 规范化设置里填的分享地址：留空表示不用；只认 http / https 加主机（可带端口），去掉末尾的 /。
func normalizeShareURL(raw string) (string, error) {
	s := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", errors.New("分享地址格式不正确，应写成 https://主机名 或 https://主机名:端口")
	}
	return u.Scheme + "://" + u.Host, nil
}

// guestBase 是给外人看的链接前缀：填了分享地址用分享地址，否则用对外地址；都没填为空（调用方按请求地址拼）。
func (s Settings) guestBase() string {
	if s.ShareURL != "" {
		return strings.TrimRight(s.ShareURL, "/")
	}
	return strings.TrimRight(s.PublicURL, "/")
}

// guestBaseFor 是按请求兜底的访客链接前缀：设置里没填时用请求的地址。
func (h *Hub) guestBaseFor(r *http.Request) string {
	if s, err := h.Settings(r.Context()); err == nil {
		if b := s.guestBase(); b != "" {
			return b
		}
	}
	return requestBase(r)
}

// shareHostOf 取分享地址的主机部分（小写，含端口时带端口）。
func shareHostOf(shareURL string) string {
	if shareURL == "" {
		return ""
	}
	u, err := url.Parse(shareURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// shareHost 返回设置里分享地址的主机；读一次后缓存，保存设置时刷新（每个请求都要判断，不能每次读库解密）。
func (h *Hub) shareHost(ctx context.Context) string {
	if p := h.shareHostCache.Load(); p != nil {
		return *p
	}
	host := ""
	if s, err := h.Settings(ctx); err == nil {
		host = shareHostOf(s.ShareURL)
	} else {
		return ""
	}
	h.shareHostCache.Store(&host)
	return host
}

func (h *Hub) setShareHost(shareURL string) {
	host := shareHostOf(shareURL)
	h.shareHostCache.Store(&host)
}

// sameHost 比较请求的主机和分享地址的主机：分享地址写了端口时连端口一起比，没写时只比主机名。
func sameHost(reqHost, want string) bool {
	reqHost = strings.ToLower(strings.TrimSpace(reqHost))
	if reqHost == "" || want == "" {
		return false
	}
	if reqHost == want {
		return true
	}
	if _, _, err := net.SplitHostPort(want); err == nil {
		return false
	}
	name := reqHost
	if hn, _, err := net.SplitHostPort(reqHost); err == nil {
		name = hn
	}
	return name == strings.Trim(want, "[]")
}

// onShareHost 判断请求是否来自分享地址：看 Host；TCP 对端是自己的代理时也认 X-Forwarded-Host。
func (h *Hub) onShareHost(r *http.Request) bool {
	want := h.shareHost(r.Context())
	if want == "" {
		return false
	}
	if sameHost(r.Host, want) {
		return true
	}
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" && trustedProxy(remoteIP(r.RemoteAddr)) {
		return sameHost(strings.TrimSpace(strings.Split(fh, ",")[0]), want)
	}
	return false
}

// shareHostPage 包住网页入口：请求来自分享地址时在 HTML 的 <head> 里加 ks-share-host 标记，网页据此只显示访客页（R-622）。
func (h *Hub) shareHostPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || strings.HasPrefix(r.URL.Path, "/assets/") || !h.onShareHost(r) {
			next.ServeHTTP(w, r)
			return
		}
		rec := &pageRec{h: http.Header{}}
		next.ServeHTTP(rec, r)
		body := rec.buf.Bytes()
		ok := false
		if (rec.code == 0 || rec.code == http.StatusOK) && strings.HasPrefix(rec.h.Get("Content-Type"), "text/html") && bytes.Contains(body, []byte("</head>")) {
			body = bytes.Replace(body, []byte("</head>"), []byte(shareHostMeta+"\n  </head>"), 1)
			ok = true
		}
		for k, v := range rec.h {
			w.Header()[k] = v
		}
		if ok {
			w.Header().Del("Content-Length")
			w.Header().Del("Etag")
			w.Header().Del("Last-Modified")
			w.Header().Set("Cache-Control", "no-store")
		}
		if rec.code != 0 {
			w.WriteHeader(rec.code)
		}
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	})
}

// withNoStore（R-622）：接口、访客纯文本接口和外部事件接收的响应默认不让中间的 CDN（如 Cloudflare）缓存或改写；
// 各处理器自己设了 Cache-Control 的（附件的长缓存、实时推送的 no-cache）以处理器为准。
// 实时推送另加 no-transform，见 sseHeaders。
func withNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/in/") || strings.HasPrefix(p, "/s/") {
			w.Header().Set("Cache-Control", "no-store, no-transform")
		}
		next.ServeHTTP(w, r)
	})
}

// sseHeaders 是实时推送的响应头：不缓存、不改写（Cloudflare 等 CDN 见到 no-transform 不压缩、不攒包），反向代理不缓冲。
func sseHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
}
