package store

import (
	"context"
	"database/sql"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/protocol"
)

// 修改记录（R-134）：Agent 改需求内容时留下的痕迹。存为 kind = edit 的决策（状态直接是已关闭，不送达任何会话），
// 进需求时间线：assigned_by 是改的会话，context 是它当时的身份，answer 是一句说明（改了哪些、理由、凭哪条批准），
// blocks 里放一个 table 块：列为「字段 / 改前 / 改后」，每改一个字段一行。

// 修改依据（R-593，D-9957）：进行中 / 受阻 / 待验收时改验收标准凭什么改。
const (
	EditBasisBlock    = "basis"    // 修改记录里放依据的块 ID
	EditBasisSaid     = "said"     // 按用户原话改：Said 是会话带上的原话（只存这一句，不存对话原文）
	EditBasisDecision = "decision" // 按用户答过的决策改：Decision 是决策编号
)

// EditBasis 是一次修改的依据。
type EditBasis struct {
	Kind     string // said / decision
	Decision string // D-x（Kind = decision）
	Said     string // 用户原话（Kind = said）
}

// EditBasisOf 取出修改记录里的依据；没有依据（普通修改、旧记录）时 ok = false。
func EditBasisOf(d Decision) (EditBasis, bool) {
	if d.Kind != KindEdit {
		return EditBasis{}, false
	}
	for _, b := range d.Blocks {
		if b.ID == EditBasisBlock && len(b.Rows) > 0 && len(b.Rows[0]) >= 3 {
			row := b.Rows[0]
			return EditBasis{Kind: row[0], Decision: row[1], Said: row[2]}, row[0] != ""
		}
	}
	return EditBasis{}, false
}

// EditChanges 取出修改记录里的改前改后。
func EditChanges(d Decision) []FieldChange {
	for _, b := range d.Blocks {
		if b.ID != "edit" {
			continue
		}
		out := make([]FieldChange, 0, len(b.Rows))
		for _, row := range b.Rows {
			if len(row) >= 4 {
				out = append(out, FieldChange{Field: row[0], Label: row[1], Before: row[2], After: row[3]})
			}
		}
		return out
	}
	return nil
}

// WithdrawEdit 把一条修改记录标为已撤回（R-593），写下原因；已撤回过的返回 false（防止同时点两次重复恢复）。
func (s *Store) WithdrawEdit(ctx context.Context, id, reason string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE decisions SET close_reason = ? WHERE id = ? AND kind = ? AND close_reason = ''`, reason, id, KindEdit)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// FieldChange 是一个字段的改前改后。
type FieldChange struct {
	Field  string // title / detail / acceptance / priority / kind
	Label  string // 中文名：标题、描述……
	Before string
	After  string
}

// CreateEdit 记一次修改。fromDecision 是这次修改依据的决策（D-x，R-241）：用户在那条决策里定了什么才这样改；
// 带它的修改会连在那条决策下面（后果链「因此改了…」）。没有时为空。
//
// basis（R-593）：进行中之后改验收标准时凭的依据（用户原话 / 用户答过的决策），记成第二个 table 块（id = basis），
// 时间线据此标「按你的原话改」「按 D-x 改」并给出一键撤回；没有依据时不写这个块。
func (s *Store) CreateEdit(ctx context.Context, r Requirement, by, role, note, fromDecision string, changes []FieldChange, basis ...EditBasis) (Decision, error) {
	rows := make([][]string, 0, len(changes))
	for _, c := range changes {
		rows = append(rows, []string{c.Field, c.Label, c.Before, c.After})
	}
	table := []blocks.Block{{ID: "edit", Type: blocks.Table, Title: "修改", Columns: []string{"field", "字段", "改前", "改后"}, Rows: rows}}
	if len(basis) > 0 && basis[0].Kind != "" {
		b := basis[0]
		table = append(table, blocks.Block{ID: EditBasisBlock, Type: blocks.Table, Title: "依据", Columns: []string{"kind", "decision", "said"}, Rows: [][]string{{b.Kind, b.Decision, b.Said}}})
	}
	id := protocol.NewID()
	err := s.tx(ctx, func(t *sql.Tx) error {
		var seq int
		if err := t.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM decisions`).Scan(&seq); err != nil {
			return err
		}
		n := now()
		_, err := t.ExecContext(ctx, `INSERT INTO decisions(id, seq, session_key, origin_session, project_id, requirement_id, question, context, blocks, options, recommendation, kind, status, answer, answer_files, answered_at, created_at, assigned_by, from_decision) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, '[]', '', ?, ?, ?, '[]', ?, ?, ?, ?)`,
			id, seq, nullStr(by), nullStr(by), nullStr(r.ProjectID), r.ID, r.Title, role, blocks.Encode(table), KindEdit, DecClosed, note, n, n, by, fromDecision)
		if err != nil {
			return err
		}
		return snapDecision(ctx, t, id, by)
	})
	if err != nil {
		return Decision{}, err
	}
	return s.GetDecision(ctx, id)
}
