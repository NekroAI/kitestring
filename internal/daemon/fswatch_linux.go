//go:build linux

package daemon

import (
	"encoding/binary"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fileWatcher 使用 Linux inotify 即时感知授权会话 transcript 文件写入，无需高频空轮询（R-909）。
type fileWatcher struct {
	ifd    int
	wakeR  int
	wakeW  int
	events chan string

	mu     sync.Mutex
	closed bool
	byPath map[string]*watchedFile
	byWD   map[int]*watchedFile
	maxFDs int
	done   chan struct{}
}

type watchedFile struct {
	path     string
	wd       int
	lastUsed time.Time
}

func newFileWatcher(maxFDs int) (*fileWatcher, error) {
	if maxFDs <= 0 {
		maxFDs = 64
	}
	ifd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	var p [2]int
	if err := unix.Pipe2(p[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		_ = unix.Close(ifd)
		return nil, err
	}
	w := &fileWatcher{
		ifd:    ifd,
		wakeR:  p[0],
		wakeW:  p[1],
		events: make(chan string, 128),
		byPath: map[string]*watchedFile{},
		byWD:   map[int]*watchedFile{},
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
	wd, err := unix.InotifyAddWatch(w.ifd, path, unix.IN_MODIFY|unix.IN_ATTRIB|unix.IN_MOVE_SELF|unix.IN_DELETE_SELF)
	if err != nil {
		return err
	}
	wf := &watchedFile{path: path, wd: wd, lastUsed: time.Now()}
	w.byPath[path] = wf
	w.byWD[wd] = wf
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
	delete(w.byWD, wf.wd)
	_, _ = unix.InotifyRmWatch(w.ifd, uint32(wf.wd))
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
	return unix.Close(w.ifd)
}

func (w *fileWatcher) loop() {
	defer close(w.done)
	buf := make([]byte, 4096)
	pfds := []unix.PollFd{
		{Fd: int32(w.ifd), Events: unix.POLLIN},
		{Fd: int32(w.wakeR), Events: unix.POLLIN},
	}
	const hdrSize = int(unsafe.Sizeof(unix.InotifyEvent{}))
	for {
		_, err := unix.Poll(pfds, -1)
		if err != nil {
			if err == syscall.EINTR {
				continue
			}
			return
		}
		if pfds[1].Revents&unix.POLLIN != 0 {
			var drain [16]byte
			_, _ = unix.Read(w.wakeR, drain[:])
			w.mu.Lock()
			closed := w.closed
			w.mu.Unlock()
			if closed {
				return
			}
		}
		if pfds[0].Revents&unix.POLLIN == 0 {
			continue
		}
		n, err := unix.Read(w.ifd, buf)
		if err != nil || n <= 0 {
			continue
		}
		for off := 0; off+hdrSize <= n; {
			wd := int(int32(binary.LittleEndian.Uint32(buf[off : off+4])))
			mask := binary.LittleEndian.Uint32(buf[off+4 : off+8])
			nameLen := int(binary.LittleEndian.Uint32(buf[off+12 : off+16]))
			off += hdrSize + nameLen
			w.mu.Lock()
			wf := w.byWD[wd]
			path := ""
			reopen := false
			if wf != nil {
				path = wf.path
				wf.lastUsed = time.Now()
				if mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_IGNORED) != 0 {
					w.removeLocked(path)
					reopen = true
				}
			}
			w.mu.Unlock()
			if reopen && path != "" {
				_ = w.Add(path)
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
