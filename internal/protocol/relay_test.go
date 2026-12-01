package protocol

import "testing"

func TestContextRelayPolicyDefaultsAndValidation(t *testing.T) {
	defs := DefaultContextRelayByTool()
	if !defs[ToolAgy].Enabled {
		t.Fatal("expected agy context relay enabled by default")
	}
	if defs[ToolAgy].Warn != 240_000 || defs[ToolAgy].Advise != 300_000 || defs[ToolAgy].Limit != 400_000 {
		t.Fatalf("unexpected agy defaults: %+v", defs[ToolAgy])
	}
	for _, tool := range []string{ToolClaude, ToolCodex, ToolDSH} {
		if defs[tool].Enabled {
			t.Fatalf("expected %s disabled by default", tool)
		}
		if err := ValidateContextRelayPolicy(tool, defs[tool]); err != nil {
			t.Fatalf("default policy for %s should be valid: %v", tool, err)
		}
	}
	if !ContextRelayAutoSpawn(ToolAgy) {
		t.Fatal("expected agy to support auto spawn")
	}
	for _, tool := range []string{ToolClaude, ToolCodex, ToolDSH} {
		if ContextRelayAutoSpawn(tool) {
			t.Fatalf("expected %s not to support auto spawn yet", tool)
		}
	}

	// Strictly increasing validation: 0 < warn < advise < limit
	bad := []ContextRelayPolicy{
		{Enabled: true, Warn: 0, Advise: 300_000, Limit: 400_000},
		{Enabled: true, Warn: 300_000, Advise: 300_000, Limit: 400_000},
		{Enabled: true, Warn: 320_000, Advise: 300_000, Limit: 400_000},
		{Enabled: true, Warn: 200_000, Advise: 400_000, Limit: 400_000},
		{Enabled: true, Warn: 200_000, Advise: 300_000, Limit: ContextRelayMaxTokens + 1},
	}
	for i, p := range bad {
		if err := ValidateContextRelayPolicy(ToolAgy, p); err == nil {
			t.Fatalf("case %d: expected validation error for %+v", i, p)
		}
	}
}

func TestContextTier(t *testing.T) {
	p := ContextRelayPolicy{Enabled: true, Warn: 240_000, Advise: 300_000, Limit: 400_000}
	cases := []struct {
		tokens int
		want   int
	}{
		{0, 0},
		{239_999, 0},
		{240_000, 1},
		{299_999, 1},
		{300_000, 2},
		{399_999, 2},
		{400_000, 3},
		{600_000, 3},
	}
	for _, tc := range cases {
		if got := ContextTier(tc.tokens, p); got != tc.want {
			t.Fatalf("tokens=%d: got tier %d, want %d", tc.tokens, got, tc.want)
		}
	}
	disabled := p
	disabled.Enabled = false
	if got := ContextTier(500_000, disabled); got != 0 {
		t.Fatalf("disabled policy must return tier 0, got %d", got)
	}
}
