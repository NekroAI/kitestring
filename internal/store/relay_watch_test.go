package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-736：换班把旧会话的需求订阅（含档位）与退订复制给接班会话，不覆盖接班会话已有的设置。
func TestCompleteRelayHandoffCopiesWatches(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dev, err := st.CreateDevice(ctx, "mac", "tok-hash")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/repo/kitestring", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	oldKey, newKey := "agy:old-736", "agy:new-736"
	for _, s := range []Session{
		{Key: oldKey, Tool: protocol.ToolAgy, SessionID: "old-736", DeviceID: dev.ID, ProjectID: projID, Cwd: "/repo/kitestring", State: StateParked, StartedAt: now, StateSince: now, LastActiveAt: now},
		{Key: newKey, Tool: protocol.ToolAgy, SessionID: "new-736", DeviceID: dev.ID, ProjectID: projID, Cwd: "/repo/kitestring", State: StateRunning, StartedAt: now, StateSince: now, LastActiveAt: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(title, status string) Requirement {
		r, err := st.CreateRequirement(ctx, Requirement{ProjectID: projID, Title: title, Status: status})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	rAction := mk("只收要动手的", ReqInProgress)
	rLinkedOff := mk("关联后退订", ReqInProgress)
	rKeep := mk("接班会话自己的设置", ReqInProgress)
	rDone := mk("已完成", ReqDone)
	if err := st.LinkSession(ctx, rLinkedOff.ID, oldKey); err != nil {
		t.Fatal(err)
	}
	mustWatch := func(reqID, key, mode string, off bool) {
		if _, err := st.SetWatch(ctx, reqID, key, mode, off); err != nil {
			t.Fatal(err)
		}
	}
	mustWatch(rAction.ID, oldKey, WatchAction, false)
	mustWatch(rLinkedOff.ID, oldKey, "", true)
	mustWatch(rKeep.ID, oldKey, WatchAll, false)
	mustWatch(rKeep.ID, newKey, WatchAction, false)
	mustWatch(rDone.ID, oldKey, WatchAll, false)

	hd, _, err := st.CreateRelayHandoff(ctx, RelayHandoff{ProjectID: projID, FromSession: oldKey, ExpiresAt: now.Add(3 * time.Minute)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompleteRelayHandoff(ctx, hd.Code, newKey, "", "", protocol.ToolAgy, now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	// 重复接棒不报错
	if res, err := st.CompleteRelayHandoff(ctx, hd.Code, newKey, "", "", protocol.ToolAgy, now.Add(6*time.Second)); err != nil || !res.AlreadyTaken {
		t.Fatalf("重复接棒应幂等: %+v err=%v", res, err)
	}

	// 单独订阅带档位转过来
	if w, ok, err := st.WatchOf(ctx, rAction.ID, newKey); err != nil || !ok || w.Mode != WatchAction || w.Off {
		t.Fatalf("单独订阅应转给接班会话并保留档位: %+v ok=%v err=%v", w, ok, err)
	}
	// 退订转过来（接班会话同样关联了该需求，退订优先）
	if w, ok, err := st.WatchOf(ctx, rLinkedOff.ID, newKey); err != nil || ok || !w.Off {
		t.Fatalf("退订应转给接班会话: %+v ok=%v err=%v", w, ok, err)
	}
	// 接班会话已有设置不被覆盖
	if w, _, err := st.WatchOf(ctx, rKeep.ID, newKey); err != nil || w.Mode != WatchAction {
		t.Fatalf("接班会话已有设置不应被覆盖: %+v err=%v", w, err)
	}
	// 已完成需求的订阅不复制
	var n int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM req_watches WHERE requirement_id = ? AND session_key = ?`, rDone.ID, newKey).Scan(&n); err != nil || n != 0 {
		t.Fatalf("已完成需求的订阅不应复制: n=%d err=%v", n, err)
	}
	// Watchers 含接班会话、不含旧会话
	has := func(reqID, key string) bool {
		ws, err := st.Watchers(ctx, reqID)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range ws {
			if w.SessionKey == key {
				return true
			}
		}
		return false
	}
	if !has(rAction.ID, newKey) || has(rAction.ID, oldKey) {
		t.Fatalf("Watchers 应含接班会话且不含旧会话")
	}
	if has(rLinkedOff.ID, newKey) {
		t.Fatalf("退订过的需求 Watchers 不应含接班会话")
	}
}
