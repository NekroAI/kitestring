package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

const wakeSessionTimeout = 10 * time.Second

type wakeFlight struct {
	ready  chan struct{}
	ok     bool
	detail string
}

// SetWakeHandler 允许测试覆盖本机唤醒空闲会话的执行实现（R-470）。
func (d *Daemon) SetWakeHandler(fn func(ctx context.Context, q protocol.WakeSession) protocol.WakeResult) {
	d.mu.Lock()
	d.wakeSession = fn
	d.mu.Unlock()
}

func (d *Daemon) addWakeWaiter(sessionKey string) chan struct{} {
	ch := make(chan struct{}, 1)
	if sessionKey == "" {
		return ch
	}
	d.mu.Lock()
	if d.wakeWaiters == nil {
		d.wakeWaiters = make(map[string][]chan struct{})
	}
	d.wakeWaiters[sessionKey] = append(d.wakeWaiters[sessionKey], ch)
	d.mu.Unlock()
	return ch
}

func (d *Daemon) removeWakeWaiter(sessionKey string, target chan struct{}) {
	if sessionKey == "" || target == nil {
		return
	}
	d.mu.Lock()
	list := d.wakeWaiters[sessionKey]
	for i, ch := range list {
		if ch == target {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(d.wakeWaiters, sessionKey)
	} else {
		d.wakeWaiters[sessionKey] = list
	}
	d.mu.Unlock()
}

// notifyWakeConfirmed 在本机 daemon 收到目标会话的新一轮 hook 事件时唤醒对应的等待通道（R-470）。
func (d *Daemon) notifyWakeConfirmed(sessionKey string) {
	if sessionKey == "" {
		return
	}
	d.mu.Lock()
	list := d.wakeWaiters[sessionKey]
	for _, ch := range list {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	d.mu.Unlock()
}

// sessionAlreadyActiveLocked 判断目标会话在 daemon 本地是否已有存活的 ks wait 或正在执行一轮交互（避免与用户/既有唤醒冲突）。
func (d *Daemon) sessionAlreadyActiveLocked(sessionKey string) bool {
	if sessionKey == "" {
		return false
	}
	if d.waiting != nil && d.waiting[sessionKey] != 0 {
		if wctx := d.waitCtx[sessionKey]; wctx == nil || wctx.Err() == nil {
			return true
		}
	}
	if st := d.agyTurns[sessionKey]; st != nil && st.inTurn {
		return true
	}
	return false
}

// handleWakeSession 在本机按 Harness 驱动尝试唤醒空闲会话执行换班指令（R-470）。
// 对同一会话做并发去重：若已有唤醒在启动/运行中，或本地已检测到活跃 ks wait / 进行中轮次，则绝不重复拉起第二个 agy --print。
func (d *Daemon) handleWakeSession(q protocol.WakeSession) protocol.WakeResult {
	ctx, cancel := context.WithTimeout(context.Background(), wakeSessionTimeout)
	defer cancel()

	key := strings.TrimSpace(q.SessionKey)
	tool := strings.ToLower(strings.TrimSpace(q.Tool))
	if tool == "" {
		if i := strings.IndexByte(key, ':'); i > 0 {
			tool = strings.ToLower(strings.TrimSpace(key[:i]))
		}
	}

	d.mu.Lock()
	fn := d.wakeSession
	if key != "" {
		if d.sessionAlreadyActiveLocked(key) {
			d.mu.Unlock()
			d.log.Info("目标会话已在待命或运行中，跳过重复唤醒", "session", key, "auth", q.AuthCode)
			return protocol.WakeResult{ReqID: q.ReqID, OK: true}
		}
		if existing := d.wakeFlights[key]; existing != nil {
			d.mu.Unlock()
			select {
			case <-existing.ready:
				return protocol.WakeResult{ReqID: q.ReqID, OK: existing.ok, Detail: existing.detail}
			case <-ctx.Done():
				return protocol.WakeResult{ReqID: q.ReqID, OK: false, Detail: ctx.Err().Error()}
			}
		}
		if d.wakeFlights == nil {
			d.wakeFlights = make(map[string]*wakeFlight)
		}
	}
	flight := &wakeFlight{ready: make(chan struct{})}
	if key != "" {
		d.wakeFlights[key] = flight
	}
	cwd := strings.TrimSpace(q.Cwd)
	if cwd == "" && key != "" {
		if si := d.sessions[key]; si != nil {
			cwd = si.cwd
		}
	}
	d.mu.Unlock()

	finish := func(ok bool, detail string, bgDone <-chan error) protocol.WakeResult {
		flight.ok = ok
		flight.detail = detail
		close(flight.ready)
		if key != "" {
			if ok && bgDone != nil {
				go func(sk string, f *wakeFlight, done <-chan error) {
					<-done
					d.mu.Lock()
					if d.wakeFlights[sk] == f {
						delete(d.wakeFlights, sk)
					}
					d.mu.Unlock()
				}(key, flight, bgDone)
			} else {
				d.mu.Lock()
				if d.wakeFlights[key] == flight {
					delete(d.wakeFlights, key)
				}
				d.mu.Unlock()
			}
		}
		return protocol.WakeResult{ReqID: q.ReqID, OK: ok, Detail: detail}
	}

	if fn != nil {
		res := fn(ctx, q)
		return finish(res.OK, strings.TrimSpace(res.Detail), nil)
	}

	drv := relay.ForTool(tool)
	if ad, ok := drv.(*relay.AgyDriver); ok {
		ad.Logf = func(format string, args ...any) {
			d.log.Info(fmt.Sprintf(format, args...), "session", key, "auth", q.AuthCode)
		}
	}
	if !drv.SupportsWakeIdle() {
		return finish(false, "对方空闲未挂 ks wait，送不到", nil)
	}

	confirmed := d.addWakeWaiter(key)
	defer d.removeWakeWaiter(key, confirmed)

	res, err := drv.Wake(ctx, relay.WakeRequest{
		SessionKey:     key,
		ConversationID: q.SessionID,
		Cwd:            cwd,
		Prompt:         q.Prompt,
		AuthCode:       q.AuthCode,
		Confirmed:      confirmed,
	})
	if err != nil || !res.Supported || !res.Started {
		detail := strings.TrimSpace(res.Detail)
		if detail == "" && err != nil {
			detail = err.Error()
		}
		d.log.Warn("唤醒空闲会话失败", "session", key, "tool", tool, "auth", q.AuthCode, "detail", detail)
		return finish(false, detail, nil)
	}
	d.log.Info("已确认空闲会话唤醒并执行换班指令", "session", key, "tool", tool, "auth", q.AuthCode)
	return finish(true, "", res.Done)
}
