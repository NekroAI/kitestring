package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/summary"
)

// 工人池（R-86）：PM 用 team 查看本项目的开发会话，用 req_assign 把需求交给开发。

type worker struct {
	Key           string `json:"key"`
	Title         string `json:"title"`
	Tool          string `json:"tool"`
	Device        string `json:"device"`
	Presence      string `json:"presence"`
	ContextTokens int    `json:"context_tokens"`
	ContextMax    int    `json:"context_max"`
	Open          []struct {
		Code   string `json:"code"`
		Title  string `json:"title"`
		Status string `json:"status"`
	} `json:"open"`
}

// 常驻身份的在线状态，按 docs/copywriting.md 5.2（statusSets.presence）
var presenceLabel = map[string]string{"standby": "待命", "working": "运行中", "offline": "空闲"}

func (w worker) line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "- %s「%s」%s · %s@%s", w.Key, clip(w.Title, 40), presenceLabel[w.Presence], w.Tool, w.Device)
	if w.ContextTokens > 0 {
		fmt.Fprintf(&b, " · 上下文 %dk", w.ContextTokens/1000)
	}
	if len(w.Open) == 0 {
		b.WriteString(" · 手上没有需求")
	} else {
		var rs []string
		for _, r := range w.Open {
			rs = append(rs, r.Code+"「"+clip(r.Title, 24)+"」")
		}
		b.WriteString(" · 手上：" + strings.Join(rs, "、"))
	}
	return b.String()
}

func clip(s string, n int) string { return summary.Truncate(strings.Join(strings.Fields(s), " "), n) }

type assignIn struct {
	Requirement string `json:"requirement" jsonschema:"需求编号（如 R-12）"`
	To          string `json:"to" jsonschema:"Dev 会话键（team 列出的 key）或 auto 自动挑选"`
	Comment     string `json:"comment,omitempty" jsonschema:"交代给开发的话"`
	Reason      string `json:"reason,omitempty" jsonschema:"指派草稿时必填：放行理由（项目未开放行时会被拒）"`
}

type needIn struct {
	Count  int    `json:"count" jsonschema:"推荐开几个 Dev 会话（1～5）；0 撤回在等推荐"`
	Reason string `json:"reason,omitempty" jsonschema:"为什么要开（为何需并行、为何子任务不合适）"`
}

type recommendIn struct {
	Count    int    `json:"count" jsonschema:"推荐开几个会话（1～5）"`
	Reason   string `json:"reason" jsonschema:"为什么要开（为何需并行、为何子任务不合适）"`
	Work     string `json:"work,omitempty" jsonschema:"拟指派的需求编号"`
	Duration string `json:"duration,omitempty" jsonschema:"预计用多久，如「两小时」"`
	Minutes  int    `json:"minutes,omitempty" jsonschema:"批准时限（分钟，默认 30，超时视为拒绝）"`
	Role     string `json:"role,omitempty" jsonschema:"身份：默认 dev，也支持 reviewer"`
	Tool     string `json:"tool,omitempty" jsonschema:"推荐工具（请明确写明：agy / codex / claude）；不填时优先选目标设备上支持自动开启的工具（如 agy）"`
	Model    string `json:"model,omitempty" jsonschema:"建议模型"`
	Device   string `json:"device,omitempty" jsonschema:"目标设备名称或 ID；不填默认取主调度所在设备"`
}

type sessionStartIn struct {
	Role        string `json:"role,omitempty" jsonschema:"新会话身份（dev / reviewer / advisor / pm / aide / lite）"`
	Tool        string `json:"tool,omitempty" jsonschema:"工具：agy（默认）、codex 或 claude；能否开、用什么方式开取决于目标设备的设置，先用 session_devices 查"`
	Device      string `json:"device,omitempty" jsonschema:"目标设备名称或 ID；不填时只选主调度所在设备，不可用则报错"`
	Cwd         string `json:"cwd,omitempty" jsonschema:"可选：指定绝对路径；不填按项目在目标设备的已确认目录自动匹配"`
	Worktree    bool   `json:"worktree,omitempty" jsonschema:"为写代码会话创建独立 git worktree（开发默认建议开启）"`
	Model       string `json:"model,omitempty" jsonschema:"可选：指定模型"`
	Mode        string `json:"mode,omitempty" jsonschema:"可选：执行模式 auto / accept_edits / plan / default"`
	Task        string `json:"task,omitempty" jsonschema:"首轮任务说明"`
	HandoffCode string `json:"handoff_code,omitempty" jsonschema:"可选：附带交接单编号 H-x"`
	Wait        bool   `json:"wait,omitempty" jsonschema:"是否等待新会话上线并返回会话键"`
	TimeoutSec  int    `json:"timeout_sec,omitempty" jsonschema:"等待上线时的超时秒数（搭配 wait，默认 60，最大 180）"`
}

type sessionStopIn struct {
	Target  string `json:"target,omitempty" jsonschema:"要结束的会话：会话名或会话键（tool:id），team_sessions 里看；传 \"self\" 或配合 self = true 时结束当前会话自身"`
	Self    bool   `json:"self,omitempty" jsonschema:"true 表示结束当前调用会话自身（开发等所有身份均可用于自退场，可不填 target）"`
	Reason  string `json:"reason,omitempty" jsonschema:"理由（200 字以内），记进会话时间线和指令记录"`
	Force   bool   `json:"force,omitempty" jsonschema:"纸鸢开的会话正在运行时立即中止（默认先送停下提醒，停在稳妥的点后结束）；对终端会话不起作用"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"确认结束纸鸢无法重新开启的会话（如 Claude Code 会话，或该设备没开这种工具的自动开会话）"`
}

type sessionMuteIn struct {
	Target string `json:"target" jsonschema:"要暂停无进展提醒的会话：会话名或会话键（tool:id）"`
	Reason string `json:"reason,omitempty" jsonschema:"暂停理由（200 字以内，暂停时必填）"`
	Off    bool   `json:"off,omitempty" jsonschema:"true 取消暂停"`
}

type briefIn struct {
	Headline string   `json:"headline,omitempty" jsonschema:"一句话结论（≤40 字，工作台常驻条独显）"`
	Look     []string `json:"look,omitempty" jsonschema:"要用户先看的条目（≤3 条，带编号）"`
	Text     string   `json:"text" jsonschema:"简报正文（≤200 字，先结论，提到需求 / 决策写编号；传空串清除）"`
}

type handoffIn struct {
	Doing      string `json:"doing,omitempty" jsonschema:"做到一半的事（需求编号、进度、分支 / worktree）"`
	Agreements string `json:"agreements,omitempty" jsonschema:"口头约定（临时安排先用 arrange_add 记成当前安排）"`
	Caveats    string `json:"caveats,omitempty" jsonschema:"注意事项（坑、在跑进程、别碰的东西）"`
	Waiting    string `json:"waiting,omitempty" jsonschema:"旧栏目，纸鸢接任概览已自动列出，不必写"`
	Rules      string `json:"rules,omitempty" jsonschema:"旧栏目，不必写；口头约定写 agreements"`
	Next       string `json:"next,omitempty" jsonschema:"旧栏目，不必写"`
	Notes      string `json:"notes,omitempty" jsonschema:"旧栏目，等同 caveats"`
}

type arrangeAddIn struct {
	Text   string `json:"text" jsonschema:"临时安排内容（一两句话，直接写要怎样，不重复写谁、何时说的）"`
	Until  string `json:"until,omitempty" jsonschema:"到期：时长（30m / 2h / 24h / 3d）或日期时间；不填默认 24 小时到期，超过 24 小时必填 reason"`
	Reason string `json:"reason,omitempty" jsonschema:"延长理由：有效期超过 24 小时时必填"`
}

type arrangeListIn struct {
	All bool `json:"all,omitempty" jsonschema:"true 连已到期 / 已撤销的一并列出（最近 50 条）"`
}

type arrangeRevokeIn struct {
	Code string `json:"code" jsonschema:"要撤销的安排编号（N-x）"`
}

type arrangeStyleIn struct {
	Reason string   `json:"reason" jsonschema:"一句理由：为什么要这样改（用户在审批里看到）"`
	Text   string   `json:"text,omitempty" jsonschema:"项目工作方式的新全文（与 add / remove 二选一）"`
	Add    []string `json:"add,omitempty" jsonschema:"要追加的条目（一行一条，追加在末尾）"`
	Remove []string `json:"remove,omitempty" jsonschema:"要删去的条目（按整行比较，忽略开头的 - / 1. 等记号）"`
	Clear  bool     `json:"clear,omitempty" jsonschema:"申请清空项目工作方式"`
}

type morningAdviceIn struct {
	Requirement string `json:"requirement" jsonschema:"待验收的需求编号（如 R-12）"`
	Verdict     string `json:"verdict" jsonschema:"pass 建议通过 / return 建议退回 / clear 撤掉建议"`
	Reason      string `json:"reason,omitempty" jsonschema:"理由（pass / return 必填，对照验收标准一两句）"`
}

type morningIn struct {
	Headline *string           `json:"headline,omitempty" jsonschema:"一句话结论（≤40 字，常驻条独显）；不传不改，传空串清除"`
	Look     []string          `json:"look,omitempty" jsonschema:"要用户先看的条目（≤3 条，带编号）；不传不改"`
	Text     *string           `json:"text,omitempty" jsonschema:"总述（≤200 字，先结论）；不传不改，传空串清除"`
	Advice   []morningAdviceIn `json:"advice,omitempty" jsonschema:"逐条验收建议（覆盖该需求上一份，仅待验收需求）"`
}

type commentIn struct {
	Ref    string           `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	Text   string           `json:"text" jsonschema:"留言正文（≤600 字，先结论再分条，提到需求 / 决策写编号）"`
	Images []string         `json:"images,omitempty" jsonschema:"本机附图路径（PNG/JPEG/GIF/WebP）"`
	Blocks []map[string]any `json:"blocks,omitempty" jsonschema:"表达块，字段见 ks help blocks"`
}

type watchIn struct {
	Ref  string `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	Off  bool   `json:"off,omitempty" jsonschema:"true 退订（含因关联而来的默认订阅）；默认订阅"`
	Mode string `json:"mode,omitempty" jsonschema:"all（默认）两档都收 / action 只收要动手的变动"`
}

type watchingIn struct{}

type sessionsIn struct {
	Role        string `json:"role,omitempty" jsonschema:"按身份过滤：aide / advisor / reviewer / pm / dev / lite / none（无身份）"`
	AllProjects bool   `json:"all_projects,omitempty" jsonschema:"列出所有项目的会话"`
	All         bool   `json:"all,omitempty" jsonschema:"包含已结束会话（最近 50 个）"`
}

type tellIn struct {
	Text        string `json:"text" jsonschema:"编号加一句话（≤120 字，先结论；细节先写进 req_comment）"`
	To          string `json:"to,omitempty" jsonschema:"收件方：pm（默认）/ aide / reviewer / advisor / dev / 会话名 / 会话键（tool:id）；回复时不填"`
	ToSession   string `json:"to_session,omitempty" jsonschema:"点名收件会话键（多实例时指定）"`
	ReplyTo     string `json:"reply_to,omitempty" jsonschema:"回复收到的团队消息编号（M-x，也认旧写法 D-x），自动送回提问方"`
	Requirement string `json:"requirement,omitempty" jsonschema:"相关需求编号（R-x），可选"`
	FYI         bool   `json:"fyi,omitempty" jsonschema:"true 只告知（不唤醒对方 ks wait）；进展通报、收到 / 开工、部署通知优先填 true"`
	Project     string `json:"project,omitempty" jsonschema:"跨项目目标项目名或 ID（仅 PM / Aide 可用，to 可填对方身份 / lite / 会话键）；回复时不填"`
}

type broadcastIn struct {
	Text        string `json:"text" jsonschema:"编号加一句话（≤120 字，细节先写进 req_comment）"`
	Roles       string `json:"roles,omitempty" jsonschema:"逗号分隔身份过滤（如 dev,reviewer；none 表示无身份）；不填发全体"`
	Requirement string `json:"requirement,omitempty" jsonschema:"相关需求编号（R-x），可选"`
	FYI         bool   `json:"fyi,omitempty" jsonschema:"true 只告知（不唤醒，任何会话可发）；false 要动手（仅主调度 / 主助理可发）"`
}

type sentIn struct {
	Ref   string `json:"ref,omitempty" jsonschema:"只看某条消息（M-x，也认旧写法 D-x）；不填列最近 10 条"`
	Limit int    `json:"limit,omitempty" jsonschema:"最多列几条（一次广播算一条），默认 10"`
}

// tellDesc 是 team_tell（旧名 pm_notify）的说明。
const tellDesc = "点对点给团队成员发消息（不进用户收件箱，要用户决策用 decision_raise）：to 支持身份（pm 默认 / aide / reviewer / advisor / dev）、会话名或会话键（多实例用 to_session），回复填 reply_to = M-x；无主助理时发给 aide 自动退回主调度。细节先写 req_comment，消息只放编号+一句话（≤120 字）。非紧急通报优先 fyi = true（不唤醒）；仅主调度 / 主助理可填 project 跨项目发。返回送达状态，后续用 team_sent 查。详见 ks help team。"

func (t *tools) registerTeam(s *mcp.Server) {
	tell := func(ctx context.Context, req *mcp.CallToolRequest, in tellIn) (*mcp.CallToolResult, any, error) {
		key, agent := t.caller(ctx, req)
		if key == "" {
			return nil, nil, fmt.Errorf("无法识别当前会话")
		}
		var out struct {
			Message string `json:"message"`
		}
		body := map[string]any{"session_key": key, "text": in.Text, "requirement": in.Requirement, "to": in.To, "to_session": in.ToSession, "reply_to": in.ReplyTo, "project": in.Project, "agent_id": agent}
		dropEmpty(body)
		if in.FYI {
			body["fyi"] = true
		}
		if err := t.c.Do(ctx, "POST", "/agent/team/tell", body, &out); err != nil {
			return nil, nil, err
		}
		return text(out.Message), nil, nil
	}
	mcp.AddTool(s, &mcp.Tool{Name: "team_tell", Description: tellDesc}, tell)
	mcp.AddTool(s, &mcp.Tool{Name: "pm_notify", Description: "（旧名，等同 team_tell，参数与行为完全相同，新调用请用 team_tell）"}, tell)
	mcp.AddTool(s, &mcp.Tool{Name: "team_broadcast", Description: "项目内广播（不发给自己和离线会话；roles 按身份过滤）：fyi = true 只告知（任何会话可发、不唤醒），false 要动手（仅主调度 / 主助理可发）；细节先写 req_comment。详见 ks help team。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in broadcastIn) (*mcp.CallToolResult, any, error) {
			key, agent := t.caller(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{"session_key": key, "text": in.Text, "roles": in.Roles, "requirement": in.Requirement, "agent_id": agent}
			dropEmpty(body)
			if in.FYI {
				body["fyi"] = true
			}
			var out struct {
				Message string `json:"message"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/team/broadcast", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "team_sent", Description: "查你最近发出的团队消息送达状态（已送达 / 待送达及原因 / 无法送达）；ref 填 M-x 查单条（也认旧写法 D-x）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in sentIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			q := url.Values{"session_key": {key}}
			if in.Ref != "" {
				q.Set("ref", in.Ref)
			}
			if in.Limit > 0 {
				q.Set("limit", fmt.Sprint(in.Limit))
			}
			var out struct {
				Text string `json:"text"`
			}
			if err := t.c.Do(ctx, "GET", "/agent/team/sent?"+q.Encode(), nil, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Text), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_comment", Description: "在需求下写留言（≤600 字，先结论再分条，可附 images / blocks）：细节写这里，团队消息只放编号+一句话；req_get 默认带最新 3 条，订阅者收只告知提醒。\n" + blocksShortGuide + "详见 ks help req。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in commentIn) (*mcp.CallToolResult, any, error) {
			key, agent := t.caller(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{"session_key": key, "text": in.Text, "agent_id": agent}
			dropEmpty(body)
			cache := map[string]string{}
			ids, err := t.uploadCached(ctx, in.Images, cache)
			if err != nil {
				return nil, nil, err
			}
			if len(ids) > 0 {
				body["files"] = ids
			}
			if err := t.addBlocks(ctx, body, in.Blocks, cache); err != nil {
				return nil, nil, err
			}
			var out struct {
				Message       string   `json:"message"`
				Hint          string   `json:"hint"`
				BlockWarnings []string `json:"block_warnings"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Ref)+"/comments", body, &out); err != nil {
				return nil, nil, err
			}
			msg := out.Message + blockWarnings(out.BlockWarnings)
			if out.Hint != "" {
				msg += "\n" + out.Hint
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_watch", Description: "订阅 / 退订需求变动（关联或在做默认已订阅，off = true 退订；mode = action 只收要动手的变动，默认 all 两档都收；自己引起的变动不通知）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in watchIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{"session_key": key}
			switch {
			case in.Off:
				body["off"] = true
			case in.Mode == "action":
				body["mode"] = "action"
			default:
				body["mode"] = "all"
			}
			var out struct {
				Message string `json:"message"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Ref)+"/watch", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_watching", Description: "列出当前会话订阅的需求（命令行 ks req watching，R-249）：显式订阅的、因关联而订阅的（写明「因关联而订阅」）、退订掉的；与 ks req watching 同一段输出。"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ watchingIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Text string `json:"text"`
			}
			if err := t.c.Do(ctx, "GET", "/agent/watching?"+url.Values{"session_key": {key}}.Encode(), nil, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Text), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "handoff_write", Description: "写交接（只写纸鸢里没有的三栏：doing / agreements / caveats，合计 ≤300 字；临时安排先用 arrange_add）。唯一身份新会话接任后你自动交出身份，不再挂 ks wait；主调度有在跑子任务时会被拒。详见 ks help handoff。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in handoffIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			body := map[string]any{"session_key": key, "doing": in.Doing, "agreements": in.Agreements, "caveats": in.Caveats, "waiting": in.Waiting, "rules": in.Rules, "next": in.Next, "notes": in.Notes}
			if err := t.c.Do(ctx, "POST", "/agent/handoff", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "arrange_add", Description: "记录用户口头临时安排（N-x，默认 24 小时到期，超 24 小时必填 reason）；仅放临时安排（长期规矩用 arrange_style 申请改项目工作方式、排期写简报或计划、拍板看决策），正文不重复写谁、何时说的；接任与压缩后自动读到。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in arrangeAddIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			body := map[string]any{"session_key": key, "text": in.Text, "until": in.Until, "reason": in.Reason}
			dropEmpty(body)
			if err := t.c.Do(ctx, "POST", "/agent/arrangements", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "arrange_list", Description: "列出本项目的当前安排（R-245，命令行 ks arrange list）：默认只列生效中的，all = true 连已到期、已撤销的。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in arrangeListIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			q := url.Values{"session_key": {key}}
			if in.All {
				q.Set("all", "true")
			}
			var out struct {
				Arrangements []struct {
					Code      string     `json:"code"`
					Text      string     `json:"text"`
					Reason    string     `json:"reason"`
					BySession string     `json:"by_session"`
					ByTitle   string     `json:"by_title"`
					ExpiresAt *time.Time `json:"expires_at"`
					Status    string     `json:"status"`
				} `json:"arrangements"`
			}
			if err := t.c.Do(ctx, "GET", "/agent/arrangements?"+q.Encode(), nil, &out); err != nil {
				return nil, nil, err
			}
			if len(out.Arrangements) == 0 {
				return text("本项目现在没有生效中的安排。"), nil, nil
			}
			var b strings.Builder
			for _, a := range out.Arrangements {
				who := "用户"
				if a.BySession != "" {
					who = a.ByTitle
					if who == "" {
						who = a.BySession
					}
				}
				until := "撤销前有效"
				if a.ExpiresAt != nil {
					until = "至 " + a.ExpiresAt.Local().Format("01-02 15:04")
				}
				state := map[string]string{"expired": "［已到期］", "revoked": "［已撤销］"}[a.Status]
				extra := ""
				if a.Reason != "" {
					extra = "，延长理由：" + a.Reason
				}
				fmt.Fprintf(&b, "%s %s「%s」——%s记，%s%s\n", a.Code, state, a.Text, who, until, extra)
			}
			return text(b.String()), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "arrange_revoke", Description: "撤销一条当前安排（R-245，命令行 ks arrange revoke N-x）：用户说这条不再适用、或事情已经做完时撤掉。留痕不删。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in arrangeRevokeIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/arrangements/"+url.PathEscape(in.Code)+"/revoke", map[string]any{"session_key": key}, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "arrange_style", Description: "申请修改本项目的「项目工作方式」（长期协作规矩，R-493，命令行 ks arrange style）：写新全文或要增删的条目，加一句理由；生成一条批准类决策挂在本项目，卡片显示改前改后对比，用户批准后纸鸢写入本项目，拒绝不改。会话不能直接改项目工作方式，也不要请用户手贴。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in arrangeStyleIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			body := map[string]any{"session_key": key, "reason": in.Reason, "text": in.Text, "add": in.Add, "remove": in.Remove, "clear": in.Clear}
			if err := t.c.Do(ctx, "POST", "/agent/working-style-request", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "brief_set", Description: "PM 用：写一段给用户看的阶段简报，显示在纸鸢工作台顶部滚动条（署名 PM 和时间）。每次覆盖上一份；只写跨需求的阶段态势、版本里程碑或需关注焦点，不复述单条需求的进行中/已验收/待验收流水（那些已在工作台「需求进展」「最近动态」「待处理」中展示）。无进行中任务且无阶段交付时传空字符串清除；超过 12 小时没更新网页不再显示。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in briefIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Hint string `json:"hint"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/brief", map[string]any{"session_key": key, "text": in.Text, "headline": in.Headline, "look": in.Look}, &out); err != nil {
				return nil, nil, err
			}
			if in.Text == "" && in.Headline == "" && len(in.Look) == 0 {
				return text("已清除简报。"), nil, nil
			}
			return text("简报已更新，用户在工作台顶部能看到。" + out.Hint), nil, nil
		})
	away := func(ctx context.Context, req *mcp.CallToolRequest, in morningIn) (*mcp.CallToolResult, any, error) {
		key := t.sessionKey(ctx, req)
		if key == "" {
			return nil, nil, fmt.Errorf("无法识别当前会话")
		}
		body := map[string]any{"session_key": key}
		if in.Text != nil {
			body["text"] = *in.Text
		}
		if in.Headline != nil {
			body["headline"] = *in.Headline
		}
		if in.Look != nil {
			body["look"] = in.Look
		}
		if len(in.Advice) > 0 {
			body["advice"] = in.Advice
		}
		var out struct {
			Message string `json:"message"`
		}
		if err := t.c.Do(ctx, "POST", "/agent/morning", body, &out); err != nil {
			return nil, nil, err
		}
		return text(out.Message), nil, nil
	}
	mcp.AddTool(s, &mcp.Tool{Name: "away_set", Description: "主助理（Aide）写离开期间小结（headline ≤40 字、look ≤3、text ≤200 字）与待验收需求的逐条验收建议（advice：pass/return/clear + 理由）；代答 / 放行 / 交付由纸鸢自动汇总。详见 ks help away。"}, away)
	mcp.AddTool(s, &mcp.Tool{Name: "away_escalate", Description: "主助理（Aide）在用户离开期间把拿不准、需尽快看的待答决策推给用户（必写 reason）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in escalateIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/away/escalate", map[string]any{"session_key": key, "decision": in.Decision, "reason": in.Reason}, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	// morning_set 是 away_set 的旧名，保留给已在用的会话。
	mcp.AddTool(s, &mcp.Tool{Name: "morning_set", Description: "（旧名，等同 away_set，参数与行为完全相同，新调用请用 away_set）"}, away)
	recommend := func(ctx context.Context, req *mcp.CallToolRequest, path string, body map[string]any) (*mcp.CallToolResult, any, error) {
		key := t.sessionKey(ctx, req)
		if key == "" {
			return nil, nil, fmt.Errorf("无法识别当前会话")
		}
		body["session_key"] = key
		dropEmpty(body)
		var out struct {
			Message string `json:"message"`
		}
		if err := t.c.Do(ctx, "POST", path, body, &out); err != nil {
			return nil, nil, err
		}
		return text(out.Message), nil, nil
	}
	mcp.AddTool(s, &mcp.Tool{Name: "dev_recommend", Description: "PM 推荐开独立开发或评审会话（默认用一次性后台子任务，仅需并行大活或多轮沟通时推荐；进用户限时审批，默认 30m 超时视为拒绝，批准后支持自动开启的工具由目标设备后台直接拉起）。详见 ks help team。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in recommendIn) (*mcp.CallToolResult, any, error) {
			return recommend(ctx, req, "/agent/team/recommend", map[string]any{
				"count": in.Count, "reason": in.Reason, "work": in.Work, "duration": in.Duration, "minutes": in.Minutes,
				"role": in.Role, "tool": in.Tool, "model": in.Model, "device": in.Device,
			})
		})
	mcp.AddTool(s, &mcp.Tool{Name: "session_devices", Description: "列出各设备上 agy、codex、claude 现在能不能开启、用什么方式（Rex 终端 / 后台 exec / 后台 ACP），以及不能开的原因。用 session_start 开会话前先看这里，再用 device 明确指定目标设备。"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Devices []struct {
					Device string `json:"device"`
					Online bool   `json:"online"`
					Mine   bool   `json:"pm_device"`
					Tools  []struct {
						Tool   string `json:"tool"`
						Ready  bool   `json:"ready"`
						Launch string `json:"launch"`
						Reason string `json:"reason"`
					} `json:"tools"`
				} `json:"devices"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/sessions/devices", map[string]any{"session_key": key}, &out); err != nil {
				return nil, nil, err
			}
			return text(formatSessionDevices(out.Devices)), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "session_start", Description: "主调度 / 主助理直接跨设备开启新会话（需项目开启「允许主调度与主助理直接开启会话」；不指定设备时只选主调度所在设备，开不了会列出可选设备、不会自动换机；超出单机并发上限自动转 30 分钟限时审批）。在 Rex 终端里开出的会话和手开的终端会话一样，用 team_tell 派活、靠 ks wait 收消息。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in sessionStartIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{
				"session_key":  key,
				"role":         in.Role,
				"tool":         in.Tool,
				"device":       in.Device,
				"cwd":          in.Cwd,
				"model":        in.Model,
				"mode":         in.Mode,
				"task":         in.Task,
				"handoff_code": in.HandoffCode,
			}
			if in.Worktree {
				body["worktree"] = true
			}
			if in.Wait {
				body["wait"] = true
			}
			if in.TimeoutSec > 0 {
				body["timeout_sec"] = in.TimeoutSec
			}
			dropEmpty(body)
			var out struct {
				Status       string `json:"status"`
				SessionKey   string `json:"session_key"`
				DeviceName   string `json:"device_name"`
				ActualCwd    string `json:"actual_cwd"`
				Online       bool   `json:"online"`
				DecisionCode string `json:"decision_code"`
				Message      string `json:"message"`
				Stage        string `json:"stage"`
			}
			timeout := 110 * time.Second
			if in.Wait && in.TimeoutSec > 0 {
				timeout = time.Duration(in.TimeoutSec+110) * time.Second
			}
			cctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			if err := t.c.Do(cctx, "POST", "/agent/sessions/start", body, &out); err != nil {
				return nil, nil, err
			}
			if out.Status == "pending_approval" {
				return text(out.Message), nil, nil
			}
			var b strings.Builder
			b.WriteString(out.Message)
			if out.SessionKey != "" {
				fmt.Fprintf(&b, "\nsession_key: %s", out.SessionKey)
			}
			if out.ActualCwd != "" {
				fmt.Fprintf(&b, "\ncwd: %s", out.ActualCwd)
			}
			if in.Wait {
				if out.Online {
					b.WriteString("\nonline: true")
				} else {
					b.WriteString("\nonline: false（等待上线超时，会话可能仍在初始化）")
				}
			}
			return text(b.String()), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "session_stop", Description: "结束会话（R-656 / R-687，命令行 ks session stop）：主调度 / 主助理可结束本项目任意会话；任意身份（含开发）均可传 self = true 或 target = \"self\" 自退场（无进行中需求或已写交接时，本轮结束由后台服务关闭，不再要求挂 ks wait）。纸鸢开的会话待命或空闲时直接结束，不唤醒、不花额度；运行中默认先送停下提醒，停在稳妥的点后结束，force = true 立即中止；终端里开的会话只送停下提醒（同工作台「停下」）。结束后纸鸢无法重新开启的会话（如 Claude Code）要 confirm = true。做完活在待命的会话用它结束，不要发消息唤醒它让它自己结束。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in sessionStopIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{"session_key": key, "target": in.Target, "reason": in.Reason}
			if in.Self {
				body["self"] = true
			}
			if in.Force {
				body["force"] = true
			}
			if in.Confirm {
				body["confirm"] = true
			}
			dropEmpty(body)
			var out struct {
				Message string `json:"message"`
				Notice  string `json:"notice"`
			}
			cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			if err := t.c.Do(cctx, "POST", "/agent/sessions/stop", body, &out); err != nil {
				return nil, nil, err
			}
			msg := out.Message
			if out.Notice != "" {
				msg += "\n\n" + out.Notice
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "session_compact", Description: "按申请压缩当前会话上下文（R-904，命令行 ks session compact）：只能为自身申请；仅设备所有者明确开启、项目允许且已验证的托管 agy 1.6.0 ACP 会话受理并在本轮完全空闲后自动执行独立裸 /compact，其他情况返回手动压缩建议。受理后请直接结束本轮，不要再挂 ks wait。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in sessionCompactIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{"session_key": key}
			if strings.TrimSpace(in.Focus) != "" {
				body["focus"] = in.Focus
			}
			if len(in.KeepFiles) > 0 {
				body["keep_files"] = in.KeepFiles
			}
			if strings.TrimSpace(in.NextStep) != "" {
				body["next_step"] = in.NextStep
			}
			var out struct {
				Accepted            bool   `json:"accepted"`
				Deduplicated        bool   `json:"deduplicated"`
				SupportsAutoCompact bool   `json:"supports_auto_compact"`
				RequestID           string `json:"request_id"`
				Status              string `json:"status"`
				ManualSuggestion    string `json:"manual_suggestion"`
				Reason              string `json:"reason"`
				Message             string `json:"message"`
			}
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := t.c.Do(cctx, "POST", "/agent/sessions/compact", body, &out); err != nil {
				return nil, nil, err
			}
			var b strings.Builder
			b.WriteString(out.Message)
			if out.RequestID != "" {
				fmt.Fprintf(&b, "\nrequest_id: %s\nstatus: %s", out.RequestID, out.Status)
			} else if out.Status != "" {
				fmt.Fprintf(&b, "\nstatus: %s", out.Status)
			}
			if out.ManualSuggestion != "" {
				fmt.Fprintf(&b, "\nmanual_suggestion: %s", out.ManualSuggestion)
			}
			return text(b.String()), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "session_mute", Description: "主调度 / 主助理暂停对某个会话的无进展提醒（R-679，命令行 ks session mute）：写一句理由，会话状态一变自动恢复；off = true 取消暂停。能暂停本项目的会话，以及在处理本项目进行中需求的别的项目的会话。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in sessionMuteIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			body := map[string]any{"session_key": key, "target": in.Target, "reason": in.Reason}
			if in.Off {
				body["off"] = true
			}
			dropEmpty(body)
			var out struct {
				Message string `json:"message"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/sessions/mute", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "need_devs", Description: "（旧名，请改用 dev_recommend）PM 用：推荐用户开 Dev 会话，等同 dev_recommend：以限时请求出现在用户的审批里，批准后才推送接入语，超时视为拒绝。count = 0 撤回在等批准的推荐。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in needIn) (*mcp.CallToolResult, any, error) {
			return recommend(ctx, req, "/agent/team/need", map[string]any{"count": in.Count, "reason": in.Reason})
		})
	mcp.AddTool(s, &mcp.Tool{Name: "team", Description: "PM 用：查看本项目的工人池——PM 与各 Dev 会话的在线状态（待命 / 运行中 / 空闲）、上下文占用、手上的需求。Dev 按适合接收需求的顺序排列。"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				ProjectName string   `json:"project_name"`
				PM          *worker  `json:"pm"`
				Devs        []worker `json:"devs"`
			}
			if err := t.c.Do(ctx, "GET", "/agent/team?"+url.Values{"session_key": {key}}.Encode(), nil, &out); err != nil {
				return nil, nil, err
			}
			var b strings.Builder
			fmt.Fprintf(&b, "项目「%s」\nPM：", out.ProjectName)
			if out.PM == nil {
				b.WriteString("没有\n")
			} else {
				b.WriteString(strings.TrimPrefix(out.PM.line(), "- ") + "\n")
			}
			if len(out.Devs) == 0 {
				b.WriteString("Dev：没有。默认由后台一次性子任务做；确实适合并行、需要多轮沟通时用 dev_recommend 推荐开 Dev 会话（用户限时批准）。")
			} else {
				fmt.Fprintf(&b, "开发（%d 个，适合接收需求的在前）：\n", len(out.Devs))
				for _, w := range out.Devs {
					b.WriteString(w.line() + "\n")
				}
			}
			return text(b.String()), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "team_sessions", Description: "列出本项目在线会话（「名字」（身份 · 说明）、工具、状态、手上需求及能否立即送达；名字可直接作 team_tell 的 to）。支持按 role / all_projects / all 过滤。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in sessionsIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" && !in.AllProjects {
				return nil, nil, fmt.Errorf("无法识别当前会话；要看所有项目的会话填 all_projects = true")
			}
			q := url.Values{}
			if key != "" {
				q.Set("session_key", key)
			}
			if in.Role != "" {
				q.Set("role", in.Role)
			}
			if in.AllProjects {
				q.Set("all_projects", "true")
			}
			if in.All {
				q.Set("all", "true")
			}
			var out struct {
				Text string `json:"text"`
			}
			if err := t.c.Do(ctx, "GET", "/agent/team/sessions?"+q.Encode(), nil, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Text), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_assign", Description: "PM 用：把需求指派给本项目的某个 Dev 会话（to 填 team 里的 key，或 auto 由 Kitestring 挑人）。Dev 在待命时立刻开始，在运行则这一轮结束后收到；看板上显示由它负责。指派的是草稿时等于顺带放行：必须写 reason，项目没打开「允许主调度 / 主助理放行草稿」时会被拒绝。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in assignIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			body := map[string]any{"session_key": key, "to": in.To, "comment": in.Comment, "reason": in.Reason}
			dropEmpty(body)
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Requirement)+"/assign", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
}

type sessionCompactIn struct {
	Focus     string   `json:"focus,omitempty" jsonschema:"阶段结论、关键约束、已排除方向（≤300 字）"`
	KeepFiles []string `json:"keep_files,omitempty" jsonschema:"工作区相对路径列表（≤10 条，仅记录引用）"`
	NextStep  string   `json:"next_step,omitempty" jsonschema:"后续意图简述（≤300 字，不授予执行权限）"`
}

type escalateIn struct {
	Decision string `json:"decision" jsonschema:"待答复的决策编号，如 D-183"`
	Reason   string `json:"reason" jsonschema:"一句话：为什么要用户尽快看（必填）"`
}

// formatSessionDevices 把设备开启条件写成给 Agent 看的几行文字。
func formatSessionDevices[T any](list []T) string {
	b, _ := json.MarshalIndent(list, "", "  ")
	var raw []struct {
		Device string `json:"device"`
		Online bool   `json:"online"`
		Mine   bool   `json:"pm_device"`
		Tools  []struct {
			Tool   string `json:"tool"`
			Ready  bool   `json:"ready"`
			Launch string `json:"launch"`
			Reason string `json:"reason"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(b, &raw)
	if len(raw) == 0 {
		return "没有接入的设备。"
	}
	launchName := map[string]string{"rex": "Rex 终端", "exec": "后台 exec", "acp": "后台 ACP"}
	var sb strings.Builder
	for _, d := range raw {
		state := "在线"
		if !d.Online {
			state = "离线"
		}
		mark := ""
		if d.Mine {
			mark = "（主调度所在设备，不指定设备时默认开在这里）"
		}
		fmt.Fprintf(&sb, "设备「%s」%s%s\n", d.Device, state, mark)
		for _, t := range d.Tools {
			if t.Ready {
				fmt.Fprintf(&sb, "  - %s：能开，%s\n", t.Tool, launchName[t.Launch])
			} else {
				fmt.Fprintf(&sb, "  - %s：不能开，%s\n", t.Tool, t.Reason)
			}
		}
	}
	sb.WriteString("开启时用 session_start 的 device 明确指定设备。")
	return sb.String()
}
