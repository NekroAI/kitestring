package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 设备文件走加速地址（R-554）：开着时上传下载经加速地址；失败或超时改主地址重试，记下暂不可用约 10 分钟后再探测；没下发加速地址时只走主地址。

type fakeHub struct {
	srv    *httptest.Server
	name   string
	hits   atomic.Int32 // 文件请求（不含探测）
	pings  atomic.Int32
	mu     sync.Mutex
	bodies []string
	auth   []string
	fail   atomic.Int32 // 非 0：文件请求回这个状态
	slow   atomic.Bool  // 探测卡住
}

func newFakeHub(t *testing.T, name string) *fakeHub {
	f := &fakeHub{name: name}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/accel/ping" {
			f.pings.Add(1)
			if f.slow.Load() {
				time.Sleep(500 * time.Millisecond)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.bodies = append(f.bodies, string(b))
		f.auth = append(f.auth, r.Header.Get("Authorization")+"|"+r.Header.Get("X-KS-Version")+"|"+r.Header.Get("Content-Type"))
		f.mu.Unlock()
		if c := f.fail.Load(); c != 0 {
			w.WriteHeader(int(c))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"via": name, "path": r.URL.Path})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeHub) last() (body, hdr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) == 0 {
		return "", ""
	}
	return f.bodies[len(f.bodies)-1], f.auth[len(f.auth)-1]
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func accelTestDaemon(t *testing.T, main *fakeHub) (*Daemon, *fakeClock) {
	t.Helper()
	t.Setenv("KS_HOME", t.TempDir())
	d, err := New(Config{HubURL: main.srv.URL, Token: "kst_test"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.q.close() })
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	d.accel.now = clk.now
	return d, clk
}

// proxyFile 模拟 ks 经 daemon 发一次文件请求，返回状态码和响应里的 via（哪个 Hub 回的）。
func proxyFile(t *testing.T, d *Daemon, method, path, body string) (int, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("X-KS-Version", "9.9.9")
	if body != "" {
		req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	}
	rec := httptest.NewRecorder()
	d.handleFileProxy(rec, req)
	var out struct {
		Via string `json:"via"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out.Via
}

func TestAccelDeviceFiles(t *testing.T) {
	main, acc := newFakeHub(t, "main"), newFakeHub(t, "accel")
	d, clk := accelTestDaemon(t, main)

	// 没下发加速地址（老 Hub 或设备链路关了）：只走主地址
	if code, via := proxyFile(t, d, "POST", "/agent/files", "png-1"); code != 200 || via != "main" {
		t.Fatalf("没有加速地址应走主地址：%d %s", code, via)
	}
	if st := d.accel.status(); st["state"] != "off" {
		t.Fatalf("状态应为 off：%v", st)
	}

	// 下发加速地址：上传、下载、原型、资源库文件都经加速地址，带设备令牌和原来的请求头，正文不变
	sendAccelConfig(d, acc.srv.URL + "/")
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/agent/files", "png-2"},
		{"GET", "/agent/files/01ABC", ""},
		{"POST", "/agent/prototypes", "zip-1"},
		{"POST", "/agent/assets/files", "glb-1"},
	} {
		if code, via := proxyFile(t, d, c.method, c.path, c.body); code != 200 || via != "accel" {
			t.Fatalf("%s %s 应经加速地址：%d %s", c.method, c.path, code, via)
		}
		body, hdr := acc.last()
		if body != c.body || !strings.HasPrefix(hdr, "Bearer kst_test|9.9.9|") {
			t.Fatalf("%s 转发内容不对：%q %q", c.path, body, hdr)
		}
	}
	if acc.pings.Load() != 1 {
		t.Fatalf("1 分钟内只探测一次：%d", acc.pings.Load())
	}
	if st := d.accel.status(); st["state"] != "on" || st["last_via"] != "accel" {
		t.Fatalf("状态应为 on：%v", st)
	}

	// 加速地址出错（网关错误）：改主地址重发同样的正文，记下暂不可用
	acc.fail.Store(http.StatusBadGateway)
	mainHits := main.hits.Load()
	if code, via := proxyFile(t, d, "POST", "/agent/files", "png-3"); code != 200 || via != "main" {
		t.Fatalf("加速地址出错应回退主地址：%d %s", code, via)
	}
	if body, _ := main.last(); body != "png-3" || main.hits.Load() != mainHits+1 {
		t.Fatalf("主地址应收到完整正文：%q", body)
	}
	st := d.accel.status()
	if st["state"] != "down" || st["last_via"] != "main" || !strings.Contains(st["last_error"].(string), "502") {
		t.Fatalf("状态应为 down：%v", st)
	}
	// 暂不可用期间不再碰加速地址
	accHits, pings := acc.hits.Load(), acc.pings.Load()
	clk.add(9 * time.Minute)
	if _, via := proxyFile(t, d, "GET", "/agent/files/01ABC", ""); via != "main" || acc.hits.Load() != accHits || acc.pings.Load() != pings {
		t.Fatalf("10 分钟内应直接走主地址：%s", via)
	}
	// 约 10 分钟后再探测，恢复了就重新用加速地址
	acc.fail.Store(0)
	clk.add(2 * time.Minute)
	if _, via := proxyFile(t, d, "GET", "/agent/files/01ABC", ""); via != "accel" || acc.pings.Load() != pings+1 {
		t.Fatalf("到期后应再探测并恢复：%s", via)
	}

	// 加速地址连不上（关掉）：探测失败直接走主地址
	acc.srv.Close()
	clk.add(2 * time.Minute) // 探测结果过期
	if code, via := proxyFile(t, d, "POST", "/agent/prototypes", "zip-2"); code != 200 || via != "main" {
		t.Fatalf("加速地址断开应回退：%d %s", code, via)
	}
	if st := d.accel.status(); st["state"] != "down" {
		t.Fatalf("断开后状态应为 down：%v", st)
	}

	// 关掉设备链路（Hub 下发空地址）：只走主地址，清掉记过的不可用
	sendAccelConfig(d, "")
	if st := d.accel.status(); st["state"] != "off" {
		t.Fatalf("关掉后状态应为 off：%v", st)
	}
}

// 请求已发出后连接断开（探测成功、上传时断）：改主地址重发，不丢正文。
func TestAccelDeviceUploadBrokenMidway(t *testing.T) {
	main := newFakeHub(t, "main")
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/accel/ping" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		hj, _ := w.(http.Hijacker)
		c, _, _ := hj.Hijack()
		c.Close()
	}))
	defer broken.Close()
	d, _ := accelTestDaemon(t, main)
	sendAccelConfig(d, broken.URL)
	if code, via := proxyFile(t, d, "POST", "/agent/files", "big-file"); code != 200 || via != "main" {
		t.Fatalf("上传途中断开应回退：%d %s", code, via)
	}
	if body, _ := main.last(); body != "big-file" {
		t.Fatalf("主地址应收到完整正文：%q", body)
	}
	if entries, _ := os.ReadDir(accelSpoolDir()); len(entries) != 0 {
		t.Fatalf("落盘的正文传完应删掉：%v", entries)
	}
}

// 探测超时也算不可用。
func TestAccelDeviceProbeTimeout(t *testing.T) {
	main, acc := newFakeHub(t, "main"), newFakeHub(t, "accel")
	acc.slow.Store(true)
	d, _ := accelTestDaemon(t, main)
	d.accel.probeWait = 100 * time.Millisecond
	sendAccelConfig(d, acc.srv.URL)
	if _, via := proxyFile(t, d, "GET", "/agent/files/01ABC", ""); via != "main" {
		t.Fatalf("探测超时应走主地址：%s", via)
	}
	if st := d.accel.status(); st["state"] != "down" || acc.hits.Load() != 0 {
		t.Fatalf("探测超时应记不可用：%v", st)
	}
}

// 资源库推送（daemon 自己传文件）也走加速地址，失败改主地址。
func TestAccelDeviceAssetUpload(t *testing.T) {
	main, acc := newFakeHub(t, "main"), newFakeHub(t, "accel")
	d, _ := accelTestDaemon(t, main)
	sendAccelConfig(d, acc.srv.URL)
	src := filepath.Join(t.TempDir(), "wheel.glb")
	_ = os.WriteFile(src, []byte("glTF-body"), 0o600)
	var out struct {
		Via string `json:"via"`
	}
	if err := d.hubUpload(t.Context(), src, "wheel.glb", &out); err != nil || out.Via != "accel" {
		t.Fatalf("资源库文件应经加速地址：%v %s", err, out.Via)
	}
	if body, hdr := acc.last(); !strings.Contains(body, "glTF-body") || !strings.Contains(hdr, "multipart/form-data; boundary=") {
		t.Fatalf("上传内容不对：%q %q", body, hdr)
	}
	acc.fail.Store(http.StatusServiceUnavailable)
	if err := d.hubUpload(t.Context(), src, "wheel.glb", &out); err != nil || out.Via != "main" {
		t.Fatalf("加速地址出错应回退主地址：%v %s", err, out.Via)
	}
	if body, _ := main.last(); !bytes.Contains([]byte(body), []byte("glTF-body")) {
		t.Fatalf("主地址应收到完整正文：%q", body)
	}
}

func sendAccelConfig(d *Daemon, base string) {
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgConfig, Config: &protocol.DeviceConfig{AccelURL: base}})
}

func TestAccelRetry(t *testing.T) {
	for _, c := range []struct {
		method      string
		code        int
		retry, down bool
	}{
		{"POST", 200, false, false},
		{"POST", 413, false, false}, // Hub 的大小上限：主地址也一样
		{"POST", 400, false, false},
		{"POST", 502, true, true},
		{"POST", 500, true, true},
		{"POST", 401, true, true},
		{"POST", 404, true, true},
		{"GET", 404, true, false}, // 可能只是文件不存在
		{"GET", 405, true, true},
	} {
		r, dn := accelRetry(c.method, c.code)
		if r != c.retry || dn != c.down {
			t.Errorf("%s %d → retry=%v down=%v", c.method, c.code, r, dn)
		}
	}
}

// 加速地址状态变化上报（R-554）：report / onChange 覆盖 off → unknown → on → down → on → off，
// watchAccel 在连着 Hub 时收到配置后主动探测并上报，调用方取消 context 不误判 down。
func TestAccelReportAndWatch(t *testing.T) {
	main, acc := newFakeHub(t, "main"), newFakeHub(t, "accel")
	d, clk := accelTestDaemon(t, main)

	var seen []protocol.DeviceAccel
	var mu sync.Mutex
	d.accel.onChange = func(st protocol.DeviceAccel) {
		mu.Lock()
		seen = append(seen, st)
		mu.Unlock()
	}
	if r := d.accel.report(); r.State != "off" {
		t.Fatalf("初始 report 应为 off：%+v", r)
	}
	// setBase → unknown
	sendAccelConfig(d, acc.srv.URL)
	if r := d.accel.report(); r.State != "unknown" {
		t.Fatalf("下发地址后应为 unknown：%+v", r)
	}
	// 已取消的 ctx 调 pick 不应误记 down
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	if got := d.accel.pick(cctx); got != "" {
		t.Fatalf("已取消 ctx 应返回空：%q", got)
	}
	if r := d.accel.report(); r.State != "unknown" {
		t.Fatalf("取消 ctx 不应记 down：%+v", r)
	}
	// 探测成功 → on；再次 1 分钟后探测成功不重复触发 onChange
	if got := d.accel.pick(context.Background()); got != acc.srv.URL {
		t.Fatalf("探测应返回加速地址：%q", got)
	}
	clk.add(2 * time.Minute)
	if got := d.accel.pick(context.Background()); got != acc.srv.URL {
		t.Fatalf("复探应返回加速地址：%q", got)
	}
	// 失败 → down（带 retry_at 和 last_error）
	acc.fail.Store(http.StatusBadGateway)
	_, _ = proxyFile(t, d, "POST", "/agent/files", "x")
	r := d.accel.report()
	if r.State != "down" || r.RetryAt == nil || !strings.Contains(r.LastError, "502") {
		t.Fatalf("失败后应为 down：%+v", r)
	}
	// 到期恢复 → on 且清空 last_error
	acc.fail.Store(0)
	clk.add(11 * time.Minute)
	if got := d.accel.pick(context.Background()); got != acc.srv.URL {
		t.Fatalf("到期应恢复：%q", got)
	}
	if r := d.accel.report(); r.State != "on" || r.LastError != "" || r.RetryAt != nil {
		t.Fatalf("恢复后应为干净的 on：%+v", r)
	}
	// 关闭 → off
	sendAccelConfig(d, "")
	mu.Lock()
	states := make([]string, len(seen))
	for i, s := range seen {
		states[i] = s.State
	}
	mu.Unlock()
	if got := strings.Join(states, ","); got != "unknown,on,down,on,off" {
		t.Fatalf("onChange 序列不对：%s", got)
	}

	// watchAccel：连着 Hub 时收到 MsgConfig 主动探测并通过 direct 通道发 MsgAccel
	d2, _ := accelTestDaemon(t, main)
	d2.setConnected(true)
	wctx, wcancel := context.WithCancel(context.Background())
	defer wcancel()
	go d2.watchAccel(wctx)
	sendAccelConfig(d2, acc.srv.URL)
	deadline := time.After(3 * time.Second)
	var gotOn bool
	for !gotOn {
		select {
		case env := <-d2.direct:
			if env.Type == protocol.MsgAccel && env.Accel != nil && env.Accel.State == "on" {
				gotOn = true
			}
		case <-deadline:
			t.Fatal("超时未收到 watchAccel 上报的 MsgAccel(on)")
		}
	}
}
