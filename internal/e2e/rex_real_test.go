package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	ksdaemon "github.com/NekroAI/kitestring/internal/daemon"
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
unset AGY_CONVERSATION_ID ANTIGRAVITY_CONVERSATION_ID CLAUDE_CODE_SESSION_ID CODEX_THREAD_ID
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

// TestRexCodexQueueIsolated 用真实隔离 Rex 服务端 + 真实 Hub/Daemon/ks 二进制 + 无害假 codex 脚本验证 R-902 端到端链路：
// 1. Rex 启动 --no-daemon 交互式 Codex 并绑定严格 UUID；
// 2. 声明 dev 身份收到队列角色提示，首轮 Stop 不强拦 ks wait 且进入 idle；
// 3. 只告知（FYI）不触发 codex queue；
// 4. 网页消息返回 queued（不算处理中），codex queue 只传无敏感关联标记且不带 --resume；
// 5. 队列等待窗口内发生用户手动插话不抢注、不重发；随后的匹配 UserPromptSubmit 仅注入一次真实正文并清理回显，时间线顺序准确。
func TestRexCodexQueueIsolated(t *testing.T) {
	endpoint := os.Getenv("KS_E2E_REX_SERVER")
	if endpoint == "" {
		t.Skip("未设置 KS_E2E_REX_SERVER（隔离的 Rex 服务端地址），跳过真实 Rex 队列唤醒验证")
	}
	if runtime.GOOS == "windows" {
		t.Skip("假 Codex 是 sh 脚本")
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
	fixedUUID := "01a28738-1636-7892-ac81-e8e40814c937"
	fakeCodex := filepath.Join(home, "fake-codex")
	script := fmt.Sprintf(`#!/bin/sh
export KS_HOME=%q
for v in $(env | awk -F= '/^(ANTIGRAVITY|AGY|CLAUDE|GEMINI)_/{print $1}'); do unset "$v"; done
KS=%q
OUT=%q
SID=%q
export CODEX_THREAD_ID="$SID"

if [ "$1" = "queue" ]; then
  shift
  if [ "$1" = "--help" ]; then
    echo "Usage: codex queue [OPTIONS] --thread <THREAD> --message <TEXT>"
    exit 0
  fi
  THREAD=""
  MSG=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --resume)
        echo "FORBIDDEN_RESUME" > "$OUT/bad-flag.txt"
        exit 2
        ;;
      --thread) THREAD="$2"; shift 2;;
      --message) MSG="$2"; shift 2;;
      *) shift;;
    esac
  done
  printf '%%s\n' "$MSG" >> "$OUT/queue-calls.log"
  printf '%%s' "$MSG" > "$OUT/queue-$THREAD.txt"
  echo "Queued message 01a28738-1b81-7b62-bbb6-839e6b04b150 for thread $THREAD."
  exit 0
fi

if [ "$1" = "--help" ]; then
  echo "Options: --no-daemon"
  exit 0
fi

STANDALONE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --no-daemon) STANDALONE=yes; shift;;
    --) shift; break;;
    *) shift;;
  esac
done
if [ -z "$STANDALONE" ]; then
  unset KS_LAUNCH_ID REX_BLOCK
fi
KEY="codex:$SID"
printf '{"hook_event_name":"SessionStart","session_id":"%%s","cwd":"%%s","source":"startup"}' "$SID" "$(pwd)" | "$KS" hook codex SessionStart >/dev/null 2>&1
# 等测试完成角色声明与资格下发后再跑首轮 Stop
r=0
while [ $r -lt 100 ] && [ ! -f "$OUT/role-ready.txt" ]; do
  sleep 0.1
  r=$((r+1))
done
printf '{"hook_event_name":"UserPromptSubmit","session_id":"%%s","cwd":"%%s","turn_id":"turn-1","prompt":"第一轮初始任务"}' "$SID" "$(pwd)" | "$KS" hook codex UserPromptSubmit > "$OUT/turn1-submit.json" 2>&1
printf '{"hook_event_name":"Stop","session_id":"%%s","cwd":"%%s","turn_id":"turn-1","last_assistant_message":"第一轮已完成"}' "$SID" "$(pwd)" | "$KS" hook codex Stop > "$OUT/turn1-stop.json" 2>&1
echo ready > "$OUT/turn1-done.txt"

# 轮询队列文件，模拟 Codex 原生队列消费：先允许测试模拟一次用户插话，再消费队列标记触发新一轮
i=0
while [ $i -lt 300 ]; do
  if [ -f "$OUT/queue-$SID.txt" ]; then
    # 等待测试触发或放行手动插话检查
    j=0
    while [ $j -lt 100 ] && [ ! -f "$OUT/release-queue.txt" ]; do
      sleep 0.1
      j=$((j+1))
    done
    # 模拟用户在队列消费前手动插话一轮
    printf '{"hook_event_name":"UserPromptSubmit","session_id":"%%s","cwd":"%%s","turn_id":"turn-manual","prompt":"顺手问一下构建状态"}' "$SID" "$(pwd)" | "$KS" hook codex UserPromptSubmit > "$OUT/manual-submit.json" 2>&1
    printf '{"hook_event_name":"Stop","session_id":"%%s","cwd":"%%s","turn_id":"turn-manual","last_assistant_message":"构建状态正常"}' "$SID" "$(pwd)" | "$KS" hook codex Stop > "$OUT/manual-stop.json" 2>&1

    # 消费队列里的非敏感关联标记，触发真实匹配的 UserPromptSubmit
    QMSG=$(cat "$OUT/queue-$SID.txt")
    rm -f "$OUT/queue-$SID.txt"
    printf '{"hook_event_name":"UserPromptSubmit","session_id":"%%s","cwd":"%%s","turn_id":"turn-2","prompt":%%s}' "$SID" "$(pwd)" "$(printf '%%s' "$QMSG" | sed 's/\\/\\\\/g; s/"/\\"/g; s/^/"/; s/$/"/')" | "$KS" hook codex UserPromptSubmit > "$OUT/turn2-submit.json" 2>&1
    printf '{"hook_event_name":"Stop","session_id":"%%s","cwd":"%%s","turn_id":"turn-2","last_assistant_message":"第二轮已按网页消息处理完毕"}' "$SID" "$(pwd)" | "$KS" hook codex Stop > "$OUT/turn2-stop.json" 2>&1

    # 再模拟第三轮普通用户输入，验证不会与 hook 双重注入
    printf '{"hook_event_name":"UserPromptSubmit","session_id":"%%s","cwd":"%%s","turn_id":"turn-3","prompt":"后续确认"}' "$SID" "$(pwd)" | "$KS" hook codex UserPromptSubmit > "$OUT/turn3-submit.json" 2>&1
    printf '{"hook_event_name":"Stop","session_id":"%%s","cwd":"%%s","turn_id":"turn-3","last_assistant_message":"已确认"}' "$SID" "$(pwd)" | "$KS" hook codex Stop > "$OUT/turn3-stop.json" 2>&1
    echo done > "$OUT/all-done.txt"
    break
  fi
  sleep 0.1
  i=$((i+1))
done
sleep 300
`, home, bin, outDir, fixedUUID)
	if err := os.WriteFile(fakeCodex, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	d := e.daemon
	d.SetStartSessionHandler(nil)
	now := time.Now().UTC()
	d.SetProbeToolsForTest(func(ctx context.Context) ([]protocol.DeviceToolInfo, *protocol.AgyQuota) {
		return []protocol.DeviceToolInfo{
			{Tool: protocol.ToolCodex, Installed: true, CodexNoDaemon: true, CodexQueue: true, Version: "0.177.3", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, CheckedAt: now},
		}, nil
	})
	d.SetRexForTest(
		func() (*ksrelay.RexCLI, error) { return &ksrelay.RexCLI{Bin: loc.Path, Server: endpoint}, nil },
		func(tool string) (string, error) { return fakeCodex, nil },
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
	e.waitFor("设备上报 Rex 就绪且 CodexQueue=true", func() bool {
		var x struct {
			Devices []store.Device `json:"devices"`
		}
		e.call("GET", "/api/devices", nil, &x)
		if x.Devices[0].Rex == nil || x.Devices[0].Rex.State != protocol.RexReady {
			return false
		}
		for _, tl := range x.Devices[0].Tools {
			if tl.Tool == protocol.ToolCodex && tl.CodexQueue {
				return true
			}
		}
		return false
	})
	e.call("PATCH", "/api/devices/"+dev.ID+"/tool-settings", map[string]any{"tool": "codex", "auto": "on", "launch_mode": "rex"}, nil)

	ws := t.TempDir()
	var startRes struct {
		Status     string `json:"status"`
		Online     bool   `json:"online"`
		SessionKey string `json:"session_key"`
	}
	e.call("POST", "/api/sessions/start", map[string]any{"tool": "codex", "device": dev.Name, "cwd": ws, "task": "初始任务", "wait": true, "timeout_sec": 20}, &startRes)
	wantKey := protocol.SessionKey(protocol.ToolCodex, fixedUUID)
	if startRes.Status != "started" || !startRes.Online || startRes.SessionKey != wantKey {
		t.Fatalf("Rex Codex 启动绑定失败：%+v", startRes)
	}

	// 声明 dev 身份，核对角色提示词包含队列唤醒说明（经本机测试 daemon socket 转发到 Hub，不受外层测试宿主进程树影响）
	sockClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", ksdaemon.SocketPath())
			},
		},
	}
	roleReqBody, _ := json.Marshal(map[string]any{"session_key": wantKey, "role": "dev"})
	roleHTTP, err := sockClient.Post("http://daemon/agent/sessions/role", "application/json", bytes.NewReader(roleReqBody))
	if err != nil {
		t.Fatal(err)
	}
	var roleResp struct {
		Prompt string `json:"prompt"`
	}
	_ = json.NewDecoder(roleHTTP.Body).Decode(&roleResp)
	roleHTTP.Body.Close()
	if roleHTTP.StatusCode != http.StatusOK || !strings.Contains(roleResp.Prompt, "无需为了常驻而在前台反复运行 ks wait") {
		t.Fatalf("角色提示缺少队列唤醒说明（HTTP %d）：%s", roleHTTP.StatusCode, roleResp.Prompt)
	}
	// 等 daemon 同步角色与队列资格后放行假 Codex 跑完 Turn 1
	time.Sleep(150 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(outDir, "role-ready.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 等待 Turn 1 Stop 完成，确认未被 Stop hook 拦截且进入 idle
	e.waitFor("Turn 1 正常结束", func() bool {
		_, err := os.Stat(filepath.Join(outDir, "turn1-done.txt"))
		return err == nil
	})
	stopOut, _ := os.ReadFile(filepath.Join(outDir, "turn1-stop.json"))
	if strings.Contains(string(stopOut), `"block"`) {
		t.Fatalf("合格 Rex Codex 首轮 Stop 不应被拦截：%s", stopOut)
	}
	e.waitFor("Hub 状态切为空闲 idle", func() bool {
		return e.session(wantKey).State == store.StateIdle
	})

	// 网页发一条含敏感正文的消息：入队返回 queued（绝非 woke），codex queue 参数只含关联标记不含敏感正文
	secret := "SECRET-R902-TOKEN-XYZ"
	var replyRes struct {
		ID       string `json:"id"`
		Delivery struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"delivery"`
	}
	e.call("POST", "/api/sessions/"+url.PathEscape(wantKey)+"/reply", map[string]any{"comment": "请处理：" + secret}, &replyRes)
	if replyRes.Delivery.Status != "queued" || !strings.Contains(replyRes.Delivery.Reason, "等待会话开始新一轮") {
		t.Fatalf("入队不应标为处理中，得到：%+v", replyRes)
	}

	e.waitFor("daemon 调用 fake-codex queue 入队", func() bool {
		_, err := os.Stat(filepath.Join(outDir, "queue-"+fixedUUID+".txt"))
		return err == nil
	})
	if _, err := os.Stat(filepath.Join(outDir, "bad-flag.txt")); err == nil {
		t.Fatal("codex queue 绝不能传 --resume")
	}
	qRaw, _ := os.ReadFile(filepath.Join(outDir, "queue-"+fixedUUID+".txt"))
	if strings.Contains(string(qRaw), secret) {
		t.Fatalf("codex queue --message 泄露了敏感正文：%s", qRaw)
	}
	if !protocol.IsCodexQueueWakePrompt(string(qRaw)) {
		t.Fatalf("codex queue --message 不是规范关联标记：%s", qRaw)
	}
	// 放行假 Codex 执行“手动插话 → 匹配队列新轮次 → 第三轮确认”
	if err := os.WriteFile(filepath.Join(outDir, "release-queue.txt"), []byte("go"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.waitFor("假 Codex 完成队列唤醒与后续轮次", func() bool {
		_, err := os.Stat(filepath.Join(outDir, "all-done.txt"))
		return err == nil
	})

	// 核对单次注入：手动插话轮没抢注，匹配队列轮注入 1 次，第三轮无双重注入，codex queue 只执行了 1 次
	manualJSON, _ := os.ReadFile(filepath.Join(outDir, "manual-submit.json"))
	if strings.Contains(string(manualJSON), secret) {
		t.Fatalf("手动插话轮抢注了队列消息：%s", manualJSON)
	}
	turn2JSON, _ := os.ReadFile(filepath.Join(outDir, "turn2-submit.json"))
	if cnt := strings.Count(string(turn2JSON), secret); cnt != 1 {
		t.Fatalf("匹配的队列轮应精确注入一次正文，实际 %d 次：%s", cnt, turn2JSON)
	}
	turn3JSON, _ := os.ReadFile(filepath.Join(outDir, "turn3-submit.json"))
	if strings.Contains(string(turn3JSON), secret) {
		t.Fatalf("第三轮发生双重注入：%s", turn3JSON)
	}
	qCalls, _ := os.ReadFile(filepath.Join(outDir, "queue-calls.log"))
	if lines := strings.Split(strings.TrimSpace(string(qCalls)), "\n"); len(lines) != 1 {
		t.Fatalf("codex queue 应只调用一次，实际 %d 次：%s", len(lines), qCalls)
	}

	// 核对时间线：无队列提示词回显、顺序准确
	e.waitFor("Hub 时间线收齐全部轮次且无回显污染", func() bool {
		var turnsResp struct {
			Turns []struct {
				ID     string `json:"id"`
				Source string `json:"source"`
				Prompt string `json:"prompt"`
				Inbox  []struct {
					ID   string `json:"id"`
					Text string `json:"text"`
					Web  bool   `json:"web"`
				} `json:"inbox"`
			} `json:"turns"`
		}
		e.call("GET", "/api/sessions/"+url.PathEscape(wantKey)+"/turns?limit=20", nil, &turnsResp)
		if len(turnsResp.Turns) < 4 {
			return false
		}
		for _, tr := range turnsResp.Turns {
			if strings.Contains(tr.Prompt, protocol.CodexQueueWakePrefix) {
				t.Fatalf("时间线残留队列唤醒标记回显：%+v", tr)
			}
		}
		return turnsResp.Turns[2].Source == "web" && len(turnsResp.Turns[2].Inbox) == 1 && turnsResp.Turns[2].Inbox[0].ID == replyRes.ID
	})
}
