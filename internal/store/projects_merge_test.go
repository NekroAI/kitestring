package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func openMergeTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// R-685：两个带不同 git remote 的项目合并后，记录 remote 别名，旧目录继续上报与新目录/新设备上报均归入目标项目，不重建源项目。
func TestMergeProjectGitRemoteAliasesAndResolve(t *testing.T) {
	ctx := context.Background()
	st := openMergeTestStore(t)

	dev1, err := st.CreateDevice(ctx, "dev1", "hash1")
	if err != nil {
		t.Fatalf("create dev1: %v", err)
	}
	dev2, err := st.CreateDevice(ctx, "dev2", "hash2")
	if err != nil {
		t.Fatalf("create dev2: %v", err)
	}

	gitA := &protocol.Git{Available: true, Root: "/work/rollcall-assets", Remote: "https://github.com/kromiose/rollcall-assets.git"}
	gitB := &protocol.Git{Available: true, Root: "/work/rollcall-squad", Remote: "https://github.com/kromiose/rollcall-squad.git"}

	pa, err := st.ResolveProject(ctx, dev1.ID, gitA.Root, gitA)
	if err != nil {
		t.Fatalf("resolve A: %v", err)
	}
	pb, err := st.ResolveProject(ctx, dev1.ID, gitB.Root, gitB)
	if err != nil {
		t.Fatalf("resolve B: %v", err)
	}
	if pa == pb {
		t.Fatalf("expected distinct projects for different remotes")
	}

	// 两个项目各有一条活跃会话
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO sessions(key, tool, session_id, device_id, project_id, cwd, state, started_at, last_active_at)
		VALUES
			('claude:sa', 'claude', 'sa', ?, ?, ?, 'running', ?, ?),
			('claude:sb', 'claude', 'sb', ?, ?, ?, 'running', ?, ?)`,
		dev1.ID, pa, gitA.Root, now(), now(),
		dev1.ID, pb, gitB.Root, now(), now()); err != nil {
		t.Fatalf("insert sessions: %v", err)
	}

	// 1. 合并 A → B
	if err := st.MergeProject(ctx, pa, pb); err != nil {
		t.Fatalf("MergeProject(A, B): %v", err)
	}
	if _, err := st.GetProject(ctx, pa); err != ErrNotFound {
		t.Fatalf("source project should be deleted, got err=%v", err)
	}
	gotB, err := st.GetProject(ctx, pb)
	if err != nil {
		t.Fatalf("get dst project: %v", err)
	}
	if gotB.Remote != "github.com/kromiose/rollcall-squad" {
		t.Fatalf("dst primary remote changed: %q", gotB.Remote)
	}
	aliases, err := st.ProjectRemotes(ctx, pb)
	if err != nil {
		t.Fatalf("ProjectRemotes: %v", err)
	}
	if !slices.Equal(aliases, []string{"github.com/kromiose/rollcall-assets"}) {
		t.Fatalf("unexpected aliases: %v", aliases)
	}
	if byAlias, err := st.FindProjectByRemote(ctx, "git@github.com:kromiose/rollcall-assets.git"); err != nil || byAlias.ID != pb {
		t.Fatalf("FindProjectByRemote(src alias) = (%+v, %v), want %s", byAlias, err, pb)
	}

	// 2. 原 A 目录继续 ResolveProject（模拟合并后 1 秒活跃会话继续上报），应返回 B 且不重建 A、不移走会话和路径
	gotPID, err := st.ResolveProject(ctx, dev1.ID, gitA.Root, gitA)
	if err != nil {
		t.Fatalf("ResolveProject old dir after merge: %v", err)
	}
	if gotPID != pb {
		t.Fatalf("old dir resolved to %s, want %s", gotPID, pb)
	}
	ps, err := st.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(ps) != 1 || ps[0].ID != pb {
		t.Fatalf("expected only dst project to exist, got %d projects: %+v", len(ps), ps)
	}
	var sessPID string
	if err := st.DB().QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE key = 'claude:sa'`).Scan(&sessPID); err != nil || sessPID != pb {
		t.Fatalf("session claude:sa project_id = %q (err=%v), want %s", sessPID, err, pb)
	}

	// 3. 另一设备与本机新 worktree 使用原 A 的 git remote 上报，均直接归入 B，不新建项目
	gitAWorktree := &protocol.Git{Available: true, Root: "/work/.ks-worktrees/rollcall-assets-wt1", Remote: "git@github.com:kromiose/rollcall-assets.git"}
	gotWT, err := st.ResolveProject(ctx, dev1.ID, gitAWorktree.Root, gitAWorktree)
	if err != nil {
		t.Fatalf("ResolveProject new worktree: %v", err)
	}
	if gotWT != pb {
		t.Fatalf("new worktree resolved to %s, want %s", gotWT, pb)
	}

	gitADev2 := &protocol.Git{Available: true, Root: "/home/u/rollcall-assets", Remote: "https://github.com/kromiose/rollcall-assets"}
	gotDev2, err := st.ResolveProject(ctx, dev2.ID, gitADev2.Root, gitADev2)
	if err != nil {
		t.Fatalf("ResolveProject dev2: %v", err)
	}
	if gotDev2 != pb {
		t.Fatalf("dev2 dir resolved to %s, want %s", gotDev2, pb)
	}

	ps, err = st.ListProjects(ctx)
	if err != nil {
		t.Fatalf("ListProjects after new dirs: %v", err)
	}
	if len(ps) != 1 || ps[0].ID != pb {
		t.Fatalf("expected still 1 project after new dirs, got %d", len(ps))
	}
	paths, err := st.ListProjectPaths(ctx, pb)
	if err != nil {
		t.Fatalf("ListProjectPaths: %v", err)
	}
	if len(paths) != 4 {
		t.Fatalf("expected 4 paths under dst, got %d: %+v", len(paths), paths)
	}
}

// R-685：链式合并 A → B → C 后，原 A 与 B 的 remote 均解析到 C（含目标无主 remote 提升场景）。
func TestMergeProjectChainedRemoteAliases(t *testing.T) {
	ctx := context.Background()
	st := openMergeTestStore(t)

	dev, err := st.CreateDevice(ctx, "dev1", "hash1")
	if err != nil {
		t.Fatalf("create dev: %v", err)
	}

	gitA := &protocol.Git{Available: true, Root: "/w/a", Remote: "github.com/org/a"}
	gitB := &protocol.Git{Available: true, Root: "/w/b", Remote: "github.com/org/b"}
	gitC := &protocol.Git{Available: true, Root: "/w/c", Remote: "github.com/org/c"}

	pa, _ := st.ResolveProject(ctx, dev.ID, gitA.Root, gitA)
	pb, _ := st.ResolveProject(ctx, dev.ID, gitB.Root, gitB)
	pc, _ := st.ResolveProject(ctx, dev.ID, gitC.Root, gitC)

	if err := st.MergeProject(ctx, pa, pb); err != nil {
		t.Fatalf("merge A->B: %v", err)
	}
	if err := st.MergeProject(ctx, pb, pc); err != nil {
		t.Fatalf("merge B->C: %v", err)
	}

	aliases, err := st.ProjectRemotes(ctx, pc)
	if err != nil {
		t.Fatalf("ProjectRemotes(C): %v", err)
	}
	if !slices.Equal(aliases, []string{"github.com/org/a", "github.com/org/b"}) {
		t.Fatalf("expected aliases [a b], got %v", aliases)
	}

	for _, tc := range []struct {
		name string
		root string
		rem  string
	}{
		{"old A dir", gitA.Root, gitA.Remote},
		{"old B dir", gitB.Root, gitB.Remote},
		{"new A worktree", "/w/a-wt", gitA.Remote},
		{"new B worktree", "/w/b-wt", gitB.Remote},
	} {
		got, err := st.ResolveProject(ctx, dev.ID, tc.root, &protocol.Git{Available: true, Root: tc.root, Remote: tc.rem})
		if err != nil || got != pc {
			t.Fatalf("%s: got (%s, %v), want %s", tc.name, got, err, pc)
		}
	}

	// 再将 C 并入一个无主 remote 的项目 D：D 接过 C 的主 remote，同时继承 A、B 的别名。
	pd, err := st.ResolveProject(ctx, dev.ID, "/w/d-local", nil)
	if err != nil {
		t.Fatalf("resolve D: %v", err)
	}
	if err := st.MergeProject(ctx, pc, pd); err != nil {
		t.Fatalf("merge C->D: %v", err)
	}
	gotD, err := st.GetProject(ctx, pd)
	if err != nil {
		t.Fatalf("get D: %v", err)
	}
	if gotD.Remote != "github.com/org/c" {
		t.Fatalf("expected D to inherit C primary remote, got %q", gotD.Remote)
	}
	aliasesD, err := st.ProjectRemotes(ctx, pd)
	if err != nil {
		t.Fatalf("ProjectRemotes(D): %v", err)
	}
	if !slices.Equal(aliasesD, []string{"github.com/org/a", "github.com/org/b"}) {
		t.Fatalf("expected D aliases [a b], got %v", aliasesD)
	}
	if p, err := st.FindProjectByRemote(ctx, "github.com/org/a"); err != nil || p.ID != pd {
		t.Fatalf("FindProjectByRemote(a) = (%+v, %v), want %s", p, err, pd)
	}
}

// R-685：ResolveProject 路径的 remote 真正变更为另一个项目时，返回更新后的新 pid 并迁移路径与会话。
func TestResolveProjectRemoteChangeReturnsNewPID(t *testing.T) {
	ctx := context.Background()
	st := openMergeTestStore(t)

	dev, err := st.CreateDevice(ctx, "dev1", "hash1")
	if err != nil {
		t.Fatalf("create dev: %v", err)
	}

	p1, err := st.ResolveProject(ctx, dev.ID, "/work/repo", &protocol.Git{Available: true, Root: "/work/repo", Remote: "github.com/org/one"})
	if err != nil {
		t.Fatalf("resolve p1: %v", err)
	}
	p2, err := st.ResolveProject(ctx, dev.ID, "/work/two", &protocol.Git{Available: true, Root: "/work/two", Remote: "github.com/org/two"})
	if err != nil {
		t.Fatalf("resolve p2: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, `
		INSERT INTO sessions(key, tool, session_id, device_id, project_id, cwd, state, started_at, last_active_at)
		VALUES ('claude:s1', 'claude', 's1', ?, ?, '/work/repo/sub', 'running', ?, ?)`,
		dev.ID, p1, now(), now()); err != nil {
		t.Fatalf("insert session: %v", err)
	}

	// /work/repo 改成了指向 p2 的 remote：应返回 p2（而非旧的 p1），并迁移路径和会话。
	got, err := st.ResolveProject(ctx, dev.ID, "/work/repo", &protocol.Git{Available: true, Root: "/work/repo", Remote: "github.com/org/two"})
	if err != nil {
		t.Fatalf("resolve switched remote to p2: %v", err)
	}
	if got != p2 {
		t.Fatalf("expected returned pid %s after remote switch, got %s", p2, got)
	}
	var sessPID string
	if err := st.DB().QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE key = 'claude:s1'`).Scan(&sessPID); err != nil || sessPID != p2 {
		t.Fatalf("session project_id = %q (err=%v), want %s", sessPID, err, p2)
	}

	// /work/repo 再改成一个全新 remote：应新建项目并返回新项目 ID（而非旧的 p2）。
	gotNew, err := st.ResolveProject(ctx, dev.ID, "/work/repo", &protocol.Git{Available: true, Root: "/work/repo", Remote: "github.com/org/three"})
	if err != nil {
		t.Fatalf("resolve switched remote to brand new: %v", err)
	}
	if gotNew == "" || gotNew == p1 || gotNew == p2 {
		t.Fatalf("expected newly created project id, got %q", gotNew)
	}
	p3, err := st.GetProject(ctx, gotNew)
	if err != nil || p3.Remote != "github.com/org/three" {
		t.Fatalf("unexpected new project: %+v err=%v", p3, err)
	}
}

// R-685：MergeProject 完整迁移所有含 project_id 的关联表，正确处理唯一键冲突，且单设备默认路径不重复。
func TestMergeProjectMigratesAllAssociatedTables(t *testing.T) {
	ctx := context.Background()
	st := openMergeTestStore(t)
	db := st.DB()
	stamp := ts(time.Now())

	dev1, err := st.CreateDevice(ctx, "dev1", "hash1")
	if err != nil {
		t.Fatalf("create dev1: %v", err)
	}
	dev2, err := st.CreateDevice(ctx, "dev2", "hash2")
	if err != nil {
		t.Fatalf("create dev2: %v", err)
	}

	src, err := st.ResolveProject(ctx, dev1.ID, "/work/src", &protocol.Git{Available: true, Root: "/work/src", Remote: "github.com/org/src"})
	if err != nil {
		t.Fatalf("resolve src: %v", err)
	}
	dst, err := st.ResolveProject(ctx, dev1.ID, "/work/dst", &protocol.Git{Available: true, Root: "/work/dst", Remote: "github.com/org/dst"})
	if err != nil {
		t.Fatalf("resolve dst: %v", err)
	}

	// project_paths.is_default：
	// - dev1 上 src 与 dst 均有 is_default = 1 -> 合并后 dev1 上只保留 dst 原有默认路径
	// - dev2 上只有 src 有 is_default = 1 -> 合并后 dev2 上保留该默认路径
	if err := st.SetProjectPath(ctx, src, dev1.ID, "/work/src", true, true); err != nil {
		t.Fatalf("set src dev1 default: %v", err)
	}
	if err := st.SetProjectPath(ctx, dst, dev1.ID, "/work/dst", true, true); err != nil {
		t.Fatalf("set dst dev1 default: %v", err)
	}
	if err := st.SetProjectPath(ctx, src, dev2.ID, "/work/src-d2", true, true); err != nil {
		t.Fatalf("set src dev2 default: %v", err)
	}

	// grants
	mustExec(t, db, `INSERT INTO grants(id, seq, project_id, session_key, max_risk, expires_at, created_at) VALUES('g1', 1, ?, 'claude:s1', 'low', ?, ?)`, src, stamp, stamp)
	// arrangements
	mustExec(t, db, `INSERT INTO arrangements(id, seq, project_id, text, created_at) VALUES('arr1', 1, ?, 'keep calm', ?)`, src, stamp)
	// shares + share_items（含 asset_batch / asset_cat）
	mustExec(t, db, `INSERT INTO shares(id, name, project_id, created_at, updated_at) VALUES('sh1', 'share-src', ?, ?, ?)`, src, stamp, stamp)
	mustExec(t, db, `INSERT INTO share_items(share_id, kind, ref) VALUES('sh1', 'asset_batch', ?), ('sh1', 'asset_cat', ?)`, src+"/B1", src+"/weapon")
	// commits（含重复 sha 与独有 sha）
	mustExec(t, db, `INSERT INTO commits(project_id, sha, subject, created_at) VALUES(?, 'sha-dup', 'from src', ?), (?, 'sha-dup', 'from dst', ?), (?, 'sha-only-src', 'only src', ?)`, src, stamp, dst, stamp, src, stamp)
	// handoffs
	mustExec(t, db, `INSERT INTO handoffs(id, project_id, role, from_session, status) VALUES('ho1', ?, 'dev', 'claude:s1', 'written')`, src)
	// relay_handoffs
	mustExec(t, db, `INSERT INTO relay_handoffs(id, seq, project_id, from_session, created_at, expires_at) VALUES('rh1', 1, ?, 'claude:s1', ?, ?)`, src, stamp, stamp)
	// relay_auths
	mustExec(t, db, `INSERT INTO relay_auths(id, seq, project_id, target_session, issuer_kind, created_at, expires_at) VALUES('ra1', 1, ?, 'claude:s1', 'pm', ?, ?)`, src, stamp, stamp)
	// aways + away_events
	mustExec(t, db, `INSERT INTO aways(id, seq, started_at) VALUES('aw1', 1, ?)`, stamp)
	mustExec(t, db, `INSERT INTO away_events(id, away_id, at, tier, project_id) VALUES('ae1', 'aw1', ?, 'push', ?)`, stamp, src)
	// assets（非冲突 + 冲突 + 子表 asset_versions）
	mustExec(t, db, `INSERT INTO assets(id, seq, project_id, batch, key, kind, created_at, updated_at, uid) VALUES
		('a-src-uniq', 1, ?, 'b1', 'unique-key', 'image', ?, ?, ''),
		('a-src-dup',  2, ?, '',   'core:sword', 'part',  ?, ?, 'core:sword'),
		('a-dst-dup',  3, ?, '',   'core:sword', 'part',  ?, ?, 'core:sword')`,
		src, stamp, stamp,
		src, stamp, stamp,
		dst, stamp, stamp)
	mustExec(t, db, `INSERT INTO asset_versions(id, asset_id, version, created_at) VALUES('av-src-dup', 'a-src-dup', 1, ?)`, stamp)
	// asset_baselines
	mustExec(t, db, `INSERT INTO asset_baselines(id, push_id, project_id, created_at) VALUES('ab1', 'push1', ?, ?)`, src, stamp)
	// asset_configs（两者都有，保留 dst、清理 src）
	mustExec(t, db, `INSERT INTO asset_configs(project_id, categories, updated_at) VALUES(?, '{"src":{}}', ?), (?, '{"dst":{}}', ?)`, src, stamp, dst, stamp)
	// hooks（revoked + 不冲突 live + 冲突 live + 子表 hook_rules & hook_events）
	mustExec(t, db, `INSERT INTO hooks(id, project_id, slug, name, state, token, created_at, updated_at) VALUES
		('hk-src-revoked', ?, 'dup-slug', 'src revoked', 'revoked', '',         ?, ?),
		('hk-src-uniq',    ?, 'only-src', 'src uniq',    'on',      'tok-uniq', ?, ?),
		('hk-src-dup',     ?, 'dup-slug', 'src dup',     'on',      'tok-sdup', ?, ?),
		('hk-dst-dup',     ?, 'dup-slug', 'dst dup',     'on',      'tok-ddup', ?, ?)`,
		src, stamp, stamp,
		src, stamp, stamp,
		src, stamp, stamp,
		dst, stamp, stamp)
	mustExec(t, db, `INSERT INTO hook_rules(id, hook_id, event_type, created_at, updated_at) VALUES('hr1', 'hk-src-dup', 'crash', ?, ?)`, stamp, stamp)
	mustExec(t, db, `INSERT INTO hook_events(id, seq, hook_id, project_id, event_type, level, title, occurred_at, first_seen_at, last_seen_at, expires_at, created_at, updated_at)
		VALUES('he1', 1, 'hk-src-dup', ?, 'crash', '严重', 'boom', ?, ?, ?, ?, ?, ?)`, src, stamp, stamp, stamp, stamp, stamp, stamp)
	// discussions
	mustExec(t, db, `INSERT INTO discussions(id, seq, project_id, title, created_at, updated_at) VALUES('disc1', 1, ?, '讨论1', ?, ?)`, src, stamp, stamp)
	// morning_notes（src 有、dst 没有 -> dst 应继承）
	mustExec(t, db, `INSERT INTO morning_notes(project_id, text, by_session, at) VALUES(?, 'src note', 'claude:adv', ?)`, src, stamp)
	// stall_alerts（src 的停滞告警应直接清理）
	mustExec(t, db, `INSERT INTO stall_alerts(id, kind, dedup_key, project_id, title, created_at, updated_at) VALUES('sa1', 'no_pm', ?, ?, 'no pm', ?, ?)`, "no_pm:"+src, src, stamp, stamp)

	if err := st.MergeProject(ctx, src, dst); err != nil {
		t.Fatalf("MergeProject: %v", err)
	}

	// 验证 project_paths.is_default 去重
	assertCount(t, db, `SELECT COUNT(*) FROM project_paths WHERE project_id = ? AND device_id = ? AND is_default = 1`, 1, dst, dev1.ID)
	var defPath string
	if err := db.QueryRowContext(ctx, `SELECT path FROM project_paths WHERE project_id = ? AND device_id = ? AND is_default = 1`, dst, dev1.ID).Scan(&defPath); err != nil || defPath != "/work/dst" {
		t.Fatalf("dev1 default path = %q (err=%v), want /work/dst", defPath, err)
	}
	assertCount(t, db, `SELECT COUNT(*) FROM project_paths WHERE project_id = ? AND device_id = ? AND is_default = 1`, 1, dst, dev2.ID)

	// 验证各关联表迁移到 dst 且 src 无残留
	for _, tbl := range []string{
		"grants", "arrangements", "shares", "handoffs", "relay_handoffs",
		"relay_auths", "away_events", "asset_baselines", "hook_events", "discussions",
	} {
		assertCount(t, db, "SELECT COUNT(*) FROM "+tbl+" WHERE project_id = ?", 1, dst)
		assertCount(t, db, "SELECT COUNT(*) FROM "+tbl+" WHERE project_id = ?", 0, src)
	}

	// commits：2 条都在 dst，src 无残留，且重复 sha 保留 dst 版本
	assertCount(t, db, `SELECT COUNT(*) FROM commits WHERE project_id = ?`, 2, dst)
	assertCount(t, db, `SELECT COUNT(*) FROM commits WHERE project_id = ?`, 0, src)
	var dupSubj string
	if err := db.QueryRowContext(ctx, `SELECT subject FROM commits WHERE project_id = ? AND sha = 'sha-dup'`, dst).Scan(&dupSubj); err != nil || dupSubj != "from dst" {
		t.Fatalf("dup commit subject = %q (err=%v), want 'from dst'", dupSubj, err)
	}

	// share_items：asset_batch / asset_cat 范围前缀改指向 dst
	assertCount(t, db, `SELECT COUNT(*) FROM share_items WHERE share_id = 'sh1' AND ref IN (?, ?)`, 2, dst+"/B1", dst+"/weapon")

	// assets：3 条都在 dst、无孤儿，冲突素材重命名且保留版本
	assertCount(t, db, `SELECT COUNT(*) FROM assets WHERE project_id = ?`, 3, dst)
	assertCount(t, db, `SELECT COUNT(*) FROM assets WHERE project_id = ?`, 0, src)
	var renamedKey, renamedUID string
	if err := db.QueryRowContext(ctx, `SELECT key, uid FROM assets WHERE id = 'a-src-dup'`).Scan(&renamedKey, &renamedUID); err != nil {
		t.Fatalf("query renamed asset: %v", err)
	}
	if renamedKey != "core:sword-merged" || renamedUID != "core:sword-merged" {
		t.Fatalf("unexpected renamed asset key=%q uid=%q", renamedKey, renamedUID)
	}
	assertCount(t, db, `SELECT COUNT(*) FROM asset_versions WHERE id = 'av-src-dup'`, 1)

	// asset_configs：保留 dst 原配置，清理 src
	assertCount(t, db, `SELECT COUNT(*) FROM asset_configs WHERE project_id = ?`, 0, src)
	var cfg string
	if err := db.QueryRowContext(ctx, `SELECT categories FROM asset_configs WHERE project_id = ?`, dst).Scan(&cfg); err != nil || cfg != `{"dst":{}}` {
		t.Fatalf("dst asset_config = %q (err=%v)", cfg, err)
	}

	// morning_notes：dst 继承 src 的小结
	var note string
	if err := db.QueryRowContext(ctx, `SELECT text FROM morning_notes WHERE project_id = ?`, dst).Scan(&note); err != nil || note != "src note" {
		t.Fatalf("dst morning_notes = %q (err=%v), want 'src note'", note, err)
	}

	// hooks：4 条都在 dst，冲突的活跃 hook 重命名为合法 slug 且规则、事件与 token 均保留
	assertCount(t, db, `SELECT COUNT(*) FROM hooks WHERE project_id = ?`, 4, dst)
	assertCount(t, db, `SELECT COUNT(*) FROM hooks WHERE project_id = ?`, 0, src)
	var newSlug, tok string
	if err := db.QueryRowContext(ctx, `SELECT slug, token FROM hooks WHERE id = 'hk-src-dup'`).Scan(&newSlug, &tok); err != nil {
		t.Fatalf("query migrated dup hook: %v", err)
	}
	if newSlug == "dup-slug" || !protocol.ValidHookSlug(newSlug) || tok != "tok-sdup" {
		t.Fatalf("unexpected migrated hook slug=%q token=%q", newSlug, tok)
	}
	assertCount(t, db, `SELECT COUNT(*) FROM hook_rules WHERE id = 'hr1' AND hook_id = 'hk-src-dup'`, 1)

	// stall_alerts：旧项目停滞告警已清理
	assertCount(t, db, `SELECT COUNT(*) FROM stall_alerts WHERE project_id = ?`, 0, src)
	assertCount(t, db, `SELECT COUNT(*) FROM stall_alerts WHERE id = 'sa1'`, 0)
}

func mustExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func assertCount(t *testing.T, db *sql.DB, q string, want int, args ...any) {
	t.Helper()
	var got int
	if err := db.QueryRow(q, args...).Scan(&got); err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	if got != want {
		t.Fatalf("query %q (args=%v): got %d, want %d", q, args, got, want)
	}
}
