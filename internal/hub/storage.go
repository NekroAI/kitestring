package hub

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/danielgtaylor/huma/v2"
)

// 附件存储（R-353）：附件、原型包、缩略图都写在 filesDir。
// 默认是数据库旁的 files，第一次用到时自动建好；用 ks hub serve --files-dir / KS_FILES_DIR 指定时（例如外置硬盘），
// 目录必须已经存在——绝不自动创建：外置盘没挂上时挂载点下建目录会悄悄写到系统盘。
// 检查「存在、是目录、能写」：不可用时拒收上传、日志写原因、设置页显示原因，Hub 其余功能照常。
// 改了目录、旧附件还没搬过去时，读取回落到原来的默认目录（只读，不往那里写），已有附件照常能看。
//
// 检查绝不阻塞 Hub 启动（R-367）：macOS 上 launchd 起的进程访问外置硬盘要隐私授权，没授权时文件操作会一直卡住、
// 等系统弹窗。所以检查在后台进行、最多等 filesProbeTimeout；超时就按「不可用」处理，那次检查返回后自动更新状态。
// 启动后先查一次（不等它），不可用时每 filesRecheckEvery 再查一次，上传前、打开设置页时也会查，目录恢复后无需重启。

var (
	filesProbeTimeout = 5 * time.Second  // 单次检查最多等多久
	filesRecheckEvery = 30 * time.Second // 不可用时多久重查一次
	filesStallRetry   = 30 * time.Second // 上一次检查超时无响应后，至少隔多久允许另起一次新探测（R-629）
	filesMaxStuck     = 4                // 同时仍在无响应中的探测 goroutine 上限，防止永久阻塞时无限叠加（R-629）
	filesStat         = os.Stat          // 测试替换：模拟没有授权、卡住
)

type filesState struct {
	mu             sync.Mutex
	strict         bool          // 显式指定的目录：不自动创建
	fallback       string        // 只读回落目录（原来的默认目录）
	reason         string        // 最近一次检查不可用的原因；空 = 可用
	hint           string        // 不可用时怎么处理（目前只有 macOS 的访问授权）
	checked        bool
	probing        chan struct{} // 当前跟踪的检查，结束时关闭；nil = 没有
	probeSeq       uint64        // 递增序号，区分已放弃重探的旧探测 goroutine（R-629）
	probeStartedAt time.Time     // 当前探测发起时间
	activeProbes   int           // 尚未返回的全部后台探测 goroutine 数（含已超时的），受 filesMaxStuck 限制（R-629）
	stalled        bool                // 当前探测已超时无响应（多半在等系统授权或磁盘暂挂）
	stalledSince   time.Time           // 连续无响应起点（首次超时探测发起时间，恢复后清零）
	nextRetryAt    time.Time           // 允许下一次另起新探测的最早时间
	authBlocked    bool                // macOS 授权拦截或超时无响应（R-642）
	waiters        map[string]struct{} // 不可用期间上传受阻的会话键，恢复后通知重试（R-642）
}

// ConfigureFilesDir 指定附件目录（--files-dir / KS_FILES_DIR）：目录必须已存在，不自动创建。
// fallback 是原来的默认目录，找不到的旧附件从那里只读。
func (h *Hub) ConfigureFilesDir(dir, fallback string) {
	h.filesDir = dir
	h.files.mu.Lock()
	h.files.strict = true
	if fallback != "" && filepath.Clean(fallback) != filepath.Clean(dir) {
		h.files.fallback = fallback
	}
	h.files.mu.Unlock()
}

// CheckFiles 检查附件目录（最多等 filesProbeTimeout），返回不可用的原因。
func (h *Hub) CheckFiles() error { return h.checkFiles() }

// filesWatch 在 Hub 启动后定期检查附件目录（正常与异常均按周期巡查），发现不可用 1 分钟内告警、恢复后自动可用（R-367、R-642）。
func (h *Hub) filesWatch(ctx context.Context) {
	if h.filesDir == "" {
		return
	}
	_ = h.checkFiles()
	t := time.NewTicker(filesRecheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = h.checkFiles()
		}
	}
}

// checkFiles 检查附件目录可不可用，返回不可用的原因（中文，直接显示给用户）；状态变化时写日志（带系统原始错误）。
// 检查在后台进行，最多等 filesProbeTimeout；上一次检查已超时还没返回时：
//   - 在 filesStallRetry 冷却期内立即返回当前状态（附最新已持续时长），不叠加等待；
//   - 超过 filesStallRetry 且在跑的卡住探测数未达 filesMaxStuck 时，允许另起一次新探测，成功即恢复可用（R-629）；
//   - 达到 filesMaxStuck 上限时不再新建 goroutine，记录日志并等待已有探测返回。
func (h *Hub) checkFiles() error {
	now := time.Now()
	h.files.mu.Lock()
	launch := false
	if h.files.probing != nil && h.files.stalled {
		stalledFor := h.stalledForLocked(now)
		if now.Before(h.files.nextRetryAt) {
			reason, hint := stalledReason(h.filesDir, stalledFor)
			h.files.reason, h.files.hint = reason, hint
			err := h.files.errLocked()
			h.files.mu.Unlock()
			return err
		}
		if h.files.activeProbes >= filesMaxStuck {
			reason, hint := stalledReason(h.filesDir, stalledFor)
			h.files.reason, h.files.hint = reason, hint
			h.files.nextRetryAt = now.Add(filesStallRetry)
			h.log.Warn("附件目录检查持续无响应，已达并发上限，等待已有探测返回",
				"dir", h.filesDir, "stalled_for", formatStalledDuration(stalledFor), "stuck_probes", h.files.activeProbes)
			err := h.files.errLocked()
			h.files.mu.Unlock()
			return err
		}
		h.log.Warn("附件目录检查持续无响应，另起新探测",
			"dir", h.filesDir, "stalled_for", formatStalledDuration(stalledFor), "stuck_probes", h.files.activeProbes)
		launch = true
	} else if h.files.probing == nil {
		launch = true
	}
	if launch {
		done := make(chan struct{})
		h.files.probeSeq++
		seq := h.files.probeSeq
		h.files.probing = done
		h.files.probeStartedAt = now
		h.files.stalled = false
		h.files.activeProbes++
		dir, strict := h.filesDir, h.files.strict
		go func() {
			reason, hint, raw := probeFiles(dir, strict)
			var notifySync bool
			var syncOK, syncMacAuth bool
			var syncReason, syncHint string
			var syncWaiters []string
			h.files.mu.Lock()
			h.files.activeProbes--
			switch {
			case h.files.probeSeq == seq:
				// 当前跟踪的探测正常返回（含超时后恢复）
				var stalledFor time.Duration
				if reason == "" && !h.files.stalledSince.IsZero() {
					stalledFor = time.Since(h.files.stalledSince)
				}
				h.files.probing = nil
				h.files.stalled = false
				h.files.stalledSince = time.Time{}
				h.files.nextRetryAt = time.Time{}
				macAuth := isMacStorageAuthErr(raw, false)
				notifySync, syncOK, syncReason, syncHint, syncMacAuth, syncWaiters = h.recordFilesLocked(reason, hint, raw, stalledFor, macAuth)
			case h.files.stalled && reason == "":
				// 已被放弃重探的旧探测率先返回可用，直接恢复并使正在卡住的新探测结果失效
				stalledFor := h.stalledForLocked(time.Now())
				h.files.probeSeq++
				h.files.probing = nil
				h.files.stalled = false
				h.files.stalledSince = time.Time{}
				h.files.nextRetryAt = time.Time{}
				notifySync, syncOK, syncReason, syncHint, syncMacAuth, syncWaiters = h.recordFilesLocked("", "", nil, stalledFor, false)
			}
			h.files.mu.Unlock()
			if notifySync {
				h.syncStorageAlert(syncOK, syncReason, syncHint, syncMacAuth, syncWaiters)
			}
			close(done)
		}()
	}
	done := h.files.probing
	seq := h.files.probeSeq
	startedAt := h.files.probeStartedAt
	h.files.mu.Unlock()

	timer := time.NewTimer(filesProbeTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		var notifySync bool
		var syncOK, syncMacAuth bool
		var syncReason, syncHint string
		var syncWaiters []string
		h.files.mu.Lock()
		if h.files.probing == done && h.files.probeSeq == seq && !h.files.stalled { // 还没返回
			t := time.Now()
			h.files.stalled = true
			if h.files.stalledSince.IsZero() {
				h.files.stalledSince = startedAt
			}
			h.files.nextRetryAt = t.Add(filesStallRetry)
			stalledFor := h.stalledForLocked(t)
			reason, hint := stalledReason(h.filesDir, stalledFor)
			macAuth := isMacStorageAuthErr(nil, true)
			notifySync, syncOK, syncReason, syncHint, syncMacAuth, syncWaiters = h.recordFilesLocked(reason, hint, fmt.Errorf("检查超过 %s 未返回", filesProbeTimeout), stalledFor, macAuth)
		}
		h.files.mu.Unlock()
		if notifySync {
			h.syncStorageAlert(syncOK, syncReason, syncHint, syncMacAuth, syncWaiters)
		}
	}
	h.files.mu.Lock()
	defer h.files.mu.Unlock()
	return h.files.errLocked()
}

func (h *Hub) stalledForLocked(now time.Time) time.Duration {
	if h.files.stalledSince.IsZero() {
		return filesProbeTimeout
	}
	d := now.Sub(h.files.stalledSince)
	if d < filesProbeTimeout {
		return filesProbeTimeout
	}
	return d
}

func (f *filesState) errLocked() error {
	if f.reason != "" {
		return errors.New(f.reason)
	}
	return nil
}

func isMacStorageAuthErr(raw error, stalled bool) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	if stalled {
		return true
	}
	return errors.Is(raw, syscall.EPERM) || errors.Is(raw, fs.ErrPermission)
}

// recordFilesLocked 记下检查结果，状态变化时写日志，并返回是否需要在锁外同步告警与通知等待会话（R-642）。
func (h *Hub) recordFilesLocked(reason, hint string, raw error, stalledFor time.Duration, macAuth bool) (needSync bool, ok bool, outReason, outHint string, outMacAuth bool, waiters []string) {
	prevBad := h.files.reason != ""
	prevReason := h.files.reason
	if !h.files.checked || reason != h.files.reason || (reason != "" && stalledFor > 0) {
		switch {
		case reason != "" && stalledFor > 0:
			h.log.Warn("附件目录不可用，拒收上传",
				"dir", h.filesDir, "reason", reason, "stalled_for", formatStalledDuration(stalledFor),
				"stuck_probes", h.files.activeProbes, "err", raw)
		case reason != "":
			h.log.Warn("附件目录不可用，拒收上传", "dir", h.filesDir, "reason", reason, "err", raw)
		case h.files.checked && stalledFor > 0:
			h.log.Info("附件目录已恢复可用", "dir", h.filesDir, "stalled_for", formatStalledDuration(stalledFor))
		case h.files.checked:
			h.log.Info("附件目录已恢复可用", "dir", h.filesDir)
		default:
			h.log.Info("附件目录", "dir", h.filesDir)
		}
	}
	wasChecked := h.files.checked
	h.files.checked, h.files.reason, h.files.hint, h.files.authBlocked = true, reason, hint, macAuth
	if reason != "" {
		if !wasChecked || reason != prevReason || !prevBad {
			return true, false, reason, hint, macAuth, nil
		}
		return false, false, "", "", false, nil
	}
	// 恢复可用或启动首次检查即正常（消除上次运行遗留的 active 告警）
	if prevBad || !wasChecked {
		if len(h.files.waiters) > 0 {
			waiters = make([]string, 0, len(h.files.waiters))
			for k := range h.files.waiters {
				waiters = append(waiters, k)
			}
			h.files.waiters = nil
		}
		return true, true, "", "", false, waiters
	}
	return false, true, "", "", false, nil
}

// probeFiles 返回显示给用户的原因、处理办法和系统原始错误（只写日志）；原因为空表示可用。
// 可能卡住（等 macOS 授权），只在后台 goroutine 里调用。
func probeFiles(dir string, strict bool) (string, string, error) {
	if dir == "" {
		return "未配置附件目录", "", nil
	}
	st, err := filesStat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if strict {
			return fmt.Sprintf("附件目录 %s 不存在，外置硬盘可能未挂载", dir), "", err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			r, hint := permReason("无法创建附件目录 %s", dir, err)
			return r, hint, err
		}
		st, err = filesStat(dir)
	}
	if err != nil {
		r, hint := permReason("无法读取附件目录 %s", dir, err)
		return r, hint, err
	}
	if !st.IsDir() {
		return fmt.Sprintf("附件目录 %s 不是文件夹", dir), "", nil
	}
	f, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		r, hint := permReason("附件目录 %s 无法写入", dir, err)
		return r, hint, err
	}
	f.Close()
	os.Remove(f.Name())
	return "", "", nil
}

// permReason 把常见的系统错误换成中文原因；macOS 上的 EPERM（Operation not permitted）是隐私授权拦下的，附上授权办法。
func permReason(format, dir string, err error) (string, string) {
	reason := fmt.Sprintf(format, dir)
	switch {
	case runtime.GOOS == "darwin" && errors.Is(err, syscall.EPERM):
		return reason + "（macOS 未允许访问）", authHint()
	case errors.Is(err, fs.ErrPermission):
		return reason + "（没有权限）", ""
	}
	return reason, ""
}

// formatStalledDuration 把无响应持续时长格式化为中文（遵循 docs/copywriting.md 空格规范，R-629）。
func formatStalledDuration(d time.Duration) string {
	if d < time.Second {
		return "1 秒"
	}
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d/time.Second))
	}
	return humanMinutes(d)
}

// stalledReason 是检查超时无响应时的原因和处理办法，写明已持续无响应多久（R-629）。
func stalledReason(dir string, stalledFor time.Duration) (string, string) {
	dur := stalledFor
	if dur < filesProbeTimeout {
		dur = filesProbeTimeout
	}
	reason := fmt.Sprintf("检查附件目录 %s 已无响应 %s", dir, formatStalledDuration(dur))
	if runtime.GOOS == "darwin" {
		return reason + "，推测正等待 macOS 的访问授权", "这台 Mac 上如有询问是否允许访问的弹窗，选择允许。" + authHint()
	}
	return reason + "，外置硬盘可能无响应", ""
}

// authHint 说明怎么在 macOS 上给 Hub 授权：授权给固定启动器 ks-launcher（R-354），以后部署不用重授。
func authHint() string {
	return fmt.Sprintf("打开「系统设置 → 隐私与安全性 → 完全磁盘访问权限」，加入 %s 并打开开关；"+
		"或在「文件与文件夹」里允许 ks-launcher 访问「可移除的宗卷」。", launcherPath())
}

// launcherPath 是 Hub 常驻服务的固定启动器（与 ks install、deploy.sh 一致：$KS_HOME/bin/ks-launcher）。
func launcherPath() string {
	if h := os.Getenv("KS_HOME"); h != "" {
		return filepath.Join(h, "bin", "ks-launcher")
	}
	return "~/.kitestring/bin/ks-launcher"
}

// readPath 返回读取某个附件用的路径：附件目录里没有时回落到旧的默认目录（R-353）。
func (h *Hub) readPath(id string) string {
	p := h.filePath(id)
	h.files.mu.Lock()
	fb := h.files.fallback
	h.files.mu.Unlock()
	if fb == "" {
		return p
	}
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if q := filepath.Join(fb, id); fileExists(q) {
		return q
	}
	return p
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// StorageView 是设置页「附件存储」显示的内容。
type StorageView struct {
	Dir        string `json:"dir" doc:"附件目录（附件、原型包、缩略图都在这里）"`
	Configured bool   `json:"configured" doc:"是否用 --files-dir / KS_FILES_DIR 指定；false 为数据库旁的默认目录"`
	OK         bool   `json:"ok" doc:"目录可用（存在且能写）；不可用时拒收上传"`
	Reason     string `json:"reason,omitempty" doc:"不可用的原因"`
	Hint       string `json:"hint,omitempty" doc:"不可用时怎么处理（如 macOS 的访问授权步骤）"`
	UsedBytes  int64  `json:"used_bytes" doc:"目录里文件的总大小（字节）"`
	Files      int    `json:"files" doc:"目录里的文件数（含缩略图）"`
}

type storageOut struct{ Body StorageView }

// storageView 检查一次目录并统计已用量。
func (h *Hub) storageView() StorageView {
	v := StorageView{Dir: h.filesDir}
	h.files.mu.Lock()
	v.Configured = h.files.strict
	h.files.mu.Unlock()
	if err := h.checkFiles(); err != nil {
		v.Reason = err.Error()
		h.files.mu.Lock()
		v.Hint = h.files.hint
		h.files.mu.Unlock()
		return v
	}
	v.OK = true
	_ = filepath.WalkDir(h.filesDir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			v.UsedBytes += info.Size()
			v.Files++
		}
		return nil
	})
	return v
}

func (h *Hub) registerStorage(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "get-storage", Method: http.MethodGet, Path: "/api/storage", Tags: []string{"settings"},
		Summary: "附件存储：目录、是否可用及原因、已用量"},
		func(ctx context.Context, _ *empty) (*storageOut, error) {
			return &storageOut{Body: h.storageView()}, nil
		})
}
