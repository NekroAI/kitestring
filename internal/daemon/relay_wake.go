package daemon

import (
	"context"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const wakeSessionTimeout = 5 * time.Second

// SetWakeHandler 允许测试覆盖本机唤醒空闲会话的执行实现（R-470）。
func (d *Daemon) SetWakeHandler(fn func(ctx context.Context, q protocol.WakeSession) protocol.WakeResult) {
	d.mu.Lock()
	d.wakeSession = fn
	d.mu.Unlock()
}

// handleWakeSession 在本机按 Harness 驱动尝试唤醒空闲会话执行换班指令（R-470）。
func (d *Daemon) handleWakeSession(q protocol.WakeSession) protocol.WakeResult {
	ctx, cancel := context.WithTimeout(context.Background(), wakeSessionTimeout)
	defer cancel()

	d.mu.Lock()
	fn := d.wakeSession
	d.mu.Unlock()
	if fn != nil {
		res := fn(ctx, q)
		res.ReqID = q.ReqID
		return res
	}

	tool := strings.ToLower(strings.TrimSpace(q.Tool))
	if tool == "" {
		if i := strings.IndexByte(q.SessionKey, ':'); i > 0 {
			tool = strings.ToLower(strings.TrimSpace(q.SessionKey[:i]))
		}
	}
	drv := relay.ForTool(tool)
	if !drv.SupportsWakeIdle() {
		return protocol.WakeResult{
			ReqID:  q.ReqID,
			OK:     false,
			Detail: "对方空闲未挂 ks wait，送不到",
		}
	}

	cwd := strings.TrimSpace(q.Cwd)
	if cwd == "" && q.SessionKey != "" {
		d.mu.Lock()
		if si := d.sessions[q.SessionKey]; si != nil {
			cwd = si.cwd
		}
		d.mu.Unlock()
	}

	res, err := drv.Wake(ctx, relay.WakeRequest{
		SessionKey:     q.SessionKey,
		ConversationID: q.SessionID,
		Cwd:            cwd,
		Prompt:         q.Prompt,
		AuthCode:       q.AuthCode,
	})
	if err != nil || !res.Supported || !res.Started {
		detail := strings.TrimSpace(res.Detail)
		if detail == "" && err != nil {
			detail = err.Error()
		}
		d.log.Warn("唤醒空闲会话失败", "session", q.SessionKey, "tool", tool, "auth", q.AuthCode, "detail", detail)
		return protocol.WakeResult{
			ReqID:  q.ReqID,
			OK:     false,
			Detail: detail,
		}
	}
	d.log.Info("已拉起空闲会话执行换班指令", "session", q.SessionKey, "tool", tool, "auth", q.AuthCode)
	return protocol.WakeResult{
		ReqID: q.ReqID,
		OK:    true,
	}
}
