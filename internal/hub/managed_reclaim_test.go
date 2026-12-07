package hub

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// startMockKillResponder 在测试设备通道上拦截 MsgKillSession 并立即回执 StopExited，记录被结束的会话键。
func startMockKillResponder(e *r627Env, ch <-chan protocol.Envelope) (killed func() []string, stop func()) {
	var mu sync.Mutex
	var keys []string
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case env, ok := <-ch:
				if !ok {
					return
				}
				if env.Type == protocol.MsgKillSession && env.KillSession != nil {
					mu.Lock()
					keys = append(keys, env.KillSession.SessionKey)
					mu.Unlock()
					e.h.killDone(protocol.KillResult{
						ReqID:  env.KillSession.ReqID,
						Result: protocol.StopExited,
					})
				}
			}
		}
	}()
	return func() []string {
			mu.Lock()
			defer mu.Unlock()
			out := make([]string, len(keys))
			copy(out, keys)
			return out
		}, func() {
			close(done)
		}
}

func seedManagedSession(t *testing.T, e *r627Env, key, tool, pid, role, state string, parked bool, autoStarted bool, ctxTokens int, stateSince time.Time) {
	t.Helper()
	sid := key
	if i := strings.IndexByte(key, ':'); i >= 0 {
		sid = key[i+1:]
	}
	s := store.Session{
		Key:           key,
		Tool:          tool,
		SessionID:     sid,
		DeviceID:      e.dev.ID,
		ProjectID:     pid,
		State:         state,
		Parked:        parked,
		AutoStarted:   autoStarted,
		ContextTokens: ctxTokens,
		StartedAt:     stateSince,
		LastActiveAt:  stateSince,
		StateSince:    stateSince,
	}
	if err := e.h.store.SaveSession(e.ctx, s); err != nil {
		t.Fatal(err)
	}
	if autoStarted || ctxTokens > 0 {
		as := 0
		if autoStarted {
			as = 1
		}
		if _, err := e.h.store.DB().ExecContext(e.ctx, `UPDATE sessions SET auto_started = ?, context_tokens = ? WHERE key = ?`, as, ctxTokens, key); err != nil {
			t.Fatal(err)
		}
	}
	if role != "" {
		if _, err := e.h.store.SetRole(e.ctx, key, role); err != nil {
			t.Fatal(err)
		}
	}
}

func TestR687_SelfStopManagedDevAndInProgressGuard(t *testing.T) {
	e := newR627Env(t)
	_, ch := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapKillSession, protocol.CapManagedEnd)
	_, stopMock := startMockKillResponder(e, ch)
	defer stopMock()

	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-a1", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	seedManagedSession(t, e, "agy:pm-a1", protocol.ToolAgy, pid, roles.PM, store.StateParked, true, true, 50_000, now)
	seedManagedSession(t, e, "agy:dev-free", protocol.ToolAgy, pid, roles.Dev, store.StateRunning, false, true, 320_000, now)
	seedManagedSession(t, e, "agy:dev-busy", protocol.ToolAgy, pid, roles.Dev, store.StateRunning, false, true, 310_000, now)

	// 1. 开发试图结束其他会话仍被 403 拦截
	var errResp struct {
		Detail string `json:"detail"`
	}
	e.do(e.agent, "POST", "/api/agent/sessions/stop", map[string]any{
		"session_key": "agy:dev-free",
		"target":      "agy:dev-busy",
	}, &errResp, http.StatusForbidden)
	if !strings.Contains(errResp.Detail, "只有项目的主调度或主助理可以结束会话") {
		t.Fatalf("开发结束他人应返回标准拒止提示，实际：%q", errResp.Detail)
	}

	// 2. 托管开发无进行中需求：可用 self=true 自退场，置 kill_after_stop=1、解除 Stop hook、不需 --confirm
	var out struct {
		Result  string `json:"result"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	e.do(e.agent, "POST", "/api/agent/sessions/stop", map[string]any{
		"session_key": "agy:dev-free",
		"self":        true,
		"reason":      "需求已交付且上下文偏高",
	}, &out, http.StatusOK)
	if out.Result != "stopping" || !strings.Contains(out.Message, "不要再运行 ks wait") {
		t.Fatalf("托管开发自退场回执异常：%+v", out)
	}
	got, err := e.h.store.GetSession(e.ctx, "agy:dev-free")
	if err != nil {
		t.Fatal(err)
	}
	if !got.KillAfterStop || got.StoppedAt == nil {
		t.Fatalf("自退场后应置 kill_after_stop=1 与 stopped_at：kill=%v stopped=%v", got.KillAfterStop, got.StoppedAt)
	}
	rolesMap, err := e.h.store.RolesForDevice(e.ctx, e.dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillHasRole := rolesMap["agy:dev-free"]; stillHasRole {
		t.Fatal("自退场后应立即从 RolesForDevice 移除以解除 Stop hook 拦截")
	}

	// 3. 托管开发有未交接的 in_progress 需求时，自退场应被 409 拦截并给出中文提示
	req, err := e.h.store.CreateRequirement(e.ctx, store.Requirement{
		ProjectID: pid, Title: "进行中任务", Status: store.ReqInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.store.LinkSession(e.ctx, req.ID, "agy:dev-busy"); err != nil {
		t.Fatal(err)
	}
	e.do(e.agent, "POST", "/api/agent/sessions/stop", map[string]any{
		"session_key": "agy:dev-busy",
		"target":      "self",
	}, &errResp, http.StatusConflict)
	if !strings.Contains(errResp.Detail, "进行中需求") || !strings.Contains(errResp.Detail, req.Code) {
		t.Fatalf("有未交接进行中需求时应明确拦截提示，实际：%q", errResp.Detail)
	}

	// 4. 写完本会话交接后，再次自退场放行
	if _, err := e.h.store.WriteHandoff(e.ctx, pid, roles.Dev, "agy:dev-busy", store.Handoff{
		Doing: req.Code + " 已完成 80%，分支已提交",
	}); err != nil {
		t.Fatal(err)
	}
	e.do(e.agent, "POST", "/api/agent/sessions/stop", map[string]any{
		"session_key": "agy:dev-busy",
		"target":      "self",
		"reason":      "已写交接，高上下文自退场",
	}, &out, http.StatusOK)
	if out.Result != "stopping" {
		t.Fatalf("写完交接后应放行自退场：%+v", out)
	}
	gotBusy, _ := e.h.store.GetSession(e.ctx, "agy:dev-busy")
	if !gotBusy.KillAfterStop {
		t.Fatal("写完交接自退场后应置 kill_after_stop=1")
	}
}

func TestR687_OfflineClosesManagedSessionAndProtectsTerminal(t *testing.T) {
	e := newR627Env(t)
	_, ch := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapKillSession, protocol.CapManagedEnd)
	killed, stopMock := startMockKillResponder(e, ch)
	defer stopMock()

	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-a2", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	seedManagedSession(t, e, "agy:off-parked", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, true, 100_000, now.Add(-5*time.Hour))
	seedManagedSession(t, e, "agy:off-running", protocol.ToolAgy, pid, roles.Dev, store.StateRunning, false, true, 100_000, now.Add(-5*time.Hour))
	seedManagedSession(t, e, "agy:off-terminal", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, false, 100_000, now.Add(-5*time.Hour))

	// 1. 待命态托管会话空等下线：直接静默关闭进程并记 RelayDirectiveEnd
	sParked, _ := e.h.store.GetSession(e.ctx, "agy:off-parked")
	e.h.goOffline(e.ctx, sParked, 4*time.Hour, now)
	sParkedAfter, _ := e.h.store.GetSession(e.ctx, "agy:off-parked")
	if sParkedAfter.State != store.StateEnded {
		t.Fatalf("待命态托管会话空等下线应直接标为已结束，实际 state=%s", sParkedAfter.State)
	}
	auths, _ := e.h.store.RelayAuthsOfSession(e.ctx, "agy:off-parked", 5)
	if len(auths) == 0 || auths[0].Kind != store.RelayDirectiveEnd {
		t.Fatalf("应写入 RelayDirectiveEnd 记录，实际：%+v", auths)
	}

	// 2. 运行态托管会话空等下线：不强杀当前轮，置 kill_after_stop=1
	sRunning, _ := e.h.store.GetSession(e.ctx, "agy:off-running")
	e.h.goOffline(e.ctx, sRunning, 4*time.Hour, now)
	sRunAfter, _ := e.h.store.GetSession(e.ctx, "agy:off-running")
	if sRunAfter.State == store.StateEnded || !sRunAfter.KillAfterStop {
		t.Fatalf("运行态托管会话空等下线应置 kill_after_stop=1 而非立即强杀：state=%s kill=%v", sRunAfter.State, sRunAfter.KillAfterStop)
	}

	// 3. 已下线托管会话再次误调 checkWait：确保 kill_after_stop 被置位且提示不再挂 ks wait
	if err := e.h.store.SetKillAfterStop(e.ctx, "agy:off-running", false, false, false); err != nil {
		t.Fatal(err)
	}
	chk, err := e.h.checkWait(e.ctx, "agy:off-running", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !chk.Offline || !strings.Contains(chk.Hint, "自动关闭本会话") {
		t.Fatalf("已下线托管会话误调 checkWait 应提示自动关闭：%+v", chk)
	}
	sRunAgain, _ := e.h.store.GetSession(e.ctx, "agy:off-running")
	if !sRunAgain.KillAfterStop {
		t.Fatal("已下线托管会话再次调用 checkWait 应补置 kill_after_stop=1")
	}

	// 4. 终端手动开的会话空等下线：绝不杀进程，也不置 kill_after_stop
	sTerm, _ := e.h.store.GetSession(e.ctx, "agy:off-terminal")
	e.h.goOffline(e.ctx, sTerm, 4*time.Hour, now)
	sTermAfter, _ := e.h.store.GetSession(e.ctx, "agy:off-terminal")
	if sTermAfter.State == store.StateEnded || sTermAfter.KillAfterStop {
		t.Fatalf("终端手动会话空等下线绝不能杀进程或置 kill_after_stop：state=%s kill=%v", sTermAfter.State, sTermAfter.KillAfterStop)
	}
	for _, k := range killed() {
		if k == "agy:off-terminal" || k == "agy:off-running" {
			t.Fatalf("不应立即强杀 %s", k)
		}
	}
}

func TestR687_RoleNoneManagedSetsKillAfterStopAndConcurrencyCount(t *testing.T) {
	e := newR627Env(t)
	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-a3", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	seedManagedSession(t, e, "agy:rn-free", protocol.ToolAgy, pid, roles.Dev, store.StateRunning, false, true, 120_000, now)
	seedManagedSession(t, e, "agy:rn-busy", protocol.ToolAgy, pid, roles.Dev, store.StateRunning, false, true, 120_000, now)
	seedManagedSession(t, e, "agy:rn-term", protocol.ToolAgy, pid, roles.Dev, store.StateRunning, false, false, 120_000, now)

	req, err := e.h.store.CreateRequirement(e.ctx, store.Requirement{
		ProjectID: pid, Title: "仍在处理中", Status: store.ReqInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.store.LinkSession(e.ctx, req.ID, "agy:rn-busy"); err != nil {
		t.Fatal(err)
	}

	// 1. 托管开发无进行中需求释放身份 -> kill_after_stop=1 且回执提示自动关闭
	var out struct {
		Prompt string `json:"prompt"`
	}
	e.do(e.agent, "POST", "/api/agent/sessions/role", map[string]any{
		"session_key": "agy:rn-free",
		"role":        "none",
	}, &out, http.StatusOK)
	if !strings.Contains(out.Prompt, "自动关闭本托管会话") {
		t.Fatalf("托管会话释放身份应提示自动关闭，实际：%q", out.Prompt)
	}
	sFree, _ := e.h.store.GetSession(e.ctx, "agy:rn-free")
	if !sFree.KillAfterStop {
		t.Fatal("托管会话释放身份且无进行中需求时应置 kill_after_stop=1")
	}

	// 2. 托管开发仍有进行中需求释放身份 -> 不置 kill_after_stop
	e.do(e.agent, "POST", "/api/agent/sessions/role", map[string]any{
		"session_key": "agy:rn-busy",
		"role":        "none",
	}, &out, http.StatusOK)
	sBusy, _ := e.h.store.GetSession(e.ctx, "agy:rn-busy")
	if sBusy.KillAfterStop {
		t.Fatal("仍有进行中需求的托管会话释放身份不应置 kill_after_stop")
	}

	// 3. 终端手动会话释放身份 -> 不置 kill_after_stop
	e.do(e.agent, "POST", "/api/agent/sessions/role", map[string]any{
		"session_key": "agy:rn-term",
		"role":        "none",
	}, &out, http.StatusOK)
	sTerm, _ := e.h.store.GetSession(e.ctx, "agy:rn-term")
	if sTerm.KillAfterStop {
		t.Fatal("终端手动会话释放身份不应置 kill_after_stop")
	}

	// 4. 并发计数：排除已交接（retired_at）和已停下非运行僵尸托管会话
	seedManagedSession(t, e, "agy:zombie-retired", protocol.ToolAgy, pid, roles.Dev, store.StateWaitReply, false, true, 50_000, now)
	_ = e.h.store.SetRetired(e.ctx, "agy:zombie-retired", true)
	seedManagedSession(t, e, "agy:zombie-stopped", protocol.ToolAgy, pid, roles.Dev, store.StateWaitReply, false, true, 50_000, now)
	_, _ = e.h.store.SetStopped(e.ctx, "agy:zombie-stopped", now)

	cnt, err := e.h.store.CountDeviceAutoSessions(e.ctx, e.dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 仅 agy:rn-free 与 agy:rn-busy 仍为运行中活跃托管会话，两个僵尸不应占名额
	if cnt != 2 {
		t.Fatalf("并发计数应排除已交接与已停下非运行僵尸（期望 2），实际 %d", cnt)
	}
	counts, err := e.h.store.DeviceActiveAutoCounts(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts[e.dev.ID] != 2 {
		t.Fatalf("DeviceActiveAutoCounts 期望 2，实际 %d", counts[e.dev.ID])
	}
}

func TestR687_HighContextIdleManagedDevAutoReclaim(t *testing.T) {
	e := newR627Env(t)
	_, ch := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapKillSession, protocol.CapManagedEnd)
	_, stopMock := startMockKillResponder(e, ch)
	defer stopMock()

	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-b1", nil)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-10 * time.Minute)
	seedManagedSession(t, e, "agy:pm-b1", protocol.ToolAgy, pid, roles.PM, store.StateParked, true, true, 80_000, base)
	seedManagedSession(t, e, "agy:dev-high", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, true, 320_000, base)
	seedManagedSession(t, e, "agy:dev-locked", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, true, 350_000, base)
	seedManagedSession(t, e, "agy:dev-inprog", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, true, 350_000, base)
	seedManagedSession(t, e, "agy:dev-terminal", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, false, 350_000, base)
	seedManagedSession(t, e, "agy:dev-review", protocol.ToolAgy, pid, roles.Dev, store.StateWaitReply, false, true, 310_000, base)

	// 锁定在线
	until := base.Add(2 * time.Hour)
	if err := e.h.store.SetKeepOnline(e.ctx, "agy:dev-locked", &until); err != nil {
		t.Fatal(err)
	}
	// 进行中需求（不杀）
	reqIP, _ := e.h.store.CreateRequirement(e.ctx, store.Requirement{ProjectID: pid, Title: "开发进行中", Status: store.ReqInProgress})
	_ = e.h.store.LinkSession(e.ctx, reqIP.ID, "agy:dev-inprog")
	// 待验收需求（已交付，不阻拦回收）
	reqRev, _ := e.h.store.CreateRequirement(e.ctx, store.Requirement{ProjectID: pid, Title: "已交验收", Status: store.ReqReview})
	_ = e.h.store.LinkSession(e.ctx, reqRev.ID, "agy:dev-review")

	// 1. 未满 5 分钟（4 分钟）：不杀
	e.h.DevReclaimSweep(e.ctx, base.Add(4*time.Minute))
	for _, k := range []string{"agy:dev-high", "agy:dev-review"} {
		if s, _ := e.h.store.GetSession(e.ctx, k); s.State == store.StateEnded {
			t.Fatalf("未满 5 分钟不应回收 %s", k)
		}
	}

	// 2. 满 5 分钟（5 分钟 10 秒）：dev-high 与 dev-review 静默关闭并发 --fyi 通知主调度；其余受保护会话绝不杀
	e.h.DevReclaimSweep(e.ctx, base.Add(5*time.Minute+10*time.Second))
	for _, k := range []string{"agy:dev-high", "agy:dev-review"} {
		s, _ := e.h.store.GetSession(e.ctx, k)
		if s.State != store.StateEnded {
			t.Fatalf("高上下文空闲满 5 分钟应自动静默关闭 %s，实际 state=%s", k, s.State)
		}
		auths, _ := e.h.store.RelayAuthsOfSession(e.ctx, k, 5)
		if len(auths) == 0 || auths[0].Kind != store.RelayDirectiveEnd || auths[0].IssuerKind != "system" {
			t.Fatalf("%s 应记 system 的 RelayDirectiveEnd，实际：%+v", k, auths)
		}
	}
	for _, k := range []string{"agy:dev-locked", "agy:dev-inprog", "agy:dev-terminal"} {
		s, _ := e.h.store.GetSession(e.ctx, k)
		if s.State == store.StateEnded {
			t.Fatalf("受保护会话 %s 不应被自动回收", k)
		}
	}
	decs, _ := e.h.store.ListDecisions(e.ctx, nil, -1)
	foundFYI := false
	for _, d := range decs {
		if d.Kind == store.KindTell && d.SessionKey == "agy:pm-b1" && d.FYI && strings.Contains(d.Answer, "自动静默结束") {
			foundFYI = true
			break
		}
	}
	if !foundFYI {
		t.Fatal("高上下文回收后应向主调度发送 --fyi 通知")
	}
}

func TestR687_DevIdleTimeoutAutoStopToggleAndTerminalProtection(t *testing.T) {
	e := newR627Env(t)
	_, ch := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapKillSession, protocol.CapManagedEnd)
	_, stopMock := startMockKillResponder(e, ch)
	defer stopMock()

	pidOn, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-b2-on", nil)
	if err != nil {
		t.Fatal(err)
	}
	pidOff, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-b2-off", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 新项目默认开启 dev_idle_auto_stop
	pOn, _ := e.h.store.GetProject(e.ctx, pidOn)
	if !pOn.DevIdleAutoStop {
		t.Fatal("新项目应默认开启 dev_idle_auto_stop")
	}
	// 关闭 pidOff 的 dev_idle_auto_stop
	pOff, _ := e.h.store.GetProject(e.ctx, pidOff)
	e.do(e.owner, "PUT", "/api/projects/"+pidOff, map[string]any{
		"name":               pOff.Name,
		"doc_root":           pOff.DocRoot,
		"dev_idle_auto_stop": false,
	}, nil, http.StatusOK)
	pOffAfter, _ := e.h.store.GetProject(e.ctx, pidOff)
	if pOffAfter.DevIdleAutoStop {
		t.Fatal("关闭 dev_idle_auto_stop 应保存生效")
	}

	base := time.Now().UTC().Add(-40 * time.Minute)
	seedManagedSession(t, e, "agy:pm-on", protocol.ToolAgy, pidOn, roles.PM, store.StateParked, true, true, 50_000, base)
	seedManagedSession(t, e, "agy:dev-managed-on", protocol.ToolAgy, pidOn, roles.Dev, store.StateParked, true, true, 50_000, base)
	seedManagedSession(t, e, "agy:dev-term-on", protocol.ToolAgy, pidOn, roles.Dev, store.StateParked, true, false, 50_000, base)

	seedManagedSession(t, e, "agy:pm-off", protocol.ToolAgy, pidOff, roles.PM, store.StateParked, true, true, 50_000, base)
	seedManagedSession(t, e, "agy:dev-managed-off", protocol.ToolAgy, pidOff, roles.Dev, store.StateParked, true, true, 50_000, base)

	e.h.DevIdleSweep(e.ctx, base.Add(35*time.Minute))

	// 1. 开启开关 + 托管开发 -> 静默关闭
	sManagedOn, _ := e.h.store.GetSession(e.ctx, "agy:dev-managed-on")
	if sManagedOn.State != store.StateEnded {
		t.Fatalf("dev_idle_auto_stop=true 时托管开发待命超时应自动结束，实际 state=%s", sManagedOn.State)
	}
	// 2. 开启开关 + 终端手动开发 -> 不杀进程，仅标待命超时
	sTermOn, _ := e.h.store.GetSession(e.ctx, "agy:dev-term-on")
	if sTermOn.State == store.StateEnded || sTermOn.IdleAt == nil {
		t.Fatalf("终端手动开发不应被自动关闭，应仅标 idle_at：state=%s idle=%v", sTermOn.State, sTermOn.IdleAt)
	}
	// 3. 关闭开关 + 托管开发 -> 不杀进程，保持原状标 idle_at
	sManagedOff, _ := e.h.store.GetSession(e.ctx, "agy:dev-managed-off")
	if sManagedOff.State == store.StateEnded || sManagedOff.IdleAt == nil {
		t.Fatalf("dev_idle_auto_stop=false 时托管开发不应被关闭，应仅标 idle_at：state=%s idle=%v", sManagedOff.State, sManagedOff.IdleAt)
	}
}

func TestR687_ConcurrencyLimitListsReclaimableSessionsAndStopCommands(t *testing.T) {
	e := newR627Env(t)
	dc, _ := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapKillSession, protocol.CapManagedEnd)
	now := time.Now().UTC()
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.25", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
		},
	})
	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-b3", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherPID, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/tmp/r687-b3-other", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":               "r687-b3",
		"doc_root":           "",
		"allow_direct_start": true,
	}, nil, http.StatusOK)

	// 设设备并发上限为 4，并放 1 个主调度 + 5 个不同优先级的可回收托管会话（含 1 个其他项目）
	e.do(e.owner, "PUT", "/api/devices/"+e.dev.ID+"/tools", protocol.DeviceToolConfig{
		MaxConcurrent: 4,
	}, nil, http.StatusOK)

	seedManagedSession(t, e, "agy:pm-b3", protocol.ToolAgy, pid, roles.PM, store.StateRunning, false, true, 40_000, now)
	// P4: 同项目普通待命无需求
	seedManagedSession(t, e, "agy:dev-p4-idle", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, true, 80_000, now.Add(-10*time.Minute))
	// P3: 同项目待命超时
	seedManagedSession(t, e, "agy:dev-p3-timeout", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, true, 90_000, now.Add(-40*time.Minute))
	_ = e.h.store.SetIdle(e.ctx, "agy:dev-p3-timeout", now.Add(-5*time.Minute))
	// P2: 同项目高上下文（≥300k）待命
	seedManagedSession(t, e, "agy:dev-p2-highctx", protocol.ToolAgy, pid, roles.Dev, store.StateParked, true, true, 340_000, now.Add(-3*time.Minute))
	// P1: 同项目已释放身份
	seedManagedSession(t, e, "agy:dev-p1-norole", protocol.ToolAgy, pid, "", store.StateWaitReply, false, true, 60_000, now.Add(-2*time.Minute))
	// 其他项目高上下文（同项目优先应排在后面）
	seedManagedSession(t, e, "agy:dev-other-proj", protocol.ToolAgy, otherPID, roles.Dev, store.StateParked, true, true, 360_000, now.Add(-20*time.Minute))

	var resp StartSessionResp
	e.do(e.agent, "POST", "/api/agent/sessions/start", map[string]any{
		"session_key": "agy:pm-b3",
		"role":        "dev",
		"tool":        "agy",
		"device":      e.dev.ID,
		"task":        "开新开发会话",
	}, &resp, http.StatusOK)

	if resp.Status != "pending_approval" || resp.DecisionCode == "" {
		t.Fatalf("触碰并发上限应返回 pending_approval：%+v", resp)
	}
	if len(resp.Reclaimable) != 5 {
		t.Fatalf("应返回最多 5 条可回收会话，实际 %d：%+v", len(resp.Reclaimable), resp.Reclaimable)
	}
	wantOrder := []string{"agy:dev-p1-norole", "agy:dev-p2-highctx", "agy:dev-p3-timeout", "agy:dev-p4-idle", "agy:dev-other-proj"}
	for i, wantKey := range wantOrder {
		if resp.Reclaimable[i].SessionKey != wantKey {
			t.Fatalf("第 %d 条可回收排序不符：期望 %s，实际 %s（全部：%+v）", i, wantKey, resp.Reclaimable[i].SessionKey, resp.Reclaimable)
		}
	}
	if resp.Reclaimable[0].StopCmd != "ks session stop agy:dev-p1-norole" {
		t.Fatalf("同项目可回收会话应附带停机命令，实际：%q", resp.Reclaimable[0].StopCmd)
	}
	if resp.Reclaimable[4].StopCmd != "" {
		t.Fatalf("其他项目会话不应给跨项目 ks session stop 命令，实际：%q", resp.Reclaimable[4].StopCmd)
	}
	if !strings.Contains(resp.Message, "ks session stop agy:dev-p1-norole") || !strings.Contains(resp.Message, "高上下文") {
		t.Fatalf("返回给主调度的提示信息应附带可回收清单与停机命令，实际：\n%s", resp.Message)
	}
	// 确认未隐式杀掉任何会话
	for _, k := range wantOrder {
		if s, _ := e.h.store.GetSession(e.ctx, k); s.State == store.StateEnded {
			t.Fatalf("触碰并发上限不应隐式杀掉会话 %s", k)
		}
	}
	// 确认审批决策正文也包含可回收清单
	d, err := e.h.store.GetDecision(e.ctx, resp.DecisionCode)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d.Context, "当前可回收的空闲会话") || !strings.Contains(d.Context, "agy:dev-p2-highctx") {
		t.Fatalf("超限审批决策正文应附带可回收会话说明，实际：\n%s", d.Context)
	}
}

func TestR687_DevRolePromptIncludesSelfStopGuidance(t *testing.T) {
	p := roles.Prompt(roles.Dev)
	if !strings.Contains(p, "ks session stop --self") || !strings.Contains(p, "session_stop") {
		t.Fatalf("开发角色提示词应包含自退场指引（ks session stop --self / session_stop），实际：\n%s", p)
	}
	_ = context.Background()
}
