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

// R-643 验收标准 1、2、3 集成测试：
// 1. Hub 侧拒绝 caller_session 与目标 session_key 不一致的改身份与接棒请求；
// 2. 身份变动（setRole / demote / relay_takeover / session_end）写入结构化 hub 日志（会话、改前、改后、来源、调用方）；
// 3. 常驻身份（主调度 / 主助理）被变更、在线被更换或意外结束时，在「待处理」出一条高风险硬规则提醒并触发推送；
//    用户确认或常驻身份恢复在线后自动关闭，不留待转交孤儿。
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

	// 配置通知推送（mock Bark），验收推送触发
	pushed := make(chan map[string]any, 16)
	bark := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		pushed <- m
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(bark.Close)

	// 初始化密码并登录拿 cookie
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

	save := func(key, tool, name, state string, role string) {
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
	pendingAlerts := func(role string) []store.Decision {
		list, err := st.ListDecisionsKind(ctx, []string{store.DecPending}, 100, store.KindDecision)
		if err != nil {
			t.Fatal(err)
		}
		var out []store.Decision
		for _, d := range list {
			if d.ProjectID == pid && d.AboutRole == role {
				out = append(out, d)
			}
		}
		return out
	}

	save("claude:pm-1", protocol.ToolClaude, "主调度甲", store.StateParked, roles.PM)
	save("claude:pm-2", protocol.ToolClaude, "主调度乙", store.StateRunning, "")
	save("claude:aide-1", protocol.ToolClaude, "主助理甲", store.StateParked, roles.Aide)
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

	// 2. 验收 2 + 验收 3（常驻身份被改成 dev → 日志记录 + 待处理出一条 + 推送）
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
	alerts := pendingAlerts(roles.PM)
	if len(alerts) != 1 || alerts[0].Hard != "gate" || alerts[0].Risk != store.RiskHigh {
		t.Fatalf("主调度被改成开发后应在待处理出 1 条高风险硬规则提醒，得到：%+v", alerts)
	}
	waitPush("主调度已变更为开发")

	// 3. 常驻身份恢复（pm-2 接任主调度）→ 旧待处理提醒自动关闭
	w = agentPost("/api/agent/sessions/role", map[string]any{
		"session_key":    "claude:pm-2",
		"role":           "pm",
		"caller_session": "claude:pm-2",
		"source":         "cli",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("pm-2 接任主调度失败：%d %s", w.Code, w.Body.String())
	}
	if left := pendingAlerts(roles.PM); len(left) != 0 {
		t.Fatalf("项目恢复在线主调度后，旧待处理提醒应自动关闭，残留：%+v", left)
	}
	if closedAlert, _ := st.GetDecision(ctx, alerts[0].ID); closedAlert.Status != store.DecClosed {
		t.Fatalf("旧提醒状态应为 closed，得到 %s", closedAlert.Status)
	}

	// 4. 在线常驻身份被别的会话更换（pm-1 顶掉在线的 pm-2）→ demote 日志 + 待处理出一条「已被更换」+ 推送 + 用户确认后自动关闭不留孤儿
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
	repAlerts := pendingAlerts(roles.PM)
	if len(repAlerts) != 1 || !strings.Contains(repAlerts[0].Question, "已被更换") {
		t.Fatalf("在线主调度被更换应出一条待处理提醒，得到：%+v", repAlerts)
	}
	waitPush("主调度已被更换")

	// 用户点「已知晓」确认 → 自动关闭，/api/scopes/pending 零待处理、零孤儿
	webCall("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": repAlerts[0].Code, "answer": residentRoleAckOption}},
	}, nil)
	if dAfter, _ := st.GetDecision(ctx, repAlerts[0].ID); dAfter.Status != store.DecClosed {
		t.Fatalf("用户确认常驻身份告警后应直接关闭，避免待转交孤儿，得到 status=%s", dAfter.Status)
	}
	var pendingScope struct {
		Total    int                   `json:"total"`
		Projects []ScopePendingProject `json:"projects"`
	}
	webCall("GET", "/api/scopes/pending", nil, &pendingScope)
	for _, p := range pendingScope.Projects {
		if p.Orphans != 0 {
			t.Fatalf("确认后的常驻身份告警不应计入待转交孤儿：%+v", p)
		}
	}

	// 5. 常驻身份会话意外结束（主助理 aide-1 SessionEnd）→ 日志 + 待处理 + 推送
	prevAide, err := st.GetSession(ctx, "claude:aide-1")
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
	aideAlerts := pendingAlerts(roles.Aide)
	if len(aideAlerts) != 1 || !strings.Contains(aideAlerts[0].Question, "主助理会话已结束") {
		t.Fatalf("主助理意外结束应出待处理提醒，得到：%+v", aideAlerts)
	}
	waitPush("主助理会话已结束")
	if !strings.Contains(logs.String(), "source=session_end") {
		t.Fatalf("主助理结束应记入 hub 身份变动日志：\n%s", logs.String())
	}
}
