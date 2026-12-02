package hub

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/store"
)

// 网页端单条决策查询接口（R-432）：支持按编号 / ID 查询完整详情、鉴权、404 与超过最近 500 条列表的历史决策。
func TestWebGetDecision(t *testing.T) {
	e := newShareEnv(t)

	// 创建一条带背景、表达块、多点选择并关联需求的早期决策
	early, err := e.st.CreateDecision(e.ctx, store.Decision{
		SessionKey:    e.dev1,
		ProjectID:     e.ra.ProjectID,
		RequirementID: e.ra.ID,
		Question:      "历史决策详情页采用哪种布局？",
		Context:       "统一走右侧抽屉，展示完整上下文与后果链。",
		Blocks: []blocks.Block{
			{Type: blocks.Metrics, Title: "约束", Items: []blocks.Item{{Label: "容器", Value: "右侧抽屉"}}},
		},
		Points: []blocks.Block{
			{
				Type:  "options",
				ID:    "p1",
				Title: "默认展示方式",
				Items: []blocks.Item{
					{Label: "展开完整背景", Recommended: true},
					{Label: "折叠背景"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	early, err = e.st.AnswerDecisionPoints(e.ctx, early.Code, "按此方案实现", nil, []int{0}, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}

	// 未登录访问必须被拦截
	anon := &http.Client{}
	e.do(anon, "GET", "/api/decisions/"+early.Code, nil, nil, http.StatusUnauthorized)

	// 不存在的编号返回 404
	e.do(e.owner, "GET", "/api/decisions/D-999999", nil, nil, http.StatusNotFound)

	// 写入超过 500 条后续记录，确保 early 跌出 GET /api/decisions 的最近 500 条列表
	for i := 0; i < 505; i++ {
		if _, err := e.st.CreateDecision(e.ctx, store.Decision{
			Kind:       store.KindTell,
			SessionKey: e.dev1,
			AssignedBy: e.pm,
			ProjectID:  e.ra.ProjectID,
			Question:   fmt.Sprintf("团队消息 %d", i),
			Answer:     "同步进度",
		}); err != nil {
			t.Fatal(err)
		}
	}

	var list struct {
		Decisions []store.Decision `json:"decisions"`
	}
	e.do(e.owner, "GET", "/api/decisions", nil, &list, http.StatusOK)
	if len(list.Decisions) != 500 {
		t.Fatalf("列表长度 = %d, want 500", len(list.Decisions))
	}
	for _, x := range list.Decisions {
		if x.Code == early.Code {
			t.Fatalf("预期早期决策 %s 已跌出最近 500 条列表", early.Code)
		}
	}

	// 按 D-x 编号、小写 d-x 及内部 ID 均能查到完整详情
	for _, ref := range []string{early.Code, "d-1", early.ID} {
		var got store.Decision
		e.do(e.owner, "GET", "/api/decisions/"+ref, nil, &got, http.StatusOK)
		if got.ID != early.ID || got.Code != early.Code {
			t.Fatalf("ref=%s 返回错误对象：got=%s/%s want=%s/%s", ref, got.ID, got.Code, early.ID, early.Code)
		}
		if got.Question != early.Question || got.Context != early.Context || got.RequirementCode != e.ra.Code {
			t.Fatalf("ref=%s 详情字段缺失：%+v", ref, got)
		}
		if len(got.Blocks) != 1 || len(got.Points) != 1 || len(got.Choices) != 1 || got.Choices[0] != 0 {
			t.Fatalf("ref=%s blocks/points/choices 未完整返回：%+v", ref, got)
		}
		if got.Answer != "按此方案实现" || got.Status != store.DecAnswered {
			t.Fatalf("ref=%s 答复或状态异常：status=%s answer=%q", ref, got.Status, got.Answer)
		}
	}
}
