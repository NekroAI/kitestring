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

	// 会话执行权限模式（D-11072 #5）。
	SessionModeAuto        = "auto"
	SessionModeAcceptEdits = "accept_edits"
	SessionModePlan        = "plan"
	SessionModeDefault     = "default"
)

// 自动开启会话要求的最低工具版本（R-627）；Hub 在「版本过低」提示里写明所需版本（R-731）。
const (
	AgyMinVersion   = "1.5.15" // agy -p headless 新建会话
	CodexMinVersion = "0.1.0"  // codex exec --json 与 login status
)

// ToolMinVersion 返回自动开启会话要求的最低版本；不需要版本判断的工具返回空。
func ToolMinVersion(tool string) string {
	switch tool {
	case ToolAgy:
		return AgyMinVersion
	case ToolCodex:
		return CodexMinVersion
	}
	return ""
}

// DeviceToolInfo 是设备后台服务上报的单个 CLI 工具安装与登录态快照（R-627）。
// 仅包含版本号、安装状态、登录状态与安全摘要，绝不包含账号邮箱、Token 或凭据原文。
type DeviceToolInfo struct {
	Tool         string    `json:"tool" enum:"agy,codex,claude"`
	Installed    bool      `json:"installed"`
	Version      string    `json:"version,omitempty"`
	MinVersionOK bool      `json:"min_version_ok"`
	AuthState    string    `json:"auth_state" enum:"logged_in,logged_out,unknown"`
	AuthSource   string    `json:"auth_source" enum:"auto,manual"`
	AuthNote     string    `json:"auth_note,omitempty"`
	CheckedAt    time.Time `json:"checked_at"`
}

// ToolUserConfig 是用户在「设置 → 设备」中为单个工具保存的配置（R-627）。
type ToolUserConfig struct {
	// AutoEnabled：是否允许纸鸢在该设备上自动开启/唤醒此工具会话；nil 表示沿用该工具默认策略（agy 默认开、Codex 默认关、Claude 始终关）。
	AutoEnabled *bool `json:"auto_enabled,omitempty"`
	// ManualAuthState：当自动检测未知或用户手动覆盖时的登录标记（"" 沿用自动检测 | logged_in | logged_out）。
	ManualAuthState string `json:"manual_auth_state,omitempty" enum:",logged_in,logged_out"`
}

// DeviceToolConfig 是用户在「设置 → 设备」中为单台设备保存的工具开关与并发配置（R-627）。
type DeviceToolConfig struct {
	Tools         map[string]ToolUserConfig `json:"tools,omitempty"`
	MaxConcurrent int                       `json:"max_concurrent,omitempty"`
}

// DefaultToolAutoEnabled 返回每种工具「允许纸鸢自动开会话」的默认开关（D-10705 / D-11072 #3）。
// Antigravity 默认开，Codex 默认关，Claude Code 始终只观察（关）。
func DefaultToolAutoEnabled(tool string) bool {
	return tool == ToolAgy
}

// EffectiveToolAutoEnabled 计算某台设备上某种工具的最终「允许自动开启」开关值。
// Claude Code 永远返回 false（只观察）。
func EffectiveToolAutoEnabled(tool string, cfg *DeviceToolConfig) bool {
	if tool == ToolClaude {
		return false
	}
	if cfg != nil && cfg.Tools != nil {
		if tc, ok := cfg.Tools[tool]; ok && tc.AutoEnabled != nil {
			return *tc.AutoEnabled
		}
	}
	return DefaultToolAutoEnabled(tool)
}

// EffectiveToolAuthState 结合自动探测与手动标记计算最终登录状态及来源。
func EffectiveToolAuthState(info DeviceToolInfo, cfg *DeviceToolConfig) (state, source string) {
	if cfg != nil && cfg.Tools != nil {
		if tc, ok := cfg.Tools[info.Tool]; ok {
			switch tc.ManualAuthState {
			case AuthLoggedIn, AuthLoggedOut:
				return tc.ManualAuthState, AuthSourceManual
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
