// Package protocol 定义 daemon 与 Hub 之间、hook 与 daemon 之间的线上消息格式。
package protocol

import (
	"crypto/rand"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

// 工具标识。
const (
	ToolClaude = "claude"
	ToolCodex  = "codex"
	// ToolDSH 是 DeepSeek Harness（DSH）。它由 Host 插件直接上报事件，
	// 不经过 hook 子进程；会话标识、待命和唤醒都由插件负责。
	ToolDSH = "dsh"
	// ToolAgy 是 Google Antigravity（CLI / IDE / 2.0 App）。
	ToolAgy = "agy"
)

// NewID 生成按时间排序的 ULID，用于事件幂等与补传。
func NewID() string {
	return ulid.MustNew(ulid.Timestamp(time.Now()), rand.Reader).String()
}

// SessionKey 把工具与会话 ID 拼成全局唯一的会话键。
func SessionKey(tool, sessionID string) string { return tool + ":" + sessionID }

// Git 是 daemon 采集的工作目录 git 状态。
type Git struct {
	Branch    string `json:"branch,omitempty"`
	Remote    string `json:"remote,omitempty"`
	Root      string `json:"root,omitempty"`
	Dirty     int    `json:"dirty"`
	Worktree  bool   `json:"worktree,omitempty"`
	Available bool   `json:"available"`
}

// Event 是一条从设备上报的 hook 事件（已按 D3 裁剪，不含对话与代码正文）。
type Event struct {
	ID        string    `json:"id"`
	Time      time.Time `json:"time"`
	Tool      string    `json:"tool"`
	Name      string    `json:"name"` // hook_event_name
	SessionID string    `json:"session_id"`
	Cwd       string    `json:"cwd,omitempty"`
	Client    string    `json:"client,omitempty"`
	// Terminal 是会话所在终端窗口标识（tmux 会话:窗口名或 TERM_PROGRAM，R-644），供终端确认提示写清去哪个窗口看。
	Terminal string `json:"terminal,omitempty"`
	// Claude 配置来源（R-240）：非默认 CLAUDE_CONFIG_DIR 才有。Profile 是显示名，ProfileDir 是目录路径，
	// Launcher 是用户配的启动命令。只含目录与命令名，不含任何凭证或网关地址（D13）
	Profile    string `json:"profile,omitempty"`
	ProfileDir string `json:"profile_dir,omitempty"`
	Launcher   string `json:"launcher,omitempty"`
	Model      string `json:"model,omitempty"`
	TurnID     string `json:"turn_id,omitempty"` // Codex turn_id / Claude prompt_id
	Source     string `json:"source,omitempty"`  // SessionStart.source
	Reason     string `json:"reason,omitempty"`  // SessionEnd.reason
	Prompt     string `json:"prompt,omitempty"`  // UserPromptSubmit，截断
	// Wake / WakeNote：自动注入的 UserPromptSubmit 的来源（WakeBg / WakeAgent / WakeOutput）和一句说明（R-287）
	Wake      string `json:"wake,omitempty"`
	WakeNote  string `json:"wake_note,omitempty"`
	ToolName  string `json:"tool_name,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	ToolBrief string `json:"tool_brief,omitempty"` // 工具动作简述（命令截断 / 文件名），不含代码正文
	NotifType string `json:"notification_type,omitempty"`
	PermMode  string `json:"permission_mode,omitempty"`
	AgentType string `json:"agent_type,omitempty"` // SubagentStart / SubagentStop
	// AgentID：子 Agent 的标识。Claude Code 在子 Agent 里触发的 hook 带 agent_id（session_id 仍是主会话的），
	// 主线程没有；SubagentStart / SubagentStop 也带。Hub 据此把子 Agent 的工具事件只算作后台任务，不改主会话状态（R-115）
	AgentID   string `json:"agent_id,omitempty"`
	BgTasks   int    `json:"bg_tasks,omitempty"`   // Stop 时仍在运行的后台任务数（后台 shell / 子 Agent）
	BgBrief   string `json:"bg_brief,omitempty"`   // 后台任务简述，截断
	LastReply string `json:"last_reply,omitempty"` // 仅在 Hub 侧生成摘要时上送，截断
	// Reply：Stop 时这一轮的最后一条回复（截到 ReplyMax 字），Hub 存为会话的“最后回复”，不写进事件记录（R-109）；
	// 实时可见消息（EventLiveMessage，R-909）也复用此字段，同样不写进 events.payload。
	Reply string `json:"reply,omitempty"`
	// 实时可见消息元数据（R-909）：来源稳定 ID、公开阶段（commentary / final）、源顺序与来源途径。
	MsgID     string `json:"msg_id,omitempty"`
	MsgPhase  string `json:"msg_phase,omitempty"`
	MsgSeq    int    `json:"msg_seq,omitempty"`
	MsgOrigin string `json:"msg_origin,omitempty"`
	Git       *Git   `json:"git,omitempty"`
	Instance string `json:"instance,omitempty"` // 所属终端（agent 进程号 + 启动时间），区分同一对话在多个终端打开
	// Tools：这个会话的 Kitestring 工具（MCP 进程）版本状态，daemon 发现变化时随下一条事件捎上（R-59）。
	// "ok" 表示已是最新；其它非空值是过期工具的版本（"旧版" 表示太旧、没有上报版本）；空表示没有变化。
	Tools string `json:"tools,omitempty"`
	// Context / ContextMax：一轮结束时会话的上下文 token 数与上下文窗口（不知道时为 0），来自会话记录里的用量字段（R-60）
	Context    int `json:"context,omitempty"`
	ContextMax int `json:"context_max,omitempty"`
	// Until：ks wait 开始时（KsWait）最长等到什么时候（R-74）
	Until *time.Time `json:"until,omitempty"`
	// WaitOn：ks wait --on 给的订阅（R-164），规整后的逗号列表；空表示沿用上次，"default" 恢复按身份的默认，"none" 不订阅
	WaitOn string `json:"wait_on,omitempty"`
	// Tasks：KsTasks 事件带的这个会话当前在跑的后台 shell 全集（覆盖式，R-162）；只有标签与开始时间，不含命令输出
	Tasks []Task `json:"tasks,omitempty"`
	// Commits：daemon 读本地 git log 发现的新提交（R-156），只含标题写了需求编号（R-x）或是 revert 的提交；
	// Hub 按项目 + 哈希去重存下，关联到需求，不写进事件记录。纸鸢只读 git，不改仓库
	Commits []Commit `json:"commits,omitempty"`
}

// Commit 是 daemon 从本地 git log 读到的一条提交（R-156）：哈希、标题、提交时间；
// Reverts 是它回滚的提交（提交说明里 "This reverts commit <哈希>"），不是 revert 时为空。
type Commit struct {
	SHA     string    `json:"sha"`
	Subject string    `json:"subject"`
	At      time.Time `json:"at"`
	Reverts string    `json:"reverts,omitempty"`
}

// GitCheck 是 Hub 请 daemon 在本机仓库里查的事（R-245）：Dir 是仓库里的一个目录（会话的工作目录），
// SHAs 是要查的提交，Deploy 是正在运行的 ks 的构建提交（version.Commit，没有时为空）。只读，不改仓库。
type GitCheck struct {
	ReqID  string   `json:"req_id"`
	Dir    string   `json:"dir"`
	SHAs   []string `json:"shas,omitempty"`
	Deploy string   `json:"deploy,omitempty"`
}

// 提交在某条线上的情况（R-245）。
const (
	PlaceAncestor = "ancestor" // 直接在这条线上（是它的祖先）
	PlacePatch    = "patch"    // 不是祖先，但这条线上有补丁相同的提交（cherry-pick / rebase 过去的）
	PlacePicked   = "picked"   // 补丁对不上（摘的时候解决过冲突），但这条线上有用 cherry-pick -x 摘它的提交（说明里写着来源）
	PlaceNo       = "no"       // 不在
	PlaceUnknown  = "unknown"  // 查不了：本机仓库里没有这个提交，或部署版本不明
)

// CommitPlace 是一个提交是否已在 main、是否已在部署的版本里。
type CommitPlace struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject,omitempty"` // 本机仓库里这个提交的标题（找不到提交时为空）
	Main    string `json:"main" enum:"ancestor,patch,picked,no,unknown"`
	Deploy  string `json:"deploy" enum:"ancestor,patch,picked,no,unknown"`
}

// GitResult 是 daemon 的查询结果。Main 是主线分支名（main / master，取不到时为空）；
// Upstream 是它的上游（如 origin/main），没有上游时为空、NoRemote 为真；Ahead 是 main 比上游多几个提交。
type GitResult struct {
	ReqID    string        `json:"req_id"`
	Main     string        `json:"main,omitempty"`
	Upstream string        `json:"upstream,omitempty"`
	NoRemote bool          `json:"no_remote,omitempty"`
	Ahead    int           `json:"ahead"`
	Commits  []CommitPlace `json:"commits,omitempty"`
	Err      string        `json:"err,omitempty"`
}

// Task 是 daemon 从进程表认出的一个后台 shell（R-162）。
type Task struct {
	ID        string    `json:"id"`
	Label     string    `json:"label"` // run_in_background 时的描述，没有就是命令（截断）
	StartedAt time.Time `json:"started_at"`
}

// EventTasks：daemon 发现某会话的后台 shell 有变化时上报的合成事件，Tasks 是当前全集（R-162）。
const EventTasks = "KsTasks"

// ReplyMax 是随 Stop 上送的最后回复的字数上限（R-109）。
const ReplyMax = 20000

// PromptMax 是 UserPromptSubmit 上送的用户消息字数上限：足够容纳多段完整指令，避免对话中用户消息在 200 字处被硬截断。
const PromptMax = 8000

// ks wait 挂起等待：daemon 在等待开始 / 结束时上报的合成事件。
const (
	EventWait    = "KsWait"
	EventWaitEnd = "KsWaitEnd"
)

// EventMidReply：托管 agy 会话一轮进行中收到网页消息后，当场对这句话的回答（R-678）。
// daemon 从 agy 记录里取，时间是那一步的时间；Prompt 是那句网页消息，LastReply 是回答。不改会话状态。
const EventMidReply = "KsMidReply"

// MidReplyMax 是中途回答上送的字数上限（R-678）。
const MidReplyMax = 4000

// EventLiveMessage：会话公开可见消息实时同步事件（R-909）。
// 仅承载用户可见的公开进展（commentary）与正式答复（final），绝不携带隐藏推理、系统/开发指令、hook 反馈或工具原文；
// 落库进独立 turn_messages 表，不改会话状态、待命、唤醒、已读与审批语义。
const EventLiveMessage = "KsMessage"

const (
	MsgPhaseCommentary = "commentary"
	MsgPhaseFinal      = "final"

	MsgOriginLive        = "live"
	MsgOriginStopBlocked = "stop_blocked"
	MsgOriginBackfill    = "backfill"
)

// BackfillMessage 是安全回补单条可见消息的结构化载荷（绝不上传完整 transcript，R-909）。
type BackfillMessage struct {
	SourceID    string    `json:"source_id"`
	TurnID      string    `json:"turn_id,omitempty"`
	Instance    string    `json:"instance,omitempty"`
	Phase       string    `json:"phase" enum:"commentary,final"`
	Seq         int       `json:"seq,omitempty"`
	At          time.Time `json:"at"`
	Text        string    `json:"text"`
	ContentHash string    `json:"content_hash,omitempty"`
}

// BackfillItemResult 是回补预演或执行后每条候选消息的可核验结果（不回显敏感原文，R-909）。
type BackfillItemResult struct {
	SourceID    string    `json:"source_id"`
	TurnID      string    `json:"turn_id,omitempty"`
	Phase       string    `json:"phase"`
	Seq         int       `json:"seq,omitempty"`
	At          time.Time `json:"at"`
	TextRunes   int       `json:"text_runes"`
	ContentHash string    `json:"content_hash"`
	Status      string    `json:"status" enum:"missing,inserted,exists_message,exists_reply"`
}

// BackfillResult 是历史缺失检测、预演与幂等回补的汇总结果（R-909）。
type BackfillResult struct {
	SessionKey      string               `json:"session_key"`
	DryRun          bool                 `json:"dry_run"`
	From            string               `json:"from,omitempty"`
	To              string               `json:"to,omitempty"`
	Phases          []string             `json:"phases,omitempty"`
	ScannedTotal    int                  `json:"scanned_total"`
	MissingCount    int                  `json:"missing_count"`
	InsertedCount   int                  `json:"inserted_count"`
	SkippedExisting int                  `json:"skipped_existing"`
	Items           []BackfillItemResult `json:"items"`
}

// Decision 是下行到 daemon、等待注入的已决策项。
type Decision struct {
	ID         string    `json:"id"`
	Code       string    `json:"code"`
	SessionKey string    `json:"session_key"`
	Question   string    `json:"question"`
	Answer     string    `json:"answer"`
	AnsweredAt time.Time `json:"answered_at"`
	Delivered  bool      `json:"delivered,omitempty"` // 已接收，仅用于恢复 / 压缩时补注入
	Kind       string    `json:"kind,omitempty"`      // decision | feedback | note | assign | plan
	ReqCode    string    `json:"req_code,omitempty"`  // 关联需求编号；kind=plan 时是计划编号（P-n）
	ReqTitle   string    `json:"req_title,omitempty"`
	Files      []File    `json:"files,omitempty"`     // 答复 / 意见的附件（图片、录屏或任意文件）
	Quiet      bool      `json:"quiet,omitempty"`     // 不唤醒 ks wait（R-198）：照旧注入，下一轮开始或因别的消息唤醒时一并带上
	Advice        string    `json:"advice,omitempty"`         // kind=feedback：退回时主助理的验收建议（一句话，已标明出处；不是用户原话，R-242）
	Replyable     bool      `json:"replyable,omitempty"`      // 会话发来的团队消息（R-191）：送达时写上怎么回复，回复自动送回发消息的一方
	Version       int       `json:"version,omitempty"`        // 排队网页消息版本（R-905）
	ClaimRequired bool      `json:"claim_required,omitempty"` // 投递前必须先向 Hub 原子领取最新正文、引用和附件（R-905）
}

// StopQuestion 是停下提醒（R-291）的标题：kind = role。会话运行中时，daemon 在它这一轮结束（Stop）时拦下结束并送达这条提醒。
const StopQuestion = "用户请你停下"

// RelayDirectiveQuestion 是带授权换班指令（R-438）的下行标题前缀：kind = role。
// 待命会话经 ks wait 唤醒；运行中的会话由 daemon 在 Stop hook 拦截提示并喂入换班指引（不提前置 stopped_at / offline_at）。
const RelayDirectiveQuestion = "换班指令"

// IsRelayDirectiveQuestion 判断一条 KindRole 下行记录是否为换班指令（含 R-437 网页发起兼容前缀）。
func IsRelayDirectiveQuestion(q string) bool {
	return q == RelayDirectiveQuestion ||
		strings.HasPrefix(q, RelayDirectiveQuestion+" ") ||
		strings.HasPrefix(q, "用户发起了换班授权 ")
}

// File 是随决策下行的附件（图片或录屏）引用；daemon 下载到本地后在送达文字里给出路径。
type File struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mime string `json:"mime"`
}

// WS 消息类型。
const (
	MsgHello           = "hello"             // daemon → hub：设备信息
	MsgEvents          = "events"            // daemon → hub：批量事件
	MsgAck             = "ack"               // hub → daemon：已持久化的事件 ID
	MsgDecisions       = "decisions"         // hub → daemon：待注入决策全集（覆盖式）
	MsgDelivered       = "delivered"         // daemon → hub：决策已注入
	MsgConfig          = "config"            // hub → daemon：下发给设备的运行配置
	MsgSessions        = "sessions"          // hub → daemon：本设备上未结束会话的终端实例（daemon 重启后据此继续盯进程，R-204）
	MsgRoles           = "roles"             // hub → daemon：本设备上有身份的会话全集（覆盖式，R-82）
	MsgKeepOnline      = "keep_online"       // hub → daemon：本设备上未过期锁定在线的会话全集（覆盖式，R-421）
	MsgRelayExempt     = "relay_exempt"      // hub → daemon：本设备上未过期长任务豁免换班催促的会话全集（覆盖式，R-437）
	MsgRolePrompts     = "role_prompts"      // hub → daemon：用户改写过的身份提示词全集（覆盖式，R-98）
	MsgOrphans         = "orphans"           // daemon → hub：本机会话结束后还在跑（或已脱离 Agent）的后台进程全集（覆盖式，R-209）
	MsgStopProc        = "stop_proc"         // hub → daemon：停止其中一个（daemon 核对 pid + 启动时间后才发信号）
	MsgStopResult      = "stop_result"       // daemon → hub：停止结果
	MsgKillSession     = "kill_session"      // hub → daemon：核对 pid + 启动时间后结束会话的 Agent 进程，可选关闭所属终端（R-592）
	MsgKillResult      = "kill_result"       // daemon → hub：结束会话进程结果（R-592）
	MsgUsage           = "usage"             // daemon → hub：按分钟汇总的 token 用量与冷启动（只有数字，R-206）
	MsgUsageAck        = "usage_ack"         // hub → daemon：已存下的用量批次（Ack 里是批次号）
	MsgShells          = "shells"            // daemon → hub：后台命令的起止、结果与最后一行输出摘要（R-208，有变化的才发）
	MsgShellsAck       = "shells_ack"        // hub → daemon：已存下的后台命令批次（Ack 里是批次号）
	MsgGitCheck        = "git_check"         // hub → daemon：在本机仓库查提交是否已合入 main / 已部署，以及 main 有几个没推送的提交（R-245）
	MsgGitResult       = "git_result"        // daemon → hub：查询结果
	MsgWakeSession     = "wake_session"      // hub → daemon：唤醒空闲会话执行换班指令（R-470，仅支持的 Harness 如 agy）
	MsgWakeResult      = "wake_result"       // daemon → hub：唤醒空闲会话结果（R-470）
	MsgAccel           = "accel"             // daemon → hub：设备加速地址链路状态变化（R-554）
	MsgRoute           = "route"             // daemon → hub：设备主地址与切换状态变化（R-554）
	MsgAgyQuota        = "agy_quota"         // daemon → hub：本机 agy usage --json 读到的 Antigravity 剩余额度（R-626，覆盖式）
	MsgDeviceTools     = "device_tools"      // daemon → hub：本机已装工具与登录态快照（R-627，覆盖式）
	MsgProbeTools      = "probe_tools"       // hub → daemon：立即重新探测本机工具（R-627）
	MsgStartSession    = "start_session"     // hub → daemon：在本机后台直接开启新会话（R-627）
	MsgStartResult     = "start_result"      // daemon → hub：开启新会话结果（R-627）
	MsgProbeDirs       = "probe_dirs"        // hub → daemon：只读检查/按 git remote 扫描项目目录（R-627）
	MsgProbeDirsResult = "probe_dirs_result" // daemon → hub：项目目录探测结果（R-627）
	MsgPermRequest     = "perm_request"      // daemon → hub：纸鸢开启的 agy 会话越界/高风险操作授权请求（R-639）
	MsgPermReply       = "perm_reply"        // hub → daemon：用户批准/拒绝或超时/取消授权请求（R-639）
	MsgPromptSession   = "prompt_session"    // hub → daemon：向纸鸢开启的会话发送后续消息/引导（R-639）
	MsgCancelTurn      = "cancel_turn"       // hub → daemon：干净中止纸鸢开启会话的当前轮次（R-639）
	MsgLostAlive       = "lost_alive"        // daemon → hub：Hub 标为失联的会话里，本机核对仍在的会话键（Sessions 里 Lost 的那些，R-674）
	MsgManagedCheck    = "managed_check"     // daemon → hub：重启后接回的纸鸢托管会话键，请 Hub 回其中已记为结束的（R-677）
	MsgManagedEnded    = "managed_ended"     // hub → daemon：MsgManagedCheck 里 Hub 明确记为已结束的会话键，daemon 收掉进程并标记结束（R-677）
	MsgDeviceRex       = "device_rex"        // daemon → hub：本机 Rex 终端准备情况快照（覆盖式）
	MsgLaunchAck       = "launch_ack"        // Hub 已持久化 Rex 会话关联，Ack 为启动 ID
	MsgLaunchBound        = "launch_bound"         // daemon → hub：Rex 里开出的终端已关联到真实会话（或确认失败）
	MsgRexInstall         = "rex_install"          // hub → daemon：所有者确认后执行固定的 Rex 官方安装 / 启动服务流程
	MsgCodexQueueWake     = "codex_queue_wake"     // hub → daemon：用 codex queue 为合格的 Rex Codex 会话触发下一轮（R-902）
	MsgCodexQueueResult   = "codex_queue_result"   // daemon → hub：Codex 原生队列唤醒状态回报（queued / confirmed / failed / busy / skipped / expired）
	MsgCodexQueueAck      = "codex_queue_ack"      // hub → daemon：Hub 已确认收到唤醒结果（Ack 为 wake_id）
	MsgCodexQueueEligible = "codex_queue_eligible" // hub → daemon：本设备上当前获授权可走原生队列唤醒的 Rex Codex 会话全集（覆盖式）
	MsgCompactCap         = "compact_cap"          // daemon → hub：本机托管 agy ACP 会话的压缩运行态能力快照（覆盖式，R-904）
	MsgCompactEligible    = "compact_eligible"     // hub → daemon：本设备上当前获设备+项目授权允许按申请压缩的会话全集（覆盖式，R-904）
	MsgCompactSession     = "compact_session"      // hub → daemon：下发受控裸 /compact 压缩申请（R-904）
	MsgCompactAck         = "compact_ack"          // daemon → hub：对压缩申请的同步接手回执（含单轮待命豁免确认，R-904）
	MsgCompactResult      = "compact_result"       // daemon → hub：压缩与恢复状态迁移及核验证据回报（R-904）
	MsgCompactResultAck   = "compact_result_ack"   // hub → daemon：Hub 已持久化收到压缩结果（Ack 为 request_id:status，R-904）
	MsgCompactCancel      = "compact_cancel"       // hub → daemon：取消当前压缩申请（用户取消 / 停下 / 撤销授权，R-904）
)

// EndLostGone 是设备重新连接后核对、失联会话的进程已不在时 daemon 补发的 SessionEnd.reason（R-674）。
const EndLostGone = "lost_gone"

// EndManagedReaped 是后台服务重启后接回的托管会话在 Hub 上早已结束、daemon 关掉接回的进程后补发的 SessionEnd.reason（R-677），
// 只为在时间线写明原因；Hub 上会话本来就已结束，不改结束时间。
const EndManagedReaped = "managed_reaped"

// 单设备加速地址配置模式（R-554）。
const (
	DeviceAccelFollow = "follow" // 跟随全局（默认，空值等价）
	DeviceAccelCustom = "custom" // 自定义地址
	DeviceAccelOff    = "off"    // 不使用
)

// DeviceRouteConfig 是用户在网页上为单台设备配置的线路设置（R-554）。
type DeviceRouteConfig struct {
	// MainURL：自定义主地址；空表示跟随设备接入时的地址。
	MainURL string `json:"main_url,omitempty"`
	// AccelMode：加速地址模式：follow（默认，空值等价）/ custom / off。
	AccelMode string `json:"accel_mode,omitempty" enum:"follow,custom,off"`
	// AccelURL：AccelMode 为 custom 时的自定义加速地址。
	AccelURL string `json:"accel_url,omitempty"`
}

// DeviceRouteStatus 是设备上报的主地址当前值与未切换原因（R-554）。
type DeviceRouteStatus struct {
	// HubURL：设备当前实际连接的主地址。
	HubURL string `json:"hub_url,omitempty"`
	// TargetMainURL：最近一次未能切换过去的期望主地址（已切换或未配置时为空）。
	TargetMainURL string `json:"target_main_url,omitempty"`
	// MainError：主地址探测或切换失败原因；空表示无异常。
	MainError string `json:"main_error,omitempty"`
}

// 未填写对外地址时的统一提示（R-561），术语与网页 urlHint、docs/copywriting.md 保持一致。
const (
	PublicURLStatusHint = "未填写对外地址，外部服务无法使用接收地址等链接。Hub 若能从公网访问，请用户在「设置 → 访问地址」中填写。"
	PublicURLHookHint   = "未填写对外地址，外部服务无法使用这个地址。Hub 若能从公网访问，请用户在「设置 → 访问地址」中填写。"
)

// DeviceConfig 是 Hub 下发给 daemon 的运行配置。
type DeviceConfig struct {
	// SendLastReply 为真时 daemon 在 Stop 事件中附带截断的最后回复，供 Hub 生成摘要（D3 / D7）。
	SendLastReply bool `json:"send_last_reply"`
	// ContextRelay 按 Harness 配置的 3 档上下文提醒与换班阈值（R-426）。
	ContextRelay map[string]ContextRelayPolicy `json:"context_relay,omitempty"`
	// AccelURL：这台设备生效的加速地址（R-554，已按单设备配置与全局配置算好优先级）；空表示只走主地址。
	// 只用于文件：POST /api/agent/files、/api/agent/prototypes、/api/agent/assets/files 与 GET /api/agent/files/{id}；接口 JSON 和长连接仍走主地址。
	AccelURL string `json:"accel_url,omitempty"`
	// HubID：Hub 实例唯一标识（R-554），daemon 切换主地址前比对它以确认目标属于同一个 Hub。
	HubID string `json:"hub_id,omitempty"`
	// MainURL：单设备自定义的期望主地址（R-554）；空表示跟随设备接入时的地址。
	MainURL string `json:"main_url,omitempty"`
	// PublicURL：Hub 设置里的对外地址（R-561，设置 → 访问地址）；空表示未填写。
	PublicURL string `json:"public_url,omitempty"`
}

// Envelope 是 WebSocket 上的统一消息外壳。
type Envelope struct {
	Type        string               `json:"type"`
	Hello       *Hello               `json:"hello,omitempty"`
	Events      []Event              `json:"events,omitempty"`
	Ack         []string             `json:"ack,omitempty"`
	Decisions   []Decision           `json:"decisions,omitempty"`
	Delivered   []Delivery           `json:"delivered,omitempty"`
	Config      *DeviceConfig        `json:"config,omitempty"`
	Roles       map[string]string    `json:"roles,omitempty"`        // 会话键 → 身份
	KeepOnline  map[string]time.Time `json:"keep_online,omitempty"`  // 会话键 → 锁定在线截止时间（R-421）
	RelayExempt map[string]time.Time `json:"relay_exempt,omitempty"` // 会话键 → 长任务豁免截止时间（R-437）
	Sessions    []SessionInstance    `json:"sessions,omitempty"`
	LostAlive   []string             `json:"lost_alive,omitempty"` // MsgLostAlive：本机核对仍在的失联会话键（R-674）
	// ManagedKeys：MsgManagedCheck 时是本机重启后接回的托管会话键；MsgManagedEnded 时是其中 Hub 已记为结束的（R-677）
	ManagedKeys []string `json:"managed_keys,omitempty"`
	// RolePrompts：身份 → 用户改写后的提示词正文（只含改写过的；没有的身份用内置默认模板，R-98）。
	RolePrompts     map[string]string   `json:"role_prompts,omitempty"`
	Orphans         []OrphanProc        `json:"orphans,omitempty"`
	StopProc        *StopProc           `json:"stop_proc,omitempty"`
	StopResult      *StopResult         `json:"stop_result,omitempty"`
	KillSession     *KillSession        `json:"kill_session,omitempty"`
	KillResult      *KillResult         `json:"kill_result,omitempty"`
	GitCheck        *GitCheck           `json:"git_check,omitempty"`
	GitResult       *GitResult          `json:"git_result,omitempty"`
	WakeSession     *WakeSession        `json:"wake_session,omitempty"`
	WakeResult      *WakeResult         `json:"wake_result,omitempty"`
	Accel           *DeviceAccel        `json:"accel,omitempty"`             // 设备加速地址链路状态（R-554）
	Route           *DeviceRouteStatus  `json:"route,omitempty"`             // 设备主地址当前值与未切换原因（R-554）
	AgyQuota        *AgyQuota           `json:"agy_quota,omitempty"`         // 本机 Antigravity 剩余额度（R-626）
	DeviceTools     []DeviceToolInfo    `json:"device_tools,omitempty"`      // 本机已装工具与登录态快照（R-627）
	ProbeTools      *ProbeToolsReq      `json:"probe_tools,omitempty"`       // 触发本机工具重新探测（R-627）
	StartSession    *StartSessionReq    `json:"start_session,omitempty"`     // 跨设备后台开启新会话请求（R-627）
	StartResult     *StartSessionResult `json:"start_result,omitempty"`      // 跨设备后台开启新会话结果（R-627）
	ProbeDirs       *ProbeDirsReq       `json:"probe_dirs,omitempty"`        // 跨设备只读扫描项目目录（R-627）
	ProbeDirsResult *ProbeDirsResult    `json:"probe_dirs_result,omitempty"` // 跨设备项目目录扫描结果（R-627）
	PermRequest     *PermRequest        `json:"perm_request,omitempty"`      // 越界操作授权请求（R-639）
	PermReply       *PermReply          `json:"perm_reply,omitempty"`        // 授权请求答复（R-639）
	PromptSession   *PromptSessionReq   `json:"prompt_session,omitempty"`    // 后续消息/引导（R-639）
	CancelTurn      *CancelTurnReq      `json:"cancel_turn,omitempty"`       // 停止本轮（R-639）
	DeviceRex          *RexInfo              `json:"device_rex,omitempty"`           // 本机 Rex 准备情况
	LaunchBound        *LaunchBound          `json:"launch_bound,omitempty"`         // Rex 终端与真实会话的关联结果
	RexInstall         *RexInstallReq        `json:"rex_install,omitempty"`          // Rex 安装请求
	CodexQueueWake     *CodexQueueWakeReq    `json:"codex_queue_wake,omitempty"`     // Codex 原生队列唤醒请求（R-902）
	CodexQueueResult   *CodexQueueWakeResult `json:"codex_queue_result,omitempty"`   // Codex 原生队列唤醒结果（R-902）
	CodexQueueEligible map[string]bool       `json:"codex_queue_eligible,omitempty"` // 获授权走原生队列唤醒的 Rex Codex 会话键集合（R-902）
	CompactCaps        []CompactCapability   `json:"compact_caps,omitempty"`         // 本机托管 agy ACP 会话的压缩能力快照（R-904）
	CompactEligible    map[string]bool       `json:"compact_eligible,omitempty"`     // 获设备+项目授权允许按申请压缩的会话键集合（R-904）
	CompactSession     *CompactSessionReq    `json:"compact_session,omitempty"`      // 受控压缩申请（R-904）
	CompactAck         *CompactSessionAck    `json:"compact_ack,omitempty"`          // 压缩接手回执（R-904）
	CompactResult      *CompactResult        `json:"compact_result,omitempty"`       // 压缩状态回报（R-904）
	CompactCancel      *CompactCancelReq     `json:"compact_cancel,omitempty"`       // 取消压缩申请（R-904）
	// token 用量（R-206）：Batch 是批次号，Hub 存好后用 MsgUsageAck 回这个号
	Batch    string           `json:"batch,omitempty"`
	Usage    []UsageMinute    `json:"usage,omitempty"`
	Colds    []ColdStart      `json:"colds,omitempty"`
	Contexts []SessionContext `json:"contexts,omitempty"` // 实时上下文估算值（R-426）
	Agents   []AgentMeta      `json:"agents,omitempty"`   // 子任务派发信息（R-649）
	// 后台命令（R-208）：Batch 同上，Hub 存好后用 MsgShellsAck 回批次号
	Shells []ShellCmd `json:"shells,omitempty"`
}

// UsageMinute 是本机从对话记录里读出的、某会话（或子任务）某模型某一分钟的 token 用量累计值（绝对值，Hub 直接覆盖，重发不重复计）。
// 只有会话键、子任务编号、模型名和数字，不带对话内容（R-206）。
type UsageMinute struct {
	Key      string `json:"k"`
	Agent    string `json:"a,omitempty"`
	Model    string `json:"model,omitempty"`
	Minute   int64  `json:"m"`    // Unix 分钟
	Input    int64  `json:"in"`   // 没命中缓存的输入
	CacheW   int64  `json:"cw"`   // 写缓存（含两个档位）
	CacheW1h int64  `json:"cw1h"` // 其中写进 1 小时档的（其余是 5 分钟档）
	CacheR   int64  `json:"cr"`   // 读缓存（只算命中率）
	Output   int64  `json:"out"`  // 输出
	Requests int    `json:"n"`    // 回复次数（去重后）
}

// 子任务派发时有没有选模型（R-649）。
const (
	AgentPickSet     = "set"     // 派子任务时指定了模型
	AgentPickInherit = "inherit" // 没指定，跟主会话同一模型
)

// AgentMeta 是本机从 Claude Code 子任务记录旁的 agent-<id>.meta.json 与任务说明第一行读出的派发信息（R-649）。
// 只有任务名、类型、指定的模型和任务说明第一行「模型：档位 — 理由」，不带任务说明正文。读不到的字段留空，页面显示淡色「-」。
type AgentMeta struct {
	Key    string `json:"k"`
	Agent  string `json:"a"`
	Label  string `json:"label,omitempty"`  // 任务名（派发时的 description）
	Type   string `json:"type,omitempty"`   // 子任务类型（subagent_type）
	Pick   string `json:"pick,omitempty"`   // set / inherit；空表示读不到
	Model  string `json:"model,omitempty"`  // 指定的模型（Pick 为 set 时）
	Tier   string `json:"tier,omitempty"`   // 任务说明第一行「模型：」后的档位
	Reason string `json:"reason,omitempty"` // 同一行破折号后的理由
}

// 冷启动起因（R-206）。
const (
	ColdIdle    = "idle"    // 闲置超过缓存档位
	ColdCompact = "compact" // 上下文压缩
	ColdModel   = "model"   // 换了模型
	ColdFirst   = "start"   // 这份记录的第一次回复
	ColdOther   = "other"   // 看不出起因
)

// ColdStart 是一次缓存重建：单次回复写缓存（Codex 是未命中缓存的输入）超过阈值。
type ColdStart struct {
	Key       string `json:"k"`
	Agent     string `json:"a,omitempty"`
	Model     string `json:"model,omitempty"`
	At        int64  `json:"at"`     // Unix 毫秒
	Tokens    int64  `json:"tokens"` // 这次重算的 token 数
	Cause     string `json:"cause" enum:"idle,compact,model,start,other"`
	IdleMin   int    `json:"idle_min"` // 距上一次回复多少分钟（第一次回复为 0）
	PrevModel string `json:"prev_model,omitempty"`
}

// 后台命令的结果（R-208）。
const (
	ShellRunning = "running" // 还在跑
	ShellOK      = "ok"      // 成功（退出码 0）
	ShellFailed  = "failed"  // 失败（退出码非 0）
	ShellStopped = "stopped" // 被停止（Agent 停掉、到了后台时限、被信号终止、纸鸢停的）
	ShellEnded   = "ended"   // 已结束，退出码未知（进程不在了，没收到结束通知）
	ShellLost    = "lost"    // 结束时间和退出码都不知道（本功能上线前开始、进程早已不在的）
)

// 后台命令的类型（R-208，按命令自动识别）。
const (
	ShellBuild   = "build"   // 构建 / 测试
	ShellDeploy  = "deploy"  // 部署
	ShellService = "service" // 服务（开发服务器等常驻进程）
	ShellPoll    = "poll"    // 轮询（until / while 循环里 sleep、tail -f、gh run watch）
	ShellOther   = "other"
)

// ShellCmd 是一条后台命令（R-208）：Claude Code run_in_background 的命令，或 Codex 会话下活过宽限期的后台 shell。
// 只带类型、描述、命令、起止、退出码和最后一行输出的摘要（截断），不带输出内容本身。
type ShellCmd struct {
	Key    string `json:"k"`
	Agent  string `json:"a,omitempty"`   // 子任务里开的：子任务的 agent_id
	Ref    string `json:"ref"`           // tool_use_id；Codex 的后台 shell 是“sh-进程号@启动时间”
	Task   string `json:"tid,omitempty"` // 对应 R-162 后台任务的 ID（sh-进程号），网页据此不重复列
	Kind   string `json:"kind" enum:"build,deploy,service,poll,other"`
	Label  string `json:"label"` // run_in_background 的描述，没有就是命令摘要（截断）
	Cmd    string `json:"cmd"`   // 完整命令（截断到 1000 字），悬停时看
	Start  int64  `json:"start"` // Unix 毫秒
	End    int64  `json:"end,omitempty"`
	Status string `json:"status" enum:"running,ok,failed,stopped,ended,lost"`
	Exit   *int   `json:"exit,omitempty"`
	Last   string `json:"last,omitempty"`               // 最后一行输出（截到 160 字），只在本机读输出文件得到
	Hot    string `json:"hot,omitempty" enum:"cpu,mem"` // 跑飞：CPU 长时间占满 / 内存持续上涨
	HotAt  int64  `json:"hot_at,omitempty"`             // 从什么时候开始（Unix 毫秒）
	RSSKB  int64  `json:"rss_kb,omitempty"`             // 跑飞时整棵进程树的常驻内存
}

// 后台进程状态（R-209）。
const (
	ProcOrphan   = "orphan"   // 开它的 Agent 进程（会话）已经结束，它还在跑
	ProcDetached = "detached" // 会话还在，但它已脱离 Agent（父进程变成 1，Agent 管不到它），可能仍在用
)

// OrphanProc 是 daemon 认出的一棵后台进程树（以根进程为准）：会话开出来、会话结束后仍在跑，或已脱离 Agent。
type OrphanProc struct {
	ID         string    `json:"id"`    // 根进程“进程号@启动时间”
	Pid        int       `json:"pid"`   // 根进程号
	Start      string    `json:"start"` // 根进程启动时间（ps lstart 原文，核对用）
	StartedAt  time.Time `json:"started_at"`
	State      string    `json:"state" enum:"orphan,detached"`
	Cmd        string    `json:"cmd"`
	Cwd        string    `json:"cwd,omitempty"`
	SessionKey string    `json:"session_key,omitempty"`
	Ports      []int     `json:"ports,omitempty"` // 在监听的 TCP 端口（命令行里写了 --port 的排第一）
	CPU        float64   `json:"cpu"`             // 整棵树的 %CPU 之和
	RSSKB      int64     `json:"rss_kb"`          // 整棵树的常驻内存（KB）
	Procs      int       `json:"procs"`           // 树里的进程数
}

// StopProc 是 Hub 转来的停止请求。Force 为假时发 SIGTERM，为真时发 SIGKILL。
type StopProc struct {
	ReqID string `json:"req_id"`
	Pid   int    `json:"pid"`
	Start string `json:"start"`
	Force bool   `json:"force,omitempty"`
}

// 停止结果。
const (
	StopExited  = "exited"  // SIGTERM 后全部退出
	StopRunning = "running" // SIGTERM 后几秒仍在运行（可再选强制）
	StopKilled  = "killed"  // SIGKILL 后已退出
	StopFailed  = "failed"  // 发了信号仍在运行，或发信号出错
	StopRefused = "refused" // 核对不通过，没有发信号
	StopGone    = "gone"    // 进程已经不在了，没有发信号
)

// StopResult 是 daemon 的停止结果。
type StopResult struct {
	ReqID   string `json:"req_id"`
	Result  string `json:"result"`
	Signal  string `json:"signal,omitempty"` // SIGTERM / SIGKILL；没发信号时为空
	Detail  string `json:"detail,omitempty"`
	Waited  int    `json:"waited_ms,omitempty"` // 发信号后等了多久
	Remain  int    `json:"remain,omitempty"`    // 还在运行的进程数
	Signals int    `json:"signals,omitempty"`   // 发了信号的进程数
}

// KillSessionTarget 是要远程结束的一个会话终端实例（进程号@启动时间，R-592）。
type KillSessionTarget struct {
	Instance string `json:"instance"`
	Pid      int    `json:"pid"`
	Start    string `json:"start"`
}

// KillSession 是 Hub 转来的远程结束会话进程请求（R-592）。
// Force 为假时请进程退出（SIGTERM），为真时强制结束（SIGKILL）；Windows 均为 TerminateProcess。
// CloseTerminal 为真时，Agent 进程退出后按安全边界关闭所属终端（tmux 窗格或非 tmux 上一级交互 shell；Windows 忽略）。
// KillBgTasks 为真时，连同这个会话开出、仍在跑的后台任务（不含 ks wait）一起结束（先请退出，几秒未退自动强制结束）。
type KillSession struct {
	ReqID         string              `json:"req_id"`
	SessionKey    string              `json:"session_key"`
	Tool          string              `json:"tool"`
	Targets       []KillSessionTarget `json:"targets"`
	Force         bool                `json:"force,omitempty"`
	CloseTerminal bool                `json:"close_terminal,omitempty"`
	KillBgTasks   bool                `json:"kill_bg_tasks,omitempty"`
	// Managed：纸鸢开的托管会话（agy acp / codex exec，R-656）：后台服务直接关掉托管进程并记为已结束，不核对终端实例、不叫醒会话。
	Managed bool `json:"managed,omitempty"`
}

// 终端关闭结果（R-592）。
const (
	TermClosed      = "closed"      // 已关闭对应 tmux 窗格或交互终端
	TermKept        = "kept"        // 按安全边界保留终端（窗格/shell 内有其他进程，或上级不是交互 shell）
	TermUnsupported = "unsupported" // 平台不支持关闭终端（如 Windows）
)

// KillTargetResult 是单个终端实例的结束结果（R-592）。
type KillTargetResult struct {
	Instance       string `json:"instance"`
	Pid            int    `json:"pid"`
	Result         string `json:"result"`
	Signal         string `json:"signal,omitempty"`
	Detail         string `json:"detail,omitempty"`
	Terminal       string `json:"terminal,omitempty"`
	TerminalDetail string `json:"terminal_detail,omitempty"`
}

// KillResult 是 daemon 对 KillSession 的汇总结果（R-592）。
type KillResult struct {
	ReqID          string             `json:"req_id"`
	Result         string             `json:"result"`
	Signal         string             `json:"signal,omitempty"`
	Detail         string             `json:"detail,omitempty"`
	Terminal       string             `json:"terminal,omitempty"`
	TerminalDetail string             `json:"terminal_detail,omitempty"`
	Targets        []KillTargetResult `json:"targets,omitempty"`
	BgTotal        int                `json:"bg_total,omitempty"`
	BgKilled       int                `json:"bg_killed,omitempty"`
	BgRemain       int                `json:"bg_remain,omitempty"`
	BgDetail       string             `json:"bg_detail,omitempty"`
	Waited         int                `json:"waited_ms,omitempty"`
}

// SessionInstance 是 Hub 记着的一个未结束会话的终端实例（进程号@启动时间）。
type SessionInstance struct {
	Key          string `json:"key"`
	Instance     string `json:"instance,omitempty"`
	PrevInstance string `json:"prev_instance,omitempty"`
	// Lost：Hub 上这个会话标为失联（设备断开超时）。daemon 据此核对：还在的回 MsgLostAlive，
	// 进程已不在的补发 SessionEnd（reason = lost_gone），判断不了的不回（R-674）。
	Lost bool `json:"lost,omitempty"`
}

// Daemon 能力标识（随 MsgHello 上报，供 Hub 判断旧版 daemon 兼容性，R-470 / R-554 / R-592）。
const (
	CapWakeSession = "wake_session"
	CapDeviceRoute = "device_route"
	CapKillSession = "kill_session"
	// CapManagedEnd：后台服务支持直接结束纸鸢开的托管会话（KillSession.Managed，R-656）。
	CapManagedEnd = "managed_end"
)

// DeviceAccel 是设备向 Hub 上报的加速地址链路状态（R-554）。
// State 取值：on（在用加速地址）、down（已改回主地址，暂不可用）、off（未用，没设加速地址或设备链路关了）、unknown（已配置、尚未探测或使用）。
type DeviceAccel struct {
	State     string     `json:"state" enum:"on,down,off,unknown"`
	RetryAt   *time.Time `json:"retry_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// AgyQuota 是设备上 agy usage --json 读到的 Antigravity 账号剩余额度（R-626）。
// 只存比例与重置时间，不存账号信息。
type AgyQuota struct {
	Groups    []AgyQuotaGroup `json:"groups"`
	CheckedAt time.Time       `json:"checked_at" doc:"设备读取额度的时间"`
	// DefaultModel 是设备上 agy 设置里的默认模型显示名（如 Gemini 4 Neon (High)）；读不到为空。
	DefaultModel string `json:"default_model,omitempty" doc:"agy 默认模型显示名"`
}

// AgyQuotaGroup 是一组共享额度的模型（如 Gemini Models、Claude and GPT models）。
type AgyQuotaGroup struct {
	Name    string           `json:"name"`
	Models  []string         `json:"models,omitempty" doc:"本组包含的模型显示名（取自 agy usage 的组说明）"`
	Buckets []AgyQuotaBucket `json:"buckets"`
}

// AgyQuotaBucket 是一个额度窗口：window 为 5h 或 weekly，remaining 为 0~1 的剩余比例。
type AgyQuotaBucket struct {
	Window    string     `json:"window" doc:"额度窗口：5h / weekly"`
	Remaining float64    `json:"remaining" doc:"剩余比例 0~1"`
	ResetAt   *time.Time `json:"reset_at,omitempty" doc:"额度完全恢复的时间；未开始计时（未使用过）时省略"`
}

// Hello 是 daemon 连接后上报的设备信息。
type Hello struct {
	Version      string             `json:"version"`
	Hostname     string             `json:"hostname"`
	Platform     string             `json:"platform"`
	Capabilities []string           `json:"capabilities,omitempty"`
	Accel        *DeviceAccel       `json:"accel,omitempty"`
	Route        *DeviceRouteStatus `json:"route,omitempty"`
}

// Delivery 记录一次注入。
type Delivery struct {
	DecisionID string    `json:"decision_id"`
	SessionKey string    `json:"session_key"`
	TurnID     string    `json:"turn_id,omitempty"`
	Time       time.Time `json:"time"`
}

// WakeSession 是 Hub 请求本机 daemon 唤醒空闲会话执行换班指令的载荷（R-470）。
type WakeSession struct {
	ReqID      string `json:"req_id"`
	SessionKey string `json:"session_key"`
	Tool       string `json:"tool"`
	SessionID  string `json:"session_id"`
	Cwd        string `json:"cwd,omitempty"`
	Prompt     string `json:"prompt"`
	AuthCode   string `json:"auth_code,omitempty"`
}

// WakeResult 是 daemon 尝试唤醒空闲会话后回传的结果（R-470）。
type WakeResult struct {
	ReqID  string `json:"req_id"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// HookRequest 是 ks hook 发给本机 daemon 的请求。
type HookRequest struct {
	Tool    string            `json:"tool"`
	Event   string            `json:"event"`
	Payload map[string]any    `json:"payload"`
	Env     map[string]string `json:"env,omitempty"`
	PPID    int               `json:"ppid"`
}

// HookResponse 是 daemon 给 hook 的回复；Context 非空时由 hook 作为 additionalContext 输出。
type HookResponse struct {
	Context string `json:"context,omitempty"`
	// Block 非空时 hook 拦下这次结束（Stop），并把它作为理由交给 Agent 继续处理（R-83）
	Block string `json:"block,omitempty"`
	// Deny 非空时 PreToolUse hook 直接拒绝本次工具调用，并把理由交给 Agent（R-435）
	Deny string `json:"deny,omitempty"`
}

// 附件类型（R-221）：只有这几种图片、录屏在页面里直接显示；其它文件（包括 SVG、HTML）一律按下载返回，不在页面里打开。
var inlineMime = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
	"video/mp4": ".mp4", "video/webm": ".webm", "video/quicktime": ".mov",
}

// InlineMime：可以在页面里直接显示的图片或录屏。
func InlineMime(mime string) bool { _, ok := inlineMime[mime]; return ok }

// IsImage：能直接显示的图片（不含 SVG）。
func IsImage(mime string) bool { return InlineMime(mime) && len(mime) > 6 && mime[:6] == "image/" }

// IsVideo：能直接播放的录屏。
func IsVideo(mime string) bool { return InlineMime(mime) && len(mime) > 6 && mime[:6] == "video/" }

// MediaExt 是图片 / 录屏的扩展名；其它类型返回空。
func MediaExt(mime string) string { return inlineMime[mime] }
