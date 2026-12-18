package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// fakeRexHost 模拟本机 rex：记下每次调用，新建终端后可选地模拟终端里的会话经 hook 回报。
type fakeRexHost struct {
	mu       sync.Mutex
	calls    [][]string
	sessions []string
	stopped  bool
	onSpawn  func(argv []string, launchID string)
}

func (f *fakeRexHost) cli() (*relay.RexCLI, error) {
	return &relay.RexCLI{Bin: "/fake/rex", Server: "unix:///iso.sock", Run: f.run}, nil
}

func (f *fakeRexHost) run(ctx context.Context, bin string, args ...string) ([]byte, string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, args)
	f.mu.Unlock()
	i := slices.Index(args, "--timeout") + 2
	sub := args[i]
	argvAfter := func() ([]string, string) {
		k := slices.Index(args, "--")
		lid := ""
		for j, a := range args {
			if a == "--env" && strings.HasPrefix(args[j+1], relay.LaunchIDEnv+"=") {
				lid = strings.TrimPrefix(args[j+1], relay.LaunchIDEnv+"=")
			}
		}
		return args[k+1:], lid
	}
	switch sub {
	case "server":
		if f.stopped {
			return nil, "Error: rex server is not running", errors.New("exit 1")
		}
		return []byte(`{"rex_version":"1.0.1"}`), "", nil
	case "session":
		f.mu.Lock()
		defer f.mu.Unlock()
		var b strings.Builder
		b.WriteString(`{"sessions":[`)
		for j, s := range f.sessions {
			if j > 0 {
				b.WriteString(",")
			}
			b.WriteString(`{"session_id":"` + s + `"}`)
		}
		b.WriteString("]}")
		return []byte(b.String()), "", nil
	case "new":
		f.mu.Lock()
		id := "session:s" + string(rune('0'+len(f.sessions)))
		f.sessions = append(f.sessions, id)
		f.mu.Unlock()
		argv, lid := argvAfter()
		if f.onSpawn != nil {
			go f.onSpawn(argv, lid)
		}
		return []byte(`{"session_id":"` + id + `","initial_windows":[{"window_id":"window:w","block_ids":["block:b"]}]}`), "", nil
	case "window":
		sid := args[i+3]
		f.mu.Lock()
		ok := slices.Contains(f.sessions, sid)
		f.mu.Unlock()
		if !ok {
			return nil, "not a valid session ID", errors.New("exit 3")
		}
		argv, lid := argvAfter()
		if f.onSpawn != nil {
			go f.onSpawn(argv, lid)
		}
		return []byte(`{"window_id":"window:w2","block_ids":["block:b2"]}`), "", nil
	}
	return nil, "", errors.New("unexpected rex call")
}

func (f *fakeRexHost) count(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		i := slices.Index(c, "--timeout") + 2
		if c[i] == sub {
			n++
		}
	}
	return n
}

func postHook(t *testing.T, d *Daemon, tool, event, sid, cwd, launchID string) {
	t.Helper()
	req := protocol.HookRequest{Tool: tool, Event: event, Payload: map[string]any{"hook_event_name": event, "session_id": sid, "cwd": cwd, "source": "startup"}, Env: map[string]string{}}
	if launchID != "" {
		req.Env[relay.LaunchIDEnv] = launchID
		req.Env["REX_BLOCK"] = "block:b"
	}
	b, _ := json.Marshal(req)
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest("POST", "/hook", bytes.NewReader(b)))
}

func setupRexDaemon(t *testing.T) (*Daemon, *fakeRexHost, string) {
	t.Helper()
	d := makeTestDaemon(t, t.TempDir())
	f := &fakeRexHost{}
	d.SetRexForTest(f.cli, func(tool string) (string, error) { return "/fake/bin/" + tool, nil }, nil, nil)
	old := rexInitWait
	rexInitWait = 400 * time.Millisecond
	t.Cleanup(func() { rexInitWait = old })
	return d, f, t.TempDir()
}

func drainBound(t *testing.T, d *Daemon, within time.Duration) *protocol.LaunchBound {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case e := <-d.direct:
			if e.Type == protocol.MsgLaunchBound {
				return e.LaunchBound
			}
		case <-deadline:
			return nil
		}
	}
}

func TestRexLaunch_ClaudeBindsBeforeReturnAndReusesSession(t *testing.T) {
	d, f, ws := setupRexDaemon(t)
	f.onSpawn = func(argv []string, lid string) {
		sid := argv[slices.Index(argv, "--session-id")+1]
		// 子任务、其他工具、别的会话 ID 带着同一个标识回报：都不能对上
		postHook(t, d, protocol.ToolCodex, "SessionStart", "other", ws, lid)
		postHook(t, d, protocol.ToolClaude, "SessionStart", "11111111-0000-4000-8000-000000000000", ws, lid)
		time.Sleep(20 * time.Millisecond)
		postHook(t, d, protocol.ToolClaude, "SessionStart", sid, ws, lid)
	}
	prompt := "初始任务：\n-做 \"X\" $HOME"
	res := d.handleStartSession(protocol.StartSessionReq{ReqID: "r1", Tool: protocol.ToolClaude, Launch: protocol.LaunchRex, Role: "dev", ProjectID: "p1", ProjectName: "repo", Cwd: ws, Prompt: prompt})
	if !res.OK || res.Stage != protocol.StageOnline || res.Launch != protocol.LaunchRex || !strings.HasPrefix(res.SessionKey, "claude:") {
		t.Fatalf("unexpected %+v", res)
	}
	if strings.Contains(res.Terminal, "unix://") || strings.Contains(res.Terminal, "session:") {
		t.Fatalf("terminal display must not leak rex ids: %q", res.Terminal)
	}
	// 首条指令原样作为最后一个参数
	f.mu.Lock()
	first := f.calls[len(f.calls)-1]
	f.mu.Unlock()
	if first[len(first)-1] != prompt {
		t.Fatalf("prompt not passed verbatim: %q", first)
	}
	// 同一项目的第二个会话复用 session，开新窗口且不抢焦点
	f.onSpawn = nil
	res2 := d.handleStartSession(protocol.StartSessionReq{ReqID: "r2", Tool: protocol.ToolClaude, Launch: protocol.LaunchRex, Role: "reviewer", ProjectID: "p1", ProjectName: "repo", Cwd: ws, Prompt: "p", ReadOnly: true})
	if !res2.OK || res2.Stage != protocol.StageTerminal || res2.SessionKey == "" || res2.SessionKey == res.SessionKey {
		t.Fatalf("second start %+v", res2)
	}
	if f.count("new") != 1 || f.count("window") != 1 {
		t.Fatalf("want 1 new + 1 window, got new=%d window=%d", f.count("new"), f.count("window"))
	}
	// 用户关掉了 session：重新核对后新建，不接管别的
	f.mu.Lock()
	f.sessions = nil
	f.mu.Unlock()
	res3 := d.handleStartSession(protocol.StartSessionReq{ReqID: "r3", Tool: protocol.ToolClaude, Launch: protocol.LaunchRex, ProjectID: "p1", Cwd: ws, Prompt: "p"})
	if !res3.OK || f.count("new") != 2 {
		t.Fatalf("expected a fresh session, new=%d res=%+v", f.count("new"), res3)
	}
}

func TestRexLaunch_CodexLateBindAndGuards(t *testing.T) {
	d, f, ws := setupRexDaemon(t)
	var lidSeen string
	var mu sync.Mutex
	f.onSpawn = func(argv []string, lid string) {
		mu.Lock()
		lidSeen = lid
		mu.Unlock()
		if !slices.Contains(argv, "--no-daemon") || !slices.Contains(argv, "-C") || slices.Contains(argv, "exec") {
			t.Errorf("codex must start interactively in cwd: %q", argv)
		}
	}
	res := d.handleStartSession(protocol.StartSessionReq{ReqID: "c1", Tool: protocol.ToolCodex, Launch: protocol.LaunchRex, Role: "dev", ProjectID: "p2", Cwd: ws, Prompt: "work"})
	if !res.OK || res.Stage != protocol.StageTerminal || res.SessionKey != "" || res.LaunchID == "" {
		t.Fatalf("unexpected %+v", res)
	}
	mu.Lock()
	lid := lidSeen
	mu.Unlock()
	// 迟到的回报：补发 MsgLaunchBound，带上项目、身份与目录
	postHook(t, d, protocol.ToolCodex, "SessionStart", "thread-9", ws, lid)
	b := drainBound(t, d, 2*time.Second)
	if b == nil || !b.OK || b.SessionKey != "codex:thread-9" || b.ProjectID != "p2" || b.Role != "dev" || b.LaunchID != res.LaunchID {
		t.Fatalf("late bind %+v", b)
	}
	// 重复回报不再发
	postHook(t, d, protocol.ToolCodex, "SessionStart", "thread-10", ws, lid)
	if b2 := drainBound(t, d, 200*time.Millisecond); b2 != nil {
		t.Fatalf("duplicate bind sent %+v", b2)
	}

	// 目录不存在：不调用 rex，不会落到 home
	before := f.count("new") + f.count("window")
	bad := d.handleStartSession(protocol.StartSessionReq{ReqID: "c2", Tool: protocol.ToolCodex, Launch: protocol.LaunchRex, Cwd: ws + "/missing", Prompt: "p"})
	if bad.OK || f.count("new")+f.count("window") != before {
		t.Fatalf("missing cwd should fail before rex: %+v", bad)
	}
	// Rex 服务没运行：明确报错
	f.stopped = true
	st := d.handleStartSession(protocol.StartSessionReq{ReqID: "c3", Tool: protocol.ToolCodex, Launch: protocol.LaunchRex, Cwd: ws, Prompt: "p"})
	if st.OK || !strings.Contains(st.Error, "Rex") {
		t.Fatalf("stopped rex should fail: %+v", st)
	}
	f.stopped = false
	// Claude 只走 Rex；agy 不能走 Rex；不认识的运行方式拒绝
	for _, q := range []protocol.StartSessionReq{
		{ReqID: "x1", Tool: protocol.ToolClaude, Cwd: ws, Prompt: "p"},
		{ReqID: "x2", Tool: protocol.ToolAgy, Launch: protocol.LaunchRex, Cwd: ws, Prompt: "p"},
		{ReqID: "x3", Tool: protocol.ToolCodex, Launch: "tmux", Cwd: ws, Prompt: "p"},
	} {
		if r := d.handleStartSession(q); r.OK {
			t.Fatalf("%s should be refused", q.ReqID)
		}
	}
}

func TestRexLaunch_ConcurrentFirstCreateMerges(t *testing.T) {
	d, f, ws := setupRexDaemon(t)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := d.handleStartSession(protocol.StartSessionReq{ReqID: "k" + string(rune('0'+i)), Tool: protocol.ToolCodex, Launch: protocol.LaunchRex, ProjectID: "same", Cwd: ws, Prompt: "p", Role: "reviewer", ReadOnly: true})
			if !r.OK {
				t.Errorf("start %d: %+v", i, r)
			}
		}(i)
	}
	wg.Wait()
	if f.count("new") != 1 || f.count("window") != 2 {
		t.Fatalf("concurrent first create should merge: new=%d window=%d", f.count("new"), f.count("window"))
	}
}

func TestRexLaunch_StateSurvivesRestart(t *testing.T) {
	home := t.TempDir()
	d := makeTestDaemon(t, home)
	f := &fakeRexHost{}
	d.SetRexForTest(f.cli, func(tool string) (string, error) { return "/fake/bin/" + tool, nil }, nil, nil)
	old := rexInitWait
	rexInitWait = 100 * time.Millisecond
	defer func() { rexInitWait = old }()
	ws := t.TempDir()

	res := d.handleStartSession(protocol.StartSessionReq{ReqID: "s1", Tool: protocol.ToolCodex, Launch: protocol.LaunchRex, ProjectID: "p", Cwd: ws, Prompt: "p", Role: "dev"})
	if !res.OK {
		t.Fatal(res.Error)
	}
	// daemon 重启：先关闭旧进程句柄，开启记录从磁盘恢复，迟到的回报仍能对上
	_ = d.Close()
	d2 := makeTestDaemon(t, home)
	d2.SetRexForTest(f.cli, nil, nil, nil)
	postHook(t, d2, protocol.ToolCodex, "SessionStart", "late-1", ws, res.LaunchID)
	if b := drainBound(t, d2, 2*time.Second); b == nil || b.SessionKey != "codex:late-1" {
		t.Fatalf("restart bind %+v", b)
	}
}

func TestRexPendingWriterReplayAndAck(t *testing.T) {
	d, f, dir := setupRexDaemon(t)
	rexInitWait = 10 * time.Millisecond
	q := protocol.StartSessionReq{ReqID: "req-a", Tool: "codex", Role: "dev", Launch: protocol.LaunchRex, Cwd: dir, Prompt: "task"}
	res := d.handleStartSession(q)
	if !res.OK || !d.needIsolatedWorktree(q, dir) {
		t.Fatalf("pending writer lost: %+v", res)
	}
	again := d.handleStartSession(q)
	if !again.OK || res.LaunchID != again.LaunchID || f.count("new")+f.count("window") != 1 {
		t.Fatalf("replay: %+v", again)
	}
	postHook(t, d, "codex", "SessionStart", "wrong-dir", t.TempDir(), res.LaunchID)
	d.noteRexLaunchHook(protocol.HookRequest{Env: map[string]string{"KS_LAUNCH_ID": res.LaunchID, "REX_BLOCK": "block:other"}}, protocol.Event{Name: "SessionStart", Tool: "codex", SessionID: "wrong-block", Cwd: dir})
	postHook(t, d, "codex", "SessionStart", "right", dir, res.LaunchID)
	b := drainBound(t, d, time.Second)
	if b == nil || b.SessionKey != "codex:right" {
		t.Fatalf("wrong binding: %+v", b)
	}
	d.resendRexBinds()
	if b = drainBound(t, d, time.Second); b == nil || b.SessionKey != "codex:right" {
		t.Fatal("lost unacknowledged binding")
	}
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgLaunchAck, Ack: []string{res.LaunchID}})
	d.resendRexBinds()
	if drainBound(t, d, 30*time.Millisecond) != nil {
		t.Fatal("resent after ack")
	}
}

func TestRexTimeoutStillAcceptsLogin(t *testing.T) {
	d, _, dir := setupRexDaemon(t)
	l := &rexLaunch{LaunchID: "late", ReqID: "late", Tool: "codex", Cwd: dir, BlockID: "block:b", Created: time.Now().Add(-rexBindTimeout), returned: true, done: make(chan struct{})}
	d.rex.mu.Lock()
	d.rex.loadLocked()
	d.rex.state.Launches[l.LaunchID] = l
	d.rex.mu.Unlock()
	d.watchRexBind(l)
	if b := drainBound(t, d, time.Second); b == nil || b.Stage != protocol.StageNeedsUser {
		t.Fatal("missing timeout")
	}
	postHook(t, d, "codex", "SessionStart", "after-login", dir, l.LaunchID)
	if b := drainBound(t, d, time.Second); b == nil || !b.OK || b.SessionKey != "codex:after-login" {
		t.Fatalf("late login: %+v", b)
	}
}

func TestRexReplayAfterDaemonRestart(t *testing.T) {
	home := t.TempDir()
	f := &fakeRexHost{}
	old := rexInitWait
	rexInitWait = 10 * time.Millisecond
	defer func() { rexInitWait = old }()
	q := protocol.StartSessionReq{ReqID: "once", Tool: "codex", Role: "dev", Cwd: t.TempDir(), Prompt: "hello", Launch: protocol.LaunchRex}
	for range 2 {
		d := makeTestDaemon(t, home)
		d.SetRexForTest(f.cli, func(string) (string, error) { return "/fake/codex", nil }, nil, nil)
		if r := d.handleStartSession(q); !r.OK || r.Stage != protocol.StageTerminal {
			t.Fatalf("unexpected result %+v", r)
		}
		_ = d.Close()
	}
	if f.count("new") != 1 || f.count("window") != 0 {
		t.Fatal("duplicated across restart")
	}
}

func TestRexConcurrentReplay(t *testing.T) {
	d, f, dir := setupRexDaemon(t)
	rexInitWait = 30 * time.Millisecond
	req := protocol.StartSessionReq{ReqID: "same", Tool: "codex", Cwd: dir, Prompt: "test", Role: "dev", Launch: protocol.LaunchRex}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := d.handleStartSession(req)
			if !res.OK || res.LaunchID != "same" {
				t.Errorf("concurrent response %+v", res)
			}
		}()
	}
	wg.Wait()
	if f.count("new") != 1 || f.count("window") != 0 {
		t.Fatal("duplicated launch")
	}
}
