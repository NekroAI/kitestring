package hub

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 无进展（R-679，与 R-665 合成一套，和会话卡住巡查同一个定时器）：
//
// 一、需求无进展：进行中需求的处理会话（关联的开发等处理身份；同时关联了别的处理会话时主调度不算）全部没在做，持续 15 秒即记下；
//    停在待命（挂着 ks wait，但没有运行中的后台命令或子任务）的放宽到 10 分钟——开发常在待命里等远端作业或别人的回复，短暂待命不算停。
//   - 在做：这一轮还在跑（含模型出字、思考、跑前台命令）、后台运行、等待授权 / 回答（这两种进用户「待处理」，不提醒主调度），
//     或还有后台命令、子任务在运行（ks wait 不算后台命令）。一条需求关联多个会话时，有一个在做就算在做。
//   - 在等别人，不算没在做：需求或会话有待用户答复的决策；会话向主调度、主助理提的问题还没收到回复；
//     用户正亲自和会话对话（用户发起的一轮结束后 10 分钟内）。
//   - 一轮结束没待命、待命但没有在运行的命令或子任务、失联、已结束、已下线，都算没在做。
//   - 提醒需求所在项目（会话在别的项目也是）的主调度（要动手档，能收到的才发；被判无进展的会话自己不收）；主调度收不到时改提醒主助理；
//     都收不到时进用户「待处理」并推送一次。之后每 10 分钟仍无进展再提醒一次；连续提醒 3 次仍无进展、又没人暂停时同时进「待处理」。
//     主调度、主助理可以写理由暂停对这个会话的提醒，会话状态一变暂停自动作废。订阅者（含跨项目订阅的）收到只告知。
//   - 会话恢复：记下恢复时间（网页短时显示「已恢复」）、还没送达的提醒关掉、已送达的补一句已恢复、「待处理」里的告警消失。
//   - 记录期间 R-537「进行中无会话处理」不再另提醒，R-665 的长时间空闲 / 上下文超限也不再盯这些处理会话。
//
// 二、主调度、主助理自己停下：既没在运行也没待命（且不在等别人），持续 15 秒即算；主调度停了提醒主助理，主助理停了提醒主调度，
//    都收不到时进「待处理」。每 10 分钟再提醒，3 次后同时进「待处理」，可暂停。记在会话 stuck_kind = idle 上（网页标「无进展」）。
//
// 三、项目停滞：项目有待开始或进行中的需求，却超过 10 分钟没有任何会话在干活（项目里的会话和这些需求的处理会话都算），
//    项目也不在等用户（没有待答复的决策），即使主调度在待命也唤醒主调度；主调度不在时提醒主助理，都不在时进「待处理」。
//    已有需求无进展记录或主调度停下记录的项目不另提醒。记录只在内存里，重启后重新计时。

var (
	stallAfter         = 15 * time.Second // 持续这么久没在做才算无进展（防抖）
	stallParkedAfter   = 10 * time.Minute // 停在待命（挂着 ks wait、没有运行中的命令或子任务）持续这么久才算无进展
	stallRepeat        = 10 * time.Minute // 仍无进展时再提醒的间隔
	stallShowRecovered = 10 * time.Minute // 恢复后网页显示「已恢复」的时长
	stallUserTalk      = 10 * time.Minute // 用户亲自发起的一轮结束后这段时间内算在和用户对话
	stagnantAfter      = 10 * time.Minute // 项目没有会话在干活超过这么久算停滞
)

const (
	stallEscalate = 3 // 连续提醒这么多次仍无进展，同时进用户「待处理」

	stallQ      = "需求无进展"
	leadStopQ   = "主调度或主助理停下"
	stagnantQ   = "项目无进展"
	stallClosed = "已恢复，提醒不再送"
)

func stallAlertKey(reqID string) string  { return "stall:" + reqID }
func stagnantAlertKey(pid string) string { return "stagnant:" + pid }

// stagnantRec 是项目停滞的内存记录。
type stagnantRec struct {
	since  time.Time
	toldAt time.Time
	told   int
	user   bool
}

// sessionWorking：会话此刻在做——这一轮在跑、后台运行、等授权 / 回答，或还有后台命令、子任务在运行。
func sessionWorking(x store.Session, now time.Time) bool {
	if x.State == store.StateEnded || x.State == store.StateLost {
		return false
	}
	if x.AvailabilityAt(now) == store.AvailBusy {
		return true
	}
	return len(x.Tasks) > 0
}

// stallWhyOf：没在做的会话停在哪。
func stallWhyOf(x store.Session, now time.Time) string {
	switch {
	case x.State == store.StateEnded:
		return store.StallEnded
	case x.State == store.StateLost:
		return store.StallLost
	case x.OfflineAt != nil || x.StoppedAt != nil || x.RetiredAt != nil:
		return store.StallOffline
	case x.AvailabilityAt(now) == store.AvailStandby:
		return store.StallParked
	}
	return store.StallReply
}

// stopSince：会话最近一次停下（没在做）的起点：已结束取结束时间，否则取状态起点和最近活动的较晚者。
func stopSince(x store.Session) time.Time {
	if x.State == store.StateEnded && x.EndedAt != nil {
		return *x.EndedAt
	}
	t := x.StateSince
	if x.LastActiveAt.After(t) {
		t = x.LastActiveAt
	}
	return t
}

// waitingOthers：会话停着但在等别人——等用户授权 / 回答、用户正亲自和它对话、它提的决策待答复、它问主调度或主助理的话还没回。
func (h *Hub) waitingOthers(ctx context.Context, x store.Session, now, since time.Time) bool {
	if x.State == store.StateEnded || x.State == store.StateLost {
		return false
	}
	if x.State == store.StateWaitApproval || (x.State == store.StateWaitReply && x.WaitKind == store.WaitQuestion) {
		return true
	}
	if x.LastUserInputAt != nil && !x.LastUserInputAt.Before(since.Add(-2*time.Hour)) && now.Sub(since) < stallUserTalk {
		return true
	}
	ok, err := h.store.AwaitingReply(ctx, x.Key, since.Add(-12*time.Hour))
	return err == nil && ok
}

// stallHandlers：需求的处理会话。同时关联了开发等其他处理会话时，主调度只管派活，不算（与网页 ownership.tsx 一致）。
func stallHandlers(r store.Requirement, sess map[string]*store.Session) []store.Session {
	var hs, pms []store.Session
	for _, k := range r.Sessions {
		s := sess[k]
		if s == nil || s.Background || !isHandlingRole(s.Role) {
			continue
		}
		if s.Role == roles.PM {
			pms = append(pms, *s)
		} else {
			hs = append(hs, *s)
		}
	}
	if len(hs) == 0 {
		return pms
	}
	return hs
}

// reqStalled 判断需求此刻是否无进展（不看防抖）；是时返回最近停下的那个会话和它停下的时间。
func (h *Hub) reqStalled(ctx context.Context, r store.Requirement, hs []store.Session, now time.Time) (bool, store.Session, time.Time) {
	if len(hs) == 0 || r.PendingDecisions > 0 {
		return false, store.Session{}, time.Time{}
	}
	for _, x := range hs {
		if sessionWorking(x, now) {
			return false, store.Session{}, time.Time{}
		}
	}
	var rep store.Session
	var since time.Time
	for _, x := range hs {
		s := stopSince(x)
		if h.waitingOthers(ctx, x, now, s) {
			return false, store.Session{}, time.Time{}
		}
		if s.After(since) || rep.Key == "" {
			rep, since = x, s
		}
	}
	return true, rep, since
}

// noProgressSweep 跑需求无进展、主调度主助理停下、项目停滞三项巡查。由 stuckSweep 在持锁时调用。
// 返回进行中需求的处理会话集合（R-665 不再盯它们）和本轮是否有变化。
func (h *Hub) noProgressSweep(ctx context.Context, now time.Time, live []store.Session, reqs []store.Requirement) (map[string]bool, bool) {
	handlers := map[string]bool{}
	changed := false
	mutes, _ := h.store.StallMutes(ctx)
	if mutes == nil {
		mutes = map[string]store.StallMute{}
	}

	keySet := map[string]bool{}
	var keys []string
	for _, r := range reqs {
		for _, k := range r.Sessions {
			if k != "" && !keySet[k] {
				keySet[k] = true
				keys = append(keys, k)
			}
		}
	}
	sess := map[string]*store.Session{}
	if len(keys) > 0 {
		if m, err := h.store.GetSessions(ctx, keys); err == nil {
			sess = m
		} else {
			h.log.Warn("巡查需求无进展：查处理会话失败", "err", err)
			return handlers, false
		}
	}
	// 暂停只在会话状态没变时有效
	valid := func(x store.Session) (store.StallMute, bool) {
		m, ok := mutes[x.Key]
		if !ok {
			return m, false
		}
		if !m.Valid(x) {
			_ = h.store.ClearStallMute(ctx, x.Key)
			delete(mutes, x.Key)
			return m, false
		}
		return m, true
	}

	busyProj := map[string]bool{} // 有处理会话在做的需求所在项目（跨项目的处理会话也算那个项目在推进）
	stalledProj := map[string]bool{}
	marked := map[string]time.Time{} // 无进展需求的处理会话 → 无进展起点
	inProgress := map[string]bool{}
	for _, r := range reqs {
		inProgress[r.ID] = true
		hs := stallHandlers(r, sess)
		for _, x := range hs {
			handlers[x.Key] = true
			if sessionWorking(x, now) {
				busyProj[r.ProjectID] = true
			}
		}
		stalled, rep, since := h.reqStalled(ctx, r, hs, now)
		if !stalled {
			if r.Stall.Active() {
				h.stallRecover(ctx, r, now, true)
				changed = true
			} else if r.Stall != nil && r.Stall.RecoveredAt != nil && now.Sub(*r.Stall.RecoveredAt) >= stallShowRecovered {
				_ = h.store.SetReqStall(ctx, r.ID, nil)
				changed = true
			}
			continue
		}
		rec := r.Stall
		if !rec.Active() {
			after := stallAfter
			if stallWhyOf(rep, now) == store.StallParked || h.sessionQueueReachable(ctx, rep, now) {
				after = stallParkedAfter // 待命或合格的队列唤醒空闲：放宽到 10 分钟
			}
			if now.Sub(since) < after {
				continue // 防抖：没在做还不到 15 秒（待命 / 队列空闲的不到 10 分钟）
			}
			rec = &store.ReqStall{Since: since}
		}
		pname := ""
		if rep.ProjectID != "" && rep.ProjectID != r.ProjectID {
			pname = rep.ProjectName
			if pname == "" {
				pname = h.projectName(ctx, rep.ProjectID)
			}
		}
		rec.Session, rec.Name, rec.Role, rec.ProjectID, rec.ProjectName, rec.Why = rep.Key, rep.DisplayName(), rep.Role, rep.ProjectID, pname, stallWhyOf(rep, now)
		m, muted := valid(rep)
		rec.MutedBy, rec.MuteReason = "", ""
		if muted {
			rec.MutedBy, rec.MuteReason = m.ByRole, m.Reason
		}
		first := rec.ToldAt == nil
		if !muted && (first || now.Sub(*rec.ToldAt) >= stallRepeat) {
			h.stallNotify(ctx, r, rec, rep, hs, first, now)
		}
		if err := h.store.SetReqStall(ctx, r.ID, rec); err != nil {
			h.log.Warn("记下需求无进展失败", "err", err, "req", r.Code)
		}
		changed = true
		stalledProj[r.ProjectID] = true
		for _, x := range hs {
			if t, ok := marked[x.Key]; !ok || rec.Since.Before(t) {
				marked[x.Key] = rec.Since
			}
		}
	}
	// 状态已离开进行中的需求：记录直接清掉（状态变化另有通知），提醒和告警收回
	if list, err := h.store.StallRequirements(ctx); err == nil {
		for _, r := range list {
			if !inProgress[r.ID] {
				h.stallRecover(ctx, r, now, false)
				changed = true
			}
		}
	}
	// 会话卡上的「无进展」：无进展需求的处理会话记 stalled；不再是的清掉
	for k, since := range marked {
		x := sess[k]
		if x == nil {
			continue
		}
		if x.StuckKind != store.StuckStalled || x.StuckAt == nil || !x.StuckAt.Equal(since) {
			if x.StuckKind != "" && x.StuckKind != store.StuckStalled {
				h.stuckRecover(ctx, *x) // R-665 的旧记录作废，并入无进展
			}
			if err := h.store.SetSessionStuck(ctx, k, store.StuckStalled, since); err == nil {
				changed = true
			}
		}
	}
	if stuckKeys, err := h.store.StuckSessionKeys(ctx); err == nil {
		for _, k := range stuckKeys {
			if _, ok := marked[k]; ok {
				continue
			}
			if x, err := h.store.GetSession(ctx, k); err == nil && x.StuckKind == store.StuckStalled {
				if ok, _ := h.store.ClearSessionStuck(ctx, k); ok {
					changed = true
				}
			}
		}
	}

	// 二、主调度、主助理自己停下
	leadStopped := map[string]bool{}
	for _, x := range live {
		if x.Background || x.ProjectID == "" || (x.Role != roles.PM && x.Role != roles.Aide) || handlers[x.Key] {
			continue
		}
		if sessionWorking(x, now) {
			busyProj[x.ProjectID] = true
		}
		if x.StuckKind == store.StuckContext {
			continue // 上下文超限由 R-665 提醒，不重复
		}
		stopped, since := h.leadStopped(ctx, x, now)
		if !stopped {
			if x.StuckKind == store.StuckIdle && h.stuckRecover(ctx, x) {
				changed = true
			}
			continue
		}
		leadStopped[x.ProjectID] = true
		// 提醒后又跑过一轮再停下：算新的一次
		if x.StuckKind == store.StuckIdle && x.StuckAt != nil && since.After(*x.StuckAt) {
			h.stuckRecover(ctx, x)
			x.StuckKind, x.StuckAt = "", nil
		}
		if _, muted := valid(x); muted {
			continue
		}
		if x.StuckKind == store.StuckIdle && x.StuckAt != nil && now.Sub(*x.StuckAt) < stallRepeat {
			continue
		}
		if x.StuckKind != "" && x.StuckKind != store.StuckIdle {
			h.stuckRecover(ctx, x)
		}
		if err := h.store.SetSessionStuck(ctx, x.Key, store.StuckIdle, now); err != nil {
			continue
		}
		changed = true
		h.leadNotify(ctx, x, now.Sub(since), now)
	}

	// 三、项目停滞
	if h.stagnantProjects(ctx, now, live, busyProj, stalledProj, leadStopped) {
		changed = true
	}
	return handlers, changed
}

// leadStopped：主调度 / 主助理既没在运行也没待命、不在等别人，持续 30 秒以上。
func (h *Hub) leadStopped(ctx context.Context, x store.Session, now time.Time) (bool, time.Time) {
	if !presenceOnline(x) || x.AvailabilityAt(now) != store.AvailOnline || len(x.Tasks) > 0 {
		return false, time.Time{}
	}
	if h.sessionQueueReachable(ctx, x, now) {
		return false, time.Time{}
	}
	since := x.StateSince
	if x.CodexWaitExpired(now) && x.ParkedUntil.After(since) {
		since = *x.ParkedUntil
	}
	if since.IsZero() || now.Sub(since) < stallAfter {
		return false, time.Time{}
	}
	if h.waitingOthers(ctx, x, now, since) {
		return false, time.Time{}
	}
	return true, since
}

// leadReachable 返回项目里能收到提醒的主调度 / 主助理会话键（待命或运行中），skip 是被提醒的那个会话。
func (h *Hub) leadReachable(ctx context.Context, projectID, role, skip string, now time.Time) string {
	k := h.onlineRole(ctx, projectID, role)
	if k == "" || k == skip {
		return ""
	}
	x, err := h.store.GetSession(ctx, k)
	if err != nil || !h.sessionReachable(ctx, x, now) {
		return ""
	}
	return k
}

// closeUndelivered 关掉还没送达的同类提醒（match 为真的）。
func (h *Hub) closeUndelivered(ctx context.Context, match func(store.Decision) bool) {
	list, err := h.store.ListDecisionsKind(ctx, []string{store.DecAnswered}, 1000, store.KindTell)
	if err != nil {
		return
	}
	for _, d := range list {
		if !match(d) {
			continue
		}
		if c, err := h.store.CloseDecision(ctx, d.ID, stallClosed, ""); err == nil {
			h.decisionsChanged(ctx, c)
		}
	}
}

// stallNotify 发一次需求无进展提醒：需求所在项目能收到的主调度（要动手档），主调度收不到时改发主助理；都收不到、或已连续提醒 3 次时进用户「待处理」。
// 第一次提醒时另告知订阅者。
func (h *Hub) stallNotify(ctx context.Context, r store.Requirement, rec *store.ReqStall, x store.Session, hs []store.Session, first bool, now time.Time) {
	waited := now.Sub(rec.Since)
	escalate := rec.Told >= stallEscalate
	h.closeUndelivered(ctx, func(d store.Decision) bool { return d.Question == stallQ && d.RequirementID == r.ID })
	var recips []string
	for _, role := range []string{roles.PM, roles.Aide} {
		if k := h.leadReachable(ctx, r.ProjectID, role, x.Key, now); k != "" {
			recips = append(recips, k)
			break // 主调度能收到就只发主调度，不同时叫醒主助理
		}
	}
	text := stallTell(r, x, rec, waited, h.stallAct(ctx, r, x), rec.Told+1)
	for _, k := range recips {
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind: store.KindTell, SessionKey: k, ProjectID: r.ProjectID, RequirementID: r.ID,
			Question: stallQ, Answer: text, AboutKey: x.Key,
		})
		if err != nil {
			h.log.Warn("提醒需求无进展失败", "err", err, "req", r.Code)
			continue
		}
		markTold(ctx, r.ID, k)
		h.decisionsChanged(ctx, d)
	}
	t := now
	rec.ToldAt = &t
	rec.Told++
	if len(recips) == 0 || escalate {
		why := stallWhyNoLead
		if len(recips) > 0 {
			why = fmt.Sprintf(stallWhyRepeated, stallEscalate)
		}
		rec.ToUser = true
		h.stallAlert(ctx, stallAlertKey(r.ID), r.ProjectID, x, alertStallTitle(x.DisplayName()),
			alertStallSummary(r, rec, waited), why+stallActUser(x, x.ProjectID != r.ProjectID), []string{r.Code}, now)
	}
	if !first {
		return
	}
	skip := slices.Clone(recips)
	for _, y := range hs {
		skip = append(skip, y.Key)
	}
	h.stallWatchers(ctx, r, skip, stallWatchItem(x, rec, waited))
}

// stallWatchers 给这条需求的订阅者（含跨项目订阅的）送只告知；skip 里的不送。
func (h *Hub) stallWatchers(ctx context.Context, r store.Requirement, skip []string, item string) {
	list, err := h.store.Watchers(ctx, r.ID)
	if err != nil {
		return
	}
	for _, w := range list {
		if slices.Contains(skip, w.SessionKey) || w.Mode == store.WatchAction {
			continue
		}
		if _, err := h.watchSend(ctx, r, w.SessionKey, true, watchText(r, false, []string{item})); err != nil {
			h.log.Warn("告知订阅者需求无进展失败", "err", err, "to", w.SessionKey)
		}
	}
}

// stallAlert 写入（或更新）进用户「待处理」的告警，第一次写入时推送。
func (h *Hub) stallAlert(ctx context.Context, key, projectID string, x store.Session, title, summary, detail string, codes []string, now time.Time) {
	alert, _, _, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
		Kind: store.AlertStuck, DedupKey: key, ProjectID: projectID, SessionKey: x.Key,
		Title: title, Summary: summary, Detail: detail, ReqCodes: codes,
	}, now)
	if err != nil {
		h.log.Warn("写入无进展告警失败", "err", err, "key", key)
		return
	}
	if alert.NotifiedAt == nil {
		if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
			h.sendNotify(projectID, notify.Message{
				Event: notify.EventProgressBlocked,
				Tag:   pushTagAlert(alert.ID),
				Title: pushBlockedProjectTitle(h.projectName(ctx, projectID)),
				Body:  title + "：" + summary,
				Group: "kitestring",
			}, projPath(projectID, "?a=al:"+alert.ID))
		}
	}
}

// resolveStallAlert 消掉告警和推送（也会把已忽略的同键告警清为已恢复）。
func (h *Hub) resolveStallAlert(ctx context.Context, key string) {
	prev, prevErr := h.store.GetActiveAlertByKey(ctx, key)
	if ok, _ := h.store.ResolveAlertByKey(ctx, key, time.Now()); ok && prevErr == nil && prev.NotifiedAt != nil {
		h.dismissPush(prev.ProjectID, notify.EventProgressBlocked, pushTagAlert(prev.ID))
	}
}

// stallRecover 需求不再无进展：还没送达的提醒关掉，已送达的补一句已恢复，告警消失。
// stillActive 为真（需求仍在进行中、会话恢复了）时记下恢复时间并告知订阅者；否则（状态已变）直接清掉记录。
func (h *Hub) stallRecover(ctx context.Context, r store.Requirement, now time.Time, stillActive bool) {
	rec := r.Stall
	if rec == nil {
		return
	}
	h.closeUndelivered(ctx, func(d store.Decision) bool { return d.Question == stallQ && d.RequirementID == r.ID })
	h.resolveStallAlert(ctx, stallAlertKey(r.ID))
	if !rec.Active() || !stillActive {
		_ = h.store.SetReqStall(ctx, r.ID, nil)
		return
	}
	waited := now.Sub(rec.Since)
	told := map[string]bool{}
	if list, err := h.store.ListDecisionsKind(ctx, []string{store.DecDelivered}, 1000, store.KindTell); err == nil {
		for _, d := range list {
			if d.Question == stallQ && d.RequirementID == r.ID && !d.CreatedAt.Before(rec.Since) && !told[d.SessionKey] {
				told[d.SessionKey] = true
				if _, err := h.tellQuiet(ctx, d.SessionKey, r.ProjectID, r.ID, stallRecoveredTell(r, rec, waited)); err != nil {
					h.log.Warn("告知需求无进展已恢复失败", "err", err, "to", d.SessionKey)
				}
			}
		}
	}
	skip := []string{rec.Session}
	for k := range told {
		skip = append(skip, k)
	}
	if rec.Told > 0 {
		h.stallWatchers(ctx, r, skip, stallRecoveredItem(rec, waited))
	}
	t := now
	rec.RecoveredAt = &t
	if err := h.store.SetReqStall(ctx, r.ID, rec); err != nil {
		h.log.Warn("记下需求无进展恢复失败", "err", err, "req", r.Code)
	}
}

// leadNotify：主调度停了提醒主助理，主助理停了提醒主调度（要动手档）；都收不到、或已连续提醒 3 次时进「待处理」。
func (h *Hub) leadNotify(ctx context.Context, x store.Session, waited time.Duration, now time.Time) {
	other := roles.Aide
	if x.Role == roles.Aide {
		other = roles.PM
	}
	h.closeUndelivered(ctx, func(d store.Decision) bool { return d.Question == leadStopQ && d.AboutKey == x.Key })
	told := 0
	if list, err := h.store.ListDecisionsKind(ctx, []string{store.DecDelivered, store.DecClosed}, 1000, store.KindTell); err == nil {
		for _, d := range list {
			if d.Question == leadStopQ && d.AboutKey == x.Key && !d.CreatedAt.Before(now.Add(-waited)) {
				told++
			}
		}
	}
	to := h.leadReachable(ctx, x.ProjectID, other, x.Key, now)
	if to != "" {
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind: store.KindTell, SessionKey: to, ProjectID: x.ProjectID,
			Question: leadStopQ, Answer: leadTell(x, waited, h.leadAct(ctx, x)), AboutKey: x.Key,
		})
		if err == nil {
			h.decisionsChanged(ctx, d)
		}
	}
	if to == "" || told >= stallEscalate {
		why := leadWhyNoOther(other)
		if to != "" {
			why = fmt.Sprintf(stallWhyRepeatedLead, roles.Name(other), stallEscalate)
		}
		h.stallAlert(ctx, stuckAlertKey(x.Key), x.ProjectID, x, alertStallTitle(x.DisplayName()),
			alertLeadSummary(x, waited), why+stallActUser(x, false), nil, now)
	}
}

// stagnantProjects 巡查项目停滞；返回是否有变化。
func (h *Hub) stagnantProjects(ctx context.Context, now time.Time, live []store.Session, busyProj, stalledProj, leadStopped map[string]bool) bool {
	all, err := h.store.ListRequirements(ctx, "", []string{store.ReqReady, store.ReqInProgress})
	if err != nil {
		return false
	}
	type cnt struct{ ready, prog int }
	counts := map[string]*cnt{}
	for _, r := range all {
		if r.ProjectID == "" || r.StageStatus == store.StageLocked {
			continue
		}
		c := counts[r.ProjectID]
		if c == nil {
			c = &cnt{}
			counts[r.ProjectID] = c
		}
		if r.Status == store.ReqReady {
			c.ready++
		} else {
			c.prog++
		}
	}
	for _, x := range live {
		if !x.Background && x.ProjectID != "" && sessionWorking(x, now) {
			busyProj[x.ProjectID] = true
		}
	}
	pending, _ := h.store.PendingDecisionsByProject(ctx)
	if h.projBusyAt == nil {
		h.projBusyAt = map[string]time.Time{}
	}
	if h.stagnant == nil {
		h.stagnant = map[string]*stagnantRec{}
	}
	changed := false
	for pid := range h.stagnant {
		if counts[pid] == nil {
			h.stagnantRecover(ctx, pid)
			changed = true
		}
	}
	for pid, c := range counts {
		if busyProj[pid] || pending[pid] > 0 {
			h.projBusyAt[pid] = now
			if h.stagnant[pid] != nil {
				h.stagnantRecover(ctx, pid)
				changed = true
			}
			continue
		}
		at, ok := h.projBusyAt[pid]
		if !ok {
			h.projBusyAt[pid] = now // 第一次见到：从现在起算
			continue
		}
		if now.Sub(at) < stagnantAfter || stalledProj[pid] || leadStopped[pid] {
			continue
		}
		rec := h.stagnant[pid]
		if rec == nil {
			rec = &stagnantRec{since: at}
			h.stagnant[pid] = rec
		} else if now.Sub(rec.toldAt) < stallRepeat {
			continue
		}
		changed = true
		h.stagnantNotify(ctx, pid, rec, c.ready, c.prog, now)
	}
	return changed
}

func (h *Hub) stagnantNotify(ctx context.Context, pid string, rec *stagnantRec, ready, prog int, now time.Time) {
	waited := now.Sub(rec.since)
	pname := h.projectName(ctx, pid)
	h.closeUndelivered(ctx, func(d store.Decision) bool { return d.Question == stagnantQ && d.ProjectID == pid })
	// 主调度在线（待命也唤醒）优先；主调度不在或停着收不到时提醒主助理
	to := h.leadReachable(ctx, pid, roles.PM, "", now)
	if to == "" {
		to = h.leadReachable(ctx, pid, roles.Aide, "", now)
	}
	if to != "" {
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind: store.KindTell, SessionKey: to, ProjectID: pid, Question: stagnantQ, Answer: stagnantTell(pname, ready, prog, waited),
		})
		if err == nil {
			h.decisionsChanged(ctx, d)
		}
	}
	rec.toldAt = now
	rec.told++
	if to == "" || rec.told > stallEscalate {
		why := stagnantWhyNoLead
		if to != "" {
			why = fmt.Sprintf(stallWhyRepeated, stallEscalate)
		}
		rec.user = true
		alert, _, _, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
			Kind: store.AlertStuck, DedupKey: stagnantAlertKey(pid), ProjectID: pid,
			Title: alertStallTitle(pname), Summary: alertStagnantSummary(ready, prog, waited), Detail: why + stagnantActUser,
		}, now)
		if err == nil && alert.NotifiedAt == nil {
			if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
				h.sendNotify(pid, notify.Message{
					Event: notify.EventProgressBlocked, Tag: pushTagAlert(alert.ID), Title: pushBlockedProjectTitle(pname),
					Body: alertStallTitle(pname) + "：" + alertStagnantSummary(ready, prog, waited), Group: "kitestring",
				}, projPath(pid, "?a=al:"+alert.ID))
			}
		}
	}
}

func (h *Hub) stagnantRecover(ctx context.Context, pid string) {
	delete(h.stagnant, pid)
	h.closeUndelivered(ctx, func(d store.Decision) bool { return d.Question == stagnantQ && d.ProjectID == pid })
	h.resolveStallAlert(ctx, stagnantAlertKey(pid))
}

// stallAct 是给主调度、主助理的「能做什么」：按会话在不在本项目、纸鸢能不能重新开启写。
func (h *Hub) stallAct(ctx context.Context, r store.Requirement, x store.Session) string {
	cross := x.ProjectID != "" && x.ProjectID != r.ProjectID
	ended := x.State == store.StateEnded || x.State == store.StateLost
	reopen := h.reopenBlocker(ctx, x) == ""
	var b strings.Builder
	switch {
	case ended:
		b.WriteString("会话已不在，无法唤醒：另开新会话接续（session_start，可带交接），或把需求改派给其他会话（req_assign）。")
	case x.AvailabilityAt(time.Now()) == store.AvailStandby:
		b.WriteString("会话在待命：能继续的发团队消息唤醒（team_tell" + crossFlag(cross, x) + "）。")
	case h.sessionQueueReachable(ctx, x, time.Now()):
		b.WriteString("会话空闲且支持 Codex 队列唤醒：能继续的发团队消息唤醒（team_tell" + crossFlag(cross, x) + "）。")
	case isManagedSession(x):
		b.WriteString("这是纸鸢开的会话，没有终端：能继续的发团队消息让会话继续（team_tell" + crossFlag(cross, x) + "）。")
	default:
		b.WriteString("会话一轮结束未待命，团队消息要等下一轮才送到：终端里开的会话需要用户回到终端，或改派。")
	}
	if !ended {
		if reopen {
			b.WriteString("上下文偏高或无法继续时，可直接结束（session_stop）后另开新会话接续（session_start），或把需求改派给其他会话（req_assign）。")
		} else {
			b.WriteString("无法继续时可把需求改派给其他会话（req_assign）；这个会话结束后纸鸢无法重新开启，结束（session_stop）要加 confirm。")
		}
	}
	b.WriteString("要暂停对这个会话的提醒，写理由运行 ks session mute " + x.Key + " --reason <理由>（MCP session_mute），会话状态一变自动恢复。")
	return b.String()
}

func crossFlag(cross bool, x store.Session) string {
	if !cross {
		return ""
	}
	return "，加 --project " + x.ProjectName
}

// leadAct 是给另一位常驻身份的「能做什么」。
func (h *Hub) leadAct(ctx context.Context, x store.Session) string {
	if isManagedSession(x) {
		return "这是纸鸢开的会话：发团队消息让会话继续，或结束（session_stop）后另开新会话接任（session_start）。要暂停提醒运行 ks session mute " + x.Key + " --reason <理由>。"
	}
	if h.sessionQueueReachable(ctx, x, time.Now()) {
		return "会话支持 Codex 队列唤醒：发团队消息可触发下一轮，或结束（session_stop）后另开新会话接任（session_start）。要暂停提醒运行 ks session mute " + x.Key + " --reason <理由>。"
	}
	return "终端里开的会话要用户回到终端让会话继续或待命；确认无法继续时结束（session_stop --confirm）后由用户开新会话接任。要暂停提醒运行 ks session mute " + x.Key + " --reason <理由>。"
}
