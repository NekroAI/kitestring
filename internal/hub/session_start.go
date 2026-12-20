package hub

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

const (
	defaultStartOnlineWait = 60 * time.Second
	maxStartOnlineWait     = 180 * time.Second
	startRPCWait           = 65 * time.Second
	probeRPCWait           = 35 * time.Second
	concurrencyApproveMins = 30
	agyQuotaMinFraction    = 0.10
	maxReclaimableList     = 5
)

// ReclaimableSession 是触碰单设备并发上限时附带的可回收托管会话条目（R-687）。
type ReclaimableSession struct {
	SessionKey    string `json:"session_key"`
	Name          string `json:"name"`
	ProjectID     string `json:"project_id,omitempty"`
	ProjectName   string `json:"project_name,omitempty"`
	Role          string `json:"role,omitempty"`
	Reason        string `json:"reason"`
	ContextTokens int    `json:"context_tokens,omitempty"`
	StopCmd       string `json:"stop_cmd,omitempty"`
}

// startSessionIn 是 Hub 内部统一开新会话参数（网页、CLI、主调度直开与审批通过均复用）。
type startSessionIn struct {
	ProjectID         string
	Role              string
	Tool              string
	Device            string // 设备 ID 或名称；为空时按 D-11072 #2 只选主调度所在设备
	Cwd               string
	Worktree          bool
	Model             string
	Mode              string
	Task              string
	HandoffCode       string
	Wait              bool
	TimeoutSec        int
	ByUser            bool   // 网页所有者或本机终端用户发起（非 AI 会话）
	CallerSessionKey  string // AI 会话发起时的会话键
	BypassConcurrency bool   // 仅超限审批通过或推荐审批通过后为 true
	ExpectLaunch      string // 审批通过 / 重试时：发起时的运行方式；与当前设置不同则要求重新发起
}

// rexPendingTTL：Rex 终端开出后等真实会话回报、占并发位的最长时间（与 daemon 的等待一致，略长）。
const rexPendingTTL = 11 * time.Minute

// wireLaunch 是下发给 daemon 的运行方式：agy 不传（daemon 自己选 ACP 或兼容方式），其余按设置。
func wireLaunch(tool, launch string) string {
	if tool == protocol.ToolAgy {
		return ""
	}
	return launch
}

func startDedupeKey(in startSessionIn, deviceID, tool, role string) string {
	return strings.Join([]string{in.CallerSessionKey, fmt.Sprint(in.ByUser), deviceID, in.ProjectID, tool, role, strings.TrimSpace(in.Task), strings.TrimSpace(in.HandoffCode), strings.TrimSpace(in.Cwd)}, "\x00")
}

// StartSessionResp 是开新会话接口的统一返回体。
type StartSessionResp struct {
	Status          string               `json:"status" enum:"started,pending_approval" doc:"started 已发起/已上线；pending_approval 超出设备并发上限已转限时审批"`
	SessionKey      string               `json:"session_key,omitempty" doc:"新会话键（tool:session_id）"`
	Tool            string               `json:"tool,omitempty"`
	DeviceID        string               `json:"device_id,omitempty"`
	DeviceName      string               `json:"device_name,omitempty"`
	ActualCwd       string               `json:"actual_cwd,omitempty"`
	WorktreeCreated bool                 `json:"worktree_created,omitempty"`
	Online          bool                 `json:"online,omitempty" doc:"当 wait=true 且会话在超时前已上线时为 true"`
	DecisionCode    string               `json:"decision_code,omitempty" doc:"超出并发上限时生成的限时审批编号 D-x"`
	Message         string               `json:"message,omitempty"`
	ModeNotice      string               `json:"mode_notice,omitempty" doc:"只读身份（评审、顾问）传了计划模式以外的模式时的提示：仍按计划模式开启（R-709 / D-14212）"`
	Reclaimable     []ReclaimableSession `json:"reclaimable,omitempty" doc:"触碰单设备同时运行上限时附带的可回收托管会话清单（最多 5 条，R-687）"`
	Stage           string               `json:"stage,omitempty" enum:",accepted,terminal_created,online,needs_user,failed" doc:"进展：online 真实会话已回报；terminal_created Rex 终端已开出、会话还没回报；needs_user 终端在等人处理"`
	Launch          string               `json:"launch,omitempty" enum:",rex,exec,acp" doc:"实际运行方式"`
	Terminal        string               `json:"terminal,omitempty" doc:"Rex 里的会话 / 标签页名"`
}

func (h *Hub) startDone(res protocol.StartSessionResult) {
	h.mu.Lock()
	ch := h.starts[res.ReqID]
	delete(h.starts, res.ReqID)
	h.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

func (h *Hub) dirProbeDone(res protocol.ProbeDirsResult) {
	h.mu.Lock()
	ch := h.dirProbes[res.ReqID]
	delete(h.dirProbes, res.ReqID)
	h.mu.Unlock()
	if ch != nil {
		select {
		case ch <- res:
		default:
		}
	}
}

func (h *Hub) notifyToolProbes(deviceID string, tools []protocol.DeviceToolInfo) {
	h.mu.Lock()
	list := h.toolProbes[deviceID]
	delete(h.toolProbes, deviceID)
	h.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- tools:
		default:
		}
	}
}

// notifySessionOnline 在新会话上报事件或认领身份后唤醒等待其上线的调用方（R-627 --wait）。
func (h *Hub) notifySessionOnline(ctx context.Context, key string) {
	if key == "" {
		return
	}
	h.mu.Lock()
	list := h.onlineWaiters[key]
	h.mu.Unlock()
	if len(list) == 0 {
		return
	}
	sess, err := h.store.GetSession(ctx, key)
	if err != nil {
		return
	}
	h.mu.Lock()
	list = h.onlineWaiters[key]
	for _, ch := range list {
		select {
		case ch <- sess:
		default:
		}
	}
	h.mu.Unlock()
}

func (h *Hub) addOnlineWaiter(key string) chan store.Session {
	ch := make(chan store.Session, 4)
	h.mu.Lock()
	h.onlineWaiters[key] = append(h.onlineWaiters[key], ch)
	h.mu.Unlock()
	return ch
}

func (h *Hub) removeOnlineWaiter(key string, target chan store.Session) {
	h.mu.Lock()
	list := h.onlineWaiters[key]
	for i, ch := range list {
		if ch == target {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(h.onlineWaiters, key)
	} else {
		h.onlineWaiters[key] = list
	}
	h.mu.Unlock()
}

// fillDeviceAutoCounts 给设备列表填上当前活跃的由纸鸢开启的会话数（含正在拉起中的）。
func (h *Hub) fillDeviceAutoCounts(ctx context.Context, devs []store.Device) {
	h.launchMu.Lock()
	counts, err := h.store.DeviceActiveAutoCounts(ctx)
	if err != nil {
		counts = map[string]int{}
	}
	h.mu.Lock()
	for i := range devs {
		devs[i].ActiveAutoSessions = counts[devs[i].ID] + h.inflightStarts[devs[i].ID] + h.pendingLaunchCountLocked(devs[i].ID)
	}
	h.mu.Unlock()
	h.launchMu.Unlock()
	h.fillHarness(devs)
}

// probeDeviceToolsWait 让设备立即重新检测已装工具，等到上报（或超时）后返回。
func (h *Hub) probeDeviceToolsWait(ctx context.Context, deviceID string, c *deviceConn) error {
	ch := make(chan []protocol.DeviceToolInfo, 1)
	h.mu.Lock()
	h.toolProbes[deviceID] = append(h.toolProbes[deviceID], ch)
	var rex chan struct{}
	if c.supportsRexLaunch() {
		rex = make(chan struct{}, 1)
		h.rexWaiters[deviceID] = append(h.rexWaiters[deviceID], rex)
	}
	h.mu.Unlock()
	c.send(protocol.Envelope{
		Type:       protocol.MsgProbeTools,
		ProbeTools: &protocol.ProbeToolsReq{ReqID: protocol.NewID()},
	})
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.toolProbes[deviceID] = slices.DeleteFunc(h.toolProbes[deviceID], func(v chan []protocol.DeviceToolInfo) bool { return v == ch })
		if rex != nil {
			h.rexWaiters[deviceID] = slices.DeleteFunc(h.rexWaiters[deviceID], func(v chan struct{}) bool { return v == rex })
		}
	}()
	timer := time.NewTimer(probeRPCWait)
	defer timer.Stop()
	select {
	case <-ch:
		if rex != nil {
			select {
			case <-rex:
			case <-timer.C:
				return huma.Error504GatewayTimeout("等待设备检测 Rex 超时")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	case <-timer.C:
		return huma.Error504GatewayTimeout("等待设备检测工具超时")
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// toolVersionUnread：设备上报工具已安装、但没读到版本号（检测时 --version 失败或超时）。
func toolVersionUnread(dev store.Device, tool string) bool {
	for _, t := range dev.Tools {
		if t.Tool == tool {
			return t.Installed && strings.TrimSpace(t.Version) == ""
		}
	}
	return false
}

// reprobeIfVersionUnread 在设备上报的工具版本为空时先让设备重新检测一次再判断（R-731）：
// 一次偶发的检测失败不该直接让开启会话报「版本过低」。重新检测失败时沿用原设备信息。
func (h *Hub) reprobeIfVersionUnread(ctx context.Context, dev store.Device, tool string) store.Device {
	if !toolVersionUnread(dev, tool) || !dev.Online {
		return dev
	}
	h.mu.Lock()
	c := h.conns[dev.ID]
	h.mu.Unlock()
	if c == nil || (!c.supportsAutoSession() && !dev.SupportsAutoSession) {
		return dev
	}
	if err := h.probeDeviceToolsWait(ctx, dev.ID, c); err != nil {
		return dev
	}
	if updated, err := h.store.GetDevice(ctx, dev.ID); err == nil {
		return updated
	}
	return dev
}

// toolVersionNotice 写出版本不满足时的原因：读不到版本、或当前版本低于所需版本，都带上所需版本（R-731）。
func toolVersionNotice(devName, tool, version string) string {
	need := ""
	if min := protocol.ToolMinVersion(tool); min != "" {
		need = "需要 " + min + " 或更高"
	}
	if strings.TrimSpace(version) == "" {
		msg := fmt.Sprintf("读不到设备「%s」上的 %s 版本", devName, toolDisplayName(tool))
		if need != "" {
			msg += "（" + need + "）"
		}
		return msg + "，可在「设置 → 设备」重新检测"
	}
	if need != "" {
		return fmt.Sprintf("设备「%s」上的 %s 版本过低（当前 %s，%s）", devName, toolDisplayName(tool), version, need)
	}
	return fmt.Sprintf("设备「%s」上的 %s 版本过低（当前 %s）", devName, toolDisplayName(tool), version)
}

// checkDeviceToolReady 检查指定设备对指定工具是否可自动开启，不可用时返回面向用户与代理的清晰原因（判断见 evalHarness）。
func (h *Hub) checkDeviceToolReady(dev store.Device, tool string, requireQuota bool, model string) (bool, string) {
	f := h.factsFor(dev)
	f.requireQuota, f.model = requireQuota, model
	st := evalHarness(dev, strings.ToLower(strings.TrimSpace(tool)), f)
	return st.Ready, st.Reason
}

// agyModelKey 把模型 ID 或显示名归一成只含小写字母数字的串，
// 使 gemini-4-neon-high 与 Gemini 4 Neon (High) 可比。
func agyModelKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// agyGroupForModel 返回模型所在的额度组下标；对不上组返回 -1。
// 组的模型列表来自 agy usage 的组说明（显示名，如「Gemini 4 Neon」，不带档位），
// 模型 ID 或显示名归一后以它开头即视为属于该组。组里没有模型列表（旧版后台服务上报）时
// 退回按系列关键字（gemini / claude / gpt）匹配组名。
func agyGroupForModel(q *protocol.AgyQuota, model string) int {
	k := agyModelKey(model)
	if k == "" {
		return -1
	}
	for i, g := range q.Groups {
		for _, m := range g.Models {
			if mk := agyModelKey(m); mk != "" && strings.HasPrefix(k, mk) {
				return i
			}
		}
	}
	for i, g := range q.Groups {
		if len(g.Models) > 0 {
			continue
		}
		name := strings.ToLower(g.Name)
		for _, fam := range []string{"gemini", "claude", "gpt"} {
			if strings.Contains(k, fam) && strings.Contains(name, fam) {
				return i
			}
		}
	}
	return -1
}

func agyGroup5hLow(g protocol.AgyQuotaGroup) bool {
	for _, b := range g.Buckets {
		if b.Window == "5h" && b.Remaining < agyQuotaMinFraction {
			return true
		}
	}
	return false
}

// agy5hLow 判断所选模型（没指定则默认模型）所在额度组的 5 小时剩余是否不足；对不上组时保守地任一组不足就算不足。
// 返回不足的组名。
func agy5hLow(q *protocol.AgyQuota, model string) (bool, string) {
	if q == nil {
		return false, ""
	}
	if strings.TrimSpace(model) == "" {
		// 没指定模型：按设备上 agy 设置的默认模型判断；读不到默认模型就从严。
		model = q.DefaultModel
	}
	if i := agyGroupForModel(q, model); i >= 0 {
		if agyGroup5hLow(q.Groups[i]) {
			return true, q.Groups[i].Name
		}
		return false, ""
	}
	for _, g := range q.Groups {
		if agyGroup5hLow(g) {
			return true, g.Name
		}
	}
	return false, ""
}

func toolDisplayName(tool string) string {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case protocol.ToolAgy:
		return "Antigravity"
	case protocol.ToolCodex:
		return "Codex"
	case protocol.ToolClaude:
		return "Claude Code"
	default:
		return tool
	}
}

// resolveTargetDevice 按 D-11072 #2 解析目标设备：
// 1. 显式指定 device（ID 或名称）时按该设备查找；
// 2. 未指定时严格只选本项目主调度所在设备，找不到或不可用直接报错说明原因，绝不隐式漂移到其他设备。
func (h *Hub) resolveTargetDevice(ctx context.Context, projectID, projectName, deviceRef string) (store.Device, error) {
	ref := strings.TrimSpace(deviceRef)
	if ref != "" {
		if d, err := h.store.GetDevice(ctx, ref); err == nil {
			return d, nil
		}
		if d, err := h.store.GetDeviceByName(ctx, ref); err == nil {
			return d, nil
		}
		return store.Device{}, fmt.Errorf("找不到设备「%s」", ref)
	}
	if projectID == "" {
		return store.Device{}, errors.New("未指定设备且未指定项目，请明确指定目标设备")
	}
	list, err := h.store.RoleSessions(ctx, projectID)
	if err != nil {
		return store.Device{}, err
	}
	var pmSess *store.Session
	for i := range list {
		if list[i].Role == roles.PM && list[i].Presence() != "offline" {
			pmSess = &list[i]
			break
		}
	}
	if pmSess == nil {
		// 退回查最近一个主调度会话（即使离线，也让报错更清楚）
		for i := range list {
			if list[i].Role == roles.PM {
				pmSess = &list[i]
				break
			}
		}
	}
	if pmSess == nil || pmSess.DeviceID == "" {
		if projectName != "" {
			return store.Device{}, fmt.Errorf("项目「%s」当前没有主调度会话，无法自动选定设备，请明确指定设备", projectName)
		}
		return store.Device{}, errors.New("当前项目没有主调度会话，无法自动选定设备，请明确指定设备")
	}
	dev, err := h.store.GetDevice(ctx, pmSess.DeviceID)
	if err != nil {
		return store.Device{}, fmt.Errorf("主调度所在设备不可用，请明确指定设备")
	}
	return dev, nil
}

// buildAutoStartPrompt 组装自动开启新会话的首轮提示词（身份接任 / 交接认领 / 初始任务）。
func buildAutoStartPrompt(tool, role, projectName, handoffCode, task string, readOnly, codexFullAccess bool) string {
	var parts []string
	if hc := strings.TrimSpace(handoffCode); hc != "" {
		parts = append(parts, fmt.Sprintf("请立即运行 `ks takeover --handoff %s` 接棒并读取完整交接上下文。", hc))
	} else if role != "" {
		if projectName != "" {
			parts = append(parts, fmt.Sprintf("连接到纸鸢，担任项目「%s」的%s（请立即运行 `ks role %s` 完成身份声明）。", projectName, roles.Display(role), role))
		} else {
			parts = append(parts, roles.TakeoverPrompt(role))
		}
	}
	if readOnly {
		// ks 命令在只读会话里照常放行（R-709 / D-14212），写明免得模型以为连 ks role 都不能跑；
		// R-715 / D-14372 再放行一组只读命令，可用管道相连；读代码优先用当前工具自带的阅读能力，少走执行命令。
		// 带拼接、重定向的会被拒，所以写明不要这样连
		parts = append(parts, "当前为只读模式，仅阅读代码与审查，不要修改仓库文件。读代码优先用 "+tool+" 自带的读文件和搜索工具。"+
			"ks 命令（如 ks role、ks req）可以照常运行；也可以运行 grep、rg、cat、head、tail、ls、wc、find 和 git log、show、diff、status、blame 这些只读命令，"+
			"命令之间只能用 | 相连，不要用 ;、&&、重定向、$( ) 等和别的命令连在一起，find 不要带 -exec、-delete；搜索内容里有 | 时用双引号括起来。")
	} else if tool == protocol.ToolCodex && codexFullAccess {
		parts = append(parts, strings.TrimSpace(protocol.CodexSafetyRules))
	}
	if t := strings.TrimSpace(task); t != "" {
		parts = append(parts, "初始任务：\n"+t)
	}
	if len(parts) == 0 {
		if projectName != "" {
			return fmt.Sprintf("已通过纸鸢接入项目「%s」，请先了解当前工作目录状态并等待进一步指示。", projectName)
		}
		return "已通过纸鸢开启新会话，请等待进一步指示。"
	}
	return strings.Join(parts, "\n\n")
}

// permModeName 是会话执行模式在界面上的叫法（与 web/src/i18n/zh.ts 的 permMode 一致）。
func permModeName(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "auto":
		return "自动处理，越界时确认"
	case "default":
		return "默认确认"
	case "plan":
		return "计划模式"
	case "accept_edits", "accept-edits", "acceptedits":
		return "自动接受编辑"
	case "bypasspermissions", "dontask":
		return "免审批"
	}
	return strings.TrimSpace(mode)
}

// readOnlyModeNotice 在只读身份（评审、顾问）收到计划模式以外的模式时给出提示（R-709 / D-14212 第 2 点）：
// 仍按计划模式开启，不再悄悄忽略传入的模式。没传模式或本来就是计划模式时返回空串。
func readOnlyModeNotice(role, mode string) string {
	if role != roles.Reviewer && role != roles.Advisor {
		return ""
	}
	m := strings.TrimSpace(mode)
	if m == "" || strings.EqualFold(m, protocol.SessionModePlan) {
		return ""
	}
	return fmt.Sprintf("%s不改文件，已按计划模式开启，未采用「%s」。", roles.Name(role), permModeName(m))
}

// startSession 执行跨设备自动开启会话的完整校验、并发控制与下发流程（R-627）。
func (h *Hub) startSession(ctx context.Context, in startSessionIn) (StartSessionResp, error) {
	tool := strings.ToLower(strings.TrimSpace(in.Tool))
	if tool == "" {
		tool = protocol.ToolAgy
	}
	if tool != protocol.ToolAgy && tool != protocol.ToolCodex && tool != protocol.ToolClaude {
		return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("不支持自动开启工具 %q，可选 agy、codex 或 claude", tool))
	}

	role := strings.TrimSpace(in.Role)
	if role != "" {
		if resolved, ok := roles.Resolve(role); ok {
			role = resolved
		} else if role != "lite" && role != "none" {
			return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("未知身份 %q", role))
		}
		if role == "none" {
			role = ""
		}
	}

	var proj store.Project
	if strings.TrimSpace(in.ProjectID) != "" {
		p, err := h.store.GetProject(ctx, strings.TrimSpace(in.ProjectID))
		if err != nil {
			return StartSessionResp{}, apiErr(err)
		}
		proj = p
		if proj.DisableAutoStart {
			return StartSessionResp{}, huma.Error403Forbidden(fmt.Sprintf("项目「%s」已开启「在本项目禁止自动开启会话」，无法自动开启", proj.Name))
		}
	}

	dev, err := h.resolveTargetDevice(ctx, proj.ID, proj.Name, in.Device)
	if err != nil {
		return StartSessionResp{}, huma.Error400BadRequest(err.Error())
	}

	dev = h.reprobeIfStale(ctx, dev, tool)
	if ok, reason := h.checkDeviceToolReady(dev, tool, !in.ByUser, in.Model); !ok {
		// 不私下换机、换工具：列出现在能开的设备，请调用方明确指定
		if alt := h.readyDevicesFor(ctx, tool, dev.ID); len(alt) > 0 {
			reason += fmt.Sprintf("。现在能开启 %s 的设备：%s，需要时请明确指定设备", toolDisplayName(tool), strings.Join(alt, "、"))
		}
		return StartSessionResp{}, huma.Error400BadRequest(reason)
	}
	launch := protocol.EffectiveLaunchMode(tool, dev.ToolConfig)
	if in.ExpectLaunch != "" && in.ExpectLaunch != launch {
		// 审批 / 重试时运行方式已变：要求重新发起，不沿用旧批准
		return StartSessionResp{}, huma.Error409Conflict(fmt.Sprintf("设备「%s」上 %s 的启动方式已从「%s」改为「%s」，请重新发起", dev.Name, toolDisplayName(tool), launchModeName(in.ExpectLaunch), launchModeName(launch)))
	}

	cwd := strings.TrimSpace(in.Cwd)
	if cwd == "" && proj.ID != "" {
		paths, err := h.store.BestProjectPath(ctx, proj.ID, dev.ID)
		if err == nil && len(paths) > 0 {
			cwd = paths[0].Path
		}
	}
	if cwd == "" {
		if proj.Name != "" {
			return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("设备「%s」未配置项目「%s」的本地目录，请先在项目设置或新建会话中确认目录", dev.Name, proj.Name))
		}
		return StartSessionResp{}, huma.Error400BadRequest("缺少工作目录（cwd）")
	}
	if !protocol.IsAbsPath(cwd) {
		return StartSessionResp{}, huma.Error400BadRequest("工作目录必须是绝对路径")
	}

	readOnly := role == roles.Reviewer || role == roles.Advisor || strings.EqualFold(in.Mode, protocol.SessionModePlan)
	useWorktree := in.Worktree
	if !readOnly && role == roles.Dev && !in.Worktree {
		// 默认开发会话走独立工作目录（调用方未显式传时由入口决定；daemon 也会对同目录写会话自动建 worktree）
		useWorktree = in.Worktree
	}

	// 单台设备并发上限检查（D-11072 #8）：默认 3 个，超出提交 30 分钟限时审批。
	limit := protocol.EffectiveMaxConcurrent(dev.ToolConfig)
	h.launchMu.Lock()
	activeDB, countErr := h.store.CountDeviceAutoSessions(ctx, dev.ID)
	if countErr != nil {
		h.launchMu.Unlock()
		return StartSessionResp{}, apiErr(countErr)
	}
	dk := startDedupeKey(in, dev.ID, tool, role)
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(dk)))
	for _, p := range h.pendingLaunches {
		if p.Digest == hash && p.Result == nil && time.Now().Before(p.Until) {
			h.launchMu.Unlock()
			return StartSessionResp{}, huma.Error409Conflict("相同请求已发到设备，请先确认原终端的状态")
		}
	}
	h.mu.Lock()
	activeTotal := activeDB + h.inflightStarts[dev.ID] + h.pendingLaunchCountLocked(dev.ID)
	if !in.BypassConcurrency && activeTotal >= limit {
		h.mu.Unlock()
		h.launchMu.Unlock()
		reclaimable := h.reclaimableSessionsForDevice(ctx, dev.ID, proj.ID, in.CallerSessionKey, time.Now())
		d, derr := h.createConcurrencyApproval(ctx, proj, dev, in, tool, role, cwd, activeTotal, limit, reclaimable)
		if derr != nil {
			return StartSessionResp{}, apiErr(derr)
		}
		msg := fmt.Sprintf("设备「%s」当前已有 %d / %d 个纸鸢开启的活跃会话，已提交限时审批 %s（30 分钟未审批视为拒绝）。", dev.Name, activeTotal, limit, d.Code)
		if hint := formatReclaimableAgentHint(reclaimable, proj.ID); hint != "" {
			msg += "\n" + hint
		}
		modeNotice := readOnlyModeNotice(role, in.Mode)
		if modeNotice != "" {
			msg += "\n" + modeNotice
		}
		return StartSessionResp{
			Status:       "pending_approval",
			ModeNotice:   modeNotice,
			Tool:         tool,
			DeviceID:     dev.ID,
			DeviceName:   dev.Name,
			DecisionCode: d.Code,
			Message:      msg,
			Reclaimable:  reclaimable,
		}, nil
	}
	c := h.conns[dev.ID]
	if c == nil {
		h.mu.Unlock()
		h.launchMu.Unlock()
		return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("设备「%s」当前离线", dev.Name))
	}
	if launch == protocol.LaunchRex && !c.supportsRexLaunch() {
		// 旧 daemon 会忽略运行方式，绝不能把 Rex 请求发给它
		h.mu.Unlock()
		h.launchMu.Unlock()
		return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("设备「%s」上的纸鸢版本较旧，不支持在 Rex 终端里开启，请更新", dev.Name))
	}
	codexFullAccess := launch == protocol.LaunchRex && tool == protocol.ToolCodex && !readOnly && protocol.EffectiveCodexFullAccess(dev.ToolConfig)
	codexCompactLimit := 0
	if launch == protocol.LaunchRex && tool == protocol.ToolCodex {
		codexCompactLimit = protocol.EffectiveCodexAutoCompactTokenLimit(dev.ToolConfig)
	}
	if codexFullAccess || codexCompactLimit > 0 {
		if !c.supportsCodexRexLaunchOpts() {
			h.mu.Unlock()
			h.launchMu.Unlock()
			return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("设备「%s」上的后台服务版本较旧，不支持 Codex 默认完整访问或自动压缩阈值配置，请更新后再开启，或在「设置 → 设备」关闭对应配置", dev.Name))
		}
		info := findToolInfo(dev, protocol.ToolCodex)
		if codexFullAccess && (info == nil || !info.CodexFullAccess) {
			h.mu.Unlock()
			h.launchMu.Unlock()
			return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("设备「%s」上的 Codex 版本不支持完整访问参数，请更新 Codex 后重新检测，或在「设置 → 设备」关闭默认完整访问", dev.Name))
		}
		if codexCompactLimit > 0 && (info == nil || !info.CodexAutoCompact) {
			h.mu.Unlock()
			h.launchMu.Unlock()
			return StartSessionResp{}, huma.Error400BadRequest(fmt.Sprintf("设备「%s」上的 Codex 版本不支持传入自动压缩阈值，请更新 Codex 后重新检测，或在「设置 → 设备」清空该项", dev.Name))
		}
	}

	if t, ok := h.startDedupe[dk]; ok && time.Since(t) < startRPCWait {
		h.mu.Unlock()
		h.launchMu.Unlock()
		return StartSessionResp{}, huma.Error409Conflict("相同的开启请求正在处理，请勿重复提交")
	}
	h.startDedupe[dk] = time.Now()
	if launch != protocol.LaunchRex {
		h.inflightStarts[dev.ID]++
	}
	reqID := protocol.NewID()
	resCh := make(chan protocol.StartSessionResult, 1)
	h.starts[reqID] = resCh
	h.mu.Unlock()
	if launch == protocol.LaunchRex {
		h.pendingLaunches[reqID] = &pendingLaunch{DeviceID: dev.ID, Until: time.Now().Add(rexPendingTTL), Digest: hash, Tool: tool, ProjectID: proj.ID, Role: role, FullAccess: codexFullAccess}
		if err := h.saveRexStarts(ctx); err != nil {
			delete(h.pendingLaunches, reqID)
			h.launchMu.Unlock()
			h.mu.Lock()
			delete(h.starts, reqID)
			delete(h.startDedupe, dk)
			h.mu.Unlock()
			return StartSessionResp{}, apiErr(err)
		}
	}
	h.launchMu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.startDedupe, dk)
		delete(h.starts, reqID)
		if launch != protocol.LaunchRex && h.inflightStarts[dev.ID] > 0 {
			h.inflightStarts[dev.ID]--
		}
		h.mu.Unlock()
		h.broker.publish("devices")
	}()

	mode := strings.TrimSpace(in.Mode)
	if tool == protocol.ToolAgy {
		mode = protocol.NormalizeAgyACPMode(mode, readOnly)
	}
	prompt := buildAutoStartPrompt(tool, role, proj.Name, in.HandoffCode, in.Task, readOnly, codexFullAccess)
	c.send(protocol.Envelope{
		Type: protocol.MsgStartSession,
		StartSession: &protocol.StartSessionReq{
			ReqID:                      reqID,
			Tool:                       tool,
			Role:                       role,
			ProjectID:                  proj.ID,
			ProjectName:                proj.Name,
			Cwd:                        cwd,
			Worktree:                   useWorktree,
			Model:                      strings.TrimSpace(in.Model),
			Mode:                       mode,
			Prompt:                     prompt,
			HandoffCode:                strings.TrimSpace(in.HandoffCode),
			Task:                       strings.TrimSpace(in.Task),
			ReadOnly:                   readOnly,
			Launch:                     wireLaunch(tool, launch),
			CodexFullAccess:            codexFullAccess,
			CodexAutoCompactTokenLimit: codexCompactLimit,
			ManualLogin:                dev.ToolConfig != nil && dev.ToolConfig.Tools[tool].ManualAuthState == protocol.AuthLoggedIn,
		},
	})

	var res protocol.StartSessionResult
	timer := time.NewTimer(startRPCWait)
	defer timer.Stop()
	select {
	case res = <-resCh:
	case <-timer.C:
		return StartSessionResp{}, huma.Error504GatewayTimeout(fmt.Sprintf("等待设备「%s」开启会话超时", dev.Name))
	case <-ctx.Done():
		return StartSessionResp{}, ctx.Err()
	}

	if !res.OK {
		if launch == protocol.LaunchRex {
			h.releaseRexStart(reqID)
		}
		msg := strings.TrimSpace(res.Error)
		if msg == "" {
			msg = "目标设备开启会话失败"
		}
		return StartSessionResp{}, huma.Error400BadRequest(msg)
	}

	actualLaunch := res.Launch
	if actualLaunch == "" {
		// 旧 daemon 不回运行方式：按旧路径（agy ACP / codex exec）登记
		actualLaunch = wireLaunch(tool, launch)
		if actualLaunch == "" {
			actualLaunch = protocol.LaunchACP
		}
	}
	stage := res.Stage
	if stage == "" {
		stage = protocol.StageOnline
	}
	actualCwd := res.ActualCwd
	if actualCwd == "" {
		actualCwd = cwd
	}
	sessionKey := res.SessionKey
	if launch == protocol.LaunchRex {
		if res.Tool != tool || actualLaunch != launch || res.LaunchID != reqID || res.Stage == "" {
			return StartSessionResp{}, huma.Error502BadGateway("设备返回的 Rex 开启结果与请求不符")
		}
		if stage == protocol.StageOnline {
			b := protocol.LaunchBound{LaunchID: reqID, ReqID: reqID, Tool: tool, OK: true, Stage: stage, SessionKey: sessionKey, ConversationID: res.ConversationID, ProjectID: proj.ID, Cwd: actualCwd, Role: role, Terminal: res.Terminal, FullAccess: codexFullAccess || res.FullAccess}
			if !h.handleLaunchBound(ctx, dev, b) {
				return StartSessionResp{}, huma.Error502BadGateway("登记 Rex 会话失败")
			}
			c.send(protocol.Envelope{Type: protocol.MsgLaunchAck, Ack: []string{reqID}})
		} else {
			var waitDur time.Duration
			if in.Wait {
				waitDur = defaultStartOnlineWait
				if in.TimeoutSec > 0 {
					waitDur = min(time.Duration(in.TimeoutSec)*time.Second, maxStartOnlineWait)
				}
			}
			if b, ok := h.waitLaunchBound(ctx, reqID, waitDur); ok {
				stage, sessionKey = b.Stage, b.SessionKey
			}
		}
	} else if sessionKey != "" {
		if err := h.store.MarkSessionLaunched(ctx, sessionKey, tool, res.ConversationID, dev.ID, proj.ID, actualCwd, role, actualLaunch); err != nil {
			return StartSessionResp{}, apiErr(err)
		}
		h.broker.publish("sessions", "devices")
	}

	var msg string
	switch {
	case actualLaunch == protocol.LaunchRex && stage == protocol.StageOnline:
		msg = fmt.Sprintf("已在设备「%s」的 Rex 终端「%s」开启 %s 会话 %s。", dev.Name, res.Terminal, toolDisplayName(tool), sessionKey)
	case actualLaunch == protocol.LaunchRex && stage == protocol.StageNeedsUser:
		msg = fmt.Sprintf("请在设备「%s」核对 Rex 终端「%s」和工具登录状态，暂勿重复开启。", dev.Name, res.Terminal)
	case actualLaunch == protocol.LaunchRex:
		msg = fmt.Sprintf("已在设备「%s」的 Rex 终端「%s」开出 %s，会话尚未接入纸鸢：可能需要确认信任工作区、登录或权限。可在 Rex 中查看这个终端。", dev.Name, res.Terminal, toolDisplayName(tool))
	default:
		msg = fmt.Sprintf("已在设备「%s」开启 %s 会话 %s。", dev.Name, toolDisplayName(tool), sessionKey)
	}
	modeNotice := readOnlyModeNotice(role, in.Mode)
	if modeNotice != "" {
		msg += "\n" + modeNotice
	}

	online := actualLaunch == protocol.LaunchRex && stage == protocol.StageOnline
	if actualLaunch != protocol.LaunchRex && in.Wait && sessionKey != "" {
		waitDur := defaultStartOnlineWait
		if in.TimeoutSec > 0 {
			waitDur = time.Duration(in.TimeoutSec) * time.Second
			if waitDur > maxStartOnlineWait {
				waitDur = maxStartOnlineWait
			}
		}
		online = h.waitForSessionOnline(ctx, sessionKey, role, waitDur)
	}

	return StartSessionResp{
		Status:          "started",
		Stage:           stage,
		Launch:          actualLaunch,
		Terminal:        res.Terminal,
		SessionKey:      sessionKey,
		Tool:            tool,
		DeviceID:        dev.ID,
		DeviceName:      dev.Name,
		ActualCwd:       res.ActualCwd,
		WorktreeCreated: res.WorktreeCreated,
		Online:          online,
		Message:         msg,
		ModeNotice:      modeNotice,
	}, nil
}

func (h *Hub) waitForSessionOnline(ctx context.Context, key, wantRole string, timeout time.Duration) bool {
	if s, err := h.store.GetSession(ctx, key); err == nil {
		if s.Turns > 0 || s.Instance != "" || (wantRole != "" && s.Role == wantRole) {
			return true
		}
	}
	ch := h.addOnlineWaiter(key)
	defer h.removeOnlineWaiter(key, ch)
	// 再次检查避免注册通道前刚好到达
	if s, err := h.store.GetSession(ctx, key); err == nil {
		if s.Turns > 0 || s.Instance != "" || (wantRole != "" && s.Role == wantRole) {
			return true
		}
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	for {
		select {
		case s := <-ch:
			if wantRole == "" || s.Role == wantRole || s.Turns > 0 || s.Instance != "" {
				return true
			}
		case <-t.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// reclaimableSessionsForDevice 按优先级查询指定设备上可回收的活跃托管会话（同项目优先，最多 5 条，R-687）：
// 1. 已下线 / 已交接 / 已停下 / 已释放身份（无在手需求）
// 2. 高上下文（≥ advise）且待命 / 空闲（无在手需求）
// 3. 待命超时（无在手需求）
// 4. 其他待命 / 空闲且无在手需求
func (h *Hub) reclaimableSessionsForDevice(ctx context.Context, deviceID, projectID, callerKey string, now time.Time) []ReclaimableSession {
	sessions, err := h.store.ActiveAutoSessionsOnDevice(ctx, deviceID)
	if err != nil || len(sessions) == 0 {
		return nil
	}
	settings, _ := h.Settings(ctx)
	type cand struct {
		item        ReclaimableSession
		sameProject bool
		tier        int
		lastActive  time.Time
	}
	var cands []cand
	for _, x := range sessions {
		if !isManagedSession(x) || x.Key == callerKey || x.KeepOnlineActive(now) {
			continue
		}
		avail := x.AvailabilityAt(now)
		if avail == store.AvailBusy || len(liveAgents(x)) > 0 {
			continue
		}
		busyWork := hasWork(x)
		advise := settings.contextRelayFor(x.Tool).Advise
		var tier int
		var reason string
		switch {
		case x.OfflineAt != nil:
			tier = 1
			reason = "已下线"
		case x.RetiredAt != nil:
			tier = 1
			reason = "已交接"
		case x.StoppedAt != nil:
			tier = 1
			reason = "已停下"
		case x.Role == "" && !busyWork:
			tier = 1
			reason = "已释放身份，空闲"
		case !busyWork && advise > 0 && x.ContextTokens >= advise:
			tier = 2
			st := "空闲"
			if avail == store.AvailStandby {
				st = "待命"
			}
			reason = fmt.Sprintf("高上下文（%s / %s），%s", formatTokenCount(x.ContextTokens), formatTokenCount(advise), st)
		case !busyWork && x.IdleAt != nil:
			tier = 3
			reason = "待命超时"
		case !busyWork:
			tier = 4
			if avail == store.AvailStandby {
				reason = "待命，无进行中需求"
			} else {
				reason = "空闲，无进行中需求"
			}
		default:
			continue
		}
		sameProj := projectID == "" || x.ProjectID == projectID
		stopCmd := ""
		if sameProj {
			stopCmd = "ks session stop " + x.Key
		}
		cands = append(cands, cand{
			item: ReclaimableSession{
				SessionKey:    x.Key,
				Name:          brief(x.DisplayName(), 30),
				ProjectID:     x.ProjectID,
				ProjectName:   x.ProjectName,
				Role:          x.Role,
				Reason:        reason,
				ContextTokens: x.ContextTokens,
				StopCmd:       stopCmd,
			},
			sameProject: sameProj,
			tier:        tier,
			lastActive:  x.LastActiveAt,
		})
	}
	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.sameProject != b.sameProject {
			return a.sameProject
		}
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.item.ContextTokens != b.item.ContextTokens {
			return a.item.ContextTokens > b.item.ContextTokens
		}
		return a.lastActive.Before(b.lastActive)
	})
	if len(cands) > maxReclaimableList {
		cands = cands[:maxReclaimableList]
	}
	out := make([]ReclaimableSession, len(cands))
	for i, c := range cands {
		out[i] = c.item
	}
	return out
}

func formatReclaimableAgentHint(list []ReclaimableSession, projectID string) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("当前设备上可回收的托管会话（可先释放名额再重开，不自动强杀）：")
	for _, item := range list {
		fmt.Fprintf(&b, "\n- 「%s」（%s）｜%s", item.Name, item.SessionKey, item.Reason)
		if item.ContextTokens > 0 && !strings.Contains(item.Reason, "高上下文") {
			fmt.Fprintf(&b, "｜上下文 %s", formatTokenCount(item.ContextTokens))
		}
		if item.StopCmd != "" {
			fmt.Fprintf(&b, "｜停机命令：%s", item.StopCmd)
		} else if projectID != "" && item.ProjectID != projectID {
			proj := item.ProjectName
			if proj == "" {
				proj = "其他项目"
			}
			fmt.Fprintf(&b, "｜属项目「%s」，需在工作台或该项目主调度结束", proj)
		}
	}
	return b.String()
}

func formatReclaimableApprovalMD(list []ReclaimableSession) string {
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n**当前可回收的空闲会话**：")
	for _, item := range list {
		fmt.Fprintf(&b, "\n- 「%s」（`%s`）：%s", item.Name, item.SessionKey, item.Reason)
		if item.ContextTokens > 0 && !strings.Contains(item.Reason, "高上下文") {
			fmt.Fprintf(&b, "，上下文 %s", formatTokenCount(item.ContextTokens))
		}
		if item.ProjectName != "" {
			fmt.Fprintf(&b, "，项目「%s」", item.ProjectName)
		}
	}
	return b.String()
}

func (h *Hub) createConcurrencyApproval(ctx context.Context, proj store.Project, dev store.Device, in startSessionIn, tool, role, cwd string, active, limit int, reclaimable []ReclaimableSession) (store.Decision, error) {
	exp := time.Now().Add(time.Duration(concurrencyApproveMins) * requestUnit)
	meta := &store.StartSessionMeta{
		Role:        role,
		Tool:        tool,
		Model:       strings.TrimSpace(in.Model),
		DeviceID:    dev.ID,
		DeviceName:  dev.Name,
		Cwd:         cwd,
		Worktree:    in.Worktree,
		Mode:        strings.TrimSpace(in.Mode),
		Task:        strings.TrimSpace(in.Task),
		HandoffCode: strings.TrimSpace(in.HandoffCode),
		Count:       1,
		ActiveNow:   active,
		MaxLimit:    limit,
		Launch:      protocol.EffectiveLaunchMode(tool, dev.ToolConfig),
	}
	roleLabel := "新会话"
	if role != "" {
		roleLabel = roles.Display(role) + "会话"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "设备「%s」当前已有 **%d / %d** 个由纸鸢开启的活跃会话，已达到同时运行上限。", dev.Name, active, limit)
	fmt.Fprintf(&b, "\n\n**工具**：%s\n\n**目录**：`%s`", toolDisplayName(tool), cwd)
	if t := strings.TrimSpace(in.Task); t != "" {
		fmt.Fprintf(&b, "\n\n**初始任务**：%s", t)
	}
	if md := formatReclaimableApprovalMD(reclaimable); md != "" {
		b.WriteString(md)
	}
	fmt.Fprintf(&b, "\n\n批准后将突破本次上限立即开启；%d 分钟内未审批按规则视为拒绝。", concurrencyApproveMins)

	d, err := h.store.CreateDecision(ctx, store.Decision{
		SessionKey:   in.CallerSessionKey,
		ProjectID:    proj.ID,
		Kind:         store.KindDecision,
		Question:     fmt.Sprintf("超出设备上限：在「%s」开启 %s", dev.Name, roleLabel),
		Context:      b.String(),
		Approval:     true,
		Options:      store.ApprovalOptions(),
		Risk:         store.RiskHigh,
		RequestKind:  store.RequestSessionStart,
		RequestCount: 1,
		StartMeta:    meta,
		ExpiresAt:    &exp,
	})
	if err != nil {
		return d, err
	}
	h.broker.publish("decisions", "sessions", "devices")
	h.scheduleRequestExpiry(d)
	return d, nil
}

// probeProjectDir 询问目标设备核验已知路径并按 git remote 只读扫描候选目录（R-627）。
func (h *Hub) probeProjectDir(ctx context.Context, projectID, deviceID string) (probeDirResp, error) {
	p, err := h.store.GetProject(ctx, projectID)
	if err != nil {
		return probeDirResp{}, apiErr(err)
	}
	dev, err := h.store.GetDevice(ctx, deviceID)
	if err != nil {
		return probeDirResp{}, apiErr(err)
	}
	knownPaths, _ := h.store.BestProjectPath(ctx, projectID, deviceID)
	checkPaths := make([]string, 0, len(knownPaths))
	for _, kp := range knownPaths {
		checkPaths = append(checkPaths, kp.Path)
	}
	knownRoots, _ := h.store.ListDeviceProjectRoots(ctx, deviceID)

	resp := probeDirResp{
		DeviceID:     dev.ID,
		DeviceName:   dev.Name,
		DeviceOnline: dev.Online,
		KnownPaths:   knownPaths,
		Candidates:   []protocol.ProbeDirCandidate{},
	}
	if p.Remote != "" {
		resp.CloneCmd = buildCloneCommand(p.Remote)
	}

	h.mu.Lock()
	c := h.conns[dev.ID]
	h.mu.Unlock()
	if !dev.Online || c == nil || (!c.supportsAutoSession() && !dev.SupportsAutoSession) {
		if len(knownPaths) > 0 {
			resp.MatchedPath = knownPaths[0].Path
			resp.IsConfirmed = knownPaths[0].Confirmed || knownPaths[0].IsDefault
		}
		return resp, nil
	}

	reqID := protocol.NewID()
	ch := make(chan protocol.ProbeDirsResult, 1)
	h.mu.Lock()
	h.dirProbes[reqID] = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.dirProbes, reqID)
		h.mu.Unlock()
	}()

	c.send(protocol.Envelope{
		Type: protocol.MsgProbeDirs,
		ProbeDirs: &protocol.ProbeDirsReq{
			ReqID:         reqID,
			ProjectRemote: p.Remote,
			ProjectName:   p.Name,
			KnownRoots:    knownRoots,
			CheckPaths:    checkPaths,
		},
	})

	timer := time.NewTimer(probeRPCWait)
	defer timer.Stop()
	select {
	case res := <-ch:
		existing := map[string]bool{}
		for _, ep := range res.ExistingPaths {
			existing[strings.ToLower(ep)] = true
		}
		// 优先命中仍存在于磁盘的已知非 worktree 路径
		for _, kp := range knownPaths {
			if existing[strings.ToLower(kp.Path)] {
				resp.MatchedPath = kp.Path
				resp.IsConfirmed = true
				break
			}
		}
		// 过滤掉已存在的已知路径，返回新扫描到的候选目录供用户确认记住
		for _, cand := range res.Candidates {
			if existing[strings.ToLower(cand.Path)] {
				continue
			}
			resp.Candidates = append(resp.Candidates, cand)
		}
	case <-timer.C:
		if len(knownPaths) > 0 {
			resp.MatchedPath = knownPaths[0].Path
			resp.IsConfirmed = knownPaths[0].Confirmed || knownPaths[0].IsDefault
		}
	case <-ctx.Done():
		return resp, ctx.Err()
	}
	return resp, nil
}

func buildCloneCommand(remote string) string {
	r := strings.TrimSpace(remote)
	if r == "" {
		return ""
	}
	if !strings.Contains(r, "://") && !strings.HasPrefix(r, "git@") {
		r = "https://" + r + ".git"
	}
	return "git clone " + r
}

type probeDirResp struct {
	DeviceID     string                       `json:"device_id"`
	DeviceName   string                       `json:"device_name"`
	DeviceOnline bool                         `json:"device_online"`
	MatchedPath  string                       `json:"matched_path,omitempty"`
	IsConfirmed  bool                         `json:"is_confirmed"`
	KnownPaths   []store.ProjectPath          `json:"known_paths"`
	Candidates   []protocol.ProbeDirCandidate `json:"candidates"`
	CloneCmd     string                       `json:"clone_cmd,omitempty"`
}

// registerAutoSessionWeb 注册网页所有者专用的设备工具配置、项目路径管理与开启新会话接口（R-627）。
// 仅挂在 webAPI（requireWeb 所有者鉴权），访客、分享、讨论路由完全不可达。
func (h *Hub) registerAutoSessionWeb(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "update-device-tools",
		Method:      http.MethodPut,
		Path:        "/api/devices/{id}/tools",
		Tags:        []string{"devices"},
		Summary:     "配置单台设备的工具自动开启开关、手动登录标记与同时运行上限（R-627）",
	}, func(ctx context.Context, in *struct {
		ID   string `path:"id"`
		Body protocol.DeviceToolConfig
	}) (*okBody, error) {
		d, err := h.store.GetDevice(ctx, in.ID)
		if err != nil {
			return nil, apiErr(err)
		}
		if d.Revoked {
			return nil, huma.Error400BadRequest("设备已移除，无法修改工具配置")
		}
		if in.Body.MaxConcurrent != 0 && (in.Body.MaxConcurrent < protocol.MinDeviceMaxConcurrent || in.Body.MaxConcurrent > protocol.MaxDeviceMaxConcurrent) {
			return nil, huma.Error400BadRequest(fmt.Sprintf("同时运行上限需在 %d～%d 之间", protocol.MinDeviceMaxConcurrent, protocol.MaxDeviceMaxConcurrent))
		}
		for toolName, tc := range in.Body.Tools {
			if tc.AutoCompactEnabled != nil && *tc.AutoCompactEnabled && toolName != protocol.ToolAgy {
				return nil, huma.Error400BadRequest("第一期仅 Antigravity 支持按申请压缩上下文")
			}
			if tc.CodexFullAccess != nil && *tc.CodexFullAccess && toolName != protocol.ToolCodex {
				return nil, huma.Error400BadRequest("只有 Codex 可以设置默认完整访问")
			}
			if tc.CodexAutoCompactTokenLimit != 0 {
				if toolName != protocol.ToolCodex {
					return nil, huma.Error400BadRequest("只有 Codex 可以设置自动压缩阈值")
				}
				if verr := protocol.ValidateCodexAutoCompactTokenLimit(tc.CodexAutoCompactTokenLimit); verr != nil {
					return nil, huma.Error400BadRequest(verr.Error())
				}
			}
		}
		if err := h.store.SetDeviceToolConfig(ctx, d.ID, in.Body); err != nil {
			return nil, apiErr(err)
		}
		h.pushCodexQueueEligible(ctx, d.ID)
		h.pushCompactEligible(ctx, d.ID)
		h.broker.publish("devices")
		return ok(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "probe-device-tools",
		Method:      http.MethodPost,
		Path:        "/api/devices/{id}/probe-tools",
		Tags:        []string{"devices"},
		Summary:     "触发在线设备立即重新检测已装工具与登录状态（R-627）",
	}, func(ctx context.Context, in *idPath) (*struct {
		Body store.Device
	}, error) {
		d, err := h.store.GetDevice(ctx, in.ID)
		if err != nil {
			return nil, apiErr(err)
		}
		h.mu.Lock()
		c := h.conns[d.ID]
		h.mu.Unlock()
		if !d.Online || c == nil {
			return nil, huma.Error400BadRequest(fmt.Sprintf("设备「%s」当前离线，无法重新检测", d.Name))
		}
		if !c.supportsAutoSession() && !d.SupportsAutoSession {
			return nil, huma.Error400BadRequest("设备版本较旧，不支持自动检测工具")
		}
		if err := h.probeDeviceToolsWait(ctx, d.ID, c); err != nil {
			return nil, err
		}
		updated, err := h.store.GetDevice(ctx, d.ID)
		if err != nil {
			return nil, apiErr(err)
		}
		list := []store.Device{updated}
		h.fillAgyQuota(list)
		h.fillDeviceAutoCounts(ctx, list)
		return &struct{ Body store.Device }{Body: list[0]}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-project-paths",
		Method:      http.MethodGet,
		Path:        "/api/projects/{id}/paths",
		Tags:        []string{"projects"},
		Summary:     "列出项目在各设备上的本机目录映射（R-627）",
	}, func(ctx context.Context, in *idPath) (*struct {
		Body struct {
			Paths []store.ProjectPath `json:"paths"`
		}
	}, error) {
		if _, err := h.store.GetProject(ctx, in.ID); err != nil {
			return nil, apiErr(err)
		}
		paths, err := h.store.ListProjectPaths(ctx, in.ID)
		if err != nil {
			return nil, apiErr(err)
		}
		out := &struct {
			Body struct {
				Paths []store.ProjectPath `json:"paths"`
			}
		}{}
		out.Body.Paths = paths
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "save-project-path",
		Method:      http.MethodPut,
		Path:        "/api/projects/{id}/paths",
		Tags:        []string{"projects"},
		Summary:     "新增、确认或设为默认的项目本机目录映射（R-627）",
	}, func(ctx context.Context, in *struct {
		ID   string `path:"id"`
		Body struct {
			DeviceID  string `json:"device_id" minLength:"1"`
			Path      string `json:"path" minLength:"1"`
			OldPath   string `json:"old_path,omitempty" doc:"编辑已有路径时填原路径，保存成功后删除旧记录"`
			IsDefault bool   `json:"is_default,omitempty"`
		}
	}) (*okBody, error) {
		if _, err := h.store.GetProject(ctx, in.ID); err != nil {
			return nil, apiErr(err)
		}
		if _, err := h.store.GetDevice(ctx, in.Body.DeviceID); err != nil {
			return nil, apiErr(err)
		}
		if err := h.store.SetProjectPath(ctx, in.ID, in.Body.DeviceID, in.Body.Path, in.Body.IsDefault, true); err != nil {
			return nil, huma.Error400BadRequest(err.Error())
		}
		if old := strings.TrimSpace(in.Body.OldPath); old != "" && old != strings.TrimSpace(in.Body.Path) {
			_ = h.store.DeleteProjectPath(ctx, in.ID, in.Body.DeviceID, old)
		}
		h.broker.publish("projects")
		return ok(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-project-path",
		Method:      http.MethodDelete,
		Path:        "/api/projects/{id}/paths",
		Tags:        []string{"projects"},
		Summary:     "删除项目在某设备上的本机目录映射（R-627）",
	}, func(ctx context.Context, in *struct {
		ID       string `path:"id"`
		DeviceID string `query:"device_id" minLength:"1"`
		Path     string `query:"path" minLength:"1"`
	}) (*okBody, error) {
		if err := h.store.DeleteProjectPath(ctx, in.ID, in.DeviceID, in.Path); err != nil {
			return nil, apiErr(err)
		}
		h.broker.publish("projects")
		return ok(), nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "probe-project-dir",
		Method:      http.MethodPost,
		Path:        "/api/projects/{id}/probe-dir",
		Tags:        []string{"projects"},
		Summary:     "在目标设备上只读检查项目目录并按 git 地址寻找候选目录（R-627）",
	}, func(ctx context.Context, in *struct {
		ID   string `path:"id"`
		Body struct {
			DeviceID string `json:"device_id" minLength:"1"`
		}
	}) (*struct {
		Body probeDirResp
	}, error) {
		res, err := h.probeProjectDir(ctx, in.ID, in.Body.DeviceID)
		if err != nil {
			return nil, err
		}
		return &struct{ Body probeDirResp }{Body: res}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "start-session",
		Method:      http.MethodPost,
		Path:        "/api/sessions/start",
		Tags:        []string{"sessions"},
		Summary:     "网页新建并自动开启会话，支持指定设备、身份与初始任务（R-627）",
	}, func(ctx context.Context, in *struct {
		Body struct {
			ProjectID   string `json:"project_id,omitempty"`
			Role        string `json:"role,omitempty"`
			Tool        string `json:"tool,omitempty" enum:"agy,codex,claude"`
			Device      string `json:"device,omitempty" doc:"目标设备 ID 或名称；留空时只选本项目主调度所在设备"`
			Cwd         string `json:"cwd,omitempty"`
			Worktree    bool   `json:"worktree,omitempty"`
			Model       string `json:"model,omitempty"`
			Mode        string `json:"mode,omitempty" enum:",auto,accept_edits,plan,default"`
			Task        string `json:"task,omitempty"`
			HandoffCode string `json:"handoff_code,omitempty"`
			Wait        bool   `json:"wait,omitempty"`
			TimeoutSec  int    `json:"timeout_sec,omitempty"`
		}
	}) (*struct {
		Body StartSessionResp
	}, error) {
		b := in.Body
		res, err := h.startSession(ctx, startSessionIn{
			ProjectID:   b.ProjectID,
			Role:        b.Role,
			Tool:        b.Tool,
			Device:      b.Device,
			Cwd:         b.Cwd,
			Worktree:    b.Worktree,
			Model:       b.Model,
			Mode:        b.Mode,
			Task:        b.Task,
			HandoffCode: b.HandoffCode,
			Wait:        b.Wait,
			TimeoutSec:  b.TimeoutSec,
			ByUser:      true,
		})
		if err != nil {
			return nil, err
		}
		return &struct{ Body StartSessionResp }{Body: res}, nil
	})
}

// DeviceLaunchSummary 是给调度角色看的设备摘要：每个工具现在能不能开、用什么方式、为什么不能。
type DeviceLaunchSummary struct {
	Device string              `json:"device"`
	Online bool                `json:"online"`
	Mine   bool                `json:"pm_device,omitempty" doc:"本项目主调度所在设备（不指定设备时默认开在这里）"`
	Tools  []ToolLaunchSummary `json:"tools"`
}

// ToolLaunchSummary 是单个工具在某设备上的开启条件摘要。
type ToolLaunchSummary struct {
	Tool   string `json:"tool"`
	Ready  bool   `json:"ready"`
	Launch string `json:"launch,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// registerAutoSessionAgent 注册设备认证的 CLI / 主调度 / 主助理开新会话接口（R-627）。
// 严格校验权限：
// - AI 会话调用（带 session_key）：仅限本项目主调度或主助理，且项目必须开启「允许主调度与主助理直接开启会话」（D-11072 #4）；
// - 访客、分享、讨论、无权限身份一律拒绝。
func (h *Hub) registerAutoSessionAgent(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "agent-session-devices",
		Method:      http.MethodPost,
		Path:        "/api/agent/sessions/devices",
		Tags:        []string{"agent"},
		Summary:     "列出各设备上哪些工具现在能开启、用什么方式（主调度 / 主助理 / 本机 CLI）",
	}, func(ctx context.Context, in *struct {
		Body struct {
			SessionKey string `json:"session_key,omitempty"`
		}
	}) (*struct {
		Body struct {
			Devices []DeviceLaunchSummary `json:"devices"`
		}
	}, error) {
		projectID := ""
		if key := strings.TrimSpace(in.Body.SessionKey); key != "" {
			me, err := h.store.GetSession(ctx, key)
			if err != nil {
				return nil, apiErr(err)
			}
			if me.Role != roles.PM && me.Role != roles.Aide {
				return nil, huma.Error403Forbidden("只有项目的主调度或主助理可以查看开启条件")
			}
			projectID = me.ProjectID
		}
		pmDev := ""
		if projectID != "" {
			if d, err := h.resolveTargetDevice(ctx, projectID, "", ""); err == nil {
				pmDev = d.ID
			}
		}
		devs, err := h.store.ListDevices(ctx)
		if err != nil {
			return nil, apiErr(err)
		}
		out := &struct {
			Body struct {
				Devices []DeviceLaunchSummary `json:"devices"`
			}
		}{}
		out.Body.Devices = []DeviceLaunchSummary{}
		for _, d := range devs {
			if d.Revoked {
				continue
			}
			f := h.factsFor(d)
			sum := DeviceLaunchSummary{Device: d.Name, Online: f.online, Mine: d.ID == pmDev}
			for _, t := range harnessTools {
				st := evalHarness(d, t, f)
				sum.Tools = append(sum.Tools, ToolLaunchSummary{Tool: t, Ready: st.Ready, Launch: st.LaunchMode, Reason: st.Reason})
			}
			out.Body.Devices = append(out.Body.Devices, sum)
		}
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "agent-start-session",
		Method:      http.MethodPost,
		Path:        "/api/agent/sessions/start",
		Tags:        []string{"agent"},
		Summary:     "跨设备后台开启新会话（CLI / 已授权项目的主调度与主助理，R-627）",
	}, func(ctx context.Context, in *struct {
		Body struct {
			SessionKey  string `json:"session_key,omitempty" doc:"调用方会话键（AI 会话调用时必传，用于鉴权）"`
			Project     string `json:"project,omitempty" doc:"项目 ID、名称或 git remote"`
			Role        string `json:"role,omitempty"`
			Tool        string `json:"tool,omitempty"`
			Device      string `json:"device,omitempty" doc:"目标设备 ID 或名称；留空时只选本项目主调度所在设备"`
			Cwd         string `json:"cwd,omitempty"`
			Worktree    bool   `json:"worktree,omitempty"`
			Model       string `json:"model,omitempty"`
			Mode        string `json:"mode,omitempty"`
			Task        string `json:"task,omitempty"`
			HandoffCode string `json:"handoff_code,omitempty"`
			Wait        bool   `json:"wait,omitempty"`
			TimeoutSec  int    `json:"timeout_sec,omitempty"`
		}
	}) (*struct {
		Body StartSessionResp
	}, error) {
		b := in.Body
		byUser := true
		projectID := ""
		callerKey := strings.TrimSpace(b.SessionKey)
		if callerKey != "" {
			me, err := h.store.GetSession(ctx, callerKey)
			if err != nil {
				return nil, apiErr(err)
			}
			if me.Role != roles.PM && me.Role != roles.Aide {
				return nil, huma.Error403Forbidden("只有项目的主调度或主助理可以开启新会话")
			}
			if me.ProjectID == "" {
				return nil, huma.Error403Forbidden("调用会话未归属项目，无法开启新会话")
			}
			proj, err := h.store.GetProject(ctx, me.ProjectID)
			if err != nil {
				return nil, apiErr(err)
			}
			if !proj.AllowDirectStart {
				return nil, huma.Error403Forbidden(fmt.Sprintf("项目「%s」未开启「允许主调度与主助理直接开启会话」，请使用 dev_recommend 推荐开启或请用户在项目设置中打开该开关", proj.Name))
			}
			projectID = proj.ID
			byUser = false
		}
		if ref := strings.TrimSpace(b.Project); ref != "" {
			p, err := h.resolveProjectRef(ctx, ref)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			if projectID != "" && p.ID != projectID {
				return nil, huma.Error403Forbidden("不能跨项目开启其他项目的会话")
			}
			projectID = p.ID
		}
		res, err := h.startSession(ctx, startSessionIn{
			ProjectID:        projectID,
			Role:             b.Role,
			Tool:             b.Tool,
			Device:           b.Device,
			Cwd:              b.Cwd,
			Worktree:         b.Worktree,
			Model:            b.Model,
			Mode:             b.Mode,
			Task:             b.Task,
			HandoffCode:      b.HandoffCode,
			Wait:             b.Wait,
			TimeoutSec:       b.TimeoutSec,
			ByUser:           byUser,
			CallerSessionKey: callerKey,
		})
		if err != nil {
			return nil, err
		}
		return &struct{ Body StartSessionResp }{Body: res}, nil
	})
}

func (h *Hub) resolveProjectRef(ctx context.Context, ref string) (store.Project, error) {
	if p, err := h.store.GetProject(ctx, ref); err == nil {
		return p, nil
	}
	list, err := h.store.ListProjects(ctx)
	if err != nil {
		return store.Project{}, err
	}
	norm := store.NormalizeRemote(ref)
	for _, p := range list {
		if strings.EqualFold(p.Name, ref) || (norm != "" && p.Remote == norm) {
			return p, nil
		}
	}
	if norm != "" {
		if p, err := h.store.FindProjectByRemote(ctx, norm); err == nil {
			return p, nil
		}
	}
	return store.Project{}, fmt.Errorf("找不到项目「%s」", ref)
}
