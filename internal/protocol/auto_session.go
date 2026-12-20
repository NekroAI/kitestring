package protocol

import (
	"strings"
	"time"
)

// 自动开会话与设备工具探测相关常量（R-627）。
const (
	// CapAutoSession 表示 daemon 支持设备工具检测、目录扫描与跨设备自动开新会话（R-627）。
	CapAutoSession = "auto_session"
	// CapManagedACP 表示 daemon 支持 agy ACP 授权审批回传、多轮引导、停止本轮与重启接回（R-639）。
	CapManagedACP = "managed_acp"
	// CapRexLaunch 表示 daemon 会检测 Rex，并能在本机 Rex 交互终端里开启 Claude Code / Codex 会话。
	// 没有这个能力的旧 daemon 会忽略 StartSessionReq.Launch，Hub 不能把 Rex 请求发给它（否则 Codex 会被悄悄当成 exec）。
	CapRexLaunch = "rex_launch"
	// CapRexInstall 表示 daemon 能执行固定的 Rex 官方安装 / 启动服务流程。
	CapRexInstall = "rex_install"
	// CapCodexQueue 表示 daemon 支持用官方 codex queue --thread <UUID> --message 唤醒本机 Rex 启动的交互式 Codex 会话。
	CapCodexQueue = "codex_queue"
	// CapCodexQueueStatusAck 表示 daemon 支持按 wake_id:status 精确确认 Codex 队列唤醒状态，防止迟到的 queued 回执误确认 confirmed。
	CapCodexQueueStatusAck = "codex_queue_ack_status"
	// CapMessageClaim 表示 daemon 在投递网页消息前会向 Hub 原子领取，支持安全修改与撤回（R-905）。
	CapMessageClaim = "message_claim"
	// CapCodexRexLaunchOpts 表示 daemon 在 Rex 终端开启 Codex 会话时支持默认完整访问与自动压缩阈值启动参数。
	CapCodexRexLaunchOpts = "codex_rex_launch_opts"
	// CapDSHBridge 表示 daemon 支持 DSH 状态探测、/instance 查询以及 Windows 本机回环 HTTP 通道。
	CapDSHBridge = "dsh_bridge"

	// 会话实际运行方式（随会话持久化；设备偏好只影响以后开启的会话）。
	LaunchTerminal = "terminal" // 用户自己在终端里开的会话（只观察）
	LaunchRex      = "rex"      // 纸鸢在本机 Rex 交互终端里开启（原生终端会话，不托管进程）
	LaunchExec     = "exec"     // codex exec 后台进程（纸鸢托管）
	LaunchACP      = "acp"      // agy ACP 或其兼容的后台方式（纸鸢托管）

	// 开启会话的进展阶段。
	StageAccepted  = "accepted"         // 请求已受理
	StageTerminal  = "terminal_created" // Rex 终端已创建，真实会话尚未回报
	StageOnline    = "online"           // 真实会话已回报（hook 已到达）
	StageNeedsUser = "needs_user"       // 终端在等人处理（首次信任、登录、权限确认等）
	StageFailed    = "failed"

	// Rex 准备情况。
	RexNotInstalled = "not_installed" // 本机找不到 rex 命令
	RexStopped      = "server_stopped"
	RexUnreachable  = "unreachable" // 服务在但连不上 / 返回异常
	RexUnsupported  = "unsupported" // 版本或平台不支持
	RexReady        = "ready"
	RexInstalling   = "installing"

	// 工具登录状态取值。
	AuthLoggedIn  = "logged_in"
	AuthLoggedOut = "logged_out"
	AuthUnknown   = "unknown"

	// 登录状态来源。
	AuthSourceAuto   = "auto"
	AuthSourceManual = "manual"

	// 单台设备默认与允许的同时开启会话上限（D-11072 #8）。
	DefaultDeviceMaxConcurrent = 3
	MinDeviceMaxConcurrent     = 1
	MaxDeviceMaxConcurrent     = 32

	// Codex 自动压缩阈值允许范围（token 数）；0 表示留空沿用本机默认。
	MinCodexAutoCompactTokenLimit = 1000
	MaxCodexAutoCompactTokenLimit = 10_000_000

	// 会话执行权限模式（D-11072 #5）。
	SessionModeAuto        = "auto"
	SessionModeAcceptEdits = "accept_edits"
	SessionModePlan        = "plan"
	SessionModeDefault     = "default"
)

// 自动开启会话要求的最低工具版本（R-627）；Hub 在「版本过低」提示里写明所需版本（R-731）。
const (
	AgyMinVersion    = "1.5.15" // agy -p headless 新建会话
	CodexMinVersion  = "0.1.0"  // codex exec --json 与 login status
	ClaudeMinVersion = "1.0.0"  // claude --session-id 与 auth status
	RexMinVersion    = "1.0.0"  // rex new / window new --json
)

// ToolMinVersion 返回自动开启会话要求的最低版本；不需要版本判断的工具返回空。
func ToolMinVersion(tool string) string {
	switch tool {
	case ToolAgy:
		return AgyMinVersion
	case ToolCodex:
		return CodexMinVersion
	case ToolClaude:
		return ClaudeMinVersion
	}
	return ""
}

const CodexRexUnavailable = "无法确认 Codex 支持 --no-daemon，请更新目标设备上的 Codex CLI 和纸鸢后重新检测"

// DeviceToolInfo 是设备后台服务上报的单个 CLI 工具安装与登录态快照（R-627）。
// 仅包含版本号、安装状态、登录状态与安全摘要，绝不包含账号邮箱、Token 或凭据原文。
type DeviceToolInfo struct {
	CodexNoDaemon    bool      `json:"codex_no_daemon,omitempty" doc:"Codex 交互式 CLI 支持 --no-daemon，允许在 Rex 中单独启动"`
	CodexQueue       bool      `json:"codex_queue,omitempty" doc:"Codex CLI 支持 queue --thread --message 原生队列唤醒"`
	CodexFullAccess  bool      `json:"codex_full_access,omitempty" doc:"Codex CLI 支持 -a never 与 -s danger-full-access 完整访问参数"`
	CodexAutoCompact     bool      `json:"codex_auto_compact,omitempty" doc:"Codex CLI 支持通过 -c 传入 model_auto_compact_token_limit"`
	WrapperOnly          bool      `json:"wrapper_only,omitempty"` // Windows 未找到可直接启动的原生程序
	DSHProfiles          []string  `json:"dsh_profiles,omitempty" doc:"本机已初始化的 DSH 配置（如 desktop、web）"`
	DSHConnectedProfiles []string  `json:"dsh_connected_profiles,omitempty" doc:"已接入纸鸢插件的 DSH 配置"`
	Tool                 string    `json:"tool" enum:"agy,codex,claude,dsh"`
	Installed     bool      `json:"installed"`
	Version       string    `json:"version,omitempty"`
	MinVersionOK  bool      `json:"min_version_ok"`
	AuthState     string    `json:"auth_state" enum:"logged_in,logged_out,unknown"`
	AuthSource    string    `json:"auth_source" enum:"auto,manual"`
	AuthNote      string    `json:"auth_note,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
}

// ToolUserConfig 是用户在「设置 → 设备」中为单个工具保存的配置（R-627）。
type ToolUserConfig struct {
	// AutoEnabled：是否允许纸鸢在该设备上自动开启/唤醒此工具会话；nil 表示沿用该工具默认策略（agy 默认开、Codex 与 Claude Code 默认关）。
	AutoEnabled *bool `json:"auto_enabled,omitempty"`
	// ManualAuthState：手动登录标记（"" 沿用自动检测 | logged_in | logged_out）。
	// logged_out 始终生效（只会收紧）；logged_in 只在自动检测结果为「未知」时生效，已检测到退出登录时不能被旧标记掩盖。
	ManualAuthState string `json:"manual_auth_state,omitempty" enum:",logged_in,logged_out"`
	// LaunchMode：启动方式。Claude Code 只有 rex；Codex 为 rex 或 exec，留空沿用原有 exec（兼容旧配置）；agy 不用此项。
	LaunchMode string `json:"launch_mode,omitempty" enum:",rex,exec"`
	// AutoCompactEnabled：是否允许纸鸢在该设备上对已验证的托管 agy ACP 会话按申请压缩上下文（R-904）。
	// 默认关闭（nil / false）；必须由设备所有者明确开启，不能沿用 AutoEnabled。
	AutoCompactEnabled *bool `json:"auto_compact_enabled,omitempty"`
	// CodexFullAccess：是否允许纸鸢在该设备上经 Rex 新开的可写 Codex 会话默认使用完整访问权限（never + danger-full-access）。
	// 默认关闭（nil / false）；必须由设备所有者主动开启，只读会话始终强制只读。
	CodexFullAccess *bool `json:"codex_full_access,omitempty"`
	// CodexAutoCompactTokenLimit：纸鸢经 Rex 新开 Codex 会话时通过原生 model_auto_compact_token_limit 传入的自动压缩阈值（token 数）；
	// 0 表示留空，沿用本机默认值。
	CodexAutoCompactTokenLimit int `json:"codex_auto_compact_token_limit,omitempty"`
}

// DeviceToolConfig 是用户在「设置 → 设备」中为单台设备保存的工具开关与并发配置（R-627）。
type DeviceToolConfig struct {
	Tools         map[string]ToolUserConfig `json:"tools,omitempty"`
	MaxConcurrent int                       `json:"max_concurrent,omitempty"`
}

// DefaultToolAutoEnabled 返回每种工具「允许纸鸢自动开会话」的默认开关（D-10705 / D-11072 #3 / D14）。
// Antigravity 默认开，Codex 与 Claude Code 默认关，须用户在每台设备上明确打开。
func DefaultToolAutoEnabled(tool string) bool {
	return tool == ToolAgy
}

// EffectiveToolAutoEnabled 计算某台设备上某种工具的最终「允许自动开启」开关值。
func EffectiveToolAutoEnabled(tool string, cfg *DeviceToolConfig) bool {
	if cfg != nil && cfg.Tools != nil {
		if tc, ok := cfg.Tools[tool]; ok && tc.AutoEnabled != nil {
			return *tc.AutoEnabled
		}
	}
	return DefaultToolAutoEnabled(tool)
}

// EffectiveToolAutoCompactEnabled 计算某台设备上某种工具是否已由所有者明确开启「按申请压缩上下文」（R-904）。
// 默认关闭，第一期仅支持 agy；绝不沿用 AutoEnabled。
func EffectiveToolAutoCompactEnabled(tool string, cfg *DeviceToolConfig) bool {
	if tool != ToolAgy || cfg == nil || cfg.Tools == nil {
		return false
	}
	tc, ok := cfg.Tools[ToolAgy]
	return ok && tc.AutoCompactEnabled != nil && *tc.AutoCompactEnabled
}

// EffectiveCodexFullAccess 返回该设备上 Codex Rex 可写会话是否已由所有者开启「默认完整访问」（默认关闭）。
func EffectiveCodexFullAccess(cfg *DeviceToolConfig) bool {
	if cfg == nil || cfg.Tools == nil {
		return false
	}
	tc, ok := cfg.Tools[ToolCodex]
	return ok && tc.CodexFullAccess != nil && *tc.CodexFullAccess
}

// EffectiveCodexAutoCompactTokenLimit 返回该设备上为 Codex Rex 会话配置的自动压缩阈值（token 数）；未配置或非法返回 0。
func EffectiveCodexAutoCompactTokenLimit(cfg *DeviceToolConfig) int {
	if cfg == nil || cfg.Tools == nil {
		return 0
	}
	tc, ok := cfg.Tools[ToolCodex]
	if !ok || tc.CodexAutoCompactTokenLimit < MinCodexAutoCompactTokenLimit || tc.CodexAutoCompactTokenLimit > MaxCodexAutoCompactTokenLimit {
		return 0
	}
	return tc.CodexAutoCompactTokenLimit
}

// LaunchModes 返回工具可选的启动方式；第一项为新配置推荐值。
func LaunchModes(tool string) []string {
	switch tool {
	case ToolClaude:
		return []string{LaunchRex}
	case ToolCodex:
		return []string{LaunchRex, LaunchExec}
	case ToolAgy:
		return []string{LaunchACP}
	}
	return nil
}

// EffectiveLaunchMode 返回设备上某工具以后开启会话时使用的启动方式。
// Codex 没有保存过启动方式时沿用原有 exec，不因为装了 Rex 或 Rex 故障而自动切换。
func EffectiveLaunchMode(tool string, cfg *DeviceToolConfig) string {
	switch tool {
	case ToolClaude:
		return LaunchRex
	case ToolAgy:
		return LaunchACP
	case ToolCodex:
		if cfg != nil && cfg.Tools != nil {
			if tc, ok := cfg.Tools[tool]; ok && (tc.LaunchMode == LaunchRex || tc.LaunchMode == LaunchExec) {
				return tc.LaunchMode
			}
		}
		return LaunchExec
	}
	return ""
}

// IsManagedLaunch 判断按某运行方式开启的会话是否由纸鸢托管进程（可停止本轮、强制结束、空闲回收）。
// 运行方式为空的历史记录只来自旧版的 agy ACP / codex exec，按原有托管处理；Rex 与手开终端都不托管。
func IsManagedLaunch(tool, launch string) bool {
	switch launch {
	case LaunchExec, LaunchACP:
		return tool == ToolAgy || tool == ToolCodex
	case "":
		return tool == ToolAgy || tool == ToolCodex
	}
	return false
}

// EffectiveToolAuthState 结合自动探测与手动标记计算最终登录状态及来源。
// 手动「未登录」始终生效；手动「已登录」只在自动检测为未知时生效，已检测到的退出登录不会被旧标记掩盖。
func EffectiveToolAuthState(info DeviceToolInfo, cfg *DeviceToolConfig) (state, source string) {
	if cfg != nil && cfg.Tools != nil {
		if tc, ok := cfg.Tools[info.Tool]; ok {
			switch tc.ManualAuthState {
			case AuthLoggedOut:
				return AuthLoggedOut, AuthSourceManual
			case AuthLoggedIn:
				if info.AuthState != AuthLoggedIn && info.AuthState != AuthLoggedOut {
					return AuthLoggedIn, AuthSourceManual
				}
			}
		}
	}
	switch info.AuthState {
	case AuthLoggedIn, AuthLoggedOut, AuthUnknown:
		src := info.AuthSource
		if src == "" {
			src = AuthSourceAuto
		}
		return info.AuthState, src
	default:
		return AuthUnknown, AuthSourceAuto
	}
}

// EffectiveMaxConcurrent 返回设备同时运行由纸鸢开启会话的上限（默认 3，范围 1～32）。
func EffectiveMaxConcurrent(cfg *DeviceToolConfig) int {
	if cfg == nil || cfg.MaxConcurrent <= 0 {
		return DefaultDeviceMaxConcurrent
	}
	if cfg.MaxConcurrent < MinDeviceMaxConcurrent {
		return MinDeviceMaxConcurrent
	}
	if cfg.MaxConcurrent > MaxDeviceMaxConcurrent {
		return MaxDeviceMaxConcurrent
	}
	return cfg.MaxConcurrent
}

// ProbeToolsReq 是 Hub 请求设备立即重新探测本机已装工具的载荷（R-627）。
type ProbeToolsReq struct {
	ReqID string `json:"req_id"`
}

// StartSessionReq 是 Hub 下发给目标设备后台服务的开启新会话指令（R-627）。
type StartSessionReq struct {
	ManualLogin bool   `json:"manual_login,omitempty"` // 仅检测未知时允许使用人工登录标记
	ReqID       string `json:"req_id"`
	Tool        string `json:"tool"`
	Role        string `json:"role,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	Cwd         string `json:"cwd"`
	Worktree    bool   `json:"worktree,omitempty"`
	Model       string `json:"model,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Prompt      string `json:"prompt"`
	HandoffCode string `json:"handoff_code,omitempty"`
	Task        string `json:"task,omitempty"`
	// ReadOnly 为真时（如评审 / 顾问）使用只读沙箱且不创建写代码 worktree。
	ReadOnly bool `json:"read_only,omitempty"`
	// Launch 是要求的运行方式（rex / exec / acp）；留空按旧版行为（agy ACP、codex exec）。
	// 只有声明了 CapRexLaunch 的 daemon 才会收到 rex，旧 daemon 不会把它当成 exec。
	Launch string `json:"launch,omitempty"`
	// CodexFullAccess 仅由 Hub 按设备所有者开关与是否只读计算，严禁由调用方透传；
	// 仅对声明了 CapCodexRexLaunchOpts 的 daemon 且经 Rex 新开的可写 Codex 会话生效。
	CodexFullAccess bool `json:"codex_full_access,omitempty"`
	// CodexAutoCompactTokenLimit 仅由 Hub 按设备配置读取；>0 时启动 Codex Rex 会话通过原生 model_auto_compact_token_limit 传入。
	CodexAutoCompactTokenLimit int `json:"codex_auto_compact_token_limit,omitempty"`
}

// StartSessionResult 是目标设备后台服务执行 StartSessionReq 后回传的结果（R-627）。
type StartSessionResult struct {
	ReqID           string `json:"req_id"`
	OK              bool   `json:"ok"`
	Tool            string `json:"tool,omitempty"`
	SessionKey      string `json:"session_key,omitempty"`
	ConversationID  string `json:"conversation_id,omitempty"`
	ActualCwd       string `json:"actual_cwd,omitempty"`
	WorktreeCreated bool   `json:"worktree_created,omitempty"`
	Error           string `json:"error,omitempty"`
	// Launch 是实际运行方式；Stage 是返回时的进展（Rex 开出的会话可能只到 terminal_created，真实会话稍后经 MsgLaunchBound 回报）。
	Launch   string `json:"launch,omitempty"`
	Stage    string `json:"stage,omitempty"`
	LaunchID string `json:"launch_id,omitempty"`
	// Terminal 是 Rex 里的显示名（会话 / 标签页名），不含本机地址或 Rex 内部编号。
	Terminal   string `json:"terminal,omitempty"`
	FullAccess bool   `json:"full_access,omitempty"`
}

// LaunchBound 是 daemon 在 Rex 终端里的会话回报（或确认失败、超时）后发给 Hub 的关联结果。
// 带上开启时的项目、身份与目录，Hub 重启丢了等待记录也能正确登记。
type LaunchBound struct {
	ReqID          string `json:"req_id"`
	LaunchID       string `json:"launch_id"`
	Tool           string `json:"tool"`
	OK             bool   `json:"ok"`
	Stage          string `json:"stage"`
	SessionKey     string `json:"session_key,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	ProjectID      string `json:"project_id,omitempty"`
	Role           string `json:"role,omitempty"`
	Cwd            string `json:"cwd,omitempty"`
	Terminal       string `json:"terminal,omitempty"`
	FullAccess     bool   `json:"full_access,omitempty"`
	Error          string `json:"error,omitempty"`
}

// RexInfo 是设备上报的 Rex 准备情况：只有状态、版本与简短原因，不含本机路径、端点地址或环境。
// 图形客户端是否连着不影响就绪判断。
type RexInfo struct {
	State       string           `json:"state" enum:"not_installed,server_stopped,unreachable,unsupported,ready,installing"`
	Version     string           `json:"version,omitempty"`
	Source      string           `json:"source,omitempty" enum:",path,app,user,known" doc:"rex 命令在哪里找到：PATH、Rex App 内、纸鸢安装的位置或其他常见位置"`
	InPath      bool             `json:"in_path" doc:"rex 是否在 PATH 里；不在 PATH 也能用，纸鸢按完整路径调用"`
	Platform    string           `json:"platform,omitempty" doc:"如 darwin_arm64、linux_amd64、windows_amd64"`
	Installable bool             `json:"installable" doc:"这台设备能否由纸鸢一键安装 Rex"`
	Persistent  bool             `json:"persistent,omitempty" doc:"服务已设为开机或登录后自动运行（读得到时）"`
	Note        string           `json:"note,omitempty"`
	CheckedAt   time.Time        `json:"checked_at"`
	Install     *RexInstallState `json:"install,omitempty" doc:"最近一次安装 / 启动服务的进度与结果"`
}

// Rex 安装动作。客户端只能选其中一个，不能指定命令、下载源、参数或路径。
const (
	RexActionInstall     = "install"      // 下载官方稳定版、校验、装到当前用户目录，并按选择启动服务
	RexActionStartServer = "start_server" // 已有 rex 命令，只启动服务（可选设为登录后自动运行）
)

// RexInstallReq 是 Hub 转给 daemon 的 Rex 安装请求（仅所有者确认后发起）。
type RexInstallReq struct {
	ReqID   string `json:"req_id"`
	Action  string `json:"action" enum:"install,start_server"`
	Persist bool   `json:"persist"` // 设为登录 / 开机后自动运行（用户级，不需要管理员）
}

// Rex 安装阶段。
const (
	RexPhaseQueued      = "queued"
	RexPhaseDownloading = "downloading"
	RexPhaseVerifying   = "verifying"
	RexPhaseInstalling  = "installing"
	RexPhaseStarting    = "starting"
	RexPhaseDone        = "done"
	RexPhasePartial     = "partial" // 程序装好了，但服务没起来或有一步要人工完成
	RexPhaseFailed      = "failed"
)

// RexInstallState 是 Rex 安装进度与结果。
type RexInstallState struct {
	ReqID     string    `json:"req_id"`
	Action    string    `json:"action"`
	Phase     string    `json:"phase" enum:"queued,downloading,verifying,installing,starting,done,partial,failed"`
	Version   string    `json:"version,omitempty"`
	Message   string    `json:"message,omitempty"`
	Commands  []string  `json:"commands,omitempty" doc:"需要在目标设备上手动完成时，适用于该设备的可复制命令"`
	DocURL    string    `json:"doc_url,omitempty" doc:"官方说明页"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ProbeDirsReq 是 Hub 请求目标设备只读检查路径并按 git remote 扫描候选目录的载荷（R-627）。
type ProbeDirsReq struct {
	ReqID         string   `json:"req_id"`
	ProjectRemote string   `json:"project_remote,omitempty"`
	ProjectName   string   `json:"project_name,omitempty"`
	KnownRoots    []string `json:"known_roots,omitempty"`
	CheckPaths    []string `json:"check_paths,omitempty"`
}

// ProbeDirCandidate 是目标设备上按 git remote 扫描到的候选项目目录。
type ProbeDirCandidate struct {
	Path     string `json:"path"`
	Remote   string `json:"remote,omitempty"`
	Worktree bool   `json:"worktree,omitempty"`
}

// ProbeDirsResult 是目标设备返回的目录探测结果（R-627）。
type ProbeDirsResult struct {
	ReqID         string              `json:"req_id"`
	ExistingPaths []string            `json:"existing_paths,omitempty"`
	Candidates    []ProbeDirCandidate `json:"candidates,omitempty"`
	Error         string              `json:"error,omitempty"`
}

// NormalizeAgyACPMode 把会话执行模式规整为 agy acp 接受的 modeId（R-639 / D-11072 #5）：
// - 只读角色（评审 / 顾问）或 plan 强制为 "plan"；
// - accept_edits / accept-edits 规整为 "accept-edits"；
// - default 保持 "default"；
// - 默认（开发等）为 "auto"（自动处理，越界时确认）。
func NormalizeAgyACPMode(mode string, readOnly bool) string {
	if readOnly {
		return "plan"
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "plan":
		return "plan"
	case "accept_edits", "accept-edits":
		return "accept-edits"
	case "default":
		return "default"
	default:
		return "auto"
	}
}

// PermOption 是 agy acp session/request_permission 提供的单个授权选项（R-639）。
type PermOption struct {
	OptionID string `json:"option_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // allow_once | allow_always | reject_once | reject_always
}

// PermRequest 是 daemon 上报给 Hub 的越界操作授权请求（R-639 / D-11072 #5）。
type PermRequest struct {
	PermID      string       `json:"perm_id"`
	SessionKey  string       `json:"session_key"`
	ToolCallID  string       `json:"tool_call_id,omitempty"`
	ToolName    string       `json:"tool_name"`
	ToolKind    string       `json:"tool_kind,omitempty"`
	Title       string       `json:"title,omitempty"`
	Summary     string       `json:"summary"`
	RawInput    string       `json:"raw_input,omitempty"`
	Reason      string       `json:"reason,omitempty"`
	Mode        string       `json:"mode,omitempty"`
	Options     []PermOption `json:"options"`
	RequestedAt time.Time    `json:"requested_at"`
}

// PermReply 是 Hub 回传给 daemon 的授权决定（R-639）。
// Reason 取值：user（用户本人操作）| timeout（超时自动拒绝）| cancelled（会话停止/取消）| disconnected（设备断开）。
type PermReply struct {
	PermID     string `json:"perm_id"`
	SessionKey string `json:"session_key"`
	Approved   bool   `json:"approved"`
	OptionID   string `json:"option_id,omitempty"`
	Note       string `json:"note,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// PromptSessionReq 是 Hub 向本机纸鸢开启的会话发送后续消息 / 引导的指令（R-639）。
type PromptSessionReq struct {
	ReqID      string `json:"req_id"`
	SessionKey string `json:"session_key"`
	DecisionID string `json:"decision_id,omitempty"`
	Text       string `json:"text"`
	Files      []File `json:"files,omitempty"`
}

// CancelTurnReq 是 Hub 请求中止本机纸鸢开启会话当前轮次的指令（R-639）。
type CancelTurnReq struct {
	ReqID      string `json:"req_id"`
	SessionKey string `json:"session_key"`
}

// Codex 原生队列唤醒状态取值（R-902）。入队（queued）不算处理中，只有匹配的新一轮事件（confirmed）才确认开始处理。
const (
	CodexWakeDispatching = "dispatching" // Hub 已下发，等待设备回执
	CodexWakeQueued      = "queued"      // 已调用 codex queue 或结果不确定，等待匹配的 UserPromptSubmit 确认
	CodexWakeConfirmed   = "confirmed"   // 已在匹配会话的 UserPromptSubmit 核对关联标记并注入
	CodexWakeFailed      = "failed"      // 唤醒前置检查不通过或命令明确失败
	CodexWakeBusy        = "busy"        // 会话正在运行或等待权限确认，未入队，本轮结束后再处理
	CodexWakeSkipped     = "skipped"     // 无需队列唤醒（例如已有前台 ks wait 或已有进行中的队列唤醒）
	CodexWakeExpired     = "expired"     // 入队后超时未收到匹配的 UserPromptSubmit
)

// CodexQueueWakeReq 是 Hub 下发给目标设备后台服务的 Codex 原生队列唤醒请求（R-902）。
// 仅面向已授权设备上由纸鸢通过 Rex 启动、仍存活且准确绑定的交互式 Codex；严禁携带消息正文或凭据。
type CodexQueueWakeReq struct {
	WakeID      string   `json:"wake_id"`
	SessionKey  string   `json:"session_key"`
	SessionID   string   `json:"session_id"`
	DecisionIDs []string `json:"decision_ids,omitempty"`
}

// CodexQueueWakeResult 是目标设备后台服务回报给 Hub 的 Codex 原生队列唤醒状态（R-902）。
type CodexQueueWakeResult struct {
	WakeID     string    `json:"wake_id"`
	SessionKey string    `json:"session_key"`
	Status     string    `json:"status" enum:"queued,confirmed,failed,busy,skipped,expired"`
	QueueID    string    `json:"queue_id,omitempty"` // codex queue 返回的队列项 ID（仅诊断，不等同于 hook turn_id）
	TurnID     string    `json:"turn_id,omitempty"`  // 确认时对应的新一轮 turn_id
	Reason     string    `json:"reason,omitempty"`
	At         time.Time `json:"at"`
}

// 设备上某工具不能开启时的原因代码（界面据此给下一步操作，文案由 Reason 给出）。
const (
	BlockNone           = ""
	BlockUnsupported    = "unsupported_tool"
	BlockRevoked        = "revoked"
	BlockOffline        = "offline"
	BlockOldDaemon      = "old_daemon"       // 设备上的纸鸢版本旧，需更新
	BlockDisabled       = "disabled"         // 这台设备没允许自动开启此工具
	BlockNotProbed      = "not_probed"       // 还没有可信的检测结果
	BlockNotInstalled   = "not_installed"    // 没装此工具
	BlockVersion        = "version"          // 版本过低或读不到
	BlockLoggedOut      = "logged_out"       // 未登录
	BlockAuthUnknown    = "auth_unknown"     // 登录状态未知
	BlockRexMissing     = "rex_not_ready"    // 选了 Rex，但 Rex 没装好 / 没启动 / 连不上
	BlockProjectBlocked = "project_disabled" // 项目禁止自动开启
	BlockQuota          = "quota"            // 额度保护
)

// HarnessStatus 是 Hub 为一台设备上的一个工具汇总的状态：安装、登录、授权、启动方式与当前能否开启。
// 「设置 → 设备」「设置 → Harness」与新建会话面板都读这一份，避免各自判断。
type HarnessStatus struct {
	Tool            string    `json:"tool" enum:"agy,codex,claude"`
	Installed       bool      `json:"installed"`
	Version         string    `json:"version,omitempty"`
	MinVersion      string    `json:"min_version,omitempty"`
	VersionOK       bool      `json:"version_ok"`
	Probed          bool      `json:"probed" doc:"是否有检测结果"`
	CheckedAt       time.Time `json:"checked_at,omitempty"`
	AuthState       string    `json:"auth_state" enum:"logged_in,logged_out,unknown"`
	AuthSource      string    `json:"auth_source" enum:"auto,manual"`
	AuthNote        string    `json:"auth_note,omitempty"`
	ManualAuthState string    `json:"manual_auth_state,omitempty" enum:",logged_in,logged_out"`
	ManualIgnored   bool      `json:"manual_ignored,omitempty" doc:"保存过「已登录」标记，但检测到已退出登录，标记不生效"`
	AutoEnabled     bool      `json:"auto_enabled"`
	AutoIsDefault   bool      `json:"auto_is_default" doc:"开关沿用工具默认值（没单独设过）"`
	LaunchMode      string    `json:"launch_mode" enum:"rex,exec,acp"`
	LaunchModes     []string  `json:"launch_modes"`
	LaunchModeSet   bool      `json:"launch_mode_set" doc:"用户为这台设备明确选过启动方式"`
	NeedsRex        bool      `json:"needs_rex"`
	Ready                bool   `json:"ready" doc:"现在能否由纸鸢在这台设备上开启此工具"`
	Block                string `json:"block,omitempty" doc:"不能开启的原因代码"`
	Reason               string `json:"reason,omitempty" doc:"不能开启的原因（给人看）"`
	AutoCompactEnabled          bool   `json:"auto_compact_enabled" doc:"是否允许该设备上的托管 agy 会话按申请压缩上下文（默认关，R-904）"`
	AutoCompactSupported        bool   `json:"auto_compact_supported" doc:"该设备的工具版本与后台服务是否满足按申请压缩条件（R-904）"`
	AutoCompactReason           string `json:"auto_compact_reason,omitempty" doc:"当前无法按申请压缩的原因（给人看，R-904）"`
	CodexFullAccess             bool   `json:"codex_full_access" doc:"该设备上经 Rex 新开的可写 Codex 会话是否默认使用完整访问权限（默认关）"`
	CodexFullAccessSupported    bool   `json:"codex_full_access_supported" doc:"该设备的后台服务与 Codex CLI 是否支持默认完整访问"`
	CodexFullAccessReason       string `json:"codex_full_access_reason,omitempty" doc:"当前无法使用默认完整访问的原因（给人看）"`
	CodexAutoCompactTokenLimit  int    `json:"codex_auto_compact_token_limit,omitempty" doc:"该设备上经 Rex 新开的 Codex 会话自动压缩阈值（token 数；0 表示沿用本机默认）"`
	CodexAutoCompactSupported   bool   `json:"codex_auto_compact_supported" doc:"该设备的后台服务与 Codex CLI 是否支持传入自动压缩阈值"`
	CodexAutoCompactReason      string `json:"codex_auto_compact_reason,omitempty" doc:"当前无法传入自动压缩阈值的原因（给人看）"`
}
