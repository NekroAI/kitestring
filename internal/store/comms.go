package store

import (
	"context"
	"sort"
	"time"
)

// 通讯页（R-249 P5）：网页上只读地看会话之间的团队消息（kind = tell）。

// ProjectTells 列出项目里 [since, until) 之间的团队消息，新的在前；until 为零值表示到现在。
func (s *Store) ProjectTells(ctx context.Context, projectID string, since, until time.Time, limit int) ([]Decision, error) {
	if projectID == "" {
		return s.ProjectTellsIn(ctx, nil, since, until, limit)
	}
	return s.ProjectTellsIn(ctx, []string{projectID}, since, until, limit)
}

// ProjectTellsIn 列出指定多个项目（空切片 = 全部项目）在 [since, until) 之间的团队消息，新的在前（R-510）。
func (s *Store) ProjectTellsIn(ctx context.Context, projectIDs []string, since, until time.Time, limit int) ([]Decision, error) {
	q := decSelect + ` WHERE x.kind = ? AND x.created_at >= ?`
	args := []any{KindTell, ts(since)}
	pids := cleanIDs(projectIDs)
	if len(pids) == 1 {
		q += ` AND x.project_id = ?`
		args = append(args, pids[0])
	} else if len(pids) > 1 {
		ph, pArgs := inPlaceholders(pids)
		q += ` AND x.project_id IN (` + ph + `)`
		args = append(args, pArgs...)
	}
	if !until.IsZero() {
		q += ` AND x.created_at < ?`
		args = append(args, ts(until))
	}
	q += ` ORDER BY x.seq DESC LIMIT ?`
	args = append(args, limit)
	return s.queryDecs(ctx, q, args...)
}

// UnsentTells 列出还没送达、也没关闭的团队消息（新的在前）；projectID 为空时列所有项目。
// 是「待送达」还是「无法送达」由调用方按收件会话的记录推。
func (s *Store) UnsentTells(ctx context.Context, projectID string, limit int) ([]Decision, error) {
	if projectID == "" {
		return s.UnsentTellsIn(ctx, nil, limit)
	}
	return s.UnsentTellsIn(ctx, []string{projectID}, limit)
}

// UnsentTellsIn 列出指定多个项目（空切片 = 全部项目）尚未送达且未关闭的团队消息（R-510）。
func (s *Store) UnsentTellsIn(ctx context.Context, projectIDs []string, limit int) ([]Decision, error) {
	q := decSelect + ` WHERE x.kind = ? AND x.status NOT IN (?, ?)`
	args := []any{KindTell, DecDelivered, DecClosed}
	pids := cleanIDs(projectIDs)
	if len(pids) == 1 {
		q += ` AND x.project_id = ?`
		args = append(args, pids[0])
	} else if len(pids) > 1 {
		ph, pArgs := inPlaceholders(pids)
		q += ` AND x.project_id IN (` + ph + `)`
		args = append(args, pArgs...)
	}
	q += ` ORDER BY x.seq DESC LIMIT ?`
	args = append(args, limit)
	return s.queryDecs(ctx, q, args...)
}

// WaitingTellCounts 批量统计各会话当前待送达的团队消息数（不含只告知 fyi=1，R-430）。
func (s *Store) WaitingTellCounts(ctx context.Context, keys []string) (map[string]int, error) {
	out := map[string]int{}
	seen := map[string]bool{}
	var want []string
	for _, k := range keys {
		if k != "" && !seen[k] {
			seen[k] = true
			want = append(want, k)
		}
	}
	if len(want) == 0 {
		return out, nil
	}
	err := eachChunk(want, func(ph string, args []any) error {
		q := `SELECT session_key, COUNT(*) FROM decisions WHERE kind = ? AND status NOT IN (?, ?) AND fyi = 0 AND session_key IN (` + ph + `) GROUP BY session_key`
		allArgs := append([]any{KindTell, DecDelivered, DecClosed}, args...)
		rows, err := s.db.QueryContext(ctx, q, allArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				return err
			}
			out[k] = n
		}
		return rows.Err()
	})
	return out, err
}

// DecisionCodes 把决策 / 团队消息 ID 换成编号（团队消息 M-x，其余 D-x），查不到的不出现在结果里。
func (s *Store) DecisionCodes(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	seen := map[string]bool{}
	var want []string
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			want = append(want, id)
		}
	}
	// 一次查回来，不逐个查（R-382）
	err := eachChunk(want, func(ph string, args []any) error {
		rows, err := s.db.QueryContext(ctx, `SELECT id, seq, kind FROM decisions WHERE id IN (`+ph+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, kind string
			var seq int
			if err := rows.Scan(&id, &seq, &kind); err != nil {
				return err
			}
			out[id] = decCodeFor(kind, seq)
		}
		return rows.Err()
	})
	return out, err
}

// TellReplies 列出回复 ids 中任意一条团队消息的后续团队消息（R-424），按编号升序。
func (s *Store) TellReplies(ctx context.Context, ids []string) ([]Decision, error) {
	seen := map[string]bool{}
	var want []string
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return []Decision{}, nil
	}
	out := []Decision{}
	err := eachChunk(want, func(ph string, args []any) error {
		q := decSelect + ` WHERE x.kind = ? AND x.reply_to IN (` + ph + `) ORDER BY x.seq`
		allArgs := append([]any{KindTell}, args...)
		got, err := s.queryDecs(ctx, q, allArgs...)
		if err != nil {
			return err
		}
		out = append(out, got...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		si, _ := parseDecRef(out[i].Code)
		sj, _ := parseDecRef(out[j].Code)
		if si != sj {
			return si < sj
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}
