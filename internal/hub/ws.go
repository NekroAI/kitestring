package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// deviceConn 是一条 daemon 的 WebSocket 连接；写操作串行化到 out 通道。
type deviceConn struct {
	dev       store.Device
	out       chan protocol.Envelope
	done      <-chan struct{}
	cancel    context.CancelFunc
	pushMu        sync.Mutex // 决策全集「查库 → 下发」串行（R-413）
	helloMu       sync.Mutex
	helloSeen     bool
	awaitingHello bool
	caps          map[string]bool
}

func (c *deviceConn) setCaps(caps []string) bool {
	m := make(map[string]bool, len(caps))
	for _, cap := range caps {
		if cap != "" {
			m[cap] = true
		}
	}
	c.helloMu.Lock()
	wasAwaiting := c.awaitingHello && !c.helloSeen
	c.helloSeen = true
	c.awaitingHello = false
	c.caps = m
	c.helloMu.Unlock()
	return wasAwaiting
}

func (c *deviceConn) isAwaitingHello() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.awaitingHello && !c.helloSeen
}

func (c *deviceConn) clearAwaitingHello() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	if !c.awaitingHello || c.helloSeen {
		return false
	}
	c.awaitingHello = false
	return true
}

// supportsWakeSession 判断该连接上的 daemon 是否支持 MsgWakeSession（R-470）：
// 已收到 MsgHello 且未声明 CapWakeSession 视为旧版 daemon，立即返回 false 避免 Hub 同步空等超时。
func (c *deviceConn) supportsWakeSession() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	if !c.helloSeen {
		return true
	}
	return c.caps[protocol.CapWakeSession]
}

// supportsKillSession 判断该连接上的 daemon 是否支持远程结束会话进程（R-592）。
func (c *deviceConn) supportsKillSession() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	if !c.helloSeen {
		return true
	}
	return c.caps[protocol.CapKillSession]
}

// supportsManagedEnd 判断该连接上的 daemon 是否支持直接结束纸鸢开的托管会话（R-656）。
func (c *deviceConn) supportsManagedEnd() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	return c.helloSeen && c.caps[protocol.CapManagedEnd]
}

// supportsAutoSession 判断该连接上的 daemon 是否支持工具检测、目录扫描与跨设备自动开新会话（R-627）。
func (c *deviceConn) supportsAutoSession() bool {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	if !c.helloSeen {
		return false
	}
	return c.caps[protocol.CapAutoSession]
}

func (c *deviceConn) send(e protocol.Envelope) {
	select {
	case <-c.done:
	case c.out <- e:
	default: // 发送队列满说明连接已不健康，丢弃；重连后会全量重推
	}
}

// serveDeviceWS 处理 daemon 的长连接：上行事件与送达回执，下行回执、决策与配置。
func (h *Hub) serveDeviceWS(w http.ResponseWriter, r *http.Request) {
	dev, ok := deviceFrom(r.Context())
	if !ok {
		http.Error(w, "未授权", http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := &deviceConn{dev: dev, out: make(chan protocol.Envelope, 64), done: ctx.Done(), cancel: cancel, awaitingHello: true}
	helloFallback := time.AfterFunc(time.Second, func() {
		if !c.clearAwaitingHello() {
			return
		}
		fctx, fcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer fcancel()
		h.pushDecisions(fctx, c.dev.ID)
	})
	defer helloFallback.Stop()
	h.mu.Lock()
	if old := h.conns[dev.ID]; old != nil {
		old.cancel() // 同一设备的新连接顶替旧连接
	}
	h.conns[dev.ID] = c
	if t := h.lostTmr[dev.ID]; t != nil {
		t.Stop()
		delete(h.lostTmr, dev.ID)
	}
	h.mu.Unlock()
	h.log.Info("设备已连接", "device", dev.Name)

	go func() {
		ping := time.NewTicker(devicePingEvery)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-c.out:
				wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
				// 下行内容（答复、团队消息……）里出现的已知凭据值同样隐去（R-295）
				b, err := json.Marshal(e)
				if err == nil {
					err = ws.Write(wctx, websocket.MessageText, h.redactBytes(b))
				}
				wcancel()
				if err != nil {
					cancel()
					return
				}
			case <-ping.C:
				pctx, pcancel := context.WithTimeout(ctx, devicePongWait)
				err := ws.Ping(pctx)
				pcancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	// 读循环只管收消息，处理交给下面的处理协程（R-374）：处理要读写数据库，数据库慢时会卡住；
	// 读循环一停，daemon 回的 Pong 就没人收，写协程的 Ping 10 秒等不到回应就断开连接，事件处理到一半被取消，重连后又重来。
	// 处理用不随连接取消的 context：连接断了，正在处理的那条照样做完，不留半截状态；还没轮到的丢掉，daemon 会重发没回执的。
	inbox := make(chan protocol.Envelope, deviceInbox)
	worked := make(chan struct{})
	go func() {
		defer close(worked)
		pctx := context.WithoutCancel(ctx)
		h.deviceHello(pctx, c)
		for e := range inbox {
			if ctx.Err() != nil {
				continue
			}
			mctx, mcancel := context.WithTimeout(pctx, deviceMsgTimeout)
			h.handleDeviceMsg(mctx, c, e)
			mcancel()
		}
	}()

	for {
		var e protocol.Envelope
		if err := wsjson.Read(ctx, ws, &e); err != nil {
			break
		}
		select {
		case inbox <- e:
		default: // 积压太多：丢掉这条，daemon 没收到回执会重发
			h.log.Warn("设备消息积压，丢弃一条待重发", "device", dev.Name, "type", e.Type)
		}
	}
	cancel()
	close(inbox)
	ws.Close(websocket.StatusNormalClosure, "")
	h.deviceGone(c)
	<-worked
}

// deviceInbox 是每条设备连接待处理消息的上限；deviceMsgTimeout 是单条消息最长处理时间（R-374）。
const (
	deviceInbox      = 256
	deviceMsgTimeout = 2 * time.Minute
)

// 每 devicePingEvery 发一次 Ping，devicePongWait 内收不到 Pong 就断开（测试里调短）。
var (
	devicePingEvery = 20 * time.Second
	devicePongWait  = 10 * time.Second
)

// deviceHello：设备刚连上时下发配置、待注入决策、身份、终端实例和身份提示词。
func (h *Hub) deviceHello(ctx context.Context, c *deviceConn) {
	if s, err := h.Settings(ctx); err == nil {
		dev := c.dev
		if fresh, err := h.store.GetDevice(ctx, c.dev.ID); err == nil {
			dev = fresh
		}
		cfg := h.deviceConfigFor(ctx, s, dev)
		c.send(protocol.Envelope{Type: protocol.MsgConfig, Config: &cfg})
	}
	if !c.isAwaitingHello() {
		h.pushDecisions(ctx, c.dev.ID)
	}
	h.pushRoles(ctx, c.dev.ID)
	h.pushKeepOnline(ctx, c.dev.ID)
	h.pushInstances(ctx, c.dev.ID)
	h.pushRolePrompts(ctx, c)
	h.pushCodexQueueEligible(ctx, c.dev.ID)
	h.pushCompactEligible(ctx, c.dev.ID)
}

func (h *Hub) handleDeviceMsg(ctx context.Context, c *deviceConn, e protocol.Envelope) {
	switch e.Type {
	case protocol.MsgHello:
		var wasAwaiting bool
		if e.Hello != nil {
			wasAwaiting = c.setCaps(e.Hello.Capabilities)
		} else {
			wasAwaiting = c.setCaps(nil)
		}
		if err := h.store.SetDeviceOnline(ctx, c.dev.ID, true, e.Hello); err != nil {
			h.log.Warn("更新设备信息失败", "err", err)
		}
		if wasAwaiting {
			h.pushDecisions(ctx, c.dev.ID)
		}
		h.pushCodexQueueEligible(ctx, c.dev.ID)
		h.pushCompactEligible(ctx, c.dev.ID)
		h.dismissPush("", notify.EventDeviceLost, pushTagDeviceLost(c.dev.ID))
		h.broker.publish("devices", "sessions")
	case protocol.MsgAccel:
		if e.Accel != nil {
			if err := h.store.SetDeviceAccel(ctx, c.dev.ID, e.Accel); err != nil {
				h.log.Warn("更新设备加速地址状态失败", "device", c.dev.Name, "err", err)
				return
			}
			h.broker.publish("devices")
		}
	case protocol.MsgAgyQuota:
		if e.AgyQuota != nil {
			h.mu.Lock()
			h.agyQuota[c.dev.ID] = e.AgyQuota
			h.mu.Unlock()
			h.broker.publish("devices")
		}
	case protocol.MsgDeviceTools:
		if len(e.DeviceTools) > 0 {
			if err := h.store.SetDeviceToolsInfo(ctx, c.dev.ID, e.DeviceTools); err != nil {
				h.log.Warn("更新设备工具快照失败", "device", c.dev.Name, "err", err)
			}
			h.pushCodexQueueEligible(ctx, c.dev.ID)
			h.pushCompactEligible(ctx, c.dev.ID)
			h.notifyToolProbes(c.dev.ID, e.DeviceTools)
			h.broker.publish("devices")
		}
	case protocol.MsgDeviceRex:
		if e.DeviceRex != nil {
			h.handleDeviceRex(ctx, c.dev, e.DeviceRex)
		}
	case protocol.MsgLaunchBound:
		if e.LaunchBound != nil {
			b := *e.LaunchBound
			if b.ReqID == b.LaunchID && h.ownsRexStart(c.dev.ID, b.ReqID) && h.handleLaunchBound(ctx, c.dev, b) && b.OK {
				h.pushCodexQueueEligible(ctx, c.dev.ID)
				c.send(protocol.Envelope{Type: protocol.MsgLaunchAck, Ack: []string{b.LaunchID}})
			}
		}
	case protocol.MsgCodexQueueResult:
		if e.CodexQueueResult != nil {
			res := *e.CodexQueueResult
			if h.handleCodexQueueResult(ctx, c.dev, res) {
				ackKey := res.WakeID
				if c.supportsCodexQueueStatusAck() && res.Status != "" {
					ackKey = res.WakeID + ":" + res.Status
				}
				c.send(protocol.Envelope{Type: protocol.MsgCodexQueueAck, Ack: []string{ackKey}})
			}
		}
	case protocol.MsgCompactCap:
		h.handleCompactCaps(c.dev, e.CompactCaps)
		h.pushCompactEligible(ctx, c.dev.ID)
	case protocol.MsgCompactAck:
		if e.CompactAck != nil {
			h.handleCompactAck(c.dev, *e.CompactAck)
		}
	case protocol.MsgCompactResult:
		if e.CompactResult != nil {
			res := *e.CompactResult
			if h.handleCompactResult(ctx, c.dev, res) {
				c.send(protocol.Envelope{Type: protocol.MsgCompactResultAck, Ack: []string{res.RequestID + ":" + res.Status}})
			}
		}
	case protocol.MsgStartResult:
		if e.StartResult != nil {
			if h.validStartSender(c.dev.ID, *e.StartResult) {
				h.startDone(*e.StartResult)
			}
		}
	case protocol.MsgProbeDirsResult:
		if e.ProbeDirsResult != nil {
			h.dirProbeDone(*e.ProbeDirsResult)
		}
	case protocol.MsgPermRequest:
		if e.PermRequest != nil {
			h.handlePermRequest(ctx, c.dev, *e.PermRequest)
		}
	case protocol.MsgRoute:
		if e.Route != nil {
			if err := h.store.SetDeviceRouteStatus(ctx, c.dev.ID, e.Route); err != nil {
				h.log.Warn("更新设备主地址状态失败", "device", c.dev.Name, "err", err)
				return
			}
			h.broker.publish("devices")
		}
	case protocol.MsgEvents:
		acks := make([]string, 0, len(e.Events))
		for _, ev := range e.Events {
			if err := h.ingest(ctx, c.dev, ev); err != nil {
				h.log.Warn("处理事件失败", "device", c.dev.Name, "event", ev.Name, "err", err)
				continue // 不 ack，daemon 会重传
			}
			acks = append(acks, ev.ID)
		}
		_ = h.store.SetDeviceOnline(ctx, c.dev.ID, true, nil)
		c.send(protocol.Envelope{Type: protocol.MsgAck, Ack: acks})
	case protocol.MsgOrphans:
		h.setOrphans(c.dev.ID, e.Orphans)
	case protocol.MsgLostAlive:
		h.restoreLost(ctx, c.dev, e.LostAlive)
	case protocol.MsgManagedCheck:
		h.checkManagedEnded(ctx, c, e.ManagedKeys)
	case protocol.MsgUsage:
		ctxOK := true
		if len(e.Contexts) > 0 {
			anyChanged := false
			for _, sc := range e.Contexts {
				if changed, err := h.store.UpdateSessionContext(ctx, sc.Key, sc.Used, sc.Max, sc.Model); err != nil {
					h.log.Warn("同步实时上下文占用失败", "session", sc.Key, "err", err)
					ctxOK = false
				} else if changed {
					h.sessionChanged(sc.Key)
					anyChanged = true
				}
			}
			if anyChanged {
				h.broker.publish("sessions")
			}
		}
		usageOK := true
		if len(e.Usage) > 0 || len(e.Colds) > 0 {
			usageOK = h.laneUsage(ctx, c.dev.ID, e.Usage, e.Colds)
		}
		if len(e.Agents) > 0 {
			if err := h.store.ApplyAgentMeta(ctx, e.Agents, time.Now()); err != nil {
				h.log.Warn("记录子任务派发信息失败", "err", err)
				usageOK = false
			}
		}
		if e.Batch != "" && ctxOK && usageOK {
			c.send(protocol.Envelope{Type: protocol.MsgUsageAck, Ack: []string{e.Batch}})
		}
	case protocol.MsgShells:
		if h.laneShells(ctx, c.dev.ID, e.Shells) && e.Batch != "" {
			c.send(protocol.Envelope{Type: protocol.MsgShellsAck, Ack: []string{e.Batch}})
		}
	case protocol.MsgStopResult:
		if e.StopResult != nil {
			h.stopDone(*e.StopResult)
		}
	case protocol.MsgKillResult:
		if e.KillResult != nil {
			h.killDone(*e.KillResult)
		}
	case protocol.MsgGitResult:
		if e.GitResult != nil {
			h.gitDone(*e.GitResult)
		}
	case protocol.MsgDelivered:
		changed := false
		changedKeys := map[string]bool{}
		for _, d := range e.Delivered {
			ok, err := h.store.MarkDelivered(ctx, d.DecisionID, d.SessionKey, d.TurnID, d.Time)
			if err != nil {
				h.log.Warn("标记决策已接收失败", "err", err)
				continue
			}
			if ok {
				changed = true
				changedKeys[d.SessionKey] = true
			}
		}
		if changed {
			h.broker.publish("decisions", "sessions")
			for k := range changedKeys {
				h.broker.publishSessionMsg(SessionMsgPush{SessionKey: k, Kind: "sync"})
			}
			h.pushDecisions(ctx, c.dev.ID)
		}
		// 回执放在新全集之后（R-413）：daemon 先收到「已送达」的全集再删本地回执，回执还在时收到的旧全集不会被当成重置
		c.send(protocol.Envelope{Type: protocol.MsgAck, Ack: deliveryIDs(e.Delivered)})
	}
}

func deliveryIDs(ds []protocol.Delivery) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = "delivered:" + d.DecisionID
	}
	return out
}

// deviceGone 在连接断开后进入宽限期，超时仍未重连则标记设备离线、会话失联。
func (h *Hub) deviceGone(c *deviceConn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.conns[c.dev.ID] != c {
		return // 已被新连接顶替
	}
	delete(h.conns, c.dev.ID)
	h.log.Info("设备已断开", "device", c.dev.Name)
	h.scheduleLostLocked(c.dev)
	go h.clearCompactCapsForDevice(c.dev.ID)
}

// scheduleLostLocked 启动失联计时器，调用方须持有 h.mu。
func (h *Hub) scheduleLostLocked(dev store.Device) {
	if t := h.lostTmr[dev.ID]; t != nil {
		t.Stop()
	}
	h.lostTmr[dev.ID] = time.AfterFunc(lostGrace, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h.mu.Lock()
		_, back := h.conns[dev.ID]
		delete(h.lostTmr, dev.ID)
		h.mu.Unlock()
		if back {
			return
		}
		_ = h.store.SetDeviceOnline(ctx, dev.ID, false, nil)
		keys, err := h.store.MarkDeviceLost(ctx, dev.ID)
		if err != nil {
			h.log.Warn("标记失联失败", "err", err)
		}
		h.closePendingToolPermsForDevice(ctx, dev.ID)
		h.broker.publish("devices", "sessions")
		if len(keys) > 0 {
			h.sendNotify("", notify.Message{Event: notify.EventDeviceLost, Tag: pushTagDeviceLost(dev.ID), Title: pushDeviceLostTitle(dev.Name), Body: pushDeviceLostBody, Group: "kitestring"}, projPath("", ""))
		}
	})
}

// restoreLost：设备重新连接后核对仍在的失联会话，恢复成失联前的状态（R-674）。
// 进程已不在的由 daemon 补发 SessionEnd（reason = lost_gone）走事件收掉；判断不了的 daemon 不回，保持失联。
func (h *Hub) restoreLost(ctx context.Context, dev store.Device, keys []string) {
	if len(keys) == 0 {
		return
	}
	done, err := h.store.RestoreLost(ctx, dev.ID, keys)
	if err != nil {
		h.log.Warn("恢复失联会话失败", "device", dev.Name, "err", err)
	}
	if len(done) == 0 {
		return
	}
	h.log.Info("设备重新连接，失联会话仍在，已恢复", "device", dev.Name, "sessions", done)
	for _, k := range done {
		h.sessionChanged(k)
	}
	h.broker.publish("sessions")
}

// checkManagedEnded：daemon 重启后接回了托管会话，回它其中 Hub 已记为结束的（R-677）。
// 只回明确记为已结束的；没有记录或还没结束的不回，daemon 照常保留。
func (h *Hub) checkManagedEnded(ctx context.Context, c *deviceConn, keys []string) {
	if len(keys) == 0 {
		return
	}
	ended, err := h.store.EndedSessionKeys(ctx, c.dev.ID, keys)
	if err != nil {
		h.log.Warn("核对托管会话是否已结束失败", "device", c.dev.Name, "err", err)
		return
	}
	if len(ended) > 0 {
		h.log.Info("设备接回的托管会话已记为结束，通知设备收掉", "device", c.dev.Name, "sessions", ended)
	}
	c.send(protocol.Envelope{Type: protocol.MsgManagedEnded, ManagedKeys: ended})
}

// fillAgyQuota 把各设备最近上报的 Antigravity 剩余额度填进设备列表（R-626）。
func (h *Hub) fillAgyQuota(devs []store.Device) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range devs {
		if q := h.agyQuota[devs[i].ID]; q != nil {
			devs[i].AgyQuota = q
		}
	}
}
