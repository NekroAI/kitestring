package e2e

import (
	"os/exec"
	"testing"

	"github.com/NekroAI/kitestring/internal/store"
)

// R-51：误识别的目录可以隐藏，或并入真正的项目（会话、需求跟着走）。
func TestProjectHideAndMerge(t *testing.T) {
	e := setup(t)
	a, b := t.TempDir(), t.TempDir() // 两个不在 git 里的目录：各自成为一个项目
	hook(t, "claude", map[string]any{"session_id": "pm-a", "cwd": a, "hook_event_name": "UserPromptSubmit", "prompt": "x", "prompt_id": "p"})
	hook(t, "claude", map[string]any{"session_id": "pm-b", "cwd": b, "hook_event_name": "UserPromptSubmit", "prompt": "x", "prompt_id": "p"})
	e.waitFor("两个会话都归了项目", func() bool {
		return e.session("claude:pm-a").ProjectID != "" && e.session("claude:pm-b").ProjectID != ""
	})
	pa, pb := e.session("claude:pm-a").ProjectID, e.session("claude:pm-b").ProjectID
	if pa == pb {
		t.Fatal("两个目录应是两个项目")
	}
	var r store.Requirement
	e.call("POST", "/api/requirements", map[string]any{"title": "误放的需求", "project_id": pa}, &r)

	list := func() []store.Project {
		var out struct {
			Projects []store.Project `json:"projects"`
		}
		e.call("GET", "/api/projects", nil, &out)
		return out.Projects
	}
	find := func(id string) *store.Project {
		for _, p := range list() {
			if p.ID == id {
				return &p
			}
		}
		return nil
	}

	// 隐藏：只改 hidden，其它设置不变
	e.call("PUT", "/api/projects/"+pa, map[string]any{"name": "a", "doc_root": "", "hidden": true}, nil)
	if p := find(pa); p == nil || !p.Hidden || !p.AutoDispatch {
		t.Fatalf("隐藏后应标记 hidden、自动送达不变：%+v", p)
	}

	// 不能合并到自己
	if code, _ := e.try("POST", "/api/projects/"+pa+"/merge", map[string]any{"into": pa}); code != 400 {
		t.Fatalf("合并到自己应被拒绝：%d", code)
	}
	// 合并：a 消失，会话和需求归到 b
	e.call("POST", "/api/projects/"+pa+"/merge", map[string]any{"into": pb}, nil)
	if find(pa) != nil {
		t.Fatal("合并后原项目应删除")
	}
	if got := e.session("claude:pm-a").ProjectID; got != pb {
		t.Fatalf("会话应改归目标项目：%s", got)
	}
	var got store.Requirement
	e.call("GET", "/api/requirements/"+r.Code, nil, &got)
	if got.ProjectID != pb {
		t.Fatalf("需求应改归目标项目：%s", got.ProjectID)
	}
	// 之后该目录的新会话也归到 b
	hook(t, "claude", map[string]any{"session_id": "pm-a2", "cwd": a, "hook_event_name": "UserPromptSubmit", "prompt": "x", "prompt_id": "p"})
	e.waitFor("新会话归到合并后的项目", func() bool { return e.session("claude:pm-a2").ProjectID == pb })
}

func initGitRepoWithRemote(t *testing.T, remote string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"remote", "add", "origin", remote},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// R-685：合并两个带不同 git remote 的项目后，旧目录活跃会话继续上报与新目录使用原 remote 上报均归入目标项目，不再重建被合并项目。
func TestProjectMergeWithGitRemotes(t *testing.T) {
	e := setup(t)
	repoA := initGitRepoWithRemote(t, "https://github.com/acme/rollcall-assets.git")
	repoB := initGitRepoWithRemote(t, "https://github.com/acme/rollcall-squad.git")

	hook(t, "claude", map[string]any{"session_id": "gm-a", "cwd": repoA, "hook_event_name": "UserPromptSubmit", "prompt": "hi", "prompt_id": "p1"})
	hook(t, "claude", map[string]any{"session_id": "gm-b", "cwd": repoB, "hook_event_name": "UserPromptSubmit", "prompt": "hi", "prompt_id": "p1"})
	e.waitFor("两个带 git remote 的会话都归了各自项目", func() bool {
		return e.session("claude:gm-a").ProjectID != "" && e.session("claude:gm-b").ProjectID != ""
	})
	pa, pb := e.session("claude:gm-a").ProjectID, e.session("claude:gm-b").ProjectID
	if pa == pb {
		t.Fatal("不同 git remote 的目录应是两个项目")
	}

	listProjects := func() []store.Project {
		var out struct {
			Projects []store.Project `json:"projects"`
		}
		e.call("GET", "/api/projects", nil, &out)
		return out.Projects
	}

	// 将 A 并入 B
	e.call("POST", "/api/projects/"+pa+"/merge", map[string]any{"into": pb}, nil)
	if ps := listProjects(); len(ps) != 1 || ps[0].ID != pb {
		t.Fatalf("合并后应只剩目标项目 B，实际：%+v", ps)
	}
	if got := e.session("claude:gm-a").ProjectID; got != pb {
		t.Fatalf("合并后旧会话应归到 B：%s", got)
	}

	// 场景 1：原 A 目录的活跃会话立刻继续上报事件，不应重建 A，也不应把会话拆回
	hook(t, "claude", map[string]any{"session_id": "gm-a", "cwd": repoA, "hook_event_name": "PreToolUse", "tool_name": "Read", "tool_use_id": "tu-1"})
	hook(t, "claude", map[string]any{"session_id": "gm-a", "cwd": repoA, "hook_event_name": "UserPromptSubmit", "prompt": "continue", "prompt_id": "p2"})
	e.waitFor("旧目录活跃会话继续上报后仍归属目标项目 B", func() bool {
		s := e.session("claude:gm-a")
		return s.ProjectID == pb && s.LastPrompt == "continue"
	})
	if ps := listProjects(); len(ps) != 1 || ps[0].ID != pb {
		t.Fatalf("旧目录继续上报后不应重建源项目，实际：%+v", ps)
	}

	// 场景 2：新建目录（模拟新 worktree / 另一台设备）使用原 A 的 git remote（不同 URL 写法）上报，应自动归入 B
	repoANew := initGitRepoWithRemote(t, "git@github.com:acme/rollcall-assets.git")
	hook(t, "claude", map[string]any{"session_id": "gm-a-new", "cwd": repoANew, "hook_event_name": "UserPromptSubmit", "prompt": "new wt", "prompt_id": "p3"})
	e.waitFor("新目录使用原 A remote 上报自动归入 B", func() bool {
		return e.session("claude:gm-a-new").ProjectID == pb
	})
	if ps := listProjects(); len(ps) != 1 || ps[0].ID != pb {
		t.Fatalf("新目录使用原 remote 上报后仍应只有目标项目 B，实际：%+v", ps)
	}
}
