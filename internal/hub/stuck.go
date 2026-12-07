package hub

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 会话卡住提醒（R-665）：开发会话上下文超过模型上限、或一轮结束后没挂待命就停住时，没有事件、没人知道。
// 纸鸢巡查要盯的会话（进行中需求关联的开发等处理会话，以及在线的主调度、主助理——常驻身份每轮都该待命）：
//   - 长时间空闲：空闲且未待命超过项目设置的时长（默认 15 分钟，主助理裁定 M-12883）；
//   - 上下文超限：上下文超过所用模型的上限（会话上报的窗口大小），不等时长立即提醒。
// 提醒给谁：主调度在线且能收到（待命或运行中）、又不是卡住的那个会话时，用「要动手」档提醒主调度（唤醒），
// 主助理在线时只告知；否则复用推进受阻告警（R-642）进用户「待处理」并推送。
// 同一会话同一次卡住只提醒一次（记在会话 stuck_kind / stuck_at 上）；会话恢复后清空记录、告警自动消失、
// 还没送达的提醒关掉，之后再卡再提醒。无身份 / 轻接入会话不盯：用户亲自在终端用，空闲是在等用户。

var stuckWatchEvery = 30 * time.Second

const (
	stuckQ      = "会话长时间空闲或上下文超限"
	stuckClosed = "会话已恢复，提醒不再送"
)

func stuckAlertKey(sessionKey string) string { return "stuck:" + sessionKey }

// wanZh 按网页 wan() 的写法写 token 数：1 万以上写「31.7 万」。
func wanZh(n int) string {
	if n < 10000 {
		return fmt.Sprintf("%d", n)
	}
	w := float64(n) / 10000
	if w >= 100 {
		return fmt.Sprintf("%d 万", int(w+0.5))
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", w), ".0") + " 万"
}

// stuckOf 判断会话此刻是否卡住：上下文超限优先（不等时长，运行中不算），其次长时间空闲（空闲且未待命超过 limit）。
// since 是这一次卡住的起点（长时间空闲为进入空闲的时间）。
func stuckOf(x store.Session, now time.Time, limit time.Duration) (kind string, since time.Time) {
	avail := x.AvailabilityAt(now)
	// 上下文只在一轮结束时上报：会话又跑起来（如压缩后继续）就算恢复，下一轮结束仍超限再提醒
	if x.ContextMax > 0 && x.ContextTokens > x.ContextMax && avail != store.AvailBusy {
		return store.StuckContext, now
	}
	if avail != store.AvailOnline {
		return "", time.Time{}
	}
	since = x.StateSince
	if x.CodexWaitExpired(now) && x.ParkedUntil.After(since) {
		since = *x.ParkedUntil
	}
	if since.IsZero() || now.Sub(since) < limit {
		return "", time.Time{}
	}
	return store.StuckIdle, since
}

// stuckWatched 判断会话是否要盯：在线、有项目、非后台任务；主调度 / 主助理常驻身份一律盯，
// 其他处理身份（开发等）只在关联了进行中需求时盯。
func stuckWatched(x store.Session, reqs []store.Requirement) bool {
	if x.Background || x.ProjectID == "" || !presenceOnline(x) {
		return false
	}
	switch x.Role {
	case roles.PM, roles.Aide:
		return true
	case "", roles.Lite:
		return false
	}
	return isHandlingRole(x.Role) && len(reqs) > 0
}

// pmReachable 判断主调度会话现在能否收到提醒：待命中立刻唤醒，运行中本轮结束后送达；空闲未待命则叫不醒。
func pmReachable(x store.Session, now time.Time) bool {
	switch x.AvailabilityAt(now) {
	case store.AvailStandby, store.AvailBusy:
		return true
	}
	return false
}

func (h *Hub) stuckWatch(ctx context.Context) {
	t := time.NewTicker(stuckWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.stuckSweep(ctx, time.Now())
		}
	}
}

// StuckSweep 供测试按指定时间跑一次会话卡住巡查。
func (h *Hub) StuckSweep(ctx context.Context, now time.Time) { h.stuckSweep(ctx, now) }

// triggerStuckSweep 在会话上报上下文超过上限时尽快巡查一次，不等下一轮定时。
func (h *Hub) triggerStuckSweep() {
	if h.store == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h.stuckSweep(ctx, time.Now())
	}()
}

func (h *Hub) stuckSweep(ctx context.Context, now time.Time) {
	if h.store == nil {
		return
	}
	h.stuckMu.Lock()
	defer h.stuckMu.Unlock()

	live, err := h.store.AllLiveSessions(ctx)
	if err != nil {
		h.log.Warn("巡查会话卡住：查在线会话失败", "err", err)
		return
	}
	reqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqInProgress})
	if err != nil {
		h.log.Warn("巡查会话卡住：查进行中需求失败", "err", err)
		return
	}
	reqsOf := map[string][]store.Requirement{}
	for _, r := range reqs {
		for _, k := range r.Sessions {
			if k != "" {
				reqsOf[k] = append(reqsOf[k], r)
			}
		}
	}
	limits := map[string]time.Duration{}
	names := map[string]string{}
	if projs, err := h.store.ListProjects(ctx); err == nil {
		for _, p := range projs {
			limits[p.ID] = p.StuckIdleLimit()
			names[p.ID] = p.Name
		}
	}

	changed := false
	seen := map[string]bool{}
	for _, x := range live {
		seen[x.Key] = true
		rs := reqsOf[x.Key]
		kind, since := "", time.Time{}
		if stuckWatched(x, rs) {
			limit := limits[x.ProjectID]
			if limit <= 0 {
				limit = store.StuckIdleDefault
			}
			kind, since = stuckOf(x, now, limit)
			// 记下提醒后会话又跑过一轮再停住：算新的一次
			if kind == store.StuckIdle && x.StuckKind == store.StuckIdle && x.StuckAt != nil && since.After(*x.StuckAt) {
				if h.stuckRecover(ctx, x) {
					changed = true
				}
				x.StuckKind = ""
			}
		}
		if kind == "" {
			if x.StuckKind != "" && h.stuckRecover(ctx, x) {
				changed = true
			}
			continue
		}
		if x.StuckKind == kind {
			continue // 同一次卡住已提醒过
		}
		if x.StuckKind != "" {
			h.stuckRecover(ctx, x) // 类型变了（如空闲中上下文被判超限）：旧提醒作废，按新类型再提醒一次
		}
		if err := h.store.SetSessionStuck(ctx, x.Key, kind, now); err != nil {
			h.log.Warn("记下会话卡住失败", "err", err, "session", x.Key)
			continue
		}
		changed = true
		sortQueue(rs)
		h.stuckNotify(ctx, x, kind, now.Sub(since), rs, limits[x.ProjectID], names[x.ProjectID], now)
	}
	// 已结束、失联、归档的会话不在 live 里：清掉残留记录
	if keys, err := h.store.StuckSessionKeys(ctx); err == nil {
		for _, k := range keys {
			if seen[k] {
				continue
			}
			if x, err := h.store.GetSession(ctx, k); err == nil && h.stuckRecover(ctx, x) {
				changed = true
			}
		}
	}
	if changed {
		h.broker.publish("sessions", "alerts", "decisions")
	}
}

// stuckRecover 会话恢复（或不再需要盯）时清掉卡住记录、消掉告警与推送、关掉还没送达的提醒；原本有记录时返回 true。
func (h *Hub) stuckRecover(ctx context.Context, x store.Session) bool {
	cleared, err := h.store.ClearSessionStuck(ctx, x.Key)
	if err != nil {
		h.log.Warn("清除会话卡住记录失败", "err", err, "session", x.Key)
	}
	key := stuckAlertKey(x.Key)
	if prev, err := h.store.GetActiveAlertByKey(ctx, key); err == nil {
		if ok, _ := h.store.ResolveAlertByKey(ctx, key, time.Now()); ok {
			cleared = true
			if prev.NotifiedAt != nil {
				h.dismissPush(prev.ProjectID, notify.EventProgressBlocked, pushTagAlert(prev.ID))
			}
		}
	}
	if list, err := h.store.ListDecisionsKind(ctx, []string{store.DecAnswered}, 1000, store.KindTell); err == nil {
		for _, d := range list {
			if d.Question != stuckQ || d.AboutKey != x.Key {
				continue
			}
			if c, err := h.store.CloseDecision(ctx, d.ID, stuckClosed, ""); err == nil {
				h.decisionsChanged(ctx, c)
			}
		}
	}
	return cleared
}

// stuckNotify 发这一次卡住的提醒：主调度能收到时提醒主调度（主助理只告知），否则进用户「待处理」并推送。
func (h *Hub) stuckNotify(ctx context.Context, x store.Session, kind string, waited time.Duration, rs []store.Requirement, limit time.Duration, pname string, now time.Time) {
	if limit <= 0 {
		limit = store.StuckIdleDefault
	}
	codes := make([]string, 0, len(rs))
	for _, r := range rs {
		codes = append(codes, r.Code)
	}
	var reqID string
	if len(rs) > 0 {
		reqID = rs[0].ID
	}
	pmKey := h.onlineRole(ctx, x.ProjectID, roles.PM)
	aideKey := h.onlineRole(ctx, x.ProjectID, roles.Aide)
	reach := false
	pmIdle := false
	if pmKey != "" && pmKey != x.Key {
		if pm, err := h.store.GetSession(ctx, pmKey); err == nil {
			reach = pmReachable(pm, now)
			pmIdle = !reach
		}
	}
	if reach {
		text := stuckTellPM(x, kind, waited, rs)
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind: store.KindTell, SessionKey: pmKey, ProjectID: x.ProjectID, RequirementID: reqID,
			Question: stuckQ, Answer: text, AboutKey: x.Key,
		})
		if err != nil {
			h.log.Warn("提醒主调度会话卡住失败", "err", err, "session", x.Key)
		} else {
			h.decisionsChanged(ctx, d)
		}
		if aideKey != "" && aideKey != x.Key {
			if _, err := h.tellQuiet(ctx, aideKey, x.ProjectID, reqID, stuckTellAide(x, kind, waited, rs, true)); err != nil {
				h.log.Warn("只告知主助理会话卡住失败", "err", err, "session", x.Key)
			}
		}
		return
	}

	why := stuckWhyNoPM
	switch {
	case x.Role == roles.PM:
		why = stuckWhySelfPM
	case pmIdle:
		why = stuckWhyPMIdle
	}
	alert, _, _, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
		Kind:       store.AlertStuck,
		DedupKey:   stuckAlertKey(x.Key),
		ProjectID:  x.ProjectID,
		SessionKey: x.Key,
		Title:      alertStuckTitle(x.DisplayName(), kind),
		Summary:    alertStuckSummary(kind, limit, x.ContextTokens, x.ContextMax, codes),
		Detail:     alertStuckDetail(kind, why, isManagedSession(x)),
		ReqCodes:   codes,
	}, now)
	if err != nil {
		h.log.Warn("写入会话卡住告警失败", "err", err, "session", x.Key)
		return
	}
	if alert.NotifiedAt == nil {
		if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
			h.sendNotify(x.ProjectID, notify.Message{
				Event: notify.EventProgressBlocked,
				Tag:   pushTagAlert(alert.ID),
				Title: pushBlockedProjectTitle(pname),
				Body:  pushStuckBody(x.DisplayName(), kind, limit, x.ContextTokens, x.ContextMax, codes),
				Group: "kitestring",
			}, projPath(x.ProjectID, "?a=al:"+alert.ID))
		}
	}
	if aideKey != "" && aideKey != x.Key {
		if _, err := h.tellQuiet(ctx, aideKey, x.ProjectID, reqID, stuckTellAide(x, kind, waited, rs, false)); err != nil {
			h.log.Warn("只告知主助理会话卡住失败", "err", err, "session", x.Key)
		}
	}
}

// stuckFact 是提醒正文的第一句事实（不含工具名，copywriting.md 1.3）。
func stuckFact(x store.Session, kind string, waited time.Duration, rs []store.Requirement) string {
	who := sessionName(x)
	if n := roles.Name(x.Role); n != "" {
		who = n + who
	}
	var b strings.Builder
	if kind == store.StuckContext {
		fmt.Fprintf(&b, "%s上下文 %s，已超过模型上限 %s", who, wanZh(x.ContextTokens), wanZh(x.ContextMax))
	} else {
		fmt.Fprintf(&b, "%s已空闲 %s，未待命", who, humanMinutes(waited))
	}
	if len(rs) > 0 {
		parts := make([]string, 0, len(rs))
		for i, r := range rs {
			if i == 2 {
				break
			}
			parts = append(parts, fmt.Sprintf("%s「%s」", r.Code, brief(r.Title, 30)))
		}
		tail := strings.Join(parts, "、")
		if len(rs) > 2 {
			tail += fmt.Sprintf(" 等 %d 条", len(rs))
		}
		fmt.Fprintf(&b, "，%s 仍为进行中", tail)
	}
	return b.String() + "。"
}

func stuckLabel(kind string) string {
	if kind == store.StuckContext {
		return "stuck · 上下文超限"
	}
	return "stuck · 长时间空闲"
}

// stuckTellPM 是给主调度的「要动手」提醒。
func stuckTellPM(x store.Session, kind string, waited time.Duration, rs []store.Requirement) string {
	managed := isManagedSession(x)
	act := "请核对会话状态：能继续的让会话继续（发团队消息，或请用户回终端），已停住的改派需求（req_assign）或更新需求状态。"
	switch {
	case kind == store.StuckContext && managed:
		act = "上下文超过上限后会话通常无法继续：这是纸鸢托管的会话，没有终端，可结束会话（session_stop）后开新会话接续，或把需求改派给其他会话（req_assign）。"
	case kind == store.StuckContext:
		act = "上下文超过上限后会话通常无法继续：可让会话写交接后结束（session_stop）并开新会话接续，或把需求改派给其他会话（req_assign）。"
	case managed:
		act = "请核对会话状态：这是纸鸢托管的会话，没有终端，能继续的发团队消息让会话继续，已停住的改派需求（req_assign）或更新需求状态。"
	}
	return "纸鸢提醒（" + stuckLabel(kind) + "）：" + stuckFact(x, kind, waited, rs) + act + "会话恢复后本提醒失效，同一次只提醒一次。"
}

// stuckTellAide 是给主助理的只告知。
func stuckTellAide(x store.Session, kind string, waited time.Duration, rs []store.Requirement, toldPM bool) string {
	tail := "已提醒主调度处理。"
	if !toldPM {
		tail = "主调度无法接收提醒，已转入用户「待处理」。"
	}
	return "纸鸢提醒（" + stuckLabel(kind) + "）：" + stuckFact(x, kind, waited, rs) + tail + " 只是告知，不必回复。"
}
