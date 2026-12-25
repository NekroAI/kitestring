package hub

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 会话详情页按轮的时间线（R-273）。
// 一轮 = 主线程的一次提问（UserPromptSubmit）到下一次提问之前：你说的话（终端 / 网页）或纸鸢送达的消息 →
// 这一轮里纸鸢的动作（只认明确记录：需求状态、证据、决策、团队消息、留言、派子任务、简报、交接）→ 工具调用（收成一行）→ 它的回复。
// 这一轮结束（Stop）之后、下一轮开始之前发生的（多半是子任务做的）单独放在 after。

// Turn 是时间线上的一轮。
type Turn struct {
	ID    string     `json:"id" doc:"轮的标识：turn_id；没有时用提问事件的 ID"`
	Start time.Time  `json:"start"`
	End   *time.Time `json:"end,omitempty" doc:"这一轮结束（Stop）的时间；运行中时省略"`
	// Source：terminal 你在终端说的；web 你在网页上发的话送达并开启了这一轮；wake 会话被自动唤醒（来源见 Wake）；
	// 空 = 没有提问记录（老会话、或这一页最早的半轮）
	Source string `json:"source" enum:",terminal,web,wake"`
	Prompt string `json:"prompt,omitempty" doc:"你在终端说的话（截断）；纸鸢送达的消息开启的一轮为空"`
	// Wake：source = wake 时是谁唤醒了会话（R-287）。kite 待命期间纸鸢送达消息；timeout 待命到时；
	// bg 后台命令结束或监视有输出；agent 子任务交回结果；output 终端 ! 命令 / 斜杠命令的输出。
	// 早于 R-287 的记录按待命结束、子任务结束的记录推断，推不出的记 bg。
	Wake     string `json:"wake,omitempty" enum:",kite,timeout,bg,agent,output"`
	WakeNote string `json:"wake_note,omitempty" doc:"后台命令 / 监视 / 子任务的描述（会话自己写的），没有时为空"`
	// 提问 / 回复事件的 ID：对象索引里 p:<ID> / r:<ID> 指的就是它们
	PromptID string     `json:"prompt_id,omitempty"`
	ReplyID  string     `json:"reply_id,omitempty"`
	Inbox    []TurnItem `json:"inbox" doc:"这一轮收到的消息：网页上发的话、团队消息、你的答复、交给它的需求……"`
	Items    []TurnItem `json:"items" doc:"这一轮里纸鸢的动作，时间正序"`
	Tools    ToolSum    `json:"tools"`
	Reply    string     `json:"reply,omitempty" doc:"它在这一轮最后的回复（Markdown）"`
	// ReplyKind：full 完整记录；brief 只有摘要用的前 1500 字（早于每轮回复记录上线）；none 没有记录
	ReplyKind string     `json:"reply_kind" enum:"full,brief,none"`
	After     []TurnItem `json:"after" doc:"这一轮结束后、下一轮开始前发生的动作（多半是子任务）"`
	AfterTool ToolSum    `json:"after_tools" doc:"这一轮结束后子任务调用的工具"`
	Waits     []TurnWait `json:"waits,omitempty" doc:"这一轮里挂 ks wait 的记录"`
	// Notes：一轮进行中对网页上发的话的当场回答（托管 agy 会话，R-678），时间正序
	Notes []TurnNote `json:"notes,omitempty" doc:"一轮进行中对网页上发的话的当场回答（托管 agy 会话），时间正序"`
	// Messages：这一轮内有序去重的公开可见助手消息（公开进展 commentary 与正式答复 final，R-909），支持同轮多条答复与无 Stop 场景。
	Messages []TurnMessage `json:"messages,omitempty" doc:"本轮公开可见的助手消息列表（公开进展与正式答复），时间正序"`
	// Standalone：未匹配到实际会话轮次的独立网页消息（按实际时间插入时间线，不错挂到已结束轮或无关手工输入，R-902）。
	Standalone bool `json:"standalone,omitempty" doc:"未匹配到实际会话轮次的独立网页消息"`
}

// TurnMessage 是一轮内的一条公开可见助手消息（R-909）。
type TurnMessage struct {
	ID        string     `json:"id"`
	SourceID  string     `json:"source_id,omitempty"`
	Phase     string     `json:"phase" enum:"commentary,final"`
	Text      string     `json:"text" doc:"消息正文（Markdown）"`
	At        time.Time  `json:"at"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	Seq       int        `json:"seq,omitempty"`
	Origin    string     `json:"origin,omitempty"`
}

func toHubTurnMessage(m store.TurnMessage) TurnMessage {
	tm := TurnMessage{
		ID:       m.ID,
		SourceID: m.SourceID,
		Phase:    m.Phase,
		Text:     m.Text,
		At:       m.At,
		Seq:      m.Seq,
		Origin:   m.Origin,
	}
	if !m.UpdatedAt.IsZero() && !m.UpdatedAt.Equal(m.At) {
		u := m.UpdatedAt
		tm.UpdatedAt = &u
	}
	return tm
}

// TurnNote 是一轮进行中对某句网页消息的当场回答（R-678）。
type TurnNote struct {
	At   time.Time `json:"at"`
	Text string    `json:"text" doc:"回答（Markdown）"`
	To   string    `json:"to,omitempty" doc:"回答的是哪句网页消息（收到的消息 ID）"`
}

// TurnWait 是一次 ks wait。
type TurnWait struct {
	At    time.Time  `json:"at"`
	Until *time.Time `json:"until,omitempty"`
}

// ToolSum 是一轮工具调用的汇总：次数、按名字计数（多的在前）、逐条（截断到 200 条）。
type ToolSum struct {
	N     int        `json:"n"`
	Sub   int        `json:"sub" doc:"其中子任务调用的次数"`
	Names []ToolName `json:"names"`
	List  []ToolCall `json:"list"`
}

type ToolName struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

type ToolCall struct {
	Name  string    `json:"name"`
	Brief string    `json:"brief,omitempty"`
	At    time.Time `json:"at"`
	Sub   bool      `json:"sub,omitempty" doc:"子任务调用的"`
}

// TurnItem 是时间线上的一个节点：纸鸢记录（store.Act），或会话事件里明确的几种（压缩上下文、提问工具在问你）。
type TurnItem struct {
	store.Act
	Refs  []string `json:"refs" doc:"相关的需求 / 决策编号"`
	Model string   `json:"model,omitempty" doc:"派子任务：用量最多的模型 id"`
	// 收到的纸鸢提醒的类别（「待验收」「订阅提醒」……），text 已整理成一句话（D-1171）
	Label string `json:"label,omitempty"`
	// 网页上发的话的送达状态（只有 web 为真时）
	Delivery *WebDelivery `json:"delivery,omitempty"`
}

// 会话事件里的两种节点
const (
	ItemCompact = "compact" // 压缩了上下文
	ItemAsk     = "ask"     // 用提问工具在问你（AskUserQuestion / 计划待批准）
	ItemEnded   = "ended"   // 会话结束，via 是原因；只记写明了原因的：失联后设备重新连接、核对会话已不在（R-674）；后台服务重启后关闭早已结束的托管会话（R-677）
)

// WebDelivery 是网页上发的一句话的送达状态。
// woke 已送达且正在处理；queued 已保存待送或已提交唤醒等待确认；offline 已下线或已结束；delivered 已送进某一轮；closed 已关闭或已撤回。
type WebDelivery struct {
	Status          string `json:"status" enum:"woke,queued,offline,delivered,closed"`
	Stage           string `json:"stage,omitempty" enum:",saved,dispatched,claimed,processing,replied,failed,timeout,cancelled,expired"`
	Reason          string `json:"reason"`
	Command         string `json:"command,omitempty" doc:"已下线、要先接任时新会话接任的命令（ks takeover <身份>）"`
	Version         int    `json:"version,omitempty"`
	Mutable         bool   `json:"mutable,omitempty" doc:"是否仍由纸鸢控制、允许安全修改或撤回（R-905）"`
	ReadonlyReason  string `json:"readonly_reason,omitempty" doc:"不可修改或撤回时的原因（R-905）"`
	ClientRequestID string `json:"client_request_id,omitempty"`
}

// SessionObject 是对象索引里的一项：这个会话的纸鸢记录里出现过的需求 / 决策；或子任务、消息、简报的计数。
type SessionObject struct {
	Code    string    `json:"code" doc:"R-x / D-x；计数项为 agents / messages / briefs"`
	Kind    string    `json:"kind" enum:"req,dec,agents,messages,briefs"`
	Title   string    `json:"title,omitempty"`
	Status  string    `json:"status,omitempty"`
	Pending bool      `json:"pending,omitempty" doc:"它提的、还在等你答的决策"`
	Items   []string  `json:"items" doc:"相关条目的 ID：纸鸢记录的 ID，以及 p:<轮>（提问提到）、r:<轮>（回复提到）"`
	Last    time.Time `json:"last"`
}

type turnsOut struct {
	Body struct {
		Turns   []Turn            `json:"turns" doc:"时间正序"`
		More    bool              `json:"more" doc:"更早还有轮"`
		Before  string            `json:"before,omitempty" doc:"往上加载更早一页时传的 before"`
		Objects []SessionObject   `json:"objects" doc:"对象索引：这个会话动过的需求、决策（待你答的在前，其余按最近动过排序），以及子任务 / 消息 / 简报的计数"`
		Pending []TurnItem        `json:"pending" doc:"网页上发的、还没送进某一轮的话（带送达状态）；只在最新一页"`
		Models  map[string]string `json:"agent_models" doc:"子任务用量最多的模型，键是 agent_id"`
		Running []RunTask         `json:"running" doc:"在跑的子任务 / 后台命令：名字、模型、开始时间，不含命令原文"`
	}
}

const turnsDefault, turnsMax = 12, 50

var refRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])([RD]-\d+)(?:[^A-Za-z0-9_-]|$)`)

func textRefs(s string) []string {
	var out []string
	for _, m := range refRe.FindAllStringSubmatch(s, -1) {
		out = append(out, m[1])
	}
	return out
}

func actRefs(a store.Act) []string {
	var out []string
	if a.Req != "" {
		out = append(out, a.Req)
	}
	if a.Dec != "" {
		out = append(out, a.Dec)
	}
	return out
}

// webDelivery 推出网页上发的一句话现在的送达状态（只从服务端明确记录推导，绝不凭可唤醒推导已送达，D-28368 / R-905）。
func webDelivery(a store.Act, x store.Session, turnOpen bool) *WebDelivery {
	ver := a.Version
	if ver <= 0 {
		ver = 1
	}
	base := func(status, stage, reason, cmd string) *WebDelivery {
		return &WebDelivery{
			Status:          status,
			Stage:           stage,
			Reason:          reason,
			Command:         cmd,
			Version:         ver,
			ClientRequestID: a.ClientReqID,
		}
	}
	switch {
	case a.Status == store.DecClosed:
		if a.WithdrawnAt != nil || a.DeliveryStage == "cancelled" {
			return base("closed", "cancelled", "已撤回，不再送达", "")
		}
		return base("closed", "cancelled", "已关闭，不再送达", "")
	case a.Status == store.DecDelivered && turnOpen:
		return base("woke", "processing", "已送达，处理中", "")
	case a.Status == store.DecDelivered:
		return base("delivered", "replied", "已送达", "")
	case x.OfflineAt != nil && x.StoppedAt != nil && !roles.Unique(x.Role):
		return base("offline", "saved", "会话已停下，消息已保存，待下次激活或接班时送达", "")
	case x.OfflineAt != nil && roles.Unique(x.Role):
		return base("offline", "saved", "会话已下线，消息已保存，新会话接任时转交", takeoverCmd(x.Role))
	case x.OfflineAt != nil:
		return base("offline", "saved", "会话已下线，消息已保存，待下次激活或接班时送达", "")
	case x.RetiredAt != nil:
		return base("offline", "cancelled", "身份已由新会话接任，这个会话不会再收到", "")
	case sessionOffline(x):
		return base("offline", "saved", offlineWhy(x)+"，会话恢复后才会收到", "")
	}
	if a.DeliveryStage == "dispatched" {
		return base("queued", "dispatched", "已送入会话，等待确认处理", "")
	}
	if a.ClaimedAt != nil {
		return base("queued", "claimed", "已领取，等待确认处理", "")
	}
	canNow, why := wakeAbility(x)
	if canNow {
		return base("queued", "saved", "已保存待送（"+why+"）", "")
	}
	return base("queued", "saved", why, "")
}

func (h *Hub) sessionTurns(ctx context.Context, key string, before time.Time, limit int) (*turnsOut, error) {
	x, err := h.store.GetSession(ctx, key)
	if err != nil {
		return nil, apiErr(err)
	}
	if limit <= 0 {
		limit = turnsDefault
	}
	limit = min(limit, turnsMax)
	starts, err := h.store.TurnStarts(ctx, key, before, limit+1)
	if err != nil {
		return nil, err
	}
	out := &turnsOut{}
	var lo time.Time
	if len(starts) > limit {
		out.Body.More = true
		lo = starts[limit-1]
		out.Body.Before = lo.UTC().Format(time.RFC3339Nano)
	}
	// 往前多取一段：判断最早一轮的唤醒来源及是否命中更早页的轮次；
	// 翻页时往后多看 2 分钟：仅用于判断边界消息是否已匹配到更新一页的轮次，避免跨页重复展示（R-902）。
	from := lo
	if !from.IsZero() {
		from = from.Add(-wakeLookback)
	}
	evTo := before
	if !evTo.IsZero() {
		evTo = evTo.Add(2 * time.Minute)
	}
	evs, err := h.store.EventsBetween(ctx, key, from, evTo)
	if err != nil {
		return nil, err
	}
	replies, err := h.store.TurnReplies(ctx, key, lo, before)
	if err != nil {
		return nil, err
	}
	liveMsgs, err := h.store.TurnMessages(ctx, key, lo, before)
	if err != nil {
		return nil, err
	}
	acts, err := h.store.SessionActs(ctx, key)
	if err != nil {
		return nil, err
	}
	if out.Body.Models, err = h.store.AgentModels(ctx, key); err != nil {
		return nil, err
	}

	// 1. 事件 → 轮（同时记录相邻页边界轮次，仅用于分页去重）
	var turns []*Turn
	var lookbackTurns []*Turn
	var lookaheadTurns []*Turn
	cur := func(at time.Time) *Turn {
		if len(turns) == 0 {
			turns = append(turns, &Turn{ID: "pre", Start: at, ReplyKind: "none"})
		}
		return turns[len(turns)-1]
	}
	addTool := func(sum *ToolSum, ev protocol.Event, sub bool) {
		sum.N++
		if sub {
			sum.Sub++
		}
		if len(sum.List) < 200 {
			sum.List = append(sum.List, ToolCall{Name: strings.TrimPrefix(ev.ToolName, "mcp__"), Brief: ev.ToolBrief, At: ev.Time, Sub: sub})
		}
	}
	var wk wakeTrack
	var mids []protocol.Event // 一轮进行中对网页消息的当场回答，等网页消息放好再挂上（R-678）
	for _, ev := range evs {
		sub := ev.AgentID != ""
		if !lo.IsZero() && ev.Time.Before(lo) {
			if !sub {
				switch ev.Name {
				case "UserPromptSubmit":
					t := &Turn{ID: ev.TurnID, Start: ev.Time, Source: "terminal", Prompt: ev.Prompt, PromptID: ev.ID, ReplyKind: "none"}
					if t.ID == "" {
						t.ID = ev.ID
					}
					if ev.Source == protocol.SourceAuto {
						t.Source, t.Prompt = "wake", ""
						t.Wake, t.WakeNote = wk.kind(ev)
					}
					lookbackTurns = append(lookbackTurns, t)
				case "Stop":
					if len(lookbackTurns) > 0 {
						end := ev.Time
						lookbackTurns[len(lookbackTurns)-1].End = &end
					}
				}
			}
			wk.see(ev) // 这一页之前的，只用来判断唤醒来源与边界归属
			continue
		}
		if !before.IsZero() && !ev.Time.Before(before) {
			if !sub && ev.Name == "UserPromptSubmit" {
				t := &Turn{ID: ev.TurnID, Start: ev.Time, Source: "terminal", Prompt: ev.Prompt, PromptID: ev.ID, ReplyKind: "none"}
				if t.ID == "" {
					t.ID = ev.ID
				}
				if ev.Source == protocol.SourceAuto {
					t.Source, t.Prompt = "wake", ""
					t.Wake, t.WakeNote = wk.kind(ev)
				}
				lookaheadTurns = append(lookaheadTurns, t)
			}
			continue
		}
		switch {
		case ev.Name == protocol.EventMidReply && !sub:
			if strings.TrimSpace(ev.LastReply) != "" {
				mids = append(mids, ev)
			}
			continue
		case ev.Name == "UserPromptSubmit" && !sub:
			t := &Turn{ID: ev.TurnID, Start: ev.Time, Source: "terminal", Prompt: ev.Prompt, PromptID: ev.ID, ReplyKind: "none"}
			if t.ID == "" {
				t.ID = ev.ID
			}
			if ev.Source == protocol.SourceAuto {
				t.Source, t.Prompt = "wake", ""
				t.Wake, t.WakeNote = wk.kind(ev)
			}
			turns = append(turns, t)
		case ev.Name == "PreToolUse":
			t := cur(ev.Time)
			if asksUser(ev.ToolName) && !sub {
				t.Items = append(t.Items, TurnItem{Act: store.Act{ID: ev.ID, Kind: ItemAsk, At: ev.Time, Text: ev.ToolBrief, Via: ev.ToolName}, Refs: textRefs(ev.ToolBrief)})
				continue
			}
			if t.End != nil {
				addTool(&t.AfterTool, ev, sub)
			} else {
				addTool(&t.Tools, ev, sub)
			}
		case ev.Name == "Stop" && !sub:
			t := cur(ev.Time)
			end := ev.Time
			t.End, t.ReplyID = &end, ev.ID
			if r, ok := replies[ev.ID]; ok {
				t.Reply, t.ReplyKind = r, "full"
			} else if ev.LastReply != "" {
				t.Reply, t.ReplyKind = ev.LastReply, "brief"
			}
		case ev.Name == "SessionEnd" && !sub && (ev.Reason == protocol.EndLostGone || ev.Reason == protocol.EndManagedReaped):
			t := cur(ev.Time)
			it := TurnItem{Act: store.Act{ID: ev.ID, Kind: ItemEnded, At: ev.Time, Via: ev.Reason}}
			if t.End != nil {
				t.After = append(t.After, it)
			} else {
				t.Items = append(t.Items, it)
			}
		case (ev.Name == "SessionStart" && ev.Source == "compact") || (ev.Name == "PreCompact" && ev.Tool == protocol.ToolAgy):
			t := cur(ev.Time)
			it := TurnItem{Act: store.Act{ID: ev.ID, Kind: ItemCompact, At: ev.Time}}
			if t.End != nil {
				t.After = append(t.After, it)
			} else {
				t.Items = append(t.Items, it)
			}
		case ev.Name == protocol.EventWait:
			t := cur(ev.Time)
			t.Waits = append(t.Waits, TurnWait{At: ev.Time, Until: ev.Until})
		}
		wk.see(ev)
	}
	// 最新一轮没有记下回复时，用会话上存的最后回复（它就是这一轮的）
	if n := len(turns); n > 0 && turns[n-1].Reply == "" && turns[n-1].End != nil && before.IsZero() {
		if lr, err := h.store.GetLastReply(ctx, key); err == nil && lr != nil && !lr.At.Before(turns[n-1].Start) {
			turns[n-1].Reply, turns[n-1].ReplyKind = lr.Text, "full"
		}
	}

	// 2. 纸鸢记录按时间并入
	inWindow := func(at time.Time) bool {
		return (lo.IsZero() || !at.Before(lo)) && (before.IsZero() || at.Before(before))
	}
	findIn := func(list []*Turn, at time.Time) *Turn {
		var t *Turn
		for _, x := range list {
			if x.Start.After(at) {
				break
			}
			t = x
		}
		return t
	}
	find := func(at time.Time) *Turn { return findIn(turns, at) }
	const slack = 3 * time.Second
	turns, placed := placeMidWeb(turns, acts, inWindow, slack)
	indexTurns := func(list []*Turn) map[string]*Turn {
		m := make(map[string]*Turn, len(list))
		for _, t := range list {
			if t.ID != "" {
				m[t.ID] = t
			}
		}
		return m
	}
	byID := indexTurns(turns)
	lookbackByID := indexTurns(lookbackTurns)
	lookaheadByID := indexTurns(lookaheadTurns)
	// matchInboxTurn 将一条已送达消息严格匹配到所属轮次（R-902）：
	//  1. 有真实轮 ID 时按 ID 精确命中；
	//  2. ks-wait 或无轮 ID 的向前窗口只认自动唤醒/网页轮，绝不错挂到无关手工终端输入；
	//  3. 兜底只认送达时刻仍未结束的轮次（t.End == nil || !d.After(t.End.Add(slack))），绝不把 Stop 后的消息挂回已结束的旧轮。
	matchInboxTurn := func(list []*Turn, idx map[string]*Turn, a store.Act) *Turn {
		if a.DeliveredAt == nil {
			return nil
		}
		if a.DeliveredTurn != "" && a.DeliveredTurn != "ks-wait" && a.DeliveredTurn != acpPromptTurn {
			if bt, ok := idx[a.DeliveredTurn]; ok {
				return bt
			}
			return nil
		}
		d := *a.DeliveredAt
		// 经 ks wait 送达时，醒来的新轮次紧跟在送达之后；只匹配自动唤醒/网页轮，避免错挂到无关手工输入。
		for _, lead := range []time.Duration{0, slack} {
			for _, cand := range list {
				if cand.Start.Before(d.Add(-lead)) || !cand.Start.Before(d.Add(2*time.Minute)) {
					continue
				}
				if cand.Source == "wake" || cand.Source == "web" {
					return cand
				}
				// 兼容早期未记 turn_id 的同步 hook 注入：仅当提问时间与送达时间几乎重合（±slack）且不是 ks-wait 时才匹配
				if a.DeliveredTurn == "" && !cand.Start.After(d.Add(slack)) && !d.After(cand.Start.Add(slack)) {
					return cand
				}
			}
		}
		// 兜底：Codex 运行中前台 ks wait 在同一开放轮内收到消息；已结束的旧轮（d > End + slack）绝不挂回。
		if cand := findIn(list, d); cand != nil {
			if cand.End == nil || !d.After(cand.End.Add(slack)) {
				return cand
			}
		}
		return nil
	}
	var lastRealTurn *Turn
	if len(turns) > 0 {
		lastRealTurn = turns[len(turns)-1]
	}
	var standalone []*Turn
	for _, a := range acts {
		it := TurnItem{Act: a, Refs: actRefs(a)}
		if a.Kind == store.ActAgent {
			it.Model = out.Body.Models[a.Agent]
		}
		if a.Kind == store.ActTellOut {
			it.Text = sentBody(a.Text, a.Req)
		}
		if a.Kind == store.ActInbox {
			// 未投递的网页消息只在最新页的 pending 展示，保留下线接任提示。
			// 已投递但找不到对应轮次的消息才按发送时间插入历史。
			if a.Web && a.DeliveredAt == nil && a.Status != store.DecClosed {
				if before.IsZero() {
					it.Delivery = h.webDeliveryFor(ctx, a, x, false, false)
					out.Body.Pending = append(out.Body.Pending, it)
				}
				continue
			}
			t := placed[a.ID]
			if t == nil && a.DeliveredAt != nil {
				t = matchInboxTurn(turns, byID, a)
			}
			if t == nil {
				// 核对是否属于相邻页的轮次，避免翻页时重复产出独立条目
				if a.DeliveredAt != nil {
					if matchInboxTurn(lookaheadTurns, lookaheadByID, a) != nil || matchInboxTurn(lookbackTurns, lookbackByID, a) != nil {
						continue
					}
					if a.DeliveredTurn != "" && a.DeliveredTurn != "ks-wait" && a.DeliveredTurn != acpPromptTurn && !inWindow(*a.DeliveredAt) {
						continue
					}
					if a.DeliveredTurn == acpPromptTurn && !inWindow(*a.DeliveredAt) {
						continue
					}
				}
				// 还没匹配到任何轮次的网页消息：按实际时间作为独立网页节点插入时间线（分页按 [lo, before) 严格划分，不重不漏）
				if a.Web {
					msgAt := a.At
					if msgAt.IsZero() && a.DeliveredAt != nil {
						msgAt = *a.DeliveredAt
					}
					if !inWindow(msgAt) {
						continue
					}
					it.Delivery = h.webDeliveryFor(ctx, a, x, false, true)
					it.Label, it.Text = inboxText(a)
					standalone = append(standalone, &Turn{
						ID:         "web:" + a.ID,
						Start:      msgAt,
						Source:     "web",
						Standalone: true,
						Inbox:      []TurnItem{it},
						ReplyKind:  "none",
					})
				}
				continue
			}
			if a.Web {
				it.Delivery = h.webDeliveryFor(ctx, a, x, t.End == nil && t == lastRealTurn, false)
				if t.Source == "wake" {
					t.Source = "web"
				}
			}
			it.Label, it.Text = inboxText(a)
			t.Inbox = append(t.Inbox, it)
			continue
		}
		if !inWindow(a.At) {
			continue
		}
		t := find(a.At)
		if t == nil {
			// 会话最早的提问之前（只在第一页）：放进最前面那段没有提问的
			if len(turns) == 0 || turns[0].ID != "pre" {
				turns = append([]*Turn{{ID: "pre", Start: a.At, ReplyKind: "none"}}, turns...)
			}
			t = turns[0]
		}
		if t.End != nil && a.At.After(t.End.Add(slack)) {
			t.After = append(t.After, it)
		} else {
			t.Items = append(t.Items, it)
		}
	}
	turns = attachTurnMessages(turns, liveMsgs, slack)
	attachMidReplies(turns, mids, slack)
	if len(standalone) > 0 {
		turns = append(turns, standalone...)
		sort.SliceStable(turns, func(i, j int) bool { return turns[i].Start.Before(turns[j].Start) })
	}
	for _, t := range turns {
		sortItems(t.Items)
		sortItems(t.After)
		t.Tools.Names = toolNames(t.Tools.List)
		t.AfterTool.Names = toolNames(t.AfterTool.List)
		if t.Inbox == nil {
			t.Inbox = []TurnItem{}
		}
		if t.Items == nil {
			t.Items = []TurnItem{}
		}
		if t.After == nil {
			t.After = []TurnItem{}
		}
		out.Body.Turns = append(out.Body.Turns, *t)
	}
	if out.Body.Turns == nil {
		out.Body.Turns = []Turn{}
	}
	if out.Body.Pending == nil {
		out.Body.Pending = []TurnItem{}
	}
	if before.IsZero() {
		if out.Body.Running, err = h.runningTasks(ctx, x, acts, out.Body.Models); err != nil {
			return nil, err
		}
	}
	if out.Body.Running == nil {
		out.Body.Running = []RunTask{}
	}
	// 3. 对象索引（全会话）
	texts, err := h.store.SessionTexts(ctx, key)
	if err != nil {
		return nil, err
	}
	out.Body.Objects = sessionObjects(acts, texts)
	return out, nil
}

// placeMidWeb 处理经 ACP 直接送进托管 agy 会话的网页消息（送达时记的轮是 acp-prompt，R-678）。
//   - 送达时正有一轮在跑：agy 把这句话并进这一轮。在送达时刻把这一轮切开，这句话起新的一段，排在送达前的工具和记录之后；
//     agy 随后把这句话记成一次提问（晚一些才记下），那不是新的一轮：这一段还在跑就并进来，已经结束的改记为后台任务通知；
//   - 送达时没有在跑的轮：这句话开启新的一轮。agy 记下的提问就是这句话本身，这一轮算网页开启的，不再另画终端气泡。
//
// 返回处理后的轮和「网页消息 ID → 放进的轮」。
func placeMidWeb(turns []*Turn, acts []store.Act, inWindow func(time.Time) bool, slack time.Duration) ([]*Turn, map[string]*Turn) {
	placed := map[string]*Turn{}
	for _, a := range acts {
		if a.Kind != store.ActInbox || !a.Web || a.DeliveredAt == nil || a.DeliveredTurn != acpPromptTurn {
			continue
		}
		d := *a.DeliveredAt
		if !inWindow(d) {
			continue
		}
		// 送达前后不远处开始、提问就是这句话的那一轮（同 sessionTurns 里按送达时间找轮的范围）
		var near []*Turn
		for _, x := range turns {
			if !x.Start.Before(d.Add(-slack)) && x.Start.Before(d.Add(2*time.Minute)) {
				near = append(near, x)
			}
		}
		echo := echoTurn(near, a.Text)
		i := -1
		for j, x := range turns {
			if x.Start.After(d) {
				break
			}
			i = j
		}
		mid := i >= 0 && turns[i] != echo && d.After(turns[i].Start.Add(slack)) && (turns[i].End == nil || turns[i].End.After(d))
		if !mid {
			if echo != nil {
				echo.Source, echo.Prompt = "web", ""
				placed[a.ID] = echo
			}
			continue
		}
		n := splitTurn(turns[i], d, "web:"+a.ID)
		turns = append(turns[:i+1], append([]*Turn{n}, turns[i+1:]...)...)
		placed[a.ID] = n
		if echo == nil {
			continue
		}
		if n.End == nil {
			mergeTurn(n, echo)
			for j, x := range turns {
				if x == echo {
					turns = append(turns[:j], turns[j+1:]...)
					break
				}
			}
		} else {
			echo.Source, echo.Prompt, echo.Wake = "wake", "", "bg"
		}
	}
	return turns, placed
}

// acpPromptTurn 是 daemon 经 ACP 把网页消息直接送进托管 agy 会话时记的轮（R-639）。
const acpPromptTurn = "acp-prompt"

// mergeTurn 把 agy 晚记下的那次「提问」并进还在跑的这一段（R-678）。
func mergeTurn(n, e *Turn) {
	n.Tools.List = append(n.Tools.List, e.Tools.List...)
	n.Tools.N += e.Tools.N
	n.Tools.Sub += e.Tools.Sub
	n.Items = append(n.Items, e.Items...)
	n.Waits = append(n.Waits, e.Waits...)
	n.End, n.ReplyID, n.Reply, n.ReplyKind = e.End, e.ReplyID, e.Reply, e.ReplyKind
	n.After, n.AfterTool = e.After, e.AfterTool
}

// echoTurn：近处开始的轮里，提问就是这句网页消息的那一轮（agy 记下的提问可能截断，或带上附件路径）。
func echoTurn(near []*Turn, text string) *Turn {
	w := strings.TrimSpace(text)
	if w == "" {
		return nil
	}
	for _, x := range near {
		p := strings.TrimSpace(x.Prompt)
		if x.Source == "terminal" && p != "" && (strings.HasPrefix(p, w) || strings.HasPrefix(w, p)) {
			return x
		}
	}
	return nil
}

// splitTurn 在 at 时刻切开 t：at 及之后的工具调用、节点、待命记录，以及在 at 之后结束的回复，归新的一段。
func splitTurn(t *Turn, at time.Time, id string) *Turn {
	n := &Turn{ID: id, Start: at, Source: "web", ReplyKind: "none"}
	var keep []ToolCall
	for _, c := range t.Tools.List {
		if c.At.Before(at) {
			keep = append(keep, c)
			continue
		}
		n.Tools.List = append(n.Tools.List, c)
		n.Tools.N++
		t.Tools.N--
		if c.Sub {
			n.Tools.Sub++
			t.Tools.Sub--
		}
	}
	t.Tools.List = keep
	var items []TurnItem
	for _, it := range t.Items {
		if it.At.Before(at) {
			items = append(items, it)
		} else {
			n.Items = append(n.Items, it)
		}
	}
	t.Items = items
	var waits []TurnWait
	for _, w := range t.Waits {
		if w.At.Before(at) {
			waits = append(waits, w)
		} else {
			n.Waits = append(n.Waits, w)
		}
	}
	t.Waits = waits
	if t.End != nil && !t.End.Before(at) {
		n.End, n.ReplyID, n.Reply, n.ReplyKind, n.AfterTool = t.End, t.ReplyID, t.Reply, t.ReplyKind, t.AfterTool
		t.End, t.ReplyID, t.Reply, t.ReplyKind, t.AfterTool = nil, "", "", "none", ToolSum{}
	}
	return n
}

func normReplyText(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// shouldDedupeMidReplyWithStop 统一历史（turns.go）与实时（liveTurns.ts）对 mid_reply 与 Stop 的去重语义（V3 #10 / P1-10）：
// 仅在有明确因果归属且未出现后续新消息/新回答时才把与 Stop 完全同文的末尾 note 合并去重，绝不仅凭文本相等误删独立短答。
func shouldDedupeMidReplyWithStop(host *Turn, note TurnNote, isLastNote bool) bool {
	if !isLastNote {
		return false
	}
	nt := normReplyText(note.Text)
	stopNorm := normReplyText(host.Reply)
	if nt == "" || stopNorm == "" || nt != stopNorm {
		return false
	}
	// 若该 note 之后已有不同正文的 final 正式消息，说明 note 不是轮尾收尾回复
	if !note.At.IsZero() {
		for _, m := range host.Messages {
			if m.Phase != "final" {
				continue
			}
			mt := normReplyText(m.Text)
			if mt != "" && mt != nt && m.At.After(note.At) {
				return false
			}
		}
	}
	var lastWeb *TurnItem
	for i := len(host.Inbox) - 1; i >= 0; i-- {
		if host.Inbox[i].Web && host.Inbox[i].ID != "" {
			lastWeb = &host.Inbox[i]
			break
		}
	}
	if note.To != "" {
		isLastTarget := lastWeb == nil || note.To == lastWeb.ID
		closeToStop := host.End == nil || note.At.IsZero() || (host.End.Sub(note.At) <= 2*time.Minute && note.At.Sub(*host.End) <= 2*time.Minute)
		return isLastTarget && closeToStop
	}
	// 无 note.to 缺少显式目标归属：禁止仅凭文本相等删除，必须具备有效时间、无更新网页消息且紧邻 Stop（<= 15s）
	if host.End == nil || note.At.IsZero() {
		return false
	}
	if lastWeb != nil {
		webAt := lastWeb.At
		if lastWeb.DeliveredAt != nil && !lastWeb.DeliveredAt.IsZero() {
			webAt = *lastWeb.DeliveredAt
		}
		if !webAt.IsZero() && webAt.After(note.At) {
			return false
		}
	}
	diff := host.End.Sub(note.At)
	if diff < 0 {
		diff = -diff
	}
	return diff <= 15*time.Second
}

// attachMidReplies 把当场回答挂到它回答的那句网页消息所在的轮：回答之前最近送达的那句；找不到时挂在回答时正在进行的轮。
func attachMidReplies(turns []*Turn, mids []protocol.Event, slack time.Duration) {
	if len(mids) == 0 {
		return
	}
	perHost := make(map[*Turn][]TurnNote)
	var hostOrder []*Turn
	for _, ev := range mids {
		if normReplyText(ev.LastReply) == "" {
			continue
		}
		wantPrompt := normReplyText(ev.Prompt)
		var host, matchHost *Turn
		var to, matchTo string
		var best, matchBest time.Time
		for _, t := range turns {
			for _, it := range t.Inbox {
				if !it.Web || it.DeliveredAt == nil || it.DeliveredAt.After(ev.Time.Add(slack)) {
					continue
				}
				if host == nil || it.DeliveredAt.After(best) {
					host, to, best = t, it.ID, *it.DeliveredAt
				}
				if wantPrompt != "" && normReplyText(it.Text) == wantPrompt {
					if matchHost == nil || it.DeliveredAt.After(matchBest) {
						matchHost, matchTo, matchBest = t, it.ID, *it.DeliveredAt
					}
				}
			}
		}
		if matchHost != nil {
			host, to = matchHost, matchTo
		}
		if host == nil {
			for _, t := range turns {
				if t.Start.After(ev.Time) {
					break
				}
				host = t
			}
		}
		if host == nil {
			continue
		}
		if _, seen := perHost[host]; !seen {
			hostOrder = append(hostOrder, host)
		}
		perHost[host] = append(perHost[host], TurnNote{At: ev.Time, Text: ev.LastReply, To: to})
	}
	for _, host := range hostOrder {
		cands := perHost[host]
		sort.SliceStable(cands, func(i, j int) bool { return cands[i].At.Before(cands[j].At) })
		for idx, note := range cands {
			if shouldDedupeMidReplyWithStop(host, note, idx == len(cands)-1) {
				continue
			}
			host.Notes = append(host.Notes, note)
		}
	}
}

// attachTurnMessages 将实时持久化的公开可见助手消息精确归属到所属轮次（R-909）：
//   - 当多个 UserPromptSubmit 共享同一 native turn_id（如 Codex 轮内插话）时，按「Start <= msg.At + slack 的最近一轮」精准区分，绝不把早条消息错挂到后一轮；
//   - 同轮内按 (at, seq, id) 有序排列，支持同轮多条 final、无 Stop、跨轮和乱序补齐。
func attachTurnMessages(turns []*Turn, msgs []store.TurnMessage, slack time.Duration) []*Turn {
	if len(msgs) == 0 {
		return turns
	}
	for _, m := range msgs {
		var host *Turn
		hostIdx := -1
		if m.TurnID != "" {
			for i, t := range turns {
				if t.Start.After(m.At.Add(slack)) {
					break
				}
				if t.ID == m.TurnID {
					host = t
					hostIdx = i
				}
			}
			// placeMidWeb 会把进行中轮次在网页插话送达时刻切出 id="web:<act.ID>" 的后续半轮：
			// 若该消息晚于后续半轮起点且中间未跨越新的非拆出轮，则归属到最新拆出半轮，避免消息错挂到用户气泡上方。
			if host != nil && hostIdx >= 0 {
				for j := hostIdx + 1; j < len(turns); j++ {
					cand := turns[j]
					if cand.Start.After(m.At.Add(slack)) {
						break
					}
					if cand.Standalone {
						continue
					}
					if cand.Source == "web" && strings.HasPrefix(cand.ID, "web:") {
						host = cand
						continue
					}
					break
				}
			}
		}
		if host == nil {
			for _, t := range turns {
				if t.Start.After(m.At.Add(slack)) {
					break
				}
				host = t
			}
		}
		if host == nil {
			if len(turns) == 0 || turns[0].ID != "pre" {
				turns = append([]*Turn{{ID: "pre", Start: m.At, ReplyKind: "none"}}, turns...)
			}
			host = turns[0]
		}
		host.Messages = append(host.Messages, toHubTurnMessage(m))
	}
	for _, t := range turns {
		if len(t.Messages) > 1 {
			sort.SliceStable(t.Messages, func(i, j int) bool {
				if !t.Messages[i].At.Equal(t.Messages[j].At) {
					return t.Messages[i].At.Before(t.Messages[j].At)
				}
				if t.Messages[i].Seq != t.Messages[j].Seq {
					return t.Messages[i].Seq < t.Messages[j].Seq
				}
				return t.Messages[i].ID < t.Messages[j].ID
			})
		}
	}
	return turns
}

func sortItems(a []TurnItem) {
	sort.SliceStable(a, func(i, j int) bool { return a[i].At.Before(a[j].At) })
}

func toolNames(list []ToolCall) []ToolName {
	m := map[string]int{}
	var order []string
	for _, c := range list {
		if m[c.Name] == 0 {
			order = append(order, c.Name)
		}
		m[c.Name]++
	}
	out := make([]ToolName, 0, len(order))
	for _, n := range order {
		out = append(out, ToolName{Name: n, N: m[n]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].N > out[j].N })
	return out
}

// sessionObjects 算对象索引：记录里出现过的需求 / 决策（以记录为准，文字里提到的只用来点亮相关的轮），
// 待你答的决策排最前，其余按最近动过排序；再加子任务 / 消息 / 简报的计数。
func sessionObjects(acts []store.Act, texts []store.SessionText) []SessionObject {
	idx := map[string]*SessionObject{}
	var order []*SessionObject
	get := func(code, kind string) *SessionObject {
		if o, ok := idx[code]; ok {
			return o
		}
		o := &SessionObject{Code: code, Kind: kind, Items: []string{}}
		idx[code] = o
		order = append(order, o)
		return o
	}
	counts := map[string]*SessionObject{}
	count := func(kind, id string, at time.Time) {
		o := counts[kind]
		if o == nil {
			o = &SessionObject{Code: kind, Kind: kind, Items: []string{}}
			counts[kind] = o
		}
		o.Items = append(o.Items, id)
		if at.After(o.Last) {
			o.Last = at
		}
	}
	for _, a := range acts {
		id := a.ID
		if a.Req != "" {
			o := get(a.Req, "req")
			o.Items = append(o.Items, id)
			if a.ReqTitle != "" {
				o.Title = a.ReqTitle
			}
			if a.ReqStatus != "" {
				o.Status = a.ReqStatus
			}
			if a.At.After(o.Last) {
				o.Last = a.At
			}
		}
		if a.Dec != "" {
			o := get(a.Dec, "dec")
			o.Items = append(o.Items, id)
			o.Title, o.Status = a.DecTitle, a.DecStatus
			o.Pending = a.DecStatus == store.DecPending
			if a.At.After(o.Last) {
				o.Last = a.At
			}
		}
		switch {
		case a.Kind == store.ActAgent:
			count("agents", id, a.At)
		case a.Kind == store.ActTellOut, a.Kind == store.ActInbox && a.Via == store.KindTell:
			count("messages", id, a.At)
		case a.Kind == store.ActBrief:
			count("briefs", id, a.At)
		}
	}
	// 提问 / 回复里提到的编号：只点亮已在索引里的对象
	for _, t := range texts {
		for _, code := range textRefs(t.Text) {
			o, ok := idx[code]
			if !ok {
				continue
			}
			id := "r:" + t.EventID
			if strings.HasPrefix(t.EventID, "m:") {
				id = t.EventID
			} else if t.Prompt {
				id = "p:" + t.EventID
			}
			if len(o.Items) == 0 || o.Items[len(o.Items)-1] != id {
				o.Items = append(o.Items, id)
			}
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Pending != order[j].Pending {
			return order[i].Pending
		}
		return order[i].Last.After(order[j].Last)
	})
	out := make([]SessionObject, 0, len(order)+3)
	for _, o := range order {
		out = append(out, *o)
	}
	for _, k := range []string{"agents", "messages", "briefs"} {
		if o := counts[k]; o != nil {
			out = append(out, *o)
		}
	}
	return out
}

type replyOut struct {
	Body struct {
		ID       string      `json:"id" doc:"这句话的记录 ID"`
		Code     string      `json:"code" doc:"记录编号（D-x）"`
		Delivery WebDelivery `json:"delivery"`
	}
}

type repliesOut struct {
	Body struct {
		Replies []TurnItem `json:"replies" doc:"最近在网页上发给它的话（新的在前，最多 20 条），带送达状态"`
	}
}

func (h *Hub) registerSessionTurns(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "session-turns", Method: http.MethodGet, Path: "/api/sessions/{key}/turns", Tags: []string{"sessions"},
		Summary: "会话按轮的时间线（R-273）：每轮你说的话 / 纸鸢送达的消息、纸鸢动作、工具汇总、回复；附对象索引"},
		func(ctx context.Context, in *struct {
			Key    string `path:"key"`
			Before string `query:"before" doc:"只要这个时间之前开始的轮（上一页返回的 before）；不传是最新一页"`
			Limit  int    `query:"limit" doc:"最多几轮，默认 12、最多 50"`
		}) (*turnsOut, error) {
			var before time.Time
			if in.Before != "" {
				t, err := time.Parse(time.RFC3339Nano, in.Before)
				if err != nil {
					return nil, huma.Error400BadRequest("before 不是合法时间")
				}
				before = t
			}
			return h.sessionTurns(ctx, in.Key, before, in.Limit)
		})
	huma.Register(api, huma.Operation{OperationID: "session-replies", Method: http.MethodGet, Path: "/api/sessions/{key}/replies", Tags: []string{"sessions"},
		Summary: "网页上发给会话的话和它们的送达状态（R-273）"},
		func(ctx context.Context, in *keyPath) (*repliesOut, error) {
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, apiErr(err)
			}
			acts, err := h.store.SessionActs(ctx, in.Key)
			if err != nil {
				return nil, err
			}
			out := &repliesOut{}
			out.Body.Replies = []TurnItem{}
			for i := len(acts) - 1; i >= 0 && len(out.Body.Replies) < 20; i-- {
				if a := acts[i]; a.Kind == store.ActInbox && a.Web {
					out.Body.Replies = append(out.Body.Replies, TurnItem{Act: a, Refs: []string{}, Delivery: h.webDeliveryFor(ctx, a, x, false, false)})
				}
			}
			return out, nil
		})
	h.registerBackfillOwner(api)
}

// RunTask 是一个在跑的子任务或后台命令（R-273 验收第 5 条：名字 · 模型 · 时长，不显示原始命令）。
type RunTask struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind" enum:"agent,shell"`
	Name      string    `json:"name" doc:"子任务的任务描述 / 后台命令的描述；没有描述时为空（不拿命令原文顶替）"`
	Type      string    `json:"type,omitempty" doc:"子任务类型（Explore 等）或后台命令的类别（build / deploy / service / poll / other）"`
	Model     string    `json:"model,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// runningTasks：会话在跑的后台任务。子任务的名字取派子任务时记下的描述（lane_agents），后台命令取 run_in_background 的描述，
// 没写描述（描述就是命令本身）时只给类别。
func (h *Hub) runningTasks(ctx context.Context, x store.Session, acts []store.Act, models map[string]string) ([]RunTask, error) {
	if x.State == store.StateEnded {
		return nil, nil
	}
	names := map[string]store.Act{}
	for _, a := range acts {
		if a.Kind == store.ActAgent {
			names[a.Agent] = a
		}
	}
	shells, err := h.store.RunningShells(ctx, x.Key)
	if err != nil {
		return nil, err
	}
	byTask := map[string]protocol.ShellCmd{}
	for _, c := range shells {
		if c.Task != "" {
			byTask[c.Task] = c
		}
	}
	shellName := func(c protocol.ShellCmd) string {
		if c.Label == "" || c.Label == c.Cmd || strings.HasPrefix(c.Cmd, strings.TrimSuffix(c.Label, "…")) {
			return ""
		}
		return c.Label
	}
	var out []RunTask
	seen := map[string]bool{}
	for _, t := range x.Tasks {
		r := RunTask{ID: t.ID, Kind: t.Kind, StartedAt: t.StartedAt}
		if t.Kind == "agent" {
			a := names[t.ID]
			r.Name, r.Type, r.Model = a.Text, t.AgentType, models[t.ID]
			if r.Name == "" {
				r.Name = t.Label
			}
			if r.Type == "" {
				r.Type = a.Note
			}
		} else if c, ok := byTask[t.ID]; ok {
			r.Name, r.Type = shellName(c), c.Kind
			seen[c.Ref] = true
		} else {
			r.Type = "other" // 旧版 daemon 只报了命令：不显示命令原文
		}
		out = append(out, r)
	}
	for _, c := range shells {
		if seen[c.Ref] || (c.Task != "" && slicesHasTask(x.Tasks, c.Task)) {
			continue
		}
		out = append(out, RunTask{ID: c.Ref, Kind: "shell", Name: shellName(c), Type: c.Kind, StartedAt: time.UnixMilli(c.Start).UTC()})
	}
	return out, nil
}

func slicesHasTask(ts []store.BgTask, id string) bool {
	for _, t := range ts {
		if t.ID == id {
			return true
		}
	}
	return false
}

// subWakeGap：老记录里子任务结束后多久之内的自动唤醒算子任务回报。
const subWakeGap = 30 * time.Second

// wakeLookback：判断一页最早一轮的唤醒来源时往前多看的时长。
const wakeLookback = 30 * time.Minute

// wakeTrack 顺着事件记下「上一轮之后」发生的待命结束、子任务结束，用来判断下一条自动注入的消息是谁送来的（R-287）。
// ks wait 在 Claude Code 里是后台命令，它结束时会话收到的是一条普通的后台命令通知，只有对上 KsWaitEnd 才知道是纸鸢送达。
type wakeTrack struct {
	waitEnd  string // 上一轮开始后最近一次待命结束的原因：delivered / timeout / canceled
	subDone  time.Time // 主线程上一轮结束后最近一次子任务结束（早于 R-287 的记录靠它认子任务回报）
	mainIdle bool   // 主线程上一轮已结束
}

func (w *wakeTrack) see(ev protocol.Event) {
	sub := ev.AgentID != ""
	switch {
	case ev.Name == "UserPromptSubmit" && !sub:
		*w = wakeTrack{}
	case ev.Name == "Stop" && !sub:
		w.mainIdle, w.subDone = true, time.Time{}
	case ev.Name == "SubagentStop" && w.mainIdle && ev.AgentType != "":
		// 只认派出的子任务（带类型）；Claude Code 自己的内部子代理结束时也发 SubagentStop，但不带类型、也不会唤醒会话
		w.subDone = ev.Time
	case ev.Name == protocol.EventWaitEnd:
		w.waitEnd = ev.Reason
	}
}

// kind 给一条自动注入的提问判来源。
func (w *wakeTrack) kind(ev protocol.Event) (string, string) {
	if ev.Wake == "" || ev.Wake == protocol.WakeBg {
		switch w.waitEnd {
		case "delivered":
			return "kite", ""
		case "timeout":
			return "timeout", ""
		}
	}
	if ev.Wake != "" {
		return ev.Wake, ev.WakeNote
	}
	// 子任务交回结果时会话马上被唤醒；隔得久的是别的通知
	if !w.subDone.IsZero() && ev.Time.Sub(w.subDone) < subWakeGap {
		return protocol.WakeAgent, ""
	}
	return protocol.WakeBg, ""
}
