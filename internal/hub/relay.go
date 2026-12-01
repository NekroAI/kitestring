package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 通用上下文分级预警与自主换班接力（R-426）。
// 涵盖：
//   - 按 Harness 3 档阈值校验与合并；
//   - 定向交接单（H-x）创建（防早换班硬门禁、活跃子任务阻塞保护、同会话幂等、15 分钟熔断保护）；
//   - 原子接棒过户（全身份含 lite、会话名与说明、锁定在线剩余时长、关联需求、待送达消息）；
//   - 旧会话安全退场唤醒（含 D-5068 防误关与 /resume <8位短ID> 指引）；
//   - 近 24 小时互动同伴 fyi 换班通告；
//   - 未接棒超时（默认 3 分钟）自动失效兜底；
//   - 通讯页与会话详情的交班展示结构（CommsRelay）。

var (
	relayDefaultTTL    = 3 * time.Minute
	relayCircuitWindow = 15 * time.Minute
	relayCircuitMax    = 3
	relayWatchEvery    = 15 * time.Second
)

var relayTitleSuffixRe = regexp.MustCompile(`\s*·\s*接班\s*#\d+$`)

// contextRelayByTool 返回补齐默认值的各 Harness 3 档上下文阈值策略。
func (s Settings) contextRelayByTool() map[string]protocol.ContextRelayPolicy {
	out := protocol.DefaultContextRelayByTool()
	for _, tool := range protocol.ContextRelayTools {
		if p, ok := s.ContextRelayByTool[tool]; ok {
			if err := protocol.ValidateContextRelayPolicy(tool, p); err == nil {
				out[tool] = p
			}
		}
	}
	return out
}

// contextRelayFor 返回指定工具生效的上下文分级阈值策略。
func (s Settings) contextRelayFor(tool string) protocol.ContextRelayPolicy {
	all := s.contextRelayByTool()
	if p, ok := all[tool]; ok {
		return p
	}
	return protocol.DefaultContextRelayPolicy(tool)
}

// mergeContextRelayByTool 校验并合并按 Harness 配置的 3 档上下文阈值：
// patch 为 nil 时保留 cur；否则严格校验 0 < warn < advise < limit。
func mergeContextRelayByTool(cur, patch map[string]protocol.ContextRelayPolicy) (map[string]protocol.ContextRelayPolicy, error) {
	if patch == nil {
		return cur, nil
	}
	next := make(map[string]protocol.ContextRelayPolicy, len(protocol.ContextRelayTools))
	for _, tool := range protocol.ContextRelayTools {
		if p, ok := cur[tool]; ok {
			next[tool] = p
		}
	}
	for tool, p := range patch {
		if !protocol.IsContextRelayTool(tool) {
			continue
		}
		if err := protocol.ValidateContextRelayPolicy(tool, p); err != nil {
			return nil, err
		}
		next[tool] = p
	}
	return next, nil
}

// CommsRelay 是通讯页时间线、右侧交班抽屉与会话详情共用的定向交班视图（R-426）。
type CommsRelay struct {
	Code            string     `json:"code" doc:"定向交接单编号（H-x）"`
	ProjectID       string     `json:"project_id"`
	Status          string     `json:"status" enum:"pending,completed,expired,canceled" doc:"pending 待接班 / completed 已接班 / expired 已超时 / canceled 已取消"`
	RelaySeq        int        `json:"relay_seq" doc:"同一协作链的交班序号（#1 / #2 …）"`
	Reason          string     `json:"reason,omitempty" doc:"交班原因（如 context_warn / context_advise / context_limit / manual）"`
	SpawnMode       string     `json:"spawn_mode,omitempty" doc:"拉起方式：auto 自动拉起 / manual 手动接力"`
	From            CommsPeer  `json:"from" doc:"原会话（交出方）"`
	To              *CommsPeer `json:"to,omitempty" doc:"新会话（接班方）"`
	ToConvID        string     `json:"to_conv_id,omitempty" doc:"接班新会话的完整对话 ID"`
	ToShortID       string     `json:"to_short_id,omitempty" doc:"接班新会话的前 8 位短 ID（供 /resume 使用）"`
	ToTitle         string     `json:"to_title,omitempty" doc:"接班新会话标题（如「会话名 · 接班 #1」）"`
	ContextTokens   int        `json:"context_tokens" doc:"发起交班时的实测上下文 token 数"`
	ContextMax      int        `json:"context_max" doc:"上下文窗口上限（未知时为 0）"`
	Doing           string     `json:"doing,omitempty" doc:"做到一半的事"`
	Agreements      string     `json:"agreements,omitempty" doc:"口头约定"`
	Caveats         string     `json:"caveats,omitempty" doc:"注意事项"`
	Requirements    []string   `json:"requirements,omitempty" doc:"随交接单过户的关联需求编号"`
	KeepOnlineUntil *time.Time `json:"keep_online_until,omitempty" doc:"随交接单过户的锁定在线截止时间"`
	ResumeCmd       string     `json:"resume_cmd,omitempty" doc:"Antigravity 本窗口一键切换命令：/resume <8位短ID>"`
	ResumeFullCmd   string     `json:"resume_full_cmd,omitempty" doc:"Antigravity 另开窗口恢复命令：agy -r <完整ID>"`
	KeepWindowTip   bool       `json:"keep_window_tip,omitempty" doc:"是否需要提示「请勿关闭原终端窗口」（Antigravity 后台接力）"`
	CreatedAt       time.Time  `json:"created_at"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
}

func shortConvID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func convIDFromSessionKey(key string) string {
	if i := strings.IndexByte(key, ':'); i >= 0 && i+1 < len(key) {
		return key[i+1:]
	}
	return ""
}

func buildRelayTitle(base string, seq int) string {
	base = strings.TrimSpace(relayTitleSuffixRe.ReplaceAllString(strings.TrimSpace(base), ""))
	if base == "" {
		base = "会话"
	}
	if seq <= 0 {
		seq = 1
	}
	return fmt.Sprintf("%s · 接班 #%d", base, seq)
}

func (b *commsBuilder) peer(ctx context.Context, key, role, fallbackTool string) CommsPeer {
	p := CommsPeer{Key: key, Role: role}
	if x := b.session(ctx, key); x != nil {
		p.Title, p.Note, p.Tool, p.ToolKey, p.Ended = shownTitle(*x), x.Note, x.Harness(), knownToolKey(x.Tool, key), sessionOffline(*x)
		if p.Role == "" {
			p.Role = x.Role
		}
	} else {
		p.ToolKey = knownToolKey(fallbackTool, key)
		p.Ended = true
	}
	if p.Tool == "" && p.ToolKey != "" {
		p.Tool = (store.Session{Tool: p.ToolKey}).Harness()
	}
	return p
}

func (b *commsBuilder) buildRelay(ctx context.Context, r store.RelayHandoff) CommsRelay {
	fromPeer := b.peer(ctx, r.FromSession, r.FromRole, r.FromTool)
	if fromPeer.Title == "" {
		if r.FromName != "" {
			fromPeer.Title = r.FromName
		} else {
			fromPeer.Title = r.FromTitle
		}
	}
	if fromPeer.ToolKey == "" {
		fromPeer.ToolKey = knownToolKey(r.FromTool, r.FromSession)
	}
	if fromPeer.Tool == "" && fromPeer.ToolKey != "" {
		fromPeer.Tool = (store.Session{Tool: fromPeer.ToolKey}).Harness()
	}

	var toPeer *CommsPeer
	if r.ToSession != "" {
		tp := b.peer(ctx, r.ToSession, r.FromRole, r.ToTool)
		if tp.Title == "" && r.ToTitle != "" {
			tp.Title = r.ToTitle
		}
		if tp.ToolKey == "" {
			tp.ToolKey = knownToolKey(r.ToTool, r.ToSession)
		}
		if tp.Tool == "" && tp.ToolKey != "" {
			tp.Tool = (store.Session{Tool: tp.ToolKey}).Harness()
		}
		toPeer = &tp
	} else if r.ToTitle != "" || r.ToConvID != "" {
		tk := knownToolKey(r.ToTool, "")
		if tk == "" {
			tk = fromPeer.ToolKey
		}
		toPeer = &CommsPeer{
			Key:     r.ToSession,
			Role:    r.FromRole,
			Title:   r.ToTitle,
			ToolKey: tk,
			Tool:    (store.Session{Tool: tk}).Harness(),
		}
	}

	convID := strings.TrimSpace(r.ToConvID)
	if convID == "" && r.ToSession != "" {
		convID = convIDFromSessionKey(r.ToSession)
	}
	shortID := shortConvID(convID)
	toTool := knownToolKey(r.ToTool, r.ToSession)
	if toTool == "" {
		toTool = knownToolKey(r.FromTool, r.FromSession)
	}
	resumeCmd, resumeFullCmd, keepWindow := "", "", false
	if toTool == protocol.ToolAgy && convID != "" {
		resumeCmd = "/resume " + shortID
		resumeFullCmd = "agy -r " + convID
		keepWindow = knownToolKey(r.FromTool, r.FromSession) == protocol.ToolAgy
	}

	exp := r.ExpiresAt
	out := CommsRelay{
		Code:            r.Code,
		ProjectID:       r.ProjectID,
		Status:          r.Status,
		RelaySeq:        r.RelaySeq,
		Reason:          r.Reason,
		SpawnMode:       r.SpawnMode,
		From:            fromPeer,
		To:              toPeer,
		ToConvID:        convID,
		ToShortID:       shortID,
		ToTitle:         r.ToTitle,
		ContextTokens:   r.ContextTokens,
		ContextMax:      r.ContextMax,
		Doing:           r.Doing,
		Agreements:      r.Agreements,
		Caveats:         r.Caveats,
		Requirements:    r.Requirements,
		KeepOnlineUntil: r.KeepOnlineUntil,
		ResumeCmd:       resumeCmd,
		ResumeFullCmd:   resumeFullCmd,
		KeepWindowTip:   keepWindow,
		CreatedAt:       r.CreatedAt,
		CompletedAt:     r.CompletedAt,
	}
	if !exp.IsZero() {
		out.ExpiresAt = &exp
	}
	if out.Requirements == nil {
		out.Requirements = []string{}
	}
	return out
}

func (b *commsBuilder) buildRelays(ctx context.Context, list []store.RelayHandoff) []CommsRelay {
	out := make([]CommsRelay, 0, len(list))
	for _, r := range list {
		out = append(out, b.buildRelay(ctx, r))
	}
	return out
}

func (h *Hub) sessionRelays(ctx context.Context, key string) ([]CommsRelay, error) {
	list, err := h.store.RelaysOfSession(ctx, key)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	return h.newCommsBuilder().buildRelays(ctx, list), nil
}

type relayCreateIn struct {
	Body struct {
		SessionKey string `json:"session_key" minLength:"1"`
		Doing      string `json:"doing,omitempty" doc:"做到一半的事：需求编号、做到哪、分支 / worktree"`
		Agreements string `json:"agreements,omitempty" doc:"口头约定：对话里交代、尚未落成记录的约定"`
		Caveats    string `json:"caveats,omitempty" doc:"注意事项：坑、运行中的进程、别碰的东西"`
		Force      bool   `json:"force,omitempty" doc:"人工显式强制换班：跳过低于预警线的硬门禁与残留活跃子任务检查"`
		Reason     string `json:"reason,omitempty" doc:"换班原因说明（可省略，默认按实测上下文档位自动填写）"`
		TTLSeconds int    `json:"ttl_seconds,omitempty" minimum:"0" maximum:"3600" doc:"未接棒超时秒数，默认 180 秒（3 分钟）"`
	}
}

type relayCreateOut struct {
	Body struct {
		Handoff        store.RelayHandoff `json:"handoff"`
		Reused         bool               `json:"reused" doc:"同会话已有未过期的 pending 交接单，已幂等复用，不重复拉起新会话"`
		NextTitle      string             `json:"next_title" doc:"推荐给接班新会话设置的规范标题，如「会话名 · 接班 #1」"`
		Model          string             `json:"model,omitempty" doc:"原会话精确模型 ID（用于新会话继承）"`
		TakeoverCmd    string             `json:"takeover_cmd" doc:"新会话接班命令：ks takeover --handoff H-x"`
		TakeoverPrompt string             `json:"takeover_prompt" doc:"供 RelayDriver 投递给新会话的接班首条 prompt"`
		SkippedAgents  []string           `json:"skipped_agents,omitempty" doc:"使用 --force 强制跳过的残留/活跃子任务名"`
		Message        string             `json:"message"`
	}
}

type relaySpawnedIn struct {
	Code string `path:"code"`
	Body struct {
		SpawnMode string `json:"spawn_mode,omitempty" doc:"auto | manual"`
		ToConvID  string `json:"to_conv_id,omitempty"`
		ToTitle   string `json:"to_title,omitempty"`
		ToTool    string `json:"to_tool,omitempty"`
	}
}

type relayTakeoverIn struct {
	Code string `path:"code"`
	Body struct {
		SessionKey string `json:"session_key" minLength:"1"`
		ConvID     string `json:"conv_id,omitempty"`
		Title      string `json:"title,omitempty"`
		Tool       string `json:"tool,omitempty"`
	}
}

type relayTakeoverOut struct {
	Body struct {
		Handoff       store.RelayHandoff `json:"handoff"`
		AlreadyTaken  bool               `json:"already_taken"`
		Role          string             `json:"role"`
		Name          string             `json:"name,omitempty"`
		MovedPending  int                `json:"moved_pending"`
		LinkedReqs    int                `json:"linked_reqs"`
		KeepOnlineSet bool               `json:"keep_online_set"`
		NotifiedPeers int                `json:"notified_peers"`
		Prompt        string             `json:"prompt" doc:"完整接班指引（身份提示词、接手概览、交接三栏、过户清单与近期同伴消息摘要）"`
		Message       string             `json:"message"`
	}
}

type relayGetOut struct {
	Body struct {
		Relay CommsRelay `json:"relay"`
	}
}

func (h *Hub) registerRelayWeb(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "get-comms-relay", Method: http.MethodGet, Path: "/api/comms/relays/{code}", Tags: []string{"comms"},
		Summary: "按编号（H-x）读取定向换班交接单详情（R-426）"},
		func(ctx context.Context, in *struct {
			Code string `path:"code" doc:"交接单编号（如 H-1）或 ID"`
		}) (*relayGetOut, error) {
			r, err := h.store.GetRelayHandoff(ctx, in.Code)
			if err != nil {
				return nil, apiErr(err)
			}
			out := &relayGetOut{}
			out.Body.Relay = h.newCommsBuilder().buildRelay(ctx, r)
			return out, nil
		})
}

func (h *Hub) registerRelayAgent(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-relay-create", Method: http.MethodPost, Path: "/api/agent/relay", Tags: []string{"agent"},
		Summary: "发起自主换班定向交接单（H-x，R-426）：校验防早换班硬门禁、活跃子任务、同会话幂等与短时熔断"},
		func(ctx context.Context, in *relayCreateIn) (*relayCreateOut, error) {
			return h.createRelay(ctx, in)
		})

	huma.Register(api, huma.Operation{OperationID: "agent-relay-spawned", Method: http.MethodPost, Path: "/api/agent/relay/{code}/spawned", Tags: []string{"agent"},
		Summary: "回填 RelayDriver 自动拉起的新会话信息或 manual 降级标记（R-426）"},
		func(ctx context.Context, in *relaySpawnedIn) (*relayGetOut, error) {
			r, err := h.store.UpdateRelaySpawn(ctx, in.Code, in.Body.SpawnMode, in.Body.ToConvID, in.Body.ToTitle, in.Body.ToTool)
			if err != nil {
				return nil, apiErr(err)
			}
			h.sessionChanged(r.FromSession)
			h.broker.publish("sessions", "comms")
			out := &relayGetOut{}
			out.Body.Relay = h.newCommsBuilder().buildRelay(ctx, r)
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "agent-relay-takeover", Method: http.MethodPost, Path: "/api/agent/relay/{code}/takeover", Tags: []string{"agent"},
		Summary: "认领定向交接单（H-x）并完成事务原子过户、旧会话退场通知与同伴 fyi 通告（R-426）"},
		func(ctx context.Context, in *relayTakeoverIn) (*relayTakeoverOut, error) {
			return h.takeoverRelay(ctx, in)
		})

	huma.Register(api, huma.Operation{OperationID: "agent-relay-get", Method: http.MethodGet, Path: "/api/agent/relay/{code}", Tags: []string{"agent"},
		Summary: "查询定向交接单（H-x）当前状态（R-426）"},
		func(ctx context.Context, in *struct {
			Code string `path:"code"`
		}) (*relayGetOut, error) {
			r, err := h.store.GetRelayHandoff(ctx, in.Code)
			if err != nil {
				return nil, apiErr(err)
			}
			out := &relayGetOut{}
			out.Body.Relay = h.newCommsBuilder().buildRelay(ctx, r)
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "agent-relay-cancel", Method: http.MethodPost, Path: "/api/agent/relay/{code}/cancel", Tags: []string{"agent"},
		Summary: "取消尚未被接班的定向交接单（H-x，R-426）"},
		func(ctx context.Context, in *struct {
			Code string `path:"code"`
		}) (*relayGetOut, error) {
			r, err := h.store.CancelRelayHandoff(ctx, in.Code, time.Now().UTC())
			if err != nil {
				if err == store.ErrNotFound {
					return nil, apiErr(err)
				}
				return nil, huma.Error409Conflict(err.Error())
			}
			h.sessionChanged(r.FromSession)
			h.broker.publish("sessions", "comms")
			out := &relayGetOut{}
			out.Body.Relay = h.newCommsBuilder().buildRelay(ctx, r)
			return out, nil
		})
}

func (h *Hub) createRelay(ctx context.Context, in *relayCreateIn) (*relayCreateOut, error) {
	b := in.Body
	x, err := h.store.GetSession(ctx, b.SessionKey)
	if err != nil {
		return nil, apiErr(err)
	}
	if x.State == store.StateEnded || x.State == store.StateLost || x.DoneAt != nil {
		return nil, huma.Error409Conflict("当前会话已结束或不可用，无法发起换班交接")
	}
	if x.RetiredAt != nil {
		return nil, huma.Error409Conflict("当前会话已完成交接退场，不能重复发起换班")
	}

	now := time.Now().UTC()

	// 1. 并发幂等：先在原子事务内更新仍为 pending 且未过期的原单；若已过期/被取消/被接棒（ErrNotFound）则回落完整走一遍全部门禁后再建新单（R-427）
	if hd, err := h.store.UpdatePendingRelay(ctx, x.Key, clip(b.Doing), clip(b.Agreements), clip(b.Caveats), now); err == nil {
		h.sessionChanged(x.Key)
		h.broker.publish("sessions", "comms")
		return h.buildRelayCreateOut(x, hd, true, nil), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	if strings.TrimSpace(b.Doing+b.Agreements+b.Caveats) == "" {
		return nil, huma.Error400BadRequest("交接内容为空：请至少填写一栏——doing（做到一半的事）、agreements（口头约定）或 caveats（注意事项）")
	}

	// 2. 活跃子任务阻塞保护（全身份通用，避免子任务变成残留进程；--force 允许显式跳过以防幽灵子任务死锁，R-427）
	var skippedAgents []string
	if agents := liveAgents(x); len(agents) > 0 {
		if !b.Force {
			return nil, huma.Error409Conflict(fmt.Sprintf("当前会话仍有 %d 个运行中的子任务（%s），拒绝发起交班：请等待子任务返回结果后再执行 ks relay（若确认子任务已结束但状态残留，可加 --force 强制跳过）", len(agents), strings.Join(agents, "、")))
		}
		skippedAgents = agents
	}

	// 3. 防过早换班硬门禁（不信模型直觉，严格按 Hub 实测 context_tokens 校验，仅 --force 例外）
	settings, err := h.Settings(ctx)
	if err != nil {
		return nil, err
	}
	policy := settings.contextRelayFor(x.Tool)
	if !b.Force {
		if !policy.Enabled {
			return nil, huma.Error409Conflict(fmt.Sprintf("当前 Harness（%s）未开启上下文分级换班；如需人工显式触发请加 --force，或在「设置 → Harness」中开启", x.Tool))
		}
		if x.ContextTokens < policy.Warn {
			return nil, huma.Error409Conflict(fmt.Sprintf("未达到换班门槛（防早换班硬门禁拒绝）：当前实测上下文 %d token，低于 %s 预警线 %d token，请继续推进当前任务避免过早换班浪费缓存；人工显式触发才可使用 --force", x.ContextTokens, x.Tool, policy.Warn))
		}
	}

	// 4. 短时频次熔断保护（同一协作线 15 分钟内超限则熔断并告警用户）
	chainRoot, relaySeq, err := h.store.RelayChainInfo(ctx, x.Key)
	if err != nil {
		return nil, err
	}
	recentCount, err := h.store.CountRecentRelays(ctx, chainRoot, now.Add(-relayCircuitWindow))
	if err != nil {
		return nil, err
	}
	if recentCount >= relayCircuitMax {
		h.notifyRelayCircuitBreaker(ctx, x, recentCount)
		return nil, huma.Error429TooManyRequests(fmt.Sprintf("触发换班熔断保护：同一协作线 %d 分钟内已连续发起 %d 次换班（上限 %d 次），已暂停换班并告警用户，请排查是否存在异常循环", int(relayCircuitWindow.Minutes()), recentCount, relayCircuitMax))
	}

	// 5. 组装交接单快照
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		if b.Force {
			reason = "manual"
		} else {
			switch protocol.ContextTier(x.ContextTokens, policy) {
			case 3:
				reason = "context_limit"
			case 2:
				reason = "context_advise"
			case 1:
				reason = "context_warn"
			default:
				reason = "manual"
			}
		}
	}

	var reqCodes []string
	for _, r := range x.Requirements {
		if r.Status != store.ReqDone && r.Status != store.ReqShelved && r.Code != "" {
			reqCodes = append(reqCodes, r.Code)
		}
	}

	ttl := relayDefaultTTL
	if b.TTLSeconds > 0 {
		ttl = time.Duration(b.TTLSeconds) * time.Second
	}
	var keepUntil *time.Time
	if x.KeepOnlineActive(now) {
		ku := *x.KeepOnlineUntil
		keepUntil = &ku
	}

	hd, reused, err := h.store.CreateRelayHandoff(ctx, store.RelayHandoff{
		ProjectID:       x.ProjectID,
		FromSession:     x.Key,
		FromRole:        x.Role,
		FromName:        x.Name,
		FromNote:        x.Note,
		FromTitle:       shownTitle(x),
		FromTool:        x.Tool,
		FromModel:       x.Model,
		Cwd:             x.Cwd,
		Requirements:    reqCodes,
		KeepOnlineUntil: keepUntil,
		Doing:           clip(b.Doing),
		Agreements:      clip(b.Agreements),
		Caveats:         clip(b.Caveats),
		ContextTokens:   x.ContextTokens,
		ContextMax:      x.ContextMax,
		RelaySeq:        relaySeq,
		ChainRoot:       chainRoot,
		Reason:          reason,
		ExpiresAt:       now.Add(ttl),
	}, now)
	if err != nil {
		return nil, err
	}
	h.sessionChanged(x.Key)
	h.broker.publish("sessions", "comms")
	return h.buildRelayCreateOut(x, hd, reused, skippedAgents), nil
}

func (h *Hub) buildRelayCreateOut(x store.Session, hd store.RelayHandoff, reused bool, skippedAgents []string) *relayCreateOut {
	base := x.Name
	if base == "" {
		base = shownTitle(x)
	}
	nextTitle := buildRelayTitle(base, hd.RelaySeq)
	cmd := "ks takeover --handoff " + hd.Code
	takeoverPrompt := buildRelayTakeoverPrompt(hd, nextTitle, cmd)

	out := &relayCreateOut{}
	out.Body.Handoff = hd
	out.Body.Reused = reused
	out.Body.NextTitle = nextTitle
	out.Body.Model = x.Model
	out.Body.TakeoverCmd = cmd
	out.Body.TakeoverPrompt = takeoverPrompt
	out.Body.SkippedAgents = skippedAgents
	if reused {
		out.Body.Message = fmt.Sprintf("已有进行中的交接单 %s（复用原单，不重复拉起新会话）。请让当前会话保持在线，等待新会话执行 %s 确认接棒；若超时未接棒将自动失效，原会话继续保持在线。", hd.Code, cmd)
	} else {
		out.Body.Message = fmt.Sprintf("已创建定向交接单 %s（接班 #%d）。请让当前会话保持在线等待接棒确认，新会话执行 %s 接手后你会收到安全退场通知。", hd.Code, hd.RelaySeq, cmd)
	}
	if len(skippedAgents) > 0 {
		out.Body.Message += fmt.Sprintf("（注意：已通过 --force 强制跳过 %d 个残留/活跃子任务检查：%s，请确认它们已结束或无需回收结果。）", len(skippedAgents), strings.Join(skippedAgents, "、"))
	}
	return out
}

func buildRelayTakeoverPrompt(hd store.RelayHandoff, nextTitle, cmd string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "你是「%s」的接班会话（定向交接单 %s）。请立即执行以下命令完成接棒并读取完整交接上下文：\n\n", nextTitle, hd.Code)
	if cwd := strings.TrimSpace(hd.Cwd); cwd != "" {
		fmt.Fprintf(&b, "工作目录：`%s`\n\n", cwd)
	}
	fmt.Fprintf(&b, "```bash\n%s\n```\n\n", cmd)
	if knownToolKey(hd.FromTool, hd.FromSession) == protocol.ToolAgy || knownToolKey(hd.ToTool, "") == protocol.ToolAgy {
		b.WriteString("（Antigravity 提醒：如开启了终端沙箱，运行 `ks takeover`、`ks wait` 等连接本机 daemon 的命令请附带 `BypassSandbox=true`。）\n\n")
	}
	b.WriteString("接棒成功后：\n")
	b.WriteString("1. 仔细阅读命令输出中的身份说明、交接三栏（doing / agreements / caveats）以及近期与同伴的往来消息摘要；\n")
	b.WriteString("2. 顺着交接内容无缝继续推进工作；若当前无待立即执行的动作，按你的身份规则挂起 ks wait 待命。\n")
	return b.String()
}

func (h *Hub) takeoverRelay(ctx context.Context, in *relayTakeoverIn) (*relayTakeoverOut, error) {
	now := time.Now().UTC()
	newKey := strings.TrimSpace(in.Body.SessionKey)
	newSessBefore, err := h.store.GetSession(ctx, newKey)
	if err != nil {
		return nil, apiErr(err)
	}
	// 在原子过户迁移 pending_wake 之前先快照原会话近 24 小时互动同伴与近期往来消息，避免漏掉刚被过户的消息。
	var prePeers []string
	var preTells []store.Decision
	if preHD, gerr := h.store.GetRelayHandoff(ctx, in.Code); gerr == nil {
		if preHD.ProjectID != "" {
			prePeers, _ = h.store.RecentPeerKeys(ctx, preHD.ProjectID, preHD.FromSession, now.Add(-24*time.Hour))
		}
		preTells, _ = h.store.RecentPeerTells(ctx, preHD.FromSession, 5)
	}
	res, err := h.store.CompleteRelayHandoff(ctx, in.Code, newKey, strings.TrimSpace(in.Body.ConvID), strings.TrimSpace(in.Body.Title), strings.TrimSpace(in.Body.Tool), now)
	if err != nil {
		if err == store.ErrNotFound {
			return nil, apiErr(err)
		}
		return nil, huma.Error409Conflict(err.Error())
	}
	hd := res.Handoff
	newSess, err := h.store.GetSession(ctx, newKey)
	if err != nil {
		newSess = newSessBefore
	}
	oldSess, oldErr := h.store.GetSession(ctx, hd.FromSession)

	notifiedPeers := 0
	if !res.AlreadyTaken {
		// 主助理授权窗口随旧主助理卸下（与 setRole 一致）
		if hd.FromRole == roles.Aide {
			h.revokeGrantsOf(ctx, hd.FromSession, "原来的主助理已换班交接")
		}

		// 同步下发身份、锁定在线与待送达消息到双方所在设备
		devices := map[string]bool{newSess.DeviceID: true}
		if oldErr == nil && oldSess.DeviceID != "" {
			devices[oldSess.DeviceID] = true
		}
		for dev := range devices {
			if dev == "" {
				continue
			}
			h.pushRoles(ctx, dev)
			h.pushKeepOnline(ctx, dev)
			h.pushDecisions(ctx, dev)
		}

		// 唤醒旧会话安全退场（带 D-5068 新会话标题、短 ID、完整 ID、防误关提醒与 /resume 命令）
		convID := hd.ToConvID
		if convID == "" {
			convID = newSess.SessionID
		}
		shortID := shortConvID(convID)
		exitNote := relayOldSessionExitNote(hd, newSess, convID, shortID)
		if d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind:       store.KindRole,
			SessionKey: hd.FromSession,
			ProjectID:  hd.ProjectID,
			Question:   "交接单 " + hd.Code + " 已被接班",
			Answer:     exitNote,
		}); err == nil {
			h.decisionsChanged(ctx, d)
		} else {
			h.log.Warn("创建旧会话安全退场通知失败", "handoff", hd.Code, "err", err)
		}

		// 向近 24 小时互动过的在线同伴及本项目主调度 / 主助理发 fyi 只告知换班通告
		notifiedPeers = h.notifyRelayPeers(ctx, hd, oldSess, newSess, prePeers, now)

		h.sessionChanged(hd.FromSession)
		h.sessionChanged(newSess.Key)
		h.broker.publish("sessions", "decisions", "comms")
	}

	// 组装返回给新会话的完整接棒输出（含近期与同伴往来消息摘要）
	prompt := h.buildRelayTakeoverOutput(ctx, hd, newSess, res, preTells)
	out := &relayTakeoverOut{}
	out.Body.Handoff = hd
	out.Body.AlreadyTaken = res.AlreadyTaken
	out.Body.Role = newSess.Role
	out.Body.Name = newSess.Name
	out.Body.MovedPending = res.MovedPending
	out.Body.LinkedReqs = res.LinkedReqs
	out.Body.KeepOnlineSet = res.KeepOnlineSet
	out.Body.NotifiedPeers = notifiedPeers
	out.Body.Prompt = prompt
	if res.AlreadyTaken {
		out.Body.Message = fmt.Sprintf("交接单 %s 已由当前会话完成接班。", hd.Code)
	} else {
		out.Body.Message = fmt.Sprintf("已接手交接单 %s（接班 #%d），已过户身份/会话名/锁定在线/关联需求（%d 条）/待送达消息（%d 条），已通知旧会话退场并向 %d 位在线同伴发送 fyi 通告。",
			hd.Code, hd.RelaySeq, res.LinkedReqs, res.MovedPending, notifiedPeers)
	}
	return out, nil
}

// relayOldSessionExitNote 生成送给旧会话的安全退场通知（含 D-5068 防误关与 /resume 指引）。
func relayOldSessionExitNote(hd store.RelayHandoff, newSess store.Session, convID, shortID string) string {
	newTitle := hd.ToTitle
	if newTitle == "" {
		newTitle = shownTitle(newSess)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "交接单 %s 已由新会话「%s」（%s）成功接班。你的身份与锁定在线均已过户并解除，之后不要再挂 ks wait，纸鸢也不会再拦你结束本轮。\n",
		hd.Code, newTitle, newSess.Key)
	isAgy := knownToolKey(hd.FromTool, hd.FromSession) == protocol.ToolAgy || knownToolKey(hd.ToTool, newSess.Key) == protocol.ToolAgy
	if isAgy && convID != "" {
		b.WriteString("请在你的退场回复中醒目告知用户以下 3 点，防止误关终端窗口：\n")
		fmt.Fprintf(&b, "1. 已交班给新会话「%s」（短 ID：%s，完整 ID：%s）；\n", newTitle, shortID, convID)
		b.WriteString("2. 新会话正在当前 agy 进程后台接力运行，请勿关闭本终端窗口；\n")
		fmt.Fprintf(&b, "3. 直接在本窗口输入 `/resume %s` 即可一键切过去查看（如需另开窗口查看，可运行 `agy -r %s`）。\n", shortID, convID)
	} else {
		fmt.Fprintf(&b, "请在退场回复中简短告知用户：工作已由新会话「%s」（%s）接力继续，本会话现安全退场。\n", newTitle, newSess.Key)
	}
	return b.String()
}

func relayPeerReachable(px store.Session, projectID string) bool {
	return px.ProjectID == projectID &&
		!sessionOffline(px) &&
		px.RetiredAt == nil &&
		px.OfflineAt == nil &&
		px.StoppedAt == nil &&
		!px.Background
}

// notifyRelayPeers 向近 24 小时内与旧会话直接互动过的在线同伴及本项目主调度 / 主助理发 fyi 只告知换班通告。
// 严格跳过已退场/已下线/已停下/后台会话；若同伴已交班（RetiredAt != nil），经 ResolveRelayTarget 追踪到其最新在线接班会话后再去重发送（R-427）。
func (h *Hub) notifyRelayPeers(ctx context.Context, hd store.RelayHandoff, oldSess, newSess store.Session, prePeers []string, now time.Time) int {
	if hd.ProjectID == "" {
		return 0
	}
	cands := map[string]bool{}
	for _, k := range prePeers {
		cands[k] = true
	}
	if peers, err := h.store.RecentPeerKeys(ctx, hd.ProjectID, hd.FromSession, now.Add(-24*time.Hour)); err == nil {
		for _, k := range peers {
			cands[k] = true
		}
	}
	for _, role := range []string{roles.PM, roles.Aide} {
		if k := h.liveRole(ctx, hd.ProjectID, role); k != "" {
			cands[k] = true
		}
	}
	delete(cands, hd.FromSession)
	delete(cands, newSess.Key)
	if len(cands) == 0 {
		return 0
	}

	targets := map[string]bool{}
	for peerKey := range cands {
		if peerKey == "" || peerKey == hd.FromSession || peerKey == newSess.Key {
			continue
		}
		px, err := h.store.GetSession(ctx, peerKey)
		if err != nil {
			continue
		}
		if px.RetiredAt != nil {
			nextKey, rerr := h.store.ResolveRelayTarget(ctx, peerKey)
			if rerr != nil || nextKey == "" || nextKey == hd.FromSession || nextKey == newSess.Key {
				continue
			}
			px, err = h.store.GetSession(ctx, nextKey)
			if err != nil {
				continue
			}
			peerKey = nextKey
		}
		if !relayPeerReachable(px, hd.ProjectID) {
			continue
		}
		targets[peerKey] = true
	}
	if len(targets) == 0 {
		return 0
	}
	ordered := make([]string, 0, len(targets))
	for k := range targets {
		ordered = append(ordered, k)
	}
	sort.Strings(ordered)

	oldName := hd.FromName
	if oldName == "" {
		oldName = hd.FromTitle
	}
	if oldName == "" {
		oldName = oldSess.DisplayName()
	}
	doingBrief := oneLineClip(hd.Doing, 80)
	if doingBrief == "" {
		doingBrief = "继续推进当前任务"
	}
	reasonDesc := relayReasonText(hd.Reason, hd.ContextTokens)
	body := fmt.Sprintf("换班通告（%s · 接班 #%d，只告知）：「%s」（%s）因%s已交班给新会话 %s，当前正在推进：%s。后续消息发往旧会话键也会自动重定向到新会话；不必回复。",
		hd.Code, hd.RelaySeq, oldName, hd.FromSession, reasonDesc, newSess.Key, doingBrief)

	sent := 0
	for _, peerKey := range ordered {
		d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind:       store.KindTell,
			ProjectID:  hd.ProjectID,
			SessionKey: peerKey,
			AssignedBy: newSess.Key,
			FromRole:   newSess.Role,
			Question:   store.QuietTellQuestion,
			Answer:     body,
			FYI:        true,
		})
		if err != nil {
			h.log.Warn("发送同伴换班 fyi 通告失败", "peer", peerKey, "err", err)
			continue
		}
		h.decisionsChanged(ctx, d)
		sent++
	}
	return sent
}

func relayReasonText(reason string, tokens int) string {
	tok := ""
	if tokens > 0 {
		tok = fmt.Sprintf("（约 %.1f 万 token）", float64(tokens)/10000)
	}
	switch reason {
	case "context_limit":
		return "上下文达到上限" + tok
	case "context_advise":
		return "上下文达到建议线" + tok
	case "context_warn":
		return "上下文达到预警线" + tok
	case "manual":
		return "手动触发换班" + tok
	default:
		if reason != "" {
			return reason + tok
		}
		return "上下文换班" + tok
	}
}

func (h *Hub) buildRelayTakeoverOutput(ctx context.Context, hd store.RelayHandoff, newSess store.Session, res store.RelayTransferResult, preTells []store.Decision) string {
	var b strings.Builder
	if newSess.Role != "" {
		b.WriteString(h.rolePromptFor(ctx, newSess.Role))
		if roles.Member(newSess.Role) {
			b.WriteString(h.roleNotes(ctx, newSess.Key))
			b.WriteString(h.overview(ctx, newSess, newSess.Role, overviewHead, gitWaitQuick))
		}
	}

	fmt.Fprintf(&b, "\n## 定向交接单 %s（接班 #%d，来自 %s）\n\n", hd.Code, hd.RelaySeq, hd.FromSession)
	if hd.FromName != "" {
		fmt.Fprintf(&b, "- 已承接会话名：「%s」", hd.FromName)
		if hd.FromNote != "" {
			fmt.Fprintf(&b, "（%s）", hd.FromNote)
		}
		b.WriteByte('\n')
	}
	if newSess.Role != "" {
		fmt.Fprintf(&b, "- 已承接身份：%s\n", roles.Display(newSess.Role))
	}
	if res.KeepOnlineSet && newSess.KeepOnlineUntil != nil {
		fmt.Fprintf(&b, "- 已承接锁定在线至：%s\n", newSess.KeepOnlineUntil.Local().Format("01-02 15:04"))
	}
	if len(hd.Requirements) > 0 {
		fmt.Fprintf(&b, "- 已承接关联需求：%s\n", strings.Join(hd.Requirements, "、"))
	}
	if res.MovedPending > 0 {
		fmt.Fprintf(&b, "- 换班间隙发给旧会话的 %d 条待送达消息已转交给你，稍后随下一轮或 ks wait 送达。\n", res.MovedPending)
	}
	b.WriteByte('\n')

	for _, sec := range []struct{ k, v string }{
		{"做到一半的事（doing）", hd.Doing},
		{"口头约定（agreements）", hd.Agreements},
		{"注意事项（caveats）", hd.Caveats},
	} {
		if strings.TrimSpace(sec.v) != "" {
			fmt.Fprintf(&b, "### %s\n%s\n\n", sec.k, strings.TrimSpace(sec.v))
		}
	}

	// 附带近期与同伴的最后几条往来消息摘要
	recent := preTells
	if len(recent) == 0 {
		recent, _ = h.store.RecentPeerTells(ctx, hd.FromSession, 5)
	}
	if len(recent) > 0 {
		b.WriteString("### 近期与同伴往来消息摘要\n")
		for _, m := range recent {
			dir := "收到"
			if m.AssignedBy == hd.FromSession {
				dir = "发出"
			}
			fmt.Fprintf(&b, "- [%s %s %s] %s\n", m.CreatedAt.Local().Format("01-02 15:04"), m.Code, dir, oneLineClip(m.Answer, 140))
		}
		b.WriteByte('\n')
	}

	b.WriteString("旧会话已收到安全退场通知。请立即顺着上述交接单继续推进工作。\n")
	return b.String()
}

// notifyRelayCircuitBreaker 在触发 15 分钟频次熔断时向用户推送告警。
func (h *Hub) notifyRelayCircuitBreaker(ctx context.Context, x store.Session, count int) {
	h.log.Warn("触发上下文自主换班频次熔断", "session", x.Key, "count", count)
	title := fmt.Sprintf("换班熔断告警「%s」", x.ProjectName)
	body := fmt.Sprintf("会话「%s」在 %d 分钟内已连续换班 %d 次，已暂停自动换班，请检查是否存在异常循环。", shownTitle(x), int(relayCircuitWindow.Minutes()), count)
	h.sendPush(ctx, notify.Message{Title: title, Body: body}, "/comms", "")
}

// expireRelays 扫描并失效超时未接棒的 pending 交接单，通知旧会话继续保持在线防断档。
func (h *Hub) expireRelays(ctx context.Context, now time.Time) int {
	expired, err := h.store.ExpirePendingRelays(ctx, now)
	if err != nil {
		h.log.Warn("检查超时交接单失败", "err", err)
		return 0
	}
	if len(expired) == 0 {
		return 0
	}
	for _, hd := range expired {
		note := fmt.Sprintf("交接单 %s 超过 %d 分钟未被新会话接班，已自动失效。你的身份与锁定在线未受影响，请继续保持在线推进或稍后重试 ks relay。", hd.Code, int(max(hd.ExpiresAt.Sub(hd.CreatedAt).Minutes(), 1)))
		if d, err := h.store.CreateDecision(ctx, store.Decision{
			Kind:       store.KindRole,
			SessionKey: hd.FromSession,
			ProjectID:  hd.ProjectID,
			Question:   "交接单 " + hd.Code + " 已超时失效",
			Answer:     note,
		}); err == nil {
			h.decisionsChanged(ctx, d)
		}
		h.sessionChanged(hd.FromSession)
	}
	h.broker.publish("sessions", "comms")
	return len(expired)
}

func (h *Hub) relayWatch(ctx context.Context) {
	t := time.NewTicker(relayWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			h.expireRelays(ctx, now)
		}
	}
}

// handleDeviceContextSync 供本机 daemon 在 ks relay 前同步确认写入实测上下文占用，消除异步 WS 竞态误拒（R-427）。
// 仅挂在 /api/device/context（设备令牌鉴权，不经 daemon /agent/ 代理暴露给模型）。
func (h *Hub) handleDeviceContextSync(w http.ResponseWriter, r *http.Request) {
	var sc protocol.SessionContext
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&sc); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	sc.Key = strings.TrimSpace(sc.Key)
	if sc.Key == "" || sc.Used <= 0 {
		http.Error(w, "missing session key or used tokens", http.StatusBadRequest)
		return
	}
	changed, err := h.store.UpdateSessionContext(r.Context(), sc.Key, sc.Used, sc.Max, sc.Model)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if changed {
		h.sessionChanged(sc.Key)
		h.broker.publish("sessions")
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"changed": changed,
	})
}
