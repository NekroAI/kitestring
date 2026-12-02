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
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-438：覆盖 D-6015 跨项目/模式对齐、last_user_input_at 精准记录、10 分钟防打断转待处理（批准/拒绝）、
// 长任务延后、超时兜底（回报主调度 / 接班主调度 / 转用户待处理）、Claude/Codex 仅写交接及 R-244 统一模型留痕。
func TestRelayR438ProjectIsolationAndAuthorizedNormalFresh(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r438-iso.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "mac-r438", "tok")
	if err != nil {
		t.Fatal(err)
	}
	projA, err := st.ResolveProject(ctx, dev.ID, "/repo/proj-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	projB, err := st.ResolveProject(ctx, dev.ID, "/repo/proj-b", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	pmKey := "agy:pm-a"
	liteA := "agy:lite-a"
	liteANew := "agy:lite-a-new"
	anonInA := "agy:anon-in-a"
	anonInANew := "agy:anon-in-a-new"
	anonOther := "agy:anon-other"
	sessB := "agy:sess-b"

	for _, s := range []store.Session{
		{Key: pmKey, Tool: protocol.ToolAgy, SessionID: "pm-a", DeviceID: dev.ID, ProjectID: projA, Name: "A主调度", Cwd: "/repo/proj-a", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: liteA, Tool: protocol.ToolAgy, SessionID: "lite-a", DeviceID: dev.ID, ProjectID: projA, Name: "A轻接入", Cwd: "/repo/proj-a", State: store.StateParked, Parked: true, ContextTokens: 50_000, ContextMax: 1_000_000, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: liteANew, Tool: protocol.ToolAgy, SessionID: "lite-a-new", DeviceID: dev.ID, ProjectID: projA, Cwd: "/repo/proj-a", State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 无身份且未填 project_id，但 cwd 位于项目 A 子目录
		{Key: anonInA, Tool: protocol.ToolAgy, SessionID: "anon-in-a", DeviceID: dev.ID, ProjectID: "", Name: "A目录无身份", Cwd: "/repo/proj-a/sub", State: store.StateParked, Parked: true, ContextTokens: 40_000, ContextMax: 1_000_000, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: anonInANew, Tool: protocol.ToolAgy, SessionID: "anon-in-a-new", DeviceID: dev.ID, ProjectID: "", Cwd: "/repo/proj-a/sub", State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 无归属项目且 cwd 在其他目录（D-6015 #1：禁止跨项目/无项目误控）
		{Key: anonOther, Tool: protocol.ToolAgy, SessionID: "anon-other", DeviceID: dev.ID, ProjectID: "", Name: "外部无身份", Cwd: "/tmp/unrelated", State: store.StateParked, Parked: true, ContextTokens: 40_000, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 项目 B 会话
		{Key: sessB, Tool: protocol.ToolAgy, SessionID: "sess-b", DeviceID: dev.ID, ProjectID: projB, Name: "B开发", Cwd: "/repo/proj-b", State: store.StateParked, Parked: true, ContextTokens: 40_000, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = st.SetRole(ctx, pmKey, roles.PM)
	_, _ = st.SetRole(ctx, liteA, roles.Lite)

	// D-6015 #1: 主调度禁止下发给无归属项目（cwd 不匹配）和其他项目会话
	if _, err := h.issueRelayAuthPM(ctx, pmKey, anonOther, true, "", "越界无项目", 30); err == nil || !strings.Contains(err.Error(), "不属于当前项目") {
		t.Fatalf("expected 403 for unowned session outside project cwd, got %v", err)
	}
	if _, err := h.issueRelayAuthPM(ctx, pmKey, sessB, true, "", "越界项目B", 30); err == nil || !strings.Contains(err.Error(), "不属于当前项目") {
		t.Fatalf("expected 403 for project B session, got %v", err)
	}

	// D-6015 #1: 允许向 cwd 命中本项目的无身份会话下发 --fresh 换班指令
	anonAuth, err := h.issueRelayAuthPM(ctx, pmKey, anonInA, true, "切干净会话继续", "R-438 验收通过", 30)
	if err != nil {
		t.Fatalf("expected cwd-matched identity-less session allowed, got %v", err)
	}
	if !anonAuth.Body.Delivered || anonAuth.Body.NeedsConfirm {
		t.Fatalf("expected immediate delivery, got %+v", anonAuth.Body)
	}
	// 验证未提前置 stopped_at / offline_at
	anonBefore, _ := st.GetSession(ctx, anonInA)
	if anonBefore.StoppedAt != nil || anonBefore.OfflineAt != nil {
		t.Fatalf("relay directive must not set stopped_at/offline_at early: %+v", anonBefore)
	}
	// D-6015 #2: --fresh 授权单不允许以普通换班使用
	wrongMode := &relayCreateIn{}
	wrongMode.Body.SessionKey = anonInA
	wrongMode.Body.Fresh = false
	wrongMode.Body.Doing = "强行普通换班"
	wrongMode.Body.Auth = anonAuth.Body.Auth.Code
	if _, err := h.createRelay(ctx, wrongMode); err == nil || !strings.Contains(err.Error(), "--fresh") {
		t.Fatalf("expected mode mismatch rejected for fresh auth used as normal, got %v", err)
	}
	// 正确使用 --fresh --auth RA-1 合法免过 150k 防早换班门禁
	gitClean := true
	okAnon := &relayCreateIn{}
	okAnon.Body.SessionKey = anonInA
	okAnon.Body.Fresh = true
	okAnon.Body.Auth = anonAuth.Body.Auth.Code
	okAnon.Body.GitClean = &gitClean
	if _, err := h.createRelay(ctx, okAnon); err != nil {
		t.Fatalf("expected authorized --fresh on cwd-matched anon session to pass, got %v", err)
	}

	// D-6015 #2: 主调度向轻接入会话下发【普通换班】授权指令（fresh=false），同样合法免过 150k 门禁且过户锁定在线
	keepUntil := now.Add(2 * time.Hour)
	_ = st.SetKeepOnline(ctx, liteA, &keepUntil)
	normAuth, err := h.issueRelayAuthPM(ctx, pmKey, liteA, false, "继续收尾集成测试", "上下文偏杂但需保留要点", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthPM normal relay failed: %v", err)
	}
	// 普通换班授权不允许用 --fresh
	wrongFresh := &relayCreateIn{}
	wrongFresh.Body.SessionKey = liteA
	wrongFresh.Body.Fresh = true
	wrongFresh.Body.Auth = normAuth.Body.Auth.Code
	wrongFresh.Body.GitClean = &gitClean
	if _, err := h.createRelay(ctx, wrongFresh); err == nil || !strings.Contains(err.Error(), "普通换班") {
		t.Fatalf("expected fresh rejected when auth is normal mode, got %v", err)
	}
	// 普通换班带授权免过 150k 门禁，无需 --force
	okNorm := &relayCreateIn{}
	okNorm.Body.SessionKey = liteA
	okNorm.Body.Fresh = false
	okNorm.Body.Doing = "R-438 联调收尾"
	okNorm.Body.Auth = normAuth.Body.Auth.Code
	createdNorm, err := h.createRelay(ctx, okNorm)
	if err != nil {
		t.Fatalf("expected authorized normal relay below 150k allowed without --force, got %v", err)
	}
	if createdNorm.Body.Handoff.Reason != "authorized" || createdNorm.Body.Handoff.AuthCode != normAuth.Body.Auth.Code {
		t.Fatalf("unexpected normal authorized handoff: %+v", createdNorm.Body.Handoff)
	}
	// 接棒后锁定在线完整过户并从旧会话解除
	takeIn := &relayTakeoverIn{Code: createdNorm.Body.Handoff.Code}
	takeIn.Body.SessionKey = liteANew
	takeIn.Body.Tool = protocol.ToolAgy
	taken, err := h.takeoverRelay(ctx, takeIn)
	if err != nil {
		t.Fatalf("takeoverRelay normal failed: %v", err)
	}
	if !taken.Body.KeepOnlineSet || !strings.Contains(taken.Body.Prompt, normAuth.Body.Auth.Code) {
		t.Fatalf("expected keep_online transferred and auth info in prompt, got KeepOnlineSet=%v prompt=%s", taken.Body.KeepOnlineSet, taken.Body.Prompt)
	}
	oldLite, _ := st.GetSession(ctx, liteA)
	newLite, _ := st.GetSession(ctx, liteANew)
	if oldLite.KeepOnlineUntil != nil || newLite.KeepOnlineUntil == nil {
		t.Fatalf("normal relay must transfer keep_online_until: old=%v new=%v", oldLite.KeepOnlineUntil, newLite.KeepOnlineUntil)
	}
}

func TestRelayR438LastUserInputAndAntiInterruptConfirm(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r438-guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, _ := st.CreateDevice(ctx, "mac-guard", "tok")
	projID, _ := st.ResolveProject(ctx, dev.ID, "/repo/guard", nil)
	now := time.Now().UTC()

	// 1. 验证 applyEvent 记录 last_user_input_at 严格排除 SourceAuto / resume / compact / relay / /compact / /resume / 自动拉起首轮
	t0 := now.Add(-20 * time.Minute)
	s := applyEvent(nil, dev.ID, projID, protocol.Event{Tool: protocol.ToolAgy, SessionID: "u1", Name: "SessionStart", Time: t0})
	if s.LastUserInputAt != nil {
		t.Fatalf("SessionStart must not set LastUserInputAt: %v", s.LastUserInputAt)
	}
	// relay 自动拉起首轮（即使未设 SourceRelay 也应被正文规则排除）
	s = applyEvent(&s, dev.ID, projID, protocol.Event{
		Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit",
		Prompt: "你是「开发 · 接班 #1」的干净接班会话（定向交接单 H-9，--fresh 模式）。请立即执行以下命令完成接棒：",
		Time:   t0.Add(time.Minute),
	})
	if s.LastUserInputAt != nil {
		t.Fatalf("relay spawn first prompt must not set LastUserInputAt: %v", s.LastUserInputAt)
	}
	for _, ev := range []protocol.Event{
		{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Source: protocol.SourceAuto, Prompt: "bg done", Time: t0.Add(2 * time.Minute)},
		{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Source: "resume", Prompt: "继续", Time: t0.Add(3 * time.Minute)},
		{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Source: "compact", Prompt: "/compact", Time: t0.Add(4 * time.Minute)},
		{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Source: protocol.SourceRelay, Prompt: "接班", Time: t0.Add(5 * time.Minute)},
		{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Prompt: "/compact 保留需求", Time: t0.Add(6 * time.Minute)},
		{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Prompt: "/resume 12345678", Time: t0.Add(7 * time.Minute)},
	} {
		s = applyEvent(&s, dev.ID, projID, ev)
		if s.LastUserInputAt != nil {
			t.Fatalf("non-user event %+v must not set LastUserInputAt", ev)
		}
	}
	// 真实用户亲手输入（3 分钟前）
	realAt := now.Add(-3 * time.Minute)
	s = applyEvent(&s, dev.ID, projID, protocol.Event{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Prompt: "帮我改下布局", Time: realAt})
	if s.LastUserInputAt == nil || !s.LastUserInputAt.Equal(realAt) {
		t.Fatalf("expected LastUserInputAt=%v, got %v", realAt, s.LastUserInputAt)
	}
	// 后续非用户事件不得覆盖 LastUserInputAt
	s = applyEvent(&s, dev.ID, projID, protocol.Event{Tool: protocol.ToolAgy, SessionID: "u1", Name: "UserPromptSubmit", Source: protocol.SourceAuto, Time: now})
	if s.LastUserInputAt == nil || !s.LastUserInputAt.Equal(realAt) {
		t.Fatalf("SourceAuto must preserve previous LastUserInputAt=%v, got %v", realAt, s.LastUserInputAt)
	}
	s.Name = "手敲会话"
	if err := st.SaveSession(ctx, s); err != nil {
		t.Fatal(err)
	}

	// 2. 准备主调度与另一个 15 分钟前输入的会话
	pmKey := "agy:pm-guard"
	oldInputKey := "agy:u2"
	oldAt := now.Add(-15 * time.Minute)
	for _, x := range []store.Session{
		{Key: pmKey, Tool: protocol.ToolAgy, SessionID: "pm-guard", DeviceID: dev.ID, ProjectID: projID, Name: "主调度", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: oldInputKey, Tool: protocol.ToolAgy, SessionID: "u2", DeviceID: dev.ID, ProjectID: projID, Name: "空闲会话", State: store.StateParked, Parked: true, LastUserInputAt: &oldAt, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		_ = st.SaveSession(ctx, x)
	}
	_, _ = st.SetRole(ctx, pmKey, roles.PM)

	// 3. 近 10 分钟内有用户输入 -> 触发防打断，转入网页「待处理」，不下发给目标会话
	holdOut, err := h.issueRelayAuthPM(ctx, pmKey, s.Key, true, "接手下张卡", "验收通过", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthPM anti-interrupt failed: %v", err)
	}
	if !holdOut.Body.NeedsConfirm || holdOut.Body.Delivered || holdOut.Body.ConfirmCode == "" {
		t.Fatalf("expected NeedsConfirm=true & Delivered=false, got %+v", holdOut.Body)
	}
	if holdOut.Body.Auth.Status != store.RelayAuthConfirmPending {
		t.Fatalf("expected status confirm_pending, got %s", holdOut.Body.Auth.Status)
	}
	// 确认目标会话此时没有收到任何 KindRole 换班指令
	decs, _ := st.ListDecisions(ctx, nil, 50)
	for _, d := range decs {
		if d.SessionKey == s.Key && d.Kind == store.KindRole {
			t.Fatalf("target session must NOT receive directive before user confirms: %+v", d)
		}
	}
	// 用户批准待确认决策 -> 指令激活并立刻下发给目标会话
	answered, err := st.AnswerDecisionPoints(ctx, holdOut.Body.ConfirmCode, "批准", nil, nil, nil, "", store.VerdictApproved)
	if err != nil {
		t.Fatal(err)
	}
	h.applyRelayConfirm(ctx, answered)
	afterApprove, err := st.GetRelayAuth(ctx, holdOut.Body.Auth.Code)
	if err != nil || afterApprove.Status != store.RelayAuthActive || afterApprove.DecisionID == "" {
		t.Fatalf("expected auth active & decision dispatched after confirm approval, got %+v err=%v", afterApprove, err)
	}
	// 确认目标会话收到了 KindRole 下行换班指令
	dispatched, err := st.GetDecision(ctx, afterApprove.DecisionID)
	if err != nil || dispatched.SessionKey != s.Key || dispatched.Kind != store.KindRole || !protocol.IsRelayDirectiveQuestion(dispatched.Question) {
		t.Fatalf("unexpected dispatched relay directive decision: %+v err=%v", dispatched, err)
	}

	// 4. 再发一条并由用户拒绝 -> 状态变为 rejected，不向目标会话下发
	holdOut2, err := h.issueRelayAuthPM(ctx, pmKey, s.Key, false, "", "再试一次", 30)
	if err != nil || !holdOut2.Body.NeedsConfirm {
		t.Fatalf("expected second directive held for confirm, got %+v err=%v", holdOut2, err)
	}
	rej, err := st.AnswerDecisionPoints(ctx, holdOut2.Body.ConfirmCode, "拒绝；我还在手改", nil, nil, nil, "", store.VerdictRejected)
	if err != nil {
		t.Fatal(err)
	}
	h.applyRelayConfirm(ctx, rej)
	afterRej, _ := st.GetRelayAuth(ctx, holdOut2.Body.Auth.Code)
	if afterRej.Status != store.RelayAuthRejected || afterRej.DecisionID != "" || !strings.Contains(afterRej.RejectReason, "手改") {
		t.Fatalf("expected rejected auth with no dispatch, got %+v", afterRej)
	}

	// 5. 超过 10 分钟前的用户输入（15 分钟前）-> 不触发防打断，直接下发
	directOut, err := h.issueRelayAuthPM(ctx, pmKey, oldInputKey, true, "", "超时窗口外", 30)
	if err != nil {
		t.Fatal(err)
	}
	if directOut.Body.NeedsConfirm || !directOut.Body.Delivered {
		t.Fatalf("expected immediate delivery when user input > 10m ago, got %+v", directOut.Body)
	}
}

func TestRelayR438DeferTimeoutClaudeAndUnifiedR244(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r438-full.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, _ := st.CreateDevice(ctx, "mac-full", "tok")
	projID, _ := st.ResolveProject(ctx, dev.ID, "/repo/full", nil)
	soloProj, _ := st.ResolveProject(ctx, dev.ID, "/repo/solo-full", nil)
	now := time.Now().UTC()

	pmKey := "agy:pm-full"
	devAgy := "agy:dev-agy"
	devClaude := "claude:dev-claude"
	soloAgy := "agy:solo-agy"

	for _, x := range []store.Session{
		{Key: pmKey, Tool: protocol.ToolAgy, SessionID: "pm-full", DeviceID: dev.ID, ProjectID: projID, Name: "主调度", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: devAgy, Tool: protocol.ToolAgy, SessionID: "dev-agy", DeviceID: dev.ID, ProjectID: projID, Name: "Agy轻接入", State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: devClaude, Tool: protocol.ToolClaude, SessionID: "dev-claude", DeviceID: dev.ID, ProjectID: projID, Name: "Claude开发", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: soloAgy, Tool: protocol.ToolAgy, SessionID: "solo-agy", DeviceID: dev.ID, ProjectID: soloProj, Name: "独立Agy", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		_ = st.SaveSession(ctx, x)
	}
	_, _ = st.SetRole(ctx, pmKey, roles.PM)
	pmName := "主调度"
	_ = st.SetSessionName(ctx, pmKey, &pmName, nil)
	_, _ = st.SetRole(ctx, devAgy, roles.Lite)
	_, _ = st.SetRole(ctx, devClaude, roles.Dev)

	// 1. 长任务延后：目标会话调用 deferRelayAuth -> 状态变 deferred，通知主调度，且不触发超时告警
	a1, err := h.issueRelayAuthPM(ctx, pmKey, devAgy, true, "", "验收通过请换班", 10)
	if err != nil {
		t.Fatal(err)
	}
	defOut, err := h.deferRelayAuth(ctx, devAgy, a1.Body.Auth.Code, "正在执行全量数据库迁移长任务")
	if err != nil {
		t.Fatalf("deferRelayAuth failed: %v", err)
	}
	if defOut.Body.Auth.Status != store.RelayAuthDeferred || !strings.Contains(defOut.Body.Auth.DeferReason, "数据库迁移") {
		t.Fatalf("unexpected deferred auth: %+v", defOut.Body.Auth)
	}
	// 确认主调度收到了延后 KindTell 通知
	decs, _ := st.ListDecisions(ctx, nil, 50)
	foundDeferTell := false
	for _, d := range decs {
		if d.Kind == store.KindTell && d.SessionKey == pmKey && strings.Contains(d.Answer, "已延后换班指令") && strings.Contains(d.Answer, "数据库迁移") {
			foundDeferTell = true
			break
		}
	}
	if !foundDeferTell {
		t.Fatal("expected PM to receive defer KindTell notification")
	}

	// 2. 超时兜底（主调度在线 -> 回报主调度 pm_notified）
	a2, err := h.issueRelayAuthPM(ctx, pmKey, devAgy, true, "", "超时测试", 5)
	if err != nil {
		t.Fatal(err)
	}
	if n := h.expireRelayAuths(ctx, now.Add(10*time.Minute)); n != 1 {
		t.Fatalf("expected 1 expired active relay auth (deferred a1 must not expire), got %d", n)
	}
	a2After, _ := st.GetRelayAuth(ctx, a2.Body.Auth.Code)
	if a2After.Status != store.RelayAuthExpired || a2After.TimeoutOutcome != store.RelayTimeoutPMNotified || a2After.TimeoutDecisionID == "" {
		t.Fatalf("expected pm_notified timeout outcome, got %+v", a2After)
	}
	pmReport, err := st.GetDecision(ctx, a2After.TimeoutDecisionID)
	if err != nil || pmReport.SessionKey != pmKey || !strings.Contains(pmReport.Answer, "超时未执行") {
		t.Fatalf("unexpected PM timeout report decision: %+v err=%v", pmReport, err)
	}

	// 3. 超时兜底（无主调度项目由用户在网页发起 -> 转入用户「待处理」user_inbox，批准后重新下发）
	wAuth, err := h.issueRelayAuthWeb(ctx, soloAgy, true, "整理文档", "网页换班测试", 5)
	if err != nil {
		t.Fatal(err)
	}
	if n := h.expireRelayAuths(ctx, now.Add(15*time.Minute)); n != 1 {
		t.Fatalf("expected 1 expired web relay auth, got %d", n)
	}
	wAfter, _ := st.GetRelayAuth(ctx, wAuth.Body.Auth.Code)
	if wAfter.Status != store.RelayAuthExpired || wAfter.TimeoutOutcome != store.RelayTimeoutUserInbox || wAfter.TimeoutDecisionID == "" {
		t.Fatalf("expected user_inbox timeout outcome for web directive, got %+v", wAfter)
	}
	inboxDec, err := st.GetDecision(ctx, wAfter.TimeoutDecisionID)
	if err != nil || inboxDec.RequestKind != store.RequestRelayTimeout || inboxDec.Status != store.DecPending {
		t.Fatalf("expected pending RequestRelayTimeout in user inbox, got %+v err=%v", inboxDec, err)
	}
	// 用户批准超时兜底 -> 自动重新下发一条新换班指令
	reApprove, err := st.AnswerDecisionPoints(ctx, inboxDec.Code, "批准", nil, nil, nil, "", store.VerdictApproved)
	if err != nil {
		t.Fatal(err)
	}
	h.applyRelayConfirm(ctx, reApprove)
	activeSolo, _ := st.ActiveRelayAuthsForSession(ctx, soloAgy, time.Now().UTC())
	if len(activeSolo) != 1 || activeSolo[0].Code == wAuth.Body.Auth.Code {
		t.Fatalf("expected a new active relay auth re-issued on timeout approval, got %+v", activeSolo)
	}

	// 4. Claude/Codex 收到换班指令：正文明确「只写交接，不会自动开新会话」；调用 handoff_write 后标记完成并回报主调度
	cAuth, err := h.issueRelayAuthPM(ctx, pmKey, devClaude, false, "", "Claude 换班写交接", 30)
	if err != nil {
		t.Fatal(err)
	}
	cDec, err := st.GetDecision(ctx, cAuth.Body.Auth.DecisionID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cDec.Answer, "只写交接，不会自动开新会话") || !strings.Contains(cDec.Answer, "--no-spawn") {
		t.Fatalf("Claude directive must clarify handoff-only & --no-spawn, got: %s", cDec.Answer)
	}
	hw := &handoffWriteIn{}
	hw.Body.SessionKey = devClaude
	hw.Body.Doing = "已完成核心逻辑，等待新会话接手"
	if _, err := h.writeHandoff(ctx, hw); err != nil {
		t.Fatalf("Claude writeHandoff failed: %v", err)
	}
	cAfter, _ := st.GetRelayAuth(ctx, cAuth.Body.Auth.Code)
	if cAfter.Status != store.RelayAuthUsed {
		t.Fatalf("expected Claude relay directive marked used after handoff_write, got %+v", cAfter)
	}

	// 5. 与 R-244 统一模型：stopSession 也写入 relay_auths（kind=stop），在 comms & sessionRelays 统一展示发起人与理由
	devAgySess, _ := st.GetSession(ctx, devAgy)
	if err := h.stopSession(ctx, devAgySess, false); err != nil {
		t.Fatal(err)
	}
	relays, err := h.sessionRelays(ctx, devAgy)
	if err != nil {
		t.Fatal(err)
	}
	hasRelayDir, hasStopDir := false, false
	for _, r := range relays {
		if r.DirectiveKind == "relay" && r.AuthCode == a1.Body.Auth.Code && r.AuthorizedBy == "主调度" && r.AuthReason == "验收通过请换班" && r.DeferReason != "" {
			hasRelayDir = true
		}
		if r.DirectiveKind == "stop" && r.AuthRole == "user" && r.AuthorizedBy == "你" {
			hasStopDir = true
		}
	}
	if !hasRelayDir || !hasStopDir {
		t.Fatalf("expected unified CommsRelay entries for both relay directive and R-244 stop directive, got %+v", relays)
	}
}
