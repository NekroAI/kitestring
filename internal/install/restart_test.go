package install

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRestartServicesLaunchd(t *testing.T) {
	t.Setenv("KS_MANAGED_BY_DAEMON", "")
	home := t.TempDir()
	agents := filepath.Join(home, "Library", "LaunchAgents")
	os.MkdirAll(agents, 0o755)
	exe := "/opt/ks bin/ks"
	daemonPlist := filepath.Join(agents, launchLabel+".daemon.plist")
	os.WriteFile(filepath.Join(agents, launchLabel+".hub.plist"), []byte("<string>"+exe+"</string>\n<string>hub</string>"), 0o644)
	os.WriteFile(daemonPlist, []byte("<string>"+exe+"</string>\n<string>daemon</string>"), 0o644)
	var calls []string
	var out bytes.Buffer
	n, err := RestartServices(exe, RestartOptions{Home: home, GOOS: "darwin", Launchctl: "fakectl", Domain: "gui/501", Out: &out,
		Pause: func(time.Duration) {},
		Exec: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if len(args) > 0 && args[0] == "print" {
				return nil, exitErr(113) // 已卸载
			}
			return nil, nil
		}})
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	want := []string{
		"fakectl kickstart -k gui/501/ai.nekro.kitestring.hub",
		"fakectl bootout gui/501/ai.nekro.kitestring.daemon",
		"fakectl print gui/501/ai.nekro.kitestring.daemon",
		"fakectl bootstrap gui/501 " + daemonPlist,
	}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Fatalf("got:  %q\nwant: %q", calls, want)
	}
	if !strings.Contains(out.String(), "✓ 已重启 Hub\n") || !strings.Contains(out.String(), "✓ 已重启后台服务\n") {
		t.Fatal(out.String())
	}
}

// R-389：daemon bootout 异步卸载中，print 轮询等待卸载完，bootstrap 遇 5 / 37 重试；非 5 / 37 错误立刻失败。
func TestRestartServicesLaunchdDaemonRetries(t *testing.T) {
	t.Setenv("KS_MANAGED_BY_DAEMON", "")
	home := t.TempDir()
	agents := filepath.Join(home, "Library", "LaunchAgents")
	os.MkdirAll(agents, 0o755)
	exe := "/opt/ks/ks"
	daemonPlist := filepath.Join(agents, launchLabel+".daemon.plist")
	os.WriteFile(daemonPlist, []byte("<string>"+exe+"</string>\n<string>daemon</string>"), 0o644)

	prints, boots := 0, 0
	var pauses []time.Duration
	var calls []string
	n, err := RestartServices(exe, RestartOptions{Home: home, GOOS: "darwin", Launchctl: "fakectl", Domain: "gui/501", Out: &bytes.Buffer{},
		Pause: func(d time.Duration) { pauses = append(pauses, d) },
		Exec: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, args[0])
			switch args[0] {
			case "bootout":
				// 服务原先没载入时 bootout 可能返回错误，不应中断
				return []byte("Boot-out failed: 3: No such process"), exitErr(3)
			case "print":
				prints++
				if prints <= 2 {
					return []byte("state = running"), nil
				}
				return nil, exitErr(113)
			case "bootstrap":
				boots++
				if boots == 1 {
					return []byte("Bootstrap failed: 5: Input/output error"), exitErr(5)
				}
				if boots == 2 {
					return []byte("Bootstrap failed: 37: Operation already in progress"), exitErr(37)
				}
			}
			return nil, nil
		}})
	if err != nil || n != 1 {
		t.Fatalf("重试后应成功：n=%d err=%v calls=%v", n, err, calls)
	}
	if prints != 3 || boots != 3 || len(pauses) != 4 {
		t.Fatalf("print=%d boots=%d pauses=%v calls=%v", prints, boots, pauses, calls)
	}

	// 非 5 / 37 错误不重试并报错
	boots = 0
	_, err = RestartServices(exe, RestartOptions{Home: home, GOOS: "darwin", Launchctl: "fakectl", Domain: "gui/501", Out: &bytes.Buffer{},
		Pause: func(time.Duration) {},
		Exec: func(name string, args ...string) ([]byte, error) {
			if args[0] == "print" {
				return nil, exitErr(113)
			}
			if args[0] == "bootstrap" {
				boots++
				return []byte("bad plist"), exitErr(1)
			}
			return nil, nil
		}})
	if err == nil || boots != 1 || !strings.Contains(err.Error(), "重启后台服务失败") || !strings.Contains(err.Error(), "bootstrap gui/501 "+daemonPlist) {
		t.Fatalf("非 5/37 错误应立即失败：boots=%d err=%v", boots, err)
	}
}

// R-389：通过 KS_LAUNCHCTL + LAUNCHD_PREFIX 演示环境真实跑子进程，不碰本机正式 launchd。
func TestRestartServicesLaunchdRealSubprocessEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell 演示脚本只在非 Windows 跑")
	}
	home := t.TempDir()
	agents := filepath.Join(home, "Library", "LaunchAgents")
	os.MkdirAll(agents, 0o755)
	exe := filepath.Join(home, "bin", "ks")
	hubPlist := filepath.Join(agents, launchLabel+".hub.plist")
	daemonPlist := filepath.Join(agents, launchLabel+".daemon.plist")
	os.WriteFile(hubPlist, []byte("<string>"+exe+"</string>\n<string>hub</string>"), 0o644)
	os.WriteFile(daemonPlist, []byte("<string>"+exe+"</string>\n<string>daemon</string>"), 0o644)

	logFile := filepath.Join(home, "launchctl.log")
	stateFile := filepath.Join(home, "boot-count")
	fakeCtl := filepath.Join(home, "fake-launchctl.sh")
	script := `#!/bin/sh
echo "$*" >> "` + logFile + `"
case "$1" in
  print) exit 113 ;;
  bootstrap)
    n=0
    [ -f "` + stateFile + `" ] && n=$(cat "` + stateFile + `")
    n=$((n + 1))
    echo "$n" > "` + stateFile + `"
    if [ "$n" -eq 1 ]; then
      echo "Bootstrap failed: 5: Input/output error" >&2
      exit 5
    fi
    exit 0
    ;;
  *) exit 0 ;;
esac
`
	if err := os.WriteFile(fakeCtl, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KS_MANAGED_BY_DAEMON", "")
	t.Setenv("KS_LAUNCHCTL", fakeCtl)
	t.Setenv("LAUNCHD_PREFIX", "gui/99999")

	var out bytes.Buffer
	n, err := RestartServices(exe, RestartOptions{Home: home, GOOS: "darwin", Out: &out, Pause: func(time.Duration) {}})
	if err != nil || n != 2 {
		t.Fatalf("真实子进程演示失败：n=%d err=%v out=%s", n, err, out.String())
	}
	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{
		"kickstart -k gui/99999/ai.nekro.kitestring.hub",
		"bootout gui/99999/ai.nekro.kitestring.daemon",
		"print gui/99999/ai.nekro.kitestring.daemon",
		"bootstrap gui/99999 " + daemonPlist,
		"bootstrap gui/99999 " + daemonPlist,
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("launchctl 调用序列不对：\ngot:  %q\nwant: %q", got, want)
	}
}

// 位于 daemon launchd job 内（如托管会话运行 ks update）时，不能同步 bootout 杀掉自身，
// 应通过独立一次性 launchd 任务执行 bootout -> print 轮询 -> bootstrap -> 自清理。
func TestRestartServicesLaunchdDetachedWhenInsideDaemon(t *testing.T) {
	t.Setenv("KS_MANAGED_BY_DAEMON", "1")
	home := t.TempDir()
	agents := filepath.Join(home, "Library", "LaunchAgents")
	os.MkdirAll(agents, 0o755)
	exe := "/opt/ks/ks"
	daemonPlist := filepath.Join(agents, launchLabel+".daemon.plist")
	os.WriteFile(daemonPlist, []byte("<string>"+exe+"</string>\n<string>daemon</string>"), 0o644)

	var calls []string
	var helperPlist string
	var out bytes.Buffer
	n, err := RestartServices(exe, RestartOptions{
		Home:      home,
		GOOS:      "darwin",
		Launchctl: "fakectl",
		Domain:    "gui/501",
		Out:       &out,
		Pause:     func(time.Duration) {},
		Exec: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if len(args) == 3 && args[0] == "bootstrap" {
				helperPlist = args[2]
			}
			return nil, nil
		},
	})
	if err != nil || n != 1 {
		t.Fatalf("转交独立重启任务应成功：n=%d err=%v out=%s", n, err, out.String())
	}
	if len(calls) != 1 || !strings.HasPrefix(calls[0], "fakectl bootstrap gui/501 ") {
		t.Fatalf("不应直接同步 bootout，只应 bootstrap 独立一次性任务：%v", calls)
	}
	if !strings.Contains(out.String(), "已转交独立 launchd 一次性任务重启后台服务") {
		t.Fatalf("缺少转交提示：%s", out.String())
	}
	plistBytes, err := os.ReadFile(helperPlist)
	if err != nil {
		t.Fatalf("应生成临时 plist：%v", err)
	}
	defer os.Remove(helperPlist)
	plistStr := string(plistBytes)
	if !strings.Contains(plistStr, "<key>RunAtLoad</key>") || !strings.Contains(plistStr, launchLabel+".reload.") {
		t.Fatalf("临时 plist 内容不对：\n%s", plistStr)
	}
	// 提取并核对包装脚本内容
	start := strings.Index(plistStr, "<array>")
	end := strings.Index(plistStr, "</array>")
	if start < 0 || end < start {
		t.Fatalf("找不到 ProgramArguments：\n%s", plistStr)
	}
	arr := plistStr[start:end]
	s0 := strings.Index(arr, "<string>")
	s1 := strings.Index(arr, "</string>")
	if s0 < 0 || s1 < s0 {
		t.Fatalf("找不到包装脚本路径：\n%s", arr)
	}
	scriptPath := arr[s0+len("<string>") : s1]
	defer os.Remove(scriptPath)
	scriptBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("应生成包装脚本：%v", err)
	}
	scriptStr := string(scriptBytes)
	for _, wantSub := range []string{
		"bootout",
		"gui/501/ai.nekro.kitestring.daemon",
		"print",
		"bootstrap",
		daemonPlist,
		"rm -f",
	} {
		if !strings.Contains(scriptStr, wantSub) {
			t.Fatalf("包装脚本缺少 %q：\n%s", wantSub, scriptStr)
		}
	}
}

func TestRestartServicesSkipsOtherBinaryAndMissing(t *testing.T) {
	home := t.TempDir()
	agents := filepath.Join(home, "Library", "LaunchAgents")
	os.MkdirAll(agents, 0o755)
	os.WriteFile(filepath.Join(agents, launchLabel+".daemon.plist"), []byte("<string>/elsewhere/ks</string>"), 0o644)
	var out bytes.Buffer
	n, err := RestartServices("/tmp/x/ks", RestartOptions{Home: home, GOOS: "darwin", Out: &out,
		Exec: func(string, ...string) ([]byte, error) { t.Fatal("不应调用"); return nil, nil }})
	if err != nil || n != 0 || !strings.Contains(out.String(), "后台服务用的不是 /tmp/x/ks，未重启") {
		t.Fatal(n, err, out.String())
	}
}

func TestRestartServicesSystemdAndError(t *testing.T) {
	home := t.TempDir()
	units := filepath.Join(home, ".config", "systemd", "user")
	os.MkdirAll(units, 0o755)
	exe := "/home/u/.local/bin/ks"
	os.WriteFile(filepath.Join(units, "kitestring-daemon.service"), []byte("[Service]\nExecStart="+exe+" daemon\n"), 0o644)
	var calls []string
	n, err := RestartServices(exe, RestartOptions{Home: home, GOOS: "linux", Systemctl: "sc", Out: &bytes.Buffer{},
		Exec: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return nil, nil
		}})
	if err != nil || n != 1 || calls[0] != "sc --user restart kitestring-daemon.service" {
		t.Fatal(n, err, calls)
	}
	_, err = RestartServices(exe, RestartOptions{Home: home, GOOS: "linux", Out: &bytes.Buffer{},
		Exec: func(string, ...string) ([]byte, error) { return []byte("boom"), errors.New("exit 1") }})
	if err == nil || !strings.Contains(err.Error(), "重启后台服务失败") {
		t.Fatal(err)
	}
}

func TestRestartServicesWindows(t *testing.T) {
	home := t.TempDir()
	svcDir := filepath.Join(home, ".kitestring", "services")
	os.MkdirAll(svcDir, 0o755)
	exe := `C:\Users\me\.local\bin\ks.exe`
	xml := taskXML("daemon", `PC\me`, `C:\Windows\System32\conhost.exe`, []string{exe, "daemon", "--service"}, true)
	os.WriteFile(taskFile(home, "daemon"), utf16File(xml), 0o644)
	var calls []string
	var paused []time.Duration
	n, err := RestartServices(exe, RestartOptions{Home: home, GOOS: "windows", Schtasks: "sch", Out: &bytes.Buffer{},
		Pause: func(d time.Duration) { paused = append(paused, d) },
		Exec: func(name string, args ...string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return nil, nil
		}})
	if err != nil || n != 1 {
		t.Fatalf("Windows 重启失败：n=%d err=%v", n, err)
	}
	want := []string{"sch /end /tn Kitestring daemon", "sch /run /tn Kitestring daemon"}
	if strings.Join(calls, "|") != strings.Join(want, "|") || len(paused) != 1 || paused[0] != serviceStopWait {
		t.Fatalf("Windows 路径不应受影响：calls=%q paused=%v", calls, paused)
	}
}
