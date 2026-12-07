package hub

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 会话记下的草稿进「待处理」（R-668）：
//   - 会话用 req_create 记下草稿时写一条 DraftNotice（谁记的、为什么记），用户在网页新建的不写；
//   - 草稿条目要用户处理：放行（改为待开始）、改了再放行（正文原地改，改完放行）或搁置；只改内容不离开；
//   - 已被主调度 / 主助理放行的只告知、不计件数，用户可以撤回放行（回到草稿条目）或点「知道了」；
//   - 按推送设置推送（跟随「新决策」）；同一会话 draftPushWindow 内连记的几条合并成一条推送，用户处理完撤掉推送。

// draftPushWindow：同一会话连记草稿合并成一条推送的窗口（主助理定 60 秒，M-12900）。测试里调短。
var draftPushWindow = 60 * time.Second

// draftBatch：同一会话在合并窗口里记下的草稿。
type draftBatch struct {
	projectID string
	tag       string
	codes     []string
}

type draftPushQueue struct {
	mu      sync.Mutex
	batches map[string]*draftBatch // 会话键 → 正在攒的一批
}

func pushTagDraft(firstCode string) string { return "draft:" + strings.TrimSpace(firstCode) }

// noteDraft：会话 sessionKey 刚记下草稿 r，写进「待处理」并排进合并推送。
func (h *Hub) noteDraft(ctx context.Context, r store.Requirement, sessionKey, why string) {
	if sessionKey == "" || r.Status != store.ReqDraft {
		return
	}
	q := &h.draftQ
	q.mu.Lock()
	if q.batches == nil {
		q.batches = map[string]*draftBatch{}
	}
	b := q.batches[sessionKey]
	fresh := b == nil
	if fresh {
		b = &draftBatch{projectID: r.ProjectID, tag: pushTagDraft(r.Code)}
		q.batches[sessionKey] = b
	}
	b.codes = append(b.codes, r.Code)
	tag := b.tag
	q.mu.Unlock()

	if err := h.store.SetDraftNotice(ctx, r.ID, store.DraftNotice{Session: sessionKey, Why: strings.TrimSpace(why), PushTag: tag}); err != nil {
		h.log.Warn("记下草稿进待处理失败", "req", r.Code, "err", err)
	}
	if fresh {
		time.AfterFunc(draftPushWindow, func() { h.flushDraftPush(sessionKey) })
	}
}

// flushDraftPush：合并窗口到了，把这一批还在「待处理」的草稿推送成一条。用户已经处理完的不推。
func (h *Hub) flushDraftPush(sessionKey string) {
	if pid, m, path, ref, ok := h.takeDraftPush(sessionKey); ok {
		h.log.Info("推送会话记下的草稿", "session", sessionKey, "title", m.Title, "body", m.Body, "path", path)
		h.sendNotify(pid, m, path, pushMeta{Ref: ref})
	}
}

// takeDraftPush 取出会话 sessionKey 攒着的一批，算出要推送的那一条；这一批都已处理完时 ok 为假。
func (h *Hub) takeDraftPush(sessionKey string) (projectID string, m notify.Message, path, ref string, ok bool) {
	q := &h.draftQ
	q.mu.Lock()
	b := q.batches[sessionKey]
	delete(q.batches, sessionKey)
	q.mu.Unlock()
	if b == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var live []store.Requirement
	released := 0
	for _, code := range b.codes {
		r, err := h.store.GetRequirementLite(ctx, code)
		if err != nil {
			continue
		}
		switch store.DraftNoticeKind(r) {
		case store.NoticeDraft:
			live = append(live, r)
		case store.NoticeReleased:
			live = append(live, r)
			released++
		}
	}
	if len(live) == 0 {
		return
	}
	n := live[0].DraftNotice
	codes := make([]string, len(live))
	titles := make([]string, len(live))
	for i, r := range live {
		codes[i], titles[i] = r.Code, r.Title
	}
	who := draftWho(n.Role, n.SessionTitle)
	m = notify.Message{Event: notify.EventDraftNoted, Tag: b.tag, Title: pushDraftTitle(codes), Body: pushDraftBody(who, titles, released), Group: "kitestring"}
	return b.projectID, m, projPath(b.projectID, "?a=f:"+live[0].Code), live[0].Code, true
}

// draftWho：推送里写记下草稿的会话：「主助理「kitestring-claude」」；没担任身份时写「会话「x」」。
func draftWho(role, title string) string {
	name := roles.Name(role)
	if name == "" {
		name = "会话"
	}
	if title == "" {
		return name
	}
	return name + "「" + title + "」"
}

// clearDraftNotice：用户处理过这条草稿（改了状态、点了知道了），离开「待处理」；这一批都处理完时撤掉推送。
func (h *Hub) clearDraftNotice(ctx context.Context, r store.Requirement) {
	if !r.DraftNotice.Active() {
		return
	}
	ok, err := h.store.ClearDraftNotice(ctx, r.ID)
	if err != nil {
		h.log.Warn("清除草稿待处理失败", "req", r.Code, "err", err)
		return
	}
	if ok {
		h.dismissDraftPush(ctx, r)
	}
}

// dismissDraftPush：r 所在那一批推送里已经没有还在「待处理」的草稿时，撤掉那条推送。
func (h *Hub) dismissDraftPush(ctx context.Context, r store.Requirement) {
	if r.DraftNotice == nil || r.DraftNotice.PushTag == "" {
		return
	}
	tag := r.DraftNotice.PushTag
	tags, err := h.draftPushTags(ctx)
	if err != nil || tags[tag] {
		return
	}
	h.dismissPush(r.ProjectID, notify.EventDraftNoted, tag)
}

// draftPushTags：还有草稿在「待处理」里的推送标签（网页对账、撤推送时用）。
func (h *Hub) draftPushTags(ctx context.Context) (map[string]bool, error) {
	reqs, err := h.store.ListRequirements(ctx, "", []string{store.ReqDraft, store.ReqReady, store.ReqInProgress, store.ReqBlocked})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range reqs {
		if store.DraftNoticeKind(r) != "" && r.DraftNotice.PushTag != "" {
			out[r.DraftNotice.PushTag] = true
		}
	}
	return out, nil
}

func (h *Hub) registerDraftNotice(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "ack-draft-notice", Method: http.MethodPost, Path: "/api/requirements/{ref}/notice/ack", Tags: []string{"requirements"}, Summary: "知道了：已被主调度 / 主助理放行的草稿离开「待处理」（R-668）"},
		func(ctx context.Context, in *refPath) (*reqOut, error) {
			r, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			h.clearDraftNotice(ctx, r)
			r, err = h.store.GetRequirement(ctx, r.ID)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("requirements")
			return &reqOut{Body: r}, nil
		})
}
