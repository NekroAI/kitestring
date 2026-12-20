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

func setupCodexRexOptsEnv(t *testing.T) (*r627Env, *deviceConn, chan protocol.Envelope, string, string) {
	t.Helper()
	e := newR627Env(t)
	caps := []string{
		protocol.CapAutoSession,
		protocol.CapManagedACP,
		protocol.CapRexLaunch,
		protocol.CapRexInstall,
		protocol.CapCodexQueue,
		protocol.CapCodexRexLaunchOpts,
	}
	dc, ch := attachTestConn(e, e.dev, caps...)
	now := time.Now().UTC()
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{
				Tool:             protocol.ToolCodex,
				Installed:        true,
				Version:          "0.177.3",
				MinVersionOK:     true,
				AuthState:        protocol.AuthLoggedIn,
				CodexNoDaemon:    true,
				CodexQueue:       true,
				CodexFullAccess:  true,
				CodexAutoCompact: true,
				CheckedAt:        now,
			},
			{
				Tool:         protocol.ToolAgy,
				Installed:    true,
				Version:      "1.6.0",
				MinVersionOK: true,
				AuthState:    protocol.AuthLoggedIn,
				CheckedAt:    now,
			},
		},
	})
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type:      protocol.MsgDeviceRex,
		DeviceRex: &protocol.RexInfo{State: protocol.RexReady, Version: "1.0.1", CheckedAt: now},
	})
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":        "codex",
		"auto":        "on",
		"launch_mode": "rex",
	}, nil, http.StatusOK)

	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/repo/app", &protocol.Git{Available: true, Root: "/repo/app", Remote: "github.com/org/app"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.store.SetProjectPath(e.ctx, pid, e.dev.ID, "/repo/app", true, true); err != nil {
		t.Fatal(err)
	}
	if err := e.h.ingest(e.ctx, e.dev, protocol.Event{
		ID:        protocol.NewID(),
		Time:      now,
		Tool:      protocol.ToolAgy,
		Name:      "SessionStart",
		SessionID: "pm-agy",
		Cwd:       "/repo/app",
	}); err != nil {
		t.Fatal(err)
	}
	pmKey := protocol.SessionKey(protocol.ToolAgy, "pm-agy")
	if _, err := e.h.store.SetRole(e.ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":               "app",
		"doc_root":           "",
		"allow_direct_start": true,
	}, nil, http.StatusOK)
	return e, dc, ch, pid, pmKey
}

func respondRexStart(t *testing.T, e *r627Env, dc *deviceConn, ch chan protocol.Envelope, sid string) <-chan protocol.StartSessionReq {
	t.Helper()
	got := make(chan protocol.StartSessionReq, 1)
	go func() {
		for env := range ch {
			if env.Type == protocol.MsgStartSession && env.StartSession != nil {
				req := *env.StartSession
				got <- req
				e.h.startDone(protocol.StartSessionResult{
					ReqID:          req.ReqID,
					OK:             true,
					Tool:           req.Tool,
					Launch:         protocol.LaunchRex,
					Stage:          protocol.StageOnline,
					LaunchID:       req.ReqID,
					SessionKey:     protocol.SessionKey(req.Tool, sid),
					ConversationID: sid,
					ActualCwd:      req.Cwd,
					Terminal:       "纸鸢·app / 开发·codex",
					FullAccess:     req.CodexFullAccess && !req.ReadOnly,
				})
				return
			}
		}
	}()
	return got
}

func deviceByID(t *testing.T, list []store.Device, id string) store.Device {
	t.Helper()
	for _, d := range list {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("device %q not found in %+v", id, list)
	return store.Device{}
}

func TestCodexRexOpts_ConfigPersistenceAndValidation(t *testing.T) {
	e, _, _, _, _ := setupCodexRexOptsEnv(t)

	// 默认关闭、阈值留空，且支持标志为 true
	var devs struct {
		Devices []store.Device `json:"devices"`
	}
	e.do(e.owner, "GET", "/api/devices", nil, &devs, http.StatusOK)
	ch := harnessOf(deviceByID(t, devs.Devices, e.dev.ID), protocol.ToolCodex)
	if ch.CodexFullAccess || ch.CodexAutoCompactTokenLimit != 0 {
		t.Fatalf("expected default off/empty, got %+v", ch)
	}
	if !ch.CodexFullAccessSupported || !ch.CodexAutoCompactSupported {
		t.Fatalf("expected supported=true, got %+v", ch)
	}

	// 开启完整访问 + 设置 250k，验证持久化为 true 与 250000
	var updated store.Device
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":                           "codex",
		"codex_full_access":              "on",
		"codex_auto_compact_token_limit": "250k",
	}, &updated, http.StatusOK)
	ch = harnessOf(updated, protocol.ToolCodex)
	if !ch.CodexFullAccess || ch.CodexAutoCompactTokenLimit != 250000 {
		t.Fatalf("expected full_access=true and limit=250000, got %+v", ch)
	}

	// 清空阈值恢复默认，不影响完整访问开关
	var cleared store.Device
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":                           "codex",
		"codex_auto_compact_token_limit": "",
	}, &cleared, http.StatusOK)
	ch = harnessOf(cleared, protocol.ToolCodex)
	if !ch.CodexFullAccess || ch.CodexAutoCompactTokenLimit != 0 {
		t.Fatalf("clearing limit should keep full_access=true and reset limit=0, got %+v", ch)
	}
	storedDev, err := e.h.store.GetDevice(e.ctx, e.dev.ID)
	if err != nil || protocol.EffectiveCodexAutoCompactTokenLimit(storedDev.ToolConfig) != 0 || !protocol.EffectiveCodexFullAccess(storedDev.ToolConfig) {
		t.Fatalf("persisted config after clear unexpected: %+v err=%v", storedDev.ToolConfig, err)
	}

	// 非法格式、非 codex 工具均返回 400
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":                           "codex",
		"codex_auto_compact_token_limit": "not-a-number",
	}, nil, http.StatusBadRequest)
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":              "agy",
		"codex_full_access": "on",
	}, nil, http.StatusBadRequest)
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":                           "claude",
		"codex_auto_compact_token_limit": "250k",
	}, nil, http.StatusBadRequest)
}

func TestCodexRexOpts_OffOnReadOnlyPMAgentAndExistingSessions(t *testing.T) {
	e, dc, ch, pid, pmKey := setupCodexRexOptsEnv(t)

	// 1. 开关关闭、阈值留空：可写会话不传 full_access，也不含安全约束，不传压缩阈值
	reqCh1 := respondRexStart(t, e, dc, ch, "01a28738-1636-7892-ac81-000000000001")
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "codex",
		"device":     e.dev.Name,
		"task":       "off check",
	}, nil, http.StatusOK)
	req1 := <-reqCh1
	if req1.CodexFullAccess || req1.CodexAutoCompactTokenLimit != 0 || req1.ReadOnly {
		t.Fatalf("off mode leaked flags: %+v", req1)
	}
	if strings.Contains(req1.Prompt, "危险操作约束（Codex 完整访问）") {
		t.Fatalf("off mode should not attach codex full access safety prompt")
	}

	// 即使 Agent 尝试在请求体里夹带额外启动参数字段，Huma 校验在入口直接 422 拒收，绝不透传
	e.do(e.agent, "POST", "/api/agent/sessions/start", map[string]any{
		"session_key":                    pmKey,
		"role":                           "dev",
		"tool":                           "codex",
		"device":                         e.dev.Name,
		"task":                           "sneak check",
		"codex_full_access":              true,
		"codex_auto_compact_token_limit": 250000,
	}, nil, http.StatusUnprocessableEntity)

	// 2. 开启默认完整访问 + 设置 250k，同时把并发上限调大以便连续开启多类会话
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":                           "codex",
		"codex_full_access":              "on",
		"codex_auto_compact_token_limit": "250k",
		"max_concurrent":                 10,
	}, nil, http.StatusOK)

	// 已有旧会话（开关开启前启动）不受影响：查询其 FullAccess 仍为 false，ks role 不附加完整访问约束
	oldKey := protocol.SessionKey(protocol.ToolCodex, "01a28738-1636-7892-ac81-000000000001")
	oldSess, err := e.h.store.GetSession(e.ctx, oldKey)
	if err != nil || oldSess.FullAccess {
		t.Fatalf("existing session must stay FullAccess=false, got %+v err=%v", oldSess, err)
	}
	var oldRoleOut struct {
		Prompt string `json:"prompt"`
	}
	e.do(e.agent, "POST", "/api/agent/sessions/role", map[string]any{
		"session_key": oldKey,
		"role":        "dev",
	}, &oldRoleOut, http.StatusOK)
	if strings.Contains(oldRoleOut.Prompt, "危险操作约束（Codex 完整访问）") {
		t.Fatalf("existing non-full-access session should not get full-access safety rules")
	}

	// 3. 主调度通过 Agent API（CLI / MCP / 主调度自动派发入口）开启可写会话（aide / dev）：
	//    必须收到 CodexFullAccess=true、CodexAutoCompactTokenLimit=250000，首轮提示词和 ks role 均含危险操作约束与队列提示
	reqChPM := respondRexStart(t, e, dc, ch, "01a28738-1636-7892-ac81-000000000003")
	e.do(e.agent, "POST", "/api/agent/sessions/start", map[string]any{
		"session_key": pmKey,
		"role":        "aide",
		"tool":        "codex",
		"device":      e.dev.Name,
		"task":        "aide work",
	}, nil, http.StatusOK)
	reqPM := <-reqChPM
	if !reqPM.CodexFullAccess || reqPM.CodexAutoCompactTokenLimit != 250000 || reqPM.ReadOnly {
		t.Fatalf("PM-dispatched writable codex should get full access + 250000: %+v", reqPM)
	}
	if !strings.Contains(reqPM.Prompt, "危险操作约束（Codex 完整访问）") || !strings.Contains(reqPM.Prompt, "本提示词不替代用户授权") {
		t.Fatalf("writable full-access prompt missing safety rules: %s", reqPM.Prompt)
	}
	aideKey := protocol.SessionKey(protocol.ToolCodex, "01a28738-1636-7892-ac81-000000000003")
	var aideRoleOut struct {
		Prompt string `json:"prompt"`
	}
	e.do(e.agent, "POST", "/api/agent/sessions/role", map[string]any{
		"session_key": aideKey,
		"role":        "aide",
	}, &aideRoleOut, http.StatusOK)
	if !strings.Contains(aideRoleOut.Prompt, "危险操作约束（Codex 完整访问）") {
		t.Fatalf("ks role prompt missing CodexSafetyRules: %s", aideRoleOut.Prompt)
	}
	if !strings.Contains(aideRoleOut.Prompt, "无需为了常驻而在前台反复运行 ks wait") {
		t.Fatalf("ks role prompt lost R-902 codexQueueRolePrompt: %s", aideRoleOut.Prompt)
	}

	// 4. 开启完整访问后，只读身份（reviewer / advisor）与 plan 模式必须继续强制只读，绝不带 CodexFullAccess
	for i, tc := range []map[string]any{
		{"project_id": pid, "role": "reviewer", "tool": "codex", "device": e.dev.Name, "task": "review"},
		{"project_id": pid, "role": "advisor", "tool": "codex", "device": e.dev.Name, "task": "advise"},
		{"project_id": pid, "role": "dev", "mode": "plan", "tool": "codex", "device": e.dev.Name, "task": "plan"},
	} {
		sid := "01a28738-1636-7892-ac81-00000000001" + string(rune('0'+i))
		rc := respondRexStart(t, e, dc, ch, sid)
		e.do(e.owner, "POST", "/api/sessions/start", tc, nil, http.StatusOK)
		reqRO := <-rc
		if !reqRO.ReadOnly || reqRO.CodexFullAccess {
			t.Fatalf("readonly case %d must stay ReadOnly=true & CodexFullAccess=false: %+v", i, reqRO)
		}
		if reqRO.CodexAutoCompactTokenLimit != 250000 {
			t.Fatalf("readonly case %d should still receive compact limit 250000, got %d", i, reqRO.CodexAutoCompactTokenLimit)
		}
		if strings.Contains(reqRO.Prompt, "危险操作约束（Codex 完整访问）") {
			t.Fatalf("readonly case %d should not include full-access prompt", i)
		}
	}
}

func TestCodexRexOpts_OldDaemonAndUnsupportedCodexCompatibility(t *testing.T) {
	e, dc, ch, pid, _ := setupCodexRexOptsEnv(t)

	// 模拟旧版 daemon（缺少 CapCodexRexLaunchOpts）
	dc.setCaps([]string{protocol.CapAutoSession, protocol.CapRexLaunch, protocol.CapRexInstall})

	var devs struct {
		Devices []store.Device `json:"devices"`
	}
	e.do(e.owner, "GET", "/api/devices", nil, &devs, http.StatusOK)
	h := harnessOf(deviceByID(t, devs.Devices, e.dev.ID), protocol.ToolCodex)
	if h.CodexFullAccessSupported || !strings.Contains(h.CodexFullAccessReason, "后台服务版本较旧") {
		t.Fatalf("expected old daemon hint for full access, got %+v", h)
	}
	if h.CodexAutoCompactSupported || !strings.Contains(h.CodexAutoCompactReason, "后台服务版本较旧") {
		t.Fatalf("expected old daemon hint for auto compact, got %+v", h)
	}

	// 开关关 + 阈值空时，旧版 daemon 仍可照常开启 Rex Codex（向后兼容）
	rc := respondRexStart(t, e, dc, ch, "01a28738-1636-7892-ac81-000000000020")
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "codex",
		"device":     e.dev.Name,
		"task":       "legacy compat",
	}, nil, http.StatusOK)
	<-rc

	// 打开开关后，对旧版 daemon 发起可写会话必须明确报错，绝不静默忽略
	e.do(e.owner, "PATCH", "/api/devices/"+e.dev.ID+"/tool-settings", map[string]any{
		"tool":              "codex",
		"codex_full_access": "on",
	}, nil, http.StatusOK)
	var errBody struct {
		Detail string `json:"detail"`
	}
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "codex",
		"device":     e.dev.Name,
		"task":       "should fail on old daemon",
	}, &errBody, http.StatusBadRequest)
	if !strings.Contains(errBody.Detail, "后台服务版本较旧") {
		t.Fatalf("expected old daemon rejection detail, got %q", errBody.Detail)
	}

	// 恢复新 daemon 能力，但本机 Codex 不支持完整访问参数：可写被拒，只读仍可用
	dc.setCaps([]string{protocol.CapAutoSession, protocol.CapRexLaunch, protocol.CapRexInstall, protocol.CapCodexRexLaunchOpts})
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{
				Tool:             protocol.ToolCodex,
				Installed:        true,
				Version:          "0.170.0",
				MinVersionOK:     true,
				AuthState:        protocol.AuthLoggedIn,
				CodexNoDaemon:    true,
				CodexFullAccess:  false,
				CodexAutoCompact: true,
				CheckedAt:        time.Now().UTC(),
			},
		},
	})
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "codex",
		"device":     e.dev.Name,
		"task":       "should fail on unsupported codex",
	}, &errBody, http.StatusBadRequest)
	if !strings.Contains(errBody.Detail, "不支持完整访问参数") {
		t.Fatalf("expected unsupported codex full access detail, got %q", errBody.Detail)
	}
	// 只读评审不需要完整访问，应可正常开启
	rcRO := respondRexStart(t, e, dc, ch, "01a28738-1636-7892-ac81-000000000021")
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "reviewer",
		"tool":       "codex",
		"device":     e.dev.Name,
		"task":       "readonly still works",
	}, nil, http.StatusOK)
	reqRO := <-rcRO
	if !reqRO.ReadOnly || reqRO.CodexFullAccess {
		t.Fatalf("readonly should still launch cleanly: %+v", reqRO)
	}
}
