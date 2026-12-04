package daemon

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-561：ks status 输出 Hub 对外地址（public_url）；未填时输出 public_url_hint，已填时输出地址且不带提示。
func TestStatusPublicURLAndHint(t *testing.T) {
	d := newQDaemon(t, t.TempDir())
	defer d.q.close()

	getStatus := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		d.handleStatus(rec, httptest.NewRequest("GET", "/status", nil))
		var st map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		return st
	}

	// 尚未收到 Hub 下发的 MsgConfig：public_url 为空，不误报未填写提示
	st := getStatus()
	if st["public_url"] != "" {
		t.Fatalf("初始 public_url 应为空，实际 %v", st["public_url"])
	}
	if _, ok := st["public_url_hint"]; ok {
		t.Fatalf("未收到 MsgConfig 前不应出现 public_url_hint：%v", st["public_url_hint"])
	}

	// 收到空对外地址配置：输出 public_url="" 与 public_url_hint
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgConfig, Config: &protocol.DeviceConfig{}})
	st = getStatus()
	if st["public_url"] != "" {
		t.Fatalf("未填对外地址时 public_url 应为空，实际 %v", st["public_url"])
	}
	if st["public_url_hint"] != protocol.PublicURLStatusHint {
		t.Fatalf("未填对外地址时 public_url_hint 不符：%v", st["public_url_hint"])
	}

	// 收到已填对外地址配置：去掉末尾斜杠，清除提示
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgConfig, Config: &protocol.DeviceConfig{PublicURL: "https://ks.example.com/"}})
	st = getStatus()
	if st["public_url"] != "https://ks.example.com" {
		t.Fatalf("已填对外地址应为 https://ks.example.com，实际 %v", st["public_url"])
	}
	if _, ok := st["public_url_hint"]; ok {
		t.Fatalf("已填对外地址时不应出现 public_url_hint：%v", st["public_url_hint"])
	}

	// 清空对外地址后再次出现提示
	d.handleHubMsg(protocol.Envelope{Type: protocol.MsgConfig, Config: &protocol.DeviceConfig{PublicURL: ""}})
	st = getStatus()
	if st["public_url"] != "" || st["public_url_hint"] != protocol.PublicURLStatusHint {
		t.Fatalf("清空对外地址后应重新给出提示：%v", st)
	}
}
