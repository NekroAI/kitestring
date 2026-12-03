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

// R-493：会话申请改「项目工作方式」，用户批准后纸鸢写入，不用手贴。
//   - 申请（新全文 / 增删条目）生成一条批准类决策（request_kind = working_style，改前改后全文），挂在申请会话所属项目；同项目不重复建；
//   - 批准 → 纸鸢写入该项目，记下依据的 D-x，订阅 settings 的会话收到写明依据决策的通知；拒绝 → 不改；
//   - 批准前项目工作方式被改动 → 申请作废，不写；
//   - 跨项目不串：只写决策所属项目，别的项目的会话也收不到通知；
//   - 会话仍不能绕过批准直接改：设备 token 调不到项目设置接口。
func TestWorkingStyleRequest(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	e := setup(t)
	repo := func(remote string) string {
		t.Helper()
		dir, err := os.MkdirTemp(sockTmp(), "ks-repo-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		gitRun(t, dir, "init", "-q", "-b", "main")
		gitRun(t, dir, "remote", "add", "origin", remote)
		return dir
	}
	alpha := repo("git@github.com:acme/alpha.git")
	roll := repo("https://github.com/acme/rollcall.git")
	all := map[string]string{"wa-pm": alpha, "wa-dev": alpha, "wr-pm": roll, "wr-dev": roll}
	for sid, dir := range all {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": dir, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话都归了项目", func() bool {
		for k := range all {
			if e.session("claude:"+k).ProjectID == "" {
				return false
			}
		}
		return true
	})
	pAlpha, pRoll := e.session("claude:wa-pm").ProjectID, e.session("claude:wr-pm").ProjectID
	if pAlpha == pRoll {
		t.Fatal("两个仓库应是两个项目")
	}
	c := client.New(30 * time.Second)
	ctx := context.Background()
	// 先定主调度再定开发：开发上线的通知送到各自项目的主调度，后面用来确认别的项目的主调度只收到它、收不到这边的写入通知
	for _, kr := range [][2]string{{"claude:wa-pm", "pm"}, {"claude:wr-pm", "pm"}, {"claude:wa-dev", "dev"}, {"claude:wr-dev", "dev"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	project := func(id string) store.Project {
		t.Helper()
		var out struct {
			Projects []store.Project `json:"projects"`
		}
		e.call("GET", "/api/projects", nil, &out)
		for _, p := range out.Projects {
			if p.ID == id {
				return p
			}
		}
		t.Fatalf("找不到项目 %s", id)
		return store.Project{}
	}
	setStyle := func(id, text string) {
		t.Helper()
		e.call("PUT", "/api/projects/"+id, map[string]any{"name": project(id).Name, "doc_root": "", "working_style": text}, nil)
	}
	type res struct {
		Decision store.Decision `json:"decision"`
		Existing bool           `json:"existing"`
		Message  string         `json:"message"`
	}
	ask := func(key string, body map[string]any) (res, error) {
		var out res
		body["session_key"] = key
		err := c.Do(ctx, "POST", "/agent/working-style-request", body, &out)
		return out, err
	}
	answer := func(code, text string) {
		t.Helper()
		e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": code, "answer": text}}}, nil)
	}
	decision := func(code string) store.Decision {
		t.Helper()
		var d store.Decision
		e.call("GET", "/api/decisions/"+code, nil, &d)
		return d
	}

	setStyle(pAlpha, "- 规矩A：全量测试加 nice\n- 规矩B：中文提交说明")

	// 写错的申请被拒：没理由、没写改成什么、要删的条目找不到、改完没变化、全文与增删混写
	for _, bad := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"add": []string{"- 规矩C"}}, "理由"},
		{map[string]any{"reason": "r"}, "要写改成什么"},
		{map[string]any{"reason": "r", "remove": []string{"不存在的规矩"}}, "找不到"},
		{map[string]any{"reason": "r", "text": "- 规矩A：全量测试加 nice\n- 规矩B：中文提交说明"}, "一样"},
		{map[string]any{"reason": "r", "text": "新全文", "add": []string{"x"}}, "二选一"},
	} {
		if _, err := ask("claude:wa-dev", bad.body); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Fatalf("申请 %v 应被拒并提示「%s」：%v", bad.body, bad.want, err)
		}
	}

	// 增删条目 → 批准类决策挂在本项目，带改前改后全文；同项目不重复建
	a1, err := ask("claude:wa-dev", map[string]any{"reason": "用户 12-03 定的提交规矩", "add": []string{"- 规矩C：验收后才推送"}, "remove": []string{"规矩A：全量测试加 nice"}})
	if err != nil {
		t.Fatal(err)
	}
	d1 := a1.Decision
	wantTo := "- 规矩B：中文提交说明\n- 规矩C：验收后才推送"
	if a1.Existing || !d1.Approval || d1.RequestKind != store.RequestWorkingStyle || d1.ProjectID != pAlpha || d1.Status != store.DecPending ||
		d1.RequestFrom != "- 规矩A：全量测试加 nice\n- 规矩B：中文提交说明" || d1.RequestTo != wantTo || d1.Context != "用户 12-03 定的提交规矩" {
		t.Fatalf("申请应是挂在本项目的批准类决策，带改前改后全文：%+v", d1)
	}
	if !strings.Contains(a1.Message, d1.Code) || !strings.Contains(a1.Message, "不要再请用户手动贴") {
		t.Fatalf("申请的回执：%s", a1.Message)
	}
	if again, err := ask("claude:wa-dev", map[string]any{"reason": "再来", "text": "别的"}); err != nil || !again.Existing || again.Decision.Code != d1.Code {
		t.Fatalf("同项目不应重复建申请：%+v %v", again, err)
	}
	if project(pAlpha).WorkingStyle == wantTo {
		t.Fatal("批准前不应写入")
	}

	// 批准 → 只写决策所属项目，记下依据的 D-x；本项目订阅 settings 的主调度收到写明依据决策的通知，别的项目的主调度收不到
	// settings 事件只告知、不唤醒 ks wait，下一轮开始时注入；先收掉用户在网页上设置时的那条
	nextTurn := func(sid, dir string) string {
		t.Helper()
		return hook(t, "claude", map[string]any{"session_id": sid, "cwd": dir, "hook_event_name": "UserPromptSubmit", "prompt": "继续", "prompt_id": "q-" + time.Now().Format("150405.000000")})
	}
	nextTurn("wa-pm", alpha)
	nextTurn("wr-pm", roll)
	answer(d1.Code, "批准")
	p := project(pAlpha)
	if p.WorkingStyle != wantTo || p.WorkingStyleRef != d1.Code || p.WorkingStyleAt == nil {
		t.Fatalf("批准后应写入并记下依据：%q ref=%q at=%v", p.WorkingStyle, p.WorkingStyleRef, p.WorkingStyleAt)
	}
	if got := nextTurn("wa-pm", alpha); !strings.Contains(got, "用户批准了 "+d1.Code) || !strings.Contains(got, "纸鸢据此更新了项目") || !strings.Contains(got, "规矩C：验收后才推送") {
		t.Fatalf("本项目的主调度应收到写明依据决策的设置通知：%s", got)
	}
	if got := nextTurn("wr-pm", roll); strings.Contains(got, d1.Code) || strings.Contains(got, "规矩C") {
		t.Fatalf("别的项目的主调度不应收到这边的写入通知：%s", got)
	}
	if got := project(pRoll); got.WorkingStyle != "" || got.WorkingStyleRef != "" {
		t.Fatalf("别的项目不应被写：%+v", got)
	}
	if d := decision(d1.Code); d.Verdict != store.VerdictApproved {
		t.Fatalf("决策结论应为批准：%+v", d)
	}

	// 拒绝 → 不改
	a2, err := ask("claude:wa-dev", map[string]any{"reason": "整体重写", "text": "- 全部推倒重来"})
	if err != nil {
		t.Fatal(err)
	}
	answer(a2.Decision.Code, "拒绝；先不改")
	if p := project(pAlpha); p.WorkingStyle != wantTo || p.WorkingStyleRef != d1.Code {
		t.Fatalf("拒绝后不应改：%+v", p)
	}
	if d := decision(a2.Decision.Code); d.Verdict != store.VerdictRejected {
		t.Fatalf("决策结论应为拒绝：%+v", d)
	}

	// 批准前用户在项目设置里改过 → 申请作废，不写；用户自己改的记成没有依据决策
	a3, err := ask("claude:wa-dev", map[string]any{"reason": "补一条", "add": []string{"- 规矩D"}})
	if err != nil {
		t.Fatal(err)
	}
	setStyle(pAlpha, "- 用户手改的规矩")
	answer(a3.Decision.Code, "批准")
	if d := decision(a3.Decision.Code); !d.Voided || d.Status == store.DecPending {
		t.Fatalf("批准前已被改动的申请应作废：%+v", d)
	}
	if p := project(pAlpha); p.WorkingStyle != "- 用户手改的规矩" || p.WorkingStyleRef != "" {
		t.Fatalf("作废的申请不应写入，用户手改记成没有依据决策：%+v", p)
	}

	// 跨项目：另一个项目的会话申请，只写它自己的项目
	a4, err := ask("claude:wr-dev", map[string]any{"reason": "迁移 N-31", "text": "- 点名先确认人数"})
	if err != nil {
		t.Fatal(err)
	}
	if a4.Decision.ProjectID != pRoll || a4.Decision.RequestFrom != "" {
		t.Fatalf("申请应挂在申请会话所属的项目：%+v", a4.Decision)
	}
	answer(a4.Decision.Code, "批准")
	if got := project(pRoll); got.WorkingStyle != "- 点名先确认人数" || got.WorkingStyleRef != a4.Decision.Code {
		t.Fatalf("应写入申请会话所属的项目：%+v", got)
	}
	if got := project(pAlpha); got.WorkingStyle != "- 用户手改的规矩" {
		t.Fatalf("不应写到别的项目：%q", got.WorkingStyle)
	}

	// 会话不能绕过批准直接改：项目设置接口只认网页登录，设备 token 调不到
	var dev struct {
		Token string `json:"token"`
	}
	e.call("POST", "/api/devices", map[string]any{"name": "agent-device"}, &dev)
	req, _ := http.NewRequest("PUT", e.srv.URL+"/api/projects/"+pAlpha, strings.NewReader(`{"name":"alpha","doc_root":"","working_style":"会话直接改"}`))
	req.Header.Set("Authorization", "Bearer "+dev.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("设备 token 直接改项目设置应被拒（401），实际 %d", resp.StatusCode)
	}
	if got := project(pAlpha); got.WorkingStyle != "- 用户手改的规矩" {
		t.Fatalf("会话不应能直接改项目工作方式：%q", got.WorkingStyle)
	}
}
