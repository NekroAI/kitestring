package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestKeepOnline(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()

	dev, err := st.CreateDevice(ctx, "mac", "tok-hash")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	mk := func(key, state string) {
		t.Helper()
		if err := st.SaveSession(ctx, Session{
			Key: key, Tool: "claude", SessionID: key, DeviceID: dev.ID,
			State: state, StartedAt: now, LastActiveAt: now, StateSince: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mk("claude:s1", StateParked)
	mk("claude:s2", StateWaitReply)
	mk("claude:ended", StateEnded)

	// 1. 首次锁定
	u1, err := st.ExtendKeepOnline(ctx, "claude:s1", 2*time.Hour, false, now)
	if err != nil {
		t.Fatal(err)
	}
	want1 := now.Add(2 * time.Hour)
	if !u1.Equal(want1) {
		t.Fatalf("首次锁定截止时间 = %v，应为 %v", u1, want1)
	}
	got, err := st.GetSession(ctx, "claude:s1")
	if err != nil {
		t.Fatal(err)
	}
	if got.KeepOnlineUntil == nil || !got.KeepOnlineUntil.Equal(want1) || !got.KeepOnlineActive(now) {
		t.Fatalf("读取的 KeepOnlineUntil 不对：%v", got.KeepOnlineUntil)
	}

	// 2. 已锁定时续期：在当前截止时间基础上顺延
	u2, err := st.ExtendKeepOnline(ctx, "claude:s1", 4*time.Hour, true, now.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want2 := want1.Add(4 * time.Hour)
	if !u2.Equal(want2) {
		t.Fatalf("续期后截止时间 = %v，应为 %v", u2, want2)
	}

	// 3. 过期后续期：从当前时间起算，不从过去时间顺延
	afterExpire := want2.Add(time.Hour)
	u3, err := st.ExtendKeepOnline(ctx, "claude:s1", 2*time.Hour, true, afterExpire)
	if err != nil {
		t.Fatal(err)
	}
	want3 := afterExpire.Add(2 * time.Hour)
	if !u3.Equal(want3) {
		t.Fatalf("过期后续期应从 now 起算：%v，应为 %v", u3, want3)
	}

	// 4. KeepOnlineForDevice 仅返回未过期、未结束且未停下的会话
	past := now.Add(-time.Minute)
	if err := st.SetKeepOnline(ctx, "claude:s2", &past); err != nil {
		t.Fatal(err)
	}
	future := afterExpire.Add(5 * time.Hour)
	if err := st.SetKeepOnline(ctx, "claude:ended", &future); err != nil {
		t.Fatal(err)
	}
	active, err := st.KeepOnlineForDevice(ctx, dev.ID, afterExpire)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || !active["claude:s1"].Equal(want3) {
		t.Fatalf("KeepOnlineForDevice 应只包含 claude:s1：%v", active)
	}

	// 5. SetStopped 自动清除 keep_online_until
	changed, err := st.SetStopped(ctx, "claude:s1", afterExpire)
	if err != nil || !changed {
		t.Fatalf("SetStopped 失败：changed=%v err=%v", changed, err)
	}
	got, err = st.GetSession(ctx, "claude:s1")
	if err != nil {
		t.Fatal(err)
	}
	if got.KeepOnlineUntil != nil {
		t.Fatalf("停下会话应自动清除 keep_online_until：%v", got.KeepOnlineUntil)
	}
	active, err = st.KeepOnlineForDevice(ctx, dev.ID, afterExpire)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("停下后设备锁定集合应为空：%v", active)
	}

	// 6. SetKeepOnline 传 nil 清除；不存在的会话返回 ErrNotFound
	if err := st.SetKeepOnline(ctx, "claude:s2", &future); err != nil {
		t.Fatal(err)
	}
	if err := st.SetKeepOnline(ctx, "claude:s2", nil); err != nil {
		t.Fatal(err)
	}
	got2, err := st.GetSession(ctx, "claude:s2")
	if err != nil {
		t.Fatal(err)
	}
	if got2.KeepOnlineUntil != nil {
		t.Fatalf("取消后 KeepOnlineUntil 应为 nil：%v", got2.KeepOnlineUntil)
	}
	if err := st.SetKeepOnline(ctx, "claude:missing", &future); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的会话应返回 ErrNotFound：%v", err)
	}
	if _, err := st.ExtendKeepOnline(ctx, "claude:missing", time.Hour, false, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的会话 ExtendKeepOnline 应返回 ErrNotFound：%v", err)
	}
}
