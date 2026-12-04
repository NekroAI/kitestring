package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 单设备主地址安全切换（R-554）：
// Hub 随 MsgConfig 下发 hub_id 与 main_url（空表示恢复设备接入时的地址）。
// daemon 收到新目标后先探测目标 GET /api/device/ping（带设备令牌并比对 hub_id），
// 探测不通过保持原地址并经 MsgRoute 上报原因，绝不断线；
// 探测通过后尝试重连新主地址，首次 WS 握手成功才写回本机 config.json，失败则立即退回原地址并上报原因。

const mainProbeTimeout = 5 * time.Second

type mainSwitch struct {
	prevURL    string
	prevOrigin string
	targetURL  string
	nextOrigin string
}

func normHubURL(raw string) string {
	return strings.TrimSuffix(strings.TrimSpace(raw), "/")
}

func newMainProbeClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 3 * time.Second
	tr.ResponseHeaderTimeout = mainProbeTimeout
	return &http.Client{Transport: tr}
}

func (d *Daemon) currentHubURL() string {
	d.mu.Lock()
	u := normHubURL(d.cfg.HubURL)
	d.mu.Unlock()
	return u
}

func (d *Daemon) currentHubParsed() *url.URL {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.hubParsed != nil {
		cp := *d.hubParsed
		return &cp
	}
	u, err := url.Parse(d.cfg.HubURL)
	if err != nil {
		return nil
	}
	d.hubParsed = u
	cp := *u
	return &cp
}

func (d *Daemon) routeReport() protocol.DeviceRouteStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return protocol.DeviceRouteStatus{
		HubURL:        normHubURL(d.cfg.HubURL),
		TargetMainURL: d.routeTarget,
		MainError:     d.routeErr,
	}
}

func (d *Daemon) reportRoute() {
	d.mu.Lock()
	ok := d.connected
	st := protocol.DeviceRouteStatus{
		HubURL:        normHubURL(d.cfg.HubURL),
		TargetMainURL: d.routeTarget,
		MainError:     d.routeErr,
	}
	d.mu.Unlock()
	if !ok {
		return
	}
	d.sendDirect(protocol.Envelope{Type: protocol.MsgRoute, Route: &st})
}

func (d *Daemon) probeMainURL(ctx context.Context, base, expectedHubID string) error {
	if expectedHubID == "" {
		return errors.New("缺少 Hub 标识，无法核对目标")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return errors.New("主地址格式不正确")
	}
	pctx, cancel := context.WithTimeout(ctx, mainProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, base+"/api/device/ping", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	cli := d.mainClient
	if cli == nil {
		cli = newMainProbeClient()
	}
	resp, err := cli.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return errors.New("连接目标超时")
		}
		return fmt.Errorf("无法连接目标：%v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("设备令牌未被目标接受，可能不是同一个 Hub")
	case http.StatusNotFound:
		return errors.New("目标不是纸鸢服务或版本过旧")
	default:
		return fmt.Errorf("目标返回 HTTP %d", resp.StatusCode)
	}
	var out struct {
		HubID string `json:"hub_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || strings.TrimSpace(out.HubID) == "" {
		return errors.New("目标不是纸鸢服务")
	}
	if strings.TrimSpace(out.HubID) != expectedHubID {
		return errors.New("目标与当前 Hub 标识不符")
	}
	return nil
}

// handleMainConfig 处理 Hub 下发的主地址设置（R-554）。
func (d *Daemon) handleMainConfig(hubID, desiredMainURL string) {
	desired := normHubURL(desiredMainURL)
	hubID = strings.TrimSpace(hubID)

	d.mu.Lock()
	cur := normHubURL(d.cfg.HubURL)
	origin := normHubURL(d.cfg.OriginHubURL)

	var target, nextOrigin string
	if desired != "" {
		target = desired
		if origin != "" {
			nextOrigin = origin
		} else {
			nextOrigin = cur
		}
	} else {
		if origin != "" && origin != cur {
			target = origin
			nextOrigin = ""
		} else {
			changed := d.routeErr != "" || d.routeTarget != ""
			d.routeErr = ""
			d.routeTarget = ""
			d.rolledBackTarget = ""
			if d.mainProbeCancel != nil {
				d.mainProbeCancel()
				d.mainProbeCancel = nil
			}
			d.mainSeq++
			d.mu.Unlock()
			if changed {
				d.reportRoute()
			}
			return
		}
	}

	if target == cur {
		changed := d.routeErr != "" || d.routeTarget != ""
		d.routeErr = ""
		d.routeTarget = ""
		d.rolledBackTarget = ""
		if d.mainProbeCancel != nil {
			d.mainProbeCancel()
			d.mainProbeCancel = nil
		}
		d.mainSeq++
		var saveCfg *Config
		var saveFn func(Config) error
		if desired == "" && d.cfg.OriginHubURL != "" {
			d.cfg.OriginHubURL = ""
			cp := d.cfg
			saveCfg = &cp
			saveFn = d.saveConfigFn
		}
		d.mu.Unlock()
		if saveCfg != nil {
			if saveFn == nil {
				saveFn = SaveConfig
			}
			if err := saveFn(*saveCfg); err != nil && d.log != nil {
				d.log.Warn("写回本机配置失败", "err", err)
			}
		}
		if changed {
			d.reportRoute()
		}
		return
	}

	if d.rolledBackTarget != "" && d.rolledBackTarget == target {
		// 刚因长连接握手失败退回原地址后收到的首条 deviceHello，跳过避免死循环重连
		d.rolledBackTarget = ""
		d.mu.Unlock()
		return
	}
	d.rolledBackTarget = ""
	if d.mainProbeCancel != nil {
		d.mainProbeCancel()
	}
	d.mainSeq++
	seq := d.mainSeq
	pctx, pcancel := context.WithCancel(context.Background())
	d.mainProbeCancel = pcancel
	d.mu.Unlock()

	go func() {
		defer pcancel()
		_ = d.applyMainTarget(pctx, seq, hubID, target, nextOrigin)
	}()
}

// applyMainTarget 探测新主地址并在通过后切换；探测失败时保持原地址并上报原因。
func (d *Daemon) applyMainTarget(ctx context.Context, seq int64, hubID, target, nextOrigin string) error {
	if err := d.probeMainURL(ctx, target, hubID); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d.mu.Lock()
		if seq != 0 && d.mainSeq != seq {
			d.mu.Unlock()
			return nil
		}
		d.routeTarget = target
		d.routeErr = briefAccelErr(err.Error())
		d.mu.Unlock()
		if d.log != nil {
			d.log.Warn("主地址探测未通过，保持原地址", "target", target, "err", err)
		}
		d.reportRoute()
		return err
	}
	u, err := url.Parse(target)
	if err != nil {
		return err
	}

	d.mu.Lock()
	if seq != 0 && d.mainSeq != seq {
		d.mu.Unlock()
		return nil
	}
	prevURL := normHubURL(d.cfg.HubURL)
	prevOrigin := normHubURL(d.cfg.OriginHubURL)
	d.cfg.HubURL = target
	d.cfg.OriginHubURL = nextOrigin
	d.hubParsed = u
	d.routeTarget = ""
	d.routeErr = ""
	if d.sessionCancel != nil {
		d.pendingSwitch = &mainSwitch{
			prevURL:    prevURL,
			prevOrigin: prevOrigin,
			targetURL:  target,
			nextOrigin: nextOrigin,
		}
		d.switchReconnect = true
		cancel := d.sessionCancel
		d.mu.Unlock()
		if d.log != nil {
			d.log.Info("新主地址探测通过，正在切换连接", "from", prevURL, "to", target)
		}
		cancel()
		return nil
	}
	cfgCopy := d.cfg
	saveFn := d.saveConfigFn
	d.mu.Unlock()

	if saveFn == nil {
		saveFn = SaveConfig
	}
	if err := saveFn(cfgCopy); err != nil {
		if d.log != nil {
			d.log.Warn("切换主地址后写回本机配置失败", "hub", target, "err", err)
		}
		return err
	}
	if d.log != nil {
		d.log.Info("主地址已切换并写回本机配置", "from", prevURL, "to", target)
	}
	d.reportRoute()
	return nil
}

func (d *Daemon) setSessionCancel(cancel context.CancelFunc) {
	d.mu.Lock()
	d.sessionCancel = cancel
	d.mu.Unlock()
}

func (d *Daemon) takeSwitchReconnect() bool {
	d.mu.Lock()
	v := d.switchReconnect
	d.switchReconnect = false
	d.mu.Unlock()
	return v
}

func (d *Daemon) commitMainSwitch() {
	d.mu.Lock()
	sw := d.pendingSwitch
	if sw == nil {
		d.mu.Unlock()
		return
	}
	d.pendingSwitch = nil
	cfgCopy := d.cfg
	saveFn := d.saveConfigFn
	d.mu.Unlock()

	if saveFn == nil {
		saveFn = SaveConfig
	}
	if err := saveFn(cfgCopy); err != nil {
		if d.log != nil {
			d.log.Warn("切换主地址后写回本机配置失败", "hub", sw.targetURL, "err", err)
		}
		return
	}
	if d.log != nil {
		d.log.Info("主地址已切换并写回本机配置", "from", sw.prevURL, "to", sw.targetURL)
	}
}

func (d *Daemon) rollbackMainSwitch(dialErr error) bool {
	d.mu.Lock()
	sw := d.pendingSwitch
	if sw == nil {
		d.mu.Unlock()
		return false
	}
	d.pendingSwitch = nil
	d.cfg.HubURL = sw.prevURL
	d.cfg.OriginHubURL = sw.prevOrigin
	if u, err := url.Parse(sw.prevURL); err == nil {
		d.hubParsed = u
	}
	d.routeTarget = sw.targetURL
	d.routeErr = briefAccelErr("长连接握手失败：" + dialErr.Error())
	d.rolledBackTarget = sw.targetURL
	d.switchReconnect = true
	d.mu.Unlock()
	if d.log != nil {
		d.log.Warn("新主地址长连接失败，已退回原地址", "target", sw.targetURL, "back_to", sw.prevURL, "err", dialErr)
	}
	return true
}
