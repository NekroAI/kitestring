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
		-- 待送网页消息的在途领取幂等令牌（R-905）：发起 Claim 前落盘，响应丢失或进程重启后凭同一 token 安全重领，写入 delivered 时同事务删除。
		CREATE TABLE IF NOT EXISTS pending_claims (
			decision_id TEXT NOT NULL,
			session_key TEXT NOT NULL,
			claim_token TEXT NOT NULL,
			created_at  TEXT NOT NULL,
			PRIMARY KEY (decision_id, session_key)
		);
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
		);
		-- Codex 原生队列唤醒持久化记录（R-902）：daemon 重启后仍可按 wake_id + session_key 核对匹配的 UserPromptSubmit，
		-- 防止重连重发、乱序覆盖或漏确认。绝不存消息正文或凭据。
		CREATE TABLE IF NOT EXISTS codex_queue_wakes (
			wake_id      TEXT PRIMARY KEY,
			session_key  TEXT NOT NULL,
			session_id   TEXT NOT NULL,
			decision_ids TEXT NOT NULL DEFAULT '[]',
			status       TEXT NOT NULL,
			queue_id     TEXT NOT NULL DEFAULT '',
			turn_id      TEXT NOT NULL DEFAULT '',
			reason       TEXT NOT NULL DEFAULT '',
			created_at   TEXT NOT NULL,
			queued_at    TEXT NOT NULL DEFAULT '',
			updated_at   TEXT NOT NULL,
			expires_at   TEXT NOT NULL,
			acked        INTEGER NOT NULL DEFAULT 0,
			acked_status TEXT NOT NULL DEFAULT ''
		);
		CREATE INDEX IF NOT EXISTS idx_codex_queue_wakes_session ON codex_queue_wakes(session_key, status);
		-- 托管 agy ACP 按申请压缩上下文持久化记录（R-904）：daemon 重启后可按 request_id / 实例 / 检查点基线对账，不重发不漏报。
		CREATE TABLE IF NOT EXISTS compact_requests (
			request_id                TEXT PRIMARY KEY,
			session_key               TEXT NOT NULL,
			instance                  TEXT NOT NULL DEFAULT '',
			apply_turn                INTEGER NOT NULL DEFAULT 0,
			status                    TEXT NOT NULL,
			source                    TEXT NOT NULL DEFAULT 'agent',
			focus                     TEXT NOT NULL DEFAULT '',
			keep_files                TEXT NOT NULL DEFAULT '[]',
			next_step                 TEXT NOT NULL DEFAULT '',
			base_checkpoint_step      INTEGER NOT NULL DEFAULT -1,
			base_max_step             INTEGER NOT NULL DEFAULT -1,
			confirmed_checkpoint_step INTEGER NOT NULL DEFAULT -1,
			exemption_armed           INTEGER NOT NULL DEFAULT 0,
			exemption_consumed        INTEGER NOT NULL DEFAULT 0,
			reason                    TEXT NOT NULL DEFAULT '',
			created_at                TEXT NOT NULL,
			started_at                TEXT NOT NULL DEFAULT '',
			confirmed_at              TEXT NOT NULL DEFAULT '',
			updated_at                TEXT NOT NULL,
			wait_deadline             TEXT NOT NULL DEFAULT '',
			acked_status              TEXT NOT NULL DEFAULT ''
		);
		CREATE INDEX IF NOT EXISTS idx_compact_requests_session ON compact_requests(session_key, status);
		-- 压缩与恢复期间暂缓发送的普通网页消息持久化队列（R-904）：按到达顺序释放，重启不丢失。
		CREATE TABLE IF NOT EXISTS compact_paused_prompts (
			seq         INTEGER PRIMARY KEY AUTOINCREMENT,
			req_id      TEXT NOT NULL UNIQUE,
			session_key TEXT NOT NULL,
			decision_id TEXT NOT NULL DEFAULT '',
			payload     TEXT NOT NULL,
			created_at  TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_compact_paused_session ON compact_paused_prompts(session_key, seq);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	// 兼容旧 daemon.db：为 codex_queue_wakes 补 acked_status 列并回填已确认记录，防止迟到旧 ACK 误确认新状态。
	var hasAckedStatus int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('codex_queue_wakes') WHERE name = 'acked_status'`).Scan(&hasAckedStatus); err == nil && hasAckedStatus == 0 {
		if _, err := db.Exec(`ALTER TABLE codex_queue_wakes ADD COLUMN acked_status TEXT NOT NULL DEFAULT ''`); err != nil {
			db.Close()
			return nil, err
		}
		_, _ = db.Exec(`UPDATE codex_queue_wakes SET acked_status = status WHERE acked = 1 AND acked_status = ''`)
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
	claimStmt, err := tx.Prepare(`DELETE FROM pending_claims WHERE decision_id = ? AND session_key = ?`)
	if err != nil {
		return err
	}
	defer claimStmt.Close()
	for _, d := range ds {
		b, _ := json.Marshal(d)
		if _, err := outStmt.Exec("delivered:"+d.DecisionID, string(b)); err != nil {
			return err
		}
		if _, err := delStmt.Exec(d.DecisionID, d.SessionKey, d.Time.Format("2006-01-02T15:04:05.999999999Z07:00")); err != nil {
			return err
		}
		if _, err := claimStmt.Exec(d.DecisionID, d.SessionKey); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// pendingClaimGetOrCreate 为一次网页消息领取返回持久化幂等令牌；若已有未清理的在途令牌则复用，确保响应丢失或重启后能安全重领。
func (q *queue) pendingClaimGetOrCreate(decisionID, sessionKey string) (string, error) {
	var tok string
	err := q.db.QueryRow(`SELECT claim_token FROM pending_claims WHERE decision_id = ? AND session_key = ?`, decisionID, sessionKey).Scan(&tok)
	if err == nil && tok != "" {
		return tok, nil
	}
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	tok = protocol.NewID()
	_, err = q.db.Exec(`INSERT OR IGNORE INTO pending_claims(decision_id, session_key, claim_token, created_at) VALUES(?, ?, ?, ?)`,
		decisionID, sessionKey, tok, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return "", err
	}
	err = q.db.QueryRow(`SELECT claim_token FROM pending_claims WHERE decision_id = ? AND session_key = ?`, decisionID, sessionKey).Scan(&tok)
	return tok, err
}

func (q *queue) pendingClaimDelete(decisionID, sessionKey string) {
	_, _ = q.db.Exec(`DELETE FROM pending_claims WHERE decision_id = ? AND session_key = ?`, decisionID, sessionKey)
}

// pendingClaimsPrune 清理已被 Hub 移除（撤回/关闭）或已确认送达的在途领取令牌。
func (q *queue) pendingClaimsPrune(keepPending map[string]bool) {
	rows, err := q.db.Query(`SELECT decision_id, session_key FROM pending_claims`)
	if err != nil {
		return
	}
	type pair struct{ id, key string }
	var drop []pair
	for rows.Next() {
		var p pair
		if rows.Scan(&p.id, &p.key) == nil {
			if !keepPending[p.id] {
				drop = append(drop, p)
			}
		}
	}
	rows.Close()
	for _, p := range drop {
		_, _ = q.db.Exec(`DELETE FROM pending_claims WHERE decision_id = ? AND session_key = ?`, p.id, p.key)
	}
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

func (q *queue) managedUpdateModel(sessionKey, model string) {
	if sessionKey == "" || model == "" {
		return
	}
	_, _ = q.db.Exec(`UPDATE managed_sessions SET model = ?, updated_at = ? WHERE session_key = ?`,
		model, time.Now().UTC().Format(time.RFC3339Nano), sessionKey)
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

// codexQueueWakeRec 是 daemon.db 里持久化的单次 Codex 原生队列唤醒记录（R-902）。
type codexQueueWakeRec struct {
	WakeID      string
	SessionKey  string
	SessionID   string
	DecisionIDs []string
	Status      string // running_cmd | queued | confirmed | failed | busy | skipped | expired
	QueueID     string
	TurnID      string
	Reason      string
	CreatedAt   time.Time
	QueuedAt    time.Time
	UpdatedAt   time.Time
	ExpiresAt   time.Time
	Acked       bool
	AckedStatus string
}

func scanCodexQueueWakeRaw(row interface{ Scan(...any) error }) (codexQueueWakeRec, string, error) {
	var r codexQueueWakeRec
	var decJSON, created, queued, updated, expires string
	var acked int
	err := row.Scan(&r.WakeID, &r.SessionKey, &r.SessionID, &decJSON, &r.Status, &r.QueueID, &r.TurnID, &r.Reason, &created, &queued, &updated, &expires, &acked, &r.AckedStatus)
	if err != nil {
		return r, "", err
	}
	_ = json.Unmarshal([]byte(decJSON), &r.DecisionIDs)
	r.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if queued != "" {
		r.QueuedAt, _ = time.Parse(time.RFC3339Nano, queued)
	}
	r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	r.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expires)
	r.Acked = acked != 0
	return r, expires, nil
}

func scanCodexQueueWake(row interface{ Scan(...any) error }) (codexQueueWakeRec, error) {
	r, _, err := scanCodexQueueWakeRaw(row)
	return r, err
}

const codexQueueWakeCols = `wake_id, session_key, session_id, decision_ids, status, queue_id, turn_id, reason, created_at, queued_at, updated_at, expires_at, acked, acked_status`

func (q *queue) codexQueueWakeGet(wakeID string) (codexQueueWakeRec, bool) {
	r, err := scanCodexQueueWake(q.db.QueryRow(`SELECT `+codexQueueWakeCols+` FROM codex_queue_wakes WHERE wake_id = ?`, wakeID))
	return r, err == nil
}

func (q *queue) codexQueueWakeInsertIfAbsent(r codexQueueWakeRec) (inserted bool, err error) {
	decJSON, _ := json.Marshal(r.DecisionIDs)
	queued := ""
	if !r.QueuedAt.IsZero() {
		queued = r.QueuedAt.UTC().Format(time.RFC3339Nano)
	}
	acked := 0
	ackedStatus := r.AckedStatus
	if r.Acked {
		acked = 1
		if ackedStatus == "" {
			ackedStatus = r.Status
		}
	}
	res, err := q.db.Exec(`INSERT OR IGNORE INTO codex_queue_wakes(`+codexQueueWakeCols+`) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.WakeID, r.SessionKey, r.SessionID, string(decJSON), r.Status, r.QueueID, r.TurnID, r.Reason,
		r.CreatedAt.UTC().Format(time.RFC3339Nano), queued, r.UpdatedAt.UTC().Format(time.RFC3339Nano), r.ExpiresAt.UTC().Format(time.RFC3339Nano), acked, ackedStatus)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// codexQueueWakeActive 返回会话当前进行中（running_cmd 或 queued）且未过期的唤醒记录。
func (q *queue) codexQueueWakeActive(sessionKey string, now time.Time) (codexQueueWakeRec, bool) {
	rows, err := q.db.Query(`SELECT `+codexQueueWakeCols+` FROM codex_queue_wakes WHERE session_key = ? AND status IN ('running_cmd', 'queued') ORDER BY created_at DESC`, sessionKey)
	if err != nil {
		return codexQueueWakeRec{}, false
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanCodexQueueWake(rows)
		if err != nil {
			continue
		}
		if now.Before(r.ExpiresAt) {
			return r, true
		}
	}
	return codexQueueWakeRec{}, false
}

// codexQueueWakeSetQueued 在记录仍为 running_cmd 时写入 queued（已被 UserPromptSubmit 抢先确认的不覆盖）。
func (q *queue) codexQueueWakeSetQueued(wakeID, queueID, reason string, now, expires time.Time) (bool, error) {
	res, err := q.db.Exec(`UPDATE codex_queue_wakes SET status = 'queued', queue_id = ?, reason = ?, queued_at = ?, updated_at = ?, expires_at = ?, acked = 0, acked_status = ''
		WHERE wake_id = ? AND status = 'running_cmd'`,
		queueID, reason, now.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano), expires.UTC().Format(time.RFC3339Nano), wakeID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// codexQueueWakeSetTerminal 在记录仍未确认时写入终态（failed / busy / skipped）。已 confirmed 永不回退。
func (q *queue) codexQueueWakeSetTerminal(wakeID, status, reason string, now time.Time) (bool, error) {
	res, err := q.db.Exec(`UPDATE codex_queue_wakes SET status = ?, reason = ?, updated_at = ?, acked = 0, acked_status = ''
		WHERE wake_id = ? AND status IN ('running_cmd', 'queued')`,
		status, reason, now.UTC().Format(time.RFC3339Nano), wakeID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// codexQueueWakeConfirm 原子确认一次唤醒：只接受同一会话下尚未确认的记录（允许 running_cmd / queued，亦允许迟到的 expired 收口）。
func (q *queue) codexQueueWakeConfirm(wakeID, sessionKey, turnID string, now time.Time) (bool, error) {
	res, err := q.db.Exec(`UPDATE codex_queue_wakes SET status = 'confirmed', turn_id = ?, reason = '', updated_at = ?, acked = 0, acked_status = ''
		WHERE wake_id = ? AND session_key = ? AND status IN ('running_cmd', 'queued', 'expired')`,
		turnID, now.UTC().Format(time.RFC3339Nano), wakeID, sessionKey)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// codexQueueWakeExtend 在用户插话轮次结束时顺延仍在等待出队的唤醒过期时间（不超过硬上限 maxAt）。
func (q *queue) codexQueueWakeExtend(sessionKey string, newExpires, maxAt, now time.Time) {
	rows, err := q.db.Query(`SELECT `+codexQueueWakeCols+` FROM codex_queue_wakes WHERE session_key = ? AND status = 'queued'`, sessionKey)
	if err != nil {
		return
	}
	var list []codexQueueWakeRec
	for rows.Next() {
		if r, err := scanCodexQueueWake(rows); err == nil {
			list = append(list, r)
		}
	}
	rows.Close()
	for _, r := range list {
		capAt := r.CreatedAt.Add(30 * time.Minute)
		if !maxAt.IsZero() && maxAt.Before(capAt) {
			capAt = maxAt
		}
		exp := newExpires
		if exp.After(capAt) {
			exp = capAt
		}
		if exp.After(r.ExpiresAt) {
			_, _ = q.db.Exec(`UPDATE codex_queue_wakes SET expires_at = ?, updated_at = ? WHERE wake_id = ? AND status = 'queued'`,
				exp.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano), r.WakeID)
		}
	}
}

// codexQueueWakeExpireDue 找出并标记所有已过期的 queued/running_cmd 记录（不含正在跑其它轮次的会话，由调用方过滤）。
// 先读出候选并立即关闭 rows 释放唯一 SQLite 连接，再调用 skipSession，避免与持有 d.mu 的 DB 读写形成反向锁死锁；
// 条件更新同时核对当前状态与原 expires_at，防止误过期在检查期间已被顺延或已确认的记录。
func (q *queue) codexQueueWakeExpireDue(now time.Time, skipSession func(string) bool) []codexQueueWakeRec {
	rows, err := q.db.Query(`SELECT `+codexQueueWakeCols+` FROM codex_queue_wakes WHERE status IN ('running_cmd', 'queued')`)
	if err != nil {
		return nil
	}
	type candidate struct {
		rec        codexQueueWakeRec
		expiresRaw string
	}
	var cands []candidate
	for rows.Next() {
		r, expiresRaw, err := scanCodexQueueWakeRaw(rows)
		if err != nil {
			continue
		}
		if !now.Before(r.ExpiresAt) {
			cands = append(cands, candidate{rec: r, expiresRaw: expiresRaw})
		}
	}
	rows.Close()

	var expired []codexQueueWakeRec
	for _, c := range cands {
		if skipSession != nil && skipSession(c.rec.SessionKey) {
			continue
		}
		res, err := q.db.Exec(`UPDATE codex_queue_wakes SET status = 'expired', reason = '等待新一轮超时，尚未确认开始', updated_at = ?, acked = 0, acked_status = ''
			WHERE wake_id = ? AND status = ? AND expires_at = ?`,
			now.UTC().Format(time.RFC3339Nano), c.rec.WakeID, c.rec.Status, c.expiresRaw)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				r := c.rec
				r.Status = protocol.CodexWakeExpired
				r.Reason = "等待新一轮超时，尚未确认开始"
				r.UpdatedAt = now
				r.Acked = false
				r.AckedStatus = ""
				expired = append(expired, r)
			}
		}
	}
	// 顺手清理超过 7 天的已确认/已过期旧记录
	_, _ = q.db.Exec(`DELETE FROM codex_queue_wakes WHERE acked = 1 AND acked_status = status AND updated_at < ?`, now.Add(-7*24*time.Hour).UTC().Format(time.RFC3339Nano))
	return expired
}

// codexQueueWakeUnacked 返回尚未收到 Hub 对当前状态确认的唤醒结果，用于重连补传。
func (q *queue) codexQueueWakeUnacked() []codexQueueWakeRec {
	rows, err := q.db.Query(`SELECT `+codexQueueWakeCols+` FROM codex_queue_wakes WHERE (acked = 0 OR acked_status <> status) AND status <> 'running_cmd' ORDER BY updated_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []codexQueueWakeRec
	for rows.Next() {
		if r, err := scanCodexQueueWake(rows); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// codexQueueWakeAck 按 wake_id:status 精确确认当前状态；对不含状态的旧协议回执，仅通过 resolveLegacyStatus 匹配已发送状态，
// 防止迟到的 queued 回执把已推进到 confirmed 的记录错误标为已确认。
func (q *queue) codexQueueWakeAck(ids []string) {
	q.codexQueueWakeAckWithResolver(ids, nil)
}

func (q *queue) codexQueueWakeAckWithResolver(ids []string, resolveLegacyStatus func(wakeID string) (string, bool)) {
	for _, raw := range ids {
		if wakeID, st, ok := cutCompactAckKey(raw); ok {
			_, _ = q.db.Exec(`UPDATE codex_queue_wakes SET acked = 1, acked_status = ? WHERE wake_id = ? AND status = ? AND status <> 'running_cmd'`,
				st, wakeID, st)
			continue
		}
		if resolveLegacyStatus != nil {
			if st, ok := resolveLegacyStatus(raw); ok && st != "" && st != "running_cmd" {
				_, _ = q.db.Exec(`UPDATE codex_queue_wakes SET acked = 1, acked_status = ? WHERE wake_id = ? AND status = ? AND status <> 'running_cmd'`,
					st, raw, st)
			}
		}
	}
}

// compactReqRec 是 daemon.db 里持久化的单条受控压缩申请（R-904）。
type compactReqRec struct {
	RequestID               string
	SessionKey              string
	Instance                string
	ApplyTurn               int
	Status                  string
	Source                  string
	Focus                   string
	KeepFiles               []string
	NextStep                string
	BaseCheckpointStep      int
	BaseMaxStep             int
	ConfirmedCheckpointStep int
	ExemptionArmed          bool
	ExemptionConsumed       bool
	Reason                  string
	CreatedAt               time.Time
	StartedAt               time.Time
	ConfirmedAt             time.Time
	UpdatedAt               time.Time
	WaitDeadline            time.Time
	AckedStatus             string
}

const compactReqQueueCols = `request_id, session_key, instance, apply_turn, status, source, focus, keep_files, next_step,
	base_checkpoint_step, base_max_step, confirmed_checkpoint_step, exemption_armed, exemption_consumed, reason,
	created_at, started_at, confirmed_at, updated_at, wait_deadline, acked_status`

func scanDaemonCompactReq(row interface{ Scan(...any) error }) (compactReqRec, error) {
	var r compactReqRec
	var keepJSON, created, started, confirmed, updated, waitDL string
	var armed, consumed int
	err := row.Scan(
		&r.RequestID, &r.SessionKey, &r.Instance, &r.ApplyTurn, &r.Status, &r.Source, &r.Focus, &keepJSON, &r.NextStep,
		&r.BaseCheckpointStep, &r.BaseMaxStep, &r.ConfirmedCheckpointStep, &armed, &consumed, &r.Reason,
		&created, &started, &confirmed, &updated, &waitDL, &r.AckedStatus,
	)
	if err != nil {
		return r, err
	}
	if keepJSON != "" && keepJSON != "[]" {
		_ = json.Unmarshal([]byte(keepJSON), &r.KeepFiles)
	}
	r.ExemptionArmed = armed != 0
	r.ExemptionConsumed = consumed != 0
	r.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if started != "" {
		r.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
	}
	if confirmed != "" {
		r.ConfirmedAt, _ = time.Parse(time.RFC3339Nano, confirmed)
	}
	r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	if waitDL != "" {
		r.WaitDeadline, _ = time.Parse(time.RFC3339Nano, waitDL)
	}
	return r, nil
}

func formatTimeOpt(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (q *queue) compactUpsert(r compactReqRec) error {
	keepJSON := "[]"
	if len(r.KeepFiles) > 0 {
		if b, err := json.Marshal(r.KeepFiles); err == nil {
			keepJSON = string(b)
		}
	}
	armed, consumed := 0, 0
	if r.ExemptionArmed {
		armed = 1
	}
	if r.ExemptionConsumed {
		consumed = 1
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = time.Now().UTC()
	}
	_, err := q.db.Exec(`
		INSERT INTO compact_requests(`+compactReqQueueCols+`)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(request_id) DO UPDATE SET
			instance = excluded.instance,
			status = excluded.status,
			source = excluded.source,
			base_checkpoint_step = excluded.base_checkpoint_step,
			base_max_step = excluded.base_max_step,
			confirmed_checkpoint_step = excluded.confirmed_checkpoint_step,
			exemption_armed = excluded.exemption_armed,
			exemption_consumed = excluded.exemption_consumed,
			reason = excluded.reason,
			started_at = excluded.started_at,
			confirmed_at = excluded.confirmed_at,
			updated_at = excluded.updated_at,
			wait_deadline = excluded.wait_deadline,
			acked_status = CASE WHEN compact_requests.status = excluded.status THEN compact_requests.acked_status ELSE excluded.acked_status END`,
		r.RequestID, r.SessionKey, r.Instance, r.ApplyTurn, r.Status, r.Source, r.Focus, keepJSON, r.NextStep,
		r.BaseCheckpointStep, r.BaseMaxStep, r.ConfirmedCheckpointStep, armed, consumed, r.Reason,
		formatTimeOpt(r.CreatedAt), formatTimeOpt(r.StartedAt), formatTimeOpt(r.ConfirmedAt),
		formatTimeOpt(r.UpdatedAt), formatTimeOpt(r.WaitDeadline), r.AckedStatus)
	return err
}

func (q *queue) compactGet(requestID string) (compactReqRec, bool) {
	r, err := scanDaemonCompactReq(q.db.QueryRow(`SELECT `+compactReqQueueCols+` FROM compact_requests WHERE request_id = ?`, requestID))
	return r, err == nil
}

func (q *queue) compactActiveForSession(sessionKey string) (compactReqRec, bool) {
	r, err := scanDaemonCompactReq(q.db.QueryRow(`
		SELECT `+compactReqQueueCols+` FROM compact_requests
		WHERE session_key = ? AND status IN ('waiting_idle', 'running', 'confirmed')
		ORDER BY created_at DESC LIMIT 1`, sessionKey))
	return r, err == nil
}

func (q *queue) compactListActive() []compactReqRec {
	rows, err := q.db.Query(`
		SELECT `+compactReqQueueCols+` FROM compact_requests
		WHERE status IN ('waiting_idle', 'running', 'confirmed')
		ORDER BY created_at ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []compactReqRec
	for rows.Next() {
		if r, err := scanDaemonCompactReq(rows); err == nil {
			out = append(out, r)
		}
	}
	return out
}

func (q *queue) compactUnacked() []compactReqRec {
	rows, err := q.db.Query(`
		SELECT `+compactReqQueueCols+` FROM compact_requests
		WHERE acked_status <> status
		ORDER BY updated_at ASC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []compactReqRec
	for rows.Next() {
		if r, err := scanDaemonCompactReq(rows); err == nil {
			out = append(out, r)
		}
	}
	return out
}

func (q *queue) compactMarkAcked(ackKeys []string) {
	for _, k := range ackKeys {
		reqID, st, ok := cutCompactAckKey(k)
		if !ok {
			continue
		}
		_, _ = q.db.Exec(`UPDATE compact_requests SET acked_status = ? WHERE request_id = ? AND status = ?`, st, reqID, st)
	}
	// 清理超过 7 天的已确认终态旧记录
	_, _ = q.db.Exec(`DELETE FROM compact_requests WHERE acked_status = status AND status IN ('recovered', 'failed', 'cancelled', 'unknown') AND updated_at < ?`,
		time.Now().Add(-7*24*time.Hour).UTC().Format(time.RFC3339Nano))
}

func cutCompactAckKey(k string) (reqID, status string, ok bool) {
	i := len(k) - 1
	for i >= 0 && k[i] != ':' {
		i--
	}
	if i <= 0 || i+1 >= len(k) {
		return "", "", false
	}
	return k[:i], k[i+1:], true
}

// compactPausedPromptRow 是暂停期间持久化保存的一条普通网页消息（R-904）。
type compactPausedPromptRow struct {
	Seq int64
	Req protocol.PromptSessionReq
}

func (q *queue) compactPausedPush(req protocol.PromptSessionReq) error {
	if req.ReqID == "" {
		req.ReqID = protocol.NewID()
	}
	if req.DecisionID != "" {
		var n int
		_ = q.db.QueryRow(`SELECT COUNT(*) FROM compact_paused_prompts WHERE session_key = ? AND decision_id = ?`, req.SessionKey, req.DecisionID).Scan(&n)
		if n > 0 {
			return nil
		}
	}
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	_, err = q.db.Exec(`INSERT OR IGNORE INTO compact_paused_prompts(req_id, session_key, decision_id, payload, created_at) VALUES(?, ?, ?, ?, ?)`,
		req.ReqID, req.SessionKey, req.DecisionID, string(b), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (q *queue) compactPausedList(sessionKey string) []compactPausedPromptRow {
	rows, err := q.db.Query(`SELECT seq, payload FROM compact_paused_prompts WHERE session_key = ? ORDER BY seq ASC`, sessionKey)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []compactPausedPromptRow
	for rows.Next() {
		var seq int64
		var raw string
		if rows.Scan(&seq, &raw) == nil {
			var req protocol.PromptSessionReq
			if json.Unmarshal([]byte(raw), &req) == nil {
				out = append(out, compactPausedPromptRow{Seq: seq, Req: req})
			}
		}
	}
	return out
}

func (q *queue) compactPausedDelete(seq int64) {
	_, _ = q.db.Exec(`DELETE FROM compact_paused_prompts WHERE seq = ?`, seq)
}

func (q *queue) compactPausedCount(sessionKey string) int {
	var n int
	_ = q.db.QueryRow(`SELECT COUNT(*) FROM compact_paused_prompts WHERE session_key = ?`, sessionKey).Scan(&n)
	return n
}

func (q *queue) compactPausedDecisionIDs(sessionKey string) map[string]bool {
	rows, err := q.db.Query(`SELECT decision_id FROM compact_paused_prompts WHERE session_key = ? AND decision_id <> ''`, sessionKey)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out map[string]bool
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			if out == nil {
				out = map[string]bool{}
			}
			out[id] = true
		}
	}
	return out
}

func (q *queue) compactPausedHasDecision(sessionKey, decisionID string) bool {
	if sessionKey == "" || decisionID == "" {
		return false
	}
	var n int
	_ = q.db.QueryRow(`SELECT COUNT(*) FROM compact_paused_prompts WHERE session_key = ? AND decision_id = ?`, sessionKey, decisionID).Scan(&n)
	return n > 0
}
