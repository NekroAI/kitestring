package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/writing"
)

// runRole：ks role <身份>——声明当前会话的身份（R-82、R-190）。标识、中文名、英文简写和别称都认：
// ks role aide / 主助理 / 参谋、ks role pm / 主调度 / "接管 PM"；旧标识 pm / dev / advisor / reviewer 不变。成功后打印身份提示词，Agent 立即按它工作；
// 会话恢复或压缩上下文后，daemon 会通过 hook 再补发一次。
func runRole(args []string) error {
	fs := flag.NewFlagSet("role", flag.ContinueOnError)
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	name := fs.String("name", "", "顺带给本会话起名（R-416，20 字以内）：别的会话按名字认你，ks team tell --to 也能填名字；不写时用默认名「目录名-工具」")
	note := fs.String("note", "", "顺带写一句说明（R-416，40 字以内）：在做什么、负责哪块")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法：ks role <%s|lite|none> [--name 名字] [--note 一句说明]（也认中文名和别称，如 主助理、参谋、主调度；lite 是轻接入）", strings.Join(roles.All, "|"))
	}
	role, ok := roles.Resolve(strings.Join(fs.Args(), " "))
	if !ok {
		var b strings.Builder
		for _, r := range roles.All {
			b.WriteString("\n  ks role " + r + "  " + roles.AliasLine(r))
		}
		b.WriteString("\n  ks role " + roles.Lite + "  " + roles.AliasLine(roles.Lite) + "（轻接入：不担任身份，只用服务）")
		return fmt.Errorf("未知身份 %q，可选（后面是也认的叫法）：%s\n清除身份用 none", strings.Join(fs.Args(), " "), b.String())
	}
	detected, hostTool := detectSession()
	key, caller, err := resolveRoleTarget(*session, detected, hostTool, "ks role")
	if err != nil {
		return err
	}
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex / Antigravity 的对话里运行，或用 --session tool:id 指定")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := client.New(20 * time.Second)
	var out struct {
		Label   string   `json:"label"`
		Prompt  string   `json:"prompt"`
		Demoted []string `json:"demoted"`
		Handoff bool     `json:"handoff"`
	}
	body := map[string]any{"session_key": key, "role": role, "source": "cli"}
	if caller != "" {
		body["caller_session"] = caller
	}
	for k, v := range setFlags(fs, map[string]*string{"name": name, "note": note}) {
		body[k] = v
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", body, &out); err != nil {
		return err
	}
	if role == "" {
		if strings.TrimSpace(out.Prompt) != "" {
			fmt.Print(out.Prompt)
		} else {
			fmt.Println("[Kitestring] 已清除本会话的身份，回到普通会话。")
		}
		return nil
	}
	if out.Handoff {
		fmt.Printf("[Kitestring] 已接任%s：上一任写的交接附在下面，上一任已自动交出身份。\n", roles.Display(role))
	} else if len(out.Demoted) > 0 {
		fmt.Printf("[Kitestring] 已接任%s：原来的%s会话（%s）已交出身份（不再被唤醒），并已收到通知。\n", roles.Display(role), roles.Name(role), strings.Join(out.Demoted, "、"))
	}
	fmt.Print(out.Prompt)
	// DSH 的等待由 Host 插件负责，身份提示词里关于 ks wait 的说法要当场盖掉，避免模型照着挂起来。
	if strings.HasPrefix(key, "dsh:") {
		fmt.Print("\n[Kitestring] 你在 DeepSeek Harness（DSH）中：这一轮结束后纸鸢插件会自动保持待命，并在用户答复、验收或派工时于同一会话唤醒你。不要运行 ks wait，也不要为了等用户而让回合不结束；上面关于 ks wait 的说明按这条执行。\n")
	} else if strings.HasPrefix(key, "agy:") {
		fmt.Print("\n[Kitestring] 你在 Google Antigravity（agy）中：如终端开启沙箱，运行 ks role / ks wait / ks secret run / ks team 等需连本机 daemon 的 CLI 命令请带 BypassSandbox=true；挂起待命请用 run_command（WaitMsBeforeAsync=500, BypassSandbox=true）运行 ks wait，然后结束本轮。\n")
		fmt.Print("\n" + protocol.AgySafetyRules)
	}
	return nil
}

// setFlags 取出命令行里明确写了的那几个字符串参数（写了空字符串也算：清除说明）。
func setFlags(fs *flag.FlagSet, flags map[string]*string) map[string]string {
	out := map[string]string{}
	fs.Visit(func(f *flag.Flag) {
		if p, ok := flags[f.Name]; ok {
			out[f.Name] = *p
		}
	})
	return out
}

// runSession：ks session name <名字> [--note 一句说明]——任务换了时改本会话的名字和说明（R-416）；
// ks session 不带参数打印本会话现在的名字和说明；ks session start 跨设备后台开启新会话（R-627）。
func runSession(args []string) error {
	if len(args) > 0 && args[0] == "start" {
		return runSessionStart(args[1:])
	}
	if len(args) > 0 && args[0] == "stop" {
		return runSessionStop(args[1:])
	}
	if len(args) > 0 && args[0] == "compact" {
		return runSessionCompact(args[1:])
	}
	if len(args) > 0 && args[0] == "mute" {
		return runSessionMute(args[1:])
	}
	if len(args) > 0 && args[0] == "devices" {
		return runSessionDevices(args[1:])
	}
	if len(args) > 0 && args[0] == "backfill" {
		return runSessionBackfill(args[1:])
	}
	fs := flag.NewFlagSet("session", flag.ContinueOnError)
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	note := fs.String("note", "", "一句说明（40 字以内）；写空字符串清除")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	usage := fmt.Errorf("用法：ks session name <名字> [--note 一句说明]（名字 20 字以内、不含冒号、不和身份同名；本项目已有同名的会话时自动加后缀 -2）\n      ks session name --note <一句说明>（只改说明）\n      ks session devices（各设备上哪些工具现在能开、用什么方式）\n      ks session start [--role 身份] [--tool agy|codex|claude] [--device 设备] [--project 项目] [--cwd 目录] [--worktree] [--model 模型] [--mode 模式] [--task 任务说明] [--handoff H-x] [--wait] [--timeout 60] [--json]\n      ks session stop <会话名或会话键> [--reason 理由] [--force] [--confirm]（主调度、主助理；--self 可由任意身份结束自己）\n      ks session mute <会话名或会话键> --reason <理由> | --off（暂停无进展提醒，仅主调度、主助理）\n      ks session backfill --session <tool:id> [--transcript 路径] [--from RFC3339] [--to RFC3339] [--phases final,commentary] [--apply] [--db 路径] [--json]（默认预演，安全幂等回补历史缺失消息）\n      ks session（看本会话现在的名字和说明）")
	if fs.NArg() > 0 && fs.Arg(0) != "name" {
		return usage
	}
	key := currentSession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex 的对话里运行，或用 --session tool:id 指定")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := client.New(20 * time.Second)
	if fs.NArg() == 0 {
		var x struct {
			Key  string `json:"session_key"`
			Name string `json:"name"`
			Note string `json:"note"`
		}
		if err := c.Do(ctx, "GET", "/agent/sessions/name?"+url.Values{"session_key": {key}}.Encode(), nil, &x); err != nil {
			return err
		}
		line := "本会话 " + x.Key + " 名「" + x.Name + "」"
		if x.Note != "" {
			line += "，说明：" + x.Note
		}
		fmt.Println(line + "。改名用 ks session name <名字> [--note 一句说明]。")
		return nil
	}
	body := map[string]any{"session_key": key}
	if n := strings.TrimSpace(strings.Join(fs.Args()[1:], " ")); n != "" {
		body["name"] = n
	}
	for k, v := range setFlags(fs, map[string]*string{"note": note}) {
		body[k] = v
	}
	if len(body) == 1 {
		return usage
	}
	var out struct {
		Message string `json:"message"`
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/name", body, &out); err != nil {
		return err
	}
	fmt.Println(out.Message)
	return nil
}

func agySession() string {
	cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID"))
	if cid == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var res struct {
		SessionKey string `json:"session_key"`
	}
	if err := client.New(500*time.Millisecond).Do(ctx, "GET", "/session?"+url.Values{"agy_cid": {cid}}.Encode(), nil, &res); err == nil && res.SessionKey != "" {
		return res.SessionKey
	}
	return protocol.SessionKey(protocol.ToolAgy, cid)
}

// detectSession 自动识别 ks 命令所在的对话与进程树宿主工具（R-643）：
// 优先 DSH，再按 ppid（及 agy_cid）向 daemon 查询，最后在宿主工具隔离下用环境变量兜底。
func detectSession() (key, hostTool string) {
	// 在 DSH 的 shell 里：直接认 DSH 根会话。按父进程找会认到启动 DSH 的那个 Claude Code（R-251）。
	if k, _ := dshSession(); k != "" {
		return k, protocol.ToolDSH
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	q := url.Values{"ppid": {strconv.Itoa(os.Getppid())}}
	if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" {
		q.Set("agy_cid", cid)
	}
	var res struct {
		SessionKey string `json:"session_key"`
		HostTool   string `json:"host_tool"`
	}
	if err := client.New(5*time.Second).Do(ctx, "GET", "/session?"+q.Encode(), nil, &res); err == nil {
		if res.SessionKey != "" {
			return res.SessionKey, res.HostTool
		}
		return cliSessionForTool("", res.HostTool), res.HostTool
	}
	return cliSession(""), ""
}

// resolveRoleTarget 校验 ks role / ks takeover --handoff 的目标会话（R-643）：
// 一个会话运行 ks role 只能改自己的身份，不能用 --session 冒用或修改别的会话。
func resolveRoleTarget(flagVal, detected, hostTool, cmdName string) (key, caller string, err error) {
	flagVal = strings.TrimSpace(flagVal)
	detected = strings.TrimSpace(detected)
	hostTool = strings.TrimSpace(hostTool)
	if detected != "" && flagVal != "" && flagVal != detected {
		return "", "", fmt.Errorf("--session %s 与自动识别的当前会话 %s 不一致：%s 只能修改当前会话自己的身份，不能冒用或修改别的会话", flagVal, detected, cmdName)
	}
	if detected == "" && flagVal != "" && hostTool != "" {
		if flagTool, _, ok := strings.Cut(flagVal, ":"); ok && flagTool != "" && flagTool != hostTool {
			return "", "", fmt.Errorf("--session %s 与当前所在工具（%s）不一致：%s 只能修改当前会话自己的身份，不能跨工具修改别的会话", flagVal, hostTool, cmdName)
		}
	}
	if detected != "" {
		return detected, detected, nil
	}
	if flagVal != "" {
		return flagVal, "", nil
	}
	return "", "", nil
}

// currentSession 识别 ks 命令所在的对话：--session 优先；其次按 Antigravity 对话 ID 或父进程向 daemon 查询；
// 最后用各自注入的环境变量兜底。
func currentSession(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	key, _ := detectSession()
	return key
}

// resolveTellSender 定 ks team tell 的发送方（R-248）：自动识别成功时以识别结果为准，--session 与它不一致就拒绝（防冒用）；
// 识别不到（如 Codex 会话没认出来）时才接受 --session，claimed = true 让 hub 校验它是没结束的会话并在返回里注明。
func resolveTellSender(flagVal, detected, agent string) (key, ag string, claimed bool, err error) {
	switch {
	case detected != "" && flagVal != "" && flagVal != detected:
		return "", "", false, fmt.Errorf("--session %s 与自动识别的当前会话 %s 不一致：发送方只认当前对话，不能冒用别的会话；要点名收件会话请用 --to-session tool:id，或 --to 按身份发", flagVal, detected)
	case detected != "":
		return detected, agent, false, nil
	case flagVal != "":
		return flagVal, "", true, nil
	}
	return "", "", false, nil
}

// currentTeller 识别 ks team tell 所在的对话和发消息的子任务（R-191）：按父进程找到会话，
// 再取这个会话最近一条 ks team tell 命令是哪个子任务发的（主线程发的为空）。认不出时退回宿主工具隔离后的环境变量。
func currentTeller() (key, agent string) {
	if key, agent := dshSession(); key != "" {
		return key, agent // DSH：子代理发的消息带子代理会话 ID（R-251）
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	q := url.Values{"ppid": {strconv.Itoa(os.Getppid())}, "tell": {"1"}}
	if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" {
		q.Set("agy_cid", cid)
	}
	var res struct {
		SessionKey string `json:"session_key"`
		AgentID    string `json:"agent_id"`
		HostTool   string `json:"host_tool"`
	}
	if err := client.New(5*time.Second).Do(ctx, "GET", "/session?"+q.Encode(), nil, &res); err == nil {
		if res.SessionKey != "" {
			return res.SessionKey, res.AgentID
		}
		return cliSessionForTool("", res.HostTool), ""
	}
	return cliSession(""), ""
}

// runBrief：ks brief [--body <简报> | <简报>]——PM 写给用户的简报，显示在工作台顶部（R-113 / R-476）；传空字符串清除。
func runBrief(args []string) error {
	fs := flag.NewFlagSet("brief", flag.ContinueOnError)
	setFlagUsage(fs, "ks brief [--headline <一句话结论>] [--look <要先看的一条>]... [--body <简报>] [<简报>]（传空字符串清除）")
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	headline := fs.String("headline", "", "一句话结论（建议 40 字以内）：工作台常驻条上只显示它")
	var look stringList
	fs.Var(&look, "look", "要用户先看的一条（建议最多 3 条，可重复）")
	bodyFlag := fs.String("body", "", "简报正文（与位置参数等价，传空字符串清除，R-476）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if err := onlyFlags(fs, "ks brief", "headline", "look", "body"); err != nil {
		return err
	}
	text, provided, err := resolveBodyText(fs, *bodyFlag, fs.Args())
	if err != nil {
		return err
	}
	if !provided {
		return fmt.Errorf("用法：ks brief [--headline 一句话结论] [--look 要先看的一条]... [--body <简报>] [<简报：一段话（建议 200 字以内），先结论，提到需求写编号>]（传空字符串清除）")
	}
	key := currentSession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex 的对话里运行，或用 --session tool:id 指定")
	}
	return agentCall("POST", "/agent/brief", map[string]any{"session_key": key, "text": text, "headline": *headline, "look": []string(look)})
}

// runMorning：主助理写离开期间小结（R-165 / R-476）；ks morning 是旧名，保留别名。
//
//	ks away [--body <总述> | <总述>]                          写总述（传空字符串清除）
//	ks away advise <R-x> <pass|return|clear> [--body <理由> | <理由>]   给待验收的需求写验收建议
//	ks away status | report [A-x]               暂时离开的状态 / 时段报告（R-210）
//	ks away escalate <D-x> --reason 理由         主助理把拿不准的待答复决策推给用户（R-210）
func runMorning(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "status", "report":
			return runAwayReport(args)
		case "escalate":
			return runEscalate(args[1:])
		}
	}
	fs := flag.NewFlagSet("away", flag.ContinueOnError)
	setFlagUsage(fs, "ks away [--headline <一句话结论>] [--look <要先看的一条>]... [--body <总述>] [<总述>]（传空字符串清除）\n      ks away advise <R-x> <pass|return|clear> [--body <理由>] [<理由>]\n      ks away status | ks away report [A-x]\n      ks away escalate <D-x> --reason <理由>")
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	headline := fs.String("headline", "", "一句话结论（建议 40 字以内）：工作台常驻条上只显示它；不传则不改")
	var look stringList
	fs.Var(&look, "look", "要用户先看的一条（建议最多 3 条，可重复）；不传则不改")
	bodyFlag := fs.String("body", "", "总述正文或 advise 理由，与位置参数等价（R-476）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if err := onlyFlags(fs, "ks away", "headline", "look", "body"); err != nil {
		return err
	}
	usage := fmt.Errorf("用法：ks away [--headline 一句话结论] [--look 要先看的一条]... [--body <总述>] [<总述：一段话（建议 200 字以内），先结论，提到需求写编号>]（传空字符串清除）\n      ks away advise <R-x> <pass|return|clear> [--body <理由>] [<理由>]\n      ks away status | ks away report [A-x]\n      ks away escalate <D-x> --reason 理由")
	bodySet := flagVisited(fs, "body")
	if fs.NArg() < 1 && !bodySet && *headline == "" && len(look) == 0 {
		return usage
	}
	key := currentSession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex 的对话里运行，或用 --session tool:id 指定")
	}
	body := map[string]any{"session_key": key}
	if *headline != "" {
		body["headline"] = *headline
	}
	if len(look) > 0 {
		body["look"] = []string(look)
	}
	a := fs.Args()
	if len(a) > 0 && a[0] == "advise" {
		if len(a) < 3 {
			return usage
		}
		reasonText, _, err := resolveBodyText(fs, *bodyFlag, a[3:])
		if err != nil {
			return err
		}
		body["advice"] = []map[string]any{{"requirement": a[1], "verdict": a[2], "reason": reasonText}}
	} else {
		text, provided, err := resolveBodyText(fs, *bodyFlag, a)
		if err != nil {
			return err
		}
		if provided {
			body["text"] = text
		}
	}
	return agentCall("POST", "/agent/morning", body)
}

// runTeam：ks team——列出本项目的 PM 与开发会话（R-86）。
func runTeam(args []string) error {
	fs := flag.NewFlagSet("team", flag.ContinueOnError)
	setFlagUsage(fs, "ks team\n      ks team sessions [--role <身份|none>] [--all-projects] [--all] [--json]\n      ks team tell [--body <要说的话>] [<要说的话>] [--to <身份|会话名|会话键>] [--to-session tool:id] [--req R-x] [--reply M-x] [--project <项目>] [--fyi]\n      ks team broadcast [--body <要说的话>] [<要说的话>] [--role dev,reviewer] [--req R-x] [--fyi]\n      ks team sent [M-x] [--json]\n      ks team recommend <数量> --reason <理由> [--tool agy|codex|claude] [--device <设备>] [--work ...] [--duration ...] [--minutes N]")
	session := fs.String("session", "", "会话键（tool:session_id）：仅 指定当前会话；tell 里只在自动识别不到时才接受，识别得到而与它不一致会被拒绝（防冒用，R-248），点名收件会话用 --to-session")
	toSession := fs.String("to-session", "", "tell：点名收件会话键（tool:id），须是本项目没结束、有身份的会话；本项目有多个顾问 / 评审时用它指定，不填则发给最近活跃的那个")
	reason := fs.String("reason", "", "recommend / need：为什么要开 Dev 会话（为什么要并行、为什么子任务不合适）")
	work := fs.String("work", "", "recommend：开了做什么（需求编号）")
	duration := fs.String("duration", "", "recommend：预计用多久")
	minutes := fs.Int("minutes", 0, "recommend：批准时限（分钟），默认用设置里的（30）")
	recTool := fs.String("tool", "", "recommend：推荐工具（建议显式写明 agy / codex / claude；不填时优先选目标设备可自动开启的工具）")
	recModel := fs.String("model", "", "recommend：建议模型")
	recDevice := fs.String("device", "", "recommend：目标设备名称或 ID（不填默认主调度所在设备）")
	req := fs.String("req", "", "tell：相关需求编号（如 R-12）")
	to := fs.String("to", "", "tell：收件身份 aide（主助理）| pm（主调度，默认）| reviewer（评审）| advisor（顾问）| dev（开发）| lite（轻接入），也认中文名和别称；也可填会话名（ks team sessions 里「」中的名字，R-416）或会话键 tool:id（没有身份的会话也行）")
	reply := fs.String("reply", "", "tell：回复收到的团队消息（填它的编号 M-x，也认旧写法 D-x），回复会送回发消息的一方")
	role := fs.String("role", "", "sessions：只看某个身份（aide / advisor / reviewer / pm / dev，也认中文名和别称）；none 只看无身份的会话。broadcast：只发给这些身份，逗号分隔（如 dev,reviewer）")
	allProjects := fs.Bool("all-projects", false, "sessions：列所有项目的会话（不只本项目）")
	all := fs.Bool("all", false, "sessions：也列已结束的会话（最近活跃的 50 个）")
	asJSON := fs.Bool("json", false, "sessions / tell / broadcast / sent：输出原始 JSON")
	project := fs.String("project", "", "tell：发给其他项目的会话（项目名或项目 ID，R-379）；只有主调度、主助理能发，--to 按对方项目的身份（也可填 lite 轻接入）或会话键寻址")
	fyi := fs.Bool("fyi", false, "tell / broadcast：只告知（R-227）——对方不必动手，不唤醒它挂着的 ks wait，等它下次因别的事被唤醒或用户发消息时一并带上；默认要对方动手（提问、求裁定、指派、回复），立刻唤醒。部署 / 重启、进展通报用 --fyi")
	bodyFlag := fs.String("body", "", "tell / broadcast：消息正文，与位置参数等价（R-476）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	teamFlags := map[string][]string{
		"tell":      {"to-session", "req", "to", "reply", "json", "fyi", "project", "body"},
		"broadcast": {"role", "req", "json", "fyi", "body"},
		"sent":      {"json"},
		"sessions":  {"role", "all-projects", "all", "json"},
		"recommend": {"reason", "work", "duration", "minutes", "role", "tool", "model", "device"},
		"need":      {"reason"},
	}
	teamSub := ""
	if fs.NArg() > 0 {
		teamSub = fs.Arg(0)
	}
	if allowed, known := teamFlags[teamSub]; known {
		if err := onlyFlags(fs, "ks team "+teamSub, allowed...); err != nil {
			return err
		}
	} else if err := onlyFlags(fs, "ks team"); err != nil {
		return err
	}
	tell := fs.NArg() > 0 && fs.Arg(0) == "tell"
	broadcast := fs.NArg() > 0 && fs.Arg(0) == "broadcast"
	sent := fs.NArg() > 0 && fs.Arg(0) == "sent"
	key, agent := *session, ""
	claimed := false
	if tell || broadcast || sent {
		// 发送方只认识别到的当前会话（R-248）；查自己发过的消息也一样，不能看别的会话的

		dk, da := currentTeller()
		var err error
		if key, agent, claimed, err = resolveTellSender(*session, dk, da); err != nil {
			return err
		}
	} else {
		key = currentSession(key)
	}
	if fs.NArg() > 0 && fs.Arg(0) == "sessions" {
		// ks team sessions [--role ..] [--all-projects] [--all]：在线会话列表（R-249），与 MCP team_sessions 同一接口、同一段输出
		if key == "" && !*allProjects {
			return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex 的对话里运行，或用 --session tool:id 指定；要看所有项目的会话加 --all-projects")
		}
		return runTeamSessions(key, *role, *allProjects, *all, *asJSON)
	}
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex 的对话里运行，或用 --session tool:id 指定")
	}
	if fs.NArg() > 0 && fs.Arg(0) == "recommend" {
		// ks team recommend <数量> --reason ... [--work ...] [--duration ...] [--minutes N]：推荐开 Dev 会话，用户限时批准（R-169）
		n, err := strconv.Atoi(fs.Arg(1))
		if fs.NArg() < 2 || err != nil || n < 1 || *reason == "" {
			return fmt.Errorf("用法：ks team recommend <数量> --reason <为什么要开> [--work <做什么>] [--duration <预计多久>] [--minutes <批准时限>]")
		}
		body := map[string]any{"session_key": key, "count": n, "reason": *reason}
		if *work != "" {
			body["work"] = *work
		}
		if *duration != "" {
			body["duration"] = *duration
		}
		if *minutes > 0 {
			body["minutes"] = *minutes
		}
		if *role != "" {
			body["role"] = *role
		}
		if *recTool != "" {
			body["tool"] = *recTool
		}
		if *recModel != "" {
			body["model"] = *recModel
		}
		if *recDevice != "" {
			body["device"] = *recDevice
		}
		return agentCall("POST", "/agent/team/recommend", body)
	}
	if fs.NArg() > 0 && fs.Arg(0) == "need" {
		// ks team need <数量> --reason ...：旧名，等同 recommend（R-87 → R-169）；数量 0 撤回推荐
		n, err := strconv.Atoi(fs.Arg(1))
		if fs.NArg() < 2 || err != nil || (n > 0 && *reason == "") {
			return fmt.Errorf("用法：ks team need <数量> --reason <为什么要开>（旧名，等同 ks team recommend；数量填 0 撤回推荐）")
		}
		return agentCall("POST", "/agent/team/need", map[string]any{"session_key": key, "count": n, "reason": *reason})
	}
	if broadcast {
		// ks team broadcast [--body <文字> | <文字>] [--role dev,reviewer] [--req R-x] [--fyi]：项目内广播（R-249），与 MCP team_broadcast 同一接口
		text, _, err := resolveBodyText(fs, *bodyFlag, fs.Args()[1:])
		if err != nil {
			return err
		}
		if text == "" {
			return fmt.Errorf("用法：ks team broadcast [--body <要说的话>] [<要说的话>] [--role dev,reviewer] [--req R-x] [--fyi]\n「要动手」的广播只有主调度、主助理能发；只是告知加 --fyi（任何会话都能发）。消息只做通知：编号加一句话（%d 字以内），细节先写进 ks req comment", writing.MessageMax)
		}
		body := map[string]any{"session_key": key, "text": text}
		for k, v := range map[string]string{"requirement": *req, "roles": *role, "agent_id": agent} {
			if v != "" {
				body[k] = v
			}
		}
		if *fyi {
			body["fyi"] = true
		}
		if claimed {
			body["session_claimed"] = true
		}
		return printMessage("POST", "/agent/team/broadcast", body, *asJSON)
	}
	if sent {
		// ks team sent [M-x]：查自己最近发的团队消息现在的送达状态（R-249），与 MCP team_sent 同一段输出
		q := url.Values{"session_key": {key}}
		if fs.NArg() > 1 {
			q.Set("ref", fs.Arg(1))
		}
		return printText("/agent/team/sent?"+q.Encode(), *asJSON)
	}
	if tell {
		// ks team tell [--body <文字> | <文字>] [--to aide|pm|reviewer] [--reply M-x] [--req R-x] [--project 项目]：按身份给本项目的团队成员发消息，
		// 或回复收到的团队消息；主调度 / 主助理加 --project 发给其他项目的会话（R-379）；只送给 Agent、不进用户收件箱（R-135 / R-191）
		posArgs := fs.Args()[1:]
		lead := ""
		if len(posArgs) >= 2 && *to == "" && *toSession == "" && *reply == "" && *project == "" && !flagVisited(fs, "body") {
			// R-732：没写 --to / --to-session / --reply 时，第一个参数可能是收件人（会话键或会话名）；是否认由 hub 查本项目的在线会话决定，不是就原样当正文
			lead, posArgs = posArgs[0], posArgs[1:]
		}
		text, _, err := resolveBodyText(fs, *bodyFlag, posArgs)
		if err != nil {
			return err
		}
		if text == "" {
			return fmt.Errorf("用法：ks team tell [--body <要说的话>] [<要说的话>] [--to aide|pm|reviewer|advisor|会话名|会话键] [--req R-x]\n      ks team tell <会话名|会话键> <要说的话>（没写 --to 时，第一个参数是本项目在线会话的名字或会话键就当作收件人）\n      ks team tell --project <项目名> --to <身份或会话键> [--body <要说的话>] [<要说的话>]（只有主调度、主助理能跨项目发）\n      ks team tell --reply M-x [--body <回复>] [<回复>]\n消息只做通知：编号加一句话（%d 字以内），细节先写进 ks req comment", writing.MessageMax)
		}
		body := map[string]any{"session_key": key, "text": text}
		for k, v := range map[string]string{"lead": lead, "requirement": *req, "to": *to, "to_session": *toSession, "reply_to": *reply, "project": *project, "agent_id": agent} {
			if v != "" {
				body[k] = v
			}
		}
		if *fyi {
			body["fyi"] = true
		}
		if claimed {
			body["session_claimed"] = true
		}
		return printMessage("POST", "/agent/team/tell", body, *asJSON)
	}
	return agentCall("GET", "/agent/team?"+url.Values{"session_key": {key}}.Encode(), nil)
}

// printMessage 调用接口并打印返回里的 message（ks team tell / broadcast：与 MCP 同一段文字，含逐个收件人的送达状态）；asJSON 打印原始结果。
func printMessage(method, path string, body any, asJSON bool) error {
	if asJSON {
		return agentCall(method, path, body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Message string `json:"message"`
	}
	if err := client.New(20*time.Second).Do(ctx, method, path, body, &out); err != nil {
		return err
	}
	fmt.Println(out.Message)
	return nil
}

// printText 调用 GET 接口并打印返回里的 text；asJSON 打印原始结果。
func printText(path string, asJSON bool) error {
	if asJSON {
		return agentCall("GET", path, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Text string `json:"text"`
	}
	if err := client.New(20*time.Second).Do(ctx, "GET", path, nil, &out); err != nil {
		return err
	}
	fmt.Println(out.Text)
	return nil
}

// teamSessionsPath 是在线会话列表的接口地址（ks team sessions 与 MCP team_sessions 共用参数）。
func teamSessionsPath(key, role string, allProjects, all bool) string {
	q := url.Values{}
	if key != "" {
		q.Set("session_key", key)
	}
	if role != "" {
		q.Set("role", role)
	}
	if allProjects {
		q.Set("all_projects", "true")
	}
	if all {
		q.Set("all", "true")
	}
	return "/agent/team/sessions?" + q.Encode()
}

// runTeamSessions 打印在线会话列表：默认打印 hub 写好的那段文字（与 MCP team_sessions 相同），--json 打印原始结果。
func runTeamSessions(key, role string, allProjects, all, asJSON bool) error {
	path := teamSessionsPath(key, role, allProjects, all)
	if asJSON {
		return agentCall("GET", path, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Text string `json:"text"`
	}
	if err := client.New(20*time.Second).Do(ctx, "GET", path, nil, &out); err != nil {
		return err
	}
	fmt.Println(out.Text)
	return nil
}

// runAwayReport：ks away status —— 用户是否暂时离开、离开多久、主助理处理几件、推送几条；
// ks away report [A-x] —— 离开时段报告（默认最近一次）：替用户定了什么、放行了什么、交付了什么、还在等用户的、用户在各设备上处理了什么（R-210）。
func runAwayReport(args []string) error {
	sub := args[0]
	fs := flag.NewFlagSet("away "+sub, flag.ContinueOnError)
	if sub == "report" {
		setFlagUsage(fs, "ks away report [A-x] [--session tool:id]")
	} else {
		setFlagUsage(fs, "ks away status [--session tool:id]（无位置参数）")
	}
	_ = fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	if err := parseAnywhere(fs, args[1:]); err != nil {
		return err
	}
	if err := onlyFlags(fs, "ks away "+sub); err != nil {
		return err
	}
	if sub == "status" && fs.NArg() > 0 {
		return fmt.Errorf("ks away status 不接受位置参数 %q", strings.Join(fs.Args(), " "))
	}
	if sub == "report" && fs.NArg() > 1 {
		return fmt.Errorf("用法：ks away report [A-x]")
	}
	path := "/agent/away"
	if sub == "report" && fs.NArg() == 1 {
		path += "?ref=" + url.QueryEscape(fs.Arg(0))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out struct {
		Status json.RawMessage `json:"status"`
		Report json.RawMessage `json:"report"`
	}
	if err := client.New(20*time.Second).Do(ctx, "GET", path, nil, &out); err != nil {
		return err
	}
	raw := out.Status
	if sub == "report" {
		if len(out.Report) == 0 || string(out.Report) == "null" {
			return fmt.Errorf("用户还没有点过「暂时离开」，没有时段报告")
		}
		raw = out.Report
	}
	var v any
	_ = json.Unmarshal(raw, &v)
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
	return nil
}

// runEscalate：ks away escalate D-x --reason 理由——主助理把拿不准、要用户尽快看的待答复决策推给用户（R-210）。
func runEscalate(args []string) error {
	fs := flag.NewFlagSet("away escalate", flag.ContinueOnError)
	setFlagUsage(fs, "ks away escalate <D-x> --reason <一句话理由> [--session tool:id]")
	session := fs.String("session", "", "会话键（tool:session_id）；默认自动识别当前对话")
	reason := fs.String("reason", "", "一句话：为什么要用户尽快看（必填）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if err := onlyFlags(fs, "ks away escalate", "reason"); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法：ks away escalate <D-x> --reason 理由")
	}
	key := currentSession(*session)
	if key == "" {
		return fmt.Errorf("认不出当前会话：请在 Claude Code / Codex 的对话里运行，或用 --session tool:id 指定")
	}
	return agentCall("POST", "/agent/away/escalate", map[string]any{"session_key": key, "decision": fs.Arg(0), "reason": *reason})
}
