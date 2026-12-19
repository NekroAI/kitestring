package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/protocol"
)

// 决策状态（requirements.md 4.2）。
const (
	DecPending   = "pending"   // 待答复决策
	DecAnswered  = "answered"  // 已决策待接收
	DecDelivered = "delivered" // 已接收
	DecClosed    = "closed"    // 已关闭（不再注入）
)

// 决策类型：agent 提出的决策；用户对需求的修改意见、留言（创建即为“已决策待接收”，沿用同一条送达通道）。
// 修改意见会把需求退回进行中并开启新一轮；留言只送达，不改需求状态。
const (
	KindDecision   = "decision"
	KindFeedback   = "feedback"
	KindNote       = "note"
	KindAssign     = "assign"      // 你把需求交给某个会话开始处理
	KindPlan       = "plan"        // 计划进展（开始处理、阶段通过 / 退回、未获批准），送达计划的负责会话
	KindQueue      = "queue"       // 会话空闲时整批送达的待开始需求（R-66）
	KindRole       = "role"        // 会话身份变更通知，例如 PM 被新会话接管（R-82）
	KindReviewTask = "review_task" // 你把需求交给审查员审查（R-88）：只送达，不改需求状态
	KindRelease    = "release"     // 放行记录（R-166）：PM / Adv 把草稿改为待开始，answer 是理由，assigned_by 是放行的会话；只留痕，不送达
	KindTell       = "tell"        // 会话之间的团队消息（R-135 / R-116）：开发交验收、给 PM 留言、开发上线；只送给 Agent，不进你的收件箱
	KindEdit       = "edit"        // 修改记录（R-134）：Agent 改了需求的标题 / 描述 / 验收标准 / 优先级 / 类型，blocks 里是改前改后；只留痕，不送达
	KindComment    = "comment"     // 会话留言（R-249）：会话在需求下写的细节，answer 是正文、answer_files 是附图、blocks 是表达块，assigned_by / from_role 是留言的会话和它当时的身份；进时间线，不送达
	// KindAssetReview（资源库的审核意见，R-351）定义在 assetreviews.go
)

// Decision 是一条待用户决策的问题。
type Decision struct {
	ID              string      `json:"id"`
	Code            string      `json:"code"`
	SessionKey      string      `json:"session_key,omitempty"`
	OriginSession   string      `json:"origin_session,omitempty"`
	AssignedBy      string      `json:"assigned_by,omitempty"`   // 交出需求的会话（PM 指派时为 PM，R-86）；你在网页上交出时为空
	SessionState    string      `json:"session_state,omitempty"` // 目标会话当前状态
	DeviceName      string      `json:"device_name,omitempty"`
	ProjectID       string      `json:"project_id,omitempty"`
	ProjectName     string      `json:"project_name,omitempty"`
	RequirementID   string      `json:"requirement_id,omitempty"`
	RequirementCode string      `json:"requirement_code,omitempty"`
	PlanID          string      `json:"plan_id,omitempty"`
	PlanCode        string      `json:"plan_code,omitempty"`
	Question        string      `json:"question"`
	Context         string      `json:"context"`
	Options         []string    `json:"options"`
	OptionFiles     [][]FileRef `json:"option_files"`  // 每个选项的效果图（与 options 一一对应），用于方案对比
	Approval        bool        `json:"approval"`      // 请你批准（选项固定为“批准 / 拒绝”，两种都可以附言）
	ContextFiles    []FileRef   `json:"context_files"` // 问题本身附带的图（例如待批准的方案图）
	// 可交互原型（R-197）：问题本身附的原型、每个选项的原型（与 options 一一对应，没有的为空列表）；固定在提出时那一版
	Prototypes       []Prototype    `json:"prototypes,omitempty"`
	OptionPrototypes [][]Prototype  `json:"option_prototypes,omitempty"`
	Blocks           []blocks.Block `json:"blocks,omitempty"` // 说明里附的表达块（R-97）
	// 要决策的点（R-112、R-433）：每个点是一个 options 块，标题是问题；用户逐点选择，Choices 与 PointNotes 均与之一一对应（Choices 为 -1 表示没选）。
	Points     []blocks.Block `json:"points,omitempty"`
	Choices    []int          `json:"choices,omitempty"`
	PointNotes []string       `json:"point_notes,omitempty" doc:"多点决策的逐点附言（R-433）：与 points 索引对应，空串表示该点无附言"`
	// Summary 是方案要点，每条一行（通常以需求编号开头）；有它时网页把完整说明折叠起来。
	Summary          []string   `json:"summary,omitempty"`
	Recommendation   string     `json:"recommendation"`
	RecOption        int        `json:"rec_option" doc:"推荐的是第几个选项（从 0 开始，-1 = 没有）：提问时明确给出，或推荐文字与某个选项完全相同（R-239）"`
	RecPick          *int       `json:"-"`           // 只用于创建：提问方明确给的推荐序号；CreateDecision 据此和推荐文字定 RecOption
	ShortTitle       string     `json:"short_title"` // 模型生成的短标题
	Kind             string     `json:"kind" enum:"decision,feedback,note,assign,plan,queue,role,review_task,tell,release,edit,comment,asset_review"`
	AnswerFiles      []FileRef  `json:"answer_files"`
	RequirementTitle string     `json:"requirement_title,omitempty"`
	Status           string     `json:"status"`
	Answer           string     `json:"answer"`
	Verdict          string     `json:"verdict" enum:",approved,rejected" doc:"批准类决策的结论（R-239）：作答时明确记下，approved 批准 / rejected 拒绝（含超时视为拒绝，另见 timed_out）；其它决策为空"`
	AnswerReason     string     `json:"answer_reason,omitempty" doc:"用户作答时附的一句话理由（可选，R-157）：没选推荐项时为什么；随答复送给提问的 Agent"`
	CreatedAt        time.Time  `json:"created_at"`
	AnsweredAt       *time.Time `json:"answered_at,omitempty"`
	DeliveredAt      *time.Time `json:"delivered_at,omitempty"`
	DeliveredTurn    string     `json:"delivered_turn,omitempty"`
	CloseReason      string     `json:"close_reason,omitempty"` // 撤回 / 关闭时写的原因（R-136）
	ReplacedBy       string     `json:"replaced_by,omitempty"`  // 取代它的决策编号，如 D-142（R-136）
	ClosedBy         string     `json:"closed_by,omitempty" doc:"撤回人（R-671）：会话撤回时记当时的身份和标题，如「主调度「kitestring-claude」」；用户在网页上关闭时为空"`
	// 风险档与参谋代答（R-163）：Risk 是提问方标的风险档（low / medium / high，空 = 没标，按 high 算）；
	// ProxyBy 非空表示是 Adv 在你的授权窗口内代答的：ProxyRisk 是代答时取的风险档（提问方与参谋判断中更高的一档），
	// ProxyAnswer 是代答原文；OverriddenAt 非空表示你推翻了代答，Answer 换成你的答复
	Risk string `json:"risk,omitempty" enum:"low,medium,high"`
	// Hard 是提问方标的硬规则类别（R-210）：product / design / semantics / permission / gate / irreversible / acceptance；
	// 标了就永不代答、风险档按 high。空 = 没标
	Hard         string     `json:"hard,omitempty" enum:"product,design,semantics,permission,gate,irreversible,acceptance"`
	ProxyBy      string     `json:"proxy_by,omitempty"`
	ProxyReason  string     `json:"proxy_reason,omitempty"`
	ProxyRisk    string     `json:"proxy_risk,omitempty"`
	ProxyAnswer  string     `json:"proxy_answer,omitempty"`
	ProxyAt      *time.Time `json:"proxy_at,omitempty"`
	OverriddenAt *time.Time `json:"overridden_at,omitempty"`
	// 决策后果链（R-154）：FromDecision 是提问方声明的来源决策（D-x），Overturns 为真表示这条推翻了它的结论，否则是接着它往下问
	FromDecision string `json:"from_decision,omitempty"`
	Overturns    bool   `json:"overturns,omitempty"`
	// Agent 的请求（R-169）：RequestKind 非空表示这是一条请求，也是批准类（approval = true）。
	// devs = PM 推荐开独立开发会话：RequestCount 是要开几个；ExpiresAt 到点仍没作答按规则视为拒绝，TimedOut 记下这种结局。
	// status = Agent 申请改需求状态（R-188）：RequestFrom 是申请时的状态，RequestTo 是目标状态；不限时。
	// 批准前需求状态被改动过，申请自动作废：Voided 为真，答复送回申请方。
	// working_style = 会话申请改「项目工作方式」（R-493）：RequestFrom 是申请时的全文，RequestTo 是申请改成的全文；
	// 批准后纸鸢写入决策所属项目，批准前项目工作方式已被改动则作废。
	RequestKind  string            `json:"request_kind,omitempty" enum:"devs,status,secret,relay_confirm,relay_timeout,relay_undeliverable,working_style,hook_create,hook_rule,discuss,share_scope,session_start,tool_permission"`
	RequestCount int               `json:"request_count,omitempty"`
	StartMeta    *StartSessionMeta `json:"start_meta,omitempty" doc:"推荐开会话或超限并发审批的结构化启动参数（R-627）"`
	PermMeta     *ToolPermMeta     `json:"perm_meta,omitempty" doc:"纸鸢开启的 agy 会话越界操作授权请求元数据（R-639）"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	TimedOut     bool       `json:"timed_out,omitempty"`
	RequestFrom  string     `json:"request_from,omitempty" doc:"改状态申请（R-188）：申请时需求的状态；改项目工作方式申请（R-493）：申请时的全文"`
	RequestTo    string     `json:"request_to,omitempty" doc:"改状态申请（R-188）：申请改成的状态；改项目工作方式申请（R-493）：申请改成的全文"`
	Voided       bool       `json:"voided,omitempty" doc:"改状态申请（R-188）：批准前需求状态已被改动，申请自动作废；改项目工作方式申请（R-493）：批准前项目工作方式已被改动"`
	// ByTitle：写这条记录的会话当时的标题（R-195）——修改、放行、指派记 assigned_by 的，Agent 提的决策记提问会话的；旧记录为空
	ByTitle string `json:"by_title,omitempty" doc:"写这条记录的会话当时的标题快照（R-195）：修改 / 放行 / 指派是 assigned_by，决策是提问的会话"`
	// 团队消息（R-191）：AssignedBy 是发消息的会话，FromRole 是它当时的身份；FromAgent 是发消息的子任务的 agent_id，
	// 主线程发的为空；ReplyTo 是这条回复的那条团队消息的 ID
	FromRole  string `json:"from_role,omitempty" doc:"团队消息（R-191）：发消息的会话当时的身份；Agent 提的决策（R-245 起）是提问会话当时的身份"`
	FromAgent string `json:"from_agent,omitempty" doc:"团队消息（R-191）：发消息的子任务的 agent_id；会话主线程发的为空"`
	ReplyTo   string `json:"reply_to,omitempty" doc:"团队消息（R-191）：这条回复的团队消息 ID"`
	// 团队消息（R-249）：FYI 为真是「只告知」，不唤醒对方挂着的 ks wait、不清除待命超时（取代原来用标题 QuietTellQuestion 区分）；
	// BroadcastID 非空表示这条是一次广播拆给某个收件人的那一行，同一次广播的各行共用它
	FYI         bool   `json:"fyi,omitempty" doc:"团队消息（R-249）：只告知，不唤醒对方挂着的 ks wait"`
	BroadcastID string `json:"broadcast_id,omitempty" doc:"团队消息（R-249）：一次广播拆成每个收件人一行，同一次广播共用这个 ID"`
	// Guest：所有者放入需求的访客留言（R-281）的来源；其它记录为空
	Guest *GuestOrigin `json:"guest,omitempty" doc:"访客留言的来源（R-281）：所有者从分享的待收队列放入的留言才有"`
	// 身份下线通知（R-319）：AboutKey / AboutRole 是消息说的那个下线 / 交出身份的会话和身份；转送时据此注明「已由 X 接任」
	AboutKey  string `json:"about_key,omitempty" doc:"团队消息（R-319）：消息说的是哪个会话下线 / 不再担任身份"`
	AboutRole string `json:"about_role,omitempty" doc:"团队消息（R-319）：那个会话下线时的身份"`
	// 统一会话工作区网页消息控制字段（R-905）：幂等键、乐观锁版本、引用预览、原子领取/撤回时间戳、送达阶段。
	ClientReqID     string     `json:"client_request_id,omitempty"`
	Version         int        `json:"version,omitempty"`
	Quote           *QuoteRef  `json:"quote,omitempty"`
	ClaimedAt       *time.Time `json:"claimed_at,omitempty"`
	WithdrawnAt     *time.Time `json:"withdrawn_at,omitempty"`
	DeliveryStage   string     `json:"delivery_stage,omitempty"`
	LegacySentAt    *time.Time `json:"-"`
	ClaimedDevice   string     `json:"-"`
	ClaimedInstance string     `json:"-"`
	ClaimToken      string     `json:"-"`
}

// QuoteRef 是网页引用回复的结构化预览（限制长度，仅含公开对话片段，不含内部记录或凭据，R-905）。
type QuoteRef struct {
	ID      string `json:"id"`
	Role    string `json:"role,omitempty" enum:",user,assistant"`
	Preview string `json:"preview"`
}

// snapDecision 给刚写入的记录补上会话标题快照（R-195）。
func snapDecision(ctx context.Context, t *sql.Tx, id, key string) error {
	title, _ := sessionSnap(ctx, t, key)
	if title == "" {
		return nil
	}
	_, err := t.ExecContext(ctx, `UPDATE decisions SET by_title = ? WHERE id = ?`, title, id)
	return err
}

// RequestDevs：PM 推荐开独立开发会话（R-169）。
const RequestDevs = "devs"

// RequestStatus：Agent 申请改需求状态（R-188）。
const RequestStatus = "status"

// RequestSecret：会话申请凭据（R-295）：用户在抽屉里填值并保存授权，或拒绝；不能代答，也不能直接点「批准」。
const RequestSecret = "secret"

// RequestRelayConfirm：主调度向近 10 分钟内有用户亲手输入的会话下发换班指令，转入网页「待处理」待用户确认（R-438 / D-5932）。
const RequestRelayConfirm = "relay_confirm"

// RequestRelayTimeout：换班指令超时未执行且无在线主调度可回报（或由用户发起），转入网页「待处理」兜底（R-438）。
const RequestRelayTimeout = "relay_timeout"

// RequestRelayUndeliverable：换班指令因目标空闲未待命且无法自动唤醒，转入网页「待处理」由用户在终端处理或取消（R-470）。
const RequestRelayUndeliverable = "relay_undeliverable"

// RequestWorkingStyle：会话申请改「项目工作方式」（R-493）——用户批准后纸鸢写入决策所属项目，拒绝不改。
const RequestWorkingStyle = "working_style"

// RequestHookCreate：会话申请开通外部事件接收地址（R-507）——用户批准后生成接收地址和密钥存为凭据。
const RequestHookCreate = "hook_create"

// RequestHookRule：会话新增或修改含唤醒动作的规则（R-507）——用户批准后规则生效，拒绝或待批前视为不存在。
const RequestHookRule = "hook_rule"

// RequestDiscuss：会话提分享申请（含讨论，R-556）——用户在审批卡上可改后批准，批准后纸鸢建分享、访客邀请和讨论。
const RequestDiscuss = "discuss"

// RequestShareScope：讨论里的会话申请修改分享范围（R-621）——只把内容加进讨论绑定的分享；用户在审批卡上可增减后批准，
// 批准后纸鸢改分享范围，结果送回申请的会话。RequestFrom 是讨论 ID，RequestTo 是申请内容（JSON，批准时换成实际加进去的）。
const RequestShareScope = "share_scope"

// RequestSessionStart：目标设备同时运行的自动开启会话已达上限时，转入网页「待处理」的限时审批请求（R-627 / D-11072 #8，30 分钟未批视为拒绝）。
const RequestSessionStart = "session_start"

// RequestToolPermission：纸鸢开启的 agy 会话触发越界或高风险操作时的授权请求（R-639 / D-11072 #5）。
// 仅限用户本人批准或拒绝，访客、分享、讨论与主助理均不可代批；超时自动按拒绝处理。
const RequestToolPermission = "tool_permission"

// ToolPermMeta 保存纸鸢开启会话的越界操作授权请求结构化元数据（R-639）。
type ToolPermMeta struct {
	PermID     string                `json:"perm_id"`
	DeviceID   string                `json:"device_id,omitempty"`
	SessionKey string                `json:"session_key,omitempty"`
	ToolCallID string                `json:"tool_call_id,omitempty"`
	ToolName   string                `json:"tool_name,omitempty"`
	ToolKind   string                `json:"tool_kind,omitempty"`
	Title      string                `json:"title,omitempty"`
	Summary    string                `json:"summary,omitempty"`
	RawInput   string                `json:"raw_input,omitempty"`
	Reason     string                `json:"reason,omitempty"`
	Mode       string                `json:"mode,omitempty"`
	Options    []protocol.PermOption `json:"options,omitempty"`
	ChosenID   string                `json:"chosen_id,omitempty"`
}

// StartSessionMeta 保存推荐开会话（devs）或超限审批（session_start）的结构化启动参数（R-627），
// 遵守原则第 11 条：不靠解析正文文本，审批时允许用户覆盖目标设备与工具。
type StartSessionMeta struct {
	Role        string `json:"role,omitempty"`
	Tool        string `json:"tool,omitempty"`
	Model       string `json:"model,omitempty"`
	DeviceID    string `json:"device_id,omitempty"`
	DeviceName  string `json:"device_name,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	Worktree    bool   `json:"worktree,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Task        string `json:"task,omitempty"`
	HandoffCode string `json:"handoff_code,omitempty"`
	Work        string `json:"work,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Duration    string `json:"duration,omitempty"`
	Count       int    `json:"count,omitempty"`
	ActiveNow   int    `json:"active_now,omitempty"`
	MaxLimit    int    `json:"max_limit,omitempty"`
	// Launch 是发起时目标设备上该工具的运行方式（rex / exec / acp）；批准时若已改变，要求重新发起。
	Launch string `json:"launch,omitempty"`
}

// VoidAnswer 是作废的改状态申请写进 answer 的文字；送给申请方的完整说明由 hub 拼。
const VoidAnswer = "已作废"

func decCode(seq int) string { return "D-" + strconv.Itoa(seq) }

// decCodeFor 按记录类型生成编号：团队消息用 M-，决策、需求留言等仍用 D-（R-638）。
func decCodeFor(kind string, seq int) string {
	if kind == KindTell {
		return "M-" + strconv.Itoa(seq)
	}
	return decCode(seq)
}

// parseDecRef 把 M-12 / D-12 / 12 解析为 decisions 表序号；M- 与旧的 D- 写法都认，指向同一条（R-638）。
func parseDecRef(ref string) (int, bool) {
	if seq, ok := parseRef(ref, "M"); ok {
		return seq, true
	}
	return parseRef(ref, "D")
}

const decSelect = `SELECT x.id, x.seq, COALESCE(x.session_key, ''), COALESCE(x.origin_session, ''), COALESCE(s.state, ''), COALESCE(dv.name, ''),
	COALESCE(x.project_id, ''), COALESCE(p.name, ''), COALESCE(x.requirement_id, ''), COALESCE(r.seq, 0), COALESCE(r.title, ''),
	x.question, x.context, x.blocks, x.points, x.summary, x.choices, x.options, x.option_files, x.approval, x.context_files, x.recommendation, x.short_title, x.kind, x.answer_files, x.status, x.answer, x.created_at, x.answered_at, x.delivered_at, x.delivered_turn,
	COALESCE(x.plan_id, ''), COALESCE(pl.seq, 0), x.assigned_by, x.close_reason, x.replaced_by, x.closed_by,
	x.risk, x.proxy_by, x.proxy_reason, x.proxy_risk, x.proxy_answer, x.proxy_at, x.overridden_at, x.from_decision, x.overturns, x.answer_reason,
	x.request_kind, x.request_count, x.expires_at, x.timed_out, x.request_from, x.request_to, x.request_voided, x.by_title, x.from_role, x.from_agent, x.reply_to, x.verdict, x.rec_option, x.hard, x.fyi, x.broadcast_id, x.guest, x.prototypes, x.option_prototypes, x.about_key, x.about_role, x.point_notes, x.request_meta,
	x.client_req_id, x.version, x.quote_json, x.claimed_at, x.withdrawn_at, x.delivery_stage,
	x.legacy_sent_at, x.claimed_device, x.claimed_instance, x.claim_token
	FROM decisions x
	LEFT JOIN sessions s ON s.key = x.session_key
	LEFT JOIN devices dv ON dv.id = s.device_id
	LEFT JOIN projects p ON p.id = x.project_id
	LEFT JOIN requirements r ON r.id = x.requirement_id
	LEFT JOIN plans pl ON pl.id = x.plan_id`

func scanDec(row interface{ Scan(...any) error }) (Decision, error) {
	var d Decision
	var seq, rseq, pseq int
	var options, optFiles, ctxFiles, created, files, bs, points, summary, choices, pointNotes string
	var answered, delivered sql.NullString
	var proxyAt, overAt, expires, guest, protos, optProtos, reqMeta, quoteJSON, claimedAt, withdrawnAt, legacySentAt string
	err := row.Scan(&d.ID, &seq, &d.SessionKey, &d.OriginSession, &d.SessionState, &d.DeviceName, &d.ProjectID, &d.ProjectName, &d.RequirementID, &rseq, &d.RequirementTitle,
		&d.Question, &d.Context, &bs, &points, &summary, &choices, &options, &optFiles, &d.Approval, &ctxFiles, &d.Recommendation, &d.ShortTitle, &d.Kind, &files, &d.Status, &d.Answer, &created, &answered, &delivered, &d.DeliveredTurn,
		&d.PlanID, &pseq, &d.AssignedBy, &d.CloseReason, &d.ReplacedBy, &d.ClosedBy,
		&d.Risk, &d.ProxyBy, &d.ProxyReason, &d.ProxyRisk, &d.ProxyAnswer, &proxyAt, &overAt, &d.FromDecision, &d.Overturns, &d.AnswerReason,
		&d.RequestKind, &d.RequestCount, &expires, &d.TimedOut, &d.RequestFrom, &d.RequestTo, &d.Voided, &d.ByTitle, &d.FromRole, &d.FromAgent, &d.ReplyTo, &d.Verdict, &d.RecOption, &d.Hard, &d.FYI, &d.BroadcastID, &guest, &protos, &optProtos, &d.AboutKey, &d.AboutRole, &pointNotes, &reqMeta,
		&d.ClientReqID, &d.Version, &quoteJSON, &claimedAt, &withdrawnAt, &d.DeliveryStage,
		&legacySentAt, &d.ClaimedDevice, &d.ClaimedInstance, &d.ClaimToken)
	if d.Version <= 0 {
		d.Version = 1
	}
	if quoteJSON != "" {
		d.Quote = blocks.Decode[QuoteRef](quoteJSON)
	}
	d.ClaimedAt = parseNullTS(sql.NullString{String: claimedAt, Valid: claimedAt != ""})
	d.WithdrawnAt = parseNullTS(sql.NullString{String: withdrawnAt, Valid: withdrawnAt != ""})
	d.LegacySentAt = parseNullTS(sql.NullString{String: legacySentAt, Valid: legacySentAt != ""})
	if reqMeta != "" {
		if d.RequestKind == RequestToolPermission {
			d.PermMeta = blocks.Decode[ToolPermMeta](reqMeta)
		} else {
			d.StartMeta = blocks.Decode[StartSessionMeta](reqMeta)
		}
	}
	d.Prototypes = parseProtos(protos)
	if x := blocks.Decode[[][]Prototype](optProtos); x != nil {
		d.OptionPrototypes = *x
	}
	if guest != "" {
		d.Guest = blocks.Decode[GuestOrigin](guest)
	}
	d.ExpiresAt = parseNullTS(sql.NullString{String: expires, Valid: expires != ""})
	d.Code = decCodeFor(d.Kind, seq)
	d.ProxyAt = parseNullTS(sql.NullString{String: proxyAt, Valid: proxyAt != ""})
	d.OverriddenAt = parseNullTS(sql.NullString{String: overAt, Valid: overAt != ""})
	if pseq > 0 {
		d.PlanCode = planCode(pseq)
	}
	d.AnswerFiles = parseFiles(files)
	if rseq > 0 {
		d.RequirementCode = reqCode(rseq)
	}
	d.Options = []string{}
	_ = json.Unmarshal([]byte(options), &d.Options)
	if d.Approval && len(d.Options) == 0 { // 旧数据：自动生成的批准类决策 options 存成了 null（R-559）
		d.Options = ApprovalOptions()
	}
	d.OptionFiles = [][]FileRef{}
	_ = json.Unmarshal([]byte(optFiles), &d.OptionFiles)
	d.ContextFiles = parseFiles(ctxFiles)
	if b := blocks.Decode[[]blocks.Block](bs); b != nil {
		d.Blocks = *b
	}
	if p := blocks.Decode[[]blocks.Block](points); p != nil {
		d.Points = *p
	}
	if x := blocks.Decode[[]string](summary); x != nil {
		d.Summary = *x
	}
	if c := blocks.Decode[[]int](choices); c != nil {
		d.Choices = *c
	}
	if pn := blocks.Decode[[]string](pointNotes); pn != nil {
		d.PointNotes = *pn
	}
	d.CreatedAt = parseTS(created)
	d.AnsweredAt = parseNullTS(answered)
	d.DeliveredAt = parseNullTS(delivered)
	return d, err
}

// CreateDecision 新建待答复决策项。
func (s *Store) CreateDecision(ctx context.Context, d Decision) (Decision, error) {
	if strings.TrimSpace(d.Question) == "" {
		return d, errors.New("问题不能为空")
	}
	if d.Approval && len(d.Options) == 0 {
		d.Options = ApprovalOptions() // 批准类决策一律「批准 / 拒绝」两项（R-559）
	}
	opts, _ := json.Marshal(d.Options)
	id := protocol.NewID()
	err := s.tx(ctx, func(t *sql.Tx) error {
		var seq int
		if err := t.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM decisions`).Scan(&seq); err != nil {
			return err
		}
		n := now()
		if d.Kind == KindFeedback || d.Kind == KindNote || d.Kind == KindAssign || d.Kind == KindPlan || d.Kind == KindQueue || d.Kind == KindRole || d.Kind == KindReviewTask || d.Kind == KindTell || d.Kind == KindAssetReview {
			// 修改意见：用户写下即为答复，直接进入“已决策待接收”。
			stage := d.DeliveryStage
			if stage == "" && d.Kind == KindNote {
				stage = "saved"
			}
			ver := d.Version
			if ver <= 0 {
				ver = 1
			}
			_, err := t.ExecContext(ctx, `INSERT INTO decisions(id, seq, session_key, origin_session, project_id, requirement_id, plan_id, question, context, options, recommendation, kind, status, answer, answer_files, answered_at, created_at, assigned_by, from_role, from_agent, reply_to, fyi, broadcast_id, about_key, about_role, client_req_id, version, quote_json, delivery_stage) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, '[]', '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, seq, nullStr(d.SessionKey), nullStr(d.SessionKey), nullStr(d.ProjectID), nullStr(d.RequirementID), nullStr(d.PlanID), d.Question, d.Context, d.Kind, DecAnswered, d.Answer, filesJSON(d.AnswerFiles), n, n, d.AssignedBy, d.FromRole, d.FromAgent, d.ReplyTo, QuietKind(d.Kind) && d.FYI, d.BroadcastID, d.AboutKey, d.AboutRole, d.ClientReqID, ver, blocks.Encode(d.Quote), stage)
			if err != nil {
				return err
			}
			if d.SessionKey != "" && !(QuietKind(d.Kind) && d.FYI) {
				// 点名送给它的（指派、排队送达、留言、团队消息、身份通知）：待命超时的开发恢复正常（R-229）
				if _, err := t.ExecContext(ctx, `UPDATE sessions SET idle_at = '' WHERE key = ? AND idle_at <> ''`, d.SessionKey); err != nil {
					return err
				}
			}
			return snapDecision(ctx, t, id, d.AssignedBy)
		}
		optFiles := d.OptionFiles
		if optFiles == nil {
			optFiles = [][]FileRef{}
		}
		of, _ := json.Marshal(optFiles)
		expires := ""
		if d.ExpiresAt != nil {
			expires = ts(*d.ExpiresAt)
		}
		rec := RecOption(d.Options, d.Recommendation, d.RecPick)
		if d.Approval {
			rec = -1
		}
		metaJSON := blocks.Encode(d.StartMeta)
		if d.RequestKind == RequestToolPermission {
			metaJSON = blocks.Encode(d.PermMeta)
		}
		_, err := t.ExecContext(ctx, `INSERT INTO decisions(id, seq, session_key, origin_session, project_id, requirement_id, question, context, blocks, points, summary, options, option_files, approval, context_files, recommendation, status, created_at, risk, from_decision, overturns, request_kind, request_count, expires_at, request_from, request_to, rec_option, hard, from_role, prototypes, option_prototypes, request_meta) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, seq, nullStr(d.SessionKey), nullStr(d.SessionKey), nullStr(d.ProjectID), nullStr(d.RequirementID), d.Question, d.Context, blocks.Encode(d.Blocks), blocks.Encode(d.Points), blocks.Encode(d.Summary), string(opts), string(of), d.Approval, filesJSON(d.ContextFiles), d.Recommendation, DecPending, n, d.Risk, d.FromDecision, d.FromDecision != "" && d.Overturns, d.RequestKind, d.RequestCount, expires, d.RequestFrom, d.RequestTo, rec, d.Hard, d.FromRole, protosJSON(d.Prototypes), blocks.Encode(d.OptionPrototypes), metaJSON)
		if err != nil {
			return err
		}
		return snapDecision(ctx, t, id, d.SessionKey)
	})
	if err != nil {
		return d, err
	}
	return s.GetDecision(ctx, id)
}

// GetDecision 按 ID、D-编号或 M-编号读取决策 / 团队消息。
func (s *Store) GetDecision(ctx context.Context, ref string) (Decision, error) {
	var row *sql.Row
	if seq, ok := parseDecRef(ref); ok {
		row = s.db.QueryRowContext(ctx, decSelect+` WHERE x.seq = ?`, seq)
	} else {
		row = s.db.QueryRowContext(ctx, decSelect+` WHERE x.id = ?`, ref)
	}
	d, err := scanDec(row)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// ListDecisions 列出决策，statuses 为空表示全部。
func (s *Store) ListDecisions(ctx context.Context, statuses []string, limit int) ([]Decision, error) {
	q := decSelect
	var args []any
	if len(statuses) > 0 {
		q += ` WHERE x.status IN (?` + strings.Repeat(", ?", len(statuses)-1) + `)`
		for _, st := range statuses {
			args = append(args, st)
		}
	}
	q += ` ORDER BY x.seq DESC LIMIT ?`
	args = append(args, limit)
	return s.queryDecs(ctx, q, args...)
}

// ListDecisionsKind 是 ListDecisions(statuses, limit) 里 kind 为 kind 的那些（顺序相同）：在库里按种类过滤，
// 不把最近上千条决策整行读出来再在内存里挑（R-382：每分钟的巡查这样读，占着读连接一两秒）。
func (s *Store) ListDecisionsKind(ctx context.Context, statuses []string, limit int, kind string) ([]Decision, error) {
	inner, args := decWindow(statuses, limit)
	return s.queryDecs(ctx, decSelect+` WHERE x.seq IN (`+inner+`) AND x.kind = ? ORDER BY x.seq DESC`, append(args, kind)...)
}

// LatestPlanNotes：ListDecisions(statuses, limit) 里计划进展（kind = plan）每个计划最新一条的编号（计划 ID → seq）。
func (s *Store) LatestPlanNotes(ctx context.Context, statuses []string, limit int) (map[string]int, error) {
	inner, args := decWindow(statuses, limit)
	rows, err := s.db.QueryContext(ctx, `SELECT plan_id, MAX(seq) FROM decisions WHERE seq IN (`+inner+`) AND kind = ? AND COALESCE(plan_id, '') <> '' GROUP BY plan_id`, append(args, KindPlan)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var seq int
		if err := rows.Scan(&id, &seq); err != nil {
			return nil, err
		}
		out[id] = seq
	}
	return out, rows.Err()
}

// decWindow 是 ListDecisions(statuses, limit) 选中的那些决策编号的子查询。
func decWindow(statuses []string, limit int) (string, []any) {
	q := `SELECT seq FROM decisions`
	var args []any
	if len(statuses) > 0 {
		q += ` WHERE status IN (?` + strings.Repeat(", ?", len(statuses)-1) + `)`
		for _, st := range statuses {
			args = append(args, st)
		}
	}
	return q + ` ORDER BY seq DESC LIMIT ?`, append(args, limit)
}

func (s *Store) queryDecs(ctx context.Context, q string, args ...any) ([]Decision, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Decision{}
	for rows.Next() {
		d, err := scanDec(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// AnswerDecision 记录用户答复，状态进入“已决策待接收”。已接收的决策允许改答，会重新进入待接收。
func (s *Store) AnswerDecision(ctx context.Context, ref, answer string, files []FileRef) (Decision, error) {
	return s.AnswerDecisionPoints(ctx, ref, answer, files, nil, nil, "", "")
}

// normPointNotes 规整逐点附言（R-433）：与 points 索引对应、去首尾空白；全空时返回 nil。
func normPointNotes(n int, in []string) []string {
	if n <= 0 || len(in) == 0 {
		return nil
	}
	out := make([]string, n)
	has := false
	for i := 0; i < n && i < len(in); i++ {
		if s := strings.TrimSpace(in[i]); s != "" {
			out[i] = s
			has = true
		}
	}
	if !has {
		return nil
	}
	return out
}

// AnswerDecisionPoints 作答；choices 是逐点的选择（R-112），pointNotes 是逐点附言（R-433），没有要决策的点时为 nil；
// reason 是可选的一句话理由（R-157），去空白、最多 200 字，改答时以最新一次为准。
// verdict 是批准类决策的结论（VerdictApproved / VerdictRejected，R-239），由作答方明确给出；
// 旧客户端没给时按所选选项（答复开头的「批准 / 拒绝」）定一次并存下。非批准类决策忽略。
func (s *Store) AnswerDecisionPoints(ctx context.Context, ref, answer string, files []FileRef, choices []int, pointNotes []string, reason, verdict string) (Decision, error) {
	d, err := s.GetDecision(ctx, ref)
	if err != nil {
		return d, err
	}
	if d.Status == DecClosed {
		return d, fmt.Errorf("%s 已关闭", d.Code)
	}
	if d.TimedOut {
		return d, fmt.Errorf("%s 已超时，按规则视为拒绝；需要的话请 Agent 重新提", d.Code)
	}
	answer = FillApprovalAnswer(d, answer, verdict)
	if strings.TrimSpace(answer) == "" && len(files) == 0 {
		return d, errors.New("答复不能为空")
	}
	// 你给参谋代答过的决策重新作答 = 推翻代答（R-163）：记下推翻时间，代答原文留在 proxy_answer
	n := now()
	_, reason = NormShelveReason("", reason)
	verdict = answerVerdict(d, answer, verdict)
	pnotes := normPointNotes(len(d.Points), pointNotes)
	_, err = s.db.ExecContext(ctx, `UPDATE decisions SET status = ?, answer = ?, answer_reason = ?, answer_files = ?, choices = ?, point_notes = ?, answered_at = ?, delivered_at = NULL, delivered_turn = '', verdict = ?,
		overridden_at = CASE WHEN proxy_by <> '' THEN ? ELSE overridden_at END WHERE id = ?`, DecAnswered, answer, reason, filesJSON(files), blocks.Encode(choices), blocks.Encode(pnotes), n, verdict, n, d.ID)
	if err != nil {
		return d, err
	}
	if d.SessionKey != "" { // 答复送回提问方：待命超时的开发恢复正常（R-229）
		if _, err := s.ClearIdle(ctx, d.SessionKey); err != nil {
			return d, err
		}
	}
	if s.OnWaitSettled != nil {
		s.OnWaitSettled(d.Code) // 在等这条决策的受阻需求自动解除（R-269）
	}
	return s.GetDecision(ctx, d.ID)
}

// FillApprovalAnswer：批准类决策带明确结论（approved / rejected）而正文为空时，补「批准」/「拒绝」（R-559），
// 不再因为没有附言被拒收；其他情况原样返回。
func FillApprovalAnswer(d Decision, answer, verdict string) string {
	if !d.Approval || strings.TrimSpace(answer) != "" {
		return answer
	}
	switch verdict {
	case VerdictApproved:
		return "批准"
	case VerdictRejected:
		return "拒绝"
	}
	return answer
}

// answerVerdict：批准类决策这次作答的结论。明确给出的为准；没给（旧客户端）时按所选选项文字定一次。
func answerVerdict(d Decision, answer, verdict string) string {
	if !d.Approval {
		return ""
	}
	if verdict == VerdictApproved || verdict == VerdictRejected {
		return verdict
	}
	return legacyVerdict(answer)
}

// ExpireRequest：限时请求到点仍没作答，按规则视为拒绝（R-169）——写入 answer、标记 timed_out，进入“已决策待接收”送给提问方。
// 已作答、已关闭、没到期的不动，返回 ok = false。
func (s *Store) ExpireRequest(ctx context.Context, id, answer string) (Decision, bool, error) {
	d0, err := s.GetDecision(ctx, id)
	if err != nil {
		return d0, false, err
	}
	if d0.RequestKind == "" || d0.ExpiresAt == nil || time.Now().Before(*d0.ExpiresAt) || d0.Status != DecPending {
		return d0, false, nil
	}
	res, err := s.db.ExecContext(ctx, `UPDATE decisions SET status = ?, answer = ?, timed_out = 1, verdict = ?, answered_at = ?, delivered_at = NULL, delivered_turn = ''
		WHERE id = ? AND status = ?`, DecAnswered, answer, VerdictRejected, now(), d0.ID, DecPending)
	if err != nil {
		return Decision{}, false, err
	}
	k, _ := res.RowsAffected()
	if k > 0 && s.OnWaitSettled != nil {
		s.OnWaitSettled(d0.Code)
	}
	d, err := s.GetDecision(ctx, id)
	return d, k > 0, err
}

// PendingStatusRequest 返回需求上还在等用户批准的改状态申请（R-188）；没有时 ok = false。
func (s *Store) PendingStatusRequest(ctx context.Context, reqID string) (Decision, bool, error) {
	list, err := s.queryDecs(ctx, decSelect+` WHERE x.status = ? AND x.request_kind = ? AND x.requirement_id = ? ORDER BY x.seq LIMIT 1`, DecPending, RequestStatus, reqID)
	if err != nil || len(list) == 0 {
		return Decision{}, false, err
	}
	return list[0], true, nil
}

// voidStatusRequests 在事务里作废需求上还在等的改状态申请（需求状态被改动了，R-188），返回作废的决策 ID。
// 作废 = 进入「已决策待接收」、标 request_voided，送回申请方。
func voidStatusRequests(ctx context.Context, t *sql.Tx, reqID string) ([]string, error) {
	rows, err := t.QueryContext(ctx, `SELECT id FROM decisions WHERE requirement_id = ? AND request_kind = ? AND status = ?`, reqID, RequestStatus, DecPending)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	n := now()
	for _, id := range ids {
		if _, err := t.ExecContext(ctx, `UPDATE decisions SET status = ?, answer = ?, request_voided = 1, answered_at = ?, delivered_at = NULL, delivered_turn = '' WHERE id = ? AND status = ?`,
			DecAnswered, VoidAnswer, n, id, DecPending); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

// VoidStatusRequest 作废一条还在等的改状态申请（用户批准时发现需求状态已变，R-188）。
func (s *Store) VoidStatusRequest(ctx context.Context, id string) (Decision, error) {
	return s.voidRequest(ctx, id, RequestStatus)
}

// VoidWorkingStyleRequest 作废一条还在等的改项目工作方式申请（用户批准时发现项目工作方式已变，R-493）。
func (s *Store) VoidWorkingStyleRequest(ctx context.Context, id string) (Decision, error) {
	return s.voidRequest(ctx, id, RequestWorkingStyle)
}

// SetRequestTo 改一条请求的 request_to（R-621：申请修改分享范围批准时记下实际加进去的内容）。
func (s *Store) SetRequestTo(ctx context.Context, id, to string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE decisions SET request_to = ? WHERE id = ?`, to, id)
	return err
}

func (s *Store) voidRequest(ctx context.Context, id, kind string) (Decision, error) {
	_, err := s.db.ExecContext(ctx, `UPDATE decisions SET status = ?, answer = ?, request_voided = 1, answered_at = ?, delivered_at = NULL, delivered_turn = '' WHERE id = ? AND status = ? AND request_kind = ?`,
		DecAnswered, VoidAnswer, now(), id, DecPending, kind)
	if err != nil {
		return Decision{}, err
	}
	return s.GetDecision(ctx, id)
}

// PendingWorkingStyleRequest 返回项目里还在等用户批准的改项目工作方式申请（R-493）；没有时 ok = false。
func (s *Store) PendingWorkingStyleRequest(ctx context.Context, projectID string) (Decision, bool, error) {
	list, err := s.queryDecs(ctx, decSelect+` WHERE x.status = ? AND x.request_kind = ? AND x.project_id = ? ORDER BY x.seq LIMIT 1`, DecPending, RequestWorkingStyle, projectID)
	if err != nil || len(list) == 0 {
		return Decision{}, false, err
	}
	return list[0], true, nil
}

// PendingRequests 列出还在等用户作答的限时请求（projectID 为空表示全部）。
func (s *Store) PendingRequests(ctx context.Context, projectID, kind string) ([]Decision, error) {
	q := decSelect + ` WHERE x.status = ? AND x.request_kind <> ''`
	args := []any{DecPending}
	if projectID != "" {
		q += ` AND x.project_id = ?`
		args = append(args, projectID)
	}
	if kind != "" {
		q += ` AND x.request_kind = ?`
		args = append(args, kind)
	}
	return s.queryDecs(ctx, q+` ORDER BY x.seq`, args...)
}

// MarkDelivered 标记决策已注入（幂等；已撤回的消息绝不标记已送达）。
func (s *Store) MarkDelivered(ctx context.Context, id, sessionKey, turn string, at time.Time) (bool, error) {
	atTS := ts(at)
	res, err := s.db.ExecContext(ctx, `UPDATE decisions
		SET status = ?, delivered_at = ?, delivered_turn = ?,
		    claimed_at = CASE WHEN claimed_at = '' THEN ? ELSE claimed_at END,
		    delivery_stage = 'claimed',
		    version = version + 1
		WHERE id = ? AND status = ? AND session_key = ? AND withdrawn_at = ''`,
		DecDelivered, atTS, turn, atTS, id, DecAnswered, sessionKey)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ReassignDecision 把决策转交给另一个会话（来源会话已结束时由用户操作，D15）。
func (s *Store) ReassignDecision(ctx context.Context, ref, sessionKey string) (Decision, error) {
	d, err := s.GetDecision(ctx, ref)
	if err != nil {
		return d, err
	}
	status := d.Status
	if status == DecDelivered {
		status = DecAnswered // 转交后需要重新注入
	}
	if status == DecAnswered {
		_, err = s.db.ExecContext(ctx, `UPDATE decisions SET session_key = ?, status = ?, delivery_stage = 'queued', claimed_at = '', claimed_device = '', claimed_instance = '', claim_token = '', legacy_sent_at = '', version = version + 1 WHERE id = ?`, sessionKey, status, d.ID)
	} else {
		_, err = s.db.ExecContext(ctx, `UPDATE decisions SET session_key = ?, status = ? WHERE id = ?`, sessionKey, status, d.ID)
	}
	if err != nil {
		return d, err
	}
	return s.GetDecision(ctx, d.ID)
}

// ResendDecision 让已接收的决策重新进入待接收（Web 上手动重发）。
func (s *Store) ResendDecision(ctx context.Context, ref string) (Decision, error) {
	d, err := s.GetDecision(ctx, ref)
	if err != nil {
		return d, err
	}
	if d.Status != DecDelivered {
		return d, fmt.Errorf("%s 尚未接收，无需重发", d.Code)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE decisions SET status = ?, delivery_stage = 'queued', claimed_at = '', claimed_device = '', claimed_instance = '', claim_token = '', legacy_sent_at = '', version = version + 1 WHERE id = ?`, DecAnswered, d.ID)
	if err != nil {
		return d, err
	}
	return s.GetDecision(ctx, d.ID)
}

// SetDecisionTitle 写入模型生成的短标题。
func (s *Store) SetDecisionTitle(ctx context.Context, id, title string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE decisions SET short_title = ? WHERE id = ?`, title, id)
	return err
}

// DecisionsBetween 返回时间窗内提出或作答的决策，供时段回顾使用。
func (s *Store) DecisionsBetween(ctx context.Context, from, to time.Time) ([]Decision, error) {
	return s.queryDecs(ctx, decSelect+` WHERE (x.created_at >= ? AND x.created_at <= ?) OR (x.answered_at >= ? AND x.answered_at <= ?) ORDER BY x.seq`, ts(from), ts(to), ts(from), ts(to))
}

// CloseDecision 关闭决策，不再注入。reason 与 replacedBy（取代它的决策编号）可为空，写入后在时间线上显示（R-136）。
// 写了 replacedBy 时，目标必须仍待用户答复、且不会形成回环；检查与关闭在同一事务里（R-168），
// 防止两个会话同时互相撤回、两条都关闭而用户面板上什么都不剩。
func (s *Store) CloseDecision(ctx context.Context, ref, reason, replacedBy string) (Decision, error) {
	return s.closeDecision(ctx, ref, reason, replacedBy, "")
}

// closeDecision 同 CloseDecision，并记下撤回人（R-671）。
func (s *Store) closeDecision(ctx context.Context, ref, reason, replacedBy, closedBy string) (Decision, error) {
	d, err := s.GetDecision(ctx, ref)
	if err != nil {
		return d, err
	}
	replacedBy = strings.TrimSpace(replacedBy)
	err = s.tx(ctx, func(t *sql.Tx) error {
		if replacedBy != "" {
			code, err := checkReplacement(ctx, t, d, replacedBy)
			if err != nil {
				return err
			}
			replacedBy = code
		}
		_, err := t.ExecContext(ctx, `UPDATE decisions SET status = ?, close_reason = ?, replaced_by = ?, closed_by = ? WHERE id = ?`, DecClosed, strings.TrimSpace(reason), replacedBy, closedBy, d.ID)
		return err
	})
	if err != nil {
		return d, err
	}
	return s.GetDecision(ctx, d.ID)
}

// checkReplacement 在事务里校验 d 被 target 取代是否成立，返回 target 的规范编号。
func checkReplacement(ctx context.Context, t *sql.Tx, d Decision, target string) (string, error) {
	type row struct {
		id, status, replacedBy string
		seq                    int
	}
	load := func(ref string) (row, error) {
		var r row
		var q string
		var arg any
		if seq, ok := parseRef(ref, "D"); ok {
			q, arg = `WHERE seq = ?`, seq
		} else {
			q, arg = `WHERE id = ?`, ref
		}
		err := t.QueryRowContext(ctx, `SELECT id, seq, status, replaced_by FROM decisions `+q, arg).Scan(&r.id, &r.seq, &r.status, &r.replacedBy)
		return r, err
	}
	tg, err := load(target)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("取代它的决策 %s 不存在，请先确认编号；不确定就不要注明 replaced_by", target)
	}
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("D-%d", tg.seq)
	if tg.id == d.ID {
		return "", errors.New("不能被自己取代")
	}
	// 回环：顺着 replaced_by 一路走，走回本决策就是环（含多跳）。
	cur, seen := tg, map[string]bool{tg.id: true}
	for cur.replacedBy != "" {
		nx, err := load(cur.replacedBy)
		if err != nil {
			break
		}
		if nx.id == d.ID {
			return "", fmt.Errorf("%s 已（直接或间接）被 %s 取代，再指向它会形成回环，请先确认；改指向仍待答的决策，或不注明取代", code, d.Code)
		}
		if seen[nx.id] {
			break
		}
		seen[nx.id] = true
		cur = nx
	}
	if tg.status != DecPending {
		st := "已不在等用户答复"
		switch tg.status {
		case DecClosed:
			st = "已关闭 / 已撤回"
		case DecAnswered, DecDelivered:
			st = "用户已答复"
		}
		return "", fmt.Errorf("取代它的决策 %s %s，不能再作为取代目标：被替换的那条已经不开着，用户面板上不会剩下问题。请先确认，改指向仍待答的决策，或不注明取代", code, st)
	}
	return code, nil
}

// WithdrawBy 是撤回决策的会话（R-671）：Lead 为真（主调度 / 主助理）可撤回本项目任一会话提的待答决策，其他身份只能撤回自己提的。
type WithdrawBy struct {
	Key       string // 撤回的会话
	ProjectID string // 撤回会话所在项目
	Lead      bool
	Label     string // 记进时间线的称呼，如「主调度「标题」」
}

// DecisionOwner 返回提这条决策的会话（接任后以原提出的会话为准）。
func DecisionOwner(d Decision) string {
	if d.OriginSession != "" {
		return d.OriginSession
	}
	return d.SessionKey
}

// WithdrawDecision 撤回还没答复的决策（R-136、R-671）：必须写理由；只能撤回 decision 类、
// 状态为待答复的那条；已答复、已接收或已关闭的不能撤回。主调度 / 主助理可撤回本项目任一会话提的，其他身份只能撤回自己提的。
func (s *Store) WithdrawDecision(ctx context.Context, ref string, by WithdrawBy, reason, replacedBy string) (Decision, error) {
	d, err := s.GetDecision(ctx, ref)
	if err != nil {
		return d, err
	}
	own := by.Key != "" && DecisionOwner(d) == by.Key
	switch {
	case d.Kind != KindDecision:
		return d, fmt.Errorf("%s 不是决策，不能撤回", d.Code)
	case by.Key == "":
		return d, fmt.Errorf("%s 不是本会话提的，只能撤回自己提的决策", d.Code)
	case !own && !by.Lead:
		return d, fmt.Errorf("%s 不是本会话提的，只有主调度、主助理能撤回别的会话提的决策", d.Code)
	case !own && (by.ProjectID == "" || d.ProjectID != by.ProjectID):
		return d, fmt.Errorf("%s 不属于你所在的项目，不能撤回", d.Code)
	case strings.TrimSpace(reason) == "":
		return d, fmt.Errorf("撤回 %s 必须写明理由（reason），用户会在时间线上看到", d.Code)
	case d.Status == DecClosed:
		return d, fmt.Errorf("%s 已关闭", d.Code)
	case d.Status != DecPending:
		return d, fmt.Errorf("%s 用户已答复，不能撤回", d.Code)
	}
	return s.closeDecision(ctx, ref, reason, replacedBy, by.Label)
}

// DecisionsForDevice 返回目标会话位于该设备的待注入决策：“已决策待接收”的全部，
// 以及 since 之后已接收的（供会话恢复 / 压缩时补注入，D15）。
// 不排除已结束的会话：同一会话被恢复（resume，session_id 不变）时仍应收到答复。
// 排除 tool_permission（R-639）：授权请求通过 MsgPermReply 直接回传 ACP，不走文本注入通道。
func (s *Store) DecisionsForDevice(ctx context.Context, deviceID string, since time.Time) ([]Decision, error) {
	return s.queryDecs(ctx, decSelect+` WHERE s.device_id = ? AND x.request_kind <> ? AND (x.status = ? OR (x.status = ? AND x.delivered_at >= ?)) ORDER BY x.seq`,
		deviceID, RequestToolPermission, DecAnswered, DecDelivered, ts(since))
}

// UpdateDecisionPermMeta 更新授权请求（tool_permission）的结构化元数据（R-639）。
func (s *Store) UpdateDecisionPermMeta(ctx context.Context, id string, meta *ToolPermMeta) error {
	_, err := s.db.ExecContext(ctx, `UPDATE decisions SET request_meta = ? WHERE id = ?`, blocks.Encode(meta), id)
	return err
}

// PendingToolPerms 返回当前待批的授权请求（可按 sessionKey 过滤，R-639）。
func (s *Store) PendingToolPerms(ctx context.Context, sessionKey string) ([]Decision, error) {
	if sessionKey != "" {
		return s.queryDecs(ctx, decSelect+` WHERE x.request_kind = ? AND x.status = ? AND x.session_key = ? ORDER BY x.seq`,
			RequestToolPermission, DecPending, sessionKey)
	}
	return s.queryDecs(ctx, decSelect+` WHERE x.request_kind = ? AND x.status = ? ORDER BY x.seq`,
		RequestToolPermission, DecPending)
}

// FindPendingToolPermByPermID 按 perm_id 查找尚未关闭的授权请求，防止 WS 重连重复建卡（R-639）。
func (s *Store) FindPendingToolPermByPermID(ctx context.Context, permID string) (Decision, bool) {
	list, err := s.PendingToolPerms(ctx, "")
	if err != nil {
		return Decision{}, false
	}
	for _, d := range list {
		if d.PermMeta != nil && d.PermMeta.PermID == permID {
			return d, true
		}
	}
	return Decision{}, false
}

// SentTells 列出会话 key 发出的团队消息（R-249，ks team sent）：最近的在前，最多 limit 行（一次广播的每个收件人各一行）。
func (s *Store) SentTells(ctx context.Context, key string, limit int) ([]Decision, error) {
	return s.queryDecs(ctx, decSelect+` WHERE x.kind = ? AND x.assigned_by = ? ORDER BY x.seq DESC LIMIT ?`, KindTell, key, limit)
}

// BroadcastTells 列出同一次广播拆出的各行（R-249），按编号升序。
func (s *Store) BroadcastTells(ctx context.Context, broadcastID string) ([]Decision, error) {
	if broadcastID == "" {
		return []Decision{}, nil
	}
	return s.queryDecs(ctx, decSelect+` WHERE x.kind = ? AND x.broadcast_id = ? ORDER BY x.seq`, KindTell, broadcastID)
}

// WaitDeliveredSince 列出送给会话 key、经 ks wait 送达（delivered_turn = ks-wait）、要动手（不是只告知）、挂在需求上、
// 送达时间不早于 since 的记录，按编号升序（R-278：紧接着重挂等待时重列还没开始处理的指派）。
func (s *Store) WaitDeliveredSince(ctx context.Context, key string, since time.Time) ([]Decision, error) {
	return s.queryDecs(ctx, decSelect+` WHERE x.session_key = ? AND x.status = ? AND x.delivered_turn = ? AND x.fyi = 0
		AND COALESCE(x.requirement_id, '') <> '' AND x.delivered_at >= ? ORDER BY x.seq`, key, DecDelivered, "ks-wait", ts(since))
}

// DecisionFilter 用于 Agent 按项目查询决策列表（R-431）。
type DecisionFilter struct {
	ProjectID     string   // 项目 ID；为空时退回到 SessionKey 自身无项目决策
	SessionKey    string   // 仅在 ProjectID 为空时兜底限定会话自身
	Statuses      []string // 可选：pending / answered / delivered / closed
	RequirementID string   // 可选：按关联需求 ID 过滤
	Limit         int      // 默认 20，最大 100
}

// ListProjectDecisions 按项目、状态与关联需求列出决策（kind = decision，编号倒序，R-431）。
func (s *Store) ListProjectDecisions(ctx context.Context, f DecisionFilter) ([]Decision, error) {
	where := []string{`(x.kind = ? OR x.kind = '')`}
	args := []any{KindDecision}
	if f.ProjectID != "" {
		where = append(where, `x.project_id = ?`)
		args = append(args, f.ProjectID)
	} else if f.SessionKey != "" {
		where = append(where, `COALESCE(x.project_id, '') = '' AND (x.session_key = ? OR x.origin_session = ?)`)
		args = append(args, f.SessionKey, f.SessionKey)
	} else {
		return []Decision{}, nil
	}
	if len(f.Statuses) > 0 {
		where = append(where, `x.status IN (?`+strings.Repeat(", ?", len(f.Statuses)-1)+`)`)
		for _, st := range f.Statuses {
			args = append(args, st)
		}
	}
	if f.RequirementID != "" {
		where = append(where, `x.requirement_id = ?`)
		args = append(args, f.RequirementID)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	args = append(args, limit)
	return s.queryDecs(ctx, decSelect+` WHERE `+strings.Join(where, " AND ")+` ORDER BY x.seq DESC LIMIT ?`, args...)
}

// ApprovalOptions 是批准类决策的固定选项。
func ApprovalOptions() []string { return []string{"批准", "拒绝"} }

// UpdateDecisionStartMeta 更新推荐开会话 / 超限审批的结构化元数据（如审批时用户改选了目标设备或工具，R-627）。
func (s *Store) UpdateDecisionStartMeta(ctx context.Context, id string, meta *StartSessionMeta) error {
	_, err := s.db.ExecContext(ctx, `UPDATE decisions SET request_meta = ? WHERE id = ?`, blocks.Encode(meta), id)
	return err
}
