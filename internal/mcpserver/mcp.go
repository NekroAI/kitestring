// Package mcpserver 实现 ks mcp：agent 用来读写需求、提出决策的 stdio MCP server。
// 所有调用经本机 daemon 转发到 Hub；会话按 D17 精确识别。
package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/version"
	"github.com/NekroAI/kitestring/internal/writing"
)

// instructions 是 MCP 说明；{{ROLES}} 换成各身份的职责与别称（R-190，来自 roles.Team）。
var instructions = strings.Replace(instructionsTmpl, "{{ROLES}}", roles.Team(), 1)

// dshInstructionsNote 放在 DSH 会话的说明最前面：DSH 的待命由 Host 插件负责，
// 与 Claude / Codex 自己挂 ks wait 的方式不同，先说清楚再让模型读通用说明。
const dshInstructionsNote = `你在 DeepSeek Harness（DSH）中运行，纸鸢 Host 插件负责待命：这一轮结束后插件会自动保持在线，用户在纸鸢上答复、验收或派工时，会在同一个会话里唤醒你。不要运行 ks wait，也不要为了等用户而让回合保持不结束；身份提示词里关于 ks wait 的说明对 DSH 不适用。

`

// agyInstructionsNote 放在 Antigravity（agy）会话的说明最前面：提醒沙箱参数与后台 wait 方式。
const agyInstructionsNote = `你在 Antigravity（agy）中运行：
- 终端命令默认在沙箱中执行，调用 ks role / ks wait / ks secret run / ks team 等需连本机 daemon 的 CLI 命令时，请带 BypassSandbox=true。
- 结束前需要挂起等待时，用 run_command 设 WaitMsBeforeAsync=500 且 BypassSandbox=true 运行 ks wait，然后结束本轮。

`

// instructionsFor 按调用方返回 MCP 说明。client 为空表示 Claude / Codex 等自挂等待的客户端。
func instructionsFor(client string) string {
	switch client {
	case "dsh":
		return dshInstructionsNote + instructions
	case "agy":
		return agyInstructionsNote + instructions
	}
	return instructions
}

const instructionsTmpl = `Kitestring（纸鸢）是用户的多 agent 驾驶舱：用户在上面统一查看需求、回答决策、管理凭据。会话默认不担任身份，不用背纸鸢的流程。
- 会话身份：用户让你担任某个身份时（如“接管 PM”“当参谋”“做主助理”“当顾问”“做开发”“当评审”），运行 shell 命令 ks role aide|advisor|reviewer|pm|dev（也认中文名和别称，如 ks role 参谋），按它输出的身份提示词工作；需求、验收证据、团队消息、ks wait 等流程规矩都在身份提示词里。各身份的职责与别称：
{{ROLES}}
- 轻接入：用户说「轻接入纸鸢」「轻接入」时运行 ks role lite，只用决策、凭据、求助主助理、给本项目的会话发消息等服务，不担任身份。
- 会话名（R-416）：ks role <身份> 时可加 --name <名字> --note <一句说明>（40 字以内）自报，别的会话按名字认你、team_tell 的 to 可填名字；不写用默认名「目录名-工具」，任务换了用 ks session name 改。
- 不担任身份时也能直接用服务：要用户定的事用 decision_raise（或 ks decision raise），要第三方凭据用 secret_request（或 ks secret request）。各服务的用法用到时再看：ks help <服务>（ks help 列出全部）。`

// NewServer 构造并注册全部工具的 MCP server（供 Run 与端到端测试复用）。
func NewServer(c *client.Client, clientName string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "kitestring", Version: version.Version}, &mcp.ServerOptions{Instructions: instructionsFor(clientName)})
	t := &tools{c: c, client: clientName}
	t.register(s)
	t.registerTeam(s)
	t.registerReview(s)
	t.registerCommits(s)
	t.registerAssets(s)
	t.registerHooks(s)
	t.registerDiscuss(s)
	return s
}

// Run 以 stdio 运行 MCP server。clientName 是调用方（支持 dsh / agy），影响呈现给模型的说明与会话关联。
func Run(ctx context.Context, clientName string) error {
	return NewServer(client.New(20*time.Second), clientName).Run(ctx, &mcp.StdioTransport{})
}

type tools struct {
	c      *client.Client
	client string
}

// sessionKey 识别调用来自哪个会话（D17）：
//   - DSH：_meta["kitestring/session"]；
//   - Codex：请求 _meta.sessionId；
//   - Claude：用 _meta 里的 toolUseId 向 daemon 查询（与 PreToolUse hook 对齐）；
//     进程环境里的 CLAUDE_CODE_SESSION_ID 只作兜底——同一进程内恢复或清空会话后它会过期；
//   - Antigravity：优先用 _meta，其次按 mcp_tool + 参数规范化哈希向 daemon 认领最近一次 PreToolUse，最后用 ANTIGRAVITY_CONVERSATION_ID 兜底。
func (t *tools) sessionKey(ctx context.Context, req *mcp.CallToolRequest) string {
	key, _ := t.resolveCaller(ctx, req)
	return key
}

// caller 和 sessionKey 一样识别会话，顺带返回发起调用的子任务 agent_id（主线程为空，R-191）。
func (t *tools) caller(ctx context.Context, req *mcp.CallToolRequest) (key, agent string) {
	return t.resolveCaller(ctx, req)
}

func (t *tools) resolveCaller(ctx context.Context, req *mcp.CallToolRequest) (key, agent string) {
	if key := metaSessionKey(req); key != "" {
		return key, metaAgentID(req)
	}
	if req != nil && req.Params != nil && req.Params.Meta != nil {
		for _, metaKey := range []string{"claudecode/toolUseId", "toolCallId", "callId", "toolUseId"} {
			if id, ok := req.Params.Meta[metaKey].(string); ok && id != "" {
				var out struct {
					SessionKey string `json:"session_key"`
					AgentID    string `json:"agent_id"`
				}
				if t.c != nil && t.c.Do(ctx, "GET", "/session?tool_use_id="+url.QueryEscape(id), nil, &out) == nil && out.SessionKey != "" {
					return out.SessionKey, out.AgentID
				}
			}
		}
		for _, cidKey := range []string{"conversationId", "conversation_id"} {
			if cid, ok := req.Params.Meta[cidKey].(string); ok && cid != "" {
				return protocol.SessionKey(protocol.ToolAgy, cid), metaAgentID(req)
			}
		}
	}
	if key := sessionKeyFromMeta(req); key != "" {
		return key, metaAgentID(req)
	}
	if t.isAgyRequest(req) && t.c != nil && req != nil && req.Params != nil {
		argsHash := protocol.CanonicalArgsHash(req.Params.Arguments)
		q := url.Values{"mcp_tool": {req.Params.Name}, "args_hash": {argsHash}}
		var out struct {
			SessionKey string `json:"session_key"`
			AgentID    string `json:"agent_id"`
		}
		if t.c.Do(ctx, "GET", "/session?"+q.Encode(), nil, &out) == nil && out.SessionKey != "" {
			return out.SessionKey, out.AgentID
		}
	}
	switch t.clientTool(req) {
	case protocol.ToolAgy:
		if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" {
			return protocol.SessionKey(protocol.ToolAgy, cid), ""
		}
		return "", ""
	case protocol.ToolClaude:
		if sid := strings.TrimSpace(os.Getenv("CLAUDE_CODE_SESSION_ID")); sid != "" {
			return protocol.SessionKey(protocol.ToolClaude, sid), ""
		}
		return "", ""
	case protocol.ToolCodex:
		if tid := strings.TrimSpace(os.Getenv("CODEX_THREAD_ID")); tid != "" {
			return protocol.SessionKey(protocol.ToolCodex, tid), ""
		}
		return "", ""
	case protocol.ToolDSH:
		return "", ""
	}
	if sid := strings.TrimSpace(os.Getenv("CLAUDE_CODE_SESSION_ID")); sid != "" {
		return protocol.SessionKey(protocol.ToolClaude, sid), ""
	}
	if cid := strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID")); cid != "" {
		return protocol.SessionKey(protocol.ToolAgy, cid), ""
	}
	return "", ""
}

func (t *tools) clientTool(req *mcp.CallToolRequest) string {
	switch strings.ToLower(strings.TrimSpace(t.client)) {
	case protocol.ToolAgy, "antigravity":
		return protocol.ToolAgy
	case protocol.ToolDSH:
		return protocol.ToolDSH
	case protocol.ToolCodex:
		return protocol.ToolCodex
	case protocol.ToolClaude:
		return protocol.ToolClaude
	}
	if req != nil && req.Session != nil {
		if p := req.Session.InitializeParams(); p != nil && p.ClientInfo != nil {
			name := strings.ToLower(p.ClientInfo.Name)
			switch {
			case strings.Contains(name, "antigravity"), strings.Contains(name, "agy"):
				return protocol.ToolAgy
			case strings.Contains(name, "dsh"):
				return protocol.ToolDSH
			case strings.Contains(name, "codex"):
				return protocol.ToolCodex
			case strings.Contains(name, "claude"):
				return protocol.ToolClaude
			}
		}
	}
	return ""
}

func (t *tools) isAgyRequest(req *mcp.CallToolRequest) bool {
	return t.clientTool(req) == protocol.ToolAgy
}

// metaSessionKey 读调用方插件直接注入的完整会话键（如 dsh:session-xxx）。
// DSH 的 MCP 桥由 Host 插件持有，没有 hook 进程可对齐，按每次调用带身份最准确（D17 的扩展）。
func metaSessionKey(req *mcp.CallToolRequest) string {
	if req.Params == nil || req.Params.Meta == nil {
		return ""
	}
	key, _ := req.Params.Meta["kitestring/session"].(string)
	return strings.TrimSpace(key)
}

// metaAgentID 读调用方插件带上的子任务标识（主线程为空）。
func metaAgentID(req *mcp.CallToolRequest) string {
	if req.Params == nil || req.Params.Meta == nil {
		return ""
	}
	id, _ := req.Params.Meta["kitestring/agent"].(string)
	return strings.TrimSpace(id)
}

func sessionKeyFromMeta(req *mcp.CallToolRequest) string {
	if req == nil {
		return ""
	}
	if key := metaSessionKey(req); key != "" {
		return key
	}
	tool := ""
	if req.Session != nil {
		if p := req.Session.InitializeParams(); p != nil && p.ClientInfo != nil {
			name := strings.ToLower(p.ClientInfo.Name)
			switch {
			case strings.Contains(name, "codex"):
				tool = protocol.ToolCodex
			case strings.Contains(name, "claude"):
				tool = protocol.ToolClaude
			case strings.Contains(name, "antigravity"), strings.Contains(name, "agy"):
				tool = protocol.ToolAgy
			}
		}
	}
	if req.Params != nil && req.Params.Meta != nil {
		if sid, ok := req.Params.Meta["sessionId"].(string); ok && sid != "" {
			if tool == "" {
				tool = protocol.ToolCodex
			}
			return protocol.SessionKey(tool, sid)
		}
	}
	return ""
}

// blocksShortGuide 是 MCP 工具说明里共用的表达块一句话索引，完整字段与示例下沉至 ks help blocks（R-440）。
const blocksShortGuide = "表达块（blocks）：[{type, id?, title?, ...}]，支持 checklist / compare / figure / flow / metrics / scope / options / table，图片填本机路径自动上传；完整字段与 boxes 坐标见 ks help blocks。"

type reqListIn struct {
	All    bool     `json:"all,omitempty" jsonschema:"true 列出所有项目需求；默认当前项目"`
	Active bool     `json:"active,omitempty" jsonschema:"true 仅列在办需求（ready/in_progress/blocked/review）；不可与 status 同时传"`
	Status []string `json:"status,omitempty" jsonschema:"按状态过滤：draft ready in_progress blocked review done shelved；不可与 active 同时传"`
}

type refIn struct {
	Ref string `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
}

type reqGetIn struct {
	Ref  string `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	View string `json:"view,omitempty" jsonschema:"只读精简视图：status（一行状态）/ work（开始处理要点，不下载附件不返图）；与 full 互斥"`
	Full bool   `json:"full,omitempty" jsonschema:"true 返回完整 JSON（含全部留言与元数据）并附证据截图；与 view 互斥"`
}

type reqCreateIn struct {
	Title        string   `json:"title" jsonschema:"需求标题，一句话（勿带 R-x 编号前缀）"`
	Detail       string   `json:"detail,omitempty" jsonschema:"背景与细节"`
	Acceptance   string   `json:"acceptance,omitempty" jsonschema:"验收标准"`
	Status       string   `json:"status,omitempty" jsonschema:"初始状态，默认 draft；当场在做填 in_progress"`
	Priority     string   `json:"priority,omitempty" jsonschema:"P0 到 P3，默认 P2"`
	Source       string   `json:"source,omitempty" jsonschema:"来源，如用户对话、issue 链接"`
	DocLink      string   `json:"doc_link,omitempty" jsonschema:"仓库内方案文档路径或链接"`
	Kind         string   `json:"kind,omitempty" jsonschema:"design = 设计类，不填为普通需求"`
	FromDecision string   `json:"from_decision,omitempty" jsonschema:"触发此需求的决策编号（D-x）"`
	Images       []string `json:"images,omitempty" jsonschema:"本机图片路径（PNG/JPEG/GIF/WebP）"`
	Project      string   `json:"project,omitempty" jsonschema:"目标项目名、git remote 或项目 ID；不填记进当前项目（跨项目不关联当前会话）"`
	Why          string   `json:"why,omitempty" jsonschema:"为什么记这条，一句话（记成草稿时和标题一起进用户的待处理，用户据此放行或搁置）"`
}

type reqStatusIn struct {
	Ref    string `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	Status string `json:"status" jsonschema:"新状态：draft in_progress blocked review shelved；ready（放行）仅主调度 / 主助理在项目开放行时可设且必写 reason；done 仅用户验收可设"`
	Reason string `json:"reason,omitempty" jsonschema:"设为 ready（放行）或 shelved（搁置）必填一句话理由；改回 draft 可写"`
	// ReasonKind 是搁置原因的类别（R-157）
	ReasonKind string `json:"reason_kind,omitempty" jsonschema:"搁置类别：duplicate / changed / dropped / other（默认）"`
	// WaitingOn：受阻时在等什么（R-243）
	WaitingOn string `json:"waiting_on,omitempty" jsonschema:"blocked 时在等的需求或决策编号（R-x / D-x）；不写则本需求进用户待处理"`
}

type reqRequestStatusIn struct {
	Ref    string `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	To     string `json:"to" jsonschema:"目标状态：ready（草稿 / 已搁置 → 待开始）或 draft（已搁置 → 草稿）"`
	Reason string `json:"reason" jsonschema:"一句理由，用户在审批里看到"`
}

type secretFieldArg struct {
	Env   string `json:"env" jsonschema:"环境变量名，如 CLOUDFLARE_API_TOKEN"`
	Label string `json:"label,omitempty" jsonschema:"显示名，如 API Token"`
	How   string `json:"how" jsonschema:"按服务写清获取步骤（页面、按钮、权限），指导用户快速取到"`
	Plain bool   `json:"plain,omitempty" jsonschema:"非密钥值（用户名、Account ID 等）填 true，默认敏感"`
}

type secretRequestIn struct {
	Name        string           `json:"name" jsonschema:"凭据名；取用写批准后的编号 S-x。改范围或换值请用 secret_amend"`
	Purpose     string           `json:"purpose" jsonschema:"用途，用户在申请里看到"`
	Fields      []secretFieldArg `json:"fields" jsonschema:"所需各值（可多个，一次授权）"`
	Requirement string           `json:"requirement,omitempty" jsonschema:"关联需求 R-x"`
	Days        *int             `json:"days,omitempty" jsonschema:"建议有效期（天），默认 7；0 = 长期"`
	Allowed     []string         `json:"allowed,omitempty" jsonschema:"建议允许的命令，如 \"wrangler pages deploy *\" 或 \"sh -c 'printf %s \\\"$X\\\" | cmd'\"（含空格参数用引号括起，引号外 * 作通配符）；不写 = 不限，范围越小越易批"`
}

type secretAmendIn struct {
	Name          string             `json:"name" jsonschema:"要改的凭据：编号 S-x（推荐）或名称"`
	Rename        string             `json:"rename,omitempty" jsonschema:"新名称（编号 S-x 不变）"`
	Reason        string             `json:"reason" jsonschema:"修改或换值理由，用户在申请里看到"`
	Requirement   string             `json:"requirement,omitempty" jsonschema:"关联需求 R-x"`
	AddAllowed    []string           `json:"add_allowed,omitempty" jsonschema:"新增允许命令"`
	RemoveAllowed []string           `json:"remove_allowed,omitempty" jsonschema:"移除允许命令"`
	Allowed       []string           `json:"allowed,omitempty" jsonschema:"整份替换允许命令；不写则用 add_allowed / remove_allowed"`
	AnyCommand    bool               `json:"any_command,omitempty" jsonschema:"true 改为不限命令"`
	Days          *int               `json:"days,omitempty" jsonschema:"改后有效期（天），0 = 长期；不写则生效中不变"`
	Projects      []string           `json:"projects,omitempty" jsonschema:"改后授权项目完整列表（项目名或 ID）；不写不变"`
	Disk          *bool              `json:"disk,omitempty" jsonschema:"改后是否允许写盘；不写不变"`
	Replace       []secretReplaceArg `json:"replace,omitempty" jsonschema:"换值（换 Token 等）：已有环境变量名与新值获取步骤，由用户在网页填新值"`
}

type secretReplaceArg struct {
	Env string `json:"env" jsonschema:"凭据里已有的环境变量名"`
	How string `json:"how,omitempty" jsonschema:"新值获取步骤；不写沿用原步骤"`
}

type reqEditIn struct {
	Ref          string  `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	Title        *string `json:"title,omitempty" jsonschema:"新标题（勿带编号前缀）；不传不改"`
	Detail       *string `json:"detail,omitempty" jsonschema:"新描述（整段替换）；不传不改"`
	Acceptance   *string `json:"acceptance,omitempty" jsonschema:"新验收标准（整段替换）；进行中 / 受阻 / 待验收时须同时填 approval"`
	Priority     *string `json:"priority,omitempty" jsonschema:"新优先级 P0 到 P3；不传不改"`
	Kind         *string `json:"kind,omitempty" jsonschema:"新类型：design / feature；不传不改"`
	Reason       string  `json:"reason,omitempty" jsonschema:"修改理由，一句话显示在时间线上"`
	Approval     string  `json:"approval,omitempty" jsonschema:"进行中 / 受阻 / 待验收改验收标准的依据之一：用户本人答过、挂在该需求上的决策编号（D-x，不限批准类，含多点决策与附言）；与 user_said 二选一"`
	UserSaid     string  `json:"user_said,omitempty" jsonschema:"进行中 / 受阻 / 待验收改验收标准的依据之一：用户在对话里说这次改动的原话（只摘原话，最长 1000 字）；本会话 30 分钟内须有用户亲手输入；与 approval 二选一"`
	FromDecision string  `json:"from_decision,omitempty" jsonschema:"依据哪条决策修改（D-x）；带 approval 时默认就是它"`
}

type evidenceIn struct {
	Ref        string           `json:"ref" jsonschema:"需求编号（如 R-12）或 ID"`
	Kind       string           `json:"kind" jsonschema:"证据类型：test / commit / screenshot / doc / manual 等"`
	Verdict    string           `json:"verdict,omitempty" jsonschema:"一句结论（≤40 字），写用户能看到的变化"`
	Blocks     []map[string]any `json:"blocks,omitempty" jsonschema:"表达块（验收证据至少含 checklist），字段见 ks help blocks"`
	Todo       []string         `json:"todo,omitempty" jsonschema:"要用户做的（仅机器验证不了的事），每条一句；没有不写"`
	Details    string           `json:"details,omitempty" jsonschema:"实现细节（改了哪些文件、测试命令），默认折叠"`
	Aside      []string         `json:"aside,omitempty" jsonschema:"无关顺带改动，每条一句，默认折叠"`
	Summary    string           `json:"summary,omitempty" jsonschema:"纯文字证据正文（≤600 字，先结论再逐条判定，细节放最后）；给了 verdict 与 blocks 可不写"`
	Link       string           `json:"link,omitempty" jsonschema:"链接或文件路径"`
	Images     []any            `json:"images,omitempty" jsonschema:"截图（重点图放前，已放 figure/compare 的不重列）：{path, title(建议≤20字、上限120字), boxes?:[{x,y,w,h,label(≤80字),criterion?}]}（0～1 比例坐标）或路径字符串"`
	Prototypes []any            `json:"prototypes,omitempty" jsonschema:"可交互原型：{path(目录/.html/.zip), title, cover?, entry?, version_of?}（≤20MB/500 文件，交前 ks proto check）或路径字符串"`
	Videos     []string         `json:"videos,omitempty" jsonschema:"本机录屏路径（MP4/WebM/MOV），仅用户明确要求时附"`
}

type evidenceVoidIn struct {
	Evidence string `json:"evidence" jsonschema:"要作废的证据 id（见 evidence_attach 返回或 req_get）"`
	Reason   string `json:"reason" jsonschema:"作废理由，一句话（必填）"`
}

type decisionWithdrawIn struct {
	Decision   string `json:"decision" jsonschema:"要撤回的决策编号（如 D-135）"`
	Reason     string `json:"reason" jsonschema:"撤回理由，一句话（必填；用户在时间线上看到）"`
	ReplacedBy string `json:"replaced_by,omitempty" jsonschema:"取代它的新决策编号（D-y，须仍待答且无回环）"`
}

type decisionIn struct {
	Question          string           `json:"question" jsonschema:"一句话说清主题（≤60 字，脱离对话可读懂，不以 requirement 的需求编号开头）；同话题多个拍板点用 points 打包"`
	Context           string           `json:"context,omitempty" jsonschema:"说明（≤400 字，按「结论 / 依据 / 细节」写，待拍板点放 points）"`
	Options           []string         `json:"options,omitempty" jsonschema:"候选选项"`
	OptionImages      []string         `json:"option_images,omitempty" jsonschema:"与 options 一一对应的效果图路径（无则空串）；单项多图用 option_image_sets"`
	OptionImageSets   [][]string       `json:"option_image_sets,omitempty" jsonschema:"与 options 一一对应的多张效果图路径数组（无则空数组）"`
	OptionPrototypes  []any            `json:"option_prototypes,omitempty" jsonschema:"与 options 一一对应的可交互原型（写法同 prototypes，无则空串）"`
	Prototypes        []any            `json:"prototypes,omitempty" jsonschema:"问题附带的可交互原型（写法同 evidence_attach.prototypes）"`
	Approval          bool             `json:"approval,omitempty" jsonschema:"单方案求批准设 true（固定「批准 / 拒绝」两项）"`
	Images            []string         `json:"images,omitempty" jsonschema:"问题附带的本机图片路径"`
	Recommendation    string           `json:"recommendation,omitempty" jsonschema:"你的推荐及理由"`
	RecommendedOption int              `json:"recommended_option,omitempty" jsonschema:"推荐第几个选项（从 1 开始，对应 options）"`
	Requirement       string           `json:"requirement,omitempty" jsonschema:"关联需求 R-x（仅做 1 条未完成需求时自动挂上；无关临时问题写 none）"`
	Blocks            []map[string]any `json:"blocks,omitempty" jsonschema:"表达块（如多需求对比用 table），字段见 ks help blocks"`
	Points            []map[string]any `json:"points,omitempty" jsonschema:"多点决策（推荐，同话题多个拍板点打包一次提）：[{question(≤120字), desc?(≤600字), requirement?(本项目 R-x，未填继承顶层需求), approval?:true(批准/拒绝子点), options?:[{label(≤80字，细节放desc), desc?(≤300字), recommended?, image?, prototype?}](2～6项)}]，超限整条400拒收，可混排；示例见 ks help decision"`
	Summary           []string         `json:"summary,omitempty" jsonschema:"方案要点（每条一行、以需求编号开头）；提供时 context 自动折叠"`
	FromDecision      string           `json:"from_decision,omitempty" jsonschema:"来源决策（D-x），延续或推翻时填"`
	Overturns         bool             `json:"overturns,omitempty" jsonschema:"true 表示推翻 from_decision 的结论"`
	Risk              string           `json:"risk,omitempty" jsonschema:"风险档：low / medium / high（默认 high；硬规则一律 high）"`
	Hard              string           `json:"hard,omitempty" jsonschema:"硬规则类别（标了主助理永不代答、风险按 high）：product / design / semantics / permission / gate / irreversible / acceptance"`
}

type decisionAnswerIn struct {
	Decision  string `json:"decision" jsonschema:"要代答的决策编号（如 D-135）"`
	Answer    string `json:"answer,omitempty" jsonschema:"答复；多点决策（points）时为附言，可空"`
	Choices   []int  `json:"choices,omitempty" jsonschema:"多点决策逐点选第几个选项（从 1 开始）"`
	Reason    string `json:"reason" jsonschema:"为何这样答、为何不必等用户（必填）"`
	Risk      string `json:"risk" jsonschema:"你的风险判断：low / medium / high（必填，取更高档）"`
	Verdict   string `json:"verdict,omitempty" jsonschema:"批准类决策必填：approved / rejected"`
	HardCheck string `json:"hard_check" jsonschema:"硬规则核对（必填）：none = 不属于 7 类硬规则（product/design/semantics/permission/gate/irreversible/acceptance）"`
}

type planReqIn struct {
	Ref        string `json:"ref,omitempty" jsonschema:"已有需求编号（R-x）；给了就不用填其它字段"`
	Title      string `json:"title,omitempty" jsonschema:"新需求标题（无 ref 时必填，勿带编号前缀）"`
	Detail     string `json:"detail,omitempty" jsonschema:"背景与细节"`
	Acceptance string `json:"acceptance,omitempty" jsonschema:"验收标准"`
	Priority   string `json:"priority,omitempty" jsonschema:"P0 到 P3，默认 P2"`
	Kind       string `json:"kind,omitempty" jsonschema:"design = 设计类，不填普通"`
}

type planStageIn struct {
	Title        string      `json:"title" jsonschema:"阶段名称"`
	Requirements []planReqIn `json:"requirements" jsonschema:"本阶段需求（可并行，已有或新建）"`
}

type planCreateIn struct {
	Title  string        `json:"title" jsonschema:"计划标题"`
	Goal   string        `json:"goal,omitempty" jsonschema:"计划目标"`
	Stages []planStageIn `json:"stages" jsonschema:"按先后顺序排列的阶段"`
}

type planUpdateIn struct {
	Plan   string        `json:"plan" jsonschema:"被退回的计划编号（如 P-1）"`
	Title  string        `json:"title,omitempty" jsonschema:"新标题；不给不改"`
	Goal   *string       `json:"goal,omitempty" jsonschema:"新目标；不给不改"`
	Stages []planStageIn `json:"stages,omitempty" jsonschema:"改后完整阶段列表（整体重排）；不给不改"`
}

type planRefIn struct {
	Plan string `json:"plan" jsonschema:"计划编号（如 P-1）或 ID"`
}

type stageSubmitIn struct {
	Plan    string           `json:"plan" jsonschema:"计划编号（如 P-1）或 ID"`
	Stage   int              `json:"stage" jsonschema:"当前阶段序号（从 1 开始）"`
	Summary string           `json:"summary" jsonschema:"阶段小结：只写跨需求整体效果、遗留与要用户做的，不重复单条证据"`
	Blocks  []map[string]any `json:"blocks,omitempty" jsonschema:"表达块（如 metrics / flow），字段见 ks help blocks"`
}

type linkIn struct {
	Requirement string `json:"requirement" jsonschema:"需求编号（如 R-12）或 ID"`
}

// hasArgKey 判断 MCP 原始 JSON 参数对象里是否显式传入了指定字段（用于区分未传与显式空串/空数组）。
func hasArgKey(req *mcp.CallToolRequest, key string) bool {
	if req == nil || req.Params == nil || len(req.Params.Arguments) == 0 {
		return false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(req.Params.Arguments, &m); err != nil {
		return false
	}
	_, ok := m[key]
	return ok
}

func (t *tools) register(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "req_list", Description: "列出需求（默认当前项目，需有效会话；跨项目传 all=true）。查在办传 active=true（ready/in_progress/blocked/review，与 status 互斥）；查草稿或查重用原列表或 status。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in reqListIn) (*mcp.CallToolResult, any, error) {
			statusProvided := in.Status != nil || hasArgKey(req, "status")
			if in.Active && statusProvided {
				return nil, nil, fmt.Errorf("active 与 status 不能同时指定：查在办需求只传 active=true，按状态筛选只传 status")
			}
			k := t.sessionKey(ctx, req)
			if !in.All && k == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话，不能确定所属项目；请确认当前会话已接入纸鸢，或显式传 all=true 查看全部项目")
			}
			q := url.Values{}
			if k != "" {
				q.Set("session_key", k)
			}
			if in.All {
				q.Set("all", "true")
			}
			if in.Active {
				q.Set("status", strings.Join(ActiveReqStatuses, ","))
			} else if listStatuses := CleanStatuses(in.Status); len(listStatuses) > 0 {
				q.Set("status", strings.Join(listStatuses, ","))
			}
			var out reqListView
			if err := t.c.Do(ctx, "GET", "/agent/requirements?"+q.Encode(), nil, &out); err != nil {
				return nil, nil, err
			}
			return text(out.String()), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_get", Description: "读取单条需求：查进度传 view=status（一行）；开始处理先传 view=work（目标、验收原文、受阻、待核对项与至多 2 条近期留言，不下载附件不返图）；核对历史、用户修订、附件或视觉验收时不传 view（要点、最新 3 条留言与附图），完整 JSON 传 full=true（与 view 互斥）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in reqGetIn) (*mcp.CallToolResult, any, error) {
			viewProvided := in.View != "" || hasArgKey(req, "view")
			if in.Full && viewProvided {
				return nil, nil, fmt.Errorf("full=true 与 view 不能同时使用：查精简视图只传 view（status / work），查完整 JSON 只传 full=true")
			}
			var reqViewMode string
			if viewProvided {
				var err error
				reqViewMode, err = ParseReqView(in.View)
				if err != nil {
					return nil, nil, err
				}
			}
			var raw json.RawMessage
			if err := t.c.Do(ctx, "GET", "/agent/requirements/"+url.PathEscape(in.Ref), nil, &raw); err != nil {
				return nil, nil, err
			}
			if reqViewMode != "" {
				out, err := FormatReqView(raw, reqViewMode)
				if err != nil {
					return nil, nil, err
				}
				return text(out), nil, nil
			}
			// 用户附的文件下载到本机，每个附件带上 path（R-221）
			var doc any
			if json.Unmarshal(raw, &doc) == nil {
				t.c.LocalizeFiles(ctx, doc)
				if b, err := json.Marshal(doc); err == nil {
					raw = b
				}
			}
			var res *mcp.CallToolResult
			var ids []string
			if in.Full {
				var out map[string]any
				_ = json.Unmarshal(raw, &out)
				body, _ := json.MarshalIndent(out, "", "  ")
				res, ids = text(string(body)), imageIDs(out)
			} else {
				var v reqView
				if err := json.Unmarshal(raw, &v); err != nil {
					return nil, nil, err
				}
				res, ids = text(v.String()), v.images()
			}
			// 关联的提交、回滚与 CI（R-156），以及被回滚时该怎么做的提示
			if c := t.reqCommitsText(ctx, in.Ref); c != "" {
				res.Content = append(res.Content, &mcp.TextContent{Text: c})
			}
			for _, id := range ids {
				if data, mime, err := t.c.Fetch(ctx, "/agent/files/"+url.PathEscape(id), 10<<20); err == nil {
					res.Content = append(res.Content, &mcp.ImageContent{Data: data, MIMEType: mime})
				}
			}
			return res, nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_create", Description: "新建需求并自动关联当前会话。用户提出的新需求、你发现必须做的事都应记录，避免遗漏。同项目已有同名未关闭需求时照常新建，但返回里会提示，重复的请搁置。默认记进当前会话所在的项目；要给别的项目记需求时填 project（项目名或 git remote）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in reqCreateIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"title": in.Title, "detail": in.Detail, "acceptance": in.Acceptance, "status": in.Status, "priority": in.Priority, "source": in.Source, "doc_link": in.DocLink, "kind": in.Kind, "from_decision": in.FromDecision, "project": in.Project, "why": in.Why, "session_key": t.sessionKey(ctx, req)}
			dropEmpty(body)
			ids, err := t.upload(ctx, in.Images)
			if err != nil {
				return nil, nil, err
			}
			if len(ids) > 0 {
				body["files"] = ids
			}
			var out reqView
			if err := t.c.Do(ctx, "POST", "/agent/requirements", body, &out); err != nil {
				return nil, nil, err
			}
			msg := "已记下 " + out.line()
			if out.Status == "draft" {
				msg += "（已进用户的待处理，用户放行后改为待开始）"
			}
			for _, n := range out.Notices {
				msg += "\n注意：" + n
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "decision_withdraw", Description: "撤回用户尚未答复的决策，必须写 reason。自己提的都能撤；主调度 / 主助理还能撤回本项目任一会话提的（含上一任、已结束会话提的），原会话还在会收到告知。修订时先提新决策再填 replaced_by（目标须仍待答且无回环）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in decisionWithdrawIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"reason": in.Reason, "replaced_by": in.ReplacedBy, "session_key": t.sessionKey(ctx, req)}
			dropEmpty(body)
			var out struct {
				Code       string `json:"code"`
				ReplacedBy string `json:"replaced_by"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/decisions/"+url.PathEscape(in.Decision)+"/withdraw", body, &out); err != nil {
				return nil, nil, err
			}
			msg := "已撤回 " + out.Code
			if out.ReplacedBy != "" {
				msg += "，由 " + out.ReplacedBy + " 取代"
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_update_status", Description: "更新需求状态并关联当前会话。开发完成设 review，done 仅用户验收可设；等别的需求或决策时设 blocked 并填 waiting_on；ready（放行草稿）仅主调度 / 主助理在项目开放行时可设且必写 reason；shelved 必写 reason（可标 reason_kind）。详见 ks help req。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in reqStatusIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"status": in.Status, "session_key": t.sessionKey(ctx, req), "reason": in.Reason, "reason_kind": in.ReasonKind, "waiting_on": in.WaitingOn}
			dropEmpty(body)
			var out reqView
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Ref)+"/status", body, &out); err != nil {
				return nil, nil, err
			}
			msg := fmt.Sprintf("%s「%s」→ %s", out.Code, out.Title, zh(out.Status))
			if out.Status == "review" {
				msg += fmt.Sprintf("（证据 %d 条）", out.evidenceCount())
			}
			if out.Status == "blocked" {
				if out.BlockedOn != "" {
					msg += "（在等 " + out.BlockedOn + "）"
				} else {
					msg += "。没写在等什么（waiting_on），这条会进用户的「待处理」；等的是别的需求或决策时，用 waiting_on 指向它"
				}
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_request_status", Description: "向用户申请改需求状态（draft/shelved → ready，或 shelved → draft），写一句 reason；批准后由纸鸢直接改状态，不要在对话里让用户去面板改。项目开放行时 PM/Aide 对明确草稿可直接 req_update_status。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in reqRequestStatusIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Ref)+"/status-request", map[string]any{"session_key": key, "to": in.To, "reason": in.Reason}, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "secret_request", Description: "申请第三方凭据：写清用途、字段获取步骤、建议有效期与允许命令；勿让用户在终端输入或粘贴。授权后用 ks secret run S-x -- <命令> 取用，严禁打印 / 回显明文或擅自写盘。详见 ks help secret detail。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in secretRequestIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			body := map[string]any{"session_key": key, "name": in.Name, "purpose": in.Purpose, "fields": in.Fields, "requirement": in.Requirement, "allowed": in.Allowed}
			if in.Days != nil {
				body["days"] = *in.Days
			}
			if err := t.c.Do(ctx, "POST", "/agent/secrets/request", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "secret_amend", Description: "申请修改已有凭据授权（add_allowed / remove_allowed / allowed / any_command / days / projects / disk / rename）或换值（replace，由用户在网页填新值，勿新建凭据）；必写 reason。单参数含空格用 * 代替空格。详见 ks help secret detail。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in secretAmendIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out struct {
				Message string `json:"message"`
			}
			body := map[string]any{"session_key": key, "name": in.Name, "reason": in.Reason, "requirement": in.Requirement, "any_command": in.AnyCommand,
				"add_allowed": in.AddAllowed, "remove_allowed": in.RemoveAllowed}
			if in.Allowed != nil {
				body["allowed"] = in.Allowed
			}
			if in.Projects != nil {
				body["projects"] = in.Projects
			}
			if in.Days != nil {
				body["days"] = *in.Days
			}
			if in.Disk != nil {
				body["disk"] = *in.Disk
			}
			if len(in.Replace) > 0 {
				body["replace"] = in.Replace
			}
			if in.Rename != "" {
				body["rename"] = in.Rename
			}
			if err := t.c.Do(ctx, "POST", "/agent/secrets/amend", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Message), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "secret_list", Description: "列出本项目可用凭据（编号 S-x、名称、状态、环境变量名、允许命令、是否可写盘、到期时间；不含明文，取用走 ks secret run S-x -- <命令>）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out any
			if err := t.c.Do(ctx, "GET", "/agent/secrets?session_key="+url.QueryEscape(key), nil, &out); err != nil {
				return nil, nil, err
			}
			b, _ := json.MarshalIndent(out, "", "  ")
			return text(string(b)), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "req_edit", Description: "在原需求上修改标题、描述、验收标准、优先级或类型（写 reason；仅关联会话及 PM / Aide / Adv 可改，已完成 / 已搁置不可改）。进行中 / 受阻 / 待验收改验收标准要有用户本人的依据：用户在对话里说清了带 user_said = 原话（本会话 30 分钟内须有用户亲手输入）；用户在该需求的决策里答过填 approval = D-x（不限批准类）；都没有或会话自己想改，先 decision_raise（approval = true）获批再填 approval。详见 ks help req。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in reqEditIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"session_key": t.sessionKey(ctx, req), "reason": in.Reason, "approval": in.Approval, "user_said": in.UserSaid, "from_decision": in.FromDecision}
			dropEmpty(body)
			for k, v := range map[string]*string{"title": in.Title, "detail": in.Detail, "acceptance": in.Acceptance, "priority": in.Priority, "kind": in.Kind} {
				if v != nil {
					body[k] = *v
				}
			}
			var out reqView
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Ref)+"/edit", body, &out); err != nil {
				return nil, nil, err
			}
			msg := "已修改 " + out.line()
			for _, f := range out.Feedback {
				if f.Kind == "edit" {
					msg += "；" + f.Answer + "（" + f.Code + "，已记在时间线）"
					break
				}
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "evidence_attach", Description: "为需求附加验收证据。推荐结构化提交：verdict 一句结论（≤40 字）+ blocks 放 checklist（逐条 pass/fail/ask + why + see）+ 截图（images / figure / compare 写标题与 boxes，重点图在前，交前自查无截断重叠）+ details / aside（折叠）；界面类须用真实数据，改证据 / 决策显示时新旧格式均截；交错用 evidence_void 作废重交。\n" + blocksShortGuide + "详规见 ks help evidence。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in evidenceIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"kind": in.Kind, "summary": in.Summary, "link": in.Link, "session_key": t.sessionKey(ctx, req), "verdict": in.Verdict, "details": in.Details}
			dropEmpty(body)
			if len(in.Todo) > 0 {
				body["todo"] = in.Todo
			}
			if len(in.Aside) > 0 {
				body["aside"] = in.Aside
			}
			cache := map[string]string{}
			ids, err := t.uploadCached(ctx, in.Videos, cache)
			if err != nil {
				return nil, nil, err
			}
			if len(ids) > 0 {
				body["files"] = ids
			}
			if len(in.Images) > 0 {
				if err := blocks.LocalizeImages(in.Images, cache, func(p string) (string, error) {
					up, err := t.upload(ctx, []string{p})
					if err != nil {
						return "", err
					}
					return up[0], nil
				}); err != nil {
					return nil, nil, err
				}
				body["images"] = in.Images
				ids = append(ids, make([]string, len(in.Images))...)
			}
			if err := t.addBlocks(ctx, body, in.Blocks, cache); err != nil {
				return nil, nil, err
			}
			var notes []string
			if pids, err := t.protos(ctx, in.Prototypes, in.Ref, body["session_key"], false, &notes); err != nil {
				return nil, nil, err
			} else if len(pids) > 0 {
				body["prototypes"] = pids
			}
			var out struct {
				reqView
				EvidenceID    string   `json:"evidence_id"`
				BlockWarnings []string `json:"block_warnings"`
				ImageHints    []string `json:"image_hints"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/requirements/"+url.PathEscape(in.Ref)+"/evidence", body, &out); err != nil {
				return nil, nil, err
			}
			msg := fmt.Sprintf("%s 已附证据（共 %d 条）", out.Code, out.evidenceCount())
			if len(ids) > 0 {
				msg += fmt.Sprintf("，本次附件 %d 个", len(ids))
			}
			msg += "；状态：" + zh(out.Status)
			if out.EvidenceID != "" {
				msg += "\n证据 id：" + out.EvidenceID + "（交错了用 evidence_void 作废后重交）"
			}
			msg += protoNotes(notes)
			msg += blockWarnings(out.BlockWarnings)
			msg += imageHints(out.ImageHints)
			if in.Summary != "" {
				if h := writing.EvidenceHint(in.Summary); h != "" {
					msg += "\n" + h
				}
			}
			if h := writing.PayloadHint(in.Verdict, hasChecklist(in.Blocks)); h != "" {
				msg += "\n" + h
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "evidence_void", Description: "作废交错的证据后重交（必写 reason；仅提交者或本项目 PM / Aide 可作废，折叠留痕且不再计入证据数）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in evidenceVoidIn) (*mcp.CallToolResult, any, error) {
			var out reqView
			if err := t.c.Do(ctx, "POST", "/agent/evidence/"+url.PathEscape(in.Evidence)+"/void", map[string]any{"session_key": t.sessionKey(ctx, req), "reason": in.Reason}, &out); err != nil {
				return nil, nil, err
			}
			return text(fmt.Sprintf("%s 的证据 %s 已作废（还有效的证据 %d 条）", out.Code, in.Evidence, out.evidenceCount())), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "decision_raise", Description: "向用户提决策（仅限要用户答复的事，联系 PM 用 team_tell）。标题一句话脱离对话可读懂、不以所挂需求的编号开头，带 requirement；同话题多个拍板点优先用 points 打包（配 desc、2～6 选项或 approval: true，可混排），不连发多条；多需求对比用 table 块；涉硬规则标 hard 类别（主助理永不代答）。需用户回答才能推进的先提决策再挂 ks wait。\n" + blocksShortGuide + "详规见 ks help decision detail。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in decisionIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"question": in.Question, "context": in.Context, "options": in.Options, "recommendation": in.Recommendation, "requirement": in.Requirement, "risk": in.Risk, "hard": in.Hard, "from_decision": in.FromDecision, "session_key": t.sessionKey(ctx, req)}
			dropEmpty(body)
			if in.Overturns {
				body["overturns"] = true
			}
			if in.Approval {
				body["approval"] = true
			}
			if in.RecommendedOption > 0 {
				body["recommended_option"] = in.RecommendedOption - 1
			}
			cache := map[string]string{}
			if len(in.Images) > 0 {
				ids, err := t.uploadCached(ctx, in.Images, cache)
				if err != nil {
					return nil, nil, err
				}
				body["images"] = ids
			}
			if len(in.OptionImages) > 0 {
				ids := make([]string, len(in.OptionImages))
				for i, p := range in.OptionImages {
					if strings.TrimSpace(p) == "" {
						continue
					}
					up, err := t.uploadCached(ctx, []string{p}, cache)
					if err != nil {
						return nil, nil, err
					}
					ids[i] = up[0]
				}
				body["option_images"] = ids
			}
			if len(in.OptionImageSets) > 0 {
				sets := make([][]string, len(in.OptionImageSets))
				for i, ps := range in.OptionImageSets {
					sets[i] = []string{}
					for _, p := range ps {
						if strings.TrimSpace(p) == "" {
							continue
						}
						up, err := t.uploadCached(ctx, []string{p}, cache)
						if err != nil {
							return nil, nil, err
						}
						sets[i] = append(sets[i], up[0])
					}
				}
				body["option_image_sets"] = sets
			}
			if err := t.addBlocks(ctx, body, in.Blocks, cache); err != nil {
				return nil, nil, err
			}
			if len(in.Points) > 0 {
				raw := blocks.FromMaps(in.Points)
				if err := blocks.Localize(raw, cache, func(p string) (string, error) {
					ids, err := t.upload(ctx, []string{p})
					if err != nil {
						return "", err
					}
					return ids[0], nil
				}); err != nil {
					return nil, nil, err
				}
				body["points"] = raw
			}
			if len(in.Summary) > 0 {
				body["summary"] = in.Summary
			}
			var notes []string
			if pids, err := t.protos(ctx, in.Prototypes, in.Requirement, body["session_key"], false, &notes); err != nil {
				return nil, nil, err
			} else if len(pids) > 0 {
				body["prototypes"] = pids
			}
			if pids, err := t.protos(ctx, in.OptionPrototypes, in.Requirement, body["session_key"], true, &notes); err != nil {
				return nil, nil, err
			} else if len(pids) > 0 {
				body["option_prototypes"] = pids
			}
			if pts, ok := body["points"].([]any); ok {
				if err := t.c.PointPrototypes(ctx, pts, protoReq(in.Requirement), fmt.Sprint(body["session_key"]), &notes); err != nil {
					return nil, nil, err
				}
			}
			var out struct {
				Code            string   `json:"code"`
				RequirementCode string   `json:"requirement_code"`
				AutoLinked      bool     `json:"auto_linked"`
				BlockWarnings   []string `json:"block_warnings"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/decisions", body, &out); err != nil {
				return nil, nil, err
			}
			msg := fmt.Sprintf("%v 已进入用户的决策收件箱，作答后会自动注入本会话", out.Code)
			msg += protoNotes(notes)
			if out.AutoLinked && out.RequirementCode != "" {
				msg += fmt.Sprintf("\n本会话只在做 %s，已自动挂到它的时间线上；不是关于它的，撤回后重提并写明 requirement。", out.RequirementCode)
			}
			msg += blockWarnings(out.BlockWarnings)
			if h := writing.DecisionHint(in.Question, in.Context); h != "" {
				msg += "\n" + h
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "decision_answer", Description: "主助理（Aide）在用户授权窗口内代答本项目决策：必写 reason、risk（取更高档）与 hard_check = none（批准类必写 verdict）。硬规则（7 类 hard、批准方案 / 计划、带效果图设计选型、自提决策及含敏感字眼）永不代答；拿不准留用户，急需看用 away_escalate。详见 ks help away。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in decisionAnswerIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"session_key": t.sessionKey(ctx, req), "answer": in.Answer, "reason": in.Reason, "risk": in.Risk, "hard_check": in.HardCheck}
			if in.Verdict != "" {
				body["verdict"] = in.Verdict
			}
			if len(in.Choices) > 0 {
				cs := make([]int, len(in.Choices))
				for i, c := range in.Choices {
					cs[i] = c - 1
				}
				body["choices"] = cs
			}
			var out struct {
				Code string `json:"code"`
			}
			if err := t.c.Do(ctx, "POST", "/agent/decisions/"+url.PathEscape(in.Decision)+"/answer", body, &out); err != nil {
				return nil, nil, err
			}
			return text(out.Code + " 已代用户答复并送给提问方；用户能在代答记录里看到，可能推翻"), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "session_link_req", Description: "开始做某条需求前调用：关联当前会话，ready 自动转 in_progress；draft 仅主调度 / 主助理在项目开放行时记放行并转 in_progress，否则只关联、仍是草稿。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in linkIn) (*mcp.CallToolResult, any, error) {
			key := t.sessionKey(ctx, req)
			if key == "" {
				return nil, nil, fmt.Errorf("无法识别当前会话")
			}
			var out reqView
			if err := t.c.Do(ctx, "POST", "/agent/sessions/"+url.PathEscape(key)+"/link", map[string]any{"requirement": in.Requirement}, &out); err != nil {
				return nil, nil, err
			}
			msg := "已关联 " + out.line()
			for _, n := range out.Notices {
				msg += "\n" + n
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "plan_create", Description: "把大目标拆成按顺序的阶段计划（已有需求填 ref，新需求同名自动去重）；用户批准后第 1 阶段指派给本会话。详见 ks help plan。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in planCreateIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"title": in.Title, "goal": in.Goal, "stages": in.Stages, "session_key": t.sessionKey(ctx, req)}
			dropEmpty(body)
			var out planView
			if err := t.c.Do(ctx, "POST", "/agent/plans", body, &out); err != nil {
				return nil, nil, err
			}
			msg := out.Code + " 已提交，等待用户批准；批准后第一阶段的需求会指派给你。\n" + out.String()
			for _, n := range out.Notices {
				msg += "\n注意：" + n
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "plan_update", Description: "修改被用户退回的计划并重交原计划（不要另建新计划）。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in planUpdateIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"title": in.Title, "goal": in.Goal, "stages": in.Stages, "session_key": t.sessionKey(ctx, req)}
			dropEmpty(body)
			var out planView
			if err := t.c.Do(ctx, "PUT", "/agent/plans/"+url.PathEscape(in.Plan), body, &out); err != nil {
				return nil, nil, err
			}
			msg := out.Code + " 已按意见修改并重新提交，等待用户批准。\n" + out.String()
			for _, n := range out.Notices {
				msg += "\n注意：" + n
			}
			return text(msg), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "plan_get", Description: "查看计划进度：各阶段状态、阶段内需求及其状态、阶段小结。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in planRefIn) (*mcp.CallToolResult, any, error) {
			var out planView
			if err := t.c.Do(ctx, "GET", "/agent/plans/"+url.PathEscape(in.Plan), nil, &out); err != nil {
				return nil, nil, err
			}
			return text(out.String()), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "stage_submit", Description: "当前阶段需求全部待验收后提交阶段小结：只写跨需求整体效果、遗留与要用户做的，不重复单条证据；通过后解锁下一阶段。\n" + blocksShortGuide + "详见 ks help plan。"},
		func(ctx context.Context, req *mcp.CallToolRequest, in stageSubmitIn) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"summary": in.Summary, "session_key": t.sessionKey(ctx, req)}
			if err := t.addBlocks(ctx, body, in.Blocks, map[string]string{}); err != nil {
				return nil, nil, err
			}
			var out struct {
				planView
				BlockWarnings []string `json:"block_warnings"`
			}
			path := fmt.Sprintf("/agent/plans/%s/stages/%d/submit", url.PathEscape(in.Plan), in.Stage)
			if err := t.c.Do(ctx, "POST", path, body, &out); err != nil {
				return nil, nil, err
			}
			return text(fmt.Sprintf("%s 阶段 %d 已交小结，等待用户验收。", out.Code, in.Stage) + blockWarnings(out.BlockWarnings)), nil, nil
		})
	t.registerDecisionQueries(s)
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// planView 是计划的精简视图：按行输出，省上下文。
type planView struct {
	Notices     []string `json:"notices"`
	Code        string   `json:"code"`
	ProjectName string   `json:"project_name"`
	Title       string   `json:"title"`
	Goal        string   `json:"goal"`
	Status      string   `json:"status"`
	CreatedBy   string   `json:"created_by"`
	Returned    bool     `json:"returned"`
	Paused      bool     `json:"paused"`
	Current     int      `json:"current"`
	Stages      []struct {
		Seq          int    `json:"seq"`
		Title        string `json:"title"`
		Status       string `json:"status"`
		Summary      string `json:"summary"`
		Requirements []struct {
			Code   string `json:"code"`
			Title  string `json:"title"`
			Status string `json:"status"`
		} `json:"requirements"`
	} `json:"stages"`
}

var planStatusZh = map[string]string{"draft": "待开始 / 待批准", "active": "进行中", "done": "已完成", "shelved": "已搁置"}
var stageStatusZh = map[string]string{"locked": "未解锁", "active": "进行中", "review": "待阶段验收", "passed": "已通过"}

func (p planView) listStatusLabel() string {
	if p.Status == "draft" {
		if p.Returned {
			return "已退回"
		}
		if p.CreatedBy == "agent" {
			return "待批准"
		}
		return "草稿"
	}
	if s := planStatusZh[p.Status]; s != "" {
		return s
	}
	return p.Status
}

func (p planView) currentStageText() string {
	total := len(p.Stages)
	if total == 0 {
		return "无阶段"
	}
	if p.Current > 0 {
		for _, st := range p.Stages {
			if st.Seq == p.Current {
				s := fmt.Sprintf("阶段 %d/%d", st.Seq, total)
				if t := strings.Join(strings.Fields(st.Title), " "); t != "" {
					s += "「" + t + "」"
				}
				if lb := stageStatusZh[st.Status]; lb != "" {
					s += "（" + lb + "）"
				}
				return s
			}
		}
		return fmt.Sprintf("阶段 %d/%d", p.Current, total)
	}
	if p.Status == "done" {
		return fmt.Sprintf("全部 %d 个阶段已通过", total)
	}
	return fmt.Sprintf("共 %d 个阶段", total)
}

func (p planView) listLine(showProject bool) string {
	title := strings.Join(strings.Fields(p.Title), " ")
	line := fmt.Sprintf("%s [%s] %s · %s", p.Code, p.listStatusLabel(), title, p.currentStageText())
	if p.Paused {
		line += " · 暂停"
	}
	if showProject && p.ProjectName != "" {
		line += " · " + p.ProjectName
	}
	return line
}

// FormatPlanList 将 /agent/plans 的 JSON 响应格式化为 CLI 一行一条列表（R-637）。
func FormatPlanList(raw any, showProject bool) (string, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return "", err
	}
	var res struct {
		Plans []planView `json:"plans"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return "", err
	}
	if len(res.Plans) == 0 {
		return "没有符合条件的计划。", nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "共 %d 条（详情用 ks plan get <编号>，完整 JSON 加 --json）：", len(res.Plans))
	for _, p := range res.Plans {
		out.WriteString("\n" + p.listLine(showProject))
	}
	return out.String(), nil
}

func (p planView) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s「%s」%s", p.Code, p.Title, planStatusZh[p.Status])
	if p.Paused {
		b.WriteString("（暂停：已通过阶段里有需求被重开）")
	}
	b.WriteString("\n")
	if p.Goal != "" {
		fmt.Fprintf(&b, "目标：%s\n", p.Goal)
	}
	for _, st := range p.Stages {
		fmt.Fprintf(&b, "阶段 %d「%s」%s\n", st.Seq, st.Title, stageStatusZh[st.Status])
		for _, r := range st.Requirements {
			fmt.Fprintf(&b, "  - %s %s [%s]\n", r.Code, r.Title, r.Status)
		}
		if st.Summary != "" {
			fmt.Fprintf(&b, "  小结：%s\n", st.Summary)
		}
	}
	return b.String()
}

// upload 上传本机图片或录屏，返回附件 ID。
// uploadCached 同 upload，但同一路径只传一次（images 与表达块里的图共用）。
func (t *tools) uploadCached(ctx context.Context, paths []string, cache map[string]string) ([]string, error) {
	var ids []string
	for _, p := range paths {
		if id, ok := cache[p]; ok {
			ids = append(ids, id)
			continue
		}
		up, err := t.upload(ctx, []string{p})
		if err != nil {
			return nil, err
		}
		cache[p] = up[0]
		ids = append(ids, up[0])
	}
	return ids, nil
}

// addBlocks 把表达块里的本机图片上传后放进请求体（R-97）。
func (t *tools) addBlocks(ctx context.Context, body map[string]any, in []map[string]any, cache map[string]string) error {
	if len(in) == 0 {
		return nil
	}
	raw := blocks.FromMaps(in)
	if err := blocks.Localize(raw, cache, func(p string) (string, error) {
		ids, err := t.upload(ctx, []string{p})
		if err != nil {
			return "", err
		}
		return ids[0], nil
	}); err != nil {
		return err
	}
	body["blocks"] = raw
	return nil
}

// blockWarnings 把 hub 退回的块提示拼进工具返回。
func blockWarnings(w []string) string {
	if len(w) == 0 {
		return ""
	}
	return "\n有块或改动框没有保存（其余内容已保存）：\n- " + strings.Join(w, "\n- ")
}

// imageHints 把 hub 退回的附图提示（没写标题、框写错，R-183）拼进工具返回。
func imageHints(w []string) string {
	if len(w) == 0 {
		return ""
	}
	return "\n附图提示（证据已保存）：\n- " + strings.Join(w, "\n- ")
}

func hasChecklist(in []map[string]any) bool {
	for _, b := range in {
		if s, _ := b["type"].(string); strings.EqualFold(s, blocks.Checklist) {
			return true
		}
	}
	return false
}

// protos 交原型包（R-197），返回原型 ID。aligned：与选项一一对应，空的留空字符串。
func (t *tools) protos(ctx context.Context, specs []any, requirement string, sessionKey any, aligned bool, notes *[]string) ([]string, error) {
	var ids []string
	key, _ := sessionKey.(string)
	for _, x := range specs {
		spec, ok := client.ParseProtoSpec(x)
		if !ok {
			if aligned {
				ids = append(ids, "")
			}
			continue
		}
		up, err := t.c.UploadPrototype(ctx, spec, protoReq(requirement), key)
		if err != nil {
			return nil, err
		}
		*notes = append(*notes, up.Note())
		ids = append(ids, up.ID)
	}
	return ids, nil
}

func protoReq(r string) string {
	if strings.EqualFold(strings.TrimSpace(r), "none") {
		return ""
	}
	return r
}

func protoNotes(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	return "\n已交" + strings.Join(notes, "；")
}

func (t *tools) upload(ctx context.Context, paths []string) ([]string, error) {
	if client.SessionKeyFromContext(ctx) == "" {
		if sk := t.sessionKey(ctx, nil); sk != "" {
			ctx = client.WithSessionKey(ctx, sk)
		}
	}
	var ids []string
	for _, p := range paths {
		var ref struct {
			ID string `json:"id"`
		}
		if err := t.c.Upload(ctx, "/agent/files", p, &ref); err != nil {
			return nil, fmt.Errorf("上传 %s 失败：%w", p, err)
		}
		ids = append(ids, ref.ID)
	}
	return ids, nil
}

// imageIDs 收集需求详情里所有附图（不含录屏）：描述、证据（未作废）、修改意见；最多 8 张。
func imageIDs(r map[string]any) []string {
	var ids []string
	add := func(v any) {
		list, _ := v.([]any)
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				if mime, _ := m["mime"].(string); mime != "" && !protocol.IsImage(mime) {
					continue
				}
				if id, ok := m["id"].(string); ok && len(ids) < 8 {
					ids = append(ids, id)
				}
			}
		}
	}
	add(r["files"])
	for _, key := range []string{"feedback", "evidence"} {
		list, _ := r[key].([]any)
		for _, it := range list {
			m, _ := it.(map[string]any)
			if m == nil || m["voided"] == true {
				continue
			}
			add(m["answer_files"])
			add(m["files"])
		}
	}
	return ids
}

func dropEmpty(m map[string]any) {
	for k, v := range m {
		switch x := v.(type) {
		case string:
			if x == "" {
				delete(m, k)
			}
		case []string:
			if len(x) == 0 {
				delete(m, k)
			}
		}
	}
}
