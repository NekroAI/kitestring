package main

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/roles"
)

// runTakeover：
//   - 模式 1（R-426 定向接棒）：ks takeover --handoff H-x [--session tool:id] —— 新会话认领定向交接单，完成原子过户并输出完整接班上下文；
//   - 模式 2（R-224 按身份开新会话）：ks takeover <身份> [--tool claude|codex|agy] [--print] —— 在当前目录启动新会话接任身份。
func runTakeover(args []string) error {
	fs := flag.NewFlagSet("takeover", flag.ContinueOnError)
	handoff := fs.String("handoff", "", "定向交接单编号（如 H-1）：由接班新会话运行以完成原子过户")
	session := fs.String("session", "", "会话键（tool:session_id）；与 --handoff 搭配使用，默认自动识别当前对话")
	tool := fs.String("tool", "claude", "用哪个工具开新会话：claude | codex | agy")
	dry := fs.Bool("print", false, "只打印要运行的命令，不启动")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if code := strings.TrimSpace(*handoff); code != "" {
		return runRelayTakeover(code, *session)
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法：ks takeover <身份> [--tool claude|codex|agy] [--print]（身份如 pm、aide、主调度、主助理）\n      ks takeover --handoff H-x [--session tool:id]（定向接棒）")
	}
	role, ok := roles.Resolve(strings.Join(fs.Args(), " "))
	if !ok || role == "" {
		return fmt.Errorf("未知身份 %q：%s", strings.Join(fs.Args(), " "), roleUsageCLI())
	}
	argv, err := takeoverArgv(*tool, role)
	if err != nil {
		return err
	}
	if *dry {
		fmt.Println(shellJoin(argv))
		return nil
	}
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		return fmt.Errorf("找不到 %s：先安装，或用 --tool 换一个工具", argv[0])
	}
	fmt.Fprintf(os.Stderr, "[Kitestring] 在 %s 启动新的 %s 会话，接任%s。\n", mustWd(), argv[0], roles.Display(role))
	return execReplace(bin, argv)
}

func runRelayTakeover(code, sessionFlag string) error {
	key := resolveRelaySession(sessionFlag)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Antigravity / Claude Code / Codex / DSH 对话里运行，或用 --session tool:id 指定")
	}
	convID := ""
	tool := ""
	if i := strings.IndexByte(key, ':'); i > 0 {
		tool = key[:i]
		convID = key[i+1:]
	}
	if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" && convID == "" {
		convID = cid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Prompt      string `json:"prompt"`
		Message     string `json:"message"`
		StandbyHint bool   `json:"standby_hint"`
	}
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/relay/"+url.PathEscape(code)+"/takeover", map[string]any{
		"session_key": key,
		"conv_id":     convID,
		"tool":        tool,
	}, &out); err != nil {
		return err
	}
	if out.StandbyHint {
		hintCtx, hintCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.New(2*time.Second).Do(hintCtx, "POST", "/relay/standby?session="+url.QueryEscape(key), nil, nil)
		hintCancel()
	}
	if strings.TrimSpace(out.Prompt) != "" {
		fmt.Print(out.Prompt)
		if !strings.HasSuffix(out.Prompt, "\n") {
			fmt.Println()
		}
	} else if strings.TrimSpace(out.Message) != "" {
		fmt.Println(out.Message)
	}
	return nil
}

// takeoverArgv：启动新会话的命令行（第一个参数是首条消息）。
func takeoverArgv(tool, role string) ([]string, error) {
	switch tool {
	case "claude", "codex":
		return []string{tool, roles.TakeoverPrompt(role)}, nil
	case "agy":
		return []string{"agy", "-i", roles.TakeoverPrompt(role)}, nil
	}
	return nil, fmt.Errorf("--tool 只能是 claude、codex 或 agy")
}

func roleUsageCLI() string {
	var b []string
	for _, r := range roles.All {
		b = append(b, r+"（"+roles.Name(r)+"）")
	}
	return "可选 " + strings.Join(b, "、")
}

func mustWd() string {
	wd, _ := os.Getwd()
	return wd
}

// shellJoin 把参数拼成能直接粘贴到终端的一行。
func shellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if strings.ContainsAny(a, " '\"$`\\!*?;&|<>()（）：，。") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}
