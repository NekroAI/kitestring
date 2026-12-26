// ks 是 Kitestring 的单二进制入口，按子命令承担 hub / daemon / hook / mcp 等角色（见 docs/decisions.md D12）。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/hookcli"
	"github.com/NekroAI/kitestring/internal/hub"
	"github.com/NekroAI/kitestring/internal/mcpserver"
	"github.com/NekroAI/kitestring/internal/store"
	"github.com/NekroAI/kitestring/internal/version"
	"github.com/NekroAI/kitestring/web"
)

const usage = `纸鸢 Kitestring —— 多设备、多 agent 的个人驾驶舱

用法：ks <命令> [参数]

服务端：
  hub [serve]            启动 Hub（--addr 监听地址，默认 0.0.0.0:7310；--files-dir 附件目录，默认数据库旁的 files）
  hub passwd             设置 Web 登录密码
  hub device-add <名称>  新增设备并打印设备 token
  hub device-revoke <名称>  吊销设备（token 立即失效）
  hub device-rm <名称>   删除已吊销的设备（保留历史，名称可重新使用）
  hub openapi            输出 OpenAPI 文档（前端生成类型用）

设备端：
  login --hub <地址> --token <token>   保存 Hub 地址与设备 token
  daemon                 启动设备常驻进程
  status                 查看本机 daemon 状态（含 Hub 对外地址）
  install / uninstall [claude|codex|agy|dsh|daemon|hub]
                         不带目标时接入或移除全部设备端组件（Claude Code / Codex / Antigravity / DSH / daemon；未装 DSH 时自动跳过）；指定目标名或 --<目标> 时只处理所选目标（--dsh-profile 指定 DSH 配置，--dry-run 预览，--status 查接入状态）

agent 调用：
  hook <claude|codex|agy> <event>   由 agent 的 hook 调用
  mcp                    stdio MCP server
  req list|get|create|status|evidence ...   需求操作（list 默认一行一条，支持 --active / --status / --all / --json；get 支持 --view status|work 只读精简视图，不传给原完整 JSON；evidence void <证据 id> --reason 作废交错的证据）
  proto check <目录|.html|.zip> [--entry 入口] [--max-mb 20]
                                 交可交互原型之前自检（R-197）：找入口、查大小和文件数、列出引用的外部地址；
                                 原型用 req evidence / decision raise 的 --prototype（决策选项用 --option-prototype）交
  req comment <R-x> [--body <留言> | <留言>] [--image 图] [--blocks 块]   在需求下留言（R-249 / R-476）：细节写这里，消息只放编号加一句话
  req watch <R-x> [--action-only] / req unwatch <R-x> / req watching
                                 订阅需求（R-249）：有变动时收到一句话提醒（自己引起的不通知）；关联或在做的需求默认已订阅，unwatch 可退订；
                                 --action-only 只收要动手的（验收标准被改、评审不通过、关联决策被作答、被退回或受阻）；与 MCP req_watch / req_watching 一致
  req request <R-x> <ready|draft> --reason ...   申请改需求状态（草稿 → 待开始、重新打开已搁置的），用户在审批抽屉里批准后纸鸢直接改
  req assign <R-x> --to <会话|auto>   PM 把需求指派给开发
  req review <R-x> [意见] [--verdict] [--blocks] [--image]   Rev 交审查意见 / 验证结果（不改需求状态）
  commit list|link|ci ...   需求关联的提交与 CI（R-156）：标题末尾写（R-x）的提交自动关联；link 手动关联，ci 上报 CI 结果（只记录，不改仓库）
  secret request|amend|list|run|write ... 凭据（R-295）：request 申请（用户在网页上填值并授权）；amend 申请修改授权；run <编号 S-x> -- <命令> 把值作为这条命令的环境变量运行（命令里写编号，ks secret list 看编号）；
                                 write 写入磁盘（要单独授权）；没有打印明文的命令，不要再让用户在终端里输入凭据（ks secret help 看用法）
  discuss request|list|get|read|wait|send|file ...  访客讨论（R-556）：request 提分享申请（含讨论，用户可改后批准）；read / send 读写讨论消息（这里对外可见，只讨论不执行；ks discuss help 看用法）
  asset push|list|summary|get|review|queue|help ...  资源库（R-351、R-376、R-393、R-701）：push 按 asset.json 推送（素材 id 为主键，推荐填 display.name 与对象格式类别中文名，支持变体 label/note 与 wip→pending 推进，--dry-run 只校验；旧按批次 manifest 推送已废弃）；
                                 重推有变记新版本、未连接 Hub 时排队补传；summary 先看统计、list / get 按 id、类别、批次、状态查（默认最多 50 条，别整表拉 --json；ks asset help 看用法和 asset.json 写法）
  team                   工人池：本项目的 PM 与 Dev 会话（在线状态、上下文、手上的需求）
  team sessions [--role 身份|none] [--all-projects] [--all] [--json]
                                 在线会话列表（R-249）：本项目没结束的会话，按「名字」（身份 · 说明）列出（R-416），带此刻在做什么、身份（没有写「无身份」）、工具（Claude Code / claude-x / Codex 终端 / Codex App / DSH / Antigravity）、
                                 待命 / 运行中 / 空闲 / 已结束、手上的需求、能否立即送达及原因；--all 也列已结束的；与 MCP team_sessions 同一段输出
  team recommend <数量> --reason ... [--work ...] [--duration ...]
                                 PM 推荐开 Dev 会话（用户限时批准，超时视为拒绝；默认用一次性子任务）
  team tell <文字> [--to aide|pm|reviewer|advisor|dev|lite|会话名|会话键] [--to-session tool:id] [--req R-x] [--fyi]
                                 点对点给本项目的团队成员发消息（默认主调度；不进用户收件箱）：设计取舍问主助理（--to aide），交接给顾问用 --to advisor（多个顾问时发给最近活跃的，或 --to-session 点名；没有在线顾问时报错退回）；
                                 --to 也可填会话名（ks team sessions 里「」中的名字，R-416）或会话键（tool:id），没有身份的会话也能收；对方已结束或失联时报错退回；
                                 轻接入的会话也能发、能 --reply 回复，只发本项目；
                                 返回逐个收件人的送达状态：已送达 / 待送达（写明原因，如 Codex 要等用户下次发消息）/ 无法送达；
                                 发送方只认自动识别的当前对话，--session 与之不一致会被拒绝，仅识别不到（如部分 Codex 会话）时才按 --session 认定发送方；
                                 进度和受阻告诉主调度；没有主助理时退回给主调度；交验收时主调度会自动收到通知；
                                 项目没有主调度时不送，返回「本项目当前没有主调度，消息未送达」（不算出错）
                                 --fyi 标明「只告知」（R-227）：对方不必动手，不唤醒它的 ks wait，下次因别的事被唤醒或用户发消息时一并带上；
                                 不标则按要对方动手处理（提问、求裁定、指派、回复），立刻唤醒；部署 / 重启、进展通报用 --fyi
                                 消息只做通知：编号加一句话（120 字以内，超出照常发送并提示），细节先写进 ks req comment
  team tell <会话名|会话键> <文字>   没写 --to 时，第一个参数是本项目在线会话的名字或会话键就当作收件人
  team tell --reply M-x <回复>   回复收到的团队消息，自动送回发消息的一方（子任务发的送到它所属的会话）
  team broadcast <文字> [--role dev,reviewer] [--req R-x] [--fyi]
                                 项目内广播（R-249）：发给本项目没结束的会话（不含你自己和后台任务会话），--role 按身份过滤（none 表示没身份的）；
                                 --fyi 只告知，任何会话都能发；不加是「要动手」，只有主调度、主助理能发；离线的会话跳过；与 MCP team_broadcast 一致
  team sent [M-x]                查你最近发的团队消息（广播算一条）现在的送达状态：已送达（带时间）/ 待送达（原因）/ 无法送达；与 MCP team_sent 一致
  brief [--body <简报> | <简报>]           PM 写给用户的简报，显示在工作台顶部
  away [--body <总述> | <总述>]            Aide 写离开报告的总述（用户回来时工作台顶部先看到；代答、放行、交付由纸鸢自动汇总；旧名 morning 仍可用）
  away advise <R-x> <pass|return|clear> [--body <理由> | <理由>]   Aide 给待验收需求写验收建议，挂在「待处理」的验收卡上
  away status            用户是否暂时离开：离开多久、主助理处理几件、推送几条
  away report [A-x]      离开报告（默认最近一次）：代答了什么、放行、交付、等待用户处理的、用户在各设备上处理了什么
  away escalate <D-x> --reason 理由   Aide 把不确定、要用户尽快看的待答复决策推给用户
  plan list|create|update|get|submit ...   计划：列表（--status / --all / --json）、拆阶段（等用户批准）、查看进度、交阶段小结（只写跨需求的效果和遗留问题）
  decision raise ...     提出决策（同话题多个待拍板事项优先用 --points 打包一次提出）
  decision get <D-x> [--json]   查看本项目单条决策详情与完整答复正文（R-431）
  decision list [--status ...] [--req R-x] [--limit 20] [--json]   列出本项目的决策（按编号倒序，R-431）
  decision withdraw <D-x> --reason 理由 [--replaced-by D-y]   撤回用户还没答复的决策（理由必填；自己提的都能撤，主调度 / 主助理还能撤本项目任一会话提的，原会话还在会收到告知；--replaced-by 的目标须仍待答，已关闭 / 回环会被拒）
  decision answer <D-x> --answer 答复 --reason 理由 --risk low   Aide 在用户的授权窗口内代答（R-163）
  写作规范：证据第一句是结论（40 字以内），再逐条写验收判定；证据超 600 字、决策说明超 400 字时照常保存并提示压缩
  表达块：req evidence / decision raise / plan submit 可加 --blocks 块.json（清单、对比、截图、流程、指标、改动范围、选项、表格），纸鸢统一渲染
  role <aide|pm|dev|advisor|reviewer|lite|none> [--name 名字] [--note 一句说明]   声明本会话的身份（Aide / PM / Dev / Adv / Rev），打印身份提示词；有上一任写好的交接时一并附上，上一任自动交出身份；
                         lite 是轻接入（R-359）：不担任身份，只用决策、凭据等服务，打印几行短说明
                         --name / --note 顺带自报名字（20 字内）和说明（40 字内，R-416），和模型标题分开存；不写用默认名「目录名-工具」
  session name <名字> [--note 一句说明]   任务换了时改本会话的名字和说明（R-416；重名自动加 -2）；ks session 查看现在的名字
  session stop <会话名或会话键> [--reason 理由] [--force] [--confirm] | --self
                         结束会话（R-656 / R-687）：主调度、主助理可结束本项目任意会话，任意身份（含开发）均可加 --self 结束自己；
                         纸鸢开的会话待命或空闲时直接结束，运行中或自退场时默认本轮结束后由后台服务关闭，--force 立即中止；
                         终端里开的会话只送停下提醒（同工作台「停下」）；结束后纸鸢无法重新开启的会话（如 Claude Code）要加 --confirm
  session compact [--focus 阶段结论] [--keep-file 相对路径] [--next-step 后续意图] [--json]
                         按申请压缩当前会话上下文（R-904）：只能为自身申请；仅设备所有者明确开启、项目允许且已验证的托管 agy 1.6.0 ACP 会话受理并在本轮完全空闲后自动执行裸 /compact，其他情况返回手动建议
  session mute <会话名或会话键> --reason <理由> | --off
                         主调度、主助理暂停对这个会话的无进展提醒（R-679）：会话状态一变自动恢复；--off 取消暂停
  help [服务|主题]       不带参数打印本帮助与主题清单；带服务/主题名（decision / secret / asset / ask / wait / role / evidence / blocks / req / handoff / team / plan / away）打印对应按需手册
  takeover <身份> [--tool claude|codex|agy] [--print]
                         交接（R-224）：在项目目录启动新会话并带接任提示，新会话声明身份时自动读到上一任的交接
  handoff [--doing 做到一半的事] [--agreements 口头约定] [--caveats 注意事项] | --file 交接.json|.md
                         交接（R-224、R-245）：没有 handoff_write 工具（MCP 是旧版）时用它写交接，只写纸鸢里没有的三栏；接任时纸鸢自动列出要接手的事
  arrange add <安排> [--until 2h|日期] | list [--all] | revoke N-x
                         当前安排（R-245）：用户口头交代的临时安排（如「额度紧，做完这几条就停」「这次可以 push」）记在项目上，接任的会话自动读到
  wait [--timeout 1h] [--on decision,review,blocked,stage,settings,status]
                         挂起等待用户在 Kitestring 上的答复 / 验收 / 留言，收到后输出并退出（Claude Code / Antigravity 后台运行，默认 1h；Codex 前台运行，最多 30m）；
                         --on 另外订阅本项目别的会话的事件（提决策 / 交验收 / 受阻 / 阶段交小结 / 用户改项目设置 / 用户改需求状态），none 不订阅、default 按身份默认，不填沿用上次

  update [--check] [--force]   仅从 GitHub Release 更新到 0.x 正式版：校验 SHA256SUMS、原子替换 ks，再重启用这个 ks 的 Hub 和后台服务；
                                 --check 只查有没有新版本；开发构建（版本号不是 X.Y.Z）默认不更新，--force 换成发布版
  version                打印版本
所有本机数据位于 ~/.kitestring（可用 KS_HOME 覆盖）。`

// 退出码约定：ks 永远不以 2 退出。Claude Code / Codex 把 hook 的退出码 2 视为“阻止”，
// hook 配置写错（如子命令不存在）时不能拦住用户的 agent。
func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(1)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "version", "--version", "-v":
		fmt.Printf("ks %s (%s)\n", version.Version, version.Commit)
	case "update":
		err = runUpdate(args)
	case "hub":
		err = runHub(args)
	case "login":
		err = runLogin(args)
	case "daemon":
		err = runDaemon(args)
	case "status":
		err = runStatus()
	case "install":
		err = runInstall(args, false)
	case "uninstall":
		err = runInstall(args, true)
	case "hook":
		if len(args) > 0 && isInboundHookSubcmd(args[0]) {
			err = runHook(args)
		} else {
			os.Exit(hookcli.Run(args, os.Stdin, os.Stdout))
		}
	case "mcp":
		err = mcpserver.Run(signalContext(), mcpClient(args))
	case "req":
		err = runReq(args)
	case "discuss":
		err = runDiscuss(args)
	case "plan":
		err = runPlan(args)
	case "decision":
		err = runDecision(args)
	case "proto":
		err = runProto(args)
	case "wait":
		err = runWait(args)
	case "role":
		err = runRole(args)
	case "handoff":
		err = runHandoff(args)
	case "arrange":
		err = runArrange(args)
	case "takeover":
		err = runTakeover(args)
	case "brief":
		err = runBrief(args)
	case "away", "morning":
		err = runMorning(args)
	case "team":
		err = runTeam(args)
	case "session":
		err = runSession(args)
	case "commit":
		err = runCommit(args)
	case "secret":
		err = runSecret(args)
	case "asset":
		err = runAsset(args)
	case "help", "--help", "-h":
		err = runHelp(args)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误：", err)
		os.Exit(1)
	}
}

func signalContext() context.Context {
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return ctx
}

func logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

func openHubStore(data string) (*store.Store, error) {
	if data == "" {
		data = filepath.Join(daemon.Home(), "hub.db")
	}
	if err := os.MkdirAll(filepath.Dir(data), 0o700); err != nil {
		return nil, err
	}
	return store.Open(data)
}

// hubSubcommands 是 ks hub 认的子命令，按帮助里的顺序；未知子命令的报错列出它们
var hubSubcommands = []string{"serve", "passwd", "device-add", "device-revoke", "device-rm", "openapi"}

// hubAliases 是子命令的别名：password 是更常见的写法（R-329）
var hubAliases = map[string]string{"password": "passwd"}

// hubSubcommand 把别名换成正式子命令，不认识的返回带可用列表的错误
func hubSubcommand(sub string) (string, error) {
	if s, ok := hubAliases[sub]; ok {
		sub = s
	}
	if !slices.Contains(hubSubcommands, sub) {
		return "", fmt.Errorf("未知的 hub 子命令：%s（可用：%s）", sub, strings.Join(hubSubcommands, "、"))
	}
	return sub, nil
}

func runHub(args []string) error {
	sub := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	// 先认子命令再开数据库：敲错时不必碰数据库
	sub, err := hubSubcommand(sub)
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("hub", flag.ContinueOnError)
	addr := fs.String("addr", "0.0.0.0:7310", "监听地址")
	data := fs.String("data", "", "数据库路径（默认 ~/.kitestring/hub.db）")
	filesDir := fs.String("files-dir", "", "附件目录（附件、原型包、缩略图；默认数据库旁的 files，也可用环境变量 KS_FILES_DIR）。指定的目录必须已存在，不可用时拒收上传")
	slow := fs.Duration("slow", hubSlowDefault(os.Getenv("KS_SLOW")), "慢请求日志阈值：请求或数据库操作超过它就写进日志（如 500ms、2s；0 关闭；也可用环境变量 KS_SLOW）")
	svc := fs.Bool("service", false, "由常驻服务启动：日志写进 ~/.kitestring/logs/hub.log（ks install 注册 Windows 服务时使用）")
	// 参数可写在位置参数之后（如 device-add <名称> --data x）：否则会静默落到默认数据库
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}

	var svcCtx context.Context
	if *svc && sub == "serve" {
		if svcCtx, err = startService(signalContext(), "hub"); err != nil {
			return err
		}
	}
	if sub == "openapi" {
		b, err := json.MarshalIndent(hub.New(nil, logger()).OpenAPI(), "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	st, err := openHubStore(*data)
	if err != nil {
		return err
	}
	defer st.Close()
	h := hub.New(st, logger())
	h.SetSlowLog(*slow) // R-374
	dbPath := *data
	if dbPath == "" {
		dbPath = filepath.Join(daemon.Home(), "hub.db")
	}
	defFiles := filepath.Join(filepath.Dir(dbPath), "files")
	if dir, err := hubFilesDir(*filesDir, os.Getenv("KS_FILES_DIR")); err != nil {
		return err
	} else if dir != "" {
		h.ConfigureFilesDir(dir, defFiles) // R-353：外置目录；旧附件从默认目录只读
	} else {
		h.SetFilesDir(defFiles)
	}
	h.SetSecretKeyFile(filepath.Join(filepath.Dir(dbPath), "secret.key")) // 凭据主密钥（R-295）：与数据库同目录的单独文件，不进数据库
	ctx := signalContext()
	if svcCtx != nil {
		ctx = svcCtx
	}
	switch sub {
	case "serve":
		// 附件目录在 Start 里后台检查、不阻塞监听（R-367）：不可用只写日志、拒收上传，Hub 照常启动
		return h.Start(ctx, *addr, web.Handler())
	case "passwd":
		pw, err := readPassword()
		if err != nil {
			return err
		}
		if err := h.SetPassword(ctx, pw); err != nil {
			return err
		}
		fmt.Println("密码已更新，所有已登录的 Web 会话已注销。")
		return nil
	case "device-add":
		if fs.NArg() < 1 {
			return fmt.Errorf("用法：ks hub device-add <名称>")
		}
		tok := hub.NewDeviceToken()
		d, err := st.CreateDevice(ctx, fs.Arg(0), hub.HashToken(tok))
		if err != nil {
			return err
		}
		fmt.Printf("已新增设备 %s\n设备 token（只显示一次）：%s\n在该设备上执行：ks login --hub <Hub 地址> --token %s\n", d.Name, tok, tok)
		return nil
	case "device-revoke", "device-rm":
		if fs.NArg() < 1 {
			return fmt.Errorf("用法：ks hub %s <名称>", sub)
		}
		devs, err := st.ListDevices(ctx)
		if err != nil {
			return err
		}
		for _, d := range devs {
			if d.Name != fs.Arg(0) {
				continue
			}
			if sub == "device-revoke" {
				if err := st.RevokeDevice(ctx, d.ID); err != nil {
					return err
				}
				fmt.Printf("已吊销设备 %s（正在运行的 Hub 需重启或在网页上吊销后才断开其连接）\n", d.Name)
				return nil
			}
			if err := st.DeleteDevice(ctx, d.ID); err != nil {
				return err
			}
			fmt.Printf("已删除设备 %s，名称可重新使用（历史会话保留）\n", d.Name)
			return nil
		}
		return fmt.Errorf("没有名为 %q 的设备", fs.Arg(0))
	default:
		return fmt.Errorf("未知的 hub 子命令：%s", sub)
	}
}

func readPassword() (string, error) {
	if pw := os.Getenv("KS_PASSWORD"); pw != "" {
		return pw, nil
	}
	fmt.Print("新密码（至少 8 位）：")
	var pw string
	if _, err := fmt.Scanln(&pw); err != nil {
		return "", err
	}
	if len(pw) < 8 {
		return "", fmt.Errorf("密码至少 8 位")
	}
	return pw, nil
}

func runLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	hubURL := fs.String("hub", "", "Hub 地址，例：http://hub.example:7310")
	token := fs.String("token", "", "设备 token（kst_ 开头）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("ks login 不接受多余的参数：%s", strings.Join(fs.Args(), " "))
	}
	if *hubURL == "" || *token == "" {
		return fmt.Errorf("用法：ks login --hub <地址> --token <token>")
	}
	cfg, _ := daemon.LoadConfig()
	cfg.HubURL = strings.TrimSuffix(*hubURL, "/")
	cfg.Token = *token
	if err := daemon.SaveConfig(cfg); err != nil {
		return err
	}
	fmt.Println("已保存到", daemon.ConfigPath())
	return nil
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	svc := fs.Bool("service", false, "由常驻服务启动：日志写进 ~/.kitestring/logs/daemon.log（ks install 注册 Windows 服务时使用）")
	if err := parseAnywhere(fs, args); err != nil {
		return err
	}
	ctx := signalContext()
	if *svc {
		var err error
		if ctx, err = startService(ctx, "daemon"); err != nil {
			return err
		}
	}
	cfg, err := daemon.LoadConfig()
	if err != nil {
		return err
	}
	d, err := daemon.New(cfg, logger())
	if err != nil {
		return err
	}
	return d.Run(ctx)
}

func runStatus() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var st map[string]any
	if err := client.New(3*time.Second).Do(ctx, "GET", "/status", nil, &st); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	fmt.Println(string(b))
	return nil
}

// mcpClient 读 `ks mcp --client <名称>`：dsh / agy 会覆盖或前置与待命/沙箱相关的说明。
func mcpClient(args []string) string {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	client := fs.String("client", "", "调用方：dsh | agy（可省略）")
	if err := fs.Parse(args); err != nil {
		return ""
	}
	return *client
}

// hubSlowDefault 是 --slow 的默认值：KS_SLOW 能解析就用它，否则 hub.DefaultSlow（R-374）。
func hubSlowDefault(env string) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(env)); err == nil && d >= 0 {
		return d
	}
	return hub.DefaultSlow
}

// hubFilesDir 定附件目录（R-353）：--files-dir 优先，其次 KS_FILES_DIR；都没写返回空（用默认目录）。
// 支持 ~/ 开头，转成绝对路径。
func hubFilesDir(flagVal, envVal string) (string, error) {
	dir := strings.TrimSpace(flagVal)
	if dir == "" {
		dir = strings.TrimSpace(envVal)
	}
	if dir == "" {
		return "", nil
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, dir[1:])
	}
	return filepath.Abs(dir)
}
