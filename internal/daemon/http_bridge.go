package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/fsperm"
)

// HTTPBridgeInfo 描述本机回环 HTTP 通道的地址与一次性 Bearer 令牌。
// 主要用于 Windows 上 Node.js（DSH Host 插件）访问本机 daemon：Node/libuv 在 Windows 上
// 无法通过 socketPath 连接 Go 创建的 AF_UNIX daemon.sock，改走仅限本机 127.0.0.1 + 私有令牌文件。
type HTTPBridgeInfo struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// HTTPBridgePath 返回本机回环 HTTP 通道描述文件的路径。
func HTTPBridgePath() string { return filepath.Join(Home(), "daemon.http.json") }

// shouldStartHTTPBridge 判断是否启动本机回环 HTTP 通道：Windows 默认开启，其他平台可通过环境变量启用（便于联调与单测）。
func shouldStartHTTPBridge() bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return strings.TrimSpace(os.Getenv("KS_DAEMON_HTTP_BRIDGE")) == "1"
}

func randomBridgeToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func bearerAuthMiddleware(token string, next http.Handler) http.Handler {
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		const prefix = "Bearer "
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, prefix) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		got := []byte(strings.TrimPrefix(auth, prefix))
		if len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeHTTPBridgeFile(path string, info HTTPBridgeInfo) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".daemon.http-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := fsperm.Private(tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	ok = true
	return fsperm.Private(path)
}

func removeHTTPBridgeFileIfOwned(path string, pid int, token string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cur HTTPBridgeInfo
	if json.Unmarshal(b, &cur) != nil {
		return
	}
	if cur.PID == pid && cur.Token == token {
		_ = os.Remove(path)
	}
}

// startHTTPBridge 启动仅限本机 127.0.0.1 的带令牌 HTTP 服务，并将地址与令牌写入 path。
func startHTTPBridge(handler http.Handler, path string) (*http.Server, HTTPBridgeInfo, func(), error) {
	token, err := randomBridgeToken()
	if err != nil {
		return nil, HTTPBridgeInfo{}, nil, fmt.Errorf("生成本机通道令牌失败：%w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, HTTPBridgeInfo{}, nil, fmt.Errorf("监听本机回环端口失败：%w", err)
	}
	info := HTTPBridgeInfo{
		URL:   "http://" + ln.Addr().String(),
		Token: token,
		PID:   os.Getpid(),
	}
	if err := writeHTTPBridgeFile(path, info); err != nil {
		_ = ln.Close()
		return nil, HTTPBridgeInfo{}, nil, fmt.Errorf("写入 %s 失败：%w", path, err)
	}
	srv := &http.Server{
		Handler:           bearerAuthMiddleware(token, handler),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	cleanup := func() {
		_ = srv.Close()
		removeHTTPBridgeFileIfOwned(path, info.PID, info.Token)
	}
	return srv, info, cleanup, nil
}

// handleInstance 返回指定 PID 与 instanceAlive 同格式的进程实例标识（"<pid>@<lstart>"）。
// Windows 等缺少 ps 命令的环境下，宿主插件（如 DSH）可通过此接口获取自身实例标识。
func (d *Daemon) handleInstance(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.URL.Query().Get("pid"))
	pid, err := strconv.Atoi(raw)
	if err != nil || pid <= 0 {
		http.Error(w, "pid 须为正整数", http.StatusBadRequest)
		return
	}
	_, start, _, ok := procQuery(pid)
	inst := ""
	if ok && start != "" {
		inst = fmt.Sprintf("%d@%s", pid, start)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"instance": inst})
}
