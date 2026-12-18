package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 主调度、主助理直接结束本项目的会话（R-656，ks session stop / MCP session_stop）：
//   - 只有本项目的主调度、主助理能用，不能跨项目；
//   - 纸鸢开的托管会话（agy acp / codex exec）：待命或空闲时由后台服务直接关掉托管进程，不唤醒会话、不再调用模型；
//     正在运行时默认走停下提醒，停在稳妥的点后由后台服务结束（复用 R-592「收尾后结束」）；force 立即中止；
//   - 终端里开的会话：和工作台「停下」同一套（R-291），force 不起作用；
//   - 结束后纸鸢按当前配置开不起来的会话（该设备这种工具没开自动开会话、项目禁止自动开会话……）必须带 confirm；
//   - 结束自己：停下提醒随回执当场给出、记为已送达，本轮结束时 Stop 不再拦下；身份不再下发，不再要求挂 ks wait；
//   - 谁、何时、理由记进指令记录（RA-x，通讯页与会话详情）和会话时间线。

const sessionStopReasonMax = 200

type agentStopIn struct {
	Body struct {
		SessionKey string `json:"session_key" doc:"调用方会话键（结束其他会话须为本项目的主调度或主助理；自退场任意角色均可）"`
		Target     string `json:"target,omitempty" doc:"要结束的会话：会话名或会话键（tool:id）；传 \"self\" 或配合 self=true 时结束调用方自身"`
		Self       bool   `json:"self,omitempty" doc:"结束当前调用会话自身（开发等所有角色均可用于自退场，可不填 target）"`
		Reason     string `json:"reason,omitempty" doc:"理由（200 字以内），记进会话时间线和指令记录"`
		Force      bool   `json:"force,omitempty" doc:"托管会话正在运行时立即中止（默认先送停下提醒，停在稳妥的点后结束）；对终端会话不起作用"`
		Confirm    bool   `json:"confirm,omitempty" doc:"确认结束纸鸢无法重新开启的会话（如 Claude Code 会话）"`
	}
}

type agentStopOut struct {
	Body struct {
		Result     string `json:"result" enum:"ended,stopping,offline" doc:"ended 已结束；stopping 已发出停下提醒，停在稳妥的点后下线或结束；offline 已记为下线"`
		SessionKey string `json:"session_key"`
		Code       string `json:"code,omitempty" doc:"指令记录编号（RA-x）"`
		Message    string `json:"message"`
		Notice     string `json:"notice,omitempty" doc:"结束自己时当场给出的停下提醒正文"`
	}
}

// isManagedSession：纸鸢开的托管会话（agy acp / codex exec，R-639）。
// Rex 终端里开的会话计入自动开启并发，但是原生终端会话，不按托管进程停止本轮、强杀或回收；运行方式为空的旧记录按已知旧路径（acp / exec）处理。
func isManagedSession(x store.Session) bool {
	return x.AutoStarted && protocol.IsManagedLaunch(x.Tool, x.LaunchMode)
}

// reopenBlocker：按当前配置，纸鸢能否重新开启和 x 同样的会话；不能时返回原因（不看设备在线与额度，只看配置）。
func (h *Hub) reopenBlocker(ctx context.Context, x store.Session) string {
	switch x.Tool {
	case protocol.ToolAgy, protocol.ToolCodex, protocol.ToolClaude:
	default:
		return toolDisplayName(x.Tool) + " 会话只能在终端手动开启"
	}
	if x.ProjectID != "" {
		if p, err := h.store.GetProject(ctx, x.ProjectID); err == nil && p.DisableAutoStart {
			return "项目「" + p.Name + "」禁止自动开启会话"
		}
	}
	if x.DeviceID == "" {
		return "没有会话所在设备的记录"
	}
	dev, err := h.store.GetDevice(ctx, x.DeviceID)
	if err != nil {
		return "没有会话所在设备的记录"
	}
	if dev.Revoked {
		return "设备「" + dev.Name + "」已移除"
	}
	if !protocol.EffectiveToolAutoEnabled(x.Tool, dev.ToolConfig) {
		return "设备「" + dev.Name + "」未开启 " + toolDisplayName(x.Tool) + " 自动开启"
	}
	if protocol.EffectiveLaunchMode(x.Tool, dev.ToolConfig) == protocol.LaunchRex {
		if ok, reason := h.checkDeviceToolReady(dev, x.Tool, false, ""); !ok {
			return reason
		}
	}
	return ""
}

// resolveStopTarget 按会话键或会话名在调用方项目里找要结束的会话。
func (h *Hub) resolveStopTarget(ctx context.Context, me store.Session, ref string) (store.Session, error) {
	if x, err := h.store.GetSession(ctx, ref); err == nil {
		ok := x.ProjectID == me.ProjectID
		if !ok && x.ProjectID == "" {
			ok, _ = h.store.SessionBelongsToProject(ctx, x, me.ProjectID)
		}
		if !ok {
			// 别的项目的会话在处理本项目进行中的需求（R-679）：需求所在项目的主调度、主助理也能结束、暂停提醒
			if rs, err := h.store.ActiveReqsOfSessions(ctx, me.ProjectID, []string{x.Key}); err == nil && len(rs) > 0 {
				return x, nil
			}
		}
		if !ok {
			if x.ProjectID != "" {
				return x, huma.Error403Forbidden(fmt.Sprintf("%s属于项目「%s」，不能结束其他项目的会话", sessionName(x), h.projectName(ctx, x.ProjectID)))
			}
			return x, huma.Error403Forbidden(sessionName(x) + "不属于本项目，不能结束")
		}
		return x, nil
	}
	switch named := h.byName(ctx, me.ProjectID, ref, ""); len(named) {
	case 0:
		return store.Session{}, huma.Error404NotFound("本项目没有叫「" + ref + "」的未结束会话；填会话名或会话键（tool:id），用 ks team sessions 看本项目的会话")
	case 1:
		return named[0], nil
	default:
		var keys []string
		for _, x := range named {
			keys = append(keys, x.Key)
		}
		return store.Session{}, huma.Error409Conflict(fmt.Sprintf("本项目有 %d 个会话叫「%s」（%s），改用会话键", len(named), ref, strings.Join(keys, "、")))
	}
}

func (h *Hub) registerSessionStopAgent(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "agent-stop-session",
		Method:      http.MethodPost,
		Path:        "/api/agent/sessions/stop",
		Tags:        []string{"agent"},
		Summary:     "结束会话（R-656 / R-687）：主调度 / 主助理可结束本项目任意会话，任意角色可通过 self=true 或 target=\"self\" 结束自己",
	}, h.handleAgentStopSession)
}

// inProgressReqsOfSession 返回会话名下当前仍处于进行中（in_progress）的需求编号列表。
func (h *Hub) inProgressReqsOfSession(ctx context.Context, x store.Session) []string {
	reqs, err := h.store.ActiveReqsOfSessions(ctx, x.ProjectID, []string{x.Key})
	if err != nil {
		return nil
	}
	var codes []string
	for _, r := range reqs {
		if r.Status == store.ReqInProgress && r.Code != "" {
			codes = append(codes, r.Code)
		}
	}
	return codes
}

// matchesSelfTarget 判断目标引用 ref 是否明确指代调用方自身（"self"、会话键、会话名或同项目唯一显示名）。
func (h *Hub) matchesSelfTarget(ctx context.Context, me store.Session, ref string) bool {
	if strings.EqualFold(ref, "self") || ref == me.Key {
		return true
	}
	if me.Name != "" && strings.EqualFold(ref, me.Name) {
		return true
	}
	if me.ProjectID != "" {
		if named := h.byName(ctx, me.ProjectID, ref, ""); len(named) == 1 && named[0].Key == me.Key {
			return true
		}
	}
	return false
}

func (h *Hub) handleAgentStopSession(ctx context.Context, in *agentStopIn) (*agentStopOut, error) {
	b := in.Body
	callerKey := strings.TrimSpace(b.SessionKey)
	if callerKey == "" {
		return nil, huma.Error403Forbidden("认不出调用的会话：只有项目的主调度或主助理可以结束会话，在主调度或主助理的会话里运行；你本人在工作台的会话卡上停下或结束会话")
	}
	me, err := h.store.GetSession(ctx, callerKey)
	if err != nil {
		return nil, huma.Error403Forbidden("认不出调用的会话 " + callerKey + "：只有项目的主调度或主助理可以结束会话")
	}
	if dev, ok := deviceFrom(ctx); ok && dev.ID != me.DeviceID {
		return nil, huma.Error403Forbidden("调用的会话 " + callerKey + " 不在这台设备上，不能代它结束会话")
	}
	reason := strings.TrimSpace(b.Reason)
	if n := utf8.RuneCountInString(reason); n > sessionStopReasonMax {
		return nil, huma.Error400BadRequest(fmt.Sprintf("理由 %d 字，超过 %d 字上限，精简后重试", n, sessionStopReasonMax))
	}
	ref := strings.TrimSpace(b.Target)
	var x store.Session
	var self bool
	if b.Self {
		if ref != "" && !h.matchesSelfTarget(ctx, me, ref) {
			return nil, huma.Error400BadRequest("--self 只能结束当前会话自身，不能同时指定其他目标会话")
		}
		x, self = me, true
	} else if ref == "" {
		return nil, huma.Error400BadRequest("缺少要结束的会话：填会话名或会话键（tool:id），或加 --self 结束当前会话")
	} else if h.matchesSelfTarget(ctx, me, ref) {
		x, self = me, true
	} else {
		if me.Role != roles.PM && me.Role != roles.Aide {
			return nil, huma.Error403Forbidden(fmt.Sprintf("只有项目的主调度或主助理可以结束会话，当前会话的身份是%s；如需结束当前会话请加 --self，结束其他会话请告诉主调度", roleOrNone(me.Role)))
		}
		if me.RetiredAt != nil {
			return nil, huma.Error403Forbidden("你的身份已由新会话接任，不能再结束会话")
		}
		if me.ProjectID == "" {
			return nil, huma.Error403Forbidden("调用会话未归属项目，不能结束会话")
		}
		x, err = h.resolveStopTarget(ctx, me, ref)
		if err != nil {
			return nil, err
		}
		self = x.Key == me.Key
	}
	name := "「" + brief(x.DisplayName(), 30) + "」"
	switch {
	case x.State == store.StateEnded:
		return nil, huma.Error409Conflict(name + "已结束")
	case x.Background:
		return nil, huma.Error409Conflict(name + "是后台任务，随所属会话结束")
	}
	if self && isManagedSession(x) && x.Role == roles.Dev {
		if codes := h.inProgressReqsOfSession(ctx, x); len(codes) > 0 && !h.handedOff(ctx, x) {
			return nil, huma.Error409Conflict(fmt.Sprintf("当前仍有进行中需求（%s）未交接，不能直接自退场：请先用 handoff_write（或 ks handoff）写清交接，或将需求设为受阻（req_update_status blocked）/ 提交验收后再执行 ks session stop --self", strings.Join(codes, "、")))
		}
	}
	if why := h.reopenBlocker(ctx, x); why != "" && !b.Confirm {
		return nil, huma.Error409Conflict(fmt.Sprintf("%s结束后纸鸢无法重新开启（%s），需要确认：确认要结束时加 --confirm（MCP 填 confirm = true）重试", name, why))
	}
	is := stopIssuer{Session: me, Reason: reason, Inline: self}
	if isManagedSession(x) {
		return h.stopManagedByAgent(ctx, x, is, b.Force)
	}
	if why := unstoppable(x); why != "" {
		return nil, huma.Error409Conflict(name + "：" + why)
	}
	ask, err := h.stopSessionBy(ctx, x, true, is)
	if err != nil {
		return nil, err
	}
	out := &agentStopOut{}
	out.Body.SessionKey = x.Key
	out.Body.Code = h.latestStopCode(ctx, x.Key)
	cur, _ := h.store.GetSession(ctx, x.Key)
	if cur.OfflineAt != nil {
		out.Body.Result = "offline"
		out.Body.Message = name + "空闲，已记为下线，停下提醒在下次发消息时送达。"
	} else {
		out.Body.Result = "stopping"
		out.Body.Message = name + "：" + h.stopToastFor(ctx, x)
	}
	if b.Force {
		out.Body.Message += "终端里开的会话只能送停下提醒，--force 对它不起作用。"
	}
	if self {
		out.Body.Notice = ask
		out.Body.Message = "已记下你停下（" + out.Body.Code + "），身份不再要求待命，结束本轮时纸鸢不会拦你。按下面的停下提醒做完后结束本轮，不要再运行 ks wait。"
	}
	return out, nil
}

// stopManagedByAgent 结束纸鸢开的托管会话：待命或空闲直接结束；运行中默认送停下提醒、停在稳妥的点后结束，force 立即中止。
func (h *Hub) stopManagedByAgent(ctx context.Context, x store.Session, is stopIssuer, force bool) (*agentStopOut, error) {
	name := "「" + brief(x.DisplayName(), 30) + "」"
	h.mu.Lock()
	c := h.conns[x.DeviceID]
	h.mu.Unlock()
	if x.State == store.StateLost || c == nil {
		return nil, huma.Error409Conflict(name + "所在设备离线，无法结束；设备重新连接后再试")
	}
	if !c.supportsManagedEnd() {
		return nil, huma.Error409Conflict(name + "所在设备的后台服务版本较旧，更新后可结束纸鸢开启的会话")
	}
	out := &agentStopOut{}
	out.Body.SessionKey = x.Key
	now := time.Now()
	if (x.AvailabilityAt(now) == store.AvailBusy || is.Inline) && !force {
		if err := h.store.SetKillAfterStop(ctx, x.Key, true, false, false); err != nil {
			return nil, apiErr(err)
		}
		if x.StoppedAt == nil {
			ask, err := h.stopSessionBy(ctx, x, true, is)
			if err != nil {
				_ = h.store.SetKillAfterStop(ctx, x.Key, false, false, false)
				return nil, err
			}
			if is.Inline {
				out.Body.Notice = ask
			}
		} else {
			h.pushRoles(ctx, x.DeviceID)
			h.sessionChanged(x.Key)
			h.broker.publish("sessions")
		}
		out.Body.Result = "stopping"
		out.Body.Code = h.latestStopCode(ctx, x.Key)
		out.Body.Message = name + "正在运行，已发出停下提醒：会话停在稳妥的点后由后台服务结束。要立即中止，加 --force 重试。"
		if is.Inline {
			codePart := ""
			if out.Body.Code != "" {
				codePart = "（" + out.Body.Code + "）"
			}
			out.Body.Message = "已记下你停下" + codePart + "，结束本轮后由后台服务关闭本会话；结束时纸鸢不会拦你，不要再运行 ks wait。"
		}
		return out, nil
	}
	h.cancelKillTimer(x.Key)
	_ = h.store.SetKillAfterStop(ctx, x.Key, false, false, false)
	avail := x.AvailabilityAt(now)
	res, err := h.executeKillSession(ctx, x, true, false, false)
	if err != nil {
		return nil, err
	}
	switch res.Result {
	case protocol.StopExited, protocol.StopKilled, protocol.StopGone:
	default:
		detail := res.Detail
		if detail == "" {
			detail = "未知错误"
		}
		return nil, huma.Error502BadGateway("无法结束" + name + "：" + detail)
	}
	a, aerr := h.store.CreateRelayAuth(ctx, store.RelayAuth{
		Kind:          store.RelayDirectiveEnd,
		ProjectID:     x.ProjectID,
		TargetSession: x.Key,
		IssuerKind:    "pm",
		IssuerSession: is.Session.Key,
		IssuerRole:    is.Session.Role,
		Reason:        is.Reason,
		Status:        store.RelayAuthUsed,
		ExpiresAt:     now.UTC(),
	}, now.UTC())
	if aerr != nil {
		h.log.Warn("记录结束会话失败", "session", x.Key, "err", aerr)
	}
	h.log.Info("主调度 / 主助理结束托管会话", "session", x.Key, "by", is.Session.Key, "reason", is.Reason, "force", force, "result", res.Result)
	h.broker.publish("comms")
	out.Body.Result = "ended"
	out.Body.Code = a.Code
	switch avail {
	case store.AvailStandby:
		out.Body.Message = name + "待命中，已直接结束，没有唤醒会话。"
	case store.AvailBusy:
		out.Body.Message = name + "正在运行，已立即中止并结束，本轮未完成的内容不会写进交接。"
	default:
		out.Body.Message = name + "已直接结束，没有唤醒会话。"
	}
	return out, nil
}

// latestStopCode：会话最近一条停下 / 结束指令记录的编号。
func (h *Hub) latestStopCode(ctx context.Context, key string) string {
	list, err := h.store.RelayAuthsOfSession(ctx, key, 1)
	if err != nil || len(list) == 0 {
		return ""
	}
	return list[0].Code
}

// silentCloseManagedSession 静默关闭纸鸢托管会话进程（不唤醒、0 token），并写入系统结束指令记录（R-687）。
// 设备离线、不支持托管结束或结束失败时返回 false。
func (h *Hub) silentCloseManagedSession(ctx context.Context, x store.Session, reason string, now time.Time) (bool, string) {
	if !isManagedSession(x) || x.State == store.StateEnded || x.State == store.StateLost {
		return false, ""
	}
	h.mu.Lock()
	c := h.conns[x.DeviceID]
	h.mu.Unlock()
	if c == nil || !c.supportsManagedEnd() {
		return false, ""
	}
	h.cancelKillTimer(x.Key)
	_ = h.store.SetKillAfterStop(ctx, x.Key, false, false, false)
	res, err := h.executeKillSession(ctx, x, true, false, false)
	if err != nil {
		h.log.Warn("静默关闭托管会话失败", "session", x.Key, "reason", reason, "err", err)
		return false, ""
	}
	switch res.Result {
	case protocol.StopExited, protocol.StopKilled, protocol.StopGone:
	default:
		h.log.Warn("静默关闭托管会话未完成", "session", x.Key, "reason", reason, "result", res.Result, "detail", res.Detail)
		return false, ""
	}
	a, aerr := h.store.CreateRelayAuth(ctx, store.RelayAuth{
		Kind:          store.RelayDirectiveEnd,
		ProjectID:     x.ProjectID,
		TargetSession: x.Key,
		IssuerKind:    "system",
		IssuerRole:    "system",
		Reason:        reason,
		Status:        store.RelayAuthUsed,
		ExpiresAt:     now.UTC(),
	}, now.UTC())
	if aerr != nil {
		h.log.Warn("记录系统自动结束托管会话失败", "session", x.Key, "err", aerr)
	}
	h.log.Info("纸鸢已静默关闭托管会话", "session", x.Key, "role", x.Role, "tool", x.Tool, "reason", reason, "result", res.Result)
	h.broker.publish("comms", "devices")
	return true, a.Code
}
