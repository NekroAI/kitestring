package hub

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 锁定在线（R-421）：用户在工作台为任意非 DSH 未结束会话设置临时在线保活截止时间。
// 期间无论轻接入、无身份还是常驻身份，Stop hook 未挂 ks wait 时统一拦下提示待命、豁免项目空等下线、
// ks wait 超时后提示续挂直至锁定到期；停下会话或取消锁定时清除并同步给设备 daemon。

const (
	// keepOnlineMaxMinutes：单次设置 / 续期允许的最大分钟数（7 天）。
	keepOnlineMaxMinutes = 7 * 24 * 60
)

type keepOnlineOut struct {
	Body struct {
		Session         store.Session `json:"session"`
		KeepOnlineUntil *time.Time    `json:"keep_online_until,omitempty" doc:"更新后的锁定在线截止时间；取消锁定后为空"`
		NextTurn        bool          `json:"next_turn" doc:"目标会话当前既未运行也未待命（如待回复、空闲），锁定在下次对话后生效"`
	}
}

func (h *Hub) registerKeepOnlineWeb(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "keep-online-session", Method: http.MethodPost, Path: "/api/sessions/{key}/keep-online", Tags: []string{"sessions"},
		Summary: "设置、续期或取消会话锁定在线（R-421）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Minutes int  `json:"minutes,omitempty" doc:"锁定或顺延的时长（分钟），如 120 / 240 / 480 / 720 / 1440"`
				Extend  bool `json:"extend,omitempty" doc:"为真且当前未过期时，在当前截止时间基础上顺延"`
				Clear   bool `json:"clear,omitempty" doc:"为真时取消锁定在线"`
			}
		}) (*keepOnlineOut, error) {
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			if x.State == store.StateEnded {
				return nil, huma.Error409Conflict("会话已结束，无法锁定在线")
			}
			if x.Tool == protocol.ToolDSH {
				return nil, huma.Error400BadRequest("DSH 会话由插件自动待命，无需锁定在线")
			}
			now := time.Now().UTC()
			if in.Body.Clear {
				if err := h.store.SetKeepOnline(ctx, x.Key, nil); err != nil {
					return nil, apiErr(err)
				}
			} else {
				if x.StoppedAt != nil {
					return nil, huma.Error409Conflict("会话已停下，无法锁定在线")
				}
				if x.OfflineAt != nil {
					return nil, huma.Error409Conflict("会话已下线，无法锁定在线")
				}
				if in.Body.Minutes <= 0 || in.Body.Minutes > keepOnlineMaxMinutes {
					return nil, huma.Error400BadRequest("锁定时长须在 1 分钟至 7 天之间")
				}
				if _, err := h.store.ExtendKeepOnline(ctx, x.Key, time.Duration(in.Body.Minutes)*time.Minute, in.Body.Extend, now); err != nil {
					return nil, apiErr(err)
				}
				if x.IdleWaitSince != nil {
					_ = h.store.ResetIdleWait(ctx, x.Key, time.Time{})
				}
			}
			h.pushKeepOnline(ctx, x.DeviceID)
			h.sessionChanged(x.Key)
			h.broker.publish("sessions")
			updated, err := h.store.GetSession(ctx, x.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			out := &keepOnlineOut{}
			out.Body.Session = updated
			out.Body.KeepOnlineUntil = updated.KeepOnlineUntil
			out.Body.NextTurn = !in.Body.Clear && updated.AvailabilityAt(now) == store.AvailOnline
			return out, nil
		})
}

// pushKeepOnline 把设备上当前未过期的锁定在线会话全集下发给 daemon（R-421）。
func (h *Hub) pushKeepOnline(ctx context.Context, deviceID string) {
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil {
		return
	}
	m, err := h.store.KeepOnlineForDevice(ctx, deviceID, time.Now().UTC())
	if err != nil {
		h.log.Warn("查询会话锁定在线状态失败", "err", err)
		return
	}
	c.send(protocol.Envelope{Type: protocol.MsgKeepOnline, KeepOnline: m})
}
