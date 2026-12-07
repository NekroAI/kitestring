package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
)

// runSessionStop 实现 ks session stop <会话名或会话键> [--reason 理由] [--force] [--confirm] 与 ks session stop --self（R-656 / R-687）：
// 主调度、主助理可结束本项目任意会话；任意身份（含开发）均可加 --self 结束当前会话自身。
// 纸鸢开的会话待命或空闲时直接结束（不叫醒、不花额度），运行中或自退场时先记下停下提醒、本轮结束由后台服务关闭，--force 立即中止；
// 终端里开的会话和工作台「停下」一样只送停下提醒。结束后纸鸢无法重新开启的会话（如 Claude Code）要加 --confirm。
func runSessionStop(args []string) error {
	fs := flag.NewFlagSet("session stop", flag.ContinueOnError)
	session := fs.String("session", "", "调用方会话键（自动识别不到当前对话时才用）")
	selfFlag := fs.Bool("self", false, "结束当前会话自身（开发等所有身份均可用于自退场）")
	reason := fs.String("reason", "", "理由（200 字以内），记进会话时间线和指令记录")
	force := fs.Bool("force", false, "纸鸢开的会话正在运行时立即中止（默认先送停下提醒，停在稳妥的点后结束）")
	confirm := fs.Bool("confirm", false, "确认结束纸鸢无法重新开启的会话（如 Claude Code 会话）")
	asJSON := fs.Bool("json", false, "输出原始 JSON")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	target := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if *selfFlag && target != "" {
		return fmt.Errorf("--self 只能结束当前会话自身，不能同时指定其他目标会话")
	}
	if !*selfFlag && target == "" {
		return fmt.Errorf("用法：ks session stop <会话名或会话键> [--reason 理由] [--force] [--confirm] [--json]\n      ks session stop --self [--reason 理由] [--confirm] [--json]（结束当前会话自身，所有身份可用）")
	}
	detected, _ := detectSession()
	key, _, _, err := resolveTellSender(*session, detected, "")
	if err != nil {
		return fmt.Errorf("--session %s 与自动识别的当前会话 %s 不一致：调用方只认当前对话，不能冒用别的会话", *session, detected)
	}
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex / Antigravity 的对话里运行，或用 --session tool:id 指定")
	}
	body := map[string]any{"session_key": key}
	if target != "" {
		body["target"] = target
	}
	if *selfFlag {
		body["self"] = true
	}
	if r := strings.TrimSpace(*reason); r != "" {
		body["reason"] = r
	}
	if *force {
		body["force"] = true
	}
	if *confirm {
		body["confirm"] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var out struct {
		Result     string `json:"result"`
		SessionKey string `json:"session_key"`
		Code       string `json:"code"`
		Message    string `json:"message"`
		Notice     string `json:"notice"`
	}
	if err := client.New(45*time.Second).Do(ctx, "POST", "/agent/sessions/stop", body, &out); err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Println(out.Message)
	if out.Notice != "" {
		fmt.Println()
		fmt.Println(out.Notice)
	}
	return nil
}
