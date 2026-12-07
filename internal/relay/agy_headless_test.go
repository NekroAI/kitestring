package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAgyVersionCompare(t *testing.T) {
	if v := ParseAgyVersion("1.5.25\n"); v != "1.5.25" {
		t.Fatalf("parse: %q", v)
	}
	if v := ParseAgyVersion("agy version 1.10.2 (abc)"); v != "1.10.2" {
		t.Fatalf("parse: %q", v)
	}
	cases := []struct {
		v, min string
		want   bool
	}{
		{"1.5.25", "1.5.15", true},
		{"1.5.15", "1.5.15", true},
		{"1.5.14", "1.5.15", false},
		{"1.10.0", "1.5.15", true},
		{"2.0.0", "1.5.22", true},
		{"1.4.99", "1.5.0", false},
		{"", "1.5.15", false},
		{"garbage", "1.5.15", false},
	}
	for _, c := range cases {
		if got := AgyVersionAtLeast(c.v, c.min); got != c.want {
			t.Fatalf("AgyVersionAtLeast(%q,%q)=%v want %v", c.v, c.min, got, c.want)
		}
	}
}

func TestAgyChildEnvStripsAntigravity(t *testing.T) {
	out := agyChildEnv([]string{"PATH=/bin", "ANTIGRAVITY_CSRF_TOKEN=x", "ANTIGRAVITY_CONVERSATION_ID=old", "HOME=/h"})
	if strings.Join(out, ",") != "PATH=/bin,HOME=/h" {
		t.Fatalf("unexpected env: %v", out)
	}
}

func TestBuildHeadlessSpawnArgs(t *testing.T) {
	got := buildHeadlessSpawnArgs("接班", "gemini-4-neon-high", "proj-1")
	want := []string{"--print=接班", "--output-format=stream-json", "--dangerously-skip-permissions", "--model=gemini-4-neon-high", "--project=proj-1"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("args=%v", got)
	}
	got = buildHeadlessSpawnArgs("接班", "auto", "")
	if len(got) != 3 {
		t.Fatalf("auto model / empty project should be omitted: %v", got)
	}
}

// fakeAgyScript 写一个假的 agy：--version 打印版本；其余调用把参数与 ANTIGRAVITY_* 变量记到 argsFile，再执行 body。
func fakeAgyScript(t *testing.T, dir, version, body string) (bin, argsFile string) {
	t.Helper()
	bin = filepath.Join(dir, "agy")
	argsFile = filepath.Join(dir, "args.txt")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then echo "%s"; exit 0; fi
for a in "$@"; do echo "ARG:$a" >> %q; done
env | grep '^ANTIGRAVITY_' >> %q
pwd >> %q
%s
`, version, argsFile, argsFile, argsFile, body)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, argsFile
}

func lsServer(t *testing.T, calls *int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"conversation": map[string]any{"id": "ls-conv-0001", "annotations": map[string]any{"title": "接班 #1"}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAgyHeadlessSpawn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell 脚本假 agy")
	}
	dir := t.TempDir()
	cwd := t.TempDir()
	bin, argsFile := fakeAgyScript(t, dir, "1.5.25", `echo '{"event":"init","conversation_id":"new-conv-1234","init":{"model":"m"}}'
sleep 0.3
echo '{"event":"result","result":{"status":"SUCCESS"}}'`)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "secret-should-not-leak")
	t.Setenv("ANTIGRAVITY_PROJECT_ID", "proj-xyz")
	t.Setenv(AgyLSSpawnEnv, "")
	var lsCalls int
	srv := lsServer(t, &lsCalls)
	var logs []string
	drv := &AgyDriver{
		AgyBin:    bin,
		LSAddress: strings.TrimPrefix(srv.URL, "http://"),
		LogDir:    filepath.Join(dir, "logs"),
		Logf:      func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) },
	}
	res, err := drv.Spawn(context.Background(), SpawnRequest{
		HandoffCode: "H-5",
		Title:       "开发 · 接班 #1",
		Model:       "gemini-4-neon-high",
		Cwd:         cwd,
		Prompt:      "请运行 ks takeover --handoff H-5",
	})
	if err != nil || !res.Supported || !res.Headless || res.ConversationID != "new-conv-1234" || res.Title != "开发 · 接班 #1" {
		t.Fatalf("unexpected result: %+v err=%v logs=%v", res, err, logs)
	}
	if lsCalls != 0 {
		t.Fatalf("headless spawn must not call LS, got %d calls", lsCalls)
	}
	time.Sleep(100 * time.Millisecond)
	raw, _ := os.ReadFile(argsFile)
	got := string(raw)
	for _, want := range []string{"ARG:--print=请运行 ks takeover --handoff H-5", "ARG:--output-format=stream-json", "ARG:--dangerously-skip-permissions", "ARG:--model=gemini-4-neon-high", "ARG:--project=proj-xyz"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in args:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ANTIGRAVITY_") {
		t.Fatalf("child env must not inherit ANTIGRAVITY_* vars:\n%s", got)
	}
	if real, _ := filepath.EvalSymlinks(cwd); !strings.Contains(got, real) && !strings.Contains(got, cwd) {
		t.Fatalf("child should run in cwd %s:\n%s", cwd, got)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "logs", "agy-relay"))
	if len(entries) != 1 || !strings.Contains(entries[0].Name(), "H-5") {
		t.Fatalf("expected one spawn log file, got %v", entries)
	}
}

func TestAgyHeadlessFallbacks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell 脚本假 agy")
	}
	t.Setenv(AgyLSSpawnEnv, "")
	run := func(t *testing.T, version, body string, env map[string]string) (SpawnResult, []string, int) {
		dir := t.TempDir()
		bin, _ := fakeAgyScript(t, dir, version, body)
		var lsCalls int
		srv := lsServer(t, &lsCalls)
		var logs []string
		drv := &AgyDriver{
			AgyBin:        bin,
			LSAddress:     strings.TrimPrefix(srv.URL, "http://"),
			CSRFToken:     "csrf",
			LogDir:        dir,
			SpawnInitWait: 2 * time.Second,
			Getenv:        func(k string) string { return env[k] },
			Logf:          func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) },
		}
		res, err := drv.Spawn(context.Background(), SpawnRequest{HandoffCode: "H-6", Prompt: "接班", Model: "m"})
		if err != nil {
			t.Fatalf("spawn err: %v", err)
		}
		return res, logs, lsCalls
	}

	t.Run("low_version", func(t *testing.T) {
		res, logs, ls := run(t, "1.5.10", `echo '{"event":"init","conversation_id":"x"}'`, nil)
		if res.Headless || res.ConversationID != "ls-conv-0001" || ls != 1 || !strings.Contains(strings.Join(logs, "\n"), "1.5.10 低于") {
			t.Fatalf("low version should fall back to LS: res=%+v logs=%v ls=%d", res, logs, ls)
		}
	})
	t.Run("headless_exit_error", func(t *testing.T) {
		res, logs, ls := run(t, "1.5.25", `echo 'Error: invalid model selection' >&2; exit 1`, nil)
		all := strings.Join(logs, "\n")
		if res.Headless || ls != 1 || !strings.Contains(all, "headless 新建会话失败") || !strings.Contains(all, "invalid model") {
			t.Fatalf("headless failure should fall back to LS with log: res=%+v logs=%v ls=%d", res, logs, ls)
		}
	})
	t.Run("headless_retry_once_then_ok", func(t *testing.T) {
		cnt := filepath.Join(t.TempDir(), "count")
		body := fmt.Sprintf(`if [ -f %q ]; then echo '{"event":"init","conversation_id":"retry-ok-1"}'; sleep 0.2; exit 0; fi
touch %q
echo 'Error: failed to start conversation: backend returned an empty conversation id' >&2
echo '{"event":"result","result":{"conversation_id":"","status":"ERROR","error":"failed to start conversation: backend returned an empty conversation id"}}'
exit 1`, cnt, cnt)
		res, logs, ls := run(t, "1.5.25", body, nil)
		if !res.Headless || res.ConversationID != "retry-ok-1" || ls != 0 || !strings.Contains(strings.Join(logs, "\n"), "重试一次") {
			t.Fatalf("expected one retry then headless success: res=%+v logs=%v ls=%d", res, logs, ls)
		}
	})
	t.Run("headless_no_init_timeout", func(t *testing.T) {
		res, logs, ls := run(t, "1.5.25", `sleep 5`, nil)
		if res.Headless || ls != 1 || !strings.Contains(strings.Join(logs, "\n"), "未收到 agy 新会话 ID") {
			t.Fatalf("missing init should fall back: res=%+v logs=%v", res, logs)
		}
	})
	t.Run("switch_forces_ls", func(t *testing.T) {
		res, logs, ls := run(t, "1.5.25", `echo '{"event":"init","conversation_id":"x"}'`, map[string]string{AgyLSSpawnEnv: "1"})
		if res.Headless || ls != 1 || !strings.Contains(strings.Join(logs, "\n"), AgyLSSpawnEnv) {
			t.Fatalf("switch should force LS: res=%+v logs=%v", res, logs)
		}
	})
}

func TestParseAgyConversationStatus(t *testing.T) {
	out := `Saved conversations: 3 (total 2.12 GB)

ID                                    SIZE      MODIFIED          STATUS  TITLE
4bd098ea-bdb5-48db-a443-4943bbfaa869  608.0 KB  2026-12-06 12:05  active  纸鸢开发调度加入
56afff96-7287-4908-b6a8-c54adc1f3243  309.1 MB  2026-12-01 23:09  idle    轻接入 纸鸢
df79f40a-1ed1-4bfb-99b5-005a571b4546  535.4 KB  2026-12-06 12:26  idle    (untitled)
`
	if st, ok := parseAgyConversationStatus(out, "4bd098ea-bdb5-48db-a443-4943bbfaa869"); !ok || st != "active" {
		t.Fatalf("active: %q %v", st, ok)
	}
	if st, ok := parseAgyConversationStatus(out, "56afff96-7287-4908-b6a8-c54adc1f3243"); !ok || st != "idle" {
		t.Fatalf("idle: %q %v", st, ok)
	}
	if _, ok := parseAgyConversationStatus(out, "00000000-0000-0000-0000-000000000000"); ok {
		t.Fatal("unknown id must not be found")
	}
}

func TestAgyConversationBusy(t *testing.T) {
	cid := "11111111-2222-3333-4444-555555555555"
	list := func(status string) func(context.Context, string, ...string) ([]byte, error) {
		return func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if strings.Join(args, " ") != "conversations list --limit 0" {
				return nil, fmt.Errorf("unexpected args %v", args)
			}
			return []byte("ID SIZE MODIFIED STATUS TITLE\n" + cid + "  1.0 KB  2026-12-06 12:00  " + status + "  t\n"), nil
		}
	}
	d := &AgyDriver{RunAgy: list("idle")}
	if busy, err := d.conversationBusy(context.Background(), "agy", cid); err != nil || busy {
		t.Fatalf("idle: busy=%v err=%v", busy, err)
	}
	d = &AgyDriver{RunAgy: list("active")}
	if busy, err := d.conversationBusy(context.Background(), "agy", cid); err != nil || !busy {
		t.Fatalf("active: busy=%v err=%v", busy, err)
	}
	// 列表命令失败（老版本）且没有锁文件 -> 查不到
	t.Setenv("HOME", t.TempDir())
	d = &AgyDriver{RunAgy: func(context.Context, string, ...string) ([]byte, error) { return nil, fmt.Errorf("unknown subcommand") }}
	if _, err := d.conversationBusy(context.Background(), "agy", cid); err == nil {
		t.Fatal("expected unknown when list fails and no lock file")
	}
	if _, err := d.conversationBusy(context.Background(), "agy", "../../etc/passwd"); err == nil {
		t.Fatal("bad id must be rejected")
	}
}

func TestAgyWakeSkipsBusyConversation(t *testing.T) {
	started := false
	start := func(context.Context, string, []string, string) error { started = true; return nil }
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }

	busy := &AgyDriver{AgyBin: "/fake/agy", StartWake: start, Logf: logf,
		BusyCheck: func(context.Context, string, string) (bool, error) { return true, nil }}
	res, err := busy.Wake(context.Background(), WakeRequest{ConversationID: "c-busy-0001", Prompt: "wake"})
	if err == nil || res.Started || started || !strings.Contains(res.Detail, "已在终端打开") {
		t.Fatalf("busy conversation must not be woken: res=%+v err=%v started=%v", res, err, started)
	}
	unknown := &AgyDriver{AgyBin: "/fake/agy", StartWake: start, Logf: logf,
		BusyCheck: func(context.Context, string, string) (bool, error) { return false, ErrAgyBusyUnknown }}
	res, err = unknown.Wake(context.Background(), WakeRequest{ConversationID: "c-unknown-01", Prompt: "wake"})
	if err == nil || res.Started || started || !strings.Contains(res.Detail, "查不到") {
		t.Fatalf("unknown busy state must not wake: res=%+v err=%v", res, err)
	}
	if len(logs) != 2 {
		t.Fatalf("expected 2 log lines, got %v", logs)
	}
}

func TestParseAgyUsageJSON(t *testing.T) {
	raw := `{"conversation_id":"","status":"SUCCESS","response":"x","command":{"name":"usage","data":{"description":"d","groups":[
{"name":"Gemini Models","description":"m","buckets":[
 {"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.9914,"reset_time":"2026-12-13T04:04:29Z"},
 {"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.12,"reset_time":"2026-12-06T09:04:29Z"}]},
{"name":"Claude and GPT models","buckets":[
 {"id":"3p-weekly","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
 {"id":"3p-5h","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`
	now := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC)
	q, err := ParseAgyUsageJSON([]byte(raw), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Groups) != 2 || q.Groups[0].Name != "Gemini Models" || len(q.Groups[0].Buckets) != 2 || !q.CheckedAt.Equal(now) {
		t.Fatalf("unexpected quota: %+v", q)
	}
	b5 := q.Groups[0].Buckets[1]
	if b5.Window != "5h" || b5.Remaining != 0.12 || b5.ResetAt == nil || b5.ResetAt.Format(time.RFC3339) != "2026-12-06T09:04:29Z" {
		t.Fatalf("unexpected 5h bucket: %+v", b5)
	}
	for _, b := range q.Groups[1].Buckets {
		if b.ResetAt != nil {
			t.Fatalf("1970 reset_time must be treated as not started: %+v", b)
		}
	}
	if _, err := ParseAgyUsageJSON([]byte(`{"status":"ERROR"}`), now); err == nil {
		t.Fatal("expected error status to fail")
	}
	if _, err := ParseAgyUsageJSON([]byte(`not json`), now); err == nil {
		t.Fatal("expected parse error")
	}
}

// R-667：组说明里的模型列表与 agy 设置里的默认模型。
func TestAgyGroupModelsAndDefault(t *testing.T) {
	got := parseAgyGroupModels("Models within this group: Gemini 4 Neon, Gemini 4 Carbon, Orchestrator (Neon)")
	if len(got) != 3 || got[0] != "Gemini 4 Neon" || got[2] != "Orchestrator (Neon)" {
		t.Fatalf("unexpected models: %v", got)
	}
	if parseAgyGroupModels("m") != nil {
		t.Fatal("no marker should yield nil")
	}
	home := t.TempDir()
	if readAgyDefaultModel(home) != "" {
		t.Fatal("missing settings should yield empty")
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"model":" Gemini 4 Neon (High) "}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := readAgyDefaultModel(home); m != "Gemini 4 Neon (High)" {
		t.Fatalf("unexpected default model %q", m)
	}
}

func TestFetchAgyQuotaVersionGate(t *testing.T) {
	d := &AgyDriver{AgyBin: "/fake/agy", RunAgy: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "--version" {
			return []byte("1.5.21\n"), nil
		}
		t.Fatalf("usage must not run on old agy: %v", args)
		return nil, nil
	}}
	if _, err := d.FetchAgyQuota(context.Background()); err == nil || !strings.Contains(err.Error(), "1.5.21") {
		t.Fatalf("expected unavailable error, got %v", err)
	}
}
