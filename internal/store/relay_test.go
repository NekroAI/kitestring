package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

func TestRelayHandoffLifecycleAndAtomicTransfer(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	dev, err := st.CreateDevice(ctx, "mac", "tok-hash")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/kitestring", nil)
	if err != nil {
		t.Fatal(err)
	}
	proj := Project{ID: projID}

	now := time.Now().UTC().Truncate(time.Second)
	oldKey := "agy:11111111-aaaa-bbbb-cccc-000000000001"
	newKey := "agy:22222222-aaaa-bbbb-cccc-000000000002"
	thirdKey := "agy:33333333-aaaa-bbbb-cccc-000000000003"
	peerKey := "claude:peer-001"

	for _, s := range []Session{
		{Key: oldKey, Tool: protocol.ToolAgy, SessionID: "11111111-aaaa-bbbb-cccc-000000000001", DeviceID: dev.ID, ProjectID: proj.ID, Model: "gemini-4-neon-high", Cwd: "/repo/kitestring", State: StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: newKey, Tool: protocol.ToolAgy, SessionID: "22222222-aaaa-bbbb-cccc-000000000002", DeviceID: dev.ID, ProjectID: proj.ID, Model: "gemini-4-neon-high", Cwd: "/repo/kitestring", State: StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: thirdKey, Tool: protocol.ToolAgy, SessionID: "33333333-aaaa-bbbb-cccc-000000000003", DeviceID: dev.ID, ProjectID: proj.ID, Model: "gemini-4-neon-high", Cwd: "/repo/kitestring", State: StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: peerKey, Tool: protocol.ToolClaude, SessionID: "peer-001", DeviceID: dev.ID, ProjectID: proj.ID, Cwd: "/repo/kitestring", State: StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	// 轻接入 lite 身份 + 自定义名字/说明 + 锁定在线 + 关联需求 + 待送达消息
	if _, err := st.SetRole(ctx, oldKey, roles.Lite); err != nil {
		t.Fatal(err)
	}
	oldName, oldNote := "主线研发", "负责上下文接力"
	if err := st.SetSessionName(ctx, oldKey, &oldName, &oldNote); err != nil {
		t.Fatal(err)
	}
	keepUntil := now.Add(2 * time.Hour)
	if err := st.SetKeepOnline(ctx, oldKey, &keepUntil); err != nil {
		t.Fatal(err)
	}
	req, err := st.CreateRequirement(ctx, Requirement{ProjectID: proj.ID, Title: "上下文换班", Status: ReqInProgress})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.LinkSession(ctx, req.ID, oldKey); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDecision(ctx, Decision{
		Kind: KindTell, ProjectID: proj.ID, SessionKey: oldKey, AssignedBy: peerKey, Question: "团队消息", Answer: "同伴发来的待送达消息",
	}); err != nil {
		t.Fatal(err)
	}

	// UpdateSessionContext 实时上下文同步
	changed, err := st.UpdateSessionContext(ctx, oldKey, 310_000, 1_000_000, "gemini-4-neon-high")
	if err != nil || !changed {
		t.Fatalf("expected UpdateSessionContext changed=true, got changed=%v err=%v", changed, err)
	}
	changed2, err := st.UpdateSessionContext(ctx, oldKey, 310_000, 1_000_000, "gemini-4-neon-high")
	if err != nil || changed2 {
		t.Fatalf("expected duplicate UpdateSessionContext changed=false, got changed=%v err=%v", changed2, err)
	}

	// 创建定向交接单 H-1
	root, seq, err := st.RelayChainInfo(ctx, oldKey)
	if err != nil || root != oldKey || seq != 1 {
		t.Fatalf("RelayChainInfo got (%q, %d, %v)", root, seq, err)
	}
	hd, reused, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID:       proj.ID,
		FromSession:     oldKey,
		FromRole:        roles.Lite,
		FromName:        oldName,
		FromNote:        oldNote,
		FromTitle:       oldName,
		FromTool:        protocol.ToolAgy,
		FromModel:       "gemini-4-neon-high",
		Cwd:             "/repo/kitestring",
		Requirements:    []string{req.Code},
		KeepOnlineUntil: &keepUntil,
		Doing:           "完成 R-426 后端与测试",
		Agreements:      "保持旧窗口防误关提示",
		Caveats:         "别删演示库",
		ContextTokens:   310_000,
		ContextMax:      1_000_000,
		RelaySeq:        seq,
		ChainRoot:       root,
		Reason:          "context_advise",
		ExpiresAt:       now.Add(3 * time.Minute),
	}, now)
	if err != nil || reused || hd.Code != "H-1" || hd.Status != RelayPending {
		t.Fatalf("CreateRelayHandoff got (%+v, reused=%v, err=%v)", hd, reused, err)
	}

	// 同会话并发幂等：再次创建复用 H-1
	hd2, reused2, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID: proj.ID, FromSession: oldKey, Doing: "更新后的 doing", ExpiresAt: now.Add(3 * time.Minute),
	}, now.Add(5*time.Second))
	if err != nil || !reused2 || hd2.Code != "H-1" || hd2.Doing != "更新后的 doing" {
		t.Fatalf("expected idempotent reuse of H-1, got (%+v, reused=%v, err=%v)", hd2, reused2, err)
	}

	// 记录自动拉起元数据
	hdSpawn, err := st.UpdateRelaySpawn(ctx, "H-1", RelaySpawnAuto, "22222222-aaaa-bbbb-cccc-000000000002", "主线研发 · 接班 #1", protocol.ToolAgy)
	if err != nil || hdSpawn.SpawnMode != RelaySpawnAuto || hdSpawn.ToConvID != "22222222-aaaa-bbbb-cccc-000000000002" {
		t.Fatalf("UpdateRelaySpawn failed: %+v err=%v", hdSpawn, err)
	}

	// 原子过户接棒
	res, err := st.CompleteRelayHandoff(ctx, "H-1", newKey, "", "", protocol.ToolAgy, now.Add(20*time.Second))
	if err != nil {
		t.Fatalf("CompleteRelayHandoff failed: %v", err)
	}
	if res.AlreadyTaken || res.MovedPending != 1 || res.LinkedReqs != 1 || !res.KeepOnlineSet {
		t.Fatalf("unexpected transfer result: %+v", res)
	}
	if res.Handoff.Status != RelayCompleted || res.Handoff.ToSession != newKey {
		t.Fatalf("unexpected completed handoff: %+v", res.Handoff)
	}

	// 验证旧会话：身份清空、释出原名、已交接、锁定在线清除
	oldSess, err := st.GetSession(ctx, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if oldSess.Role != "" || oldSess.Name != "" || oldSess.RetiredAt == nil || oldSess.KeepOnlineUntil != nil {
		t.Fatalf("old session not cleanly retired: role=%q name=%q retired=%v keep=%v", oldSess.Role, oldSess.Name, oldSess.RetiredAt, oldSess.KeepOnlineUntil)
	}

	// 验证新会话：接手 lite 身份、会话名、说明、锁定在线、关联需求、待送达消息
	newSess, err := st.GetSession(ctx, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if newSess.Role != roles.Lite || newSess.Name != oldName || newSess.Note != oldNote || newSess.KeepOnlineUntil == nil {
		t.Fatalf("new session missing transferred state: role=%q name=%q note=%q keep=%v", newSess.Role, newSess.Name, newSess.Note, newSess.KeepOnlineUntil)
	}
	if len(newSess.Requirements) != 1 || newSess.Requirements[0].ID != req.ID {
		t.Fatalf("new session missing linked requirement: %+v", newSess.Requirements)
	}

	// 幂等重复接棒
	resAgain, err := st.CompleteRelayHandoff(ctx, "H-1", newKey, "", "", protocol.ToolAgy, now.Add(25*time.Second))
	if err != nil || !resAgain.AlreadyTaken {
		t.Fatalf("expected idempotent CompleteRelayHandoff, got %+v err=%v", resAgain, err)
	}

	// 第二跳交班（H-2: newKey -> thirdKey）验证链式重定向与序号 #2
	root2, seq2, err := st.RelayChainInfo(ctx, newKey)
	if err != nil || root2 != oldKey || seq2 != 2 {
		t.Fatalf("expected chain root %q seq 2, got (%q, %d, %v)", oldKey, root2, seq2, err)
	}
	if _, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID: proj.ID, FromSession: newKey, FromRole: roles.Lite, FromName: oldName,
		Doing: "第二跳", RelaySeq: seq2, ChainRoot: root2, ExpiresAt: now.Add(5 * time.Minute),
	}, now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteRelayHandoff(ctx, "H-2", thirdKey, "", "", protocol.ToolAgy, now.Add(40*time.Second)); err != nil {
		t.Fatal(err)
	}
	resolved, err := st.ResolveRelayTarget(ctx, oldKey)
	if err != nil || resolved != thirdKey {
		t.Fatalf("expected chained redirect %q -> %q, got %q (err=%v)", oldKey, thirdKey, resolved, err)
	}

	// 熔断频次统计
	cnt, err := st.CountRecentRelays(ctx, oldKey, now.Add(-15*time.Minute))
	if err != nil || cnt != 2 {
		t.Fatalf("expected 2 recent relays on chain, got %d (err=%v)", cnt, err)
	}

	// 近 24 小时互动同伴查询
	peers, err := st.RecentPeerKeys(ctx, proj.ID, oldKey, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// 注意：原待送达消息已转给 newKey，但再写入一条已送达互动验证查询
	if _, err := st.CreateDecision(ctx, Decision{
		Kind: KindTell, ProjectID: proj.ID, SessionKey: peerKey, AssignedBy: oldKey, Question: "团队消息", Answer: "发给同伴",
	}); err != nil {
		t.Fatal(err)
	}
	peers, err = st.RecentPeerKeys(ctx, proj.ID, oldKey, now.Add(-24*time.Hour))
	if err != nil || len(peers) != 1 || peers[0] != peerKey {
		t.Fatalf("expected recent peer [%s], got %v (err=%v)", peerKey, peers, err)
	}
}

func TestExpirePendingRelays(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "exp.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now().UTC().Truncate(time.Second)
	hd, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID: "p1", FromSession: "agy:exp-1", Doing: "测试超时", ExpiresAt: now.Add(3 * time.Minute),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	expired, err := st.ExpirePendingRelays(ctx, now.Add(2*time.Minute))
	if err != nil || len(expired) != 0 {
		t.Fatalf("should not expire early: %+v err=%v", expired, err)
	}
	expired, err = st.ExpirePendingRelays(ctx, now.Add(4*time.Minute))
	if err != nil || len(expired) != 1 || expired[0].Code != hd.Code || expired[0].Status != RelayExpired {
		t.Fatalf("expected 1 expired handoff, got %+v err=%v", expired, err)
	}
	got, err := st.GetRelayHandoff(ctx, hd.Code)
	if err != nil || got.Status != RelayExpired {
		t.Fatalf("expected persisted expired status, got %+v err=%v", got, err)
	}
}

// R-428 回归：新会话（或旧会话）在 sessions 表中 project_id 为 SQL NULL 时，
// CompleteRelayHandoff 不得因 Scan NULL->string 报错，且应将原会话的 project_id、cwd 与接班标题补齐给新会话。
func TestCompleteRelayHandoffWithNullProjectID(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "nullproj.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	dev, err := st.CreateDevice(ctx, "mac", "tok-nullproj")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/kitestring", nil)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	oldKey := "agy:aaaaaaaa-1111-2222-3333-000000000001"
	newKey := "agy:bbbbbbbb-1111-2222-3333-000000000002"

	if err := st.SaveSession(ctx, Session{
		Key: oldKey, Tool: protocol.ToolAgy, SessionID: "aaaaaaaa-1111-2222-3333-000000000001",
		DeviceID: dev.ID, ProjectID: projID, Model: "gemini-4-neon-high", Cwd: "/repo/kitestring",
		State: StateParked, StartedAt: now, StateSince: now, LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, oldKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	oldName, oldNote := "纸鸢主调度", "负责项目排期"
	if err := st.SetSessionName(ctx, oldKey, &oldName, &oldNote); err != nil {
		t.Fatal(err)
	}

	// 显式插入 project_id = NULL、cwd = ''、title = '' 的新会话行（还原线上 agy:c14231b5 现场）
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO sessions(
		key, tool, session_id, device_id, project_id, cwd, title, state, started_at, last_active_at
	) VALUES(?, ?, ?, ?, NULL, '', '', ?, ?, ?)`,
		newKey, protocol.ToolAgy, "bbbbbbbb-1111-2222-3333-000000000002", dev.ID, StateRunning, ts(now), ts(now)); err != nil {
		t.Fatal(err)
	}

	hd, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID:   projID,
		FromSession: oldKey,
		FromRole:    roles.PM,
		FromName:    oldName,
		FromNote:    oldNote,
		FromTitle:   oldName,
		FromTool:    protocol.ToolAgy,
		Cwd:         "/repo/kitestring",
		Doing:       "修复 R-428",
		RelaySeq:    1,
		ChainRoot:   oldKey,
		ExpiresAt:   now.Add(3 * time.Minute),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateRelaySpawn(ctx, hd.Code, RelaySpawnAuto, "bbbbbbbb-1111-2222-3333-000000000002", "纸鸢主调度 · 接班 #1", protocol.ToolAgy); err != nil {
		t.Fatal(err)
	}

	res, err := st.CompleteRelayHandoff(ctx, hd.Code, newKey, "", "", protocol.ToolAgy, now.Add(10*time.Second))
	if err != nil {
		t.Fatalf("CompleteRelayHandoff failed when new session has NULL project_id: %v", err)
	}
	if res.Handoff.Status != RelayCompleted || res.Handoff.ToSession != newKey {
		t.Fatalf("unexpected handoff result: %+v", res.Handoff)
	}

	newSess, err := st.GetSession(ctx, newKey)
	if err != nil {
		t.Fatal(err)
	}
	if newSess.ProjectID != projID {
		t.Fatalf("expected new session project_id=%q, got %q", projID, newSess.ProjectID)
	}
	if newSess.Cwd != "/repo/kitestring" {
		t.Fatalf("expected new session cwd inherited as /repo/kitestring, got %q", newSess.Cwd)
	}
	if newSess.Title != "纸鸢主调度 · 接班 #1" {
		t.Fatalf("expected new session title backfilled, got %q", newSess.Title)
	}
	if newSess.Role != roles.PM || newSess.Name != oldName || newSess.Note != oldNote {
		t.Fatalf("expected transferred role/name/note, got role=%q name=%q note=%q", newSess.Role, newSess.Name, newSess.Note)
	}

	// 同时覆盖旧会话与新会话均为 project_id = NULL 的无项目换班场景
	orphanOld := "agy:cccccccc-1111-2222-3333-000000000003"
	orphanNew := "agy:dddddddd-1111-2222-3333-000000000004"
	for _, kv := range [][2]string{{orphanOld, "cccccccc-1111-2222-3333-000000000003"}, {orphanNew, "dddddddd-1111-2222-3333-000000000004"}} {
		if _, err := st.DB().ExecContext(ctx, `INSERT INTO sessions(
			key, tool, session_id, device_id, project_id, state, started_at, last_active_at
		) VALUES(?, ?, ?, ?, NULL, ?, ?, ?)`,
			kv[0], protocol.ToolAgy, kv[1], dev.ID, StateRunning, ts(now), ts(now)); err != nil {
			t.Fatal(err)
		}
	}
	hd2, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		FromSession: orphanOld, Doing: "无项目接力", ExpiresAt: now.Add(3 * time.Minute),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteRelayHandoff(ctx, hd2.Code, orphanNew, "", "临时会话 · 接班 #1", protocol.ToolAgy, now.Add(15*time.Second)); err != nil {
		t.Fatalf("CompleteRelayHandoff failed when both sessions have NULL project_id: %v", err)
	}
}

func TestRelayUpdatePendingExpiredPersistKeepOnlineAndCircuitCount(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "r427.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	dev, _ := st.CreateDevice(ctx, "mac", "tok")
	projID, _ := st.ResolveProject(ctx, dev.ID, "/repo/r427", nil)
	now := time.Now().UTC().Truncate(time.Second)

	oldKey := "agy:aaaa1111-0000-0000-0000-000000000001"
	newKey := "agy:bbbb2222-0000-0000-0000-000000000002"
	ghostOld := "agy:cccc3333-0000-0000-0000-000000000003"
	ghostNew := "agy:dddd4444-0000-0000-0000-000000000004"
	for _, k := range []string{oldKey, newKey, ghostNew} {
		_ = st.SaveSession(ctx, Session{
			Key: k, Tool: protocol.ToolAgy, SessionID: k[4:], DeviceID: dev.ID, ProjectID: projID,
			State: StateParked, StartedAt: now, StateSince: now, LastActiveAt: now,
		})
	}

	// 1. UpdatePendingRelay 原子更新：未过期可更新，已过期返回 ErrNotFound 且不新建残缺单
	hd, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID: projID, FromSession: oldKey, FromRole: roles.Lite, Doing: "初稿", Agreements: "保留约定",
		ChainRoot: oldKey, RelaySeq: 1, ExpiresAt: now.Add(2 * time.Minute),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	upd, err := st.UpdatePendingRelay(ctx, oldKey, "修订稿", "", "新增注意", "", now.Add(30*time.Second))
	if err != nil || upd.Code != hd.Code || upd.Doing != "修订稿" || upd.Agreements != "保留约定" || upd.Caveats != "新增注意" {
		t.Fatalf("UpdatePendingRelay unexpected: %+v err=%v", upd, err)
	}
	if _, err := st.UpdatePendingRelay(ctx, oldKey, "超时后更新", "", "", "", now.Add(3*time.Minute)); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound on expired pending relay, got %v", err)
	}

	// 2. CompleteRelayHandoff 超时落盘不被回滚（R-427 #5）
	if _, err := st.CompleteRelayHandoff(ctx, hd.Code, newKey, "", "", protocol.ToolAgy, now.Add(3*time.Minute)); err == nil {
		t.Fatal("expected timeout error from CompleteRelayHandoff")
	}
	afterExp, err := st.GetRelayHandoff(ctx, hd.Code)
	if err != nil || afterExp.Status != RelayExpired {
		t.Fatalf("expected expired status persisted after CompleteRelayHandoff timeout, got %+v err=%v", afterExp, err)
	}

	// 3. CountRecentRelays 必须计入 expired 单（R-427 #8）
	cnt, err := st.CountRecentRelays(ctx, oldKey, now.Add(-15*time.Minute))
	if err != nil || cnt != 1 {
		t.Fatalf("expected CountRecentRelays to include expired handoff (1), got %d err=%v", cnt, err)
	}

	// 4. 取消锁定在线后交班不误复活（R-427 #6）
	keepUntil := now.Add(3 * time.Hour)
	if err := st.SetKeepOnline(ctx, oldKey, &keepUntil); err != nil {
		t.Fatal(err)
	}
	hd2, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID: projID, FromSession: oldKey, FromRole: roles.Lite, KeepOnlineUntil: &keepUntil,
		Doing: "取消锁定后交班", ChainRoot: oldKey, RelaySeq: 1, ExpiresAt: now.Add(10 * time.Minute),
	}, now.Add(4*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// 用户在网页手动取消了旧会话的锁定在线
	if err := st.SetKeepOnline(ctx, oldKey, nil); err != nil {
		t.Fatal(err)
	}
	res2, err := st.CompleteRelayHandoff(ctx, hd2.Code, newKey, "", "", protocol.ToolAgy, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if res2.KeepOnlineSet {
		t.Fatal("canceled keep_online_until must NOT be resurrected on takeover")
	}
	newSess, _ := st.GetSession(ctx, newKey)
	if newSess.KeepOnlineUntil != nil {
		t.Fatalf("expected new session KeepOnlineUntil=nil, got %v", newSess.KeepOnlineUntil)
	}

	// 5. 旧会话行缺失时仍回退读取建单快照
	hd3, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID: projID, FromSession: ghostOld, FromRole: roles.Lite, KeepOnlineUntil: &keepUntil,
		Doing: "旧行缺失回退快照", ChainRoot: ghostOld, RelaySeq: 1, ExpiresAt: now.Add(10 * time.Minute),
	}, now.Add(5*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	res3, err := st.CompleteRelayHandoff(ctx, hd3.Code, ghostNew, "", "", protocol.ToolAgy, now.Add(6*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !res3.KeepOnlineSet {
		t.Fatal("expected fallback to handoff KeepOnlineUntil snapshot when old session row is missing")
	}
}

func TestRelayFreshAuthKeepOnlineAndExempt(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dev, err := st.CreateDevice(ctx, "dev-r437", "tok-r437")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/r437", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	oldKey := "agy:fresh-old-001"
	newKey := "agy:fresh-new-002"
	for _, k := range []string{oldKey, newKey} {
		_ = st.SaveSession(ctx, Session{
			Key: k, Tool: protocol.ToolAgy, SessionID: k[4:], DeviceID: dev.ID, ProjectID: projID,
			State: StateParked, StartedAt: now, StateSince: now, LastActiveAt: now,
		})
	}

	// 1. 设置锁定在线 + 长任务豁免
	keepUntil := now.Add(4 * time.Hour)
	if err := st.SetKeepOnline(ctx, oldKey, &keepUntil); err != nil {
		t.Fatal(err)
	}
	exemptUntil, err := st.ExtendRelayExempt(ctx, oldKey, 3*time.Hour, false, "大型跨模块重构", "agy:pm-001", now)
	if err != nil {
		t.Fatal(err)
	}
	exemptMap, err := st.RelayExemptForDevice(ctx, dev.ID, now)
	if err != nil || !exemptMap[oldKey].Equal(exemptUntil) {
		t.Fatalf("expected active relay exempt in device map, got %+v err=%v", exemptMap, err)
	}

	// 2. 签发换班授权 RA-1 并由 --fresh 交接单原子消费
	auth, err := st.CreateRelayAuth(ctx, RelayAuth{
		ProjectID:     projID,
		TargetSession: oldKey,
		IssuerKind:    "pm",
		IssuerSession: "agy:pm-001",
		IssuerRole:    roles.PM,
		Fresh:         true,
		Task:          "开始推进 R-438",
		Reason:        "R-437 验收通过",
		ExpiresAt:     now.Add(30 * time.Minute),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Code != "RA-1" || auth.Status != RelayAuthActive {
		t.Fatalf("unexpected auth: %+v", auth)
	}

	hd, reused, err := st.CreateRelayHandoff(ctx, RelayHandoff{
		ProjectID:       projID,
		FromSession:     oldKey,
		FromRole:        roles.Dev,
		KeepOnlineUntil: &keepUntil,
		Fresh:           true,
		Task:            auth.Task,
		AuthCode:        auth.Code,
		AuthorizedBy:    auth.IssuerSession,
		AuthRole:        auth.IssuerRole,
		AuthReason:      auth.Reason,
		Reason:          "card_boundary",
		ChainRoot:       oldKey,
		RelaySeq:        1,
		ExpiresAt:       now.Add(5 * time.Minute),
	}, now)
	if err != nil || reused || !hd.Fresh || hd.Task != "开始推进 R-438" || hd.AuthCode != "RA-1" {
		t.Fatalf("unexpected fresh handoff: %+v reused=%v err=%v", hd, reused, err)
	}
	usedAuth, err := st.GetRelayAuth(ctx, auth.Code)
	if err != nil || usedAuth.Status != RelayAuthUsed || usedAuth.HandoffCode != hd.Code {
		t.Fatalf("expected auth marked used with handoff code, got %+v err=%v", usedAuth, err)
	}

	// 3. 接棒：锁定在线过户给新会话并从旧会话解除；长任务豁免从旧会话清除且不继承给新会话
	res, err := st.CompleteRelayHandoff(ctx, hd.Code, newKey, "fresh-new-002", "开发 · 接班 #1", protocol.ToolAgy, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !res.KeepOnlineSet {
		t.Fatal("expected keep_online_until transferred on --fresh relay")
	}
	oldAfter, _ := st.GetSession(ctx, oldKey)
	newAfter, _ := st.GetSession(ctx, newKey)
	if oldAfter.KeepOnlineUntil != nil {
		t.Fatalf("expected old session KeepOnlineUntil cleared, got %v", oldAfter.KeepOnlineUntil)
	}
	if newAfter.KeepOnlineUntil == nil || !newAfter.KeepOnlineUntil.Equal(keepUntil) {
		t.Fatalf("expected new session KeepOnlineUntil=%v, got %v", keepUntil, newAfter.KeepOnlineUntil)
	}
	if oldAfter.RelayExemptUntil != nil || newAfter.RelayExemptUntil != nil {
		t.Fatalf("expected relay exempt cleared on old and not inherited by new: old=%v new=%v", oldAfter.RelayExemptUntil, newAfter.RelayExemptUntil)
	}
}
