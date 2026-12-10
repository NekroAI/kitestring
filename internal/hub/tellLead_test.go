package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-732（D-15291）：ks team tell 没写 --to 时，命令行把第一个参数放进 lead；
// hub 查到它是本项目没结束的会话键或会话名就当收件人，否则把它放回正文开头，行为与以前一致。
func TestTellLeadArgument(t *testing.T) {
	e := newShareEnv(t)
	devTok := NewDeviceToken()
	dev, err := e.st.CreateDevice(e.ctx, "nexus-mini", HashToken(devTok))
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.SetDeviceOnline(e.ctx, dev.ID, true, &protocol.Hello{Hostname: "mini", Platform: "darwin/arm64", Version: "0.8.3"})
	pid, err := e.st.ResolveProject(e.ctx, dev.ID, "/repo/lead-arg", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, role, name, state, parked, started_at, last_active_at)
		VALUES('claude:pm1', 'claude', 'pm1', ?, ?, 'pm', '主调度台', 'parked', 1, ?, ?),
		      ('claude:fb03', 'claude', 'fb03', ?, ?, 'dev', '开发甲', 'parked', 1, ?, ?),
		      ('claude:me', 'claude', 'me', ?, ?, 'aide', '助理', 'parked', 1, ?, ?)`,
		dev.ID, pid, now, now, dev.ID, pid, now, now, dev.ID, pid, now, now); err != nil {
		t.Fatal(err)
	}
	tell := func(body map[string]any) (string, string) {
		t.Helper()
		body["session_key"] = "claude:me"
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/agent/team/tell", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+devTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("tell %v → %d：%s", body, resp.StatusCode, raw)
		}
		var out struct {
			Code    string `json:"code"`
			To      string `json:"to"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &out)
		d, err := e.st.GetDecision(e.ctx, out.Code)
		if err != nil {
			t.Fatal(err)
		}
		return out.To + "|" + out.Message, d.Answer
	}

	// 会话键作第一个参数 → 当作收件人，回执写明
	msg, ans := tell(map[string]any{"lead": "claude:fb03", "text": "看下 R-9"})
	if !strings.HasPrefix(msg, "claude:fb03|") || !strings.Contains(msg, "第一个参数「claude:fb03」已认作收件人") || !strings.HasSuffix(ans, "留言：看下 R-9") {
		t.Fatalf("会话键应当收件人：%s / %s", msg, ans)
	}
	// 在线会话名作第一个参数 → 当作收件人
	msg, ans = tell(map[string]any{"lead": "开发甲", "text": "看下 R-9"})
	if !strings.HasPrefix(msg, "claude:fb03|") || !strings.Contains(msg, "已认作收件人") || !strings.HasSuffix(ans, "留言：看下 R-9") {
		t.Fatalf("会话名应当收件人：%s / %s", msg, ans)
	}
	// 普通文字 → 放回正文，仍送主调度，回执不提收件人
	msg, ans = tell(map[string]any{"lead": "编译", "text": "通过了"})
	if !strings.HasPrefix(msg, "claude:pm1|") || strings.Contains(msg, "已认作收件人") || !strings.HasSuffix(ans, "留言：编译 通过了") {
		t.Fatalf("普通文字应原样当正文：%s / %s", msg, ans)
	}
	// 带冒号但不是在线会话（如「R-9:」）→ 放回正文
	msg, ans = tell(map[string]any{"lead": "R-9:", "text": "已完成"})
	if !strings.HasPrefix(msg, "claude:pm1|") || !strings.HasSuffix(ans, "留言：R-9: 已完成") {
		t.Fatalf("非在线会话键应原样当正文：%s / %s", msg, ans)
	}
	// 同时写了 to 时不再认第一个参数
	msg, ans = tell(map[string]any{"lead": "claude:fb03", "to": "pm", "text": "看下"})
	if !strings.HasPrefix(msg, "claude:pm1|") || !strings.HasSuffix(ans, "留言：claude:fb03 看下") {
		t.Fatalf("有 to 时第一个参数是正文：%s / %s", msg, ans)
	}
}
