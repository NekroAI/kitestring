package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHandleWaitToolCaps(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	defer d.q.close()
	d.waiting = map[string]int64{}
	d.toolCond = sync.NewCond(&d.mu)
	cases := []struct {
		name    string
		query   string
		wantMin time.Duration
		wantMax time.Duration
	}{
		{"claude 默认 55m", "session_key=claude:s1", 54 * time.Minute, 56 * time.Minute},
		{"claude 合法长超时 3h 放行", "session_key=claude:s2&timeout=3h", 179 * time.Minute, 181 * time.Minute},
		{"claude 超过 720m 截到 12h", "session_key=claude:s3&timeout=20h", 719 * time.Minute, 721 * time.Minute},
		{"codex 默认 8h", "session_key=codex:s1", 479 * time.Minute, 481 * time.Minute},
		{"codex 合法长超时 10h 放行", "session_key=codex:s2&timeout=10h", 599 * time.Minute, 601 * time.Minute},
		{"codex 超过 1440m 截到 24h", "session_key=codex:s3&timeout=30h", 1439 * time.Minute, 1441 * time.Minute},
		{"agy 默认 8h", "session_key=agy:s1", 479 * time.Minute, 481 * time.Minute},
		{"agy 合法长超时 12h 放行", "session_key=agy:s2&timeout=12h", 719 * time.Minute, 721 * time.Minute},
		{"agy 超过 1440m 截到 24h", "session_key=agy:s3&timeout=30h", 1439 * time.Minute, 1441 * time.Minute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			req := httptest.NewRequest("GET", "/wait?"+c.query, nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				d.handleWait(rec, req)
				close(done)
			}()
			time.Sleep(30 * time.Millisecond)
			cancel()
			<-done
			var res WaitResult
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatalf("解析响应失败：%v (%s)", err, rec.Body.String())
			}
			got, err := time.ParseDuration(res.Timeout)
			if err != nil {
				t.Fatalf("解析 timeout 失败：%v (%+v)", err, res)
			}
			if got < c.wantMin || got > c.wantMax {
				t.Fatalf("%s：timeout=%v，不在 [%v, %v]", c.name, got, c.wantMin, c.wantMax)
			}
		})
	}
}

func TestInstanceAlive(t *testing.T) {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(os.Getpid()))
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		t.Skip("ps 不可用")
	}
	self := strconv.Itoa(os.Getpid()) + "@" + strings.Join(strings.Fields(string(out)), " ")
	if !instanceAlive(self) {
		t.Fatalf("自己的进程应在运行：%s", self)
	}
	if instanceAlive(strconv.Itoa(os.Getpid()) + "@Mon Jan  1 00:00:00 2001") {
		t.Fatal("启动时间不同（进程号被复用）应视为已退出")
	}
	if instanceAlive("999999@Mon Jan  1 00:00:00 2001") {
		t.Fatal("不存在的进程应视为已退出")
	}
}
