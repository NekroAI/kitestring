package relay

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-731：agy --version 偶发卡住被超时杀掉时再试一次，读到版本照常判断；两次都失败才留空，并记下原因。
func TestProbeAgy_RetriesVersionOnce(t *testing.T) {
	calls := 0
	var logged []string
	r := &ToolProbeRunner{
		LookPath: func(file string) (string, error) { return "/usr/local/bin/" + file, nil },
		Logf:     func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) },
		Run: func(_ context.Context, bin string, args ...string) ([]byte, string, error) {
			cmd := strings.Join(args, " ")
			switch {
			case strings.HasSuffix(bin, "/agy") && cmd == "--version":
				calls++
				if calls == 1 {
					return nil, "", errors.New("signal: killed")
				}
				return []byte("1.5.28\n"), "", nil
			case strings.HasSuffix(bin, "/agy") && cmd == "usage --json":
				return []byte(`{"status":"SUCCESS","command":{"data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.5}]}]}}}`), "", nil
			}
			return nil, "", errors.New("unexpected")
		},
	}
	info, _ := probeAgy(context.Background(), r, time.Now())
	if calls != 2 || info.Version != "1.5.28" || !info.MinVersionOK || info.AuthState != protocol.AuthLoggedIn {
		t.Fatalf("expected retry to read 1.5.28, calls=%d info=%+v", calls, info)
	}
	if len(logged) != 0 {
		t.Fatalf("no failure log expected after successful retry, got %v", logged)
	}

	r.Run = func(_ context.Context, bin string, args ...string) ([]byte, string, error) {
		return nil, "", errors.New("signal: killed")
	}
	info, _ = probeAgy(context.Background(), r, time.Now())
	if !info.Installed || info.Version != "" || info.MinVersionOK {
		t.Fatalf("both attempts failed: want installed with empty version, got %+v", info)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "读不到 agy 版本：signal: killed") {
		t.Fatalf("expected failure reason logged, got %v", logged)
	}
}
