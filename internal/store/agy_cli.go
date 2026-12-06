package store

import (
	"context"
	"database/sql"
	"time"
)

// agy 命令行同一时间只跑一个对话（R-597）：同一进程（device_id + instance）里出现新对话，说明旧的已被换掉。
// 以下几个函数只认 tool=agy 且 client=cli、非后台占位、未结束、instance 非空的记录，其他工具 / 客户端不受影响。
// 同一会话还在别的终端开着（prev_instance 非空）时不动，避免把仍在另一个进程里跑的会话收掉。
const agyCLILiveWhere = `tool = 'agy' AND LOWER(TRIM(client)) = 'cli' AND background = 0 AND state <> ? AND instance <> '' AND prev_instance = ''`

// endSessionAt 把会话标为已结束，清待命 / 多终端 / 保活 / 待结束标记，口径与 MarkSessionEnded 一致，结束时间用 endedAt。
func (s *Store) endSessionAt(ctx context.Context, key string, endedAt, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET
		state = ?, state_detail = '', wait_kind = '', approval_inferred = 0, state_since = ?,
		ended_at = CASE WHEN ended_at IS NULL OR ended_at = '' THEN ? ELSE ended_at END,
		parked = 0, parked_until = '', prev_instance = '', subagents = 0, tasks = '[]',
		keep_online_until = NULL, relay_exempt_until = NULL, relay_exempt_reason = '', relay_exempt_by = '',
		kill_after_stop = 0, kill_close_terminal = 0, kill_bg_tasks = 0
		WHERE key = ? AND state <> ?`, StateEnded, ts(now), ts(endedAt), key, StateEnded)
	return err
}

func (s *Store) agyCLIKeysOnInstance(ctx context.Context, deviceID, instance, exceptKey string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM sessions WHERE device_id = ? AND instance = ? AND key <> ? AND `+agyCLILiveWhere,
		deviceID, instance, exceptKey, StateEnded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// HasOtherLiveAgyCLI 判断同一进程里是否还有别的未结束 agy 命令行会话（R-597）。
func (s *Store) HasOtherLiveAgyCLI(ctx context.Context, deviceID, instance, exceptKey string) (bool, error) {
	if deviceID == "" || instance == "" {
		return false, nil
	}
	keys, err := s.agyCLIKeysOnInstance(ctx, deviceID, instance, exceptKey)
	return len(keys) > 0, err
}

// EndSupersededAgyCLI 在 keepKey 这个 agy 命令行会话接手进程 instance 时，把同一进程里其他未结束的 agy 命令行会话标为已结束（R-597），
// 结束时间记为接手时刻 at。返回被结束会话结束前的记录，供调用方推送和发告知。
func (s *Store) EndSupersededAgyCLI(ctx context.Context, deviceID, instance, keepKey string, at time.Time) ([]Session, error) {
	if deviceID == "" || instance == "" || keepKey == "" {
		return nil, nil
	}
	keys, err := s.agyCLIKeysOnInstance(ctx, deviceID, instance, keepKey)
	if err != nil || len(keys) == 0 {
		return nil, err
	}
	var out []Session
	now := time.Now().UTC()
	for _, k := range keys {
		old, err := s.GetSession(ctx, k)
		if err != nil {
			return out, err
		}
		if err := s.endSessionAt(ctx, k, at, now); err != nil {
			return out, err
		}
		out = append(out, old)
	}
	return out, nil
}

// EndStaleAgyCLISessions 收掉历史上堆在同一 agy 命令行进程里的旧会话（R-597）：每组（device_id + instance）只留最近活跃的一条，
// 其余标为已结束，结束时间取其最后活跃时间。不靠一次性标记，每次启动都按同一规则跑，重复跑结果不变。返回被结束的会话键。
func (s *Store) EndStaleAgyCLISessions(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, device_id, instance, last_active_at FROM sessions WHERE `+agyCLILiveWhere, StateEnded)
	if err != nil {
		return nil, err
	}
	type row struct {
		key    string
		active time.Time
	}
	groups := map[string][]row{}
	var order []string
	for rows.Next() {
		var key, dev, inst string
		var active sql.NullString
		if err := rows.Scan(&key, &dev, &inst, &active); err != nil {
			rows.Close()
			return nil, err
		}
		g := dev + "|" + inst
		if _, ok := groups[g]; !ok {
			order = append(order, g)
		}
		groups[g] = append(groups[g], row{key: key, active: parseTS(active.String)})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var ended []string
	now := time.Now().UTC()
	for _, g := range order {
		list := groups[g]
		if len(list) < 2 {
			continue
		}
		keep := 0
		for i, r := range list {
			if r.active.After(list[keep].active) || (r.active.Equal(list[keep].active) && r.key > list[keep].key) {
				keep = i
			}
		}
		for i, r := range list {
			if i == keep {
				continue
			}
			at := r.active
			if at.IsZero() {
				at = now
			}
			if err := s.endSessionAt(ctx, r.key, at, now); err != nil {
				return ended, err
			}
			ended = append(ended, r.key)
		}
	}
	return ended, nil
}
