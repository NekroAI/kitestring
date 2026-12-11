package store

import (
	"context"
	"testing"
)

// R-743：登记了多个未标默认、未确认的同项目目录时，目录名与项目名一致的要排在前面，
// 不能因为路径更短就让 rollcall-G22 压过 rollcall-squad。
func TestBestProjectPathPrefersNameMatch(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	pid := testProject(t, s, "rollcall-squad")
	d, err := s.CreateDevice(ctx, "nexus-mini", "hash1")
	if err != nil {
		t.Fatal(err)
	}
	dev := d.ID
	for _, p := range []string{"/Users/m/Projects/rollcall-G22", "/Users/m/Projects/rollcall-squad", "/Users/m/Projects/rollcall-r71"} {
		if err := s.SetProjectPath(ctx, pid, dev, p, false, false); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.BestProjectPath(ctx, pid, dev)
	if err != nil || len(got) != 3 {
		t.Fatalf("got %v err %v", got, err)
	}
	if got[0].Path != "/Users/m/Projects/rollcall-squad" {
		t.Fatalf("首选应为 rollcall-squad，实际 %s", got[0].Path)
	}
	// 已确认的目录仍然优先于名字匹配
	if err := s.SetProjectPath(ctx, pid, dev, "/Users/m/Projects/rollcall-G22", false, true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.BestProjectPath(ctx, pid, dev)
	if got[0].Path != "/Users/m/Projects/rollcall-G22" {
		t.Fatalf("已确认目录应优先，实际 %s", got[0].Path)
	}
}
