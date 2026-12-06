package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/store"
)

// 会话身份（R-82）：声明身份后 Hub 记下并返回提示词；压缩后由 hook 补发；同一项目只认最新的 PM，
// 旧 PM 降为无身份并收到通知（挂着 ks wait 时立刻被唤醒）。
func TestRoles(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	for _, sid := range []string{"pm-1", "pm-2"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "接管 PM", "prompt_id": "p0"})
	}
	e.waitFor("两个会话入库", func() bool { return e.session("claude:pm-2").Key != "" && e.session("claude:pm-1").Key != "" })
	c := client.New(30 * time.Second)
	ctx := context.Background()
	type roleOut struct {
		Role    string   `json:"role"`
		Prompt  string   `json:"prompt"`
		Demoted []string `json:"demoted"`
	}
	var out roleOut
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:pm-1", "role": "nobody"}, &out); err == nil {
		t.Fatal("未知身份应报错")
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:pm-1", "role": "pm"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Prompt, "PM") || len(out.Demoted) != 0 {
		t.Fatalf("设为 PM 应返回提示词且无人降级：%+v", out)
	}
	if r := e.session("claude:pm-1").Role; r != "pm" {
		t.Fatalf("网页应看到身份 pm，得到 %q", r)
	}

	// 压缩后补发身份提示词；普通的新一轮不重复注入
	e.waitFor("daemon 收到身份", func() bool {
		return strings.Contains(hook(t, "claude", map[string]any{"session_id": "pm-1", "cwd": cwd, "hook_event_name": "SessionStart", "source": "compact"}), "你的会话身份：主调度（PM）")
	})
	if got := hook(t, "claude", map[string]any{"session_id": "pm-1", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "继续", "prompt_id": "p1"}); strings.Contains(got, "会话身份") {
		t.Fatalf("普通一轮不应重复注入身份：%s", got)
	}

	// 旧 PM 挂着 ks wait；第二个会话接管 PM → 旧 PM 被唤醒并收到降级通知
	done := make(chan daemon.WaitResult, 1)
	go func() {
		var res daemon.WaitResult
		_ = c.Do(ctx, "GET", "/wait?session_key=claude:pm-1&timeout=20s", nil, &res)
		done <- res
	}()
	e.waitFor("旧 PM 挂起", func() bool { return e.session("claude:pm-1").Parked })
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:pm-2", "role": "pm"}, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Demoted) != 1 || out.Demoted[0] != "claude:pm-1" {
		t.Fatalf("应降级旧 PM：%+v", out)
	}
	select {
	case res := <-done:
		if res.Reason != "delivered" || !strings.Contains(res.Text, "主调度（PM）身份已由") {
			t.Fatalf("旧 PM 应收到降级通知：%+v", res)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("旧 PM 没有被唤醒")
	}
	if a, b := e.session("claude:pm-1").Role, e.session("claude:pm-2").Role; a != "" || b != "pm" {
		t.Fatalf("身份应为 旧=空 新=pm，得到 %q %q", a, b)
	}
	// 降级后压缩不再补发 PM 提示词
	e.waitFor("daemon 更新身份", func() bool {
		return !strings.Contains(hook(t, "claude", map[string]any{"session_id": "pm-1", "cwd": cwd, "hook_event_name": "SessionStart", "source": "compact"}), "你的会话身份")
	})

	// 清除身份
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:pm-2", "role": ""}, &out); err != nil {
		t.Fatal(err)
	}
	if r := e.session("claude:pm-2").Role; r != "" {
		t.Fatalf("应已清除身份，得到 %q", r)
	}
}

// R-624 端到端实测：真实编译运行 ks role dev，验证多开发并发上线不接任「上一任开发」、不改动他人需求归属、无人处理的进行中需求提醒主调度改派。
func TestDevCheckinCLI(t *testing.T) {
	e := setup(t)
	bin := filepath.Join(t.TempDir(), ksExe())
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/ks").CombinedOutput(); err != nil {
		t.Fatalf("编译 ks 失败：%v\n%s", err, out)
	}
	wrap := filepath.Join(t.TempDir(), "wrap.sh")
	if err := os.WriteFile(wrap, []byte("#!/bin/sh\n\"$@\"\nexit $?\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runKS := func(args ...string) string {
		t.Helper()
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command(bin, args...)
		} else {
			// 隔开超过 5 层父进程，避免在 Claude / Antigravity 里跑测试时沿父进程树认到外层或最后一次 hook 的会话
			cmd = exec.Command(wrap, append([]string{wrap, wrap, wrap, bin}, args...)...)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ks %v 失败：%v\n%s", args, err, out)
		}
		return string(out)
	}
	cwd, _ := os.Getwd()
	ev := func(sid, name string, extra map[string]any) {
		p := map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": name}
		for k, v := range extra {
			p[k] = v
		}
		hook(t, "claude", p)
	}
	for _, sid := range []string{"dc-pm", "dc-dev1", "dc-dev2", "dc-dev3"} {
		ev(sid, "UserPromptSubmit", map[string]any{"prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("四个会话入库", func() bool {
		return e.session("claude:dc-pm").ProjectID != "" &&
			e.session("claude:dc-dev1").ProjectID != "" &&
			e.session("claude:dc-dev2").ProjectID != "" &&
			e.session("claude:dc-dev3").ProjectID != ""
	})

	c := client.New(30 * time.Second)
	ctx := context.Background()
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:dc-pm", "role": "pm"}, nil); err != nil {
		t.Fatal(err)
	}
	runKS("role", "dev", "--session", "claude:dc-dev1")

	// dev1 创建并进入进行中需求 r1，并写下一份交接
	var r1 store.Requirement
	if err := c.Do(ctx, "POST", "/agent/requirements", map[string]any{"title": "开发1手上的需求", "session_key": "claude:dc-dev1"}, &r1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.SetRequirementStatus(ctx, r1.ID, store.ReqInProgress); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/handoff", map[string]any{"session_key": "claude:dc-dev1", "doing": "开发1做到一半"}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. 多开发并行：dev2 运行真实 ks role dev，不接任 dev1、不显示交接、不改动 r1 归属
	out2 := runKS("role", "dev", "--session", "claude:dc-dev2")
	for _, forbidden := range []string{"已接任开发", "## 交接", "上一任开发", "开发1做到一半", "上一任手上的需求", "## 接手概览"} {
		if strings.Contains(out2, forbidden) {
			t.Fatalf("ks role dev 输出不应包含 %q：\n%s", forbidden, out2)
		}
	}
	for _, want := range []string{"你的会话身份：开发（Dev）", "## 上线概览", "### 当前在线", "主调度 claude:dc-pm", "开发 claude:dc-dev1", "开发 claude:dc-dev2（你）"} {
		if !strings.Contains(out2, want) {
			t.Fatalf("ks role dev 输出缺少 %q：\n%s", want, out2)
		}
	}
	if s1 := e.session("claude:dc-dev1"); s1.Role != "dev" || s1.RetiredAt != nil {
		t.Fatalf("dev2 上线不应降级 dev1：role=%q retired=%v", s1.Role, s1.RetiredAt)
	}
	if gotR1, err := e.store.GetRequirement(ctx, r1.ID); err != nil || !slices.Equal(gotR1.Sessions, []string{"claude:dc-dev1"}) {
		t.Fatalf("dev2 上线不应改动 dev1 名下需求归属：sessions=%v err=%v", gotR1.Sessions, err)
	}

	// 2. dev1 结束后，r1 成为无人处理的进行中需求；dev3 上线不会接走 r1，主调度收到上线通知附带无会话处理提醒
	ev("dc-dev1", "SessionEnd", nil)
	e.waitFor("dev1 结束", func() bool { return e.session("claude:dc-dev1").State == store.StateEnded })
	out3 := runKS("role", "dev", "--session", "claude:dc-dev3")
	if strings.Contains(out3, "开发1做到一半") || strings.Contains(out3, "## 交接") {
		t.Fatalf("dev1 结束后新开 dev3 也不应接手 dev1 交接：\n%s", out3)
	}
	if gotR1, err := e.store.GetRequirement(ctx, r1.ID); err != nil || slices.Contains(gotR1.Sessions, "claude:dc-dev3") {
		t.Fatalf("dev3 上线不应自动接走无人处理的进行中需求：%v err=%v", gotR1.Sessions, err)
	}
	foundPMAlert := false
	for _, d := range tellsTo(e, "claude:dc-pm") {
		if strings.Contains(d.Answer, "claude:dc-dev3") && strings.Contains(d.Answer, r1.Code) && strings.Contains(d.Answer, "无会话处理") && strings.Contains(d.Answer, "req_assign") {
			foundPMAlert = true
			break
		}
	}
	if !foundPMAlert {
		t.Fatalf("主调度应收到 dev3 上线附带的无人处理进行中需求提醒（%s）：%+v", r1.Code, tellsTo(e, "claude:dc-pm"))
	}
}
