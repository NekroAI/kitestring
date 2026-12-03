package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// Space 是用于聚合多个协同项目的工作空间（R-510），与旧的 Workspace（通知分组）独立。
// 一个项目可以同时属于多个工作空间。
type Space struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	ProjectIDs  []string  `json:"project_ids"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// cleanIDs 去掉空串与重复项，保持顺序。
func cleanIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// inPlaceholders 构造 SQL IN (?, ?, ...) 占位符及参数切片。
func inPlaceholders(ids []string) (string, []any) {
	ph := "?" + strings.Repeat(", ?", len(ids)-1)
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return ph, args
}

// ListSpaces 列出全部工作空间及其包含的项目 ID（按 sort_order、added_at 排序）。
func (s *Store) ListSpaces(ctx context.Context) ([]Space, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, description, created_at, updated_at FROM spaces ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	out := []Space{}
	idx := map[string]int{}
	for rows.Next() {
		var sp Space
		var created, updated string
		if err := rows.Scan(&sp.ID, &sp.Name, &sp.Description, &created, &updated); err != nil {
			rows.Close()
			return nil, err
		}
		sp.ProjectIDs = []string{}
		sp.CreatedAt = parseTS(created)
		sp.UpdatedAt = parseTS(updated)
		idx[sp.ID] = len(out)
		out = append(out, sp)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	if len(out) == 0 {
		return out, nil
	}
	mrows, err := s.db.QueryContext(ctx, `SELECT space_id, project_id FROM space_projects ORDER BY sort_order, added_at`)
	if err != nil {
		return nil, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var sid, pid string
		if err := mrows.Scan(&sid, &pid); err != nil {
			return nil, err
		}
		if i, ok := idx[sid]; ok {
			out[i].ProjectIDs = append(out[i].ProjectIDs, pid)
		}
	}
	return out, mrows.Err()
}

// GetSpace 按 ID 读取工作空间及其成员项目。
func (s *Store) GetSpace(ctx context.Context, id string) (Space, error) {
	var sp Space
	var created, updated string
	err := s.db.QueryRowContext(ctx, `SELECT id, name, description, created_at, updated_at FROM spaces WHERE id = ?`, id).
		Scan(&sp.ID, &sp.Name, &sp.Description, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return sp, ErrNotFound
	}
	if err != nil {
		return sp, err
	}
	sp.ProjectIDs = []string{}
	sp.CreatedAt = parseTS(created)
	sp.UpdatedAt = parseTS(updated)
	rows, err := s.db.QueryContext(ctx, `SELECT project_id FROM space_projects WHERE space_id = ? ORDER BY sort_order, added_at`, id)
	if err != nil {
		return sp, err
	}
	defer rows.Close()
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return sp, err
		}
		sp.ProjectIDs = append(sp.ProjectIDs, pid)
	}
	return sp, rows.Err()
}

// CreateSpace 新建工作空间并写入初始项目列表。
func (s *Store) CreateSpace(ctx context.Context, name, desc string, projectIDs []string) (Space, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Space{}, errors.New("工作空间名称不能为空")
	}
	nowTime := time.Now()
	sp := Space{
		ID:          protocol.NewID(),
		Name:        name,
		Description: strings.TrimSpace(desc),
		ProjectIDs:  []string{},
		CreatedAt:   nowTime,
		UpdatedAt:   nowTime,
	}
	pids := cleanIDs(projectIDs)
	err := s.tx(ctx, func(t *sql.Tx) error {
		tsNow := ts(nowTime)
		if _, err := t.ExecContext(ctx, `INSERT INTO spaces(id, name, description, created_at, updated_at) VALUES(?, ?, ?, ?, ?)`, sp.ID, sp.Name, sp.Description, tsNow, tsNow); err != nil {
			return err
		}
		for i, pid := range pids {
			var exists int
			if err := t.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE id = ?`, pid).Scan(&exists); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return err
			}
			if _, err := t.ExecContext(ctx, `INSERT OR IGNORE INTO space_projects(space_id, project_id, sort_order, added_at) VALUES(?, ?, ?, ?)`, sp.ID, pid, i, tsNow); err != nil {
				return err
			}
			sp.ProjectIDs = append(sp.ProjectIDs, pid)
		}
		return nil
	})
	return sp, err
}

// UpdateSpace 更新工作空间名称与描述；当 replaceProjects 为 true 时同步替换成员项目列表。
func (s *Store) UpdateSpace(ctx context.Context, id, name, desc string, projectIDs []string, replaceProjects bool) (Space, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Space{}, errors.New("工作空间名称不能为空")
	}
	nowTime := time.Now()
	err := s.tx(ctx, func(t *sql.Tx) error {
		tsNow := ts(nowTime)
		res, err := t.ExecContext(ctx, `UPDATE spaces SET name = ?, description = ?, updated_at = ? WHERE id = ?`, name, strings.TrimSpace(desc), tsNow, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if replaceProjects {
			if _, err := t.ExecContext(ctx, `DELETE FROM space_projects WHERE space_id = ?`, id); err != nil {
				return err
			}
			for i, pid := range cleanIDs(projectIDs) {
				var exists int
				if err := t.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE id = ?`, pid).Scan(&exists); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						continue
					}
					return err
				}
				if _, err := t.ExecContext(ctx, `INSERT OR IGNORE INTO space_projects(space_id, project_id, sort_order, added_at) VALUES(?, ?, ?, ?)`, id, pid, i, tsNow); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return Space{}, err
	}
	return s.GetSpace(ctx, id)
}

// DeleteSpace 删除工作空间（外键级联清理 space_projects，不影响项目本身）。
func (s *Store) DeleteSpace(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM spaces WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddSpaceProject 将项目加入工作空间（幂等）。
func (s *Store) AddSpaceProject(ctx context.Context, spaceID, projectID string) (Space, error) {
	err := s.tx(ctx, func(t *sql.Tx) error {
		var ok int
		if err := t.QueryRowContext(ctx, `SELECT 1 FROM spaces WHERE id = ?`, spaceID).Scan(&ok); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := t.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE id = ?`, projectID).Scan(&ok); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var maxOrder int
		_ = t.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), -1) FROM space_projects WHERE space_id = ?`, spaceID).Scan(&maxOrder)
		tsNow := ts(time.Now())
		if _, err := t.ExecContext(ctx, `INSERT OR IGNORE INTO space_projects(space_id, project_id, sort_order, added_at) VALUES(?, ?, ?, ?)`, spaceID, projectID, maxOrder+1, tsNow); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `UPDATE spaces SET updated_at = ? WHERE id = ?`, tsNow, spaceID)
		return err
	})
	if err != nil {
		return Space{}, err
	}
	return s.GetSpace(ctx, spaceID)
}

// RemoveSpaceProject 从工作空间移除项目。
func (s *Store) RemoveSpaceProject(ctx context.Context, spaceID, projectID string) (Space, error) {
	err := s.tx(ctx, func(t *sql.Tx) error {
		var ok int
		if err := t.QueryRowContext(ctx, `SELECT 1 FROM spaces WHERE id = ?`, spaceID).Scan(&ok); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := t.ExecContext(ctx, `DELETE FROM space_projects WHERE space_id = ? AND project_id = ?`, spaceID, projectID); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, `UPDATE spaces SET updated_at = ? WHERE id = ?`, ts(time.Now()), spaceID)
		return err
	})
	if err != nil {
		return Space{}, err
	}
	return s.GetSpace(ctx, spaceID)
}
