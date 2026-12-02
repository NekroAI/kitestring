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
