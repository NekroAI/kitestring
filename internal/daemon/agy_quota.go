package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
)

// agyQuotaInterval：读取 Antigravity 剩余额度的间隔（R-626）。agy usage 不开会话、不耗额度。
const agyQuotaInterval = 5 * time.Minute

// watchAgyQuota 在连上 Hub 后立即、之后每 5 分钟运行一次 agy usage --json，把剩余额度覆盖式上报。
// 本机没有 agy 或版本低于 1.5.22 时只记一次日志、不上报；连接断开即停止（重连后重新开始）。
func (d *Daemon) watchAgyQuota(ctx context.Context) {
	fetch := d.fetchAgyQuota
	if fetch == nil {
		fetch = (&relay.AgyDriver{}).FetchAgyQuota
	}
	loggedUnavailable := false
	tick := time.NewTicker(agyQuotaInterval)
	defer tick.Stop()
	for {
		q, err := fetch(ctx)
		switch {
		case err == nil && q != nil:
			d.sendDirect(protocol.Envelope{Type: protocol.MsgAgyQuota, AgyQuota: q})
		case errors.Is(err, relay.ErrAgyUsageUnavailable):
			if !loggedUnavailable {
				d.log.Info("本机不读取 Antigravity 额度", "reason", err.Error())
				loggedUnavailable = true
			}
		case err != nil && ctx.Err() == nil:
			d.log.Warn("读取 Antigravity 额度失败", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
