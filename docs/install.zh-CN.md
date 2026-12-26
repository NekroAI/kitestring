# 安装 Kitestring

> **0.x 维护公告**　v0.10.5 是本系列最后一个常规维护版本。已有安装可以继续使用。建议在每台设备上运行 `ks update --check`，确认目标版本后运行 `ks update`。1.0 需要单独安装，不会通过此命令接管现有环境。 安装特定版本时可把 `KS_VERSION` 设为 `v0.10.5`。切换前请备份数据目录、密钥和外置附件。

[English](install.md) · 中文

Kitestring 是一个二进制 `ks`，支持 macOS、Linux 与 Windows（arm64 / x64；Windows 见 [Windows](#windows)）。一台常开的机器运行 **Hub**；每台跑 Claude Code、Codex 或 Antigravity 的机器运行 **daemon**。

## 1. 安装 `ks`

```sh
curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"
```

脚本按系统和架构下载对应版本，用 `SHA256SUMS.txt` 校验后装到 `~/.local/bin/ks`，并在安装目录不在 `PATH` 中时自动写入当前 shell 配置文件（`~/.zshrc`、`~/.bash_profile` / `~/.bashrc`、`~/.config/fish/config.fish` 或 `~/.profile`）。`KS_VERSION=v0.1.0` 可固定版本，`KS_INSTALL_DIR` 可改安装目录，`KS_NO_MODIFY_PATH=1` 可跳过修改配置文件。之后升级用 `ks update`（见[升级](#升级)）。

想手动安装：从 [Releases](https://github.com/NekroAI/kitestring/releases/latest) 下载 `kitestring-<版本>-<darwin|linux>-<arm64|amd64>.tar.gz`，对照 `SHA256SUMS.txt` 校验，把 `ks` 放到固定位置——`ks install` 会把它的绝对路径写进 agent 配置，之后不要再移动。

## 2. Hub（一台常开的机器）

```sh
ks hub passwd                                                  # 设置网页登录密码
ks install --hub                                               # 注册为常驻服务，监听 0.0.0.0:7310
```

浏览器打开 `http://<hub 地址>:7310` 登录。要从外网访问，请放在带 HTTPS 的反向代理后面，或自行映射端口。

### 附件目录

附件、原型包和缩略图默认存在数据库旁的 `~/.kitestring/files`。系统盘空间紧张时，可以放到别的磁盘（例如常接的外置硬盘），数据库仍留在原处：

```sh
mkdir -p /Volumes/DataSSD/kitestring-files                     # 目录要先建好
ks install --hub \
  --hub-files-dir /Volumes/DataSSD/kitestring-files            # 写进常驻服务的 --files-dir
```

也可以直接运行 `ks hub serve --files-dir <目录>`，或设置环境变量 `KS_FILES_DIR`（`--files-dir` 优先）。之后重跑 `ks install --hub` 不带 `--hub-files-dir` 时，沿用已安装服务里配置的目录，不会改回默认；要改回默认写 `--hub-files-dir default`（目录名恰好叫 default 时写成 `./default`）。

慢请求日志：Hub 把超过阈值（默认 500ms）的请求和数据库操作写进 hub.log（「请求慢」写路径、耗时和排队等数据库连接的次数，「数据库操作慢」写语句和调用点），便于排查页面变慢。阈值用 `ks hub serve --slow 1s` 或环境变量 `KS_SLOW` 调整，`0` 关闭。

- 指定的目录必须已经存在，Hub 不会替你创建：外置硬盘没挂上时，在挂载点下建目录会把附件悄悄写到系统盘。
- 目录不存在、不能写、macOS 未允许访问，或检查超过 5 秒无响应（多半在等 macOS 的授权弹窗）时，Hub 照常启动，但拒收上传，日志写明原因，「设置 → 账户 → 附件存储」显示「存储不可用」、原因和授权办法；不可用期间每 30 秒、每次上传前都会再检查，硬盘重新挂上或授权后不用重启。
- 改目录前已有的附件可以留在 `~/.kitestring/files`，照常能看（只读，新附件只写到新目录）；想搬过去见下面「把附件和部署备份搬到别的磁盘」。
- 「设置 → 账户 → 附件存储」显示当前存储位置和已用量。
- **附件不在部署备份范围内**：`scripts/deploy.sh` 只备份程序和数据库，附件目录（无论默认还是指定）需要自行备份。

### Hub 的启动器（macOS）

macOS 上 Hub 常驻服务经一个固定的小启动器运行：`~/.kitestring/bin/ks-launcher`（设了 `KS_HOME` 时是 `$KS_HOME/bin/ks-launcher`）。它只做一件事：启动后面的 `ks hub serve …`，转发停止信号，返回同样的退出码（源码在 `cmd/ks-launcher`）。

- **为什么要它**：附件目录在外置硬盘上时，macOS 要求常驻服务获得访问授权，没授权时文件操作会卡住、等系统弹窗。`ks` 是临时签名的，系统按文件内容认它，每次升级或部署换了 `ks`，授权就失效。授权给从不更新的启动器以后，挂在它下面的新版 `ks` 照样能访问，授权一次就一直有效。
- **怎么装**：`ks install --hub` 在启动器不存在时自动装（来源是 `ks` 旁边的 `ks-launcher`，macOS 安装包里自带；从源码部署时 `scripts/deploy.sh` 会装），服务的启动命令写成 `<ks-launcher> <ks> hub serve …`。只有 Hub 经启动器运行：只有 Hub 读写附件目录，后台服务保持原样。
- **怎么授权**：第一次访问外置硬盘时会弹出询问，允许即可；也可以先在「系统设置 → 隐私与安全性 → 完全磁盘访问权限」里点「+」加入 `~/.kitestring/bin/ks-launcher`（在文件选择框里按 ⌘⇧G 输入路径）并打开开关，或在「文件与文件夹」里允许 ks-launcher 访问「可移除的宗卷」。没授权时「设置 → 账户 → 附件存储」显示「存储不可用」和这段办法，授权后自动恢复。
- **不能替换**：`ks install` 和 `scripts/deploy.sh` 都只在它不存在时安装，已有的绝不替换（和新构建的内容不同也只提示）。不要手动覆盖它；`ks uninstall` 也不删它。
- **从源码部署要先初始化专用签名钥匙串**：第一次用 `scripts/deploy.sh` 部署前，先运行一次 `scripts/codesign-init.sh`，新建纸鸢专用签名钥匙串 `~/Library/Keychains/kitestring-signing.keychain-db`，随机生成密码存入登录钥匙串（仅授权 `/usr/bin/security` 静默读取），并生成一张本机自签名代码签名证书「Kitestring Local Signing」导入专用钥匙串、设好私钥分区列表（已有就复用，不需要在终端输入任何密码；登录钥匙串锁着时会说明原因并退出，在这台 Mac 的桌面上登录后重跑）。之后每次部署都会静默取出密码解锁专用钥匙串，用 `--keychain` 指定它给 `ks` 签名（标识 `ai.nekro.kitestring`），签完立即锁回——既让 macOS 按证书认 `ks`、授权一次后续部署不失效，也不再弹出钥匙串授权窗。专用钥匙串或密码条目缺失时部署在构建前就失败退出，签名失败时停在替换之前，都不会退回临时签名。若之前按旧方式在登录钥匙串里建过证书，运行 `scripts/codesign-init.sh` 会自动迁移到专用钥匙串（因换成新证书，首次部署后 macOS 会再询问一次外接盘等目录授权；需重建时可加 `--reset`）。说明：为了免弹窗，专用钥匙串密码允许本机以当前用户身份调用的 `/usr/bin/security` 静默读取（即同用户下其他进程也可读出并用同一张本机自签证书签名）；这对本机自用签名证书是可接受的取舍。
- **被删或换掉之后**：重跑 `ks install --hub`（或部署）会装一份新的，要按上面的办法重新授权一次，并在「系统设置」里删掉旧的那条。
- **托管会话内部署自动脱离 daemon（macOS）**：由 `ks daemon` 托管启动的会话（`agy acp` / `codex`）位于 `ai.nekro.kitestring.daemon` 的 launchd job 内，直接同步 `bootout` 会把自身连同部署脚本一起杀掉、走不到 `bootstrap`。`scripts/deploy.sh` 与 `ks update` 会检测是否处于 daemon 服务内（`KS_MANAGED_BY_DAEMON=1` 或祖先进程命中 daemon），命中时自动转交独立的一次性 launchd 任务完成完整重启、核对与失败回滚；日志保留在 `~/.kitestring/logs/deploy-last.log`。

已注册过 Hub 服务的机器切换到启动器：部署（或升级）后运行一次 `ks install --hub`，附件目录沿用原来的配置；然后按上面的办法授权。

### 把附件和部署备份搬到别的磁盘

`scripts/deploy.sh` 的部署备份（旧程序、数据库、DSH 插件副本）默认在 `~/.kitestring/backups`。可以换到别的目录：环境变量 `KS_BACKUP_DIR`，或把路径写进 `~/.kitestring/backup-dir` 文件（第一行，之后每次部署都用它）。指定的目录必须已存在且能写；外置硬盘没挂上时部署在构建前就失败退出，什么都不改，也不会改写到默认目录。仍保留最近 10 份（`KS_KEEP_BACKUPS`），回滚从这个目录取旧程序。

已有的附件和备份用 `scripts/migrate-storage.sh` 搬：完整拷贝，核对文件数和每个文件的 sha256，核对记录写到 `~/.kitestring/migrations/`；核对通过才提示下一步，删除旧副本要单独一步并显式确认。各步都支持 `--dry-run`。以外置硬盘 `/Volumes/DataSSD` 为例：

```sh
mkdir /Volumes/DataSSD/kitestring                                        # 上一层要先建好
scripts/migrate-storage.sh copy ~/.kitestring/files   /Volumes/DataSSD/kitestring/files
scripts/migrate-storage.sh copy ~/.kitestring/backups /Volumes/DataSSD/kitestring/backups
# 两个都显示「结果：通过」后切换配置
ks install --hub --hub-files-dir /Volumes/DataSSD/kitestring/files
echo /Volumes/DataSSD/kitestring/backups > ~/.kitestring/backup-dir
# 在「设置 → 账户 → 附件存储」确认位置，打开几个新旧附件看看；再拷一次补上期间新增的文件
scripts/migrate-storage.sh copy ~/.kitestring/files /Volumes/DataSSD/kitestring/files
scripts/migrate-storage.sh delete-old ~/.kitestring/files   /Volumes/DataSSD/kitestring/files   --confirm-delete-old
scripts/migrate-storage.sh delete-old ~/.kitestring/backups /Volumes/DataSSD/kitestring/backups --confirm-delete-old
```

`verify` 只核对、不拷贝。核对的标准是旧目录里每个文件在新目录里都有且 sha256 一致；新目录多出来的文件（切换后新传的附件）会列出数量，但不算不通过。

## 3. 每台开发设备

在网页「设置 → 设备」点「接入设备」，起个名字。弹出的接入指引按平台和你用的工具给出完整命令，照着执行就能连上；令牌只在这时显示一次。还没连上的设备，列表里显示「已创建，等它连上」，点「接入指引」可以再打开（不再显示令牌）。下面是同样的步骤。

**1. 安装 `ks`**（安装到 `~/.local/bin` 并自动写入 shell 配置，末尾的 `export` 让当前终端立即可用）：

```sh
curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"
```

最小化的 Linux 可能没有 curl，先装上（如 `sudo apt update && sudo apt install -y curl`）。

**2. 登录到 Hub**：地址填别的设备能访问的 Hub 地址，不要用 `127.0.0.1` 或 `localhost`。

```sh
ks login --hub http://<hub 地址>:7310 --token kst_xxx
```

**3. 接入工具，启动后台服务**：

```sh
ks install                    # 接入全部设备端组件（Claude Code / Codex / Antigravity / daemon）
ks install agy                # 只接入 Antigravity（等同 ks install --agy）
ks install claude daemon      # 只接入 Claude Code 并注册 daemon
ks install codex daemon       # 只接入 Codex 并注册 daemon
```

`ks install` 写入 hook 和 MCP（改动前自动备份，`--dry-run` 先预览，`ks uninstall` 撤销），并把 daemon 注册成常驻服务：macOS 用 launchd，登录后自动启动；Linux 用 systemd 用户服务。接入 Claude Code 需要终端里能运行 `claude`。

Linux 服务器上要开机就启动、退出登录也不停，再执行一次：

```sh
sudo loginctl enable-linger "$USER"
```

没有 systemd 的环境（如 Docker 容器）里，`ks install` 会报找不到 `systemctl`，hook 和 MCP 照常写入。这时手动启动 daemon，它不会开机自启：

```sh
nohup ks daemon >> ~/.kitestring/daemon.log 2>&1 &
```

**4. 仅 Codex**：打开 codex，输入 `/hooks`，把 `ks hook codex` 开头的各条都设为信任。不信任的话，Codex 会话不会出现在纸鸢。

**5. 核对**：

```sh
ks status
```

输出里有 `"connected": true` 就连上了。网页设备列表里这台设备变成「在线」，带上主机名、平台和版本。之后开一个 Claude Code、Codex 或 Antigravity 会话，几秒内出现在工作台。

- 报连不上 `daemon.sock`：daemon 没启动，回到第 3 步（容器里用 `nohup` 那行）。
- `"connected": false`：Hub 地址或令牌不对。日志在 `~/.kitestring/logs/daemon.log`（macOS），Linux 用 `journalctl --user -u kitestring-daemon -n 50`。

接入 DSH 见下面的 [DeepSeek Harness（DSH）](#deepseek-harnessdsh)。

## Windows

支持 Windows 10 1809 及以上、Windows 11（x64 / arm64）。Hub 和 daemon 都能跑在 Windows 上；只有一台 Windows 电脑时，两者装在同一台即可。以下命令都在 PowerShell 里执行，不需要管理员权限。

**1. 安装 `ks`**：

```powershell
irm https://raw.githubusercontent.com/NekroAI/kitestring/v0.10.5/scripts/install.ps1 | iex
```

装到 `~\.local\bin\ks.exe`，并加入用户的 PATH（之后打开的终端都能用）。`$env:KS_VERSION`、`$env:KS_INSTALL_DIR` 的用法同 macOS / Linux。手动安装时下载 `kitestring-<版本>-windows-<amd64|arm64>.zip`，把 `ks.exe` 放到固定位置。

**2. 只有一台电脑：Hub 和 daemon 装在一起**

```powershell
ks hub passwd
ks install --hub   # Hub 常驻
```

浏览器打开 `http://127.0.0.1:7310` 登录，在「设置 → 设备」接入这台电脑本身，按指引里的 Windows 命令执行（`ks login --hub http://127.0.0.1:7310 --token …` 后 `ks install`）。要用手机访问，第一次启动 Hub 时 Windows 防火墙会询问是否允许 ks 访问网络，选允许（局域网用「专用网络」），手机上打开 `http://<电脑的局域网地址>:7310`。

**3. 常驻服务**：`ks install` 用「任务计划程序」注册当前用户的任务 `Kitestring daemon`（Hub 是 `Kitestring hub`），登录 Windows 后在后台运行、不弹窗口，退出时一分钟后自动重启。不想随登录启动：

```powershell
ks install --autostart=false    # 只注册，不随登录启动；需要时 schtasks /run /tn "Kitestring daemon"
```

日志在 `~\.kitestring\logs\daemon.log`（Hub 是 `hub.log`）。`ks uninstall` 删掉任务和写入的配置。

**4. 接入 Claude Code、Codex、Antigravity 与 DSH**：Windows 上的 Claude Code 用 Git Bash 或 PowerShell 跑 hook，`ks install` 写成直接启动 `ks.exe` 的形式，两种都能用。Codex 同样要在 `/hooks` 里把 `ks hook codex` 开头的各条设为信任。DeepSeek Harness（DSH）桌面版和网页版同样支持 Windows：打开一次 DSH 完成初始化后运行 `ks install dsh`，重启桌面版即可生效（纸鸢通过仅限本机 `127.0.0.1` 的私有令牌通道与 DSH 插件通信）。

## 多个 Claude 配置

如果你用不同的配置目录开 Claude Code（比如用 shell 函数设置 `CLAUDE_CONFIG_DIR`），需要把每个目录手动接入，纸鸢不会自动发现。

```sh
claude-x() ( export CLAUDE_CONFIG_DIR="$HOME/.claude-x"; export ANTHROPIC_BASE_URL=…; export ANTHROPIC_API_KEY=…; command claude "$@" )

ks install --claude-dir ~/.claude-x --launcher claude-x   # --launcher 可省；多个目录就重复写成对的参数
ks install --status                                        # 逐个目录列出 hook、MCP、权限是否到位，以及相对 ~/.claude 缺了什么
ks uninstall --claude-dir ~/.claude-x                      # 只移除这一个目录；不带参数的 ks uninstall 移除全部
```

- 目录列表记在本机 `~/.kitestring/claude-dirs.json`，之后不加参数重跑 `ks install`（或升级）会给 `~/.claude` 和列表里所有目录一起更新。当前 shell 里设了 `CLAUDE_CONFIG_DIR` 时也一并接入。`--dry-run` 按目录分别列出改动。
- 每个目录都会写入 hooks、`mcp__kitestring` 权限白名单和 user scope 的 MCP 注册（执行 `claude mcp add` 时带上对应的 `CLAUDE_CONFIG_DIR`）。
- 非默认目录的会话，卡片上有一个写目录名的小标签（去掉开头的点，如 `claude-x`），会话详情的客户端一行写成「Claude Code · claude-x · …」；默认的 `~/.claude` 不额外标注。
- 「复制恢复命令」：配了启动命令给 `<启动命令> --resume <id>`，没配给 `CLAUDE_CONFIG_DIR=<目录> claude --resume <id>`（需要这个目录里已有登录凭证）。
- 不碰凭证：只上报目录路径和显示名，`ANTHROPIC_API_KEY`、`ANTHROPIC_BASE_URL` 不读、不存、不写日志。

哪些共用、哪些隔开：Hub、会话列表、需求和决策数据、角色提示词（由 Hub 注入）对所有目录都一样；用户级 `CLAUDE.md`、项目记忆、自定义子 Agent、skills 和登录凭证按配置目录隔开。`ks install --status` 会列出 `~/.claude` 里有、这个目录里缺的项。个人偏好想共用，请自己建软链接，例如 `ln -s ~/.claude/CLAUDE.md ~/.claude-x/CLAUDE.md`（纸鸢不会替你建）。

## DeepSeek Harness（DSH）

DSH 会话也能上墙：通过纸鸢内置的 Host 插件（`dsh-plugin/`）接入，支持 macOS、Linux 与 Windows（桌面版 `desktop` 与网页版 `web` 均适用）。它走 DSH 自己的会话事件和 `agent.followup()` / `steer()`，不需要 `ks wait` 进程——插件在两轮之间挂着一个 `/wait`，你在纸鸢上答复时唤醒同一个 agent（正在跑的一轮在下一步就收到）。

**新设备快速接入（macOS / Linux / Windows 通用）**：

1. 确保本机已装好 `ks` 且 `ks status` 已连接；先打开一次 DeepSeek Harness 桌面版（或运行一次 `dsh --profile web`）完成配置初始化。
2. 在设备终端运行一条命令（插件已内嵌在 `ks` 二进制中，无需拉取源码）：

```sh
ks install dsh                         # 自动释放同版本插件到 $KS_HOME/dsh-plugin，并接入全部已初始化的 desktop / web 配置
ks install dsh --dsh-profile desktop   # 仅接入指定配置
ks install --status                    # 检查各配置的接入状态
ks uninstall dsh                       # 移除本机 DSH 插件与配置项
```

3. 桌面版重启 DeepSeek Harness 后生效；网页版（`web`）几秒内自动热重载生效。升级 `ks` 后，`ks daemon` 重启会自动刷新托管的 `$KS_HOME/dsh-plugin` 副本，无需重新执行 `git clone`。

开发调试插件源码时，仍可用 `scripts/install-dsh-plugin.sh --profile web --dev` 直接软链接仓库工作区的 `dsh-plugin/`（软链接不会被 `ks install dsh` 或升级覆盖）。

接入后会话会带 DSH 标记出现在工作台上。DSH 的 shell 里能正常使用 `ks role …`（插件注入根会话键 `DSH_KITESTRING_SESSION`，子代理里、从 Claude Code 终端启动的 DSH 里也认对）；不要在那里运行 `ks wait`——daemon 会立即返回并说明待命由插件负责。Windows 上 `ks daemon` 会额外在 `127.0.0.1` 随机端口起带私有令牌的本机回环通道（`$KS_HOME/daemon.http.json`，仅当前用户可读）供 DSH 插件连接，重启 daemon 后插件自动重读恢复。

插件会报 token 用量和上下文大小（会话圆环），Host 进程消失时会结束它承载的所有会话。从纸鸢创建/恢复 DSH 会话、原生审批双向同步还没有做。

## 会话交接

压缩或换会话时可以交接：在网页会话上点「交接」，旧会话写下结构化交接；在项目目录运行 `ks takeover <身份>`（如 `ks takeover pm`，`--tool codex` 或 `--tool agy` 分别用 Codex 或 Antigravity 开，`--print` 只打印命令）启动接任会话。旧版 MCP 没有 `handoff_write` 时，旧会话可用 `ks handoff --doing … --next …` 写交接。流程详见 [roles.md](roles.md)。

## 升级

运行 `ks update`：下载最新的 0.x 正式版、用 `SHA256SUMS.txt` 校验、替换 `ks`，再重启用这个 `ks` 的 Hub 和后台服务（launchd / systemd / 任务计划程序）。`ks update --check` 只查有没有新版本。从源码构建的开发版默认不更新，加 `--force` 才换成发布版。

0.2.0 及更早的版本还没有 `ks update`：重跑安装脚本，再重启常驻服务：macOS 再运行一次 `ks install`；Linux 运行 `systemctl --user restart kitestring-daemon`（Hub 所在机器再重启 `kitestring-hub`）。

本机数据都在 `~/.kitestring`（可用 `KS_HOME` 覆盖），升级时保留。

## 从源码构建

```sh
# 需要 Go 1.27+、Node 22+、pnpm
cd web && pnpm install && pnpm build && cd ..
make build        # 产物：bin/ks（已内嵌网页前端）
```
