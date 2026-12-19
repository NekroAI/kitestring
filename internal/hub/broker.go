package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// broker 向 Web 端推送变化（SSE）。两种消息：
//   - changed：某类数据变了，网页重新拉取（需求、决策等低频变化）；
//   - session：一个会话的最新完整数据，网页直接替换缓存里那一条，不再整表重拉（R-56，Agent 事件是高频的）。
//
// 每条消息带一个递增序号 rev。会话列表接口返回查询开始时的 rev，网页把列表请求在途期间收到的、
// 序号更新的会话推送重新叠加上去，旧的列表结果不会盖掉新的推送。
// 慢客户端的缓冲区满了丢消息时，记下“欠账”，缓过来后补发一次全量重拉，不会漏。
//
// 反向代理缓冲了 SSE、网页收不到 hello 时，网页改用长轮询（R-556，GET /api/stream/poll）：
// broker 留着最近 ringSize 条消息（带 rev），长轮询按游标补发；游标早于留存范围或 Hub 重启过（boot 不同）就让网页全量重拉。
type broker struct {
	mu     sync.Mutex
	rev    int64
	subs   map[*sub]struct{}
	guests map[*guestSub]struct{} // 分享访客的实时通道（R-281）：只收「有变化」的信号，不带数据
	ring   [ringSize]pollEvent    // 最近的消息，按 rev % ringSize 存放
	wake   chan struct{}          // 每来一条消息就关闭并换新，叫醒等待中的长轮询
	boot   string                 // 本次启动的标识，Hub 重启后 rev 从头计，靠它识别旧游标
}

// ringSize：长轮询能补发的最近消息条数（R-909 增至 512，支撑高频实时消息流的弱网补齐）。
const ringSize = 512

// pollWaitMax：长轮询单次最长等待（秒）。外网反代链路实测 50 秒以内的请求不受影响。
const pollWaitMax = 50

// pollEvent 是长轮询返回的一条消息，event / data 与 SSE 里的同名字段一致。
type pollEvent struct {
	Rev   int64  `json:"rev"`
	Event string `json:"event"`
	Data  string `json:"data"`
}

// guestSub 是一个访客的实时连接：任何变化都只往 ch 里放一个信号（满了就是已有信号待处理，天然合并），
// 访客页收到后重新拉取它看得到的内容；gone 关闭表示链接被撤回 / 分享失效，连接要立刻断开。
type guestSub struct {
	shareID, linkID string
	ch              chan struct{}
	gone            chan struct{}
	once            sync.Once
}

func (g *guestSub) close() { g.once.Do(func() { close(g.gone) }) }

type sub struct {
	ch    chan string // 已编码好的 SSE 消息
	owed  bool        // 丢过消息，要补发一次全量重拉
	owedM sync.Mutex
}

// settle：丢过消息就补发一次全量重拉。
func (s *sub) settle(w http.ResponseWriter) {
	s.owedM.Lock()
	owed := s.owed
	s.owed = false
	s.owedM.Unlock()
	if owed {
		data, _ := json.Marshal(allTopics)
		fmt.Fprintf(w, "event: changed\ndata: %s\n\n", data)
	}
}

// allTopics 是全量重拉时让网页失效的全部数据类型；resync 标记让前端对增量列表（需求 / 决策）回退整份拉取（R-536）。
const allTopics = "resync,sessions,requirements,decisions,projects,devices,plans,settings,lanes,shares,secrets"

func newBroker() *broker {
	return &broker{
		subs:   map[*sub]struct{}{},
		guests: map[*guestSub]struct{}{},
		wake:   make(chan struct{}),
		boot:   strconv.FormatInt(time.Now().UnixNano(), 36),
	}
}

// Rev 返回当前序号（会话列表在查询前读取）。
func (b *broker) Rev() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rev
}

// send 发出一条消息：data 按序号生成 SSE 的 data 行内容。
func (b *broker) send(event string, data func(rev int64) string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rev++
	d := data(b.rev)
	m := "event: " + event + "\ndata: " + d + "\n\n"
	b.ring[b.rev%ringSize] = pollEvent{Rev: b.rev, Event: event, Data: d}
	close(b.wake)
	b.wake = make(chan struct{})
	for s := range b.subs {
		select {
		case s.ch <- m:
		default:
			s.owedM.Lock()
			s.owed = true
			s.owedM.Unlock()
		}
	}
	for g := range b.guests {
		select {
		case g.ch <- struct{}{}:
		default:
		}
	}
}

func (b *broker) addGuest(g *guestSub) {
	b.mu.Lock()
	b.guests[g] = struct{}{}
	b.mu.Unlock()
}

func (b *broker) removeGuest(g *guestSub) {
	b.mu.Lock()
	delete(b.guests, g)
	b.mu.Unlock()
}

// dropGuests 断开分享（linkID 为空时是整个分享）的访客实时连接：撤回、改密码、删除后立刻生效。
func (b *broker) dropGuests(shareID, linkID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for g := range b.guests {
		if g.shareID == shareID && (linkID == "" || g.linkID == linkID) {
			g.close()
		}
	}
}

func (b *broker) publish(topics ...string) {
	data, _ := json.Marshal(strings.Join(topics, ","))
	b.send("changed", func(int64) string { return string(data) })
}

// publishSession 推送一个会话的最新完整数据。
func (b *broker) publishSession(x store.Session) {
	b.send("session", func(rev int64) string {
		data, _ := json.Marshal(struct {
			Rev     int64         `json:"rev"`
			Session store.Session `json:"session"`
		}{rev, x})
		return string(data)
	})
}

// LivePromptPush 是实时推送到前端的单条用户输入/唤醒片段（R-909）。
type LivePromptPush struct {
	ID       string    `json:"id"`
	TurnID   string    `json:"turn_id,omitempty"`
	Source   string    `json:"source"`
	Text     string    `json:"text,omitempty"`
	Wake     string    `json:"wake,omitempty"`
	WakeNote string    `json:"wake_note,omitempty"`
	At       time.Time `json:"at"`
}

// LiveStopPush 是实时推送到前端的单条轮次结束与最终回复片段（R-909）。
type LiveStopPush struct {
	ID        string    `json:"id"`
	TurnID    string    `json:"turn_id,omitempty"`
	At        time.Time `json:"at"`
	Reply     string    `json:"reply,omitempty"`
	ReplyKind string    `json:"reply_kind"`
}

// SessionMsgPush 是 0ms 直推到前端的单会话增量消息事件（SSE event: session_msg，R-909）。
// 前端按 session_key 直接原地合并进当前会话 turns 缓存，无需等待 sessionPushDelay 与整页 HTTP 补拉。
type SessionMsgPush struct {
	Rev        int64           `json:"rev"`
	SessionKey string          `json:"session_key"`
	Kind       string          `json:"kind"` // message | prompt | stop | tool | mid_reply | item | sync
	TurnID     string          `json:"turn_id,omitempty"`
	Message    *TurnMessage    `json:"message,omitempty"`
	Prompt     *LivePromptPush `json:"prompt,omitempty"`
	Stop       *LiveStopPush   `json:"stop,omitempty"`
	Tool       *ToolCall       `json:"tool,omitempty"`
	MidReply   *TurnNote       `json:"mid_reply,omitempty"`
	Item       *TurnItem       `json:"item,omitempty"`
}

// publishSessionMsg 立即推送单会话实时消息/工具/输入增量（不经 300ms 合并延迟）。
func (b *broker) publishSessionMsg(p SessionMsgPush) {
	b.send("session_msg", func(rev int64) string {
		cp := p
		cp.Rev = rev
		data, _ := json.Marshal(cp)
		return string(data)
	})
}

// clock：心跳里的服务端时间（毫秒时间戳）。
func clock() string { return fmt.Sprintf(`{"now":%d}`, time.Now().UnixMilli()) }

func (b *broker) serve(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "不支持流式响应", http.StatusInternalServerError)
		return
	}
	sseHeaders(w) // 不缓存、不改写、不缓冲（R-622：经 Cloudflare 的分享地址也能实时推送）
	s := &sub{ch: make(chan string, 64)}
	b.mu.Lock()
	b.subs[s] = struct{}{}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.subs, s)
		b.mu.Unlock()
	}()
	// hello / ping 带上服务端时间，网页据此对齐时钟（工作台时间线按服务端时间画，R-170）
	fmt.Fprintf(w, "retry: 3000\nevent: hello\ndata: %s\n\n", clock())
	fl.Flush()
	// 心跳用具名事件而不是注释：网页能看到它，据此发现“连接还开着、其实已经断了”的情况（R-65）
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-s.ch:
			fmt.Fprint(w, msg)
			s.settle(w)
			fl.Flush()
		case <-ping.C:
			fmt.Fprintf(w, "event: ping\ndata: %s\n\n", clock())
			s.settle(w)
			fl.Flush()
		}
	}
}

// since 返回 after 之后留存的全部消息；ok 为 false 表示游标对不上（早于留存范围或比当前还新），要全量重拉。调用方持锁。
func (b *broker) since(after int64) (out []pollEvent, ok bool) {
	if after > b.rev || after < 0 {
		return nil, false
	}
	oldest := max(b.rev-ringSize+1, 1)
	if after+1 < oldest {
		return nil, false
	}
	for r := after + 1; r <= b.rev; r++ {
		out = append(out, b.ring[r%ringSize])
	}
	return out, true
}

// pollOut 是长轮询的响应。Hello 为 true 表示握手（没带 after），网页按 SSE 的 hello 处理；
// Now 是服务端时间（毫秒），网页据此对齐时钟，对应 SSE 的 hello / ping。
type pollOut struct {
	Hello  bool        `json:"hello,omitempty"`
	Boot   string      `json:"boot"`
	Rev    int64       `json:"rev"`
	Now    int64       `json:"now"`
	Events []pollEvent `json:"events"`
}

// servePoll 是 /api/stream 的长轮询版本（R-556），给 SSE 被反向代理缓冲的网页用：
//   - 不带 after：握手，立即返回当前 rev 与 boot；
//   - after=<rev>&boot=<boot>&wait=<秒>：返回 after 之后的全部消息；没有就等到有新消息或 wait 到时（上限 50 秒）；
//     游标早于留存范围、boot 对不上（Hub 重启过）时返回一条全量重拉的 changed，与 SSE 的欠账补发同义。
func (b *broker) servePoll(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out := pollOut{Boot: b.boot, Events: []pollEvent{}}
	if q.Get("after") == "" {
		out.Hello = true
		out.Rev = b.Rev()
		writePoll(w, &out)
		return
	}
	after, err := strconv.ParseInt(q.Get("after"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "after 须为整数")
		return
	}
	wait, _ := strconv.Atoi(q.Get("wait"))
	wait = min(max(wait, 0), pollWaitMax)
	timer := time.NewTimer(time.Duration(wait) * time.Second)
	defer timer.Stop()
	for {
		b.mu.Lock()
		rev, wake := b.rev, b.wake
		evs, ok := b.since(after)
		b.mu.Unlock()
		if !ok || q.Get("boot") != b.boot {
			data, _ := json.Marshal(allTopics)
			out.Rev = rev
			out.Events = []pollEvent{{Rev: rev, Event: "changed", Data: string(data)}}
			writePoll(w, &out)
			return
		}
		if len(evs) > 0 || wait == 0 {
			out.Rev = rev
			if len(evs) > 0 {
				out.Events = evs
				out.Rev = evs[len(evs)-1].Rev
			}
			writePoll(w, &out)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
			wait = 0 // 到时：再看一眼，没有新消息就返回空列表
		case <-wake:
		}
	}
}

func writePoll(w http.ResponseWriter, out *pollOut) {
	out.Now = time.Now().UnixMilli()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}
