//go:build !windows

package main

import "os"

// stdoutDiscarded 判断 f 是否指向空设备 /dev/null，即写进去的内容会被丢弃（R-666）。
// 终端、管道和普通文件（含 Claude Code 后台运行写入的输出文件）都不算。
func stdoutDiscarded(f *os.File) bool {
	st, err := f.Stat()
	if err != nil {
		return false
	}
	null, err := os.Stat(os.DevNull)
	if err != nil {
		return false
	}
	return os.SameFile(st, null)
}
