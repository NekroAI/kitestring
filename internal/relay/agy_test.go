package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestAgyDriverSpawnSuccess(t *testing.T) {
	var paths []string
	var gotCSRF, gotProto string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		gotCSRF = r.Header.Get("x-antigravity-csrf-token")
		gotProto = r.Header.Get("Connect-Protocol-Version")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"conversation":{"id":"deadbeef-1111-2222-3333-444444444444","annotations":{"title":"主线研发 · 接班 #1"}}}`))
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	drv := &AgyDriver{
		Getenv: func(k string) string {
			switch k {
			case AgyLSSpawnEnv:
				return "1"
			case "ANTIGRAVITY_LS_ADDRESS":
				return addr
			case "ANTIGRAVITY_CSRF_TOKEN":
				return "csrf-xyz"
			case "ANTIGRAVITY_PROJECT_ID":
				return "proj-abc"
			case "ANTIGRAVITY_ENVIRONMENT_ID":
				return "env-default"
			}
			return ""
		},
	}

	res, err := drv.Spawn(context.Background(), SpawnRequest{
		HandoffCode: "H-1",
		FromSession: "agy:old-1",
		Title:       "主线研发 · 接班 #1",
		Model:       "gemini-4-neon-high",
		Prompt:      "请运行 ks takeover --handoff H-1",
		RelaySeq:    1,
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	if !res.Supported || res.ConversationID != "deadbeef-1111-2222-3333-444444444444" || res.Title != "主线研发 · 接班 #1" {
		t.Fatalf("unexpected SpawnResult: %+v", res)
	}
	if len(paths) != 1 || paths[0] != "/product.v1.ConversationService/CreateConversation" || gotCSRF != "csrf-xyz" || gotProto != "1" {
		t.Fatalf("unexpected request metadata: paths=%v csrf=%q proto=%q", paths, gotCSRF, gotProto)
	}
	if gotBody["projectId"] != "proj-abc" || gotBody["environmentId"] != "env-default" || gotBody["model"] != "gemini-4-neon-high" || gotBody["title"] != "主线研发 · 接班 #1" {
		t.Fatalf("unexpected CreateConversation body: %+v", gotBody)
	}
	prompts, _ := gotBody["prompt"].([]any)
	if len(prompts) != 1 {
		t.Fatalf("expected 1 prompt item, got %+v", gotBody["prompt"])
	}
}

func TestAgyDriverSpawnFallbackProjectFromGetConversationAndRenameTitle(t *testing.T) {
	var paths []string
	var getBody, createBody, updateBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/product.v1.ConversationService/GetConversation":
			_ = json.NewDecoder(r.Body).Decode(&getBody)
			_, _ = w.Write([]byte(`{"id":"old-conv-1","metadata":{"projectId":"proj-from-caller","environmentId":"env-from-caller"},"annotations":{"title":"原会话","conversationGroupId":"grp-42"}}`))
		case "/product.v1.ConversationService/CreateConversation":
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			// 模拟 CreateConversation 响应未写入 annotations.title
			_, _ = w.Write([]byte(`{"conversation":{"id":"new-conv-9","metadata":{"projectId":"proj-from-caller"},"annotations":{}}}`))
		case "/product.v1.ConversationService/UpdateConversation":
			_ = json.NewDecoder(r.Body).Decode(&updateBody)
			_, _ = w.Write([]byte(`{"id":"new-conv-9","annotations":{"title":"纸鸢主调度 · 接班 #1","conversationGroupId":"grp-42"}}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	drv := &AgyDriver{
		Getenv: func(k string) string {
			switch k {
			case AgyLSSpawnEnv:
				return "1"
			case "ANTIGRAVITY_LS_ADDRESS":
				return addr
			case "ANTIGRAVITY_CSRF_TOKEN":
				return "csrf-fallback"
			case "ANTIGRAVITY_CONVERSATION_ID":
				return "old-conv-1"
			}
			return ""
		},
	}

	res, err := drv.Spawn(context.Background(), SpawnRequest{
		HandoffCode: "H-7",
		FromSession: "agy:old-conv-1",
		Title:       "纸鸢主调度 · 接班 #1",
		Model:       "gemini-4-neon-high",
		Prompt:      "请运行 ks takeover --handoff H-7",
		RelaySeq:    1,
	})
	if err != nil {
		t.Fatalf("Spawn failed: %v", err)
	}
	if !res.Supported || res.ConversationID != "new-conv-9" || res.Title != "纸鸢主调度 · 接班 #1" {
		t.Fatalf("unexpected SpawnResult: %+v", res)
	}
	if len(paths) != 3 ||
		paths[0] != "/product.v1.ConversationService/GetConversation" ||
		paths[1] != "/product.v1.ConversationService/CreateConversation" ||
		paths[2] != "/product.v1.ConversationService/UpdateConversation" {
		t.Fatalf("unexpected call sequence: %v", paths)
	}
	if getBody["conversationId"] != "old-conv-1" {
		t.Fatalf("unexpected GetConversation body: %+v", getBody)
	}
	if createBody["projectId"] != "proj-from-caller" || createBody["environmentId"] != "env-from-caller" || createBody["title"] != "纸鸢主调度 · 接班 #1" {
		t.Fatalf("unexpected CreateConversation body: %+v", createBody)
	}
	if updateBody["conversationId"] != "new-conv-9" {
		t.Fatalf("unexpected UpdateConversation body: %+v", updateBody)
	}
	ann, _ := updateBody["annotations"].(map[string]any)
	if ann["title"] != "纸鸢主调度 · 接班 #1" || ann["conversationGroupId"] != "grp-42" {
		t.Fatalf("unexpected UpdateConversation annotations: %+v", ann)
	}
}

func TestAgyDriverSpawnRenameFailureDegradesGracefully(t *testing.T) {
	updateCalled := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/product.v1.ConversationService/CreateConversation":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"conversation":{"id":"new-conv-10","annotations":{}}}`))
		case "/product.v1.ConversationService/UpdateConversation":
			updateCalled = true
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`internal error`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	t.Setenv(AgyLSSpawnEnv, "1")
	drv := &AgyDriver{
		LSAddress: strings.TrimPrefix(srv.URL, "http://"),
		CSRFToken: "csrf-ok",
		ProjectID: "default-cli-project",
	}
	res, err := drv.Spawn(context.Background(), SpawnRequest{
		HandoffCode: "H-8",
		Title:       "纸鸢主调度 · 接班 #2",
		Prompt:      "请运行 ks takeover --handoff H-8",
	})
	if err != nil {
		t.Fatalf("UpdateConversation failure should degrade gracefully, got err: %v", err)
	}
	if !updateCalled {
		t.Fatal("expected fallback UpdateConversation call when CreateConversation omits annotations.title")
	}
	if !res.Supported || res.ConversationID != "new-conv-10" || res.Title != "纸鸢主调度 · 接班 #2" {
		t.Fatalf("unexpected degraded SpawnResult: %+v", res)
	}
}

func TestAgyDriverGracefulDegradationWithoutLS(t *testing.T) {
	// agy 不可用（版本读不到）时退回原路径；原路径也没有 LS 环境时降级为手动接力。
	var logs []string
	drv := &AgyDriver{
		Getenv: func(string) string { return "" },
		AgyBin: filepath.Join(t.TempDir(), "no-such-agy"),
		Logf:   func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) },
	}
	res, err := drv.Spawn(context.Background(), SpawnRequest{HandoffCode: "H-2"})
	if len(logs) == 0 || !strings.Contains(logs[0], "退回 LS 内部接口") {
		t.Fatalf("expected fallback log, got %v", logs)
	}
	if err != nil {
		t.Fatalf("missing LS env should degrade gracefully without error, got: %v", err)
	}
	if res.Supported || !strings.Contains(res.DegradedReason, "ks takeover --handoff H-2") {
		t.Fatalf("unexpected degraded result: %+v", res)
	}
}

func TestFallbackDrivers(t *testing.T) {
	for _, tool := range []string{protocol.ToolClaude, protocol.ToolCodex, protocol.ToolDSH} {
		drv := ForTool(tool)
		if drv.SupportsAutoSpawn() {
			t.Fatalf("%s should not claim auto spawn support", tool)
		}
		res, err := drv.Spawn(context.Background(), SpawnRequest{HandoffCode: "H-3"})
		if err != nil || res.Supported || !strings.Contains(res.DegradedReason, "H-3") {
			t.Fatalf("%s fallback unexpected: res=%+v err=%v", tool, res, err)
		}
	}
}

func TestAgyDriverSpawnPromptDoingBranches(t *testing.T) {
	runSpawn := func(t *testing.T, req SpawnRequest) string {
		t.Helper()
		var gotPrompt string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if prompts, ok := body["prompt"].([]any); ok && len(prompts) > 0 {
				if item, ok := prompts[0].(map[string]any); ok {
					gotPrompt, _ = item["text"].(string)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"conversation":{"id":"conv-r469","annotations":{"title":"开发 · 接班 #1"}}}`))
		}))
		defer srv.Close()

		t.Setenv(AgyLSSpawnEnv, "1")
		drv := &AgyDriver{
			LSAddress: strings.TrimPrefix(srv.URL, "http://"),
			CSRFToken: "csrf-r469",
			ProjectID: "proj-r469",
		}
		res, err := drv.Spawn(context.Background(), req)
		if err != nil || !res.Supported {
			t.Fatalf("Spawn failed: res=%+v err=%v", res, err)
		}
		return gotPrompt
	}

	t.Run("doing_with_req_code", func(t *testing.T) {
		got := runSpawn(t, SpawnRequest{
			HandoffCode: "H-11",
			Title:       "开发 · 接班 #1",
			Prompt:      "请运行 ks takeover --handoff H-11",
			Doing:       "正在实现 R-466 换班续做逻辑，分支 feat/r466",
		})
		for _, want := range []string{"ks takeover --handoff H-11", "R-466", "正在实现 R-466 换班续做逻辑", "不要停在待命状态"} {
			if !strings.Contains(got, want) {
				t.Fatalf("spawn prompt missing %q, got:\n%s", want, got)
			}
		}
		if strings.Contains(got, "ks wait") {
			t.Fatalf("spawn prompt with doing must not offer ks wait standby, got:\n%s", got)
		}
	})

	t.Run("doing_without_req_code", func(t *testing.T) {
		got := runSpawn(t, SpawnRequest{
			HandoffCode: "H-12",
			Title:       "开发 · 接班 #1",
			Prompt:      "请运行 ks takeover --handoff H-12",
			Doing:       "修复编译超时并复跑单测",
		})
		for _, want := range []string{"doing：修复编译超时并复跑单测", "先继续推进上述事项", "不要停在待命状态"} {
			if !strings.Contains(got, want) {
				t.Fatalf("spawn prompt missing %q, got:\n%s", want, got)
			}
		}
		if strings.Contains(got, "ks wait") {
			t.Fatalf("spawn prompt with doing must not offer ks wait standby, got:\n%s", got)
		}
	})

	t.Run("doing_strips_legacy_standby_clause", func(t *testing.T) {
		legacy := "你是「开发 · 接班 #1」的接班会话（定向交接单 H-13）。请立即执行以下命令完成接棒：\n```bash\nks takeover --handoff H-13\n```\n2. 顺着交接内容无缝继续推进工作；若当前无待立即执行的动作，按你的身份规则挂起 ks wait 待命。"
		got := runSpawn(t, SpawnRequest{
			HandoffCode: "H-13",
			Title:       "开发 · 接班 #1",
			Prompt:      legacy,
			Doing:       "继续做 R-466",
		})
		if !protocol.IsRelaySpawnPrompt(got) {
			t.Fatalf("enriched prompt must still match IsRelaySpawnPrompt, got:\n%s", got)
		}
		if strings.Contains(got, "ks wait") || strings.Contains(got, "若当前无待立即执行的动作") {
			t.Fatalf("legacy standby clause must be stripped when doing is non-empty, got:\n%s", got)
		}
		if !strings.Contains(got, "R-466") || !strings.Contains(got, "继续做 R-466") {
			t.Fatalf("enriched prompt must name R-466 and doing, got:\n%s", got)
		}
	})

	t.Run("doing_already_covered_no_duplication", func(t *testing.T) {
		already := "你是「开发 · 接班 #1」的接班会话（定向交接单 H-14）。\n待继续需求：R-466\n交接进度（doing）：继续做 R-466\n2. 立即在本轮继续推进 R-466（doing：继续做 R-466），先动手执行下一步动作，不要停在待命状态。"
		got := runSpawn(t, SpawnRequest{
			HandoffCode: "H-14",
			Title:       "开发 · 接班 #1",
			Prompt:      already,
			Doing:       "继续做 R-466",
		})
		if got != already {
			t.Fatalf("expected prompt already covering doing to remain unchanged, got:\n%s", got)
		}
	})

	t.Run("doing_empty_preserves_standby_prompt", func(t *testing.T) {
		emptyPrompt := "请运行 ks takeover --handoff H-15；本次交接未填写进行中事项（doing 为空），确认后挂起 ks wait 待命。"
		got := runSpawn(t, SpawnRequest{
			HandoffCode: "H-15",
			Title:       "开发 · 接班 #1",
			Prompt:      emptyPrompt,
			Doing:       "",
		})
		if got != emptyPrompt {
			t.Fatalf("empty doing should keep original standby prompt unchanged, got:\n%s", got)
		}
	})
}

func TestAgyDriverWakeAndFallback(t *testing.T) {
	if !SupportsWakeIdle(protocol.ToolAgy) {
		t.Fatal("agy driver must support waking idle sessions")
	}
	for _, tool := range []string{protocol.ToolClaude, protocol.ToolCodex, protocol.ToolDSH} {
		if SupportsWakeIdle(tool) {
			t.Fatalf("%s driver must not claim wake-idle support", tool)
		}
		res, err := ForTool(tool).Wake(context.Background(), WakeRequest{
			SessionKey:     tool + ":s1",
			ConversationID: "s1",
			Prompt:         "relay now",
		})
		if err != nil || res.Supported || res.Started {
			t.Fatalf("%s fallback wake unexpected: res=%+v err=%v", tool, res, err)
		}
	}

	// 验证参数构造（--conversation= / --print=）与从 SessionKey 推导 ConversationID
	var gotBin, gotCwd string
	var gotArgs []string
	drv := &AgyDriver{
		AgyBin:    "/fake/bin/agy",
		BusyCheck: idleBusyCheck,
		StartWake: func(_ context.Context, bin string, args []string, cwd string) error {
			gotBin, gotArgs, gotCwd = bin, append([]string(nil), args...), cwd
			return nil
		},
	}
	res, err := drv.Wake(context.Background(), WakeRequest{
		SessionKey: "agy:11111111-2222-3333-4444-555555555555",
		Cwd:        "/repo/kitestring",
		Prompt:     "[Kitestring 换班唤醒] --fresh 请换班",
		AuthCode:   "RA-7",
	})
	if err != nil || !res.Supported || !res.Started {
		t.Fatalf("expected wake started, got res=%+v err=%v", res, err)
	}
	if gotBin != "/fake/bin/agy" || gotCwd != "/repo/kitestring" {
		t.Fatalf("unexpected bin/cwd: bin=%q cwd=%q", gotBin, gotCwd)
	}
	wantArgs := []string{
		"--conversation=11111111-2222-3333-4444-555555555555",
		"--print=[Kitestring 换班唤醒] --fresh 请换班",
		"--dangerously-skip-permissions",
		"--output-format=stream-json",
	}
	if len(gotArgs) != len(wantArgs) {
		t.Fatalf("unexpected wake args len: got=%#v want=%#v", gotArgs, wantArgs)
	}
	for i := range wantArgs {
		if gotArgs[i] != wantArgs[i] {
			t.Fatalf("wake arg[%d]: got=%q want=%q", i, gotArgs[i], wantArgs[i])
		}
	}

	// 回调报错时透传失败
	failDrv := &AgyDriver{
		AgyBin:    "/fake/bin/agy",
		BusyCheck: idleBusyCheck,
		StartWake: func(_ context.Context, _ string, _ []string, _ string) error {
			return errors.New("boom")
		},
	}
	if fres, ferr := failDrv.Wake(context.Background(), WakeRequest{ConversationID: "c1", Prompt: "wake"}); ferr == nil || fres.Started {
		t.Fatalf("expected wake error propagated, got res=%+v err=%v", fres, ferr)
	}

	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()

	// 1. 收到 stream-json 非错误轮次事件 -> 立刻确认 Started=true，并返回 Done 通道跟踪后台进程结束
	streamOKScript := filepath.Join(dir, "fake-agy-stream-ok")
	if err := os.WriteFile(streamOKScript, []byte("#!/bin/sh\necho '{\"event\":\"turn_start\",\"conversation_id\":\"cid-stream\"}'\nsleep 0.4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	realStreamOK := &AgyDriver{AgyBin: streamOKScript, BusyCheck: idleBusyCheck, WakeConfirmWait: 2 * time.Second}
	start := time.Now()
	rOK, err := realStreamOK.Wake(context.Background(), WakeRequest{ConversationID: "cid-stream", Cwd: dir, Prompt: "wake ok"})
	if err != nil || !rOK.Started || rOK.Done == nil {
		t.Fatalf("expected stream-json wake ok with Done channel, got res=%+v err=%v", rOK, err)
	}
	if time.Since(start) > 350*time.Millisecond {
		t.Fatalf("wake should return promptly on real stream-json signal, took %v", time.Since(start))
	}
	<-rOK.Done

	// 2. 收到外部 Confirmed 真实 hook 信号 -> 立刻确认 Started=true
	hookScript := filepath.Join(dir, "fake-agy-hook")
	if err := os.WriteFile(hookScript, []byte("#!/bin/sh\nsleep 0.4\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	confirmed := make(chan struct{}, 1)
	go func() {
		time.Sleep(60 * time.Millisecond)
		confirmed <- struct{}{}
	}()
	realHook := &AgyDriver{AgyBin: hookScript, BusyCheck: idleBusyCheck, WakeConfirmWait: 2 * time.Second}
	rHook, err := realHook.Wake(context.Background(), WakeRequest{ConversationID: "cid-hook", Cwd: dir, Prompt: "wake hook", Confirmed: confirmed})
	if err != nil || !rHook.Started || rHook.Done == nil {
		t.Fatalf("expected hook-confirmed wake ok, got res=%+v err=%v", rHook, err)
	}
	<-rHook.Done

	// 3. 慢退出错误（如 conversation not found 在 450ms 后返回非零退出码与 ERROR JSON）-> 绝不误判为 Started=true
	slowBadScript := filepath.Join(dir, "fake-agy-slow-bad")
	if err := os.WriteFile(slowBadScript, []byte("#!/bin/sh\nsleep 0.45\necho 'error: conversation \"cid-bad\" not found' >&2\necho '{\"event\":\"result\",\"result\":{\"status\":\"ERROR\",\"error\":\"conversation not found\"}}'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	realBad := &AgyDriver{AgyBin: slowBadScript, BusyCheck: idleBusyCheck, WakeConfirmWait: 2 * time.Second}
	rBad, err := realBad.Wake(context.Background(), WakeRequest{ConversationID: "cid-bad", Cwd: dir, Prompt: "wake bad"})
	if err == nil || rBad.Started || !strings.Contains(rBad.Detail, "conversation not found") {
		t.Fatalf("expected slow-exit failure with error detail, got res=%+v err=%v", rBad, err)
	}

	// 4. 卡死无信号超时 -> 取消子进程并返回 Started=false（不盲判成功）
	hungScript := filepath.Join(dir, "fake-agy-hung")
	if err := os.WriteFile(hungScript, []byte("#!/bin/sh\nsleep 10\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	realHung := &AgyDriver{AgyBin: hungScript, BusyCheck: idleBusyCheck, WakeConfirmWait: 200 * time.Millisecond}
	rHung, err := realHung.Wake(context.Background(), WakeRequest{ConversationID: "cid-hung", Cwd: dir, Prompt: "wake hung"})
	if err == nil || rHung.Started || !strings.Contains(rHung.Detail, "超时") {
		t.Fatalf("expected hung wake without real signal to fail on timeout, got res=%+v err=%v", rHung, err)
	}
}

func idleBusyCheck(context.Context, string, string) (bool, error) { return false, nil }
