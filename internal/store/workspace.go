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

	// 读取 sessions.last_reply / last_reply_at 兜底（仅截断预览长度，不读 20KB 整段正文）
	rows, err = s.db.QueryContext(ctx, `SELECT key, substr(ltrim(last_reply, char(9, 10, 13, 32)), 1, 512), last_reply_at FROM sessions WHERE key IN `+ph, args...)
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

	// 2a. 按会话分别取最新 1 条预览（相关子查询 ORDER BY ... DESC LIMIT 1 命中覆盖索引直达尾条 O(log N)，只读 512 字符预览）。
	type cutEntry struct {
		key    string
		cut    time.Time
		cutTS  string
		pairTS string
	}
	cuts := make([]cutEntry, 0, len(list))
	cutByKey := make(map[string]time.Time, len(list))
	for _, x := range list {
		cut := baseline
		if x.ReadCursorAt != nil && x.ReadCursorAt.After(cut) {
			cut = *x.ReadCursorAt
		}
		cutByKey[x.Key] = cut
		cuts = append(cuts, cutEntry{
			key:    x.Key,
			cut:    cut,
			cutTS:  ts(cut),
			pairTS: ts(cut.Add(-120 * time.Second)),
		})
	}

	unreadReplies := make(map[string]int, len(list))
	hasReplyRows := make(map[string]bool, len(list))
	const cutChunkSize = 200
	for start := 0; start < len(cuts); start += cutChunkSize {
		chunk := cuts[start:min(start+cutChunkSize, len(cuts))]
		keyVals := make([]string, len(chunk))
		keyArgs := make([]any, 0, len(chunk))
		cutVals := make([]string, len(chunk))
		cutArgs := make([]any, 0, len(chunk)*2)
		for i, c := range chunk {
			keyVals[i] = "(?)"
			keyArgs = append(keyArgs, c.key)
			cutVals[i] = "(?, ?)"
			cutArgs = append(cutArgs, c.key, c.cutTS)
		}
		keysCTE := `WITH keys(sk) AS (VALUES ` + strings.Join(keyVals, ",") + `) `
		cutsCTE := `WITH cuts(sk, cut_at) AS (VALUES ` + strings.Join(cutVals, ",") + `) `

		rows, err = s.db.QueryContext(ctx, keysCTE+`SELECT r.session_key, r.at, substr(ltrim(r.text, char(9, 10, 13, 32)), 1, 512)
			FROM keys k
			JOIN turn_replies r ON r.rowid = (
				SELECT rowid FROM turn_replies WHERE session_key = k.sk ORDER BY at DESC LIMIT 1
			)`, keyArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sk, atStr, preview string
			if err := rows.Scan(&sk, &atStr, &preview); err != nil {
				rows.Close()
				return err
			}
			if atStr != "" {
				hasReplyRows[sk] = true
				bump(sk, parseTS(atStr), preview, "reply")
			}
		}
		rows.Close()

		rows, err = s.db.QueryContext(ctx, keysCTE+`SELECT m.session_key, m.at, substr(ltrim(m.text, char(9, 10, 13, 32)), 1, 512)
			FROM keys k
			JOIN turn_messages m ON m.rowid = (
				SELECT rowid FROM turn_messages WHERE session_key = k.sk AND phase = 'final' ORDER BY at DESC, seq DESC LIMIT 1
			)`, keyArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sk, atStr, preview string
			if err := rows.Scan(&sk, &atStr, &preview); err != nil {
				rows.Close()
				return err
			}
			if atStr != "" {
				hasReplyRows[sk] = true
				bump(sk, parseTS(atStr), preview, "reply")
			}
		}
		rows.Close()

		noteArgs := append(append([]any{}, keyArgs...), KindNote, WebReplyQuestion)
		rows, err = s.db.QueryContext(ctx, keysCTE+`SELECT d.session_key, d.created_at, substr(ltrim(d.answer, char(9, 10, 13, 32)), 1, 512)
			FROM keys k
			JOIN decisions d ON d.rowid = (
				SELECT rowid FROM decisions
				WHERE session_key = k.sk AND kind = ? AND question = ? AND withdrawn_at = ''
				ORDER BY created_at DESC LIMIT 1
			)`, noteArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sk, createdAt, preview string
			if err := rows.Scan(&sk, &createdAt, &preview); err != nil {
				rows.Close()
				return err
			}
			if createdAt != "" {
				bump(sk, parseTS(createdAt), preview, "user")
			}
		}
		rows.Close()

		// 2b. 未读正式答复统计：先只查每个会话严格晚于各自 read_cursor/baseline 的增量行（不读历史正文），
		// 仅当存在未配对的 unread turn_replies 且落在 cursor+120s 内时，才回查该会话 [cursor-120s, cursor] 的已读 turn_messages 去重。
		type replyRec struct {
			turnID  string
			at      time.Time
			norm    string
			matched bool
		}
		stopReplies := make(map[string][]replyRec)
		stopByNorm := make(map[string]map[string][]int)

		rows, err = s.db.QueryContext(ctx, cutsCTE+`SELECT r.session_key, r.turn_id, r.at, r.text
			FROM turn_replies r JOIN cuts c ON r.session_key = c.sk
			WHERE r.at > c.cut_at
			ORDER BY r.session_key, r.at ASC`, cutArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sk, turnID, atStr, text string
			if err := rows.Scan(&sk, &turnID, &atStr, &text); err != nil {
				rows.Close()
				return err
			}
			norm := normalizeReplyText(text)
			idx := len(stopReplies[sk])
			stopReplies[sk] = append(stopReplies[sk], replyRec{turnID: turnID, at: parseTS(atStr), norm: norm})
			m := stopByNorm[sk]
			if m == nil {
				m = map[string][]int{}
				stopByNorm[sk] = m
			}
			m[norm] = append(m[norm], idx)
		}
		rows.Close()

		pairStopReply := func(sk, turnID, text string, t time.Time) {
			buckets := stopByNorm[sk]
			if len(buckets) == 0 {
				return
			}
			norm := normalizeReplyText(text)
			idxs := buckets[norm]
			if len(idxs) == 0 {
				return
			}
			srList := stopReplies[sk]
			bestIdx := -1
			var bestDiff time.Duration
			for _, i := range idxs {
				if srList[i].matched {
					continue
				}
				if turnID != "" && srList[i].turnID != "" && turnID != srList[i].turnID {
					continue
				}
				diff := t.Sub(srList[i].at)
				if diff < 0 {
					diff = -diff
				}
				if diff <= 120*time.Second && (bestIdx < 0 || diff < bestDiff) {
					bestIdx = i
					bestDiff = diff
				}
			}
			if bestIdx >= 0 {
				srList[bestIdx].matched = true
			}
		}

		rows, err = s.db.QueryContext(ctx, cutsCTE+`SELECT m.session_key, m.turn_id, m.at, m.text
			FROM turn_messages m JOIN cuts c ON m.session_key = c.sk
			WHERE m.phase = 'final' AND m.at > c.cut_at
			ORDER BY m.session_key, m.at ASC, m.seq ASC`, cutArgs...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var sk, turnID, atStr, text string
			if err := rows.Scan(&sk, &turnID, &atStr, &text); err != nil {
				rows.Close()
				return err
			}
			t := parseTS(atStr)
			if len(stopByNorm[sk]) > 0 {
				pairStopReply(sk, turnID, text, t)
			}
			unreadReplies[sk]++
		}
		rows.Close()

		// 极少数边界：若某会话仍有未配对的 unread turn_reply 落在 (cut, cut+120s] 内，
		// 补查该会话 [cut-120s, cut] 区间内的已读 turn_messages，避免把刚读过的 live 消息因晚到的 Stop 重复计未读。
		var boundaryVals []string
		var boundaryArgs []any
		for sk, srList := range stopReplies {
			cut := cutByKey[sk]
			winEnd := cut.Add(120 * time.Second)
			needBoundary := false
			for _, sr := range srList {
				if !sr.matched && !sr.at.After(winEnd) {
					needBoundary = true
					break
				}
			}
			if needBoundary {
				boundaryVals = append(boundaryVals, "(?, ?, ?)")
				boundaryArgs = append(boundaryArgs, sk, ts(cut.Add(-120*time.Second)), ts(cut))
			}
		}
		if len(boundaryVals) > 0 {
			rows, err = s.db.QueryContext(ctx, `WITH b(sk, lo, hi) AS (VALUES `+strings.Join(boundaryVals, ",")+`)
				SELECT m.session_key, m.turn_id, m.at, m.text
				FROM turn_messages m JOIN b ON m.session_key = b.sk
				WHERE m.phase = 'final' AND m.at >= b.lo AND m.at <= b.hi
				ORDER BY m.session_key, m.at ASC, m.seq ASC`, boundaryArgs...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var sk, turnID, atStr, text string
				if err := rows.Scan(&sk, &turnID, &atStr, &text); err != nil {
					rows.Close()
					return err
				}
				pairStopReply(sk, turnID, text, parseTS(atStr))
			}
			rows.Close()
		}

		for sk, srList := range stopReplies {
			for _, sr := range srList {
				if !sr.matched {
					unreadReplies[sk]++
				}
			}
		}
	}

	// 2c. 待用户处理决策（status='pending' 数量天然极小，一次索引查询同时得预览与未读数）
	askArgs := append([]any{KindDecision, DecPending}, args...)
	rows, err = s.db.QueryContext(ctx, `SELECT session_key, created_at, substr(ltrim(question, char(9, 10, 13, 32)), 1, 512)
		FROM decisions
		WHERE kind = ? AND status = ? AND session_key IN `+ph+`
		ORDER BY created_at ASC`, askArgs...)
	if err != nil {
		return err
	}
	unreadAsks := make(map[string]int, len(list))
	for rows.Next() {
		var sk, createdAt, preview string
		if err := rows.Scan(&sk, &createdAt, &preview); err != nil {
			rows.Close()
			return err
		}
		if byKey[sk] == nil {
			continue
		}
		t := parseTS(createdAt)
		bump(sk, t, preview, "ask")
		if t.After(cutByKey[sk]) {
			unreadAsks[sk]++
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
		// 若无 turn_replies / turn_messages 记录（兼容早于两表的旧会话或纯 sessions.last_reply_at 写入），按 last_reply_at 补 1 条未读
		if !hasReplyRows[x.Key] && unreadReplies[x.Key] == 0 && x.LastPreviewKind == "reply" && x.LastInteractionAt != nil {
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

// CompactingSessionKeys 一次性返回当前处于压缩执行或确认恢复阶段的会话集合（S10 批量能力计算）。
func (s *Store) CompactingSessionKeys(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT session_key FROM compact_requests WHERE status IN ('running', 'confirmed')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var sk string
		if rows.Scan(&sk) == nil && sk != "" {
			out[sk] = true
		}
	}
	return out, rows.Err()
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

// ClaimDecisionOpts 描述设备原子领取待送网页消息的参数（按会话实例、设备归属、幂等令牌与可选版本竞争）。
type ClaimDecisionOpts struct {
	ID              string
	SessionKey      string
	DeviceID        string
	Instance        string
	ClaimToken      string
	ExpectedVersion int
	At              time.Time
}

// ClaimDecisionResult 是原子领取的结果。
type ClaimDecisionResult struct {
	Claimed bool
	Reason  string
	Message Decision
}

// MarkDecisionLegacySent 在向不支持 CapMessageClaim 的旧端下发 MsgDecisions 快照前原子标记。
// 标记成功后，即便设备随后断线，Hub 也不再允许编辑或撤回该条消息（避免旧端断线缓存继续注入已撤回正文）。
// 若消息在竞争中已被撤回或关闭，返回 ok=false，调用方不得再将其下发给旧端。
func (s *Store) MarkDecisionLegacySent(ctx context.Context, id string, at time.Time) (bool, Decision, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE decisions
		SET legacy_sent_at = CASE WHEN legacy_sent_at = '' THEN ? ELSE legacy_sent_at END
		WHERE id = ? AND status = ? AND withdrawn_at = ''`,
		ts(at.UTC()), id, DecAnswered)
	if err != nil {
		return false, Decision{}, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, Decision{}, nil
	}
	d, err := s.GetDecision(ctx, id)
	if err != nil {
		return false, Decision{}, err
	}
	if d.Status != DecAnswered || d.WithdrawnAt != nil {
		return false, Decision{}, nil
	}
	return true, d, nil
}

// ClaimDecision 原子领取一条待送消息：领取先赢后，后续并发编辑或撤回必被拒绝；若撤回先赢，则返回 false 且不得再投递（R-905 §5）。
func (s *Store) ClaimDecision(ctx context.Context, id, sessionKey string, at time.Time) (bool, Decision, error) {
	res, err := s.ClaimDecisionWithMeta(ctx, ClaimDecisionOpts{
		ID:         id,
		SessionKey: sessionKey,
		At:         at,
	})
	return res.Claimed, res.Message, err
}

// ClaimDecisionWithMeta 按消息 ID、会话实例、设备归属、幂等令牌与可选版本原子领取待送消息：
//   - 未领取且未撤回：原子置 claimed_at / claimed_device / claimed_instance / claim_token 并递增版本，返回最新正文、引用和附件；
//   - 已由同一设备持相同 claim_token 领取（请求成功但响应丢失、或领取后进程重启重连）：幂等返回已领取的最新记录，避免永久锁死；
//   - 已由 Hub 标记 dispatched（如托管 agy ACP 转发）但同设备经 ks wait 接手且尚无 claim_token：绑定本次 claim_token 后放行；
//   - 已撤回、已送达、跨会话或被其他令牌领取：返回 Claimed=false 及原因。
func (s *Store) ClaimDecisionWithMeta(ctx context.Context, opts ClaimDecisionOpts) (ClaimDecisionResult, error) {
	at := opts.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	var out ClaimDecisionResult
	err := s.tx(ctx, func(t *sql.Tx) error {
		var sessionKey, status, claimedAt, withdrawnAt, stage, claimedDev, claimedInst, claimTok string
		var version int
		err := t.QueryRowContext(ctx, `SELECT COALESCE(session_key, ''), status, version, claimed_at, withdrawn_at, delivery_stage, claimed_device, claimed_instance, claim_token
			FROM decisions WHERE id = ?`, opts.ID).
			Scan(&sessionKey, &status, &version, &claimedAt, &withdrawnAt, &stage, &claimedDev, &claimedInst, &claimTok)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if version <= 0 {
			version = 1
		}
		if sessionKey != opts.SessionKey {
			out.Reason = "session_mismatch"
			return nil
		}
		if status == DecClosed || withdrawnAt != "" {
			out.Reason = "withdrawn"
			return nil
		}
		if status == DecDelivered {
			out.Reason = "delivered"
			return nil
		}
		if status != DecAnswered {
			out.Reason = "not_answered"
			return nil
		}
		// 1. 首次原子领取
		if claimedAt == "" {
			if opts.ExpectedVersion > 0 && version != opts.ExpectedVersion {
				out.Reason = "version_mismatch"
				return nil
			}
			res, err := t.ExecContext(ctx, `UPDATE decisions
				SET claimed_at = ?, claimed_device = ?, claimed_instance = ?, claim_token = ?, delivery_stage = 'claimed', version = version + 1
				WHERE id = ? AND session_key = ? AND status = ? AND claimed_at = '' AND withdrawn_at = ''`,
				ts(at.UTC()), opts.DeviceID, opts.Instance, opts.ClaimToken, opts.ID, opts.SessionKey, DecAnswered)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				out.Claimed = true
			} else {
				out.Reason = "already_claimed"
			}
			return nil
		}
		// 2. 相同幂等令牌的响应丢失 / 重启恢复重领
		if opts.ClaimToken != "" && claimTok == opts.ClaimToken {
			if (claimedDev == "" || opts.DeviceID == "" || claimedDev == opts.DeviceID) &&
				(claimedInst == "" || opts.Instance == "" || claimedInst == opts.Instance) {
				out.Claimed = true
				return nil
			}
			out.Reason = "already_claimed"
			return nil
		}
		// 3. Hub 刚标记 dispatched 给同设备（例如托管 agy 实际处于 ks wait 待命），允许同设备接手并绑定 claim_token
		if stage == "dispatched" && claimTok == "" && (claimedDev == "" || opts.DeviceID == "" || claimedDev == opts.DeviceID) {
			res, err := t.ExecContext(ctx, `UPDATE decisions
				SET claimed_device = ?, claimed_instance = ?, claim_token = ?, delivery_stage = 'claimed'
				WHERE id = ? AND session_key = ? AND status = ? AND delivery_stage = 'dispatched' AND claim_token = '' AND withdrawn_at = ''`,
				opts.DeviceID, opts.Instance, opts.ClaimToken, opts.ID, opts.SessionKey, DecAnswered)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				out.Claimed = true
				return nil
			}
		}
		out.Reason = "already_claimed"
		return nil
	})
	if err != nil {
		return out, err
	}
	d, gerr := s.GetDecision(ctx, opts.ID)
	if gerr != nil {
		return out, gerr
	}
	out.Message = d
	return out, nil
}

// MarkDecisionDispatched 在消息直接转交宿主（如托管 agy ACP）前原子锁定，防止转交后被网页编辑或撤回（R-905 §5）。
func (s *Store) MarkDecisionDispatched(ctx context.Context, id, sessionKey string, at time.Time) (bool, error) {
	return s.MarkDecisionDispatchedForDevice(ctx, id, sessionKey, "", at)
}

// MarkDecisionDispatchedForDevice 同 MarkDecisionDispatched，同时记录目标设备归属，供同设备待命兜底接手时校验。
func (s *Store) MarkDecisionDispatchedForDevice(ctx context.Context, id, sessionKey, deviceID string, at time.Time) (bool, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE decisions
		SET claimed_at = ?, claimed_device = ?, delivery_stage = 'dispatched', version = version + 1
		WHERE id = ? AND session_key = ? AND status = ? AND claimed_at = '' AND withdrawn_at = ''`,
		ts(at.UTC()), deviceID, id, sessionKey, DecAnswered)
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
		  AND status = ? AND claimed_at = '' AND withdrawn_at = '' AND legacy_sent_at = '' AND version = ?`,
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
		  AND status = ? AND claimed_at = '' AND withdrawn_at = '' AND legacy_sent_at = '' AND version = ?`,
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

// ResolveMidReplyTarget 找到一条中途回答（EventMidReply）对应的已送达网页消息 ID（P1-10），
// 与 internal/hub/turns.go 的 attachMidReplies 口径保持一致：
// 仅匹配同一会话、未撤回且已送达（delivered_at <= at + slack）的网页消息；
// 若 prompt 非空则优先匹配正文一致且最近送达的那条，否则取最近送达的一条。
func (s *Store) ResolveMidReplyTarget(ctx context.Context, sessionKey, prompt string, at time.Time, slack time.Duration) (string, error) {
	if sessionKey == "" {
		return "", nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, answer, delivered_at FROM decisions
		WHERE session_key = ? AND kind = ? AND COALESCE(requirement_id, '') = '' AND question = ?
			AND withdrawn_at = '' AND delivered_at IS NOT NULL AND delivered_at <> ''
		ORDER BY seq DESC LIMIT 100`,
		sessionKey, KindNote, WebReplyQuestion)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	cutoff := at.Add(slack)
	wantPrompt := strings.TrimSpace(strings.ReplaceAll(prompt, "\r\n", "\n"))
	var bestID string
	var bestAt time.Time
	var matchID string
	var matchAt time.Time

	for rows.Next() {
		var id, ans, delivStr string
		if err := rows.Scan(&id, &ans, &delivStr); err != nil {
			return "", err
		}
		dt := parseTS(delivStr)
		if dt.IsZero() || dt.After(cutoff) {
			continue
		}
		if bestID == "" || dt.After(bestAt) {
			bestID, bestAt = id, dt
		}
		if wantPrompt != "" {
			normAns := strings.TrimSpace(strings.ReplaceAll(ans, "\r\n", "\n"))
			if normAns == wantPrompt && (matchID == "" || dt.After(matchAt)) {
				matchID, matchAt = id, dt
			}
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if matchID != "" {
		return matchID, nil
	}
	return bestID, nil
}
