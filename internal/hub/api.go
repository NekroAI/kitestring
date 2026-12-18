package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
	"github.com/NekroAI/kitestring/internal/summary"
	"github.com/NekroAI/kitestring/internal/version"
)

// Handler 组装全部 HTTP 路由。web 为前端静态资源处理器，可为 nil。
func (h *Hub) Handler(web http.Handler) http.Handler {
	webMux := http.NewServeMux()
	agentMux := http.NewServeMux()
	publicMux := http.NewServeMux()
	guestMux := http.NewServeMux()

	webAPI := humago.New(webMux, apiConfig())
	agentAPI := humago.New(agentMux, apiConfig())
	publicAPI := humago.New(publicMux, apiConfig())
	guestAPI := humago.New(guestMux, apiConfig())
	h.registerPublic(publicAPI)
	h.registerShareGuest(guestAPI) // 分享访客（R-281）：免登录只读，单独一组路由，不经 requireWeb
	h.registerShareGuestComments(guestAPI)
	h.registerShareGuestAssets(guestAPI) // 资源库分享（R-365）
	h.registerShareWeb(webAPI)
	h.registerShareComments(webAPI)
	h.registerSecretsWeb(webAPI) // 凭据（R-295）：只挂网页登录与设备两组路由，访客路由没有
	h.registerWeb(webAPI)
	h.registerSpacesWeb(webAPI)
	h.registerReview(webAPI)
	h.registerRelease(webAPI)
	h.registerDraftNotice(webAPI) // 会话记的草稿进待处理（R-668）
	h.registerEditWithdraw(webAPI)
	h.registerGrantWeb(webAPI)
	h.registerMorningWeb(webAPI)
	h.registerAwayWeb(webAPI)
	h.registerReviewerWeb(webAPI)
	h.registerPlans(webAPI)
	h.registerNeedWeb(webAPI)
	h.registerRolePromptsWeb(webAPI)
	h.registerAgent(agentAPI)
	h.registerAgentEdit(agentAPI)
	h.registerAgentPlans(agentAPI)
	h.registerAgentRoles(agentAPI)
	h.registerAgentTeam(agentAPI)
	h.registerReviewerAgent(agentAPI)
	h.registerAgentEvidence(agentAPI)
	h.registerAgentNeed(agentAPI)
	h.registerStatusRequest(agentAPI)
	h.registerWorkingStyleRequest(agentAPI)
	h.registerAgentBrief(agentAPI)
	h.registerAgentTell(agentAPI)
	h.registerAgentComment(agentAPI)
	h.registerAgentWatch(agentAPI)
	h.registerAgentGrant(agentAPI)
	h.registerAgentMorning(agentAPI)
	h.registerAgentAway(agentAPI)
	h.registerAgentWaitCheck(agentAPI)
	h.registerSessionReply(webAPI)
	h.registerStatusWeb(webAPI)
	h.registerPoolWeb(webAPI)
	h.registerActivityWeb(webAPI)
	h.registerTodayWeb(webAPI)
	h.registerAIUsageWeb(webAPI)
	h.registerStatusAgent(agentAPI)
	h.registerChainWeb(webAPI)
	h.registerChainAgent(agentAPI)
	h.registerCommitsWeb(webAPI)
	h.registerLanesWeb(webAPI)
	h.registerAboutWeb(webAPI)
	h.registerUsageWeb(webAPI)
	h.registerCommitsAgent(agentAPI)
	h.registerOrphansWeb(webAPI)
	h.registerHandoffWeb(webAPI)
	h.registerRelayWeb(webAPI)
	h.registerStopWeb(webAPI)
	h.registerKillWeb(webAPI)
	h.registerKeepOnlineWeb(webAPI)
	h.registerHandoffAgent(agentAPI)
	h.registerRelayAgent(agentAPI)
	h.registerArrangeWeb(webAPI)
	h.registerCommsWeb(webAPI)
	h.registerAgentArrange(agentAPI)
	h.registerSecretsAgent(agentAPI)
	h.registerAssetsWeb(webAPI) // 资源库（R-351）
	h.registerAssetReviewWeb(webAPI)
	h.registerAssetsAgent(agentAPI)
	h.registerAssetBatchWeb(webAPI) // 资源库批量审核（R-393）
	h.registerAssetBatchAgent(agentAPI)
	h.registerAssetLinksWeb(webAPI) // 变体、取代与删除（R-380）
	h.registerAssetLinksAgent(agentAPI)
	h.registerHooksWeb(webAPI) // 外部事件接收（R-507）
	h.registerHooksAgent(agentAPI)
	h.registerDiscussWeb(webAPI) // 访客讨论（R-556）
	h.registerDiscussAgent(agentAPI)
	h.registerDiscussGuest(guestAPI)
	h.registerAutoSessionWeb(webAPI)     // 设备工具配置、目录映射与跨设备开新会话（R-627，绝不挂 guestAPI）
	h.registerHarnessWeb(webAPI)         // 按项修改设备工具设置、安装 Rex（仅所有者）
	h.registerManagedSessionWeb(webAPI)  // 纸鸢开启会话停止本轮控制（R-639，仅所有者可调）
	h.registerSessionCompactWeb(webAPI)  // 取消按申请上下文压缩（R-904，仅所有者可调）
	h.registerAutoSessionAgent(agentAPI) // CLI / 主调度 / 主助理开新会话（R-627）
	h.registerSessionCompactAgent(agentAPI) // 会话自身按申请压缩上下文（R-904）
	h.registerSessionStopAgent(agentAPI) // 主调度 / 主助理结束本项目的会话（R-656）
	h.registerStallMuteAgent(agentAPI)   // 主调度 / 主助理暂停无进展提醒（R-679）
	h.registerAlertsWeb(webAPI)          // 推进受阻告警（R-642）
	h.registerWorkspaceWeb(webAPI)       // 统一会话工作区置顶、游标、安全队列变更（R-905，绝不挂 guestAPI）
	h.registerWorkspaceAgent(agentAPI)   // 设备安全领取网页消息（R-905）
	h.registerBackfillAgent(agentAPI)    // 历史缺失可见消息检测、预演与幂等回补（R-909）

	root := http.NewServeMux()
	root.Handle("/api/auth/", publicMux)
	// passkey（R-7）：登记要先登录；登录本身不需要
	root.Handle("POST /api/auth/passkey/begin", http.HandlerFunc(h.handlePasskeyLoginBegin))
	root.Handle("POST /api/auth/passkey/finish", http.HandlerFunc(h.handlePasskeyLoginFinish))
	root.Handle("POST /api/passkeys/register/begin", h.requireWeb(http.HandlerFunc(h.handlePasskeyRegisterBegin)))
	root.Handle("POST /api/passkeys/register/finish", h.requireWeb(http.HandlerFunc(h.handlePasskeyRegisterFinish)))
	// 分享访客（R-281）：只认路径里的访客 token，只有读、输密码和访客留言；附件和实时通道不走 huma
	root.Handle("/api/share/", guestMethodGuard(guestMux))
	root.Handle("GET /api/share/{token}/files/{id}", http.HandlerFunc(h.handleGuestFile))
	root.Handle("GET /api/share/{token}/files/{id}/isolated", http.HandlerFunc(h.handleGuestFileIsolated))
	root.Handle("GET /api/share/{token}/stream", http.HandlerFunc(h.serveGuestStream))
	// SSE 被反向代理缓冲时的长轮询（R-556）
	root.Handle("GET /api/share/{token}/poll", http.HandlerFunc(h.serveGuestPoll))
	root.Handle("POST /api/share/{token}/uploads", http.HandlerFunc(h.handleGuestUpload)) // 访客上传（R-365），只进待收队列
	// 访客讨论（R-556）：访客页的附件；外部 AI 用 curl 访问 /s/<token>/… 的纯文本接口（只认访客令牌）
	root.Handle("POST /api/share/{token}/discussion/files", http.HandlerFunc(h.handleGuestDiscussUpload))
	root.Handle("GET /api/share/{token}/discussion/files/{id}", http.HandlerFunc(h.handleGuestDiscussFile))
	root.Handle("GET /api/share/{token}/discussion/files/{id}/isolated", http.HandlerFunc(h.handleGuestDiscussFileIsolated))
	root.Handle("GET /s/{token}/agent", http.HandlerFunc(h.handlePlainAgent))
	root.Handle("POST /s/{token}/join", http.HandlerFunc(h.handlePlainJoin))
	root.Handle("GET /s/{token}/messages", http.HandlerFunc(h.handlePlainMessages))
	root.Handle("POST /s/{token}/messages", http.HandlerFunc(h.handlePlainPost))
	root.Handle("POST /s/{token}/files", http.HandlerFunc(h.handlePlainUpload))
	root.Handle("GET /s/{token}/files/{id}", http.HandlerFunc(h.handlePlainFile))
	root.Handle("GET /s/{token}/content/{code}", http.HandlerFunc(h.handlePlainContent))
	root.Handle("/api/agent/", h.requireDevice(mergeRepeatedStatusQuery(agentMux)))
	root.Handle("/api/device/ws", h.requireDevice(http.HandlerFunc(h.serveDeviceWS)))
	root.Handle("GET /api/device/ping", h.requireDevice(http.HandlerFunc(h.handleDevicePing)))
	root.Handle("POST /api/device/context", h.requireDevice(http.HandlerFunc(h.handleDeviceContextSync)))
	root.Handle("/api/stream", h.requireWeb(http.HandlerFunc(h.broker.serve)))
	root.Handle("GET /api/stream/poll", h.requireWeb(http.HandlerFunc(h.broker.servePoll))) // SSE 被反向代理缓冲时的长轮询（R-556）
	webUploader := func(*http.Request) string { return "user" }
	devUploader := func(r *http.Request) string { d, _ := deviceFrom(r.Context()); return "device:" + d.ID }
	root.Handle("POST /api/files", h.requireWeb(h.handleUpload(webUploader)))
	root.Handle("GET /api/files/{id}", h.requireWeb(http.HandlerFunc(h.handleDownload)))
	// HTML 附件在隔离环境打开（R-585）：签发 /p/f/ 下的签名地址，内容按原型的隔离方式返回
	root.Handle("GET /api/files/{id}/isolated", h.requireWeb(http.HandlerFunc(h.handleFileIsolated)))
	root.Handle("POST /api/agent/files", h.requireDevice(h.handleUpload(devUploader)))
	root.Handle("GET /api/agent/files/{id}", h.requireDevice(http.HandlerFunc(h.handleDownload)))
	// 可交互原型（R-197）：Agent 交原型包；原型在隔离路径里打开，不认登录（令牌或访客签名就是凭据）
	root.Handle("POST /api/agent/prototypes", h.requireDevice(http.HandlerFunc(h.handleProtoUpload)))
	// 资源库（R-351）：素材文件（GLB、图片），按 sha256 去重
	root.Handle("POST /api/agent/assets/files", h.requireDevice(http.HandlerFunc(h.handleAssetFile)))
	// 加速地址（R-369）：探测、签名链接不认登录（签名就是凭据）；派生密钥要登录或通过访客校验
	root.Handle("GET /api/accel/ping", http.HandlerFunc(h.handleAccelPing))
	root.Handle("GET /api/accel/f/{id}", http.HandlerFunc(h.handleAccelFile))
	root.Handle("GET /api/accel/key", h.requireWeb(http.HandlerFunc(h.handleAccelKey)))
	root.Handle("GET /api/share/{token}/accel", http.HandlerFunc(h.handleGuestAccelKey))
	// 加速地址的网页上传（R-554）：凭据从主地址取（要登录或通过访客校验），上传到加速地址时凭据就是身份
	root.Handle("POST /api/accel/up-token", h.requireWeb(http.HandlerFunc(h.handleAccelUpToken)))
	root.Handle("POST /api/share/{token}/accel-up", http.HandlerFunc(h.handleGuestAccelUp))
	root.Handle("POST "+accelUpPath, http.HandlerFunc(h.handleAccelUpload))
	root.Handle("OPTIONS "+accelUpPath, http.HandlerFunc(h.handleAccelUpPreflight))
	root.Handle("/p/{token}/{path...}", http.HandlerFunc(h.handleProto))
	root.Handle("/p/g/{link}/{proto}/{sig}/{path...}", http.HandlerFunc(h.handleGuestProto))
	root.Handle("/p/f/{scope}/{exp}/{sig}/{id}/{name}", http.HandlerFunc(h.handleIsolated))
	// 外部事件接收（R-507）：不认网页登录，按请求头密钥鉴权
	root.Handle("POST /in/{token}", http.HandlerFunc(h.handleHookIngest))
	root.Handle("/api/", h.requireWeb(webMux))
	if web != nil {
		root.Handle("/", h.shareHostPage(h.accelPage(h.shareMeta(web))))
	}
	return withGzip(h.withClient(withNoStore(withToldHandler(h.withRedact(root))))) // 已知凭据值在 /api/ 响应出口统一隐去（R-295）
}

func apiConfig() huma.Config {
	c := huma.DefaultConfig("Kitestring Hub API", version.Version)
	c.DocsPath = ""
	c.OpenAPIPath = ""
	c.SchemasPath = ""
	c.CreateHooks = nil // 不在响应里附加 $schema 链接
	return c
}

// OpenAPI 返回完整 API 的 OpenAPI 文档，供前端生成类型（D12）。
func (h *Hub) OpenAPI() *huma.OpenAPI {
	mux := http.NewServeMux()
	api := humago.New(mux, apiConfig())
	h.registerPublic(api)
	h.registerShareGuest(api)
	h.registerShareGuestComments(api)
	h.registerShareGuestAssets(api)
	h.registerShareWeb(api)
	h.registerShareComments(api)
	h.registerWeb(api)
	h.registerSpacesWeb(api)
	h.registerReview(api)
	h.registerRelease(api)
	h.registerDraftNotice(api)
	h.registerEditWithdraw(api)
	h.registerGrantWeb(api)
	h.registerMorningWeb(api)
	h.registerAwayWeb(api)
	h.registerReviewerWeb(api)
	h.registerPlans(api)
	h.registerNeedWeb(api)
	h.registerAutoSessionWeb(api)
	h.registerHarnessWeb(api)
	h.registerManagedSessionWeb(api)
	h.registerSessionCompactWeb(api)
	h.registerAutoSessionAgent(api)
	h.registerSessionCompactAgent(api)
	h.registerSessionStopAgent(api)
	h.registerStallMuteAgent(api)
	h.registerAlertsWeb(api)
	h.registerWorkspaceWeb(api)
	h.registerWorkspaceAgent(api)
	h.registerRolePromptsWeb(api)
	h.registerAgent(api)
	h.registerAgentEdit(api)
	h.registerAgentPlans(api)
	h.registerAgentRoles(api)
	h.registerAgentTeam(api)
	h.registerReviewerAgent(api)
	h.registerAgentEvidence(api)
	h.registerAgentNeed(api)
	h.registerStatusRequest(api)
	h.registerWorkingStyleRequest(api)
	h.registerAgentBrief(api)
	h.registerAgentTell(api)
	h.registerAgentComment(api)
	h.registerAgentWatch(api)
	h.registerAgentGrant(api)
	h.registerAgentMorning(api)
	h.registerAgentAway(api)
	h.registerAgentWaitCheck(api)
	h.registerSessionReply(api)
	h.registerStatusWeb(api)
	h.registerPoolWeb(api)
	h.registerActivityWeb(api)
	h.registerTodayWeb(api)
	h.registerAIUsageWeb(api)
	h.registerStatusAgent(api)
	h.registerChainWeb(api)
	h.registerChainAgent(api)
	h.registerCommitsWeb(api)
	h.registerLanesWeb(api)
	h.registerAboutWeb(api)
	h.registerUsageWeb(api)
	h.registerCommitsAgent(api)
	h.registerOrphansWeb(api)
	h.registerHandoffWeb(api)
	h.registerRelayWeb(api)
	h.registerStopWeb(api)
	h.registerKillWeb(api)
	h.registerKeepOnlineWeb(api)
	h.registerHandoffAgent(api)
	h.registerRelayAgent(api)
	h.registerArrangeWeb(api)
	h.registerCommsWeb(api)
	h.registerAgentArrange(api)
	h.registerSecretsWeb(api)
	h.registerSecretsAgent(api)
	h.registerDiscussWeb(api)
	h.registerDiscussAgent(api)
	h.registerDiscussGuest(api)
	h.registerAssetsWeb(api)
	h.registerAssetReviewWeb(api)
	h.registerAssetsAgent(api)
	h.registerAssetBatchWeb(api)
	h.registerAssetBatchAgent(api)
	h.registerAssetLinksWeb(api)
	h.registerAssetLinksAgent(api)
	h.registerHooksWeb(api)
	h.registerHooksAgent(api)
	return api.OpenAPI()
}

func apiErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return huma.Error404NotFound(err.Error())
	}
	var se huma.StatusError
	if errors.As(err, &se) {
		return err
	}
	return huma.Error400BadRequest(err.Error())
}

type empty struct{}

type okBody struct {
	Body struct {
		OK bool `json:"ok"`
	}
}

func ok() *okBody {
	o := &okBody{}
	o.Body.OK = true
	return o
}

// ---------- 公开接口：登录 ----------

type authStatus struct {
	Body struct {
		Initialized    bool     `json:"initialized"`
		LoggedIn       bool     `json:"logged_in"`
		Version        string   `json:"version"`
		PasskeyOrigins []string `json:"passkey_origins" doc:"登记过 passkey 的网页来源，登录页据此显示 passkey 登录（R-7）"`
	}
}

type passwordIn struct {
	Body struct {
		Password string `json:"password" minLength:"8"`
	}
}

type loginOut struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      struct {
		OK bool `json:"ok"`
	}
}

type cookieIn struct {
	Session string `cookie:"ks_session"`
}

func (h *Hub) registerPublic(api huma.API) {
	huma.Register(api, huma.Operation{OperationID: "auth-status", Method: http.MethodGet, Path: "/api/auth/status", Tags: []string{"auth"}},
		func(ctx context.Context, in *cookieIn) (*authStatus, error) {
			out := &authStatus{}
			set, err := h.passwordSet(ctx)
			if err != nil {
				return nil, err
			}
			out.Body.Initialized = set
			out.Body.Version = version.Version
			out.Body.PasskeyOrigins = h.passkeyOrigins(ctx)
			if in.Session != "" {
				out.Body.LoggedIn, _ = h.store.ValidWebSession(ctx, HashToken(in.Session))
			}
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "auth-setup", Method: http.MethodPost, Path: "/api/auth/setup", Tags: []string{"auth"}, Summary: "首次设置密码"},
		func(ctx context.Context, in *passwordIn) (*loginOut, error) {
			set, err := h.passwordSet(ctx)
			if err != nil {
				return nil, err
			}
			if set {
				return nil, huma.Error409Conflict("密码已设置，请登录")
			}
			if err := h.SetPassword(ctx, in.Body.Password); err != nil {
				return nil, err
			}
			return h.loginOK(ctx)
		})
	huma.Register(api, huma.Operation{OperationID: "auth-login", Method: http.MethodPost, Path: "/api/auth/login", Tags: []string{"auth"}},
		func(ctx context.Context, in *struct {
			Body struct {
				Password string `json:"password"`
			}
		}) (*loginOut, error) {
			if err := h.verifyPassword(ctx, in.Body.Password); err != nil {
				return nil, err
			}
			return h.loginOK(ctx)
		})
	huma.Register(api, huma.Operation{OperationID: "auth-logout", Method: http.MethodPost, Path: "/api/auth/logout", Tags: []string{"auth"}},
		func(ctx context.Context, in *cookieIn) (*loginOut, error) {
			if in.Session != "" {
				_ = h.store.DeleteWebSession(ctx, HashToken(in.Session), false)
			}
			out := &loginOut{SetCookie: http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true}}
			out.Body.OK = true
			return out, nil
		})
}

func (h *Hub) loginOK(ctx context.Context) (*loginOut, error) {
	c, err := h.newWebSession(ctx)
	if err != nil {
		return nil, err
	}
	out := &loginOut{SetCookie: c}
	out.Body.OK = true
	return out, nil
}

// ---------- Web 接口 ----------

// decisionPath：决策通知点开去哪——它所在的会话（决策就在会话里答复），没有会话时去工作台。
func decisionPath(d store.Decision) string {
	if d.SessionKey != "" {
		return projPath(d.ProjectID, "?s="+url.QueryEscape(d.SessionKey))
	}
	return projPath(d.ProjectID, "")
}

type sessionsOut struct {
	Body struct {
		Sessions []store.Session `json:"sessions"`
		Devices  []store.Device  `json:"devices"`
		Rev      int64           `json:"rev" doc:"查询开始时的推送序号：网页把序号更大的会话推送叠加到这份列表上（R-56）"`
	}
}

type sessionDetailOut struct {
	Body struct {
		Session store.Session    `json:"session"`
		Events  []protocol.Event `json:"events"`
		// LastReply：最近一轮结束时的最后一条回复（Markdown，最长 2 万字）；还没有时省略（R-109）
		LastReply *store.LastReply `json:"last_reply,omitempty"`
		// Handoffs：这个会话交出去的和接手的交接（R-224），新的在前
		Handoffs []store.Handoff `json:"handoffs,omitempty"`
		// Relays：这个会话的交接与停下记录，新的在前
		Relays []CommsRelay `json:"relays,omitempty"`
	}
}

type keyPath struct {
	Key string `path:"key"`
}

type idPath struct {
	ID string `path:"id"`
}

type refPath struct {
	Ref string `path:"ref"`
}

type devicesOut struct {
	Body struct {
		Devices []store.Device `json:"devices"`
	}
}

type deviceCreated struct {
	Body struct {
		Device store.Device `json:"device"`
		Token  string       `json:"token"`
	}
}

type projectsOut struct {
	Body struct {
		Projects   []store.Project   `json:"projects"`
		Workspaces []store.Workspace `json:"workspaces"`
	}
}

type workspaceIn struct {
	Body struct {
		Name   string             `json:"name" minLength:"1"`
		Notify store.NotifyConfig `json:"notify"`
	}
}

type workspaceOut struct {
	Body store.Workspace
}

type projectIn struct {
	ID   string `path:"id"`
	Body struct {
		Name        string `json:"name" minLength:"1"`
		WorkspaceID string `json:"workspace_id,omitempty"`
		DocRoot     string `json:"doc_root"`
		// AutoDispatch：会话空闲时自动送达排给它的待开始需求；不传表示不修改
		AutoDispatch *bool `json:"auto_dispatch,omitempty"`
		// Hidden：在项目列表里隐藏；不传表示不修改
		Hidden *bool `json:"hidden,omitempty"`
		// Pinned：在范围切换器里置顶（R-510）；不传表示不修改
		Pinned *bool `json:"pinned,omitempty"`
		// AgentRelease：允许 主调度 / 主助理 把草稿放行为待开始（R-166）；不传表示不修改
		AgentRelease *bool `json:"agent_release,omitempty"`
		// CommitOnAccept：验收通过后提示 主调度 提交属于该需求的改动（不推送）（R-192）；不传表示不修改
		CommitOnAccept *bool `json:"commit_on_accept,omitempty"`
		// ModelPolicy：子任务模型策略（R-228）：economy（经济）/ balanced（均衡，默认）/ quality（质量优先）；不传表示不修改
		ModelPolicy *string `json:"model_policy,omitempty" enum:"economy,balanced,quality" doc:"子任务模型策略：economy 经济 / balanced 均衡（默认）/ quality 质量优先"`
		// WorkingStyle：项目工作方式（R-481）：项目级长期协作规矩，仅用户可编辑；不传表示不修改，传空串清除，上限 1500 字
		WorkingStyle *string `json:"working_style,omitempty" doc:"项目工作方式（仅用户可编辑，上限 1500 字）；不传表示不修改"`
		// DevIdleEnabled：是否启用开发会话待命超时提醒（R-475 / D-6559）；不传表示不修改，默认开启
		DevIdleEnabled *bool `json:"dev_idle_enabled,omitempty" doc:"是否启用开发待命超时提醒（默认开启；关闭时不标待命超时也不发提醒，保留原自定义分钟数）"`
		// DevIdleAutoStop：待命超时后是否自动静默结束纸鸢开启的开发会话（R-687）；不传表示不修改，默认开启
		DevIdleAutoStop *bool `json:"dev_idle_auto_stop,omitempty" doc:"待命超时后是否自动结束纸鸢开启的开发会话（默认开启；仅作用于纸鸢开启的会话，不影响终端手动开启的会话）"`
		// DevIdleMinutes：开发会话待命超时（R-229）：待命超过这么多分钟、手上没有排给它的需求，就提示收尾、不再送订阅事件；不传表示不修改
		DevIdleMinutes *int `json:"dev_idle_minutes,omitempty" minimum:"5" maximum:"720" doc:"开发会话待命超时的分钟数（5～720，默认 30）"`
		// StallMinutes：进行中停滞（R-243）：进行中的需求这么久没动静、又没有会话在跑，就进「待处理」；不传表示不修改
		StallMinutes *int `json:"stall_minutes,omitempty" minimum:"30" maximum:"2880" doc:"进行中需求停滞的分钟数（30～2880，默认 120）"`
		// StartNudgeMinutes：指派后未开始处理（R-278）：送达后这么久没开始处理就再提醒接收方一次，再过同样时长进「待处理」；不传表示不修改
		StartNudgeMinutes *int `json:"start_nudge_minutes,omitempty" minimum:"2" maximum:"240" doc:"指派送达后未开始处理的提醒分钟数（2～240，默认 10）"`
		// StuckIdleMinutes：长时间空闲提醒（R-665）：会话空闲且未待命这么久就提醒主调度（主调度不在时提醒你）；不传表示不修改
		StuckIdleMinutes *int `json:"stuck_idle_minutes,omitempty" minimum:"5" maximum:"240" doc:"长时间空闲提醒的分钟数（5～240，默认 15）"`
		// IdleOfflineEnabled：是否启用空等下线（R-475 / D-6559）；不传表示不修改，默认开启
		IdleOfflineEnabled *bool `json:"idle_offline_enabled,omitempty" doc:"是否启用空等下线（默认开启；关闭时不累计空等也不自动下线，保留原自定义分钟数）"`
		// IdleOfflineMinutes：空等下线项目级覆盖（R-272、R-436）：不传表示不修改，0 表示清空覆盖、沿用全局按工具默认
		IdleOfflineMinutes *int `json:"idle_offline_minutes,omitempty" minimum:"0" maximum:"1440" doc:"空等下线时长项目级覆盖（分钟，60～1440；0 表示清空覆盖并沿用全局按工具默认，默认 240）"`
		// WaitMaxMinutes：已收口到全局设置 wait_max_by_tool（R-419），保留入参仅做向后兼容，不再生效
		WaitMaxMinutes *int `json:"wait_max_minutes,omitempty" doc:"已废弃（R-419）：单次待命时长已收口到全局设置 wait_max_by_tool，保留字段仅做向后兼容"`
		// DisableAutoStart：在本项目禁止自动开启会话（R-627 / D-11072 #3），只能单向收紧
		DisableAutoStart *bool `json:"disable_auto_start,omitempty" doc:"在本项目禁止自动开启会话（单向收紧，R-627）"`
		// AllowDirectStart：允许本项目的主调度与主助理直接开启会话（R-627 / D-11072 #4），默认关
		AllowDirectStart *bool `json:"allow_direct_start,omitempty" doc:"允许主调度与主助理直接开启会话（默认关，R-627）"`
		// DisableAutoCompact：在本项目禁止按申请压缩上下文（R-904），只能单向收紧
		DisableAutoCompact *bool `json:"disable_auto_compact,omitempty" doc:"在本项目禁止按申请压缩上下文（单向收紧，R-904）"`
	}
}

type decisionsOut struct {
	Body struct {
		Decisions []store.Decision `json:"decisions"`
		Rev       int64            `json:"rev" doc:"查询开始时的变更版本号：网页后续按 since_rev 拉取增量（R-536）"`
	}
}

type decisionChangesOut struct {
	Body store.DecisionDelta
}

type decisionOut struct {
	Body store.Decision
}

type answersIn struct {
	Body struct {
		Answers []struct {
			Ref        string   `json:"ref"`
			Answer     string   `json:"answer" doc:"答复；有要决策的点（points）时是附言，可空"`
			Files      []string `json:"files,omitempty" doc:"附件 ID（图片、录屏或任意文件）"`
			Choices    []int    `json:"choices,omitempty" doc:"逐点的选择（R-112）：与决策的 points 一一对应，填选项序号"`
			PointNotes []string `json:"point_notes,omitempty" doc:"逐点附言（R-433）：与决策的 points 一一对应，空串表示该点无附言"`
			Reject     bool     `json:"reject,omitempty" doc:"批准类的多点决策：拒绝（此时不要求逐点选择）"`
			Reason     string   `json:"reason,omitempty" doc:"可选的一句话理由（R-157）：没选推荐项时说为什么；会随答复送给提问的 Agent，并记在决策上"`
			Verdict     string `json:"verdict,omitempty" enum:"approved,rejected" doc:"批准类决策：用户点的是批准还是拒绝（R-239），存成字段，放行检查和界面只读它"`
			StartDevice string `json:"start_device,omitempty" doc:"推荐开会话或超限审批批准时，可选覆盖的目标设备 ID 或名称（R-627）"`
			StartTool   string `json:"start_tool,omitempty" doc:"推荐开会话或超限审批批准时，可选覆盖的工具（agy / codex / claude，R-627）"`
			PermOption  string `json:"perm_option,omitempty" doc:"越界操作授权请求审批时选中的 ACP 选项 ID（如 allow / allow_always / deny，R-639）"`
		} `json:"answers" minItems:"1"`
	}
}

type reqsOut struct {
	Body struct {
		Requirements []store.Requirement `json:"requirements"`
		Statuses     []string            `json:"statuses"`
		Rev          int64               `json:"rev" doc:"查询开始时的变更版本号：网页后续按 since_rev 拉取增量（R-536）"`
	}
}

type reqChangesOut struct {
	Body store.RequirementDelta
}

type reqOut struct {
	Body store.Requirement
}

// reqCreatedOut：Agent 新建需求后的需求，外加同名提示（R-128）。
type reqCreatedOut struct {
	Body struct {
		store.Requirement
		Notices []string `json:"notices,omitempty" doc:"同项目已有同名未关闭需求时的提示；仍照常新建"`
	}
}

// evidenceOut：附证据后的需求，外加表达块的解析提示（R-97）。
type evidenceOut struct {
	Body struct {
		store.Requirement
		EvidenceID    string   `json:"evidence_id,omitempty" doc:"这次交的证据编号（R-189），要作废它时用（evidence_void / ks req evidence void）"`
		BlockWarnings []string `json:"block_warnings,omitempty" doc:"没有保存的块及原因；证据本身已保存"`
		ImageHints    []string `json:"image_hints,omitempty" doc:"附图的提示（R-183）：没写标题、改动框写错被丢掉等；证据本身已保存"`
	}
}

// decisionRaisedOut：新决策，外加表达块的解析提示（R-97）。
type decisionRaisedOut struct {
	Body struct {
		store.Decision
		BlockWarnings []string `json:"block_warnings,omitempty" doc:"没有保存的块及原因；决策本身已提出"`
		AutoLinked    bool     `json:"auto_linked,omitempty" doc:"没带需求、会话只关联一条没完成的需求，纸鸢自动挂上了（R-241）"`
	}
}

// ReqFields 是 Web 与 agent 共用的需求可写字段（导出以便 Huma 展开嵌入字段）。
type ReqFields struct {
	ProjectID  string `json:"project_id,omitempty"`
	Title      string `json:"title" minLength:"1"`
	Detail     string `json:"detail,omitempty"`
	Status     string `json:"status,omitempty" enum:"draft,ready,in_progress,blocked,review,done,shelved"`
	Priority   string `json:"priority,omitempty" enum:"P0,P1,P2,P3"`
	Source     string `json:"source,omitempty"`
	Acceptance string `json:"acceptance,omitempty"`
	DocLink    string `json:"doc_link,omitempty"`
	Kind       string `json:"kind,omitempty" doc:"design = 设计类需求（标注，Agent 按需要交方案图）；feature = 普通；不传表示不修改"`
	// 搁置原因（R-157）：把状态改成 shelved 时可选填；类别与一句话都可以不填
	ShelveKind   string `json:"shelve_kind,omitempty" enum:"duplicate,changed,dropped,other" doc:"搁置原因的类别：重复 / 方向变了 / 不做了 / 其他；只在状态改为 shelved 时记录，可不填"`
	ShelveReason string `json:"shelve_reason,omitempty" doc:"搁置原因的一句话；只在状态改为 shelved 时记录，可不填"`
	// Files 是描述里的附图 ID；不传表示不修改，传空数组表示清空。
	Files []string `json:"files,omitempty"`
}

func (h *Hub) toReq(ctx context.Context, f ReqFields) (store.Requirement, error) {
	r := store.Requirement{ProjectID: f.ProjectID, Title: f.Title, Detail: f.Detail, Status: f.Status, Priority: f.Priority, Source: f.Source, Acceptance: f.Acceptance, DocLink: f.DocLink, Kind: f.Kind}
	if f.Files != nil {
		files, err := h.store.ResolveFiles(ctx, f.Files)
		if err != nil {
			return r, err
		}
		r.Files = files
	}
	return r, nil
}

// SettingsView 是返回给 Web 的配置，隐藏 API key。
type SettingsView struct {
	PublicURL     string             `json:"public_url"`
	AccelURL      string             `json:"accel_url" doc:"加速地址（R-369）：同一个 Hub 的另一条入口，空表示不用"`
	ShareURL      string             `json:"share_url" doc:"分享地址（R-622）：分享链接、讨论邀请、访客 AI 接口、外部事件接收默认用它；空表示用对外地址"`
	HubListenAddr string             `json:"hub_listen_addr,omitempty" doc:"本机 Hub 实际监听的地址（R-635，如 0.0.0.0:7310），供配置教程显示真实本机地址与端口"`
	HubPlatform   string             `json:"hub_platform,omitempty" doc:"运行 Hub 的设备系统（R-635，如 darwin / linux / windows），供配置教程自动识别并默认选中运行 Hub 的设备"`
	AccelUse      AccelUse           `json:"accel_use" doc:"加速地址的使用范围（R-554）：三条链路各一个开关，默认全开"`
	AI            AIFeatures         `json:"ai"`
	SummaryBase   string             `json:"summary_base_url"`
	SummaryModel  string             `json:"summary_model"`
	SummaryKeySet bool               `json:"summary_api_key_set"`
	NotifyDefault store.NotifyConfig `json:"notify_default"`
	NotifyEvents  []string           `json:"notify_events"`
	ImageMB       int                `json:"upload_image_mb" doc:"图片大小上限（MB）"`
	VideoMB       int                `json:"upload_video_mb" doc:"录屏大小上限（MB）"`
	FileMB        int                `json:"upload_file_mb" doc:"其它文件（图片、录屏以外）大小上限（MB）"`
	PrototypeMB   int                `json:"upload_prototype_mb" doc:"可交互原型包（zip）大小上限（MB，R-197）"`
	GLBMB         int                `json:"upload_glb_mb" doc:"资源库 GLB 模型大小上限（MB，R-351）"`
	DevRequestMin int                `json:"dev_request_minutes" doc:"PM 推荐开 Dev 会话的批准时限（分钟），到点没批视为拒绝"`
	CompactTokens      int                                    `json:"compact_tokens" doc:"建议压缩阈值（token）：会话上下文超过它时标「建议压缩」、圆环变红，到一半变黄（R-224、R-225）"`
	WaitMaxByTool      map[string]int                         `json:"wait_max_by_tool" doc:"按工具单独设置的单次待命时长（分钟，R-419）：claude（5～720，默认 55）、codex（5～1440，默认 480）、agy（5～1440，默认 480）"`
	IdleOfflineByTool   map[string]int                         `json:"idle_offline_by_tool" doc:"按工具设置的全局默认空等下线时长（分钟，R-436）：claude / codex / agy 均支持 60～1440，默认 240；项目可单独覆盖"`
	ContextRelayByTool  map[string]protocol.ContextRelayPolicy `json:"context_relay_by_tool" doc:"按 Harness 配置的 3 档上下文快满提醒阈值：键为 claude / codex / agy / dsh，满足 0 < warn < advise < limit"`
	TellCoalesceSeconds int                                    `json:"tell_coalesce_seconds" doc:"普通非 fyi 团队消息与系统自动通知的短窗口合并时长（秒，R-435）：0 表示立即唤醒不合并，默认 20，范围 0～120"`
}

type settingsIn struct {
	Body struct {
		PublicURL     string             `json:"public_url"`
		AccelURL      *string            `json:"accel_url,omitempty" doc:"加速地址（R-369），空字符串表示不用；不传表示不修改"`
		ShareURL      *string            `json:"share_url,omitempty" doc:"分享地址（R-622），空字符串表示不用；不传表示不修改"`
		AccelUse      *AccelUse          `json:"accel_use,omitempty" doc:"加速地址的使用范围（R-554），不传表示不修改"`
		AI            AIFeatures         `json:"ai"`
		SummaryBase   string             `json:"summary_base_url"`
		SummaryModel  string             `json:"summary_model"`
		SummaryKey    string             `json:"summary_api_key,omitempty" doc:"留空表示不修改"`
		NotifyDefault store.NotifyConfig `json:"notify_default"`
		ImageMB       int                `json:"upload_image_mb,omitempty" minimum:"0" maximum:"4096" doc:"图片大小上限（MB），0 或留空用默认 10"`
		VideoMB       int                `json:"upload_video_mb,omitempty" minimum:"0" maximum:"4096" doc:"录屏大小上限（MB），0 或留空用默认 50"`
		FileMB        int                `json:"upload_file_mb,omitempty" minimum:"0" maximum:"4096" doc:"其它文件大小上限（MB），0 或留空用默认 20"`
		PrototypeMB   int                `json:"upload_prototype_mb,omitempty" minimum:"0" maximum:"4096" doc:"可交互原型包（zip）大小上限（MB），0 或留空用默认 20"`
		GLBMB         int                `json:"upload_glb_mb,omitempty" minimum:"0" maximum:"4096" doc:"资源库 GLB 模型大小上限（MB），0 或留空用默认 50"`
		DevRequestMin int                `json:"dev_request_minutes,omitempty" minimum:"0" maximum:"1440" doc:"PM 推荐开 Dev 会话的批准时限（分钟），0 或留空用默认 30"`
		CompactTokens      int                                    `json:"compact_tokens,omitempty" minimum:"0" maximum:"2000000" doc:"建议压缩阈值（token），0 或留空用默认 30 万；最低 5 万"`
		WaitMaxByTool      map[string]int                         `json:"wait_max_by_tool,omitempty" doc:"按工具单独设置的单次待命时长（分钟，R-419）：0 或未填保持当前/默认；范围 claude 5～720、codex 5～1440、agy 5～1440"`
		IdleOfflineByTool   map[string]int                         `json:"idle_offline_by_tool,omitempty" doc:"按工具设置的全局默认空等下线时长（分钟，R-436）：0 或未填保持当前/默认；范围 claude / codex / agy 均为 60～1440"`
		ContextRelayByTool  map[string]protocol.ContextRelayPolicy `json:"context_relay_by_tool,omitempty" doc:"按 Harness 配置的 3 档上下文快满提醒阈值：不传保持当前，传值须满足 0 < warn < advise < limit"`
		TellCoalesceSeconds *int                                   `json:"tell_coalesce_seconds,omitempty" minimum:"0" maximum:"120" doc:"普通非 fyi 团队消息与系统自动通知的短窗口合并时长（秒，R-435）：不传保持当前，0 表示立即唤醒不合并，默认 20，范围 0～120"`
	}
}

type settingsOut struct {
	Body SettingsView
}

func (h *Hub) settingsView(ctx context.Context) (*settingsOut, error) {
	s, err := h.Settings(ctx)
	if err != nil {
		return nil, err
	}
	img, vid, file := s.Upload.bytes()
	return &settingsOut{Body: SettingsView{
		PublicURL: s.PublicURL, AccelURL: s.AccelURL, ShareURL: s.ShareURL, HubListenAddr: h.ListenAddr(), HubPlatform: h.HubPlatform(), AccelUse: s.AccelOff.use(), AI: s.AI, SummaryBase: s.Summary.BaseURL, SummaryModel: s.Summary.Model,
		SummaryKeySet: s.Summary.APIKey != "", NotifyDefault: s.NotifyDefault, NotifyEvents: notify.AllEvents,
		ImageMB: int(img >> 20), VideoMB: int(vid >> 20), FileMB: int(file >> 20), PrototypeMB: int(s.Upload.protoBytes() >> 20), GLBMB: int(s.Upload.glbBytes() >> 20), DevRequestMin: h.devRequestMinutes(ctx, 0), CompactTokens: s.compactTokens(),
		WaitMaxByTool: s.waitMaxByTool(), IdleOfflineByTool: s.idleOfflineByTool(), ContextRelayByTool: s.contextRelayByTool(), TellCoalesceSeconds: s.tellCoalesceSeconds(),
	}}, nil
}

func (h *Hub) registerWeb(api huma.API) {
	tag := func(t string) []string { return []string{t} }

	huma.Register(api, huma.Operation{OperationID: "change-password", Method: http.MethodPost, Path: "/api/password", Tags: tag("auth")},
		func(ctx context.Context, in *struct {
			Body struct {
				Old string `json:"old"`
				New string `json:"new" minLength:"8"`
			}
		}) (*loginOut, error) {
			if err := h.verifyPassword(ctx, in.Body.Old); err != nil {
				var se huma.StatusError
				if errors.As(err, &se) && se.GetStatus() == http.StatusTooManyRequests {
					return nil, err
				}
				return nil, huma.Error400BadRequest("原密码错误")
			}
			if err := h.SetPassword(ctx, in.Body.New); err != nil {
				return nil, err
			}
			return h.loginOK(ctx)
		})

	// 实例墙
	huma.Register(api, huma.Operation{OperationID: "list-sessions", Method: http.MethodGet, Path: "/api/sessions", Tags: tag("sessions")},
		func(ctx context.Context, in *struct {
			Background bool   `query:"background" doc:"为 true 时只列后台任务（桌面应用自己发起的，如 Codex 项目建议）；默认不含它们（R-179）"`
			ProjectID  string `query:"project_id"`
			ProjectIDs string `query:"project_ids"`
			SpaceID    string `query:"space_id"`
		}) (*sessionsOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			out := &sessionsOut{}
			out.Body.Rev = h.broker.Rev()
			if restricted && len(pids) == 0 {
				out.Body.Sessions = []store.Session{}
			} else {
				list, err := h.store.ListSessions(ctx, recentWindow, in.Background)
				if err != nil {
					return nil, err
				}
				if restricted {
					allow := toIDSet(pids)
					filtered := make([]store.Session, 0, len(list))
					for _, x := range list {
						if allow[x.ProjectID] {
							filtered = append(filtered, x)
						}
					}
					list = filtered
				}
				h.enrichSessionsKillInfo(ctx, list)
				h.enrichSessionsWorkspace(ctx, list)
				out.Body.Sessions = list
			}
			out.Body.Devices, err = h.store.ListDevices(ctx)
			h.fillAgyQuota(out.Body.Devices)
			h.fillDeviceAutoCounts(ctx, out.Body.Devices)
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "get-session", Method: http.MethodGet, Path: "/api/sessions/{key}", Tags: tag("sessions")},
		func(ctx context.Context, in *keyPath) (*sessionDetailOut, error) {
			out := &sessionDetailOut{}
			var err error
			if out.Body.Session, err = h.store.GetSession(ctx, in.Key); err != nil {
				return nil, apiErr(err)
			}
			h.enrichSessionKillInfo(ctx, &out.Body.Session)
			h.enrichSessionWorkspace(ctx, &out.Body.Session)
			if out.Body.Events, err = h.store.SessionEvents(ctx, in.Key, 50); err != nil {
				return nil, err
			}
			if out.Body.LastReply, err = h.store.GetLastReply(ctx, in.Key); err != nil {
				return nil, err
			}
			if out.Body.Handoffs, err = h.store.HandoffsOf(ctx, in.Key); err != nil {
				return nil, err
			}
			out.Body.Relays, err = h.sessionRelays(ctx, in.Key)
			return out, err
		})

	huma.Register(api, huma.Operation{OperationID: "mark-session-done", Method: http.MethodPost, Path: "/api/sessions/{key}/done", Tags: tag("sessions"), Summary: "手动标记 / 取消“已完成”（你再给它发消息时自动取消）"},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Done bool `json:"done"`
			}
		}) (*sessionDetailOut, error) {
			if err := h.store.SetSessionDone(ctx, in.Key, in.Body.Done); err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("sessions")
			out := &sessionDetailOut{}
			var err error
			out.Body.Session, err = h.store.GetSession(ctx, in.Key)
			if err == nil {
				h.enrichSessionKillInfo(ctx, &out.Body.Session)
			h.enrichSessionWorkspace(ctx, &out.Body.Session)
			}
			out.Body.Events = []protocol.Event{}
			return out, apiErr(err)
		})

	// 设备
	huma.Register(api, huma.Operation{OperationID: "list-devices", Method: http.MethodGet, Path: "/api/devices", Tags: tag("devices")},
		func(ctx context.Context, _ *empty) (*devicesOut, error) {
			out := &devicesOut{}
			var err error
			out.Body.Devices, err = h.store.ListDevices(ctx)
			h.fillAgyQuota(out.Body.Devices)
			h.fillDeviceAutoCounts(ctx, out.Body.Devices)
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "create-device", Method: http.MethodPost, Path: "/api/devices", Tags: tag("devices"), Summary: "新增设备并返回一次性显示的 token"},
		func(ctx context.Context, in *struct {
			Body struct {
				Name string `json:"name" minLength:"1" maxLength:"64"`
			}
		}) (*deviceCreated, error) {
			tok := NewDeviceToken()
			d, err := h.store.CreateDevice(ctx, strings.TrimSpace(in.Body.Name), HashToken(tok))
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("devices")
			out := &deviceCreated{}
			out.Body.Device, out.Body.Token = d, tok
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "revoke-device", Method: http.MethodPost, Path: "/api/devices/{id}/revoke", Tags: tag("devices")},
		func(ctx context.Context, in *idPath) (*okBody, error) {
			if err := h.store.RevokeDevice(ctx, in.ID); err != nil {
				return nil, apiErr(err)
			}
			h.mu.Lock()
			if c := h.conns[in.ID]; c != nil {
				c.cancel()
			}
			h.mu.Unlock()
			h.broker.publish("devices", "sessions")
			return ok(), nil
		})

	huma.Register(api, huma.Operation{OperationID: "update-device-route", Method: http.MethodPut, Path: "/api/devices/{id}/route", Tags: tag("devices"), Summary: "配置单台设备的主地址与加速地址（R-554）"},
		func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				MainURL   string `json:"main_url,omitempty" doc:"自定义主地址；留空表示跟随设备接入时的地址"`
				AccelMode string `json:"accel_mode,omitempty" enum:"follow,custom,off" doc:"加速地址模式：follow 跟随全局 / custom 自定义 / off 不使用"`
				AccelURL  string `json:"accel_url,omitempty" doc:"accel_mode 为 custom 时的自定义加速地址"`
			}
		}) (*okBody, error) {
			d, err := h.store.GetDevice(ctx, in.ID)
			if err != nil {
				return nil, apiErr(err)
			}
			if d.Revoked {
				return nil, huma.Error400BadRequest("设备已移除，无法修改线路设置")
			}
			if (d.Online || d.LastSeen != nil) && !d.SupportsRoute {
				return nil, huma.Error400BadRequest("设备版本较旧，不支持单独设置")
			}
			mainURL, err := normalizeMainURL(in.Body.MainURL)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			mode := strings.TrimSpace(in.Body.AccelMode)
			if mode == "" {
				mode = protocol.DeviceAccelFollow
			}
			var accelURL string
			switch mode {
			case protocol.DeviceAccelFollow, protocol.DeviceAccelOff:
			case protocol.DeviceAccelCustom:
				accelURL, err = normalizeAccelURL(in.Body.AccelURL)
				if err != nil {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				if accelURL == "" {
					return nil, huma.Error422UnprocessableEntity("自定义加速地址不能为空")
				}
			default:
				return nil, huma.Error422UnprocessableEntity("加速地址模式无效")
			}
			rc := protocol.DeviceRouteConfig{MainURL: mainURL, AccelMode: mode, AccelURL: accelURL}
			if err := h.store.SetDeviceRouteConfig(ctx, d.ID, rc); err != nil {
				return nil, apiErr(err)
			}
			if updated, err := h.store.GetDevice(ctx, d.ID); err == nil {
				if s, err := h.Settings(ctx); err == nil {
					cfg := h.deviceConfigFor(ctx, s, updated)
					h.mu.Lock()
					if c := h.conns[d.ID]; c != nil {
						c.send(protocol.Envelope{Type: protocol.MsgConfig, Config: &cfg})
					}
					h.mu.Unlock()
				}
			}
			h.broker.publish("devices")
			return ok(), nil
		})

	huma.Register(api, huma.Operation{OperationID: "delete-device", Method: http.MethodDelete, Path: "/api/devices/{id}", Tags: tag("devices"), Summary: "删除已吊销的设备（保留历史会话），名称可重新使用"},
		func(ctx context.Context, in *idPath) (*okBody, error) {
			if err := h.store.DeleteDevice(ctx, in.ID); err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("devices", "sessions")
			return ok(), nil
		})

	// 项目与工作空间
	huma.Register(api, huma.Operation{OperationID: "list-projects", Method: http.MethodGet, Path: "/api/projects", Tags: tag("projects")},
		func(ctx context.Context, _ *empty) (*projectsOut, error) {
			out := &projectsOut{}
			var err error
			if out.Body.Projects, err = h.store.ListProjects(ctx); err != nil {
				return nil, err
			}
			out.Body.Workspaces, err = h.store.ListWorkspaces(ctx)
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "update-project", Method: http.MethodPut, Path: "/api/projects/{id}", Tags: tag("projects")},
		func(ctx context.Context, in *projectIn) (*okBody, error) {
			cur, err := h.store.GetProject(ctx, in.ID)
			if err != nil {
				return nil, apiErr(err)
			}
			auto, hidden, pinned, release, commit := cur.AutoDispatch, cur.Hidden, cur.Pinned, cur.AgentRelease, cur.CommitOnAccept
			if in.Body.CommitOnAccept != nil {
				commit = *in.Body.CommitOnAccept
			}
			policy := cur.ModelPolicy
			if in.Body.ModelPolicy != nil {
				policy = *in.Body.ModelPolicy
			}
			workingStyle := cur.WorkingStyle
			if in.Body.WorkingStyle != nil {
				ws := strings.TrimSpace(*in.Body.WorkingStyle)
				if n := len([]rune(ws)); n > store.ProjectWorkingStyleMax {
					return nil, huma.Error400BadRequest(fmt.Sprintf("项目工作方式写了 %d 字，超过 %d 字上限", n, store.ProjectWorkingStyleMax))
				}
				workingStyle = ws
			}
			devIdleEnabled := cur.DevIdleEnabled
			if in.Body.DevIdleEnabled != nil {
				devIdleEnabled = *in.Body.DevIdleEnabled
			}
			devIdleAutoStop := cur.DevIdleAutoStop
			if in.Body.DevIdleAutoStop != nil {
				devIdleAutoStop = *in.Body.DevIdleAutoStop
			}
			idle := cur.DevIdleMinutes
			if in.Body.DevIdleMinutes != nil {
				idle = *in.Body.DevIdleMinutes
			}
			stall := cur.StallMinutes
			if in.Body.StallMinutes != nil {
				stall = *in.Body.StallMinutes
			}
			nudge := cur.StartNudgeMinutes
			if in.Body.StartNudgeMinutes != nil {
				nudge = *in.Body.StartNudgeMinutes
			}
			stuckIdle := cur.StuckIdleMinutes
			if in.Body.StuckIdleMinutes != nil {
				stuckIdle = *in.Body.StuckIdleMinutes
			}
			idleOfflineEnabled := cur.IdleOfflineEnabled
			if in.Body.IdleOfflineEnabled != nil {
				idleOfflineEnabled = *in.Body.IdleOfflineEnabled
			}
			offline, waitMax := cur.IdleOfflineMinutes, cur.WaitMaxMinutes
			if in.Body.IdleOfflineMinutes != nil {
				v := *in.Body.IdleOfflineMinutes
				if v != 0 && (v < protocol.IdleOfflineMin || v > protocol.IdleOfflineMax) {
					return nil, huma.Error400BadRequest(fmt.Sprintf("空等下线时长需在 %d～%d 分钟之间，或填 0 沿用全局按工具默认", protocol.IdleOfflineMin, protocol.IdleOfflineMax))
				}
				offline = v
			}
			if in.Body.WaitMaxMinutes != nil {
				waitMax = *in.Body.WaitMaxMinutes
			}
			if in.Body.AgentRelease != nil {
				release = *in.Body.AgentRelease
			}
			if in.Body.AutoDispatch != nil {
				auto = *in.Body.AutoDispatch
			}
			if in.Body.Hidden != nil {
				hidden = *in.Body.Hidden
			}
			if in.Body.Pinned != nil {
				pinned = *in.Body.Pinned
			}
			disableAutoStart, allowDirectStart, disableAutoCompact := cur.DisableAutoStart, cur.AllowDirectStart, cur.DisableAutoCompact
			if in.Body.DisableAutoStart != nil {
				disableAutoStart = *in.Body.DisableAutoStart
			}
			if in.Body.AllowDirectStart != nil {
				allowDirectStart = *in.Body.AllowDirectStart
			}
			if in.Body.DisableAutoCompact != nil {
				disableAutoCompact = *in.Body.DisableAutoCompact
			}
			err = h.store.UpdateProject(ctx, store.Project{ID: in.ID, Name: in.Body.Name, WorkspaceID: in.Body.WorkspaceID, DocRoot: in.Body.DocRoot, AutoDispatch: auto, Hidden: hidden, Pinned: pinned, AgentRelease: release, CommitOnAccept: commit, ModelPolicy: policy, WorkingStyle: workingStyle, DevIdleEnabled: devIdleEnabled, DevIdleAutoStop: devIdleAutoStop, DevIdleMinutes: idle, StallMinutes: stall, StuckIdleMinutes: stuckIdle, StartNudgeMinutes: nudge, IdleOfflineEnabled: idleOfflineEnabled, IdleOfflineMinutes: offline, WaitMaxMinutes: waitMax, DisableAutoStart: disableAutoStart, AllowDirectStart: allowDirectStart, DisableAutoCompact: disableAutoCompact})
			if err != nil {
				return nil, apiErr(err)
			}
			// R-475 / D-6559：关闭「开发待命超时」时立即清除本项目存量待命超时标记以恢复订阅；关闭「空等下线」时停止累计待命计时（已下线会话保持现状）
			if !devIdleEnabled {
				if cleared, err := h.store.ClearProjectIdle(ctx, in.ID); err != nil {
					h.log.Warn("清除项目待命超时标记失败", "err", err, "project", in.ID)
				} else {
					for _, k := range cleared {
						h.sessionChanged(k)
					}
				}
			}
			if !idleOfflineEnabled {
				if err := h.store.ResetProjectIdleWait(ctx, in.ID); err != nil {
					h.log.Warn("清除项目空等起点失败", "err", err, "project", in.ID)
				}
			}
			if now, err := h.store.GetProject(ctx, in.ID); err == nil {
				if cur.DisableAutoStart != now.DisableAutoStart {
					h.pushAllCodexQueueEligible(ctx)
				}
				if cur.DisableAutoCompact != now.DisableAutoCompact {
					h.pushAllCompactEligible(ctx)
				}
				for _, text := range projectSettingsChanges(cur, now) {
					h.onSettingsChanged(ctx, in.ID, text) // 用户改项目设置，订阅了 settings 的 主调度 / 主助理 被唤醒（R-171）
				}
			}
			h.broker.publish("projects", "sessions", "requirements")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "pin-project", Method: http.MethodPost, Path: "/api/projects/{id}/pin", Tags: tag("projects"), Summary: "置顶或取消置顶项目（R-510）"},
		func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				Pinned bool `json:"pinned"`
			}
		}) (*okBody, error) {
			if err := h.store.SetProjectPinned(ctx, in.ID, in.Body.Pinned); err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("projects")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "color-project", Method: http.MethodPost, Path: "/api/projects/{id}/color", Tags: tag("projects"), Summary: "设置项目印的颜色（R-535）"},
		func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				Color string `json:"color" doc:"色名（cinnabar、amber、slate、ink、violet、indigo、purple、jade、teal），空字符串表示恢复自动"`
			}
		}) (*okBody, error) {
			if err := h.store.SetProjectColor(ctx, in.ID, in.Body.Color); err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("projects")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "merge-project", Method: http.MethodPost, Path: "/api/projects/{id}/merge", Tags: tag("projects"), Summary: "把项目并入另一个项目"},
		func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				Into string `json:"into" minLength:"1" doc:"并入的目标项目 ID"`
			}
		}) (*okBody, error) {
			if err := h.store.MergeProject(ctx, in.ID, in.Body.Into); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return nil, apiErr(err)
				}
				return nil, huma.Error400BadRequest(err.Error())
			}
			h.broker.publish(
				"projects", "spaces", "sessions", "requirements", "decisions", "plans",
				"grants", "arrangements", "shares", "comms", "away", "morning",
				"assets", "hooks", "discussions", "alerts",
			)
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "create-workspace", Method: http.MethodPost, Path: "/api/workspaces", Tags: tag("projects")},
		func(ctx context.Context, in *workspaceIn) (*workspaceOut, error) {
			w, err := h.store.SaveWorkspace(ctx, store.Workspace{Name: in.Body.Name, Notify: in.Body.Notify})
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("projects")
			return &workspaceOut{Body: w}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "update-workspace", Method: http.MethodPut, Path: "/api/workspaces/{id}", Tags: tag("projects")},
		func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				Name   string             `json:"name" minLength:"1"`
				Notify store.NotifyConfig `json:"notify"`
			}
		}) (*workspaceOut, error) {
			w, err := h.store.SaveWorkspace(ctx, store.Workspace{ID: in.ID, Name: in.Body.Name, Notify: in.Body.Notify})
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("projects")
			return &workspaceOut{Body: w}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "delete-workspace", Method: http.MethodDelete, Path: "/api/workspaces/{id}", Tags: tag("projects")},
		func(ctx context.Context, in *idPath) (*okBody, error) {
			if err := h.store.DeleteWorkspace(ctx, in.ID); err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("projects")
			return ok(), nil
		})
	// passkey 管理（R-7）
	huma.Register(api, huma.Operation{OperationID: "list-passkeys", Method: http.MethodGet, Path: "/api/passkeys", Tags: tag("auth"), Summary: "已登记的 passkey"},
		func(ctx context.Context, _ *empty) (*struct {
			Body struct {
				Passkeys []store.Passkey `json:"passkeys"`
			}
		}, error) {
			out := &struct {
				Body struct {
					Passkeys []store.Passkey `json:"passkeys"`
				}
			}{}
			var err error
			out.Body.Passkeys, err = h.store.ListPasskeys(ctx)
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "update-passkey", Method: http.MethodPut, Path: "/api/passkeys/{id}", Tags: tag("auth"), Summary: "重命名 passkey"},
		func(ctx context.Context, in *struct {
			ID   string `path:"id"`
			Body struct {
				Name string `json:"name" minLength:"1"`
			}
		}) (*okBody, error) {
			if err := h.store.RenamePasskey(ctx, in.ID, in.Body.Name); err != nil {
				return nil, err
			}
			h.broker.publish("settings")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "delete-passkey", Method: http.MethodDelete, Path: "/api/passkeys/{id}", Tags: tag("auth"), Summary: "删除 passkey"},
		func(ctx context.Context, in *struct {
			ID string `path:"id"`
		}) (*okBody, error) {
			if err := h.store.DeletePasskey(ctx, in.ID); err != nil {
				return nil, err
			}
			h.broker.publish("settings")
			return ok(), nil
		})
	// 系统推送（R-49）
	huma.Register(api, huma.Operation{OperationID: "get-push", Method: http.MethodGet, Path: "/api/push", Tags: tag("projects"), Summary: "系统推送的公钥与已订阅的设备"},
		func(ctx context.Context, _ *empty) (*struct {
			Body struct {
				PublicKey string          `json:"public_key"`
				Subs      []store.PushSub `json:"subs"`
			}
		}, error) {
			out := &struct {
				Body struct {
					PublicKey string          `json:"public_key"`
					Subs      []store.PushSub `json:"subs"`
				}
			}{}
			var err error
			if out.Body.PublicKey, _, err = h.vapidKeys(ctx); err != nil {
				return nil, err
			}
			out.Body.Subs, err = h.store.ListPushSubs(ctx)
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "subscribe-push", Method: http.MethodPost, Path: "/api/push/subscribe", Tags: tag("projects"), Summary: "在这台设备上开启系统推送"},
		func(ctx context.Context, in *struct {
			Origin string `header:"Origin"`
			Body   struct {
				Endpoint string `json:"endpoint" minLength:"1"`
				P256dh   string `json:"p256dh" minLength:"1"`
				Auth     string `json:"auth" minLength:"1"`
				Name     string `json:"name,omitempty"`
			}
		}) (*struct{ Body store.PushSub }, error) {
			if !strings.HasPrefix(in.Body.Endpoint, "https://") {
				return nil, huma.Error400BadRequest("推送地址无效")
			}
			p, err := h.store.SavePushSub(ctx, store.PushSub{Endpoint: in.Body.Endpoint, P256dh: in.Body.P256dh, Auth: in.Body.Auth, Name: in.Body.Name, Origin: in.Origin})
			if err != nil {
				return nil, err
			}
			h.broker.publish("settings")
			return &struct{ Body store.PushSub }{p}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "delete-push", Method: http.MethodPost, Path: "/api/push/unsubscribe", Tags: tag("projects"), Summary: "关闭某台设备的系统推送（按 ID 或推送地址）"},
		func(ctx context.Context, in *struct {
			Body struct {
				Ref string `json:"ref" minLength:"1"`
			}
		}) (*okBody, error) {
			if err := h.store.DeletePushSub(ctx, in.Body.Ref); err != nil {
				return nil, err
			}
			h.broker.publish("settings")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "test-push", Method: http.MethodPost, Path: "/api/push/test", Tags: tag("projects"), Summary: "给某台设备发一条测试推送"},
		func(ctx context.Context, in *struct {
			Body struct {
				Ref string `json:"ref" minLength:"1"`
			}
		}) (*struct {
			Body struct {
				Sent int `json:"sent"`
			}
		}, error) {
			n, err := h.sendPush(ctx, notify.Message{Event: "test", Title: pushTestTitle, Body: pushTestBody}, "/settings?tab=notify", in.Body.Ref)
			if err != nil {
				return nil, huma.Error502BadGateway("推送服务拒绝了这条推送：" + err.Error())
			}
			if n == 0 {
				return nil, huma.Error400BadRequest("没有送出：这台设备的订阅可能已失效，请关闭后重新开启")
			}
			out := &struct {
				Body struct {
					Sent int `json:"sent"`
				}
			}{}
			out.Body.Sent = n
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "active-push-tags", Method: http.MethodGet, Path: "/api/push/active", Tags: tag("projects"), Summary: "当前仍未处理的系统推送条目标签（供 PWA 打开时清理已处理通知，R-647）"},
		func(ctx context.Context, _ *struct{}) (*struct {
			Body struct {
				Tags []string `json:"tags"`
			}
		}, error) {
			tags, err := h.activePushTags(ctx)
			if err != nil {
				return nil, err
			}
			out := &struct {
				Body struct {
					Tags []string `json:"tags"`
				}
			}{}
			out.Body.Tags = tags
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "test-notify", Method: http.MethodPost, Path: "/api/notify/test", Tags: tag("projects"), Summary: "向指定渠道配置发送测试通知"},
		func(ctx context.Context, in *struct {
			Body store.NotifyConfig
		}) (*okBody, error) {
			if !notify.HasChannel(in.Body) {
				return nil, huma.Error400BadRequest("未配置任何渠道")
			}
			if err := notify.Send(ctx, in.Body, notify.Message{Title: notifyTestTitle, Body: notifyTestBody, Group: "kitestring"}); err != nil {
				return nil, huma.Error502BadGateway(err.Error())
			}
			return ok(), nil
		})

	// 决策收件箱
	huma.Register(api, huma.Operation{OperationID: "list-decisions", Method: http.MethodGet, Path: "/api/decisions", Tags: tag("decisions")},
		func(ctx context.Context, in *struct {
			Status     []string `query:"status" enum:"pending,answered,delivered,closed"`
			ProjectID  string   `query:"project_id"`
			ProjectIDs string   `query:"project_ids"`
			SpaceID    string   `query:"space_id"`
		}) (*decisionsOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			out := &decisionsOut{}
			rev, err := h.store.ChangeRev(ctx)
			if err != nil {
				return nil, err
			}
			out.Body.Rev = rev
			if restricted && len(pids) == 0 {
				out.Body.Decisions = []store.Decision{}
				return out, nil
			}
			list, err := h.store.ListDecisions(ctx, in.Status, 500)
			if err != nil {
				return nil, err
			}
			if restricted {
				allow := toIDSet(pids)
				filtered := make([]store.Decision, 0, len(list))
				for _, x := range list {
					if allow[x.ProjectID] {
						filtered = append(filtered, x)
					}
				}
				list = filtered
			}
			out.Body.Decisions = list
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "list-decision-changes", Method: http.MethodGet, Path: "/api/decisions/changes", Tags: tag("decisions"), Summary: "按 since_rev 增量拉取决策变更（R-536）"},
		func(ctx context.Context, in *struct {
			SinceRev   int64    `query:"since_rev" doc:"上次列表或增量返回的 rev"`
			Status     []string `query:"status" enum:"pending,answered,delivered,closed"`
			ProjectID  string   `query:"project_id"`
			ProjectIDs string   `query:"project_ids"`
			SpaceID    string   `query:"space_id"`
		}) (*decisionChangesOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			if restricted && len(pids) == 0 {
				rev, err := h.store.ChangeRev(ctx)
				if err != nil {
					return nil, err
				}
				return &decisionChangesOut{Body: store.DecisionDelta{Rev: rev, Items: []store.Decision{}, Deleted: []string{}}}, nil
			}
			delta, err := h.store.DecisionChanges(ctx, in.SinceRev, in.Status, pids)
			return &decisionChangesOut{Body: delta}, err
		})
	huma.Register(api, huma.Operation{OperationID: "get-decision", Method: http.MethodGet, Path: "/api/decisions/{ref}", Tags: tag("decisions"), Summary: "查询单条决策详情（不受最近 500 条列表上限限制，R-432）"},
		func(ctx context.Context, in *refPath) (*decisionOut, error) {
			d, err := h.store.GetDecision(ctx, in.Ref)
			return &decisionOut{Body: d}, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "answer-decisions", Method: http.MethodPost, Path: "/api/decisions/answers", Tags: tag("decisions"), Summary: "批量作答"},
		func(ctx context.Context, in *answersIn) (*decisionsOut, error) {
			out := &decisionsOut{}
			out.Body.Decisions = []store.Decision{}
			devices := map[string]bool{}
			for _, a := range in.Body.Answers {
				files, err := h.store.ResolveFiles(ctx, a.Files)
				if err != nil {
					return nil, err
				}
				answer, choices, pointNotes := a.Answer, []int(nil), []string(nil)
				d0, err := h.store.GetDecision(ctx, a.Ref)
				if err != nil {
					return nil, apiErr(err)
				}
				// 凭据申请（R-295）：只能在抽屉里填值后保存授权，这里只接受拒绝
				if err := checkSecretAnswer(d0, a.Answer, a.Verdict, a.Reject); err != nil {
					return nil, err
				}
				// 改状态申请（R-188）：需求状态在批准前已被改动 → 这条申请作废，不再记答复
				if vd, voided, err := h.checkStatusRequest(ctx, d0); err != nil {
					return nil, err
				} else if voided {
					out.Body.Decisions = append(out.Body.Decisions, vd)
					continue
				}
				// 改项目工作方式申请（R-493）：项目工作方式在批准前已被改动 → 这条申请作废，不再记答复
				if vd, voided, err := h.checkWorkingStyleRequest(ctx, d0); err != nil {
					return nil, err
				} else if voided {
					out.Body.Decisions = append(out.Body.Decisions, vd)
					continue
				}
				if len(a.Choices) > 0 || a.Reject {
					// 多点决策：hub 把逐点的选择与逐点附言拼成答复，注入给 Agent 的内容不依赖网页怎么写
					if len(d0.Points) > 0 {
						if answer, err = pointsAnswer(d0, a.Choices, a.PointNotes, a.Answer, a.Reject); err != nil {
							return nil, huma.Error400BadRequest(err.Error())
						}
						if !a.Reject {
							choices = a.Choices
							pointNotes = a.PointNotes
						}
					}
				}
				if err := checkFieldLimits("决策答复", fieldLimit{
					name: "偏离推荐理由（reason）", val: a.Reason, max: store.ReasonMax,
					how: fmt.Sprintf("请精简到 %d 字以内", store.ReasonMax),
				}); err != nil {
					return nil, err
				}
				d, err := h.store.AnswerDecisionPoints(ctx, a.Ref, answer, files, choices, pointNotes, a.Reason, answerVerdict(a.Verdict, a.Reject))
				if err != nil {
					return nil, apiErr(err)
				}
				if (d.RequestKind == store.RequestDevs || d.RequestKind == store.RequestSessionStart) && (strings.TrimSpace(a.StartDevice) != "" || strings.TrimSpace(a.StartTool) != "") {
					meta := store.StartSessionMeta{}
					if d.StartMeta != nil {
						meta = *d.StartMeta
					}
					if devRef := strings.TrimSpace(a.StartDevice); devRef != "" {
						if dev, derr := h.resolveTargetDevice(ctx, d.ProjectID, d.ProjectName, devRef); derr == nil {
							meta.DeviceID = dev.ID
							meta.DeviceName = dev.Name
						} else {
							meta.DeviceName = devRef
						}
					}
					if tl := strings.ToLower(strings.TrimSpace(a.StartTool)); tl != "" {
						meta.Tool = tl
					}
					d.StartMeta = &meta
					_ = h.store.UpdateDecisionStartMeta(ctx, d.ID, &meta)
				}
				// 离开期间你在哪台设备上答的（R-210）
				h.awayUser(ctx, "answer", d.ProjectID, d.Code, d.Question, brief(approvalText(d), 80))
				h.onRequestAnswered(ctx, d)                              // 批准开 Dev 会话 → 推送接入语（R-169）
				h.applyStatusRequest(ctx, d)                             // 批准改状态申请 → 纸鸢改状态（R-188）
				h.applyWorkingStyleRequest(ctx, d)                       // 批准改项目工作方式申请 → 纸鸢写入决策所属项目（R-493）
				h.applyAssetBaseline(ctx, d)                             // 申请标为已在用：批准 → 整批通过，拒绝 → 普通待审（R-393）
				h.afterSecretRequest(ctx, d, answerNote(d.Answer, "拒绝")) // 拒绝凭据申请 → 没填过值的凭据删除（R-295）
				h.applyHookCreate(ctx, d)                                // 批准开通外部事件接收地址 → 生成地址与凭据（R-507）
				h.applyHookRule(ctx, d)                                  // 批准 / 拒绝外部事件唤醒规则（R-507）
				h.applyDiscussRequest(ctx, d)                            // 批准分享申请（按申请原样）/ 拒绝（R-556）
				h.applyShareScopeRequest(ctx, d)                         // 批准申请修改分享范围（按申请原样，R-621）
				h.applyToolPermRequest(ctx, d, a.PermOption)             // 越界操作授权请求批准/拒绝回传给 agy acp（R-639）
				h.watchDecisionAnswered(ctx, d, "")                      // 关联决策被作答，告诉订阅了这条需求的会话（R-249 P4）
				out.Body.Decisions = append(out.Body.Decisions, d)
				if x, err := h.store.GetSession(ctx, d.SessionKey); err == nil {
					devices[x.DeviceID] = true
				}
			}
			for id := range devices {
				h.pushDecisions(ctx, id)
			}
			woke := map[string]bool{}
			for _, d := range out.Body.Decisions {
				if d.SessionKey != "" && d.Status == store.DecAnswered && !(store.QuietKind(d.Kind) && d.FYI) && !woke[d.SessionKey] {
					woke[d.SessionKey] = true
					h.maybeWakeCodexQueue(ctx, d.SessionKey)
				}
			}
			if len(out.Body.Decisions) > 0 {
				byProj := map[string][]string{}
				permByProj := map[string][]string{}
				for _, d := range out.Body.Decisions {
					if d.Kind == store.KindDecision && d.Code != "" {
						byProj[d.ProjectID] = append(byProj[d.ProjectID], pushTagDecision(d.Code))
						if d.RequestKind == store.RequestToolPermission && d.SessionKey != "" {
							permByProj[d.ProjectID] = append(permByProj[d.ProjectID], pushTagSession(d.SessionKey, notify.EventWaitingApproval))
						}
					}
				}
				for pid, tags := range byProj {
					h.dismissPush(pid, notify.EventDecisionRaised, tags...)
				}
				for pid, tags := range permByProj {
					h.dismissPush(pid, notify.EventWaitingApproval, tags...)
				}
			}
			h.broker.publish("decisions", "sessions", "requirements")
			return out, nil
		})
	decisionAction := func(id, path string, fn func(ctx context.Context, ref string, body map[string]string) (store.Decision, error)) {
		huma.Register(api, huma.Operation{OperationID: id, Method: http.MethodPost, Path: "/api/decisions/{ref}/" + path, Tags: tag("decisions")},
			func(ctx context.Context, in *struct {
				Ref  string `path:"ref"`
				Body map[string]string
			}) (*decisionOut, error) {
				d, err := fn(ctx, in.Ref, in.Body)
				if err != nil {
					return nil, apiErr(err)
				}
				h.decisionsChanged(ctx, d)
				return &decisionOut{Body: d}, nil
			})
	}
	decisionAction("reassign-decision", "reassign", func(ctx context.Context, ref string, b map[string]string) (store.Decision, error) {
		if _, err := h.store.GetSession(ctx, b["session_key"]); err != nil {
			return store.Decision{}, errors.New("目标会话不存在")
		}
		prev, err := h.store.GetDecision(ctx, ref)
		if err != nil {
			return prev, err
		}
		d, err := h.store.ReassignDecision(ctx, ref, b["session_key"])
		if err == nil && prev.SessionKey != "" {
			if x, err := h.store.GetSession(ctx, prev.SessionKey); err == nil {
				h.pushDecisions(ctx, x.DeviceID) // 从原设备的缓存中撤下
			}
		}
		return d, err
	})
	decisionAction("resend-decision", "resend", func(ctx context.Context, ref string, _ map[string]string) (store.Decision, error) {
		return h.store.ResendDecision(ctx, ref)
	})
	decisionAction("close-decision", "close", func(ctx context.Context, ref string, b map[string]string) (store.Decision, error) {
		d, err := h.store.CloseDecision(ctx, ref, b["reason"], b["replaced_by"])
		if err == nil {
			h.afterSecretRequest(ctx, d, "")              // 关闭凭据申请：没填过值的凭据随之删除（R-295）
			h.afterHookCreateClose(ctx, d)                // 关闭接收地址开通申请 → 删除未批准记录（R-507）
			h.afterHookRuleClose(ctx, d)                  // 关闭唤醒规则审批 → 标为已拒绝（R-507）
			h.afterDiscussRequestClose(ctx, d)            // 关闭分享申请 → 删除待批准的讨论（R-556）
		}
		return d, err
	})

	// 需求看板
	huma.Register(api, huma.Operation{OperationID: "list-requirements", Method: http.MethodGet, Path: "/api/requirements", Tags: tag("requirements")},
		func(ctx context.Context, in *struct {
			ProjectID  string   `query:"project_id"`
			ProjectIDs string   `query:"project_ids"`
			SpaceID    string   `query:"space_id"`
			Status     []string `query:"status"`
		}) (*reqsOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			out := &reqsOut{}
			out.Body.Statuses = store.ReqStatuses
			rev, err := h.store.ChangeRev(ctx)
			if err != nil {
				return nil, err
			}
			out.Body.Rev = rev
			if restricted && len(pids) == 0 {
				out.Body.Requirements = []store.Requirement{}
				return out, nil
			}
			out.Body.Requirements, err = h.store.ListRequirementsIn(ctx, pids, in.Status)
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "list-requirement-changes", Method: http.MethodGet, Path: "/api/requirements/changes", Tags: tag("requirements"), Summary: "按 since_rev 增量拉取需求变更（R-536）"},
		func(ctx context.Context, in *struct {
			SinceRev   int64    `query:"since_rev" doc:"上次列表或增量返回的 rev"`
			ProjectID  string   `query:"project_id"`
			ProjectIDs string   `query:"project_ids"`
			SpaceID    string   `query:"space_id"`
			Status     []string `query:"status"`
		}) (*reqChangesOut, error) {
			pids, restricted, err := h.resolveScopeProjects(ctx, in.ProjectID, in.ProjectIDs, in.SpaceID)
			if err != nil {
				return nil, err
			}
			if restricted && len(pids) == 0 {
				rev, err := h.store.ChangeRev(ctx)
				if err != nil {
					return nil, err
				}
				return &reqChangesOut{Body: store.RequirementDelta{Rev: rev, Items: []store.Requirement{}, Deleted: []string{}}}, nil
			}
			delta, err := h.store.RequirementChanges(ctx, in.SinceRev, pids, in.Status)
			return &reqChangesOut{Body: delta}, err
		})
	huma.Register(api, huma.Operation{OperationID: "create-requirement", Method: http.MethodPost, Path: "/api/requirements", Tags: tag("requirements")},
		func(ctx context.Context, in *struct{ Body ReqFields }) (*reqOut, error) {
			r, err := h.toReq(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			r.CreatedBy = "user"
			r, err = h.store.CreateRequirement(ctx, r)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("requirements")
			h.kick(ctx, r.ID) // 项目有 PM 时，新建的待开始需求排给它（R-85）
			return &reqOut{Body: r}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "get-requirement", Method: http.MethodGet, Path: "/api/requirements/{ref}", Tags: tag("requirements")},
		func(ctx context.Context, in *refPath) (*reqOut, error) {
			r, err := h.store.GetRequirement(ctx, in.Ref)
			return &reqOut{Body: r}, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "update-requirement", Method: http.MethodPut, Path: "/api/requirements/{ref}", Tags: tag("requirements")},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body ReqFields
		}) (*reqOut, error) {
			cur, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			r, err := h.toReq(ctx, in.Body)
			if err != nil {
				return nil, err
			}
			r.ID = cur.ID
			uctx := ctx
			if r.Status == store.ReqShelved {
				if err := checkFieldLimits("搁置需求", fieldLimit{
					name: "搁置原因（shelve_reason）", val: in.Body.ShelveReason, max: store.ReasonMax,
					how: fmt.Sprintf("请精简到 %d 字以内，更多说明写进需求留言", store.ReasonMax),
				}); err != nil {
					return nil, err
				}
				uctx = store.WithActor(ctx, store.Actor{ReasonKind: in.Body.ShelveKind, Reason: in.Body.ShelveReason})
			}
			if r.Status == store.ReqDraft && cur.Status != store.ReqDraft && cur.Release != nil {
				uctx = store.WithActor(ctx, store.Actor{Via: "withdraw", Ref: cur.Release.Code})
			}
			r, err = h.store.UpdateRequirement(uctx, r)
			if err != nil {
				return nil, apiErr(err)
			}
			h.reopenStage(ctx, cur, r.Status)
			if r.Status == store.ReqDraft && cur.Status != store.ReqDraft {
				h.withdrawRelease(ctx, cur, "", "") // 你把放行过的需求改回草稿 = 撤回放行（R-166）
				if cur.Release != nil {
					_, _ = h.store.ReopenDraftNotice(ctx, cur.ID) // 会话记的草稿回到「待处理」（R-668）
				}
			}
			if cur.Status == store.ReqDraft && r.Status != store.ReqDraft {
				h.clearDraftNotice(ctx, cur) // 你放行或搁置了会话记的草稿（R-668）；只改内容不算
			}
			h.broker.publish("requirements", "sessions", "plans")
			h.kick(ctx, r.ID)
			if r.Status != cur.Status {
				if cur.Status == store.ReqReview {
					h.dismissPush(r.ProjectID, notify.EventRequirementReview, pushTagRequirement(r.Code))
				}
				if cur.NoOwnerOverdueAt != nil && r.Status != store.ReqInProgress {
					h.dismissPush(r.ProjectID, notify.EventProgressBlocked, pushTagNoOwner(r.Code))
				}
				if cur.OfferOverdueAt != nil && r.Status != store.ReqReady {
					h.dismissPush(r.ProjectID, notify.EventProgressBlocked, pushTagUnstarted(r.Code))
				}
				if cur.Status == store.ReqInProgress || r.Status == store.ReqInProgress {
					h.syncPMIdleWait(ctx, r.ProjectID, time.Now())
				}
				h.refreshDelivered(ctx, r)
				var told []string
				if r.Status == store.ReqDraft && cur.Release != nil {
					told = withdrawTold(cur) // 撤回放行时已经告诉过在做的会话，不重复送
				}
				h.onUserStatusChanged(ctx, cur, r, told...) // 指派的 PM、关联会话和订阅者知道用户改了状态（R-171）
			}
			// 用户在网页上改了内容（R-249 P4）：改验收标准要动手，改标题 / 描述只告知
			var changed []string
			for _, f := range [][3]string{{"标题", cur.Title, r.Title}, {"描述", cur.Detail, r.Detail}, {"验收标准", cur.Acceptance, r.Acceptance}} {
				if f[1] != f[2] {
					changed = append(changed, f[0])
				}
			}
			if len(changed) > 0 {
				ev := evDetail
				if cur.Acceptance != r.Acceptance {
					ev = evAcceptance
				}
				h.reqEvent(ctx, r, ev, "", "改了"+strings.Join(changed, "、"))
			}
			return &reqOut{Body: r}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "delete-requirement", Method: http.MethodDelete, Path: "/api/requirements/{ref}", Tags: tag("requirements")},
		func(ctx context.Context, in *refPath) (*okBody, error) {
			cur, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			if err := h.store.DeleteRequirement(ctx, cur.ID); err != nil {
				return nil, apiErr(err)
			}
			if cur.Status == store.ReqReview {
				h.dismissPush(cur.ProjectID, notify.EventRequirementReview, pushTagRequirement(cur.Code))
			}
			if cur.NoOwnerOverdueAt != nil {
				h.dismissPush(cur.ProjectID, notify.EventProgressBlocked, pushTagNoOwner(cur.Code))
			}
			if cur.OfferOverdueAt != nil {
				h.dismissPush(cur.ProjectID, notify.EventProgressBlocked, pushTagUnstarted(cur.Code))
			}
			if cur.Status == store.ReqInProgress {
				h.syncPMIdleWait(ctx, cur.ProjectID, time.Now())
			}
			h.broker.publish("requirements", "sessions")
			return ok(), nil
		})
	huma.Register(api, huma.Operation{OperationID: "link-requirement", Method: http.MethodPost, Path: "/api/requirements/{ref}/links", Tags: tag("requirements"), Summary: "手动关联会话（D5）"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				SessionKey string `json:"session_key"`
				Unlink     bool   `json:"unlink,omitempty"`
			}
		}) (*reqOut, error) {
			r, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			if in.Body.Unlink {
				err = h.store.UnlinkSession(ctx, r.ID, in.Body.SessionKey)
			} else {
				err = h.store.LinkSession(ctx, r.ID, in.Body.SessionKey)
			}
			if err != nil {
				return nil, apiErr(err)
			}
			if r.Status == store.ReqInProgress {
				if !in.Body.Unlink {
					h.clearNoOwnerOnLink(ctx, r.ID, in.Body.SessionKey)
				}
				h.syncPMIdleWait(ctx, r.ProjectID, time.Now())
			}
			h.broker.publish("requirements", "sessions")
			if !in.Body.Unlink {
				h.kick(ctx, r.ID) // 待开始的需求关联到空闲会话：马上送过去
			}
			r, err = h.store.GetRequirement(ctx, r.ID)
			return &reqOut{Body: r}, apiErr(err)
		})

	// 设置
	h.registerStorage(api)
	huma.Register(api, huma.Operation{OperationID: "get-settings", Method: http.MethodGet, Path: "/api/settings", Tags: tag("settings")},
		func(ctx context.Context, _ *empty) (*settingsOut, error) { return h.settingsView(ctx) })
	huma.Register(api, huma.Operation{OperationID: "update-settings", Method: http.MethodPut, Path: "/api/settings", Tags: tag("settings")},
		func(ctx context.Context, in *settingsIn) (*settingsOut, error) {
			ls, err := h.loadSettings(ctx)
			if err != nil {
				return nil, err
			}
			cur := ls.settings
			b := in.Body
			cur.PublicURL = strings.TrimSuffix(strings.TrimSpace(b.PublicURL), "/")
			if b.AccelURL != nil {
				a, err := normalizeAccelURL(*b.AccelURL)
				if err != nil {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				cur.AccelURL = a
			}
			if b.ShareURL != nil {
				a, err := normalizeShareURL(*b.ShareURL)
				if err != nil {
					return nil, huma.Error422UnprocessableEntity(err.Error())
				}
				cur.ShareURL = a
			}
			if b.AccelUse != nil {
				cur.AccelOff = b.AccelUse.off()
			}
			cur.AI = b.AI
			cur.Summary.BaseURL = strings.TrimSpace(b.SummaryBase)
			cur.Summary.Model = strings.TrimSpace(b.SummaryModel)
			preserveRaw := ""
			if key := strings.TrimSpace(b.SummaryKey); key != "" {
				cur.Summary.APIKey = key
			} else if ls.status == summaryKeyUnreadable {
				preserveRaw = ls.rawKey
			}
			cur.NotifyDefault = b.NotifyDefault
			cur.Upload = UploadLimits{ImageMB: b.ImageMB, VideoMB: b.VideoMB, FileMB: b.FileMB, PrototypeMB: b.PrototypeMB, GLBMB: b.GLBMB}
			cur.DevRequestMinutes = b.DevRequestMin
			cur.CompactTokens = b.CompactTokens
			waitMax, err := mergeWaitMaxByTool(cur.WaitMaxByTool, b.WaitMaxByTool)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			cur.WaitMaxByTool = waitMax
			idleOffline, err := mergeIdleOfflineByTool(cur.IdleOfflineByTool, b.IdleOfflineByTool)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			cur.IdleOfflineByTool = idleOffline
			ctxRelay, err := mergeContextRelayByTool(cur.ContextRelayByTool, b.ContextRelayByTool)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			cur.ContextRelayByTool = ctxRelay
			if b.TellCoalesceSeconds != nil {
				v := *b.TellCoalesceSeconds
				if v < 0 || v > maxTellCoalesceSeconds {
					return nil, huma.Error400BadRequest(fmt.Sprintf("tell_coalesce_seconds 需在 0～%d 秒之间", maxTellCoalesceSeconds))
				}
				cur.TellCoalesceSeconds = &v
			}
			if err := h.saveSettings(ctx, cur, preserveRaw); err != nil {
				return nil, err
			}
			return h.settingsView(ctx)
		})
	huma.Register(api, huma.Operation{OperationID: "recap", Method: http.MethodPost, Path: "/api/recap", Tags: tag("ai"), Summary: "生成一段时间内的进展回顾"},
		func(ctx context.Context, in *recapIn) (*recapOut, error) {
			if !in.Body.To.After(in.Body.From) {
				return nil, huma.Error400BadRequest("时间范围无效")
			}
			text, err := h.Recap(ctx, in.Body.From, in.Body.To)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity(err.Error())
			}
			out := &recapOut{}
			out.Body.Markdown, out.Body.From, out.Body.To = text, in.Body.From, in.Body.To
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "test-summary", Method: http.MethodPost, Path: "/api/settings/test-summary", Tags: tag("settings"),
		Summary: "用一段固定的示例对话调用摘要模型，验证配置是否可用"},
		func(ctx context.Context, _ *empty) (*summaryTestOut, error) {
			ls, err := h.loadSettings(ctx)
			if err != nil {
				return nil, err
			}
			if ls.status == summaryKeyUnreadable {
				return nil, huma.Error422UnprocessableEntity("摘要模型 API Key 无法解密：主密钥文件缺失或已更换，请在设置页重新填写并保存")
			}
			s := ls.settings
			out := &summaryTestOut{}
			out.Body.SamplePrompt = summarySamplePrompt
			out.Body.SampleReply = summarySampleReply
			start := time.Now()
			text, err := summary.Generate(h.aiCtx(ctx, aiTest), s.Summary, summarySamplePrompt, summarySampleReply)
			out.Body.LatencyMS = time.Since(start).Milliseconds()
			if err != nil {
				return nil, huma.Error502BadGateway(h.redactText(err.Error(), nil))
			}
			out.Body.Summary = text
			return out, nil
		})
}

type recapIn struct {
	Body struct {
		From time.Time `json:"from"`
		To   time.Time `json:"to"`
	}
}

type recapOut struct {
	Body struct {
		Markdown string    `json:"markdown"`
		From     time.Time `json:"from"`
		To       time.Time `json:"to"`
	}
}

const (
	summarySamplePrompt = "给登录页加上“记住我”功能"
	summarySampleReply  = "已在登录表单增加“记住我”复选框，勾选后会话有效期延长到 30 天，并补充了单元测试，全部通过。"
)

type summaryTestOut struct {
	Body struct {
		SamplePrompt string `json:"sample_prompt" doc:"示例：用户最后一条指令"`
		SampleReply  string `json:"sample_reply" doc:"示例：助手最后一条回复"`
		Summary      string `json:"summary" doc:"模型生成的一句话摘要"`
		LatencyMS    int64  `json:"latency_ms"`
	}
}

// ---------- agent 接口（设备 token，经 daemon 转发 MCP / CLI 调用） ----------

type agentDecisionIn struct {
	Body struct {
		SessionKey        string     `json:"session_key,omitempty" doc:"提出决策的会话，由 daemon 填写"`
		Question          string     `json:"question" minLength:"1"`
		Context           string     `json:"context,omitempty"`
		Options           []string   `json:"options,omitempty"`
		OptionImages      []string   `json:"option_images,omitempty" doc:"每个选项一张效果图的附件 ID（与 options 一一对应，可留空），先上传到 /api/agent/files；一个选项要放多张用 option_image_sets"`
		OptionImageSets   [][]string `json:"option_image_sets,omitempty" doc:"每个选项的多张效果图附件 ID（外层与 options 一一对应，内层是该选项的图，按给的顺序排，可留空；R-399）。与 option_images 同时给时，同一选项里 option_images 那张排在前面"`
		Approval          bool       `json:"approval,omitempty" doc:"请用户批准：选项固定为“批准 / 拒绝”，两种都可以附言"`
		Images            []string   `json:"images,omitempty" doc:"问题附带的图（例如待批准的方案图）的附件 ID"`
		Prototypes        []string   `json:"prototypes,omitempty" doc:"问题附带的可交互原型 ID（R-197），先传到 /api/agent/prototypes"`
		OptionPrototypes  []string   `json:"option_prototypes,omitempty" doc:"每个选项的可交互原型 ID（与 options 一一对应，可留空，R-197）"`
		Blocks            []any      `json:"blocks,omitempty" doc:"表达块（R-97），同证据；决策常用 options / compare / table / flow。字段超长或条数超限时整条拒绝并返回 400（R-513）；其余不合法的块丢掉并在 block_warnings 里说明"`
		Points            []any      `json:"points,omitempty" doc:"要决策的点（R-112、R-433、R-471、R-513）：[{question(≤120字), desc?(≤600字), requirement?, approval?, options:[{label(≤80字，细节放desc), desc?(≤300字), recommended, image}]}]，用户逐点选择并可附逐点说明；requirement 填本项目需求编号（如 R-x），未填时继承顶层关联需求；任一点不合格或超长，整条决策不保存并返回 400，逐点说明错在哪"`
		Summary           []string   `json:"summary,omitempty" doc:"方案要点，每条一行（以需求编号开头，最多 16 条）；有它时网页把完整说明折叠起来"`
		Recommendation    string     `json:"recommendation,omitempty"`
		RecommendedOption *int       `json:"recommended_option,omitempty" doc:"推荐的是第几个选项（从 0 开始，R-239）；不填时只有 recommendation 与某个选项文字完全相同才算推荐，不做模糊匹配"`
		Requirement       string     `json:"requirement,omitempty" doc:"关联需求 ID 或 R-编号；不写时会话只关联一条没完成的需求就自动挂上（R-241），写 none 表示与在做的需求无关、不挂"`
		FromDecision      string     `json:"from_decision,omitempty" doc:"来源决策（R-154）：这条决策接着哪条决策往下问，或推翻了哪条（D-x）"`
		Overturns         bool       `json:"overturns,omitempty" doc:"为 true 表示这条决策要推翻 from_decision 的结论（需同时给 from_decision）"`
		Risk              string     `json:"risk,omitempty" enum:"low,medium,high" doc:"风险档（R-163）：不填按 high。产品方向、设计选型、语义 / 接口 / 权限变更、不可逆或对外操作一律 high；只有 low / medium 的决策可能由参谋在用户的授权窗口内代答"`
		Hard              string     `json:"hard,omitempty" enum:"product,design,semantics,permission,gate,irreversible,acceptance" doc:"硬规则类别（R-210）：属于其中一类就标上，标了主助理永不代答、风险档按 high。product 产品方向；design 设计选型；semantics 语义 / 接口变更；permission 权限变更；gate 门禁 / 评测；irreversible 不可逆或对外操作（删除数据、发布、推送到远端、花钱、对外发消息）；acceptance 验收"`
	}
}

type linkOut struct {
	Body struct {
		store.Requirement
		Notices []string `json:"notices,omitempty" doc:"提示，例如草稿没放行、只关联未开始处理（R-166）"`
	}
}

type agentReqIn struct {
	Body struct {
		ReqFields
		SessionKey   string `json:"session_key,omitempty"`
		FromDecision string `json:"from_decision,omitempty" doc:"产生这条需求的决策（R-154），如 D-142；用户在某条决策里作答后由此新建的需求要填"`
		Why          string `json:"why,omitempty" doc:"为什么记这条（一句话，R-668）：记成草稿时和标题一起显示在用户的「待处理」里，用户据此决定放行还是搁置"`
		Project      string `json:"project,omitempty" doc:"记进哪个项目（R-358）：项目名、git remote 或项目 ID；不填记进会话所在项目。找不到或对应多个项目时报错并列出可选项目。记进别的项目时不关联当前会话，时间线写明由哪个会话、从哪个项目记的"`
	}
}

func (h *Hub) registerAgent(api huma.API) {
	tag := []string{"agent"}
	huma.Register(api, huma.Operation{OperationID: "agent-list-requirements", Method: http.MethodGet, Path: "/api/agent/requirements", Tags: tag},
		func(ctx context.Context, in *struct {
			SessionKey string   `query:"session_key"`
			All        bool     `query:"all" doc:"为真时列出所有项目，否则只列会话所在项目"`
			Status     []string `query:"status" doc:"按状态过滤：draft / ready / in_progress / blocked / review / done / shelved（可重复或逗号分隔）"`
		}) (*reqsOut, error) {
			statuses, err := parseReqStatuses(in.Status)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			project := ""
			if !in.All {
				key := strings.TrimSpace(in.SessionKey)
				if key == "" {
					return nil, huma.Error400BadRequest("缺少 session_key，无法确定所属项目；请通过 --session <tool:id> 指定会话，或显式加 --all / all=true 查看全部项目")
				}
				x, serr := h.store.GetSession(ctx, key)
				if serr != nil {
					if errors.Is(serr, store.ErrNotFound) {
						return nil, huma.Error404NotFound("会话 " + key + " 不存在或尚未上报，无法确定所属项目；请确认 --session 或稍后重试，跨项目请显式加 --all / all=true")
					}
					return nil, serr
				}
				if strings.TrimSpace(x.ProjectID) == "" {
					return nil, huma.Error400BadRequest("会话 " + key + " 尚未归属项目，无法按项目列出需求；请在项目目录内启动会话，或显式加 --all / all=true 查看全部项目")
				}
				project = x.ProjectID
			}
			out := &reqsOut{}
			out.Body.Requirements, err = h.store.ListRequirements(ctx, project, statuses)
			out.Body.Statuses = store.ReqStatuses
			return out, err
		})
	huma.Register(api, huma.Operation{OperationID: "agent-get-requirement", Method: http.MethodGet, Path: "/api/agent/requirements/{ref}", Tags: tag},
		func(ctx context.Context, in *refPath) (*reqOut, error) {
			r, err := h.store.GetRequirement(ctx, in.Ref)
			return &reqOut{Body: r}, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "agent-create-requirement", Method: http.MethodPost, Path: "/api/agent/requirements", Tags: tag},
		func(ctx context.Context, in *agentReqIn) (*reqCreatedOut, error) {
			r, err := h.toReq(ctx, in.Body.ReqFields)
			if err != nil {
				return nil, err
			}
			r.CreatedBy = "agent"
			if err := checkFieldLimits("新建需求", fieldLimit{
				name: "为什么记（why）", val: in.Body.Why, max: store.ReasonMax,
				how: fmt.Sprintf("请精简到 %d 字以内，细节写进 detail", store.ReasonMax),
			}); err != nil {
				return nil, err
			}
			if r.FromDecision, err = h.fromDecision(ctx, in.Body.FromDecision); err != nil {
				return nil, err
			}
			if r.Status == store.ReqReady {
				r.Status = store.ReqDraft // Agent 记下的需求先停在草稿，你确认后才排进会话的待办（R-66）
			}
			from := "" // 会话所在项目
			if in.Body.SessionKey != "" {
				if x, err := h.store.GetSession(ctx, in.Body.SessionKey); err == nil {
					from = x.ProjectID
				}
			}
			if strings.TrimSpace(in.Body.Project) != "" {
				p, err := h.targetProject(ctx, in.Body.Project)
				if err != nil {
					return nil, err
				}
				r.ProjectID = p.ID
			}
			if r.ProjectID == "" {
				r.ProjectID = from
			}
			// 记进别的项目（R-358）：不关联当前会话，免得它出现在那个项目的泳道里；时间线写明从哪个项目记的
			cross := in.Body.SessionKey != "" && r.ProjectID != from
			actor := store.Actor{Session: in.Body.SessionKey}
			if cross {
				actor.Reason = "会话不属于任何项目"
				if p, err := h.store.GetProject(ctx, from); err == nil {
					actor.Reason = "来自项目「" + p.Name + "」"
				}
			}
			var notices []string
			if ex, err := h.store.OpenRequirementByTitle(ctx, r.ProjectID, r.Title); err == nil {
				notices = append(notices, fmt.Sprintf("同项目已有同名未关闭需求 %s，这次仍新建了；如果是重复，请搁置新建的这条，改在 %s 上继续", ex.Code, ex.Code))
			}
			r, err = h.store.CreateRequirement(store.WithActor(ctx, actor), r)
			if err != nil {
				return nil, apiErr(err)
			}
			if in.Body.SessionKey != "" && !cross {
				_ = h.store.LinkSession(ctx, r.ID, in.Body.SessionKey)
			}
			h.noteDraft(ctx, r, in.Body.SessionKey, in.Body.Why) // 会话记的草稿进用户的「待处理」（R-668）
			if cross {
				notices = append(notices, fmt.Sprintf("%s 记进了项目「%s」，没有关联当前会话；要跟进它的变动用 req_watch（ks req watch %s）订阅", r.Code, r.ProjectName, r.Code))
			}
			h.broker.publish("requirements", "sessions")
			r, err = h.store.GetRequirement(ctx, r.ID)
			out := &reqCreatedOut{}
			out.Body.Requirement, out.Body.Notices = r, notices
			return out, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "agent-update-status", Method: http.MethodPost, Path: "/api/agent/requirements/{ref}/status", Tags: tag},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				Status     string `json:"status" enum:"draft,ready,in_progress,blocked,review,done,shelved"`
				SessionKey string `json:"session_key,omitempty"`
				Reason     string `json:"reason,omitempty" doc:"放行（设为 ready）时必填的理由；改回草稿时可写撤回原因（R-166）；搁置（shelved）时必填的搁置原因（R-157）"`
				ReasonKind string `json:"reason_kind,omitempty" enum:"duplicate,changed,dropped,other" doc:"搁置原因的类别：重复 / 方向变了 / 不做了 / 其他；不填按其他算"`
				WaitingOn  string `json:"waiting_on,omitempty" doc:"设为 blocked 时在等的需求或决策编号（R-x / D-x，R-243）：顺着等待关系落到用户身上的那一条会在「待处理」写明「R-x 在等这条」；不写时这条受阻需求本身进「待处理」"`
			}
		}) (*reqOut, error) {
			if in.Body.WaitingOn != "" && in.Body.Status != store.ReqBlocked {
				return nil, huma.Error400BadRequest("waiting_on 只在设为 blocked（受阻）时用：写在等的需求或决策编号（R-x / D-x）")
			}
			if in.Body.Status == store.ReqDone {
				return nil, huma.Error400BadRequest("“已完成”只能由用户在验收后设置；完成开发请设为 review（待验收）")
			}
			if in.Body.Status == store.ReqShelved && strings.TrimSpace(in.Body.Reason) == "" {
				return nil, huma.Error400BadRequest("Agent 搁置需求必须写 reason：一句话说明为什么搁置（重复 / 方向变了 / 不做了 / 其他，可用 reason_kind 标类别）")
			}
			if in.Body.Status == store.ReqShelved || in.Body.Status == store.ReqBlocked || in.Body.Status == store.ReqDraft {
				if err := checkFieldLimits("修改需求状态", fieldLimit{
					name: "原因（reason）", val: in.Body.Reason, max: store.ReasonMax,
					how: fmt.Sprintf("请精简到 %d 字以内，更多细节写进需求留言", store.ReasonMax),
				}); err != nil {
					return nil, err
				}
			}
			before, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			if h.isReviewer(ctx, in.Body.SessionKey) {
				return nil, huma.Error403Forbidden("评审只审查和验证，不改需求状态；验证结果用 review_submit（命令行 ks req review）交到需求上，状态由开发 / 主调度 / 用户改")
			}
			// 重开已搁置的需求要经用户（R-403）：会话不能直接把它改成进行中、待开始等，只能申请，用户批准后纸鸢来改；改回草稿也一样
			if before.Status == store.ReqShelved && in.Body.Status != store.ReqShelved {
				return nil, huma.Error403Forbidden(fmt.Sprintf("%s 已搁置，重新打开要经你确认，会话不能直接改状态；用 ks req request %s ready --reason 一句理由 申请，用户批准后由纸鸢改", before.Code, before.Code))
			}
			ctx = store.WithActor(ctx, store.Actor{Session: in.Body.SessionKey})
			if in.Body.Status == store.ReqShelved {
				ctx = store.WithActor(ctx, store.Actor{ReasonKind: in.Body.ReasonKind, Reason: in.Body.Reason})
			}
			if in.Body.Status == store.ReqReady && before.Status != store.ReqBlocked { // 受阻改回待开始是解除受阻，不是放行（R-269）
				// 放行（R-166）：只有 主调度 / 主助理、项目开关打开、从草稿、写了理由才行；不关联放行的会话，需求照常归原会话或 PM
				x, err := h.releaseCheck(ctx, before, in.Body.SessionKey, in.Body.Reason)
				if err != nil {
					return nil, err
				}
				r, err := h.release(ctx, before, x, in.Body.Reason)
				if err != nil {
					return nil, err
				}
				h.reqStatusEvent(ctx, r, before.Status, in.Body.SessionKey) // 放行也是改状态（R-249 P4）
				h.broker.publish("requirements", "sessions", "plans")
				h.kick(ctx, r.ID)
				return &reqOut{Body: r}, nil
			}
			waitOn := ""
			if in.Body.Status == store.ReqBlocked {
				if waitOn, err = h.checkWaitOn(ctx, before, in.Body.WaitingOn); err != nil {
					return nil, err
				}
				ctx = store.WithActor(ctx, store.Actor{Ref: waitOn, Reason: in.Body.Reason})
			}
			sctx := ctx
			if in.Body.Status == store.ReqDraft && before.Release != nil {
				sctx = store.WithActor(ctx, store.Actor{Via: "withdraw", Ref: before.Release.Code}) // 改回草稿 = 撤回放行
			}
			r, err := h.store.SetRequirementStatus(sctx, before.ID, in.Body.Status)
			if err != nil {
				return nil, apiErr(err)
			}
			if r.Status == store.ReqBlocked {
				if err := h.store.SetBlockedOn(ctx, r.ID, waitOn, in.Body.Reason); err != nil {
					return nil, apiErr(err)
				}
				r, _ = h.store.GetRequirement(ctx, r.ID)
			}
			h.reopenStage(ctx, before, r.Status)
			if r.Status == store.ReqDraft && before.Status != store.ReqDraft {
				h.withdrawRelease(ctx, before, in.Body.SessionKey, in.Body.Reason)
				r, _ = h.store.GetRequirement(ctx, r.ID)
			}
			if in.Body.SessionKey != "" {
				_ = h.store.LinkSession(ctx, r.ID, in.Body.SessionKey)
				if r.Status == store.ReqInProgress {
					h.clearNoOwnerOnLink(ctx, r.ID, in.Body.SessionKey)
				}
			}
			if before.Status == store.ReqInProgress || r.Status == store.ReqInProgress {
				h.syncPMIdleWait(ctx, r.ProjectID, time.Now())
			}
			h.refreshDelivered(ctx, r)
			h.broker.publish("requirements", "sessions", "plans")
			if r.Status != before.Status && (r.Status == store.ReqReview || r.Status == store.ReqBlocked) {
				told := ""
				if r.Status == store.ReqReview {
					h.autoReview(ctx, r, in.Body.SessionKey)         // 本项目有在线评审就自动派验证任务（R-232）
					told = h.onReview(ctx, r.ID, in.Body.SessionKey) // 告诉指派的 PM（R-135）
				}
				if full, err := h.store.GetRequirement(ctx, r.ID); err == nil {
					h.onStatusEvent(ctx, full, in.Body.SessionKey, told) // 订阅了交验收 / 受阻的会话（R-164）
				}
			}
			if full, err := h.store.GetRequirement(ctx, r.ID); err == nil {
				h.reqStatusEvent(ctx, full, before.Status, in.Body.SessionKey) // 订阅了这条需求的会话（R-249 P4），上面通知过的不重复送
			}
			if before.Status == store.ReqReview && r.Status != store.ReqReview {
				h.dismissPush(r.ProjectID, notify.EventRequirementReview, pushTagRequirement(r.Code))
			}
			if before.NoOwnerOverdueAt != nil && r.Status != store.ReqInProgress {
				h.dismissPush(r.ProjectID, notify.EventProgressBlocked, pushTagNoOwner(r.Code))
			}
			if before.OfferOverdueAt != nil && r.Status != store.ReqReady {
				h.dismissPush(r.ProjectID, notify.EventProgressBlocked, pushTagUnstarted(r.Code))
			}
			if r.Status == store.ReqReview {
				if full, err := h.store.GetRequirement(ctx, r.ID); err == nil {
					r = full
				}
				// 交给了评审的，等评审交意见（或 30 分钟到点）再推给用户（R-237）
				if !r.Review.Holding() {
					h.sendNotify(r.ProjectID, notify.Message{Event: notify.EventRequirementReview, Tag: pushTagRequirement(r.Code), Title: pushReviewTitle(r.Code), Body: r.Title, Group: "kitestring"}, projPath(r.ProjectID, "requirements?r="+r.Code))
				}
			}
			return &reqOut{Body: r}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-attach-evidence", Method: http.MethodPost, Path: "/api/agent/requirements/{ref}/evidence", Tags: tag},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				Kind       string   `json:"kind" doc:"例：test、screenshot、commit、doc、manual"`
				Summary    string   `json:"summary,omitempty" doc:"证据正文；给了 verdict / blocks 时可省略，由 hub 拼出纯文本"`
				Link       string   `json:"link,omitempty"`
				Files      []string `json:"files,omitempty" doc:"截图等附图 ID（先上传到 /api/agent/files）"`
				Images     []any    `json:"images,omitempty" doc:"带标题与改动框的附图（R-183、R-513），排在 files 后面，按给的顺序显示：[{id: 附件 ID, title: 一句话标题(≤120字), boxes: [{x, y, w, h, label(≤80字)}]}]，框用图片原始尺寸的比例坐标（0～1）。标题/标签/数量超限时整条拒绝并返回 400；坐标写错的框丢掉并在 image_hints 里说明"`
				SessionKey string   `json:"session_key,omitempty"`
				Verdict    string   `json:"verdict,omitempty" doc:"一句结论（建议 40 字以内，上限 400 字）"`
				Todo       []string `json:"todo,omitempty" doc:"要你做的：只写机器验证不了的事（最多 16 条，每条 ≤600 字）"`
				Details    string   `json:"details,omitempty" doc:"实现细节（默认折叠，上限 12000 字）"`
				Aside      []string `json:"aside,omitempty" doc:"顺带改动（默认折叠，最多 16 条，每条 ≤600 字）"`
				Blocks     []any    `json:"blocks,omitempty" doc:"表达块（R-97、R-513）：checklist / compare / figure / flow / metrics / scope / options / table；图片字段填附件 ID。字段超长或条数超限时整条拒绝并返回 400；结构不合法的块丢掉并在 block_warnings 里说明"`
				Prototypes []string `json:"prototypes,omitempty" doc:"可交互原型 ID（R-197），先传到 /api/agent/prototypes"`
			}
		}) (*evidenceOut, error) {
			r, err := h.store.GetRequirement(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			b := in.Body
			files, err := h.store.ResolveFiles(ctx, b.Files)
			if err != nil {
				return nil, err
			}
			shots, hints, imgRejects := blocks.ParseImages(b.Images, h.blockFile(ctx))
			files = mergeFiles(files, shots)
			payload, warns, payRejects := blocks.ParsePayload(b.Verdict, b.Todo, b.Details, b.Aside, b.Blocks, h.blockFile(ctx))
			if rejects := append(imgRejects, payRejects...); len(rejects) > 0 {
				return nil, huma.Error400BadRequest(blocks.RejectMessage("验收证据", rejects))
			}
			if payload != nil {
				files = mergeFiles(files, blocks.Files(payload.Blocks))
			}
			all := make([]blocks.File, len(files))
			for i, f := range files {
				all[i] = blocks.File(f)
			}
			if hint := blocks.TitleHints(all, payload.BlockList()); hint != "" {
				hints = append(hints, hint)
			}
			summary := strings.TrimSpace(b.Summary)
			if summary == "" {
				summary = payload.Text()
			}
			if summary == "" {
				return nil, huma.Error400BadRequest("证据需要正文：summary，或 verdict（一句结论）加 blocks")
			}
			// 标成截图 / 录屏却没附文件，用户验收时会看不到任何东西：直接拒绝，让 agent 补上附件。
			if h.isReviewer(ctx, b.SessionKey) {
				return nil, huma.Error400BadRequest("评审的审查意见和验证结果用 review_submit（命令行 ks req review）交，不算验收证据；它同样支持 verdict、checklist 和截图")
			}
			switch strings.ToLower(b.Kind) {
			case store.EvidenceReview:
				// 审查意见走 review_submit（R-88）：只有审查员能交，且不算验收证据
				return nil, huma.Error400BadRequest("审查意见请用 review_submit（命令行 ks req review）提交，只有 Rev 会话能交；验收证据换一个 kind，例如 test、manual")
			case "screenshot", "video", "recording":
				if len(files) == 0 {
					return nil, huma.Error400BadRequest("证据类型为 " + b.Kind + " 时必须附上图片或录屏（MCP 用 images / videos，命令行用 --image / --video）")
				}
			}
			protos, err := h.store.ResolvePrototypes(ctx, b.Prototypes)
			if err != nil {
				return nil, err
			}
			if len(protos) < len(b.Prototypes) {
				warns = append(warns, "有原型 ID 找不到，没有挂上")
			}
			if err := h.store.AdoptPrototypes(ctx, b.Prototypes, r.ID); err != nil {
				return nil, err
			}
			added, err := h.store.AddEvidence(ctx, store.Evidence{RequirementID: r.ID, SessionKey: b.SessionKey, Kind: b.Kind, Summary: summary, Link: b.Link, Files: files, Payload: payload, Prototypes: protos})
			if err != nil {
				return nil, apiErr(err)
			}
			ev := "附了证据"
			if payload != nil && payload.Verdict != "" {
				ev += "：" + brief(payload.Verdict, 30)
			}
			h.reqEvent(ctx, r, evEvidence, b.SessionKey, ev) // 订阅了这条需求的会话（R-249 P4）
			h.broker.publish("requirements")
			r, err = h.store.GetRequirement(ctx, r.ID)
			out := &evidenceOut{}
			out.Body.Requirement = r
			out.Body.EvidenceID = added.ID
			out.Body.BlockWarnings = warns
			out.Body.ImageHints = hints
			return out, apiErr(err)
		})
	huma.Register(api, huma.Operation{OperationID: "agent-raise-decision", Method: http.MethodPost, Path: "/api/agent/decisions", Tags: tag},
		func(ctx context.Context, in *agentDecisionIn) (*decisionRaisedOut, error) {
			b := in.Body
			d := store.Decision{SessionKey: b.SessionKey, Question: b.Question, Context: b.Context, Options: b.Options, Recommendation: b.Recommendation, Risk: b.Risk, Overturns: b.Overturns, Hard: b.Hard}
			if d.Hard != "" {
				d.Risk = store.RiskHigh // 标了硬规则类别：风险档按 high（R-210）
			}
			from, err := h.fromDecision(ctx, b.FromDecision)
			if err != nil {
				return nil, err
			}
			if b.Overturns && from == "" {
				return nil, huma.Error400BadRequest("overturns = true 时要用 from_decision 写明推翻的是哪条决策（D-x）")
			}
			d.FromDecision = from
			var warns, pw, blockRejects []string
			d.Blocks, warns, blockRejects = blocks.Parse(b.Blocks, h.blockFile(ctx))
			d.Points, pw = blocks.ParsePointsProto(b.Points, h.blockFile(ctx), h.protoResolver(ctx))
			if len(pw) > 0 {
				return nil, huma.Error400BadRequest(blocks.PointsRejectMessage(pw))
			}
			if len(blockRejects) > 0 {
				return nil, huma.Error400BadRequest(blocks.RejectMessage("决策的表达块", blockRejects))
			}
			const maxDecisionSummary = 16
			for _, x := range b.Summary {
				if x = strings.TrimSpace(x); x != "" {
					d.Summary = append(d.Summary, x)
				}
			}
			if len(d.Summary) > maxDecisionSummary {
				return nil, huma.Error400BadRequest(fmt.Sprintf("决策没有保存（禁止静默截断）：方案要点（summary）超出上限（实际 %d 条，上限 %d 条）：请合并要点到 %d 条以内，其余细节放进 context", len(d.Summary), maxDecisionSummary, maxDecisionSummary))
			}
			if d.Options == nil {
				d.Options = []string{}
			}
			if b.Approval {
				d.Approval = true
				d.Options = []string{"批准", "拒绝"}
				b.OptionImages = nil
				b.OptionImageSets = nil
				b.OptionPrototypes = nil
			}
			if d.Prototypes, err = h.store.ResolvePrototypes(ctx, b.Prototypes); err != nil {
				return nil, err
			}
			if len(b.OptionPrototypes) > 0 {
				// 每个选项最多一个原型，固定在提出时那一版
				d.OptionPrototypes = make([][]store.Prototype, len(d.Options))
				for i := range d.Options {
					d.OptionPrototypes[i] = []store.Prototype{}
					if i < len(b.OptionPrototypes) && b.OptionPrototypes[i] != "" {
						ps, err := h.store.ResolvePrototypes(ctx, []string{b.OptionPrototypes[i]})
						if err != nil {
							return nil, err
						}
						d.OptionPrototypes[i] = ps
					}
				}
			}
			d.RecPick = b.RecommendedOption // 推荐选项存成字段（R-239），CreateDecision 定 rec_option
			if len(b.Images) > 0 {
				fs, err := h.store.ResolveFiles(ctx, b.Images)
				if err != nil {
					return nil, err
				}
				d.ContextFiles = fs
			}
			if len(b.OptionImages) > 0 || len(b.OptionImageSets) > 0 {
				// 方案对比：每个选项一组效果图（R-399）；旧的 option_images 是每选项一张，排在该选项这一组的最前面
				d.OptionFiles = make([][]store.FileRef, len(d.Options))
				for i := range d.Options {
					d.OptionFiles[i] = []store.FileRef{}
					var ids []string
					if i < len(b.OptionImages) && b.OptionImages[i] != "" {
						ids = append(ids, b.OptionImages[i])
					}
					if i < len(b.OptionImageSets) {
						for _, id := range b.OptionImageSets[i] {
							if id != "" {
								ids = append(ids, id)
							}
						}
					}
					if len(ids) > 0 {
						fs, err := h.store.ResolveFiles(ctx, ids)
						if err != nil {
							return nil, err
						}
						d.OptionFiles[i] = fs
					}
				}
			}
			if b.SessionKey != "" {
				if x, err := h.store.GetSession(ctx, b.SessionKey); err == nil {
					d.ProjectID, d.FromRole = x.ProjectID, x.Role // 提问时的身份：接任概览据此找上一任主助理提的决策（R-245）
				}
			}
			auto := false
			if strings.EqualFold(strings.TrimSpace(b.Requirement), "none") {
				b.Requirement = "" // 明说和在做的需求无关（如「做完这些要不要上线」），不自动挂
			} else if b.Requirement == "" && b.SessionKey != "" {
				// 没带需求、会话只在做一条需求（没完成也没搁置的关联恰好一条）时自动挂上（R-241）
				if ids, err := h.store.OpenReqsOfSession(ctx, b.SessionKey); err == nil && len(ids) == 1 {
					b.Requirement, auto = ids[0], true
				}
			}
			var topReq store.Requirement
			if b.Requirement != "" {
				r, err := h.store.GetRequirement(ctx, b.Requirement)
				if err != nil {
					return nil, huma.Error400BadRequest("关联需求不存在：" + b.Requirement)
				}
				topReq = r
				d.RequirementID = r.ID
				if d.ProjectID == "" {
					d.ProjectID = r.ProjectID
				}
			}
			for i := range d.Points {
				ref := strings.TrimSpace(d.Points[i].Requirement)
				if ref == "" {
					continue
				}
				pr, err := h.store.GetRequirement(ctx, ref)
				if err != nil {
					return nil, huma.Error400BadRequest(fmt.Sprintf("第 %d 个要决策的点的关联需求不存在：%s", i+1, ref))
				}
				if d.ProjectID != "" && pr.ProjectID != d.ProjectID {
					return nil, huma.Error403Forbidden(fmt.Sprintf("第 %d 个要决策的点的关联需求 %s 不属于当前项目", i+1, pr.Code))
				}
				if d.ProjectID == "" && pr.ProjectID != "" {
					d.ProjectID = pr.ProjectID
				}
				d.Points[i].Requirement = pr.Code
			}
			if topReq.ID != "" && b.SessionKey != "" {
				_ = h.store.LinkSession(ctx, topReq.ID, b.SessionKey)
			}
			if d.RequirementID != "" {
				// 原型交上来时可能还不知道挂哪条需求（自动挂上的），补记，访客页据此判断能不能看（R-197）
				ids := append([]string{}, b.Prototypes...)
				ids = append(ids, b.OptionPrototypes...)
				blocks.WalkPrototypes(d.Points, func(p *blocks.Prototype) { ids = append(ids, p.ID) })
				if err := h.store.AdoptPrototypes(ctx, ids, d.RequirementID); err != nil {
					return nil, err
				}
			}
			d, err = h.store.CreateDecision(ctx, d)
			if err != nil {
				return nil, apiErr(err)
			}
			h.broker.publish("decisions", "sessions", "requirements")
			go h.aiOnDecision(d)
			h.onDecisionRaised(ctx, d) // 订阅了 decision 的会话（R-164）
			// 授权窗口开着、参谋可以代答的决策先不推送（不吵醒你，R-163）；仍留在收件箱里。离开期间按硬规则 / 拿不准分级（R-210）
			h.sendNotify(d.ProjectID, notify.Message{Event: notify.EventDecisionRaised, Tag: pushTagDecision(d.Code), Title: pushDecisionTitle(d.Code), Body: d.Question, Group: "kitestring"}, decisionPath(d), h.decisionPush(ctx, d))
			out := &decisionRaisedOut{}
			out.Body.Decision = d
			out.Body.BlockWarnings = warns
			out.Body.AutoLinked = auto
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-list-decisions", Method: http.MethodGet, Path: "/api/agent/decisions", Tags: tag,
		Summary: "列出本项目的决策（按编号倒序，支持按状态、关联需求与条数筛选，R-431）"},
		func(ctx context.Context, in *struct {
			SessionKey  string   `query:"session_key" doc:"当前会话键（用于校验同项目权限边界）"`
			Status      []string `query:"status" doc:"按状态过滤：pending / answered / delivered / closed（可重复或逗号分隔）"`
			Requirement string   `query:"requirement" doc:"按关联需求编号（如 R-12）或 ID 过滤"`
			Limit       int      `query:"limit" doc:"最多返回条数，默认 20，最大 100"`
		}) (*decisionsOut, error) {
			key := strings.TrimSpace(in.SessionKey)
			if key == "" {
				return nil, huma.Error400BadRequest("缺少 session_key，无法校验所属项目范围")
			}
			x, err := h.store.GetSession(ctx, key)
			if err != nil {
				return nil, huma.Error404NotFound("会话尚未上报，无法查询本项目决策")
			}
			statuses, err := parseDecisionStatuses(in.Status)
			if err != nil {
				return nil, huma.Error400BadRequest(err.Error())
			}
			reqID := ""
			if ref := strings.TrimSpace(in.Requirement); ref != "" {
				r, err := h.store.GetRequirement(ctx, ref)
				if err != nil {
					return nil, huma.Error404NotFound("关联需求不存在：" + ref)
				}
				if x.ProjectID != "" && r.ProjectID != "" && r.ProjectID != x.ProjectID {
					return nil, huma.Error403Forbidden(r.Code + " 不属于你所在的项目，无法查看")
				}
				reqID = r.ID
			}
			list, err := h.store.ListProjectDecisions(ctx, store.DecisionFilter{
				ProjectID:     x.ProjectID,
				SessionKey:    x.Key,
				Statuses:      statuses,
				RequirementID: reqID,
				Limit:         in.Limit,
			})
			if err != nil {
				return nil, err
			}
			out := &decisionsOut{}
			out.Body.Decisions = list
			return out, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-get-decision", Method: http.MethodGet, Path: "/api/agent/decisions/{ref}", Tags: tag,
		Summary: "查询单条决策详情（带 session_key 时严格校验同项目权限边界，R-431）"},
		func(ctx context.Context, in *struct {
			Ref        string `path:"ref"`
			SessionKey string `query:"session_key" doc:"当前会话键（用于校验同项目权限边界）"`
		}) (*decisionOut, error) {
			d, err := h.store.GetDecision(ctx, in.Ref)
			if err != nil {
				return nil, apiErr(err)
			}
			if key := strings.TrimSpace(in.SessionKey); key != "" {
				x, err := h.store.GetSession(ctx, key)
				if err != nil {
					return nil, huma.Error404NotFound("会话尚未上报，无法校验所属项目范围")
				}
				if err := checkDecisionProjectAccess(x, d); err != nil {
					return nil, err
				}
			}
			return &decisionOut{Body: d}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-withdraw-decision", Method: http.MethodPost, Path: "/api/agent/decisions/{ref}/withdraw", Tags: tag, Summary: "Agent 撤回还没答复的决策（R-136、R-671）：自己提的都能撤；主调度 / 主助理还能撤回本项目任一会话提的，必须写理由"},
		func(ctx context.Context, in *struct {
			Ref  string `path:"ref"`
			Body struct {
				SessionKey string `json:"session_key,omitempty"`
				Reason     string `json:"reason,omitempty" doc:"撤回理由（必填，缺了会被拒）：写进决策时间线，用户能看到是谁撤的、为什么"`
				ReplacedBy string `json:"replaced_by,omitempty" doc:"取代它的决策编号，如 D-142；必须仍待用户答复，已关闭 / 已撤回 / 已答复或会形成回环时拒绝"`
			}
		}) (*decisionOut, error) {
			by := store.WithdrawBy{Key: in.Body.SessionKey}
			if in.Body.SessionKey != "" {
				if x, serr := h.store.GetSession(ctx, in.Body.SessionKey); serr == nil {
					by.ProjectID, by.Lead = x.ProjectID, canRelease(x.Role)
					by.Label = roles.Name(x.Role) + "「" + brief(x.DisplayName(), 30) + "」"
				}
			}
			d, err := h.store.WithdrawDecision(ctx, in.Ref, by, in.Body.Reason, in.Body.ReplacedBy)
			if err != nil {
				return nil, apiErr(err)
			}
			h.tellWithdrawn(ctx, d, by)
			h.decisionsChanged(ctx, d)
			h.afterSecretRequest(ctx, d, "") // 撤回凭据申请：没填过值的凭据随之删除（R-295）
			return &decisionOut{Body: d}, nil
		})
	huma.Register(api, huma.Operation{OperationID: "agent-link-session", Method: http.MethodPost, Path: "/api/agent/sessions/{key}/link", Tags: tag},
		func(ctx context.Context, in *struct {
			Key  string `path:"key"`
			Body struct {
				Requirement string `json:"requirement"`
			}
		}) (*linkOut, error) {
			r, err := h.store.GetRequirement(ctx, in.Body.Requirement)
			if err != nil {
				return nil, apiErr(err)
			}
			x, err := h.store.GetSession(ctx, in.Key)
			if err != nil {
				return nil, huma.Error404NotFound("会话尚未上报，稍后重试")
			}
			if err := h.store.LinkSession(ctx, r.ID, in.Key); err != nil {
				return nil, apiErr(err)
			}
			if r.Status == store.ReqInProgress {
				h.clearNoOwnerOnLink(ctx, r.ID, in.Key)
			}
			out := &linkOut{}
			ctx = store.WithActor(ctx, store.Actor{Session: x.Key, Via: "link"})
			// Agent 关联会话就是开始做了：待开始的需求自动进入进行中（R-35）。
			// 草稿要先放行（R-166）：项目开了放行时记一次放行（理由「开始做 R-x」）再进入进行中；没开时只关联、不改状态
			switch r.Status {
			case store.ReqReady:
				if _, err := h.store.SetRequirementStatus(ctx, r.ID, store.ReqInProgress); err != nil {
					return nil, apiErr(err)
				}
			case store.ReqBlocked:
				// 受阻的需求有会话关联开工：转为进行中，时间线写明原来在等什么（R-269）
				lctx := store.WithActor(ctx, store.Actor{Ref: r.BlockedOn, Reason: waitedText(r)})
				if _, err := h.store.SetRequirementStatus(lctx, r.ID, store.ReqInProgress); err != nil {
					return nil, apiErr(err)
				}
				out.Body.Notices = append(out.Body.Notices, "这条原来是受阻（"+waitedText(r)+"），已转为进行中；等的事其实没完成的话，再设一次受阻即可")
			case store.ReqDraft:
				if !canRelease(x.Role) {
					out.Body.Notices = append(out.Body.Notices, "已关联，但这条还是草稿，请主调度放行，或用 req_request_status 申请用户批准")
					break
				}
				p, perr := h.store.GetProject(ctx, r.ProjectID)
				if r.ProjectID == "" || perr != nil || !p.AgentRelease {
					out.Body.Notices = append(out.Body.Notices, "已关联，但"+releaseOff+"；放行前它仍是草稿")
					break
				}
				if _, err := h.release(ctx, r, x, "开始做 "+r.Code); err != nil {
					return nil, err
				}
				if _, err := h.store.SetRequirementStatus(ctx, r.ID, store.ReqInProgress); err != nil {
					return nil, apiErr(err)
				}
			}
			h.broker.publish("requirements", "sessions")
			out.Body.Requirement, err = h.store.GetRequirement(ctx, r.ID)
			if err == nil {
				if r.Status == store.ReqInProgress || out.Body.Requirement.Status == store.ReqInProgress {
					h.syncPMIdleWait(ctx, out.Body.Requirement.ProjectID, time.Now())
				}
				h.reqStatusEvent(ctx, out.Body.Requirement, r.Status, x.Key) // 开始做（待开始 → 进行中）也告诉订阅者（R-249 P4）
			}
			return out, apiErr(err)
		})
}

// mergeRepeatedStatusQuery 兼容 Huma 默认 explode=false 与旧客户端重复传 ?status=a&status=b 的两种写法，不改 OpenAPI 契约。
func mergeRepeatedStatusQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/agent/requirements" {
			if q := r.URL.Query(); len(q["status"]) > 1 {
				q.Set("status", strings.Join(q["status"], ","))
				r2 := r.Clone(r.Context())
				u := *r.URL
				u.RawQuery = q.Encode()
				r2.URL = &u
				next.ServeHTTP(w, r2)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func parseReqStatuses(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(strings.ReplaceAll(item, "，", ","), ",") {
			st := strings.TrimSpace(part)
			if st == "" {
				continue
			}
			if !store.ValidReqStatus(st) {
				return nil, fmt.Errorf("不支持的需求状态 %q（可选：%s）", st, strings.Join(store.ReqStatuses, " / "))
			}
			if !seen[st] {
				seen[st] = true
				out = append(out, st)
			}
		}
	}
	return out, nil
}

func parseDecisionStatuses(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			st := strings.TrimSpace(part)
			if st == "" {
				continue
			}
			switch st {
			case store.DecPending, store.DecAnswered, store.DecDelivered, store.DecClosed:
			default:
				return nil, fmt.Errorf("不支持的决策状态 %q（可选：pending / answered / delivered / closed）", st)
			}
			if !seen[st] {
				seen[st] = true
				out = append(out, st)
			}
		}
	}
	return out, nil
}

func checkDecisionProjectAccess(x store.Session, d store.Decision) error {
	if x.ProjectID != "" {
		if d.ProjectID != x.ProjectID {
			return huma.Error403Forbidden(d.Code + " 不属于你所在的项目，无法查看")
		}
		return nil
	}
	if d.ProjectID != "" || (d.SessionKey != x.Key && d.OriginSession != x.Key) {
		return huma.Error403Forbidden(d.Code + " 不属于你所在的项目，无法查看")
	}
	return nil
}
