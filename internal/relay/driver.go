package relay

import (
	"context"
	"fmt"
	"strings"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// SpawnRequest 描述 RelayDriver 自动拉起接班新会话所需的参数（R-426 / R-469）。
type SpawnRequest struct {
	HandoffCode string
	FromSession string
	Title       string
	Model       string
	Cwd         string
	Prompt      string
	Doing       string
	RelaySeq    int
}

// SpawnResult 描述 RelayDriver 拉起新会话的结果。
// Supported 为 false 时表示该 Harness 或当前环境不支持自动拉起，调用方应优雅降级为手动接力提示。
type SpawnResult struct {
	Supported      bool
	ConversationID string
	Title          string
	Tool           string
	DegradedReason string
	// Headless 为 true 表示新会话在独立的 agy -p 后台进程里运行（R-626），不在发起会话的 agy 进程里。
	Headless bool
}

// WakeRequest 描述向空闲会话投递唤醒提示词所需的参数（R-470）。
type WakeRequest struct {
	SessionKey     string
	ConversationID string
	Cwd            string
	Prompt         string
	AuthCode       string
	// Confirmed 可选：调用方（daemon）收到该会话新一轮 hook 事件时通知此通道，用于以真实信号确认唤醒成功。
	Confirmed <-chan struct{}
}

// WakeResult 描述唤醒空闲会话的结果（R-470）。
// Supported 为 false 表示该工具不支持唤醒空闲会话；Started 为 true 表示已收到真实启动信号或已干净执行完成。
// Done 非空表示后台唤醒进程仍在执行中，进程退出时会写入结果并关闭通道（供 daemon 做并发去重与生命周期回收）。
type WakeResult struct {
	Supported bool
	Started   bool
	Tool      string
	Detail    string
	Done      <-chan error
}

// Driver 是可插拔的 Harness 换班自动拉起与空闲唤醒驱动接口（R-426 / R-470）。
type Driver interface {
	Tool() string
	SupportsAutoSpawn() bool
	Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error)
	SupportsWakeIdle() bool
	Wake(ctx context.Context, req WakeRequest) (WakeResult, error)
}

// SupportsWakeIdle 返回指定 Harness 是否支持唤醒空闲会话（R-470）。
func SupportsWakeIdle(tool string) bool {
	return ForTool(tool).SupportsWakeIdle()
}

// FallbackDriver 用于暂不支持自动拉起与空闲唤醒的 Harness（如 claude / codex / dsh），预留扩展口并优雅降级。
type FallbackDriver struct {
	tool string
}

func (d FallbackDriver) Tool() string            { return d.tool }
func (d FallbackDriver) SupportsAutoSpawn() bool { return false }
func (d FallbackDriver) SupportsWakeIdle() bool  { return false }

func (d FallbackDriver) Spawn(_ context.Context, req SpawnRequest) (SpawnResult, error) {
	name := d.tool
	if name == "" {
		name = "当前工具"
	}
	return SpawnResult{
		Supported:      false,
		Tool:           d.tool,
		DegradedReason: fmt.Sprintf("%s 暂不支持自动拉起接班会话，已生成定向交接单 %s，请在新会话中运行 ks takeover --handoff %s 完成接力", name, req.HandoffCode, req.HandoffCode),
	}, nil
}

func (d FallbackDriver) Wake(_ context.Context, _ WakeRequest) (WakeResult, error) {
	name := d.tool
	if name == "" {
		name = "当前工具"
	}
	return WakeResult{
		Supported: false,
		Started:   false,
		Tool:      d.tool,
		Detail:    fmt.Sprintf("%s 暂不支持唤醒空闲会话", name),
	}, nil
}

// ForTool 返回指定 Harness 对应的 RelayDriver。当前首发支持 Antigravity（agy），其余返回优雅降级驱动。
func ForTool(tool string) Driver {
	t := strings.ToLower(strings.TrimSpace(tool))
	if t == protocol.ToolAgy {
		return &AgyDriver{}
	}
	return FallbackDriver{tool: t}
}
