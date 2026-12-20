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

// 会话身份（R-82、R-190）：Agent 用 ks role 声明自己是主助理 / 顾问 / 评审 / 主调度 / 开发。
// Hub 记下身份并下发给会话所在设备的 daemon，由 daemon 在会话恢复 / 压缩后补发身份提示词。

type roleOut struct {
	Body struct {
		SessionKey string   `json:"session_key"`
		Role       string   `json:"role"`
		Label      string   `json:"label" doc:"身份英文简写（Aide / Adv / Rev / PM / Dev）；无身份时为空"`
		Name       string   `json:"name" doc:"身份中文名（主助理 / 顾问 / 评审 / 主调度 / 开发）；无身份时为空"`
		Prompt     string   `json:"prompt" doc:"身份提示词，ks role 直接打印给 Agent"`
		Demoted    []string `json:"demoted" doc:"因本次接任主调度 / 主助理被降为无身份的会话（R-229）"`
		Handoff    bool     `json:"handoff" doc:"接任了上一任写的交接（R-224）：交接内容已附在 prompt 末尾"`
	}
}

func (h *Hub) registerAgentRoles(api huma.API) {
	h.registerAgentName(api)
	huma.Register(api, huma.Operation{OperationID: "agent-set-role", Method: http.MethodPost, Path: "/api/agent/sessions/role", Tags: []string{"agent"}},
		func(ctx context.Context, in *struct {
			Body struct {
				SessionKey    string  `json:"session_key" minLength:"1"`
				Role          string  `json:"role" doc:"aide / advisor / reviewer / pm / dev，也认中文名、英文简写和别称（如 主调度、参谋、Aide）；空为清除身份"`
				Name          *string `json:"name,omitempty" doc:"顺带自报名字（R-416，20 字以内）：和模型生成的标题分开存；不填不改，没起过名时是默认名「目录名-工具」"`
				Note          *string `json:"note,omitempty" doc:"顺带写一句说明（R-416，40 字以内）；不填不改"`
				CallerSession string  `json:"caller_session,omitempty" doc:"发起本次 ks role 调用的实际会话键（R-643 防冒用校验）"`
				Source        string  `json:"source,omitempty" doc:"调用来源（cli / api 等，写入 hub 身份变动审计日志，R-643）"`
			}
		}) (*roleOut, error) {
			out := &roleOut{}
			role, ok := roles.Resolve(in.Body.Role)
			if !ok {
				return nil, huma.Error400BadRequest(roleUsage)
			}
			caller := strings.TrimSpace(in.Body.CallerSession)
			if caller != "" && caller != in.Body.SessionKey {
				h.log.Warn("拒绝跨会话修改身份", "caller", caller, "target", in.Body.SessionKey, "role", role)
				return nil, huma.Error403Forbidden(fmt.Sprintf("会话 %s 不能修改另一个会话 %s 的身份：一个会话运行 ks role 只能改自己的身份", caller, in.Body.SessionKey))
			}
			out.Body.SessionKey, out.Body.Role = in.Body.SessionKey, role
			suffixed := false
			if in.Body.Name != nil || in.Body.Note != nil {
				// 先校验名字和说明：写错了身份也不改，免得改了一半
				if in.Body.Name != nil {
					if _, err := h.cleanNameFor(ctx, in.Body.SessionKey, *in.Body.Name); err != nil {
						return nil, err
					}
				}
				if in.Body.Note != nil {
					if _, err := cleanNote(*in.Body.Note); err != nil {
						return nil, err
					}
				}
			}
			source := strings.TrimSpace(in.Body.Source)
			if source == "" {
				source = "api"
			}
			demoted, handoff, backlog, inherited, err := h.setRoleWithMeta(ctx, in.Body.SessionKey, role, source, caller)
			if err != nil {
				return nil, apiErr(err)
			}
			if in.Body.Name != nil || in.Body.Note != nil {
				if _, suffixed, err = h.setName(ctx, in.Body.SessionKey, in.Body.Name, in.Body.Note); err != nil {
					return nil, apiErr(err)
				}
			}
			named := ""
			if x, err := h.store.GetSession(ctx, in.Body.SessionKey); err == nil && role != "" {
				named = nameNote(x, suffixed)
			}
			ov, notes := "", ""
			if roles.Member(role) {
				if x, err := h.store.GetSession(ctx, in.Body.SessionKey); err == nil {
					head := overviewHead
					if !roles.Unique(role) {
						head = checkinOverviewHead
					}
					ov = h.overviewWithInherited(ctx, x, role, head, gitWait, inherited) // 接手 / 上线概览（R-245、R-537、R-624）：按身份从记录生成
				}
				notes = h.roleNotes(ctx, in.Body.SessionKey)
			}
			// 轻接入（R-359）只拿几行短说明：没有接手概览、子任务模型策略、验证说明这些流程内容
			prompt := h.rolePromptFor(ctx, role) + notes + ov + handoff + offlineBacklogNote(backlog) + named
			if role != "" {
				if cur, gerr := h.store.GetSession(ctx, in.Body.SessionKey); gerr == nil {
					if h.codexQueueSessionEligible(ctx, cur) {
						prompt += codexQueueRolePrompt
					}
					prompt += codexFullAccessRolePrompt(cur, role)
				}
			}
			if role == "" {
				if cur, gerr := h.store.GetSession(ctx, in.Body.SessionKey); gerr == nil && cur.KillAfterStop && isManagedSession(cur) {
					prompt = "[Kitestring] 已清除本会话的身份且当前无进行中需求：结束本轮后将由后台服务自动关闭本托管会话，不要再运行 ks wait。\n"
				}
			}
			out.Body.Label, out.Body.Name, out.Body.Prompt, out.Body.Demoted = roles.Label(role), roles.Name(role), prompt, demoted
			out.Body.Handoff = handoff != ""
			if out.Body.Demoted == nil {
				out.Body.Demoted = []string{}
			}
			return out, nil
		})
}

const roleUsage = "身份只能是 aide（主助理）、advisor（顾问）、reviewer（评审）、pm（主调度）、dev（开发）之一，也认中文名和别称；轻接入用 lite，清除身份用 none"

// codexFullAccessRolePrompt 为以完整访问权限启动的可写 Rex Codex 会话附上危险操作约束（与 AgySafetyRules 思路一致）。
func codexFullAccessRolePrompt(sess store.Session, role string) string {
	if sess.Tool != protocol.ToolCodex || !sess.FullAccess {
		return ""
	}
	if role == roles.Reviewer || role == roles.Advisor {
		return ""
	}
	return "\n" + protocol.CodexSafetyRules
}

// setRole 设置会话身份；接任主调度 / 主助理时通知被降级的旧会话，并把身份下发给相关设备。
// 同项目唯一身份（主调度 / 主助理）有上一任写好的交接时一并接任（R-224）：返回要注入的交接内容，上一任交出身份。
// 上一任是空等下线的（R-272）：它积压的点名消息和未答决策转给本会话，返回转了几条。
// 接任主调度时，上一任关联的进行中、受阻需求自动关联到本会话并返回，供接手概览单列（R-537）。
// 开发等可多实例并存的身份上线只报到，不接任上一任交接或需求（R-624）。
func (h *Hub) setRole(ctx context.Context, key, role string) ([]string, string, int, []store.Requirement, error) {
	return h.setRoleWithMeta(ctx, key, role, "api", "")
}

func (h *Hub) setRoleWithMeta(ctx context.Context, key, role, source, caller string) ([]string, string, int, []store.Requirement, error) {
	if !roles.Valid(role) {
		return nil, "", 0, nil, huma.Error400BadRequest(roleUsage)
	}
	x, err := h.store.GetSession(ctx, key)
	if err != nil {
		return nil, "", 0, nil, err
	}
	// 先记下接任前各个下线会话（SetRole 会清掉被接任者的身份）；仅唯一身份（主调度 / 主助理）存在接任
	offline := map[string]store.Session{}
	if roles.Unique(role) && x.ProjectID != "" {
		if list, err := h.store.RoleSessions(ctx, x.ProjectID); err == nil {
			for _, o := range list {
				if o.Key != key && o.Role == role && (o.OfflineAt != nil || o.StoppedAt != nil) {
					offline[o.Key] = o
				}
			}
		}
	}
	demoted, err := h.store.SetRole(ctx, key, role)
	if err != nil {
		return nil, "", 0, nil, err
	}
	projLabel := h.projectLabel(ctx, x.ProjectID, x.ProjectName)
	logCaller := caller
	if logCaller == "" {
		logCaller = key
	}
	h.logRoleChange(key, projLabel, x.Role, role, source, logCaller)
	h.notifySessionOnline(ctx, key)
	if role != "" && x.RetiredAt != nil {
		_ = h.store.SetRetired(ctx, key, false) // 交出身份的会话重新声明身份：回到正常
	}
	if _, err := h.store.SetOffline(ctx, key, nil); err != nil { // 空等下线的会话重新声明身份：回到在线，空等从头算（R-272）
		h.log.Warn("清除下线标记失败", "err", err)
	}
	_ = h.store.ResetIdleWait(ctx, key, time.Time{})
	h.clearIdle(ctx, key) // 重新声明身份：待命超时从头算（R-229）
	// R-687：纸鸢托管会话主动释放身份（从有身份变为无身份）且手上无进行中需求时，标记本轮结束自动关闭进程
	if role == "" && x.Role != "" && isManagedSession(x) && len(h.inProgressReqsOfSession(ctx, x)) == 0 {
		if err := h.store.SetKillAfterStop(ctx, key, true, false, false); err != nil {
			h.log.Warn("托管会话释放身份后设置自动结束失败", "session", key, "err", err)
		} else {
			h.log.Info("托管会话释放身份且无进行中需求，已预约本轮结束关闭进程", "session", key, "prev_role", x.Role)
		}
	}
	handoff, demoted, handoffFrom := h.takeOver(ctx, x, role, demoted)
	backlog := 0
	for _, k := range demoted {
		if o, ok := offline[k]; ok {
			backlog += h.takeOverOffline(ctx, o, x)
		}
	}
	// 主调度接任：自动把上一任名下进行中、受阻需求关联到接任会话（R-537）；
	// 开发上线不再按「上一任」自动接手别人的需求（R-624），无人处理的进行中需求由主调度收到提醒并重新派。
	var inherited []store.Requirement
	if role == roles.PM && x.ProjectID != "" {
		preds := make([]string, 0, len(demoted)+1)
		seenPred := map[string]bool{key: true}
		for _, k := range demoted {
			if k != "" && !seenPred[k] {
				seenPred[k] = true
				preds = append(preds, k)
			}
		}
		if handoffFrom != "" && !seenPred[handoffFrom] {
			seenPred[handoffFrom] = true
			preds = append(preds, handoffFrom)
		}
		if len(preds) > 0 {
			if reqs, terr := h.store.TransferActiveReqs(ctx, x.ProjectID, preds, key); terr != nil {
				h.log.Warn("转交上一任进行中/受阻需求失败", "err", terr)
			} else if len(reqs) > 0 {
				inherited = reqs
				for _, r := range inherited {
					h.closeStaleNoOwner(ctx, r.ID)
				}
				h.broker.publish("requirements", "decisions")
			}
		}
	}
	devices := map[string]bool{x.DeviceID: true}
	name := x.DisplayName()
	var olds []store.Session
	for _, k := range demoted {
		old, err := h.store.GetSession(ctx, k)
		if err != nil {
			continue
		}
		h.logRoleChange(k, h.projectLabel(ctx, old.ProjectID, old.ProjectName), role, "", "demote", key)
		olds = append(olds, old)
		devices[old.DeviceID] = true
		// 被接任一律交出身份（R-229）：有没有写交接都走 R-224 同一处标记——ks wait 直接返回、订阅事件不再送，重新 ks role 时恢复
		handed := old.RetiredAt != nil
		if !handed {
			if err := h.store.SetRetired(ctx, k, true); err != nil {
				h.log.Warn("标记旧会话已交接失败", "err", err)
			}
		}
		answer := retiredNote(old.ProjectName, role, name, handed, h.pendingCodes(ctx, k))
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind: store.KindRole, SessionKey: k, ProjectID: old.ProjectID, Question: roles.Display(role) + " 已被接任",
			Answer: answer,
		})
		if err != nil {
			h.log.Warn("记录 PM 降级通知失败", "err", err)
			continue
		}
		h.decisionsChanged(ctx, d)
		h.sessionChanged(k)
	}
	for _, k := range demoted {
		h.revokeGrantsOf(ctx, k, "原来的主助理已被接任") // 授权窗口跟着主助理走：交出身份即失效，请用户给新主助理重新开（R-190）
	}
	if x.Role == roles.Aide && role != roles.Aide {
		h.revokeGrantsOf(ctx, key, "这个会话不再是主助理")
	}
	for dev := range devices {
		h.pushRoles(ctx, dev)
		h.pushCodexQueueEligible(ctx, dev)
		h.pushCompactEligible(ctx, dev)
	}
	if role == roles.Dev {
		h.devUp(ctx, key, x.Role != roles.Dev) // 新声明的开发报上线；够数时清除 need_devs 提醒并告诉 PM（R-116）
	}
	h.onRoleChange(ctx, x, role, olds) // 接任 / 不再担任身份：只告知本项目其他在线会话（R-319）
	// R-643 验收标准 3（D-11441 / D-11462）：复用 R-642 的 stall_alerts 机制：
	// - 常驻身份（主调度 / 主助理）上线时自动消除对应告警；
	// - 被新会话顶替且常驻身份仍在线时不出待处理卡（仅日志 + 团队通知）；
	// - 原在线常驻身份被改为其他身份或清除导致项目失去该身份时，立即进「待处理」并推送，恢复在线后自动消失。
	if x.ProjectID != "" {
		if roles.Unique(role) {
			h.resolveResidentRoleAlert(ctx, x.ProjectID, role)
		}
		if roles.Unique(x.Role) && x.Role != role && presenceOnline(x) && h.onlineRole(ctx, x.ProjectID, x.Role) == "" {
			newRoleName := ""
			if role != "" {
				newRoleName = roles.Name(role)
			}
			h.alertResidentRoleChanged(ctx, x.ProjectID, x.Role, shownTitle(x), newRoleName, projLabel)
		}
	}
	h.triggerStallSweep()
	h.sessionChanged(key)
	return demoted, handoff, backlog, inherited, nil
}

// pendingCodes 列出会话提的、还等用户答复的决策编号（交出身份通知里写明它们的去向，R-229）。
func (h *Hub) pendingCodes(ctx context.Context, key string) []string {
	decs, err := h.store.ListDecisions(ctx, []string{store.DecPending}, -1)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range decs {
		if d.SessionKey == key && d.Code != "" && d.Kind != store.KindTell && d.Kind != store.KindRole && d.Kind != store.KindNote {
			out = append(out, d.Code)
		}
	}
	return out
}

// handover：交出身份时交代谁接手。
var handover = map[string]string{
	roles.PM:   "派出去的需求由新主调度接手跟进。",
	roles.Aide: "代答、放行、验收建议、离开期间小结由新主助理接手；你名下的授权窗口已失效。",
}

// pushInstances 把设备上未结束会话的终端实例下发给 daemon：daemon 重启后内存里的实例表是空的，
// 重启期间（或之前）退出的进程靠它才能继续被盯住并补发结束（R-204）。
func (h *Hub) pushInstances(ctx context.Context, deviceID string) {
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil {
		return
	}
	list, err := h.store.InstancesForDevice(ctx, deviceID)
	if err != nil {
		h.log.Warn("查询会话终端实例失败", "err", err)
		return
	}
	if len(list) > 0 {
		c.send(protocol.Envelope{Type: protocol.MsgSessions, Sessions: list})
	}
}

// pushRoles 把设备上有身份的会话全集下发给 daemon。
func (h *Hub) pushRoles(ctx context.Context, deviceID string) {
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil {
		return
	}
	m, err := h.store.RolesForDevice(ctx, deviceID)
	if err != nil {
		h.log.Warn("查询会话身份失败", "err", err)
		return
	}
	c.send(protocol.Envelope{Type: protocol.MsgRoles, Roles: m})
}
