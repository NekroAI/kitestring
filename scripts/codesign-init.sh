#!/usr/bin/env bash
# 纸鸢本机签名证书初始化（R-641，macOS，只需运行一次）：在登录钥匙串里建一张自签名代码签名证书，
# scripts/deploy.sh 每次部署用它给 ks 签名（固定 --identifier ai.nekro.kitestring）。
#
# 为什么：ks 默认只有链接器加的临时签名（adhoc），macOS 的隐私授权（访问外置硬盘等）只能按内容哈希认它，
# 每次部署重编都当成新程序重新问。用同一张证书签名后，系统按「证书 + 标识」认它，授权一次以后部署不再失效。
#
# 用法：scripts/codesign-init.sh [--dry-run]
#   已有同名证书（带私钥）时直接复用，退出 0；没有就生成并导入，导入后试签一个临时文件核对能用。
#   不需要在终端输入任何密码。钥匙串锁着（如经 ssh 登录）导致导入失败时说明原因并非零退出：
#   在这台 Mac 的桌面上登录（解锁登录钥匙串）后重跑。
#
# 私钥和导入用的临时密码只在内存变量和 mktemp -d 建的临时目录里，退出时删除；不打印、不写进仓库或日志。
# 导入时用 -T /usr/bin/codesign 允许 codesign 使用私钥；第一次签名时 macOS 仍可能弹窗问是否允许 codesign 使用钥匙串，
# 在弹窗里输入本机登录密码并点「始终允许」，之后不再问。
#
# 环境变量：
#   KS_CODESIGN_IDENTITY  证书名，默认 Kitestring Local Signing（deploy.sh 用同一个变量）
#   KS_KEYCHAIN           导入到哪个钥匙串，默认 ~/Library/Keychains/login.keychain-db
#   KS_OPENSSL            openssl 命令，默认优先 /usr/bin/openssl（系统自带的 LibreSSL）
#   KS_SECURITY           security 命令，默认 security
#   KS_CODESIGN           codesign 命令，默认 codesign
#   KS_CODESIGN_DAYS      证书有效天数，默认 3650
set -euo pipefail

DRY=0
for a in "$@"; do
  case "$a" in
    --dry-run) DRY=1 ;;
    -h | --help) sed -n '2,25p' "$0"; exit 0 ;;
    *) echo "未知参数：$a" >&2; exit 2 ;;
  esac
done

IDENTITY="${KS_CODESIGN_IDENTITY:-Kitestring Local Signing}"
KEYCHAIN="${KS_KEYCHAIN:-$HOME/Library/Keychains/login.keychain-db}"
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

# has_identity：证书和私钥都在（find-identity 只列有私钥的；不加 -v，自签名证书不受信任也照样能签）
has_identity() {
  "$SECURITY" find-identity -p codesigning 2>/dev/null | grep -Fq "\"$IDENTITY\""
}

if has_identity; then
  log "已有签名证书「${IDENTITY}」，直接复用"
  exit 0
fi
if "$SECURITY" find-certificate -c "$IDENTITY" >/dev/null 2>&1; then
  die "钥匙串里有名为「${IDENTITY}」的证书但没有对应的私钥，不能用来签名。请在「钥匙串访问」里删掉这张证书后重跑，或用 KS_CODESIGN_IDENTITY 换个名字"
fi

if [ "$DRY" = 1 ]; then
  log "[dry-run] 用 $OPENSSL 生成 RSA 2048 私钥和自签名证书（CN=${IDENTITY}，extendedKeyUsage=codeSigning，${DAYS} 天），打成 p12（随机密码，只在变量里）"
  log "[dry-run] $SECURITY import <p12> -k $KEYCHAIN -T /usr/bin/codesign"
  log "[dry-run] 试签一个临时文件并 codesign --verify --strict 核对"
  exit 0
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/ks-codesign.XXXXXX")"
chmod 700 "$TMP"
cleanup() { rm -rf "$TMP"; }
trap cleanup EXIT INT TERM

umask 077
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

# p12 的密码：随机值，只在变量里；不打印。用 3DES / SHA1，security import 读得了（OpenSSL 3 起默认的 AES 格式它读不了）
P12_PASS="$("$OPENSSL" rand -hex 24)"
export KS_P12_PASS="$P12_PASS"
pbe=()
case "$("$OPENSSL" version 2>/dev/null)" in
  OpenSSL\ [3-9]* | OpenSSL\ [1-9][0-9]*) pbe=(-certpbe PBE-SHA1-3DES -keypbe PBE-SHA1-3DES -macalg sha1) ;;
esac
"$OPENSSL" pkcs12 -export ${pbe[@]+"${pbe[@]}"} -name "$IDENTITY" -inkey "$TMP/key.pem" -in "$TMP/cert.pem" \
  -out "$TMP/ks.p12" -passout env:KS_P12_PASS >/dev/null 2>"$TMP/openssl.err" ||
  die "openssl 打包 p12 失败：$(tail -n 3 "$TMP/openssl.err")"
unset KS_P12_PASS
rm -f "$TMP/key.pem"

log "导入到 ${KEYCHAIN}（允许 /usr/bin/codesign 使用私钥）"
if ! "$SECURITY" import "$TMP/ks.p12" -k "$KEYCHAIN" -f pkcs12 -P "$P12_PASS" -T /usr/bin/codesign >"$TMP/import.out" 2>&1; then
  P12_PASS=""
  msg="$(tail -n 3 "$TMP/import.out")"
  case "$msg" in
    *"User interaction is not allowed"* | *"locked"* | *"interaction"*)
      die "导入失败：登录钥匙串锁着（${msg}）。经 ssh 登录时钥匙串通常不解锁；请在这台 Mac 的桌面上登录后重跑，本脚本不会要你在终端输入密码" ;;
    *)
      die "导入失败：${msg}" ;;
  esac
fi
P12_PASS=""
rm -f "$TMP/ks.p12"

has_identity || die "导入后仍找不到签名证书「${IDENTITY}」，请在「钥匙串访问」里查看登录钥匙串"

# 试签：确认 codesign 能用这把私钥（第一次可能弹窗问是否允许，输入登录密码并点「始终允许」）
log "试签一个临时文件（如弹窗问 codesign 能否使用钥匙串，请点「始终允许」）"
cp /usr/bin/true "$TMP/probe"
if ! "$CODESIGN" --force --timestamp=none -s "$IDENTITY" --identifier ai.nekro.kitestring.probe "$TMP/probe" >"$TMP/sign.out" 2>&1 ||
  ! "$CODESIGN" --verify --strict "$TMP/probe" >>"$TMP/sign.out" 2>&1; then
  die "证书已导入，但试签失败：$(tail -n 3 "$TMP/sign.out")"
fi
log "完成：签名证书「${IDENTITY}」可用。之后 scripts/deploy.sh 每次部署都用它给 ks 签名"
