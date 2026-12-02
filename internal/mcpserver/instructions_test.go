package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/writing"
)

// R-359：MCP 说明缩成短入口和身份列表，流程规矩只随身份提示词下发。
func TestInstructionsShortEntry(t *testing.T) {
	ins := instructionsFor("")
	if n := utf8.RuneCountInString(ins); n > 1500 {
		t.Fatalf("MCP 说明 %d 字，应缩成短入口（1500 字以内）", n)
	}
	for _, want := range []string{"ks role aide|advisor|reviewer|pm|dev", "ks role lite", "ks help", "decision_raise", "secret_request", roles.Team()} {
		if !strings.Contains(ins, want) {
			t.Fatalf("MCP 说明缺 %q", want)
		}
	}
	for _, bad := range []string{"req_create 记下来", "evidence_attach 附上证据", "team_broadcast", "订阅事件（--on）"} {
		if strings.Contains(ins, bad) {
			t.Fatalf("流程规矩 %q 应挪进身份提示词", bad)
		}
	}
	if !strings.HasPrefix(instructionsFor("dsh"), dshInstructionsNote) {
		t.Fatal("DSH 仍先说明待命由插件负责")
	}
}

// R-440：MCP 工具描述去重与体积上限回归（不重复拼接整段 BlocksGuide，旧名工具不重复复制长说明）。
func TestToolDescriptionsBudget(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "kitestring", Version: "test"}, nil)
	tl := &tools{}
	tl.register(s)
	tl.registerTeam(s)
	tl.registerReview(s)
	tl.registerCommits(s)
	tl.registerAssets(s)

	ct, st := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	totalDesc, totalSchema := 0, 0
	for _, tool := range list.Tools {
		sb, _ := json.Marshal(tool.InputSchema)
		totalDesc += len(tool.Description)
		totalSchema += len(sb)
		if strings.Contains(tool.Description, writing.BlocksGuide) {
			t.Errorf("工具 %s 不应直接拼接整段 BlocksGuide，应指引至 ks help blocks", tool.Name)
		}
		if (tool.Name == "pm_notify" || tool.Name == "morning_set") && len(tool.Description) > 200 {
			t.Errorf("旧名工具 %s 描述 %d bytes 过长，不应重复复制主工具全文", tool.Name, len(tool.Description))
		}
	}
	const maxTotal = 52 * 1024 // 优化前 80743 bytes（78.85 KB）
	if total := totalDesc + totalSchema; total > maxTotal {
		t.Fatalf("MCP 全部工具描述+schema 共 %d bytes（%.2f KB），超过上限 %d bytes", total, float64(total)/1024, maxTotal)
	}
}
