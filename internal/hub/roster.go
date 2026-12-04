package hub

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 在线会话列表（R-249 P2）：ks team sessions / MCP team_sessions。
// 列本项目（或所有项目）的会话：身份、所用工具、待命 / 忙 / 在线 / 离线、手上的需求、能否立即送达及原因。
// 全部从会话记录推（原则第 11 条）：状态用 store.Session.Availability，能否唤醒用 wakeAbility。
// 这两个函数之后的点对点消息、广播的送达状态（P3）会直接复用：wakeAbility 的 now 为真即「已送达 / 马上唤醒」，
// 为假时 why 就是要写给发送方的「等对方下次醒来 / 无法送达」原因。

// rosterLimit：带上已结束的会话时最多列多少个（最近活跃的在前）。
const rosterLimit = 50

// availLabel（会话可用状态的中文名）在 copy.go
var availRank = map[string]int{store.AvailStandby: 0, store.AvailBusy: 1, store.AvailOnline: 2, store.AvailOffline: 3}

// wakeAbility 判断现在发给会话 x 的消息能否立即送达，why 是一句给发送方看的原因。
// 只看会话记录：状态、是否挂着 ks wait（Parked / ParkedUntil）、工具（tool）、是否已被接任（RetiredAt）。
//   - 已结束 / 失联：离线，不能唤醒；
//   - 已被接任：不再挂 ks wait、不再被唤醒；
//   - 正在跑（含等授权、在问用户、后台任务）：这一轮结束后收到；
//   - Claude / claude-x 挂着后台 ks wait、Codex 前台 ks wait 没过 ParkedUntil、DSH 插件待命：能立即送达；
//   - 一轮结束没挂 ks wait：等用户下次发消息；Codex 写明它不能后台唤醒。
func wakeAbility(x store.Session) (now bool, why string) { return wakeAbilityAt(x, time.Now()) }

// wakeAbilityAt 同 wakeAbility，时间由调用方给。
func wakeAbilityAt(x store.Session, at time.Time) (now bool, why string) {
	if x.StoppedAt != nil && x.OfflineAt == nil {
		if roles.Member(x.Role) {
			return false, "正在停下，消息先排队，接任的新会话会收到"
		}
		return false, "正在停下，消息先排队，待下次激活或接班时送达"
	}
	if x.OfflineAt != nil {
		if roles.Member(x.Role) {
			return false, "已下线，消息照常排队，接任的新会话会收到"
		}
		return false, "已下线，消息照常排队，待下次激活或接班时送达"
	}
	switch x.State {
	case store.StateEnded:
		return false, "会话已结束"
	case store.StateLost:
		return false, "会话失联（设备断开）"
	}
	if x.RetiredAt != nil {
		return false, "身份已由新会话接任，不再接收消息"
	}
	switch x.AvailabilityAt(at) {
	case store.AvailBusy:
		switch {
		case x.State == store.StateWaitApproval:
			return false, "等待授权，本轮结束后送达"
		case x.State == store.StateWaitReply:
			return false, "等待回答，本轮结束后送达"
		case x.Tool == protocol.ToolCodex:
			return false, "运行中，本轮结束后送达（Codex 需在本轮再次待命，否则等用户下次发消息）"
		}
		return false, "运行中，本轮结束后送达"
	case store.AvailStandby:
		switch x.Tool {
		case protocol.ToolCodex:
			if x.ParkedUntil != nil {
				return true, fmt.Sprintf("终端前台待命（至 %s）", x.ParkedUntil.Local().Format("15:04"))
			}
			return true, "终端前台待命"
		case protocol.ToolDSH:
			return true, "DSH 插件待命"
		}
		return true, "后台待命"
	}
	// 在线：一轮结束、没挂 ks wait
	switch x.Tool {
	case protocol.ToolCodex:
		if x.CodexWaitExpired(at) {
			return false, fmt.Sprintf("终端前台待命已到期（%s）；Codex 无法在后台接收，等用户下次发消息", x.ParkedUntil.Local().Format("15:04"))
		}
		return false, "Codex 无法在后台接收，等用户下次发消息"
	case protocol.ToolDSH:
		return false, "DSH 插件未待命，等用户下次发消息"
	}
	return false, "未待命，等用户下次发消息"
}

// RosterEntry 是在线会话列表里的一个会话。
type RosterEntry struct {
	Key               string                 `json:"key"`
	Name              string                 `json:"name" doc:"会话名（R-416）：自报的，没自报时是默认名「目录名-工具」；--to 可填它"`
	Note              string                 `json:"note" doc:"会话自报的一句说明（R-416）"`
	Title             string                 `json:"title" doc:"此刻在做什么：模型按最近一轮生成的标题，没有时用最近一条消息"`
	Role              string                 `json:"role" doc:"身份；空为无身份"`
	RoleName          string                 `json:"role_name" doc:"身份中文名；无身份写「无身份」"`
	Harness           string                 `json:"harness" doc:"所用工具：Claude Code / 启动命令名（如 claude-x）/ Codex 终端 / Codex App / DSH / Antigravity"`
	Tool              string                 `json:"tool"`
	Client            string                 `json:"client"`
	Model             string                 `json:"model" doc:"当前模型（如 gemini-4-neon-high、claude-opus-5-5、gpt-5.4）"`
	DeviceID          string                 `json:"device_id" doc:"设备 ID"`
	Device            string                 `json:"device" doc:"设备名"`
	DeviceHostname    string                 `json:"device_hostname" doc:"设备主机名"`
	Platform          string                 `json:"platform" doc:"设备系统与架构，如 darwin/arm64、windows/amd64"`
	DeviceVersion     string                 `json:"device_version" doc:"设备上的 ks 版本"`
	DeviceOnline      bool                   `json:"device_online" doc:"设备当前是否在线"`
	Project           string                 `json:"project"`
	ContextTokens     int                    `json:"context_tokens" doc:"最近一轮结束时的上下文 token 数"`
	ContextMax        int                    `json:"context_max" doc:"上下文窗口上限；未知时为 0"`
	Branch            string                 `json:"branch" doc:"当前 Git 分支"`
	Cwd               string                 `json:"cwd" doc:"工作目录"`
	ActiveSubagents   int                    `json:"active_subagents" doc:"运行中的子任务数"`
	WaitingMessages   int                    `json:"waiting_messages" doc:"待送达的团队消息数（不含只告知）"`
	KeepOnlineUntil   *time.Time             `json:"keep_online_until,omitempty" doc:"锁定在线截止时间（未到期时非空，R-421）"`
	RelayExemptUntil  *time.Time             `json:"relay_exempt_until,omitempty" doc:"长任务换班豁免截止时间（未到期时非空，R-437）"`
	RelayExemptReason string                 `json:"relay_exempt_reason,omitempty" doc:"长任务换班豁免理由（R-437）"`
	Status            string                 `json:"status" enum:"standby,busy,online,offline" doc:"standby 待命；busy 运行中；online 空闲（没挂 ks wait）；offline 已结束（含失联）"`
	StatusLabel       string                 `json:"status_label"`
	WakeNow           bool                   `json:"wake_now" doc:"现在发消息能否立即送达"`
	WakeWhy           string                 `json:"wake_why" doc:"能 / 不能立即送达的原因"`
	Open              []store.RequirementRef `json:"open" doc:"手上的需求：待开始、进行中、受阻"`
	Me                bool                   `json:"me,omitempty" doc:"就是调用者自己"`
	LastActiveAt      string                 `json:"last_active_at"`
}

type rosterOut struct {
	Body struct {
		ProjectID   string        `json:"project_id,omitempty"`
		ProjectName string        `json:"project_name,omitempty"`
		AllProjects bool          `json:"all_projects"`
		Sessions    []RosterEntry `json:"sessions" doc:"待命 → 运行中 → 空闲 → 已结束，同状态最近活跃的在前"`
		Omitted     int           `json:"omitted" doc:"带上已结束的会话时，超出上限没列出的更早的会话数"`
		Text        string        `json:"text" doc:"给 Agent 读的列表（ks team sessions 与 team_sessions 输出同一段）"`
	}
}

// deviceOnline 判断设备当前是否在线：内存里有活跃连接，或数据库 devices.online 为真（R-430）。
func (h *Hub) deviceOnline(x store.Session) bool {
	if h != nil && x.DeviceID != "" {
		h.mu.Lock()
		_, connected := h.conns[x.DeviceID]
		h.mu.Unlock()
		if connected {
			return true
		}
	}
	return x.DeviceOnline
}

// activeSubagentCount 统计会话当前活跃子任务数：优先按 LiveTasks 中未超时的 agent 任务数，兜底 Subagents 计数。
func activeSubagentCount(x store.Session, at time.Time) int {
	if x.State == store.StateEnded || x.State == store.StateLost {
		return 0
	}
	n := 0
	for _, t := range store.LiveTasks(x.Tasks, at) {
		if t.Kind == "agent" {
			n++
		}
	}
	if n > 0 {
		return n
	}
	if x.Subagents > 0 {
		return x.Subagents
	}
	return 0
}

// formatCompactTokens 把 token 数缩成紧凑写法（如 118k、1M、1.5M）。
func formatCompactTokens(n int) string {
	if n <= 0 {
		return ""
	}
	if n >= 1_000_000 {
		if n%1_000_000 == 0 {
			return fmt.Sprintf("%dM", n/1_000_000)
		}
		s := strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1_000_000), ".0")
		return s + "M"
	}
	if n >= 1_000 {
		k := (n + 500) / 1000
		if k >= 1000 {
			return "1M"
		}
		return fmt.Sprintf("%dk", k)
	}
	return fmt.Sprintf("%d", n)
}

// formatContextUsage 把上下文占用写成「118k/1M」或「118k」；未记录时返回空串。
func formatContextUsage(used, max int) string {
	if used <= 0 {
		return ""
	}
	u := formatCompactTokens(used)
	if max > 0 {
		return u + "/" + formatCompactTokens(max)
	}
	return u
}

// formatDeviceTag 拼默认文本里的设备与平台信息（R-430）：如「nexus-win (windows/amd64)」，离线时注明「设备离线」，空值省略。
func formatDeviceTag(device, platform string, online bool) string {
	dev, plat := strings.TrimSpace(device), strings.TrimSpace(platform)
	var meta []string
	if plat != "" {
		meta = append(meta, plat)
	}
	if !online && (dev != "" || plat != "") {
		meta = append(meta, "设备离线")
	}
	switch {
	case dev != "" && len(meta) > 0:
		return dev + " (" + strings.Join(meta, " · ") + ")"
	case dev != "":
		return dev
	case len(meta) > 0:
		return "(" + strings.Join(meta, " · ") + ")"
	default:
		return ""
	}
}

// formatDispatchMeta 组装给 Agent 读的核心分发信息片段（空值省略，不含 device_id / hostname / cwd / ks 版本，R-430）。
func formatDispatchMeta(e RosterEntry) []string {
	var parts []string
	if e.Harness != "" {
		parts = append(parts, e.Harness)
	}
	if e.Model != "" {
		parts = append(parts, e.Model)
	}
	if dev := formatDeviceTag(e.Device, e.Platform, e.DeviceOnline); dev != "" {
		parts = append(parts, dev)
	}
	if ctxStr := formatContextUsage(e.ContextTokens, e.ContextMax); ctxStr != "" {
		parts = append(parts, ctxStr)
	}
	if e.Branch != "" {
		parts = append(parts, "分支 "+e.Branch)
	}
	if e.KeepOnlineUntil != nil {
		parts = append(parts, "锁定至 "+e.KeepOnlineUntil.Local().Format("15:04"))
	}
	if e.RelayExemptUntil != nil {
		parts = append(parts, "长任务豁免至 "+e.RelayExemptUntil.Local().Format("15:04"))
	}
	if e.ActiveSubagents > 0 {
		parts = append(parts, fmt.Sprintf("子任务 %d", e.ActiveSubagents))
	}
	if e.WaitingMessages > 0 {
		parts = append(parts, fmt.Sprintf("待送达 %d", e.WaitingMessages))
	}
	return parts
}

// formatRosterStatus 把状态与能否立即送达写成紧凑短语：如「待命（可立即送达）」「运行中（本轮结束后送达）」。
func formatRosterStatus(e RosterEntry) string {
	if e.WakeNow {
		if e.WakeWhy == "" || e.WakeWhy == "后台待命" {
			return e.StatusLabel + "（可立即送达）"
		}
		return e.StatusLabel + "（可立即送达：" + e.WakeWhy + "）"
	}
	why := e.WakeWhy
	if strings.HasPrefix(why, e.StatusLabel+"，") {
		why = strings.TrimPrefix(why, e.StatusLabel+"，")
	}
	if why == "" {
		return e.StatusLabel
	}
	return e.StatusLabel + "（" + why + "）"
}

func (h *Hub) toRosterEntry(x store.Session, me string, at time.Time, waiting int) RosterEntry {
	var keepUntil *time.Time
	if x.KeepOnlineActive(at) {
		t := x.KeepOnlineUntil.UTC()
		keepUntil = &t
	}
	var exemptUntil *time.Time
	var exemptReason string
	if x.RelayExemptActive(at) {
		t := x.RelayExemptUntil.UTC()
		exemptUntil = &t
		exemptReason = x.RelayExemptReason
	}
	if sessionOffline(x) {
		waiting = 0
	}
	e := RosterEntry{
		Key:               x.Key,
		Name:              x.Name,
		Note:              x.Note,
		Title:             x.Title,
		Role:              x.Role,
		RoleName:          roles.Name(x.Role),
		Harness:           x.Harness(),
		Tool:              x.Tool,
		Client:            x.Client,
		Model:             x.Model,
		DeviceID:          x.DeviceID,
		Device:            x.DeviceName,
		DeviceHostname:    x.DeviceHostname,
		Platform:          x.DevicePlatform,
		DeviceVersion:     x.DeviceVersion,
		DeviceOnline:      h.deviceOnline(x),
		Project:           x.ProjectName,
		ContextTokens:     x.ContextTokens,
		ContextMax:        x.ContextMax,
		Branch:            x.Branch,
		Cwd:               x.Cwd,
		ActiveSubagents:   activeSubagentCount(x, at),
		WaitingMessages:   waiting,
		KeepOnlineUntil:   keepUntil,
		RelayExemptUntil:  exemptUntil,
		RelayExemptReason: exemptReason,
		Status:            x.AvailabilityAt(at),
		Open:              []store.RequirementRef{},
		Me:                x.Key == me,
		LastActiveAt:      x.LastActiveAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	if e.RoleName == "" {
		e.RoleName = "无身份"
	}
	if e.Title == "" {
		e.Title = x.LastPrompt
	}
	e.StatusLabel = availLabel[e.Status]
	e.WakeNow, e.WakeWhy = wakeAbilityAt(x, at)
	for _, r := range x.Requirements {
		if r.Status == store.ReqReady || r.Status == store.ReqInProgress || r.Status == store.ReqBlocked {
			e.Open = append(e.Open, r)
		}
	}
	return e
}

// roster 列会话。sessionKey 为调用者：不跨项目时用它定项目；跨项目时可以为空。
// role 为身份（认中文名和别称），none / 无身份 只列没身份的；withEnded 为真时也列已结束或已交班退场的。
func (h *Hub) roster(ctx context.Context, sessionKey, role string, allProjects, withEnded bool) (*rosterOut, error) {
	out := &rosterOut{}
	out.Body.AllProjects = allProjects
	projectID := ""
	if sessionKey != "" {
		me, err := h.store.GetSession(ctx, sessionKey)
		if err != nil && !allProjects {
			return nil, apiErr(err)
		}
		if err == nil {
			out.Body.ProjectID, out.Body.ProjectName = me.ProjectID, me.ProjectName
		}
	}
	if !allProjects {
		if sessionKey == "" {
			return nil, huma.Error400BadRequest("认不出当前会话；要看所有项目的会话加 all_projects")
		}
		if out.Body.ProjectID == "" {
			return nil, huma.Error400BadRequest("当前会话不属于任何项目；要看所有项目的会话加 all_projects")
		}
		projectID = out.Body.ProjectID
	}
	filter, none := "", false
	if r := strings.TrimSpace(role); r != "" {
		v, ok := roles.Resolve(r)
		if !ok {
			return nil, huma.Error400BadRequest("不认识的身份：" + r + "（可填 aide / advisor / reviewer / pm / dev，也认中文名和别称；none 只看无身份的会话）")
		}
		filter, none = v, v == ""
	}
	limit := 0
	if withEnded {
		limit = rosterLimit
	}
	list, total, err := h.store.SessionRoster(ctx, projectID, withEnded, limit)
	if err != nil {
		return nil, err
	}
	out.Body.Omitted = total - len(list)
	at := time.Now()
	filtered := make([]store.Session, 0, len(list))
	keys := make([]string, 0, len(list))
	for _, x := range list {
		if !withEnded && x.RetiredAt != nil {
			continue
		}
		if (none && x.Role != "") || (filter != "" && x.Role != filter) {
			continue
		}
		filtered = append(filtered, x)
		keys = append(keys, x.Key)
	}
	waiting, _ := h.store.WaitingTellCounts(ctx, keys)
	out.Body.Sessions = make([]RosterEntry, 0, len(filtered))
	for _, x := range filtered {
		out.Body.Sessions = append(out.Body.Sessions, h.toRosterEntry(x, sessionKey, at, waiting[x.Key]))
	}
	sort.SliceStable(out.Body.Sessions, func(i, j int) bool {
		return availRank[out.Body.Sessions[i].Status] < availRank[out.Body.Sessions[j].Status]
	})
	out.Body.Text = rosterText(out, role, withEnded)
	return out, nil
}

// rosterText 把列表写成给 Agent 读的几行字（R-57、R-430：每人一行、空值省略，只含核心分发信息）。
func rosterText(out *rosterOut, role string, withEnded bool) string {
	b := out.Body
	var sb strings.Builder
	scope := "所有项目"
	if !b.AllProjects {
		scope = "项目「" + b.ProjectName + "」"
	}
	kind := "没结束的会话"
	if withEnded {
		kind = "会话，含已结束的"
	}
	if role != "" {
		kind = "身份为「" + role + "」的" + kind
	}
	if len(b.Sessions) == 0 {
		fmt.Fprintf(&sb, "%s没有%s。", scope, kind)
		return sb.String()
	}
	counts := map[string]int{}
	for _, e := range b.Sessions {
		counts[e.Status]++
	}
	var parts []string
	for _, st := range []string{store.AvailStandby, store.AvailBusy, store.AvailOnline, store.AvailOffline} {
		if counts[st] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", availLabel[st], counts[st]))
		}
	}
	fmt.Fprintf(&sb, "%s：%d 个%s（%s）\n", scope, len(b.Sessions), kind, strings.Join(parts, " · "))
	for _, e := range b.Sessions {
		// 名字、身份、说明在前（R-416）：「名字」（身份 · 说明）会话键；核心分发信息居中，此刻与需求在后
		name := e.Name
		if name == "" {
			name = summary.Truncate(strings.Join(strings.Fields(e.Title), " "), 30)
		}
		if name != "" {
			sb.WriteString("- 「" + name + "」（" + e.RoleName)
		} else {
			sb.WriteString("- （" + e.RoleName)
		}
		if e.Note != "" {
			sb.WriteString(" · " + e.Note)
		}
		sb.WriteString("）" + e.Key)
		if e.Me {
			sb.WriteString("（你）")
		}
		for _, p := range formatDispatchMeta(e) {
			sb.WriteString(" · " + p)
		}
		if b.AllProjects && e.Project != "" {
			sb.WriteString(" · 项目 " + e.Project)
		}
		sb.WriteString(" · " + formatRosterStatus(e))
		if e.Name != "" {
			if t := summary.Truncate(strings.Join(strings.Fields(e.Title), " "), 30); t != "" {
				sb.WriteString(" · 此刻：" + t)
			}
		}
		if len(e.Open) > 0 {
			var rs []string
			for _, r := range e.Open {
				rs = append(rs, r.Code+"「"+summary.Truncate(r.Title, 20)+"」")
			}
			sb.WriteString(" · 手上：" + strings.Join(rs, "、"))
		}
		sb.WriteString("\n")
	}
	if b.Omitted > 0 {
		fmt.Fprintf(&sb, "另有 %d 个更早的会话没列出（最多列 %d 个）。\n", b.Omitted, rosterLimit)
	}
	return strings.TrimRight(sb.String(), "\n")
}

type rosterIn struct {
	SessionKey  string `query:"session_key" doc:"调用者会话键；不跨项目时用它定项目"`
	Role        string `query:"role" doc:"只看某个身份（aide / advisor / reviewer / pm / dev，也认中文名和别称）；none 只看无身份的会话"`
	AllProjects bool   `query:"all_projects" doc:"列所有项目的会话"`
	All         bool   `query:"all" doc:"也列已结束与已交班退场的会话（最近活跃的 50 个）"`
}

func (h *Hub) registerAgentRoster(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-team-sessions", Method: http.MethodGet, Path: "/api/agent/team/sessions", Tags: []string{"agent"},
		Summary:     "在线会话列表（R-249）：本项目会话的身份、工具、状态、手上的需求、能否立即送达",
		Description: "状态与能否立即送达只从会话记录推：Claude / claude-x / Antigravity 挂着后台 ks wait、Codex 前台 ks wait 未到期、DSH 插件待命能立即送达；运行中的会话本轮结束后送达；Codex 没挂 wait 无法在后台送达，等用户下次发消息；已结束或失联为离线。"},
		func(ctx context.Context, in *rosterIn) (*rosterOut, error) {
			return h.roster(ctx, in.SessionKey, in.Role, in.AllProjects, in.All)
		})
}
