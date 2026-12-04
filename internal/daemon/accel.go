package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 设备上传下载文件走加速地址（R-554）。Hub 在下发的配置里带 accel_url（没设加速地址、关了设备链路或 Hub 是老版本时为空）。
// 走加速地址的只有文件：交证据 / 附图（POST /api/agent/files）、原型（POST /api/agent/prototypes）、资源库文件（POST /api/agent/assets/files）
// 和取用户附的文件（GET /api/agent/files/{id}）；接口 JSON 和长连接仍走主地址。请求带设备令牌请求头，不依赖 cookie。
//
// 回退：用加速地址前先探测（结果记 1 分钟）；探测、请求失败或超时，改用主地址重试，并记下约 10 分钟内不再用加速地址，到期后再探测。
// 上传要能重发，经加速地址的上传先把正文落到本机临时文件（accel-spool/），传完即删。

const (
	accelDownFor      = 10 * time.Minute
	accelProbeTTL     = time.Minute
	accelProbeTimeout = 3 * time.Second
)

type accelState struct {
	mu        sync.Mutex
	base      string
	downUntil time.Time
	probedAt  time.Time // 最近一次探测成功
	lastErr   string
	lastVia   string // accel / main：最近一次文件请求实际走的
	lastAt    time.Time
	now       func() time.Time
	probe     func(ctx context.Context, base string) error // 测试替换
	probeWait time.Duration
	onDown    func(base, reason string)       // 记不可用时写日志
	onChange  func(st protocol.DeviceAccel)   // 状态变化时上报 Hub（R-554）
	client    *http.Client
}

func newAccelState() *accelState {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 5 * time.Second
	tr.ResponseHeaderTimeout = 2 * time.Minute
	a := &accelState{now: time.Now, client: &http.Client{Transport: tr}, probeWait: accelProbeTimeout}
	a.probe = a.ping
	return a
}

// setBase 换加速地址（Hub 下发配置时）；地址变了清掉之前记的不可用。
func (a *accelState) setBase(base string) {
	if a == nil {
		return
	}
	base = strings.TrimSuffix(strings.TrimSpace(base), "/")
	a.mu.Lock()
	if base == a.base {
		a.mu.Unlock()
		return
	}
	a.base, a.downUntil, a.probedAt, a.lastErr = base, time.Time{}, time.Time{}, ""
	rep := a.reportLocked(a.now())
	cb := a.onChange
	a.mu.Unlock()
	if cb != nil {
		cb(rep)
	}
}

func (a *accelState) ping(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, a.probeWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/accel/ping", nil)
	if err != nil {
		return err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

// pick 返回这次文件请求该用的加速地址；空表示走主地址（没设、暂不可用或探测失败）。
func (a *accelState) pick(ctx context.Context) string {
	if a == nil { // 测试里直接拼的 Daemon 没有这一项：只走主地址
		return ""
	}
	a.mu.Lock()
	base, now := a.base, a.now()
	if base == "" || now.Before(a.downUntil) {
		a.mu.Unlock()
		return ""
	}
	fresh := now.Sub(a.probedAt) < accelProbeTTL
	a.mu.Unlock()
	if fresh {
		return base
	}
	if err := a.probe(ctx, base); err != nil {
		if ctx.Err() != nil {
			return ""
		}
		a.markDown(base, "检测失败："+err.Error())
		return ""
	}
	var rep protocol.DeviceAccel
	var cb func(protocol.DeviceAccel)
	a.mu.Lock()
	if a.base == base {
		now := a.now()
		wasOn := !a.probedAt.IsZero()
		a.probedAt = now
		a.downUntil = time.Time{}
		a.lastErr = ""
		if !wasOn {
			rep = a.reportLocked(now)
			cb = a.onChange
		}
	}
	a.mu.Unlock()
	if cb != nil {
		cb(rep)
	}
	return base
}

// markDown 记下加速地址暂不可用，约 10 分钟后再探测。
func (a *accelState) markDown(base, reason string) {
	a.mu.Lock()
	if a.base != base {
		a.mu.Unlock()
		return
	}
	now := a.now()
	a.downUntil, a.probedAt, a.lastErr = now.Add(accelDownFor), time.Time{}, reason
	rep := a.reportLocked(now)
	onDown, onChange := a.onDown, a.onChange
	a.mu.Unlock()
	if onDown != nil {
		go onDown(base, reason)
	}
	if onChange != nil {
		onChange(rep)
	}
}

func (a *accelState) noteVia(via string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.base == "" {
		return
	}
	a.lastVia, a.lastAt = via, a.now()
}

// status 给 ks status：state 为 off（没设或设备链路关了）/ on（在用加速地址）/ down（已回退主地址）/ unknown（还没用过）。
func (a *accelState) status() map[string]any {
	if a == nil {
		return map[string]any{"state": "off"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := map[string]any{"base": a.base}
	now := a.now()
	switch {
	case a.base == "":
		st["state"] = "off"
	case now.Before(a.downUntil):
		st["state"] = "down"
		st["retry_at"] = a.downUntil.Format(time.RFC3339)
	case !a.probedAt.IsZero():
		st["state"] = "on"
	default:
		st["state"] = "unknown"
	}
	if a.lastErr != "" {
		st["last_error"] = a.lastErr
	}
	if a.lastVia != "" {
		st["last_via"] = a.lastVia
		st["last_at"] = a.lastAt.Format(time.RFC3339)
	}
	return st
}

func briefAccelErr(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	r := []rune(s)
	if len(r) > 160 {
		return string(r[:160]) + "…"
	}
	return s
}

func (a *accelState) reportLocked(now time.Time) protocol.DeviceAccel {
	switch {
	case a.base == "":
		return protocol.DeviceAccel{State: "off"}
	case now.Before(a.downUntil):
		t := a.downUntil
		return protocol.DeviceAccel{State: "down", RetryAt: &t, LastError: briefAccelErr(a.lastErr)}
	case !a.probedAt.IsZero():
		return protocol.DeviceAccel{State: "on"}
	default:
		return protocol.DeviceAccel{State: "unknown"}
	}
}

// report 构造上报给 Hub 的加速地址状态（R-554）。
func (a *accelState) report() protocol.DeviceAccel {
	if a == nil {
		return protocol.DeviceAccel{State: "off"}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reportLocked(a.now())
}

// probeDue 返回当前是否需要主动探测，以及若处于回退冷却期需等多久再探测。
func (a *accelState) probeDue() (need bool, wait time.Duration) {
	if a == nil {
		return false, 0
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.base == "" {
		return false, 0
	}
	now := a.now()
	if now.Before(a.downUntil) {
		return false, a.downUntil.Sub(now)
	}
	return a.probedAt.IsZero(), 0
}

// accelRetry：加速地址回这些状态时改用主地址重试；down 表示同时记下暂不可用。
// 404 对取文件可能只是文件不存在（主地址也一样），不记不可用；对上传说明加速地址没接到这个 Hub。
func accelRetry(method string, code int) (retry, down bool) {
	switch {
	case code >= 500, code == http.StatusUnauthorized, code == http.StatusMethodNotAllowed, code == http.StatusMisdirectedRequest:
		return true, true
	case code == http.StatusNotFound:
		return true, method != http.MethodGet
	}
	return false, false
}

// fileDo 发一次文件请求：先试加速地址，失败或超时改主地址重试。body 每次调用给一份新的正文（GET 传 nil）。
// path 是 Hub 上的路径（/api/agent/...）；hdr 里的头原样带上，Authorization 换成设备令牌。
func (d *Daemon) fileDo(ctx context.Context, method, path string, hdr http.Header, size int64, body func() (io.ReadCloser, error)) (*http.Response, error) {
	send := func(base string, client *http.Client) (*http.Response, error) {
		var rd io.ReadCloser
		if body != nil {
			var err error
			if rd, err = body(); err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(base, "/")+path, rd)
		if err != nil {
			if rd != nil {
				rd.Close()
			}
			return nil, err
		}
		for k, v := range hdr {
			req.Header[k] = v
		}
		if size >= 0 && rd != nil {
			req.ContentLength = size
		}
		req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
		return client.Do(req)
	}
	if base := d.accel.pick(ctx); base != "" {
		resp, err := send(base, d.accel.client)
		if err == nil {
			retry, down := accelRetry(method, resp.StatusCode)
			if !retry {
				d.accel.noteVia("accel")
				return resp, nil
			}
			reason := fmt.Sprintf("加速线路返回 HTTP %d", resp.StatusCode)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			if down {
				d.accel.markDown(base, reason)
			}
			d.log.Warn("加速线路文件请求失败，切回主线路", "path", path, "reason", reason)
		} else {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			d.accel.markDown(base, "请求失败："+err.Error())
			d.log.Warn("加速线路不可用，切回主线路，约 10 分钟后重新检测", "path", path, "err", err)
		}
	}
	resp, err := send(d.currentHubURL(), http.DefaultClient)
	if err == nil {
		d.accel.noteVia("main")
	}
	return resp, err
}

// accelSpoolDir 放经加速地址上传时落盘的正文。
func accelSpoolDir() string { return filepath.Join(Home(), "accel-spool") }

// handleFileProxy 代理 ks 的文件请求（上传证据 / 附图 / 原型 / 资源库文件、取附件）：没有可用的加速地址时与原来一样直接转给主地址；
// 有时先落盘正文，经 fileDo 发出（失败改主地址重发）。
func (d *Daemon) handleFileProxy(w http.ResponseWriter, r *http.Request) {
	if d.accel.pick(r.Context()) == "" {
		d.accel.noteVia("main")
		d.proxy.ServeHTTP(w, r)
		return
	}
	hdr := r.Header.Clone()
	for _, k := range []string{"Authorization", "Connection", "Keep-Alive", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Content-Length"} {
		hdr.Del(k)
	}
	var size int64 = -1
	var body func() (io.ReadCloser, error)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if err := os.MkdirAll(accelSpoolDir(), 0o700); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		tmp, err := os.CreateTemp(accelSpoolDir(), "up-*")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer os.Remove(tmp.Name())
		n, err := io.Copy(tmp, r.Body)
		tmp.Close()
		if err != nil {
			http.Error(w, "读取上传内容失败："+err.Error(), http.StatusBadRequest)
			return
		}
		size = n
		name := tmp.Name()
		body = func() (io.ReadCloser, error) { return os.Open(name) }
	}
	path := "/api" + r.URL.Path
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}
	resp, err := d.fileDo(r.Context(), r.Method, path, hdr, size, body)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		http.Error(w, "无法连接 Kitestring Hub："+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, v := range resp.Header {
		if k == "Connection" || k == "Keep-Alive" || k == "Transfer-Encoding" {
			continue
		}
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
