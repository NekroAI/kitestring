package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/mcpserver"
)

// runDecisionGet：ks decision get <D-x> [--json] [--session tool:id]（R-431）。
func runDecisionGet(args []string) error {
	fs := flag.NewFlagSet("decision get", flag.ContinueOnError)
	setFlagUsage(fs, "ks decision get <D-编号|ID> [--json] [--session tool:id]")
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	asJSON := fs.Bool("json", false, "输出原始 JSON")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if err := onlyFlags(fs, "ks decision get", "json"); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法：ks decision get <D-编号|ID> [--json] [--session tool:id]")
	}
	key := currentSession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex / Antigravity 的对话里运行，或用 --session tool:id 指定")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := client.New(2 * time.Minute)
	q := url.Values{"session_key": {key}}
	var raw any
	if err := c.Do(ctx, "GET", "/agent/decisions/"+url.PathEscape(fs.Arg(0))+"?"+q.Encode(), nil, &raw); err != nil {
		return err
	}
	c.LocalizeFiles(ctx, raw)
	if *asJSON {
		b, _ := json.MarshalIndent(raw, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	out, err := mcpserver.FormatDecision(raw)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}

// runDecisionList：ks decision list [--status ...] [--req R-x] [--limit 20] [--json] [--session tool:id]（R-431）。
func runDecisionList(args []string) error {
	fs := flag.NewFlagSet("decision list", flag.ContinueOnError)
	setFlagUsage(fs, "ks decision list [--status pending|answered|delivered|closed] [--req R-x] [--limit 20] [--json] [--session tool:id]（无位置参数）")
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	var statuses stringList
	fs.Var(&statuses, "status", "按状态过滤（pending / answered / delivered / closed，可重复或逗号分隔）")
	reqRef := fs.String("req", "", "按关联需求编号（如 R-12）或 ID 过滤")
	limit := fs.Int("limit", 0, "最多返回条数（默认 20，最大 100）")
	asJSON := fs.Bool("json", false, "输出原始 JSON")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if err := onlyFlags(fs, "ks decision list", "status", "req", "limit", "json"); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("ks decision list 不接受位置参数 %q（按需求过滤请用 --req，按状态过滤请用 --status）", strings.Join(fs.Args(), " "))
	}
	key := currentSession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex / Antigravity 的对话里运行，或用 --session tool:id 指定")
	}
	q := url.Values{"session_key": {key}}
	for _, st := range statuses {
		if st = strings.TrimSpace(st); st != "" {
			q.Add("status", st)
		}
	}
	if r := strings.TrimSpace(*reqRef); r != "" {
		q.Set("requirement", r)
	}
	if *limit > 0 {
		q.Set("limit", strconv.Itoa(*limit))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := client.New(20 * time.Second)
	var raw struct {
		Decisions []any `json:"decisions"`
	}
	if err := c.Do(ctx, "GET", "/agent/decisions?"+q.Encode(), nil, &raw); err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(raw, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	out, err := mcpserver.FormatDecisionList(raw.Decisions)
	if err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}
