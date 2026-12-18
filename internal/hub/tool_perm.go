package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// toolPermApproveMins 是越界操作授权请求的默认等待超时（分钟，设计稿 5.4）。
const toolPermApproveMins = 15

// handlePermRequest 接收设备后台服务上报的 agy acp 越界操作授权请求（R-639 / D-11072 #5）：
// 1. 写入「待处理」（request_kind = tool_permission，hard = permission，仅用户本人可批）；
// 2. 将会话切为「等待授权」（waiting_approval）并按现有 waiting_approval 事件推送通知；
// 3. 15 分钟未处理自动超时按拒绝处理并回传 daemon，避免会话永久挂起。
func (h *Hub) handlePermRequest(ctx context.Context, dev store.Device, req protocol.PermRequest) {
	if strings.TrimSpace(req.PermID) == "" || strings.TrimSpace(req.SessionKey) == "" {
		return
	}
	if _, dup := h.store.FindPendingToolPermByPermID(ctx, req.PermID); dup {
		return
	}

	sess, _ := h.store.GetSession(ctx, req.SessionKey)
	summaryText := strings.TrimSpace(req.Summary)
	if summaryText == "" {
		summaryText = strings.TrimSpace(req.Title)
	}
	if summaryText == "" {
		summaryText = strings.TrimSpace(req.ToolName)
	}

	question := buildToolPermQuestion(req.ToolName, req.ToolKind, summaryText)
	ctxBody := buildToolPermContext(req, summaryText)
	exp := time.Now().Add(time.Duration(toolPermApproveMins) * requestUnit)

	meta := &store.ToolPermMeta{
		PermID:     req.PermID,
		DeviceID:   dev.ID,
		SessionKey: req.SessionKey,
		ToolCallID: req.ToolCallID,
		ToolName:   req.ToolName,
		ToolKind:   req.ToolKind,
		Title:      req.Title,
		Summary:    summaryText,
		RawInput:   req.RawInput,
		Reason:     req.Reason,
		Mode:       req.Mode,
		Options:    req.Options,
	}

	d, err := h.store.CreateDecision(ctx, store.Decision{
		SessionKey:  req.SessionKey,
		ProjectID:   sess.ProjectID,
		Kind:        store.KindDecision,
		Question:    question,
		Context:     ctxBody,
		Approval:    true,
		Options:     store.ApprovalOptions(),
		Risk:        store.RiskHigh,
		Hard:        "permission",
		RequestKind: store.RequestToolPermission,
		PermMeta:    meta,
		ExpiresAt:   &exp,
	})
	if err != nil {
		h.log.Warn("创建越界操作授权请求失败", "session", req.SessionKey, "perm_id", req.PermID, "err", err)
		h.sendPermReplyToDevice(dev.ID, protocol.PermReply{
			PermID:     req.PermID,
			SessionKey: req.SessionKey,
			Approved:   false,
			Reason:     "error",
		})
		return
	}

	_ = h.store.SetSessionWaitApproval(ctx, req.SessionKey, summaryText)
	h.scheduleRequestExpiry(d)
	h.sessionChanged(req.SessionKey)
	h.broker.publish("decisions", "sessions")

	// 按现有 waiting_approval 通知通道推送（同一会话 1 分钟内去重）
	if sess.Key != "" {
		h.notifySession(sess, notify.EventWaitingApproval, pushWaitApproval, brief(question, 120))
	}
}

func buildToolPermQuestion(toolName, toolKind, summary string) string {
	switch {
	case toolKind == "edit" || toolName == "write_file" || toolName == "edit_file":
		return "要写入工作目录以外的文件"
	case toolKind == "delete" || toolName == "delete_file":
		return "要删除工作目录以外的文件"
	case toolKind == "execute" || toolName == "run_command" || toolName == "bash":
		return "要执行需确认的命令"
	default:
		return "要执行工作目录以外的操作"
	}
}

func oneLineBrief(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	return brief(s, maxRunes)
}

func buildToolPermContext(req protocol.PermRequest, summary string) string {
	var b strings.Builder
	if summary != "" {
		fmt.Fprintf(&b, "**操作内容**：\n```\n%s\n```\n\n", summary)
	}
	fmt.Fprintf(&b, "仅你本人可批准或拒绝；%d 分钟内未处理会自动拒绝。", toolPermApproveMins)
	return b.String()
}

// applyToolPermRequest 在用户通过网页（requireWeb 所有者登录态）批准或拒绝授权请求后，
// 立即通过 WS 将决定回传给目标设备 daemon 的 agy acp 进程，并解除会话的「等待授权」状态（R-639）。
func (h *Hub) applyToolPermRequest(ctx context.Context, d store.Decision, chosenOptionID string) {
	if d.RequestKind != store.RequestToolPermission || d.PermMeta == nil {
		return
	}
	approved := requestApproved(d)
	optID := resolvePermOptionID(d.PermMeta.Options, approved, chosenOptionID)
	note := ""
	if approved {
		note = answerNote(d.Answer, "批准")
	} else {
		note = answerNote(d.Answer, "拒绝")
	}

	meta := *d.PermMeta
	meta.ChosenID = optID
	_ = h.store.UpdateDecisionPermMeta(ctx, d.ID, &meta)
	_, _ = h.store.MarkDelivered(ctx, d.ID, d.SessionKey, "acp-perm", time.Now())

	reason := "user"
	if d.TimedOut {
		reason = "timeout"
	}
	h.sendPermReplyToDevice(meta.DeviceID, protocol.PermReply{
		PermID:     meta.PermID,
		SessionKey: d.SessionKey,
		Approved:   approved,
		OptionID:   optID,
		Note:       note,
		Reason:     reason,
	})
	_ = h.store.ClearSessionWaitApproval(ctx, d.SessionKey)
	h.sessionChanged(d.SessionKey)
}

func resolvePermOptionID(options []protocol.PermOption, approved bool, chosen string) string {
	chosen = strings.TrimSpace(chosen)
	if chosen != "" {
		for _, o := range options {
			if o.OptionID == chosen {
				// 安全校验：防止批准/拒绝方向与所选 option kind 冲突
				isAllow := strings.HasPrefix(o.Kind, "allow") || o.OptionID == "allow"
				isReject := strings.HasPrefix(o.Kind, "reject") || o.OptionID == "deny"
				if approved && !isReject {
					return o.OptionID
				}
				if !approved && !isAllow {
					return o.OptionID
				}
			}
		}
	}
	for _, o := range options {
		if approved && (o.Kind == "allow_once" || strings.HasPrefix(o.Kind, "allow") || o.OptionID == "allow") {
			return o.OptionID
		}
		if !approved && (o.Kind == "reject_once" || strings.HasPrefix(o.Kind, "reject") || o.OptionID == "deny") {
			return o.OptionID
		}
	}
	if approved {
		return "allow"
	}
	return "deny"
}

func (h *Hub) sendPermReplyToDevice(deviceID string, reply protocol.PermReply) {
	if deviceID == "" {
		return
	}
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c != nil {
		c.send(protocol.Envelope{
			Type:      protocol.MsgPermReply,
			PermReply: &reply,
		})
	}
}

// closePendingToolPermsForDevice 在设备真正离线失联时关闭其待批的授权请求，防止陈旧授权卡留在待处理（R-639）。
func (h *Hub) closePendingToolPermsForDevice(ctx context.Context, deviceID string) {
	list, err := h.store.PendingToolPerms(ctx, "")
	if err != nil {
		return
	}
	changed := false
	for _, d := range list {
		if d.PermMeta != nil && d.PermMeta.DeviceID == deviceID {
			if _, err := h.store.CloseDecision(ctx, d.ID, "设备已断开连接，授权请求已失效", ""); err == nil {
				_ = h.store.ClearSessionWaitApproval(ctx, d.SessionKey)
				h.dismissPush(d.ProjectID, notify.EventWaitingApproval, pushTagDecision(d.Code), pushTagSession(d.SessionKey, notify.EventWaitingApproval))
				changed = true
			}
		}
	}
	if changed {
		h.broker.publish("decisions", "sessions")
	}
}

// closePendingToolPermsForSession 在会话结束或中止时关闭其待批授权请求并通知 daemon 取消（R-639）。
func (h *Hub) closePendingToolPermsForSession(ctx context.Context, sessionKey, reason string) {
	list, err := h.store.PendingToolPerms(ctx, sessionKey)
	if err != nil || len(list) == 0 {
		return
	}
	changed := false
	for _, d := range list {
		if _, err := h.store.CloseDecision(ctx, d.ID, reason, ""); err == nil {
			if d.PermMeta != nil {
				h.sendPermReplyToDevice(d.PermMeta.DeviceID, protocol.PermReply{
					PermID:     d.PermMeta.PermID,
					SessionKey: sessionKey,
					Approved:   false,
					Reason:     "cancelled",
				})
			}
			h.dismissPush(d.ProjectID, notify.EventWaitingApproval, pushTagDecision(d.Code), pushTagSession(sessionKey, notify.EventWaitingApproval))
			changed = true
		}
	}
	if changed {
		_ = h.store.ClearSessionWaitApproval(ctx, sessionKey)
		h.broker.publish("decisions", "sessions")
	}
}

// registerManagedSessionWeb 注册纸鸢开启会话的停止本轮等所有者专用控制接口（仅挂 webAPI / requireWeb，R-639）。
func (h *Hub) registerManagedSessionWeb(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "cancel-session-turn",
		Method:      http.MethodPost,
		Path:        "/api/sessions/{key}/cancel",
		Tags:        []string{"sessions"},
		Summary:     "干净中止纸鸢开启会话的当前轮次并保留会话本身（R-639）",
	}, func(ctx context.Context, in *struct {
		Key string `path:"key"`
	}) (*okBody, error) {
		x, err := h.store.GetSession(ctx, in.Key)
		if err != nil {
			return nil, apiErr(err)
		}
		if !isManagedSession(x) {
			return nil, huma.Error400BadRequest("这个会话在终端里运行，请在它的终端里中止当前轮次")
		}
		h.mu.Lock()
		c := h.conns[x.DeviceID]
		h.mu.Unlock()
		if c == nil {
			return nil, huma.Error400BadRequest("会话所在设备当前离线")
		}
		c.send(protocol.Envelope{
			Type: protocol.MsgCancelTurn,
			CancelTurn: &protocol.CancelTurnReq{
				ReqID:      protocol.NewID(),
				SessionKey: x.Key,
			},
		})
		h.closePendingToolPermsForSession(ctx, x.Key, "用户已停止本轮")
		h.cancelActiveCompactForSession(ctx, x.Key, "用户已中止当前轮次")
		return ok(), nil
	})
}

// forwardPromptToManagedSession 在用户向纸鸢开启的会话发送消息时，同步通过 WS 下发给设备后台服务直接驱动下一轮（R-639）。
// 返回是否由设备直接送进托管 agy 会话：空闲时开始新的一轮，本轮进行中时 agy 把它并进这一轮、做完当前这一步就处理（R-678）。
// 托管 Codex 会话设备不处理，消息照常排队。
func (h *Hub) forwardPromptToManagedSession(x store.Session, d store.Decision, text string, files []store.FileRef) bool {
	if !isManagedSession(x) || x.DeviceID == "" {
		// Rex 终端里的会话和手开会话一样，消息走 hook / ks wait，不经后台服务直接驱动
		return false
	}
	h.mu.Lock()
	c := h.conns[x.DeviceID]
	h.mu.Unlock()
	if c == nil {
		return false
	}
	pFiles := make([]protocol.File, 0, len(files))
	for _, f := range files {
		pFiles = append(pFiles, protocol.File{ID: f.ID, Name: f.Name, Mime: f.Mime})
	}
	c.send(protocol.Envelope{
		Type: protocol.MsgPromptSession,
		PromptSession: &protocol.PromptSessionReq{
			ReqID:      protocol.NewID(),
			SessionKey: x.Key,
			DecisionID: d.ID,
			Text:       text,
			Files:      pFiles,
		},
	})
	return x.Tool == protocol.ToolAgy
}
