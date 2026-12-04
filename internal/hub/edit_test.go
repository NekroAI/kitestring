package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/store"
)

// TestEditApprovedPointsEdgeCases 覆盖 editApproved 的多点安全边界：
// 主助理代答未推翻应拒绝、用户推翻后可放行、缺少选择记录应拒绝、跨项目决策应拒绝。
func TestEditApprovedPointsEdgeCases(t *testing.T) {
	e := newShareEnv(t)

	approvalPoint := func(title, req string) blocks.Block {
		return blocks.Block{
			ID:          "p1",
			Type:        blocks.Options,
			Title:       title,
			Approval:    true,
			Requirement: req,
			Items: []blocks.Item{
				{Label: "批准", Recommended: true, Verdict: store.VerdictApproved},
				{Label: "拒绝", Verdict: store.VerdictRejected},
			},
		}
	}

	// 1. 主助理代答的多点决策（未推翻）必须拒绝；用户推翻并批准后放行
	dProxy, err := e.st.CreateDecision(e.ctx, store.Decision{
		SessionKey:    e.dev1,
		ProjectID:     e.ra.ProjectID,
		RequirementID: e.ra.ID,
		Question:      "代答拦截测试",
		Points:        []blocks.Block{approvalPoint("批准改验收？", e.rb.Code)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.ProxyAnswerDecision(e.ctx, dProxy.ID, "claude:aide", "按以下选择：\n1. 批准改验收？ → 批准", "测试代答", store.RiskLow, []int{0}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.h.editApproved(e.ctx, e.rb, dProxy.Code); err == nil || !strings.Contains(err.Error(), "主助理代答") {
		t.Fatalf("主助理代答未推翻应拒绝，实际：%v", err)
	}
	// 用户推翻代答并亲自批准该子点
	if _, err := e.st.AnswerDecisionPoints(e.ctx, dProxy.ID, "按以下选择：\n1. 批准改验收？ → 批准", nil, []int{0}, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.h.editApproved(e.ctx, e.rb, dProxy.Code); err != nil {
		t.Fatalf("用户推翻代答并批准后应放行：%v", err)
	}

	// 2. 批准子点缺少选择（choices 为空或越界）必须拒绝
	dNoChoice, err := e.st.CreateDecision(e.ctx, store.Decision{
		SessionKey:    e.dev1,
		ProjectID:     e.ra.ProjectID,
		RequirementID: e.ra.ID,
		Question:      "缺选择测试",
		Points:        []blocks.Block{approvalPoint("批准改验收？", "")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AnswerDecisionPoints(e.ctx, dNoChoice.ID, "好的", nil, nil, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.h.editApproved(e.ctx, e.ra, dNoChoice.Code); err == nil || !strings.Contains(err.Error(), "尚未获用户批准") {
		t.Fatalf("批准子点未选具体项应拒绝，实际：%v", err)
	}

	// 3. 跨项目决策即使子点写了编号也应被项目边界拦截
	dev, err := e.st.CreateDevice(e.ctx, "mac-cross", "h-cross")
	if err != nil {
		t.Fatal(err)
	}
	projA, err := e.st.ResolveProject(e.ctx, dev.ID, "/repo/edit-proj-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	projB, err := e.st.ResolveProject(e.ctx, dev.ID, "/repo/edit-proj-b", nil)
	if err != nil {
		t.Fatal(err)
	}
	reqA, err := e.st.CreateRequirement(e.ctx, store.Requirement{Title: "项目 A 需求", ProjectID: projA, Status: store.ReqInProgress})
	if err != nil {
		t.Fatal(err)
	}
	dCrossProj, err := e.st.CreateDecision(e.ctx, store.Decision{
		SessionKey: e.dev1,
		ProjectID:  projB,
		Question:   "跨项目伪造测试",
		Points:     []blocks.Block{approvalPoint("批准改验收？", reqA.Code)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AnswerDecisionPoints(e.ctx, dCrossProj.ID, "按以下选择：\n1. 批准改验收？ → 批准", nil, []int{0}, nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := e.h.editApproved(e.ctx, reqA, dCrossProj.Code); err == nil || !strings.Contains(err.Error(), "不属于") {
		t.Fatalf("跨项目决策应被拦截，实际：%v", err)
	}
}

// TestEditUserSaidWindow 覆盖按用户原话改的时间窗（R-593）：没有亲手输入、超过 30 分钟、时间晚于现在的都拒绝；30 分钟内放行；超长原话拒收。
func TestEditUserSaidWindow(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	r := store.Requirement{Code: "R-1", Status: store.ReqInProgress}
	at := func(d time.Duration) store.Session {
		x := now.Add(d)
		return store.Session{Key: "claude:a", LastUserInputAt: &x}
	}
	cases := []struct {
		name string
		x    store.Session
		said string
		want string // 空 = 放行
	}{
		{"没有输入记录", store.Session{Key: "claude:a"}, "改", "没有用户亲手输入"},
		{"刚输入", at(-time.Minute), "改", ""},
		{"29 分钟前", at(-29 * time.Minute), "改", ""},
		{"31 分钟前", at(-31 * time.Minute), "改", "31 分钟前"},
		{"晚于现在", at(5 * time.Minute), "改", "晚于现在"},
		{"原话超长", at(-time.Minute), strings.Repeat("字", editSaidMax+1), "最长 1000 字"},
		{"原话正好上限", at(-time.Minute), strings.Repeat("字", editSaidMax), ""},
	}
	for _, c := range cases {
		err := editUserSaid(r, c.x, c.said, now)
		if c.want == "" && err != nil {
			t.Errorf("%s：应放行，实际 %v", c.name, err)
		}
		if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s：应报「%s」，实际 %v", c.name, c.want, err)
		}
	}
}

// TestEditApprovedAnyUserDecision 覆盖 R-593 放宽后的决策依据：用户答过的普通决策可作依据；
// 主助理代答、已撤回（关闭）、用户还没答、申请类、修改记录、别的需求上的决策都不算。
func TestEditApprovedAnyUserDecision(t *testing.T) {
	e := newShareEnv(t)
	mk := func(d store.Decision) store.Decision {
		d.SessionKey, d.ProjectID = e.dev1, e.ra.ProjectID
		if d.RequirementID == "" {
			d.RequirementID = e.ra.ID
		}
		if d.Question == "" {
			d.Question = "导出范围？"
		}
		out, err := e.st.CreateDecision(e.ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	answer := func(d store.Decision, text string) {
		if _, err := e.st.AnswerDecision(e.ctx, d.ID, text, nil); err != nil {
			t.Fatal(err)
		}
	}
	mustOK := func(d store.Decision, what string) {
		t.Helper()
		if err := e.h.editApproved(e.ctx, e.ra, d.Code); err != nil {
			t.Fatalf("%s：应可作依据，实际 %v", what, err)
		}
	}
	mustFail := func(d store.Decision, want, what string) {
		t.Helper()
		if err := e.h.editApproved(e.ctx, e.ra, d.Code); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s：应报「%s」，实际 %v", what, want, err)
		}
	}

	plain := mk(store.Decision{Options: []string{"当前页", "全部"}})
	mustFail(plain, "还没答复", "未答的普通决策")
	answer(plain, "全部，另外加上 CSV")
	mustOK(plain, "用户答过的普通决策")

	proxied := mk(store.Decision{Options: []string{"A", "B"}})
	if _, err := e.st.ProxyAnswerDecision(e.ctx, proxied.ID, "claude:aide", "A", "测试代答", store.RiskLow, nil, nil, ""); err != nil {
		t.Fatal(err)
	}
	mustFail(proxied, "主助理代答", "主助理代答的普通决策")

	closed := mk(store.Decision{Options: []string{"A", "B"}})
	if _, err := e.st.CloseDecision(e.ctx, closed.ID, "提错了", ""); err != nil {
		t.Fatal(err)
	}
	mustFail(closed, "已撤回、关闭或失效", "已撤回的决策")

	other := mk(store.Decision{RequirementID: e.rb.ID, Options: []string{"A", "B"}})
	answer(other, "A")
	mustFail(other, "不是 "+e.ra.Code+" 上的决策", "别的需求上的决策")

	req := mk(store.Decision{Approval: true, RequestKind: "status", RequestFrom: "draft", RequestTo: "ready"})
	answer(req, "批准")
	mustFail(req, "申请", "申请类决策")

	ed, err := e.st.CreateEdit(e.ctx, e.ra, e.dev1, "dev", "改了描述", "", []store.FieldChange{{Field: "detail", Label: "描述", Before: "a", After: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	mustFail(ed, "不是用户答复的决策", "修改记录")
}
