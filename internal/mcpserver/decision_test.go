package mcpserver

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/client"
)

func TestDecisionGetAndListMCP(t *testing.T) {
	dir, err := os.MkdirTemp(sockTmp(), "ks-mcp-dec-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("KS_HOME", dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}

	var lastPath string
	var lastQuery url.Values
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/agent/decisions") {
			lastPath = r.URL.Path
			lastQuery = r.URL.Query()
		}
		switch r.URL.Path {
		case "/session":
			_ = json.NewEncoder(w).Encode(map[string]string{"session_key": "claude:s-dec"})
		case "/agent/files/att-1":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("fake-png"))
		case "/agent/decisions/D-5256":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                "dec-1",
				"code":              "D-5256",
				"kind":              "decision",
				"status":            "delivered",
				"question":          "缓存过期策略选哪套？",
				"context":           "结论：推荐滑动过期。\n细节：避免高频刷新。",
				"summary":           []string{"R-431 统一缓存策略"},
				"options":           []string{"固定 1 小时", "滑动 30 分钟"},
				"rec_option":        1,
				"recommendation":    "滑动 30 分钟更省源站查询",
				"requirement_code":  "R-431",
				"requirement_title": "修复后台 ks wait 秒退",
				"points": []map[string]any{
					{
						"id":      "pt-1",
						"type":    "options",
						"title":   "是否落盘备份",
						"caption": "避免重启后缓存冷启动",
						"items": []map[string]any{
							{"label": "落盘", "desc": "重启不丢", "recommended": true},
							{"label": "纯内存", "desc": "实现简单"},
						},
					},
					{
						"id":          "pt-2",
						"type":        "options",
						"title":       "清理过期快照",
						"caption":     "预计释放 2GB 空间",
						"requirement": "R-468",
						"approval":    true,
						"items": []map[string]any{
							{"label": "批准", "recommended": true, "verdict": "approved"},
							{"label": "拒绝", "verdict": "rejected"},
						},
					},
				},
				"choices":        []int{0, 1},
				"point_notes":    []string{"每日凌晨落盘", "先保留一周观察"},
				"answer":         "选滑动 30 分钟，并落盘备份。\n第二行补充说明保留。",
				"answer_reason":  "高峰期重算代价高",
				"answer_files":   []map[string]any{{"id": "att-1", "name": "方案图.png", "mime": "image/png", "size": 2048}},
				"by_title":       "kitestring-pm",
				"from_role":      "pm",
				"created_at":     "2026-12-01T16:00:00Z",
				"answered_at":    "2026-12-01T16:20:00Z",
				"delivered_at":   "2026-12-01T16:20:31Z",
				"delivered_turn": "ks-wait",
			})
		case "/agent/decisions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"decisions": []map[string]any{
					{
						"id":               "dec-2",
						"code":             "D-5280",
						"status":           "answered",
						"requirement_code": "R-431",
						"question":         "是否需要补齐 decision_list？",
						"answer":           "补齐 get 和 list 两个命令",
						"created_at":       "2026-12-01T16:30:00Z",
						"answered_at":      "2026-12-01T16:34:00Z",
					},
					{
						"id":         "dec-1",
						"code":       "D-5256",
						"status":     "delivered",
						"question":   "缓存过期策略选哪套？",
						"answer":     "选滑动 30 分钟",
						"created_at": "2026-12-01T16:00:00Z",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	s := mcp.NewServer(&mcp.Implementation{Name: "kitestring", Version: "test"}, nil)
	tl := &tools{c: client.New(5 * time.Second)}
	tl.register(s)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	call := func(name string, args map[string]any) string {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Name:      name,
			Arguments: args,
			Meta:      mcp.Meta{"claudecode/toolUseId": "tu-dec"},
		})
		if err != nil {
			t.Fatalf("%s failed: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("%s returned error: %+v", name, res.Content)
		}
		tc, ok := res.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatalf("%s content not text: %T", name, res.Content[0])
		}
		return tc.Text
	}

	got := call("decision_get", map[string]any{"ref": "D-5256"})
	if lastPath != "/agent/decisions/D-5256" || lastQuery.Get("session_key") != "claude:s-dec" {
		t.Fatalf("decision_get 应带 session_key 校验项目：path=%s query=%v", lastPath, lastQuery)
	}
	for _, want := range []string{
		"D-5256 [已送达] 缓存过期策略选哪套？",
		"R-431「修复后台 ks wait 秒退」",
		"2. 滑动 30 分钟［推荐］",
		"说明：避免重启后缓存冷启动",
		"落盘［已选·推荐］",
		"附言：每日凌晨落盘",
		"清理过期快照［R-468 · 批准 / 拒绝］",
		"说明：预计释放 2GB 空间",
		"拒绝［已选］",
		"附言：先保留一周观察",
		"选滑动 30 分钟，并落盘备份。",
		"第二行补充说明保留。",
		"答复附言：高峰期重算代价高",
		"方案图.png",
		"ks-wait",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("decision_get 输出缺少 %q：\n%s", want, got)
		}
	}

	full := call("decision_get", map[string]any{"ref": "D-5256", "full": true})
	if !strings.Contains(full, `"delivered_turn": "ks-wait"`) || !strings.Contains(full, `"answer_reason": "高峰期重算代价高"`) {
		t.Fatalf("decision_get full=true 应返回完整 JSON：\n%s", full)
	}

	list := call("decision_list", map[string]any{"status": []string{"answered", "delivered"}, "requirement": "R-431", "limit": 10})
	if lastPath != "/agent/decisions" || lastQuery.Get("session_key") != "claude:s-dec" || lastQuery.Get("requirement") != "R-431" || lastQuery.Get("limit") != "10" {
		t.Fatalf("decision_list 查询参数不对：path=%s query=%v", lastPath, lastQuery)
	}
	if !strings.Contains(list, "D-5280 [待送达] R-431") || !strings.Contains(list, "D-5256 [已送达]") {
		t.Fatalf("decision_list 输出格式不对：\n%s", list)
	}
}

// R-472：points 有坏点时 Hub 整条不保存并返回 400，decision_raise 把逐点说明作为错误交回，不报「已进入决策收件箱」。
func TestDecisionRaiseRejectsBadPointsMCP(t *testing.T) {
	dir, err := os.MkdirTemp(sockTmp(), "ks-mcp-dec-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("KS_HOME", dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "daemon.sock"))
	if err != nil {
		t.Fatal(err)
	}
	saved := 0
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/session":
			_ = json.NewEncoder(w).Encode(map[string]string{"session_key": "claude:s-dec"})
		case r.URL.Path == "/agent/decisions" && r.Method == "POST":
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
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	s := mcp.NewServer(&mcp.Implementation{Name: "kitestring", Version: "test"}, nil)
	tl := &tools{c: client.New(5 * time.Second)}
	tl.register(s)
	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "decision_raise",
		Arguments: map[string]any{"question": "打包", "points": []any{
			map[string]any{"question": "好点", "options": []any{map[string]any{"label": "甲"}, map[string]any{"label": "乙"}}},
			map[string]any{"question": "坏点", "options": []any{"甲", "乙"}},
		}},
		Meta: mcp.Meta{"claudecode/toolUseId": "tu-dec"},
	})
	msg := ""
	if err != nil {
		msg = err.Error()
	} else if res.IsError {
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				msg += tc.Text
			}
		}
	} else {
		t.Fatalf("有坏点应报错，实际成功：%+v", res.Content)
	}
	t.Logf("MCP 报错：%s", msg)
	for _, want := range []string{"整条决策没有保存", "第 2 个要决策的点第 1 项写成了字符串", `{"label"`} {
		if !strings.Contains(msg, want) {
			t.Fatalf("报错缺少 %q：%s", want, msg)
		}
	}
	if saved != 0 {
		t.Fatalf("不该保存，实际 %d 次", saved)
	}

	// R-513：MCP 路径超长选项名（> 80 字）拒绝且不保存，70 字选项名通过
	resOver, errOver := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "decision_raise",
		Arguments: map[string]any{"question": "超长", "points": []any{
			map[string]any{"question": "超长", "options": []any{
				map[string]any{"label": strings.Repeat("选", blocks.MaxOptionLabel+2)},
				map[string]any{"label": "乙"},
			}},
		}},
		Meta: mcp.Meta{"claudecode/toolUseId": "tu-dec-over"},
	})
	msgOver := ""
	if errOver != nil {
		msgOver = errOver.Error()
	} else if resOver.IsError {
		for _, c := range resOver.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				msgOver += tc.Text
			}
		}
	} else {
		t.Fatalf("超长选项名应被拒绝，实际成功：%+v", resOver.Content)
	}
	for _, want := range []string{"整条决策没有保存", "82 字，上限 80 字", "细节写进 desc"} {
		if !strings.Contains(msgOver, want) {
			t.Fatalf("MCP 超长报错缺少 %q：%s", want, msgOver)
		}
	}
	if saved != 0 {
		t.Fatalf("超长后不该保存，实际 %d", saved)
	}
	resOK, errOK := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "decision_raise",
		Arguments: map[string]any{"question": "放宽通过", "points": []any{
			map[string]any{"question": "放宽通过", "options": []any{
				map[string]any{"label": strings.Repeat("选", 70)},
				map[string]any{"label": "乙"},
			}},
		}},
		Meta: mcp.Meta{"claudecode/toolUseId": "tu-dec-ok"},
	})
	if errOK != nil || resOK.IsError {
		t.Fatalf("70 字选项名应通过：err=%v res=%+v", errOK, resOK)
	}
	if saved != 1 {
		t.Fatalf("应保存 1 次，实际 %d", saved)
	}
}
