package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

// runTakeover：
//   - 模式 1（R-426 定向接棒）：ks takeover --handoff H-x [--session tool:id] —— 新会话认领定向交接单，完成原子过户并输出完整接班上下文；
//   - 模式 2（R-224 / R-627 按身份开新会话）：ks takeover <身份> [--tool claude|codex|agy] [--device 设备] [--task 任务] [--wait] [--print]
//     对于支持后台自动开启的工具（agy / codex，且未传 --print），直接交给目标设备后台服务开启，不依赖终端窗口。
func runTakeover(args []string) error {
	fs := flag.NewFlagSet("takeover", flag.ContinueOnError)
	handoff := fs.String("handoff", "", "定向交接单编号（如 H-1）：由接班新会话运行以完成原子过户")
	session := fs.String("session", "", "会话键（tool:session_id）；与 --handoff 搭配使用，默认自动识别当前对话")
	tool := fs.String("tool", "claude", "用哪个工具开新会话：claude | codex | agy")
	device := fs.String("device", "", "目标设备名称或 ID（跨设备开启时使用）")
	project := fs.String("project", "", "项目名称、ID 或 git remote")
	cwd := fs.String("cwd", "", "工作目录绝对路径（不填按项目目录映射解析）")
	worktree := fs.Bool("worktree", false, "为写代码会话创建独立工作目录")
	model := fs.String("model", "", "指定模型")
	mode := fs.String("mode", "", "执行模式：auto | accept_edits | plan | default")
	task := fs.String("task", "", "追加到首轮的任务说明")
	wait := fs.Bool("wait", false, "等待新会话上线并返回会话键")
	timeout := fs.Int("timeout", 60, "等待上线超时秒数（搭配 --wait，默认 60）")
	asJSON := fs.Bool("json", false, "输出原始 JSON")
	dry := fs.Bool("print", false, "只打印要运行的命令，不启动")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if code := strings.TrimSpace(*handoff); code != "" {
		return runRelayTakeover(code, *session)
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法：ks takeover <身份> [--tool claude|codex|agy] [--device 设备] [--task 任务] [--wait] [--print]\n      ks takeover --handoff H-x [--session tool:id]（定向接棒）")
	}
	role, ok := roles.Resolve(strings.Join(fs.Args(), " "))
	if !ok || role == "" {
		return fmt.Errorf("未知身份 %q：%s", strings.Join(fs.Args(), " "), roleUsageCLI())
	}
	tl := strings.ToLower(strings.TrimSpace(*tool))
	if !*dry && (tl == "agy" || tl == "codex" || strings.TrimSpace(*device) != "") {
		return startSessionViaHub(sessionStartParams{
			Session:  *session,
			Project:  *project,
			Role:     role,
			Tool:     tl,
			Device:   *device,
			Cwd:      *cwd,
			Worktree: *worktree,
			Model:    *model,
			Mode:     *mode,
			Task:     *task,
			Wait:     *wait,
			Timeout:  *timeout,
			AsJSON:   *asJSON,
		})
	}
	argv, err := takeoverArgv(tl, role)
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

type sessionStartParams struct {
	Session     string
	Project     string
	Role        string
	Tool        string
	Device      string
	Cwd         string
	Worktree    bool
	Model       string
	Mode        string
	Task        string
	HandoffCode string
	Wait        bool
	Timeout     int
	AsJSON      bool
}

// runSessionStart 实现 ks session start [--role ...] [--tool agy|codex|claude] [--device ...] [--task ...] [--wait]（R-627）。
func runSessionStart(args []string) error {
	fs := flag.NewFlagSet("session start", flag.ContinueOnError)
	session := fs.String("session", "", "调用方会话键（AI 会话自动识别，本机终端用户可省）")
	project := fs.String("project", "", "项目名称、ID 或 git remote（不填按当前目录或会话所属项目解析）")
	role := fs.String("role", "", "新会话身份（dev / reviewer / advisor / pm / aide / lite）")
	tool := fs.String("tool", "agy", "工具：agy（默认）、codex 或 claude（能否开、怎么开看目标设备设置，先用 ks session devices 查）")
	device := fs.String("device", "", "目标设备名称或 ID（不填时只选主调度所在设备）")
	cwd := fs.String("cwd", "", "工作目录绝对路径（不填按目标设备项目目录映射解析）")
	worktree := fs.Bool("worktree", false, "为写代码会话创建独立工作目录")
	model := fs.String("model", "", "指定模型")
	mode := fs.String("mode", "", "执行模式：auto | accept_edits | plan | default")
	task := fs.String("task", "", "首轮任务说明")
	handoff := fs.String("handoff", "", "附带定向交接单编号（如 H-1）")
	wait := fs.Bool("wait", false, "等待新会话上线并返回会话键")
	timeout := fs.Int("timeout", 60, "等待上线超时秒数（搭配 --wait，默认 60，最大 180）")
	asJSON := fs.Bool("json", false, "输出原始 JSON")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	return startSessionViaHub(sessionStartParams{
		Session:     *session,
		Project:     *project,
		Role:        *role,
		Tool:        *tool,
		Device:      *device,
		Cwd:         *cwd,
		Worktree:    *worktree,
		Model:       *model,
		Mode:        *mode,
		Task:        *task,
		HandoffCode: *handoff,
		Wait:        *wait,
		Timeout:     *timeout,
		AsJSON:      *asJSON,
	})
}

func startSessionViaHub(p sessionStartParams) error {
	body := map[string]any{
		"tool": strings.ToLower(strings.TrimSpace(p.Tool)),
	}
	if key := currentSession(p.Session); key != "" {
		body["session_key"] = key
	}
	if v := strings.TrimSpace(p.Project); v != "" {
		body["project"] = v
	}
	if v := strings.TrimSpace(p.Role); v != "" {
		body["role"] = v
	}
	if v := strings.TrimSpace(p.Device); v != "" {
		body["device"] = v
	}
	if v := strings.TrimSpace(p.Cwd); v != "" {
		body["cwd"] = v
	} else if strings.TrimSpace(p.Device) == "" && strings.TrimSpace(p.Project) == "" && body["session_key"] == nil {
		if wd := mustWd(); wd != "" {
			body["cwd"] = wd
		}
	}
	if p.Worktree {
		body["worktree"] = true
	}
	if v := strings.TrimSpace(p.Model); v != "" {
		body["model"] = v
	}
	if v := strings.TrimSpace(p.Mode); v != "" {
		body["mode"] = v
	}
	if v := strings.TrimSpace(p.Task); v != "" {
		body["task"] = v
	}
	if v := strings.TrimSpace(p.HandoffCode); v != "" {
		body["handoff_code"] = v
	}
	if p.Wait {
		body["wait"] = true
	}
	if p.Timeout > 0 {
		body["timeout_sec"] = p.Timeout
	}

	// Hub 开启前可能先让设备重新检测（≤35 秒），再等设备开出会话（≤65 秒）
	httpTimeout := 110 * time.Second
	if p.Wait {
		sec := p.Timeout
		if sec <= 0 {
			sec = 60
		}
		if sec > 180 {
			sec = 180
		}
		httpTimeout = time.Duration(sec+110) * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpTimeout)
	defer cancel()

	var out struct {
		Status          string `json:"status"`
		SessionKey      string `json:"session_key,omitempty"`
		Tool            string `json:"tool,omitempty"`
		DeviceID        string `json:"device_id,omitempty"`
		DeviceName      string `json:"device_name,omitempty"`
		ActualCwd       string `json:"actual_cwd,omitempty"`
		WorktreeCreated bool   `json:"worktree_created,omitempty"`
		Online          bool   `json:"online,omitempty"`
		DecisionCode    string `json:"decision_code,omitempty"`
		Message         string `json:"message,omitempty"`
		ModeNotice      string `json:"mode_notice,omitempty"`
		Reclaimable     []any  `json:"reclaimable,omitempty"`
	}
	if err := client.New(httpTimeout).Do(ctx, "POST", "/agent/sessions/start", body, &out); err != nil {
		return err
	}
	if p.AsJSON {
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if out.Message != "" {
		fmt.Println(out.Message)
	}
	if out.Status == "pending_approval" {
		return nil
	}
	if out.SessionKey != "" {
		fmt.Printf("session_key: %s\n", out.SessionKey)
	}
	if out.ActualCwd != "" {
		fmt.Printf("cwd: %s\n", out.ActualCwd)
	}
	if p.Wait {
		if out.Online {
			fmt.Println("online: true")
		} else {
			fmt.Println("online: false（等待上线超时，会话可能仍在启动中）")
		}
	}
	return nil
}

func runRelayTakeover(code, sessionFlag string) error {
	detected, hostTool := detectSession()
	key, caller, err := resolveRoleTarget(sessionFlag, detected, hostTool, "ks takeover --handoff")
	if err != nil {
		return err
	}
	if key == "" {
		if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" && (hostTool == "" || hostTool == "agy") {
			key = "agy:" + cid
		}
	}
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Antigravity / Claude Code / Codex / DSH 对话里运行，或用 --session tool:id 指定")
	}
	convID := ""
	tool := ""
	if i := strings.IndexByte(key, ':'); i > 0 {
		tool = key[:i]
		convID = key[i+1:]
	}
	if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" && convID == "" && tool == "agy" {
		convID = cid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Prompt      string `json:"prompt"`
		Message     string `json:"message"`
		StandbyHint bool   `json:"standby_hint"`
	}
	body := map[string]any{
		"session_key": key,
		"conv_id":     convID,
		"tool":        tool,
	}
	if caller != "" {
		body["caller_session"] = caller
	}
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/relay/"+url.PathEscape(code)+"/takeover", body, &out); err != nil {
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

func resolveRelaySession(flagVal string) string {
	if key := currentSession(flagVal); key != "" {
		return key
	}
	if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" {
		return protocol.SessionKey(protocol.ToolAgy, cid)
	}
	return ""
}

// runSessionDevices 实现 ks session devices：列出各设备上哪些工具现在能开、用什么方式、为什么不能开。
func runSessionDevices(args []string) error {
	fs := flag.NewFlagSet("session devices", flag.ContinueOnError)
	session := fs.String("session", "", "调用方会话键（AI 会话自动识别，本机终端用户可省）")
	asJSON := fs.Bool("json", false, "输出原始 JSON")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	body := map[string]any{}
	if key := currentSession(*session); key != "" {
		body["session_key"] = key
	}
	var out struct {
		Devices []struct {
			Device string `json:"device"`
			Online bool   `json:"online"`
			Mine   bool   `json:"pm_device"`
			Tools  []struct {
				Tool   string `json:"tool"`
				Ready  bool   `json:"ready"`
				Launch string `json:"launch"`
				Reason string `json:"reason"`
			} `json:"tools"`
		} `json:"devices"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := client.New(20*time.Second).Do(ctx, "POST", "/agent/sessions/devices", body, &out); err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	launchName := map[string]string{"rex": "Rex 终端", "exec": "后台 exec", "acp": "后台 ACP"}
	for _, d := range out.Devices {
		state := "在线"
		if !d.Online {
			state = "离线"
		}
		mark := ""
		if d.Mine {
			mark = "（主调度所在设备，不指定 --device 时默认开在这里）"
		}
		fmt.Printf("%s  %s%s\n", d.Device, state, mark)
		for _, t := range d.Tools {
			if t.Ready {
				fmt.Printf("  %-7s 能开 · %s\n", t.Tool, launchName[t.Launch])
			} else {
				fmt.Printf("  %-7s 不能开 · %s\n", t.Tool, t.Reason)
			}
		}
	}
	return nil
}
