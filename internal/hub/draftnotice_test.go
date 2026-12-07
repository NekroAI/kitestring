package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-668：会话记下的草稿进用户的「待处理」，按会话合并推送；放行 / 搁置后离开，只改内容不离开；
// 主调度 / 主助理放行的只告知，撤回放行后回到草稿条目，「知道了」后离开；用户在网页新建的不进。
func TestDraftNoticeR668(t *testing.T) {
	old := draftPushWindow
	draftPushWindow = time.Hour // 测试里不让定时器自己发，手动取这一批
	defer func() { draftPushWindow = old }()

	e := newR627Env(t)
	ctx := context.Background()
	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/tmp/r668", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE projects SET agent_release = 1 WHERE id = ?`, pid); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	mkSess := func(key, role, name string) {
		t.Helper()
		x := store.Session{Key: key, Tool: protocol.ToolClaude, SessionID: key, DeviceID: e.dev.ID, ProjectID: pid, Title: name, StartedAt: now, LastActiveAt: now, StateSince: now, State: store.StateRunning}
		if err := e.st.SaveSession(ctx, x); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.SetRole(ctx, key, role); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.DB().Exec(`UPDATE sessions SET name = ? WHERE key = ?`, name, key); err != nil {
			t.Fatal(err)
		}
	}
	aide, pm := "claude:r668-aide", "claude:r668-pm"
	mkSess(aide, roles.Aide, "助理会话")
	mkSess(pm, roles.PM, "调度会话")

	create := func(key, title, why string) store.Requirement {
		t.Helper()
		var out store.Requirement
		e.do(e.agent, "POST", "/api/agent/requirements", map[string]any{"title": title, "why": why, "session_key": key}, &out, 200)
		return out
	}
	get := func(code string) store.Requirement {
		t.Helper()
		r, err := e.st.GetRequirement(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// 1. 会话记下的草稿带上谁记的、为什么记，进待处理；用户在网页新建的没有
	r1 := create(aide, "草稿一", "用户说找不到草稿")
	r2 := create(aide, "草稿二", "")
	r3 := create(pm, "调度记的", "排期时发现")
	n := get(r1.Code).DraftNotice
	if n == nil || n.Session != aide || n.Role != roles.Aide || n.SessionTitle != "助理会话" || n.Why != "用户说找不到草稿" || !n.Active() {
		t.Fatalf("draft notice not recorded: %+v", n)
	}
	if k := store.DraftNoticeKind(get(r1.Code)); k != store.NoticeDraft {
		t.Fatalf("kind = %q", k)
	}
	var web store.Requirement
	e.do(e.owner, "POST", "/api/requirements", map[string]any{"title": "我自己建的", "status": "draft", "project_id": pid}, &web, 200)
	if get(web.Code).DraftNotice != nil {
		t.Fatal("user-created draft must not enter inbox")
	}
	// why 超长整条拒收（原则第 13 条）
	e.do(e.agent, "POST", "/api/agent/requirements", map[string]any{"title": "太长", "why": strings.Repeat("长", store.ReasonMax+1), "session_key": aide}, nil, 400)

	// 2. 同一会话连记的合并成一条推送；不同会话各一条
	pid1, m, path, _, ok := e.h.takeDraftPush(aide)
	if !ok || pid1 != pid || m.Title != "新草稿 "+r1.Code+"、"+r2.Code || !strings.HasPrefix(m.Body, "主助理「助理会话」记下了 2 条草稿：草稿一；草稿二") || !strings.Contains(path, "?a=f:"+r1.Code) || m.Tag != "draft:"+r1.Code {
		t.Fatalf("merged push wrong: ok=%v %+v path=%s", ok, m, path)
	}
	if !wantsDecision(m.Event) {
		t.Fatalf("draft push must follow decision subscription: %s", m.Event)
	}
	if _, m3, _, _, ok := e.h.takeDraftPush(pm); !ok || m3.Title != "新草稿 "+r3.Code || m3.Body != "主调度「调度会话」记下了草稿：调度记的" {
		t.Fatalf("pm push wrong: %+v", m3)
	}

	// 3. 只改内容不离开待处理；放行（改为待开始）、搁置后离开
	cur := get(r1.Code)
	e.do(e.owner, "PUT", "/api/requirements/"+r1.Code, map[string]any{"title": "草稿一改", "detail": "补上细节", "status": "draft", "priority": cur.Priority}, nil, 200)
	if store.DraftNoticeKind(get(r1.Code)) != store.NoticeDraft {
		t.Fatal("editing content must keep the draft in inbox")
	}
	e.do(e.owner, "PUT", "/api/requirements/"+r1.Code, map[string]any{"title": "草稿一改", "detail": "补上细节", "status": "ready", "priority": cur.Priority}, nil, 200)
	if x := get(r1.Code); store.DraftNoticeKind(x) != "" || x.DraftNotice.Cleared == nil {
		t.Fatalf("released by user must leave inbox: %+v", x.DraftNotice)
	}
	e.do(e.owner, "PUT", "/api/requirements/"+r2.Code, map[string]any{"title": "草稿二", "status": "shelved", "priority": "P2"}, nil, 200)
	if store.DraftNoticeKind(get(r2.Code)) != "" {
		t.Fatal("shelved draft must leave inbox")
	}
	// 这一批都处理完后，推送标签不再算在「仍在待处理」里
	if tags, _ := e.h.draftPushTags(ctx); tags["draft:"+r1.Code] || !tags["draft:"+r3.Code] {
		t.Fatalf("active draft push tags wrong: %v", tags)
	}

	// 4. 主调度放行的只告知（不计件数）；撤回放行回到草稿条目；再放行后「知道了」离开
	e.do(e.agent, "POST", "/api/agent/requirements/"+r3.Code+"/status", map[string]any{"status": "ready", "reason": "做法明确", "session_key": pm}, nil, 200)
	if k := store.DraftNoticeKind(get(r3.Code)); k != store.NoticeReleased {
		t.Fatalf("released by pm should be informational, got %q", k)
	}
	sp := scopeProjects(t, e.h, ctx)
	if p := findScopeProject(sp, pid); p == nil || p.Noted != 0 {
		t.Fatalf("released draft must not be counted: %+v", p)
	}
	e.do(e.owner, "POST", "/api/requirements/"+r3.Code+"/release/withdraw", map[string]any{}, nil, 200)
	if k := store.DraftNoticeKind(get(r3.Code)); k != store.NoticeDraft {
		t.Fatalf("withdrawn release should return to draft item, got %q", k)
	}
	sp = scopeProjects(t, e.h, ctx)
	if p := findScopeProject(sp, pid); p == nil || p.Noted != 1 {
		t.Fatalf("draft should be counted once: %+v", p)
	}
	e.do(e.agent, "POST", "/api/agent/requirements/"+r3.Code+"/status", map[string]any{"status": "ready", "reason": "补清楚了", "session_key": pm}, nil, 200)
	e.do(e.owner, "POST", "/api/requirements/"+r3.Code+"/notice/ack", nil, nil, 200)
	if x := get(r3.Code); store.DraftNoticeKind(x) != "" || x.Status != store.ReqReady {
		t.Fatalf("ack should leave inbox and keep status: %s %+v", x.Status, x.DraftNotice)
	}
	// 「知道了」之后再撤回放行，同样回到草稿条目
	e.do(e.owner, "POST", "/api/requirements/"+r3.Code+"/release/withdraw", map[string]any{}, nil, 200)
	if k := store.DraftNoticeKind(get(r3.Code)); k != store.NoticeDraft {
		t.Fatalf("withdraw after ack should return to draft item, got %q", k)
	}
}

func wantsDecision(event string) bool {
	return pushWants(store.NotifyConfig{}, event)
}

func scopeProjects(t *testing.T, h *Hub, ctx context.Context) []ScopePendingProject {
	t.Helper()
	out, err := h.computeScopesPending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return out.Body.Projects
}

func findScopeProject(list []ScopePendingProject, pid string) *ScopePendingProject {
	for i := range list {
		if list[i].ProjectID == pid {
			return &list[i]
		}
	}
	return nil
}
