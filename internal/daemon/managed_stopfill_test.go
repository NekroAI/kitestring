package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// R-710：托管 agy 会话每轮 prompt 返回时，本轮 hub 没收到 Stop 就由 daemon 补发；收到了不重复。

func managedEvents(t *testing.T, d *Daemon, sid, name string) []protocol.Event {
	t.Helper()
	evs, _, err := d.q.pending(10000)
	if err != nil {
		t.Fatal(err)
	}
	var out []protocol.Event
	for _, ev := range evs {
		if ev.SessionID == sid && ev.Name == name {
			out = append(out, ev)
		}
	}
	return out
}

func postAgyHookStop(t *testing.T, d *Daemon, sid string) {
	t.Helper()
	body, _ := json.Marshal(protocol.HookRequest{Tool: protocol.ToolAgy, Event: "Stop", Payload: map[string]any{"conversationId": sid}})
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest("POST", "/hook", bytes.NewReader(body)))
	if rec.Code >= 300 {
		t.Fatalf("hook Stop 返回 %d：%s", rec.Code, rec.Body.String())
	}
}

func waitCond(t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("等不到%s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startStopFillSession(t *testing.T, d *Daemon, ws string, readOnly bool) string {
	t.Helper()
	mode := "auto"
	role := "dev"
	if readOnly {
		mode, role = "plan", "reviewer"
	}
	res := d.handleStartSession(protocol.StartSessionReq{ReqID: "sf", Tool: protocol.ToolAgy, Role: role, Cwd: ws, Mode: mode, ReadOnly: readOnly, Prompt: "work"})
	if !res.OK {
		t.Fatalf("start failed: %+v", res)
	}
	return res.SessionKey
}

func managedState(d *Daemon, key string) string {
	r, _ := d.q.managedGet(key)
	return r.State
}

// 只读会话的工具被拒后模型直接结束本轮、agy 不发 Stop hook：daemon 补发一条 Stop。
func TestManagedAgy_DeniedTurnFillsStop(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	d := makeTestDaemon(t, home)
	d.managedStopGrace = 100 * time.Millisecond
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-deny", "KS_TEST_DAEMON_ACP_ASK_EDIT=1"))
	startStopFillSession(t, d, ws, true)
	waitCond(t, "补发的 Stop", 5*time.Second, func() bool { return len(managedEvents(t, d, "conv-deny", "Stop")) > 0 })
	time.Sleep(300 * time.Millisecond)
	if n := len(managedEvents(t, d, "conv-deny", "Stop")); n != 1 {
		t.Fatalf("应只补发一条 Stop，得到 %d", n)
	}
}

// 正常结束：agy 的 Stop hook 先到（同步 hook，prompt 之后才返回），daemon 不再补发。
func TestManagedAgy_HookStopBeforeReturnNoDuplicate(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	gate := filepath.Join(ws, "gate")
	d := makeTestDaemon(t, home)
	d.managedStopGrace = 200 * time.Millisecond
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-hook1", "KS_TEST_DAEMON_ACP_WAIT_FILE="+gate))
	key := startStopFillSession(t, d, ws, false)
	waitCond(t, "首轮开始", 5*time.Second, func() bool { return managedState(d, key) == "running" })
	postAgyHookStop(t, d, "conv-hook1")
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitCond(t, "本轮结束", 5*time.Second, func() bool { return managedState(d, key) == "idle" })
	time.Sleep(500 * time.Millisecond)
	stops := managedEvents(t, d, "conv-hook1", "Stop")
	if len(stops) != 1 {
		t.Fatalf("hook 已发 Stop，不应再补发：得到 %d 条", len(stops))
	}
	if stops[0].LastReply == "本轮完成" {
		t.Fatal("这条 Stop 应来自 hook，而不是 daemon 补发")
	}
}

// 正常结束但 agy 没发 hook：补发的 Stop 带上本轮回复（hub 据此转发回复）。
func TestManagedAgy_NoHookFillsStopWithReply(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	gate := filepath.Join(ws, "gate")
	d := makeTestDaemon(t, home)
	d.managedStopGrace = 100 * time.Millisecond
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-nohook", "KS_TEST_DAEMON_ACP_WAIT_FILE="+gate))
	key := startStopFillSession(t, d, ws, false)
	waitCond(t, "首轮开始", 5*time.Second, func() bool { return managedState(d, key) == "running" })
	if len(managedEvents(t, d, "conv-nohook", "Stop")) != 0 {
		t.Fatal("本轮未结束不应有 Stop")
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitCond(t, "补发的 Stop", 5*time.Second, func() bool { return len(managedEvents(t, d, "conv-nohook", "Stop")) > 0 })
	time.Sleep(300 * time.Millisecond)
	stops := managedEvents(t, d, "conv-nohook", "Stop")
	if len(stops) != 1 || stops[0].LastReply != "本轮完成" || stops[0].Reply != "本轮完成" {
		t.Fatalf("应补发一条带回复的 Stop：%+v", stops)
	}
}

// hook Stop 晚于 prompt 返回（在宽限期内）也不重复：去重不依赖到达顺序。
func TestManagedAgy_HookStopAfterReturnNoDuplicate(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	gate := filepath.Join(ws, "gate")
	d := makeTestDaemon(t, home)
	d.managedStopGrace = 600 * time.Millisecond
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-hook2", "KS_TEST_DAEMON_ACP_WAIT_FILE="+gate))
	key := startStopFillSession(t, d, ws, false)
	waitCond(t, "首轮开始", 5*time.Second, func() bool { return managedState(d, key) == "running" })
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitCond(t, "本轮结束", 5*time.Second, func() bool { return managedState(d, key) == "idle" })
	postAgyHookStop(t, d, "conv-hook2")
	time.Sleep(900 * time.Millisecond)
	stops := managedEvents(t, d, "conv-hook2", "Stop")
	if len(stops) != 1 || stops[0].LastReply == "本轮完成" {
		t.Fatalf("hook Stop 晚到也只应有 hook 那一条 Stop：%+v", stops)
	}
}

// hook 在途（进门了还没处理完）时 prompt 返回：等它落定，上送了就不补发。
func TestManagedAgy_InflightHookStopNoDuplicate(t *testing.T) {
	d := &Daemon{sessions: map[string]*sessionInfo{}}
	key := protocol.SessionKey(protocol.ToolAgy, "conv-x")
	d.managedStopGrace = 50 * time.Millisecond
	d.managedStopMaxWait = 2 * time.Second
	base, _ := d.agyStopState(key)
	d.agyStopBegin(key)
	go func() {
		time.Sleep(300 * time.Millisecond)
		d.agyStopEnd(key, true)
	}()
	mp := &managedProc{sessionKey: key, acp: aliveACPForTest(t)}
	if !d.awaitAgyHookStop(mp, key, base) {
		t.Fatal("在途的 hook Stop 落定上送后不应再补发")
	}
	// 被拦下继续（未上送）的不算：宽限期过后应补发
	base, _ = d.agyStopState(key)
	d.agyStopBegin(key)
	d.agyStopEnd(key, false)
	if d.awaitAgyHookStop(mp, key, base) {
		t.Fatal("hook Stop 被拦下未上送，应补发")
	}
}

// stopReason=cancelled 保持原语义：照旧发一条 Stop（hub 据此收掉「运行中」）。
func TestManagedAgy_CancelledStillStops(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	d := makeTestDaemon(t, home)
	d.managedStopGrace = 100 * time.Millisecond
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-cancel", "KS_TEST_DAEMON_ACP_BLOCK=1"))
	key := startStopFillSession(t, d, ws, false)
	waitCond(t, "首轮开始", 5*time.Second, func() bool { return managedState(d, key) == "running" })
	d.handleCancelTurn(protocol.CancelTurnReq{SessionKey: key})
	waitCond(t, "取消后 Stop", 5*time.Second, func() bool { return len(managedEvents(t, d, "conv-cancel", "Stop")) > 0 })
	time.Sleep(400 * time.Millisecond)
	if n := len(managedEvents(t, d, "conv-cancel", "Stop")); n != 1 {
		t.Fatalf("取消本轮应只有一条 Stop：得到 %d 条", n)
	}
}

// prompt 出错但进程仍在：本轮已结束，补发 Stop。
func TestManagedAgy_PromptErrorAliveFillsStop(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	d := makeTestDaemon(t, home)
	d.managedStopGrace = 100 * time.Millisecond
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-err", "KS_TEST_DAEMON_ACP_ERR_ON_PROMPT=1"))
	startStopFillSession(t, d, ws, false)
	waitCond(t, "出错后补发 Stop", 5*time.Second, func() bool { return len(managedEvents(t, d, "conv-err", "Stop")) > 0 })
	time.Sleep(300 * time.Millisecond)
	if n := len(managedEvents(t, d, "conv-err", "Stop")); n != 1 {
		t.Fatalf("应只补发一条 Stop，得到 %d", n)
	}
}

// 进程在本轮中退出：照旧由 SessionEnd 收尾，不补发 Stop。
func TestManagedAgy_ProcessExitNoFilledStop(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	d := makeTestDaemon(t, home)
	d.managedStopGrace = 100 * time.Millisecond
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-exit", "KS_TEST_DAEMON_ACP_EXIT_ON_PROMPT=1"))
	key := startStopFillSession(t, d, ws, false)
	waitCond(t, "进程退出", 5*time.Second, func() bool {
		d.mu.Lock()
		mp := d.managed[key]
		d.mu.Unlock()
		if mp == nil {
			return true
		}
		mp.mu.Lock()
		defer mp.mu.Unlock()
		return mp.acp == nil || !mp.acp.Alive()
	})
	time.Sleep(500 * time.Millisecond)
	if n := len(managedEvents(t, d, "conv-exit", "Stop")); n != 0 {
		t.Fatalf("进程退出不应补发 Stop（由 SessionEnd 收尾）：得到 %d 条", n)
	}
}

// aliveACPForTest 起一个模拟 agy acp 进程，供只测等待逻辑的单测判断进程存活。
func aliveACPForTest(t *testing.T) *relay.ACPClient {
	t.Helper()
	ws := t.TempDir()
	acp, err := testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-alive")(context.Background(), relay.StartACPOpts{Cwd: ws})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = acp.Close() })
	return acp
}

// R-749：一次托管 prompt 里 agy 跑了多个回合（后台任务通知、ks wait 送来的消息都会开新回合），
// 前面回合上送过的 Stop 不能算作最后一个回合的结束；最后一个回合的 Stop 被拦下没上送时要补发。
func TestManagedAgy_EarlierRoundStopDoesNotSuppressFill(t *testing.T) {
	d := &Daemon{sessions: map[string]*sessionInfo{}}
	key := protocol.SessionKey(protocol.ToolAgy, "conv-rounds")
	d.managedStopGrace = 50 * time.Millisecond
	d.managedStopMaxWait = time.Second
	mp := &managedProc{sessionKey: key, acp: aliveACPForTest(t)}
	base, _ := d.agyStopState(key) // prompt 开始

	// 第一个回合：Stop 正常上送
	d.agyRoundBegin(key)
	d.agyStopBegin(key)
	d.agyStopEnd(key, true)
	// 第二个回合（如 ks wait 送来消息）：Stop 被拦下、没上送，随后 prompt 返回
	d.agyRoundBegin(key)
	d.agyStopBegin(key)
	d.agyStopEnd(key, false)
	if d.awaitAgyHookStop(mp, key, base) {
		t.Fatal("最后一个回合没上送 Stop，不能因前面回合的 Stop 而不补发")
	}

	// 最后一个回合的 Stop 已上送：不补发
	base, _ = d.agyStopState(key)
	d.agyRoundBegin(key)
	d.agyStopBegin(key)
	d.agyStopEnd(key, true)
	if !d.awaitAgyHookStop(mp, key, base) {
		t.Fatal("最后一个回合已上送 Stop，不应再补发")
	}
}

// R-749：agy 顶层的新回合（UserPromptSubmit）经 hook 进门时重算补发基准；子代理的不算。
func TestHandleHook_AgyUserPromptSubmitBeginsRound(t *testing.T) {
	home := t.TempDir()
	d := makeTestDaemon(t, home)
	defer func() { _ = d.q.close() }()
	sid := "conv-round-hook"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	d.agyStopEnd(key, true) // 之前已上送过一条 Stop
	body, _ := json.Marshal(protocol.HookRequest{Tool: protocol.ToolAgy, Event: "UserPromptSubmit", Payload: map[string]any{
		"session_id": sid, "hook_event_name": "UserPromptSubmit", "prompt": "继续",
	}})
	rec := httptest.NewRecorder()
	d.handleHook(rec, httptest.NewRequest("POST", "/hook", bytes.NewReader(body)))
	if rec.Code >= 300 {
		t.Fatalf("hook 返回 %d：%s", rec.Code, rec.Body.String())
	}
	if rb, ok := d.agyRoundStart(key); !ok || rb != 1 {
		t.Fatalf("新回合应记下当时的 Stop 计数 1，得到 %d（记过=%v）", rb, ok)
	}
}
