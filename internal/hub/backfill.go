package hub

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/summary"
)

type backfillIn struct {
	Key  string `path:"key"`
	Body struct {
		DryRun   bool                       `json:"dry_run" doc:"为真时仅检测缺失并预演，绝不写入数据库"`
		From     string                     `json:"from,omitempty" doc:"本次范围起点（可选，原样回显供核验）"`
		To       string                     `json:"to,omitempty" doc:"本次范围终点（可选，原样回显供核验）"`
		Phases   []string                   `json:"phases,omitempty" doc:"本次包含阶段（可选，原样回显）"`
		Messages []protocol.BackfillMessage `json:"messages" doc:"本机严格过滤后的公开可见消息候选列表（绝不含完整 transcript、隐藏推理或 hook 指令）"`
	}
}

type backfillOut struct {
	Body protocol.BackfillResult
}

func (h *Hub) handleBackfill(ctx context.Context, in *backfillIn) (*backfillOut, error) {
	if len(in.Body.Messages) > 5000 {
		return nil, huma.Error400BadRequest("单次回补候选消息不能超过 5000 条，请按时间窗分段执行")
	}
	clean := make([]protocol.BackfillMessage, 0, len(in.Body.Messages))
	for _, m := range in.Body.Messages {
		txt := strings.TrimSpace(m.Text)
		if txt == "" {
			continue
		}
		txt = summary.Truncate(txt, protocol.ReplyMax)
		txt = string(h.redactBytes([]byte(txt)))
		m.Text = txt
		clean = append(clean, m)
	}
	res, err := h.store.BackfillTurnMessages(ctx, in.Key, clean, in.Body.DryRun)
	if err != nil {
		return nil, apiErr(err)
	}
	res.From = in.Body.From
	res.To = in.Body.To
	res.Phases = in.Body.Phases
	if !in.Body.DryRun && res.InsertedCount > 0 {
		h.sessionChanged(in.Key)
		h.broker.publishSessionMsg(SessionMsgPush{SessionKey: in.Key, Kind: "sync"})
	}
	return &backfillOut{Body: res}, nil
}

// registerBackfillAgent 注册设备代理路径的历史缺失回补接口（供 ks session backfill 经本机 daemon 调用，R-909）。
func (h *Hub) registerBackfillAgent(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "agent-session-backfill",
		Method:      http.MethodPost,
		Path:        "/api/agent/sessions/{key}/messages/backfill",
		Tags:        []string{"agent"},
		Summary:     "历史缺失可见消息检测、预演与幂等回补（不上传 transcript 全文，不覆盖现有正文）",
	}, h.handleBackfill)
}

// registerBackfillOwner 注册所有者路径的历史缺失回补接口（R-909）。
func (h *Hub) registerBackfillOwner(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "session-backfill",
		Method:      http.MethodPost,
		Path:        "/api/sessions/{key}/messages/backfill",
		Tags:        []string{"sessions"},
		Summary:     "历史缺失可见消息检测、预演与幂等回补（不上传 transcript 全文，不覆盖现有正文）",
	}, h.handleBackfill)
}
