//go:build darwin

package daemon

import (
	"os"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// fileWatcher 使用内核事件即时感知授权会话 transcript 文件写入，无需高频空轮询（R-909）。
type fileWatcher struct {
	kq     int
	wakeR  int
	wakeW  int
	events chan string

	mu     sync.Mutex
	closed bool
	byPath map[string]*watchedFile
	byFD   map[int]*watchedFile
	maxFDs int
	done   chan struct{}
}

type watchedFile struct {
	path     string
	fd       int
	lastUsed time.Time
}

func newFileWatcher(maxFDs int) (*fileWatcher, error) {
	if maxFDs <= 0 {
		maxFDs = 64
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, err
	}
	var p [2]int
	if err := unix.Pipe(p[:]); err != nil {
		_ = unix.Close(kq)
		return nil, err
	}
	unix.CloseOnExec(kq)
	unix.CloseOnExec(p[0])
	unix.CloseOnExec(p[1])
	_ = unix.SetNonblock(p[0], true)
	_ = unix.SetNonblock(p[1], true)

	reg := []unix.Kevent_t{{
		Ident:  uint64(p[0]),
		Filter: unix.EVFILT_READ,
		Flags:  unix.EV_ADD | unix.EV_CLEAR,
	}}
	if _, err := unix.Kevent(kq, reg, nil, nil); err != nil {
		_ = unix.Close(p[0])
		_ = unix.Close(p[1])
		_ = unix.Close(kq)
		return nil, err
	}

	w := &fileWatcher{
		kq:     kq,
		wakeR:  p[0],
		wakeW:  p[1],
		events: make(chan string, 128),
		byPath: map[string]*watchedFile{},
		byFD:   map[int]*watchedFile{},
		maxFDs: maxFDs,
		done:   make(chan struct{}),
	}
	go w.loop()
	return w, nil
}

func (w *fileWatcher) Events() <-chan string { return w.events }

func (w *fileWatcher) Add(path string) error {
	if path == "" {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	if wf, ok := w.byPath[path]; ok {
		wf.lastUsed = time.Now()
		return nil
	}
	// 超过句柄上限时淘汰最久未活跃的文件，防止耗尽 fd
	if len(w.byPath) >= w.maxFDs {
		var oldest *watchedFile
		for _, wf := range w.byPath {
			if oldest == nil || wf.lastUsed.Before(oldest.lastUsed) {
				oldest = wf
			}
		}
		if oldest != nil {
			w.removeLocked(oldest.path)
		}
	}
	fd, err := unix.Open(path, unix.O_EVTONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	ev := []unix.Kevent_t{{
		Ident:  uint64(fd),
		Filter: unix.EVFILT_VNODE,
		Flags:  unix.EV_ADD | unix.EV_CLEAR,
		Fflags: unix.NOTE_WRITE | unix.NOTE_EXTEND | unix.NOTE_ATTRIB | unix.NOTE_RENAME | unix.NOTE_DELETE | unix.NOTE_REVOKE,
	}}
	if _, err := unix.Kevent(w.kq, ev, nil, nil); err != nil {
		_ = unix.Close(fd)
		return err
	}
	wf := &watchedFile{path: path, fd: fd, lastUsed: time.Now()}
	w.byPath[path] = wf
	w.byFD[fd] = wf
	return nil
}

func (w *fileWatcher) Remove(path string) {
	w.mu.Lock()
	w.removeLocked(path)
	w.mu.Unlock()
}

func (w *fileWatcher) removeLocked(path string) {
	wf, ok := w.byPath[path]
	if !ok {
		return
	}
	delete(w.byPath, path)
	delete(w.byFD, wf.fd)
	_ = unix.Close(wf.fd) // 关闭 fd 时 kqueue 自动注销该 EVFILT_VNODE
}

func (w *fileWatcher) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	for p := range w.byPath {
		w.removeLocked(p)
	}
	_, _ = unix.Write(w.wakeW, []byte{1})
	w.mu.Unlock()
	<-w.done
	_ = unix.Close(w.wakeR)
	_ = unix.Close(w.wakeW)
	return unix.Close(w.kq)
}

func (w *fileWatcher) loop() {
	defer close(w.done)
	evs := make([]unix.Kevent_t, 32)
	for {
		n, err := unix.Kevent(w.kq, nil, evs, nil)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			return
		}
		for i := 0; i < n; i++ {
			ev := evs[i]
			fd := int(ev.Ident)
			if fd == w.wakeR {
				var drain [16]byte
				_, _ = unix.Read(w.wakeR, drain[:])
				w.mu.Lock()
				closed := w.closed
				w.mu.Unlock()
				if closed {
					return
				}
				continue
			}
			w.mu.Lock()
			wf := w.byFD[fd]
			path := ""
			reopen := false
			if wf != nil {
				path = wf.path
				wf.lastUsed = time.Now()
				if ev.Fflags&(unix.NOTE_DELETE|unix.NOTE_RENAME|unix.NOTE_REVOKE) != 0 {
					w.removeLocked(path)
					reopen = true
				}
			}
			w.mu.Unlock()
			if reopen && path != "" {
				if _, err := os.Stat(path); err == nil {
					_ = w.Add(path)
				}
			}
			if path != "" {
				select {
				case w.events <- path:
				default:
				}
			}
		}
	}
}
