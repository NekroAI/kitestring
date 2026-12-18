//go:build !darwin && !linux

package daemon

// fileWatcher 在非 Darwin / Linux 平台降级为空实现，由 hook 通知与活跃会话低频兜底触发增量扫描。
type fileWatcher struct {
	events chan string
}

func newFileWatcher(_ int) (*fileWatcher, error) {
	return &fileWatcher{events: make(chan string, 1)}, nil
}

func (w *fileWatcher) Events() <-chan string { return w.events }
func (w *fileWatcher) Add(_ string) error    { return nil }
func (w *fileWatcher) Remove(_ string)       {}
func (w *fileWatcher) Close() error          { return nil }
