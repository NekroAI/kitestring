package hub

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/store"
)

// R-416：默认名取工作目录名-工具（Windows 路径、太长、带冒号也稳定可用）；自报名字的校验。
func TestDefaultName(t *testing.T) {
	for _, c := range []struct {
		x    store.Session
		want string
	}{
		{store.Session{Cwd: "/Users/a/Projects/kitestring", Tool: "claude"}, "kitestring-claude"},
		{store.Session{Cwd: `D:\work\game\`, Tool: "codex"}, "game-codex"},
		{store.Session{Cwd: "", ProjectName: "kite", Tool: "dsh"}, "kite-dsh"},
		{store.Session{Cwd: "/x/a:b c", Tool: "claude"}, "a-b-c-claude"},
		{store.Session{Cwd: "/x/rollcall-squad", Tool: "claude"}, "rollcall-squad-claude"},
		{store.Session{Cwd: "/x/abcdefghijklmnopqrstuvwxyz", Tool: "claude"}, "abcdefghijklmnopqrstuvwx-claude"},
	} {
		if got := defaultName(c.x); got != c.want {
			t.Errorf("defaultName(%q) = %q，want %q", c.x.Cwd, got, c.want)
		}
	}
	for _, bad := range []string{"", "  ", "pm", "主助理", "参谋", "claude:x", "甲：乙", "一二三四五六七八九十一二三四五六七八九十一"} {
		if _, err := cleanName(bad); err == nil {
			t.Errorf("cleanName(%q) 应报错", bad)
		}
	}
	// R-637：和身份重名时报错给出能直接通过校验的建议名
	reSug := regexp.MustCompile(`可改用「([^」]+)」`)
	for _, roleName := range []string{"pm", "主助理", "参谋", "dev", "advisor", "none"} {
		_, err := cleanName(roleName)
		if err == nil {
			t.Fatalf("cleanName(%q) 应报错", roleName)
		}
		m := reSug.FindStringSubmatch(err.Error())
		if len(m) != 2 {
			t.Fatalf("cleanName(%q) 报错缺少建议名：%v", roleName, err)
		}
		if _, err2 := cleanName(m[1]); err2 != nil {
			t.Fatalf("建议名 %q 应可直接通过 cleanName，实际报错：%v", m[1], err2)
		}
	}
	if n, err := cleanName("  美术  助手 "); err != nil || n != "美术 助手" {
		t.Errorf("名字应去掉多余空白：%q %v", n, err)
	}
	if _, err := cleanNote("一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十一"); err == nil {
		t.Error("说明超过 40 字应报错")
	}
}

// R-637：session name / role --name 与身份重名时给出按工具名或序号生成的可用建议名，且避开同项目已有在线会话名；
// 同时验证 GET /api/agent/requirements 的逗号状态筛选与 GET /api/agent/plans。
func TestR637SessionNameSuggestAndAgentLists(t *testing.T) {
	e := newShareEnv(t)
	tok := "kst_r637-test"
	dev, err := e.st.CreateDevice(e.ctx, "dev-r637", HashToken(tok))
	if err != nil {
		t.Fatal(err)
	}
	p1ID, err := e.st.ResolveProject(e.ctx, dev.ID, "/tmp/proj-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	p2ID, err := e.st.ResolveProject(e.ctx, dev.ID, "/tmp/proj-b", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE sessions SET project_id = ? WHERE key IN (?, ?, ?)`, p1ID, e.dev1, e.dev2, e.dev3); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE plans SET project_id = ? WHERE id = ?`, p1ID, e.plan.ID); err != nil {
		t.Fatal(err)
	}
	rOther, err := e.st.CreateRequirement(e.ctx, store.Requirement{Title: "其他项目需求", ProjectID: p2ID, Status: store.ReqReady})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreatePlan(e.ctx, store.Plan{Title: "其他项目计划", ProjectID: p2ID, Status: store.PlanDone}, []store.StageInput{
		{Title: "阶段一", Requirements: []string{rOther.ID}},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. ks session name 起名与身份重名：报错带「主助理-claude」，按建议改名直接成功
	raw := e.agent(tok, "POST", "/api/agent/sessions/name", map[string]any{
		"session_key": e.dev1,
		"name":        "主助理",
	}, nil, http.StatusBadRequest)
	if !strings.Contains(string(raw), "可改用「主助理-claude」") {
		t.Fatalf("应返回建议名 主助理-claude，实际：%s", raw)
	}
	e.agent(tok, "POST", "/api/agent/sessions/name", map[string]any{
		"session_key": e.dev1,
		"name":        "主助理-claude",
	}, nil, http.StatusOK)

	// 2. 建议名已被同项目另一会话占用时，自动给带序号的可用建议名「主助理-claude-2」
	raw2 := e.agent(tok, "POST", "/api/agent/sessions/name", map[string]any{
		"session_key": e.dev2,
		"name":        "主助理",
	}, nil, http.StatusBadRequest)
	if !strings.Contains(string(raw2), "可改用「主助理-claude-2」") {
		t.Fatalf("已有 主助理-claude 时应建议 主助理-claude-2，实际：%s", raw2)
	}
	e.agent(tok, "POST", "/api/agent/sessions/name", map[string]any{
		"session_key": e.dev2,
		"name":        "主助理-claude-2",
	}, nil, http.StatusOK)

	// 3. ks role --name 与身份重名同样返回建议名
	rawRole := e.agent(tok, "POST", "/api/agent/sessions/role", map[string]any{
		"session_key": e.dev3,
		"role":        "dev",
		"name":        "dev",
	}, nil, http.StatusBadRequest)
	if !strings.Contains(string(rawRole), "可改用「dev-claude」") {
		t.Fatalf("ks role --name 应返回建议名 dev-claude，实际：%s", rawRole)
	}

	// 4. GET /api/agent/requirements 支持逗号分隔 --status 且拒绝非法状态
	var reqRes struct {
		Requirements []store.Requirement `json:"requirements"`
	}
	e.agent(tok, "GET", "/api/agent/requirements?session_key="+e.dev1+"&status=in_progress,review", nil, &reqRes, http.StatusOK)
	for _, r := range reqRes.Requirements {
		if r.Status != store.ReqInProgress && r.Status != store.ReqReview {
			t.Fatalf("状态筛选不生效：%s 状态为 %s", r.Code, r.Status)
		}
	}
	e.agent(tok, "GET", "/api/agent/requirements?session_key="+e.dev1+"&status=invalid_status", nil, nil, http.StatusBadRequest)

	// 5. GET /api/agent/plans 默认按项目过滤，支持 status 过滤与 all=true，拒绝非法状态
	var planRes struct {
		Plans []store.Plan `json:"plans"`
	}
	e.agent(tok, "GET", "/api/agent/plans?session_key="+e.dev1, nil, &planRes, http.StatusOK)
	if len(planRes.Plans) != 1 || planRes.Plans[0].Code != e.plan.Code {
		t.Fatalf("默认应返回当前项目的计划 %s，实际：%d 条", e.plan.Code, len(planRes.Plans))
	}
	e.agent(tok, "GET", "/api/agent/plans?session_key="+e.dev1+"&status=draft,active", nil, &planRes, http.StatusOK)
	if len(planRes.Plans) == 0 {
		t.Fatalf("status=draft,active 应命中计划")
	}
	e.agent(tok, "GET", "/api/agent/plans?session_key="+e.dev1+"&status=done", nil, &planRes, http.StatusOK)
	if len(planRes.Plans) != 0 {
		t.Fatalf("当前项目 status=done 应返回 0 条，实际 %d 条", len(planRes.Plans))
	}
	e.agent(tok, "GET", "/api/agent/plans?session_key="+e.dev1+"&all=true", nil, &planRes, http.StatusOK)
	if len(planRes.Plans) != 2 {
		t.Fatalf("all=true 应返回 2 条计划，实际 %d 条", len(planRes.Plans))
	}
	e.agent(tok, "GET", "/api/agent/plans?session_key="+e.dev1+"&status=bogus", nil, nil, http.StatusBadRequest)
}
