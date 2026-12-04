package timefmt

import (
	"testing"
	"time"
)

func TestAbsAt(t *testing.T) {
	loc := time.Local
	now := time.Date(2026, 12, 4, 16, 2, 0, 0, loc)
	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 12, 4, 14, 5, 0, 0, loc), "14:05"},
		{time.Date(2026, 12, 4, 0, 0, 0, 0, loc), "00:00"},
		{time.Date(2026, 12, 3, 23, 59, 0, 0, loc), "12 月 3 日 23:59"},
		{time.Date(2026, 11, 5, 14, 5, 0, 0, loc), "11 月 5 日 14:05"},
		{time.Date(2025, 11, 5, 14, 5, 0, 0, loc), "2025 年 11 月 5 日"},
		{time.Date(2027, 1, 1, 0, 0, 0, 0, loc), "2027 年 1 月 1 日"},
	}
	for _, c := range cases {
		if got := AbsAt(c.t, now); got != c.want {
			t.Errorf("AbsAt(%v) = %q, want %q", c.t, got, c.want)
		}
	}
}
