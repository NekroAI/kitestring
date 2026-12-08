package hub

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 会话侧的讨论接口（R-556）：提分享申请（含讨论）、列出参与的讨论、读 / 等 / 发消息。
// 邀请文字（带访客令牌）不经会话：申请的答复和这些接口都不返回访客链接。

type agentDiscussRequestIn struct {
	SessionKey  string        `json:"session_key" minLength:"1"`
	Title       string        `json:"title" minLength:"1" maxLength:"80" doc:"标题（分享名称也用它）"`
	Quote       string        `json:"quote,omitempty" maxLength:"500" doc:"用户的原话（审批卡上原样显示）"`
	Reason      string        `json:"reason,omitempty" maxLength:"300" doc:"申请说明"`
	Items       []shareItemIn `json:"items,omitempty" doc:"分享内容：需求 R-x、计划 P-x 等（访客能看、外部 AI 能读全文）"`
	ItemRefs    []string      `json:"item_refs,omitempty" doc:"分享内容的简写（R-621）：R-x、P-x、A-x（素材默认跟随新版本）、batch:批次名、cat:类别名；和 items 合在一起"`
	Sessions     []string      `json:"sessions,omitempty" doc:"参与讨论的会话（会话键、会话名或身份）；不写只有申请的会话"`
	Guests       []string      `json:"guests,omitempty" doc:"专属访客名单（可选），每位访客一条专属邀请；不写时只生成共用邀请"`
	SharedInvite *bool         `json:"shared_invite,omitempty" doc:"是否默认生成一条共用邀请（省略为 true）"`
	MaxGuests    *int          `json:"max_guests,omitempty" minimum:"0" maximum:"100" doc:"共用邀请的人数上限（0 表示不限；省略默认 10）"`
	Days         *int          `json:"days,omitempty" doc:"有效期天数：7 / 30 / 自定义天数；0 表示永久；不写默认 7"`
	BgPublic    string        `json:"bg_public,omitempty" maxLength:"1500" doc:"讨论背景（对外）：只写本次讨论的背景和约束，通用发言规矩纸鸢默认附带"`
	BgInternal  string        `json:"bg_internal,omitempty" maxLength:"1500" doc:"讨论背景（内部）：只给我方参与会话，访客看不到"`
	IdleMinutes  int           `json:"idle_minutes,omitempty" minimum:"0" maximum:"1440" doc:"空闲时限（分钟），默认 30"`
	AIPauseAfter *int          `json:"ai_pause_after,omitempty" minimum:"0" maximum:"100" doc:"连续 AI 发言上限（0 表示不限；省略默认 10）"`
}

// AgentDiscussion 是会话看到的讨论：含内部背景，不含访客令牌。
type AgentDiscussion struct {
	Code         string              `json:"code"`
	ID           string              `json:"id"`
	Title        string              `json:"title"`
	Status       string              `json:"status" enum:"pending,active,ended"`
	Paused       bool                `json:"paused"`
	AIPauseAfter int                 `json:"ai_pause_after"`
	BgPublic    string              `json:"bg_public"`
	BgInternal  string              `json:"bg_internal"`
	OwnerName   string              `json:"owner_name"`
	Me          *DiscussMemberView  `json:"me,omitempty"`
	Members     []DiscussMemberView `json:"members"`
	LastSeq     int                 `json:"last_seq"`
	ReadSeq     int                 `json:"read_seq" doc:"本会话读到的序号"`
	ExpiresAt   *time.Time          `json:"expires_at,omitempty"`
	Brief       string              `json:"brief" doc:"给本会话的说明：这里对外可见、讨论背景、参与者与用法"`
	DecisionRef string              `json:"decision,omitempty" doc:"待批准时的分享申请决策编号"`
}

func (h *Hub) agentDiscussView(ctx context.Context, c *discussCtx, me *store.DiscussMember) AgentDiscussion {
	v := AgentDiscussion{Code: c.d.Code, ID: c.d.ID, Title: c.d.Title, Status: c.d.Status, Paused: c.d.Paused, AIPauseAfter: c.d.AIPauseAfter, BgPublic: c.d.BgPublic, BgInternal: c.d.BgInternal,
		OwnerName: c.owner, Members: h.memberViews(c, false), LastSeq: c.d.LastSeq}
	for i := range v.Members {
		v.Members[i].SessionKey = ""
	}
	if me != nil {
		mv := h.memberView(c, *me, false)
		v.Me, v.ReadSeq, v.Brief = &mv, me.ReadSeq, h.discussBrief(c, *me)
	}
	if c.d.ShareID != "" {
		if x, err := h.store.GetShare(ctx, c.d.ShareID); err == nil {
			v.ExpiresAt = x.ExpiresAt
		}
	}
	if c.d.Status == store.DiscussPending {
		if d, err := h.store.GetDecision(ctx, c.d.DecisionID); err == nil {
			v.DecisionRef = d.Code
		}
	}
	return v
}

// agentDiscuss 认出会话和它在讨论里的参与者记录；不在讨论里（或已移出）的不能读写。
func (h *Hub) agentDiscuss(ctx context.Context, key, ref string, write bool) (*discussCtx, store.DiscussMember, error) {
	x, err := h.store.GetSession(ctx, strings.TrimSpace(key))
	if err != nil {
		return nil, store.DiscussMember{}, huma.Error400BadRequest("认不出当前会话：在 Claude Code / Codex 会话里运行，或用 --session 指定")
	}
	c, err := h.loadDiscuss(ctx, ref)
	if err != nil {
		return nil, store.DiscussMember{}, err
	}
	m, ok := c.sessionMember(x.Key)
	if !ok {
		return nil, m, huma.Error403Forbidden(discussNotMember)
	}
	if write && !m.Active() {
		return nil, m, huma.Error403Forbidden(discussRemovedText)
	}
	return c, m, nil
}

// resolveSessionRef 把会话键、会话名或身份换成会话键（本项目或同一工作空间里没结束的会话）。
func (h *Hub) resolveSessionRef(ctx context.Context, projectID, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if x, err := h.store.GetSession(ctx, ref); err == nil {
		return x.Key, nil
	}
	role, _ := roles.Resolve(ref) // 也认身份名和别称：主调度、主助理、PM……
	if role == "" {
		role = ref
	}
	peers, _ := h.store.SpacePeerProjectIDs(ctx, projectID)
	if len(peers) == 0 {
		peers = []string{projectID}
	}
	for _, pid := range peers {
		list, err := h.store.RoleSessions(ctx, pid)
		if err != nil {
			continue
		}
		for _, x := range list {
			if !seatHolder(x) {
				continue
			}
			if strings.EqualFold(x.Name, ref) || strings.EqualFold(x.Title, ref) || x.Role == role {
				return x.Key, nil
			}
		}
	}
	return "", huma.Error400BadRequest(discussSessionUnknown(ref))
}

func (h *Hub) registerDiscussAgent(api huma.API) {
	tag := []string{"agent"}
	h.registerDiscussRefsAgent(api) // 申请修改分享范围（R-621）
	huma.Register(api, huma.Operation{OperationID: "agent-discuss-request", Method: http.MethodPost, Path: "/api/agent/discussions/request", Tags: tag,
		Summary: "会话提分享申请（含讨论）：用户在审批卡上可改后批准，批准后纸鸢建分享、每位访客一条邀请（邀请只在网页上给用户复制）"},
		func(ctx context.Context, in *struct{ Body agentDiscussRequestIn }) (*struct{ Body AgentDiscussion }, error) {
			b := in.Body
			me, err := h.agentSessionOf(ctx, b.SessionKey)
			if err != nil {
				return nil, err
			}
			title := strings.TrimSpace(b.Title)
			if title == "" {
				return nil, huma.Error400BadRequest(discussTitleEmpty)
			}
			if h.looksLikeSecret(b.BgPublic + "\n" + b.BgInternal + "\n" + title) {
				return nil, huma.Error422UnprocessableEntity(discussSecretBlocked)
			}
			sessions := []string{me.Key}
			for _, s := range b.Sessions {
				k, err := h.resolveSessionRef(ctx, me.ProjectID, s)
				if err != nil {
					return nil, err
				}
				sessions = append(sessions, k)
			}
			refItems, err := parseItemRefs(me.ProjectID, b.ItemRefs)
			if err != nil {
				return nil, err
			}
			ap := discussApproveIn{Title: title, Items: append(slices.Clone(b.Items), refItems...), Sessions: sessions, Guests: b.Guests, SharedInvite: b.SharedInvite, MaxGuests: b.MaxGuests, BgPublic: strings.TrimSpace(b.BgPublic), BgInternal: strings.TrimSpace(b.BgInternal), IdleMinutes: b.IdleMinutes, AIPauseAfter: b.AIPauseAfter}
			days := 7
			if b.Days != nil {
				days = *b.Days
			}
			if days < 0 || days > 3650 {
				return nil, huma.Error400BadRequest("有效期天数要在 0～3650 之间（0 表示永久）")
			}
			if days == 0 {
				ap.Forever = true
			} else {
				exp := time.Now().Add(time.Duration(days) * 24 * time.Hour)
				ap.ExpiresAt = &exp
			}
			r, err := h.buildDiscussRequest(ctx, me.ProjectID, ap, &store.DiscussRequest{Quote: strings.TrimSpace(b.Quote), Reason: strings.TrimSpace(b.Reason)})
			if err != nil {
				return nil, err
			}
			ctxText := discussRequestContext(r, ap)
			dec, err := h.store.CreateDecision(ctx, store.Decision{
				Kind: store.KindDecision, SessionKey: me.Key, OriginSession: me.Key, ProjectID: me.ProjectID,
				Question: "分享申请：「" + title + "」", Context: ctxText, Approval: true, Hard: "permission", Risk: "high",
				RequestKind: store.RequestDiscuss, FromRole: me.Role, Recommendation: "批准",
			})
			if err != nil {
				return nil, apiErr(err)
			}
			d, err := h.store.CreateDiscussion(ctx, store.Discussion{ProjectID: me.ProjectID, Title: title, BgPublic: ap.BgPublic, BgInternal: ap.BgInternal, Status: store.DiscussPending,
				IdleMinutes: r.IdleMinutes, AIPauseAfter: r.EffectiveAIPauseAfter(), DecisionID: dec.ID, RequestedBy: me.Key, Request: &r})
			if err != nil {
				return nil, err
			}
			h.decisionsChanged(ctx, dec)
			h.onDecisionRaised(ctx, dec)
			h.broker.publish("discussions")
			c, err := h.discussOf(ctx, d)
			if err != nil {
				return nil, err
			}
			return &struct{ Body AgentDiscussion }{h.agentDiscussView(ctx, c, nil)}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-discussions", Method: http.MethodGet, Path: "/api/agent/discussions", Tags: tag, Summary: "本会话参与的讨论（含待批准的申请）"},
		func(ctx context.Context, in *struct {
			SessionKey string `query:"session_key"`
		}) (*struct {
			Body struct {
				Discussions []AgentDiscussion `json:"discussions"`
			}
		}, error) {
			out := &struct {
				Body struct {
					Discussions []AgentDiscussion `json:"discussions"`
				}
			}{}
			out.Body.Discussions = []AgentDiscussion{}
			ms, err := h.store.SessionMemberships(ctx, in.SessionKey)
			if err != nil {
				return nil, err
			}
			for _, m := range ms {
				d, err := h.store.GetDiscussion(ctx, m.DiscussionID)
				if err != nil {
					continue
				}
				c, err := h.discussOf(ctx, d)
				if err != nil {
					continue
				}
				out.Body.Discussions = append(out.Body.Discussions, h.agentDiscussView(ctx, c, &m))
			}
			pend, _ := h.store.ListDiscussions(ctx, store.DiscussPending)
			for _, d := range pend {
				if d.RequestedBy == in.SessionKey {
					if c, err := h.discussOf(ctx, d); err == nil {
						out.Body.Discussions = append(out.Body.Discussions, h.agentDiscussView(ctx, c, nil))
					}
				}
			}
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-discussion", Method: http.MethodGet, Path: "/api/agent/discussions/{ref}", Tags: tag, Summary: "讨论详情（含内部背景和给本会话的说明）"},
		func(ctx context.Context, in *struct {
			Ref        string `path:"ref"`
			SessionKey string `query:"session_key"`
		}) (*struct{ Body AgentDiscussion }, error) {
			c, m, err := h.agentDiscuss(ctx, in.SessionKey, in.Ref, false)
			if err != nil {
				return nil, err
			}
			return &struct{ Body AgentDiscussion }{h.agentDiscussView(ctx, c, &m)}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-discussion-messages", Method: http.MethodGet, Path: "/api/agent/discussions/{ref}/messages", Tags: tag,
		Summary: "读讨论消息：after 取之后的（不写 = 本会话读到的位置之后），wait 等待新消息（上限 50 秒）；不带 after 且 latest 时取最新一页"},
		func(ctx context.Context, in *struct {
			Ref        string `path:"ref"`
			SessionKey string `query:"session_key"`
			After      int    `query:"after" default:"-1" doc:"游标：取这个序号之后的；不传（-1）见接口说明"`
			Latest     bool   `query:"latest" doc:"取最新一页（不按读到的位置）"`
			Limit      int    `query:"limit"`
			Wait       int    `query:"wait"`
			For        string `query:"for" enum:",me"`
		}) (*discussMessagesOut, error) {
			c, m, err := h.agentDiscuss(ctx, in.SessionKey, in.Ref, false)
			if err != nil {
				return nil, err
			}
			after := optAfter(in.After)
			if after == nil && !in.Latest {
				a := m.ReadSeq
				after = &a
			}
			return h.memberMessages(ctx, c, &m, after, 0, in.Limit, in.Wait, in.For == "me", false)
		})
	huma.Register(api, huma.Operation{OperationID: "agent-discussion-post", Method: http.MethodPost, Path: "/api/agent/discussions/{ref}/messages", Tags: tag,
		Summary: "会话在讨论里发言：正文上限 2000 字（超出拒收，转成附件）；像密钥的内容拦下；这里对外可见"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				SessionKey string   `json:"session_key" minLength:"1"`
				Text       string   `json:"text"`
				Files      []string `json:"files,omitempty" doc:"附件 ID，可多个，同一批附件放在同一条消息里（先用 ks discuss send --file 或上传接口上传）"`
			}
		}) (*discussPostOut, error) {
			c, m, err := h.agentDiscuss(ctx, in.Body.SessionKey, in.Ref, true)
			if err != nil {
				return nil, err
			}
			if h.looksLikeSecret(in.Body.Text) {
				return nil, huma.Error422UnprocessableEntity(discussSecretBlocked)
			}
			// 引用了分享范围外的内容：拒绝发送，提示怎样申请（R-621 / D-10604）
			if bad := h.outOfScopeRefs(ctx, c, in.Body.Text); len(bad) > 0 {
				return nil, huma.Error422UnprocessableEntity(discussOutOfScope(c.d.Code, bad))
			}
			files, err := h.store.ResolveFiles(ctx, in.Body.Files)
			if err != nil {
				return nil, err
			}
			res, err := h.postDiscuss(ctx, c, discussPost{from: m, text: in.Body.Text, files: files, via: store.ViaAgent})
			if err != nil {
				return nil, err
			}
			return postOut(h, c, res, m.ID), nil
		})
}

// discussRequestContext 是分享申请决策卡的说明（审批卡另按申请内容逐项画，可改后批准）。
func discussRequestContext(r store.DiscussRequest, ap discussApproveIn) string {
	var b strings.Builder
	if r.Quote != "" {
		fmt.Fprintf(&b, "你的原话：%s\n", r.Quote)
	}
	if r.Reason != "" {
		fmt.Fprintf(&b, "申请说明：%s\n", r.Reason)
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("分享内容 %d 项", len(r.Items)))
	parts = append(parts, fmt.Sprintf("参与会话 %d 个", len(r.Sessions)))
	if r.UseSharedInvite() {
		if m := r.SharedMaxGuests(); m > 0 {
			parts = append(parts, fmt.Sprintf("共用邀请（上限 %d 人）", m))
		} else {
			parts = append(parts, "共用邀请（不限人数）")
		}
	}
	if len(r.Guests) > 0 {
		parts = append(parts, fmt.Sprintf("专属访客 %d 位", len(r.Guests)))
	}
	b.WriteString(strings.Join(parts, "，") + "。")
	if r.ExpiresAt == nil {
		b.WriteString("永久有效。")
	} else {
		b.WriteString("有效期至 " + r.ExpiresAt.Local().Format("1 月 2 日") + "。")
	}
	return b.String()
}
