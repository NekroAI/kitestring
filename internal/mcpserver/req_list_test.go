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

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/protocol"
)

func setupFakeMCPServer(t *testing.T, clientName string, handler http.HandlerFunc) (*mcp.ClientSession, func()) {
	t.Helper()
	tmp, err := os.MkdirTemp(sockTmp(), "ks-mcp-req-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	t.Setenv("KS_HOME", tmp)
	for _, k := range []string{
		"ANTIGRAVITY_CONVERSATION_ID", "CLAUDE_CODE_SESSION_ID",
		"CODEX_THREAD_ID", "CODEX_SESSION_ID",
		"DSH_KITESTRING_SESSION", "DSH_KITESTRING_AGENT", "DSH_SESSION_ID",
	} {
		t.Setenv(k, "")
	}

	sock := daemon.SocketPath()
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})

	s := mcp.NewServer(&mcp.Implementation{Name: "kitestring", Version: "test"}, nil)
	tl := &tools{c: client.New(5 * time.Second), client: clientName}
	tl.register(s)
	tl.registerCommits(s)

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	name := clientName
	if name == "" {
		name = "test-client"
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: name, Version: "1.0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cs, func() { _ = cs.Close() }
}

func TestMCPReqListScopeAndActive(t *testing.T) {
	var calls int
	var gotQuery url.Values
	cs, closeCS := setupFakeMCPServer(t, "dsh", func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotQuery = r.URL.Query()
		if r.URL.Path != "/agent/requirements" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"requirements": []map[string]any{
				{"code": "R-1", "title": "在办任务", "status": "in_progress", "priority": "P1", "project_name": "proj-a"},
			},
		})
	})
	defer closeCS()

	ctx := context.Background()
	// 1. DSH 客户端即使环境有 CLAUDE_CODE_SESSION_ID 也绝不借用，无 meta 会话时报错且不发请求
	t.Setenv("CLAUDE_CODE_SESSION_ID", "outer-claude")
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "req_list", Arguments: map[string]any{}})
	if err == nil && !res.IsError {
		t.Fatalf("无会话且未传 all=true 时应返回错误，got: %+v", res)
	}
	if calls != 0 {
		t.Fatalf("无会话时不应发请求，实际 %d 次", calls)
	}

	// 2. 显式 all=true 无会话允许跨项目
	resAll, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "req_list", Arguments: map[string]any{"all": true}})
	if err != nil || resAll.IsError {
		t.Fatalf("all=true 应成功，err=%v res=%+v", err, resAll)
	}
	if gotQuery.Get("all") != "true" || gotQuery.Get("session_key") != "" {
		t.Fatalf("all=true 查询参数不对：%v", gotQuery)
	}

	// 3. active=true 复用现有 status 筛选（ready, in_progress, blocked, review）
	resActive, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta:      mcp.Meta{"kitestring/session": "dsh:s-1"},
		Name:      "req_list",
		Arguments: map[string]any{"active": true},
	})
	if err != nil || resActive.IsError {
		t.Fatalf("active=true 应成功，err=%v res=%+v", err, resActive)
	}
	if gotQuery.Get("session_key") != "dsh:s-1" || gotQuery.Get("status") != strings.Join(ActiveReqStatuses, ",") {
		t.Fatalf("active=true 参数不对：%v", gotQuery)
	}

	// 4. active=true 与 status（含显式空数组 status=[]）冲突明确报错且不发请求
	before := calls
	for _, args := range []map[string]any{
		{"active": true, "status": []string{"draft"}},
		{"active": true, "status": []string{}},
	} {
		resConflict, err := cs.CallTool(ctx, &mcp.CallToolParams{
			Meta:      mcp.Meta{"kitestring/session": "dsh:s-1"},
			Name:      "req_list",
			Arguments: args,
		})
		if err == nil && !resConflict.IsError {
			t.Fatalf("active 与 status 冲突 %v 应报错，got: %+v", args, resConflict)
		}
	}
	if calls != before {
		t.Fatalf("冲突报错不应发请求，实际多发 %d 次", calls-before)
	}

	// 5. 未传 active 时，显式 status=[] 仍按无过滤正常查询
	resEmptySt, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Meta:      mcp.Meta{"kitestring/session": "dsh:s-1"},
		Name:      "req_list",
		Arguments: map[string]any{"status": []string{}},
	})
	if err != nil || resEmptySt.IsError {
		t.Fatalf("非 active 传 status=[] 应兼容成功，err=%v res=%+v", err, resEmptySt)
	}
}

func TestResolveCaller_ToolEnvIsolation(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		client   string
		envs     map[string]string
		wantKey  string
	}{
		{
			name:    "codex does not borrow claude or agy env",
			client:  protocol.ToolCodex,
			envs:    map[string]string{"CLAUDE_CODE_SESSION_ID": "c1", "ANTIGRAVITY_CONVERSATION_ID": "a1", "CODEX_THREAD_ID": ""},
			wantKey: "",
		},
		{
			name:    "codex uses own CODEX_THREAD_ID",
			client:  protocol.ToolCodex,
			envs:    map[string]string{"CLAUDE_CODE_SESSION_ID": "c1", "CODEX_THREAD_ID": "t1"},
			wantKey: "codex:t1",
		},
		{
			name:    "claude does not borrow agy or codex env",
			client:  protocol.ToolClaude,
			envs:    map[string]string{"CLAUDE_CODE_SESSION_ID": "", "ANTIGRAVITY_CONVERSATION_ID": "a1", "CODEX_THREAD_ID": "t1"},
			wantKey: "",
		},
		{
			name:    "dsh does not borrow any outer env",
			client:  protocol.ToolDSH,
			envs:    map[string]string{"CLAUDE_CODE_SESSION_ID": "c1", "ANTIGRAVITY_CONVERSATION_ID": "a1", "CODEX_THREAD_ID": "t1"},
			wantKey: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.envs {
				t.Setenv(k, v)
			}
			tl := &tools{client: tc.client}
			got, _ := tl.resolveCaller(ctx, &mcp.CallToolRequest{})
			if got != tc.wantKey {
				t.Fatalf("got %q, want %q", got, tc.wantKey)
			}
		})
	}
}
