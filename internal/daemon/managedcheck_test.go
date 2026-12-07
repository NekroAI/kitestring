package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

func activeManagedKeys(d *Daemon) []string {
	var out []string
	for _, r := range d.q.managedListActive() {
		out = append(out, r.SessionKey)
	}
	sort.Strings(out)
	return out
}

// R-677 第 1 条：daemon 补发会话结束（托管进程已不在）时，本机托管记录一并标为结束，重启后不再接回；
// 不是托管会话的照常补发结束，不受影响。
func TestProcessGoneEndsManagedRecord(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	defer d.q.close()
	_ = d.q.managedUpsert(managedSessionRec{SessionKey: "agy:dead", Tool: protocol.ToolAgy, ConvID: "dead", State: "idle", UpdatedAt: time.Now()})
	_ = d.q.managedUpsert(managedSessionRec{SessionKey: "agy:alive", Tool: protocol.ToolAgy, ConvID: "alive", State: "idle", UpdatedAt: time.Now()})
	d.seedInstances([]protocol.SessionInstance{
		{Key: "agy:dead", Instance: "8787@gone"},
		{Key: "agy:alive", Instance: "5389@here"},
		{Key: "claude:plain", Instance: "8788@gone"},
	})
	d.checkInstances(func(inst string) bool { return inst == "5389@here" })
	got := sessionEnds(t, d)
	if got["agy:dead"] != "process_gone|8787@gone" || got["claude:plain"] != "process_gone|8788@gone" {
		t.Fatalf("进程不在的应补发结束：%v", got)
	}
	if _, ok := got["agy:alive"]; ok {
		t.Fatalf("进程还在的不该结束：%v", got)
	}
	if keys := activeManagedKeys(d); len(keys) != 1 || keys[0] != "agy:alive" {
		t.Fatalf("补发结束的托管记录应标为结束，只剩 agy:alive：%v", keys)
	}
}

// R-677 第 1 条（失联核对）：核对已不在补发 lost_gone 时，托管记录同样标为结束。
func TestLostGoneEndsManagedRecord(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	defer d.q.close()
	d.direct = make(chan protocol.Envelope, 8)
	_ = d.q.managedUpsert(managedSessionRec{SessionKey: "agy:lost", Tool: protocol.ToolAgy, ConvID: "lost", State: "idle", UpdatedAt: time.Now()})
	list := []protocol.SessionInstance{{Key: "agy:lost", Instance: "8787@gone", Lost: true}}
	d.seedInstances(list)
	d.queueLostCheck(list)
	d.checkLost(func(string) bool { return false })
	if got := sessionEnds(t, d); got["agy:lost"] != protocol.EndLostGone+"|8787@gone" {
		t.Fatalf("应补发 lost_gone：%v", got)
	}
	if keys := activeManagedKeys(d); len(keys) != 0 {
		t.Fatalf("托管记录应标为结束：%v", keys)
	}
}

// R-677 第 3 条（防误收）：重启后正在接回托管会话时，定时核对不按旧进程号替它补发结束；接回做完后才照常核对。
func TestCheckInstancesWaitsForRecovery(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	defer d.q.close()
	d.recovered = make(chan struct{})
	_ = d.q.managedUpsert(managedSessionRec{SessionKey: "agy:resuming", Tool: protocol.ToolAgy, ConvID: "resuming", State: "idle", UpdatedAt: time.Now()})
	d.noteRecoverKeys(d.q.managedListActive())
	d.seedInstances([]protocol.SessionInstance{{Key: "agy:resuming", Instance: "8787@old"}})
	dead := func(string) bool { return false }
	d.checkInstances(dead)
	if got := sessionEnds(t, d); len(got) != 0 {
		t.Fatalf("接回没做完不该替正在接回的托管会话补发结束：%v", got)
	}
	if keys := activeManagedKeys(d); len(keys) != 1 {
		t.Fatalf("托管记录不该被标结束：%v", keys)
	}
	d.markRecovered() // 接回失败（没有托管中的进程），之后照常按进程不在收掉
	d.checkInstances(dead)
	if got := sessionEnds(t, d); got["agy:resuming"] != "process_gone|8787@old" {
		t.Fatalf("接回做完后进程不在应补发结束：%v", got)
	}
}

// R-677 第 2、3 条：Hub 已记为结束的托管会话被重启接回后收掉（只关会话自己的进程、标结束、时间线补一条原因），
// 正在跑的照常接回；本次运行新开的、Hub 没回的都不动；再重启只接回仍在跑的。
func TestRecoveredManagedEndedOnHubAreReaped(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	starter := func(t *testing.T) func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
		return func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error) {
			sid := opts.ResumeSessionID
			if sid == "" {
				sid = filepath.Base(opts.Cwd)
			}
			return testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID="+sid)(ctx, opts)
		}
	}
	dirFor := func(name string) string {
		p := filepath.Join(ws, name)
		_ = os.MkdirAll(p, 0o755)
		return p
	}

	// 启动 1：开两个托管会话，ended-on-hub（Hub 上已结束）和 running（正常在跑）
	d1 := makeTestDaemon(t, home)
	d1.SetACPStarter(starter(t))
	for _, name := range []string{"ended-on-hub", "running"} {
		res := d1.handleStartSession(protocol.StartSessionReq{ReqID: name, Tool: protocol.ToolAgy, Role: "dev", Cwd: dirFor(name), Mode: "auto"})
		if !res.OK || res.SessionKey != "agy:"+name {
			t.Fatalf("开会话 %s：%+v", name, res)
		}
	}
	time.Sleep(300 * time.Millisecond)
	d1.shutdownManagedSessions()
	_ = d1.q.close()

	// 启动 2：后台服务重启，两个都接回
	d2 := makeTestDaemon(t, home)
	d2.SetACPStarter(starter(t))
	d2.direct = make(chan protocol.Envelope, 8)
	d2.noteRecoverKeys(d2.q.managedListActive())
	d2.recoverManagedSessions(context.Background())
	d2.markRecovered()
	if !d2.hasActiveManaged("agy:ended-on-hub") || !d2.hasActiveManaged("agy:running") {
		t.Fatal("重启后两个托管会话都应接回")
	}
	// 本次运行新开的会话：不归重启接回的那批
	res := d2.handleStartSession(protocol.StartSessionReq{ReqID: "fresh", Tool: protocol.ToolAgy, Role: "dev", Cwd: dirFor("fresh"), Mode: "auto"})
	if !res.OK {
		t.Fatalf("新开会话：%+v", res)
	}
	time.Sleep(200 * time.Millisecond)

	// 连上 Hub：请 Hub 核对接回的那批（不含新开的）
	d2.checkManagedAfterRecover(context.Background())
	env := drainDirect(d2)
	if len(env) != 1 || env[0].Type != protocol.MsgManagedCheck {
		t.Fatalf("应发一条 managed_check：%+v", env)
	}
	asked := append([]string(nil), env[0].ManagedKeys...)
	sort.Strings(asked)
	if len(asked) != 2 || asked[0] != "agy:ended-on-hub" || asked[1] != "agy:running" {
		t.Fatalf("只请 Hub 核对重启接回的：%v", asked)
	}

	// Hub 回 ended-on-hub 已结束（即使 Hub 误把 fresh 也写进来，新开的也不收）
	d2.handleManagedEnded([]string{"agy:ended-on-hub", "agy:fresh"})
	if d2.hasActiveManaged("agy:ended-on-hub") {
		t.Fatal("Hub 已记为结束的接回会话应被关掉")
	}
	if !d2.hasActiveManaged("agy:running") || !d2.hasActiveManaged("agy:fresh") {
		t.Fatal("正在跑的、新开的托管会话不该被收")
	}
	if got := sessionEnds(t, d2); got["agy:ended-on-hub"] != protocol.EndManagedReaped+"|" || len(got) != 1 {
		t.Fatalf("关掉后补发一条 managed_reaped 写明原因：%v", got)
	}
	if keys := activeManagedKeys(d2); len(keys) != 2 || keys[0] != "agy:fresh" || keys[1] != "agy:running" {
		t.Fatalf("托管记录：ended-on-hub 应标结束，其余照旧：%v", keys)
	}
	// 再收到一次（重连重复回执）不重复补发
	d2.handleManagedEnded([]string{"agy:ended-on-hub"})
	if evs, _, _ := d2.q.pending(100); countEnds(evs, "agy:ended-on-hub") != 1 {
		t.Fatal("重复回执不该重复补发结束")
	}
	d2.shutdownManagedSessions()
	_ = d2.q.close()

	// 启动 3：再重启只接回仍在跑的
	d3 := makeTestDaemon(t, home)
	d3.SetACPStarter(starter(t))
	d3.recoverManagedSessions(context.Background())
	defer func() {
		d3.shutdownManagedSessions()
		_ = d3.q.close()
	}()
	if d3.hasActiveManaged("agy:ended-on-hub") {
		t.Fatal("已收掉的会话再重启不该接回")
	}
	if !d3.hasActiveManaged("agy:running") || !d3.hasActiveManaged("agy:fresh") {
		t.Fatal("正在跑的托管会话重启后应照常接回")
	}
}

func countEnds(evs []protocol.Event, key string) int {
	n := 0
	for _, e := range evs {
		if e.Name == "SessionEnd" && protocol.SessionKey(e.Tool, e.SessionID) == key {
			n++
		}
	}
	return n
}
