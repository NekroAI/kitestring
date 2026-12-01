package hub

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-249：能否立刻叫醒只从记录推，按 harness 和状态分别写明原因。
func TestWakeAbility(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	later, earlier := now.Add(20*time.Minute), now.Add(-time.Minute)
	retired := now.Add(-time.Hour)
	cases := []struct {
		name string
		x    store.Session
		now  bool
		why  string
	}{
		{"Claude 后台 wait", store.Session{Tool: "claude", State: store.StateParked, Parked: true}, true, "后台待命"},
		{"claude-x 后台 wait", store.Session{Tool: "claude", Launcher: "claude-x", State: store.StateParked, Parked: true}, true, "后台待命"},
		{"Codex 前台 wait 未到期", store.Session{Tool: "codex", Client: "cli", State: store.StateParked, Parked: true, ParkedUntil: &later}, true, "前台待命（至 "},
		{"Codex 前台 wait 已到期", store.Session{Tool: "codex", Client: "cli", State: store.StateParked, Parked: true, ParkedUntil: &earlier}, false, "已到期"},
		{"Codex 没挂 wait", store.Session{Tool: "codex", Client: "app-server", State: store.StateWaitReply}, false, "Codex 无法在后台接收，等用户下次发消息"},
		{"Codex 在跑", store.Session{Tool: "codex", State: store.StateRunning}, false, "本轮结束后送达"},
		{"DSH 插件待命", store.Session{Tool: "dsh", State: store.StateParked, Parked: true}, true, "DSH 插件待命"},
		{"DSH 没待命", store.Session{Tool: "dsh", State: store.StateWaitReply}, false, "DSH 插件未待命"},
		{"Claude 在跑（挂着 wait 也先算忙）", store.Session{Tool: "claude", State: store.StateRunning, Parked: true}, false, "运行中，本轮结束后送达"},
		{"等授权", store.Session{Tool: "claude", State: store.StateWaitApproval}, false, "等待授权"},
		{"提问工具在问", store.Session{Tool: "claude", State: store.StateWaitReply, WaitKind: store.WaitQuestion}, false, "等待回答"},
		{"Claude 没挂 wait", store.Session{Tool: "claude", State: store.StateWaitReply}, false, "未待命"},
		{"已结束", store.Session{Tool: "claude", State: store.StateEnded}, false, "已结束"},
		{"失联", store.Session{Tool: "codex", State: store.StateLost, Parked: true}, false, "失联"},
		{"被接任卸任", store.Session{Tool: "claude", State: store.StateParked, Parked: true, RetiredAt: &retired}, false, "接任"},
	}
	for _, c := range cases {
		ok, why := wakeAbilityAt(c.x, now)
		if ok != c.now || !strings.Contains(why, c.why) {
			t.Errorf("%s：wake = %v「%s」，应为 %v 且含「%s」", c.name, ok, why, c.now, c.why)
		}
	}
}

// 在线会话列表：本项目没结束的会话，带身份（无身份写明）、工具、状态、手上的需求、能否叫醒；按身份过滤；跨项目；带已结束。
func TestRoster(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()
	d, err := st.CreateDevice(ctx, "mac", "h1")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDeviceOnline(ctx, d.ID, true, &protocol.Hello{Hostname: "mac-host.local", Platform: "darwin/arm64", Version: "0.5.3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO projects(id, name, remote, created_at) VALUES('p1', 'kite', 'github.com/o/kite', ''), ('p2', 'other', 'github.com/o/other', '')`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	until := now.Add(20 * time.Minute).Format(time.RFC3339Nano)
	add := func(key, tool, client, launcher, project, role, state string, parked bool, parkedUntil string, ago time.Duration) {
		t.Helper()
		at := now.Add(-ago).Format(time.RFC3339Nano)
		if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, launcher, role, title, state, parked, parked_until, started_at, last_active_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, key, tool, key, d.ID, project, client, launcher, role, "会话 "+key, state, parked, parkedUntil, at, at); err != nil {
			t.Fatal(err)
		}
	}
	add("claude:pm", "claude", "cli", "", "p1", "pm", store.StateParked, true, "", time.Minute)
	add("claude:dev", "claude", "cli", "claude-x", "p1", "dev", store.StateRunning, false, "", 2*time.Minute)
	add("codex:adv", "codex", "cli", "", "p1", "advisor", store.StateParked, true, until, 3*time.Minute)
	add("codex:app", "codex", "app-server", "", "p1", "", store.StateWaitReply, false, "", 4*time.Minute)
	add("dsh:x", "dsh", "web", "", "p1", "", store.StateParked, true, "", 5*time.Minute)
	add("claude:old", "claude", "cli", "", "p1", "", store.StateEnded, false, "", time.Hour)
	add("claude:far", "claude", "cli", "", "p2", "", store.StateWaitReply, false, "", time.Minute)
	r, err := st.CreateRequirement(ctx, store.Requirement{ProjectID: "p1", Title: "会话通信", Status: store.ReqInProgress, Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.LinkSession(ctx, r.ID, "claude:dev"); err != nil {
		t.Fatal(err)
	}

	out, err := h.roster(ctx, "claude:pm", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]RosterEntry{}
	for _, e := range out.Body.Sessions {
		got[e.Key] = e
	}
	if len(got) != 5 || out.Body.ProjectName != "kite" {
		t.Fatalf("本项目没结束的会话应有 5 个：%+v", out.Body.Sessions)
	}
	if first := out.Body.Sessions[0].Status; first != store.AvailStandby {
		t.Fatalf("待命的应排在前：%s", first)
	}
	want := map[string][4]string{ // 身份、工具、状态、能否叫醒
		"claude:pm":  {"主调度", "Claude Code", store.AvailStandby, "true"},
		"claude:dev": {"开发", "claude-x", store.AvailBusy, "false"},
		"codex:adv":  {"顾问", "Codex 终端", store.AvailStandby, "true"},
		"codex:app":  {"无身份", "Codex App", store.AvailOnline, "false"},
		"dsh:x":      {"无身份", "DSH", store.AvailStandby, "true"},
	}
	for k, w := range want {
		e := got[k]
		if e.RoleName != w[0] || e.Harness != w[1] || e.Status != w[2] || (e.WakeNow != (w[3] == "true")) {
			t.Errorf("%s：%+v，应为 %v", k, e, w)
		}
	}
	if !got["claude:pm"].Me || got["claude:dev"].Me {
		t.Error("只有调用者标「你」")
	}
	if o := got["claude:dev"].Open; len(o) != 1 || o[0].Code != r.Code {
		t.Errorf("开发手上应有 %s：%+v", r.Code, o)
	}
	for _, s := range []string{
		"项目「kite」：5 个没结束的会话（待命 3 · 运行中 1 · 空闲 1）",
		"「会话 claude:pm」（主调度）claude:pm（你） · Claude Code · mac (darwin/arm64) · 待命（可立即送达）",
		"「会话 codex:app」（无身份）codex:app · Codex App · mac (darwin/arm64) · 空闲（Codex 无法在后台接收，等用户下次发消息）",
		"手上：" + r.Code + "「会话通信」",
	} {
		if !strings.Contains(out.Body.Text, s) {
			t.Errorf("文字里应有「%s」：\n%s", s, out.Body.Text)
		}
	}
	// 默认文本严守轻量原则：不含 device_id、hostname、ks 版本号
	for _, forbidden := range []string{d.ID, "mac-host.local", "0.5.3"} {
		if strings.Contains(out.Body.Text, forbidden) {
			t.Errorf("默认文本不应包含次要字段「%s」：\n%s", forbidden, out.Body.Text)
		}
	}

	// 按身份过滤：认中文名；none 只看无身份
	out, err = h.roster(ctx, "claude:pm", "顾问", false, false)
	if err != nil || len(out.Body.Sessions) != 1 || out.Body.Sessions[0].Key != "codex:adv" {
		t.Fatalf("按身份过滤：%+v %v", out, err)
	}
	out, err = h.roster(ctx, "claude:pm", "none", false, false)
	if err != nil || len(out.Body.Sessions) != 2 {
		t.Fatalf("只看无身份：%+v %v", out, err)
	}
	if _, err := h.roster(ctx, "claude:pm", "厨师", false, false); err == nil {
		t.Fatal("不认识的身份应报错")
	}
	// 带已结束
	out, err = h.roster(ctx, "claude:pm", "", false, true)
	if err != nil || len(out.Body.Sessions) != 6 || out.Body.Sessions[5].Key != "claude:old" || !strings.Contains(out.Body.Text, "会话已结束") {
		t.Fatalf("带已结束：%+v %v", out, err)
	}
	// 跨项目：认不出会话也能看
	out, err = h.roster(ctx, "", "", true, false)
	if err != nil || len(out.Body.Sessions) != 6 || !strings.Contains(out.Body.Text, "项目 other") {
		t.Fatalf("跨项目：%+v %v", out, err)
	}
	// 不跨项目时必须认得出会话
	if _, err := h.roster(ctx, "", "", false, false); err == nil {
		t.Fatal("认不出会话、又不跨项目应报错")
	}
}

// R-430：名册结构化字段补齐、跨设备（macOS/Windows 在线/离线）、多 Harness 与多模型、上下文占比、分支/cwd、
// 锁定在线、子任务与待送达负载、退场会话默认过滤与 --all 可见、空值省略与精简文本不含次要长字段。
func TestRosterDispatchFieldsAndRetiredFilter(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	devMac, err := st.CreateDevice(ctx, "nexus-mini", "h-mac")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDeviceOnline(ctx, devMac.ID, true, &protocol.Hello{Hostname: "MacMini-SecretHost", Platform: "darwin/arm64", Version: "0.5.3"}); err != nil {
		t.Fatal(err)
	}
	devWin, err := st.CreateDevice(ctx, "nexus-win", "h-win")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDeviceOnline(ctx, devWin.ID, false, &protocol.Hello{Hostname: "WIN-DESKTOP-999", Platform: "windows/amd64", Version: "0.5.2"}); err != nil {
		t.Fatal(err)
	}
	devBare, err := st.CreateDevice(ctx, "bare-box", "h-bare")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDeviceOnline(ctx, devBare.ID, true, &protocol.Hello{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO projects(id, name, remote, created_at) VALUES('p1', 'kitestring', 'github.com/o/ks', '')`); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	ts := func(tm time.Time) string { return tm.UTC().Format(time.RFC3339Nano) }
	keepFuture := now.Add(2 * time.Hour)
	keepPast := now.Add(-10 * time.Minute)
	tasksJSON := `[{"id":"ag1","kind":"agent","label":"探索代码","started_at":"` + ts(now.Add(-2*time.Minute)) + `"},{"id":"ag2","kind":"agent","label":"跑单测","started_at":"` + ts(now.Add(-1*time.Minute)) + `"},{"id":"sh1","kind":"shell","label":"go test","started_at":"` + ts(now) + `"}]`

	// 1. macOS 在线主调度（Antigravity 终端 + 模型 + 上下文 + 分支 + 锁定在线 + 2 个活跃子任务）
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, model, cwd, branch, role, name, note, title, state, parked, context_tokens, context_max, tasks, keep_online_until, started_at, last_active_at)
		VALUES('agy:pm', 'agy', 'pm', ?, 'p1', 'cli', 'gemini-4-neon-high', '/Users/miose/Projects/kitestring-secret-cwd', 'feat/r430', 'pm', '纸鸢主调度', '负责排期', '调度 R-430', 'parked', 1, 118000, 1000000, ?, ?, ?, ?)`,
		devMac.ID, tasksJSON, ts(keepFuture), ts(now.Add(-10*time.Minute)), ts(now)); err != nil {
		t.Fatal(err)
	}
	// 2. Windows 离线设备上的轻接入会话（过期锁定不应出现，有待送达非 FYI 消息 2 条 + FYI 1 条）
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, model, cwd, branch, role, name, note, title, state, parked, context_tokens, context_max, subagents, keep_online_until, started_at, last_active_at)
		VALUES('claude:win', 'claude', 'win', ?, 'p1', 'cli', 'claude-opus-5-5', 'D:\work\win-secret-dir', 'feat/win-gpu', 'lite', '开发辅助-2', 'Windows 构建', '排查构建', 'running', 0, 45000, 200000, 0, ?, ?, ?)`,
		devWin.ID, ts(keepPast), ts(now.Add(-9*time.Minute)), ts(now.Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	// 3. 空值极简会话（无模型、无平台、无上下文、无分支、无需求，验证空值优雅省略）
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, role, name, state, started_at, last_active_at)
		VALUES('codex:bare', 'codex', 'bare', ?, 'p1', 'cli', '', 'bare-codex', 'waiting_reply', ?, ?)`,
		devBare.ID, ts(now.Add(-8*time.Minute)), ts(now.Add(-2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	// 4. 已交班退场会话（未结束但 retired_at != ''）：默认过滤，--all 可见
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, model, role, name, state, retired_at, started_at, last_active_at)
		VALUES('claude:retired', 'claude', 'retired', ?, 'p1', 'cli', 'claude-sonnet-4', '', '上一任主调度', 'waiting_reply', ?, ?, ?)`,
		devMac.ID, ts(now.Add(-3*time.Minute)), ts(now.Add(-30*time.Minute)), ts(now.Add(-3*time.Minute))); err != nil {
		t.Fatal(err)
	}

	// 待送达团队消息：2 条非 FYI（应计入 waiting_messages=2），1 条 FYI 与 1 条已送达（不应计入）
	for _, d := range []store.Decision{
		{Kind: store.KindTell, SessionKey: "claude:win", ProjectID: "p1", Question: "团队消息", Answer: "任务1", AssignedBy: "agy:pm"},
		{Kind: store.KindTell, SessionKey: "claude:win", ProjectID: "p1", Question: "团队消息", Answer: "任务2", AssignedBy: "agy:pm"},
		{Kind: store.KindTell, SessionKey: "claude:win", ProjectID: "p1", Question: quietTellQ, Answer: "仅告知", AssignedBy: "agy:pm", FYI: true},
	} {
		if _, err := st.CreateDecision(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	deliv, err := st.CreateDecision(ctx, store.Decision{Kind: store.KindTell, SessionKey: "claude:win", ProjectID: "p1", Question: "团队消息", Answer: "已读", AssignedBy: "agy:pm"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkDelivered(ctx, deliv.ID, "claude:win", "t1", now); err != nil {
		t.Fatal(err)
	}

	out, err := h.roster(ctx, "agy:pm", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Body.Sessions) != 3 {
		t.Fatalf("默认列表应过滤已交班退场会话，共 3 个，实际 %d：%+v", len(out.Body.Sessions), out.Body.Sessions)
	}
	byKey := map[string]RosterEntry{}
	for _, e := range out.Body.Sessions {
		byKey[e.Key] = e
	}
	if _, exists := byKey["claude:retired"]; exists {
		t.Fatal("已交班退场会话不应出现在默认活跃列表")
	}

	pm := byKey["agy:pm"]
	if pm.Harness != "Antigravity 终端" || pm.Model != "gemini-4-neon-high" ||
		pm.DeviceID != devMac.ID || pm.Device != "nexus-mini" || pm.DeviceHostname != "MacMini-SecretHost" ||
		pm.Platform != "darwin/arm64" || pm.DeviceVersion != "0.5.3" || !pm.DeviceOnline ||
		pm.ContextTokens != 118000 || pm.ContextMax != 1000000 ||
		pm.Branch != "feat/r430" || pm.Cwd != "/Users/miose/Projects/kitestring-secret-cwd" ||
		pm.ActiveSubagents != 2 || pm.WaitingMessages != 0 || pm.KeepOnlineUntil == nil {
		t.Fatalf("agy:pm 结构化字段不对：%+v", pm)
	}

	win := byKey["claude:win"]
	if win.Harness != "Claude Code" || win.Model != "claude-opus-5-5" ||
		win.DeviceID != devWin.ID || win.Device != "nexus-win" || win.DeviceHostname != "WIN-DESKTOP-999" ||
		win.Platform != "windows/amd64" || win.DeviceVersion != "0.5.2" || win.DeviceOnline ||
		win.ContextTokens != 45000 || win.ContextMax != 200000 ||
		win.Branch != "feat/win-gpu" || win.Cwd != `D:\work\win-secret-dir` ||
		win.ActiveSubagents != 0 || win.WaitingMessages != 2 || win.KeepOnlineUntil != nil {
		t.Fatalf("claude:win 结构化字段不对：%+v", win)
	}

	bare := byKey["codex:bare"]
	if bare.Model != "" || bare.Platform != "" || bare.Branch != "" || bare.ContextTokens != 0 || bare.KeepOnlineUntil != nil {
		t.Fatalf("codex:bare 空字段应保持为空：%+v", bare)
	}

	// 精简默认文本断言：包含核心分发信息，严禁包含 device_id / hostname / cwd / ks 版本号
	wantText := []string{
		"「纸鸢主调度」（主调度 · 负责排期）agy:pm（你） · Antigravity 终端 · gemini-4-neon-high · nexus-mini (darwin/arm64) · 118k/1M · 分支 feat/r430 · 锁定至 " + keepFuture.Local().Format("15:04") + " · 子任务 2 · 待命（可立即送达）",
		"「开发辅助-2」（轻接入 · Windows 构建）claude:win · Claude Code · claude-opus-5-5 · nexus-win (windows/amd64 · 设备离线) · 45k/200k · 分支 feat/win-gpu · 待送达 2 · 运行中（本轮结束后送达）",
		"「bare-codex」（无身份）codex:bare · Codex 终端 · bare-box · 空闲（Codex 无法在后台接收，等用户下次发消息）",
	}
	for _, w := range wantText {
		if !strings.Contains(out.Body.Text, w) {
			t.Errorf("默认文本缺少「%s」：\n%s", w, out.Body.Text)
		}
	}
	for _, forbidden := range []string{
		devMac.ID, devWin.ID, "MacMini-SecretHost", "WIN-DESKTOP-999",
		"kitestring-secret-cwd", "win-secret-dir", "0.5.3", "0.5.2", "claude:retired", "手上没有需求",
	} {
		if strings.Contains(out.Body.Text, forbidden) {
			t.Errorf("默认文本不应泄露次要字段或已退场会话「%s」：\n%s", forbidden, out.Body.Text)
		}
	}

	// --all（withEnded=true）应列出已交班退场会话
	allOut, err := h.roster(ctx, "agy:pm", "", false, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(allOut.Body.Sessions) != 4 || !strings.Contains(allOut.Body.Text, "claude:retired") || !strings.Contains(allOut.Body.Text, "接任") {
		t.Fatalf("--all 应列出已交班退场会话：count=%d\n%s", len(allOut.Body.Sessions), allOut.Body.Text)
	}

	// Hub 内存态连接覆盖 DB 离线标志：设备连上 WS 后 device_online 立即为 true
	h.mu.Lock()
	h.conns[devWin.ID] = &deviceConn{dev: devWin}
	h.mu.Unlock()
	outOnline, err := h.roster(ctx, "agy:pm", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range outOnline.Body.Sessions {
		if e.Key == "claude:win" && !e.DeviceOnline {
			t.Fatalf("内存态存在连接时 device_online 应为 true：%+v", e)
		}
	}
}

// R-430：/api/agent/team（Worker）补齐全部 15 个分发结构化字段并过滤已退场开发。
func TestTeamWorkersFields(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	devMac, err := st.CreateDevice(ctx, "nexus-mini", "h-mac")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetDeviceOnline(ctx, devMac.ID, true, &protocol.Hello{Hostname: "mini.local", Platform: "darwin/arm64", Version: "0.5.3"})
	devWin, err := st.CreateDevice(ctx, "nexus-win", "h-win")
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetDeviceOnline(ctx, devWin.ID, false, &protocol.Hello{Hostname: "win-pc", Platform: "windows/amd64", Version: "0.5.2"})
	if _, err := st.DB().Exec(`INSERT INTO projects(id, name, remote, created_at) VALUES('p1', 'kite', 'github.com/o/kite', '')`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ts := func(tm time.Time) string { return tm.UTC().Format(time.RFC3339Nano) }
	keep := now.Add(time.Hour)
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, model, cwd, branch, role, name, note, state, parked, context_tokens, context_max, started_at, last_active_at)
		VALUES('agy:pm', 'agy', 'pm', ?, 'p1', 'cli', 'gemini-4-neon-high', '/repo/kite', 'main', 'pm', '主调度', '总控', 'parked', 1, 90000, 1000000, ?, ?)`,
		devMac.ID, ts(now), ts(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, launcher, model, cwd, branch, role, name, note, state, parked, context_tokens, context_max, subagents, keep_online_until, started_at, last_active_at)
		VALUES('claude:dev1', 'claude', 'dev1', ?, 'p1', 'cli', 'claude-x', 'claude-opus-5-5', 'D:\repo\kite', 'feat/x', 'dev', '开发一号', '写后端', 'parked', 1, 120000, 1000000, 3, ?, ?, ?)`,
		devWin.ID, ts(keep), ts(now), ts(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, role, name, state, retired_at, started_at, last_active_at)
		VALUES('claude:dev-ret', 'claude', 'dev-ret', ?, 'p1', 'cli', 'dev', '退场开发', 'parked', ?, ?, ?)`,
		devMac.ID, ts(now), ts(now), ts(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDecision(ctx, store.Decision{Kind: store.KindTell, SessionKey: "claude:dev1", ProjectID: "p1", Question: "团队消息", Answer: "待办", AssignedBy: "agy:pm"}); err != nil {
		t.Fatal(err)
	}

	_, pm, devs, err := h.team(ctx, "agy:pm")
	if err != nil {
		t.Fatal(err)
	}
	if pm == nil || pm.Harness != "Antigravity 终端" || pm.Model != "gemini-4-neon-high" || pm.Platform != "darwin/arm64" || !pm.DeviceOnline || pm.DeviceHostname != "mini.local" || pm.DeviceVersion != "0.5.3" {
		t.Fatalf("PM Worker 字段不对：%+v", pm)
	}
	if len(devs) != 1 {
		t.Fatalf("应过滤已退场开发，剩余 1 个 Dev，实际 %d：%+v", len(devs), devs)
	}
	w := devs[0]
	if w.Key != "claude:dev1" || w.Name != "开发一号" || w.Note != "写后端" ||
		w.Harness != "claude-x" || w.Model != "claude-opus-5-5" ||
		w.DeviceID != devWin.ID || w.Device != "nexus-win" || w.DeviceHostname != "win-pc" ||
		w.Platform != "windows/amd64" || w.DeviceVersion != "0.5.2" || w.DeviceOnline ||
		w.ContextTokens != 120000 || w.ContextMax != 1000000 ||
		w.Branch != "feat/x" || w.Cwd != `D:\repo\kite` ||
		w.ActiveSubagents != 3 || w.WaitingMessages != 1 || w.KeepOnlineUntil == nil {
		t.Fatalf("Dev Worker 字段不对：%+v", w)
	}
}
