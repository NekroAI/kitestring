package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// R-643 验收标准 1、2、3 集成测试（结合 D-11441 / D-11462 复用 R-642 stall_alerts 机制）：
// 1. Hub 侧拒绝 caller_session 与目标 session_key 不一致的改身份请求；
// 2. 身份变动（setRole / demote / session_end）写入结构化 hub 日志（会话、改前、改后、来源、调用方）；
// 3. 常驻身份（主调度 / 主助理）被异常改掉或清掉时立即复用 stall_alerts（与 R-642 同 dedup_key 去重，不另开决策）并推送，
//    即使暂无等待需求也保持生效，常驻身份恢复在线后自动消失；
//    在线顶替（仍有在线常驻身份）不出待处理卡；
//    会话正常结束按 R-642 宽限 3 分钟、有待推进需求时才出提醒并推送。
func TestR643_RoleAuditLogCallerGuardAndResidentAlerts(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	logs := &syncBuf{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	h := New(st, logger)
	srv := httptest.NewServer(h.Handler(nil))
	t.Cleanup(srv.Close)

	// 配置通知推送（mock Bark），验收推送触发与去重
	pushed := make(chan map[string]any, 16)
	bark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		pushed <- m
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(bark.Close)

	authCookie := func() *http.Cookie {
		raw, _ := json.Marshal(map[string]any{"password": "password123"})
		resp, err := http.Post(srv.URL+"/api/auth/setup", "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("auth setup -> %d", resp.StatusCode)
		}
		return resp.Cookies()[0]
	}()
	webCall := func(method, path string, in, out any) {
		t.Helper()
		var body *bytes.Reader
		if in != nil {
			b, _ := json.Marshal(in)
			body = bytes.NewReader(b)
		} else {
			body = bytes.NewReader(nil)
		}
		req, _ := http.NewRequest(method, srv.URL+path, body)
		req.AddCookie(authCookie)
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("%s %s -> %d", method, path, resp.StatusCode)
		}
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	webCall("PUT", "/api/settings", map[string]any{
		"public_url":       "https://ks.example",
		"ai":               map[string]any{},
		"summary_base_url": "",
		"summary_model":    "",
		"notify_default": map[string]any{
			"bark": map[string]any{"server": bark.URL, "key": "k"},
		},
	}, nil)

	devToken := "kst_r643-token"
	dev, err := st.CreateDevice(ctx, "dev-r643", HashToken(devToken))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := st.ResolveProject(ctx, dev.ID, "/tmp/demo-r643", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)

	save := func(key, tool, name, state, role string) {
		t.Helper()
		x := store.Session{
			Key: key, Tool: tool, SessionID: key, DeviceID: dev.ID, ProjectID: pid,
			Name: name, State: state, Parked: state == store.StateParked,
			StartedAt: now.Add(-time.Hour), LastActiveAt: now, StateSince: now.Add(-time.Hour),
		}
		if err := st.SaveSession(ctx, x); err != nil {
			t.Fatal(err)
		}
		if role != "" {
			if _, err := st.SetRole(ctx, key, role); err != nil {
				t.Fatal(err)
			}
		}
	}
	agentPost := func(path string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+devToken)
		w := httptest.NewRecorder()
		h.Handler(nil).ServeHTTP(w, req)
		return w
	}
	waitPush := func(substr string) {
		t.Helper()
		select {
		case m := <-pushed:
			b, _ := json.Marshal(m)
			if !strings.Contains(string(b), substr) {
				t.Fatalf("推送内容应包含 %q，得到：%s", substr, string(b))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("等待包含 %q 的推送超时", substr)
		}
	}
	assertNoPush := func() {
		t.Helper()
		select {
		case m := <-pushed:
			b, _ := json.Marshal(m)
			t.Fatalf("不应再收到额外推送，却收到：%s", string(b))
		case <-time.After(150 * time.Millisecond):
		}
	}
	listAlerts := func() []store.StallAlert {
		t.Helper()
		var res struct {
			Alerts []store.StallAlert `json:"alerts"`
		}
		webCall("GET", "/api/alerts", nil, &res)
		return res.Alerts
	}
	assertNoPendingDecisions := func() {
		t.Helper()
		decs, err := st.ListDecisionsKind(ctx, []string{store.DecPending}, 100, store.KindDecision)
		if err != nil {
			t.Fatal(err)
		}
		if len(decs) != 0 {
			t.Fatalf("不应另开待处理决策，得到：%+v", decs)
		}
	}

	save("claude:pm-1", protocol.ToolClaude, "主调度甲", store.StateParked, roles.PM)
	save("claude:pm-2", protocol.ToolClaude, "主调度乙", store.StateRunning, "")
	save("claude:aide-1", protocol.ToolClaude, "主助理甲", store.StateParked, roles.Aide)
	save("claude:aide-2", protocol.ToolClaude, "主助理乙", store.StateRunning, "")
	save("agy:dev-1", protocol.ToolAgy, "开发甲", store.StateRunning, "")

	// 1. 验收 1（Hub 防冒用）：agy:dev-1 试图通过 caller_session 改 claude:pm-1 的身份 → 403 拒绝，主调度身份不变
	w := agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:pm-1",
		"role":           "dev",
		"caller_session": "agy:dev-1",
		"source":         "cli",
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("跨会话改身份应返回 403，得到 %d %s", w.Code, w.Body.String())
	}
	if s, _ := st.GetSession(ctx, "claude:pm-1"); s.Role != roles.PM {
		t.Fatalf("被拒后主调度身份不应变化，得到 %q", s.Role)
	}

	// 1b. 项目没有任何进行中或待开始需求时，主调度/主助理改身份或清身份只记审计日志，不应产生推进受阻告警或推送
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:pm-1",
		"role":           "",
		"caller_session": "claude:pm-1",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("无需求时清主调度身份应成功，得到 %d %s", w.Code, w.Body.String())
	}
	if left := listAlerts(); len(left) != 0 {
		t.Fatalf("项目无进行中/待开始需求时，清除主调度身份不应出推进受阻告警，得到：%+v", left)
	}
	assertNoPush()
	// 恢复 pm-1 身份并建一条进行中需求，验证有活跃需求时的完整告警/自动消除/手动忽略链路
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:pm-1",
		"role":           "pm",
		"caller_session": "claude:pm-1",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("恢复 pm-1 失败：%d %s", w.Code, w.Body.String())
	}
	reqActive, err := st.CreateRequirement(ctx, store.Requirement{
		ProjectID: pid, Title: "进行中的核心需求", Status: store.ReqInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.LinkSession(ctx, reqActive.ID, "agy:dev-1"); err != nil {
		t.Fatal(err)
	}

	// 2. 验收 2 + 验收 3（有进行中需求时，主调度被改成 dev → 日志记录 + 复用 stall_alerts no_pm 立即进待处理并推送，不另开决策）
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:pm-1",
		"role":           "dev",
		"caller_session": "claude:pm-1",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("本人改身份应成功，得到 %d %s", w.Code, w.Body.String())
	}
	logStr := logs.String()
	for _, want := range []string{"会话身份变动", "session=claude:pm-1", "before=pm", "after=dev", "source=cli", "caller=claude:pm-1"} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("hub 日志缺少 %q：\n%s", want, logStr)
		}
	}
	assertNoPendingDecisions()
	alerts := listAlerts()
	if len(alerts) != 1 || alerts[0].Kind != store.AlertNoPM || alerts[0].DedupKey != noPMAlertKey(pid) {
		t.Fatalf("主调度异常变更为开发后应复用 no_pm 出 1 条告警，得到：%+v", alerts)
	}
	if !strings.Contains(alerts[0].Title, "主调度已变更为开发") || alerts[0].ActionHint != "" {
		t.Fatalf("告警标题/字段不符（不应有重复处理步骤框）：%+v", alerts[0])
	}
	waitPush("原为主调度，现已变更为开发")

	// 项目仍有进行中需求时，定时巡查保持异常身份变动告警生效且不重复推送
	h.StallSweep(ctx, now.Add(5*time.Minute))
	alerts = listAlerts()
	if len(alerts) != 1 || alerts[0].DedupKey != noPMAlertKey(pid) {
		t.Fatalf("仍有进行中需求时异常变动告警应保持生效，得到：%+v", alerts)
	}
	assertNoPush()

	// 若期间出现待开始需求，与 R-642 共用同一条 no_pm 告警（补上 req_codes，不出第二条、不二次推送）
	reqReady, err := st.CreateRequirement(ctx, store.Requirement{
		ProjectID: pid, Title: "等待主调度指派的需求", Status: store.ReqReady,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, now.Add(10*time.Minute))
	alerts = listAlerts()
	if len(alerts) != 1 || len(alerts[0].ReqCodes) != 1 || alerts[0].ReqCodes[0] != reqReady.Code {
		t.Fatalf("出现待开始需求后应并入同一条 no_pm 告警，得到：%+v", alerts)
	}
	assertNoPush()

	// 3. 常驻身份恢复（pm-2 接任主调度）→ no_pm 告警自动消失，无需点已知晓
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:pm-2",
		"role":           "pm",
		"caller_session": "claude:pm-2",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pm-2 接任主调度失败：%d %s", w.Code, w.Body.String())
	}
	if left := listAlerts(); len(left) != 0 {
		t.Fatalf("恢复在线主调度后，no_pm 告警应自动消失，残留：%+v", left)
	}

	// 4. 在线常驻身份被新会话顶替（pm-1 顶掉在线的 pm-2）→ 只记 demote 日志与团队通知，不出待处理卡（D-11462 #3）
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:pm-1",
		"role":           "pm",
		"caller_session": "claude:pm-1",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pm-1 接任主调度失败：%d %s", w.Code, w.Body.String())
	}
	logStr = logs.String()
	for _, want := range []string{"session=claude:pm-2", "before=pm", "after=\"\"", "source=demote", "caller=claude:pm-1"} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("hub 日志缺少 demote 记录 %q：\n%s", want, logStr)
		}
	}
	if left := listAlerts(); len(left) != 0 {
		t.Fatalf("在线被顶替且项目仍有在线主调度时不应出告警，得到：%+v", left)
	}
	assertNoPendingDecisions()
	assertNoPush()

	// 5. 主助理异常清除身份（项目仍有活跃需求）→ 立即出 no_aide 告警并推送；若活跃需求全部结束，巡查自动消掉
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:aide-1",
		"role":           "",
		"caller_session": "claude:aide-1",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("aide-1 清除身份失败：%d %s", w.Code, w.Body.String())
	}
	alerts = listAlerts()
	if len(alerts) != 1 || alerts[0].Kind != store.AlertNoAide || alerts[0].DedupKey != noAideAlertKey(pid) {
		t.Fatalf("主助理清除身份后应立即出 1 条 no_aide 告警，得到：%+v", alerts)
	}
	waitPush("原为主助理，现已清除身份")

	// 所有待开始/进行中需求完结后，历史残留的异常变动告警应在巡查时自动消除
	if _, err := st.SetRequirementStatus(ctx, reqActive.ID, store.ReqDone); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRequirementStatus(ctx, reqReady.ID, store.ReqDone); err != nil {
		t.Fatal(err)
	}
	h.StallSweep(ctx, now.Add(11*time.Minute))
	if left := listAlerts(); len(left) != 0 {
		t.Fatalf("项目已无进行中/待开始需求后，残留的异常变动告警应自动消除，得到：%+v", left)
	}

	// 重新建立一条待开始需求并恢复主助理，继续测试主助理正常结束的 3 分钟宽限逻辑
	if _, err := st.SetRequirementStatus(ctx, reqReady.ID, store.ReqReady); err != nil {
		t.Fatal(err)
	}
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:aide-2",
		"role":           "aide",
		"caller_session": "claude:aide-2",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("aide-2 接任主助理失败：%d %s", w.Code, w.Body.String())
	}
	if left := listAlerts(); len(left) != 0 {
		t.Fatalf("主助理重新上线后，no_aide 告警应自动消失，残留：%+v", left)
	}

	// 6. 主助理会话正常结束 → 记 session_end 日志，不立即误报；满 3 分钟且有需求在等时出 no_aide 告警并推送
	prevAide, err := st.GetSession(ctx, "claude:aide-2")
	if err != nil {
		t.Fatal(err)
	}
	endedAt := now.Add(time.Minute)
	nextAide := prevAide
	nextAide.State = store.StateEnded
	nextAide.EndedAt = &endedAt
	if err := st.SaveSession(ctx, nextAide); err != nil {
		t.Fatal(err)
	}
	h.onSessionEnded(ctx, &prevAide, nextAide)
	if !strings.Contains(logs.String(), "source=session_end") {
		t.Fatalf("主助理结束应记入 hub 身份变动日志：\n%s", logs.String())
	}
	// 刚结束时处于 3 分钟宽限内，不立即报警
	h.StallSweep(ctx, now.Add(2*time.Minute))
	if left := listAlerts(); len(left) != 0 {
		t.Fatalf("主助理正常结束在 3 分钟宽限内不应误报，得到：%+v", left)
	}
	assertNoPush()

	// 超过 3 分钟仍无在线主助理且有需求 → 出 no_aide 告警并推送
	h.StallSweep(ctx, now.Add(6*time.Minute))
	alerts = listAlerts()
	if len(alerts) != 1 || alerts[0].Kind != store.AlertNoAide || alerts[0].Title != alertNoAideTitle {
		t.Fatalf("主助理结束超宽限且有需求时应出 no_aide 告警，得到：%+v", alerts)
	}
	waitPush("主助理不在线")
	assertNoPendingDecisions()
}
