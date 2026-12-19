package daemon

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const (
	defaultCodexQueueTTL = 60 * time.Second
	codexQueueWatchEvery = 3 * time.Second

	// codexQueueRoleNote 盖掉身份提示词里「每轮必须挂 ks wait」的要求（仅合格的 Rex Codex 会话，R-902）。
	codexQueueRoleNote = "[Kitestring] 当前为纸鸢在 Rex 终端开启且已启用原生队列唤醒的 Codex 会话：本轮完成后可直接正常结束进入空闲，无需为了常驻而在前台反复运行 ks wait；纸鸢有网页消息、决策答复或需要行动的团队消息时，会通过 Codex 原生队列在当前会话触发下一轮。关于常驻必须挂 ks wait 的说明按本条执行；如需在本轮运行中临时前台等待仍可运行 ks wait。\n\n"

	// codexQueueNoPendingNote：匹配的队列唤醒触发新轮次时，若消息已被取消或在先前轮次处理完，避免空提示词让模型困惑。
	codexQueueNoPendingNote = "[Kitestring] 之前排队的消息已取消或已在先前轮次送达，本轮无新增待处理消息，可直接结束本轮。\n"
)

// CodexQueueRunner 供测试替换 `codex queue` 命令执行，避免调用真实 Codex。
type CodexQueueRunner func(ctx context.Context, bin, cwd, threadUUID, message string) (relay.CodexQueueOut, error)

// SetCodexQueueForTest 注入测试用的 codex queue 执行器、能力标记与超时时间。
func (d *Daemon) SetCodexQueueForTest(runner CodexQueueRunner, supported *bool, ttl time.Duration) {
	d.mu.Lock()
	d.codexQueueRunFn = runner
	d.codexQueueSupportOverride = supported
	if ttl > 0 {
		d.codexQueueTTL = ttl
	}
	d.mu.Unlock()
}

func (d *Daemon) codexWakeTTL() time.Duration {
	d.mu.Lock()
	ttl := d.codexQueueTTL
	d.mu.Unlock()
	if ttl > 0 {
		return ttl
	}
	return defaultCodexQueueTTL
}

// isInstanceAlive 检查 "pid@lstart" 对应的进程是否存活；测试中优先走 procAliveFn。
func (d *Daemon) isInstanceAlive(inst string) bool {
	pidStr, start, ok := strings.Cut(inst, "@")
	if !ok {
		return true
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		return true
	}
	d.mu.Lock()
	fn := d.procAliveFn
	d.mu.Unlock()
	if fn != nil {
		return fn(pid, start)
	}
	return instanceAlive(inst)
}

// localCodexQueueSupported 检查本机 codex CLI 是否支持 queue 子命令（测试可覆写）。
func (d *Daemon) localCodexQueueSupported(ctx context.Context) (string, bool) {
	d.mu.Lock()
	override := d.codexQueueSupportOverride
	runner := d.codexQueueRunFn
	snap := append([]protocol.DeviceToolInfo(nil), d.lastToolsSnap...)
	d.mu.Unlock()
	if override != nil {
		if !*override {
			return "", false
		}
		if bin, err := d.rexToolBin(protocol.ToolCodex); err == nil && bin != "" {
			return bin, true
		}
		return "codex", true
	}
	if runner != nil {
		if bin, err := d.rexToolBin(protocol.ToolCodex); err == nil && bin != "" {
			return bin, true
		}
		return "codex", true
	}
	bin, err := d.rexToolBin(protocol.ToolCodex)
	if err != nil || bin == "" {
		return "", false
	}
	for _, t := range snap {
		if t.Tool == protocol.ToolCodex && t.Installed && t.CodexQueue {
			return bin, true
		}
	}
	if testing.Testing() && !d.rexFaked() {
		return "", false
	}
	return bin, relay.SupportsCodexQueue(ctx, bin)
}

// isCodexQueueEligible 判断会话当前是否满足「Hub 已授权 + 本机 Rex 绑定 + 本机支持 codex queue」（R-902）。
// 仅在全部条件同时成立时，才允许 Stop 放行空闲与输出原生队列角色提示。
func (d *Daemon) isCodexQueueEligible(key string) bool {
	if !strings.HasPrefix(key, protocol.ToolCodex+":") {
		return false
	}
	d.mu.Lock()
	allowed := d.codexQueueEligible[key]
	d.mu.Unlock()
	if !allowed {
		return false
	}
	l, ok := d.rexBoundCodex(key)
	if !ok {
		return false
	}
	if l.Instance != "" && !d.isInstanceAlive(l.Instance) {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, supported := d.localCodexQueueSupported(ctx)
	return supported
}

// noteSessionHookState 记录主线程实时 hook 状态，供唤醒前快速拦截运行中 / 等待权限 / 已结束场景。
func (d *Daemon) noteSessionHookState(ev protocol.Event) {
	if ev.AgentID != "" || ev.SessionID == "" {
		return
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	d.mu.Lock()
	if d.sessionHookState == nil {
		d.sessionHookState = map[string]string{}
	}
	switch ev.Name {
	case "SessionStart":
		d.sessionHookState[key] = "idle"
	case "UserPromptSubmit":
		d.sessionHookState[key] = "running"
	case "PreToolUse":
		if isAskTool(ev.ToolName) {
			d.sessionHookState[key] = "waiting_answer"
		} else if d.sessionHookState[key] != "waiting_approval" {
			d.sessionHookState[key] = "running"
		}
	case "PostToolUse", "PostToolUseFailure":
		d.sessionHookState[key] = "running"
	case "PermissionRequest":
		if isAskTool(ev.ToolName) {
			d.sessionHookState[key] = "waiting_answer"
		} else {
			d.sessionHookState[key] = "waiting_approval"
		}
	case "Notification":
		switch ev.NotifType {
		case "permission_prompt":
			d.sessionHookState[key] = "waiting_approval"
		case "idle_prompt":
			d.sessionHookState[key] = "idle"
		}
	case "Stop", "Interrupt":
		d.sessionHookState[key] = "idle"
	case "SessionEnd":
		d.sessionHookState[key] = "ended"
	}
	d.mu.Unlock()
}

func isAskTool(tool string) bool {
	return tool == "AskUserQuestion" || tool == "ExitPlanMode" || tool == "request_user_input" || tool == "ask_question" || tool == "exit_plan_mode"
}

func (d *Daemon) isSessionHookBusy(key string) bool {
	d.mu.Lock()
	st := d.sessionHookState[key]
	d.mu.Unlock()
	return st == "running" || st == "waiting_approval" || st == "waiting_answer"
}

// cancelCodexZombieWaitOnStop：Codex 已 Stop 后，仍挂着的前台以外的 ks wait 无法唤醒模型；
// 立即结束它（不标 delivered），避免后续消息被僵尸等待吞掉并制造假唤醒（R-902）。
func (d *Daemon) cancelCodexZombieWaitOnStop(key string) {
	d.mu.Lock()
	if d.waiting[key] != 0 {
		delete(d.waiting, key)
		delete(d.waitCtx, key)
		delete(d.parkedWait, key)
		if d.toolCond != nil {
			d.toolCond.Broadcast()
		}
	}
	d.mu.Unlock()
}

func (r codexQueueWakeRec) toResult() protocol.CodexQueueWakeResult {
	return protocol.CodexQueueWakeResult{
		WakeID:     r.WakeID,
		SessionKey: r.SessionKey,
		Status:     r.Status,
		QueueID:    r.QueueID,
		TurnID:     r.TurnID,
		Reason:     r.Reason,
		At:         r.UpdatedAt,
	}
}

func (d *Daemon) recordCodexWakeSent(wakeID, status string) {
	if wakeID == "" || status == "" || status == "running_cmd" {
		return
	}
	d.mu.Lock()
	if d.codexWakeSent == nil {
		d.codexWakeSent = map[string][]string{}
	}
	q := append(d.codexWakeSent[wakeID], status)
	if len(q) > 16 {
		q = q[len(q)-16:]
	}
	d.codexWakeSent[wakeID] = q
	d.mu.Unlock()
}

func (d *Daemon) popCodexWakeSentStatus(wakeID string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.codexWakeSent[wakeID]
	if len(q) == 0 {
		return "", false
	}
	st := q[0]
	if len(q) == 1 {
		delete(d.codexWakeSent, wakeID)
	} else {
		d.codexWakeSent[wakeID] = q[1:]
	}
	return st, true
}

func (d *Daemon) clearCodexWakeSentMatch(wakeID, status string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.codexWakeSent[wakeID]
	for i, s := range q {
		if s == status {
			q = append(q[:i], q[i+1:]...)
			if len(q) == 0 {
				delete(d.codexWakeSent, wakeID)
			} else {
				d.codexWakeSent[wakeID] = q
			}
			return
		}
	}
}

func (d *Daemon) sendCodexQueueResult(res protocol.CodexQueueWakeResult) {
	cp := res
	if d.sendDirect(protocol.Envelope{Type: protocol.MsgCodexQueueResult, CodexQueueResult: &cp}) {
		d.recordCodexWakeSent(cp.WakeID, cp.Status)
	}
}

// handleCodexQueueWake 处理 Hub 下发的 Codex 原生队列唤醒请求（R-902）。
// 严格核对 UUID、本机 Rex 绑定、进程存活、最新终端、空闲/非等待权限/非前台等待，
// 先落盘再执行 `codex queue --thread <UUID> --message <关联标记>`（绝不带 --resume、不带敏感正文）。
func (d *Daemon) handleCodexQueueWake(req protocol.CodexQueueWakeReq) {
	now := time.Now().UTC()
	fail := func(status, reason string) {
		d.sendCodexQueueResult(protocol.CodexQueueWakeResult{
			WakeID:     req.WakeID,
			SessionKey: req.SessionKey,
			Status:     status,
			Reason:     reason,
			At:         now,
		})
	}
	req.WakeID = strings.TrimSpace(req.WakeID)
	req.SessionKey = strings.TrimSpace(req.SessionKey)
	req.SessionID = strings.TrimSpace(req.SessionID)
	if req.WakeID == "" {
		return
	}
	if !relay.IsStrictUUID(req.SessionID) || req.SessionKey != protocol.SessionKey(protocol.ToolCodex, req.SessionID) {
		fail(protocol.CodexWakeFailed, "会话标识不是有效 UUID，拒绝排队唤醒")
		return
	}

	d.codexWakeMu.Lock()
	// 1. 幂等：同一个 WakeID 不重复执行 codex queue
	if existing, ok := d.q.codexQueueWakeGet(req.WakeID); ok {
		d.codexWakeMu.Unlock()
		if existing.Status != "running_cmd" {
			d.sendCodexQueueResult(existing.toResult())
		}
		return
	}

	// 2. 必须在本机 Rex 绑定记录中明确绑定到该 Codex 会话
	l, ok := d.rexBoundCodex(req.SessionKey)
	if !ok {
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeFailed, "该会话不是本机由纸鸢经 Rex 启动并准确绑定的 Codex 会话")
		return
	}
	if l.Instance != "" && !d.isInstanceAlive(l.Instance) {
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeFailed, "Rex 终端内的 Codex 进程已退出")
		return
	}

	// 3. 核对最新终端、前台等待与实时 hook 状态
	d.mu.Lock()
	latestInst := d.latest[req.SessionKey]
	hasWait := d.hasActiveWaitLocked(req.SessionKey)
	hookState := d.sessionHookState[req.SessionKey]
	runner := d.codexQueueRunFn
	d.mu.Unlock()

	if latestInst != "" && l.Instance != "" && latestInst != l.Instance {
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeFailed, "会话已在其他终端继续，不向原 Rex 终端排队")
		return
	}
	if hasWait {
		// 保留运行中正常前台等待：直接唤醒现有 ks wait，不额外调用 codex queue
		d.mu.Lock()
		if d.toolCond != nil {
			d.toolCond.Broadcast()
		}
		d.mu.Unlock()
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeSkipped, "会话正在前台待命")
		return
	}
	switch hookState {
	case "waiting_approval":
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeBusy, "会话正在等待终端权限确认")
		return
	case "waiting_answer":
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeBusy, "会话正在等待终端回答")
		return
	case "running":
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeBusy, "会话正在运行当前轮次")
		return
	case "ended":
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeFailed, "会话已结束")
		return
	}

	// 4. 并发保护：同一会话已有进行中的队列唤醒，绝不重发第二条 codex queue
	if active, exists := d.q.codexQueueWakeActive(req.SessionKey, now); exists && active.WakeID != req.WakeID {
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeSkipped, "已有进行中的唤醒队列")
		return
	}

	// 5. 核对本机 Codex CLI 能力
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	bin, supported := d.localCodexQueueSupported(ctx)
	if !supported {
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeFailed, "本机 Codex 暂不支持队列唤醒")
		return
	}

	// 6. 执行命令前先持久化 running_cmd，防止重连重发或 UserPromptSubmit 抢先到达漏匹配
	ttl := d.codexWakeTTL()
	rec := codexQueueWakeRec{
		WakeID:      req.WakeID,
		SessionKey:  req.SessionKey,
		SessionID:   req.SessionID,
		DecisionIDs: append([]string(nil), req.DecisionIDs...),
		Status:      "running_cmd",
		CreatedAt:   now,
		UpdatedAt:   now,
		ExpiresAt:   now.Add(ttl + 20*time.Second),
	}
	inserted, err := d.q.codexQueueWakeInsertIfAbsent(rec)
	if err != nil {
		d.codexWakeMu.Unlock()
		fail(protocol.CodexWakeFailed, "保存唤醒记录失败："+err.Error())
		return
	}
	if !inserted {
		existing, _ := d.q.codexQueueWakeGet(req.WakeID)
		d.codexWakeMu.Unlock()
		if existing.Status != "" && existing.Status != "running_cmd" {
			d.sendCodexQueueResult(existing.toResult())
		}
		return
	}
	d.codexWakeMu.Unlock()

	// 7. 仅传入无敏感信息的关联标记，绝不携带消息正文、需求标题或凭据；绝不传 --resume
	marker := protocol.FormatCodexQueueWakeMessage(req.WakeID)
	var out relay.CodexQueueOut
	if runner != nil {
		out, err = runner(ctx, bin, l.Cwd, req.SessionID, marker)
	} else {
		out, err = relay.RunCodexQueue(ctx, bin, l.Cwd, req.SessionID, marker)
	}

	doneAt := time.Now().UTC()
	if err != nil && !out.Uncertain {
		changed, _ := d.q.codexQueueWakeSetTerminal(req.WakeID, protocol.CodexWakeFailed, err.Error(), doneAt)
		if changed {
			d.sendCodexQueueResult(protocol.CodexQueueWakeResult{
				WakeID:     req.WakeID,
				SessionKey: req.SessionKey,
				Status:     protocol.CodexWakeFailed,
				Reason:     err.Error(),
				At:         doneAt,
			})
		}
		return
	}
	note := ""
	if out.Uncertain && err != nil {
		note = "命令响应丢失，等待新轮次事件确认"
	}
	changed, _ := d.q.codexQueueWakeSetQueued(req.WakeID, out.QueueID, note, doneAt, doneAt.Add(ttl))
	if changed {
		d.sendCodexQueueResult(protocol.CodexQueueWakeResult{
			WakeID:     req.WakeID,
			SessionKey: req.SessionKey,
			Status:     protocol.CodexWakeQueued,
			QueueID:    out.QueueID,
			Reason:     note,
			At:         doneAt,
		})
	}
}

// matchCodexQueueWake 在 Codex 的 UserPromptSubmit 核对关联标记（R-902）：
//   - 仅当 prompt 带有关联标记、且持久化记录存在且 session_key / session_id 严格一致时确认；
//   - 返回 matchedWakeID 非空表示本次原子确认成功，可一次性注入本会话待送达消息；
//   - isWakeEcho 为真表示 prompt 是本会话的队列唤醒回显（含重复/迟到回显），避免污染用户输入或重复注入。
func (d *Daemon) matchCodexQueueWake(ev *protocol.Event, rawPrompt string) (matchedWakeID string, isWakeEcho bool) {
	if ev.Tool != protocol.ToolCodex || ev.Name != "UserPromptSubmit" || ev.AgentID != "" {
		return "", false
	}
	token, ok := protocol.ExtractCodexQueueWakeToken(rawPrompt)
	if !ok {
		return "", false
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	rec, found := d.q.codexQueueWakeGet(token)
	if !found || rec.SessionKey != key || rec.SessionID != ev.SessionID {
		// 跨会话或未知标记：绝不确认原会话唤醒，绝不串会话。
		return "", false
	}
	// 确认属于本会话的队列唤醒回显：清理 prompt 避免写入 LastPrompt 或画成终端气泡。
	ev.Source = protocol.SourceAuto
	ev.Wake = protocol.WakeKite
	ev.Prompt = ""
	turnID := ev.TurnID
	if turnID == "" {
		turnID = ev.ID
	}
	now := time.Now().UTC()
	confirmed, err := d.q.codexQueueWakeConfirm(token, key, turnID, now)
	if err != nil {
		d.log.Warn("确认 Codex 队列唤醒失败", "wake_id", token, "err", err)
		return "", true
	}
	if !confirmed {
		// 已经确认过的重复/重放 hook：不再重确认也不再注入
		return "", true
	}
	d.sendCodexQueueResult(protocol.CodexQueueWakeResult{
		WakeID:     token,
		SessionKey: key,
		Status:     protocol.CodexWakeConfirmed,
		QueueID:    rec.QueueID,
		TurnID:     turnID,
		At:         now,
	})
	return token, true
}

// hasActiveCodexQueueWake 判断该 Codex 会话当前是否有进行中且未过期的队列唤醒（用于避免用户插话抢走待注入消息）。
func (d *Daemon) hasActiveCodexQueueWake(key string) bool {
	if !strings.HasPrefix(key, protocol.ToolCodex+":") {
		return false
	}
	_, ok := d.q.codexQueueWakeActive(key, time.Now().UTC())
	return ok
}

// extendCodexQueueWakeOnStop 在用户插话轮次结束（Stop）后，顺延仍在 Codex 队列中等待出队的唤醒过期时间。
func (d *Daemon) extendCodexQueueWakeOnStop(key string) {
	if !strings.HasPrefix(key, protocol.ToolCodex+":") {
		return
	}
	now := time.Now().UTC()
	d.q.codexQueueWakeExtend(key, now.Add(d.codexWakeTTL()), now.Add(30*time.Minute), now)
}

func (d *Daemon) ackCodexQueueResults(ids []string) {
	if len(ids) == 0 {
		return
	}
	for _, raw := range ids {
		if wakeID, st, ok := cutCompactAckKey(raw); ok {
			d.clearCodexWakeSentMatch(wakeID, st)
		}
	}
	d.q.codexQueueWakeAckWithResolver(ids, d.popCodexWakeSentStatus)
}

func (d *Daemon) resendCodexQueueResults() {
	for _, r := range d.q.codexQueueWakeUnacked() {
		d.sendCodexQueueResult(r.toResult())
	}
}

// watchCodexQueueWakes 定期检查并过期长时间未收到匹配 UserPromptSubmit 的队列唤醒记录。
func (d *Daemon) watchCodexQueueWakes(ctx context.Context) {
	tick := time.NewTicker(codexQueueWatchEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		expired := d.q.codexQueueWakeExpireDue(time.Now().UTC(), d.isSessionHookBusy)
		for _, r := range expired {
			d.sendCodexQueueResult(r.toResult())
		}
	}
}
