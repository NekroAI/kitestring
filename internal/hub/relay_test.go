package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-640：验证旧的换班授权/延后/豁免/发起接口已直接删除（不留兼容），
// 同时上下文分级提醒阈值配置、三栏交接与唯一身份接任照常工作且不含「换班」文案。
func TestRelayEndpointsRemovedAndHandoffTakeoverPreservedR640(t *testing.T) {
	e := newR627Env(t)
	ctx := context.Background()

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/tmp/r640", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	oldPM := "claude:r640-pm-old"
	newPM := "claude:r640-pm-new"
	for _, k := range []string{oldPM, newPM} {
		sid := strings.TrimPrefix(k, "claude:")
		if err := e.st.SaveSession(ctx, store.Session{
			Key: k, Tool: protocol.ToolClaude, SessionID: sid, DeviceID: e.dev.ID,
			ProjectID: pid, Cwd: "/tmp/r640", State: store.StateRunning,
			StartedAt: now, LastActiveAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.SetRole(ctx, oldPM, roles.PM); err != nil {
		t.Fatal(err)
	}

	rawDo := func(c *http.Client, method, path string, body any) (int, string) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, err := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// 1. 已删除的换班相关接口不再注册（返回 404 / 405）
	removedAgentPaths := []string{
		"/api/agent/relay",
		"/api/agent/relay/auth",
		"/api/agent/relay/defer",
		"/api/agent/relay/exempt",
		"/api/agent/relay/H-1/spawned",
		"/api/agent/relay/H-1/cancel",
	}
	for _, path := range removedAgentPaths {
		code, _ := rawDo(e.agent, http.MethodPost, path, map[string]any{"session_key": oldPM})
		if code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("removed endpoint %s returned %d, want 404/405", path, code)
		}
	}
	for _, path := range []string{
		"/api/sessions/" + oldPM + "/relay-exempt",
		"/api/sessions/" + oldPM + "/relay-auth",
	} {
		code, _ := rawDo(e.owner, http.MethodPost, path, map[string]any{})
		if code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("removed web endpoint %s returned %d, want 404/405", path, code)
		}
	}

	// 2. 上下文分级提醒阈值设置照常保存与校验
	e.do(e.owner, http.MethodPut, "/api/settings", map[string]any{
		"public_url":       "",
		"ai":               map[string]any{},
		"notify_default":   map[string]any{},
		"summary_base_url": "",
		"summary_model":    "",
		"context_relay_by_tool": map[string]any{
			"agy": map[string]any{"enabled": true, "warn": 180000, "advise": 300000, "limit": 420000},
		},
	}, nil, http.StatusOK)

	// 3. 三栏交接（handoff_write）+ 唯一身份（PM）新会话接任照常工作
	hCode, hBody := rawDo(e.agent, http.MethodPost, "/api/agent/handoff", map[string]any{
		"session_key": oldPM,
		"doing":       "R-640 核对文案与测试",
		"agreements":  "不保留 ks relay 兼容",
		"caveats":     "勿碰主仓 .claude/",
	})
	if hCode != http.StatusOK {
		t.Fatalf("POST /api/agent/handoff failed: %d %s", hCode, hBody)
	}
	if strings.Contains(hBody, "换班") || strings.Contains(hBody, "ks relay") {
		t.Fatalf("handoff response must not mention 换班 or ks relay: %s", hBody)
	}

	rCode, rBody := rawDo(e.agent, http.MethodPost, "/api/agent/sessions/role", map[string]any{
		"session_key": newPM,
		"role":        roles.PM,
	})
	if rCode != http.StatusOK {
		t.Fatalf("POST /api/agent/sessions/role failed: %d %s", rCode, rBody)
	}
	for _, want := range []string{"R-640 核对文案与测试", "不保留 ks relay 兼容", "勿碰主仓 .claude/"} {
		if !strings.Contains(rBody, want) {
			t.Errorf("new PM role takeover missing handoff text %q:\n%s", want, rBody)
		}
	}
	if strings.Contains(rBody, "换班") {
		t.Errorf("new PM role takeover prompt must not contain 换班:\n%s", rBody)
	}
	oldAfter, err := e.st.GetSession(ctx, oldPM)
	if err != nil {
		t.Fatal(err)
	}
	if oldAfter.Role != "" || oldAfter.RetiredAt == nil {
		t.Fatalf("old PM should retire on unique-role takeover: role=%q retired=%v", oldAfter.Role, oldAfter.RetiredAt)
	}
}
