# 0.x 更新边界与停止维护说明

v0.10.5 于 2026 年 12 月 26 日结束 0.x 系列的常规维护。已有安装可以继续使用。新主版本需要单独安装，不会通过 `ks update` 接管现有安装、数据或授权。

## 选版规则

以仓库 `VERSION` 为 0.10.4 的代码为基线。发布时把版本号注入 `internal/version`，`ks version` 输出 `ks X.Y.Z (commit)`。源码构建可能是 `dev` 或 `git describe` 结果。网页包和 DSH 插件各有独立版本号，均不决定 ks 的选版。

- 设置 → 关于调用 `POST /api/about/check-update`。它和 `ks update [--check] [--force]` 都经 `internal/selfupdate.Check` 检查同一仓库的 `releases/latest` 跳转。仅规范的 `v0.X.Y` 正式标签可安装。其他主版本返回 `other_major`，网页隐藏更新命令，CLI 提示单独安装后正常退出，不下载、不替换、不重启。即使开发构建使用 `--force` 也一样。0.x 预发布、格式错误和错误跳转均拒绝。
- `Run` 对同版或更旧的目标不更新。可升级时按平台下载清单和包，校验 SHA256，提取并试运行临时文件的 `version`，匹配后替换，再由 CLI 调用 `RestartServices`。Windows 用先移走旧文件再改名的方式。网页每 30 秒以及回到前台时检查本站前端入口哈希，只提示刷新，不执行 ks 更新。
- `scripts/install.sh` 和 `scripts/install.ps1` 独立运行。自动选版遇跨代时给出提示并非零退出，不猜测旧版号。需要固定版本时，给脚本进程设置 `KS_VERSION=v0.10.5` 这样的正式标签，可跳过 latest 直接选择旧版，包括有意回退。显式跨代、路径、预发布和不规范标签均拒绝。包校验后先核对候选程序报告的版本，再写入安装目录。清单和包来自同一发布源，无法防御发布源本身失陷或伪造版本输出。
- `ks install` 管理本机接入和服务，不负责下载 ks。`ks uninstall` 默认清理设备端接入与 daemon，Hub 需另选 `ks uninstall hub`。卸载前用 `--dry-run` 确认范围，保留用户配置、备份与数据。它不会清除安装脚本写入的二进制和 PATH。旧版 Hook 匹配使用命令子串，新实现不应复用同一命令形态。切换项目时先停旧派发，再开启新派发。

## 未更新的客户端仍需发布端保护

在隔离站复现过最小反例。latest 指向 v1.0.0，同时提供符合旧命名的包和清单，包中程序也报告 1.0.0。未修补的检查返回 `newer`，执行更新替换了临时 ks 并调用重启回调，原 sh 脚本自动选版和显式指定也都会覆盖。不能假设用户都先装了收尾版。

1. 隔离发布工作流。从 v0.10.5 起，`.github/workflows/release.yml` 只响应 `v0.*` 标签推送，验证正式版本号与 VERSION 一致才允许以 `--latest` 发布。新系列不得使用它。旧仓库的 latest 保留给 0.x，优先拆分发布源。共用仓库时预览版标 prerelease，正式版也需显式避免接管旧 latest 并核验真实跳转。单靠标签名不能判定发布平台上的 prerelease 标志。
2. **即使按标签直取也不能命中旧包**。旧包为 `kitestring-X.Y.Z-{darwin,linux}-{arm64,amd64}.tar.gz`（内含 ks，macOS 另有 ks-launcher）或 `kitestring-X.Y.Z-windows-{arm64,amd64}.zip`（内含 ks.exe），共用 `SHA256SUMS.txt`。新系列更换制品名、可执行名和清单引用，不提供旧名兼容副本、别名、镜像重定向或覆盖旧标签。旧脚本可通过 KS_VERSION 绕开 latest，旧 Go 客户端会按清单精确查旧名。按旧安装文档，0.2.0 及更早版本还没有自更新命令，更依赖脚本入口。
3. 保留旧 README、网页接入指引引用的 `main/scripts/install.sh` 与 `main/scripts/install.ps1` 的 0.x 语义。新系列另开入口。保留已发布的 0.x 标签和校验文件。发布前分别验证默认源与镜像的最新跳转、旧脚本直取新标签失败、旧标签正常安装。源码构建、手工复制和部署脚本不经过此检查，须分离输出路径。

## 旧版占用的标识

| 范围 | 0.x 代码取值 |
| --- | --- |
| 程序与数据 | 默认 `~/.local/bin/ks` 或 `ks.exe`，macOS Hub 固定启动器 `$KS_HOME/bin/ks-launcher`。数据默认 `~/.kitestring`，daemon 支持 `KS_HOME`、兼容 `KITESTRING_HOME`。含 `config.json`、`daemon.db`、`hub.db`、`files/`、`secret.key`，Hub 可另配数据库和附件目录。部分日志、服务定义与 `claude-dirs.json` 固定使用默认目录。 |
| 系统服务 | 角色取 `daemon` 或 `hub`。launchd 为 `ai.nekro.kitestring.<角色>`，systemd 用户单元为 `kitestring-<角色>.service`，Windows 实际任务名为 `Kitestring <角色>`（空格，见 `taskName`）。 |
| 通信 | Hub 默认端口 7310，设备 WebSocket 路径 `/api/device/ws`，网页事件流 `/api/stream`，本地 `daemon.sock`、回环动态端口及 `daemon.http.json`。未在仓库找到自定义深链协议注册。 |
| 接入 | `ks hook <工具> <事件>`，MCP `kitestring`、`ks mcp`，Claude 放行项 `mcp__kitestring`、`Bash(ks *)`，Codex 托管块与 `rules/kitestring.rules`。AGY 插件 `kitestring`、权限标识 `kitestring_kitestring`，DSH 包 `kitestring-dsh`、插入 ID `kitestring`、目录 `$KS_HOME/dsh-plugin`。 |
| 浏览器与凭据 | 网页存储键族 `ks.*`、`ks-*`，PWA 作用域 `/`，缓存 `ks-public-v1`、`ks-assets-v2`，旧 SW 清理同前缀缓存。会话 Cookie `ks_session`，设备、访客、Hook 前缀分别为 `kst_`、`kss_`、`ksh_`。Passkey RP ID 取主机名。只换端口无法隔离 Cookie 和 RP ID，应分开主机名及凭据命名。 |

## 本地回归

测试用 `httptest` 回环发布站、临时目录和合成包。不要把命令扩大成整个 scripts 包的测试。已有依赖可用时执行以下命令，PowerShell 用例要求 Unix 环境中有 `pwsh`，缺失时会标记跳过。

```sh
go test -p 1 -count=1 ./internal/selfupdate
go test -p 1 -count=1 ./internal/hub ./internal/install -run '^(TestAboutAndCheckUpdate|TestUninstallOneThenAll|TestClaudeAllowRulesInstallReinstallUninstallAndStatus)$'
go test -p 1 -count=1 -v ./scripts -run '^(TestInstallShModifyPath|TestInstallMajorBoundary)$'
```

- Go 覆盖正常升级和重启回调、只查、强制、版本比较、校验失败、缺包、版本不符、错误跳转。跨代和无效候选只允许查询 latest，模拟 Windows 时连旧文件清理也不执行。
- 两个脚本覆盖 latest 跨代、显式跨代、自动及指定预发布、嵌套路径、错误指定、包内版本不符、latest 跨代时固定 0.x、正常 0.x。PowerShell 测试在写入用户 PATH 前截断，ZIP 内为可执行脚本。
- macOS 本地另用当前源码编译 ks，从模拟站安装到空目录。v1 下分别执行检查、更新和强制更新，三次均只查询 latest，文件哈希未变。以临时配置执行 `ks install codex` 和 `ks uninstall codex`，验证第三方规则和备份保留。未启动真实 Codex。
- 以上不能验证线上发布跳转、真实系统服务重启或卸载、原生 Windows、Linux 或真实浏览器交互。测试不使用正式数据和付费服务。
