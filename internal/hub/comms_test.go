package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

func TestCommsText(t *testing.T) {
	label, text := sysText(store.Decision{Answer: "你关联的需求有变化（status · 用户改需求状态）：用户把 R-267「泳道子任务行显示实际用的模型名（如 Opus 5.5），名字里不再带「· 最强模…」从待验收改为已完成。 只是告诉你，不是派给你的活；需要时自己看，不必回复。"})
	if label != "需求状态变更" {
		t.Fatalf("label = %q", label)
	}
	if got := shrinkReqs(keyParen.ReplaceAllString(text, "")); got != "用户把 R-267 从待验收改为已完成。" {
		t.Fatalf("text = %q", got)
	}

	_, text = sysText(store.Decision{Answer: "你订阅的事件（review · 交验收）：R-204「进程已经退出的会话不再显示「运行中」：工作台按进程是否还在判断会话状态」已交验收（claude:19189640-d44a-4b7f-a4cf-d0d47bdb18b4）：重启 daemon 后，已退出进程的会话也会被结束；达标 4/5。等用户验收，不必回复；需要细节用 req_get。"})
	if got := shrinkReqs(keyParen.ReplaceAllString(text, "")); got != "R-204 已交验收：重启 daemon 后，已退出进程的会话也会被结束；达标 4/5。" {
		t.Fatalf("text = %q", got)
	}

	label, text = sysText(store.Decision{Question: watchTellQ, Answer: "你订阅的需求有变动（只告知）：R-12「标题」状态从进行中改为待验收（主调度）。细节见 ks req get R-12；不想再收：ks req unwatch R-12。"})
	if label != "订阅提醒" || shrinkReqs(text) != "R-12 状态从进行中改为待验收（主调度）。" {
		t.Fatalf("watch = %q %q", label, shrinkReqs(text))
	}

	// R-277 之后的写法：结尾「只是告知」、指派的需求、提出决策、项目设置变更拆分照常
	for _, c := range []struct{ in, label, text string }{
		{"你关联的需求有变化（status · 用户改需求状态）：用户把 R-12「标题」从待验收改为已完成。 只是告知，不是指派；需要时自己查看，不必回复。", "需求状态变更", "用户把 R-12 从待验收改为已完成。"},
		{"这条需求是你指派的（review · 交验收）：R-12「标题」已提交验收（claude:19189640-d44a）：做完了；达标 4 / 5。等用户验收，不必回复；需要细节用 req_get。 只是告知，不是指派；不必回复。", "待验收", "R-12 已提交验收：做完了；达标 4 / 5。"},
		{"你订阅的事件（decision · 有人提决策）：主调度「x」提出了决策 D-3「要不要拆」，等待用户答复。 只是告知，不是指派；需要时自己查看，不必回复。", "新决策", "主调度「x」提出了决策 D-3「要不要拆」，等待用户答复。"},
		{"你订阅的事件（settings · 用户改项目设置）：用户把项目 纸鸢 的「单次等待上限」从 30 分钟改为 55 分钟。之后 ks wait 每次最多等这么久。 只是告知，不是指派；需要时自己查看，不必回复。", "项目设置变更", "用户把项目 纸鸢 的「单次等待上限」从 30 分钟改为 55 分钟。之后 ks wait 每次最多等这么久。"},
		// 身份变动通知（R-319）：类别是上线 / 下线，结尾写给会话的指引不显示
		{presenceText(presenceUp, "「新会话」（claude:19189640-d44a） 接任主调度，已上线。"), "上线", "「新会话」 接任主调度，已上线。"},
		{presenceText(presenceDown, "主调度「旧会话」（claude:19189640-d44a） 的会话已结束。"), "下线", "主调度「旧会话」 的会话已结束。"},
	} {
		label, text := sysText(store.Decision{Answer: c.in})
		if got := shrinkReqs(keyParen.ReplaceAllString(text, "")); label != c.label || got != c.text {
			t.Errorf("sysText(%q) = %q %q", c.in, label, got)
		}
	}

	// 会话发的：去掉发送方前缀和开头的需求标题
	body := sentText("PM 「设计通讯」（claude:a） 留言：R-249「纸鸢做跨 harness 的会话通信：查在线会话、…」已合并，开始做通讯页", "claude:a")
	if got := stripReq(body, "R-249"); got != "已合并，开始做通讯页" {
		t.Fatalf("stripReq = %q", got)
	}
}

// D-1171：会话详情里送进来的消息显示成「类别 + 一句话」，不露会话键、事件代号和写给会话的操作提示。
func TestInboxText(t *testing.T) {
	cases := []struct {
		name        string
		a           store.Act
		label, text string
	}{
		{"订阅事件", store.Act{Via: store.KindTell, Req: "R-274", Text: "你订阅的事件（review · 交验收）：R-274「界面文案规范定稿」已交验收（claude:06f4e9db-0825-4b52-aae0-9d37430e68f6）：文案规范已定稿；达标 5/5。等用户验收，不必回复；需要细节用 req_get。"},
			"待验收", "已交验收：文案规范已定稿；达标 5/5。"},
		{"订阅需求", store.Act{Via: store.KindTell, Req: "R-273", Text: "你订阅的需求有变动（只告知）：R-273「会话详情页重新设计」状态从待开始改为进行中（主调度 「方案待批」（claude:06f4e9db-0825-4b52-aae0-9d37430e68f6））。细节见 ks req get R-273；不想再收：ks req unwatch R-273。"},
			"订阅提醒", "状态从待开始改为进行中（主调度 「方案待批」）。"},
		{"会话发的", store.Act{Via: store.KindTell, Peer: "部署", PeerRole: "pm", Req: "R-273", Text: "PM 「会话详情页开发中」（claude:06f4e9db-0825-4b52-aae0-9d37430e68f6） 的子任务「实现 R-273」（abd1a8825cdca7608） 留言：R-273「会话详情页重新设计」R-273 两个取舍，我先按倾向做。有异议回复。"},
			"", "R-273 两个取舍，我先按倾向做。"},
		{"答复原样", store.Act{Via: store.KindDecision, Text: "批准"}, "", "批准"},
	}
	for _, c := range cases {
		label, text := inboxText(c.a)
		if label != c.label || text != c.text {
			t.Errorf("%s：得到 %q %q，应为 %q %q", c.name, label, text, c.label, c.text)
		}
		if strings.Contains(text, "claude:") || strings.Contains(text, "review ·") {
			t.Errorf("%s：还露着内部代号：%q", c.name, text)
		}
	}
}

// R-288、R-478：导航上的数字按项目分开，点数字进条数最多的项目；只数用户能处理的卡住消息，
// 发给已结束会话的、待命的、不是常驻身份的、刚发不久的、系统通知、只告知的都不算。
func TestCommsPendingByProject(t *testing.T) {
	e := newShareEnv(t)
	d, err := e.st.CreateDevice(e.ctx, "mac2", "h2")
	if err != nil {
		t.Fatal(err)
	}
	pa, err := e.st.ResolveProject(e.ctx, d.ID, "/repo/alpha", nil)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := e.st.ResolveProject(e.ctx, d.ID, "/repo/beta", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, x := range [][4]string{{"claude:a1", pa, "wait_reply", "pm"}, {"claude:b1", pb, "wait_reply", "dev"}, {"claude:b2", pb, "ended", "pm"}, {"claude:b3", pb, "parked", "pm"}, {"claude:b4", pb, "wait_reply", ""}} {
		if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, state, role, cwd, started_at, last_active_at) VALUES(?, 'claude', ?, ?, ?, ?, ?, '/repo', ?, ?)`, x[0], x[0], d.ID, x[1], x[2], x[3], now, now); err != nil {
			t.Fatal(err)
		}
	}
	tell := func(to, pid string) {
		if _, err := e.st.CreateDecision(e.ctx, store.Decision{Kind: store.KindTell, SessionKey: to, ProjectID: pid, Question: "q", Answer: "hi", AssignedBy: e.pm}); err != nil {
			t.Fatal(err)
		}
	}
	tell("claude:a1", pa)
	tell("claude:b1", pb)
	tell("claude:b1", pb)
	tell("claude:b2", pb) // 收件会话已结束：无法送达，不算
	tell("claude:b3", pb) // 待命：下一次就会收到，不算
	tell("claude:b4", pb) // 没有身份的会话：不算
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`UPDATE decisions SET created_at = ? WHERE kind = ?`, old, store.KindTell); err != nil {
		t.Fatal(err)
	}
	tell("claude:a1", pa) // 刚发不久：排队等对方接收，不算
	if _, err := e.st.CreateDecision(e.ctx, store.Decision{Kind: store.KindTell, SessionKey: "claude:b1", ProjectID: pb, Question: "q", Answer: "你关联的需求有变化（status · x）：y", FYI: true}); err != nil {
		t.Fatal(err) // 纸鸢自动发的系统通知：不算
	}
	// R-294：只告知、按设计攒着的不算进导航黄标
	if _, err := e.st.CreateDecision(e.ctx, store.Decision{Kind: store.KindTell, SessionKey: "claude:a1", ProjectID: pa, Question: "q", Answer: "fyi", AssignedBy: e.pm, FYI: true}); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Count    int
		Projects []commsPendingProj
	}
	e.do(e.owner, "GET", "/api/comms/pending", nil, &out, 200)
	if out.Count != 3 || len(out.Projects) != 2 {
		t.Fatalf("count=%d projects=%+v", out.Count, out.Projects)
	}
	if out.Projects[0].ProjectID != pb || out.Projects[0].Count != 2 || out.Projects[0].Name != "beta" || out.Projects[1].Count != 1 {
		t.Fatalf("按项目分开不对：%+v", out.Projects)
	}

	// 「不用送了」：关闭这一行后不再算，已关闭的不能重复标
	var code string
	if err := e.st.DB().QueryRow(`SELECT 'M-' || seq FROM decisions WHERE session_key = 'claude:a1' AND kind = ? AND created_at < ?`, store.KindTell, time.Now().Add(-30*time.Minute).UTC().Format(time.RFC3339Nano)).Scan(&code); err != nil {
		t.Fatal(err)
	}
	e.do(e.owner, "POST", "/api/comms/deliveries/"+code+"/dismiss", nil, nil, 200)
	e.do(e.owner, "POST", "/api/comms/deliveries/"+code+"/dismiss", nil, nil, 409)
	e.do(e.owner, "GET", "/api/comms/pending", nil, &out, 200)
	if out.Count != 2 || len(out.Projects) != 1 {
		t.Fatalf("标不用送了之后 count=%d projects=%+v", out.Count, out.Projects)
	}
}

// R-424：项目列表补齐最近团队消息时间与最近活跃会话时间，last_active_at 优先取两者最新值、兜底项目更新时间。
func TestProjectsActivityTimestamps(t *testing.T) {
	e := newShareEnv(t)
	d, err := e.st.CreateDevice(e.ctx, "mac-act", "h-act")
	if err != nil {
		t.Fatal(err)
	}
	pMsg, err := e.st.ResolveProject(e.ctx, d.ID, "/repo/proj-msg", nil)
	if err != nil {
		t.Fatal(err)
	}
	pSess, err := e.st.ResolveProject(e.ctx, d.ID, "/repo/proj-sess", nil)
	if err != nil {
		t.Fatal(err)
	}
	pFallback, err := e.st.ResolveProject(e.ctx, d.ID, "/repo/proj-fallback", nil)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tsStr := func(tm time.Time) string { return tm.UTC().Format(time.RFC3339Nano) }
	// 统一设置项目创建时间方便断言兜底逻辑
	for pid, created := range map[string]time.Time{
		pMsg:      base.Add(-3 * time.Hour),
		pSess:     base.Add(-2 * time.Hour),
		pFallback: base.Add(-1 * time.Hour),
	} {
		if _, err := e.st.DB().Exec(`UPDATE projects SET created_at = ? WHERE id = ?`, tsStr(created), pid); err != nil {
			t.Fatal(err)
		}
	}
	// pSess 有较新非后台会话（base + 20m）；pMsg 有较老会话（base + 5m）但有更新的团队消息（base + 40m）
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, state, cwd, started_at, last_active_at) VALUES(?, 'agy', 's1', ?, ?, 'parked', '/repo', ?, ?)`,
		"agy:s1", d.ID, pSess, tsStr(base), tsStr(base.Add(20*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, state, cwd, started_at, last_active_at) VALUES(?, 'claude', 's2', ?, ?, 'parked', '/repo', ?, ?)`,
		"claude:s2", d.ID, pMsg, tsStr(base), tsStr(base.Add(5*time.Minute))); err != nil {
		t.Fatal(err)
	}
	// pFallback 只有后台任务会话（background = 1），不应计入活跃会话时间
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, state, cwd, started_at, last_active_at, background) VALUES(?, 'codex', 'bg1', ?, ?, 'running', '/repo', ?, ?, 1)`,
		"codex:bg1", d.ID, pFallback, tsStr(base), tsStr(base.Add(90*time.Minute))); err != nil {
		t.Fatal(err)
	}
	tell, err := e.st.CreateDecision(e.ctx, store.Decision{Kind: store.KindTell, SessionKey: "claude:s2", ProjectID: pMsg, Question: "q", Answer: "hello", AssignedBy: "claude:s2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE decisions SET created_at = ? WHERE id = ?`, tsStr(base.Add(40*time.Minute)), tell.ID); err != nil {
		t.Fatal(err)
	}

	var out struct {
		Projects []store.Project `json:"projects"`
	}
	e.do(e.owner, "GET", "/api/projects", nil, &out, 200)
	byID := map[string]store.Project{}
	for _, p := range out.Projects {
		byID[p.ID] = p
	}
	pm, ps, pf := byID[pMsg], byID[pSess], byID[pFallback]
	if pm.LastMessageAt == nil || !pm.LastMessageAt.Equal(base.Add(40*time.Minute)) {
		t.Fatalf("proj-msg last_message_at = %v", pm.LastMessageAt)
	}
	if pm.LastActiveAt == nil || !pm.LastActiveAt.Equal(base.Add(40*time.Minute)) {
		t.Fatalf("proj-msg last_active_at = %v", pm.LastActiveAt)
	}
	if ps.LastSessionAt == nil || !ps.LastSessionAt.Equal(base.Add(20*time.Minute)) || ps.LastActiveAt == nil || !ps.LastActiveAt.Equal(base.Add(20*time.Minute)) {
		t.Fatalf("proj-sess activity = sess:%v active:%v", ps.LastSessionAt, ps.LastActiveAt)
	}
	if pf.LastSessionAt != nil || pf.LastMessageAt != nil || pf.LastActiveAt == nil || !pf.LastActiveAt.Equal(base.Add(-1*time.Hour)) {
		t.Fatalf("proj-fallback activity = msg:%v sess:%v active:%v", pf.LastMessageAt, pf.LastSessionAt, pf.LastActiveAt)
	}
	// 按 last_active_at 降序：proj-msg (base+40m) > proj-sess (base+20m) > proj-fallback (base-1h)
	if !(pm.LastActiveAt.After(*ps.LastActiveAt) && ps.LastActiveAt.After(*pf.LastActiveAt)) {
		t.Fatalf("活跃时间排序不对：msg=%v sess=%v fb=%v", pm.LastActiveAt, ps.LastActiveAt, pf.LastActiveAt)
	}
}

// R-424：会话标签工具代号补齐（含已结束与缺失会话记录的前缀解析）及单条消息详情 / 回复链接口。
func TestCommsMessageDetailAndToolFallback(t *testing.T) {
	e := newShareEnv(t)
	d, err := e.st.CreateDevice(e.ctx, "mac-msg", "h-msg")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.ResolveProject(e.ctx, d.ID, "/repo/comms-detail", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tsStr := func(tm time.Time) string { return tm.UTC().Format(time.RFC3339Nano) }
	for _, x := range []struct{ key, tool, state string }{
		{"claude:c1", "claude", "parked"},
		{"agy:a1", "agy", "running"},
		{"dsh:d1", "dsh", "ended"},
	} {
		if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, state, cwd, started_at, last_active_at) VALUES(?, ?, ?, ?, ?, ?, '/repo', ?, ?)`,
			x.key, x.tool, x.key, d.ID, pid, x.state, tsStr(now), tsStr(now)); err != nil {
			t.Fatal(err)
		}
	}
	// 1. 根消息（很早之前，超出 1 小时时间窗）：来自已不在 sessions 表的 codex:gone，发给 agy:a1
	root, err := e.st.CreateDecision(e.ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "agy:a1", ProjectID: pid,
		Question: "团队消息", Answer: "无身份（codex:gone） 留言：最初讨论的问题", AssignedBy: "codex:gone",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE decisions SET created_at = ? WHERE id = ?`, tsStr(now.Add(-72*time.Hour)), root.ID); err != nil {
		t.Fatal(err)
	}
	// 2. 中间消息：agy:a1 回复 root，发给 dsh:d1（已结束）
	mid, err := e.st.CreateDecision(e.ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "dsh:d1", ProjectID: pid,
		Question: "团队消息", Answer: "开发（agy:a1） 回复 " + root.Code + "：已定位根因", AssignedBy: "agy:a1", ReplyTo: root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 3. 后续回复：claude:c1 回复 mid，发给 agy:a1
	leaf, err := e.st.CreateDecision(e.ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "agy:a1", ProjectID: pid,
		Question: "团队消息", Answer: "主调度（claude:c1） 回复 " + mid.Code + "：确认按方案修", AssignedBy: "claude:c1", ReplyTo: mid.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 4. 广播消息及对广播其中一行的回复
	b1, err := e.st.CreateDecision(e.ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "agy:a1", ProjectID: pid, BroadcastID: "B-cast-1",
		Question: "团队消息", Answer: "主调度（claude:c1） 广播：同步进展", AssignedBy: "claude:c1",
	})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := e.st.CreateDecision(e.ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "dsh:d1", ProjectID: pid, BroadcastID: "B-cast-1",
		Question: "团队消息", Answer: "主调度（claude:c1） 广播：同步进展", AssignedBy: "claude:c1",
	})
	if err != nil {
		t.Fatal(err)
	}
	bReply, err := e.st.CreateDecision(e.ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "claude:c1", ProjectID: pid,
		Question: "团队消息", Answer: "开发（agy:a1） 回复 " + b2.Code + "：收到广播", AssignedBy: "agy:a1", ReplyTo: b2.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	var detail struct {
		Message   CommsMsg   `json:"message"`
		Ancestors []CommsMsg `json:"ancestors"`
		Replies   []CommsMsg `json:"replies"`
	}
	e.do(e.owner, "GET", "/api/comms/messages/"+mid.Code, nil, &detail, 200)
	if !strings.HasPrefix(mid.Code, "M-") || !strings.HasPrefix(root.Code, "M-") || detail.Message.Code != mid.Code || detail.Message.ReplyTo != root.Code {
		t.Fatalf("mid = %+v (root=%s)", detail.Message, root.Code)
	}
	// R-638：旧写法 D-x 查通讯消息详情也兼容，返回规范 M-x 编号
	var legacyDetail struct {
		Message CommsMsg `json:"message"`
	}
	e.do(e.owner, "GET", "/api/comms/messages/D-"+strings.TrimPrefix(mid.Code, "M-"), nil, &legacyDetail, 200)
	if legacyDetail.Message.Code != mid.Code || legacyDetail.Message.ReplyTo != root.Code {
		t.Fatalf("legacy D- lookup = %+v", legacyDetail.Message)
	}
	if detail.Message.From == nil || detail.Message.From.ToolKey != "agy" {
		t.Fatalf("mid from tool_key = %+v", detail.Message.From)
	}
	if len(detail.Message.Recipients) != 1 || detail.Message.Recipients[0].ToolKey != "dsh" {
		t.Fatalf("mid recipient tool_key = %+v", detail.Message.Recipients)
	}
	if len(detail.Ancestors) != 1 || detail.Ancestors[0].Code != root.Code {
		t.Fatalf("ancestors = %+v", detail.Ancestors)
	}
	// 根消息发件方已不在 sessions 表，应由前缀补齐 codex / Codex
	if detail.Ancestors[0].From == nil || detail.Ancestors[0].From.ToolKey != "codex" || detail.Ancestors[0].From.Tool != "Codex" || !detail.Ancestors[0].From.Ended {
		t.Fatalf("missing session tool fallback = %+v", detail.Ancestors[0].From)
	}
	if len(detail.Replies) != 1 || detail.Replies[0].Code != leaf.Code || detail.Replies[0].From.ToolKey != "claude" {
		t.Fatalf("replies = %+v", detail.Replies)
	}

	// 按广播第二行编号查详情：自动合并整次广播，且挂在第二行上的回复也能查到
	var castDetail struct {
		Message   CommsMsg   `json:"message"`
		Ancestors []CommsMsg `json:"ancestors"`
		Replies   []CommsMsg `json:"replies"`
	}
	e.do(e.owner, "GET", "/api/comms/messages/"+b2.Code, nil, &castDetail, 200)
	if !castDetail.Message.Broadcast || castDetail.Message.Code != b1.Code || len(castDetail.Message.Recipients) != 2 {
		t.Fatalf("broadcast merge = %+v", castDetail.Message)
	}
	if len(castDetail.Replies) != 1 || castDetail.Replies[0].Code != bReply.Code {
		t.Fatalf("broadcast replies = %+v", castDetail.Replies)
	}

	// 非团队消息（普通决策）返回 404
	dec, err := e.st.CreateDecision(e.ctx, store.Decision{Kind: store.KindDecision, SessionKey: "claude:c1", ProjectID: pid, Question: "选哪个？"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dec.Code, "D-") {
		t.Fatalf("普通决策编号应仍为 D-：%s", dec.Code)
	}
	e.do(e.owner, "GET", "/api/comms/messages/"+dec.Code, nil, nil, 404)
}

// R-478：stuckFor 只在用户能处理时为真。
func TestStuckFor(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Hour)
	stopped := now.Add(-2 * time.Hour)
	tell := store.Decision{AssignedBy: "claude:x", CreatedAt: old}
	cases := []struct {
		name string
		d    store.Decision
		x    store.Session
		want bool
	}{
		{"主调度空闲没待命超 30 分钟", tell, store.Session{Role: "pm", State: store.StateWaitReply}, true},
		{"开发已停下", tell, store.Session{Role: "dev", State: store.StateWaitReply, StoppedAt: &stopped}, true},
		{"主助理已下线", tell, store.Session{Role: "aide", State: store.StateWaitReply, OfflineAt: &stopped}, true},
		{"才发 10 分钟", store.Decision{AssignedBy: "claude:x", CreatedAt: now.Add(-10 * time.Minute)}, store.Session{Role: "pm", State: store.StateWaitReply}, false},
		{"待命中", tell, store.Session{Role: "pm", State: store.StateParked, Parked: true}, false},
		{"忙着", tell, store.Session{Role: "pm", State: store.StateRunning}, false},
		{"顾问不是常驻身份", tell, store.Session{Role: "advisor", State: store.StateWaitReply}, false},
		{"无身份", tell, store.Session{State: store.StateWaitReply}, false},
		{"系统通知", store.Decision{CreatedAt: old}, store.Session{Role: "pm", State: store.StateWaitReply}, false},
		{"只告知", store.Decision{AssignedBy: "claude:x", CreatedAt: old, FYI: true}, store.Session{Role: "pm", State: store.StateWaitReply}, false},
		{"会话已结束", tell, store.Session{Role: "pm", State: store.StateEnded}, false},
	}
	for _, c := range cases {
		if got := stuckFor(c.d, c.x, true, now); got != c.want {
			t.Errorf("%s：得到 %v，应为 %v", c.name, got, c.want)
		}
	}
}
