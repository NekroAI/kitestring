package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestCompact_AuthorizationMatrixAndValidation(t *testing.T) {
	e := newR627Env(t)
	ctx := e.ctx
	t0 := time.Now().UTC()

	dc, _ := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapAgyCompact)
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.6.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: t0},
		},
	})

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/repo/compact", &protocol.Git{Available: true, Root: "/repo/compact", Remote: "github.com/org/compact"})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := e.st.GetProject(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}

	sid := "agy-conv-auth-1"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	if err := e.h.ingest(ctx, e.dev, protocol.Event{
		ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: "SessionStart", Time: t0,
		Cwd: "/repo/compact", Instance: "1001@100",
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.MarkSessionAutoStarted(ctx, key, protocol.ToolAgy, sid, e.dev.ID, pid, "/repo/compact", roles.Dev); err != nil {
		t.Fatal(err)
	}

	// 上报已验证的托管 agy 1.6.0 ACP 能力（已有 1 轮回复）
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactCap,
		CompactCaps: []protocol.CompactCapability{{
			SessionKey: key, Instance: "1001@100", ManagedACP: true, HostVersion: "1.6.0", VersionOK: true,
			HasCompactCmd: true, HasModelReply: true, CanSendNative: true, CanVerify: true, CanResume: true, UpdatedAt: t0,
		}},
	})

	type compactResp struct {
		Accepted            bool   `json:"accepted"`
		SupportsAutoCompact bool   `json:"supports_auto_compact"`
		Status              string `json:"status"`
		ManualSuggestion    string `json:"manual_suggestion"`
		Reason              string `json:"reason"`
	}

	// 1. 设备未明确开启「允许按申请压缩上下文」（即使 AutoEnabled 默认开）：必须返回 manual_only，绝不落库！
	var out compactResp
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", map[string]any{"session_key": key}, &out, http.StatusOK)
	if out.Accepted || out.SupportsAutoCompact || out.Status != "manual_only" || out.ManualSuggestion != "/compact" {
		t.Fatalf("default off must return manual_only: %+v", out)
	}
	if _, err := e.st.ActiveCompactRequest(ctx, key); err != store.ErrNotFound {
		t.Fatalf("manual_only must NOT persist compact request, got err=%v", err)
	}

	// 2. 非 agy 工具开启 auto_compact 必须被 PATCH 拒绝（400）
	e.do(e.owner, http.MethodPatch, "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool": "codex", "auto_compact": "on",
	}, nil, http.StatusBadRequest)

	// 3. 参数非法（target / force / command / 字段超长 / 越界路径）一律 400 拒收
	for name, body := range map[string]map[string]any{
		"target":      {"session_key": key, "target": "agy:other"},
		"force":       {"session_key": key, "force": true},
		"command":     {"session_key": key, "command": "/compact keep"},
		"focus_long":  {"session_key": key, "focus": strings.Repeat("字", protocol.CompactFocusMaxRunes+1)},
		"abs_file":    {"session_key": key, "keep_files": []string{"/etc/passwd"}},
		"escape_file": {"session_key": key, "keep_files": []string{"../secret.go"}},
		"next_long":   {"session_key": key, "next_step": strings.Repeat("x", protocol.CompactNextStepMaxRunes+1)},
	} {
		e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", body, nil, http.StatusBadRequest)
		_ = name
	}

	// 4. 开启设备 agy auto_compact=on，验证会话 supports_auto_compact 变为 true
	e.do(e.owner, http.MethodPatch, "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool": "agy", "auto_compact": "on",
	}, nil, http.StatusOK)
	sess, err := e.st.GetSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	e.h.enrichSessionCompact(ctx, &sess)
	if !sess.SupportsAutoCompact {
		t.Fatalf("expected SupportsAutoCompact=true after opt-in, reason=%q", sess.AutoCompactReason)
	}

	// 5. 项目级禁止单向收紧：即使设备已开，项目 disable_auto_compact=true 时必须回退 manual_only
	e.do(e.owner, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"name": proj.Name, "doc_root": proj.DocRoot, "disable_auto_compact": true,
	}, nil, http.StatusOK)
	out = compactResp{}
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", map[string]any{"session_key": key}, &out, http.StatusOK)
	if out.Accepted || out.Status != "manual_only" || !strings.Contains(out.Reason, "项目") {
		t.Fatalf("project disable_auto_compact must force manual_only: %+v", out)
	}
	e.do(e.owner, http.MethodPut, "/api/projects/"+proj.ID, map[string]any{
		"name": proj.Name, "doc_root": proj.DocRoot, "disable_auto_compact": false,
	}, nil, http.StatusOK)

	// 6a. 0 轮回复 → manual_only
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactCap,
		CompactCaps: []protocol.CompactCapability{{
			SessionKey: key, Instance: "1001@100", ManagedACP: true, HostVersion: "1.6.0", VersionOK: true,
			HasCompactCmd: true, HasModelReply: false, CanSendNative: true, CanVerify: true, CanResume: true, UpdatedAt: t0,
		}},
	})
	out = compactResp{}
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", map[string]any{"session_key": key}, &out, http.StatusOK)
	if out.Accepted || out.Status != "manual_only" {
		t.Fatalf("0-reply session must be manual_only: %+v", out)
	}

	// 6b. 旧版本 1.5.28 → manual_only
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactCap,
		CompactCaps: []protocol.CompactCapability{{
			SessionKey: key, Instance: "1001@100", ManagedACP: true, HostVersion: "1.5.28", VersionOK: false,
			HasCompactCmd: true, HasModelReply: true, CanSendNative: true, CanVerify: true, CanResume: true, UpdatedAt: t0,
		}},
	})
	out = compactResp{}
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", map[string]any{"session_key": key}, &out, http.StatusOK)
	if out.Accepted || out.Status != "manual_only" {
		t.Fatalf("agy 1.5.28 must be manual_only: %+v", out)
	}

	// 6c. 手开 agy / Claude / Codex / DSH → 一律 manual_only
	for _, tc := range []struct {
		tool string
		sid  string
	}{
		{protocol.ToolAgy, "manual-agy-1"},
		{protocol.ToolClaude, "claude-1"},
		{protocol.ToolCodex, "codex-1"},
		{protocol.ToolDSH, "dsh-1"},
	} {
		_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: tc.tool, SessionID: tc.sid, Name: "SessionStart", Time: t0, Cwd: "/repo/compact"})
		rk := protocol.SessionKey(tc.tool, tc.sid)
		out = compactResp{}
		e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", map[string]any{"session_key": rk}, &out, http.StatusOK)
		if out.Accepted || out.Status != "manual_only" {
			t.Fatalf("tool=%s (%s) must be manual_only: %+v", tc.tool, rk, out)
		}
	}
}

func TestCompact_LifecycleDedupPauseDeliveryAndStaleGuards(t *testing.T) {
	e := newR627Env(t)
	ctx := e.ctx
	t0 := time.Now().UTC()

	dc, devCh := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapAgyCompact)
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.6.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: t0},
		},
	})
	e.do(e.owner, http.MethodPatch, "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool": "agy", "auto_compact": "on",
	}, nil, http.StatusOK)

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/repo/lc", &protocol.Git{Available: true, Root: "/repo/lc", Remote: "github.com/org/lc"})
	if err != nil {
		t.Fatal(err)
	}
	sid := "agy-conv-lc-1"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: "SessionStart", Time: t0, Cwd: "/repo/lc", Instance: "2001@200"})
	_ = e.st.MarkSessionAutoStarted(ctx, key, protocol.ToolAgy, sid, e.dev.ID, pid, "/repo/lc", roles.Dev)
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactCap,
		CompactCaps: []protocol.CompactCapability{{
			SessionKey: key, Instance: "2001@200", ManagedACP: true, HostVersion: "1.6.0", VersionOK: true,
			HasCompactCmd: true, HasModelReply: true, CanSendNative: true, CanVerify: true, CanResume: true, UpdatedAt: t0,
		}},
	})

	// Stop 时托管 agy ACP 应进入 idle 且具备可达性（不强制 ks wait）
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: "UserPromptSubmit", Prompt: "hello", Time: t0.Add(time.Second)})
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: "Stop", LastReply: "world", Time: t0.Add(2 * time.Second)})
	xAfterStop, _ := e.st.GetSession(ctx, key)
	if xAfterStop.State != store.StateIdle {
		t.Fatalf("managed agy ACP Stop should enter idle, got %s", xAfterStop.State)
	}
	if !e.h.sessionQueueReachable(ctx, xAfterStop, time.Now()) {
		t.Fatal("idle managed agy ACP should be queue-reachable")
	}

	_ = drainDeviceEnvs(devCh, "")

	// 异步模拟 daemon 收到 MsgCompactSession 后立即回复 MsgCompactAck
	ackDone := make(chan string, 1)
	go func() {
		deadline := time.After(3 * time.Second)
		for {
			select {
			case env := <-devCh:
				if env.Type == protocol.MsgCompactSession && env.CompactSession != nil {
					e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
						Type: protocol.MsgCompactAck,
						CompactAck: &protocol.CompactSessionAck{
							RequestID:          env.CompactSession.RequestID,
							SessionKey:         key,
							Accepted:           true,
							Status:             protocol.CompactWaitingIdle,
							Instance:           "2001@200",
							BaseCheckpointStep: 5,
							BaseMaxStep:        12,
						},
					})
					ackDone <- env.CompactSession.RequestID
					return
				}
			case <-deadline:
				return
			}
		}
	}()

	var res1 struct {
		Accepted     bool   `json:"accepted"`
		Deduplicated bool   `json:"deduplicated"`
		RequestID    string `json:"request_id"`
		Status       string `json:"status"`
	}
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", map[string]any{
		"session_key": key,
		"focus":       "阶段结论 A",
		"keep_files":  []string{"internal/hub/compact.go"},
		"next_step":   "继续测试",
	}, &res1, http.StatusOK)
	if !res1.Accepted || res1.Deduplicated || res1.RequestID == "" || res1.Status != protocol.CompactWaitingIdle {
		t.Fatalf("unexpected apply response: %+v", res1)
	}
	reqID := <-ackDone
	if reqID != res1.RequestID {
		t.Fatalf("request_id mismatch: %q vs %q", reqID, res1.RequestID)
	}

	// 去重：重复申请返回相同 request_id，不向 daemon 重复下发 MsgCompactSession
	var resDup struct {
		Accepted     bool   `json:"accepted"`
		Deduplicated bool   `json:"deduplicated"`
		RequestID    string `json:"request_id"`
	}
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/compact", map[string]any{"session_key": key}, &resDup, http.StatusOK)
	if !resDup.Accepted || !resDup.Deduplicated || resDup.RequestID != reqID {
		t.Fatalf("duplicate request should reuse %q: %+v", reqID, resDup)
	}
	if extra := drainDeviceEnvs(devCh, protocol.MsgCompactSession); len(extra) != 0 {
		t.Fatalf("duplicate compact must NOT send another MsgCompactSession, got %d", len(extra))
	}

	// 压缩进入 running 后，网页消息回复必须返回 queued（暂缓送达），绝不误标 woke！
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: reqID, SessionKey: key, Instance: "2001@200",
			Status: protocol.CompactRunning, BaseCheckpointStep: 5, BaseMaxStep: 12, At: time.Now().UTC(),
		},
	})
	var replyOut struct {
		Delivery WebDelivery `json:"delivery"`
	}
	e.do(e.owner, http.MethodPost, "/api/sessions/"+key+"/reply", map[string]any{
		"comment": "压缩期间发来的消息",
	}, &replyOut, http.StatusOK)
	if replyOut.Delivery.Status != "queued" || !strings.Contains(replyOut.Delivery.Reason, "压缩") {
		t.Fatalf("web reply during compact must be queued with compact reason, got %+v", replyOut.Delivery)
	}

	// 旧实例回报必须被忽略
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: reqID, SessionKey: key, Instance: "9999@stale",
			Status: protocol.CompactFailed, Reason: "stale", At: time.Now().UTC(),
		},
	})
	cur, _ := e.st.GetCompactRequest(ctx, reqID)
	if cur.Status != protocol.CompactRunning {
		t.Fatalf("stale instance report must be ignored, status=%s", cur.Status)
	}

	// 两阶段分别确认：先 confirmed（ConfirmedAt != nil, RecoveredAt == nil）
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: reqID, SessionKey: key, Instance: "2001@200",
			Status: protocol.CompactConfirmed, ConfirmedCheckpointStep: 14, At: time.Now().UTC(),
		},
	})
	cur, _ = e.st.GetCompactRequest(ctx, reqID)
	if cur.Status != protocol.CompactConfirmed || cur.ConfirmedAt == nil || cur.RecoveredAt != nil || cur.ConfirmedCheckpointStep != 14 {
		t.Fatalf("confirmed stage mismatch: %+v", cur)
	}

	// 已确认压缩后不允许回退为 cancelled
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: reqID, SessionKey: key, Instance: "2001@200",
			Status: protocol.CompactCancelled, Reason: "late cancel", At: time.Now().UTC(),
		},
	})
	cur, _ = e.st.GetCompactRequest(ctx, reqID)
	if cur.Status != protocol.CompactConfirmed {
		t.Fatalf("confirmed must not regress to cancelled, got %s", cur.Status)
	}

	// 再 recovered（RecoveredAt != nil）
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: reqID, SessionKey: key, Instance: "2001@200",
			Status: protocol.CompactRecovered, ConfirmedCheckpointStep: 14, At: time.Now().UTC(),
		},
	})
	cur, _ = e.st.GetCompactRequest(ctx, reqID)
	if cur.Status != protocol.CompactRecovered || cur.RecoveredAt == nil {
		t.Fatalf("recovered stage mismatch: %+v", cur)
	}

	// 终态后迟到的失败回报必须被忽略
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: reqID, SessionKey: key, Instance: "2001@200",
			Status: protocol.CompactFailed, Reason: "late fail", At: time.Now().UTC(),
		},
	})
	cur, _ = e.st.GetCompactRequest(ctx, reqID)
	if cur.Status != protocol.CompactRecovered {
		t.Fatalf("terminal state must not be overwritten, got %s", cur.Status)
	}

	// PreCompact 事件在时间线中渲染为 ItemCompact，且不污染上一轮回复
	if err := e.h.ingest(ctx, e.dev, protocol.Event{
		ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: "PreCompact", Source: "auto", Time: t0.Add(5 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	turnsOut, err := e.h.sessionTurns(ctx, key, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundCompact := false
	for _, turn := range turnsOut.Body.Turns {
		for _, it := range append(turn.Items, turn.After...) {
			if it.Kind == ItemCompact {
				foundCompact = true
			}
		}
	}
	if !foundCompact {
		t.Fatalf("expected ItemCompact in sessionTurns, got %+v", turnsOut.Body.Turns)
	}
}

func TestCompact_ControlOpsCancelActiveRequest(t *testing.T) {
	e := newR627Env(t)
	ctx := e.ctx
	t0 := time.Now().UTC()

	dc, devCh := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapAgyCompact)
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.6.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: t0},
		},
	})
	e.do(e.owner, http.MethodPatch, "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool": "agy", "auto_compact": "on",
	}, nil, http.StatusOK)

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/repo/ctl", &protocol.Git{Available: true, Root: "/repo/ctl", Remote: "github.com/org/ctl"})
	if err != nil {
		t.Fatal(err)
	}
	sid := "agy-conv-ctl-1"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: "SessionStart", Time: t0, Cwd: "/repo/ctl", Instance: "3001@300"})
	_ = e.st.MarkSessionAutoStarted(ctx, key, protocol.ToolAgy, sid, e.dev.ID, pid, "/repo/ctl", roles.Dev)

	seedActive := func(id string) {
		_, err := e.st.CreateCompactRequest(ctx, store.CompactRequest{
			RequestID: id, SessionKey: key, DeviceID: e.dev.ID, Instance: "3001@300",
			Status: protocol.CompactWaitingIdle, Source: protocol.CompactSourceAgent,
			BaseCheckpointStep: -1, BaseMaxStep: 5, ConfirmedCheckpointStep: -1,
			ExemptionArmed: true, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = drainDeviceEnvs(devCh, "")
	}

	// 1. Web 取消压缩接口下发 MsgCompactCancel
	seedActive("req-cancel-web")
	e.do(e.owner, http.MethodPost, "/api/sessions/"+key+"/compact/cancel", nil, nil, http.StatusOK)
	if envs := drainDeviceEnvs(devCh, protocol.MsgCompactCancel); len(envs) != 1 || envs[0].CompactCancel.RequestID != "req-cancel-web" {
		t.Fatalf("expected 1 MsgCompactCancel, got %+v", envs)
	}
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: "req-cancel-web", SessionKey: key, Instance: "3001@300",
			Status: protocol.CompactCancelled, Reason: "用户取消", At: time.Now().UTC(),
		},
	})

	// 2. 停止本轮（/api/sessions/{key}/cancel）联动取消压缩
	seedActive("req-cancel-turn")
	e.do(e.owner, http.MethodPost, "/api/sessions/"+key+"/cancel", nil, nil, http.StatusOK)
	if envs := drainDeviceEnvs(devCh, protocol.MsgCompactCancel); len(envs) != 1 {
		t.Fatalf("cancel turn must send MsgCompactCancel, got %+v", envs)
	}
	e.h.handleDeviceMsg(ctx, dc, protocol.Envelope{
		Type: protocol.MsgCompactResult,
		CompactResult: &protocol.CompactResult{
			RequestID: "req-cancel-turn", SessionKey: key, Instance: "3001@300",
			Status: protocol.CompactCancelled, Reason: "中止轮次", At: time.Now().UTC(),
		},
	})

	// 3. 停下（/api/sessions/{key}/stop）联动取消压缩
	seedActive("req-cancel-stop")
	e.do(e.owner, http.MethodPost, "/api/sessions/"+key+"/stop", nil, nil, http.StatusOK)
	if envs := drainDeviceEnvs(devCh, protocol.MsgCompactCancel); len(envs) != 1 {
		t.Fatalf("stop session must send MsgCompactCancel, got %+v", envs)
	}
}
