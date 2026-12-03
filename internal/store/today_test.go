package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestTodaySummary(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "ks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	dev, err := s.CreateDevice(ctx, "mac", "tok")
	if err != nil {
		t.Fatal(err)
	}
	// 两个项目：p1 有 GitHub remote，p2 无 remote
	p1, err := s.ResolveProject(ctx, dev.ID, "/repo/p1", &protocol.Git{Available: true, Root: "/repo/p1", Remote: "git@github.com:example/p1.git"})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.ResolveProject(ctx, dev.ID, "/repo/p2", &protocol.Git{Available: true, Root: "/repo/p2"})
	if err != nil {
		t.Fatal(err)
	}

	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 3, 21, 0, 0, 0, loc)
	todayT1 := time.Date(2026, 12, 3, 10, 0, 0, 0, loc)
	todayT2 := time.Date(2026, 12, 3, 18, 30, 0, 0, loc)
	yestT := time.Date(2026, 12, 2, 23, 50, 0, 0, loc)

	// 需求：r1 今天验收通过（p1），r2 昨天验收通过（p1），r3 今天通过后又退回进行中（p1），r4 今天验收通过（p2）
	r1, err := s.CreateRequirement(ctx, Requirement{ProjectID: p1, Title: "需求一", Status: ReqReview})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.CreateRequirement(ctx, Requirement{ProjectID: p1, Title: "需求二", Status: ReqReview})
	if err != nil {
		t.Fatal(err)
	}
	r3, err := s.CreateRequirement(ctx, Requirement{ProjectID: p1, Title: "需求三", Status: ReqReview})
	if err != nil {
		t.Fatal(err)
	}
	r4, err := s.CreateRequirement(ctx, Requirement{ProjectID: p2, Title: "需求四", Status: ReqReview})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Requirement{r1, r2, r3, r4} {
		if _, err := s.SetRequirementStatus(ctx, r.Code, ReqDone); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetRequirementStatus(ctx, r3.Code, ReqInProgress); err != nil {
		t.Fatal(err)
	}
	// 精确设置 status_changes 的时间点
	setDoneAt := func(reqID string, at time.Time) {
		if _, err := s.db.ExecContext(ctx, `UPDATE status_changes SET at = ? WHERE requirement_id = ? AND to_status = ?`, ts(at), reqID, ReqDone); err != nil {
			t.Fatal(err)
		}
	}
	setDoneAt(r1.ID, todayT1)
	setDoneAt(r2.ID, yestT)
	setDoneAt(r4.ID, todayT2)

	// 提交：c1 今天（p1，带 success CI），c2 今天（p1，带 failure CI），c3 昨天（p1），c4 今天（p2，带 pending CI）
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"
	sha3 := "3333333333333333333333333333333333333333"
	sha4 := "4444444444444444444444444444444444444444"
	if _, err := s.RecordCommits(ctx, p1, "", []protocol.Commit{
		{SHA: sha1, Subject: "feat: 完成一（" + r1.Code + "）", At: todayT1},
		{SHA: sha2, Subject: "fix: 修复二（" + r1.Code + "）", At: todayT2},
		{SHA: sha3, Subject: "chore: 昨天的提交（" + r2.Code + "）", At: yestT},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordCommits(ctx, p2, "", []protocol.Commit{
		{SHA: sha4, Subject: "feat: 项目二提交（" + r4.Code + "）", At: todayT2},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCommitCI(ctx, p1, sha1, CIState{State: "success", URL: "https://ci.example.test/1", Source: "agent"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCommitCI(ctx, p1, sha2, CIState{State: "failure", Source: "agent"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCommitCI(ctx, p2, sha4, CIState{State: "pending", Source: "agent"}); err != nil {
		t.Fatal(err)
	}

	// 全范围汇总
	all, err := s.TodaySummary(ctx, nil, now, loc, 10)
	if err != nil {
		t.Fatal(err)
	}
	if all.Date != "2026-12-03" {
		t.Fatalf("date = %q, want 2026-12-03", all.Date)
	}
	if all.AcceptedCount != 2 || len(all.Accepted) != 2 {
		t.Fatalf("accepted = %d (%+v), want 2", all.AcceptedCount, all.Accepted)
	}
	// 最新的在前
	if all.Accepted[0].Code != r4.Code || all.Accepted[1].Code != r1.Code {
		t.Fatalf("accepted order wrong: %+v", all.Accepted)
	}
	if all.CommitsCount != 3 || len(all.Commits) != 3 {
		t.Fatalf("commits = %d (%+v), want 3", all.CommitsCount, all.Commits)
	}
	if all.CommitsCI.Success != 1 || all.CommitsCI.Failure != 1 || all.CommitsCI.Pending != 1 {
		t.Fatalf("commits CI = %+v, want 1/1/1", all.CommitsCI)
	}

	// 单项目 p1 筛选 + limit=1
	one, err := s.TodaySummary(ctx, []string{p1}, now, loc, 1)
	if err != nil {
		t.Fatal(err)
	}
	if one.AcceptedCount != 1 || len(one.Accepted) != 1 || one.Accepted[0].Code != r1.Code {
		t.Fatalf("p1 accepted wrong: %+v", one)
	}
	if one.CommitsCount != 2 || len(one.Commits) != 1 || one.Commits[0].SHA != sha2 {
		t.Fatalf("p1 commits wrong: %+v", one)
	}
	if one.Commits[0].URL != "https://github.com/example/p1/commit/"+sha2 {
		t.Fatalf("p1 commit github url wrong: %q", one.Commits[0].URL)
	}
	if len(one.Commits[0].ReqCodes) != 1 || one.Commits[0].ReqCodes[0] != r1.Code {
		t.Fatalf("p1 commit req codes wrong: %+v", one.Commits[0].ReqCodes)
	}
	if one.CommitsCI.Success != 1 || one.CommitsCI.Failure != 1 || one.CommitsCI.Pending != 0 {
		t.Fatalf("p1 commits CI wrong: %+v", one.CommitsCI)
	}
}
