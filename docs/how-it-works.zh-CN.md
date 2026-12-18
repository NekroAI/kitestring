# Kitestring 的工作原理

[English](how-it-works.md) · 中文

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/architecture-dark.zh-CN.svg">
  <img src="assets/architecture-light.zh-CN.svg" alt="每台设备上的 Claude Code 与 Codex 通过 hooks 和 MCP 连到 ks daemon；daemon 把事件发给 ks hub，并接收你的决策；你在任意浏览器或手机上使用 Hub 的网页。">
</picture>

## 一个二进制，四种角色

全部是同一个 `ks`，按子命令决定角色。

| 命令 | 运行在 | 作用 |
|---|---|---|
| `ks hub` | 一台常开的机器 | 接收事件、推导每个会话的状态、存储（SQLite）、网页与 API、通知、摘要 |
| `ks daemon` | 每台开发设备 | 汇聚本机 hook 事件、断网时缓存并在恢复后补传、采集 git 状态、缓存待注入的决策 |
| `ks hook <claude\|codex> <event>` | 由 agent 调用 | daemon 的薄客户端，经 unix socket 通信 |
| `ks mcp` | 由 agent 拉起 | agent 调用的需求与决策工具 |

daemon 主动通过 WebSocket 连到 Hub，Hub 不需要反向连到你的设备——NAT 后面、在外面或合盖睡眠的笔记本，重新联网后会自动重连并补传。

## 会话状态从哪来

会话状态是被动采集的，不需要 agent 主动汇报。

- **Hooks**：`ks install` 为 Claude Code 与 Codex 的生命周期事件（会话开始 / 结束、提交 prompt、工具调用、权限请求、一轮结束）注册 `ks hook`。每次 hook 都把事件交给本机 daemon，立即返回。
- **会话文件**：daemon 只读地读取 agent 的本地会话记录，得到上下文占用与最近活动。
- **Git**：daemon 上报每个会话工作目录的分支、worktree 与未提交文件数。会话按 git remote 归并为项目，没有 remote 时按设备 + 路径区分。

Hub 据此推导你在工作台上看到的状态：运行中、等你处理（权限确认或提问）、待命中、已结束、失联。

**Hook 永远不挡路**：`ks hook` 有 1.5 秒硬超时，出任何错都放行，daemon 没运行也一样；`ks` 永远不以退出码 2 退出（agent 会把它当成“阻止”）。

## 决策如何回到 agent

1. agent 遇到需要你决策的事，调用 `decision_raise`，附上选项和它的推荐。
2. 决策进入你的收件箱，并推送到你的手机或浏览器。
3. 你在工作台上作答。Hub 把答复路由到提出它的那个会话，下发到该设备的 daemon。
4. 你下次给这个会话发消息时，prompt hook 把答复注入 agent 的上下文（`additionalContext`）。会话已结束的，恢复时送达。

<p align="center"><img src="assets/screenshot-mobile-light.png" width="300" alt="手机上的决策：agent 的问题和推荐，带效果图供你选。"></p>

需求同理：agent 通过 MCP 创建、更新需求；你确认草稿、把需求交给会话、验收。

## 挂起等待（ks wait）

Agent 做完一段、需要你验收或答复才能继续时，可以运行 `ks wait` 挂起：你在 Kitestring 上答复、验收、退回修改、留言或交给它新需求时，它立刻带着内容醒来继续，不用回到终端。只用于等人，不做定时或自动续跑。

| | Claude Code | Codex |
|---|---|---|
| 运行方式 | 后台任务：这一轮正常结束，`ks wait` 退出时 Claude Code 唤醒会话 | 前台命令：Codex 没有“后台命令结束后唤醒”，这一轮一直开着等命令结束 |
| 单次等待上限 | 默认 55 分钟，可设为 5～720 分钟 | 默认 480 分钟，可设为 5～1440 分钟 |
| 额度消耗 | 等待命令本身不调用模型 | 前台等待可能产生额外用量，取决于客户端和实际模型请求 |

在「设置 → Harness」按工具统一调整单次等待上限。`--timeout` 不能超过该上限，常驻会话还受剩余空等时间限制。

工作台上挂起的会话显示为“待命中”，并显示已等多久、最长等到何时。

常驻会话（主调度 / 主助理 / 开发）超时后会接着等；连续空等（期间没有要动手的事、你也没发消息）累计超过该工具的「空等下线时长」（默认 4 小时）时，那次醒来纸鸢叫它写交接、下线，不再续等，网页上标「已交接下线」。下线后点名给它的消息照常入队；你回来后在项目目录运行 `ks takeover <身份>` 开新会话接任，交接、接手概览和积压的消息都交给新会话。

## Agent 工具

`ks mcp` 是本地 stdio MCP server，由 `ks install` 注册给 Claude Code 与 Codex。它通过父进程链识别是哪个会话在调用，agent 不需要传会话 ID。

| 工具 | 用途 |
|---|---|
| `req_list` `req_get` | 查看项目的需求 |
| `req_create` | 记下新需求（你确认前是草稿） |
| `session_link_req` | 标明本会话正在做某条需求 |
| `req_update_status` | 推进需求状态，例如改为待验收 |
| `evidence_attach` | 为验收附上测试结果、提交、截图或录屏 |
| `decision_raise` | 请你决策，附选项、推荐与方案图 |
| `plan_create` `plan_update` `plan_get` `stage_submit` | 把大目标拆成阶段、查看进度、提交完成的阶段 |

同样的操作也有命令行版本（`ks req`、`ks plan`、`ks decision`、`ks wait`，见 `ks --help`）；agent 的 MCP 连接还是旧版本时可以改用它。

## 在指定设备开启会话

1. 在「设置 → 设备」展开目标机器，重新检测工具。安装、登录和允许自动开启分别显示。也可以在「设置 → Harness」按工具查看并修改同一台设备的开关。工具是否登录以目标机器为准。检测明确显示未登录时，手动标记已登录也不能启动。
2. 例如 A 只登录 Antigravity，沿用 ACP 即可。B 登录 Codex 时，可继续使用原有的后台 exec，也可选择 Rex。两台设备各自设置，给 B 安装 Rex 不会改变任何工具的授权或启动方式。
3. 在 B 的设备卡中选「安装 Rex」或「启动 Rex 服务」，确认目标和安装位置，等待显示就绪。只需目标设备上的命令行程序和服务。Windows 使用当前用户登录环境，机器重启后要先登录，纸鸢后台服务才会运行。没有图形客户端时也能创建会话，首次登录、工作区信任或权限提示仍需本人处理。
4. 在新建会话中选择 B 和工具，核对 B 上的项目目录。命令行可先用 `ks session devices` 查看，再用 `ks session start --device B --tool codex --project <项目> --role dev --task "<任务>"`。省略设备时默认选主调度所在设备，不能开时不会自动换机。
5. 看到「已开出终端」后请等待工具连接。若迟迟未上线，请核对目标设备上的登录状态、hooks 和权限提示，避免重复派发。已经运行的会话沿用创建时的启动方式。

## 账号安全边界

边界按各服务商的政策分别定。三家共同的底线：不修改 agent 二进制，永不读取、存储或转发登录凭证（`~/.claude`、`~/.codex`、`~/.gemini` 与 keychain），不代理模型流量。AI 摘要是可选的，只调用你单独配置的 OpenAI 兼容接口，不用任何订阅额度。

### Claude Code

- 只使用官方文档化的扩展点：hooks、`additionalContext`、MCP、只读的本地会话文件。
- 每台设备在「设置 → 设备」中**默认关闭**自动开会话；关着时只观察，纸鸢自身任何功能都不消耗 Claude 订阅额度。
- 打开后，纸鸢由那台设备的后台服务调用本机 Rex，在交互终端里用官方启动语法开会话（`claude --session-id <id> -- "<首条指令>"`），会消耗那台设备上你自己账号的额度。没有图形客户端也能开；需要时可在任意装了 Rex 的设备上看现场、处理确认或接手。
- 不从网页向实例送键：后续消息只经 hooks、MCP 与 `ks wait`；不用 `rex send`、tmux 送键或 `--resume` 驱动仍在运行的会话；不跳过权限确认或工作区信任。Rex 里开出的终端按原生终端会话处理，纸鸢不托管进程、不自动关闭标签页。
- 没打开时，仍可先停下旧会话写交接，再在终端手动开新会话（`ks takeover <身份>`）。

### Codex

- 从 Rex 自动开启 Codex 时，纸鸢通过 `--no-daemon` 让新会话单独运行，确保 hook 能识别对应的终端和启动请求。已有 Codex 会话不受影响。若设备未检测到该选项，请更新该设备的 Codex CLI 和纸鸢，再重新检测。
- **合格 Rex Codex 的原生队列唤醒**：在已打开 Codex「允许自动开启」且项目未禁止自动开启的设备上，由纸鸢通过 Rex 启动、进程仍存活、准确绑定严格 UUID 且本机 CLI 支持 `codex queue` 的交互式 Codex，一轮结束可直接正常进入空闲，角色提示与 Stop 不再强迫反复前台挂 `ks wait`。有网页消息、决策答复或需要行动的团队消息时（只告知不唤醒），设备侧通过官方 `codex queue --thread <UUID> --message <非敏感关联标记>`（不带 `--resume`，绝不往终端送键）触发下一轮。入队仅标为等待新一轮、不算处理中；仅当匹配 `wake_id + session_key` 的 `UserPromptSubmit` 到来时才确认进入处理中，并由 hook 仅注入一次消息正文同时清理队列提示回显。运行中正常前台 `ks wait` 仍保留，Stop 后的残留等待会被取消且不再误切运行中。
- **兼容与明确退路**：手动开启的 Codex CLI、Codex 桌面端与 `codex exec` 保持既有兼容路径，不私自扩大授权。无能力、未授权、已退出或等待授权等场景均给出明确状态并退回下次对话送达，不自动 `--resume`、不送键、不碰凭据。
- 启动方式可选：Rex 交互终端（`codex --no-daemon -C <目录> -- "<首条指令>"`，和 Claude Code 一样按原生终端会话处理），或原有的 `codex exec`（官方文档支持的命令行接口，条款没有明文约定）。已有设置沿用 exec，不会因为装了 Rex 或 Rex 出故障而自动切换。
- 每台设备在「设置 → 设备」中**默认关闭**；关着时只观察本地会话和 hooks，不消耗订阅额度。
- 你手动打开对应设备的开关后，纸鸢才能在该设备上自动开新会话，消耗你自己的订阅额度。访客、分享、讨论一律不能触发开会话。主调度、主助理可以用 `ks session stop`（MCP `session_stop`）结束本项目的会话：后台托管的会话待命或空闲时由后台服务直接结束，不唤醒会话；运行中默认先送停下提醒，`--force` 立即中止；Rex 和手动打开的终端会话与工作台「停下」一样只送停下提醒；结束后纸鸢按当前设置无法重新开启的会话（如设备没打开自动开会话）要加 `--confirm`。谁、何时、理由记进会话时间线和通讯页的指令记录。

### Antigravity

按 Google Antigravity 条款第 6 条允许的方式接入：在官方运行时之外不使用它的凭证，不把它改成裸模型代理，不在多人之间共享订阅。

- **接入方式**：插件（`hooks.json`、`mcp_config.json`、`rules/AGENTS.md`）、MCP、ACP（`agy acp`）与 headless CLI。
- **结束与开新会话**：切换会话拆成「结束会话」（停下写交接并下线）和「开新会话」（网页或 `ks session start` 指定设备与身份开启）两个动作。每台设备默认开启自动开会话，可在「设置 → 设备」随时关闭，项目设置里也可单向禁止；访客、分享、讨论一律不能触发开会话。
- **按申请压缩上下文（第一期，默认关闭）**：在「设置 → 设备」或「设置 → Harness」中提供与自动开会话完全独立的「允许按申请压缩上下文」开关（默认关），项目设置里也可单向禁止。仅当设备所有者明确开启、项目允许且为纸鸢实际托管的 Antigravity 1.6.0 及以上 ACP 会话（至少已有一次模型回复）时，受理会话自身发出的 `session_compact` / `ks session compact`。纸鸢等待本轮完全空闲后再于原会话发送独立裸 `/compact`（期间暂缓并持久化新消息，不中断运行中轮次），仅确认同实例新增 `SYSTEM/CHECKPOINT/DONE` 且步号递增才计完成，并复用状态摘要与去重投递恢复原会话收信。手开终端、旧版本、其他工具或未授权会话一律只提供手动 `/compact` 建议。
- **额度**：纸鸢开启的托管会话都在你自己的订阅下运行，消耗你的额度。
- **权限**：开发会话默认按工作区自动处理，越界或高风险操作进入「待处理」由你本人批准（访客、分享、讨论与主助理代答均不能批）；评审和顾问会话以只读模式运行。插件的 `rules/AGENTS.md` 同时提供额外提示词约束；升级纸鸢后重跑 `ks install --agy` 更新插件，`ks status` 会提示是否需要。

依据见 [decisions.md](decisions.md) D13、D14。

## 数据与安全

- 本机数据都在 `~/.kitestring`（可用 `KS_HOME` 覆盖）：设备 token、daemon socket 与离线队列、日志；Hub 所在机器还有 SQLite 数据库与上传的文件。
- 每台设备一个独立 token，可在「设置 → 设备」中吊销。
- 网页登录用密码（bcrypt，登录失败限流）或 passkey，会话 cookie 为 HttpOnly。Hub 暴露到公网时请放在 HTTPS 后面。

## 延伸阅读

| 文档 | 内容 |
|---|---|
| [requirements.md](requirements.md) | MVP 需求草案：定位、架构、视图、数据模型、hook 可行性 |
| [decisions.md](decisions.md) | 已确认决策台账与待决问题 |
| [hook-matrix.md](hook-matrix.md) | Claude Code / Codex / Antigravity hook 能力实测矩阵与状态推导规则 |
| [landscape.md](landscape.md) | 同类开源项目调研与差异化 |
| [naming.md](naming.md) | 命名过程、淘汰候选与原因 |
