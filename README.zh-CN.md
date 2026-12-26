<p align="center">
  <img src="web/public/icon.svg" width="88" height="88" alt="纸鸢">
</p>

<h1 align="center">纸鸢 · Kitestring</h1>

> **0.x 维护公告**　v0.10.5 是本系列最后一个常规维护版本。已有安装可以继续使用。建议在每台设备上运行 `ks update --check`，确认目标版本后运行 `ks update`。1.0 需要单独安装，不会通过此命令接管现有环境。

<p align="center">
  <strong>风筝飞得再远，线在你手里。</strong><br>
  一个工作台管住你所有设备上的 Claude Code、Codex 与 Antigravity 会话：看清每个 agent 在做什么，回答它在等的事，交给它下一件事——在电脑前或手机上都行。
</p>

<p align="center">
  <a href="docs/install.zh-CN.md">安装</a> ·
  <a href="docs/how-it-works.zh-CN.md">工作原理</a> ·
  <a href="README.md">English</a>
</p>

<p align="center">
  <a href="https://github.com/NekroAI/kitestring/actions/workflows/ci.yml"><img src="https://github.com/NekroAI/kitestring/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/NekroAI/kitestring/releases/latest"><img src="https://img.shields.io/github/v/release/NekroAI/kitestring" alt="Release"></a>
  <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-lightgrey" alt="Platform: macOS | Linux | Windows">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-blue" alt="License: AGPL-3.0"></a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshot-sessions-dark.png">
  <img src="docs/assets/screenshot-sessions-light.png" alt="工作台：左边是要你处理的事，中间每个会话一条泳道，显示近期动静、子任务和后台命令，右边是实时动态。">
</picture>

## 它能做什么

- **一眼看清所有会话**：工作台列出要你处理的事，给所有设备上的每个会话一条泳道，实时显示此刻在做什么——运行中、等你处理、待命中还是已完成。
- **在哪都能答复**：agent 需要你决策时，手机收到推送；点一个选项，答复就进入那个 agent 的下一轮。
- **事情都记在一处**：agent 边做边记下需求；你确认、交给会话、对着截图验收。

## 为手机和 iPad 而做

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/showcase-dark.png">
  <img src="docs/assets/showcase-light.png" alt="iPad 上是两套待选的设计方案，iPhone 上是等你回复、等你授权的会话。">
</picture>

离开工位也不断线：沙发上、地铁上、躺在床上，照样推进进度。

- **像 App 一样用**：添加到主屏幕后全屏运行，可用 passkey（面容 / 触控 ID）登录。
- **轮到你时会提醒**：iPhone、iPad 和桌面浏览器都能收到系统推送（也支持 Bark、企业微信），点通知直达对应的会话或需求。
- **为触屏打磨**：长按卡片拖到别的列改状态、左右滑看截图、验收时滑动切换需求；该稳的地方不会乱缩放、乱回弹。

### 用 Apple Pencil 直接批注

<p align="center"><img src="docs/assets/annotate.gif" width="760" alt="用笔在截图上圈出数量输入框、画箭头、写批注。"></p>

在 agent 交来的截图上圈、框、画箭头、写字。笔画粗细跟随笔压，用过手写笔后自动忽略手掌；标注好的图会和你的意见一起送回 agent。手指、鼠标、触控板也都能用。

### 随手验收

<table>
  <tr>
    <td width="300"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/assets/phone-review-dark.png"><img src="docs/assets/phone-review-light.png" width="300" alt="手机上的验收界面：带测试结果和截图的时间线，底部是通过 / 退回修改。"></picture></td>
    <td>
      <ul>
        <li><b>拿证据说话</b>：agent 交测试结果、截图、录屏；声称有截图却没附图的证据会被拒收。</li>
        <li><b>一下通过或退回</b>：写几句或贴张图就能退回；通过后自动滑到下一条。</li>
        <li><b>看图选方案</b>：agent 交两三套带效果图的方案，点一下选定。</li>
        <li><b>批准方案可附言</b>：批准或拒绝都能附上说明和图片。</li>
      </ul>
    </td>
  </tr>
</table>

## 更多亮点

- **一支分工明确的团队，不是一个对话**：对会话说一句身份（`ks role`）——主调度（PM）、主助理（Aide）、顾问、评审、开发或轻接入（`lite`）——它就知道自己的活：主调度排期、派子任务、合并部署；主助理替你判断，在你授权的范围内代答；评审在成果到你面前之前先审一遍；开发负责实现。会话还能自报名字和说明（`--name` / `--note`、`ks session name`），泳道和团队消息按名字显示与寻址。子任务在后台跑，显示在会话泳道里。
- **会话之间能说话**：在需求下留言、点对点发消息（支持按名字或 `--project` 跨项目）或广播、看谁在线、消息有没有送达，都在只看的「通讯」页。「要动手」的消息会叫醒会话，「只告知」的不会。
- **资源库（图片、3D、音效、字体与 SVG）**：用 `asset.json` 推送素材（`ks asset push` / MCP `asset_push`，按 sha256 去重、断网排队补传）；按类别与细类浏览图片墙，3D 查看器支持动作动画、挂点组合预览与动作事件、按帧留意见，支持音效波形与响度试听、字体字形预览与沙箱 SVG；支持单件审片、批量审核、变体与取代，也能通过分享链接让访客查看、留意见或上传文件进待收队列。
- **凭据库**：会话用 `ks secret request` / `secret_request` 申请第三方凭据，你在网页填值并限定项目、允许的命令、有效期与是否可写入磁盘；`ks secret run` 只在授权范围内注入环境变量，已知敏感值在记录、推送和分享页里自动脱敏。
- **分享给你信任的人**：勾选计划、需求、会话，生成带名字的访客链接，可设访问密码和有效期。访客看到的是实时、只读的页面；他们写的留言先进待收队列，由你原样或改写后放进需求——没有你点头，什么都到不了 agent 那里。
- **原型直接在纸鸢里看**：agent 可以给需求、或给决策的每个选项附一个可交互的原型（HTML 页面加资源）。在纸鸢里全屏打开，跑在隔离的沙箱里，碰不到你的登录和接口，可切手机、平板、电脑的宽度预览。交之前用 `ks proto check` 自检。
- **一条命令升级**：`ks update` 拉取最新的 0.x 正式版、校验、替换 `ks`，并重启 Hub 和后台服务。
- **交出下一件事**：把需求交给会话；待办会在它空闲时整批送达，挂着 `ks wait` 的会话几秒内就开工。
- **受阻不挂着不放**：需求被设为受阻后，等的事一完成就自动解除；会话关联它开工，也会转为进行中。
- **分阶段的计划**：大目标拆成阶段，上一阶段你验收通过后，下一阶段才解锁。
- **每个会话实时可见**：最近的工具调用实时滚动，小圆环显示上下文占用；接入你自己的模型后，还有一句话进展摘要。
- **泳道时间线**：工作台每个会话一条泳道，按分钟汇总工具调用；中线以下画新算的 token（颜色按缓存命中率，冷启动有标记），后台命令（shell）每条一行，画起止、类型和结果，失败醒目、跑飞标黄。会话已结束、后台进程还在跑的「孤儿进程」单独列出，确认后可停止，也可忽略。
- **上下文圆环与建议压缩**：会话标题旁常显上下文圆环，接近阈值变黄、变红并标「建议压缩」，一键复制按身份生成的 `/compact` 命令。
- **会话交接**：会话上点「交接」，旧会话写下在做的、等你的、约定、下一步；在项目目录运行 `ks takeover <身份>` 开新会话接任，压缩后也会自动补回关键状态。旧版 MCP 用 `ks handoff` 写交接。
- **评审验证**：需求交验收后自动派给在线评审先审，审完才进你的「要你处理」（30 分钟没动静照常弹给你）；验收卡标出评审状态与结论。
- **告知类消息不叫醒**：团队消息和订阅事件分「要动手 / 只告知」两档，只告知的不叫醒会话，下次一并附上。
- **子任务模型策略**：项目设置里「经济 / 均衡 / 质量优先」三档，写进主调度、主助理、开发的身份提示词，决定派子任务时怎么选模型。
- **状态只认明确记录**：等你的类型、批准 / 拒绝、推荐选项都存成字段，对话里的一句问话不再被算成「在等你」。
- **多个 Claude 配置目录**：用 `CLAUDE_CONFIG_DIR` 开多套 Claude Code 时，`ks install --claude-dir` 逐个接入，会话卡片标出来源（见[安装说明](docs/install.zh-CN.md#多个-claude-配置)）。
- **顶部简报条与「暂时离开」**：工作台顶部常驻一行简报「谁写的 · 一句话结论 · 待你查看 n」，可轮播、点开看分层报告；点「暂时离开」后，主助理在授权范围内代答，推送只留硬规则和拿不准的，回来先看离开期间的报告。
- **统一的撤销期与草稿缓存**：所有判断动作共用一套撤销期，结果立刻到位；所有输入框的草稿统一缓存，关抽屉、刷新、换设备前都不会丢。
- **跨设备归成一个项目**：按 git remote 归并，笔记本和 Mac mini 上的同一个仓库就是同一个项目。
- **永不挡路**：hook 1.5 秒超时、出错放行；断网的设备先缓存事件，恢复后补传。
- **外置存储与加速地址**：附件和素材可放到外置硬盘（macOS 经固定启动器 `ks-launcher` 保持磁盘授权，提供 `scripts/migrate-storage.sh` 安全搬迁），设置页还可配置加速地址提速静态资源与附件加载。

## 工作原理

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-dark.zh-CN.svg">
  <img src="docs/assets/architecture-light.zh-CN.svg" alt="每台设备上的 Claude Code 与 Codex 连到 ks daemon；daemon 与 ks hub 通信；你在任意浏览器或手机上使用 Hub 的网页。">
</picture>

每台设备上的小 daemon 通过官方的 hooks 与 MCP 感知你的 agent，汇报给一台常开机器上的 Hub；你在任意浏览器里用 Hub 的网页。细节见[工作原理](docs/how-it-works.zh-CN.md)。

## 上手

**1. 安装 `ks`**：Hub 和每台写代码的设备都装（macOS 或 Linux）：

```bash
curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"
```

Windows 在 PowerShell 里运行 `irm https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.ps1 | iex`，只有一台 Windows 电脑时 Hub 和 daemon 装在一起，见[安装说明 · Windows](docs/install.zh-CN.md#windows)。

**2. 启动 Hub**：在一台常开的机器上运行，然后打开 `http://<hub>:7310`：

```bash
ks hub passwd && ks install --hub
```

**3. 接入每台设备**：在网页「设置 → 设备」点「接入设备」，弹出的指引按平台给出完整命令（PATH、后台服务、核对都在里面）。核心两步：

```bash
ks login --hub http://<hub>:7310 --token kst_xxx && ks install
```

`ks status` 显示 `"connected": true` 就连上了，打开 Claude Code、Codex 或 Antigravity，会话就会出现在工作台上。逐步说明、Linux 后台服务、DSH 与从源码构建见[安装说明](docs/install.zh-CN.md#3-每台开发设备)。

**升级**：在每台机器上运行 `ks update`：下载最新的 0.x 正式版、用 `SHA256SUMS.txt` 校验、替换 `ks`，再重启用这个 `ks` 的 Hub 和后台服务（`ks update --check` 只查不换）。0.2.0 及更早的版本还没有这个命令，重跑一次安装脚本即可，见[升级](docs/install.zh-CN.md#升级)。

## 订阅与账号安全

边界按各服务商的政策分别定，三家都不碰登录凭证、不代理模型流量。

- **Claude Code**：只使用官方文档化的扩展点（hooks、MCP 等）。每台设备**默认关闭**自动开会话；你在某台设备上打开后，纸鸢只在那台设备本机的 Rex 交互终端里用官方启动语法开会话，会消耗那台设备上你自己账号的额度；后续消息照旧经 hooks 和 `ks wait`，从不往终端里送键。
- **Antigravity**：每台设备默认允许自动开新会话，可在「设置 → 设备」关闭。托管会话使用本机订阅。**可写托管会话会跳过权限确认，后台服务也会自动批准收到的权限请求**。只在可信环境和项目中启用。
- **Codex**：每台设备**默认关闭**（关着时只观察、不驱动，需由你手动开启）。打开后可选在 Rex 交互终端里开会话，或沿用原有的 `codex exec`（官方文档支持的自动化接口，条款没有明文约定），都消耗你自己的额度。访客、分享与讨论一律不能触发开新会话。服务商文档支持某种用法，不等于认可所有第三方调度方式，请按自己的账号情况决定是否打开。

[详细说明](docs/how-it-works.zh-CN.md#账号安全边界)。

## 参与贡献

欢迎 issue 与 PR，见 [CONTRIBUTING.md](CONTRIBUTING.md)；安全问题请按 [SECURITY.md](SECURITY.md) 私下报告。

## 许可证

[AGPL-3.0-or-later](LICENSE)

<sub>感谢 [LINUX DO](https://linux.do) 社区。</sub>
