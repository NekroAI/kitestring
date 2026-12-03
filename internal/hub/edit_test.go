package hub

import (
	"strings"
	"testing"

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
