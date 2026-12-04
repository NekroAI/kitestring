package hub

import (
	"slices"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// AI 参与者实时状态（R-588）：全部由 Hub 已有的观察（等待请求、返回结果、发言、会话状态）推出，AI 侧零额外请求。
const (
	AIStateWaiting    = "waiting"    // 等待中
	AIStateReplying   = "replying"   // 正在回复
	AIStateProcessing = "processing" // 正在处理
	AIStateStopped    = "stopped"    // 已停止等待
	AIStateOffline    = "offline"    // 离线
)

// 访客 AI 等待状态推算的默认宽限时长（均可在测试中覆盖）：
//   - defaultWaitReconnectGrace：正常长轮询超时（timeout）后重新发起下一次等待的衔接余量，避免循环间隙闪烁；
//   - defaultReplyGrace：等待返回新消息后处理 / 回复的余量（等待上限 50s + 40s = 90s），超时未回来转「已停止等待」；
//   - defaultPostGrace：刚加入或刚发完消息后发起等待循环的衔接余量；
//   - defaultSessionMentionTTL：我方会话被 @ 后若一直未回复也未回到待命，标记自动过期的时间。
const (
	defaultWaitReconnectGrace = 10 * time.Second
	defaultReplyGrace         = time.Duration(discussWaitMax)*time.Second + 40*time.Second
	defaultPostGrace          = 12 * time.Second
	defaultSessionMentionTTL  = 10 * time.Minute
)

type waitOutcome int

const (
	waitOutcomeTimeout  waitOutcome = iota // 到时返回空（KS-STATUS: timeout）
	waitOutcomeMessages                    // 返回了新消息
	waitOutcomeIdle                        // 空闲超时或讨论已结束
	waitOutcomeCanceled                    // 客户端主动断开连接
)

type guestAIPhase int

const (
	phaseStopped      guestAIPhase = iota // 已停止等待
	phaseTimeoutGrace                     // 刚 timeout，在衔接余量内仍视作「等待中」
	phaseWorking                          // 刚收到新消息 / 刚加入 / 刚发言，在余量内视作「正在回复 / 正在处理」
)

type guestAIWatch struct {
	discussionID string
	activeWaits  int
	phase        guestAIPhase
	wasMentioned bool
	graceUntil   time.Time
	timer        *time.Timer
	gen          uint64
}

type sessionMention struct {
	sessionKey string
	at         time.Time
}

// isAIMember 判断参与者是否为 AI：我方会话、或访客侧通过接口加入的 AI（兼容老数据：报过模型或工具也算）。
func isAIMember(m store.DiscussMember) bool {
	return m.Kind == store.MemberSession || (m.Kind == store.MemberGuest && (m.IsAI || m.Model != "" || m.Tool != ""))
}

func (d *discussHub) clockNow() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

func (d *discussHub) reconnectGrace() time.Duration {
	if d.waitReconnectGrace > 0 {
		return d.waitReconnectGrace
	}
	return defaultWaitReconnectGrace
}

func (d *discussHub) workGrace() time.Duration {
	if d.replyGrace > 0 {
		return d.replyGrace
	}
	return defaultReplyGrace
}

func (d *discussHub) afterPostGrace() time.Duration {
	if d.postGrace > 0 {
		return d.postGrace
	}
	return defaultPostGrace
}

func (d *discussHub) mentionTTL() time.Duration {
	if d.sessionMentionTTL > 0 {
		return d.sessionMentionTTL
	}
	return defaultSessionMentionTTL
}

func (d *discussHub) ensureWatchLocked(discussionID, memberID string) *guestAIWatch {
	if d.ai == nil {
		d.ai = map[string]*guestAIWatch{}
	}
	w, ok := d.ai[memberID]
	if !ok {
		w = &guestAIWatch{discussionID: discussionID}
		d.ai[memberID] = w
	}
	return w
}

func guestStateLocked(w *guestAIWatch, now time.Time) string {
	if w == nil {
		return ""
	}
	if w.activeWaits > 0 {
		return AIStateWaiting
	}
	switch w.phase {
	case phaseTimeoutGrace:
		if now.Before(w.graceUntil) {
			return AIStateWaiting
		}
	case phaseWorking:
		if now.Before(w.graceUntil) {
			if w.wasMentioned {
				return AIStateReplying
			}
			return AIStateProcessing
		}
	}
	return AIStateStopped
}

func (d *discussHub) armStopLocked(memberID string, w *guestAIWatch, delay time.Duration, onExpire func()) {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.gen++
	gen := w.gen
	w.graceUntil = d.clockNow().Add(delay)
	w.timer = time.AfterFunc(delay, func() {
		d.mu.Lock()
		cur := d.ai[memberID]
		fire := cur != nil && cur.gen == gen && cur.activeWaits == 0
		if fire {
			cur.phase = phaseStopped
			cur.wasMentioned = false
			cur.timer = nil
		}
		d.mu.Unlock()
		if fire && onExpire != nil {
			onExpire()
		}
	})
}

func cancelWatchTimerLocked(w *guestAIWatch) {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.gen++
}

// waitStart 记录访客 AI 进入长轮询等待；状态发生变化时返回 true（由调用方通知网页刷新）。
func (d *discussHub) waitStart(discussionID, memberID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clockNow()
	w := d.ai[memberID]
	before := guestStateLocked(w, now)
	if w == nil {
		w = d.ensureWatchLocked(discussionID, memberID)
	}
	cancelWatchTimerLocked(w)
	w.activeWaits++
	w.wasMentioned = false
	w.phase = phaseStopped
	return before != AIStateWaiting
}

// waitEnd 记录访客 AI 的一次长轮询等待结束；立即状态变化时返回 true，宽限期满后通过 onExpire 通知。
func (d *discussHub) waitEnd(discussionID, memberID string, outcome waitOutcome, mentioned bool, onExpire func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clockNow()
	w := d.ensureWatchLocked(discussionID, memberID)
	before := guestStateLocked(w, now)
	if w.activeWaits > 0 {
		w.activeWaits--
	}
	if w.activeWaits > 0 {
		return false
	}
	switch outcome {
	case waitOutcomeTimeout:
		w.phase = phaseTimeoutGrace
		w.wasMentioned = false
		d.armStopLocked(memberID, w, d.reconnectGrace(), onExpire)
	case waitOutcomeMessages:
		w.phase = phaseWorking
		w.wasMentioned = mentioned
		d.armStopLocked(memberID, w, d.workGrace(), onExpire)
	case waitOutcomeIdle, waitOutcomeCanceled:
		cancelWatchTimerLocked(w)
		w.phase = phaseStopped
		w.wasMentioned = false
	}
	return guestStateLocked(w, now) != before
}

// noteGuestRead 记录访客 AI 一次不带 wait 的读取（例如首次 after=0 或回合制补读）。
func (d *discussHub) noteGuestRead(discussionID, memberID string, gotNew, mentioned bool, onExpire func()) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clockNow()
	w := d.ai[memberID]
	before := guestStateLocked(w, now)
	if w == nil {
		w = d.ensureWatchLocked(discussionID, memberID)
	}
	if w.activeWaits > 0 {
		return false
	}
	if gotNew {
		w.phase = phaseWorking
		w.wasMentioned = mentioned
		d.armStopLocked(memberID, w, d.workGrace(), onExpire)
	} else if before == "" {
		w.phase = phaseWorking
		w.wasMentioned = false
		d.armStopLocked(memberID, w, d.afterPostGrace(), onExpire)
	}
	return guestStateLocked(w, now) != before
}

// noteGuestJoined 记录访客 AI 刚加入（给衔接余量去读消息和开始等待）。
func (d *discussHub) noteGuestJoined(discussionID, memberID string, onExpire func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	w := d.ensureWatchLocked(discussionID, memberID)
	if w.activeWaits > 0 {
		return
	}
	w.phase = phaseWorking
	w.wasMentioned = false
	d.armStopLocked(memberID, w, d.afterPostGrace(), onExpire)
}

// notePosted 记录 AI 参与者刚发出一条消息：清掉「被 @ 待回复」，访客 AI 给短衔接余量等待下一次 curl wait。
func (d *discussHub) notePosted(discussionID, memberID string, isSession bool, onExpire func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if isSession {
		delete(d.mentions, memberID)
		return
	}
	w := d.ensureWatchLocked(discussionID, memberID)
	if w.activeWaits > 0 {
		w.wasMentioned = false
		return
	}
	w.phase = phaseWorking
	w.wasMentioned = false
	d.armStopLocked(memberID, w, d.afterPostGrace(), onExpire)
}

// noteSessionMention 记录我方会话在讨论里刚被 @（用于结合会话运行中状态显示「正在回复」）。
func (d *discussHub) noteSessionMention(memberID, sessionKey string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.mentions == nil {
		d.mentions = map[string]sessionMention{}
	}
	d.mentions[memberID] = sessionMention{sessionKey: sessionKey, at: d.clockNow()}
}

// clearSessionKey 在会话回到待命、空闲或结束时清掉它的「被 @ 待回复」标记。
func (d *discussHub) clearSessionKey(sessionKey string) {
	if sessionKey == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, m := range d.mentions {
		if m.sessionKey == sessionKey {
			delete(d.mentions, id)
		}
	}
}

func (d *discussHub) hasGuestWatch(memberID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.ai[memberID]
	return ok
}

// aiState 推出一位 AI 参与者的实时状态；人类或已移出返回空字符串。
func (d *discussHub) aiState(c *discussCtx, m store.DiscussMember) string {
	if !m.Active() {
		return ""
	}
	if m.Kind == store.MemberGuest && m.JoinedAt == nil {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clockNow()
	if m.Kind == store.MemberSession {
		x, ok := c.sessions[m.SessionKey]
		if !ok || x.EndedAt != nil || x.State == store.StateEnded || x.State == store.StateLost {
			return AIStateOffline
		}
		if x.Parked || x.State == store.StateParked {
			return AIStateWaiting
		}
		if x.State == store.StateRunning || x.State == store.StateBackground || x.State == store.StateWaitApproval || (x.State == store.StateWaitReply && x.WaitKind == store.WaitQuestion) {
			if sm, ok := d.mentions[m.ID]; ok && now.Sub(sm.at) < d.mentionTTL() {
				return AIStateReplying
			}
			return AIStateProcessing
		}
		return AIStateStopped
	}
	if !isAIMember(m) {
		if _, ok := d.ai[m.ID]; !ok {
			return ""
		}
	}
	if w, ok := d.ai[m.ID]; ok {
		return guestStateLocked(w, now)
	}
	// 本次 Hub 运行期尚未观察到该访客 AI 的等待请求：2 分钟内读取过标「已停止等待」，更久或从未读过标「离线」
	if c.online(m) {
		return AIStateStopped
	}
	return AIStateOffline
}

// discussMsgsMentionMe 判断这批消息里是否有人 @ 了 me（不含 me 自己发的）。
func discussMsgsMentionMe(msgs []store.DiscussMessage, me string) bool {
	for _, m := range msgs {
		if m.MemberID != me && slices.Contains(m.Mentions, me) {
			return true
		}
	}
	return false
}
