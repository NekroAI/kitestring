package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrQueueConflict 表示排队网页消息已被领取、送达、撤回或版本已变化（R-905）。
var ErrQueueConflict = errors.New("消息状态已变化，无法修改或撤回")

// ErrFileForbidden 表示附带文件不存在或归属不匹配当前操作者（R-905）。
var ErrFileForbidden = errors.New("附件不存在或无权引用")

const workspaceBaselineKey = "workspace_unread_baseline_at"

// SessionPref 存某个登录主体对某个会话实例的置顶与单调已读游标（R-905）。
type SessionPref struct {
	SessionKey   string
	Pinned       bool
	PinnedAt     *time.Time
	ReadCursorAt *time.Time
}

// EnsureUnreadBaseline 懒初始化工作区首次上线未读基线，避免历史会话全部变红（R-905 §3.4）。
func (s *Store) EnsureUnreadBaseline(ctx context.Context) (time.Time, error) {
	v, err := s.GetSetting(ctx, workspaceBaselineKey)
	if err != nil {
		return time.Time{}, err
	}
	if v != "" {
		if t := parseTS(v); !t.IsZero() {
			return t, nil
		}
	}
	nowTS := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO NOTHING`, workspaceBaselineKey, ts(nowTS))
	if err != nil {
		return time.Time{}, err
	}
	v, err = s.GetSetting(ctx, workspaceBaselineKey)
	if err != nil || v == "" {
		return nowTS, err
	}
	return parseTS(v), nil
}

// SetUnreadBaseline 设置未读基线时间（主要用于隔离测试验证首次上线口径）。
func (s *Store) SetUnreadBaseline(ctx context.Context, at time.Time) error {
	return s.SetSetting(ctx, workspaceBaselineKey, ts(at.UTC()))
}

// SetSessionPin 设置或取消指定登录主体对会话实例的置顶（R-905）。
func (s *Store) SetSessionPin(ctx context.Context, principal, sessionKey string, pinned bool) (SessionPref, error) {
	if principal == "" {
		principal = "owner"
	}
	n := now()
	pinnedAt := ""
	pInt := 0
	if pinned {
		pinnedAt = n
		pInt = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO session_prefs(principal, session_key, pinned, pinned_at, read_cursor_at, updated_at)
		VALUES(?, ?, ?, ?, '', ?)
		ON CONFLICT(principal, session_key) DO UPDATE SET
			pinned = excluded.pinned,
			pinned_at = CASE WHEN excluded.pinned = 1 THEN CASE WHEN session_prefs.pinned = 1 AND session_prefs.pinned_at <> '' THEN session_prefs.pinned_at ELSE excluded.pinned_at END ELSE '' END,
			updated_at = excluded.updated_at`,
		principal, sessionKey, pInt, pinnedAt, n)
	if err != nil {
		return SessionPref{}, err
	}
	return s.getSessionPref(ctx, principal, sessionKey)
}

// AdvanceSessionReadCursor 推进指定登录主体对会话实例的已读游标：严格单调递增，跨端永不倒退（R-905 §3.4）。
func (s *Store) AdvanceSessionReadCursor(ctx context.Context, principal, sessionKey string, cursorAt time.Time) (SessionPref, error) {
	if principal == "" {
		principal = "owner"
	}
	if cursorAt.IsZero() {
		cursorAt = time.Now().UTC()
	}
	curTS := ts(cursorAt.UTC())
	n := now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO session_prefs(principal, session_key, pinned, pinned_at, read_cursor_at, updated_at)
		VALUES(?, ?, 0, '', ?, ?)
		ON CONFLICT(principal, session_key) DO UPDATE SET
			read_cursor_at = CASE WHEN excluded.read_cursor_at > session_prefs.read_cursor_at THEN excluded.read_cursor_at ELSE session_prefs.read_cursor_at END,
			updated_at = excluded.updated_at`,
		principal, sessionKey, curTS, n)
	if err != nil {
		return SessionPref{}, err
	}
	return s.getSessionPref(ctx, principal, sessionKey)
}

func (s *Store) getSessionPref(ctx context.Context, principal, sessionKey string) (SessionPref, error) {
	var p SessionPref
	p.SessionKey = sessionKey
	var pinInt int
	var pinnedAt, readAt string
	err := s.db.QueryRowContext(ctx, `SELECT pinned, pinned_at, read_cursor_at FROM session_prefs WHERE principal = ? AND session_key = ?`, principal, sessionKey).
		Scan(&pinInt, &pinnedAt, &readAt)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.Pinned = pinInt != 0
	if pinnedAt != "" {
		t := parseTS(pinnedAt)
		p.PinnedAt = &t
	}
	if readAt != "" {
		t := parseTS(readAt)
		p.ReadCursorAt = &t
	}
	return p, nil
}

// FillWorkspaceSummaries 批量填充会话列表/详情所需的置顶、已读游标、有效互动时间、预览与未读数（零 N+1 查询，R-905 §3 / §7.3）。
// 排序依据只认：用户发言、正式答复、待用户处理的决策/提问；工具调用、心跳、费用与内部 FYI 不影响顺序与未读。
func (s *Store) FillWorkspaceSummaries(ctx context.Context, principal string, list []*Session) error {
	if len(list) == 0 {
		return nil
	}
	if principal == "" {
		principal = "owner"
	}
	baseline, err := s.EnsureUnreadBaseline(ctx)
	if err != nil {
		return err
	}
	keys := make([]string, len(list))
	byKey := make(map[string]*Session, len(list))
	for i, x := range list {
		keys[i] = x.Key
		byKey[x.Key] = x
	}
	ph, args := wsInClause(keys)

	// 1. 批量读置顶与已读游标
	prefArgs := append([]any{principal}, args...)
	rows, err := s.db.QueryContext(ctx, `SELECT session_key, pinned, pinned_at, read_cursor_at FROM session_prefs WHERE principal = ? AND session_key IN `+ph, prefArgs...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var sk, pinnedAt, readAt string
		var pinInt int
		if err := rows.Scan(&sk, &pinInt, &pinnedAt, &readAt); err != nil {
			rows.Close()
			return err
		}
		x := byKey[sk]
		if x == nil {
			continue
		}
		x.WorkspacePinned = pinInt != 0
		if pinnedAt != "" {
			t := parseTS(pinnedAt)
			x.WorkspacePinnedAt = &t
		}
		if readAt != "" {
			t := parseTS(readAt)
			x.ReadCursorAt = &t
		}
	}
	rows.Close()

	// 2. 批量查每个会话最新正式答复、未读正式答复（turn_replies）
	type latestInfo struct {
		at      time.Time
		preview string
		kind    string
	}
	latest := make(map[string]latestInfo, len(list))
	bump := func(sk string, at time.Time, preview, kind string) {
		if at.IsZero() {
			return
		}
		cur, ok := latest[sk]
		if !ok || at.After(cur.at) {
			latest[sk] = latestInfo{at: at, preview: oneLinePreview(preview), kind: kind}
		}
	}

	// 初始化来自 sessions 表已有的正式答复与用户输入时间戳（兼容早于 turn_replies 的旧会话）
	for _, x := range list {
		if x.LastUserInputAt != nil && !x.LastUserInputAt.IsZero() {
			bump(x.Key, *x.LastUserInputAt, x.LastPrompt, "user")
		}
		if x.LastPrompt != "" && x.LastUserInputAt == nil && !x.StartedAt.IsZero() {
			bump(x.Key, x.StartedAt, x.LastPrompt, "user")
		}
	}

	// 读取 sessions.last_reply / last_reply_at 兜底
	rows, err = s.db.QueryContext(ctx, `SELECT key, last_reply, last_reply_at FROM sessions WHERE key IN `+ph, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var sk, reply, replyAt string
		if err := rows.Scan(&sk, &reply, &replyAt); err != nil {
			rows.Close()
			return err
		}
		if replyAt != "" {
			bump(sk, parseTS(replyAt), reply, "reply")
		}
	}
	rows.Close()

	// 批量查 turn_replies（正式答复）
	rows, err = s.db.QueryContext(ctx, `SELECT session_key, at, text FROM turn_replies WHERE session_key IN `+ph+` ORDER BY at ASC`, args...)
	if err != nil {
		return err
	}
	unreadReplies := make(map[string]int, len(list))
	type seenReply struct {
		at   time.Time
		norm string
	}
	seenReplies := make(map[string][]seenReply, len(list))
	for rows.Next() {
		var sk, atStr, text string
		if err := rows.Scan(&sk, &atStr, &text); err != nil {
			rows.Close()
			return err
		}
		x := byKey[sk]
		if x == nil {
			continue
		}
		t := parseTS(atStr)
		bump(sk, t, text, "reply")
		seenReplies[sk] = append(seenReplies[sk], seenReply{at: t, norm: normalizeReplyText(text)})
		cut := baseline
		if x.ReadCursorAt != nil && x.ReadCursorAt.After(cut) {
			cut = *x.ReadCursorAt
		}
		if t.After(cut) {
			unreadReplies[sk]++
		}
	}
	rows.Close()

	// 批量查 turn_messages（正式答复 phase='final'，R-909）：与 turn_replies 交叉去重，不计 commentary 公开进度以免扰动排序和未读口径
	rows, err = s.db.QueryContext(ctx, `SELECT session_key, at, text FROM turn_messages WHERE phase = 'final' AND session_key IN `+ph+` ORDER BY at ASC, seq ASC`, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var sk, atStr, text string
		if err := rows.Scan(&sk, &atStr, &text); err != nil {
			rows.Close()
			return err
		}
		x := byKey[sk]
		if x == nil {
			continue
		}
		t := parseTS(atStr)
		bump(sk, t, text, "reply")
		norm := normalizeReplyText(text)
		dup := false
		for _, sr := range seenReplies[sk] {
			if sr.norm != norm {
				continue
			}
			diff := t.Sub(sr.at)
			if diff < 0 {
				diff = -diff
			}
			if diff <= 120*time.Second {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		seenReplies[sk] = append(seenReplies[sk], seenReply{at: t, norm: norm})
		cut := baseline
		if x.ReadCursorAt != nil && x.ReadCursorAt.After(cut) {
			cut = *x.ReadCursorAt
		}
		if t.After(cut) {
			unreadReplies[sk]++
		}
	}
	rows.Close()

	// 批量查网页用户发言（kind = 'note' 且未撤回）与待用户处理决策（status = 'pending'）
	decArgs := append([]any{KindNote, WebReplyQuestion, KindDecision, DecPending}, args...)
	rows, err = s.db.QueryContext(ctx, `SELECT session_key, kind, status, question, answer, created_at, withdrawn_at
		FROM decisions
		WHERE ((kind = ? AND question = ? AND withdrawn_at = '') OR (kind = ? AND status = ?))
		  AND session_key IN `+ph+`
		ORDER BY created_at ASC`, decArgs...)
	if err != nil {
		return err
	}
	unreadAsks := make(map[string]int, len(list))
	for rows.Next() {
		var sk, kind, status, question, answer, createdAt, withdrawnAt string
		if err := rows.Scan(&sk, &kind, &status, &question, &answer, &createdAt, &withdrawnAt); err != nil {
			rows.Close()
			return err
		}
		x := byKey[sk]
		if x == nil {
			continue
		}
		t := parseTS(createdAt)
		if kind == KindDecision && status == DecPending {
			bump(sk, t, question, "ask")
			cut := baseline
			if x.ReadCursorAt != nil && x.ReadCursorAt.After(cut) {
				cut = *x.ReadCursorAt
			}
			if t.After(cut) {
				unreadAsks[sk]++
			}
		} else if kind == KindNote && withdrawnAt == "" {
			// 用户自己发的消息参与有效互动排序，但绝不计入未读（R-905 §3.4）
			bump(sk, t, answer, "user")
		}
	}
	rows.Close()

	for _, x := range list {
		if info, ok := latest[x.Key]; ok {
			t := info.at
			x.LastInteractionAt = &t
			x.LastPreview = info.preview
			x.LastPreviewKind = info.kind
		} else {
			t := x.StartedAt
			x.LastInteractionAt = &t
			if x.Summary != "" {
				x.LastPreview = oneLinePreview(x.Summary)
			}
		}
		x.UnreadCount = unreadReplies[x.Key] + unreadAsks[x.Key]
		// 若 sessions.last_reply_at 比所有 turn_replies 新且无 turn_replies 记录，按 last_reply_at 补 1 条未读（兼容早于 turn_replies 或纯事件写入的回复）
		if unreadReplies[x.Key] == 0 && x.LastPreviewKind == "reply" && x.LastInteractionAt != nil {
			cut := baseline
			if x.ReadCursorAt != nil && x.ReadCursorAt.After(cut) {
				cut = *x.ReadCursorAt
			}
			if x.LastInteractionAt.After(cut) {
				x.UnreadCount++
			}
		}
	}
	return nil
}

func wsInClause(xs []string) (string, []any) {
	args := make([]any, len(xs))
	ph := make([]string, len(xs))
	for i, x := range xs {
		args[i] = x
		ph[i] = "?"
	}
	return "(" + strings.Join(ph, ",") + ")", args
}

func oneLinePreview(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#>-* "))
		if line != "" {
			r := []rune(line)
			if len(r) > 120 {
				return string(r[:120]) + "…"
			}
			return line
		}
	}
	return ""
}

// GetDecisionByClientReq 按会话键 + 客户端请求标识查已存在的网页消息，用于幂等去重与网络超时后查询原请求（R-905 §4 / §5）。
func (s *Store) GetDecisionByClientReq(ctx context.Context, sessionKey, clientReqID string) (Decision, bool, error) {
	if sessionKey == "" || clientReqID == "" {
		return Decision{}, false, nil
	}
	list, err := s.queryDecs(ctx, decSelect+` WHERE x.session_key = ? AND x.client_req_id = ? LIMIT 1`, sessionKey, clientReqID)
	if err != nil || len(list) == 0 {
		return Decision{}, false, err
	}
	return list[0], true, nil
}

// VerifyUserFiles 校验网页消息引用的附件均存在且属于网页用户上传（R-905 §5 队列操作边界 #1）。
func (s *Store) VerifyUserFiles(ctx context.Context, ids []string) ([]FileRef, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]FileRef, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		var f FileRef
		var uploader string
		err := s.db.QueryRowContext(ctx, `SELECT id, name, mime, size, uploader FROM files WHERE id = ?`, id).
			Scan(&f.ID, &f.Name, &f.Mime, &f.Size, &uploader)
		if err != nil {
			return nil, ErrFileForbidden
		}
		if uploader != "user" {
			return nil, ErrFileForbidden
		}
		out = append(out, f)
	}
	return out, nil
}

// ClaimDecision 原子领取一条待送消息：领取先赢后，后续并发编辑或撤回必被拒绝；若撤回先赢，则返回 false 且不得再投递（R-905 §5）。
func (s *Store) ClaimDecision(ctx context.Context, id, sessionKey string, at time.Time) (bool, Decision, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE decisions
		SET claimed_at = ?, delivery_stage = 'claimed', version = version + 1
		WHERE id = ? AND session_key = ? AND status = ? AND claimed_at = '' AND withdrawn_at = ''`,
		ts(at.UTC()), id, sessionKey, DecAnswered)
	if err != nil {
		return false, Decision{}, err
	}
	n, _ := res.RowsAffected()
	d, gerr := s.GetDecision(ctx, id)
	if gerr != nil {
		return n > 0, Decision{}, gerr
	}
	return n > 0, d, nil
}

// MarkDecisionDispatched 在消息直接转交宿主（如托管 agy ACP）前原子锁定，防止转交后被网页编辑或撤回（R-905 §5）。
func (s *Store) MarkDecisionDispatched(ctx context.Context, id, sessionKey string, at time.Time) (bool, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE decisions
		SET claimed_at = ?, delivery_stage = 'dispatched', version = version + 1
		WHERE id = ? AND session_key = ? AND status = ? AND claimed_at = '' AND withdrawn_at = ''`,
		ts(at.UTC()), id, sessionKey, DecAnswered)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UpdateQueuedWebReply 原子原地修改仍由 Hub 控制的待送网页消息，保持原排序（seq / created_at 不变）并递增版本（R-905 §5）。
func (s *Store) UpdateQueuedWebReply(ctx context.Context, sessionKey, id string, expectedVer int, comment string, files []FileRef) (Decision, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE decisions
		SET answer = ?, answer_files = ?, version = version + 1
		WHERE id = ? AND session_key = ? AND kind = ? AND question = ? AND requirement_id IS NULL
		  AND status = ? AND claimed_at = '' AND withdrawn_at = '' AND version = ?`,
		comment, filesJSON(files), id, sessionKey, KindNote, WebReplyQuestion, DecAnswered, expectedVer)
	if err != nil {
		return Decision{}, err
	}
	n, _ := res.RowsAffected()
	d, gerr := s.GetDecision(ctx, id)
	if gerr != nil {
		return Decision{}, gerr
	}
	if n == 0 {
		return d, ErrQueueConflict
	}
	return d, nil
}

// WithdrawQueuedWebReply 原子撤回仍由 Hub 控制的待送网页消息：成功后状态置 closed、记 withdrawn_at，后续拉取与投递均跳过（R-905 §5）。
func (s *Store) WithdrawQueuedWebReply(ctx context.Context, sessionKey, id string, expectedVer int) (Decision, error) {
	nTS := now()
	res, err := s.db.ExecContext(ctx, `UPDATE decisions
		SET status = ?, withdrawn_at = ?, close_reason = '用户撤回', delivery_stage = 'cancelled', version = version + 1
		WHERE id = ? AND session_key = ? AND kind = ? AND question = ? AND requirement_id IS NULL
		  AND status = ? AND claimed_at = '' AND withdrawn_at = '' AND version = ?`,
		DecClosed, nTS, id, sessionKey, KindNote, WebReplyQuestion, DecAnswered, expectedVer)
	if err != nil {
		return Decision{}, err
	}
	n, _ := res.RowsAffected()
	d, gerr := s.GetDecision(ctx, id)
	if gerr != nil {
		return Decision{}, gerr
	}
	if n == 0 {
		return d, ErrQueueConflict
	}
	return d, nil
}
