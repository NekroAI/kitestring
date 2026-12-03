package hub

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/store"
)

// 工作空间（R-510）：用于组合多个协同开发的项目，与旧的 /api/workspaces（通知设置分组）独立。

type spacesOut struct {
	Body struct {
		Spaces []store.Space `json:"spaces"`
	}
}

type spaceOut struct {
	Body store.Space
}

type spaceCreateIn struct {
	Body struct {
		Name        string   `json:"name" minLength:"1" maxLength:"60" doc:"工作空间名称"`
		Description string   `json:"description,omitempty" maxLength:"200" doc:"简短说明"`
		ProjectIDs  []string `json:"project_ids,omitempty" doc:"包含的项目 ID 列表"`
	}
}

type spaceUpdateIn struct {
	ID   string `path:"id"`
	Body struct {
		Name        string    `json:"name" minLength:"1" maxLength:"60" doc:"工作空间名称"`
		Description string    `json:"description,omitempty" maxLength:"200" doc:"简短说明"`
		ProjectIDs  *[]string `json:"project_ids,omitempty" doc:"传入时替换工作空间内的项目列表；不传保持不变"`
	}
}

type spaceAddProjectIn struct {
	ID   string `path:"id"`
	Body struct {
		ProjectID string `json:"project_id" minLength:"1"`
	}
}

type spaceRemoveProjectIn struct {
	ID        string `path:"id"`
	ProjectID string `path:"project_id"`
}

// resolveScopeProjects 统一解析查询参数中的 project_id / project_ids / space_id（R-510）。
// restricted 为 false 表示「全部项目」；restricted 为 true 且 len(ids) == 0 表示空工作空间（调用方应返回空结果）。
func (h *Hub) resolveScopeProjects(ctx context.Context, projectID, projectIDs, spaceID string) (ids []string, restricted bool, err error) {
	if sid := strings.TrimSpace(spaceID); sid != "" {
		sp, err := h.store.GetSpace(ctx, sid)
		if err != nil {
			return nil, true, apiErr(err)
		}
		return sp.ProjectIDs, true, nil
	}
	if raw := strings.TrimSpace(projectIDs); raw != "" {
		seen := map[string]bool{}
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			ids = append(ids, p)
		}
		return ids, true, nil
	}
	if pid := strings.TrimSpace(projectID); pid != "" {
		return []string{pid}, true, nil
	}
	return nil, false, nil
}

// toIDSet 将 ID 切片转为查找集合。
func toIDSet(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

// ScopePendingProject 是单个项目的待处理计数汇总（切换器角标与「其他范围还有 N 项」用，R-510）。
type ScopePendingProject struct {
	ProjectID       string `json:"project_id"`
	Name            string `json:"name"`
	Todo            int    `json:"todo" doc:"需要用户处理的事项总数（决策 + 待验收 + 等待授权/回答会话 + 待审批计划 + 待收访客留言）"`
	Decisions       int    `json:"decisions"`
	Reviews         int    `json:"reviews"`
	WaitingSessions int    `json:"waiting_sessions"`
	Plans           int    `json:"plans"`
	Guests          int    `json:"guests"`
	CommsStuck      int    `json:"comms_stuck" doc:"卡住的团队消息数（同通讯黄标）"`
	AssetsPending   int    `json:"assets_pending" doc:"待审素材数（同资源库黄标）"`
}

// ScopePendingSpace 是单个工作空间的待处理计数汇总（R-510）。
type ScopePendingSpace struct {
	SpaceID       string `json:"space_id"`
	Name          string `json:"name"`
	Todo          int    `json:"todo"`
	CommsStuck    int    `json:"comms_stuck"`
	AssetsPending int    `json:"assets_pending"`
}

type scopesPendingOut struct {
	Body struct {
		Total         int                   `json:"total" doc:"全部范围的待处理总数"`
		CommsStuck    int                   `json:"comms_stuck" doc:"全部范围卡住的团队消息总数"`
		AssetsPending int                   `json:"assets_pending" doc:"全部范围待审素材总数"`
		Projects      []ScopePendingProject `json:"projects"`
		Spaces        []ScopePendingSpace   `json:"spaces"`
	}
}

func (h *Hub) computeScopesPending(ctx context.Context) (*scopesPendingOut, error) {
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	spaces, err := h.store.ListSpaces(ctx)
	if err != nil {
		return nil, err
	}
	reqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqReview})
	if err != nil {
		return nil, err
	}
	decs, err := h.store.ListDecisions(ctx, []string{store.DecPending}, 500)
	if err != nil {
		return nil, err
	}
	sessions, err := h.store.ListSessions(ctx, recentWindow, false)
	if err != nil {
		return nil, err
	}
	plans, err := h.store.ListPlans(ctx, "")
	if err != nil {
		return nil, err
	}
	comments, err := h.store.PendingShareComments(ctx)
	if err != nil {
		return nil, err
	}
	commsTotal, commsByProj, err := h.computeCommsPending(ctx, nil)
	if err != nil {
		return nil, err
	}
	assetPending, err := h.store.AssetPendingByProject(ctx)
	if err != nil {
		return nil, err
	}

	byProj := map[string]*ScopePendingProject{}
	projOrder := make([]string, 0, len(projects))
	for _, p := range projects {
		byProj[p.ID] = &ScopePendingProject{ProjectID: p.ID, Name: p.Name}
		projOrder = append(projOrder, p.ID)
	}
	ensure := func(pid, name string) *ScopePendingProject {
		if x, ok := byProj[pid]; ok {
			return x
		}
		x := &ScopePendingProject{ProjectID: pid, Name: name}
		byProj[pid] = x
		projOrder = append(projOrder, pid)
		return x
	}

	reviewReqs := map[string]bool{}
	for _, r := range reqs {
		// 交给评审审查中的需求在评审完成前不计入待验收（与工作台 reviewHeld 一致）
		if r.Review != nil && r.Review.State == "reviewing" {
			continue
		}
		reviewReqs[r.Code] = true
		ensure(r.ProjectID, r.ProjectName).Reviews++
	}
	for _, d := range decs {
		if d.Kind != store.KindDecision {
			continue
		}
		if d.RequirementCode != "" && reviewReqs[d.RequirementCode] {
			continue // 挂在待验收需求上的决策与需求合并算一件
		}
		ensure(d.ProjectID, d.ProjectName).Decisions++
	}
	for _, s := range sessions {
		if s.State == store.StateWaitApproval || (s.State != store.StateEnded && s.State != store.StateLost && s.WaitKind == store.WaitQuestion) {
			ensure(s.ProjectID, s.ProjectName).WaitingSessions++
		}
	}
	for _, p := range plans {
		needs := p.Status == store.PlanDraft && p.CreatedBy == "agent" && !p.Returned
		if !needs && p.Status == store.PlanActive {
			for _, st := range p.Stages {
				if st.Seq == p.Current && st.Status == store.StageReview {
					needs = true
					break
				}
			}
		}
		if needs {
			ensure(p.ProjectID, "").Plans++
		}
	}
	for _, c := range comments {
		ensure(c.ProjectID, "").Guests++
	}
	for _, cp := range commsByProj {
		ensure(cp.ProjectID, cp.Name).CommsStuck += cp.Count
	}
	assetTotal := 0
	for pid, n := range assetPending {
		assetTotal += n
		if n > 0 {
			ensure(pid, "").AssetsPending += n
		}
	}

	out := &scopesPendingOut{}
	out.Body.CommsStuck = commsTotal
	out.Body.AssetsPending = assetTotal
	out.Body.Projects = make([]ScopePendingProject, 0, len(projOrder))
	for _, pid := range projOrder {
		x := byProj[pid]
		x.Todo = x.Decisions + x.Reviews + x.WaitingSessions + x.Plans + x.Guests
		out.Body.Total += x.Todo
		out.Body.Projects = append(out.Body.Projects, *x)
	}
	out.Body.Spaces = make([]ScopePendingSpace, 0, len(spaces))
	for _, sp := range spaces {
		item := ScopePendingSpace{SpaceID: sp.ID, Name: sp.Name}
		seen := map[string]bool{}
		for _, pid := range sp.ProjectIDs {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			if x, ok := byProj[pid]; ok {
				item.Todo += x.Todo
				item.CommsStuck += x.CommsStuck
				item.AssetsPending += x.AssetsPending
			}
		}
		out.Body.Spaces = append(out.Body.Spaces, item)
	}
	return out, nil
}

func (h *Hub) registerSpacesWeb(api huma.API) {
	tag := []string{"spaces"}
	huma.Register(api, huma.Operation{OperationID: "scopes-pending", Method: http.MethodGet, Path: "/api/scopes/pending", Tags: tag, Summary: "各项目与工作空间的待处理角标计数汇总（范围切换器与「其他范围还有 N 项」用，R-510）"},
		func(ctx context.Context, _ *empty) (*scopesPendingOut, error) {
			return h.computeScopesPending(ctx)
		})
	huma.Register(api, huma.Operation{OperationID: "list-spaces", Method: http.MethodGet, Path: "/api/spaces", Tags: tag, Summary: "列出全部工作空间及其包含的项目（R-510）"},
		func(ctx context.Context, _ *empty) (*spacesOut, error) {
			list, err := h.store.ListSpaces(ctx)
			if err != nil {
				return nil, apiErr(err)
			}
			out := &spacesOut{}
			out.Body.Spaces = list
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "create-space", Method: http.MethodPost, Path: "/api/spaces", Tags: tag, Summary: "新建工作空间（R-510）"},
		func(ctx context.Context, in *spaceCreateIn) (*spaceOut, error) {
			sp, err := h.store.CreateSpace(ctx, in.Body.Name, in.Body.Description, in.Body.ProjectIDs)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("spaces", "projects")
			return &spaceOut{Body: sp}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "update-space", Method: http.MethodPut, Path: "/api/spaces/{id}", Tags: tag, Summary: "更新工作空间名称、说明或成员项目（R-510）"},
		func(ctx context.Context, in *spaceUpdateIn) (*spaceOut, error) {
			var pids []string
			replace := false
			if in.Body.ProjectIDs != nil {
				pids = *in.Body.ProjectIDs
				replace = true
			}
			sp, err := h.store.UpdateSpace(ctx, in.ID, in.Body.Name, in.Body.Description, pids, replace)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("spaces", "projects")
			return &spaceOut{Body: sp}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "delete-space", Method: http.MethodDelete, Path: "/api/spaces/{id}", Tags: tag, Summary: "删除工作空间（不影响项目本身，R-510）"},
		func(ctx context.Context, in *idPath) (*okBody, error) {
			if err := h.store.DeleteSpace(ctx, in.ID); err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("spaces", "projects")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "add-space-project", Method: http.MethodPost, Path: "/api/spaces/{id}/projects", Tags: tag, Summary: "向工作空间添加项目（R-510）"},
		func(ctx context.Context, in *spaceAddProjectIn) (*spaceOut, error) {
			sp, err := h.store.AddSpaceProject(ctx, in.ID, in.Body.ProjectID)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("spaces", "projects")
			return &spaceOut{Body: sp}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "remove-space-project", Method: http.MethodDelete, Path: "/api/spaces/{id}/projects/{project_id}", Tags: tag, Summary: "从工作空间移除项目（R-510）"},
		func(ctx context.Context, in *spaceRemoveProjectIn) (*spaceOut, error) {
			sp, err := h.store.RemoveSpaceProject(ctx, in.ID, in.ProjectID)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("spaces", "projects")
			return &spaceOut{Body: sp}, nil
		})
}
