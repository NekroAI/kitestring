package hub

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/copyrules"
)

// R-367：附件目录检查不阻塞监听。没有授权（EPERM）或检查卡住（等 macOS 授权弹窗）时 Hub 照常监听、拒收上传、
// 设置页说明原因和怎么授权；目录恢复后自动恢复，不用重启。

// fakeFilesStat 让对 dir 的检查按 fn 返回，其它路径照常；测试结束恢复。
func fakeFilesStat(t *testing.T, dir string, fn func() (os.FileInfo, error)) {
	t.Helper()
	old, oldTimeout, oldEvery := filesStat, filesProbeTimeout, filesRecheckEvery
	filesProbeTimeout, filesRecheckEvery = 200*time.Millisecond, 50*time.Millisecond
	filesStat = func(p string) (os.FileInfo, error) {
		if p == dir {
			return fn()
		}
		return os.Stat(p)
	}
	t.Cleanup(func() { filesStat, filesProbeTimeout, filesRecheckEvery = old, oldTimeout, oldEvery })
}

// startHub 用 Start 在空闲端口上起 Hub（与 ks hub serve 一样），等到能连上为止；连不上说明启动被挡住了。
func startHub(t *testing.T, h *Hub) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.Start(ctx, addr, nil) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err == nil {
			c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("Hub 没有开始监听：启动被附件目录检查挡住了")
}

func waitFilesOK(t *testing.T, h *Hub) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h.files.mu.Lock()
		ok := h.files.checked && h.files.reason == "" && h.files.probing == nil
		h.files.mu.Unlock()
		if ok {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("目录恢复后应自动变为可用")
}

func TestStorageNoPermissionStillListens(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "ext")
	if err := os.Mkdir(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	denied := true
	fakeFilesStat(t, ext, func() (os.FileInfo, error) {
		mu.Lock()
		defer mu.Unlock()
		if denied {
			return nil, &fs.PathError{Op: "stat", Path: ext, Err: syscall.EPERM}
		}
		return os.Stat(ext)
	})
	e := newStorageEnv(t, ext)
	startHub(t, e.h)
	if code, body := e.upload("a.txt", []byte("x")); code != http.StatusServiceUnavailable || !strings.Contains(body, "无法上传") {
		t.Fatalf("没有授权时应拒收上传：%d %s", code, body)
	}
	v := e.storage()
	if v.OK || !strings.Contains(v.Reason, ext) {
		t.Fatalf("设置页应显示不可用：%+v", v)
	}
	if runtime.GOOS == "darwin" {
		if !strings.Contains(v.Reason, "macOS 未允许访问") || !strings.Contains(v.Hint, "完全磁盘访问权限") || !strings.Contains(v.Hint, "ks-launcher") {
			t.Fatalf("macOS 上应说明怎么授权：%+v", v)
		}
	}
	// 授权之后：后台定期重查，自动恢复
	mu.Lock()
	denied = false
	mu.Unlock()
	waitFilesOK(t, e.h)
	e.uploadOK("a.txt", []byte("x"))
	if v := e.storage(); !v.OK || v.Hint != "" {
		t.Fatalf("恢复后应可用：%+v", v)
	}
}

func TestStorageStalledCheckStillListens(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "ext")
	if err := os.Mkdir(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	fakeFilesStat(t, ext, func() (os.FileInfo, error) {
		<-release // 模拟等系统授权弹窗：一直不返回
		return os.Stat(ext)
	})
	e := newStorageEnv(t, ext) // 里面的 CheckFiles 最多等 filesProbeTimeout
	start := time.Now()
	startHub(t, e.h)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("启动不应等附件目录检查：%v", d)
	}
	// 检查卡住时：上传和设置页立即返回，不叠加等待
	t0 := time.Now()
	if code, body := e.upload("a.txt", []byte("x")); code != http.StatusServiceUnavailable || !strings.Contains(body, "无响应") {
		t.Fatalf("检查卡住时应拒收上传：%d %s", code, body)
	}
	v := e.storage()
	if v.OK || !strings.Contains(v.Reason, "无响应") {
		t.Fatalf("设置页应显示检查无响应：%+v", v)
	}
	if runtime.GOOS == "darwin" && (!strings.Contains(v.Reason, "推测") || !strings.Contains(v.Hint, "允许")) {
		t.Fatalf("macOS 上应提示可能在等授权：%+v", v)
	}
	if d := time.Since(t0); d > time.Second {
		t.Fatalf("上一次检查已超时，不应再等：%v", d)
	}
	// 弹窗点了允许：卡住的那次检查返回，状态自动恢复
	once.Do(func() { close(release) })
	waitFilesOK(t, e.h)
	e.uploadOK("b.txt", []byte("y"))
}

// syncBuffer 是并发安全的日志缓冲，供测试断言 Hub 日志内容。
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// R-629 验收标准 1：首次探测卡死不返回时，超过重试间隔后另起新探测可把状态自动恢复为可用，上传恢复，日志与界面写明无响应时长。
func TestStorageStallRetryRecoversWhileFirstProbeStillBlocked(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "ext")
	if err := os.Mkdir(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	oldRetry, oldMax := filesStallRetry, filesMaxStuck
	filesStallRetry, filesMaxStuck = 120*time.Millisecond, 4
	t.Cleanup(func() { filesStallRetry, filesMaxStuck = oldRetry, oldMax })

	blockFirst := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(blockFirst) }) })

	var calls atomic.Int32
	fakeFilesStat(t, ext, func() (os.FileInfo, error) {
		n := calls.Add(1)
		if n == 1 {
			<-blockFirst // 模拟首次探测永久卡在 stat
			return nil, &fs.PathError{Op: "stat", Path: ext, Err: syscall.EIO}
		}
		return os.Stat(ext)
	})
	filesProbeTimeout, filesRecheckEvery = 80*time.Millisecond, 40*time.Millisecond

	e := newStorageEnv(t, ext)
	var logs syncBuffer
	e.h.log = slog.New(slog.NewTextHandler(&logs, nil))
	// 把无响应起点回调 2 分钟，验证界面和日志按实际持续时长展示
	e.h.files.mu.Lock()
	e.h.files.stalledSince = time.Now().Add(-2 * time.Minute)
	e.h.files.nextRetryAt = time.Now().Add(filesStallRetry)
	e.h.files.mu.Unlock()

	// 冷却期内立即返回当前状态，写明已无响应时长，且不发起第 2 次探测
	v := e.storage()
	if v.OK || !strings.Contains(v.Reason, "已无响应 2 分钟") {
		t.Fatalf("冷却期内设置页应显示已无响应时长：%+v", v)
	}
	if calls.Load() != 1 {
		t.Fatalf("冷却期内不应叠加新探测：calls=%d", calls.Load())
	}

	// 启动后台 filesWatch：超过 filesStallRetry 后自动另起新探测，即便首次探测仍阻塞也恢复为可用
	startHub(t, e.h)
	waitFilesOK(t, e.h)
	e.uploadOK("recovered.txt", []byte("ok"))
	if v := e.storage(); !v.OK || v.Reason != "" || v.Hint != "" {
		t.Fatalf("另起新探测成功后存储状态应恢复可用：%+v", v)
	}
	logStr := logs.String()
	for _, want := range []string{"附件目录检查持续无响应，另起新探测", "stalled_for=", "附件目录已恢复可用"} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("日志缺少 %q：\n%s", want, logStr)
		}
	}

	// 此前卡住的第 1 次探测最终返回错误时，不应覆写已恢复的可用状态，且 activeProbes 归零
	releaseOnce.Do(func() { close(blockFirst) })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		e.h.files.mu.Lock()
		active := e.h.files.activeProbes
		reason := e.h.files.reason
		e.h.files.mu.Unlock()
		if active == 0 {
			if reason != "" {
				t.Fatalf("旧探测迟到返回错误不应覆写已恢复状态：%q", reason)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("旧探测退出后 activeProbes 应归零")
}

// R-629 验收标准 1、2：持续卡住期间并发探测 goroutine 数严格受 filesMaxStuck 限制（不无限叠加），阻塞解除后自动恢复。
func TestStorageStallCapsConcurrentProbesAndRecoversWhenUnblocked(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "ext")
	if err := os.Mkdir(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	oldRetry, oldMax := filesStallRetry, filesMaxStuck
	filesStallRetry, filesMaxStuck = 30*time.Millisecond, 3
	t.Cleanup(func() { filesStallRetry, filesMaxStuck = oldRetry, oldMax })

	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	var started atomic.Int32
	fakeFilesStat(t, ext, func() (os.FileInfo, error) {
		started.Add(1)
		<-release
		return os.Stat(ext)
	})
	filesProbeTimeout, filesRecheckEvery = 40*time.Millisecond, 25*time.Millisecond

	e := newStorageEnv(t, ext)
	var logs syncBuffer
	e.h.log = slog.New(slog.NewTextHandler(&logs, nil))

	// 跨过多个重试窗口并发高频调用 CheckFiles，总探测 goroutine 绝不超过 filesMaxStuck
	for round := 0; round < 8; round++ {
		time.Sleep(filesStallRetry + 10*time.Millisecond)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = e.h.CheckFiles()
			}()
		}
		wg.Wait()
		if n := started.Load(); n > int32(filesMaxStuck) {
			t.Fatalf("卡住期间探测 goroutine 超过上限 %d：started=%d", filesMaxStuck, n)
		}
	}
	if started.Load() != int32(filesMaxStuck) {
		t.Fatalf("期望启动恰好 %d 个探测并触顶，实际 %d", filesMaxStuck, started.Load())
	}
	e.h.files.mu.Lock()
	active := e.h.files.activeProbes
	e.h.files.mu.Unlock()
	if active != filesMaxStuck {
		t.Fatalf("activeProbes 应为 %d，实际 %d", filesMaxStuck, active)
	}
	if !strings.Contains(logs.String(), "已达并发上限") || !strings.Contains(logs.String(), "stuck_probes=3") {
		t.Fatalf("触顶时应记录并发上限日志：\n%s", logs.String())
	}

	// 阻塞解除后自动恢复，activeProbes 归零，上传可用
	releaseOnce.Do(func() { close(release) })
	waitFilesOK(t, e.h)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		e.h.files.mu.Lock()
		a := e.h.files.activeProbes
		e.h.files.mu.Unlock()
		if a == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.h.files.mu.Lock()
	if e.h.files.activeProbes != 0 {
		e.h.files.mu.Unlock()
		t.Fatalf("解除阻塞后 activeProbes 应归零，实际 %d", e.h.files.activeProbes)
	}
	e.h.files.mu.Unlock()
	e.uploadOK("after-unblock.txt", []byte("ok"))
}

// R-629 边界竞态：第 1 次探测超时后又起了第 2 次也卡住；随后第 1 次探测先返回成功时应立即恢复，且第 2 次迟到返回错误不覆写恢复结果。
func TestStorageStallAbandonedProbeRecoveryWins(t *testing.T) {
	ext := filepath.Join(t.TempDir(), "ext")
	if err := os.Mkdir(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	oldRetry, oldMax := filesStallRetry, filesMaxStuck
	filesStallRetry, filesMaxStuck = 30*time.Millisecond, 4
	t.Cleanup(func() { filesStallRetry, filesMaxStuck = oldRetry, oldMax })

	rel1, rel2 := make(chan struct{}), make(chan struct{})
	var o1, o2 sync.Once
	t.Cleanup(func() {
		o1.Do(func() { close(rel1) })
		o2.Do(func() { close(rel2) })
	})

	var calls atomic.Int32
	fakeFilesStat(t, ext, func() (os.FileInfo, error) {
		switch calls.Add(1) {
		case 1:
			<-rel1
			return os.Stat(ext)
		case 2:
			<-rel2
			return nil, &fs.PathError{Op: "stat", Path: ext, Err: syscall.EIO}
		default:
			return os.Stat(ext)
		}
	})
	filesProbeTimeout, filesRecheckEvery = 40*time.Millisecond, 25*time.Millisecond

	e := newStorageEnv(t, ext) // 触发第 1 次探测超时
	time.Sleep(filesStallRetry + 15*time.Millisecond)
	if err := e.h.CheckFiles(); err == nil { // 触发第 2 次探测也超时
		t.Fatal("第 2 次探测也卡住时应仍返回错误")
	}
	if calls.Load() != 2 {
		t.Fatalf("应已发起 2 次探测，实际 %d", calls.Load())
	}

	// 第 1 次探测先返回成功：立即恢复可用
	o1.Do(func() { close(rel1) })
	waitFilesOK(t, e.h)

	// 第 2 次探测随后返回错误：不应覆写已恢复的可用状态
	o2.Do(func() { close(rel2) })
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		e.h.files.mu.Lock()
		a := e.h.files.activeProbes
		r := e.h.files.reason
		e.h.files.mu.Unlock()
		if a == 0 {
			if r != "" {
				t.Fatalf("迟到的第 2 次探测不应覆写恢复后的状态：%q", r)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.uploadOK("win.txt", []byte("ok"))
}

// R-629：无响应时长格式与设置页展示文案通过 copywriting.md 规则检查。
func TestStorageStallDurationFormatAndCopyRules(t *testing.T) {
	for d, want := range map[time.Duration]string{
		200 * time.Millisecond:              "1 秒",
		5 * time.Second:                     "5 秒",
		42 * time.Second:                    "42 秒",
		2*time.Minute + 15*time.Second:      "2 分钟",
		time.Hour + 5*time.Minute:           "1 小时 5 分钟",
	} {
		if got := formatStalledDuration(d); got != want {
			t.Errorf("formatStalledDuration(%v) = %q，期望 %q", d, got, want)
		}
	}
	r, err := copyrules.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []time.Duration{5 * time.Second, 3 * time.Minute} {
		reason, hint := stalledReason("/Volumes/Data/files", d)
		if bad := r.Check(reason); len(bad) > 0 {
			t.Errorf("stalledReason(%v) reason「%s」未通过 copyrules：%s", d, reason, strings.Join(bad, "；"))
		}
		if hint != "" {
			if bad := r.Check(hint); len(bad) > 0 {
				t.Errorf("stalledReason(%v) hint「%s」未通过 copyrules：%s", d, hint, strings.Join(bad, "；"))
			}
		}
	}
}
