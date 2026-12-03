package hub

import (
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestTodayAPI(t *testing.T) {
	e := newShareEnv(t)

	// 通过一条需求，记录一条提交（带 CI）
	if _, err := e.st.SetRequirementStatus(e.ctx, e.ra.Code, store.ReqDone); err != nil {
		t.Fatal(err)
	}
	sha := "abcdef1234567890abcdef1234567890abcdef12"
	if _, err := e.st.RecordCommits(e.ctx, e.ra.ProjectID, "", []protocol.Commit{
		{SHA: sha, Subject: "feat: 交付测试（" + e.ra.Code + "）", At: time.Now()},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetCommitCI(e.ctx, e.ra.ProjectID, sha, store.CIState{State: "success", Source: "agent"}); err != nil {
		t.Fatal(err)
	}

	// 新建一个空工作空间，确认范围为空时返回 0 条且数组非 nil
	sp, err := e.st.CreateSpace(e.ctx, "空空间", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	var out store.TodaySummary
	e.do(e.owner, "GET", "/api/today?tz_offset=480&project_id="+e.ra.ProjectID, nil, &out, 200)
	if out.AcceptedCount != 1 || len(out.Accepted) != 1 || out.Accepted[0].Code != e.ra.Code {
		t.Fatalf("today accepted wrong: %+v", out)
	}
	if out.CommitsCount != 1 || len(out.Commits) != 1 || out.Commits[0].SHA != sha || out.CommitsCI.Success != 1 {
		t.Fatalf("today commits wrong: %+v", out)
	}

	var empty store.TodaySummary
	e.do(e.owner, "GET", "/api/today?tz_offset=480&space_id="+sp.ID, nil, &empty, 200)
	if empty.AcceptedCount != 0 || empty.CommitsCount != 0 || empty.Accepted == nil || empty.Commits == nil {
		t.Fatalf("empty space today wrong: %+v", empty)
	}
}
