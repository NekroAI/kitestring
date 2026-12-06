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

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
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
	relayDefaultTTL       = 3 * time.Minute
	relayCircuitWindow    = 15 * time.Minute
	relayCircuitMax       = 3
	relayWatchEvery       = 15 * time.Second
	relayAuthDefaultTTL   = 30 * time.Minute
	relayAuthMaxMinutes   = 240
	relayUserInputGuard   = 10 * time.Minute
	relayWakeWait         = 12 * time.Second
	relayExemptMaxMinutes = 7 * 24 * 60
	relayExemptDefMinutes = 240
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

// CommsRelay 是通讯页时间线、右侧交班抽屉与会话详情共用的定向交班与换班/交接/停下指令统一视图（R-426、R-437、R-438 与 R-244 统一模型）。
type CommsRelay struct {
	Code            string     `json:"code" doc:"定向交接单编号（H-x）或统一指令编号（RA-x）"`
	DirectiveKind   string     `json:"directive_kind,omitempty" enum:"handoff,relay,role_handoff,stop" doc:"记录类别：handoff 定向交接单 / relay 换班指令 / role_handoff 交接指令 / stop 停下指令"`
	ProjectID       string     `json:"project_id"`
	ProjectName     string     `json:"project_name,omitempty"`
	Status          string     `json:"status" enum:"pending,completed,expired,canceled,confirm_pending,active,deferred,rejected,revoked" doc:"交班或指令状态"`
	RelaySeq        int        `json:"relay_seq" doc:"同一协作链的交班序号（#1 / #2 …）；指令未生成交接单时为 0"`
	Reason          string     `json:"reason,omitempty" doc:"交班原因（如 context_warn / context_advise / context_limit / card_boundary / authorized / manual）"`
	Fresh           bool       `json:"fresh,omitempty" doc:"是否为 --fresh 干净换班（无文字总结，仅带身份、结构化状态与新任务）"`
	Task            string     `json:"task,omitempty" doc:"干净换班附带的新任务"`
	AuthCode        string     `json:"auth_code,omitempty" doc:"换班指令 / 授权单号（RA-x）"`
	IssuerKey       string     `json:"issuer_key,omitempty" doc:"指令发起会话键（主调度发起时填写）"`
	AuthorizedBy    string     `json:"authorized_by,omitempty" doc:"换班指令发起人（会话名或「你」）"`
	AuthRole        string     `json:"auth_role,omitempty" doc:"换班指令发起人身份（pm / user）"`
	AuthReason      string     `json:"auth_reason,omitempty" doc:"换班指令理由"`
	DeferReason     string     `json:"defer_reason,omitempty" doc:"目标会话延后执行换班指令的理由（R-438）"`
	DeferredAt      *time.Time `json:"deferred_at,omitempty" doc:"目标会话延后执行的时间"`
	TimeoutOutcome  string     `json:"timeout_outcome,omitempty" doc:"超时未执行后的兜底落点：pm_notified 已回报主调度 / user_inbox 已转入用户待处理"`
	ConfirmCode     string     `json:"confirm_code,omitempty" doc:"关联的网页待处理决策编号（D-x：防打断确认或超时兜底）"`
	RejectReason    string     `json:"reject_reason,omitempty" doc:"防打断确认被拒绝时的附言"`
	SpawnMode       string     `json:"spawn_mode,omitempty" doc:"拉起方式：auto 自动拉起 / headless 自动拉起且在后台进程运行（R-626）/ manual 手动接力"`
	From            CommsPeer  `json:"from" doc:"原会话（交出方 / 指令目标会话）"`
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
	// R-626：headless 拉起的新会话在独立后台进程里，原窗口 /resume 会和它互相覆盖记录，不给切换指引（网页另写接手说明）。
	if toTool == protocol.ToolAgy && convID != "" && r.SpawnMode != store.RelaySpawnHeadless {
		resumeCmd = "/resume " + shortID
		resumeFullCmd = "agy -r " + convID
		keepWindow = knownToolKey(r.FromTool, r.FromSession) == protocol.ToolAgy
	}

	issuerKey := ""
	authBy := r.AuthorizedBy
	if r.AuthRole == "user" {
		authBy = "你"
	} else if authBy != "" {
		issuerKey = authBy
		if ax := b.session(ctx, authBy); ax != nil {
			if t := shownTitle(*ax); t != "" {
				authBy = t
			} else {
				authBy = ax.DisplayName()
			}
		}
	}

	exp := r.ExpiresAt
	out := CommsRelay{
		Code:            r.Code,
		DirectiveKind:   "handoff",
		ProjectID:       r.ProjectID,
		ProjectName:     b.projectName(ctx, r.ProjectID),
		Status:          r.Status,
		RelaySeq:        r.RelaySeq,
		Reason:          r.Reason,
		Fresh:           r.Fresh,
		Task:            r.Task,
		AuthCode:        r.AuthCode,
		IssuerKey:       issuerKey,
		AuthorizedBy:    authBy,
		AuthRole:        r.AuthRole,
		AuthReason:      r.AuthReason,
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

func (b *commsBuilder) resolveDecisionCode(ctx context.Context, id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if code, ok := b.replies[id]; ok {
		return code
	}
	if m, err := b.h.store.DecisionCodes(ctx, []string{id}); err == nil {
		if code := m[id]; code != "" {
			b.replies[id] = code
			return code
		}
	}
	return ""
}

// buildRelayAuth 把统一指令记录（RA-x，含换班/交接/停下）转换为通讯页与会话详情共用的 CommsRelay 视图（R-438 / R-244）。
func (b *commsBuilder) buildRelayAuth(ctx context.Context, a store.RelayAuth) CommsRelay {
	targetPeer := b.peer(ctx, a.TargetSession, "", "")
	issuerKey := ""
	authBy := "你"
	authRole := a.IssuerRole
	if authRole == "" {
		authRole = a.IssuerKind
	}
	if a.IssuerKind != "user" {
		issuerKey = a.IssuerSession
		authBy = a.IssuerSession
		if ax := b.session(ctx, a.IssuerSession); ax != nil {
			if t := shownTitle(*ax); t != "" {
				authBy = t
			} else {
				authBy = ax.DisplayName()
			}
		}
	}
	dirKind := "relay"
	switch a.Kind {
	case store.RelayDirectiveHandoff:
		dirKind = "role_handoff"
	case store.RelayDirectiveStop:
		dirKind = "stop"
	}
	status := a.Status
	if status == store.RelayAuthUsed {
		status = store.RelayCompleted
	}
	reason := ""
	if dirKind == "relay" {
		if a.Fresh {
			reason = "card_boundary"
		} else {
			reason = "authorized"
		}
	}
	confirmID := a.ConfirmDecisionID
	if confirmID == "" && a.TimeoutOutcome == store.RelayTimeoutUserInbox {
		confirmID = a.TimeoutDecisionID
	}
	confirmCode := b.resolveDecisionCode(ctx, confirmID)
	exp := a.ExpiresAt
	out := CommsRelay{
		Code:           a.Code,
		DirectiveKind:  dirKind,
		ProjectID:      a.ProjectID,
		ProjectName:    b.projectName(ctx, a.ProjectID),
		Status:         status,
		Reason:         reason,
		Fresh:          a.Fresh,
		Task:           a.Task,
		AuthCode:       a.Code,
		IssuerKey:      issuerKey,
		AuthorizedBy:   authBy,
		AuthRole:       authRole,
		AuthReason:     a.Reason,
		DeferReason:    a.DeferReason,
		DeferredAt:     a.DeferredAt,
		TimeoutOutcome: a.TimeoutOutcome,
		ConfirmCode:    confirmCode,
		RejectReason:   a.RejectReason,
		From:           targetPeer,
		Requirements:   []string{},
		CreatedAt:      a.CreatedAt,
		CompletedAt:    a.UsedAt,
	}
	if dirKind == "relay" && !exp.IsZero() {
		out.ExpiresAt = &exp
	}
	return out
}

// buildRelaysWithDirectives 合并定向交接单（H-x）与统一指令记录（RA-x），对已生成交接单的 RA-x 自动去重（R-438 / R-244）。
func (b *commsBuilder) buildRelaysWithDirectives(ctx context.Context, handoffs []store.RelayHandoff, auths []store.RelayAuth) []CommsRelay {
	out := b.buildRelays(ctx, handoffs)
	seenAuth := map[string]bool{}
	for _, r := range handoffs {
		if r.AuthCode != "" {
			seenAuth[r.AuthCode] = true
		}
	}
	for _, a := range auths {
		if seenAuth[a.Code] {
			continue
		}
		out = append(out, b.buildRelayAuth(ctx, a))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

func (h *Hub) sessionRelays(ctx context.Context, key string) ([]CommsRelay, error) {
	list, err := h.store.RelaysOfSession(ctx, key)
	if err != nil {
		return nil, err
	}
	auths, err := h.store.RelayAuthsOfSession(ctx, key, 10)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 && len(auths) == 0 {
		return nil, nil
	}
	return h.newCommsBuilder().buildRelaysWithDirectives(ctx, list, auths), nil
}

type relayCreateIn struct {
	Body struct {
		SessionKey      string `json:"session_key" minLength:"1"`
		Doing           string `json:"doing,omitempty" doc:"做到一半的事：需求编号、做到哪、分支 / worktree"`
		Agreements      string `json:"agreements,omitempty" doc:"口头约定：对话里交代、尚未落成记录的约定"`
		Caveats         string `json:"caveats,omitempty" doc:"注意事项：坑、运行中的进程、别碰的东西"`
		Fresh           bool   `json:"fresh,omitempty" doc:"无总结干净换班（R-437）：跳过三栏总结与近期同伴消息，要求 doing 为空且工作区干净"`
		Task            string `json:"task,omitempty" doc:"干净换班附带的新任务（可选）"`
		Auth            string `json:"auth,omitempty" doc:"主调度或网页签发的换班授权单号（RA-x）；带有效授权且满足卡边界条件时免过防早换班预警线门禁"`
		GitClean        *bool  `json:"git_clean,omitempty" doc:"本地实时 git status --porcelain 检测结果（true=干净或非 git 目录，false=有未提交改动）"`
		GitDirtySummary string `json:"git_dirty_summary,omitempty" doc:"存在未提交改动时的摘要说明"`
		Force           bool   `json:"force,omitempty" doc:"人工显式强制换班：跳过低于预警线的硬门禁、未提交改动与残留活跃子任务检查"`
		Reason          string `json:"reason,omitempty" doc:"换班原因说明（可省略，默认按卡边界或实测上下文档位自动填写）"`
		TTLSeconds      int    `json:"ttl_seconds,omitempty" minimum:"0" maximum:"3600" doc:"未接棒超时秒数，默认 180 秒（3 分钟）"`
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
		SpawnMode string `json:"spawn_mode,omitempty" doc:"auto | headless | manual"`
		ToConvID  string `json:"to_conv_id,omitempty"`
		ToTitle   string `json:"to_title,omitempty"`
		ToTool    string `json:"to_tool,omitempty"`
	}
}

type relayTakeoverIn struct {
	Code string `path:"code"`
	Body struct {
		SessionKey    string `json:"session_key" minLength:"1"`
		ConvID        string `json:"conv_id,omitempty"`
		Title         string `json:"title,omitempty"`
		Tool          string `json:"tool,omitempty"`
		CallerSession string `json:"caller_session,omitempty"`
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
		StandbyHint   bool               `json:"standby_hint,omitempty" doc:"无身份会话在无新任务的 --fresh 接棒后，提示本机 daemon 首轮轻量提醒挂起 ks wait"`
		Prompt        string             `json:"prompt" doc:"完整接班指引（普通换班含三栏与同伴摘要；--fresh 仅含身份提示词、纸鸢结构化状态与附带新任务）"`
		Message       string             `json:"message"`
	}
}

type relayGetOut struct {
	Body struct {
		Relay CommsRelay `json:"relay"`
	}
}

type relayAuthOut struct {
	Body struct {
		Auth          store.RelayAuth `json:"auth"`
		Command       string          `json:"command" doc:"供目标会话执行的换班命令"`
		Delivered     bool            `json:"delivered,omitempty" doc:"是否已通过下行通道立即下发或已唤醒目标会话"`
		Woken         bool            `json:"woken,omitempty" doc:"目标空闲会话是否已通过唤醒机制拉起执行（R-470）"`
		Undeliverable bool            `json:"undeliverable,omitempty" doc:"目标会话空闲未挂 ks wait 且无法唤醒，已转入用户待处理（R-470）"`
		InboxCode     string          `json:"inbox_code,omitempty" doc:"无法送达时转入网页「待处理」的决策编号（D-x，R-470）"`
		NeedsConfirm  bool            `json:"needs_confirm,omitempty" doc:"目标会话近 10 分钟内有用户亲手输入，已转入网页「待处理」待确认"`
		ConfirmCode   string          `json:"confirm_code,omitempty" doc:"防打断保护生成的待确认决策编号（D-x）"`
		Message       string          `json:"message"`
	}
}

type relayDeferOut struct {
	Body struct {
		Auth    store.RelayAuth `json:"auth"`
		Message string          `json:"message"`
	}
}

type relayExemptOut struct {
	Body struct {
		Session           store.Session `json:"session"`
		RelayExemptUntil  *time.Time    `json:"relay_exempt_until,omitempty" doc:"长任务豁免截止时间；取消豁免后为空"`
		RelayExemptReason string        `json:"relay_exempt_reason,omitempty" doc:"长任务豁免理由"`
		RelayExemptBy     string        `json:"relay_exempt_by,omitempty" doc:"长任务豁免批准人"`
	}
}

func (h *Hub) registerRelayWeb(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "get-comms-relay", Method: http.MethodGet, Path: "/api/comms/relays/{code}", Tags: []string{"comms"},
		Summary: "按编号（H-x 或 RA-x）读取定向换班交接单或统一换班/交接/停下指令详情（R-426 / R-438）"},
		func(ctx context.Context, in *struct {
			Code string `path:"code" doc:"交接单编号（如 H-1）、指令编号（如 RA-1）或 ID"`
		}) (*relayGetOut, error) {
			code := strings.TrimSpace(in.Code)
			b := h.newCommsBuilder()
			out := &relayGetOut{}
			if strings.HasPrefix(strings.ToUpper(code), "RA-") {
				a, err := h.store.GetRelayAuth(ctx, code)
				if err != nil {
					return nil, apiErr(err)
				}
				if strings.HasPrefix(strings.ToUpper(a.HandoffCode), "H-") {
					if r, herr := h.store.GetRelayHandoff(ctx, a.HandoffCode); herr == nil {
						out.Body.Relay = b.buildRelay(ctx, r)
						return out, nil
					}
				}
				out.Body.Relay = b.buildRelayAuth(ctx, a)
				return out, nil
			}
			r, err := h.store.GetRelayHandoff(ctx, code)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					if a, aerr := h.store.GetRelayAuth(ctx, code); aerr == nil {
						out.Body.Relay = b.buildRelayAuth(ctx, a)
						return out, nil
					}
				}
				return nil, apiErr(err)
			}
			out.Body.Relay = b.buildRelay(ctx, r)
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "relay-exempt-session", Method: http.MethodPost, Path: "/api/sessions/{key}/relay-exempt", Tags: []string{"sessions"},
		Summary: "设置、续期或取消会话的长任务换班豁免（R-437 / D-5932）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Minutes int    `json:"minutes,omitempty" doc:"豁免或顺延的时长（分钟），默认 240（4 小时），上限 7 天"`
				Extend  bool   `json:"extend,omitempty" doc:"为真且当前未过期时，在当前截止时间基础上顺延"`
				Reason  string `json:"reason,omitempty" doc:"长任务豁免理由（可选）"`
				Clear   bool   `json:"clear,omitempty" doc:"为真时取消长任务豁免"`
			}
		}) (*relayExemptOut, error) {
			return h.setRelayExempt(ctx, in.Key, in.Body.Minutes, in.Body.Extend, in.Body.Reason, "user", in.Body.Clear, false)
		})

	huma.Register(api, huma.Operation{OperationID: "session-relay-auth", Method: http.MethodPost, Path: "/api/sessions/{key}/relay-auth", Tags: []string{"sessions"},
		Summary: "在无主调度项目由用户在网页发起卡边界干净换班授权（R-437，与 R-244 共用下行通道）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Fresh      *bool  `json:"fresh,omitempty" doc:"是否授权干净换班（默认 true）"`
				Task       string `json:"task,omitempty" doc:"可选附带给新会话的新任务"`
				Reason     string `json:"reason,omitempty" doc:"换班理由（可选）"`
				TTLMinutes int    `json:"ttl_minutes,omitempty" minimum:"0" maximum:"240" doc:"授权有效分钟数，默认 30 分钟"`
			}
		}) (*relayAuthOut, error) {
			fresh := true
			if in.Body.Fresh != nil {
				fresh = *in.Body.Fresh
			}
			return h.issueRelayAuthWeb(ctx, in.Key, fresh, in.Body.Task, in.Body.Reason, in.Body.TTLMinutes)
		})
}

func (h *Hub) registerRelayAgent(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-relay-create", Method: http.MethodPost, Path: "/api/agent/relay", Tags: []string{"agent"},
		Summary: "发起自主换班定向交接单（H-x，R-426 / R-437）：支持 --fresh 干净换班、卡边界授权门禁、活跃子任务、同会话幂等与短时熔断"},
		func(ctx context.Context, in *relayCreateIn) (*relayCreateOut, error) {
			return h.createRelay(ctx, in)
		})

	huma.Register(api, huma.Operation{OperationID: "agent-relay-auth", Method: http.MethodPost, Path: "/api/agent/relay/auth", Tags: []string{"agent"},
		Summary: "由主调度向同项目在线会话（含轻接入与无身份）下发带授权的换班指令（RA-x，R-437 / R-438 共用）"},
		func(ctx context.Context, in *struct {
			Body struct {
				SessionKey    string `json:"session_key" minLength:"1" doc:"发起授权的主调度会话键"`
				TargetSession string `json:"target_session" minLength:"1" doc:"被授权换班的目标会话键或会话名"`
				Fresh         *bool  `json:"fresh,omitempty" doc:"是否授权 --fresh 干净换班（默认 true）；false 表示普通换班"`
				Task          string `json:"task,omitempty" doc:"可选附带给新会话的新任务"`
				Reason        string `json:"reason,omitempty" doc:"换班指令理由（如 R-437 验收通过）"`
				TTLMinutes    int    `json:"ttl_minutes,omitempty" minimum:"0" maximum:"240" doc:"指令/授权有效分钟数，默认 30 分钟；超时未执行将回报主调度或进待处理"`
			}
		}) (*relayAuthOut, error) {
			fresh := true
			if in.Body.Fresh != nil {
				fresh = *in.Body.Fresh
			}
			return h.issueRelayAuthPM(ctx, in.Body.SessionKey, in.Body.TargetSession, fresh, in.Body.Task, in.Body.Reason, in.Body.TTLMinutes)
		})

	huma.Register(api, huma.Operation{OperationID: "agent-relay-defer", Method: http.MethodPost, Path: "/api/agent/relay/defer", Tags: []string{"agent"},
		Summary: "目标会话正在执行长任务时延后换班指令并立即告知发起方（R-438）"},
		func(ctx context.Context, in *struct {
			Body struct {
				SessionKey string `json:"session_key" minLength:"1" doc:"目标会话键"`
				Auth       string `json:"auth,omitempty" doc:"换班指令编号（RA-x）；留空时自动匹配本会话最新一条待执行换班指令"`
				Reason     string `json:"reason" minLength:"1" doc:"延后执行的理由（如正在执行长任务构建/迁移）"`
			}
		}) (*relayDeferOut, error) {
			return h.deferRelayAuth(ctx, in.Body.SessionKey, in.Body.Auth, in.Body.Reason)
		})

	huma.Register(api, huma.Operation{OperationID: "agent-relay-exempt", Method: http.MethodPost, Path: "/api/agent/relay/exempt", Tags: []string{"agent"},
		Summary: "由主调度批准或取消同项目会话的长任务换班豁免（R-437 / D-5932）"},
		func(ctx context.Context, in *struct {
			Body struct {
				SessionKey    string `json:"session_key" minLength:"1" doc:"批准人（主调度）会话键"`
				TargetSession string `json:"target_session" minLength:"1" doc:"目标会话键或会话名"`
				Minutes       int    `json:"minutes,omitempty" doc:"豁免或顺延的时长（分钟），默认 240（4 小时）"`
				Extend        bool   `json:"extend,omitempty" doc:"为真且未过期时顺延"`
				Reason        string `json:"reason,omitempty" doc:"长任务豁免理由"`
				Clear         bool   `json:"clear,omitempty" doc:"为真时取消长任务豁免"`
			}
		}) (*relayExemptOut, error) {
			return h.setRelayExemptPM(ctx, in.Body.SessionKey, in.Body.TargetSession, in.Body.Minutes, in.Body.Extend, in.Body.Reason, in.Body.Clear)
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
	if err := checkFieldLimits("换班交接",
		checkHandoffField("做到一半的事（doing）", b.Doing),
		checkHandoffField("口头约定（agreements）", b.Agreements),
		checkHandoffField("注意事项（caveats）", b.Caveats),
		checkHandoffField("新任务说明（task）", b.Task),
	); err != nil {
		return nil, err
	}
	taskText := strings.TrimSpace(b.Task)

	// --fresh 前置基本校验：doing 必须为空，且 git 工作区须干净（除非 --force 逃生口）
	gitDirty := false
	if b.GitClean != nil {
		gitDirty = !*b.GitClean
	} else if x.Dirty > 0 {
		gitDirty = true
	}
	if b.Fresh {
		if strings.TrimSpace(b.Doing) != "" {
			return nil, huma.Error400BadRequest("--fresh 干净换班要求 doing 为空（当前任务须已收尾）；如仍有做到一半的工作，请改用普通换班：ks relay --doing \"…\"")
		}
		if gitDirty && !b.Force {
			detail := strings.TrimSpace(b.GitDirtySummary)
			if detail != "" {
				return nil, huma.Error409Conflict(fmt.Sprintf("工作区存在未提交改动（%s），拒绝 --fresh 干净换班：请先提交或清理改动，或改用普通换班（ks relay --doing \"…\"）；若确认无需交接可加 --force 强制跳过", detail))
			}
			return nil, huma.Error409Conflict("工作区存在未提交改动，拒绝 --fresh 干净换班：请先提交或清理改动，或改用普通换班（ks relay --doing \"…\"）；若确认无需交接可加 --force 强制跳过")
		}
	}

	// 1. 并发幂等：先在原子事务内更新仍为 pending 且未过期的原单；若已过期/被取消/被接棒（ErrNotFound）则回落完整走一遍全部门禁后再建新单（R-427）
	if hd, err := h.store.UpdatePendingRelay(ctx, x.Key, strings.TrimSpace(b.Doing), strings.TrimSpace(b.Agreements), strings.TrimSpace(b.Caveats), taskText, now); err == nil {
		h.sessionChanged(x.Key)
		h.broker.publish("sessions", "comms")
		return h.buildRelayCreateOut(x, hd, true, nil), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	if !b.Fresh && strings.TrimSpace(b.Doing+b.Agreements+b.Caveats) == "" {
		return nil, huma.Error400BadRequest("交接内容为空：请至少填写一栏——doing（做到一半的事）、agreements（口头约定）或 caveats（注意事项）；若已完成单卡并需干净换班请使用 --fresh")
	}

	// 2. 校验换班授权（如传入 --auth RA-x，供卡边界 / 主调度下发换班免门禁，R-437 / R-438 / D-6015）
	var auth *store.RelayAuth
	if authRef := strings.TrimSpace(b.Auth); authRef != "" {
		a, aerr := h.store.GetRelayAuth(ctx, authRef)
		if aerr != nil {
			if errors.Is(aerr, store.ErrNotFound) {
				return nil, huma.Error403Forbidden(fmt.Sprintf("换班授权 %s 不存在或已失效", authRef))
			}
			return nil, aerr
		}
		if a.Kind != "" && a.Kind != store.RelayDirectiveRelay {
			return nil, huma.Error400BadRequest(fmt.Sprintf("指令 %s 不是换班授权单，不能用于 ks relay", a.Code))
		}
		if a.Status != store.RelayAuthActive && a.Status != store.RelayAuthDeferred {
			return nil, huma.Error409Conflict(fmt.Sprintf("换班授权 %s 当前状态为 %s，无法使用", a.Code, a.Status))
		}
		if !a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt) {
			return nil, huma.Error409Conflict(fmt.Sprintf("换班授权 %s 已过期，请重新获取主调度或网页授权", a.Code))
		}
		if a.TargetSession != x.Key {
			return nil, huma.Error403Forbidden(fmt.Sprintf("换班授权 %s 不属于当前会话（目标为 %s）", a.Code, a.TargetSession))
		}
		if a.IssuerKind == "pm" && a.ProjectID != "" {
			ok, berr := h.store.SessionBelongsToProject(ctx, x, a.ProjectID)
			if berr != nil {
				return nil, berr
			}
			if !ok {
				return nil, huma.Error403Forbidden(fmt.Sprintf("换班授权 %s 与当前会话不属于同一项目", a.Code))
			}
		}
		if a.Fresh && !b.Fresh {
			return nil, huma.Error400BadRequest(fmt.Sprintf("换班授权 %s 要求使用 --fresh 干净换班，请加上 --fresh 重试", a.Code))
		}
		if !a.Fresh && b.Fresh {
			return nil, huma.Error400BadRequest(fmt.Sprintf("换班授权 %s 授权的是普通换班（需填写交接三栏），不能使用 --fresh", a.Code))
		}
		if taskText == "" && strings.TrimSpace(a.Task) != "" {
			taskText = strings.TrimSpace(a.Task)
		}
		auth = &a
	}

	// 3. 活跃子任务阻塞保护（全身份通用，避免子任务变成残留进程；--force 允许显式跳过以防幽灵子任务死锁，R-427）
	var skippedAgents []string
	if agents := liveAgents(x); len(agents) > 0 {
		if !b.Force {
			return nil, huma.Error409Conflict(fmt.Sprintf("当前会话仍有 %d 个运行中的子任务（%s），拒绝发起交班：请等待子任务返回结果后再执行 ks relay（若确认子任务已结束但状态残留，可加 --force 强制跳过）", len(agents), strings.Join(agents, "、")))
		}
		skippedAgents = agents
	}

	// 4. 防过早换班硬门禁（不信模型直觉，严格按 Hub 实测 context_tokens 校验）
	// 授权免门禁（R-437 / R-438 / D-5932 / D-6015）：
	// 仅当带有主调度授权（或无主调度项目由用户网页发起）且与授权的 fresh 模式一致时（--fresh 另须 doing 为空且 git 工作区干净）合法免过预警线门禁，无需 --force。
	// 会话自己无授权发起的普通换班或 --fresh 仍受防早换班预警线门禁约束，避免开发做完未验收私自下班。
	cardBoundary := auth != nil && b.Fresh && auth.Fresh && strings.TrimSpace(b.Doing) == "" && !gitDirty
	authorizedNormal := auth != nil && !b.Fresh && !auth.Fresh
	authorizedRelay := cardBoundary || authorizedNormal
	settings, err := h.Settings(ctx)
	if err != nil {
		return nil, err
	}
	policy := settings.contextRelayFor(x.Tool)
	if !b.Force && !authorizedRelay {
		if !policy.Enabled {
			return nil, huma.Error409Conflict(fmt.Sprintf("当前 Harness（%s）未开启上下文分级换班；如需人工显式触发请加 --force，或在「设置 → Harness」中开启", x.Tool))
		}
		if x.ContextTokens < policy.Warn {
			if b.Fresh {
				return nil, huma.Error409Conflict(fmt.Sprintf("未达到换班门槛且缺少主调度换班授权（防早换班硬门禁拒绝）：当前实测上下文 %d token，低于 %s 预警线 %d token；卡边界干净换班须由主调度验收后签发授权（--auth RA-x）或在无主调度项目由用户在网页发起，会话不可私自提前换班", x.ContextTokens, x.Tool, policy.Warn))
			}
			return nil, huma.Error409Conflict(fmt.Sprintf("未达到换班门槛（防早换班硬门禁拒绝）：当前实测上下文 %d token，低于 %s 预警线 %d token，请继续推进当前任务避免过早换班浪费缓存；人工显式触发才可使用 --force", x.ContextTokens, x.Tool, policy.Warn))
		}
	}

	// 5. 短时频次熔断保护（同一协作线 15 分钟内超限则熔断并告警用户；授权换班与 --force 同样受保护）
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

	// 6. 组装交接单快照
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		if cardBoundary {
			reason = "card_boundary"
		} else if authorizedNormal {
			reason = "authorized"
		} else if b.Force {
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

	doingText, agreementsText, caveatsText := strings.TrimSpace(b.Doing), strings.TrimSpace(b.Agreements), strings.TrimSpace(b.Caveats)
	if b.Fresh {
		// --fresh 干净换班不携带三栏文字总结
		doingText, agreementsText, caveatsText = "", "", ""
	}
	var authCode, authBy, authRole, authReason string
	if auth != nil {
		authCode = auth.Code
		authBy = auth.IssuerSession
		if auth.IssuerKind == "user" {
			authBy = "user"
		}
		authRole = auth.IssuerRole
		if authRole == "" {
			authRole = auth.IssuerKind
		}
		authReason = auth.Reason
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
		Doing:           doingText,
		Agreements:      agreementsText,
		Caveats:         caveatsText,
		Fresh:           b.Fresh,
		Task:            taskText,
		AuthCode:        authCode,
		AuthorizedBy:    authBy,
		AuthRole:        authRole,
		AuthReason:      authReason,
		ContextTokens:   x.ContextTokens,
		ContextMax:      x.ContextMax,
		RelaySeq:        relaySeq,
		ChainRoot:       chainRoot,
		Reason:          reason,
		ExpiresAt:       now.Add(ttl),
	}, now)
	if err != nil {
		if auth != nil && strings.Contains(err.Error(), "换班授权") {
			return nil, huma.Error409Conflict(err.Error())
		}
		return nil, err
	}
	h.closePendingRelayInboxForSession(ctx, x.Key, hd.Code, fmt.Sprintf("目标会话已自行换班（%s）", hd.Code))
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
	isAgy := knownToolKey(hd.FromTool, hd.FromSession) == protocol.ToolAgy || knownToolKey(hd.ToTool, "") == protocol.ToolAgy
	doing := strings.TrimSpace(hd.Doing)
	task := strings.TrimSpace(hd.Task)
	allowStandby := (hd.Fresh && task == "") || (!hd.Fresh && doing == "" && task == "")

	if hd.Fresh {
		fmt.Fprintf(&b, "你是「%s」的干净接班会话（定向交接单 %s，--fresh 模式）。请立即执行以下命令完成接棒：\n\n", nextTitle, hd.Code)
	} else {
		fmt.Fprintf(&b, "你是「%s」的接班会话（定向交接单 %s）。请立即执行以下命令完成接棒并读取完整交接上下文：\n\n", nextTitle, hd.Code)
	}
	if cwd := strings.TrimSpace(hd.Cwd); cwd != "" {
		fmt.Fprintf(&b, "工作目录：`%s`\n\n", cwd)
	}
	fmt.Fprintf(&b, "```bash\n%s\n```\n\n", cmd)
	if isAgy {
		if allowStandby {
			b.WriteString("（Antigravity 提醒：如开启了终端沙箱，运行 `ks takeover`、`ks wait` 等连接本机 daemon 的命令请附带 `BypassSandbox=true`。）\n\n")
		} else {
			b.WriteString("（Antigravity 提醒：如开启了终端沙箱，运行 `ks takeover` 等连接本机 daemon 的命令请附带 `BypassSandbox=true`。）\n\n")
		}
	}
	if hd.Fresh {
		b.WriteString("接棒成功后：\n")
		if task != "" {
			b.WriteString("1. 阅读命令输出中的身份提示词、纸鸢结构化状态与附带的新任务；\n")
			if reqs := protocol.ReqCodesIn(task); len(reqs) > 0 {
				fmt.Fprintf(&b, "2. 立即在本轮开始推进 %s（新任务：%s），无需翻读旧会话历史，不要停在待命状态。\n", strings.Join(reqs, "、"), oneLineClip(task, 200))
			} else {
				fmt.Fprintf(&b, "2. 立即在本轮按新任务（%s）开始推进，无需翻读旧会话历史，不要停在待命状态。\n", oneLineClip(task, 200))
			}
		} else {
			b.WriteString("1. 阅读命令输出中的身份提示词与纸鸢结构化状态；\n")
			if isAgy {
				b.WriteString("2. 本次换班未附带新任务，请直接调用后台 `ks wait`（`run_command` 设 `WaitMsBeforeAsync=500` 且 `BypassSandbox=true`）挂起待命，然后结束本轮等待调度。\n")
			} else {
				b.WriteString("2. 本次换班未附带新任务，请直接挂起 `ks wait` 待命，然后结束本轮等待调度。\n")
			}
		}
		return b.String()
	}

	if doing != "" {
		doingBrief := oneLineClip(doing, 200)
		reqs := protocol.ReqCodesIn(doing)
		if len(reqs) > 0 {
			reqList := strings.Join(reqs, "、")
			fmt.Fprintf(&b, "待继续需求：%s\n", reqList)
			fmt.Fprintf(&b, "交接进度（doing）：%s\n\n", doingBrief)
			b.WriteString("接棒成功后：\n")
			b.WriteString("1. 仔细阅读命令输出中的身份说明、交接三栏（doing / agreements / caveats）以及近期与同伴的往来消息摘要；\n")
			fmt.Fprintf(&b, "2. 立即在本轮继续推进 %s（doing：%s），先动手执行下一步动作，不要停在待命状态。\n", reqList, doingBrief)
		} else {
			fmt.Fprintf(&b, "交接进度（doing）：%s\n\n", doingBrief)
			b.WriteString("接棒成功后：\n")
			b.WriteString("1. 仔细阅读命令输出中的身份说明、交接三栏（doing / agreements / caveats）以及近期与同伴的往来消息摘要；\n")
			fmt.Fprintf(&b, "2. 立即在本轮继续推进交接中的未完成事项（doing：%s），先动手执行下一步动作，不要停在待命状态。\n", doingBrief)
		}
		return b.String()
	}

	if task != "" {
		taskBrief := oneLineClip(task, 200)
		b.WriteString("接棒成功后：\n")
		b.WriteString("1. 仔细阅读命令输出中的身份说明、交接内容（agreements / caveats / 新任务）以及近期与同伴的往来消息摘要；\n")
		if reqs := protocol.ReqCodesIn(task); len(reqs) > 0 {
			fmt.Fprintf(&b, "2. 立即在本轮开始推进 %s（新任务：%s），先动手执行下一步动作，不要停在待命状态。\n", strings.Join(reqs, "、"), taskBrief)
		} else {
			fmt.Fprintf(&b, "2. 立即在本轮开始推进附带新任务（%s），先动手执行下一步动作，不要停在待命状态。\n", taskBrief)
		}
		return b.String()
	}

	b.WriteString("接棒成功后：\n")
	b.WriteString("1. 仔细阅读命令输出中的身份说明、交接内容（agreements / caveats）以及近期与同伴的往来消息摘要；\n")
	if isAgy {
		b.WriteString("2. 本次交接未填写进行中事项（doing 为空），确认上下文无误后，请直接调用后台 `ks wait`（`run_command` 设 `WaitMsBeforeAsync=500` 且 `BypassSandbox=true`）挂起待命，然后结束本轮等待调度。\n")
	} else {
		b.WriteString("2. 本次交接未填写进行中事项（doing 为空），确认上下文无误后，请按你的身份规则挂起 `ks wait` 待命，然后结束本轮等待调度。\n")
	}
	return b.String()
}

func (h *Hub) takeoverRelay(ctx context.Context, in *relayTakeoverIn) (*relayTakeoverOut, error) {
	now := time.Now().UTC()
	newKey := strings.TrimSpace(in.Body.SessionKey)
	if caller := strings.TrimSpace(in.Body.CallerSession); caller != "" && caller != newKey {
		h.log.Warn("拒绝跨会话认领换班交接单", "caller", caller, "target", newKey, "handoff", in.Code)
		return nil, huma.Error403Forbidden(fmt.Sprintf("会话 %s 不能替另一个会话 %s 认领交接单：ks takeover --handoff 只能由当前会话自己执行", caller, newKey))
	}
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
		projLabel := h.projectLabel(ctx, hd.ProjectID, newSess.ProjectName)
		if hd.FromRole != "" {
			h.logRoleChange(hd.FromSession, projLabel, hd.FromRole, "", "relay_takeover", newSess.Key, "handoff", hd.Code)
		}
		if newSessBefore.Role != newSess.Role {
			h.logRoleChange(newSess.Key, projLabel, newSessBefore.Role, newSess.Role, "relay_takeover", newSess.Key, "handoff", hd.Code)
		}
		if roles.Unique(newSess.Role) && newSess.ProjectID != "" {
			h.closeResidentRoleAlerts(ctx, newSess.ProjectID, newSess.Role, residentRoleRecoveredReason(roles.Name(newSess.Role)))
		}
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
			h.pushRelayExempt(ctx, dev)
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

		if res.LinkedReqs > 0 {
			h.closeStaleNoOwner(ctx, "")
		}
		h.sessionChanged(hd.FromSession)
		h.sessionChanged(newSess.Key)
		h.broker.publish("sessions", "decisions", "comms", "requirements")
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
	// 无身份会话接手无新任务的 --fresh 干净换班时，提示本机 daemon 首轮轻量提醒挂起 ks wait（R-437）。
	if hd.Fresh && strings.TrimSpace(hd.Task) == "" && newSess.Role == "" && !res.KeepOnlineSet && newSess.Tool != protocol.ToolDSH {
		out.Body.StandbyHint = true
	}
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
	if isAgy && convID != "" && hd.SpawnMode == store.RelaySpawnHeadless {
		// R-626：新会话在独立的 agy -p 后台进程里运行，关掉本窗口不影响它；运行期间在终端打开会互相覆盖记录。
		b.WriteString("请在你的退场回复中醒目告知用户以下 3 点：\n")
		fmt.Fprintf(&b, "1. 已交班给新会话「%s」（短 ID：%s，完整 ID：%s）；\n", newTitle, shortID, convID)
		b.WriteString("2. 新会话在后台运行，不依赖本终端窗口，关闭本窗口不影响它；\n")
		fmt.Fprintf(&b, "3. 要在终端里接手新会话，先在工作台结束会话，再用 `agy -r %s` 打开；运行期间直接打开，两边的记录会互相覆盖。\n", convID)
	} else if isAgy && convID != "" {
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
		if hd.Fresh && strings.TrimSpace(hd.Task) != "" {
			doingBrief = oneLineClip(hd.Task, 80)
		} else if hd.Fresh {
			doingBrief = "干净换班待命"
		} else {
			doingBrief = "继续推进当前任务"
		}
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
	case "card_boundary":
		return "卡边界换班" + tok
	case "authorized":
		return "授权换班" + tok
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
			var inherited []store.Requirement
			if (newSess.Role == roles.PM || newSess.Role == roles.Dev) && newSess.ProjectID != "" && hd.FromSession != "" {
				inherited, _ = h.store.ActiveReqsOfSessions(ctx, newSess.ProjectID, []string{hd.FromSession})
			}
			b.WriteString(h.overviewWithInherited(ctx, newSess, newSess.Role, overviewHead, gitWaitQuick, inherited))
		}
	}

	if hd.Fresh {
		if !roles.Member(newSess.Role) {
			// 非常驻成员（轻接入/无身份）在 --fresh 模式下也补充纸鸢结构化状态（关联需求与待答决策）
			b.WriteString(h.freshStructuredState(ctx, newSess, hd))
		}
		titleTag := "干净换班交接单"
		if hd.Reason == "card_boundary" {
			titleTag = "卡边界干净换班交接单"
		}
		fmt.Fprintf(&b, "\n## %s %s（接班 #%d，来自 %s）\n\n", titleTag, hd.Code, hd.RelaySeq, hd.FromSession)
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
		if hd.AuthCode != "" {
			fmt.Fprintf(&b, "- 换班授权：%s", hd.AuthCode)
			if hd.AuthReason != "" {
				fmt.Fprintf(&b, "（%s）", oneLineClip(hd.AuthReason, 80))
			}
			b.WriteByte('\n')
		}
		if res.MovedPending > 0 {
			fmt.Fprintf(&b, "- 换班间隙发给旧会话的 %d 条待送达消息已转交给你，稍后随下一轮或 ks wait 送达。\n", res.MovedPending)
		}
		b.WriteByte('\n')

		if task := strings.TrimSpace(hd.Task); task != "" {
			fmt.Fprintf(&b, "### 新任务\n%s\n\n", task)
			b.WriteString("旧会话已收到安全退场通知。本次为 --fresh 干净换班（不含旧会话三栏总结与历史消息），请立即开始推进上述新任务。\n")
		} else {
			how := "在后台运行 `ks wait`"
			switch newSess.Tool {
			case protocol.ToolCodex:
				how = "在前台运行 `ks wait`"
			case protocol.ToolAgy:
				how = "在后台运行 `ks wait`（`run_command` 设 `WaitMsBeforeAsync=500` 且 `BypassSandbox=true`）"
			}
			fmt.Fprintf(&b, "旧会话已收到安全退场通知。本次为 --fresh 干净换班且未附带新任务：请直接%s挂起待命，然后结束本轮等待调度。\n", how)
		}
		return b.String()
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
	if hd.AuthCode != "" {
		fmt.Fprintf(&b, "- 换班授权：%s", hd.AuthCode)
		if hd.AuthReason != "" {
			fmt.Fprintf(&b, "（%s）", oneLineClip(hd.AuthReason, 80))
		}
		b.WriteByte('\n')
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
	if task := strings.TrimSpace(hd.Task); task != "" {
		fmt.Fprintf(&b, "### 新任务\n%s\n\n", task)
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

	doing := strings.TrimSpace(hd.Doing)
	task := strings.TrimSpace(hd.Task)
	if doing != "" {
		doingBrief := oneLineClip(doing, 200)
		reqs := protocol.ReqCodesIn(doing)
		if len(reqs) > 0 {
			reqList := strings.Join(reqs, "、")
			fmt.Fprintf(&b, "旧会话已收到安全退场通知。\n【立即行动】交接单中有进行中需求 %s（doing：%s）。请立即在本轮继续推进 %s，先动手执行下一步具体工作，不要结束本轮进入待命。\n", reqList, doingBrief, reqList)
		} else {
			fmt.Fprintf(&b, "旧会话已收到安全退场通知。\n【立即行动】交接单中有进行中事项（doing：%s）。请立即在本轮先继续推进上述事项，不要结束本轮进入待命。\n", doingBrief)
		}
		return b.String()
	}
	if task != "" {
		taskBrief := oneLineClip(task, 200)
		if reqs := protocol.ReqCodesIn(task); len(reqs) > 0 {
			reqList := strings.Join(reqs, "、")
			fmt.Fprintf(&b, "旧会话已收到安全退场通知。\n【立即行动】交接单附带新任务 %s（%s）。请立即在本轮开始推进 %s，不要结束本轮进入待命。\n", reqList, taskBrief, reqList)
		} else {
			fmt.Fprintf(&b, "旧会话已收到安全退场通知。\n【立即行动】交接单附带新任务（%s）。请立即在本轮开始推进上述新任务，不要结束本轮进入待命。\n", taskBrief)
		}
		return b.String()
	}
	how := "在后台运行 `ks wait`"
	switch newSess.Tool {
	case protocol.ToolCodex:
		how = "在前台运行 `ks wait`"
	case protocol.ToolAgy:
		how = "在后台运行 `ks wait`（`run_command` 设 `WaitMsBeforeAsync=500` 且 `BypassSandbox=true`）"
	}
	fmt.Fprintf(&b, "旧会话已收到安全退场通知。本次交接未填写进行中事项（doing 为空）：确认上述约定与注意事项无误后，请直接%s挂起待命，然后结束本轮等待调度。\n", how)
	return b.String()
}

// freshStructuredState 为轻接入或无身份会话生成精简的纸鸢结构化状态（需求与待答决策），供 --fresh 接班输出使用。
func (h *Hub) freshStructuredState(ctx context.Context, newSess store.Session, hd store.RelayHandoff) string {
	var lines []string
	for _, r := range newSess.Requirements {
		if r.Status == store.ReqDone || r.Status == store.ReqShelved {
			continue
		}
		st := reqStatusZh[r.Status]
		if st == "" {
			st = r.Status
		}
		lines = append(lines, fmt.Sprintf("- 需求 %s「%s」（%s）", r.Code, oneLineClip(r.Title, 40), st))
	}
	if decs, err := h.store.ListDecisions(ctx, []string{store.DecPending}, 50); err == nil {
		for _, d := range decs {
			if d.SessionKey != newSess.Key && d.SessionKey != hd.FromSession {
				continue
			}
			lines = append(lines, fmt.Sprintf("- 待答决策 %s：%s", d.Code, oneLineClip(d.Question, 60)))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n### 纸鸢结构化状态\n")
	for _, l := range lines {
		b.WriteString(l + "\n")
	}
	return b.String()
}

// notifyRelayCircuitBreaker 在触发 15 分钟频次熔断时向用户推送告警。
func (h *Hub) notifyRelayCircuitBreaker(ctx context.Context, x store.Session, count int) {
	h.log.Warn("触发上下文自主换班频次熔断", "session", x.Key, "count", count)
	title := fmt.Sprintf("换班熔断告警「%s」", x.ProjectName)
	body := fmt.Sprintf("会话「%s」在 %d 分钟内已连续换班 %d 次，已暂停自动换班，请检查是否存在异常循环。", shownTitle(x), int(relayCircuitWindow.Minutes()), count)
	h.sendPush(ctx, notify.Message{Title: title, Body: body}, projPath(x.ProjectID, "comms"), "")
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
			h.expireRelayAuths(ctx, now)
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

func formatRelayAuthCommandForTool(a store.RelayAuth, tool string) string {
	var parts []string
	parts = append(parts, "ks relay")
	if a.Fresh {
		parts = append(parts, "--fresh")
	}
	parts = append(parts, "--auth", a.Code)
	if tool == protocol.ToolClaude || tool == protocol.ToolCodex {
		parts = append(parts, "--no-spawn")
	}
	if !a.Fresh {
		parts = append(parts, `--doing "当前进度简述"`)
	}
	if tk := strings.TrimSpace(a.Task); tk != "" {
		parts = append(parts, fmt.Sprintf("--task %q", oneLineClip(tk, 120)))
	}
	return strings.Join(parts, " ")
}

func formatRelayAuthCommand(a store.RelayAuth) string {
	return formatRelayAuthCommandForTool(a, "")
}

// relayDirectiveText 生成经 decisions（KindRole）下发给目标会话的换班指令正文（R-438）。
// 第一句为不含工具名的事实（符合 docs/copywriting.md 1.3），随后区分 Antigravity 与 Claude/Codex 给出执行与延后指引。
func relayDirectiveText(a store.RelayAuth, issuerTitle string, target store.Session) string {
	who := "用户在网页"
	if a.IssuerKind == "pm" {
		if issuerTitle != "" {
			who = fmt.Sprintf("主调度「%s」", issuerTitle)
		} else {
			who = "主调度"
		}
	}
	mode := "普通换班"
	if a.Fresh {
		mode = "干净换班"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s发起了换班指令（%s，%s）。", who, a.Code, mode)
	if r := strings.TrimSpace(a.Reason); r != "" {
		fmt.Fprintf(&b, "理由：%s。", r)
	}
	if tk := strings.TrimSpace(a.Task); tk != "" {
		fmt.Fprintf(&b, "附带新任务：%s。", tk)
	}
	cmd := formatRelayAuthCommandForTool(a, target.Tool)
	if target.Tool == protocol.ToolClaude || target.Tool == protocol.ToolCodex {
		b.WriteString("请在当前步骤稳妥点收尾（不要强行中断）。注意：Claude Code / Codex 会话收到后只写交接，不会自动开新会话。")
		if a.Fresh {
			fmt.Fprintf(&b, "确认改动已提交、工作区干净后，请执行 `%s` 写好定向交接单", cmd)
		} else {
			fmt.Fprintf(&b, "请将当前进度整理为交接三栏并执行 `%s` 写好定向交接单", cmd)
		}
		if roles.Member(target.Role) {
			b.WriteString("（或调用 handoff_write / ks handoff 写交接）")
		}
		b.WriteString("，写完后等待新会话手动接手。")
	} else {
		if a.Fresh {
			fmt.Fprintf(&b, "请在当前步骤稳妥点确认改动均已提交、工作区干净后，自行执行 `%s` 完成干净换班（带此授权可免过早换班门禁，旧会话的锁定在线剩余时长会自动过户给新会话）。", cmd)
		} else {
			fmt.Fprintf(&b, "请在当前步骤稳妥点整理交接三栏（--doing / --agreements / --caveats），自行执行 `%s` 完成换班（带此授权可免过早换班门禁，旧会话的锁定在线剩余时长会自动过户给新会话）。", cmd)
		}
		if target.Tool == protocol.ToolAgy {
			b.WriteString("（Antigravity 如开启终端沙箱，请附带 BypassSandbox=true 运行 ks relay。）")
		}
	}
	fmt.Fprintf(&b, "若当前正在执行不可中断的长任务，请运行 `ks relay defer --auth %s --reason \"延后原因\"` 回复延后，纸鸢会立即告知发起方。", a.Code)
	return b.String()
}

// formatCandidateSessions 把候选会话整理为「名字」（会话键 · 身份）列表（最多 8 个，R-470）。
func formatCandidateSessions(list []store.Session) string {
	var parts []string
	for _, x := range list {
		if len(parts) == 8 {
			parts = append(parts, "……")
			break
		}
		role := roleOrNone(x.Role)
		if t := shownTitle(x); t != "" {
			parts = append(parts, fmt.Sprintf("「%s」（%s · %s）", brief(t, 20), x.Key, role))
		} else {
			parts = append(parts, fmt.Sprintf("%s（%s）", x.Key, role))
		}
	}
	return strings.Join(parts, "、")
}

// projectCandidateSessions 列出属于当前项目的活跃可选会话（含 cwd 匹配本项目的无身份会话，R-470）。
func (h *Hub) projectCandidateSessions(ctx context.Context, projectID string) []store.Session {
	if projectID == "" {
		return nil
	}
	list, err := h.store.AllLiveSessions(ctx)
	if err != nil {
		return nil
	}
	var cands []store.Session
	for _, x := range list {
		if x.StoppedAt != nil || x.OfflineAt != nil {
			continue
		}
		ok, berr := h.store.SessionBelongsToProject(ctx, x, projectID)
		if berr != nil || !ok {
			continue
		}
		cands = append(cands, x)
	}
	return cands
}

// resolveProjectTargetSession 按会话键或同项目会话名解析目标会话（供主调度下发换班指令 / 长任务豁免使用）。
// 严格校验目标会话归属当前项目（含 cwd 匹配本项目的无身份会话），避免误控无归属项目或其它目录会话（R-438 / D-6015）。
// 按名找不到时写明没匹配上的名字并列出本项目可选会话名与键，与 team tell 的报错一致（R-470）。
func (h *Hub) resolveProjectTargetSession(ctx context.Context, projectID, ref string) (store.Session, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return store.Session{}, huma.Error400BadRequest("缺少目标会话")
	}
	if x, err := h.store.GetSession(ctx, ref); err == nil {
		if projectID != "" {
			ok, berr := h.store.SessionBelongsToProject(ctx, x, projectID)
			if berr != nil {
				return store.Session{}, berr
			}
			if !ok {
				return store.Session{}, huma.Error403Forbidden("目标会话不属于当前项目")
			}
		}
		return x, nil
	}
	if projectID == "" {
		return store.Session{}, huma.Error404NotFound("没有叫「" + ref + "」的在线会话，用 ks team sessions 看本项目的会话")
	}
	list, err := h.store.AllLiveSessions(ctx)
	if err != nil {
		return store.Session{}, err
	}
	var matched, candidates []store.Session
	for _, x := range list {
		if x.StoppedAt != nil || x.OfflineAt != nil {
			continue
		}
		ok, berr := h.store.SessionBelongsToProject(ctx, x, projectID)
		if berr != nil || !ok {
			continue
		}
		candidates = append(candidates, x)
		if strings.EqualFold(x.Name, ref) || strings.EqualFold(x.Title, ref) || strings.EqualFold(x.SessionID, ref) {
			matched = append(matched, x)
		}
	}
	if len(matched) == 1 {
		return matched[0], nil
	}
	if len(matched) > 1 {
		keys := make([]string, 0, len(matched))
		for _, x := range matched {
			keys = append(keys, x.Key)
		}
		return store.Session{}, huma.Error409Conflict(fmt.Sprintf("本项目有 %d 个在线会话叫「%s」（%s），请改用完整会话键（tool:id）指定", len(matched), ref, strings.Join(keys, "、")))
	}
	if len(candidates) > 0 {
		return store.Session{}, huma.Error404NotFound(fmt.Sprintf("没有叫「%s」的在线会话；本项目可选会话：%s；改用会话名或会话键（tool:id）指定，用 ks team sessions 看本项目的会话", ref, formatCandidateSessions(candidates)))
	}
	return store.Session{}, huma.Error404NotFound(fmt.Sprintf("没有叫「%s」的在线会话；本项目现在没有可选的在线会话，用 ks team sessions 看本项目的会话", ref))
}

func (h *Hub) wakeDone(res protocol.WakeResult) {
	if res.ReqID == "" {
		return
	}
	h.mu.Lock()
	ch := h.wakes[res.ReqID]
	delete(h.wakes, res.ReqID)
	h.mu.Unlock()
	if ch != nil {
		ch <- res
	}
}

// wakeIdleSession 通过目标会话所在设备的 daemon 唤醒空闲会话执行换班指令（R-470）。
func (h *Hub) wakeIdleSession(ctx context.Context, target store.Session, auth store.RelayAuth, prompt string) (bool, string) {
	if !relay.SupportsWakeIdle(target.Tool) {
		return false, fmt.Sprintf("%s 暂不支持唤醒空闲会话", target.Harness())
	}
	h.mu.Lock()
	c := h.conns[target.DeviceID]
	h.mu.Unlock()
	if c == nil {
		return false, "目标会话所在设备当前离线"
	}
	if !c.supportsWakeSession() {
		return false, "目标设备上的 daemon 版本较旧，不支持唤醒空闲会话（请升级并重启 ks daemon）"
	}
	reqID := protocol.NewID()
	ch := make(chan protocol.WakeResult, 1)
	h.mu.Lock()
	h.wakes[reqID] = ch
	h.mu.Unlock()

	c.send(protocol.Envelope{
		Type: protocol.MsgWakeSession,
		WakeSession: &protocol.WakeSession{
			ReqID:      reqID,
			SessionKey: target.Key,
			Tool:       target.Tool,
			SessionID:  target.SessionID,
			Cwd:        target.Cwd,
			Prompt:     prompt,
			AuthCode:   auth.Code,
		},
	})

	timer := time.NewTimer(relayWakeWait)
	defer timer.Stop()
	select {
	case res := <-ch:
		if res.OK {
			return true, ""
		}
		detail := strings.TrimSpace(res.Detail)
		if detail == "" {
			detail = "唤醒空闲会话失败"
		}
		return false, detail
	case <-timer.C:
		h.mu.Lock()
		delete(h.wakes, reqID)
		h.mu.Unlock()
		return false, "设备未在限时内响应唤醒请求"
	case <-ctx.Done():
		h.mu.Lock()
		delete(h.wakes, reqID)
		h.mu.Unlock()
		return false, ctx.Err().Error()
	}
}

// createRelayUndeliverableDecision 在换班指令因目标空闲未待命且无法自动唤醒时，写入用户网页「待处理」（R-470）。
func (h *Hub) createRelayUndeliverableDecision(ctx context.Context, auth store.RelayAuth, issuerTitle string, target store.Session, wakeErr string) (store.Decision, error) {
	who := "网页发起"
	if auth.IssuerKind == "pm" {
		if issuerTitle != "" {
			who = fmt.Sprintf("主调度「%s」", issuerTitle)
		} else {
			who = "主调度"
		}
	}
	modeLabel := "普通换班"
	if auth.Fresh {
		modeLabel = "干净换班（--fresh）"
	}
	cmd := formatRelayAuthCommandForTool(auth, target.Tool)
	rows := [][]string{
		{"目标会话", shownTitle(target)},
		{"所用工具", target.Harness()},
		{"发起方", who},
		{"换班方式", modeLabel},
		{"指令编号", auth.Code},
		{"执行命令", cmd},
	}
	if auth.Reason != "" {
		rows = append(rows, []string{"换班理由", auth.Reason})
	}
	if auth.Task != "" {
		rows = append(rows, []string{"附带新任务", oneLineClip(auth.Task, 120)})
	}
	if wakeErr != "" {
		rows = append(rows, []string{"自动唤醒失败", wakeErr})
	}
	ctxText := fmt.Sprintf("「%s」（%s）当前空闲且未待命，%s下发的%s指令（%s）无法自动送达。",
		shownTitle(target), target.Harness(), who, modeLabel, auth.Code)
	if wakeErr != "" {
		ctxText += fmt.Sprintf("尝试自动唤醒失败：%s。", wakeErr)
	}
	ctxText += fmt.Sprintf("请到目标会话所在终端让会话执行以下命令，或选择暂不换班：\n\n```sh\n%s\n```", cmd)

	ownerKey := auth.IssuerSession
	fromRole := auth.IssuerRole
	if ownerKey == "" {
		ownerKey = target.Key
		fromRole = target.Role
	}
	d, err := h.store.CreateDecision(ctx, store.Decision{
		Kind:        store.KindDecision,
		ProjectID:   auth.ProjectID,
		SessionKey:  ownerKey,
		FromRole:    fromRole,
		Question:    fmt.Sprintf("换班指令 %s 无法送达「%s」（空闲未待命）", auth.Code, shownTitle(target)),
		Context:     ctxText,
		Blocks: []blocks.Block{
			{ID: "b1", Type: "table", Title: "换班指令摘要", Columns: []string{"项目", "内容"}, Rows: rows},
		},
		Options:     []string{"已在终端处理", "暂不换班"},
		RecOption:   0,
		Risk:        store.RiskMedium,
		RequestKind: store.RequestRelayUndeliverable,
		Hard:        "gate",
	})
	if err != nil {
		return store.Decision{}, err
	}
	_ = h.store.SetRelayAuthTimeoutResult(ctx, auth.ID, store.RelayTimeoutUserInbox, d.ID)
	h.sessionChanged(target.Key)
	h.broker.publish("decisions", "sessions", "comms")
	return d, nil
}

type relayDeliverResult struct {
	decisionID    string
	delivered     bool
	woken         bool
	undeliverable bool
	inboxCode     string
	failReason    string
}

// deliverRelayDirective 按目标会话在线状态分发换班指令（R-438 / R-470）：
//   - 待命 / 运行中：沿既有 KindRole 下行通道送达（ks wait 立刻唤醒或本轮 Stop 拦截）；
//   - 空闲且工具支持唤醒（agy）：先记 KindRole 下行指令，再经本机 daemon 触发 agy -r -p 唤醒执行；
//   - 空闲且工具不支持唤醒（或唤醒失败）：不静默沉没，明确告知下发方「对方空闲未挂 ks wait，送不到」并转入用户「待处理」。
func (h *Hub) deliverRelayDirective(ctx context.Context, auth store.RelayAuth, issuerTitle string, target store.Session, now time.Time) relayDeliverResult {
	if target.AvailabilityAt(now) != store.AvailOnline {
		d, err := h.dispatchRelayDirective(ctx, auth, issuerTitle, target)
		if err != nil {
			h.log.Warn("下发换班指令失败", "auth", auth.Code, "target", target.Key, "err", err)
			return relayDeliverResult{}
		}
		return relayDeliverResult{decisionID: d.ID, delivered: true}
	}

	if relay.SupportsWakeIdle(target.Tool) {
		var decID string
		if d, err := h.dispatchRelayDirective(ctx, auth, issuerTitle, target); err == nil {
			decID = d.ID
		} else {
			h.log.Warn("写入换班下行指令失败", "auth", auth.Code, "target", target.Key, "err", err)
		}
		wakePrompt := protocol.RelayWakePrefix + " " + relayDirectiveText(auth, issuerTitle, target)
		ok, failReason := h.wakeIdleSession(ctx, target, auth, wakePrompt)
		if ok {
			return relayDeliverResult{decisionID: decID, delivered: true, woken: true}
		}
		ud, uerr := h.createRelayUndeliverableDecision(ctx, auth, issuerTitle, target, failReason)
		if uerr != nil {
			h.log.Warn("创建换班无法送达待处理失败", "auth", auth.Code, "target", target.Key, "err", uerr)
		}
		return relayDeliverResult{
			decisionID:    decID,
			delivered:     false,
			undeliverable: true,
			inboxCode:     ud.Code,
			failReason:    failReason,
		}
	}

	var decID string
	if d, err := h.dispatchRelayDirective(ctx, auth, issuerTitle, target); err == nil {
		decID = d.ID
	} else {
		h.log.Warn("写入换班下行指令失败", "auth", auth.Code, "target", target.Key, "err", err)
	}
	ud, uerr := h.createRelayUndeliverableDecision(ctx, auth, issuerTitle, target, "")
	if uerr != nil {
		h.log.Warn("创建换班无法送达待处理失败", "auth", auth.Code, "target", target.Key, "err", uerr)
	}
	return relayDeliverResult{
		decisionID:    decID,
		delivered:     false,
		undeliverable: true,
		inboxCode:     ud.Code,
	}
}

func (h *Hub) dispatchRelayDirective(ctx context.Context, auth store.RelayAuth, issuerTitle string, target store.Session) (store.Decision, error) {
	d, err := h.store.CreateDecision(ctx, store.Decision{
		Kind:       store.KindRole,
		SessionKey: target.Key,
		ProjectID:  auth.ProjectID,
		Question:   protocol.RelayDirectiveQuestion + " " + auth.Code,
		Answer:     relayDirectiveText(auth, issuerTitle, target),
	})
	if err != nil {
		return store.Decision{}, err
	}
	_ = h.store.SetRelayAuthDecision(ctx, auth.ID, d.ID)
	h.decisionsChanged(ctx, d)
	h.sessionChanged(target.Key)
	h.broker.publish("sessions", "comms")
	return d, nil
}

func (h *Hub) issueRelayAuthPM(ctx context.Context, issuerKey, targetRef string, fresh bool, task, reason string, ttlMin int) (*relayAuthOut, error) {
	issuer, err := h.store.GetSession(ctx, strings.TrimSpace(issuerKey))
	if err != nil {
		return nil, apiErr(err)
	}
	if issuer.Role != roles.PM || issuer.RetiredAt != nil || issuer.State == store.StateEnded {
		return nil, huma.Error403Forbidden("仅在线主调度（pm）可下发带授权的换班指令")
	}
	if issuer.ProjectID == "" {
		return nil, huma.Error409Conflict("当前主调度未归属项目，无法向同项目会话下发换班指令")
	}
	target, err := h.resolveProjectTargetSession(ctx, issuer.ProjectID, targetRef)
	if err != nil {
		return nil, err
	}
	if target.State == store.StateEnded || target.State == store.StateLost || target.DoneAt != nil {
		return nil, huma.Error409Conflict("目标会话已结束或不可用，无法下发换班指令")
	}
	if target.RetiredAt != nil {
		return nil, huma.Error409Conflict("目标会话已完成交接退场，无需再换班")
	}
	if target.StoppedAt != nil || target.OfflineAt != nil {
		return nil, huma.Error409Conflict("目标会话已停下或下线，无法下发换班指令")
	}
	if target.Key == issuer.Key {
		return nil, huma.Error403Forbidden("主调度不能为自己签发卡边界换班授权")
	}
	if target.Tool == protocol.ToolDSH {
		return nil, huma.Error400BadRequest("DSH 会话由插件管理上下文，暂不支持此换班指令")
	}
	ttl := relayAuthDefaultTTL
	if ttlMin > 0 {
		if ttlMin > relayAuthMaxMinutes {
			ttlMin = relayAuthMaxMinutes
		}
		ttl = time.Duration(ttlMin) * time.Minute
	}
	now := time.Now().UTC()
	projID := target.ProjectID
	if projID == "" {
		projID = issuer.ProjectID
	}
	recentUserInput := target.LastUserInputAt != nil && !target.LastUserInputAt.After(now.Add(time.Minute)) && now.Sub(*target.LastUserInputAt) < relayUserInputGuard
	initStatus := store.RelayAuthActive
	if recentUserInput {
		initStatus = store.RelayAuthConfirmPending
	}
	if err := checkFieldLimits("换班指令",
		checkHandoffField("新任务说明（task）", task),
		checkHandoffField("换班理由（reason）", reason),
	); err != nil {
		return nil, err
	}
	auth, err := h.store.CreateRelayAuth(ctx, store.RelayAuth{
		Kind:          store.RelayDirectiveRelay,
		ProjectID:     projID,
		TargetSession: target.Key,
		IssuerKind:    "pm",
		IssuerSession: issuer.Key,
		IssuerRole:    roles.PM,
		Fresh:         fresh,
		Task:          strings.TrimSpace(task),
		Reason:        strings.TrimSpace(reason),
		Status:        initStatus,
		ExpiresAt:     now.Add(ttl),
	}, now)
	if err != nil {
		return nil, err
	}
	cmd := formatRelayAuthCommandForTool(auth, target.Tool)
	out := &relayAuthOut{}
	out.Body.Auth = auth
	out.Body.Command = cmd

	if recentUserInput {
		agoMin := max(int(now.Sub(*target.LastUserInputAt).Minutes()), 0)
		agoStr := "刚刚"
		if agoMin > 0 {
			agoStr = fmt.Sprintf("%d 分钟前", agoMin)
		}
		modeLabel := "普通换班"
		if auth.Fresh {
			modeLabel = "干净换班（--fresh）"
		}
		rows := [][]string{
			{"目标会话", shownTitle(target)},
			{"发起方", fmt.Sprintf("主调度「%s」", shownTitle(issuer))},
			{"换班方式", modeLabel},
			{"指令编号", auth.Code},
			{"最近用户输入", agoStr},
		}
		if auth.Reason != "" {
			rows = append(rows, []string{"换班理由", auth.Reason})
		}
		if auth.Task != "" {
			rows = append(rows, []string{"附带新任务", oneLineClip(auth.Task, 120)})
		}
		ctxText := fmt.Sprintf("主调度「%s」请求让会话「%s」执行%s，但该会话 %s 有你的亲手输入。为避免打断操作，已暂缓下发；批准后立即下发换班指令，拒绝则保持原会话继续。",
			shownTitle(issuer), shownTitle(target), modeLabel, agoStr)
		if auth.Reason != "" {
			ctxText += "\n\n理由：" + auth.Reason
		}
		cd, cerr := h.store.CreateDecision(ctx, store.Decision{
			Kind:        store.KindDecision,
			ProjectID:   projID,
			SessionKey:  issuer.Key,
			FromRole:    issuer.Role,
			Question:    fmt.Sprintf("确认向「%s」下发换班指令（%s）？", shownTitle(target), auth.Code),
			Context:     ctxText,
			Blocks:      []blocks.Block{{ID: "b1", Type: "table", Title: "换班指令摘要", Columns: []string{"项目", "内容"}, Rows: rows}},
			Options:     []string{"批准", "拒绝"},
			Approval:    true,
			Risk:        store.RiskHigh,
			RequestKind: store.RequestRelayConfirm,
			Hard:        "permission",
		})
		if cerr != nil {
			return nil, cerr
		}
		_ = h.store.SetRelayAuthConfirmDecision(ctx, auth.ID, cd.ID)
		auth.ConfirmDecisionID = cd.ID
		out.Body.Auth = auth
		out.Body.NeedsConfirm = true
		out.Body.ConfirmCode = cd.Code
		out.Body.Message = fmt.Sprintf("目标会话「%s」近 10 分钟内有用户亲手输入（%s），触发防打断保护：换班指令 %s 已转入网页「待处理」（%s）待用户确认后再下发执行。",
			shownTitle(target), agoStr, auth.Code, cd.Code)
		h.sessionChanged(target.Key)
		h.broker.publish("decisions", "sessions", "comms")
		return out, nil
	}

	res := h.deliverRelayDirective(ctx, auth, shownTitle(issuer), target, now)
	if res.decisionID != "" {
		auth.DecisionID = res.decisionID
		out.Body.Auth = auth
	}
	out.Body.Delivered = res.delivered
	out.Body.Woken = res.woken
	out.Body.Undeliverable = res.undeliverable
	out.Body.InboxCode = res.inboxCode
	switch {
	case res.undeliverable:
		msg := fmt.Sprintf("目标会话「%s」（%s，%s）对方空闲未挂 ks wait，送不到", shownTitle(target), target.Key, target.Harness())
		if res.failReason != "" {
			msg += fmt.Sprintf("（%s）", res.failReason)
		}
		if res.inboxCode != "" {
			msg += fmt.Sprintf("；换班指令 %s 已转入网页「待处理」（%s）由用户处理。", auth.Code, res.inboxCode)
		} else {
			msg += fmt.Sprintf("；换班指令 %s 无法送达，请由用户在终端处理。", auth.Code)
		}
		out.Body.Message = msg
	case res.woken:
		out.Body.Message = fmt.Sprintf("目标会话「%s」（%s）当前空闲未挂 ks wait，已自动唤醒执行换班指令 %s（有效期 %d 分钟）：%s",
			shownTitle(target), target.Key, auth.Code, int(ttl.Minutes()), cmd)
	default:
		out.Body.Message = fmt.Sprintf("已向「%s」（%s）下发换班指令 %s（有效期 %d 分钟），目标会话将在当前步骤稳妥点执行：%s",
			shownTitle(target), target.Key, auth.Code, int(ttl.Minutes()), cmd)
	}
	return out, nil
}

// issueRelayAuthWeb 允许用户在无主调度项目（或目标即为主调度自身/无项目会话）从网页直接发起带授权的换班指令（支持普通换班或干净换班），
// 与 R-244 共用 KindRole 下行通道与 relay_auths 统一指令记录。
func (h *Hub) issueRelayAuthWeb(ctx context.Context, targetKey string, fresh bool, task, reason string, ttlMin int) (*relayAuthOut, error) {
	target, err := h.store.GetSession(ctx, strings.TrimSpace(targetKey))
	if err != nil {
		return nil, apiErr(err)
	}
	if target.State == store.StateEnded || target.State == store.StateLost || target.DoneAt != nil {
		return nil, huma.Error409Conflict("会话已结束或不可用，无法发起换班")
	}
	if target.RetiredAt != nil {
		return nil, huma.Error409Conflict("会话已完成交接退场")
	}
	if target.StoppedAt != nil || target.OfflineAt != nil {
		return nil, huma.Error409Conflict("会话已停下或下线，无法发起换班")
	}
	if target.Tool == protocol.ToolDSH {
		return nil, huma.Error400BadRequest("DSH 会话暂不支持发起换班")
	}
	if target.ProjectID != "" && target.Role != roles.PM {
		if pmKey := h.liveRole(ctx, target.ProjectID, roles.PM); pmKey != "" {
			return nil, huma.Error409Conflict("当前项目已有在线主调度，卡边界换班由主调度验收后授权发起")
		}
	}
	ttl := relayAuthDefaultTTL
	if ttlMin > 0 {
		if ttlMin > relayAuthMaxMinutes {
			ttlMin = relayAuthMaxMinutes
		}
		ttl = time.Duration(ttlMin) * time.Minute
	}
	now := time.Now().UTC()
	if err := checkFieldLimits("换班指令",
		checkHandoffField("新任务说明（task）", task),
		checkHandoffField("换班理由（reason）", reason),
	); err != nil {
		return nil, err
	}
	auth, err := h.store.CreateRelayAuth(ctx, store.RelayAuth{
		Kind:          store.RelayDirectiveRelay,
		ProjectID:     target.ProjectID,
		TargetSession: target.Key,
		IssuerKind:    "user",
		IssuerRole:    "user",
		Fresh:         fresh,
		Task:          strings.TrimSpace(task),
		Reason:        strings.TrimSpace(reason),
		Status:        store.RelayAuthActive,
		ExpiresAt:     now.Add(ttl),
	}, now)
	if err != nil {
		return nil, err
	}
	cmd := formatRelayAuthCommandForTool(auth, target.Tool)
	res := h.deliverRelayDirective(ctx, auth, "", target, now)
	if res.decisionID != "" {
		auth.DecisionID = res.decisionID
	}

	out := &relayAuthOut{}
	out.Body.Auth = auth
	out.Body.Command = cmd
	out.Body.Delivered = res.delivered
	out.Body.Woken = res.woken
	out.Body.Undeliverable = res.undeliverable
	out.Body.InboxCode = res.inboxCode
	switch {
	case res.undeliverable:
		msg := fmt.Sprintf("目标会话「%s」（%s）对方空闲未挂 ks wait，送不到", shownTitle(target), target.Harness())
		if res.failReason != "" {
			msg += fmt.Sprintf("（%s）", res.failReason)
		}
		if res.inboxCode != "" {
			msg += fmt.Sprintf("；换班指令 %s 已转入「待处理」（%s）。", auth.Code, res.inboxCode)
		} else {
			msg += fmt.Sprintf("；换班指令 %s 无法自动送达。", auth.Code)
		}
		out.Body.Message = msg
	case res.woken:
		out.Body.Message = fmt.Sprintf("目标会话「%s」当前空闲，已自动唤醒执行换班指令 %s。", shownTitle(target), auth.Code)
	default:
		out.Body.Message = fmt.Sprintf("已向「%s」发送换班指令 %s。", shownTitle(target), auth.Code)
	}
	return out, nil
}

// resolveOnlinePM 找到当前在线的主调度会话（优先原发起主调度，已换班则追踪接班链，最后回落项目当前在线主调度）。
func (h *Hub) resolveOnlinePM(ctx context.Context, projectID, preferredKey string) string {
	check := func(k string) string {
		if k == "" {
			return ""
		}
		x, err := h.store.GetSession(ctx, k)
		if err != nil {
			return ""
		}
		if x.RetiredAt != nil {
			if next, rerr := h.store.ResolveRelayTarget(ctx, k); rerr == nil && next != "" && next != k {
				if nx, nerr := h.store.GetSession(ctx, next); nerr == nil && !sessionOffline(nx) && nx.RetiredAt == nil && nx.OfflineAt == nil && nx.StoppedAt == nil {
					return nx.Key
				}
			}
			return ""
		}
		if !sessionOffline(x) && x.OfflineAt == nil && x.StoppedAt == nil {
			return x.Key
		}
		return ""
	}
	if k := check(preferredKey); k != "" {
		return k
	}
	if projectID != "" {
		if k := check(h.liveRole(ctx, projectID, roles.PM)); k != "" {
			return k
		}
	}
	return ""
}

// deferRelayAuth 目标会话正在执行长任务时回复延后换班指令并立即告知发起方（R-438）。
func (h *Hub) deferRelayAuth(ctx context.Context, sessionKey, authRef, reason string) (*relayDeferOut, error) {
	sessionKey = strings.TrimSpace(sessionKey)
	if err := checkFieldLimits("延后换班", checkHandoffField("延后理由（reason）", reason)); err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, huma.Error400BadRequest("请说明延后换班的理由（如正在执行长任务）")
	}
	target, err := h.store.GetSession(ctx, sessionKey)
	if err != nil {
		return nil, apiErr(err)
	}
	now := time.Now().UTC()
	auth, err := h.store.DeferRelayAuth(ctx, authRef, target.Key, reason, now)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, huma.Error404NotFound("未找到当前会话待执行的换班指令")
		}
		return nil, huma.Error409Conflict(err.Error())
	}
	if auth.IssuerKind == "pm" {
		if pmKey := h.resolveOnlinePM(ctx, auth.ProjectID, auth.IssuerSession); pmKey != "" {
			body := fmt.Sprintf("「%s」（%s）已延后换班指令 %s。延后理由：%s。会话当前仍继续推进长任务，如需延长豁免可使用 ks relay exempt --to %s，或待完成后再下发换班指令。",
				shownTitle(target), target.Key, auth.Code, auth.DeferReason, target.Key)
			if d, derr := h.store.CreateDecision(ctx, store.Decision{
				Kind:       store.KindTell,
				ProjectID:  auth.ProjectID,
				SessionKey: pmKey,
				AssignedBy: target.Key,
				FromRole:   target.Role,
				Question:   "延后换班指令 " + auth.Code,
				Answer:     body,
				FYI:        false,
			}); derr == nil {
				h.decisionsChanged(ctx, d)
			}
		}
	}
	h.sessionChanged(target.Key)
	h.broker.publish("sessions", "comms")
	out := &relayDeferOut{}
	out.Body.Auth = auth
	out.Body.Message = fmt.Sprintf("已延后换班指令 %s，并已通知发起方。请继续推进当前长任务，完成后可随时执行 ks relay --auth %s 或等待重新调度。", auth.Code, auth.Code)
	return out, nil
}

// expireRelayAuths 扫描超时未执行且未延后的换班指令（R-438）：
// 有在线主调度时回报主调度（pm_notified）；否则（或用户网页发起）转入用户「待处理」（user_inbox），不静默沉没。
func (h *Hub) expireRelayAuths(ctx context.Context, now time.Time) int {
	expired, err := h.store.ExpirePendingRelayAuths(ctx, now)
	if err != nil {
		h.log.Warn("检查超时换班指令失败", "err", err)
		return 0
	}
	if len(expired) == 0 {
		return 0
	}
	for _, a := range expired {
		// 若下发时已因空闲无法送达转入用户「待处理」，超时不再重复创建待处理或重复回报（R-470）。
		if a.TimeoutDecisionID != "" {
			h.sessionChanged(a.TargetSession)
			continue
		}
		targetTitle := a.TargetSession
		targetState := ""
		if tx, terr := h.store.GetSession(ctx, a.TargetSession); terr == nil {
			targetTitle = shownTitle(tx)
			targetState = tx.State
		}
		waitMin := max(int(a.ExpiresAt.Sub(a.CreatedAt).Minutes()), 1)
		if a.IssuerKind == "pm" {
			if pmKey := h.resolveOnlinePM(ctx, a.ProjectID, a.IssuerSession); pmKey != "" {
				body := fmt.Sprintf("换班指令 %s 超时未执行：目标会话「%s」（%s）超过 %d 分钟未执行换班，也未回复延后，当前仍保持原会话（状态：%s）。请检查该会话进展，确认后可重新下发换班指令或由用户处理。",
					a.Code, targetTitle, a.TargetSession, waitMin, targetState)
				if d, derr := h.store.CreateDecision(ctx, store.Decision{
					Kind:       store.KindTell,
					ProjectID:  a.ProjectID,
					SessionKey: pmKey,
					Question:   "换班指令超时未执行 " + a.Code,
					Answer:     body,
					FYI:        false,
					AboutKey:   a.TargetSession,
				}); derr == nil {
					_ = h.store.SetRelayAuthTimeoutResult(ctx, a.ID, store.RelayTimeoutPMNotified, d.ID)
					h.decisionsChanged(ctx, d)
					h.sessionChanged(a.TargetSession)
					continue
				}
			}
		}
		// 无在线主调度或由用户在网页发起：转入用户「待处理」兜底
		who := "你在网页"
		if a.IssuerKind == "pm" {
			who = "主调度"
			if ix, ierr := h.store.GetSession(ctx, a.IssuerSession); ierr == nil {
				who = fmt.Sprintf("主调度「%s」", shownTitle(ix))
			}
		}
		modeLabel := "普通换班"
		if a.Fresh {
			modeLabel = "干净换班（--fresh）"
		}
		ctxText := fmt.Sprintf("%s向会话「%s」下发的%s指令（%s）超过 %d 分钟未执行且未回复延后。批准将重新向该会话下发一条换班指令，拒绝则关闭本次超时提醒。",
			who, targetTitle, modeLabel, a.Code, waitMin)
		if a.Reason != "" {
			ctxText += "\n\n原理由：" + a.Reason
		}
		if d, derr := h.store.CreateDecision(ctx, store.Decision{
			Kind:        store.KindDecision,
			ProjectID:   a.ProjectID,
			SessionKey:  a.TargetSession,
			Question:    fmt.Sprintf("换班指令 %s 超时未执行：是否重新下发给「%s」？", a.Code, targetTitle),
			Context:     ctxText,
			Options:     []string{"批准", "拒绝"},
			Approval:    true,
			Risk:        store.RiskHigh,
			RequestKind: store.RequestRelayTimeout,
			Hard:        "gate",
		}); derr == nil {
			_ = h.store.SetRelayAuthTimeoutResult(ctx, a.ID, store.RelayTimeoutUserInbox, d.ID)
		}
		h.sessionChanged(a.TargetSession)
	}
	h.broker.publish("sessions", "comms", "decisions")
	return len(expired)
}

// applyRelayConfirm 在用户在网页「待处理」中批准或拒绝防打断确认 / 超时兜底决策后执行相应动作（R-438 / D-5932）。
func (h *Hub) applyRelayConfirm(ctx context.Context, d store.Decision) {
	switch d.RequestKind {
	case store.RequestRelayConfirm:
		a, err := h.store.GetRelayAuthByConfirmDecision(ctx, d.ID)
		if err != nil {
			return
		}
		if a.Status != store.RelayAuthConfirmPending {
			return
		}
		if requestApproved(d) {
			ttl := a.ExpiresAt.Sub(a.CreatedAt)
			if ttl <= 0 {
				ttl = relayAuthDefaultTTL
			}
			now := time.Now().UTC()
			activated, aerr := h.store.ActivateRelayAuth(ctx, a.ID, "", now.Add(ttl))
			if aerr != nil {
				return
			}
			target, terr := h.store.GetSession(ctx, activated.TargetSession)
			if terr != nil {
				return
			}
			issuerTitle := ""
			if activated.IssuerSession != "" {
				if ix, ierr := h.store.GetSession(ctx, activated.IssuerSession); ierr == nil {
					issuerTitle = shownTitle(ix)
				}
			}
			res := h.deliverRelayDirective(ctx, activated, issuerTitle, target, now)
			if res.undeliverable && activated.IssuerKind == "pm" {
				if pmKey := h.resolveOnlinePM(ctx, activated.ProjectID, activated.IssuerSession); pmKey != "" {
					body := fmt.Sprintf("换班指令 %s 无法送达「%s」（%s，%s）：对方空闲未挂 ks wait，送不到", activated.Code, shownTitle(target), target.Key, target.Harness())
					if res.failReason != "" {
						body += fmt.Sprintf("（%s）", res.failReason)
					}
					if res.inboxCode != "" {
						body += fmt.Sprintf("；已转入用户待处理（%s）。", res.inboxCode)
					}
					if td, terr := h.store.CreateDecision(ctx, store.Decision{
						Kind:       store.KindTell,
						ProjectID:  activated.ProjectID,
						SessionKey: pmKey,
						Question:   "换班指令无法送达 " + activated.Code,
						Answer:     body,
						FYI:        false,
						AboutKey:   target.Key,
					}); terr == nil {
						h.decisionsChanged(ctx, td)
					}
				}
			}
		} else {
			_, _ = h.store.RejectRelayAuth(ctx, a.ID, strings.TrimSpace(answerNote(d.Answer, "拒绝")))
			h.sessionChanged(a.TargetSession)
			h.broker.publish("sessions", "comms")
		}
	case store.RequestRelayTimeout:
		if !requestApproved(d) {
			return
		}
		old, err := h.store.GetRelayAuthByTimeoutDecision(ctx, d.ID)
		if err != nil {
			return
		}
		target, terr := h.store.GetSession(ctx, old.TargetSession)
		if terr != nil || target.State == store.StateEnded || target.State == store.StateLost || target.RetiredAt != nil {
			return
		}
		ttl := old.ExpiresAt.Sub(old.CreatedAt)
		if ttl <= 0 {
			ttl = relayAuthDefaultTTL
		}
		now := time.Now().UTC()
		next, cerr := h.store.CreateRelayAuth(ctx, store.RelayAuth{
			Kind:          store.RelayDirectiveRelay,
			ProjectID:     old.ProjectID,
			TargetSession: old.TargetSession,
			IssuerKind:    "user",
			IssuerRole:    "user",
			Fresh:         old.Fresh,
			Task:          old.Task,
			Reason:        old.Reason,
			Status:        store.RelayAuthActive,
			ExpiresAt:     now.Add(ttl),
		}, now)
		if cerr == nil {
			_ = h.deliverRelayDirective(ctx, next, "", target, now)
		}
	case store.RequestRelayUndeliverable:
		if !relayUndeliverableRejected(d) {
			return
		}
		a, err := h.store.GetRelayAuthByTimeoutDecision(ctx, d.ID)
		if err != nil {
			return
		}
		reason := strings.TrimSpace(answerNote(d.Answer, "暂不换班"))
		if reason == "" {
			reason = "用户选择暂不换班"
		}
		h.cancelRelayAuthAndDirective(ctx, a, reason)
	}
}

// cancelRelayAuthAndDirective 拒绝未执行的换班授权，并撤回已写入目标会话的下行 KindRole 指令（R-470）。
func (h *Hub) cancelRelayAuthAndDirective(ctx context.Context, a store.RelayAuth, reason string) {
	if a.Status == store.RelayAuthConfirmPending || a.Status == store.RelayAuthActive || a.Status == store.RelayAuthDeferred {
		_, _ = h.store.RejectRelayAuth(ctx, a.ID, reason)
	}
	if a.DecisionID != "" {
		closeReason := "用户选择暂不换班，已撤回换班指令"
		if r := strings.TrimSpace(reason); r != "" && r != "用户选择暂不换班" {
			closeReason += "：" + r
		}
		if closed, cerr := h.store.CloseDecision(ctx, a.DecisionID, closeReason, ""); cerr == nil {
			h.decisionsChanged(ctx, closed)
		}
	}
	h.sessionChanged(a.TargetSession)
	h.broker.publish("sessions", "comms", "decisions")
}

// closePendingRelayInboxForSession 在目标会话自行执行换班或交接后，自动关闭挂在用户待处理中的不可送达/防打断/超时决策并清理未送达的下行指令（R-470）。
func (h *Hub) closePendingRelayInboxForSession(ctx context.Context, sessionKey, handoffRef, reason string) {
	auths, err := h.store.FulfillRelayAuthsForSession(ctx, sessionKey, handoffRef, time.Now().UTC())
	if err != nil || len(auths) == 0 {
		return
	}
	closedAny := false
	closeIf := func(id, expectStatus string) {
		if id == "" {
			return
		}
		d, derr := h.store.GetDecision(ctx, id)
		if derr != nil || d.Status != expectStatus {
			return
		}
		if closed, cerr := h.store.CloseDecision(ctx, d.ID, reason, ""); cerr == nil {
			h.decisionsChanged(ctx, closed)
			closedAny = true
		}
	}
	for _, a := range auths {
		closeIf(a.TimeoutDecisionID, store.DecPending)
		closeIf(a.ConfirmDecisionID, store.DecPending)
		closeIf(a.DecisionID, store.DecAnswered)
	}
	if closedAny {
		h.broker.publish("decisions", "sessions", "comms")
	}
}

// afterRelayConfirmClose 在用户关闭防打断确认或不可送达待处理决策时同步取消换班授权并撤回下行指令（R-438 / R-470）。
func (h *Hub) afterRelayConfirmClose(ctx context.Context, d store.Decision, reason string) {
	switch d.RequestKind {
	case store.RequestRelayConfirm:
		a, err := h.store.GetRelayAuthByConfirmDecision(ctx, d.ID)
		if err != nil || a.Status != store.RelayAuthConfirmPending {
			return
		}
		_, _ = h.store.RejectRelayAuth(ctx, a.ID, strings.TrimSpace(reason))
		h.sessionChanged(a.TargetSession)
		h.broker.publish("sessions", "comms")
	case store.RequestRelayUndeliverable:
		a, err := h.store.GetRelayAuthByTimeoutDecision(ctx, d.ID)
		if err != nil {
			return
		}
		r := strings.TrimSpace(reason)
		if r == "" {
			r = "用户关闭了换班未送达提醒"
		}
		h.cancelRelayAuthAndDirective(ctx, a, r)
	}
}

func relayUndeliverableRejected(d store.Decision) bool {
	if d.Verdict == store.VerdictRejected || d.TimedOut {
		return true
	}
	ans := strings.TrimSpace(d.Answer)
	return ans == "暂不换班" || strings.HasPrefix(ans, "暂不换班") || ans == "拒绝" || strings.HasPrefix(ans, "拒绝")
}

func relayUndeliverableRequestText(d store.Decision) string {
	if relayUndeliverableRejected(d) {
		t := "暂不换班（用户已取消这条换班指令，纸鸢已拒绝授权并撤回待下发指令）"
		if note := answerNote(d.Answer, "暂不换班"); note != "" && note != "拒绝" {
			t += "。附言：" + note
		}
		return t
	}
	t := "已在终端处理（用户确认已在终端处理该换班指令）"
	if note := answerNote(d.Answer, "已在终端处理"); note != "" {
		t += "。附言：" + note
	}
	return t
}

func relayConfirmRequestText(d store.Decision) string {
	if d.Verdict == store.VerdictRejected {
		t := rejectedText("这条换班指令", answerNote(d.Answer, "拒绝"))
		return t + "。目标会话保持原状，不再下发换班指令。"
	}
	if d.Verdict == store.VerdictApproved {
		t := "批准（用户已确认换班指令，纸鸢已立即向目标会话下发执行）"
		if note := answerNote(d.Answer, "批准"); note != "" {
			t += "。附言：" + note
		}
		return t
	}
	return d.Answer
}

func relayTimeoutRequestText(d store.Decision) string {
	if d.Verdict == store.VerdictRejected {
		return rejectedText("重新下发换班指令", answerNote(d.Answer, "拒绝"))
	}
	if d.Verdict == store.VerdictApproved {
		return "批准（已重新下发换班指令）"
	}
	return d.Answer
}

// notifyHandoffOnlyRelayDone 在 Claude/Codex 会话收到换班指令并写完交接（不自动开新会话）后，回报发起主调度。
func (h *Hub) notifyHandoffOnlyRelayDone(ctx context.Context, target store.Session, fulfilled []store.RelayAuth) {
	for _, a := range fulfilled {
		if a.Kind != store.RelayDirectiveRelay || a.IssuerKind != "pm" {
			continue
		}
		if pmKey := h.resolveOnlinePM(ctx, a.ProjectID, a.IssuerSession); pmKey != "" {
			body := fmt.Sprintf("「%s」（%s，%s）已响应换班指令 %s 并写好交接（该工具只写交接，不自动开新会话）。后续可由新会话运行 %s 接手。",
				shownTitle(target), target.Key, target.Harness(), a.Code, takeoverCmd(target.Role))
			if d, derr := h.store.CreateDecision(ctx, store.Decision{
				Kind:       store.KindTell,
				ProjectID:  a.ProjectID,
				SessionKey: pmKey,
				AssignedBy: target.Key,
				FromRole:   target.Role,
				Question:   "换班交接已写好 " + a.Code,
				Answer:     body,
				FYI:        true,
			}); derr == nil {
				h.decisionsChanged(ctx, d)
			}
		}
	}
}

func (h *Hub) setRelayExemptPM(ctx context.Context, issuerKey, targetRef string, minutes int, extend bool, reason string, clear bool) (*relayExemptOut, error) {
	issuer, err := h.store.GetSession(ctx, strings.TrimSpace(issuerKey))
	if err != nil {
		return nil, apiErr(err)
	}
	if issuer.Role != roles.PM || issuer.RetiredAt != nil || issuer.State == store.StateEnded {
		return nil, huma.Error403Forbidden("仅在线主调度（pm）可批准或取消长任务换班豁免")
	}
	target, err := h.resolveProjectTargetSession(ctx, issuer.ProjectID, targetRef)
	if err != nil {
		return nil, err
	}
	return h.setRelayExempt(ctx, target.Key, minutes, extend, reason, issuer.Key, clear, true)
}

func (h *Hub) setRelayExempt(ctx context.Context, key string, minutes int, extend bool, reason, by string, clear, notifyTarget bool) (*relayExemptOut, error) {
	x, err := h.store.GetSession(ctx, strings.TrimSpace(key))
	if err != nil {
		return nil, apiErr(err)
	}
	if x.State == store.StateEnded {
		return nil, huma.Error409Conflict("会话已结束，无法设置长任务豁免")
	}
	if x.Tool == protocol.ToolDSH {
		return nil, huma.Error400BadRequest("DSH 会话无需设置长任务豁免")
	}
	now := time.Now().UTC()
	if clear {
		if err := h.store.SetRelayExempt(ctx, x.Key, nil, "", ""); err != nil {
			return nil, apiErr(err)
		}
	} else {
		if x.StoppedAt != nil || x.OfflineAt != nil || x.RetiredAt != nil {
			return nil, huma.Error409Conflict("会话已停下或退场，无法设置长任务豁免")
		}
		if minutes == 0 {
			minutes = relayExemptDefMinutes
		}
		if minutes < 1 || minutes > relayExemptMaxMinutes {
			return nil, huma.Error400BadRequest("长任务豁免时长须在 1 分钟至 7 天之间")
		}
		if err := checkFieldLimits("长任务换班豁免", checkHandoffField("豁免理由（reason）", reason)); err != nil {
			return nil, err
		}
		if _, err := h.store.ExtendRelayExempt(ctx, x.Key, time.Duration(minutes)*time.Minute, extend, strings.TrimSpace(reason), by, now); err != nil {
			return nil, apiErr(err)
		}
	}
	h.pushRelayExempt(ctx, x.DeviceID)
	h.sessionChanged(x.Key)
	h.broker.publish("sessions")
	updated, err := h.store.GetSession(ctx, x.Key)
	if err != nil {
		return nil, apiErr(err)
	}
	if notifyTarget && x.Key != by {
		msg := "主调度已取消你的长任务换班豁免，恢复按上下文阈值提醒换班。"
		if !clear && updated.RelayExemptUntil != nil {
			msg = fmt.Sprintf("主调度已批准你的长任务换班豁免（至 %s），期间不会催促换班，仅保留工具自身自动压缩。", updated.RelayExemptUntil.Local().Format("01-02 15:04"))
			if updated.RelayExemptReason != "" {
				msg += "理由：" + updated.RelayExemptReason + "。"
			}
		}
		_, _ = h.tellQuiet(ctx, x.Key, x.ProjectID, "", msg)
	}
	out := &relayExemptOut{}
	out.Body.Session = updated
	out.Body.RelayExemptUntil = updated.RelayExemptUntil
	out.Body.RelayExemptReason = updated.RelayExemptReason
	out.Body.RelayExemptBy = updated.RelayExemptBy
	return out, nil
}

// pushRelayExempt 把设备上当前未过期的长任务豁免会话全集下发给 daemon（R-437 / D-5932）。
func (h *Hub) pushRelayExempt(ctx context.Context, deviceID string) {
	if deviceID == "" {
		return
	}
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil {
		return
	}
	m, err := h.store.RelayExemptForDevice(ctx, deviceID, time.Now().UTC())
	if err != nil {
		h.log.Warn("查询会话长任务豁免状态失败", "err", err)
		return
	}
	c.send(protocol.Envelope{Type: protocol.MsgRelayExempt, RelayExempt: m})
}
