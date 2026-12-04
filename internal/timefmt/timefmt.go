// Package timefmt 按 docs/copywriting.md 3.9 写绝对时间（R-558），给显示在网页和推送上的字符串用。
// 今天「14:05」，今年「11 月 5 日 14:05」，跨年「2025 年 11 月 5 日」；用本机本地时区。
package timefmt

import (
	"fmt"
	"time"
)

// Abs 以当前时间为基准格式化。
func Abs(t time.Time) string { return AbsAt(t, time.Now()) }

// AbsAt 以 now 为基准格式化，便于测试。
func AbsAt(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Year() != now.Year() {
		return fmt.Sprintf("%d 年 %d 月 %d 日", t.Year(), int(t.Month()), t.Day())
	}
	if t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return fmt.Sprintf("%d 月 %d 日 %s", int(t.Month()), t.Day(), t.Format("15:04"))
}
