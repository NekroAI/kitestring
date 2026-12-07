package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-666：真实编译 ks，ks wait 的输出被丢弃（stdout 指向 /dev/null）时，这次等待不算挂上、
// 消息不标为已送达，Stop hook 拦下并写明正确挂法；之后正常写法（输出写到文件）的 ks wait 补送消息。
func TestWaitDiscardedOutput(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()
	bin := filepath.Join(t.TempDir(), ksExe())
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/ks").CombinedOutput(); err != nil {
		t.Fatalf("编译 ks 失败：%v\n%s", err, out)
	}
	key := "claude:r666-s"
	hook(t, "claude", map[string]any{"session_id": "r666-s", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "提个问", "prompt_id": "p0"})
	e.waitFor("会话入库", func() bool { return e.session(key).ProjectID != "" })

	var d1 store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{
		"session_key": key, "question": "导出用同步还是异步？", "options": []string{"同步", "异步"},
	}, &d1); err != nil {
		t.Fatal(err)
	}
	ans := "选异步队列。"
	e.call("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": d1.Code, "answer": ans}}}, nil)

	runWait := func(toFile string) (string, error) {
		cmd := exec.Command(bin, "wait", "--session", key, "--timeout", "30s")
		cmd.Env = append(os.Environ(), "KS_HOME="+os.Getenv("KS_HOME"))
		var buf bytes.Buffer
		if toFile != "" {
			f, err := os.Create(toFile)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			cmd.Stdout = f
		} // 不设 Stdout 时 Go 把它接到 /dev/null
		cmd.Stderr = &buf
		err := cmd.Run()
		return buf.String(), err
	}

	// 1. ks wait > /dev/null：立刻退出，不登记在等，消息没标已送达
	start := time.Now()
	stderr, err := runWait("")
	if err != nil {
		t.Fatalf("输出被丢弃的 ks wait 应正常退出：%v %s", err, stderr)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("输出被丢弃的 ks wait 不应挂起等待")
	}
	if !strings.Contains(stderr, "输出被丢弃") || !strings.Contains(stderr, "run_in_background") {
		t.Fatalf("应说明输出被丢弃并给出 Claude Code 的挂法：%q", stderr)
	}
	if e.session(key).Parked {
		t.Fatal("输出被丢弃的等待不应登记为待命")
	}
	var cur store.Decision
	_ = c.Do(ctx, "GET", "/agent/decisions/"+d1.Code+"?session_key="+key, nil, &cur)
	if cur.Status == store.DecDelivered {
		t.Fatalf("输出被丢弃的等待不应把答复标为已送达：%s", cur.Status)
	}

	// 2. Stop hook 拦下并写明正确挂法
	out := hook(t, "claude", map[string]any{"session_id": "r666-s", "cwd": cwd, "hook_event_name": "Stop"})
	if !strings.Contains(out, `"decision":"block"`) || !strings.Contains(out, "run_in_background") {
		t.Fatalf("Stop hook 应拦下并写明正确挂法：%s", out)
	}

	// 3. 正常写法（输出写到文件，Claude Code 的 run_in_background）：补送被丢弃那次没送出的答复
	outFile := filepath.Join(t.TempDir(), "wait.output")
	if _, err := runWait(outFile); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(outFile)
	if !strings.Contains(string(b), ans) {
		t.Fatalf("正常写法的 ks wait 应补送答复 %q：%q", ans, b)
	}
}
