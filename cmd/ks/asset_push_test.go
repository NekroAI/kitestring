package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// R-700：ks asset push --session 必须被白名单放行并覆盖环境变量中的旧会话。
func TestAssetPushSessionFlag(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "icon.png")
	// 最小合法 1x1 PNG
	pngBytes := []byte{
		0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n',
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde,
		0x00, 0x00, 0x00, 0x0c, 'I', 'D', 'A', 'T',
		0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00, 0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0,
		0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82,
	}
	if err := os.WriteFile(img, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KITESTRING_SESSION", "claude:stale-env")

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	err = runAsset([]string{"push", "--previews", dir, "--batch", "B1", "--session", "claude:explicit-session", "--dry-run", "--json"})
	_ = w.Close()
	os.Stdout = oldStdout
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ks asset push --session 应成功：%v", err)
	}
	var got struct {
		SessionKey string `json:"session_key"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("解析输出 JSON 失败：%v\n%s", err, string(out))
	}
	if got.SessionKey != "claude:explicit-session" {
		t.Fatalf("期望 session_key=claude:explicit-session，实际 %q", got.SessionKey)
	}
}
