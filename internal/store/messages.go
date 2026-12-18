package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// TurnMessage 是一条持久化的会话可见助手消息（公开进展或正式答复，R-909）。
type TurnMessage struct {
	ID          string    `json:"id"`
	SessionKey  string    `json:"session_key"`
	SourceID    string    `json:"source_id,omitempty"`
	TurnID      string    `json:"turn_id,omitempty"`
	Instance    string    `json:"instance,omitempty"`
	Phase       string    `json:"phase"`
	Seq         int       `json:"seq,omitempty"`
	At          time.Time `json:"at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Text        string    `json:"text"`
	Origin      string    `json:"origin,omitempty"`
	ContentHash string    `json:"content_hash,omitempty"`
}

// NormalizeMessagePhase 规整可见消息阶段，仅允许 commentary / final。
func NormalizeMessagePhase(phase string) string {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case protocol.MsgPhaseCommentary, "partial_answer":
		return protocol.MsgPhaseCommentary
	default:
		return protocol.MsgPhaseFinal
	}
}

// MessageContentHash 计算规整正文与阶段的内容摘要，用于缺少 source_id 或与历史 turn_replies 交叉去重。
func MessageContentHash(phase, text string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	sum := sha256.Sum256([]byte(NormalizeMessagePhase(phase) + "\x00" + norm))
	return hex.EncodeToString(sum[:16])
}

func normalizeReplyText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// UpsertTurnMessage 幂等写入或渐进更新一条实时可见消息（R-909）。
//   - 有 source_id 时按 (session_key, source_id) 去重或渐进更新同条；
//   - 若早前因 Stop 被拦以 stop_blocked 落盘且无 source_id，同会话近时段内容一致时原地挂接 source_id，不重复生成第二条；
//   - 返回最终落盘的记录与是否发生了新增/内容变更。
func (s *Store) UpsertTurnMessage(ctx context.Context, m TurnMessage) (TurnMessage, bool, error) {
	m.Text = strings.TrimSpace(m.Text)
	if m.SessionKey == "" || m.Text == "" {
		return TurnMessage{}, false, nil
	}
	m.Phase = NormalizeMessagePhase(m.Phase)
	if m.Origin == "" {
		m.Origin = protocol.MsgOriginLive
	}
	if m.At.IsZero() {
		m.At = time.Now().UTC()
	} else {
		m.At = m.At.UTC()
	}
	if m.UpdatedAt.IsZero() {
		m.UpdatedAt = m.At
	} else {
		m.UpdatedAt = m.UpdatedAt.UTC()
	}
	if m.ID == "" {
		m.ID = protocol.NewID()
	}
	if m.ContentHash == "" {
		m.ContentHash = MessageContentHash(m.Phase, m.Text)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TurnMessage{}, false, err
	}
	defer tx.Rollback()

	// 1. 若带 source_id，优先按 (session_key, source_id) 查找已有条目
	if m.SourceID != "" {
		var existing TurnMessage
		var atStr, updStr string
		err := tx.QueryRowContext(ctx, `SELECT id, session_key, source_id, turn_id, instance, phase, seq, at, updated_at, text, origin, content_hash
			FROM turn_messages WHERE session_key = ? AND source_id = ?`, m.SessionKey, m.SourceID).
			Scan(&existing.ID, &existing.SessionKey, &existing.SourceID, &existing.TurnID, &existing.Instance, &existing.Phase, &existing.Seq, &atStr, &updStr, &existing.Text, &existing.Origin, &existing.ContentHash)
		if err == nil {
			existing.At = parseTS(atStr)
			existing.UpdatedAt = parseTS(updStr)
			// 回补绝不覆盖现有正文
			if m.Origin == protocol.MsgOriginBackfill {
				return existing, false, tx.Commit()
			}
			// 渐进更新或阶段升级（commentary -> final）
			nextPhase := existing.Phase
			if existing.Phase != protocol.MsgPhaseFinal && m.Phase == protocol.MsgPhaseFinal {
				nextPhase = protocol.MsgPhaseFinal
			}
			nextTurnID := existing.TurnID
			if nextTurnID == "" && m.TurnID != "" {
				nextTurnID = m.TurnID
			}
			nextInst := existing.Instance
			if nextInst == "" && m.Instance != "" {
				nextInst = m.Instance
			}
			nextSeq := existing.Seq
			if nextSeq == 0 && m.Seq > 0 {
				nextSeq = m.Seq
			}
			// 只在文本有实质增长/变化或阶段升级时更新，防止旧乱序片段覆盖更完整正文
			nextText := existing.Text
			textChanged := false
			if m.Text != existing.Text && (len(m.Text) >= len(existing.Text) || strings.HasPrefix(m.Text, existing.Text)) {
				nextText = m.Text
				textChanged = true
			}
			if !textChanged && nextPhase == existing.Phase && nextTurnID == existing.TurnID && nextInst == existing.Instance && nextSeq == existing.Seq {
				return existing, false, tx.Commit()
			}
			nextHash := MessageContentHash(nextPhase, nextText)
			upd := m.UpdatedAt
			if upd.Before(existing.UpdatedAt) {
				upd = existing.UpdatedAt
			}
			_, err = tx.ExecContext(ctx, `UPDATE turn_messages SET turn_id = ?, instance = ?, phase = ?, seq = ?, updated_at = ?, text = ?, content_hash = ? WHERE id = ?`,
				nextTurnID, nextInst, nextPhase, nextSeq, ts(upd), nextText, nextHash, existing.ID)
			if err != nil {
				return TurnMessage{}, false, err
			}
			existing.TurnID, existing.Instance, existing.Phase, existing.Seq, existing.UpdatedAt, existing.Text, existing.ContentHash =
				nextTurnID, nextInst, nextPhase, nextSeq, upd, nextText, nextHash
			return existing, textChanged || nextPhase != existing.Phase, tx.Commit()
		} else if !errors.Is(err, sql.ErrNoRows) {
			return TurnMessage{}, false, err
		}
	}

	// 2. 近时段内容去重：避免 stop_blocked（无 source_id）与 transcript live（有 source_id）或重复 stop_blocked 落成两条
	winFrom := ts(m.At.Add(-60 * time.Second))
	winTo := ts(m.At.Add(60 * time.Second))
	var match TurnMessage
	var atStr, updStr string
	err = tx.QueryRowContext(ctx, `SELECT id, session_key, source_id, turn_id, instance, phase, seq, at, updated_at, text, origin, content_hash
		FROM turn_messages
		WHERE session_key = ? AND content_hash = ? AND at >= ? AND at <= ?
		ORDER BY at ASC LIMIT 1`, m.SessionKey, m.ContentHash, winFrom, winTo).
		Scan(&match.ID, &match.SessionKey, &match.SourceID, &match.TurnID, &match.Instance, &match.Phase, &match.Seq, &atStr, &updStr, &match.Text, &match.Origin, &match.ContentHash)
	if err == nil {
		match.At = parseTS(atStr)
		match.UpdatedAt = parseTS(updStr)
		// 若已有行缺 source_id（例如先由 stop_blocked 写入），且新到的 live 带有真实 source_id，就地补全元信息不新增行
		if match.SourceID == "" && m.SourceID != "" && m.Origin != protocol.MsgOriginBackfill {
			nextAt := match.At
			if !m.At.IsZero() && m.At.Before(nextAt) {
				nextAt = m.At
			}
			nextTurnID := match.TurnID
			if nextTurnID == "" {
				nextTurnID = m.TurnID
			}
			nextInst := match.Instance
			if nextInst == "" {
				nextInst = m.Instance
			}
			nextSeq := match.Seq
			if nextSeq == 0 {
				nextSeq = m.Seq
			}
			_, err = tx.ExecContext(ctx, `UPDATE turn_messages SET source_id = ?, turn_id = ?, instance = ?, seq = ?, at = ? WHERE id = ?`,
				m.SourceID, nextTurnID, nextInst, nextSeq, ts(nextAt), match.ID)
			if err != nil {
				return TurnMessage{}, false, err
			}
			match.SourceID, match.TurnID, match.Instance, match.Seq, match.At = m.SourceID, nextTurnID, nextInst, nextSeq, nextAt
		}
		return match, false, tx.Commit()
	} else if !errors.Is(err, sql.ErrNoRows) {
		return TurnMessage{}, false, err
	}

	// 3. 插入新行
	_, err = tx.ExecContext(ctx, `INSERT INTO turn_messages(id, session_key, source_id, turn_id, instance, phase, seq, at, updated_at, text, origin, content_hash)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.SessionKey, m.SourceID, m.TurnID, m.Instance, m.Phase, m.Seq, ts(m.At), ts(m.UpdatedAt), m.Text, m.Origin, m.ContentHash)
	if err != nil {
		return TurnMessage{}, false, err
	}
	return m, true, tx.Commit()
}

// TurnMessages 返回会话在 [from, to) 内的可见助手消息（时间正序、同时间按 seq/id 稳定排序）。
func (s *Store) TurnMessages(ctx context.Context, key string, from, to time.Time) ([]TurnMessage, error) {
	q, args := `SELECT id, session_key, source_id, turn_id, instance, phase, seq, at, updated_at, text, origin, content_hash FROM turn_messages WHERE session_key = ?`, []any{key}
	q, args = timeRange(q, args, "at", from, to)
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY at ASC, seq ASC, id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TurnMessage{}
	for rows.Next() {
		var m TurnMessage
		var atStr, updStr string
		if err := rows.Scan(&m.ID, &m.SessionKey, &m.SourceID, &m.TurnID, &m.Instance, &m.Phase, &m.Seq, &atStr, &updStr, &m.Text, &m.Origin, &m.ContentHash); err != nil {
			return nil, err
		}
		m.At = parseTS(atStr)
		m.UpdatedAt = parseTS(updStr)
		out = append(out, m)
	}
	return out, rows.Err()
}

// BackfillTurnMessages 执行历史缺失检测、安全预演（dryRun=true）与幂等回补（dryRun=false，R-909）。
//   - 严格限定指定 session_key，会话不存在返回 ErrNotFound；
//   - 绝不覆盖已有 turn_messages 或 turn_replies 正文；
//   - 第二次执行零新增（InsertedCount = 0）。
func (s *Store) BackfillTurnMessages(ctx context.Context, key string, candidates []protocol.BackfillMessage, dryRun bool) (protocol.BackfillResult, error) {
	res := protocol.BackfillResult{
		SessionKey:   key,
		DryRun:       dryRun,
		ScannedTotal: len(candidates),
		Items:        make([]protocol.BackfillItemResult, 0, len(candidates)),
	}
	if _, err := s.GetSession(ctx, key); err != nil {
		return res, err
	}

	// 读取该会话现有 turn_messages 与 turn_replies 用于精确存在性比对
	existingMsgs, err := s.TurnMessages(ctx, key, time.Time{}, time.Time{})
	if err != nil {
		return res, err
	}
	bySourceID := make(map[string]bool, len(existingMsgs))
	type existingHashEntry struct {
		hash string
		at   time.Time
	}
	msgHashes := make([]existingHashEntry, 0, len(existingMsgs))
	for _, em := range existingMsgs {
		if em.SourceID != "" {
			bySourceID[em.SourceID] = true
		}
		h := em.ContentHash
		if h == "" {
			h = MessageContentHash(em.Phase, em.Text)
		}
		msgHashes = append(msgHashes, existingHashEntry{hash: h, at: em.At})
	}

	type existingReply struct {
		at   time.Time
		norm string
	}
	var existingReplies []existingReply
	rows, err := s.db.QueryContext(ctx, `SELECT at, text FROM turn_replies WHERE session_key = ? ORDER BY at ASC`, key)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var atStr, txt string
		if err := rows.Scan(&atStr, &txt); err != nil {
			rows.Close()
			return res, err
		}
		existingReplies = append(existingReplies, existingReply{at: parseTS(atStr), norm: normalizeReplyText(txt)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	const matchWindow = 120 * time.Second
	hasExistingMsg := func(sourceID, hash string, at time.Time) bool {
		if sourceID != "" && bySourceID[sourceID] {
			return true
		}
		for _, eh := range msgHashes {
			if eh.hash != hash {
				continue
			}
			diff := at.Sub(eh.at)
			if diff < 0 {
				diff = -diff
			}
			if diff <= matchWindow {
				return true
			}
		}
		return false
	}
	hasExistingReply := func(phase, text string, at time.Time) bool {
		if phase != protocol.MsgPhaseFinal {
			return false
		}
		norm := normalizeReplyText(text)
		if norm == "" {
			return false
		}
		for _, er := range existingReplies {
			if er.norm != norm {
				continue
			}
			diff := at.Sub(er.at)
			if diff < 0 {
				diff = -diff
			}
			if diff <= matchWindow {
				return true
			}
		}
		return false
	}

	// 同批候选内部也按 source_id 与 (hash, at) 去重，防止输入重复
	batchSourceSeen := map[string]bool{}
	var toInsert []TurnMessage
	var itemIndices []int
	for _, c := range candidates {
		txt := strings.TrimSpace(c.Text)
		if txt == "" {
			continue
		}
		phase := NormalizeMessagePhase(c.Phase)
		at := c.At.UTC()
		if at.IsZero() {
			at = time.Now().UTC()
		}
		hash := c.ContentHash
		if hash == "" {
			hash = MessageContentHash(phase, txt)
		}
		shortHash := hash
		if len(shortHash) > 12 {
			shortHash = shortHash[:12]
		}
		item := protocol.BackfillItemResult{
			SourceID:    c.SourceID,
			TurnID:      c.TurnID,
			Phase:       phase,
			Seq:         c.Seq,
			At:          at,
			TextRunes:   utf8.RuneCountInString(txt),
			ContentHash: shortHash,
		}
		switch {
		case c.SourceID != "" && batchSourceSeen[c.SourceID]:
			item.Status = "exists_message"
			res.SkippedExisting++
		case hasExistingMsg(c.SourceID, hash, at):
			item.Status = "exists_message"
			res.SkippedExisting++
		case hasExistingReply(phase, txt, at):
			item.Status = "exists_reply"
			res.SkippedExisting++
		default:
			item.Status = "missing"
			res.MissingCount++
			if c.SourceID != "" {
				batchSourceSeen[c.SourceID] = true
			}
			msgHashes = append(msgHashes, existingHashEntry{hash: hash, at: at})
			toInsert = append(toInsert, TurnMessage{
				ID:          protocol.NewID(),
				SessionKey:  key,
				SourceID:    c.SourceID,
				TurnID:      c.TurnID,
				Instance:    c.Instance,
				Phase:       phase,
				Seq:         c.Seq,
				At:          at,
				UpdatedAt:   at,
				Text:        txt,
				Origin:      protocol.MsgOriginBackfill,
				ContentHash: hash,
			})
			itemIndices = append(itemIndices, len(res.Items))
		}
		res.Items = append(res.Items, item)
	}

	if dryRun || len(toInsert) == 0 {
		return res, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `INSERT INTO turn_messages(id, session_key, source_id, turn_id, instance, phase, seq, at, updated_at, text, origin, content_hash)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`)
	if err != nil {
		return res, err
	}
	defer stmt.Close()

	var newestFinal *TurnMessage
	for i, m := range toInsert {
		r, err := stmt.ExecContext(ctx, m.ID, m.SessionKey, m.SourceID, m.TurnID, m.Instance, m.Phase, m.Seq, ts(m.At), ts(m.UpdatedAt), m.Text, m.Origin, m.ContentHash)
		if err != nil {
			return res, err
		}
		n, _ := r.RowsAffected()
		if n > 0 {
			res.InsertedCount++
			res.Items[itemIndices[i]].Status = "inserted"
			if m.Phase == protocol.MsgPhaseFinal && (newestFinal == nil || m.At.After(newestFinal.At)) {
				cp := m
				newestFinal = &cp
			}
		} else {
			res.Items[itemIndices[i]].Status = "exists_message"
			res.MissingCount--
			res.SkippedExisting++
		}
	}

	if newestFinal != nil {
		// 仅当回补到的正式答复严格晚于现有 sessions.last_reply_at 时补齐摘要，绝不覆盖更新的现有正文
		var curAt string
		_ = tx.QueryRowContext(ctx, `SELECT last_reply_at FROM sessions WHERE key = ?`, key).Scan(&curAt)
		if curAt == "" || newestFinal.At.After(parseTS(curAt)) {
			if _, err := tx.ExecContext(ctx, `UPDATE sessions SET last_reply = ?, last_reply_at = ? WHERE key = ?`,
				newestFinal.Text, ts(newestFinal.At), key); err != nil {
				return res, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}
