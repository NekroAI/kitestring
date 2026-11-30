package hub

import (
	"context"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestSettingsWaitMaxByTool(t *testing.T) {
	e := newShareEnv(t)

	// 1. 默认 GET /api/settings 返回完整各工具默认值
	var sv SettingsView
	e.do(e.owner, "GET", "/api/settings", nil, &sv, 200)
	if sv.WaitMaxByTool[protocol.ToolClaude] != 55 || sv.WaitMaxByTool[protocol.ToolCodex] != 480 || sv.WaitMaxByTool[protocol.ToolAgy] != 480 {
		t.Fatalf("默认 wait_max_by_tool 不对：%+v", sv.WaitMaxByTool)
	}

	baseBody := func(extra map[string]any) map[string]any {
		m := map[string]any{
			"public_url":       "",
			"ai":               map[string]any{},
			"summary_base_url": "",
			"summary_model":    "",
			"notify_default":   map[string]any{},
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// 2. 正常修改并持久化
	e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{
		"wait_max_by_tool": map[string]int{"claude": 120, "codex": 600, "agy": 720},
	}), &sv, 200)
	if sv.WaitMaxByTool["claude"] != 120 || sv.WaitMaxByTool["codex"] != 600 || sv.WaitMaxByTool["agy"] != 720 {
		t.Fatalf("更新后返回值不对：%+v", sv.WaitMaxByTool)
	}
	var sv2 SettingsView
	e.do(e.owner, "GET", "/api/settings", nil, &sv2, 200)
	if sv2.WaitMaxByTool["claude"] != 120 || sv2.WaitMaxByTool["codex"] != 600 || sv2.WaitMaxByTool["agy"] != 720 {
		t.Fatalf("持久化后读取不对：%+v", sv2.WaitMaxByTool)
	}

	// 3. 传 0 或省略字段保持当前值
	e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{
		"wait_max_by_tool": map[string]int{"claude": 0, "codex": 360},
	}), &sv, 200)
	if sv.WaitMaxByTool["claude"] != 120 || sv.WaitMaxByTool["codex"] != 360 || sv.WaitMaxByTool["agy"] != 720 {
		t.Fatalf("传 0 或省略应保留当前值：%+v", sv.WaitMaxByTool)
	}
	e.do(e.owner, "PUT", "/api/settings", baseBody(nil), &sv, 200)
	if sv.WaitMaxByTool["claude"] != 120 || sv.WaitMaxByTool["codex"] != 360 || sv.WaitMaxByTool["agy"] != 720 {
		t.Fatalf("未传 wait_max_by_tool 时应保留当前值：%+v", sv.WaitMaxByTool)
	}

	// 4. 边界值允许，超界返回 400
	e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{
		"wait_max_by_tool": map[string]int{"claude": 720, "codex": 1440, "agy": 5},
	}), &sv, 200)
	if sv.WaitMaxByTool["claude"] != 720 || sv.WaitMaxByTool["codex"] != 1440 || sv.WaitMaxByTool["agy"] != 5 {
		t.Fatalf("边界值应生效：%+v", sv.WaitMaxByTool)
	}

	badCases := []map[string]int{
		{"claude": 4},
		{"claude": 721},
		{"claude": -10},
		{"codex": 4},
		{"codex": 1441},
		{"agy": 4},
		{"agy": 1441},
	}
	for _, bc := range badCases {
		e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{"wait_max_by_tool": bc}), nil, 400)
	}

	// 5. PUT /api/projects/{id} 兼容旧 wait_max_minutes 入参不报错，且不再发项目设置变更通知
	pid := "proj-waitmax"
	if _, err := e.st.DB().Exec(`INSERT INTO projects(id, name, remote, doc_root, created_at) VALUES(?, 'demo', '', 'docs', ?)`, pid, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	p, err := e.h.store.GetProject(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	e.do(e.owner, "PUT", "/api/projects/"+pid, map[string]any{
		"name":             p.Name,
		"doc_root":         p.DocRoot,
		"wait_max_minutes": 25,
	}, nil, 200)
	if changes := projectSettingsChanges(store.Project{Name: "p", WaitMaxMinutes: 55}, store.Project{Name: "p", WaitMaxMinutes: 25}); len(changes) != 0 {
		t.Fatalf("旧 wait_max_minutes 变更不应再触发项目设置通知：%+v", changes)
	}

	// 6. hub.waitMaxFor 按 tool 返回各自配置
	if got := e.h.waitMaxFor(context.Background(), protocol.ToolClaude); got != 720*time.Minute {
		t.Fatalf("claude waitMaxFor = %v, want 720m", got)
	}
	if got := e.h.waitMaxFor(context.Background(), protocol.ToolCodex); got != 1440*time.Minute {
		t.Fatalf("codex waitMaxFor = %v, want 1440m", got)
	}
	if got := e.h.waitMaxFor(context.Background(), protocol.ToolAgy); got != 5*time.Minute {
		t.Fatalf("agy waitMaxFor = %v, want 5m", got)
	}
}
