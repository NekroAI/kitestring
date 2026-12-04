package hub

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 单设备加速地址覆盖优先级（R-554）：off > custom > follow（全局）。
func TestDeviceAccelOverridePriority(t *testing.T) {
	globalOn := Settings{AccelURL: "https://global.example.com:8443"}
	globalOff := Settings{AccelURL: "https://global.example.com:8443", AccelOff: AccelOff{Device: true}}
	globalEmpty := Settings{}

	cases := []struct {
		name string
		s    Settings
		rc   *protocol.DeviceRouteConfig
		want string
	}{
		{"默认跟随全局（全局开）", globalOn, nil, "https://global.example.com:8443"},
		{"显式 follow（全局开）", globalOn, &protocol.DeviceRouteConfig{AccelMode: protocol.DeviceAccelFollow}, "https://global.example.com:8443"},
		{"显式 follow（全局设备链路关）", globalOff, &protocol.DeviceRouteConfig{AccelMode: protocol.DeviceAccelFollow}, ""},
		{"显式 follow（全局未配置）", globalEmpty, &protocol.DeviceRouteConfig{AccelMode: protocol.DeviceAccelFollow}, ""},
		{"单设备 off 覆盖全局开", globalOn, &protocol.DeviceRouteConfig{AccelMode: protocol.DeviceAccelOff, AccelURL: "http://127.0.0.1:9000"}, ""},
		{"单设备 custom 覆盖全局开", globalOn, &protocol.DeviceRouteConfig{AccelMode: protocol.DeviceAccelCustom, AccelURL: "http://127.0.0.1:9000"}, "http://127.0.0.1:9000"},
		{"单设备 custom 覆盖全局设备链路关", globalOff, &protocol.DeviceRouteConfig{AccelMode: protocol.DeviceAccelCustom, AccelURL: "http://127.0.0.1:9000"}, "http://127.0.0.1:9000"},
		{"单设备 custom 覆盖全局未配置", globalEmpty, &protocol.DeviceRouteConfig{AccelMode: protocol.DeviceAccelCustom, AccelURL: "http://127.0.0.1:9000"}, "http://127.0.0.1:9000"},
	}
	for _, tc := range cases {
		if got := effectiveDeviceAccelURL(tc.s, tc.rc); got != tc.want {
			t.Errorf("%s：期望 %q，实际 %q", tc.name, tc.want, got)
		}
	}
}

// 设备探测接口 /api/device/ping（R-554）：需设备令牌，返回稳定的 hub_id。
func TestDevicePingAuthAndStableHubID(t *testing.T) {
	e := newShareEnv(t)
	tok := "kst_ping_tok"
	if _, err := e.h.store.CreateDevice(e.ctx, "mac-ping", HashToken(tok)); err != nil {
		t.Fatal(err)
	}
	// 无令牌拒绝
	resp, err := http.Get(e.srv.URL + "/api/device/ping")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，实际 %d", resp.StatusCode)
	}
	// 有效令牌返回 hub_id，两次调用一致
	call := func() string {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/device/ping", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("期望 200，实际 %d", r.StatusCode)
		}
		var out struct {
			HubID string `json:"hub_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.HubID
	}
	id1, id2 := call(), call()
	if id1 == "" || id1 != id2 {
		t.Fatalf("hub_id 应非空且稳定：%q vs %q", id1, id2)
	}
}

// 单设备线路设置接口、下发配置、上报状态与老版本兼容（R-554）。
func TestDeviceRouteAPIAndCompat(t *testing.T) {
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
	e.h.mu.Lock()
	e.h.conns[newDev.ID] = cNew
	e.h.conns[oldDev.ID] = cOld
	e.h.mu.Unlock()

	e.h.handleDeviceMsg(e.ctx, cNew, protocol.Envelope{
		Type: protocol.MsgHello,
		Hello: &protocol.Hello{
			Version:      "0.6.1",
			Hostname:     "new-host",
			Platform:     "darwin/arm64",
			Capabilities: []string{protocol.CapWakeSession, protocol.CapDeviceRoute},
			Accel:        &protocol.DeviceAccel{State: "off"},
			Route:        &protocol.DeviceRouteStatus{HubURL: "https://ks.example.com"},
		},
	})
	e.h.handleDeviceMsg(e.ctx, cOld, protocol.Envelope{
		Type: protocol.MsgHello,
		Hello: &protocol.Hello{
			Version:      "0.6.0",
			Hostname:     "old-host",
			Platform:     "linux/amd64",
			Capabilities: []string{protocol.CapWakeSession},
		},
	})

	// 老版本设备拒绝修改线路设置
	e.do(e.owner, "PUT", "/api/devices/"+oldDev.ID+"/route", map[string]any{
		"main_url":   "http://127.0.0.1:7310",
		"accel_mode": "off",
	}, nil, 400)

	// 参数校验：非法主地址、custom 空加速地址
	e.do(e.owner, "PUT", "/api/devices/"+newDev.ID+"/route", map[string]any{
		"main_url":   "ftp://127.0.0.1:7310",
		"accel_mode": "follow",
	}, nil, 422)
	e.do(e.owner, "PUT", "/api/devices/"+newDev.ID+"/route", map[string]any{
		"accel_mode": "custom",
		"accel_url":  "",
	}, nil, 422)

	// 新版设备保存单设备线路配置：应立刻给该设备推送含 hub_id / main_url / accel_url 的 MsgConfig
	e.do(e.owner, "PUT", "/api/devices/"+newDev.ID+"/route", map[string]any{
		"main_url":   "http://127.0.0.1:7310/",
		"accel_mode": "custom",
		"accel_url":  "http://127.0.0.1:8443/",
	}, nil, 200)
	select {
	case env := <-cNew.out:
		if env.Type != protocol.MsgConfig || env.Config == nil {
			t.Fatalf("期望 MsgConfig，实际 %+v", env)
		}
		if env.Config.HubID == "" || env.Config.MainURL != "http://127.0.0.1:7310" || env.Config.AccelURL != "http://127.0.0.1:8443" {
			t.Fatalf("下发配置不对：%+v", env.Config)
		}
	default:
		t.Fatal("保存单设备线路配置后应向在线设备下发 MsgConfig")
	}

	// 全局设置改动时，每个在线设备应按各自覆盖优先级收到不同 accel_url（newDev 仍用 custom，oldDev 用全局）
	if err := e.h.SaveSettings(e.ctx, Settings{AccelURL: "https://global.example.com:8443"}); err != nil {
		t.Fatal(err)
	}
	envNew := <-cNew.out
	envOld := <-cOld.out
	if envNew.Config.AccelURL != "http://127.0.0.1:8443" {
		t.Fatalf("newDev 应保持自定义加速地址，实际 %q", envNew.Config.AccelURL)
	}
	if envOld.Config.AccelURL != "https://global.example.com:8443" {
		t.Fatalf("oldDev 应跟随全局加速地址，实际 %q", envOld.Config.AccelURL)
	}

	// 设备上报 MsgRoute 未切换原因，GET /api/devices 应可见
	e.h.handleDeviceMsg(e.ctx, cNew, protocol.Envelope{
		Type:  protocol.MsgRoute,
		Route: &protocol.DeviceRouteStatus{HubURL: "https://ks.example.com", TargetMainURL: "http://127.0.0.1:7310", MainError: "连接目标超时"},
	})
	var out struct {
		Devices []store.Device `json:"devices"`
	}
	e.do(e.owner, "GET", "/api/devices", nil, &out, 200)
	byName := map[string]store.Device{}
	for _, d := range out.Devices {
		byName[d.Name] = d
	}
	if !byName["mac-new"].SupportsRoute || byName["mac-new"].RouteStatus == nil || byName["mac-new"].RouteStatus.MainError != "连接目标超时" {
		t.Fatalf("mac-new 状态不对：%+v", byName["mac-new"])
	}
	if byName["mac-old"].SupportsRoute {
		t.Fatalf("mac-old 应标记 supports_route=false：%+v", byName["mac-old"])
	}
}
