package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// 会话状态（requirements.md 4.1，推导规则见 hook-matrix.md 第 5 节）。
const (
	StateRunning      = "running"
	StateWaitApproval = "waiting_approval"
	StateWaitReply    = "waiting_reply"
	StateBackground   = "background" // 本轮已结束，但还有后台任务在跑（例如等 CI、后台子 Agent）
	StateParked       = "parked"     // 待命：Agent 用 ks wait 挂着，你在 Kitestring 答复 / 验收 / 留言后它立刻继续
	StateIdle         = "idle"
	StateEnded        = "ended"
	StateLost         = "lost"
)

// Session 是一个 agent 实例会话。
type Session struct {
	Key              string     `json:"key"`
	Tool             string     `json:"tool"`
	SessionID        string     `json:"session_id"`
	DeviceID         string     `json:"device_id"`
	DeviceName       string     `json:"device_name"`
	DeviceHostname   string     `json:"-"` // 从 devices 表联查，供名册 / 工人池使用（R-430），不改变 /api/sessions 既有结构
	DevicePlatform   string     `json:"-"`
	DeviceVersion    string     `json:"-"`
	DeviceOnline     bool       `json:"-"`
	ProjectID        string     `json:"project_id,omitempty"`
	ProjectName      string     `json:"project_name,omitempty"`
	Client           string     `json:"client"`
	Terminal         string     `json:"terminal,omitempty"`    // 所属终端窗口名（tmux 会话:窗口名或终端应用名，R-644）
	Profile          string     `json:"profile,omitempty"`     // Claude 配置显示名（R-240）；默认目录为空
	ProfileDir       string     `json:"profile_dir,omitempty"` // CLAUDE_CONFIG_DIR 路径
	Launcher         string     `json:"launcher,omitempty"`    // 用户配的启动命令，如 claude-x
	Model            string     `json:"model"`
	Cwd              string     `json:"cwd"`
	Branch           string     `json:"branch"`
	Dirty            int        `json:"dirty"`
	State            string     `json:"state"`
	StateDetail      string     `json:"state_detail"`
	WaitKind         string     `json:"wait_kind" enum:",approval,question"` // 在等你什么（R-239）：approval 等你授权，question 用提问工具在问你；由 hook 事件定，不看文字
	ApprovalInferred bool       `json:"approval_inferred,omitempty"`         // 是否为根据主线程长时间无结果推测的等待确认（R-644）
	LastPrompt       string     `json:"last_prompt"`
	FirstPrompt      string     `json:"first_prompt,omitempty"`
	Summary          string     `json:"summary"`
	StateSince       time.Time  `json:"state_since"` // 当前状态开始的时间
	Turns            int        `json:"turns"`       // 用户提交过的轮数
	TurnTools        int        `json:"turn_tools"`  // 本轮工具调用次数
	LastTool         string     `json:"last_tool"`   // 最近一次工具动作简述
	LastToolAt       *time.Time `json:"last_tool_at,omitempty"`
	Subagents        int        `json:"subagents"` // 正在运行的子 agent 数
	PermMode         string     `json:"permission_mode"`
	Compactions      int        `json:"compactions"`
	Worktree         bool       `json:"worktree"`
	Activity         []int      `json:"activity"` // 最近 60 分钟每 5 分钟的事件数，旧 → 新
	Title            string     `json:"title"`    // 模型生成的会话标题：此刻在做什么，每轮可能变
	// Name / Note：会话自报的名字和一句说明（R-416），和模型生成的 Title 分开存、不被覆盖；没自报时 Name 是接入项目时定下的默认名（目录名-工具）
	Name       string `json:"name"`
	NameCustom bool   `json:"name_custom,omitempty"`
	Note       string `json:"note"`
	DigestDone string `json:"digest_done"` // 等你回复时：这一轮做了什么（模型摘要）
	// ReplyAsk：最后一条回复像在问你时它的最后一段（R-117）。只给 ks wait 提醒会话「请提决策」用，不给网页（R-239：待处理只认明确记录）
	ReplyAsk         string           `json:"-"`
	StartedAt        time.Time        `json:"started_at"`
	LastActiveAt     time.Time        `json:"last_active_at"`
	EndedAt          *time.Time       `json:"ended_at,omitempty"`
	Instance         string           `json:"-"`                                         // 最新的终端（agent 进程）；同一对话可能在多个终端同时打开
	PrevInstance     string           `json:"-"`                                         // 被取代、可能仍开着的较早终端
	OtherTerminal    bool             `json:"other_terminal"`                            // 另有一个较早的终端也开着这个对话
	DoneAt           *time.Time       `json:"done_at,omitempty"`                         // 你手动标为已完成；你再给它发消息时自动清除
	Parked           bool             `json:"parked"`                                    // Agent 用 ks wait 挂起等你的答复 / 验收 / 留言
	ParkedUntil      *time.Time       `json:"parked_until,omitempty"`                    // 挂起最长等到什么时候（R-74）
	ToolsStale       string           `json:"tools_stale"`                               // 会话里的 Kitestring 工具（MCP）是升级前的版本时为该版本，最新时为空（R-59）
	ContextTokens    int              `json:"context_tokens"`                            // 最近一轮结束时的上下文 token 数（R-60）
	ContextMax       int              `json:"context_max"`                               // 上下文窗口；不知道时为 0
	Background       bool             `json:"background"`                                // 桌面应用自己在后台发起的任务（如 Codex 的项目建议），不是你的对话：不进工作台与各种计数、不参与指派（R-179）
	Role             string           `json:"role" enum:",aide,advisor,reviewer,pm,dev"` // 会话身份（R-82、R-190）：主助理 aide、顾问 advisor、评审 reviewer、主调度 pm、开发 dev，空为无身份
	RecentTools      []ToolAct        `json:"recent_tools"`                              // 最近几次工具调用，旧 → 新（工作台滚动展示）
	Ticks            []time.Time      `json:"ticks"`                                     // 主会话近 10 分钟的工具调用时刻，旧 → 新，最多 maxSessionTicks 个（工作台时间线，R-170）
	Tasks            []BgTask         `json:"tasks"`                                     // 在跑的后台任务：后台 shell 与子代理（R-162），开始早的在前
	Requirements     []RequirementRef `json:"requirements"`
	PendingDecisions int              `json:"pending_decisions"`
	RetiredAt        *time.Time       `json:"retired_at,omitempty"` // 被新会话接任后交出身份的时间（R-224、R-229）：不再挂 ks wait、不再被唤醒
	IdleAt           *time.Time       `json:"idle_at,omitempty"`    // 开发会话待命超时的时间（R-229）：待命超过项目设置的时长、没有排给它的需求；提示收尾，不再送订阅事件
	// 空等下线（R-272）：常驻会话连续空等（ks wait 超时续等，期间没有要动手的事、你也没发消息）的起点
	IdleWaitSince *time.Time `json:"idle_wait_since,omitempty"`
	// OfflineAt：空等累计超过项目设置的时长后，纸鸢叫它写交接下线的时间（R-272）。身份保留（点名给它的消息照常入队，接任时转给新会话），
	// 不再挂 ks wait、Stop hook 不拦、不送订阅事件；新会话 ks role 接任或它自己重新 ks role 时清除
	OfflineAt *time.Time `json:"offline_at,omitempty"`
	// StoppedAt：用户在工作台上让会话停下的时间（R-291）。之后是「停下中」：Stop hook 不拦；停下提醒、它自己提的决策的答复、
	// 用户直接发给它的话照常送达，其他点名消息先排队。写完交接或结束本轮不再待命时记为已下线（OfflineAt），之后只排队，
	// 新会话接任时转过去。和 OfflineAt 一起清除
	StoppedAt *time.Time `json:"stopped_at,omitempty"`
	// KeepOnlineUntil：用户在工作台手动设定的锁定在线截止时间（R-421）；期间统一拦 Stop 要求挂 ks wait、豁免空等下线，停下会话或取消时清除
	KeepOnlineUntil *time.Time `json:"keep_online_until,omitempty"`
	// RelayExemptUntil / Reason / By：主调度或用户批准的长任务豁免换班催促截止时间、理由与批准人（R-437 / D-5932）；
	// 豁免期间不发 1/2/3 档上下文换班催促，仅保留工具自身自动压缩。
	RelayExemptUntil  *time.Time `json:"relay_exempt_until,omitempty"`
	RelayExemptReason string     `json:"relay_exempt_reason,omitempty"`
	RelayExemptBy     string     `json:"relay_exempt_by,omitempty"`
	// LastUserInputAt：真实的用户亲手输入时间（排除 SourceAuto、resume、compact 与 relay 自动拉起首轮，R-438 / D-5932），
	// 用于换班指令防打断保护（近 10 分钟内有用户输入转入网页「待处理」待确认）。
	LastUserInputAt *time.Time `json:"last_user_input_at,omitempty"`
	// KillAfterStop / KillCloseTerminal / KillBgTasks：用户选了「收尾后结束」等待写完交接或本轮结束后自动结束进程（R-592）。
	KillAfterStop     bool `json:"kill_after_stop,omitempty"`
	KillCloseTerminal bool `json:"kill_close_terminal,omitempty"`
	KillBgTasks       bool `json:"kill_bg_tasks,omitempty"`
	// AutoStarted：是否由纸鸢自动开启（R-627），用于统计单台设备同时开启的活跃会话数与界面轻标。
	AutoStarted bool `json:"auto_started,omitempty"`
	// LaunchMode：会话实际运行方式（rex / exec / acp；手开或旧记录为空）。以创建时记录为准，设备偏好以后改了也不变。
	LaunchMode string `json:"launch_mode,omitempty" enum:",terminal,rex,exec,acp" doc:"会话实际运行方式：rex 纸鸢在 Rex 终端里开启（原生终端会话，不托管进程）；exec / acp 纸鸢托管的后台进程；空为手开或旧记录"`
	// FullAccess：是否由纸鸢以完整访问权限启动（Codex Rex 可写会话在开启「默认完整访问」时记录；设备开关变更不影响已有会话）。
	FullAccess bool `json:"full_access,omitempty" doc:"会话启动时是否启用了 Codex 默认完整访问权限"`
	// StuckKind / StuckAt：会话卡住的提醒记录（R-665）：idle 长时间空闲（空闲且未待命超过项目设置的时长），context 上下文超限
	// （上下文超过所用模型的上限）。纸鸢提醒时记下，会话恢复后清空；同一次卡住只提醒一次。
	StuckKind string     `json:"stuck_kind,omitempty" enum:",idle,context,stalled,silent" doc:"会话卡住的类型（R-665、R-679、R-714）：idle 主调度 / 主助理无进展（既没在运行也没待命），context 上下文超限，stalled 进行中需求的处理会话无进展，silent 运行中却连续 20 分钟没有任何事件；未卡住为空"`
	StuckAt   *time.Time `json:"stuck_at,omitempty" doc:"idle / context：纸鸢最近一次提醒的时间；stalled：无进展的起点；silent：最后一个事件的时间（R-665、R-679、R-714）"`
	// 以下由 Hub 在返回会话列表 / 详情时按设备连接与能力动态填充（不存库，R-592）。
	RemoteKill        bool   `json:"remote_kill,omitempty"`          // 是否支持且此刻可执行远程结束
	RemoteKillReason  string `json:"remote_kill_reason,omitempty"`   // 不可远程结束时的原因（如「设备离线」「该会话不支持远程结束」）
	RemoteKillTerm    bool   `json:"remote_kill_terminal"`           // 所在设备是否支持同时关闭终端（macOS / Linux 为 true，Windows 为 false）
	RemoteKillBgCount int    `json:"remote_kill_bg_count,omitempty"` // 会话开出、仍在跑的后台任务数（不含 ks wait，D-9947）
	TerminalCount     int    `json:"terminal_count,omitempty"`       // 记录到的终端实例数（同一对话多终端打开时 > 1）
	// 以下由 Hub 按设备运行态能力、宿主版本、授权与项目策略动态计算（不存库，R-904）。
	SupportsAutoCompact bool                         `json:"supports_auto_compact,omitempty" doc:"当前会话是否支持按申请自动压缩上下文（R-904）"`
	AutoCompactReason   string                       `json:"auto_compact_reason,omitempty" doc:"当前无法按申请自动压缩的原因（给人看，R-904）"`
	Compact             *protocol.CompactRequestView `json:"compact,omitempty" doc:"最近一条按申请压缩上下文的状态与结果（R-904）"`
	// 以下由 Hub 为统一会话工作区按批动态填充（不存 sessions 表，缺字段时前端保守降级，R-905）。
	DeliveryCap       *SessionDeliveryCap `json:"delivery_cap,omitempty"`
	WorkspacePinned   bool                `json:"workspace_pinned,omitempty"`
	WorkspacePinnedAt *time.Time          `json:"workspace_pinned_at,omitempty"`
	ReadCursorAt      *time.Time          `json:"read_cursor_at,omitempty"`
	UnreadCount       int                 `json:"unread_count,omitempty"`
	LastInteractionAt *time.Time          `json:"last_interaction_at,omitempty"`
	LastPreview       string              `json:"last_preview,omitempty"`
	LastPreviewKind   string              `json:"last_preview_kind,omitempty" enum:",reply,user,ask"`
}

// SessionDeliveryCap 描述会话此刻接收网页指令的真实能力与排队可编辑边界（R-905）。
type SessionDeliveryCap struct {
	Mode                string `json:"mode" enum:"acp_immediate,rex_queue,standby_wake,busy_queue,compact_paused,next_turn_only,offline_queue,readonly"`
	CanSend             bool   `json:"can_send"`
	CanWakeNow          bool   `json:"can_wake_now"`
	CanCancelTurn       bool   `json:"can_cancel_turn"`
	QueueMutable        bool   `json:"queue_mutable"`
	QueueReadonlyReason string `json:"queue_readonly_reason,omitempty"`
	Label               string `json:"label"`
	Reason              string `json:"reason"`
	TargetHint          string `json:"target_hint,omitempty"`
}

// KeepOnlineActive 表示会话在 now 时刻是否处于锁定在线状态（R-421）。
func (x Session) KeepOnlineActive(now time.Time) bool {
	return x.KeepOnlineUntil != nil && x.KeepOnlineUntil.After(now)
}

// RelayExemptActive 表示会话在 now 时刻是否处于长任务豁免换班催促状态（R-437）。
func (x Session) RelayExemptActive(now time.Time) bool {
	return x.RelayExemptUntil != nil && x.RelayExemptUntil.After(now)
}

// DisplayName 是称呼会话的名字（R-416）：自报的 / 默认的名字优先，没有时用模型生成的标题，都没有时用设备与工具。
func (x Session) DisplayName() string {
	if x.Name != "" {
		return x.Name
	}
	if x.Title != "" {
		return x.Title
	}
	return x.DeviceName + " 上的 " + x.Tool + " 会话"
}

// BgTask 是会话下一个在跑的后台任务（R-162）：只有类型、标签、开始时间与最近动作，不含命令输出与对话内容。
type BgTask struct {
	ID           string      `json:"id"`                      // 子代理为 agent_id；后台 shell 为 daemon 给的进程标识
	Kind         string      `json:"kind" enum:"shell,agent"` // shell 后台命令；agent 子代理
	Label        string      `json:"label"`                   // 后台命令的描述或命令（截断）；子代理的任务描述
	AgentType    string      `json:"agent_type,omitempty"`    // 子代理类型（Explore、general-purpose…）
	StartedAt    time.Time   `json:"started_at"`
	LastAction   string      `json:"last_action,omitempty"` // 子代理最近一次工具动作
	LastActionAt *time.Time  `json:"last_action_at,omitempty"`
	Ticks        []time.Time `json:"ticks"` // 近 10 分钟的工具调用时刻（子代理），旧 → 新
}

// 子代理没收到 SubagentStop（被中断等）时，这么久没有动作就不再算在跑。
const agentTaskIdle = 30 * time.Minute

// LiveTasks 去掉久无动作的子代理、过期的刻度。
func LiveTasks(ts []BgTask, now time.Time) []BgTask {
	out := []BgTask{}
	for _, t := range ts {
		if t.Kind == "agent" {
			last := t.StartedAt
			if t.LastActionAt != nil && t.LastActionAt.After(last) {
				last = *t.LastActionAt
			}
			if now.Sub(last) > agentTaskIdle {
				continue
			}
		}
		ticks := []time.Time{}
		for _, at := range t.Ticks {
			if now.Sub(at) <= 10*time.Minute {
				ticks = append(ticks, at)
			}
		}
		t.Ticks = ticks
		out = append(out, t)
	}
	return out
}

// ToolAct 是一次工具调用的简述。
type ToolAct struct {
	Label string    `json:"label"`
	At    time.Time `json:"at"`
}

// RequirementRef 是会话卡片上显示的需求引用。
type RequirementRef struct {
	ID     string `json:"id"`
	Code   string `json:"code"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

const sessionSelect = `SELECT s.key, s.tool, s.session_id, s.device_id, d.name, d.hostname, d.platform, d.version, d.online, COALESCE(s.project_id, ''), COALESCE(p.name, ''),
	s.client, s.terminal, s.profile, s.profile_dir, s.launcher, s.model, s.cwd, s.branch, s.dirty, s.state, s.state_detail, s.wait_kind, s.approval_inferred, s.last_prompt, s.first_prompt, s.summary,
	s.state_since, s.turns, s.turn_tools, s.last_tool, s.last_tool_at, s.subagents, s.perm_mode, s.compactions, s.worktree,
	s.title, s.name, s.name_custom, s.note, s.digest_done, s.reply_ask, s.instance, s.prev_instance, s.done_at, s.parked, s.parked_until, s.tools_stale, s.context_tokens, s.context_max, s.role, s.tasks, s.background, s.retired_at, s.idle_at, s.idle_wait_since, s.offline_at, s.stopped_at,
	s.started_at, s.last_active_at, s.ended_at, s.keep_online_until, s.relay_exempt_until, COALESCE(s.relay_exempt_reason, ''), COALESCE(s.relay_exempt_by, ''), s.last_user_input_at, s.kill_after_stop, s.kill_close_terminal, s.kill_bg_tasks, s.auto_started, s.launch_mode, s.full_access, s.stuck_kind, s.stuck_at
	FROM sessions s JOIN devices d ON d.id = s.device_id LEFT JOIN projects p ON p.id = s.project_id`

func scanSession(row interface{ Scan(...any) error }) (Session, error) {
	var x Session
	var started, active, since, toolAt, doneAt, parkedUntil, tasks, retired, idle, idleWait, offline, stopped, stuckAt string
	var ended, keepOnlineUntil, relayExemptUntil, lastUserInputAt sql.NullString
	err := row.Scan(&x.Key, &x.Tool, &x.SessionID, &x.DeviceID, &x.DeviceName, &x.DeviceHostname, &x.DevicePlatform, &x.DeviceVersion, &x.DeviceOnline, &x.ProjectID, &x.ProjectName,
		&x.Client, &x.Terminal, &x.Profile, &x.ProfileDir, &x.Launcher, &x.Model, &x.Cwd, &x.Branch, &x.Dirty, &x.State, &x.StateDetail, &x.WaitKind, &x.ApprovalInferred, &x.LastPrompt, &x.FirstPrompt, &x.Summary,
		&since, &x.Turns, &x.TurnTools, &x.LastTool, &toolAt, &x.Subagents, &x.PermMode, &x.Compactions, &x.Worktree,
		&x.Title, &x.Name, &x.NameCustom, &x.Note, &x.DigestDone, &x.ReplyAsk, &x.Instance, &x.PrevInstance, &doneAt, &x.Parked, &parkedUntil, &x.ToolsStale, &x.ContextTokens, &x.ContextMax, &x.Role, &tasks, &x.Background, &retired, &idle, &idleWait, &offline, &stopped,
		&started, &active, &ended, &keepOnlineUntil, &relayExemptUntil, &x.RelayExemptReason, &x.RelayExemptBy, &lastUserInputAt, &x.KillAfterStop, &x.KillCloseTerminal, &x.KillBgTasks, &x.AutoStarted, &x.LaunchMode, &x.FullAccess, &x.StuckKind, &stuckAt)
	x.Tasks = []BgTask{}
	if tasks != "" && tasks != "[]" {
		_ = json.Unmarshal([]byte(tasks), &x.Tasks)
		x.Tasks = LiveTasks(x.Tasks, time.Now())
	}
	x.StartedAt = parseTS(started)
	x.StateSince = parseTS(since)
	if toolAt != "" {
		t := parseTS(toolAt)
		x.LastToolAt = &t
	}
	x.Activity = []int{}
	x.RecentTools = []ToolAct{}
	x.Ticks = []time.Time{}
	x.OtherTerminal = x.PrevInstance != ""
	if doneAt != "" {
		t := parseTS(doneAt)
		x.DoneAt = &t
	}
	if parkedUntil != "" && x.Parked {
		t := parseTS(parkedUntil)
		x.ParkedUntil = &t
	}
	if retired != "" {
		t := parseTS(retired)
		x.RetiredAt = &t
	}
	if idle != "" {
		t := parseTS(idle)
		x.IdleAt = &t
	}
	x.IdleWaitSince, x.OfflineAt, x.StoppedAt = optTS(idleWait), optTS(offline), optTS(stopped)
	x.StuckAt = optTS(stuckAt)
	x.LastActiveAt = parseTS(active)
	x.EndedAt = parseNullTS(ended)
	x.KeepOnlineUntil = parseNullTS(keepOnlineUntil)
	x.RelayExemptUntil = parseNullTS(relayExemptUntil)
	x.LastUserInputAt = parseNullTS(lastUserInputAt)
	x.Requirements = []RequirementRef{}
	return x, err
}

// GetSession 按会话键读取会话。
func (s *Store) GetSession(ctx context.Context, key string) (Session, error) {
	x, err := scanSession(s.db.QueryRowContext(ctx, sessionSelect+` WHERE s.key = ?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	if err != nil {
		return x, err
	}
	err = s.fillSessionLinks(ctx, []*Session{&x})
	return x, err
}

// GetSessions 按会话键一次读取一批会话（含关联字段，同 GetSession）；查不到的不在结果里（R-382）。
func (s *Store) GetSessions(ctx context.Context, keys []string) (map[string]*Session, error) {
	var list []*Session
	err := eachChunk(keys, func(ph string, args []any) error {
		rows, err := s.db.QueryContext(ctx, sessionSelect+` WHERE s.key IN (`+ph+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanSession(rows)
			if err != nil {
				return err
			}
			list = append(list, &x)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if err := s.fillSessionLinks(ctx, list); err != nil {
		return nil, err
	}
	out := make(map[string]*Session, len(list))
	for _, x := range list {
		out[x.Key] = x
	}
	return out, nil
}

// ListSessions 列出 activeWithin 内活跃过的会话，以及更早但仍有待答复决策的会话。
// background 为假时不含后台任务（工作台与各种计数用），为真时只列后台任务（⌘K 里找它们，R-179）。
func (s *Store) ListSessions(ctx context.Context, activeWithin time.Duration, background bool) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, sessionSelect+` WHERE s.background = ? AND (s.last_active_at >= ? OR s.key IN (SELECT session_key FROM decisions WHERE status = 'pending'))
		ORDER BY s.last_active_at DESC`, background, ts(time.Now().Add(-activeWithin)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ptrs := make([]*Session, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	return out, s.fillSessionLinks(ctx, ptrs)
}

// fillSessionLinks 补会话的关联需求、待答决策数、活跃度、最近动作与时间线刻度。
// 关联需求、待答数、活跃度按批查回来（R-382：原来每个会话各查几次，会话列表一次请求查库近百次）；
// 最近动作和刻度只有没结束的会话要，仍逐个查（每个都只取最近十几条）。
func (s *Store) fillSessionLinks(ctx context.Context, list []*Session) error {
	if err := s.fillSessionBatch(ctx, list); err != nil {
		return err
	}
	for _, x := range list {
		if x.State != StateEnded {
			if err := s.fillRecentTools(ctx, x); err != nil {
				return err
			}
			if err := s.fillTicks(ctx, x); err != nil {
				return err
			}
		}
	}
	return nil
}

// fillSessionBatch 按批补关联需求（按关联先后）、待答决策数和活跃度，对应逐个的 fillReqRefs、待答计数和 fillActivity。
func (s *Store) fillSessionBatch(ctx context.Context, list []*Session) error {
	if len(list) == 0 {
		return nil
	}
	byKey := make(map[string][]*Session, len(list))
	keys := make([]string, 0, len(list))
	now := time.Now()
	from := now.Add(-activityBuckets * activityStep)
	var activeKeys []string
	for _, x := range list {
		if _, ok := byKey[x.Key]; !ok {
			keys = append(keys, x.Key)
			if !x.LastActiveAt.Before(from) {
				activeKeys = append(activeKeys, x.Key)
			}
		}
		byKey[x.Key] = append(byKey[x.Key], x)
		x.Activity = make([]int, activityBuckets)
		x.PendingDecisions = 0
	}
	err := eachChunk(keys, func(ph string, args []any) error {
		rows, err := s.db.QueryContext(ctx, `SELECT rs.session_key, r.id, r.seq, r.title, r.status FROM requirement_sessions rs JOIN requirements r ON r.id = rs.requirement_id
			WHERE rs.session_key IN (`+ph+`) ORDER BY rs.linked_at`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var r RequirementRef
			var seq int
			if err := rows.Scan(&k, &r.ID, &seq, &r.Title, &r.Status); err != nil {
				return err
			}
			r.Code = reqCode(seq)
			for _, x := range byKey[k] {
				x.Requirements = append(x.Requirements, r)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		rows, err = s.db.QueryContext(ctx, `SELECT session_key, COUNT(*) FROM decisions WHERE session_key IN (`+ph+`) AND status = 'pending' GROUP BY session_key`, args...)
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
			for _, x := range byKey[k] {
				x.PendingDecisions = n
			}
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	return eachChunk(activeKeys, func(ph string, args []any) error {
		rows, err := s.db.QueryContext(ctx, `SELECT session_key, time FROM events WHERE session_key IN (`+ph+`) AND time >= ? AND name <> 'KsTasks'`, append(args, ts(from))...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k, t string
			if err := rows.Scan(&k, &t); err != nil {
				return err
			}
			i := int(parseTS(t).Sub(from) / activityStep)
			if i < 0 || i >= activityBuckets {
				continue
			}
			for _, x := range byKey[k] {
				x.Activity[i]++
			}
		}
		return rows.Err()
	})
}

// fillReqRefs 补会话关联的需求（按关联先后）。
func (s *Store) fillReqRefs(ctx context.Context, x *Session) error {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.seq, r.title, r.status FROM requirement_sessions rs JOIN requirements r ON r.id = rs.requirement_id WHERE rs.session_key = ? ORDER BY rs.linked_at`, x.Key)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r RequirementRef
		var seq int
		if err := rows.Scan(&r.ID, &seq, &r.Title, &r.Status); err != nil {
			return err
		}
		r.Code = reqCode(seq)
		x.Requirements = append(x.Requirements, r)
	}
	return rows.Err()
}

// fillRecentTools 取主会话最近 3 次工具调用，让工作台一打开就能看到它最近在做什么。
func (s *Store) fillRecentTools(ctx context.Context, x *Session) error {
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM events WHERE session_key = ? AND name = 'PreToolUse' ORDER BY time DESC LIMIT 12`, x.Key)
	if err != nil {
		return err
	}
	defer rows.Close()
	var acts []ToolAct
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return err
		}
		var ev protocol.Event
		if json.Unmarshal([]byte(p), &ev) != nil || ev.ToolName == "" || ev.AgentID != "" || len(acts) >= 3 {
			continue // 子代理的工具调用记在子代理名下（R-162），不混进主会话的最近动作
		}
		label := ev.ToolName
		if bare, ok := protocol.NormalizeMCPToolName(ev.ToolName); ok {
			label = "kitestring__" + bare
		} else {
			label = strings.TrimPrefix(ev.ToolName, "mcp__")
		}
		if ev.ToolBrief != "" {
			label += " · " + ev.ToolBrief
		}
		acts = append([]ToolAct{{Label: label, At: ev.Time}}, acts...)
	}
	x.RecentTools = acts
	if x.RecentTools == nil {
		x.RecentTools = []ToolAct{}
	}
	return rows.Err()
}

// 工作台时间线（R-170）：近 10 分钟、每次工具调用一个刻度；点数设上限，免得极密的会话把推送撑大。
const (
	tickWindow      = 10 * time.Minute
	maxSessionTicks = 120
)

// fillTicks 取主会话近 10 分钟的工具调用时刻（子代理的记在子泳道上，不算在这里）。
func (s *Store) fillTicks(ctx context.Context, x *Session) error {
	from := time.Now().Add(-tickWindow)
	if x.LastActiveAt.Before(from) {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT time FROM events WHERE session_key = ? AND name = 'PreToolUse' AND time >= ?
		AND COALESCE(json_extract(payload, '$.agent_id'), '') = '' ORDER BY time DESC LIMIT ?`, x.Key, ts(from), maxSessionTicks)
	if err != nil {
		return err
	}
	defer rows.Close()
	var out []time.Time
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return err
		}
		out = append(out, parseTS(t))
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if out != nil {
		x.Ticks = out
	}
	return rows.Err()
}

// SaveSession 插入或整体更新会话行（不含关联字段）。
func (s *Store) SaveSession(ctx context.Context, x Session) error {
	var ended any
	if x.EndedAt != nil {
		ended = ts(*x.EndedAt)
	}
	toolAt := ""
	if x.LastToolAt != nil {
		toolAt = ts(*x.LastToolAt)
	}
	since := ""
	if !x.StateSince.IsZero() {
		since = ts(x.StateSince)
	}
	doneAt := ""
	if x.DoneAt != nil {
		doneAt = ts(*x.DoneAt)
	}
	parkedUntil := ""
	if x.ParkedUntil != nil && x.Parked {
		parkedUntil = ts(*x.ParkedUntil)
	}
	tasks := "[]"
	if len(x.Tasks) > 0 {
		b, _ := json.Marshal(x.Tasks)
		tasks = string(b)
	}
	var lastUserInput any
	if x.LastUserInputAt != nil && !x.LastUserInputAt.IsZero() {
		lastUserInput = ts(*x.LastUserInputAt)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, terminal, profile, profile_dir, launcher, model, cwd, branch, dirty, state, state_detail, wait_kind, approval_inferred, last_prompt, first_prompt, summary,
			state_since, turns, turn_tools, last_tool, last_tool_at, subagents, perm_mode, compactions, worktree, instance, prev_instance, done_at, parked, parked_until, tasks, background, started_at, last_active_at, ended_at, last_user_input_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET device_id = excluded.device_id, project_id = excluded.project_id, client = excluded.client, terminal = excluded.terminal, profile = excluded.profile, profile_dir = excluded.profile_dir, launcher = excluded.launcher, model = excluded.model,
			cwd = excluded.cwd, branch = excluded.branch, dirty = excluded.dirty, state = excluded.state, state_detail = excluded.state_detail, wait_kind = excluded.wait_kind, approval_inferred = excluded.approval_inferred,
			last_prompt = excluded.last_prompt,
			first_prompt = CASE WHEN sessions.first_prompt <> '' THEN sessions.first_prompt ELSE excluded.first_prompt END,
			summary = excluded.summary, state_since = excluded.state_since, turns = excluded.turns,
			turn_tools = excluded.turn_tools, last_tool = excluded.last_tool, last_tool_at = excluded.last_tool_at, subagents = excluded.subagents,
			perm_mode = excluded.perm_mode, compactions = excluded.compactions, worktree = excluded.worktree,
			instance = excluded.instance, prev_instance = excluded.prev_instance, done_at = excluded.done_at, parked = excluded.parked, parked_until = excluded.parked_until, tasks = excluded.tasks, background = excluded.background,
			last_active_at = excluded.last_active_at, ended_at = excluded.ended_at,
			last_user_input_at = COALESCE(excluded.last_user_input_at, sessions.last_user_input_at)`,
		x.Key, x.Tool, x.SessionID, x.DeviceID, nullStr(x.ProjectID), x.Client, x.Terminal, x.Profile, x.ProfileDir, x.Launcher, x.Model, x.Cwd, x.Branch, x.Dirty, x.State, x.StateDetail, x.WaitKind, x.ApprovalInferred,
		x.LastPrompt, x.FirstPrompt, x.Summary, since, x.Turns, x.TurnTools, x.LastTool, toolAt, x.Subagents, x.PermMode, x.Compactions, x.Worktree,
		x.Instance, x.PrevInstance, doneAt, x.Parked, parkedUntil, tasks, x.Background, ts(x.StartedAt), ts(x.LastActiveAt), ended, lastUserInput)
	return err
}

// SetSessionDone 手动标记 / 取消“已完成”。
func (s *Store) SetSessionDone(ctx context.Context, key string, done bool) error {
	v := ""
	if done {
		v = now()
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET done_at = ? WHERE key = ?`, v, key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SessionAI 是模型生成的会话信息；空字段表示不修改。
// 不再让模型概括「在等你决定什么」（R-239）：会话在不在等你只认明确记录。
type SessionAI struct {
	Summary, Title, DigestDone string
}

// SetSessionAI 更新模型生成的字段（异步生成完成后调用）。
func (s *Store) SetSessionAI(ctx context.Context, key string, a SessionAI) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET
		summary = CASE WHEN ? <> '' THEN ? ELSE summary END,
		title = CASE WHEN ? <> '' THEN ? ELSE title END,
		digest_done = CASE WHEN ? <> '' THEN ? ELSE digest_done END,
		digest_ask = ''
		WHERE key = ?`,
		a.Summary, a.Summary, a.Title, a.Title, a.DigestDone, a.DigestDone, key)
	return err
}

// SetSessionName 记下会话显式自报或用户手动设置的名字和说明（R-416）；nil 表示不改。写入名字时同时记 name_custom = 1。
func (s *Store) SetSessionName(ctx context.Context, key string, name, note *string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET
		name = CASE WHEN ? THEN ? ELSE name END,
		name_custom = CASE WHEN ? THEN 1 ELSE name_custom END,
		note = CASE WHEN ? THEN ? ELSE note END
		WHERE key = ?`, name != nil, deref(name), name != nil, note != nil, deref(note), key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetDefaultSessionName 为尚未命名的会话写入自动生成的默认寻址代号（如 目录名-工具），保持 name_custom = 0。
func (s *Store) SetDefaultSessionName(ctx context.Context, key, name string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET name = ?, name_custom = 0 WHERE key = ? AND name = ''`, name, key)
	return err
}

// ResetSessionCustomName 清除用户的显式自定义名标记并恢复默认寻址代号（保留团队 --to 路由兼容）。
func (s *Store) ResetSessionCustomName(ctx context.Context, key, defaultHandle string, note *string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET
		name = ?,
		name_custom = 0,
		note = CASE WHEN ? THEN ? ELSE note END
		WHERE key = ?`, defaultHandle, note != nil, deref(note), key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// isAutoGeneratedName 判断旧版会话的 name 是否符合系统自动生成的「目录/项目名-工具(-序号)」模式。
func isAutoGeneratedName(name, cwd, projectName, tool string) bool {
	name = strings.TrimSpace(name)
	tool = strings.TrimSpace(tool)
	if name == "" || tool == "" {
		return false
	}
	// 去掉末尾 -2 / -3 序号
	trimmed := name
	if idx := strings.LastIndexByte(trimmed, '-'); idx > 0 {
		suf := trimmed[idx+1:]
		allDigits := len(suf) > 0
		for i := 0; i < len(suf); i++ {
			if suf[i] < '0' || suf[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			trimmed = trimmed[:idx]
		}
	}
	lowerTrimmed := strings.ToLower(trimmed)
	lowerTool := strings.ToLower(tool)
	if lowerTrimmed == lowerTool {
		return true
	}
	sanitizeBase := func(raw string) string {
		s := strings.Join(strings.Fields(strings.NewReplacer(":", "-", "：", "-").Replace(strings.TrimSpace(raw))), "-")
		if r := []rune(s); len(r) > 24 {
			s = string(r[:24])
		}
		return s
	}
	cleanCwd := strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
	cwdBase := ""
	if cleanCwd != "" {
		if i := strings.LastIndexByte(cleanCwd, '/'); i >= 0 {
			cwdBase = cleanCwd[i+1:]
		} else {
			cwdBase = cleanCwd
		}
		if cwdBase == "." {
			cwdBase = ""
		}
	}
	for _, cand := range []string{sanitizeBase(cwdBase), sanitizeBase(projectName)} {
		if cand == "" {
			continue
		}
		if lowerTrimmed == strings.ToLower(cand+"-"+tool) {
			return true
		}
	}
	return false
}

// fillSessionNameCustom 列刚补上时回填一次：非自动「目录-工具」格式的既有名字标为 name_custom = 1。
func fillSessionNameCustom(db *sql.DB) error {
	rows, err := db.Query(`SELECT s.key, s.name, s.cwd, COALESCE(p.name, ''), s.tool FROM sessions s LEFT JOIN projects p ON p.id = s.project_id WHERE s.name <> ''`)
	if err != nil {
		return err
	}
	var customKeys []string
	for rows.Next() {
		var key, name, cwd, proj, tool string
		if err := rows.Scan(&key, &name, &cwd, &proj, &tool); err != nil {
			rows.Close()
			return err
		}
		if !isAutoGeneratedName(name, cwd, proj, tool) {
			customKeys = append(customKeys, key)
		}
	}
	rows.Close()
	for _, k := range customKeys {
		if _, err := db.Exec(`UPDATE sessions SET name_custom = 1 WHERE key = ?`, k); err != nil {
			return err
		}
	}
	return nil
}

// fillSessionFirstPrompt 列刚补上时回填一次：取每个会话最早一条真实用户提问写入 first_prompt，无事件时兜底 last_prompt。
func fillSessionFirstPrompt(db *sql.DB) error {
	rows, err := db.Query(`SELECT key, last_prompt FROM sessions WHERE first_prompt = ''`)
	if err != nil {
		return err
	}
	type sessItem struct{ key, lastPrompt string }
	var items []sessItem
	for rows.Next() {
		var it sessItem
		if err := rows.Scan(&it.key, &it.lastPrompt); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()

	for _, it := range items {
		evRows, err := db.Query(`SELECT COALESCE(json_extract(payload, '$.prompt'), ''), COALESCE(json_extract(payload, '$.source'), '')
			FROM events
			WHERE session_key = ? AND name = 'UserPromptSubmit' AND COALESCE(json_extract(payload, '$.agent_id'), '') = ''
			ORDER BY time ASC LIMIT 20`, it.key)
		if err != nil {
			return err
		}
		chosen := ""
		fallback := ""
		for evRows.Next() {
			var p, src string
			if err := evRows.Scan(&p, &src); err != nil {
				evRows.Close()
				return err
			}
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if fallback == "" && !strings.HasPrefix(p, "<") {
				fallback = p
			}
			if src == "auto" || src == "compact" || src == "resume" || src == "relay" {
				continue
			}
			if strings.HasPrefix(p, "<") || strings.HasPrefix(p, "[Kitestring]") {
				continue
			}
			chosen = p
			break
		}
		evRows.Close()
		if chosen == "" {
			chosen = fallback
		}
		if chosen == "" {
			lp := strings.TrimSpace(it.lastPrompt)
			if lp != "" && !strings.HasPrefix(lp, "<") {
				chosen = lp
			}
		}
		if chosen != "" {
			if _, err := db.Exec(`UPDATE sessions SET first_prompt = ? WHERE key = ? AND first_prompt = ''`, chosen, it.key); err != nil {
				return err
			}
		}
	}
	return nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// LiveSessions 列出项目里没结束、没失联、没归档的会话（不含后台任务），最近活跃的在前（R-416：名字查重、按名字寻址）。
func (s *Store) LiveSessions(ctx context.Context, projectID string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, sessionSelect+` WHERE s.project_id = ? AND s.background = 0 AND s.done_at = '' AND s.state NOT IN (?, ?) ORDER BY s.last_active_at DESC`, projectID, StateEnded, StateLost)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// AllLiveSessions 列出所有未结束、未失联、未归档、未交接退场的非后台会话（无时间窗截断，按最近活跃倒序，R-470）。
// 供按项目（含 cwd 匹配本项目的无身份会话）解析目标会话与列出可选会话使用，避免 ListSessions(0) 因时间窗为 0 返回空集。
func (s *Store) AllLiveSessions(ctx context.Context) ([]Session, error) {
	return s.querySessions(ctx, sessionSelect+` WHERE s.background = 0 AND s.done_at = '' AND COALESCE(s.retired_at, '') = '' AND s.state NOT IN (?, ?) ORDER BY s.last_active_at DESC`, StateEnded, StateLost)
}

// SetToolsStale 记下会话的 Kitestring 工具是否过期（v 为过期工具的版本，空表示已是最新）。
func (s *Store) SetToolsStale(ctx context.Context, key, v string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET tools_stale = ? WHERE key = ?`, v, key)
	return err
}

// SetWaitOn 记下会话 ks wait --on 的订阅（R-164）：空为按身份默认，"none" 为不订阅，其它为逗号分隔的事件。
func (s *Store) SetWaitOn(ctx context.Context, key, v string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET wait_on = ? WHERE key = ?`, v, key)
	return err
}

// Subscriber 是可能订阅了项目事件的会话（R-164）。
type Subscriber struct {
	Key          string
	Role         string
	WaitOn       string
	IdleRexCodex bool // 空闲未挂 ks wait 的 Rex Codex 候选：须由 Hub 按当前授权与能力复核（R-902）
}

// WaitSubscribers 列出项目里在线（挂着 ks wait、正在跑，或可走 Codex 原生队列唤醒的空闲 Rex 会话）、有身份或给过 --on 的会话，最近活跃的在前。
// 一轮结束没挂 ks wait（非合格 Rex Codex）、已结束、失联、你标为已完成的不算：不在线时不给它攒消息。
// 被接任的、待命超时的开发也不算（R-229）：订阅事件直接不送（不是降为只告知），点名给它的消息照常走 tell。
func (s *Store) WaitSubscribers(ctx context.Context, projectID string) ([]Subscriber, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, role, wait_on,
			CASE WHEN parked = 0 AND state = ? AND tool = 'codex' AND auto_started = 1 AND launch_mode = 'rex' THEN 1 ELSE 0 END AS idle_rex_codex
		FROM sessions
		WHERE project_id = ? AND (role <> '' OR wait_on <> '') AND done_at = '' AND state NOT IN (?, ?)
			AND retired_at = '' AND idle_at = '' AND offline_at = ''
			AND (parked = 1 OR state IN (?, ?, ?, ?) OR (tool = 'codex' AND auto_started = 1 AND launch_mode = 'rex' AND state = ?))
		ORDER BY last_active_at DESC`, StateIdle, projectID, StateEnded, StateLost, StateParked, StateRunning, StateBackground, StateWaitApproval, StateIdle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Subscriber{}
	for rows.Next() {
		var x Subscriber
		var idleRex int
		if err := rows.Scan(&x.Key, &x.Role, &x.WaitOn, &idleRex); err != nil {
			return nil, err
		}
		x.IdleRexCodex = idleRex == 1
		out = append(out, x)
	}
	return out, rows.Err()
}

// SetContext 记下会话最近一轮结束时的上下文占用。
func (s *Store) SetContext(ctx context.Context, key string, used, window int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET context_tokens = ?, context_max = ? WHERE key = ?`, used, window, key)
	return err
}

// LastReply 是会话最近一轮结束时的最后一条回复（R-109）。
type LastReply struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// SetLastReply 记下会话一轮结束时的最后回复；比已存的旧（乱序补传）时不覆盖。
func (s *Store) SetLastReply(ctx context.Context, key, text string, at time.Time) error {
	if cur, err := s.GetLastReply(ctx, key); err != nil {
		return err
	} else if cur != nil && cur.At.After(at) {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_reply = ?, last_reply_at = ?, reply_ask = ? WHERE key = ?`, text, ts(at), AskTail(text), key)
	return err
}

// ClearReplyAsk：你已经回复了它（终端里发了消息，或在工作台回复），不再算“在等你回复”（R-117）。
func (s *Store) ClearReplyAsk(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET reply_ask = '' WHERE key = ?`, key)
	return err
}

// GetLastReply 读取会话的最后回复；还没有时返回 nil。
func (s *Store) GetLastReply(ctx context.Context, key string) (*LastReply, error) {
	var text, at string
	err := s.db.QueryRowContext(ctx, `SELECT last_reply, last_reply_at FROM sessions WHERE key = ?`, key).Scan(&text, &at)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && text == "") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &LastReply{Text: text, At: parseTS(at)}, nil
}

// ClearDigest 在新一轮开始时清掉上一轮的“等你回复”要点。
func (s *Store) ClearDigest(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET digest_done = '', digest_ask = '' WHERE key = ?`, key)
	return err
}

// RepairPrompts 修复被自动消息（如后台任务通知）覆盖的“最后消息”：
// 用 clean 重新整理，必要时回溯到最近一条真正由用户发出的消息。返回修复的会话数。
func (s *Store) RepairPrompts(ctx context.Context, clean func(string) (string, bool)) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, last_prompt FROM sessions WHERE last_prompt LIKE '<%'`)
	if err != nil {
		return 0, err
	}
	type item struct{ key, prompt string }
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.key, &it.prompt); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	fixed := 0
	for _, it := range items {
		text, auto := clean(it.prompt)
		if auto {
			text = ""
			evs, err := s.SessionEvents(ctx, it.key, 500)
			if err != nil {
				return fixed, err
			}
			for _, ev := range evs { // 时间倒序
				if ev.Name != "UserPromptSubmit" {
					continue
				}
				if t, a := clean(ev.Prompt); !a && t != "" {
					text = t
					break
				}
			}
		}
		if text == it.prompt {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_prompt = ? WHERE key = ?`, text, it.key); err != nil {
			return fixed, err
		}
		fixed++
	}
	return fixed, nil
}

// SessionsBetween 返回在 [from, to] 内有过事件的会话，供时段回顾使用。
func (s *Store) SessionsBetween(ctx context.Context, from, to time.Time) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, sessionSelect+` WHERE s.background = 0 AND s.key IN (SELECT DISTINCT session_key FROM events WHERE time >= ? AND time <= ?) ORDER BY s.last_active_at DESC`, ts(from), ts(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// PromptsBetween 返回会话在时间窗内用户发出的消息（已截断）。
func (s *Store) PromptsBetween(ctx context.Context, key string, from, to time.Time, limit int) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM events WHERE session_key = ? AND name = 'UserPromptSubmit' AND time >= ? AND time <= ? ORDER BY time LIMIT ?`, key, ts(from), ts(to), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		var ev protocol.Event
		if json.Unmarshal([]byte(p), &ev) == nil && ev.Prompt != "" {
			out = append(out, ev.Prompt)
		}
	}
	return out, rows.Err()
}

// InstancesForDevice 列出设备上未结束会话记着的终端实例（R-204）。
func (s *Store) InstancesForDevice(ctx context.Context, deviceID string) ([]protocol.SessionInstance, error) {
	// 失联的会话没有终端实例也下发（R-674）：托管会话由 daemon 按托管进程核对
	rows, err := s.db.QueryContext(ctx, `SELECT key, instance, prev_instance, state = ? FROM sessions WHERE device_id = ? AND state <> ? AND (instance <> '' OR prev_instance <> '' OR state = ?)`, StateLost, deviceID, StateEnded, StateLost)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.SessionInstance
	for rows.Next() {
		var x protocol.SessionInstance
		if err := rows.Scan(&x.Key, &x.Instance, &x.PrevInstance, &x.Lost); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// MarkDeviceLost 把设备下未结束的会话标为失联，返回受影响的会话键。
func (s *Store) MarkDeviceLost(ctx context.Context, deviceID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM sessions WHERE device_id = ? AND ended_at IS NULL AND state <> ?`, deviceID, StateLost)
	if err != nil {
		return nil, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	if len(keys) == 0 {
		return nil, nil
	}
	// 记下失联前的状态，设备重新连接后核对会话还在时恢复（R-674）；已失联的不覆盖
	_, err = s.db.ExecContext(ctx, `UPDATE sessions SET
		lost_state = CASE WHEN state <> ? THEN state ELSE lost_state END,
		lost_detail = CASE WHEN state <> ? THEN state_detail ELSE lost_detail END,
		lost_wait_kind = CASE WHEN state <> ? THEN wait_kind ELSE lost_wait_kind END,
		state = ?, state_detail = '', wait_kind = '' WHERE device_id = ? AND ended_at IS NULL`, StateLost, StateLost, StateLost, StateLost, deviceID)
	return keys, err
}

// RestoreLost 把设备上核对仍在的失联会话恢复成失联前的状态（没有记录的记为空闲），返回实际恢复的会话键（R-674）。
// 只动仍是失联的：重连后已有新事件改过状态的不覆盖。
func (s *Store) RestoreLost(ctx context.Context, deviceID string, keys []string) ([]string, error) {
	var out []string
	for _, k := range keys {
		res, err := s.db.ExecContext(ctx, `UPDATE sessions SET
			state = CASE WHEN lost_state NOT IN ('', ?, ?) THEN lost_state ELSE ? END,
			state_detail = lost_detail, wait_kind = lost_wait_kind,
			lost_state = '', lost_detail = '', lost_wait_kind = ''
			WHERE key = ? AND device_id = ? AND state = ? AND ended_at IS NULL`, StateLost, StateEnded, StateIdle, k, deviceID, StateLost)
		if err != nil {
			return out, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			out = append(out, k)
		}
	}
	return out, nil
}

// EndedSessionKeys 返回 keys 里属于这台设备、Hub 明确记为已结束的会话键（R-677）。
// Hub 没有记录或还没结束的不返回：daemon 判断不了就保留托管进程。
func (s *Store) EndedSessionKeys(ctx context.Context, deviceID string, keys []string) ([]string, error) {
	var out []string
	for _, k := range keys {
		if k == "" {
			continue
		}
		var n int
		err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE key = ? AND device_id = ? AND state = ?`, k, deviceID, StateEnded).Scan(&n)
		if err != nil {
			return out, err
		}
		if n > 0 {
			out = append(out, k)
		}
	}
	return out, nil
}

// InsertEvent 幂等写入事件；已存在时返回 false。
func (s *Store) InsertEvent(ctx context.Context, deviceID string, ev protocol.Event) (bool, error) {
	payload, _ := json.Marshal(ev)
	res, err := s.db.ExecContext(ctx, `INSERT INTO events(id, device_id, session_key, name, time, payload) VALUES(?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`,
		ev.ID, deviceID, protocol.SessionKey(ev.Tool, ev.SessionID), ev.Name, ts(ev.Time), string(payload))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SessionEvents 返回会话最近的事件（时间倒序）。
func (s *Store) SessionEvents(ctx context.Context, key string, limit int) ([]protocol.Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT payload FROM events WHERE session_key = ? AND name <> 'KsTasks' ORDER BY time DESC LIMIT ?`, key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []protocol.Event{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		var ev protocol.Event
		if json.Unmarshal([]byte(p), &ev) == nil {
			out = append(out, ev)
		}
	}
	return out, rows.Err()
}

// 活跃度：最近 activityBuckets × activityStep 内每段的事件数。
const (
	activityBuckets = 12
	activityStep    = 5 * time.Minute
)

// SetRole 设置会话身份（R-82）。同一项目只保留一个 PM：设为 pm 时，同项目原来的 PM 降为无身份，
// 返回被降级的会话键。会话不属于任何项目时不做唯一性处理。
func (s *Store) SetRole(ctx context.Context, key, role string) (demoted []string, err error) {
	err = s.tx(ctx, func(t *sql.Tx) error {
		var project sql.NullString
		if err := t.QueryRowContext(ctx, `SELECT project_id FROM sessions WHERE key = ?`, key).Scan(&project); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if (role == "pm" || role == "aide") && project.Valid && project.String != "" {
			// 每个项目唯一的身份（主调度、主助理，R-82、R-190）：新会话接任，原来的降为无身份
			rows, err := t.QueryContext(ctx, `SELECT key FROM sessions WHERE project_id = ? AND role = ? AND key <> ?`, project.String, role, key)
			if err != nil {
				return err
			}
			for rows.Next() {
				var k string
				if err := rows.Scan(&k); err != nil {
					rows.Close()
					return err
				}
				demoted = append(demoted, k)
			}
			rows.Close()
			if _, err := t.ExecContext(ctx, `UPDATE sessions SET role = '' WHERE project_id = ? AND role = ? AND key <> ?`, project.String, role, key); err != nil {
				return err
			}
		}
		_, err := t.ExecContext(ctx, `UPDATE sessions SET role = ? WHERE key = ?`, role, key)
		return err
	})
	return demoted, err
}

// RolesForDevice 返回该设备上有身份的会话：会话键 → 身份，下发给 daemon 用于注入与常驻检查。
func (s *Store) RolesForDevice(ctx context.Context, deviceID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, role FROM sessions WHERE device_id = ? AND role <> '' AND offline_at = '' AND stopped_at = ''`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, r string
		if err := rows.Scan(&k, &r); err != nil {
			return nil, err
		}
		out[k] = r
	}
	return out, rows.Err()
}

// SetKeepOnline 设置或清除会话的锁定在线截止时间（R-421）；until 为 nil 时置为 NULL。
func (s *Store) SetKeepOnline(ctx context.Context, key string, until *time.Time) error {
	var v any
	if until != nil {
		v = ts(until.UTC())
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET keep_online_until = ? WHERE key = ?`, v, key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ExtendKeepOnline 在事务内原子计算并更新锁定在线截止时间（R-421）：
// extend 为真且当前截止时间晚于 now 时在其基础上顺延 d，否则从 now 起算 now + d。
func (s *Store) ExtendKeepOnline(ctx context.Context, key string, d time.Duration, extend bool, now time.Time) (time.Time, error) {
	var next time.Time
	err := s.tx(ctx, func(t *sql.Tx) error {
		var cur sql.NullString
		err := t.QueryRowContext(ctx, `SELECT keep_online_until FROM sessions WHERE key = ?`, key).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		base := now.UTC()
		if extend {
			if curT := parseNullTS(cur); curT != nil && curT.After(base) {
				base = curT.UTC()
			}
		}
		next = base.Add(d).UTC()
		_, err = t.ExecContext(ctx, `UPDATE sessions SET keep_online_until = ? WHERE key = ?`, ts(next), key)
		return err
	})
	return next, err
}

// KeepOnlineForDevice 返回该设备上当前未过期、未结束且未停下的会话锁定在线映射：会话键 → 截止时间（R-421）。
func (s *Store) KeepOnlineForDevice(ctx context.Context, deviceID string, now time.Time) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, keep_online_until FROM sessions WHERE device_id = ? AND keep_online_until IS NOT NULL AND keep_online_until <> '' AND state <> ? AND stopped_at = '' AND offline_at = ''`, deviceID, StateEnded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var k string
		var raw sql.NullString
		if err := rows.Scan(&k, &raw); err != nil {
			return nil, err
		}
		if until := parseNullTS(raw); until != nil && until.After(now) {
			out[k] = until.UTC()
		}
	}
	return out, rows.Err()
}

// SetRelayExempt 设置或清除会话的长任务豁免换班催促状态（R-437 / D-5932）；until 为 nil 时清除。
func (s *Store) SetRelayExempt(ctx context.Context, key string, until *time.Time, reason, by string) error {
	var v any
	if until != nil {
		v = ts(until.UTC())
	} else {
		reason, by = "", ""
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sessions SET relay_exempt_until = ?, relay_exempt_reason = ?, relay_exempt_by = ? WHERE key = ?`,
		v, strings.TrimSpace(reason), strings.TrimSpace(by), key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ExtendRelayExempt 在事务内原子计算并更新长任务豁免截止时间（R-437）：
// extend 为真且当前截止时间晚于 now 时在其基础上顺延 d，否则从 now 起算 now + d；reason 非空时覆盖，空则保留原理由。
func (s *Store) ExtendRelayExempt(ctx context.Context, key string, d time.Duration, extend bool, reason, by string, now time.Time) (time.Time, error) {
	var next time.Time
	err := s.tx(ctx, func(t *sql.Tx) error {
		var cur sql.NullString
		var curReason, curBy string
		err := t.QueryRowContext(ctx, `SELECT relay_exempt_until, COALESCE(relay_exempt_reason, ''), COALESCE(relay_exempt_by, '') FROM sessions WHERE key = ?`, key).Scan(&cur, &curReason, &curBy)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		base := now.UTC()
		if extend {
			if curT := parseNullTS(cur); curT != nil && curT.After(base) {
				base = curT.UTC()
			}
		}
		next = base.Add(d).UTC()
		r := strings.TrimSpace(reason)
		if r == "" && extend {
			r = curReason
		}
		b := strings.TrimSpace(by)
		if b == "" {
			b = curBy
		}
		_, err = t.ExecContext(ctx, `UPDATE sessions SET relay_exempt_until = ?, relay_exempt_reason = ?, relay_exempt_by = ? WHERE key = ?`,
			ts(next), r, b, key)
		return err
	})
	return next, err
}

// RelayExemptForDevice 返回该设备上当前未过期、未结束且未停下的长任务豁免会话映射：会话键 → 截止时间（R-437）。
func (s *Store) RelayExemptForDevice(ctx context.Context, deviceID string, now time.Time) (map[string]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, relay_exempt_until FROM sessions WHERE device_id = ? AND relay_exempt_until IS NOT NULL AND relay_exempt_until <> '' AND state <> ? AND stopped_at = '' AND offline_at = '' AND retired_at = ''`, deviceID, StateEnded)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var k string
		var raw sql.NullString
		if err := rows.Scan(&k, &raw); err != nil {
			return nil, err
		}
		if until := parseNullTS(raw); until != nil && until.After(now) {
			out[k] = until.UTC()
		}
	}
	return out, rows.Err()
}

// RoleSessions 列出项目里有身份的会话（含已结束的），最近活跃的在前（R-86）。
// SessionsWithRole 列出各项目里身份为 role、还没结束的会话（R-190 迁移提示用）。
func (s *Store) SessionsWithRole(ctx context.Context, role string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, sessionSelect+` WHERE s.role = ? AND s.project_id <> '' AND s.done_at = '' AND s.state NOT IN (?, ?) ORDER BY s.last_active_at DESC`, role, StateEnded, StateLost)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) RoleSessions(ctx context.Context, projectID string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, sessionSelect+` WHERE s.project_id = ? AND s.role <> '' ORDER BY s.last_active_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ptrs := make([]*Session, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	return out, s.fillSessionLinks(ctx, ptrs)
}

// Presence 是常驻身份（主调度 / 开发 / 主助理）的在线状态（R-84 / R-86）：挂着 ks wait 为待命；在跑、等授权、在问你为工作中；
// 一轮结束却没挂 ks wait、已结束或失联为离线。其它身份返回空。
func (x Session) Presence() string {
	if x.Role != "pm" && x.Role != "dev" && x.Role != "aide" {
		return ""
	}
	switch {
	case x.State == StateEnded || x.State == StateLost:
		return "offline"
	case x.Parked || x.State == StateParked:
		return "standby"
	case x.State == StateRunning || x.State == StateBackground || x.State == StateWaitApproval:
		return "working"
	case x.State == StateWaitReply && x.WaitKind == WaitQuestion:
		return "working"
	}
	return "offline"
}

// BackfillBackground 给旧数据补后台任务标记（R-179）：看每个未标记会话的第一条用户提示词，
// 命中 isBg 的标上。没有事件记录时退回用会话上存的最后消息。返回新标记的会话数。
func (s *Store) BackfillBackground(ctx context.Context, isBg func(tool, prompt string) bool) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, tool, last_prompt FROM sessions WHERE background = 0 AND tool = 'codex'`)
	if err != nil {
		return 0, err
	}
	type item struct{ key, tool, last string }
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.key, &it.tool, &it.last); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, it)
	}
	rows.Close()
	n := 0
	for _, it := range items {
		first := it.last
		var p string
		err := s.db.QueryRowContext(ctx, `SELECT payload FROM events WHERE session_key = ? AND name = 'UserPromptSubmit' ORDER BY time LIMIT 1`, it.key).Scan(&p)
		if err == nil {
			var ev protocol.Event
			if json.Unmarshal([]byte(p), &ev) == nil && ev.Prompt != "" {
				first = ev.Prompt
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return n, err
		}
		if !isBg(it.tool, first) {
			continue
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET background = 1 WHERE key = ?`, it.key); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

const leakedSubagentShellWhere = `
	background = 0
	AND role = ''
	AND turns <= 1
	AND turn_tools = 0
	AND last_tool = ''
	AND last_reply = ''
	AND subagents = 0
	AND parked = 0
	AND NOT EXISTS (SELECT 1 FROM decisions d WHERE d.session_key = sessions.key)
	AND NOT EXISTS (SELECT 1 FROM requirement_sessions rs WHERE rs.session_key = sessions.key)
	AND NOT EXISTS (
		SELECT 1 FROM events e
		WHERE e.session_key = sessions.key
		  AND e.name IN ('PreToolUse', 'PostToolUse', 'Stop', 'Interrupt', 'KsWait', 'PermissionRequest')
	)`

// ReclaimLeakedSubagentSession 在父会话收到 SubagentStart 时，兜底回收同 ID 误建的顶层空壳会话（R-429）。
// 仅当目标会话无独立身份、未关联决策/需求、且无任何工具调用/回复/实质交互事件时才回收为 background=1、state='ended'，绝不误伤真实顶层会话。
func (s *Store) ReclaimLeakedSubagentSession(ctx context.Context, parentKey, tool, agentID string) (string, error) {
	if tool == "" || agentID == "" || agentID == "*" {
		return "", nil
	}
	childKey := protocol.SessionKey(tool, agentID)
	if childKey == parentKey {
		return "", nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE sessions
		SET background = 1,
		    state = ?,
		    state_detail = '',
		    wait_kind = '',
		    parked = 0,
		    parked_until = '',
		    subagents = 0,
		    tasks = '[]',
		    ended_at = COALESCE(ended_at, last_active_at)
		WHERE key = ? AND `+leakedSubagentShellWhere, StateEnded, childKey)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return childKey, nil
	}
	return "", nil
}

// ReclaimLeakedSubagentSessions 幂等清理历史已确认为其他会话子任务但误建为顶层空壳的僵尸会话（R-429）。
func (s *Store) ReclaimLeakedSubagentSessions(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, session_id, state FROM sessions WHERE `+leakedSubagentShellWhere)
	if err != nil {
		return nil, err
	}
	type cand struct {
		key, sid, state string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.key, &c.sid, &c.state); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var reclaimed []string
	for _, c := range cands {
		if c.sid == "" {
			continue
		}
		var matched int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM lane_agents WHERE agent_id = ? AND session_key <> ? LIMIT 1`, c.sid, c.key).Scan(&matched)
		if errors.Is(err, sql.ErrNoRows) && c.state != StateEnded {
			// 超过 lane_agents 保留窗但仍卡在非 ended 的历史泄露空壳，回退检查 SubagentStart 事件记录。
			err = s.db.QueryRowContext(ctx, `SELECT 1 FROM events WHERE name = 'SubagentStart' AND session_key <> ? AND json_extract(payload, '$.agent_id') = ? LIMIT 1`, c.key, c.sid).Scan(&matched)
		}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return reclaimed, err
		}
		res, err := s.db.ExecContext(ctx, `UPDATE sessions
			SET background = 1,
			    state = ?,
			    state_detail = '',
			    wait_kind = '',
			    parked = 0,
			    parked_until = '',
			    subagents = 0,
			    tasks = '[]',
			    ended_at = COALESCE(ended_at, last_active_at)
			WHERE key = ? AND `+leakedSubagentShellWhere, StateEnded, c.key)
		if err != nil {
			return reclaimed, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			reclaimed = append(reclaimed, c.key)
		}
	}
	return reclaimed, nil
}

// SessionBelongsToProject 判断会话 x 是否归属项目 projectID（R-438 / D-6015）：
//   - 已记录 project_id 时严格相等校验；
//   - 尚未归属项目（project_id 为空）的无身份会话，仅当其 cwd 命中该项目在同设备登记的路径或其子目录时视为归属本项目，
//     避免误控无归属项目或其它目录的会话。
func (s *Store) SessionBelongsToProject(ctx context.Context, x Session, projectID string) (bool, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return false, nil
	}
	if x.ProjectID != "" {
		return x.ProjectID == projectID, nil
	}
	cwd := cleanPathForMatch(x.Cwd)
	if cwd == "" {
		return false, nil
	}
	q := `SELECT path FROM project_paths WHERE project_id = ?`
	args := []any{projectID}
	if x.DeviceID != "" {
		q += ` AND device_id = ?`
		args = append(args, x.DeviceID)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return false, err
		}
		base := cleanPathForMatch(p)
		if base == "" {
			continue
		}
		if cwd == base || strings.HasPrefix(cwd, base+"/") {
			return true, nil
		}
	}
	return false, rows.Err()
}

func cleanPathForMatch(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = filepath.ToSlash(filepath.Clean(p))
	return strings.TrimRight(p, "/")
}

// MarkSessionAutoStarted 标记会话为纸鸢自动开启（R-627）。若会话尚无记录则先写入初始占位行，确保并发计数立即可见。
func (s *Store) MarkSessionAutoStarted(ctx context.Context, key, tool, sessionID, deviceID, projectID, cwd, role string) error {
	return s.MarkSessionLaunched(ctx, key, tool, sessionID, deviceID, projectID, cwd, role, "")
}

// MarkSessionLaunched 同 MarkSessionAutoStarted，并记下实际运行方式（rex / exec / acp）。
// 会话行可能已由 hook 先写入（事件先于开启结果到达），此时只补 auto_started 与运行方式，不覆盖已有状态。
func (s *Store) MarkSessionLaunched(ctx context.Context, key, tool, sessionID, deviceID, projectID, cwd, role, launch string) error {
	n := now()
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO sessions(key, tool, session_id, device_id, project_id, cwd, state, state_since, role, auto_started, launch_mode, started_at, last_active_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET auto_started = 1,
			launch_mode = CASE WHEN excluded.launch_mode != '' THEN excluded.launch_mode ELSE sessions.launch_mode END,
			project_id = COALESCE(sessions.project_id, excluded.project_id)
  WHERE excluded.launch_mode != 'rex' OR (
   sessions.device_id=excluded.device_id AND sessions.tool=excluded.tool AND sessions.session_id=excluded.session_id
   AND (sessions.project_id IS NULL OR excluded.project_id IS NULL OR sessions.project_id=excluded.project_id)
   AND (sessions.auto_started=0 OR sessions.launch_mode='rex')
  )`,
		key, tool, sessionID, deviceID, nullStr(projectID), cwd, StateRunning, n, role, launch, n, n)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errors.New("会话已属于其他设备、项目或启动方式")
	}
	return nil
}

// SetSessionFullAccess 记录会话在开启时是否启用了 Codex 默认完整访问（只增不减已有开启标记）。
func (s *Store) SetSessionFullAccess(ctx context.Context, key string, fullAccess bool) error {
	v := 0
	if fullAccess {
		v = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET full_access = ? WHERE key = ?`, v, key)
	return err
}

// CountDeviceAutoSessions 返回指定设备上当前活跃的由纸鸢自动开启的会话数（R-627 / R-687）。
// 排除已结束、失联、已下线、已归档、已交接退场，以及已停下且不再运行的僵尸托管会话。
func (s *Store) CountDeviceAutoSessions(ctx context.Context, deviceID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sessions
		WHERE device_id = ? AND auto_started = 1 AND ended_at IS NULL AND state NOT IN (?, ?)
		  AND offline_at = '' AND done_at = '' AND retired_at = ''
		  AND (stopped_at = '' OR state = ?)`,
		deviceID, StateEnded, StateLost, StateRunning).Scan(&n)
	return n, err
}

// ActiveAutoSessionsOnDevice 列出指定设备上尚未结束且未归档的由纸鸢开启的托管会话，并补齐关联需求（R-687）。
func (s *Store) ActiveAutoSessionsOnDevice(ctx context.Context, deviceID string) ([]Session, error) {
	list, err := s.querySessions(ctx, sessionSelect+`
		WHERE s.device_id = ? AND s.background = 0 AND s.auto_started = 1 AND s.ended_at IS NULL
		  AND s.state NOT IN (?, ?) AND s.done_at = ''
		ORDER BY s.last_active_at ASC`, deviceID, StateEnded, StateLost)
	if err != nil || len(list) == 0 {
		return list, err
	}
	ptrs := make([]*Session, len(list))
	for i := range list {
		ptrs[i] = &list[i]
	}
	if err := s.fillSessionBatch(ctx, ptrs); err != nil {
		return nil, err
	}
	return list, nil
}

// SetSessionWaitApproval 将会话状态切换为「等待授权」（R-639）。
func (s *Store) SetSessionWaitApproval(ctx context.Context, key, detail string) error {
	n := now()
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET state = ?, state_detail = ?, wait_kind = ?, approval_inferred = 0, state_since = ?, last_active_at = ?
		WHERE key = ? AND state <> ?`,
		StateWaitApproval, detail, WaitApproval, n, n, key, StateEnded)
	return err
}

// SetSessionInferredApproval 将终端 agy 会话切换为推测等待授权（R-644）。
// 仅在会话仍处于运行中、非纸鸢自动开启且未结束时生效，避免覆盖已恢复或已结束的状态。
func (s *Store) SetSessionInferredApproval(ctx context.Context, key, detail string, since time.Time) (bool, error) {
	if since.IsZero() {
		since = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET state = ?, state_detail = ?, wait_kind = ?, approval_inferred = 1, state_since = ?
		WHERE key = ? AND state = ? AND auto_started = 0 AND ended_at IS NULL`,
		StateWaitApproval, detail, WaitApproval, ts(since.UTC()), key, StateRunning)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClearSessionWaitApproval 在授权请求获批 / 拒绝 / 超时后，将会话从「等待授权」恢复为运行中（R-639）。
func (s *Store) ClearSessionWaitApproval(ctx context.Context, key string) error {
	n := now()
	_, err := s.db.ExecContext(ctx, `
		UPDATE sessions SET state = ?, state_detail = '', wait_kind = '', approval_inferred = 0, state_since = ?, last_active_at = ?
		WHERE key = ? AND state = ?`,
		StateRunning, n, n, key, StateWaitApproval)
	return err
}

// DeviceActiveAutoCounts 返回每台设备当前活跃的由纸鸢自动开启的会话数（R-627 / R-687）。
func (s *Store) DeviceActiveAutoCounts(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT device_id, COUNT(*) FROM sessions
		WHERE auto_started = 1 AND ended_at IS NULL AND state NOT IN (?, ?)
		  AND offline_at = '' AND done_at = '' AND retired_at = ''
		  AND (stopped_at = '' OR state = ?)
		GROUP BY device_id`,
		StateEnded, StateLost, StateRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var devID string
		var cnt int
		if err := rows.Scan(&devID, &cnt); err != nil {
			return nil, err
		}
		out[devID] = cnt
	}
	return out, rows.Err()
}
