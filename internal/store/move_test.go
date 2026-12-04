package store

import (
	"context"
	"testing"
)

// 指派给其他项目的会话时把需求移过去（R-539）：需求和挂在它上面的决策（留言、指派）都改到新项目，别的需求不受影响。
func TestMoveRequirement(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	a := testProject(t, st, "甲")
	b := testProject(t, st, "乙")
	r, err := st.CreateRequirement(ctx, Requirement{ProjectID: a, Title: "要移的", Status: ReqDraft, Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateRequirement(ctx, Requirement{ProjectID: a, Title: "不动的", Status: ReqDraft, Priority: "P2"})
	if err != nil {
		t.Fatal(err)
	}
	note, err := st.CreateDecision(ctx, Decision{Kind: KindNote, ProjectID: a, RequirementID: r.ID, Question: r.Title, Answer: "留言"})
	if err != nil {
		t.Fatal(err)
	}
	keep, err := st.CreateDecision(ctx, Decision{Kind: KindNote, ProjectID: a, RequirementID: other.ID, Question: other.Title, Answer: "别的留言"})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := st.MoveRequirement(ctx, r.Code, b)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ProjectID != b || moved.Code != r.Code {
		t.Fatalf("需求没移到乙：%+v", moved)
	}
	if d, _ := st.GetDecision(ctx, note.ID); d.ProjectID != b {
		t.Fatalf("需求上的留言应跟着移到乙，实际 %q", d.ProjectID)
	}
	if d, _ := st.GetDecision(ctx, keep.ID); d.ProjectID != a {
		t.Fatalf("别的需求的留言不该动，实际 %q", d.ProjectID)
	}
	if o, _ := st.GetRequirement(ctx, other.ID); o.ProjectID != a {
		t.Fatalf("别的需求不该动，实际 %q", o.ProjectID)
	}
	if _, err := st.MoveRequirement(ctx, r.Code, "no-such"); err == nil {
		t.Fatal("移到不存在的项目应当报错")
	}
	if _, err := st.MoveRequirement(ctx, r.Code, ""); err == nil {
		t.Fatal("目标项目为空应当报错")
	}
}
