package protocol

import (
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// R-904 第一期：已验证的纸鸢托管 agy 1.6.0 ACP 按申请压缩上下文与恢复收信。
const (
	// CapAgyCompact 表示 daemon 支持托管 agy ACP 会话按申请压缩上下文、单轮待命豁免、消息暂缓持久化与检查点核验（R-904）。
	CapAgyCompact = "agy_compact"

	// AgyACPCompactMinVersion 是第一期允许按申请自动压缩的 agy 最低已验证版本（R-903 / R-904）。
	AgyACPCompactMinVersion = "1.6.0"

	// 压缩申请结构化字段上限（遵守设计原则第 13 条：超限当场拒收，不静默截断）。
	CompactFocusMaxRunes    = 300
	CompactNextStepMaxRunes = 300
	CompactKeepFilesMax     = 10
	CompactKeepFileMaxRunes = 200

	// 压缩请求状态（docs/context-compact-design.md 第 4 节）。
	CompactRequested   = "requested"    // Hub 已持久化请求，等待 daemon 确认接手
	CompactWaitingIdle = "waiting_idle" // daemon 已接手并登记单轮待命豁免，等待本轮结束且完全空闲
	CompactRunning     = "running"      // 已复核空闲、暂停普通消息并记录基线，已发送独立裸 /compact
	CompactConfirmed   = "confirmed"    // 已核验同实例可归属的新 SYSTEM/CHECKPOINT/DONE 且 step_index 递增
	CompactRecovered   = "recovered"    // 恢复信息与原收信通道已确认可用，暂停消息已释放
	CompactFailed      = "failed"       // 明确拒绝、校验失败或执行报错
	CompactCancelled   = "cancelled"    // 用户取消、停止、撤销授权或宿主/手动已先行压缩
	CompactUnknown     = "unknown"      // 超时、断线重启或无归属检查点，结果未知，不计成功、不自动重发

	// 压缩来源标记（用于区分代理申请与宿主/手动先行压缩）。
	CompactSourceAgent  = "agent"
	CompactSourceManual = "manual"
	CompactSourceHost   = "host"
)

// IsCompactTerminal 判断压缩请求是否已进入终态。
func IsCompactTerminal(status string) bool {
	switch status {
	case CompactRecovered, CompactFailed, CompactCancelled, CompactUnknown:
		return true
	}
	return false
}

// IsCompactActive 判断压缩请求是否仍在进行中（非终态）。
func IsCompactActive(status string) bool {
	switch status {
	case CompactRequested, CompactWaitingIdle, CompactRunning, CompactConfirmed:
		return true
	}
	return false
}

// ValidateCompactFields 校验 session_compact 的结构化字段（原则第 13 条：超限或非法路径当场拒绝，不静默截断）。
// 返回规整后的 focus、keepFiles、nextStep；出错时返回可读中文原因。
func ValidateCompactFields(focus string, keepFiles []string, nextStep string) (string, []string, string, error) {
	focus = strings.TrimSpace(focus)
	if n := utf8.RuneCountInString(focus); n > CompactFocusMaxRunes {
		return "", nil, "", fmt.Errorf("focus 共 %d 字，超过 %d 字上限，请精简后重试", n, CompactFocusMaxRunes)
	}
	nextStep = strings.TrimSpace(nextStep)
	if n := utf8.RuneCountInString(nextStep); n > CompactNextStepMaxRunes {
		return "", nil, "", fmt.Errorf("next_step 共 %d 字，超过 %d 字上限，请精简后重试", n, CompactNextStepMaxRunes)
	}
	if len(keepFiles) > CompactKeepFilesMax {
		return "", nil, "", fmt.Errorf("keep_files 共 %d 条，超过 %d 条上限，请精简后重试", len(keepFiles), CompactKeepFilesMax)
	}
	var cleanFiles []string
	seen := make(map[string]bool, len(keepFiles))
	for i, raw := range keepFiles {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		if n := utf8.RuneCountInString(f); n > CompactKeepFileMaxRunes {
			return "", nil, "", fmt.Errorf("keep_files[%d] 共 %d 字，超过 %d 字上限，请使用更短的工作区相对路径", i, n, CompactKeepFileMaxRunes)
		}
		if strings.ContainsAny(f, "\r\n\x00") {
			return "", nil, "", fmt.Errorf("keep_files[%d] 含有非法控制字符，仅允许工作区相对路径", i)
		}
		norm := strings.ReplaceAll(f, "\\", "/")
		if strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "~") || (len(norm) >= 2 && norm[1] == ':') {
			return "", nil, "", fmt.Errorf("keep_files[%d]（%s）不能是绝对路径或主目录路径，请改用工作区内的相对路径", i, f)
		}
		cleaned := path.Clean(norm)
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return "", nil, "", fmt.Errorf("keep_files[%d]（%s）超出工作区范围，请改用工作区内的相对路径", i, f)
		}
		if !seen[cleaned] {
			seen[cleaned] = true
			cleanFiles = append(cleanFiles, cleaned)
		}
	}
	return focus, cleanFiles, nextStep, nil
}

// CompactCapability 是设备后台服务上报的单个托管会话压缩运行态能力快照（R-904）。
// 仅记录运行通道、宿主版本、命令可用性与核验条件，不含对话正文或凭据。
type CompactCapability struct {
	SessionKey       string    `json:"session_key"`
	Instance         string    `json:"instance,omitempty"`
	ManagedACP       bool      `json:"managed_acp"`
	HostVersion      string    `json:"host_version,omitempty"`
	VersionOK        bool      `json:"version_ok"`
	HasCompactCmd    bool      `json:"has_compact_cmd"`
	HasModelReply    bool      `json:"has_model_reply"`
	CanSendNative    bool      `json:"can_send_native"`
	CanVerify        bool      `json:"can_verify"`
	CanResume        bool      `json:"can_resume"`
	ActiveSubagents  int       `json:"active_subagents,omitempty"`
	RunningShells    int       `json:"running_shells,omitempty"`
	PendingPerms     int       `json:"pending_perms,omitempty"`
	KsWaitActive     bool      `json:"ks_wait_active,omitempty"`
	Model            string    `json:"model,omitempty"`
	Mode             string    `json:"mode,omitempty"`
	Reason           string    `json:"reason,omitempty"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// CompactSessionReq 是 Hub 下发给目标设备后台服务的按申请压缩指令（R-904）。
// daemon 仅按固定裸命令 /compact 触发，严禁将任何自由文本拼入命令。
type CompactSessionReq struct {
	RequestID  string   `json:"request_id"`
	SessionKey string   `json:"session_key"`
	Instance   string   `json:"instance,omitempty"`
	ApplyTurn  int      `json:"apply_turn"`
	Focus      string   `json:"focus,omitempty"`
	KeepFiles  []string `json:"keep_files,omitempty"`
	NextStep   string   `json:"next_step,omitempty"`
}

// CompactSessionAck 是设备后台服务对 CompactSessionReq 的同步接手回执（R-904）。
// 仅当 Accepted=true 时 daemon 已持久化该申请并登记本轮单次待命豁免。
type CompactSessionAck struct {
	RequestID          string `json:"request_id"`
	SessionKey         string `json:"session_key"`
	Accepted           bool   `json:"accepted"`
	Deduplicated       bool   `json:"deduplicated,omitempty"`
	Status             string `json:"status,omitempty"`
	Instance           string `json:"instance,omitempty"`
	BaseCheckpointStep int    `json:"base_checkpoint_step"`
	BaseMaxStep        int    `json:"base_max_step"`
	Reason             string `json:"reason,omitempty"`
}

// CompactCancelReq 是 Hub 下发给目标设备取消当前压缩申请的指令（用户取消、停下或撤销授权，R-904）。
type CompactCancelReq struct {
	RequestID  string `json:"request_id,omitempty"`
	SessionKey string `json:"session_key"`
	Reason     string `json:"reason,omitempty"`
}

// CompactResult 是设备后台服务向 Hub 回报的压缩状态迁移与核验结果（R-904）。
// 压缩确认（confirmed）与恢复确认（recovered）分别上报；重连后未确认结果按 request_id 幂等补传。
type CompactResult struct {
	RequestID               string    `json:"request_id"`
	SessionKey              string    `json:"session_key"`
	Instance                string    `json:"instance"`
	Status                  string    `json:"status" enum:"waiting_idle,running,confirmed,recovered,failed,cancelled,unknown"`
	Source                  string    `json:"source,omitempty" enum:",agent,manual,host"`
	BaseCheckpointStep      int       `json:"base_checkpoint_step"`
	BaseMaxStep             int       `json:"base_max_step"`
	ConfirmedCheckpointStep int       `json:"confirmed_checkpoint_step"`
	Reason                  string    `json:"reason,omitempty"`
	At                      time.Time `json:"at"`
}

// CompactRequestView 是对外暴露给会话详情与工作台的压缩请求只读摘要（R-904）。
type CompactRequestView struct {
	RequestID               string     `json:"request_id"`
	Status                  string     `json:"status" enum:"requested,waiting_idle,running,confirmed,recovered,failed,cancelled,unknown"`
	Source                  string     `json:"source,omitempty" enum:",agent,manual,host"`
	ApplyTurn               int        `json:"apply_turn,omitempty"`
	BaseCheckpointStep      int        `json:"base_checkpoint_step"`
	ConfirmedCheckpointStep int        `json:"confirmed_checkpoint_step"`
	Reason                  string     `json:"reason,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	StartedAt               *time.Time `json:"started_at,omitempty"`
	ConfirmedAt             *time.Time `json:"confirmed_at,omitempty"`
	RecoveredAt             *time.Time `json:"recovered_at,omitempty"`
	UpdatedAt               time.Time  `json:"updated_at"`
}
