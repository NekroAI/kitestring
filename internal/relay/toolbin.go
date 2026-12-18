package relay

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// 后台服务（launchd / 计划任务）的 PATH 很短，用户自己装的命令行工具（如 ~/.local/bin/agy）不在里面。
// 检测（tools_probe）和启动（agy、codex）都走 FindTool，避免「检测不到却能启动」或反过来（R-645）。

// toolSearchDirs 返回 PATH 之外补查的常见用户目录，按优先顺序。
func toolSearchDirs() []string {
	home, _ := os.UserHomeDir()
	var dirs []string
	add := func(parts ...string) {
		if home != "" {
			dirs = append(dirs, filepath.Join(append([]string{home}, parts...)...))
		}
	}
	add(".local", "bin")
	add("bin")
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	add(".npm-global", "bin")
	add(".bun", "bin")
	add(".cargo", "bin")
	if runtime.GOOS == "windows" {
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			dirs = append(dirs,
				filepath.Join(la, "agy", "bin"),
				filepath.Join(la, "Programs", "agy"),
				filepath.Join(la, "Programs", "agy", "bin"),
			)
		} else {
			add("AppData", "Local", "agy", "bin")
		}
		if ap := os.Getenv("APPDATA"); ap != "" {
			dirs = append(dirs, filepath.Join(ap, "npm"))
		}
	}
	return dirs
}

// FindTool 先按 PATH 找可执行文件，找不到再依次查 toolSearchDirs。
func FindTool(name string) (string, error) {
	if runtime.GOOS == "windows" && (name == "codex" || name == "claude") {
		if p, err := exec.LookPath(name + ".exe"); err == nil {
			return p, nil
		}
		for _, dir := range toolSearchDirs() {
			p := filepath.Join(dir, name+".exe")
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	p, err := exec.LookPath(name)
	if err == nil && p != "" {
		return p, nil
	}
	for _, dir := range toolSearchDirs() {
		if p, ok := findInDir(dir, name); ok {
			return p, nil
		}
	}
	return "", err
}

func findInDir(dir, name string) (string, bool) {
	cands := []string{name}
	if runtime.GOOS == "windows" {
		cands = []string{name + ".exe", name + ".cmd", name + ".bat", name}
	}
	for _, c := range cands {
		p := filepath.Join(dir, c)
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			continue
		}
		if runtime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0 {
			continue
		}
		return p, true
	}
	return "", false
}

// withToolDirInPath 把 bin 所在目录追加到 env 的 PATH 末尾（已在其中则不动），
// 让工具再调用同目录的其它命令时也能找到。bin 不是绝对路径时原样返回。
func withToolDirInPath(env []string, bin string) []string {
	if !filepath.IsAbs(bin) {
		return env
	}
	dir := filepath.Dir(bin)
	out := make([]string, 0, len(env)+1)
	found := false
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		isPath := ok && (k == "PATH" || (runtime.GOOS == "windows" && strings.EqualFold(k, "PATH")))
		if !isPath || found {
			out = append(out, kv)
			continue
		}
		found = true
		has := false
		for _, p := range filepath.SplitList(v) {
			if p == dir {
				has = true
			}
		}
		switch {
		case has:
			out = append(out, kv)
		case v == "":
			out = append(out, k+"="+dir)
		default:
			out = append(out, k+"="+v+string(os.PathListSeparator)+dir)
		}
	}
	if !found {
		out = append(out, "PATH="+dir)
	}
	return out
}
