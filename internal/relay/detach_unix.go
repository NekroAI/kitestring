//go:build !windows

package relay

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// detachProc 让子进程自成会话（setsid），不随 ks relay、发起会话的终端或进程组退出（R-626）。
func detachProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// presenceLockBusy 试着以非阻塞方式对 agy 的会话占用锁文件加共享锁：加不上即有进程占着该会话。
// 加上后立即释放。锁文件不存在时视为查不到（老版本 agy 未必有）。
func presenceLockBusy(cid string) (bool, error) {
	path, err := agyPresenceLockPath(cid)
	if err != nil {
		return false, err
	}
	f, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("打不开会话占用锁文件：%w", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return true, nil
		}
		return false, fmt.Errorf("检测会话占用锁失败：%w", err)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false, nil
}
