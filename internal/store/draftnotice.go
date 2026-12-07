package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// DraftNotice：会话记下的草稿进用户「待处理」的记录（R-668）。用户在网页新建的需求没有。
// 只有本功能上线后会话新记的草稿才有；老草稿不补。
// 进「待处理」的口径（前后端一致，见 DraftNoticeKind 与 web/src/lib/waiton.ts 的 draftNoticeKind）：Cleared 为空，且
//   - 需求仍是草稿：要用户处理（放行、改了再放行、搁置）；
//   - 已被主调度 / 主助理放行（Release 未撤回）且在待开始 / 进行中 / 受阻：只告知，不计件数，可撤回放行或「知道了」。
//
// 用户把草稿改成别的状态、点「知道了」时记下 Cleared；只改内容不算处理。撤回放行后清掉 Cleared，回到普通草稿条目。
type DraftNotice struct {
	At           time.Time  `json:"at" doc:"会话记下这条草稿的时间"`
	Session      string     `json:"session" doc:"记下草稿的会话键"`
	SessionTitle string     `json:"session_title,omitempty" doc:"记下时会话名的快照"`
	Role         string     `json:"role,omitempty" doc:"记下时会话的身份快照（pm / aide / dev …，空 = 未担任身份）"`
	Why          string     `json:"why,omitempty" doc:"会话写的为什么记（一句话）；没写时为空"`
	Cleared      *time.Time `json:"cleared_at,omitempty" doc:"用户处理过（改了状态或点了知道了）的时间；为空表示仍在待处理"`
	PushTag      string     `json:"push_tag,omitempty" doc:"合并推送的标签：同一会话短时间连记的几条共用一条推送"`
}

// Active：这条记录现在是否还在「待处理」里（不看需求状态，状态口径见 DraftNoticeKind）。
func (n *DraftNotice) Active() bool { return n != nil && n.Cleared == nil }

// 需求在「待处理」里的两类（R-668）。
const (
	NoticeDraft    = "draft"    // 会话记的草稿，要用户处理
	NoticeReleased = "released" // 已被主调度 / 主助理放行，只告知
)

// DraftNoticeKind：需求现在在「待处理」里算哪一类——NoticeDraft、NoticeReleased，或 "" 不在。
func DraftNoticeKind(r Requirement) string {
	if !r.DraftNotice.Active() {
		return ""
	}
	if r.Status == ReqDraft {
		return NoticeDraft
	}
	if r.Release != nil && (r.Status == ReqReady || r.Status == ReqInProgress || r.Status == ReqBlocked) {
		return NoticeReleased
	}
	return ""
}

func parseDraftNotice(s string) *DraftNotice {
	if s == "" {
		return nil
	}
	var n DraftNotice
	if json.Unmarshal([]byte(s), &n) != nil || n.Session == "" {
		return nil
	}
	return &n
}

func (s *Store) writeDraftNotice(ctx context.Context, reqID string, n *DraftNotice) error {
	raw := ""
	if n != nil {
		b, err := json.Marshal(n)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE requirements SET draft_notice = ? WHERE id = ?`, raw, reqID)
	return err
}

// SetDraftNotice 给会话刚记下的草稿写进「待处理」的记录（R-668）。
func (s *Store) SetDraftNotice(ctx context.Context, reqID string, n DraftNotice) error {
	n.Cleared = nil
	if n.SessionTitle == "" && n.Role == "" {
		n.SessionTitle, n.Role = sessionSnap(ctx, s.db, n.Session)
	}
	if n.At.IsZero() {
		n.At = time.Now().UTC()
	}
	return s.writeDraftNotice(ctx, reqID, &n)
}

// ClearDraftNotice 记下用户已处理（R-668）；原本仍在待处理时返回 true。
func (s *Store) ClearDraftNotice(ctx context.Context, reqID string) (bool, error) {
	r, err := s.GetRequirementLite(ctx, reqID)
	if err != nil {
		return false, err
	}
	if !r.DraftNotice.Active() {
		return false, nil
	}
	t := time.Now().UTC()
	n := *r.DraftNotice
	n.Cleared = &t
	return true, s.writeDraftNotice(ctx, r.ID, &n)
}

// ReopenDraftNotice 撤回放行后让会话记的草稿回到「待处理」（R-668）；没有记录或本来就在时不做事，返回是否改动。
func (s *Store) ReopenDraftNotice(ctx context.Context, reqID string) (bool, error) {
	r, err := s.GetRequirementLite(ctx, reqID)
	if err != nil {
		return false, err
	}
	if r.DraftNotice == nil || r.DraftNotice.Cleared == nil {
		return false, nil
	}
	n := *r.DraftNotice
	n.Cleared = nil
	return true, s.writeDraftNotice(ctx, r.ID, &n)
}

// GetRequirementLite 只读需求行本身（不带证据、时间线、关联会话），按 ID 或 R-编号。
func (s *Store) GetRequirementLite(ctx context.Context, ref string) (Requirement, error) {
	var row *sql.Row
	if seq, ok := parseRef(ref, "R"); ok {
		row = s.db.QueryRowContext(ctx, reqSelect+` WHERE r.seq = ?`, seq)
	} else {
		row = s.db.QueryRowContext(ctx, reqSelect+` WHERE r.id = ?`, ref)
	}
	r, err := scanReq(row)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}
