package hub

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-470 验收标准 2 & 3：
// 覆盖 resolveProjectTargetSession 按名命中（含大小写不敏感、cwd 归属无身份会话）、重名（列冲突键）与找不到（写明未匹配名字并列出本项目可选会话名与键）。
func TestRelayR470ResolveProjectTargetSessionByName(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r470-name.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "mac-r470", "tok")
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
	projEmpty, err := st.ResolveProject(ctx, dev.ID, "/repo/proj-empty", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	retiredAt := now.Add(-time.Minute)

	for _, s := range []store.Session{
		{Key: "agy:pm-a", Tool: protocol.ToolAgy, SessionID: "pm-a", DeviceID: dev.ID, ProjectID: projA, Name: "主调度A", Cwd: "/repo/proj-a", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: "agy:dev-alpha", Tool: protocol.ToolAgy, SessionID: "dev-alpha", DeviceID: dev.ID, ProjectID: projA, Name: "AlphaDev", Cwd: "/repo/proj-a", State: store.StateWaitReply, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 同项目无身份但 cwd 匹配
		{Key: "agy:anon-cwd", Tool: protocol.ToolAgy, SessionID: "anon-cwd", DeviceID: dev.ID, ProjectID: "", Name: "目录开发", Cwd: "/repo/proj-a/sub", State: store.StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 同项目重名两个会话
		{Key: "agy:dup-1", Tool: protocol.ToolAgy, SessionID: "dup-1", DeviceID: dev.ID, ProjectID: projA, Name: "双胞胎", Cwd: "/repo/proj-a", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: "claude:dup-2", Tool: protocol.ToolClaude, SessionID: "dup-2", DeviceID: dev.ID, ProjectID: projA, Name: "双胞胎", Cwd: "/repo/proj-a", State: store.StateWaitReply, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 同项目已停下 / 已下线会话与在线会话同名：按名匹配应排除已停下/已下线，既不误报重名也不命中离线会话
		{Key: "agy:stopped-same", Tool: protocol.ToolAgy, SessionID: "stopped-same", DeviceID: dev.ID, ProjectID: projA, Name: "AlphaDev", Cwd: "/repo/proj-a", State: store.StateWaitReply, StoppedAt: &retiredAt, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: "agy:offline-only", Tool: protocol.ToolAgy, SessionID: "offline-only", DeviceID: dev.ID, ProjectID: projA, Name: "已下线开发", Cwd: "/repo/proj-a", State: store.StateWaitReply, OfflineAt: &retiredAt, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 已结束 / 已退场 / 别的项目：不应出现在可选列表，也不应被按名命中
		{Key: "agy:ended-a", Tool: protocol.ToolAgy, SessionID: "ended-a", DeviceID: dev.ID, ProjectID: projA, Name: "已结束开发", Cwd: "/repo/proj-a", State: store.StateEnded, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: "agy:retired-a", Tool: protocol.ToolAgy, SessionID: "retired-a", DeviceID: dev.ID, ProjectID: projA, Name: "已交班开发", Cwd: "/repo/proj-a", State: store.StateParked, RetiredAt: &retiredAt, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: "agy:other-b", Tool: protocol.ToolAgy, SessionID: "other-b", DeviceID: dev.ID, ProjectID: projB, Name: "外部B", Cwd: "/repo/proj-b", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if s.Name != "" {
			n := s.Name
			if err := st.SetSessionName(ctx, s.Key, &n, nil); err != nil {
				t.Fatal(err)
			}
		}
		if s.RetiredAt != nil {
			if _, err := st.DB().ExecContext(ctx, `UPDATE sessions SET retired_at = ? WHERE key = ?`, s.RetiredAt.UTC().Format(time.RFC3339Nano), s.Key); err != nil {
				t.Fatal(err)
			}
		}
		if s.StoppedAt != nil {
			if _, err := st.DB().ExecContext(ctx, `UPDATE sessions SET stopped_at = ? WHERE key = ?`, s.StoppedAt.UTC().Format(time.RFC3339Nano), s.Key); err != nil {
				t.Fatal(err)
			}
		}
		if s.OfflineAt != nil {
			if _, err := st.DB().ExecContext(ctx, `UPDATE sessions SET offline_at = ? WHERE key = ?`, s.OfflineAt.UTC().Format(time.RFC3339Nano), s.Key); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, _ = st.SetRole(ctx, "agy:pm-a", roles.PM)
	_, _ = st.SetRole(ctx, "agy:dev-alpha", roles.Dev)

	statusOf := func(err error) int {
		var se huma.StatusError
		if errors.As(err, &se) {
			return se.GetStatus()
		}
		return 0
	}

	// 1. 按名命中（大小写不敏感 + cwd 归属无身份会话）
	hit, err := h.resolveProjectTargetSession(ctx, projA, "alphadev")
	if err != nil || hit.Key != "agy:dev-alpha" {
		t.Fatalf("expected case-insensitive name hit agy:dev-alpha, got %+v err=%v", hit, err)
	}
	hitAnon, err := h.resolveProjectTargetSession(ctx, projA, "目录开发")
	if err != nil || hitAnon.Key != "agy:anon-cwd" {
		t.Fatalf("expected cwd-matched identity-less name hit agy:anon-cwd, got %+v err=%v", hitAnon, err)
	}

	// 2. 重名 -> 409 冲突，写明重名名字并列出冲突会话键
	_, err = h.resolveProjectTargetSession(ctx, projA, "双胞胎")
	if err == nil || statusOf(err) != 409 {
		t.Fatalf("expected 409 for duplicate session name, got %v (status=%d)", err, statusOf(err))
	}
	msgDup := err.Error()
	for _, want := range []string{"双胞胎", "agy:dup-1", "claude:dup-2", "会话键"} {
		if !strings.Contains(msgDup, want) {
			t.Fatalf("duplicate name error missing %q: %s", want, msgDup)
		}
	}

	// 3. 找不到 -> 404，写明未匹配名字并列出本项目可选会话名与键，不泄露已结束/已退场/其他项目会话
	_, err = h.resolveProjectTargetSession(ctx, projA, "ghost-dev")
	if err == nil || statusOf(err) != 404 {
		t.Fatalf("expected 404 for unknown session name, got %v (status=%d)", err, statusOf(err))
	}
	msgMiss := err.Error()
	for _, want := range []string{
		"没有叫「ghost-dev」的在线会话",
		"本项目可选会话",
		"「AlphaDev」（agy:dev-alpha",
		"「主调度A」（agy:pm-a",
		"「目录开发」（agy:anon-cwd",
		"ks team sessions",
	} {
		if !strings.Contains(msgMiss, want) {
			t.Fatalf("not-found error missing %q: %s", want, msgMiss)
		}
	}
	for _, forbid := range []string{"已结束开发", "已交班开发", "已下线开发", "agy:stopped-same", "agy:offline-only", "外部B", "agy:other-b"} {
		if strings.Contains(msgMiss, forbid) {
			t.Fatalf("not-found error must not list %q: %s", forbid, msgMiss)
		}
	}
	// 仅存在已下线同名会话时应报 404，绝不选中离线会话
	if _, err := h.resolveProjectTargetSession(ctx, projA, "已下线开发"); err == nil || statusOf(err) != 404 {
		t.Fatalf("expected 404 for offline-only session name, got %v (status=%d)", err, statusOf(err))
	}

	// 4. 空项目找不到 -> 404 且明确提示无可选在线会话
	_, err = h.resolveProjectTargetSession(ctx, projEmpty, "no-one")
	if err == nil || statusOf(err) != 404 || !strings.Contains(err.Error(), "没有叫「no-one」的在线会话") || !strings.Contains(err.Error(), "没有可选的在线会话") {
		t.Fatalf("unexpected empty-project not-found error: %v", err)
	}
}

// R-470 验收标准 1：
//  1. 空闲 agy 会话收到换班指令时通过本机 daemon 触发唤醒（MsgWakeSession）并正常执行；唤醒 prompt 不误写 LastUserInputAt；
//  2. 不支持唤醒的工具（Claude Code / Codex）空闲未挂 ks wait 时，明确告知下发方「对方空闲未挂 ks wait，送不到」并转入用户「待处理」；超时不重复创建待处理；
//  3. 空闲 agy 会话所在设备离线或唤醒失败时，同样明确告知下发方并转入用户「待处理」；
//  4. 网页发起（无主调度项目）对空闲不支持唤醒的工具同样明确告知并进用户「待处理」。
func TestRelayR470IdleWakeAndUndeliverableInbox(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "r470-wake.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	devOnline, err := st.CreateDevice(ctx, "mac-online", "tok1")
	if err != nil {
		t.Fatal(err)
	}
	devOffline, err := st.CreateDevice(ctx, "mac-offline", "tok2")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, devOnline.ID, "/repo/r470", nil)
	if err != nil {
		t.Fatal(err)
	}
	soloProj, err := st.ResolveProject(ctx, devOnline.ID, "/repo/r470-solo", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	pmKey := "agy:pm-470"
	idleAgy := "agy:idle-agy-1"
	idleAgyOff := "agy:idle-agy-off"
	idleClaude := "claude:idle-claude-1"
	idleCodex := "codex:idle-codex-1"
	soloClaude := "claude:solo-claude-1"

	for _, s := range []store.Session{
		{Key: pmKey, Tool: protocol.ToolAgy, SessionID: "pm-470", DeviceID: devOnline.ID, ProjectID: projID, Name: "主调度", Cwd: "/repo/r470", State: store.StateParked, Parked: true, StartedAt: now, StateSince: now, LastActiveAt: now},
		// 空闲未挂 ks wait（StateWaitReply, Parked=false -> AvailOnline）
		{Key: idleAgy, Tool: protocol.ToolAgy, SessionID: "idle-agy-1", DeviceID: devOnline.ID, ProjectID: projID, Name: "空闲Agy", Cwd: "/repo/r470", State: store.StateWaitReply, Parked: false, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: idleAgyOff, Tool: protocol.ToolAgy, SessionID: "idle-agy-off", DeviceID: devOffline.ID, ProjectID: projID, Name: "离线设备Agy", Cwd: "/repo/r470", State: store.StateWaitReply, Parked: false, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: idleClaude, Tool: protocol.ToolClaude, SessionID: "idle-claude-1", DeviceID: devOnline.ID, ProjectID: projID, Name: "空闲Claude", Cwd: "/repo/r470", State: store.StateWaitReply, Parked: false, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: idleCodex, Tool: protocol.ToolCodex, SessionID: "idle-codex-1", DeviceID: devOnline.ID, ProjectID: projID, Name: "空闲Codex", Cwd: "/repo/r470", State: store.StateWaitReply, Parked: false, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: soloClaude, Tool: protocol.ToolClaude, SessionID: "solo-claude-1", DeviceID: devOnline.ID, ProjectID: soloProj, Name: "独狼Claude", Cwd: "/repo/r470-solo", State: store.StateWaitReply, Parked: false, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if s.Name != "" {
			n := s.Name
			if err := st.SetSessionName(ctx, s.Key, &n, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, _ = st.SetRole(ctx, pmKey, roles.PM)
	_, _ = st.SetRole(ctx, idleAgy, roles.Lite)
	_, _ = st.SetRole(ctx, idleClaude, roles.Dev)
	_, _ = st.SetRole(ctx, idleCodex, roles.Dev)

	// 挂载在线设备假 WS 连接
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn := &deviceConn{dev: devOnline, out: make(chan protocol.Envelope, 16), done: cctx.Done(), cancel: cancel}
	h.mu.Lock()
	h.conns[devOnline.ID] = conn
	h.mu.Unlock()

	// 1. 空闲 agy 按会话名接收换班指令 -> Hub 发 MsgWakeSession，daemon 回 OK=true
	wakeDoneCh := make(chan protocol.WakeSession, 1)
	go func() {
		for env := range conn.out {
			if env.Type == protocol.MsgWakeSession && env.WakeSession != nil {
				wakeDoneCh <- *env.WakeSession
				h.wakeDone(protocol.WakeResult{ReqID: env.WakeSession.ReqID, OK: true})
				return
			}
		}
	}()

	agyOut, err := h.issueRelayAuthPM(ctx, pmKey, "空闲Agy", true, "切换下一任务", "验收通过", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthPM to idle agy failed: %v", err)
	}
	if !agyOut.Body.Delivered || !agyOut.Body.Woken || agyOut.Body.Undeliverable {
		t.Fatalf("expected idle agy delivered & woken, got %+v", agyOut.Body)
	}
	select {
	case wq := <-wakeDoneCh:
		if wq.SessionKey != idleAgy || wq.SessionID != "idle-agy-1" || wq.Tool != protocol.ToolAgy || wq.Cwd != "/repo/r470" {
			t.Fatalf("unexpected WakeSession payload: %+v", wq)
		}
		if !strings.HasPrefix(wq.Prompt, protocol.RelayWakePrefix) || !strings.Contains(wq.Prompt, agyOut.Body.Auth.Code) {
			t.Fatalf("wake prompt must start with RelayWakePrefix and carry auth code: %q", wq.Prompt)
		}
		// 确认唤醒 prompt 触发的 UserPromptSubmit 不会误记为真实用户输入
		cur, _ := st.GetSession(ctx, idleAgy)
		next := applyEvent(&cur, devOnline.ID, projID, protocol.Event{
			Tool: protocol.ToolAgy, SessionID: "idle-agy-1", Name: "UserPromptSubmit", Prompt: wq.Prompt, Time: now.Add(time.Second),
		})
		if next.LastUserInputAt != nil {
			t.Fatalf("relay wake prompt must not set LastUserInputAt: %v", next.LastUserInputAt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MsgWakeSession")
	}

	// 2. 空闲 Claude Code（不支持唤醒）-> 明确告知「对方空闲未挂 ks wait，送不到」并进用户待处理
	claudeOut, err := h.issueRelayAuthPM(ctx, pmKey, "空闲Claude", true, "", "请换班", 5)
	if err != nil {
		t.Fatalf("issueRelayAuthPM to idle claude failed: %v", err)
	}
	if claudeOut.Body.Delivered || claudeOut.Body.Woken || !claudeOut.Body.Undeliverable || claudeOut.Body.InboxCode == "" {
		t.Fatalf("expected idle claude undeliverable with inbox_code, got %+v", claudeOut.Body)
	}
	if !strings.Contains(claudeOut.Body.Message, "对方空闲未挂 ks wait，送不到") {
		t.Fatalf("expected explicit undeliverable message, got %q", claudeOut.Body.Message)
	}
	inboxDec, err := st.GetDecision(ctx, claudeOut.Body.InboxCode)
	if err != nil || inboxDec.Kind != store.KindDecision || inboxDec.Status != store.DecPending || inboxDec.RequestKind != store.RequestRelayUndeliverable {
		t.Fatalf("expected pending RequestRelayUndeliverable in user inbox, got %+v err=%v", inboxDec, err)
	}
	if !strings.Contains(inboxDec.Question, claudeOut.Body.Auth.Code) || !strings.Contains(inboxDec.Context, claudeOut.Body.Command) {
		t.Fatalf("inbox decision missing auth code or command: q=%q ctx=%q", inboxDec.Question, inboxDec.Context)
	}
	// 超时扫描后不再为已转待处理的指令重复创建第二条待处理决策
	beforePending, _ := st.ListDecisions(ctx, []string{store.DecPending}, 50)
	_ = h.expireRelayAuths(ctx, now.Add(10*time.Minute))
	afterPending, _ := st.ListDecisions(ctx, []string{store.DecPending}, 50)
	if len(afterPending) != len(beforePending) {
		t.Fatalf("expireRelayAuths must not create duplicate pending decision for already-inbox undeliverable auth: before=%d after=%d", len(beforePending), len(afterPending))
	}

	// 3. 空闲 Codex 同样告知「对方空闲未挂 ks wait，送不到」并进用户待处理
	codexOut, err := h.issueRelayAuthPM(ctx, pmKey, "空闲Codex", false, "", "整理交接", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthPM to idle codex failed: %v", err)
	}
	if codexOut.Body.Delivered || !codexOut.Body.Undeliverable || codexOut.Body.InboxCode == "" || !strings.Contains(codexOut.Body.Message, "对方空闲未挂 ks wait，送不到") {
		t.Fatalf("unexpected idle codex result: %+v", codexOut.Body)
	}

	// 4. 空闲 agy 但设备离线 -> 唤醒失败，降级告知「对方空闲未挂 ks wait，送不到」并进用户待处理
	offOut, err := h.issueRelayAuthPM(ctx, pmKey, "离线设备Agy", true, "", "设备离线测试", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthPM to offline-device agy failed: %v", err)
	}
	if offOut.Body.Delivered || offOut.Body.Woken || !offOut.Body.Undeliverable || offOut.Body.InboxCode == "" {
		t.Fatalf("expected offline-device agy degraded to undeliverable, got %+v", offOut.Body)
	}
	if !strings.Contains(offOut.Body.Message, "对方空闲未挂 ks wait，送不到") || !strings.Contains(offOut.Body.Message, "离线") {
		t.Fatalf("expected offline reason in message, got %q", offOut.Body.Message)
	}

	// 5. 网页发起（无主调度项目）对空闲 Claude -> 同样告知并进用户待处理
	webOut, err := h.issueRelayAuthWeb(ctx, soloClaude, true, "", "网页换班", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthWeb to idle claude failed: %v", err)
	}
	if webOut.Body.Delivered || !webOut.Body.Undeliverable || webOut.Body.InboxCode == "" || !strings.Contains(webOut.Body.Message, "对方空闲未挂 ks wait，送不到") {
		t.Fatalf("unexpected web idle claude result: %+v", webOut.Body)
	}

	// 6. 选择「暂不换班」-> 拒绝换班授权并撤回已写入目标会话的 KindRole 下行指令（D-6689 #2）
	webInbox, err := st.GetDecision(ctx, webOut.Body.InboxCode)
	if err != nil || webInbox.RequestKind != store.RequestRelayUndeliverable {
		t.Fatalf("expected RequestRelayUndeliverable on web inbox decision, got %+v err=%v", webInbox, err)
	}
	answeredReject, err := st.AnswerDecisionPoints(ctx, webInbox.ID, "暂不换班", nil, nil, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	h.applyRelayConfirm(ctx, answeredReject)
	rejAuth, err := st.GetRelayAuth(ctx, webOut.Body.Auth.Code)
	if err != nil || rejAuth.Status != store.RelayAuthRejected {
		t.Fatalf("expected relay auth rejected after choosing 暂不换班, got %+v err=%v", rejAuth, err)
	}
	if rejAuth.DecisionID != "" {
		dirDec, derr := st.GetDecision(ctx, rejAuth.DecisionID)
		if derr != nil || dirDec.Status != store.DecClosed {
			t.Fatalf("expected KindRole directive closed after choosing 暂不换班, got %+v err=%v", dirDec, derr)
		}
	}

	// 7. 会话后来自行换班 -> 挂在待处理中的 RequestRelayUndeliverable 决策与未送达下行指令自动关闭（D-6689 #2）
	codexInboxBefore, err := st.GetDecision(ctx, codexOut.Body.InboxCode)
	if err != nil || codexInboxBefore.Status != store.DecPending {
		t.Fatalf("expected codex undeliverable decision pending before self-relay, got %+v err=%v", codexInboxBefore, err)
	}
	h.closePendingRelayInboxForSession(ctx, idleCodex, "H-999", "目标会话已自行换班（H-999）")
	codexInboxAfter, err := st.GetDecision(ctx, codexOut.Body.InboxCode)
	if err != nil || codexInboxAfter.Status != store.DecClosed || !strings.Contains(codexInboxAfter.CloseReason, "H-999") {
		t.Fatalf("expected codex undeliverable decision auto-closed after self-relay, got %+v err=%v", codexInboxAfter, err)
	}
	codexAuthAfter, err := st.GetRelayAuth(ctx, codexOut.Body.Auth.Code)
	if err != nil || codexAuthAfter.Status != store.RelayAuthUsed {
		t.Fatalf("expected codex relay auth marked used after self-relay, got %+v err=%v", codexAuthAfter, err)
	}
	if codexAuthAfter.DecisionID != "" {
		dirAfter, _ := st.GetDecision(ctx, codexAuthAfter.DecisionID)
		if dirAfter.Status != store.DecClosed {
			t.Fatalf("expected codex KindRole directive closed after self-relay, got %+v", dirAfter)
		}
	}

	// 8. 旧版 daemon（MsgHello 未上报 CapWakeSession）-> Hub 立刻失败不空等 relayWakeWait
	devLegacy, err := st.CreateDevice(ctx, "mac-legacy", "tok-legacy")
	if err != nil {
		t.Fatal(err)
	}
	legacyAgy := "agy:legacy-agy-1"
	if err := st.SaveSession(ctx, store.Session{Key: legacyAgy, Tool: protocol.ToolAgy, SessionID: "legacy-agy-1", DeviceID: devLegacy.ID, ProjectID: projID, Name: "旧端Agy", Cwd: "/repo/r470", State: store.StateWaitReply, StartedAt: now, StateSince: now, LastActiveAt: now}); err != nil {
		t.Fatal(err)
	}
	legacyName := "旧端Agy"
	_ = st.SetSessionName(ctx, legacyAgy, &legacyName, nil)
	lctx, lcancel := context.WithCancel(ctx)
	defer lcancel()
	legacyConn := &deviceConn{dev: devLegacy, out: make(chan protocol.Envelope, 16), done: lctx.Done(), cancel: lcancel}
	legacyConn.setCaps(nil) // 模拟旧版 daemon 发送不含 capabilities 的 MsgHello
	h.mu.Lock()
	h.conns[devLegacy.ID] = legacyConn
	h.mu.Unlock()

	t0 := time.Now()
	legOut, err := h.issueRelayAuthPM(ctx, pmKey, "旧端Agy", true, "", "旧 daemon 兼容测试", 30)
	if err != nil {
		t.Fatalf("issueRelayAuthPM to legacy-daemon agy failed: %v", err)
	}
	if elapsed := time.Since(t0); elapsed > 500*time.Millisecond {
		t.Fatalf("legacy daemon wake must fail fast without waiting relayWakeWait, took %v", elapsed)
	}
	if legOut.Body.Delivered || legOut.Body.Woken || !legOut.Body.Undeliverable || !strings.Contains(legOut.Body.Message, "旧") {
		t.Fatalf("expected fast fallback to undeliverable for legacy daemon, got %+v", legOut.Body)
	}
}
