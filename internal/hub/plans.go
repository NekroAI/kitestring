package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 计划（R-43）：需求之上的一层。一个计划分成有顺序的阶段，阶段内可以放多条需求。
// 推进规则：开始 / 批准 → 第一个阶段解锁；阶段内需求都做完（待验收 / 已完成）后 Agent 交阶段小结；
// 你通过整个阶段 → 其中还没验收的需求一并通过，下一阶段解锁并交给负责会话；最后一个阶段通过 → 计划完成。
// 已通过阶段里的需求被重开时计划暂停，修好之前不能往下走。计划进展作为 kind=plan 的送达注入负责会话。

type planOut struct {
	Body store.Plan
}

// planCreatedOut：Agent 建计划后的计划，外加同名需求已关联的说明（R-128）。
type planCreatedOut struct {
	Body struct {
		store.Plan
		Notices []string `json:"notices,omitempty" doc:"需要知道的处理：与已有需求同名的新需求直接关联了已有需求，没有新建副本"`
	}
}

// stageSubmittedOut：交小结后的计划，外加表达块的解析提示（R-97）。
type stageSubmittedOut struct {
	Body struct {
		store.Plan
		BlockWarnings []string `json:"block_warnings,omitempty" doc:"没有保存的块及原因；小结本身已交"`
	}
}

type plansOut struct {
	Body struct {
		Plans []store.Plan `json:"plans"`
	}
}

// planReqIn 是阶段里的一条需求：给 ref 表示已有需求，否则按标题等字段新建。
type planReqIn struct {
	Ref        string `json:"ref,omitempty" doc:"已有需求的编号（如 R-12）或 ID"`
	Title      string `json:"title,omitempty" doc:"新建需求的标题（不给 ref 时必填）"`
	Detail     string `json:"detail,omitempty"`
	Acceptance string `json:"acceptance,omitempty"`
	Priority   string `json:"priority,omitempty" enum:"P0,P1,P2,P3"`
	Kind       string `json:"kind,omitempty" enum:"design,feature"`
}

type stageIn struct {
	ID           string      `json:"id,omitempty" doc:"已有阶段的 ID；不给表示新阶段"`
	Title        string      `json:"title"`
	Requirements []planReqIn `json:"requirements"`
}

type planFields struct {
	Title        string    `json:"title" minLength:"1"`
	Goal         string    `json:"goal,omitempty"`
	ProjectID    string    `json:"project_id,omitempty"`
	OwnerSession string    `json:"owner_session,omitempty" doc:"负责会话：阶段解锁后需求自动交给它"`
	Stages       []stageIn `json:"stages,omitempty" doc:"按顺序排列的阶段；编辑时不给表示不改阶段"`
}

type planCreateBody struct {
	Title        string    `json:"title" minLength:"1"`
	Goal         string    `json:"goal,omitempty"`
	ProjectID    string    `json:"project_id,omitempty"`
	OwnerSession string    `json:"owner_session,omitempty" doc:"负责会话：阶段解锁后需求自动交给它"`
	Stages       []stageIn `json:"stages" minItems:"1" doc:"按顺序排列的阶段"`
	Start        bool      `json:"start,omitempty" doc:"为真时建好后立即开始"`
}

type commentBody struct {
	Comment string   `json:"comment,omitempty"`
	Files   []string `json:"files,omitempty" doc:"附言里的图片 ID（先上传到 /api/files）"`
}

// note 是附言：文字加图，随计划进展一起送达。
type note struct {
	text  string
	files []store.FileRef
}

func (n note) empty() bool { return strings.TrimSpace(n.text) == "" && len(n.files) == 0 }

func (h *Hub) noteOf(ctx context.Context, b commentBody) (note, error) {
	files, err := h.store.ResolveFiles(ctx, b.Files)
	return note{text: strings.TrimSpace(b.Comment), files: files}, err
}

// resolveStages 把输入的阶段转成存储层的格式；没有 ref 的需求就地新建（草稿）。
//
// dedupe 为真（Agent 建计划）时：新需求与同项目里未关闭的需求同名，就直接关联已有需求、不新建副本，
// 并在 notices 里说明（R-128）；已经属于别的计划的同名需求不动，仍新建并提示。
func (h *Hub) resolveStages(ctx context.Context, in []stageIn, projectID, createdBy, sessionKey string, dedupe bool) ([]store.StageInput, []string, error) {
	var notices []string
	out := make([]store.StageInput, 0, len(in))
	for _, st := range in {
		si := store.StageInput{ID: st.ID, Title: st.Title, Requirements: []string{}}
		for _, ri := range st.Requirements {
			if ri.Ref != "" {
				r, err := h.store.GetRequirement(ctx, ri.Ref)
				if err != nil {
					return nil, nil, huma.Error400BadRequest("需求不存在：" + ri.Ref)
				}
				si.Requirements = append(si.Requirements, r.ID)
				continue
			}
			if strings.TrimSpace(ri.Title) == "" {
				return nil, nil, huma.Error400BadRequest("阶段里的新需求需要标题")
			}
			if dedupe {
				if ex, err := h.store.OpenRequirementByTitle(ctx, projectID, ri.Title); err == nil {
					if ex.PlanCode == "" {
						si.Requirements = append(si.Requirements, ex.ID)
						notices = append(notices, fmt.Sprintf("「%s」与已有需求 %s 同名，已直接关联 %s，没有新建副本", strings.TrimSpace(ri.Title), ex.Code, ex.Code))
						continue
					}
					notices = append(notices, fmt.Sprintf("「%s」与已有需求 %s 同名，但 %s 已在计划 %s 里，仍新建了一条；如果是重复，请改用 ref 引用或搁置多余的", strings.TrimSpace(ri.Title), ex.Code, ex.Code, ex.PlanCode))
				}
			}
			r, err := h.store.CreateRequirement(ctx, store.Requirement{
				ProjectID: projectID, Title: strings.TrimSpace(ri.Title), Detail: ri.Detail, Acceptance: ri.Acceptance,
				Priority: ri.Priority, Kind: ri.Kind, CreatedBy: createdBy,
			})
			if err != nil {
				return nil, nil, apiErr(err)
			}
			if sessionKey != "" {
				_ = h.store.LinkSession(ctx, r.ID, sessionKey)
			}
			si.Requirements = append(si.Requirements, r.ID)
		}
		out = append(out, si)
	}
	return out, notices, nil
}

// planMsg 记下一条给负责会话的计划进展（没有负责会话时不记）；由 planChanged 统一下发。
func (h *Hub) planMsg(ctx context.Context, x store.Plan, text string, files ...store.FileRef) {
	if x.OwnerSession == "" {
		return
	}
	s, err := h.store.GetSession(ctx, x.OwnerSession)
	if err != nil {
		return
	}
	if _, err := h.store.CreateDecision(ctx, store.Decision{
		Kind: store.KindPlan, SessionKey: s.Key, ProjectID: x.ProjectID, PlanID: x.ID, Question: x.Title, Answer: text, AnswerFiles: files,
	}); err != nil {
		h.log.Warn("记录计划进展失败", "err", err)
	}
	if s.State == store.StateEnded || s.State == store.StateLost {
		h.noticeSweep(ctx) // 负责会话已结束：只告知的进展（计划已完成）当场关掉，不进待转交（R-265）
	}
}

func stageName(st store.Stage) string { return fmt.Sprintf("阶段 %d「%s」", st.Seq, st.Title) }

// unlockStage 让阶段进入进行中：其中没做完的需求（不含已搁置，R-175）交给负责会话（关联、待开始并送达）；
// 没有负责会话时只把草稿改为待开始，等你手动交出。
func (h *Hub) unlockStage(ctx context.Context, x store.Plan, st store.Stage) error {
	ctx = store.WithActor(ctx, store.Actor{Kind: store.ActorSystem, Via: "plan", Ref: x.Code}) // 阶段解锁是纸鸢自动做的（R-153）
	if err := h.store.SetStageStatus(ctx, st.ID, store.StageActive, ""); err != nil {
		return err
	}
	for _, r := range st.Requirements {
		if r.Status == store.ReqDone || r.Status == store.ReqShelved {
			continue // 已完成、已搁置的保持原状：搁置只能由用户明确重新打开（R-175）
		}
		if x.OwnerSession != "" && !h.handledElsewhere(ctx, r.ID, x.OwnerSession) {
			if _, err := h.assignQuiet(ctx, r.ID, x.OwnerSession, fmt.Sprintf("属于计划 %s「%s」%s。", x.Code, x.Title, stageName(st)), ""); err == nil {
				continue
			}
		}
		if r.Status == store.ReqDraft {
			if _, err := h.store.SetRequirementStatus(ctx, r.ID, store.ReqReady); err != nil {
				return err
			}
		}
	}
	return nil
}

// handledElsewhere 判断需求已被用户手动交给了别的会话（待开始已送达别人，或别人正在做），
// 阶段解锁时不再推给计划负责会话，避免同一条需求同时推给两个会话（R-99）。
func (h *Hub) handledElsewhere(ctx context.Context, id, owner string) bool {
	r, err := h.store.GetRequirement(ctx, id)
	if err != nil {
		return false
	}
	if r.OfferedTo != "" && r.OfferedTo != owner {
		return true
	}
	if r.Status == store.ReqInProgress || r.Status == store.ReqReview {
		for _, k := range r.Sessions {
			if k != owner {
				return true
			}
		}
	}
	return false
}

// checkPlanOwner 校验计划负责会话：顾问和审查员只给建议 / 审查，不接需求，不能当负责会话。
func (h *Hub) checkPlanOwner(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	s, err := h.store.GetSession(ctx, key)
	if err != nil {
		return nil
	}
	if s.Role == roles.Advisor || s.Role == roles.Reviewer || s.Role == roles.Aide {
		return huma.Error400BadRequest("身份为" + roles.Label(s.Role) + "的会话不能当计划的负责会话，请选主调度、开发或无身份的会话")
	}
	return nil
}

func unfinished(st store.Stage) []string {
	var out []string
	for _, r := range st.Requirements {
		if r.Status != store.ReqShelved && !r.Finished() { // 已搁置的不计入阶段完成（R-175）
			out = append(out, r.Code)
		}
	}
	return out
}

func withComment(text string, n note) string {
	switch {
	case n.text != "":
		return text + "附言：" + n.text
	case len(n.files) > 0:
		return text + "附言见附件。"
	}
	return text
}

const stageHowTo = "阶段内需求都做完（待验收）后，用 stage_submit 交阶段小结；用户验收通过后，下一阶段会自动交给你。"

// startPlan 开始（或批准）一个计划：第一个阶段解锁。
func (h *Hub) startPlan(ctx context.Context, ref string, n note) (store.Plan, error) {
	x, err := h.store.GetPlan(ctx, ref)
	if err != nil {
		return x, apiErr(err)
	}
	if x.Status != store.PlanDraft && x.Status != store.PlanShelved {
		return x, huma.Error400BadRequest(x.Code + " 已经开始了")
	}
	if len(x.Stages) == 0 {
		return x, huma.Error400BadRequest("计划至少要有一个阶段")
	}
	if err := h.store.SetPlanStatus(ctx, x.ID, store.PlanActive); err != nil {
		return x, err
	}
	if x.Returned {
		_ = h.store.SetPlanReturned(ctx, x.ID, false)
	}
	st, _ := x.Stage(x.Current)
	verb := "开始"
	if x.CreatedBy == "agent" {
		verb = "已获用户批准，开始"
	}
	h.planMsg(ctx, x, withComment(fmt.Sprintf("计划%s：共 %d 个阶段，现在是%s，其中的需求已指派给你。%s", verb, len(x.Stages), stageName(st), stageHowTo), n), n.files...)
	if err := h.unlockStage(ctx, x, st); err != nil {
		return x, err
	}
	h.onUserPlanEvent(ctx, x, fmt.Sprintf("用户批准了计划 %s「%s」，%s已解锁。", x.Code, brief(x.Title, 30), stageName(st)))
	h.dismissPush(x.ProjectID, notify.EventDecisionRaised, pushTagPlan(x.Code))
	return h.planChanged(ctx, x.ID)
}

// rejectPlan 用户退回 Agent 拆出的计划：回到草稿（标记已退回），附言送给它，改完可重新提交（R-176）。退回必须附意见或图片（R-161）。
func (h *Hub) rejectPlan(ctx context.Context, ref string, n note) (store.Plan, error) {
	x, err := h.store.GetPlan(ctx, ref)
	if err != nil {
		return x, apiErr(err)
	}
	if x.Status != store.PlanDraft || x.Returned {
		return x, huma.Error400BadRequest(x.Code + " 不在待批准状态")
	}
	if n.empty() {
		return x, huma.Error400BadRequest("请写下退回的意见或附上图片")
	}
	if err := h.store.SetPlanReturned(ctx, x.ID, true); err != nil {
		return x, err
	}
	h.planMsg(ctx, x, returnedText("这个计划", n.text)+"；改完后可重新提交\n用 plan_update（命令行 ks plan update "+x.Code+" --file plan.json）修改并重新提交这个计划，不要另建新计划。", n.files...)
	h.onUserPlanEvent(ctx, x, fmt.Sprintf("用户退回了计划 %s「%s」（回到草稿，要求修改）。", x.Code, brief(x.Title, 30)))
	h.dismissPush(x.ProjectID, notify.EventDecisionRaised, pushTagPlan(x.Code))
	return h.planChanged(ctx, x.ID)
}

// stageFor 取当前可操作的阶段：只能是计划的当前阶段。
func stageFor(x store.Plan, seq int) (store.Stage, error) {
	if x.Status != store.PlanActive {
		return store.Stage{}, huma.Error400BadRequest(x.Code + " 不在进行中")
	}
	st, ok := x.Stage(seq)
	if !ok {
		return st, huma.Error404NotFound(fmt.Sprintf("%s 没有阶段 %d", x.Code, seq))
	}
	if seq != x.Current {
		return st, huma.Error400BadRequest(fmt.Sprintf("%s 当前是阶段 %d，不能操作阶段 %d", x.Code, x.Current, seq))
	}
	return st, nil
}

// submitStage：Agent 交阶段小结，阶段进入待阶段验收。
func (h *Hub) submitStage(ctx context.Context, ref string, seq int, summary string, bs []blocks.Block) (store.Plan, error) {
	x, err := h.store.GetPlan(ctx, ref)
	if err != nil {
		return x, apiErr(err)
	}
	st, err := stageFor(x, seq)
	if err != nil {
		return x, err
	}
	if left := unfinished(st); len(left) > 0 {
		return x, huma.Error400BadRequest("阶段里还有需求没做完：" + strings.Join(left, "、") + "。做完并设为待验收后再交阶段小结")
	}
	if strings.TrimSpace(summary) == "" {
		return x, huma.Error400BadRequest("请写阶段小结：这一阶段做了什么、怎么验证的")
	}
	if err := h.store.SetStageStatus(ctx, st.ID, store.StageReview, strings.TrimSpace(summary)); err != nil {
		return x, err
	}
	if err := h.store.SetStageBlocks(ctx, st.ID, bs); err != nil {
		return x, err
	}
	h.sendNotify(x.ProjectID, notify.Message{Event: notify.EventRequirementReview, Tag: pushTagStage(x.Code, st.Seq), Title: pushStageTitle(x.Code, st.Seq), Body: pushStageBody(x.Title, st.Title), Group: "kitestring"}, projPath(x.ProjectID, "requirements?plan="+x.Code))
	return h.planChanged(ctx, x.ID)
}

// passStage：你验收通过整个阶段。还没单独验收的需求一并通过，下一阶段解锁；最后一个阶段通过则计划完成。
func (h *Hub) passStage(ctx context.Context, ref string, seq int, n note) (store.Plan, error) {
	x, err := h.store.GetPlan(ctx, ref)
	if err != nil {
		return x, apiErr(err)
	}
	st, err := stageFor(x, seq)
	if err != nil {
		return x, err
	}
	if x.Paused {
		return x, huma.Error400BadRequest("前面已通过的阶段里有需求被重开了，修好并验收后再继续")
	}
	if left := unfinished(st); len(left) > 0 {
		return x, huma.Error400BadRequest("阶段里还有需求没做完：" + strings.Join(left, "、"))
	}
	dismissTags := []string{pushTagStage(x.Code, st.Seq)}
	for _, r := range st.Requirements {
		if r.Status == store.ReqReview {
			done, err := h.store.SetRequirementStatus(store.WithActor(ctx, store.Actor{Via: "plan", Ref: x.Code}), r.ID, store.ReqDone)
			if err != nil {
				return x, err
			}
			dismissTags = append(dismissTags, pushTagRequirement(done.Code))
			h.refreshDelivered(ctx, done)
			h.commitHint(ctx, done, "") // 阶段验收把待验收的需求一并完成，同样提示主调度提交（R-192）
		}
	}
	if err := h.store.SetStageStatus(ctx, st.ID, store.StagePassed, ""); err != nil {
		return x, err
	}
	h.dismissPush(x.ProjectID, notify.EventRequirementReview, dismissTags...)
	// 后面的阶段如果需求都已逐条验收完成（在阶段解锁前就单独验收了），一并自动通过，推进到第一个还有活的阶段（D-60）
	msg := stageName(st) + "已验收通过。"
	var auto []string
	next, ok := x.Stage(seq + 1)
	for ok && allDone(next) {
		if err := h.store.SetStageStatus(ctx, next.ID, store.StagePassed, ""); err != nil {
			return x, err
		}
		auto = append(auto, stageName(next))
		next, ok = x.Stage(next.Seq + 1)
	}
	if len(auto) > 0 {
		msg += strings.Join(auto, "、") + "的需求都已逐条验收，自动通过。"
	}
	if !ok {
		if err := h.store.SetPlanStatus(ctx, x.ID, store.PlanDone); err != nil {
			return x, err
		}
		h.planMsg(ctx, x, withComment(msg+"计划全部完成。", n), n.files...)
		h.onUserPlanEvent(ctx, x, fmt.Sprintf("用户验收通过了计划 %s「%s」的%s，计划全部完成。", x.Code, brief(x.Title, 30), stageName(st)))
		return h.planChanged(ctx, x.ID)
	}
	h.planMsg(ctx, x, withComment(fmt.Sprintf("%s现在进入%s，其中的需求已指派给你。%s", msg, stageName(next), stageHowTo), n), n.files...)
	if err := h.unlockStage(ctx, x, next); err != nil {
		return x, err
	}
	h.onUserPlanEvent(ctx, x, fmt.Sprintf("用户验收通过了计划 %s「%s」的%s，%s已解锁。", x.Code, brief(x.Title, 30), stageName(st), stageName(next)))
	return h.planChanged(ctx, x.ID)
}

// allDone：阶段里有（未搁置的）需求、且全部已完成。
func allDone(st store.Stage) bool {
	n := 0
	for _, r := range st.Requirements {
		if r.Status == store.ReqShelved {
			continue // 已搁置的不计（R-175）
		}
		if r.Status != store.ReqDone {
			return false
		}
		n++
	}
	return n > 0
}

// reviseStage：退回整个阶段，附意见；阶段回到进行中。
func (h *Hub) reviseStage(ctx context.Context, ref string, seq int, n note) (store.Plan, error) {
	x, err := h.store.GetPlan(ctx, ref)
	if err != nil {
		return x, apiErr(err)
	}
	st, err := stageFor(x, seq)
	if err != nil {
		return x, err
	}
	if n.empty() {
		return x, huma.Error400BadRequest("请写下退回的意见或附上图片")
	}
	if err := h.store.SetStageStatus(ctx, st.ID, store.StageActive, ""); err != nil {
		return x, err
	}
	h.planMsg(ctx, x, returnedText(stageName(st), n.text)+"\n按意见修改后，重新用 stage_submit 交阶段小结。", n.files...)
	h.onUserPlanEvent(ctx, x, fmt.Sprintf("用户退回了计划 %s「%s」的%s（阶段回到进行中）。", x.Code, brief(x.Title, 30), stageName(st)))
	h.dismissPush(x.ProjectID, notify.EventRequirementReview, pushTagStage(x.Code, st.Seq))
	return h.planChanged(ctx, x.ID)
}

// settlePlan 在编辑后整理进行中的计划：当前阶段还没解锁就解锁；全部通过就完成；完成后又加了阶段就重新进行。
func (h *Hub) settlePlan(ctx context.Context, x store.Plan) error {
	if x.Status != store.PlanActive && x.Status != store.PlanDone {
		return nil
	}
	if x.Current == 0 {
		if x.Status != store.PlanDone {
			return h.store.SetPlanStatus(ctx, x.ID, store.PlanDone)
		}
		return nil
	}
	if x.Status == store.PlanDone {
		if err := h.store.SetPlanStatus(ctx, x.ID, store.PlanActive); err != nil {
			return err
		}
	}
	if st, _ := x.Stage(x.Current); st.Status == store.StageLocked {
		return h.unlockStage(ctx, x, st)
	}
	return nil
}

// reopenStage 在阶段里的需求改状态后调用（before 是改之前的需求）：
// 需求离开待验收 / 已完成时，待阶段验收的阶段回到进行中——小结已经过时。
func (h *Hub) reopenStage(ctx context.Context, r store.Requirement, status string) {
	if r.PlanID == "" || r.StageStatus != store.StageReview || status == store.ReqReview || status == store.ReqDone {
		return
	}
	x, err := h.store.GetPlan(ctx, r.PlanID)
	if err != nil {
		return
	}
	if st, ok := x.Stage(r.StageSeq); ok {
		_ = h.store.SetStageStatus(ctx, st.ID, store.StageActive, "")
	}
}

// planChanged 在计划变化后一次性下发负责会话的送达（进展 + 交出的需求），并通知网页刷新。
func (h *Hub) planChanged(ctx context.Context, id string) (store.Plan, error) {
	x, err := h.store.GetPlan(ctx, id)
	if err != nil {
		return x, apiErr(err)
	}
	if s, err := h.store.GetSession(ctx, x.OwnerSession); err == nil {
		h.pushDecisions(ctx, s.DeviceID)
		h.maybeWakeCodexQueue(ctx, s.Key)
	}
	h.broker.publish("plans", "requirements", "decisions", "sessions")
	return x, nil
}

func (h *Hub) registerPlans(api huma.API) {
	tag := []string{"plans"}
	huma.Register(api, huma.Operation{OperationID: "list-plans", Method: http.MethodGet, Path: "/api/plans", Tags: tag},
		func(ctx context.Context, in *struct {
			ProjectID  string `query:"project_id"`
			ProjectIDs string `query:"project_ids"`
			SpaceID    string `query:"space_id"`
		}) (*plansOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			out := &plansOut{}
			if restricted && len(pids) == 0 {
				out.Body.Plans = []store.Plan{}
				return out, nil
			}
			single := ""
			if restricted && len(pids) == 1 {
				single = pids[0]
			}
			list, err := h.store.ListPlans(ctx, single)
			if err != nil {
				return nil, err
			}
			if restricted && len(pids) > 1 {
				allow := toIDSet(pids)
				filtered := make([]store.Plan, 0, len(list))
				for _, p := range list {
					if allow[p.ProjectID] {
						filtered = append(filtered, p)
					}
				}
				list = filtered
			}
			out.Body.Plans = list
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "create-plan", Method: http.MethodPost, Path: "/api/plans", Tags: tag, Summary: "新建计划（start 为真时立即开始）"},
		func(ctx context.Context, in *struct {
			Body planCreateBody
		}) (*planOut, error) {
			b := in.Body
			if len(b.Stages) == 0 {
				return nil, huma.Error400BadRequest("计划至少要有一个阶段")
			}
			stages, _, err := h.resolveStages(ctx, b.Stages, b.ProjectID, "user", "", false)
			if err != nil {
				return nil, err
			}
			if err := h.checkPlanOwner(ctx, b.OwnerSession); err != nil {
				return nil, err
			}
			x, err := h.store.CreatePlan(ctx, store.Plan{Title: b.Title, Goal: b.Goal, ProjectID: b.ProjectID, OwnerSession: b.OwnerSession, CreatedBy: "user"}, stages)
			if err != nil {
				return nil, apiErr(err)
			}
			if b.Start {
				x, err = h.startPlan(ctx, x.ID, note{})
				if err != nil {
					return nil, err
				}
				return &planOut{Body: x}, nil
			}
			x, err = h.planChanged(ctx, x.ID)
			return &planOut{Body: x}, err
		})
	huma.Register(api, huma.Operation{OperationID: "get-plan", Method: http.MethodGet, Path: "/api/plans/{ref}", Tags: tag},
		func(ctx context.Context, in *refPath) (*planOut, error) {
			x, err := h.store.GetPlan(ctx, in.Ref)
			return &planOut{Body: x}, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "update-plan", Method: http.MethodPut, Path: "/api/plans/{ref}", Tags: tag, Summary: "编辑计划；给出 stages 时按它重排阶段与需求"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body planFields
		}) (*planOut, error) {
			cur, err := h.store.GetPlan(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			b := in.Body
			var stages []store.StageInput
			if b.Stages != nil {
				if stages, _, err = h.resolveStages(ctx, b.Stages, b.ProjectID, "user", "", false); err != nil {
					return nil, err
				}
			}
			if err := h.checkPlanOwner(ctx, b.OwnerSession); err != nil {
				return nil, err
			}
			x, err := h.store.UpdatePlan(ctx, store.Plan{ID: cur.ID, Title: b.Title, Goal: b.Goal, ProjectID: b.ProjectID, OwnerSession: b.OwnerSession}, stages)
			if err != nil {
				return nil, apiErr(err)
			}
			if err := h.settlePlan(ctx, x); err != nil {
				return nil, apiErr(err)
			}
			x, err = h.planChanged(ctx, x.ID)
			return &planOut{Body: x}, err
		})
	huma.Register(api, huma.Operation{OperationID: "delete-plan", Method: http.MethodDelete, Path: "/api/plans/{ref}", Tags: tag, Summary: "删除计划（其中的需求保留）"},
		func(ctx context.Context, in *refPath) (*okBody, error) {
			x, err := h.store.GetPlan(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			if err := h.store.DeletePlan(ctx, x.ID); err != nil {
				return nil, apiErr(err)
			}
			var dismissTags []string
			if x.Status == store.PlanDraft && x.CreatedBy == "agent" && !x.Returned {
				dismissTags = append(dismissTags, pushTagPlan(x.Code))
			}
			for _, st := range x.Stages {
				if st.Status == store.StageReview {
					dismissTags = append(dismissTags, pushTagStage(x.Code, st.Seq))
				}
			}
			if len(dismissTags) > 0 {
				h.dismissPush(x.ProjectID, notify.EventDecisionRaised, dismissTags...)
			}
			h.broker.publish("plans", "requirements")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "start-plan", Method: http.MethodPost, Path: "/api/plans/{ref}/start", Tags: tag, Summary: "开始 / 批准计划：第一个阶段解锁并交给负责会话"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body commentBody
		}) (*planOut, error) {
			n, err := h.noteOf(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			x, err := h.startPlan(ctx, in.Ref, n)
			if err == nil {
				h.awayUser(ctx, "plan_start", x.ProjectID, x.Code, x.Title, awayPlanApproved) // R-210
			}
			return &planOut{Body: x}, err
		})
	huma.Register(api, huma.Operation{OperationID: "reject-plan", Method: http.MethodPost, Path: "/api/plans/{ref}/reject", Tags: tag, Summary: "不批准 Agent 拆出的计划（搁置，附言送达）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body commentBody
		}) (*planOut, error) {
			n, err := h.noteOf(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			x, err := h.rejectPlan(ctx, in.Ref, n)
			if err == nil {
				h.awayUser(ctx, "plan_reject", x.ProjectID, x.Code, x.Title, awayPlanRejected) // R-210
			}
			return &planOut{Body: x}, err
		})
	huma.Register(api, huma.Operation{OperationID: "pass-stage", Method: http.MethodPost, Path: "/api/plans/{ref}/stages/{seq}/pass", Tags: tag, Summary: "验收通过整个阶段，下一阶段自动开始"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Seq  int    `path:"seq"`
			Body commentBody
		}) (*planOut, error) {
			n, err := h.noteOf(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			x, err := h.passStage(ctx, in.Ref, in.Seq, n)
			if err == nil {
				h.awayUser(ctx, "stage_pass", x.ProjectID, x.Code, x.Title, awayStagePassed(in.Seq)) // R-210
			}
			return &planOut{Body: x}, err
		})
	huma.Register(api, huma.Operation{OperationID: "revise-stage", Method: http.MethodPost, Path: "/api/plans/{ref}/stages/{seq}/revise", Tags: tag, Summary: "退回整个阶段（附意见）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Seq  int    `path:"seq"`
			Body commentBody
		}) (*planOut, error) {
			n, err := h.noteOf(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			x, err := h.reviseStage(ctx, in.Ref, in.Seq, n)
			if err == nil {
				h.awayUser(ctx, "stage_revise", x.ProjectID, x.Code, x.Title, awayStageReturned(in.Seq)) // R-210
			}
			return &planOut{Body: x}, err
		})
}

func parsePlanStatuses(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(strings.ReplaceAll(item, "，", ","), ",") {
			st := strings.TrimSpace(part)
			if st == "" {
				continue
			}
			switch st {
			case store.PlanDraft, store.PlanActive, store.PlanDone, store.PlanShelved:
			default:
				return nil, fmt.Errorf("不支持的计划状态 %q（可选：draft / active / done / shelved）", st)
			}
			if !seen[st] {
				seen[st] = true
				out = append(out, st)
			}
		}
	}
	return out, nil
}

func (h *Hub) registerAgentPlans(api huma.API) {
	tag := []string{"agent"}
	huma.Register(api, huma.Operation{OperationID: "agent-list-plans", Method: http.MethodGet, Path: "/api/agent/plans", Tags: tag, Summary: "列出计划（默认当前会话所在项目，支持全部项目与按状态筛选，R-637）"},
		func(ctx context.Context, in *struct {
			SessionKey string   `query:"session_key"`
			All        bool     `query:"all" doc:"为真时列出所有项目，否则只列会话所在项目"`
			Status     []string `query:"status" doc:"按状态过滤：draft / active / done / shelved（可重复或逗号分隔）"`
		}) (*plansOut, error) {
			statuses, err := parsePlanStatuses(in.Status)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			project := ""
			if !in.All && in.SessionKey != "" {
				if x, err := h.store.GetSession(ctx, in.SessionKey); err == nil {
					project = x.ProjectID
				}
			}
			list, err := h.store.ListPlans(ctx, project)
			if err != nil {
				return nil, err
			}
			if len(statuses) > 0 {
				allow := map[string]bool{}
				for _, st := range statuses {
					allow[st] = true
				}
				filtered := make([]store.Plan, 0, len(list))
				for _, p := range list {
					if allow[p.Status] {
						filtered = append(filtered, p)
					}
				}
				list = filtered
			}
			out := &plansOut{}
			out.Body.Plans = list
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-create-plan", Method: http.MethodPost, Path: "/api/agent/plans", Tags: tag, Summary: "Agent 把大目标拆成计划，等用户批准后开始处理"},
		func(ctx context.Context, in *struct {
			Body struct {
				Title      string    `json:"title" minLength:"1"`
				Goal       string    `json:"goal,omitempty"`
				Stages     []stageIn `json:"stages" minItems:"1"`
				SessionKey string    `json:"session_key,omitempty"`
			}
		}) (*planCreatedOut, error) {
			b := in.Body
			project, owner := "", b.SessionKey
			if b.SessionKey != "" {
				if x, err := h.store.GetSession(ctx, b.SessionKey); err == nil {
					project = x.ProjectID
					// 顾问 / 审查员建的计划，负责会话改为本项目的 PM（没有就留空），避免推给自己（R-99）
					if x.Role == roles.Advisor || x.Role == roles.Reviewer || x.Role == roles.Aide {
						owner = h.projectPM(ctx, project)
					}
				}
			}
			for _, st := range b.Stages {
				for _, ri := range st.Requirements {
					if ri.Ref != "" {
						continue
					}
					if strings.TrimSpace(ri.Title) == "" {
						return nil, huma.Error400BadRequest("阶段里的新需求需要标题")
					}
				}
			}
			stages, notices, err := h.resolveStages(ctx, b.Stages, project, "agent", b.SessionKey, true)
			if err != nil {
				return nil, err
			}
			x, err := h.store.CreatePlan(ctx, store.Plan{Title: b.Title, Goal: b.Goal, ProjectID: project, OwnerSession: owner, CreatedBy: "agent"}, stages)
			if err != nil {
				return nil, apiErr(err)
			}
			h.sendNotify(x.ProjectID, notify.Message{Event: notify.EventDecisionRaised, Tag: pushTagPlan(x.Code), Title: pushPlanTitle(x.Code, false), Body: x.Title, Group: "kitestring"}, projPath(x.ProjectID, "requirements?plan="+x.Code))
			x, err = h.planChanged(ctx, x.ID)
			out := &planCreatedOut{}
			out.Body.Plan, out.Body.Notices = x, notices
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "agent-update-plan", Method: http.MethodPut, Path: "/api/agent/plans/{ref}", Tags: tag, Summary: "Agent 修改被用户退回的计划并重新提交，计划回到待批准（R-176）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				Title      string    `json:"title,omitempty" doc:"不给表示不改标题"`
				Goal       *string   `json:"goal,omitempty" doc:"不给表示不改目标"`
				Stages     []stageIn `json:"stages,omitempty" doc:"不给表示不改阶段；给了就按它重排（已有阶段带 id）"`
				SessionKey string    `json:"session_key,omitempty"`
			}
		}) (*planCreatedOut, error) {
			cur, err := h.store.GetPlan(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			if cur.Status != store.PlanDraft || !cur.Returned {
				return nil, huma.Error400BadRequest(cur.Code + " 没有被用户退回，不能这样修改（已提交待批准的计划等用户处理）")
			}
			b := in.Body
			var stages []store.StageInput
			var notices []string
			if b.Stages != nil {
				if stages, notices, err = h.resolveStages(ctx, b.Stages, cur.ProjectID, "agent", b.SessionKey, true); err != nil {
					return nil, err
				}
			}
			next := store.Plan{ID: cur.ID, Title: cur.Title, Goal: cur.Goal, ProjectID: cur.ProjectID, OwnerSession: cur.OwnerSession}
			if strings.TrimSpace(b.Title) != "" {
				next.Title = b.Title
			}
			if b.Goal != nil {
				next.Goal = *b.Goal
			}
			x, err := h.store.UpdatePlan(ctx, next, stages)
			if err != nil {
				return nil, apiErr(err)
			}
			if err := h.store.SetPlanReturned(ctx, x.ID, false); err != nil {
				return nil, err
			}
			h.sendNotify(x.ProjectID, notify.Message{Event: notify.EventDecisionRaised, Tag: pushTagPlan(x.Code), Title: pushPlanTitle(x.Code, true), Body: x.Title, Group: "kitestring"}, projPath(x.ProjectID, "requirements?plan="+x.Code))
			x, err = h.planChanged(ctx, x.ID)
			out := &planCreatedOut{}
			out.Body.Plan, out.Body.Notices = x, notices
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "agent-get-plan", Method: http.MethodGet, Path: "/api/agent/plans/{ref}", Tags: tag},
		func(ctx context.Context, in *refPath) (*planOut, error) {
			x, err := h.store.GetPlan(ctx, in.Ref)
			return &planOut{Body: x}, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "agent-submit-stage", Method: http.MethodPost, Path: "/api/agent/plans/{ref}/stages/{seq}/submit", Tags: tag, Summary: "交阶段小结，阶段进入待阶段验收"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Seq  int    `path:"seq"`
			Body struct {
				Summary    string `json:"summary"`
				SessionKey string `json:"session_key,omitempty"`
				Blocks     []any  `json:"blocks,omitempty" doc:"表达块（R-97），同证据；不合法的块丢掉并在 block_warnings 里说明"`
			}
		}) (*stageSubmittedOut, error) {
			bs, warns, rejects := blocks.Parse(in.Body.Blocks, h.blockFile(ctx))
			if len(rejects) > 0 {
				return nil, huma.Error400BadRequest(blocks.RejectMessage("阶段小结的表达块", rejects))
			}
			x, err := h.submitStage(ctx, in.Ref, in.Seq, in.Body.Summary, bs)
			if err == nil {
				h.onStageSubmitted(ctx, x, in.Seq, in.Body.SessionKey) // 订阅了 stage 的会话（R-164）
			}
			out := &stageSubmittedOut{}
			out.Body.Plan = x
			out.Body.BlockWarnings = warns
			return out, err
		})
}
