package e2e

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-593（D-9957）：进行中之后按用户原话改验收标准——带 user_said 且本会话近 30 分钟有用户亲手输入即可改；
// 没有亲手输入（只有自动消息）的会话被拒；原话超长整条拒收；approval 与 user_said 只填一个；什么都不带时提示三种依据；
// 用户在网页一键撤回：恢复改前内容、修改记录标为已撤回、通知改的会话；之后又改过的不能一键撤回；普通修改不能一键撤回。
func TestEditUserSaid(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(10 * time.Second)
	ctx := context.Background()
	hook(t, "claude", map[string]any{"session_id": "us-dev", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "验收标准第 2 条改成导出全部数据", "prompt_id": "p0"})
	// 只收到过后台任务通知（自动消息）的会话：没有用户亲手输入
	hook(t, "claude", map[string]any{"session_id": "us-pm", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "<task-notification><summary>Background command \"build\" completed</summary></task-notification>", "prompt_id": "p0"})
	e.waitFor("会话入库", func() bool { return e.session("claude:us-dev").ProjectID != "" && e.session("claude:us-pm").ProjectID != "" })
	if e.session("claude:us-dev").LastUserInputAt == nil || e.session("claude:us-pm").LastUserInputAt != nil {
		t.Fatalf("用户亲手输入的记录不对：dev %v pm %v", e.session("claude:us-dev").LastUserInputAt, e.session("claude:us-pm").LastUserInputAt)
	}
	for k, r := range map[string]string{"claude:us-pm": "pm", "claude:us-dev": "dev"} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": k, "role": r}, nil); err != nil {
			t.Fatal(err)
		}
	}
	var r store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": "导出", "detail": "说明", "acceptance": "1. 导出当前页", "session_key": "claude:us-dev"}, &r); err != nil {
		t.Fatal(err)
	}
	e.call("PUT", "/api/requirements/"+r.Code, map[string]any{"project_id": r.ProjectID, "title": r.Title, "detail": r.Detail, "acceptance": r.Acceptance, "status": "ready"}, nil)
	if err := c.Do(ctx, "POST", "/agent/sessions/claude:us-dev/link", map[string]any{"requirement": r.Code}, nil); err != nil {
		t.Fatal(err)
	}
	edit := func(key string, body map[string]any) (store.Requirement, error) {
		var out store.Requirement
		body["session_key"] = key
		err := c.Do(ctx, "POST", "/agent/requirements/"+r.Code+"/edit", body, &out)
		return out, err
	}
	get := func() store.Requirement {
		var out store.Requirement
		e.call("GET", "/api/requirements/"+r.Code, nil, &out)
		return out
	}
	lastEdit := func() store.Decision {
		for _, f := range get().Feedback {
			if f.Kind == store.KindEdit {
				return f
			}
		}
		t.Fatal("没有修改记录")
		return store.Decision{}
	}
	mustFail := func(err error, want, what string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s：应报「%s」，实际 %v", what, want, err)
		}
	}

	// 什么都不带：拒绝，并说明三种依据
	_, err := edit("claude:us-dev", map[string]any{"acceptance": "1. 导出全部"})
	for _, want := range []string{"user_said", "approval", "decision_raise", "30 分钟"} {
		mustFail(err, want, "不带依据")
	}
	// 两个都带：拒绝
	_, err = edit("claude:us-dev", map[string]any{"acceptance": "1. 导出全部", "user_said": "改成导出全部", "approval": "D-1"})
	mustFail(err, "只填一个", "approval 与 user_said 同时带")
	// 原话超长：整条拒收，写明上限和实际字数
	_, err = edit("claude:us-dev", map[string]any{"acceptance": "1. 导出全部", "user_said": strings.Repeat("改", 1001)})
	mustFail(err, "1001 字", "原话超长")
	// 没有用户亲手输入的会话（PM 只收到过自动消息）：拒绝
	_, err = edit("claude:us-pm", map[string]any{"acceptance": "1. 导出全部", "user_said": "改成导出全部"})
	mustFail(err, "没有用户亲手输入", "没有亲手输入的会话")
	if got := get(); got.Acceptance != "1. 导出当前页" {
		t.Fatalf("被拒的修改不应生效：%q", got.Acceptance)
	}

	// 带原话、本会话刚有用户输入：直接改
	said := "验收标准第 2 条改成导出全部数据"
	got, err := edit("claude:us-dev", map[string]any{"acceptance": "1. 导出全部数据", "user_said": said, "reason": "用户在对话里补充"})
	if err != nil {
		t.Fatalf("带原话应能改：%v", err)
	}
	if got.Acceptance != "1. 导出全部数据" {
		t.Fatalf("验收标准没改：%q", got.Acceptance)
	}
	ed := lastEdit()
	if !strings.Contains(ed.Answer, "按用户原话改") {
		t.Fatalf("修改记录应写按用户原话改：%q", ed.Answer)
	}
	if b, ok := store.EditBasisOf(ed); !ok || b.Kind != store.EditBasisSaid || b.Said != said {
		t.Fatalf("修改记录应存这句原话：%+v %v", b, ok)
	}

	// 用户一键撤回：恢复改前、记录标已撤回、通知改的会话
	e.call("POST", "/api/requirements/"+r.Code+"/edits/"+ed.Code+"/withdraw", map[string]any{}, nil)
	if got := get(); got.Acceptance != "1. 导出当前页" || got.Status != store.ReqInProgress {
		t.Fatalf("撤回后应恢复改前内容且不动状态：%q %s", got.Acceptance, got.Status)
	}
	if ed2 := lastEdit(); ed2.Code != ed.Code || ed2.CloseReason == "" {
		t.Fatalf("修改记录应标为已撤回：%+v", ed2)
	}
	var decs struct {
		Decisions []store.Decision `json:"decisions"`
	}
	e.call("GET", "/api/decisions", nil, &decs)
	told := false
	for _, d := range decs.Decisions {
		if d.Kind == store.KindTell && d.SessionKey == "claude:us-dev" && d.RequirementID == r.ID && strings.Contains(d.Answer, "撤回") && strings.Contains(d.Answer, ed.Code) {
			told = true
		}
	}
	if !told {
		t.Fatal("撤回后应通知改的会话")
	}
	// 再撤回一次：409
	if code, body := e.try("POST", "/api/requirements/"+r.Code+"/edits/"+ed.Code+"/withdraw", map[string]any{}); code != http.StatusConflict {
		t.Fatalf("重复撤回应 409：%d %s", code, body)
	}

	// 之后又改过：不能一键撤回
	if _, err := edit("claude:us-dev", map[string]any{"acceptance": "1. 导出全部数据", "user_said": said}); err != nil {
		t.Fatal(err)
	}
	ed3 := lastEdit()
	cur := get()
	e.call("PUT", "/api/requirements/"+r.Code, map[string]any{"project_id": cur.ProjectID, "title": cur.Title, "detail": cur.Detail, "acceptance": "1. 用户自己改的"}, nil)
	if code, body := e.try("POST", "/api/requirements/"+r.Code+"/edits/"+ed3.Code+"/withdraw", map[string]any{}); code != http.StatusConflict || !strings.Contains(body, "之后又改过") {
		t.Fatalf("之后又改过应 409：%d %s", code, body)
	}
	if got := get(); got.Acceptance != "1. 用户自己改的" {
		t.Fatalf("拒绝撤回时不应改内容：%q", got.Acceptance)
	}

	// 普通修改（没有依据）不能一键撤回
	if _, err := edit("claude:us-dev", map[string]any{"title": "导出 v2"}); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.try("POST", "/api/requirements/"+r.Code+"/edits/"+lastEdit().Code+"/withdraw", map[string]any{}); code != http.StatusBadRequest {
		t.Fatalf("普通修改不能一键撤回：%d", code)
	}
	// 撤回只在网页路由上：会话用设备凭据调不到
	if err := c.Do(ctx, "POST", "/requirements/"+r.Code+"/edits/"+ed3.Code+"/withdraw", map[string]any{}, nil); err == nil {
		t.Fatal("会话不应能撤回修改")
	}
	// 草稿 / 待开始照旧可以直接改，带了 user_said 也不记依据
	var r2 store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": "草稿", "acceptance": "1. a", "session_key": "claude:us-pm"}, &r2); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/requirements/"+r2.Code+"/edit", map[string]any{"acceptance": "1. b", "user_said": "随便", "session_key": "claude:us-pm"}, nil); err != nil {
		t.Fatalf("草稿改验收标准不需要依据：%v", err)
	}
}
