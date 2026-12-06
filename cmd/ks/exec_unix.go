//go:build !windows

package main

import (
	"os"
	"syscall"

	"github.com/NekroAI/kitestring/internal/relay"
)

// execReplace 用 bin 替换当前进程（终端直接交给新会话），同时剥离旧会话的跨工具环境变量（R-643）。
func execReplace(bin string, argv []string) error {
	return syscall.Exec(bin, argv, relay.SanitizeChildEnv(os.Environ()))
}
