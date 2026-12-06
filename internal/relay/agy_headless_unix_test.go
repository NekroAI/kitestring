//go:build !windows

package relay

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestAgyPresenceLockFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cid := "aaaaaaaa-2222-3333-4444-555555555555"
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "presence")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, cid+".lock")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &AgyDriver{RunAgy: func(context.Context, string, ...string) ([]byte, error) { return nil, fmt.Errorf("old agy") }}
	if busy, err := d.conversationBusy(context.Background(), "agy", cid); err != nil || busy {
		t.Fatalf("unlocked: busy=%v err=%v", busy, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if busy, err := d.conversationBusy(context.Background(), "agy", cid); err != nil || !busy {
		t.Fatalf("locked: busy=%v err=%v", busy, err)
	}
}

