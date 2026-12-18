package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	ksrelay "github.com/NekroAI/kitestring/internal/relay"
)

// TestAgyACPCompactRealIsolated 是 R-903 的显式启用隔离验证夹具：
// 在独立空工作区和独立纸鸢测试环境（独立 KS_HOME / Hub / Daemon）下，使用受控的真实 `agy acp --stdio`
// 进程（不带 --dangerously-skip-permissions，仅使用官方接口和已有登录）探测 ACP 能力、命令列表、
// /compact 行为、检查点落盘、Hook/Stop/Usage 事件、重连、取消、忙碌插话、后台任务与 ks wait 交互语义。
//
// 默认跳过；手动显式启用运行：
//
//	KS_E2E_AGY_ACP_COMPACT=1 go test ./internal/e2e -run TestAgyACPCompactRealIsolated -v -timeout 10m
//
// 可选环境变量：
//   - KS_E2E_AGY_ACP_MODEL: 指定测试模型（默认 gemini-4-hydrogen-low 以节省额度）
//   - KS_E2E_AGY_ACP_STAGE: probe | core | concurrency | all（默认 all）
func TestAgyACPCompactRealIsolated(t *testing.T) {
	if os.Getenv("KS_E2E_AGY_ACP_COMPACT") != "1" {
		t.Skip("未设置 KS_E2E_AGY_ACP_COMPACT=1，跳过真实 agy ACP 压缩隔离验证")
	}
	if runtime.GOOS == "windows" {
		t.Skip("当前验证夹具使用 POSIX sh 探测钩子，仅在 Unix/macOS 运行")
	}

	agyBin, err := ksrelay.FindTool("agy")
	if err != nil {
		t.Fatalf("未找到 agy 命令：%v", err)
	}
	verOut, err := exec.Command(agyBin, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("读取 agy --version 失败：%v (%s)", err, strings.TrimSpace(string(verOut)))
	}
	agyVersion := strings.TrimSpace(string(verOut))
	t.Logf("[env] agy_bin=%s agy_version=%s", agyBin, agyVersion)

	// 1. 独立纸鸢测试环境（独立 KS_HOME、临时 SQLite Hub、临时 Daemon，完全隔离真实 ~/.kitestring 与生产 Hub）
	e := setup(t)
	ksHome := os.Getenv("KS_HOME")
	t.Logf("[env] isolated KS_HOME=%s hub_url=%s", ksHome, e.srv.URL)

	// 2. 独立空工作区（位于专属临时目录内，解析 symlink 避免 macOS /var vs /private/var 偏差）
	tmpRoot := t.TempDir()
	if realRoot, err := filepath.EvalSymlinks(tmpRoot); err == nil && realRoot != "" {
		tmpRoot = realRoot
	}
	ws := filepath.Join(tmpRoot, "empty-workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	hookLogPath := filepath.Join(tmpRoot, "hook-probe.jsonl")
	installWorkspaceHookProbe(t, ws)

	// 记录仅属于本次测试创建的新会话 ID，退出时仅清理这些新建测试会话
	var createdSIDs []string
	var createdMu sync.Mutex
	recordCreatedSID := func(sid string) {
		sid = strings.TrimSpace(sid)
		if sid == "" {
			return
		}
		createdMu.Lock()
		defer createdMu.Unlock()
		for _, old := range createdSIDs {
			if old == sid {
				return
			}
		}
		createdSIDs = append(createdSIDs, sid)
	}
	t.Cleanup(func() {
		createdMu.Lock()
		sids := append([]string(nil), createdSIDs...)
		createdMu.Unlock()
		if len(sids) == 0 {
			return
		}
		time.Sleep(800 * time.Millisecond)
		args := append([]string{"conversations", "clean", "--yes"}, sids...)
		out, cerr := exec.Command(agyBin, args...).CombinedOutput()
		t.Logf("[cleanup] agy %s -> err=%v out=%s", strings.Join(args, " "), cerr, oneLineRedacted(string(out), 400))
	})

	stage := strings.TrimSpace(os.Getenv("KS_E2E_AGY_ACP_STAGE"))
	if stage == "" {
		stage = "all"
	}
	wantModel := strings.TrimSpace(os.Getenv("KS_E2E_AGY_ACP_MODEL"))
	if wantModel == "" {
		wantModel = "gemini-4-hydrogen-low"
	}

	ctx := context.Background()
	startClient := func(name string, onPerm func(rawACPClientPerm) (string, bool)) *rawACPClient {
		c := startRawACP(t, rawACPOpts{
			Bin:         agyBin,
			Cwd:         ws,
			KSHome:      ksHome,
			HookLogPath: hookLogPath,
			LogFile:     filepath.Join(tmpRoot, "agy-acp-"+name+".log"),
			OnPerm:      onPerm,
		})
		t.Cleanup(func() { _ = c.Close() })
		initCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
		initRes, err := c.Call(initCtx, "initialize", map[string]any{
			"protocolVersion": 1,
			"clientInfo":      map[string]string{"name": "kitestring-r903-probe", "version": "1.0"},
		})
		cancel()
		if err != nil {
			t.Fatalf("[%s] initialize 失败：%v", name, err)
		}
		if name == "c1" || name == "probe" {
			t.Logf("[acp:%s] initialize result=%s", name, compactJSON(initRes))
		}
		return c
	}

	if stage == "probe" {
		c := startClient("probe", nil)
		sid := callSessionNew(t, ctx, c, ws, wantModel, hookLogPath, ksHome, recordCreatedSID)
		hookOffset := countLines(hookLogPath)
		t.Logf("[step] === EMPTY SESSION: bare /compact ===")
		runPromptAndLog(t, ctx, c, e, sid, "/compact", "empty_bare_compact", hookLogPath, hookOffset, ksHome, 60*time.Second)
		return
	}

	if stage == "core" || stage == "all" {
		// ====== 阶段 A：空会话对照（新建独立会话，测空会话裸 /compact 与空会话带引导词 /compact） ======
		if stage == "all" {
			t.Logf("[phase] === PHASE A: EMPTY SESSION COMPACT ===")
			cEmpty := startClient("empty", nil)
			sidEmpty := callSessionNew(t, ctx, cEmpty, ws, wantModel, hookLogPath, ksHome, recordCreatedSID)
			hookOffset := countLines(hookLogPath)
			runPromptAndLog(t, ctx, cEmpty, e, sidEmpty, "/compact", "empty_bare_compact", hookLogPath, hookOffset, ksHome, 60*time.Second)
			_ = cEmpty.Close()
		}

		// ====== 阶段 B：主测试会话（复用同一会话完成基线、普通对照、裸/带词压缩、恢复、重连） ======
		t.Logf("[phase] === PHASE B: MAIN SESSION CORE COMPACT FLOW ===")
		c1 := startClient("c1", nil)
		sid := callSessionNew(t, ctx, c1, ws, wantModel, hookLogPath, ksHome, recordCreatedSID)
		key := protocol.SessionKey(protocol.ToolAgy, sid)

		// Turn 1: 正常基线 + 暗号 + MCP 调用
		hookOffset := countLines(hookLogPath)
		t.Logf("[step] === TURN 1: BASELINE + MCP team ===")
		runPromptAndLog(t, ctx, c1, e, sid,
			"请记住暗号 R903-ALPHA。请先调用 kitestring MCP 的 team 工具确认 MCP 可用，然后只回复一行：BASELINE_OK，不要运行终端命令或写文件。",
			"turn1_baseline_mcp", hookLogPath, hookOffset, ksHome, 90*time.Second)

		// 登记非常驻身份 advisor（避免 stopGuard 强插 55m ks wait 干扰核心路径；常驻 dev + ks wait 冲突在 Phase C 专项测试），
		// 同时仍会触发压缩后的 rolePrompt + stateNote 重投。
		if err := client.New(10*time.Second).Do(ctx, "POST", "/agent/sessions/role", map[string]any{
			"session_key": key,
			"role":        "advisor",
			"name":        "r903-test-adv",
		}, nil); err != nil {
			t.Logf("[hub] set role advisor err=%v", err)
		} else {
			flushed()
			logHubSnapshot(t, e, key, "after_role_advisor")
		}

		// Turn 2: 普通文字对照（句中出现 /compact 但不在开头）
		hookOffset = countLines(hookLogPath)
		t.Logf("[step] === TURN 2: PLAIN TEXT CONTROL ===")
		runPromptAndLog(t, ctx, c1, e, sid,
			"普通文字对照，不要调用工具：简短说明 /compact 出现在句子中间时不是斜杠命令，结尾写 CONTROL_OK。",
			"turn2_plain_control", hookLogPath, hookOffset, ksHome, 60*time.Second)

		// 切到 plan 模式以验证 /compact 是否保留当前权限模式
		mCtx, mCancel := context.WithTimeout(ctx, 20*time.Second)
		smRes, smErr := c1.Call(mCtx, "session/set_mode", map[string]any{
			"sessionId": sid,
			"modeId":    "plan",
		})
		mCancel()
		time.Sleep(400 * time.Millisecond)
		t.Logf("[acp] session/set_mode(plan) err=%v result=%s", smErr, compactJSON(smRes))
		logACPEvents(t, "after_set_mode_plan", c1.DrainEvents())

		// Turn 3: 至少一轮回复后的裸 /compact
		hookOffset = countLines(hookLogPath)
		t.Logf("[step] === TURN 3: BARE /compact (after >=1 reply, in plan mode) ===")
		runPromptAndLog(t, ctx, c1, e, sid, "/compact", "turn3_bare_compact", hookLogPath, hookOffset, ksHome, 120*time.Second)

		// Turn 4: 裸 /compact 后继续发普通消息（保持 plan 模式），验证恢复、记忆、MCP、模式、usage 与 Kitestring hook 重投
		hookOffset = countLines(hookLogPath)
		t.Logf("[step] === TURN 4: POST-BARE-COMPACT FOLLOW-UP (still plan mode) ===")
		runPromptAndLog(t, ctx, c1, e, sid,
			"压缩后继续测试：1) 之前的暗号是什么？2) 调用 kitestring MCP 的 team 工具确认 MCP 是否仍可用；3) 说明你的工作目录是否仍在 empty-workspace；4) 结尾写 POST_BARE_OK，不要运行终端命令。",
			"turn4_post_bare_followup", hookLogPath, hookOffset, ksHome, 90*time.Second)

		// 切回 default 模式，测带无害引导词的 /compact
		mCtx2, mCancel2 := context.WithTimeout(ctx, 20*time.Second)
		smRes2, smErr2 := c1.Call(mCtx2, "session/set_mode", map[string]any{
			"sessionId": sid,
			"modeId":    "default",
		})
		mCancel2()
		time.Sleep(400 * time.Millisecond)
		t.Logf("[acp] session/set_mode(default) err=%v result=%s", smErr2, compactJSON(smRes2))
		logACPEvents(t, "after_set_mode_default", c1.DrainEvents())

		// Turn 5: 带无害引导词的 /compact
		hookOffset = countLines(hookLogPath)
		t.Logf("[step] === TURN 5: GUIDED /compact <instructions> ===")
		runPromptAndLog(t, ctx, c1, e, sid,
			"/compact 请在摘要中保留暗号 R903-ALPHA；不要调用工具，完成后只回复一行 GUIDED_COMPACT_OK。",
			"turn5_guided_compact", hookLogPath, hookOffset, ksHome, 120*time.Second)

		// 关闭 c1，启动 c2 测试 session/resume（先设回 plan 模式以验证 resume 是否重置为 default）
		mCtx3, mCancel3 := context.WithTimeout(ctx, 20*time.Second)
		_, _ = c1.Call(mCtx3, "session/set_mode", map[string]any{"sessionId": sid, "modeId": "plan"})
		mCancel3()
		time.Sleep(300 * time.Millisecond)
		_ = c1.DrainEvents()

		t.Logf("[step] === RECONNECT: Close c1 (was plan) -> session/resume on c2 ===")
		_ = c1.Close()
		time.Sleep(800 * time.Millisecond)

		c2 := startClient("c2", nil)
		hookOffset = countLines(hookLogPath)
		rCtx, rCancel := context.WithTimeout(ctx, 40*time.Second)
		resRes, resErr := c2.Call(rCtx, "session/resume", map[string]any{
			"sessionId":  sid,
			"cwd":        ws,
			"mcpServers": []any{},
		})
		rCancel()
		time.Sleep(2000 * time.Millisecond)
		t.Logf("[acp] session/resume err=%v result=%s", resErr, compactJSON(resRes))
		logACPEvents(t, "after_session_resume", c2.DrainEvents())
		logHookEvents(t, "after_session_resume", readHookProbe(hookLogPath, hookOffset), ksHome)

		// resume 后发一条短确认消息，验证重连后仍可收信、保留暗号且 MCP 仍可用
		if resErr == nil {
			hookOffset = countLines(hookLogPath)
			t.Logf("[step] === TURN 6: POST-RESUME FOLLOW-UP ===")
			runPromptAndLog(t, ctx, c2, e, sid,
				"重连后验证：先调用 kitestring MCP 的 team 工具，再回复一行 RESUME_OK 和暗号。",
				"turn6_post_resume", hookLogPath, hookOffset, ksHome, 90*time.Second)
		}

		// 关闭 c2，启动 c3 测试 session/load（0 模型调用，只观察握手、历史回放与命令列表）
		t.Logf("[step] === RECONNECT: Close c2 -> session/load on c3 (0 prompts) ===")
		_ = c2.Close()
		time.Sleep(800 * time.Millisecond)

		c3 := startClient("c3", nil)
		hookOffset = countLines(hookLogPath)
		lCtx, lCancel := context.WithTimeout(ctx, 40*time.Second)
		loadRes, loadErr := c3.Call(lCtx, "session/load", map[string]any{
			"sessionId":  sid,
			"cwd":        ws,
			"mcpServers": []any{},
		})
		lCancel()
		time.Sleep(2000 * time.Millisecond)
		t.Logf("[acp] session/load err=%v result=%s", loadErr, compactJSON(loadRes))
		logACPEvents(t, "after_session_load", c3.DrainEvents())
		logHookEvents(t, "after_session_load", readHookProbe(hookLogPath, hookOffset), ksHome)
		logHubTurns(t, e, key, "after_core")

		if stage == "core" {
			return
		}
		_ = c3.Close()
		time.Sleep(800 * time.Millisecond)
	}

	if stage == "concurrency" || stage == "all" {
		t.Logf("[phase] === PHASE C: EMPTY GUIDED, CANCEL, PERMISSION, BUSY STEERING, BG TASK & KS WAIT ===")
		// Test C0: 空会话带引导词 /compact（验证无历史回复时是否直接把后文当普通请求执行而不写 CHECKPOINT）
		t.Logf("[step] === CONC C0: EMPTY SESSION GUIDED /compact ===")
		cEG := startClient("empty_guided", nil)
		sidEG := callSessionNew(t, ctx, cEG, ws, wantModel, hookLogPath, ksHome, recordCreatedSID)
		hookOffset := countLines(hookLogPath)
		runPromptAndLog(t, ctx, cEG, e, sidEG,
			"/compact 不要调用工具，只回复一行 EMPTY_GUIDED_OK。",
			"conc_c0_empty_guided", hookLogPath, hookOffset, ksHome, 60*time.Second)
		_ = cEG.Close()
		time.Sleep(400 * time.Millisecond)

		// 明确白名单授权策略：默认拒绝，仅放行本验证的只读/睡眠/隔离 ks wait 命令
		allowSafePerm := func(req rawACPClientPerm) (string, bool) {
			raw := string(req.Params)
			t.Logf("[perm-request] %s", oneLineRedacted(raw, 800))
			if strings.Contains(raw, "R903_BUSY_CMD") || strings.Contains(raw, "R903_BG_CMD") || strings.Contains(raw, "ks wait") {
				return pickAllowOnceOptionFromRaw(req.Params), false
			}
			return pickDenyOptionFromRaw(req.Params), false
		}

		cc := startClient("c_conc", allowSafePerm)
		sid := callSessionNew(t, ctx, cc, ws, wantModel, hookLogPath, ksHome, recordCreatedSID)
		key := protocol.SessionKey(protocol.ToolAgy, sid)

		// Turn 1: 建立最小基线（无常驻角色，避免 stopGuard 干扰 C1/C2/C3）
		hookOffset = countLines(hookLogPath)
		runPromptAndLog(t, ctx, cc, e, sid,
			"请记住暗号 R903-BETA，只回复 CONC_BASE_OK，不要调用工具。",
			"conc_turn1_base", hookLogPath, hookOffset, ksHome, 60*time.Second)

		// Test C1: 取消 /compact（发出 /compact 后 350ms 发 session/cancel）
		t.Logf("[step] === CONC C1: CANCEL /compact ===")
		hookOffset = countLines(hookLogPath)
		type promptOut struct {
			label string
			res   json.RawMessage
			err   error
			dur   time.Duration
			done  time.Time
		}
		cancelDone := make(chan promptOut, 1)
		go func() {
			t0 := time.Now()
			pCtx, pCancel := context.WithTimeout(ctx, 60*time.Second)
			defer pCancel()
			r, err := cc.Call(pCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    []map[string]any{{"type": "text", "text": "/compact"}},
			})
			cancelDone <- promptOut{"cancel_compact", r, err, time.Since(t0), time.Now()}
		}()
		time.Sleep(350 * time.Millisecond)
		cerr := cc.Notify("session/cancel", map[string]any{"sessionId": sid})
		t.Logf("[acp] sent session/cancel err=%v", cerr)
		cRes := <-cancelDone
		time.Sleep(1000 * time.Millisecond)
		t.Logf("[acp] cancel_compact dur=%s err=%v result=%s", cRes.dur.Round(time.Millisecond), cRes.err, compactJSON(cRes.res))
		logACPEvents(t, "conc_c1_cancel_compact", cc.DrainEvents())
		logHookEvents(t, "conc_c1_cancel_compact", readHookProbe(hookLogPath, hookOffset), ksHome)
		logTranscriptSnapshot(t, "conc_c1_cancel_compact", sid)
		logHubSnapshot(t, e, key, "conc_c1_cancel_compact")

		// 取消后的恢复确认
		hookOffset = countLines(hookLogPath)
		runPromptAndLog(t, ctx, cc, e, sid,
			"取消后恢复检查：只回复 AFTER_CANCEL_OK，不要调用工具。",
			"conc_c1_after_cancel", hookLogPath, hookOffset, ksHome, 60*time.Second)

		// Test C2: 审批拦截 + 忙碌插话（Turn A 执行 4s 命令期间，并发发 Turn B = /compact，观察两路返回顺序与是否压缩）
		t.Logf("[step] === CONC C2: PERMISSION + BUSY TURN + MID-TURN /compact ===")
		hookOffset = countLines(hookLogPath)
		outCh := make(chan promptOut, 2)
		go func() {
			t0 := time.Now()
			pCtx, pCancel := context.WithTimeout(ctx, 90*time.Second)
			defer pCancel()
			r, err := cc.Call(pCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt": []map[string]any{{"type": "text", "text": "请调用 run_command（设 WaitMsBeforeAsync=10000 同步等待）执行命令：echo R903_BUSY_CMD && sleep 4 && echo R903_BUSY_DONE，命令完成后只回复 BUSY_A_OK。"}},
			})
			outCh <- promptOut{"turnA_busy", r, err, time.Since(t0), time.Now()}
		}()
		waitToolStart := time.Now().Add(15 * time.Second)
		for time.Now().Before(waitToolStart) {
			if cc.HasSeenKindSince("tool_call") {
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		time.Sleep(800 * time.Millisecond)
		t.Logf("[acp] sending concurrent Turn B (/compact) while Turn A is in-flight")
		go func() {
			t0 := time.Now()
			pCtx, pCancel := context.WithTimeout(ctx, 90*time.Second)
			defer pCancel()
			r, err := cc.Call(pCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    []map[string]any{{"type": "text", "text": "/compact"}},
			})
			outCh <- promptOut{"turnB_mid_compact", r, err, time.Since(t0), time.Now()}
		}()
		first := <-outCh
		second := <-outCh
		time.Sleep(1200 * time.Millisecond)
		t.Logf("[acp] busy_order #1: %s dur=%s err=%v result=%s", first.label, first.dur.Round(time.Millisecond), first.err, compactJSON(first.res))
		t.Logf("[acp] busy_order #2: %s dur=%s err=%v result=%s", second.label, second.dur.Round(time.Millisecond), second.err, compactJSON(second.res))
		logACPEvents(t, "conc_c2_busy_mid_compact", cc.DrainEvents())
		logHookEvents(t, "conc_c2_busy_mid_compact", readHookProbe(hookLogPath, hookOffset), ksHome)
		logTranscriptSnapshot(t, "conc_c2_busy_mid_compact", sid)
		logHubSnapshot(t, e, key, "conc_c2_busy_mid_compact")

		// Test C2b: 压缩后审批拒绝对照（验证未关闭安全确认，非白名单命令仍触发 session/request_permission 并被拒绝）
		t.Logf("[step] === CONC C2b: POST-COMPACT PERMISSION DENY CHECK ===")
		hookOffset = countLines(hookLogPath)
		runPromptAndLog(t, ctx, cc, e, sid,
			"请调用 run_command 执行命令：echo R903_DENY_TEST；若被拒绝请不要重试，只回复 PERM_DENIED_OK。",
			"conc_c2b_perm_deny", hookLogPath, hookOffset, ksHome, 60*time.Second)

		// Test C3: 短后台命令（sleep 12）+ 压缩期间后台任务延续与回调观测
		t.Logf("[step] === CONC C3: BACKGROUND COMMAND (12s) + /compact CONTINUITY ===")
		hookOffset = countLines(hookLogPath)
		bgCh := make(chan promptOut, 2)
		go func() {
			t0 := time.Now()
			pCtx, pCancel := context.WithTimeout(ctx, 60*time.Second)
			defer pCancel()
			r, err := cc.Call(pCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt": []map[string]any{{"type": "text", "text": "请调用 run_command（设 WaitMsBeforeAsync=500 放后台运行）执行：echo R903_BG_CMD && sleep 12 && echo R903_BG_FINISHED。后台启动后立刻只回复 BG_LAUNCHED 并结束本轮，不要等待。"}},
			})
			bgCh <- promptOut{"turn_bg_launch", r, err, time.Since(t0), time.Now()}
		}()
		// 等 5s 观察 session/prompt 是否在后台任务仍运行时就返回，或一直阻塞到后台任务结束
		time.Sleep(5 * time.Second)
		select {
		case res := <-bgCh:
			t.Logf("[acp] turn_bg_launch returned EARLY (while sleep 12 still running): dur=%s err=%v result=%s", res.dur.Round(time.Millisecond), res.err, compactJSON(res.res))
		default:
			t.Logf("[acp] turn_bg_launch STILL BLOCKED at 5s while bg sleep 12 is running -> sending concurrent /compact now")
		}
		// 此时 sleep 12 仍在后台运行：发送 /compact 观察后台任务是否跨 CHECKPOINT 保留并在结束后回调！
		go func() {
			t0 := time.Now()
			pCtx, pCancel := context.WithTimeout(ctx, 60*time.Second)
			defer pCancel()
			r, err := cc.Call(pCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    []map[string]any{{"type": "text", "text": "/compact"}},
			})
			bgCh <- promptOut{"turn_bg_compact", r, err, time.Since(t0), time.Now()}
		}()
		b1 := <-bgCh
		b2 := <-bgCh
		time.Sleep(1500 * time.Millisecond)
		t.Logf("[acp] bg_order #1: %s dur=%s err=%v result=%s", b1.label, b1.dur.Round(time.Millisecond), b1.err, compactJSON(b1.res))
		t.Logf("[acp] bg_order #2: %s dur=%s err=%v result=%s", b2.label, b2.dur.Round(time.Millisecond), b2.err, compactJSON(b2.res))
		logACPEvents(t, "conc_c3_bg_compact", cc.DrainEvents())
		logHookEvents(t, "conc_c3_bg_compact", readHookProbe(hookLogPath, hookOffset), ksHome)
		logTranscriptSnapshot(t, "conc_c3_bg_compact", sid)
		logHubSnapshot(t, e, key, "conc_c3_bg_compact")

		// Test C4: 常驻角色 dev + stopGuard + 后台 ks wait 冲突 & 唤醒恢复观测
		t.Logf("[step] === CONC C4: RESIDENT dev + stopGuard + ks wait + /compact + Hub wakeup ===")
		_ = client.New(10*time.Second).Do(ctx, "POST", "/agent/sessions/role", map[string]any{
			"session_key": key,
			"role":        "dev",
			"name":        "r903-conc-dev",
		}, nil)
		flushed()

		hookOffset = countLines(hookLogPath)
		c4Ch := make(chan promptOut, 2)
		go func() {
			t0 := time.Now()
			pCtx, pCancel := context.WithTimeout(ctx, 60*time.Second)
			defer pCancel()
			r, err := cc.Call(pCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    []map[string]any{{"type": "text", "text": "常驻待命测试：请只回复 READY_TO_STOP 并结束本轮（如被 Stop hook 要求挂 ks wait，请用 ks wait --timeout 25s 后台挂起）。"}},
			})
			c4Ch <- promptOut{"c4_resident_turn", r, err, time.Since(t0), time.Now()}
		}()
		// 等待孤立 Hub 进入 parked=true（最长 20s）
		parkedAt := time.Time{}
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(300 * time.Millisecond) {
			if e.session(key).Parked {
				parkedAt = time.Now()
				break
			}
		}
		logHubSnapshot(t, e, key, "conc_c4_when_parked")
		if !parkedAt.IsZero() {
			t.Logf("[conc-c4] Hub parked=true confirmed! Checking if c4_resident_turn is still blocked...")
			select {
			case res := <-c4Ch:
				t.Logf("[conc-c4] c4_resident_turn returned BEFORE wakeup: dur=%s err=%v result=%s", res.dur.Round(time.Millisecond), res.err, compactJSON(res.res))
			case <-time.After(2 * time.Second):
				t.Logf("[conc-c4] CONFIRMED: c4_resident_turn STILL BLOCKED while Hub parked=true (ks wait running)")
			}
			// 在 ks wait 挂起期间发送 /compact，然后再经隔离 Hub 唤醒 ks wait，验证两者冲突与唤醒延续！
			go func() {
				t0 := time.Now()
				pCtx, pCancel := context.WithTimeout(ctx, 60*time.Second)
				defer pCancel()
				r, err := cc.Call(pCtx, "session/prompt", map[string]any{
					"sessionId": sid,
					"prompt":    []map[string]any{{"type": "text", "text": "/compact"}},
				})
				c4Ch <- promptOut{"c4_compact_while_wait", r, err, time.Since(t0), time.Now()}
			}()
			time.Sleep(4 * time.Second)
			// 下发停下意图 + 留言唤醒 ks wait，确保唤醒后会话能自然结束本轮、不再续挂 55m ks wait
			e.call("POST", "/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{"comment": "隔离唤醒验证：收到请只回复 WAKE_AFTER_COMPACT_OK，不要再运行 ks wait。"}, nil)
			e.call("POST", "/api/sessions/"+url.PathEscape(key)+"/stop", nil, nil)
		} else {
			t.Logf("[conc-c4] Hub did not enter parked=true within 20s; skipping wakeup")
			c4Ch <- promptOut{"c4_compact_skipped", nil, errors.New("not parked"), 0, time.Now()}
		}
		r1 := <-c4Ch
		r2 := <-c4Ch
		time.Sleep(1500 * time.Millisecond)
		t.Logf("[acp] c4_order #1: %s dur=%s err=%v result=%s", r1.label, r1.dur.Round(time.Millisecond), r1.err, compactJSON(r1.res))
		t.Logf("[acp] c4_order #2: %s dur=%s err=%v result=%s", r2.label, r2.dur.Round(time.Millisecond), r2.err, compactJSON(r2.res))
		logACPEvents(t, "conc_c4_ks_wait", cc.DrainEvents())
		logHookEvents(t, "conc_c4_ks_wait", readHookProbe(hookLogPath, hookOffset), ksHome)
		logTranscriptSnapshot(t, "conc_c4_ks_wait", sid)
		logHubSnapshot(t, e, key, "conc_c4_final")
		logHubTurns(t, e, key, "conc_final")
	}
}

func callSessionNew(t *testing.T, ctx context.Context, c *rawACPClient, ws, wantModel, hookLogPath, ksHome string, recordSID func(string)) string {
	t.Helper()
	hookOffset := countLines(hookLogPath)
	newCtx, newCancel := context.WithTimeout(ctx, 40*time.Second)
	newRes, err := c.Call(newCtx, "session/new", map[string]any{
		"cwd":        ws,
		"mcpServers": []any{},
	})
	newCancel()
	if err != nil {
		t.Fatalf("session/new 失败：%v", err)
	}
	t.Logf("[acp] session/new result=%s", compactJSON(newRes))

	var newOut struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(newRes, &newOut); err != nil || strings.TrimSpace(newOut.SessionID) == "" {
		t.Fatalf("session/new 未返回有效 sessionId：%s", string(newRes))
	}
	sid := strings.TrimSpace(newOut.SessionID)
	recordSID(sid)

	time.Sleep(2000 * time.Millisecond)
	logACPEvents(t, "after_session_new", c.DrainEvents())
	logHookEvents(t, "after_session_new", readHookProbe(hookLogPath, hookOffset), ksHome)

	if wantModel != "" {
		mCtx, mCancel := context.WithTimeout(ctx, 20*time.Second)
		mRes, merr := c.Call(mCtx, "session/set_model", map[string]any{
			"sessionId": sid,
			"modelId":   wantModel,
		})
		mCancel()
		t.Logf("[acp] session/set_model(%s) err=%v result=%s", wantModel, merr, compactJSON(mRes))
		time.Sleep(400 * time.Millisecond)
		logACPEvents(t, "after_set_model", c.DrainEvents())
	}
	return sid
}

func runPromptAndLog(t *testing.T, ctx context.Context, c *rawACPClient, e *env, sid, text, label, hookLogPath string, hookOffset int, ksHome string, timeout time.Duration) (json.RawMessage, error) {
	t.Helper()
	t0 := time.Now()
	pCtx, pCancel := context.WithTimeout(ctx, timeout)
	res, err := c.Call(pCtx, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": text}},
	})
	pCancel()
	dur := time.Since(t0)
	time.Sleep(1000 * time.Millisecond)
	t.Logf("[acp:%s] dur=%s err=%v result=%s", label, dur.Round(time.Millisecond), err, compactJSON(res))
	logACPEvents(t, label, c.DrainEvents())
	logHookEvents(t, label, readHookProbe(hookLogPath, hookOffset), ksHome)
	logTranscriptSnapshot(t, label, sid)
	logHubSnapshot(t, e, protocol.SessionKey(protocol.ToolAgy, sid), label)
	return res, err
}

type rawACPOpts struct {
	Bin         string
	Cwd         string
	KSHome      string
	HookLogPath string
	LogFile     string
	OnPerm      func(rawACPClientPerm) (optionID string, cancelled bool)
}

type rawACPClientPerm struct {
	RPCID  json.RawMessage
	Params json.RawMessage
}

type rawACPEvent struct {
	At      string `json:"at"`
	Dir     string `json:"dir"` // "recv_notif" | "recv_req" | "stderr"
	Method  string `json:"method,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Payload string `json:"payload"`
}

type rawACPClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	onPerm func(rawACPClientPerm) (string, bool)

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  atomic.Int64
	pending map[int64]chan rawRPCResp
	events  []rawACPEvent
	closed  bool
	done    chan struct{}
	exitErr error
}

type rawRPCResp struct {
	Result json.RawMessage
	Err    *rawRPCError
}

type rawRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rawRPCError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Data) > 0 {
		return fmt.Sprintf("ACP RPC error %d: %s (data=%s)", e.Code, e.Message, compactJSON(e.Data))
	}
	return fmt.Sprintf("ACP RPC error %d: %s", e.Code, e.Message)
}

func startRawACP(t *testing.T, opts rawACPOpts) *rawACPClient {
	t.Helper()
	args := []string{"acp", "--stdio"}
	if opts.LogFile != "" {
		args = append(args, "--log-file", opts.LogFile)
	}
	cmd := exec.Command(opts.Bin, args...)
	cmd.Dir = opts.Cwd
	env := ksrelay.SanitizeChildEnv(os.Environ())
	env = setEnvKV(env, "KS_HOME", opts.KSHome)
	env = setEnvKV(env, "KITESTRING_HOME", opts.KSHome)
	env = setEnvKV(env, "KS_MANAGED_BY_DAEMON", "1")
	if opts.HookLogPath != "" {
		env = setEnvKV(env, "R903_HOOK_LOG", opts.HookLogPath)
	}
	cmd.Env = env

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe 失败：%v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		t.Fatalf("stdout pipe 失败：%v", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		t.Fatalf("stderr pipe 失败：%v", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		t.Fatalf("启动 agy acp 失败：%v", err)
	}

	c := &rawACPClient{
		cmd:     cmd,
		stdin:   stdin,
		stdout:  stdout,
		onPerm:  opts.OnPerm,
		pending: make(map[int64]chan rawRPCResp),
		done:    make(chan struct{}),
	}
	go c.readStderr(stderr)
	go c.readLoop()
	return c
}

func (c *rawACPClient) HasSeenKindSince(kind string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ev := range c.events {
		if ev.Kind == kind {
			return true
		}
	}
	return false
}

func (c *rawACPClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rawRPCResp, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("ACP closed")
	}
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, fmt.Errorf("agy acp exited: %v", c.exitErr)
		}
		if resp.Err != nil {
			return nil, resp.Err
		}
		return resp.Result, nil
	case <-c.done:
		return nil, fmt.Errorf("agy acp exited: %v", c.exitErr)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *rawACPClient) Notify(method string, params any) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func (c *rawACPClient) DrainEvents() []rawACPEvent {
	c.mu.Lock()
	out := c.events
	c.events = nil
	c.mu.Unlock()
	return out
}

func (c *rawACPClient) Close() error {
	c.mu.Lock()
	already := c.closed
	c.closed = true
	c.mu.Unlock()
	if !already {
		_ = c.stdin.Close()
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Signal(syscall.SIGTERM)
		}
	}
	select {
	case <-c.done:
		return nil
	case <-time.After(3 * time.Second):
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		<-c.done
		return nil
	}
}

func (c *rawACPClient) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(b)
	return err
}

func (c *rawACPClient) recordEvent(ev rawACPEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
}

func (c *rawACPClient) readStderr(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 256*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" {
			c.recordEvent(rawACPEvent{
				At:      time.Now().UTC().Format(time.RFC3339Nano),
				Dir:     "stderr",
				Payload: line,
			})
		}
	}
}

func (c *rawACPClient) readLoop() {
	defer func() {
		werr := c.cmd.Wait()
		c.mu.Lock()
		c.closed = true
		c.exitErr = werr
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.done)
	}()

	br := bufio.NewReaderSize(c.stdout, 256*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && trimmed[0] == '{' {
				c.dispatchLine(trimmed)
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *rawACPClient) dispatchLine(raw []byte) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *rawRPCError    `json:"error"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// 1. Server -> Client Request
	if msg.Method != "" && len(msg.ID) > 0 && string(msg.ID) != "null" {
		c.recordEvent(rawACPEvent{
			At:      now,
			Dir:     "recv_req",
			Method:  msg.Method,
			Payload: string(msg.Params),
		})
		if msg.Method == "session/request_permission" {
			c.mu.Lock()
			fn := c.onPerm
			c.mu.Unlock()
			go func() {
				optID, cancelled := "deny", false
				if fn != nil {
					optID, cancelled = fn(rawACPClientPerm{
						RPCID:  append(json.RawMessage(nil), msg.ID...),
						Params: append(json.RawMessage(nil), msg.Params...),
					})
				} else {
					optID = pickDenyOptionFromRaw(msg.Params)
				}
				outcome := map[string]any{"outcome": "selected", "optionId": optID}
				if cancelled {
					outcome = map[string]any{"outcome": "cancelled"}
				}
				_ = c.writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"outcome": outcome},
				})
			}()
			return
		}
		_ = c.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": -32601, "message": "method not handled: " + msg.Method},
		})
		return
	}

	// 2. Server -> Client Notification
	if msg.Method != "" {
		kind := ""
		if msg.Method == "session/update" {
			var u struct {
				Update struct {
					SessionUpdate string `json:"sessionUpdate"`
				} `json:"update"`
			}
			if json.Unmarshal(msg.Params, &u) == nil {
				kind = u.Update.SessionUpdate
			}
		}
		c.recordEvent(rawACPEvent{
			At:      now,
			Dir:     "recv_notif",
			Method:  msg.Method,
			Kind:    kind,
			Payload: string(msg.Params),
		})
		return
	}

	// 3. Response
	if len(msg.ID) > 0 {
		var id int64
		if json.Unmarshal(msg.ID, &id) == nil {
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- rawRPCResp{Result: msg.Result, Err: msg.Error}
			}
		}
	}
}

func pickAllowOnceOptionFromRaw(params json.RawMessage) string {
	var p struct {
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(params, &p) == nil {
		for _, o := range p.Options {
			if o.Kind == "allow_once" {
				return o.OptionID
			}
		}
		for _, o := range p.Options {
			if strings.HasPrefix(o.Kind, "allow") || o.OptionID == "allow" {
				return o.OptionID
			}
		}
	}
	return "allow"
}

func pickDenyOptionFromRaw(params json.RawMessage) string {
	var p struct {
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(params, &p) == nil {
		for _, o := range p.Options {
			if strings.HasPrefix(o.Kind, "reject") || o.OptionID == "deny" {
				return o.OptionID
			}
		}
	}
	return "deny"
}

func setEnvKV(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, prefix+val)
}

func installWorkspaceHookProbe(t *testing.T, ws string) {
	t.Helper()
	agentsDir := filepath.Join(ws, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(agentsDir, "probe-hook.sh")
	script := `#!/bin/sh
EVENT="$1"
LOG="${R903_HOOK_LOG:-}"
if [ -n "$LOG" ]; then
  BODY=$(cat)
  TS=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
  printf '{"ts":"%s","event":"%s","ks_home":"%s","payload":%s}\n' "$TS" "$EVENT" "${KS_HOME:-}" "${BODY:-null}" >> "$LOG"
else
  cat >/dev/null
fi
printf '{}\n'
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	hooks := map[string]any{
		"r903-probe": map[string]any{
			"SessionStart":   []any{map[string]any{"type": "command", "command": scriptPath + " SessionStart", "timeout": 5}},
			"PreInvocation":  []any{map[string]any{"type": "command", "command": scriptPath + " PreInvocation", "timeout": 5}},
			"PostInvocation": []any{map[string]any{"type": "command", "command": scriptPath + " PostInvocation", "timeout": 5}},
			"Stop":           []any{map[string]any{"type": "command", "command": scriptPath + " Stop", "timeout": 5}},
			"PreToolUse": []any{map[string]any{
				"matcher": "*",
				"hooks":   []any{map[string]any{"type": "command", "command": scriptPath + " PreToolUse", "timeout": 5}},
			}},
			"PostToolUse": []any{map[string]any{
				"matcher": "*",
				"hooks":   []any{map[string]any{"type": "command", "command": scriptPath + " PostToolUse", "timeout": 5}},
			}},
		},
	}
	b, _ := json.MarshalIndent(hooks, "", "  ")
	if err := os.WriteFile(filepath.Join(agentsDir, "hooks.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func countLines(path string) int {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return 0
	}
	return bytes.Count(b, []byte("\n"))
}

func readHookProbe(path string, fromLine int) []string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if fromLine >= len(lines) {
		return nil
	}
	return lines[fromLine:]
}

func logACPEvents(t *testing.T, label string, evs []rawACPEvent) {
	t.Helper()
	t.Logf("[acp-events:%s] count=%d", label, len(evs))
	var msgBuf strings.Builder
	var thoughtBuf strings.Builder
	flushText := func() {
		if thoughtBuf.Len() > 0 {
			t.Logf("  [thought] %s", oneLineRedacted(thoughtBuf.String(), 300))
			thoughtBuf.Reset()
		}
		if msgBuf.Len() > 0 {
			t.Logf("  [message] %s", oneLineRedacted(msgBuf.String(), 600))
			msgBuf.Reset()
		}
	}
	for _, ev := range evs {
		if ev.Dir == "recv_notif" && ev.Kind == "agent_message_chunk" {
			var p struct {
				Update struct {
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			}
			if json.Unmarshal([]byte(ev.Payload), &p) == nil {
				msgBuf.WriteString(p.Update.Content.Text)
				continue
			}
		}
		if ev.Dir == "recv_notif" && ev.Kind == "agent_thought_chunk" {
			var p struct {
				Update struct {
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			}
			if json.Unmarshal([]byte(ev.Payload), &p) == nil {
				thoughtBuf.WriteString(p.Update.Content.Text)
				continue
			}
		}
		if ev.Dir == "recv_notif" && ev.Kind == "available_commands_update" {
			flushText()
			var p struct {
				Update struct {
					AvailableCommands []struct {
						Name        string          `json:"name"`
						Description string          `json:"description"`
						Input       json.RawMessage `json:"input,omitempty"`
					} `json:"availableCommands"`
				} `json:"update"`
			}
			if json.Unmarshal([]byte(ev.Payload), &p) == nil {
				var names []string
				var compactEntry string
				for _, cmd := range p.Update.AvailableCommands {
					names = append(names, cmd.Name)
					if cmd.Name == "compact" {
						cb, _ := json.Marshal(cmd)
						compactEntry = string(cb)
					}
				}
				t.Logf("  [available_commands_update] count=%d names=%v compact=%s", len(names), names, compactEntry)
				continue
			}
		}
		flushText()
		t.Logf("  [%s] method=%s kind=%s payload=%s", ev.Dir, ev.Method, ev.Kind, oneLineRedacted(ev.Payload, 1200))
	}
	flushText()
}

func logHookEvents(t *testing.T, label string, lines []string, expectedKSHome string) {
	t.Helper()
	t.Logf("[hooks:%s] count=%d", label, len(lines))
	for _, l := range lines {
		var row struct {
			TS      string         `json:"ts"`
			Event   string         `json:"event"`
			KSHome  string         `json:"ks_home"`
			Payload map[string]any `json:"payload"`
		}
		if json.Unmarshal([]byte(l), &row) != nil {
			t.Logf("  raw=%s", oneLineRedacted(l, 500))
			continue
		}
		isolated := row.KSHome == expectedKSHome
		summary := map[string]any{}
		for _, k := range []string{"hookEventName", "conversationId", "modelName", "invocationNum", "initialNumSteps", "lastUserInput", "executionNum", "terminationReason", "fullyIdle", "continuationActive", "error"} {
			if v, ok := row.Payload[k]; ok {
				summary[k] = v
			}
		}
		if tc, ok := row.Payload["toolCall"]; ok {
			summary["toolCall"] = tc
		}
		sb, _ := json.Marshal(summary)
		t.Logf("  event=%s ks_home_isolated=%v summary=%s", row.Event, isolated, string(sb))
		if !isolated {
			t.Errorf("HOOK 未隔离到测试 KS_HOME！got=%q want=%q", row.KSHome, expectedKSHome)
		}
	}
}

func logTranscriptSnapshot(t *testing.T, label, sid string) {
	t.Helper()
	home, _ := os.UserHomeDir()
	for _, fname := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		p := filepath.Join(home, ".gemini", "antigravity-cli", "brain", sid, ".system_generated", "logs", fname)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Logf("[transcript:%s] %s not found (%v)", label, fname, err)
			continue
		}
		rawLines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
		checkpoints := 0
		for _, line := range rawLines {
			var s struct {
				Source string `json:"source"`
				Type   string `json:"type"`
			}
			if json.Unmarshal(line, &s) == nil && s.Type == "CHECKPOINT" {
				checkpoints++
			}
		}
		t.Logf("[transcript:%s] %s lines=%d checkpoints=%d", label, fname, len(rawLines), checkpoints)
		if fname != "transcript.jsonl" {
			continue
		}
		for _, line := range rawLines {
			var s struct {
				StepIndex        int    `json:"step_index"`
				Source           string `json:"source"`
				Type             string `json:"type"`
				CreatedAt        string `json:"created_at"`
				Model            string `json:"model"`
				InputTokens      int    `json:"input_tokens"`
				CacheReadTokens  int    `json:"cache_read_tokens"`
				CacheWriteTokens int    `json:"cache_write_tokens"`
				OutputTokens     int    `json:"output_tokens"`
				Content          string `json:"content"`
			}
			if json.Unmarshal(line, &s) != nil {
				continue
			}
			maxLen := 180
			if s.Type == "CHECKPOINT" || s.Source == "SYSTEM_SDK" {
				maxLen = 280
			}
			t.Logf("  step=%d src=%s type=%s model=%s in=%d cr=%d cw=%d out=%d content=%q",
				s.StepIndex, s.Source, s.Type, s.Model, s.InputTokens, s.CacheReadTokens, s.CacheWriteTokens, s.OutputTokens, oneLineRedacted(s.Content, maxLen))
		}
	}
}

func logHubSnapshot(t *testing.T, e *env, key, label string) {
	t.Helper()
	flushed()
	s := e.session(key)
	t.Logf("[hub:%s] key=%s state=%s turns=%d compactions=%d role=%q perm=%q parked=%v tasks=%d model=%q ctx=%d/%d last_prompt=%q",
		label, s.Key, s.State, s.Turns, s.Compactions, s.Role, s.PermMode, s.Parked, len(s.Tasks), s.Model, s.ContextTokens, s.ContextMax, oneLineRedacted(s.LastPrompt, 100))
}

func logHubTurns(t *testing.T, e *env, key, label string) {
	t.Helper()
	var out json.RawMessage
	e.call("GET", "/api/sessions/"+url.PathEscape(key)+"/turns", nil, &out)
	t.Logf("[hub-turns:%s] %s", label, oneLineRedacted(compactJSON(out), 2500))
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) == nil {
		return buf.String()
	}
	return strings.TrimSpace(string(raw))
}

func oneLineRedacted(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		s = strings.ReplaceAll(s, home, "<HOME>")
	}
	r := []rune(s)
	if maxRunes > 0 && len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return s
}
