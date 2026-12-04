package store

import (
	"context"
	"path/filepath"
	"testing"
)

func openTestStoreChanges(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newTestProject(t *testing.T, st *Store, name string) string {
	t.Helper()
	ctx := context.Background()
	dev, err := st.CreateDevice(ctx, "dev-"+name, "hash-"+name)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := st.ResolveProject(ctx, dev.ID, "/tmp/"+name, nil)
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// R-536：验证需求与决策的增量变更日志触发器、级联联动、删除与各种 reset 回退条件。
func TestChangeLogRequirementsAndDecisions(t *testing.T) {
	ctx := context.Background()
	st := openTestStoreChanges(t)

	pid := newTestProject(t, st, "demo")

	// 初始拉取版本号
	r0, err := st.ChangeRev(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 新建两条需求，随后只改其中一条
	reqA, err := st.CreateRequirement(ctx, Requirement{ProjectID: pid, Title: "需求 A", Status: ReqReady, Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	reqB, err := st.CreateRequirement(ctx, Requirement{ProjectID: pid, Title: "需求 B", Status: ReqReady, Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}
	d1, err := st.RequirementChanges(ctx, r0, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d1.Reset || len(d1.Items) != 2 || len(d1.Deleted) != 0 {
		t.Fatalf("新建两条后增量异常：%+v", d1)
	}

	// 只改 reqA 的状态 → 增量里只有 reqA
	if _, err := st.SetRequirementStatus(ctx, reqA.ID, ReqInProgress); err != nil {
		t.Fatal(err)
	}
	d2, err := st.RequirementChanges(ctx, d1.Rev, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if d2.Reset || len(d2.Items) != 1 || d2.Items[0].ID != reqA.ID || d2.Items[0].Status != ReqInProgress {
		t.Fatalf("只改 reqA 时应只返回 reqA：%+v", d2)
	}

	// 2. 新建挂在 reqA 上的决策 → 决策增量有它，且 reqA 因 pending_decisions 变化也在需求增量里
	decRevBefore := d2.Rev
	dec, err := st.CreateDecision(ctx, Decision{
		ProjectID:     pid,
		RequirementID: reqA.ID,
		Question:      "是否采用方案 A？",
		Options:       []string{"是", "否"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dd1, err := st.DecisionChanges(ctx, decRevBefore, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dd1.Reset || len(dd1.Items) != 1 || dd1.Items[0].ID != dec.ID {
		t.Fatalf("新建决策后增量异常：%+v", dd1)
	}
	rd3, err := st.RequirementChanges(ctx, decRevBefore, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rd3.Reset || len(rd3.Items) != 1 || rd3.Items[0].ID != reqA.ID || rd3.Items[0].PendingDecisions != 1 {
		t.Fatalf("挂决策后需求 pending_decisions 应随增量同步：%+v", rd3)
	}

	// 3. 修改 reqA 标题 → 关联决策的 requirement_title 也进入决策增量
	revBeforeRename := dd1.Rev
	reqA.Title = "需求 A（改名）"
	if _, err := st.UpdateRequirement(ctx, reqA); err != nil {
		t.Fatal(err)
	}
	dd2, err := st.DecisionChanges(ctx, revBeforeRename, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dd2.Reset || len(dd2.Items) != 1 || dd2.Items[0].RequirementTitle != "需求 A（改名）" {
		t.Fatalf("需求改名后关联决策应同步更新 requirement_title：%+v", dd2)
	}

	// 4. 删除 reqB → 进入 deleted
	revBeforeDel := dd2.Rev
	if err := st.DeleteRequirement(ctx, reqB.ID); err != nil {
		t.Fatal(err)
	}
	rdDel, err := st.RequirementChanges(ctx, revBeforeDel, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rdDel.Reset || len(rdDel.Items) != 0 || len(rdDel.Deleted) != 1 || rdDel.Deleted[0] != reqB.ID {
		t.Fatalf("删除需求后应返回 deleted：%+v", rdDel)
	}

	// 5. since_rev > currentRev 或负数 → 返回 reset=true
	badHigh, err := st.RequirementChanges(ctx, rdDel.Rev+999, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !badHigh.Reset {
		t.Fatalf("since_rev 超前时应 reset=true：%+v", badHigh)
	}
	badNeg, err := st.DecisionChanges(ctx, -1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !badNeg.Reset {
		t.Fatalf("since_rev 为负时应 reset=true：%+v", badNeg)
	}

	// 6. 项目改名 → 需求与决策增量都返回 reset=true
	revBeforeProj := rdDel.Rev
	if err := st.UpdateProject(ctx, Project{ID: pid, Name: "demo-renamed", AutoDispatch: true}); err != nil {
		t.Fatal(err)
	}
	rdProj, err := st.RequirementChanges(ctx, revBeforeProj, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rdProj.Reset {
		t.Fatalf("项目改名后需求增量应返回 reset=true：%+v", rdProj)
	}
	ddProj, err := st.DecisionChanges(ctx, revBeforeProj, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !ddProj.Reset {
		t.Fatalf("项目改名后决策增量应返回 reset=true：%+v", ddProj)
	}
}

// R-536：日志裁剪后，过旧的 since_rev 返回 reset=true；水位之上的 since_rev 仍可正常增量同步。
func TestChangeLogPruneAndReset(t *testing.T) {
	ctx := context.Background()
	st := openTestStoreChanges(t)

	origKeep, origEvery := ChangeLogKeep, ChangeLogPruneEvery
	ChangeLogKeep, ChangeLogPruneEvery = 5, 2
	t.Cleanup(func() {
		ChangeLogKeep, ChangeLogPruneEvery = origKeep, origEvery
	})

	pid := newTestProject(t, st, "prune-proj")
	oldRev, _ := st.ChangeRev(ctx)
	var lastReq Requirement
	var err error
	for i := 0; i < 10; i++ {
		lastReq, err = st.CreateRequirement(ctx, Requirement{ProjectID: pid, Title: "条目", Status: ReqDraft})
		if err != nil {
			t.Fatal(err)
		}
	}
	removed, err := st.PruneChangeLog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if removed == 0 {
		t.Fatal("超过阈值后应裁剪旧日志")
	}

	// 过旧版本必须 reset=true
	stale, err := st.RequirementChanges(ctx, oldRev, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Reset {
		t.Fatalf("日志裁剪后过旧 since_rev 应 reset=true：%+v", stale)
	}

	// 最新版本之后的新改动仍可增量拉取
	curRev := stale.Rev
	if _, err := st.SetRequirementStatus(ctx, lastReq.ID, ReqReady); err != nil {
		t.Fatal(err)
	}
	fresh, err := st.RequirementChanges(ctx, curRev, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Reset || len(fresh.Items) != 1 || fresh.Items[0].ID != lastReq.ID {
		t.Fatalf("裁剪后新变更应仍支持增量拉取：%+v", fresh)
	}
}
