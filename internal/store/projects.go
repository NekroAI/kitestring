package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/protocol"
)

// Workspace 是工作空间（如公司 / 个人），承载通知路由。
type Workspace struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Notify    NotifyConfig `json:"notify"`
	CreatedAt time.Time    `json:"created_at"`
}

// NotifyConfig 是工作空间的通知渠道配置（D8）。
type NotifyConfig struct {
	Bark  *BarkConfig  `json:"bark,omitempty"`
	WeCom *WeComConfig `json:"wecom,omitempty"`
	// Events 为空表示使用默认事件集合。
	Events []string `json:"events,omitempty"`
}

// BarkConfig 是 Bark 推送配置。
type BarkConfig struct {
	Server string `json:"server"` // 例：https://api.day.app
	Key    string `json:"key"`
}

// WeComConfig 是企业微信群机器人配置。
type WeComConfig struct {
	Webhook string `json:"webhook"`
}

// ProjectWorkingStyleMax 是项目工作方式的字数上限（R-481）。
const ProjectWorkingStyleMax = 1500

// Project 是按 git remote 归并的项目（D16）。
type Project struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Remote      string `json:"remote"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	DocRoot     string `json:"doc_root"`
	// AutoDispatch：会话空闲时，把排给它的待开始需求整批送过去（R-66），默认开启
	AutoDispatch bool `json:"auto_dispatch"`
	// Hidden：误识别的目录等不想在项目列表里看到的项目（R-51），会话和需求照常显示
	Hidden bool `json:"hidden"`
	// Pinned / PinnedAt：手动置顶的项目（R-510），在左下角范围切换器优先排在最前
	Pinned   bool       `json:"pinned"`
	PinnedAt *time.Time `json:"pinned_at,omitempty"`
	// Color：项目印的颜色（R-535），取 ProjectColors 里的色名；空 = 自动（按项目 ID 取色）
	Color string `json:"color"`
	// AgentRelease：允许 PM / Adv 把草稿放行为待开始（R-166），须写理由、留痕、可撤回；默认关闭
	AgentRelease bool `json:"agent_release"`
	// CommitOnAccept：需求验收通过后，提示负责的 主调度 按项目设置提交属于它的改动（R-192）；纸鸢只送消息，不动仓库，不推送；默认关闭
	CommitOnAccept bool `json:"commit_on_accept"`
	// ModelPolicy：子任务模型策略（R-228）：economy 经济 / balanced 均衡 / quality 质量优先；空串按均衡。写进主调度、主助理、开发的身份提示词，只给倾向
	ModelPolicy string `json:"model_policy"`
	// WorkingStyle：项目工作方式（R-481）：项目级长期协作规矩，仅用户可在项目设置里编辑；接任 / ks role / 压缩后自动带上，上限 1500 字
	WorkingStyle string `json:"working_style"`
	// WorkingStyleAt / WorkingStyleRef：项目工作方式最近一次修改的时间与依据（R-493）：Ref 是批准写入所依据的决策 D-x，空表示用户在项目设置中修改
	WorkingStyleAt  *time.Time `json:"working_style_at,omitempty" doc:"项目工作方式最近一次修改的时间（R-493）"`
	WorkingStyleRef string     `json:"working_style_ref,omitempty" doc:"项目工作方式最近一次修改依据的决策 D-x（用户批准会话的申请后由纸鸢写入，R-493）；空表示用户在项目设置中修改"`
	// DevIdleEnabled：是否启用开发会话待命超时提醒（R-475 / D-6559）；默认开启，关闭时不标「待命超时」也不发提醒，保留 DevIdleMinutes 不丢失
	DevIdleEnabled bool `json:"dev_idle_enabled"`
	// DevIdleAutoStop：待命超时后是否自动静默结束纸鸢开启的开发会话（R-687）；默认开启，仅作用于纸鸢开启的会话，不影响终端手动开启的会话
	DevIdleAutoStop bool `json:"dev_idle_auto_stop"`
	// DevIdleMinutes：开发会话待命超过多少分钟、且没有排给它的需求，就算「待命超时」（R-229）：提示收尾、不再送订阅事件；0 按默认 30 分钟
	DevIdleMinutes int `json:"dev_idle_minutes"`
	// StallMinutes：进行中的需求多久没动静、又没有会话在跑，就进「待处理」（R-243）；0 按默认 120 分钟
	StallMinutes int `json:"stall_minutes"`
	// StartNudgeMinutes：指派的需求送达后多久没开始处理，就再提醒接收方一次（要动手那一档），再过同样时长进「待处理」（R-278）；0 按默认 10 分钟
	StartNudgeMinutes int `json:"start_nudge_minutes"`
	// StuckIdleMinutes：会话空闲且未待命多久算「长时间空闲」并提醒主调度（主调度不在时提醒你）（R-665）；0 按默认 15 分钟
	StuckIdleMinutes int `json:"stuck_idle_minutes"`
	// IdleOfflineEnabled：是否启用空等下线（R-475 / D-6559）；默认开启，关闭时不累计空等也不自动下线，保留 IdleOfflineMinutes 不丢失
	IdleOfflineEnabled bool `json:"idle_offline_enabled"`
	// IdleOfflineMinutes：常驻会话（主调度 / 主助理 / 开发）连续空等累计超过多少分钟，就叫它写交接下线（R-272）；0 按默认 240 分钟
	IdleOfflineMinutes int `json:"idle_offline_minutes"`
	// WaitMaxMinutes：Claude Code 会话 ks wait 单次最长等多少分钟（R-272），不超过 55（Claude 的提示缓存 1 小时有效）；0 按默认 55
	WaitMaxMinutes int `json:"wait_max_minutes"`
	// DisableAutoStart：在本项目禁止自动开启会话（R-627 / D-11072 #3），只能单向收紧，默认关
	DisableAutoStart bool `json:"disable_auto_start"`
	// AllowDirectStart：允许本项目的主调度与主助理直接开启会话（R-627 / D-11072 #4），默认关
	AllowDirectStart bool `json:"allow_direct_start"`
	// DisableAutoCompact：在本项目禁止按申请自动压缩上下文（R-904），只能单向收紧，默认关
	DisableAutoCompact bool      `json:"disable_auto_compact"`
	CreatedAt          time.Time `json:"created_at"`
	// NeedDevs / NeedReason / NeedAt：PM 请你开开发会话（R-87）；有足够开发上线后自动清除
	NeedDevs   int        `json:"need_devs"`
	NeedReason string     `json:"need_reason"`
	NeedAt     *time.Time `json:"need_at,omitempty"`
	// Brief / BriefBy / BriefAt：PM 写给你的简报（R-113），工作台顶部显示；PM 用工具覆盖写入
	Brief   string     `json:"brief"`
	BriefBy string     `json:"brief_by"`
	BriefAt *time.Time `json:"brief_at,omitempty"`
	// BriefHeadline / BriefLook：简报的一句话结论（建议 40 字以内）和要先看的几条（建议 3 条以内，R-212）
	BriefHeadline string   `json:"brief_headline,omitempty"`
	BriefLook     []string `json:"brief_look,omitempty"`
	// LastMessageAt / LastSessionAt / LastActiveAt：项目最近活跃度（R-424），ListProjects 填充。
	// LastActiveAt 优先取最近团队消息时间与最近活跃会话时间的最新值，都没有时兜底项目自身最近更新时间。
	LastMessageAt *time.Time `json:"last_message_at,omitempty"`
	LastSessionAt *time.Time `json:"last_session_at,omitempty"`
	LastActiveAt  *time.Time `json:"last_active_at,omitempty"`
}

// NormalizeRemote 把各种写法的 git remote 归一化为 host/owner/repo 小写形式。
func NormalizeRemote(remote string) string {
	r := strings.TrimSpace(remote)
	if r == "" {
		return ""
	}
	r = strings.TrimSuffix(r, "/")
	r = strings.TrimSuffix(r, ".git")
	for _, p := range []string{"https://", "http://", "ssh://", "git://"} {
		r = strings.TrimPrefix(r, p)
	}
	if i := strings.Index(r, "@"); i >= 0 && i < strings.IndexAny(r+":/", ":/") {
		r = r[i+1:]
	}
	// scp 形式 host:owner/repo
	if i := strings.Index(r, ":"); i >= 0 && !strings.Contains(r[:i], "/") {
		rest := r[i+1:]
		// 去掉端口号形式 host:22/owner/repo
		if j := strings.Index(rest, "/"); j > 0 && isDigits(rest[:j]) {
			rest = rest[j+1:]
		}
		r = r[:i] + "/" + rest
	}
	return strings.ToLower(r)
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// findProjectByRemoteTx 先按主 remote 查项目，未命中再查 project_remotes 合并别名表（R-685）。
func findProjectByRemoteTx(ctx context.Context, t *sql.Tx, remote string) (string, error) {
	var pid string
	err := t.QueryRowContext(ctx, `SELECT id FROM projects WHERE remote = ?`, remote).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		err = t.QueryRowContext(ctx, `SELECT project_id FROM project_remotes WHERE remote = ?`, remote).Scan(&pid)
	}
	return pid, err
}

// ProjectRemotes 返回项目名下保存的合并 git remote 别名列表（不含主 remote，R-685）。
func (s *Store) ProjectRemotes(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT remote FROM project_remotes WHERE project_id = ? ORDER BY remote`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListProjectRemotes 返回全部项目的合并 git remote 别名映射（project_id → 别名列表，R-685）。
func (s *Store) ListProjectRemotes(ctx context.Context) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_id, remote FROM project_remotes ORDER BY project_id, remote`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var pid, r string
		if err := rows.Scan(&pid, &r); err != nil {
			return nil, err
		}
		out[pid] = append(out[pid], r)
	}
	return out, rows.Err()
}

// FindProjectByRemote 按归一化后的 git remote（兼容主 remote 与合并别名）查找项目（R-685）。
func (s *Store) FindProjectByRemote(ctx context.Context, remote string) (Project, error) {
	norm := NormalizeRemote(remote)
	if norm == "" {
		return Project{}, ErrNotFound
	}
	var pid string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM projects WHERE remote = ?`, norm).Scan(&pid)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRowContext(ctx, `SELECT project_id FROM project_remotes WHERE remote = ?`, norm).Scan(&pid)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, err
	}
	return s.GetProject(ctx, pid)
}

// ResolveProject 根据设备、目录与 git 信息找到或创建项目，返回项目 ID。
func (s *Store) ResolveProject(ctx context.Context, deviceID, cwd string, git *protocol.Git) (string, error) {
	key := cwd
	remote := ""
	if git != nil && git.Available {
		if git.Root != "" {
			key = git.Root
		}
		remote = NormalizeRemote(git.Remote)
	}
	if key == "" {
		return "", nil
	}
	var pid, pidRemote string
	err := s.db.QueryRowContext(ctx, `SELECT p.id, p.remote FROM project_paths pp JOIN projects p ON p.id = pp.project_id WHERE pp.device_id = ? AND pp.path = ?`, deviceID, key).Scan(&pid, &pidRemote)
	if err == nil {
		if remote == "" || pidRemote == remote {
			return pid, nil
		}
		// 若 remote 已登记为当前项目的合并别名，直接归属当前项目，不再误拆回或重建源项目（R-685）。
		var aliasPID string
		if err := s.db.QueryRowContext(ctx, `SELECT project_id FROM project_remotes WHERE remote = ?`, remote).Scan(&aliasPID); err == nil && aliasPID == pid {
			return pid, nil
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		// 该路径首次建档时还没有 remote（或 remote 变了），按 D16 重新归并。
		err = s.tx(ctx, func(t *sql.Tx) error {
			other, err := findProjectByRemoteTx(ctx, t, remote)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				if pidRemote == "" {
					_, err = t.ExecContext(ctx, `UPDATE projects SET remote = ?, name = ? WHERE id = ?`, remote, path.Base(remote), pid)
					return err
				}
				other = protocol.NewID()
				if _, err := t.ExecContext(ctx, `INSERT INTO projects(id, name, remote, created_at) VALUES(?, ?, ?, ?)`, other, path.Base(remote), remote, now()); err != nil {
					return err
				}
			case err != nil:
				return err
			case other == pid:
				return nil
			}
			if _, err := t.ExecContext(ctx, `
				UPDATE project_paths
				SET project_id = ?,
				    is_default = CASE WHEN EXISTS(SELECT 1 FROM project_paths WHERE project_id = ? AND device_id = ? AND is_default = 1) THEN 0 ELSE is_default END
				WHERE device_id = ? AND path = ?`, other, other, deviceID, deviceID, key); err != nil {
				return err
			}
			_, err = t.ExecContext(ctx, `UPDATE sessions SET project_id = ? WHERE project_id = ? AND device_id = ? AND cwd LIKE ?`, other, pid, deviceID, key+"%")
			pid = other
			return err
		})
		return pid, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	err = s.tx(ctx, func(t *sql.Tx) error {
		if remote != "" {
			found, err := findProjectByRemoteTx(ctx, t, remote)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			pid = found
		}
		if pid == "" {
			pid = protocol.NewID()
			name := protocol.PathBase(key)
			if remote != "" {
				name = path.Base(remote)
			}
			if _, err := t.ExecContext(ctx, `INSERT INTO projects(id, name, remote, created_at) VALUES(?, ?, ?, ?)`, pid, name, remote, now()); err != nil {
				return err
			}
		}
		_, err := t.ExecContext(ctx, `INSERT INTO project_paths(device_id, path, project_id) VALUES(?, ?, ?)`, deviceID, key, pid)
		return err
	})
	return pid, err
}

// ListProjects 列出全部项目（单条查询带出最近团队消息时间与最近活跃会话时间，R-424）。
func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.name, p.remote, COALESCE(p.workspace_id, ''), p.doc_root,
		       p.auto_dispatch, p.hidden, p.pinned, p.pinned_at, p.color, p.agent_release, p.commit_on_accept,
		       p.model_policy, p.working_style, p.working_style_at, p.working_style_ref, p.dev_idle_enabled, p.dev_idle_auto_stop, p.dev_idle_minutes, p.stall_minutes, p.stuck_idle_minutes,
		       p.start_nudge_minutes, p.idle_offline_enabled, p.idle_offline_minutes, p.wait_max_minutes,
		       p.disable_auto_start, p.allow_direct_start, p.disable_auto_compact,
		       p.created_at, p.need_devs, p.need_reason, p.need_at,
		       p.brief, p.brief_by, p.brief_at, p.brief_headline, p.brief_look,
		       COALESCE(m.last_msg, ''), COALESCE(s.last_sess, '')
		FROM projects p
		LEFT JOIN (
			SELECT project_id, MAX(created_at) AS last_msg
			FROM decisions
			WHERE kind = ? AND project_id IS NOT NULL AND project_id <> ''
			GROUP BY project_id
		) m ON m.project_id = p.id
		LEFT JOIN (
			SELECT project_id, MAX(last_active_at) AS last_sess
			FROM sessions
			WHERE background = 0 AND project_id IS NOT NULL AND project_id <> ''
			GROUP BY project_id
		) s ON s.project_id = p.id
		ORDER BY p.name`, KindTell)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		var p Project
		var created, needAt, briefAt, briefLook, lastMsg, lastSess, wsAt, pinnedAt string
		if err := rows.Scan(&p.ID, &p.Name, &p.Remote, &p.WorkspaceID, &p.DocRoot, &p.AutoDispatch, &p.Hidden, &p.Pinned, &pinnedAt, &p.Color, &p.AgentRelease, &p.CommitOnAccept, &p.ModelPolicy, &p.WorkingStyle, &wsAt, &p.WorkingStyleRef, &p.DevIdleEnabled, &p.DevIdleAutoStop, &p.DevIdleMinutes, &p.StallMinutes, &p.StuckIdleMinutes, &p.StartNudgeMinutes, &p.IdleOfflineEnabled, &p.IdleOfflineMinutes, &p.WaitMaxMinutes, &p.DisableAutoStart, &p.AllowDirectStart, &p.DisableAutoCompact, &created, &p.NeedDevs, &p.NeedReason, &needAt, &p.Brief, &p.BriefBy, &briefAt, &p.BriefHeadline, &briefLook, &lastMsg, &lastSess); err != nil {
			return nil, err
		}
		p.CreatedAt = parseTS(created)
		p.PinnedAt = optTS(pinnedAt)
		p.WorkingStyleAt = wsTime(wsAt)
		p.NeedAt = optTS(needAt)
		p.BriefAt = optTS(briefAt)
		if v := blocks.Decode[[]string](briefLook); v != nil {
			p.BriefLook = *v
		}
		p.LastMessageAt = optTS(lastMsg)
		p.LastSessionAt = optTS(lastSess)
		var primary *time.Time
		if p.LastMessageAt != nil {
			tt := *p.LastMessageAt
			primary = &tt
		}
		if p.LastSessionAt != nil && (primary == nil || p.LastSessionAt.After(*primary)) {
			tt := *p.LastSessionAt
			primary = &tt
		}
		if primary != nil {
			p.LastActiveAt = primary
		} else {
			fb := p.CreatedAt
			if p.BriefAt != nil && p.BriefAt.After(fb) {
				fb = *p.BriefAt
			}
			if p.NeedAt != nil && p.NeedAt.After(fb) {
				fb = *p.NeedAt
			}
			if !fb.IsZero() {
				p.LastActiveAt = &fb
			}
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// R-510：与范围切换器一致——置顶在前（按置顶先后），其余按最近活跃时间降序，最后按名称升序。
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if a.Pinned {
			if a.PinnedAt != nil && b.PinnedAt != nil && !a.PinnedAt.Equal(*b.PinnedAt) {
				return a.PinnedAt.Before(*b.PinnedAt)
			}
			if (a.PinnedAt != nil) != (b.PinnedAt != nil) {
				return a.PinnedAt != nil
			}
		}
		var ta, tb time.Time
		if a.LastActiveAt != nil {
			ta = *a.LastActiveAt
		}
		if b.LastActiveAt != nil {
			tb = *b.LastActiveAt
		}
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
		return a.Name < b.Name
	})
	return out, nil
}

// GetProject 按 ID 读取项目。
func (s *Store) GetProject(ctx context.Context, id string) (Project, error) {
	var p Project
	var created, needAt, briefAt, briefLook, wsAt, pinnedAt string
	err := s.db.QueryRowContext(ctx, `SELECT id, name, remote, COALESCE(workspace_id, ''), doc_root, auto_dispatch, hidden, pinned, pinned_at, color, agent_release, commit_on_accept, model_policy, working_style, working_style_at, working_style_ref, dev_idle_enabled, dev_idle_auto_stop, dev_idle_minutes, stall_minutes, stuck_idle_minutes, start_nudge_minutes, idle_offline_enabled, idle_offline_minutes, wait_max_minutes, disable_auto_start, allow_direct_start, disable_auto_compact, created_at, need_devs, need_reason, need_at, brief, brief_by, brief_at, brief_headline, brief_look FROM projects WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.Remote, &p.WorkspaceID, &p.DocRoot, &p.AutoDispatch, &p.Hidden, &p.Pinned, &pinnedAt, &p.Color, &p.AgentRelease, &p.CommitOnAccept, &p.ModelPolicy, &p.WorkingStyle, &wsAt, &p.WorkingStyleRef, &p.DevIdleEnabled, &p.DevIdleAutoStop, &p.DevIdleMinutes, &p.StallMinutes, &p.StuckIdleMinutes, &p.StartNudgeMinutes, &p.IdleOfflineEnabled, &p.IdleOfflineMinutes, &p.WaitMaxMinutes, &p.DisableAutoStart, &p.AllowDirectStart, &p.DisableAutoCompact, &created, &p.NeedDevs, &p.NeedReason, &needAt, &p.Brief, &p.BriefBy, &briefAt, &p.BriefHeadline, &briefLook)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	p.CreatedAt = parseTS(created)
	p.PinnedAt = optTS(pinnedAt)
	p.WorkingStyleAt = wsTime(wsAt)
	p.NeedAt = optTS(needAt)
	p.BriefAt = optTS(briefAt)
	if v := blocks.Decode[[]string](briefLook); v != nil {
		p.BriefLook = *v
	}
	return p, err
}

// wsTime：项目工作方式修改时间（R-493），没改过时为 nil。
func wsTime(v string) *time.Time {
	if v == "" {
		return nil
	}
	t := parseTS(v)
	return &t
}

// SetProjectWorkingStyleByDecision 按用户批准的决策写入项目工作方式（R-493）：只在当前全文仍是 from 时写入（防止覆盖批准前的改动），
// 记下修改时间与依据的决策 D-x。返回 false 表示当前全文已不是 from，没有写。
func (s *Store) SetProjectWorkingStyleByDecision(ctx context.Context, projectID, from, to, ref string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET working_style = ?, working_style_at = ?, working_style_ref = ? WHERE id = ? AND working_style = ?`, to, ts(time.Now()), ref, projectID, from)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// SetProjectPinned 设置项目是否置顶（R-510）。
func (s *Store) SetProjectPinned(ctx context.Context, id string, pinned bool) error {
	pinnedAt := ""
	if pinned {
		pinnedAt = ts(time.Now())
	}
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET pinned = ?, pinned_at = ? WHERE id = ?`, pinned, pinnedAt, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ProjectColors：项目印可选的颜色（R-535），与网页 web/src/lib/projectColor.ts 的色板一一对应。
// 朱砂留给 kitestring 自己，不进自动取色池（自动取色在网页端按项目 ID 算，不存库）。
var ProjectColors = []string{"cinnabar", "amber", "slate", "ink", "violet", "indigo", "purple", "jade", "teal"}

// SetProjectColor 设置项目印的颜色（R-535）；color 为空表示恢复自动。不认识的色名整条拒绝。
func (s *Store) SetProjectColor(ctx context.Context, id, color string) error {
	if color != "" && !slices.Contains(ProjectColors, color) {
		return fmt.Errorf("项目颜色 %q 不在色板里，可选：%s，或留空恢复自动", color, strings.Join(ProjectColors, "、"))
	}
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET color = ? WHERE id = ?`, color, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateProject 修改项目名称、所属通知分组、方案文档根路径与各项设置。
func (s *Store) UpdateProject(ctx context.Context, p Project) error {
	pinnedAt := ""
	if p.Pinned {
		pinnedAt = ts(time.Now())
	}
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET name = ?, workspace_id = ?, doc_root = ?, auto_dispatch = ?, hidden = ?, pinned = ?, pinned_at = CASE WHEN ? = 1 AND pinned = 0 THEN ? WHEN ? = 0 THEN '' ELSE pinned_at END, agent_release = ?, commit_on_accept = ?, model_policy = ?, working_style_at = CASE WHEN working_style <> ? THEN ? ELSE working_style_at END, working_style_ref = CASE WHEN working_style <> ? THEN '' ELSE working_style_ref END, working_style = ?, dev_idle_enabled = ?, dev_idle_auto_stop = ?, dev_idle_minutes = ?, stall_minutes = ?, stuck_idle_minutes = ?, start_nudge_minutes = ?, idle_offline_enabled = ?, idle_offline_minutes = ?, wait_max_minutes = ?, disable_auto_start = ?, allow_direct_start = ?, disable_auto_compact = ? WHERE id = ?`, p.Name, nullStr(p.WorkspaceID), p.DocRoot, p.AutoDispatch, p.Hidden, p.Pinned, p.Pinned, pinnedAt, p.Pinned, p.AgentRelease, p.CommitOnAccept, p.ModelPolicy, p.WorkingStyle, ts(time.Now()), p.WorkingStyle, p.WorkingStyle, p.DevIdleEnabled, p.DevIdleAutoStop, p.DevIdleMinutes, p.StallMinutes, p.StuckIdleMinutes, p.StartNudgeMinutes, p.IdleOfflineEnabled, p.IdleOfflineMinutes, p.WaitMaxMinutes, p.DisableAutoStart, p.AllowDirectStart, p.DisableAutoCompact, p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MergeProject 把项目 src 并入 dst（R-51 / R-685）：目录映射、远端别名、会话、需求、决策、计划及全部关联表都改归 dst，然后删除 src。
// dst 没有 remote 而 src 有时，接过 src 的 remote；两者都有不同 remote 时，把 src 的 remote 登记为 dst 的合并别名，
// 避免旧目录活跃会话继续上报或新目录 / 新 worktree 使用旧 remote 时重建源项目。
func (s *Store) MergeProject(ctx context.Context, src, dst string) error {
	if src == dst {
		return errors.New("不能合并到自己")
	}
	return s.tx(ctx, func(t *sql.Tx) error {
		var srcRemote, dstRemote string
		if err := t.QueryRowContext(ctx, `SELECT remote FROM projects WHERE id = ?`, src).Scan(&srcRemote); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := t.QueryRowContext(ctx, `SELECT remote FROM projects WHERE id = ?`, dst).Scan(&dstRemote); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		// 迁移已有 remote 别名（支持链式合并 A→B→C）。
		if _, err := t.ExecContext(ctx, `UPDATE project_remotes SET project_id = ? WHERE project_id = ?`, dst, src); err != nil {
			return err
		}
		// 若 dst 在某台设备上已有默认路径，迁入 src 在该设备上的路径前先清掉 is_default，避免同项目同设备出现多个默认路径。
		if _, err := t.ExecContext(ctx, `
			UPDATE project_paths SET is_default = 0
			WHERE project_id = ? AND is_default = 1
			  AND device_id IN (SELECT device_id FROM project_paths WHERE project_id = ? AND is_default = 1)`, src, dst); err != nil {
			return err
		}
		for _, q := range []string{
			`UPDATE OR IGNORE project_paths SET project_id = ? WHERE project_id = ?`,
			`UPDATE OR IGNORE space_projects SET project_id = ? WHERE project_id = ?`,
			`UPDATE sessions SET project_id = ? WHERE project_id = ?`,
			`UPDATE requirements SET project_id = ? WHERE project_id = ?`,
			`UPDATE decisions SET project_id = ? WHERE project_id = ?`,
			`UPDATE plans SET project_id = ? WHERE project_id = ?`,
			`UPDATE grants SET project_id = ? WHERE project_id = ?`,
			`UPDATE arrangements SET project_id = ? WHERE project_id = ?`,
			`UPDATE shares SET project_id = ? WHERE project_id = ?`,
			`UPDATE handoffs SET project_id = ? WHERE project_id = ?`,
			`UPDATE relay_handoffs SET project_id = ? WHERE project_id = ?`,
			`UPDATE relay_auths SET project_id = ? WHERE project_id = ?`,
			`UPDATE away_events SET project_id = ? WHERE project_id = ?`,
			`UPDATE asset_baselines SET project_id = ? WHERE project_id = ?`,
			`UPDATE hook_events SET project_id = ? WHERE project_id = ?`,
			`UPDATE discussions SET project_id = ? WHERE project_id = ?`,
			`UPDATE OR IGNORE commits SET project_id = ? WHERE project_id = ?`,
			`UPDATE OR IGNORE asset_configs SET project_id = ? WHERE project_id = ?`,
			`UPDATE OR IGNORE morning_notes SET project_id = ? WHERE project_id = ?`,
		} {
			if _, err := t.ExecContext(ctx, q, dst, src); err != nil {
				return err
			}
		}
		for _, q := range []string{
			`DELETE FROM commits WHERE project_id = ?`,
			`DELETE FROM asset_configs WHERE project_id = ?`,
			`DELETE FROM stall_alerts WHERE project_id = ?`,
		} {
			if _, err := t.ExecContext(ctx, q, src); err != nil {
				return err
			}
		}
		// 同步分享里按「项目 ID/批次或类别」引用的资源库范围。
		srcPrefix := src + "/"
		dstPrefix := dst + "/"
		prefixRunes := utf8.RuneCountInString(srcPrefix)
		if _, err := t.ExecContext(ctx, `
			UPDATE OR IGNORE share_items
			SET ref = ? || substr(ref, ?)
			WHERE kind IN (?, ?) AND substr(ref, 1, ?) = ?`,
			dstPrefix, prefixRunes+1, ShareKindAssetBatch, ShareKindAssetCat, prefixRunes, srcPrefix); err != nil {
			return err
		}
		if _, err := t.ExecContext(ctx, `
			DELETE FROM share_items
			WHERE kind IN (?, ?) AND substr(ref, 1, ?) = ?`,
			ShareKindAssetBatch, ShareKindAssetCat, prefixRunes, srcPrefix); err != nil {
			return err
		}
		if err := mergeProjectAssetsTx(ctx, t, src, dst); err != nil {
			return err
		}
		if err := mergeProjectHooksTx(ctx, t, src, dst); err != nil {
			return err
		}
		if _, err := t.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, src); err != nil {
			return err
		}
		if srcRemote != "" {
			if dstRemote == "" {
				if _, err := t.ExecContext(ctx, `DELETE FROM project_remotes WHERE remote = ?`, srcRemote); err != nil {
					return err
				}
				if _, err := t.ExecContext(ctx, `UPDATE projects SET remote = ? WHERE id = ?`, srcRemote, dst); err != nil {
					return err
				}
			} else if srcRemote != dstRemote {
				if _, err := t.ExecContext(ctx, `INSERT OR REPLACE INTO project_remotes(remote, project_id, created_at) VALUES(?, ?, ?)`, srcRemote, dst, now()); err != nil {
					return err
				}
			}
		}
		if dstRemote != "" {
			if _, err := t.ExecContext(ctx, `DELETE FROM project_remotes WHERE remote = ?`, dstRemote); err != nil {
				return err
			}
		}
		return nil
	})
}

// mergeProjectAssetsTx 迁移 assets：非冲突行直接改归 dst，与 dst 已有 (batch, key) 冲突的行重命名 key（及 uid）后迁入，保留全部版本与审核且不留孤儿。
func mergeProjectAssetsTx(ctx context.Context, t *sql.Tx, src, dst string) error {
	if _, err := t.ExecContext(ctx, `UPDATE OR IGNORE assets SET project_id = ? WHERE project_id = ?`, dst, src); err != nil {
		return err
	}
	type conflict struct {
		id, batch, key, uid string
	}
	rows, err := t.QueryContext(ctx, `SELECT id, batch, key, uid FROM assets WHERE project_id = ? ORDER BY seq`, src)
	if err != nil {
		return err
	}
	var conflicts []conflict
	for rows.Next() {
		var c conflict
		if err := rows.Scan(&c.id, &c.batch, &c.key, &c.uid); err != nil {
			rows.Close()
			return err
		}
		conflicts = append(conflicts, c)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range conflicts {
		newKey, err := nextMergedAssetKeyTx(ctx, t, dst, c.batch, c.key)
		if err != nil {
			return err
		}
		newUID := c.uid
		if newUID != "" {
			newUID = newKey
		}
		if _, err := t.ExecContext(ctx, `UPDATE assets SET project_id = ?, key = ?, uid = ? WHERE id = ?`, dst, newKey, newUID, c.id); err != nil {
			return err
		}
	}
	return nil
}

func nextMergedAssetKeyTx(ctx context.Context, t *sql.Tx, dst, batch, key string) (string, error) {
	for i := 1; ; i++ {
		cand := key + "-merged"
		if i > 1 {
			cand = fmt.Sprintf("%s-merged-%d", key, i)
		}
		var n int
		if err := t.QueryRowContext(ctx, `SELECT COUNT(*) FROM assets WHERE project_id = ? AND batch = ? AND key = ?`, dst, batch, cand).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return cand, nil
		}
	}
}

// mergeProjectHooksTx 迁移 hooks：已撤销与不冲突的活跃 hook 直接改归 dst；与 dst 活跃 hook 同 slug 的生成不冲突的合法 slug 后迁入，保留 token、规则与事件。
func mergeProjectHooksTx(ctx context.Context, t *sql.Tx, src, dst string) error {
	if _, err := t.ExecContext(ctx, `UPDATE hooks SET project_id = ? WHERE project_id = ? AND state = ?`, dst, src, HookStateRevoked); err != nil {
		return err
	}
	if _, err := t.ExecContext(ctx, `UPDATE OR IGNORE hooks SET project_id = ? WHERE project_id = ? AND state != ?`, dst, src, HookStateRevoked); err != nil {
		return err
	}
	type conflict struct {
		id, slug string
	}
	rows, err := t.QueryContext(ctx, `SELECT id, slug FROM hooks WHERE project_id = ? ORDER BY created_at`, src)
	if err != nil {
		return err
	}
	var conflicts []conflict
	for rows.Next() {
		var c conflict
		if err := rows.Scan(&c.id, &c.slug); err != nil {
			rows.Close()
			return err
		}
		conflicts = append(conflicts, c)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range conflicts {
		newSlug, err := nextMergedHookSlugTx(ctx, t, dst, c.slug)
		if err != nil {
			return err
		}
		if _, err := t.ExecContext(ctx, `UPDATE hooks SET project_id = ?, slug = ? WHERE id = ?`, dst, newSlug, c.id); err != nil {
			return err
		}
	}
	return nil
}

func nextMergedHookSlugTx(ctx context.Context, t *sql.Tx, dst, slug string) (string, error) {
	const maxLen = 48
	for i := 2; ; i++ {
		suffix := fmt.Sprintf("-%d", i)
		base := slug
		if len(base)+len(suffix) > maxLen {
			base = strings.TrimRight(base[:maxLen-len(suffix)], "-_")
			if base == "" {
				base = "hook"
			}
		}
		cand := base + suffix
		var n int
		if err := t.QueryRowContext(ctx, `SELECT COUNT(*) FROM hooks WHERE project_id = ? AND slug = ? AND state != ?`, dst, cand, HookStateRevoked).Scan(&n); err != nil {
			return "", err
		}
		if n == 0 {
			return cand, nil
		}
	}
}

// ListWorkspaces 列出全部工作空间。
func (s *Store) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, notify, created_at FROM workspaces ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Workspace{}
	for rows.Next() {
		var w Workspace
		var notify, created string
		if err := rows.Scan(&w.ID, &w.Name, &notify, &created); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(notify), &w.Notify)
		w.CreatedAt = parseTS(created)
		out = append(out, w)
	}
	return out, rows.Err()
}

// SaveWorkspace 新建（ID 为空）或更新工作空间。
func (s *Store) SaveWorkspace(ctx context.Context, w Workspace) (Workspace, error) {
	notify, _ := json.Marshal(w.Notify)
	if w.ID == "" {
		w.ID = protocol.NewID()
		w.CreatedAt = time.Now()
		_, err := s.db.ExecContext(ctx, `INSERT INTO workspaces(id, name, notify, created_at) VALUES(?, ?, ?, ?)`, w.ID, w.Name, string(notify), ts(w.CreatedAt))
		return w, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE workspaces SET name = ?, notify = ? WHERE id = ?`, w.Name, string(notify), w.ID)
	if err != nil {
		return w, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return w, ErrNotFound
	}
	return w, nil
}

// DeleteWorkspace 删除工作空间，其下项目变为未归属。
func (s *Store) DeleteWorkspace(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM workspaces WHERE id = ?`, id)
	return err
}

// WorkspaceForProject 返回项目所属工作空间；未归属时返回 ErrNotFound。
func (s *Store) WorkspaceForProject(ctx context.Context, projectID string) (Workspace, error) {
	var w Workspace
	var notify, created string
	err := s.db.QueryRowContext(ctx, `SELECT w.id, w.name, w.notify, w.created_at FROM workspaces w JOIN projects p ON p.workspace_id = w.id WHERE p.id = ?`, projectID).
		Scan(&w.ID, &w.Name, &notify, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	_ = json.Unmarshal([]byte(notify), &w.Notify)
	w.CreatedAt = parseTS(created)
	return w, err
}

// SetNeedDevs 记下 / 清除（n = 0）PM 请你开开发会话的提醒（R-87）。
func (s *Store) SetNeedDevs(ctx context.Context, projectID string, n int, reason string) error {
	at := ""
	if n > 0 {
		at = now()
	} else {
		reason = ""
	}
	_, err := s.db.ExecContext(ctx, `UPDATE projects SET need_devs = ?, need_reason = ?, need_at = ? WHERE id = ?`, n, reason, at, projectID)
	return err
}

// SetBrief 写入 / 清除（text 为空）PM 给你的简报（R-113）。
func (s *Store) SetBrief(ctx context.Context, projectID, text, by, headline string, look []string) error {
	at := ""
	if text != "" || headline != "" || len(look) > 0 {
		at = now()
	} else {
		by = ""
	}
	_, err := s.db.ExecContext(ctx, `UPDATE projects SET brief = ?, brief_by = ?, brief_at = ?, brief_headline = ?, brief_look = ? WHERE id = ?`, text, by, at, headline, blocks.Encode(look), projectID)
	return err
}

func optTS(v string) *time.Time {
	if v == "" {
		return nil
	}
	t := parseTS(v)
	return &t
}

// ProjectPath 描述项目在某台设备上的本地目录映射（R-627）。
type ProjectPath struct {
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	Path       string `json:"path"`
	ProjectID  string `json:"project_id"`
	IsDefault  bool   `json:"is_default"`
	Confirmed  bool   `json:"confirmed"`
	IsWorktree bool   `json:"is_worktree"`
}

// ListProjectPaths 列出项目在各设备上的目录映射（过滤已删除设备，默认与已确认路径靠前，R-627）。
func (s *Store) ListProjectPaths(ctx context.Context, projectID string) ([]ProjectPath, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT pp.device_id, d.name, pp.path, pp.project_id, pp.is_default, pp.confirmed
		FROM project_paths pp
		JOIN devices d ON d.id = pp.device_id
		WHERE pp.project_id = ? AND d.deleted = 0
		ORDER BY d.name, pp.is_default DESC, pp.confirmed DESC, pp.path`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProjectPath{}
	for rows.Next() {
		var p ProjectPath
		if err := rows.Scan(&p.DeviceID, &p.DeviceName, &p.Path, &p.ProjectID, &p.IsDefault, &p.Confirmed); err != nil {
			return nil, err
		}
		p.IsWorktree = protocol.IsTempWorktreePath(p.Path)
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetProjectPath 新增或更新项目在指定设备上的本机目录映射（R-627）。
// 当 isDefault 为真时，会取消该设备同项目其他路径的默认标记。
func (s *Store) SetProjectPath(ctx context.Context, projectID, deviceID, dir string, isDefault, confirmed bool) error {
	dir = strings.TrimSpace(dir)
	if dir == "" || !protocol.IsAbsPath(dir) {
		return errors.New("请填写绝对路径")
	}
	return s.tx(ctx, func(t *sql.Tx) error {
		if isDefault {
			if _, err := t.ExecContext(ctx, `UPDATE project_paths SET is_default = 0 WHERE project_id = ? AND device_id = ?`, projectID, deviceID); err != nil {
				return err
			}
		}
		_, err := t.ExecContext(ctx, `
			INSERT INTO project_paths(device_id, path, project_id, is_default, confirmed)
			VALUES(?, ?, ?, ?, ?)
			ON CONFLICT(device_id, path) DO UPDATE SET
				project_id = excluded.project_id,
				is_default = CASE WHEN excluded.is_default = 1 THEN 1 ELSE project_paths.is_default END,
				confirmed = CASE WHEN excluded.confirmed = 1 THEN 1 ELSE project_paths.confirmed END`,
			deviceID, dir, projectID, isDefault, confirmed)
		return err
	})
}

// DeleteProjectPath 删除项目在指定设备上的某条本机目录映射（R-627）。
func (s *Store) DeleteProjectPath(ctx context.Context, projectID, deviceID, dir string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM project_paths WHERE project_id = ? AND device_id = ? AND path = ?`, projectID, deviceID, strings.TrimSpace(dir))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// BestProjectPath 返回项目在目标设备上的首选主目录（R-627）：
// 优先 is_default > confirmed > 非临时 worktree 路径；返回路径列表（按优先级排序）供校验是否存在。
func (s *Store) BestProjectPath(ctx context.Context, projectID, deviceID string) ([]ProjectPath, error) {
	all, err := s.ListProjectPaths(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var devPaths []ProjectPath
	for _, p := range all {
		if p.DeviceID == deviceID {
			devPaths = append(devPaths, p)
		}
	}
	// 目录名和项目名一致的优先（R-743）：项目在设备上跑过会话的各个目录都会被登记，
	// 没标默认、没确认时若只按路径长短挑，rollcall-G22 会压过 rollcall-squad。
	projName := ""
	if proj, perr := s.GetProject(ctx, projectID); perr == nil {
		projName = strings.TrimSpace(proj.Name)
	}
	nameMatch := func(path string) bool {
		return projName != "" && strings.EqualFold(protocol.PathBase(path), projName)
	}
	sort.SliceStable(devPaths, func(i, j int) bool {
		a, b := devPaths[i], devPaths[j]
		if a.IsDefault != b.IsDefault {
			return a.IsDefault
		}
		if a.IsWorktree != b.IsWorktree {
			return !a.IsWorktree
		}
		if a.Confirmed != b.Confirmed {
			return a.Confirmed
		}
		if am, bm := nameMatch(a.Path), nameMatch(b.Path); am != bm {
			return am
		}
		return len(a.Path) < len(b.Path)
	})
	return devPaths, nil
}

// ListDeviceProjectRoots 返回该设备上所有已知项目的父目录列表（用于跨设备扫描新项目候选目录，R-627）。
func (s *Store) ListDeviceProjectRoots(ctx context.Context, deviceID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path FROM project_paths WHERE device_id = ?`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	var roots []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		if protocol.IsTempWorktreePath(p) {
			continue
		}
		parent := protocol.PathDir(p)
		if parent == "" {
			continue
		}
		key := strings.ToLower(parent)
		if !seen[key] {
			seen[key] = true
			roots = append(roots, parent)
		}
	}
	return roots, rows.Err()
}
