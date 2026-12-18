package hub

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/store"
)

// 通讯页（R-249 P5，D-1063 方案 B）：网页上只读地看本项目会话之间的消息、广播和送达状态。
// 左栏是在线会话（同 ks team sessions，加今天收发几条）；右栏按时间列消息，一次广播合成一条、逐个收件人带送达状态。
// 纸鸢自动发的提醒（没有发送方的团队消息）标 system，网页默认收起。
// 没送到的分两组：待送达（还会变，置顶、导航上标数字）和对方已结束 / 失联（永远送不到，单独折叠，D-1071）。
// 送达状态只从记录推，和 ks team sent 同一套（deliveryOf）。

// commsLimit：一次最多列多少条消息（广播按收件人算）。
const commsLimit = 2000

// CommsPeer 是消息的一方：会话（身份、标题、工具），子任务发的再带子任务名。
type CommsPeer struct {
	Key       string `json:"key"`
	Role      string `json:"role" doc:"身份；空为无身份"`
	Title     string `json:"title" doc:"会话名（R-416）；没有时用标题"`
	Note      string `json:"note,omitempty" doc:"会话自报的一句说明（R-416）"`
	Tool      string `json:"tool,omitempty" doc:"所用工具：Claude Code / claude-x / Codex 终端 / Codex App / Antigravity / DSH"`
	ToolKey   string `json:"tool_key,omitempty" doc:"所用工具代号：claude / codex / agy / dsh"`
	Agent     string `json:"agent,omitempty" doc:"发消息的子任务 agent_id；会话主线程发的为空"`
	AgentName string `json:"agent_name,omitempty" doc:"子任务的名字"`
	Ended     bool   `json:"ended,omitempty" doc:"会话已结束、失联或被标为已完成"`
}

// CommsMsg 是通讯页上的一条消息；一次广播合成一条，Recipients 逐个列出。
type CommsMsg struct {
	Code             string     `json:"code" doc:"消息编号（M-x）；广播是第一行的编号"`
	Codes            []string   `json:"codes" doc:"广播拆出的各行编号"`
	ProjectID        string     `json:"project_id,omitempty"`
	ProjectName      string     `json:"project_name,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	System           bool       `json:"system" doc:"纸鸢自动发的订阅 / 状态提醒（没有发送方）"`
	SystemLabel      string     `json:"system_label,omitempty" doc:"纸鸢提醒的类别，如「交验收」「用户改需求状态」"`
	From             *CommsPeer `json:"from,omitempty" doc:"发送方；纸鸢提醒为空"`
	Recipients       []Delivery `json:"recipients" doc:"收件人与各自的送达状态"`
	Broadcast        bool       `json:"broadcast"`
	FYI              bool       `json:"fyi" doc:"只告知；否则要动手"`
	Requirement      string     `json:"requirement,omitempty"`
	RequirementTitle string     `json:"requirement_title,omitempty"`
	ReplyTo          string     `json:"reply_to,omitempty" doc:"回复的是哪条（M-x）"`
	Text             string     `json:"text" doc:"正文：去掉了发送方、需求编号这类前缀"`
	Full             string     `json:"full" doc:"原文"`
}

// CommsSession 是左栏的一个会话：在线会话列表的一项，加今天收发几条、有几条待送达。
type CommsSession struct {
	RosterEntry
	ProjectID    string     `json:"project_id,omitempty"`
	ProjectName  string     `json:"project_name,omitempty"`
	In           int        `json:"in" doc:"今天收到的会话消息（不含纸鸢提醒）"`
	Out          int        `json:"out" doc:"今天发出的会话消息（一次广播算一条）"`
	Waiting      int        `json:"waiting" doc:"发给该会话、待送达的消息数（不含攒着的只告知）"`
	Held         int        `json:"held" doc:"发给该会话、只告知而攒着的消息数（R-294）"`
	WaitingSince *time.Time `json:"waiting_since,omitempty" doc:"最早那条的发送时间"`
}

type commsOut struct {
	Body struct {
		ProjectID   string         `json:"project_id"`
		ProjectName string         `json:"project_name"`
		Sessions    []CommsSession `json:"sessions" doc:"待命 → 运行中 → 空闲 → 已结束"`
		Messages    []CommsMsg     `json:"messages" doc:"时间范围内的消息，新的在前（含纸鸢提醒）"`
		Relays      []CommsRelay   `json:"relays" doc:"时间范围内的交接与停下指令记录，新的在前"`
		Waiting     []CommsMsg     `json:"waiting" doc:"待送达的消息（不论等了多久），新的在前；不含攒着的只告知"`
		Held        []CommsMsg     `json:"held" doc:"只告知、按设计攒着、等对方下次被唤醒时一并送达的消息，新的在前（R-294）"`
		Offline     []CommsMsg     `json:"offline" doc:"无法送达（对方已结束或失联）的消息，新的在前"`
		Today       int            `json:"today" doc:"今天的会话消息条数（一次广播算一条，不含纸鸢提醒）"`
		TodayCasts  int            `json:"today_broadcasts" doc:"今天的广播次数"`
		TodaySystem int            `json:"today_system" doc:"今天的纸鸢提醒条数"`
		Truncated   bool           `json:"truncated" doc:"时间范围内的消息超过上限，只列了最近的"`
	}
}

type commsPendingOut struct {
	Body struct {
		Count    int                `json:"count" doc:"所有项目里用户能处理的卡住消息数（导航上的数字，R-478）：常驻身份收不到别人发的要动手的消息超过 30 分钟、空闲没待命或已停下 / 下线；排队等对方接收的、系统通知、只告知的不算"`
		Projects []commsPendingProj `json:"projects" doc:"按项目分的待送达条数，多的在前（同样多时最近有新消息的在前）；点导航数字时进第一个项目（R-288）"`
	}
}

// commsPendingProj 是一个项目里待送达的条数。
type commsPendingProj struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Count     int    `json:"count"`
}

// commsMsgOut 是通讯页消息详情（R-424）：当前消息、向上追溯的原消息链与收到的后续回复。
type commsMsgOut struct {
	Body struct {
		Message   CommsMsg   `json:"message"`
		Ancestors []CommsMsg `json:"ancestors" doc:"向上追溯的原消息链，最早的在前、直接回复的那条在最后"`
		Replies   []CommsMsg `json:"replies" doc:"回复这条消息的后续消息，按时间升序"`
	}
}

// sysHead 是纸鸢提醒开头的「你订阅的事件（review · 交验收）：」这类前缀。
var sysHead = regexp.MustCompile(`^[^（：]{2,12}（[a-z_]+ · ([^）]+)）：`)

// watchHead 是 R-249 订阅提醒的前缀「你订阅的需求有变动（只告知）：」。
var watchHead = regexp.MustCompile(`^你订阅的需求有变动（[^）]*）：`)

// sysTails 是纸鸢提醒结尾写给 Agent 的操作提示，网页上不显示。
// 「 只是告诉你」是 R-277 之前的写法，老记录照样去掉。
var sysTails = []string{"细节见 ks req get", " 只是告知", " 只是告诉你", "需要细节用 req_get", "等用户验收，不必回复", "不必回复；"}

// keyParen 是正文里写给 Agent 的会话键「（claude:xxxx）」，网页上发送方已单独显示，去掉。
var keyParen = regexp.MustCompile(`（[a-z][a-z-]*:[0-9A-Za-z-]{6,}）`)

// shrinkReqs 把正文里的「R-12「标题」」缩成「R-12」：网页上编号会画成印记，标题在悬停里。
func shrinkReqs(text string) string {
	var b strings.Builder
	for {
		loc := reqRef.FindStringIndex(text)
		if loc == nil {
			b.WriteString(text)
			return b.String()
		}
		b.WriteString(text[:loc[1]-len("「")])
		rest := text[loc[1]-len("「"):]
		end := quoteEnd(rest)
		if end < 0 {
			b.WriteString(rest)
			return b.String()
		}
		text = rest[end:]
		if text != "" && !strings.HasPrefix(text, "，") && !strings.HasPrefix(text, "。") && !strings.HasPrefix(text, "）") {
			b.WriteString(" ")
		}
	}
}

var reqRef = regexp.MustCompile(`R-\d+「`)

// sysText 拆出纸鸢提醒的类别和正文。
func sysText(d store.Decision) (label, text string) {
	a := strings.TrimSpace(d.Answer)
	switch {
	case sysHead.MatchString(a):
		m := sysHead.FindStringSubmatchIndex(a)
		label, text = a[m[2]:m[3]], a[m[1]:]
		if v, ok := sysLabel[label]; ok {
			label = v
		}
	case watchHead.MatchString(a):
		label, text = commsWatchLabel, a[len(watchHead.FindString(a)):]
	case d.Question == watchTellQ:
		label, text = commsWatchLabel, a
	default:
		label, text = commsNoticeLabel, a
	}
	for _, t := range sysTails {
		if i := strings.Index(text, t); i > 0 {
			text = text[:i]
		}
	}
	return label, strings.TrimSpace(text)
}

// inboxText 把送进会话的团队消息、纸鸢提醒整理成会话详情时间线上的一句话（D-1171）：纸鸢提醒拆出类别，
// 会话发的去掉发送方前缀（身份另画成标记），去掉会话键和写给会话的操作提示，开头的「R-12「标题」」交给印记，只取第一句。
// 原文照旧送给会话，这里只改网页上的显示。
func inboxText(a store.Act) (label, text string) {
	if a.Via != store.KindTell {
		return "", a.Text
	}
	if a.Peer == "" && a.PeerRole == "" {
		label, text = sysText(store.Decision{Answer: strings.TrimSpace(a.Text)})
		text = strings.TrimSpace(shrinkReqs(stripReq(strings.TrimSpace(keyParen.ReplaceAllString(text, "")), a.Req)))
	} else {
		text = sentBody(a.Text, a.Req)
	}
	if i := strings.Index(text, "。"); i > 0 {
		text = text[:i+len("。")]
	}
	return label, text
}

// sentBody 是会话发出的团队消息在时间线上显示的正文：去掉「身份「标题」（会话键）……：」这段发送方前缀和会话键，
// 开头的需求标题交给印记（D-1171）。
func sentBody(text, req string) string {
	text = strings.TrimSpace(text)
	if loc := keyParen.FindStringIndex(text); loc != nil {
		if j := strings.Index(text[loc[1]:], "："); j >= 0 {
			text = text[loc[1]+j+len("："):]
		}
	}
	return strings.TrimSpace(shrinkReqs(stripReq(strings.TrimSpace(keyParen.ReplaceAllString(text, "")), req)))
}

// stripReq 去掉正文开头的「R-12「标题」」：需求单独显示成印记。标题里可能套着「」，按层数找收尾。
func stripReq(text, code string) string {
	if code == "" || !strings.HasPrefix(text, code+"「") {
		return text
	}
	if end := quoteEnd(text[len(code):]); end > 0 {
		return strings.TrimLeft(strings.TrimSpace(text[len(code)+end:]), "：:，, ")
	}
	return text
}

// quoteEnd：s 以「开头，返回配对的」之后的位置；截断过的标题以「…」」收尾，里面没配对的「不再算层数。找不到返回 -1。
func quoteEnd(s string) int {
	depth, prev := 0, rune(0)
	for i, r := range s {
		switch r {
		case '「':
			depth++
		case '」':
			if depth--; depth == 0 || prev == '…' {
				return i + len("」")
			}
		}
		prev = r
	}
	return -1
}

// commsBuilder 把消息行拼成通讯页的条目，会话、子任务名、回复编号与项目名都按需查一次。
type commsBuilder struct {
	h        *Hub
	at       time.Time
	sessions map[string]*store.Session
	agents   map[string]string
	replies  map[string]string
	projects map[string]string
}

func (h *Hub) newCommsBuilder() *commsBuilder {
	return &commsBuilder{h: h, at: time.Now(), sessions: map[string]*store.Session{}, agents: map[string]string{}, replies: map[string]string{}, projects: map[string]string{}}
}

func (b *commsBuilder) projectName(ctx context.Context, pid string) string {
	if pid == "" {
		return ""
	}
	if name, ok := b.projects[pid]; ok {
		return name
	}
	if p, err := b.h.store.GetProject(ctx, pid); err == nil {
		b.projects[pid] = p.Name
		return p.Name
	}
	b.projects[pid] = ""
	return ""
}

func (b *commsBuilder) session(ctx context.Context, key string) *store.Session {
	if x, ok := b.sessions[key]; ok {
		return x
	}
	var p *store.Session
	if x, err := b.h.store.GetSession(ctx, key); err == nil {
		p = &x
	}
	b.sessions[key] = p
	return p
}

func (b *commsBuilder) delivery(ctx context.Context, d store.Decision) Delivery {
	x := b.session(ctx, d.SessionKey)
	if x == nil {
		return b.h.deliveryOf(ctx, d, store.Session{}, false, b.at)
	}
	return b.h.deliveryOf(ctx, d, *x, true, b.at)
}

// prefetch 把这批消息涉及的会话（收件方、发件方）一次查回来放进缓存，不逐个查（R-382）。
func (b *commsBuilder) prefetch(ctx context.Context, list []store.Decision) {
	var keys []string
	seen := map[string]bool{}
	for _, d := range list {
		for _, k := range []string{d.SessionKey, d.AssignedBy} {
			if _, ok := b.sessions[k]; ok || seen[k] {
				continue
			}
			seen[k] = true
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return
	}
	got, err := b.h.store.GetSessions(ctx, keys)
	if err != nil {
		return // 留给 session() 逐个查
	}
	for _, k := range keys {
		b.sessions[k] = got[k] // 查不到的记为 nil，同 session()
	}
}

// build 把消息行（新的在前）拼成条目；同一次广播的各行合成一条。
func (b *commsBuilder) build(ctx context.Context, list []store.Decision) []CommsMsg {
	b.prefetch(ctx, list)
	var ids []string
	for _, d := range list {
		if d.ReplyTo != "" {
			if _, ok := b.replies[d.ReplyTo]; !ok {
				ids = append(ids, d.ReplyTo)
			}
		}
	}
	if len(ids) > 0 {
		if m, err := b.h.store.DecisionCodes(ctx, ids); err == nil {
			for k, v := range m {
				b.replies[k] = v
			}
		}
	}
	out := []CommsMsg{}
	casts := map[string]int{}
	for _, d := range list {
		if d.BroadcastID != "" {
			if i, ok := casts[d.BroadcastID]; ok {
				m := &out[i]
				m.Codes = append([]string{d.Code}, m.Codes...) // 组内按编号升序
				m.Code = d.Code
				m.Recipients = append([]Delivery{b.delivery(ctx, d)}, m.Recipients...)
				if d.CreatedAt.Before(m.CreatedAt) {
					m.CreatedAt = d.CreatedAt
				}
				continue
			}
			casts[d.BroadcastID] = len(out)
		}
		out = append(out, b.msg(ctx, d))
	}
	return out
}

func (b *commsBuilder) msg(ctx context.Context, d store.Decision) CommsMsg {
	m := CommsMsg{Code: d.Code, Codes: []string{d.Code}, ProjectID: d.ProjectID, ProjectName: b.projectName(ctx, d.ProjectID), CreatedAt: d.CreatedAt, Broadcast: d.BroadcastID != "", FYI: d.FYI,
		Requirement: d.RequirementCode, RequirementTitle: d.RequirementTitle, ReplyTo: b.replies[d.ReplyTo], Full: d.Answer,
		Recipients: []Delivery{b.delivery(ctx, d)}}
	if d.AssignedBy == "" {
		m.System = true
		m.SystemLabel, m.Text = sysText(d)
	} else {
		p := &CommsPeer{Key: d.AssignedBy, Role: d.FromRole, Agent: d.FromAgent}
		if x := b.session(ctx, d.AssignedBy); x != nil {
			p.Title, p.Note, p.Tool, p.ToolKey, p.Ended = shownTitle(*x), x.Note, x.Harness(), knownToolKey(x.Tool, d.AssignedBy), sessionOffline(*x)
			if p.Role == "" {
				p.Role = x.Role
			}
		} else {
			p.ToolKey = knownToolKey("", d.AssignedBy)
			p.Ended = true
		}
		if p.Tool == "" && p.ToolKey != "" {
			p.Tool = (store.Session{Tool: p.ToolKey}).Harness()
		}
		if d.FromAgent != "" {
			k := d.AssignedBy + "|" + d.FromAgent
			name, ok := b.agents[k]
			if !ok {
				name = b.h.store.AgentLabel(ctx, d.AssignedBy, d.FromAgent)
				b.agents[k] = name
			}
			p.AgentName = name
		}
		m.From = p
		m.Text = stripReq(strings.TrimSpace(sentText(d.Answer, d.AssignedBy)), d.RequirementCode)
	}
	m.Text = strings.TrimSpace(shrinkReqs(keyParen.ReplaceAllString(m.Text, "")))
	return m
}

// buildGroup 把单条或同一次广播的所有行合成一条 CommsMsg，同时返回组成这条消息的所有决策 ID（查后续回复用）。
func (b *commsBuilder) buildGroup(ctx context.Context, d store.Decision) (CommsMsg, []string, error) {
	rows := []store.Decision{d}
	if d.BroadcastID != "" {
		got, err := b.h.store.BroadcastTells(ctx, d.BroadcastID)
		if err != nil {
			return CommsMsg{}, nil, err
		}
		if len(got) > 0 {
			// BroadcastTells 按 seq 升序；反转成降序交给 build，保证合并后的 Code 为首条编号、Codes / Recipients 按升序。
			rows = make([]store.Decision, len(got))
			for i := range got {
				rows[len(got)-1-i] = got[i]
			}
		}
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	built := b.build(ctx, rows)
	return built[0], ids, nil
}

// computeCommsPending 汇总各项目里用户能处理的卡住消息数（R-478 / R-510）。
func (h *Hub) computeCommsPending(ctx context.Context, pids []string) (int, []commsPendingProj, error) {
	unsent, err := h.store.UnsentTellsIn(ctx, pids, 1000)
	if err != nil {
		return 0, nil, err
	}
	byProj, order := map[string][]store.Decision{}, []string{}
	for _, d := range unsent {
		if _, ok := byProj[d.ProjectID]; !ok {
			order = append(order, d.ProjectID)
		}
		byProj[d.ProjectID] = append(byProj[d.ProjectID], d)
	}
	b := h.newCommsBuilder()
	total := 0
	projs := []commsPendingProj{}
	for _, pid := range order {
		n := 0
		for _, m := range b.build(ctx, byProj[pid]) {
			for _, r := range m.Recipients {
				if r.Status == PendingWakeSt && !r.Held && r.Stuck {
					n++
					break
				}
			}
		}
		if n == 0 {
			continue
		}
		total += n
		projs = append(projs, commsPendingProj{ProjectID: pid, Name: byProj[pid][0].ProjectName, Count: n})
	}
	sort.SliceStable(projs, func(i, j int) bool { return projs[i].Count > projs[j].Count })
	return total, projs, nil
}

func (h *Hub) registerCommsWeb(api huma.API) {
	tag := []string{"comms"}
	huma.Register(api, huma.Operation{OperationID: "get-comms", Method: http.MethodGet, Path: "/api/comms", Tags: tag,
		Summary:     "通讯页（R-249）：项目里的在线会话、会话之间的消息与广播、送达状态（只读）",
		Description: "messages 是 [since, until) 之间的消息，新的在前，含纸鸢自动发的提醒（system = true）；一次广播合成一条，recipients 逐个列送达状态。waiting 是待送达的消息（不论多久），offline 是发给已结束 / 失联会话、无法送达的消息。sessions 带今天（day_start 起）收发几条。"},
		func(ctx context.Context, in *struct {
			ProjectID  string `query:"project_id" doc:"单个项目 ID；与 project_ids / space_id 均不传时返回全部项目"`
			ProjectIDs string `query:"project_ids" doc:"多个项目 ID（逗号分隔），用于多项目合并查看（R-510）"`
			SpaceID    string `query:"space_id" doc:"工作空间 ID，合并查看该工作空间内全部项目（R-510）"`
			Since      string `query:"since" doc:"开始时间（RFC3339），不填为 24 小时前"`
			Until      string `query:"until" doc:"结束时间（RFC3339），不填为现在"`
			DayStart   string `query:"day_start" doc:"今天从几点算（浏览器本地零点，RFC3339），不填为 24 小时前"`
			Ended      bool   `query:"ended" doc:"左栏也列已结束的会话（最近 50 个）"`
		}) (*commsOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			out := &commsOut{}
			out.Body.Sessions = []CommsSession{}
			out.Body.Messages = []CommsMsg{}
			out.Body.Relays = []CommsRelay{}
			out.Body.Waiting = []CommsMsg{}
			out.Body.Held = []CommsMsg{}
			out.Body.Offline = []CommsMsg{}
			b := h.newCommsBuilder()
			if allProjs, err := h.store.ListProjects(ctx); err == nil {
				for _, proj := range allProjs {
					b.projects[proj.ID] = proj.Name
				}
			}
			if restricted && len(pids) == 1 {
				p, err := h.store.GetProject(ctx, pids[0])
				if err != nil {
					return nil, apiErr(err)
				}
				out.Body.ProjectID, out.Body.ProjectName = p.ID, p.Name
				b.projects[p.ID] = p.Name
			}
			if restricted && len(pids) == 0 {
				return out, nil
			}
			now := time.Now()
			parse := func(s string, def time.Time) (time.Time, error) {
				if strings.TrimSpace(s) == "" {
					return def, nil
				}
				t, err := time.Parse(time.RFC3339, s)
				if err != nil {
					return t, huma.Error400BadRequest("时间格式不对：" + s)
				}
				return t, nil
			}
			since, err := parse(in.Since, now.Add(-24*time.Hour))
			if err != nil {
				return nil, err
			}
			until, err := parse(in.Until, time.Time{})
			if err != nil {
				return nil, err
			}
			day, err := parse(in.DayStart, now.Add(-24*time.Hour))
			if err != nil {
				return nil, err
			}

			rows, err := h.store.ProjectTellsIn(ctx, pids, since, until, commsLimit)
			if err != nil {
				return nil, err
			}
			out.Body.Truncated = len(rows) >= commsLimit
			out.Body.Messages = b.build(ctx, rows)

			relayRows, err := h.store.ProjectRelaysIn(ctx, pids, since, until, 200)
			if err != nil {
				return nil, err
			}
			authRows, err := h.store.ProjectRelayAuthsIn(ctx, pids, since, until, 200)
			if err != nil {
				return nil, err
			}
			out.Body.Relays = b.buildRelaysWithDirectives(ctx, relayRows, authRows)

			unsent, err := h.store.UnsentTellsIn(ctx, pids, 500)
			if err != nil {
				return nil, err
			}
			waitingTo, heldTo := map[string][]time.Time{}, map[string]int{}
			for _, m := range b.build(ctx, unsent) {
				var w, h, off bool
				for _, r := range m.Recipients {
					switch r.Status {
					case PendingWakeSt:
						if r.Held {
							h = true
							heldTo[r.To]++
							continue
						}
						w = true
						waitingTo[r.To] = append(waitingTo[r.To], m.CreatedAt)
					case OfflineSt:
						off = true
					}
				}
				if w {
					out.Body.Waiting = append(out.Body.Waiting, m)
				} else if h {
					out.Body.Held = append(out.Body.Held, m)
				} else if off && !(m.System && (m.Broadcast || m.FYI)) {
					// 发给已结束会话的上线 / 下线等系统广播用户处理不了，不列入（R-478）
					out.Body.Offline = append(out.Body.Offline, m)
				}
			}

			// 今天的收发：不含纸鸢提醒；一次广播对发送方算一条、对每个收件人各算一条
			todayRows := rows
			if day.Before(since) || (!until.IsZero() && until.Before(now)) {
				if todayRows, err = h.store.ProjectTellsIn(ctx, pids, day, time.Time{}, commsLimit); err != nil {
					return nil, err
				}
			}
			in1, out1 := map[string]int{}, map[string]int{}
			seenCast := map[string]bool{}
			for _, d := range todayRows {
				if d.CreatedAt.Before(day) {
					continue
				}
				if d.AssignedBy == "" {
					out.Body.TodaySystem++
					continue
				}
				in1[d.SessionKey]++
				if d.BroadcastID != "" {
					if seenCast[d.BroadcastID] {
						continue
					}
					seenCast[d.BroadcastID] = true
					out.Body.TodayCasts++
				}
				out1[d.AssignedBy]++
				out.Body.Today++
			}

			list, _, err := h.store.SessionRosterIn(ctx, pids, in.Ended, map[bool]int{true: rosterLimit}[in.Ended])
			if err != nil {
				return nil, err
			}
			for _, x := range list {
				e := CommsSession{RosterEntry: h.toRosterEntry(x, "", b.at, len(waitingTo[x.Key])), ProjectID: x.ProjectID, ProjectName: b.projectName(ctx, x.ProjectID), In: in1[x.Key], Out: out1[x.Key], Held: heldTo[x.Key]}
				if ts := waitingTo[x.Key]; len(ts) > 0 {
					e.Waiting = len(ts)
					sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
					first := ts[0]
					e.WaitingSince = &first
				}
				out.Body.Sessions = append(out.Body.Sessions, e)
			}
			sort.SliceStable(out.Body.Sessions, func(i, j int) bool {
				return availRank[out.Body.Sessions[i].Status] < availRank[out.Body.Sessions[j].Status]
			})
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "get-comms-pending", Method: http.MethodGet, Path: "/api/comms/pending", Tags: tag,
		Summary: "用户能处理的卡住消息数（R-478，支持按项目 / 工作空间过滤，R-510）：常驻身份收不到别人发的要动手的消息超过 30 分钟、且空闲没待命或已停下 / 下线；只是排队等对方接收的、系统通知、只告知、发给已结束会话的都不算。projects 按项目分开（R-288）"},
		func(ctx context.Context, in *struct {
			ProjectID  string `query:"project_id"`
			ProjectIDs string `query:"project_ids"`
			SpaceID    string `query:"space_id"`
		}) (*commsPendingOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			out := &commsPendingOut{}
			out.Body.Projects = []commsPendingProj{}
			if restricted && len(pids) == 0 {
				return out, nil
			}
			count, projs, err := h.computeCommsPending(ctx, pids)
			if err != nil {
				return nil, err
			}
			out.Body.Count = count
			out.Body.Projects = projs
			return out, nil
		})

	huma.Register(api, huma.Operation{OperationID: "dismiss-comms-delivery", Method: http.MethodPost, Path: "/api/comms/deliveries/{code}/dismiss", Tags: tag,
		Summary:     "用户标一条发给某个会话、还没送到的团队消息「不用送了」（R-478）",
		Description: "按这一行的编号（Delivery.code）关闭，之后不再送给对方，通讯页和导航角标都不再算它。已送达或已关闭的不能再标。"},
		func(ctx context.Context, in *struct {
			Code string `path:"code" doc:"这一行消息的编号（M-x，也认旧写法 D-x）"`
		}) (*struct{ Body struct{} }, error) {
			d, err := h.store.GetDecision(ctx, in.Code)
			if err != nil {
				return nil, apiErr(err)
			}
			if d.Kind != store.KindTell {
				return nil, huma.Error404NotFound("未找到这条团队消息")
			}
			if d.Status == store.DecDelivered || d.Status == store.DecClosed {
				return nil, huma.Error409Conflict("这条消息已送达或已关闭，不能再标「不用送了」")
			}
			d, err = h.store.CloseDecision(ctx, d.ID, "用户确认不用送了", "")
			if err != nil {
				return nil, apiErr(err)
			}
			h.decisionsChanged(ctx, d)
			return &struct{ Body struct{} }{}, nil
		})

	huma.Register(api, huma.Operation{OperationID: "get-comms-message", Method: http.MethodGet, Path: "/api/comms/messages/{code}", Tags: tag,
		Summary:     "按编号读取单条团队消息详情与上下文回复链（R-424）",
		Description: "返回消息本身（广播自动合并全部收件人与送达状态）、向上追溯的原消息链（ancestors，最早的在前）及收到的后续回复（replies，按时间升序）。超出当前时间窗的原消息也可借此拉取，确保回复链不断链。"},
		func(ctx context.Context, in *struct {
			Code string `path:"code" doc:"消息编号（如 M-12，也认旧写法 D-12）或 ID"`
		}) (*commsMsgOut, error) {
			d, err := h.store.GetDecision(ctx, in.Code)
			if err != nil {
				return nil, apiErr(err)
			}
			if d.Kind != store.KindTell {
				return nil, huma.Error404NotFound("未找到这条团队消息")
			}
			b := h.newCommsBuilder()
			msg, rowIDs, err := b.buildGroup(ctx, d)
			if err != nil {
				return nil, err
			}
			out := &commsMsgOut{}
			out.Body.Message = msg
			out.Body.Ancestors = []CommsMsg{}
			out.Body.Replies = []CommsMsg{}

			seen := map[string]bool{d.ID: true}
			for _, id := range rowIDs {
				seen[id] = true
			}
			parentRef := d.ReplyTo
			for step := 0; step < 20 && parentRef != ""; step++ {
				if seen[parentRef] {
					break
				}
				p, err := h.store.GetDecision(ctx, parentRef)
				if err != nil || p.Kind != store.KindTell {
					break
				}
				pm, pIDs, err := b.buildGroup(ctx, p)
				if err != nil {
					return nil, err
				}
				seen[p.ID] = true
				for _, id := range pIDs {
					seen[id] = true
				}
				out.Body.Ancestors = append([]CommsMsg{pm}, out.Body.Ancestors...)
				parentRef = p.ReplyTo
			}

			replyRows, err := h.store.TellReplies(ctx, rowIDs)
			if err != nil {
				return nil, err
			}
			if len(replyRows) > 0 {
				desc := make([]store.Decision, len(replyRows))
				for i := range replyRows {
					desc[len(replyRows)-1-i] = replyRows[i]
				}
				built := b.build(ctx, desc)
				replies := make([]CommsMsg, len(built))
				for i := range built {
					replies[len(built)-1-i] = built[i]
				}
				out.Body.Replies = replies
			}
			return out, nil
		})
}
