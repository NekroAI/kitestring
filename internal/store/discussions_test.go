package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestDiscussionAIPauseCRUD(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)

	// 显式传 0 表示关闭限制，不能被误改回 10
	d0, err := st.CreateDiscussion(ctx, Discussion{Title: "关闭限制", AIPauseAfter: 0})
	if err != nil {
		t.Fatal(err)
	}
	if d0.AIPauseAfter != 0 {
		t.Fatalf("CreateDiscussion(0) got %d, want 0", d0.AIPauseAfter)
	}

	// < 0 时落回默认值 10
	dDef, err := st.CreateDiscussion(ctx, Discussion{Title: "默认限制", AIPauseAfter: -1})
	if err != nil {
		t.Fatal(err)
	}
	if dDef.AIPauseAfter != DiscussAIPauseDefault {
		t.Fatalf("CreateDiscussion(-1) got %d, want %d", dDef.AIPauseAfter, DiscussAIPauseDefault)
	}

	// 自定义数值保留
	dCustom, err := st.CreateDiscussion(ctx, Discussion{Title: "自定义", AIPauseAfter: 25})
	if err != nil {
		t.Fatal(err)
	}
	if dCustom.AIPauseAfter != 25 {
		t.Fatalf("CreateDiscussion(25) got %d, want 25", dCustom.AIPauseAfter)
	}

	// UpdateDiscussion 可改回 0 与新值
	zero := 0
	u0, err := st.UpdateDiscussion(ctx, dCustom.ID, DiscussionUpdate{AIPauseAfter: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if u0.AIPauseAfter != 0 {
		t.Fatalf("UpdateDiscussion(0) got %d, want 0", u0.AIPauseAfter)
	}
	v15 := 15
	u15, err := st.UpdateDiscussion(ctx, dCustom.ID, DiscussionUpdate{AIPauseAfter: &v15})
	if err != nil {
		t.Fatal(err)
	}
	if u15.AIPauseAfter != 15 {
		t.Fatalf("UpdateDiscussion(15) got %d, want 15", u15.AIPauseAfter)
	}

	// DiscussRequest.EffectiveAIPauseAfter
	var rNil DiscussRequest
	if got := rNil.EffectiveAIPauseAfter(); got != DiscussAIPauseDefault {
		t.Fatalf("EffectiveAIPauseAfter(nil) = %d, want %d", got, DiscussAIPauseDefault)
	}
	neg := -3
	if got := (DiscussRequest{AIPauseAfter: &neg}).EffectiveAIPauseAfter(); got != 0 {
		t.Fatalf("EffectiveAIPauseAfter(-3) = %d, want 0", got)
	}
	if got := (DiscussRequest{AIPauseAfter: &zero}).EffectiveAIPauseAfter(); got != 0 {
		t.Fatalf("EffectiveAIPauseAfter(0) = %d, want 0", got)
	}
	if got := (DiscussRequest{AIPauseAfter: &v15}).EffectiveAIPauseAfter(); got != 15 {
		t.Fatalf("EffectiveAIPauseAfter(15) = %d, want 15", got)
	}
}

func TestDiscussionAIPauseMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")

	// 模拟老库：discussions 表还没有 ai_pause_after 列
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE discussions (
		id TEXT PRIMARY KEY,
		seq INTEGER NOT NULL UNIQUE,
		project_id TEXT NOT NULL DEFAULT '',
		share_id TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL,
		bg_public TEXT NOT NULL DEFAULT '',
		bg_internal TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'active',
		paused INTEGER NOT NULL DEFAULT 0,
		ai_streak INTEGER NOT NULL DEFAULT 0,
		last_seq INTEGER NOT NULL DEFAULT 0,
		last_message_at TEXT NOT NULL DEFAULT '',
		ended_at TEXT NOT NULL DEFAULT '',
		ended_reason TEXT NOT NULL DEFAULT '',
		decision_id TEXT NOT NULL DEFAULT '',
		requested_by TEXT NOT NULL DEFAULT '',
		request_json TEXT NOT NULL DEFAULT '',
		idle_minutes INTEGER NOT NULL DEFAULT 30,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`INSERT INTO discussions(id, seq, title, status, created_at, updated_at) VALUES('d_old', 1, '老讨论', 'active', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	// 打开 Store 触发自动迁移，已有讨论默认获得 ai_pause_after = 10
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy db: %v", err)
	}
	defer st.Close()
	d, err := st.GetDiscussion(ctx, "d_old")
	if err != nil {
		t.Fatalf("GetDiscussion legacy: %v", err)
	}
	if d.AIPauseAfter != DiscussAIPauseDefault {
		t.Fatalf("老库迁移后 ai_pause_after = %d, want %d", d.AIPauseAfter, DiscussAIPauseDefault)
	}
}
