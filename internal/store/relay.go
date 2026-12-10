package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

// 定向交接单与自主换班接力（R-426）：支持轻接入（lite）、无身份与常驻/开发全身份。

const (
	RelayPending   = "pending"
	RelayCompleted = "completed"
	RelayExpired   = "expired"
	RelayCanceled  = "canceled"

	RelaySpawnAuto   = "auto"
	RelaySpawnManual = "manual"
	// RelaySpawnHeadless：agy 新会话在独立的 agy -p 后台进程里运行（R-626）。
	RelaySpawnHeadless = "headless"

	RelayAuthConfirmPending = "confirm_pending"
	RelayAuthActive         = "active"
	RelayAuthDeferred       = "deferred"
	RelayAuthUsed           = "used"
	RelayAuthExpired        = "expired"
	RelayAuthRejected       = "rejected"
	RelayAuthRevoked        = "revoked"

	RelayDirectiveRelay   = "relay"
	RelayDirectiveHandoff = "handoff"
	RelayDirectiveStop    = "stop"
	// RelayDirectiveEnd：主调度 / 主助理直接结束了纸鸢开的托管会话（R-656），记下就是已完成。
	RelayDirectiveEnd = "end"

	RelayTimeoutPMNotified = "pm_notified"
	RelayTimeoutUserInbox  = "user_inbox"
)

var errRelayExpired = errors.New("relay handoff expired")

func relayCode(seq int) string     { return fmt.Sprintf("H-%d", seq) }
func relayAuthCode(seq int) string { return fmt.Sprintf("RA-%d", seq) }

// RelayHandoff 是一份定向交接单（H-x）。
type RelayHandoff struct {
	ID              string     `json:"id"`
	Code            string     `json:"code"`
	ProjectID       string     `json:"project_id"`
	FromSession     string     `json:"from_session"`
	FromRole        string     `json:"from_role"`
	FromName        string     `json:"from_name"`
	FromNote        string     `json:"from_note"`
	FromTitle       string     `json:"from_title"`
	FromTool        string     `json:"from_tool"`
	FromModel       string     `json:"from_model"`
	Cwd             string     `json:"cwd"`
	Requirements    []string   `json:"requirements"`
	KeepOnlineUntil *time.Time `json:"keep_online_until,omitempty"`
	Doing           string     `json:"doing"`
	Agreements      string     `json:"agreements"`
	Caveats         string     `json:"caveats"`
	Fresh           bool       `json:"fresh,omitempty"`
	Task            string     `json:"task,omitempty"`
	AuthCode        string     `json:"auth_code,omitempty"`
	AuthorizedBy    string     `json:"authorized_by,omitempty"`
	AuthRole        string     `json:"auth_role,omitempty"`
	AuthReason      string     `json:"auth_reason,omitempty"`
	ContextTokens   int        `json:"context_tokens"`
	ContextMax      int        `json:"context_max"`
	RelaySeq        int        `json:"relay_seq"`
	ChainRoot       string     `json:"chain_root"`
	Reason          string     `json:"reason"`
	SpawnMode       string     `json:"spawn_mode"`
	ToSession       string     `json:"to_session,omitempty"`
	ToTitle         string     `json:"to_title,omitempty"`
	ToTool          string     `json:"to_tool,omitempty"`
	ToConvID        string     `json:"to_conv_id,omitempty"`
	Status          string     `json:"status" enum:"pending,completed,expired,canceled"`
	CreatedAt       time.Time  `json:"created_at"`
	ExpiresAt       time.Time  `json:"expires_at"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	CanceledAt      *time.Time `json:"canceled_at,omitempty"`
}

// RelayAuth 是一条换班授权与指令记录（RA-x，R-437 / R-438 与 R-244 交接/停下指令统一模型）。
type RelayAuth struct {
	ID                string     `json:"id"`
	Code              string     `json:"code"`
	Kind              string     `json:"kind,omitempty" enum:"relay,handoff,stop,end"`
	ProjectID         string     `json:"project_id"`
	TargetSession     string     `json:"target_session"`
	IssuerKind        string     `json:"issuer_kind" enum:"pm,user,system"`
	IssuerSession     string     `json:"issuer_session,omitempty"`
	IssuerRole        string     `json:"issuer_role,omitempty"`
	Fresh             bool       `json:"fresh"`
	Task              string     `json:"task,omitempty"`
	Reason            string     `json:"reason,omitempty"`
	DecisionID        string     `json:"decision_id,omitempty"`
	HandoffCode       string     `json:"handoff_code,omitempty"`
	Status            string     `json:"status" enum:"confirm_pending,active,deferred,used,expired,rejected,revoked"`
	DeferReason       string     `json:"defer_reason,omitempty"`
	DeferredAt        *time.Time `json:"deferred_at,omitempty"`
	ConfirmDecisionID string     `json:"confirm_decision_id,omitempty"`
	TimeoutNotifiedAt *time.Time `json:"timeout_notified_at,omitempty"`
	TimeoutOutcome    string     `json:"timeout_outcome,omitempty"`
	TimeoutDecisionID string     `json:"timeout_decision_id,omitempty"`
	RejectReason      string     `json:"reject_reason,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	ExpiresAt         time.Time  `json:"expires_at"`
	UsedAt            *time.Time `json:"used_at,omitempty"`
}

// RelayTransferResult 是完成接棒原子过户后的结果摘要。
type RelayTransferResult struct {
	Handoff       RelayHandoff
	AlreadyTaken  bool
	MovedPending  int
	LinkedReqs    int
	KeepOnlineSet bool
	TransferredTo string
}

const relayCols = `id, seq, COALESCE(project_id, ''), from_session, COALESCE(from_role, ''), COALESCE(from_name, ''), COALESCE(from_note, ''), COALESCE(from_title, ''), COALESCE(from_tool, ''), COALESCE(from_model, ''), COALESCE(cwd, ''),
	COALESCE(requirements_json, '[]'), COALESCE(keep_online_until, ''), COALESCE(doing, ''), COALESCE(agreements, ''), COALESCE(caveats, ''),
	COALESCE(fresh, 0), COALESCE(task, ''), COALESCE(auth_code, ''), COALESCE(authorized_by, ''), COALESCE(auth_role, ''), COALESCE(auth_reason, ''),
	context_tokens, context_max, relay_seq, COALESCE(chain_root, ''),
	COALESCE(reason, ''), COALESCE(spawn_mode, ''), COALESCE(to_session, ''), COALESCE(to_title, ''), COALESCE(to_tool, ''), COALESCE(to_conv_id, ''), status, created_at, expires_at, COALESCE(completed_at, ''), COALESCE(canceled_at, '')`

func scanRelay(row interface{ Scan(...any) error }) (RelayHandoff, error) {
	var h RelayHandoff
	var seq, freshInt int
	var reqJSON, keepUntil, created, expires, completed, canceled string
	err := row.Scan(
		&h.ID, &seq, &h.ProjectID, &h.FromSession, &h.FromRole, &h.FromName, &h.FromNote, &h.FromTitle,
		&h.FromTool, &h.FromModel, &h.Cwd, &reqJSON, &keepUntil, &h.Doing, &h.Agreements, &h.Caveats,
		&freshInt, &h.Task, &h.AuthCode, &h.AuthorizedBy, &h.AuthRole, &h.AuthReason,
		&h.ContextTokens, &h.ContextMax, &h.RelaySeq, &h.ChainRoot, &h.Reason, &h.SpawnMode,
		&h.ToSession, &h.ToTitle, &h.ToTool, &h.ToConvID, &h.Status, &created, &expires, &completed, &canceled,
	)
	if err != nil {
		return h, err
	}
	h.Fresh = freshInt != 0
	h.Code = relayCode(seq)
	h.Requirements = []string{}
	if reqJSON != "" {
		_ = json.Unmarshal([]byte(reqJSON), &h.Requirements)
	}
	opt := func(s string) *time.Time {
		if s == "" {
			return nil
		}
		v := parseTS(s)
		return &v
	}
	h.KeepOnlineUntil = opt(keepUntil)
	h.CreatedAt = parseTS(created)
	h.ExpiresAt = parseTS(expires)
	h.CompletedAt = opt(completed)
	h.CanceledAt = opt(canceled)
	return h, nil
}

// RelayChainInfo 返回 sessionKey 所在协作链的链根（首次交班的原会话键）以及下一次交班序号 #N。
func (s *Store) RelayChainInfo(ctx context.Context, sessionKey string) (root string, nextSeq int, err error) {
	var prevRoot string
	var prevSeq int
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(chain_root, ''), relay_seq FROM relay_handoffs WHERE to_session = ? AND status = ? ORDER BY seq DESC LIMIT 1`,
		sessionKey, RelayCompleted).Scan(&prevRoot, &prevSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return sessionKey, 1, nil
	}
	if err != nil {
		return "", 0, err
	}
	if prevRoot == "" {
		prevRoot = sessionKey
	}
	return prevRoot, prevSeq + 1, nil
}

// PendingRelayFrom 返回会话当前未过期的 pending 交接单；没有返回 ErrNotFound。
func (s *Store) PendingRelayFrom(ctx context.Context, fromSession string, now time.Time) (RelayHandoff, error) {
	h, err := scanRelay(s.db.QueryRowContext(ctx,
		`SELECT `+relayCols+` FROM relay_handoffs WHERE from_session = ? AND status = ? AND expires_at > ? ORDER BY seq DESC LIMIT 1`,
		fromSession, RelayPending, ts(now.UTC())))
	if errors.Is(err, sql.ErrNoRows) {
		return h, ErrNotFound
	}
	return h, err
}

// UpdatePendingRelay 在原子事务内更新会话当前仍为 pending 且未过期的交接单三栏及新任务内容（非空字段覆盖）；
// 若记录不存在、已接班、已取消或已过期，则返回 ErrNotFound（绝不新建残缺交接单）。
func (s *Store) UpdatePendingRelay(ctx context.Context, fromSession, doing, agreements, caveats, task string, now time.Time) (RelayHandoff, error) {
	var out RelayHandoff
	now = now.UTC()
	err := s.tx(ctx, func(t *sql.Tx) error {
		existing, err := scanRelay(t.QueryRowContext(ctx,
			`SELECT `+relayCols+` FROM relay_handoffs WHERE from_session = ? AND status = ? AND expires_at > ? ORDER BY seq DESC LIMIT 1`,
			fromSession, RelayPending, ts(now)))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d, a, c, tk := existing.Doing, existing.Agreements, existing.Caveats, existing.Task
		if strings.TrimSpace(doing) != "" {
			d = doing
		}
		if strings.TrimSpace(agreements) != "" {
			a = agreements
		}
		if strings.TrimSpace(caveats) != "" {
			c = caveats
		}
		if strings.TrimSpace(task) != "" {
			tk = task
		}
		if d != existing.Doing || a != existing.Agreements || c != existing.Caveats || tk != existing.Task {
			if _, err := t.ExecContext(ctx, `UPDATE relay_handoffs SET doing = ?, agreements = ?, caveats = ?, task = ? WHERE id = ?`,
				d, a, c, tk, existing.ID); err != nil {
				return err
			}
			existing.Doing, existing.Agreements, existing.Caveats, existing.Task = d, a, c, tk
		}
		out = existing
		return nil
	})
	return out, err
}

// CreateRelayHandoff 创建定向交接单 H-x；若同会话已有未过期的 pending 交接单则幂等复用（并按需更新三栏内容），reused = true。
func (s *Store) CreateRelayHandoff(ctx context.Context, in RelayHandoff, now time.Time) (out RelayHandoff, reused bool, err error) {
	now = now.UTC()
	if in.ExpiresAt.IsZero() {
		in.ExpiresAt = now.Add(3 * time.Minute)
	}
	if in.Requirements == nil {
		in.Requirements = []string{}
	}
	reqBytes, _ := json.Marshal(in.Requirements)
	keepStr := ""
	if in.KeepOnlineUntil != nil && !in.KeepOnlineUntil.IsZero() {
		keepStr = ts(in.KeepOnlineUntil.UTC())
	}

	err = s.tx(ctx, func(t *sql.Tx) error {
		// 先顺带把当前会话已过期的 pending 标为 expired，避免阻挡重开
		_, _ = t.ExecContext(ctx, `UPDATE relay_handoffs SET status = ? WHERE from_session = ? AND status = ? AND expires_at <= ?`,
			RelayExpired, in.FromSession, RelayPending, ts(now))

		existing, err := scanRelay(t.QueryRowContext(ctx,
			`SELECT `+relayCols+` FROM relay_handoffs WHERE from_session = ? AND status = ? AND expires_at > ? ORDER BY seq DESC LIMIT 1`,
			in.FromSession, RelayPending, ts(now)))
		if err == nil {
			reused = true
			doing, agreements, caveats := existing.Doing, existing.Agreements, existing.Caveats
			if strings.TrimSpace(in.Doing) != "" {
				doing = in.Doing
			}
			if strings.TrimSpace(in.Agreements) != "" {
				agreements = in.Agreements
			}
			if strings.TrimSpace(in.Caveats) != "" {
				caveats = in.Caveats
			}
			if doing != existing.Doing || agreements != existing.Agreements || caveats != existing.Caveats {
				if _, err := t.ExecContext(ctx, `UPDATE relay_handoffs SET doing = ?, agreements = ?, caveats = ? WHERE id = ?`,
					doing, agreements, caveats, existing.ID); err != nil {
					return err
				}
				existing.Doing, existing.Agreements, existing.Caveats = doing, agreements, caveats
			}
			out = existing
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		var seq int
		if err := t.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM relay_handoffs`).Scan(&seq); err != nil {
			return err
		}
		id := protocol.NewID()
		chainRoot := in.ChainRoot
		if chainRoot == "" {
			chainRoot = in.FromSession
		}
		relaySeq := in.RelaySeq
		if relaySeq <= 0 {
			relaySeq = 1
		}
		freshVal := 0
		if in.Fresh {
			freshVal = 1
		}
		if _, err := t.ExecContext(ctx, `INSERT INTO relay_handoffs(
			id, seq, project_id, from_session, from_role, from_name, from_note, from_title, from_tool, from_model, cwd,
			requirements_json, keep_online_until, doing, agreements, caveats, fresh, task, auth_code, authorized_by, auth_role, auth_reason,
			context_tokens, context_max, relay_seq, chain_root,
			reason, spawn_mode, status, created_at, expires_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, seq, in.ProjectID, in.FromSession, in.FromRole, in.FromName, in.FromNote, in.FromTitle, in.FromTool, in.FromModel, in.Cwd,
			string(reqBytes), keepStr, in.Doing, in.Agreements, in.Caveats, freshVal, in.Task, in.AuthCode, in.AuthorizedBy, in.AuthRole, in.AuthReason,
			in.ContextTokens, in.ContextMax, relaySeq, chainRoot,
			in.Reason, in.SpawnMode, RelayPending, ts(now), ts(in.ExpiresAt.UTC())); err != nil {
			return err
		}
		if authRef := strings.TrimSpace(in.AuthCode); authRef != "" {
			hCode := relayCode(seq)
			if authSeq, ok := parseRef(authRef, "RA"); ok {
				res, err := t.ExecContext(ctx, `UPDATE relay_auths SET status = ?, handoff_code = ?, used_at = ? WHERE seq = ? AND target_session = ? AND COALESCE(kind, 'relay') = ? AND status IN (?, ?) AND expires_at > ?`,
					RelayAuthUsed, hCode, ts(now), authSeq, in.FromSession, RelayDirectiveRelay, RelayAuthActive, RelayAuthDeferred, ts(now))
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					return fmt.Errorf("换班授权 %s 已被使用、已过期或不匹配当前会话", authRef)
				}
			}
		}
		out, err = scanRelay(t.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE id = ?`, id))
		return err
	})
	return out, reused, err
}

// GetRelayHandoff 按编号（H-x）或 ID 读取定向交接单。
func (s *Store) GetRelayHandoff(ctx context.Context, ref string) (RelayHandoff, error) {
	ref = strings.TrimSpace(ref)
	var row *sql.Row
	if seq, ok := parseRef(ref, "H"); ok {
		row = s.db.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE seq = ?`, seq)
	} else {
		row = s.db.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE id = ?`, ref)
	}
	h, err := scanRelay(row)
	if errors.Is(err, sql.ErrNoRows) {
		return h, ErrNotFound
	}
	return h, err
}

// UpdateRelaySpawn 记录由 RelayDriver 自动拉起的新会话信息（或 manual 降级标记）。
func (s *Store) UpdateRelaySpawn(ctx context.Context, ref, spawnMode, toConvID, toTitle, toTool string) (RelayHandoff, error) {
	h, err := s.GetRelayHandoff(ctx, ref)
	if err != nil {
		return h, err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE relay_handoffs SET
		spawn_mode = CASE WHEN ? <> '' THEN ? ELSE spawn_mode END,
		to_conv_id = CASE WHEN ? <> '' THEN ? ELSE to_conv_id END,
		to_title   = CASE WHEN ? <> '' THEN ? ELSE to_title END,
		to_tool    = CASE WHEN ? <> '' THEN ? ELSE to_tool END
		WHERE id = ?`,
		spawnMode, spawnMode, toConvID, toConvID, toTitle, toTitle, toTool, toTool, h.ID)
	if err != nil {
		return h, err
	}
	return s.GetRelayHandoff(ctx, h.ID)
}

// CompleteRelayHandoff 事务原子过户定向交接单 H-x：
//   - 身份（含 lite 与无身份）
//   - 会话名与说明（原会话释出名称并标记 retired_at，防重名）
//   - 锁定在线剩余时长（keep_online_until 过户给新会话并清除旧会话）
//   - 关联需求（复制活跃关联至新会话）与需求订阅 / 退订（复制未完成需求的，不覆盖新会话已有设置）
//   - 换班间隙发给旧会话的待送达消息与待答决策（MoveUndelivered + CloseDupBroadcasts）
func (s *Store) CompleteRelayHandoff(ctx context.Context, ref, toSession, toConvID, toTitle, toTool string, now time.Time) (RelayTransferResult, error) {
	var res RelayTransferResult
	now = now.UTC()
	var expiredID, expiredCode string
	err := s.tx(ctx, func(t *sql.Tx) error {
		var row *sql.Row
		if seq, ok := parseRef(strings.TrimSpace(ref), "H"); ok {
			row = t.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE seq = ?`, seq)
		} else {
			row = t.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE id = ?`, strings.TrimSpace(ref))
		}
		h, err := scanRelay(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if h.Status == RelayCompleted && h.ToSession == toSession {
			res.Handoff = h
			res.AlreadyTaken = true
			res.TransferredTo = toSession
			return nil
		}
		if h.Status != RelayPending {
			return fmt.Errorf("交接单 %s 当前状态为 %s，无法接班", h.Code, h.Status)
		}
		if !h.ExpiresAt.IsZero() && !now.Before(h.ExpiresAt) {
			expiredID, expiredCode = h.ID, h.Code
			return errRelayExpired
		}
		if h.FromSession == toSession {
			return fmt.Errorf("不能由原会话 %s 自己接班", toSession)
		}

		// 读取旧会话实时状态（锁定在线可能在建单后被用户续期/取消）与新会话信息
		// sessions.project_id / keep_online_until 在 schema 中均允许 NULL，统一用 COALESCE / sql.NullString 扫描（R-428）。
		var oldKeep sql.NullString
		var oldRole, oldName, oldNote, oldProj, oldCwd string
		oldFound := true
		if err := t.QueryRowContext(ctx, `SELECT COALESCE(project_id, ''), COALESCE(role, ''), COALESCE(name, ''), COALESCE(note, ''), COALESCE(cwd, ''), keep_online_until FROM sessions WHERE key = ?`, h.FromSession).
			Scan(&oldProj, &oldRole, &oldName, &oldNote, &oldCwd, &oldKeep); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				oldFound = false
			} else {
				return err
			}
		}
		var newSessID, newTool, newTitle, newProj, newCwd string
		if err := t.QueryRowContext(ctx, `SELECT COALESCE(session_id, ''), COALESCE(tool, ''), COALESCE(title, ''), COALESCE(project_id, ''), COALESCE(cwd, '') FROM sessions WHERE key = ?`, toSession).
			Scan(&newSessID, &newTool, &newTitle, &newProj, &newCwd); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}

		if toConvID == "" {
			if h.ToConvID != "" {
				toConvID = h.ToConvID
			} else {
				toConvID = newSessID
			}
		}
		if toTool == "" {
			if h.ToTool != "" {
				toTool = h.ToTool
			} else {
				toTool = newTool
			}
		}
		if toTitle == "" {
			if h.ToTitle != "" {
				toTitle = h.ToTitle
			} else if newTitle != "" {
				toTitle = newTitle
			} else {
				toTitle = toSession
			}
		}

		// 确保新会话归属原项目与工作目录，并在新会话尚未有标题时补齐规范接班标题
		projID := h.ProjectID
		if projID == "" {
			projID = oldProj
		}
		if projID != "" && newProj == "" {
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET project_id = ? WHERE key = ?`, projID, toSession); err != nil {
				return err
			}
		}
		cwd := h.Cwd
		if cwd == "" {
			cwd = oldCwd
		}
		if cwd != "" && newCwd == "" {
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET cwd = ? WHERE key = ?`, cwd, toSession); err != nil {
				return err
			}
		}
		if newTitle == "" && toTitle != "" && toTitle != toSession {
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET title = ? WHERE key = ?`, toTitle, toSession); err != nil {
				return err
			}
		}

		// 1. 过户身份（含 lite 与常驻身份）：唯一身份（pm/aide）在同项目内清掉其余占有者
		role := h.FromRole
		if role == "" {
			role = oldRole
		}
		if role != "" {
			if roles.Unique(role) && projID != "" {
				if _, err := t.ExecContext(ctx, `UPDATE sessions SET role = '' WHERE project_id = ? AND role = ? AND key <> ?`, projID, role, toSession); err != nil {
					return err
				}
			}
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET role = ?, retired_at = '', offline_at = '', stopped_at = '', idle_at = '', idle_wait_since = '' WHERE key = ?`, role, toSession); err != nil {
				return err
			}
		} else {
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET retired_at = '', offline_at = '', stopped_at = '' WHERE key = ?`, toSession); err != nil {
				return err
			}
		}

		// 2. 过户会话名与说明（原会话释出原名并标已交接，防重名）
		transferName := h.FromName
		if transferName == "" {
			transferName = oldName
		}
		transferNote := h.FromNote
		if transferNote == "" {
			transferNote = oldNote
		}
		// 先释出原会话名字、清掉原会话身份、标记已交接、清除锁定在线与长任务豁免
		if _, err := t.ExecContext(ctx, `UPDATE sessions SET role = '', name = '', retired_at = ?, keep_online_until = NULL, relay_exempt_until = NULL, relay_exempt_reason = '', relay_exempt_by = '' WHERE key = ?`, ts(now), h.FromSession); err != nil {
			return err
		}
		if transferName != "" {
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET name = ? WHERE key = ?`, transferName, toSession); err != nil {
				return err
			}
		}
		if transferNote != "" {
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET note = ? WHERE key = ?`, transferNote, toSession); err != nil {
				return err
			}
		}

		// 3. 过户锁定在线剩余截止时间：旧会话存在时以其当前数据库值为准（避免复活已取消的锁定）；仅旧会话行缺失时回退建单快照
		var keepUntil *time.Time
		if oldFound {
			if oldKeep.Valid && oldKeep.String != "" {
				if kt := parseTS(oldKeep.String); kt.After(now) {
					keepUntil = &kt
				}
			}
		} else if h.KeepOnlineUntil != nil && h.KeepOnlineUntil.After(now) {
			kt := *h.KeepOnlineUntil
			keepUntil = &kt
		}
		if keepUntil != nil {
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET keep_online_until = ? WHERE key = ?`, ts(keepUntil.UTC()), toSession); err != nil {
				return err
			}
			res.KeepOnlineSet = true
		}

		// 4. 过户活跃关联需求
		reqIDs := map[string]bool{}
		rows, err := t.QueryContext(ctx, `SELECT r.id FROM requirement_sessions rs JOIN requirements r ON r.id = rs.requirement_id WHERE rs.session_key = ? AND r.status NOT IN (?, ?)`,
			h.FromSession, ReqDone, ReqShelved)
		if err != nil {
			return err
		}
		for rows.Next() {
			var rid string
			if err := rows.Scan(&rid); err != nil {
				rows.Close()
				return err
			}
			reqIDs[rid] = true
		}
		rows.Close()
		for _, refOrID := range h.Requirements {
			if refOrID == "" {
				continue
			}
			var rid, st string
			if seq, ok := parseRef(refOrID, "R"); ok {
				if err := t.QueryRowContext(ctx, `SELECT id, status FROM requirements WHERE seq = ?`, seq).Scan(&rid, &st); err == nil && st != ReqDone && st != ReqShelved {
					reqIDs[rid] = true
				}
			} else {
				if err := t.QueryRowContext(ctx, `SELECT id, status FROM requirements WHERE id = ?`, refOrID).Scan(&rid, &st); err == nil && st != ReqDone && st != ReqShelved {
					reqIDs[rid] = true
				}
			}
		}
		for rid := range reqIDs {
			r, err := t.ExecContext(ctx, `INSERT INTO requirement_sessions(requirement_id, session_key, linked_at) VALUES(?, ?, ?) ON CONFLICT DO NOTHING`, rid, toSession, ts(now))
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n > 0 {
				res.LinkedReqs++
			}
			if _, err := t.ExecContext(ctx, `UPDATE requirements SET no_owner_notified_at = '', no_owner_overdue_at = '' WHERE id = ? AND (no_owner_notified_at <> '' OR no_owner_overdue_at <> '')`, rid); err != nil {
				return err
			}
		}

		// 4b. 复制旧会话对未完成需求的显式订阅与退订（R-736）：mode、off 原样带过去；
		// 接班会话已有同一需求的设置时保留它自己的，不覆盖。已完成 / 已搁置的需求不再有变动可收，不复制。
		if _, err := t.ExecContext(ctx, `INSERT INTO req_watches(requirement_id, session_key, mode, off, created_at)
			SELECT w.requirement_id, ?, w.mode, w.off, ? FROM req_watches w JOIN requirements r ON r.id = w.requirement_id
			WHERE w.session_key = ? AND r.status NOT IN (?, ?)
			ON CONFLICT(requirement_id, session_key) DO NOTHING`,
			toSession, ts(now), h.FromSession, ReqDone, ReqShelved); err != nil {
			return err
		}

		// 5. 过户换班间隙发给旧会话的待送达消息与待答决策（排除 kind = role）
		mv, err := t.ExecContext(ctx, `UPDATE decisions SET session_key = ? WHERE session_key = ? AND status IN (?, ?) AND kind <> ?`,
			toSession, h.FromSession, DecAnswered, DecPending, KindRole)
		if err != nil {
			return err
		}
		moved, _ := mv.RowsAffected()
		dup, err := t.ExecContext(ctx, `UPDATE decisions SET status = ?, close_reason = ? WHERE session_key = ? AND kind = ? AND broadcast_id <> '' AND status = ?
			AND EXISTS (SELECT 1 FROM decisions y WHERE y.session_key = decisions.session_key AND y.broadcast_id = decisions.broadcast_id AND y.seq < decisions.seq)`,
			DecClosed, "同一条广播已送给这个会话", toSession, KindTell, DecAnswered)
		if err != nil {
			return err
		}
		dupN, _ := dup.RowsAffected()
		res.MovedPending = max(int(moved-dupN), 0)

		// 6. 标记交接单完成
		if _, err := t.ExecContext(ctx, `UPDATE relay_handoffs SET status = ?, to_session = ?, to_title = ?, to_tool = ?, to_conv_id = ?, completed_at = ? WHERE id = ?`,
			RelayCompleted, toSession, toTitle, toTool, toConvID, ts(now), h.ID); err != nil {
			return err
		}
		updated, err := scanRelay(t.QueryRowContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE id = ?`, h.ID))
		if err != nil {
			return err
		}
		res.Handoff = updated
		res.TransferredTo = toSession
		return nil
	})
	if errors.Is(err, errRelayExpired) {
		// 独立于已回滚的事务之外将超时状态落盘，防止回滚吞掉 expired 写回（R-427）
		_, _ = s.db.ExecContext(ctx, `UPDATE relay_handoffs SET status = ? WHERE id = ? AND status = ?`, RelayExpired, expiredID, RelayPending)
		return res, fmt.Errorf("交接单 %s 已超时失效", expiredCode)
	}
	return res, err
}

// ExpirePendingRelays 把超时的 pending 交接单标为 expired 并返回它们（供 Hub 通知旧会话继续保持在线）。
func (s *Store) ExpirePendingRelays(ctx context.Context, now time.Time) ([]RelayHandoff, error) {
	now = now.UTC()
	var expired []RelayHandoff
	err := s.tx(ctx, func(t *sql.Tx) error {
		rows, err := t.QueryContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE status = ? AND expires_at <= ? ORDER BY seq`,
			RelayPending, ts(now))
		if err != nil {
			return err
		}
		for rows.Next() {
			h, err := scanRelay(rows)
			if err != nil {
				rows.Close()
				return err
			}
			expired = append(expired, h)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(expired) == 0 {
			return nil
		}
		if _, err := t.ExecContext(ctx, `UPDATE relay_handoffs SET status = ? WHERE status = ? AND expires_at <= ?`,
			RelayExpired, RelayPending, ts(now)); err != nil {
			return err
		}
		for i := range expired {
			expired[i].Status = RelayExpired
		}
		return nil
	})
	return expired, err
}

// CancelRelayHandoff 取消一份 pending 交接单。
func (s *Store) CancelRelayHandoff(ctx context.Context, ref string, now time.Time) (RelayHandoff, error) {
	h, err := s.GetRelayHandoff(ctx, ref)
	if err != nil {
		return h, err
	}
	if h.Status != RelayPending {
		return h, fmt.Errorf("交接单 %s 当前状态为 %s，无法取消", h.Code, h.Status)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE relay_handoffs SET status = ?, canceled_at = ? WHERE id = ?`,
		RelayCanceled, ts(now.UTC()), h.ID); err != nil {
		return h, err
	}
	return s.GetRelayHandoff(ctx, h.ID)
}

// CountRecentRelays 统计同一协作链 chainRoot 在 since 之后发起的交班次数（pending / completed / expired），用于短时频次熔断。
func (s *Store) CountRecentRelays(ctx context.Context, chainRoot string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM relay_handoffs WHERE chain_root = ? AND created_at >= ? AND status IN (?, ?, ?)`,
		chainRoot, ts(since.UTC()), RelayPending, RelayCompleted, RelayExpired).Scan(&n)
	return n, err
}

// ResolveRelayTarget 顺着已完成交接单链解析旧会话键的最新接班会话键（支持多跳链式解析，防环）。
// 未发生交班时返回空串。
func (s *Store) ResolveRelayTarget(ctx context.Context, sessionKey string) (string, error) {
	cur := strings.TrimSpace(sessionKey)
	if cur == "" {
		return "", nil
	}
	seen := map[string]bool{cur: true}
	var target string
	for hop := 0; hop < 20; hop++ {
		var next string
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(to_session, '') FROM relay_handoffs WHERE from_session = ? AND status = ? AND to_session <> '' ORDER BY seq DESC LIMIT 1`,
			cur, RelayCompleted).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return "", err
		}
		if next == "" || seen[next] {
			break
		}
		seen[next] = true
		cur = next
		target = next
	}
	return target, nil
}

// ProjectRelays 列出项目在 [since, until) 之间的定向交接单（新的在前），供通讯页时间线展示。
func (s *Store) ProjectRelays(ctx context.Context, projectID string, since, until time.Time, limit int) ([]RelayHandoff, error) {
	if projectID == "" {
		return s.ProjectRelaysIn(ctx, nil, since, until, limit)
	}
	return s.ProjectRelaysIn(ctx, []string{projectID}, since, until, limit)
}

// ProjectRelaysIn 列出指定多个项目（空切片 = 全部项目）在 [since, until) 之间的定向交接单（R-510）。
func (s *Store) ProjectRelaysIn(ctx context.Context, projectIDs []string, since, until time.Time, limit int) ([]RelayHandoff, error) {
	q := `SELECT ` + relayCols + ` FROM relay_handoffs WHERE created_at >= ?`
	args := []any{ts(since.UTC())}
	pids := cleanIDs(projectIDs)
	if len(pids) == 1 {
		q += ` AND project_id = ?`
		args = append(args, pids[0])
	} else if len(pids) > 1 {
		ph, pArgs := inPlaceholders(pids)
		q += ` AND project_id IN (` + ph + `)`
		args = append(args, pArgs...)
	}
	if !until.IsZero() {
		q += ` AND created_at < ?`
		args = append(args, ts(until.UTC()))
	}
	q += ` ORDER BY seq DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelayHandoff{}
	for rows.Next() {
		h, err := scanRelay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// RelaysOfSession 列出会话作为交出方或接班方的定向交接单（新的在前，最多 10 条）。
func (s *Store) RelaysOfSession(ctx context.Context, key string) ([]RelayHandoff, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+relayCols+` FROM relay_handoffs WHERE from_session = ? OR to_session = ? ORDER BY seq DESC LIMIT 10`, key, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelayHandoff{}
	for rows.Next() {
		h, err := scanRelay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// RecentPeerKeys 返回在 since 之后与 sessionKey 直接往来过团队消息（KindTell）的同项目会话键（去重）。
func (s *Store) RecentPeerKeys(ctx context.Context, projectID, sessionKey string, since time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT peer FROM (
			SELECT COALESCE(assigned_by, '') AS peer FROM decisions WHERE project_id = ? AND kind = ? AND session_key = ? AND assigned_by <> '' AND created_at >= ?
			UNION
			SELECT COALESCE(session_key, '') AS peer FROM decisions WHERE project_id = ? AND kind = ? AND assigned_by = ? AND session_key IS NOT NULL AND session_key <> '' AND created_at >= ?
		) WHERE peer <> '' AND peer <> ?`,
		projectID, KindTell, sessionKey, ts(since.UTC()),
		projectID, KindTell, sessionKey, ts(since.UTC()),
		sessionKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RecentPeerTells 返回与 sessionKey 往来的最近 limit 条团队消息（按时间升序，便于新会话接手时快速了解近期沟通）。
func (s *Store) RecentPeerTells(ctx context.Context, sessionKey string, limit int) ([]Decision, error) {
	if limit <= 0 {
		limit = 5
	}
	q := decSelect + ` WHERE x.kind = ? AND (x.session_key = ? OR x.assigned_by = ?) AND x.assigned_by <> '' ORDER BY x.seq DESC LIMIT ?`
	desc, err := s.queryDecs(ctx, q, KindTell, sessionKey, sessionKey, limit)
	if err != nil {
		return nil, err
	}
	for i, j := 0, len(desc)-1; i < j; i, j = i+1, j-1 {
		desc[i], desc[j] = desc[j], desc[i]
	}
	return desc, nil
}

// UpdateSessionContext 增量更新会话的实时上下文估算值与上下文窗口/模型（R-426）；返回是否有实际变动。
func (s *Store) UpdateSessionContext(ctx context.Context, key string, used, window int, model string) (bool, error) {
	if key == "" || used <= 0 {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET
		context_tokens = ?,
		context_max = CASE WHEN ? > 0 THEN ? ELSE context_max END,
		model = CASE WHEN ? <> '' THEN ? ELSE model END
		WHERE key = ? AND (context_tokens <> ? OR (? > 0 AND context_max <> ?) OR (? <> '' AND model <> ?))`,
		used, window, window, model, model, key, used, window, window, model, model)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

const relayAuthCols = `id, seq, COALESCE(kind, 'relay'), COALESCE(project_id, ''), target_session, issuer_kind, COALESCE(issuer_session, ''), COALESCE(issuer_role, ''),
	COALESCE(fresh, 1), COALESCE(task, ''), COALESCE(reason, ''), COALESCE(decision_id, ''), COALESCE(handoff_code, ''), status,
	COALESCE(defer_reason, ''), COALESCE(deferred_at, ''), COALESCE(confirm_decision_id, ''), COALESCE(timeout_notified_at, ''), COALESCE(timeout_outcome, ''), COALESCE(timeout_decision_id, ''), COALESCE(reject_reason, ''),
	created_at, expires_at, COALESCE(used_at, '')`

func scanRelayAuth(row interface{ Scan(...any) error }) (RelayAuth, error) {
	var a RelayAuth
	var seq, freshInt int
	var deferredAt, timeoutNotifiedAt, created, expires, used string
	err := row.Scan(
		&a.ID, &seq, &a.Kind, &a.ProjectID, &a.TargetSession, &a.IssuerKind, &a.IssuerSession, &a.IssuerRole,
		&freshInt, &a.Task, &a.Reason, &a.DecisionID, &a.HandoffCode, &a.Status,
		&a.DeferReason, &deferredAt, &a.ConfirmDecisionID, &timeoutNotifiedAt, &a.TimeoutOutcome, &a.TimeoutDecisionID, &a.RejectReason,
		&created, &expires, &used,
	)
	if err != nil {
		return a, err
	}
	if a.Kind == "" {
		a.Kind = RelayDirectiveRelay
	}
	a.Code = relayAuthCode(seq)
	a.Fresh = freshInt != 0
	a.CreatedAt = parseTS(created)
	a.ExpiresAt = parseTS(expires)
	if deferredAt != "" {
		t := parseTS(deferredAt)
		a.DeferredAt = &t
	}
	if timeoutNotifiedAt != "" {
		t := parseTS(timeoutNotifiedAt)
		a.TimeoutNotifiedAt = &t
	}
	if used != "" {
		t := parseTS(used)
		a.UsedAt = &t
	}
	return a, nil
}

// CreateRelayAuth 签发一条换班授权或指令记录（RA-x，R-437 / R-438 与 R-244 统一模型）。
func (s *Store) CreateRelayAuth(ctx context.Context, in RelayAuth, now time.Time) (RelayAuth, error) {
	var out RelayAuth
	now = now.UTC()
	if in.Kind == "" {
		in.Kind = RelayDirectiveRelay
	}
	if in.Status == "" {
		in.Status = RelayAuthActive
	}
	if in.ExpiresAt.IsZero() {
		in.ExpiresAt = now.Add(30 * time.Minute)
	}
	freshVal := 0
	if in.Fresh {
		freshVal = 1
	}
	usedStr := ""
	if in.UsedAt != nil && !in.UsedAt.IsZero() {
		usedStr = ts(in.UsedAt.UTC())
	} else if in.Status == RelayAuthUsed {
		usedStr = ts(now)
	}
	err := s.tx(ctx, func(t *sql.Tx) error {
		var seq int
		if err := t.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM relay_auths`).Scan(&seq); err != nil {
			return err
		}
		id := protocol.NewID()
		if _, err := t.ExecContext(ctx, `INSERT INTO relay_auths(
			id, seq, kind, project_id, target_session, issuer_kind, issuer_session, issuer_role,
			fresh, task, reason, decision_id, handoff_code, status, confirm_decision_id, created_at, expires_at, used_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?)`,
			id, seq, in.Kind, in.ProjectID, in.TargetSession, in.IssuerKind, in.IssuerSession, in.IssuerRole,
			freshVal, in.Task, in.Reason, in.DecisionID, in.Status, in.ConfirmDecisionID, ts(now), ts(in.ExpiresAt.UTC()), usedStr); err != nil {
			return err
		}
		var err error
		out, err = scanRelayAuth(t.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE id = ?`, id))
		return err
	})
	return out, err
}

// GetRelayAuth 按编号（RA-x）或 ID 读取换班授权/指令记录。
func (s *Store) GetRelayAuth(ctx context.Context, ref string) (RelayAuth, error) {
	ref = strings.TrimSpace(ref)
	var row *sql.Row
	if seq, ok := parseRef(ref, "RA"); ok {
		row = s.db.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE seq = ?`, seq)
	} else {
		row = s.db.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE id = ?`, ref)
	}
	a, err := scanRelayAuth(row)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// GetRelayAuthByConfirmDecision 按防打断待确认决策 ID 反查换班指令记录（R-438）。
func (s *Store) GetRelayAuthByConfirmDecision(ctx context.Context, decisionID string) (RelayAuth, error) {
	a, err := scanRelayAuth(s.db.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE confirm_decision_id = ? LIMIT 1`, decisionID))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// GetRelayAuthByTimeoutDecision 按超时兜底待处理决策 ID 反查换班指令记录（R-438）。
func (s *Store) GetRelayAuthByTimeoutDecision(ctx context.Context, decisionID string) (RelayAuth, error) {
	a, err := scanRelayAuth(s.db.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE timeout_decision_id = ? LIMIT 1`, decisionID))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// SetRelayAuthDecision 回填关联的下行通知决策 ID（R-437 网页发起 / R-438 共用）。
func (s *Store) SetRelayAuthDecision(ctx context.Context, id, decisionID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE relay_auths SET decision_id = ? WHERE id = ?`, decisionID, id)
	return err
}

// SetRelayAuthConfirmDecision 回填防打断待确认决策 ID（R-438 / D-5932）。
func (s *Store) SetRelayAuthConfirmDecision(ctx context.Context, id, decisionID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE relay_auths SET confirm_decision_id = ? WHERE id = ?`, decisionID, id)
	return err
}

// ActivateRelayAuth 在用户确认防打断弹窗后激活换班指令（confirm_pending -> active）并刷新执行有效期（R-438）。
func (s *Store) ActivateRelayAuth(ctx context.Context, id, decisionID string, expiresAt time.Time) (RelayAuth, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE relay_auths SET status = ?, decision_id = CASE WHEN ? <> '' THEN ? ELSE decision_id END, expires_at = ? WHERE id = ? AND status = ?`,
		RelayAuthActive, decisionID, decisionID, ts(expiresAt.UTC()), id, RelayAuthConfirmPending)
	if err != nil {
		return RelayAuth{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return RelayAuth{}, ErrNotFound
	}
	return s.GetRelayAuth(ctx, id)
}

// RejectRelayAuth 在用户拒绝或关闭换班确认 / 不可送达待处理后拒绝换班指令（confirm_pending / active / deferred -> rejected，R-438 / R-470）。
func (s *Store) RejectRelayAuth(ctx context.Context, id, reason string) (RelayAuth, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE relay_auths SET status = ?, reject_reason = ? WHERE id = ? AND status IN (?, ?, ?)`,
		RelayAuthRejected, reason, id, RelayAuthConfirmPending, RelayAuthActive, RelayAuthDeferred)
	if err != nil {
		return RelayAuth{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return RelayAuth{}, ErrNotFound
	}
	return s.GetRelayAuth(ctx, id)
}

// FulfillRelayAuthsForSession 在目标会话自行执行换班（含未携带 --auth）或交接后，
// 将该会话尚待执行的换班指令标为已使用，并返回所有仍关联待处理/未关闭决策的换班指令记录供 Hub 自动关闭（R-470）。
func (s *Store) FulfillRelayAuthsForSession(ctx context.Context, targetSession, handoffRef string, now time.Time) ([]RelayAuth, error) {
	now = now.UTC()
	var list []RelayAuth
	err := s.tx(ctx, func(t *sql.Tx) error {
		if _, err := t.ExecContext(ctx, `UPDATE relay_auths
			SET status = ?, handoff_code = CASE WHEN handoff_code = '' THEN ? ELSE handoff_code END, used_at = ?
			WHERE target_session = ? AND COALESCE(kind, 'relay') = ? AND status IN (?, ?, ?)`,
			RelayAuthUsed, handoffRef, ts(now), targetSession, RelayDirectiveRelay,
			RelayAuthConfirmPending, RelayAuthActive, RelayAuthDeferred); err != nil {
			return err
		}
		rows, err := t.QueryContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths
			WHERE target_session = ? AND (
				(timeout_decision_id <> '' AND EXISTS (SELECT 1 FROM decisions d WHERE d.id = relay_auths.timeout_decision_id AND d.status = ?)) OR
				(confirm_decision_id <> '' AND EXISTS (SELECT 1 FROM decisions d WHERE d.id = relay_auths.confirm_decision_id AND d.status = ?)) OR
				(decision_id <> '' AND EXISTS (SELECT 1 FROM decisions d WHERE d.id = relay_auths.decision_id AND d.status = ?))
			) ORDER BY seq DESC`,
			targetSession, DecPending, DecPending, DecAnswered)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanRelayAuth(rows)
			if err != nil {
				return err
			}
			list = append(list, a)
		}
		return rows.Err()
	})
	return list, err
}

// DeferRelayAuth 记录目标会话因正在执行长任务而延后换班指令（active -> deferred，R-438）。
// ref 为空时自动匹配该会话最新一条有效的 active 换班指令。
func (s *Store) DeferRelayAuth(ctx context.Context, ref, targetSession, reason string, now time.Time) (RelayAuth, error) {
	now = now.UTC()
	var out RelayAuth
	err := s.tx(ctx, func(t *sql.Tx) error {
		var row *sql.Row
		ref = strings.TrimSpace(ref)
		if ref != "" {
			if seq, ok := parseRef(ref, "RA"); ok {
				row = t.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE seq = ?`, seq)
			} else {
				row = t.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE id = ?`, ref)
			}
		} else {
			row = t.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE target_session = ? AND COALESCE(kind, 'relay') = ? AND status = ? AND expires_at > ? ORDER BY seq DESC LIMIT 1`,
				targetSession, RelayDirectiveRelay, RelayAuthActive, ts(now))
		}
		a, err := scanRelayAuth(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if a.Kind != RelayDirectiveRelay {
			return fmt.Errorf("指令 %s 不是换班指令，无法延后", a.Code)
		}
		if a.TargetSession != targetSession {
			return fmt.Errorf("换班指令 %s 不属于当前会话", a.Code)
		}
		if a.Status != RelayAuthActive {
			return fmt.Errorf("换班指令 %s 当前状态为 %s，无法延后", a.Code, a.Status)
		}
		if !a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt) {
			return fmt.Errorf("换班指令 %s 已超时失效", a.Code)
		}
		if _, err := t.ExecContext(ctx, `UPDATE relay_auths SET status = ?, defer_reason = ?, deferred_at = ? WHERE id = ?`,
			RelayAuthDeferred, reason, ts(now), a.ID); err != nil {
			return err
		}
		out, err = scanRelayAuth(t.QueryRowContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE id = ?`, a.ID))
		return err
	})
	return out, err
}

// ExpirePendingRelayAuths 原子扫描并失效超时未执行的 active 换班指令（R-438），供 Hub 执行超时兜底回报或转待处理。
func (s *Store) ExpirePendingRelayAuths(ctx context.Context, now time.Time) ([]RelayAuth, error) {
	now = now.UTC()
	var expired []RelayAuth
	err := s.tx(ctx, func(t *sql.Tx) error {
		rows, err := t.QueryContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths
			WHERE COALESCE(kind, 'relay') = ? AND status = ? AND expires_at <= ? AND COALESCE(timeout_notified_at, '') = '' ORDER BY seq`,
			RelayDirectiveRelay, RelayAuthActive, ts(now))
		if err != nil {
			return err
		}
		for rows.Next() {
			a, err := scanRelayAuth(rows)
			if err != nil {
				rows.Close()
				return err
			}
			expired = append(expired, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(expired) == 0 {
			return nil
		}
		if _, err := t.ExecContext(ctx, `UPDATE relay_auths SET status = ?, timeout_notified_at = ?
			WHERE COALESCE(kind, 'relay') = ? AND status = ? AND expires_at <= ? AND COALESCE(timeout_notified_at, '') = ''`,
			RelayAuthExpired, ts(now), RelayDirectiveRelay, RelayAuthActive, ts(now)); err != nil {
			return err
		}
		for i := range expired {
			expired[i].Status = RelayAuthExpired
			tCopy := now
			expired[i].TimeoutNotifiedAt = &tCopy
		}
		return nil
	})
	return expired, err
}

// SetRelayAuthTimeoutResult 记下超时兜底落点（pm_notified / user_inbox）与对应通知/决策 ID。
func (s *Store) SetRelayAuthTimeoutResult(ctx context.Context, id, outcome, decisionID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE relay_auths SET timeout_outcome = ?, timeout_decision_id = ? WHERE id = ?`, outcome, decisionID, id)
	return err
}

// MarkRelayAuthFulfilledByHandoff 在 Claude/Codex 写交接（handoff_write）或 R-224 交接完成后，将目标会话待执行的换班/交接指令标为已完成。
func (s *Store) MarkRelayAuthFulfilledByHandoff(ctx context.Context, targetSession, handoffRef string, includeRelay bool, now time.Time) ([]RelayAuth, error) {
	now = now.UTC()
	var fulfilled []RelayAuth
	err := s.tx(ctx, func(t *sql.Tx) error {
		q := `SELECT ` + relayAuthCols + ` FROM relay_auths WHERE target_session = ? AND status IN (?, ?) AND COALESCE(kind, 'relay') = ?`
		args := []any{targetSession, RelayAuthActive, RelayAuthDeferred, RelayDirectiveHandoff}
		if includeRelay {
			q = `SELECT ` + relayAuthCols + ` FROM relay_auths WHERE target_session = ? AND status IN (?, ?) AND COALESCE(kind, 'relay') IN (?, ?)`
			args = []any{targetSession, RelayAuthActive, RelayAuthDeferred, RelayDirectiveHandoff, RelayDirectiveRelay}
		}
		rows, err := t.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			a, err := scanRelayAuth(rows)
			if err != nil {
				rows.Close()
				return err
			}
			fulfilled = append(fulfilled, a)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range fulfilled {
			if _, err := t.ExecContext(ctx, `UPDATE relay_auths SET status = ?, handoff_code = CASE WHEN handoff_code = '' THEN ? ELSE handoff_code END, used_at = ? WHERE id = ?`,
				RelayAuthUsed, handoffRef, ts(now), fulfilled[i].ID); err != nil {
				return err
			}
			fulfilled[i].Status = RelayAuthUsed
			if fulfilled[i].HandoffCode == "" {
				fulfilled[i].HandoffCode = handoffRef
			}
			u := now
			fulfilled[i].UsedAt = &u
		}
		return nil
	})
	return fulfilled, err
}

// MarkStopDirectivesDone 在停下中的会话下线后，将其统一指令记录标为已完成（R-244 / R-291）。
func (s *Store) MarkStopDirectivesDone(ctx context.Context, targetSession string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE relay_auths SET status = ?, used_at = ? WHERE target_session = ? AND kind = ? AND status = ?`,
		RelayAuthUsed, ts(now.UTC()), targetSession, RelayDirectiveStop, RelayAuthActive)
	return err
}

// RevokeRelayAuth 撤回一条尚未使用的换班授权。
func (s *Store) RevokeRelayAuth(ctx context.Context, ref string) (RelayAuth, error) {
	a, err := s.GetRelayAuth(ctx, ref)
	if err != nil {
		return a, err
	}
	if a.Status != RelayAuthActive && a.Status != RelayAuthConfirmPending && a.Status != RelayAuthDeferred {
		return a, fmt.Errorf("换班授权 %s 当前状态为 %s，无法撤回", a.Code, a.Status)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE relay_auths SET status = ? WHERE id = ?`, RelayAuthRevoked, a.ID); err != nil {
		return a, err
	}
	return s.GetRelayAuth(ctx, a.ID)
}

// ActiveRelayAuthsForSession 列出目标会话当前仍在有效期内的换班授权。
func (s *Store) ActiveRelayAuthsForSession(ctx context.Context, targetSession string, now time.Time) ([]RelayAuth, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE target_session = ? AND COALESCE(kind, 'relay') = ? AND status = ? AND expires_at > ? ORDER BY seq DESC`,
		targetSession, RelayDirectiveRelay, RelayAuthActive, ts(now.UTC()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelayAuth{}
	for rows.Next() {
		a, err := scanRelayAuth(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ProjectRelayAuths 列出项目在 [since, until) 之间的换班/交接/停下统一指令记录（新的在前），供通讯页时间线展示（R-438 / R-244）。
func (s *Store) ProjectRelayAuths(ctx context.Context, projectID string, since, until time.Time, limit int) ([]RelayAuth, error) {
	if projectID == "" {
		return s.ProjectRelayAuthsIn(ctx, nil, since, until, limit)
	}
	return s.ProjectRelayAuthsIn(ctx, []string{projectID}, since, until, limit)
}

// ProjectRelayAuthsIn 列出指定多个项目（空切片 = 全部项目）在 [since, until) 之间的换班/交接/停下统一指令记录（R-510）。
func (s *Store) ProjectRelayAuthsIn(ctx context.Context, projectIDs []string, since, until time.Time, limit int) ([]RelayAuth, error) {
	q := `SELECT ` + relayAuthCols + ` FROM relay_auths WHERE created_at >= ?`
	args := []any{ts(since.UTC())}
	pids := cleanIDs(projectIDs)
	if len(pids) == 1 {
		q += ` AND project_id = ?`
		args = append(args, pids[0])
	} else if len(pids) > 1 {
		ph, pArgs := inPlaceholders(pids)
		q += ` AND project_id IN (` + ph + `)`
		args = append(args, pArgs...)
	}
	if !until.IsZero() {
		q += ` AND created_at < ?`
		args = append(args, ts(until.UTC()))
	}
	q += ` ORDER BY seq DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelayAuth{}
	for rows.Next() {
		a, err := scanRelayAuth(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RelayAuthsOfSession 列出会话作为目标或发起方的最近指令记录（新的在前，最多 limit 条，R-438）。
func (s *Store) RelayAuthsOfSession(ctx context.Context, key string, limit int) ([]RelayAuth, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+relayAuthCols+` FROM relay_auths WHERE target_session = ? ORDER BY seq DESC LIMIT ?`, key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelayAuth{}
	for rows.Next() {
		a, err := scanRelayAuth(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
