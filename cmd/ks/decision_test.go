package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/blocks"
)

func startFakeDaemonSock(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("KS_HOME", home)
	ln, err := net.Listen("unix", filepath.Join(home, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
}

func captureStdout(t *testing.T, fn func() error) (out string, runErr error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w

	var buf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&buf, r)
		done <- copyErr
	}()

	defer func() {
		os.Stdout = orig
		_ = w.Close()
		if copyErr := <-done; copyErr != nil && runErr == nil {
			runErr = copyErr
		}
		_ = r.Close()
		out = buf.String()
	}()

	runErr = fn()
	return "", runErr
}

func TestCLIDecisionGetAndList(t *testing.T) {
	var gotPath string
	var gotQuery url.Values
	startFakeDaemonSock(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		switch r.URL.Path {
		case "/agent/decisions/D-5256":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "dec-5256",
				"code":             "D-5256",
				"kind":             "decision",
				"status":           "delivered",
				"requirement_code": "R-431",
				"question":         "Stop hook 内联带出是否保留原文？",
				"options":          []string{"保留完整原文", "只给摘要"},
				"rec_option":       0,
				"recommendation":   "保留完整原文避免漏读",
				"answer":           "保留完整原文，消费后立即清空防死循环。",
				"answer_reason":    "直接可见最重要",
				"created_at":       "2026-12-01T16:20:00Z",
				"answered_at":      "2026-12-01T16:20:20Z",
				"delivered_at":     "2026-12-01T16:20:31Z",
				"delivered_turn":   "ks-wait",
			})
		case "/agent/decisions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"decisions": []map[string]any{
					{
						"id":               "dec-5280",
						"code":             "D-5280",
						"status":           "delivered",
						"requirement_code": "R-431",
						"question":         "需要支持 --json 输出吗？",
						"answer":           "支持",
						"created_at":       "2026-12-01T16:34:00Z",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})

	// 1. ks decision get 可读输出
	out, err := captureStdout(t, func() error {
		return runDecision([]string{"get", "D-5256", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks decision get 失败：%v", err)
	}
	if gotPath != "/agent/decisions/D-5256" || gotQuery.Get("session_key") != "claude:cli-1" {
		t.Fatalf("请求不对：path=%s query=%v", gotPath, gotQuery)
	}
	for _, want := range []string{"D-5256 [已送达]", "R-431", "1. 保留完整原文［推荐］", "保留完整原文，消费后立即清空防死循环。", "答复附言：直接可见最重要", "ks-wait"} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q：\n%s", want, out)
		}
	}

	// 2. ks decision get --json
	jsonOut, err := captureStdout(t, func() error {
		return runDecision([]string{"get", "D-5256", "--json", "--session", "claude:cli-1"})
	})
	if err != nil || !strings.Contains(jsonOut, `"code": "D-5256"`) || !strings.Contains(jsonOut, `"delivered_turn": "ks-wait"`) {
		t.Fatalf("ks decision get --json 异常：err=%v out=%s", err, jsonOut)
	}

	// 3. ks decision list 带过滤参数
	listOut, err := captureStdout(t, func() error {
		return runDecision([]string{"list", "--status", "delivered", "--req", "R-431", "--limit", "5", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks decision list 失败：%v", err)
	}
	if gotPath != "/agent/decisions" || gotQuery.Get("session_key") != "claude:cli-1" || gotQuery.Get("status") != "delivered" || gotQuery.Get("requirement") != "R-431" || gotQuery.Get("limit") != "5" {
		t.Fatalf("list 参数不对：path=%s query=%v", gotPath, gotQuery)
	}
	if !strings.Contains(listOut, "D-5280 [已送达] R-431") {
		t.Fatalf("list 输出异常：\n%s", listOut)
	}

	// 4. ks decision list --json
	listJSON, err := captureStdout(t, func() error {
		return runDecision([]string{"list", "--json", "--session", "claude:cli-1"})
	})
	if err != nil || !strings.Contains(listJSON, `"decisions"`) || !strings.Contains(listJSON, `"D-5280"`) {
		t.Fatalf("list --json 输出异常：err=%v out=%s", err, listJSON)
	}
}

// R-472：points 有坏点时 Hub 整条不保存并返回 400，CLI 把逐点说明原样报给调用方，不当成已提出。
func TestCLIRaiseBadPoints(t *testing.T) {
	saved := 0
	startFakeDaemonSock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/decisions" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Points []any `json:"points"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, warns := blocks.ParsePointsProto(body.Points, nil, nil); len(warns) > 0 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"detail": blocks.PointsRejectMessage(warns)})
			return
		}
		saved++
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "D-1"})
	})
	points := `[{"question":"好点","options":[{"label":"甲"},{"label":"乙"}]},{"question":"坏点","options":["甲","乙"]}]`
	_, err := captureStdout(t, func() error {
		return runDecision([]string{"raise", "--question", "打包", "--points", points, "--session", "claude:cli-1"})
	})
	if err == nil {
		t.Fatal("有坏点应报错")
	}
	t.Logf("CLI 报错：%v", err)
	for _, want := range []string{"整条决策没有保存", "第 2 个要决策的点第 1 项写成了字符串", `{"label"`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("报错缺少 %q：%v", want, err)
		}
	}
	if saved != 0 {
		t.Fatalf("不该保存任何点，实际保存 %d 次", saved)
	}
	// R-513：超长选项名（> 80 字）整条拒绝并写明上限与改法；放宽后的 70 字选项名通过
	overLabel := strings.Repeat("选", blocks.MaxOptionLabel+5)
	overPts := `[{"question":"超长","options":[{"label":"` + overLabel + `"},{"label":"乙"}]}]`
	_, err = captureStdout(t, func() error {
		return runDecision([]string{"raise", "--question", "超长", "--points", overPts, "--session", "claude:cli-1"})
	})
	if err == nil {
		t.Fatal("超长选项名应报错")
	}
	for _, want := range []string{"整条决策没有保存", "85 字，上限 80 字", "细节写进 desc"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("超长报错缺少 %q：%v", want, err)
		}
	}
	if saved != 0 {
		t.Fatalf("超长被拒后不该保存，实际 %d 次", saved)
	}
	okPts := `[{"question":"放宽通过","options":[{"label":"` + strings.Repeat("选", 70) + `"},{"label":"乙"}]}]`
	if _, err := captureStdout(t, func() error {
		return runDecision([]string{"raise", "--question", "放宽通过", "--points", okPts, "--session", "claude:cli-1"})
	}); err != nil {
		t.Fatalf("70 字选项名应通过：%v", err)
	}
	if saved != 1 {
		t.Fatalf("应保存 1 次，实际 %d", saved)
	}
}
