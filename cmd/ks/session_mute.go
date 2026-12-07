package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
)

// runSessionMute 实现 ks session mute <会话名或会话键> --reason <理由> | --off（R-679）：
// 主调度、主助理暂停对某个会话的无进展提醒，会话状态一变自动恢复。
func runSessionMute(args []string) error {
	fs := flag.NewFlagSet("session mute", flag.ContinueOnError)
	session := fs.String("session", "", "调用方会话键（自动识别不到当前对话时才用）")
	reason := fs.String("reason", "", "暂停理由（200 字以内，暂停时必填）")
	off := fs.Bool("off", false, "取消暂停")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	target := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if target == "" {
		return fmt.Errorf("用法：ks session mute <会话名或会话键> --reason <理由>（暂停无进展提醒，会话状态一变自动恢复）\n      ks session mute <会话名或会话键> --off（取消暂停）\n仅主调度、主助理可用")
	}
	detected, _ := detectSession()
	key, _, _, err := resolveTellSender(*session, detected, "")
	if err != nil {
		return fmt.Errorf("--session %s 与自动识别的当前会话 %s 不一致：调用方只认当前对话", *session, detected)
	}
	if key == "" {
		return fmt.Errorf("认不出当前会话：在主调度或主助理的会话里运行")
	}
	body := map[string]any{"session_key": key, "target": target}
	if r := strings.TrimSpace(*reason); r != "" {
		body["reason"] = r
	}
	if *off {
		body["off"] = true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Message string `json:"message"`
	}
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/sessions/mute", body, &out); err != nil {
		return err
	}
	fmt.Println(out.Message)
	return nil
}
