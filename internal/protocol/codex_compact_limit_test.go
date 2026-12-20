package protocol

import (
	"errors"
	"testing"
)

func TestParseCodexAutoCompactTokenLimit(t *testing.T) {
	okCases := map[string]int{
		"":         0,
		"   ":      0,
		"1000":     1000,
		"250000":   250000,
		"250,000":  250000,
		"250_000":  250000,
		"250k":     250000,
		"250K":     250000,
		"250 k":    250000,
		"250.5k":   250500,
		"0.25m":    250000,
		"1m":       1000000,
		"1.5M":     1500000,
		"10000000": 10000000,
		"10m":      10000000,
	}
	for in, want := range okCases {
		got, err := ParseCodexAutoCompactTokenLimit(in)
		if err != nil {
			t.Errorf("ParseCodexAutoCompactTokenLimit(%q) unexpected err: %v", in, err)
		}
		if got != want {
			t.Errorf("ParseCodexAutoCompactTokenLimit(%q) = %d, want %d", in, got, want)
		}
	}

	badCases := []string{
		"0", "-1", "-250k", "+250k", "999", "0.5k", "10000001", "20m",
		"250.5", "250.1234k", "k", "m", "abc", "250kb", "1.2.3m",
	}
	for _, in := range badCases {
		got, err := ParseCodexAutoCompactTokenLimit(in)
		if err == nil || !errors.Is(err, ErrBadCodexAutoCompactLimit) {
			t.Errorf("ParseCodexAutoCompactTokenLimit(%q) = (%d, %v), want ErrBadCodexAutoCompactLimit", in, got, err)
		}
	}
}

func TestEffectiveCodexRexOptions(t *testing.T) {
	if EffectiveCodexFullAccess(nil) {
		t.Fatal("nil config should default CodexFullAccess to false")
	}
	if EffectiveCodexAutoCompactTokenLimit(nil) != 0 {
		t.Fatal("nil config should default CodexAutoCompactTokenLimit to 0")
	}
	yes := true
	no := false
	onlyAgy := &DeviceToolConfig{
		Tools: map[string]ToolUserConfig{
			ToolAgy: {AutoEnabled: &yes, CodexFullAccess: &yes, CodexAutoCompactTokenLimit: 250000},
		},
	}
	if EffectiveCodexFullAccess(onlyAgy) || EffectiveCodexAutoCompactTokenLimit(onlyAgy) != 0 {
		t.Fatal("non-codex tool config must not affect codex helpers")
	}
	on := &DeviceToolConfig{
		Tools: map[string]ToolUserConfig{
			ToolCodex: {CodexFullAccess: &yes, CodexAutoCompactTokenLimit: 250000},
		},
	}
	if !EffectiveCodexFullAccess(on) {
		t.Fatal("expected CodexFullAccess true")
	}
	if got := EffectiveCodexAutoCompactTokenLimit(on); got != 250000 {
		t.Fatalf("expected 250000, got %d", got)
	}
	off := &DeviceToolConfig{
		Tools: map[string]ToolUserConfig{
			ToolCodex: {CodexFullAccess: &no, CodexAutoCompactTokenLimit: 50},
		},
	}
	if EffectiveCodexFullAccess(off) {
		t.Fatal("expected CodexFullAccess false")
	}
	if got := EffectiveCodexAutoCompactTokenLimit(off); got != 0 {
		t.Fatalf("out-of-range persisted limit should evaluate to 0, got %d", got)
	}
}
