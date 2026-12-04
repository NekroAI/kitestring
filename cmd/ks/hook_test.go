package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestHookCLIParsers(t *testing.T) {
	if !isInboundHookSubcmd("request") || !isInboundHookSubcmd("events") || !isInboundHookSubcmd("rules") {
		t.Fatal("inbound hook subcommands should be recognized")
	}
	if isInboundHookSubcmd("claude") || isInboundHookSubcmd("codex") || isInboundHookSubcmd("agy") {
		t.Fatal("harness tool names must remain dispatched to hookcli")
	}

	tp, err := parseHookTypeSpec("crash|崩溃报告|P0,P1,P2|30")
	if err != nil {
		t.Fatalf("parseHookTypeSpec failed: %v", err)
	}
	if tp.Name != "crash" || tp.Desc != "崩溃报告" || !slices.Equal(tp.Levels, []string{"P0", "P1", "P2"}) || tp.RetentionDays != 30 {
		t.Fatalf("unexpected parsed type: %+v", tp)
	}

	r, err := parseHookRuleSpec("crash|P1+|wake_pm,wake_wait")
	if err != nil {
		t.Fatalf("parseHookRuleSpec failed: %v", err)
	}
	if r["event_type"] != "crash" || r["level"] != "P1" || r["level_gte"] != true {
		t.Fatalf("unexpected parsed rule: %+v", r)
	}
}

func TestHookListAndGetPublicURLHints(t *testing.T) {
	// 未填对外地址、有相对路径接收地址：文本输出带提示
	outIncomplete := formatHookListText(map[string]any{
		"hooks": []map[string]any{{
			"slug": "site-feedback", "name": "官网反馈", "state": "on",
			"url": "/in/tok123", "url_complete": false, "secret_code": "S-1",
		}},
		"url_hint": protocol.PublicURLHookHint,
	})
	if !strings.Contains(outIncomplete, "/in/tok123") || !strings.Contains(outIncomplete, "提示："+protocol.PublicURLHookHint) {
		t.Fatalf("未填对外地址时列表输出缺提示：\n%s", outIncomplete)
	}

	// 已填对外地址：不输出提示
	outComplete := formatHookListText(map[string]any{
		"hooks": []map[string]any{{
			"slug": "site-feedback", "name": "官网反馈", "state": "on",
			"url": "https://ks.example.com/in/tok123", "url_complete": true, "secret_code": "S-1",
		}},
		"public_url": "https://ks.example.com",
	})
	if !strings.Contains(outComplete, "https://ks.example.com/in/tok123") || strings.Contains(outComplete, "提示：") {
		t.Fatalf("已填对外地址时列表输出不应带提示：\n%s", outComplete)
	}

	// 空列表且未填对外地址：仍输出提示
	outEmpty := formatHookListText(map[string]any{
		"hooks":    []map[string]any{},
		"url_hint": protocol.PublicURLStatusHint,
	})
	if !strings.Contains(outEmpty, "提示："+protocol.PublicURLStatusHint) {
		t.Fatalf("空列表且未填对外地址时缺提示：\n%s", outEmpty)
	}

	// hookGet 兜底：若旧版 Hub 未回 url_hint，CLI 自动补齐；已完整或已撤销不补
	mIncomplete := map[string]any{"url": "/in/tok123", "url_complete": false, "state": "on"}
	ensureHookURLHint(mIncomplete)
	if mIncomplete["url_hint"] != protocol.PublicURLHookHint {
		t.Fatalf("hookGet 兜底应补 url_hint，实际 %v", mIncomplete["url_hint"])
	}
	mComplete := map[string]any{"url": "https://ks.example.com/in/tok123", "url_complete": true, "state": "on"}
	ensureHookURLHint(mComplete)
	if _, ok := mComplete["url_hint"]; ok {
		t.Fatalf("完整地址不应补 url_hint：%v", mComplete["url_hint"])
	}
}
