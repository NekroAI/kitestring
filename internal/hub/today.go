package hub

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/store"
)

// 工作台左栏无待处理时的「今日情况」（R-516，D-7674）。
// 返回范围内今天验收通过的需求与 commits 表里的提交（含 CI 状态）；今日用量由 /api/usage?range=today 提供。

type todayIn struct {
	ProjectID  string `query:"project_id" doc:"只看某个项目；空 = 全部项目"`
	ProjectIDs string `query:"project_ids" doc:"多个项目 ID（逗号分隔，R-510）"`
	SpaceID    string `query:"space_id" doc:"工作空间 ID（R-510）"`
	TzOffset   int    `query:"tz_offset" default:"0" doc:"浏览器时区相对 UTC 的偏移分钟数（如东八区为 480）"`
	Limit      int    `query:"limit" default:"10" doc:"每段最多返回几条明细（默认 10，最多 50）"`
}

type todayOut struct {
	Body store.TodaySummary
}

func (h *Hub) getToday(ctx context.Context, in *todayIn) (*todayOut, error) {
	tz := in.TzOffset
	if tz < -12*60 {
		tz = -12 * 60
	}
	if tz > 14*60 {
		tz = 14 * 60
	}
	loc := time.FixedZone("client", tz*60)
	now := time.Now()

	pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
	if err != nil {
		return nil, err
	}
	if restricted && len(pids) == 0 {
		return &todayOut{Body: store.TodaySummary{
			Date:     now.In(loc).Format("2006-01-02"),
			Accepted: []store.TodayAccepted{},
			Commits:  []store.TodayCommit{},
		}}, nil
	}

	summary, err := h.store.TodaySummary(ctx, pids, now, loc, in.Limit)
	if err != nil {
		return nil, apiErr(err)
	}

	// 配了 GitHub 只读 token 时顺带刷新返回提交的 CI 状态（有 2 分钟节流，异步不阻塞返回）。
	if len(summary.Commits) > 0 && githubToken() != "" {
		byProj := map[string][]store.ChainCommit{}
		for _, c := range summary.Commits {
			if c.ProjectID != "" {
				byProj[c.ProjectID] = append(byProj[c.ProjectID], store.ChainCommit{Link: c.SHA, CI: c.CI})
			}
		}
		for pid, cs := range byProj {
			h.refreshCI(pid, cs)
		}
	}
	return &todayOut{Body: summary}, nil
}

func (h *Hub) registerTodayWeb(web huma.API) {
	huma.Register(web, huma.Operation{
		OperationID: "get-today",
		Method:      http.MethodGet,
		Path:        "/api/today",
		Tags:        []string{"requirements"},
		Summary:     "今日情况汇总：今天验收通过的需求与 commits 表里的提交及 CI 状态（R-516）",
	}, h.getToday)
}
