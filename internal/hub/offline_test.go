package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestIdleOfflineLayeredConfig(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()

	// 1. 默认 GET /api/settings 返回各工具 240 分钟（4 小时）
	var sv SettingsView
	e.do(e.owner, "GET", "/api/settings", nil, &sv, 200)
	if sv.IdleOfflineByTool[protocol.ToolClaude] != 240 || sv.IdleOfflineByTool[protocol.ToolCodex] != 240 || sv.IdleOfflineByTool[protocol.ToolAgy] != 240 {
		t.Fatalf("默认 idle_offline_by_tool 不对：%+v", sv.IdleOfflineByTool)
	}

	baseBody := func(extra map[string]any) map[string]any {
		m := map[string]any{
			"public_url":       "",
			"ai":               map[string]any{},
			"summary_base_url": "",
			"summary_model":    "",
			"notify_default":   map[string]any{},
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// 2. 更新全局按工具默认并校验边界
	e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{
		"idle_offline_by_tool": map[string]int{"claude": 180, "codex": 360, "agy": 120},
	}), &sv, 200)
	if sv.IdleOfflineByTool["claude"] != 180 || sv.IdleOfflineByTool["codex"] != 360 || sv.IdleOfflineByTool["agy"] != 120 {
		t.Fatalf("更新后 idle_offline_by_tool 不对：%+v", sv.IdleOfflineByTool)
	}
	// 传 0 或省略保留当前值
	e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{
		"idle_offline_by_tool": map[string]int{"claude": 0, "agy": 150},
	}), &sv, 200)
	if sv.IdleOfflineByTool["claude"] != 180 || sv.IdleOfflineByTool["codex"] != 360 || sv.IdleOfflineByTool["agy"] != 150 {
		t.Fatalf("传 0 或省略应保留当前值：%+v", sv.IdleOfflineByTool)
	}
	// 越界返回 400
	for _, bad := range []map[string]int{{"claude": 59}, {"codex": 1441}, {"agy": -10}} {
		e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{"idle_offline_by_tool": bad}), nil, 400)
	}

	// 3. 分层生效：无项目归属走全局按工具默认；项目未覆盖走全局按工具默认；项目覆盖优先；项目传 0 清空覆盖
	pid := "proj-idle-layer"
	if _, err := e.st.DB().Exec(`INSERT INTO projects(id, name, remote, doc_root, created_at) VALUES(?, 'demo', '', 'docs', ?)`, pid, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if got := e.h.idleOfflineFor(ctx, protocol.ToolAgy, ""); got != 150*time.Minute {
		t.Fatalf("无项目 agy 应走全局默认 150m，实际 %v", got)
	}
	if got := e.h.idleOfflineFor(ctx, protocol.ToolAgy, pid); got != 150*time.Minute {
		t.Fatalf("项目未覆盖时 agy 应走全局默认 150m，实际 %v", got)
	}
	// 项目级覆盖 90 分钟
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{"name": "demo", "doc_root": "docs", "idle_offline_minutes": 90}, nil, 200)
	if got := e.h.idleOfflineFor(ctx, protocol.ToolAgy, pid); got != 90*time.Minute {
		t.Fatalf("项目覆盖后应为 90m，实际 %v", got)
	}
	if got := e.h.idleOfflineFor(ctx, protocol.ToolClaude, pid); got != 90*time.Minute {
		t.Fatalf("项目覆盖应对本项目所有工具生效 90m，实际 %v", got)
	}
	// 项目非法值 59 返回 400
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{"name": "demo", "doc_root": "docs", "idle_offline_minutes": 59}, nil, 400)
	// 项目传 0 清空覆盖，回退到全局按工具默认
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{"name": "demo", "doc_root": "docs", "idle_offline_minutes": 0}, nil, 200)
	if got := e.h.idleOfflineFor(ctx, protocol.ToolAgy, pid); got != 150*time.Minute {
		t.Fatalf("清空项目覆盖后 agy 应回到全局默认 150m，实际 %v", got)
	}
	if got := e.h.idleOfflineFor(ctx, protocol.ToolClaude, pid); got != 180*time.Minute {
		t.Fatalf("清空项目覆盖后 claude 应回到全局默认 180m，实际 %v", got)
	}
}

func TestIdleOfflineLiteAndPlainSemantics(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev, err := e.st.CreateDevice(ctx, "dev-r436", "hash-r436")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r436", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	save := func(key, tool, projectID, role string) {
		t.Helper()
		if err := e.st.SaveSession(ctx, store.Session{
			Key: key, Tool: tool, SessionID: key, DeviceID: dev.ID, ProjectID: projectID,
			State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now,
		}); err != nil {
			t.Fatal(err)
		}
		if role != "" {
			if _, err := e.st.SetRole(ctx, key, role); err != nil {
				t.Fatal(err)
			}
		}
	}
	save("agy:lite-1", protocol.ToolAgy, projID, roles.Lite)
	save("agy:plain-noproj", protocol.ToolAgy, "", "")
	save("agy:locked-lite", protocol.ToolAgy, projID, roles.Lite)
	save("dsh:auto-1", protocol.ToolDSH, projID, "")

	// 1. trackIdleWait 覆盖轻接入与无项目无身份会话，跳过 DSH 与锁定在线
	until := now.Add(2 * time.Hour)
	if err := e.st.SetKeepOnline(ctx, "agy:locked-lite", &until); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"agy:lite-1", "agy:plain-noproj", "agy:locked-lite", "dsh:auto-1"} {
		s, _ := e.st.GetSession(ctx, key)
		e.h.trackIdleWait(ctx, nil, s, protocol.Event{Name: protocol.EventWait, Time: now})
	}
	for _, key := range []string{"agy:lite-1", "agy:plain-noproj"} {
		if s, _ := e.st.GetSession(ctx, key); s.IdleWaitSince == nil {
			t.Fatalf("%s 挂起 ks wait 应记录空等起点", key)
		}
	}
	for _, key := range []string{"agy:locked-lite", "dsh:auto-1"} {
		if s, _ := e.st.GetSession(ctx, key); s.IdleWaitSince != nil {
			t.Fatalf("%s 不应记录空等起点", key)
		}
	}

	// 2. 满门槛后 checkWait(afterTimeout=true)：lite 与无项目无身份均下线，提示不要求 handoff_write、不误报 ks takeover，指引 ks relay
	past := now.Add(-5 * time.Hour)
	for _, key := range []string{"agy:lite-1", "agy:plain-noproj", "agy:locked-lite"} {
		if err := e.st.ResetIdleWait(ctx, key, past); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"agy:lite-1", "agy:plain-noproj"} {
		wc, err := e.h.checkWait(ctx, key, "", true)
		if err != nil {
			t.Fatalf("%s checkWait 失败：%v", key, err)
		}
		if !wc.Offline || !wc.Retired {
			t.Fatalf("%s 满门槛应记为已下线：%+v", key, wc)
		}
		if strings.Contains(wc.Hint, "handoff_write") || strings.Contains(wc.Hint, "ks takeover") {
			t.Fatalf("%s 下线提示不应要求 handoff_write 或 ks takeover：%s", key, wc.Hint)
		}
		if !strings.Contains(wc.Hint, "ks wait") || !strings.Contains(wc.Hint, "ks relay") {
			t.Fatalf("%s 下线提示应指导停挂 ks wait 并提及按需 ks relay：%s", key, wc.Hint)
		}
		// 下线后再调 checkWait(false) 同样返回 Retired+Offline 且不要求 handoff_write / ks takeover
		wc2, err := e.h.checkWait(ctx, key, "", false)
		if err != nil || !wc2.Offline || !wc2.Retired || strings.Contains(wc2.Hint, "handoff_write") || strings.Contains(wc2.Hint, "ks takeover") {
			t.Fatalf("%s 下线后再次 checkWait 返回不对：%+v err=%v", key, wc2, err)
		}
	}

	// 3. 锁定在线会话即使超过门槛也豁免下线（D-5932）
	wcLock, err := e.h.checkWait(ctx, "agy:locked-lite", "", true)
	if err != nil || wcLock.Offline || wcLock.Retired || wcLock.KeepOnlineUntil == "" {
		t.Fatalf("锁定在线轻接入会话不应空等下线：%+v err=%v", wcLock, err)
	}
	if s, _ := e.st.GetSession(ctx, "agy:locked-lite"); s.OfflineAt != nil {
		t.Fatal("锁定在线会话 OfflineAt 应保持为空")
	}

	// 4. 统一 OfflineAt 语义：state.go / roster.go / teammsg.go / turns.go
	for _, key := range []string{"agy:lite-1", "agy:plain-noproj"} {
		s, _ := e.st.GetSession(ctx, key)
		s.Parked = false
		stopped := applyEvent(&s, dev.ID, s.ProjectID, protocol.Event{Tool: protocol.ToolAgy, SessionID: key, Name: "Stop", Time: now.Add(time.Minute)})
		if stopped.State != store.StateIdle {
			t.Fatalf("%s 下线后 Stop 应记为空闲，实际 %s", key, stopped.State)
		}
		wakeNow, why := wakeAbilityAt(s, now)
		if wakeNow || !strings.Contains(why, "已下线") || strings.Contains(why, "接任的新会话") {
			t.Fatalf("%s wakeAbilityAt 不对：now=%v why=%q", key, wakeNow, why)
		}
		dl := deliveryOf(store.Decision{Code: "D-1", SessionKey: key, Status: store.DecAnswered}, s, true, now)
		if dl.Status != PendingWakeSt || !strings.Contains(dl.Reason, "已下线") || strings.Contains(dl.Reason, "ks takeover") {
			t.Fatalf("%s deliveryOf 不对：%+v", key, dl)
		}
		wd := webDelivery(store.Act{Status: store.DecAnswered}, s, false)
		if wd.Status != "offline" || wd.Command != "" || strings.Contains(wd.Reason, "接任") {
			t.Fatalf("%s webDelivery 不应带接任命令：%+v", key, wd)
		}
	}

	// 5. 用户主动发新消息后解除空等下线并清零空等起点
	liteSess, _ := e.st.GetSession(ctx, "agy:lite-1")
	e.h.trackIdleWait(ctx, &liteSess, liteSess, protocol.Event{Name: "UserPromptSubmit", Time: now.Add(2 * time.Minute)})
	if after, _ := e.st.GetSession(ctx, "agy:lite-1"); after.OfflineAt != nil || after.IdleWaitSince != nil {
		t.Fatalf("用户发消息后应解除空等下线并清空空等起点：offline=%v idle=%v", after.OfflineAt, after.IdleWaitSince)
	}
}

func TestPMIdleOfflineExemptWhileDelegatedInProgress(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev, err := e.st.CreateDevice(ctx, "dev-r447", "hash-r447")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r447", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	save := func(key, role, state string, parked bool) {
		t.Helper()
		if err := e.st.SaveSession(ctx, store.Session{
			Key: key, Tool: protocol.ToolClaude, SessionID: key, DeviceID: dev.ID, ProjectID: projID,
			State: state, Parked: parked, StartedAt: now, LastActiveAt: now, StateSince: now,
		}); err != nil {
			t.Fatal(err)
		}
		if role != "" {
			if _, err := e.st.SetRole(ctx, key, role); err != nil {
				t.Fatal(err)
			}
		}
	}
	save("claude:r447-pm", roles.PM, store.StateParked, true)
	save("claude:r447-dev", roles.Dev, store.StateRunning, false)
	save("claude:r447-aide", roles.Aide, store.StateParked, true)

	// 创建两条由开发会话处理中的需求（in_progress）
	r1, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: projID, Title: "开发中的卡 1", Status: store.ReqInProgress, Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: projID, Title: "开发中的卡 2", Status: store.ReqInProgress, Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.LinkSession(ctx, r1.ID, "claude:r447-dev"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.LinkSession(ctx, r2.ID, "claude:r447-dev"); err != nil {
		t.Fatal(err)
	}

	// 1. 开发在做需求期间，主调度挂 ks wait 不累计空等起点
	pm, _ := e.st.GetSession(ctx, "claude:r447-pm")
	e.h.trackIdleWait(ctx, nil, pm, protocol.Event{Name: protocol.EventWait, Time: now})
	if pmAfter, _ := e.st.GetSession(ctx, "claude:r447-pm"); pmAfter.IdleWaitSince != nil {
		t.Fatalf("名下有开发进行中需求时，主调度挂 ks wait 不应记录空等起点：%v", pmAfter.IdleWaitSince)
	}

	// 2. 即使开发做卡超过 4 小时门槛（人工回拨 idle_wait_since 模拟），主调度仍不下线且清除空等起点
	if err := e.st.ResetIdleWait(ctx, "claude:r447-pm", now.Add(-6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	pm, _ = e.st.GetSession(ctx, "claude:r447-pm")
	if _, _, ok := e.h.idleState(ctx, pm, now); ok {
		t.Fatal("开发做进行中需求期间，主调度 idleState 应返回 ok=false")
	}
	wcStart, err := e.h.checkWait(ctx, "claude:r447-pm", "", false)
	if err != nil || wcStart.IdleLeft != "" || wcStart.Offline {
		t.Fatalf("开发做进行中需求期间，主调度 checkWait 不应返回 IdleLeft 或 Offline：%+v err=%v", wcStart, err)
	}
	if err := e.st.ResetIdleWait(ctx, "claude:r447-pm", now.Add(-6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	wcTimeout, err := e.h.checkWait(ctx, "claude:r447-pm", "", true)
	if err != nil || wcTimeout.Offline || wcTimeout.Retired {
		t.Fatalf("开发做卡超过门槛时，主调度不应空等下线：%+v err=%v", wcTimeout, err)
	}
	if pmAfter, _ := e.st.GetSession(ctx, "claude:r447-pm"); pmAfter.OfflineAt != nil || pmAfter.IdleWaitSince != nil {
		t.Fatalf("主调度不应下线且空等起点应已清空：offline=%v idle=%v", pmAfter.OfflineAt, pmAfter.IdleWaitSince)
	}

	// 3. 不影响其他角色（主助理 / 开发）正常的空等下线逻辑
	aide, _ := e.st.GetSession(ctx, "claude:r447-aide")
	if _, _, ok := e.h.idleState(ctx, aide, now); !ok {
		t.Fatal("R-447 豁免不应影响主助理正常的空等下线判定")
	}
	devSess, _ := e.st.GetSession(ctx, "claude:r447-dev")
	if _, _, ok := e.h.idleState(ctx, devSess, now); !ok {
		t.Fatal("R-447 豁免不应影响开发会话正常的空等下线判定")
	}

	// 4. R-1 交回待验收后，因为还有 R-2 进行中，主调度仍不累计空等
	if _, err := e.st.SetRequirementStatus(ctx, r1.ID, store.ReqReview); err != nil {
		t.Fatal(err)
	}
	e.h.syncPMIdleWait(ctx, projID, now.Add(time.Minute))
	if pmAfter, _ := e.st.GetSession(ctx, "claude:r447-pm"); pmAfter.IdleWaitSince != nil {
		t.Fatalf("仍有 R-2 进行中时，主调度不应开始累计空等：%v", pmAfter.IdleWaitSince)
	}

	// 5. R-2 搁置后，所有进行中需求都已交回或搁置，主调度照常开始累计空等并在满门槛后下线
	if _, err := e.st.SetRequirementStatus(ctx, r2.ID, store.ReqShelved); err != nil {
		t.Fatal(err)
	}
	e.h.syncPMIdleWait(ctx, projID, now.Add(2*time.Minute))
	pmAfter, _ := e.st.GetSession(ctx, "claude:r447-pm")
	if pmAfter.IdleWaitSince == nil {
		t.Fatal("需求全部交回或搁置后，待命中的主调度应立即开始累计空等")
	}
	if _, _, ok := e.h.idleState(ctx, pmAfter, now.Add(3*time.Minute)); !ok {
		t.Fatal("需求全部交回或搁置后，主调度 idleState 应恢复为 ok=true")
	}
	if err := e.st.ResetIdleWait(ctx, "claude:r447-pm", now.Add(-5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	wcDone, err := e.h.checkWait(ctx, "claude:r447-pm", "", true)
	if err != nil || !wcDone.Offline || !wcDone.Retired {
		t.Fatalf("需求全部交回或搁置且空等满门槛后，主调度应照常下线：%+v err=%v", wcDone, err)
	}
}

func TestPMIdleOfflineDelegatedEdgeCases(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev, err := e.st.CreateDevice(ctx, "dev-r447-edge", "hash-r447-edge")
	if err != nil {
		t.Fatal(err)
	}
	proj1, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r447-p1", nil)
	if err != nil {
		t.Fatal(err)
	}
	proj2, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r447-p2", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	save := func(key, projectID, role, state string, parked bool) {
		t.Helper()
		if err := e.st.SaveSession(ctx, store.Session{
			Key: key, Tool: protocol.ToolClaude, SessionID: key, DeviceID: dev.ID, ProjectID: projectID,
			State: state, Parked: parked, StartedAt: now, LastActiveAt: now, StateSince: now,
		}); err != nil {
			t.Fatal(err)
		}
		if role != "" {
			if _, err := e.st.SetRole(ctx, key, role); err != nil {
				t.Fatal(err)
			}
		}
	}
	save("claude:edge-pm", proj1, roles.PM, store.StateParked, true)
	save("claude:edge-aide", proj1, roles.Aide, store.StateParked, true)
	save("claude:edge-ended-dev", proj1, roles.Dev, store.StateEnded, false)
	save("claude:edge-other-dev", proj2, roles.Dev, store.StateRunning, false)
	save("claude:edge-live-dev", proj1, roles.Dev, store.StateRunning, false)

	// 1. 仅有主助理（创建/放行留下的关联）和主调度自己关联的 in_progress 需求，不算别的会话在做
	rSelf, _ := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: proj1, Title: "主调度自做", Status: store.ReqInProgress})
	_ = e.st.LinkSession(ctx, rSelf.ID, "claude:edge-aide")
	_ = e.st.LinkSession(ctx, rSelf.ID, "claude:edge-pm")

	// 2. 关联已结束开发会话的 in_progress 需求，不算活跃会话在做
	rEnded, _ := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: proj1, Title: "旧开发已退出", Status: store.ReqInProgress})
	_ = e.st.LinkSession(ctx, rEnded.ID, "claude:edge-ended-dev")

	// 3. 别的项目的 in_progress 需求，不影响本项目主调度
	rOther, _ := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: proj2, Title: "他项目需求", Status: store.ReqInProgress})
	_ = e.st.LinkSession(ctx, rOther.ID, "claude:edge-other-dev")

	// 4. 受阻 / 待开始 / 待验收需求即使关联活跃开发，也不算进行中
	for _, st := range []string{store.ReqReady, store.ReqBlocked, store.ReqReview} {
		r, _ := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: proj1, Title: "非进行中-" + st, Status: st})
		_ = e.st.LinkSession(ctx, r.ID, "claude:edge-live-dev")
	}

	pm, _ := e.st.GetSession(ctx, "claude:edge-pm")
	if e.h.pmHasDelegatedInProgress(ctx, pm) {
		t.Fatal("以上边界情形均不应豁免主调度空等下线")
	}

	// 5. 当主调度已累计空等，活跃开发把一条需求改为进行中并关联后，立即清空主调度空等起点
	if err := e.st.MarkIdleWait(ctx, "claude:edge-pm", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	rActive, _ := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: proj1, Title: "开发接手", Status: store.ReqReady})
	_ = e.st.LinkSession(ctx, rActive.ID, "claude:edge-live-dev")
	if _, err := e.st.SetRequirementStatus(ctx, rActive.ID, store.ReqInProgress); err != nil {
		t.Fatal(err)
	}
	e.h.syncPMIdleWait(ctx, proj1, now)
	if pmNow, _ := e.st.GetSession(ctx, "claude:edge-pm"); pmNow.IdleWaitSince != nil {
		t.Fatalf("开发开工后应立即清除主调度已有空等起点：%v", pmNow.IdleWaitSince)
	}
	// 开发会话结束后（SessionEnd），不再有活跃会话处理，主调度恢复累计空等
	devEnded, _ := e.st.GetSession(ctx, "claude:edge-live-dev")
	devEnded.State = store.StateEnded
	_ = e.st.SaveSession(ctx, devEnded)
	e.h.trackIdleWait(ctx, nil, devEnded, protocol.Event{Name: "SessionEnd", Time: now.Add(time.Minute)})
	if pmNow, _ := e.st.GetSession(ctx, "claude:edge-pm"); pmNow.IdleWaitSince == nil {
		t.Fatal("开发会话退出后，待命中的主调度应恢复累计空等")
	}
}

func TestTakeOverOfflineSameDeviceDedup(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev1, err := e.st.CreateDevice(ctx, "dev-same-1", "tok-same-1")
	if err != nil {
		t.Fatal(err)
	}
	dev2, err := e.st.CreateDevice(ctx, "dev-other-2", "tok-other-2")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := e.st.ResolveProject(ctx, dev1.ID, "/tmp/demo-r448", nil)
	if err != nil {
		t.Fatal(err)
	}

	ch1 := make(chan protocol.Envelope, 8)
	ch2 := make(chan protocol.Envelope, 8)
	e.h.mu.Lock()
	e.h.conns[dev1.ID] = &deviceConn{dev: dev1, out: ch1}
	e.h.conns[dev2.ID] = &deviceConn{dev: dev2, out: ch2}
	e.h.mu.Unlock()

	now := time.Now().UTC()
	offlineAt := now.Add(-10 * time.Minute)
	save := func(key, devID, role string, off *time.Time) store.Session {
		t.Helper()
		s := store.Session{
			Key: key, Tool: protocol.ToolClaude, SessionID: key, DeviceID: devID, ProjectID: projID,
			Role: role, State: store.StateIdle, StartedAt: now, LastActiveAt: now, StateSince: now,
		}
		if err := e.st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if off != nil {
			if _, err := e.st.SetOffline(ctx, key, off); err != nil {
				t.Fatal(err)
			}
		}
		got, err := e.st.GetSession(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	// 1. 同设备接任：只应向 dev1 推送一次 MsgDecisions
	fromSame := save("claude:old-same", dev1.ID, roles.Aide, &offlineAt)
	toSame := save("claude:new-same", dev1.ID, roles.Aide, nil)
	if _, err := e.st.CreateDecision(ctx, store.Decision{
		Kind: store.KindTell, SessionKey: fromSame.Key, ProjectID: projID, Question: "积压消息", Answer: "请接手处理",
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.h.takeOverOffline(ctx, fromSame, toSame); n != 1 {
		t.Fatalf("同设备接任应转交 1 条消息，实际 %d", n)
	}
	if len(ch1) != 1 {
		t.Fatalf("同设备接任应只推送 1 次 MsgDecisions，实际 %d 次", len(ch1))
	}
	env1 := <-ch1
	if env1.Type != protocol.MsgDecisions || len(env1.Decisions) != 1 || env1.Decisions[0].SessionKey != toSame.Key {
		t.Fatalf("推送内容应为转交后的新会话决策：%#v", env1)
	}

	// 2. 跨设备接任：仍应分别向新旧两台设备各推送 1 次 MsgDecisions
	fromCross := save("claude:old-cross", dev1.ID, roles.PM, &offlineAt)
	toCross := save("claude:new-cross", dev2.ID, roles.PM, nil)
	if _, err := e.st.CreateDecision(ctx, store.Decision{
		Kind: store.KindTell, SessionKey: fromCross.Key, ProjectID: projID, Question: "跨设备积压", Answer: "转交新设备",
	}); err != nil {
		t.Fatal(err)
	}
	if n := e.h.takeOverOffline(ctx, fromCross, toCross); n != 1 {
		t.Fatalf("跨设备接任应转交 1 条消息，实际 %d", n)
	}
	if len(ch1) != 1 || len(ch2) != 1 {
		t.Fatalf("跨设备接任应分别推送 1 次给新旧设备，实际 dev1=%d dev2=%d", len(ch1), len(ch2))
	}
}

// R-475 / D-6559：项目设置里可独立关闭「开发待命超时」与「空等下线」，关闭时保留原自定义分钟数；
// 关闭「开发待命超时」立即清除存量待命超时标记恢复订阅且不再提醒；关闭「空等下线」停止累计空等且不再自动下线（已下线会话保持现状）。
func TestProjectIdleSwitchesR475(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev, err := e.st.CreateDevice(ctx, "dev-r475", "tok-r475")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r475", nil)
	if err != nil {
		t.Fatal(err)
	}
	otherPID, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r475-other", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 新建项目默认两项均开启
	p, err := e.st.GetProject(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if !p.DevIdleEnabled || !p.IdleOfflineEnabled {
		t.Fatalf("新项目应默认开启两项开关：dev_idle_enabled=%v idle_offline_enabled=%v", p.DevIdleEnabled, p.IdleOfflineEnabled)
	}

	// 先自定义分钟数（开发待命 45 分钟，空等下线 90 分钟）
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":                 p.Name,
		"doc_root":             p.DocRoot,
		"dev_idle_minutes":     45,
		"idle_offline_minutes": 90,
	}, nil, 200)

	now := time.Now().UTC()
	save := func(key, projectID, role, state string, parked bool) {
		t.Helper()
		s := store.Session{
			Key: key, Tool: protocol.ToolClaude, SessionID: key, DeviceID: dev.ID, ProjectID: projectID,
			State: state, Parked: parked, StartedAt: now, LastActiveAt: now, StateSince: now,
		}
		if err := e.st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if role != "" {
			if _, err := e.st.SetRole(ctx, key, role); err != nil {
				t.Fatal(err)
			}
		}
	}
	save("claude:r475-pm", pid, roles.PM, store.StateParked, true)
	save("claude:r475-dev", pid, roles.Dev, store.StateParked, true)
	save("claude:r475-off", pid, roles.Aide, store.StateIdle, false)
	save("claude:r475-other-dev", otherPID, roles.Dev, store.StateParked, true)

	// 制造存量状态：dev 已被标待命超时，other-dev 也被标待命超时，pm 已累计空等，off 已下线
	if err := e.st.SetIdle(ctx, "claude:r475-dev", now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetIdle(ctx, "claude:r475-other-dev", now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := e.st.MarkIdleWait(ctx, "claude:r475-pm", now.Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	pastOff := now.Add(-20 * time.Minute)
	if _, err := e.st.SetOffline(ctx, "claude:r475-off", &pastOff); err != nil {
		t.Fatal(err)
	}

	// 验证关闭前 r475-dev 不在订阅者里
	subsBefore, _ := e.st.WaitSubscribers(ctx, pid)
	for _, sub := range subsBefore {
		if sub.Key == "claude:r475-dev" {
			t.Fatal("关闭前已待命超时的开发不应在订阅者列表里")
		}
	}

	// 2. 关闭两项开关（不传分钟数），应保留原分钟数 45 / 90
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":                 p.Name,
		"doc_root":             p.DocRoot,
		"dev_idle_enabled":     false,
		"idle_offline_enabled": false,
	}, nil, 200)

	pOff, err := e.st.GetProject(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	if pOff.DevIdleEnabled || pOff.IdleOfflineEnabled {
		t.Fatalf("两项开关应已关闭：%+v", pOff)
	}
	if pOff.DevIdleMinutes != 45 || pOff.IdleOfflineMinutes != 90 {
		t.Fatalf("关闭开关后应保留原自定义分钟数 45/90，实际 %d/%d", pOff.DevIdleMinutes, pOff.IdleOfflineMinutes)
	}

	// 存量待命超时标记应立即清除并恢复订阅；其他项目不受影响
	if s, _ := e.st.GetSession(ctx, "claude:r475-dev"); s.IdleAt != nil {
		t.Fatalf("关闭开发待命超时后应立即清除本项目存量 idle_at：%v", s.IdleAt)
	}
	if s, _ := e.st.GetSession(ctx, "claude:r475-other-dev"); s.IdleAt == nil {
		t.Fatal("其他项目的待命超时标记不应被清除")
	}
	subsAfter, _ := e.st.WaitSubscribers(ctx, pid)
	foundDev := false
	for _, sub := range subsAfter {
		if sub.Key == "claude:r475-dev" {
			foundDev = true
		}
	}
	if !foundDev {
		t.Fatal("清除待命超时后开发会话应立即恢复在订阅者列表里")
	}

	// 存量空等起点应已清零，而已下线会话保持现状
	if s, _ := e.st.GetSession(ctx, "claude:r475-pm"); s.IdleWaitSince != nil {
		t.Fatalf("关闭空等下线后应清除未下线会话的 idle_wait_since：%v", s.IdleWaitSince)
	}
	if s, _ := e.st.GetSession(ctx, "claude:r475-off"); s.OfflineAt == nil {
		t.Fatal("关闭空等下线后已下线会话应保持现状")
	}

	// 3. 关闭后 devIdleSweep 不再标记也不发提醒
	tellsBefore, _ := e.st.ListDecisions(ctx, nil, -1)
	e.h.DevIdleSweep(ctx, now.Add(5*time.Hour))
	if s, _ := e.st.GetSession(ctx, "claude:r475-dev"); s.IdleAt != nil {
		t.Fatalf("关闭后巡查不应标记待命超时：%v", s.IdleAt)
	}
	tellsAfter, _ := e.st.ListDecisions(ctx, nil, -1)
	for _, d := range tellsAfter {
		if d.Kind == store.KindTell && d.SessionKey == "claude:r475-pm" && strings.Contains(d.Answer, "待命超时") && len(tellsAfter) > len(tellsBefore) {
			t.Fatalf("关闭后不应再向主调度发待命超时提醒：%s", d.Answer)
		}
	}

	// 4. 关闭后挂 ks wait 不累计空等，checkWait 不返回 IdleLeft，超时复查也不下线
	pmSess, _ := e.st.GetSession(ctx, "claude:r475-pm")
	e.h.trackIdleWait(ctx, nil, pmSess, protocol.Event{Name: protocol.EventWait, Time: now})
	if s, _ := e.st.GetSession(ctx, "claude:r475-pm"); s.IdleWaitSince != nil {
		t.Fatalf("关闭空等下线后挂 wait 不应记录空等起点：%v", s.IdleWaitSince)
	}
	chk, err := e.h.checkWait(ctx, "claude:r475-pm", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if chk.IdleLeft != "" {
		t.Fatalf("关闭空等下线后 checkWait 不应返回 IdleLeft：%q", chk.IdleLeft)
	}
	// 即使手动写回很早的空等起点，超时复查也不下线并清理起点
	if err := e.st.ResetIdleWait(ctx, "claude:r475-pm", now.Add(-10*time.Hour)); err != nil {
		t.Fatal(err)
	}
	chk2, err := e.h.checkWait(ctx, "claude:r475-pm", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if chk2.Offline || chk2.Retired {
		t.Fatalf("关闭空等下线后超时复查不应下线：%+v", chk2)
	}
	if s, _ := e.st.GetSession(ctx, "claude:r475-pm"); s.OfflineAt != nil || s.IdleWaitSince != nil {
		t.Fatalf("关闭空等下线后会话不应下线且空等起点应清零：offline=%v idle=%v", s.OfflineAt, s.IdleWaitSince)
	}

	// 5. 重新打开两项开关，沿用保留的自定义分钟数（45 / 90）
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":                 p.Name,
		"doc_root":             p.DocRoot,
		"dev_idle_enabled":     true,
		"idle_offline_enabled": true,
	}, nil, 200)
	pOn, _ := e.st.GetProject(ctx, pid)
	if !pOn.DevIdleEnabled || !pOn.IdleOfflineEnabled || pOn.DevIdleMinutes != 45 || pOn.IdleOfflineMinutes != 90 {
		t.Fatalf("重新打开后应沿用 45/90：%+v", pOn)
	}
	// 40 分钟不超时，46 分钟超时
	e.h.DevIdleSweep(ctx, now.Add(40*time.Minute))
	if s, _ := e.st.GetSession(ctx, "claude:r475-dev"); s.IdleAt != nil {
		t.Fatal("未满 45 分钟不应待命超时")
	}
	e.h.DevIdleSweep(ctx, now.Add(46*time.Minute))
	if s, _ := e.st.GetSession(ctx, "claude:r475-dev"); s.IdleAt == nil {
		t.Fatal("重新打开后满 45 分钟应标记待命超时")
	}
	// 重新打开后挂 wait 开始累计空等，超过 90 分钟触发下线
	pmSess, _ = e.st.GetSession(ctx, "claude:r475-pm")
	e.h.trackIdleWait(ctx, nil, pmSess, protocol.Event{Name: protocol.EventWait, Time: now})
	if s, _ := e.st.GetSession(ctx, "claude:r475-pm"); s.IdleWaitSince == nil {
		t.Fatal("重新打开空等下线后应恢复累计空等起点")
	}
	if err := e.st.ResetIdleWait(ctx, "claude:r475-pm", time.Now().Add(-95*time.Minute)); err != nil {
		t.Fatal(err)
	}
	chk3, err := e.h.checkWait(ctx, "claude:r475-pm", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !chk3.Offline {
		t.Fatalf("重新打开后超过保留的 90 分钟应触发空等下线：%+v", chk3)
	}

	// 6. 设置变更通知文案检查
	changesOff := projectSettingsChanges(pOn, pOff)
	if len(changesOff) != 2 || !strings.Contains(strings.Join(changesOff, "\n"), "关闭了项目") {
		t.Fatalf("关闭两项开关应产生 2 条设置变更说明：%v", changesOff)
	}
	changesOn := projectSettingsChanges(pOff, pOn)
	if len(changesOn) != 2 || !strings.Contains(strings.Join(changesOn, "\n"), "打开了项目") {
		t.Fatalf("重新打开两项开关应产生 2 条设置变更说明：%v", changesOn)
	}
}
