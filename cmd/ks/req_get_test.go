package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/mcpserver"
)

func TestReqGetViewsAndCompat(t *testing.T) {
	sample := map[string]any{
		"id":                "01CLI-REQ-1",
		"code":              "R-77",
		"title":             "战斗音效池复用",
		"detail":            "将高频受击音效改为对象池复用，避免同帧创建过多音频实例。",
		"acceptance":        "1. 连续触发 50 次受击无爆音\n2. 退出战斗场景释放全部池对象",
		"status":            "in_progress",
		"priority":          "P1",
		"project_name":      "rollcall",
		"plan_code":         "P-5",
		"stage_seq":         1,
		"stage_title":       "性能优化",
		"next_actor":        "agent",
		"pending_decisions": 1,
		"doc_link":          "docs/audio-pool.md",
		"sessions":          []string{"claude:11112222-3333-4444-5555-666677778888"},
		"files": []map[string]any{
			{"id": "f-1", "name": "wave.png", "mime": "image/png", "size": 10240},
		},
		"evidence": []map[string]any{
			{"id": "ev-1", "kind": "test", "summary": "已作废测试正文不应出现在 work 视图", "voided": true},
		},
		"feedback": []map[string]any{
			{"code": "D-82", "kind": "feedback", "answer": "请补压测峰值内存数据", "answer_files": []map[string]any{{"id": "f-2", "name": "mem.png", "mime": "image/png", "size": 2048}}},
			{"code": "D-81", "kind": "comment", "from_role": "dev", "by_title": "音频重构", "assigned_by": "claude:11112222-3333", "answer": "已完成对象池基础实现"},
			{"code": "D-80", "kind": "comment", "from_role": "pm", "answer": "注意兼容低端设备"},
			{"code": "D-79", "kind": "comment", "from_role": "dev", "answer": "较早的第三条留言不应出现在 work 视图"},
		},
	}
	rawSample, _ := json.Marshal(sample)

	var reqCalls, fileCalls, commitsCalls int
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent/requirements/R-77", func(w http.ResponseWriter, r *http.Request) {
		reqCalls++
		_, _ = w.Write(rawSample)
	})
	mux.HandleFunc("GET /agent/requirements/R-77/commits", func(w http.ResponseWriter, r *http.Request) {
		commitsCalls++
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})
	mux.HandleFunc("GET /agent/files/", func(w http.ResponseWriter, r *http.Request) {
		fileCalls++
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("png"))
	})
	startRelayFakeDaemon(t, mux)

	wantStatus, err := mcpserver.FormatReqView(rawSample, mcpserver.ReqViewStatus)
	if err != nil {
		t.Fatal(err)
	}
	wantWork, err := mcpserver.FormatReqView(rawSample, mcpserver.ReqViewWork)
	if err != nil {
		t.Fatal(err)
	}

	// 1. --view status（参数在编号前 / 后均支持）：与 MCP 完全一致，零附件下载、零 commits 请求
	for _, args := range [][]string{
		{"get", "R-77", "--view", "status"},
		{"get", "--view", "status", "R-77"},
	} {
		out, err := captureStdout(t, func() error { return runReq(args) })
		if err != nil {
			t.Fatalf("runReq(%v) 失败：%v", args, err)
		}
		if strings.TrimSpace(out) != wantStatus {
			t.Fatalf("CLI status 与 MCP 不一致：\ngot:  %q\nwant: %q", strings.TrimSpace(out), wantStatus)
		}
	}
	if fileCalls != 0 || commitsCalls != 0 {
		t.Fatalf("CLI status 视图不应下载附件或查提交：file=%d commits=%d", fileCalls, commitsCalls)
	}

	// 2. --view work（参数前后均支持）：与 MCP 完全一致，零附件下载、零 commits 请求
	for _, args := range [][]string{
		{"get", "R-77", "--view", "work"},
		{"get", "--view", "work", "R-77"},
	} {
		out, err := captureStdout(t, func() error { return runReq(args) })
		if err != nil {
			t.Fatalf("runReq(%v) 失败：%v", args, err)
		}
		if strings.TrimSpace(out) != wantWork {
			t.Fatalf("CLI work 与 MCP 不一致：\ngot:\n%s\nwant:\n%s", strings.TrimSpace(out), wantWork)
		}
	}
	if fileCalls != 0 || commitsCalls != 0 {
		t.Fatalf("CLI work 视图不应下载附件或查提交：file=%d commits=%d", fileCalls, commitsCalls)
	}

	// 3. 未知 view、显式空 --view、多余位置参数、无关选项：全部明确报错且零请求，不回退全量 JSON
	callsBefore := reqCalls
	for _, args := range [][]string{
		{"get", "R-77", "--view", "invalid"},
		{"get", "R-77", "--view", ""},
		{"get", "R-77", "status"},
		{"get", "R-77", "--active"},
		{"get", "R-77", "--json"},
		{"get"},
	} {
		if err := runReq(args); err == nil {
			t.Fatalf("runReq(%v) 应报错", args)
		}
	}
	if reqCalls != callsBefore || fileCalls != 0 {
		t.Fatalf("错误参数不应发出请求：reqDelta=%d file=%d", reqCalls-callsBefore, fileCalls)
	}

	// 4. 不传 --view：保持原完整 JSON 与附件本地化（path 写入）
	outFull, err := captureStdout(t, func() error { return runReq([]string{"get", "R-77"}) })
	if err != nil {
		t.Fatalf("默认 ks req get 失败：%v", err)
	}
	if fileCalls != 2 {
		t.Fatalf("默认 ks req get 应本地化 2 个用户附件，实际下载 %d 次", fileCalls)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(outFull), &parsed); err != nil {
		t.Fatalf("默认 ks req get 应输出合法完整 JSON：%v\n%s", err, outFull)
	}
	if parsed["id"] != "01CLI-REQ-1" || parsed["code"] != "R-77" {
		t.Fatalf("默认 JSON 字段缺失：%v", parsed)
	}
	files, _ := parsed["files"].([]any)
	if len(files) != 1 || files[0].(map[string]any)["path"] == "" {
		t.Fatalf("默认 ks req get 应写入附件本地路径 path：%v", parsed["files"])
	}
}
