package hub

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 工人池（R-86）：PM 查看本项目的开发会话，把需求交给指定开发，或交给 hub 按规则挑人（auto）。
// 指派复用“交给会话”（assign）：开发待命时立刻被唤醒，在忙就等这一轮结束、挂上 ks wait 时收到。

// Worker 是工人池里的一个会话。
type Worker struct {
	Key               string                 `json:"key"`
	Name              string                 `json:"name" doc:"会话名（R-416）"`
	Note              string                 `json:"note" doc:"会话自报的一句说明（R-416）"`
	Role              string                 `json:"role"`
	Title             string                 `json:"title"`
	Harness           string                 `json:"harness" doc:"所用工具可读名：Claude Code / 启动命令名（如 claude-x）/ Codex 终端 / Codex App / DSH / Antigravity"`
	Tool              string                 `json:"tool"`
	Model             string                 `json:"model" doc:"当前模型"`
	DeviceID          string                 `json:"device_id" doc:"设备 ID"`
	Device            string                 `json:"device" doc:"设备名"`
	DeviceHostname    string                 `json:"device_hostname" doc:"设备主机名"`
	Platform          string                 `json:"platform" doc:"设备系统与架构，如 darwin/arm64、windows/amd64"`
	DeviceVersion     string                 `json:"device_version" doc:"设备上的 ks 版本"`
	DeviceOnline      bool                   `json:"device_online" doc:"设备当前是否在线"`
	Presence          string                 `json:"presence" enum:"standby,working,offline" doc:"standby 待命；working 运行中；offline 空闲（没挂 ks wait）"`
	ContextTokens     int                    `json:"context_tokens"`
	ContextMax        int                    `json:"context_max"`
	Branch            string                 `json:"branch" doc:"当前 Git 分支"`
	Cwd               string                 `json:"cwd" doc:"工作目录"`
	ActiveSubagents   int                    `json:"active_subagents" doc:"运行中的子任务数"`
	WaitingMessages   int                    `json:"waiting_messages" doc:"待送达的团队消息数（不含只告知）"`
	KeepOnlineUntil   *time.Time             `json:"keep_online_until,omitempty" doc:"锁定在线截止时间（未到期时非空，R-421）"`
	RelayExemptUntil  *time.Time             `json:"relay_exempt_until,omitempty" doc:"长任务换班豁免截止时间（未到期时非空，R-437）"`
	RelayExemptReason string                 `json:"relay_exempt_reason,omitempty" doc:"长任务换班豁免理由（R-437）"`
	Open              []store.RequirementRef `json:"open" doc:"手上的需求：待开始、进行中、受阻"`
	LastActiveAt      string                 `json:"last_active_at"`
}

type teamOut struct {
	Body struct {
		ProjectID   string   `json:"project_id"`
		ProjectName string   `json:"project_name"`
		PM          *Worker  `json:"pm"`
		Devs        []Worker `json:"devs" doc:"本项目的 Dev 会话，在线的在前；已结束的不列"`
	}
}

func (h *Hub) toWorker(x store.Session, at time.Time, waiting int) Worker {
	var keepUntil *time.Time
	if x.KeepOnlineActive(at) {
		t := x.KeepOnlineUntil.UTC()
		keepUntil = &t
	}
	var exemptUntil *time.Time
	var exemptReason string
	if x.RelayExemptActive(at) {
		t := x.RelayExemptUntil.UTC()
		exemptUntil = &t
		exemptReason = x.RelayExemptReason
	}
	if sessionOffline(x) {
		waiting = 0
	}
	w := Worker{
		Key:               x.Key,
		Name:              x.Name,
		Note:              x.Note,
		Role:              x.Role,
		Title:             shownTitle(x),
		Harness:           x.Harness(),
		Tool:              x.Tool,
		Model:             x.Model,
		DeviceID:          x.DeviceID,
		Device:            x.DeviceName,
		DeviceHostname:    x.DeviceHostname,
		Platform:          x.DevicePlatform,
		DeviceVersion:     x.DeviceVersion,
		DeviceOnline:      h.deviceOnline(x),
		Presence:          x.Presence(),
		ContextTokens:     x.ContextTokens,
		ContextMax:        x.ContextMax,
		Branch:            x.Branch,
		Cwd:               x.Cwd,
		ActiveSubagents:   activeSubagentCount(x, at),
		WaitingMessages:   waiting,
		KeepOnlineUntil:   keepUntil,
		RelayExemptUntil:  exemptUntil,
		RelayExemptReason: exemptReason,
		Open:              []store.RequirementRef{},
		LastActiveAt:      x.LastActiveAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	if w.Title == "" {
		w.Title = x.LastPrompt
	}
	for _, r := range x.Requirements {
		if r.Status == store.ReqReady || r.Status == store.ReqInProgress || r.Status == store.ReqBlocked {
			w.Open = append(w.Open, r)
		}
	}
	return w
}

var presenceRank = map[string]int{"standby": 0, "working": 1, "offline": 2}

// team 返回会话所在项目的 PM 与开发；开发按 在线待命 → 工作中 → 离线、手上需求少、上下文轻 排序，排在最前的就是 auto 会选的人。
func (h *Hub) team(ctx context.Context, sessionKey string) (store.Session, *Worker, []Worker, error) {
	me, err := h.store.GetSession(ctx, sessionKey)
	if err != nil {
		return me, nil, nil, err
	}
	if me.ProjectID == "" {
		return me, nil, nil, huma.Error400BadRequest("当前会话不属于任何项目")
	}
	list, err := h.store.RoleSessions(ctx, me.ProjectID)
	if err != nil {
		return me, nil, nil, err
	}
	keys := make([]string, 0, len(list))
	for _, x := range list {
		keys = append(keys, x.Key)
	}
	waiting, _ := h.store.WaitingTellCounts(ctx, keys)
	at := time.Now()
	var pm *Worker
	devs := []Worker{}
	for _, x := range list {
		if x.RetiredAt != nil {
			continue
		}
		switch {
		case x.Role == roles.PM && pm == nil:
			w := h.toWorker(x, at, waiting[x.Key])
			pm = &w
		case x.Role == roles.Dev && x.State != store.StateEnded:
			devs = append(devs, h.toWorker(x, at, waiting[x.Key]))
		}
	}
	sort.SliceStable(devs, func(i, j int) bool {
		a, b := devs[i], devs[j]
		if presenceRank[a.Presence] != presenceRank[b.Presence] {
			return presenceRank[a.Presence] < presenceRank[b.Presence]
		}
		if len(a.Open) != len(b.Open) {
			return len(a.Open) < len(b.Open)
		}
		return a.ContextTokens < b.ContextTokens
	})
	return me, pm, devs, nil
}

func (h *Hub) registerAgentTeam(api huma.API) {
	h.registerAgentRoster(api)
	tag := []string{"agent"}
	huma.Register(api, huma.Operation{OperationID: "agent-team", Method: http.MethodGet, Path: "/api/agent/team", Tags: tag, Summary: "工人池：本项目的 PM 与 Dev 会话（R-86）"},
		func(ctx context.Context, in *struct {
			SessionKey string `query:"session_key" required:"true"`
		}) (*teamOut, error) {
			me, pm, devs, err := h.team(ctx, in.SessionKey)
			if err != nil {
				return nil, apiErr(err)
			}
			out := &teamOut{}
			out.Body.ProjectID, out.Body.ProjectName, out.Body.PM, out.Body.Devs = me.ProjectID, me.ProjectName, pm, devs
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-assign", Method: http.MethodPost, Path: "/api/agent/requirements/{ref}/assign", Tags: tag, Summary: "PM 把需求交给开发（R-86）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				SessionKey string `json:"session_key" minLength:"1" doc:"调用者（必须是本项目的 PM）"`
				To         string `json:"to" minLength:"1" doc:"Dev 会话键；auto 表示由 hub 挑：待命优先，其次手上需求少、上下文轻"`
				Comment    string `json:"comment,omitempty" doc:"交代给开发的话，例如为什么交给它、和哪条需求相关"`
				Reason     string `json:"reason,omitempty" doc:"派的是草稿时必填：放行理由（指派会顺带把草稿放行为待开始，R-166）"`
			}
		}) (*assignOut, error) {
			return h.pmAssign(ctx, in.Ref, in.Body.SessionKey, in.Body.To, in.Body.Comment, in.Body.Reason)
		})
}

type assignOut struct {
	Body struct {
		Assigned bool   `json:"assigned"`
		To       string `json:"to,omitempty" doc:"接手的 Dev 会话键"`
		Title    string `json:"title,omitempty" doc:"接手的 Dev 会话标题"`
		Presence string `json:"presence,omitempty"`
		Message  string `json:"message"`
	}
}

// pmAssign：PM 指派。只有本项目的 PM 能派；只能指派给本项目、未结束的开发会话。
func (h *Hub) pmAssign(ctx context.Context, ref, caller, to, comment, reason string) (*assignOut, error) {
	me, _, devs, err := h.team(ctx, caller)
	if err != nil {
		return nil, apiErr(err)
	}
	if me.Role != roles.PM {
		return nil, huma.Error403Forbidden("只有 PM 能指派；当前会话不是本项目的 PM（用 ks role pm 接管）")
	}
	r, err := h.store.GetRequirement(ctx, ref)
	if err != nil {
		return nil, apiErr(err)
	}
	if r.ProjectID != me.ProjectID {
		return nil, huma.Error400BadRequest(fmt.Sprintf("%s 不属于本项目", r.Code))
	}
	if r.Status == store.ReqDone || r.Status == store.ReqShelved {
		return nil, huma.Error400BadRequest(fmt.Sprintf("%s 已完成或已搁置，不能派", r.Code))
	}
	// 派草稿 = 顺带放行（R-166）：同样受项目开关管、同样要理由，记一条放行
	draft := r.Status == store.ReqDraft
	if draft {
		if _, err := h.releaseCheck(ctx, r, me.Key, reason); err != nil {
			return nil, err
		}
	}
	out := &assignOut{}
	var w *Worker
	if to == "auto" {
		if len(devs) > 0 && devs[0].Presence != "offline" {
			w = &devs[0]
		}
		if w == nil {
			// 不再自动提醒用户开 Dev 会话（R-169）：默认交给一次性子任务，确实要并行再 dev_recommend
			out.Body.Message = fmt.Sprintf("没有在线的开发会话，%s 未指派。默认交给后台一次性子任务做；确实适合并行、需要多轮沟通时，再用 dev_recommend 推荐开 Dev 会话，由用户限时批准。", r.Code)
			return out, nil
		}
	} else {
		for i := range devs {
			if devs[i].Key == to {
				w = &devs[i]
			}
		}
		if w == nil {
			return nil, huma.Error400BadRequest("找不到这个 Dev 会话：只能指派给本项目、未结束、身份为 Dev 的会话（用 team 查看）")
		}
	}
	if draft {
		if r, err = h.release(ctx, r, me, reason); err != nil {
			return nil, err
		}
	}
	if _, err := h.assign(ctx, r.ID, w.Key, comment, me.Key); err != nil {
		return nil, err
	}
	out.Body.Assigned, out.Body.To, out.Body.Title, out.Body.Presence = true, w.Key, w.Title, w.Presence
	switch w.Presence {
	case "standby":
		out.Body.Message = fmt.Sprintf("%s 已指派给 %s，会话正在待命，马上开始处理。", r.Code, w.Key)
	case "working":
		out.Body.Message = fmt.Sprintf("%s 已指派给 %s，会话正在运行，这一轮结束挂上 ks wait 时收到。", r.Code, w.Key)
	default:
		out.Body.Message = fmt.Sprintf("%s 已指派给 %s，但会话已失联，用户下次和这个会话对话时才会收到。", r.Code, w.Key)
	}
	return out, nil
}
