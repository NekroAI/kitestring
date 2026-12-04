package main

import (
	"slices"
	"testing"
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
