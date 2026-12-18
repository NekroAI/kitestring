package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

type r627Env struct {
	*shareEnv
	dev      store.Device
	devToken string
	agent    *http.Client
}

type bearerRT struct {
	tok  string
	base http.RoundTripper
}

func (b bearerRT) RoundTrip(req *http.Request) (*http.Response, error) {
	r2 := req.Clone(req.Context())
	r2.Header.Set("Authorization", "Bearer "+b.tok)
	return b.base.RoundTrip(r2)
}

func newR627Env(t *testing.T) *r627Env {
	t.Helper()
	se := newShareEnv(t)
	tok := NewDeviceToken()
	dev, err := se.st.CreateDevice(se.ctx, "nexus-mini", HashToken(tok))
	if err != nil {
		t.Fatal(err)
	}
	return &r627Env{
		shareEnv: se,
		dev:      dev,
		devToken: tok,
		agent:    &http.Client{Transport: bearerRT{tok: tok, base: http.DefaultTransport}},
	}
}

func (e *r627Env) do(c *http.Client, method, path string, body any, out any, want int) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, r)
	if err != nil {
		e.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s: want %d, got %d (%s)", method, path, want, resp.StatusCode, string(raw))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("unmarshal %s %s: %v (%s)", method, path, err, string(raw))
		}
	}
}

func attachTestConn(e *r627Env, dev store.Device, caps ...string) (*deviceConn, chan protocol.Envelope) {
	ch := make(chan protocol.Envelope, 32)
	done := make(chan struct{})
	dc := &deviceConn{dev: dev, out: ch, done: done}
	dc.setCaps(caps)
	e.h.mu.Lock()
	e.h.conns[dev.ID] = dc
	e.h.mu.Unlock()
	_ = e.h.store.SetDeviceOnline(e.ctx, dev.ID, true, &protocol.Hello{
		Version:      "0.8.0",
		Hostname:     dev.Name + ".local",
		Platform:     "darwin/arm64",
		Capabilities: caps,
	})
	return dc, ch
}

func TestR627_DeviceToolConfigAndDefaults(t *testing.T) {
	e := newR627Env(t)
	dc, _ := attachTestConn(e, e.dev, protocol.CapAutoSession, protocol.CapDeviceRoute)

	// 1. daemon 上报工具快照
	now := time.Now().UTC()
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.25", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
			{Tool: protocol.ToolCodex, Installed: true, Version: "0.173.0", MinVersionOK: true, AuthState: protocol.AuthUnknown, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
			{Tool: protocol.ToolClaude, Installed: true, Version: "2.1.326", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
		},
	})

	var devs struct {
		Devices []store.Device `json:"devices"`
	}
	e.do(e.owner, "GET", "/api/devices", nil, &devs, http.StatusOK)
	var d store.Device
	for _, x := range devs.Devices {
		if x.ID == e.dev.ID {
			d = x
		}
	}
	if d.ID == "" || !d.SupportsAutoSession || len(d.Tools) != 3 {
		t.Fatalf("unexpected device snapshot: %+v", d)
	}
	if !protocol.EffectiveToolAutoEnabled(protocol.ToolAgy, d.ToolConfig) {
		t.Fatal("agy should default to auto-enabled")
	}
	if protocol.EffectiveToolAutoEnabled(protocol.ToolCodex, d.ToolConfig) {
		t.Fatal("codex should default to disabled")
	}
	if protocol.EffectiveToolAutoEnabled(protocol.ToolClaude, d.ToolConfig) {
		t.Fatal("claude should default to disabled")
	}

	// 2. Claude Code 可以按设备明确打开（D14 修订：走 Rex 交互终端）
	tr := true
	e.do(e.owner, "PUT", "/api/devices/"+e.dev.ID+"/tools", protocol.DeviceToolConfig{
		Tools: map[string]protocol.ToolUserConfig{
			protocol.ToolClaude: {AutoEnabled: &tr},
		},
	}, nil, http.StatusOK)

	// 3. 保存 Codex 开启 + 手动登录标记 + 同时运行上限 4
	e.do(e.owner, "PUT", "/api/devices/"+e.dev.ID+"/tools", protocol.DeviceToolConfig{
		MaxConcurrent: 4,
		Tools: map[string]protocol.ToolUserConfig{
			protocol.ToolCodex: {AutoEnabled: &tr, ManualAuthState: protocol.AuthLoggedIn},
		},
	}, nil, http.StatusOK)

	updated, err := e.h.store.GetDevice(e.ctx, e.dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !protocol.EffectiveToolAutoEnabled(protocol.ToolCodex, updated.ToolConfig) {
		t.Fatal("codex should be enabled after save")
	}
	if protocol.EffectiveMaxConcurrent(updated.ToolConfig) != 4 {
		t.Fatalf("expected max_concurrent=4, got %d", protocol.EffectiveMaxConcurrent(updated.ToolConfig))
	}
	st, src := protocol.EffectiveToolAuthState(updated.Tools[1], updated.ToolConfig)
	if st != protocol.AuthLoggedIn || src != protocol.AuthSourceManual {
		t.Fatalf("expected manual logged_in, got %s/%s", st, src)
	}

	// 4. 保存同时运行上限 32 成功，33 或小于 1 返回 400 并提示 1～32（R-686）
	e.do(e.owner, "PUT", "/api/devices/"+e.dev.ID+"/tools", protocol.DeviceToolConfig{
		MaxConcurrent: 32,
	}, nil, http.StatusOK)
	updated, err = e.h.store.GetDevice(e.ctx, e.dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if protocol.EffectiveMaxConcurrent(updated.ToolConfig) != 32 {
		t.Fatalf("expected max_concurrent=32, got %d", protocol.EffectiveMaxConcurrent(updated.ToolConfig))
	}

	for _, invalid := range []int{-1, 33} {
		var errResp struct {
			Detail string `json:"detail"`
		}
		e.do(e.owner, "PUT", "/api/devices/"+e.dev.ID+"/tools", protocol.DeviceToolConfig{
			MaxConcurrent: invalid,
		}, &errResp, http.StatusBadRequest)
		if !strings.Contains(errResp.Detail, "1～32") {
			t.Fatalf("expected 1～32 range hint for max_concurrent=%d, got %q", invalid, errResp.Detail)
		}
	}
}

func TestR627_DeviceSelectionStrictPMAndProjectDisableAndDirectStart(t *testing.T) {
	e := newR627Env(t)
	dc1, ch1 := attachTestConn(e, e.dev, protocol.CapAutoSession)

	dev2, err := e.h.store.CreateDevice(e.ctx, "nexus-win", HashToken(NewDeviceToken()))
	if err != nil {
		t.Fatal(err)
	}
	dc2, ch2 := attachTestConn(e, dev2, protocol.CapAutoSession)

	now := time.Now().UTC()
	toolsSnap := []protocol.DeviceToolInfo{
		{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.25", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
		{Tool: protocol.ToolCodex, Installed: true, Version: "0.173.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
	}
	e.h.handleDeviceMsg(e.ctx, dc1, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: toolsSnap})
	e.h.handleDeviceMsg(e.ctx, dc2, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: toolsSnap})

	// 创建项目并让主调度跑在 dev1
	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/Users/test/repo", &protocol.Git{Available: true, Root: "/Users/test/repo", Remote: "github.com/org/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.store.SetProjectPath(e.ctx, pid, dev2.ID, `D:\Projects\repo`, true, true); err != nil {
		t.Fatal(err)
	}
	if err := e.h.ingest(e.ctx, e.dev, protocol.Event{
		ID: protocol.NewID(), Time: now, Tool: protocol.ToolClaude, Name: "SessionStart", SessionID: "pm-1", Cwd: "/Users/test/repo",
	}); err != nil {
		t.Fatal(err)
	}
	pmKey := protocol.SessionKey(protocol.ToolClaude, "pm-1")
	if _, err := e.h.store.SetRole(e.ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}

	// D-11072 #2：dev1 禁用 agy 后，不指定设备时必须报错，绝不漂移到可用的 dev2
	fl := false
	e.do(e.owner, "PUT", "/api/devices/"+e.dev.ID+"/tools", protocol.DeviceToolConfig{
		Tools: map[string]protocol.ToolUserConfig{protocol.ToolAgy: {AutoEnabled: &fl}},
	}, nil, http.StatusOK)

	var errResp map[string]any
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "agy",
		"task":       "实现测试任务",
	}, &errResp, http.StatusBadRequest)

	// 显式指定 dev2 时，成功走 dev2 并支持 --wait 等上线
	go func() {
		env := <-ch2
		if env.Type != protocol.MsgStartSession || env.StartSession == nil {
			return
		}
		if !strings.Contains(env.StartSession.Prompt, "实现跨机任务") {
			return
		}
		e.h.startDone(protocol.StartSessionResult{
			ReqID:          env.StartSession.ReqID,
			OK:             true,
			Tool:           protocol.ToolAgy,
			SessionKey:     "agy:win-conv-1",
			ConversationID: "win-conv-1",
			ActualCwd:      `D:\Projects\repo`,
		})
		// 模拟新会话很快上报 SessionStart 上线
		time.Sleep(30 * time.Millisecond)
		_ = e.h.ingest(e.ctx, dev2, protocol.Event{
			ID: protocol.NewID(), Time: time.Now(), Tool: protocol.ToolAgy, Name: "SessionStart", SessionID: "win-conv-1", Cwd: `D:\Projects\repo`,
		})
	}()

	var startOut StartSessionResp
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "agy",
		"device":     "nexus-win",
		"task":       "实现跨机任务",
		"wait":       true,
		"timeout_sec": 5,
	}, &startOut, http.StatusOK)
	if startOut.Status != "started" || startOut.SessionKey != "agy:win-conv-1" || !startOut.Online {
		t.Fatalf("unexpected cross-device start result: %+v", startOut)
	}

	// D-11072 #4：默认不允许主调度直接开启（403）
	e.do(e.agent, "POST", "/api/agent/sessions/start", map[string]any{
		"session_key": pmKey,
		"role":        "dev",
		"tool":        "agy",
		"device":      "nexus-win",
	}, nil, http.StatusForbidden)

	// 打开项目 allow_direct_start 后主调度可直接开启；但开启 disable_auto_start 后单向禁止（403）
	tr := true
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":               "repo",
		"doc_root":           "",
		"allow_direct_start": true,
	}, nil, http.StatusOK)

	go func() {
		env := <-ch2
		if env.Type == protocol.MsgStartSession && env.StartSession != nil {
			e.h.startDone(protocol.StartSessionResult{
				ReqID:          env.StartSession.ReqID,
				OK:             true,
				Tool:           protocol.ToolAgy,
				SessionKey:     "agy:win-conv-2",
				ConversationID: "win-conv-2",
				ActualCwd:      `D:\Projects\repo`,
			})
		}
	}()
	var pmStart StartSessionResp
	e.do(e.agent, "POST", "/api/agent/sessions/start", map[string]any{
		"session_key": pmKey,
		"role":        "dev",
		"tool":        "agy",
		"device":      "nexus-win",
		"task":        "主调度直开任务",
	}, &pmStart, http.StatusOK)
	if pmStart.SessionKey != "agy:win-conv-2" {
		t.Fatalf("expected PM direct start to succeed, got %+v", pmStart)
	}

	// 项目级禁止自动开启（只能收紧）
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":               "repo",
		"doc_root":           "",
		"disable_auto_start": tr,
	}, nil, http.StatusOK)
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "agy",
		"device":     "nexus-win",
	}, nil, http.StatusForbidden)
	_ = ch1
}

func TestR627_ConcurrencyLimitAnd30MinTimeoutAndApproval(t *testing.T) {
	e := newR627Env(t)
	dc, ch := attachTestConn(e, e.dev, protocol.CapAutoSession)
	now := time.Now().UTC()
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.25", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
		},
	})
	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/Users/test/cap", &protocol.Git{Available: true, Root: "/Users/test/cap", Remote: "github.com/org/cap"})
	if err != nil {
		t.Fatal(err)
	}

	// 默认上限 3：先种 3 个活跃的由纸鸢开启的会话
	for _, sid := range []string{"c1", "c2", "c3"} {
		if err := e.h.store.MarkSessionAutoStarted(e.ctx, "agy:"+sid, protocol.ToolAgy, sid, e.dev.ID, pid, "/Users/test/cap", roles.Dev); err != nil {
			t.Fatal(err)
		}
	}

	// 缩短计时单位以测试 30 分钟超时自动拒绝
	oldUnit := requestUnit
	SetRequestUnit(5 * time.Millisecond)
	defer SetRequestUnit(oldUnit)

	// 第 4 个应进限时审批而非直接启动
	var pending StartSessionResp
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "agy",
		"device":     e.dev.ID,
		"task":       "第 4 个会话",
	}, &pending, http.StatusOK)
	if pending.Status != "pending_approval" || pending.DecisionCode == "" {
		t.Fatalf("expected pending_approval on 4th session, got %+v", pending)
	}

	// 等超时自动拒绝
	time.Sleep(450 * time.Millisecond)
	d, err := e.h.store.GetDecision(e.ctx, pending.DecisionCode)
	if err != nil {
		t.Fatal(err)
	}
	if !d.TimedOut || d.Verdict != store.VerdictRejected {
		t.Fatalf("expected timeout rejection, got timed_out=%v verdict=%s status=%s", d.TimedOut, d.Verdict, d.Status)
	}

	// 恢复正常时长，测试批准后直接放行开启
	SetRequestUnit(time.Minute)
	var pending2 StartSessionResp
	e.do(e.owner, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"role":       "dev",
		"tool":       "agy",
		"device":     e.dev.ID,
		"task":       "第 4 个批准后开启",
	}, &pending2, http.StatusOK)

	startedCh := make(chan protocol.StartSessionReq, 1)
	go func() {
		for env := range ch {
			if env.Type == protocol.MsgStartSession && env.StartSession != nil {
				startedCh <- *env.StartSession
				e.h.startDone(protocol.StartSessionResult{
					ReqID:          env.StartSession.ReqID,
					OK:             true,
					Tool:           protocol.ToolAgy,
					SessionKey:     "agy:c4",
					ConversationID: "c4",
					ActualCwd:      "/Users/test/cap",
				})
				return
			}
		}
	}()

	e.do(e.owner, "POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{
			"ref":     pending2.DecisionCode,
			"answer":  "批准",
			"verdict": store.VerdictApproved,
		}},
	}, nil, http.StatusOK)

	select {
	case req := <-startedCh:
		if req.Tool != protocol.ToolAgy {
			t.Fatalf("unexpected started tool: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approved over-limit session to start")
	}
}

func TestR627_RecommendApprovalAutoStartsAndGuestBlocked(t *testing.T) {
	e := newR627Env(t)
	dc, ch := attachTestConn(e, e.dev, protocol.CapAutoSession)
	now := time.Now().UTC()
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.25", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
		},
	})
	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/Users/test/rec", &protocol.Git{Available: true, Root: "/Users/test/rec", Remote: "github.com/org/rec"})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.h.ingest(e.ctx, e.dev, protocol.Event{
		ID: protocol.NewID(), Time: now, Tool: protocol.ToolClaude, Name: "SessionStart", SessionID: "pm-rec", Cwd: "/Users/test/rec",
	})
	pmKey := protocol.SessionKey(protocol.ToolClaude, "pm-rec")
	_, _ = e.h.store.SetRole(e.ctx, pmKey, roles.PM)

	// 1. Claude Code 主调度未显式传 tool 时，默认自动选目标设备上可自动开启的工具（agy）（D-11183）
	var recOut struct {
		Decision *store.Decision `json:"decision"`
	}
	e.do(e.agent, "POST", "/api/agent/team/recommend", map[string]any{
		"session_key": pmKey,
		"count":       1,
		"reason":      "并行大活需要独立开发会话",
		"work":        "R-627",
		"device":      e.dev.Name,
	}, &recOut, http.StatusOK)
	if recOut.Decision == nil || recOut.Decision.StartMeta == nil || recOut.Decision.StartMeta.Tool != "agy" {
		t.Fatalf("expected structured StartMeta defaulting to auto-startable agy on recommend decision: %+v", recOut.Decision)
	}

	// 2. 批准推荐后由目标设备 daemon 直接拉起，不再走手动接入语
	started := make(chan protocol.StartSessionReq, 1)
	go func() {
		for env := range ch {
			if env.Type == protocol.MsgStartSession && env.StartSession != nil {
				started <- *env.StartSession
				e.h.startDone(protocol.StartSessionResult{
					ReqID:          env.StartSession.ReqID,
					OK:             true,
					Tool:           protocol.ToolAgy,
					SessionKey:     "agy:rec-dev-1",
					ConversationID: "rec-dev-1",
					ActualCwd:      "/Users/test/rec",
				})
				return
			}
		}
	}()

	e.do(e.owner, "POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{
			"ref":     recOut.Decision.Code,
			"answer":  "批准",
			"verdict": store.VerdictApproved,
		}},
	}, nil, http.StatusOK)

	select {
	case req := <-started:
		if req.Role != roles.Dev || !req.Worktree || !strings.Contains(req.Prompt, "R-627") {
			t.Fatalf("unexpected auto-started recommend req: %+v", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for recommended agy session to auto-start")
	}

	// 3. 验收标准 7：访客 / 分享 / 讨论路由一律不能触发开会话（无 cookie 返回 401，访客路径返回 404/405）
	anon := &http.Client{}
	e.do(anon, "POST", "/api/sessions/start", map[string]any{
		"project_id": pid,
		"tool":       "agy",
	}, nil, http.StatusUnauthorized)
	e.do(anon, "POST", "/api/share/fake-token/sessions/start", map[string]any{
		"project_id": pid,
		"tool":       "agy",
	}, nil, http.StatusMethodNotAllowed)
}

func TestR627_ProjectPathsCRUDAndProbeDir(t *testing.T) {
	e := newR627Env(t)
	_, ch := attachTestConn(e, e.dev, protocol.CapAutoSession)
	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/Users/test/proj", &protocol.Git{Available: true, Root: "/Users/test/proj", Remote: "github.com/org/proj"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 新增并设为默认路径
	e.do(e.owner, "PUT", "/api/projects/"+pid+"/paths", map[string]any{
		"device_id":  e.dev.ID,
		"path":       "/Users/test/proj-main",
		"is_default": true,
	}, nil, http.StatusOK)

	var pathsOut struct {
		Paths []store.ProjectPath `json:"paths"`
	}
	e.do(e.owner, "GET", "/api/projects/"+pid+"/paths", nil, &pathsOut, http.StatusOK)
	if len(pathsOut.Paths) != 2 || pathsOut.Paths[0].Path != "/Users/test/proj-main" || !pathsOut.Paths[0].IsDefault {
		t.Fatalf("unexpected project paths: %+v", pathsOut.Paths)
	}

	// 2. 删除旧路径
	e.do(e.owner, "DELETE", "/api/projects/"+pid+"/paths?device_id="+e.dev.ID+"&path=/Users/test/proj", nil, nil, http.StatusOK)

	// 3. 探测目录：返回匹配目录 + 候选目录 + 克隆命令
	go func() {
		env := <-ch
		if env.Type == protocol.MsgProbeDirs && env.ProbeDirs != nil {
			e.h.dirProbeDone(protocol.ProbeDirsResult{
				ReqID:         env.ProbeDirs.ReqID,
				ExistingPaths: []string{"/Users/test/proj-main"},
				Candidates: []protocol.ProbeDirCandidate{
					{Path: "/Users/test/proj-alt", Remote: "github.com/org/proj"},
				},
			})
		}
	}()
	var probeOut probeDirResp
	e.do(e.owner, "POST", "/api/projects/"+pid+"/probe-dir", map[string]any{
		"device_id": e.dev.ID,
	}, &probeOut, http.StatusOK)
	if probeOut.MatchedPath != "/Users/test/proj-main" || len(probeOut.Candidates) != 1 || !strings.Contains(probeOut.CloneCmd, "git clone https://github.com/org/proj.git") {
		t.Fatalf("unexpected probe-dir result: %+v", probeOut)
	}
}
