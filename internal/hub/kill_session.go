package hub

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 远程结束会话进程（R-592）：
// 1. 仅项目主人可用（/api/sessions/{key}/kill，位于 Web 鉴权后，访客不可访问）；
// 2. 支持「收尾后结束」（mode="graceful"：先复用 R-291 发停下提醒，写完交接或结束本轮后自动发 kill_session）
//    和「立即结束」（mode="immediate"：立即发 kill_session，先 SIGTERM 请退出，几秒未退回报 running 供用户确认强制 SIGKILL）；
// 3. 同一对话开在多个终端（Instance + PrevInstance）时全部带上、全部结束；
// 4. 支持可选同时结束会话开出、仍在跑的非 ks wait 后台任务（D-9947）；
// 5. 结束后立刻标会话为已结束，常驻身份记为已下线，daemon 同步重扫残留进程列表。

const (
	killWaitTimeout       = 16 * time.Second // 留足 daemon SIGTERM 5s + 后台任务强制 2s + 关终端 1s 的等待时间
	killAfterHandoffGrace = 15 * time.Second // 写完交接后兜底等待本轮 Stop 事件的超时
)

var ksWaitTextRe = regexp.MustCompile(`(^|[\s/'"&;|(])ks\s+wait\b`)

func isKsWaitText(s string) bool { return ksWaitTextRe.MatchString(s) }

// sessionSupportsRemoteKill 判断会话所属 Harness / 客户端是否支持按单进程安全远程结束（R-592）。
// Claude Code、Codex 命令行、agy 命令行支持；agy 桌面版 / IDE、Codex 桌面 / app-server、DSH 等多会话宿主不支持。
func sessionSupportsRemoteKill(x store.Session) bool {
	if x.Background {
		return false
	}
	client := strings.ToLower(strings.TrimSpace(x.Client))
	switch x.Tool {
	case protocol.ToolClaude:
		return !strings.Contains(client, "desktop")
	case protocol.ToolCodex:
		return client != "desktop" && client != "app-server"
	case protocol.ToolAgy:
		return client == "cli"
	default:
		return false
	}
}

// sessionKillTargets 解析会话记录的终端实例列表（主终端 Instance 在前，较早终端 PrevInstance 去重后跟在后面）。
func sessionKillTargets(x store.Session) []protocol.KillSessionTarget {
	seen := map[string]bool{}
	var out []protocol.KillSessionTarget
	add := func(inst string) {
		inst = strings.TrimSpace(inst)
		if inst == "" || seen[inst] {
			return
		}
		pidStr, start, ok := strings.Cut(inst, "@")
		if !ok || start == "" {
			return
		}
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 1 {
			return
		}
		seen[inst] = true
		out = append(out, protocol.KillSessionTarget{Instance: inst, Pid: pid, Start: start})
	}
	add(x.Instance)
	add(x.PrevInstance)
	return out
}

func platformSupportsTerminalClose(platform string) bool {
	p := strings.ToLower(strings.TrimSpace(platform))
	if p == "" {
		return true
	}
	return !strings.HasPrefix(p, "windows")
}

// enrichSessionsKillInfo 批量填充会话列表的远程结束能力字段（R-592）。
func (h *Hub) enrichSessionsKillInfo(ctx context.Context, list []store.Session) {
	if len(list) == 0 {
		return
	}
	shared, _ := h.store.ActiveInstanceSharing(ctx)
	h.mu.Lock()
	conns := make(map[string]*deviceConn, len(h.conns))
	for id, c := range h.conns {
		conns[id] = c
	}
	orphans := make(map[string][]protocol.OrphanProc, len(h.orphans))
	for id, o := range h.orphans {
		orphans[id] = o.list
	}
	h.mu.Unlock()
	for i := range list {
		fillSessionKillInfo(&list[i], conns[list[i].DeviceID], shared, orphans[list[i].DeviceID])
	}
	h.enrichSessionsCompact(ctx, list)
}

// enrichSessionKillInfo 填充单个会话的远程结束能力字段（用于详情接口和 SSE 单条推送）。
func (h *Hub) enrichSessionKillInfo(ctx context.Context, x *store.Session) {
	shared, _ := h.store.ActiveInstanceSharing(ctx)
	h.mu.Lock()
	c := h.conns[x.DeviceID]
	devOrphans := h.orphans[x.DeviceID].list
	h.mu.Unlock()
	fillSessionKillInfo(x, c, shared, devOrphans)
	h.enrichSessionCompact(ctx, x)
}

func countSessionBgTasks(x store.Session, devOrphans []protocol.OrphanProc) int {
	seenPids := map[int]bool{}
	count := 0
	for _, t := range x.Tasks {
		if t.Kind != "shell" || isKsWaitText(t.Label) {
			continue
		}
		if pidStr, ok := strings.CutPrefix(t.ID, "sh-"); ok {
			if pid, err := strconv.Atoi(pidStr); err == nil && pid > 1 {
				seenPids[pid] = true
			}
		}
		count++
	}
	for _, o := range devOrphans {
		if o.SessionKey != x.Key || isKsWaitText(o.Cmd) {
			continue
		}
		if o.Pid > 1 && seenPids[o.Pid] {
			continue
		}
		count++
	}
	return count
}

// sharedProcessKillReason 所在进程还运行着别的会话时不能远程结束的原因（R-597），与 daemon 侧兜底拒绝同一说法。
const sharedProcessKillReason = "所在进程里还有其他会话，无法远程结束"

func fillSessionKillInfo(x *store.Session, c *deviceConn, shared map[string]int, devOrphans []protocol.OrphanProc) {
	targets := sessionKillTargets(*x)
	x.TerminalCount = len(targets)
	x.RemoteKillTerm = platformSupportsTerminalClose(x.DevicePlatform)
	if x.State == store.StateEnded || x.Background {
		x.RemoteKill = false
		x.RemoteKillReason = ""
		x.RemoteKillBgCount = 0
		return
	}
	x.RemoteKillBgCount = countSessionBgTasks(*x, devOrphans)
	if !sessionSupportsRemoteKill(*x) || len(targets) == 0 {
		x.RemoteKill = false
		x.RemoteKillReason = "该会话不支持远程结束"
		return
	}
	if x.Instance != "" && shared[x.DeviceID+"|"+x.Instance] > 1 {
		// 和「工具不支持」区分开：会话本身支持，但所在进程里还有别的会话，结束进程会连带结束它们（R-597）
		x.RemoteKill = false
		x.RemoteKillReason = sharedProcessKillReason
		return
	}
	if x.State == store.StateLost || c == nil {
		x.RemoteKill = false
		x.RemoteKillReason = "设备离线"
		return
	}
	if !c.supportsKillSession() {
		x.RemoteKill = false
		x.RemoteKillReason = "后台服务版本过旧，更新后可使用"
		return
	}
	x.RemoteKill = true
	x.RemoteKillReason = ""
}

func (h *Hub) killDone(r protocol.KillResult) {
	h.mu.Lock()
	ch := h.kills[r.ReqID]
	delete(h.kills, r.ReqID)
	h.mu.Unlock()
	if ch != nil {
		ch <- r
	}
}

type killSessionIn struct {
	Key  string `path:"key"`
	Body struct {
		Mode          string `json:"mode,omitempty" enum:",immediate,graceful" doc:"immediate 立即结束（默认）；graceful 收尾后结束（先送停下提醒，写完交接或结束本轮后自动结束）"`
		Force         bool   `json:"force,omitempty" doc:"true = 强制结束（正常停止超时后用户二次确认）"`
		CloseTerminal bool   `json:"close_terminal,omitempty" doc:"true = 同时关闭所属终端（tmux 窗格或交互式终端；Windows 忽略）"`
		KillBgTasks   bool   `json:"kill_bg_tasks,omitempty" doc:"true = 同时结束这个会话开出、仍在跑的非 ks wait 后台任务（D-9947）"`
	}
}

type killSessionOut struct {
	Body struct {
		Result         string                      `json:"result" enum:"draining,exited,running,killed,failed,refused,gone"`
		Signal         string                      `json:"signal,omitempty"`
		Message        string                      `json:"message"`
		Detail         string                      `json:"detail,omitempty"`
		Terminal       string                      `json:"terminal,omitempty"`
		TerminalDetail string                      `json:"terminal_detail,omitempty"`
		BgTotal        int                         `json:"bg_total,omitempty"`
		BgKilled       int                         `json:"bg_killed,omitempty"`
		BgRemain       int                         `json:"bg_remain,omitempty"`
		BgDetail       string                      `json:"bg_detail,omitempty"`
		Targets        []protocol.KillTargetResult `json:"targets,omitempty"`
	}
}

func (h *Hub) registerKillWeb(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "kill-session",
		Method:      http.MethodPost,
		Path:        "/api/sessions/{key}/kill",
		Tags:        []string{"sessions"},
		Summary:     "远程结束会话进程（R-592）：支持收尾后结束或立即结束，并可选同时关闭终端与后台任务",
	}, h.handleKillSessionAPI)
}

func (h *Hub) handleKillSessionAPI(ctx context.Context, in *killSessionIn) (*killSessionOut, error) {
	x, err := h.store.GetSession(ctx, in.Key)
	if err != nil {
		return nil, apiErr(err)
	}
	if x.State == store.StateEnded {
		return nil, huma.Error409Conflict("会话已结束")
	}
	h.enrichSessionKillInfo(ctx, &x)
	if !x.RemoteKill {
		reason := x.RemoteKillReason
		if reason == "" {
			reason = "该会话不支持远程结束"
		}
		if reason == "设备离线" {
			reason = "设备离线，无法远程结束"
		}
		return nil, huma.Error409Conflict(reason)
	}

	mode := in.Body.Mode
	if mode == "" {
		mode = "immediate"
	}
	if mode == "graceful" {
		return h.startGracefulKill(ctx, x, in.Body.CloseTerminal, in.Body.KillBgTasks)
	}
	// 立即结束：清除可能已设置的待收尾结束标记
	h.cancelKillTimer(x.Key)
	_ = h.store.SetKillAfterStop(ctx, x.Key, false, false, false)
	res, err := h.executeKillSession(ctx, x, in.Body.Force, in.Body.CloseTerminal, in.Body.KillBgTasks)
	if err != nil {
		return nil, err
	}
	return buildKillOut(res), nil
}

func (h *Hub) startGracefulKill(ctx context.Context, x store.Session, closeTerminal, killBgTasks bool) (*killSessionOut, error) {
	now := time.Now()
	// 已经下线 / 交接，或者此刻既未在运行也未待命（没有可等待结束的本轮），直接执行结束
	if x.OfflineAt != nil || x.RetiredAt != nil || x.AvailabilityAt(now) == store.AvailOnline {
		h.cancelKillTimer(x.Key)
		_ = h.store.SetKillAfterStop(ctx, x.Key, false, false, false)
		res, err := h.executeKillSession(ctx, x, false, closeTerminal, killBgTasks)
		if err != nil {
			return nil, err
		}
		return buildKillOut(res), nil
	}
	if err := h.store.SetKillAfterStop(ctx, x.Key, true, closeTerminal, killBgTasks); err != nil {
		return nil, apiErr(err)
	}
	if x.StoppedAt == nil {
		if err := h.stopSession(ctx, x, true); err != nil {
			_ = h.store.SetKillAfterStop(ctx, x.Key, false, false, false)
			return nil, err
		}
	} else {
		h.sessionChanged(x.Key)
		h.broker.publish("sessions")
	}
	out := &killSessionOut{}
	out.Body.Result = "draining"
	if x.AvailabilityAt(now) == store.AvailStandby {
		out.Body.Message = "已发送停下提醒，会话待命中，完成交接或结束本轮后会自动结束进程。"
	} else {
		out.Body.Message = "已发送停下提醒，会话运行中，完成交接或结束本轮后会自动结束进程。"
	}
	return out, nil
}

// executeKillSession 经由设备 WS 通道发 MsgKillSession 并等待 daemon 核对后返回结果；
// 进程已退出时立即把会话标为已结束（常驻身份同时记为已下线）。
func (h *Hub) executeKillSession(ctx context.Context, x store.Session, force, closeTerminal, killBgTasks bool) (protocol.KillResult, error) {
	h.cancelActiveCompactForSession(ctx, x.Key, "会话正在结束，已取消压缩申请")
	targets := sessionKillTargets(x)
	h.mu.Lock()
	c := h.conns[x.DeviceID]
	h.mu.Unlock()
	// 纸鸢开的托管会话（R-656）：后台服务支持时直接关托管进程，不核对终端实例
	managed := isManagedSession(x) && c != nil && c.supportsManagedEnd()
	if len(targets) == 0 && !managed {
		return protocol.KillResult{}, huma.Error409Conflict("该会话不支持远程结束")
	}
	if c == nil {
		return protocol.KillResult{}, huma.Error409Conflict("设备离线，无法远程结束")
	}
	if !c.supportsKillSession() {
		return protocol.KillResult{}, huma.Error409Conflict("后台服务版本过旧，更新后可使用")
	}
	if managed {
		targets = nil
	}
	reqID := protocol.NewID()
	ch := make(chan protocol.KillResult, 1)
	h.mu.Lock()
	h.kills[reqID] = ch
	h.mu.Unlock()
	c.send(protocol.Envelope{
		Type: protocol.MsgKillSession,
		KillSession: &protocol.KillSession{
			ReqID:         reqID,
			SessionKey:    x.Key,
			Tool:          x.Tool,
			Targets:       targets,
			Force:         force,
			CloseTerminal: closeTerminal,
			KillBgTasks:   killBgTasks,
			Managed:       managed,
		},
	})
	var res protocol.KillResult
	select {
	case res = <-ch:
	case <-time.After(killWaitTimeout):
		h.mu.Lock()
		delete(h.kills, reqID)
		h.mu.Unlock()
		res = protocol.KillResult{Result: protocol.StopFailed, Detail: "设备未响应，无法确认进程是否已结束"}
	case <-ctx.Done():
		h.mu.Lock()
		delete(h.kills, reqID)
		h.mu.Unlock()
		return protocol.KillResult{}, ctx.Err()
	}
	if res.Result == protocol.StopExited || res.Result == protocol.StopKilled || res.Result == protocol.StopGone {
		h.finalizeKilledSession(context.WithoutCancel(ctx), x)
	}
	h.log.Info("远程结束会话完成", "session", x.Key, "device", x.DeviceName, "force", force, "close_terminal", closeTerminal, "kill_bg_tasks", killBgTasks, "result", res.Result, "terminal", res.Terminal, "bg_killed", res.BgKilled, "bg_remain", res.BgRemain)
	return res, nil
}

// finalizeKilledSession 在进程确认结束后立即把会话标为已结束，常驻身份记为已下线，并通知团队和刷新推送（R-592）。
func (h *Hub) finalizeKilledSession(ctx context.Context, prev store.Session) {
	h.cancelKillTimer(prev.Key)
	now := time.Now()
	markOffline := roles.Member(prev.Role) && prev.RetiredAt == nil
	if err := h.store.MarkSessionEnded(ctx, prev.Key, now, markOffline); err != nil {
		h.log.Warn("标记远程结束会话状态失败", "session", prev.Key, "err", err)
		return
	}
	if prev.StoppedAt != nil {
		_ = h.store.MarkStopDirectivesDone(ctx, prev.Key, now.UTC())
	}
	h.discuss.clearSessionKey(prev.Key)
	h.pushRoles(ctx, prev.DeviceID)
	h.pushKeepOnline(ctx, prev.DeviceID)
	h.pushDecisions(ctx, prev.DeviceID)
	if next, err := h.store.GetSession(ctx, prev.Key); err == nil {
		if markOffline && prev.OfflineAt == nil && prev.StoppedAt == nil && prev.ProjectID != "" {
			var body string
			if roles.Unique(next.Role) {
				body = fmt.Sprintf("%s%s 已被远程结束并下线。点名给这个会话的消息照常排队，用户开新会话（%s）接任时转过去。", roles.Name(next.Role), sessionName(next), takeoverCmd(next.Role))
			} else {
				body = fmt.Sprintf("%s%s 已被远程结束并下线。名下若有进行中需求，由主调度核对并重新指派。", roles.Name(next.Role), sessionName(next))
			}
			h.announcePresence(ctx, next, next.Role, presenceDown, body, nil, nil)
		} else {
			h.onSessionEnded(ctx, &prev, next)
		}
		if next.ProjectID != "" && next.Role != roles.PM {
			h.syncPMIdleWait(ctx, next.ProjectID, now)
		}
	}
	h.sessionChanged(prev.Key)
	h.broker.publish("sessions", "orphans", "comms", "devices")
}

// maybeKillAfterStop 在会话本轮 Stop 结束且不再待命 / 无子任务时，如已预约「收尾后结束」则立即自动执行结束（R-592）。
func (h *Hub) maybeKillAfterStop(ctx context.Context, next store.Session, ev protocol.Event) {
	if !next.KillAfterStop || next.State == store.StateEnded || ev.Name != "Stop" || ev.AgentID != "" || next.Parked || len(liveAgents(next)) > 0 {
		return
	}
	if pending, err := h.store.StopNoticePending(ctx, next.Key); err != nil || pending {
		return
	}
	h.triggerDeferredKill(ctx, next.Key, next.KillCloseTerminal, next.KillBgTasks)
}

// scheduleKillAfterHandoff 在「收尾后结束」的会话写完交接后启动兜底定时器：
// 优先等几秒后的 Stop hook 触发结束；若工具未发 Stop 事件，超时后自动执行结束。
func (h *Hub) scheduleKillAfterHandoff(x store.Session) {
	if !x.KillAfterStop || x.State == store.StateEnded {
		return
	}
	h.mu.Lock()
	if old := h.killTimers[x.Key]; old != nil {
		old.Stop()
	}
	closeTerm := x.KillCloseTerminal
	killBg := x.KillBgTasks
	h.killTimers[x.Key] = time.AfterFunc(killAfterHandoffGrace, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		h.triggerDeferredKill(ctx, x.Key, closeTerm, killBg)
	})
	h.mu.Unlock()
}

func (h *Hub) cancelKillTimer(key string) {
	h.mu.Lock()
	if t := h.killTimers[key]; t != nil {
		t.Stop()
		delete(h.killTimers, key)
	}
	h.mu.Unlock()
}

func (h *Hub) triggerDeferredKill(ctx context.Context, key string, closeTerminal, killBgTasks bool) {
	h.cancelKillTimer(key)
	claimed, err := h.store.ClaimKillAfterStop(ctx, key)
	if err != nil || !claimed {
		return
	}
	go func() {
		kctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cur, err := h.store.GetSession(kctx, key)
		if err != nil || cur.State == store.StateEnded {
			return
		}
		res, err := h.executeKillSession(kctx, cur, false, closeTerminal, killBgTasks)
		if err != nil {
			h.log.Warn("收尾后自动结束会话失败", "session", key, "err", err)
			return
		}
		// 正常退出信号未能结束已收尾的进程时，补发一次强制结束
		if res.Result == protocol.StopRunning {
			if cur2, err := h.store.GetSession(kctx, key); err == nil && cur2.State != store.StateEnded {
				_, _ = h.executeKillSession(kctx, cur2, true, closeTerminal, killBgTasks)
			}
		}
	}()
}

func buildKillOut(res protocol.KillResult) *killSessionOut {
	out := &killSessionOut{}
	out.Body.Result = res.Result
	out.Body.Signal = res.Signal
	out.Body.Detail = res.Detail
	out.Body.Terminal = res.Terminal
	out.Body.TerminalDetail = res.TerminalDetail
	out.Body.BgTotal = res.BgTotal
	out.Body.BgKilled = res.BgKilled
	out.Body.BgRemain = res.BgRemain
	out.Body.BgDetail = res.BgDetail
	out.Body.Targets = res.Targets
	switch res.Result {
	case protocol.StopExited:
		out.Body.Message = "已结束会话进程。"
	case protocol.StopKilled:
		out.Body.Message = "已强制结束会话进程。"
	case protocol.StopGone:
		out.Body.Message = "会话进程已退出，已标为已结束。"
	case protocol.StopRunning:
		out.Body.Message = "已请求进程退出，但进程仍在运行。"
	case protocol.StopRefused:
		out.Body.Message = "未执行结束：" + res.Detail
	default:
		if res.Detail != "" {
			out.Body.Message = "结束会话失败：" + res.Detail
		} else {
			out.Body.Message = "结束会话失败。"
		}
	}
	return out
}
