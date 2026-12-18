package hub

import (
	"context"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 终端里开的 agy（非纸鸢自动开启）走 hook，收不到 PermissionRequest（R-644 / D-11334）。
// 当主线程发出普通工具调用后满 2 分钟没有 PostToolUse 且主线程没有任何新事件时，
// 推测会话可能在终端里等待用户确认（如沙盒绕过或命令确认）：
// 切为 waiting_approval + approval_inferred=true，进「待处理」并按 EventWaitingApproval 推送一次；
// 子代理事件不算主线程动静；主线程恢复进展后自动清除。

const (
	defaultAgyApprovalAfter = 2 * time.Minute
	maxAgyApprovalTick      = 15 * time.Second
)

type pendingAgyTool struct {
	ID        string
	ToolName  string
	Detail    string
	StartedAt time.Time
}

type agyApprovalEntry struct {
	pending    map[string]pendingAgyTool
	lastMainAt time.Time
	inferred   bool
	inferredID string
}

func (h *Hub) agyApprovalThreshold() time.Duration {
	h.mu.Lock()
	override := h.agyApprovalAfter
	h.mu.Unlock()
	if override > 0 {
		return override
	}
	if raw := strings.TrimSpace(os.Getenv("KS_AGY_APPROVAL_THRESHOLD")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return defaultAgyApprovalAfter
}

func (h *Hub) agyApprovalTickInterval() time.Duration {
	th := h.agyApprovalThreshold()
	tick := th / 4
	if tick < time.Second {
		tick = time.Second
	}
	if tick > maxAgyApprovalTick {
		tick = maxAgyApprovalTick
	}
	return tick
}

// agyApprovalWatch 后台定期检查终端 agy 主线程是否有长时间未返回的工具调用（R-644）。
func (h *Hub) agyApprovalWatch(ctx context.Context) {
	t := time.NewTicker(h.agyApprovalTickInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			h.sweepAgyApprovals(ctx, now)
		}
	}
}

// noteAgyApprovalEvent 记录终端 agy 主线程事件，维护未结工具调用与最近主线程活动时间（R-644）。
func (h *Hub) noteAgyApprovalEvent(next store.Session, ev protocol.Event) {
	if ev.Tool != protocol.ToolAgy {
		return
	}
	if next.AutoStarted || next.Background {
		h.mu.Lock()
		delete(h.agyApproval, next.Key)
		h.mu.Unlock()
		return
	}
	// 子代理事件与非主线程进展事件不刷新 lastMainAt，也不清除未结主线程调用（D-11334）。
	if ev.AgentID != "" {
		return
	}
	switch ev.Name {
	case "SubagentStart", "SubagentStop", "PreCompact", "PostCompact", protocol.EventTasks, protocol.EventMidReply, protocol.EventLiveMessage:
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if ev.Name == "SessionEnd" || next.State == store.StateEnded {
		delete(h.agyApproval, next.Key)
		return
	}
	w := h.agyApproval[next.Key]
	if w == nil {
		w = &agyApprovalEntry{pending: map[string]pendingAgyTool{}}
		h.agyApproval[next.Key] = w
	}
	if ev.Time.After(w.lastMainAt) {
		w.lastMainAt = ev.Time
	}
	w.inferred = false
	w.inferredID = ""

	switch ev.Name {
	case "PreToolUse":
		if next.State != store.StateRunning {
			clear(w.pending)
			return
		}
		if isAgyApprovalExcluded(ev.ToolName, ev.ToolBrief) {
			return
		}
		callID := ev.ToolUseID
		if callID == "" {
			callID = ev.ID
		}
		w.pending[callID] = pendingAgyTool{
			ID:        callID,
			ToolName:  ev.ToolName,
			Detail:    agyApprovalDetail(ev.ToolName, ev.ToolBrief),
			StartedAt: ev.Time,
		}
	case "PostToolUse", "PostToolUseFailure":
		if ev.ToolUseID != "" {
			delete(w.pending, ev.ToolUseID)
			return
		}
		for id, p := range w.pending {
			if p.ToolName == ev.ToolName {
				delete(w.pending, id)
			}
		}
		if len(w.pending) == 1 && ev.ToolName == "" {
			clear(w.pending)
		}
	case "Stop", "Interrupt", "SessionStart", protocol.EventWait, protocol.EventWaitEnd, "PermissionRequest", "Notification":
		clear(w.pending)
	case "UserPromptSubmit":
		if ev.Source != protocol.SourceAuto {
			clear(w.pending)
		}
	}
}

type agyApprovalCandidate struct {
	key        string
	callID     string
	detail     string
	startedAt  time.Time
	lastMainAt time.Time
}

// sweepAgyApprovals 扫描超过阈值的终端 agy 主线程未结调用，设为推测等待授权并推送一次（R-644）。
func (h *Hub) sweepAgyApprovals(ctx context.Context, now time.Time) {
	th := h.agyApprovalThreshold()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	var cands []agyApprovalCandidate
	h.mu.Lock()
	for key, w := range h.agyApproval {
		if len(w.pending) == 0 || w.inferred {
			continue
		}
		if now.Sub(w.lastMainAt) < th {
			continue
		}
		var oldest *pendingAgyTool
		for _, p := range w.pending {
			if now.Sub(p.StartedAt) < th {
				continue
			}
			if oldest == nil || p.StartedAt.Before(oldest.StartedAt) {
				cp := p
				oldest = &cp
			}
		}
		if oldest != nil {
			cands = append(cands, agyApprovalCandidate{
				key:        key,
				callID:     oldest.ID,
				detail:     oldest.Detail,
				startedAt:  oldest.StartedAt,
				lastMainAt: w.lastMainAt,
			})
		}
	}
	h.mu.Unlock()

	for _, c := range cands {
		sess, err := h.store.GetSession(ctx, c.key)
		if err != nil {
			h.mu.Lock()
			if w := h.agyApproval[c.key]; w != nil && w.lastMainAt.Equal(c.lastMainAt) {
				delete(h.agyApproval, c.key)
			}
			h.mu.Unlock()
			continue
		}
		if sess.Tool != protocol.ToolAgy || sess.AutoStarted || sess.Background || sess.EndedAt != nil || sess.State != store.StateRunning {
			h.mu.Lock()
			if w := h.agyApproval[c.key]; w != nil && w.lastMainAt.Equal(c.lastMainAt) {
				if sess.AutoStarted || sess.EndedAt != nil {
					delete(h.agyApproval, c.key)
				} else {
					clear(w.pending)
				}
			}
			h.mu.Unlock()
			continue
		}
		changed, err := h.store.SetSessionInferredApproval(ctx, c.key, c.detail, c.startedAt)
		if err != nil {
			h.log.Warn("标记终端 agy 推测等待确认失败", "session", c.key, "err", err)
			continue
		}
		if !changed {
			continue
		}
		h.mu.Lock()
		if w := h.agyApproval[c.key]; w != nil && w.lastMainAt.Equal(c.lastMainAt) {
			w.inferred = true
			w.inferredID = c.callID
		}
		h.mu.Unlock()

		h.sessionChanged(c.key)
		h.broker.publish("sessions")
		if full, err := h.store.GetSession(ctx, c.key); err == nil {
			h.notifyInferredApproval(full)
		}
	}
}

// notifyInferredApproval 按 EventWaitingApproval 推送终端 agy 推测等待确认通知（D-11334）。
func (h *Hub) notifyInferredApproval(x store.Session) {
	dedup := notify.EventWaitingApproval + "|" + x.Key
	h.mu.Lock()
	if t, ok := h.notified[dedup]; ok && time.Since(t) < time.Minute {
		h.mu.Unlock()
		return
	}
	h.notified[dedup] = time.Now()
	h.mu.Unlock()

	since := x.StateSince
	if since.IsZero() {
		since = time.Now()
	}
	h.sendNotify(x.ProjectID, notify.Message{
		Event: notify.EventWaitingApproval,
		Tag:   pushTagSession(x.Key, notify.EventWaitingApproval),
		Title: pushInferredApprovalTitle(x.DisplayName()),
		Body:  pushInferredApprovalBody(since.Local().Format("15:04"), x.StateDetail, x.DeviceName, x.Terminal),
		Group: "kitestring",
	}, projPath(x.ProjectID, "?s="+url.QueryEscape(x.Key)))
}

// isAgyApprovalExcluded 排除本来就会长时间阻塞的调用（ks wait、提问工具、派子代理/工作流/定时任务等，D-11334）。
func isAgyApprovalExcluded(toolName, toolBrief string) bool {
	if asksUser(toolName) || toolName == "enter_plan_mode" {
		return true
	}
	switch toolName {
	case "invoke_subagent", "run_workflow", "swarm", "Agent", "Task", "schedule", "manage_task":
		return true
	}
	if isHubShellTool(toolName) && isKsWaitCommand(toolBrief) {
		return true
	}
	return false
}

func isHubShellTool(name string) bool {
	switch name {
	case "Bash", "shell", "exec_command", "local_shell", "bash", "pwsh", "run_command":
		return true
	}
	return false
}

// isKsWaitCommand 判断命令简述中是否在执行 ks wait（挂起待命，不是等授权）。
func isKsWaitCommand(cmd string) bool {
	fields := strings.Fields(cmd)
	for i := 0; i+1 < len(fields); i++ {
		tok := strings.Trim(fields[i], `"'`)
		if tok == "ks" || strings.HasSuffix(tok, "/ks") || strings.HasSuffix(tok, `\ks`) || strings.HasSuffix(tok, `\ks.exe`) {
			if strings.Trim(fields[i+1], `"'`) == "wait" {
				return true
			}
		}
	}
	return false
}

// agyApprovalDetail 提取面向用户的操作内容，不暴露 run_command 等内部工具名（D-11334）。
func agyApprovalDetail(toolName, toolBrief string) string {
	if b := strings.TrimSpace(toolBrief); b != "" {
		return brief(b, 200)
	}
	if isHubShellTool(toolName) {
		return "执行命令"
	}
	switch toolName {
	case "write_file", "edit_file", "replace_file_content", "multi_replace_file_content", "Edit", "Write", "MultiEdit", "apply_patch":
		return "修改文件"
	default:
		return "执行操作"
	}
}
