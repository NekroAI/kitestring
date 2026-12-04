package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

// 改需求内容（R-134）：关联会话、项目 PM / Adv 能改标题 / 描述 / 验收标准 / 优先级 / 类型，每次修改都在时间线留下改前改后；
// 没关联的 Dev 被拒；已完成 / 已搁置的被拒；标题去掉编号前缀；进行中之后改验收标准要带用户已批准的批准类决策。
func TestEditRequirement(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(10 * time.Second)
	ctx := context.Background()
	for _, sid := range []string{"pm", "adv", "dev", "dev2"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:dev2").ProjectID != "" })
	for k, r := range map[string]string{"claude:pm": "pm", "claude:adv": "advisor", "claude:dev": "dev", "claude:dev2": "dev"} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": k, "role": r}, nil); err != nil {
			t.Fatal(err)
		}
	}
	create := func(title, key string) store.Requirement {
		var r store.Requirement
		if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": title, "detail": "旧描述", "acceptance": "1. 旧标准", "session_key": key}, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	edit := func(ref, key string, body map[string]any) (store.Requirement, error) {
		var r store.Requirement
		body["session_key"] = key
		err := c.Do(ctx, "POST", "/agent/requirements/"+ref+"/edit", body, &r)
		return r, err
	}
	get := func(ref string) store.Requirement {
		var r store.Requirement
		e.call("GET", "/api/requirements/"+ref, nil, &r)
		return r
	}
	edits := func(r store.Requirement) []store.Decision {
		var out []store.Decision
		for _, f := range r.Feedback {
			if f.Kind == store.KindEdit {
				out = append(out, f)
			}
		}
		return out
	}
	mustFail := func(err error, want, what string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s：应报「%s」，实际 %v", what, want, err)
		}
	}

	// 1. 创建者（Dev，建需求时自动关联）改自己的草稿：标题被清洗，时间线有改前改后
	r1 := create("导出 CSV", "claude:dev")
	got, err := edit(r1.Code, "claude:dev", map[string]any{"title": "R-12：导出 CSV 与 Excel", "detail": "新描述", "acceptance": "1. 新标准", "priority": "P1", "kind": "design", "reason": "方案定稿"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "导出 CSV 与 Excel" || got.Detail != "新描述" || got.Acceptance != "1. 新标准" || got.Priority != "P1" || got.Kind != "design" {
		t.Fatalf("修改没生效或标题没清洗：%+v", got)
	}
	if got.Status != store.ReqDraft {
		t.Fatalf("改内容不应改状态：%s", got.Status)
	}
	es := edits(get(r1.Code))
	if len(es) != 1 {
		t.Fatalf("应有 1 条修改记录：%d", len(es))
	}
	ed := es[0]
	if ed.AssignedBy != "claude:dev" || ed.Context != "dev" || ed.Status != store.DecClosed {
		t.Fatalf("修改记录应记下谁、什么身份、且不送达：%+v", ed)
	}
	if !strings.Contains(ed.Answer, "标题") || !strings.Contains(ed.Answer, "验收标准") || !strings.Contains(ed.Answer, "方案定稿") {
		t.Fatalf("修改说明应写改了哪些和理由：%s", ed.Answer)
	}
	if len(ed.Blocks) != 1 || len(ed.Blocks[0].Rows) != 5 {
		t.Fatalf("应有 5 个字段的改前改后：%+v", ed.Blocks)
	}
	row := ed.Blocks[0].Rows[0]
	if row[0] != "title" || row[2] != "导出 CSV" || row[3] != "导出 CSV 与 Excel" {
		t.Fatalf("标题改前改后不对：%v", row)
	}
	if row := ed.Blocks[0].Rows[4]; row[0] != "kind" || row[2] != "普通" || row[3] != "设计类" {
		t.Fatalf("类型改前改后不对：%v", row)
	}

	// 只给不变的值：没有要改的内容，不留痕
	_, err = edit(r1.Code, "claude:dev", map[string]any{"title": "导出 CSV 与 Excel"})
	mustFail(err, "没有要改的内容", "内容没变")
	// 去完前缀为空的标题保留原样（与新建一致）；空标题拒绝
	_, err = edit(r1.Code, "claude:dev", map[string]any{"title": "  "})
	mustFail(err, "标题不能为空", "空标题")

	// 2. 无权限：没关联的 Dev 被拒；同项目 PM / Adv 能改
	_, err = edit(r1.Code, "claude:dev2", map[string]any{"priority": "P0"})
	mustFail(err, "没有关联这条需求", "没关联的 Dev")
	if _, err := edit(r1.Code, "claude:pm", map[string]any{"priority": "P0", "reason": "用户催"}); err != nil {
		t.Fatalf("PM 应能改：%v", err)
	}
	if _, err := edit(r1.Code, "claude:adv", map[string]any{"detail": "Adv 补充"}); err != nil {
		t.Fatalf("Adv 应能改：%v", err)
	}
	es = edits(get(r1.Code))
	if len(es) != 3 || es[0].AssignedBy != "claude:adv" || es[0].Context != "advisor" || es[1].AssignedBy != "claude:pm" {
		t.Fatalf("PM / Adv 的修改应各留一条，最新在前：%+v", es)
	}
	if _, err := edit(r1.Code, "", map[string]any{"priority": "P3"}); err == nil {
		t.Fatal("不带会话应被拒")
	}

	// 3. 进行中之后改验收标准：要用户已批准的批准类决策；改其它字段照常
	r2 := create("积分规则", "claude:pm")
	e.call("PUT", "/api/requirements/"+r2.Code, map[string]any{"title": r2.Title, "detail": r2.Detail, "acceptance": r2.Acceptance, "status": "ready"}, nil)
	if err := c.Do(ctx, "POST", "/agent/sessions/claude:dev/link", map[string]any{"requirement": r2.Code}, nil); err != nil {
		t.Fatal(err)
	}
	if st := get(r2.Code).Status; st != store.ReqInProgress {
		t.Fatalf("应进行中：%s", st)
	}
	_, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 放宽的标准"})
	mustFail(err, "decision_raise", "进行中改验收标准没带批准（提示应给出 decision_raise 示例）")
	if _, err := edit(r2.Code, "claude:dev", map[string]any{"title": "积分规则 v2"}); err != nil {
		t.Fatalf("进行中改标题应直接可以：%v", err)
	}
	// PM 改了在做的需求：通知在做的 Dev
	if _, err := edit(r2.Code, "claude:pm", map[string]any{"detail": "PM 改的描述"}); err != nil {
		t.Fatal(err)
	}
	var decs struct {
		Decisions []store.Decision `json:"decisions"`
	}
	e.call("GET", "/api/decisions", nil, &decs)
	told := false
	for _, d := range decs.Decisions {
		if d.Kind == store.KindTell && d.SessionKey == "claude:dev" && d.RequirementID == r2.ID && strings.Contains(d.Answer, "被 PM") && strings.Contains(d.Answer, "按新的内容做") {
			told = true
		}
	}
	if !told {
		t.Fatal("PM 改了在做的需求应通知在做的 Dev")
	}
	raise := func(body map[string]any) store.Decision {
		var d store.Decision
		body["session_key"] = "claude:dev"
		if err := c.Do(ctx, "POST", "/agent/decisions", body, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	answer := func(code, text string) {
		e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": code, "answer": text}}}, nil)
	}
	dPending := raise(map[string]any{"question": "改验收标准？", "approval": true, "requirement": r2.Code})
	_, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 新", "approval": dPending.Code})
	mustFail(err, "还没答复", "批准未答")
	answer(dPending.Code, "拒绝：不能放宽")
	_, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 新", "approval": dPending.Code})
	mustFail(err, "没有批准", "被拒绝的批准")
	dPlain := raise(map[string]any{"question": "用哪个？", "options": []string{"A", "B"}, "requirement": r2.Code})
	answer(dPlain.Code, "批准 A")
	// R-593（D-9957）：用户本人答过、挂在该需求上的普通决策也可作依据，修改记录标「按 D-x 改」
	if _, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 按普通决策", "approval": dPlain.Code}); err != nil {
		t.Fatalf("用户答过的普通决策应可作依据：%v", err)
	}
	if es := edits(get(r2.Code)); !strings.Contains(es[0].Answer, "按 "+dPlain.Code+" 改") || es[0].FromDecision != dPlain.Code {
		t.Fatalf("修改记录应写按哪条决策改：%+v", es[0])
	} else if b, ok := store.EditBasisOf(es[0]); !ok || b.Kind != store.EditBasisDecision || b.Decision != dPlain.Code {
		t.Fatalf("修改记录应带决策依据：%+v %v", b, ok)
	}
	dOther := raise(map[string]any{"question": "改验收标准？", "approval": true, "requirement": r1.Code})
	answer(dOther.Code, "批准")
	_, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 新", "approval": dOther.Code})
	mustFail(err, "不是 "+r2.Code+" 上的决策", "别的需求上的批准")
	dOK := raise(map[string]any{"question": "改验收标准？", "approval": true, "requirement": r2.Code})
	answer(dOK.Code, "批准")
	got, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 新", "approval": dOK.Code, "reason": "范围合并"})
	if err != nil {
		t.Fatalf("带用户批准应能改验收标准：%v", err)
	}
	if got.Acceptance != "1. 新" {
		t.Fatalf("验收标准没改：%q", got.Acceptance)
	}
	if es := edits(get(r2.Code)); !strings.Contains(es[0].Answer, dOK.Code) {
		t.Fatalf("修改记录应写凭哪条批准：%s", es[0].Answer)
	}
	// 放行检查读结论字段 verdict，不看答复文字开头（R-239）：网页带了 verdict 时以它为准
	answerV := func(code, text, verdict string) {
		e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": code, "answer": text, "verdict": verdict}}}, nil)
	}
	dNote := raise(map[string]any{"question": "改验收标准？", "approval": true, "requirement": r2.Code})
	answerV(dNote.Code, "同意，按这个改", store.VerdictApproved)
	if _, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 再新", "approval": dNote.Code}); err != nil {
		t.Fatalf("verdict = approved 时答复文字不以「批准」开头也应放行：%v", err)
	}
	dNo := raise(map[string]any{"question": "改验收标准？", "approval": true, "requirement": r2.Code})
	answerV(dNo.Code, "批准不了，范围太大", store.VerdictRejected)
	_, err = edit(r2.Code, "claude:dev", map[string]any{"acceptance": "1. 又新", "approval": dNo.Code})
	mustFail(err, "没有批准", "verdict = rejected 即使文字以「批准」开头")
	// 旧客户端没带 verdict：按所选选项文字记一次，存成字段
	var cur store.Decision
	if err := c.Do(ctx, "GET", "/agent/decisions/"+dOK.Code, nil, &cur); err != nil || cur.Verdict != store.VerdictApproved {
		t.Fatalf("没带 verdict 的「批准」应记成 approved：%v %+v", err, cur.Verdict)
	}
	if err := c.Do(ctx, "GET", "/agent/decisions/"+dPending.Code, nil, &cur); err != nil || cur.Verdict != store.VerdictRejected {
		t.Fatalf("没带 verdict 的「拒绝：…」应记成 rejected：%v %+v", err, cur.Verdict)
	}
	if err := c.Do(ctx, "GET", "/agent/decisions/"+dPlain.Code, nil, &cur); err != nil || cur.Verdict != "" {
		t.Fatalf("非批准类决策不记结论：%v %+v", err, cur.Verdict)
	}

	// 4. 已完成 / 已搁置的被拒（PM 也不行）
	e.call("PUT", "/api/requirements/"+r2.Code, map[string]any{"title": got.Title, "detail": got.Detail, "acceptance": got.Acceptance, "status": "done"}, nil)
	_, err = edit(r2.Code, "claude:pm", map[string]any{"title": "完成后再改"})
	mustFail(err, "已完成", "已完成的需求")
	if err := c.Do(ctx, "POST", "/agent/requirements/"+r1.Code+"/status", map[string]any{"status": "shelved", "session_key": "claude:dev", "reason": "不做了"}, nil); err != nil {
		t.Fatal(err)
	}
	_, err = edit(r1.Code, "claude:dev", map[string]any{"title": "搁置后再改"})
	mustFail(err, "已搁置", "已搁置的需求")
	if n := len(edits(get(r1.Code))); n != 3 {
		t.Fatalf("被拒的修改不应留痕：%d", n)
	}
}

// R-471（D-6551 方案 A）：多点打包决策子点显式 requirement（未填继承顶层需求）与验收标准修改门禁。
// 覆盖：跨需求子点批准、同需求继承批准、顶层批准多点但子点被拒拦截、整条拒绝拦截、
// 指向同一需求的多个批准子点其一被拒拦截、非批准子点/不指向该需求的子点拦截、
// 关闭决策拦截、以及 decision_raise 时越界/无效/跨项目 requirement 校验。
func TestEditRequirementMultiPointApproval(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(10 * time.Second)
	ctx := context.Background()
	for _, sid := range []string{"mp-pm", "mp-dev"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:mp-dev").ProjectID != "" })
	for k, r := range map[string]string{"claude:mp-pm": "pm", "claude:mp-dev": "dev"} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": k, "role": r}, nil); err != nil {
			t.Fatal(err)
		}
	}
	createInProgress := func(title string) store.Requirement {
		var r store.Requirement
		if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": title, "detail": "说明", "acceptance": "1. 原验收", "session_key": "claude:mp-dev"}, &r); err != nil {
			t.Fatal(err)
		}
		e.call("PUT", "/api/requirements/"+r.Code, map[string]any{"project_id": r.ProjectID, "title": r.Title, "detail": r.Detail, "acceptance": r.Acceptance, "status": "ready"}, nil)
		if err := c.Do(ctx, "POST", "/agent/sessions/claude:mp-dev/link", map[string]any{"requirement": r.Code}, nil); err != nil {
			t.Fatal(err)
		}
		return r
	}
	edit := func(ref string, body map[string]any) (store.Requirement, error) {
		var r store.Requirement
		body["session_key"] = "claude:mp-dev"
		err := c.Do(ctx, "POST", "/agent/requirements/"+ref+"/edit", body, &r)
		return r, err
	}
	raise := func(body map[string]any) (store.Decision, error) {
		var d store.Decision
		body["session_key"] = "claude:mp-dev"
		err := c.Do(ctx, "POST", "/agent/decisions", body, &d)
		return d, err
	}
	mustFail := func(err error, want, what string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s：应报「%s」，实际 %v", what, want, err)
		}
	}

	r1 := createInProgress("主需求 R1")
	r2 := createInProgress("关联需求 R2")
	r3 := createInProgress("无关需求 R3")

	// 1. decision_raise 校验子点 requirement：不存在、非法写法、跨项目均应拦截；内部 ID 自动规范成 R-x
	_, err := raise(map[string]any{
		"question":    "校验不存在的编号",
		"requirement": r1.Code,
		"points": []any{
			map[string]any{"question": "批准？", "approval": true, "requirement": "R-999999"},
		},
	})
	mustFail(err, "关联需求不存在", "子点指向不存在的需求")

	_, err = raise(map[string]any{
		"question":    "校验非法编号",
		"requirement": r1.Code,
		"points": []any{
			map[string]any{"question": "批准？", "approval": true, "requirement": "bad-req"},
		},
	})
	mustFail(err, "关联需求不存在", "子点填非法需求编号")

	// 建另一个项目下的需求，校验跨项目子点拦截
	otherDir := t.TempDir()
	hook(t, "claude", map[string]any{"session_id": "mp-other", "cwd": otherDir, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	e.waitFor("另一个项目会话入库", func() bool {
		s := e.session("claude:mp-other")
		return s.ProjectID != "" && s.ProjectID != e.session("claude:mp-dev").ProjectID
	})
	var rOther store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": "跨项目需求", "session_key": "claude:mp-other"}, &rOther); err != nil {
		t.Fatal(err)
	}
	_, err = raise(map[string]any{
		"question":    "校验跨项目拦截",
		"requirement": r1.Code,
		"points": []any{
			map[string]any{"question": "批准跨项目？", "approval": true, "requirement": rOther.Code},
		},
	})
	mustFail(err, "不属于当前项目", "子点跨项目引用需求")

	// 2. 跨需求混合打包决策（顶层 approval = false，挂在 r1 上）：
	//    点 1：普通选项子点（继承 r1）
	//    点 2：批准子点（显式小写 r-x 指向 r2，兼容 req 别名）
	//    点 3：普通选项子点（显式传内部 ID 指向 r3，应规范为 r3.Code）
	dCross, err := raise(map[string]any{
		"question":    "合并发布前多项拍板",
		"requirement": r1.Code,
		"points": []any{
			map[string]any{"question": "主需求方案选哪套？", "options": []any{map[string]any{"label": "A", "recommended": true}, map[string]any{"label": "B"}}},
			map[string]any{"question": "批准 R2 追加验收？", "approval": true, "req": strings.ToLower(r2.Code)},
			map[string]any{"question": "R3 导出格式？", "requirement": r3.ID, "options": []any{map[string]any{"label": "CSV", "recommended": true}, map[string]any{"label": "JSON"}}},
		},
	})
	if err != nil {
		t.Fatalf("合法多点决策提交失败：%v", err)
	}
	if len(dCross.Points) != 3 || dCross.Points[0].Requirement != "" || dCross.Points[1].Requirement != r2.Code || dCross.Points[2].Requirement != r3.Code {
		t.Fatalf("子点 requirement 规范化不对：%+v", dCross.Points)
	}
	// 未答复前修改 r2 应拒绝
	_, err = edit(r2.Code, map[string]any{"acceptance": "1. 改后", "approval": dCross.Code})
	mustFail(err, "还没答复", "多点未答复")

	// 用户作答：点 1 选 A，点 2 批准，点 3 选 CSV
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": dCross.Code, "answer": "", "choices": []int{0, 0, 0}}},
	}, nil)

	// 跨需求子点已批准 -> 放行 r2 修改验收标准
	gotR2, err := edit(r2.Code, map[string]any{"acceptance": "1. R2 新验收", "approval": dCross.Code, "reason": "跨需求打包获批"})
	if err != nil {
		t.Fatalf("跨需求批准子点应放行 r2：%v", err)
	}
	if gotR2.Acceptance != "1. R2 新验收" {
		t.Fatalf("r2 验收标准未更新：%q", gotR2.Acceptance)
	}
	// R-593：指向 r1 / r3 的普通子点用户也答过（选了 A / CSV），可以作为依据
	if _, err = edit(r1.Code, map[string]any{"acceptance": "1. R1 按点 1 改", "approval": dCross.Code}); err != nil {
		t.Fatalf("指向 r1 的普通子点用户答过，应可作依据：%v", err)
	}
	if _, err = edit(r3.Code, map[string]any{"acceptance": "1. R3 按点 3 改", "approval": dCross.Code}); err != nil {
		t.Fatalf("指向 r3 的普通子点用户答过，应可作依据：%v", err)
	}

	// 3. 同需求继承批准：顶层挂在 r1 上，子点未填 requirement，继承 r1
	dInherit, err := raise(map[string]any{
		"question":    "R1 调整确认",
		"requirement": r1.Code,
		"points": []any{
			map[string]any{"question": "批准放宽 R1 响应阈值？", "approval": true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": dInherit.Code, "answer": "", "choices": []int{0}}},
	}, nil)
	if _, err := edit(r1.Code, map[string]any{"acceptance": "1. R1 继承批准新验收", "approval": dInherit.Code}); err != nil {
		t.Fatalf("同需求继承批准子点应放行 r1：%v", err)
	}
	// 不指向 r3 -> 拒绝
	_, err = edit(r3.Code, map[string]any{"acceptance": "1. R3 无关", "approval": dInherit.Code})
	mustFail(err, "没有指向 "+r3.Code+" 的子点", "子点不指向该需求")

	// 4. 顶层 approval = true 的多点决策：堵住顶层 verdict 掩盖子点拒绝的漏洞
	dTopApp, err := raise(map[string]any{
		"question":    "整批变更审批",
		"requirement": r1.Code,
		"approval":    true,
		"points": []any{
			map[string]any{"question": "批准改 R2 验收？", "approval": true, "requirement": r2.Code},
			map[string]any{"question": "批准改 R1 验收？", "approval": true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 顶层批准，但点 1（R2）选批准、点 2（R1）选拒绝
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": dTopApp.Code, "answer": "", "verdict": store.VerdictApproved, "choices": []int{0, 1}}},
	}, nil)
	// R2 子点被批准 -> 放行
	if _, err := edit(r2.Code, map[string]any{"acceptance": "1. R2 二次更新", "approval": dTopApp.Code}); err != nil {
		t.Fatalf("顶层批准且 R2 子点批准应放行：%v", err)
	}
	// R1 子点被拒绝 -> 即使顶层 verdict = approved 也必须拒绝
	_, err = edit(r1.Code, map[string]any{"acceptance": "1. R1 强改", "approval": dTopApp.Code})
	mustFail(err, "已被用户拒绝", "顶层批准但指向 R1 的子点被拒绝")

	// 5. 顶层 approval = true 整条被拒绝（reject = true）：所有子点一律拒绝
	dWholeReject, err := raise(map[string]any{
		"question":    "整批否决测试",
		"requirement": r1.Code,
		"approval":    true,
		"points": []any{
			map[string]any{"question": "批准改 R2？", "approval": true, "requirement": r2.Code},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": dWholeReject.Code, "answer": "整体先不做", "reject": true}},
	}, nil)
	_, err = edit(r2.Code, map[string]any{"acceptance": "1. 不该过", "approval": dWholeReject.Code})
	mustFail(err, "没有批准", "整条多点决策被拒绝")

	// 6. 同一需求存在两个批准子点，一个批准一个拒绝 -> 必须拒绝
	dConflict, err := raise(map[string]any{
		"question":    "R2 两项变更审批",
		"requirement": r2.Code,
		"points": []any{
			map[string]any{"question": "变更一", "approval": true},
			map[string]any{"question": "变更二", "approval": true, "requirement": r2.Code},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": dConflict.Code, "answer": "", "choices": []int{0, 1}}},
	}, nil)
	_, err = edit(r2.Code, map[string]any{"acceptance": "1. 冲突不该过", "approval": dConflict.Code})
	mustFail(err, "已被用户拒绝", "同需求任一批准子点被拒应拦截")

	// 7. 已关闭/撤回的多点决策应拒绝
	dClosed, err := raise(map[string]any{
		"question":    "已撤回测试",
		"requirement": r2.Code,
		"points": []any{
			map[string]any{"question": "批准？", "approval": true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/decisions/"+dClosed.Code+"/close", map[string]any{"reason": "不再需要"}, nil)
	_, err = edit(r2.Code, map[string]any{"acceptance": "1. 关闭不该过", "approval": dClosed.Code})
	mustFail(err, "已撤回、关闭或失效", "已关闭的多点决策")
}
