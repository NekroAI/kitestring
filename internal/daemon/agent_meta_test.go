package daemon

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestParseTierLine(t *testing.T) {
	cases := []struct{ in, tier, reason string }{
		{"模型：opus（最强档）— 跨后端的复杂实现。\n\n正文", "opus（最强档）", "跨后端的复杂实现。"},
		{"\n  模型: sonnet — 机械搜索\n", "sonnet", "机械搜索"},
		{"模型：sonnet——只读核对", "sonnet", "只读核对"},
		{"模型：haiku - 简单", "haiku", "简单"},
		{"模型：opus", "opus", ""},
		{"你是子任务。模型：opus — x", "", ""},
		{"模型说明在后面", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		tier, reason := parseTierLine(c.in)
		if tier != c.tier || reason != c.reason {
			t.Errorf("parseTierLine(%q) = %q, %q；want %q, %q", c.in, tier, reason, c.tier, c.reason)
		}
	}
}

func subPrompt(text string) string {
	b, _ := json.Marshal(text)
	return fmt.Sprintf(`{"type":"user","isSidechain":true,"message":{"role":"user","content":%s}}`+"\n", b)
}

func TestReadClaudeAgentMeta(t *testing.T) {
	dir := t.TempDir()
	// 指定了模型
	p1 := filepath.Join(dir, "agent-a1.jsonl")
	appendFile(t, p1, subPrompt("模型：sonnet（便宜档）— 只读搜索\n\n"+secret))
	appendFile(t, filepath.Join(dir, "agent-a1.meta.json"), `{"agentType":"Explore","description":"查  采集链路","model":"sonnet","pickedEffortModel":"claude-opus-5-5"}`)
	am, ok := readClaudeAgentMeta(p1, "claude:s", "a1")
	if !ok || am.Pick != protocol.AgentPickSet || am.Model != "sonnet" || am.Tier != "sonnet（便宜档）" || am.Reason != "只读搜索" || am.Label != "查 采集链路" || am.Type != "Explore" {
		t.Fatalf("指定模型 = %+v %v", am, ok)
	}
	b, _ := json.Marshal(am)
	if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "claude-opus-5-5") {
		t.Fatalf("带出了任务说明正文或别的字段：%s", b)
	}
	// 没指定模型（meta.json 没有 model 键），第一行也不是约定格式
	p2 := filepath.Join(dir, "agent-a2.jsonl")
	appendFile(t, p2, subPrompt("帮我看看这个文件"))
	appendFile(t, filepath.Join(dir, "agent-a2.meta.json"), `{"agentType":"general-purpose","description":"看文件"}`)
	am, ok = readClaudeAgentMeta(p2, "claude:s", "a2")
	if !ok || am.Pick != protocol.AgentPickInherit || am.Model != "" || am.Tier != "" || am.Reason != "" {
		t.Fatalf("没指定模型 = %+v %v", am, ok)
	}
	// 没有 meta.json：有没有选模型看不到
	p3 := filepath.Join(dir, "agent-a3.jsonl")
	appendFile(t, p3, subPrompt("模型：opus — 难"))
	am, ok = readClaudeAgentMeta(p3, "claude:s", "a3")
	if !ok || am.Pick != "" || am.Tier != "opus" || am.Reason != "难" {
		t.Fatalf("没有 meta.json = %+v %v", am, ok)
	}
	// 第一行还没写完：下一轮再读
	p4 := filepath.Join(dir, "agent-a4.jsonl")
	appendFile(t, p4, `{"type":"user","message":{"role":"user","content":"模型：op`)
	if _, ok := readClaudeAgentMeta(p4, "claude:s", "a4"); ok {
		t.Fatal("第一行没写完也算读到了")
	}
	if _, ok := readClaudeAgentMeta(filepath.Join(dir, "agent-none.jsonl"), "claude:s", "none"); ok {
		t.Fatal("没有记录也算读到了")
	}
}

// 用量扫描顺带读子任务派发信息：每个子任务只读一次，随用量批次发出，回执后不再发；重启后也不重读。
func TestUsageAgentMetaUpload(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "p", "s.jsonl")
	appendFile(t, main, userMsg(0)+claudeMsg(0, "m1", "claude-opus-5-5", 3, 100, 0, 0, 10))
	sub := filepath.Join(dir, "p", "s", "subagents", "agent-a1.jsonl")
	appendFile(t, sub, subPrompt("模型：sonnet — 搜索\n"+secret)+claudeMsg(1, "s1", "claude-sonnet-5-5", 1, 0, 0, 0, 1))
	appendFile(t, filepath.Join(dir, "p", "s", "subagents", "agent-a1.meta.json"), `{"agentType":"Explore","description":"搜索","model":"sonnet"}`)
	q, u := newUsage(t, dir)
	u.track("claude:s", main)
	u.scan()
	env, ok := u.pending()
	if !ok || len(env.Agents) != 1 {
		t.Fatalf("待发 = %+v", env)
	}
	got := env.Agents[0]
	if got.Key != "claude:s" || got.Agent != "a1" || got.Pick != protocol.AgentPickSet || got.Model != "sonnet" || got.Tier != "sonnet" || got.Reason != "搜索" {
		t.Fatalf("派发信息 = %+v", got)
	}
	b, _ := json.Marshal(env)
	if strings.Contains(string(b), "SECRET") {
		t.Fatalf("上传带出了任务说明正文：%s", b)
	}
	u.acked([]string{env.Batch})
	u.scan()
	if env, ok := u.pending(); ok && len(env.Agents) > 0 {
		t.Fatalf("回执后又发了派发信息：%+v", env.Agents)
	}
	// 重启：已读过的不重读
	u2, err := openUsage(q.db)
	if err != nil {
		t.Fatal(err)
	}
	u2.scan()
	if env, ok := u2.pending(); ok && len(env.Agents) > 0 {
		t.Fatalf("重启后又发了派发信息：%+v", env.Agents)
	}
}
