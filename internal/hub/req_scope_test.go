package hub

import (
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

	"github.com/NekroAI/kitestring/internal/store"
)

func TestAgentListRequirementsScope(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(h.Handler(nil))
	t.Cleanup(srv.Close)

	tok := "kst_scope-test-token"
	dev, err := st.CreateDevice(ctx, "mac-scope", HashToken(tok))
	if err != nil {
		t.Fatal(err)
	}
	projA, err := st.ResolveProject(ctx, dev.ID, "/tmp/proj-game", nil)
	if err != nil {
		t.Fatal(err)
	}
	projB, err := st.ResolveProject(ctx, dev.ID, "/tmp/proj-tool", nil)
	if err != nil {
		t.Fatal(err)
	}
	projEmpty, err := st.ResolveProject(ctx, dev.ID, "/tmp/proj-empty", nil)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	insertSession := func(key, projectID string) {
		t.Helper()
		var pid any
		if projectID != "" {
			pid = projectID
		}
		if _, err := st.DB().Exec(
			`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, cwd, started_at, last_active_at) VALUES(?, 'claude', ?, ?, ?, 'dev', ?, 'running', '/tmp/cwd', ?, ?)`,
			key, key, dev.ID, pid, key, now, now,
		); err != nil {
			t.Fatal(err)
		}
	}
	sessA := "claude:game-dev"
	sessB := "claude:tool-dev"
	sessEmpty := "claude:empty-dev"
	sessNoProj := "claude:no-proj"
	insertSession(sessA, projA)
	insertSession(sessB, projB)
	insertSession(sessEmpty, projEmpty)
	insertSession(sessNoProj, "")

	mkReq := func(projectID, status, title string) store.Requirement {
		t.Helper()
		r, err := st.CreateRequirement(ctx, store.Requirement{
			ProjectID: projectID,
			Title:     title,
			Status:    status,
			Priority:  "P2",
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, stName := range store.ReqStatuses {
		mkReq(projA, stName, "Game-"+stName)
	}
	for _, stName := range []string{store.ReqDraft, store.ReqReady, store.ReqInProgress, store.ReqDone} {
		mkReq(projB, stName, "Tool-"+stName)
	}

	getReqs := func(path string, wantCode int) ([]store.Requirement, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != wantCode {
			t.Fatalf("GET %s: status = %d, want %d, body = %s", path, resp.StatusCode, wantCode, string(raw))
		}
		if wantCode != http.StatusOK {
			return nil, string(raw)
		}
		var out struct {
			Requirements []store.Requirement `json:"requirements"`
			Statuses     []string            `json:"statuses"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("GET %s decode error: %v, body=%s", path, err, string(raw))
		}
		return out.Requirements, string(raw)
	}

	// 1. 正常查询：项目 A / B 各自严格只返回本项目需求（全状态）
	listA, _ := getReqs("/api/agent/requirements?session_key="+sessA, http.StatusOK)
	if len(listA) != 7 {
		t.Fatalf("projA 应返回 7 条，实际 %d", len(listA))
	}
	for _, r := range listA {
		if r.ProjectID != projA {
			t.Fatalf("projA 查询混入跨项目需求 %s (project=%s)", r.Code, r.ProjectID)
		}
	}
	listB, _ := getReqs("/api/agent/requirements?session_key="+sessB, http.StatusOK)
	if len(listB) != 4 {
		t.Fatalf("projB 应返回 4 条，实际 %d", len(listB))
	}
	for _, r := range listB {
		if r.ProjectID != projB {
			t.Fatalf("projB 查询混入跨项目需求 %s (project=%s)", r.Code, r.ProjectID)
		}
	}

	// 2. 空会话、不存在会话、尚未归属项目会话：绝不静默返回全库
	_, errEmpty := getReqs("/api/agent/requirements", http.StatusBadRequest)
	if !strings.Contains(errEmpty, "--all") && !strings.Contains(errEmpty, "all=true") {
		t.Fatalf("空 session_key 错误应给出修正提示，实际：%s", errEmpty)
	}
	_, errGhost := getReqs("/api/agent/requirements?session_key=claude:ghost", http.StatusNotFound)
	if !strings.Contains(errGhost, "claude:ghost") {
		t.Fatalf("不存在会话错误应写明会话键，实际：%s", errGhost)
	}
	_, errNoProj := getReqs("/api/agent/requirements?session_key="+sessNoProj, http.StatusBadRequest)
	if !strings.Contains(errNoProj, "尚未归属项目") {
		t.Fatalf("无项目会话错误应写明尚未归属项目，实际：%s", errNoProj)
	}

	// 3. 显式 all=true：按现有权限返回跨项目全部 11 条（无论是否带会话或无项目会话）
	for _, p := range []string{
		"/api/agent/requirements?all=true",
		"/api/agent/requirements?all=true&session_key=" + sessA,
		"/api/agent/requirements?all=true&session_key=" + sessNoProj,
	} {
		allReqs, _ := getReqs(p, http.StatusOK)
		if len(allReqs) != 11 {
			t.Fatalf("GET %s 应返回全部 11 条，实际 %d", p, len(allReqs))
		}
	}

	// 4. 在办状态组合筛选（逗号与重复参数两种写法均生效） + 草稿/已完成/搁置显式查询
	for _, q := range []string{
		"/api/agent/requirements?session_key=" + sessA + "&status=ready,in_progress,blocked,review",
		"/api/agent/requirements?session_key=" + sessA + "&status=ready&status=in_progress&status=blocked&status=review",
	} {
		activeA, _ := getReqs(q, http.StatusOK)
		if len(activeA) != 4 {
			t.Fatalf("GET %s: projA 在办需求应为 4 条，实际 %d", q, len(activeA))
		}
		for _, r := range activeA {
			if r.ProjectID != projA {
				t.Fatalf("在办筛选混入跨项目 %s", r.Code)
			}
			if r.Status == store.ReqDraft || r.Status == store.ReqDone || r.Status == store.ReqShelved {
				t.Fatalf("在办筛选不应含状态 %s", r.Status)
			}
		}
	}
	for _, stName := range []string{store.ReqDraft, store.ReqDone, store.ReqShelved} {
		got, _ := getReqs("/api/agent/requirements?session_key="+sessA+"&status="+stName, http.StatusOK)
		if len(got) != 1 || got[0].Status != stName || got[0].ProjectID != projA {
			t.Fatalf("显式筛选 %s 结果不对：%+v", stName, got)
		}
	}

	// 5. 合法但无结果返回 200 空列表（不伪装为错误，错误也不伪装为空列表）
	emptyList, _ := getReqs("/api/agent/requirements?session_key="+sessEmpty, http.StatusOK)
	if len(emptyList) != 0 {
		t.Fatalf("空项目应返回 0 条，实际 %d", len(emptyList))
	}
	noBlockedB, _ := getReqs("/api/agent/requirements?session_key="+sessB+"&status=blocked", http.StatusOK)
	if len(noBlockedB) != 0 {
		t.Fatalf("projB 无受阻需求应返回 0 条，实际 %d", len(noBlockedB))
	}

	// 6. 非法状态返回 400
	getReqs("/api/agent/requirements?session_key="+sessA+"&status=unknown_status", http.StatusBadRequest)

	// 7. Store 空项目含义保持不变（不破坏 Web / 管理端）
	storeAll, err := st.ListRequirements(ctx, "", nil)
	if err != nil || len(storeAll) != 11 {
		t.Fatalf("Store ListRequirements 空项目仍应返回全部 11 条，got len=%d err=%v", len(storeAll), err)
	}
}
