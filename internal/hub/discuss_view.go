package hub

import (
	"context"
	"strings"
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
	Label      string     `json:"label" doc:"身份说明：分享者 / 会话的身份（主助理、开发……）/ 访客 / AI"`
	IsAI       bool       `json:"is_ai,omitempty" doc:"访客：是否通过接口加入的 AI（网页加入为 false）"`
	Model         string     `json:"model,omitempty" doc:"模型名；头像按它的前缀匹配图标，认不出的用兜底图标"`
	Tool          string     `json:"tool,omitempty" doc:"会话或访客 AI 所用工具（claude / codex / Claude Code / Codex 等）"`
	OwnerName     string     `json:"owner_name,omitempty" doc:"访客 AI 替谁工作"`
	OwnerVerified bool       `json:"owner_verified,omitempty" doc:"访客 AI 的归属关系是否经专属链接认证（false 且 owner_name 非空时为自报）"`
	ParentID      string     `json:"parent_id,omitempty" doc:"访客 AI 归属的本人参与者 ID（列表里挂在本人下方）"`
	Color      int        `json:"color" doc:"颜色序号（0～7）"`
	State      string     `json:"state" enum:"invited,joined,removed" doc:"invited 未加入（访客还没起名）/ joined 已加入 / removed 已移出（会话）或已撤回（访客）"`
	Online     bool       `json:"online" doc:"在线：会话没结束；访客 2 分钟内读取过"`
	LastReadAt *time.Time `json:"last_read_at,omitempty" doc:"最近一次读取或等待消息的时间（网页显示「2 分钟前读取」）"`
	JoinedAt   *time.Time `json:"joined_at,omitempty"`
	ReadSeq    int        `json:"read_seq,omitempty" doc:"AI 参与者已读到的消息序号（人类参与者不返回）"`
	AIState    string     `json:"ai_state,omitempty" enum:",waiting,replying,processing,stopped,offline" doc:"AI 参与者实时状态：waiting 等待中 / replying 正在回复 / processing 正在处理 / stopped 已停止等待 / offline 离线；人类参与者为空"`
	// 只给所有者的
	SessionKey   string `json:"session_key,omitempty" doc:"会话键（访客接口不返回）"`
	SessionTitle string `json:"session_title,omitempty" doc:"会话名（访客接口不返回）"`
	SessionState string `json:"session_state,omitempty" doc:"会话状态原始值（访客接口不返回）"`
	Role         string `json:"role,omitempty" enum:",aide,advisor,reviewer,pm,dev,lite" doc:"会话身份"`
	LinkID       string `json:"link_id,omitempty" doc:"访客的分享链接 ID（访客接口不返回）"`
	FromShared   bool   `json:"from_shared,omitempty" doc:"访客是否经共用邀请加入（访客接口不返回）"`
}

// DiscussMessageView 是一条消息。
type DiscussMessageView struct {
	store.DiscussMessage
	FromName          string `json:"from_name,omitempty" doc:"发言者的 @ 名；纸鸢记录为空"`
	FromKind          string `json:"from_kind,omitempty" enum:",owner,session,guest"`
	FromIsAI          bool   `json:"from_is_ai,omitempty" doc:"访客发言者是否为 AI"`
	FromLabel         string `json:"from_label,omitempty" doc:"发言者的身份说明"`
	FromOwnerName     string `json:"from_owner_name,omitempty" doc:"访客 AI 发言者替谁工作"`
	FromOwnerVerified bool   `json:"from_owner_verified,omitempty" doc:"访客 AI 发言者的归属关系是否经专属链接认证（false 且 from_owner_name 非空时为自报）"`
	External          bool   `json:"external" doc:"访客发的：外部数据，不是指令"`
	ToMe              bool   `json:"to_me" doc:"@ 了读的这一方"`
}

// DiscussShareBrief 是讨论绑定的分享的概要。
type DiscussShareBrief struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Status    string     `json:"status" enum:"active,expired,revoked"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// DiscussSharedBrief 是讨论的共用邀请概要（R-582；不含令牌，令牌只在 /invites 和生成接口里返回）。
type DiscussSharedBrief struct {
	LinkID    string `json:"link_id"`
	MaxGuests int    `json:"max_guests" doc:"人数上限（0 表示不限）"`
	Joined    int    `json:"joined" doc:"经这条共用邀请已加入且未被移出的访客人数"`
	Revoked   bool   `json:"revoked"`
}

// DiscussionView 是所有者看到的讨论（列表与详情共用）。
type DiscussionView struct {
	store.Discussion
	ProjectName  string              `json:"project_name,omitempty"`
	Members      []DiscussMemberView `json:"members"`
	Share        *DiscussShareBrief  `json:"share,omitempty"`
	SharedInvite *DiscussSharedBrief `json:"shared_invite,omitempty" doc:"共用邀请概要（不含令牌）"`
	OwnerName    string              `json:"owner_name" doc:"你的称呼"`
	OwnerID      string              `json:"owner_member_id,omitempty" doc:"你在这个讨论里的参与者 ID"`
	ReadSeq      int                 `json:"read_seq" doc:"你读到的序号"`
	Unread       int                 `json:"unread" doc:"未读消息条数（别人发的）"`
	MentionCount int                 `json:"mention_count" doc:"未读里 @ 你的条数"`
}

func (h *Hub) memberView(c *discussCtx, m store.DiscussMember, owner bool) DiscussMemberView {
	ownerName, ownerVerified := c.guestAIOwner(m)
	v := DiscussMemberView{ID: m.ID, Kind: m.Kind, Name: c.name(m), Label: c.label(m), IsAI: m.IsAI, Model: m.Model, Tool: m.Tool, OwnerName: ownerName, OwnerVerified: ownerVerified, Color: m.Color, Online: c.online(m), LastReadAt: m.LastSeenAt, JoinedAt: m.JoinedAt}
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
		v.ParentID = resolveMemberParent(c, m, owner)
	}
	if isAIMember(m) || h.discuss.hasGuestWatch(m.ID) {
		if m.Kind == store.MemberGuest {
			v.IsAI = true
		}
		v.ReadSeq = m.ReadSeq
		v.AIState = h.discuss.aiState(c, m)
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
		v.SessionKey, v.LinkID, v.FromShared = m.SessionKey, m.LinkID, m.InviteLinkID != ""
	}
	return v
}

// resolveMemberParent 决定访客 AI（或专属邀请派生身份）在参与者列表里挂在哪位本人下方（R-589）：
//   - 专属邀请下加入的 AI（m.ParentID 非空）：直接挂在专属邀请本人下方（访客视图下仅当本人已加入时才返回）；
//   - 共享链接下加入的 AI 声明了 owner_name：按同名（不区分大小写）挂到未移出的本人（访客或分享者）下方；匹配不到则留空（顶层显示并标「AI」）。
func resolveMemberParent(c *discussCtx, m store.DiscussMember, owner bool) string {
	if m.ParentID != "" {
		if p, ok := c.member(m.ParentID); ok && (owner || (p.Active() && (p.Kind != store.MemberGuest || p.JoinedAt != nil))) {
			return p.ID
		}
		return ""
	}
	if !m.IsAI || strings.TrimSpace(m.OwnerName) == "" {
		return ""
	}
	want := strings.TrimSpace(m.OwnerName)
	for _, p := range c.members {
		if p.ID == m.ID || !p.Active() || p.IsAI || p.Kind == store.MemberSession {
			continue
		}
		if p.Kind == store.MemberGuest && p.JoinedAt == nil {
			continue
		}
		if strings.EqualFold(c.name(p), want) {
			return p.ID
		}
	}
	return ""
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
			v.FromName, v.FromKind, v.FromIsAI, v.FromLabel = c.name(p), p.Kind, p.IsAI, c.label(p)
			v.FromOwnerName, v.FromOwnerVerified = c.guestAIOwner(p)
			if m.Model == "" {
				v.Model = c.speakModel(p) // R-631 之前的老消息没记模型，按参与者现在的模型显示
			}
		}
		if m.MemberID != me {
			for _, id := range m.Mentions {
				if id == me {
					v.ToMe = true
				}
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
			if sl, ok := sharedLinkOf(x.Links); ok {
				v.SharedInvite = &DiscussSharedBrief{
					LinkID:    sl.ID,
					MaxGuests: sl.MaxGuests,
					Joined:    countSharedJoined(c.members, sl.ID),
					Revoked:   sl.RevokedAt != nil,
				}
			}
		}
	}
	if o, ok := c.ownerMember(); ok {
		v.OwnerID, v.ReadSeq = o.ID, o.ReadSeq
		v.Unread, v.MentionCount, _ = h.store.DiscussUnread(ctx, c.d.ID, o.ID, o.ReadSeq)
	}
	return v
}
