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

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestKeepOnlineHubAPIAndIdleExemption(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	// 初始化登录态，走真实 HTTP Handler 测试 webAPI 路由与校验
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

	post := func(path string, body any) (int, []byte) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(b))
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

	dev, err := st.CreateDevice(ctx, "dev1", "hash1")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/tmp/demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	save := func(key, tool, state string, parked bool) {
		t.Helper()
		if err := st.SaveSession(ctx, store.Session{
			Key: key, Tool: tool, SessionID: key, DeviceID: dev.ID, ProjectID: projID,
			State: state, Parked: parked, StartedAt: now, LastActiveAt: now, StateSince: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("claude:pm", "claude", store.StateParked, true)
	save("claude:reply", "claude", store.StateWaitReply, false)
	save("dsh:s1", "dsh", store.StateParked, true)
	save("claude:ended", "claude", store.StateEnded, false)
	if _, err := st.SetRole(ctx, "claude:pm", roles.PM); err != nil {
		t.Fatal(err)
	}

	// 1. DSH 拒绝并给出明确中文提示
	code, raw := post("/api/sessions/dsh:s1/keep-online", map[string]any{"minutes": 120})
	if code != http.StatusBadRequest || !strings.Contains(string(raw), "DSH 会话由插件自动待命，无需锁定在线") {
		t.Fatalf("DSH 应被拒绝：code=%d body=%s", code, raw)
	}

	// 2. 已结束拒绝
	code, _ = post("/api/sessions/claude:ended/keep-online", map[string]any{"minutes": 120})
	if code != http.StatusConflict {
		t.Fatalf("已结束会话应返回 409：%d", code)
	}

	// 3. 非法时长拒绝
	code, _ = post("/api/sessions/claude:pm/keep-online", map[string]any{"minutes": 0})
	if code != http.StatusBadRequest {
		t.Fatalf("0 分钟应返回 400：%d", code)
	}
	code, _ = post("/api/sessions/claude:pm/keep-online", map[string]any{"minutes": keepOnlineMaxMinutes + 1})
	if code != http.StatusBadRequest {
		t.Fatalf("超过上限分钟数应返回 400：%d", code)
	}

	// 4. 待回复会话锁定返回 next_turn=true
	code, raw = post("/api/sessions/claude:reply/keep-online", map[string]any{"minutes": 120})
	if code != http.StatusOK {
		t.Fatalf("待回复会话锁定失败：%d %s", code, raw)
	}
	var out struct {
		KeepOnlineUntil *time.Time `json:"keep_online_until"`
		NextTurn        bool       `json:"next_turn"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.KeepOnlineUntil == nil || !out.NextTurn {
		t.Fatalf("待回复会话应返回 KeepOnlineUntil 且 next_turn=true：%s", raw)
	}

	// 5. 常驻会话锁定后豁免空等下线，且 waitCheck 返回 KeepOnlineUntil、不输出误导性闲置提示
	pastIdle := now.Add(-6 * time.Hour)
	if err := st.MarkIdleWait(ctx, "claude:pm", pastIdle); err != nil {
		t.Fatal(err)
	}
	code, raw = post("/api/sessions/claude:pm/keep-online", map[string]any{"minutes": 120})
	if code != http.StatusOK {
		t.Fatalf("PM 锁定失败：%d %s", code, raw)
	}
	out = struct {
		KeepOnlineUntil *time.Time `json:"keep_online_until"`
		NextTurn        bool       `json:"next_turn"`
	}{}
	if err := json.Unmarshal(raw, &out); err != nil || out.KeepOnlineUntil == nil || out.NextTurn {
		t.Fatalf("待命中的会话应返回 KeepOnlineUntil 且 next_turn=false：%s", raw)
	}
	// 续期 4 小时
	firstUntil := *out.KeepOnlineUntil
	code, raw = post("/api/sessions/claude:pm/keep-online", map[string]any{"minutes": 240, "extend": true})
	if code != http.StatusOK {
		t.Fatalf("续期失败：%d %s", code, raw)
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.KeepOnlineUntil == nil || out.KeepOnlineUntil.Sub(firstUntil) != 4*time.Hour {
		t.Fatalf("续期应在当前截止时间基础上加 4 小时：first=%v got=%v", firstUntil, out.KeepOnlineUntil)
	}

	// 即使再补写一个超过项目阈值的 idle_wait_since，锁定期内 idleState 仍返回 ok=false，afterTimeout 不下线
	if err := st.MarkIdleWait(ctx, "claude:pm", pastIdle); err != nil {
		t.Fatal(err)
	}
	pm, _ := st.GetSession(ctx, "claude:pm")
	if _, _, ok := h.idleState(ctx, pm, time.Now()); ok {
		t.Fatal("锁定在线期间 idleState 应返回 ok=false")
	}
	wc, err := h.checkWait(ctx, "claude:pm", "", true)
	if err != nil || wc.Offline || wc.Retired || wc.KeepOnlineUntil == "" {
		t.Fatalf("锁定在线期间 afterTimeout 不应下线且应带 KeepOnlineUntil：%+v err=%v", wc, err)
	}
	wcStart, err := h.checkWait(ctx, "claude:pm", "", false)
	if err != nil || wcStart.KeepOnlineUntil == "" || wcStart.IdleLeft != "" || wcStart.Hint != "" {
		t.Fatalf("锁定在线期间 waitCheck 不应给闲置提示和 IdleLeft：%+v err=%v", wcStart, err)
	}

	// 6. 取消锁定后清除
	code, raw = post("/api/sessions/claude:pm/keep-online", map[string]any{"clear": true})
	if code != http.StatusOK {
		t.Fatalf("取消锁定失败：%d %s", code, raw)
	}
	pm, _ = st.GetSession(ctx, "claude:pm")
	if pm.KeepOnlineUntil != nil {
		t.Fatalf("取消锁定后 KeepOnlineUntil 应为 nil：%v", pm.KeepOnlineUntil)
	}
}
