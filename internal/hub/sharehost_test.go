package hub

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestNormalizeShareURL(t *testing.T) {
	for in, want := range map[string]string{"": "", " ": "", "https://share.example.com/": "https://share.example.com", "http://localhost:7310": "http://localhost:7310"} {
		if got, err := normalizeShareURL(in); err != nil || got != want {
			t.Errorf("normalizeShareURL(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"share.example.com", "ftp://example.com", "https://example.com/ks", "https://example.com/?a=1", "https://u:p@example.com"} {
		if _, err := normalizeShareURL(in); err == nil {
			t.Errorf("normalizeShareURL(%q) 应报错", in)
		}
	}
}

func TestSameHost(t *testing.T) {
	cases := []struct {
		req, want string
		ok        bool
	}{
		{"share.example.com", "share.example.com", true},
		{"Share.Example.com:443", "share.example.com", true}, // 分享地址没写端口：只比主机名
		{"share.example.com:8443", "share.example.com:8443", true},
		{"share.example.com:9000", "share.example.com:8443", false}, // 写了端口：连端口一起比
		{"ks.example.com", "share.example.com", false},
		{"", "share.example.com", false},
		{"share.example.com", "", false},
	}
	for _, c := range cases {
		if got := sameHost(c.req, c.want); got != c.ok {
			t.Errorf("sameHost(%q, %q) = %v", c.req, c.want, got)
		}
	}
}

// 分享地址（R-622）端到端：新链接用分享地址；分享地址上不给加速地址、所有者接口仍要登录、接口不缓存；
// 主地址上的旧链接照旧能用；外部事件来源默认用分享地址，可逐个改。
func TestShareHost(t *testing.T) {
	e := newShareEnv(t)
	const shareHost = "share.example.com"
	put := func(body map[string]any, want int) SettingsView {
		var sv SettingsView
		full := map[string]any{"notify_default": map[string]any{}, "ai": map[string]any{}, "public_url": "https://ks.example.com", "summary_base_url": "", "summary_model": "", "accel_url": "https://accel.example.com:8443"}
		for k, v := range body {
			full[k] = v
		}
		e.do(e.owner, "PUT", "/api/settings", full, &sv, want)
		return sv
	}
	// 没填分享地址：照旧用对外地址
	put(nil, 200)
	v := e.createShare(map[string]any{"name": "进展", "links": []string{"小王"}, "items": []map[string]any{{"kind": "req", "ref": e.ra.Code}}})
	old := linkByName(v, "小王")
	if old.URL != "https://ks.example.com"+old.Path {
		t.Fatalf("没填分享地址时链接应用对外地址：%s", old.URL)
	}
	// 格式不对拒收；填了以后新生成的链接用分享地址；不传 share_url 不改
	put(map[string]any{"share_url": "https://share.example.com/ks"}, 422)
	if sv := put(map[string]any{"share_url": "https://" + shareHost + "/"}, 200); sv.ShareURL != "https://"+shareHost {
		t.Fatalf("分享地址 = %q", sv.ShareURL)
	}
	if sv := put(nil, 200); sv.ShareURL != "https://"+shareHost {
		t.Fatalf("不传 share_url 时不应清空：%q", sv.ShareURL)
	}
	v = e.createShare(map[string]any{"name": "进展二", "links": []string{"小李"}, "items": []map[string]any{{"kind": "req", "ref": e.ra.Code}}})
	li := linkByName(v, "小李")
	if li.URL != "https://"+shareHost+li.Path {
		t.Fatalf("新链接应用分享地址：%s", li.URL)
	}

	// 请求：Host 是分享地址（httptest 的对端是本机，按自己的代理看待）
	req := func(method, path, host string, hdr ...string) (*http.Response, string) {
		r, _ := http.NewRequest(method, e.srv.URL+path, nil)
		if host != "" {
			r.Host = host
		}
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	// 访客页数据：分享地址上能用，主地址上的旧链接也能用
	for _, host := range []string{shareHost, ""} {
		for _, tok := range []string{li.Token, old.Token} {
			if resp, body := req("GET", "/api/share/"+tok, host); resp.StatusCode != 200 {
				t.Fatalf("访客接口（host=%q）→ %d %s", host, resp.StatusCode, body)
			}
		}
	}
	// 分享地址上：访客取加速密钥、上传凭据都只回空地址，正文里没有加速地址和对外地址
	resp, body := req("GET", "/api/share/"+li.Token+"/accel", shareHost)
	if resp.StatusCode != 200 || strings.Contains(body, "accel.example.com") || strings.Contains(body, "ks.example.com") || !strings.Contains(body, `"base":""`) {
		t.Fatalf("分享地址上不应给加速地址：%d %s", resp.StatusCode, body)
	}
	// 主地址上：这个分享选的是分享地址（默认），也不给加速地址（R-636：只露出所选的地址）
	if _, body := req("GET", "/api/share/"+li.Token+"/accel", ""); strings.Contains(body, "accel.example.com") {
		t.Fatalf("选了分享地址的分享在主地址上也不应给加速地址：%s", body)
	}
	// 选了加速地址的分享：主地址上照旧给
	va := e.createShare(map[string]any{"name": "进展三", "addr": "accel", "links": []string{"小赵"}, "items": []map[string]any{{"kind": "req", "ref": e.ra.Code}}})
	if _, body := req("GET", "/api/share/"+linkByName(va, "小赵").Token+"/accel", ""); !strings.Contains(body, "accel.example.com") {
		t.Fatalf("选了加速地址的分享在主地址上应可用加速地址：%s", body)
	}
	// 接口不缓存：Cache-Control 带 no-store
	if resp, _ := req("GET", "/api/share/"+li.Token, shareHost); !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("接口应带 no-store：%q", resp.Header.Get("Cache-Control"))
	}
	// 所有者接口：分享地址上没登录一律 401，带上伪造的转发头也一样
	for _, p := range []string{"/api/settings", "/api/requirements", "/api/shares", "/api/hooks"} {
		if resp, _ := req("GET", p, shareHost, "X-Forwarded-Host", shareHost, "CF-Connecting-IP", "203.0.113.5", "X-Real-IP", "127.0.0.1"); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("分享地址上所有者接口 %s 应要求登录：%d", p, resp.StatusCode)
		}
	}

	// 外部事件来源：默认分享地址，可改对外地址、加速地址
	hk, err := e.st.CreateHook(e.ctx, store.Hook{ProjectID: mustProject(t, e), Slug: "site", Name: "官网", State: store.HookStateOn, Token: "site-abcd"})
	if err != nil {
		t.Fatal(err)
	}
	var hv HookView
	e.do(e.owner, "GET", "/api/hooks/"+hk.ID, nil, &hv, 200)
	if hv.Addr != store.HookAddrShare || hv.AddrUsed != store.HookAddrShare || hv.URL != "https://"+shareHost+"/in/site-abcd" {
		t.Fatalf("默认应用分享地址：%+v", hv)
	}
	for addr, want := range map[string]string{"public": "https://ks.example.com/in/site-abcd", "accel": "https://accel.example.com:8443/in/site-abcd", "share": "https://" + shareHost + "/in/site-abcd"} {
		e.do(e.owner, "PATCH", "/api/hooks/"+hk.ID, map[string]any{"addr": addr}, &hv, 200)
		if hv.Addr != addr || hv.AddrUsed != addr || hv.URL != want {
			t.Fatalf("改用 %s：%+v", addr, hv)
		}
	}
	e.do(e.owner, "PATCH", "/api/hooks/"+hk.ID, map[string]any{"addr": "other"}, nil, 422)
	// 三个地址都能收：接收接口不认 Host（密钥不对时是拒收，不是 404）
	for _, host := range []string{shareHost, "accel.example.com:8443", ""} {
		if resp, body := req("POST", "/in/site-abcd", host); resp.StatusCode == http.StatusNotFound {
			t.Fatalf("接收地址在 host=%q 上应可达：%d %s", host, resp.StatusCode, body)
		}
	}
}

func mustProject(t *testing.T, e *shareEnv) string {
	t.Helper()
	d, err := e.st.CreateDevice(e.ctx, "mini", "h2")
	if err != nil {
		t.Fatal(err)
	}
	id, err := e.st.ResolveProject(e.ctx, d.ID, "/tmp/demo", &protocol.Git{Remote: "github.com/example/demo"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// 网页入口：分享地址上带 ks-share-host 标记、不改写成经加速地址加载；主地址上不带标记。
func TestShareHostPage(t *testing.T) {
	e := newShareEnv(t)
	web := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(accelTestIndex))
	})
	s, _ := e.h.Settings(e.ctx)
	s.AccelURL, s.ShareURL, s.PublicURL = "https://accel.example.com:8443", "https://share.example.com", "https://ks.example.com"
	if err := e.h.SaveSettings(e.ctx, s); err != nil {
		t.Fatal(err)
	}
	h := e.h.shareHostPage(e.h.accelPage(e.h.shareMeta(web)))
	serve := func(path, host string) string {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		r.Host = host
		h.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	for _, p := range []string{"/", "/login", "/settings", "/s/abc"} {
		got := serve(p, "share.example.com")
		if !strings.Contains(got, shareHostMeta) {
			t.Errorf("分享地址上 %s 应带标记", p)
		}
		for _, leak := range []string{"accel.example.com", "ks.example.com", "__KS_ACCEL"} {
			if strings.Contains(got, leak) {
				t.Errorf("分享地址上 %s 不应出现 %s", p, leak)
			}
		}
	}
	got := serve("/", "ks.example.com")
	if strings.Contains(got, shareHostMeta) || !strings.Contains(got, "__KS_ACCEL") {
		t.Errorf("主地址上不带标记、照旧经加速地址加载：\n%s", got)
	}
}

// 访客 IP：只有请求来自分享地址、对端是自己的代理时才采信 CF-Connecting-IP；这样的所有者登录共用一个错误计数键。
func TestShareHostClientIP(t *testing.T) {
	e := newShareEnv(t)
	s, _ := e.h.Settings(e.ctx)
	s.ShareURL = "https://share.example.com"
	if err := e.h.SaveSettings(e.ctx, s); err != nil {
		t.Fatal(err)
	}
	var got clientInfo
	h := e.h.withClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = clientFrom(r.Context()) }))
	run := func(remote, host string, hdr ...string) clientInfo {
		r := httptest.NewRequest("GET", "/api/share/x", nil)
		r.RemoteAddr, r.Host = remote, host
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		return got
	}
	if c := run("127.0.0.1:5000", "share.example.com", "CF-Connecting-IP", "203.0.113.7", "X-Forwarded-For", "127.0.0.1"); c.IP != "203.0.113.7" || c.LimitKey != shareLoginBucket {
		t.Fatalf("分享地址经本机代理：%+v", c)
	}
	if c := run("127.0.0.1:5000", "ks.example.com", "CF-Connecting-IP", "203.0.113.7", "X-Real-IP", "198.51.100.2"); c.IP != "198.51.100.2" || c.LimitKey != "198.51.100.2" {
		t.Fatalf("主地址上不认 CF-Connecting-IP：%+v", c)
	}
	if c := run("198.51.100.9:5000", "share.example.com", "CF-Connecting-IP", "203.0.113.7"); c.IP != "198.51.100.9" || c.LimitKey != "198.51.100.9" {
		t.Fatalf("公网直连时不认任何转发头：%+v", c)
	}
	if k := loginKey(context.Background()); k != "" {
		t.Fatalf("没有客户端信息时登录键为空：%q", k)
	}
}

// R-635：settings 接口返回本机 Hub 实际监听的地址与设备系统，供配置教程显示真实地址并自动识别运行 Hub 的设备。
func TestSettingsViewHubListenAddr(t *testing.T) {
	e := newShareEnv(t)
	out, err := e.h.settingsView(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if out.Body.HubListenAddr != "" {
		t.Fatalf("未设置监听地址前应为空：%q", out.Body.HubListenAddr)
	}
	if out.Body.HubPlatform != runtime.GOOS {
		t.Fatalf("期望返回本机系统 %q，实际 %q", runtime.GOOS, out.Body.HubPlatform)
	}
	e.h.SetListenAddr("0.0.0.0:7310")
	e.h.SetHubPlatform("linux")
	out, err = e.h.settingsView(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if out.Body.HubListenAddr != "0.0.0.0:7310" || out.Body.HubPlatform != "linux" {
		t.Fatalf("期望返回 0.0.0.0:7310 / linux，实际 %q / %q", out.Body.HubListenAddr, out.Body.HubPlatform)
	}
}
