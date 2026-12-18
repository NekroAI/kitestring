package hub

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func drainDeviceEnvs(ch chan protocol.Envelope, typ string) []protocol.Envelope {
	var out []protocol.Envelope
	for {
		select {
		case env := <-ch:
			if typ == "" || env.Type == typ {
				out = append(out, env)
			}
		default:
			return out
		}
	}
}

// 回归原问题 #1：Codex 一轮 Stop 后，残留 ks wait / KsWaitEnd 绝不能把状态切回 running；
// 同时保留运行中正常前台 ks wait 的挂起与恢复行为。
func TestState_CodexPostStopWaitDoesNotFakeWakeup(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 11, 20, 0, 0, time.UTC)
	ev := func(sec int, name string) protocol.Event {
		return protocol.Event{Tool: protocol.ToolCodex, SessionID: "01a28738-1636-7892-ac81-e8e40814c937", Name: name, Time: t0.Add(time.Duration(sec) * time.Second)}
	}

	// 1. 正常前台等待（一轮进行中）仍能挂起并恢复运行中。
	s := applyEvent(nil, "dev", "", ev(0, "SessionStart"))
	s = applyEvent(&s, "dev", "", ev(1, "UserPromptSubmit"))
	waitEv := ev(2, protocol.EventWait)
	until := t0.Add(time.Hour)
	waitEv.Until = &until
	s = applyEvent(&s, "dev", "", waitEv)
	if s.State != store.StateParked || !s.Parked {
		t.Fatalf("running Codex foreground ks wait should park: state=%s parked=%v", s.State, s.Parked)
	}
	endEv := ev(5, protocol.EventWaitEnd)
	endEv.Reason = "delivered"
	s = applyEvent(&s, "dev", "", endEv)
	if s.State != store.StateRunning || s.Parked {
		t.Fatalf("foreground ks wait delivered should resume running: state=%s parked=%v", s.State, s.Parked)
	}

	// 2. Stop 清除 Parked，且 Stop 后迟到的 KsWait / KsWaitEnd 不得假切 running！
	s = applyEvent(&s, "dev", "", waitEv)
	s = applyEvent(&s, "dev", "", ev(10, "Stop"))
	if s.State != store.StateWaitReply || s.Parked || s.ParkedUntil != nil {
		t.Fatalf("Codex Stop must clear Parked: state=%s parked=%v until=%v", s.State, s.Parked, s.ParkedUntil)
	}
	// Stop 后残余 KsWait（僵尸等待）被忽略
	lateWait := ev(12, protocol.EventWait)
	lateWait.Until = &until
	s = applyEvent(&s, "dev", "", lateWait)
	if s.State != store.StateWaitReply || s.Parked {
		t.Fatalf("post-Stop KsWait must not park Codex: state=%s parked=%v", s.State, s.Parked)
	}
	// Stop 后残余 KsWaitEnd(delivered) 绝不切回 running！
	lateEnd := ev(15, protocol.EventWaitEnd)
	lateEnd.Reason = "delivered"
	s = applyEvent(&s, "dev", "", lateEnd)
	if s.State != store.StateWaitReply {
		t.Fatalf("post-Stop KsWaitEnd must NOT flip Codex to running: got %s", s.State)
	}
	// 合格 Rex Codex 在 idle 状态下同样绝不被 KsWaitEnd 误切 running。
	s.State = store.StateIdle
	s = applyEvent(&s, "dev", "", lateEnd)
	if s.State != store.StateIdle {
		t.Fatalf("idle Codex KsWaitEnd must NOT flip to running: got %s", s.State)
	}

	// 3. Claude 后台 ks wait 兼容保留：Stop 后仍保留 Parked 并在 delivered 时恢复 running。
	cEv := func(sec int, name string) protocol.Event {
		return protocol.Event{Tool: protocol.ToolClaude, SessionID: "claude-1", Name: name, Time: t0.Add(time.Duration(sec) * time.Second)}
	}
	cs := applyEvent(nil, "dev", "", cEv(0, "SessionStart"))
	cs = applyEvent(&cs, "dev", "", cEv(1, "UserPromptSubmit"))
	cw := cEv(2, protocol.EventWait)
	cw.Until = &until
	cs = applyEvent(&cs, "dev", "", cw)
	cs = applyEvent(&cs, "dev", "", cEv(3, "Stop"))
	if cs.State != store.StateParked || !cs.Parked {
		t.Fatalf("Claude background ks wait should remain parked after Stop: state=%s parked=%v", cs.State, cs.Parked)
	}
	ce := cEv(5, protocol.EventWaitEnd)
	ce.Reason = "delivered"
	cs = applyEvent(&cs, "dev", "", ce)
	if cs.State != store.StateRunning {
		t.Fatalf("Claude background ks wait delivered should enter running: got %s", cs.State)
	}

	// 4. 队列唤醒标记不算用户手动输入（isRealUserInput）。
	if isRealUserInput(protocol.Event{Name: "UserPromptSubmit", Prompt: protocol.FormatCodexQueueWakeMessage("wake-xyz-0001")}) {
		t.Fatal("codex queue wake marker must not be treated as real user input")
	}
}

// 回归原问题 #2：11:21 已结束的轮次之后，11:25 网页发的消息必须按实际顺序排在 11:21 回复之后；
// 未匹配真实轮次时独立展示且不标处理中，绝不错挂到 11:26 无关手工终端输入；分页刷新不重不漏。
func TestTurns_PostStopWebMessageOrderNoMisattachAndPagination(t *testing.T) {
	e := newShareEnv(t)
	ctx := e.ctx
	dev, err := e.st.CreateDevice(ctx, "mac-r902", "tok-r902")
	if err != nil {
		t.Fatal(err)
	}
	sid := "01a28738-1636-7892-ac81-e8e40814c937"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	base := time.Date(2026, 12, 18, 11, 20, 0, 0, time.UTC)
	at := func(min, sec int) time.Time { return base.Add(time.Duration(min)*time.Minute + time.Duration(sec)*time.Second) }

	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, role, title, state, cwd, last_prompt, started_at, last_active_at, auto_started, launch_mode)
		VALUES(?, 'codex', ?, ?, 'dev', '', 'idle', '/repo', '', ?, ?, 1, 'rex')`,
		key, sid, dev.ID, base.Format(time.RFC3339Nano), base.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	seq := 0
	put := func(ev protocol.Event) {
		t.Helper()
		seq++
		ev.ID = protocol.NewID()
		ev.Tool, ev.SessionID = protocol.ToolCodex, sid
		if _, err := e.st.InsertEvent(ctx, dev.ID, ev); err != nil {
			t.Fatal(err)
		}
	}

	// Turn 1: 11:20:00 提问 → 11:21:00 Stop 结束
	put(protocol.Event{Name: "UserPromptSubmit", TurnID: "turn-1", Time: at(0, 0), Prompt: "第一轮任务"})
	put(protocol.Event{Name: "Stop", TurnID: "turn-1", Time: at(1, 0), LastReply: "第一轮已完成（11:21）"})

	// 11:25:00 Stop 后网页发消息（模拟历史假唤醒被记成 delivered via ks-wait，未触发新轮次）
	dWeb, err := e.st.CreateDecision(ctx, store.Decision{
		Kind: store.KindNote, SessionKey: key, Question: store.WebReplyQuestion, Answer: "11:25 网页追问：下一步怎么安排？",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE decisions SET created_at = ? WHERE id = ?`, at(5, 0).Format(time.RFC3339Nano), dWeb.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.MarkDelivered(ctx, dWeb.ID, key, "ks-wait", at(5, 1)); err != nil {
		t.Fatal(err)
	}

	// Turn 2: 11:26:00 用户在终端手动发无关输入（距离 11:25 仅 1 分钟，在旧版 2m 前向窗口内）
	put(protocol.Event{Name: "UserPromptSubmit", TurnID: "turn-2", Time: at(6, 0), Prompt: "终端里顺手查一下 git status"})
	put(protocol.Event{Name: "Stop", TurnID: "turn-2", Time: at(6, 20), LastReply: "工作区干净"})

	// Turn 3: 11:30:00 通过队列唤醒真实匹配新一轮（turn_id 精确命中）
	dWake, err := e.st.CreateDecision(ctx, store.Decision{
		Kind: store.KindNote, SessionKey: key, Question: store.WebReplyQuestion, Answer: "11:30 网页消息：走队列触发新一轮",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE decisions SET created_at = ? WHERE id = ?`, at(10, 0).Format(time.RFC3339Nano), dWake.ID); err != nil {
		t.Fatal(err)
	}
	put(protocol.Event{Name: "UserPromptSubmit", TurnID: "turn-3", Time: at(10, 9), Source: protocol.SourceAuto, Wake: protocol.WakeKite})
	if _, err := e.st.MarkDelivered(ctx, dWake.ID, key, "turn-3", at(10, 9)); err != nil {
		t.Fatal(err)
	}
	put(protocol.Event{Name: "Stop", TurnID: "turn-3", Time: at(10, 30), LastReply: "已按 11:30 消息完成"})

	// 全量查询：应为 4 条（turn-1 → web:dWeb 独立展示 → turn-2 终端手工 → turn-3 网页唤醒）
	all, err := e.h.sessionTurns(ctx, key, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	ts := all.Body.Turns
	if len(ts) != 4 {
		t.Fatalf("expected 4 turns (turn-1, standalone web, turn-2, turn-3), got %d: %+v", len(ts), ts)
	}
	if ts[0].ID != "turn-1" || len(ts[0].Inbox) != 0 {
		t.Fatalf("turn-1 must NOT absorb 11:25 post-Stop web message: %+v", ts[0])
	}
	if !ts[1].Standalone || ts[1].ID != "web:"+dWeb.ID || ts[1].Source != "web" || len(ts[1].Inbox) != 1 || ts[1].Inbox[0].ID != dWeb.ID {
		t.Fatalf("11:25 unmatched web message must render standalone AFTER 11:21 turn-1: %+v", ts[1])
	}
	if dl := ts[1].Inbox[0].Delivery; dl == nil || dl.Status != "delivered" || dl.Status == "woke" {
		t.Fatalf("unmatched standalone delivered message must not show woke/processing: %+v", dl)
	}
	if ts[2].ID != "turn-2" || ts[2].Source != "terminal" || len(ts[2].Inbox) != 0 {
		t.Fatalf("11:25 ks-wait web message must NOT mis-attach to 11:26 manual terminal turn-2: %+v", ts[2])
	}
	if ts[3].ID != "turn-3" || ts[3].Standalone || ts[3].Source != "web" || len(ts[3].Inbox) != 1 || ts[3].Inbox[0].ID != dWake.ID {
		t.Fatalf("11:30 matched web wake message should attach cleanly to turn-3: %+v", ts[3])
	}
	for i := 1; i < len(ts); i++ {
		if ts[i].Start.Before(ts[i-1].Start) {
			t.Fatalf("turns out of chronological order at %d: %v < %v", i, ts[i].Start, ts[i-1].Start)
		}
	}

	// 分页查询（limit=1 逐页向前翻）：拼回完整序列后不重不漏！
	var paged []Turn
	var before time.Time
	seen := map[string]int{}
	for guard := 0; guard < 10; guard++ {
		page, err := e.h.sessionTurns(ctx, key, before, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Body.Turns {
			seen[item.ID]++
		}
		paged = append(page.Body.Turns, paged...)
		if !page.Body.More || page.Body.Before == "" {
			break
		}
		parsedBefore, perr := time.Parse(time.RFC3339Nano, page.Body.Before)
		if perr != nil {
			t.Fatal(perr)
		}
		before = parsedBefore
	}
	for id, cnt := range seen {
		if cnt != 1 {
			t.Fatalf("pagination duplicate detected: %s appeared %d times", id, cnt)
		}
	}
	if len(paged) != 4 || paged[0].ID != "turn-1" || paged[1].ID != "web:"+dWeb.ID || paged[2].ID != "turn-2" || paged[3].ID != "turn-3" {
		t.Fatalf("paginated order/completeness mismatch: got %+v", paged)
	}
}

// 完整 Hub 侧 Rex Codex 原生队列唤醒、权限门禁、并发去重、只告知不唤醒、兼容与退路测试。
func TestHub_CodexQueueWakeLifecycleGuardsAndCompatibility(t *testing.T) {
	e := newR627Env(t)
	ctx := e.ctx
	now := time.Now().UTC()

	// 连接支持 CapCodexQueue 的设备并开启 Codex Rex 自动开启权限
	dc, ch := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapRexLaunch, protocol.CapCodexQueue)
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, CodexQueue: true, Version: "0.177.3", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
	}})
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{Type: protocol.MsgDeviceRex, DeviceRex: &protocol.RexInfo{State: protocol.RexReady, Version: "1.0.1", CheckedAt: now}})
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{"tool": "codex", "auto": "on", "launch_mode": "rex"}, nil, http.StatusOK)

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/repo/app", &protocol.Git{Available: true, Root: "/repo/app", Remote: "github.com/org/app"})
	if err != nil {
		t.Fatal(err)
	}

	sid := "01a28738-1636-7892-ac81-e8e40814c937"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	if err := e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Time: now, Tool: protocol.ToolCodex, Name: "SessionStart", SessionID: sid, Cwd: "/repo/app"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.MarkSessionLaunched(ctx, key, protocol.ToolCodex, sid, e.dev.ID, pid, "/repo/app", roles.Dev, protocol.LaunchRex); err != nil {
		t.Fatal(err)
	}
	// 设置身份：返回角色提示词必须包含 codexQueueRolePrompt（不强迫反复 ks wait）
	var roleResp struct {
		Prompt string `json:"prompt"`
	}
	e.do(e.agent, "POST", "/api/agent/sessions/role", map[string]any{"session_key": key, "role": "dev"}, &roleResp, http.StatusOK)
	if !strings.Contains(roleResp.Prompt, "无需为了常驻而在前台反复运行 ks wait") {
		t.Fatalf("expected codexQueueRolePrompt in role response, got: %q", roleResp.Prompt)
	}

	// 1. 合格 Rex Codex 首轮 Stop → 直接进入 idle（非 wait_reply），且不误报 leadStopped / WaitSubscribers 识别可达
	if err := e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Time: now.Add(time.Second), Tool: protocol.ToolCodex, Name: "UserPromptSubmit", SessionID: sid, TurnID: "t1", Prompt: "init", Cwd: "/repo/app"}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Time: now.Add(2 * time.Second), Tool: protocol.ToolCodex, Name: "Stop", SessionID: sid, TurnID: "t1", LastReply: "done 1", Cwd: "/repo/app"}); err != nil {
		t.Fatal(err)
	}
	x, _ := e.st.GetSession(ctx, key)
	if x.State != store.StateIdle {
		t.Fatalf("eligible Rex Codex Stop must enter idle, got %s", x.State)
	}
	if stopped, _ := e.h.leadStopped(ctx, x, now.Add(5*time.Minute)); stopped {
		t.Fatal("idle eligible Rex Codex lead must NOT trigger leadStopped")
	}
	if subs, err := e.h.waitSubscribers(ctx, pid); err != nil || len(subs) != 1 || subs[0].Key != key {
		t.Fatalf("expected eligible idle Rex Codex in waitSubscribers, got %+v err=%v", subs, err)
	}
	_ = drainDeviceEnvs(ch, "")

	// 2. 只告知（FYI）团队消息：绝不唤醒！
	if _, err := e.h.tellQuiet(ctx, key, pid, "", "仅告知：CI 已完成"); err != nil {
		t.Fatal(err)
	}
	if wakes := drainDeviceEnvs(ch, protocol.MsgCodexQueueWake); len(wakes) != 0 {
		t.Fatalf("FYI message must NOT trigger codex queue wake: %+v", wakes)
	}

	// 3. 网页发消息：触发一次 MsgCodexQueueWake，且返回 queued（绝非 woke / 处理中）！
	var rep1 struct {
		ID       string      `json:"id"`
		Delivery WebDelivery `json:"delivery"`
	}
	e.do(e.owner, "POST", "/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{"comment": "网页消息 1"}, &rep1, http.StatusOK)
	if rep1.Delivery.Status != "queued" || !strings.Contains(rep1.Delivery.Reason, "等待会话开始新一轮") {
		t.Fatalf("enqueued web reply must NOT claim woke/processing: %+v", rep1.Delivery)
	}
	wakes := drainDeviceEnvs(ch, protocol.MsgCodexQueueWake)
	if len(wakes) != 1 || wakes[0].CodexQueueWake == nil || wakes[0].CodexQueueWake.SessionID != sid {
		t.Fatalf("expected 1 MsgCodexQueueWake with UUID %s, got %+v", sid, wakes)
	}
	wakeID := wakes[0].CodexQueueWake.WakeID

	// 4. 并发第二条网页消息（在唤醒进行中到达）：合并进同一唤醒，不重发第二条 MsgCodexQueueWake！
	var rep2 struct {
		ID       string      `json:"id"`
		Delivery WebDelivery `json:"delivery"`
	}
	e.do(e.owner, "POST", "/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{"comment": "网页消息 2"}, &rep2, http.StatusOK)
	if rep2.Delivery.Status != "queued" {
		t.Fatalf("concurrent web reply should also be queued: %+v", rep2.Delivery)
	}
	if extra := drainDeviceEnvs(ch, protocol.MsgCodexQueueWake); len(extra) != 0 {
		t.Fatalf("concurrent message must coalesce without sending a second wake: %+v", extra)
	}

	// 5. Daemon 回报 queued（仍不算处理中）→ 回报 confirmed + 匹配新轮次 → 确认完成；迟到乱序 failed 不回退！
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type:             protocol.MsgCodexQueueResult,
		CodexQueueResult: &protocol.CodexQueueWakeResult{WakeID: wakeID, SessionKey: key, Status: protocol.CodexWakeQueued, QueueID: "q-99", At: now.Add(3 * time.Second)},
	})
	acks := drainDeviceEnvs(ch, protocol.MsgCodexQueueAck)
	if len(acks) != 1 {
		t.Fatalf("expected MsgCodexQueueAck, got %+v", acks)
	}
	x, _ = e.st.GetSession(ctx, key)
	if x.State != store.StateIdle {
		t.Fatalf("queued result must keep session idle, not running: got %s", x.State)
	}
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type:             protocol.MsgCodexQueueResult,
		CodexQueueResult: &protocol.CodexQueueWakeResult{WakeID: wakeID, SessionKey: key, Status: protocol.CodexWakeConfirmed, TurnID: "turn-new", At: now.Add(11 * time.Second)},
	})
	// 乱序迟到的 failed 不得覆盖 confirmed！
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type:             protocol.MsgCodexQueueResult,
		CodexQueueResult: &protocol.CodexQueueWakeResult{WakeID: wakeID, SessionKey: key, Status: protocol.CodexWakeFailed, Reason: "stale", At: now.Add(12 * time.Second)},
	})
	if rec := e.h.latestCodexWake(key, rep1.ID); rec == nil || rec.Status != protocol.CodexWakeConfirmed {
		t.Fatalf("confirmed wake must be monotonic, got %+v", rec)
	}

	// 6. 决策答复同样能触发新一轮唤醒
	_ = drainDeviceEnvs(ch, "")
	dec, err := e.st.CreateDecision(ctx, store.Decision{Kind: store.KindDecision, SessionKey: key, ProjectID: pid, Question: "是否继续？"})
	if err != nil {
		t.Fatal(err)
	}
	e.do(e.owner, "POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": dec.ID, "answer": "继续"}}}, nil, http.StatusOK)
	if decWakes := drainDeviceEnvs(ch, protocol.MsgCodexQueueWake); len(decWakes) != 1 {
		t.Fatalf("decision answer should trigger 1 codex queue wake, got %d", len(decWakes))
	}
	// 先把该次唤醒标记结束（模拟已确认），便于测试后续场景
	wDecID := ""
	if cur := e.h.latestCodexWake(key, ""); cur != nil {
		wDecID = cur.WakeID
	}
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type:             protocol.MsgCodexQueueResult,
		CodexQueueResult: &protocol.CodexQueueWakeResult{WakeID: wDecID, SessionKey: key, Status: protocol.CodexWakeConfirmed, TurnID: "turn-dec", At: now.Add(20 * time.Second)},
	})

	// 7. 停下（stopSession）在合格空闲 Rex Codex 上不直接标离线，而是入队唤醒它写交接！
	_ = drainDeviceEnvs(ch, "")
	x, _ = e.st.GetSession(ctx, key)
	if err := e.h.stopSession(ctx, x, false); err != nil {
		t.Fatal(err)
	}
	xAfterStop, _ := e.st.GetSession(ctx, key)
	if xAfterStop.OfflineAt != nil {
		t.Fatal("eligible idle Rex Codex must not jump straight to OfflineAt on stopSession")
	}
	if stopWakes := drainDeviceEnvs(ch, protocol.MsgCodexQueueWake); len(stopWakes) != 1 {
		t.Fatalf("stopSession should trigger codex queue wake for eligible idle Rex Codex, got %d", len(stopWakes))
	}
	// 重置停下标记继续测试受限退路场景
	_, _ = e.st.DB().Exec(`UPDATE sessions SET stopped_at = '', offline_at = '' WHERE key = ?`, key)

	// 8. 明确退路与边界：等待授权、设备关闭自动开启（未授权）、项目禁止自动开启、CLI 无 queue 能力、手开 Codex 均绝不发送唤醒并给出明确状态！
	assertNoWakeAndReason := func(name, wantSub string) {
		t.Helper()
		_ = drainDeviceEnvs(ch, "")
		var r struct {
			Delivery WebDelivery `json:"delivery"`
		}
		e.do(e.owner, "POST", "/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{"comment": "test " + name}, &r, http.StatusOK)
		if ws := drainDeviceEnvs(ch, protocol.MsgCodexQueueWake); len(ws) != 0 {
			t.Fatalf("[%s] must NOT send MsgCodexQueueWake, got %d", name, len(ws))
		}
		if r.Delivery.Status != "queued" || !strings.Contains(r.Delivery.Reason, wantSub) {
			t.Fatalf("[%s] expected queued with %q, got %+v", name, wantSub, r.Delivery)
		}
	}

	// 8a. 等待授权（PermissionRequest）
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Time: now.Add(30 * time.Second), Tool: protocol.ToolCodex, Name: "PermissionRequest", SessionID: sid, Cwd: "/repo/app"})
	assertNoWakeAndReason("waiting_approval", "等待授权")
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Time: now.Add(31 * time.Second), Tool: protocol.ToolCodex, Name: "Stop", SessionID: sid, Cwd: "/repo/app"})

	// 8b. 设备关闭 Codex 自动开启（未授权）
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{"tool": "codex", "auto": "off"}, nil, http.StatusOK)
	assertNoWakeAndReason("unauthorized_device", "设备未允许 Codex 自动开启")
	if subs, _ := e.h.waitSubscribers(ctx, pid); len(subs) != 0 {
		t.Fatalf("unauthorized idle Rex Codex must NOT be in waitSubscribers: %+v", subs)
	}
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{"tool": "codex", "auto": "on"}, nil, http.StatusOK)

	// 8c. 项目禁止自动开启
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{"name": "app", "doc_root": "", "disable_auto_start": true}, nil, http.StatusOK)
	assertNoWakeAndReason("project_disabled", "项目已禁止自动开启")
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{"name": "app", "doc_root": "", "disable_auto_start": false}, nil, http.StatusOK)

	// 8d. CLI 无 queue 能力
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, CodexQueue: false, Version: "0.173.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now.Add(time.Minute)},
	}})
	assertNoWakeAndReason("no_capability", "不支持 Codex 队列唤醒")

	// 8e. 手动开启的 Codex CLI（AutoStarted=false）：保持原有兼容路径，绝不走队列唤醒
	manualSID := "99999999-9999-4999-8999-999999999999"
	manualKey := protocol.SessionKey(protocol.ToolCodex, manualSID)
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, CodexQueue: true, Version: "0.177.3", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now.Add(2 * time.Minute)},
	}})
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Time: now.Add(2 * time.Minute), Tool: protocol.ToolCodex, Name: "SessionStart", SessionID: manualSID, Cwd: "/repo/app"})
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Time: now.Add(2*time.Minute + time.Second), Tool: protocol.ToolCodex, Name: "Stop", SessionID: manualSID, Cwd: "/repo/app"})
	mx, _ := e.st.GetSession(ctx, manualKey)
	if mx.State != store.StateWaitReply {
		t.Fatalf("manual Codex Stop must keep StateWaitReply compatibility, got %s", mx.State)
	}
	_ = drainDeviceEnvs(ch, "")
	var mrep struct {
		Delivery WebDelivery `json:"delivery"`
	}
	e.do(e.owner, "POST", "/api/sessions/"+url.PathEscape(manualKey)+"/reply", map[string]any{"comment": "manual msg"}, &mrep, http.StatusOK)
	if ws := drainDeviceEnvs(ch, protocol.MsgCodexQueueWake); len(ws) != 0 {
		t.Fatalf("manual Codex must NOT trigger codex queue wake: %+v", ws)
	}
	if mrep.Delivery.Status != "queued" || !strings.Contains(mrep.Delivery.Reason, "等用户下次发消息") {
		t.Fatalf("manual Codex should preserve fallback reason, got %+v", mrep.Delivery)
	}
}
