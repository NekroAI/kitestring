package store

import (
	"context"
	"time"
)

// 会话卡住的类型（R-665）：纸鸢提醒时记在会话上，会话恢复后清空，同一次卡住只提醒一次。
const (
	StuckIdle    = "idle"    // 长时间空闲：空闲且未待命超过项目设置的时长
	StuckContext = "context" // 上下文超限：上下文超过所用模型的上限
	// StuckSilent 运行中无活动（R-714）：会话显示运行中，却连续 20 分钟没有任何事件；stuck_at 记最后一个事件的时间（无活动的起点）。
	// 只标出、不改会话状态，一有新事件就清空。
	StuckSilent = "silent"
)

// StuckIdleDefault 是项目未设置时的长时间空闲提醒时长（R-665，主助理裁定 15 分钟）。
const StuckIdleDefault = 15 * time.Minute

// StuckIdleLimit 返回项目的长时间空闲提醒时长；0 按默认 15 分钟。
func (p Project) StuckIdleLimit() time.Duration {
	if p.StuckIdleMinutes > 0 {
		return time.Duration(p.StuckIdleMinutes) * time.Minute
	}
	return StuckIdleDefault
}

// SetSessionStuck 记下会话这一次卡住的类型与提醒时间（R-665）。
func (s *Store) SetSessionStuck(ctx context.Context, key, kind string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET stuck_kind = ?, stuck_at = ? WHERE key = ?`, kind, ts(at.UTC()), key)
	return err
}

// ClearSessionStuck 清除会话的卡住记录（R-665）；原本有记录时返回 true。
func (s *Store) ClearSessionStuck(ctx context.Context, key string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET stuck_kind = '', stuck_at = '' WHERE key = ? AND stuck_kind <> ''`, key)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// StuckSessionKeys 列出当前有卡住记录的会话键（R-665），供巡查清理已结束、失联或不再需要盯的会话。
func (s *Store) StuckSessionKeys(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM sessions WHERE stuck_kind <> ''`)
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
