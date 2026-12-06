package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// R-643 复现测试 1：在 agy 进程树内运行 ks role dev，即使环境继承了外层主调度的 CLAUDE_CODE_SESSION_ID，
// 也只能识别为当前 agy 会话（或识别失败），绝不能改到外层 claude 主调度身上。
func TestRunRole_AgyHostDoesNotHijackClaudeSession(t *testing.T) {
	var gotRoleBody map[string]any
	var sawAgyCID string

	mux := http.NewServeMux()
	mux.HandleFunc("GET /session", func(w http.ResponseWriter, r *http.Request) {
		sawAgyCID = r.URL.Query().Get("agy_cid")
		// 模拟 daemon 沿父进程树看到宿主是 agy，但尚未登记实例（例如新会话首条命令或测试清理后刚连上正式 daemon）
		if sawAgyCID != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session_key": "agy:" + sawAgyCID,
				"host_tool":   "agy",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session_key": "",
			"host_tool":   "agy",
		})
	})
	mux.HandleFunc("POST /agent/sessions/role", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotRoleBody)
		_ = json.NewEncoder(w).Encode(map[string]any{"label": "Dev", "prompt": "ok"})
	})
	startRelayFakeDaemon(t, mux)

	t.Setenv("DSH_KITESTRING_SESSION", "")
	t.Setenv("DSH_SESSION_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "337ce623-9377-45a3-b25e-5ef73691010a")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "1deea448-311d-40b1-8b4c-178a78edb410")

	if err := runRole([]string{"dev"}); err != nil {
		t.Fatalf("runRole(dev) failed: %v", err)
	}
	if sawAgyCID != "1deea448-311d-40b1-8b4c-178a78edb410" {
		t.Fatalf("即使存在 CLAUDE_CODE_SESSION_ID 也应把 agy_cid 传给 daemon 判定，实际 agy_cid=%q", sawAgyCID)
	}
	if gotRoleBody["session_key"] != "agy:1deea448-311d-40b1-8b4c-178a78edb410" {
		t.Fatalf("在 agy 会话里运行 ks role dev 误改了别的会话：got=%v", gotRoleBody["session_key"])
	}

	// 若 ANTIGRAVITY_CONVERSATION_ID 为空，但 daemon 判定宿主工具是 agy，绝不能退回 CLAUDE_CODE_SESSION_ID
	gotRoleBody = nil
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	if err := runRole([]string{"dev"}); err == nil {
		t.Fatalf("宿主工具为 agy 且认不出 agy 会话时应报错，不应退回 claude 会话（发出了 %+v）", gotRoleBody)
	}
	if gotRoleBody != nil {
		t.Fatalf("不应向 Hub 发送修改外层 claude 身份的请求：%v", gotRoleBody)
	}
}

// R-643 复现测试 2：一个会话运行 ks role（及 ks takeover --handoff）只能改自己的身份，
// 传入 --session 指向别的会话时必须在 CLI 侧直接拒绝。
func TestRunRoleAndTakeover_RejectsSpoofingOtherSession(t *testing.T) {
	roleCalled := false
	takeoverCalled := false
	mux := http.NewServeMux()
	mux.HandleFunc("GET /session", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session_key": "agy:dev-self",
			"host_tool":   "agy",
		})
	})
	mux.HandleFunc("POST /agent/sessions/role", func(w http.ResponseWriter, r *http.Request) {
		roleCalled = true
		_ = json.NewEncoder(w).Encode(map[string]any{"label": "Dev", "prompt": "ok"})
	})
	mux.HandleFunc("POST /agent/relay/H-1/takeover", func(w http.ResponseWriter, r *http.Request) {
		takeoverCalled = true
		_ = json.NewEncoder(w).Encode(map[string]any{"prompt": "ok"})
	})
	startRelayFakeDaemon(t, mux)

	t.Setenv("DSH_KITESTRING_SESSION", "")
	t.Setenv("DSH_SESSION_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "dev-self")

	if err := runRole([]string{"dev", "--session", "claude:337ce623-9377-45a3-b25e-5ef73691010a"}); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("ks role 传其他会话的 --session 应被拒绝，得到 err=%v", err)
	}
	if roleCalled {
		t.Fatal("ks role 冒用其他会话时不应发出 HTTP 请求")
	}

	if err := runTakeover([]string{"--handoff", "H-1", "--session", "claude:337ce623-9377-45a3-b25e-5ef73691010a"}); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("ks takeover --handoff 传其他会话的 --session 应被拒绝，得到 err=%v", err)
	}
	if takeoverCalled {
		t.Fatal("ks takeover --handoff 冒用其他会话时不应发出 HTTP 请求")
	}
}
