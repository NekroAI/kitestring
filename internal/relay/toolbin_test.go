package relay

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeToolHome(t *testing.T, name string) (home, bin string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("用类 Unix 的 HOME 布局")
	}
	home = t.TempDir()
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, name)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$1 9.8.7\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin")
	return home, bin
}

func TestFindToolFallsBackToUserDirs(t *testing.T) {
	_, bin := fakeToolHome(t, "ks-fake-tool-r645")
	got, err := FindTool("ks-fake-tool-r645")
	if err != nil || got != bin {
		t.Fatalf("FindTool = %q, %v；期望 %q", got, err, bin)
	}
	if _, err := FindTool("ks-no-such-tool-r645"); err == nil {
		t.Fatal("不存在的工具应报错")
	}
}

func TestProbeAndStartShareLookup(t *testing.T) {
	_, bin := fakeToolHome(t, "agy")
	infos, _ := ProbeAllTools(context.Background(), &ToolProbeRunner{
		Run: func(ctx context.Context, b string, args ...string) ([]byte, string, error) {
			if filepath.Base(b) == "agy" && b != bin {
				t.Errorf("检测用的路径 %q != %q", b, bin)
			}
			return []byte("agy 1.5.25"), "", nil
		},
		Now: func() time.Time { return time.Unix(0, 0) },
	})
	if !infos[0].Installed {
		t.Fatalf("PATH 里没有 agy 目录时检测应能找到：%+v", infos[0])
	}
	got, err := (&AgyDriver{}).resolveAgyBin()
	if err != nil || got != bin {
		t.Fatalf("resolveAgyBin = %q, %v；期望 %q", got, err, bin)
	}
}

func TestWithToolDirInPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip()
	}
	env := withToolDirInPath([]string{"A=1", "PATH=/usr/bin"}, "/h/.local/bin/agy")
	if env[1] != "PATH=/usr/bin:/h/.local/bin" {
		t.Fatalf("got %v", env)
	}
	env = withToolDirInPath([]string{"PATH=/h/.local/bin:/usr/bin"}, "/h/.local/bin/agy")
	if strings.Count(env[0], "/h/.local/bin") != 1 {
		t.Fatalf("不应重复追加：%v", env)
	}
	env = withToolDirInPath([]string{"A=1"}, "/h/bin/agy")
	if env[len(env)-1] != "PATH=/h/bin" {
		t.Fatalf("got %v", env)
	}
	if got := withToolDirInPath([]string{"A=1"}, "agy"); len(got) != 1 {
		t.Fatalf("相对路径不动：%v", got)
	}
}
