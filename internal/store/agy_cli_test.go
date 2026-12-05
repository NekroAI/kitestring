package store

import (
	"context"
	"testing"
	"time"
)

// R-597：历史上堆在同一 agy 命令行进程里的旧会话，每次启动按同一规则收掉，只留最近活跃的一条；重复跑结果不变；不碰其他工具 / 客户端。
func TestEndStaleAgyCLISessionsIdempotent(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	dev, err := s.CreateDevice(ctx, "mac-r597", "tok")
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	save := func(key, tool, client, inst string, active time.Duration, mut ...func(*Session)) {
		t.Helper()
		x := Session{Key: key, Tool: tool, SessionID: key, DeviceID: dev.ID, Client: client, State: StateWaitReply, Instance: inst,
			StartedAt: t0, LastActiveAt: t0.Add(active), StateSince: t0.Add(active)}
		for _, m := range mut {
			m(&x)
		}
		if err := s.SaveSession(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	const inst = "73850@t"
	save("agy:old-1", "agy", "cli", inst, time.Hour)
	save("agy:old-2", "agy", "cli", inst, 2*time.Hour)
	save("agy:cur", "agy", "cli", inst, 30*time.Hour)
	save("agy:other-proc", "agy", "cli", "1@t", time.Hour)
	save("agy:twoterm", "agy", "cli", inst, 3*time.Hour, func(x *Session) { x.PrevInstance = "2@t" }) // 还在别的终端开着：不动
	save("agy:bg", "agy", "cli", inst, 4*time.Hour, func(x *Session) { x.Background = true })
	save("agy:app-1", "agy", "app", "9@t", time.Hour)
	save("agy:app-2", "agy", "app", "9@t", 2*time.Hour)
	save("codex:a", "codex", "cli", "8@t", time.Hour)
	save("codex:b", "codex", "cli", "8@t", 2*time.Hour)

	ended, err := s.EndStaleAgyCLISessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ended) != 2 {
		t.Fatalf("应只收掉 2 条旧 agy 命令行会话，实际 %v", ended)
	}
	want := map[string]string{
		"agy:old-1": StateEnded, "agy:old-2": StateEnded, "agy:cur": StateWaitReply, "agy:other-proc": StateWaitReply,
		"agy:twoterm": StateWaitReply, "agy:app-1": StateWaitReply, "agy:app-2": StateWaitReply, "codex:a": StateWaitReply, "codex:b": StateWaitReply,
	}
	for k, w := range want {
		x, err := s.GetSession(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		if x.State != w {
			t.Fatalf("%s 状态应为 %s，实际 %s", k, w, x.State)
		}
	}
	old1, _ := s.GetSession(ctx, "agy:old-1")
	if old1.EndedAt == nil || !old1.EndedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("结束时间应取最后活跃时间：%v", old1.EndedAt)
	}
	again, err := s.EndStaleAgyCLISessions(ctx)
	if err != nil || len(again) != 0 {
		t.Fatalf("重复跑应不再收任何会话：%v %v", again, err)
	}
}
