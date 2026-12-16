#!/usr/bin/env bash
# 纸鸢本机部署：构建 -> 备份 -> 替换 -> 重启 -> 核对，任一步不对就回滚并以非零状态退出。
# 替换时一并更新 $KS_HOME/dsh-plugin（DSH 插件的稳定副本，install-dsh-plugin.sh 链接的就是它），
# 回滚时恢复成上一份；这样仓库工作区里的开发改动不会被热加载进在用的 DSH Host。
#
# 用法：scripts/deploy.sh [--dry-run] [<git 提交>]
#   不带提交参数时部署当前工作区（HEAD）；带提交参数时在临时 worktree 里构建该提交。
#
# 环境变量（演示 / 试跑时覆盖）：
#   KS_HOME           本机数据目录，默认 ~/.kitestring
#   KS_BIN            安装路径，默认 ~/.local/bin/ks
#   KS_HUB_URL        Hub 地址，默认 http://127.0.0.1:7310
#   LAUNCHD_PREFIX    launchd 域，默认 gui/$(id -u)
#   LAUNCHD_HUB       hub 服务名，默认 ai.nekro.kitestring.hub
#   LAUNCHD_DAEMON    daemon 服务名，默认 ai.nekro.kitestring.daemon
#   KS_LAUNCHCTL      launchctl 命令，默认 launchctl（试跑可换成空操作脚本）
#   KS_EXPECT_COMMIT  部署后核对用的期望提交号，默认取构建目录的 HEAD（试跑造失败用）
#   KS_BACKUP_DIR     部署备份目录（旧程序、数据库、DSH 插件副本），见下面「备份目录」
#   KS_KEEP_BACKUPS   备份目录里 ks-*、hub-*.db、dsh-plugin-* 各保留最近几份，默认 10
#   KS_VERIFY_TIMEOUT 部署后等待服务就绪的秒数，默认 30
#   KS_LAUNCHER       Hub 的固定启动器，默认 $KS_HOME/bin/ks-launcher（只用于 macOS，见下面「启动器」）
#   KS_HUB_PLIST      hub 服务的 plist，默认 ~/Library/LaunchAgents/$LAUNCHD_HUB.plist（用来提示是否已经经启动器运行；缺 ProcessType 时补上，见下面「Hub 的 ProcessType」）
#   KS_DAEMON_PLIST   daemon 服务的 plist，默认 ~/Library/LaunchAgents/$LAUNCHD_DAEMON.plist（daemon 用它 bootout + bootstrap 重启，见下面「daemon 的重启」）
#   KS_CODESIGN_IDENTITY 给 ks 签名用的证书名，默认 Kitestring Local Signing（见下面「签名」）
#   KS_SIGNING_KEYCHAIN  纸鸢专用签名钥匙串，默认 ~/Library/Keychains/kitestring-signing.keychain-db（R-648）
#   KS_LOGIN_KEYCHAIN    存放专用钥匙串密码的登录钥匙串，默认 ~/Library/Keychains/login.keychain-db（R-648）
#   KS_KEYCHAIN_SERVICE  登录钥匙串里密码条目的 service，默认 ai.nekro.kitestring.codesign
#   KS_KEYCHAIN_ACCOUNT  登录钥匙串里密码条目的 account，默认 kitestring-signing
#   KS_CODESIGN       codesign 命令，默认 codesign（测试换成假脚本）
#   KS_SECURITY       security 命令，默认 security（查证书、取密码、解锁/锁回专用钥匙串；测试换成假脚本）
#
# 备份范围：只备份程序（ks）、DSH 插件和数据库（hub.db），不备份附件。
# 附件（附件、原型包、缩略图）默认在 $KS_HOME/files；Hub 服务用 --files-dir 或 KS_FILES_DIR
# 指定了别的目录（如外置硬盘，见 docs/install.zh-CN.md「附件目录」）时在那个目录。两种情况都不在部署备份里，需要自行备份。
# 部署不读写附件目录；外置硬盘没挂上时 Hub 照常启动、核对照常通过，只是拒收上传（设置页显示「存储不可用」）。
#
# 备份目录（R-354）：按顺序取 环境变量 KS_BACKUP_DIR、文件 $KS_HOME/backup-dir 第一行写的路径（可用 ~/ 开头），
# 都没有时用 $KS_HOME/backups。放到外置硬盘上时写进 $KS_HOME/backup-dir，之后每次部署都用它，不用每次带环境变量：
#   echo /Volumes/DataSSD/kitestring/backups > ~/.kitestring/backup-dir
# 指定的目录必须已存在且能写，部署不替你创建（外置硬盘没挂上时在挂载点下建目录会写到系统盘）；
# 不可用时部署在构建之前就失败退出，什么都不改，也不改写到默认目录。回滚从这个目录取旧程序。
# 把已有备份搬过去用 scripts/migrate-storage.sh（拷贝并核对文件数和 sha256，见 docs/install.zh-CN.md「附件目录」）。
#
# 启动器（R-354，macOS）：Hub 服务经固定启动器 $KS_HOME/bin/ks-launcher 运行，macOS 的访问授权（外置硬盘）记在它上面。
# 部署在替换程序之前用 scripts/install-launcher.sh 安装（没有时）和核对（可执行）它，绝不替换已有的那份，
# 内容和新构建的不同也只提示——替换后授权失效，要在系统设置里重新允许。见 docs/install.zh-CN.md「Hub 的启动器」。
#
# Hub 的 ProcessType（R-382，macOS）：ks install 生成的 hub plist 带 ProcessType Interactive，让 Hub 和全量测试 / 构建
# 抢 CPU 时仍按前台应用调度。之前装的 plist 没有这一项时，部署在替换程序之后补上（先备份到备份目录 hub-plist-<时间>.plist），
# 这次 hub 改用 bootout + bootstrap 重启（kickstart 不重读 plist），bootstrap 报 5 / 37 时重试（R-367）；
# 回滚时连 plist 一起恢复。已有 ProcessType 的不动，照旧 kickstart。
#
# daemon 的重启（R-386，macOS）：daemon 直接运行 $KS_BIN，部署和回滚换了程序后都用 bootout + bootstrap 重启（报 5 / 37 时重试），
# 不用 kickstart -k——launchd 按程序签名记的启动约束（LWCR）在换程序后可能要不回来，daemon 会一直 spawn failed（退出码 78），
# 原因见 restart_daemon 的注释。没有 $KS_DAEMON_PLIST 时退回 kickstart -k。hub 经启动器运行、启动器不换，不受影响。
#
# 托管会话内执行部署的脱离保护（macOS）：由 ks daemon 拉起的托管会话（agy acp / codex）运行在 ai.nekro.kitestring.daemon
# 的 launchd job 内。若在其中直接执行 launchctl bootout，launchd 与 daemon 停机流程会立刻杀掉托管会话和部署脚本自身，
# 导致后续 bootstrap、核对与回滚全部中断、本机 daemon 停在卸载态。部署前会检测当前进程是否位于 daemon 服务内（环境变量
# KS_MANAGED_BY_DAEMON=1 或祖先 PID 命中 daemon 主进程）；命中时自动创建独立的一次性 launchd 任务（不在 daemon job 内）
# 接管完整部署流程（构建 -> 替换 -> bootout + bootstrap -> 核对 -> 失败回滚），日志写到 $KS_HOME/logs/deploy-detached-*.log
# 并同步更新 $KS_HOME/logs/deploy-last.log。
#
# 签名（R-641 / R-648，macOS）：编译后、替换前用纸鸢专用签名钥匙串（默认 ~/Library/Keychains/kitestring-signing.keychain-db）
# 里的固定证书给新构建的 ks 签名（--identifier ai.nekro.kitestring），签名前从登录钥匙串静默取出随机密码解锁、
# 用 --keychain 指定专用钥匙串签名、签完立即锁回，再用 codesign --verify --strict 与 -dv 核对。
# 这样既避免每次部署重编让隐私授权失效，也因私钥设好了分区列表而不再弹出钥匙串授权窗。
# 专用钥匙串与证书由 scripts/codesign-init.sh 一次性建好；部署在构建之前先查专用钥匙串、证书和密码条目是否就绪（--dry-run 也查），
# 缺失或签名失败就非零退出、走回滚（这一步在替换之前，线上程序不动），绝不退回临时签名。试跑环境（KS_BIN 等）同样签名。
set -euo pipefail

ORIG_ARGS=("$@")
DRY=0
TARGET=""
for a in "$@"; do
  case "$a" in
    --dry-run) DRY=1 ;;
    -h | --help) sed -n '2,69p' "$0"; exit 0 ;;
    -*) echo "未知参数：$a" >&2; exit 2 ;;
    *) TARGET="$a" ;;
  esac
done

KS_HOME="${KS_HOME:-$HOME/.kitestring}"
KS_BIN="${KS_BIN:-$HOME/.local/bin/ks}"
KS_HUB_URL="${KS_HUB_URL:-http://127.0.0.1:7310}"
LAUNCHD_PREFIX="${LAUNCHD_PREFIX:-gui/$(id -u)}"
LAUNCHD_HUB="${LAUNCHD_HUB:-ai.nekro.kitestring.hub}"
LAUNCHD_DAEMON="${LAUNCHD_DAEMON:-ai.nekro.kitestring.daemon}"
KS_LAUNCHCTL="${KS_LAUNCHCTL:-launchctl}"
KS_VERIFY_TIMEOUT="${KS_VERIFY_TIMEOUT:-30}"
KS_LAUNCHER="${KS_LAUNCHER:-$KS_HOME/bin/ks-launcher}"
KS_HUB_PLIST="${KS_HUB_PLIST:-$HOME/Library/LaunchAgents/$LAUNCHD_HUB.plist}"
KS_DAEMON_PLIST="${KS_DAEMON_PLIST:-$HOME/Library/LaunchAgents/$LAUNCHD_DAEMON.plist}"
KS_KEEP_BACKUPS="${KS_KEEP_BACKUPS:-10}"
KS_CODESIGN_IDENTITY="${KS_CODESIGN_IDENTITY:-Kitestring Local Signing}"
KS_SIGNING_KEYCHAIN="${KS_SIGNING_KEYCHAIN:-$HOME/Library/Keychains/kitestring-signing.keychain-db}"
KS_LOGIN_KEYCHAIN="${KS_LOGIN_KEYCHAIN:-$HOME/Library/Keychains/login.keychain-db}"
KS_KEYCHAIN_SERVICE="${KS_KEYCHAIN_SERVICE:-ai.nekro.kitestring.codesign}"
KS_KEYCHAIN_ACCOUNT="${KS_KEYCHAIN_ACCOUNT:-kitestring-signing}"
KS_CODESIGN="${KS_CODESIGN:-codesign}"
KS_SECURITY="${KS_SECURITY:-security}"
CODESIGN_ID="ai.nekro.kitestring"
KEYCHAIN_UNLOCKED=0
export KS_HOME

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TS="$(date +%Y%m%d-%H%M%S)"
# 备份目录（R-354）：KS_BACKUP_DIR > $KS_HOME/backup-dir > $KS_HOME/backups
BACKUP_DIR_FILE="$KS_HOME/backup-dir"
BACKUP_DIR_FROM=""
if [ -n "${KS_BACKUP_DIR:-}" ]; then
  BACKUP_DIR="$KS_BACKUP_DIR"
  BACKUP_DIR_FROM="环境变量 KS_BACKUP_DIR"
elif [ -f "$BACKUP_DIR_FILE" ] && [ -n "$(head -n1 "$BACKUP_DIR_FILE" | tr -d '[:space:]')" ]; then
  BACKUP_DIR="$(head -n1 "$BACKUP_DIR_FILE" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
  BACKUP_DIR_FROM="$BACKUP_DIR_FILE"
else
  BACKUP_DIR="$KS_HOME/backups"
fi
case "$BACKUP_DIR" in
  \~) BACKUP_DIR="$HOME" ;;
  \~/*) BACKUP_DIR="$HOME/${BACKUP_DIR#??}" ;;
esac
ROLLBACK_BIN="$BACKUP_DIR/ks-$TS"
DB_BACKUP="$BACKUP_DIR/hub-$TS.db"
PLUGIN_DIR="$KS_HOME/dsh-plugin"
PLUGIN_BACKUP="$BACKUP_DIR/dsh-plugin-$TS"
HAD_PLUGIN=0
PLUGIN_REPLACED=0
WT=""
HAD_OLD=0
REPLACED=0
HUB_PLIST_BACKUP="$BACKUP_DIR/hub-plist-$TS.plist"
PLIST_PATCHED=0
STEP="初始化"

log() { printf '[deploy] %s\n' "$*"; }
# run：真实执行；--dry-run 时只打印
run() {
  if [ "$DRY" = 1 ]; then
    printf '[dry-run] %s\n' "$*"
  else
    "$@"
  fi
}

# in_daemon_service：判断当前进程是否运行在 macOS 的 daemon launchd 服务内。
# 命中 KS_MANAGED_BY_DAEMON=1、测试开关 KS_DEPLOY_FORCE_IN_DAEMON=1，或祖先 PID 命中 daemon 主进程时为真。
in_daemon_service() {
  [ "$(uname -s)" = Darwin ] || return 1
  [ "${KS_DEPLOY_DETACHED:-0}" = 1 ] && return 1
  if [ "${KS_DEPLOY_FORCE_IN_DAEMON:-0}" = 1 ] || [ "${KS_MANAGED_BY_DAEMON:-0}" = 1 ]; then
    return 0
  fi
  local dpid p ppid
  dpid="$("$KS_LAUNCHCTL" print "$LAUNCHD_PREFIX/$LAUNCHD_DAEMON" 2>/dev/null | awk '/^[[:space:]]*pid = [0-9]+$/ {print $3; exit}' || true)"
  [ -n "$dpid" ] || return 1
  p="$$"
  while [ -n "$p" ] && [ "$p" -gt 1 ] 2>/dev/null; do
    if [ "$p" = "$dpid" ]; then
      return 0
    fi
    ppid="$(ps -o ppid= -p "$p" 2>/dev/null | tr -d '[:space:]' || true)"
    [ -n "$ppid" ] && [ "$ppid" != "$p" ] || break
    p="$ppid"
  done
  return 1
}

# handoff_detached_deploy：在独立的一次性 launchd 任务中重新运行 deploy.sh，使其完全脱离 ai.nekro.kitestring.daemon；
# 这样即使 bootout 停掉了 daemon 和发起部署的托管会话，独立任务仍会完成 bootstrap、核对与失败回滚。
# macOS 上若 $KS_LAUNCHER 可执行，经它启动 wrapper 以继承外置硬盘等隐私访问授权（R-703）。
handoff_detached_deploy() {
  local label="ai.nekro.kitestring.deploy.$$"
  local log_dir="$KS_HOME/logs"
  local detach_log="$log_dir/deploy-detached-${TS}-$$.log"
  local last_log="$log_dir/deploy-last.log"
  local tmp_base="${TMPDIR:-/tmp}"
  tmp_base="${tmp_base%/}"
  local rc_file="${tmp_base}/ks-deploy-detached-${TS}-$$.rc"
  local wrapper="${tmp_base}/ks-deploy-detached-${TS}-$$.sh"
  local plist="${tmp_base}/${label}.plist"
  local v arg tail_pid="" rc=1 launcher_arg=""

  mkdir -p "$log_dir"
  : > "$detach_log"

  {
    printf '#!/usr/bin/env bash\n'
    printf 'set -u\n'
    printf 'unset KS_MANAGED_BY_DAEMON KS_DEPLOY_FORCE_IN_DAEMON\n'
    printf 'export KS_DEPLOY_DETACHED=1\n'
    for v in PATH HOME TMPDIR USER LOGNAME \
      KS_HOME KS_BIN KS_HUB_URL LAUNCHD_PREFIX LAUNCHD_HUB LAUNCHD_DAEMON \
      KS_LAUNCHCTL KS_EXPECT_COMMIT KS_BACKUP_DIR KS_KEEP_BACKUPS \
      KS_VERIFY_TIMEOUT KS_LAUNCHER KS_HUB_PLIST KS_DAEMON_PLIST \
      KS_CODESIGN_IDENTITY KS_SIGNING_KEYCHAIN KS_LOGIN_KEYCHAIN \
      KS_KEYCHAIN_SERVICE KS_KEYCHAIN_ACCOUNT KS_CODESIGN KS_SECURITY; do
      if [ -n "${!v+x}" ]; then
        printf 'export %s=%q\n' "$v" "${!v}"
      fi
    done
    printf 'cd %q\n' "$REPO"
    printf 'rc=0\n'
    printf '%q %q' "bash" "$REPO/scripts/deploy.sh"
    if [ "${#ORIG_ARGS[@]}" -gt 0 ]; then
      for arg in "${ORIG_ARGS[@]}"; do
        printf ' %q' "$arg"
      done
    fi
    printf ' >> %q 2>&1 || rc=$?\n' "$detach_log"
    printf 'cp %q %q 2>/dev/null || true\n' "$detach_log" "$last_log"
    # shellcheck disable=SC2016
    printf 'printf "%%s\\n" "$rc" > %q\n' "$rc_file"
    printf 'rm -f %q %q\n' "$plist" "$wrapper"
    printf '%q bootout %q >/dev/null 2>&1 || true\n' "$KS_LAUNCHCTL" "$LAUNCHD_PREFIX/$label"
    # shellcheck disable=SC2016
    printf 'exit "$rc"\n'
  } > "$wrapper"
  chmod 700 "$wrapper"

  if [ -n "${KS_LAUNCHER:-}" ] && [ -f "$KS_LAUNCHER" ] && [ -x "$KS_LAUNCHER" ]; then
    launcher_arg=$'\t\t<string>'"${KS_LAUNCHER}"$'</string>\n'
  fi

  cat > "$plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>${label}</string>
	<key>ProgramArguments</key>
	<array>
${launcher_arg}		<string>${wrapper}</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
EOF

  if [ -n "$launcher_arg" ]; then
    log "检测到当前进程位于 ${LAUNCHD_DAEMON} 服务内，经启动器 ${KS_LAUNCHER} 转交独立 launchd 一次性任务（${label}）执行，避免 bootout 中断自身；日志：${detach_log}"
  else
    log "检测到当前进程位于 ${LAUNCHD_DAEMON} 服务内，转交独立 launchd 一次性任务（${label}）执行，避免 bootout 中断自身；日志：${detach_log}"
  fi
  if ! "$KS_LAUNCHCTL" bootstrap "$LAUNCHD_PREFIX" "$plist"; then
    rm -f "$plist" "$wrapper" "$rc_file"
    log "转交独立 launchd 任务失败（launchctl bootstrap ${LAUNCHD_PREFIX} ${plist}）"
    exit 1
  fi

  tail -n +1 -f "$detach_log" 2>/dev/null &
  tail_pid=$!
  trap 'if [ -n "${tail_pid:-}" ]; then kill "$tail_pid" 2>/dev/null || true; fi' EXIT

  while [ ! -f "$rc_file" ]; do
    sleep 0.2
  done
  sleep 0.2
  if [ -n "$tail_pid" ]; then
    kill "$tail_pid" 2>/dev/null || true
    wait "$tail_pid" 2>/dev/null || true
    tail_pid=""
  fi
  rc="$(cat "$rc_file" 2>/dev/null || echo 1)"
  rm -f "$rc_file"
  exit "$rc"
}

lock_signing_keychain() {
  if [ "$KEYCHAIN_UNLOCKED" = 1 ]; then
    "$KS_SECURITY" lock-keychain "$KS_SIGNING_KEYCHAIN" >/dev/null 2>&1 || true
    KEYCHAIN_UNLOCKED=0
  fi
}

cleanup() {
  lock_signing_keychain
  if [ -n "$WT" ] && [ -d "$WT" ]; then
    git -C "$REPO" worktree remove --force "$WT" >/dev/null 2>&1 || true
  fi
}

restart_services() {
  local rc=0
  if [ "$PLIST_PATCHED" = 1 ]; then
    reload_service "$LAUNCHD_HUB" "$KS_HUB_PLIST" || rc=$?
  else
    run "$KS_LAUNCHCTL" kickstart -k "$LAUNCHD_PREFIX/$LAUNCHD_HUB" || rc=$?
  fi
  restart_daemon || rc=$?
  return "$rc"
}

# restart_daemon（R-386）：daemon 直接运行 $KS_BIN，换了程序后一律 bootout + bootstrap，不用 kickstart -k。
# 登录时载入的 daemon 带着 launchd 记下的启动约束（LWCR，按程序的签名哈希）；换程序后 kickstart 会先违反约束、
# 再向后台项目管理（BTM）按旧条目要新约束。期间若有别的 bootstrap 让 launchd 扫了 LaunchAgents 目录（如 hub 重读 plist），
# BTM 已把 daemon 的条目换成新编号，旧编号要不到约束，daemon 就一直 spawn failed（退出码 78 EX_CONFIG、needs LWCR update），
# 回滚换回旧程序也一样，只有 bootout + bootstrap 能恢复。bootstrap 重新登记条目，不受这个影响。
# 没有 daemon 的 plist（不是 launchd 装的）时退回 kickstart -k。
restart_daemon() {
  if [ -f "$KS_DAEMON_PLIST" ]; then
    reload_service "$LAUNCHD_DAEMON" "$KS_DAEMON_PLIST"
  else
    log "没有 daemon 的 plist ${KS_DAEMON_PLIST}，daemon 用 kickstart -k 重启"
    run "$KS_LAUNCHCTL" kickstart -k "$LAUNCHD_PREFIX/$LAUNCHD_DAEMON"
  fi
}

# reload_service <服务名> <plist>：让 launchd 重新载入——bootout，等它卸载完，再 bootstrap；报 5 / 37（上一份还没卸载完）时重试，
# 与 ks install 的 bootstrap 一致（R-367）
reload_service() {
  local svc="$LAUNCHD_PREFIX/$1" plist="$2" i rc=0
  run "$KS_LAUNCHCTL" bootout "$svc" || true
  if [ "$DRY" != 1 ]; then
    for i in $(seq 1 20); do
      "$KS_LAUNCHCTL" print "$svc" >/dev/null 2>&1 || break
      sleep 0.5
    done
  fi
  for i in 1 2 3 4 5; do
    rc=0
    run "$KS_LAUNCHCTL" bootstrap "$LAUNCHD_PREFIX" "$plist" || rc=$?
    [ "$rc" = 0 ] && return 0
    case "$rc" in
      5 | 37) log "launchctl bootstrap 退出码 ${rc}，1 秒后重试（第 $i 次）"; sleep 1 ;;
      *) break ;;
    esac
  done
  log "launchctl bootstrap $LAUNCHD_PREFIX $plist 失败（退出码 ${rc}）"
  return "$rc"
}

# log_daemon_state：核对失败时记下 daemon 在 launchd 里的状态，便于看出 spawn failed / needs LWCR update 一类问题
log_daemon_state() {
  local st
  st="$("$KS_LAUNCHCTL" print "$LAUNCHD_PREFIX/$LAUNCHD_DAEMON" 2>&1 | grep -E '^[[:space:]]*(state|job state|last exit code|properties) =' | sed 's/^[[:space:]]*//' | tr '\n' ';' || true)"
  log "daemon 在 launchd 里：${st:-（查不到）}"
}

# hub_plist_needs_process_type：macOS、plist 存在且还没有 ProcessType 时为真
hub_plist_needs_process_type() {
  [ "$(uname -s)" = Darwin ] && [ -f "$KS_HUB_PLIST" ] && ! grep -q '<key>ProcessType</key>' "$KS_HUB_PLIST"
}

# verify <期望提交>：核对版本、首页脚本、daemon 连接；失败时在 STEP 里写明哪一步，并返回非零
verify() {
  local want="$1" deadline out js size
  deadline=$(($(date +%s) + KS_VERIFY_TIMEOUT))

  STEP="核对 ks version"
  out="$("$KS_BIN" version 2>&1)" || true
  log "ks version：$out"
  case "$out" in
    *"$want"*) ;;
    *) log "版本里没有目标提交 $want"; return 1 ;;
  esac

  STEP="核对首页 JS 资源"
  local html=""
  while [ "$(date +%s)" -lt "$deadline" ]; do
    html="$(curl -fsS --max-time 5 "$KS_HUB_URL/" 2>/dev/null || true)"
    [ -n "$html" ] && break
    sleep 1
  done
  js="$(printf '%s' "$html" | grep -o 'assets/index-[^"]*\.js' | head -n1 || true)"
  if [ -z "$js" ]; then
    log "首页拿不到或没有引用 assets/index-*.js（$KS_HUB_URL/）"
    return 1
  fi
  size="$(curl -fsS --max-time 10 -o /dev/null -w '%{http_code} %{size_download}' "$KS_HUB_URL/$js" 2>/dev/null || echo "000 0")"
  log "$js -> HTTP/体积：$size"
  case "$size" in
    "200 0" | "200 "*" 0") log "JS 体积为 0"; return 1 ;;
    "200 "*) ;;
    *) log "JS 没有返回 200"; return 1 ;;
  esac

  STEP="核对 ks status connected"
  while [ "$(date +%s)" -lt "$deadline" ]; do
    out="$("$KS_BIN" status 2>&1 || true)"
    if printf '%s' "$out" | grep -Eq '"connected": *true'; then
      log "ks status：connected"
      return 0
    fi
    sleep 1
  done
  log "ks status 没有显示 connected：$out"
  log_daemon_state
  return 1
}

# rollback_plugin：把 DSH 插件副本恢复成部署前的样子（原先没有就删掉新放的）
rollback_plugin() {
  [ "$PLUGIN_REPLACED" = 1 ] || return 0
  rm -rf "$PLUGIN_DIR"
  if [ "$HAD_PLUGIN" = 1 ] && [ -d "$PLUGIN_BACKUP" ]; then
    cp -R "$PLUGIN_BACKUP" "$PLUGIN_DIR"
    log "已恢复 DSH 插件副本 $PLUGIN_BACKUP -> $PLUGIN_DIR"
  else
    log "已删除新放的 DSH 插件副本 ${PLUGIN_DIR}（原先没有）"
  fi
}

# rollback_plist：补过 ProcessType 的 hub plist 恢复成部署前的那份（restart_services 随后用 bootout + bootstrap 重读）
rollback_plist() {
  [ "$PLIST_PATCHED" = 1 ] || return 0
  cp "$HUB_PLIST_BACKUP" "$KS_HUB_PLIST"
  log "已恢复 hub 的 plist $HUB_PLIST_BACKUP -> $KS_HUB_PLIST"
}

rollback() {
  log "开始回滚"
  rollback_plugin || log "恢复 DSH 插件副本失败，请人工处理：$PLUGIN_BACKUP"
  rollback_plist || log "恢复 hub 的 plist 失败，请人工处理：$HUB_PLIST_BACKUP"
  if [ "$HAD_OLD" = 1 ] && [ -f "$ROLLBACK_BIN" ]; then
    rm -f "$KS_BIN"
    cp "$ROLLBACK_BIN" "$KS_BIN"
    log "已恢复旧程序 $ROLLBACK_BIN -> $KS_BIN"
    restart_services || true
    # 回滚后再核对一次（只看服务是否正常，不比提交号）
    local old_ver
    old_ver="$("$KS_BIN" version 2>&1 | grep -o '([0-9a-f]*)' | tr -d '()' | head -n1 || true)"
    if verify "${old_ver:-ks}"; then
      log "回滚后核对通过"
    else
      log "回滚后核对仍失败（失败在：${STEP}），需要人工介入；数据库备份：$DB_BACKUP"
    fi
  else
    log "没有可恢复的旧程序（原先未安装），请人工处理"
  fi
}

fail() {
  log "失败于步骤「${STEP}」"
  if [ "$REPLACED" = 1 ]; then
    rollback
  else
    log "尚未替换线上程序，无需回滚"
  fi
  cleanup
  exit 1
}

if in_daemon_service; then
  if [ "$DRY" = 1 ]; then
    log "[dry-run] 检测到当前进程位于 ${LAUNCHD_DAEMON} 服务内，真实部署会先转交独立 launchd 一次性任务（${LAUNCHD_PREFIX}/ai.nekro.kitestring.deploy.<pid>）执行，避免 bootout 中断自身"
  else
    handoff_detached_deploy
  fi
fi

trap 'fail' ERR
trap cleanup EXIT
set -E

# 0. 检查备份目录：指定了目录（环境变量或 backup-dir 文件）时必须已存在且能写，不替它创建、不改用默认目录
STEP="检查备份目录"
if [ -n "$BACKUP_DIR_FROM" ]; then
  why=""
  if [ ! -e "$BACKUP_DIR" ]; then
    why="不存在（外置硬盘没挂上？）"
  elif [ ! -d "$BACKUP_DIR" ]; then
    why="不是文件夹"
  elif [ ! -w "$BACKUP_DIR" ]; then
    why="不能写"
  elif [ "$DRY" != 1 ]; then
    probe="$(mktemp "$BACKUP_DIR/.ks-deploy-probe.XXXXXX" 2>/dev/null)" && rm -f "$probe" || why="写不进去"
  fi
  if [ -n "$why" ]; then
    log "备份目录不可用：$BACKUP_DIR ${why}（来自 ${BACKUP_DIR_FROM}）"
    log "部署没有改任何东西。挂上硬盘或改好 ${BACKUP_DIR_FROM} 后重跑；不会改写到默认目录 $KS_HOME/backups"
    trap - ERR
    exit 1
  fi
  log "备份目录：${BACKUP_DIR}（来自 ${BACKUP_DIR_FROM}）"
else
  log "备份目录：${BACKUP_DIR}（默认）"
fi

# 0.5 签名证书与纸鸢专用钥匙串（R-641 / R-648，macOS）：构建之前先查，缺了就不白构建；--dry-run 也查（只读）
STEP="检查签名证书「${KS_CODESIGN_IDENTITY}」与专用钥匙串"
codesign_hint() {
  log "请先运行一次 scripts/codesign-init.sh 初始化纸鸢专用签名钥匙串（${KS_SIGNING_KEYCHAIN}，只需一次），再重新部署；部署不会退回临时签名"
}
if [ "$(uname -s)" = Darwin ]; then
  if [ ! -f "$KS_SIGNING_KEYCHAIN" ]; then
    log "缺少纸鸢专用签名钥匙串：${KS_SIGNING_KEYCHAIN}"
    codesign_hint
    false
  fi
  # 读完证书列表，避免 grep -q 提前关闭管道时 pipefail 将 SIGPIPE 判为查询失败。
  if ! "$KS_SECURITY" find-identity -p codesigning "$KS_SIGNING_KEYCHAIN" 2>/dev/null | grep -F "\"$KS_CODESIGN_IDENTITY\"" >/dev/null; then
    log "专用签名钥匙串 ${KS_SIGNING_KEYCHAIN} 里没有签名证书「${KS_CODESIGN_IDENTITY}」（或没有它的私钥）"
    codesign_hint
    false
  fi
  if [ "$DRY" = 1 ]; then
    if ! "$KS_SECURITY" find-generic-password -a "$KS_KEYCHAIN_ACCOUNT" -s "$KS_KEYCHAIN_SERVICE" "$KS_LOGIN_KEYCHAIN" >/dev/null 2>&1; then
      log "登录钥匙串（${KS_LOGIN_KEYCHAIN}）里取不到专用签名钥匙串的密码条目（service=${KS_KEYCHAIN_SERVICE}）"
      codesign_hint
      false
    fi
  else
    probe_pass="$("$KS_SECURITY" find-generic-password -a "$KS_KEYCHAIN_ACCOUNT" -s "$KS_KEYCHAIN_SERVICE" -w "$KS_LOGIN_KEYCHAIN" 2>/dev/null || true)"
    if [ -z "$probe_pass" ]; then
      log "登录钥匙串（${KS_LOGIN_KEYCHAIN}）里取不到专用签名钥匙串的密码（service=${KS_KEYCHAIN_SERVICE}）"
      codesign_hint
      false
    fi
    probe_pass=""
  fi
  log "签名证书：${KS_CODESIGN_IDENTITY}（专用钥匙串：${KS_SIGNING_KEYCHAIN}）"
else
  log "不是 macOS，跳过签名"
fi

# 1. 确定构建目录
STEP="确定构建目录"
BUILD="$REPO"
if [ -n "$TARGET" ]; then
  if [ "$DRY" = 1 ]; then
    log "[dry-run] 在临时 worktree 里构建 $TARGET"
  else
    WT="$(mktemp -d "${TMPDIR:-/tmp}/ks-deploy.XXXXXX")"
    git -C "$REPO" worktree add --detach "$WT" "$TARGET" >/dev/null
    BUILD="$WT"
  fi
fi
if [ "$DRY" = 1 ] && [ -n "$TARGET" ]; then
  WANT="$(git -C "$REPO" rev-parse --short "$TARGET")"
else
  WANT="$(git -C "$BUILD" rev-parse --short HEAD)"
fi
log "目标提交：${WANT}；构建目录：${BUILD}；安装路径：${KS_BIN}；Hub：$KS_HUB_URL"

# 2. 构建
STEP="删除旧 bin/ks"
run rm -f "$BUILD/bin/ks" "$BUILD/bin/ks-launcher"
STEP="构建前端（pnpm install --frozen-lockfile && pnpm build）"
if [ "$DRY" = 1 ]; then
  log "[dry-run] cd $BUILD/web && pnpm install --frozen-lockfile && pnpm build"
else
  # 构建降优先级（R-382），少和在跑的 Hub 抢 CPU；后端的 make build 里也是 nice
  (cd "$BUILD/web" && pnpm install --frozen-lockfile && nice -n 10 pnpm build)
fi
STEP="构建后端（make build）"
if [ "$DRY" = 1 ]; then
  log "[dry-run] make -C $BUILD build"
else
  make -C "$BUILD" build
fi
STEP="核对新构建的提交号"
if [ "$DRY" = 1 ]; then
  log "[dry-run] $BUILD/bin/ks version 应包含 $WANT"
else
  built="$("$BUILD/bin/ks" version)"
  log "新构建：$built"
  case "$built" in
    *"$WANT"*) ;;
    *) log "新构建的提交号不是 $WANT"; false ;;
  esac
fi

# 签名（R-641 / R-648）：解锁纸鸢专用签名钥匙串 -> --keychain 签名 -> 立即锁回 -> 核对；失败停在替换之前，不退回临时签名
STEP="给新构建的 ks 签名（${KS_CODESIGN_IDENTITY}，${CODESIGN_ID}，专用钥匙串：${KS_SIGNING_KEYCHAIN}）"
if [ "$(uname -s)" = Darwin ]; then
  if [ "$DRY" = 1 ]; then
    log "[dry-run] 从登录钥匙串（${KS_LOGIN_KEYCHAIN}）取出密码并解锁专用钥匙串 ${KS_SIGNING_KEYCHAIN}"
    log "[dry-run] $KS_CODESIGN --force --timestamp=none --keychain $KS_SIGNING_KEYCHAIN -s $KS_CODESIGN_IDENTITY --identifier $CODESIGN_ID $BUILD/bin/ks"
    log "[dry-run] $KS_SECURITY lock-keychain $KS_SIGNING_KEYCHAIN"
    STEP="核对 ks 的签名"
    log "[dry-run] $KS_CODESIGN --verify --strict $BUILD/bin/ks"
  else
    STEP="解锁纸鸢专用签名钥匙串（${KS_SIGNING_KEYCHAIN}）"
    signing_pass="$("$KS_SECURITY" find-generic-password -a "$KS_KEYCHAIN_ACCOUNT" -s "$KS_KEYCHAIN_SERVICE" -w "$KS_LOGIN_KEYCHAIN" 2>/dev/null || true)"
    if [ -z "$signing_pass" ]; then
      log "从登录钥匙串取不到专用签名钥匙串的密码（service=${KS_KEYCHAIN_SERVICE}）"
      codesign_hint
      false
    fi
    if ! "$KS_SECURITY" unlock-keychain -p "$signing_pass" "$KS_SIGNING_KEYCHAIN" >/dev/null 2>&1; then
      signing_pass=""
      log "解锁专用签名钥匙串失败：${KS_SIGNING_KEYCHAIN}"
      codesign_hint
      false
    fi
    signing_pass=""
    KEYCHAIN_UNLOCKED=1
    STEP="给新构建的 ks 签名（${KS_CODESIGN_IDENTITY}，${CODESIGN_ID}，专用钥匙串：${KS_SIGNING_KEYCHAIN}）"
    if ! "$KS_CODESIGN" --force --timestamp=none --keychain "$KS_SIGNING_KEYCHAIN" -s "$KS_CODESIGN_IDENTITY" --identifier "$CODESIGN_ID" "$BUILD/bin/ks"; then
      lock_signing_keychain
      codesign_hint
      false
    fi
    lock_signing_keychain
    STEP="核对 ks 的签名"
    "$KS_CODESIGN" --verify --strict "$BUILD/bin/ks" || { codesign_hint; false; }
    sig="$("$KS_CODESIGN" -dv "$BUILD/bin/ks" 2>&1 || true)"
    case "$sig" in
      *"Identifier=$CODESIGN_ID"*) ;;
      *) log "签名后的标识不是 ${CODESIGN_ID}：$(printf '%s' "$sig" | grep -E '^(Identifier|Signature|Authority)=' | tr '\n' ';')"; codesign_hint; false ;;
    esac
    case "$sig" in
      *"Signature=adhoc"*) log "签名后仍是临时签名（adhoc）"; codesign_hint; false ;;
    esac
    log "已签名：${CODESIGN_ID}（证书：${KS_CODESIGN_IDENTITY}；专用钥匙串：${KS_SIGNING_KEYCHAIN}）"
  fi
fi

# 启动器（R-354）：没有就装，有就只核对、绝不替换；Hub 已经经它运行而它没了时在替换程序之前停下
STEP="安装 / 核对启动器 $KS_LAUNCHER"
if [ "$(uname -s)" = Darwin ]; then
  if [ "$DRY" = 1 ]; then
    "$REPO/scripts/install-launcher.sh" --dry-run "$BUILD/bin/ks-launcher" "$KS_LAUNCHER" "$KS_HUB_PLIST"
  else
    "$REPO/scripts/install-launcher.sh" "$BUILD/bin/ks-launcher" "$KS_LAUNCHER" "$KS_HUB_PLIST"
  fi
else
  log "不是 macOS，跳过启动器"
fi

# 3. 备份
STEP="备份旧程序和数据库"
run mkdir -p "$BACKUP_DIR" "$(dirname "$KS_BIN")"
if [ -f "$KS_BIN" ]; then
  HAD_OLD=1
  run cp "$KS_BIN" "$ROLLBACK_BIN"
  log "旧程序备份：$ROLLBACK_BIN"
fi
if [ -f "$KS_HOME/hub.db" ]; then
  run sqlite3 "$KS_HOME/hub.db" ".backup '$DB_BACKUP'"
  log "数据库备份：$DB_BACKUP"
else
  log "没有 $KS_HOME/hub.db，跳过数据库备份"
fi

# 备份保留策略：只清备份目录 $BACKUP_DIR，ks-*、hub-*.db、dsh-plugin-* 各保留最近 KS_KEEP_BACKUPS 份（文件名带时间，按名字排序）
STEP="清理旧备份"
prune_backups() {
  local pattern="$1" f
  [ -d "$BACKUP_DIR" ] || return 0
  # 一份都没有时 grep 不匹配会以 1 退出，pipefail 下会让部署中断（例如第一次部署插件副本时还没有 dsh-plugin-*）
  # 备份文件名由本脚本生成（名字 + 时间戳），没有特殊字符，用 ls 列名即可
  # shellcheck disable=SC2010,SC2012
  ls -1 "$BACKUP_DIR" | { grep -E "$pattern" || true; } | sort -r | tail -n +"$((KS_KEEP_BACKUPS + 1))" | while IFS= read -r f; do
    if [ "$DRY" = 1 ]; then
      log "[dry-run] 删除旧备份 $BACKUP_DIR/$f"
    else
      rm -rf "${BACKUP_DIR:?}/$f"
      log "删除旧备份 $BACKUP_DIR/$f"
    fi
  done
}
prune_backups '^ks-[0-9]'
prune_backups '^hub-[0-9].*\.db$'
prune_backups '^dsh-plugin-[0-9]'

# 4. 替换并重启（macOS 直接覆盖正在运行的二进制会被 SIGKILL，所以先 rm 再 cp）
STEP="替换 $KS_BIN"
if [ "$DRY" = 1 ]; then
  log "[dry-run] rm $KS_BIN && cp $BUILD/bin/ks $KS_BIN"
else
  REPLACED=1
  rm -f "$KS_BIN"
  cp "$BUILD/bin/ks" "$KS_BIN"
  chmod +x "$KS_BIN"
fi
# DSH 插件副本：先在旁边放好新的，再把旧的挪进备份、新的换上（R-251）
STEP="更新 DSH 插件副本 $PLUGIN_DIR"
if [ ! -f "$BUILD/dsh-plugin/index.js" ]; then
  log "构建目录里没有 dsh-plugin，跳过插件副本"
elif [ "$DRY" = 1 ]; then
  log "[dry-run] 复制 $BUILD/dsh-plugin（index.js、lib、package.json、README.md）-> ${PLUGIN_DIR}；原有的挪到 $PLUGIN_BACKUP"
else
  rm -rf "$PLUGIN_DIR.new"
  mkdir -p "$PLUGIN_DIR.new"
  cp -R "$BUILD/dsh-plugin/index.js" "$BUILD/dsh-plugin/lib" "$BUILD/dsh-plugin/package.json" "$BUILD/dsh-plugin/README.md" "$PLUGIN_DIR.new/"
  if [ -d "$PLUGIN_DIR" ]; then
    mv "$PLUGIN_DIR" "$PLUGIN_BACKUP"
    HAD_PLUGIN=1
    log "旧插件副本备份：$PLUGIN_BACKUP"
  fi
  PLUGIN_REPLACED=1
  mv "$PLUGIN_DIR.new" "$PLUGIN_DIR"
  log "DSH 插件副本：$PLUGIN_DIR"
fi
# Hub 的 ProcessType（R-382）：缺这一项时先备份再补上，已有就不动
STEP="给 hub 的 plist 补 ProcessType Interactive"
if hub_plist_needs_process_type; then
  if [ "$DRY" = 1 ]; then
    log "[dry-run] 备份 $KS_HUB_PLIST -> ${HUB_PLIST_BACKUP}，补 ProcessType Interactive；hub 这次用 bootout + bootstrap 重启（daemon 一律如此，R-386）"
  else
    cp "$KS_HUB_PLIST" "$HUB_PLIST_BACKUP"
    PLIST_PATCHED=1
    /usr/libexec/PlistBuddy -c "Add :ProcessType string Interactive" "$KS_HUB_PLIST"
    plutil -lint "$KS_HUB_PLIST" >/dev/null
    log "hub 的 plist 已补 ProcessType Interactive（原来的备份在 ${HUB_PLIST_BACKUP}）"
  fi
  PLIST_PATCHED=1
else
  log "hub 的 plist 不用改（已有 ProcessType、不是 macOS 或没有 ${KS_HUB_PLIST}）"
fi
STEP="重启 hub 和 daemon"
restart_services

# 5. 核对
if [ "$DRY" = 1 ]; then
  log "[dry-run] 核对 ks version 含 ${WANT}；首页 assets/index-*.js 返回 200 且体积大于 0；ks status 显示 connected；失败则回滚并非零退出"
  exit 0
fi
verify "${KS_EXPECT_COMMIT:-$WANT}"
log "部署成功：${WANT}（旧程序留在 ${ROLLBACK_BIN}，数据库备份 ${DB_BACKUP}）"
