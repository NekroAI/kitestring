package hub

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 推进受阻告警（R-642）：除非没有任务，否则「待处理」空着时工作应保持推进。
// 覆盖两类不会自动恢复的阻塞：
//   1. 系统层面受阻：附件目录无法读取 / 等 macOS 访问授权 / 外置盘未挂载（≤ 1 分钟内进「待处理」并推送，恢复后自动消失并通知等待上传的会话重试）；
//   2. 有活无人推进：项目有未锁定待开始或无在线处理会话的进行中需求，但没有在线主调度（宽限 3 分钟），
//      或主调度在线但既无运行中任务也未指派待开始需求（宽限 10 分钟），进「待处理」并推送；
//      恢复后自动消失；无任务或只有草稿时不触发；同一次受阻只推送一次。

var (
	stallWatchEvery = 30 * time.Second
	noPMGrace       = 3 * time.Minute
	idlePMGrace     = 10 * time.Minute
)

const (
	storageAlertKey       = "storage"
	storageRecoveredTellQ = "附件目录已恢复"
)

func noPMAlertKey(projectID string) string   { return "no_pm:" + projectID }
func idlePMAlertKey(projectID string) string { return "idle_pm:" + projectID }
func noAideAlertKey(projectID string) string { return "no_aide:" + projectID }

type alertsListOut struct {
	Body struct {
		Alerts []store.StallAlert `json:"alerts"`
	}
}

type alertDismissIn struct {
	ID string `path:"id" doc:"告警 ID"`
}

type alertDismissOut struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func (h *Hub) registerAlertsWeb(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-alerts",
		Method:      http.MethodGet,
		Path:        "/api/alerts",
		Tags:        []string{"workbench"},
		Summary:     "当前生效中的推进受阻告警（附件目录不可用、无在线主调度等，R-642）",
	}, func(ctx context.Context, _ *empty) (*alertsListOut, error) {
		list, err := h.store.ListActiveAlerts(ctx)
		if err != nil {
			return nil, apiErr(err)
		}
		out := &alertsListOut{}
		out.Body.Alerts = list
		return out, nil
	})
	huma.Register(api, huma.Operation{
		OperationID: "dismiss-alert",
		Method:      http.MethodPost,
		Path:        "/api/alerts/{id}/dismiss",
		Tags:        []string{"workbench"},
		Summary:     "忽略一条推进受阻告警（同一次受阻期间不再重复弹出，恢复后再发生才会重新提醒）",
	}, func(ctx context.Context, in *alertDismissIn) (*alertDismissOut, error) {
		al, dismissed, err := h.store.DismissAlert(ctx, strings.TrimSpace(in.ID), time.Now())
		if err != nil {
			return nil, apiErr(err)
		}
		if dismissed {
			h.clearStallSince(al.DedupKey)
			if al.Kind == store.AlertNoAide && al.ProjectID != "" {
				h.clearAideEnded(al.ProjectID)
			}
			if al.NotifiedAt != nil {
				h.dismissPush(al.ProjectID, notify.EventProgressBlocked, pushTagAlert(al.ID))
			}
			if al.Kind == store.AlertStorage {
				h.broker.publish("alerts", "settings")
			} else {
				h.broker.publish("alerts")
			}
		}
		out := &alertDismissOut{}
		out.Body.OK = true
		return out, nil
	})
}

// noteStorageWaiter 记下因附件目录不可用而上传受阻的会话，目录恢复后通知它重试（R-642）。
func (h *Hub) noteStorageWaiter(sessionKey string) {
	key := strings.TrimSpace(sessionKey)
	if key == "" {
		return
	}
	h.files.mu.Lock()
	if h.files.waiters == nil {
		h.files.waiters = map[string]struct{}{}
	}
	h.files.waiters[key] = struct{}{}
	h.files.mu.Unlock()
}

// sessionKeyFromReq 从上传请求的头、查询串或表单里取调用方会话键（可选）。
func sessionKeyFromReq(r *http.Request) string {
	if r == nil {
		return ""
	}
	if k := strings.TrimSpace(r.Header.Get("X-KS-Session")); k != "" {
		return k
	}
	if k := strings.TrimSpace(r.URL.Query().Get("session_key")); k != "" {
		return k
	}
	return ""
}

// syncStorageAlert 按附件目录可用状态同步告警与推送，并在恢复后通知等待上传的会话重试（不在 files.mu 内调用）。
func (h *Hub) syncStorageAlert(ok bool, reason, hint string, macAuth bool, waiters []string) {
	if h.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now()
	if ok {
		prevAlert, hasPrev := h.store.GetActiveAlertByKey(ctx, storageAlertKey)
		resolved, err := h.store.ResolveAlertByKey(ctx, storageAlertKey, now)
		if err != nil {
			h.log.Warn("消除附件目录告警失败", "err", err)
		} else if resolved {
			if hasPrev == nil && prevAlert.NotifiedAt != nil {
				h.dismissPush("", notify.EventProgressBlocked, pushTagAlert(prevAlert.ID))
			}
			h.broker.publish("alerts", "settings")
		}
		if len(waiters) > 0 {
			h.notifyStorageWaiters(ctx, waiters)
		}
		return
	}

	title, summary := alertStorageDownTitle, alertStorageDownSummary
	pushTitle, pushBody := alertStorageDownTitle, strings.TrimSpace(reason)
	if pushBody == "" {
		pushBody = alertStorageDownSummary
	}
	detail := strings.TrimSpace(reason)
	actionHint := strings.TrimSpace(hint)
	if macAuth {
		title = alertStorageAuthTitle
		summary = alertStorageAuthSummary
		pushTitle = alertStorageAuthTitle
		pushBody = alertStorageAuthPush
		detail = strings.NewReplacer(
			"无法读取附件目录 ", "无法访问附件目录 ",
			" 无法写入", " 无法访问",
		).Replace(detail)
		if detail == "" {
			detail = alertStorageAuthPush
		}
		if actionHint == "" {
			actionHint = "这台 Mac 上如有询问是否允许访问的弹窗，选择允许。" + authHint()
		}
	}

	alert, _, changed, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
		Kind:       store.AlertStorage,
		DedupKey:   storageAlertKey,
		Title:      title,
		Summary:    summary,
		Detail:     detail,
		ActionHint: actionHint,
	}, now)
	if err != nil {
		h.log.Warn("写入附件目录受阻告警失败", "err", err)
		return
	}
	if changed {
		h.broker.publish("alerts", "settings")
	}
	if alert.Status == store.AlertActive && alert.NotifiedAt == nil {
		if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
			h.sendNotify("", notify.Message{
				Event: notify.EventProgressBlocked,
				Tag:   pushTagAlert(alert.ID),
				Title: pushTitle,
				Body:  pushBody,
				Group: "kitestring",
			}, projPath("", "?a=al:"+alert.ID))
		}
	}
}

// notifyStorageWaiters 在附件目录恢复后给曾上传受阻且仍在线的会话发「要动手」纸鸢提醒，通知重试（R-642）。
func (h *Hub) notifyStorageWaiters(ctx context.Context, waiters []string) {
	seen := map[string]bool{}
	for _, key := range waiters {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		x, err := h.store.GetSession(ctx, key)
		if err != nil || !presenceOnline(x) {
			continue
		}
		text := "纸鸢提醒（storage · 附件目录已恢复）：附件目录现已恢复可用，此前受阻的文件、截图或素材上传现在可以重试。"
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind:       store.KindTell,
			SessionKey: x.Key,
			ProjectID:  x.ProjectID,
			Question:   storageRecoveredTellQ,
			Answer:     text,
		})
		if err != nil {
			h.log.Warn("通知会话附件目录已恢复失败", "err", err, "session", x.Key)
			continue
		}
		h.decisionsChanged(ctx, d)
	}
}

// stallWatch 定期巡查「有待推进需求但无在线主调度 / 主调度闲置未指派」的阻塞情况（R-642）。
func (h *Hub) stallWatch(ctx context.Context) {
	h.stallSweep(ctx, time.Now())
	t := time.NewTicker(stallWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.stallSweep(ctx, time.Now())
		}
	}
}

// StallSweep 供测试按指定时间跑一次有活无人推进巡查。
func (h *Hub) StallSweep(ctx context.Context, now time.Time) { h.stallSweep(ctx, now) }

// triggerStallSweep 在主调度上线或需求状态变动时尽快复核一次告警，避免等下一轮定时。
func (h *Hub) triggerStallSweep() {
	if h.store == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h.stallSweep(ctx, time.Now())
	}()
}

func (h *Hub) stallSinceOrSet(key string, now time.Time) time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stallSince == nil {
		h.stallSince = map[string]time.Time{}
	}
	if t, ok := h.stallSince[key]; ok && !t.IsZero() {
		return t
	}
	h.stallSince[key] = now
	return now
}

func (h *Hub) clearStallSince(key string) {
	h.mu.Lock()
	delete(h.stallSince, key)
	h.mu.Unlock()
}

func (h *Hub) stallSweep(ctx context.Context, now time.Time) {
	if h.store == nil {
		return
	}
	reqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqReady, store.ReqInProgress})
	if err != nil {
		h.log.Warn("巡查待推进需求失败", "err", err)
		return
	}
	activeAlerts, err := h.store.ListActiveAlerts(ctx)
	if err != nil {
		h.log.Warn("查生效告警失败", "err", err)
		return
	}
	dismissedAlerts, _ := h.store.ListDismissedAlerts(ctx)
	activeByKey := map[string]store.StallAlert{}
	dismissedByKey := map[string]store.StallAlert{}
	projSet := map[string]bool{}
	for _, a := range activeAlerts {
		activeByKey[a.DedupKey] = a
		if (a.Kind == store.AlertNoPM || a.Kind == store.AlertIdlePM || a.Kind == store.AlertNoAide) && a.ProjectID != "" {
			projSet[a.ProjectID] = true
		}
	}
	for _, a := range dismissedAlerts {
		dismissedByKey[a.DedupKey] = a
		if (a.Kind == store.AlertNoPM || a.Kind == store.AlertIdlePM || a.Kind == store.AlertNoAide) && a.ProjectID != "" {
			projSet[a.ProjectID] = true
		}
	}
	for _, pid := range h.aideEndedProjects() {
		projSet[pid] = true
	}

	// 批量查需求关联会话与指派接收会话，避免 N+1。
	keySet := map[string]bool{}
	var sessKeys []string
	addSess := func(k string) {
		if k != "" && !keySet[k] {
			keySet[k] = true
			sessKeys = append(sessKeys, k)
		}
	}
	byProj := map[string][]store.Requirement{}
	for _, r := range reqs {
		if r.ProjectID == "" {
			continue
		}
		projSet[r.ProjectID] = true
		byProj[r.ProjectID] = append(byProj[r.ProjectID], r)
		for _, k := range r.Sessions {
			addSess(k)
		}
		addSess(r.OfferedTo)
	}
	var sessMap map[string]*store.Session
	if len(sessKeys) > 0 {
		sessMap, err = h.store.GetSessions(ctx, sessKeys)
		if err != nil {
			h.log.Warn("批量查需求关联会话失败", "err", err)
			return
		}
	}

	projNames := map[string]string{}
	if projs, err := h.store.ListProjects(ctx); err == nil {
		for _, p := range projs {
			projNames[p.ID] = p.Name
		}
	}

	changed := false
	resolveKey := func(dedupKey string) {
		h.clearStallSince(dedupKey)
		if prev, exists := activeByKey[dedupKey]; exists {
			if ok, err := h.store.ResolveAlertByKey(ctx, dedupKey, now); err == nil && ok {
				if prev.NotifiedAt != nil {
					h.dismissPush(prev.ProjectID, notify.EventProgressBlocked, pushTagAlert(prev.ID))
				}
				changed = true
			}
		} else if _, dismissed := dismissedByKey[dedupKey]; dismissed {
			_, _ = h.store.ResolveAlertByKey(ctx, dedupKey, now)
		}
	}

	for pid := range projSet {
		list := byProj[pid]
		var waitingReady, unassignedReady, unownedInProg, inProgAll []store.Requirement
		hasActiveInProg := false
		for _, r := range list {
			switch r.Status {
			case store.ReqReady:
				if r.StageStatus == store.StageLocked {
					continue
				}
				if r.OfferedTo == "" {
					unassignedReady = append(unassignedReady, r)
					waitingReady = append(waitingReady, r)
				} else {
					s := sessMap[r.OfferedTo]
					if s == nil || !presenceOnline(*s) {
						waitingReady = append(waitingReady, r)
					}
				}
			case store.ReqInProgress:
				inProgAll = append(inProgAll, r)
				hasLive, _, _ := noOwnerState(r, sessMap)
				if hasLive {
					for _, k := range r.Sessions {
						s := sessMap[k]
						if s == nil || !isHandlingRole(s.Role) || !presenceOnline(*s) {
							continue
						}
						switch {
						case s.State == store.StateRunning || s.State == store.StateBackground || s.State == store.StateWaitApproval:
							hasActiveInProg = true
						case s.State == store.StateWaitReply && s.WaitKind == store.WaitQuestion:
							hasActiveInProg = true
						}
					}
				} else if r.PendingDecisions == 0 {
					unownedInProg = append(unownedInProg, r)
				}
			}
		}

		pmKey := h.onlineRole(ctx, pid, roles.PM)
		noPMKey := noPMAlertKey(pid)
		idlePMKey := idlePMAlertKey(pid)
		pname := projNames[pid]
		if pname == "" {
			for _, r := range list {
				if r.ProjectName != "" {
					pname = r.ProjectName
					break
				}
			}
		}

		// 巡查主助理（R-643 / D-11462）：
		// - 异常变更/清除身份在项目仍有待推进或进行中需求时保留，无需求或主助理重新上线后自动消除；
		// - 会话正常结束/换班/重启按 R-642 规则宽限 3 分钟，有待推进需求时才出提醒并推送。
		hasWork := len(waitingReady) > 0 || len(inProgAll) > 0
		aideKey := h.onlineRole(ctx, pid, roles.Aide)
		noAideKey := noAideAlertKey(pid)
		if aideKey != "" {
			h.clearAideEnded(pid)
			resolveKey(noAideKey)
		} else {
			curAide, aideActive := activeByKey[noAideKey]
			if !hasWork {
				h.clearAideEnded(pid)
				resolveKey(noAideKey)
			} else if aideActive && isRoleChangeAlert(curAide) {
				// 项目仍有待推进或进行中需求时，保留异常变更/清除主助理身份告警直到主助理上线或手动忽略
			} else if h.hasAideEnded(pid) || aideActive {
				since := h.stallSinceOrSet(noAideKey, now)
				if aideActive || now.Sub(since) >= noPMGrace {
					alert, _, upChanged, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
						Kind:      store.AlertNoAide,
						DedupKey:  noAideKey,
						ProjectID: pid,
						Title:     alertNoAideTitle,
						Summary:   alertNoAideSummary,
						Detail:    alertNoAideDetail,
					}, now)
					if err != nil {
						h.log.Warn("写入无主助理告警失败", "err", err, "project", pid)
					} else {
						if upChanged {
							changed = true
						}
						if alert.Status == store.AlertActive && alert.NotifiedAt == nil {
							if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
								h.sendNotify(pid, notify.Message{
									Event: notify.EventProgressBlocked,
									Tag:   pushTagAlert(alert.ID),
									Title: pushBlockedProjectTitle(pname),
									Body:  pushBlockedNoAideBody,
									Group: "kitestring",
								}, projPath(pid, "?a=al:"+alert.ID))
							}
						}
					}
				}
			}
		}

		if pmKey == "" {
			// 无在线主调度：清掉 idle_pm，检查是否有等待推进的需求
			resolveKey(idlePMKey)
			waiting := append([]store.Requirement(nil), waitingReady...)
			waiting = append(waiting, unownedInProg...)
			sortQueue(waiting)
			codes := make([]string, 0, len(waiting))
			for _, r := range waiting {
				codes = append(codes, r.Code)
			}
			curNoPM, alreadyActive := activeByKey[noPMKey]
			if alreadyActive && isRoleChangeAlert(curNoPM) {
				// 异常变更/清除主调度身份产生的提醒：项目无待推进/进行中需求时自动消除；
				// 仍有活跃需求时保持生效，并顺带把等待推进的需求同步到同一条告警的 req_codes，不另起第二条。
				if !hasWork {
					resolveKey(noPMKey)
					continue
				}
				if _, _, upChanged, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
					Kind:      store.AlertNoPM,
					DedupKey:  noPMKey,
					ProjectID: pid,
					Title:     curNoPM.Title,
					Summary:   alertResidentRoleChangedSummary(roles.Name(roles.PM), codes),
					Detail:    curNoPM.Detail,
					ReqCodes:  codes,
				}, now); err == nil && upChanged {
					changed = true
				}
				continue
			}
			if len(waiting) == 0 {
				resolveKey(noPMKey)
				continue
			}
			since := h.stallSinceOrSet(noPMKey, now)
			if !alreadyActive && now.Sub(since) < noPMGrace {
				continue
			}
			alert, _, upChanged, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
				Kind:      store.AlertNoPM,
				DedupKey:  noPMKey,
				ProjectID: pid,
				Title:     alertNoPMTitle(codes),
				Summary:   alertNoPMSummary,
				Detail:    alertNoPMDetail(pname, codes),
				ReqCodes:  codes,
			}, now)
			if err != nil {
				h.log.Warn("写入无主调度告警失败", "err", err, "project", pid)
				continue
			}
			if upChanged {
				changed = true
			}
			if alert.Status == store.AlertActive && alert.NotifiedAt == nil {
				if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
					h.sendNotify(pid, notify.Message{
						Event: notify.EventProgressBlocked,
						Tag:   pushTagAlert(alert.ID),
						Title: pushBlockedProjectTitle(pname),
						Body:  pushBlockedNoPMBody(codes),
						Group: "kitestring",
					}, projPath(pid, "?a=al:"+alert.ID))
				}
			}
			continue
		}

		// 已有在线主调度：自动消除无主调度告警
		resolveKey(noPMKey)

		// 检查主调度是否闲置且有未指派的待开始需求
		if len(unassignedReady) == 0 || hasActiveInProg {
			resolveKey(idlePMKey)
			continue
		}
		pmSess, err := h.store.GetSession(ctx, pmKey)
		if err != nil {
			resolveKey(idlePMKey)
			continue
		}
		pmActive := pmSess.State == store.StateRunning || pmSess.State == store.StateBackground ||
			pmSess.State == store.StateWaitApproval || (pmSess.State == store.StateWaitReply && pmSess.WaitKind == store.WaitQuestion) ||
			h.receiverBusy(ctx, pmSess, inProgAll, now)
		if pmActive {
			resolveKey(idlePMKey)
			continue
		}
		sortQueue(unassignedReady)
		codes := make([]string, 0, len(unassignedReady))
		for _, r := range unassignedReady {
			codes = append(codes, r.Code)
		}
		_, alreadyActive := activeByKey[idlePMKey]
		since := h.stallSinceOrSet(idlePMKey, now)
		if !alreadyActive && now.Sub(since) < idlePMGrace {
			continue
		}
		alert, _, upChanged, err := h.store.UpsertActiveAlert(ctx, store.StallAlert{
			Kind:      store.AlertIdlePM,
			DedupKey:  idlePMKey,
			ProjectID: pid,
			Title:     alertIdlePMTitle(codes),
			Summary:   alertIdlePMSummary,
			Detail:    alertIdlePMDetail(pname, codes),
			ReqCodes:  codes,
		}, now)
		if err != nil {
			h.log.Warn("写入主调度闲置未指派告警失败", "err", err, "project", pid)
			continue
		}
		if upChanged {
			changed = true
		}
		if alert.Status == store.AlertActive && alert.NotifiedAt == nil {
			if sent, err := h.store.MarkAlertNotified(ctx, alert.ID, now); err == nil && sent {
				h.sendNotify(pid, notify.Message{
					Event: notify.EventProgressBlocked,
					Tag:   pushTagAlert(alert.ID),
					Title: pushBlockedProjectTitle(pname),
					Body:  pushBlockedIdlePMBody(codes),
					Group: "kitestring",
				}, projPath(pid, "?a=al:"+alert.ID))
			}
		}
	}

	if changed {
		h.broker.publish("alerts")
	}
}

// hasActiveNoPMAlert 判断项目是否已有推送过的无主调度告警，避免与 R-537 重复推送。
func (h *Hub) hasActiveNoPMAlert(ctx context.Context, projectID string) bool {
	if h.store == nil || projectID == "" {
		return false
	}
	a, err := h.store.GetActiveAlertByKey(ctx, noPMAlertKey(projectID))
	return err == nil && a.NotifiedAt != nil
}
