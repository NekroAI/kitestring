package hub

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// ReqID 也是本次 Rex 开启编号。发送前登记并落盘，重连时只接受原设备的结果。
// 进行中的请求占并发位，已完成的只为迟到的等待者和重发保留。任务正文不落盘。
const rexStartsKey = "pending_rex_starts_v1"

type pendingLaunch struct {
	DeviceID   string
	Until      time.Time
	Digest     string
	Tool       string
	ProjectID  string
	Role       string
	FullAccess bool
	Result     *protocol.LaunchBound
	changed    chan struct{}
}

func (h *Hub) restoreRexStarts() {
	raw, err := h.store.GetSetting(context.Background(), rexStartsKey)
	if err != nil || raw == "" {
		return
	}
	var items map[string]*pendingLaunch
	if json.Unmarshal([]byte(raw), &items) != nil {
		return
	}
	for k, p := range items {
		if p != nil && time.Since(p.Until) < 24*time.Hour {
			h.pendingLaunches[k] = p
		}
	}
}

// 调用者持有 launchMu。成功绑定的会话本身已在 sessions 表中，重启只需保留请求归属和会话键。
func (h *Hub) saveRexStarts(ctx context.Context) error {
	for id, p := range h.pendingLaunches {
		if time.Since(p.Until) > 24*time.Hour {
			delete(h.pendingLaunches, id)
		}
	}
	data, err := json.Marshal(h.pendingLaunches)
	if err != nil {
		return err
	}
	return h.store.SetSetting(ctx, rexStartsKey, string(data))
}

func (h *Hub) releaseRexStart(id string) {
	h.launchMu.Lock()
	defer h.launchMu.Unlock()
	if p := h.pendingLaunches[id]; p != nil && p.Result == nil {
		delete(h.pendingLaunches, id)
		if err := h.saveRexStarts(context.Background()); err != nil {
			h.log.Warn("释放 Rex 开启记录失败", "err", err)
		}
	}
}

func (h *Hub) ownsRexStart(device, id string) bool {
	h.launchMu.Lock()
	defer h.launchMu.Unlock()
	p := h.pendingLaunches[id]
	return p != nil && p.DeviceID == device
}
func (h *Hub) validStartSender(device string, res protocol.StartSessionResult) bool {
	h.launchMu.Lock()
	defer h.launchMu.Unlock()
	p := h.pendingLaunches[res.ReqID]
	if p == nil {
		return res.Launch != protocol.LaunchRex
	}
	return p.DeviceID == device
}

func (h *Hub) addPendingLaunch(id, device string, ttl time.Duration) {
	h.launchMu.Lock()
	defer h.launchMu.Unlock()
	if h.pendingLaunches[id] == nil {
		h.pendingLaunches[id] = &pendingLaunch{DeviceID: device, Until: time.Now().Add(ttl)}
	}
}

func (h *Hub) pendingLaunchCountLocked(device string) int {
	n := 0
	for _, p := range h.pendingLaunches {
		if p.DeviceID == device && p.Result == nil && time.Now().Before(p.Until) {
			n++
		}
	}
	return n
}

func (h *Hub) waitLaunchBound(ctx context.Context, id string, d time.Duration) (protocol.LaunchBound, bool) {
	h.launchMu.Lock()
	p := h.pendingLaunches[id]
	if p == nil {
		h.launchMu.Unlock()
		return protocol.LaunchBound{}, false
	}
	if p.Result == nil && d > 0 {
		if p.changed == nil {
			p.changed = make(chan struct{})
		}
		changed := p.changed
		h.launchMu.Unlock()
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
		}
		h.launchMu.Lock()
	}
	defer h.launchMu.Unlock()
	if p.Result == nil {
		return protocol.LaunchBound{}, false
	}
	return *p.Result, true
}

// 超时先释放计数，后续允许设备把 needs_user 更新为 online，不能反向覆盖。
func (h *Hub) handleLaunchBound(ctx context.Context, dev store.Device, b protocol.LaunchBound) bool {
	if b.LaunchID == "" || (b.Tool != protocol.ToolClaude && b.Tool != protocol.ToolCodex) {
		return false
	}
	tool, sid, _ := strings.Cut(b.SessionKey, ":")
	if b.OK && (tool != b.Tool || sid == "" || (b.ConversationID != "" && sid != b.ConversationID)) {
		return false
	}
	h.launchMu.Lock()
	p := h.pendingLaunches[b.LaunchID]
	if p != nil && (p.DeviceID != dev.ID || (p.Tool != "" && (p.Tool != b.Tool || p.ProjectID != b.ProjectID || p.Role != b.Role))) {
		h.launchMu.Unlock()
		return false
	}
	if p != nil && p.Result != nil && (p.Result.OK || !b.OK) {
		same := p.Result.SessionKey == b.SessionKey && p.Result.OK == b.OK
		h.launchMu.Unlock()
		return same
	}
	if b.OK {
		if err := h.store.MarkSessionLaunched(ctx, b.SessionKey, b.Tool, sid, dev.ID, b.ProjectID, b.Cwd, b.Role, protocol.LaunchRex); err != nil {
			h.launchMu.Unlock()
			h.log.Warn("登记 Rex 会话失败", "err", err)
			return false
		}
		if b.FullAccess || (p != nil && p.FullAccess) {
			if err := h.store.SetSessionFullAccess(ctx, b.SessionKey, true); err != nil {
				h.log.Warn("记录会话完整访问标记失败", "session", b.SessionKey, "err", err)
			}
		}
	}
	if p == nil {
		p = &pendingLaunch{DeviceID: dev.ID, Until: time.Now().Add(rexPendingTTL), Tool: b.Tool, ProjectID: b.ProjectID, Role: b.Role}
		h.pendingLaunches[b.LaunchID] = p
	}
	p.Result = &b
	if err := h.saveRexStarts(ctx); err != nil {
		h.log.Warn("保存 Rex 开启结果失败", "err", err)
	}
	if p.changed != nil {
		close(p.changed)
		p.changed = nil
	}
	h.launchMu.Unlock()
	if !b.OK {
		h.sendNotify(b.ProjectID, notify.Message{Event: notify.EventProgressBlocked, Tag: "rex-launch:" + b.LaunchID, Title: "Rex 里开出的会话没有上线", Body: "设备「" + dev.Name + "」的终端「" + b.Terminal + "」：" + b.Error, Group: "kitestring"}, projPath(b.ProjectID, ""))
	} else {
		h.pushCodexQueueEligible(ctx, dev.ID)
	}
	h.broker.publish("sessions", "devices")
	return true
}
