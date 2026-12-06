package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-249 P3：送达状态只从记录推——消息行已标送达 → delivered；收件会话已结束 / 失联 / 标完成 → offline；
// 其余 → pending_wake，原因来自 wakeAbility（马上叫醒 / 这一轮结束后 / Codex 等用户下次发消息），只告知的写明不叫醒。
func TestDeliveryOf(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	later := now.Add(20 * time.Minute)
	got := now.Add(-time.Minute)
	queued := store.Decision{Code: "M-1", SessionKey: "k", Status: store.DecAnswered}
	fyi := store.Decision{Code: "M-2", SessionKey: "k", Status: store.DecAnswered, FYI: true}
	done := store.Decision{Code: "M-3", SessionKey: "k", Status: store.DecDelivered, DeliveredAt: &got}
	cases := []struct {
		name   string
		d      store.Decision
		x      store.Session
		ok     bool
		status string
		why    string
	}{
		{"已送达", done, store.Session{Tool: "claude", State: store.StateEnded}, true, DeliveredSt, "已送达（"},
		{"Claude 挂后台 wait：马上叫醒", queued, store.Session{Tool: "claude", State: store.StateParked, Parked: true}, true, PendingWakeSt, "立即送达（后台待命）"},
		{"Codex 前台 wait：马上叫醒", queued, store.Session{Tool: "codex", Client: "cli", State: store.StateParked, Parked: true, ParkedUntil: &later}, true, PendingWakeSt, "立即送达（终端前台待命"},
		{"Codex 没挂 wait：等用户下次发消息", queued, store.Session{Tool: "codex", Client: "app-server", State: store.StateWaitReply}, true, PendingWakeSt, "Codex 无法在后台接收，等用户下次发消息"},
		{"在跑：这一轮结束后", queued, store.Session{Tool: "claude", State: store.StateRunning}, true, PendingWakeSt, "本轮结束后送达"},
		{"只告知 + 待命：不叫醒", fyi, store.Session{Tool: "claude", State: store.StateParked, Parked: true}, true, PendingWakeSt, "仅告知，不唤醒（会话后台待命）"},
		{"只告知 + Codex 没挂 wait", fyi, store.Session{Tool: "codex", State: store.StateWaitReply}, true, PendingWakeSt, "仅告知，不唤醒：Codex 无法在后台接收"},
		{"对方已结束", queued, store.Session{Tool: "claude", State: store.StateEnded}, true, OfflineSt, "会话已结束"},
		{"对方失联", queued, store.Session{Tool: "codex", State: store.StateLost}, true, OfflineSt, "失联"},
		{"用户标完成", queued, store.Session{Tool: "claude", State: store.StateWaitReply, DoneAt: &got}, true, OfflineSt, "已归档"},
		{"会话不存在", queued, store.Session{}, false, OfflineSt, "不存在"},
		{"已关闭", store.Decision{Code: "M-4", SessionKey: "k", Status: store.DecClosed}, store.Session{Tool: "claude", State: store.StateParked, Parked: true}, true, OfflineSt, "已关闭"},
	}
	for _, c := range cases {
		e := deliveryOf(c.d, c.x, c.ok, now)
		if e.Status != c.status || !strings.Contains(e.Reason, c.why) || e.StatusLabel != deliveryLabel[c.status] || e.Code != c.d.Code {
			t.Errorf("%s：%+v，应为 %s 且原因含「%s」", c.name, e, c.status, c.why)
		}
		// R-294：只告知、按设计攒着的才算 held；要动手的、离线的都不是
		if wantHeld := c.d.FYI && c.status == PendingWakeSt; e.Held != wantHeld {
			t.Errorf("%s：held = %v，应为 %v", c.name, e.Held, wantHeld)
		}
	}
	if e := deliveryOf(queued, store.Session{Tool: "codex", Client: "cli", State: store.StateWaitReply}, true, now); e.Tool != "Codex 终端" {
		t.Errorf("工具应写显示名：%+v", e)
	}
	line := deliveryLine(deliveryOf(queued, store.Session{Key: "k", Tool: "codex", Client: "app-server", Role: "advisor", State: store.StateWaitReply}, true, now))
	if line != "- M-1 → 顾问 k（Codex App）：待送达——Codex 无法在后台接收，等用户下次发消息" {
		t.Errorf("收件人一行：%s", line)
	}
}

// 广播的身份过滤：逗号 / 顿号分隔，认中文名和别称，none 表示没身份的会话；认不出报错。
func TestParseRoleFilter(t *testing.T) {
	f, err := parseRoleFilter("dev，评审、none")
	if err != nil || !f["dev"] || !f["reviewer"] || !f[""] || len(f) != 3 {
		t.Fatalf("解析不对：%v %v", f, err)
	}
	if f, err := parseRoleFilter(" "); err != nil || len(f) != 0 {
		t.Fatalf("空的不过滤：%v %v", f, err)
	}
	if _, err := parseRoleFilter("dev,老板"); err == nil {
		t.Fatal("认不出的身份应报错")
	}
}

// 查已发消息时取正文：按会话键定位，标题里的冒号不影响；兼容 R-416/R-430 带 @设备 (系统) 署名格式。
func TestSentText(t *testing.T) {
	for in, want := range map[string]string{
		"主调度 「接入：PM」（claude:a） 留言：R-1 好了":                               "R-1 好了",
		"主调度 「接入：PM」（claude:a） 广播：已部署":                                  "已部署",
		"会话 「x」（claude:a） 留言（原本发给主助理；本项目现在没有主助理，请你处理或问用户）：问一下":          "问一下",
		"主调度 「x」（claude:a） 回复 D-3：好":                                    "好",
		"「开发辅助-2」（轻接入 · 负责：联调）claude:a @nexus-win (windows) 留言：R-430 已就绪": "R-430 已就绪",
		"「纸鸢主调度」（主调度）claude:a @nexus-mini (darwin) 广播：今晚发版":              "今晚发版",
		"「纸鸢主调度」（主调度）claude:a @nexus-mini (darwin) 回复 D-12：收到":           "收到",
		"「纸鸢主调度」（主调度）claude:a @nexus-mini (darwin) 回复 M-12：收到":           "收到",
	} {
		if got := sentText(in, "claude:a"); got != want {
			t.Errorf("%s → %q，应为 %q", in, got, want)
		}
	}
}

// R-430：收消息时的对方设备感知——发件方署名紧凑附带 @设备 (系统)，空值省略；team_tell 与 team_broadcast 均生效。
func TestSenderDeviceHeader(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	// 纯函数空值与跨平台覆盖
	for _, c := range []struct {
		name string
		x    store.Session
		want string
	}{
		{"macOS", store.Session{Key: "agy:1", Name: "主调度", Role: "pm", DeviceName: "nexus-mini", DevicePlatform: "darwin/arm64"}, "「主调度」（主调度）agy:1 @nexus-mini (darwin)"},
		{"Windows", store.Session{Key: "agy:2", Name: "开发辅助", Role: "lite", Note: "构建", DeviceName: "nexus-win", DevicePlatform: "windows/amd64"}, "「开发辅助」（轻接入 · 构建）agy:2 @nexus-win (windows)"},
		{"无平台仅设备名", store.Session{Key: "claude:3", Name: "c3", DeviceName: "devbox"}, "「c3」claude:3 @devbox"},
		{"无设备仅平台", store.Session{Key: "claude:4", Name: "c4", DevicePlatform: "linux/amd64"}, "「c4」claude:4 (linux)"},
		{"设备和平台皆空省略", store.Session{Key: "claude:5", Name: "c5", Role: "dev"}, "「c5」（开发）claude:5"},
	} {
		if got := h.senderName(ctx, c.x, ""); got != c.want {
			t.Errorf("%s: senderName = %q，应为 %q", c.name, got, c.want)
		}
	}
	// 子任务发消息仍带设备与子任务标识
	if got := h.senderName(ctx, store.Session{Key: "agy:1", Name: "主调度", Role: "pm", DeviceName: "nexus-mini", DevicePlatform: "darwin/arm64"}, "sub-7"); got != "「主调度」（主调度）agy:1 @nexus-mini (darwin) 的子任务（sub-7）" {
		t.Errorf("子任务署名不对：%q", got)
	}

	// 端到端走 HTTP：Windows 会话发 team_tell & macOS 会话发 team_broadcast，核对落库的送达抬头
	e := newShareEnv(t)
	devTok := NewDeviceToken()
	devMac, err := e.st.CreateDevice(e.ctx, "nexus-mini", HashToken(devTok))
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.SetDeviceOnline(e.ctx, devMac.ID, true, &protocol.Hello{Hostname: "mini", Platform: "darwin/arm64", Version: "0.5.3"})
	devWin, err := e.st.CreateDevice(e.ctx, "nexus-win", "hw")
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.SetDeviceOnline(e.ctx, devWin.ID, true, &protocol.Hello{Hostname: "win", Platform: "windows/amd64", Version: "0.5.3"})
	pid, err := e.st.ResolveProject(e.ctx, devMac.ID, "/repo/msg-dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, name, state, parked, started_at, last_active_at)
		VALUES('agy:mac', 'agy', 'mac', ?, ?, 'pm', 'Mac主调度', 'parked', 1, ?, ?),
		      ('agy:win', 'agy', 'win', ?, ?, 'dev', 'Win开发', 'parked', 1, ?, ?)`,
		devMac.ID, pid, now, now, devWin.ID, pid, now, now); err != nil {
		t.Fatal(err)
	}
	callAgent := func(path string, body any, out any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+devTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("POST %s → %d：%s", path, resp.StatusCode, raw)
		}
		if out != nil {
			_ = json.Unmarshal(raw, out)
		}
	}

	var tellResp struct {
		Code string `json:"code"`
	}
	callAgent("/api/agent/team/tell", map[string]any{"session_key": "agy:win", "to": "pm", "text": "Windows 编译通过"}, &tellResp)
	d, err := e.st.GetDecision(e.ctx, tellResp.Code)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Answer, "「Win开发」（开发）agy:win @nexus-win (windows) 留言：Windows 编译通过") {
		t.Fatalf("点对点送达抬头应含对方设备与系统：%q", d.Answer)
	}

	var bcResp struct {
		Codes []string `json:"codes"`
	}
	callAgent("/api/agent/team/broadcast", map[string]any{"session_key": "agy:mac", "text": "准备合入"}, &bcResp)
	if len(bcResp.Codes) != 1 {
		t.Fatalf("应广播给 Win 开发：%v", bcResp.Codes)
	}
	bd, err := e.st.GetDecision(e.ctx, bcResp.Codes[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bd.Answer, "「Mac主调度」（主调度）agy:mac @nexus-mini (darwin) 广播：准备合入") {
		t.Fatalf("广播送达抬头应含对方设备与系统：%q", bd.Answer)
	}
}
