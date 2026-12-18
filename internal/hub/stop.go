package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 停下（R-291，D-1372 / D-1381）：用户在工作台上让会话停在稳妥的点，不强行中止。
// 用于暂时不推进某个项目、额度将尽的时候：会话卡 / 会话详情的「停下」停一个，项目页「全部停下」停这个项目所有没结束的会话。
//
// 两步：
//  1. 停下中（stopped_at）：纸鸢送一条停下提醒（kind = role，标题 store.StopQuestion）。待命的会话马上收到；运行中的在这一轮结束时
//     由 daemon 在 Stop 时拦下结束送达（不论身份）；空闲的在用户下次发消息时收到。身份不再下发给 daemon（Stop hook 不拦）。
//     这期间它自己提的决策的答复、用户直接发给它的话照常送达（为等答复可以挂 ks wait），其他点名消息先排队。
//  2. 已下线（offline_at，复用 R-272）：写完交接（handoff_write），或收到提醒后结束本轮且不再待命时记下。之后点名消息只排队，
//     用户开新会话接任时转过去；受阻的需求由新会话关联后转回进行中（R-269）。
//
// 项目的自动派发设置不动（用户选的）。

type stopOut struct {
	Body struct {
		Stopped []string `json:"stopped" doc:"这次停下的会话键"`
		Message string   `json:"message"`
	}
}

func (h *Hub) registerStopWeb(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "stop-session", Method: http.MethodPost, Path: "/api/sessions/{key}/stop", Tags: []string{"sessions"},
		Summary: "让会话停下（R-291）：送停下提醒，会话写交接后下线；不强行中止"},
		func(ctx context.Context, in *keyPath) (*stopOut, error) {
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			if why := unstoppable(x); why != "" {
				return nil, huma.Error409Conflict(why)
			}
			if err := h.stopSession(ctx, x, true); err != nil {
				return nil, err
			}
			out := &stopOut{}
			out.Body.Stopped, out.Body.Message = []string{x.Key}, h.stopToastFor(ctx, x)
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "stop-project", Method: http.MethodPost, Path: "/api/projects/{id}/stop", Tags: []string{"projects"},
		Summary: "让项目的全部会话停下（R-291）：逐个送停下提醒；不改项目的自动派发设置"},
		func(ctx context.Context, in *idPath) (*stopOut, error) {
			list, err := h.store.StoppableSessions(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			out := &stopOut{}
			out.Body.Stopped = []string{}
			for _, x := range list {
				if unstoppable(x) != "" {
					continue
				}
				if err := h.stopSession(ctx, x, false); err != nil {
					return nil, err
				}
				out.Body.Stopped = append(out.Body.Stopped, x.Key)
			}
			out.Body.Message = fmt.Sprintf("已向 %d 个会话发出停下提醒。", len(out.Body.Stopped))
			return out, nil
		})
}

// unstoppable：会话不能停下的原因；能停时为空。
func unstoppable(x store.Session) string {
	switch {
	case x.State == store.StateEnded:
		return "会话已结束"
	case x.State == store.StateLost:
		return "会话失联，设备重新连接后可停下"
	case x.RetiredAt != nil:
		return "身份已由新会话接任"
	case x.StoppedAt != nil && x.OfflineAt == nil:
		return "会话正在停下"
	case x.OfflineAt != nil:
		return "会话已下线"
	}
	return ""
}

// stopToast：单个停下后网页上的提示（会话名 + 什么时候收到提醒）。
func stopToast(x store.Session) string {
	switch x.AvailabilityAt(time.Now()) {
	case store.AvailStandby:
		return "已发出停下提醒，会话待命中，马上收到。"
	case store.AvailBusy:
		return "已发出停下提醒，会话运行中，本轮结束时收到。"
	}
	return "已记为下线，停下提醒在下次发消息时送达。"
}

func (h *Hub) stopToastFor(ctx context.Context, x store.Session) string {
	if x.AvailabilityAt(time.Now()) == store.AvailOnline && h.sessionQueueReachable(ctx, x, time.Now()) {
		return "已发出停下提醒，已提交唤醒，等待会话开始新一轮。"
	}
	return stopToast(x)
}

// stopIssuer 是谁让会话停下（R-656）：零值为用户在工作台上点「停下」；主调度 / 主助理用 ks session stop 时记发起会话、身份和理由。
type stopIssuer struct {
	Session store.Session // 发起会话；Key 为空表示用户
	Reason  string
	// Inline：停下提醒随命令回执当场给出（会话结束自己时），记为已送达，本轮结束时不再拦下多跑一轮
	Inline bool
}

func (is stopIssuer) byUser() bool { return is.Session.Key == "" }

// who：提醒和团队消息里称呼发起人。
func (is stopIssuer) who() string {
	if is.byUser() {
		return "用户"
	}
	return roles.Name(is.Session.Role) + "「" + brief(is.Session.DisplayName(), 30) + "」"
}

// stopSession 让会话停下：记下停下中、送停下提醒、身份不再下发给 daemon。tellTeam 为真时（单个停下）只告知另一位常驻成员一声。
func (h *Hub) stopSession(ctx context.Context, x store.Session, tellTeam bool) error {
	_, err := h.stopSessionBy(ctx, x, tellTeam, stopIssuer{})
	return err
}

// stopSessionBy 同 stopSession，记下发起人（R-656）；返回送给会话的停下提醒正文（没有变化时为空）。
func (h *Hub) stopSessionBy(ctx context.Context, x store.Session, tellTeam bool, is stopIssuer) (string, error) {
	now := time.Now()
	changed, err := h.store.SetStopped(ctx, x.Key, now)
	if err != nil || !changed {
		return "", err
	}
	h.cancelActiveCompactForSession(ctx, x.Key, "会话已收到停下提醒，停止意图优先，已取消压缩申请")
	h.log.Info("会话被要求停下", "session", x.Key, "by", is.Session.Key, "reason", is.Reason)
	ask := stopAsk(x.Role, x.ProjectName, len(liveAgents(x)))
	if !is.byUser() {
		ask = strings.Replace(ask, fmt.Sprintf("：暂时不再推进项目「%s」（可能是额度将尽或暂缓这个项目），", x.ProjectName), "，", 1)
		lead := is.who() + "让你停下"
		if is.Session.Key == x.Key {
			lead = "你决定停下" // 结束自己
		}
		if is.Reason != "" {
			lead += "（理由：" + is.Reason + "）"
		}
		ask = strings.Replace(ask, "用户让你停下", lead, 1)
	}
	dec := store.Decision{
		Kind: store.KindRole, SessionKey: x.Key, ProjectID: x.ProjectID, Question: store.StopQuestion,
		Answer: ask,
	}
	if !is.byUser() {
		// 主调度 / 主助理发出的停下提醒（R-656）：记下发起会话和身份，通讯页与会话时间线据此写来源
		dec.AssignedBy, dec.FromRole = is.Session.Key, is.Session.Role
	}
	d, err := h.store.CreateDecision(ctx, dec)
	if err != nil {
		return "", err
	}
	if is.Inline {
		_, _ = h.store.MarkDelivered(ctx, d.ID, x.Key, "inline", now)
	}
	// 既没在运行也没待命（本轮已结束、没挂 ks wait）：没有要停在稳妥点的这一轮，直接记为已下线；提醒在用户下次发消息时送达。
	// 若是合格的 Rex Codex 空闲会话（且非 inline 结束自己），不直接标下线，让停下提醒通过原生队列唤醒会话写交接再下线（R-902）。
	offlineNow := false
	if x.AvailabilityAt(now) == store.AvailOnline && (is.Inline || !h.sessionQueueReachable(ctx, x, now)) {
		offlineNow, _ = h.store.SetOffline(ctx, x.Key, &now)
	}
	// R-244 / R-438 统一指令留痕：停下指令写入共用 relay_auths 记录，供通讯页与会话详情统一展示
	dirStatus := store.RelayAuthActive
	if offlineNow {
		dirStatus = store.RelayAuthUsed
	}
	issuerKind, issuerRole, reason := "user", "user", "让会话停下"
	if !is.byUser() {
		issuerKind, issuerRole, reason = "pm", is.Session.Role, is.Reason
	}
	if _, aerr := h.store.CreateRelayAuth(ctx, store.RelayAuth{
		Kind:          store.RelayDirectiveStop,
		ProjectID:     x.ProjectID,
		TargetSession: x.Key,
		IssuerKind:    issuerKind,
		IssuerSession: is.Session.Key,
		IssuerRole:    issuerRole,
		Fresh:         false,
		Reason:        reason,
		DecisionID:    d.ID,
		Status:        dirStatus,
		ExpiresAt:     now.UTC().Add(24 * time.Hour),
	}, now.UTC()); aerr != nil {
		h.log.Warn("记录停下统一指令失败", "session", x.Key, "err", aerr)
	}
	h.pushRoles(ctx, x.DeviceID)
	h.pushKeepOnline(ctx, x.DeviceID)
	h.decisionsChanged(ctx, d)
	h.sessionChanged(x.Key)
	h.broker.publish("comms")
	if tellTeam && roles.Member(x.Role) && x.ProjectID != "" {
		to := h.liveRoleExcept(ctx, x.ProjectID, roles.PM, x.Key)
		if x.Role == roles.PM {
			to = h.liveRoleExcept(ctx, x.ProjectID, roles.Aide, x.Key)
		}
		if to != "" && to == is.Session.Key {
			to = "" // 发起人自己，不用再告知
		}
		if to != "" {
			by := is.who() + "让"
			if is.Session.Key == x.Key {
				by = "" // 结束自己：「主调度 X 停下，……」
			}
			var text string
			if !roles.Unique(x.Role) && is.Session.Key == x.Key {
				text = fmt.Sprintf("%s %s 已主动退场，结束本轮后关闭。这期间不要再向这个会话指派需求。", roles.Display(x.Role), sessionName(x))
			} else {
				text = fmt.Sprintf(by+"%s %s 停下，写完交接后下线。点名给这个会话的消息先排队，用户开新会话（%s）接任时转过去；这期间不要再向这个会话指派需求。", roles.Display(x.Role), sessionName(x), takeoverCmd(x.Role))
			}
			// 记下说的是哪个会话、哪个身份：送达时身份已由别的会话接任的，注明「已由 X 接任」（R-319）
			d, err := h.store.CreateDecision(ctx, store.Decision{Kind: store.KindTell, SessionKey: to, ProjectID: x.ProjectID, Question: quietTellQ, Answer: text, FYI: true,
				AboutKey: x.Key, AboutRole: x.Role})
			if err != nil {
				h.log.Warn("通知停下失败", "err", err)
			} else {
				h.decisionsChanged(ctx, d)
			}
		}
	}
	if offlineNow {
		h.announceStopped(ctx, x)
	}
	return ask, nil
}

// stopAsk：送给会话的停下提醒（第一句是不含工具名的事实，1.3 节）。
func stopAsk(role, project string, agents int) string {
	var b strings.Builder
	if !roles.Member(role) {
		role = "" // 轻接入（R-359）按无身份：停在稳妥处即可，不写交接
	}
	if role == "" {
		b.WriteString("用户让你停下。不开新的工作，把手上这一步做到能停的地方（该提交的提交、该保存的保存），用一两句话说明做到哪，然后结束本轮；不要再运行 ks wait，结束时纸鸢不会拦你。需要用户定的事照常用 decision_raise 提出。")
		return b.String()
	}
	fmt.Fprintf(&b, "用户让你停下：暂时不再推进项目「%s」（可能是额度将尽或暂缓这个项目），请停在稳妥的点，不是强行中止。请按顺序做：", project)
	n := 1
	step := func(f string, a ...any) {
		fmt.Fprintf(&b, "%d）"+f, append([]any{n}, a...)...)
		n++
	}
	step("不开新的工作，不再领新需求；")
	if role == roles.PM {
		if agents > 0 {
			step("先停派新活；你还有 %d 个子任务在运行，等它们交回再往下做（子任务没交完时 handoff_write 会被拒绝）；", agents)
		} else {
			step("先停派新活；")
		}
	}
	step("把手上这一步做到能停的地方：该提交的提交、该保存进度的保存，在需求留言（req_comment）写清做到哪；")
	if !roles.Unique(role) {
		step("你手上进行中的需求改为受阻（req_update_status blocked），原因写「会话已停下，等待主调度重新指派」；")
		step("用一两句话说明已停下，然后结束本轮。不要再运行 ks wait 待命；结束时纸鸢不会拦你。")
		b.WriteString("停下过程中需要用户定的事照常用 decision_raise 提出，可以为等答复挂 ks wait，答复照常送达；结束本轮后记为已下线，名下未完成的需求由主调度重新指派。")
		return b.String()
	}
	step("你手上进行中的需求改为受阻（req_update_status blocked），原因写「会话已停下，等新会话接着做」；")
	step("用 handoff_write 写交接（doing 做到一半的事、agreements 口头约定、caveats 注意事项，几行即可）；没有 handoff_write 工具时用命令 ks handoff --doing … --caveats …；")
	step("用一两句话说明已停下，然后结束本轮。不要再运行 ks wait 待命；结束时纸鸢不会拦你。")
	fmt.Fprintf(&b, "停下过程中需要用户定的事照常用 decision_raise 提出，可以为等答复挂 ks wait，答复照常送达；写完交接或结束本轮后记为已下线，之后点名给你的消息排队，用户开新会话（%s）接任时转过去。", takeoverCmd(role))
	return b.String()
}

// stopDoneHint：已停下的会话又运行 ks wait 时的提示（R-291）。
func stopDoneHint(role string, handed bool) string {
	if !roles.Member(role) {
		role = ""
	}
	if role == "" {
		return "[Kitestring] 你已被要求停下，不要再挂 ks wait：用一两句话说明做到哪，然后结束本轮。\n"
	}
	if !roles.Unique(role) {
		return "[Kitestring] 你已被要求停下，不要再挂 ks wait：把手上进行中的需求在留言写清进展并改为受阻（原因写「会话已停下，等待主调度重新指派」），再用一两句话说明后结束本轮；名下未完成的需求由主调度重新指派。\n"
	}
	if handed {
		return "[Kitestring] 你已被要求停下，交接已写好，不要再挂 ks wait：用一两句话说明后结束本轮。用户回来后会运行 " + takeoverCmd(role) + " 开新会话接任。\n"
	}
	return "[Kitestring] 你已被要求停下，还没写交接：先把进行中的需求改为受阻（原因写「会话已停下，等新会话接着做」），用 handoff_write 写交接，再用一两句话说明后结束本轮；不要再挂 ks wait。用户回来后会运行 " + takeoverCmd(role) + " 开新会话接任。\n"
}

// stoppedPasses：停下中的会话，点名给它的哪些消息照常下发（D-1381）：停下提醒、它自己提的决策的答复、用户直接发给它的话。
// 已下线后只下发停下提醒（还没送达时），其余排队等接任。
func stoppedPasses(x store.Session, d store.Decision) bool {
	if d.Kind == store.KindRole && d.Question == store.StopQuestion {
		return true
	}
	if x.OfflineAt != nil {
		return false
	}
	switch d.Kind {
	case store.KindDecision, "":
		return true
	case store.KindNote:
		return d.RequirementID == "" // 工作台上直接回复会话（R-117），不挂在需求上
	}
	return false
}

// stoppedOffline：停下中的会话写完交接，或收到提醒后结束本轮且不再待命时，记为已下线（D-1381）。
func (h *Hub) stoppedOffline(ctx context.Context, x store.Session) {
	if x.StoppedAt == nil || x.OfflineAt != nil {
		return
	}
	now := time.Now()
	changed, err := h.store.SetOffline(ctx, x.Key, &now)
	if err != nil {
		h.log.Warn("记录停下后下线失败", "err", err, "session", x.Key)
		return
	}
	if !changed {
		return
	}
	h.log.Info("会话停下后下线", "session", x.Key)
	_ = h.store.MarkStopDirectivesDone(ctx, x.Key, now.UTC())
	h.pushDecisions(ctx, x.DeviceID) // 之后只排队：撤下还没送达的其他消息
	h.sessionChanged(x.Key)
	h.broker.publish("sessions", "comms")
	if x.ProjectID != "" && x.Role != roles.PM {
		h.syncPMIdleWait(ctx, x.ProjectID, now)
	}
	h.announceStopped(ctx, x)
}

// trackStopped 按事件判断停下中的会话是否已结束本轮且不再待命：停下提醒已送达、本轮结束（Stop）、没挂 ks wait、没有在运行的子任务。
func (h *Hub) trackStopped(ctx context.Context, next store.Session, ev protocol.Event) {
	if next.StoppedAt == nil || next.OfflineAt != nil || ev.Name != "Stop" || ev.AgentID != "" || next.Parked || len(liveAgents(next)) > 0 {
		return
	}
	if pending, err := h.store.StopNoticePending(ctx, next.Key); err != nil || pending {
		return
	}
	h.stoppedOffline(ctx, next)
}

// announceStopped：有身份的会话停下后下线，只告知本项目其他在线会话（R-319）。
func (h *Hub) announceStopped(ctx context.Context, x store.Session) {
	if !roles.Member(x.Role) {
		return
	}
	var body string
	if roles.Unique(x.Role) {
		body = fmt.Sprintf("%s%s 已停下并下线。点名给这个会话的消息照常排队，用户开新会话（%s）接任时转过去。", roles.Name(x.Role), sessionName(x), takeoverCmd(x.Role))
	} else {
		body = fmt.Sprintf("%s%s 已停下并下线。名下若有进行中需求，由主调度核对并重新指派。", roles.Name(x.Role), sessionName(x))
	}
	h.announcePresence(ctx, x, x.Role, presenceDown, body, nil, nil)
}
