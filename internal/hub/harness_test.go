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

// 验收场景：A 只登录 agy、没有 Rex；B 只登录 Claude Code 和 Codex、Rex 就绪；C 离线。
type abcEnv struct {
	*r627Env
	a, b, c  store.Device
	dcA, dcB *deviceConn
	chA, chB chan protocol.Envelope
	pid      string
	pmKey    string
}

func newABCEnv(t *testing.T) *abcEnv {
	t.Helper()
	e := newR627Env(t)
	x := &abcEnv{r627Env: e, a: e.dev}
	caps := []string{protocol.CapAutoSession, protocol.CapManagedACP, protocol.CapRexLaunch, protocol.CapRexInstall}
	x.dcA, x.chA = attachTestConn(e, x.a, caps...)
	var err error
	x.b, err = e.h.store.CreateDevice(e.ctx, "dev-b", HashToken(NewDeviceToken()))
	if err != nil {
		t.Fatal(err)
	}
	x.dcB, x.chB = attachTestConn(e, x.b, caps...)
	x.c, err = e.h.store.CreateDevice(e.ctx, "dev-c", HashToken(NewDeviceToken()))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	e.h.handleDeviceMsg(e.ctx, x.dcA, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.25", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
		{Tool: protocol.ToolCodex, Installed: false, AuthState: protocol.AuthUnknown, CheckedAt: now},
		{Tool: protocol.ToolClaude, Installed: false, AuthState: protocol.AuthUnknown, CheckedAt: now},
	}})
	e.h.handleDeviceMsg(e.ctx, x.dcA, protocol.Envelope{Type: protocol.MsgDeviceRex, DeviceRex: &protocol.RexInfo{State: protocol.RexNotInstalled, Installable: true, CheckedAt: now}})
	e.h.handleDeviceMsg(e.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolAgy, Installed: false, AuthState: protocol.AuthUnknown, CheckedAt: now},
		{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, Version: "0.180.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
		{Tool: protocol.ToolClaude, Installed: true, Version: "2.1.300", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
	}})
	e.h.handleDeviceMsg(e.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgDeviceRex, DeviceRex: &protocol.RexInfo{State: protocol.RexReady, Version: "1.0.1", CheckedAt: now}})
	// B：允许 Claude Code，Codex 允许并选 Rex
	for _, p := range []map[string]any{
		{"tool": "claude", "auto": "on"},
		{"tool": "codex", "auto": "on", "launch_mode": "rex"},
	} {
		e.do(e.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", p, nil, http.StatusOK)
	}
	// 项目：主调度在 A，B 上有项目目录
	x.pid, err = e.h.store.ResolveProject(e.ctx, x.a.ID, "/Users/test/repo", &protocol.Git{Available: true, Root: "/Users/test/repo", Remote: "github.com/org/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.store.SetProjectPath(e.ctx, x.pid, x.b.ID, "/home/b/repo", true, true); err != nil {
		t.Fatal(err)
	}
	if err := e.h.ingest(e.ctx, x.a, protocol.Event{ID: protocol.NewID(), Time: now, Tool: protocol.ToolAgy, Name: "SessionStart", SessionID: "pm-a", Cwd: "/Users/test/repo"}); err != nil {
		t.Fatal(err)
	}
	x.pmKey = protocol.SessionKey(protocol.ToolAgy, "pm-a")
	if _, err := e.h.store.SetRole(e.ctx, x.pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	e.do(e.owner, "PUT", "/api/projects/"+x.pid, map[string]any{"name": "repo", "doc_root": "", "allow_direct_start": true}, nil, http.StatusOK)
	return x
}

func (x *abcEnv) devices() map[string]store.Device {
	var out struct {
		Devices []store.Device `json:"devices"`
	}
	x.do(x.owner, "GET", "/api/devices", nil, &out, http.StatusOK)
	m := map[string]store.Device{}
	for _, d := range out.Devices {
		m[d.Name] = d
	}
	return m
}

func harnessOf(d store.Device, tool string) protocol.HarnessStatus {
	for _, h := range d.Harness {
		if h.Tool == tool {
			return h
		}
	}
	return protocol.HarnessStatus{}
}

func TestHarness_ABCDevicesIndependentAndConsistent(t *testing.T) {
	x := newABCEnv(t)
	devs := x.devices()
	a, b, c := devs["nexus-mini"], devs["dev-b"], devs["dev-c"]
	cases := []struct {
		d     store.Device
		tool  string
		ready bool
		block string
		mode  string
	}{
		{a, protocol.ToolAgy, true, "", protocol.LaunchACP},
		{a, protocol.ToolClaude, false, protocol.BlockDisabled, protocol.LaunchRex},
		{a, protocol.ToolCodex, false, protocol.BlockDisabled, protocol.LaunchExec},
		{b, protocol.ToolClaude, true, "", protocol.LaunchRex},
		{b, protocol.ToolCodex, true, "", protocol.LaunchRex},
		{b, protocol.ToolAgy, false, protocol.BlockNotInstalled, protocol.LaunchACP},
		{c, protocol.ToolAgy, false, protocol.BlockOffline, protocol.LaunchACP},
		{c, protocol.ToolClaude, false, protocol.BlockOffline, protocol.LaunchRex},
	}
	for _, tc := range cases {
		h := harnessOf(tc.d, tc.tool)
		if h.Ready != tc.ready || h.Block != tc.block || h.LaunchMode != tc.mode {
			t.Errorf("%s/%s: got ready=%v block=%q mode=%q reason=%q", tc.d.Name, tc.tool, h.Ready, h.Block, h.LaunchMode, h.Reason)
		}
	}
	// A 上打开 Claude Code 也开不了：没装（且不会因 B 能开而变成可用）
	x.do(x.owner, "PATCH", "/api/devices/"+x.a.ID+"/tool-settings", map[string]any{"tool": "claude", "auto": "on"}, nil, http.StatusOK)
	if h := harnessOf(x.devices()["nexus-mini"], protocol.ToolClaude); h.Ready || h.Block != protocol.BlockNotInstalled {
		t.Fatalf("A claude should be not_installed, got %+v", h)
	}

	// 改 B 的 Claude 不影响 B 的 Codex、并发上限与 A
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"max_concurrent": 5}, nil, http.StatusOK)
	var after store.Device
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"tool": "claude", "auto": "off"}, &after, http.StatusOK)
	if harnessOf(after, protocol.ToolClaude).AutoEnabled || !harnessOf(after, protocol.ToolCodex).AutoEnabled || harnessOf(after, protocol.ToolCodex).LaunchMode != protocol.LaunchRex {
		t.Fatalf("patch clobbered other tools: %+v", after.Harness)
	}
	if protocol.EffectiveMaxConcurrent(after.ToolConfig) != 5 {
		t.Fatalf("max concurrent lost: %+v", after.ToolConfig)
	}
	if !harnessOf(x.devices()["nexus-mini"], protocol.ToolAgy).Ready {
		t.Fatal("A agy changed by patching B")
	}
	// 重新检测后用户设置保留
	now := time.Now().UTC()
	x.h.handleDeviceMsg(x.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, Version: "0.180.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
		{Tool: protocol.ToolClaude, Installed: true, Version: "2.1.300", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
	}})
	b = x.devices()["dev-b"]
	if harnessOf(b, protocol.ToolClaude).AutoEnabled || harnessOf(b, protocol.ToolCodex).LaunchMode != protocol.LaunchRex {
		t.Fatalf("reprobe changed user config: %+v", b.Harness)
	}
	// 不认识的取值、agy 选启动方式都拒绝
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"tool": "agy", "launch_mode": "rex"}, nil, http.StatusBadRequest)
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"tool": "codex", "auto": "maybe"}, nil, http.StatusUnprocessableEntity)

	// B 的 Codex 后来退出登录：旧的「已登录」手动标记不能掩盖
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"tool": "codex", "manual_auth": "logged_in"}, nil, http.StatusOK)
	x.h.handleDeviceMsg(x.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, Version: "0.180.0", MinVersionOK: true, AuthState: protocol.AuthLoggedOut, CheckedAt: now},
		{Tool: protocol.ToolClaude, Installed: true, Version: "2.1.300", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
	}})
	h := harnessOf(x.devices()["dev-b"], protocol.ToolCodex)
	if h.Ready || h.Block != protocol.BlockLoggedOut || !h.ManualIgnored {
		t.Fatalf("logged-out codex must be blocked despite stale manual mark: %+v", h)
	}
	// 检测结果未知时，明确的人工标记才放行
	x.h.handleDeviceMsg(x.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
		{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, Version: "0.180.0", MinVersionOK: true, AuthState: protocol.AuthUnknown, CheckedAt: now},
	}})
	if h := harnessOf(x.devices()["dev-b"], protocol.ToolCodex); !h.Ready || h.AuthSource != protocol.AuthSourceManual {
		t.Fatalf("manual mark should apply when probe unknown: %+v", h)
	}
	// 「未登录」标记始终收紧
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"tool": "codex", "manual_auth": "logged_out"}, nil, http.StatusOK)
	if h := harnessOf(x.devices()["dev-b"], protocol.ToolCodex); h.Ready {
		t.Fatalf("manual logged_out must block: %+v", h)
	}
}

func TestHarness_PMMustPickDeviceAndRexClaudeStarts(t *testing.T) {
	x := newABCEnv(t)
	// 不指定设备：默认主调度所在的 A，A 开不了 Claude Code，列出 B，要求明确指定，不下发到任何设备
	var errResp struct {
		Detail string `json:"detail"`
	}
	x.do(x.agent, "POST", "/api/agent/sessions/start", map[string]any{"session_key": x.pmKey, "role": "dev", "tool": "claude", "task": "做 X"}, &errResp, http.StatusBadRequest)
	if !strings.Contains(errResp.Detail, "dev-b") || !strings.Contains(errResp.Detail, "明确指定") {
		t.Fatalf("want alternatives listing dev-b, got %q", errResp.Detail)
	}
	select {
	case env := <-x.chB:
		t.Fatalf("nothing should be sent to B, got %s", env.Type)
	case env := <-x.chA:
		t.Fatalf("nothing should be sent to A, got %s", env.Type)
	default:
	}
	// 推荐也一样：明确要求 Claude、没指定设备时报错列出 B
	x.do(x.agent, "POST", "/api/agent/team/recommend", map[string]any{"session_key": x.pmKey, "count": 1, "reason": "需要人手", "tool": "claude"}, &errResp, http.StatusBadRequest)
	if !strings.Contains(errResp.Detail, "dev-b") {
		t.Fatalf("recommend should list dev-b: %q", errResp.Detail)
	}

	// 查询：主调度看到 B 能开 Claude Code（Rex 终端）
	var sum struct {
		Devices []DeviceLaunchSummary `json:"devices"`
	}
	x.do(x.agent, "POST", "/api/agent/sessions/devices", map[string]any{"session_key": x.pmKey}, &sum, http.StatusOK)
	found := false
	for _, d := range sum.Devices {
		for _, tl := range d.Tools {
			if d.Device == "dev-b" && tl.Tool == "claude" && tl.Ready && tl.Launch == protocol.LaunchRex {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("summary should show dev-b claude via rex: %+v", sum)
	}

	// 明确指定 B：下发 Launch=rex，daemon 回报终端已开出、会话随后上线
	go func() {
		env := <-x.chB
		q := env.StartSession
		if env.Type != protocol.MsgStartSession || q == nil || q.Tool != protocol.ToolClaude || q.Launch != protocol.LaunchRex || q.Cwd != "/home/b/repo" {
			x.h.startDone(protocol.StartSessionResult{ReqID: q.ReqID, Error: "unexpected request"})
			return
		}
		x.h.startDone(protocol.StartSessionResult{ReqID: q.ReqID, OK: true, Tool: protocol.ToolClaude, SessionKey: "claude:11111111-2222-4333-8444-555555555555",
			ConversationID: "11111111-2222-4333-8444-555555555555", ActualCwd: "/home/b/repo", Launch: protocol.LaunchRex, Stage: protocol.StageTerminal, LaunchID: q.ReqID, Terminal: "纸鸢·repo / 开发·claude"})
		time.Sleep(30 * time.Millisecond)
		_ = x.h.ingest(x.ctx, x.b, protocol.Event{ID: protocol.NewID(), Time: time.Now(), Tool: protocol.ToolClaude, Name: "SessionStart", SessionID: "11111111-2222-4333-8444-555555555555", Cwd: "/home/b/repo"})
		x.h.handleDeviceMsg(x.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgLaunchBound, LaunchBound: &protocol.LaunchBound{ReqID: q.ReqID, LaunchID: q.ReqID, Tool: protocol.ToolClaude, OK: true, Stage: protocol.StageOnline,
			SessionKey: "claude:11111111-2222-4333-8444-555555555555", ProjectID: x.pid, Role: roles.Dev, Cwd: "/home/b/repo"}})
	}()
	var res StartSessionResp
	x.do(x.agent, "POST", "/api/agent/sessions/start", map[string]any{"session_key": x.pmKey, "role": "dev", "tool": "claude", "device": "dev-b", "task": "做 X", "wait": true, "timeout_sec": 5}, &res, http.StatusOK)
	if res.Status != "started" || res.Launch != protocol.LaunchRex || res.Stage != protocol.StageOnline || res.SessionKey == "" {
		t.Fatalf("unexpected start result %+v", res)
	}
	s, err := x.h.store.GetSession(x.ctx, res.SessionKey)
	if err != nil {
		t.Fatal(err)
	}
	if !s.AutoStarted || s.LaunchMode != protocol.LaunchRex || isManagedSession(s) {
		t.Fatalf("rex session should be auto-started, launch rex, not managed: %+v", s)
	}
	// 停止本轮不按托管进程处理
	x.do(x.owner, "POST", "/api/sessions/"+res.SessionKey+"/cancel", nil, nil, http.StatusBadRequest)
}

func TestHarness_RexCodexPendingCountsAndLateBind(t *testing.T) {
	x := newABCEnv(t)
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"max_concurrent": 1}, nil, http.StatusOK)
	ids := make(chan string, 1)
	go func() {
		env := <-x.chB
		q := env.StartSession
		ids <- q.ReqID
		x.h.startDone(protocol.StartSessionResult{ReqID: q.ReqID, OK: true, Tool: protocol.ToolCodex, ActualCwd: "/home/b/repo", Launch: protocol.LaunchRex, Stage: protocol.StageTerminal, LaunchID: q.ReqID, Terminal: "t"})
	}()
	var res StartSessionResp
	x.do(x.owner, "POST", "/api/sessions/start", map[string]any{"project_id": x.pid, "role": "dev", "tool": "codex", "device": "dev-b", "task": "做 Y"}, &res, http.StatusOK)
	if res.Stage != protocol.StageTerminal || res.SessionKey != "" || !strings.Contains(res.Message, "尚未接入纸鸢") {
		t.Fatalf("unexpected %+v", res)
	}
	// 还没回报的开启占着并发位：再开转审批，不能绕过上限
	if n := x.devices()["dev-b"].ActiveAutoSessions; n != 1 {
		t.Fatalf("pending launch should occupy a slot, got %d", n)
	}
	var res2 StartSessionResp
	x.do(x.agent, "POST", "/api/agent/sessions/start", map[string]any{"session_key": x.pmKey, "role": "dev", "tool": "codex", "device": "dev-b", "task": "做 Z"}, &res2, http.StatusOK)
	if res2.Status != "pending_approval" {
		t.Fatalf("over limit should need approval, got %+v", res2)
	}
	id := <-ids
	// 迟到的回报：登记为 Rex 会话，释放占位、改由会话计数
	x.h.handleDeviceMsg(x.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgLaunchBound, LaunchBound: &protocol.LaunchBound{ReqID: id, LaunchID: id, Tool: protocol.ToolCodex, OK: true, Stage: protocol.StageOnline,
		SessionKey: "codex:th-1", ProjectID: x.pid, Role: roles.Dev, Cwd: "/home/b/repo"}})
	s, err := x.h.store.GetSession(x.ctx, "codex:th-1")
	if err != nil || s.LaunchMode != protocol.LaunchRex || !s.AutoStarted || s.ProjectID != x.pid {
		t.Fatalf("late bind not recorded: %+v %v", s, err)
	}
	if n := x.devices()["dev-b"].ActiveAutoSessions; n != 1 {
		t.Fatalf("after bind count should be 1 (session), got %d", n)
	}
	// 工具与会话键不一致的回报被忽略
	x.h.handleDeviceMsg(x.ctx, x.dcB, protocol.Envelope{Type: protocol.MsgLaunchBound, LaunchBound: &protocol.LaunchBound{LaunchID: "zz", Tool: protocol.ToolCodex, OK: true, SessionKey: "claude:x"}})
	if _, err := x.h.store.GetSession(x.ctx, "claude:x"); err == nil {
		t.Fatal("mismatched bind must be ignored")
	}
}

func TestHarness_OldDaemonAndApprovalRevalidation(t *testing.T) {
	x := newABCEnv(t)
	// 旧 daemon（没有 rex_launch）：不能把 Rex 请求发给它，Codex 也不会被悄悄当 exec
	x.dcB.setCaps([]string{protocol.CapAutoSession})
	h := harnessOf(x.devices()["dev-b"], protocol.ToolCodex)
	if h.Ready || h.Block != protocol.BlockOldDaemon {
		t.Fatalf("old daemon should block rex: %+v", h)
	}
	x.do(x.owner, "POST", "/api/sessions/start", map[string]any{"project_id": x.pid, "role": "dev", "tool": "codex", "device": "dev-b", "task": "做 Y"}, nil, http.StatusBadRequest)
	// 显式选回 exec 后旧 daemon 照旧能开
	x.do(x.owner, "PATCH", "/api/devices/"+x.b.ID+"/tool-settings", map[string]any{"tool": "codex", "launch_mode": "exec"}, nil, http.StatusOK)
	if h := harnessOf(x.devices()["dev-b"], protocol.ToolCodex); !h.Ready || h.LaunchMode != protocol.LaunchExec {
		t.Fatalf("exec on old daemon should be ready: %+v", h)
	}
	// 审批 / 重试时运行方式变了：要求重新发起
	x.dcB.setCaps([]string{protocol.CapAutoSession, protocol.CapRexLaunch, protocol.CapRexInstall})
	_, err := x.h.startSession(x.ctx, startSessionIn{ProjectID: x.pid, Role: roles.Dev, Tool: protocol.ToolCodex, Device: "dev-b", Task: "t", ByUser: true, BypassConcurrency: true, ExpectLaunch: protocol.LaunchRex})
	if err == nil || !strings.Contains(err.Error(), "重新发起") {
		t.Fatalf("changed launch mode must be rejected, got %v", err)
	}
	// 安装 Rex：离线不排队、已有 rex 不重复装
	x.do(x.owner, "POST", "/api/devices/"+x.c.ID+"/rex", map[string]any{"action": "install", "persist": true}, nil, http.StatusBadRequest)
	x.do(x.owner, "POST", "/api/devices/"+x.b.ID+"/rex", map[string]any{"action": "install"}, nil, http.StatusConflict)
	x.do(x.owner, "POST", "/api/devices/"+x.a.ID+"/rex", map[string]any{"action": "install", "persist": true}, nil, http.StatusOK)
	select {
	case env := <-x.chA:
		if env.Type != protocol.MsgRexInstall || env.RexInstall == nil || !env.RexInstall.Persist {
			t.Fatalf("unexpected install envelope %+v", env)
		}
	case <-time.After(time.Second):
		t.Fatal("install request not sent")
	}
	// 连点：短时间内重复请求被挡下
	x.do(x.owner, "POST", "/api/devices/"+x.a.ID+"/rex", map[string]any{"action": "install", "persist": true}, nil, http.StatusConflict)
	// 安装不会开启任何工具授权
	if harnessOf(x.devices()["nexus-mini"], protocol.ToolClaude).AutoEnabled {
		t.Fatal("install must not enable tools")
	}
	// Agent 接口里没有安装入口（设备 token 调网页接口应被拒）
	x.do(x.agent, "POST", "/api/devices/"+x.a.ID+"/rex", map[string]any{"action": "install"}, nil, http.StatusUnauthorized)
}

func TestRexBindBeforeWaitAndAcrossRestart(t *testing.T) {
	x := newABCEnv(t)
	id := "early"
	x.h.addPendingLaunch(id, x.b.ID, rexPendingTTL)
	b := protocol.LaunchBound{LaunchID: id, ReqID: id, Tool: "codex", SessionKey: "codex:early", Stage: protocol.StageOnline, OK: true, ProjectID: x.pid, Role: roles.Dev, Cwd: "/home/b/repo"}
	e := protocol.Envelope{Type: protocol.MsgLaunchBound, LaunchBound: &b}
	x.h.handleDeviceMsg(x.ctx, x.dcA, e)
	if _, ok := x.h.waitLaunchBound(x.ctx, id, 0); ok {
		t.Fatal("wrong device released pending slot")
	}
	x.h.handleDeviceMsg(x.ctx, x.dcB, e)
	x.h.addPendingLaunch(id, x.b.ID, rexPendingTTL)
	if got, ok := x.h.waitLaunchBound(x.ctx, id, 0); !ok || got.SessionKey != b.SessionKey {
		t.Fatal("lost early binding")
	}
	if n := x.devices()["dev-b"].ActiveAutoSessions; n != 1 {
		t.Fatalf("active=%d", n)
	}
	h := New(x.h.store, x.h.log)
	if !h.ownsRexStart(x.b.ID, id) || !h.handleLaunchBound(x.ctx, x.b, b) {
		t.Fatal("lost ownership or ack across restart")
	}
	if h.pendingLaunchCountLocked(x.b.ID) != 0 {
		t.Fatal("double counted")
	}
}

func TestRexStaleAndWrapperOnly(t *testing.T) {
	x := newABCEnv(t)
	d := x.devices()["dev-b"]
	f := x.h.factsFor(d)
	for i := range d.Tools {
		if d.Tools[i].Tool != "codex" {
			continue
		}
		d.Tools[i].WrapperOnly = true
		if s := evalHarness(d, "codex", f); s.Ready || s.Block != protocol.BlockUnsupported {
			t.Fatalf("wrapper accepted: %+v", s)
		}
		d.Tools[i].WrapperOnly = false
		d.Tools[i].CheckedAt = time.Now().Add(-2 * toolProbeStale)
	}
	if s := evalHarness(d, "codex", f); s.Ready || s.Block != protocol.BlockNotProbed {
		t.Fatalf("stale accepted: %+v", s)
	}
}

func TestRexRecommendOnlyClaudeOnTarget(t *testing.T) {
	x := newABCEnv(t)
	if _, err := x.h.store.PatchDeviceToolConfig(x.ctx, x.b.ID, store.ToolConfigPatch{Tool: protocol.ToolCodex, Auto: "off"}); err != nil {
		t.Fatal(err)
	}
	me, err := x.h.store.GetSession(x.ctx, x.pmKey)
	if err != nil {
		t.Fatal(err)
	}
	d, _, err := x.h.recommendDevs(x.ctx, me, devRecommend{Device: x.b.ID, Count: 1, Reason: "需要开发"})
	if err != nil || d.StartMeta == nil || d.StartMeta.Tool != protocol.ToolClaude || d.StartMeta.Launch != protocol.LaunchRex {
		t.Fatalf("recommend: %+v %v", d.StartMeta, err)
	}
}

func TestRexCodexNeedsStandaloneCLI(t *testing.T) {
	x := newABCEnv(t)
	d := x.devices()["dev-b"]
	f := x.h.factsFor(d)
	info := findToolInfo(d, protocol.ToolCodex)
	info.CodexNoDaemon = false
	if s := evalHarness(d, protocol.ToolCodex, f); s.Ready || s.Block != protocol.BlockUnsupported || !strings.Contains(s.Reason, "--no-daemon") {
		t.Fatalf("old CLI allowed or no guidance: %+v", s)
	}
	if s := evalHarness(d, protocol.ToolClaude, f); !s.Ready {
		t.Fatalf("Claude affected: %+v", s)
	}
	tc := d.ToolConfig.Tools[protocol.ToolCodex]
	tc.LaunchMode = protocol.LaunchExec
	d.ToolConfig.Tools[protocol.ToolCodex] = tc
	if s := evalHarness(d, protocol.ToolCodex, f); !s.Ready {
		t.Fatalf("exec affected: %+v", s)
	}
}
