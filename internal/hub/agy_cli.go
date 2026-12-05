package hub

import (
	"context"
	"strings"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// agy 命令行同一时间只跑一个对话（R-597）：同一进程里接棒或切换到别的对话后，旧对话不会再收到结束事件，
// 记录会一直停在等你回复、instance 仍指向这个进程，被算成「一个进程承载多个会话」，当前会话也就无法远程结束。

// isAgyCLI 只认 agy 命令行的前台会话；桌面 / IDE 等一个进程承载多个会话的客户端不在此列。
func isAgyCLI(x store.Session) bool {
	return x.Tool == protocol.ToolAgy && !x.Background && strings.ToLower(strings.TrimSpace(x.Client)) == "cli"
}

// agyCLIClaims 判断这条事件是否说明会话接手了它所在的进程：主线程的会话开始或提交提示词（含接棒首条、切回旧会话）。
func agyCLIClaims(next store.Session, ev protocol.Event) bool {
	if !isAgyCLI(next) || ev.AgentID != "" || ev.Instance == "" || next.Instance != ev.Instance {
		return false
	}
	if next.State == store.StateEnded || !next.LastActiveAt.Equal(ev.Time) { // 乱序到达的旧事件不算
		return false
	}
	return ev.Name == "SessionStart" || ev.Name == "UserPromptSubmit"
}

// keepAgyCLISuperseded 被同进程新会话换掉的 agy 命令行会话，之后迟到的 Stop、工具调用等事件不把它拉回未结束；
// 只有它重新开始或提交提示词（切回这个会话）才恢复。只在同一进程里另有未结束的 agy 命令行会话时生效。
func (h *Hub) keepAgyCLISuperseded(ctx context.Context, prev *store.Session, next *store.Session, deviceID string, ev protocol.Event) {
	if prev == nil || prev.State != store.StateEnded || next.State == store.StateEnded || !isAgyCLI(*next) {
		return
	}
	if ev.Name == "SessionStart" || (ev.Name == "UserPromptSubmit" && ev.AgentID == "") {
		return
	}
	if next.Instance == "" {
		return
	}
	other, err := h.store.HasOtherLiveAgyCLI(ctx, deviceID, next.Instance, next.Key)
	if err != nil || !other {
		return
	}
	next.State, next.StateDetail, next.WaitKind = prev.State, prev.StateDetail, prev.WaitKind
	next.EndedAt, next.StateSince = prev.EndedAt, prev.StateSince
	next.Parked, next.ParkedUntil = prev.Parked, prev.ParkedUntil
	next.Subagents, next.Tasks = prev.Subagents, prev.Tasks
}

// endSupersededAgyCLI 会话接手进程后，把同一进程里其他未结束的 agy 命令行会话标为已结束，并推送、按身份发告知。
func (h *Hub) endSupersededAgyCLI(ctx context.Context, deviceID string, next store.Session, ev protocol.Event) {
	if !agyCLIClaims(next, ev) {
		return
	}
	olds, err := h.store.EndSupersededAgyCLI(ctx, deviceID, next.Instance, next.Key, ev.Time)
	if err != nil {
		h.log.Warn("收掉同进程旧的 agy 命令行会话失败", "session", next.Key, "err", err)
	}
	for i := range olds {
		old := olds[i]
		h.cancelKillTimer(old.Key)
		h.sessionChanged(old.Key)
		if cur, err := h.store.GetSession(ctx, old.Key); err == nil {
			h.onSessionEnded(ctx, &old, cur)
		}
	}
}
