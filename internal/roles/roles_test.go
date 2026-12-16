package roles

import (
	"strings"
	"testing"
)

// 别称识别（R-190）：标识、英文简写、中文名、别称和「接管 / 当 / 做」的说法都映射到标识。
func TestResolve(t *testing.T) {
	for in, want := range map[string]string{
		"aide": "aide", "Aide": "aide", "主助理": "aide", "参谋": "aide", "当参谋": "aide", "做主助理": "aide", "助理": "aide", "领航": "aide", "特助": "aide", "总助": "aide",
		"advisor": "advisor", "Adv": "advisor", "顾问": "advisor", "当顾问": "advisor",
		"reviewer": "reviewer", "Rev": "reviewer", "评审": "reviewer", "当审查员": "reviewer",
		"pm": "pm", "PM": "pm", "接管 PM": "pm", "接管PM": "pm", "主调度": "pm", "调度": "pm", "项目经理": "pm", "统筹": "pm",
		"dev": "dev", "Dev": "dev", "开发": "dev", "做开发": "dev", "程序员": "dev",
		"none": "", "": "",
	} {
		got, ok := Resolve(in)
		if !ok || got != want {
			t.Errorf("Resolve(%q) = %q, %v；want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"厨师", "subagent", "子任务"} {
		if _, ok := Resolve(bad); ok {
			t.Errorf("Resolve(%q) 应认不出", bad)
		}
	}
	if !Unique(Aide) || !Unique(PM) || Unique(Advisor) || !Resident(Aide) || Resident(Advisor) {
		t.Error("主助理、主调度每项目唯一；主助理常驻、顾问不常驻")
	}
}

// R-229：主调度提示词写明小验证与二次退回复盘；主调度、开发写明待命超时。
func TestPMPromptRework(t *testing.T) {
	pm := Prompt(PM)
	for _, want := range []string{"小验证子任务", "这条路行不行", "附证据", "验证通过再派全套实现", "第二次被退回", "先停下复盘做法", "不要接着在原做法上修补", "纸鸢在泳道上标「待命超时」"} {
		if !strings.Contains(pm, want) {
			t.Fatalf("主调度提示词缺 %q", want)
		}
	}
	if dev := Prompt(Dev); !strings.Contains(dev, "待命超时") || !strings.Contains(dev, "不再给你送订阅事件") {
		t.Fatal("开发提示词应写明待命超时")
	}
}

// R-243：做事的身份都写明「原型 / 方案做完当场提决策」「等别的需求就设受阻并指向它」。
func TestPromptWaitOn(t *testing.T) {
	for _, r := range []string{PM, Dev, Aide, Advisor} {
		p := Prompt(r)
		for _, want := range []string{"做完原型 / 方案，当场用 decision_raise", "设为 blocked 并用 waiting_on 指向它", "不要一直标着进行中干等", "自己正在做的、只是还没做完的不设受阻"} {
			if !strings.Contains(p, want) {
				t.Fatalf("%s 提示词缺 %q", r, want)
			}
		}
	}
}

// R-433：全部角色提示词与轻接入决策帮助统一引导多点决策（points），消除「只问一件事 / 拆成单独决策」矛盾引导。
func TestPromptPointsUnified(t *testing.T) {
	for _, r := range []string{PM, Dev, Aide, Advisor, Reviewer} {
		p := Prompt(r)
		if !strings.Contains(p, "points") || !strings.Contains(p, "approval: true") {
			t.Fatalf("%s 提示词应包含 points 与 approval: true 引导", r)
		}
		for _, bad := range []string{"每次只问一件事", "一次只问一件事", "只问一件事", "拆成单独的决策"} {
			if strings.Contains(p, bad) {
				t.Fatalf("%s 提示词不应再包含矛盾引导 %q", r, bad)
			}
		}
	}
	svc, ok := FindService("decision")
	if !ok {
		t.Fatal("应存在 decision 服务帮助")
	}
	if !strings.Contains(svc.Text, "--points") || !strings.Contains(svc.Text, `"approval":true`) || strings.Contains(svc.Text, "一次只问一件事") {
		t.Fatalf("decision 服务帮助未统一 points 引导：\n%s", svc.Text)
	}
}

// R-440：身份提示词完整 Compose 下发体积回归上限（PM ≤ 15 KB，其余完整身份同步压降）。
func TestPromptSizeBudget(t *testing.T) {
	limits := map[string]int{
		PM:       15 * 1024, // 15360 bytes（优化前 30927 bytes）
		Dev:      12 * 1024, // 12288 bytes（优化前 24531 bytes）
		Aide:     12 * 1024, // 12288 bytes（优化前 22815 bytes）
		Advisor:  11 * 1024, // 11264 bytes（优化前 17788 bytes）
		Reviewer: 11 * 1024, // 11264 bytes（优化前 17354 bytes）
		Lite:     2 * 1024,  // 2048 bytes（优化前 1304 bytes）
	}
	for role, maxBytes := range limits {
		got := len(Compose(role, ""))
		if got > maxBytes {
			t.Errorf("%s Compose 体积 %d bytes（%.2f KB）超过上限 %d bytes（%.2f KB）",
				role, got, float64(got)/1024, maxBytes, float64(maxBytes)/1024)
		}
	}
}

// R-440：精简后全部核心状态机、硬门禁与 R-435/R-436/R-437/R-438/R-447 关键规则均须保留。
func TestPromptHardGatesRetained(t *testing.T) {
	commonMust := []string{
		"session_link_req", "不得自行标 done", "ks wait", "只有收到 ks wait 结束的通知后才重新挂", "Claude Code", "Codex", "Antigravity",
		"WaitMsBeforeAsync=500", "BypassSandbox=true",
		"decision_raise", "points", "approval: true", "hard", "irreversible",
		"req_request_status", "req_edit", "approval = D-x",
		"nice -n 10", "-p 4",
		"--fyi", "不累计空等", "R-447", "handoff_write", "ks arrange add",
		"ks session start", "ks help handoff",
		"secret_request", "ks secret run", "严禁打印",
		"docs/copywriting.md", "真实数据", "ks help",
	}
	for _, r := range All {
		p := Prompt(r)
		for _, want := range commonMust {
			if !strings.Contains(p, want) {
				t.Errorf("%s 提示词缺失核心门禁关键词 %q", r, want)
			}
		}
	}
	roleMust := map[string][]string{
		PM:       {"cherry-pick -x", "绝不擅自 push", "ks session start", "dev_recommend", "brief_set", "stage_submit", "evidence_void"},
		Dev:      {"Dev 不能放行草稿", "commit_link", "copy.test.ts", "ks help handoff"},
		Aide:     {"decision_answer", "hard_check", "away_escalate", "away_set", "evidence_void"},
		Advisor:  {"默认不常驻", "不用常驻", "option_images"},
		Reviewer: {"review_submit", "ks req review", "只读代码未实测写 ask", "不改代码"},
	}
	for r, wants := range roleMust {
		p := Prompt(r)
		for _, want := range wants {
			if !strings.Contains(p, want) {
				t.Errorf("%s 专属提示词缺失 %q", r, want)
			}
		}
	}
}

// R-440：下沉到 ks help <主题> 的完整身份手册齐全、可按名称与别称查找且控制字数。
func TestGuidesAndHelpIndex(t *testing.T) {
	wantGuides := []string{"evidence", "blocks", "req", "handoff", "team", "plan", "away"}
	idx := GuideIndex()
	for _, name := range wantGuides {
		g, ok := FindGuide(name)
		if !ok || g.Name != name {
			t.Fatalf("FindGuide(%q) 应找到手册", name)
		}
		if got, ok := FindHelp(name); !ok || got.Name != name {
			t.Fatalf("FindHelp(%q) 应找到手册", name)
		}
		if !strings.Contains(idx, "ks help "+name) {
			t.Errorf("GuideIndex 缺 ks help %s", name)
		}
		if n := len([]rune(g.Text)); n == 0 || n > GuideMax {
			t.Errorf("ks help %s 字数 %d 不在 (0, %d] 范围内", name, n, GuideMax)
		}
		for _, a := range g.Aliases {
			if got, ok := FindHelp(a); !ok || got.Name != name {
				t.Errorf("FindHelp(%q) 应映射到 %s", a, name)
			}
		}
	}
	for label, text := range map[string]string{
		"DecisionDetailHelp": DecisionDetailHelp,
		"SecretDetailHelp":   SecretDetailHelp,
		"WaitDetailHelp":     WaitDetailHelp,
	} {
		if n := len([]rune(text)); n == 0 || n > GuideMax {
			t.Errorf("%s 字数 %d 不在 (0, %d] 范围内", label, n, GuideMax)
		}
	}
}

// R-481：身份提示词与 ks help arrange 写明当前安排只放临时安排、四类信息归属、默认 24h 与超 24h 必填理由，且正文不重复写谁、何时说的。
func TestArrangeGuidanceR481(t *testing.T) {
	for _, r := range All {
		p := Prompt(r)
		for _, want := range []string{"只放临时安排", "默认 24h", "--reason", "项目工作方式", "排期写简报或计划", "拍板内容看决策", "不重复写谁、何时说的"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s 提示词缺失 R-481 引导 %q", r, want)
			}
		}
	}
	g, ok := FindHelp("arrange")
	if !ok {
		t.Fatal("ks help arrange 应命中帮助手册")
	}
	for _, want := range []string{"只放临时安排", "默认 24 小时到期", "--reason", "项目工作方式", "排期写简报", "拍板内容看决策", "不重复写谁、何时说的"} {
		if !strings.Contains(g.Text, want) {
			t.Errorf("ks help arrange 缺失 R-481 引导 %q", want)
		}
	}
}

// R-493：身份提示词与 ks help arrange 写明长期规矩改动走 ks arrange style 申请（用户批准后纸鸢写入），不再请用户手贴。
func TestWorkingStyleRequestGuidanceR493(t *testing.T) {
	for _, r := range All {
		p := Prompt(r)
		for _, want := range []string{"ks arrange style", "用户批准后纸鸢写入", "不请用户手贴"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s 提示词缺失 R-493 引导 %q", r, want)
			}
		}
		if strings.Contains(p, "会话只读，需调整先提决策") {
			t.Errorf("%s 提示词仍写着旧说法「会话只读，需调整先提决策」", r)
		}
	}
	g, ok := FindHelp("arrange")
	if !ok {
		t.Fatal("ks help arrange 应命中帮助手册")
	}
	for _, want := range []string{"arrange_style", "ks arrange style", "--add", "--remove", "改前改后对比", "用户批准后纸鸢写入本项目", "拒绝不改", "不要请用户手贴"} {
		if !strings.Contains(g.Text, want) {
			t.Errorf("ks help arrange 缺失 R-493 引导 %q", want)
		}
	}
}

// R-561：全部身份提示词与 ks help hook 注明 Hub 对外地址见 ks status。
func TestPublicURLGuidanceR561(t *testing.T) {
	want := "Hub 的对外地址见 ks status，接外部服务时用它"
	for _, r := range All {
		p := Prompt(r)
		if !strings.Contains(p, want) {
			t.Errorf("%s 提示词缺失 R-561 引导 %q", r, want)
		}
	}
	g, ok := FindHelp("hook")
	if !ok {
		t.Fatal("ks help hook 应命中帮助手册")
	}
	if !strings.Contains(g.Text, want) {
		t.Errorf("ks help hook 缺失 R-561 引导 %q", want)
	}
}

// R-637：身份提示词与 ks help req / plan 更新了 ks req list（--status / --json）与 ks plan list 用法。
func TestCLIUsageGuidanceR637(t *testing.T) {
	for _, r := range All {
		p := Prompt(r)
		for _, want := range []string{"ks req list", "--status", "--json", "ks plan list"} {
			if !strings.Contains(p, want) {
				t.Errorf("%s 提示词缺失 R-637 用法 %q", r, want)
			}
		}
	}
	gReq, ok := FindHelp("req")
	if !ok {
		t.Fatal("ks help req 应命中帮助手册")
	}
	for _, want := range []string{"ks req list", "--status", "--json"} {
		if !strings.Contains(gReq.Text, want) {
			t.Errorf("ks help req 缺失 %q", want)
		}
	}
	gPlan, ok := FindHelp("plan")
	if !ok {
		t.Fatal("ks help plan 应命中帮助手册")
	}
	for _, want := range []string{"ks plan list", "--status", "--json"} {
		if !strings.Contains(gPlan.Text, want) {
			t.Errorf("ks help plan 缺失 %q", want)
		}
	}
}

// R-640：身份提示词与 ks help 不再出现「换班」与「ks relay」。
func TestNoRelayWordingR640(t *testing.T) {
	for _, r := range append([]string{Lite}, All...) {
		p := Compose(r, "")
		for _, banned := range []string{"换班", "ks relay"} {
			if strings.Contains(p, banned) {
				t.Errorf("%s 提示词不应包含 %q", r, banned)
			}
		}
	}
	for _, g := range Guides {
		for _, banned := range []string{"换班", "ks relay"} {
			if strings.Contains(g.Title, banned) || strings.Contains(g.Text, banned) {
				t.Errorf("ks help %s 不应包含 %q", g.Name, banned)
			}
		}
		for _, a := range g.Aliases {
			if a == "换班" || a == "relay" {
				t.Errorf("ks help %s 不应保留已删别称 %q", g.Name, a)
			}
		}
	}
	for _, s := range Services {
		for _, banned := range []string{"换班", "ks relay"} {
			if strings.Contains(s.Title, banned) || strings.Contains(s.Text, banned) {
				t.Errorf("ks help %s 服务说明不应包含 %q", s.Name, banned)
			}
		}
	}
	for label, text := range map[string]string{
		"GuideIndex":         GuideIndex(),
		"DecisionDetailHelp": DecisionDetailHelp,
		"SecretDetailHelp":   SecretDetailHelp,
		"WaitDetailHelp":     WaitDetailHelp,
	} {
		for _, banned := range []string{"换班", "ks relay"} {
			if strings.Contains(text, banned) {
				t.Errorf("%s 不应包含 %q", label, banned)
			}
		}
	}
}

func TestAgentReadingGuidance(t *testing.T) {
	for _, r := range All {
		p := Prompt(r)
		for _, want := range []string{
			"req_list(active=true)", "ks req list --active",
			`req_get(view="work")`, "ks req get R-x --view work",
			"查进度用 status", "不反复重拉", "有变更或重接手时刷新",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("%s 提示词缺失按需读取引导 %q", r, want)
			}
		}
	}
	dev := Prompt(Dev)
	for _, want := range []string{"不必频繁拉全项目 JSON", "先检索定位再按需读片段", "长测试日志保留本地"} {
		if !strings.Contains(dev, want) {
			t.Errorf("dev 提示词缺失 %q", want)
		}
	}
	pm := Prompt(PM)
	for _, want := range []string{"查在办用 active、跟进度用 status", "已知编号先取 work", "先检索定位再按需读片段"} {
		if !strings.Contains(pm, want) {
			t.Errorf("pm 提示词缺失 %q", want)
		}
	}
	if strings.Contains(LitePrompt(), "--view work") {
		t.Error("轻接入提示词不应强塞完整身份需求读取流程")
	}
	gReq, ok := FindHelp("req")
	if !ok {
		t.Fatal("ks help req 应命中")
	}
	for _, want := range []string{"--active", "--view status", "--view work", "full=true"} {
		if !strings.Contains(gReq.Text, want) {
			t.Errorf("ks help req 缺失 %q", want)
		}
	}
}
