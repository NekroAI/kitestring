package protocol

import (
	"testing"
	"time"
)

func TestIdleOfflineDefaults(t *testing.T) {
	want := 240 * time.Minute
	for _, tool := range []string{ToolClaude, ToolCodex, ToolAgy, ToolDSH, ""} {
		if got := IdleOfflineDefault(tool); got != want {
			t.Errorf("IdleOfflineDefault(%q) = %v, want %v", tool, got, want)
		}
	}
	defaults := DefaultIdleOfflineByTool()
	if defaults[ToolClaude] != 240 || defaults[ToolCodex] != 240 || defaults[ToolAgy] != 240 || len(defaults) != 3 {
		t.Fatalf("DefaultIdleOfflineByTool() = %+v", defaults)
	}
}
