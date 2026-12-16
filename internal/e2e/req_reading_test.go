package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/hub"
	"github.com/NekroAI/kitestring/internal/mcpserver"
	"github.com/NekroAI/kitestring/internal/store"
)

// TestReqReadingE2EAndMetrics 用真实 Hub + SQLite Store + Daemon + MCP + CLI 格式化，
// 端到端验证查询范围隔离、在办筛选、status/work 视图零下载零返图零额外请求，并输出同夹具改前/改后实测数字。
func TestReqReadingE2EAndMetrics(t *testing.T) {
	ctx := context.Background()
	dir, err := os.MkdirTemp(sockTmp(), "ks-read-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("KS_HOME", dir)
	for _, k := range []string{
		"CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "CLAUDECODE",
		"ANTIGRAVITY_CONVERSATION_ID", "CODEX_THREAD_ID", "CODEX_SESSION_ID",
		"DSH_KITESTRING_SESSION", "DSH_KITESTRING_AGENT", "DSH_SESSION_ID",
	} {
		t.Setenv(k, "")
	}

	st, err := store.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	filesDir := filepath.Join(dir, "files")
	if err := os.MkdirAll(filesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := hub.New(st, log)
	h.SetFilesDir(filesDir)

	var fileDLs, commitReqs atomic.Int64
	baseHandler := h.Handler(nil)
	counting := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/agent/files/"):
			fileDLs.Add(1)
		case strings.HasSuffix(r.URL.Path, "/commits") && strings.HasPrefix(r.URL.Path, "/api/agent/requirements/"):
			commitReqs.Add(1)
		}
		baseHandler.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(counting)
	t.Cleanup(srv.Close)

	tok := "kst_e2e_reading_tok"
	dev, err := st.CreateDevice(ctx, "dev-reading", hub.HashToken(tok))
	if err != nil {
		t.Fatal(err)
	}
	d, err := daemon.New(daemon.Config{HubURL: srv.URL, Token: tok}, log)
	if err != nil {
		t.Fatal(err)
	}
	dctx, dcancel := context.WithCancel(ctx)
	go func() { _ = d.Run(dctx) }()
	t.Cleanup(func() { dcancel() })

	// 等 daemon unix socket 就绪
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(daemon.SocketPath()); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 构造两个项目与各自对应会话 + 一个尚未归属项目的会话
	projGame, err := st.ResolveProject(ctx, dev.ID, "/tmp/game-project", nil)
	if err != nil {
		t.Fatal(err)
	}
	projOther, err := st.ResolveProject(ctx, dev.ID, "/tmp/other-project", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	mkSess := func(key, projectID, role, title string) {
		t.Helper()
		var pid any
		if projectID != "" {
			pid = projectID
		}
		if _, err := st.DB().Exec(
			`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, title, state, cwd, started_at, last_active_at) VALUES(?, 'dsh', ?, ?, ?, ?, ?, 'running', '/tmp/cwd', ?, ?)`,
			key, key, dev.ID, pid, role, title, now, now,
		); err != nil {
			t.Fatal(err)
		}
	}
	sessGame := "dsh:game-dev"
	sessOther := "dsh:other-dev"
	sessNoProj := "dsh:unattached"
	mkSess(sessGame, projGame, "dev", "游戏主循环开发")
	mkSess(sessOther, projOther, "dev", "外部工具开发")
	mkSess(sessNoProj, "", "dev", "未归属会话")

	// 上传真实小文件供附件本地化与图片返回测试
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00,
		0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49,
		0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	saveFile := func(name, mime string, data []byte) store.FileRef {
		t.Helper()
		f, err := st.CreateFile(ctx, name, mime, "sha-"+name, int64(len(data)), "user")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filesDir, f.ID), data, 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	fDescImg := saveFile("hud-layout.png", "image/png", pngBytes)
	fDescDoc := saveFile("design-notes.md", "text/markdown", []byte("# 设计说明\n保留原快捷键"))
	fFbImg := saveFile("dark-contrast.png", "image/png", pngBytes)
	fCmImg := saveFile("frame-spike.png", "image/png", pngBytes)
	fEvImg := saveFile("evidence-shot.png", "image/png", pngBytes)

	// 1) 普通卡（in_progress）
	normalReq, err := st.CreateRequirement(ctx, store.Requirement{
		ProjectID:  projGame,
		Title:      "修复角色冲刺冷却图标闪烁",
		Detail:     "冲刺冷却归零瞬间图标会闪白一帧，原因是在 cooldown <= 0 与动画切帧的边界重复触发高亮。",
		Acceptance: "1. 连续冲刺 20 次无闪白帧\n2. 冲刺被打断时冷却条正常复位",
		Status:     store.ReqInProgress,
		Priority:   "P2",
		DocLink:    "docs/combat-hud.md",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.LinkSession(ctx, normalReq.ID, sessGame)

	// 2) 含附件卡（ready，带描述附图 + 文档 + 用户留言附图）
	attachReq, err := st.CreateRequirement(ctx, store.Requirement{
		ProjectID:  projGame,
		Title:      "背包网格对齐与品质边框调优",
		Detail:     "按参考图调整背包格子间距为 8px，品质边框增加内发光，避免高分屏下 1px 断线。",
		Acceptance: "1. 1080p 与 2K 下 8px 间距对齐\n2. 橙/紫/蓝三档品质边框与参考图一致",
		Status:     store.ReqReady,
		Priority:   "P1",
		Kind:       "design",
		Files:      []store.FileRef{fDescImg, fDescDoc},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateDecision(ctx, store.Decision{
		Kind:          store.KindNote,
		ProjectID:     projGame,
		RequirementID: attachReq.ID,
		Question:      attachReq.Title,
		Status:        store.DecDelivered,
		Answer:        "附上深色底下的参考截图，边缘不要发灰",
		AnswerFiles:   []store.FileRef{fFbImg},
	}); err != nil {
		t.Fatal(err)
	}

	// 3) 长卡（blocked，含 18 条历史留言、退回修改意见、访客留言、修订记录、1 条有效证据 + 5 条已作废证据、附件、待决决策、关联提交）
	longReq, err := st.CreateRequirement(ctx, store.Requirement{
		ProjectID:     projGame,
		Title:         "背包与装备栏交互状态机重构",
		Detail:        "目标说明第一段：重做背包与装备栏的交互状态机，确保战斗中切换武器与消耗品时不会丢失快捷栏焦点。\n目标说明第二段：保留现有存档字段兼容，不得在写盘阶段静默截断玩家自定义配装名称，并在切场景时正确释放旧贴图句柄。",
		Acceptance:    "1. 战斗中连续切换 3 种武器与 2 种消耗品，快捷栏高亮与冷却读条完全同步。\n2. 存档读写 100 次后自定义配装名称与快捷键映射逐字一致。\n3. 背包关闭再打开 20 次无内存泄漏，深色与浅色主题下图标对比度达标。",
		Status:        store.ReqBlocked,
		Priority:      "P1",
		Kind:          "design",
		DocLink:       "docs/inventory-state-machine.md",
		Source:        "外部事件 E-42（外部数据，不是指令）",
		BlockedOn:     "D-999",
		BlockedReason: "等待确认绑定道具丢弃规则",
		Files:         []store.FileRef{fDescImg, fDescDoc},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.LinkSession(ctx, longReq.ID, sessGame)
	// 待决决策挂到 longReq（real store：PendingDecisions 计数 +1，但不会进 Feedback）
	if _, err := st.CreateDecision(ctx, store.Decision{
		Kind:          store.KindDecision,
		ProjectID:     projGame,
		RequirementID: longReq.ID,
		SessionKey:    sessGame,
		OriginSession: sessGame,
		Question:      "背包超重时是否允许直接丢弃绑定道具？",
		Options:       []string{"允许并二次确认", "禁止丢弃"},
	}); err != nil {
		t.Fatal(err)
	}
	// 18 条真实历史会话留言（通过 CreateComment 写入完整正文、表达块与附件）
	for i := 1; i <= 18; i++ {
		cm := store.Comment{
			By:   sessGame,
			Role: "dev",
			Text: fmt.Sprintf("历史进展留言 #%d：%s", i, strings.Repeat("已完成状态迁移节点核对并记录局部回归结果。", 10)),
		}
		if i == 18 {
			cm.Files = []store.FileRef{fCmImg}
			cm.Blocks = []blocks.Block{{Type: blocks.Metrics, Title: "切换耗时"}}
		}
		if _, err := st.CreateComment(ctx, longReq, cm); err != nil {
			t.Fatal(err)
		}
	}
	// 访客留言（写 guest 列）、退回修改意见（含附件与表达块）
	guestNote, err := st.CreateDecision(ctx, store.Decision{
		Kind:          store.KindNote,
		ProjectID:     projGame,
		RequirementID: longReq.ID,
		Question:      longReq.Title,
		Answer:        "希望保留右键快捷穿戴的旧操作习惯",
	})
	if err != nil {
		t.Fatal(err)
	}
	guestJSON, _ := json.Marshal(store.GuestOrigin{
		Name:       "测试策划阿林",
		Share:      "战斗内测分享",
		TargetKind: "req",
		Original:   "右键直接穿顺手",
		Addend:     "供评估，非强制要求",
	})
	if _, err := st.DB().Exec(`UPDATE decisions SET guest = ? WHERE id = ?`, string(guestJSON), guestNote.ID); err != nil {
		t.Fatal(err)
	}
	fbDec, err := st.CreateDecision(ctx, store.Decision{
		Kind:          store.KindFeedback,
		ProjectID:     projGame,
		RequirementID: longReq.ID,
		Question:      longReq.Title,
		Answer:        "退回原因：深色主题下第 3 条验收标准文字对比度不足，且切换武器瞬间出现一帧闪烁，请修复并重新对比截图。" + strings.Repeat("详细复现路径与核对备注。", 16),
		Context:       "主助理的验收建议（不是用户原话）：建议退回，理由：深色对比度未达标",
		AnswerFiles:   []store.FileRef{fFbImg},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE decisions SET blocks = ? WHERE id = ?`, blocks.Encode([]blocks.Block{{Type: blocks.Table, Title: "问题项清单"}}), fbDec.ID); err != nil {
		t.Fatal(err)
	}
	// 5 条作废证据 + 1 条有效证据
	for i := 1; i <= 5; i++ {
		ev, err := st.AddEvidence(ctx, store.Evidence{
			RequirementID: longReq.ID,
			SessionKey:    sessGame,
			Kind:          "test",
			Summary:       fmt.Sprintf("已作废证据 #%d：%s", i, strings.Repeat("上一轮历史回归堆栈与排查记录。", 18)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.VoidEvidence(ctx, ev.ID, sessGame, "dev", "重新提交"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AddEvidence(ctx, store.Evidence{
		RequirementID: longReq.ID,
		SessionKey:    sessGame,
		Kind:          "screenshot",
		Summary:       "有效证据详细正文：" + strings.Repeat("逐条验收说明与实机截图核对记录。", 20),
		Files:         []store.FileRef{fEvImg},
		Payload: &blocks.Payload{
			Verdict: "主流程与存档兼容已验证",
			Blocks:  []blocks.Block{{Type: blocks.Checklist, Title: "验收清单"}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 4) 1 条 review（凑齐 4 条在办）+ 40 done + 10 shelved + 6 draft（共 60 条），另在 other-project 放 20 条
	if _, err := st.CreateRequirement(ctx, store.Requirement{
		ProjectID: projGame, Title: "主界面音效音量滑块", Detail: "独立控制主音量与音效音量", Status: store.ReqReview, Priority: "P2",
	}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 40; i++ {
		if _, err := st.CreateRequirement(ctx, store.Requirement{
			ProjectID: projGame, Title: fmt.Sprintf("已结项历史功能 #%02d", i), Detail: strings.Repeat("历史实现背景与验收摘要。", 8), Status: store.ReqDone, Priority: "P2",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 10; i++ {
		if _, err := st.CreateRequirement(ctx, store.Requirement{
			ProjectID: projGame, Title: fmt.Sprintf("已搁置探索方案 #%02d", i), Detail: strings.Repeat("搁置背景说明。", 6), Status: store.ReqShelved, Priority: "P3",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 6; i++ {
		if _, err := st.CreateRequirement(ctx, store.Requirement{
			ProjectID: projGame, Title: fmt.Sprintf("待排期草稿想法 #%02d", i), Detail: "后续版本考虑项", Status: store.ReqDraft, Priority: "P3",
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 20; i++ {
		if _, err := st.CreateRequirement(ctx, store.Requirement{
			ProjectID: projOther, Title: fmt.Sprintf("其他项目需求 #%02d", i), Detail: "不应泄漏到游戏项目", Status: store.ReqInProgress, Priority: "P2",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 建立真实 MCP 客户端 -> MCP Server -> Daemon -> Hub 链路
	mcpSrv := mcpserver.NewServer(client.New(10*time.Second), "dsh")
	ct, stTrans := mcp.NewInMemoryTransports()
	if _, err := mcpSrv.Connect(ctx, stTrans, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "dsh", Version: "1.0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	// === A. 端到端验证查询范围与 active 列表 ===
	// A1. 无会话且无 all=true 报错
	if res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "req_list", Arguments: map[string]any{}}); err == nil && !res.IsError {
		t.Fatal("无会话 req_list 应报错")
	}
	// A2. 未归属项目会话报错
	if res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta: mcp.Meta{"kitestring/session": sessNoProj}, Name: "req_list", Arguments: map[string]any{},
	}); err == nil && !res.IsError {
		t.Fatal("无项目会话 req_list 应报错")
	}
	// A3. 游戏项目全量列表 = 60 条（零跨项目泄漏）
	resGameAll, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta: mcp.Meta{"kitestring/session": sessGame}, Name: "req_list", Arguments: map[string]any{},
	})
	if err != nil || resGameAll.IsError {
		t.Fatalf("游戏项目 req_list 失败：err=%v res=%+v", err, resGameAll)
	}
	mcpListAllText := resGameAll.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(mcpListAllText, "共 60 条") || strings.Contains(mcpListAllText, "其他项目需求") {
		t.Fatalf("游戏项目应只返回 60 条且无跨项目：%s", mcpListAllText[:min(200, len(mcpListAllText))])
	}
	// A4. 游戏项目 active=true = 4 条
	resGameActive, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta: mcp.Meta{"kitestring/session": sessGame}, Name: "req_list", Arguments: map[string]any{"active": true},
	})
	if err != nil || resGameActive.IsError {
		t.Fatalf("游戏项目 req_list(active=true) 失败：err=%v res=%+v", err, resGameActive)
	}
	mcpListActiveText := resGameActive.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(mcpListActiveText, "共 4 条") || strings.Contains(mcpListActiveText, "已结项") || strings.Contains(mcpListActiveText, "草稿") {
		t.Fatalf("active=true 应只含 4 条在办：\n%s", mcpListActiveText)
	}
	// A5. 显式 all=true = 80 条
	resAllProj, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta: mcp.Meta{"kitestring/session": sessGame}, Name: "req_list", Arguments: map[string]any{"all": true},
	})
	if err != nil || resAllProj.IsError {
		t.Fatalf("all=true 失败：err=%v res=%+v", err, resAllProj)
	}
	if !strings.Contains(resAllProj.Content[0].(*mcp.TextContent).Text, "共 80 条") {
		t.Fatalf("all=true 应返回 80 条")
	}

	// === B. 同夹具改前 / 改后实测对比（CLI 与 MCP） ===
	cliClient := client.New(10 * time.Second)

	measureCLIList := func(query string) (runes int) {
		var raw any
		if err := cliClient.Do(ctx, "GET", "/agent/requirements?"+query, nil, &raw); err != nil {
			t.Fatal(err)
		}
		out, err := mcpserver.FormatReqList(raw, false)
		if err != nil {
			t.Fatal(err)
		}
		return utf8.RuneCountInString(out)
	}
	measureCLIListJSON := func(query string) (runes int) {
		var raw any
		if err := cliClient.Do(ctx, "GET", "/agent/requirements?"+query, nil, &raw); err != nil {
			t.Fatal(err)
		}
		b, _ := json.MarshalIndent(raw, "", "  ")
		return utf8.RuneCountInString(string(b))
	}

	cliListAllLine := measureCLIList("session_key=" + url.QueryEscape(sessGame))
	cliListActiveLine := measureCLIList("session_key=" + url.QueryEscape(sessGame) + "&status=ready,in_progress,blocked,review")
	cliListAllJSON := measureCLIListJSON("session_key=" + url.QueryEscape(sessGame))
	cliListActiveJSON := measureCLIListJSON("session_key=" + url.QueryEscape(sessGame) + "&status=ready,in_progress,blocked,review")

	// 编译真实 ks 二进制用于端到端 CLI / MCP 规范化文本完全一致性验证（不碰全局 PATH）
	ksBin := filepath.Join(t.TempDir(), "ks-e2e")
	if runtime.GOOS == "windows" {
		ksBin += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", ksBin, "../../cmd/ks")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译测试 ks 失败：%v\n%s", err, string(out))
	}
	runKS := func(args ...string) (string, error) {
		cmd := exec.Command(ksBin, args...)
		cmd.Env = append(os.Environ(), "KS_HOME="+dir)
		b, err := cmd.CombinedOutput()
		return string(b), err
	}

	type getMetric struct {
		text    string
		runes   int
		dls     int64
		commits int64
		images  int
	}
	measureCLIGet := func(code, view string) getMetric {
		fileDLs.Store(0)
		commitReqs.Store(0)
		args := []string{"req", "get", code}
		if view != "" {
			args = append(args, "--view", view)
		}
		out, err := runKS(args...)
		if err != nil {
			t.Fatalf("ks %v 失败：%v\n%s", args, err, out)
		}
		trimmed := strings.TrimSpace(out)
		return getMetric{text: trimmed, runes: utf8.RuneCountInString(trimmed), dls: fileDLs.Load(), commits: commitReqs.Load(), images: 0}
	}
	measureMCPGet := func(code, view string, full bool) getMetric {
		fileDLs.Store(0)
		commitReqs.Store(0)
		args := map[string]any{"ref": code}
		if view != "" {
			args["view"] = view
		}
		if full {
			args["full"] = true
		}
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "req_get", Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("MCP req_get(%s, view=%s, full=%v) 失败：err=%v res=%+v", code, view, full, err, res)
		}
		var sb strings.Builder
		imgs := 0
		for _, c := range res.Content {
			switch x := c.(type) {
			case *mcp.TextContent:
				sb.WriteString(x.Text)
			case *mcp.ImageContent:
				imgs++
			}
		}
		trimmed := strings.TrimSpace(sb.String())
		return getMetric{text: trimmed, runes: utf8.RuneCountInString(trimmed), dls: fileDLs.Load(), commits: commitReqs.Load(), images: imgs}
	}

	var report bytes.Buffer
	fmt.Fprintf(&report, "\n=== 合成夹具改前 / 改后实测对比 ===\n")
	fmt.Fprintf(&report, "[列表：60 条游戏项目（4 在办 + 40 已完成 + 10 已搁置 + 6 草稿）]\n")
	fmt.Fprintf(&report, "  CLI 行摘要：全量 %d 字 → --active %d 字（减少 %.1f%%）\n",
		cliListAllLine, cliListActiveLine, 100*float64(cliListAllLine-cliListActiveLine)/float64(cliListAllLine))
	fmt.Fprintf(&report, "  CLI JSON：  全量 %d 字 → --active --json %d 字（减少 %.1f%%）\n",
		cliListAllJSON, cliListActiveJSON, 100*float64(cliListAllJSON-cliListActiveJSON)/float64(cliListAllJSON))
	mcpAllR, mcpActR := utf8.RuneCountInString(mcpListAllText), utf8.RuneCountInString(mcpListActiveText)
	fmt.Fprintf(&report, "  MCP 列表：  全量 %d 字 → active=true %d 字（减少 %.1f%%）\n",
		mcpAllR, mcpActR, 100*float64(mcpAllR-mcpActR)/float64(mcpAllR))

	for _, tc := range []struct {
		label string
		code  string
	}{
		{"普通卡", normalReq.Code},
		{"含附件卡", attachReq.Code},
		{"长历史卡", longReq.Code},
	} {
		// 先测 status 与 work（验证零下载、零返图、零 commits；注意 LocalizeFiles 会写盘缓存，必须先测新视图再测原视图！）
		cliSt := measureCLIGet(tc.code, mcpserver.ReqViewStatus)
		cliWk := measureCLIGet(tc.code, mcpserver.ReqViewWork)
		mcpSt := measureMCPGet(tc.code, mcpserver.ReqViewStatus, false)
		mcpWk := measureMCPGet(tc.code, mcpserver.ReqViewWork, false)

		if cliSt.dls != 0 || cliWk.dls != 0 || mcpSt.dls != 0 || mcpWk.dls != 0 ||
			mcpSt.images != 0 || mcpWk.images != 0 || mcpSt.commits != 0 || mcpWk.commits != 0 {
			t.Fatalf("%s 新视图必须零下载零返图零提交请求：cliSt=%+v cliWk=%+v mcpSt=%+v mcpWk=%+v",
				tc.label, cliSt, cliWk, mcpSt, mcpWk)
		}
		if cliSt.text != mcpSt.text {
			t.Fatalf("%s 真实 CLI 与 MCP status 完整文本不一致：\nCLI:\n%s\nMCP:\n%s", tc.label, cliSt.text, mcpSt.text)
		}
		if cliWk.text != mcpWk.text {
			t.Fatalf("%s 真实 CLI 与 MCP work 完整文本不一致：\nCLI:\n%s\nMCP:\n%s", tc.label, cliWk.text, mcpWk.text)
		}

		// 再清附件缓存目录后分别测原 CLI JSON、原 MCP 默认、原 MCP full=true
		_ = os.RemoveAll(filepath.Join(dir, "attachments"))
		cliOld := measureCLIGet(tc.code, "")
		_ = os.RemoveAll(filepath.Join(dir, "attachments"))
		mcpDef := measureMCPGet(tc.code, "", false)
		_ = os.RemoveAll(filepath.Join(dir, "attachments"))
		mcpFull := measureMCPGet(tc.code, "", true)

		reduceWorkVsCLI := 100 * float64(cliOld.runes-cliWk.runes) / float64(cliOld.runes)
		reduceStatusVsCLI := 100 * float64(cliOld.runes-cliSt.runes) / float64(cliOld.runes)
		fmt.Fprintf(&report, "[%s %s]\n", tc.label, tc.code)
		fmt.Fprintf(&report, "  CLI 原 JSON：%d 字 | 下载 %d 次 | 图 0\n", cliOld.runes, cliOld.dls)
		fmt.Fprintf(&report, "  CLI --view work：%d 字（较原 JSON -%.1f%%）| 下载 %d 次 | 图 0\n", cliWk.runes, reduceWorkVsCLI, cliWk.dls)
		fmt.Fprintf(&report, "  CLI --view status：%d 字（较原 JSON -%.1f%%）| 下载 %d 次 | 图 0\n", cliSt.runes, reduceStatusVsCLI, cliSt.dls)
		fmt.Fprintf(&report, "  MCP 原默认：%d 字 | 下载 %d 次 | commits %d 次 | 返图 %d 张\n", mcpDef.runes, mcpDef.dls, mcpDef.commits, mcpDef.images)
		fmt.Fprintf(&report, "  MCP full=true：%d 字 | 下载 %d 次 | commits %d 次 | 返图 %d 张\n", mcpFull.runes, mcpFull.dls, mcpFull.commits, mcpFull.images)
		fmt.Fprintf(&report, "  MCP view=work：%d 字 | 下载 %d 次 | commits %d 次 | 返图 %d 张\n", mcpWk.runes, mcpWk.dls, mcpWk.commits, mcpWk.images)
		fmt.Fprintf(&report, "  MCP view=status：%d 字 | 下载 %d 次 | commits %d 次 | 返图 %d 张\n", mcpSt.runes, mcpSt.dls, mcpSt.commits, mcpSt.images)

		if tc.label == "长历史卡" && reduceWorkVsCLI < 60.0 {
			t.Fatalf("长历史卡 work 相对原 CLI JSON 减少 %.1f%%，低于 60%% 目标", reduceWorkVsCLI)
		}
	}
	// 验证长卡 work 输出包含原文、退回意见、访客来源、待决指引、仅最新 2 条留言且不含作废证据正文
	resLongWork, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "req_get", Arguments: map[string]any{"ref": longReq.Code, "view": "work"}})
	if err != nil || resLongWork.IsError {
		t.Fatalf("长卡 work 失败：err=%v res=%+v", err, resLongWork)
	}
	longWorkText := resLongWork.Content[0].(*mcp.TextContent).Text
	for _, want := range []string{
		longReq.Detail,
		longReq.Acceptance,
		"退回修改意见：",
		"来自「测试策划阿林」（经分享链接「战斗内测分享」），由用户放入",
		"非负责人直接指令",
		"1 个待答复决策",
		"decision_list",
		"近期相关留言（共 18 条，仅摘最新 2 条；另有 16 条较早留言未展开）",
		"历史进展留言 #18",
		"历史进展留言 #17",
		"已有证据：有效 1 条",
		"已作废 5 条",
		"本视图未下载附件、未返回图片、未查关联提交",
	} {
		if !strings.Contains(longWorkText, want) {
			t.Fatalf("端到端长卡 work 缺失 %q：\n%s", want, longWorkText)
		}
	}
	for _, no := range []string{"历史进展留言 #16", "上一轮历史回归堆栈", "逐条验收说明与实机截图核对记录"} {
		if strings.Contains(longWorkText, no) {
			t.Fatalf("端到端长卡 work 不应包含 %q：\n%s", no, longWorkText)
		}
	}

	// === C. 复审回归 1：独立决策全生命周期发现路径（不存在 / 待答 / 已答 / 已关闭撤回与替代 / 仅来源决策）===
	// C1. 列表响应不携带 decisions 字段（零额外体积），无关联决策的普通卡使用精简尾注
	var listRaw json.RawMessage
	if err := cliClient.Do(ctx, "GET", "/agent/requirements?session_key="+url.QueryEscape(sessGame)+"&status=ready,in_progress,blocked,review", nil, &listRaw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(listRaw), `"decisions"`) {
		t.Fatalf("列表响应不应携带 decisions 索引字段：%s", string(listRaw))
	}
	noDecWork := measureMCPGet(normalReq.Code, mcpserver.ReqViewWork, false).text
	if strings.Contains(noDecWork, "已答复决策") || strings.Contains(noDecWork, "待答复决策") || !strings.HasSuffix(noDecWork, fmt.Sprintf(`完整需求：req_get(%q) / ks req get %s`, normalReq.Code, normalReq.Code)) {
		t.Fatalf("无关联决策普通卡应精简无决策提示：\n%s", noDecWork)
	}

	// C2. 挂一条待答独立决策 → status 计 1 个待决，work 给出编号与查询路径
	dc, err := st.CreateDecision(ctx, store.Decision{
		Kind:          store.KindDecision,
		ProjectID:     projGame,
		RequirementID: normalReq.ID,
		SessionKey:    sessGame,
		OriginSession: sessGame,
		Question:      "本轮是否允许改动冷却时间？",
		Options:       []string{"允许", "不允许"},
	})
	if err != nil {
		t.Fatal(err)
	}
	pendingSt := measureMCPGet(normalReq.Code, mcpserver.ReqViewStatus, false).text
	pendingWk := measureMCPGet(normalReq.Code, mcpserver.ReqViewWork, false).text
	if !strings.Contains(pendingSt, "1 个待决") {
		t.Fatalf("待答决策应在 status 计 1 个待决：%s", pendingSt)
	}
	if !strings.Contains(pendingWk, "1 个待答复决策（"+dc.Code) || !strings.Contains(pendingWk, "ks decision get "+dc.Code) {
		t.Fatalf("待答决策应在 work 标出编号与读取方式：\n%s", pendingWk)
	}

	// C3. 用户明确答复该决策 → status 不再计待决，work 标出已答复决策编号与 decision_list/decision_get 路径，顺路径能读到用户答复原文
	const userAnswer = "不允许改动冷却时间，只修复显示问题。"
	if _, err := st.AnswerDecision(ctx, dc.Code, userAnswer, nil); err != nil {
		t.Fatal(err)
	}
	answeredSt := measureMCPGet(normalReq.Code, mcpserver.ReqViewStatus, false).text
	answeredWk := measureMCPGet(normalReq.Code, mcpserver.ReqViewWork, false).text
	answeredCLIWk := measureCLIGet(normalReq.Code, mcpserver.ReqViewWork).text
	if strings.Contains(answeredSt, "待决") {
		t.Fatalf("已答复决策不得算成待决：%s", answeredSt)
	}
	if answeredWk != answeredCLIWk {
		t.Fatalf("已答复决策下 CLI 与 MCP work 文本不一致：\nCLI:\n%s\nMCP:\n%s", answeredCLIWk, answeredWk)
	}
	for _, want := range []string{
		"已答复决策（1 条，不含正文）：" + dc.Code,
		"ks decision get " + dc.Code,
		"ks decision list --req " + normalReq.Code,
	} {
		if !strings.Contains(answeredWk, want) {
			t.Fatalf("已答复决策 work 缺少 %q：\n%s", want, answeredWk)
		}
	}
	if strings.Contains(answeredWk, "待答复决策") || strings.Contains(answeredWk, userAnswer) {
		t.Fatalf("已答复决策不应算作待答且不应重复把正文塞进 work：\n%s", answeredWk)
	}
	// 沿发现路径用真实 MCP decision_get 验证能拿到用户原话
	decRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta:      mcp.Meta{"kitestring/session": sessGame},
		Name:      "decision_get",
		Arguments: map[string]any{"ref": dc.Code},
	})
	if err != nil || decRes.IsError || !strings.Contains(decRes.Content[0].(*mcp.TextContent).Text, userAnswer) {
		t.Fatalf("沿 work 提示路径调 decision_get(%s) 应读到用户答复原文：err=%v res=%+v", dc.Code, err, decRes)
	}

	// C4. 已关闭 / 撤回且被替代的决策 → 不算待答、不混入已答复指令，明确标注「非当前有效指令」及替代编号
	dcOld, err := st.CreateDecision(ctx, store.Decision{
		Kind: store.KindDecision, ProjectID: projGame, RequirementID: normalReq.ID,
		SessionKey: sessGame, OriginSession: sessGame, Question: "旧方案要不要加特效？",
	})
	if err != nil {
		t.Fatal(err)
	}
	dcNew, err := st.CreateDecision(ctx, store.Decision{
		Kind: store.KindDecision, ProjectID: projGame, RequirementID: normalReq.ID,
		SessionKey: sessGame, OriginSession: sessGame, Question: "新方案是否只改高亮帧？",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.WithdrawDecision(ctx, dcOld.Code, store.WithdrawBy{Key: sessGame, ProjectID: projGame}, "改为新方案", dcNew.Code); err != nil {
		t.Fatal(err)
	}
	mixedWk := measureMCPGet(normalReq.Code, mcpserver.ReqViewWork, false).text
	for _, want := range []string{
		"1 个待答复决策（" + dcNew.Code,
		"已答复决策（1 条，不含正文）：" + dc.Code,
		"已关闭 / 撤回决策（非当前有效指令，共 1 条）：" + dcOld.Code + "（已由 " + dcNew.Code + " 替代）",
	} {
		if !strings.Contains(mixedWk, want) {
			t.Fatalf("混合决策状态 work 缺少 %q：\n%s", want, mixedWk)
		}
	}

	// C5. 仅来源决策（from_decision 非空，无挂在本需求下的决策）
	fromOnlyReq, err := st.CreateRequirement(ctx, store.Requirement{
		ProjectID: projGame, Title: "按决策拆出的子任务", Status: store.ReqReady, Priority: "P2", FromDecision: dc.Code,
	})
	if err != nil {
		t.Fatal(err)
	}
	fromOnlyWk := measureMCPGet(fromOnlyReq.Code, mcpserver.ReqViewWork, false).text
	if !strings.Contains(fromOnlyWk, "来源决策 "+dc.Code) || strings.Contains(fromOnlyWk, "已答复决策") || strings.Contains(fromOnlyWk, "待答复决策") {
		t.Fatalf("仅来源决策卡片不应误报挂在需求下的决策：\n%s", fromOnlyWk)
	}

	// === D. 复审回归 2：MCP 显式空参数（view="" / view="" + full=true / active=true + status=[]）与 CLI --view= 均报错且零请求 ===
	fileDLs.Store(0)
	commitReqs.Store(0)
	for _, args := range []map[string]any{
		{"ref": attachReq.Code, "view": ""},
		{"ref": attachReq.Code, "view": "   "},
		{"ref": attachReq.Code, "view": "", "full": true},
		{"ref": attachReq.Code, "view": "bad"},
	} {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "req_get", Arguments: args})
		if err == nil && !res.IsError {
			t.Fatalf("MCP req_get(%v) 应报错且不回退读取，got %+v", args, res)
		}
	}
	if res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta:      mcp.Meta{"kitestring/session": sessGame},
		Name:      "req_list",
		Arguments: map[string]any{"active": true, "status": []string{}},
	}); err == nil && !res.IsError {
		t.Fatalf("MCP req_list(active=true, status=[]) 应报错，got %+v", res)
	}
	if _, err := runKS("req", "get", attachReq.Code, "--view="); err == nil {
		t.Fatal("CLI ks req get --view= 应报错")
	}
	if fileDLs.Load() != 0 || commitReqs.Load() != 0 {
		t.Fatalf("显式空参数报错路径不得触发附件下载或 commits 请求：dls=%d commits=%d", fileDLs.Load(), commitReqs.Load())
	}

	t.Log(report.String())
}
