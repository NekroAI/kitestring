# 决策台账

状态：需求定义中。本文是 Kitestring 需求阶段的上下文恢复事实源，新增或改变决策时同步更新。

## 已确认决策

| # | 决策 | 确认时间 |
|---|---|---|
| D1 | **需求真相源**：需求清单、状态、决策以 Kitestring 数据库为准，跨项目、跨设备统一；技术方案仍写在各项目仓库的 md 中，看板只存链接。agent 通过 MCP 写状态 | 2026-10-22 |
| D2 | **Hub 部署**：运行在作者家里云设备 nexus-mini 上；该设备有 DDNS 公网动态 IP 并可映射服务，服务可用后由作者手动配置公网访问 | 2026-10-22 |
| D3 | **采集深度**：只采集元数据 + AI 一句话摘要（状态、cwd、分支、模型、最后一条 prompt 截断、进展摘要），不上传完整对话与代码。例外（R-109）：每轮结束时的最后一条回复（截到 2 万字）同步到 Hub，在会话详情里显示 | 2026-10-22 |
| D4 | **MVP 范围**：实例墙 + 决策收件箱优先；需求看板只做最简版本；时间线/日报、额度面板后置；远程派工与自动续跑暂不做（见 D14） | 2026-10-22 |
| D5 | **会话 ↔ 需求关联**：以 agent 主动调用（`session link-req`）为主，Web 端可手动调整 | 2026-10-22 |
| D6 | **决策回流**：人在 Web 上做完的决策直接通过 hook 注入 agent 上下文，必须同时兼容 Claude Code 与 Codex（可行性见 requirements.md 第 5 节） | 2026-10-22 |
| D7 | **AI 摘要**：生成位置（设备本地 / Hub）与所用模型可手动配置；模型通过 OpenAI 兼容的通用接口接入（`base_url` + `api_key` + `model`），由用户单独配置，不使用 Claude / ChatGPT 订阅额度；未配置时退化为“最后一条 prompt 截断 + 规则推导状态” | 2026-10-22 |
| D8 | **通知**：企业微信与 Bark 都支持，按工作空间 / 项目手动配置路由（例：公司项目走企微，个人项目走 Bark） | 2026-10-22 |
| D9 | **开发位置**：MVP 在 nexus-mini 的 `~/Projects/kitestring` 开发 | 2026-10-22 |
| D10 | **命名**：纸鸢 / Kitestring；在 NekroAI 组织下开源，独立品牌，不带 `nekro-` 前缀（过程见 naming.md） | 2026-10-22 |
| D11 | **开源边界**：含公司项目、个人设备与账号细节的背景资料放 `notes/private/` 并 git 忽略；`docs/` 只放可公开内容 | 2026-10-22 |
| D12 | **技术栈与形态**：核心为 Go 单二进制 `kitestring`（简称 `ks`），按子命令分角色——`hub`（API + SSE + 内嵌 Web + 定时任务 + 通知）、`daemon`（设备常驻：hook 汇聚、会话文件尾随、git 采集、离线队列、到 Hub 的双向 WebSocket）、`hook <event>`（daemon 的薄客户端，经 unix socket 通信，硬超时放行）、`mcp`（本地 stdio MCP，借父进程链关联会话）、`req` / `decision` 等 CLI、`install`。Web 用 TypeScript + React + Vite（PWA），构建产物 `go:embed` 进二进制；API 契约由 Go 类型生成 OpenAPI，前端据此生成类型。Hub 存储为 SQLite，底层为事件流，数据访问层预留切换 Postgres 的余地；数据模型预留 owner 维度但不实现多用户。选型依据：设备端不能假设有 Node 运行时、需要极快的 hook 冷启动与免依赖交叉编译，系统以 I/O 胶水为主 | 2026-10-22 |
| D13 | **账号安全边界，按服务商分写**（2026-12-06 按 D-10683 修订，原为 Claude / ChatGPT 一套口径）。共同底线：不修改 agent 二进制；永不读取、存储或转发 `~/.claude`、`~/.codex`、`~/.gemini` 中的凭证与 keychain 项，不充当模型流量代理；AI 摘要不用任何订阅额度（D7）。**Claude Code、Codex** 维持原边界：只使用官方文档化的扩展点（hooks、`additionalContext`、MCP、本地会话文件只读），Kitestring 自身的任何功能都不消耗订阅额度；例外只有用户在某台设备上打开「允许自动开启」后，按 D14 用官方交互式启动语法（或 Codex 原有 `codex exec`）开出的会话，它们在用户自己的账号下运行、消耗该设备上用户的额度（2026-12-17 补充），Codex app-server 如接入只做只读状态读取；依据 Claude Code Legal and compliance 页（2026-10-07 版）的 Authentication and credential use 一节，及 OpenAI 关于第三方 Codex 客户端使用 Sign in with ChatGPT 的公开表态。**Antigravity** 按 Google Antigravity 条款第 6 条允许的方式接入（hooks、MCP、插件、headless CLI、ACP 等受支持接口；不在官方运行时之外使用其凭证，不做裸模型代理，不在多人间共享订阅）：现用插件（hooks、MCP、rules）与 headless（`agy --print`），ACP 暂未使用；换班新建会话暂用本机 Antigravity 服务的会话接口（不在条款列举的扩展点里，计划改走 ACP 或 headless）。换班与唤醒在用户自己的订阅下运行、消耗用户额度；唤醒时跳过权限确认（`--dangerously-skip-permissions`，用户要求保留），危险操作由插件 rules 与身份提示词里的约束清单把关（R-625）。开源 README 需公开声明此边界 | 2026-10-22（2026-12-06 修订） |
| D14 | **在服务商允许的范围内，可以自动新建会话、自动续跑**（2026-12-06 按 D-10683 修订：原「不做远程派工与自动续跑」是自我约束，服务商允许的不再自我约束；2026-12-17 再修订：用户决定推进 Claude Code、Codex 经 Rex 自动新建；2026-12-18 补充 R-902：合格的 Rex Codex 支持原生队列唤醒）。**按设备、按工具由用户授权**：Claude Code、Codex、Antigravity 在每台设备上各有「允许自动开启」开关，Claude Code 与 Codex 默认关闭、Antigravity 维持默认开启；项目设置可单向禁止；访客、分享、讨论一律不能触发；打开后会消耗该设备上用户自己账号的额度。**启动方式**：Claude Code 只在目标设备本机的 Rex 交互终端里用官方交互式启动语法（`claude --session-id <id> -- "<首条指令>"`）开启；Codex 可选 Rex 交互终端（`codex --no-daemon -C <目录> -- "<首条指令>"`）或原有 `codex exec`，已有配置沿用 exec、不自动切换；Antigravity 保持 ACP 与已有兼容路径。**后续唤醒边界**：Claude Code 与非队列路径后续消息仍只经 hooks、MCP 与 `ks wait`；对已授权设备上由纸鸢通过 Rex 启动、进程仍存活、准确绑定严格 UUID 且本机 CLI 支持 `codex queue` 的交互式 Codex，一轮结束可正常进入空闲（不再为常驻在 Stop 强拦反复 `ks wait`），有网页消息、决策答复或需要行动的团队消息时，设备侧调用官方 `codex queue --thread <UUID> --message <非敏感关联标记>`（不带 `--resume`）触发下一轮，待匹配的 `UserPromptSubmit`（校验 `wake_id + session_key`）才确认进入处理中并由 hook 仅注入一次真实消息正文（只告知不唤醒）。不从 Web 向实例送键，不用 `rex send` / `send-key`、tmux 送键，不对交互进程自动 `--resume`，不经 Codex app-server 驱动新回合；不传跳过权限确认或工作区信任的参数；Rex 开出的终端按原生终端会话处理，纸鸢不托管其进程、不自动关闭标签页；桌面端、手开终端、`codex exec` 等未验证路径维持原有兼容与显式退路，不扩大授权。Rex 由目标设备自己的后台服务调用本机 rex，Hub 不做 SSH 跳板或终端代理；Rex 一键安装只由所有者发起，固定走官方稳定版发布清单并按 sha256 校验。服务商文档支持某个 CLI 的用法，不等于授权所有第三方调度行为：接入新能力或新服务商前，按当时的政策核实（调研见 docs/auto-session-research.md） | 2026-10-22（2026-12-06、2026-12-17、2026-12-18 修订） |
| D15 | **决策注入路由（原 Q4）**：每条决策只有一个目标会话，即提出它的会话，同项目其他会话不会收到；在该会话的下一次 `UserPromptSubmit` 注入，hook 成功输出即标记“已接收”并记录 `prompt_id` / `turn_id`；同一会话恢复（`SessionStart.source=resume`）或上下文压缩（`source=compact`）时补注入该会话近期已接收的决策；来源会话已结束的决策停在“已决策待接收”并在 Web 标出，由用户手动转交其他会话或关闭，系统不自动猜测目标；但同一会话被恢复（Claude 已实测 `--resume` 后 `session_id` 不变）时仍会收到结束后才作答的决策 | 2026-10-22 |
| D16 | **项目归并（原 Q6）**：按 git remote URL 归并为同一项目；无 remote 时按设备 + 路径区分 | 2026-10-22 |
| D17 | **MCP 会话关联（原 Q9）**：Codex 读 MCP 请求 `_meta.sessionId`；Claude 读 MCP 子进程环境变量 `CLAUDE_CODE_SESSION_ID`；两边都用 `tool_use_id` / `callId` 与 `PreToolUse` hook 交叉校验（实测见 hook-matrix.md 第 3 节） | 2026-10-22 |
| D18 | **鉴权（原 Q1）**：设备侧每台设备一个可吊销的独立 token；Web 端 MVP 用单用户密码（bcrypt）+ HttpOnly 会话 cookie，局域网 http 可用；passkey 待配好 HTTPS 域名后再加 | 2026-10-22 |
| D19 | **需求状态（原 Q8）**：旧看板仅作参考，按新定位重设为 7 态——`草稿`（只有标题，未明确）｜`待开始`｜`进行中`｜`阻塞`｜`待验收`（agent 认为完成，等用户确认）｜`已完成`｜`搁置`。不再设人工维护的 `nextActor` 字段，改为推导：有待决决策或处于 `待验收` → 轮到用户；`进行中` → 轮到 agent。“等待决策”由关联的待决决策推导显示，不单设状态。用户把 `待验收` 退回时，该需求已有证据标记作废 | 2026-10-22 |
| D20 | **界面语言**：MVP 只做中文，文案集中在一处，预留多语言，开源前补英文 | 2026-10-22 |
| D21 | **MVP 安装方式**：开发期只在测试项目中端到端验证；在 nexus-mini 上的真实安装（launchd 常驻、写入全局 Claude / Codex 配置）等作者在场时一起完成，改动前备份 | 2026-10-22 |
| D22 | **开源与发版**：许可证 AGPL-3.0-or-later；仓库 `NekroAI/kitestring` 先私有，作者检查后手动公开；推送 `v*` tag（须与 `VERSION` 一致）后由 GitHub Actions 交叉编译 darwin / linux × arm64 / amd64，连同 `SHA256SUMS.txt` 发到 Release（非预发布，供 `releases/latest` 使用）；设备通过 `scripts/install.sh` 在线安装到 `~/.local/bin/ks`。README 英文为主、另附 `README.zh-CN.md`，`docs/` 仍为中文 | 2026-10-23 |

## 待决问题

| # | 问题 | 当前倾向 |
|---|---|---|
| Q7 | 是否导入外部需求源（GitHub issue、业务系统反馈、截图批量） | MVP 不做，留接口 |

已关闭：Q2（技术栈）→ D12；Q3（采集器形态）→ D12，结论为 daemon 是核心组件，hook 只是它的薄客户端；Q4 → D15；Q5 → 状态推导规则见 hook-matrix.md 第 5 节；Q6 → D16；Q9 → D17；Q1 → D18；Q8 → D19。
