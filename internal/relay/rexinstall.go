package relay

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// Rex 一键安装：固定走官方稳定版发布清单（同 install.sh 的 --tarball-file 说明里给的地址），
// 按清单里的 sha256 与大小校验 zip 包，只解出白名单里的文件，装到当前用户目录，不经 shell、不需要管理员。
// 客户端不能指定下载源、命令、参数或路径。

const (
	rexManifestURL   = "https://blob.superlogical.com/api/releases/rex/stable"
	rexDocURL        = "https://www.superlogical.com/rex/docs/installation"
	rexMaxArchive    = 256 << 20
	rexMaxManifest   = 1 << 20
	rexDownloadLimit = 10 * time.Minute
)

// rexAllowedHosts：清单与下载地址只接受官方域名的 https。
var rexAllowedHosts = []string{"blob.superlogical.com"}

// rexArchiveFiles 是 zip 包里允许解出的文件。
var rexArchiveFiles = map[string]bool{"rex": true, "rex.exe": true, "OpenConsole.exe": true, "LICENSE-OpenConsole.txt": true}

// RexInstaller 执行安装；字段可在单测里替换。
type RexInstaller struct {
	HTTP        *http.Client
	ManifestURL string // 仅单测改
	AllowHosts  []string
	InstallDir  string
	GOOS        string
	GOARCH      string
	Musl        *bool
	// RunRex 运行装好的 rex（读版本、启动服务）；单测替换。
	RunRex   func(ctx context.Context, bin string, args ...string) ([]byte, string, error)
	Progress func(phase, msg string)
	Logf     func(format string, args ...any)
}

type rexManifest struct {
	Channel   string        `json:"channel"`
	Version   string        `json:"version"`
	Artifacts []rexArtifact `json:"artifacts"`
}

type rexArtifact struct {
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	Filename    string `json:"filename"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	DownloadURL string `json:"downloadUrl"`
}

func (r *RexInstaller) progress(phase, msg string) {
	if r.Progress != nil {
		r.Progress(phase, msg)
	}
}

func (r *RexInstaller) goos() string {
	if r.GOOS != "" {
		return r.GOOS
	}
	return runtime.GOOS
}

func (r *RexInstaller) goarch() string {
	if r.GOARCH != "" {
		return r.GOARCH
	}
	return runtime.GOARCH
}

func (r *RexInstaller) isMusl() bool {
	if r.Musl != nil {
		return *r.Musl
	}
	if r.goos() != "linux" {
		return false
	}
	m, _ := filepath.Glob("/lib/ld-musl-*")
	return len(m) > 0
}

func (r *RexInstaller) client() *http.Client {
	c := http.Client{Timeout: rexDownloadLimit}
	if r.HTTP != nil {
		c = *r.HTTP
	}
	check := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("Rex 下载重定向次数过多")
		}
		if err := r.checkURL(req.URL.String()); err != nil {
			return err
		}
		if check != nil {
			return check(req, via)
		}
		return nil
	}
	return &c
}

func (r *RexInstaller) checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("地址不对：%w", err)
	}
	hosts := r.AllowHosts
	if hosts == nil {
		hosts = rexAllowedHosts
	}
	if u.Scheme != "https" {
		return fmt.Errorf("只接受 https 地址")
	}
	for _, h := range hosts {
		if strings.EqualFold(u.Hostname(), h) {
			return nil
		}
	}
	return fmt.Errorf("下载地址不是 Rex 官方域名：%s", u.Hostname())
}

func (r *RexInstaller) fetchManifest(ctx context.Context) (rexManifest, error) {
	mu := r.ManifestURL
	if mu == "" {
		mu = rexManifestURL
	}
	if err := r.checkURL(mu); err != nil {
		return rexManifest{}, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, mu, nil)
	resp, err := r.client().Do(req)
	if err != nil {
		return rexManifest{}, fmt.Errorf("读取 Rex 发布信息失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return rexManifest{}, fmt.Errorf("读取 Rex 发布信息失败：HTTP %d", resp.StatusCode)
	}
	var m rexManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, rexMaxManifest)).Decode(&m); err != nil {
		return rexManifest{}, fmt.Errorf("Rex 发布信息读不懂：%w", err)
	}
	if m.Channel != "stable" {
		return rexManifest{}, errors.New("Rex 发布渠道与请求不符")
	}
	if m.Version == "" || len(m.Artifacts) == 0 {
		return rexManifest{}, errors.New("Rex 发布信息里没有可下载的版本")
	}
	return m, nil
}

// pickArtifact 选与本机系统、架构匹配的 zip 包（Linux 上按 glibc / musl 区分）。
func (r *RexInstaller) pickArtifact(m rexManifest) (rexArtifact, error) {
	goos, arch, musl := r.goos(), r.goarch(), r.isMusl()
	for _, a := range m.Artifacts {
		if a.OS != goos || a.Arch != arch || !strings.HasSuffix(a.Filename, ".zip") {
			continue
		}
		if goos == "linux" && strings.Contains(a.Filename, "-musl") != musl {
			continue
		}
		if len(a.SHA256) != 64 || a.Size <= 0 || a.Size > rexMaxArchive {
			return rexArtifact{}, fmt.Errorf("发布信息里 %s 缺少可用的校验值", a.Filename)
		}
		if err := r.checkURL(a.DownloadURL); err != nil {
			return rexArtifact{}, err
		}
		return a, nil
	}
	return rexArtifact{}, fmt.Errorf("Rex 没有提供 %s/%s 的安装包", goos, arch)
}

func (r *RexInstaller) download(ctx context.Context, a rexArtifact, dst string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.DownloadURL, nil)
	resp, err := r.client().Do(req)
	if err != nil {
		return fmt.Errorf("下载 Rex 失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 Rex 失败：HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, a.Size+1))
	cerr := f.Close()
	if err != nil {
		return fmt.Errorf("下载 Rex 中断：%w", err)
	}
	if cerr != nil {
		return cerr
	}
	r.progress(protocol.RexPhaseVerifying, "校验安装包")
	if n != a.Size {
		return fmt.Errorf("安装包大小不对（%d / %d），可能下载不完整", n, a.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, a.SHA256) {
		return errors.New("安装包校验值不一致，已放弃安装")
	}
	return nil
}

// extract 只解出白名单里的普通文件到 dir，拒绝目录穿越、链接与超大文件。
func extractRexZip(zipPath, dir string) ([]string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, fmt.Errorf("打不开安装包：%w", err)
	}
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		name := f.Name
		if strings.ContainsAny(name, `/\`) || name == ".." || name == "." || !rexArchiveFiles[name] {
			return nil, fmt.Errorf("安装包里有不认识的文件 %q，已放弃安装", name)
		}
		if !f.Mode().IsRegular() {
			return nil, fmt.Errorf("安装包里的 %q 不是普通文件", name)
		}
		if f.UncompressedSize64 > rexMaxArchive {
			return nil, fmt.Errorf("安装包里的 %q 过大", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		mode := os.FileMode(0o644)
		if name == "rex" || strings.HasSuffix(name, ".exe") {
			mode = 0o755
		}
		dst := filepath.Join(dir, name)
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			rc.Close()
			return nil, err
		}
		_, cerr := io.Copy(out, io.LimitReader(rc, rexMaxArchive))
		rc.Close()
		if err := out.Close(); err != nil || cerr != nil {
			return nil, fmt.Errorf("解出 %s 失败", name)
		}
		names = append(names, name)
	}
	return names, nil
}

func (r *RexInstaller) runRex(ctx context.Context, bin string, args ...string) ([]byte, string, error) {
	if r.RunRex != nil {
		return r.RunRex(ctx, bin, args...)
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Env = rexEnv(os.Environ(), "")
	buf := &limitedBuffer{max: 4096}
	cmd.Stderr = buf
	out, err := cmd.Output()
	return out, buf.String(), err
}

// Install 下载、校验并安装 Rex 到当前用户目录，返回装好的 rex 路径与版本。已存在的同名文件先备份，失败时还原。
func (r *RexInstaller) Install(ctx context.Context) (string, string, error) {
	r.progress(protocol.RexPhaseDownloading, "读取 Rex 稳定版发布信息")
	m, err := r.fetchManifest(ctx)
	if err != nil {
		return "", "", err
	}
	a, err := r.pickArtifact(m)
	if err != nil {
		return "", "", err
	}
	dir := r.InstallDir
	if dir == "" {
		dir = RexInstallDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", fmt.Errorf("创建安装目录失败：%w", err)
	}
	stage, err := os.MkdirTemp(dir, ".rex-install-")
	if err != nil {
		return "", "", fmt.Errorf("创建临时目录失败：%w", err)
	}
	defer os.RemoveAll(stage)
	r.progress(protocol.RexPhaseDownloading, "下载 Rex "+m.Version)
	zipPath := filepath.Join(stage, "rex.zip")
	if err := r.download(ctx, a, zipPath); err != nil {
		return "", "", err
	}
	r.progress(protocol.RexPhaseInstalling, "解出程序")
	unpacked := filepath.Join(stage, "out")
	if err := os.MkdirAll(unpacked, 0o755); err != nil {
		return "", "", err
	}
	names, err := extractRexZip(zipPath, unpacked)
	if err != nil {
		return "", "", err
	}
	exe := "rex"
	if r.goos() == "windows" {
		exe = "rex.exe"
	}
	if r.goos() == "windows" && (!slices.Contains(names, "OpenConsole.exe") || !slices.Contains(names, "LICENSE-OpenConsole.txt")) {
		return "", "", errors.New("Windows 安装包缺少控制台程序或许可文件")
	}
	staged := filepath.Join(unpacked, exe)
	if _, err := os.Stat(staged); err != nil {
		return "", "", errors.New("安装包里没有 rex 程序")
	}
	out, _, verr := r.runRex(ctx, staged, "version", "--json")
	var v struct {
		Version string `json:"rex_version"`
	}
	if verr != nil || json.Unmarshal(out, &v) != nil || v.Version == "" {
		return "", "", fmt.Errorf("新装的 rex 无法运行：%v", verr)
	}
	// 逐个替换：先把旧文件挪成 .old，全部就位后再删；中途失败按原样还原
	type moved struct{ dst, backup string }
	var done []moved
	rollback := func() {
		for i := len(done) - 1; i >= 0; i-- {
			_ = os.Remove(done[i].dst)
			if done[i].backup != "" {
				_ = os.Rename(done[i].backup, done[i].dst)
			}
		}
	}
	for _, n := range names {
		dst := filepath.Join(dir, n)
		backup := ""
		if _, err := os.Stat(dst); err == nil {
			backup = dst + ".old"
			_ = os.Remove(backup)
			if err := os.Rename(dst, backup); err != nil {
				rollback()
				return "", "", fmt.Errorf("替换 %s 失败（可能正在运行）：%w", n, err)
			}
		}
		if err := os.Rename(filepath.Join(unpacked, n), dst); err != nil {
			if backup != "" {
				_ = os.Rename(backup, dst)
			}
			rollback()
			return "", "", fmt.Errorf("放置 %s 失败：%w", n, err)
		}
		done = append(done, moved{dst, backup})
	}
	for _, d := range done {
		if d.backup != "" {
			_ = os.Remove(d.backup)
		}
	}
	return filepath.Join(dir, exe), v.Version, nil
}

// HasSystemd 判断 Linux 上是否有可用的 systemd（官方 --user 安装在有 systemd 时才设开机服务）。
func HasSystemd() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	st, err := os.Stat("/run/systemd/system")
	return err == nil && st.IsDir()
}

// StartRexServer 启动 Rex 服务；persist 时按平台设为自动运行（均为用户级，不需要管理员）：
// Linux 有 systemd 时 rex server install（与官方 --user 安装脚本一致）；Windows 用 rex server install --user（登录后启动）；
// 其他情况 rex server start。返回是否已设为自动运行与需要人工完成的提示。不覆盖已有服务，不结束已有会话。
func (r *RexInstaller) StartRexServer(ctx context.Context, bin string, persist bool) (persisted bool, note string, err error) {
	goos := r.goos()
	if persist {
		var args []string
		switch {
		case goos == "linux" && HasSystemd():
			args = []string{"server", "install"}
		case goos == "windows":
			args = []string{"server", "install", "--user"}
		}
		if args != nil {
			_, stderr, ierr := r.runRex(ctx, bin, args...)
			if ierr == nil {
				return true, "", nil
			}
			note = "没能设为自动运行：" + oneLineClip(stderr, 120)
		} else if goos == "darwin" {
			note = "单独安装的 rex 在 macOS 上不能设为开机运行；需要常驻时请安装 Rex App"
		} else {
			note = "这台设备没有 systemd，服务会一直运行到关机，重启后需要再启动一次"
		}
	}
	_, stderr, serr := r.runRex(ctx, bin, "server", "start")
	if serr != nil {
		return false, note, fmt.Errorf("启动 Rex 服务失败：%s", oneLineClip(stderr+" "+serr.Error(), 160))
	}
	return false, note, nil
}

// RexManualSteps 返回本平台不能自动完成时可复制的官方命令与说明页。
func RexManualSteps(goos string, action string) ([]string, string) {
	switch goos {
	case "linux":
		if action == protocol.RexActionStartServer {
			return []string{"rex server install", "rex server start"}, "https://www.superlogical.com/rex/docs/linux/installation"
		}
		return []string{"curl -fsSLo rex-install.sh https://pkgs.superlogical.com/rex/install.sh", "less rex-install.sh", "sh rex-install.sh --user"}, "https://www.superlogical.com/rex/docs/linux/installation"
	case "windows":
		if action == protocol.RexActionStartServer {
			return []string{"rex server install --user", "rex server start"}, "https://www.superlogical.com/rex/docs/windows/running"
		}
		return []string{"winget install --id Superlogical.RexServer --source rex", "rex server install --user"}, "https://www.superlogical.com/rex/docs/windows/installation"
	case "darwin":
		if action == protocol.RexActionStartServer {
			return []string{"rex server start"}, rexDocURL
		}
		return nil, rexDocURL
	}
	return nil, rexDocURL
}
