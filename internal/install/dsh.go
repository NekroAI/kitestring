package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	dshplugin "github.com/NekroAI/kitestring/dsh-plugin"
	"github.com/NekroAI/kitestring/internal/protocol"
)

const dshPluginPkgName = "kitestring-dsh"

// 测试注入钩子：默认按当前平台真实环境查找和执行。
var (
	dshGOOS    = runtime.GOOS
	dshCLIHook func(home, goos string) string
	dshRunHook func(bin string, args ...string) ([]byte, error)
)

func dshHomeDir(home string) string {
	if h := strings.TrimSpace(os.Getenv("DSH_HOME")); h != "" {
		return h
	}
	return filepath.Join(home, ".dsh")
}

func ksHomeForInstall(home string) string {
	if h := strings.TrimSpace(os.Getenv("KS_HOME")); h != "" {
		return h
	}
	if h := strings.TrimSpace(os.Getenv("KITESTRING_HOME")); h != "" {
		return h
	}
	return filepath.Join(home, ".kitestring")
}

// DSHPluginDir 返回纸鸢托管的 DSH 插件目录（$KS_HOME/dsh-plugin）。
func DSHPluginDir(home string) string {
	return filepath.Join(ksHomeForInstall(home), "dsh-plugin")
}

// findDSHCLI 跨平台查找 dsh 命令（先查 PATH，再查 DeepSeek Harness 桌面版内置 CLI 与常见位置）。
func findDSHCLI(home, goos string) string {
	if dshCLIHook != nil {
		return dshCLIHook(home, goos)
	}
	if p, err := exec.LookPath("dsh"); err == nil && p != "" {
		return p
	}
	if goos == "windows" {
		if p, err := exec.LookPath("dsh.cmd"); err == nil && p != "" {
			return p
		}
	}
	var candidates []string
	switch goos {
	case "windows":
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			candidates = append(candidates, filepath.Join(la, "Programs", "DeepSeek Harness", "resources", "runtime", "cli", "bin", "dsh.cmd"))
		}
		candidates = append(candidates, filepath.Join(home, "AppData", "Local", "Programs", "DeepSeek Harness", "resources", "runtime", "cli", "bin", "dsh.cmd"))
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			candidates = append(candidates, filepath.Join(pf, "DeepSeek Harness", "resources", "runtime", "cli", "bin", "dsh.cmd"))
		}
		if ad := os.Getenv("APPDATA"); ad != "" {
			candidates = append(candidates, filepath.Join(ad, "npm", "dsh.cmd"))
		}
	case "darwin":
		candidates = append(candidates,
			"/Applications/DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh",
			filepath.Join(home, "Applications", "DeepSeek Harness.app", "Contents", "Resources", "runtime", "cli", "bin", "dsh"),
			"/opt/homebrew/bin/dsh",
			"/usr/local/bin/dsh",
			filepath.Join(home, ".local", "bin", "dsh"),
		)
	default:
		candidates = append(candidates,
			"/opt/DeepSeek Harness/resources/runtime/cli/bin/dsh",
			"/usr/local/bin/dsh",
			"/usr/bin/dsh",
			filepath.Join(home, ".local", "bin", "dsh"),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

// detectDSHVersion 从 ~/.dsh/dsh-runtimes/*/runtime.json 快速读取桌面版版本号（不拉起 Electron 子进程）。
func detectDSHVersion(home string) string {
	pattern := filepath.Join(dshHomeDir(home), "dsh-runtimes", "*", "runtime.json")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return ""
	}
	sort.Strings(matches)
	for _, m := range matches {
		b, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		var meta struct {
			DesktopVersion string `json:"desktopVersion"`
			Version        string `json:"version"`
		}
		if json.Unmarshal(b, &meta) != nil {
			continue
		}
		if v := strings.TrimSpace(meta.DesktopVersion); v != "" {
			return v
		}
		if v := strings.TrimSpace(meta.Version); v != "" {
			return v
		}
	}
	return ""
}

// discoverDSHProfiles 扫描 ~/.dsh/profiles 下已初始化的配置目录，desktop / web 优先排序。
func discoverDSHProfiles(home string) []string {
	dir := filepath.Join(dshHomeDir(home), "profiles")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		pDir := filepath.Join(dir, e.Name())
		_, errPatch := os.Stat(filepath.Join(pDir, "cordis.patch.yml"))
		_, errPkg := os.Stat(filepath.Join(pDir, "package.json"))
		if errPatch == nil || errPkg == nil {
			out = append(out, e.Name())
		}
	}
	rank := func(name string) int {
		switch name {
		case "desktop":
			return 0
		case "web":
			return 1
		default:
			return 2
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}
		return out[i] < out[j]
	})
	return out
}

func dshPatchPath(home, profile string) string {
	return filepath.Join(dshHomeDir(home), "profiles", profile, "cordis.patch.yml")
}

func dshProfilePkgPath(home, profile string) string {
	return filepath.Join(dshHomeDir(home), "profiles", profile, "package.json")
}

var dshPatchNameRe = regexp.MustCompile(`(?m)^[ \t]*-?[ \t]*name:[ \t]*['"]?kitestring-dsh['"]?[ \t]*(?:#.*)?$`)

func dshPatchHasPlugin(content string) bool {
	return dshPatchNameRe.MatchString(content)
}

func dshProfileHasDep(home, profile string) bool {
	b, err := os.ReadFile(dshProfilePkgPath(home, profile))
	if err != nil {
		return false
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return false
	}
	_, ok := pkg.Dependencies[dshPluginPkgName]
	return ok
}

const dshPatchInsertEntry = "- insert:\n    - id: kitestring\n      name: kitestring-dsh\n      config:\n        standby: true\n"

// dshPatchAdd 幂等地把 kitestring-dsh 启用项追加到 cordis.patch.yml，同时安全清除新 profile 里的空数组 []。
func dshPatchAdd(content string) (string, bool) {
	if dshPatchHasPlugin(content) {
		return content, false
	}
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.TrimSpace(line) == "[]" {
			continue
		}
		kept = append(kept, line)
	}
	base := strings.Join(kept, "\n")
	if strings.TrimSpace(base) == "" {
		// 保留头部注释行（如有）
		var comments []string
		for _, line := range kept {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				comments = append(comments, line)
			}
		}
		if len(comments) > 0 {
			return strings.Join(comments, "\n") + "\n" + dshPatchInsertEntry, true
		}
		return dshPatchInsertEntry, true
	}
	if !strings.HasSuffix(base, "\n") {
		base += "\n"
	}
	return base + dshPatchInsertEntry, true
}

// dshPatchRemove 从 cordis.patch.yml 移除 kitestring-dsh 所属的 - insert 块，保留其他插件配置与注释。
func dshPatchRemove(content string) (string, bool) {
	if !dshPatchHasPlugin(content) {
		return content, false
	}
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	// 去掉末尾因结尾换行产生的空切片项，写回时统一补 \n
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var out []string
	removed := false
	for i := 0; i < len(lines); {
		line := lines[i]
		if strings.HasPrefix(line, "- ") {
			j := i + 1
			for j < len(lines) {
				next := lines[j]
				if strings.HasPrefix(next, "- ") {
					break
				}
				j++
			}
			block := strings.Join(lines[i:j], "\n")
			if dshPatchHasPlugin(block) {
				removed = true
				i = j
				continue
			}
			out = append(out, lines[i:j]...)
			i = j
			continue
		}
		out = append(out, line)
		i++
	}
	if !removed {
		return content, false
	}
	hasNonComment := false
	for _, line := range out {
		t := strings.TrimSpace(line)
		if t != "" && !strings.HasPrefix(t, "#") {
			hasNonComment = true
			break
		}
	}
	if !hasNonComment {
		// 保留注释并写回合法空数组 []
		var comments []string
		for _, line := range out {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				comments = append(comments, line)
			}
		}
		if len(comments) > 0 {
			return strings.Join(comments, "\n") + "\n[]\n", true
		}
		return "[]\n", true
	}
	return strings.Join(out, "\n") + "\n", true
}

// isSymlink 判断路径是否为符号链接。
func isSymlink(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

// SyncDSHPlugin 把内嵌在 ks 二进制里的 dsh-plugin 同步到 $KS_HOME/dsh-plugin（开发软链接不覆盖）。
// 返回 updated 表示是否实际写入了变化的文件。
func SyncDSHPlugin(home string, dryRun bool, out io.Writer) (string, bool, error) {
	dst := DSHPluginDir(home)
	if isSymlink(dst) {
		if out != nil {
			fmt.Fprintf(out, "  跳过更新 %s（当前为开发软链接）\n", dst)
		}
		return dst, false, nil
	}
	updated := false
	err := fs.WalkDir(dshplugin.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		target := filepath.Join(dst, filepath.FromSlash(p))
		if d.IsDir() {
			if !dryRun {
				return os.MkdirAll(target, 0o755)
			}
			return nil
		}
		want, err := fs.ReadFile(dshplugin.FS, p)
		if err != nil {
			return err
		}
		if cur, err := os.ReadFile(target); err == nil && bytes.Equal(cur, want) {
			return nil
		}
		updated = true
		if dryRun {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, want, 0o644)
	})
	if err != nil {
		return dst, false, err
	}
	if out != nil && dryRun {
		if updated {
			fmt.Fprintf(out, "  将释放内嵌 DSH 插件到 %s\n", dst)
		} else {
			fmt.Fprintf(out, "  DSH 插件已是最新：%s\n", dst)
		}
	}
	return dst, updated, nil
}

// RefreshDSHPluginIfInstalled 在 daemon 启动时调用：若本机已安装纸鸢托管的 DSH 插件副本，
// 自动用当前 ks 二进制的内嵌版本就地刷新（内容一致则不写盘，开发软链接不动）。
func RefreshDSHPluginIfInstalled() (bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false, err
	}
	dst := DSHPluginDir(home)
	if isSymlink(dst) {
		return false, nil
	}
	if _, err := os.Stat(filepath.Join(dst, "index.js")); err != nil {
		return false, nil
	}
	_, updated, err := SyncDSHPlugin(home, false, nil)
	return updated, err
}

func runDSH(bin string, args ...string) ([]byte, error) {
	if dshRunHook != nil {
		return dshRunHook(bin, args...)
	}
	return exec.Command(bin, args...).CombinedOutput()
}

// dshProfileStatus 描述单个 DSH profile 的接入状态。
type dshProfileStatus struct {
	Name      string
	DepLinked bool
	PatchOn   bool
}

// dshDirStatus 描述本机 DSH 的整体接入状态。
type dshDirStatus struct {
	CLIBin      string
	Version     string
	PluginDir   string
	PluginReady bool
	PluginLink  bool
	Profiles    []dshProfileStatus
}

func inspectDSH(home, goos string) dshDirStatus {
	st := dshDirStatus{
		CLIBin:    findDSHCLI(home, goos),
		Version:   detectDSHVersion(home),
		PluginDir: DSHPluginDir(home),
	}
	st.PluginLink = isSymlink(st.PluginDir)
	if _, err := os.Stat(filepath.Join(st.PluginDir, "index.js")); err == nil {
		st.PluginReady = true
	}
	for _, p := range discoverDSHProfiles(home) {
		ps := dshProfileStatus{
			Name:      p,
			DepLinked: dshProfileHasDep(home, p),
		}
		if b, err := os.ReadFile(dshPatchPath(home, p)); err == nil {
			ps.PatchOn = dshPatchHasPlugin(string(b))
		}
		st.Profiles = append(st.Profiles, ps)
	}
	return st
}

// ProbeDSH 纯文件系统只读探测本机 DSH 安装与插件接入状态，供 daemon 上报给 Hub 并在网页展示。
func ProbeDSH(now time.Time) protocol.DeviceToolInfo {
	home, _ := os.UserHomeDir()
	return probeDSHAt(home, runtime.GOOS, now)
}

func probeDSHAt(home, goos string, now time.Time) protocol.DeviceToolInfo {
	st := inspectDSH(home, goos)
	var profiles, connected []string
	for _, p := range st.Profiles {
		profiles = append(profiles, p.Name)
		if st.PluginReady && p.DepLinked && p.PatchOn {
			connected = append(connected, p.Name)
		}
	}
	installed := st.CLIBin != "" || len(profiles) > 0
	return protocol.DeviceToolInfo{
		Tool:                 protocol.ToolDSH,
		Installed:            installed,
		Version:              st.Version,
		MinVersionOK:         installed,
		AuthState:            protocol.AuthUnknown,
		AuthSource:           protocol.AuthSourceAuto,
		DSHProfiles:          profiles,
		DSHConnectedProfiles: connected,
		CheckedAt:            now.UTC(),
	}
}

func dshDetected(home string) bool {
	st := inspectDSH(home, dshGOOS)
	return st.CLIBin != "" || len(st.Profiles) > 0 || st.PluginReady
}

func dshInstall(o Options, home string, remove bool) error {
	st := inspectDSH(home, dshGOOS)

	// 未显式指定 dsh 且本机未安装 DSH 时，静默跳过（不干扰只用 Claude/Codex/agy 的用户）
	if !o.DSHExplicit {
		if remove {
			anyConnected := st.PluginReady
			for _, p := range st.Profiles {
				if p.DepLinked || p.PatchOn {
					anyConnected = true
					break
				}
			}
			if !anyConnected {
				return nil
			}
		} else {
			if st.CLIBin == "" || len(st.Profiles) == 0 {
				return nil
			}
		}
	}

	fmt.Fprintln(o.Out, "\n[DeepSeek Harness（DSH）]")

	// 决定目标 profile 列表
	var targets []string
	if len(o.DSHProfiles) > 0 {
		for _, p := range o.DSHProfiles {
			p = strings.TrimSpace(p)
			if p != "" && !slices.Contains(targets, p) {
				targets = append(targets, p)
			}
		}
	} else {
		for _, p := range st.Profiles {
			targets = append(targets, p.Name)
		}
	}

	if remove {
		var errs []error
		for _, p := range targets {
			patchPath := dshPatchPath(home, p)
			if b, err := os.ReadFile(patchPath); err == nil {
				if next, changed := dshPatchRemove(string(b)); changed {
					if err := backup(o, patchPath); err != nil {
						errs = append(errs, err)
						continue
					}
					if err := writeFile(o, patchPath, []byte(next), 0o644); err != nil {
						errs = append(errs, err)
						continue
					}
					if !o.DryRun {
						fmt.Fprintf(o.Out, "✓ 已从配置 %s 移除启用项：%s\n", p, patchPath)
					}
				}
			}
			if st.CLIBin != "" && dshProfileHasDep(home, p) {
				args := []string{"plugin", "--profile", p, "remove", dshPluginPkgName}
				if o.DryRun {
					fmt.Fprintf(o.Out, "  将执行：%s %s\n", st.CLIBin, strings.Join(args, " "))
				} else if out, err := runDSH(st.CLIBin, args...); err != nil {
					errs = append(errs, fmt.Errorf("移除 %s 插件包失败：%v（%s）", p, err, strings.TrimSpace(string(out))))
				} else {
					fmt.Fprintf(o.Out, "✓ 已从配置 %s 移除插件包：%s\n", p, dshPluginPkgName)
				}
			}
		}
		// 全部 profile 都移除了（且未指定单个 profile）时清理托管插件目录
		if len(o.DSHProfiles) == 0 && st.PluginReady && !st.PluginLink {
			if o.DryRun {
				fmt.Fprintf(o.Out, "  将移除插件目录 %s\n", st.PluginDir)
			} else if err := os.RemoveAll(st.PluginDir); err != nil {
				errs = append(errs, err)
			} else {
				fmt.Fprintf(o.Out, "✓ 已移除 DSH 插件副本：%s\n", st.PluginDir)
			}
		}
		return errors.Join(errs...)
	}

	if st.CLIBin == "" {
		return errors.New("未找到 DeepSeek Harness（dsh）程序，请先安装并打开一次 DeepSeek Harness，再重新运行 ks install dsh")
	}
	if len(targets) == 0 {
		return errors.New("未找到已初始化的 DSH 配置目录（~/.dsh/profiles）。请先打开一次 DeepSeek Harness 桌面版（或运行 dsh --profile web），再重新运行 ks install dsh")
	}

	pluginDir, _, err := SyncDSHPlugin(home, o.DryRun, o.Out)
	if err != nil {
		return fmt.Errorf("写入 DSH 插件失败：%w", err)
	}
	if !o.DryRun {
		fmt.Fprintf(o.Out, "✓ DSH 插件副本：%s\n", pluginDir)
	}

	linkSpec := "link:" + filepath.ToSlash(pluginDir)
	var errs []error
	hasDesktop := false
	for _, p := range targets {
		if strings.EqualFold(p, "desktop") {
			hasDesktop = true
		}
		patchPath := dshPatchPath(home, p)
		if _, err := os.Stat(patchPath); errors.Is(err, os.ErrNotExist) {
			// 若显式指定了未初始化的 profile，提示先初始化
			if _, perr := os.Stat(dshProfilePkgPath(home, p)); errors.Is(perr, os.ErrNotExist) {
				errs = append(errs, fmt.Errorf("配置 %s 尚未初始化（缺少 %s），请先运行一次该配置", p, patchPath))
				continue
			}
		}
		args := []string{"plugin", "--profile", p, "add", linkSpec}
		if o.DryRun {
			fmt.Fprintf(o.Out, "  将执行：%s %s\n", st.CLIBin, strings.Join(args, " "))
		} else {
			if out, err := runDSH(st.CLIBin, args...); err != nil {
				errs = append(errs, fmt.Errorf("向配置 %s 添加插件失败：%v（%s）", p, err, strings.TrimSpace(string(out))))
				continue
			}
			fmt.Fprintf(o.Out, "✓ 已链接插件到配置 %s\n", p)
		}

		existing := ""
		if b, err := os.ReadFile(patchPath); err == nil {
			existing = string(b)
		}
		next, changed := dshPatchAdd(existing)
		if !changed {
			fmt.Fprintf(o.Out, "✓ 配置 %s 已启用 %s：%s\n", p, dshPluginPkgName, patchPath)
			continue
		}
		if err := backup(o, patchPath); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := writeFile(o, patchPath, []byte(next), 0o644); err != nil {
			errs = append(errs, err)
			continue
		}
		if !o.DryRun {
			fmt.Fprintf(o.Out, "✓ 已在配置 %s 中启用 %s：%s\n", p, dshPluginPkgName, patchPath)
		}
	}
	if len(errs) == 0 && !o.DryRun {
		if hasDesktop {
			fmt.Fprintln(o.Out, "\n下一步：重启 DeepSeek Harness 桌面版即可生效；网页版（web）会在几秒内自动生效。")
		} else {
			fmt.Fprintln(o.Out, "\n下一步：web 配置会在几秒内自动生效；未生效时重启 dsh --profile web。")
		}
	}
	return errors.Join(errs...)
}
