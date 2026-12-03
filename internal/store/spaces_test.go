package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestSpacesAndPinAndMultiProject(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	dev, err := st.CreateDevice(ctx, "mac", "hash1")
	if err != nil {
		t.Fatalf("create device: %v", err)
	}
	p1, err := st.ResolveProject(ctx, dev.ID, "/repo/a", &protocol.Git{Available: true, Root: "/repo/a", Remote: "github.com/acme/a"})
	if err != nil {
		t.Fatalf("p1: %v", err)
	}
	p2, err := st.ResolveProject(ctx, dev.ID, "/repo/b", &protocol.Git{Available: true, Root: "/repo/b", Remote: "github.com/acme/b"})
	if err != nil {
		t.Fatalf("p2: %v", err)
	}
	p3, err := st.ResolveProject(ctx, dev.ID, "/repo/c", &protocol.Git{Available: true, Root: "/repo/c", Remote: "github.com/acme/c"})
	if err != nil {
		t.Fatalf("p3: %v", err)
	}

	// Pin / unpin
	if err := st.SetProjectPinned(ctx, p1, true); err != nil {
		t.Fatalf("pin p1: %v", err)
	}
	gotP1, err := st.GetProject(ctx, p1)
	if err != nil || !gotP1.Pinned || gotP1.PinnedAt == nil {
		t.Fatalf("expected p1 pinned, got %+v err=%v", gotP1, err)
	}
	if err := st.SetProjectPinned(ctx, p1, false); err != nil {
		t.Fatalf("unpin p1: %v", err)
	}
	gotP1, _ = st.GetProject(ctx, p1)
	if gotP1.Pinned || gotP1.PinnedAt != nil {
		t.Fatalf("expected p1 unpinned, got %+v", gotP1)
	}

	// Create two spaces sharing p2 (many-to-many)
	s1, err := st.CreateSpace(ctx, "联调空间", "前后端联调", []string{p1, p2})
	if err != nil {
		t.Fatalf("create s1: %v", err)
	}
	if len(s1.ProjectIDs) != 2 {
		t.Fatalf("expected 2 projects in s1, got %v", s1.ProjectIDs)
	}
	s2, err := st.CreateSpace(ctx, "核心平台", "", []string{p2, p3})
	if err != nil {
		t.Fatalf("create s2: %v", err)
	}

	// Add & remove project
	s1, err = st.AddSpaceProject(ctx, s1.ID, p3)
	if err != nil || len(s1.ProjectIDs) != 3 {
		t.Fatalf("add p3 to s1: %+v err=%v", s1, err)
	}
	s1, err = st.RemoveSpaceProject(ctx, s1.ID, p3)
	if err != nil || len(s1.ProjectIDs) != 2 {
		t.Fatalf("remove p3 from s1: %+v err=%v", s1, err)
	}

	// Rename & update projects
	s1, err = st.UpdateSpace(ctx, s1.ID, "联调空间改名", "新说明", []string{p1, p2}, true)
	if err != nil || s1.Name != "联调空间改名" || len(s1.ProjectIDs) != 2 {
		t.Fatalf("update s1: %+v err=%v", s1, err)
	}

	// List spaces
	spaces, err := st.ListSpaces(ctx)
	if err != nil || len(spaces) != 2 {
		t.Fatalf("list spaces: %d err=%v", len(spaces), err)
	}

	// Multi-project requirement & pool filtering
	if _, err := st.CreateRequirement(ctx, Requirement{ProjectID: p1, Title: "req1", Status: ReqReady, Priority: "P1"}); err != nil {
		t.Fatalf("req1: %v", err)
	}
	if _, err := st.CreateRequirement(ctx, Requirement{ProjectID: p2, Title: "req2", Status: ReqInProgress, Priority: "P1"}); err != nil {
		t.Fatalf("req2: %v", err)
	}
	if _, err := st.CreateRequirement(ctx, Requirement{ProjectID: p3, Title: "req3", Status: ReqDraft, Priority: "P2"}); err != nil {
		t.Fatalf("req3: %v", err)
	}

	pool12, err := st.RequirementPoolIn(ctx, []string{p1, p2}, time.Now(), time.UTC)
	if err != nil || pool12.Total != 2 {
		t.Fatalf("pool12 expected total 2, got %+v err=%v", pool12, err)
	}
	poolAll, err := st.RequirementPoolIn(ctx, nil, time.Now(), time.UTC)
	if err != nil || poolAll.Total != 3 {
		t.Fatalf("poolAll expected total 3, got %+v err=%v", poolAll, err)
	}

	// MergeProject should migrate space_projects cleanly without duplicates
	if err := st.MergeProject(ctx, p3, p2); err != nil {
		t.Fatalf("merge p3 into p2: %v", err)
	}
	s2After, err := st.GetSpace(ctx, s2.ID)
	if err != nil {
		t.Fatalf("get s2 after merge: %v", err)
	}
	if len(s2After.ProjectIDs) != 1 || s2After.ProjectIDs[0] != p2 {
		t.Fatalf("expected s2 to have only p2 after merge, got %v", s2After.ProjectIDs)
	}

	// Delete space
	if err := st.DeleteSpace(ctx, s1.ID); err != nil {
		t.Fatalf("delete s1: %v", err)
	}
	spaces, _ = st.ListSpaces(ctx)
	if len(spaces) != 1 {
		t.Fatalf("expected 1 space left, got %d", len(spaces))
	}
}

func TestListProjectsOrderPinnedAndLastActive(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	dev, err := st.CreateDevice(ctx, "mac", "hash-order")
	if err != nil {
		t.Fatal(err)
	}
	pa, _ := st.ResolveProject(ctx, dev.ID, "/repo/alpha", &protocol.Git{Available: true, Root: "/repo/alpha", Remote: "github.com/acme/alpha"})
	pb, _ := st.ResolveProject(ctx, dev.ID, "/repo/beta", &protocol.Git{Available: true, Root: "/repo/beta", Remote: "github.com/acme/beta"})
	pc, _ := st.ResolveProject(ctx, dev.ID, "/repo/gamma", &protocol.Git{Available: true, Root: "/repo/gamma", Remote: "github.com/acme/gamma"})
	pd, _ := st.ResolveProject(ctx, dev.ID, "/repo/delta", &protocol.Git{Available: true, Root: "/repo/delta", Remote: "github.com/acme/delta"})

	// 控制各项目最近活跃时间：gamma > delta > alpha > beta
	base := time.Now().UTC().Add(-10 * time.Hour)
	setActive := func(key, pid string, at time.Time) {
		t.Helper()
		s := at.Format(time.RFC3339Nano)
		if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, cwd, started_at, last_active_at) VALUES(?, 'claude', ?, ?, ?, 'dev', ?, 'idle', '/repo', ?, ?)`, key, key, dev.ID, pid, key, s, s); err != nil {
			t.Fatal(err)
		}
	}
	setActive("claude:a", pa, base.Add(2*time.Hour))
	setActive("claude:b", pb, base.Add(1*time.Hour))
	setActive("claude:c", pc, base.Add(4*time.Hour))
	setActive("claude:d", pd, base.Add(3*time.Hour))

	// 先置顶 beta，再置顶 alpha（期望顺序：beta, alpha, gamma, delta）
	if err := st.SetProjectPinned(ctx, pb, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := st.SetProjectPinned(ctx, pa, true); err != nil {
		t.Fatal(err)
	}

	got, err := st.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{pb, pa, pc, pd}
	if len(got) != len(want) {
		t.Fatalf("len=%d != %d", len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("ListProjects[%d] = %s (%s), want %s (full: %v)", i, got[i].ID, got[i].Name, want[i], []string{got[0].Name, got[1].Name, got[2].Name, got[3].Name})
		}
	}
}
