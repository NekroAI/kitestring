package hub

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 加速地址的使用范围（R-554）：三条链路各一个开关，默认全开；网页上传经加速地址用短期签名凭据。

const testOrigin = "https://ks.example.com"

// postMultipart 往 url 传一个文件，headers 成对给出；返回状态码、响应头和正文。
func postMultipart(t *testing.T, c *http.Client, method, url string, fields map[string]string, name string, body []byte, headers ...string) (int, http.Header, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(body)
	mw.Close()
	req, _ := http.NewRequest(method, url, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(raw)
}

func (e *shareEnv) setAccel(base string, use AccelUse) {
	e.t.Helper()
	s, _ := e.h.Settings(e.ctx)
	s.AccelURL, s.AccelOff = base, use.off()
	if err := e.h.SaveSettings(e.ctx, s); err != nil {
		e.t.Fatal(err)
	}
}

var allOn = AccelUse{WebDownload: true, Device: true, WebUpload: true}

func TestAccelUseSettings(t *testing.T) {
	e := newShareEnv(t)
	var sv SettingsView
	e.do(e.owner, "GET", "/api/settings", nil, &sv, 200)
	if sv.AccelUse != allOn {
		t.Fatalf("三条链路默认应全开：%+v", sv.AccelUse)
	}
	base := map[string]any{"notify_default": map[string]any{}, "ai": map[string]any{}, "public_url": "", "summary_base_url": "", "summary_model": ""}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return m
	}
	e.do(e.owner, "PUT", "/api/settings", with("accel_url", "https://ks.dir.example.com:8081"), &sv, 200)
	e.do(e.owner, "PUT", "/api/settings", with("accel_use", map[string]any{"web_download": true, "device": false, "web_upload": true}), &sv, 200)
	if sv.AccelUse != (AccelUse{WebDownload: true, WebUpload: true}) {
		t.Fatalf("关掉设备链路：%+v", sv.AccelUse)
	}
	// 不传 accel_use 不改
	e.do(e.owner, "PUT", "/api/settings", base, &sv, 200)
	if sv.AccelUse.Device || !sv.AccelUse.WebDownload {
		t.Fatalf("不传 accel_use 时不应改动：%+v", sv.AccelUse)
	}

	// 设备链路：开着时下发加速地址，关了下发空（daemon 只走主地址）
	s, _ := e.h.Settings(e.ctx)
	if got := e.h.deviceConfig(s).AccelURL; got != "" {
		t.Fatalf("设备链路关了不应下发加速地址：%q", got)
	}
	e.setAccel("https://ks.dir.example.com:8081", allOn)
	s, _ = e.h.Settings(e.ctx)
	if got := e.h.deviceConfig(s).AccelURL; got != "https://ks.dir.example.com:8081" {
		t.Fatalf("设备链路开着应下发加速地址：%q", got)
	}
	// 老版本 ks：下发的配置只多一个可省略的字段，老字段不变
	b, _ := json.Marshal(e.h.deviceConfig(s))
	if !strings.Contains(string(b), `"send_last_reply"`) {
		t.Fatalf("配置应保留老字段：%s", b)
	}

	// 网页下载关了：不发下载派生密钥
	var kv accelKeyView
	e.do(e.owner, "GET", "/api/accel/key", nil, &kv, 200)
	if kv.Key == "" {
		t.Fatal("网页下载开着应发密钥")
	}
	e.setAccel("https://ks.dir.example.com:8081", AccelUse{Device: true, WebUpload: true})
	kv = accelKeyView{}
	e.do(e.owner, "GET", "/api/accel/key", nil, &kv, 200)
	if kv.Base != "" || kv.Key != "" {
		t.Fatalf("网页下载关了不应发密钥：%+v", kv)
	}
}

func TestAccelUpload(t *testing.T) {
	e := newShareEnv(t)
	png := append(append([]byte{}, pngHead...), 'u')
	// 没设加速地址：凭据接口只回空地址
	var uv accelUpView
	e.do(e.owner, "POST", "/api/accel/up-token", nil, &uv, 200, "Origin", testOrigin)
	if uv.Base != "" || uv.URL != "" {
		t.Fatalf("没设加速地址不应发上传凭据：%+v", uv)
	}
	// 加速地址就是测试服务本身（同一个 Hub 的另一条入口）
	e.setAccel(e.srv.URL, allOn)
	e.do(e.guest(), "POST", "/api/accel/up-token", nil, nil, 401, "Origin", testOrigin)
	e.do(e.owner, "POST", "/api/accel/up-token", nil, &uv, 200, "Origin", testOrigin)
	if uv.Base != e.srv.URL || !strings.HasPrefix(uv.URL, accelUpPath+"?") {
		t.Fatalf("上传凭据不对：%+v", uv)
	}
	if left := time.Until(time.Unix(uv.Exp, 0)); left <= 14*time.Minute || left > accelUpTTL {
		t.Fatalf("上传凭据应 15 分钟后过期，实际 %v", left)
	}
	anon := e.guest()
	up := e.srv.URL + uv.URL

	// 有效：不带 cookie 也能传，CORS 只放行取凭据的来源
	code, h, body := postMultipart(t, anon, "POST", up, nil, "shot.png", png, "Origin", testOrigin)
	if code != 200 || h.Get("Access-Control-Allow-Origin") != testOrigin || !strings.Contains(body, `"id"`) {
		t.Fatalf("有效凭据上传 → %d %v %s", code, h, body)
	}
	if h.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatal("不应放行凭据（cookie）")
	}
	// 预检：带进度的上传浏览器先发 OPTIONS
	req, _ := http.NewRequest("OPTIONS", up, nil)
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != testOrigin || !strings.Contains(resp.Header.Get("Access-Control-Allow-Methods"), "POST") {
		t.Fatalf("预检 → %d %v", resp.StatusCode, resp.Header)
	}
	// 别的来源：拒绝，且不放行 CORS
	code, h, _ = postMultipart(t, anon, "POST", up, nil, "shot.png", png, "Origin", "https://evil.example.com")
	if code != http.StatusForbidden || h.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("别的来源应被拒：%d %v", code, h)
	}
	req, _ = http.NewRequest("OPTIONS", up, nil)
	req.Header.Set("Origin", "https://evil.example.com")
	resp, _ = anon.Do(req)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("别的来源的预检应被拒：%d", resp.StatusCode)
	}

	// 伪造：改范围、改来源、改过期时刻、签名改一位、没有签名
	master, _ := e.h.accelMaster(e.ctx)
	forged := []string{
		strings.Replace(uv.URL, "c=user", "c=share%3Ax", 1),
		strings.Replace(uv.URL, "o=https%3A%2F%2Fks.example.com", "o=https%3A%2F%2Fevil.example.com", 1),
		strings.Replace(uv.URL, "e=", "e=1", 1),
		uv.URL[:len(uv.URL)-1] + map[bool]string{true: "0", false: "1"}[uv.URL[len(uv.URL)-1] != '0'],
		accelUpPath + "?c=user&e=9999999999&o=" + testOrigin,
		accelUpURL([]byte(strings.Repeat("k", 32)), "user", uv.Exp, testOrigin, ""), // 别的主密钥
	}
	for _, p := range forged {
		code, _, body := postMultipart(t, anon, "POST", e.srv.URL+p, nil, "shot.png", png)
		if code != http.StatusForbidden {
			t.Errorf("伪造的凭据应被拒：%s → %d %s", p, code, body)
		}
	}
	// 过期：签名正确但已过期，拒绝并写明已过期；过期时刻太远（不是 Hub 发的）也拒
	old := time.Now().Add(-time.Minute).Unix()
	code, _, body = postMultipart(t, anon, "POST", e.srv.URL+accelUpURL(master, "user", old, testOrigin, ""), nil, "shot.png", png, "Origin", testOrigin)
	if code != http.StatusForbidden || !strings.Contains(body, accelExpired) {
		t.Fatalf("过期凭据应被拒：%d %s", code, body)
	}
	far := time.Now().Add(2 * time.Hour).Unix()
	if code, _, _ := postMultipart(t, anon, "POST", e.srv.URL+accelUpURL(master, "user", far, testOrigin, ""), nil, "shot.png", png); code != http.StatusForbidden {
		t.Fatalf("过期时刻太远的凭据应被拒：%d", code)
	}

	// 跨链路复用：下载签名链接的参数拿来上传、上传凭据拿去下载，都不认
	var kv accelKeyView
	e.do(e.owner, "GET", "/api/accel/key", nil, &kv, 200)
	key, _ := hex.DecodeString(kv.Key)
	var ref struct {
		ID string `json:"id"`
	}
	_, _, body = postMultipart(t, anon, "POST", up, nil, "shot.png", png, "Origin", testOrigin)
	_ = json.Unmarshal([]byte(body), &ref)
	dl := accelFileURL(key, "user", kv.Exp, ref.ID, "", false)
	if r, _ := get(t, anon, e.srv.URL+dl); r.StatusCode != 200 {
		t.Fatalf("下载签名链接本身应可用：%d", r.StatusCode)
	}
	_, q, _ := strings.Cut(dl, "?")
	if code, _, _ := postMultipart(t, anon, "POST", e.srv.URL+accelUpPath+"?"+q+"&o="+testOrigin, nil, "shot.png", png); code != http.StatusForbidden {
		t.Fatalf("下载链接的签名不能拿来上传：%d", code)
	}
	_, uq, _ := strings.Cut(uv.URL, "?")
	if r, _ := get(t, anon, e.srv.URL+accelFilePath+ref.ID+"?"+uq); r.StatusCode != http.StatusForbidden {
		t.Fatalf("上传凭据不能拿去下载：%d", r.StatusCode)
	}

	// 访客：可上传的链接才发凭据；访客凭据只按分享范围上传（进待收队列），不能当登录范围用
	x := e.pushFixture()
	v := e.createShare(map[string]any{"name": "给动画师", "links": []string{"小王"}, "items": []map[string]any{{"kind": "asset_batch", "ref": "p1/S1", "auto": true}}})
	l := linkByName(v, "小王")
	g := e.guest()
	e.do(g, "POST", "/api/share/"+l.Token+"/accel-up", nil, nil, 403, "Origin", testOrigin)
	e.do(e.owner, "PUT", "/api/shares/"+v.ID+"/links/"+l.ID, map[string]any{"perm": "upload"}, nil, 200)
	var gv accelUpView
	e.do(g, "POST", "/api/share/"+l.Token+"/accel-up", nil, &gv, 200, "Origin", testOrigin)
	if gv.Base == "" || !strings.Contains(gv.URL, "c=share%3A"+l.ID) {
		t.Fatalf("访客上传凭据不对：%+v", gv)
	}
	fields := map[string]string{"asset": x.wheel.Code, "version": "1", "note": "经加速地址"}
	code, _, body = postMultipart(t, anon, "POST", e.srv.URL+gv.URL, fields, "wheel_v2.glb", append(append([]byte{}, glbHead...), 'y'), "Origin", testOrigin)
	var gc GuestComment
	_ = json.Unmarshal([]byte(body), &gc)
	if code != 200 || gc.FileName != "wheel_v2.glb" {
		t.Fatalf("访客经加速地址上传 → %d %s", code, body)
	}
	if code, _, _ := postMultipart(t, anon, "POST", e.srv.URL+strings.Replace(gv.URL, "c=share%3A"+l.ID, "c=user", 1), nil, "shot.png", png); code != http.StatusForbidden {
		t.Fatalf("访客凭据不能当登录范围用：%d", code)
	}
	// 改密码后旧凭据失效
	e.do(e.owner, "PUT", "/api/shares/"+v.ID, map[string]any{"password": "new-pass"}, nil, 200)
	if code, _, _ := postMultipart(t, anon, "POST", e.srv.URL+gv.URL, fields, "a.glb", append(append([]byte{}, glbHead...), 'w'), "Origin", testOrigin); code != http.StatusForbidden {
		t.Fatalf("改密码后旧凭据应失效：%d", code)
	}

	// 网页上传关了：不再发凭据，已发的也不认（网页改走主地址）
	e.setAccel(e.srv.URL, AccelUse{WebDownload: true, Device: true})
	uv = accelUpView{}
	e.do(e.owner, "POST", "/api/accel/up-token", nil, &uv, 200, "Origin", testOrigin)
	if uv.Base != "" || uv.URL != "" {
		t.Fatalf("网页上传关了不应发凭据：%+v", uv)
	}
	code, _, body = postMultipart(t, anon, "POST", up, nil, "shot.png", png, "Origin", testOrigin)
	if code != http.StatusForbidden || !strings.Contains(body, accelUpOff) {
		t.Fatalf("网页上传关了，旧凭据应被拒：%d %s", code, body)
	}
}

// 网页入口按开关改写：只开上传时不探测、静态文件从主地址加载；全关时原样返回。
func TestAccelPageLinks(t *testing.T) {
	e := newShareEnv(t)
	web := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(accelTestIndex))
	})
	h := e.h.accelPage(web)
	serve := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		return rec.Body.String()
	}
	e.setAccel("https://ks.dir.example.com:8081", AccelUse{Device: true, WebUpload: true})
	got := serve()
	if !strings.Contains(got, `"dl":false`) || !strings.Contains(got, `"up":true`) || !strings.Contains(got, "if(!A.dl)") {
		t.Fatalf("只开上传时应带开关：\n%s", got)
	}
	e.setAccel("https://ks.dir.example.com:8081", AccelUse{Device: true})
	if got := serve(); got != accelTestIndex {
		t.Fatalf("网页下载、上传都关时页面应原样返回：\n%s", got)
	}
}

// 设备向 Hub 上报 accel 状态（R-554）：Hello 带初始状态、MsgAccel 更新并广播 devices、老版本 ks 不带时省略。
func TestDeviceAccelReportToHub(t *testing.T) {
	e := newShareEnv(t)
	newDev, err := e.h.store.CreateDevice(e.ctx, "mac-new", HashToken("tok-new"))
	if err != nil {
		t.Fatal(err)
	}
	oldDev, err := e.h.store.CreateDevice(e.ctx, "mac-old", HashToken("tok-old"))
	if err != nil {
		t.Fatal(err)
	}
	cNew := &deviceConn{dev: newDev, out: make(chan protocol.Envelope, 8)}
	cOld := &deviceConn{dev: oldDev, out: make(chan protocol.Envelope, 8)}

	// 新版设备 Hello 带 accel=on，老版设备不带 accel
	e.h.handleDeviceMsg(e.ctx, cNew, protocol.Envelope{
		Type:  protocol.MsgHello,
		Hello: &protocol.Hello{Version: "0.6.0", Hostname: "new-host", Platform: "darwin/arm64", Accel: &protocol.DeviceAccel{State: "on"}},
	})
	e.h.handleDeviceMsg(e.ctx, cOld, protocol.Envelope{
		Type:  protocol.MsgHello,
		Hello: &protocol.Hello{Version: "0.5.6", Hostname: "old-host", Platform: "linux/amd64"},
	})

	var out struct {
		Devices []store.Device `json:"devices"`
	}
	e.do(e.owner, "GET", "/api/devices", nil, &out, 200)
	byName := map[string]store.Device{}
	for _, d := range out.Devices {
		byName[d.Name] = d
	}
	if byName["mac-new"].Accel == nil || byName["mac-new"].Accel.State != "on" {
		t.Fatalf("mac-new 应为 on：%+v", byName["mac-new"].Accel)
	}
	if byName["mac-old"].Accel != nil {
		t.Fatalf("老版本 mac-old 应无 accel：%+v", byName["mac-old"].Accel)
	}

	// 新版设备回退，经 MsgAccel 上报 down（带 retry_at 与 last_error）并触发 devices 广播
	sb := &sub{ch: make(chan string, 8)}
	e.h.broker.mu.Lock()
	e.h.broker.subs[sb] = struct{}{}
	e.h.broker.mu.Unlock()
	defer func() {
		e.h.broker.mu.Lock()
		delete(e.h.broker.subs, sb)
		e.h.broker.mu.Unlock()
	}()
	retry := time.Now().Add(10 * time.Minute).UTC().Truncate(time.Second)
	e.h.handleDeviceMsg(e.ctx, cNew, protocol.Envelope{
		Type:  protocol.MsgAccel,
		Accel: &protocol.DeviceAccel{State: "down", RetryAt: &retry, LastError: "探测失败：connection refused"},
	})
	select {
	case msg := <-sb.ch:
		if !strings.Contains(msg, "devices") {
			t.Fatalf("应广播 devices，实际 %q", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到 devices 广播")
	}

	out.Devices = nil
	e.do(e.owner, "GET", "/api/devices", nil, &out, 200)
	for _, d := range out.Devices {
		if d.Name == "mac-new" {
			if d.Accel == nil || d.Accel.State != "down" || d.Accel.RetryAt == nil || !d.Accel.RetryAt.Equal(retry) || !strings.Contains(d.Accel.LastError, "connection refused") {
				t.Fatalf("回退后状态不对：%+v", d.Accel)
			}
		}
	}
}
