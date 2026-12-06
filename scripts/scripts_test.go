// Package scripts 只放脚本的测试（R-354）：deploy.sh 的备份目录、migrate-storage.sh 的拷贝与核对。
package scripts

import (
	"archive/tar"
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
// security / codesign 换成假脚本（R-641）：假 security 报告钥匙串里有默认证书，不读写真钥匙串
func deployEnv(t *testing.T, home string, extra ...string) []string {
	bin := filepath.Join(home, "bin", "ks")
	daemonPlist := filepath.Join(home, "ai.nekro.kitestring.daemon.plist")
	security, codesign := fakeSigningTools(t, "Kitestring Local Signing")
	return append([]string{"KS_HOME=" + home, "KS_BIN=" + bin, "KS_HUB_URL=http://127.0.0.1:1", "LAUNCHD_PREFIX=gui/0", "KS_LAUNCHCTL=true", "KS_BACKUP_DIR=", "KS_DAEMON_PLIST=" + daemonPlist,
		"KS_SECURITY=" + security, "KS_CODESIGN=" + codesign, "KS_CODESIGN_IDENTITY="}, extra...)
}

// fakeSigningTools 造假的 security（find-identity 列出 identities 里的证书名，find-certificate 一律找不到）
// 和假的 codesign（什么都不做、成功退出），返回两者路径
func fakeSigningTools(t *testing.T, identities ...string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	var list strings.Builder
	for i, id := range identities {
		fmt.Fprintf(&list, "echo '  %d) 0123456789ABCDEF \"%s\"'\n", i+1, id)
	}
	security := filepath.Join(dir, "security")
	sec := "#!/bin/sh\ncase \"$1\" in\nfind-identity)\n" + list.String() + "echo '     " + fmt.Sprint(len(identities)) + " identities found'; exit 0 ;;\n*) exit 44 ;;\nesac\n"
	if err := os.WriteFile(security, []byte(sec), 0o755); err != nil {
		t.Fatal(err)
	}
	codesign := filepath.Join(dir, "codesign")
	if err := os.WriteFile(codesign, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return security, codesign
}

// R-641：macOS 上 dry-run 在构建之后、替换之前列出用固定证书签名和核对两步；
// 证书不在钥匙串里时在构建之前非零退出、提示运行初始化脚本，不动程序
func TestDeployCodesign(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("只在 macOS 上签名")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin", "ks")
	out, code := runScript(t, deployEnv(t, home), "deploy.sh", "--dry-run")
	build := strings.Index(out, "build\n")
	sign := strings.Index(out, "/codesign --force --timestamp=none -s Kitestring Local Signing --identifier ai.nekro.kitestring ")
	verify := strings.Index(out, " --verify --strict ")
	replace := strings.Index(out, "rm "+bin+" && cp")
	if code != 0 || !strings.Contains(out, "签名证书：Kitestring Local Signing") {
		t.Fatalf("证书在时 dry-run 应通过并说明用哪张证书（退出码 %d）：%s", code, out)
	}
	if build < 0 || sign < build || verify < sign || replace < verify {
		t.Fatalf("应在构建之后、替换之前签名并核对（构建 %d 签名 %d 核对 %d 替换 %d）：%s", build, sign, verify, replace, out)
	}

	// KS_CODESIGN_IDENTITY 换个名字：用它查、用它签
	out, code = runScript(t, deployEnv(t, home, "KS_CODESIGN_IDENTITY=Kitestring Local Signing"), "deploy.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "-s Kitestring Local Signing --identifier") {
		t.Fatalf("显式证书名（退出码 %d）：%s", code, out)
	}

	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, env := range map[string][]string{
		"证书名对不上": deployEnv(t, home, "KS_CODESIGN_IDENTITY=Kitestring Missing Cert"),
		"钥匙串是空的": deployEnv(t, home, "KS_SECURITY="+func() string { s, _ := fakeSigningTools(t); return s }()),
	} {
		out, code = runScript(t, env, "deploy.sh", "--dry-run")
		if code == 0 || !strings.Contains(out, "钥匙串里没有签名证书") || !strings.Contains(out, "scripts/codesign-init.sh") || !strings.Contains(out, "不会退回临时签名") {
			t.Fatalf("%s：应非零退出并提示运行初始化脚本（退出码 %d）：%s", name, code, out)
		}
		if strings.Contains(out, "目标提交") || strings.Contains(out, "--identifier") {
			t.Fatalf("%s：证书缺失应在构建之前停下：%s", name, out)
		}
		if b, _ := os.ReadFile(bin); string(b) != "old" {
			t.Fatalf("%s：程序被动了", name)
		}
	}

	// 签名在替换之前：签名失败走 fail()，此时尚未替换线上程序；签名命令后接提示、不退回临时签名
	src, err := os.ReadFile("deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if strings.Index(s, `--identifier "$CODESIGN_ID" "$BUILD/bin/ks" || { codesign_hint; false; }`) < 0 ||
		strings.Index(s, `--identifier "$CODESIGN_ID"`) > strings.Index(s, `cp "$BUILD/bin/ks" "$KS_BIN"`) {
		t.Fatal("签名失败应提示并失败退出，且签名在替换之前")
	}
}

// R-641：初始化脚本已有证书时直接复用、退出 0；有证书没私钥时非零退出；没有时 dry-run 列出步骤、不写钥匙串
func TestCodesignInit(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("只用于 macOS")
	}
	has, codesign := fakeSigningTools(t, "Kitestring Local Signing")
	empty, _ := fakeSigningTools(t)
	env := func(security string, extra ...string) []string {
		return append([]string{"KS_SECURITY=" + security, "KS_CODESIGN=" + codesign, "KS_CODESIGN_IDENTITY=", "KS_KEYCHAIN=/nonexistent/test.keychain-db"}, extra...)
	}
	out, code := runScript(t, env(has), "codesign-init.sh")
	if code != 0 || !strings.Contains(out, "直接复用") {
		t.Fatalf("已有证书应复用并退出 0（%d）：%s", code, out)
	}
	out, code = runScript(t, env(empty), "codesign-init.sh", "--dry-run")
	if code != 0 || !strings.Contains(out, "[dry-run]") || !strings.Contains(out, "-T /usr/bin/codesign") || !strings.Contains(out, "CN=Kitestring Local Signing") {
		t.Fatalf("没有证书时 dry-run 应列出步骤（%d）：%s", code, out)
	}
	// 有证书没私钥：find-certificate 找得到、find-identity 找不到
	dir := t.TempDir()
	orphan := filepath.Join(dir, "security")
	if err := os.WriteFile(orphan, []byte("#!/bin/sh\ncase \"$1\" in\nfind-identity) echo '     0 identities found' ;;\nfind-certificate) exit 0 ;;\n*) exit 44 ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, code = runScript(t, env(orphan), "codesign-init.sh")
	if code == 0 || !strings.Contains(out, "没有对应的私钥") {
		t.Fatalf("有证书没私钥应非零退出（%d）：%s", code, out)
	}
	// 私钥和密码不打印：脚本里不 echo / printf 这两个变量
	src, err := os.ReadFile("codesign-init.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(src), "\n") {
		if (strings.Contains(line, "echo") || strings.Contains(line, "printf") || strings.Contains(line, "log ")) &&
			(strings.Contains(line, "P12_PASS") || strings.Contains(line, "key.pem")) {
			t.Fatalf("不该打印密码或私钥：%s", line)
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

// buildFakeRelease 造一个内存假发布源，供 install.sh 完整走通版本查询、下载、校验、安装与 PATH 配置。
func buildFakeRelease(t *testing.T, tag string) *httptest.Server {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	ksScript := []byte("#!/bin/sh\necho \"ks " + tag + "\"\n")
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
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func runInstallSh(t *testing.T, extraEnv ...string) (string, int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("install.sh 只在 macOS / Linux 上跑")
	}
	cmd := exec.Command("sh", "install.sh")
	cmd.Env = append(os.Environ(), extraEnv...)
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
	srv := buildFakeRelease(t, "v0.9.9")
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
