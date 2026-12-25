package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 推进受阻告警类型与状态（R-642 / R-643）。
const (
	AlertStorage = "storage" // 附件目录不可读 / 不可用等系统级受阻
	AlertNoPM    = "no_pm"   // 项目无在线主调度（有待推进需求，或主调度身份被异常变更/清除）
	AlertIdlePM  = "idle_pm" // 项目有在线主调度，但待开始需求长时间未指派
	AlertNoAide  = "no_aide" // 项目无在线主助理（主助理身份被异常变更/清除，或会话结束超宽限且有需求）
	AlertStuck   = "stuck"   // 会话长时间空闲或上下文超限，且主调度不在或叫不醒（R-665）

	AlertActive    = "active"
	AlertResolved  = "resolved"
	AlertDismissed = "dismissed"
)

// StallAlert 是一条推进受阻告警（进工作台「待处理」并首次推送；恢复后标为 resolved 自动消失，手动忽略后标为 dismissed）。
type StallAlert struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind" enum:"storage,no_pm,idle_pm,no_aide,stuck" doc:"受阻类型：storage 附件目录不可用 / no_pm 无在线主调度 / idle_pm 待开始需求未指派 / no_aide 无在线主助理 / stuck 会话或项目无进展、上下文超限（R-665、R-679）"`
	DedupKey    string     `json:"dedup_key" doc:"同一次受阻的去重键"`
	ProjectID   string     `json:"project_id,omitempty" doc:"所属项目 ID；系统级受阻为空"`
	ProjectName string     `json:"project_name,omitempty" doc:"所属项目名；系统级受阻为空"`
	Title       string     `json:"title" doc:"卡片与抽屉标题"`
	Summary     string     `json:"summary" doc:"卡片副行说明"`
	Detail      string     `json:"detail,omitempty" doc:"抽屉内详细说明"`
	ActionHint  string     `json:"action_hint,omitempty" doc:"处理步骤说明"`
	ReqCodes    []string   `json:"req_codes,omitempty" doc:"受阻等待推进的需求编号"`
	SessionKey  string     `json:"session_key,omitempty" doc:"卡住的会话（stuck，R-665）"`
	Status      string     `json:"status" enum:"active,resolved,dismissed" doc:"告警状态"`
	NotifiedAt  *time.Time `json:"notified_at,omitempty" doc:"首次推送时间"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ResolvedAt  *time.Time `json:"resolved_at,omitempty"`
}

func parseOptTS(s string) *time.Time {
	if s == "" {
		return nil
	}
	t := parseTS(s)
	if t.IsZero() {
		return nil
	}
	return &t
}

func scanStallAlert(scan func(...any) error) (StallAlert, error) {
	var a StallAlert
	var reqJSON, notified, created, updated, resolved string
	if err := scan(
		&a.ID, &a.Kind, &a.DedupKey, &a.ProjectID, &a.ProjectName,
		&a.Title, &a.Summary, &a.Detail, &a.ActionHint, &reqJSON,
		&a.Status, &notified, &created, &updated, &resolved, &a.SessionKey,
	); err != nil {
		return a, err
	}
	if reqJSON != "" && reqJSON != "[]" {
		_ = json.Unmarshal([]byte(reqJSON), &a.ReqCodes)
	}
	if a.ReqCodes == nil {
		a.ReqCodes = []string{}
	}
	a.NotifiedAt = parseOptTS(notified)
	a.CreatedAt = parseTS(created)
	a.UpdatedAt = parseTS(updated)
	a.ResolvedAt = parseOptTS(resolved)
	return a, nil
}

const stallAlertSelect = `
SELECT a.id, a.kind, a.dedup_key, a.project_id, COALESCE(p.name, ''),
       a.title, a.summary, a.detail, a.action_hint, a.req_codes,
       a.status, a.notified_at, a.created_at, a.updated_at, a.resolved_at, a.session_key
FROM stall_alerts a
LEFT JOIN projects p ON p.id = a.project_id`

// GetAlert 按 ID 查告警（不限状态）；不存在返回 ErrNotFound。
func (s *Store) GetAlert(ctx context.Context, id string) (StallAlert, error) {
	row := s.db.QueryRowContext(ctx, stallAlertSelect+` WHERE a.id = ? LIMIT 1`, id)
	a, err := scanStallAlert(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// GetActiveAlertByKey 按去重键查当前生效中的告警；不存在返回 ErrNotFound。
func (s *Store) GetActiveAlertByKey(ctx context.Context, dedupKey string) (StallAlert, error) {
	row := s.db.QueryRowContext(ctx, stallAlertSelect+` WHERE a.dedup_key = ? AND a.status = ? ORDER BY a.created_at DESC LIMIT 1`, dedupKey, AlertActive)
	a, err := scanStallAlert(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// getOpenAlertByKey 按去重键查尚未恢复（active 或 dismissed）的告警。
func (s *Store) getOpenAlertByKey(ctx context.Context, dedupKey string) (StallAlert, error) {
	row := s.db.QueryRowContext(ctx, stallAlertSelect+` WHERE a.dedup_key = ? AND a.status IN (?, ?) ORDER BY a.created_at DESC LIMIT 1`, dedupKey, AlertActive, AlertDismissed)
	a, err := scanStallAlert(row.Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// ListActiveAlerts 返回所有当前生效中的推进受阻告警（按出现时间升序）。
func (s *Store) ListActiveAlerts(ctx context.Context) ([]StallAlert, error) {
	rows, err := s.db.QueryContext(ctx, stallAlertSelect+` WHERE a.status = ? ORDER BY a.created_at ASC`, AlertActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StallAlert{}
	for rows.Next() {
		a, err := scanStallAlert(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListDismissedAlerts 返回尚未恢复但已被用户手动忽略的告警，供巡查在条件恢复后清理为 resolved。
func (s *Store) ListDismissedAlerts(ctx context.Context) ([]StallAlert, error) {
	rows, err := s.db.QueryContext(ctx, stallAlertSelect+` WHERE a.status = ? ORDER BY a.created_at ASC`, AlertDismissed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StallAlert{}
	for rows.Next() {
		a, err := scanStallAlert(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpsertActiveAlert 创建或更新同一 dedup_key 下生效中的告警，保持 created_at 与 notified_at 不变。
// 若同一次受阻已被用户手动忽略（status = dismissed）且尚未恢复，则保持忽略状态不重复弹出。
// created 表示本次新建，changed 表示内容有变化（含新建）。
func (s *Store) UpsertActiveAlert(ctx context.Context, in StallAlert, now time.Time) (StallAlert, bool, bool, error) {
	if now.IsZero() {
		now = time.Now()
	}
	codes := in.ReqCodes
	if codes == nil {
		codes = []string{}
	}
	reqBytes, _ := json.Marshal(codes)
	reqJSON := string(reqBytes)

	cur, err := s.getOpenAlertByKey(ctx, in.DedupKey)
	if err == nil {
		if cur.Status == AlertDismissed {
			return cur, false, false, nil
		}
		same := cur.Kind == in.Kind &&
			cur.ProjectID == in.ProjectID &&
			cur.Title == in.Title &&
			cur.Summary == in.Summary &&
			cur.Detail == in.Detail &&
			cur.ActionHint == in.ActionHint &&
			cur.SessionKey == in.SessionKey &&
			slices.Equal(cur.ReqCodes, codes)
		if same {
			return cur, false, false, nil
		}
		nowStr := ts(now)
		_, err = s.db.ExecContext(ctx,
			`UPDATE stall_alerts SET kind = ?, project_id = ?, title = ?, summary = ?, detail = ?, action_hint = ?, req_codes = ?, session_key = ?, updated_at = ? WHERE id = ?`,
			in.Kind, in.ProjectID, in.Title, in.Summary, in.Detail, in.ActionHint, reqJSON, in.SessionKey, nowStr, cur.ID,
		)
		if err != nil {
			return cur, false, false, err
		}
		cur.Kind = in.Kind
		cur.ProjectID = in.ProjectID
		cur.Title = in.Title
		cur.Summary = in.Summary
		cur.Detail = in.Detail
		cur.ActionHint = in.ActionHint
		cur.SessionKey = in.SessionKey
		cur.ReqCodes = append([]string(nil), codes...)
		cur.UpdatedAt = now.UTC()
		return cur, false, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return StallAlert{}, false, false, err
	}

	id := protocol.NewID()
	nowStr := ts(now)
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO stall_alerts(id, kind, dedup_key, project_id, title, summary, detail, action_hint, req_codes, status, notified_at, created_at, updated_at, resolved_at, session_key)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, '', ?)`,
		id, in.Kind, in.DedupKey, in.ProjectID, in.Title, in.Summary, in.Detail, in.ActionHint, reqJSON, AlertActive, nowStr, nowStr, in.SessionKey,
	)
	if err != nil {
		return StallAlert{}, false, false, err
	}
	created, err := s.GetActiveAlertByKey(ctx, in.DedupKey)
	if err != nil {
		return StallAlert{
			ID: id, Kind: in.Kind, DedupKey: in.DedupKey, ProjectID: in.ProjectID,
			Title: in.Title, Summary: in.Summary, Detail: in.Detail, ActionHint: in.ActionHint, SessionKey: in.SessionKey,
			ReqCodes: codes, Status: AlertActive, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
		}, true, true, nil
	}
	return created, true, true, nil
}

// MarkAlertNotified 原子标记告警已推送；仅当原本未推送时返回 true，确保同一次受阻只推送一次。
func (s *Store) MarkAlertNotified(ctx context.Context, id string, at time.Time) (bool, error) {
	if at.IsZero() {
		at = time.Now()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE stall_alerts SET notified_at = ? WHERE id = ? AND notified_at = '' AND status = ?`, ts(at), id, AlertActive)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DismissAlert 将单条生效中的告警标为已忽略；若原本生效且本次成功忽略返回 true。
// 幂等：若该告警已恢复或已忽略，返回 (alert, false, nil)；ID 不存在返回 ErrNotFound。
func (s *Store) DismissAlert(ctx context.Context, id string, at time.Time) (StallAlert, bool, error) {
	cur, err := s.GetAlert(ctx, id)
	if err != nil {
		return StallAlert{}, false, err
	}
	if cur.Status != AlertActive {
		return cur, false, nil
	}
	if at.IsZero() {
		at = time.Now()
	}
	nowStr := ts(at)
	res, err := s.db.ExecContext(ctx, `UPDATE stall_alerts SET status = ?, resolved_at = ?, updated_at = ? WHERE id = ? AND status = ?`, AlertDismissed, nowStr, nowStr, id, AlertActive)
	if err != nil {
		return cur, false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		cur.Status = AlertDismissed
		t := at.UTC()
		cur.ResolvedAt = &t
		cur.UpdatedAt = t
	}
	return cur, n > 0, nil
}

// ResolveAlertByKey 将 dedup_key 下生效中或已忽略的告警标为已恢复；仅当有生效中的告警被消除时返回 true。
func (s *Store) ResolveAlertByKey(ctx context.Context, dedupKey string, at time.Time) (bool, error) {
	if at.IsZero() {
		at = time.Now()
	}
	nowStr := ts(at)
	res, err := s.db.ExecContext(ctx, `UPDATE stall_alerts SET status = ?, resolved_at = ?, updated_at = ? WHERE dedup_key = ? AND status = ?`, AlertResolved, nowStr, nowStr, dedupKey, AlertActive)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if _, err := s.db.ExecContext(ctx, `UPDATE stall_alerts SET status = ?, resolved_at = ?, updated_at = ? WHERE dedup_key = ? AND status = ?`, AlertResolved, nowStr, nowStr, dedupKey, AlertDismissed); err != nil {
		return n > 0, err
	}
	return n > 0, nil
}
