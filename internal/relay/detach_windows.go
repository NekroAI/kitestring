//go:build windows

package relay

import (
	"fmt"
	"os/exec"
	"syscall"
)

const (
	winDetachedProcess       = 0x00000008
	winCreateNewProcessGroup = 0x00000200
)

// detachProc 让子进程脱离当前控制台与进程组，不随 ks relay 退出（R-626）。
func detachProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: winDetachedProcess | winCreateNewProcessGroup}
}

// presenceLockBusy 在 Windows 上不检测锁文件，只能依赖 agy conversations list。
func presenceLockBusy(string) (bool, error) {
	return false, fmt.Errorf("Windows 上不检测会话占用锁文件")
}
