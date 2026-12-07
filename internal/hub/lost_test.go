package hub

import (
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-674：设备断开超时后会话标为失联；重新连接时 Hub 随实例下发失联标记，
// daemon 核对后：已不在的补发 SessionEnd（lost_gone）收为已结束并在时间线写明原因，还在的恢复成失联前的状态，判断不了的保持失联。
func TestReconnectReconcilesLostSessions(t *testing.T) {
	e := newShareEnv(t)
	dev, err := e.h.store.CreateDevice(e.ctx, "win", HashToken("tok-win"))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Add(-time.Hour)
	ev := func(sid, name, inst string, at time.Time) protocol.Event {
		return protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: name, Instance: inst, Time: at}
	}
	for _, x := range []protocol.Event{
		ev("gone", "UserPromptSubmit", "11@a", t0),
		ev("gone", "Stop", "11@a", t0.Add(time.Minute)),
		ev("alive", "UserPromptSubmit", "22@b", t0),
		ev("alive", "Stop", "22@b", t0.Add(time.Minute)),
		ev("unknown", "UserPromptSubmit", "", t0),
		ev("unknown", "Stop", "", t0.Add(time.Minute)),
	} {
		if err := e.h.ingest(e.ctx, dev, x); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := e.h.store.GetSession(e.ctx, "agy:alive")
	keys, err := e.h.store.MarkDeviceLost(e.ctx, dev.ID)
	if err != nil || len(keys) != 3 {
		t.Fatalf("应标 3 条失联：%v %v", keys, err)
	}
	// 失联的会话在团队会话列表上写「失联」，和会话卡一致（不写「已结束」）
	lost, _ := e.h.store.GetSession(e.ctx, "agy:alive")
	if r := e.h.toRosterEntry(lost, "", time.Now(), 0); r.StatusLabel != "失联" || r.Status != store.AvailOffline {
		t.Fatalf("失联会话的状态标签：%q %q", r.Status, r.StatusLabel)
	}

	// 重新连接：下发的实例带失联标记（没有实例的失联会话也下发）
	c := &deviceConn{dev: dev, out: make(chan protocol.Envelope, 16), done: make(chan struct{})}
	e.h.mu.Lock()
	e.h.conns[dev.ID] = c
	e.h.mu.Unlock()
	e.h.pushInstances(e.ctx, dev.ID)
	var sent []protocol.SessionInstance
	for len(c.out) > 0 {
		if m := <-c.out; m.Type == protocol.MsgSessions {
			sent = m.Sessions
		}
	}
	flag := map[string]bool{}
	for _, x := range sent {
		flag[x.Key] = x.Lost
	}
	if len(flag) != 3 || !flag["agy:gone"] || !flag["agy:alive"] || !flag["agy:unknown"] {
		t.Fatalf("下发的失联标记：%+v", sent)
	}

	// daemon 核对结果：gone 补发结束，alive 回还在，unknown 不回
	end := ev("gone", "SessionEnd", "11@a", time.Now().UTC())
	end.Reason = protocol.EndLostGone
	e.h.handleDeviceMsg(e.ctx, c, protocol.Envelope{Type: protocol.MsgEvents, Events: []protocol.Event{end}})
	e.h.handleDeviceMsg(e.ctx, c, protocol.Envelope{Type: protocol.MsgLostAlive, LostAlive: []string{"agy:alive"}})

	g, _ := e.h.store.GetSession(e.ctx, "agy:gone")
	if g.State != store.StateEnded || g.EndedAt == nil {
		t.Fatalf("已不在的失联会话应记为已结束：%s", g.State)
	}
	a, _ := e.h.store.GetSession(e.ctx, "agy:alive")
	if a.State != before.State || a.State == store.StateLost {
		t.Fatalf("还在的会话应恢复成失联前的状态 %s，得到 %s", before.State, a.State)
	}
	if r := e.h.toRosterEntry(a, "", time.Now(), 0); r.StatusLabel == "失联" || r.StatusLabel == "已结束" {
		t.Fatalf("恢复后的状态标签：%q", r.StatusLabel)
	}
	u, _ := e.h.store.GetSession(e.ctx, "agy:unknown")
	if u.State != store.StateLost {
		t.Fatalf("判断不了的会话应保持失联：%s", u.State)
	}

	// 时间线写明原因
	out, err := e.h.sessionTurns(e.ctx, "agy:gone", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tn := range out.Body.Turns {
		for _, it := range append(append([]TurnItem{}, tn.Items...), tn.After...) {
			if it.Kind == ItemEnded && it.Via == protocol.EndLostGone {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("时间线应有会话结束及原因：%+v", out.Body.Turns)
	}

	// 已恢复的会话再收到迟到的还在回执不会被改；再次失联、核对还在照样恢复
	if _, err := e.h.store.MarkDeviceLost(e.ctx, dev.ID); err != nil {
		t.Fatal(err)
	}
	e.h.handleDeviceMsg(e.ctx, c, protocol.Envelope{Type: protocol.MsgLostAlive, LostAlive: []string{"agy:alive", "agy:gone"}})
	if a2, _ := e.h.store.GetSession(e.ctx, "agy:alive"); a2.State != before.State {
		t.Fatalf("第二次断开重连仍在，应恢复：%s", a2.State)
	}
	if g2, _ := e.h.store.GetSession(e.ctx, "agy:gone"); g2.State != store.StateEnded {
		t.Fatalf("已结束的不该被恢复：%s", g2.State)
	}
}
