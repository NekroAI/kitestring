package e2e

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	ksrelay "github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/store"
)

// TestRexRealIsolated 用真实的 rex 命令和一个隔离的 Rex 服务端（不连任何图形客户端、没有预建会话）验证：
// 纸鸢 daemon 在 Rex 里开出首个终端、终端里的会话经 ks hook 回报并对上开启请求、首条指令按原样送达、
// 下一条消息经 ks wait 收到、Stop 后终端保留不被关闭。claude / codex 用无害的脚本代替，不调用任何模型。
//
// 默认跳过；手动运行：
//
//	rex server run --listen unix:///tmp/x/r.sock --state-dir /tmp/x/state --restore=false &
//	KS_E2E_REX_SERVER=unix:///tmp/x/r.sock go test ./internal/e2e -run TestRexRealIsolated -v
func TestRexRealIsolated(t *testing.T) {
	endpoint := os.Getenv("KS_E2E_REX_SERVER")
	if endpoint == "" {
		t.Skip("未设置 KS_E2E_REX_SERVER（隔离的 Rex 服务端地址），跳过真实 Rex 验证")
	}
	if runtime.GOOS == "windows" {
		t.Skip("假 Agent 是 sh 脚本")
	}
	loc, ok := ksrelay.FindRex()
	if !ok {
		t.Skip("本机没有 rex 命令")
	}
	cli := &ksrelay.RexCLI{Bin: loc.Path, Server: endpoint}
	if st, note := cli.ServerStatus(context.Background()); st != protocol.RexReady {
		t.Fatalf("隔离 Rex 服务端不可用：%s %s", st, note)
	}

	e := setup(t)
	home := os.Getenv("KS_HOME")
	bin := filepath.Join(home, "ks-e2e")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/ks").CombinedOutput(); err != nil {
		t.Fatalf("编译测试 ks 失败：%v\n%s", err, out)
	}
	outDir := filepath.Join(home, "out")
	_ = os.MkdirAll(outDir, 0o755)
	// 假 Agent：回报 SessionStart → 记下首条指令 → ks wait 收下一条 → 回报 Stop → 留在终端里不退出
	fake := func(tool string) string {
		p := filepath.Join(home, "fake-"+tool)
		script := fmt.Sprintf(`#!/bin/sh
export KS_HOME=%q
KS=%q
OUT=%q
TOOL=%q
SID=""
STANDALONE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --no-daemon) STANDALONE=yes; shift;;
    --session-id) SID="$2"; shift 2;;
    --) shift; break;;
    *) shift;;
  esac
done
# 共享 app-server 不继承本次启动的标识。忘传 --no-daemon 时不能假装关联成功。
if [ "$TOOL" = codex ] && [ -z "$STANDALONE" ]; then
  unset KS_LAUNCH_ID REX_BLOCK
fi
PROMPT="$1"
[ -z "$SID" ] && SID="thread-$$"
KEY="$TOOL:$SID"
printf '%%s' "$PROMPT" > "$OUT/prompt-$SID.txt"
printf '{"hook_event_name":"SessionStart","session_id":"%%s","cwd":"%%s","source":"startup"}' "$SID" "$(pwd)" | "$KS" hook "$TOOL" SessionStart >/dev/null 2>&1
echo "$KEY" > "$OUT/key-$TOOL.txt"
"$KS" wait --session "$KEY" --timeout 40s > "$OUT/wait-$SID.txt" 2>&1
printf '{"hook_event_name":"Stop","session_id":"%%s","cwd":"%%s"}' "$SID" "$(pwd)" | "$KS" hook "$TOOL" Stop >/dev/null 2>&1
echo done > "$OUT/done-$SID.txt"
sleep 300
`, home, bin, outDir, tool)
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	fakes := map[string]string{protocol.ToolClaude: fake(protocol.ToolClaude), protocol.ToolCodex: fake(protocol.ToolCodex)}

	d := e.daemon
	d.SetStartSessionHandler(nil)
	now := time.Now().UTC()
	d.SetProbeToolsForTest(func(ctx context.Context) ([]protocol.DeviceToolInfo, *protocol.AgyQuota) {
		return []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: false, AuthState: protocol.AuthUnknown, CheckedAt: now},
			{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, Version: "0.180.0", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: time.Now().UTC()},
			{Tool: protocol.ToolClaude, Installed: true, Version: "2.1.300", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: time.Now().UTC()},
		}, nil
	})
	d.SetRexForTest(
		func() (*ksrelay.RexCLI, error) { return &ksrelay.RexCLI{Bin: loc.Path, Server: endpoint}, nil },
		func(tool string) (string, error) { return fakes[tool], nil },
		func(ctx context.Context) protocol.RexInfo {
			return ksrelay.ProbeRex(ctx, &ksrelay.RexCLI{Bin: loc.Path, Server: endpoint})
		},
		nil,
	)
	var devs struct {
		Devices []store.Device `json:"devices"`
	}
	e.call("GET", "/api/devices", nil, &devs)
	dev := devs.Devices[0]
	e.call("POST", "/api/devices/"+dev.ID+"/probe-tools", map[string]any{}, nil)
	e.waitFor("设备上报 Rex 就绪", func() bool {
		var x struct {
			Devices []store.Device `json:"devices"`
		}
		e.call("GET", "/api/devices", nil, &x)
		return x.Devices[0].Rex != nil && x.Devices[0].Rex.State == protocol.RexReady
	})
	e.call("PATCH", "/api/devices/"+dev.ID+"/tool-settings", map[string]any{"tool": "claude", "auto": "on"}, nil)
	e.call("PATCH", "/api/devices/"+dev.ID+"/tool-settings", map[string]any{"tool": "codex", "auto": "on", "launch_mode": "rex"}, nil)

	ws := t.TempDir()
	prompt := "初始任务：\n-做 \"引号\" 和 $HOME `id` 中文 空格"
	for _, tool := range []string{protocol.ToolClaude, protocol.ToolCodex} {
		var res struct {
			Status     string `json:"status"`
			Online     bool   `json:"online"`
			Stage      string `json:"stage"`
			Launch     string `json:"launch"`
			SessionKey string `json:"session_key"`
			Terminal   string `json:"terminal"`
			Message    string `json:"message"`
		}
		e.call("POST", "/api/sessions/start", map[string]any{"tool": tool, "device": dev.Name, "cwd": ws, "task": prompt, "wait": true, "timeout_sec": 20}, &res)
		t.Logf("%s 开启结果：%+v", tool, res)
		if res.Status != "started" || !res.Online || res.Launch != protocol.LaunchRex || res.Stage != protocol.StageOnline || !strings.HasPrefix(res.SessionKey, tool+":") {
			t.Fatalf("%s 没有在 Rex 里开出并对上会话：%+v", tool, res)
		}
		s := e.session(res.SessionKey)
		if !s.AutoStarted || s.LaunchMode != protocol.LaunchRex {
			t.Fatalf("会话登记不对：%+v", s)
		}
		sid := strings.TrimPrefix(res.SessionKey, tool+":")
		got, _ := os.ReadFile(filepath.Join(outDir, "prompt-"+sid+".txt"))
		if !strings.Contains(string(got), prompt) {
			t.Fatalf("首条指令没有原样送达：%q", got)
		}
		// 下一条消息：经已有的 ks wait 收到
		e.call("POST", "/api/sessions/"+url.PathEscape(res.SessionKey)+"/reply", map[string]any{"comment": "第二条：继续做 Y"}, nil)
		e.waitFor(tool+" 收到下一条消息", func() bool {
			b, _ := os.ReadFile(filepath.Join(outDir, "wait-"+sid+".txt"))
			return strings.Contains(string(b), "继续做 Y")
		})
		e.waitFor(tool+" 本轮结束", func() bool {
			_, err := os.Stat(filepath.Join(outDir, "done-"+sid+".txt"))
			return err == nil
		})
	}
	// 只建了一个纸鸢 session，两个窗口；结束后终端仍在（不自动关）
	out, err := exec.Command(loc.Path, "-S", endpoint, "--autostart=false", "session", "ls", "--json").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(out), `"session_id"`); n != 1 {
		t.Fatalf("应只建一个 Rex session，实际：%s", out)
	}
	t.Logf("Rex 会话列表：%s", out)
}
