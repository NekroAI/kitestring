package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 挂 ks wait 前的自查（R-117）：会话名下有没有用户在面板上能推进的事——它提的未答决策、
// 关联的待验收需求、它负责的计划里待批准的计划或待验收的阶段。一件都没有时，用户在面板上看不到它在等什么，
// ks wait 先输出提示再照常等待（不拒绝：PM / 开发常驻待命本身是正常的）。
// 最后一条回复像在问用户时提示加重：要问的事先用 decision_raise 发上去；只是待命时只轻轻提一句。
// 关键词判断（store.AskTail）只用在这里提醒会话本身，不给用户看（R-239）：「待处理」和「等你」只认明确记录。

type waitCheck struct {
	Pending int      `json:"pending" doc:"名下等用户处理的事项件数"`
	Items   []string `json:"items" doc:"这些事项，如「D-12 待你答复」「R-3 待验收」"`
	Asking  bool     `json:"asking" doc:"最后一条回复看起来在问用户"`
	Ask     string   `json:"ask,omitempty" doc:"判断依据：最后一条回复的最后一段"`
	Hint    string   `json:"hint,omitempty" doc:"要输出给 Agent 的提示；有待处理事项时为空"`
	Replay  string   `json:"replay,omitempty" doc:"紧接着重挂等待时，上一次等待送来、对应需求还没开始处理的内容（R-278），ks wait 开头输出"`
	Retired bool     `json:"retired,omitempty" doc:"会话已被接任（R-224、R-229），或已空等下线（R-272）：ks wait 输出 hint 后直接返回，不再等待"`
	// 空等下线（R-272、R-436）与按工具单次待命时长（R-419）
	MaxWait         string `json:"max_wait,omitempty" doc:"按当前会话工具的全局设置算出的本次 ks wait 单次待命时长（R-419）"`
	IdleLeft        string `json:"idle_left,omitempty" doc:"离空等下线还剩多久：ks wait 最多等这么久，醒来时正好到点"`
	Offline         bool   `json:"offline,omitempty" doc:"空等累计到了配置的时长：已记为下线，hint 是下线指示，不再等待"`
	KeepOnlineUntil string `json:"keep_online_until,omitempty" doc:"会话锁定在线的截止时间（RFC3339），未锁定或已过期为空（R-421）"`
}

// pendingFor 列出会话 key 名下等用户处理的事项。
func (h *Hub) pendingFor(ctx context.Context, key string) ([]string, error) {
	var items []string
	decs, err := h.store.ListDecisions(ctx, []string{store.DecPending}, -1)
	if err != nil {
		return nil, err
	}
	for _, d := range decs {
		if d.SessionKey == key || d.OriginSession == key {
			items = append(items, d.Code+" 待你答复")
		}
	}
	reqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqReview})
	if err != nil {
		return nil, err
	}
	for _, r := range reqs {
		if slices.Contains(r.Sessions, key) {
			items = append(items, r.Code+" 待验收")
		}
	}
	plans, err := h.store.ListPlans(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, x := range plans {
		if x.OwnerSession != key {
			continue
		}
		if x.Status == store.PlanDraft && x.CreatedBy == "agent" {
			items = append(items, x.Code+" 待批准")
		}
		for _, st := range x.Stages {
			if st.Status == store.StageReview {
				items = append(items, fmt.Sprintf("%s 阶段 %d 待验收", x.Code, st.Seq))
			}
		}
	}
	return items, nil
}

// checkWait 算出 ks wait 开始时要不要提示、提示什么。text 是 daemon 从对话记录里读到的最新一段回复（可能为空），
// 为空时用 Hub 存的上一轮最后回复。
// afterTimeout 为真时是 ks wait 超时醒来后的复查（R-272）：常驻会话空等累计到点就记为下线，返回写交接下线的指示。
func (h *Hub) checkWait(ctx context.Context, key, text string, afterTimeout bool) (waitCheck, error) {
	x, err := h.store.GetSession(ctx, key)
	if err != nil {
		return waitCheck{}, apiErr(err)
	}
	maxWait := h.waitMaxFor(ctx, x.Tool)
	if x.StoppedAt != nil {
		// 停下（R-291）：停下提醒还没送达时照常挂起，马上收到提醒；停下中为等答复也可以挂；已下线后不再等待
		pending, _ := h.store.StopNoticePending(ctx, key)
		if x.OfflineAt != nil && !pending {
			hint := stopDoneHint(x.Role, h.handedOff(ctx, x))
			if isManagedSession(x) {
				if !x.KillAfterStop {
					_ = h.store.SetKillAfterStop(ctx, x.Key, true, false, false)
				}
				hint += "结束本轮后将由后台服务自动关闭本会话，不要再运行 ks wait。\n"
			}
			return waitCheck{Items: []string{}, Retired: true, Offline: true, Hint: hint}, nil
		}
		return waitCheck{Items: []string{}, MaxWait: maxWait.String()}, nil
	}
	if x.OfflineAt != nil {
		hint := offlineDoneHint(x.Role, h.handedOff(ctx, x))
		if isManagedSession(x) {
			if !x.KillAfterStop {
				_ = h.store.SetKillAfterStop(ctx, x.Key, true, false, false)
			}
			hint += "结束本轮后将由后台服务自动关闭本会话，不要再运行 ks wait。\n"
		}
		return waitCheck{Items: []string{}, Retired: true, Offline: true, Hint: hint}, nil
	}
	if x.RetiredAt != nil {
		return waitCheck{Items: []string{}, Retired: true, Hint: "[Kitestring] 你已交出身份（已由新会话接任），不要再挂 ks wait：用一两句话收尾后结束本轮。纸鸢不会再唤醒你。\n"}, nil
	}
	now := time.Now()
	locked := x.KeepOnlineActive(now)
	keepOnlineUntil := ""
	if locked {
		keepOnlineUntil = x.KeepOnlineUntil.UTC().Format(time.RFC3339)
	}
	idle, limit, idleOK := h.idleState(ctx, x, now)
	if !idleOK && x.IdleWaitSince != nil && (h.pmHasDelegatedInProgress(ctx, x) || !h.idleOfflineEnabled(ctx, x.ProjectID)) {
		_ = h.store.ResetIdleWait(ctx, x.Key, time.Time{})
	}
	if afterTimeout {
		if idleOK && idle+idleSlack >= limit {
			h.goOffline(ctx, x, idle, now)
			hint := offlineHint(x.Role, idle)
			if isManagedSession(x) {
				hint += "结束本轮后将由后台服务自动关闭本会话，不要再运行 ks wait。\n"
			}
			return waitCheck{Items: []string{}, Retired: true, Offline: true, Hint: hint}, nil
		}
		return waitCheck{Items: []string{}, MaxWait: maxWait.String(), KeepOnlineUntil: keepOnlineUntil}, nil
	}
	items, err := h.pendingFor(ctx, key)
	if err != nil {
		return waitCheck{}, err
	}
	out := waitCheck{Pending: len(items), Items: items, MaxWait: maxWait.String(), Replay: h.waitReplay(ctx, key, now), KeepOnlineUntil: keepOnlineUntil}
	if idleOK {
		out.IdleLeft = max(limit-idle, time.Minute).Round(time.Second).String()
	}
	if out.Items == nil {
		out.Items = []string{}
	}
	if strings.TrimSpace(text) != "" {
		out.Ask = store.AskTail(text)
	} else {
		out.Ask = x.ReplyAsk
	}
	out.Asking = out.Ask != ""
	if out.Pending > 0 {
		return out, nil
	}
	// 默认不输出「名下没有等用户处理的事项…」等无意义样板提示（R-435），
	// 仅在最后回复像在问用户时保留防漏提决策的告警行。
	if out.Asking {
		out.Hint = "[Kitestring] 注意：你最后的回复像是在问用户，但面板上没有你提的待答决策、待验收需求或待批准的计划 / 待验收的阶段——用户在面板上看不到你在等什么。" +
			"要问用户的事，先用 decision_raise（命令行 ks decision raise）发上去，用户在面板上一答就会唤醒你；对话里的问句不会出现在用户的「待处理」里，用户看不到。本次照常等待。\n"
	}
	return out, nil
}

func (h *Hub) registerAgentWaitCheck(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-wait-check", Method: http.MethodPost, Path: "/api/agent/sessions/{key}/wait-check", Tags: []string{"agent"},
		Summary: "ks wait 开始时自查：名下有没有用户能在面板上推进的事项，没有时返回提示（R-117）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Text         string `json:"text,omitempty" doc:"对话记录里最新的一段回复；不传时用上一轮结束时的最后回复"`
				AfterTimeout bool   `json:"after_timeout,omitempty" doc:"ks wait 超时醒来后的复查（R-272）：常驻会话空等累计到点时记为下线、返回写交接下线的指示"`
				WaitOn       string `json:"wait_on,omitempty" doc:"本次 ks wait --on 指定的值；含 hook:<来源>[:<关联号>] 时校验本空间内是否存在已批准的接收地址（R-507）"`
			}
		}) (*struct{ Body waitCheck }, error) {
			if err := h.validateWaitOnHooks(ctx, in.Key, in.Body.WaitOn); err != nil {
				return nil, err
			}
			c, err := h.checkWait(ctx, in.Key, in.Body.Text, in.Body.AfterTimeout)
			if err != nil {
				return nil, err
			}
			return &struct{ Body waitCheck }{Body: c}, nil
		})
}

// validateWaitOnHooks 校验 ks wait --on hook:<来源>[:<关联号>]：只能等待本空间内已批准（未撤销）的接收地址（R-507 §4）。
func (h *Hub) validateWaitOnHooks(ctx context.Context, sessionKey, waitOn string) error {
	targets := protocol.ParseHookWaitItems(waitOn)
	if len(targets) == 0 {
		return nil
	}
	x, err := h.store.GetSession(ctx, sessionKey)
	if err != nil {
		return apiErr(err)
	}
	if x.ProjectID == "" {
		return huma.Error400BadRequest("当前会话未归属项目，无法等待外部事件")
	}
	peers, err := h.store.SpacePeerProjectIDs(ctx, x.ProjectID)
	if err != nil || len(peers) == 0 {
		peers = []string{x.ProjectID}
	}
	hooks, err := h.store.ListHooks(ctx, peers)
	if err != nil {
		return apiErr(err)
	}
	for _, t := range targets {
		found := false
		for _, hk := range hooks {
			if hk.Slug != t.Source {
				continue
			}
			if hk.State == store.HookStateOn || hk.State == store.HookStateOff {
				found = true
				break
			}
			if hk.State == store.HookStatePending {
				return huma.Error403Forbidden(fmt.Sprintf("接收地址「%s」（%s）尚未批准，不能等待其事件", hk.Name, t.Source))
			}
		}
		if !found {
			return huma.Error404NotFound(fmt.Sprintf("本空间内找不到已批准的接收地址 %q（只能等待本空间内已批准的接收地址）", t.Source))
		}
	}
	return nil
}

// registerSessionReply：在会话面板上直接给会话发一句话（R-117、R-239）。用留言的送达通道（kind = note，不关联需求）：
// 挂着 ks wait 时立刻唤醒，否则在它这一轮结束 / 你下次给它发消息时送达。只是留言，不算待办、不进「待处理」。
// R-273：返回这句话的 ID 和送达状态（woke 已唤醒 / queued 排到下一轮 / offline 已下线，附接任命令），之后在按轮的时间线里查。
func (h *Hub) registerSessionReply(api huma.API) {
	h.registerSessionTurns(api)
	huma.Register(api, huma.Operation{OperationID: "reply-session", Method: http.MethodPost, Path: "/api/sessions/{key}/reply", Tags: []string{"sessions"},
		Summary: "给会话发一句话（支持幂等请求标识与引用预览，按服务端能力校验，返回真实送达状态）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Comment         string          `json:"comment,omitempty"`
				Files           []string        `json:"files,omitempty"`
				ClientRequestID string          `json:"client_request_id,omitempty"`
				Quote           *store.QuoteRef `json:"quote,omitempty"`
			}
		}) (*replyOut, error) {
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			// 写入时再次按服务端事实校验目标会话状态：已结束或已交接实例拒绝接收，绝不静默改投同名实例（R-905 §5）
			if x.State == store.StateEnded {
				return nil, huma.Error409Conflict(wsCapEndedReason)
			}
			if x.RetiredAt != nil {
				return nil, huma.Error409Conflict(wsCapRetiredReason)
			}
			clientReqID := strings.TrimSpace(in.Body.ClientRequestID)
			if clientReqID != "" {
				if existing, ok, err := h.store.GetDecisionByClientReq(ctx, x.Key, clientReqID); err == nil && ok {
					dl := h.webDeliveryFor(ctx, decisionToAct(existing), x, false, false)
					out := &replyOut{}
					out.Body.ID, out.Body.Code, out.Body.Delivery = existing.ID, existing.Code, *dl
					return out, nil
				}
			}
			files, err := h.store.VerifyUserFiles(ctx, in.Body.Files)
			if err != nil {
				if errors.Is(err, store.ErrFileForbidden) {
					return nil, huma.Error403Forbidden(err.Error())
				}
				return nil, apiErr(err)
			}
			comment := strings.TrimSpace(in.Body.Comment)
			if comment == "" && len(files) == 0 {
				return nil, huma.Error400BadRequest("请写下回复或附上图片")
			}
			quote := sanitizeQuote(in.Body.Quote)
			d, err := h.store.CreateDecision(ctx, store.Decision{
				Kind: store.KindNote, SessionKey: x.Key, ProjectID: x.ProjectID,
				Question: store.WebReplyQuestion, Answer: comment, AnswerFiles: files,
				ClientReqID: clientReqID, Version: 1, Quote: quote, DeliveryStage: "saved",
			})
			if err != nil {
				return nil, apiErr(err)
			}
			if err := h.store.ClearReplyAsk(ctx, x.Key); err != nil {
				return nil, err
			}
			// 托管 agy ACP 同步送入宿主（或压缩期间交由 daemon 持久暂缓队列）前先原子锁定为 dispatched，
			// 必须在 decisionsChanged 下发 MsgDecisions 之前锁定，避免同轮 hook 抢先读取或网页误撤回；
			// 若会话正挂着未过期 ks wait，则交给 ks wait 经安全领取路径投递，避免重复送达或卡死（R-904 / R-905 §5）。
			promptText := formatQuotedPrompt(comment, quote)
			forwardManaged := false
			if isManagedSession(x) && x.Tool == protocol.ToolAgy {
				devOnline, _ := h.deviceConnState(x.DeviceID)
				nowUTC := time.Now().UTC()
				if devOnline && x.OfflineAt == nil && x.StoppedAt == nil && !(x.Parked && !x.WaitExpired(nowUTC)) {
					if locked, _ := h.store.MarkDecisionDispatchedForDevice(ctx, d.ID, x.Key, x.DeviceID, nowUTC); locked {
						forwardManaged = true
						if refreshed, gerr := h.store.GetDecision(ctx, d.ID); gerr == nil {
							d = refreshed
						}
					}
				}
			}
			h.decisionsChanged(ctx, d)
			if forwardManaged {
				h.forwardPromptToManagedSession(x, d, promptText, files)
			}
			if refreshed, gerr := h.store.GetDecision(ctx, d.ID); gerr == nil {
				d = refreshed
			}
			dl := h.webDeliveryFor(ctx, decisionToAct(d), x, false, false)
			h.sessionChanged(x.Key)
			h.broker.publishSessionMsg(SessionMsgPush{SessionKey: x.Key, Kind: "sync"})
			out := &replyOut{}
			out.Body.ID, out.Body.Code, out.Body.Delivery = d.ID, d.Code, *dl
			return out, nil
		})
}
