package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// runSessionCompact 实现 ks session compact [--focus ...] [--keep-file ...] [--next-step ...] [--json]（R-904）：
// 只能为当前会话自身申请上下文压缩；不支持跨会话目标、强制标志或自定义命令。
func runSessionCompact(args []string) error {
	fs := flag.NewFlagSet("session compact", flag.ContinueOnError)
	session := fs.String("session", "", "调用方会话键（自动识别不到当前对话时才用）")
	focus := fs.String("focus", "", "阶段结论、关键约束、已排除方向（最多 300 字）")
	nextStep := fs.String("next-step", "", "后续意图简述（最多 300 字，不授予执行权限）")
	var keepFiles stringSliceFlag
	fs.Var(&keepFiles, "keep-file", "工作区内相对路径引用（可重复传入，最多 10 条）")
	asJSON := fs.Bool("json", false, "输出原始 JSON")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("ks session compact 只能为当前会话自身申请，不接受位置参数（如目标会话或命令）")
	}
	cleanFocus, cleanFiles, cleanNext, verr := protocol.ValidateCompactFields(*focus, keepFiles, *nextStep)
	if verr != nil {
		return verr
	}
	detected, _ := detectSession()
	key, _, _, err := resolveTellSender(*session, detected, "")
	if err != nil {
		return fmt.Errorf("--session %s 与自动识别的当前会话 %s 不一致：只能为当前会话自身申请压缩", *session, detected)
	}
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在对话内运行 ks session compact，或用 --session tool:id 指定当前会话")
	}
	body := map[string]any{"session_key": key}
	if cleanFocus != "" {
		body["focus"] = cleanFocus
	}
	if len(cleanFiles) > 0 {
		body["keep_files"] = cleanFiles
	}
	if cleanNext != "" {
		body["next_step"] = cleanNext
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Accepted            bool   `json:"accepted"`
		Deduplicated        bool   `json:"deduplicated"`
		SupportsAutoCompact bool   `json:"supports_auto_compact"`
		RequestID           string `json:"request_id"`
		Status              string `json:"status"`
		ManualSuggestion    string `json:"manual_suggestion"`
		Reason              string `json:"reason"`
		Message             string `json:"message"`
	}
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/sessions/compact", body, &out); err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Println(out.Message)
	if out.RequestID != "" {
		fmt.Printf("request_id: %s (%s)\n", out.RequestID, out.Status)
	} else if out.ManualSuggestion != "" {
		fmt.Printf("manual_suggestion: %s\n", out.ManualSuggestion)
	}
	return nil
}
