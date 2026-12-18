package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	ksrelay "github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func stripOuterSessionEnv(in []string) []string {
	drop := func(k string) bool {
		return strings.HasPrefix(k, "ANTIGRAVITY_") ||
			strings.HasPrefix(k, "CLAUDE_") ||
			k == "CLAUDECODE" ||
			strings.HasPrefix(k, "CODEX_") ||
			strings.HasPrefix(k, "DSH_") ||
			k == "KS_HOME" ||
			k == "KITESTRING_HOME"
	}
	out := make([]string, 0, len(in))
	for _, kv := range in {
		k, _, _ := strings.Cut(kv, "=")
		if drop(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// TestAgyACPManagedCompactPhase1Isolated 是 R-904 第一期的显式启用端到端隔离联测：
// 在独立 KS_HOME、临时 SQLite Hub、临时 Daemon、独立临时工作区和本分支编译的 ks 二进制下，
// 通过真实托管 `agy 1.6.0 acp --stdio`（只读 plan 模式、不带 --dangerously-skip-permissions、默认 gemini-4-hydrogen-low 省额度）
// 完整验证：
//  1. 设备默认关闭按申请压缩（即使 AutoEnabled 默认开）→ 返回 manual_only，不落库；
//  2. 设备显式开启 agy auto_compact=on → 通过本分支 `ks session compact` 申请压缩，daemon 核验空闲后
//     在原 ACP 进程独立发送裸 `/compact`，并在同会话 transcript.jsonl 确认新增 SYSTEM/CHECKPOINT/DONE 且 step_index 递增；
//  3. confirmed 与 recovered 分别确认，compactions==1，/turns 含 ItemCompact 且无假 `/compact` 轮次、不重复抓取上轮回复；
//  4. 压缩后不强制挂 ks wait，原会话原身份（dev）自动收到下一条网页消息并正确回忆压前锚点；
//  5. 项目开启 disable_auto_compact=true 单向收紧 → 再次申请退回 manual_only；
//  6. 退出时仅清理本次测试创建的临时 agy 会话与临时目录，不触碰真实 ~/.kitestring 与任何在用会话。
//
// 默认跳过；显式运行：
//
//	KS_E2E_AGY_ACP_COMPACT_R904=1 nice -n 10 go test -p 4 ./internal/e2e -run TestAgyACPManagedCompactPhase1Isolated -v -timeout 5m
func TestAgyACPManagedCompactPhase1Isolated(t *testing.T) {
	if os.Getenv("KS_E2E_AGY_ACP_COMPACT_R904") != "1" {
		t.Skip("未设置 KS_E2E_AGY_ACP_COMPACT_R904=1，跳过 R-904 真实 agy ACP 端到端隔离联测")
	}
	if runtime.GOOS == "windows" {
		t.Skip("当前隔离联测仅在 Unix/macOS 运行")
	}

	agyBin, err := ksrelay.FindTool("agy")
	if err != nil {
		t.Fatalf("未找到 agy 命令：%v", err)
	}
	verOut, err := exec.Command(agyBin, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("读取 agy --version 失败：%v (%s)", err, strings.TrimSpace(string(verOut)))
	}
	agyVer := strings.TrimSpace(string(verOut))
	t.Logf("[r904-e2e] agy_bin=%s agy_version=%s", agyBin, agyVer)

	// 编译当前 worktree 的 ks 到临时目录并置入子进程 PATH，确保 hook/CLI 全程走本分支代码
	tmpRoot := t.TempDir()
	if realRoot, err := filepath.EvalSymlinks(tmpRoot); err == nil && realRoot != "" {
		tmpRoot = realRoot
	}
	binDir := filepath.Join(tmpRoot, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ksBin := filepath.Join(binDir, "ks")
	if out, err := exec.Command("go", "build", "-o", ksBin, "../../cmd/ks").CombinedOutput(); err != nil {
		t.Fatalf("编译临时 ks 失败：%v\n%s", err, string(out))
	}

	ws := filepath.Join(tmpRoot, "workspace")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("# R-904 Isolated Test Workspace\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 启动完全隔离的 Hub + Daemon（独立 KS_HOME、临时 SQLite）
	e := setup(t)
	ksHome := os.Getenv("KS_HOME")
	t.Logf("[r904-e2e] isolated KS_HOME=%s hub=%s", ksHome, e.srv.URL)

	var devsResp struct {
		Devices []store.Device `json:"devices"`
	}
	e.call("GET", "/api/devices", nil, &devsResp)
	if len(devsResp.Devices) == 0 {
		t.Fatal("未找到测试设备")
	}
	devID := devsResp.Devices[0].ID

	if err := e.store.SetDeviceToolsInfo(context.Background(), devID, []protocol.DeviceToolInfo{
		{Tool: protocol.ToolAgy, Installed: true, Version: agyVer, MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: time.Now().UTC()},
	}); err != nil {
		t.Fatal(err)
	}

	wantModel := strings.TrimSpace(os.Getenv("KS_E2E_AGY_ACP_MODEL"))
	if wantModel == "" {
		wantModel = "gemini-4-hydrogen-low"
	}

	var createdMu sync.Mutex
	var createdSIDs []string
	recordSID := func(sid string) {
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
		e.cancel()
		time.Sleep(800 * time.Millisecond)
		createdMu.Lock()
		sids := append([]string(nil), createdSIDs...)
		createdMu.Unlock()
		if len(sids) == 0 {
			return
		}
		args := append([]string{"conversations", "clean", "--yes"}, sids...)
		out, cerr := exec.Command(agyBin, args...).CombinedOutput()
		t.Logf("[r904-e2e][cleanup] agy %s -> err=%v out=%s", strings.Join(args, " "), cerr, oneLineRedacted(string(out), 300))
	})

	// 解除 e2e 默认拦截，使用真实 agy acp --stdio（只读 plan 模式，绝不带 --dangerously-skip-permissions，环境完全隔离）
	e.daemon.SetStartSessionHandler(nil)
	e.daemon.SetACPStarter(func(ctx context.Context, opts ksrelay.StartACPOpts) (*ksrelay.ACPClient, error) {
		opts.Bin = agyBin
		opts.ReadOnly = true
		opts.Mode = protocol.SessionModePlan
		opts.CmdFactory = func(c context.Context, cwd string) (*exec.Cmd, error) {
			cmd := exec.CommandContext(c, agyBin, "acp", "--stdio")
			cmd.Dir = cwd
			env := stripOuterSessionEnv(os.Environ())
			env = setEnvKV(env, "KS_HOME", ksHome)
			env = setEnvKV(env, "KITESTRING_HOME", ksHome)
			env = setEnvKV(env, "PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			cmd.Env = env
			return cmd, nil
		}
		cli, serr := ksrelay.StartACP(ctx, opts)
		if serr == nil && cli != nil {
			recordSID(cli.SessionID())
		}
		return cli, serr
	})

	// Step 1: 通过标准 Web 接口发起真实托管 agy ACP 会话（第 1 轮含唯一锚点代号）
	const anchor = "R904-ANCHOR-7741"
	var startResp struct {
		Status     string `json:"status"`
		SessionKey string `json:"session_key"`
		Online     bool   `json:"online"`
		Message    string `json:"message"`
	}
	e.call("POST", "/api/sessions/start", map[string]any{
		"device":      devID,
		"tool":        "agy",
		"cwd":         ws,
		"role":        "dev",
		"mode":        "plan",
		"model":       wantModel,
		"wait":        true,
		"timeout_sec": 45,
		"task":        fmt.Sprintf("只读测试，请不要调用任何工具或命令。记住锚点代号 %s，并仅回复：ACK %s", anchor, anchor),
	}, &startResp)
	if startResp.SessionKey == "" {
		t.Fatalf("启动托管 agy ACP 会话失败：%+v", startResp)
	}
	key := startResp.SessionKey
	_, sid, _ := strings.Cut(key, ":")
	recordSID(sid)
	t.Logf("[r904-e2e] started managed agy session=%s model=%s", key, wantModel)

	// 等待 Turn 1 结束（state=idle）并核对首轮回复与身份
	var sessDetail struct {
		Session store.Session `json:"session"`
	}
	lastReplyOf := func() string {
		lr, err := e.store.GetLastReply(context.Background(), key)
		if err != nil || lr == nil {
			return ""
		}
		return lr.Text
	}
	waitT1 := time.Now().Add(90 * time.Second)
	for time.Now().Before(waitT1) {
		e.call("GET", "/api/sessions/"+key, nil, &sessDetail)
		if (sessDetail.Session.State == store.StateIdle || sessDetail.Session.State == store.StateWaitReply) &&
			sessDetail.Session.Turns >= 1 &&
			strings.Contains(lastReplyOf(), anchor) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !strings.Contains(lastReplyOf(), anchor) {
		t.Fatalf("等待 Turn 1 锚点回复超时：state=%s turns=%d last_reply=%q", sessDetail.Session.State, sessDetail.Session.Turns, lastReplyOf())
	}
	if sessDetail.Session.Role != roles.Dev {
		if _, err := e.store.SetRole(context.Background(), key, roles.Dev); err != nil {
			t.Fatal(err)
		}
		e.call("GET", "/api/sessions/"+key, nil, &sessDetail)
	}
	t.Logf("[r904-e2e] Turn 1 completed: state=%s turns=%d role=%s project=%s reply=%q",
		sessDetail.Session.State, sessDetail.Session.Turns, sessDetail.Session.Role, sessDetail.Session.ProjectID, oneLineRedacted(lastReplyOf(), 120))

	type compactResp struct {
		Accepted            bool   `json:"accepted"`
		Deduplicated        bool   `json:"deduplicated"`
		SupportsAutoCompact bool   `json:"supports_auto_compact"`
		RequestID           string `json:"request_id"`
		Status              string `json:"status"`
		ManualSuggestion    string `json:"manual_suggestion"`
		Reason              string `json:"reason"`
		Message             string `json:"message"`
	}
	callCompact := func(body map[string]any) compactResp {
		t.Helper()
		var out compactResp
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/sessions/compact", body, &out); err != nil {
			t.Fatalf("POST /agent/sessions/compact 失败：%v", err)
		}
		return out
	}

	// Step 2: 设备未开启按申请压缩（默认关闭，独立于 AutoEnabled）→ 必须降级 manual_only 且不落库
	unauth := callCompact(map[string]any{"session_key": key})
	t.Logf("[r904-e2e] unauthorized default-off response: %+v", unauth)
	if unauth.Accepted || unauth.SupportsAutoCompact || unauth.Status != "manual_only" || unauth.ManualSuggestion != "/compact" {
		t.Fatalf("默认关闭时必须退回 manual_only，实际：%+v", unauth)
	}
	if _, err := e.store.ActiveCompactRequest(context.Background(), key); err != store.ErrNotFound {
		t.Fatalf("未授权时不得持久化压缩请求，err=%v", err)
	}

	// Step 3: 设备所有者显式开启 agy auto_compact=on，并验证 supports_auto_compact 变为 true
	e.call("PATCH", "/api/devices/"+devID+"/tool-settings", map[string]any{
		"tool":         "agy",
		"auto_compact": "on",
	}, nil)
	e.waitFor("会话 supports_auto_compact=true", func() bool {
		e.call("GET", "/api/sessions/"+key, nil, &sessDetail)
		return sessDetail.Session.SupportsAutoCompact
	})
	t.Logf("[r904-e2e] opt-in enabled: supports_auto_compact=%v", sessDetail.Session.SupportsAutoCompact)

	// Step 4: 通过本分支编译的 `ks session compact` 发起结构化压缩申请，验证完整受控压缩与两阶段核验
	cliCmd := exec.Command(ksBin, "session", "compact",
		"--session", key,
		"--focus", fmt.Sprintf("已完成 R-904 阶段一基线，锚点代号为 %s", anchor),
		"--keep-file", "README.md",
		"--next-step", "等待下一条消息验证压后收信",
		"--json",
	)
	cliCmd.Dir = ws
	cliEnv := stripOuterSessionEnv(os.Environ())
	cliEnv = setEnvKV(cliEnv, "KS_HOME", ksHome)
	cliEnv = setEnvKV(cliEnv, "KITESTRING_HOME", ksHome)
	cliOut, cliErr := cliCmd.CombinedOutput()
	if cliErr != nil {
		t.Fatalf("ks session compact 失败：%v\n%s", cliErr, string(cliOut))
	}
	var applyOut compactResp
	if err := json.Unmarshal(cliOut, &applyOut); err != nil {
		t.Fatalf("解析 ks session compact JSON 失败：%v\n%s", err, string(cliOut))
	}
	t.Logf("[r904-e2e] ks session compact applied: %+v", applyOut)
	if !applyOut.Accepted || applyOut.RequestID == "" {
		t.Fatalf("压缩申请应受理并返回 request_id：%+v", applyOut)
	}

	// 等待压缩依次完成 confirmed（检查点步号递增）和 recovered（恢复收信确认）
	var finalReq store.CompactRequest
	waitCompact := time.Now().Add(2 * time.Minute)
	for time.Now().Before(waitCompact) {
		r, err := e.store.GetCompactRequest(context.Background(), applyOut.RequestID)
		if err == nil {
			finalReq = r
			if r.Status == protocol.CompactRecovered || r.Status == protocol.CompactFailed || r.Status == protocol.CompactUnknown || r.Status == protocol.CompactCancelled {
				break
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	t.Logf("[r904-e2e] compact request final state: id=%s status=%s base_cp=%d base_max=%d confirmed_cp=%d confirmed_at=%v recovered_at=%v reason=%q",
		finalReq.RequestID, finalReq.Status, finalReq.BaseCheckpointStep, finalReq.BaseMaxStep, finalReq.ConfirmedCheckpointStep,
		finalReq.ConfirmedAt != nil, finalReq.RecoveredAt != nil, finalReq.Reason)
	if finalReq.Status != protocol.CompactRecovered {
		t.Fatalf("压缩未到达 recovered：%+v", finalReq)
	}
	if finalReq.ConfirmedAt == nil || finalReq.RecoveredAt == nil {
		t.Fatalf("confirmed_at 与 recovered_at 必须分别落库：%+v", finalReq)
	}
	if finalReq.ConfirmedCheckpointStep <= finalReq.BaseCheckpointStep || finalReq.ConfirmedCheckpointStep <= finalReq.BaseMaxStep {
		t.Fatalf("确认的检查点步号必须严格递增：base_cp=%d base_max=%d confirmed=%d",
			finalReq.BaseCheckpointStep, finalReq.BaseMaxStep, finalReq.ConfirmedCheckpointStep)
	}

	// 核对会话 compactions 计数与 /turns 时间线：
	// - compactions == 1；
	// - /turns 含 kind=compact；
	// - /turns 中不含假 `/compact` 用户输入轮次，且未把 Turn 1 的回复重复抓进裸压缩！
	e.waitFor("compactions == 1", func() bool {
		e.call("GET", "/api/sessions/"+key, nil, &sessDetail)
		return sessDetail.Session.Compactions == 1
	})
	var turnsResp struct {
		Turns []struct {
			ID     string `json:"id"`
			Prompt string `json:"prompt"`
			Reply  string `json:"reply"`
			Items  []struct {
				Kind string `json:"kind"`
			} `json:"items"`
			After []struct {
				Kind string `json:"kind"`
			} `json:"after"`
		} `json:"turns"`
	}
	e.call("GET", "/api/sessions/"+key+"/turns", nil, &turnsResp)
	foundCompactItem := false
	replyCountWithAnchor := 0
	for _, tr := range turnsResp.Turns {
		if strings.TrimSpace(tr.Prompt) == "/compact" {
			t.Fatalf("/turns 不得把受控裸 /compact 渲染成普通用户轮次：%+v", tr)
		}
		if strings.Contains(tr.Reply, anchor) {
			replyCountWithAnchor++
		}
		for _, it := range append(tr.Items, tr.After...) {
			if it.Kind == "compact" {
				foundCompactItem = true
			}
		}
	}
	if !foundCompactItem {
		t.Fatalf("/turns 缺少 compact 时间线节点：%+v", turnsResp.Turns)
	}
	if replyCountWithAnchor > 1 {
		t.Fatalf("裸 /compact 不得重复抓取上一轮回复：anchor 在回复中出现 %d 次", replyCountWithAnchor)
	}
	t.Logf("[r904-e2e] timeline verified: turns=%d compactions=%d compact_item=true anchor_reply_count=%d",
		len(turnsResp.Turns), sessDetail.Session.Compactions, replyCountWithAnchor)

	// Step 5: 压后不挂 ks wait，通过标准网页发消息验证原会话原身份（dev）直接收到下一条新消息并正常回复
	var replyOut struct {
		ID       string `json:"id"`
		Code     string `json:"code"`
		Delivery struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"delivery"`
	}
	e.call("POST", "/api/sessions/"+key+"/reply", map[string]any{
		"comment": "请不要调用工具，直接回复：POST-COMPACT OK 以及你记住的锚点代号。",
	}, &replyOut)
	t.Logf("[r904-e2e] post-compact web reply sent: code=%s delivery=%+v", replyOut.Code, replyOut.Delivery)

	waitT2 := time.Now().Add(90 * time.Second)
	for time.Now().Before(waitT2) {
		e.call("GET", "/api/sessions/"+key, nil, &sessDetail)
		lr := lastReplyOf()
		if strings.Contains(lr, "POST-COMPACT OK") &&
			strings.Contains(lr, anchor) &&
			(sessDetail.Session.State == store.StateIdle || sessDetail.Session.State == store.StateWaitReply) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	lr2 := lastReplyOf()
	if !strings.Contains(lr2, "POST-COMPACT OK") || !strings.Contains(lr2, anchor) {
		t.Fatalf("压后原会话未在无 ks wait 状态下正常收到并回复新消息：state=%s role=%s last_reply=%q",
			sessDetail.Session.State, sessDetail.Session.Role, lr2)
	}
	if sessDetail.Session.Role != roles.Dev {
		t.Fatalf("压后会话身份应保持 dev，实际 %q", sessDetail.Session.Role)
	}
	t.Logf("[r904-e2e] post-compact delivery verified: same_session=%s role=%s state=%s reply=%q",
		sessDetail.Session.Key, sessDetail.Session.Role, sessDetail.Session.State, oneLineRedacted(lr2, 150))

	// Step 6: 项目单向禁止（disable_auto_compact=true）→ 即使设备已开，再次申请退回 manual_only
	if sessDetail.Session.ProjectID != "" {
		proj, err := e.store.GetProject(context.Background(), sessDetail.Session.ProjectID)
		if err != nil {
			t.Fatal(err)
		}
		e.call("PUT", "/api/projects/"+proj.ID, map[string]any{
			"name":                 proj.Name,
			"doc_root":             proj.DocRoot,
			"disable_auto_compact": true,
		}, nil)
		tight := callCompact(map[string]any{"session_key": key})
		t.Logf("[r904-e2e] project-tightened response: %+v", tight)
		if tight.Accepted || tight.Status != "manual_only" {
			t.Fatalf("项目禁止按申请压缩后必须退回 manual_only：%+v", tight)
		}
	}
}
