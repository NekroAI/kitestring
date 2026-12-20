package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/fsperm"
)

func TestHTTPBridge_AuthInstanceAndOwnedCleanup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KS_HOME", home)
	d := makeTestDaemon(t, home)
	defer d.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", d.handleStatus)
	mux.HandleFunc("GET /instance", d.handleInstance)

	bridgePath := HTTPBridgePath()
	_, info, cleanup, err := startHTTPBridge(mux, bridgePath)
	if err != nil {
		t.Fatalf("startHTTPBridge failed: %v", err)
	}
	if !strings.HasPrefix(info.URL, "http://127.0.0.1:") || len(info.Token) < 32 || info.PID != os.Getpid() {
		t.Fatalf("unexpected bridge info: %+v", info)
	}
	priv, err := fsperm.IsPrivate(bridgePath)
	if err != nil || !priv {
		t.Fatalf("daemon.http.json must be private: priv=%v err=%v", priv, err)
	}

	// 未带令牌和错令牌一律 401
	resp, err := http.Get(info.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing bearer status = %d, want 401", resp.StatusCode)
	}

	reqBad, _ := http.NewRequest(http.MethodGet, info.URL+"/status", nil)
	reqBad.Header.Set("Authorization", "Bearer wrong-token")
	resp, err = http.DefaultClient.Do(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong bearer status = %d, want 401", resp.StatusCode)
	}

	// 正确令牌可访问 /status 与 /instance
	reqOK, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/instance?pid=%d", info.URL, os.Getpid()), nil)
	reqOK.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err = http.DefaultClient.Do(reqOK)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid bearer /instance status = %d, want 200", resp.StatusCode)
	}
	var out struct {
		Instance string `json:"instance"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out.Instance == "" || !instanceAlive(out.Instance) {
		t.Fatalf("expected live instance matching instanceAlive, got %q", out.Instance)
	}

	// 非法 pid 返回 400
	rec := httptest.NewRecorder()
	d.handleInstance(rec, httptest.NewRequest(http.MethodGet, "/instance?pid=abc", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid pid status = %d, want 400", rec.Code)
	}

	// 模拟新 daemon 已接管覆盖了文件：旧 cleanup 不应误删新文件
	newer := HTTPBridgeInfo{URL: "http://127.0.0.1:1", Token: "newer-token", PID: os.Getpid() + 1}
	if err := writeHTTPBridgeFile(bridgePath, newer); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if _, err := os.Stat(bridgePath); err != nil {
		t.Fatalf("cleanup deleted newer daemon's bridge file: %v", err)
	}

	// 本进程拥有时 cleanup 正常清理
	_, _, cleanup2, err := startHTTPBridge(mux, filepath.Join(home, "daemon2.http.json"))
	if err != nil {
		t.Fatal(err)
	}
	cleanup2()
	if _, err := os.Stat(filepath.Join(home, "daemon2.http.json")); !os.IsNotExist(err) {
		t.Fatalf("owned bridge file should be removed on cleanup, err=%v", err)
	}
}
