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

	// 1b. Project color API（R-535）：色板内的色名可设、空字符串恢复自动、色板外 400、项目不存在 404
	call("POST", "/api/projects/"+p2+"/color", map[string]any{"color": "slate"}, nil, 200)
	call("POST", "/api/projects/"+p2+"/color", map[string]any{"color": "red"}, nil, 400)
	call("POST", "/api/projects/nope/color", map[string]any{"color": "jade"}, nil, 404)
	call("GET", "/api/projects", nil, &projRes, 200)
	for _, p := range projRes.Projects {
		if p.ID == p2 && p.Color != "slate" {
			t.Fatalf("expected p2 color slate, got %q", p.Color)
		}
	}
	call("POST", "/api/projects/"+p2+"/color", map[string]any{"color": ""}, nil, 200)
	if p, _ := st.GetProject(ctx, p2); p.Color != "" {
		t.Fatalf("expected p2 color reset to auto, got %q", p.Color)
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
		Total         int                   `json:"total"`
		AssetsPending int                   `json:"assets_pending"`
		Projects      []ScopePendingProject `json:"projects"`
		Spaces        []ScopePendingSpace   `json:"spaces"`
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

	// 6. Assets & asset-counts multi-project / project_id alias / space_id / empty space
	f1, err := st.CreateFile(ctx, "a1.png", "image/png", "sha1", 4, "")
	if err != nil {
		t.Fatal(err)
	}
	f2, err := st.CreateFile(ctx, "a2.png", "image/png", "sha2", 4, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PushAssets(ctx, store.NewAssetPush{
		ProjectID: p1, Submitter: store.AssetSubmitter{Kind: store.SubmitterSession, Ref: "claude:s1"},
		Batch: "B1", Status: store.AssetPending,
		Items: []protocol.AssetItem{{Key: "img1", Kind: "image", Category: "ui", File: &protocol.AssetFile{ID: f1.ID, Name: f1.Name, Size: f1.Size}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PushAssets(ctx, store.NewAssetPush{
		ProjectID: p3, Submitter: store.AssetSubmitter{Kind: store.SubmitterSession, Ref: "claude:s3"},
		Batch: "B3", Status: store.AssetPending,
		Items: []protocol.AssetItem{{Key: "img3", Kind: "image", Category: "ui", File: &protocol.AssetFile{ID: f2.ID, Name: f2.Name, Size: f2.Size}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAssetCategoryNames(ctx, p1, map[string]protocol.AssetCategoryName{"ui": {Name: "界面A"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAssetCategoryNames(ctx, p3, map[string]protocol.AssetCategoryName{"ui": {Name: "界面C"}}); err != nil {
		t.Fatal(err)
	}
	var assetsRes AssetListView
	call("GET", "/api/assets?project_id="+p1, nil, &assetsRes, 200)
	if assetsRes.Total != 1 || len(assetsRes.Assets) != 1 || assetsRes.Assets[0].ProjectID != p1 {
		t.Fatalf("/api/assets?project_id=p1 expected 1 asset, got %+v", assetsRes)
	}
	if got := assetsRes.Facets.CategoryNamesByProject[p1]["ui"].Name; got != "界面A" || len(assetsRes.Facets.CategoryNamesByProject) != 1 {
		t.Fatalf("single project category_names_by_project unexpected: %+v", assetsRes.Facets.CategoryNamesByProject)
	}
	assetsRes = AssetListView{}
	call("GET", "/api/assets?space_id="+sp1.ID, nil, &assetsRes, 200)
	if assetsRes.Total != 1 {
		t.Fatalf("/api/assets?space_id=sp1 expected 1 asset, got %d", assetsRes.Total)
	}
	if _, hasP3 := assetsRes.Facets.CategoryNamesByProject[p3]; hasP3 || assetsRes.Facets.CategoryNamesByProject[p1]["ui"].Name != "界面A" {
		t.Fatalf("space category_names_by_project should only include space members: %+v", assetsRes.Facets.CategoryNamesByProject)
	}
	assetsRes = AssetListView{}
	call("GET", "/api/assets?space_id="+spEmpty.ID, nil, &assetsRes, 200)
	if assetsRes.Total != 0 || len(assetsRes.Assets) != 0 || len(assetsRes.Facets.CategoryNamesByProject) != 0 {
		t.Fatalf("/api/assets?space_id=empty expected 0, got %+v", assetsRes)
	}
	assetsRes = AssetListView{}
	call("GET", "/api/assets?project_ids="+p1+","+p3, nil, &assetsRes, 200)
	if assetsRes.Total != 2 {
		t.Fatalf("/api/assets?project_ids=p1,p3 expected 2, got %d", assetsRes.Total)
	}
	if assetsRes.Facets.CategoryNamesByProject[p1]["ui"].Name != "界面A" || assetsRes.Facets.CategoryNamesByProject[p3]["ui"].Name != "界面C" {
		t.Fatalf("multi-project category_names_by_project should preserve per-project names: %+v", assetsRes.Facets.CategoryNamesByProject)
	}
	var countsRes struct {
		Counts    map[string]int `json:"counts"`
		ByProject map[string]int `json:"by_project"`
	}
	call("GET", "/api/asset-counts?project="+p1, nil, &countsRes, 200)
	if countsRes.Counts[store.AssetPending] != 1 || countsRes.ByProject[p1] != 1 || countsRes.ByProject[p3] != 1 {
		t.Fatalf("/api/asset-counts?project=p1 unexpected: %+v", countsRes)
	}
	call("GET", "/api/asset-counts?space_id="+spEmpty.ID, nil, &countsRes, 200)
	if countsRes.Counts[store.AssetPending] != 0 {
		t.Fatalf("/api/asset-counts?space_id=empty expected 0 pending, got %+v", countsRes.Counts)
	}

	// 7. Other scoped endpoints: sessions, decisions, plans, shares, share-comments, arrangements, grants, morning, activity, usage, comms/pending + invalid space_id 404
	var sessRes struct {
		Sessions []store.Session `json:"sessions"`
	}
	call("GET", "/api/sessions?space_id="+sp1.ID, nil, &sessRes, 200)
	if len(sessRes.Sessions) != 2 {
		t.Fatalf("/api/sessions?space_id=sp1 expected 2, got %d", len(sessRes.Sessions))
	}
	call("GET", "/api/sessions?space_id="+spEmpty.ID, nil, &sessRes, 200)
	if len(sessRes.Sessions) != 0 {
		t.Fatalf("/api/sessions?space_id=empty expected 0, got %d", len(sessRes.Sessions))
	}
	var decRes struct {
		Decisions []store.Decision `json:"decisions"`
	}
	call("GET", "/api/decisions?space_id="+sp1.ID+"&status=pending", nil, &decRes, 200)
	if len(decRes.Decisions) != 1 || decRes.Decisions[0].ProjectID != p2 {
		t.Fatalf("/api/decisions?space_id=sp1&status=pending expected 1 decision in p2, got %+v", decRes.Decisions)
	}
	call("GET", "/api/decisions?space_id="+sp1.ID, nil, &decRes, 200)
	if len(decRes.Decisions) != 3 {
		t.Fatalf("/api/decisions?space_id=sp1 expected 3 records in p1/p2, got %d", len(decRes.Decisions))
	}
	if _, err := st.CreatePlan(ctx, store.Plan{ProjectID: p1, Title: "计划1"}, []store.StageInput{{Title: "阶段1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreatePlan(ctx, store.Plan{ProjectID: p3, Title: "计划3"}, []store.StageInput{{Title: "阶段1"}}); err != nil {
		t.Fatal(err)
	}
	var plansRes struct {
		Plans []store.Plan `json:"plans"`
	}
	call("GET", "/api/plans?space_id="+sp1.ID, nil, &plansRes, 200)
	if len(plansRes.Plans) != 1 || plansRes.Plans[0].ProjectID != p1 {
		t.Fatalf("/api/plans?space_id=sp1 expected 1 plan, got %+v", plansRes.Plans)
	}
	if _, err := st.CreateShare(ctx, store.Share{ProjectID: p1, Name: "分享1"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateShare(ctx, store.Share{ProjectID: p3, Name: "分享3"}, nil); err != nil {
		t.Fatal(err)
	}
	var sharesRes struct {
		Shares []ShareView `json:"shares"`
	}
	call("GET", "/api/shares?space_id="+sp1.ID, nil, &sharesRes, 200)
	if len(sharesRes.Shares) != 1 {
		t.Fatalf("/api/shares?space_id=sp1 expected 1 share, got %d", len(sharesRes.Shares))
	}
	call("GET", "/api/share-comments?space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/arrangements?space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/grants?space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/morning?space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/activity?space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/comms/pending?space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/usage?space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/usage?space_id="+spEmpty.ID, nil, nil, 200)
	call("GET", "/api/usage/drilldown?dim=project&key="+p1+"&space_id="+sp1.ID, nil, nil, 200)
	call("GET", "/api/requirements?space_id=nonexistent-space", nil, nil, 404)

	// 8. Delete empty space
	call("DELETE", "/api/spaces/"+spEmpty.ID, nil, nil, 200)
	var listRes struct {
		Spaces []store.Space `json:"spaces"`
	}
	call("GET", "/api/spaces", nil, &listRes, 200)
	if len(listRes.Spaces) != 1 {
		t.Fatalf("expected 1 space after delete, got %d", len(listRes.Spaces))
	}
}

func TestScopesPendingWorkbenchParityAndProjPath(t *testing.T) {
	// 1. projPath & decisionPath 新范围网址格式校验
	if got := projPath("p123", "requirements?r=R-510"); got != "/proj/p123/requirements?r=R-510" {
		t.Fatalf("projPath req: %s", got)
	}
	if got := projPath("p123", ""); got != "/proj/p123/" {
		t.Fatalf("projPath root: %s", got)
	}
	if got := projPath("", "comms"); got != "/all/comms" {
		t.Fatalf("projPath all: %s", got)
	}
	if got := decisionPath(store.Decision{ProjectID: "p123", SessionKey: "claude:abc"}); got != "/proj/p123/?s=claude%3Aabc" {
		t.Fatalf("decisionPath with session: %s", got)
	}
	if got := decisionPath(store.Decision{ProjectID: "p123"}); got != "/proj/p123/" {
		t.Fatalf("decisionPath without session: %s", got)
	}
	if got := decisionPath(store.Decision{}); got != "/all/" {
		t.Fatalf("decisionPath global: %s", got)
	}

	// 2. GET /api/scopes/pending 与工作台「待处理」同口径校验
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
	call := func(method, path string, body any, out any) {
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
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s %s -> %d: %s", method, path, resp.StatusCode, string(raw))
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	call("POST", "/api/auth/setup", map[string]any{"password": "password123"}, nil)

	dev, err := st.CreateDevice(ctx, "mac", "h-parity")
	if err != nil {
		t.Fatal(err)
	}
	p1, _ := st.ResolveProject(ctx, dev.ID, "/repo/one", &protocol.Git{Available: true, Root: "/repo/one", Remote: "github.com/acme/one"})

	now := time.Now().UTC()
	oldTS := now.Add(-3 * time.Hour).Format(time.RFC3339Nano)
	nowTS := now.Format(time.RFC3339Nano)
	// 已结束会话（用于制造 orphan 待转交）
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, cwd, started_at, last_active_at) VALUES('claude:dead', 'claude', 'dead', ?, ?, 'dev', 'dead', 'ended', '/repo', ?, ?)`, dev.ID, p1, oldTS, oldTS); err != nil {
		t.Fatal(err)
	}
	// 空闲旧会话（用于制造停滞）
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, cwd, started_at, last_active_at) VALUES('claude:idle', 'claude', 'idle', ?, ?, 'dev', 'idle', 'idle', '/repo', ?, ?)`, dev.ID, p1, oldTS, oldTS); err != nil {
		t.Fatal(err)
	}
	// 已交班静默会话（不应计入 waiting_sessions）
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, wait_kind, cwd, started_at, last_active_at, retired_at) VALUES('claude:retired', 'claude', 'retired', ?, ?, 'dev', 'retired', 'waiting_reply', 'question', '/repo', ?, ?, ?)`, dev.ID, p1, nowTS, nowTS, nowTS); err != nil {
		t.Fatal(err)
	}

	// 1) 普通草稿（不计）+ 被受阻需求等着定稿的草稿（计 1 drafts）
	_, _ = st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "普通草稿", Status: store.ReqDraft, Priority: "P2"})
	draftWaited, _ := st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "被等草稿", Status: store.ReqDraft, Priority: "P1"})
	// 2) 受阻指向被等草稿（本身不计 blocked，让 draftWaited 计入 drafts）
	blkWaitDraft, _ := st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "等草稿的受阻", Status: store.ReqBlocked, Priority: "P1"})
	if err := st.SetBlockedOn(ctx, blkWaitDraft.ID, draftWaited.Code, "等草稿"); err != nil {
		t.Fatal(err)
	}
	// 3) 没写等什么的受阻（计 1 blocked）
	_, _ = st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "裸受阻", Status: store.ReqBlocked, Priority: "P1"})
	// 4) 停滞的进行中需求（计 1 stalled）
	rStalled, _ := st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "停滞需求", Status: store.ReqInProgress, Priority: "P1"})
	if _, err := st.DB().Exec(`UPDATE requirements SET updated_at = ? WHERE id = ?`, oldTS, rStalled.ID); err != nil {
		t.Fatal(err)
	}
	// 5) 指派超时未开始的待开始需求（计 1 unstarted）
	rUnstarted, _ := st.CreateRequirement(ctx, store.Requirement{ProjectID: p1, Title: "未开始需求", Status: store.ReqReady, Priority: "P1"})
	if _, err := st.DB().Exec(`UPDATE requirements SET offered_to = 'claude:idle', offer_overdue_at = ? WHERE id = ?`, nowTS, rUnstarted.ID); err != nil {
		t.Fatal(err)
	}
	// 6) 待转交决策（已答复但会话已结束，计 1 orphan）；status 申请已答复不计
	dOrphan, err := st.CreateDecision(ctx, store.Decision{ProjectID: p1, SessionKey: "claude:dead", Kind: store.KindDecision, Question: "已答但会话结束了"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AnswerDecision(ctx, dOrphan.Code, "同意", nil); err != nil {
		t.Fatal(err)
	}
	dStatus, err := st.CreateDecision(ctx, store.Decision{ProjectID: p1, SessionKey: "claude:dead", Kind: store.KindDecision, RequestKind: store.RequestStatus, Question: "改状态申请"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AnswerDecision(ctx, dStatus.Code, "批准", nil); err != nil {
		t.Fatal(err)
	}

	var res struct {
		Total    int                   `json:"total"`
		Projects []ScopePendingProject `json:"projects"`
	}
	call("GET", "/api/scopes/pending", nil, &res)
	if len(res.Projects) != 1 {
		t.Fatalf("expected 1 project, got %+v", res.Projects)
	}
	p := res.Projects[0]
	if p.Blocked != 1 || p.Drafts != 1 || p.Stalled != 1 || p.Unstarted != 1 || p.Orphans != 1 || p.WaitingSessions != 0 {
		t.Fatalf("unexpected breakdown: %+v", p)
	}
	if p.Todo != 5 || res.Total != 5 {
		t.Fatalf("expected todo=5 total=5, got todo=%d total=%d (%+v)", p.Todo, res.Total, p)
	}
}
