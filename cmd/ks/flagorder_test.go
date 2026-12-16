package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// 选项写在位置参数前面或后面都要生效，用不上的选项要报错（R-279）。
// 起一个假的 daemon（unix socket），记下收到的请求路径和 JSON 体。
type fakeDaemon struct {
	mu   sync.Mutex
	reqs []map[string]any
	path []string
}

func startFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	dir, err := os.MkdirTemp(sockTmp(), "ks279")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("KS_HOME", dir)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("DSH_SESSION_ID", "")
	t.Setenv("DSH_KITESTRING_SESSION", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	ln, err := net.Listen("unix", filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDaemon{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		m := map[string]any{}
		_ = json.Unmarshal(b, &m)
		if strings.HasPrefix(r.URL.Path, "/agent/") {
			d.mu.Lock()
			d.reqs = append(d.reqs, m)
			d.path = append(d.path, r.URL.Path)
			d.mu.Unlock()
		}
		w.Write([]byte(`{}`))
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return d
}

func (d *fakeDaemon) last(t *testing.T) (string, map[string]any) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.reqs) == 0 {
		t.Fatal("daemon 没收到请求")
	}
	return d.path[len(d.path)-1], d.reqs[len(d.reqs)-1]
}

func TestOptionsBeforeOrAfterPositional(t *testing.T) {
	d := startFakeDaemon(t)
	cases := []struct {
		name string
		run  func([]string) error
		args [][]string
		path string
		want map[string]any
	}{
		{"req status", runReq, [][]string{
			{"status", "R-1", "blocked", "--on", "R-2", "--reason", "等它"},
			{"status", "--on", "R-2", "--reason", "等它", "R-1", "blocked"},
			{"status", "R-1", "--on", "R-2", "blocked", "--reason", "等它"},
		}, "/agent/requirements/R-1/status", map[string]any{"status": "blocked", "waiting_on": "R-2", "reason": "等它"}},
		{"req comment", runReq, [][]string{
			{"comment", "R-1", "一句留言", "--session", "claude:t1"},
			{"comment", "--session", "claude:t1", "R-1", "一句留言"},
		}, "/agent/requirements/R-1/comments", map[string]any{"text": "一句留言", "session_key": "claude:t1"}},
		{"team tell", runTeam, [][]string{
			{"tell", "你好", "--to", "aide", "--req", "R-9", "--fyi", "--session", "claude:t1"},
			{"tell", "--to", "aide", "--req", "R-9", "--fyi", "--session", "claude:t1", "你好"},
		}, "/agent/team/tell", map[string]any{"text": "你好", "to": "aide", "requirement": "R-9", "fyi": true}},
		{"team tell --project", runTeam, [][]string{
			{"tell", "--project", "rollcall", "--to", "lite", "你好", "--session", "claude:t1"},
			{"tell", "你好", "--to", "lite", "--session", "claude:t1", "--project", "rollcall"},
		}, "/agent/team/tell", map[string]any{"text": "你好", "to": "lite", "project": "rollcall"}},
	}
	for _, c := range cases {
		for i, args := range c.args {
			if err := c.run(args); err != nil {
				t.Fatalf("%s 写法 %d 出错：%v", c.name, i, err)
			}
			path, body := d.last(t)
			if path != c.path {
				t.Fatalf("%s 写法 %d 路径 %s", c.name, i, path)
			}
			for k, v := range c.want {
				if body[k] != v {
					t.Fatalf("%s 写法 %d：%s 应为 %v，实际 %v（整体 %v）", c.name, i, k, v, body[k], body)
				}
			}
		}
	}
}

func TestStrayOptionsRejected(t *testing.T) {
	d := startFakeDaemon(t)
	bad := []struct {
		run  func([]string) error
		args []string
	}{
		{runReq, []string{"comment", "R-1", "hi", "--on", "R-2", "--session", "claude:t1"}},
		{runReq, []string{"status", "R-1", "ready", "--verdict", "x"}},
		{runReq, []string{"status", "R-1", "ready", "--nope"}},
		{runTeam, []string{"tell", "hi", "--role", "dev", "--session", "claude:t1"}},
		{runTeam, []string{"sent", "--fyi", "--session", "claude:t1"}},
		{runPlan, []string{"get", "P-1", "--file", "x.json"}},
		{runCommit, []string{"list", "R-1", "--url", "x"}},
	}
	for _, c := range bad {
		if err := c.run(c.args); err == nil {
			t.Fatalf("%v 应报错", c.args)
		}
	}
	if len(d.reqs) != 0 {
		t.Fatalf("报错的命令不该发出请求：%v", d.path)
	}
}

// sockTmp 是放 unix socket 的临时目录：路径要短，放 /tmp；Windows 没有 /tmp，用系统临时目录（长度够用）。
func sockTmp() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}

// R-476：统一长正文 --body、--waiting-on 别名、--help 写明位置参数、brief/away/decision/wait 防错拦截。
func TestR476BodyWaitingOnAndGuards(t *testing.T) {
	d := startFakeDaemon(t)

	// 1. 长正文命令 --body 与位置参数等价
	cases := []struct {
		name string
		run  func([]string) error
		args [][]string
		path string
		want map[string]any
	}{
		{"req comment --body", runReq, [][]string{
			{"comment", "R-1", "正文内容", "--session", "claude:t1"},
			{"comment", "R-1", "--body", "正文内容", "--session", "claude:t1"},
			{"comment", "--body", "正文内容", "R-1", "--session", "claude:t1"},
		}, "/agent/requirements/R-1/comments", map[string]any{"text": "正文内容", "session_key": "claude:t1"}},
		{"req evidence --body", runReq, [][]string{
			{"evidence", "R-1", "证据正文", "--session", "claude:t1"},
			{"evidence", "R-1", "--body", "证据正文", "--session", "claude:t1"},
		}, "/agent/requirements/R-1/evidence", map[string]any{"summary": "证据正文", "session_key": "claude:t1"}},
		{"req review --body", runReq, [][]string{
			{"review", "R-1", "评审意见", "--session", "claude:t1"},
			{"review", "R-1", "--body", "评审意见", "--session", "claude:t1"},
		}, "/agent/requirements/R-1/reviews", map[string]any{"summary": "评审意见", "session_key": "claude:t1"}},
		{"brief --body", runBrief, [][]string{
			{"--headline", "结论", "简报正文", "--session", "claude:t1"},
			{"--headline", "结论", "--body", "简报正文", "--session", "claude:t1"},
		}, "/agent/brief", map[string]any{"text": "简报正文", "headline": "结论", "session_key": "claude:t1"}},
		{"brief clear --body empty", runBrief, [][]string{
			{"", "--session", "claude:t1"},
			{"--body", "", "--session", "claude:t1"},
		}, "/agent/brief", map[string]any{"text": "", "session_key": "claude:t1"}},
		{"away --body", runMorning, [][]string{
			{"离开总述", "--session", "claude:t1"},
			{"--body", "离开总述", "--session", "claude:t1"},
		}, "/agent/morning", map[string]any{"text": "离开总述", "session_key": "claude:t1"}},
		{"team tell --body", runTeam, [][]string{
			{"tell", "消息正文", "--to", "aide", "--session", "claude:t1"},
			{"tell", "--body", "消息正文", "--to", "aide", "--session", "claude:t1"},
		}, "/agent/team/tell", map[string]any{"text": "消息正文", "to": "aide"}},
		{"team broadcast --body", runTeam, [][]string{
			{"broadcast", "广播正文", "--fyi", "--session", "claude:t1"},
			{"broadcast", "--body", "广播正文", "--fyi", "--session", "claude:t1"},
		}, "/agent/team/broadcast", map[string]any{"text": "广播正文", "fyi": true}},
		{"plan submit --body", runPlan, [][]string{
			{"submit", "P-1", "1", "阶段小结", "--session", "claude:t1"},
			{"submit", "P-1", "1", "--body", "阶段小结", "--session", "claude:t1"},
		}, "/agent/plans/P-1/stages/1/submit", map[string]any{"summary": "阶段小结"}},
		// 2. 受阻对象 --waiting-on 与 --on 等价
		{"req status --waiting-on", runReq, [][]string{
			{"status", "R-1", "blocked", "--on", "R-2", "--reason", "等它", "--session", "claude:t1"},
			{"status", "R-1", "blocked", "--waiting-on", "R-2", "--reason", "等它", "--session", "claude:t1"},
			{"status", "--waiting-on", "R-2", "R-1", "blocked", "--reason", "等它", "--session", "claude:t1"},
		}, "/agent/requirements/R-1/status", map[string]any{"status": "blocked", "waiting_on": "R-2", "reason": "等它"}},
	}
	for _, c := range cases {
		for i, args := range c.args {
			if err := c.run(args); err != nil {
				t.Fatalf("%s 写法 %d 出错：%v", c.name, i, err)
			}
			path, body := d.last(t)
			if path != c.path {
				t.Fatalf("%s 写法 %d 路径 %s（期望 %s）", c.name, i, path, c.path)
			}
			for k, v := range c.want {
				if body[k] != v {
					t.Fatalf("%s 写法 %d：%s 应为 %v，实际 %v（整体 %v）", c.name, i, k, v, body[k], body)
				}
			}
		}
	}

	// away advise --body 与位置参数等价
	if err := runMorning([]string{"advise", "R-9", "pass", "--body", "已核对通过", "--session", "claude:t1"}); err != nil {
		t.Fatalf("away advise --body 出错：%v", err)
	}
	_, body := d.last(t)
	advList, _ := body["advice"].([]any)
	if len(advList) != 1 {
		t.Fatalf("away advise 未发送 advice：%v", body)
	}
	adv0, _ := advList[0].(map[string]any)
	if adv0["requirement"] != "R-9" || adv0["verdict"] != "pass" || adv0["reason"] != "已核对通过" {
		t.Fatalf("away advise --body 载荷不对：%v", adv0)
	}

	// 3. 冲突与防错拦截（brief / away / decision / wait）
	beforeReqs := len(d.reqs)
	bad := []struct {
		name string
		run  func([]string) error
		args []string
	}{
		{"req comment body conflict", runReq, []string{"comment", "R-1", "位置正文", "--body", "选项正文", "--session", "claude:t1"}},
		{"req status on/waiting-on conflict", runReq, []string{"status", "R-1", "blocked", "--on", "R-2", "--waiting-on", "R-3", "--session", "claude:t1"}},
		{"brief unknown flag", runBrief, []string{"--nope", "hi", "--session", "claude:t1"}},
		{"brief body conflict", runBrief, []string{"位置简报", "--body", "选项简报", "--session", "claude:t1"}},
		{"away unknown flag", runMorning, []string{"--nope", "hi", "--session", "claude:t1"}},
		{"away status unknown flag", runMorning, []string{"status", "--nope"}},
		{"away status stray pos", runMorning, []string{"status", "extra"}},
		{"away report unknown flag", runMorning, []string{"report", "--nope"}},
		{"away escalate unknown flag", runMorning, []string{"escalate", "D-1", "--nope", "x", "--session", "claude:t1"}},
		{"decision raise unknown flag", runDecision, []string{"raise", "--question", "q", "--nope", "x"}},
		{"decision raise stray pos", runDecision, []string{"raise", "--question", "q", "多余位置参数"}},
		{"decision get unknown flag", runDecision, []string{"get", "D-1", "--nope"}},
		{"decision list unknown flag", runDecision, []string{"list", "--nope"}},
		{"decision list stray pos", runDecision, []string{"list", "D-1"}},
		{"decision withdraw unknown flag", runDecision, []string{"withdraw", "D-1", "--nope"}},
		{"decision answer unknown flag", runDecision, []string{"answer", "D-1", "--nope"}},
		{"wait unknown flag", runWait, []string{"--nope", "x"}},
		{"wait stray pos", runWait, []string{"30m"}},
	}
	for _, c := range bad {
		if err := c.run(c.args); err == nil {
			t.Fatalf("%s (%v) 应报错被拦截", c.name, c.args)
		}
	}
	if len(d.reqs) != beforeReqs {
		t.Fatalf("被拦截的命令不该发出请求：新增了 %d 条", len(d.reqs)-beforeReqs)
	}
}

func TestR476HelpListsPositionalArgs(t *testing.T) {
	checks := []struct {
		name string
		run  func([]string) error
		args []string
		want []string
	}{
		{"brief --help", runBrief, []string{"--help"}, []string{"<简报>", "--body"}},
		{"away --help", runMorning, []string{"--help"}, []string{"<总述>", "--body", "advise <R-x>"}},
		{"away escalate --help", runMorning, []string{"escalate", "--help"}, []string{"<D-x>", "--reason"}},
		{"req list --help", runReq, []string{"list", "--help"}, []string{"--active", "--status", "--all", "--json"}},
		{"req get --help", runReq, []string{"get", "--help"}, []string{"<R-编号>", "--view status|work"}},
		{"req comment --help", runReq, []string{"comment", "--help"}, []string{"<R-编号>", "--body", "<留言>"}},
		{"req status --help", runReq, []string{"status", "--help"}, []string{"<R-编号>", "<状态>", "--waiting-on"}},
		{"decision get --help", runDecision, []string{"get", "--help"}, []string{"<D-编号|ID>"}},
		{"decision raise --help", runDecision, []string{"raise", "--help"}, []string{"--question", "无位置参数"}},
		{"wait --help", runWait, []string{"--help"}, []string{"--timeout", "无位置参数"}},
		{"plan submit --help", runPlan, []string{"submit", "--help"}, []string{"<P-编号>", "<阶段序号>", "--body"}},
		{"team --help", runTeam, []string{"--help"}, []string{"tell", "--body", "<要说的话>"}},
	}
	// flag.FlagSet 默认输出到 os.Stderr，捕获 stderr 核对 --help 内容
	for _, c := range checks {
		origStderr := os.Stderr
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stderr = w
		var buf bytes.Buffer
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(&buf, r)
			close(done)
		}()
		runErr := c.run(c.args)
		_ = w.Close()
		os.Stderr = origStderr
		<-done
		_ = r.Close()

		if !errors.Is(runErr, flag.ErrHelp) {
			t.Fatalf("%s 应返回 flag.ErrHelp，实际：%v", c.name, runErr)
		}
		out := buf.String()
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Fatalf("%s 输出缺少 %q：\n%s", c.name, want, out)
			}
		}
	}
}
