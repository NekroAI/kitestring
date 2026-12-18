package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// runSessionBackfill：历史缺失可见消息检测、安全预演与幂等回补（R-909）。
//   - 默认仅预演（--apply 为假），零写入；
//   - 仅在本机严格过滤公开可见消息（commentary / final），绝不上传完整 transcript、隐藏推理、hook 指令或工具原文；
//   - 绝不覆盖已有 turn_messages / turn_replies 正文，第二次执行零新增；
//   - 支持 --db 直连隔离库或本机库，默认经本机 daemon 代理到 Hub API。
func runSessionBackfill(args []string) error {
	fs := flag.NewFlagSet("session backfill", flag.ContinueOnError)
	session := fs.String("session", "", "目标会话键（必填，如 codex:<uuid>）")
	transcript := fs.String("transcript", "", "本机 transcript 文件路径（可选，默认从本机已登记记录或精确会话 UUID 解析）")
	fromStr := fs.String("from", "", "时间窗起点（RFC3339，如 2026-12-18T18:00:00+08:00）")
	toStr := fs.String("to", "", "时间窗终点（RFC3339，如 2026-12-18T19:35:00+08:00）")
	phasesStr := fs.String("phases", "final,commentary", "包含的公开消息阶段（逗号分隔：final,commentary）")
	apply := fs.Bool("apply", false, "实际写入缺失记录（默认仅预演不写入）")
	dbPath := fs.String("db", "", "直接对指定 Hub SQLite 数据库执行（用于隔离验证或离线管理；不填则走本机 daemon → Hub API）")
	asJSON := fs.Bool("json", false, "输出 JSON 报告")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	key := strings.TrimSpace(*session)
	if key == "" {
		return fmt.Errorf("请用 --session <tool:session_id> 显式指定目标会话")
	}
	tool, sid, ok := strings.Cut(key, ":")
	if !ok || tool == "" || sid == "" {
		return fmt.Errorf("无效会话键：%s（格式应为 tool:session_id）", key)
	}
	var fromAt, toAt time.Time
	if s := strings.TrimSpace(*fromStr); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return fmt.Errorf("--from 时间格式无效（需 RFC3339）：%w", err)
		}
		fromAt = t.UTC()
	}
	if s := strings.TrimSpace(*toStr); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return fmt.Errorf("--to 时间格式无效（需 RFC3339）：%w", err)
		}
		toAt = t.UTC()
	}
	if !fromAt.IsZero() && !toAt.IsZero() && fromAt.After(toAt) {
		return fmt.Errorf("--from 不能晚于 --to")
	}
	phaseSet := map[string]bool{}
	var phaseList []string
	for _, p := range strings.Split(*phasesStr, ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		if p != protocol.MsgPhaseFinal && p != protocol.MsgPhaseCommentary {
			return fmt.Errorf("不支持的 --phases 值：%s（仅支持 final / commentary）", p)
		}
		if !phaseSet[p] {
			phaseSet[p] = true
			phaseList = append(phaseList, p)
		}
	}
	if len(phaseList) == 0 {
		phaseSet[protocol.MsgPhaseFinal] = true
		phaseList = []string{protocol.MsgPhaseFinal}
	}

	tp := strings.TrimSpace(*transcript)
	if tp == "" {
		var err error
		tp, err = daemon.ResolveAuthorizedTranscript(filepath.Join(daemon.Home(), "daemon.db"), key)
		if err != nil {
			return err
		}
	}
	candidates, err := daemon.ExtractBackfillMessages(tool, sid, tp, fromAt, toAt, phaseSet)
	if err != nil {
		return fmt.Errorf("解析本地 transcript 失败：%w", err)
	}

	dryRun := !*apply
	var res protocol.BackfillResult
	if p := strings.TrimSpace(*dbPath); p != "" {
		st, err := store.Open(p)
		if err != nil {
			return fmt.Errorf("打开数据库失败：%w", err)
		}
		defer st.Close()
		res, err = st.BackfillTurnMessages(context.Background(), key, candidates, dryRun)
		if err != nil {
			return err
		}
		res.From = strings.TrimSpace(*fromStr)
		res.To = strings.TrimSpace(*toStr)
		res.Phases = phaseList
	} else {
		body := map[string]any{
			"dry_run":  dryRun,
			"from":     strings.TrimSpace(*fromStr),
			"to":       strings.TrimSpace(*toStr),
			"phases":   phaseList,
			"messages": candidates,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := client.New(30*time.Second).Do(ctx, "POST", "/agent/sessions/"+url.PathEscape(key)+"/messages/backfill", body, &res); err != nil {
			return err
		}
	}

	if *asJSON {
		b, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	mode := "预演（未写入）"
	if !res.DryRun {
		mode = "已执行回补"
	}
	fmt.Fprintf(os.Stdout, "[%s] 会话：%s\n", mode, res.SessionKey)
	fmt.Fprintf(os.Stdout, "范围：from=%s to=%s phases=%s\n", orDash(res.From), orDash(res.To), strings.Join(res.Phases, ","))
	fmt.Fprintf(os.Stdout, "统计：扫描 %d 条 · 缺失 %d 条 · 已存在跳过 %d 条 · 本次写入 %d 条\n",
		res.ScannedTotal, res.MissingCount, res.SkippedExisting, res.InsertedCount)
	for _, it := range res.Items {
		fmt.Fprintf(os.Stdout, "  - %s  %-10s  %-14s  id=%s  turn=%s  len=%d  hash=%s\n",
			it.At.Local().Format("2006-01-02 15:04:05"), it.Phase, it.Status, orDash(it.SourceID), orDash(it.TurnID), it.TextRunes, it.ContentHash)
	}
	return nil
}
