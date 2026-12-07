package hub

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/store"
)

// projPath 构造带范围前缀的网页路径（R-510）：有项目时用 /proj/<id>/…，无项目时用 /all/…。
func projPath(projectID, sub string) string {
	prefix := "/all"
	if id := strings.TrimSpace(projectID); id != "" {
		prefix = "/proj/" + url.PathEscape(id)
	}
	sub = strings.TrimPrefix(sub, "/")
	if sub == "" {
		return prefix + "/"
	}
	return prefix + "/" + sub
}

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
// Todo 与工作台「待处理」（web/src/app/asks.tsx + inbox.ts + waiton.ts）完全同口径。
type ScopePendingProject struct {
	ProjectID       string `json:"project_id"`
	Name            string `json:"name"`
	Todo            int    `json:"todo" doc:"需要用户处理的事项总数（与工作台「待处理」同口径：决策 + 待验收 + 待转交 + 等待授权/回答会话 + 待审批计划/阶段 + 访客留言 + 受阻 + 被等着定稿的草稿 + 会话记下的草稿 + 停滞 + 指派未开始 + 无会话处理）"`
	Decisions       int    `json:"decisions"`
	Reviews         int    `json:"reviews"`
	Orphans         int    `json:"orphans" doc:"已答复但目标会话已结束/失联的待转交决策"`
	WaitingSessions int    `json:"waiting_sessions"`
	Plans           int    `json:"plans"`
	Guests          int    `json:"guests"`
	Blocked         int    `json:"blocked" doc:"需人工介入的受阻需求（未填等待项或所等项已结束/不存在）"`
	Drafts          int    `json:"drafts" doc:"被受阻需求等着定稿的草稿"`
	Noted           int    `json:"noted" doc:"会话记下、等用户放行或搁置的草稿（R-668）；已被主调度 / 主助理放行的只告知，不计"`
	Stalled         int    `json:"stalled" doc:"停滞的进行中需求"`
	Unstarted       int    `json:"unstarted" doc:"指派送达后超时未开始的待开始需求"`
	Unowned         int    `json:"unowned" doc:"进行中且关联会话全部结束、无在线主调度的需求（R-537）"`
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

const (
	retiredGraceWindow = 2 * time.Minute
	defaultStallWindow = 120 * time.Minute
)

func scopeReviewHeld(r store.Requirement, now time.Time) bool {
	if r.Status != store.ReqReview || r.Review == nil || r.Review.State != "reviewing" {
		return false
	}
	if r.Review.DueAt != nil && !r.Review.DueAt.After(now) {
		return false
	}
	return true
}

func scopeSessionRetiredQuiet(s store.Session) bool {
	if s.RetiredAt == nil || s.State == store.StateEnded {
		return false
	}
	if s.LastUserInputAt != nil && s.LastUserInputAt.After(*s.RetiredAt) {
		return false
	}
	live := s.State == store.StateRunning || s.State == store.StateBackground || s.State == store.StateWaitApproval || (s.State == store.StateWaitReply && s.WaitKind == store.WaitQuestion)
	if live && !s.LastActiveAt.IsZero() && s.LastActiveAt.Sub(*s.RetiredAt) > retiredGraceWindow {
		return false
	}
	return true
}

func scopeSessionDisplayState(s store.Session) string {
	if scopeSessionRetiredQuiet(s) {
		return store.StateEnded
	}
	if s.DoneAt != nil && s.State != store.StateEnded && (s.LastActiveAt.IsZero() || !s.LastActiveAt.After(*s.DoneAt) || (s.State != store.StateRunning && s.State != store.StateBackground)) {
		return "done"
	}
	if s.State == store.StateWaitReply && s.WaitKind == store.WaitQuestion {
		return "waiting_answer"
	}
	return s.State
}

func scopeIsOrphanCandidate(d store.Decision) bool {
	if d.Status != store.DecAnswered {
		return false
	}
	if d.Kind == store.KindRole || d.Kind == store.KindTell || d.Kind == store.KindComment {
		return false
	}
	if d.RequestKind == store.RequestStatus || d.RequestKind == store.RequestWorkingStyle || d.RequestKind == "relay_timeout" || d.RequestKind == "relay_undeliverable" {
		return false
	}
	if d.Kind == store.KindAssetReview && d.FYI {
		return false
	}
	return true
}

func scopePlanNeedsYou(p store.Plan) bool {
	if p.Status == store.PlanDraft {
		return p.CreatedBy == "agent" && !p.Returned
	}
	if p.Status != store.PlanActive || p.Paused {
		return false
	}
	for _, st := range p.Stages {
		if st.Seq != p.Current {
			continue
		}
		if st.Status == store.StageReview {
			return true
		}
		if len(st.Requirements) > 0 {
			allDone := true
			for _, r := range st.Requirements {
				if r.Status != store.ReqReview && r.Status != store.ReqDone && r.Status != store.ReqShelved {
					allDone = false
					break
				}
			}
			if allDone {
				return true
			}
		}
	}
	return false
}

func (h *Hub) computeScopesPending(ctx context.Context) (*scopesPendingOut, error) {
	now := time.Now()
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	spaces, err := h.store.ListSpaces(ctx)
	if err != nil {
		return nil, err
	}
	reqs, err := h.store.ListRequirements(ctx, "", nil)
	if err != nil {
		return nil, err
	}
	decs, err := h.store.ListDecisions(ctx, nil, 500)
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
	stallDur := make(map[string]time.Duration, len(projects))
	for _, p := range projects {
		byProj[p.ID] = &ScopePendingProject{ProjectID: p.ID, Name: p.Name}
		projOrder = append(projOrder, p.ID)
		if p.StallMinutes > 0 {
			stallDur[p.ID] = time.Duration(p.StallMinutes) * time.Minute
		} else {
			stallDur[p.ID] = defaultStallWindow
		}
	}
	unassignedTodo := 0
	ensure := func(pid, name string) *ScopePendingProject {
		if x, ok := byProj[pid]; ok {
			return x
		}
		x := &ScopePendingProject{ProjectID: pid, Name: name}
		byProj[pid] = x
		projOrder = append(projOrder, pid)
		return x
	}
	addItem := func(pid, name string, fn func(*ScopePendingProject)) {
		if pid == "" {
			unassignedTodo++
			return
		}
		fn(ensure(pid, name))
	}

	sessByKey := make(map[string]store.Session, len(sessions))
	for _, s := range sessions {
		sessByKey[s.Key] = s
	}
	sessPtr := func(key string) *store.Session {
		if key == "" {
			return nil
		}
		if s, ok := sessByKey[key]; ok {
			return &s
		}
		return nil
	}
	ownerOf := func(r store.Requirement) *store.Session {
		var best *store.Session
		for _, k := range r.Sessions {
			s, ok := sessByKey[k]
			if !ok {
				continue
			}
			if best == nil || s.LastActiveAt.After(best.LastActiveAt) {
				cp := s
				best = &cp
			}
		}
		return best
	}
	reviewOwnerOf := func(r store.Requirement) *store.Session {
		var bestActive, bestAny *store.Session
		for _, k := range r.Sessions {
			s, ok := sessByKey[k]
			if !ok {
				continue
			}
			if bestAny == nil || s.LastActiveAt.After(bestAny.LastActiveAt) {
				cp := s
				bestAny = &cp
			}
			if s.State != store.StateEnded && (bestActive == nil || s.LastActiveAt.After(bestActive.LastActiveAt)) {
				cp := s
				bestActive = &cp
			}
		}
		if bestActive != nil {
			return bestActive
		}
		return bestAny
	}
	reqProj := func(r store.Requirement, s *store.Session) (string, string) {
		if r.ProjectID != "" {
			return r.ProjectID, r.ProjectName
		}
		if s != nil {
			return s.ProjectID, s.ProjectName
		}
		return "", ""
	}
	decProj := func(d store.Decision, s *store.Session) (string, string) {
		if d.ProjectID != "" {
			return d.ProjectID, d.ProjectName
		}
		if s != nil {
			return s.ProjectID, s.ProjectName
		}
		return "", ""
	}

	reqByCode := make(map[string]store.Requirement, len(reqs))
	reviewReqs := map[string]bool{}
	for _, r := range reqs {
		reqByCode[r.Code] = r
		if r.Status == store.ReqReview && !scopeReviewHeld(r, now) {
			reviewReqs[r.Code] = true
			pid, pname := reqProj(r, reviewOwnerOf(r))
			addItem(pid, pname, func(p *ScopePendingProject) { p.Reviews++ })
		}
	}

	decByCode := make(map[string]store.Decision, len(decs))
	pendingOn := map[string]int{}
	for _, d := range decs {
		decByCode[d.Code] = d
		if d.Status == store.DecPending {
			if d.RequirementCode != "" {
				pendingOn[d.RequirementCode]++
				if reviewReqs[d.RequirementCode] {
					continue // 挂在待验收需求上的决策与需求合并算一件
				}
			}
			pid, pname := decProj(d, sessPtr(d.SessionKey))
			addItem(pid, pname, func(p *ScopePendingProject) { p.Decisions++ })
			continue
		}
		if scopeIsOrphanCandidate(d) {
			s := sessPtr(d.SessionKey)
			if s != nil && s.State != store.StateEnded && s.State != store.StateLost {
				continue
			}
			pid, pname := decProj(d, s)
			addItem(pid, pname, func(p *ScopePendingProject) { p.Orphans++ })
		}
	}

	for _, s := range sessions {
		if s.State == store.StateEnded {
			continue
		}
		ds := scopeSessionDisplayState(s)
		if ds == store.StateEnded || ds == "done" {
			continue
		}
		if s.State == store.StateWaitApproval || (s.State == store.StateWaitReply && s.WaitKind == store.WaitQuestion) {
			addItem(s.ProjectID, s.ProjectName, func(p *ScopePendingProject) { p.WaitingSessions++ })
		}
	}

	// 受阻（blocked）、被等着定稿的草稿（drafts）、停滞（stalled）、指派未开始（unstarted），与 web/src/lib/waiton.ts 同口径
	waitedDrafts := map[string]store.Requirement{}
	for _, b := range reqs {
		if b.Status != store.ReqBlocked {
			continue
		}
		if b.BlockedOn == "" {
			pid, pname := reqProj(b, ownerOf(b))
			addItem(pid, pname, func(p *ScopePendingProject) { p.Blocked++ })
			continue
		}
		seen := map[string]bool{b.Code: true}
		cur := b.BlockedOn
		for {
			if seen[cur] {
				break
			}
			seen[cur] = true
			if strings.HasPrefix(cur, "D-") {
				d, ok := decByCode[cur]
				if (!ok || d.Status != store.DecPending) && cur == b.BlockedOn {
					pid, pname := reqProj(b, ownerOf(b))
					addItem(pid, pname, func(p *ScopePendingProject) { p.Blocked++ })
				}
				break
			}
			r, ok := reqByCode[cur]
			if !ok || r.Status == store.ReqDone || r.Status == store.ReqShelved {
				if cur == b.BlockedOn {
					pid, pname := reqProj(b, ownerOf(b))
					addItem(pid, pname, func(p *ScopePendingProject) { p.Blocked++ })
				}
				break
			}
			if r.Status == store.ReqDraft {
				waitedDrafts[r.Code] = r
			}
			if r.Status == store.ReqBlocked && r.BlockedOn != "" {
				cur = r.BlockedOn
				continue
			}
			break
		}
	}
	for _, r := range waitedDrafts {
		if store.DraftNoticeKind(r) == store.NoticeDraft {
			continue // 会话记的草稿另算一项（R-668），不重复
		}
		pid, pname := reqProj(r, ownerOf(r))
		addItem(pid, pname, func(p *ScopePendingProject) { p.Drafts++ })
	}
	// 会话记下的草稿（R-668）：要处理的算一项；已放行、只告知的不计
	for _, r := range reqs {
		if store.DraftNoticeKind(r) == store.NoticeDraft {
			pid, pname := reqProj(r, ownerOf(r))
			addItem(pid, pname, func(p *ScopePendingProject) { p.Noted++ })
		}
	}

	for _, r := range reqs {
		if r.Status == store.ReqInProgress && r.NoOwnerOverdueAt != nil {
			pid, pname := reqProj(r, ownerOf(r))
			addItem(pid, pname, func(p *ScopePendingProject) { p.Unowned++ })
		} else if r.Status == store.ReqInProgress && pendingOn[r.Code] == 0 {
			hasBusy := false
			last := r.UpdatedAt
			for _, k := range r.Sessions {
				s, ok := sessByKey[k]
				if !ok {
					continue
				}
				if s.State == store.StateRunning || s.State == store.StateBackground || s.State == store.StateWaitApproval {
					hasBusy = true
					break
				}
				if s.LastActiveAt.After(last) {
					last = s.LastActiveAt
				}
			}
			if !hasBusy && !last.IsZero() {
				limit := stallDur[r.ProjectID]
				if limit <= 0 {
					limit = defaultStallWindow
				}
				if now.Sub(last) >= limit {
					pid, pname := reqProj(r, ownerOf(r))
					addItem(pid, pname, func(p *ScopePendingProject) { p.Stalled++ })
				}
			}
		}
		if r.Status == store.ReqReady && r.OfferedTo != "" && r.OfferOverdueAt != nil {
			s := sessPtr(r.OfferedTo)
			if s == nil {
				s = ownerOf(r)
			}
			pid, pname := reqProj(r, s)
			addItem(pid, pname, func(p *ScopePendingProject) { p.Unstarted++ })
		}
	}

	for _, p := range plans {
		if scopePlanNeedsYou(p) {
			addItem(p.ProjectID, "", func(x *ScopePendingProject) { x.Plans++ })
		}
	}
	for _, c := range comments {
		addItem(c.ProjectID, "", func(x *ScopePendingProject) { x.Guests++ })
	}
	for _, cp := range commsByProj {
		if cp.ProjectID != "" {
			ensure(cp.ProjectID, cp.Name).CommsStuck += cp.Count
		}
	}
	assetTotal := 0
	for pid, n := range assetPending {
		assetTotal += n
		if n > 0 && pid != "" {
			ensure(pid, "").AssetsPending += n
		}
	}

	out := &scopesPendingOut{}
	out.Body.Total = unassignedTodo
	out.Body.CommsStuck = commsTotal
	out.Body.AssetsPending = assetTotal
	out.Body.Projects = make([]ScopePendingProject, 0, len(projOrder))
	for _, pid := range projOrder {
		x := byProj[pid]
		x.Todo = x.Decisions + x.Reviews + x.Orphans + x.WaitingSessions + x.Plans + x.Guests + x.Blocked + x.Drafts + x.Noted + x.Stalled + x.Unstarted + x.Unowned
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
