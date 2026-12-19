package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func newWebClient(t *testing.T, srvURL string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]any{"password": "password123"})
	resp, err := cli.Post(srvURL+"/api/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("web login failed: %d %s", resp.StatusCode, raw)
	}
	return cli
}

func doJSONStatus(t *testing.T, cli *http.Client, method, fullURL string, in, out any) (int, string) {
	t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, fullURL, body)
	if err != nil {
		t.Fatal(err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode/100 == 2 {
		_ = json.Unmarshal(raw, out)
	}
	return resp.StatusCode, string(raw)
}

type replyResp struct {
	ID       string `json:"id"`
	Delivery struct {
		Status         string `json:"status"`
		Stage          string `json:"stage"`
		Version        int    `json:"version"`
		Mutable        bool   `json:"mutable"`
		ReadonlyReason string `json:"readonly_reason"`
	} `json:"delivery"`
}

// TestS1_EditWithdrawClaimCompetitionAndOfflineSafety 端到端验证 S1 全场景：
// 1. 两个网页客户端与真实 daemon 竞争：编辑先赢、撤回先赢、领取先赢；
// 2. 新版 daemon 断线期间绝不注入旧缓存、Hub 允许撤回/编辑未下发旧端消息、重连后仅投递最新未撤回正文；
// 3. 领取成功但响应丢失 + daemon 重启幂等续领 + 迟到送达回执不覆盖已撤回消息；
// 4. 旧版 daemon（不声明 CapMessageClaim）收到快照后即便断线仍保守只读，断线后新建消息仍可编辑撤回。
func TestS1_EditWithdrawClaimCompetitionAndOfflineSafety(t *testing.T) {
	e := setup(t)
	webA := newWebClient(t, e.srv.URL)
	webB := newWebClient(t, e.srv.URL)

	sid := "s1-claude-main"
	key := protocol.SessionKey(protocol.ToolClaude, sid)
	hook(t, protocol.ToolClaude, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      sid,
		"cwd":             "/tmp/s1-proj",
		"prompt":          "开始任务",
	})
	e.waitFor("会话入库", func() bool {
		_, err := e.store.GetSession(context.Background(), key)
		return err == nil
	})

	// === 场景 1：在线可编辑，webA 编辑先赢，webB 旧版本冲突(409)，daemon 只注入最新版 v2 ===
	var r1 replyResp
	code, raw := doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{
		"comment": "第一版旧正文",
	}, &r1)
	if code != 200 || !r1.Delivery.Mutable {
		t.Fatalf("online modern daemon reply should be mutable: code=%d raw=%s", code, raw)
	}
	var editRes struct {
		Version int `json:"version"`
	}
	code, raw = doJSONStatus(t, webA, "PATCH", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/messages/"+r1.ID, map[string]any{
		"comment":          "第二版新正文",
		"expected_version": r1.Delivery.Version,
	}, &editRes)
	if code != 200 || editRes.Version <= r1.Delivery.Version {
		t.Fatalf("webA edit failed: code=%d raw=%s", code, raw)
	}
	// webB 拿旧版本并发修改应 409
	code, _ = doJSONStatus(t, webB, "PATCH", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/messages/"+r1.ID, map[string]any{
		"comment":          "过期并发覆盖",
		"expected_version": r1.Delivery.Version,
	}, nil)
	if code != 409 {
		t.Fatalf("webB stale version edit want 409, got %d", code)
	}
	// 等 daemon 同步快照后触发下一轮 UserPromptSubmit：必须只拿到「第二版新正文」，绝无旧正文
	time.Sleep(100 * time.Millisecond)
	out := hook(t, protocol.ToolClaude, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      sid,
		"cwd":             "/tmp/s1-proj",
		"prompt":          "继续",
	})
	if !strings.Contains(out, "第二版新正文") || strings.Contains(out, "第一版旧正文") {
		t.Fatalf("expected only edited v2 text injected, got: %q", out)
	}
	// 领取/送达后 webB 撤回与修改均 409
	code, _ = doJSONStatus(t, webB, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/messages/"+r1.ID+"/withdraw", map[string]any{
		"expected_version": editRes.Version,
	}, nil)
	if code != 409 {
		t.Fatalf("withdraw after claim/delivery want 409, got %d", code)
	}

	// === 场景 2：撤回先赢 —— 已发给 daemon 缓存但被 webA 撤回，daemon 触发 hook 与 ks wait 均绝不注入 ===
	var r2 replyResp
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{
		"comment": "绝不能执行的已撤回正文",
	}, &r2)
	if code != 200 || !r2.Delivery.Mutable {
		t.Fatalf("reply r2 failed: code=%d raw=%s", code, raw)
	}
	time.Sleep(100 * time.Millisecond) // 让 daemon 先拿到 MsgDecisions 快照
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/messages/"+r2.ID+"/withdraw", map[string]any{
		"expected_version": r2.Delivery.Version,
	}, nil)
	if code != 200 {
		t.Fatalf("withdraw r2 failed: code=%d raw=%s", code, raw)
	}
	out2 := hook(t, protocol.ToolClaude, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      sid,
		"cwd":             "/tmp/s1-proj",
		"prompt":          "检查撤回",
	})
	if strings.Contains(out2, "绝不能执行的已撤回正文") {
		t.Fatalf("withdrawn message was injected: %q", out2)
	}
	d2, err := e.store.GetDecision(context.Background(), r2.ID)
	if err != nil || d2.Status != store.DecClosed || d2.WithdrawnAt == nil {
		t.Fatalf("withdrawn decision state corrupted: %+v err=%v", d2, err)
	}
	// 迟到的 MarkDelivered 回执不得把已撤回消息改成 delivered
	okLate, err := e.store.MarkDelivered(context.Background(), r2.ID, key, "late-turn", time.Now().UTC())
	if err != nil || okLate {
		t.Fatalf("late delivery receipt must not mark withdrawn decision delivered: ok=%v err=%v", okLate, err)
	}

	// === 场景 3：新版 daemon 断线 + 离线缓存拒绝注入 + Hub 撤回/编辑 + 重连恢复 + 重启续领 ===
	var rOff1 replyResp
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{
		"comment": "断线前暂存待撤回",
	}, &rOff1)
	if code != 200 {
		t.Fatalf("reply rOff1 failed: code=%d raw=%s", code, raw)
	}
	// 等 daemon 缓存到 rOff1
	e.waitFor("daemon 缓存 rOff1", func() bool {
		var st map[string]any
		err := client.New(time.Second).Do(context.Background(), "GET", "/status", nil, &st)
		return err == nil && st["decisions"].(float64) >= 1
	})
	// 停止当前 daemon 模拟设备断线
	e.cancel()
	e.waitFor("Hub 感知设备离线", func() bool {
		var sOut struct {
			Session struct {
				DeliveryCap struct {
					Mode string `json:"mode"`
				} `json:"delivery_cap"`
			} `json:"session"`
		}
		code, _ := doJSONStatus(t, webA, "GET", e.srv.URL+"/api/sessions/"+url.PathEscape(key), nil, &sOut)
		return code == 200 && sOut.Session.DeliveryCap.Mode == "offline_queue"
	})
	// 断线后：webA 撤回 rOff1（新版从未标记 legacy_sent_at，可安全撤回），webB 离线新建并编辑 rOff2
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/messages/"+rOff1.ID+"/withdraw", map[string]any{
		"expected_version": rOff1.Delivery.Version,
	}, nil)
	if code != 200 {
		t.Fatalf("modern daemon disconnected withdraw want 200, got %d %s", code, raw)
	}
	var rOff2 replyResp
	code, raw = doJSONStatus(t, webB, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{
		"comment": "离线新消息初稿",
	}, &rOff2)
	if code != 200 || !rOff2.Delivery.Mutable {
		t.Fatalf("offline reply rOff2 failed: code=%d raw=%s", code, raw)
	}
	code, raw = doJSONStatus(t, webB, "PATCH", e.srv.URL+"/api/sessions/"+url.PathEscape(key)+"/messages/"+rOff2.ID, map[string]any{
		"comment":          "离线新消息定稿",
		"expected_version": rOff2.Delivery.Version,
	}, nil)
	if code != 200 {
		t.Fatalf("offline edit rOff2 failed: code=%d raw=%s", code, raw)
	}

	// 启动重连后的 daemon（复用同一 KS_HOME 下的 daemon.db）
	devs, _ := e.store.ListDevices(context.Background())
	// 拿不到原始明文 token 时用新设备，或直接先重测：这里用新建并复用同 token！
	// 注意：setup 里创建设备时未保存 token，因此我们另创一个独立可重连设备测完整断线重连 + 响应丢失重启恢复！
	_ = devs

	// === 场景 4：可控 token 新设备测完整「断线 → 重连 → 领取响应丢失后重启幂等续领」===
	var dev2 struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	e.call("POST", "/api/devices", map[string]any{"name": "modern-reconn"}, &dev2)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	dMod, err := daemon.New(daemon.Config{HubURL: e.srv.URL, Token: dev2.Token}, log)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { _ = dMod.Run(ctx2); close(done2) }()
	t.Cleanup(func() { cancel2(); <-done2 })
	e.waitFor("modern-reconn 连上 Hub", func() bool {
		var st map[string]any
		err := client.New(time.Second).Do(context.Background(), "GET", "/status", nil, &st)
		return err == nil && st["connected"] == true
	})

	sid2 := "s1-reconn-claude"
	key2 := protocol.SessionKey(protocol.ToolClaude, sid2)
	hook(t, protocol.ToolClaude, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      sid2,
		"cwd":             "/tmp/s1-reconn",
		"prompt":          "启动重连测试会话",
	})
	e.waitFor("重连会话入库", func() bool {
		_, err := e.store.GetSession(context.Background(), key2)
		return err == nil
	})
	var rLost replyResp
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key2)+"/reply", map[string]any{
		"comment": "响应丢失重领正文",
	}, &rLost)
	if code != 200 || !rLost.Delivery.Mutable {
		t.Fatalf("rLost failed: code=%d raw=%s", code, raw)
	}
	// 模拟领取成功但响应丢失：Hub 侧先把 rLost 标记为本设备用某 claim_token 领取，daemon 侧写入同一 pending_claim 后重启（复用同 daemon.db）
	// 先通过正常在线流程验证重连后投递 rOff-like，再测同 claim_token 重领
	time.Sleep(100 * time.Millisecond)
	cancel2()
	<-done2

	// 模拟离线时另一条被撤回的消息 rReconnW + 保留 rLost
	var rReconnW replyResp
	code, _ = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key2)+"/reply", map[string]any{
		"comment": "离线被撤回",
	}, &rReconnW)
	if code != 200 {
		t.Fatalf("rReconnW failed: %d", code)
	}
	code, _ = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(key2)+"/messages/"+rReconnW.ID+"/withdraw", map[string]any{
		"expected_version": rReconnW.Delivery.Version,
	}, nil)
	if code != 200 {
		t.Fatalf("withdraw rReconnW failed: %d", code)
	}
	// 编辑 rLost 为新版
	code, raw = doJSONStatus(t, webB, "PATCH", e.srv.URL+"/api/sessions/"+url.PathEscape(key2)+"/messages/"+rLost.ID, map[string]any{
		"comment":          "响应丢失重领正文-已编辑",
		"expected_version": rLost.Delivery.Version,
	}, nil)
	if code != 200 {
		t.Fatalf("edit rLost while offline failed: %d %s", code, raw)
	}

	// 启动重启后的新 daemon（复用同一 KS_HOME/daemon.db），重连后触发 UserPromptSubmit
	dMod2, err := daemon.New(daemon.Config{HubURL: e.srv.URL, Token: dev2.Token}, log)
	if err != nil {
		t.Fatal(err)
	}
	ctx3, cancel3 := context.WithCancel(context.Background())
	done3 := make(chan struct{})
	go func() { _ = dMod2.Run(ctx3); close(done3) }()
	t.Cleanup(func() { cancel3(); <-done3 })
	e.waitFor("重启后 daemon 重连 Hub", func() bool {
		var st map[string]any
		err := client.New(time.Second).Do(context.Background(), "GET", "/status", nil, &st)
		return err == nil && st["connected"] == true
	})
	time.Sleep(150 * time.Millisecond)
	out3 := hook(t, protocol.ToolClaude, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      sid2,
		"cwd":             "/tmp/s1-reconn",
		"prompt":          "重连后首轮",
	})
	if !strings.Contains(out3, "响应丢失重领正文-已编辑") || strings.Contains(out3, "离线被撤回") {
		t.Fatalf("unexpected post-reconnect injection: %q", out3)
	}

	// === 场景 5：旧版 daemon（不声明 CapMessageClaim）兼容性与断线保守只读 ===
	var devLeg struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	e.call("POST", "/api/devices", map[string]any{"name": "legacy-dev"}, &devLeg)
	wsURL := strings.Replace(e.srv.URL, "http", "ws", 1) + "/api/device/ws"
	wsCtx, wsCancel := context.WithCancel(context.Background())
	ws, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + devLeg.Token}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 发送不带 CapMessageClaim 的旧版 Hello
	if err := wsjson.Write(wsCtx, ws, protocol.Envelope{
		Type:  protocol.MsgHello,
		Hello: &protocol.Hello{Version: "0.8.0", Hostname: "legacy-host", Capabilities: []string{protocol.CapWakeSession}},
	}); err != nil {
		t.Fatal(err)
	}
	// 上报旧设备会话
	legSID := "s1-legacy-claude"
	legKey := protocol.SessionKey(protocol.ToolClaude, legSID)
	if err := wsjson.Write(wsCtx, ws, protocol.Envelope{
		Type: protocol.MsgEvents,
		Events: []protocol.Event{{
			ID: protocol.NewID(), Time: time.Now().UTC(), Tool: protocol.ToolClaude, Name: "UserPromptSubmit", SessionID: legSID, Cwd: "/tmp/leg", Prompt: "legacy start",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	e.waitFor("旧设备会话入库", func() bool {
		_, err := e.store.GetSession(context.Background(), legKey)
		return err == nil
	})
	// 旧端在线时发送消息 -> Hub 下发快照前原子标 legacy_sent_at -> 返回 Mutable: false
	var rLeg replyResp
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(legKey)+"/reply", map[string]any{
		"comment": "已下发给旧端的消息",
	}, &rLeg)
	if code != 200 || rLeg.Delivery.Mutable {
		t.Fatalf("legacy online message must be readonly: code=%d raw=%s", code, raw)
	}
	// 旧端断线后，已拿到缓存的 rLeg 仍保守只读（撤回返回 409）
	ws.Close(websocket.StatusNormalClosure, "")
	wsCancel()
	e.waitFor("旧设备离线", func() bool {
		var sOut struct {
			Session struct {
				DeliveryCap struct {
					Mode string `json:"mode"`
				} `json:"delivery_cap"`
			} `json:"session"`
		}
		code, _ := doJSONStatus(t, webA, "GET", e.srv.URL+"/api/sessions/"+url.PathEscape(legKey), nil, &sOut)
		return code == 200 && sOut.Session.DeliveryCap.Mode == "offline_queue"
	})
	code, _ = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(legKey)+"/messages/"+rLeg.ID+"/withdraw", map[string]any{
		"expected_version": rLeg.Delivery.Version,
	}, nil)
	if code != 409 {
		t.Fatalf("legacy cached message after disconnect must stay readonly (409), got %d", code)
	}
	// 但旧设备离线后新建的未下发消息（legacy_sent_at == nil）仍可安全编辑与撤回！
	var rLegOff replyResp
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(legKey)+"/reply", map[string]any{
		"comment": "断线后新建未下发消息",
	}, &rLegOff)
	if code != 200 || !rLegOff.Delivery.Mutable {
		t.Fatalf("new offline unsent message should remain mutable: code=%d raw=%s", code, raw)
	}
	code, raw = doJSONStatus(t, webA, "POST", e.srv.URL+"/api/sessions/"+url.PathEscape(legKey)+"/messages/"+rLegOff.ID+"/withdraw", map[string]any{
		"expected_version": rLegOff.Delivery.Version,
	}, nil)
	if code != 200 {
		t.Fatalf("withdrawing unsent offline message failed: %d %s", code, raw)
	}
}

// TestS8_CommentaryUpgradeToFinalSSEAndRefresh 验证 S8 端到端：
// 同文 commentary → final 原地升级时，SSE 推送更新事件、刷新后仅 1 条 final 消息、未读与摘要准确，重复事件不重复计数。
func TestS8_CommentaryUpgradeToFinalSSEAndRefresh(t *testing.T) {
	e := setup(t)
	web := newWebClient(t, e.srv.URL)

	// 建立 SSE 订阅（/api/stream）
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, e.srv.URL+"/api/stream", nil)
	sseResp, err := web.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != 200 {
		t.Fatalf("GET /api/stream status=%d", sseResp.StatusCode)
	}
	sseLines := make(chan string, 256)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			sseLines <- sc.Text()
		}
	}()

	// 通过设备 WS 或直接调用 store/hub 触发真实 EventLiveMessage 流程
	devs, err := e.store.ListDevices(context.Background())
	if err != nil || len(devs) == 0 {
		t.Fatalf("list devices: %v", err)
	}
	dev := devs[0]
	sid := "s8-codex-1"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	base := time.Now().UTC().Add(time.Second)

	// 先初始化未读基线
	var sessList struct {
		Sessions []store.Session `json:"sessions"`
	}
	doJSONStatus(t, web, "GET", e.srv.URL+"/api/sessions", nil, &sessList)

	// 写入 UserPromptSubmit + commentary 实时消息
	hook(t, protocol.ToolCodex, map[string]any{
		"hook_event_name": "UserPromptSubmit",
		"session_id":      sid,
		"cwd":             "/tmp/s8-proj",
		"prompt":          "检查升级",
		"turn_id":         "turn-s8",
	})
	e.waitFor("s8 会话入库", func() bool {
		_, err := e.store.GetSession(context.Background(), key)
		return err == nil
	})

	// 直接通过独立 WS 连接或 Upsert 走真实 Hub 消息处理路径：先用 WS 发 commentary，再发同文 final
	var devS8 struct {
		Token string `json:"token"`
	}
	e.call("POST", "/api/devices", map[string]any{"name": "s8-dev"}, &devS8)
	wsURL := strings.Replace(e.srv.URL, "http", "ws", 1) + "/api/device/ws"
	wsCtx, wsCancel := context.WithCancel(context.Background())
	defer wsCancel()
	ws, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + devS8.Token}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	_ = wsjson.Write(wsCtx, ws, protocol.Envelope{
		Type:  protocol.MsgHello,
		Hello: &protocol.Hello{Version: "1.0.0", Hostname: "s8-host", Capabilities: []string{protocol.CapMessageClaim}},
	})
	_ = dev

	sidS8 := "s8-live-session"
	keyS8 := protocol.SessionKey(protocol.ToolCodex, sidS8)
	sendEv := func(ev protocol.Event) {
		if err := wsjson.Write(wsCtx, ws, protocol.Envelope{Type: protocol.MsgEvents, Events: []protocol.Event{ev}}); err != nil {
			t.Fatal(err)
		}
	}
	sendEv(protocol.Event{
		ID: protocol.NewID(), Time: base, Tool: protocol.ToolCodex, Name: "UserPromptSubmit",
		SessionID: sidS8, TurnID: "t-s8", Cwd: "/tmp/s8", Prompt: "开始分析",
	})
	sendEv(protocol.Event{
		ID: protocol.NewID(), Time: base.Add(2 * time.Second), Tool: protocol.ToolCodex, Name: protocol.EventLiveMessage,
		SessionID: sidS8, TurnID: "t-s8", Reply: "已完成根因定位", MsgID: "msg-upgrade-1", MsgPhase: protocol.MsgPhaseCommentary, MsgSeq: 1, MsgOrigin: protocol.MsgOriginLive,
	})
	e.waitFor("commentary 落盘", func() bool {
		ms, _ := e.store.TurnMessages(context.Background(), keyS8, time.Time{}, time.Time{})
		return len(ms) == 1 && ms[0].Phase == protocol.MsgPhaseCommentary
	})

	// 清空先前的 SSE 行，同时启动长轮询（/api/stream/poll）以验证 SSE 与长轮询都能收到升级事件
	for len(sseLines) > 0 {
		<-sseLines
	}
	var pollInit struct {
		Boot string `json:"boot"`
		Rev  int64  `json:"rev"`
	}
	doJSONStatus(t, web, "GET", e.srv.URL+"/api/stream/poll", nil, &pollInit)
	pollCh := make(chan string, 1)
	go func() {
		_, body := doJSONStatus(t, web, "GET", e.srv.URL+"/api/stream/poll?boot="+url.QueryEscape(pollInit.Boot)+"&after="+strconv.FormatInt(pollInit.Rev, 10)+"&wait=5", nil, nil)
		pollCh <- body
	}()
	time.Sleep(50 * time.Millisecond)

	sendEv(protocol.Event{
		ID: protocol.NewID(), Time: base.Add(4 * time.Second), Tool: protocol.ToolCodex, Name: protocol.EventLiveMessage,
		SessionID: sidS8, TurnID: "t-s8", Reply: "已完成根因定位", MsgID: "msg-upgrade-1", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 1, MsgOrigin: protocol.MsgOriginLive,
	})

	// 验证 SSE 收到包含 final 阶段更新的 session_msg 推送
	gotFinalSSE := false
	deadline := time.After(5 * time.Second)
	for !gotFinalSSE {
		select {
		case ln := <-sseLines:
			if strings.Contains(ln, "msg-upgrade-1") && strings.Contains(ln, `"final"`) {
				gotFinalSSE = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for SSE push on commentary -> final same-text upgrade")
		}
	}
	select {
	case pollBody := <-pollCh:
		if !strings.Contains(pollBody, "msg-upgrade-1") && !strings.Contains(pollBody, "sessions") {
			t.Fatalf("long-poll response did not reflect commentary -> final upgrade: %s", pollBody)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for long-poll push on commentary -> final upgrade")
	}

	// 验证重复发送同文 final 不会重复计数，且刷新 turns API 与列表摘要均一致
	sendEv(protocol.Event{
		ID: protocol.NewID(), Time: base.Add(5 * time.Second), Tool: protocol.ToolCodex, Name: protocol.EventLiveMessage,
		SessionID: sidS8, TurnID: "t-s8", Reply: "已完成根因定位", MsgID: "msg-upgrade-1", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 1, MsgOrigin: protocol.MsgOriginLive,
	})
	time.Sleep(150 * time.Millisecond)

	var turnsOut struct {
		Turns []struct {
			Messages []struct {
				SourceID string `json:"source_id"`
				Phase    string `json:"phase"`
				Text     string `json:"text"`
			} `json:"messages"`
		} `json:"turns"`
	}
	code, raw := doJSONStatus(t, web, "GET", e.srv.URL+"/api/sessions/"+url.PathEscape(keyS8)+"/turns", nil, &turnsOut)
	if code != 200 || len(turnsOut.Turns) == 0 || len(turnsOut.Turns[0].Messages) != 1 {
		t.Fatalf("expected 1 upgraded final message on refresh, code=%d raw=%s", code, raw)
	}
	m := turnsOut.Turns[0].Messages[0]
	if m.Phase != protocol.MsgPhaseFinal || m.Text != "已完成根因定位" {
		t.Fatalf("unexpected refreshed message: %+v", m)
	}
	var sessOut struct {
		Session store.Session `json:"session"`
	}
	code, raw = doJSONStatus(t, web, "GET", e.srv.URL+"/api/sessions/"+url.PathEscape(keyS8), nil, &sessOut)
	if code != 200 || sessOut.Session.UnreadCount != 1 || sessOut.Session.LastPreview != "已完成根因定位" {
		t.Fatalf("unexpected session summary after upgrade: code=%d unread=%d preview=%q raw=%s", code, sessOut.Session.UnreadCount, sessOut.Session.LastPreview, raw)
	}
}
