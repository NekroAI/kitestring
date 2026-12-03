package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestSpacesAPIAndMultiProjectQueries(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(h.Handler(nil))
	t.Cleanup(srv.Close)

	jar, _ := cookiejar.New(nil)
	cli := &http.Client{Jar: jar}
	call := func(method, path string, body any, out any, want int) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: status %d != %d, body=%s", method, path, resp.StatusCode, want, string(raw))
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("%s %s unmarshal: %v, body=%s", method, path, err, string(raw))
			}
		}
	}

	call("POST", "/api/auth/setup", map[string]any{"password": "password123"}, nil, 200)

	dev, err := st.CreateDevice(ctx, "mac", "h1")
	if err != nil {
		t.Fatal(err)
	}
	p1, _ := st.ResolveProject(ctx, dev.ID, "/repo/alpha", &protocol.Git{Available: true, Root: "/repo/alpha", Remote: "github.com/acme/alpha"})
	p2, _ := st.ResolveProject(ctx, dev.ID, "/repo/beta", &protocol.Git{Available: true, Root: "/repo/beta", Remote: "github.com/acme/beta"})
	p3, _ := st.ResolveProject(ctx, dev.ID, "/repo/gamma", &protocol.Git{Available: true, Root: "/repo/gamma", Remote: "github.com/acme/gamma"})

	// 1. Project pin API
	call("POST", "/api/projects/"+p1+"/pin", map[string]any{"pinned": true}, nil, 200)
	var projRes struct {
		Projects []store.Project `json:"projects"`
	}
	call("GET", "/api/projects", nil, &projRes, 200)
	foundPinned := false
	for _, p := range projRes.Projects {
		if p.ID == p1 && p.Pinned {
			foundPinned = true
		}
	}
	if !foundPinned {
		t.Fatalf("expected p1 pinned in /api/projects")
	}

	// 2. Spaces CRUD & members API
	var sp1 store.Space
	call("POST", "/api/spaces", map[string]any{"name": "核心联调", "description": "alpha+beta", "project_ids": []string{p1, p2}}, &sp1, 200)
	if sp1.ID == "" || len(sp1.ProjectIDs) != 2 {
		t.Fatalf("create space: %+v", sp1)
	}
	var spEmpty store.Space
	call("POST", "/api/spaces", map[string]any{"name": "空空间"}, &spEmpty, 200)

	call("POST", "/api/spaces/"+sp1.ID+"/projects", map[string]any{"project_id": p3}, &sp1, 200)
	if len(sp1.ProjectIDs) != 3 {
		t.Fatalf("add project: %+v", sp1)
	}
	call("DELETE", "/api/spaces/"+sp1.ID+"/projects/"+p3, nil, &sp1, 200)
	if len(sp1.ProjectIDs) != 2 {
		t.Fatalf("remove project: %+v", sp1)
	}
	call("PUT", "/api/spaces/"+sp1.ID, map[string]any{"name": "核心联调2", "description": "updated", "project_ids": []string{p1, p2}}, &sp1, 200)
	if sp1.Name != "核心联调2" {
		t.Fatalf("rename space: %+v", sp1)
	}

	// Seed requirements, decisions, sessions, comms across p1/p2/p3
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, s := range [][3]string{{"claude:s1", p1, store.StateWaitApproval}, {"claude:s2", p2, store.StateRunning}, {"claude:s3", p3, store.StateIdle}} {
		if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, cwd, started_at, last_active_at) VALUES(?, 'claude', ?, ?, ?, 'pm', ?, ?, '/repo', ?, ?)`, s[0], s[0], dev.ID, s[1], s[0], s[2], now, now); err != nil {
			t.Fatal(err)
		}
	}
	r1, _ := st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "需求1", Status: store.ReqReview, Priority: "P1"})
	_, _ = st.CreateRequirement(ctx, store.Requirement{ProjectID: p2, Title: "需求2", Status: store.ReqInProgress, Priority: "P1"})
	_, _ = st.CreateRequirement(ctx, store.Requirement{ProjectID: p3, Title: "需求3", Status: store.ReqReview, Priority: "P1"})
	mustDec := func(d store.Decision) {
		t.Helper()
		if _, err := st.CreateDecision(ctx, d); err != nil {
			t.Fatalf("CreateDecision(%+v): %v", d.Kind, err)
		}
	}
	mustDec(store.Decision{ProjectID: p2, SessionKey: "claude:s2", Kind: store.KindDecision, Question: "方案选型？", Status: store.DecPending})
	mustDec(store.Decision{ProjectID: p1, SessionKey: "claude:s1", AssignedBy: "claude:s2", Kind: store.KindTell, Question: "tell", Answer: "来自 alpha 的消息"})
	mustDec(store.Decision{ProjectID: p2, SessionKey: "claude:s2", AssignedBy: "claude:s1", Kind: store.KindTell, Question: "tell", Answer: "来自 beta 的消息"})
	mustDec(store.Decision{ProjectID: p3, SessionKey: "claude:s3", AssignedBy: "claude:s3", Kind: store.KindTell, Question: "tell", Answer: "来自 gamma 的消息"})
	_ = r1

	// 3. Multi-project requirements & pool
	var reqRes struct {
		Requirements []store.Requirement `json:"requirements"`
	}
	call("GET", "/api/requirements?space_id="+sp1.ID, nil, &reqRes, 200)
	if len(reqRes.Requirements) != 2 {
		t.Fatalf("space requirements expected 2, got %d", len(reqRes.Requirements))
	}
	call("GET", "/api/requirements?space_id="+spEmpty.ID, nil, &reqRes, 200)
	if len(reqRes.Requirements) != 0 {
		t.Fatalf("empty space requirements expected 0, got %d", len(reqRes.Requirements))
	}
	var poolRes store.Pool
	call("GET", "/api/requirement-pool?project_ids="+p1+","+p2, nil, &poolRes, 200)
	if poolRes.Total != 2 {
		t.Fatalf("pool expected total 2, got %d", poolRes.Total)
	}

	// 4. Multi-project & all-project comms (no required project_id)
	var commsAll struct {
		Messages []CommsMsg     `json:"messages"`
		Sessions []CommsSession `json:"sessions"`
	}
	call("GET", "/api/comms", nil, &commsAll, 200)
	if len(commsAll.Messages) != 3 || len(commsAll.Sessions) != 3 {
		t.Fatalf("comms all expected 3 msgs & 3 sessions, got %d & %d", len(commsAll.Messages), len(commsAll.Sessions))
	}
	if commsAll.Messages[0].ProjectID == "" || commsAll.Messages[0].ProjectName == "" {
		t.Fatalf("expected project_id and project_name on CommsMsg, got %+v", commsAll.Messages[0])
	}
	var commsSpace struct {
		Messages []CommsMsg `json:"messages"`
	}
	call("GET", "/api/comms?space_id="+sp1.ID, nil, &commsSpace, 200)
	if len(commsSpace.Messages) != 2 {
		t.Fatalf("comms space expected 2 msgs, got %d", len(commsSpace.Messages))
	}
	call("GET", "/api/comms?space_id="+spEmpty.ID, nil, &commsSpace, 200)
	if len(commsSpace.Messages) != 0 {
		t.Fatalf("comms empty space expected 0 msgs, got %d", len(commsSpace.Messages))
	}

	// 5. Scopes pending counts (p1: 1 review + 1 waiting_approval = 2; p2: 1 decision = 1; p3: 1 review = 1; total = 4; sp1 = 3)
	var pendingRes struct {
		Total    int                   `json:"total"`
		Projects []ScopePendingProject `json:"projects"`
		Spaces   []ScopePendingSpace   `json:"spaces"`
	}
	call("GET", "/api/scopes/pending", nil, &pendingRes, 200)
	if pendingRes.Total != 4 {
		t.Fatalf("scopes pending total expected 4, got %d (projects=%+v)", pendingRes.Total, pendingRes.Projects)
	}
	spTodo := map[string]int{}
	for _, sp := range pendingRes.Spaces {
		spTodo[sp.SpaceID] = sp.Todo
	}
	if spTodo[sp1.ID] != 3 || spTodo[spEmpty.ID] != 0 {
		t.Fatalf("space pending mismatch: %+v", spTodo)
	}

	// 6. Delete empty space
	call("DELETE", "/api/spaces/"+spEmpty.ID, nil, nil, 200)
	var listRes struct {
		Spaces []store.Space `json:"spaces"`
	}
	call("GET", "/api/spaces", nil, &listRes, 200)
	if len(listRes.Spaces) != 1 {
		t.Fatalf("expected 1 space after delete, got %d", len(listRes.Spaces))
	}
}
