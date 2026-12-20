package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 上下文分级提醒配置、交接记录查询与定向交接认领（R-426 / R-640）。
// R-640 按 D-11072 第 7 点已删除 ks relay 及换班授权、延后、豁免、熔断、--fresh；
// 保留按 Harness 的 3 档上下文快满提醒配置、历史交接/停下记录读取与 ks takeover --handoff H-x 认领。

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

// CommsRelay 是通讯页时间线、右侧详情抽屉与会话详情共用的交接与停下指令记录视图。
type CommsRelay struct {
	Code            string     `json:"code" doc:"交接单编号（H-x）或指令编号（RA-x）"`
	DirectiveKind   string     `json:"directive_kind,omitempty" enum:"handoff,relay,role_handoff,stop,end" doc:"记录类别：handoff 交接单 / relay 历史指令 / role_handoff 交接指令 / stop 停下指令 / end 主调度或主助理直接结束会话（R-656）"`
	ProjectID       string     `json:"project_id"`
	ProjectName     string     `json:"project_name,omitempty"`
	Status          string     `json:"status" enum:"pending,completed,expired,canceled,confirm_pending,active,deferred,rejected,revoked" doc:"交接或指令状态"`
	RelaySeq        int        `json:"relay_seq" doc:"同一协作链的接任序号（#1 / #2 …）；指令未生成交接单时为 0"`
	Reason          string     `json:"reason,omitempty" doc:"触发原因（如 context_warn / context_advise / context_limit / manual）"`
	Fresh           bool       `json:"fresh,omitempty" doc:"历史干净交接标记"`
	Task            string     `json:"task,omitempty" doc:"附带新任务"`
	AuthCode        string     `json:"auth_code,omitempty" doc:"指令编号（RA-x）"`
	IssuerKey       string     `json:"issuer_key,omitempty" doc:"指令发起会话键"`
	AuthorizedBy    string     `json:"authorized_by,omitempty" doc:"指令发起人（会话名或「你」）"`
	AuthRole        string     `json:"auth_role,omitempty" doc:"指令发起人身份（pm / user）"`
	AuthReason      string     `json:"auth_reason,omitempty" doc:"指令理由"`
	DeferReason     string     `json:"defer_reason,omitempty" doc:"历史延后理由"`
	DeferredAt      *time.Time `json:"deferred_at,omitempty" doc:"历史延后时间"`
	TimeoutOutcome  string     `json:"timeout_outcome,omitempty" doc:"历史超时兜底落点"`
	ConfirmCode     string     `json:"confirm_code,omitempty" doc:"关联的网页待处理决策编号（D-x）"`
	RejectReason    string     `json:"reject_reason,omitempty" doc:"历史拒绝附言"`
	SpawnMode       string     `json:"spawn_mode,omitempty" doc:"开启方式：auto / headless / manual"`
	From            CommsPeer  `json:"from" doc:"原会话（交出方 / 指令目标会话）"`
	To              *CommsPeer `json:"to,omitempty" doc:"新会话（接任方）"`
	ToConvID        string     `json:"to_conv_id,omitempty" doc:"新会话的完整对话 ID"`
	ToShortID       string     `json:"to_short_id,omitempty" doc:"新会话的前 8 位短 ID（供 /resume 使用）"`
	ToTitle         string     `json:"to_title,omitempty" doc:"新会话标题"`
	ContextTokens   int        `json:"context_tokens" doc:"发起时的实测上下文 token 数"`
	ContextMax      int        `json:"context_max" doc:"上下文窗口上限（未知时为 0）"`
	Doing           string     `json:"doing,omitempty" doc:"做到一半的事"`
	Agreements      string     `json:"agreements,omitempty" doc:"口头约定"`
	Caveats         string     `json:"caveats,omitempty" doc:"注意事项"`
	Requirements    []string   `json:"requirements,omitempty" doc:"关联需求编号"`
	KeepOnlineUntil *time.Time `json:"keep_online_until,omitempty" doc:"锁定在线截止时间"`
	ResumeCmd       string     `json:"resume_cmd,omitempty" doc:"Antigravity 本窗口一键切换命令：/resume <8位短ID>"`
	ResumeFullCmd   string     `json:"resume_full_cmd,omitempty" doc:"Antigravity 另开窗口恢复命令：agy -r <完整ID>"`
	KeepWindowTip   bool       `json:"keep_window_tip,omitempty" doc:"是否需要提示保留原终端窗口"`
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

// buildRelayAuth 把统一指令记录（RA-x，含交接/停下及历史记录）转换为通讯页与会话详情共用的 CommsRelay 视图。
func (b *commsBuilder) buildRelayAuth(ctx context.Context, a store.RelayAuth) CommsRelay {
	targetPeer := b.peer(ctx, a.TargetSession, "", "")
	issuerKey := ""
	authBy := "你"
	authRole := a.IssuerRole
	if authRole == "" {
		authRole = a.IssuerKind
	}
	if a.IssuerKind == "system" {
		authBy = "纸鸢"
	} else if a.IssuerKind != "user" {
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
	case store.RelayDirectiveEnd:
		dirKind = "end"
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

// buildRelaysWithDirectives 合并交接单（H-x）与指令记录（RA-x），对已生成交接单的 RA-x 自动去重。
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
		Prompt        string             `json:"prompt" doc:"完整接任指引"`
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
		Summary: "按编号（H-x 或 RA-x）读取交接单或交接/停下指令详情"},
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
}

func (h *Hub) registerRelayAgent(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "agent-relay-takeover", Method: http.MethodPost, Path: "/api/agent/relay/{code}/takeover", Tags: []string{"agent"},
		Summary: "认领定向交接单（H-x）并完成事务过户、旧会话退场通知与同伴只告知通告"},
		func(ctx context.Context, in *relayTakeoverIn) (*relayTakeoverOut, error) {
			return h.takeoverRelay(ctx, in)
		})
}

func (h *Hub) takeoverRelay(ctx context.Context, in *relayTakeoverIn) (*relayTakeoverOut, error) {
	now := time.Now().UTC()
	newKey := strings.TrimSpace(in.Body.SessionKey)
	if caller := strings.TrimSpace(in.Body.CallerSession); caller != "" && caller != newKey {
		h.log.Warn("拒绝跨会话认领交接单", "caller", caller, "target", newKey, "handoff", in.Code)
		return nil, huma.Error403Forbidden(fmt.Sprintf("会话 %s 不能替另一个会话 %s 认领交接单：ks takeover --handoff 只能由当前会话自己执行", caller, newKey))
	}
	newSessBefore, err := h.store.GetSession(ctx, newKey)
	if err != nil {
		return nil, apiErr(err)
	}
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
			h.resolveResidentRoleAlert(ctx, newSess.ProjectID, newSess.Role)
		}
		// 主助理授权窗口随旧主助理卸下（与 setRole 一致）
		if hd.FromRole == roles.Aide {
			h.revokeGrantsOf(ctx, hd.FromSession, "原来的主助理已交接")
		}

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
			Question:   "交接单 " + hd.Code + " 已被接任",
			Answer:     exitNote,
		}); err == nil {
			h.decisionsChanged(ctx, d)
		} else {
			h.log.Warn("创建旧会话退场通知失败", "handoff", hd.Code, "err", err)
		}

		notifiedPeers = h.notifyRelayPeers(ctx, hd, oldSess, newSess, prePeers, now)

		if res.LinkedReqs > 0 {
			h.closeStaleNoOwner(ctx, "")
		}
		h.sessionChanged(hd.FromSession)
		h.sessionChanged(newSess.Key)
		h.broker.publish("sessions", "decisions", "comms", "requirements")
	}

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
		out.Body.Message = fmt.Sprintf("交接单 %s 已由当前会话完成接任。", hd.Code)
	} else {
		out.Body.Message = fmt.Sprintf("已接手交接单 %s，已过户身份/会话名/锁定在线/关联需求（%d 条）/待送达消息（%d 条），已通知旧会话退场并向 %d 位在线同伴发送只告知通告。",
			hd.Code, res.LinkedReqs, res.MovedPending, notifiedPeers)
	}
	return out, nil
}

func relayOldSessionExitNote(hd store.RelayHandoff, newSess store.Session, convID, shortID string) string {
	newTitle := hd.ToTitle
	if newTitle == "" {
		newTitle = shownTitle(newSess)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "交接单 %s 已由新会话「%s」（%s）接任。你的身份与锁定在线均已过户并解除，之后不要再挂 ks wait，纸鸢也不会再拦你结束本轮。\n",
		hd.Code, newTitle, newSess.Key)
	isAgy := knownToolKey(hd.FromTool, hd.FromSession) == protocol.ToolAgy || knownToolKey(hd.ToTool, newSess.Key) == protocol.ToolAgy
	if isAgy && convID != "" && hd.SpawnMode == store.RelaySpawnHeadless {
		b.WriteString("请在退场回复中告知用户：\n")
		fmt.Fprintf(&b, "1. 已交接给新会话「%s」（短 ID：%s，完整 ID：%s）；\n", newTitle, shortID, convID)
		b.WriteString("2. 新会话在后台运行，不依赖本终端窗口，关闭本窗口不影响运行；\n")
		fmt.Fprintf(&b, "3. 要在终端里接手新会话，先在工作台结束会话，再用 `agy -r %s` 打开；运行期间直接打开，两边的记录会互相覆盖。\n", convID)
	} else if isAgy && convID != "" {
		b.WriteString("请在退场回复中告知用户：\n")
		fmt.Fprintf(&b, "1. 已交接给新会话「%s」（短 ID：%s，完整 ID：%s）；\n", newTitle, shortID, convID)
		b.WriteString("2. 新会话正在当前进程后台运行，请勿关闭本终端窗口；\n")
		fmt.Fprintf(&b, "3. 直接在本窗口输入 `/resume %s` 即可切换查看（另开窗口可运行 `agy -r %s`）。\n", shortID, convID)
	} else {
		fmt.Fprintf(&b, "请在退场回复中简短告知用户：工作已由新会话「%s」（%s）继续，本会话现安全退场。\n", newTitle, newSess.Key)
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
		if strings.TrimSpace(hd.Task) != "" {
			doingBrief = oneLineClip(hd.Task, 80)
		} else {
			doingBrief = "继续推进当前任务"
		}
	}
	reasonDesc := relayReasonText(hd.Reason, hd.ContextTokens)
	body := fmt.Sprintf("交接通告（%s，只告知）：「%s」（%s）因%s已交接给新会话 %s，当前正在推进：%s。后续消息发往旧会话键也会自动重定向到新会话；不必回复。",
		hd.Code, oldName, hd.FromSession, reasonDesc, newSess.Key, doingBrief)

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
			h.log.Warn("发送同伴交接只告知通告失败", "peer", peerKey, "err", err)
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
		return "手动交接" + tok
	default:
		if reason != "" {
			return reason + tok
		}
		return "会话交接" + tok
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
		if h.codexQueueSessionEligible(ctx, newSess) {
			b.WriteString(codexQueueRolePrompt)
		}
		b.WriteString(codexFullAccessRolePrompt(newSess, newSess.Role))
	}

	fmt.Fprintf(&b, "\n## 交接单 %s（来自 %s）\n\n", hd.Code, hd.FromSession)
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
		fmt.Fprintf(&b, "- 交接间隙发给旧会话的 %d 条待送达消息已转交给你，稍后随下一轮或 ks wait 送达。\n", res.MovedPending)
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
			fmt.Fprintf(&b, "旧会话已收到退场通知。\n【立即行动】交接单中有进行中需求 %s（doing：%s）。请立即在本轮继续推进 %s，先动手执行下一步具体工作，不要结束本轮进入待命。\n", reqList, doingBrief, reqList)
		} else {
			fmt.Fprintf(&b, "旧会话已收到退场通知。\n【立即行动】交接单中有进行中事项（doing：%s）。请立即在本轮先继续推进上述事项，不要结束本轮进入待命。\n", doingBrief)
		}
		return b.String()
	}
	if task != "" {
		taskBrief := oneLineClip(task, 200)
		if reqs := protocol.ReqCodesIn(task); len(reqs) > 0 {
			reqList := strings.Join(reqs, "、")
			fmt.Fprintf(&b, "旧会话已收到退场通知。\n【立即行动】交接单附带新任务 %s（%s）。请立即在本轮开始推进 %s，不要结束本轮进入待命。\n", reqList, taskBrief, reqList)
		} else {
			fmt.Fprintf(&b, "旧会话已收到退场通知。\n【立即行动】交接单附带新任务（%s）。请立即在本轮开始推进上述新任务，不要结束本轮进入待命。\n", taskBrief)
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
	fmt.Fprintf(&b, "旧会话已收到退场通知。本次交接未填写进行中事项（doing 为空）：确认上述约定与注意事项无误后，请直接%s挂起待命，然后结束本轮等待调度。\n", how)
	return b.String()
}

// handleDeviceContextSync 供本机 daemon 同步确认写入实测上下文占用。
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
