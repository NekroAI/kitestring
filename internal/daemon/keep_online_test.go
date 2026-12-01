package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

func newKeepOnlineTestDaemon(t *testing.T) *Daemon {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("KS_HOME", tmp)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	d, err := New(Config{HubURL: "http://127.0.0.1:1", Token: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.q.close() })
	return d
}

func TestKeepOnlineStopGuard(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	now := time.Now()
	future := now.Add(2 * time.Hour)
	past := now.Add(-time.Minute)

	// 1. 轻接入会话锁定时：跳过轻接入单次限制，走连续 2 次拦下 + 第 3 次放行兜底；子代理不拦
	liteKey := protocol.SessionKey(protocol.ToolClaude, "lite-1")
	d.mu.Lock()
	d.roles = map[string]string{liteKey: roles.Lite}
	d.keepOnline = map[string]time.Time{liteKey: future}
	d.mu.Unlock()

	subStop := protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: "lite-1", AgentID: "sub-1"}
	if got := d.stopGuard(subStop); got != "" {
		t.Fatalf("子代理 Stop 不应被锁定在线拦下：%s", got)
	}

	evLite := protocol.Event{Name: "Stop", Tool: protocol.ToolClaude, SessionID: "lite-1"}
	r1 := d.stopGuard(evLite)
	if !strings.Contains(r1, "锁定在线") || !strings.Contains(r1, "run_in_background") {
		t.Fatalf("第 1 次 Stop 应拦下并给 Claude 后台指引：%s", r1)
	}
	r2 := d.stopGuard(evLite)
	if !strings.Contains(r2, "锁定在线") {
		t.Fatalf("锁定期内第 2 次 Stop 仍应拦下（跳过轻接入每轮只拦一次）：%s", r2)
	}
	if r3 := d.stopGuard(evLite); r3 != "" {
		t.Fatalf("连续 2 次未挂 ks wait 后第 3 次应放行兜底：%s", r3)
	}

	// UserPromptSubmit 重置计数
	d.stopGuard(protocol.Event{Name: "UserPromptSubmit", Tool: protocol.ToolClaude, SessionID: "lite-1"})
	if r := d.stopGuard(evLite); !strings.Contains(r, "锁定在线") {
		t.Fatalf("新消息后应重新拦下：%s", r)
	}

	// 2. Codex / Antigravity 无身份会话锁定时：按工具给出对应 ks wait 指引
	codexKey := protocol.SessionKey(protocol.ToolCodex, "cx-1")
	agyKey := protocol.SessionKey(protocol.ToolAgy, "ag-1")
	dshKey := protocol.SessionKey(protocol.ToolDSH, "dsh-1")
	d.mu.Lock()
	d.keepOnline[codexKey] = future
	d.keepOnline[agyKey] = future
	d.keepOnline[dshKey] = future
	d.mu.Unlock()

	if r := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolCodex, SessionID: "cx-1"}); !strings.Contains(r, "在前台运行 ks wait") {
		t.Fatalf("Codex 锁定在线应提示前台运行 ks wait：%s", r)
	}
	if r := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolAgy, SessionID: "ag-1"}); !strings.Contains(r, "WaitMsBeforeAsync=500") || !strings.Contains(r, "BypassSandbox=true") {
		t.Fatalf("Antigravity 锁定在线应提示 run_command 后台参数：%s", r)
	}
	if r := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolDSH, SessionID: "dsh-1"}); r != "" {
		t.Fatalf("DSH 会话 Stop 应一律放行：%s", r)
	}

	// 3. 过期后自动恢复原身份规则（无身份放行）
	d.mu.Lock()
	d.keepOnline[codexKey] = past
	delete(d.stopBlocks, codexKey)
	d.mu.Unlock()
	if r := d.stopGuard(protocol.Event{Name: "Stop", Tool: protocol.ToolCodex, SessionID: "cx-1"}); r != "" {
		t.Fatalf("锁定过期后无身份会话应放行：%s", r)
	}
}

func TestHandleWaitTimeoutKeepOnline(t *testing.T) {
	d := newKeepOnlineTestDaemon(t)
	d.toolCond = sync.NewCond(&d.mu)
	key := protocol.SessionKey(protocol.ToolCodex, "cx-wait")
	until := time.Now().Add(3 * time.Hour).UTC().Truncate(time.Second)

	d.mu.Lock()
	d.keepOnline[key] = until
	d.mu.Unlock()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=50ms", nil)
	d.handleWait(rec, req)

	var res WaitResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Reason != "timeout" || res.KeepOnlineUntil != until.Format(time.RFC3339) {
		t.Fatalf("锁定期内 timeout 应带 KeepOnlineUntil：got=%+v want=%s", res, until.Format(time.RFC3339))
	}

	// 取消锁定后再次超时：KeepOnlineUntil 应为空
	d.mu.Lock()
	delete(d.keepOnline, key)
	d.mu.Unlock()

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/wait?session_key="+key+"&timeout=50ms", nil)
	d.handleWait(rec2, req2)
	var res2 WaitResult
	if err := json.Unmarshal(rec2.Body.Bytes(), &res2); err != nil {
		t.Fatal(err)
	}
	if res2.Reason != "timeout" || res2.KeepOnlineUntil != "" {
		t.Fatalf("取消锁定后 timeout 不应带 KeepOnlineUntil：got=%+v", res2)
	}
}
