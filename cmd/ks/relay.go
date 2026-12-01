package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const relayUsage = `用法：ks relay [--doing 做到一半的事] [--agreements 口头约定] [--caveats 注意事项] [--file 交接.json|交接.md|-] [--force]
发起自主换班接力（定向交接单 H-x）：
  1. 校验防早换班硬门禁（实测上下文须达到预警线）与活跃子任务（人工显式触发或确认残留子任务已结束可加 --force 跳过）；
  2. 创建或幂等复用定向交接单 H-x；
  3. Antigravity 下自动调用本地 ConversationService/CreateConversation 拉起新会话并投递接班 prompt（无 LS 或其他 Harness 优雅降级输出手动接力命令）；
  4. 旧会话继续保持在线等待接棒确认，新会话运行 ks takeover --handoff H-x 后原子过户并唤醒旧会话安全退场。`

type relayCreateResp struct {
	Handoff struct {
		Code        string `json:"code"`
		FromSession string `json:"from_session"`
		FromTool    string `json:"from_tool"`
		FromModel   string `json:"from_model"`
		Cwd         string `json:"cwd"`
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

// relayDriverFactory 可在单测中替换为 mock 驱动。
var relayDriverFactory = relay.ForTool

func runRelay(args []string) error {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	file := fs.String("file", "", "交接文件：JSON 或 markdown，- 表示从标准输入读")
	force := fs.Bool("force", false, "人工显式强制换班：跳过低于预警线的硬门禁与残留活跃子任务检查")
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
	if strings.TrimSpace(f.Doing+f.Agreements+f.Caveats) == "" {
		return fmt.Errorf("交接内容为空：至少填写一栏（--doing / --agreements / --caveats）\n%s", relayUsage)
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
	var created relayCreateResp
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/relay", map[string]any{
		"session_key": key,
		"doing":       f.Doing,
		"agreements":  f.Agreements,
		"caveats":     f.Caveats,
		"force":       *force,
		"reason":      strings.TrimSpace(*reason),
	}, &created); err != nil {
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

	// 3. 通过可插拔 RelayDriver 自动拉起新会话（不支持或无 LS 环境时优雅降级）
	if *noSpawn {
		reportRelaySpawn(code, "manual", "", created.NextTitle, tool)
		fmt.Printf("[Kitestring] 已创建定向交接单 %s（未自动拉起）。\n请在新会话中运行：%s\n原会话请继续保持在线，等待新会话接棒确认后安全退场。\n", code, created.TakeoverCmd)
		return nil
	}

	drv := relayDriverFactory(tool)
	spawnCtx, spawnCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer spawnCancel()
	cwd := strings.TrimSpace(created.Handoff.Cwd)
	if cwd == "" {
		cwd = mustWd()
	}
	res, spawnErr := drv.Spawn(spawnCtx, relay.SpawnRequest{
		HandoffCode: code,
		FromSession: key,
		Title:       created.NextTitle,
		Model:       model,
		Cwd:         cwd,
		Prompt:      created.TakeoverPrompt,
		RelaySeq:    created.Handoff.RelaySeq,
	})
	if spawnErr == nil && res.Supported && res.ConversationID != "" {
		reportRelaySpawn(code, "auto", res.ConversationID, res.Title, res.Tool)
		shortID := res.ConversationID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		fmt.Printf("[Kitestring] 已创建定向交接单 %s 并自动拉起接班新会话「%s」（ID: %s，短 ID: %s）。\n", code, res.Title, res.ConversationID, shortID)
		if res.Tool == protocol.ToolAgy {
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
