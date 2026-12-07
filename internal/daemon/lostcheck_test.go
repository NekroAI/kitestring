package daemon

import (
	"sort"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func drainDirect(d *Daemon) []protocol.Envelope {
	var out []protocol.Envelope
	for {
		select {
		case e := <-d.direct:
			out = append(out, e)
		default:
			return out
		}
	}
}

// R-674：设备重新连接后核对失联会话：进程已不在的补发结束（reason = lost_gone），还在的回 Hub，判断不了的不动。
func TestCheckLostEndsGoneKeepsAlive(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	defer d.q.close()
	d.direct = make(chan protocol.Envelope, 8)
	list := []protocol.SessionInstance{
		{Key: "agy:gone", Instance: "8787@Fri Oct 23 21:28:04 2026", Lost: true},
		{Key: "claude:alive", Instance: "5389@Sat Oct 24 16:16:30 2026", Lost: true},
		{Key: "claude:older", Instance: "8788@x", PrevInstance: "5389@Sat Oct 24 16:16:30 2026", Lost: true}, // 较早的终端还开着
		{Key: "codex:unknown", Lost: true},                                                                   // 没有实例记录：判断不了
		{Key: "claude:normal", Instance: "8789@y"},                                                           // 没失联：不归这里管
	}
	d.seedInstances(list)
	if !d.queueLostCheck(list) {
		t.Fatal("有失联会话时应排上核对")
	}
	alive := func(inst string) bool { return strings.HasPrefix(inst, "5389@") }
	// 核对前 checkInstances 不替失联会话补发 process_gone（原因要写成重连核对）
	d.checkInstances(alive)
	if got := sessionEnds(t, d); got["agy:gone"] != "" || got["claude:normal"] != "process_gone|8789@y" {
		t.Fatalf("核对前不该替失联会话补发结束：%v", got)
	}
	d.checkLost(alive)
	got := sessionEnds(t, d)
	if got["agy:gone"] != protocol.EndLostGone+"|8787@Fri Oct 23 21:28:04 2026" {
		t.Fatalf("进程已不在的失联会话应补发 lost_gone 结束：%v", got)
	}
	for _, k := range []string{"claude:alive", "claude:older", "codex:unknown"} {
		if _, ok := got[k]; ok {
			t.Fatalf("%s 不该被收掉：%v", k, got)
		}
	}
	env := drainDirect(d)
	if len(env) != 1 || env[0].Type != protocol.MsgLostAlive {
		t.Fatalf("应回一条 lost_alive：%+v", env)
	}
	keys := append([]string(nil), env[0].LostAlive...)
	sort.Strings(keys)
	if strings.Join(keys, ",") != "claude:alive,claude:older" {
		t.Fatalf("还在的会话：%v", keys)
	}
	if len(d.lostPending) != 0 {
		t.Fatalf("核对完应清空待核对：%v", d.lostPending)
	}
	// 收掉的不再由 checkInstances 重复补发 process_gone
	d.checkInstances(func(string) bool { return false })
	if g := sessionEnds(t, d); g["agy:gone"] != protocol.EndLostGone+"|8787@Fri Oct 23 21:28:04 2026" {
		t.Fatalf("不该重复补发：%v", g)
	}
}

// R-674：重启后接回的托管会话（旧实例的进程已不在，但托管进程在）按还在处理，不误收。
func TestCheckLostKeepsActiveManagedSession(t *testing.T) {
	home := t.TempDir()
	ws := t.TempDir()
	d := makeTestDaemon(t, home)
	defer func() {
		d.shutdownManagedSessions()
		_ = d.q.close()
	}()
	d.SetACPStarter(testDaemonACPStarter(t, "KS_TEST_DAEMON_ACP_SID=conv-lost"))
	res := d.handleStartSession(protocol.StartSessionReq{
		ReqID: "r-lost", Tool: protocol.ToolAgy, Role: "dev", Cwd: ws, Mode: "auto", Prompt: "stay alive",
	})
	if !res.OK {
		t.Fatalf("start failed: %+v", res)
	}
	drainDirect(d)
	list := []protocol.SessionInstance{{Key: res.SessionKey, Instance: "999999@old-start", Lost: true}}
	d.seedInstances(list)
	d.queueLostCheck(list)
	d.checkLost(func(string) bool { return false })
	evs, _, err := d.q.pending(100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Name == "SessionEnd" {
			t.Fatalf("托管中的会话不该被收掉：%+v", ev)
		}
	}
	var alive []string
	for _, e := range drainDirect(d) {
		if e.Type == protocol.MsgLostAlive {
			alive = append(alive, e.LostAlive...)
		}
	}
	if len(alive) != 1 || alive[0] != res.SessionKey {
		t.Fatalf("托管中的会话应回 lost_alive：%v", alive)
	}
}
