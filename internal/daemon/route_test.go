package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/hub"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func newRouteTestDaemon(t *testing.T, hubURL, tok string) (*Daemon, *Config) {
	t.Helper()
	t.Setenv("KS_HOME", t.TempDir())
	d, err := New(Config{HubURL: hubURL, Token: tok}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.q.close() })
	var saved Config
	d.saveConfigFn = func(c Config) error {
		saved = c
		return SaveConfig(c)
	}
	return d, &saved
}

// 探测失败不切换、Hub 标识不符拒绝、缺少 Hub 标识拒绝（R-554）。
func TestMainRouteProbeFailureAndHubIDMismatch(t *testing.T) {
	const tok = "kst_route_tok"
	orig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"hub_id": "HUB-A"})
	}))
	defer orig.Close()

	// 1. 另一个 Hub（Hub 标识不符）
	otherHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"hub_id": "HUB-OTHER"})
	}))
	defer otherHub.Close()

	// 2. 返回 401（令牌不被接受）
	unauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer unauthSrv.Close()

	// 3. 返回 404（非纸鸢服务或版本过旧）
	notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFoundSrv.Close()

	// 4. 关闭的端口（连接失败）
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()

	d, saved := newRouteTestDaemon(t, orig.URL, tok)

	cases := []struct {
		name    string
		hubID   string
		target  string
		wantSub string
	}{
		{"Hub 标识不符拒绝", "HUB-A", otherHub.URL, "标识不符"},
		{"令牌 401 拒绝", "HUB-A", unauthSrv.URL, "令牌"},
		{"目标 404 拒绝", "HUB-A", notFoundSrv.URL, "纸鸢服务"},
		{"端口不可达拒绝", "HUB-A", deadURL, "无法连接"},
		{"缺少 Hub 标识拒绝", "", orig.URL, "缺少 Hub 标识"},
	}
	for _, tc := range cases {
		err := d.applyMainTarget(context.Background(), 0, tc.hubID, tc.target, orig.URL)
		if err == nil {
			t.Fatalf("%s：期望失败，实际成功", tc.name)
		}
		if d.currentHubURL() != orig.URL {
			t.Fatalf("%s：失败后不应切换主地址，期望 %q 实际 %q", tc.name, orig.URL, d.currentHubURL())
		}
		if saved.HubURL != "" {
			t.Fatalf("%s：失败后不应写回 config.json，实际写入 %+v", tc.name, saved)
		}
		rep := d.routeReport()
		if rep.HubURL != orig.URL || rep.TargetMainURL != tc.target || !strings.Contains(rep.MainError, tc.wantSub) {
			t.Fatalf("%s：上报状态不对：%+v（期望包含 %q）", tc.name, rep, tc.wantSub)
		}
	}
}

// 探测通过后切换主地址、写回本机配置、动态更新代理目标，以及恢复默认接入地址（R-554）。
func TestMainRouteSwitchPersistAndReset(t *testing.T) {
	const tok = "kst_switch_tok"
	origHit := 0
	newHit := 0
	orig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/device/ping" {
			_ = json.NewEncoder(w).Encode(map[string]string{"hub_id": "HUB-1"})
			return
		}
		origHit++
		w.WriteHeader(http.StatusOK)
	}))
	defer orig.Close()
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/device/ping" {
			_ = json.NewEncoder(w).Encode(map[string]string{"hub_id": "HUB-1"})
			return
		}
		newHit++
		w.WriteHeader(http.StatusOK)
	}))
	defer next.Close()

	d, _ := newRouteTestDaemon(t, orig.URL, tok)

	// 切换到 next
	if err := d.applyMainTarget(context.Background(), 0, "HUB-1", next.URL, orig.URL); err != nil {
		t.Fatalf("期望切换成功：%v", err)
	}
	if d.currentHubURL() != next.URL {
		t.Fatalf("内存主地址未切换：%q", d.currentHubURL())
	}
	diskCfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("读取写回的配置失败：%v", err)
	}
	if diskCfg.HubURL != next.URL || diskCfg.OriginHubURL != orig.URL || diskCfg.Token != tok {
		t.Fatalf("写回配置不对：%+v", diskCfg)
	}
	// 反向代理应动态指向新主地址
	rec := httptest.NewRecorder()
	d.proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent/ping-check", nil))
	if rec.Code != http.StatusOK || newHit != 1 || origHit != 0 {
		t.Fatalf("代理未切到新主地址：code=%d newHit=%d origHit=%d", rec.Code, newHit, origHit)
	}

	// 恢复跟随设备接入时的地址（MainURL == ""）
	if err := d.applyMainTarget(context.Background(), 0, "HUB-1", orig.URL, ""); err != nil {
		t.Fatalf("恢复原地址失败：%v", err)
	}
	diskCfg, _ = LoadConfig()
	if diskCfg.HubURL != orig.URL || diskCfg.OriginHubURL != "" {
		t.Fatalf("恢复原地址后配置不对：%+v", diskCfg)
	}
}

// 端到端实时连接验证（R-554）：
// 同一 Hub 暴露两个入口（入口 A 与入口 B），daemon 先从 A 连入：
// 1. 设为 B：探测通过、无缝切到 B、写回本机配置、Hub 侧看到新 hub_url；
// 2. 设为错误地址：探测失败、保持在 B 不断线、Hub 侧看到未切换原因；
// 3. 设为「HTTP 通但 WS 失败」地址：首次 WS 握手失败立即退回 B、不破坏本机配置、Hub 侧看到未切换原因且设备仍在线。
func TestMainRouteEndToEndWS(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := hub.New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handler := h.Handler(nil)

	srvA := httptest.NewServer(handler)
	defer srvA.Close()
	srvB := httptest.NewServer(handler)
	defer srvB.Close()

	tok := hub.NewDeviceToken()
	dev, err := st.CreateDevice(ctx, "e2e-mac", hub.HashToken(tok))
	if err != nil {
		t.Fatal(err)
	}

	ksHome := t.TempDir()
	t.Setenv("KS_HOME", ksHome)
	d, err := New(Config{HubURL: srvA.URL, Token: tok}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	runDone := make(chan error, 1)
	go func() { runDone <- d.Run(ctx) }()
	defer func() {
		cancel()
		<-runDone
	}()

	waitFor := func(desc string, cond func(store.Device) bool) store.Device {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			cur, err := st.GetDevice(context.Background(), dev.ID)
			if err == nil && cond(cur) {
				return cur
			}
			time.Sleep(40 * time.Millisecond)
		}
		cur, _ := st.GetDevice(context.Background(), dev.ID)
		t.Fatalf("等待超时：%s；当前设备状态=%+v", desc, cur)
		return store.Device{}
	}

	// 初始经 srvA 上线
	waitFor("初始上线 srvA", func(cur store.Device) bool {
		return cur.Online && cur.SupportsRoute && cur.RouteStatus != nil && cur.RouteStatus.HubURL == srvA.URL
	})

	// 1. 切换到 srvB（同一个 Hub 的另一个监听地址）
	if err := st.SetDeviceRouteConfig(ctx, dev.ID, protocol.DeviceRouteConfig{MainURL: srvB.URL, AccelMode: protocol.DeviceAccelFollow}); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveSettings(ctx, hub.Settings{}); err != nil { // 触发向在线设备下发新配置
		t.Fatal(err)
	}
	waitFor("切换并重连到 srvB", func(cur store.Device) bool {
		return cur.Online && cur.RouteStatus != nil && cur.RouteStatus.HubURL == srvB.URL && cur.RouteStatus.MainError == ""
	})
	cfgDisk, err := LoadConfig()
	if err != nil || cfgDisk.HubURL != srvB.URL || cfgDisk.OriginHubURL != srvA.URL {
		t.Fatalf("切换后 config.json 未正确写回：%+v err=%v", cfgDisk, err)
	}

	// 2. 设成错误地址（端口已关）：不切换、保持在线、上报未切换原因
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	if err := st.SetDeviceRouteConfig(ctx, dev.ID, protocol.DeviceRouteConfig{MainURL: deadURL, AccelMode: protocol.DeviceAccelFollow}); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveSettings(ctx, hub.Settings{}); err != nil {
		t.Fatal(err)
	}
	cur := waitFor("错误地址保持在 srvB 并上报未切换", func(cur store.Device) bool {
		return cur.Online && cur.RouteStatus != nil && cur.RouteStatus.HubURL == srvB.URL && cur.RouteStatus.MainError != ""
	})
	if !strings.Contains(cur.RouteStatus.MainError, "无法连接") {
		t.Fatalf("未切换原因不符合预期：%q", cur.RouteStatus.MainError)
	}
	cfgDisk, _ = LoadConfig()
	if cfgDisk.HubURL != srvB.URL {
		t.Fatalf("错误地址不应覆盖 config.json：%+v", cfgDisk)
	}

	// 3. 设成「/api/device/ping 返回正确 hub_id，但 /api/device/ws 返回 502」的地址：首次 WS 失败立即退回 srvB
	reqPing, _ := http.NewRequest(http.MethodGet, srvB.URL+"/api/device/ping", nil)
	reqPing.Header.Set("Authorization", "Bearer "+tok)
	respPing, err := http.DefaultClient.Do(reqPing)
	if err != nil {
		t.Fatal(err)
	}
	var pingOut struct {
		HubID string `json:"hub_id"`
	}
	_ = json.NewDecoder(respPing.Body).Decode(&pingOut)
	respPing.Body.Close()

	httpOnly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/device/ping" {
			_ = json.NewEncoder(w).Encode(map[string]string{"hub_id": pingOut.HubID})
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer httpOnly.Close()

	if err := st.SetDeviceRouteConfig(ctx, dev.ID, protocol.DeviceRouteConfig{MainURL: httpOnly.URL, AccelMode: protocol.DeviceAccelFollow}); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveSettings(ctx, hub.Settings{}); err != nil {
		t.Fatal(err)
	}
	cur = waitFor("WS 握手失败后自动退回 srvB 且保持在线", func(cur store.Device) bool {
		return cur.Online && cur.RouteStatus != nil && cur.RouteStatus.HubURL == srvB.URL && strings.Contains(cur.RouteStatus.MainError, "长连接握手失败")
	})
	cfgDisk, _ = LoadConfig()
	if cfgDisk.HubURL != srvB.URL {
		t.Fatalf("WS 失败回滚后不应把坏地址写入 config.json：%+v", cfgDisk)
	}
}

// R-586：转发 /agent/... 时转义过的路径原样带上——文档素材 id 带 /（rollcall:design/map.md），%2F 不能被拆成两段。
func TestProxyKeepsEscapedPath(t *testing.T) {
	var got string
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.EscapedPath()
		w.WriteHeader(http.StatusOK)
	}))
	defer hub.Close()
	d, _ := newRouteTestDaemon(t, hub.URL, "kst_test")
	rec := httptest.NewRecorder()
	d.proxy.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agent/assets/"+url.PathEscape("lore:势力/北境.md")+"?project=p", nil))
	if want := "/api/agent/assets/" + url.PathEscape("lore:势力/北境.md"); got != want {
		t.Fatalf("转发的路径：%s，应为 %s", got, want)
	}
	d.proxy.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/agent/ping-check", nil))
	if got != "/api/agent/ping-check" {
		t.Fatalf("普通路径：%s", got)
	}
}
