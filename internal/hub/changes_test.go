package hub

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/store"
)

// R-536：验证 /api/requirements/changes 与 /api/decisions/changes 增量接口：
// 全量列表带 rev，修改单条后增量只返回该条且响应体积远小于全量，版本对不上时返回 reset=true。
func TestWebIncrementalChanges(t *testing.T) {
	e := newShareEnv(t)

	// 构造多条带较长说明的需求与决策，便于验证增量与全量的体积对比
	longText := strings.Repeat("详细背景说明与验收要点。", 40)
	var targetReq store.Requirement
	for i := 0; i < 30; i++ {
		r, err := e.st.CreateRequirement(e.ctx, store.Requirement{
			ProjectID:  e.ra.ProjectID,
			Title:      fmt.Sprintf("批量需求 %d", i),
			Detail:     longText,
			Acceptance: longText,
			Status:     store.ReqReady,
		})
		if err != nil {
			t.Fatal(err)
		}
		targetReq = r
	}
	var targetDec store.Decision
	for i := 0; i < 30; i++ {
		d, err := e.st.CreateDecision(e.ctx, store.Decision{
			SessionKey:    e.dev1,
			ProjectID:     e.ra.ProjectID,
			RequirementID: targetReq.ID,
			Question:      fmt.Sprintf("批量决策 %d", i),
			Context:       longText,
			Options:       []string{"方案 A", "方案 B"},
		})
		if err != nil {
			t.Fatal(err)
		}
		targetDec = d
	}

	// 未登录拦截
	anon := &http.Client{}
	e.do(anon, "GET", "/api/requirements/changes?since_rev=0", nil, nil, http.StatusUnauthorized)
	e.do(anon, "GET", "/api/decisions/changes?since_rev=0", nil, nil, http.StatusUnauthorized)

	// 1. 拉全量需求列表，记下 rev 与字节数
	var fullReqs struct {
		Requirements []store.Requirement `json:"requirements"`
		Rev          int64               `json:"rev"`
	}
	fullReqBytes := fetchRawSize(t, e, "/api/requirements")
	e.do(e.owner, "GET", "/api/requirements", nil, &fullReqs, http.StatusOK)
	if fullReqs.Rev <= 0 || len(fullReqs.Requirements) < 30 {
		t.Fatalf("全量需求应返回正 rev 与全部条目：rev=%d len=%d", fullReqs.Rev, len(fullReqs.Requirements))
	}

	// 仅修改 1 条需求状态
	if _, err := e.st.SetRequirementStatus(e.ctx, targetReq.ID, store.ReqInProgress); err != nil {
		t.Fatal(err)
	}
	deltaReqPath := fmt.Sprintf("/api/requirements/changes?since_rev=%d", fullReqs.Rev)
	deltaReqBytes := fetchRawSize(t, e, deltaReqPath)
	var reqDelta store.RequirementDelta
	e.do(e.owner, "GET", deltaReqPath, nil, &reqDelta, http.StatusOK)
	if reqDelta.Reset || len(reqDelta.Items) != 1 || reqDelta.Items[0].ID != targetReq.ID || reqDelta.Items[0].Status != store.ReqInProgress {
		t.Fatalf("增量需求结果异常：%+v", reqDelta)
	}
	if deltaReqBytes >= fullReqBytes/5 {
		t.Fatalf("增量需求字节数(%d) 应远小于全量(%d)", deltaReqBytes, fullReqBytes)
	}

	// 2. 拉全量决策列表，记下 rev 与字节数
	var fullDecs struct {
		Decisions []store.Decision `json:"decisions"`
		Rev       int64            `json:"rev"`
	}
	fullDecBytes := fetchRawSize(t, e, "/api/decisions")
	e.do(e.owner, "GET", "/api/decisions", nil, &fullDecs, http.StatusOK)
	if fullDecs.Rev <= 0 || len(fullDecs.Decisions) < 30 {
		t.Fatalf("全量决策应返回正 rev 与全部条目：rev=%d len=%d", fullDecs.Rev, len(fullDecs.Decisions))
	}

	// 仅作答 1 条决策
	if _, err := e.st.AnswerDecision(e.ctx, targetDec.Code, "方案 A", nil); err != nil {
		t.Fatal(err)
	}
	deltaDecPath := fmt.Sprintf("/api/decisions/changes?since_rev=%d", fullDecs.Rev)
	deltaDecBytes := fetchRawSize(t, e, deltaDecPath)
	var decDelta store.DecisionDelta
	e.do(e.owner, "GET", deltaDecPath, nil, &decDelta, http.StatusOK)
	if decDelta.Reset || len(decDelta.Items) != 1 || decDelta.Items[0].ID != targetDec.ID || decDelta.Items[0].Status != store.DecAnswered {
		t.Fatalf("增量决策结果异常：%+v", decDelta)
	}
	if deltaDecBytes >= fullDecBytes/5 {
		t.Fatalf("增量决策字节数(%d) 应远小于全量(%d)", deltaDecBytes, fullDecBytes)
	}

	// 3. 版本超前时返回 reset=true
	var staleReq store.RequirementDelta
	e.do(e.owner, "GET", fmt.Sprintf("/api/requirements/changes?since_rev=%d", reqDelta.Rev+10000), nil, &staleReq, http.StatusOK)
	if !staleReq.Reset {
		t.Fatalf("版本对不上应返回 reset=true：%+v", staleReq)
	}
}

func fetchRawSize(t *testing.T, e *shareEnv, path string) int {
	t.Helper()
	resp, err := e.owner.Get(e.srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%s", path, resp.StatusCode, b)
	}
	return len(b)
}
