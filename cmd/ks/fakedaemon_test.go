package main

import (
	"net"
	"net/http"
	"os"
	"testing"

	"github.com/NekroAI/kitestring/internal/daemon"
)

// startRelayFakeDaemon 起一个假的本机 daemon（原在 relay_test.go，R-640 删掉换班命令后挪到这里，供 role_guard_test 用）
func startRelayFakeDaemon(t *testing.T, handler http.Handler) {
	t.Helper()
	// unix socket 路径长度受限于 sun_path（macOS 104 字节），用短临时目录
	dir, err := os.MkdirTemp("", "ksr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("KS_HOME", dir)
	for _, k := range []string{
		"ANTIGRAVITY_CONVERSATION_ID", "CLAUDE_CODE_SESSION_ID", "CLAUDE_PID", "CLAUDECODE",
		"CODEX_THREAD_ID", "CODEX_SESSION_ID", "DSH_KITESTRING_SESSION", "DSH_KITESTRING_AGENT", "DSH_SESSION_ID",
	} {
		t.Setenv(k, "")
	}
	ln, err := net.Listen("unix", daemon.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}
