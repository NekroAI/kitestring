package hub

import (
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-677：daemon 重启接回托管会话后请 Hub 核对，Hub 只回其中明确记为已结束、且属于这台设备的；
// 没有记录、还没结束、别的设备的都不回。daemon 关掉后补发的 SessionEnd（managed_reaped）不改原结束时间，时间线写明原因。
func TestManagedCheckRepliesOnlyEnded(t *testing.T) {
	e := newShareEnv(t)
	dev, err := e.h.store.CreateDevice(e.ctx, "win", HashToken("tok-win"))
	if err != nil {
		t.Fatal(err)
	}
	other, err := e.h.store.CreateDevice(e.ctx, "linux-r677", HashToken("tok-r677"))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Add(-time.Hour)
	ev := func(sid, name string, at time.Time) protocol.Event {
		return protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: name, Time: at}
	}
	for _, x := range []protocol.Event{
		ev("ended", "UserPromptSubmit", t0),
		ev("ended", "SessionEnd", t0.Add(time.Minute)),
		ev("running", "UserPromptSubmit", t0),
	} {
		if err := e.h.ingest(e.ctx, dev, x); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []protocol.Event{ev("elsewhere", "UserPromptSubmit", t0), ev("elsewhere", "SessionEnd", t0.Add(time.Minute))} {
		if err := e.h.ingest(e.ctx, other, x); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := e.h.store.GetSession(e.ctx, "agy:ended")
	if before.State != store.StateEnded || before.EndedAt == nil {
		t.Fatalf("前提：agy:ended 应已结束：%s", before.State)
	}

	c := &deviceConn{dev: dev, out: make(chan protocol.Envelope, 16), done: make(chan struct{})}
	e.h.handleDeviceMsg(e.ctx, c, protocol.Envelope{Type: protocol.MsgManagedCheck, ManagedKeys: []string{"agy:ended", "agy:running", "agy:elsewhere", "agy:nohub"}})
	var reply *protocol.Envelope
	for len(c.out) > 0 {
		if m := <-c.out; m.Type == protocol.MsgManagedEnded {
			reply = &m
		}
	}
	if reply == nil || len(reply.ManagedKeys) != 1 || reply.ManagedKeys[0] != "agy:ended" {
		t.Fatalf("只应回明确已结束且属于本设备的：%+v", reply)
	}

	// daemon 关掉接回的进程后补发 managed_reaped：结束时间不变，时间线写明原因
	end := ev("ended", "SessionEnd", time.Now().UTC())
	end.Reason = protocol.EndManagedReaped
	e.h.handleDeviceMsg(e.ctx, c, protocol.Envelope{Type: protocol.MsgEvents, Events: []protocol.Event{end}})
	after, _ := e.h.store.GetSession(e.ctx, "agy:ended")
	if after.State != store.StateEnded || after.EndedAt == nil || !after.EndedAt.Equal(*before.EndedAt) {
		t.Fatalf("已结束的会话不该改结束时间：%v → %v", before.EndedAt, after.EndedAt)
	}
	out, err := e.h.sessionTurns(e.ctx, "agy:ended", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tn := range out.Body.Turns {
		for _, it := range append(append([]TurnItem{}, tn.Items...), tn.After...) {
			if it.Kind == ItemEnded && it.Via == protocol.EndManagedReaped {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("时间线应写明关闭原因：%+v", out.Body.Turns)
	}
}
