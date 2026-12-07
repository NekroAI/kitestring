//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// stdoutDiscarded 判断 f 是否指向空设备 NUL，即写进去的内容会被丢弃（R-666）。
// Windows 上管道、NUL 都没有文件索引，os.SameFile 会把管道也认成 NUL，
// 所以改看句柄类型：字符设备且不是控制台的才是 NUL；管道、普通文件、控制台都不算。
func stdoutDiscarded(f *os.File) bool {
	h := windows.Handle(f.Fd())
	ft, err := windows.GetFileType(h)
	if err != nil || ft != windows.FILE_TYPE_CHAR {
		return false
	}
	var mode uint32
	if windows.GetConsoleMode(h, &mode) == nil {
		return false
	}
	return true
}
