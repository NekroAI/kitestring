package store

import (
	"context"
	"encoding/json"
	"time"
)

// StuckStalled 是会话卡住记录的第三种（R-679）：会话是进行中需求的处理会话，却连续 30 秒无进展。
// 和 R-665 的 idle / context 共用 stuck_kind / stuck_at（stuck_at 记无进展的起点），由需求无进展巡查写与清。
const StuckStalled = "stalled"

// 需求无进展时会话所处的情况（R-679），供提醒和网页写「停在哪」。
const (
	StallReply   = "reply"   // 一轮结束，未待命（待回复 / 空闲）
	StallParked  = "parked"  // 待命，但没有后台命令或子任务在运行
	StallEnded   = "ended"   // 已结束
	StallLost    = "lost"    // 失联
	StallOffline = "offline" // 已下线 / 停下中 / 已交接
)

// ReqStall 是进行中需求「无进展」的记录（R-679）：处理会话和它的子任务都无进展、也没有在运行的命令（待命不算），
// 持续 30 秒即记下；之后每 10 分钟仍无进展再提醒一次。会话恢复后记下 RecoveredAt，网页短时显示「已恢复」。
type ReqStall struct {
	Session     string     `json:"session" doc:"无进展的处理会话键"`
	Name        string     `json:"name" doc:"会话名快照"`
	Role        string     `json:"role,omitempty" doc:"会话身份快照"`
	ProjectID   string     `json:"project_id,omitempty" doc:"会话所在项目（跨项目时与需求所在项目不同）"`
	ProjectName string     `json:"project_name,omitempty" doc:"会话所在项目名快照"`
	Why         string     `json:"why" enum:"reply,parked,ended,lost,offline" doc:"会话停在哪：reply 一轮结束未待命，parked 待命但无运行中的命令或子任务，ended 已结束，lost 失联，offline 已下线"`
	Since       time.Time  `json:"since" doc:"无进展的起点"`
	ToldAt      *time.Time `json:"told_at,omitempty" doc:"最近一次提醒的时间"`
	Told        int        `json:"told,omitempty" doc:"已提醒次数"`
	ToUser      bool       `json:"to_user,omitempty" doc:"已列入用户「待处理」（主调度、主助理都不在，或连续提醒 3 次仍无进展）"`
	MutedBy     string     `json:"muted_by,omitempty" doc:"暂停提醒的身份（pm / aide）；为空表示未暂停"`
	MuteReason  string     `json:"mute_reason,omitempty" doc:"暂停提醒的理由"`
	RecoveredAt *time.Time `json:"recovered_at,omitempty" doc:"会话恢复的时间；为空表示仍无进展"`
}

// Active：仍无进展（未恢复）。
func (x *ReqStall) Active() bool { return x != nil && x.RecoveredAt == nil }

func parseReqStall(s string) *ReqStall {
	if s == "" {
		return nil
	}
	var x ReqStall
	if json.Unmarshal([]byte(s), &x) != nil || x.Session == "" {
		return nil
	}
	return &x
}

// SetReqStall 写入（x 为 nil 时清除）需求的无进展记录（R-679）。
func (s *Store) SetReqStall(ctx context.Context, reqID string, x *ReqStall) error {
	raw := ""
	if x != nil {
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE requirements SET stall = ? WHERE id = ?`, raw, reqID)
	return err
}

// StallRequirements 列出带无进展记录的需求（R-679），不论状态，供巡查收尾（状态已变、记录过期）。
func (s *Store) StallRequirements(ctx context.Context) ([]Requirement, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM requirements WHERE stall <> ''`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := make([]Requirement, 0, len(ids))
	for _, id := range ids {
		r, err := s.GetRequirement(ctx, id)
		if err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// AwaitingReply 判断会话是否在等别人答复（R-679 主助理裁定的例外）：since 之后它发出的「要动手」团队消息（主线程发、
// 收件人是主调度或主助理）还没有回复——既没有 reply_to 指向它的回复，收件人之后也没给它发过要动手的团队消息；
// 或它提的决策还在待答复。
func (s *Store) AwaitingReply(ctx context.Context, key string, since time.Time) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM decisions WHERE session_key = ? AND kind = ? AND status = ?`, key, KindDecision, DecPending).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM decisions q JOIN sessions t ON t.key = q.session_key
		WHERE q.kind = ? AND q.assigned_by = ? AND q.fyi = 0 AND q.from_agent = '' AND q.created_at >= ? AND t.role IN ('pm', 'aide')
		AND NOT EXISTS (SELECT 1 FROM decisions r WHERE r.kind = ? AND (r.reply_to = q.id OR (r.session_key = q.assigned_by AND r.assigned_by = q.session_key AND r.created_at > q.created_at)))`,
		KindTell, key, ts(since.UTC()), KindTell).Scan(&n)
	return n > 0, err
}

// StallMute 是主调度、主助理对某个会话无进展提醒的暂停（R-679）：会话状态变了自动作废。
type StallMute struct {
	SessionKey string    `json:"session_key"`
	By         string    `json:"by" doc:"暂停提醒的会话键"`
	ByRole     string    `json:"by_role,omitempty" doc:"暂停时的身份"`
	Reason     string    `json:"reason" doc:"暂停理由"`
	At         time.Time `json:"at"`
	State      string    `json:"-"`
	StateSince time.Time `json:"-"`
}

// Valid：会话状态和暂停时一样（状态、状态起点都没变），暂停仍有效。
func (m StallMute) Valid(x Session) bool {
	return m.State == x.State && m.StateSince.Equal(x.StateSince)
}

// SetStallMute 暂停对会话 x 的无进展提醒，记下当时的状态（R-679）。
func (s *Store) SetStallMute(ctx context.Context, x Session, by, byRole, reason string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO stall_mutes(session_key, by_key, by_role, reason, at, state, state_since) VALUES(?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_key) DO UPDATE SET by_key = excluded.by_key, by_role = excluded.by_role, reason = excluded.reason, at = excluded.at, state = excluded.state, state_since = excluded.state_since`,
		x.Key, by, byRole, reason, ts(at), x.State, ts(x.StateSince))
	return err
}

// ClearStallMute 取消暂停（R-679）。
func (s *Store) ClearStallMute(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM stall_mutes WHERE session_key = ?`, key)
	return err
}

// StallMutes 列出全部暂停记录（R-679），键为会话键。
func (s *Store) StallMutes(ctx context.Context) (map[string]StallMute, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_key, by_key, by_role, reason, at, state, state_since FROM stall_mutes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]StallMute{}
	for rows.Next() {
		var m StallMute
		var at, since string
		if err := rows.Scan(&m.SessionKey, &m.By, &m.ByRole, &m.Reason, &at, &m.State, &since); err != nil {
			return nil, err
		}
		m.At, m.StateSince = parseTS(at), parseTS(since)
		out[m.SessionKey] = m
	}
	return out, rows.Err()
}

// PendingDecisionsByProject 数各项目待用户答复的决策（R-679：项目在等用户时不算停滞），键为项目 ID。
func (s *Store) PendingDecisionsByProject(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(project_id, ''), COUNT(*) FROM decisions WHERE status = ? AND kind = ? GROUP BY project_id`, DecPending, KindDecision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var pid string
		var n int
		if err := rows.Scan(&pid, &n); err != nil {
			return nil, err
		}
		out[pid] = n
	}
	return out, rows.Err()
}
