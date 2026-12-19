package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

// 挂起等待（D-10）：Agent 做完一段后在后台运行 ks wait。Hub 推来针对该会话的新答复、修改意见或留言时，
// 这里返回与 hook 注入相同的文字并结束，Agent 随即被唤醒继续。只因你的人工输入唤醒，不做定时续跑；
// 超过最长等待时间安静结束。同一会话只保留最新的一个等待。

// 单次待命时长的默认值与允许上限按工具分别定义在 protocol.WaitLimits（R-419）：
//   - Claude Code：默认 55 分钟，上限 720 分钟
//   - Codex：默认 480 分钟（8 小时），上限 1440 分钟
//   - Antigravity（agy）：默认 480 分钟（8 小时），上限 1440 分钟

// dshWaitText：DSH 的待命由 Host 插件负责，模型自己调 ks wait 时用它说明情况并立即返回。
const dshWaitText = "[Kitestring] 这个 DSH 会话由纸鸢插件自动待命：结束这一轮即可，插件会在空闲时接住后续消息，不需要运行 ks wait。"

// duplicateWaitDenyReason：同会话已有活跃 ks wait 时，PreToolUse hook 拦截重复调用并提示沿用旧等待（R-435）。
const duplicateWaitDenyReason = "[Kitestring] 本会话已有运行中的 ks wait 后台等待，已沿用该等待，无需重复运行；直接结束本轮即可，有新消息时会通过原有等待唤醒你。"

// activeWaitHint：同会话挂着活跃的后台 ks wait 时，用户发话（UserPromptSubmit）预先告知会话不用重复再挂（R-488）。
const activeWaitHint = "[Kitestring] ks wait 仍在后台运行，本轮结束前不用再挂；只有收到 ks wait 结束的通知后才重新挂。\n"

// waitDiscardedHow 按会话所用工具给出 ks wait 的正确挂法（R-666），与身份提示词里的写法一致。
func waitDiscardedHow(tool string) string {
	switch tool {
	case protocol.ToolCodex:
		return "在前台运行 ks wait，不加重定向和 &，运行期间一直等它结束"
	case protocol.ToolAgy:
		return "用 run_command 后台运行 ks wait（WaitMsBeforeAsync=500 且 BypassSandbox=true），不加重定向和 &"
	}
	return "用 Bash 工具的 run_in_background 运行 ks wait（工具超时设得比单次待命时长长），不加重定向和 &"
}

// waitDiscardedText：ks wait 的输出被丢弃时给 agent 看的说明（R-666）。
func waitDiscardedText(tool string) string {
	return "[Kitestring] 这次 ks wait 的输出被丢弃了（重定向到 /dev/null 或用 & 脱离了工具的后台运行），等待期间收到的消息你看不到，所以没有挂上，消息也没有标为已送达。请改为" + waitDiscardedHow(tool) + "。"
}

var (
	waitStdoutDiscardRe = regexp.MustCompile(`(?i)(?:^|\s)(?:1|&)?>>?\s*(?:/dev/null|nul)(?:\s|$)|>&\s*(?:/dev/null|nul)(?:\s|$)`)
)

// waitCommandDiscardsOutput 判断一条直接运行 ks wait 的 shell 命令是否丢弃了它的输出：
// stdout 重定向到 /dev/null（NUL），或用单个 & 脱离工具的后台运行（R-666）。
func waitCommandDiscardsOutput(cmd string) bool {
	for _, stmt := range splitShellStatements(cmd) {
		if tokens, _ := splitShellTokens(stmt); len(tokens) < 2 {
			continue
		}
		if !strings.Contains(stmt, "wait") {
			continue
		}
		if _, ok := parseDirectWaitCommand(stmt); !ok {
			continue
		}
		t := strings.TrimSpace(stmt)
		if waitStdoutDiscardRe.MatchString(t) || (strings.HasSuffix(t, "&") && !strings.HasSuffix(t, ">&")) {
			return true
		}
	}
	return false
}

// discardedWaitDeny 在 PreToolUse 拦下输出被丢弃的 ks wait（R-666），并记下，会话这一轮结束时 Stop 再提醒一次。
func (d *Daemon) discardedWaitDeny(ev protocol.Event, payload map[string]any) string {
	if ev.Name != "PreToolUse" || ev.AgentID != "" || !isShellTool(ev.ToolName) {
		return ""
	}
	in, ok := payload["tool_input"].(map[string]any)
	if !ok || !waitCommandDiscardsOutput(shellCommand(in)) {
		return ""
	}
	return waitDiscardedText(ev.Tool)
}

// WaitResult 是 /wait 的返回：reason 为 delivered、timeout、replaced、canceled、already_waiting。
type WaitResult struct {
	Reason          string `json:"reason"`
	Text            string `json:"text,omitempty"`
	Session         string `json:"session_key,omitempty"`
	Timeout         string `json:"timeout,omitempty"`           // 实际用的最长等待时间
	Resident        bool   `json:"resident,omitempty"`          // 会话是 PM / 开发，要求常驻在线：超时后接着等（R-83）
	Lite            bool   `json:"lite,omitempty"`              // 会话是轻接入（R-359）：超时就结束本轮，不续挂
	KeepOnlineUntil string `json:"keep_online_until,omitempty"` // 锁定在线截止时间（RFC3339，超时时仍有效才填，R-421）
	Error           string `json:"error,omitempty"`
}

func (d *Daemon) handleWait(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/json")
	key := q.Get("session_key")
	inst := ""
	if key == "" {
		ppid, _ := strconv.Atoi(q.Get("ppid"))
		if inst = d.agentInstance(ppid); inst != "" {
			d.mu.Lock()
			key = d.instances[inst]
			d.mu.Unlock()
		}
	}
	if key != "" && inst != "" && d.isStale(key, inst) {
		// 同一对话在更新的终端里继续了：这个较早终端不再领活（R-70）
		_ = json.NewEncoder(w).Encode(WaitResult{Reason: "stale", Session: key, Text: staleText})
		return
	}
	tool, sid, ok := strings.Cut(key, ":")
	// DSH 插件带上自己 Host 的实例（R-251）：同一会话开在两个 Host 时，较早的那个不再挂等待，
	// 免得两边每隔一会儿就互相接管。Claude / Codex 的实例仍按 ppid 推断，不走这里。
	if tool == protocol.ToolDSH && q.Get("via") == "plugin" && inst == "" {
		if pi := q.Get("instance"); pi != "" && d.isStale(key, pi) {
			_ = json.NewEncoder(w).Encode(WaitResult{Reason: "stale", Session: key, Text: staleText})
			return
		}
	}
	if !ok || sid == "" {
		_ = json.NewEncoder(w).Encode(WaitResult{Error: "认不出当前会话：请在 Claude Code / Codex / DSH 的对话里运行，或用 --session tool:id 指定"})
		return
	}
	// DSH 由 Host 插件用 via=plugin 走同一个 /wait 接口待命；模型自己跑 ks wait 时直接返回，
	// 避免插件已经待命的情况下再多挂一层前台等待（那种等待会占着回合不放）。
	if tool == protocol.ToolDSH && q.Get("via") != "plugin" {
		_ = json.NewEncoder(w).Encode(WaitResult{Reason: "disabled", Session: key, Text: dshWaitText})
		return
	}
	// 输出被丢弃（R-666）：这次等待不算挂上，也不取走消息，留给下次 ks wait 或 Stop hook 补送。
	if q.Get("discarded") == "1" {
		d.mu.Lock()
		if d.discardedWait == nil {
			d.discardedWait = map[string]bool{}
		}
		d.discardedWait[key] = true
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(WaitResult{Reason: "discarded", Session: key, Text: waitDiscardedText(tool)})
		return
	}
	timeout, limit := protocol.WaitBounds(tool)
	if v, err := time.ParseDuration(q.Get("timeout")); err == nil && v > 0 {
		timeout = min(v, limit)
	}
	until := time.Now().Add(timeout).UTC()
	// ks wait 进入待命前立即触发一次本会话 transcript 增量扫，确保前台待命前最后一条可见答复零等待上送（R-909）。
	if d.liveMsgs != nil {
		d.liveMsgs.scanKeyNow(key)
	}

	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	go func() {
		<-ctx.Done()
		d.mu.Lock()
		d.toolCond.Broadcast()
		d.mu.Unlock()
	}()

	d.mu.Lock()
	if d.hasActiveWaitLocked(key) {
		// 兜底（R-435 / D-5913）：同对话已有存活的长连接等待时，绝不踢掉旧等待；
		// 新调用立刻返回 already_waiting 沿用旧等待。仅旧连接已断时才走下面的接替逻辑，
		// 避免引发「被新等待接替」空唤醒，同时不破坏 D-1192 补列逻辑。
		delete(d.stopBlocks, key)
		lite := d.roles[key] == roles.Lite
		d.mu.Unlock()
		_ = json.NewEncoder(w).Encode(WaitResult{
			Reason:   "already_waiting",
			Session:  key,
			Timeout:  timeout.String(),
			Resident: d.resident(key),
			Lite:     lite,
		})
		return
	}
	d.waitSeq++
	my := d.waitSeq
	delete(d.stopBlocks, key)          // 已按要求挂上，不再算连续拦下
	delete(d.parkedWait, key)          // 新的一次等待，尚未经 Stop 放行进入待命
	delete(d.pendingWaitDelivery, key) // 发起了新的 ks wait，上一次 ks wait 的待补送正文已过时（R-474）
	d.mu.Unlock()

	reason := ""
	deliveredText := ""
	reportedWait := false
	everParked := false
	delivering := false
	defer func() {
		if delivering {
			d.finishWaitDelivery(key, tool, "")
		}
	}()

	for {
		d.mu.Lock()
		wasParked := everParked
		if d.hasFreshLocked(key) {
			// 已有待送达内容：直接尝试领取并投递，不把 waiting[key] 暴露为“挂着待命”，
			// 避免并发到达的 Stop hook 误判为已挂上而放行（R-431）。
			delete(d.waiting, key)
			delete(d.waitCtx, key)
			if !wasParked {
				d.incWaitDeliveringLocked(key)
				delivering = true
			}
			d.toolCond.Broadcast() // 让同一会话较早的等待退出（reason="replaced"）
			if !reportedWait {
				d.reportWait(tool, sid, protocol.EventWait, "", &until, waitOn(q.Get("on")))
				reportedWait = true
			}
			d.mu.Unlock()
		} else {
			if d.waiting == nil {
				d.waiting = map[string]int64{}
			}
			if d.waitCtx == nil {
				d.waitCtx = map[string]context.Context{}
			}
			d.waiting[key] = my
			d.waitCtx[key] = r.Context()
			if everParked {
				d.markWaitParkedLocked(key, my)
			}
			d.toolCond.Broadcast() // 让同一会话较早的已断等待退出
			if !reportedWait {
				// 在锁里入队：Stop 的宽限期（stopGuard）一看到挂上就放行并重新打时间戳、取新 ID，
				// 这样 KsWait 一定先入队、时间更早，Hub 不会把它当成乱序的旧事件丢掉（R-108）。
				d.reportWait(tool, sid, protocol.EventWait, "", &until, waitOn(q.Get("on")))
				reportedWait = true
			}
			waitReason := ""
			for waitReason == "" {
				switch {
				case d.waiting[key] != my:
					waitReason = "replaced"
				case d.hasFreshLocked(key):
					waitReason = "delivered"
				case r.Context().Err() != nil:
					waitReason = "canceled"
				case ctx.Err() != nil:
					waitReason = "timeout"
				default:
					d.toolCond.Wait()
				}
			}
			if d.parkedWait[key] == my {
				wasParked = true
				everParked = true
				delete(d.parkedWait, key)
			}
			if d.waiting[key] == my {
				delete(d.waiting, key)
				delete(d.waitCtx, key)
			}
			if waitReason != "delivered" {
				reason = waitReason
				d.mu.Unlock()
				break
			}
			if !wasParked {
				d.incWaitDeliveringLocked(key)
				delivering = true
			}
			d.mu.Unlock()
		}

		// 在锁外执行投递（含向 Hub 原子领取）；若目标消息恰好被撤回或短暂领取失败导致无正文可送，
		// 绝不把空的 "delivered" 返回给 Agent，而是释放投递标记后回到等待。
		text := d.injection(protocol.Event{Name: "UserPromptSubmit", Tool: tool, SessionID: sid, TurnID: "ks-wait", Instance: inst})
		if text != "" {
			deliveredText = text
			reason = "delivered"
			if delivering {
				delivering = false
				d.finishWaitDelivery(key, tool, deliveredText)
			}
			break
		}
		if delivering {
			delivering = false
			d.finishWaitDelivery(key, tool, "")
		}
		if r.Context().Err() != nil {
			reason = "canceled"
			break
		}
		if ctx.Err() != nil {
			reason = "timeout"
			break
		}
		d.mu.Lock()
		stillFresh := d.hasFreshLocked(key)
		d.mu.Unlock()
		if stillFresh {
			select {
			case <-ctx.Done():
			case <-time.After(250 * time.Millisecond):
			}
		}
	}

	d.liteEndWait(key, reason)
	d.mu.Lock()
	lite := d.roles[key] == roles.Lite
	d.mu.Unlock()
	res := WaitResult{Reason: reason, Session: key, Timeout: timeout.String(), Resident: d.resident(key), Lite: lite, Text: deliveredText}
	if reason == "timeout" {
		if until, locked := d.keepOnlineUntil(key, time.Now()); locked {
			res.KeepOnlineUntil = until.UTC().Format(time.RFC3339)
		}
	}
	if reason != "replaced" {
		d.reportWait(tool, sid, protocol.EventWaitEnd, reason, nil, "")
	}
	_ = json.NewEncoder(w).Encode(res)
}

// waitOn 规整 /wait 的 on 参数；空或不合法时返回空（沿用上次的订阅）。
func waitOn(v string) string {
	if v == "" {
		return ""
	}
	out, err := protocol.ParseWaitOn(v)
	if err != nil {
		return ""
	}
	return out
}

// hasFreshLocked：该会话是否有还没送达、会唤醒 ks wait 的答复 / 修改意见 / 留言。静默消息（Quiet，R-198）不算，
// 它留到下一轮或别的消息唤醒时一并注入。需要 Hub 原子领取的网页消息在断线期间不唤醒；压缩中及暂缓队列中的消息不提前唤醒。调用方持有 d.mu。
func (d *Daemon) hasFreshLocked(key string) bool {
	if d.isCompactRunningLocked(key) {
		return false
	}
	var paused map[string]bool
	if d.q != nil {
		paused = d.q.compactPausedDecisionIDs(key)
	}
	for _, dec := range d.decisions {
		if dec.SessionKey != key || dec.Delivered || dec.Quiet || d.q.wasDelivered(dec.ID, key) {
			continue
		}
		if paused[dec.ID] {
			continue
		}
		if needsHubClaim(dec) && !d.connected && d.claimDecisionFn == nil {
			continue
		}
		return true
	}
	return false
}

// reportWait 把等待开始 / 结束作为合成事件上报，Hub 据此显示“挂起等你”。
// waitOn 是 ks wait 开始时随事件上报的订阅（R-164）；不认识的值当作没给（沿用上次）。
func (d *Daemon) reportWait(tool, sid, name, reason string, until *time.Time, waitOn string) {
	ev := protocol.Event{ID: eventID(), Time: time.Now().UTC(), Tool: tool, Name: name, SessionID: sid, Reason: reason, Until: until, WaitOn: waitOn}
	if err := d.q.pushEvent(ev); err != nil {
		d.log.Warn("上报挂起等待失败", "err", err)
	}
	d.wake()
}

// watchInstances 每分钟检查一次本机见过的 agent 进程是否还在（进程号 + 启动时间都对得上）。
// 终端被直接关掉时 Claude Code / Codex 来不及发 SessionEnd，会话会一直显示运行中；
// 这里替它补发一条 SessionEnd，Hub 按“最新终端”规则决定是否结束会话。
func (d *Daemon) watchInstances(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		d.mu.Lock()
		insts := make(map[string]string, len(d.instances))
		for k, v := range d.instances {
			insts[k] = v
		}
		d.mu.Unlock()
		d.checkInstances(instanceAlive)
	}
}

// seedInstances 记下 Hub 下发的会话终端实例（R-204）：daemon 重启后内存里没有它们，进程在重启前后退出就永远没人补发结束。
func (d *Daemon) seedInstances(list []protocol.SessionInstance) {
	d.mu.Lock()
	defer d.mu.Unlock()
	add := func(inst, key string) {
		if inst == "" {
			return
		}
		for _, k := range d.seeded[inst] {
			if k == key {
				return
			}
		}
		d.seeded[inst] = append(d.seeded[inst], key)
	}
	for _, x := range list {
		add(x.Instance, x.Key)
		add(x.PrevInstance, x.Key)
	}
}

// checkInstances 核对本机见过的（含 Hub 下发的）终端实例，进程不在了就补发 SessionEnd。
func (d *Daemon) checkInstances(alive func(string) bool) {
	d.mu.Lock()
	keys := map[string]map[string]bool{}
	for inst, key := range d.instances {
		keys[inst] = map[string]bool{key: true}
	}
	for inst, ks := range d.seeded {
		if keys[inst] == nil {
			keys[inst] = map[string]bool{}
		}
		for _, k := range ks {
			keys[inst][k] = true
		}
	}
	// 一个 DSH Host 承载的全部会话（R-251）：instances 只记得最后一个
	for inst, set := range d.dshInst {
		if keys[inst] == nil {
			keys[inst] = map[string]bool{}
		}
		for k := range set {
			keys[inst][k] = true
		}
	}
	d.mu.Unlock()
	for inst, set := range keys {
		if d.lostPendingAny(set) {
			continue // 失联核对还没做（R-674），由 checkLost 处理
		}
		if d.awaitingRecoverAny(set) {
			continue // 重启后正在接回托管会话（R-677）：接回做完再核对，免得把正在接回的会话收掉
		}
		if alive(inst) {
			continue
		}
		d.mu.Lock()
		delete(d.instances, inst)
		delete(d.seeded, inst)
		delete(d.dshInst, inst)
		for key := range set {
			if d.latest[key] == inst {
				delete(d.latest, key) // 最新终端没了，较早的那个重新领活
			}
		}
		delete(d.staleWarn, inst)
		d.mu.Unlock()
		for key := range set {
			if d.hasActiveManaged(key) {
				continue
			}
			tool, sid, ok := strings.Cut(key, ":")
			if !ok {
				continue
			}
			ev := protocol.Event{ID: eventID(), Time: time.Now().UTC(), Tool: tool, Name: "SessionEnd", SessionID: sid, Reason: "process_gone", Instance: inst}
			if err := d.q.pushEvent(ev); err != nil {
				d.log.Warn("补发会话结束失败", "err", err)
				continue
			}
			d.log.Info("agent 进程已退出，补发会话结束", "session", key)
			d.endManagedRecord(key) // 托管记录一并标为结束，重启后不再接回（R-677）
			d.wake()
		}
	}
}

// instanceAlive：“进程号@启动时间”对应的进程是否仍在运行。
func instanceAlive(inst string) bool {
	pid, start, ok := strings.Cut(inst, "@")
	if !ok {
		return true
	}
	n, err := strconv.Atoi(pid)
	if err != nil {
		return true
	}
	_, s, _, alive := procQuery(n)
	return alive && s == start
}

// handleWaitCheck：ks wait 开始前的自查（R-117）。从对话记录里读最新一段回复，连同会话键交给 Hub，
// Hub 返回名下待处理事项与要输出的提示；Hub 连不上时返回空（不影响等待）。
func (d *Daemon) handleWaitCheck(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	w.Header().Set("Content-Type", "application/json")
	key := q.Get("session_key")
	if key == "" {
		ppid, _ := strconv.Atoi(q.Get("ppid"))
		if inst := d.agentInstance(ppid); inst != "" {
			d.mu.Lock()
			key = d.instances[inst]
			d.mu.Unlock()
		}
	}
	if key == "" {
		_, _ = w.Write([]byte("{}"))
		return
	}
	after := q.Get("after") == "timeout" // ks wait 超时醒来后的复查（R-272）：空等累计到点时 Hub 记为下线
	dedupe := q.Get("dedupe") == "1"     // ks wait 启动前自查带 dedupe=1（R-435）：已有存活等待时直接返回，不消耗 Hub 的 waitReplay
	d.mu.Lock()
	if !after && dedupe && d.hasActiveWaitLocked(key) {
		delete(d.stopBlocks, key)
		d.mu.Unlock()
		// 已有存活的长连接等待（R-435 / D-5913）：直接通知 ks wait 退出沿用旧等待，不消耗 Hub 的 waitReplay（保护 D-1192）。
		_, _ = w.Write([]byte(`{"already_waiting":true}`))
		return
	}
	tp := ""
	if info := d.sessions[key]; info != nil {
		tp = info.transcript
	}
	d.mu.Unlock()
	body, _ := json.Marshal(map[string]any{"text": latestReply(tp), "after_timeout": after, "wait_on": q.Get("on")})
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.currentHubURL()+"/api/agent/sessions/"+url.PathEscape(key)+"/wait-check", bytes.NewReader(body))
	if err != nil {
		_, _ = w.Write([]byte("{}"))
		return
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		_, _ = w.Write([]byte("{}"))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && strings.Contains(q.Get("on"), protocol.OnHookPrefix) {
			var herr struct {
				Detail string `json:"detail"`
				Title  string `json:"title"`
			}
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			msg := strings.TrimSpace(string(raw))
			if json.Unmarshal(raw, &herr) == nil && herr.Detail != "" {
				msg = herr.Detail
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
			return
		}
		_, _ = w.Write([]byte("{}"))
		return
	}
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var c struct {
		Offline bool `json:"offline"`
		Retired bool `json:"retired"`
	}
	if json.Unmarshal(out, &c) == nil && (c.Offline || c.Retired) {
		// 空等下线（R-272）或已交接（R-224）：不等 Hub 重新下发身份，先在本机去掉，会话写完交接结束本轮时 Stop hook 不再拦
		d.mu.Lock()
		delete(d.roles, key)
		delete(d.keepOnline, key)
		delete(d.stopBlocks, key)
		delete(d.pendingWaitDelivery, key)
		d.mu.Unlock()
	}
	_, _ = w.Write(out)
}

// latestReply 从对话记录尾部读出 Agent 最新的一段文字回复（Claude Code 与 Codex 的格式都认）；读不到时返回空。
// Claude Code 在后台运行 ks wait 时这一轮还没结束，最新的回复只在对话记录里，Hub 存的还是上一轮的。
func latestReply(path string) string {
	buf := readTail(path, 512<<10)
	if len(buf) == 0 {
		return ""
	}
	lines := bytes.Split(buf, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var x struct {
			Type    string `json:"type"`
			Message struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Payload struct {
				Type    string          `json:"type"`
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &x) != nil {
			continue
		}
		if strings.HasPrefix(x.Type, "") {
			_ = x // 保留下方 switch 判断结构
		}
		var content json.RawMessage
		switch {
		case x.Type == "assistant" && x.Message.Role == "assistant": // Claude Code
			content = x.Message.Content
		case x.Type == "response_item" && x.Payload.Type == "message" && x.Payload.Role == "assistant": // Codex
			content = x.Payload.Content
		default:
			if reply := agyReplyFromTail(line); reply != "" {
				return reply
			}
			continue
		}
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(content, &parts) != nil {
			continue
		}
		var texts []string
		for _, p := range parts {
			if (p.Type == "text" || p.Type == "output_text") && strings.TrimSpace(p.Text) != "" {
				texts = append(texts, strings.TrimSpace(p.Text))
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n\n")
		}
	}
	return ""
}

// activeWaitLocked 返回会话 key 当前是否已有存活的 ks wait 长连接及序号（R-435）。调用方持有 d.mu。
func (d *Daemon) activeWaitLocked(key string) (int64, bool) {
	seq := d.waiting[key]
	if seq == 0 {
		return 0, false
	}
	if c := d.waitCtx[key]; c != nil && c.Err() != nil {
		return 0, false
	}
	return seq, true
}

// hasActiveWaitLocked 判断会话 key 是否已有存活的 ks wait 长连接（R-435）。调用方持有 d.mu。
func (d *Daemon) hasActiveWaitLocked(key string) bool {
	_, ok := d.activeWaitLocked(key)
	return ok
}

// activeWaitNote 在用户发话（UserPromptSubmit）时检查本会话是否已有活跃的后台 ks wait（R-488）：
// 有则返回提示，避免会话答复后按习惯再次调用 ks wait 被拦截多走一步；无活跃等待时返回空串。
func (d *Daemon) activeWaitNote(ev protocol.Event) string {
	if ev.Name != "UserPromptSubmit" || ev.AgentID != "" || ev.Tool == protocol.ToolDSH {
		return ""
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	d.mu.Lock()
	active := d.hasActiveWaitLocked(key)
	d.mu.Unlock()
	if !active {
		return ""
	}
	return activeWaitHint
}

// duplicateWaitDeny 在 PreToolUse hook 检测同会话重复调用 ks wait（R-435）：
// 仅当本次 shell 命令直接运行 ks wait（且未显式指定其他会话、非 --help），且 daemon 上同会话已有存活长连接时拦截。
func (d *Daemon) duplicateWaitDeny(ev protocol.Event, payload map[string]any) string {
	if ev.Name != "PreToolUse" || ev.AgentID != "" || !isShellTool(ev.ToolName) {
		return ""
	}
	in, ok := payload["tool_input"].(map[string]any)
	if !ok {
		return ""
	}
	targetSession, isWait := parseDirectWaitCommand(shellCommand(in))
	if !isWait {
		return ""
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	if targetSession != "" && targetSession != key {
		return ""
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.hasActiveWaitLocked(key) {
		return ""
	}
	delete(d.stopBlocks, key)
	return duplicateWaitDenyReason
}

// parseDirectWaitCommand 严格判断一条 shell 命令是否为直接执行 ks wait（允许前置 cd / 环境变量 / 重定向，
// 避免误拦 rg "ks wait"、git commit -m "... ks wait ..." 或含其他业务动作的复合命令）。
// 返回显式 --session 值（未传则为空）与是否命中。
func parseDirectWaitCommand(cmd string) (string, bool) {
	stmts := splitShellStatements(cmd)
	if len(stmts) == 0 {
		return "", false
	}
	foundWait := false
	targetSession := ""
	for _, stmt := range stmts {
		tokens, hasPipe := splitShellTokens(stmt)
		if hasPipe || len(tokens) == 0 {
			return "", false
		}
		// 跳过行首的 KEY=VAL 环境变量赋值
		i := 0
		for i < len(tokens) && isEnvAssignToken(tokens[i]) {
			i++
		}
		if i == len(tokens) {
			continue // 纯环境变量赋值语句
		}
		tokens = tokens[i:]
		// 允许前置 cd / export 语句
		if tokens[0] == "cd" || tokens[0] == "export" {
			continue
		}
		// 跳过常见的薄包装命令（env / exec / nice [-n N]）
		for len(tokens) > 0 {
			switch tokens[0] {
			case "env":
				tokens = tokens[1:]
				for len(tokens) > 0 && (isEnvAssignToken(tokens[0]) || strings.HasPrefix(tokens[0], "-")) {
					tokens = tokens[1:]
				}
			case "exec":
				tokens = tokens[1:]
			case "nice":
				tokens = tokens[1:]
				if len(tokens) >= 2 && tokens[0] == "-n" {
					tokens = tokens[2:]
				} else if len(tokens) >= 1 && strings.HasPrefix(tokens[0], "-n") {
					tokens = tokens[1:]
				}
			default:
				goto doneWrap
			}
		}
	doneWrap:
		if len(tokens) < 2 {
			return "", false
		}
		base := strings.TrimSuffix(strings.ToLower(filepath.Base(tokens[0])), ".exe")
		if base != "ks" || tokens[1] != "wait" {
			return "", false
		}
		if foundWait {
			return "", false
		}
		foundWait = true
		for j := 2; j < len(tokens); j++ {
			tok := tokens[j]
			switch {
			case tok == "-h" || tok == "--help" || tok == "-help":
				return "", false
			case (tok == "--session" || tok == "-session") && j+1 < len(tokens):
				targetSession = tokens[j+1]
				j++
			case strings.HasPrefix(tok, "--session="):
				targetSession = strings.TrimPrefix(tok, "--session=")
			case strings.HasPrefix(tok, "-session="):
				targetSession = strings.TrimPrefix(tok, "-session=")
			}
		}
	}
	return targetSession, foundWait
}

func isEnvAssignToken(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9' && i > 0) || c == '_') {
			return false
		}
	}
	return true
}

// splitShellStatements 按顶层命令分隔符（&&、||、;、换行）切分，忽略引号内部内容。
func splitShellStatements(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) {
				cur.WriteByte(c)
				i++
				cur.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
			}
			cur.WriteByte(c)
			continue
		}
		if c == '\\' && i+1 < len(s) {
			cur.WriteByte(c)
			i++
			cur.WriteByte(s[i])
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == ';' || c == '\n' {
			if seg := strings.TrimSpace(cur.String()); seg != "" {
				out = append(out, seg)
			}
			cur.Reset()
			continue
		}
		if (c == '&' || c == '|') && i+1 < len(s) && s[i+1] == c {
			if seg := strings.TrimSpace(cur.String()); seg != "" {
				out = append(out, seg)
			}
			cur.Reset()
			i++
			continue
		}
		cur.WriteByte(c)
	}
	if seg := strings.TrimSpace(cur.String()); seg != "" {
		out = append(out, seg)
	}
	return out
}

// splitShellTokens 对单条简单语句做基础分词（支持单双引号与反斜杠），遇到顶层管道返回 hasPipe=true。
func splitShellTokens(s string) ([]string, bool) {
	var out []string
	var cur strings.Builder
	inTok := false
	var quote byte
	flush := func() {
		if inTok {
			out = append(out, cur.String())
			cur.Reset()
			inTok = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		switch c {
		case '\\':
			if i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				inTok = true
			}
		case '\'', '"':
			quote = c
			inTok = true
		case ' ', '\t', '\r':
			flush()
		case '|':
			return nil, true
		case '&':
			// 忽略尾部后台符号 &，以及 2>&1 中的 >&
			if i > 0 && s[i-1] == '>' {
				cur.WriteByte(c)
				inTok = true
			} else {
				flush()
			}
		default:
			cur.WriteByte(c)
			inTok = true
		}
	}
	flush()
	return out, false
}
