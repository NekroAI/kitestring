package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

// 工作台左栏无待处理时的「今日情况」（R-516，D-7674）：
// 只用纸鸢有正式记录的数据——今天验收通过的需求（requirements + status_changes）与
// commits 表里今天的提交（含 CI 状态）；不猜测部署或发版（设计原则第 11 条）。

// TodayAccepted 是今天验收通过的一条需求。
type TodayAccepted struct {
	Code        string    `json:"code"`
	Title       string    `json:"title"`
	ProjectID   string    `json:"project_id,omitempty"`
	ProjectName string    `json:"project_name,omitempty"`
	At          time.Time `json:"at"`
}

// TodayCommitCI 汇总今天各提交有正式记录的 CI 结论数。
type TodayCommitCI struct {
	Success int `json:"success"`
	Failure int `json:"failure"`
	Pending int `json:"pending"`
}

// TodayCommit 是 commits 表里今天的一条提交。
type TodayCommit struct {
	SHA         string    `json:"sha"`
	Subject     string    `json:"subject"`
	ProjectID   string    `json:"project_id,omitempty"`
	ProjectName string    `json:"project_name,omitempty"`
	At          time.Time `json:"at"`
	ReqCodes    []string  `json:"req_codes"`
	Reverts     string    `json:"reverts,omitempty"`
	URL         string    `json:"url,omitempty" doc:"GitHub 提交链接（仅仓库在 github.com 时给出）"`
	CI          *CIState  `json:"ci,omitempty"`
}

// TodaySummary 是今日情况汇总（不含今日用量，用量由 /api/usage?range=today 提供）。
type TodaySummary struct {
	Date          string          `json:"date" doc:"本地日期 YYYY-MM-DD"`
	AcceptedCount int             `json:"accepted_count"`
	Accepted      []TodayAccepted `json:"accepted"`
	CommitsCount  int             `json:"commits_count"`
	CommitsCI     TodayCommitCI   `json:"commits_ci"`
	Commits       []TodayCommit   `json:"commits"`
}

func githubCommitURL(remote, sha string) string {
	if !strings.HasPrefix(remote, "github.com/") || NormSHA(sha) == "" {
		return ""
	}
	return "https://github.com/" + strings.TrimPrefix(remote, "github.com/") + "/commit/" + sha
}

func splitReqCodes(raw string) []string {
	out := []string{}
	for _, p := range strings.Split(strings.Trim(raw, ","), ",") {
		if c := strings.TrimSpace(p); c != "" {
			out = append(out, c)
		}
	}
	return out
}

// TodaySummary 按调用方时区自然日汇总范围内今天验收通过的需求与 commits 表的提交。
// projectIDs 为空表示全部项目；limit 控制每段最多返回多少条明细（默认 10，最多 50）。
func (s *Store) TodaySummary(ctx context.Context, projectIDs []string, now time.Time, loc *time.Location, limit int) (TodaySummary, error) {
	if loc == nil {
		loc = time.Local
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	y, m, d := now.In(loc).Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	dayEnd := dayStart.AddDate(0, 0, 1)

	out := TodaySummary{
		Date:     dayStart.Format("2006-01-02"),
		Accepted: []TodayAccepted{},
		Commits:  []TodayCommit{},
	}

	projMap := map[string]Project{}
	if projs, err := s.ListProjects(ctx); err == nil {
		for _, p := range projs {
			projMap[p.ID] = p
		}
	}

	// 1. 今天验收通过的需求：当前仍为 done，且最近一次进入 done 的时间落在今天。
	pids := cleanIDs(projectIDs)
	doneReqs, err := s.ListRequirementsIn(ctx, pids, []string{ReqDone})
	if err != nil {
		return TodaySummary{}, err
	}
	since, err := s.statusSince(ctx, pids)
	if err != nil {
		return TodaySummary{}, err
	}
	var accepted []TodayAccepted
	for _, r := range doneReqs {
		at, ok := since[r.ID]
		if !ok {
			at = r.UpdatedAt
		}
		if at.Before(dayStart) || !at.Before(dayEnd) {
			continue
		}
		pname := r.ProjectName
		if pname == "" {
			if p, ok := projMap[r.ProjectID]; ok {
				pname = p.Name
			}
		}
		accepted = append(accepted, TodayAccepted{
			Code:        r.Code,
			Title:       r.Title,
			ProjectID:   r.ProjectID,
			ProjectName: pname,
			At:          at,
		})
	}
	sort.SliceStable(accepted, func(i, j int) bool {
		if !accepted[i].At.Equal(accepted[j].At) {
			return accepted[i].At.After(accepted[j].At)
		}
		return accepted[i].Code > accepted[j].Code
	})
	out.AcceptedCount = len(accepted)
	if len(accepted) > limit {
		accepted = accepted[:limit]
	}
	if len(accepted) > 0 {
		out.Accepted = accepted
	}

	// 2. commits 表中今天的提交（含 CI 状态）。SQL 先按略宽的起点收窄扫描，再在 Go 里按精确本地自然日过滤。
	sqlFloor := ts(dayStart.Add(-time.Second))
	q := `SELECT project_id, sha, subject, committed_at, created_at, reverts, reqs, ci_state, ci_url, ci_source, ci_at FROM commits WHERE (committed_at >= ? OR (committed_at = '' AND created_at >= ?))`
	args := []any{sqlFloor, sqlFloor}
	if len(pids) == 1 {
		q += ` AND project_id = ?`
		args = append(args, pids[0])
	} else if len(pids) > 1 {
		ph, pArgs := inPlaceholders(pids)
		q += ` AND project_id IN (` + ph + `)`
		args = append(args, pArgs...)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return TodaySummary{}, err
	}
	defer rows.Close()

	var commits []TodayCommit
	for rows.Next() {
		var pid, sha, subject, committedAt, createdAt, reverts, reqs, ciState, ciURL, ciSource, ciAt string
		if err := rows.Scan(&pid, &sha, &subject, &committedAt, &createdAt, &reverts, &reqs, &ciState, &ciURL, &ciSource, &ciAt); err != nil {
			return TodaySummary{}, err
		}
		at := parseTS(committedAt)
		if at.IsZero() {
			at = parseTS(createdAt)
		}
		if at.Before(dayStart) || !at.Before(dayEnd) {
			continue
		}
		var ci *CIState
		if ciState != "" {
			ci = &CIState{State: ciState, URL: ciURL, Source: ciSource, At: parseTS(ciAt)}
			switch ciState {
			case "success":
				out.CommitsCI.Success++
			case "failure":
				out.CommitsCI.Failure++
			case "pending":
				out.CommitsCI.Pending++
			}
		}
		p := projMap[pid]
		commits = append(commits, TodayCommit{
			SHA:         sha,
			Subject:     firstLine(subject),
			ProjectID:   pid,
			ProjectName: p.Name,
			At:          at,
			ReqCodes:    splitReqCodes(reqs),
			Reverts:     reverts,
			URL:         githubCommitURL(p.Remote, sha),
			CI:          ci,
		})
	}
	if err := rows.Err(); err != nil {
		return TodaySummary{}, err
	}

	sort.SliceStable(commits, func(i, j int) bool {
		if !commits[i].At.Equal(commits[j].At) {
			return commits[i].At.After(commits[j].At)
		}
		return commits[i].SHA < commits[j].SHA
	})
	out.CommitsCount = len(commits)
	if len(commits) > limit {
		commits = commits[:limit]
	}
	if len(commits) > 0 {
		out.Commits = commits
	}
	return out, nil
}
