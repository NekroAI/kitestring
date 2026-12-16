package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 访客讨论（R-556 / D-8998 / D-9021）：讨论是独立对象，访客入口借用分享，一个讨论绑定一个分享。
// 讨论负责参与者、讨论背景、消息记录与暂停状态；分享负责邀请链接、访客能看的内容、到期与撤回。

// 讨论状态。
const (
	DiscussPending = "pending" // 待批准：会话提的分享申请
	DiscussActive  = "active"  // 进行中
	DiscussEnded   = "ended"   // 已结束
)

// 结束原因。
const (
	DiscussEndExpired = "expired" // 分享到期
	DiscussEndRevoked = "revoked" // 分享撤回或删除
	DiscussEndClosed  = "closed"  // 你结束了讨论
)

// 参与者类别。
const (
	MemberOwner   = "owner"
	MemberSession = "session"
	MemberGuest   = "guest"
)

// 消息类别与来源。
const (
	MsgText   = "text"
	MsgSystem = "system"

	ViaWeb   = "web"   // 网页（你、访客本人）
	ViaAgent = "agent" // 接口（会话、外部 AI）
)

// 纸鸢记录（system 消息）的类别。
const (
	SysJoin     = "join"     // 访客加入（起名）
	SysPause    = "pause"    // 连续 AI 发言达上限，@ 唤醒暂停
	SysResume   = "resume"   // 恢复 @ 唤醒
	SysRemoved  = "removed"  // 会话移出 / 访客撤回
	SysRestored = "restored" // 恢复
	SysAdded    = "added"    // 新加参与者
	SysEnded    = "ended"    // 讨论结束
	SysReopened = "reopened" // 讨论恢复（分享重新启用、接续新分享）
	SysEdited   = "edited"   // 讨论背景改了
	SysScope    = "scope"    // 分享范围改了（R-621：批准了会话的申请修改分享范围）
)

// DiscussIdleDefault 是空闲时限的默认分钟数（第八节）。
const DiscussIdleDefault = 30

// DiscussAIPauseDefault 是连续 AI 发言暂停上限的默认条数（R-689；0 表示不限）；DiscussAIPauseMax 为最大可设条数。
const (
	DiscussAIPauseDefault = 10
	DiscussAIPauseMax     = 100
)

// DiscussSharedMaxDefault 是共用邀请人数上限的默认值（R-582；0 表示不限）；DiscussSharedMaxLimit 为最大可设人数。
const (
	DiscussSharedMaxDefault = 10
	DiscussSharedMaxLimit   = 100
)

// DiscussMsgMax 是消息正文的字数上限（D-8928 第 3 点）。
const DiscussMsgMax = 2000

// Discussion 是一个讨论。
type Discussion struct {
	ID            string          `json:"id"`
	Code          string          `json:"code" doc:"编号 T-x"`
	ProjectID     string          `json:"project_id,omitempty"`
	ShareID       string          `json:"share_id,omitempty" doc:"绑定的分享；只有内部会话参与的讨论为空"`
	Title         string          `json:"title"`
	BgPublic      string          `json:"bg_public" doc:"讨论背景（对外）：全部参与方可见，含访客和访客的 AI"`
	BgInternal    string          `json:"bg_internal" doc:"讨论背景（内部）：只给参与讨论的本项目会话，访客看不到"`
	Status        string          `json:"status" enum:"pending,active,ended" doc:"pending 待批准 / active 进行中 / ended 已结束"`
	Paused        bool            `json:"paused" doc:"连续 AI 发言达上限后 @ 唤醒暂停（消息照常送达）；有人发言或你点继续后恢复"`
	AIStreak      int             `json:"ai_streak" doc:"连续 AI 发言条数"`
	AIPauseAfter  int             `json:"ai_pause_after" doc:"连续 AI 发言上限（条）：达到后暂停 @ 唤醒，0 表示不限，默认 10"`
	LastSeq       int             `json:"last_seq" doc:"最后一条消息的序号"`
	LastMessageAt *time.Time      `json:"last_message_at,omitempty"`
	EndedAt       *time.Time      `json:"ended_at,omitempty"`
	EndedReason   string          `json:"ended_reason,omitempty" enum:",expired,revoked,closed" doc:"expired 分享到期 / revoked 分享撤回或删除 / closed 你结束了讨论"`
	IdleMinutes   int             `json:"idle_minutes" doc:"空闲时限（分钟）：外部 AI 只等与自己有关的消息（for=me）时，连续这段时间未被 @ 就停止等待；默认 30"`
	DecisionID    string          `json:"decision_id,omitempty" doc:"分享申请的决策"`
	RequestedBy   string          `json:"requested_by,omitempty" doc:"提分享申请的会话"`
	Request       *DiscussRequest `json:"request,omitempty" doc:"分享申请的内容（待批准时是会话拟的，批准后是最终批准的）"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// DiscussRequest 是会话提的「分享申请（含讨论）」：用户在审批卡上可改后批准。
type DiscussRequest struct {
	Quote        string      `json:"quote,omitempty" doc:"你的原话（会话据此拟申请）"`
	Reason       string      `json:"reason,omitempty" doc:"申请说明"`
	Items        []ShareItem `json:"items" doc:"分享内容：需求、计划、阶段、资源库等；为空且没有邀请时不建分享"`
	Sessions     []string    `json:"sessions" doc:"参与讨论的会话键"`
	Guests       []string    `json:"guests" doc:"专属访客名单（可选，每位访客一条专属邀请）"`
	SharedInvite *bool       `json:"shared_invite,omitempty" doc:"是否默认生成一条共用邀请（省略为 true）"`
	MaxGuests    *int        `json:"max_guests,omitempty" doc:"共用邀请的人数上限（0 表示不限；省略用默认）"`
	ExpiresAt    *time.Time  `json:"expires_at,omitempty" doc:"到期时间；省略表示永久"`
	IdleMinutes  int         `json:"idle_minutes,omitempty" doc:"空闲时限（分钟）：外部 AI 连续这段时间未被 @ 就停止等待；0 用默认 30"`
	AIPauseAfter *int        `json:"ai_pause_after,omitempty" doc:"连续 AI 发言上限（0 表示不限；省略默认 10）"`
}

// EffectiveAIPauseAfter：申请的连续 AI 发言上限（省略时返回默认值 10，<= 0 表示关闭限制即 0）。
func (r DiscussRequest) EffectiveAIPauseAfter() int {
	if r.AIPauseAfter != nil {
		if *r.AIPauseAfter <= 0 {
			return 0
		}
		return *r.AIPauseAfter
	}
	return DiscussAIPauseDefault
}

// UseSharedInvite：申请是否生成共用邀请（省略时默认为 true）。
func (r DiscussRequest) UseSharedInvite() bool {
	return r.SharedInvite == nil || *r.SharedInvite
}

// SharedMaxGuests：申请的共用邀请人数上限（省略时用默认值）。
func (r DiscussRequest) SharedMaxGuests() int {
	if r.MaxGuests != nil {
		if *r.MaxGuests < 0 {
			return 0
		}
		return *r.MaxGuests
	}
	return DiscussSharedMaxDefault
}

// DiscussMember 是讨论的一位参与者。
type DiscussMember struct {
	ID           string     `json:"id"`
	DiscussionID string     `json:"discussion_id"`
	Kind         string     `json:"kind" enum:"owner,session,guest"`
	SessionKey   string     `json:"session_key,omitempty"`
	LinkID       string     `json:"link_id,omitempty" doc:"访客：分享链接 ID"`
	InviteLinkID string     `json:"invite_link_id,omitempty" doc:"访客：经哪条共用邀请加入（个人专属邀请为空）"`
	OriginLinkID string     `json:"origin_link_id,omitempty" doc:"访客：专属邀请的根链接 ID（撤回专属邀请时连同人与 AI 一起失效）"`
	ParentID     string     `json:"parent_id,omitempty" doc:"访客 AI：专属邀请下归属的本人参与者 ID"`
	IsAI         bool       `json:"is_ai,omitempty" doc:"访客：是否通过接口加入的 AI"`
	Tool         string     `json:"tool,omitempty" doc:"访客 AI：所用工具名（如 Codex、Claude Code）"`
	OwnerName    string     `json:"owner_name,omitempty" doc:"访客 AI：声明替谁工作"`
	InviteName   string     `json:"invite_name,omitempty" doc:"访客：邀请时的名字"`
	Name         string     `json:"name" doc:"@ 名；访客起名前为空"`
	Model        string     `json:"model,omitempty"`
	Color        int        `json:"color" doc:"颜色序号（0～7），按加入顺序自动分配"`
	JoinedAt     *time.Time `json:"joined_at,omitempty" doc:"访客起名加入的时间"`
	RemovedAt    *time.Time `json:"removed_at,omitempty" doc:"会话被移出 / 访客被撤回的时间；恢复时清除"`
	ReadSeq      int        `json:"read_seq" doc:"读到的序号"`
	LastSeenAt   *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// Active：参与者没被移出或撤回。
func (m DiscussMember) Active() bool { return m.RemovedAt == nil }

// DiscussMessage 是讨论里的一条消息。
type DiscussMessage struct {
	DiscussionID string    `json:"discussion_id"`
	Seq          int       `json:"seq"`
	MemberID     string    `json:"member_id,omitempty" doc:"发言的参与者；纸鸢记录为空"`
	Kind         string    `json:"kind" enum:"text,system"`
	Sys          string    `json:"sys,omitempty" enum:",join,pause,resume,removed,restored,added,ended,reopened,edited,scope" doc:"纸鸢记录的类别"`
	Text         string    `json:"text"`
	Files        []FileRef `json:"files"`
	Mentions     []string  `json:"mentions" doc:"被 @ 的参与者 ID"`
	Via          string    `json:"via,omitempty" enum:",web,agent" doc:"web 网页 / agent 接口（会话、外部 AI）"`
	Model        string    `json:"model,omitempty" doc:"发言时所用的模型；只记我方会话和报了模型的访客 AI，其他为空"`
	CreatedAt    time.Time `json:"created_at"`
}

func discussCode(seq int) string { return "T-" + strconv.Itoa(seq) }

const discussSelect = `SELECT id, seq, project_id, share_id, title, bg_public, bg_internal, status, paused, ai_streak, ai_pause_after, last_seq, last_message_at,
	ended_at, ended_reason, idle_minutes, decision_id, requested_by, request_json, created_at, updated_at FROM discussions`

func scanDiscussion(row interface{ Scan(...any) error }) (Discussion, error) {
	var x Discussion
	var seq int
	var lastAt, ended, req, created, updated string
	if err := row.Scan(&x.ID, &seq, &x.ProjectID, &x.ShareID, &x.Title, &x.BgPublic, &x.BgInternal, &x.Status, &x.Paused, &x.AIStreak, &x.AIPauseAfter, &x.LastSeq, &lastAt,
		&ended, &x.EndedReason, &x.IdleMinutes, &x.DecisionID, &x.RequestedBy, &req, &created, &updated); err != nil {
		return x, err
	}
	x.Code = discussCode(seq)
	x.LastMessageAt = parseNullTS(sql.NullString{String: lastAt, Valid: lastAt != ""})
	x.EndedAt = parseNullTS(sql.NullString{String: ended, Valid: ended != ""})
	if req != "" {
		var r DiscussRequest
		if json.Unmarshal([]byte(req), &r) == nil {
			x.Request = &r
		}
	}
	x.CreatedAt, x.UpdatedAt = parseTS(created), parseTS(updated)
	return x, nil
}

func reqJSON(r *DiscussRequest) string {
	if r == nil {
		return ""
	}
	if r.Items == nil {
		r.Items = []ShareItem{}
	}
	if r.Sessions == nil {
		r.Sessions = []string{}
	}
	if r.Guests == nil {
		r.Guests = []string{}
	}
	b, _ := json.Marshal(r)
	return string(b)
}

// CreateDiscussion 新建讨论（待批准或进行中），返回带编号的记录。
// AIPauseAfter 为 0 表示关闭限制，< 0 时用默认值 DiscussAIPauseDefault（10）。
func (s *Store) CreateDiscussion(ctx context.Context, x Discussion) (Discussion, error) {
	if x.ID == "" {
		x.ID = protocol.NewID()
	}
	if x.Status == "" {
		x.Status = DiscussActive
	}
	if x.IdleMinutes <= 0 {
		x.IdleMinutes = DiscussIdleDefault
	}
	if x.AIPauseAfter < 0 {
		x.AIPauseAfter = DiscussAIPauseDefault
	}
	n := now()
	err := s.tx(ctx, func(t *sql.Tx) error {
		var seq int
		if err := t.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM discussions`).Scan(&seq); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `INSERT INTO discussions(id, seq, project_id, share_id, title, bg_public, bg_internal, status, ai_pause_after, idle_minutes, decision_id, requested_by, request_json, created_at, updated_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			x.ID, seq, x.ProjectID, x.ShareID, x.Title, x.BgPublic, x.BgInternal, x.Status, x.AIPauseAfter, x.IdleMinutes, x.DecisionID, x.RequestedBy, reqJSON(x.Request), n, n)
		return err
	})
	if err != nil {
		return x, err
	}
	return s.GetDiscussion(ctx, x.ID)
}

// GetDiscussion 按 ID 或编号 T-x 读取讨论。
func (s *Store) GetDiscussion(ctx context.Context, ref string) (Discussion, error) {
	ref = strings.TrimSpace(ref)
	var row *sql.Row
	if n, ok := strings.CutPrefix(strings.ToUpper(ref), "T-"); ok {
		seq, err := strconv.Atoi(n)
		if err != nil {
			return Discussion{}, ErrNotFound
		}
		row = s.db.QueryRowContext(ctx, discussSelect+` WHERE seq = ?`, seq)
	} else {
		row = s.db.QueryRowContext(ctx, discussSelect+` WHERE id = ?`, ref)
	}
	x, err := scanDiscussion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// DiscussionByDecision 按分享申请的决策 ID 找讨论。
func (s *Store) DiscussionByDecision(ctx context.Context, decisionID string) (Discussion, error) {
	if decisionID == "" {
		return Discussion{}, ErrNotFound
	}
	x, err := scanDiscussion(s.db.QueryRowContext(ctx, discussSelect+` WHERE decision_id = ?`, decisionID))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// DiscussionByShare 找绑定这个分享的讨论。
func (s *Store) DiscussionByShare(ctx context.Context, shareID string) (Discussion, error) {
	if shareID == "" {
		return Discussion{}, ErrNotFound
	}
	x, err := scanDiscussion(s.db.QueryRowContext(ctx, discussSelect+` WHERE share_id = ? ORDER BY seq DESC LIMIT 1`, shareID))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	return x, err
}

// ListDiscussions 列出讨论（新的在前）；status 为空时不含待批准的。
func (s *Store) ListDiscussions(ctx context.Context, status ...string) ([]Discussion, error) {
	q := discussSelect + ` WHERE status != 'pending'`
	var args []any
	if len(status) > 0 {
		q = discussSelect + ` WHERE status IN (` + strings.TrimSuffix(strings.Repeat("?,", len(status)), ",") + `)`
		for _, st := range status {
			args = append(args, st)
		}
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY seq DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Discussion{}
	for rows.Next() {
		x, err := scanDiscussion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// DiscussionUpdate 是对讨论的修改；nil 表示不改。
type DiscussionUpdate struct {
	Title       *string
	BgPublic    *string
	BgInternal  *string
	ShareID     *string
	ProjectID   *string
	Status      *string
	EndedReason *string
	Request      *DiscussRequest
	IdleMinutes  *int
	AIPauseAfter *int
}

// UpdateDiscussion 修改讨论的标题、背景、绑定的分享、状态。状态改为进行中时清除结束时间，改为已结束时记下。
func (s *Store) UpdateDiscussion(ctx context.Context, id string, u DiscussionUpdate) (Discussion, error) {
	err := s.tx(ctx, func(t *sql.Tx) error {
		set := func(col string, v any) error {
			_, err := t.ExecContext(ctx, `UPDATE discussions SET `+col+` = ?, updated_at = ? WHERE id = ?`, v, now(), id)
			return err
		}
		for col, v := range map[string]*string{"title": u.Title, "bg_public": u.BgPublic, "bg_internal": u.BgInternal, "share_id": u.ShareID, "project_id": u.ProjectID, "ended_reason": u.EndedReason} {
			if v != nil {
				if err := set(col, *v); err != nil {
					return err
				}
			}
		}
		if u.IdleMinutes != nil {
			if err := set("idle_minutes", *u.IdleMinutes); err != nil {
				return err
			}
		}
		if u.AIPauseAfter != nil {
			if err := set("ai_pause_after", *u.AIPauseAfter); err != nil {
				return err
			}
		}
		if u.Request != nil {
			if err := set("request_json", reqJSON(u.Request)); err != nil {
				return err
			}
		}
		if u.Status != nil {
			if err := set("status", *u.Status); err != nil {
				return err
			}
			ended := ""
			if *u.Status == DiscussEnded {
				ended = now()
			} else if err := set("ended_reason", ""); err != nil {
				return err
			}
			if err := set("ended_at", ended); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Discussion{}, err
	}
	return s.GetDiscussion(ctx, id)
}

// SetDiscussionPause 改暂停状态和连续 AI 发言条数。
func (s *Store) SetDiscussionPause(ctx context.Context, id string, paused bool, streak int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE discussions SET paused = ?, ai_streak = ?, updated_at = ? WHERE id = ?`, paused, streak, now(), id)
	return err
}

// DeleteDiscussion 删除讨论（被拒的申请）。
func (s *Store) DeleteDiscussion(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM discussions WHERE id = ?`, id)
	return err
}

// ---------- 参与者 ----------

const memberSelect = `SELECT id, discussion_id, kind, session_key, link_id, invite_link_id, origin_link_id, parent_id, is_ai, tool, owner_name, invite_name, name, model, color, joined_at, removed_at, read_seq, last_seen_at, created_at FROM discussion_members`

func scanMember(row interface{ Scan(...any) error }) (DiscussMember, error) {
	var m DiscussMember
	var isAI int
	var joined, removed, seen, created string
	if err := row.Scan(&m.ID, &m.DiscussionID, &m.Kind, &m.SessionKey, &m.LinkID, &m.InviteLinkID, &m.OriginLinkID, &m.ParentID, &isAI, &m.Tool, &m.OwnerName, &m.InviteName, &m.Name, &m.Model, &m.Color, &joined, &removed, &m.ReadSeq, &seen, &created); err != nil {
		return m, err
	}
	m.IsAI = isAI != 0
	m.JoinedAt = parseNullTS(sql.NullString{String: joined, Valid: joined != ""})
	m.RemovedAt = parseNullTS(sql.NullString{String: removed, Valid: removed != ""})
	m.LastSeenAt = parseNullTS(sql.NullString{String: seen, Valid: seen != ""})
	m.CreatedAt = parseTS(created)
	return m, nil
}

func (s *Store) members(ctx context.Context, where string, args ...any) ([]DiscussMember, error) {
	rows, err := s.db.QueryContext(ctx, memberSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscussMember{}
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DiscussMembers 列出讨论的全部参与者（按加入顺序）。
func (s *Store) DiscussMembers(ctx context.Context, discussionID string) ([]DiscussMember, error) {
	return s.members(ctx, ` WHERE discussion_id = ? ORDER BY created_at, id`, discussionID)
}

// GetDiscussMember 读取一位参与者。
func (s *Store) GetDiscussMember(ctx context.Context, discussionID, id string) (DiscussMember, error) {
	ms, err := s.members(ctx, ` WHERE discussion_id = ? AND id = ?`, discussionID, id)
	if err != nil {
		return DiscussMember{}, err
	}
	if len(ms) == 0 {
		return DiscussMember{}, ErrNotFound
	}
	return ms[0], nil
}

// MemberByLink 按分享链接找访客参与者。
func (s *Store) MemberByLink(ctx context.Context, linkID string) (DiscussMember, error) {
	ms, err := s.members(ctx, ` WHERE link_id = ? AND kind = 'guest' ORDER BY created_at DESC LIMIT 1`, linkID)
	if err != nil {
		return DiscussMember{}, err
	}
	if len(ms) == 0 {
		return DiscussMember{}, ErrNotFound
	}
	return ms[0], nil
}

// SessionMemberships 列出会话参与的讨论里它那一条参与者记录。
func (s *Store) SessionMemberships(ctx context.Context, key string) ([]DiscussMember, error) {
	return s.members(ctx, ` WHERE session_key = ? AND kind = 'session' ORDER BY created_at DESC`, key)
}

// CountSharedLinkActiveGuests 数经某条共用邀请加入且未被移出的访客人数（R-582）。
func (s *Store) CountSharedLinkActiveGuests(ctx context.Context, discussionID, sharedLinkID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM discussion_members WHERE discussion_id = ? AND invite_link_id = ? AND kind = 'guest' AND removed_at = ''`,
		discussionID, sharedLinkID).Scan(&n)
	return n, err
}

// AddDiscussMember 加一位参与者，颜色按已有人数依次分配。
func (s *Store) AddDiscussMember(ctx context.Context, m DiscussMember) (DiscussMember, error) {
	if m.ID == "" {
		m.ID = protocol.NewID()
	}
	err := s.tx(ctx, func(t *sql.Tx) error {
		var n int
		if err := t.QueryRowContext(ctx, `SELECT COUNT(*) FROM discussion_members WHERE discussion_id = ?`, m.DiscussionID).Scan(&n); err != nil {
			return err
		}
		m.Color = n % 8
		isAI := 0
		if m.IsAI {
			isAI = 1
		}
		_, err := t.ExecContext(ctx, `INSERT INTO discussion_members(id, discussion_id, kind, session_key, link_id, invite_link_id, origin_link_id, parent_id, is_ai, tool, owner_name, invite_name, name, model, color, joined_at, created_at)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, m.ID, m.DiscussionID, m.Kind, m.SessionKey, m.LinkID, m.InviteLinkID, m.OriginLinkID, m.ParentID, isAI, m.Tool, m.OwnerName, m.InviteName, m.Name, m.Model, m.Color, tsOrEmpty(m.JoinedAt), now())
		return err
	})
	if err != nil {
		return m, err
	}
	return s.GetDiscussMember(ctx, m.DiscussionID, m.ID)
}

// MemberUpdate 是对参与者的修改；nil 表示不改。
type MemberUpdate struct {
	LinkID       *string
	OriginLinkID *string
	Name         *string
	Model        *string
	Tool         *string
	OwnerName    *string
	Joined        bool  // 记下加入时间（访客起名）
	Removed       *bool // 移出 / 撤回，false 恢复
	ReadSeq       *int  // 只往前走
	ReadSeqContig bool  // 为真时仅在当前 read_seq >= *ReadSeq-1（前序已连续读完）时推进
	Seen          bool
}

// UpdateDiscussMember 修改参与者。
func (s *Store) UpdateDiscussMember(ctx context.Context, discussionID, id string, u MemberUpdate) (DiscussMember, error) {
	err := s.tx(ctx, func(t *sql.Tx) error {
		set := func(col string, v any) error {
			_, err := t.ExecContext(ctx, `UPDATE discussion_members SET `+col+` = ? WHERE discussion_id = ? AND id = ?`, v, discussionID, id)
			return err
		}
		for col, v := range map[string]*string{
			"link_id":        u.LinkID,
			"origin_link_id": u.OriginLinkID,
			"name":           u.Name,
			"model":          u.Model,
			"tool":           u.Tool,
			"owner_name":     u.OwnerName,
		} {
			if v != nil {
				if err := set(col, *v); err != nil {
					return err
				}
			}
		}
		if u.Joined {
			if err := set("joined_at", now()); err != nil {
				return err
			}
		}
		if u.Removed != nil {
			v := ""
			if *u.Removed {
				v = now()
			}
			if err := set("removed_at", v); err != nil {
				return err
			}
		}
		if u.ReadSeq != nil {
			if u.ReadSeqContig {
				if _, err := t.ExecContext(ctx, `UPDATE discussion_members SET read_seq = MAX(read_seq, ?) WHERE discussion_id = ? AND id = ? AND read_seq >= ?`, *u.ReadSeq, discussionID, id, *u.ReadSeq-1); err != nil {
					return err
				}
			} else {
				if _, err := t.ExecContext(ctx, `UPDATE discussion_members SET read_seq = MAX(read_seq, ?) WHERE discussion_id = ? AND id = ?`, *u.ReadSeq, discussionID, id); err != nil {
					return err
				}
			}
		}
		if u.Seen {
			if err := set("last_seen_at", now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return DiscussMember{}, err
	}
	return s.GetDiscussMember(ctx, discussionID, id)
}

// ---------- 消息 ----------

const msgSelect = `SELECT discussion_id, seq, member_id, kind, sys, text, files_json, mentions_json, via, model, created_at FROM discussion_messages`

func scanDiscussMsg(row interface{ Scan(...any) error }) (DiscussMessage, error) {
	var m DiscussMessage
	var files, mentions, created string
	if err := row.Scan(&m.DiscussionID, &m.Seq, &m.MemberID, &m.Kind, &m.Sys, &m.Text, &files, &mentions, &m.Via, &m.Model, &created); err != nil {
		return m, err
	}
	m.Files = parseFiles(files)
	m.Mentions = []string{}
	_ = json.Unmarshal([]byte(mentions), &m.Mentions)
	if m.Mentions == nil {
		m.Mentions = []string{}
	}
	m.CreatedAt = parseTS(created)
	return m, nil
}

// AddDiscussMessage 追加一条消息，序号在讨论内递增，并更新讨论的最后序号。返回写入的消息。
func (s *Store) AddDiscussMessage(ctx context.Context, m DiscussMessage) (DiscussMessage, error) {
	if m.Kind == "" {
		m.Kind = MsgText
	}
	if m.Mentions == nil {
		m.Mentions = []string{}
	}
	ments, _ := json.Marshal(m.Mentions)
	n := time.Now()
	err := s.tx(ctx, func(t *sql.Tx) error {
		if err := t.QueryRowContext(ctx, `SELECT last_seq + 1 FROM discussions WHERE id = ?`, m.DiscussionID).Scan(&m.Seq); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := t.ExecContext(ctx, `INSERT INTO discussion_messages(discussion_id, seq, member_id, kind, sys, text, files_json, mentions_json, via, model, created_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.DiscussionID, m.Seq, m.MemberID, m.Kind, m.Sys, m.Text, filesJSON(m.Files), string(ments), m.Via, m.Model, ts(n)); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `UPDATE discussions SET last_seq = ?, last_message_at = ?, updated_at = ? WHERE id = ?`, m.Seq, ts(n), ts(n), m.DiscussionID)
		return err
	})
	m.CreatedAt = n
	if m.Files == nil {
		m.Files = []FileRef{}
	}
	return m, err
}

// DiscussMessagesAfter 读 after 之后的消息（序号升序），最多 limit 条。
func (s *Store) DiscussMessagesAfter(ctx context.Context, discussionID string, after, limit int) ([]DiscussMessage, error) {
	return s.discussMsgs(ctx, ` WHERE discussion_id = ? AND seq > ? ORDER BY seq LIMIT ?`, discussionID, after, limit)
}

// DiscussHasConcernAfter 判断 after 之后是否存在与 memberID 有关的消息（别人 @ 了它，或系统暂停 / 结束记录）。
// 用 EXISTS 在 (discussion_id, seq) 主键上有界查找，命中即止，不把后续消息载入内存。
func (s *Store) DiscussHasConcernAfter(ctx context.Context, discussionID, memberID string, after int) (bool, error) {
	needle, _ := json.Marshal(memberID)
	var hit int
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM discussion_messages
		WHERE discussion_id = ? AND seq > ?
		  AND (
			(member_id != ? AND instr(mentions_json, ?) > 0)
			OR (kind = ? AND sys IN (?, ?))
		  )
	)`, discussionID, after, memberID, string(needle), MsgSystem, SysPause, SysEnded).Scan(&hit)
	return hit != 0, err
}

// DiscussMessagesBefore 读 before 之前的最近 limit 条（序号升序）；before 为 0 表示最新的。
func (s *Store) DiscussMessagesBefore(ctx context.Context, discussionID string, before, limit int) ([]DiscussMessage, error) {
	if before <= 0 {
		before = int(^uint(0) >> 1)
	}
	out, err := s.discussMsgs(ctx, ` WHERE discussion_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`, discussionID, before, limit)
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, err
}

func (s *Store) discussMsgs(ctx context.Context, where string, args ...any) ([]DiscussMessage, error) {
	rows, err := s.db.QueryContext(ctx, msgSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscussMessage{}
	for rows.Next() {
		m, err := scanDiscussMsg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DiscussUnread 数 after 之后别人发的消息条数，以及其中 @ 了 memberID 的条数。
func (s *Store) DiscussUnread(ctx context.Context, discussionID, memberID string, after int) (unread, mentions int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN mentions_json LIKE ? THEN 1 ELSE 0 END), 0) FROM discussion_messages
		WHERE discussion_id = ? AND seq > ? AND kind = 'text' AND member_id != ?`, `%"`+memberID+`"%`, discussionID, after, memberID).Scan(&unread, &mentions)
	return
}

// DiscussionHasFile：附件出现在这个讨论的消息里。
func (s *Store) DiscussionHasFile(ctx context.Context, discussionID, fileID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM discussion_messages WHERE discussion_id = ? AND files_json LIKE ?`, discussionID, `%"`+fileID+`"%`).Scan(&n)
	return n > 0, err
}

// FileUploader 返回附件的上传方（user、device:<id>、guest:<链接 ID>）。
func (s *Store) FileUploader(ctx context.Context, id string) (string, error) {
	var u string
	err := s.db.QueryRowContext(ctx, `SELECT uploader FROM files WHERE id = ?`, id).Scan(&u)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return u, err
}

// DiscussLastActivity 是参与者最近一次「与它有关」的时间：被 @ 的消息、自己发的消息，没有时为 since。
func (s *Store) DiscussLastActivity(ctx context.Context, discussionID, memberID string, since time.Time) (time.Time, error) {
	var at string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(created_at), '') FROM discussion_messages WHERE discussion_id = ? AND kind = 'text' AND (member_id = ? OR mentions_json LIKE ?)`,
		discussionID, memberID, `%"`+memberID+`"%`).Scan(&at)
	if err != nil {
		return since, err
	}
	if t := parseTS(at); at != "" && t.After(since) {
		return t, nil
	}
	return since, nil
}
