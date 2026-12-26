#!/bin/sh
# 从 GitHub Release 安装 ks：判断系统与架构、下载、校验 SHA256、装到固定目录并按当前 shell 加入 PATH。
# 用法：curl -fsSL https://raw.githubusercontent.com/NekroAI/kitestring/main/scripts/install.sh | sh && export PATH="$HOME/.local/bin:$PATH"
# 环境变量：KS_VERSION（如 v0.1.0，仅限 0.x 正式版）、KS_INSTALL_DIR（默认 ~/.local/bin）、
# KS_NO_MODIFY_PATH=1（跳过修改 shell 配置文件）、KS_RELEASE_BASE（下载源，默认 https://github.com，试跑 / 镜像用）。
# 重跑即升级；ks install 写入的配置引用的是安装目录里的绝对路径，升级后重启常驻服务即可。
set -eu

REPO="NekroAI/kitestring"
RELEASE_BASE="${KS_RELEASE_BASE:-https://github.com}"
RELEASE_BASE="${RELEASE_BASE%/}"
DIR="${KS_INSTALL_DIR:-$HOME/.local/bin}"
case "$DIR" in
  /) ;;
  */) DIR="${DIR%/}" ;;
esac

fail() { echo "ks install: $*" >&2; exit 1; }

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) fail "暂不支持 $(uname -s)，目前只提供 macOS 与 Linux 版本" ;;
esac
case "$(uname -m)" in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) fail "暂不支持 $(uname -m) 架构" ;;
esac

command -v curl >/dev/null 2>&1 || fail "需要 curl"
if command -v sha256sum >/dev/null 2>&1; then
  sha() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  fail "需要 sha256sum 或 shasum 校验下载文件"
fi

# 只检查第一跳，不能把登录页或其他仓库 URL 末尾的版本当成发布标签。
tag="${KS_VERSION:-}"
if [ -z "$tag" ]; then
  prefix="$RELEASE_BASE/$REPO/releases/tag/"
  redirect=$(curl -q -fsSI -o /dev/null -w '%{http_code} %{redirect_url}' "$RELEASE_BASE/$REPO/releases/latest") ||
    fail "查询最新版本失败"
  case "$redirect" in
    30[12378]" $prefix"*) tag=${redirect#*" $prefix"} ;;
    *) fail "还没有发布版本或标签跳转无效" ;;
  esac
fi
case "$tag" in
  v[1-9]*) fail "其他主版本需单独安装。请用 KS_VERSION 指定 v0.x.y 正式版" ;;
  v0.*) ;;
  *) fail "仅支持 v0.x.y 正式版" ;;
esac
v="${tag#v}"
case "$v" in *[!0-9.]*) fail "仅支持 v0.x.y 正式版" ;; esac
printf '%s\n' "$v" | LC_ALL=C grep -Eq '^0\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' ||
  fail "仅支持 v0.x.y 正式版"

name="kitestring-$v-$os-$arch.tar.gz"
base="$RELEASE_BASE/$REPO/releases/download/$tag"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "下载 ks ${tag}（${os}-${arch}）…"
curl -fSL --progress-bar -o "$tmp/$name" "$base/$name" || fail "下载 $name 失败"
curl -fsSL -o "$tmp/SHA256SUMS.txt" "$base/SHA256SUMS.txt" || fail "下载 SHA256SUMS.txt 失败"

want=$(awk -v name="$name" 'NF == 2 && ($2 == name || $2 == "*" name) {print $1}' "$tmp/SHA256SUMS.txt")
[ -n "$want" ] || fail "SHA256SUMS.txt 里没有 $name"
[ "$(sha "$tmp/$name")" = "$want" ] || fail "$name 校验失败，文件可能不完整"

tar -xzf "$tmp/$name" -C "$tmp"
version=$("$tmp/ks" version) || fail "下载的 ks 无法运行，未安装"
case "$version" in
  "ks $v "*) ;;
  *) fail "下载的 ks 与 $tag 版本不符，未安装" ;;
esac
mkdir -p "$DIR"
# 先写临时文件再改名：正在运行的 daemon 不受影响，也不会留下半个文件。
cp "$tmp/ks" "$DIR/.ks.new"
chmod 755 "$DIR/.ks.new"
mv -f "$DIR/.ks.new" "$DIR/ks"
# macOS 的包里还有 Hub 的固定启动器（R-354）：放在 ks 旁边，ks install --hub 第一次注册时从这里装到
# ~/.kitestring/bin/ks-launcher；那份装好后不会被替换（macOS 的访问授权记在它上面）。
if [ -f "$tmp/ks-launcher" ]; then
  cp "$tmp/ks-launcher" "$DIR/.ks-launcher.new"
  chmod 755 "$DIR/.ks-launcher.new"
  mv -f "$DIR/.ks-launcher.new" "$DIR/ks-launcher"
fi

echo "✓ 已安装 $version → $DIR/ks"
configure_path() {
  case ":$PATH:" in
    *":$DIR:"*|*":$DIR/:"*) return 0 ;;
  esac

  shell_name="${SHELL:-}"
  shell_name="${shell_name##*/}"
  if [ "$DIR" = "$HOME/.local/bin" ]; then
    path_dir="\$HOME/.local/bin"
  else
    path_dir="$DIR"
  fi

  case "$shell_name" in
    zsh)
      rc="$HOME/.zshrc"
      line="export PATH=\"$path_dir:\$PATH\""
      alt_line="export PATH=\"$DIR:\$PATH\""
      ;;
    bash)
      if [ "$os" = darwin ]; then
        rc="$HOME/.bash_profile"
      else
        rc="$HOME/.bashrc"
      fi
      line="export PATH=\"$path_dir:\$PATH\""
      alt_line="export PATH=\"$DIR:\$PATH\""
      ;;
    fish)
      rc="$HOME/.config/fish/config.fish"
      line="set -gx PATH \"$path_dir\" \$PATH"
      alt_line="set -gx PATH \"$DIR\" \$PATH"
      ;;
    *)
      rc="$HOME/.profile"
      line="export PATH=\"$path_dir:\$PATH\""
      alt_line="export PATH=\"$DIR:\$PATH\""
      ;;
  esac

  case "${KS_NO_MODIFY_PATH:-}" in
    1|true|TRUE|yes|YES)
      echo "  ${DIR} 不在 PATH 中（已设置 KS_NO_MODIFY_PATH，未修改 ${rc}）；如需手动加入：${line}"
      return 0
      ;;
  esac

  if [ -f "$rc" ] && { grep -Fxq -- "$line" "$rc" || grep -Fxq -- "$alt_line" "$rc"; }; then
    echo "  PATH 配置已存在于 ${rc}"
    return 0
  fi

  if mkdir -p "$(dirname "$rc")" && {
    if [ -s "$rc" ] && [ -n "$(tail -c 1 "$rc")" ]; then
      printf '\n' >> "$rc"
    fi
    printf '%s\n' "$line" >> "$rc"
  }; then
    echo "  已将 ${DIR} 加入 PATH（写入 ${rc}）"
  else
    echo "  未能写入 ${rc}，请手动加入 PATH：${line}" >&2
  fi
}

configure_path
cat <<EOF

接下来（网页「设置 → 设备 → 接入设备」弹出的指引里有按平台写好的完整命令）：
  1. ks login --hub <Hub 地址> --token kst_xxx
  2. ks install            # 写入 Claude Code / Codex 的 hook、MCP，并注册 daemon 常驻服务（--dry-run 先预览）
  3. ks status             # 看到 "connected": true 就连上了
EOF
if [ "$os" = darwin ]; then
  echo "已接入过的设备：再次运行 ks install，即用新版本重启常驻服务"
else
  echo "已接入过的设备：systemctl --user restart kitestring-daemon（Hub 所在设备再重启 kitestring-hub）"
fi
