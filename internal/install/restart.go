package install

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// RestartOptions 控制 RestartServices；空值按本机默认（与 scripts/deploy.sh 用同一组环境变量）。
type RestartOptions struct {
	Home      string // 默认 os.UserHomeDir()
	GOOS      string // 默认 runtime.GOOS
	Launchctl string // 默认 $KS_LAUNCHCTL，再默认 launchctl
	Domain    string // launchd 域，默认 $LAUNCHD_PREFIX，再默认 gui/<uid>
	Systemctl string // 默认 $KS_SYSTEMCTL，再默认 systemctl
	Schtasks  string // 默认 $KS_SCHTASKS，再默认 schtasks
	Out       io.Writer
	// InDaemon 标记当前进程是否位于待重启的 daemon 服务内（测试注入；nil 时自动检测）。
	InDaemon *bool
	// Exec 执行一条命令，测试注入；默认 exec.Command(...).CombinedOutput()
	Exec func(name string, args ...string) ([]byte, error)
	// Pause 等旧进程退出（Windows 先停后启），测试注入；默认 time.Sleep
	Pause func(time.Duration)
}

// RestartServices 重启 ks install 注册过、且用的正是 exe 这个文件的常驻服务（先 Hub 后后台服务），
// 让它们换上刚替换的新版本。没注册的跳过；注册的是别处的 ks 时只提示、不重启。
// 返回重启了几个服务。
func RestartServices(exe string, o RestartOptions) (int, error) {
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.Home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return 0, err
		}
		o.Home = h
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	execInjected := o.Exec != nil
	if o.Exec == nil {
		o.Exec = func(name string, args ...string) ([]byte, error) {
			return exec.Command(name, args...).CombinedOutput()
		}
	}
	if o.Pause == nil {
		o.Pause = time.Sleep
	}
	restarted := 0
	for _, role := range []string{"hub", "daemon"} {
		name := serviceName(role)
		var path, cmd, domain, label string
		var args []string
		switch o.GOOS {
		case "darwin":
			label = launchLabel + "." + role
			path = filepath.Join(o.Home, "Library", "LaunchAgents", label+".plist")
			cmd = firstNonEmpty(o.Launchctl, os.Getenv("KS_LAUNCHCTL"), "launchctl")
			domain = firstNonEmpty(o.Domain, os.Getenv("LAUNCHD_PREFIX"), fmt.Sprintf("gui/%d", os.Getuid()))
			args = []string{"kickstart", "-k", domain + "/" + label}
		case "linux":
			unit := "kitestring-" + role + ".service"
			path = filepath.Join(o.Home, ".config", "systemd", "user", unit)
			cmd = firstNonEmpty(o.Systemctl, os.Getenv("KS_SYSTEMCTL"), "systemctl")
			args = []string{"--user", "restart", unit}
		case "windows":
			path = taskFile(o.Home, role)
			cmd = firstNonEmpty(o.Schtasks, os.Getenv("KS_SCHTASKS"), "schtasks")
			// /end 让 conhost 退出，带 --service 的 ks 随之退出；再 /run 换上新版本
			args = []string{"/run", "/tn", taskName(role)}
		default:
			return restarted, nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue // 没注册这个服务
		}
		if !serviceUses(decodeUTF16File(data), exe) {
			fmt.Fprintf(o.Out, "! %s用的不是 %s，未重启（%s）\n", strings.TrimLeft(name, " "), exe, path)
			continue
		}
		if o.GOOS == "darwin" && role == "daemon" {
			// R-389（与 scripts/deploy.sh 的 restart_daemon / reload_service 一致）：
			// daemon 直接运行 ks，换程序后一律 bootout + bootstrap，不用 kickstart -k，
			// 避免换程序与重启之间 LaunchAgents 扫描导致 BTM 换条目编号、kickstart 违反启动约束（EX_CONFIG 78）。
			// hub 经固定启动器 ks-launcher 运行，启动器不换，仍用 kickstart -k。
			runCtl := func(ctlArgs ...string) ([]byte, error) {
				return o.Exec(cmd, ctlArgs...)
			}
			if isInsideDaemonService(o, execInjected, cmd, domain, label) {
				// 当前进程位于 daemon launchd job 内（如托管会话运行 ks update）：直接 bootout 会连自己一起杀掉、
				// 走不到 bootstrap。转交独立的一次性 launchd 任务完成 bootout -> 等待卸载 -> bootstrap -> 自清理。
				if err := launchDetachedDaemonReload(runCtl, cmd, domain, label, path); err != nil {
					return restarted, fmt.Errorf("重启%s失败：%v", name, err)
				}
				fmt.Fprintf(o.Out, "✓ 已转交独立 launchd 一次性任务重启%s\n", strings.TrimRight(name, " "))
				restarted++
				continue
			}
			_, _ = runCtl("bootout", domain+"/"+label)
			if out, err := bootstrapWith(runCtl, o.Pause, domain, label, path); err != nil {
				return restarted, fmt.Errorf("重启%s失败：%s bootstrap %s %s：%v %s", name, cmd, domain, path, err, strings.TrimSpace(string(out)))
			}
		} else {
			if o.GOOS == "windows" {
				// /end 让 conhost 退出，带 --service 的 ks 随之退出；等它收尾（Hub 最多 5 秒）再 /run 换上新版本
				if _, err := o.Exec(cmd, "/end", "/tn", taskName(role)); err == nil {
					o.Pause(serviceStopWait)
				}
			}
			if out, err := o.Exec(cmd, args...); err != nil {
				return restarted, fmt.Errorf("重启%s失败：%s %s：%v %s", name, cmd, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			}
		}
		fmt.Fprintf(o.Out, "✓ 已重启%s\n", strings.TrimRight(name, " "))
		restarted++
	}
	return restarted, nil
}

// serviceUses 判断服务配置（plist、systemd unit 或 Windows 任务定义）启动的是不是 exe。
func serviceUses(conf, exe string) bool {
	return strings.Contains(conf, "<string>"+xmlEscape(exe)+"</string>") ||
		strings.Contains(conf, "<Arguments>--headless "+xmlEscape(winQuote(exe))+" ") ||
		strings.Contains(conf, "ExecStart="+shellQuote(exe)+" ") ||
		strings.Contains(conf, "ExecStart="+exe+" ")
}

func serviceName(role string) string {
	if role == "hub" {
		return " Hub "
	}
	return "后台服务"
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// isInsideDaemonService 判断当前进程是否位于 macOS 的 daemon launchd 服务内（避免同步 bootout 杀掉自身）。
func isInsideDaemonService(o RestartOptions, execInjected bool, cmd, domain, label string) bool {
	if o.InDaemon != nil {
		return *o.InDaemon
	}
	if os.Getenv("KS_MANAGED_BY_DAEMON") == "1" {
		return true
	}
	if execInjected || runtime.GOOS != "darwin" || cmd != "launchctl" {
		return false
	}
	out, err := exec.Command(cmd, "print", domain+"/"+label).CombinedOutput()
	if err != nil {
		return false
	}
	daemonPID := parseLaunchctlPID(string(out))
	if daemonPID <= 1 {
		return false
	}
	return pidHasAncestor(os.Getpid(), daemonPID)
}

func parseLaunchctlPID(out string) int {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "pid" && fields[1] == "=" {
			if n, err := strconv.Atoi(fields[2]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func pidHasAncestor(pid, target int) bool {
	cur := pid
	for cur > 1 {
		if cur == target {
			return true
		}
		out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(cur)).Output()
		if err != nil {
			return false
		}
		ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil || ppid <= 0 || ppid == cur {
			return false
		}
		cur = ppid
	}
	return false
}

// launchDetachedDaemonReload 创建并 bootstrap 一个独立的一次性 launchd 任务，在 daemon 进程树之外完成
// bootout -> 轮询卸载 -> bootstrap（5/37 重试）-> 自清理。
func launchDetachedDaemonReload(runCtl func(...string) ([]byte, error), cmd, domain, label, daemonPlist string) error {
	helperLabel := fmt.Sprintf("%s.reload.%d.%d", launchLabel, os.Getpid(), time.Now().UnixNano())
	tmpDir := os.TempDir()
	scriptPath := filepath.Join(tmpDir, helperLabel+".sh")
	plistPath := filepath.Join(tmpDir, helperLabel+".plist")

	script := fmt.Sprintf(`#!/bin/sh
%s bootout %s >/dev/null 2>&1 || true
i=0
while [ "$i" -lt 20 ]; do
  %s print %s >/dev/null 2>&1 || break
  sleep 0.5
  i=$((i + 1))
done
for i in 1 2 3 4 5; do
  rc=0
  %s bootstrap %s %s >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 0 ] && break
  case "$rc" in
    5|37) sleep 1 ;;
    *) break ;;
  esac
done
rm -f %s %s
%s bootout %s >/dev/null 2>&1 || true
`,
		shellQuote(cmd), shellQuote(domain+"/"+label),
		shellQuote(cmd), shellQuote(domain+"/"+label),
		shellQuote(cmd), shellQuote(domain), shellQuote(daemonPlist),
		shellQuote(plistPath), shellQuote(scriptPath),
		shellQuote(cmd), shellQuote(domain+"/"+helperLabel),
	)
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		return fmt.Errorf("写入独立重启脚本失败：%w", err)
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`, xmlEscape(helperLabel), xmlEscape(scriptPath))
	if err := os.WriteFile(plistPath, []byte(plist), 0o600); err != nil {
		_ = os.Remove(scriptPath)
		return fmt.Errorf("写入独立重启 plist 失败：%w", err)
	}
	if out, err := runCtl("bootstrap", domain, plistPath); err != nil {
		_ = os.Remove(plistPath)
		_ = os.Remove(scriptPath)
		return fmt.Errorf("%s bootstrap %s %s：%v %s", cmd, domain, plistPath, err, strings.TrimSpace(string(out)))
	}
	return nil
}
