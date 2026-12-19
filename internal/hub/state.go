package hub

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// applyEvent 按 hook-matrix.md 第 5 节的规则，用一条事件推导会话的新状态。
// prev 为 nil 表示首次见到该会话。返回的会话不含关联字段。
func applyEvent(prev *store.Session, deviceID, projectID string, ev protocol.Event) store.Session {
	var x store.Session
	if prev != nil {
		x = *prev
	} else {
		x = store.Session{
			Key:       protocol.SessionKey(ev.Tool, ev.SessionID),
			Tool:      ev.Tool,
			SessionID: ev.SessionID,
			StartedAt: ev.Time,
			State:     store.StateIdle,
		}
	}
	// 乱序到达的旧事件只用于补充字段，不回退状态与活跃时间。
	stale := prev != nil && ev.Time.Before(prev.LastActiveAt)

	x.DeviceID = deviceID
	if projectID != "" && (ev.AgentID == "" || x.ProjectID == "") {
		x.ProjectID = projectID
	}
	if ev.Cwd != "" && (ev.AgentID == "" || x.Cwd == "") {
		x.Cwd = ev.Cwd
	}
	if ev.Client != "" {
		x.Client = ev.Client
	}
	if ev.Terminal != "" && (ev.AgentID == "" || x.Terminal == "") {
		x.Terminal = ev.Terminal
	}
	if ev.Profile != "" {
		x.Profile, x.ProfileDir, x.Launcher = ev.Profile, ev.ProfileDir, ev.Launcher
	}
	if ev.Model != "" {
		x.Model = ev.Model
	}
	if ev.Git != nil && ev.Git.Available && (ev.AgentID == "" || x.Branch == "") {
		x.Branch = ev.Git.Branch
		x.Dirty = ev.Git.Dirty
		x.Worktree = ev.Git.Worktree
	}
	if ev.PermMode != "" {
		x.PermMode = ev.PermMode
	}
	if ev.Name == protocol.EventMidReply || ev.Name == protocol.EventLiveMessage {
		return x // 中途回答（R-678）与实时可见消息（R-909）只进时间线，不改状态、待命、唤醒与审批语义
	}
	if ev.Name == protocol.EventTasks {
		// 后台 shell 全集（daemon 扫进程表得到，R-162）：只换掉 shell 类，不改状态与活跃时间
		if x.State != store.StateEnded {
			x.Tasks = replaceShellTasks(x.Tasks, ev.Tasks)
		}
		return x
	}
	if stale || !fromLatestTerminal(&x, ev) {
		return x
	}
	x.LastActiveAt = ev.Time
	prevState := x.State
	if prev == nil {
		prevState = ""
	}

	switch ev.Name {
	case "SessionStart":
		x.EndedAt = nil
		x.DoneAt = nil // 恢复了对话，不再算已完成
		x.State, x.StateDetail = store.StateIdle, ""
	case "UserPromptSubmit":
		x.EndedAt = nil
		x.State, x.StateDetail = store.StateRunning, ""
		if ev.Source == protocol.SourceAuto {
			break // 后台任务通知等自动消息：继续运行，但不算你的一轮，也不覆盖你最后说的话
		}
		isBg := x.Turns == 0 && protocol.IsBackgroundPrompt(x.Tool, ev.Prompt)
		if isBg {
			x.Background = true // 第一条提示词是桌面应用自己的后台任务（R-179）
		}
		if !isBg && isRealUserInput(ev) {
			t := ev.Time
			x.LastUserInputAt = &t
		}
		x.Turns++
		x.TurnTools = 0
		if x.Tool == protocol.ToolCodex {
			x.Parked = false // Codex 在前台跑 ks wait：你在终端里发了消息，说明那次等待已被打断
		}
		if x.Tool == protocol.ToolDSH {
			// DSH 的待命在插件里，不占回合；你在 DSH 里发消息时它仍在挂着，
			// 但页面应显示“在跑”，等这一轮结束（Stop）再回到待命。
			x.Parked = false
		}
		// Claude Code 的 ks wait 在后台跑，你在终端里插话并不会让它退出：仍算挂着，
		// 这一轮结束（Stop）后照样待命；等待真正结束时会收到 KsWaitEnd（R-108）。
		x.DoneAt = nil // 你又给它发了消息，不再算已完成
		if ev.Prompt != "" {
			x.LastPrompt = ev.Prompt
			if x.FirstPrompt == "" && !isBg && isRealUserInput(ev) && !strings.HasPrefix(strings.TrimSpace(ev.Prompt), "<") {
				x.FirstPrompt = ev.Prompt
			}
		}
	case "PreToolUse", "PostToolUse", "PostToolUseFailure", "SubagentStart", "SubagentStop", "PreCompact", "PostCompact":
		if x.Tool == protocol.ToolDSH && ev.AgentID == "" && (ev.Name == "PreToolUse" || ev.Name == "PostToolUse" || ev.Name == "PostToolUseFailure") {
			// DSH 的等待跨回合常驻：插件在轮末挂上后不会因为下一轮开始就撤掉。
			// 主线程有工具在跑就说明它在干活，先把“待命”标记收起来；轮末的 Stop 会再记成待命。
			// 子代理的工具事件、压缩不算（子代理在后台跑，压缩可能发生在两轮之间）（R-251）。
			x.Parked = false
			x.ParkedUntil = nil
		}
		if ev.AgentID != "" && ev.Name == "PreToolUse" {
			x.Tasks = agentAction(x.Tasks, ev) // 子代理的工具调用记在它自己名下（R-162）
		}
		if ev.AgentID != "" && (ev.Name == "PreToolUse" || ev.Name == "PostToolUse" || ev.Name == "PostToolUseFailure") {
			// 子 Agent 的工具调用：hook 带的是主会话的 session_id，但干活的是后台任务（计入 Subagents），
			// 主会话可能早已结束这一轮、挂着 ks wait 待命，不能被改回运行中（R-115）。
			// 只有子 Agent 请求的授权被你处理后（同一工具的 PostToolUse）才解除“等你授权”；
			// 推测等待授权只看主线程（R-644 / D-11334），子代理的 PostToolUse 不得清除 approval_inferred。
			if (ev.Name == "PostToolUse" || ev.Name == "PostToolUseFailure") && x.State == store.StateWaitApproval && !x.ApprovalInferred {
				if x.Parked {
					x.State, x.StateDetail = store.StateParked, ""
				} else {
					x.State, x.StateDetail = store.StateRunning, ""
				}
			}
			break
		}
		if ev.Name == "PreToolUse" && asksUser(ev.ToolName) {
			x.TurnTools++
			x.State, x.StateDetail, x.WaitKind = store.StateWaitReply, toolLabel(ev.ToolName, ev.ToolBrief), store.WaitQuestion
			break
		}
		switch ev.Name {
		case "PreToolUse":
			x.TurnTools++
			x.LastTool = toolLabel(ev.ToolName, ev.ToolBrief)
			t := ev.Time
			x.LastToolAt = &t
		case "SubagentStart":
			x.Subagents++
			x.Tasks = agentStart(x.Tasks, ev)
		case "SubagentStop":
			if ev.AgentID == "*" {
				x.Subagents = 0
				x.Tasks = clearAgentTasks(x.Tasks)
			} else {
				x.Subagents = max(0, x.Subagents-1)
				x.Tasks = agentStop(x.Tasks, ev)
			}
		case "PreCompact":
			x.Compactions++
		}
		// 只有工具调用才说明 agent 在干活。子 Agent 启停、上下文压缩可能发生在回合结束之后
		// （例如 Claude Code 结束后生成回顾摘要），只更新计数，不改状态。
		if ev.Name != "PreToolUse" && ev.Name != "PostToolUse" && ev.Name != "PostToolUseFailure" {
			break
		}
		// 等待授权时，只有同一回合继续推进的 PostToolUse 才解除；推测等待确认时（R-644），主线程任何新工具事件均说明已恢复。
		if x.State == store.StateWaitApproval && ev.Name != "PostToolUse" && ev.Name != "PostToolUseFailure" && !x.ApprovalInferred {
			break
		}
		// D-28368 / R-905：Stop 之后迟到的 PostToolUse / PostToolUseFailure 只表示上一步工具收尾，
		// 绝不把已结束本轮的会话（普通待回复 / 空闲 / 待命 / 后台运行）重新改回运行中；
		// 保留运行中、等待授权与 AskUserQuestion（WaitKind == WaitQuestion）回答后继续运行的路径。
		if (ev.Name == "PostToolUse" || ev.Name == "PostToolUseFailure") &&
			x.State != store.StateRunning && x.State != store.StateWaitApproval &&
			!(x.State == store.StateWaitReply && x.WaitKind == store.WaitQuestion) {
			break
		}
		if x.State != store.StateEnded {
			x.State, x.StateDetail = store.StateRunning, ""
		}
	case "PermissionRequest":
		if asksUser(ev.ToolName) {
			// 向用户提问 / 请用户确认计划也走授权通道，但对用户来说是“等你回答”。
			x.State, x.StateDetail, x.WaitKind = store.StateWaitReply, toolLabel(ev.ToolName, ev.ToolBrief), store.WaitQuestion
			break
		}
		x.State = store.StateWaitApproval
		x.StateDetail = strings.TrimSpace(ev.ToolName + " " + ev.ToolBrief)
		x.ApprovalInferred = false
	case "Notification":
		switch ev.NotifType {
		case "permission_prompt":
			x.State = store.StateWaitApproval
			x.ApprovalInferred = false
		case "idle_prompt":
			if x.Parked {
				break // 待命时 Claude Code 照常发“空闲”提醒，不算等你回复
			}
			x.State, x.StateDetail, x.WaitKind = store.StateWaitReply, "", ""
		}
	case protocol.EventWait:
		// Agent 用 ks wait 挂起：待命，你在 Kitestring 上一回应它就继续。
		// Claude Code 在后台运行 ks wait，这一轮结束（Stop）才算待命；
		// Codex 仅在当前轮次运行中前台执行 ks wait 才有效（Stop 后脱离回合的 ks wait 无法唤醒模型，R-902）；
		// DSH 的等待由插件挂在回合之间：一轮正在跑时（目标模式下一轮已开始、12 小时超时续挂）
		// 只记下“挂着”，不改成待命；这一轮结束的 Stop 会记成待命（R-251）。
		if x.Tool == protocol.ToolCodex && prev != nil && prev.State != store.StateRunning && prev.State != store.StateParked {
			break
		}
		x.Parked = true
		x.ParkedUntil = ev.Until
		if x.State != store.StateEnded && (x.State != store.StateRunning || x.Tool == protocol.ToolCodex) {
			x.State, x.StateDetail = store.StateParked, ""
		}
	case protocol.EventWaitEnd:
		wasCodexParked := x.Tool == protocol.ToolCodex && prev != nil && prev.State == store.StateParked && prev.Parked
		x.Parked = false
		x.ParkedUntil = nil
		if x.Tool == protocol.ToolDSH {
			// DSH 的等待由插件自己续挂：超时、插件重载、Host 退出都会结束这次等待，但会话并没有在等你；
			// 只有送达才转运行中。Host 真退出时 daemon 按进程补发 SessionEnd（R-251）。
			if x.State == store.StateParked && ev.Reason == "delivered" {
				x.State = store.StateRunning
			}
			break
		}
		if x.Tool == protocol.ToolCodex {
			// Codex 已 Stop 后退出的 ks wait 不能唤醒模型，绝不切回 running（R-902）；
			// 仅保留运行中正常前台 ks wait 返回给当前回合的恢复。
			if wasCodexParked {
				if ev.Reason == "delivered" || (ev.Reason == "timeout" && roles.Resident(x.Role)) {
					x.State = store.StateRunning
				} else {
					x.State, x.WaitKind = store.StateWaitReply, ""
				}
			}
			break
		}
		if x.State == store.StateParked {
			if ev.Reason == "delivered" || (ev.Reason == "timeout" && roles.Resident(x.Role)) {
				x.State = store.StateRunning // 收到你的答复，马上继续；常驻的 PM / 开发超时后会接着等，不算等你（R-83）
			} else {
				x.State, x.WaitKind = store.StateWaitReply, ""
			}
		}
	case "Stop":
		if x.Tool == protocol.ToolDSH && ev.Source == protocol.SourceStandby {
			// DSH 插件开着待命：这一轮结束就是待命，紧接着会挂上 /wait；不记“等你回复”、不推送（R-251）。
			x.Parked = true
			x.State, x.StateDetail = store.StateParked, ""
			break
		}
		if x.Tool == protocol.ToolCodex {
			// Codex 的 ks wait 只能在前台阻塞当前回合；一旦收到 Stop 说明当前回合已结束，
			// 不允许保留 Parked 假装待命（否则残留 ks wait 退出会制造假唤醒，R-902）。
			x.Parked = false
			x.ParkedUntil = nil
		}
		if x.Parked {
			// 后台挂着的是 ks wait：不是“后台运行”也不是“等你回复”，而是待命。
			x.State, x.StateDetail = store.StateParked, ""
			break
		}
		if x.OfflineAt != nil || x.StoppedAt != nil {
			// 空等下线（R-272、R-436）或用户让它停下（R-291）后结束这一轮：不是在等你回复，记为空闲、不推送
			x.State, x.StateDetail, x.WaitKind = store.StateIdle, "", ""
			break
		}
		if ev.BgTasks > 0 {
			// 还有后台任务在跑：结束后 Claude Code 会自动继续，并不是在等你。
			x.State, x.StateDetail = store.StateBackground, bgDetail(ev.BgTasks, ev.BgBrief)
			break
		}
		x.State, x.StateDetail, x.WaitKind = store.StateWaitReply, "", ""
	case "Interrupt":
		if x.Tool == protocol.ToolDSH && ev.Source == protocol.SourceStandby {
			// 你在 DSH 里中断了这一轮：插件照样马上待命，不是在等你回复（R-251）。
			x.Parked = true
			x.State, x.StateDetail = store.StateParked, ""
			break
		}
		if x.Tool == protocol.ToolCodex {
			x.Parked = false
			x.ParkedUntil = nil
		}
		x.State, x.StateDetail, x.WaitKind = store.StateWaitReply, "", ""
	case "SessionEnd":
		if x.State == store.StateEnded && x.EndedAt != nil {
			break // 已经结束过（daemon 按进程补发的结束可能重复），不覆盖结束时间
		}
		t := ev.Time
		x.EndedAt = &t
		x.State, x.StateDetail = store.StateEnded, ""
		x.Subagents = 0
		x.Tasks = nil
	}
	// 等待类型（R-239）只由事件定：等授权就是 approval；提问工具在问时上面明确记成 question，结束一轮、被打断等回到 ""。
	switch x.State {
	case store.StateWaitApproval:
		x.WaitKind = store.WaitApproval
	case store.StateWaitReply:
		x.ApprovalInferred = false
	default:
		x.WaitKind = ""
		x.ApprovalInferred = false
	}
	if x.State != prevState || x.StateSince.IsZero() {
		x.StateSince = ev.Time
	}
	return x
}

// fromLatestTerminal 处理同一对话在多个终端打开的情况：以你最近发消息（或最近启动 / 恢复）的终端为准。
// 较早终端的事件不改状态；它结束时只清除“另一终端也开着”的标记，不结束会话。
func fromLatestTerminal(x *store.Session, ev protocol.Event) bool {
	switch {
	case ev.Instance == "" || x.Instance == "" || ev.Instance == x.Instance:
		if ev.Instance != "" {
			x.Instance = ev.Instance
		}
		return true
	case ev.Name == "SessionStart" || (ev.Name == "UserPromptSubmit" && ev.Source != protocol.SourceAuto && ev.Source != protocol.SourceRelay):
		x.PrevInstance, x.Instance = x.Instance, ev.Instance
		return true
	default:
		if ev.Name == "SessionEnd" && ev.Instance == x.PrevInstance {
			x.PrevInstance = ""
		}
		return false
	}
}

// isRealUserInput 判断一条事件是否为真实的用户亲手输入（R-438 / D-5932）：
// 严格排除 SourceAuto、resume、compact、SourceRelay、/compact、/resume 与 ks relay 自动拉起首轮接班 prompt。
func isRealUserInput(ev protocol.Event) bool {
	if ev.Name != "UserPromptSubmit" || ev.AgentID != "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(ev.Source)) {
	case protocol.SourceAuto, "resume", "compact", protocol.SourceRelay:
		return false
	}
	p := strings.TrimSpace(ev.Prompt)
	if protocol.IsRelaySpawnPrompt(p) || protocol.IsRelayWakePrompt(p) || protocol.IsCodexQueueWakePrompt(p) {
		return false
	}
	if strings.HasPrefix(p, "/compact") || strings.HasPrefix(p, "/resume") {
		return false
	}
	return true
}

// bgDetail 生成后台任务说明，例如 “2 · 等待 CI 构建”。
func bgDetail(n int, brief string) string {
	if n <= 1 {
		return brief
	}
	return fmt.Sprintf("%d · %s", n, brief)
}

// asksUser 判断工具是否是在向用户提问或请求确认，而不是请求执行权限。
func asksUser(tool string) bool {
	return tool == "AskUserQuestion" || tool == "ExitPlanMode" || tool == "request_user_input" || tool == "ask_question" || tool == "exit_plan_mode"
}

// toolLabel 生成“工具 · 简述”形式的动作描述。
func toolLabel(tool, brief string) string {
	name := tool
	if bare, ok := protocol.NormalizeMCPToolName(tool); ok {
		name = "kitestring__" + bare
	} else {
		name = strings.TrimPrefix(tool, "mcp__")
	}
	if brief == "" {
		return name
	}
	return name + " · " + brief
}

// 后台任务（R-162）：子代理按 agent_id 记，后台 shell 由 daemon 上报全集。

const maxTicks = 40

func replaceShellTasks(cur []store.BgTask, shells []protocol.Task) []store.BgTask {
	out := []store.BgTask{}
	for _, t := range cur {
		if t.Kind != "shell" {
			out = append(out, t)
		}
	}
	for _, t := range shells {
		out = append(out, store.BgTask{ID: t.ID, Kind: "shell", Label: t.Label, StartedAt: t.StartedAt, Ticks: []time.Time{}})
	}
	sortTasks(out)
	return out
}

func agentStart(cur []store.BgTask, ev protocol.Event) []store.BgTask {
	id := ev.AgentID
	if id == "" {
		id = ev.ID
	}
	for i := range cur {
		if cur[i].Kind == "agent" && cur[i].ID == id {
			if cur[i].Label == "" && ev.ToolBrief != "" {
				cur[i].Label = ev.ToolBrief
			}
			if cur[i].AgentType == "" && ev.AgentType != "" {
				cur[i].AgentType = ev.AgentType
			}
			return cur
		}
	}
	out := append(cur, store.BgTask{ID: id, Kind: "agent", Label: ev.ToolBrief, AgentType: ev.AgentType, StartedAt: ev.Time, Ticks: []time.Time{}})
	sortTasks(out)
	return out
}

func agentStop(cur []store.BgTask, ev protocol.Event) []store.BgTask {
	idx := -1
	for i, t := range cur {
		if t.Kind != "agent" {
			continue
		}
		if ev.AgentID != "" && t.ID == ev.AgentID {
			idx = i
			break
		}
		if ev.AgentID == "" && idx < 0 && (ev.AgentType == "" || t.AgentType == ev.AgentType) {
			idx = i // 旧版没有 agent_id：按类型去掉最早的一个
		}
	}
	if idx < 0 {
		return cur
	}
	return append(cur[:idx:idx], cur[idx+1:]...)
}

func clearAgentTasks(cur []store.BgTask) []store.BgTask {
	out := make([]store.BgTask, 0, len(cur))
	for _, t := range cur {
		if t.Kind != "agent" {
			out = append(out, t)
		}
	}
	return out
}

func agentAction(cur []store.BgTask, ev protocol.Event) []store.BgTask {
	i := -1
	for j, t := range cur {
		if t.Kind == "agent" && t.ID == ev.AgentID {
			i = j
			break
		}
	}
	if i < 0 {
		// 没收到 SubagentStart（例如 Hub 升级前就开始的子代理）：从第一次动作算起
		cur = append(cur, store.BgTask{ID: ev.AgentID, Kind: "agent", AgentType: ev.AgentType, StartedAt: ev.Time, Ticks: []time.Time{}})
		i = len(cur) - 1
	}
	t := &cur[i]
	t.LastAction = toolLabel(ev.ToolName, ev.ToolBrief)
	at := ev.Time
	t.LastActionAt = &at
	t.Ticks = append(t.Ticks, at)
	if len(t.Ticks) > maxTicks {
		t.Ticks = t.Ticks[len(t.Ticks)-maxTicks:]
	}
	sortTasks(cur)
	return cur
}

func sortTasks(ts []store.BgTask) {
	sort.SliceStable(ts, func(i, j int) bool { return ts[i].StartedAt.Before(ts[j].StartedAt) })
}
