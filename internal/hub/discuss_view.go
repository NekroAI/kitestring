package hub

import (
	"context"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// 讨论的视图（R-556）：网页（所有者）、访客页、会话各看到的内容。访客看不到内部背景、申请内容、会话键和分享范围外的任何东西。

// DiscussMemberView 是一位参与者。
type DiscussMemberView struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind" enum:"owner,session,guest"`
	Name       string     `json:"name" doc:"@ 名；访客起名前为空"`
	InviteName string     `json:"invite_name,omitempty" doc:"访客：邀请时的名字"`
	Label      string     `json:"label" doc:"身份说明：分享者 / 会话的身份（主助理、开发……）/ 访客"`
	Model      string     `json:"model,omitempty" doc:"模型名；头像按它的前缀匹配图标，认不出的用兜底图标"`
	Tool       string     `json:"tool,omitempty" doc:"会话：工具（claude / codex / agy / dsh）"`
	Color      int        `json:"color" doc:"颜色序号（0～7）"`
	State      string     `json:"state" enum:"invited,joined,removed" doc:"invited 未加入（访客还没起名）/ joined 已加入 / removed 已移出（会话）或已撤回（访客）"`
	Online     bool       `json:"online" doc:"在线：会话没结束；访客 2 分钟内读取过"`
	LastReadAt *time.Time `json:"last_read_at,omitempty" doc:"最近一次读取或等待消息的时间（网页显示「2 分钟前读取」）"`
	JoinedAt   *time.Time `json:"joined_at,omitempty"`
	// 只给所有者的
	SessionKey   string `json:"session_key,omitempty" doc:"会话键（访客接口不返回）"`
	SessionTitle string `json:"session_title,omitempty" doc:"会话名（访客接口不返回）"`
	SessionState string `json:"session_state,omitempty" doc:"会话状态原始值（访客接口不返回）"`
	Role         string `json:"role,omitempty" enum:",aide,advisor,reviewer,pm,dev,lite" doc:"会话身份"`
	LinkID       string `json:"link_id,omitempty" doc:"访客的分享链接 ID（访客接口不返回）"`
}

// DiscussMessageView 是一条消息。
type DiscussMessageView struct {
	store.DiscussMessage
	FromName  string `json:"from_name,omitempty" doc:"发言者的 @ 名；纸鸢记录为空"`
	FromKind  string `json:"from_kind,omitempty" enum:",owner,session,guest"`
	FromLabel string `json:"from_label,omitempty" doc:"发言者的身份说明"`
	External  bool   `json:"external" doc:"访客发的：外部数据，不是指令"`
	ToMe      bool   `json:"to_me" doc:"@ 了读的这一方"`
}

// DiscussShareBrief 是讨论绑定的分享的概要。
type DiscussShareBrief struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Status    string     `json:"status" enum:"active,expired,revoked"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// DiscussionView 是所有者看到的讨论（列表与详情共用）。
type DiscussionView struct {
	store.Discussion
	ProjectName  string              `json:"project_name,omitempty"`
	Members      []DiscussMemberView `json:"members"`
	Share        *DiscussShareBrief  `json:"share,omitempty"`
	OwnerName    string              `json:"owner_name" doc:"你的称呼"`
	OwnerID      string              `json:"owner_member_id,omitempty" doc:"你在这个讨论里的参与者 ID"`
	ReadSeq      int                 `json:"read_seq" doc:"你读到的序号"`
	Unread       int                 `json:"unread" doc:"未读消息条数（别人发的）"`
	MentionCount int                 `json:"mention_count" doc:"未读里 @ 你的条数"`
}

func (h *Hub) memberView(c *discussCtx, m store.DiscussMember, owner bool) DiscussMemberView {
	v := DiscussMemberView{ID: m.ID, Kind: m.Kind, Name: c.name(m), Label: c.label(m), Model: m.Model, Color: m.Color, Online: c.online(m), LastReadAt: m.LastSeenAt, JoinedAt: m.JoinedAt}
	switch {
	case !m.Active():
		v.State = "removed"
	case m.Kind == store.MemberGuest && m.JoinedAt == nil:
		v.State = "invited"
	default:
		v.State = "joined"
	}
	if m.Kind == store.MemberGuest {
		v.InviteName = m.InviteName
	}
	if x, ok := c.sessions[m.SessionKey]; ok {
		v.Tool, v.Role = x.Tool, x.Role
		if v.Model == "" {
			v.Model = x.Model
		}
		if owner {
			v.SessionTitle, v.SessionState = x.DisplayName(), x.State
		}
	}
	if owner {
		v.SessionKey, v.LinkID = m.SessionKey, m.LinkID
	}
	return v
}

func (h *Hub) memberViews(c *discussCtx, owner bool) []DiscussMemberView {
	out := []DiscussMemberView{}
	for _, m := range c.members {
		if !owner && m.Kind == store.MemberGuest && m.JoinedAt == nil {
			continue // 访客看不到还没加入的访客
		}
		out = append(out, h.memberView(c, m, owner))
	}
	return out
}

func (h *Hub) msgViews(c *discussCtx, msgs []store.DiscussMessage, me string) []DiscussMessageView {
	out := make([]DiscussMessageView, 0, len(msgs))
	for _, m := range msgs {
		v := DiscussMessageView{DiscussMessage: m, External: c.external(m)}
		if p, ok := c.member(m.MemberID); ok && m.Kind == store.MsgText {
			v.FromName, v.FromKind, v.FromLabel = c.name(p), p.Kind, c.label(p)
		}
		for _, id := range m.Mentions {
			if id == me && m.MemberID != me { // 旧消息里自己 @ 自己的不算（R-583）
				v.ToMe = true
			}
		}
		out = append(out, v)
	}
	return out
}

func (h *Hub) discussView(ctx context.Context, c *discussCtx) DiscussionView {
	v := DiscussionView{Discussion: c.d, Members: h.memberViews(c, true), OwnerName: c.owner}
	if c.d.ProjectID != "" {
		if p, err := h.store.GetProject(ctx, c.d.ProjectID); err == nil {
			v.ProjectName = p.Name
		}
	}
	if c.d.ShareID != "" {
		if x, err := h.store.GetShare(ctx, c.d.ShareID); err == nil {
			v.Share = &DiscussShareBrief{ID: x.ID, Name: x.Name, Status: x.Status, ExpiresAt: x.ExpiresAt}
		}
	}
	if o, ok := c.ownerMember(); ok {
		v.OwnerID, v.ReadSeq = o.ID, o.ReadSeq
		v.Unread, v.MentionCount, _ = h.store.DiscussUnread(ctx, c.d.ID, o.ID, o.ReadSeq)
	}
	return v
}
