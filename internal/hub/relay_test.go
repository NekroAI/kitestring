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
	out, err := h.createRelay(ctx, &relayCreateIn{Body: struct {
		SessionKey string `json:"session_key" minLength:"1"`
		Doing      string `json:"doing,omitempty" doc:"做到一半的事：需求编号、做到哪、分支 / worktree"`
		Agreements string `json:"agreements,omitempty" doc:"口头约定：对话里交代、尚未落成记录的约定"`
		Caveats    string `json:"caveats,omitempty" doc:"注意事项：坑、运行中的进程、别碰的东西"`
		Force      bool   `json:"force,omitempty" doc:"人工显式强制换班：跳过低于预警线的硬门禁"`
		Reason     string `json:"reason,omitempty" doc:"换班原因说明（可省略，默认按实测上下文档位自动填写）"`
		TTLSeconds int    `json:"ttl_seconds,omitempty" minimum:"0" maximum:"3600" doc:"未接棒超时秒数，默认 180 秒（3 分钟）"`
	}{SessionKey: "agy:exp-1", Doing: "超时测试", TTLSeconds: 5}})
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
}
