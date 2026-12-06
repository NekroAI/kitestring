package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const relayUsage = `用法：ks relay [--doing 做到一半的事] [--agreements 口头约定] [--caveats 注意事项] [--auth RA-x] [--file 交接.json|交接.md|-] [--force]
      ks relay --fresh [--auth RA-x] [--task 新任务] [--force]
      ks relay auth|send --to <会话> [--fresh=true|false] [--task 新任务] [--reason 理由] [--ttl 30]
      ks relay defer [--auth RA-x] --reason <延后理由>
      ks relay exempt --to <会话> [--minutes 240] [--extend] [--reason 理由] [--clear]
发起自主换班接力与带授权换班指令（定向交接单 H-x / 换班指令 RA-x）：
  1. 普通换班：须填写三栏之一；无授权时校验防早换班硬门禁（实测上下文须达到预警线），带主调度或网页签发的普通换班授权（--auth RA-x）合法免门禁；
  2. --fresh 干净换班：跳过三栏文字总结与近期同伴消息，实时运行 git status --porcelain 校验工作区干净且 doing 为空；带主调度授权（--auth RA-x）或无主调度项目由用户在网页发起时免过预警线门禁（仍受 15 分钟短时熔断保护）；
  3. 主调度下发换班指令（ks relay auth/send）：直接经下行通道送达本项目在线会话（含轻接入与无身份）；目标会话近 10 分钟内有用户亲手输入时自动转入网页「待处理」待确认；超时未执行将回报主调度或进待处理；
  4. 目标会话执行长任务时可用 ks relay defer 回复延后并立即告知发起方；Antigravity 自动拉起新会话并过户锁定在线剩余时长，Claude Code / Codex 只写交接不自动开新会话。`

type relayCreateResp struct {
	Handoff struct {
		Code        string `json:"code"`
		FromSession string `json:"from_session"`
		FromTool    string `json:"from_tool"`
		FromModel   string `json:"from_model"`
		Cwd         string `json:"cwd"`
		Doing       string `json:"doing"`
		RelaySeq    int    `json:"relay_seq"`
	} `json:"handoff"`
	Reused         bool     `json:"reused"`
	NextTitle      string   `json:"next_title"`
	Model          string   `json:"model"`
	TakeoverCmd    string   `json:"takeover_cmd"`
	TakeoverPrompt string   `json:"takeover_prompt"`
	SkippedAgents  []string `json:"skipped_agents"`
	Message        string   `json:"message"`
}

type relayContextSyncResp struct {
	Used  int    `json:"used"`
	Max   int    `json:"max"`
	Model string `json:"model"`
}

// relayLogf 把换班驱动的降级与检查记录追加到 <KS_HOME>/logs/relay.log（R-626），同时打印到标准错误。
func relayLogf(dir string) func(string, ...any) {
	return func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		fmt.Fprintf(os.Stderr, "[Kitestring] %s\n", line)
		if dir == "" {
			return
		}
		_ = os.MkdirAll(dir, 0o700)
		f, err := os.OpenFile(filepath.Join(dir, "relay.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), line)
	}
}

// relayDriverFactory 可在单测中替换为 mock 驱动。
var relayDriverFactory = relay.ForTool

type localGitStatus struct {
	Checked        bool
	Clean          bool
	TrackedCount   int
	UntrackedCount int
	Summary        string
}

// checkLocalGitStatus 在本地实时运行 git status --porcelain（不依赖 15s 异步缓存的 gitCache）校验未提交改动。
// 非 git 目录或 dir 为空时静默跳过，返回 Checked=false, Clean=true。
func checkLocalGitStatus(dir string) localGitStatus {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return localGitStatus{Checked: false, Clean: true}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree")
	var probeOut bytes.Buffer
	probe.Stdout = &probeOut
	if err := probe.Run(); err != nil || strings.TrimSpace(probeOut.String()) != "true" {
		return localGitStatus{Checked: false, Clean: true}
	}
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return localGitStatus{Checked: false, Clean: true}
	}
	raw := strings.TrimRight(out.String(), "\r\n")
	if raw == "" {
		return localGitStatus{Checked: true, Clean: true}
	}
	var tracked, untracked int
	var samples []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if len(line) < 3 {
			continue
		}
		pathPart := strings.TrimSpace(line[2:])
		if strings.HasPrefix(line, "??") {
			untracked++
		} else {
			tracked++
		}
		if len(samples) < 5 && pathPart != "" {
			samples = append(samples, pathPart)
		}
	}
	if tracked == 0 && untracked == 0 {
		return localGitStatus{Checked: true, Clean: true}
	}
	var parts []string
	if tracked > 0 {
		parts = append(parts, fmt.Sprintf("已修改/暂存 %d 个", tracked))
	}
	if untracked > 0 {
		parts = append(parts, fmt.Sprintf("未跟踪 %d 个", untracked))
	}
	summary := strings.Join(parts, "、")
	if len(samples) > 0 {
		tail := ""
		if tracked+untracked > len(samples) {
			tail = " 等"
		}
		summary += "：" + strings.Join(samples, ", ") + tail
	}
	return localGitStatus{
		Checked:        true,
		Clean:          false,
		TrackedCount:   tracked,
		UntrackedCount: untracked,
		Summary:        summary,
	}
}

func runRelay(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "auth", "send":
			return runRelayAuth(args[1:])
		case "defer":
			return runRelayDefer(args[1:])
		case "exempt":
			return runRelayExempt(args[1:])
		}
	}
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	file := fs.String("file", "", "交接文件：JSON 或 markdown，- 表示从标准输入读")
	fresh := fs.Bool("fresh", false, "无总结干净换班：跳过三栏文字总结与近期同伴消息，要求 doing 为空且 git 工作区干净")
	task := fs.String("task", "", "可选附带给新会话的新任务内容")
	auth := fs.String("auth", "", "主调度或网页签发的换班授权单号（如 RA-1），带有效授权且满足卡边界条件时免过预警线门禁")
	cwdFlag := fs.String("cwd", "", "本地 git 脏检查目录；默认当前工作目录")
	force := fs.Bool("force", false, "人工显式强制换班：跳过低于预警线的硬门禁、未提交改动与残留活跃子任务检查")
	reason := fs.String("reason", "", "换班原因说明（可省略）")
	noSpawn := fs.Bool("no-spawn", false, "只创建定向交接单 H-x，不自动拉起新会话")
	var f handoffFields
	fs.StringVar(&f.Doing, "doing", "", "做到一半的事：需求编号、做到哪、分支 / worktree")
	fs.StringVar(&f.Agreements, "agreements", "", "口头约定：对话里交代、尚未落成记录的约定")
	fs.StringVar(&f.Caveats, "caveats", "", "注意事项：坑、运行中的进程、别碰的东西")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if *file != "" {
		var raw []byte
		var err error
		if *file == "-" {
			raw, err = io.ReadAll(os.Stdin)
		} else {
			raw, err = os.ReadFile(*file)
		}
		if err != nil {
			return err
		}
		ff, err := parseHandoffFile(raw)
		if err != nil {
			return err
		}
		if f.Doing == "" {
			f.Doing = ff.Doing
		}
		if f.Agreements == "" {
			f.Agreements = ff.Agreements
		}
		if f.Caveats == "" {
			f.Caveats = ff.Caveats
		}
		if f.Caveats == "" {
			f.Caveats = ff.Notes
		}
	}

	var gitStatus localGitStatus
	if *fresh {
		if strings.TrimSpace(f.Doing) != "" {
			return fmt.Errorf("--fresh 干净换班要求 doing 为空（当前任务须已收尾）；如仍有做到一半的工作，请改用普通换班：ks relay --doing \"…\"")
		}
		checkDir := strings.TrimSpace(*cwdFlag)
		if checkDir == "" {
			checkDir = mustWd()
		}
		gitStatus = checkLocalGitStatus(checkDir)
		if gitStatus.Checked && !gitStatus.Clean {
			if !*force {
				return fmt.Errorf("工作区存在未提交改动（%s），拒绝 --fresh 干净换班：请先提交或清理改动（含未跟踪文件），或改用普通换班 ks relay --doing \"…\"（若确认这些文件无需交接，可加 --force 强制跳过）", gitStatus.Summary)
			}
			fmt.Printf("[Kitestring] 注意：已通过 --force 跳过未提交改动检查（%s）。\n", gitStatus.Summary)
		}
	} else if strings.TrimSpace(f.Doing+f.Agreements+f.Caveats) == "" {
		return fmt.Errorf("交接内容为空：至少填写一栏（--doing / --agreements / --caveats）；若已完成单卡并需干净换班请使用 --fresh\n%s", relayUsage)
	}

	key := resolveRelaySession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Antigravity / Claude Code / Codex / DSH 对话里运行，或用 --session tool:id 指定")
	}

	// 1. 尽力通知本机 daemon 立即增量扫描并同步最新实测上下文与模型到 Hub（不信任模型口头汇报，仍由 daemon 读 transcript 实测）
	localModel := syncLocalSessionContext(key)

	// 2. 向 Hub 申请创建或幂等复用定向交接单 H-x
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	payload := map[string]any{
		"session_key": key,
		"doing":       f.Doing,
		"agreements":  f.Agreements,
		"caveats":     f.Caveats,
		"fresh":       *fresh,
		"task":        strings.TrimSpace(*task),
		"auth":        strings.TrimSpace(*auth),
		"force":       *force,
		"reason":      strings.TrimSpace(*reason),
	}
	if *fresh {
		payload["git_clean"] = gitStatus.Clean
		if gitStatus.Summary != "" {
			payload["git_dirty_summary"] = gitStatus.Summary
		}
	}
	var created relayCreateResp
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/relay", payload, &created); err != nil {
		return err
	}

	code := created.Handoff.Code
	if created.Reused {
		fmt.Printf("[Kitestring] 交接单 %s 已存在（幂等复用，不重复拉起新会话）。\n%s\n", code, created.Message)
		return nil
	}
	if len(created.SkippedAgents) > 0 {
		fmt.Printf("[Kitestring] 注意：已通过 --force 强制跳过 %d 个残留/活跃子任务检查（%s），请确认它们已结束或无需回收结果。\n", len(created.SkippedAgents), strings.Join(created.SkippedAgents, "、"))
	}

	tool := created.Handoff.FromTool
	if tool == "" {
		if i := strings.IndexByte(key, ':'); i > 0 {
			tool = key[:i]
		}
	}
	model := strings.TrimSpace(created.Model)
	if model == "" {
		model = strings.TrimSpace(created.Handoff.FromModel)
	}
	if model == "" {
		model = localModel
	}

	// 3. 通过可插拔 RelayDriver 自动拉起新会话（Claude/Codex 只写交接不自动拉起，无 LS 时优雅降级）
	if *noSpawn || tool == protocol.ToolClaude || tool == protocol.ToolCodex {
		reportRelaySpawn(code, "manual", "", created.NextTitle, tool)
		if tool == protocol.ToolClaude || tool == protocol.ToolCodex {
			fmt.Printf("[Kitestring] 已创建定向交接单 %s（%s 会话只写交接，不自动开新会话）。\n请在新会话中运行：%s\n原会话请继续保持在线，等待新会话接棒确认后安全退场。\n", code, tool, created.TakeoverCmd)
		} else {
			fmt.Printf("[Kitestring] 已创建定向交接单 %s（未自动拉起）。\n请在新会话中运行：%s\n原会话请继续保持在线，等待新会话接棒确认后安全退场。\n", code, created.TakeoverCmd)
		}
		return nil
	}

	drv := relayDriverFactory(tool)
	if ad, ok := drv.(*relay.AgyDriver); ok {
		ad.LogDir = filepath.Join(daemon.Home(), "logs")
		ad.Logf = relayLogf(ad.LogDir)
	}
	spawnCtx, spawnCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer spawnCancel()
	cwd := strings.TrimSpace(created.Handoff.Cwd)
	if cwd == "" {
		cwd = mustWd()
	}
	doing := strings.TrimSpace(created.Handoff.Doing)
	if doing == "" && !*fresh {
		doing = strings.TrimSpace(f.Doing)
	}
	res, spawnErr := drv.Spawn(spawnCtx, relay.SpawnRequest{
		HandoffCode: code,
		FromSession: key,
		Title:       created.NextTitle,
		Model:       model,
		Cwd:         cwd,
		Prompt:      created.TakeoverPrompt,
		Doing:       doing,
		RelaySeq:    created.Handoff.RelaySeq,
	})
	if spawnErr == nil && res.Supported && res.ConversationID != "" {
		mode := "auto"
		if res.Headless {
			mode = "headless"
		}
		reportRelaySpawn(code, mode, res.ConversationID, res.Title, res.Tool)
		shortID := res.ConversationID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		fmt.Printf("[Kitestring] 已创建定向交接单 %s 并自动拉起接班新会话「%s」（ID: %s，短 ID: %s）。\n", code, res.Title, res.ConversationID, shortID)
		if res.Tool == protocol.ToolAgy && res.Headless {
			fmt.Printf("新会话在后台运行，正在执行 %s；请保持当前会话在线挂起 ks wait，收到接棒退场通知后再结束本轮。\n要在终端里接手新会话，先在工作台结束会话，再用 agy -r %s 打开（运行期间直接打开会和后台进程互相覆盖记录）。\n", created.TakeoverCmd, res.ConversationID)
		} else if res.Tool == protocol.ToolAgy {
			fmt.Printf("新会话正在当前 agy 进程后台执行 %s；请保持当前会话在线挂起 ks wait，收到接棒退场通知后再结束本轮（切勿关闭终端窗口，用户后续可用 /resume %s 切换查看）。\n", created.TakeoverCmd, shortID)
		} else {
			fmt.Printf("请保持当前会话在线挂起 ks wait，收到接棒退场通知后再结束本轮。\n")
		}
		return nil
	}

	reportRelaySpawn(code, "manual", "", created.NextTitle, tool)
	reasonText := res.DegradedReason
	if reasonText == "" && spawnErr != nil {
		reasonText = spawnErr.Error()
	}
	fmt.Printf("[Kitestring] 已创建定向交接单 %s（自动拉起已降级）。\n说明：%s\n接班命令：%s\n请继续保持当前会话在线，直到新会话接棒确认或超时失效。\n", code, reasonText, created.TakeoverCmd)
	return nil
}

func resolveRelaySession(flagVal string) string {
	if key := currentSession(flagVal); key != "" {
		return key
	}
	if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" {
		return protocol.SessionKey(protocol.ToolAgy, cid)
	}
	return ""
}

func syncLocalSessionContext(key string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var out relayContextSyncResp
	if err := client.New(3*time.Second).Do(ctx, "POST", "/context/sync?session="+url.QueryEscape(key), nil, &out); err != nil {
		return ""
	}
	return strings.TrimSpace(out.Model)
}

func reportRelaySpawn(code, mode, convID, title, tool string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = client.New(5*time.Second).Do(ctx, "POST", "/agent/relay/"+url.PathEscape(code)+"/spawned", map[string]any{
		"spawn_mode": mode,
		"to_conv_id": convID,
		"to_title":   title,
		"to_tool":    tool,
	}, nil)
}

func runRelayAuth(args []string) error {
	fs := flag.NewFlagSet("relay auth", flag.ContinueOnError)
	session := fs.String("session", "", "发起授权的主调度会话键；默认自动识别当前对话")
	to := fs.String("to", "", "被授权换班的目标会话键或会话名（必填）")
	fresh := fs.Bool("fresh", true, "是否授权 --fresh 干净换班（默认 true）")
	task := fs.String("task", "", "可选附带给新会话的新任务")
	reason := fs.String("reason", "", "换班授权理由")
	ttl := fs.Int("ttl", 30, "授权有效分钟数（默认 30 分钟，最大 240 分钟）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	target := strings.TrimSpace(*to)
	if target == "" {
		return fmt.Errorf("用法：ks relay auth --to <会话键|会话名> [--fresh=true] [--task 新任务] [--reason 理由] [--ttl 30]")
	}
	key := resolveRelaySession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前主调度会话：请在对话里运行或用 --session tool:id 指定")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp struct {
		Auth struct {
			Code   string `json:"code"`
			Status string `json:"status"`
		} `json:"auth"`
		Command       string `json:"command"`
		Delivered     bool   `json:"delivered"`
		Woken         bool   `json:"woken"`
		Undeliverable bool   `json:"undeliverable"`
		InboxCode     string `json:"inbox_code"`
		NeedsConfirm  bool   `json:"needs_confirm"`
		ConfirmCode   string `json:"confirm_code"`
		Message       string `json:"message"`
	}
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    key,
		"target_session": target,
		"fresh":          *fresh,
		"task":           strings.TrimSpace(*task),
		"reason":         strings.TrimSpace(*reason),
		"ttl_minutes":    *ttl,
	}, &resp); err != nil {
		return err
	}
	if resp.Message != "" {
		fmt.Println("[Kitestring]", resp.Message)
	} else if resp.NeedsConfirm {
		fmt.Printf("[Kitestring] 换班指令 %s 已触发防打断保护并转入网页「待处理」（%s）待用户确认。\n", resp.Auth.Code, resp.ConfirmCode)
	} else if resp.Undeliverable {
		fmt.Printf("[Kitestring] 对方空闲未挂 ks wait，送不到；换班指令 %s 已转入网页「待处理」（%s）。\n", resp.Auth.Code, resp.InboxCode)
	} else {
		fmt.Printf("[Kitestring] 已下发换班指令 %s：%s\n", resp.Auth.Code, resp.Command)
	}
	return nil
}

func runRelayDefer(args []string) error {
	fs := flag.NewFlagSet("relay defer", flag.ContinueOnError)
	session := fs.String("session", "", "当前会话键；默认自动识别当前对话")
	auth := fs.String("auth", "", "要延后的换班指令编号（如 RA-1）；留空自动匹配本会话最新待执行指令")
	reason := fs.String("reason", "", "延后理由（必填，如正在执行长任务构建）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	r := strings.TrimSpace(*reason)
	if r == "" {
		return fmt.Errorf("用法：ks relay defer [--auth RA-x] --reason <延后理由>")
	}
	key := resolveRelaySession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在对话里运行或用 --session tool:id 指定")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp struct {
		Auth struct {
			Code string `json:"code"`
		} `json:"auth"`
		Message string `json:"message"`
	}
	if err := client.New(15*time.Second).Do(ctx, "POST", "/agent/relay/defer", map[string]any{
		"session_key": key,
		"auth":        strings.TrimSpace(*auth),
		"reason":      r,
	}, &resp); err != nil {
		return err
	}
	if resp.Message != "" {
		fmt.Println("[Kitestring]", resp.Message)
	} else {
		fmt.Printf("[Kitestring] 已延后换班指令 %s。\n", resp.Auth.Code)
	}
	return nil
}

func runRelayExempt(args []string) error {
	fs := flag.NewFlagSet("relay exempt", flag.ContinueOnError)
	session := fs.String("session", "", "批准人（主调度）会话键；默认自动识别当前对话")
	to := fs.String("to", "", "目标会话键或会话名（必填）")
	minutes := fs.Int("minutes", 240, "豁免时长（分钟，默认 240 即 4 小时）")
	extend := fs.Bool("extend", false, "当前已豁免时顺延时长")
	reason := fs.String("reason", "", "长任务豁免理由")
	clear := fs.Bool("clear", false, "取消目标会话的长任务豁免")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	target := strings.TrimSpace(*to)
	if target == "" {
		return fmt.Errorf("用法：ks relay exempt --to <会话键|会话名> [--minutes 240] [--extend] [--reason 理由] [--clear]")
	}
	key := resolveRelaySession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前主调度会话：请在对话里运行或用 --session tool:id 指定")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resp struct {
		RelayExemptUntil  *time.Time `json:"relay_exempt_until"`
		RelayExemptReason string     `json:"relay_exempt_reason"`
	}
	if err := client.New(15*time.Second).Do(ctx, "POST", "/agent/relay/exempt", map[string]any{
		"session_key":    key,
		"target_session": target,
		"minutes":        *minutes,
		"extend":         *extend,
		"reason":         strings.TrimSpace(*reason),
		"clear":          *clear,
	}, &resp); err != nil {
		return err
	}
	if *clear {
		fmt.Printf("[Kitestring] 已取消「%s」的长任务换班豁免。\n", target)
	} else if resp.RelayExemptUntil != nil {
		fmt.Printf("[Kitestring] 已批准「%s」的长任务换班豁免至 %s。\n", target, resp.RelayExemptUntil.Local().Format("01-02 15:04"))
	} else {
		fmt.Printf("[Kitestring] 已更新「%s」的长任务换班豁免状态。\n", target)
	}
	return nil
}
