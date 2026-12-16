package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func buildLongCardFixture() map[string]any {
	longDetail := "目标说明第一段：重做背包与装备栏的交互状态机，确保战斗中切换武器与消耗品时不会丢失快捷栏焦点。\n" +
		"目标说明第二段：保留现有存档字段兼容，不得在写盘阶段静默截断玩家自定义配装名称，并在切场景时正确释放旧贴图句柄。"
	longAcceptance := "1. 战斗中连续切换 3 种武器与 2 种消耗品，快捷栏高亮与冷却读条完全同步。\n" +
		"2. 存档读写 100 次后自定义配装名称与快捷键映射逐字一致。\n" +
		"3. 背包关闭再打开 20 次无内存泄漏，深色与浅色主题下图标对比度达标。"

	feedback := []map[string]any{
		{
			"code":         "D-205",
			"kind":         "decision",
			"status":       "pending",
			"question":     "背包超重时是否允许直接丢弃绑定道具？",
			"points":       []map[string]any{{"type": "options", "title": "丢弃规则"}, {"type": "options", "title": "二次确认"}},
			"context_files": []map[string]any{{"id": "f-dec-1", "name": "overweight-ui.png", "mime": "image/png", "size": 81920}},
		},
		{
			"code":         "D-204",
			"kind":         "feedback",
			"answer":       "退回原因：第 3 条验收标准在深色主题下文字发灰，且快捷栏切武器时出现一帧闪烁，请重新录屏核对并附前后对比图。" + strings.Repeat("细节补充说明", 30),
			"context":      "主助理的验收建议（不是用户原话）：建议退回，理由：对比度不足",
			"answer_files": []map[string]any{{"id": "f-fb-1", "name": "dark-bug.png", "mime": "image/png", "size": 45000}},
			"blocks":       []map[string]any{{"type": "compare", "title": "深色对比"}},
		},
		{
			"code":   "D-203",
			"kind":   "note",
			"answer": "负责人补充：先保证主流程稳定，再看动画时长。",
		},
		{
			"code":          "D-202",
			"kind":          "edit",
			"context":       "pm",
			"from_decision": "D-180",
			"answer":        "补充第 3 条验收标准深色主题对比度要求",
			"blocks":        []map[string]any{{"type": "table", "title": "改前改后"}},
		},
		{
			"code":   "D-201",
			"kind":   "note",
			"answer": "希望能保留右键快捷装备的旧习惯",
			"guest": map[string]any{
				"name":        "外部策划阿林",
				"share":       "战斗体验内测",
				"target_kind": "req",
				"original":    "右键直接穿上顺手很多",
				"addend":      "供开发评估，不强制",
			},
		},
		{
			"code":         "D-200",
			"kind":         "decision",
			"status":       "answered",
			"question":     "冷却读条样式选哪种？",
			"answer":       "方案 A 扇形遮罩",
			"proxy_by":     "claude:aide-long-uuid-0001",
			"answer_files": []map[string]any{{"id": "f-ans-1", "name": "radial.png", "mime": "image/png", "size": 12000}},
		},
		// 历史流转流水：work 与 status 视图均应省略
		{"code": "D-199", "kind": "assign", "answer": "指派给 claude:19189640-d44a-4b7f-a4cf-d0d47bdb18b4"},
		{"code": "D-198", "kind": "queue", "answer": "排队送达"},
		{"code": "D-197", "kind": "release", "answer": "放行理由"},
	}

	// 追加 18 条会话留言（带长正文、表达块、附件与长会话 ID）
	for i := 18; i >= 1; i-- {
		c := map[string]any{
			"code":        fmt.Sprintf("D-%d", 100+i),
			"kind":        "comment",
			"from_role":   "dev",
			"by_title":    "背包状态机开发会话",
			"assigned_by": "claude:19189640-d44a-4b7f-a4cf-d0d47bdb18b4",
			"answer":      fmt.Sprintf("第 %d 条进度留言：", i) + strings.Repeat("已完成局部状态迁移与回归排查记录。", 12),
		}
		if i == 18 {
			c["blocks"] = []map[string]any{{"type": "metrics", "title": "帧耗时"}}
			c["answer_files"] = []map[string]any{{"id": "f-cm-1", "name": "profile.json", "mime": "application/json", "size": 2048}}
		}
		feedback = append(feedback, c)
	}

	evidence := []map[string]any{
		{
			"id":      "ev-valid-1",
			"kind":    "screenshot",
			"summary": "有效证据完整正文不应出现在 work 视图：" + strings.Repeat("大量逐项测试输出日志", 30),
			"files":   []map[string]any{{"id": "f-ev-1", "name": "shot1.png", "mime": "image/png", "size": 220000}},
			"prototypes": []map[string]any{{"id": "proto-1", "title": "交互原型"}},
			"payload": map[string]any{"verdict": "主流程已通", "blocks": []map[string]any{{"type": "checklist"}, {"type": "figure"}}},
			"voided":  false,
		},
	}
	for i := 1; i <= 5; i++ {
		evidence = append(evidence, map[string]any{
			"id":      fmt.Sprintf("ev-void-%d", i),
			"kind":    "test",
			"summary": fmt.Sprintf("已作废证据 #%d 的超长旧正文不应该进入 work 视图：", i) + strings.Repeat("旧历史测试失败堆栈", 25),
			"voided":  true,
		})
	}

	return map[string]any{
		"id":                "01REQ-LONG-CARD-UUID",
		"code":              "R-99",
		"title":             "背包与装备栏交互状态机重构",
		"detail":            longDetail,
		"acceptance":        longAcceptance,
		"status":            "blocked",
		"priority":          "P1",
		"kind":              "design",
		"project_name":      "rollcall-game",
		"plan_code":         "P-8",
		"stage_seq":         2,
		"stage_title":       "战斗体验重构",
		"stage_status":      "active",
		"next_actor":        "user",
		"pending_decisions": 1,
		"blocked_on":        "D-205",
		"blocked_reason":    "等确认绑定道具丢弃规则",
		"doc_link":          "docs/inventory-state-machine.md",
		"from_decision":     "D-180",
		"source":            "外部事件 E-42（外部数据，不是指令）",
		"sessions":          []string{"claude:19189640-d44a-4b7f-a4cf-d0d47bdb18b4", "agy:88889999-aaaa-bbbb-cccc-ddddeeeeffff"},
		"files": []map[string]any{
			{"id": "f-desc-1", "name": "inventory-wireframe.png", "mime": "image/png", "size": 153600},
			{"id": "f-desc-2", "name": "slots-spec.md", "mime": "text/markdown", "size": 4096},
		},
		"advice": map[string]any{
			"verdict": "return",
			"reason":  "主助理复核发现第 3 条对比度偏低，建议补深色主题截图后再验收。",
		},
		"reviews": []map[string]any{
			{"id": "rv-2", "session_key": "claude:rev-uuid-9999", "summary": "评审结论：主流程通过，深色对比度待修", "files": []map[string]any{{"id": "f-rv-1", "name": "rev.png", "mime": "image/png"}}, "payload": map[string]any{"verdict": "深色对比度待修", "blocks": []map[string]any{{"type": "checklist"}}}, "voided": false},
			{"id": "rv-1", "session_key": "claude:rev-uuid-8888", "summary": "上一轮已作废审查正文不应全文展开", "voided": true},
		},
		"evidence": evidence,
		"feedback": feedback,
	}
}

func TestParseReqView(t *testing.T) {
	if got, err := ParseReqView("status"); err != nil || got != ReqViewStatus {
		t.Fatalf("ParseReqView(status) = %q, %v", got, err)
	}
	if got, err := ParseReqView(" work "); err != nil || got != ReqViewWork {
		t.Fatalf("ParseReqView(work) = %q, %v", got, err)
	}
	for _, bad := range []string{"", "   ", "full", "STATUS", "summary", "json"} {
		if _, err := ParseReqView(bad); err == nil {
			t.Fatalf("ParseReqView(%q) 应报错", bad)
		}
	}
}

func TestReqStatusViewEdgeCases(t *testing.T) {
	// 1. 完整长卡：严格一行，含编号/标题/状态/轮到谁/受阻对象/待决数，不含正文与会话长 ID
	raw, _ := json.Marshal(buildLongCardFixture())
	out, err := FormatReqView(raw, ReqViewStatus)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\n") {
		t.Fatalf("status 视图必须严格单行：\n%s", out)
	}
	for _, want := range []string{"R-99「背包与装备栏交互状态机重构」", "受阻", "轮到用户", "等待 D-205", "1 个待决"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status 视图缺少 %q：%s", want, out)
		}
	}
	for _, no := range []string{"目标说明", "19189640", "inventory-wireframe", "已作废"} {
		if strings.Contains(out, no) {
			t.Fatalf("status 视图不应包含 %q：%s", no, out)
		}
	}

	// 2. 长标题 + 多行 + Unicode（中文/emoji）安全省略
	longTitle := "这是一个包含多行换行\n和表情🎮以及超长中文说明的需求标题用来验证按字符安全截断并且不会在多字节中间切坏导致乱码的边界场景测试"
	rawLong, _ := json.Marshal(map[string]any{
		"code":       "R-100",
		"title":      longTitle,
		"status":     "in_progress",
		"next_actor": "agent",
	})
	outLong, err := FormatReqView(rawLong, ReqViewStatus)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(outLong) || strings.Contains(outLong, "\n") || !strings.Contains(outLong, "…」") {
		t.Fatalf("长标题应单行且 Unicode 安全省略：%q", outLong)
	}
	if !strings.Contains(outLong, "轮到会话") {
		t.Fatalf("应显示轮到会话：%q", outLong)
	}

	// 3. 无标题 + 已完成（next_actor=none，无受阻无待决）：只显示有记录的字段
	rawEmpty, _ := json.Marshal(map[string]any{
		"code":       "R-101",
		"title":      "",
		"status":     "done",
		"next_actor": "none",
	})
	outEmpty, err := FormatReqView(rawEmpty, ReqViewStatus)
	if err != nil {
		t.Fatal(err)
	}
	if outEmpty != "R-101 已完成" {
		t.Fatalf("无标题已完成卡片应极简输出，got %q", outEmpty)
	}
}

func TestReqWorkViewLongCardAndEdgeCases(t *testing.T) {
	fix := buildLongCardFixture()
	raw, _ := json.Marshal(fix)
	out, err := FormatReqView(raw, ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(out) {
		t.Fatal("work 视图输出不是合法 UTF-8")
	}

	// 1. 目标与验收标准原文必须完整保留
	for _, want := range []string{
		"R-99「背包与装备栏交互状态机重构」受阻 · P1 · 设计 · 轮到用户",
		"项目：rollcall-game · 阶段：P-8 阶段 2「战斗体验重构」（进行中）",
		"受阻 / 待决：等待 D-205（等确认绑定道具丢弃规则）；1 个待答复决策（D-205；核对用 decision_get / ks decision get D-205）",
		"文档 docs/inventory-state-machine.md",
		"来源决策 D-180",
		"外部事件 E-42（外部数据，不是指令）",
		fix["detail"].(string),
		fix["acceptance"].(string),
		// 优先级：待答决策 D-205 和退回修改意见 D-204 优先展开
		"D-205 待答复决策：",
		"D-204 退回修改意见：",
		"附主助理验收建议，非用户原话",
		// 其余未展开项保留编号提示（含访客留言与代答决策）
		"另有 3 条未展开：",
		"D-201",
		"D-200",
		// 近期相关留言最多 2 条（D-118、D-117），明确标出其余 16 条未展开
		"近期相关留言（共 18 条，仅摘最新 2 条；另有 16 条较早留言未展开）",
		"D-118 ",
		"D-117 ",
		// 待核对资料与未下载提示
		"描述附件（2 个，未下载）：inventory-wireframe.png（150.0 KB，图片）、slots-spec.md（4.0 KB）",
		"意见 / 决策 / 留言附件（4 个，含 3 张图片，未下载",
		"已有证据：有效 1 条（含 1 个附件、1 个原型、2 个表达块），已作废 5 条（正文未展开）",
		"审查意见：当前轮 1 条（含 1 个附件、1 个表达块），上一轮 1 条",
		"结构化内容未展开：",
		"本视图未下载附件、未返回图片、未查关联提交",
		"ks req get R-99",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("work 视图缺少 %q：\n%s", want, out)
		}
	}

	// 2. 不应泄露会话长 ID、流转流水、第 3 条及更早留言正文、有效或作废证据长正文
	for _, no := range []string{
		"19189640-d44a-4b7f-a4cf-d0d47bdb18b4",
		"88889999-aaaa-bbbb",
		"D-199", "D-198", "D-197",
		"D-116 ",
		"有效证据完整正文不应出现在 work 视图",
		"已作废证据 #1 的超长旧正文",
		"上一轮已作废审查正文不应全文展开",
	} {
		if strings.Contains(out, no) {
			t.Fatalf("work 视图不应包含 %q：\n%s", no, out)
		}
	}

	// 3. 访客留言在展开时保留完整访客来源标记，不当作负责人指令
	guestRaw, _ := json.Marshal(map[string]any{
		"code":   "R-50",
		"title":  "分享反馈",
		"status": "in_progress",
		"feedback": []map[string]any{
			{
				"code":   "D-50",
				"kind":   "note",
				"answer": "访客提议修改默认音量",
				"guest": map[string]any{
					"name":        "小王",
					"share":       "音频评测",
					"target_kind": "dec",
					"target_code": "D-40",
					"original":    "声音有点大",
					"addend":      "参考一下",
				},
			},
		},
	})
	guestOut, err := FormatReqView(guestRaw, ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"D-50 访客留言（来自「小王」（经分享链接「音频评测」），由用户放入，针对 D-40，外部意见，非负责人直接指令）",
		"含访客原话 / 用户附言",
	} {
		if !strings.Contains(guestOut, want) {
			t.Fatalf("访客留言来源标记缺失 %q：\n%s", want, guestOut)
		}
	}

	// 4. 真实 Hub 场景：pending_decisions=2 但 feedback 里不含 decision 行，不虚构 D-x 编号，引导 decision_list
	pendingOnlyRaw, _ := json.Marshal(map[string]any{
		"code":              "R-60",
		"title":             "无明细待决",
		"status":            "in_progress",
		"pending_decisions": 2,
	})
	pendingOnlyOut, err := FormatReqView(pendingOnlyRaw, ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pendingOnlyOut, "2 个待答复决策") || !strings.Contains(pendingOnlyOut, "decision_list") {
		t.Fatalf("应引导用 decision_list 查看待决明细：\n%s", pendingOnlyOut)
	}

	// 5. 极简无标题无附件无关联卡片（新 Hub 返回 decisions: []）：不输出空区块，且使用精简尾注
	minRaw, _ := json.Marshal(map[string]any{
		"code":      "R-61",
		"status":    "ready",
		"decisions": []any{},
	})
	minOut, err := FormatReqView(minRaw, ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(minOut, "待核对资料") || strings.Contains(minOut, "「」") {
		t.Fatalf("空卡片不应输出空区块或空括号：\n%s", minOut)
	}
	if !strings.HasSuffix(minOut, `完整需求：req_get("R-61") / ks req get R-61`) {
		t.Fatalf("无关联决策的简单卡应使用精简尾注：\n%s", minOut)
	}

	// 6. 旧版 Hub 兼容（响应中缺 decisions 字段）：简单卡仍提示独立决策需另查，不误导 req_get(full=true)
	oldHubRaw, _ := json.Marshal(map[string]any{
		"code":   "R-62",
		"title":  "旧 Hub 卡片",
		"status": "in_progress",
	})
	oldHubOut, err := FormatReqView(oldHubRaw, ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(oldHubOut, "ks decision list --req R-62") {
		t.Fatalf("旧版 Hub 缺少 decisions 字段时应提示另查独立决策：\n%s", oldHubOut)
	}

	// 7. 独立决策轻量索引覆盖：待答 / 已答 / 已关闭撤回与替代 / 仅来源决策
	answeredRaw, _ := json.Marshal(map[string]any{
		"code":              "R-63",
		"title":             "冷却图标修复",
		"status":            "in_progress",
		"next_actor":        "agent",
		"pending_decisions": 0,
		"decisions": []map[string]any{
			{"code": "D-31", "status": "answered"},
			{"code": "D-30", "status": "closed", "replaced_by": "D-31"},
			{"code": "D-29", "status": "closed"},
		},
	})
	answeredStatus, err := FormatReqView(answeredRaw, ReqViewStatus)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(answeredStatus, "待决") {
		t.Fatalf("已答复与已关闭决策绝不能计入待决：%s", answeredStatus)
	}
	answeredWork, err := FormatReqView(answeredRaw, ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"已答复决策（1 条，不含正文）：D-31",
		"ks decision get D-31",
		"ks decision list --req R-63",
		"已关闭 / 撤回决策（非当前有效指令，共 2 条）：D-30（已由 D-31 替代）、D-29",
	} {
		if !strings.Contains(answeredWork, want) {
			t.Fatalf("已答 / 已关闭决策 work 输出缺少 %q：\n%s", want, answeredWork)
		}
	}
	if strings.Contains(answeredWork, "待答复决策") {
		t.Fatalf("无待答决策时不应出现待答复提示：\n%s", answeredWork)
	}

	fromOnlyRaw, _ := json.Marshal(map[string]any{
		"code":          "R-64",
		"title":         "仅来源决策",
		"status":        "ready",
		"from_decision": "D-18",
		"decisions":     []any{},
	})
	fromOnlyOut, err := FormatReqView(fromOnlyRaw, ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fromOnlyOut, "来源决策 D-18") || strings.Contains(fromOnlyOut, "已答复决策") || strings.Contains(fromOnlyOut, "待答复决策") {
		t.Fatalf("仅来源决策输出异常：\n%s", fromOnlyOut)
	}
}

func TestMCPReqGetViewsZeroSideEffectsAndCompat(t *testing.T) {
	fix := buildLongCardFixture()
	rawFix, _ := json.Marshal(fix)

	var reqCalls, fileCalls, commitsCalls int
	cs, closeCS := setupFakeMCPServer(t, "dsh", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/agent/requirements/R-99":
			reqCalls++
			_, _ = w.Write(rawFix)
		case r.URL.Path == "/agent/requirements/R-99/commits":
			commitsCalls++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    "R-99",
				"commits": []map[string]any{{"link": "abcdef1234567", "summary": "实现状态机 (R-99)"}},
			})
		case strings.HasPrefix(r.URL.Path, "/agent/files/"):
			fileCalls++
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("fake-png-bytes"))
		default:
			http.NotFound(w, r)
		}
	})
	defer closeCS()

	ctx := context.Background()

	// 1. view=status：零附件下载、零图片返回、零额外 commits 请求
	resStatus, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "req_get",
		Arguments: map[string]any{"ref": "R-99", "view": "status"},
	})
	if err != nil || resStatus.IsError {
		t.Fatalf("req_get(status) 失败：err=%v res=%+v", err, resStatus)
	}
	if reqCalls != 1 || fileCalls != 0 || commitsCalls != 0 {
		t.Fatalf("status 视图应零下载零额外请求：req=%d file=%d commits=%d", reqCalls, fileCalls, commitsCalls)
	}
	if len(resStatus.Content) != 1 {
		t.Fatalf("status 视图应只返回 1 个文本内容块，实际 %d", len(resStatus.Content))
	}
	wantStatus, _ := FormatReqView(rawFix, ReqViewStatus)
	if got := resStatus.Content[0].(*mcp.TextContent).Text; got != wantStatus {
		t.Fatalf("MCP status 输出与共享格式化不一致：\ngot:  %q\nwant: %q", got, wantStatus)
	}

	// 2. view=work：零附件下载、零图片返回、零额外 commits 请求
	resWork, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "req_get",
		Arguments: map[string]any{"ref": "R-99", "view": "work"},
	})
	if err != nil || resWork.IsError {
		t.Fatalf("req_get(work) 失败：err=%v res=%+v", err, resWork)
	}
	if reqCalls != 2 || fileCalls != 0 || commitsCalls != 0 {
		t.Fatalf("work 视图应零下载零额外请求：req=%d file=%d commits=%d", reqCalls, fileCalls, commitsCalls)
	}
	if len(resWork.Content) != 1 {
		t.Fatalf("work 视图应只返回 1 个文本内容块（零图片、零 commits 附加块），实际 %d", len(resWork.Content))
	}
	wantWork, _ := FormatReqView(rawFix, ReqViewWork)
	if got := resWork.Content[0].(*mcp.TextContent).Text; got != wantWork {
		t.Fatalf("MCP work 输出与共享格式化不一致")
	}

	// 3. 互斥参数 full=true + view（含显式空串）、显式空 view=""、空白 view、未知 view：全部明确报错且不发请求，不回退全量
	for _, args := range []map[string]any{
		{"ref": "R-99", "view": "work", "full": true},
		{"ref": "R-99", "view": "status", "full": true},
		{"ref": "R-99", "view": "", "full": true},
		{"ref": "R-99", "view": ""},
		{"ref": "R-99", "view": "   "},
		{"ref": "R-99", "view": "bogus"},
	} {
		resBad, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "req_get", Arguments: args})
		if err == nil && !resBad.IsError {
			t.Fatalf("非法参数 %v 应报错，got %+v", args, resBad)
		}
	}
	if reqCalls != 2 || fileCalls != 0 || commitsCalls != 0 {
		t.Fatalf("非法参数报错不应发请求：req=%d file=%d commits=%d", reqCalls, fileCalls, commitsCalls)
	}

	// 4. 原默认调用（不传 view、不传 full）：保留原有摘要、本地化附件、commits 与图片返回
	resDef, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "req_get",
		Arguments: map[string]any{"ref": "R-99"},
	})
	if err != nil || resDef.IsError {
		t.Fatalf("默认 req_get 失败：err=%v res=%+v", err, resDef)
	}
	if fileCalls == 0 || commitsCalls != 1 {
		t.Fatalf("默认 req_get 应保持附件下载与 commits 查询：file=%d commits=%d", fileCalls, commitsCalls)
	}
	imgCount := 0
	for _, c := range resDef.Content {
		if _, ok := c.(*mcp.ImageContent); ok {
			imgCount++
		}
	}
	if imgCount == 0 {
		t.Fatalf("默认 req_get 应仍返回附图，实际 0 张")
	}

	// 5. full=true：保持完整 JSON 与附件/commits/图片行为
	fileBefore := fileCalls
	resFull, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "req_get",
		Arguments: map[string]any{"ref": "R-99", "full": true},
	})
	if err != nil || resFull.IsError {
		t.Fatalf("full=true req_get 失败：err=%v res=%+v", err, resFull)
	}
	if commitsCalls != 2 || fileCalls <= fileBefore {
		t.Fatalf("full=true 应保持原有拉取行为：fileDelta=%d commits=%d", fileCalls-fileBefore, commitsCalls)
	}
	var parsed map[string]any
	fullText := resFull.Content[0].(*mcp.TextContent).Text
	if err := json.Unmarshal([]byte(fullText), &parsed); err != nil {
		t.Fatalf("full=true 应返回合法完整 JSON：%v", err)
	}
	if parsed["id"] != "01REQ-LONG-CARD-UUID" {
		t.Fatalf("full=true 缺少原始字段 id：%v", parsed["id"])
	}
}
