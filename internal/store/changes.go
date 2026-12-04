package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// 实时推送增量变更日志（R-536）：
// SQLite 触发器自动记录需求 / 决策及其关联表的增删改，赋予单调递增的 rev；
// 网页按 since_rev 只取改动条目局部更新缓存，版本对不上 / 日志已裁剪 / 全局改动（如项目改名）时返回 reset=true 回退整份拉取。
const (
	ChangeKindRequirement = "requirement"
	ChangeKindDecision    = "decision"

	changeLogFloorKey = "change_log_floor"
)

// 可在测试中调小以验证裁剪与批量回退路径。
var (
	ChangeLogKeep       = 2000
	ChangeLogPruneEvery = 500
	ChangeDeltaMax      = 100
)

// RequirementDelta 是需求列表的增量结果（R-536）。
type RequirementDelta struct {
	Rev     int64         `json:"rev" doc:"本次查询对应的最新变更版本号"`
	Reset   bool          `json:"reset" doc:"为 true 表示无法增量同步（版本对不上、日志已裁剪、项目改名或批量变更过大），前端需回退整份拉取"`
	Items   []Requirement `json:"items" doc:"自 since_rev 以来新增或修改的需求（与列表视图字段一致）"`
	Deleted []string      `json:"deleted" doc:"自 since_rev 以来被删除（或移出当前过滤范围）的需求 ID"`
}

// DecisionDelta 是决策列表的增量结果（R-536）。
type DecisionDelta struct {
	Rev     int64      `json:"rev" doc:"本次查询对应的最新变更版本号"`
	Reset   bool       `json:"reset" doc:"为 true 表示无法增量同步（版本对不上、日志已裁剪、项目改名或批量变更过大），前端需回退整份拉取"`
	Items   []Decision `json:"items" doc:"自 since_rev 以来新增或修改的决策"`
	Deleted []string   `json:"deleted" doc:"自 since_rev 以来被删除（或移出当前过滤范围）的决策 ID"`
}

var changeTriggerNames = []string{
	"trg_chg_req_ins",
	"trg_chg_req_upd",
	"trg_chg_req_upd_dec",
	"trg_chg_req_del",
	"trg_chg_reqsess_ins",
	"trg_chg_reqsess_del",
	"trg_chg_dec_ins",
	"trg_chg_dec_upd",
	"trg_chg_dec_del",
	"trg_chg_evi_ins",
	"trg_chg_evi_upd",
	"trg_chg_evi_del",
	"trg_chg_stage_upd",
	"trg_chg_stage_del",
	"trg_chg_proj_upd",
	"trg_chg_proj_del",
}

var changeTriggerDDLs = []string{
	// requirements 增删改
	`CREATE TRIGGER trg_chg_req_ins AFTER INSERT ON requirements BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', NEW.id, 0);
	END`,
	`CREATE TRIGGER trg_chg_req_upd AFTER UPDATE ON requirements BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', NEW.id, 0);
	END`,
	// 需求改标题 / 编号时，关联决策的 requirement_title / requirement_code 同步失效
	`CREATE TRIGGER trg_chg_req_upd_dec AFTER UPDATE OF title, seq ON requirements
	WHEN OLD.title <> NEW.title OR OLD.seq <> NEW.seq BEGIN
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'decision', id, 0 FROM decisions WHERE requirement_id = NEW.id;
	END`,
	`CREATE TRIGGER trg_chg_req_del AFTER DELETE ON requirements BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', OLD.id, 1);
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'decision', id, 0 FROM decisions WHERE requirement_id = OLD.id;
	END`,
	// requirement_sessions 影响 Requirement.Sessions
	`CREATE TRIGGER trg_chg_reqsess_ins AFTER INSERT ON requirement_sessions BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', NEW.requirement_id, 0);
	END`,
	`CREATE TRIGGER trg_chg_reqsess_del AFTER DELETE ON requirement_sessions BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', OLD.requirement_id, 0);
	END`,
	// decisions 增删改：同时标记受影响需求（影响 pending_decisions / release / review 状态）
	`CREATE TRIGGER trg_chg_dec_ins AFTER INSERT ON decisions BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('decision', NEW.id, 0);
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'requirement', NEW.requirement_id, 0 WHERE COALESCE(NEW.requirement_id, '') <> '';
	END`,
	`CREATE TRIGGER trg_chg_dec_upd AFTER UPDATE ON decisions BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('decision', NEW.id, 0);
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'requirement', NEW.requirement_id, 0 WHERE COALESCE(NEW.requirement_id, '') <> '';
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'requirement', OLD.requirement_id, 0
		WHERE COALESCE(OLD.requirement_id, '') <> '' AND OLD.requirement_id <> COALESCE(NEW.requirement_id, '');
	END`,
	`CREATE TRIGGER trg_chg_dec_del AFTER DELETE ON decisions BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('decision', OLD.id, 1);
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'requirement', OLD.requirement_id, 0 WHERE COALESCE(OLD.requirement_id, '') <> '';
	END`,
	// evidence 影响 Requirement.Review（评审意见与验证清单统计）
	`CREATE TRIGGER trg_chg_evi_ins AFTER INSERT ON evidence BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', NEW.requirement_id, 0);
	END`,
	`CREATE TRIGGER trg_chg_evi_upd AFTER UPDATE ON evidence BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', NEW.requirement_id, 0);
	END`,
	`CREATE TRIGGER trg_chg_evi_del AFTER DELETE ON evidence BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', OLD.requirement_id, 0);
	END`,
	// plan_stages 影响挂在该阶段的需求的 stage_title / stage_status / stage_seq
	`CREATE TRIGGER trg_chg_stage_upd AFTER UPDATE ON plan_stages BEGIN
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'requirement', id, 0 FROM requirements WHERE stage_id = NEW.id;
	END`,
	`CREATE TRIGGER trg_chg_stage_del AFTER DELETE ON plan_stages BEGIN
		INSERT INTO change_log(kind, item_id, deleted)
		SELECT 'requirement', id, 0 FROM requirements WHERE stage_id = OLD.id;
	END`,
	// projects 改名或删除影响多条记录的 project_name，标记 '*' 触发前端整份重拉
	`CREATE TRIGGER trg_chg_proj_upd AFTER UPDATE OF name ON projects
	WHEN OLD.name <> NEW.name BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', '*', 0);
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('decision', '*', 0);
	END`,
	`CREATE TRIGGER trg_chg_proj_del AFTER DELETE ON projects BEGIN
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('requirement', '*', 0);
		INSERT INTO change_log(kind, item_id, deleted) VALUES ('decision', '*', 0);
	END`,
}

func ensureChangeTriggers(db *sql.DB) error {
	for _, name := range changeTriggerNames {
		if _, err := db.Exec(`DROP TRIGGER IF EXISTS ` + name); err != nil {
			return fmt.Errorf("清理触发器 %s：%w", name, err)
		}
	}
	for _, ddl := range changeTriggerDDLs {
		if _, err := db.Exec(ddl); err != nil {
			return fmt.Errorf("创建触发器：%w", err)
		}
	}
	return nil
}

func (s *Store) changeLogFloor(ctx context.Context) (int64, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, changeLogFloorKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, nil
	}
	return n, nil
}

// ChangeRev 返回当前变更日志的最新版本号（列表查询前读取，R-536）。
func (s *Store) ChangeRev(ctx context.Context) (int64, error) {
	var maxRev int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(rev), 0) FROM change_log`).Scan(&maxRev); err != nil {
		return 0, err
	}
	floor, err := s.changeLogFloor(ctx)
	if err != nil {
		return 0, err
	}
	if floor > maxRev {
		return floor, nil
	}
	return maxRev, nil
}

func (s *Store) readChangeLog(ctx context.Context, kind string, sinceRev int64) (curRev int64, reset bool, upsertIDs, deletedIDs []string, err error) {
	curRev, err = s.ChangeRev(ctx)
	if err != nil {
		return 0, false, nil, nil, err
	}
	floor, err := s.changeLogFloor(ctx)
	if err != nil {
		return 0, false, nil, nil, err
	}
	if sinceRev < 0 || sinceRev < floor || sinceRev > curRev {
		return curRev, true, nil, nil, nil
	}
	if sinceRev == curRev {
		return curRev, false, nil, nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT item_id, deleted FROM change_log WHERE kind = ? AND rev > ? AND rev <= ? ORDER BY rev ASC`, kind, sinceRev, curRev)
	if err != nil {
		return 0, false, nil, nil, err
	}
	defer rows.Close()
	state := map[string]bool{} // item_id -> deleted
	var order []string
	for rows.Next() {
		var id string
		var del int
		if err := rows.Scan(&id, &del); err != nil {
			return 0, false, nil, nil, err
		}
		if id == "*" {
			return curRev, true, nil, nil, nil
		}
		if _, seen := state[id]; !seen {
			order = append(order, id)
		}
		state[id] = del != 0
		if len(order) > ChangeDeltaMax {
			return curRev, true, nil, nil, nil
		}
	}
	if err := rows.Err(); err != nil {
		return 0, false, nil, nil, err
	}
	for _, id := range order {
		if state[id] {
			deletedIDs = append(deletedIDs, id)
		} else {
			upsertIDs = append(upsertIDs, id)
		}
	}
	return curRev, false, upsertIDs, deletedIDs, nil
}

// RequirementChanges 返回 sinceRev 之后的需求增量（R-536）。
func (s *Store) RequirementChanges(ctx context.Context, sinceRev int64, projectIDs []string, statuses []string) (RequirementDelta, error) {
	curRev, reset, upsertIDs, deletedIDs, err := s.readChangeLog(ctx, ChangeKindRequirement, sinceRev)
	if err != nil {
		return RequirementDelta{}, err
	}
	out := RequirementDelta{
		Rev:     curRev,
		Reset:   reset,
		Items:   []Requirement{},
		Deleted: []string{},
	}
	if reset {
		return out, nil
	}
	if len(upsertIDs) > 0 {
		items, err := s.ListRequirementsByIDs(ctx, upsertIDs, projectIDs, statuses)
		if err != nil {
			return RequirementDelta{}, err
		}
		out.Items = items
		found := make(map[string]bool, len(items))
		for _, r := range items {
			found[r.ID] = true
		}
		for _, id := range upsertIDs {
			if !found[id] {
				deletedIDs = append(deletedIDs, id)
			}
		}
	}
	if len(deletedIDs) > 0 {
		out.Deleted = cleanIDs(deletedIDs)
	}
	return out, nil
}

// ListDecisionsByIDs 按 ID 列表批量读取决策（与 ListDecisions 字段完全一致，R-536 增量拉取用）。
func (s *Store) ListDecisionsByIDs(ctx context.Context, ids []string, statuses []string, projectIDs []string) ([]Decision, error) {
	clean := cleanIDs(ids)
	if len(clean) == 0 {
		return []Decision{}, nil
	}
	q := decSelect + ` WHERE 1 = 1`
	var args []any
	if len(clean) == 1 {
		q += ` AND x.id = ?`
		args = append(args, clean[0])
	} else {
		ph, iArgs := inPlaceholders(clean)
		q += ` AND x.id IN (` + ph + `)`
		args = append(args, iArgs...)
	}
	if len(statuses) > 0 {
		q += ` AND x.status IN (?` + strings.Repeat(", ?", len(statuses)-1) + `)`
		for _, st := range statuses {
			args = append(args, st)
		}
	}
	pids := cleanIDs(projectIDs)
	if len(pids) == 1 {
		q += ` AND x.project_id = ?`
		args = append(args, pids[0])
	} else if len(pids) > 1 {
		ph, pArgs := inPlaceholders(pids)
		q += ` AND x.project_id IN (` + ph + `)`
		args = append(args, pArgs...)
	}
	q += ` ORDER BY x.seq DESC`
	return s.queryDecs(ctx, q, args...)
}

// DecisionChanges 返回 sinceRev 之后的决策增量（R-536）。
func (s *Store) DecisionChanges(ctx context.Context, sinceRev int64, statuses []string, projectIDs []string) (DecisionDelta, error) {
	curRev, reset, upsertIDs, deletedIDs, err := s.readChangeLog(ctx, ChangeKindDecision, sinceRev)
	if err != nil {
		return DecisionDelta{}, err
	}
	out := DecisionDelta{
		Rev:     curRev,
		Reset:   reset,
		Items:   []Decision{},
		Deleted: []string{},
	}
	if reset {
		return out, nil
	}
	if len(upsertIDs) > 0 {
		items, err := s.ListDecisionsByIDs(ctx, upsertIDs, statuses, projectIDs)
		if err != nil {
			return DecisionDelta{}, err
		}
		out.Items = items
		found := make(map[string]bool, len(items))
		for _, d := range items {
			found[d.ID] = true
		}
		for _, id := range upsertIDs {
			if !found[id] {
				deletedIDs = append(deletedIDs, id)
			}
		}
	}
	if len(deletedIDs) > 0 {
		out.Deleted = cleanIDs(deletedIDs)
	}
	return out, nil
}

// PruneChangeLog 裁剪旧的变更日志，保留最近 ChangeLogKeep 条，并推进 change_log_floor 水位（R-536）。
func (s *Store) PruneChangeLog(ctx context.Context) (int64, error) {
	keep := ChangeLogKeep
	if keep < 0 {
		keep = 0
	}
	var removed int64
	err := s.tx(ctx, func(t *sql.Tx) error {
		var total int
		if err := t.QueryRowContext(ctx, `SELECT COUNT(*) FROM change_log`).Scan(&total); err != nil {
			return err
		}
		if total <= keep+ChangeLogPruneEvery {
			return nil
		}
		var cutoff int64
		err := t.QueryRowContext(ctx, `SELECT rev FROM change_log ORDER BY rev DESC LIMIT 1 OFFSET ?`, keep).Scan(&cutoff)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		res, err := t.ExecContext(ctx, `DELETE FROM change_log WHERE rev <= ?`, cutoff)
		if err != nil {
			return err
		}
		removed, _ = res.RowsAffected()
		var prev int64
		var raw string
		if err := t.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, changeLogFloorKey).Scan(&raw); err == nil {
			prev, _ = strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		}
		if cutoff > prev {
			if _, err := t.ExecContext(ctx, `INSERT OR REPLACE INTO settings(key, value) VALUES(?, ?)`, changeLogFloorKey, strconv.FormatInt(cutoff, 10)); err != nil {
				return err
			}
		}
		return nil
	})
	return removed, err
}
