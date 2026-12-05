package hub

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func newAgyCLITestHub(t *testing.T) (*Hub, *store.Store, store.Device) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(context.Background(), "mac-r597", "tok-r597")
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.conns[dev.ID] = &deviceConn{dev: dev, helloSeen: true, caps: map[string]bool{protocol.CapKillSession: true}}
	h.mu.Unlock()
	return h, st, dev
}

func mustState(t *testing.T, st *store.Store, key, want string) store.Session {
	t.Helper()
	x, err := st.GetSession(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if x.State != want {
		t.Fatalf("%s 状态应为 %s，实际 %s", key, want, x.State)
	}
	return x
}

// R-597：agy 命令行在同一进程里接连换了多个会话，只有最新的算在这个进程上，最新那个可以远程结束；
// 旧会话迟到的事件不把它拉回；切回旧会话时对称处理。
func TestAgyCLISameProcessNewSessionEndsOlderOnes(t *testing.T) {
	h, st, dev := newAgyCLITestHub(t)
	ctx := context.Background()
	const inst = "73850@Thu Dec 3 15:58:00 2026"
	t0 := time.Now().UTC().Add(-time.Hour)
	n := 0
	send := func(sid, name string, at time.Time, mut ...func(*protocol.Event)) {
		t.Helper()
		n++
		ev := protocol.Event{ID: fmt.Sprintf("ev-%d", n), Time: at, Tool: protocol.ToolAgy, Client: "cli", Name: name, SessionID: sid, Cwd: "/repo", Instance: inst}
		if name == "UserPromptSubmit" {
			ev.Prompt = "继续"
		}
		for _, m := range mut {
			m(&ev)
		}
		if err := h.ingest(ctx, dev, ev); err != nil {
			t.Fatal(err)
		}
	}
	keys := []string{}
	for i := 0; i < 4; i++ {
		sid := fmt.Sprintf("conv-%d", i)
		at := t0.Add(time.Duration(i) * 10 * time.Minute)
		send(sid, "SessionStart", at)
		send(sid, "UserPromptSubmit", at.Add(time.Second))
		send(sid, "Stop", at.Add(2*time.Second))
		keys = append(keys, protocol.SessionKey(protocol.ToolAgy, sid))
	}
	latest := keys[len(keys)-1]
	for i, k := range keys[:len(keys)-1] {
		old := mustState(t, st, k, store.StateEnded)
		// 被换掉的时刻 = 下一个会话开始的时刻
		wantEnd := t0.Add(time.Duration(i+1) * 10 * time.Minute)
		if old.EndedAt == nil || !old.EndedAt.Equal(wantEnd) {
			t.Fatalf("%s 结束时间应为下一个会话开始的时刻 %v，实际 %v", k, wantEnd, old.EndedAt)
		}
	}
	mustState(t, st, latest, store.StateWaitReply)

	shared, err := st.ActiveInstanceSharing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(shared) != 0 {
		t.Fatalf("旧会话收掉后不应再算共享进程：%v", shared)
	}
	cur, _ := st.GetSession(ctx, latest)
	h.enrichSessionKillInfo(ctx, &cur)
	if !cur.RemoteKill || cur.RemoteKillReason != "" {
		t.Fatalf("最新的 agy 命令行会话应可远程结束：kill=%v reason=%q", cur.RemoteKill, cur.RemoteKillReason)
	}
	if len(sessionKillTargets(cur)) != 1 || sessionKillTargets(cur)[0].Pid != 73850 {
		t.Fatalf("结束目标应是当前会话所在进程：%+v", sessionKillTargets(cur))
	}

	// 接棒时旧会话的这一轮常在新会话开始后才结束：迟到的工具调用、Stop 不把它拉回
	lateAt := t0.Add(31 * time.Minute)
	send("conv-2", "PreToolUse", lateAt, func(e *protocol.Event) { e.ToolName = "run_command" })
	send("conv-2", "Stop", lateAt.Add(time.Second))
	mustState(t, st, keys[2], store.StateEnded)
	mustState(t, st, latest, store.StateWaitReply)

	// 切回旧会话（/resume 之类）：旧的恢复，刚才那个收掉
	back := t0.Add(40 * time.Minute)
	send("conv-1", "UserPromptSubmit", back)
	mustState(t, st, keys[1], store.StateRunning)
	ended := mustState(t, st, latest, store.StateEnded)
	if ended.EndedAt == nil || !ended.EndedAt.Equal(back) {
		t.Fatalf("切回旧会话时刚才那个应在切回时刻结束：%v", ended.EndedAt)
	}
	c1, _ := st.GetSession(ctx, keys[1])
	h.enrichSessionKillInfo(ctx, &c1)
	if !c1.RemoteKill {
		t.Fatalf("切回的会话应可远程结束：%q", c1.RemoteKillReason)
	}

	// 子任务（带 AgentID）的事件不算接手进程
	send("conv-1", "SubagentStart", back.Add(time.Second), func(e *protocol.Event) { e.AgentID = "child-1" })
	mustState(t, st, keys[1], store.StateRunning)
}

// R-597：只针对 agy 命令行；其他工具、agy 桌面版等一个进程承载多个会话的客户端，共享进程判定照旧，
// 且拒绝原因与「不支持」区分开。
func TestAgyCLISupersedeLeavesOtherClientsAlone(t *testing.T) {
	h, st, dev := newAgyCLITestHub(t)
	ctx := context.Background()
	t0 := time.Now().UTC().Add(-time.Hour)
	n := 0
	send := func(tool, client, sid, inst, name string, at time.Time) {
		t.Helper()
		n++
		if err := h.ingest(ctx, dev, protocol.Event{ID: fmt.Sprintf("ev-%d", n), Time: at, Tool: tool, Client: client, Name: name, SessionID: sid, Cwd: "/repo", Instance: inst, Prompt: "看看"}); err != nil {
			t.Fatal(err)
		}
	}
	// Codex 命令行两个会话挂在同一进程（如 app-server 误报为 cli 的情形）：都不收，仍按共享进程拒绝
	send(protocol.ToolCodex, "cli", "cx-1", "900@t", "SessionStart", t0)
	send(protocol.ToolCodex, "cli", "cx-1", "900@t", "UserPromptSubmit", t0.Add(time.Second))
	send(protocol.ToolCodex, "cli", "cx-2", "900@t", "SessionStart", t0.Add(time.Minute))
	send(protocol.ToolCodex, "cli", "cx-2", "900@t", "UserPromptSubmit", t0.Add(time.Minute+time.Second))
	mustState(t, st, "codex:cx-1", store.StateRunning)
	cx2 := mustState(t, st, "codex:cx-2", store.StateRunning)
	h.enrichSessionKillInfo(ctx, &cx2)
	if cx2.RemoteKill || cx2.RemoteKillReason != sharedProcessKillReason {
		t.Fatalf("共享进程应拒绝并写明原因：kill=%v reason=%q", cx2.RemoteKill, cx2.RemoteKillReason)
	}
	if sharedProcessKillReason == "该会话不支持远程结束" {
		t.Fatal("共享进程的拒绝原因应与「不支持」区分")
	}

	// agy 桌面版同一进程里多个会话：不收
	send(protocol.ToolAgy, "app", "app-1", "700@t", "SessionStart", t0)
	send(protocol.ToolAgy, "app", "app-1", "700@t", "UserPromptSubmit", t0.Add(time.Second))
	send(protocol.ToolAgy, "app", "app-2", "700@t", "SessionStart", t0.Add(time.Minute))
	send(protocol.ToolAgy, "app", "app-2", "700@t", "UserPromptSubmit", t0.Add(time.Minute+time.Second))
	mustState(t, st, "agy:app-1", store.StateRunning)
	mustState(t, st, "agy:app-2", store.StateRunning)

	// agy 命令行在别的进程里的会话不受影响
	send(protocol.ToolAgy, "cli", "cli-a", "100@t", "SessionStart", t0)
	send(protocol.ToolAgy, "cli", "cli-b", "200@t", "SessionStart", t0.Add(time.Minute))
	mustState(t, st, "agy:cli-a", store.StateIdle)
	mustState(t, st, "agy:cli-b", store.StateIdle)
}
