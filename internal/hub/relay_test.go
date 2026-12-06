package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestRelayEndToEndHubFlow(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	srv := httptest.NewServer(h.Handler(nil))
	defer srv.Close()
	if _, err := http.Post(srv.URL+"/api/auth/setup", "application/json", strings.NewReader(`{"password":"secret-password"}`)); err != nil {
		t.Fatal(err)
	}
	loginResp, err := http.Post(srv.URL+"/api/auth/login", "application/json", strings.NewReader(`{"password":"secret-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	cookies := loginResp.Cookies()
	loginResp.Body.Close()

	// 创建设备 token 走真实 /api/agent/* 鉴权
	devToken := "kst_dev-secret-token"
	dev, err := st.CreateDevice(ctx, "mac-mini", HashToken(devToken))
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/kitestring", nil)
	if err != nil {
		t.Fatal(err)
	}

	callWeb := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, r)
		req.Header.Set("Content-Type", "application/json")
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	callAgent := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, r)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+devToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}

	// 1. 设置页 3 档阈值校验（严格递增）
	baseSettings := func(relay map[string]any) map[string]any {
		return map[string]any{
			"public_url":            "",
			"ai":                    map[string]any{},
			"summary_base_url":      "",
			"summary_model":         "",
			"notify_default":        map[string]any{},
			"context_relay_by_tool": relay,
		}
	}
	code, _ := callWeb(http.MethodPut, "/api/settings", baseSettings(map[string]any{
		"agy": map[string]any{"enabled": true, "warn": 300000, "advise": 250000, "limit": 400000},
	}))
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-monotonic thresholds, got %d", code)
	}
	code, body := callWeb(http.MethodPut, "/api/settings", baseSettings(map[string]any{
		"agy":    map[string]any{"enabled": true, "warn": 240000, "advise": 300000, "limit": 400000},
		"claude": map[string]any{"enabled": true, "warn": 180000, "advise": 240000, "limit": 320000},
	}))
	if code != http.StatusOK {
		t.Fatalf("expected 200 updating valid context relay settings, got %d: %s", code, body)
	}

	now := time.Now().UTC()
	oldID := "a1b2c3d4-0000-1111-2222-000000000001"
	newID := "e5f6a7b8-0000-1111-2222-000000000002"
	oldKey := "agy:" + oldID
	newKey := "agy:" + newID
	peerKey := "claude:peer-1"
	pmKey := "claude:pm-1"

	for _, s := range []store.Session{
		{Key: oldKey, Tool: protocol.ToolAgy, SessionID: oldID, DeviceID: dev.ID, ProjectID: projID, Model: "gemini-4-neon-high", Cwd: "/repo/kitestring", State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: newKey, Tool: protocol.ToolAgy, SessionID: newID, DeviceID: dev.ID, ProjectID: projID, Model: "gemini-4-neon-high", Cwd: "/repo/kitestring", State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: peerKey, Tool: protocol.ToolClaude, SessionID: "peer-1", DeviceID: dev.ID, ProjectID: projID, Cwd: "/repo/kitestring", State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: pmKey, Tool: protocol.ToolClaude, SessionID: "pm-1", DeviceID: dev.ID, ProjectID: projID, Cwd: "/repo/kitestring", State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = st.SetRole(ctx, oldKey, roles.Lite)
	_, _ = st.SetRole(ctx, pmKey, roles.PM)
	oldName, oldNote := "开发轻接入", "负责 R-426"
	_ = st.SetSessionName(ctx, oldKey, &oldName, &oldNote)
	keepUntil := now.Add(3 * time.Hour)
	_ = st.SetKeepOnline(ctx, oldKey, &keepUntil)
	req, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: projID, Title: "上下文换班", Status: store.ReqInProgress})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.LinkSession(ctx, req.ID, oldKey)

	// 同伴与旧会话近期互动过（近 24 小时）+ 一条未送达消息
	_, _ = st.CreateDecision(ctx, store.Decision{
		Kind: store.KindTell, ProjectID: projID, SessionKey: oldKey, AssignedBy: peerKey, Question: "团队消息", Answer: "同伴：接口结构确认好了吗？",
	})

	// 2. 低于预警线（120k < 240k）：Hub 硬门禁拒绝自主换班
	h.handleDeviceMsg(ctx, &deviceConn{dev: dev}, protocol.Envelope{
		Type:     protocol.MsgUsage,
		Contexts: []protocol.SessionContext{{Key: oldKey, Used: 120_000, Max: 1_000_000, Model: "gemini-4-neon-high"}},
	})
	code, body = callAgent(http.MethodPost, "/api/agent/relay", map[string]any{
		"session_key": oldKey,
		"doing":       "还没到阈值",
	})
	if code != http.StatusConflict || !strings.Contains(string(body), "120000") || !strings.Contains(string(body), "240000") {
		t.Fatalf("expected 409 hard gate with measured & threshold tokens, got %d: %s", code, body)
	}

	// 3. 上下文涨到 320k（通过 MsgUsage 实时同步），但仍有活跃子任务 -> 拒绝交班
	h.handleDeviceMsg(ctx, &deviceConn{dev: dev}, protocol.Envelope{
		Type:     protocol.MsgUsage,
		Contexts: []protocol.SessionContext{{Key: oldKey, Used: 320_000, Max: 1_000_000, Model: "gemini-4-neon-high"}},
	})
	if sx, err := st.GetSession(ctx, oldKey); err == nil {
		sx.Tasks = []store.BgTask{{Kind: "agent", Label: "测试子任务", StartedAt: now}}
		_ = st.SaveSession(ctx, sx)
	}
	code, body = callAgent(http.MethodPost, "/api/agent/relay", map[string]any{
		"session_key": oldKey,
		"doing":       "还有子任务在跑",
	})
	if code != http.StatusConflict || !strings.Contains(string(body), "子任务") {
		t.Fatalf("expected 409 active subagent guard, got %d: %s", code, body)
	}
	if sx, err := st.GetSession(ctx, oldKey); err == nil {
		sx.Tasks = nil
		_ = st.SaveSession(ctx, sx)
	}

	// 4. 发起交接单 H-1 成功 + 并发幂等复用
	code, body = callAgent(http.MethodPost, "/api/agent/relay", map[string]any{
		"session_key": oldKey,
		"doing":       "已完成后端接口与 store 单测",
		"agreements":  "保留旧窗口防误关提示",
		"caveats":     "勿改动 ~/.kitestring/hub.db",
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 creating relay handoff, got %d: %s", code, body)
	}
	var createRes struct {
		Handoff     store.RelayHandoff `json:"handoff"`
		Reused      bool               `json:"reused"`
		NextTitle   string             `json:"next_title"`
		Model       string             `json:"model"`
		TakeoverCmd string             `json:"takeover_cmd"`
	}
	if err := json.Unmarshal(body, &createRes); err != nil {
		t.Fatal(err)
	}
	if createRes.Handoff.Code != "H-1" || createRes.Reused || createRes.NextTitle != "开发轻接入 · 接班 #1" || createRes.Model != "gemini-4-neon-high" {
		t.Fatalf("unexpected createRes: %+v", createRes)
	}
	// 并发幂等
	code, body = callAgent(http.MethodPost, "/api/agent/relay", map[string]any{
		"session_key": oldKey,
		"doing":       "已完成后端接口与 store 单测（补充）",
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 idempotent reuse, got %d: %s", code, body)
	}
	var reuseRes struct {
		Handoff store.RelayHandoff `json:"handoff"`
		Reused  bool               `json:"reused"`
	}
	_ = json.Unmarshal(body, &reuseRes)
	if !reuseRes.Reused || reuseRes.Handoff.Code != "H-1" {
		t.Fatalf("expected reused H-1, got %+v", reuseRes)
	}

	// 记录 RelayDriver 拉起元数据
	code, _ = callAgent(http.MethodPost, "/api/agent/relay/H-1/spawned", map[string]any{
		"spawn_mode": "auto",
		"to_conv_id": newID,
		"to_title":   "开发轻接入 · 接班 #1",
		"to_tool":    "agy",
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 updating spawned metadata, got %d", code)
	}

	// 5. 新会话接棒 H-1
	code, body = callAgent(http.MethodPost, "/api/agent/relay/H-1/takeover", map[string]any{
		"session_key": newKey,
		"conv_id":     newID,
		"title":       "开发轻接入 · 接班 #1",
		"tool":        "agy",
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 takeover, got %d: %s", code, body)
	}
	var takeRes struct {
		Role          string `json:"role"`
		Name          string `json:"name"`
		MovedPending  int    `json:"moved_pending"`
		LinkedReqs    int    `json:"linked_reqs"`
		KeepOnlineSet bool   `json:"keep_online_set"`
		NotifiedPeers int    `json:"notified_peers"`
		Prompt        string `json:"prompt"`
	}
	_ = json.Unmarshal(body, &takeRes)
	if takeRes.Role != roles.Lite || takeRes.Name != oldName || takeRes.MovedPending != 1 || takeRes.LinkedReqs != 1 || !takeRes.KeepOnlineSet {
		t.Fatalf("unexpected takeover result: %+v", takeRes)
	}
	if takeRes.NotifiedPeers < 1 {
		t.Fatalf("expected peer fyi notifications (at least PM), got %d", takeRes.NotifiedPeers)
	}
	if !strings.Contains(takeRes.Prompt, "近期与同伴往来消息摘要") || !strings.Contains(takeRes.Prompt, "已完成后端接口") {
		t.Fatalf("takeover prompt missing handoff or peer digest: %s", takeRes.Prompt)
	}

	// 验证旧会话退场通知含 D-5068 防误关与 /resume <8位短ID>
	decs, err := st.ListDecisions(ctx, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	foundExit, foundPeerFYI := false, false
	for _, d := range decs {
		if d.SessionKey == oldKey && d.Kind == store.KindRole && strings.Contains(d.Answer, "/resume e5f6a7b8") && strings.Contains(d.Answer, "请勿关闭本终端窗口") && strings.Contains(d.Answer, "agy -r "+newID) {
			foundExit = true
		}
		if d.SessionKey == pmKey && d.Kind == store.KindTell && d.FYI && strings.Contains(d.Answer, "H-1") {
			foundPeerFYI = true
		}
	}
	if !foundExit {
		t.Fatal("missing D-5068 anti-misclose + /resume exit notification for old session")
	}
	if !foundPeerFYI {
		t.Fatal("missing fyi relay notification for online PM/peer")
	}

	// 6. 旧会话键自动重定向：同伴往 oldKey 发 team_tell -> 自动转送给 newKey 并在回执提示新键
	code, body = callAgent(http.MethodPost, "/api/agent/team/tell", map[string]any{
		"session_key": peerKey,
		"to":          oldKey,
		"text":        "继续联调接口",
	})
	if code != http.StatusOK {
		t.Fatalf("expected 200 redirected team_tell, got %d: %s", code, body)
	}
	var tellRes struct {
		To      string `json:"to"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &tellRes)
	if tellRes.To != newKey || !strings.Contains(tellRes.Message, newKey) || !strings.Contains(tellRes.Message, "已自动重定向") {
		t.Fatalf("expected auto-redirect to %s, got %+v", newKey, tellRes)
	}

	// 7. 通讯页与会话详情均包含交班记录及 /resume 指引
	code, body = callWeb(http.MethodGet, "/api/comms?project_id="+projID, nil)
	if code != http.StatusOK {
		t.Fatalf("expected 200 comms, got %d: %s", code, body)
	}
	var commsRes struct {
		Relays []CommsRelay `json:"relays"`
	}
	_ = json.Unmarshal(body, &commsRes)
	if len(commsRes.Relays) != 1 || commsRes.Relays[0].Code != "H-1" || commsRes.Relays[0].ResumeCmd != "/resume e5f6a7b8" || !commsRes.Relays[0].KeepWindowTip {
		t.Fatalf("unexpected comms relays: %+v", commsRes.Relays)
	}

	code, body = callWeb(http.MethodGet, "/api/comms/relays/H-1", nil)
	if code != http.StatusOK || !strings.Contains(string(body), "/resume e5f6a7b8") {
		t.Fatalf("expected 200 relay detail with /resume cmd, got %d: %s", code, body)
	}

	code, body = callWeb(http.MethodGet, "/api/sessions/"+oldKey, nil)
	if code != http.StatusOK || !strings.Contains(string(body), "/resume e5f6a7b8") {
		t.Fatalf("expected 200 old session detail with relay & /resume cmd, got %d: %s", code, body)
	}

	// 8. R-626：headless 拉起的新会话在独立后台进程里，不给 /resume 切换指引
	code, body = callAgent(http.MethodPost, "/api/agent/relay/H-1/spawned", map[string]any{"spawn_mode": "headless"})
	if code != http.StatusOK {
		t.Fatalf("expected 200 spawned headless, got %d: %s", code, body)
	}
	code, body = callWeb(http.MethodGet, "/api/comms/relays/H-1", nil)
	if code != http.StatusOK || strings.Contains(string(body), "/resume") || !strings.Contains(string(body), `"spawn_mode":"headless"`) {
		t.Fatalf("headless relay must not carry /resume guide, got %d: %s", code, body)
	}
}

func TestRelayExpiryAndCircuitBreaker(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub2.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	dev, _ := st.CreateDevice(ctx, "mac", HashToken("tok"))
	projID, _ := st.ResolveProject(ctx, dev.ID, "/repo/p", nil)
	now := time.Now().UTC()

	mkSess := func(key string) {
		_ = st.SaveSession(ctx, store.Session{
			Key: key, Tool: protocol.ToolAgy, SessionID: convIDFromSessionKey(key), DeviceID: dev.ID, ProjectID: projID,
			State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now,
		})
		_, _ = st.UpdateSessionContext(ctx, key, 350_000, 1_000_000, "gemini-4-neon-high")
	}

	// 1. 超时自动失效兜底
	mkSess("agy:exp-1")
	inExp := &relayCreateIn{}
	inExp.Body.SessionKey = "agy:exp-1"
	inExp.Body.Doing = "超时测试"
	inExp.Body.TTLSeconds = 5
	out, err := h.createRelay(ctx, inExp)
	if err != nil {
		t.Fatal(err)
	}
	if n := h.expireRelays(ctx, now.Add(10*time.Second)); n != 1 {
		t.Fatalf("expected 1 expired relay, got %d", n)
	}
	got, _ := st.GetRelayHandoff(ctx, out.Body.Handoff.Code)
	if got.Status != store.RelayExpired {
		t.Fatalf("expected expired status, got %s", got.Status)
	}
	// 旧会话未被退休，且收到了超时兜底通知
	sx, _ := st.GetSession(ctx, "agy:exp-1")
	if sx.RetiredAt != nil {
		t.Fatal("expired relay must NOT retire old session")
	}

	// 2. 同协作线 15 分钟内连续换班 >= relayCircuitMax 触发熔断
	keys := []string{"agy:cb-1", "agy:cb-2", "agy:cb-3", "agy:cb-4"}
	for _, k := range keys {
		mkSess(k)
	}
	for i := 0; i < relayCircuitMax; i++ {
		in := &relayCreateIn{}
		in.Body.SessionKey = keys[i]
		in.Body.Doing = "连续换班"
		in.Body.Force = true
		res, err := h.createRelay(ctx, in)
		if err != nil {
			t.Fatalf("hop %d createRelay failed: %v", i, err)
		}
		tk := &relayTakeoverIn{Code: res.Body.Handoff.Code}
		tk.Body.SessionKey = keys[i+1]
		if _, err := h.takeoverRelay(ctx, tk); err != nil {
			t.Fatalf("hop %d takeoverRelay failed: %v", i, err)
		}
	}
	// 第 4 次在同一协作链上应触发熔断（429）
	in4 := &relayCreateIn{}
	in4.Body.SessionKey = keys[relayCircuitMax]
	in4.Body.Doing = "应触发熔断"
	in4.Body.Force = true
	if _, err := h.createRelay(ctx, in4); err == nil || !strings.Contains(err.Error(), "熔断") {
		t.Fatalf("expected circuit breaker error on hop %d, got %v", relayCircuitMax+1, err)
	}

	// 3. 连续超时（expired）交接单也计入 15 分钟熔断，防自动拉起反复刷窗（R-427 #8）
	mkSess("agy:exp-cb")
	for i := 0; i < relayCircuitMax; i++ {
		in := &relayCreateIn{}
		in.Body.SessionKey = "agy:exp-cb"
		in.Body.Doing = "超时熔断测试"
		in.Body.TTLSeconds = 1
		if _, err := h.createRelay(ctx, in); err != nil {
			t.Fatalf("exp circuit hop %d failed: %v", i, err)
		}
		h.expireRelays(ctx, time.Now().UTC().Add(5*time.Second))
	}
	inExpCB := &relayCreateIn{}
	inExpCB.Body.SessionKey = "agy:exp-cb"
	inExpCB.Body.Doing = "应被超时熔断拦下"
	if _, err := h.createRelay(ctx, inExpCB); err == nil || !strings.Contains(err.Error(), "熔断") {
		t.Fatalf("expected circuit breaker after %d expired relays, got %v", relayCircuitMax, err)
	}
}

func TestNotifyRelayPeersFilteringAndChainedRedirect(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "peers.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	dev, _ := st.CreateDevice(ctx, "mac", HashToken("tok"))
	projID, _ := st.ResolveProject(ctx, dev.ID, "/repo/peers", nil)
	now := time.Now().UTC()
	past := now.Add(-5 * time.Minute)

	oldKey := "agy:old-main"
	newKey := "agy:new-main"
	livePeer := "claude:live-peer"
	retiredPeer1 := "agy:peer-ret-1"
	retiredPeer2 := "agy:peer-ret-2"
	peerLatest := "agy:peer-latest"
	retiredDeadOld := "agy:peer-dead-old"
	retiredDeadNew := "agy:peer-dead-new"
	offlinePeer := "claude:offline-peer"
	stoppedPeer := "claude:stopped-peer"
	bgPeer := "claude:bg-peer"

	for _, s := range []store.Session{
		{Key: oldKey, Tool: protocol.ToolAgy, SessionID: "old-main", DeviceID: dev.ID, ProjectID: projID, State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: newKey, Tool: protocol.ToolAgy, SessionID: "new-main", DeviceID: dev.ID, ProjectID: projID, State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: livePeer, Tool: protocol.ToolClaude, SessionID: "live-peer", DeviceID: dev.ID, ProjectID: projID, State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: retiredPeer1, Tool: protocol.ToolAgy, SessionID: "peer-ret-1", DeviceID: dev.ID, ProjectID: projID, State: store.StateIdle, RetiredAt: &past, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: retiredPeer2, Tool: protocol.ToolAgy, SessionID: "peer-ret-2", DeviceID: dev.ID, ProjectID: projID, State: store.StateIdle, RetiredAt: &past, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: peerLatest, Tool: protocol.ToolAgy, SessionID: "peer-latest", DeviceID: dev.ID, ProjectID: projID, State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: retiredDeadOld, Tool: protocol.ToolAgy, SessionID: "peer-dead-old", DeviceID: dev.ID, ProjectID: projID, State: store.StateIdle, RetiredAt: &past, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: retiredDeadNew, Tool: protocol.ToolAgy, SessionID: "peer-dead-new", DeviceID: dev.ID, ProjectID: projID, State: store.StateIdle, OfflineAt: &past, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: offlinePeer, Tool: protocol.ToolClaude, SessionID: "offline-peer", DeviceID: dev.ID, ProjectID: projID, State: store.StateIdle, OfflineAt: &past, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: stoppedPeer, Tool: protocol.ToolClaude, SessionID: "stopped-peer", DeviceID: dev.ID, ProjectID: projID, State: store.StateIdle, StoppedAt: &past, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: bgPeer, Tool: protocol.ToolClaude, SessionID: "bg-peer", DeviceID: dev.ID, ProjectID: projID, State: store.StateRunning, Background: true, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	// 建立同伴的两跳交班链：retiredPeer1 -> retiredPeer2 -> peerLatest，以及 retiredDeadOld -> retiredDeadNew（已下线）
	linkRelay := func(from, to string) {
		hd, _, err := st.CreateRelayHandoff(ctx, store.RelayHandoff{
			ProjectID: projID, FromSession: from, Doing: "peer relay", ExpiresAt: now.Add(5 * time.Minute),
		}, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CompleteRelayHandoff(ctx, hd.Code, to, "", "", protocol.ToolAgy, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	linkRelay(retiredPeer1, retiredPeer2)
	linkRelay(retiredPeer2, peerLatest)
	linkRelay(retiredDeadOld, retiredDeadNew)
	// 用 store API 写入 offline_at / stopped_at（SaveSession 不覆写这些列）
	if _, err := st.SetOffline(ctx, retiredDeadNew, &past); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetOffline(ctx, offlinePeer, &past); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetStopped(ctx, stoppedPeer, past); err != nil {
		t.Fatal(err)
	}

	oldSess, _ := st.GetSession(ctx, oldKey)
	newSess, _ := st.GetSession(ctx, newKey)
	hd := store.RelayHandoff{
		Code: "H-99", ProjectID: projID, FromSession: oldKey, FromName: "主线", RelaySeq: 1, Doing: "测试同伴过滤",
	}
	// prePeers 同时包含 retiredPeer1 和 peerLatest 以验证去重
	prePeers := []string{livePeer, retiredPeer1, peerLatest, retiredDeadOld, offlinePeer, stoppedPeer, bgPeer, oldKey, newKey}
	sent := h.notifyRelayPeers(ctx, hd, oldSess, newSess, prePeers, now)
	if sent != 2 {
		t.Fatalf("expected exactly 2 notified peers (livePeer + deduped peerLatest), got %d", sent)
	}

	decs, err := st.ListDecisions(ctx, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, d := range decs {
		if d.Kind == store.KindTell && d.FYI {
			got[d.SessionKey]++
		}
	}
	if got[livePeer] != 1 || got[peerLatest] != 1 || len(got) != 2 {
		t.Fatalf("unexpected notified peers map: %+v", got)
	}
}

func TestCreateRelayTOCTOUAndForceSkipSubagentAndPrompt(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "toctou.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	dev, _ := st.CreateDevice(ctx, "mac", HashToken("tok"))
	projID, _ := st.ResolveProject(ctx, dev.ID, "/repo/toctou", nil)
	now := time.Now().UTC()

	key := "agy:11112222-3333-4444-5555-666677778888"
	_ = st.SaveSession(ctx, store.Session{
		Key: key, Tool: protocol.ToolAgy, SessionID: "11112222-3333-4444-5555-666677778888", DeviceID: dev.ID, ProjectID: projID,
		State: store.StateParked, StartedAt: now, StateSince: now, LastActiveAt: now,
	})
	_, _ = st.UpdateSessionContext(ctx, key, 100_000, 1_000_000, "gemini-4-neon-high") // 低于预警线 240k

	// 1. 创建一份已过期的 pending 记录，模拟并发过期/接棒间隙（R-427 #2）
	_, _, err = st.CreateRelayHandoff(ctx, store.RelayHandoff{
		ProjectID: projID, FromSession: key, FromRole: roles.Lite, Doing: "旧待接班",
		ChainRoot: key, RelaySeq: 1, ExpiresAt: now.Add(-1 * time.Second),
	}, now.Add(-2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// 调用 createRelay（空内容）：原单已过期，UpdatePendingRelay 返回 ErrNotFound，必须回落走完空内容门禁（400）
	emptyIn := &relayCreateIn{}
	emptyIn.Body.SessionKey = key
	if _, err := h.createRelay(ctx, emptyIn); err == nil || !strings.Contains(err.Error(), "交接内容为空") {
		t.Fatalf("expected 400 empty content guard after pending expired, got %v", err)
	}
	// 调用 createRelay（有内容但低于预警线）：必须回落走防早换班硬门禁（409），不得偷偷新建残缺单
	lowIn := &relayCreateIn{}
	lowIn.Body.SessionKey = key
	lowIn.Body.Doing = "低于阈值"
	if _, err := h.createRelay(ctx, lowIn); err == nil || !strings.Contains(err.Error(), "150000") {
		t.Fatalf("expected 409 hard gate after pending expired, got %v", err)
	}
	// 确认库里没有新增残缺的 pending 单
	if list, err := st.RelaysOfSession(ctx, key); err != nil || len(list) != 1 {
		t.Fatalf("expected no malformed handoff inserted, got len=%d err=%v", len(list), err)
	}

	// 2. 残留/活跃子任务拦截 + --force 跳过并明确提示（R-427 #4）
	_, _ = st.UpdateSessionContext(ctx, key, 320_000, 1_000_000, "gemini-4-neon-high")
	if sx, err := st.GetSession(ctx, key); err == nil {
		sx.Tasks = []store.BgTask{
			{ID: "ghost-1", Kind: "agent", Label: "R-426 Deep Acceptance Reviewer", StartedAt: now},
			{ID: "sh-1", Kind: "shell", Label: "go test", StartedAt: now},
		}
		_ = st.SaveSession(ctx, sx)
	}
	blockIn := &relayCreateIn{}
	blockIn.Body.SessionKey = key
	blockIn.Body.Doing = "被幽灵子任务挡住"
	if _, err := h.createRelay(ctx, blockIn); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected 409 subagent guard mentioning --force, got %v", err)
	}
	forceIn := &relayCreateIn{}
	forceIn.Body.SessionKey = key
	forceIn.Body.Doing = "强制跳过残留子任务"
	forceIn.Body.Force = true
	res, err := h.createRelay(ctx, forceIn)
	if err != nil {
		t.Fatalf("expected --force to bypass stale subagent guard, got %v", err)
	}
	if len(res.Body.SkippedAgents) != 1 || res.Body.SkippedAgents[0] != "R-426 Deep Acceptance Reviewer" {
		t.Fatalf("expected skipped_agents populated, got %+v", res.Body.SkippedAgents)
	}
	if !strings.Contains(res.Body.Message, "强制跳过") || strings.Contains(res.Body.Message, "在线待命") {
		t.Fatalf("unexpected force relay message: %q", res.Body.Message)
	}

	// 3. Antigravity 接班 prompt 含 BypassSandbox=true 沙箱提醒，非 agy 不含（R-427 #8）
	if !strings.Contains(res.Body.TakeoverPrompt, "BypassSandbox=true") {
		t.Fatalf("expected agy takeover prompt to include BypassSandbox=true reminder, got %q", res.Body.TakeoverPrompt)
	}
	claudePrompt := buildRelayTakeoverPrompt(store.RelayHandoff{Code: "H-2", FromTool: protocol.ToolClaude, FromSession: "claude:abc"}, "研发 · 接班 #1", "ks takeover --handoff H-2")
	if strings.Contains(claudePrompt, "BypassSandbox=true") {
		t.Fatalf("claude takeover prompt should not contain agy sandbox reminder: %q", claudePrompt)
	}

	// 4. Hub 收到 SubagentStop(AgentID="*") 清除所有子任务但保留 shell 任务（R-427 #4）
	sx, _ := st.GetSession(ctx, key)
	after := applyEvent(&sx, dev.ID, projID, protocol.Event{
		Tool: protocol.ToolAgy, SessionID: sx.SessionID, Name: "SubagentStop", AgentID: "*", Time: now.Add(time.Second),
	})
	if after.Subagents != 0 || len(liveAgents(after)) != 0 {
		t.Fatalf("expected wildcard SubagentStop to clear all agent tasks, got subagents=%d live=%v", after.Subagents, liveAgents(after))
	}
	if len(after.Tasks) != 1 || after.Tasks[0].Kind != "shell" {
		t.Fatalf("expected shell tasks preserved after wildcard SubagentStop, got %+v", after.Tasks)
	}
}

func TestRelayFreshAuthGatesOutputKeepOnlineAndExempt(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r437.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "mac-r437", "tok")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/r437", nil)
	if err != nil {
		t.Fatal(err)
	}
	soloProjID, err := st.ResolveProject(ctx, dev.ID, "/repo/solo", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	pmKey := "agy:pm-r437"
	devKey := "agy:dev-r437"
	newKey := "agy:new-r437"
	soloKey := "agy:solo-r437"
	soloNewKey := "agy:solo-new-r437"
	for _, s := range []store.Session{
		{Key: pmKey, Tool: protocol.ToolAgy, SessionID: "pm-r437", DeviceID: dev.ID, ProjectID: projID, Name: "主调度", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: devKey, Tool: protocol.ToolAgy, SessionID: "dev-r437", DeviceID: dev.ID, ProjectID: projID, Name: "开发-1", State: store.StateParked, Parked: true, ContextTokens: 90_000, ContextMax: 1_000_000, Model: "gemini-4-neon-high", StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: newKey, Tool: protocol.ToolAgy, SessionID: "new-r437", DeviceID: dev.ID, ProjectID: projID, State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: soloKey, Tool: protocol.ToolAgy, SessionID: "solo-r437", DeviceID: dev.ID, ProjectID: soloProjID, Name: "独立会话", State: store.StateParked, Parked: true, ContextTokens: 60_000, ContextMax: 1_000_000, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: soloNewKey, Tool: protocol.ToolAgy, SessionID: "solo-new-r437", DeviceID: dev.ID, ProjectID: soloProjID, State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SetRole(ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, devKey, roles.Dev); err != nil {
		t.Fatal(err)
	}
	// 创建需求、待答决策与历史同伴消息，检验 --fresh 保留结构化状态且跳过近期同伴消息
	req, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: projID, Title: "测试干净换班", Status: store.ReqInProgress, Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.LinkSession(ctx, req.ID, devKey)
	_, _ = st.CreateDecision(ctx, store.Decision{Kind: store.KindTell, ProjectID: projID, SessionKey: devKey, AssignedBy: pmKey, Question: "团队消息", Answer: "这是一条旧同伴聊天记录不应出现在fresh输出中"})
	keepUntil := now.Add(3 * time.Hour)
	_ = st.SetKeepOnline(ctx, devKey, &keepUntil)

	gitCleanTrue := true
	gitCleanFalse := false

	// 1. 会话自己无授权发起 --fresh 且低于 150k 预警线：必须被防早换班门禁拒绝
	selfFresh := &relayCreateIn{}
	selfFresh.Body.SessionKey = devKey
	selfFresh.Body.Fresh = true
	selfFresh.Body.GitClean = &gitCleanTrue
	if _, err := h.createRelay(ctx, selfFresh); err == nil || !strings.Contains(err.Error(), "150000") || !strings.Contains(err.Error(), "授权") {
		t.Fatalf("expected self --fresh below 150k blocked by gate, got %v", err)
	}

	// 2. 非 PM 会话不能签发换班授权
	if _, err := h.issueRelayAuthPM(ctx, devKey, pmKey, true, "", "越权", 30); err == nil {
		t.Fatal("non-PM must not be allowed to issue relay auth")
	}
	// 有在线主调度的项目，网页不能直接跳过主调度给开发签发卡边界换班授权
	if _, err := h.issueRelayAuthWeb(ctx, devKey, true, "", "网页越过主调度", 30); err == nil || !strings.Contains(err.Error(), "主调度") {
		t.Fatalf("expected web relay-auth blocked when project has live PM, got %v", err)
	}

	// 3. 主调度签发换班授权 RA-1
	authOut, err := h.issueRelayAuthPM(ctx, pmKey, devKey, true, "接手 R-438 需求", "R-437 验收通过", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthPM failed: %v", err)
	}
	if authOut.Body.Auth.Code != "RA-1" || !strings.Contains(authOut.Body.Command, "--fresh --auth RA-1") {
		t.Fatalf("unexpected authOut: %+v", authOut.Body)
	}

	// 4. 带授权但工作区脏（git_clean=false）且无 --force：必须拒绝
	dirtyFresh := &relayCreateIn{}
	dirtyFresh.Body.SessionKey = devKey
	dirtyFresh.Body.Fresh = true
	dirtyFresh.Body.Auth = authOut.Body.Auth.Code
	dirtyFresh.Body.GitClean = &gitCleanFalse
	dirtyFresh.Body.GitDirtySummary = "已修改/暂存 1 个：a.go"
	if _, err := h.createRelay(ctx, dirtyFresh); err == nil || !strings.Contains(err.Error(), "未提交改动") {
		t.Fatalf("expected dirty workspace rejected for --fresh, got %v", err)
	}

	// 5. 带授权但 doing 非空：必须拒绝
	doingFresh := &relayCreateIn{}
	doingFresh.Body.SessionKey = devKey
	doingFresh.Body.Fresh = true
	doingFresh.Body.Auth = authOut.Body.Auth.Code
	doingFresh.Body.Doing = "还有一半没做完"
	doingFresh.Body.GitClean = &gitCleanTrue
	if _, err := h.createRelay(ctx, doingFresh); err == nil || !strings.Contains(err.Error(), "doing 为空") {
		t.Fatalf("expected non-empty doing rejected for --fresh, got %v", err)
	}

	// 6. 带主调度授权 + --fresh + doing 空 + git 干净：无需 --force 合法免门禁，记为 card_boundary
	okFresh := &relayCreateIn{}
	okFresh.Body.SessionKey = devKey
	okFresh.Body.Fresh = true
	okFresh.Body.Auth = authOut.Body.Auth.Code
	okFresh.Body.GitClean = &gitCleanTrue
	created, err := h.createRelay(ctx, okFresh)
	if err != nil {
		t.Fatalf("expected authorized card-boundary --fresh relay allowed without --force, got %v", err)
	}
	hd := created.Body.Handoff
	if !hd.Fresh || hd.Reason != "card_boundary" || hd.AuthCode != "RA-1" || hd.Task != "接手 R-438 需求" {
		t.Fatalf("unexpected card_boundary handoff: %+v", hd)
	}

	// 7. 接棒输出验证：跳过三栏和近期同伴消息，保留身份、结构化状态与新任务，且过户锁定在线
	takeIn := &relayTakeoverIn{Code: hd.Code}
	takeIn.Body.SessionKey = newKey
	takeIn.Body.Tool = protocol.ToolAgy
	taken, err := h.takeoverRelay(ctx, takeIn)
	if err != nil {
		t.Fatalf("takeoverRelay failed: %v", err)
	}
	if !taken.Body.KeepOnlineSet {
		t.Fatal("expected KeepOnlineSet=true on --fresh takeover")
	}
	if strings.Contains(taken.Body.Prompt, "近期与同伴往来消息摘要") || strings.Contains(taken.Body.Prompt, "旧同伴聊天记录") {
		t.Fatalf("--fresh takeover output must skip RecentPeerTells, got:\n%s", taken.Body.Prompt)
	}
	if strings.Contains(taken.Body.Prompt, "做到一半的事（doing）") {
		t.Fatalf("--fresh takeover output must skip 3-section handoff summary, got:\n%s", taken.Body.Prompt)
	}
	if !strings.Contains(taken.Body.Prompt, "接手 R-438 需求") || !strings.Contains(taken.Body.Prompt, req.Code) {
		t.Fatalf("--fresh takeover output must keep new task and structured state, got:\n%s", taken.Body.Prompt)
	}
	oldAfter, _ := st.GetSession(ctx, devKey)
	newAfter, _ := st.GetSession(ctx, newKey)
	if oldAfter.KeepOnlineUntil != nil || newAfter.KeepOnlineUntil == nil {
		t.Fatalf("keep_online_until must transfer from old to new: old=%v new=%v", oldAfter.KeepOnlineUntil, newAfter.KeepOnlineUntil)
	}

	// 8. 无主调度项目由用户在网页发起干净换班（无新任务）-> 新无身份会话接棒返回 StandbyHint=true 且 prompt 引导挂起 ks wait
	webAuth, err := h.issueRelayAuthWeb(ctx, soloKey, true, "", "用户卡边界换班", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthWeb for project without PM failed: %v", err)
	}
	soloIn := &relayCreateIn{}
	soloIn.Body.SessionKey = soloKey
	soloIn.Body.Fresh = true
	soloIn.Body.Auth = webAuth.Body.Auth.Code
	soloIn.Body.GitClean = &gitCleanTrue
	soloCreated, err := h.createRelay(ctx, soloIn)
	if err != nil {
		t.Fatalf("solo web-authorized --fresh relay failed: %v", err)
	}
	if !strings.Contains(soloCreated.Body.TakeoverPrompt, "ks wait") {
		t.Fatalf("fresh prompt without task must guide ks wait, got:\n%s", soloCreated.Body.TakeoverPrompt)
	}
	soloTakeIn := &relayTakeoverIn{Code: soloCreated.Body.Handoff.Code}
	soloTakeIn.Body.SessionKey = soloNewKey
	soloTakeIn.Body.Tool = protocol.ToolAgy
	soloTaken, err := h.takeoverRelay(ctx, soloTakeIn)
	if err != nil {
		t.Fatalf("solo takeover failed: %v", err)
	}
	if !soloTaken.Body.StandbyHint || !strings.Contains(soloTaken.Body.Prompt, "ks wait") {
		t.Fatalf("expected StandbyHint=true and ks wait guidance for plain session fresh takeover without task, got hint=%v prompt=%s", soloTaken.Body.StandbyHint, soloTaken.Body.Prompt)
	}

	// 9. 长任务豁免权限与名册展示校验
	if _, err := h.setRelayExemptPM(ctx, newKey, soloKey, 120, false, "非主调度越权", false); err == nil {
		t.Fatal("non-PM must not be allowed to grant relay exempt")
	}
	exOut, err := h.setRelayExemptPM(ctx, pmKey, newKey, 180, false, "跨模块大型重构", false)
	if err != nil || exOut.Body.RelayExemptUntil == nil || exOut.Body.RelayExemptReason != "跨模块大型重构" {
		t.Fatalf("setRelayExemptPM failed: %+v err=%v", exOut, err)
	}
	entry := h.toRosterEntry(exOut.Body.Session, pmKey, time.Now().UTC(), 0)
	if entry.RelayExemptUntil == nil || !strings.Contains(strings.Join(formatDispatchMeta(entry), " "), "长任务豁免") {
		t.Fatalf("expected roster entry to expose relay exempt, got %+v", entry)
	}
}

func TestRelayDoingPromptAndTakeoverOutputBranches(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r469.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "mac-r469", "tok")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/r469", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	// 1. doing 非空且含需求编号（R-466、R-467）：接棒提示词与 ks takeover 输出均显式点名需求编号、引用 doing、不给待命出口
	t.Run("doing_with_req_codes", func(t *testing.T) {
		oldKey := "agy:old-r469-req"
		newKey := "agy:new-r469-req"
		for _, s := range []store.Session{
			{Key: oldKey, Tool: protocol.ToolAgy, SessionID: "old-r469-req", DeviceID: dev.ID, ProjectID: projID, Name: "开发-req", State: store.StateRunning, ContextTokens: 320_000, ContextMax: 1_000_000, Model: "gemini-4-neon-high", StartedAt: now, StateSince: now, LastActiveAt: now},
			{Key: newKey, Tool: protocol.ToolAgy, SessionID: "new-r469-req", DeviceID: dev.ID, ProjectID: projID, State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		} {
			if err := st.SaveSession(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.UpdateSessionContext(ctx, oldKey, 320_000, 1_000_000, "gemini-4-neon-high"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetRole(ctx, oldKey, roles.Dev); err != nil {
			t.Fatal(err)
		}

		in := &relayCreateIn{}
		in.Body.SessionKey = oldKey
		in.Body.Doing = "正在推进 R-466 实现，并顺手核对 R-467 边界用例，分支 feat/r466"
		in.Body.Caveats = "勿重启线上 daemon"
		created, err := h.createRelay(ctx, in)
		if err != nil {
			t.Fatalf("createRelay failed: %v", err)
		}
		tp := created.Body.TakeoverPrompt
		if !protocol.IsRelaySpawnPrompt(tp) {
			t.Fatalf("takeover prompt must match IsRelaySpawnPrompt, got:\n%s", tp)
		}
		for _, want := range []string{"待继续需求：R-466、R-467", "交接进度（doing）：正在推进 R-466", "继续推进 R-466、R-467", "不要停在待命状态", "BypassSandbox=true"} {
			if !strings.Contains(tp, want) {
				t.Fatalf("takeover prompt missing %q, got:\n%s", want, tp)
			}
		}
		for _, forbid := range []string{"ks wait", "若当前无待立即执行的动作"} {
			if strings.Contains(tp, forbid) {
				t.Fatalf("takeover prompt must not contain standby exit %q when doing is non-empty, got:\n%s", forbid, tp)
			}
		}

		takeIn := &relayTakeoverIn{Code: created.Body.Handoff.Code}
		takeIn.Body.SessionKey = newKey
		takeIn.Body.Tool = protocol.ToolAgy
		taken, err := h.takeoverRelay(ctx, takeIn)
		if err != nil {
			t.Fatalf("takeoverRelay failed: %v", err)
		}
		idx := strings.Index(taken.Body.Prompt, "## 定向交接单")
		if idx < 0 {
			t.Fatalf("takeover output missing handoff section:\n%s", taken.Body.Prompt)
		}
		handoffSection := taken.Body.Prompt[idx:]
		for _, want := range []string{"【立即行动】", "进行中需求 R-466、R-467", "正在推进 R-466 实现", "继续推进 R-466、R-467", "不要结束本轮进入待命"} {
			if !strings.Contains(handoffSection, want) {
				t.Fatalf("takeover output handoff section missing %q, got:\n%s", want, handoffSection)
			}
		}
		if strings.Contains(handoffSection, "ks wait") {
			t.Fatalf("takeover output handoff section must not offer ks wait standby when doing is non-empty, got:\n%s", handoffSection)
		}
	})

	// 2. doing 非空但不含需求号：显式引用 doing 并要求先推进，不给待命出口
	t.Run("doing_without_req_code", func(t *testing.T) {
		oldKey := "agy:old-r469-noreq"
		newKey := "agy:new-r469-noreq"
		for _, s := range []store.Session{
			{Key: oldKey, Tool: protocol.ToolAgy, SessionID: "old-r469-noreq", DeviceID: dev.ID, ProjectID: projID, Name: "开发-noreq", State: store.StateRunning, ContextTokens: 320_000, ContextMax: 1_000_000, Model: "gemini-4-neon-high", StartedAt: now, StateSince: now, LastActiveAt: now},
			{Key: newKey, Tool: protocol.ToolAgy, SessionID: "new-r469-noreq", DeviceID: dev.ID, ProjectID: projID, State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		} {
			if err := st.SaveSession(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.UpdateSessionContext(ctx, oldKey, 320_000, 1_000_000, "gemini-4-neon-high"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetRole(ctx, oldKey, roles.Dev); err != nil {
			t.Fatal(err)
		}

		in := &relayCreateIn{}
		in.Body.SessionKey = oldKey
		in.Body.Doing = "修复构建脚本超时并补跑回归测试"
		created, err := h.createRelay(ctx, in)
		if err != nil {
			t.Fatalf("createRelay failed: %v", err)
		}
		tp := created.Body.TakeoverPrompt
		if strings.Contains(tp, "待继续需求：") {
			t.Fatalf("should not fabricate req codes when doing has none, got:\n%s", tp)
		}
		for _, want := range []string{"交接进度（doing）：修复构建脚本超时并补跑回归测试", "继续推进交接中的未完成事项", "不要停在待命状态"} {
			if !strings.Contains(tp, want) {
				t.Fatalf("takeover prompt missing %q, got:\n%s", want, tp)
			}
		}
		if strings.Contains(tp, "ks wait") {
			t.Fatalf("takeover prompt must not offer ks wait when doing is non-empty, got:\n%s", tp)
		}

		takeIn := &relayTakeoverIn{Code: created.Body.Handoff.Code}
		takeIn.Body.SessionKey = newKey
		takeIn.Body.Tool = protocol.ToolAgy
		taken, err := h.takeoverRelay(ctx, takeIn)
		if err != nil {
			t.Fatalf("takeoverRelay failed: %v", err)
		}
		idx := strings.Index(taken.Body.Prompt, "## 定向交接单")
		handoffSection := taken.Body.Prompt[idx:]
		for _, want := range []string{"【立即行动】", "doing：修复构建脚本超时并补跑回归测试", "先继续推进上述事项", "不要结束本轮进入待命"} {
			if !strings.Contains(handoffSection, want) {
				t.Fatalf("takeover output missing %q, got:\n%s", want, handoffSection)
			}
		}
		if strings.Contains(handoffSection, "ks wait") {
			t.Fatalf("takeover output must not offer ks wait standby when doing is non-empty, got:\n%s", handoffSection)
		}
	})

	// 3. doing 为空（仅填 caveats / agreements，无 task）：允许待命并给出 ks wait 指引
	t.Run("doing_empty_allows_standby", func(t *testing.T) {
		oldKey := "agy:old-r469-empty"
		newKey := "agy:new-r469-empty"
		for _, s := range []store.Session{
			{Key: oldKey, Tool: protocol.ToolAgy, SessionID: "old-r469-empty", DeviceID: dev.ID, ProjectID: projID, Name: "开发-empty", State: store.StateRunning, ContextTokens: 320_000, ContextMax: 1_000_000, Model: "gemini-4-neon-high", StartedAt: now, StateSince: now, LastActiveAt: now},
			{Key: newKey, Tool: protocol.ToolAgy, SessionID: "new-r469-empty", DeviceID: dev.ID, ProjectID: projID, State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		} {
			if err := st.SaveSession(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.UpdateSessionContext(ctx, oldKey, 320_000, 1_000_000, "gemini-4-neon-high"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetRole(ctx, oldKey, roles.Dev); err != nil {
			t.Fatal(err)
		}

		in := &relayCreateIn{}
		in.Body.SessionKey = oldKey
		in.Body.Agreements = "用户交代今天只做 P1 需求"
		in.Body.Caveats = "勿改动 prod 配置"
		created, err := h.createRelay(ctx, in)
		if err != nil {
			t.Fatalf("createRelay failed: %v", err)
		}
		tp := created.Body.TakeoverPrompt
		for _, want := range []string{"doing 为空", "ks wait", "WaitMsBeforeAsync=500", "BypassSandbox=true"} {
			if !strings.Contains(tp, want) {
				t.Fatalf("empty doing prompt should allow standby with %q, got:\n%s", want, tp)
			}
		}
		if strings.Contains(tp, "待继续需求：") {
			t.Fatalf("empty doing prompt should not include doing target, got:\n%s", tp)
		}

		takeIn := &relayTakeoverIn{Code: created.Body.Handoff.Code}
		takeIn.Body.SessionKey = newKey
		takeIn.Body.Tool = protocol.ToolAgy
		taken, err := h.takeoverRelay(ctx, takeIn)
		if err != nil {
			t.Fatalf("takeoverRelay failed: %v", err)
		}
		idx := strings.Index(taken.Body.Prompt, "## 定向交接单")
		handoffSection := taken.Body.Prompt[idx:]
		for _, want := range []string{"doing 为空", "ks wait", "WaitMsBeforeAsync=500", "BypassSandbox=true", "挂起待命"} {
			if !strings.Contains(handoffSection, want) {
				t.Fatalf("empty doing takeover output should allow standby with %q, got:\n%s", want, handoffSection)
			}
		}
		if strings.Contains(handoffSection, "【立即行动】") {
			t.Fatalf("empty doing takeover output should not emit immediate action block, got:\n%s", handoffSection)
		}

		// Claude 非 agy 工具 doing 为空时同样允许待命但不带 BypassSandbox
		claudeEmpty := buildRelayTakeoverPrompt(store.RelayHandoff{
			Code:        "H-99",
			FromTool:    protocol.ToolClaude,
			FromSession: "claude:empty-1",
			Caveats:     "注意端口",
		}, "研发 · 接班 #1", "ks takeover --handoff H-99")
		if !strings.Contains(claudeEmpty, "doing 为空") || !strings.Contains(claudeEmpty, "ks wait") || strings.Contains(claudeEmpty, "BypassSandbox=true") {
			t.Fatalf("unexpected claude empty doing prompt:\n%s", claudeEmpty)
		}
	})
}
