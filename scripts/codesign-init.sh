#!/usr/bin/env bash
# 纸鸢本机专用签名钥匙串初始化（R-641 / R-648，macOS，只需运行一次）：
# 新建纸鸢专用签名钥匙串（默认 ~/Library/Keychains/kitestring-signing.keychain-db），随机生成密码并存入登录钥匙串
# （generic password，仅授权 /usr/bin/security 静默读取），再生成一张自签名代码签名证书导入专用钥匙串，
# 并设置分区列表（set-key-partition-list -S apple-tool:,apple:,codesign:），使 scripts/deploy.sh 每次给 ks 签名时
# 不再弹出「codesign 想使用钥匙串」窗口。
#
# 为什么改用专用钥匙串（R-648）：新版 macOS 上仅靠 import -T /usr/bin/codesign 不够，还必须给私钥设置分区列表
# （set-key-partition-list），而这一步需要目标钥匙串的密码。把证书放在纸鸢专用钥匙串里，由脚本持有随机密码并存入登录钥匙串，
# 既不要求用户输入本机登录密码，又能完整设好分区列表；deploy.sh 签名前静默取出密码解锁、签完立即锁回。
#
# 用法：scripts/codesign-init.sh [--dry-run] [--reset]
#   --dry-run  只打印将执行的步骤，不读写钥匙串
#   --reset    删除并重建纸鸢专用签名钥匙串（不动登录钥匙串里其他条目；重建后首次部署 macOS 会重新问一次目录授权）
#
# 密码与私钥只在内存变量和 chmod 700 的临时目录里，退出即删除；不打印、不落盘到仓库或日志，用户无需在终端输入凭据。
#
# 环境变量：
#   KS_CODESIGN_IDENTITY  证书名，默认 Kitestring Local Signing（deploy.sh 用同一个变量）
#   KS_SIGNING_KEYCHAIN   纸鸢专用签名钥匙串路径，默认 ~/Library/Keychains/kitestring-signing.keychain-db
#   KS_LOGIN_KEYCHAIN     存放专用钥匙串密码的登录钥匙串，默认 ~/Library/Keychains/login.keychain-db
#   KS_KEYCHAIN_SERVICE   登录钥匙串里密码条目的 service，默认 ai.nekro.kitestring.codesign
#   KS_KEYCHAIN_ACCOUNT   登录钥匙串里密码条目的 account，默认 kitestring-signing
#   KS_OPENSSL            openssl 命令，默认优先 /usr/bin/openssl（系统自带的 LibreSSL）
#   KS_SECURITY           security 命令，默认 security
#   KS_CODESIGN           codesign 命令，默认 codesign
#   KS_CODESIGN_DAYS      证书有效天数，默认 3650
set -euo pipefail

DRY=0
RESET=0
for a in "$@"; do
  case "$a" in
    --dry-run) DRY=1 ;;
    --reset) RESET=1 ;;
    -h | --help) sed -n '2,27p' "$0"; exit 0 ;;
    *) echo "未知参数：$a" >&2; exit 2 ;;
  esac
done

IDENTITY="${KS_CODESIGN_IDENTITY:-Kitestring Local Signing}"
SIGNING_KEYCHAIN="${KS_SIGNING_KEYCHAIN:-${KS_KEYCHAIN:-$HOME/Library/Keychains/kitestring-signing.keychain-db}}"
LOGIN_KEYCHAIN="${KS_LOGIN_KEYCHAIN:-$HOME/Library/Keychains/login.keychain-db}"
KEYCHAIN_SERVICE="${KS_KEYCHAIN_SERVICE:-ai.nekro.kitestring.codesign}"
KEYCHAIN_ACCOUNT="${KS_KEYCHAIN_ACCOUNT:-kitestring-signing}"
SECURITY="${KS_SECURITY:-security}"
CODESIGN="${KS_CODESIGN:-codesign}"
DAYS="${KS_CODESIGN_DAYS:-3650}"
if [ -n "${KS_OPENSSL:-}" ]; then
  OPENSSL="$KS_OPENSSL"
elif [ -x /usr/bin/openssl ]; then
  OPENSSL=/usr/bin/openssl
else
  OPENSSL=openssl
fi

log() { printf '[codesign-init] %s\n' "$*"; }
die() { log "$*" >&2; exit 1; }

[ "$(uname -s)" = Darwin ] || die "只用于 macOS"

# has_identity_in <keychain>：目标钥匙串里证书和私钥都在（find-identity 只列有私钥的；不加 -v，自签名证书照样能签）
has_identity_in() {
  # 读完证书列表，避免 grep -q 提前关闭管道时 pipefail 将 SIGPIPE 判为查询失败。
  "$SECURITY" find-identity -p codesigning "$1" 2>/dev/null | grep -F "\"$IDENTITY\"" >/dev/null
}

# has_stored_password：登录钥匙串里存在专用钥匙串密码条目（不读出明文，适合 dry-run 核对）
has_stored_password() {
  "$SECURITY" find-generic-password -a "$KEYCHAIN_ACCOUNT" -s "$KEYCHAIN_SERVICE" "$LOGIN_KEYCHAIN" >/dev/null 2>&1
}

# read_stored_password：从登录钥匙串静默取出专用钥匙串密码（只在内存变量里使用，绝不打印）
read_stored_password() {
  "$SECURITY" find-generic-password -a "$KEYCHAIN_ACCOUNT" -s "$KEYCHAIN_SERVICE" -w "$LOGIN_KEYCHAIN" 2>/dev/null || true
}

TMP=""
KEYCHAIN_UNLOCKED=0
CREATED_KEYCHAIN=0
SUCCESS=0

lock_signing_keychain() {
  if [ "$KEYCHAIN_UNLOCKED" = 1 ]; then
    "$SECURITY" lock-keychain "$SIGNING_KEYCHAIN" >/dev/null 2>&1 || true
    KEYCHAIN_UNLOCKED=0
  fi
}

cleanup() {
  lock_signing_keychain
  if [ "$CREATED_KEYCHAIN" = 1 ] && [ "$SUCCESS" != 1 ]; then
    "$SECURITY" delete-keychain "$SIGNING_KEYCHAIN" >/dev/null 2>&1 || rm -f "$SIGNING_KEYCHAIN"
  fi
  if [ -n "$TMP" ] && [ -d "$TMP" ]; then
    rm -rf "$TMP"
  fi
}
trap cleanup EXIT INT TERM

# 1. 已初始化时直接复用（未带 --reset）
if [ "$RESET" != 1 ] && [ -f "$SIGNING_KEYCHAIN" ]; then
  if has_identity_in "$SIGNING_KEYCHAIN"; then
    if ! has_stored_password; then
      die "专用签名钥匙串 ${SIGNING_KEYCHAIN} 已存在，但登录钥匙串（${LOGIN_KEYCHAIN}）里找不到配套密码条目（service=${KEYCHAIN_SERVICE}）。请运行 scripts/codesign-init.sh --reset 重建专用钥匙串"
    fi
    if [ "$DRY" != 1 ]; then
      existing_pass="$(read_stored_password)"
      if [ -z "$existing_pass" ]; then
        die "无法从登录钥匙串读取专用签名钥匙串密码（可能登录钥匙串处于锁定状态）。请在这台 Mac 的桌面上登录后重跑，或使用 --reset 重建"
      fi
      if ! "$SECURITY" unlock-keychain -p "$existing_pass" "$SIGNING_KEYCHAIN" >/dev/null 2>&1; then
        existing_pass=""
        die "登录钥匙串里保存的密码无法解锁 ${SIGNING_KEYCHAIN}。请运行 scripts/codesign-init.sh --reset 重建专用钥匙串"
      fi
      existing_pass=""
      KEYCHAIN_UNLOCKED=1
      lock_signing_keychain
    fi
    SUCCESS=1
    log "已有专用签名钥匙串 ${SIGNING_KEYCHAIN} 与签名证书「${IDENTITY}」，直接复用"
    exit 0
  fi
  if "$SECURITY" find-certificate -c "$IDENTITY" "$SIGNING_KEYCHAIN" >/dev/null 2>&1; then
    die "专用签名钥匙串 ${SIGNING_KEYCHAIN} 里有名为「${IDENTITY}」的证书但没有对应的私钥，不能用来签名。请运行 scripts/codesign-init.sh --reset 重建专用钥匙串，或用 KS_CODESIGN_IDENTITY 换个名字"
  fi
  die "专用签名钥匙串 ${SIGNING_KEYCHAIN} 已存在，但里面没有签名证书「${IDENTITY}」。请运行 scripts/codesign-init.sh --reset 重建专用钥匙串"
fi

# 2. 检查是否从 R-641（登录钥匙串旧证书）迁移
MIGRATING=0
if [ "$LOGIN_KEYCHAIN" != "$SIGNING_KEYCHAIN" ]; then
  if has_identity_in "$LOGIN_KEYCHAIN" || "$SECURITY" find-certificate -c "$IDENTITY" "$LOGIN_KEYCHAIN" >/dev/null 2>&1; then
    MIGRATING=1
    log "检测到登录钥匙串（${LOGIN_KEYCHAIN}）里有旧版签名证书「${IDENTITY}」，将迁移到纸鸢专用签名钥匙串 ${SIGNING_KEYCHAIN}（新证书首次部署后 macOS 会再询问一次外接盘等目录授权）"
  fi
fi

if [ "$DRY" = 1 ]; then
  if [ "$RESET" = 1 ]; then
    log "[dry-run] 如已存在旧专用钥匙串 ${SIGNING_KEYCHAIN} 则先删除"
  fi
  log "[dry-run] 用 $OPENSSL 生成随机密码（只在内存变量里），以 generic password（service=${KEYCHAIN_SERVICE}, account=${KEYCHAIN_ACCOUNT}, -T /usr/bin/security）存入 ${LOGIN_KEYCHAIN}"
  log "[dry-run] $SECURITY create-keychain ${SIGNING_KEYCHAIN} 并加入用户钥匙串搜索列表（保留原有列表）"
  log "[dry-run] 用 $OPENSSL 生成 RSA 2048 私钥和自签名证书（CN=${IDENTITY}，extendedKeyUsage=codeSigning，${DAYS} 天），打成 p12（随机密码，只在变量里）"
  log "[dry-run] $SECURITY import <p12> -k ${SIGNING_KEYCHAIN} -f pkcs12 -T /usr/bin/codesign -T /usr/bin/security"
  log "[dry-run] $SECURITY set-key-partition-list -S apple-tool:,apple:,codesign: -s ${SIGNING_KEYCHAIN}"
  log "[dry-run] 锁回后按部署流程（取密码 -> 解锁 -> $CODESIGN --keychain ${SIGNING_KEYCHAIN} 试签 -> 锁回 -> --verify --strict）验证静默可用"
  exit 0
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/ks-codesign.XXXXXX")"
chmod 700 "$TMP"
umask 077

# 3. 先生成专用钥匙串随机密码并存入登录钥匙串（如登录钥匙串锁着会在这里立即报错，不留半成品钥匙串）
if [ "$RESET" = 1 ]; then
  "$SECURITY" delete-generic-password -a "$KEYCHAIN_ACCOUNT" -s "$KEYCHAIN_SERVICE" "$LOGIN_KEYCHAIN" >/dev/null 2>&1 || true
fi
KC_PASS="$("$OPENSSL" rand -hex 32)"
log "将随机生成的专用钥匙串密码存入登录钥匙串（仅允许 /usr/bin/security 静默读取）"
if ! "$SECURITY" add-generic-password -U \
  -a "$KEYCHAIN_ACCOUNT" \
  -s "$KEYCHAIN_SERVICE" \
  -l "Kitestring Signing Keychain Password" \
  -w "$KC_PASS" \
  -T /usr/bin/security \
  "$LOGIN_KEYCHAIN" >"$TMP/pw.out" 2>&1; then
  KC_PASS=""
  msg="$(tail -n 3 "$TMP/pw.out")"
  case "$msg" in
    *"User interaction is not allowed"* | *"locked"* | *"interaction"*)
      die "写入登录钥匙串失败：登录钥匙串锁着（${msg}）。经 ssh 登录时钥匙串通常不解锁；请在这台 Mac 的桌面上登录后重跑，本脚本不会要你在终端输入密码" ;;
    *)
      die "写入登录钥匙串失败：${msg}" ;;
  esac
fi

verify_pass="$(read_stored_password)"
if [ "$verify_pass" != "$KC_PASS" ]; then
  KC_PASS=""
  verify_pass=""
  die "存入登录钥匙串后无法静默读回密码，请检查登录钥匙串状态后重跑"
fi
verify_pass=""

# 4. 创建纸鸢专用签名钥匙串并加入搜索列表（保留原有搜索列表）
if [ "$RESET" = 1 ] && [ -f "$SIGNING_KEYCHAIN" ]; then
  log "删除旧的专用签名钥匙串：${SIGNING_KEYCHAIN}"
  "$SECURITY" delete-keychain "$SIGNING_KEYCHAIN" >/dev/null 2>&1 || rm -f "$SIGNING_KEYCHAIN"
fi

mkdir -p "$(dirname "$SIGNING_KEYCHAIN")"
log "创建纸鸢专用签名钥匙串：${SIGNING_KEYCHAIN}"
if ! "$SECURITY" create-keychain -p "$KC_PASS" "$SIGNING_KEYCHAIN" >"$TMP/create.out" 2>&1; then
  KC_PASS=""
  die "创建专用签名钥匙串失败：$(tail -n 3 "$TMP/create.out")"
fi
CREATED_KEYCHAIN=1

"$SECURITY" set-keychain-settings "$SIGNING_KEYCHAIN" >"$TMP/settings.out" 2>&1 ||
  die "配置专用签名钥匙串参数失败：$(tail -n 3 "$TMP/settings.out")"

ensure_keychain_in_search_list() {
  local line path found=0
  local -a list=()
  while IFS= read -r line; do
    path="$(printf '%s' "$line" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e 's/^"//' -e 's/"$//')"
    [ -n "$path" ] || continue
    list+=("$path")
    [ "$path" = "$SIGNING_KEYCHAIN" ] && found=1
  done < <("$SECURITY" list-keychains -d user 2>/dev/null || true)
  if [ "$found" = 0 ]; then
    "$SECURITY" list-keychains -d user -s ${list[@]+"${list[@]}"} "$SIGNING_KEYCHAIN" >"$TMP/searchlist.out" 2>&1 ||
      die "把专用签名钥匙串加入搜索列表失败：$(tail -n 3 "$TMP/searchlist.out")"
  fi
}
ensure_keychain_in_search_list

if ! "$SECURITY" unlock-keychain -p "$KC_PASS" "$SIGNING_KEYCHAIN" >"$TMP/unlock.out" 2>&1; then
  KC_PASS=""
  die "解锁专用签名钥匙串失败：$(tail -n 3 "$TMP/unlock.out")"
fi
KEYCHAIN_UNLOCKED=1

# 5. 生成私钥和自签名代码签名证书并导入专用钥匙串
cat >"$TMP/req.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $IDENTITY
[ext]
basicConstraints = critical, CA:FALSE
keyUsage = critical, digitalSignature
extendedKeyUsage = critical, codeSigning
subjectKeyIdentifier = hash
EOF

log "生成私钥和自签名证书（CN=${IDENTITY}）"
"$OPENSSL" req -x509 -newkey rsa:2048 -nodes -sha256 -days "$DAYS" \
  -config "$TMP/req.cnf" -keyout "$TMP/key.pem" -out "$TMP/cert.pem" >/dev/null 2>"$TMP/openssl.err" ||
  die "openssl 生成证书失败：$(tail -n 3 "$TMP/openssl.err")"

# p12 密码：随机值，只在变量里；用 3DES / SHA1 保证 security import 兼容 OpenSSL 3
P12_PASS="$("$OPENSSL" rand -hex 24)"
export KS_P12_PASS="$P12_PASS"
pbe=()
case "$("$OPENSSL" version 2>/dev/null)" in
  OpenSSL\ [3-9]* | OpenSSL\ [1-9][0-9]*) pbe=(-certpbe PBE-SHA1-3DES -keypbe PBE-SHA1-3DES -macalg sha1) ;;
esac
"$OPENSSL" pkcs12 -export ${pbe[@]+"${pbe[@]}"} -name "$IDENTITY" -inkey "$TMP/key.pem" -in "$TMP/cert.pem" \
  -out "$TMP/ks.p12" -passout env:KS_P12_PASS >/dev/null 2>"$TMP/openssl.err" || {
  unset KS_P12_PASS
  P12_PASS=""
  KC_PASS=""
  die "openssl 打包 p12 失败：$(tail -n 3 "$TMP/openssl.err")"
}
unset KS_P12_PASS
rm -f "$TMP/key.pem"

log "导入证书到专用签名钥匙串 ${SIGNING_KEYCHAIN}（允许 /usr/bin/codesign 与 /usr/bin/security 访问私钥）"
if ! "$SECURITY" import "$TMP/ks.p12" -k "$SIGNING_KEYCHAIN" -f pkcs12 -P "$P12_PASS" \
  -T /usr/bin/codesign -T /usr/bin/security >"$TMP/import.out" 2>&1; then
  P12_PASS=""
  KC_PASS=""
  die "导入专用签名钥匙串失败：$(tail -n 3 "$TMP/import.out")"
fi
P12_PASS=""
rm -f "$TMP/ks.p12"

# 6. 设置私钥分区列表（R-648 核心修复：新版 macOS 必须设 apple-tool:,apple:,codesign: 才不弹钥匙串授权窗）
log "设置私钥分区列表（apple-tool:,apple:,codesign:）"
if ! "$SECURITY" set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$KC_PASS" "$SIGNING_KEYCHAIN" >"$TMP/part.out" 2>&1; then
  KC_PASS=""
  die "设置私钥分区列表失败：$(tail -n 3 "$TMP/part.out")"
fi
KC_PASS=""

has_identity_in "$SIGNING_KEYCHAIN" || die "导入后仍找不到签名证书「${IDENTITY}」，请检查 ${SIGNING_KEYCHAIN}"

# 7. 锁回后按 deploy.sh 同路径（静默取密码 -> 解锁 -> --keychain 试签 -> 锁回 -> 核对）验证无弹窗可用
lock_signing_keychain
log "按部署路径试签一个临时文件（验证静默取密码、解锁、签名与锁回）"
probe_pass="$(read_stored_password)"
if [ -z "$probe_pass" ]; then
  die "试签前从登录钥匙串取不到专用钥匙串密码"
fi
if ! "$SECURITY" unlock-keychain -p "$probe_pass" "$SIGNING_KEYCHAIN" >"$TMP/unlock2.out" 2>&1; then
  probe_pass=""
  die "试签前解锁专用签名钥匙串失败：$(tail -n 3 "$TMP/unlock2.out")"
fi
probe_pass=""
KEYCHAIN_UNLOCKED=1

cp /usr/bin/true "$TMP/probe"
if ! "$CODESIGN" --force --timestamp=none --keychain "$SIGNING_KEYCHAIN" -s "$IDENTITY" \
  --identifier ai.nekro.kitestring.probe "$TMP/probe" >"$TMP/sign.out" 2>&1; then
  lock_signing_keychain
  die "证书已导入，但试签失败：$(tail -n 3 "$TMP/sign.out")"
fi
lock_signing_keychain

if ! "$CODESIGN" --verify --strict "$TMP/probe" >>"$TMP/sign.out" 2>&1; then
  die "试签校验失败：$(tail -n 3 "$TMP/sign.out")"
fi

SUCCESS=1
log "完成：纸鸢专用签名钥匙串 ${SIGNING_KEYCHAIN} 与签名证书「${IDENTITY}」可用（已锁回）。之后 scripts/deploy.sh 每次部署都会静默使用它给 ks 签名"
if [ "$MIGRATING" = 1 ]; then
  log "迁移提示：deploy.sh 通过 --keychain 只使用专用钥匙串，登录钥匙串里的旧证书不删也不影响签名（可按需在「钥匙串访问」里手动清理）；因换成新证书，首次部署后 macOS 会再问一次外接盘等目录授权"
fi
