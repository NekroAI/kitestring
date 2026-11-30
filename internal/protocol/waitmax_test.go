package protocol

import (
	"testing"
	"time"
)

func TestWaitBounds(t *testing.T) {
	m := time.Minute
	cases := []struct {
		tool    string
		wantDef time.Duration
		wantCap time.Duration
	}{
		{ToolClaude, 55 * m, 720 * m},
		{ToolCodex, 480 * m, 1440 * m},
		{ToolAgy, 480 * m, 1440 * m},
		{ToolDSH, 55 * m, 720 * m},
		{"", 55 * m, 720 * m},
	}
	for _, c := range cases {
		def, cap := WaitBounds(c.tool)
		if def != c.wantDef || cap != c.wantCap {
			t.Errorf("WaitBounds(%q) = (%v, %v), want (%v, %v)", c.tool, def, cap, c.wantDef, c.wantCap)
		}
	}
	defaults := DefaultWaitMaxByTool()
	if defaults[ToolClaude] != 55 || defaults[ToolCodex] != 480 || defaults[ToolAgy] != 480 || len(defaults) != 3 {
		t.Fatalf("DefaultWaitMaxByTool() = %+v", defaults)
	}
}
