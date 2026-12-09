package hub

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

type commitHintEnv struct {
	ctx    context.Context
	st     *store.Store
	h      *Hub
	dev    store.Device
	projID string
	pmKey  string
	repo   string
}

func newCommitHintEnv(t *testing.T, pmCwd string) *commitHintEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dev, err := st.CreateDevice(ctx, "mac-r696", "tok")
	if err != nil {
		t.Fatal(err)
	}
	repo := "/repo/r696"
	projID, err := st.ResolveProject(ctx, dev.ID, repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pmKey := "agy:pm-r696"
	if err := st.SaveSession(ctx, store.Session{
		Key: pmKey, Tool: protocol.ToolAgy, SessionID: "pm-r696",
		DeviceID: dev.ID, ProjectID: projID, Cwd: pmCwd,
		State: store.StateParked, Parked: true,
		StartedAt: now, StateSince: now, LastActiveAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRole(ctx, pmKey, roles.PM); err != nil {
		t.Fatal(err)
	}
	p, err := st.GetProject(ctx, projID)
	if err != nil {
		t.Fatal(err)
	}
	p.CommitOnAccept = true
	if err := st.UpdateProject(ctx, p); err != nil {
		t.Fatal(err)
	}
	return &commitHintEnv{ctx: ctx, st: st, h: h, dev: dev, projID: projID, pmKey: pmKey, repo: repo}
}

func (e *commitHintEnv) mockGitCheck(t *testing.T, fn func(protocol.GitCheck) protocol.GitResult) {
	t.Helper()
	out := make(chan protocol.Envelope, 16)
	done := make(chan struct{})
	dc := &deviceConn{dev: e.dev, out: out, done: done}
	e.h.mu.Lock()
	e.h.conns[e.dev.ID] = dc
	e.h.mu.Unlock()
	go func() {
		for {
			select {
			case <-done:
				return
			case env := <-out:
				if env.Type == protocol.MsgGitCheck && env.GitCheck != nil {
					res := fn(*env.GitCheck)
					res.ReqID = env.GitCheck.ReqID
					e.h.gitDone(res)
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(done)
		e.h.mu.Lock()
		if e.h.conns[e.dev.ID] == dc {
			delete(e.h.conns, e.dev.ID)
		}
		e.h.mu.Unlock()
	})
}

func (e *commitHintEnv) pmTells(t *testing.T, reqID string) []store.Decision {
	t.Helper()
	list, err := e.st.ListDecisions(e.ctx, nil, -1)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Decision
	for _, d := range list {
		if d.Kind == store.KindTell && d.SessionKey == e.pmKey && (reqID == "" || d.RequirementID == reqID) {
			out = append(out, d)
		}
	}
	return out
}

// 验收后提交提示（R-473 / R-696）：
// 1. 无关联提交 → 照旧唤醒主调度提交（不发 git_check）。
// 2. 关联提交已合入主分支（main）→ 跳过提交提示；且 PM 会话 Cwd 为空时回退查项目首选路径。
// 3. 关联提交仅在 worktree / 功能分支未合入 main → 仍唤醒主调度核对并合入/提交。
func TestCommitHintSkipsLinkedCommits(t *testing.T) {
	e := newCommitHintEnv(t, "") // 故意留空 Cwd，验证回退到 BestProjectPath
	mergedSHA := strings.Repeat("a", 40)
	branchSHA := "2b339ea" + strings.Repeat("b", 33)
	var checkedDirs []string
	e.mockGitCheck(t, func(q protocol.GitCheck) protocol.GitResult {
		checkedDirs = append(checkedDirs, q.Dir)
		var places []protocol.CommitPlace
		for _, sha := range q.SHAs {
			switch sha {
			case mergedSHA:
				places = append(places, protocol.CommitPlace{SHA: sha, Subject: "feat: merged", Main: protocol.PlaceAncestor})
			case branchSHA:
				places = append(places, protocol.CommitPlace{SHA: sha, Subject: "feat: branch only", Main: protocol.PlaceNo})
			default:
				places = append(places, protocol.CommitPlace{SHA: sha, Main: protocol.PlaceUnknown})
			}
		}
		return protocol.GitResult{Main: "main", Commits: places}
	})

	mk := func(title string) store.Requirement {
		r, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: title, Status: store.ReqDone})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	merged, onBranch, bare := mk("已合入"), mk("仅在分支"), mk("没提交")
	if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, mergedSHA, "feat: merged", merged.Code); err != nil {
		t.Fatal(err)
	}
	if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, branchSHA, "feat: branch only", onBranch.Code); err != nil {
		t.Fatal(err)
	}

	// 1. 已确认合入 main：跳过提交提示
	if to := e.h.commitHint(e.ctx, merged, "状态变了"); to != "" {
		t.Fatalf("已合入 main 的提交不应提示：%s", to)
	}
	if len(checkedDirs) != 1 || checkedDirs[0] != e.repo {
		t.Fatalf("PM 无 Cwd 时应回退查项目目录 %q，实际 %v", e.repo, checkedDirs)
	}

	// 2. 仅在 worktree / 功能分支未合入 main：必须唤醒 PM 并写明未合入的短哈希与 main 分支
	if to := e.h.commitHint(e.ctx, onBranch, "状态变了"); to != e.pmKey {
		t.Fatalf("仅在分支未合入 main 时应唤醒 PM，实际返回 %q", to)
	}
	tells := e.pmTells(t, onBranch.ID)
	if len(tells) != 1 || tells[0].FYI {
		t.Fatalf("应发送 1 条唤醒（非 FYI）消息，实际 %+v", tells)
	}
	for _, want := range []string{onBranch.Code, "2b339ea", "尚未合入 main 分支", "不推送"} {
		if !strings.Contains(tells[0].Answer, want) {
			t.Fatalf("提示文案缺少 %q：%s", want, tells[0].Answer)
		}
	}

	// 3. 无关联提交：保持 R-192 原有文案且不额外发 git_check
	beforeChecks := len(checkedDirs)
	if to := e.h.commitHint(e.ctx, bare, "状态变了"); to != e.pmKey {
		t.Fatalf("没有提交记录应照旧提示 PM：%q", to)
	}
	if len(checkedDirs) != beforeChecks {
		t.Fatalf("无关联提交不应调用 git_check：%d → %d", beforeChecks, len(checkedDirs))
	}
	bareTells := e.pmTells(t, bare.ID)
	if len(bareTells) != 1 || bareTells[0].FYI || !strings.Contains(bareTells[0].Answer, bare.Code+" 已验收，按项目设置提交这条需求的改动（不推送）") {
		t.Fatalf("无关联提交应保持 R-192 文案且唤醒 PM：%+v", bareTells)
	}
}

// 验收通过走 onUserStatusChanged 全链路（R-696）：
// - 关联提交未合入 main 时，PM 收到 1 条唤醒消息（非 tellQuiet），不再另发 status 静默通知。
// - 关联提交已合入 main（含 cherry-pick 补丁一致 / picked）时，跳过提交提示，只收 1 条 status 静默告知（FYI=true）。
func TestCommitHintOnUserStatusChangedWakeSemantics(t *testing.T) {
	e := newCommitHintEnv(t, "/repo/r696")
	branchSHA := "c0ffee1" + strings.Repeat("1", 33)
	pickedSHA := "decaf22" + strings.Repeat("2", 33)
	e.mockGitCheck(t, func(q protocol.GitCheck) protocol.GitResult {
		var places []protocol.CommitPlace
		for _, sha := range q.SHAs {
			switch sha {
			case branchSHA:
				places = append(places, protocol.CommitPlace{SHA: sha, Subject: "branch commit", Main: protocol.PlaceNo})
			case pickedSHA:
				places = append(places, protocol.CommitPlace{SHA: sha, Subject: "picked commit", Main: protocol.PlacePicked})
			}
		}
		return protocol.GitResult{Main: "main", Commits: places}
	})

	// 场景 A：仅在分支未合入 main
	rA, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "分支未合入", Status: store.ReqReview})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, branchSHA, "branch commit", rA.Code); err != nil {
		t.Fatal(err)
	}
	doneA, err := e.st.SetRequirementStatus(e.ctx, rA.ID, store.ReqDone)
	if err != nil {
		t.Fatal(err)
	}
	e.h.onUserStatusChanged(e.ctx, rA, doneA)
	tellsA := e.pmTells(t, rA.ID)
	if len(tellsA) != 1 || tellsA[0].FYI || tellsA[0].Question == store.QuietTellQuestion {
		t.Fatalf("未合入 main 时 PM 应只收到 1 条唤醒消息，实际 %+v", tellsA)
	}
	if !strings.Contains(tellsA[0].Answer, "c0ffee1") || !strings.Contains(tellsA[0].Answer, "从待验收改为已完成") {
		t.Fatalf("合成消息应含状态变化与未合入提交号：%s", tellsA[0].Answer)
	}

	// 场景 B：已通过 cherry-pick -x 合入 main
	rB, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "已合入主分支", Status: store.ReqReview})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, pickedSHA, "picked commit", rB.Code); err != nil {
		t.Fatal(err)
	}
	doneB, err := e.st.SetRequirementStatus(e.ctx, rB.ID, store.ReqDone)
	if err != nil {
		t.Fatal(err)
	}
	e.h.onUserStatusChanged(e.ctx, rB, doneB)
	tellsB := e.pmTells(t, rB.ID)
	if len(tellsB) != 1 || !tellsB[0].FYI || tellsB[0].Question != store.QuietTellQuestion {
		t.Fatalf("已合入 main 时应跳过提交提示，只发 1 条只告知 status 通知，实际 %+v", tellsB)
	}
}

// 多轮提交与 revert 场景（R-696）：
// 1. 第一轮提交已在 main，退回返工后第二轮提交仅在分支未合入 main → 验收通过时唤醒 PM，且只列第二轮未合入提交。
// 2. 第一轮提交已在 main，退回返工后第二轮无新提交 → 验收通过时唤醒 PM 提交。
// 3. 提交被 revert 后无新提交 → 验收通过时唤醒 PM 提交。
func TestCommitHintMultiRoundAndRevert(t *testing.T) {
	e := newCommitHintEnv(t, "/repo/r696")
	oldMainSHA := "1111111" + strings.Repeat("1", 33)
	oldMainSHA2 := "5555555" + strings.Repeat("5", 33)
	newBranchSHA := "2222222" + strings.Repeat("2", 33)
	revertedSHA := "3333333" + strings.Repeat("3", 33)
	revertSHA := "4444444" + strings.Repeat("4", 33)

	e.mockGitCheck(t, func(q protocol.GitCheck) protocol.GitResult {
		var places []protocol.CommitPlace
		for _, sha := range q.SHAs {
			switch sha {
			case oldMainSHA, oldMainSHA2:
				places = append(places, protocol.CommitPlace{SHA: sha, Subject: "round1", Main: protocol.PlaceAncestor})
			case newBranchSHA:
				places = append(places, protocol.CommitPlace{SHA: sha, Subject: "round2", Main: protocol.PlaceNo})
			default:
				places = append(places, protocol.CommitPlace{SHA: sha, Main: protocol.PlaceAncestor})
			}
		}
		return protocol.GitResult{Main: "main", Commits: places}
	})

	insertCommit := func(sha, reverts, reqCode string, at time.Time) {
		t.Helper()
		_, err := e.st.DB().Exec(
			`INSERT INTO commits(project_id, sha, subject, committed_at, reverts, reqs, source, session_key, created_at) VALUES(?, ?, 's', ?, ?, ?, 'git', ?, ?)`,
			e.projID, sha, at.UTC().Format(time.RFC3339Nano), reverts, ","+reqCode+",", e.pmKey, at.UTC().Format(time.RFC3339Nano),
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	insertChange := func(reqID, from, to string, at time.Time) {
		t.Helper()
		_, err := e.st.DB().Exec(
			`INSERT INTO status_changes(id, requirement_id, from_status, to_status, actor, at) VALUES(?, ?, ?, ?, 'user', ?)`,
			protocol.NewID(), reqID, from, to, at.UTC().Format(time.RFC3339Nano),
		)
		if err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	// 场景 1：旧轮在 main，新一轮在分支未合入 main
	r1, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "多轮-新轮未合入", Status: store.ReqDone})
	if err != nil {
		t.Fatal(err)
	}
	insertCommit(oldMainSHA, "", r1.Code, t0)
	insertChange(r1.ID, store.ReqInProgress, store.ReqReview, t0.Add(time.Minute))
	insertChange(r1.ID, store.ReqReview, store.ReqInProgress, t0.Add(2*time.Minute)) // 退回
	insertCommit(newBranchSHA, "", r1.Code, t0.Add(3*time.Minute))
	insertChange(r1.ID, store.ReqInProgress, store.ReqReview, t0.Add(4*time.Minute))
	insertChange(r1.ID, store.ReqReview, store.ReqDone, t0.Add(5*time.Minute))

	if to := e.h.commitHint(e.ctx, r1, ""); to != e.pmKey {
		t.Fatalf("多轮场景下新一轮提交未合入 main 应唤醒 PM，实际 %q", to)
	}
	tells1 := e.pmTells(t, r1.ID)
	if len(tells1) != 1 || !strings.Contains(tells1[0].Answer, "2222222") || strings.Contains(tells1[0].Answer, "1111111") {
		t.Fatalf("应仅提示第二轮未合入提交 2222222：%+v", tells1)
	}

	// 场景 2：旧轮在 main，退回后新一轮无新提交记录 → 应唤醒 PM 按默认提交提示处理
	r2, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "多轮-新轮无提交", Status: store.ReqDone})
	if err != nil {
		t.Fatal(err)
	}
	insertCommit(oldMainSHA2, "", r2.Code, t0)
	insertChange(r2.ID, store.ReqInProgress, store.ReqReview, t0.Add(time.Minute))
	insertChange(r2.ID, store.ReqReview, store.ReqInProgress, t0.Add(2*time.Minute))
	insertChange(r2.ID, store.ReqInProgress, store.ReqReview, t0.Add(4*time.Minute))
	insertChange(r2.ID, store.ReqReview, store.ReqDone, t0.Add(5*time.Minute))

	if to := e.h.commitHint(e.ctx, r2, ""); to != e.pmKey {
		t.Fatalf("退回后新一轮无提交记录应唤醒 PM：%q", to)
	}
	tells2 := e.pmTells(t, r2.ID)
	if len(tells2) != 1 || !strings.Contains(tells2[0].Answer, "按项目设置提交这条需求的改动（不推送）") {
		t.Fatalf("新一轮无提交应走默认提交提示：%+v", tells2)
	}

	// 场景 3：提交已被 revert 且没有替代提交 → 应唤醒 PM 提交
	r3, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "已回滚", Status: store.ReqDone})
	if err != nil {
		t.Fatal(err)
	}
	insertCommit(revertedSHA, "", r3.Code, t0)
	insertCommit(revertSHA, revertedSHA, r3.Code, t0.Add(time.Minute))
	if to := e.h.commitHint(e.ctx, r3, ""); to != e.pmKey {
		t.Fatalf("提交已回滚时应唤醒 PM：%q", to)
	}
}

// 无法确认合入状态时的降级策略（R-696）：
// 设备离线 / 找不到提交 / 仓库无 main/master 分支 / 查询超时取消 → 均不静默跳过，降级唤醒 PM 核对合入。
func TestCommitHintDegradedFallbacks(t *testing.T) {
	sha := "abcdef1" + strings.Repeat("0", 33)

	t.Run("设备离线", func(t *testing.T) {
		e := newCommitHintEnv(t, "/repo/r696") // 未挂 deviceConn，模拟离线
		r, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "设备离线", Status: store.ReqDone})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, sha, "feat: offline", r.Code); err != nil {
			t.Fatal(err)
		}
		if to := e.h.commitHint(e.ctx, r, ""); to != e.pmKey {
			t.Fatalf("设备离线无法确认合入时应降级唤醒 PM：%q", to)
		}
		tells := e.pmTells(t, r.ID)
		if len(tells) != 1 || tells[0].FYI || !strings.Contains(tells[0].Answer, "abcdef1") || !strings.Contains(tells[0].Answer, "无法检查本机仓库") {
			t.Fatalf("降级提示内容不对：%+v", tells)
		}
	})

	t.Run("本机仓库找不到提交", func(t *testing.T) {
		e := newCommitHintEnv(t, "/repo/r696")
		e.mockGitCheck(t, func(q protocol.GitCheck) protocol.GitResult {
			return protocol.GitResult{Main: "main", Commits: []protocol.CommitPlace{{SHA: sha, Main: protocol.PlaceUnknown}}}
		})
		r, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "找不到提交", Status: store.ReqDone})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, sha, "feat: missing", r.Code); err != nil {
			t.Fatal(err)
		}
		if to := e.h.commitHint(e.ctx, r, ""); to != e.pmKey {
			t.Fatalf("找不到提交时应唤醒 PM 核对：%q", to)
		}
		tells := e.pmTells(t, r.ID)
		if len(tells) != 1 || !strings.Contains(tells[0].Answer, "本机仓库中找不到") || !strings.Contains(tells[0].Answer, "abcdef1") {
			t.Fatalf("找不到提交提示不对：%+v", tells)
		}
	})

	t.Run("仓库无主分支", func(t *testing.T) {
		e := newCommitHintEnv(t, "/repo/r696")
		e.mockGitCheck(t, func(q protocol.GitCheck) protocol.GitResult {
			return protocol.GitResult{Main: "", Commits: []protocol.CommitPlace{{SHA: sha, Main: protocol.PlaceUnknown}}}
		})
		r, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "无主分支", Status: store.ReqDone})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, sha, "feat: nomain", r.Code); err != nil {
			t.Fatal(err)
		}
		if to := e.h.commitHint(e.ctx, r, ""); to != e.pmKey {
			t.Fatalf("找不到主分支时应唤醒 PM 核对：%q", to)
		}
		tells := e.pmTells(t, r.ID)
		if len(tells) != 1 || !strings.Contains(tells[0].Answer, "找不到 main / master 主分支") {
			t.Fatalf("无主分支提示不对：%+v", tells)
		}
	})

	t.Run("查询超时取消", func(t *testing.T) {
		e := newCommitHintEnv(t, "/repo/r696")
		// 挂上一个不回音的假连接，配合短超时 ctx 验证不阻塞且降级唤醒
		done := make(chan struct{})
		dc := &deviceConn{dev: e.dev, out: make(chan protocol.Envelope, 4), done: done}
		e.h.mu.Lock()
		e.h.conns[e.dev.ID] = dc
		e.h.mu.Unlock()
		t.Cleanup(func() {
			close(done)
			e.h.mu.Lock()
			delete(e.h.conns, e.dev.ID)
			e.h.mu.Unlock()
		})
		r, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "查询超时", Status: store.ReqDone})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.st.LinkCommit(e.ctx, e.projID, e.pmKey, sha, "feat: timeout", r.Code); err != nil {
			t.Fatal(err)
		}
		// gitCheck 在短超时 ctx 上取消，外层用未取消 ctx 落库消息：先测 checkCommitsForPM 快速返回
		shortCtx, cancel := context.WithTimeout(e.ctx, 40*time.Millisecond)
		defer cancel()
		start := time.Now()
		res, why := e.h.checkCommitsForPM(shortCtx, e.projID, e.pmKey, []string{sha})
		if res != nil || why == "" {
			t.Fatalf("超时应返回 nil 和原因：res=%+v why=%q", res, why)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("超时控制未生效，耗时 %v", time.Since(start))
		}
	})
}
