package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// token 用量（R-206）：daemon 重发同一格（累计值）覆盖而不是相加；小时级由分钟重新求和；太早的不收；按档位读回。
func TestApplyUsageIdempotentAndHourly(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now()
	h := unixMinute(now)/60*60 - 60 // 上一个整点
	u := func(m int64, in, cr int64, n int) protocol.UsageMinute {
		return protocol.UsageMinute{Key: "claude:s", Model: "claude-opus-5-5", Minute: m, Input: in, CacheW: 100, CacheW1h: 100, CacheR: cr, Output: 10, Requests: n}
	}
	if _, _, err := st.ApplyUsage(ctx, []protocol.UsageMinute{u(h+1, 5, 1000, 1), u(h+2, 7, 2000, 1)}, []protocol.ColdStart{{Key: "claude:s", At: (h + 1) * 60000, Tokens: 20000, Cause: protocol.ColdIdle, IdleMin: 12}}, now); err != nil {
		t.Fatal(err)
	}
	// 同一格重发（又多了一条回复）：覆盖
	mins, colds, err := st.ApplyUsage(ctx, []protocol.UsageMinute{u(h+2, 9, 5000, 2), u(unixMinute(now.Add(-LaneKeep))-10, 1, 1, 1)},
		[]protocol.ColdStart{{Key: "claude:s", At: (h + 1) * 60000, Tokens: 20000, Cause: protocol.ColdIdle, IdleMin: 12}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(mins) != 1 || mins[0].Tok.In != 9 || mins[0].Hour.In != 14 || mins[0].Hour.CR != 6000 || mins[0].Hour.N != 3 {
		t.Fatalf("推送 = %+v", mins)
	}
	if len(colds) != 0 {
		t.Fatalf("重复的冷启动又推了：%+v", colds)
	}
	d, err := st.Lanes(ctx, time.Unix(h*60, 0), now, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Tokens) != 1 || len(d.Tokens[0].Minutes) != 2 || d.Tokens[0].In[1] != 9 || d.Tokens[0].N[1] != 2 {
		t.Fatalf("分钟级 = %+v", d.Tokens)
	}
	if len(d.Colds) != 1 || d.Colds[0].Cause != protocol.ColdIdle || d.Colds[0].IdleMin != 12 {
		t.Fatalf("冷启动 = %+v", d.Colds)
	}
	dh, err := st.Lanes(ctx, now.Add(-6*24*time.Hour), now, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(dh.Tokens) != 1 || len(dh.Tokens[0].Minutes) != 1 || dh.Tokens[0].In[0] != 14 || dh.Tokens[0].CW[0] != 200 {
		t.Fatalf("小时级 = %+v", dh.Tokens)
	}
	// 30 天前的分钟压缩掉
	if _, err := st.CompactLanes(ctx, now.Add(LaneKeep+2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	d, _ = st.Lanes(ctx, time.Unix(h*60, 0), now, false)
	if len(d.Tokens) != 0 || len(d.Colds) != 0 {
		t.Fatalf("压缩后还有 %+v %+v", d.Tokens, d.Colds)
	}
}

// device_id 持久化与旧库迁移回填（R-422）：新写入记下 device_id，旧库缺少该列时迁移并按 sessions.device_id 回填。
func TestUsageDeviceIDPersistAndBackfill(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "hub.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dev1, err := st.CreateDevice(ctx, "dev-one", "hash-1")
	if err != nil {
		t.Fatal(err)
	}
	dev2, err := st.CreateDevice(ctx, "dev-two", "hash-2")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.SaveSession(ctx, Session{
		Key: "claude:s1", Tool: "claude", SessionID: "s1", DeviceID: dev1.ID,
		State: "running", StartedAt: now, LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, "claude:s1", "pm"); err != nil {
		t.Fatal(err)
	}
	m := unixMinute(now)
	// 1. 显式传入 deviceID
	if _, _, err := st.ApplyUsageForDevice(ctx, dev2.ID,
		[]protocol.UsageMinute{{Key: "codex:s2", Model: "gpt-6.1-sol", Minute: m, Input: 100, Output: 50, Requests: 1}},
		[]protocol.ColdStart{{Key: "codex:s2", At: m * 60000, Model: "gpt-6.1-sol", Tokens: 20000, Cause: protocol.ColdIdle}},
		now,
	); err != nil {
		t.Fatal(err)
	}
	// 2. 不传 deviceID 时按 sessions.device_id 自动补齐
	if _, _, err := st.ApplyUsage(ctx,
		[]protocol.UsageMinute{{Key: "claude:s1", Model: "claude-opus-5-5", Minute: m, Input: 200, Output: 80, Requests: 2}},
		[]protocol.ColdStart{{Key: "claude:s1", At: m * 60000, Model: "claude-opus-5-5", Tokens: 30000, Cause: protocol.ColdCompact}},
		now,
	); err != nil {
		t.Fatal(err)
	}
	snap, err := st.UsageData(ctx, m-60, m+60)
	if err != nil {
		t.Fatal(err)
	}
	gotDev := map[string]string{}
	for _, r := range snap.Hours {
		gotDev[r.SessionKey] = r.DeviceID
	}
	if gotDev["codex:s2"] != dev2.ID || gotDev["claude:s1"] != dev1.ID {
		t.Fatalf("小时表 device_id 不对：%+v", gotDev)
	}
	gotColdDev := map[string]string{}
	for _, c := range snap.Colds {
		gotColdDev[c.SessionKey] = c.DeviceID
	}
	if gotColdDev["codex:s2"] != dev2.ID || gotColdDev["claude:s1"] != dev1.ID {
		t.Fatalf("冷启动表 device_id 不对：%+v", gotColdDev)
	}
	if snap.Sessions["claude:s1"].Role != "pm" {
		t.Fatalf("会话身份未返回：got=%q want=pm", snap.Sessions["claude:s1"].Role)
	}
	// fromMin=0 查询全量历史累计（R-423）
	allSnap, err := st.UsageData(ctx, 0, m+60)
	if err != nil {
		t.Fatal(err)
	}
	if len(allSnap.Hours) != 2 || len(allSnap.Colds) != 2 {
		t.Fatalf("全量历史查询行数不对：hours=%d colds=%d", len(allSnap.Hours), len(allSnap.Colds))
	}
	st.Close()

	// 3. 模拟老库：重建三张无 device_id 列的表并写入历史行，重新 Open 触发迁移与回填
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`DROP TABLE lane_tokens`,
		`DROP TABLE lane_token_hours`,
		`DROP TABLE lane_colds`,
		`CREATE TABLE lane_tokens (session_key TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', minute INTEGER NOT NULL, inp INTEGER NOT NULL DEFAULT 0, cw INTEGER NOT NULL DEFAULT 0, cw1h INTEGER NOT NULL DEFAULT 0, cr INTEGER NOT NULL DEFAULT 0, out INTEGER NOT NULL DEFAULT 0, n INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (session_key, agent_id, minute, model)) WITHOUT ROWID`,
		`CREATE TABLE lane_token_hours (session_key TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '', minute INTEGER NOT NULL, inp INTEGER NOT NULL DEFAULT 0, cw INTEGER NOT NULL DEFAULT 0, cw1h INTEGER NOT NULL DEFAULT 0, cr INTEGER NOT NULL DEFAULT 0, out INTEGER NOT NULL DEFAULT 0, n INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (session_key, agent_id, minute, model)) WITHOUT ROWID`,
		`CREATE TABLE lane_colds (session_key TEXT NOT NULL, agent_id TEXT NOT NULL DEFAULT '', at_ms INTEGER NOT NULL, model TEXT NOT NULL DEFAULT '', tokens INTEGER NOT NULL, cause TEXT NOT NULL, idle_min INTEGER NOT NULL DEFAULT 0, prev_model TEXT NOT NULL DEFAULT '', PRIMARY KEY (session_key, agent_id, at_ms))`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec(`INSERT INTO lane_tokens VALUES('claude:s1','', 'claude-opus-5-5', ?, 10, 0, 0, 0, 5, 1)`, m); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO lane_token_hours VALUES('claude:s1','', 'claude-opus-5-5', ?, 10, 0, 0, 0, 5, 1)`, m/60*60); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO lane_colds VALUES('claude:s1','', ?, 'claude-opus-5-5', 25000, 'idle', 10, '')`, m*60000); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	for _, tbl := range []string{"lane_tokens", "lane_token_hours", "lane_colds"} {
		var did string
		if err := st2.DB().QueryRow(`SELECT device_id FROM ` + tbl + ` WHERE session_key = 'claude:s1'`).Scan(&did); err != nil {
			t.Fatalf("表 %s 读取 device_id 失败：%v", tbl, err)
		}
		if did != dev1.ID {
			t.Fatalf("表 %s 回填 device_id = %q，期望 %q", tbl, did, dev1.ID)
		}
	}
}
