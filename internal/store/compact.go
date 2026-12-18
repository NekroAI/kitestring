package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// CompactRequest 是 Hub 持久化的一条按申请压缩上下文记录（R-904）。
type CompactRequest struct {
	RequestID               string     `json:"request_id"`
	SessionKey              string     `json:"session_key"`
	DeviceID                string     `json:"device_id"`
	ProjectID               string     `json:"project_id"`
	Instance                string     `json:"instance"`
	ApplyTurn               int        `json:"apply_turn"`
	Status                  string     `json:"status"`
	Source                  string     `json:"source"`
	Focus                   string     `json:"focus,omitempty"`
	KeepFiles               []string   `json:"keep_files,omitempty"`
	NextStep                string     `json:"next_step,omitempty"`
	BaseCheckpointStep      int        `json:"base_checkpoint_step"`
	BaseMaxStep             int        `json:"base_max_step"`
	ConfirmedCheckpointStep int        `json:"confirmed_checkpoint_step"`
	ExemptionArmed          bool       `json:"exemption_armed"`
	CompactionCounted       bool       `json:"compaction_counted"`
	Reason                  string     `json:"reason,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	AcceptedAt              *time.Time `json:"accepted_at,omitempty"`
	StartedAt               *time.Time `json:"started_at,omitempty"`
	ConfirmedAt             *time.Time `json:"confirmed_at,omitempty"`
	RecoveredAt             *time.Time `json:"recovered_at,omitempty"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

// View 转换为暴露给会话详情与工作台的只读摘要。
func (r CompactRequest) View() protocol.CompactRequestView {
	return protocol.CompactRequestView{
		RequestID:               r.RequestID,
		Status:                  r.Status,
		Source:                  r.Source,
		ApplyTurn:               r.ApplyTurn,
		BaseCheckpointStep:      r.BaseCheckpointStep,
		ConfirmedCheckpointStep: r.ConfirmedCheckpointStep,
		Reason:                  r.Reason,
		CreatedAt:               r.CreatedAt,
		StartedAt:               r.StartedAt,
		ConfirmedAt:             r.ConfirmedAt,
		RecoveredAt:             r.RecoveredAt,
		UpdatedAt:               r.UpdatedAt,
	}
}

const compactReqCols = `request_id, session_key, device_id, project_id, instance, apply_turn, status, source,
	focus, keep_files, next_step, base_checkpoint_step, base_max_step, confirmed_checkpoint_step,
	exemption_armed, compaction_counted, reason, created_at, accepted_at, started_at, confirmed_at, recovered_at, updated_at`

func scanCompactRequest(row interface{ Scan(...any) error }) (CompactRequest, error) {
	var r CompactRequest
	var keepJSON, created, accepted, started, confirmed, recovered, updated string
	var armed, counted int
	err := row.Scan(
		&r.RequestID, &r.SessionKey, &r.DeviceID, &r.ProjectID, &r.Instance, &r.ApplyTurn, &r.Status, &r.Source,
		&r.Focus, &keepJSON, &r.NextStep, &r.BaseCheckpointStep, &r.BaseMaxStep, &r.ConfirmedCheckpointStep,
		&armed, &counted, &r.Reason, &created, &accepted, &started, &confirmed, &recovered, &updated,
	)
	if err != nil {
		return r, err
	}
	if keepJSON != "" && keepJSON != "[]" {
		_ = json.Unmarshal([]byte(keepJSON), &r.KeepFiles)
	}
	r.ExemptionArmed = armed != 0
	r.CompactionCounted = counted != 0
	r.CreatedAt = parseTS(created)
	r.AcceptedAt = optTS(accepted)
	r.StartedAt = optTS(started)
	r.ConfirmedAt = optTS(confirmed)
	r.RecoveredAt = optTS(recovered)
	r.UpdatedAt = parseTS(updated)
	return r, nil
}

// CreateCompactRequest 持久化一条新压缩申请（调用方须先完成去重核对）。
func (s *Store) CreateCompactRequest(ctx context.Context, r CompactRequest) (CompactRequest, error) {
	if r.RequestID == "" {
		r.RequestID = protocol.NewID()
	}
	if r.Status == "" {
		r.Status = protocol.CompactRequested
	}
	if r.Source == "" {
		r.Source = protocol.CompactSourceAgent
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = r.CreatedAt
	}
	if r.BaseCheckpointStep == 0 && r.BaseMaxStep == 0 {
		r.BaseCheckpointStep = -1
		r.BaseMaxStep = -1
	}
	if r.ConfirmedCheckpointStep == 0 {
		r.ConfirmedCheckpointStep = -1
	}
	keepJSON := "[]"
	if len(r.KeepFiles) > 0 {
		if b, err := json.Marshal(r.KeepFiles); err == nil {
			keepJSON = string(b)
		}
	}
	armed, counted := 0, 0
	if r.ExemptionArmed {
		armed = 1
	}
	if r.CompactionCounted {
		counted = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO compact_requests(`+compactReqCols+`)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RequestID, r.SessionKey, r.DeviceID, r.ProjectID, r.Instance, r.ApplyTurn, r.Status, r.Source,
		r.Focus, keepJSON, r.NextStep, r.BaseCheckpointStep, r.BaseMaxStep, r.ConfirmedCheckpointStep,
		armed, counted, r.Reason, ts(r.CreatedAt), optTSStr(r.AcceptedAt), optTSStr(r.StartedAt),
		optTSStr(r.ConfirmedAt), optTSStr(r.RecoveredAt), ts(r.UpdatedAt))
	return r, err
}

func optTSStr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return ts(*t)
}

// GetCompactRequest 按 request_id 读取一条压缩请求。
func (s *Store) GetCompactRequest(ctx context.Context, requestID string) (CompactRequest, error) {
	r, err := scanCompactRequest(s.db.QueryRowContext(ctx, `SELECT `+compactReqCols+` FROM compact_requests WHERE request_id = ?`, requestID))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// ActiveCompactRequest 返回指定会话当前未进入终态的最新压缩请求；没有时返回 ErrNotFound。
func (s *Store) ActiveCompactRequest(ctx context.Context, sessionKey string) (CompactRequest, error) {
	r, err := scanCompactRequest(s.db.QueryRowContext(ctx, `
		SELECT `+compactReqCols+` FROM compact_requests
		WHERE session_key = ? AND status IN ('requested', 'waiting_idle', 'running', 'confirmed')
		ORDER BY created_at DESC LIMIT 1`, sessionKey))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// LatestCompactRequest 返回指定会话最近一条压缩请求（含终态）；没有时返回 ErrNotFound。
func (s *Store) LatestCompactRequest(ctx context.Context, sessionKey string) (CompactRequest, error) {
	r, err := scanCompactRequest(s.db.QueryRowContext(ctx, `
		SELECT `+compactReqCols+` FROM compact_requests
		WHERE session_key = ?
		ORDER BY created_at DESC LIMIT 1`, sessionKey))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// LatestCompactRequestsBySession 批量查询一组会话的最新压缩请求（供会话列表动态填充）。
func (s *Store) LatestCompactRequestsBySession(ctx context.Context, keys []string) (map[string]CompactRequest, error) {
	out := map[string]CompactRequest{}
	if len(keys) == 0 {
		return out, nil
	}
	ph := make([]string, len(keys))
	args := make([]any, len(keys))
	for i, k := range keys {
		ph[i] = "?"
		args[i] = k
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+compactReqCols+` FROM compact_requests
		WHERE session_key IN (`+strings.Join(ph, ",")+`)
		ORDER BY created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanCompactRequest(rows)
		if err != nil {
			return nil, err
		}
		if _, exists := out[r.SessionKey]; !exists {
			out[r.SessionKey] = r
		}
	}
	return out, rows.Err()
}

// ListActiveCompactRequests 列出所有未终态的压缩请求（重启对账、超时巡查与取消用）。
func (s *Store) ListActiveCompactRequests(ctx context.Context) ([]CompactRequest, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+compactReqCols+` FROM compact_requests
		WHERE status IN ('requested', 'waiting_idle', 'running', 'confirmed')
		ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CompactRequest
	for rows.Next() {
		r, err := scanCompactRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpdateCompactRequest 整体写回一条压缩请求的最新状态（调用方按状态机约束更新字段）。
func (s *Store) UpdateCompactRequest(ctx context.Context, r CompactRequest) error {
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = time.Now().UTC()
	}
	armed, counted := 0, 0
	if r.ExemptionArmed {
		armed = 1
	}
	if r.CompactionCounted {
		counted = 1
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE compact_requests SET
			instance = ?, status = ?, source = ?,
			base_checkpoint_step = ?, base_max_step = ?, confirmed_checkpoint_step = ?,
			exemption_armed = ?, compaction_counted = ?, reason = ?,
			accepted_at = ?, started_at = ?, confirmed_at = ?, recovered_at = ?, updated_at = ?
		WHERE request_id = ?`,
		r.Instance, r.Status, r.Source,
		r.BaseCheckpointStep, r.BaseMaxStep, r.ConfirmedCheckpointStep,
		armed, counted, r.Reason,
		optTSStr(r.AcceptedAt), optTSStr(r.StartedAt), optTSStr(r.ConfirmedAt), optTSStr(r.RecoveredAt), ts(r.UpdatedAt),
		r.RequestID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
