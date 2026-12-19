package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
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
//   - 有 source_id 时按 (session_key, source_id) 去重或渐进更新同条，不同真实 source_id 的同文独立消息绝不互相吞并；
//   - 若早前因 Stop 被拦以 stop_blocked 落盘且无 source_id，仅在与同轮无来源记录确认归属同一条时原地挂接 source_id；
//   - 返回最终落盘的记录与是否发生了新增/正文变化/阶段升级（commentary -> final）。
func (s *Store) UpsertTurnMessage(ctx context.Context, m TurnMessage) (TurnMessage, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TurnMessage{}, false, err
	}
	defer tx.Rollback()
	saved, changed, err := upsertTurnMessageTx(ctx, tx, m)
	if err != nil {
		return TurnMessage{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return TurnMessage{}, false, err
	}
	return saved, changed, nil
}

// IngestLiveMessageEvent 在同一事务内原子落盘实时可见消息事件（events）、正文（turn_messages）与最后回复摘要（sessions.last_reply）。
//   - 正文写入失败时整体回滚，不会留下“有事件无正文”的残缺记录；
//   - 若历史库中已存在仅有 events 无 turn_messages 的残缺记录，重传相同事件 ID 时仍会幂等补齐 turn_messages 与摘要；
//   - 绝不改动会话的运行、待命或审批状态。
func (s *Store) IngestLiveMessageEvent(ctx context.Context, deviceID string, ev protocol.Event, msg *TurnMessage) (eventInserted bool, saved TurnMessage, msgChanged bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, TurnMessage{}, false, err
	}
	defer tx.Rollback()

	payload, _ := json.Marshal(ev)
	res, err := tx.ExecContext(ctx, `INSERT INTO events(id, device_id, session_key, name, time, payload) VALUES(?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		ev.ID, deviceID, protocol.SessionKey(ev.Tool, ev.SessionID), ev.Name, ts(ev.Time), string(payload))
	if err != nil {
		return false, TurnMessage{}, false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		eventInserted = true
	}

	if msg != nil && strings.TrimSpace(msg.Text) != "" {
		saved, msgChanged, err = upsertTurnMessageTx(ctx, tx, *msg)
		if err != nil {
			return false, TurnMessage{}, false, err
		}
		if saved.Phase == protocol.MsgPhaseFinal {
			var curAt string
			qerr := tx.QueryRowContext(ctx, `SELECT last_reply_at FROM sessions WHERE key = ?`, saved.SessionKey).Scan(&curAt)
			if qerr == nil {
				if curAt == "" || !parseTS(curAt).After(saved.At) {
					if _, err := tx.ExecContext(ctx, `UPDATE sessions SET last_reply = ?, last_reply_at = ?, reply_ask = ? WHERE key = ?`,
						saved.Text, ts(saved.At), AskTail(saved.Text), saved.SessionKey); err != nil {
						return false, TurnMessage{}, false, err
					}
				}
			} else if !errors.Is(qerr, sql.ErrNoRows) {
				return false, TurnMessage{}, false, qerr
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return false, TurnMessage{}, false, err
	}
	return eventInserted, saved, msgChanged, nil
}

// HasTurnReply 检查指定 Stop 事件是否已有对应 turn_replies 记录（供 Stop 事件重试补录使用）。
func (s *Store) HasTurnReply(ctx context.Context, eventID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM turn_replies WHERE event_id = ?`, eventID).Scan(&n)
	return n > 0, err
}

func mergeExistingTurnMessageTx(ctx context.Context, tx *sql.Tx, existing, m TurnMessage) (TurnMessage, bool, error) {
	// 回补绝不覆盖现有正文
	if m.Origin == protocol.MsgOriginBackfill {
		return existing, false, nil
	}
	prevPhase := existing.Phase
	nextPhase := existing.Phase
	if existing.Phase != protocol.MsgPhaseFinal && m.Phase == protocol.MsgPhaseFinal {
		nextPhase = protocol.MsgPhaseFinal
	}
	nextSourceID := existing.SourceID
	if nextSourceID == "" && m.SourceID != "" {
		nextSourceID = m.SourceID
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
	phaseUpgraded := nextPhase != prevPhase
	if !textChanged && !phaseUpgraded && nextSourceID == existing.SourceID && nextTurnID == existing.TurnID && nextInst == existing.Instance && nextSeq == existing.Seq {
		return existing, false, nil
	}
	nextHash := MessageContentHash(nextPhase, nextText)
	upd := m.UpdatedAt
	if upd.Before(existing.UpdatedAt) {
		upd = existing.UpdatedAt
	}
	_, err := tx.ExecContext(ctx, `UPDATE turn_messages SET source_id = ?, turn_id = ?, instance = ?, phase = ?, seq = ?, updated_at = ?, text = ?, content_hash = ? WHERE id = ?`,
		nextSourceID, nextTurnID, nextInst, nextPhase, nextSeq, ts(upd), nextText, nextHash, existing.ID)
	if err != nil {
		return TurnMessage{}, false, err
	}
	existing.SourceID, existing.TurnID, existing.Instance, existing.Phase, existing.Seq, existing.UpdatedAt, existing.Text, existing.ContentHash =
		nextSourceID, nextTurnID, nextInst, nextPhase, nextSeq, upd, nextText, nextHash
	return existing, textChanged || phaseUpgraded, nil
}

func scanTurnMessageRow(row interface{ Scan(...any) error }) (TurnMessage, error) {
	var m TurnMessage
	var atStr, updStr string
	err := row.Scan(&m.ID, &m.SessionKey, &m.SourceID, &m.TurnID, &m.Instance, &m.Phase, &m.Seq, &atStr, &updStr, &m.Text, &m.Origin, &m.ContentHash)
	if err != nil {
		return TurnMessage{}, err
	}
	m.At = parseTS(atStr)
	m.UpdatedAt = parseTS(updStr)
	return m, nil
}

func upsertTurnMessageTx(ctx context.Context, tx *sql.Tx, m TurnMessage) (TurnMessage, bool, error) {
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

	const selectCols = `SELECT id, session_key, source_id, turn_id, instance, phase, seq, at, updated_at, text, origin, content_hash FROM turn_messages`

	// 1. 若按主键 ID 已落盘（例如无 source_id 的 stop_blocked 重传），直接原地幂等处理
	if existing, err := scanTurnMessageRow(tx.QueryRowContext(ctx, selectCols+` WHERE id = ?`, m.ID)); err == nil {
		return mergeExistingTurnMessageTx(ctx, tx, existing, m)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return TurnMessage{}, false, err
	}

	// 2. 若带真实 source_id，优先按 (session_key, source_id) 查找已有条目
	if m.SourceID != "" {
		if existing, err := scanTurnMessageRow(tx.QueryRowContext(ctx, selectCols+` WHERE session_key = ? AND source_id = ?`, m.SessionKey, m.SourceID)); err == nil {
			return mergeExistingTurnMessageTx(ctx, tx, existing, m)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return TurnMessage{}, false, err
		}
	}

	// 3. 跨通道多路对账（仅针对无 source_id 的 stop_blocked 与带 source_id 的 live 之间的配对，绝不合并不同真实 source_id 的独立回复）：
	//    同时用最近一次主线程 UserPromptSubmit 边界截断窗口，防止上一轮的同文回复与新一轮的 stop_blocked 误合并。
	winStart := m.At.Add(-60 * time.Second)
	var latestPromptStr string
	if err := tx.QueryRowContext(ctx, `SELECT time FROM events
		WHERE session_key = ? AND name = 'UserPromptSubmit' AND COALESCE(json_extract(payload, '$.agent_id'), '') = '' AND time <= ?
		ORDER BY time DESC LIMIT 1`, m.SessionKey, ts(m.At.Add(3*time.Second))).Scan(&latestPromptStr); err == nil && latestPromptStr != "" {
		if pt := parseTS(latestPromptStr); !pt.IsZero() {
			if bound := pt.Add(-3 * time.Second); bound.After(winStart) {
				winStart = bound
			}
		}
	}
	winFrom := ts(winStart)
	winTo := ts(m.At.Add(60 * time.Second))

	if m.SourceID != "" {
		// 新到记录带真实 source_id：只尝试认领早前落盘但缺 source_id 的 stop_blocked 行，绝不吞并其他不同 source_id 的真实消息
		rows, err := tx.QueryContext(ctx, selectCols+`
			WHERE session_key = ? AND source_id = '' AND content_hash = ? AND at >= ? AND at <= ?
			ORDER BY at DESC`, m.SessionKey, m.ContentHash, winFrom, winTo)
		if err != nil {
			return TurnMessage{}, false, err
		}
		var match *TurnMessage
		for rows.Next() {
			cand, serr := scanTurnMessageRow(rows)
			if serr != nil {
				rows.Close()
				return TurnMessage{}, false, serr
			}
			if m.TurnID != "" && cand.TurnID != "" && m.TurnID != cand.TurnID {
				continue
			}
			cp := cand
			match = &cp
			break
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return TurnMessage{}, false, rerr
		}
		rows.Close()
		if match != nil {
			if m.Origin != protocol.MsgOriginBackfill {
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
				if _, err := tx.ExecContext(ctx, `UPDATE turn_messages SET source_id = ?, turn_id = ?, instance = ?, seq = ?, at = ? WHERE id = ?`,
					m.SourceID, nextTurnID, nextInst, nextSeq, ts(nextAt), match.ID); err != nil {
					return TurnMessage{}, false, err
				}
				match.SourceID, match.TurnID, match.Instance, match.Seq, match.At = m.SourceID, nextTurnID, nextInst, nextSeq, nextAt
			}
			return *match, false, nil
		}
	} else {
		// 新到记录无 source_id（例如 stop_blocked）：仅在同轮（最近 UserPromptSubmit 之后且 turn_id 兼容）存在同文记录时去重
		rows, err := tx.QueryContext(ctx, selectCols+`
			WHERE session_key = ? AND content_hash = ? AND at >= ? AND at <= ?
			ORDER BY at DESC`, m.SessionKey, m.ContentHash, winFrom, winTo)
		if err != nil {
			return TurnMessage{}, false, err
		}
		var match *TurnMessage
		for rows.Next() {
			cand, serr := scanTurnMessageRow(rows)
			if serr != nil {
				rows.Close()
				return TurnMessage{}, false, serr
			}
			if m.TurnID != "" && cand.TurnID != "" && m.TurnID != cand.TurnID {
				continue
			}
			cp := cand
			match = &cp
			break
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return TurnMessage{}, false, rerr
		}
		rows.Close()
		if match != nil {
			return *match, false, nil
		}
	}

	// 4. 插入新行
	_, err := tx.ExecContext(ctx, `INSERT INTO turn_messages(id, session_key, source_id, turn_id, instance, phase, seq, at, updated_at, text, origin, content_hash)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.SessionKey, m.SourceID, m.TurnID, m.Instance, m.Phase, m.Seq, ts(m.At), ts(m.UpdatedAt), m.Text, m.Origin, m.ContentHash)
	if err != nil {
		return TurnMessage{}, false, err
	}
	return m, true, nil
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
	type existingMsgEntry struct {
		sourceID string
		turnID   string
		hash     string
		at       time.Time
		used     bool
	}
	msgEntries := make([]existingMsgEntry, 0, len(existingMsgs))
	for _, em := range existingMsgs {
		if em.SourceID != "" {
			bySourceID[em.SourceID] = true
		}
		h := em.ContentHash
		if h == "" {
			h = MessageContentHash(em.Phase, em.Text)
		}
		msgEntries = append(msgEntries, existingMsgEntry{sourceID: em.SourceID, turnID: em.TurnID, hash: h, at: em.At})
	}

	type existingReply struct {
		turnID string
		at     time.Time
		norm   string
		used   bool
	}
	var existingReplies []existingReply
	rows, err := s.db.QueryContext(ctx, `SELECT turn_id, at, text FROM turn_replies WHERE session_key = ? ORDER BY at ASC`, key)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var turnID, atStr, txt string
		if err := rows.Scan(&turnID, &atStr, &txt); err != nil {
			rows.Close()
			return res, err
		}
		existingReplies = append(existingReplies, existingReply{turnID: turnID, at: parseTS(atStr), norm: normalizeReplyText(txt)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	const matchWindow = 120 * time.Second
	// 先把已落盘的 turn_messages(final) 与 turn_replies 做 1-对-1 预配对，避免老轮次的 Stop 回复去吞掉后续轮次的同文缺失消息
	for _, em := range existingMsgs {
		if em.Phase != protocol.MsgPhaseFinal {
			continue
		}
		norm := normalizeReplyText(em.Text)
		bestIdx := -1
		var bestDiff time.Duration
		for i := range existingReplies {
			if existingReplies[i].used || existingReplies[i].norm != norm {
				continue
			}
			if em.TurnID != "" && existingReplies[i].turnID != "" && em.TurnID != existingReplies[i].turnID {
				continue
			}
			diff := em.At.Sub(existingReplies[i].at)
			if diff < 0 {
				diff = -diff
			}
			if diff <= matchWindow && (bestIdx < 0 || diff < bestDiff) {
				bestIdx = i
				bestDiff = diff
			}
		}
		if bestIdx >= 0 {
			existingReplies[bestIdx].used = true
		}
	}

	hasExistingMsg := func(sourceID, turnID, hash string, at time.Time) bool {
		if sourceID != "" && bySourceID[sourceID] {
			return true
		}
		// 仅允许匹配无 source_id 的历史残缺行（如 stop_blocked）；不同真实 source_id 的独立消息绝不互相吞并
		bestIdx := -1
		var bestDiff time.Duration
		for i := range msgEntries {
			eh := &msgEntries[i]
			if eh.used || eh.hash != hash {
				continue
			}
			if sourceID != "" && eh.sourceID != "" {
				continue
			}
			if turnID != "" && eh.turnID != "" && turnID != eh.turnID {
				continue
			}
			diff := at.Sub(eh.at)
			if diff < 0 {
				diff = -diff
			}
			if diff <= matchWindow && (bestIdx < 0 || diff < bestDiff) {
				bestIdx = i
				bestDiff = diff
			}
		}
		if bestIdx >= 0 {
			msgEntries[bestIdx].used = true
			return true
		}
		return false
	}
	hasExistingReply := func(phase, turnID, text string, at time.Time) bool {
		if phase != protocol.MsgPhaseFinal {
			return false
		}
		norm := normalizeReplyText(text)
		if norm == "" {
			return false
		}
		bestIdx := -1
		var bestDiff time.Duration
		for i := range existingReplies {
			er := &existingReplies[i]
			if er.used || er.norm != norm {
				continue
			}
			if turnID != "" && er.turnID != "" && turnID != er.turnID {
				continue
			}
			diff := at.Sub(er.at)
			if diff < 0 {
				diff = -diff
			}
			if diff <= matchWindow && (bestIdx < 0 || diff < bestDiff) {
				bestIdx = i
				bestDiff = diff
			}
		}
		if bestIdx >= 0 {
			existingReplies[bestIdx].used = true
			return true
		}
		return false
	}

	// 同批候选内部按 source_id 去重；不同真实 source_id 的同文候选全部保留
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
		case hasExistingMsg(c.SourceID, c.TurnID, hash, at):
			item.Status = "exists_message"
			res.SkippedExisting++
		case hasExistingReply(phase, c.TurnID, txt, at):
			item.Status = "exists_reply"
			res.SkippedExisting++
		default:
			item.Status = "missing"
			res.MissingCount++
			if c.SourceID != "" {
				batchSourceSeen[c.SourceID] = true
			} else {
				msgEntries = append(msgEntries, existingMsgEntry{turnID: c.TurnID, hash: hash, at: at})
			}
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
