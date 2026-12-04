# Changelog

All notable changes to this project are documented here. The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses [Semantic Versioning](https://semver.org/).

## [0.6.0] — 2026-12-04

0.5.6 之后的版本，按 git log 归纳主要变化。

### 手机端体验
- 键盘弹起时输入框完整露在键盘上方：全屏页、抽屉、弹层都会重排，收起后复原；键盘上方不再露出背后的页面，底部输入区底色铺到键盘上沿，弹层里滑动不再穿透；访客页贴底的留言框也让到键盘上方（R-531、R-539）。
- 底部导航胶囊可按住拖动切换，滑块跟手吸附；各导航页平级，切换不再压历史栈（R-531、R-532）。
- 滑动更流畅：推送来的刷新避开正在进行的触摸和滚动（R-531）。
- 输入框的清空、附件挪到框内最下面一行，文字占满宽度；全站占位文字单行（R-532、R-540）。
- 验收页顶部建议收成一行，详情页标题下的空白去掉，键盘弹起时收起项目、作者、时间行，输入框完整可见（R-539、R-540）。

### 空间与侧栏
- 项目印统一换成纸鸢，项目按自己的颜色显示，可右键改色（颜色存在服务端）；工作空间印改为朱文框印，按成员项目颜色分段（R-535）。
- 工作台常驻身份去掉空等下线说明卡和接任命令，只留「已下线」一行（R-535）。
- 侧栏底部全局三格沉底，新增主题切换按钮（深色、浅色、跟随系统，与「设置 → 外观」同步）；折叠态分界线在三个图标下方（R-538）。
- 侧栏空间说明行完整显示，其他空间待处理改为单独一行并可点击定位（R-545）。
- 「全部停下」移出工作台，收归命令面板与 Harness 设置底部，并区分「停下全部项目」与「停下」（R-546）。

### 指派
- 指派列表里本项目排在前面；跨项目指派先确认，再把需求移过去，「重选会话」回到会话列表（R-539）。

### 设置页
- 设置页重新设计：标题和左侧分类固定，内容区自己滚动；项目设置与工作空间设置用同一外框（R-544）。
- 分组重排：账户只留密码、通行密钥、退出登录，新增访问地址和存储，压缩上限与「需要开发」时长并入 Harness，去掉外观里的模型定价入口（R-544）。
- 全局设置新增「关于」：显示版本号、提交号、构建时间（精确到分钟），可一键检查更新；设置页副标题过长时单行省略、悬停看全文（R-544）。

### 实时推送与会话接管
- 实时推送改为按版本增量拉取需求与决策列表，减少重复刷新（R-536）。
- 接任时自动接手上一任进行中与受阻的需求；30 分钟无会话处理时提醒，并在待处理里兜底（R-537）。

### 文案规则
- 全站清理按钮末尾的省略号，并加入规则与检查（R-546）。

## [0.5.6] — 2026-12-04

0.5.5 之后的版本，按 git log 归纳主要变化。

### 面板围绕「空间」运转
- 去掉项目页，整个面板围绕当前空间（所有项目 / 单个项目 / 工作空间）运转：空间写在网址里、只对当前标签页生效，打开时回到最后关闭的标签页所在空间；需求、通讯、资源库、分享、用量、工作台都跟着空间走，通讯和资源库支持多项目合并查看；新增可自建的工作空间（一个项目可属于多个工作空间）；旧「工作区」改名「通知设置」；其他空间有待处理时有提示，抽屉在任何空间都能打开并标明所属项目，旧链接自动跳转（R-510）。
- 侧栏按「题签」重做：顶部是空间标题，点开空间切换（搜索、最近活跃、全部项目、新建 / 管理工作空间）；全局功能收成凭据、设备、设置三格；设备入口合一；连接正常时不再显示状态灯，只在断线时提示；768～1179px 默认折叠侧栏，1180px 以上默认展开，按宽度档记住（R-520）。
- 整体质感：浅色宣纸纹路、深色暗纹；手机端改为玻璃顶栏、顶栏下落的空间面板与悬浮胶囊底栏（R-510、R-520）。

### 工作台
- 去掉悬停时的聚光淡出，改为待处理卡片与对应会话泳道之间的细连线（R-506）。
- 常驻身份贴到左栏底部，不再用卡片样式；没有待处理时显示「今日情况」：今天验收通过的需求、提交与 CI、今日用量（R-516）。
- 右栏需求进展统计行与进度条排版收紧（R-520）。

### 不静默截断
- 所有写入路径（决策、表达块、证据、留言、交接、简报等）超过上限时整条拒收并写明字段、上限、实际长度和改法，不再悄悄截断；放宽选项名、说明、标题等上限；决策选项在界面上完整换行显示；docs/principles.md 新增「写入内容不静默截断」原则（R-513）。

## [0.5.5] — 2026-12-03

0.5.4 之后的版本，按 git log 归纳主要变化。

### 决策与表达块
- 工作台最近动态与引用处可点开查看历史决策详情（R-432）。
- 多点决策 points 补强子点说明、批准 / 拒绝与逐点附言，选项统一单列竖排；任一点不合格时整条不保存并逐点说明，选项写成字符串时提示 `{label, desc}` 格式（R-433、R-463、R-472）。
- 改验收标准的批准认多点决策中指向该需求的已批准子点（R-471）；决策标题去掉与已关联需求重复的编号开头（R-480）。

### 待命、唤醒降噪与换班
- 唤醒降噪：双保险拦截重复 `ks wait`，非 fyi 通知分级合并；会话读到 `ks wait` 输出后有后续动作时 Stop hook 不再重发原文；用户中途发话时提示后台等待仍在运行（R-435、R-474、R-488）。
- 空等下线覆盖轻接入与无身份会话，可按工具、项目分层配置或在项目设置中关闭；主调度名下有活跃会话在做需求时不累计空等（R-436、R-447、R-475）。
- `ks relay --fresh` 干净换班、卡边界授权、agy 150k 预警档与长任务豁免；主调度可向轻接入及无身份会话下发换班指令；换班指令可唤醒空闲 agy 会话，送达失败生成待处理；接棒后新会话续做交接需求（R-437、R-438、R-469、R-470）。

### 当前安排与项目工作方式
- 新增项目设置「项目工作方式」放长期规矩；「当前安排」只放临时安排，默认 24 小时到期，超 24 小时必填理由（R-481）。
- 会话可用 `ks arrange style` / MCP `arrange_style` 申请修改项目工作方式，用户在决策卡上看改前改后对比，批准后纸鸢自动写入（R-493）。

### 工作台与通讯页
- 工作台顶部滚动条整合当前安排与展开面板，消除简报重复展示；右栏顶部新增按项目的「需求进展」；去掉左栏「刚处理」，会话卡片待处理事项移到底部（R-480、R-482、R-490）。
- 已交班且无新动静的会话归入「已结束」，不计入运行中，详情保留交班去向（R-483）。
- 待开始需求在接收方忙时 2 小时内不再提醒；待命且子任务在跑的泳道写「待命 · 后台 N 个任务」（R-479）。
- 通讯角标只在用户能处理时亮，送达队列与无法送达重做为默认收起的灰色区块（R-478）。

### CLI、安装与其他
- `ks` 长正文统一 `--body`，受阻 `--waiting-on`，子命令 `--help` 与防错拦截统一（R-476）；安装时自动放行 ks 命令，`ks status` 分项展示规则（R-477）。
- 身份提示词与 MCP 工具描述去重，长细节下沉到 `ks help`（R-440）。
- 摘要模型 API Key 改为加密存储并接入全局脱敏（R-439）；验收提交提示在已有提交关联时不再发送（R-473）；修复文案折叠误显展开按钮（R-434）。
- 修复 daemon.db 刷盘风暴与若干偶发失败的测试（R-448、R-455、R-491、R-496）。

## [0.5.4] — 2026-12-02

0.5.3 之后的版本，按 git log 归纳主要变化。

### 团队名册与轻量多设备感知
- 补齐会话名册与团队查询分发信息：`RosterEntry`（`/api/agent/team/sessions`）与 `Worker`（`/api/agent/team`）新增 `model`、`harness`、`device_id`、`device_hostname`、`platform`、`device_version`、`device_online`、`context_tokens`、`context_max`、`branch`、`cwd`、`active_subagents`、`waiting_messages`、`keep_online_until` 等结构化字段并同步 OpenAPI 与前端 schema；默认文本严守轻量原则单行紧凑展示核心信息，且默认过滤已交班退场会话（`--all` 可见）（R-430）。
- 补齐跨设备轻感知：`ks role` 接入输出与接手概览自报所在设备与系统平台，团队消息（`team_tell` / `team_broadcast`）送达发件方抬头紧凑附带对方设备名与系统（空时省略）（R-430）。

### 后台待命防漏读、决策回查与测试隔离
- 修复 Claude Code 后台 `ks wait` 秒退遇 Stop hook 拦截导致答复漏读：识别同轮次内刚经 `ks wait` 投递但尚未被模型消费的答复与消息，在 Stop hook 拦截原因中直接内联带出完整正文并防重复死循环（R-431）。
- 新增决策回查能力：提供 `ks decision get D-x` / `ks decision list` CLI 与对应 MCP 工具（`decision_get` / `decision_list`）及同项目权限校验接口，支持按编号回查历史决策问题、选项、状态与完整答复（R-431）。
- 根治 daemon 单测误设无效 `KITESTRING_HOME` 导致假会话写入本机生产 `daemon.db` 的环境隔离问题（R-431）。

## [0.5.3] — 2026-12-02

0.5.2 之后的版本，按 git log 归纳主要变化。

### 上下文预警与自主换班接力
- 新增通用上下文分级预警与自主换班接力（`ks relay` / `ks takeover --handoff H-x`）：支持按 Harness 与模型识别上下文窗口并分级提醒，支持创建定向交接单 `H-x`、自动拉起或手动接班并原子过户身份（含 `lite` 与无身份）、会话名/说明、锁定在线剩余时长、关联需求与换班间隙待送达消息；支持多跳链式消息重定向、通讯页交接事件展示与频次熔断保护（R-426）。
- 修复上下文换班多项核心与细节缺陷：过滤已交班/已下线/已停下/后台会话并链式解析在线接班同伴、`UpdatePendingRelay` 原子事务消除并发 TOCTOU、`POST /api/device/context` 与批量上报解耦消除跨线竞态误拒、补齐 Antigravity 残留子任务收口兜底与 `--force` 跳过、修复可空 `project_id` 扫描与 Antigravity 拉起项目/标题传参，以及超时落盘不回滚、取消锁定不复活、熔断计入过期单等修复（R-427、R-428）。

### Antigravity 子任务稳定性
- 修复 Antigravity 子任务首条带 `prompt` 的 `PreInvocation` 抢跑先于父会话 `PostToolUse` 到达导致泄露为工作台僵尸运行中会话的问题：Daemon 侧结合 `rootConversationId != conversationId` 与待认领子任务双重阻断源头泄露，Hub 侧在 `SubagentStart` 时自动回收同名误建空壳会话，并幂等清理 `hub.db` 中历史已泄露的子任务空壳僵尸会话（R-429）。

### 用量统计、通讯页与 Harness 设置
- 扩展用量统计页：补齐总 Token 四项构成（输入 / 输出 / 缓存创建 / 缓存命中）拆解、新增历史累计筛选，并将归因表扩展为 8 维可排序指标（R-423）。
- 改造通讯页：改为全屏独立滚动布局，项目按最近活跃排序，会话标签带 Harness 图标，新增右侧消息详情抽屉（R-424）。
- 全局设置新增独立「Harness」配置页，统一收口各 Harness 的待命时长、提示缓存时长与上下文换班配置（R-425）。

## [0.5.2] — 2026-12-01

0.5.1 之后的版本，按 git log 归纳主要变化。

### 用量统计与自动定价
- 新增独立「用量」单页全览看板（左侧导航入口）：支持时间范围（今日 / 近 7 天 / 近 30 天 / 本月 / 自定义）与设备 / Harness（含配置目录）/ 项目全局筛选，展示 4 格概览、消耗趋势、缓存未命中冷启动与胖上下文高轮次浪费诊断，以及五维归因（设备 / Harness / 模型 / 项目 / 需求）与右侧归因明细下钻抽屉（R-422）。
- 接入 `models.dev/api.json` 自动价格源（每日后台刷新 + 页面一键同步 + 本地离线缓存），在右侧「模型定价」抽屉按「手动覆盖 > 精确 ID > 归一化匹配」解析四项单价（Claude `cw1h` 按 `2× input` 折算），支持编辑覆盖、恢复同步价与货币符号配置，未定价模型明确标示且不按 0 估算（R-422）。
- 用量明细持久化 `device_id` 并回填历史会话关联设备，补齐 Codex 子任务 transcript 用量采集，Claude Code / Codex / Antigravity / DSH 四个 Harness 均支持主会话与子任务拆解（R-422）。

### 会话锁定在线
- 工作台会话右键菜单新增「锁定在线」子菜单，提供 2 / 4 / 8 / 12 / 24 小时档位，已锁定状态支持按档位顺延续期与一键取消锁定，工作台卡片与会话详情显示锁定标记及截止时间（R-421）。
- 锁定期内通过 Hub 实时同步至设备 daemon，无论轻接入（`lite`）、无身份还是常驻身份，在 Claude Code / Codex / Antigravity 下统一由 Stop hook 兜底待命、豁免项目空等下线并在 `ks wait` 超时后自动提示续挂；到期、取消或停下会话时自动恢复原规则（R-421）。

## [0.5.1] — 2026-12-01

0.5.0 之后的版本，按 git log 归纳主要变化。

### 待命与工作台
- `ks wait` 单次待命时长改为按工具（`claude` / `codex` / `agy`）在全局「设置」统一配置，移除项目级旧项；默认 Claude Code 55 分钟（5～720 分钟），Codex 与 Antigravity 480 分钟（5～1440 分钟）（R-419）。
- 工作台顶部「当前安排」条默认折叠，减少多条安排时占用的垂直空间，需要时可展开查看与操作（R-420）。

## [0.5.0] — 2026-11-25

0.4.0 之后的版本，按 git log 归纳主要变化。

### Windows
- Hub 和设备端都能在 Windows 10 1809 及以上、Windows 11（x64 / arm64）上原生运行，只有一台 Windows 电脑时两者装在一起即可（R-330）。
- 安装：PowerShell 里 `irm …/scripts/install.ps1 | iex`，装到 `~\.local\bin` 并加入用户 PATH；发布包新增 `kitestring-<版本>-windows-<架构>.zip`。
- 常驻服务用任务计划程序的用户任务（`Kitestring daemon` / `Kitestring hub`），登录后在后台运行、不弹窗口，不需要管理员；`ks install --autostart=false` 只注册不随登录启动。日志在 `~\.kitestring\logs`。
- `ks update` 能替换正在运行的 `ks.exe` 并重启服务；`ks install` 给 Claude Code 写成直接启动 `ks.exe` 的 hook（Git Bash、PowerShell 都能用），Codex 按 cmd 的规则写。
- 认会话、后台命令、残留进程在 Windows 上照常工作（进程表、环境、监听端口换成 Windows 的实现）；网页设备接入指引加 Windows 一栏。
- 顺带修正：Windows 设备的路径在 Hub 上取项目名、判定 `ks secret run` 的程序路径时按 Windows 写法处理；Windows 上写了 `.\x` 这类路径的命令不再被当作按 PATH 找到的程序；凭据主密钥、`ks secret write` 写出的文件在 Windows 上设成只有本人能访问。

### Google Antigravity（agy）与设备接入
- 接入 Google Antigravity（`agy`）多端与跨 Agent 协同：原生插件与权限配置、Hook / MCP 42 个工具、参数简述与图标、子代理归因与父会话子泳道路由、后台命令日志与退出码对接、`CHECKPOINT` 压缩与跨终端 resume 识别、工作台图标与接入指引；支持 `ks mcp --client agy`、`ks role`、`ks takeover --tool agy`。
- 调整 `ks install` / `ks uninstall` 目标选择语义：不带目标时默认处理全部设备端组件（`claude` / `codex` / `agy` / `daemon`）；指定目标名（如 `ks install agy`）或显式开关（如 `ks install --hub` / `--agy`）时仅处理所选目标，不动其他组件。

### 资源库（Assets）
- 新增资源库体系：以素材 ID 为主，按 `asset.json` 推送（`ks asset push` / MCP `asset_push`），推送前本地逐件校验与 `--dry-run`，按 sha256 去重并支持断网排队补传；提供 `ks asset list` / `get` / `help` 查询与说明。
- 图片墙与目录浏览：左侧目录按类别 → 细类分层（支持 `.kitestring/assets.json` 配置类别/细类中文名及素材可选中文名 `display.name`）、工具栏排序与文件类型筛选、宽屏右侧固定详情栏、项目元数据表格化展示。
- 3D 查看器与多类型素材：支持 GLB 自动生成缩略图、动作动画播放与按帧留意见、组合预览（`display.attach` 挂点挂件、`display.refs` 比例参照、`display.events` 动作事件）及触控板/触屏手势；新增音效（OGG / WAV，含时长、响度、峰值与波形试听）、字体（TTF / OTF / WOFF2 字形预览）和沙箱化 SVG 素材。
- 变体、取代与审核：支持具名变体（`id@变体名`）、`ks asset supersede --map` 取代关系与网页删除；支持单件审片模式与图片墙多选批量审核（预检、3 秒撤销期、撤回最近一次、`--baseline` 标为已在用、授权会话 `ks asset review`）。
- 资源库分享：分享可挂批次、类别或单个素材，访客凭链接看图片墙、3D、音效、字体、SVG 与版本对比，按权限留意见或上传新版本，均进入待收队列由你放入或收下。

### 会话、团队与需求
- 新增轻接入（`ks role lite`），MCP 说明缩成短入口，流程规矩收进身份提示词。
- 会话支持自报名字与说明（`ks role --name` / `--note`、`ks session name`），未自报时默认定名「目录名-工具」；工作台泳道、会话详情、通讯页与 `ks team sessions` 一律名字优先，`ks team tell --to` 可按名字寻址。
- 支持跨项目协作：主调度 / 主助理可用 `ks team tell --project` 跨项目发团队消息，`ks req create --project` / `req_create` 可把需求记进其他项目。
- 决策的每个选项支持放多张效果图（`--option-images`）；会话不能直接修改或重开已搁置的需求（须用 `ks req request` 申请）。

### 存储、部署与性能
- Hub 附件目录支持指定到外置硬盘（`--hub-files-dir` / `KS_FILES_DIR`），目录不可用时不阻塞启动、拒收上传并在设置页提示；macOS 上 Hub 经固定启动器 `ks-launcher` 运行以保持外置磁盘授权；部署备份目录可配置（`KS_BACKUP_DIR` / `~/.kitestring/backup-dir`），新增 `scripts/migrate-storage.sh` 安全搬迁与校验脚本。
- 设置页新增「加速地址」配置：可用时静态文件、附件、缩略图、原型和资源库文件从加速地址加载，不可用时自动回退主地址。
- 性能与可观测性：Hub 数据库读写分离、daemon 收发拆分、决策/证据/泳道补索引、列表接口改为批量查库、新增慢请求与慢查询日志（`--slow` / `KS_SLOW`）、本地构建与测试降优先级、`launchd` 设 `ProcessType Interactive`。

### 修复与规范
- 修复同一设备决策全集下发并发乱序、素材补传后暂存文件清理与残留回收、Windows 下测试路径/时钟合并/CRLF 换行导致字数超限等 CI 与稳定性问题。
- 部署与回滚后 macOS daemon 改用 `bootout + bootstrap` 重启并记录核对日志；文案规范新增保留示例域名/IP 自动检查规则。

## [0.4.0] — 2026-11-10

0.3.0 之后的版本，按 git log 归纳主要变化。

### 凭据库
- 新增凭据库：会话用 `ks secret request` / MCP `secret_request` 申请第三方凭据，申请进「待处理」，你在网页上填值、设项目 / 有效期 / 允许的命令 / 是否可写入磁盘后授权，结果送回申请方。
- `ks secret run` 只在授权有效、项目匹配、命令在允许范围内时把值放进这条命令的环境变量；过期、撤销、越界一律拒绝并记下。已知的值在记录、推送、分享页里一律隐去。
- 侧边栏新增「凭据」页（手机从设置进）：列表掩码、按状态筛选、详情时间线，可手动替换值、撤销授权。
- 值可标「不敏感」（如用户名、Account ID），申请时可用 `--plain` 声明。
- 会话可对已授权（含已失效、已撤回）的凭据发起修改授权申请（`ks secret amend`）：改允许的命令、有效期、写入磁盘，或申请替换值；批准后凭据名和取用记录延续，换掉的敏感旧值仍参与脱敏。
- 「保存并授权」「拒绝」都能带附言，随结果送回申请方，拒绝时必填。
- 每条凭据有稳定编号 S-x，`ks secret run S-x` 按编号取用；名称可在凭据页改，也可在修改申请里提出。

### 通讯与会话
- 通讯页把只告知、按设计攒着的消息标成灰色「攒着」，侧边栏「通讯」黄标只算要对方动手却还没送到的。
- 最近动态改由后端按时间线给出，补上会话的关键动作。
- 有身份的会话接任、不再担任身份、下线时只告知本项目其他在线会话；接手概览加「当前在线」。

### 界面与命令
- 草稿输入框的附件、清空、恢复原文挪进框内右上角固定工具槽，框和按钮行不再移动。
- 凭据值和 API Key 框不再弹浏览器已存的登录密码；凭据页按钮去掉「…」，手机宽度下标题独占一行；会话泳道后台命令行标签改为「命令」。
- `ks hub password` 与 `ks hub passwd` 相同；敲错 hub 子命令时报错列出可用的子命令。

### 修复
- 凭据时间线同一毫秒里的记录按写入顺序排。
- 泳道测速用例先预热、取 3 次最快，消除 CI 偶发误报。

## [0.3.0] — 2026-11-06

0.2.0 之后的版本，按 git log 归纳主要变化。

### 分享与访客
- 新增分享：按计划 → 阶段 → 需求 → 会话分层勾选，可设名称、访问密码、有效期，可勾「包含以后新增的」；每个访客一条可单独复制、撤回、恢复的链接。
- 所有者网页新增「分享」入口（桌面侧边栏、手机设置页），需求、计划的「更多」菜单和右键菜单可直接分享。
- 新增访客网页 `/s/<token>`，免登录只读：设了密码先输密码，撤回或到期后显示被拒绝；含概览、需求详情、计划与阶段小结、会话详情，内容变化自动更新。
- 访客能在分享里的需求、决策、证据、阶段上留言，先进「待处理」，由你原样或改写后放入、或忽略（3 秒撤销）；放入后写明来自哪个分享链接。
- 分享链接发到 IM 时显示摘要：无密码的有效分享显示名称和概况，其余情况一律显示通用介绍。
- 访客页侧边栏需求树只到需求，另起「会话」一组；概览在宽屏下动态列自己滚动，中等和手机宽度仍单列整页滚。

### 原型与会话
- 证据和决策能交可交互原型包，需求抽屉和决策卡显示原型卡片，可全屏查看、切宽度、切历史版本、下载整包，原型在隔离沙箱里运行。
- 工作台上能让会话「停下」：会话卡、会话详情都有（3 秒撤销期），项目页「全部停下…」先说明后果；纸鸢只送停下提醒，不强行中止。
- 会话详情页重做：顶部一处状态、对象索引、按轮对话时间线、底部输入框，网页发的话显示送达状态。
- 会话时间线按真实来源标出是谁唤醒了会话，连续自动唤醒收成一行，访客页同步。
- `ks wait` 单次等待最多 55 分钟，常驻会话空等累计到项目设置的时长（默认 4 小时）后写交接下线、开新会话接任。
- 指派送达后迟迟没开始处理时兜底：超时再提醒一次，仍没开始进「待处理」（项目设置可调，默认 10 分钟）。
- 受阻需求等的事完成后自动解除，会话关联开工转进行中。

### 通讯与接入
- 点侧边栏「通讯」的待送达数字，直接落到有待送达消息的项目并打开「只看未送达」；项目菜单标出各项目待送达条数。
- 新增 `ks update`：从 GitHub Release 取最新版、校验 `SHA256SUMS.txt`、原子替换 `ks` 并重启 Hub 和后台服务；`--check` 只查不装。
- `ks` 子命令用不上的选项不再被静默丢掉：req / team / plan / commit 按子命令检查选项并报错，login / install 的选项前后都能写。
- 接入设备弹窗改成完整指引：选平台和工具拼出完整命令，含 PATH、后台服务、核对。

### 文案
- 界面文案规范定稿为 `docs/copywriting.md`，文案自动检查上线，前后端共用一份规则。
- 工作台、需求池、会话、计划、审批、设置、设备接入等界面文案按规范改写，术语统一（如「提交评审」「指派」「待处理」）。
- 只给网页和推送看的后端文字收拢到 `internal/hub/copy.go`，并按同一份规则检查。

### 文档
- 中英 README 与截图更新到现状：补分享与访客、原型、通讯、各身份分工和 `ks update`，截图用真实数据重拍；架构图与安装、工作原理文档同步。

## [0.2.0] — 2026-11-01

0.1.0 之后的第一个正式版，按 git log 归纳主要变化。

### 团队与身份
- 新增会话身份：主调度（PM）、开发（Dev）、主助理（Aide）、顾问（Adv）、评审（Rev），`ks role` 声明，认中文名和别称。
- 主调度、主助理每项目唯一，新会话接任时旧的自动卸任；接任时按身份生成接手概览。
- 身份提示词可在设置页改写、一键恢复默认；身份名可切换中英文。
- 团队消息按身份寻址（`ks team tell --to aide|pm|reviewer`），可回复、可发给顾问，分「要动手 / 只告知」两档。
- 跨工具会话通信：需求下留言、在线会话列表、点对点消息与广播、送达状态、订阅需求，网页新增「通讯」页。
- 主调度可查看工人池、派活给开发；开发上线、交验收、受阻会通知派活的主调度。
- 交验收后自动派给在线评审验证，评审意见挂在需求上。
- 会话交接固化成流程：`handoff_write` / `ks handoff`、`ks takeover`，压缩后自动补回身份和关键状态。

### 需求、决策与计划
- 需求池改为盘面：分布条、池子指标、按状态分列，宽屏铺满一屏、超宽屏用满宽度。
- 需求抽屉改回一条时间线；每条记录写明是哪个会话、当时叫什么。
- 需求状态变更历史、需求关联 git 提交（含回滚识别）。
- Agent 可改需求内容（`req_edit`）、申请改状态、作废自己交错的证据。
- 决策支持逐点选择、撤回、后果链、可选的一句话理由；「拍板」统一改称「决策」。
- 证据、决策、阶段小结支持表达块（清单、对比、截图、流程、指标、改动范围、选项、表格）；截图带标题和改动框。
- 所有附件入口支持任意文件，不只图片。
- 计划退回回到草稿可修改重交；批准计划不再拉回已搁置的需求。
- 「要你处理」只认明确记录，等你的事都进来，等待链写明谁在等。

### 工作台与网页
- 工作台改为三栏一屏驾驶舱：要你处理、会话泳道、右栏。
- 会话泳道：每分钟汇总的调用时间线、token 用量与缓存命中、shell 泳道、子任务行显示实际模型。
- 上下文圆环，超过阈值提示压缩并复制 `/compact` 命令。
- 列出会话已结束仍在跑的孤儿进程，可停止或忽略。
- 顶部简报条与「暂时离开」：离开期间主助理在授权范围内代答，推送分档过滤，回来看离开期间小结。
- 引用在抽屉左边展开只读预览纸；⌘K 命令面板与全局快捷键。
- 撤销期统一成一套；手势、动画、触屏与妙控板翻页统一。
- 输入草稿统一缓存；资源加载提速（gzip、缩略图分档）。

### 接入与运行
- 接入 DeepSeek Harness（DSH）原生 Host 插件：会话上墙、用量与上下文、待命唤醒。
- 支持多个 Claude 配置目录（`ks install --claude-dir`）。
- `ks wait` 可订阅项目事件（`--on decision,review,blocked,stage`）。
- Codex 后台自动任务不再当成用户会话显示。
- daemon 重启后子任务名、进程核对不丢；已退出进程的会话不再显示运行中。
- 新增 `scripts/deploy.sh`（`make deploy`）：构建、备份、替换、重启、核对，失败自动回滚。

### 修复
- 安装脚本在 macOS `/bin/sh` 下读错变量名而中断。
- 每轮小结因推理内容占满 token 上限而解析失败。
- 常驻会话先结束一轮、ks wait 稍后挂上时，偶尔显示「等你回复」而不是待命（上送事件排序错位）。

### 工程
- CI 恢复全绿：修掉 Linux 上几条 e2e 测试的时序竞态；新增前端单测、类型检查和 DSH 插件测试。
- 本地 `make build` 的版本号去掉前导 v，与 Release 包一致（显示 `0.2.0`）。

## [0.1.0] — 2026-10-23

First public release.

### Added
- **Install from GitHub:** `curl … /scripts/install.sh | sh` downloads the build for your system (macOS / Linux, arm64 / x64), verifies its SHA-256 and installs `ks` to `~/.local/bin`. Every tagged version is built and published by GitHub Actions.
- **Session wall:** every Claude Code / Codex session on every machine, grouped by project and conversation, with state (running, waiting on you, standing by, finished), a live action stream, background tasks, context usage and the last prompt.
- **Decision inbox:** agents raise decisions with options, a recommendation and option images; approvals and rejections can carry a note. Your answer is injected into the agent's context on your next message.
- **Requirement board:** drafts, to-do, in progress, review and done, with a list view, drag to change status (long-press on touch screens), comments, screenshot and screen-recording evidence, image annotation with stylus support, and design requirements that come with proposals to choose from.
- **Hand off work:** give a requirement to a session; to-do requirements queue up and arrive together when the session is idle. Sessions with lighter context are suggested first.
- **Plans:** split a larger goal into ordered stages; each stage is handed over when unlocked and accepted as a whole.
- **`ks wait`:** an agent can wait for your answer, acceptance or comment and continue as soon as you respond — in the background for Claude Code, in the foreground (up to 30 minutes) for Codex.
- **Agent tools:** a stdio MCP server and an equivalent `ks req` / `ks plan` / `ks decision` CLI.
- **Notifications:** system push on phones, iPad and desktop browsers (Web Push).
- **Sign-in:** password and passkeys for the web UI, a revocable token per device, and rate-limited login for public exposure.
- **Projects:** merged by git remote; can be hidden or merged into another project.
- **Daemon:** buffers events while offline and replays them, reconnects on its own, and fails open so hooks never block your agent.
