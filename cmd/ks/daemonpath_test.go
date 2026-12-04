package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 命令行与 MCP 经本机 daemon 访问 Hub：daemon 只转发 /agent/…（自动补 /api），
// 写成 /hub/api/agent/… 会 404（R-507 上线后 ks hook 全部 404 的原因）。
func TestDaemonPathsUseAgentPrefix(t *testing.T) {
	for _, dir := range []string{".", "../../internal/mcpserver"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), `"/hub/api/`) {
				t.Errorf("%s 用了 \"/hub/api/…\"：经 daemon 访问 Hub 要写 \"/agent/…\"", f)
			}
		}
	}
}
