package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const (
	// RestartResumePrompt 是部署/后台服务重启后对原本正在运行的 agy 会话自动发送的续接提示（D-11072 #6 / R-639）。
	RestartResumePrompt = "后台服务刚刚重启，请检查当前现场（git status / 未完成步骤）后继续刚才的任务。"

	defaultManagedShutdownGrace = 15 * time.Second
	defaultManagedCancelFlush   = 2 * time.Second
	restartLoopWindow           = 3 * time.Minute
	restartLoopMax              = 2
)

type managedInFlight struct {
	id        uint64
	decID     string
	pausedSeq int64
	accepted  bool
}

type managedProc struct {
	mu         sync.Mutex
	sessionKey string
	tool       string
	convID     string
	cwd        string
	worktree   string
	role       string
	model      string
	mode       string
	readOnly   bool
	instance   string // 托管 agy ACP 子进程实例标识（<pid>@<procStart>，R-904）
	acp        *relay.ACPClient
	inTurn     bool
	turnDone   chan struct{}
	// prompts：还没返回的 session/prompt 个数。一轮进行中网页再发消息时，agy 把新消息并进这一轮，
	// 先发的那个 prompt 随即返回、会话仍在跑；最后一个返回才算这一轮结束（R-678）
	prompts int
	// R-904 受控按申请压缩运行态：compacting 为真时暂停普通消息并持久化排队；
	// lastFullyIdle 记录宿主 Stop hook 最新上报的 fullyIdle；completedReplies 记录已完成模型回复轮次；
	// drainingPausedSeq / inFlight 用于保证压缩恢复后的 FIFO 严格串行释放，且仅在 ACP 实际接受后再删除队列并记送达（S6）。
	compacting        bool
	compactReqID      string
	compactCancel     context.CancelFunc
	lastFullyIdle     *bool
	lastFullyIdleAt   time.Time
	completedReplies  int
	drainingPausedSeq int64
	inFlightSeq       uint64
	inFlight          []managedInFlight
	// denied：只读会话本轮被拒的命令或工具（R-731）。agy 遇到拒绝会直接结束本轮，
	// 本轮结束时有拒绝就自动续发一条提示让它改用只读方式继续；autoContinues 是连续自动续发的次数，用户或主调度再发消息时清零
	denied        []string
	autoContinues int
	wasParked     bool
	tailCancel    context.CancelFunc
	codexPID      int
	codexStart    string
	codexLog      string
	codexOffset   int64
}

type pendingPerm struct {
	permID      string
	sessionKey  string
	rpcID       json.RawMessage
	mp          *managedProc
	req         protocol.PermRequest
	options     []protocol.PermOption
	requestedAt time.Time
}

// SetACPStarter 供测试注入自定义的 agy acp 启动器（例如进程内模拟 ACP 协议服务端）。
func (d *Daemon) SetACPStarter(fn func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error)) {
	d.mu.Lock()
	d.acpStarter = fn
	d.mu.Unlock()
}

// SetManagedShutdownGrace 供测试缩短关闭宽限期与取消刷盘等待（默认 15s / 2s）。
func (d *Daemon) SetManagedShutdownGrace(grace, cancelFlush time.Duration) {
	d.mu.Lock()
	d.shutdownGrace = grace
	d.cancelFlush = cancelFlush
	d.mu.Unlock()
}

// SetProcAliveCheck 供测试覆写进程存活检查（用于 Codex 重启续读单测）。
func (d *Daemon) SetProcAliveCheck(fn func(pid int, procStart string) bool) {
	d.mu.Lock()
	d.procAliveFn = fn
	d.mu.Unlock()
}

func (d *Daemon) managedShutdownDurations() (grace, cancelFlush time.Duration) {
	d.mu.Lock()
	grace = d.shutdownGrace
	cancelFlush = d.cancelFlush
	d.mu.Unlock()
	if grace <= 0 {
		grace = defaultManagedShutdownGrace
	}
	if cancelFlush <= 0 {
		cancelFlush = defaultManagedCancelFlush
	}
	return grace, cancelFlush
}

func (d *Daemon) startACPClient(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
	d.mu.Lock()
	fn := d.acpStarter
	d.mu.Unlock()
	if fn != nil {
		return fn(ctx, opts)
	}
	return relay.StartACP(ctx, opts)
}

func (d *Daemon) canUseAgyACP(ctx context.Context) bool {
	d.mu.Lock()
	hasCustom := d.acpStarter != nil
	d.mu.Unlock()
	if hasCustom {
		return true
	}
	return relay.SupportsAgyACP(ctx)
}

// startManagedAgyACP 通过 agy acp --stdio 启动纸鸢托管会话，接入权限审批与重启接回（R-639）。
func (d *Daemon) startManagedAgyACP(ctx context.Context, q protocol.StartSessionReq, actualCwd, wtPath string) (relay.StartSessionOut, error) {
	mode := protocol.NormalizeAgyACPMode(q.Mode, q.ReadOnly)
	var mp *managedProc
	mp = &managedProc{
		tool:     protocol.ToolAgy,
		cwd:      actualCwd,
		worktree: wtPath,
		role:     q.Role,
		model:    q.Model,
		mode:     mode,
		readOnly: q.ReadOnly,
	}

	acp, err := d.startACPClient(ctx, relay.StartACPOpts{
		Cwd:             actualCwd,
		Model:           q.Model,
		Mode:            mode,
		ReadOnly:        q.ReadOnly,
		SkipPermissions: !q.ReadOnly,
		InitTimeout:     startSessionInitWait,
		Logf: func(format string, args ...any) {
			d.log.Info(fmt.Sprintf(format, args...), "tool", protocol.ToolAgy, "req_id", q.ReqID)
		},
		OnPermission: func(ev relay.ACPPermEvent) {
			d.onACPPermission(mp, ev)
		},
		OnUpdate: func(ev relay.ACPUpdateEvent) {
			d.onACPUpdate(mp, ev)
		},
		OnExit: func(err error) {
			d.onACPExit(mp, err)
		},
	})
	if err != nil {
		return relay.StartSessionOut{}, err
	}

	sid := acp.SessionID()
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	model := q.Model
	if m := acp.Model(); m != "" {
		model = m // 简写已对到完整模型 ID（R-731），记录和上报都用实际生效的
	}
	pid := acp.PID()
	_, pstart, _, _ := procQuery(pid)
	inst := acpInstanceID(pid, pstart)
	mp.mu.Lock()
	mp.sessionKey = key
	mp.convID = sid
	mp.acp = acp
	mp.model = model
	mp.instance = inst
	mp.mu.Unlock()

	d.mu.Lock()
	if d.managed == nil {
		d.managed = map[string]*managedProc{}
	}
	d.managed[key] = mp
	delete(d.recoverKeys, key) // 本次运行重新开的，不归重启接回的那批（R-677）
	d.mu.Unlock()
	_ = d.q.managedUpsert(managedSessionRec{
		SessionKey:   key,
		Tool:         protocol.ToolAgy,
		ConvID:       sid,
		PID:          pid,
		ProcStart:    pstart,
		Cwd:          actualCwd,
		WorktreePath: wtPath,
		Role:         q.Role,
		Model:        model,
		Mode:         mode,
		ReadOnly:     q.ReadOnly,
		State:        "starting",
		InitPrompt:   q.Prompt,
		InitDone:     false,
		UpdatedAt:    time.Now(),
	})

	// 上报 SessionStart 事件，让 Hub 立即知晓会话目录与执行模式
	d.enqueueManagedEvent(protocol.Event{
		ID:        eventID(),
		Time:      time.Now(),
		Tool:      protocol.ToolAgy,
		Name:      "SessionStart",
		SessionID: sid,
		Cwd:       actualCwd,
		Model:     model,
		PermMode:  mode,
		Source:    "managed_acp",
		Git:       d.git.get(actualCwd),
	})

	// 首轮提示异步执行，避免阻塞 StartSession RPC 返回
	d.reportCompactCaps()
	go d.runManagedAgyTurn(mp, q.Prompt, nil, true)

	return relay.StartSessionOut{
		Tool:           protocol.ToolAgy,
		ConversationID: sid,
		SessionKey:     key,
		PID:            pid,
	}, nil
}

func (d *Daemon) enqueueManagedEvent(ev protocol.Event) {
	if err := d.q.pushEvent(ev); err != nil {
		d.log.Warn("托管会话事件入队失败", "event", ev.Name, "err", err)
		return
	}
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

func (d *Daemon) isSessionParked(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.waiting[key] > 0 || d.parkedWait[key] > 0
}

func (d *Daemon) isShuttingDown() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.shuttingDown
}

// readOnlyAutoContinueMax：只读会话因拒绝而中断时，连续自动续发的上限（R-731），防止反复被拒来回打转。
const readOnlyAutoContinueMax = 3

// readOnlyContinuePrompt 是只读会话本轮因命令被拒而中断后自动续发的提示（R-731）。
func readOnlyContinuePrompt(denied []string) string {
	what := "刚才的操作"
	if len(denied) > 0 {
		what = "刚才的命令「" + strings.Join(denied, "」「") + "」"
	}
	return "纸鸢：" + what + "在只读会话里被拒绝，本轮因此中断。不要重试，也不要换个写法绕过；" +
		"改用 agy 自带的读文件和搜索工具，或只用 | 相连的只读命令（grep、rg、cat、head、tail、ls、wc、find、git log / show / diff / status / blame、ks），" +
		"继续完成上面的任务。确实需要写文件或执行的部分，在结论里写明，不要尝试执行。"
}

func (d *Daemon) commitManagedPromptAccepted(key, decID string, pausedSeq int64) {
	if pausedSeq > 0 && d.q != nil {
		d.q.compactPausedDelete(pausedSeq)
	}
	if decID != "" {
		d.noteRecentPromptDecID(key, decID)
		if d.q != nil {
			_ = d.q.pushDelivery(protocol.Delivery{
				DecisionID: decID,
				SessionKey: key,
				TurnID:     "acp-prompt",
				Time:       time.Now(),
			})
			d.wake()
		}
	}
}

// confirmOldestManagedPromptAccepted 在 agy 收到 UserPromptSubmit hook 时将最早一条未确认的 ACP prompt 标为已接受，
// 立即删除其暂缓队列项并写入送达回执（在随后的 injectionFor 之前完成，避免重复注入或抢消费下一条）。
func (d *Daemon) confirmOldestManagedPromptAccepted(key string) {
	d.mu.Lock()
	mp := d.managed[key]
	d.mu.Unlock()
	if mp == nil {
		return
	}
	var decID string
	var pausedSeq int64
	var commit bool
	mp.mu.Lock()
	for i := range mp.inFlight {
		if !mp.inFlight[i].accepted {
			mp.inFlight[i].accepted = true
			decID = mp.inFlight[i].decID
			pausedSeq = mp.inFlight[i].pausedSeq
			commit = true
			break
		}
	}
	mp.mu.Unlock()
	if commit {
		d.commitManagedPromptAccepted(key, decID, pausedSeq)
	}
}

func (d *Daemon) confirmManagedInFlightByID(mp *managedProc, key string, flightID uint64) {
	if flightID == 0 {
		return
	}
	var decID string
	var pausedSeq int64
	var commit bool
	mp.mu.Lock()
	for i := range mp.inFlight {
		if mp.inFlight[i].id == flightID && !mp.inFlight[i].accepted {
			mp.inFlight[i].accepted = true
			decID = mp.inFlight[i].decID
			pausedSeq = mp.inFlight[i].pausedSeq
			commit = true
			break
		}
	}
	mp.mu.Unlock()
	if commit {
		d.commitManagedPromptAccepted(key, decID, pausedSeq)
	}
}

// finishManagedInFlight 在 acp.Prompt 返回后收口本次 prompt 跟踪项：
//   - acceptIfPending=true（Prompt 成功返回）：若尚未由 hook 确认，立即补确认并记送达、删队头；
//   - acceptIfPending=false（Prompt 报错失败且未被接受）：保留暂缓队列项且不记送达，并撤销 recentPrompt 标记以便重试。
func (d *Daemon) finishManagedInFlight(mp *managedProc, key string, flightID uint64, acceptIfPending bool) {
	if flightID == 0 {
		return
	}
	var entry managedInFlight
	found := false
	mp.mu.Lock()
	for i, it := range mp.inFlight {
		if it.id == flightID {
			entry = it
			found = true
			mp.inFlight = append(mp.inFlight[:i], mp.inFlight[i+1:]...)
			break
		}
	}
	mp.mu.Unlock()
	if !found || entry.accepted {
		return
	}
	if acceptIfPending {
		d.commitManagedPromptAccepted(key, entry.decID, entry.pausedSeq)
		return
	}
	if entry.decID != "" {
		d.clearRecentPromptDecID(key, entry.decID)
	}
}

// runManagedAgyTurn 在一个托管 agy acp 会话上执行一轮 session/prompt，并维护持久化状态。
// 这是用户、主调度或接回时发起的一轮：清零只读会话的自动续发计数（R-731）。
func (d *Daemon) runManagedAgyTurn(mp *managedProc, prompt string, images []relay.ACPImage, isInit bool) {
	d.runManagedAgyTurnWithMeta(mp, prompt, images, isInit, "", 0)
}

func (d *Daemon) runManagedAgyTurnWithMeta(mp *managedProc, prompt string, images []relay.ACPImage, isInit bool, decID string, pausedSeq int64) {
	mp.mu.Lock()
	mp.autoContinues = 0
	mp.mu.Unlock()
	d.runManagedAgyTurnInner(mp, prompt, images, isInit, decID, pausedSeq)
}

func (d *Daemon) runManagedAgyTurnInner(mp *managedProc, prompt string, images []relay.ACPImage, isInit bool, decID string, pausedSeq int64) {
	clearDraining := func() {
		if pausedSeq == 0 {
			return
		}
		mp.mu.Lock()
		if mp.drainingPausedSeq == pausedSeq {
			mp.drainingPausedSeq = 0
		}
		mp.mu.Unlock()
	}
	if d.isShuttingDown() {
		clearDraining()
		return
	}
	mp.mu.Lock()
	acp := mp.acp
	key := mp.sessionKey
	convID := mp.convID
	cwd := mp.cwd
	mode := mp.mode
	if acp == nil || !acp.Alive() {
		if pausedSeq > 0 && mp.drainingPausedSeq == pausedSeq {
			mp.drainingPausedSeq = 0
		}
		mp.mu.Unlock()
		return
	}
	if mp.turnDone == nil {
		mp.turnDone = make(chan struct{})
	}
	done := mp.turnDone
	if mp.prompts == 0 {
		mp.denied = nil // 新的一轮从头记拒绝
	}
	mp.prompts++
	mp.inTurn = true
	mp.lastFullyIdle = nil
	var flightID uint64
	if decID != "" || pausedSeq > 0 {
		mp.inFlightSeq++
		flightID = mp.inFlightSeq
		mp.inFlight = append(mp.inFlight, managedInFlight{
			id:        flightID,
			decID:     decID,
			pausedSeq: pausedSeq,
		})
	}
	mp.mu.Unlock()

	if decID != "" {
		// 预先登记为当前在途直发消息，防止 ACP 触发的本轮 UserPromptSubmit hook 把同一条消息再当作历史/待收消息重复注入；
		// 若 ACP 未接受即报错，将在 finishManagedInFlight 中清除该标记并保留暂缓队列项。
		d.noteRecentPromptDecID(key, decID)
	}

	d.q.managedUpdateState(key, "running", false, false)
	stopBase, _ := d.agyStopState(key) // 本轮开始时已上送的 Stop 计数，返回时据此判断要不要补发（R-710）

	var onSent func()
	if pausedSeq == 0 && flightID != 0 {
		// 非压缩暂缓的直发/插话消息：写入存活 ACP 通道成功后即可记送达；若管道写入失败则绝不记送达。
		// 压缩暂缓队列消息（pausedSeq > 0）必须等宿主 hook 或 ACP 正常返回后再删队头并记送达，避免失败丢消息（S6）。
		onSent = func() {
			d.confirmManagedInFlightByID(mp, key, flightID)
		}
	}
	res, err := acp.PromptWithOnSent(context.Background(), prompt, images, onSent)

	// 在释放 turnDone 与启动下一条 drain 前完成本次 prompt 的接受确认或失败回退。
	d.finishManagedInFlight(mp, key, flightID, err == nil)

	mp.mu.Lock()
	mp.prompts--
	last := mp.prompts <= 0
	if last {
		mp.prompts = 0
		mp.inTurn = false
		if mp.turnDone == done {
			close(done)
			mp.turnDone = nil
		}
	}
	if pausedSeq > 0 && mp.drainingPausedSeq == pausedSeq {
		mp.drainingPausedSeq = 0
	}
	mp.mu.Unlock()

	if d.isShuttingDown() {
		// 正在优雅重启：由 shutdownManagedSessions 负责落盘 interrupted_by_restart 或 parked
		return
	}
	if !last {
		// 这个 prompt 被后发的消息并进了同一轮（R-678）：会话还在跑，不记空闲、不补结束
		return
	}

	if err != nil {
		d.log.Warn("托管 agy 会话本轮执行结束并报错", "session", key, "err", err)
		if !acp.Alive() {
			return
		}
		d.q.managedUpdateState(key, "idle", isInit, false)
		// 出错但进程仍在：本轮已结束，hub 没收到 Stop 就补一条，免得一直显示运行中（R-710）
		d.fillManagedAgyStop(mp, stopBase, "")
		return
	}

	if res.StopReason != "cancelled" && !d.isSessionParked(key) {
		if next, ok := mp.takeReadOnlyContinue(); ok {
			// 只读会话本轮因拒绝而中断（R-731）：不记空闲、不补结束，直接续发一轮让它改用只读方式继续
			d.log.Info("只读会话本轮因拒绝中断，自动续发提示", "session", key)
			if isInit {
				d.q.managedUpdateState(key, "running", true, false)
			}
			go d.runManagedAgyTurnInner(mp, next, nil, false, "", 0)
			return
		}
	}
	nextState := "idle"
	if d.isSessionParked(key) {
		nextState = "parked"
	}
	d.q.managedUpdateState(key, nextState, true, true)
	if res.StopReason == "cancelled" {
		d.enqueueManagedEvent(protocol.Event{
			ID:        eventID(),
			Time:      time.Now(),
			Tool:      protocol.ToolAgy,
			Name:      "Stop",
			SessionID: convID,
			Cwd:       cwd,
			PermMode:  mode,
			Reply:     res.ReplyText,
			LastReply: res.ReplyText,
		})
		return
	}
	// 其他结束方式（end_turn、max_tokens、refusal 等）：agy 通常自己发 Stop hook；
	// 没发的（如工具被拒后模型直接结束本轮）由 daemon 补发（R-710）
	d.fillManagedAgyStop(mp, stopBase, res.ReplyText)
	if res.ReplyText != "" {
		mp.mu.Lock()
		mp.completedReplies++
		mp.mu.Unlock()
	} else {
		tp := d.resolveManagedAgyTranscript(key, convID)
		if tp != "" && readAgyTranscriptMeta(tp).hasModelReply {
			mp.mu.Lock()
			if mp.completedReplies == 0 {
				mp.completedReplies = 1
			}
			mp.mu.Unlock()
		}
	}
	d.reportCompactCaps()
	d.maybeScheduleCompact(key)
	if !d.isCompactRunning(key) {
		if !d.drainCompactPausedPrompts(key, true) {
			d.maybeWakeManagedAgyForDecisions(key)
		}
	}
}

func isMutatingTool(toolName, toolKind string) bool {
	kind := strings.ToLower(strings.TrimSpace(toolKind))
	name := strings.ToLower(strings.TrimSpace(toolName))
	if kind == "edit" || kind == "execute" || kind == "delete" {
		return true
	}
	switch name {
	case "write_file", "edit_file", "delete_file", "run_command", "bash", "apply_patch":
		return true
	}
	return false
}

// onACPPermission 处理 agy acp 服务端发来的 session/request_permission（R-639 / D-11072 #5）。
func (d *Daemon) onACPPermission(mp *managedProc, ev relay.ACPPermEvent) {
	mp.mu.Lock()
	key := mp.sessionKey
	readOnly := mp.readOnly
	acp := mp.acp
	mode := mp.mode
	mp.mu.Unlock()

	if acp == nil {
		return
	}

	// 只读会话放行单纯的 ks 命令（R-709 / D-14212 第 1 点）和管道相连的只读命令（R-715 / D-14372）：
	// 评审、顾问要靠 ks role 拿身份、ks req 交意见，读代码要 grep、git log 等；
	// 解析严格，带拼接、替换、重定向的一律落到下面的兜底拒绝。只给「仅本次允许」，绝不「总是允许」。
	if readOnly && readOnlyAllowsCommand(ev) {
		if allowID := pickAllowOnceOption(ev.Options); allowID != "" {
			d.log.Info("只读会话放行命令", "session", key, "tool", ev.ToolName, "cmd", permCmdBrief(ev))
			if err := acp.ReplyPermission(ev.RPCID, allowID, false); err != nil {
				d.log.Warn("只读会话放行命令失败", "session", key, "err", err)
			}
			return
		}
	}

	// 只读会话（评审 / 顾问）硬兜底：即使 plan 模式外泄了写/执行请求，daemon 也直接拒绝，绝不放行。
	if readOnly && isMutatingTool(ev.ToolName, ev.ToolKind) {
		d.log.Info("只读会话拦截写/执行工具请求并自动拒绝", "session", key, "tool", ev.ToolName, "kind", ev.ToolKind, "cmd", permCmdBrief(ev))
		mp.noteDenied(ev)
		denyID := pickPermOption(ev.Options, false)
		_ = acp.ReplyPermission(ev.RPCID, denyID, false)
		return
	}

	// 可写会话（开发等）与终端 agy 一致，不卡在审批（R-652 / D-10683）：启动时已带 --dangerously-skip-permissions，
	// agy 仍发来的授权请求（如旧版本或接回的老进程）由 daemon 直接批准，不推授权卡；危险操作靠提示词里的危险操作约束守住。
	if !readOnly {
		allowID := pickAutoAllowOption(ev.Options)
		d.log.Info("可写托管会话的授权请求自动批准", "session", key, "tool", ev.ToolName, "kind", ev.ToolKind, "option", allowID)
		if err := acp.ReplyPermission(ev.RPCID, allowID, false); err != nil {
			d.log.Warn("自动批准 agy acp 授权请求失败", "session", key, "tool", ev.ToolName, "err", err)
		}
		return
	}

	permID := protocol.NewID()
	req := protocol.PermRequest{
		PermID:      permID,
		SessionKey:  key,
		ToolCallID:  ev.ToolCallID,
		ToolName:    ev.ToolName,
		ToolKind:    ev.ToolKind,
		Title:       ev.Title,
		Summary:     ev.Summary,
		RawInput:    ev.RawInput,
		Reason:      ev.Reason,
		Mode:        ev.Mode,
		Options:     ev.Options,
		RequestedAt: time.Now(),
	}
	if req.Mode == "" {
		req.Mode = mode
	}

	d.mu.Lock()
	if d.pendingPerms == nil {
		d.pendingPerms = map[string]*pendingPerm{}
	}
	d.pendingPerms[permID] = &pendingPerm{
		permID:      permID,
		sessionKey:  key,
		rpcID:       ev.RPCID,
		mp:          mp,
		req:         req,
		options:     ev.Options,
		requestedAt: req.RequestedAt,
	}
	d.mu.Unlock()

	d.sendDirect(protocol.Envelope{
		Type:        protocol.MsgPermRequest,
		PermRequest: &req,
	})
}

// pickAutoAllowOption 为自动批准挑选项：优先 allow_always（本会话同类操作不再问），其次 allow_once 等其它 allow 类（R-652）。
func pickAutoAllowOption(options []protocol.PermOption) string {
	for _, o := range options {
		if o.Kind == "allow_always" {
			return o.OptionID
		}
	}
	return pickPermOption(options, true)
}

func pickPermOption(options []protocol.PermOption, approved bool) string {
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

// resendPendingPerms 在 WS 重连后补发尚未答复的授权请求（Hub 按 PermID 幂等去重）。
func (d *Daemon) resendPendingPerms() {
	d.mu.Lock()
	list := make([]protocol.PermRequest, 0, len(d.pendingPerms))
	for _, pp := range d.pendingPerms {
		list = append(list, pp.req)
	}
	d.mu.Unlock()
	for i := range list {
		req := list[i]
		d.sendDirect(protocol.Envelope{
			Type:        protocol.MsgPermRequest,
			PermRequest: &req,
		})
	}
}

// handlePermReply 将 Hub 下发的用户授权决定回传给等待中的 agy acp 进程（R-639）。
func (d *Daemon) handlePermReply(reply protocol.PermReply) {
	d.mu.Lock()
	pp := d.pendingPerms[reply.PermID]
	delete(d.pendingPerms, reply.PermID)
	d.mu.Unlock()
	if pp == nil || pp.mp == nil {
		return
	}
	pp.mp.mu.Lock()
	acp := pp.mp.acp
	pp.mp.mu.Unlock()
	if acp == nil || !acp.Alive() {
		return
	}
	if reply.Reason == "cancelled" {
		_ = acp.ReplyPermission(pp.rpcID, "", true)
		return
	}
	optID := strings.TrimSpace(reply.OptionID)
	if optID == "" {
		optID = pickPermOption(pp.options, reply.Approved)
	}
	if err := acp.ReplyPermission(pp.rpcID, optID, false); err != nil {
		d.log.Warn("回传 agy acp 授权决定失败", "session", reply.SessionKey, "perm_id", reply.PermID, "err", err)
	}
}

func (d *Daemon) onACPUpdate(mp *managedProc, ev relay.ACPUpdateEvent) {
	mp.mu.Lock()
	key := mp.sessionKey
	mode := mp.mode
	model := mp.model
	mp.mu.Unlock()
	if ev.Kind == "usage_update" && ev.ContextUsed > 0 && key != "" {
		d.noteContext(protocol.SessionContext{
			Key:   key,
			Used:  ev.ContextUsed,
			Max:   ev.ContextMax,
			Model: model,
		})
	}
	if ev.Kind == "current_mode_update" && ev.ModeID != "" && ev.ModeID != mode {
		mp.mu.Lock()
		mp.mode = ev.ModeID
		mp.mu.Unlock()
		d.reportCompactCaps()
	}
	if ev.Kind == "config_option_update" {
		changed := false
		mp.mu.Lock()
		if ev.ModeID != "" && ev.ModeID != mp.mode {
			mp.mode = ev.ModeID
			changed = true
		}
		if ev.ModelID != "" && ev.ModelID != mp.model {
			mp.model = ev.ModelID
			changed = true
		}
		newModel := mp.model
		mp.mu.Unlock()
		if changed {
			if newModel != "" && key != "" {
				d.q.managedUpdateModel(key, newModel)
			}
			d.reportCompactCaps()
		}
	}
	if ev.Kind == "available_commands_update" && key != "" {
		d.reportCompactCaps()
	}
}

func (d *Daemon) onACPExit(mp *managedProc, err error) {
	mp.mu.Lock()
	key := mp.sessionKey
	inst := mp.instance
	mp.mu.Unlock()
	if key == "" {
		return
	}
	// 清理该会话未完成的授权请求
	d.mu.Lock()
	for id, pp := range d.pendingPerms {
		if pp.sessionKey == key {
			delete(d.pendingPerms, id)
		}
	}
	d.mu.Unlock()
	if d.isShuttingDown() {
		return
	}
	if d.q != nil {
		if rec, ok := d.q.compactActiveForSession(key); ok && rec.Instance == inst && rec.Status == protocol.CompactWaitingIdle {
			d.finishCompactTerminal(rec, protocol.CompactCancelled, rec.Source, "托管 agy ACP 进程已退出，待执行的压缩申请已取消")
		}
	}
	d.reportCompactCaps()
	d.log.Info("托管 agy acp 进程已退出", "session", key, "err", err)
}

// handlePromptSession 收到网页发给纸鸢开启会话的后续消息/引导时，驱动 agy acp 下一轮或追加引导（R-639）。
// 若会话正在执行或恢复受控压缩（R-904），或暂缓队列仍有未完成消息，则按 FIFO 持久化入队，绝不插队越过更早的消息（S6）。
func (d *Daemon) handlePromptSession(req protocol.PromptSessionReq) {
	if d.pausePromptIfCompacting(req) {
		return
	}
	d.mu.Lock()
	mp := d.managed[req.SessionKey]
	parked := d.waiting[req.SessionKey] > 0 || d.parkedWait[req.SessionKey] > 0
	d.mu.Unlock()
	if mp == nil {
		return
	}
	// 若会话当前正挂在 ks wait 上，由 MsgDecisions 唤醒 ks wait 投递，避免重复送达
	if parked {
		return
	}
	mp.mu.Lock()
	acp := mp.acp
	tool := mp.tool
	compacting := mp.compacting
	draining := mp.drainingPausedSeq != 0
	mp.mu.Unlock()
	if compacting || draining || (d.q != nil && d.q.compactPausedCount(req.SessionKey) > 0) {
		_ = d.q.compactPausedPush(req)
		if !compacting && !draining {
			d.drainCompactPausedPrompts(req.SessionKey, true)
		}
		return
	}
	if tool != protocol.ToolAgy || acp == nil || !acp.Alive() {
		return
	}
	d.dispatchManagedPrompt(mp, req, 0)
}

func (d *Daemon) dispatchManagedPrompt(mp *managedProc, req protocol.PromptSessionReq, pausedSeq int64) {
	mp.mu.Lock()
	acp := mp.acp
	tool := mp.tool
	busy := mp.inTurn
	mp.mu.Unlock()
	if tool != protocol.ToolAgy || acp == nil || !acp.Alive() {
		if pausedSeq > 0 {
			mp.mu.Lock()
			if mp.drainingPausedSeq == pausedSeq {
				mp.drainingPausedSeq = 0
			}
			mp.mu.Unlock()
		}
		return
	}
	if busy {
		// 本轮进行中：agy 把这句话并进正在跑的这一轮，当场回答；记下来，好把回答单独上报（R-678）
		d.noteAgyMidAsk(req.SessionKey, req.Text, time.Now())
	}

	var imgs []relay.ACPImage
	for _, f := range req.Files {
		d.fetchAttachment(f)
		localPath := AttachmentPath(f)
		if _, err := os.Stat(localPath); err != nil {
			continue
		}
		if protocol.IsImage(f.Mime) {
			if data, err := os.ReadFile(localPath); err == nil {
				imgs = append(imgs, relay.ACPImage{Data: data, MimeType: f.Mime, Path: localPath})
				continue
			}
		}
		imgs = append(imgs, relay.ACPImage{Path: localPath})
	}

	go d.runManagedAgyTurnWithMeta(mp, req.Text, imgs, false, req.DecisionID, pausedSeq)
}

// handleCancelTurn 干净中止纸鸢开启会话的当前轮次并保留会话本身（R-639）。
func (d *Daemon) handleCancelTurn(req protocol.CancelTurnReq) {
	d.handleCompactCancel(protocol.CompactCancelReq{SessionKey: req.SessionKey, Reason: "用户已中止当前轮次"})
	d.mu.Lock()
	mp := d.managed[req.SessionKey]
	var toCancel []*pendingPerm
	for id, pp := range d.pendingPerms {
		if pp.sessionKey == req.SessionKey {
			toCancel = append(toCancel, pp)
			delete(d.pendingPerms, id)
		}
	}
	d.mu.Unlock()
	if mp == nil {
		return
	}
	mp.mu.Lock()
	acp := mp.acp
	tool := mp.tool
	codexPID := mp.codexPID
	mp.mu.Unlock()

	for _, pp := range toCancel {
		if acp != nil && acp.Alive() {
			_ = acp.ReplyPermission(pp.rpcID, "", true)
		}
	}
	if tool == protocol.ToolAgy && acp != nil && acp.Alive() {
		_ = acp.Cancel()
	} else if tool == protocol.ToolCodex && codexPID > 0 {
		_ = killProc(codexPID, false)
	}
}

// hasActiveManaged 判断会话当前是否由本 daemon 活跃托管中（用于防止重启接回后 checkInstances 误按旧 PID 补发 SessionEnd，R-639）。
func (d *Daemon) hasActiveManaged(sessionKey string) bool {
	d.mu.Lock()
	mp := d.managed[sessionKey]
	d.mu.Unlock()
	if mp == nil {
		return false
	}
	mp.mu.Lock()
	defer mp.mu.Unlock()
	if mp.tool == protocol.ToolAgy {
		return mp.acp != nil && mp.acp.Alive()
	}
	if mp.tool == protocol.ToolCodex {
		return d.isCodexAlive(mp.codexPID, mp.codexStart)
	}
	return false
}

// closeManagedSession 在用户明确结束会话（kill / SessionEnd）时关闭 ACP 进程并标记 ended，避免重启误接回。
func (d *Daemon) closeManagedSession(sessionKey string) {
	d.mu.Lock()
	mp := d.managed[sessionKey]
	delete(d.managed, sessionKey)
	for id, pp := range d.pendingPerms {
		if pp.sessionKey == sessionKey {
			delete(d.pendingPerms, id)
		}
	}
	d.mu.Unlock()
	d.q.managedMarkEnded(sessionKey)
	if mp == nil {
		return
	}
	mp.mu.Lock()
	acp := mp.acp
	cancel := mp.tailCancel
	mp.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if acp != nil {
		_ = acp.Close()
	}
}

// endManagedSession 直接结束纸鸢开的托管会话（R-656，主调度 / 主助理 ks session stop 或收尾后自动结束）：
//  1. 先关掉托管进程（agy acp 进程 / codex exec 进程），这样会话不会再开始新的一轮、不再调用模型；
//  2. 再放开这个会话挂着的 ks wait（返回 replaced），残留的 ks wait 进程随之退出；
//  3. 记为 ended，后台服务重启后不再接回。
//
// 本机没有这个托管会话（已退出 / 已被关掉）时返回 gone，Hub 照常记为已结束。
func (d *Daemon) endManagedSession(key string) protocol.KillResult {
	if key == "" {
		return protocol.KillResult{Result: protocol.StopRefused, Detail: "缺少会话"}
	}
	d.mu.Lock()
	mp := d.managed[key]
	d.mu.Unlock()
	res := protocol.KillResult{Result: protocol.StopGone, Detail: "托管进程已不在"}
	if mp != nil {
		mp.mu.Lock()
		tool, acp, pid, start := mp.tool, mp.acp, mp.codexPID, mp.codexStart
		mp.mu.Unlock()
		switch {
		case tool == protocol.ToolAgy && acp != nil && acp.Alive():
			res = protocol.KillResult{Result: protocol.StopExited}
		case tool == protocol.ToolCodex && d.isCodexAlive(pid, start):
			_ = killProc(pid, false)
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && d.isCodexAlive(pid, start) {
				time.Sleep(100 * time.Millisecond)
			}
			res = protocol.KillResult{Result: protocol.StopExited}
			if d.isCodexAlive(pid, start) {
				_ = killProc(pid, true)
				res = protocol.KillResult{Result: protocol.StopKilled}
			}
		}
	}
	// closeManagedSession 关 agy acp（先正常停止，2 秒后强制），停 Codex 尾读，落盘 ended
	d.closeManagedSession(key)
	d.mu.Lock()
	delete(d.waiting, key)
	delete(d.waitCtx, key)
	delete(d.parkedWait, key)
	d.toolCond.Broadcast()
	d.mu.Unlock()
	return res
}

// shutdownManagedSessions 在 daemon 收到 SIGTERM 优雅退出时执行（D-11072 #6 / R-639）：
// 1. 给正在运行的 agy acp 短回合最多 15 秒自然收尾；
// 2. 仍未结束的发 session/cancel（最多等 2 秒刷盘），落盘 state = interrupted_by_restart；
// 3. 待命 / 空闲的 agy 会话落盘 parked / idle 后关闭子进程；
// 4. Codex 独立进程组不杀进程，只停尾读协程并保存最新字节偏移，重启后零中断续读。
func (d *Daemon) shutdownManagedSessions() {
	d.mu.Lock()
	d.shuttingDown = true
	list := make([]*managedProc, 0, len(d.managed))
	for _, mp := range d.managed {
		list = append(list, mp)
	}
	d.mu.Unlock()
	if len(list) == 0 {
		return
	}

	grace, cancelFlush := d.managedShutdownDurations()

	var agyProcs []*managedProc
	var runningTurns []chan struct{}
	for _, mp := range list {
		mp.mu.Lock()
		if mp.tool == protocol.ToolCodex {
			if mp.tailCancel != nil {
				mp.tailCancel()
			}
			// Codex 子进程在独立进程组里继续运行，不杀进程！
			d.q.managedUpdateCodexOffset(mp.sessionKey, mp.codexOffset, "running")
			mp.mu.Unlock()
			continue
		}
		if mp.tool == protocol.ToolAgy {
			agyProcs = append(agyProcs, mp)
			if mp.inTurn && mp.turnDone != nil {
				runningTurns = append(runningTurns, mp.turnDone)
			}
		}
		mp.mu.Unlock()
	}

	// 1. 若有正在干活的 agy 回合，最多等 15 秒自然收尾
	if len(runningTurns) > 0 && grace > 0 {
		allDone := make(chan struct{})
		go func() {
			for _, ch := range runningTurns {
				<-ch
			}
			close(allDone)
		}()
		select {
		case <-allDone:
		case <-time.After(grace):
		}
	}

	// 2. 对超时仍在运行的回合发 session/cancel 并等最多 2 秒刷盘，标为 interrupted_by_restart
	for _, mp := range agyProcs {
		mp.mu.Lock()
		stillRunning := mp.inTurn
		wasCompacting := mp.compacting
		turnDone := mp.turnDone
		acp := mp.acp
		key := mp.sessionKey
		mp.mu.Unlock()

		if wasCompacting {
			// 压缩执行期间重启：落盘 idle 避免重启后自动发 RestartResumePrompt 干扰压缩对账（R-904）。
			if acp != nil && acp.Alive() {
				_ = acp.Cancel()
			}
			d.q.managedUpdateState(key, "idle", false, false)
		} else if stillRunning {
			if acp != nil && acp.Alive() {
				_ = acp.Cancel()
			}
			if turnDone != nil && cancelFlush > 0 {
				select {
				case <-turnDone:
				case <-time.After(cancelFlush):
				}
			}
			d.q.managedUpdateState(key, "interrupted_by_restart", false, false)
		} else {
			st := "idle"
			if d.isSessionParked(key) {
				st = "parked"
			}
			d.q.managedUpdateState(key, st, false, false)
		}
		if acp != nil {
			_ = acp.Close()
		}
	}
}

// recoverManagedSessions 在 daemon 启动时扫描未结束的 managed_sessions 并自动接回（D-11072 #6 / R-639）：
// - agy acp：重拉进程 + session/resume（退回 session/load）+ 必须重发 session/set_mode 恢复原模式；
//   - 重启前正在干活（interrupted_by_restart / running）：记录时间线并自动发送「请检查现场继续」（带 3 分钟防循环保护）；
//   - 重启前待命 / 空闲（parked / idle）：静默接回，不发任何提示词；
//
// - Codex：核对 pid + proc_start，从上次 log_offset 续读 NDJSON 输出直至结束。
func (d *Daemon) recoverManagedSessions(ctx context.Context) {
	recs := d.q.managedListActive()
	if len(recs) == 0 {
		return
	}
	for _, rec := range recs {
		if ctx.Err() != nil {
			return
		}
		switch rec.Tool {
		case protocol.ToolAgy:
			d.recoverAgySession(ctx, rec)
		case protocol.ToolCodex:
			d.startCodexTailer(ctx, rec)
		}
	}
}

func (d *Daemon) recoverAgySession(ctx context.Context, rec managedSessionRec) {
	mode := protocol.NormalizeAgyACPMode(rec.Mode, rec.ReadOnly)
	mp := &managedProc{
		sessionKey: rec.SessionKey,
		tool:       protocol.ToolAgy,
		convID:     rec.ConvID,
		cwd:        rec.Cwd,
		worktree:   rec.WorktreePath,
		role:       rec.Role,
		model:      rec.Model,
		mode:       mode,
		readOnly:   rec.ReadOnly,
		wasParked:  rec.State == "parked",
	}

	acp, err := d.startACPClient(ctx, relay.StartACPOpts{
		Cwd:             rec.Cwd,
		Model:           rec.Model,
		Mode:            mode,
		ReadOnly:        rec.ReadOnly,
		SkipPermissions: !rec.ReadOnly,
		ResumeSessionID: rec.ConvID,
		InitTimeout:     startSessionInitWait,
		Logf: func(format string, args ...any) {
			d.log.Info(fmt.Sprintf(format, args...), "session", rec.SessionKey, "recover", true)
		},
		OnPermission: func(ev relay.ACPPermEvent) {
			d.onACPPermission(mp, ev)
		},
		OnUpdate: func(ev relay.ACPUpdateEvent) {
			d.onACPUpdate(mp, ev)
		},
		OnExit: func(err error) {
			d.onACPExit(mp, err)
		},
	})
	if err != nil {
		d.log.Warn("重启后接回 agy acp 会话失败", "session", rec.SessionKey, "err", err)
		return
	}

	pid := acp.PID()
	_, pstart, _, _ := procQuery(pid)
	inst := acpInstanceID(pid, pstart)
	tp := d.resolveManagedAgyTranscript(rec.SessionKey, rec.ConvID)
	hasReply := tp != "" && readAgyTranscriptMeta(tp).hasModelReply
	mp.mu.Lock()
	mp.acp = acp
	mp.instance = inst
	if m := acp.Model(); m != "" {
		mp.model = m
	}
	if hasReply {
		mp.completedReplies = 1
	}
	mp.mu.Unlock()

	d.mu.Lock()
	if d.managed == nil {
		d.managed = map[string]*managedProc{}
	}
	d.managed[rec.SessionKey] = mp
	d.mu.Unlock()
	d.reportCompactCaps()

	d.log.Info("重启后已接回 agy acp 会话", "session", rec.SessionKey, "prev_state", rec.State, "mode", mode)

	switch rec.State {
	case "interrupted_by_restart", "running":
		// 单次重启防循环保护：3 分钟内已连续重启续发 >= 2 次则停止自动重发
		if rec.RestartCount >= restartLoopMax && !rec.LastRestartAt.IsZero() && time.Since(rec.LastRestartAt) < restartLoopWindow {
			d.log.Warn("3 分钟内连续重启中断次数过多，暂停自动续发提示", "session", rec.SessionKey, "count", rec.RestartCount)
			d.q.managedUpdateState(rec.SessionKey, "idle", false, false)
			return
		}
		d.q.managedRecordRestart(rec.SessionKey, rec.RestartCount+1, time.Now(), "running")
		go d.runManagedAgyTurn(mp, RestartResumePrompt, nil, false)
	case "starting":
		if !rec.InitDone && strings.TrimSpace(rec.InitPrompt) != "" {
			go d.runManagedAgyTurn(mp, rec.InitPrompt, nil, true)
		} else {
			d.q.managedUpdateState(rec.SessionKey, "idle", true, false)
		}
	default:
		// parked / idle：静默接回，保持原状态，不发送提示词
		d.q.managedUpdateState(rec.SessionKey, rec.State, false, false)
	}
}

// registerCodexManaged 在拉起 codex exec 后持久化记录并启动 NDJSON 尾读协程（R-639）。
func (d *Daemon) registerCodexManaged(ctx context.Context, out relay.StartSessionOut, q protocol.StartSessionReq, actualCwd, wtPath string) {
	if out.SessionKey == "" || out.LogPath == "" {
		return
	}
	_, pstart, _, _ := procQuery(out.PID)
	rec := managedSessionRec{
		SessionKey:   out.SessionKey,
		Tool:         protocol.ToolCodex,
		ConvID:       out.ConversationID,
		PID:          out.PID,
		ProcStart:    pstart,
		Cwd:          actualCwd,
		WorktreePath: wtPath,
		Role:         q.Role,
		Model:        q.Model,
		Mode:         q.Mode,
		ReadOnly:     q.ReadOnly,
		LogPath:      out.LogPath,
		LogOffset:    0,
		State:        "running",
		InitPrompt:   q.Prompt,
		InitDone:     true,
		UpdatedAt:    time.Now(),
	}
	_ = d.q.managedUpsert(rec)
	d.dropRecoverKey(rec.SessionKey) // 本次运行重新开的，不归重启接回的那批（R-677）
	d.startCodexTailer(ctx, rec)
}

func (d *Daemon) isCodexAlive(pid int, procStart string) bool {
	if pid <= 0 {
		return false
	}
	d.mu.Lock()
	fn := d.procAliveFn
	d.mu.Unlock()
	if fn != nil {
		return fn(pid, procStart)
	}
	_, start, _, ok := procQuery(pid)
	if !ok {
		return false
	}
	if procStart != "" && start != "" && start != procStart {
		return false
	}
	return true
}

// startCodexTailer 启动（或重启后续接）对 Codex NDJSON 日志文件的尾读协程（D-11072 #6 / R-639）。
func (d *Daemon) startCodexTailer(ctx context.Context, rec managedSessionRec) {
	if rec.LogPath == "" {
		return
	}
	tctx, cancel := context.WithCancel(ctx)
	mp := &managedProc{
		sessionKey:  rec.SessionKey,
		tool:        protocol.ToolCodex,
		convID:      rec.ConvID,
		cwd:         rec.Cwd,
		worktree:    rec.WorktreePath,
		role:        rec.Role,
		model:       rec.Model,
		mode:        rec.Mode,
		readOnly:    rec.ReadOnly,
		tailCancel:  cancel,
		codexPID:    rec.PID,
		codexStart:  rec.ProcStart,
		codexLog:    rec.LogPath,
		codexOffset: rec.LogOffset,
	}

	d.mu.Lock()
	if d.managed == nil {
		d.managed = map[string]*managedProc{}
	}
	if old := d.managed[rec.SessionKey]; old != nil && old.tailCancel != nil {
		old.tailCancel()
	}
	d.managed[rec.SessionKey] = mp
	d.mu.Unlock()

	go d.tailCodexLoop(tctx, mp)
}

func (d *Daemon) tailCodexLoop(ctx context.Context, mp *managedProc) {
	offset := mp.codexOffset
	var lastAgentText string
	turnEnded := false

	consume := func() {
		evs, nextOff, err := relay.ReadCodexLogFrom(mp.codexLog, offset)
		if err != nil {
			return
		}
		if nextOff == offset && len(evs) == 0 {
			return
		}
		offset = nextOff
		mp.mu.Lock()
		mp.codexOffset = offset
		mp.mu.Unlock()

		for _, ev := range evs {
			switch ev.Type {
			case "item.started":
				if ev.ItemType == "command_execution" && ev.Command != "" {
					d.enqueueManagedEvent(protocol.Event{
						ID:        eventID(),
						Time:      time.Now(),
						Tool:      protocol.ToolCodex,
						Name:      "PreToolUse",
						SessionID: mp.convID,
						Cwd:       mp.cwd,
						ToolName:  "shell",
						ToolUseID: ev.ItemID,
						ToolBrief: ev.Command,
					})
				}
			case "item.completed":
				if ev.ItemType == "command_execution" {
					d.enqueueManagedEvent(protocol.Event{
						ID:        eventID(),
						Time:      time.Now(),
						Tool:      protocol.ToolCodex,
						Name:      "PostToolUse",
						SessionID: mp.convID,
						Cwd:       mp.cwd,
						ToolName:  "shell",
						ToolUseID: ev.ItemID,
						ToolBrief: ev.Command,
					})
				} else if ev.ItemType == "agent_message" && ev.Text != "" {
					lastAgentText = ev.Text
				}
			case "turn.completed":
				turnEnded = true
				d.enqueueManagedEvent(protocol.Event{
					ID:        eventID(),
					Time:      time.Now(),
					Tool:      protocol.ToolCodex,
					Name:      "Stop",
					SessionID: mp.convID,
					Cwd:       mp.cwd,
					Reply:     lastAgentText,
					LastReply: lastAgentText,
				})
			case "turn.failed", "error":
				turnEnded = true
				reply := ev.ErrorMsg
				if reply == "" {
					reply = lastAgentText
				}
				d.enqueueManagedEvent(protocol.Event{
					ID:        eventID(),
					Time:      time.Now(),
					Tool:      protocol.ToolCodex,
					Name:      "Stop",
					SessionID: mp.convID,
					Cwd:       mp.cwd,
					Reply:     reply,
					LastReply: reply,
				})
			}
		}
		st := "running"
		if turnEnded {
			st = "idle"
		}
		d.q.managedUpdateCodexOffset(mp.sessionKey, offset, st)
	}

	// 启动后立即消费一次（补读重启间隙写出的内容）
	consume()
	if turnEnded {
		return
	}

	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			consume()
			return
		case <-tick.C:
			consume()
			if turnEnded {
				return
			}
			if !d.isCodexAlive(mp.codexPID, mp.codexStart) {
				// 进程已退出，再补读一次尾部确保不漏最后一行
				consume()
				if !turnEnded {
					d.q.managedUpdateCodexOffset(mp.sessionKey, offset, "idle")
				}
				return
			}
		}
	}
}

// noteDenied 记下只读会话本轮被拒的命令或工具（R-731），本轮结束时据此自动续发。
func (mp *managedProc) noteDenied(ev relay.ACPPermEvent) {
	what := permCmdBrief(ev)
	if what == "" {
		what = strings.TrimSpace(ev.ToolName)
	}
	mp.mu.Lock()
	defer mp.mu.Unlock()
	if len(mp.denied) < 3 && what != "" {
		mp.denied = append(mp.denied, what)
	} else if what == "" && len(mp.denied) == 0 {
		mp.denied = append(mp.denied, "")
	}
}

// takeReadOnlyContinue 在只读会话本轮有拒绝、且连续自动续发未到上限时，返回要续发的提示并计数（R-731）。
func (mp *managedProc) takeReadOnlyContinue() (string, bool) {
	mp.mu.Lock()
	defer mp.mu.Unlock()
	if !mp.readOnly || len(mp.denied) == 0 || mp.autoContinues >= readOnlyAutoContinueMax {
		mp.denied = nil
		return "", false
	}
	var named []string
	for _, w := range mp.denied {
		if w != "" {
			named = append(named, w)
		}
	}
	mp.denied = nil
	mp.autoContinues++
	return readOnlyContinuePrompt(named), true
}
