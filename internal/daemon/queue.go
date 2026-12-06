package daemon

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/oklog/ulid/v2"
	_ "modernc.org/sqlite"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// queue 是 daemon 的本地持久队列：断网时缓存事件与送达回执，恢复后按顺序补传（至少一次，Hub 按 ID 幂等）。
type queue struct {
	db *sql.DB
}

func openQueue(path string) (*queue, error) {
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(3000)&_pragma=synchronous(NORMAL)", path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS outbox (id TEXT PRIMARY KEY, kind TEXT NOT NULL, payload TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS delivered (decision_id TEXT NOT NULL, session_key TEXT NOT NULL, time TEXT NOT NULL, PRIMARY KEY (decision_id, session_key));
		CREATE TABLE IF NOT EXISTS agent_calls (seq INTEGER PRIMARY KEY AUTOINCREMENT, session_key TEXT NOT NULL, typ TEXT NOT NULL, descr TEXT NOT NULL, at TEXT NOT NULL);
		-- 会话开出来的后台进程（R-209）：pid + 启动时间认一个进程；agent 是开它的 Agent 进程（“进程号@启动时间”，启动时间不知道时只有进程号）；
		-- source：shell = 扫进程表时在会话的后台 shell 下面看到的，env = 命令环境里的 CLAUDE_PID 认出来的。
		-- ended_at：发现它不在了的时间；同一进程是后台命令（R-208，bg_cmds）时补上准确的结束时间与退出码（知道时）。stop_*：停止记录
		CREATE TABLE IF NOT EXISTS bg_procs (
			pid INTEGER NOT NULL, start TEXT NOT NULL, session_key TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '',
			cwd TEXT NOT NULL DEFAULT '', cmd TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '',
			first_seen TEXT NOT NULL, ended_at TEXT, exit_code INTEGER,
			stop_at TEXT, stop_signal TEXT NOT NULL DEFAULT '', stop_result TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (pid, start));
		-- 资源库待补传的推送（R-351）：payload 是 AssetPush（文件写 sha256，内容在 asset-spool/<sha256>）；
		-- state：queued 等待补传 / failed 被 Hub 拒收（error 是原因，7 天后清掉）
		CREATE TABLE IF NOT EXISTS asset_jobs (id TEXT PRIMARY KEY, payload TEXT NOT NULL, state TEXT NOT NULL, error TEXT NOT NULL DEFAULT '', tries INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL);
		-- 纸鸢开启的托管会话持久化表（R-639 / D-11072 #6）：daemon 重启后按此接回 agy acp 会话与续读 Codex NDJSON 输出。
		CREATE TABLE IF NOT EXISTS managed_sessions (
			session_key TEXT PRIMARY KEY,
			tool TEXT NOT NULL,
			conv_id TEXT NOT NULL,
			pid INTEGER NOT NULL DEFAULT 0,
			proc_start TEXT NOT NULL DEFAULT '',
			cwd TEXT NOT NULL DEFAULT '',
			worktree_path TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT '',
			read_only INTEGER NOT NULL DEFAULT 0,
			log_path TEXT NOT NULL DEFAULT '',
			log_offset INTEGER NOT NULL DEFAULT 0,
			state TEXT NOT NULL DEFAULT 'idle',
			init_prompt TEXT NOT NULL DEFAULT '',
			init_done INTEGER NOT NULL DEFAULT 0,
			restart_count INTEGER NOT NULL DEFAULT 0,
			last_restart_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL
		);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &queue{db: db}, nil
}

func (q *queue) close() error { return q.db.Close() }

// eventEntropy：同一毫秒内单调递增的随机源。上送队列按 ID 排序，Hub 又按事件时间丢弃乱序的旧事件；
// protocol.NewID 每次取全新随机数，同一毫秒生成的两个 ID 先后随机，会把先发生的事件排到后面（R-108）。
var eventEntropy = &ulid.LockedMonotonicReader{MonotonicReader: ulid.Monotonic(rand.Reader, 0)}

// eventID 是上送事件的 ID：按生成先后严格递增（同一进程内），并发安全。
func eventID() string {
	return ulid.MustNew(ulid.Timestamp(time.Now()), eventEntropy).String()
}

func (q *queue) pushEvent(ev protocol.Event) error {
	b, _ := json.Marshal(ev)
	_, err := q.db.Exec(`INSERT OR IGNORE INTO outbox(id, kind, payload) VALUES(?, 'event', ?)`, ev.ID, string(b))
	return err
}

func (q *queue) pushDelivery(d protocol.Delivery) error {
	return q.pushDeliveries([]protocol.Delivery{d})
}

// pushDeliveries 在单个事务内批量写入 outbox 与 delivered（R-448），避免逐条刷盘争用。
func (q *queue) pushDeliveries(ds []protocol.Delivery) error {
	if len(ds) == 0 {
		return nil
	}
	tx, err := q.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	outStmt, err := tx.Prepare(`INSERT OR IGNORE INTO outbox(id, kind, payload) VALUES(?, 'delivered', ?)`)
	if err != nil {
		return err
	}
	defer outStmt.Close()
	delStmt, err := tx.Prepare(`INSERT OR IGNORE INTO delivered(decision_id, session_key, time) VALUES(?, ?, ?)`)
	if err != nil {
		return err
	}
	defer delStmt.Close()
	for _, d := range ds {
		b, _ := json.Marshal(d)
		if _, err := outStmt.Exec("delivered:"+d.DecisionID, string(b)); err != nil {
			return err
		}
		if _, err := delStmt.Exec(d.DecisionID, d.SessionKey, d.Time.Format("2006-01-02T15:04:05.999999999Z07:00")); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// pending 返回待发送的一批消息（按 ID 排序；事件 ID 为 ULID，天然按时间排序）。
func (q *queue) pending(limit int) (events []protocol.Event, deliveries []protocol.Delivery, err error) {
	rows, err := q.db.Query(`SELECT kind, payload FROM outbox ORDER BY id LIMIT ?`, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, payload string
		if err := rows.Scan(&kind, &payload); err != nil {
			return nil, nil, err
		}
		switch kind {
		case "event":
			var ev protocol.Event
			if json.Unmarshal([]byte(payload), &ev) == nil {
				events = append(events, ev)
			}
		case "delivered":
			var d protocol.Delivery
			if json.Unmarshal([]byte(payload), &d) == nil {
				deliveries = append(deliveries, d)
			}
		}
	}
	return events, deliveries, rows.Err()
}

func (q *queue) ack(ids []string) error {
	for _, id := range ids {
		if _, err := q.db.Exec(`DELETE FROM outbox WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (q *queue) size() int {
	var n int
	_ = q.db.QueryRow(`SELECT COUNT(*) FROM outbox`).Scan(&n)
	return n
}

// wasDelivered 判断本机是否已向该会话注入过某决策（Hub 回执到达前防止重复注入）。
func (q *queue) wasDelivered(decisionID, sessionKey string) bool {
	var n int
	_ = q.db.QueryRow(`SELECT COUNT(*) FROM delivered WHERE decision_id = ? AND session_key = ?`, decisionID, sessionKey).Scan(&n)
	return n > 0
}

// forgetDelivered 清除本机注入记录（Hub 重新置为待接收时，例如用户改答或手动重发）。
func (q *queue) forgetDelivered(decisionID string) {
	_, _ = q.db.Exec(`DELETE FROM delivered WHERE decision_id = ?`, decisionID)
}

// 待配对的子代理调用（R-203）：PreToolUse(Agent) 记下 description，等 SubagentStart 配对；落盘后 daemon 重启也不丢。
type agentCallRow struct {
	seq int64
	agentCall
}

func (q *queue) agentCallsAdd(key string, c agentCall) {
	_, _ = q.db.Exec(`INSERT INTO agent_calls(session_key, typ, descr, at) VALUES(?, ?, ?, ?)`, key, c.typ, c.desc, c.at.UTC().Format(time.RFC3339Nano))
}

func (q *queue) agentCallsLoad(key string) []agentCallRow {
	rows, err := q.db.Query(`SELECT seq, typ, descr, at FROM agent_calls WHERE session_key = ? ORDER BY seq`, key)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []agentCallRow
	for rows.Next() {
		var r agentCallRow
		var at string
		if rows.Scan(&r.seq, &r.typ, &r.desc, &at) == nil {
			r.at, _ = time.Parse(time.RFC3339Nano, at)
			out = append(out, r)
		}
	}
	return out
}

func (q *queue) agentCallDel(seq int64) {
	_, _ = q.db.Exec(`DELETE FROM agent_calls WHERE seq = ?`, seq)
}

func (q *queue) agentCallsClear(key string) {
	_, _ = q.db.Exec(`DELETE FROM agent_calls WHERE session_key = ?`, key)
}

// procRec 是 daemon.db 里记下的一个会话后台进程（R-209）。
type procRec struct {
	pid                         int
	start, key, agent, cwd, cmd string
	source                      string
}

func (r procRec) id() string { return procID(r.pid, r.start) }

func procID(pid int, start string) string { return fmt.Sprint(pid) + "@" + start }

// procsAdd 记下新见到的后台进程（已记过的不动）。
func (q *queue) procsAdd(now time.Time, rs []procRec) {
	for _, r := range rs {
		_, _ = q.db.Exec(`INSERT OR IGNORE INTO bg_procs(pid, start, session_key, agent, cwd, cmd, source, first_seen) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			r.pid, r.start, r.key, r.agent, r.cwd, r.cmd, r.source, now.UTC().Format(time.RFC3339))
	}
}

// procsLive 返回还没发现结束的记录，键是“进程号@启动时间”。
func (q *queue) procsLive() map[string]procRec {
	rows, err := q.db.Query(`SELECT pid, start, session_key, agent, cwd, cmd, source FROM bg_procs WHERE ended_at IS NULL`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]procRec{}
	for rows.Next() {
		var r procRec
		if rows.Scan(&r.pid, &r.start, &r.key, &r.agent, &r.cwd, &r.cmd, &r.source) == nil {
			out[r.id()] = r
		}
	}
	return out
}

// procsEnded 标记这些进程已不在（大致时间；是后台命令的由 R-208 补准），并清掉一周前结束的记录。
func (q *queue) procsEnded(now time.Time, ids []procRec) {
	at := now.UTC().Format(time.RFC3339)
	for _, r := range ids {
		_, _ = q.db.Exec(`UPDATE bg_procs SET ended_at = ? WHERE pid = ? AND start = ? AND ended_at IS NULL`, at, r.pid, r.start)
	}
	_, _ = q.db.Exec(`DELETE FROM bg_procs WHERE ended_at IS NOT NULL AND ended_at < ?`, now.Add(-7*24*time.Hour).UTC().Format(time.RFC3339))
}

// procStopped 把一次停止的信号与结果写进记录。
func (q *queue) procStopped(now time.Time, pid int, start, signal, result string) {
	_, _ = q.db.Exec(`UPDATE bg_procs SET stop_at = ?, stop_signal = ?, stop_result = ? WHERE pid = ? AND start = ?`, now.UTC().Format(time.RFC3339), signal, result, pid, start)
}

// managedSessionRec 是 daemon.db 里持久化的纸鸢开启会话记录（R-639）。
type managedSessionRec struct {
	SessionKey    string
	Tool          string
	ConvID        string
	PID           int
	ProcStart     string
	Cwd           string
	WorktreePath  string
	Role          string
	Model         string
	Mode          string
	ReadOnly      bool
	LogPath       string
	LogOffset     int64
	State         string // starting | running | parked | idle | interrupted_by_restart | ended
	InitPrompt    string
	InitDone      bool
	RestartCount  int
	LastRestartAt time.Time
	UpdatedAt     time.Time
}

func (q *queue) managedUpsert(r managedSessionRec) error {
	ro := 0
	if r.ReadOnly {
		ro = 1
	}
	id := 0
	if r.InitDone {
		id = 1
	}
	lastRestart := ""
	if !r.LastRestartAt.IsZero() {
		lastRestart = r.LastRestartAt.UTC().Format(time.RFC3339Nano)
	}
	upd := r.UpdatedAt
	if upd.IsZero() {
		upd = time.Now()
	}
	_, err := q.db.Exec(`
		INSERT INTO managed_sessions(
			session_key, tool, conv_id, pid, proc_start, cwd, worktree_path, role, model, mode, read_only,
			log_path, log_offset, state, init_prompt, init_done, restart_count, last_restart_at, updated_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_key) DO UPDATE SET
			tool = excluded.tool,
			conv_id = excluded.conv_id,
			pid = excluded.pid,
			proc_start = excluded.proc_start,
			cwd = excluded.cwd,
			worktree_path = excluded.worktree_path,
			role = excluded.role,
			model = excluded.model,
			mode = excluded.mode,
			read_only = excluded.read_only,
			log_path = excluded.log_path,
			log_offset = excluded.log_offset,
			state = excluded.state,
			init_prompt = excluded.init_prompt,
			init_done = excluded.init_done,
			restart_count = excluded.restart_count,
			last_restart_at = excluded.last_restart_at,
			updated_at = excluded.updated_at`,
		r.SessionKey, r.Tool, r.ConvID, r.PID, r.ProcStart, r.Cwd, r.WorktreePath, r.Role, r.Model, r.Mode, ro,
		r.LogPath, r.LogOffset, r.State, r.InitPrompt, id, r.RestartCount, lastRestart, upd.UTC().Format(time.RFC3339Nano))
	return err
}

func (q *queue) managedUpdateState(sessionKey, state string, initDone bool, resetRestarts bool) {
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if resetRestarts {
		_, _ = q.db.Exec(`UPDATE managed_sessions SET state = ?, init_done = CASE WHEN ? THEN 1 ELSE init_done END, restart_count = 0, updated_at = ? WHERE session_key = ?`,
			state, initDone, nowStr, sessionKey)
		return
	}
	_, _ = q.db.Exec(`UPDATE managed_sessions SET state = ?, init_done = CASE WHEN ? THEN 1 ELSE init_done END, updated_at = ? WHERE session_key = ?`,
		state, initDone, nowStr, sessionKey)
}

func (q *queue) managedRecordRestart(sessionKey string, count int, at time.Time, state string) {
	_, _ = q.db.Exec(`UPDATE managed_sessions SET restart_count = ?, last_restart_at = ?, state = ?, updated_at = ? WHERE session_key = ?`,
		count, at.UTC().Format(time.RFC3339Nano), state, time.Now().UTC().Format(time.RFC3339Nano), sessionKey)
}

func (q *queue) managedUpdateCodexOffset(sessionKey string, offset int64, state string) {
	_, _ = q.db.Exec(`UPDATE managed_sessions SET log_offset = ?, state = ?, updated_at = ? WHERE session_key = ?`,
		offset, state, time.Now().UTC().Format(time.RFC3339Nano), sessionKey)
}

func (q *queue) managedMarkEnded(sessionKey string) {
	_, _ = q.db.Exec(`UPDATE managed_sessions SET state = 'ended', updated_at = ? WHERE session_key = ?`,
		time.Now().UTC().Format(time.RFC3339Nano), sessionKey)
}

func (q *queue) managedListActive() []managedSessionRec {
	rows, err := q.db.Query(`
		SELECT session_key, tool, conv_id, pid, proc_start, cwd, worktree_path, role, model, mode, read_only,
		       log_path, log_offset, state, init_prompt, init_done, restart_count, last_restart_at, updated_at
		FROM managed_sessions
		WHERE state <> 'ended'
		ORDER BY updated_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []managedSessionRec
	for rows.Next() {
		var r managedSessionRec
		var ro, id int
		var lr, upd string
		if rows.Scan(&r.SessionKey, &r.Tool, &r.ConvID, &r.PID, &r.ProcStart, &r.Cwd, &r.WorktreePath, &r.Role, &r.Model, &r.Mode, &ro,
			&r.LogPath, &r.LogOffset, &r.State, &r.InitPrompt, &id, &r.RestartCount, &lr, &upd) == nil {
			r.ReadOnly = ro != 0
			r.InitDone = id != 0
			if lr != "" {
				r.LastRestartAt, _ = time.Parse(time.RFC3339Nano, lr)
			}
			if upd != "" {
				r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, upd)
			}
			out = append(out, r)
		}
	}
	return out
}

func (q *queue) managedGet(sessionKey string) (managedSessionRec, bool) {
	var r managedSessionRec
	var ro, id int
	var lr, upd string
	err := q.db.QueryRow(`
		SELECT session_key, tool, conv_id, pid, proc_start, cwd, worktree_path, role, model, mode, read_only,
		       log_path, log_offset, state, init_prompt, init_done, restart_count, last_restart_at, updated_at
		FROM managed_sessions
		WHERE session_key = ?`, sessionKey).Scan(
		&r.SessionKey, &r.Tool, &r.ConvID, &r.PID, &r.ProcStart, &r.Cwd, &r.WorktreePath, &r.Role, &r.Model, &r.Mode, &ro,
		&r.LogPath, &r.LogOffset, &r.State, &r.InitPrompt, &id, &r.RestartCount, &lr, &upd)
	if err != nil {
		return r, false
	}
	r.ReadOnly = ro != 0
	r.InitDone = id != 0
	if lr != "" {
		r.LastRestartAt, _ = time.Parse(time.RFC3339Nano, lr)
	}
	if upd != "" {
		r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, upd)
	}
	return r, true
}
