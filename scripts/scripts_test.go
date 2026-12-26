// Package scripts 只放脚本的测试（R-354）：deploy.sh 的备份目录、migrate-storage.sh 的拷贝与核对。
package scripts

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func runScript(t *testing.T, env []string, name string, args ...string) (string, int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("脚本只在 macOS / Linux 上跑")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("没有 bash")
	}
	cmd := exec.Command("bash", append([]string{name}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

// deployEnv 是演示环境：数据、安装路径都在临时目录，launchctl 换成 true；
// daemon 的 plist 默认指向临时目录里不存在的文件（不碰本机 ~/Library/LaunchAgents）；
// security / codesign 换成假脚本（R-641 / R-648）：假专用钥匙串文件与假登录钥匙串都在临时目录，不读写真钥匙串
func deployEnv(t *testing.T, home string, extra ...string) []string {
	bin := filepath.Join(home, "bin", "ks")
	daemonPlist := filepath.Join(home, "ai.nekro.kitestring.daemon.plist")
	security, codesign, signingKC, loginKC := fakeSigningTools(t, true, "Kitestring Local Signing")
	return append([]string{
		"KS_HOME=" + home,
		"KS_BIN=" + bin,
		"KS_HUB_URL=http://127.0.0.1:1",
		"LAUNCHD_PREFIX=gui/0",
		"KS_LAUNCHCTL=true",
		"KS_BACKUP_DIR=",
		"KS_DAEMON_PLIST=" + daemonPlist,
		"KS_SECURITY=" + security,
		"KS_CODESIGN=" + codesign,
		"KS_CODESIGN_IDENTITY=",
		"KS_SIGNING_KEYCHAIN=" + signingKC,
		"KS_LOGIN_KEYCHAIN=" + loginKC,
		"KS_KEYCHAIN_SERVICE=",
		"KS_KEYCHAIN_ACCOUNT=",
		"KS_MANAGED_BY_DAEMON=",
		"KS_DEPLOY_FORCE_IN_DAEMON=",
		"KS_DEPLOY_DETACHED=",
	}, extra...)
}

// fakeSigningTools 造假的 security（支持 find-identity / find-generic-password / unlock-keychain / lock-keychain）、
// 假的 codesign、假的专用签名钥匙串文件和假的登录钥匙串路径，全部在 t.TempDir() 内，绝不碰真钥匙串
func fakeSigningTools(t *testing.T, withPassword bool, identities ...string) (security, codesign, signingKC, loginKC string) {
	t.Helper()
	dir := t.TempDir()
	signingKC = filepath.Join(dir, "kitestring-signing.keychain-db")
	loginKC = filepath.Join(dir, "login.keychain-db")
	if err := os.WriteFile(signingKC, []byte("fake-keychain"), 0o600); err != nil {
		t.Fatal(err)
	}
	var list strings.Builder
	for i, id := range identities {
		fmt.Fprintf(&list, "echo '  %d) 0123456789ABCDEF \"%s\"'\n", i+1, id)
	}
	pwBranch := "exit 44 ;;\n"
	if withPassword {
		pwBranch = "for a in \"$@\"; do [ \"$a\" = \"-w\" ] && echo 'mock-secret-pass-9999'; done; exit 0 ;;\n"
	}
	security = filepath.Join(dir, "security")
	sec := "#!/bin/sh\n" +
		"cmd=\"$1\"; shift\n" +
		"case \"$cmd\" in\n" +
		"find-identity)\n" + list.String() + "echo '     " + fmt.Sprint(len(identities)) + " identities found'; exit 0 ;;\n" +
		"find-generic-password)\n" + pwBranch +
		"unlock-keychain|lock-keychain) exit 0 ;;\n" +
		"*) exit 44 ;;\n" +
		"esac\n"
	if err := os.WriteFile(security, []byte(sec), 0o755); err != nil {
		t.Fatal(err)
	}
	codesign = filepath.Join(dir, "codesign")
	if err := os.WriteFile(codesign, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return security, codesign, signingKC, loginKC
}

// R-641 / R-648：macOS 上 dry-run 在构建之后、替换之前列出解锁专用钥匙串、用 --keychain 签名、锁回和核对步骤；
// 专用钥匙串缺失、证书缺失或密码条目取不到时在构建之前非零退出、提示运行初始化脚本，不动程序
func TestDeployCodesign(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("只在 macOS 上签名")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin", "ks")
	out, code := runScript(t, deployEnv(t, home), "deploy.sh", "--dry-run")
	build := strings.Index(out, "build\n")
	unlock := strings.Index(out, "取出密码并解锁专用钥匙串")
	sign := strings.Index(out, "/codesign --force --timestamp=none --keychain ")
	lock := strings.Index(out, " lock-keychain ")
	verify := strings.Index(out, " --verify --strict ")
	replace := strings.Index(out, "rm "+bin+" && cp")
	if code != 0 || !strings.Contains(out, "签名证书：Kitestring Local Signing（专用钥匙串：") {
		t.Fatalf("证书与专用钥匙串就绪时 dry-run 应通过并写明专用钥匙串（退出码 %d）：%s", code, out)
	}
	if build < 0 || unlock < build || sign < unlock || lock < sign || verify < lock || replace < verify {
		t.Fatalf("顺序应为 构建->解锁->签名->锁回->核对->替换（构建 %d 解锁 %d 签名 %d 锁回 %d 核对 %d 替换 %d）：%s", build, unlock, sign, lock, verify, replace, out)
	}
	if strings.Contains(out, "mock-secret-pass-9999") {
		t.Fatalf("dry-run 输出绝不能打印密码：%s", out)
	}

	// KS_CODESIGN_IDENTITY 换个名字：用它查、用它签
	out, code = runScript(t, deployEnv(t, home, "KS_CODESIGN_IDENTITY=Kitestring Local Signing"), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "-s Kitestring Local Signing --identifier ai.nekro.kitestring") {
		t.Fatalf("显式证书名（退出码 %d）：%s", code, out)
	}

	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	emptySec, _, _, _ := fakeSigningTools(t, true)
	noPassSec, _, _, _ := fakeSigningTools(t, false, "Kitestring Local Signing")
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"专用钥匙串缺失": {
			env:  deployEnv(t, home, "KS_SIGNING_KEYCHAIN="+filepath.Join(home, "missing.keychain-db")),
			want: "缺少纸鸢专用签名钥匙串",
		},
		"证书名对不上": {
			env:  deployEnv(t, home, "KS_CODESIGN_IDENTITY=Kitestring Missing Cert"),
			want: "里没有签名证书",
		},
		"专用钥匙串是空的": {
			env:  deployEnv(t, home, "KS_SECURITY="+emptySec),
			want: "里没有签名证书",
		},
		"登录钥匙串取不到密码": {
			env:  deployEnv(t, home, "KS_SECURITY="+noPassSec),
			want: "取不到专用签名钥匙串的密码",
		},
	} {
		out, code = runScript(t, tc.env, "deploy.sh", "--dry-run")
		if code == 0 || !strings.Contains(out, tc.want) || !strings.Contains(out, "scripts/codesign-init.sh") || !strings.Contains(out, "不会退回临时签名") {
			t.Fatalf("%s：应非零退出并提示运行初始化脚本（退出码 %d）：%s", name, code, out)
		}
		if strings.Contains(out, "目标提交") || strings.Contains(out, "--identifier") {
			t.Fatalf("%s：签名条件不满足应在构建之前停下：%s", name, out)
		}
		if b, _ := os.ReadFile(bin); string(b) != "old" {
			t.Fatalf("%s：程序被动了", name)
		}
	}

	// 静态核对：签名在替换之前、使用 --keychain、失败锁回且不打印任何密码变量
	src, err := os.ReadFile("deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Index(s, `--keychain "$KS_SIGNING_KEYCHAIN" -s "$KS_CODESIGN_IDENTITY" --identifier "$CODESIGN_ID" "$BUILD/bin/ks"`) < 0 ||
		strings.Index(s, `--keychain "$KS_SIGNING_KEYCHAIN"`) > strings.Index(s, `cp "$BUILD/bin/ks" "$KS_BIN"`) {
		t.Fatal("签名应使用 --keychain 指定专用钥匙串，且位于替换之前")
	}
	for _, line := range strings.Split(s, "\n") {
		if (strings.Contains(line, "echo") || strings.Contains(line, "printf") || strings.Contains(line, "log ") || strings.Contains(line, "run ")) &&
			(strings.Contains(line, "signing_pass") || strings.Contains(line, "probe_pass")) {
			t.Fatalf("deploy.sh 不该打印或经 run 输出密码变量：%s", line)
		}
	}
}

// statefulMockSigningTools 造带状态目录的假 security 与假 codesign，完整模拟 R-648 初始化、迁移、复用、重置与失败清理，绝不写写真钥匙串
func statefulMockSigningTools(t *testing.T) (stateDir, security, codesign, signingKC, loginKC string) {
	t.Helper()
	stateDir = t.TempDir()
	signingKC = filepath.Join(stateDir, "kitestring-signing.keychain-db")
	loginKC = filepath.Join(stateDir, "login.keychain-db")
	if err := os.WriteFile(loginKC, []byte("mock-login"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "searchlist"), []byte("    \""+loginKC+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	security = filepath.Join(stateDir, "security")
	secScript := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
STATE=%q
LOG="$STATE/calls.log"
cmd="$1"; shift
printf '%%s\n' "$cmd" >>"$LOG"

case "$cmd" in
  add-generic-password)
    if [ -f "$STATE/fail_login_locked" ]; then
      echo "security: SecKeychainItemCreateFromContent (<NULL>): User interaction is not allowed." >&2
      exit 36
    fi
    pw=""
    has_t=0
    while [ $# -gt 0 ]; do
      case "$1" in
        -w) pw="$2"; shift 2 ;;
        -T) [ "$2" = "/usr/bin/security" ] && has_t=1; shift 2 ;;
        -a|-s|-l) shift 2 ;;
        -U) shift ;;
        *) shift ;;
      esac
    done
    [ "$has_t" = 1 ] || { echo "missing -T /usr/bin/security" >&2; exit 2; }
    printf '%%s' "$pw" >"$STATE/stored_pass"
    ;;
  delete-generic-password)
    rm -f "$STATE/stored_pass"
    ;;
  find-generic-password)
    [ -f "$STATE/stored_pass" ] || exit 44
    want_w=0
    for a in "$@"; do [ "$a" = "-w" ] && want_w=1; done
    if [ "$want_w" = 1 ]; then
      cat "$STATE/stored_pass"
    fi
    ;;
  create-keychain)
    pw=""
    kc=""
    while [ $# -gt 0 ]; do
      case "$1" in
        -p) pw="$2"; shift 2 ;;
        *) kc="$1"; shift ;;
      esac
    done
    printf '%%s' "$pw" >"$STATE/kc_pass"
    printf 'created\n' >"$kc"
    printf 'locked' >"$STATE/lock_state"
    ;;
  delete-keychain)
    rm -f "$1" "$STATE/kc_pass" "$STATE/has_identity" "$STATE/partition_set" "$STATE/lock_state"
    ;;
  set-keychain-settings)
    printf 'ok' >"$STATE/settings_set"
    ;;
  list-keychains)
    is_set=0
    args=()
    while [ $# -gt 0 ]; do
      case "$1" in
        -d) shift 2 ;;
        -s) is_set=1; shift ;;
        *) args+=("$1"); shift ;;
      esac
    done
    if [ "$is_set" = 1 ]; then
      : >"$STATE/searchlist"
      for p in "${args[@]}"; do
        printf '    "%%s"\n' "$p" >>"$STATE/searchlist"
      done
    else
      cat "$STATE/searchlist"
    fi
    ;;
  unlock-keychain)
    pw=""
    while [ $# -gt 0 ]; do
      case "$1" in
        -p) pw="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    [ -f "$STATE/kc_pass" ] || exit 50
    [ "$pw" = "$(cat "$STATE/kc_pass")" ] || exit 51
    printf 'unlocked' >"$STATE/lock_state"
    ;;
  lock-keychain)
    printf 'locked' >"$STATE/lock_state"
    ;;
  import)
    p12_pass=""
    has_codesign=0
    has_security=0
    while [ $# -gt 0 ]; do
      case "$1" in
        -P) p12_pass="$2"; shift 2 ;;
        -T)
          [ "$2" = "/usr/bin/codesign" ] && has_codesign=1
          [ "$2" = "/usr/bin/security" ] && has_security=1
          shift 2 ;;
        -k|-f) shift 2 ;;
        *) shift ;;
      esac
    done
    [ "$has_codesign" = 1 ] && [ "$has_security" = 1 ] || { echo "missing -T" >&2; exit 2; }
    printf '%%s' "$p12_pass" >"$STATE/p12_pass"
    printf 'Kitestring Local Signing' >"$STATE/has_identity"
    ;;
  set-key-partition-list)
    if [ -f "$STATE/fail_partition" ]; then
      echo "mock partition failure" >&2
      exit 1
    fi
    part=""
    pw=""
    while [ $# -gt 0 ]; do
      case "$1" in
        -S) part="$2"; shift 2 ;;
        -k) pw="$2"; shift 2 ;;
        -s) shift ;;
        *) shift ;;
      esac
    done
    [ "$part" = "apple-tool:,apple:,codesign:" ] || { echo "bad partition: $part" >&2; exit 2; }
    [ "$pw" = "$(cat "$STATE/kc_pass")" ] || { echo "bad partition password" >&2; exit 51; }
    printf '%%s' "$part" >"$STATE/partition_set"
    ;;
  find-identity)
    kc=""
    for a in "$@"; do kc="$a"; done
    if [ "$kc" = %q ]; then
      if [ -f "$STATE/old_login_cert" ]; then
        echo '  1) AAAA1111 "Kitestring Local Signing"'
        echo '     1 valid identities found'
      else
        echo '     0 valid identities found'
      fi
    elif [ -f "$STATE/has_identity" ]; then
      printf '  1) BBBB2222 "%%s"\n' "$(cat "$STATE/has_identity")"
      echo '     1 valid identities found'
    else
      echo '     0 valid identities found'
    fi
    ;;
  find-certificate)
    kc=""
    for a in "$@"; do kc="$a"; done
    if [ "$kc" = %q ] && [ -f "$STATE/old_login_cert" ]; then
      exit 0
    fi
    if [ "$kc" = %q ] && [ -f "$STATE/orphan_cert" ]; then
      exit 0
    fi
    exit 44
    ;;
  *)
    exit 44
    ;;
esac
`, stateDir, loginKC, loginKC, signingKC)
	if err := os.WriteFile(security, []byte(secScript), 0o755); err != nil {
		t.Fatal(err)
	}

	codesign = filepath.Join(stateDir, "codesign")
	csScript := fmt.Sprintf(`#!/usr/bin/env bash
set -euo pipefail
STATE=%q
if [ "${1:-}" = "--verify" ]; then
  exit 0
fi
[ "$(cat "$STATE/lock_state" 2>/dev/null || true)" = "unlocked" ] || { echo "keychain locked" >&2; exit 1; }
has_kc=0
while [ $# -gt 0 ]; do
  if [ "$1" = "--keychain" ] && [ "$2" = %q ]; then
    has_kc=1
    shift 2
    continue
  fi
  shift
done
[ "$has_kc" = 1 ] || { echo "missing --keychain" >&2; exit 2; }
printf 'signed\n' >>"$STATE/codesign.log"
`, stateDir, signingKC)
	if err := os.WriteFile(codesign, []byte(csScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return stateDir, security, codesign, signingKC, loginKC
}

// R-641 / R-648：初始化专用签名钥匙串全流程（含随机密码存入登录钥匙串、分区列表、锁回、二次幂等复用、旧证书迁移、失败清理与密钥不泄漏）
func TestCodesignInit(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("只用于 macOS")
	}

	t.Run("首次初始化全流程与幂等复用", func(t *testing.T) {
		stateDir, security, codesign, signingKC, loginKC := statefulMockSigningTools(t)
		env := []string{
			"KS_SECURITY=" + security,
			"KS_CODESIGN=" + codesign,
			"KS_SIGNING_KEYCHAIN=" + signingKC,
			"KS_LOGIN_KEYCHAIN=" + loginKC,
			"KS_CODESIGN_IDENTITY=",
		}

		// dry-run 不建钥匙串、不写密码
		out, code := runScript(t, env, "codesign-init.sh", "--dry-run")
		if code != 0 || !strings.Contains(out, "[dry-run]") || !strings.Contains(out, "set-key-partition-list -S apple-tool:,apple:,codesign:") || !strings.Contains(out, "--keychain "+signingKC) {
			t.Fatalf("dry-run 应列出专用钥匙串与分区列表步骤（%d）：%s", code, out)
		}
		if _, err := os.Stat(signingKC); err == nil {
			t.Fatalf("dry-run 不该创建专用钥匙串：%s", signingKC)
		}

		// 真正跑一遍初始化（全部写入 mock stateDir，不碰真钥匙串）
		out, code = runScript(t, env, "codesign-init.sh")
		if code != 0 || !strings.Contains(out, "完成：纸鸢专用签名钥匙串") {
			t.Fatalf("首次初始化应成功（%d）：%s", code, out)
		}
		if b, _ := os.ReadFile(filepath.Join(stateDir, "partition_set")); string(b) != "apple-tool:,apple:,codesign:" {
			t.Fatalf("未设置私钥分区列表：%q", string(b))
		}
		if b, _ := os.ReadFile(filepath.Join(stateDir, "lock_state")); string(b) != "locked" {
			t.Fatalf("初始化结束后专用钥匙串应锁回，当前：%q", string(b))
		}
		if sl, _ := os.ReadFile(filepath.Join(stateDir, "searchlist")); !strings.Contains(string(sl), loginKC) || !strings.Contains(string(sl), signingKC) {
			t.Fatalf("搜索列表应同时保留登录钥匙串并加入专用钥匙串：%s", string(sl))
		}
		// 密码与 p12 密码绝不能出现在输出里
		for _, secretFile := range []string{"kc_pass", "stored_pass", "p12_pass"} {
			sec, err := os.ReadFile(filepath.Join(stateDir, secretFile))
			if err != nil || len(sec) < 16 {
				t.Fatalf("mock 应记录随机密码 %s：%v", secretFile, err)
			}
			if strings.Contains(out, string(sec)) {
				t.Fatalf("初始化输出泄漏了 %s！", secretFile)
			}
		}

		// 二次运行：幂等直接复用，不重建钥匙串，结束后仍锁回，且不打印密码
		out2, code2 := runScript(t, env, "codesign-init.sh")
		if code2 != 0 || !strings.Contains(out2, "直接复用") {
			t.Fatalf("再次运行应直接复用并退出 0（%d）：%s", code2, out2)
		}
		if b, _ := os.ReadFile(filepath.Join(stateDir, "lock_state")); string(b) != "locked" {
			t.Fatalf("复用验证后应锁回，当前：%q", string(b))
		}
		kcPass, _ := os.ReadFile(filepath.Join(stateDir, "kc_pass"))
		if strings.Contains(out2, string(kcPass)) {
			t.Fatal("复用输出泄漏了专用钥匙串密码")
		}

		// --reset 重建专用钥匙串：生成新密码、重新设分区列表、锁回且不泄漏新密码
		out3, code3 := runScript(t, env, "codesign-init.sh", "--reset")
		if code3 != 0 || !strings.Contains(out3, "删除旧的专用签名钥匙串") || !strings.Contains(out3, "完成：纸鸢专用签名钥匙串") {
			t.Fatalf("--reset 应重建专用钥匙串（%d）：%s", code3, out3)
		}
		newPass, _ := os.ReadFile(filepath.Join(stateDir, "kc_pass"))
		if len(newPass) < 16 || string(newPass) == string(kcPass) {
			t.Fatalf("--reset 应生成新随机密码")
		}
		if strings.Contains(out3, string(newPass)) {
			t.Fatal("--reset 输出泄漏了新密码")
		}
		if b, _ := os.ReadFile(filepath.Join(stateDir, "lock_state")); string(b) != "locked" {
			t.Fatalf("--reset 后应锁回，当前：%q", string(b))
		}
	})

	t.Run("从登录钥匙串旧证书迁移提示", func(t *testing.T) {
		stateDir, security, codesign, signingKC, loginKC := statefulMockSigningTools(t)
		if err := os.WriteFile(filepath.Join(stateDir, "old_login_cert"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{
			"KS_SECURITY=" + security,
			"KS_CODESIGN=" + codesign,
			"KS_SIGNING_KEYCHAIN=" + signingKC,
			"KS_LOGIN_KEYCHAIN=" + loginKC,
		}
		out, code := runScript(t, env, "codesign-init.sh")
		if code != 0 || !strings.Contains(out, "检测到登录钥匙串") || !strings.Contains(out, "迁移提示") || !strings.Contains(out, "外接盘") {
			t.Fatalf("迁移场景应完成初始化并提示外接盘重新授权（%d）：%s", code, out)
		}
	})

	t.Run("登录钥匙串锁定与半途失败清理", func(t *testing.T) {
		stateDir, security, codesign, signingKC, loginKC := statefulMockSigningTools(t)
		if err := os.WriteFile(filepath.Join(stateDir, "fail_login_locked"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{
			"KS_SECURITY=" + security,
			"KS_CODESIGN=" + codesign,
			"KS_SIGNING_KEYCHAIN=" + signingKC,
			"KS_LOGIN_KEYCHAIN=" + loginKC,
		}
		out, code := runScript(t, env, "codesign-init.sh")
		if code == 0 || !strings.Contains(out, "登录钥匙串锁着") {
			t.Fatalf("登录钥匙串锁着应明确提示（%d）：%s", code, out)
		}
		if _, err := os.Stat(signingKC); err == nil {
			t.Fatalf("登录钥匙串写入失败时不应残留专用钥匙串文件")
		}

		// 半途 set-key-partition-list 失败：应清理掉刚建的半成品专用钥匙串
		_ = os.Remove(filepath.Join(stateDir, "fail_login_locked"))
		if err := os.WriteFile(filepath.Join(stateDir, "fail_partition"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code = runScript(t, env, "codesign-init.sh")
		if code == 0 || !strings.Contains(out, "设置私钥分区列表失败") {
			t.Fatalf("分区列表失败应非零退出（%d）：%s", code, out)
		}
		if _, err := os.Stat(signingKC); err == nil {
			t.Fatalf("半途失败应清理刚建的专用钥匙串")
		}
	})

	t.Run("有证书无私钥或缺少配套密码应报错提示reset", func(t *testing.T) {
		stateDir, security, codesign, signingKC, loginKC := statefulMockSigningTools(t)
		if err := os.WriteFile(signingKC, []byte("partial"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stateDir, "orphan_cert"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{
			"KS_SECURITY=" + security,
			"KS_CODESIGN=" + codesign,
			"KS_SIGNING_KEYCHAIN=" + signingKC,
			"KS_LOGIN_KEYCHAIN=" + loginKC,
		}
		out, code := runScript(t, env, "codesign-init.sh")
		if code == 0 || !strings.Contains(out, "没有对应的私钥") || !strings.Contains(out, "--reset") {
			t.Fatalf("有证书没私钥应非零退出并提示 --reset（%d）：%s", code, out)
		}
		// 缺密码条目
		_ = os.Remove(filepath.Join(stateDir, "orphan_cert"))
		if err := os.WriteFile(filepath.Join(stateDir, "has_identity"), []byte("Kitestring Local Signing"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, code = runScript(t, env, "codesign-init.sh")
		if code == 0 || !strings.Contains(out, "找不到配套密码") || !strings.Contains(out, "--reset") {
			t.Fatalf("缺配套密码应非零退出并提示 --reset（%d）：%s", code, out)
		}
	})

	// 静态检查：私钥和密码变量不打印
	src, err := os.ReadFile("codesign-init.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if (strings.Contains(line, "echo") || strings.Contains(line, "printf") || strings.Contains(line, "log ")) &&
			(strings.Contains(line, "P12_PASS") || strings.Contains(line, "KC_PASS") || strings.Contains(line, "existing_pass") ||
				strings.Contains(line, "verify_pass") || strings.Contains(line, "probe_pass") || strings.Contains(line, "key.pem")) {
			t.Fatalf("codesign-init.sh 不该打印密码或私钥：%s", line)
		}
	}
}

// R-354：指定的备份目录不可用（外置硬盘没挂上）时，deploy.sh 在构建前失败退出，不建目录、不动程序
func TestDeployBackupDirUnavailable(t *testing.T) {
	home := t.TempDir()
	missing := filepath.Join(home, "Volumes", "SSD", "backups")
	bin := filepath.Join(home, "bin", "ks")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]string{
		"环境变量":       deployEnv(t, home, "KS_BACKUP_DIR="+missing),
		"backup-dir": deployEnv(t, home),
	}
	if err := os.WriteFile(filepath.Join(home, "backup-dir"), []byte(missing+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, env := range cases {
		for _, args := range [][]string{{"--dry-run"}, {}} {
			out, code := runScript(t, env, "deploy.sh", args...)
			if code == 0 || !strings.Contains(out, "备份目录不可用") || !strings.Contains(out, "没有改任何东西") {
				t.Fatalf("%s %v：应失败并说明（退出码 %d）：%s", name, args, code, out)
			}
			if strings.Contains(out, "目标提交") {
				t.Fatalf("%s %v：不该走到构建：%s", name, args, out)
			}
			for _, p := range []string{missing, filepath.Join(home, "backups")} {
				if _, err := os.Stat(p); err == nil {
					t.Fatalf("%s %v：不该建出 %s", name, args, p)
				}
			}
			if b, _ := os.ReadFile(bin); string(b) != "old" {
				t.Fatalf("%s %v：程序被动了", name, args)
			}
		}
	}
}

// R-354：backup-dir 指到可用目录时 dry-run 用它备份、清理旧备份也在它里面；不配置时用默认目录
func TestDeployBackupDirConfigured(t *testing.T) {
	home := t.TempDir()
	ext := filepath.Join(t.TempDir(), "ssd backups")
	if err := os.Mkdir(ext, 0o755); err != nil {
		t.Fatal(err)
	}
	out, code := runScript(t, deployEnv(t, home), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "备份目录："+filepath.Join(home, "backups")+"（默认）") {
		t.Fatalf("默认目录（退出码 %d）：%s", code, out)
	}
	for i := 0; i < 12; i++ {
		if err := os.WriteFile(filepath.Join(ext, "ks-20260101-0000"+string(rune('a'+i))), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "backup-dir"), []byte(ext+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code = runScript(t, deployEnv(t, home), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "备份目录："+ext+"（来自 "+filepath.Join(home, "backup-dir")+"）") {
		t.Fatalf("backup-dir（退出码 %d）：%s", code, out)
	}
	if !strings.Contains(out, "删除旧备份 "+ext+"/ks-20260101-0000a") || strings.Contains(out, "ks-20260101-0000c") {
		t.Fatalf("应只清理新目录里最旧的两份：%s", out)
	}
	// 环境变量优先于 backup-dir
	env2 := t.TempDir()
	out, code = runScript(t, deployEnv(t, home, "KS_BACKUP_DIR="+env2), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "备份目录："+env2+"（来自 环境变量 KS_BACKUP_DIR）") {
		t.Fatalf("环境变量优先（退出码 %d）：%s", code, out)
	}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// R-354：迁移拷贝后核对通过才提示下一步；内容不一致时核对不通过、不删旧目录；删除要显式确认
func TestMigrateStorage(t *testing.T) {
	ks := t.TempDir()
	src := filepath.Join(t.TempDir(), "files")
	writeTree(t, src, map[string]string{"a.png": "A", "sub/b c.txt": "B", "proto/x/index.html": "<p>"})
	vol := t.TempDir()
	dst := filepath.Join(vol, "files")
	env := []string{"KS_HOME=" + ks}

	// 上一层不存在（硬盘没挂上）：拒绝
	out, code := runScript(t, env, "migrate-storage.sh", "copy", src, filepath.Join(vol, "nope", "files"))
	if code == 0 || !strings.Contains(out, "上一层不存在") {
		t.Fatalf("挂载点不在应拒绝（%d）：%s", code, out)
	}
	// dry-run 不拷贝
	out, code = runScript(t, env, "migrate-storage.sh", "copy", src, dst, "--dry-run")
	if _, err := os.Stat(dst); code != 0 || err == nil {
		t.Fatalf("dry-run 不该建目录（%d）：%s", code, out)
	}
	// 拷贝并核对通过
	out, code = runScript(t, env, "migrate-storage.sh", "copy", src, dst)
	if code != 0 || !strings.Contains(out, "结果：通过") || !strings.Contains(out, "旧目录文件数：3") || !strings.Contains(out, "下一步") {
		t.Fatalf("拷贝应通过（%d）：%s", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "sub", "b c.txt")); string(b) != "B" {
		t.Fatalf("没拷过去")
	}
	recs, _ := filepath.Glob(filepath.Join(ks, "migrations", "*-files.txt"))
	if len(recs) == 0 {
		t.Fatalf("没有核对记录")
	}
	// 新目录多出文件（切换后新传的）不算不通过
	writeTree(t, dst, map[string]string{"new.png": "N"})
	if out, code = runScript(t, env, "migrate-storage.sh", "verify", src, dst); code != 0 || !strings.Contains(out, "新目录多出：1") {
		t.Fatalf("多出文件应通过（%d）：%s", code, out)
	}
	// 不写确认参数：不删
	if out, code = runScript(t, env, "migrate-storage.sh", "delete-old", src, dst); code == 0 || !strings.Contains(out, "--confirm-delete-old") {
		t.Fatalf("没确认应拒绝（%d）：%s", code, out)
	}
	// 内容被改：核对不通过，带确认也不删
	writeTree(t, dst, map[string]string{"a.png": "X"})
	os.Remove(filepath.Join(dst, "proto", "x", "index.html"))
	out, code = runScript(t, env, "migrate-storage.sh", "delete-old", src, dst, "--confirm-delete-old")
	if code == 0 || !strings.Contains(out, "结果：不通过") || !strings.Contains(out, "不一致\t./a.png") || !strings.Contains(out, "缺少\t./proto/x/index.html") {
		t.Fatalf("应核对不通过（%d）：%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(src, "a.png")); err != nil {
		t.Fatalf("核对不通过时旧目录被删了")
	}
	// 重新拷贝后：dry-run 不删，确认后删除旧目录
	if out, code = runScript(t, env, "migrate-storage.sh", "copy", src, dst); code != 0 {
		t.Fatalf("重拷应通过（%d）：%s", code, out)
	}
	if out, code = runScript(t, env, "migrate-storage.sh", "delete-old", src, dst, "--confirm-delete-old", "--dry-run"); code != 0 {
		t.Fatalf("dry-run 删除（%d）：%s", code, out)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("dry-run 把旧目录删了")
	}
	if out, code = runScript(t, env, "migrate-storage.sh", "delete-old", src, dst, "--confirm-delete-old"); code != 0 || !strings.Contains(out, "已删除旧目录") {
		t.Fatalf("确认后应删除（%d）：%s", code, out)
	}
	if _, err := os.Stat(src); err == nil {
		t.Fatalf("旧目录还在")
	}
}

// R-382：hub 的 plist 缺 ProcessType 时，dry-run 说明会先备份再补上、hub 改用 bootout + bootstrap 重启；已有的不动，照旧 kickstart
func TestDeployHubPlistProcessType(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("只在 macOS 上补 plist")
	}
	home := t.TempDir()
	plist := filepath.Join(t.TempDir(), "ai.nekro.kitestring.hub.plist")
	write := func(extra string) {
		c := "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<plist version=\"1.0\">\n<dict>\n\t<key>Label</key>\n\t<string>ai.nekro.kitestring.hub</string>\n" + extra + "</dict>\n</plist>\n"
		if err := os.WriteFile(plist, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("")
	out, code := runScript(t, deployEnv(t, home, "KS_HUB_PLIST="+plist), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "补 ProcessType Interactive") || !strings.Contains(out, "hub-plist-") ||
		!strings.Contains(out, "bootout gui/0/ai.nekro.kitestring.hub") || !strings.Contains(out, "bootstrap gui/0 "+plist) ||
		strings.Contains(out, "kickstart -k gui/0/ai.nekro.kitestring.hub\n") {
		t.Fatalf("缺 ProcessType 时应备份、补上并 bootout + bootstrap（退出码 %d）：%s", code, out)
	}
	if b, _ := os.ReadFile(plist); strings.Contains(string(b), "ProcessType") {
		t.Fatal("dry-run 不该改 plist")
	}
	write("\t<key>ProcessType</key>\n\t<string>Interactive</string>\n")
	out, code = runScript(t, deployEnv(t, home, "KS_HUB_PLIST="+plist), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "hub 的 plist 不用改") || strings.Contains(out, "bootout gui/0/ai.nekro.kitestring.hub") ||
		!strings.Contains(out, "kickstart -k gui/0/ai.nekro.kitestring.hub") {
		t.Fatalf("已有 ProcessType 时不动、照旧 kickstart（退出码 %d）：%s", code, out)
	}
}

// R-386：daemon 换程序后一律 bootout + bootstrap 重启（kickstart -k 可能因启动约束要不回来而一直 spawn failed）；
// 没有 daemon 的 plist 时退回 kickstart -k；回滚走同一个 restart_services
func TestDeployDaemonReload(t *testing.T) {
	home := t.TempDir()
	plist := filepath.Join(home, "ai.nekro.kitestring.daemon.plist")
	out, code := runScript(t, deployEnv(t, home), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "kickstart -k gui/0/ai.nekro.kitestring.daemon") || strings.Contains(out, "bootout gui/0/ai.nekro.kitestring.daemon") {
		t.Fatalf("没有 daemon 的 plist 时应退回 kickstart -k（退出码 %d）：%s", code, out)
	}
	if err := os.WriteFile(plist, []byte("<plist/>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code = runScript(t, deployEnv(t, home), "deploy.sh", "--dry-run")
	boot := strings.Index(out, "bootout gui/0/ai.nekro.kitestring.daemon")
	strap := strings.Index(out, "bootstrap gui/0 "+plist)
	if code != 0 || boot < 0 || strap < boot || strings.Contains(out, "kickstart -k gui/0/ai.nekro.kitestring.daemon") {
		t.Fatalf("有 daemon 的 plist 时应 bootout 再 bootstrap、不用 kickstart（退出码 %d）：%s", code, out)
	}
	src, err := os.ReadFile("deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	// 部署和回滚都经 restart_services → restart_daemon 重启 daemon，别处不再有 daemon 的 kickstart -k
	if strings.Count(string(src), `kickstart -k "$LAUNCHD_PREFIX/$LAUNCHD_DAEMON"`) != 1 {
		t.Fatal("daemon 的 kickstart -k 只应留在没有 plist 时的退路里")
	}
}

// 托管会话运行在 ai.nekro.kitestring.daemon 的 launchd job 内时，deploy.sh 必须先转交独立一次性 launchd 任务，
// 避免 bootout 杀掉自身导致后续 bootstrap / 核对 / 回滚全部中断；
// R-703：$KS_LAUNCHER 可执行时以它作为首参启动 wrapper（继承外置硬盘权限），不可用时回退直接执行 wrapper。
func TestDeployDetachesWhenInsideDaemon(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("仅 macOS launchd 需要脱离 daemon job")
	}
	home := t.TempDir()

	// 1. --dry-run：提示会转交独立任务，但仍继续打印后续预览步骤
	out, code := runScript(t, deployEnv(t, home, "KS_MANAGED_BY_DAEMON=1"), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "转交独立 launchd 一次性任务") || !strings.Contains(out, "pnpm build") {
		t.Fatalf("dry-run 应提示转交并继续预览（退出码 %d）：%s", code, out)
	}

	// 编译真实的 ks-launcher，验证经它拉起 #!/usr/bin/env bash 包装脚本无 ENOEXEC 且透传退出码
	realLauncher := filepath.Join(t.TempDir(), "ks-launcher")
	buildCmd := exec.Command("go", "build", "-o", realLauncher, "../cmd/ks-launcher")
	if buildOut, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("编译 ks-launcher 失败：%v\n%s", err, buildOut)
	}

	extractProgramArgs := func(plistXML string) []string {
		start := strings.Index(plistXML, "<key>ProgramArguments</key>")
		if start < 0 {
			t.Fatalf("plist 缺少 ProgramArguments：%s", plistXML)
		}
		rest := plistXML[start:]
		arrStart := strings.Index(rest, "<array>")
		arrEnd := strings.Index(rest, "</array>")
		if arrStart < 0 || arrEnd < arrStart {
			t.Fatalf("plist 的 ProgramArguments 缺少 <array>：%s", plistXML)
		}
		var args []string
		for _, line := range strings.Split(rest[arrStart:arrEnd], "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "<string>") && strings.HasSuffix(line, "</string>") {
				args = append(args, strings.TrimSuffix(strings.TrimPrefix(line, "<string>"), "</string>"))
			}
		}
		return args
	}

	runCase := func(t *testing.T, launcherPath string, expectLauncher bool) {
		t.Helper()
		caseHome := t.TempDir()
		logFile := filepath.Join(caseHome, "fake-launchctl.log")
		capturedPlist := filepath.Join(caseHome, "captured.plist")
		fakeCtl := filepath.Join(caseHome, "fake-launchctl.sh")
		script := `#!/bin/sh
echo "$*" >> "` + logFile + `"
if [ "$1" = "bootstrap" ]; then
  plist="$3"
  cp "$plist" "` + capturedPlist + `"
  prog_args=$(awk '/<key>ProgramArguments<\/key>/{f=1; next} f && /<\/array>/{exit} f && /<string>/{sub(/.*<string>/, ""); sub(/<\/string>.*/, ""); print}' "$plist")
  set --
  OLD_IFS="$IFS"
  IFS='
'
  for a in $prog_args; do
    set -- "$@" "$a"
  done
  IFS="$OLD_IFS"
  if [ $# -gt 0 ]; then
    "$@" >/dev/null 2>&1 &
  fi
fi
exit 0
`
		if err := os.WriteFile(fakeCtl, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		missingBackup := filepath.Join(caseHome, "not-mounted", "backups")
		extra := []string{
			"KS_MANAGED_BY_DAEMON=1",
			"KS_LAUNCHCTL=" + fakeCtl,
			"KS_BACKUP_DIR=" + missingBackup,
		}
		if launcherPath != "" {
			extra = append(extra, "KS_LAUNCHER="+launcherPath)
		}
		out, code := runScript(t, deployEnv(t, caseHome, extra...), "deploy.sh")
		if code != 1 {
			t.Fatalf("子任务因备份目录不可用失败时，父进程应透传退出码 1（实际 %d）：%s", code, out)
		}
		if !strings.Contains(out, "转交独立 launchd 一次性任务") || !strings.Contains(out, "备份目录不可用") {
			t.Fatalf("应包含转交日志与子任务输出：%s", out)
		}
		ctlRaw, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatal(err)
		}
		ctlLog := string(ctlRaw)
		if !strings.Contains(ctlLog, "bootstrap gui/0 ") || !strings.Contains(ctlLog, "ai.nekro.kitestring.deploy.") {
			t.Fatalf("应通过 launchctl bootstrap 启动独立一次性任务：%s", ctlLog)
		}
		if !strings.Contains(ctlLog, "bootout gui/0/ai.nekro.kitestring.deploy.") {
			t.Fatalf("独立任务结束后应自我 bootout 清理：%s", ctlLog)
		}
		lastLog, err := os.ReadFile(filepath.Join(caseHome, "logs", "deploy-last.log"))
		if err != nil || !strings.Contains(string(lastLog), "备份目录不可用") {
			t.Fatalf("应写出 deploy-last.log 供重启后查验（err=%v）：%s", err, string(lastLog))
		}
		plistRaw, err := os.ReadFile(capturedPlist)
		if err != nil {
			t.Fatal(err)
		}
		args := extractProgramArgs(string(plistRaw))
		if expectLauncher {
			if len(args) != 2 || args[0] != launcherPath || !strings.HasSuffix(args[1], ".sh") {
				t.Fatalf("KS_LAUNCHER 可执行时 ProgramArguments 应为 [launcher wrapper]，实际 %v\nplist:\n%s", args, string(plistRaw))
			}
			if !strings.Contains(out, "经启动器 "+launcherPath) {
				t.Fatalf("日志应提示经启动器转交：%s", out)
			}
		} else {
			if len(args) != 1 || !strings.HasSuffix(args[0], ".sh") {
				t.Fatalf("KS_LAUNCHER 不可用时 ProgramArguments 应回退为 [wrapper]，实际 %v\nplist:\n%s", args, string(plistRaw))
			}
		}
	}

	t.Run("KS_LAUNCHER存在且可执行时经启动器拉起wrapper", func(t *testing.T) {
		runCase(t, realLauncher, true)
	})
	t.Run("KS_LAUNCHER不存在时回退直接执行wrapper", func(t *testing.T) {
		runCase(t, filepath.Join(t.TempDir(), "missing-ks-launcher"), false)
	})
	t.Run("KS_LAUNCHER不可执行时回退直接执行wrapper", func(t *testing.T) {
		nonExec := filepath.Join(t.TempDir(), "ks-launcher")
		if err := os.WriteFile(nonExec, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runCase(t, nonExec, false)
	})
}

// buildFakeRelease 造一个内存假发布源，供 install.sh 完整走通版本查询、下载、校验、安装与 PATH 配置。
func buildFakeRelease(t *testing.T, tag, reported string) http.Handler {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	ksScript := []byte("#!/bin/sh\necho \"ks " + reported + " (fake)\"\n")
	if err := tw.WriteHeader(&tar.Header{Name: "ks", Mode: 0o755, Size: int64(len(ksScript))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(ksScript); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	tarBytes := buf.Bytes()
	sum := sha256.Sum256(tarBytes)
	sumHex := hex.EncodeToString(sum[:])

	v := strings.TrimPrefix(tag, "v")
	var sums strings.Builder
	archives := map[string][]byte{}
	for _, osName := range []string{"darwin", "linux"} {
		for _, arch := range []string{"arm64", "amd64"} {
			name := fmt.Sprintf("kitestring-%s-%s-%s.tar.gz", v, osName, arch)
			archives[name] = tarBytes
			fmt.Fprintf(&sums, "%s  %s\n", sumHex, name)
		}
	}

	// Unix 上用同一合成脚本模拟 ks.exe，只验证 PowerShell 脚本逻辑。
	var win bytes.Buffer
	zw := zip.NewWriter(&win)
	header := &zip.FileHeader{Name: "ks.exe"}
	header.SetMode(0o755)
	entry, err := zw.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(ksScript); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	name := "kitestring-" + v + "-windows-amd64.zip"
	archives[name] = win.Bytes()
	fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(win.Bytes()), name)

	mux := http.NewServeMux()
	mux.HandleFunc("/NekroAI/kitestring/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/NekroAI/kitestring/releases/tag/"+tag, http.StatusFound)
	})
	mux.HandleFunc("/NekroAI/kitestring/releases/tag/"+tag, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/NekroAI/kitestring/releases/download/"+tag+"/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/NekroAI/kitestring/releases/download/"+tag+"/")
		if name == "SHA256SUMS.txt" {
			_, _ = w.Write([]byte(sums.String()))
			return
		}
		if data, ok := archives[name]; ok {
			_, _ = w.Write(data)
			return
		}
		http.NotFound(w, r)
	})
	return mux
}

func runInstallSh(t *testing.T, extraEnv ...string) (string, int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("install.sh 只在 macOS / Linux 上跑")
	}
	cmd := exec.Command("sh", "install.sh")
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "TMPDIR=" + t.TempDir()}, extraEnv...)
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func makeFakeUnameDir(t *testing.T, sysname string) string {
	t.Helper()
	dir := t.TempDir()
	realUname, err := exec.LookPath("uname")
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"-s\" ]; then echo %s; else exec %s \"$@\"; fi\n", sysname, realUname)
	if err := os.WriteFile(filepath.Join(dir, "uname"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// R-551：install.sh 自动把安装目录写入对应 shell 配置文件，去重、支持自定义目录、KS_NO_MODIFY_PATH=1 跳过。
func TestInstallShModifyPath(t *testing.T) {
	srv := httptest.NewServer(buildFakeRelease(t, "v0.9.9", "0.9.9"))
	defer srv.Close()
	baseEnv := func(home, shell string, extra ...string) []string {
		env := []string{
			"HOME=" + home,
			"SHELL=" + shell,
			"KS_RELEASE_BASE=" + srv.URL,
			"KS_INSTALL_DIR=",
			"KS_VERSION=",
			"KS_NO_MODIFY_PATH=",
		}
		return append(env, extra...)
	}

	t.Run("zsh写入~/.zshrc且重复运行不重复写", func(t *testing.T) {
		home := t.TempDir()
		rc := filepath.Join(home, ".zshrc")
		// 预先写一行没有末尾换行的内容，验证追加时不会拼坏原行
		if err := os.WriteFile(rc, []byte("# existing"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, code := runInstallSh(t, baseEnv(home, "/bin/zsh")...)
		if code != 0 {
			t.Fatalf("install.sh 失败（%d）：%s", code, out)
		}
		if !strings.Contains(out, rc) {
			t.Fatalf("输出应写明写入了哪个文件（%s）：%s", rc, out)
		}
		wantLine := `export PATH="$HOME/.local/bin:$PATH"`
		got, err := os.ReadFile(rc)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "# existing\n"+wantLine+"\n" {
			t.Fatalf("~/.zshrc 内容不符：%q", string(got))
		}
		// 再次运行（PATH 里仍无新目录）：不重复写
		out2, code2 := runInstallSh(t, baseEnv(home, "/bin/zsh")...)
		if code2 != 0 {
			t.Fatalf("重复运行失败（%d）：%s", code2, out2)
		}
		got2, _ := os.ReadFile(rc)
		if strings.Count(string(got2), wantLine) != 1 {
			t.Fatalf("重复运行写出了多行：%q", string(got2))
		}
	})

	t.Run("bash在macOS写~/.bash_profile，Linux写~/.bashrc", func(t *testing.T) {
		for _, tc := range []struct {
			sysname string
			rcName  string
		}{
			{"Darwin", ".bash_profile"},
			{"Linux", ".bashrc"},
		} {
			home := t.TempDir()
			fakeBin := makeFakeUnameDir(t, tc.sysname)
			out, code := runInstallSh(t, baseEnv(home, "/bin/bash", "PATH="+fakeBin+":"+os.Getenv("PATH"))...)
			if code != 0 {
				t.Fatalf("%s 失败（%d）：%s", tc.sysname, code, out)
			}
			rc := filepath.Join(home, tc.rcName)
			got, err := os.ReadFile(rc)
			if err != nil {
				t.Fatalf("%s 未写入 %s：%v（输出：%s）", tc.sysname, rc, err, out)
			}
			if !strings.Contains(string(got), `export PATH="$HOME/.local/bin:$PATH"`) {
				t.Fatalf("%s 内容不符：%q", rc, string(got))
			}
		}
	})

	t.Run("fish写~/.config/fish/config.fish且支持自定义KS_INSTALL_DIR", func(t *testing.T) {
		home := t.TempDir()
		customDir := filepath.Join(t.TempDir(), "custom-bin")
		out, code := runInstallSh(t, baseEnv(home, "/opt/homebrew/bin/fish", "KS_INSTALL_DIR="+customDir)...)
		if code != 0 {
			t.Fatalf("fish 失败（%d）：%s", code, out)
		}
		rc := filepath.Join(home, ".config", "fish", "config.fish")
		wantLine := fmt.Sprintf(`set -gx PATH "%s" $PATH`, customDir)
		got, err := os.ReadFile(rc)
		if err != nil {
			t.Fatalf("未创建 %s：%v", rc, err)
		}
		if strings.TrimSpace(string(got)) != wantLine {
			t.Fatalf("fish 配置不符：got %q, want %q", string(got), wantLine)
		}
		if !strings.Contains(out, rc) {
			t.Fatalf("输出应包含 %s：%s", rc, out)
		}
	})

	t.Run("其他shell写~/.profile，自定义KS_INSTALL_DIR写该目录", func(t *testing.T) {
		home := t.TempDir()
		customDir := filepath.Join(t.TempDir(), "ks-bin")
		out, code := runInstallSh(t, baseEnv(home, "/bin/dash", "KS_INSTALL_DIR="+customDir)...)
		if code != 0 {
			t.Fatalf("dash 失败（%d）：%s", code, out)
		}
		rc := filepath.Join(home, ".profile")
		wantLine := fmt.Sprintf(`export PATH="%s:$PATH"`, customDir)
		got, err := os.ReadFile(rc)
		if err != nil {
			t.Fatalf("未写入 %s：%v", rc, err)
		}
		if strings.TrimSpace(string(got)) != wantLine {
			t.Fatalf("~/.profile 内容不符：got %q, want %q", string(got), wantLine)
		}
	})

	t.Run("KS_NO_MODIFY_PATH=1不改配置文件", func(t *testing.T) {
		home := t.TempDir()
		out, code := runInstallSh(t, baseEnv(home, "/bin/zsh", "KS_NO_MODIFY_PATH=1")...)
		if code != 0 {
			t.Fatalf("KS_NO_MODIFY_PATH=1 失败（%d）：%s", code, out)
		}
		if _, err := os.Stat(filepath.Join(home, ".zshrc")); err == nil {
			t.Fatalf("KS_NO_MODIFY_PATH=1 不应创建 ~/.zshrc（输出：%s）", out)
		}
		if !strings.Contains(out, "KS_NO_MODIFY_PATH") {
			t.Fatalf("输出应提示已跳过修改 PATH：%s", out)
		}
	})

	t.Run("安装目录已在PATH时不改配置文件", func(t *testing.T) {
		home := t.TempDir()
		binDir := filepath.Join(home, ".local", "bin")
		out, code := runInstallSh(t, baseEnv(home, "/bin/zsh", "PATH="+binDir+":"+os.Getenv("PATH"))...)
		if code != 0 {
			t.Fatalf("已在 PATH 场景失败（%d）：%s", code, out)
		}
		if _, err := os.Stat(filepath.Join(home, ".zshrc")); err == nil {
			t.Fatalf("目录已在 PATH 时不应创建 ~/.zshrc（输出：%s）", out)
		}
	})
}

// find-identity 在目标证书之后还会继续输出。让尾部超过管道容量，
// 避免靠 sleep 或调度时机触发 grep -q 提前退出造成的 SIGPIPE。
func TestSigningIdentityConsumesFullOutput(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("只用于 macOS")
	}
	home := t.TempDir()
	mock := filepath.Join(home, "security")
	const script = `#!/bin/bash
case "$1" in
  find-identity)
    echo '  1) ABCD "Kitestring Local Signing"'
    printf '%262144s\n' '1 valid identities found' || exit 1
    exit "$MOCK_IDENTITY_EXIT" ;;
  find-generic-password) exit 0 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(mock, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codesign-init.sh", "deploy.sh"} {
		t.Run(name, func(t *testing.T) {
			for _, rc := range []string{"0", "1"} {
				env := deployEnv(t, home, "KS_SECURITY="+mock, "MOCK_IDENTITY_EXIT="+rc)
				out, code := runScript(t, env, name, "--dry-run")
				if (code == 0) != (rc == "0") {
					t.Errorf("find-identity 返回 %s，脚本退出码 %d：%s", rc, code, out)
				}
			}
		})
	}
}

// runInstallPS 在 Unix 用合成 zip 运行到安装完成，截掉修改用户 PATH 的尾段。
func runInstallPS(t *testing.T, env ...string) (string, int) {
	t.Helper()
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("未安装 pwsh")
	}
	src, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	body, _, ok := strings.Cut(string(src), "  # 加入用户的 PATH")
	if !ok || strings.Contains(body, "SetEnvironmentVariable") {
		t.Fatal("无法隔离用户 PATH")
	}
	file := filepath.Join(t.TempDir(), "install.ps1")
	if err := os.WriteFile(file, []byte(body+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-File", file)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "PROCESSOR_ARCHITECTURE=AMD64", "TMPDIR=" + t.TempDir(),
		"POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off"}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestInstallMajorBoundary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("模拟包使用 sh 脚本")
	}
	for _, tc := range []struct {
		name, latest, pin, reported, want string
	}{
		{"latest-v1", "v1.0.0", "", "1.0.0", "单独安装"},
		{"explicit-v1", "v0.9.9", "v1.0.0", "1.0.0", "单独安装"},
		{"prerelease", "v0.9.9-rc.1", "", "0.9.9-rc.1", "正式版"},
		{"pin-prerelease", "v0.9.9", "v0.9.9-rc.1", "0.9.9", "正式版"},
		{"bad-redirect", "v1.0.0/v0.9.9", "", "0.9.9", "单独安装"},
		{"bad-pin", "v0.9.9", "v0.9.9/../v1.0.0", "0.9.9", "正式版"},
		{"wrong-binary", "v0.9.9", "", "1.0.0", "版本不符"},
		{"pinned-v0", "v1.0.0", "v0.9.9", "0.9.9", ""},
		{"latest-v0", "v0.9.9", "", "0.9.9", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tag := tc.latest
			if tc.pin != "" && tc.want == "" {
				tag = tc.pin
			}
			release := buildFakeRelease(t, tag, tc.reported)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/NekroAI/kitestring/releases/latest" {
					if tc.pin != "" || r.Method != http.MethodHead {
						t.Errorf("意外查询 latest")
					}
					http.Redirect(w, r, "/NekroAI/kitestring/releases/tag/"+tc.latest, http.StatusFound)
					return
				}
				if tc.want != "" && tc.want != "版本不符" {
					t.Errorf("拒绝选版前访问了 %s", r.URL.Path)
				}
				release.ServeHTTP(w, r)
			}))
			defer srv.Close()
			for _, script := range []struct {
				name, bin string
				run       func(*testing.T, ...string) (string, int)
			}{{"sh", "ks", runInstallSh}, {"ps1", "ks.exe", runInstallPS}} {
				t.Run(script.name, func(t *testing.T) {
					home := t.TempDir()
					exe := filepath.Join(home, script.bin)
					if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
						t.Fatal(err)
					}
					out, code := script.run(t, "HOME="+home, "KS_RELEASE_BASE="+srv.URL, "KS_INSTALL_DIR="+home, "KS_VERSION="+tc.pin, "KS_NO_MODIFY_PATH=1")
					b, err := os.ReadFile(exe)
					if tc.want == "" {
						if err != nil || code != 0 || !strings.Contains(string(b), "ks 0.9.9 ") {
							t.Fatalf("未安装指定 0.x，退出码 %d，输出 %s", code, out)
						}
					} else if err != nil || string(b) != "old" || code == 0 || !strings.Contains(out, tc.want) {
						t.Fatalf("应拒绝并保留旧文件，退出码 %d，输出 %s", code, out)
					}
				})
			}
		})
	}
}
