package hub

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 暂停无进展提醒（R-679，ks session mute / MCP session_mute）：主调度、主助理写一句理由，暂停对某个会话的无进展提醒
// （需求无进展、主调度主助理停下这两种，也不再升级进用户「待处理」）；会话状态一变（状态或状态起点不同）自动恢复。
// 能暂停的会话和 session_stop 一样：本项目的会话，或在处理本项目进行中需求的别的项目的会话。

const stallMuteReasonMax = 200

type agentMuteIn struct {
	Body struct {
		SessionKey string `json:"session_key" doc:"调用方会话键（必须是主调度或主助理）"`
		Target     string `json:"target" doc:"要暂停提醒的会话：会话名或会话键（tool:id）"`
		Reason     string `json:"reason,omitempty" doc:"暂停理由（200 字以内，暂停时必填）"`
		Off        bool   `json:"off,omitempty" doc:"true 取消暂停"`
	}
}

type agentMuteOut struct {
	Body struct {
		SessionKey string `json:"session_key"`
		Muted      bool   `json:"muted" doc:"现在是否暂停着"`
		Message    string `json:"message"`
	}
}

func (h *Hub) registerStallMuteAgent(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "agent-stall-mute",
		Method:      http.MethodPost,
		Path:        "/api/agent/sessions/mute",
		Tags:        []string{"agent"},
		Summary:     "主调度 / 主助理暂停对某个会话的无进展提醒（R-679）：写理由，会话状态一变自动恢复；off = true 取消暂停",
	}, h.handleAgentStallMute)
}

func (h *Hub) handleAgentStallMute(ctx context.Context, in *agentMuteIn) (*agentMuteOut, error) {
	b := in.Body
	me, err := h.store.GetSession(ctx, strings.TrimSpace(b.SessionKey))
	if err != nil {
		return nil, huma.Error403Forbidden("认不出调用的会话：只有项目的主调度或主助理可以暂停无进展提醒")
	}
	if dev, ok := deviceFrom(ctx); ok && dev.ID != me.DeviceID {
		return nil, huma.Error403Forbidden("调用的会话 " + me.Key + " 不在这台设备上")
	}
	if (me.Role != roles.PM && me.Role != roles.Aide) || me.RetiredAt != nil || me.ProjectID == "" {
		return nil, huma.Error403Forbidden(fmt.Sprintf("只有项目的主调度或主助理可以暂停无进展提醒，当前会话的身份是%s", roleOrNone(me.Role)))
	}
	ref := strings.TrimSpace(b.Target)
	if ref == "" {
		return nil, huma.Error400BadRequest("缺少要暂停提醒的会话：填会话名或会话键（tool:id）")
	}
	x, err := h.resolveStopTarget(ctx, me, ref)
	if err != nil {
		return nil, err
	}
	name := "「" + brief(x.DisplayName(), 30) + "」"
	out := &agentMuteOut{}
	out.Body.SessionKey = x.Key
	if b.Off {
		if err := h.store.ClearStallMute(ctx, x.Key); err != nil {
			return nil, err
		}
		out.Body.Message = "已取消暂停，" + name + "仍无进展时照常提醒。"
		h.triggerStuckSweep()
		return out, nil
	}
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		return nil, huma.Error400BadRequest("暂停提醒要写理由（--reason，MCP 填 reason）")
	}
	if n := utf8.RuneCountInString(reason); n > stallMuteReasonMax {
		return nil, huma.Error400BadRequest(fmt.Sprintf("理由 %d 字，超过 %d 字上限，精简后重试", n, stallMuteReasonMax))
	}
	if err := h.store.SetStallMute(ctx, x, me.Key, me.Role, reason, time.Now()); err != nil {
		return nil, err
	}
	// 暂停后还没送达的提醒不再送，已进「待处理」的告警收回
	h.closeUndelivered(ctx, func(d store.Decision) bool {
		return (d.Question == stallQ || d.Question == leadStopQ) && d.AboutKey == x.Key
	})
	h.resolveStallAlert(ctx, stuckAlertKey(x.Key))
	if rs, err := h.store.ListRequirements(ctx, "", []string{store.ReqInProgress}); err == nil {
		for _, r := range rs {
			if r.Stall.Active() && r.Stall.Session == x.Key {
				h.resolveStallAlert(ctx, stallAlertKey(r.ID))
			}
		}
	}
	out.Body.Muted = true
	out.Body.Message = "已暂停对" + name + "的无进展提醒（" + reason + "）。会话状态一变自动恢复；要提前恢复运行 ks session mute " + x.Key + " --off。"
	h.triggerStuckSweep()
	return out, nil
}
