package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestReqListScopeAndActive(t *testing.T) {
	var listCalls int
	var gotQuery url.Values
	var sessionResp map[string]any

	mux := http.NewServeMux()
	mux.HandleFunc("GET /session", func(w http.ResponseWriter, r *http.Request) {
		if sessionResp == nil {
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		_ = json.NewEncoder(w).Encode(sessionResp)
	})
	mux.HandleFunc("GET /agent/requirements", func(w http.ResponseWriter, r *http.Request) {
		listCalls++
		gotQuery = r.URL.Query()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"requirements": []map[string]any{
				{
					"code":         "R-10",
					"title":        "战斗主循环",
					"detail":       "完整说明只在 json 中输出",
					"status":       "in_progress",
					"priority":     "P1",
					"project_name": "proj-game",
				},
				{
					"code":         "R-11",
					"title":        "待验收界面",
					"status":       "review",
					"priority":     "P2",
					"project_name": "proj-game",
				},
			},
			"statuses": []string{"draft", "ready", "in_progress", "blocked", "review", "done", "shelved"},
		})
	})
	startRelayFakeDaemon(t, mux)

	// 1. 无法识别会话且未传 --all：明确报错，不发出全库请求
	if err := runReq([]string{"list"}); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("无会话应报错并提示 --all，got: %v", err)
	}
	if listCalls != 0 {
		t.Fatalf("无会话不应发出 /agent/requirements 请求，实际 %d 次", listCalls)
	}

	// 2. 显式传空 --session "" 且未传 --all：报错，不回退全库
	if err := runReq([]string{"list", "--session", ""}); err == nil || !strings.Contains(err.Error(), "--session") {
		t.Fatalf("空 --session 应报错，got: %v", err)
	}
	if listCalls != 0 {
		t.Fatalf("空 --session 不应发出请求，实际 %d 次", listCalls)
	}

	// 3. 在 agy / codex 宿主中，即使继承了外层 CLAUDE_CODE_SESSION_ID，也不能借用外层 claude 会话
	t.Setenv("CLAUDE_CODE_SESSION_ID", "outer-claude-1")
	sessionResp = map[string]any{"session_key": "", "host_tool": "agy"}
	if err := runReq([]string{"list"}); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("agy 宿主未识别到 agy 会话时不应借用外层 claude，got: %v", err)
	}
	if listCalls != 0 {
		t.Fatalf("宿主隔离失败时不应发出请求，实际 %d 次", listCalls)
	}

	sessionResp = map[string]any{"session_key": "", "host_tool": "codex"}
	if err := runReq([]string{"list"}); err == nil || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("codex 宿主未识别到 codex 会话时不应借用外层 claude，got: %v", err)
	}
	if listCalls != 0 {
		t.Fatalf("codex 宿主隔离失败时不应发出请求，实际 %d 次", listCalls)
	}

	// 4. daemon 按 ppid 确定性识别出 codex 会话：成功带上 codex session_key
	sessionResp = map[string]any{"session_key": "codex:thread-1", "host_tool": "codex"}
	out, err := captureStdout(t, func() error {
		return runReq([]string{"list"})
	})
	if err != nil {
		t.Fatalf("codex 会话 list 失败：%v", err)
	}
	if gotQuery.Get("session_key") != "codex:thread-1" || gotQuery.Get("all") != "" {
		t.Fatalf("应使用识别出的 codex 会话，query=%v", gotQuery)
	}
	if !strings.Contains(out, "R-10 [进行中] P1 战斗主循环") {
		t.Fatalf("输出格式不对：\n%s", out)
	}

	// 5. 显式 --session 优先于自动识别
	if _, err := captureStdout(t, func() error {
		return runReq([]string{"list", "--session", "claude:explicit-1"})
	}); err != nil {
		t.Fatalf("显式 --session 失败：%v", err)
	}
	if gotQuery.Get("session_key") != "claude:explicit-1" {
		t.Fatalf("显式 --session 应优先，query=%v", gotQuery)
	}

	// 6. 无会话但显式 --all：允许跨项目查询
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	sessionResp = map[string]any{}
	outAll, err := captureStdout(t, func() error {
		return runReq([]string{"list", "--all"})
	})
	if err != nil {
		t.Fatalf("无会话加 --all 应成功：%v", err)
	}
	if gotQuery.Get("all") != "true" || gotQuery.Get("session_key") != "" {
		t.Fatalf("--all 请求参数不对：%v", gotQuery)
	}
	if !strings.Contains(outAll, "proj-game") {
		t.Fatalf("--all 应展示项目名：\n%s", outAll)
	}

	// 7. --active 复用现有 status 查询参数（ready, in_progress, blocked, review），保留原单行摘要
	outActive, err := captureStdout(t, func() error {
		return runReq([]string{"list", "--active", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("--active 失败：%v", err)
	}
	wantActive := "ready,in_progress,blocked,review"
	if gotQuery.Get("status") != wantActive || gotQuery.Get("session_key") != "claude:cli-1" {
		t.Fatalf("--active 查询参数不对：%v", gotQuery)
	}
	if strings.Contains(outActive, "完整说明只在 json 中输出") {
		t.Fatalf("--active 默认输出不应含正文：\n%s", outActive)
	}

	// 8. --active --json 保持原 JSON 合约（仅过滤行）
	outActiveJSON, err := captureStdout(t, func() error {
		return runReq([]string{"list", "--active", "--json", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("--active --json 失败：%v", err)
	}
	if gotQuery.Get("status") != wantActive {
		t.Fatalf("--active --json 查询参数不对：%v", gotQuery)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(outActiveJSON), &parsed); err != nil {
		t.Fatalf("--active --json 不是合法 JSON：%v", err)
	}
	if !strings.Contains(outActiveJSON, "完整说明只在 json 中输出") || parsed["statuses"] == nil {
		t.Fatalf("--active --json 应保留原 JSON 字段：\n%s", outActiveJSON)
	}

	// 9. --active 与 --status 同时传时明确报错且不发请求
	before := listCalls
	for _, args := range [][]string{
		{"list", "--active", "--status", "ready", "--session", "claude:cli-1"},
		{"list", "--active", "--status", "", "--session", "claude:cli-1"},
	} {
		if err := runReq(args); err == nil || !strings.Contains(err.Error(), "--active") || !strings.Contains(err.Error(), "--status") {
			t.Fatalf("%v 应因 --active/--status 互斥报错，got: %v", args, err)
		}
	}
	if listCalls != before {
		t.Fatalf("互斥参数错误后不应发出请求")
	}
}
