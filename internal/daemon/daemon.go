package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/NekroAI/kitestring/internal/profile"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/NekroAI/kitestring/internal/install"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/summary"
	"github.com/NekroAI/kitestring/internal/version"
)

// 注入文本上限（字符）。Codex additionalContextLimit 缺省约 2,500 token，留足余量。
const maxInjectChars = 4000

// Daemon 是设备常驻进程。
type Daemon struct {
	cfg       Config
	log       *slog.Logger
	q         *queue
	git       *gitCache
	commits   *commitScan // 新提交采集（R-156）
	kick      chan struct{}
	accelKick chan struct{}
	proxy     *httputil.ReverseProxy
	accel     *accelState // 设备文件走加速地址（R-554）

	mu               sync.Mutex
	connected        bool
	hubParsed        *url.URL           // 当前主地址解析结果（切主地址时动态更新，R-554）
	sessionCancel    context.CancelFunc // 取消当前 WS session 以切到新主地址（R-554）
	switchReconnect  bool               // 本次 session 退出是主地址切换触发，立即重连不等退避（R-554）
	pendingSwitch    *mainSwitch        // 待首次 WS 握手确认的新主地址（R-554）
	rolledBackTarget string             // 刚因 WS 失败退回的目标主地址，跳过紧随其后的首条 deviceHello（R-554）
	routeTarget      string             // 未能切换过去的期望主地址（R-554）
	routeErr         string             // 主地址探测或切换失败原因（R-554）
	mainSeq          int64              // 每次收到主地址配置递增，作废旧探测（R-554）
	mainProbeCancel  context.CancelFunc // 取消进行中的主地址探测（R-554）
	mainClient       *http.Client       // 探测主地址用的 HTTP 客户端（R-554）
	saveConfigFn     func(Config) error // 默认 SaveConfig，测试可替换（R-554）
	devCfg           protocol.DeviceConfig
	hasDevCfg        bool // 已收到过 Hub 下发的 MsgConfig（R-561）
	decisions        []protocol.Decision
	decisionsSeq     int64
	sessions         map[string]*sessionInfo
	toolUses         map[string]toolUse  // tool_use_id → 发起调用的会话（用于 MCP 调用识别会话）
	toolCond         *sync.Cond          // 工具调用登记、决策下发时广播（MCP 识别会话、ks wait 都在等它）
	seeded           map[string][]string // 终端实例 → Hub 记着的会话键（重启后据此继续盯进程，R-204）
	// lostPending：Hub 标为失联、等本机核对的会话（R-674）；核对前 checkInstances 不替它们补发结束，免得原因写成另一种
	lostPending map[string]protocol.SessionInstance
	// recovered：重启后接回托管会话做完时关闭（R-674）；失联核对等它，免得把正在接回的托管会话当成已不在
	recovered     chan struct{}
	recoveredOnce sync.Once
	// recoverKeys：本次启动要接回的托管会话（R-677）。接回做完前定时核对不替它们补发结束；连上 Hub 后请 Hub 核对其中已结束的收掉
	recoverKeys map[string]bool
	instances   map[string]string // 终端实例 → 会话键（ks wait 用来认出自己属于哪个会话）
	// dshInst：DSH Host 实例 → 它承载的全部会话（R-251）。一个 Host 同时开多个会话共用同一个“进程号@启动时间”，
	// instances 一对一只记得最后一个；Host 崩溃时要按这里把每个会话都结束。只有 DSH 用，Claude / Codex 不走这里。
	dshInst             map[string]map[string]bool
	latest              map[string]string          // 会话键 → 最新终端（R-70）：同一对话在多个终端打开时，只有它领活
	staleWarn           map[string]bool            // 较早终端 → 是否已提醒过
	waiting             map[string]int64           // 会话键 → 当前挂起等待的序号（同一会话只保留最新一个）
	waitCtx             map[string]context.Context // 会话键 → 当前挂起等待长连接的请求上下文（用于判活，R-435）
	discardedWait       map[string]bool            // 会话键 → 刚有一次输出被丢弃的 ks wait（R-666）：Stop 时提醒一次正确挂法
	parkedWait          map[string]int64           // 会话键 → 已被 Stop 放行进入待命的等待序号（区分“已待命唤醒新轮”与“本轮内秒退”，R-431）
	waitDelivering      map[string]int             // 会话键 → 正在执行未待命 ks wait 投递的并发计数（防止 Stop 在 delete(waiting) 与写入 pendingWaitDelivery 间误判，R-431）
	pendingWaitDelivery map[string]string          // 会话键 → 本轮内 ks wait 刚送达但尚未被后续新轮次或 Stop 消费的正文（R-431）
	roles               map[string]string          // 会话键 → 身份（Hub 下发，R-82）
	keepOnline          map[string]time.Time       // 会话键 → 锁定在线截止时间（Hub 下发，R-421）
	customPrompts       map[string]string          // 身份 → 用户改写后的提示词正文（Hub 下发，R-98）
	stopBlocks          map[string]int             // 会话键 → 连续拦下结束的次数（R-83）；挂上 ks wait 或你发新消息时清零
	liteRound           map[string]string          // 轻接入会话这一轮的等待（R-359）：reminded 已提醒挂一轮 ks wait，timeout 这一轮已等到超时；你发新消息、等到答复时清除
	heldReply           map[string]string          // 会话键 → 被拦下的那次结束时的回复，并到这一轮真正结束时上送（R-109）
	waitSeq             int64
	tools               toolsState             // 各会话的 Kitestring 工具版本（R-59）
	tasks               taskState              // 后台 shell 与子代理线索（R-162）
	orph                orphanState            // 残留进程 / 已脱离的后台进程（R-209）
	killSess            killSessionHooks       // 测试注入：远程结束会话进程与关闭终端（R-592）
	direct              chan protocol.Envelope // 不落盘、连着 Hub 时直接发的消息（残留进程列表、停止结果）
	orphanKick          chan struct{}
	usage               *usageScanner                      // token 用量（R-206）
	shells              *shellTracker                      // 后台命令（R-208）
	liveMsgs            *liveMessageWatcher                // 授权会话实时可见消息增量采集（R-909）
	liveCtx             map[string]protocol.SessionContext // 实时上下文估算值（R-426）
	ctxRelayTier        map[string]int                     // 已提醒过的最高上下文档位（1/2/3，按级去重，R-426）
	assetMu             sync.Mutex                         // 资源库推送（R-351）：同一时间只推一批
	assetKick           chan struct{}
	agyTurns            map[string]*agyTurnState
	agySubs             map[string]*agySubInfo
	agyPendingSubs      map[string][]*agySubInfo
	agyDeferred         map[string]*agyDeferredSession
	agyMCP              map[string][]*agyPendingMCP
	agyMidAsks          map[string][]agyMidAsk                                                            // 托管 agy 会话一轮进行中收到、还没找到回答的网页消息（R-678）
	fetchAgyQuota       func(ctx context.Context) (*protocol.AgyQuota, error)                             // 测试注入：读取 Antigravity 额度（R-626）
	probeToolsFn        func(ctx context.Context) ([]protocol.DeviceToolInfo, *protocol.AgyQuota)         // 测试注入：工具探测（R-627）
	startSessionFn      func(ctx context.Context, q protocol.StartSessionReq) protocol.StartSessionResult // 测试注入：跨设备开会话（R-627）
	probeDirsFn         func(q protocol.ProbeDirsReq) protocol.ProbeDirsResult                            // 测试注入：跨设备目录扫描（R-627）
	lastToolsProbe      time.Time                                                                         // 最近一次工具探测时间（10s 节流，R-627）
	lastToolsSnap             []protocol.DeviceToolInfo                                                         // 最近一次工具探测结果缓存（R-627）
	rex                       rexRuntime                                                                        // Rex 终端开启与安装的状态
	codexWakeMu               sync.Mutex                                                                        // 串行化本机 Codex 原生队列唤醒前置校验与落盘（R-902）
	claimMu                   sync.Mutex                                                                        // 串行化向 Hub 原子领取网页消息，避免并发重复领取
	claimDecisionFn           func(ctx context.Context, dec protocol.Decision, key, inst, claimToken string) (protocol.Decision, bool, string, error)
	codexWakeSent             map[string][]string                                                               // 旧协议兼容：按 FIFO 记录本次 WS 连接已发出的 Codex 队列唤醒状态
	codexQueueEligible        map[string]bool                                                                   // Hub 下发：本设备上获授权可走原生队列唤醒的 Rex Codex 会话集合（R-902）
	sessionHookState          map[string]string                                                                 // 会话键 → 主线程实时 hook 状态（running/waiting_approval/waiting_answer/idle/ended，R-902）
	codexQueueRunFn           CodexQueueRunner                                                                  // 测试注入：codex queue 命令执行器（R-902）
	codexQueueSupportOverride *bool                                                                             // 测试注入：覆写本机 codex queue 能力探测（R-902）
	codexQueueTTL             time.Duration                                                                     // 测试注入：队列唤醒确认超时（默认 60s，R-902）
	compactEligible           map[string]bool                                                                   // Hub 下发：获设备+项目授权允许按申请压缩的会话集合（R-904）
	hasCompactEligible        bool                                                                              // 是否已收到过 Hub 下发的 MsgCompactEligible（R-904）
	compactRunning            map[string]string                                                                 // 会话键 → 正在执行/恢复中的压缩请求编号（R-904）
	compactCancelled          map[string]bool                                                                   // 请求编号 → 是否已收到取消意图（R-904）
	compactStopHooks          map[string]string                                                                 // 会话键 → 受控裸压缩期间观察到的 Stop terminationReason（R-904）
	compactRecoveryNote       map[string]string                                                                 // 会话键 → 压后首个新轮次附带的结构化焦点备注（R-904）
	compactRecentPromptDec    map[string]map[string]time.Time                                                   // 会话键 → 刚通过 MsgPromptSession 直发的决策 ID（防重投重复，R-904）
	compactWakeSent           map[string]time.Time                                                              // 决策 ID → 最近一次空闲 ACP 唤醒时间（去重，R-904）
	compactWaitTimeout        time.Duration                                                                     // 测试注入：等待完全空闲超时（R-904）
	compactExecTimeout        time.Duration                                                                     // 测试注入：执行裸 /compact 超时（R-904）
	compactRecoverTimeout     time.Duration                                                                     // 测试注入：恢复阶段拉取实时状态超时（R-904）
	compactConfirmGrace       time.Duration                                                                     // 测试注入：检查点落盘复核宽限期（R-904）
	compactStateNoteFn        func(ctx context.Context, key, source string) (string, error)                     // 测试注入：压缩恢复读取 stateNote（R-904）
	writeDirs                 map[string]string                                                                 // 规范化写代码目录 → 占用的会话键（R-627）
	managed             map[string]*managedProc                                                           // 本机纸鸢托管会话进程表（agy acp / codex tailer，R-639）
	pendingPerms        map[string]*pendingPerm                                                           // 待用户审批的 agy acp 授权请求（R-639）
	shuttingDown        bool                                                                              // daemon 正在优雅重启/退出（R-639）
	acpStarter          func(ctx context.Context, opts relay.StartACPOpts) (*relay.ACPClient, error)      // 测试注入：ACP 启动器（R-639）
	shutdownGrace       time.Duration                                                                     // 测试注入：关闭等待宽限期（默认 15s，R-639）
	cancelFlush         time.Duration                                                                     // 测试注入：取消刷盘等待（默认 2s，R-639）
	procAliveFn         func(pid int, procStart string) bool                                              // 测试注入：进程存活检查（R-639）
	agyStopSeq          map[string]uint64                                                                 // 会话键 → 已上送 hub 的 agy 顶层 Stop/Interrupt 计数（托管会话补发 Stop 去重，R-710）
	agyStopInflight     map[string]int                                                                    // 会话键 → 进门还没处理完的 agy Stop hook 数（R-710）
	agyRoundBase        map[string]uint64                                                                 // 会话键 → agy 顶层最近一个回合开始（UserPromptSubmit）时的 Stop 计数：一次托管 prompt 里 agy 会跑多个回合，补发只看最后一个回合（R-749）
	managedStopGrace    time.Duration                                                                     // 测试注入：prompt 返回后等 hook Stop 的宽限期（默认 1s，R-710）
	managedStopMaxWait  time.Duration                                                                     // 测试注入：有在途 Stop hook 时最多等多久（默认 10s，R-710）
	closeOnce           sync.Once
	watchMu             sync.Mutex
	closed              bool
	closedCh            chan struct{}
	watchWG             sync.WaitGroup
}

type toolUse struct {
	session string
	agent   string // 子任务的 agent_id；会话主线程为空（R-191）
	at      time.Time
	tell    bool // 是一次 ks team tell 命令（按 ppid 认会话时据此认出发消息的子任务）
}

// sessionInfo 缓存每个会话不常变化的信息。
type sessionInfo struct {
	client     string
	terminal   string // 所属终端窗口名（tmux 会话:窗口名或终端应用名，R-644）
	model      string
	transcript string // 对话记录文件；ks wait 开始时从这里读最新一段回复（R-117）
	cwd        string // 最近一次事件的工作目录（记后台进程属于哪个项目，R-209）
	profile    profile.Info
	profileSet bool
}

// New 创建 daemon。
func New(cfg Config, log *slog.Logger) (*Daemon, error) {
	if err := os.MkdirAll(Home(), 0o700); err != nil {
		return nil, err
	}
	q, err := openQueue(filepath.Join(Home(), "daemon.db"))
	if err != nil {
		return nil, err
	}
	cfg.HubURL = normHubURL(cfg.HubURL)
	cfg.OriginHubURL = normHubURL(cfg.OriginHubURL)
	hub, err := url.Parse(cfg.HubURL)
	if err != nil {
		return nil, fmt.Errorf("hub_url 无效：%w", err)
	}
	d := &Daemon{cfg: cfg, hubParsed: hub, mainClient: newMainProbeClient(), saveConfigFn: SaveConfig, log: log, q: q, git: newGitCache(), commits: newCommitScan(), kick: make(chan struct{}, 1), accelKick: make(chan struct{}, 1), sessions: map[string]*sessionInfo{}, toolUses: map[string]toolUse{}, instances: map[string]string{}, dshInst: map[string]map[string]bool{}, seeded: map[string][]string{}, lostPending: map[string]protocol.SessionInstance{}, recovered: make(chan struct{}), latest: map[string]string{}, staleWarn: map[string]bool{}, waiting: map[string]int64{}, waitCtx: map[string]context.Context{}, parkedWait: map[string]int64{}, waitDelivering: map[string]int{}, pendingWaitDelivery: map[string]string{}, keepOnline: map[string]time.Time{}, stopBlocks: map[string]int{}, liteRound: map[string]string{}, heldReply: map[string]string{}, liveCtx: map[string]protocol.SessionContext{}, ctxRelayTier: map[string]int{}, tools: newToolsState(), tasks: newTaskState(), direct: make(chan protocol.Envelope, 8), orphanKick: make(chan struct{}, 1), assetKick: make(chan struct{}, 1), agyTurns: map[string]*agyTurnState{}, agySubs: map[string]*agySubInfo{}, agyPendingSubs: map[string][]*agySubInfo{}, agyDeferred: map[string]*agyDeferredSession{}, agyMCP: map[string][]*agyPendingMCP{}, codexQueueEligible: map[string]bool{}, sessionHookState: map[string]string{}, managed: map[string]*managedProc{}, pendingPerms: map[string]*pendingPerm{}, closedCh: make(chan struct{})}
	d.toolCond = sync.NewCond(&d.mu)
	d.accel = newAccelState()
	d.accel.onDown = func(base, reason string) {
		d.log.Warn("加速地址暂不可用，约 10 分钟内设备文件改走主地址", "accel", base, "reason", reason)
	}
	d.accel.onChange = func(st protocol.DeviceAccel) {
		d.reportAccel(st)
		d.kickAccel()
	}
	if d.usage, err = openUsage(q.db); err != nil {
		q.close()
		return nil, fmt.Errorf("打开用量记录失败：%w", err)
	}
	if d.shells, err = openShells(q.db); err != nil {
		q.close()
		return nil, fmt.Errorf("打开后台命令记录失败：%w", err)
	}
	if d.liveMsgs, err = openLiveMessages(q.db, nil, d.wake); err != nil {
		q.close()
		return nil, fmt.Errorf("打开实时消息监听失败：%w", err)
	}
	d.usage.onLine = d.shells.transcriptLine
	d.usage.onContext = d.noteContext
	d.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			if target := d.currentHubParsed(); target != nil {
				r.SetURL(target)
			} else {
				r.SetURL(hub)
			}
			r.Out.URL.Path = "/api" + r.In.URL.Path // /agent/... → /api/agent/...
			r.Out.URL.RawPath = ""
			if r.In.URL.RawPath != "" { // 转义过的路径（如带 / 的文档素材 id「lore:势力/北境.md」，R-586）原样转发，不把 %2F 拆成两段
				r.Out.URL.RawPath = "/api" + r.In.URL.RawPath
			}
			r.Out.Header.Set("Authorization", "Bearer "+cfg.Token)
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, "无法连接 Kitestring Hub："+err.Error(), http.StatusBadGateway)
		},
	}
	return d, nil
}

// Close 停止后台观察协程并关闭 daemon.db（幂等），避免进程退出或 Windows 测试清理时残留文件句柄。
func (d *Daemon) Close() error {
	var closeErr error
	d.closeOnce.Do(func() {
		d.watchMu.Lock()
		d.closed = true
		if d.closedCh != nil {
			close(d.closedCh)
		}
		d.watchMu.Unlock()
		d.watchWG.Wait()
		if d.liveMsgs != nil {
			d.liveMsgs.close()
		}
		if d.q != nil {
			closeErr = d.q.close()
		}
	})
	return closeErr
}

func (d *Daemon) isClosed() bool {
	d.watchMu.Lock()
	defer d.watchMu.Unlock()
	return d.closed
}

// goWatch 在 daemon 尚未关闭时以 watchWG 跟踪启动后台协程，确保 Close() 在关库前等其退出。
func (d *Daemon) goWatch(fn func()) bool {
	d.watchMu.Lock()
	if d.closed {
		d.watchMu.Unlock()
		return false
	}
	d.watchWG.Add(1)
	d.watchMu.Unlock()
	go func() {
		defer d.watchWG.Done()
		fn()
	}()
	return true
}

// Run 启动 daemon，阻塞直到 ctx 结束。
func (d *Daemon) Run(ctx context.Context) error {
	defer d.Close()
	sock := SocketPath()
	if c, err := net.DialTimeout("unix", sock, 300*time.Millisecond); err == nil {
		c.Close()
		return errors.New("已有 daemon 在运行：" + sock)
	}
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	_ = os.Chmod(sock, 0o600)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook", d.handleHook)
	mux.HandleFunc("GET /status", d.handleStatus)
	mux.HandleFunc("GET /instance", d.handleInstance)
	mux.HandleFunc("GET /session", d.handleSessionLookup)
	mux.HandleFunc("GET /wait", d.handleWait)
	mux.HandleFunc("GET /wait/check", d.handleWaitCheck)
	mux.HandleFunc("POST /context/sync", d.handleContextSync)
	// 插件直接上报的 token 用量（目前是 DSH）：写进同一个 usage_minutes 表，随原有批次发给 Hub。
	mux.HandleFunc("POST /usage", d.handleUsage)
	mux.Handle("/agent/", d.watchTools(d.proxy))
	// 文件上传下载可走加速地址（R-554），失败改主地址
	fileProxy := d.watchTools(http.HandlerFunc(d.handleFileProxy))
	mux.Handle("POST /agent/files", fileProxy)
	mux.Handle("GET /agent/files/{id}", fileProxy)
	mux.Handle("POST /agent/prototypes", fileProxy)
	mux.Handle("POST /agent/assets/files", fileProxy)
	// 资源库推送（R-351）：文件先进本机暂存区和队列，Hub 连不上时补传
	mux.HandleFunc("POST /assets/push", d.handleAssetPush)
	mux.HandleFunc("GET /assets/queue", d.handleAssetQueue)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	if !testing.Testing() {
		if updated, rerr := install.RefreshDSHPluginIfInstalled(); rerr != nil {
			d.log.Warn("刷新本机 DSH 插件副本失败", "err", rerr)
		} else if updated {
			d.log.Info("已同步更新本机 DSH 插件副本")
		}
	}
	if shouldStartHTTPBridge() {
		bridgePath := HTTPBridgePath()
		if _, info, cleanup, berr := startHTTPBridge(mux, bridgePath); berr != nil {
			d.log.Warn("启动本机回环 HTTP 通道失败（不影响 daemon.sock）", "err", berr)
		} else {
			defer cleanup()
			d.log.Info("本机回环 HTTP 通道已启动", "url", info.URL, "file", bridgePath)
		}
	}
	d.log.Info("daemon 已启动", "socket", sock, "hub", d.currentHubURL())
	go d.watchInstances(ctx)
	go d.watchTasks(ctx)
	go d.watchUsage(ctx)
	if d.liveMsgs != nil {
		go d.liveMsgs.run(ctx)
	}
	go d.watchAssets(ctx)
	go d.watchCodexQueueWakes(ctx)
	go d.watchCompactRequests(ctx)
	d.noteRecoverKeys(d.q.managedListActive()) // 先同步记下，接回协程开始前定时核对就认得出（R-677）
	go func() {
		d.recoverManagedSessions(ctx)
		d.reconcileCompactOnStartup()
		d.markRecovered()
	}()

	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := d.session(ctx)
		d.setConnected(false)
		if ctx.Err() != nil {
			break
		}
		if d.takeSwitchReconnect() {
			backoff = time.Second
			continue
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		d.log.Warn("与 Hub 的连接中断，稍后重连", "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
	d.shutdownManagedSessions()
	return nil
}

// SetClaimDecisionForTest 注入测试用领取钩子（在无真实 Hub 的单测中模拟原子领取）。
func (d *Daemon) SetClaimDecisionForTest(fn func(ctx context.Context, dec protocol.Decision, key, inst, claimToken string) (protocol.Decision, bool, string, error)) {
	d.mu.Lock()
	d.claimDecisionFn = fn
	d.mu.Unlock()
}

func (d *Daemon) setConnected(v bool) {
	d.mu.Lock()
	d.connected = v
	if !v {
		d.codexWakeSent = nil
	} else if d.toolCond != nil {
		d.toolCond.Broadcast()
	}
	d.mu.Unlock()
}

func (d *Daemon) isConnected() bool {
	d.mu.Lock()
	v := d.connected
	d.mu.Unlock()
	return v
}

// session 维持一次 WebSocket 连接，直到出错。
func (d *Daemon) session(ctx context.Context) error {
	hubBase := d.currentHubURL()
	wsURL := strings.Replace(hubBase, "http", "ws", 1) + "/api/device/ws"
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	ws, resp, err := websocket.Dial(dctx, wsURL, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + d.cfg.Token}}})
	cancel()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			err = errors.New("设备 token 无效或已吊销")
		}
		d.rollbackMainSwitch(err)
		return err
	}
	ws.SetReadLimit(4 << 20)
	defer ws.CloseNow()
	cctx, ccancel := context.WithCancel(ctx)
	defer ccancel()
	d.setSessionCancel(ccancel)
	defer d.setSessionCancel(nil)

	host, _ := os.Hostname()
	acc := d.accel.report()
	rt := d.routeReport()
	if err := wsjson.Write(cctx, ws, protocol.Envelope{Type: protocol.MsgHello, Hello: &protocol.Hello{Version: version.Version, Hostname: host, Platform: runtime.GOOS + "/" + runtime.GOARCH, Capabilities: []string{protocol.CapWakeSession, protocol.CapDeviceRoute, protocol.CapKillSession, protocol.CapAutoSession, protocol.CapManagedACP, protocol.CapManagedEnd, protocol.CapRexLaunch, protocol.CapRexInstall, protocol.CapCodexQueue, protocol.CapAgyCompact, protocol.CapMessageClaim, protocol.CapCodexQueueStatusAck, protocol.CapCodexRexLaunchOpts, protocol.CapDSHBridge}, Accel: &acc, Route: &rt}}); err != nil {
		d.rollbackMainSwitch(err)
		return err
	}
	d.commitMainSwitch()
	d.setConnected(true)
	d.log.Info("已连接 Hub", "hub", hubBase)
	d.resendOrphans()
	d.resendPendingPerms()
	d.resendRexBinds()
	d.resendCodexQueueResults()
	d.reportCompactCaps()
	d.resendCompactResults()
	go d.checkManagedAfterRecover(cctx) // 接回的托管会话里 Hub 已记为结束的，收掉（R-677）
	d.kickAssets()
	d.usage.reset()
	d.shells.reset()
	go d.watchAccel(cctx)
	go d.watchAgyQuota(cctx)
	go d.watchDeviceTools(cctx)

	readErr := make(chan error, 1)
	acked := make(chan struct{}, 1)
	go func() {
		for {
			var e protocol.Envelope
			if err := wsjson.Read(cctx, ws, &e); err != nil {
				readErr <- err
				return
			}
			d.handleHubMsg(e)
			if e.Type == protocol.MsgAck {
				select {
				case acked <- struct{}{}:
				default:
				}
			}
		}
	}()

	inflight := false
	flush := time.NewTicker(5 * time.Second)
	defer flush.Stop()
	for {
		if !inflight {
			events, deliveries, err := d.q.pending(200)
			if err != nil {
				return err
			}
			if len(events) > 0 || len(deliveries) > 0 {
				env := protocol.Envelope{Type: protocol.MsgEvents, Events: events}
				if len(events) == 0 {
					env = protocol.Envelope{Type: protocol.MsgDelivered, Delivered: deliveries}
				} else if len(deliveries) > 0 {
					// 事件与回执分两条发送，回执紧随其后
					if err := wsjson.Write(cctx, ws, env); err != nil {
						return err
					}
					env = protocol.Envelope{Type: protocol.MsgDelivered, Delivered: deliveries}
				}
				if err := wsjson.Write(cctx, ws, env); err != nil {
					return err
				}
				inflight = true
			}
		}
		select {
		case err := <-readErr:
			return err
		case <-acked:
			inflight = false
		case <-d.kick:
		case e := <-d.direct:
			if err := wsjson.Write(cctx, ws, e); err != nil {
				return err
			}
		case <-flush.C:
			d.resendRexBinds()
			d.resendCodexQueueResults()
			d.resendCompactResults()
			inflight = false // 超时未收到回执则重发（Hub 幂等）
		}
	}
}

func (d *Daemon) handleHubMsg(e protocol.Envelope) {
	switch e.Type {
	case protocol.MsgAck:
		if err := d.q.ack(e.Ack); err != nil {
			d.log.Warn("清理已确认消息失败", "err", err)
		}
	case protocol.MsgLaunchAck:
		d.ackRexBinds(e.Ack)
	case protocol.MsgCodexQueueAck:
		d.ackCodexQueueResults(e.Ack)
	case protocol.MsgCodexQueueEligible:
		d.mu.Lock()
		if e.CodexQueueEligible == nil {
			d.codexQueueEligible = map[string]bool{}
		} else {
			d.codexQueueEligible = e.CodexQueueEligible
		}
		d.mu.Unlock()
	case protocol.MsgCodexQueueWake:
		if e.CodexQueueWake != nil {
			req := *e.CodexQueueWake
			d.goWatch(func() { d.handleCodexQueueWake(req) })
		}
	case protocol.MsgCompactEligible:
		d.handleCompactEligible(e.CompactEligible)
	case protocol.MsgCompactSession:
		if e.CompactSession != nil {
			req := *e.CompactSession
			d.goWatch(func() { d.handleCompactSession(req) })
		}
	case protocol.MsgCompactCancel:
		if e.CompactCancel != nil {
			req := *e.CompactCancel
			d.goWatch(func() { d.handleCompactCancel(req) })
		}
	case protocol.MsgCompactResultAck:
		d.ackCompactResults(e.Ack)
	case protocol.MsgUsageAck:
		d.usage.acked(e.Ack)
	case protocol.MsgShellsAck:
		d.shells.acked(e.Ack)
	case protocol.MsgDecisions:
		keepClaims := make(map[string]bool, len(e.Decisions))
		for _, dec := range e.Decisions {
			for _, f := range dec.Files {
				go d.fetchAttachment(f)
			}
			if !dec.Delivered {
				keepClaims[dec.ID] = true
				// Hub 认为待接收：若本机已有注入记录但 Hub 未收到回执，保留记录；
				// 若 Hub 已收到过回执又重新置为待接收（改答 / 重发），则清除记录以便再次注入。
				if d.q.wasDelivered(dec.ID, dec.SessionKey) && !d.deliveryPending(dec.ID) {
					d.q.forgetDelivered(dec.ID)
				}
			}
		}
		if d.q != nil {
			d.q.pendingClaimsPrune(keepClaims)
		}
		d.mu.Lock()
		d.decisions = e.Decisions
		d.decisionsSeq++
		d.toolCond.Broadcast() // 唤醒挂起等待的 ks wait
		var stopKeys []string
		wakeKeys := map[string]bool{}
		for _, dec := range e.Decisions {
			if dec.SessionKey == "" {
				continue
			}
			if dec.Kind == "role" && dec.Question == protocol.StopQuestion {
				stopKeys = append(stopKeys, dec.SessionKey)
			}
			if !dec.Delivered && !dec.Quiet && strings.HasPrefix(dec.SessionKey, protocol.ToolAgy+":") && d.managed[dec.SessionKey] != nil {
				wakeKeys[dec.SessionKey] = true
			}
		}
		d.mu.Unlock()
		for _, k := range stopKeys {
			d.handleCompactCancel(protocol.CompactCancelReq{SessionKey: k, Reason: "会话已收到停下提醒，停止意图优先，已取消压缩申请"})
		}
		for k := range wakeKeys {
			key := k
			d.goWatch(func() { d.maybeWakeManagedAgyForDecisions(key) })
		}
	case protocol.MsgSessions:
		d.seedInstances(e.Sessions)
		if d.queueLostCheck(e.Sessions) {
			go d.checkLostAfterRecover()
		}
	case protocol.MsgManagedEnded:
		if len(e.ManagedKeys) > 0 {
			go d.handleManagedEnded(e.ManagedKeys)
		}
	case protocol.MsgStopProc:
		if e.StopProc != nil {
			go d.handleStop(*e.StopProc)
		}
	case protocol.MsgKillSession:
		if e.KillSession != nil {
			go d.handleKillSession(*e.KillSession)
		}
	case protocol.MsgGitCheck:
		if e.GitCheck != nil {
			go func(q protocol.GitCheck) {
				res := checkGit(q)
				d.sendDirect(protocol.Envelope{Type: protocol.MsgGitResult, GitResult: &res})
			}(*e.GitCheck)
		}
	case protocol.MsgProbeTools:
		if e.ProbeTools != nil {
			go d.handleProbeTools(*e.ProbeTools)
		}
	case protocol.MsgStartSession:
		if e.StartSession != nil {
			go func(q protocol.StartSessionReq) {
				res := d.handleStartSession(q)
				d.sendDirect(protocol.Envelope{Type: protocol.MsgStartResult, StartResult: &res})
			}(*e.StartSession)
		}
	case protocol.MsgRexInstall:
		if e.RexInstall != nil {
			go d.handleRexInstall(*e.RexInstall)
		}
	case protocol.MsgProbeDirs:
		if e.ProbeDirs != nil {
			go func(q protocol.ProbeDirsReq) {
				res := d.handleProbeDirs(q)
				d.sendDirect(protocol.Envelope{Type: protocol.MsgProbeDirsResult, ProbeDirsResult: &res})
			}(*e.ProbeDirs)
		}
	case protocol.MsgPermReply:
		if e.PermReply != nil {
			go d.handlePermReply(*e.PermReply)
		}
	case protocol.MsgPromptSession:
		if e.PromptSession != nil {
			go d.handlePromptSession(*e.PromptSession)
		}
	case protocol.MsgCancelTurn:
		if e.CancelTurn != nil {
			go d.handleCancelTurn(*e.CancelTurn)
		}
	case protocol.MsgRoles:
		d.mu.Lock()
		d.roles = e.Roles
		d.mu.Unlock()
		d.reportCompactCaps()
	case protocol.MsgKeepOnline:
		d.mu.Lock()
		d.keepOnline = e.KeepOnline
		d.mu.Unlock()
	case protocol.MsgRolePrompts:
		d.mu.Lock()
		d.customPrompts = e.RolePrompts
		d.mu.Unlock()
	case protocol.MsgConfig:
		if e.Config != nil {
			d.mu.Lock()
			d.devCfg = *e.Config
			d.hasDevCfg = true
			d.mu.Unlock()
			d.accel.setBase(e.Config.AccelURL)
			d.kickAccel()
			if e.Config.HubID != "" || e.Config.MainURL != "" {
				d.handleMainConfig(e.Config.HubID, e.Config.MainURL)
			}
		}
	}
}

func (d *Daemon) kickAccel() {
	if d.accelKick == nil {
		return
	}
	select {
	case d.accelKick <- struct{}{}:
	default:
	}
}

func (d *Daemon) reportAccel(st protocol.DeviceAccel) {
	d.mu.Lock()
	ok := d.connected
	d.mu.Unlock()
	if !ok {
		return
	}
	cp := st
	d.sendDirect(protocol.Envelope{Type: protocol.MsgAccel, Accel: &cp})
}

// watchAccel 在连着 Hub 时，收到加速地址配置后主动探测一次，并在回退冷却到期后重探，使网页及时看到设备加速状态（R-554）。
func (d *Daemon) watchAccel(ctx context.Context) {
	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer = nil
		}
	}
	defer stopTimer()
	for {
		stopTimer()
		need, wait := d.accel.probeDue()
		if need {
			_ = d.accel.pick(ctx)
			if ctx.Err() != nil {
				return
			}
			_, wait = d.accel.probeDue()
		}
		var tc <-chan time.Time
		if wait > 0 {
			timer = time.NewTimer(wait)
			tc = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case <-d.accelKick:
		case <-tc:
		}
	}
}

func (d *Daemon) deliveryPending(decisionID string) bool {
	var n int
	_ = d.q.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE id = ?`, "delivered:"+decisionID).Scan(&n)
	return n > 0
}

func (d *Daemon) wake() {
	select {
	case d.kick <- struct{}{}:
	default:
	}
}

func (d *Daemon) handleStatus(w http.ResponseWriter, _ *http.Request) {
	qSize := d.q.size()
	d.mu.Lock()
	publicURL := strings.TrimSuffix(strings.TrimSpace(d.devCfg.PublicURL), "/")
	hasDevCfg := d.hasDevCfg
	st := map[string]any{
		"connected":     d.connected,
		"hub":           normHubURL(d.cfg.HubURL),
		"public_url":    publicURL,
		"queue":         qSize,
		"decisions":     len(d.decisions),
		"decisions_seq": d.decisionsSeq,
		"version":       version.Version,
	}
	d.mu.Unlock()
	if publicURL == "" && hasDevCfg {
		st["public_url_hint"] = protocol.PublicURLStatusHint
	}
	st["accel"] = d.accel.status() // 设备文件是否在用加速地址（R-554）
	st["route"] = d.routeReport()  // 主地址与未切换状态（R-554）
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

// handleHook 处理一次 hook 调用：构造事件入队，并返回需要注入的上下文。必须快速返回。
func (d *Daemon) handleHook(w http.ResponseWriter, r *http.Request) {
	var req protocol.HookRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ev, ok := d.buildEvent(req)
	if ok {
		d.noteRexLaunchHook(req, ev)
		d.noteSessionHookState(ev)
	}
	stopPushed := false // agy 顶层 Stop/Interrupt 已上送 hub（被拦下继续的不算）
	if ok && isAgyTopStopEvent(ev) {
		// 托管 agy 会话在 prompt 返回时据此判断本轮 hub 是否已收到 Stop，没收到才补发（R-710）
		stopKey := protocol.SessionKey(ev.Tool, ev.SessionID)
		d.agyStopBegin(stopKey)
		defer func() { d.agyStopEnd(stopKey, stopPushed) }()
	}
	if ok && ev.AgentID == "" && ev.Name == "UserPromptSubmit" && d.liveMsgs != nil {
		d.liveMsgs.noteTurnStart(protocol.SessionKey(ev.Tool, ev.SessionID))
	}
	if ok && ev.Tool == protocol.ToolAgy && ev.AgentID == "" && ev.Name == "UserPromptSubmit" {
		// agy 的一个新回合（后台任务通知、ks wait 送来的消息都会在同一次托管 prompt 里开新回合）：补发去重的基准从这里重算（R-749）
		d.agyRoundBegin(protocol.SessionKey(ev.Tool, ev.SessionID))
		d.noteAgyTurnStarted(protocol.SessionKey(ev.Tool, ev.SessionID))
	}
	rawEvent := req.Event
	if rawEvent == "" {
		rawEvent = firstNonEmptyString(req.Payload, "hook_event_name", "hookEventName")
	}
	if !ok {
		// Antigravity 同轮折叠后的 PreInvocation / PostInvocation 也允许注入分级上下文提醒（R-426），避免长轮次未 Stop 时延迟提醒。
		if req.Tool == protocol.ToolAgy && agyHookAcceptsContext(rawEvent) {
			cid := firstNonEmptyString(req.Payload, "conversation_id", "conversationId", "session_id", "sessionId")
			if cid != "" {
				key := protocol.SessionKey(protocol.ToolAgy, cid)
				d.mu.Lock()
				_, isSub := d.agySubs[cid]
				_, isDeferred := d.agyDeferred[cid]
				compacting := d.isCompactRunningLocked(key)
				d.mu.Unlock()
				rootCID := extractAgyRootConversationID(req.Payload, req.Env)
				if !isSub && !isDeferred && !compacting && (rootCID == "" || rootCID == cid) {
					if rem := d.contextRelayReminder(key, protocol.ToolAgy); rem != "" {
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(protocol.HookResponse{Context: rem})
						return
					}
				}
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if d.noteInstance(protocol.SessionKey(ev.Tool, ev.SessionID), ev) {
		// 较早的终端（R-70）：事件照常上报（Hub 不据此改状态），但不领活、不拦结束，只提醒一次
		ev.Tools = d.toolsForEvent(protocol.SessionKey(ev.Tool, ev.SessionID))
		if err := d.q.pushEvent(ev); err != nil {
			d.log.Warn("事件入队失败", "err", err)
		}
		d.wake()
		ctxNote := ""
		if ev.Tool != protocol.ToolAgy {
			ctxNote = d.staleNote(ev.Instance)
		} else {
			rawAgyEvent := req.Event
			if rawAgyEvent == "" {
				rawAgyEvent = firstNonEmptyString(req.Payload, "hook_event_name", "hookEventName")
			}
			if agyHookAcceptsContext(rawAgyEvent) {
				ctxNote = d.staleNote(ev.Instance)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.HookResponse{Context: ctxNote})
		return
	}
	if deny := d.discardedWaitDeny(ev, req.Payload); deny != "" {
		// ks wait 的输出被丢弃（重定向到 /dev/null 或 & 脱离）：直接拦下并说明正确挂法（R-666）。
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.HookResponse{Deny: deny})
		return
	}
	if deny := d.duplicateWaitDeny(ev, req.Payload); deny != "" {
		// 同会话已有存活的 ks wait：在 PreToolUse 直接拦截重复调用，沿用旧等待，避免踢掉旧等待造成空唤醒（R-435）。
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.HookResponse{Deny: deny})
		return
	}
	fullyIdleVal, fullyIdleKnown := req.Payload["fullyIdle"].(bool)
	block := d.stopNotice(ev) // 用户让它停下（R-291）：运行中的会话在这一轮结束时收到停下提醒
	if block == "" {
		block = d.stopGuardWithIdle(ev, fullyIdleKnown, fullyIdleVal)
	}
	if block != "" {
		// 这一轮没有真正结束，不上报 Stop（否则网页会闪一下“等你回复”，还会推送通知）。
		// 被拦下时的正文不再仅留内存（否则新输入、ks wait 或重启会吞掉），立即作为可见消息持久化上报（R-909）。
		d.emitBlockedStopReply(ev)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.HookResponse{Block: block})
		return
	}
	if ev.Name == "Stop" && ev.AgentID == "" && d.liveMsgs != nil {
		d.liveMsgs.scanKeyNow(protocol.SessionKey(ev.Tool, ev.SessionID))
	}
	if ev.Name == "Stop" || ev.Name == "Interrupt" {
		if ev.Tool == protocol.ToolAgy && ev.AgentID == "" {
			key := protocol.SessionKey(ev.Tool, ev.SessionID)
			d.mu.Lock()
			tp := ""
			if info := d.sessions[key]; info != nil {
				tp = info.transcript
			}
			d.finishAgyStopLocked(key, tp)
			d.mu.Unlock()
			if ev.Name == "Stop" && fullyIdleKnown {
				d.noteAgyFullyIdle(key, ev.Instance, fullyIdleVal)
			}
		}
	}
	if ev.Name == "Stop" {
		if ev.Tool == protocol.ToolCodex && ev.AgentID == "" {
			key := protocol.SessionKey(ev.Tool, ev.SessionID)
			d.cancelCodexZombieWaitOnStop(key)
			d.extendCodexQueueWakeOnStop(key)
		}
		// 常驻会话的 Stop 可能在宽限期里等了一会儿 ks wait 登记；这期间上报的 KsWait 时间更晚，
		// Stop 若仍用收到时的时间，到了 Hub 会被当成乱序的旧事件丢掉，状态停在“运行中”（R-108）。
		// ID 也要重取：上送队列按 ID（ULID，按生成时刻）排序，沿用收到时的 ID 会排在 KsWait 前面先发，
		// 到了 Hub 反倒是 KsWait 成了“更早的旧事件”被丢掉，挂着 ks wait 却显示等你回复。
		ev.Time = time.Now().UTC()
		ev.ID = eventID()
	}
	if ev.Name == "Stop" && ev.AgentID == "" && ev.Context > 0 {
		d.noteContext(protocol.SessionContext{
			Key:   protocol.SessionKey(ev.Tool, ev.SessionID),
			Used:  ev.Context,
			Max:   ev.ContextMax,
			Model: ev.Model,
		})
	}
	matchedWakeID, isWakeEcho := d.matchCodexQueueWake(&ev, str(req.Payload, "prompt"))
	ev.Tools = d.toolsForEvent(protocol.SessionKey(ev.Tool, ev.SessionID))
	if err := d.q.pushEvent(ev); err != nil {
		d.log.Warn("事件入队失败", "err", err)
	} else if isAgyTopStopEvent(ev) {
		stopPushed = true
	}
	injectCtx := d.injectionFor(ev, matchedWakeID)
	if isWakeEcho && injectCtx == "" {
		injectCtx = codexQueueNoPendingNote
	}
	resp := protocol.HookResponse{Context: injectCtx}
	if p := d.rolePrompt(ev); p != "" {
		resp.Context = p + resp.Context
	}
	if ev.Name == "UserPromptSubmit" {
		if note := d.toolsNote(protocol.SessionKey(ev.Tool, ev.SessionID)); note != "" {
			resp.Context = note + resp.Context
		}
		if note := d.activeWaitNote(ev); note != "" {
			if resp.Context != "" && !strings.HasSuffix(resp.Context, "\n") {
				resp.Context += "\n"
			}
			resp.Context += note
		}
	}
	if ev.AgentID == "" && hookAcceptsRelayReminder(ev.Tool, rawEvent, ev.Name) {
		if rem := d.contextRelayReminder(protocol.SessionKey(ev.Tool, ev.SessionID), ev.Tool); rem != "" {
			resp.Context += rem
		}
	}
	d.wake()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func str(p map[string]any, k string) string {
	if v, ok := p[k].(string); ok {
		return v
	}
	return ""
}

// intField 读 payload 里的数字（JSON 解出来是 float64；也容忍 int 与 json.Number）。
func intField(p map[string]any, k string) int {
	switch v := p[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

// buildEvent 把 hook 原始输入裁剪为上报事件（D3：不含对话与代码正文）。
func (d *Daemon) buildEvent(req protocol.HookRequest) (protocol.Event, bool) {
	p := req.Payload
	if req.Tool == protocol.ToolAgy {
		req.Event = normalizeAgyPayload(req.Event, p, req.Env)
	}
	sid := str(p, "session_id")
	if sid == "" || (req.Tool != protocol.ToolClaude && req.Tool != protocol.ToolCodex && req.Tool != protocol.ToolDSH && req.Tool != protocol.ToolAgy) {
		return protocol.Event{}, false
	}
	name := str(p, "hook_event_name")
	if name == "" {
		name = req.Event
	}
	key := protocol.SessionKey(req.Tool, sid)
	ev := protocol.Event{
		ID: eventID(), Time: time.Now().UTC(), Tool: req.Tool, Name: name, SessionID: sid,
		Cwd: devicePath(str(p, "cwd")), Model: str(p, "model"), Source: str(p, "source"), Reason: str(p, "reason"),
		ToolName: str(p, "tool_name"), ToolUseID: str(p, "tool_use_id"), NotifType: str(p, "notification_type"),
		PermMode: str(p, "permission_mode"), AgentType: str(p, "agent_type"), AgentID: str(p, "agent_id"),
	}
	if req.Tool == protocol.ToolAgy && strings.EqualFold(ev.Model, "auto") {
		ev.Model = ""
	}
	ev.TurnID = str(p, "turn_id")
	if ev.TurnID == "" {
		ev.TurnID = str(p, "prompt_id")
	}
	if req.Tool == protocol.ToolAgy {
		ev.Instance = d.agyInstance(req.PPID)
	} else {
		ev.Instance = d.agentInstance(req.PPID)
	}
	// DSH 插件直接走 HTTP，没有 hook 子进程；它自己报 Host 的 "进程号@启动时间"，
	// 进程消失时 watchInstances 会像 Claude / Codex 一样补发 SessionEnd。
	if req.Tool == protocol.ToolDSH {
		if inst := str(p, "instance"); inst != "" {
			ev.Instance = inst
		}
	}
	agyFoldedSkip := false
	var extraEvents []protocol.Event
	var agySub *agySubInfo
	var agyWakeTaskDesc string
	if req.Tool == protocol.ToolAgy {
		d.mu.Lock()
		var routedName string
		var routedExtra []protocol.Event
		var routedDrop bool
		agySub, routedName, routedExtra, routedDrop = d.routeAgyChildLocked(sid, name, ev.Instance, p, req.Env)
		d.mu.Unlock()
		if routedDrop {
			return protocol.Event{}, false
		}
		if agySub != nil {
			childInst := ev.Instance
			sid = agySub.parentSID
			key = agySub.parentKey
			name = routedName
			ev.Name = name
			ev.SessionID = sid
			ev.AgentID = agySub.childCID
			ev.AgentType = agySub.agentType()
			ev.Instance = ""
			if agySub.parentInst == "" && childInst != "" {
				d.mu.Lock()
				agySub.parentInst = childInst
				d.mu.Unlock()
			}
			d.mu.Lock()
			if pinfo := d.sessions[key]; pinfo != nil && pinfo.cwd != "" {
				ev.Cwd = pinfo.cwd
			}
			d.mu.Unlock()
			if name == "SubagentStart" {
				ev.ToolBrief = agySub.label()
				ev.Source = ""
				ev.Prompt = ""
			}
			if name == "SubagentStop" {
				ev.LastReply = summary.Truncate(agySubagentSummary(agySub, p), 1500)
			}
			if d.usage != nil && agySub.transcript != "" {
				d.usage.trackSubagent(key, agySub.childCID, agySub.transcript)
			}
			extraEvents = append(extraEvents, routedExtra...)
		} else if name == "PreInvocation" {
			d.mu.Lock()
			compacting := d.isCompactRunningLocked(key)
			if compacting {
				d.mu.Unlock()
				// 受控裸 /compact 执行期间的 PreInvocation 不生成普通用户轮次、不提前偷注待送达消息（R-904）。
				return protocol.Event{}, false
			}
			fold := d.foldAgyPreInvocationLocked(key, ev.Instance, p, str(p, "transcript_path"))
			d.mu.Unlock()
			if fold.skip {
				agyFoldedSkip = true
			} else {
				name = fold.event
				ev.Name = name
				if fold.source != "" {
					ev.Source = fold.source
				}
				if fold.prompt != "" && str(p, "prompt") == "" {
					p["prompt"] = fold.prompt
				}
				agyWakeTaskDesc = fold.wakeNoteHint
				if fold.emitCompact {
					extraEvents = append(extraEvents, protocol.Event{
						ID:        eventID(),
						Time:      time.Now().UTC(),
						Tool:      req.Tool,
						Name:      "PreCompact",
						SessionID: sid,
					})
				}
			}
		} else if (name == "Stop" || name == "Interrupt") && ev.AgentID == "" {
			d.mu.Lock()
			compacting := d.isCompactRunningLocked(key)
			if compacting {
				d.noteCompactStopHookLocked(key, p)
				d.mu.Unlock()
				// 受控裸 /compact 自身的 Stop 不渲染成普通用户回合结束，也不覆盖上一轮回复（R-904）。
				return protocol.Event{}, false
			}
			d.mu.Unlock()
		}
		if agySub == nil {
			// 一轮进行中送进去的网页消息：agy 当场回答后，把这段回答单独上报，时间线上才看得到（R-678）
			d.mu.Lock()
			extraEvents = append(extraEvents, d.takeAgyMidRepliesLocked(key, sid, str(p, "transcript_path"), time.Now())...)
			d.mu.Unlock()
		}
	}
	if ev.Instance != "" {
		d.mu.Lock()
		d.instances[ev.Instance] = key
		if req.Tool == protocol.ToolDSH || (req.Tool == protocol.ToolAgy && ev.AgentID == "") {
			d.noteDSHInstanceLocked(ev.Instance, key, name == "SessionEnd")
		}
		d.mu.Unlock()
	}
	if name == "SessionEnd" {
		d.closeManagedSession(key)
	}
	if name == "UserPromptSubmit" {
		raw := str(p, "prompt")
		text, auto := protocol.CleanPrompt(raw)
		ev.Prompt = summary.Truncate(text, protocol.PromptMax)
		if strings.TrimSpace(text) == RestartResumePrompt {
			ev.Source = protocol.SourceAuto
			ev.Wake = protocol.WakeKite
			ev.WakeNote = "后台服务重启，已发送「请检查现场继续」"
		}
		if !auto && ev.Source == "" && (protocol.IsRelaySpawnPrompt(text) || protocol.IsRelaySpawnPrompt(raw) || protocol.IsRelayWakePrompt(text) || protocol.IsRelayWakePrompt(raw)) {
			ev.Source = protocol.SourceRelay
		}
		if auto || ev.Source == protocol.SourceAuto {
			ev.Source = protocol.SourceAuto
			w, wn := protocol.AutoKind(raw)
			if w != "" {
				ev.Wake = w
			}
			if wn != "" {
				ev.WakeNote = wn
			}
			if agyWakeTaskDesc != "" && (ev.Wake == "" || ev.Wake == protocol.WakeBg) {
				ev.Wake = protocol.WakeBg
				ev.WakeNote = summary.Truncate(strings.Join(strings.Fields(agyWakeTaskDesc), " "), 80)
			} else if req.Tool == protocol.ToolAgy && ev.Wake == protocol.WakeAgent && agyUUIDStrictRe.MatchString(ev.WakeNote) {
				d.mu.Lock()
				if sub := d.agySubs[ev.WakeNote]; sub != nil {
					if lbl := sub.label(); lbl != "" {
						ev.WakeNote = lbl
					}
					if !sub.stopped {
						sub.stopped = true
						extraEvents = append(extraEvents, protocol.Event{
							ID:        eventID(),
							Time:      time.Now().UTC(),
							Tool:      req.Tool,
							Name:      "SubagentStop",
							SessionID: sub.parentSID,
							AgentID:   sub.childCID,
							AgentType: sub.agentType(),
							LastReply: summary.Truncate(agySubagentSummary(sub, nil), 1500),
						})
					}
				} else {
					// daemon 重启后内存 agySubs 已丢失：收到子代理回传唤醒消息时仍补发 SubagentStop 收口 Hub 侧残留任务（R-427）
					extraEvents = append(extraEvents, protocol.Event{
						ID:        eventID(),
						Time:      time.Now().UTC(),
						Tool:      req.Tool,
						Name:      "SubagentStop",
						SessionID: sid,
						AgentID:   ev.WakeNote,
					})
				}
				d.mu.Unlock()
			}
		}
	}
	if req.Tool == protocol.ToolAgy {
		switch name {
		case "PreToolUse":
			d.mu.Lock()
			d.rememberAgyMCPLocked(key, ev.AgentID, sid, ev.ToolName, p["tool_input"])
			if ev.ToolName == "invoke_subagent" {
				subInst := ev.Instance
				if subInst == "" && agySub != nil {
					subInst = agySub.parentInst
				}
				d.noteAgySubagentPreLocked(key, sid, subInst, p)
			}
			d.mu.Unlock()
		case "PostToolUse", "PostToolUseFailure":
			d.mu.Lock()
			d.releaseAgyMCPLocked(key, ev.ToolName, p["tool_input"])
			if ev.ToolName == "invoke_subagent" {
				if ev.Name == "PostToolUseFailure" || str(p, "error") != "" {
					d.discardAgySubagentPreLocked(sid, p)
				} else if sub := d.noteAgySubagentToolLocked(key, sid, str(p, "transcript_path"), p, req.Env); sub != nil {
					if !sub.startedSent {
						sub.startedSent = true
						extraEvents = append(extraEvents, protocol.Event{
							ID:        eventID(),
							Time:      time.Now().UTC(),
							Tool:      req.Tool,
							Name:      "SubagentStart",
							SessionID: sid,
							AgentID:   sub.childCID,
							AgentType: sub.agentType(),
							ToolBrief: sub.label(),
						})
					}
					if d.usage != nil && sub.transcript != "" {
						d.usage.trackSubagent(key, sub.childCID, sub.transcript)
					}
				}
			} else if ev.ToolName == "manage_subagents" && ev.Name == "PostToolUse" && str(p, "error") == "" {
				extraEvents = append(extraEvents, d.handleAgyManageSubagentsLocked(key, sid, p)...)
			}
			d.mu.Unlock()
		case "SubagentStop":
			// 子代理自己的 Stop 已在 routeAgyChildLocked 中准确路由并标记 stopped，
			// 不能再进 findAgySubagentStopLocked 兜底，否则会误把其他仍在跑的兄弟子代理标成已停止。
			if agySub == nil {
				d.mu.Lock()
				sub := d.findAgySubagentStopLocked(key, p)
				d.mu.Unlock()
				if sub != nil {
					if ev.AgentID == "" {
						ev.AgentID = sub.childCID
					}
					if ev.AgentType == "" {
						ev.AgentType = sub.agentType()
					}
					if ev.LastReply == "" {
						ev.LastReply = summary.Truncate(agySubagentSummary(sub, p), 1500)
					}
					if d.usage != nil && sub.transcript != "" {
						d.usage.trackSubagent(key, sub.childCID, sub.transcript)
					}
				}
			}
		}
	}
	if name == "PreToolUse" && ev.ToolUseID != "" && strings.HasPrefix(ev.ToolName, "mcp__") {
		d.rememberToolUse(ev.ToolUseID, toolUse{session: key, agent: ev.AgentID})
	}
	if name == "PreToolUse" && ev.ToolUseID != "" && isShellTool(ev.ToolName) {
		if in, ok := p["tool_input"].(map[string]any); ok {
			cmd := shellCommand(in)
			if strings.Contains(cmd, "team tell") || strings.Contains(cmd, "team broadcast") {
				d.rememberToolUse(ev.ToolUseID, toolUse{session: key, agent: ev.AgentID, tell: true})
			}
		}
	}
	if name == "PreToolUse" || name == "PermissionRequest" {
		if in, ok := p["tool_input"].(map[string]any); ok {
			ev.ToolBrief = toolBrief(ev.ToolName, in)
		}
	}
	ev.Git = d.git.get(ev.Cwd)
	// 新提交（R-156）：一轮结束、跑完命令、会话开始时看一眼 HEAD 有没有变
	if ev.Git != nil && ev.Git.Available && (name == "Stop" || name == "SessionStart" || name == "PostToolUse" && isShellTool(ev.ToolName)) {
		ev.Commits = d.commits.scan(ev.Git.Root)
	}

	d.mu.Lock()
	info := d.sessions[key]
	if info == nil {
		info = &sessionInfo{}
		d.sessions[key] = info
	}
	cfg := d.devCfg
	needClient := info.client == ""
	needTerminal := ev.AgentID == "" && (info.terminal == "" || name == "SessionStart")
	needModel := ev.Model == "" && (req.Tool == protocol.ToolClaude || req.Tool == protocol.ToolAgy) && ((ev.AgentID == "" && (info.model == "" || name == "Stop" || name == "PreInvocation")) || info.model == "")
	tpHint := str(p, "transcript_path")
	if tpHint == "" || ev.AgentID != "" {
		if info.transcript != "" {
			tpHint = info.transcript
		}
	}
	d.mu.Unlock()

	// 以下几项需要读进程或文件，放在锁外。
	client, terminal, model := "", "", ""
	if needClient {
		client = detectClient(req)
	}
	if needTerminal {
		terminal = detectTerminal(req, ev.Instance)
	}
	// DSH 插件直接走 HTTP，没有 hook 子进程可供推断；客户端形态由插件自己给（web / desktop）。
	if req.Tool == protocol.ToolDSH {
		client = str(p, "client")
	}
	if needModel {
		if req.Tool == protocol.ToolAgy {
			_, _, model = agyTranscriptMeta(tpHint)
		} else {
			model = claudeModel(tpHint)
		}
	}

	d.mu.Lock()
	if client != "" {
		info.client = client
	}
	if terminal != "" && ev.AgentID == "" {
		info.terminal = terminal
	}
	if model != "" && (ev.AgentID == "" || info.model == "") {
		info.model = model
	}
	if tp := str(p, "transcript_path"); tp != "" && ev.AgentID == "" {
		info.transcript = tp
	}
	transcript := info.transcript
	if ev.Cwd != "" && ev.AgentID == "" {
		info.cwd = ev.Cwd
	}
	ev.Client = info.client
	ev.Terminal = info.terminal
	if req.Tool == protocol.ToolClaude {
		if !info.profileSet {
			home, _ := os.UserHomeDir()
			info.profile, info.profileSet = profile.Resolve(home, req.Env["CLAUDE_CONFIG_DIR"]), true
		}
		ev.Profile, ev.ProfileDir, ev.Launcher = info.profile.Name, info.profile.Dir, info.profile.Launcher
	}
	if ev.Model == "" {
		ev.Model = info.model
	}
	d.mu.Unlock()
	if agyFoldedSkip {
		if d.usage != nil {
			d.usage.track(key, transcript)
		}
		if d.liveMsgs != nil && ev.AgentID == "" && transcript != "" {
			d.liveMsgs.track(key, req.Tool, transcript, ev.Instance, name)
		}
		return protocol.Event{}, false
	}
	if name == "Stop" {
		ev.BgTasks, ev.BgBrief = backgroundTasks(p)
		if ev.BgTasks == 0 && req.Tool == protocol.ToolAgy {
			if fullyIdle, ok := p["fullyIdle"].(bool); ok {
				if !fullyIdle {
					shellN, shellBrief := d.shells.runningInfo(key)
					d.mu.Lock()
					subN, subBrief := d.activeAgySubsLocked(key)
					d.mu.Unlock()
					total := shellN + subN
					if total == 0 {
						total = 1
					}
					brief := shellBrief
					if brief == "" {
						brief = subBrief
					}
					ev.BgTasks = total
					ev.BgBrief = summary.Truncate(strings.Join(strings.Fields(brief), " "), 80)
				} else if ev.AgentID == "" {
					// Antigravity 明确上报 fullyIdle=true：已无在跑的子任务或后台任务，收口本机与 Hub 侧残留幽灵子任务（R-427）
					d.mu.Lock()
					d.markAllAgySubsStoppedLocked(key)
					d.mu.Unlock()
					extraEvents = append(extraEvents, protocol.Event{
						ID:        eventID(),
						Time:      time.Now().UTC(),
						Tool:      protocol.ToolAgy,
						Name:      "SubagentStop",
						SessionID: sid,
						AgentID:   "*",
					})
				}
			}
		}
		if req.Tool == protocol.ToolDSH {
			// DSH 没有 transcript：上下文数字由插件在 Stop 里直接给。
			ev.Context, ev.ContextMax = intField(p, "context"), intField(p, "context_max")
		} else {
			ev.Context, ev.ContextMax = contextUsage(transcript)
		}
		// 这一轮的最后回复同步到 Hub，在会话详情里显示（R-109）；Claude Code 与 Codex 的 Stop 都带 last_assistant_message
		reply := strings.TrimSpace(str(p, "last_assistant_message"))
		if reply == "" && req.Tool == protocol.ToolAgy {
			reply = latestReply(transcript)
		}
		ev.Reply = summary.Truncate(reply, protocol.ReplyMax)
		// R-903 / R-904：agy 裸 /compact 在 Stop 时已落盘新 SYSTEM/CHECKPOINT/DONE，立即核验记账并标记压后重投，消除滞后 1 轮。
		if req.Tool == protocol.ToolAgy && ev.AgentID == "" && transcript != "" {
			d.mu.Lock()
			_, confirmedCP := d.checkAgyStopCheckpointLocked(key, ev.Instance, transcript)
			d.mu.Unlock()
			if confirmedCP {
				extraEvents = append(extraEvents, protocol.Event{
					ID:        eventID(),
					Time:      time.Now().UTC(),
					Tool:      req.Tool,
					Name:      "PreCompact",
					SessionID: sid,
				})
			}
		}
	}
	if name == "Stop" && cfg.SendLastReply {
		last := str(p, "last_assistant_message")
		if last == "" && req.Tool == protocol.ToolAgy {
			last = ev.Reply
		}
		ev.LastReply = summary.Truncate(last, 1500)
	}
	for i := range extraEvents {
		ex := &extraEvents[i]
		if ex.Cwd == "" {
			ex.Cwd = ev.Cwd
		}
		if ex.Client == "" {
			ex.Client = ev.Client
		}
		if ex.Model == "" {
			ex.Model = ev.Model
		}
		if ex.Git == nil {
			ex.Git = ev.Git
		}
		if ex.Name == "SubagentStart" {
			d.noteTaskEvent(key, p, ex)
		}
		if d.q != nil {
			if err := d.q.pushEvent(*ex); err != nil {
				d.log.Warn("事件入队失败", "err", err)
			}
		}
	}
	if len(extraEvents) > 0 {
		ev.ID = eventID()
		ev.Time = time.Now().UTC()
	}
	d.noteTaskEvent(key, p, &ev)
	d.shells.onHook(key, p, &ev)
	if d.usage != nil {
		if ev.AgentID == "" {
			d.usage.track(key, transcript)
		} else if req.Tool == protocol.ToolCodex {
			if tp := str(p, "transcript_path"); tp != "" && tp != transcript {
				d.usage.trackSubagentKind(key, ev.AgentID, usageCodex, tp)
			}
		}
	}
	if d.liveMsgs != nil && ev.AgentID == "" && transcript != "" {
		d.liveMsgs.track(key, req.Tool, transcript, ev.Instance, name)
	}
	return ev, true
}

// agentInstance 沿父进程向上找到运行 hook 的 Claude Code / Codex / Antigravity 进程，返回“进程号@启动时间”，
// 用来区分同一对话在多个终端打开（例如公司 SSH 里的旧进程与在家恢复的新进程）。找不到时返回空串。
func (d *Daemon) agentInstance(ppid int) string {
	inst, _ := d.agentHost(ppid)
	return inst
}

// agentHost 沿父进程向上找到最近的 Agent 本体进程，返回实例标识和工具名（claude / codex / agy，R-643）。
func (d *Daemon) agentHost(ppid int) (inst, tool string) {
	pid := ppid
	for i := 0; i < 5 && pid > 1; i++ {
		parent, start, cmd, ok := procQuery(pid)
		if !ok {
			return "", ""
		}
		if t := agentCommandTool(strings.Fields(cmd)); t != "" {
			return strconv.Itoa(pid) + "@" + start, t
		}
		pid = parent
	}
	return "", ""
}

// agyInstance 是 agy 会话的进程实例：沿父进程找到的最近一个 Agent 进程必须是 agy 本体（R-597）。
// agy 不在这几层父进程里、最近的是 Claude Code / Codex（例如在它们的终端里跑 hook）时返回空串，
// 不把别的工具的进程当成 agy 会话所在进程——否则同一进程换会话的判定会误收，远程结束也会结束错进程。
func (d *Daemon) agyInstance(ppid int) string {
	inst, tool := d.agentHost(ppid)
	if tool != protocol.ToolAgy {
		return ""
	}
	return inst
}

// isAgyCommand 判断命令行是否是 Antigravity（agy）本体。
func isAgyCommand(args []string) bool {
	return agentCommandTool(args) == protocol.ToolAgy
}

// agentCommandTool 判断命令行是否是 Claude Code / Codex / Antigravity 本体（原生二进制或 node 启动的脚本）。
func agentCommandTool(args []string) string {
	for i, a := range args {
		if i > 1 {
			break
		}
		switch progName(a) {
		case "claude":
			return protocol.ToolClaude
		case "codex":
			return protocol.ToolCodex
		case "agy":
			return protocol.ToolAgy
		}
		if strings.Contains(a, "claude-code") {
			return protocol.ToolClaude
		}
		if strings.Contains(a, "@openai/codex") {
			return protocol.ToolCodex
		}
		if strings.Contains(a, "antigravity") {
			return protocol.ToolAgy
		}
	}
	return ""
}

// isAgentCommand 判断命令行是否是 Claude Code / Codex / Antigravity 本体（原生二进制或 node 启动的脚本）。
func isAgentCommand(args []string) bool {
	return agentCommandTool(args) != ""
}

// detectClient 推断客户端：Claude 看入口环境变量，Codex 看父进程是否为 app-server，Antigravity 区分 cli/ide/app。
func detectClient(req protocol.HookRequest) string {
	if req.Tool == protocol.ToolAgy {
		var cmds []string
		if req.PPID > 1 {
			if _, _, cmd, ok := procQuery(req.PPID); ok && cmd != "" {
				cmds = append(cmds, cmd)
			}
		}
		return detectAgyClient(req.Payload, req.Env, cmds)
	}
	if req.Tool == protocol.ToolClaude {
		c := req.Env["CLAUDE_CODE_ENTRYPOINT"]
		if t := req.Env["TERM_PROGRAM"]; t != "" && (c == "" || c == "cli") {
			if c == "" {
				c = "cli"
			}
			return c + "/" + t
		}
		return c
	}
	if req.PPID > 1 {
		if _, _, cmd, ok := procQuery(req.PPID); ok {
			switch {
			case strings.Contains(cmd, "app-server"):
				if strings.Contains(cmd, "ChatGPT.app") || strings.Contains(cmd, "CodexCLI.app") || strings.Contains(cmd, "OpenAI.Codex_") {
					return "desktop"
				}
				return "app-server"
			case strings.Contains(cmd, " exec"):
				return "exec"
			}
		}
	}
	return "cli"
}

// 供测试替换的终端探测钩子（R-644）。
var (
	tmuxWindowFn = tmuxWindowName
	termEnvFn    = readProcEnvVars
)

// detectTerminal 提取会话所在的终端窗口名（R-644）：优先取 tmux 会话:窗口名，其次取 TERM_PROGRAM 友好名称。
func detectTerminal(req protocol.HookRequest, instance string) string {
	tmuxEnv := strings.TrimSpace(req.Env["TMUX"])
	tmuxPane := strings.TrimSpace(req.Env["TMUX_PANE"])
	termProg := strings.TrimSpace(req.Env["TERM_PROGRAM"])
	if (tmuxEnv == "" || tmuxPane == "") && instance != "" {
		if pidStr, _, ok := strings.Cut(instance, "@"); ok {
			if pid, err := strconv.Atoi(pidStr); err == nil && pid > 1 {
				env := termEnvFn(pid, "TMUX", "TMUX_PANE", "TERM_PROGRAM")
				if tmuxEnv == "" {
					tmuxEnv = strings.TrimSpace(env["TMUX"])
				}
				if tmuxPane == "" {
					tmuxPane = strings.TrimSpace(env["TMUX_PANE"])
				}
				if termProg == "" {
					termProg = strings.TrimSpace(env["TERM_PROGRAM"])
				}
			}
		}
	}
	if tmuxEnv != "" && tmuxPane != "" {
		socket, _, _ := strings.Cut(tmuxEnv, ",")
		if win := strings.TrimSpace(tmuxWindowFn(socket, tmuxPane)); win != "" {
			return "tmux " + win
		}
		return "tmux"
	}
	return friendlyTermProgram(termProg)
}

func friendlyTermProgram(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	switch strings.ToLower(raw) {
	case "apple_terminal":
		return "Terminal"
	case "iterm.app":
		return "iTerm2"
	case "ghostty":
		return "Ghostty"
	case "wezterm":
		return "WezTerm"
	case "warpterminal":
		return "Warp"
	case "vscode":
		return "VS Code"
	case "tmux":
		return "tmux"
	case "rex":
		return "Rex"
	default:
		return raw
	}
}

var modelRe = regexp.MustCompile(`"model"\s*:\s*"([^"]+)"`)

// claudeModel 从 Claude transcript 尾部读取最近使用的模型名（hook 输入不含 model，见 hook-matrix.md）。
func claudeModel(path string) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	const tail = 256 << 10
	off := max(st.Size()-tail, 0)
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && len(buf) == 0 {
		return ""
	}
	m := modelRe.FindAllSubmatch(buf, -1)
	for i := len(m) - 1; i >= 0; i-- {
		if s := string(m[i][1]); s != "" && s != "<synthetic>" && !strings.EqualFold(s, "auto") {
			return s
		}
	}
	return ""
}

// needsHubClaim 判断一条待投递决策在注入前是否必须向 Hub 原子领取（可编辑/撤回的网页会话回复）。
// 断线时绝不直接从旧缓存注入，确保已撤回正文不会离线执行、编辑后仅投递最新版。
func needsHubClaim(dec protocol.Decision) bool {
	if dec.Delivered {
		return false
	}
	return dec.ClaimRequired || (dec.Kind == "note" && dec.ReqCode == "")
}

func (d *Daemon) pruneDecisionLocal(id string) {
	if id == "" {
		return
	}
	d.mu.Lock()
	kept := d.decisions[:0]
	for _, dec := range d.decisions {
		if dec.ID == id && !dec.Delivered {
			continue
		}
		kept = append(kept, dec)
	}
	d.decisions = kept
	if d.toolCond != nil {
		d.toolCond.Broadcast()
	}
	d.mu.Unlock()
}

func (d *Daemon) claimDecision(dec protocol.Decision, key, inst string) (protocol.Decision, bool, string, error) {
	d.claimMu.Lock()
	defer d.claimMu.Unlock()

	d.mu.Lock()
	fn := d.claimDecisionFn
	connected := d.connected
	if inst == "" {
		inst = d.latest[key]
	}
	d.mu.Unlock()

	if fn == nil && !connected {
		return dec, false, "offline", nil
	}
	claimToken, err := d.q.pendingClaimGetOrCreate(dec.ID, key)
	if err != nil {
		return dec, false, "local_error", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if fn != nil {
		updated, claimed, reason, ferr := fn(ctx, dec, key, inst, claimToken)
		if ferr != nil {
			return dec, false, reason, ferr
		}
		if !claimed {
			if reason != "offline" && reason != "network_error" && reason != "stale_instance" {
				d.q.pendingClaimDelete(dec.ID, key)
				d.pruneDecisionLocal(dec.ID)
			}
			return dec, false, reason, nil
		}
		return updated, true, reason, nil
	}

	body, _ := json.Marshal(map[string]any{
		"session_key": key,
		"instance":    inst,
		"claim_token": claimToken,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.currentHubURL()+"/api/agent/decisions/"+url.PathEscape(dec.ID)+"/claim", bytes.NewReader(body))
	if err != nil {
		return dec, false, "network_error", err
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// 响应丢失或网络错误：保留 pending_claims 中的同一 claim_token 以便重连/重启后幂等续领
		return dec, false, "network_error", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 500 {
		return dec, false, "network_error", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusConflict {
		d.q.pendingClaimDelete(dec.ID, key)
		d.pruneDecisionLocal(dec.ID)
		return dec, false, "rejected", nil
	}
	if resp.StatusCode != http.StatusOK {
		return dec, false, "network_error", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var out struct {
		Claimed         bool   `json:"claimed"`
		Status          string `json:"status"`
		Reason          string `json:"reason"`
		FormattedAnswer string `json:"formatted_answer"`
		Message         *struct {
			Text    string          `json:"text"`
			Files   []protocol.File `json:"files"`
			Version int             `json:"version"`
		} `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return dec, false, "network_error", err
	}
	if !out.Claimed {
		if out.Reason != "stale_instance" {
			d.q.pendingClaimDelete(dec.ID, key)
			d.pruneDecisionLocal(dec.ID)
		}
		return dec, false, out.Reason, nil
	}
	updated := dec
	if out.FormattedAnswer != "" {
		updated.Answer = out.FormattedAnswer
	} else if out.Message != nil && out.Message.Text != "" {
		updated.Answer = out.Message.Text
	}
	if out.Message != nil {
		updated.Files = out.Message.Files
		if out.Message.Version > 0 {
			updated.Version = out.Message.Version
		}
	}
	return updated, true, "claimed", nil
}

// injection 按 D15 计算本次 hook 需要注入的决策文本，并记录送达。
func (d *Daemon) injection(ev protocol.Event) string {
	return d.injectionFor(ev, "")
}

// injectionFor 在 injection 基础上支持 Codex 原生队列唤醒按匹配轮次限定注入（R-902）：
// 当本会话存在未过期的 Codex 队列唤醒且本次 UserPromptSubmit 不是匹配的唤醒轮次（例如用户手动插话）时，
// 暂不把待送达消息抢注进无关手工输入，留给即将出队的匹配唤醒轮次一次性注入。
func (d *Daemon) injectionFor(ev protocol.Event, matchedWakeID string) string {
	redeliver := (ev.Name == "SessionStart" || (ev.Tool == protocol.ToolAgy && ev.Name == "UserPromptSubmit")) && (ev.Source == "resume" || ev.Source == "compact")
	if ev.Tool == protocol.ToolDSH && ev.Name == "PostCompact" {
		redeliver = true // DSH 的压缩不走 SessionStart：压缩后同样重发仍然有效的答复（R-251）
	}
	if ev.Name != "UserPromptSubmit" && !redeliver {
		return ""
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	deferToQueueWake := ev.Tool == protocol.ToolCodex && ev.Name == "UserPromptSubmit" && ev.TurnID != "ks-wait" && matchedWakeID == "" && d.hasActiveCodexQueueWake(key)
	compacting := d.isCompactRunning(key)
	var pausedIDs map[string]bool
	if d.q != nil {
		pausedIDs = d.q.compactPausedDecisionIDs(key)
	}
	d.mu.Lock()
	all := append([]protocol.Decision(nil), d.decisions...)
	d.mu.Unlock()

	var freshCandidates, again []protocol.Decision
	for _, dec := range all {
		if dec.SessionKey != key {
			continue
		}
		if d.isRecentPromptDecID(key, dec.ID) {
			continue // 刚刚经 ACP MsgPromptSession 直接作为本轮提示词发出的消息，不再作为历史摘要重复注入（R-904）
		}
		delivered := dec.Delivered || d.q.wasDelivered(dec.ID, key)
		switch {
		case !delivered:
			if compacting || pausedIDs[dec.ID] {
				continue // 压缩期间及暂缓队列内的消息归属压缩恢复 FIFO 通道，不得被通用注入提前消费（S6）
			}
			if !deferToQueueWake {
				freshCandidates = append(freshCandidates, dec)
			}
		case redeliver:
			again = append(again, dec)
		}
	}
	var fresh []protocol.Decision
	for _, dec := range freshCandidates {
		if needsHubClaim(dec) {
			claimed, ok, _, err := d.claimDecision(dec, key, ev.Instance)
			if err != nil {
				d.log.Warn("投递前向 Hub 领取消息失败，本次暂不注入", "decision", dec.ID, "session", key, "err", err)
				continue
			}
			if !ok {
				continue
			}
			fresh = append(fresh, claimed)
			continue
		}
		fresh = append(fresh, dec)
	}
	if len(fresh) == 0 && len(again) == 0 {
		return ""
	}
	var b strings.Builder
	var answers, feedback, notes, replies, assigns, plans, queue, roleNotes, reviewTasks, tells, assetReviews []protocol.Decision
	for _, dec := range fresh {
		switch dec.Kind {
		case "feedback":
			feedback = append(feedback, dec)
		case "note":
			if dec.ReqCode == "" { // 工作台上直接回复会话（R-117），不关联需求
				replies = append(replies, dec)
			} else {
				notes = append(notes, dec)
			}
		case "assign":
			assigns = append(assigns, dec)
		case "plan":
			plans = append(plans, dec)
		case "queue":
			queue = append(queue, dec)
		case "role":
			roleNotes = append(roleNotes, dec)
		case "review_task":
			reviewTasks = append(reviewTasks, dec)
		case "tell":
			tells = append(tells, dec)
		case "asset_review":
			assetReviews = append(assetReviews, dec)
		default:
			answers = append(answers, dec)
		}
	}
	for _, dec := range roleNotes {
		fmt.Fprintf(&b, "[Kitestring] %s\n", dec.Answer)
	}
	if len(answers) > 0 {
		b.WriteString("[Kitestring] 用户已对你之前提出的决策作出答复，请据此继续推进：\n")
		for _, dec := range answers {
			d.writeItem(&b, dec)
		}
	}
	if len(feedback) > 0 {
		b.WriteString("[Kitestring] 用户验收后退回了以下需求，请按修改意见继续处理，完成后重新提交验收：\n")
		for _, dec := range feedback {
			d.writeItem(&b, dec)
		}
	}
	if len(assetReviews) > 0 {
		// 资源库的审核意见（R-351）：像决策答复一样送回提交素材的会话；提交的会话已结束时转给主调度（意见里写明）
		n := ""
		if len(assetReviews) > 1 { // 连着审多件时合并成这一条（R-391）
			n = fmt.Sprintf(" %d 件", len(assetReviews))
		}
		b.WriteString("[Kitestring] 用户在资源库审核了以下" + n + "素材：返工的按意见修改，改好后在同一批次重新推送（ks asset push 或 asset_push），内容有变会记为新版本、回到待审；通过的不用再改。ks asset get A-x 可看版本和全部审核记录：\n")
		for _, dec := range assetReviews {
			d.writeItem(&b, dec)
		}
	}
	if len(plans) > 0 {
		b.WriteString("[Kitestring] 计划进展：\n")
		for _, dec := range plans {
			d.writeItem(&b, dec)
		}
	}
	if len(assigns) > 0 {
		b.WriteString("[Kitestring] 用户把以下需求交给你（已关联本会话，状态为待开始）。开始做时先调用 session_link_req，需求会变为进行中；完成后附上证据并设为待验收：\n")
		for _, dec := range assigns {
			d.writeItem(&b, dec)
		}
	}
	if len(reviewTasks) > 0 {
		b.WriteString("[Kitestring] 以下需求交给你审查和验证（审查任务，用户手动交的或交验收时纸鸢自动派的）：不要改代码、不要改需求状态、不要 session_link_req；用 req_get 读需求和证据，做完用 review_submit（命令行 ks req review）把结论交到需求上：\n")
		for _, dec := range reviewTasks {
			d.writeItem(&b, dec)
		}
	}
	if len(queue) > 0 {
		fmt.Fprintf(&b, "[Kitestring] 你空闲了，以下是排给你的待开始需求（%d 条，按优先级；细节用 req_get 查看）。先通读再安排：能一起做的合并做；重复的设为 shelved 并用 evidence_attach 写明与哪条重复；有先后依赖的用 plan_create 排成阶段交用户批准。开始做哪条就先 session_link_req 哪条（会变为进行中），完成后附证据设为待验收：\n", len(queue))
		for _, dec := range queue {
			d.writeItem(&b, dec)
		}
	}
	// 团队消息分两档（R-227）：要动手的和只告知的分开写，只告知的是攒着没唤醒你、这次一起附上的
	var tellAct, tellFYI []protocol.Decision
	for _, dec := range tells {
		if dec.Quiet {
			tellFYI = append(tellFYI, dec)
		} else {
			tellAct = append(tellAct, dec)
		}
	}
	if len(tellAct) > 0 {
		b.WriteString("[Kitestring] 团队消息（来自本项目的其他会话，不是用户发的；按内容跟进，不必回复用户）：\n")
		for _, dec := range tellAct {
			d.writeItem(&b, dec)
		}
	}
	if len(tellFYI) > 0 {
		b.WriteString("[Kitestring] 团队消息 · 只告知（之前攒着没有送达，这次一并附上；不必动手，需要时自己看）：\n")
		for _, dec := range tellFYI {
			d.writeItem(&b, dec)
		}
	}
	if len(replies) > 0 {
		b.WriteString("[Kitestring] 用户在 Kitestring 工作台上回复了你的最后一条消息，请据此继续：\n")
		for _, dec := range replies {
			d.writeItem(&b, dec)
		}
	}
	if len(notes) > 0 {
		b.WriteString("[Kitestring] 用户对以下需求留言，请结合当前工作处理（需求状态不变）：\n")
		for _, dec := range notes {
			d.writeItem(&b, dec)
		}
	}
	if len(again) > 0 {
		b.WriteString("[Kitestring] 提醒：以下此前答复与意见仍有效（恢复/上下文压缩摘要，按需用 ks decision get <D-x> 或 req_get <R-x> 查看完整内容）：\n")
		for _, dec := range again {
			writeRedeliverSummary(&b, dec)
		}
	}
	text := summary.Truncate(b.String(), maxInjectChars)
	if len(fresh) > 0 {
		now := time.Now().UTC()
		turnID := ev.TurnID
		if turnID == "" && ev.Name == "UserPromptSubmit" {
			turnID = ev.ID
		}
		ds := make([]protocol.Delivery, 0, len(fresh))
		for _, dec := range fresh {
			ds = append(ds, protocol.Delivery{DecisionID: dec.ID, SessionKey: key, TurnID: turnID, Time: now})
		}
		if err := d.q.pushDeliveries(ds); err != nil {
			d.log.Warn("记录决策送达失败", "err", err)
		}
	}
	return text
}

// rolePrompt：有身份的会话恢复或压缩上下文后，补发身份提示词（R-82）。
// DSH 的压缩由插件在 compaction/end 时报 PostCompact，不用 SessionStart（那会把状态改成空闲）。
func (d *Daemon) rolePrompt(ev protocol.Event) string {
	compact := (ev.Name == "SessionStart" || (ev.Tool == protocol.ToolAgy && ev.Name == "UserPromptSubmit")) && (ev.Source == "resume" || ev.Source == "compact")
	if ev.Tool == protocol.ToolDSH && ev.Name == "PostCompact" {
		compact = true
	}
	if !compact {
		return ""
	}
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	d.mu.Lock()
	role := d.roles[key]
	body := d.customPrompts[role]
	d.mu.Unlock()
	p := roles.Compose(role, body)
	compactFocus := ""
	if ev.Tool == protocol.ToolAgy && ev.Source == "compact" {
		compactFocus = d.takeCompactRecoveryNote(key)
	}
	codexFullAccess := ev.Tool == protocol.ToolCodex && role != roles.Reviewer && role != roles.Advisor && d.isRexCodexFullAccess(key)
	if role == roles.Lite {
		if codexFullAccess {
			p += "\n" + protocol.CodexSafetyRules
		}
		if compactFocus != "" {
			return p + "\n" + compactFocus
		}
		return p // 轻接入（R-359）压缩后只补那几行短说明，不附纸鸢里的流程状态
	}
	if p != "" {
		if ev.Tool == protocol.ToolDSH {
			p = dshRoleNote + p
		} else if ev.Tool == protocol.ToolAgy {
			p = agyRoleNote + "\n" + p
		} else if ev.Tool == protocol.ToolCodex {
			if codexFullAccess {
				p = protocol.CodexSafetyRules + "\n" + p
			}
			if d.isCodexQueueEligible(key) {
				p = codexQueueRoleNote + p
			}
		}
		// 压缩后另附会话在纸鸢里的关键状态（R-224）：关联的需求、待答决策、在跑的子任务，补摘要漏掉的；
		// 恢复和压缩都附项目的子任务模型策略（R-228），改了策略后新开的、恢复的会话拿到的是最新的
		p += d.stateNote(key, ev.Source)
		if compactFocus != "" {
			p += "\n" + compactFocus
		}
	} else if compactFocus != "" {
		p = d.stateNote(key, ev.Source) + "\n" + compactFocus
	} else if codexFullAccess {
		// 无身份但以完整访问启动的 Rex Codex 会话在压缩/恢复后仍重申危险操作约束
		p = protocol.CodexSafetyRules
	}
	return p
}

// dshRoleNote 盖掉身份提示词里“挂 ks wait”的说法（DSH 的等待由 Host 插件负责）。
const dshRoleNote = "[Kitestring] 你在 DeepSeek Harness（DSH）中：这一轮结束后纸鸢插件会自动保持待命，并在用户答复、验收或派工时于同一会话唤醒你。不要运行 ks wait，也不要为了等用户而让回合不结束；下面关于 ks wait 的说明按这条执行。\n\n"

// stateNote 向 Hub 取会话的关键状态（R-224）；取不到时返回空，不耽误 hook。
func (d *Daemon) stateNote(key, source string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second) // Hub 可能要回头请本机查仓库（R-245，最多等 2 秒）
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.currentHubURL()+"/api/agent/sessions/"+url.PathEscape(key)+"/state-note?source="+url.QueryEscape(source), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var out struct {
		Message string `json:"message"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out) != nil || out.Message == "" {
		return ""
	}
	return "\n" + out.Message
}

const (
	// redeliverAnswerMax 是恢复 / 上下文压缩摘要中每条结论的字数上限（40～60 字，R-435）。
	redeliverAnswerMax = 55
	// redeliverAdviceMax 是恢复 / 上下文压缩摘要中退回建议的字数上限（R-435）。
	redeliverAdviceMax = 45
)

// writeRedeliverSummary 输出恢复 / 压缩时的单行紧凑摘要：编号 + 短结论，不展开全文与附件（R-435）。
func writeRedeliverSummary(b *strings.Builder, dec protocol.Decision) {
	ans := summary.Truncate(strings.Join(strings.Fields(dec.Answer), " "), redeliverAnswerMax)
	switch dec.Kind {
	case "feedback":
		ref := formatRedeliverRef(dec.ReqCode, dec.Code)
		if dec.Advice != "" {
			adv := summary.Truncate(strings.Join(strings.Fields(dec.Advice), " "), redeliverAdviceMax)
			fmt.Fprintf(b, "- %s 退回：%s（建议：%s）\n", ref, ans, adv)
		} else {
			fmt.Fprintf(b, "- %s 退回：%s\n", ref, ans)
		}
	case "note":
		if dec.ReqCode != "" {
			fmt.Fprintf(b, "- %s 留言：%s\n", formatRedeliverRef(dec.ReqCode, dec.Code), ans)
		} else {
			ref := dec.Code
			if ref == "" {
				ref = "用户回复"
			}
			fmt.Fprintf(b, "- %s 回复：%s\n", ref, ans)
		}
	case "plan":
		fmt.Fprintf(b, "- %s 计划：%s\n", formatRedeliverRef(dec.ReqCode, dec.Code), ans)
	case "queue":
		fmt.Fprintf(b, "- %s 待开始：%s\n", formatRedeliverRef(dec.ReqCode, dec.Code), ans)
	case "assign":
		fmt.Fprintf(b, "- %s 指派：%s\n", formatRedeliverRef(dec.ReqCode, dec.Code), ans)
	case "review_task":
		fmt.Fprintf(b, "- %s 审查：%s\n", formatRedeliverRef(dec.ReqCode, dec.Code), ans)
	case "asset_review":
		ref := dec.Code
		if ref == "" {
			ref = "素材"
		}
		fmt.Fprintf(b, "- %s 素材审核：%s\n", ref, ans)
	default:
		ref := formatRedeliverRef(dec.Code, dec.ReqCode)
		if ref == "" {
			ref = "决策"
		}
		fmt.Fprintf(b, "- %s：%s\n", ref, ans)
	}
}

func formatRedeliverRef(primary, secondary string) string {
	switch {
	case primary != "" && secondary != "":
		return primary + "（" + secondary + "）"
	case primary != "":
		return primary
	default:
		return secondary
	}
}

// writeItem 写一条答复或修改意见；附件给出本地路径，agent 可直接读取。
func (d *Daemon) writeItem(b *strings.Builder, dec protocol.Decision) {
	switch dec.Kind {
	case "feedback":
		fmt.Fprintf(b, "- %s「%s」修改意见：%s\n", dec.ReqCode, oneLine(dec.ReqTitle), dec.Answer)
		if dec.Advice != "" {
			fmt.Fprintf(b, "  %s\n", dec.Advice)
		}
	case "note":
		if dec.ReqCode == "" {
			fmt.Fprintf(b, "- 用户回复：%s\n", dec.Answer)
		} else {
			fmt.Fprintf(b, "- %s「%s」留言：%s\n", dec.ReqCode, oneLine(dec.ReqTitle), dec.Answer)
		}
	case "plan":
		fmt.Fprintf(b, "- %s「%s」%s\n", dec.ReqCode, oneLine(dec.ReqTitle), dec.Answer)
	case "queue":
		fmt.Fprintf(b, "- %s「%s」%s\n", dec.ReqCode, oneLine(dec.ReqTitle), dec.Answer)
	case "tell":
		lines := strings.Split(strings.TrimSpace(dec.Answer), "\n")
		fmt.Fprintf(b, "- %s\n", lines[0])
		for _, line := range lines[1:] {
			if line = strings.TrimSpace(line); line != "" {
				fmt.Fprintf(b, "  %s\n", line)
			}
		}
		if dec.Replyable {
			fmt.Fprintf(b, "  要回复就用 ks team tell --reply %s <回复>（或 team_tell / pm_notify 的 reply_to），会自动送回发消息的一方。\n", dec.Code)
		}
	case "asset_review":
		lines := strings.Split(strings.TrimSpace(dec.Answer), "\n")
		fmt.Fprintf(b, "- %s\n", lines[0])
		for _, line := range lines[1:] {
			if line = strings.TrimSpace(line); line != "" {
				fmt.Fprintf(b, "  %s\n", line)
			}
		}
	case "assign", "review_task":
		fmt.Fprintf(b, "- %s「%s」\n", dec.ReqCode, oneLine(dec.ReqTitle))
		for _, line := range strings.Split(dec.Answer, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				fmt.Fprintf(b, "  %s\n", line)
			}
		}
	default:
		// 多点决策（R-112）的答复是多行：“批准，按以下选择：”加逐点一行，后面的行缩进对齐
		lines := strings.Split(strings.TrimSpace(dec.Answer), "\n")
		fmt.Fprintf(b, "- %s 问题：%s\n  用户答复：%s\n", dec.Code, oneLine(dec.Question), lines[0])
		for _, line := range lines[1:] {
			if line = strings.TrimSpace(line); line != "" {
				fmt.Fprintf(b, "    %s\n", line)
			}
		}
	}
	for _, f := range dec.Files {
		label := "附图"
		switch {
		case protocol.IsVideo(f.Mime):
			label = "录屏"
		case !protocol.IsImage(f.Mime):
			label = "文件"
		}
		p := AttachmentPath(f)
		if _, err := os.Stat(p); err != nil && label != "录屏" {
			d.fetchAttachment(f) // 送达前仍未下载完成：同步再试一次（录屏太大，不在 hook 里等）
		}
		if _, err := os.Stat(p); err == nil {
			if label == "文件" {
				fmt.Fprintf(b, "  %s「%s」：%s\n", label, f.Name, p)
			} else {
				fmt.Fprintf(b, "  %s：%s\n", label, p)
			}
		} else {
			fmt.Fprintf(b, "  %s（未能下载，可在 Kitestring 网页查看）：%s\n", label, f.Name)
		}
	}
}

// AttachmentPath 是附件下载到本机后的路径：图片、录屏是 attachments/<ID>.<扩展名>（老路径不变）；
// 其它文件保留原文件名，放在 attachments/<ID>/<文件名>（R-221）。
func AttachmentPath(f protocol.File) string {
	dir := filepath.Join(Home(), "attachments")
	if ext := protocol.MediaExt(f.Mime); ext != "" || f.Name == "" {
		return filepath.Join(dir, f.ID+ext)
	}
	name := strings.NewReplacer("/", "_", "\\", "_", "\x00", "_").Replace(filepath.Base(f.Name))
	if name == "." || name == ".." || name == "" {
		name = "file"
	}
	return filepath.Join(dir, f.ID, name)
}

// fetchAttachment 把附件（图片或录屏）下载到本机（已存在则跳过）。
func (d *Daemon) fetchAttachment(f protocol.File) {
	p := AttachmentPath(f)
	if _, err := os.Stat(p); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	resp, err := d.fileDo(ctx, http.MethodGet, "/api/agent/files/"+url.PathEscape(f.ID), nil, -1, nil) // 可走加速地址（R-554）
	if err != nil {
		d.log.Warn("下载附图失败", "file", f.ID, "err", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		d.log.Warn("下载附图失败", "file", f.ID, "status", resp.StatusCode)
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "dl-*")
	if err != nil {
		return
	}
	_, err = io.Copy(tmp, io.LimitReader(resp.Body, 4<<30)) // 大小由 Hub 的上传上限管
	tmp.Close()
	if err != nil {
		os.Remove(tmp.Name())
		return
	}
	_ = os.Rename(tmp.Name(), p)
}

func oneLine(s string) string { return summary.Truncate(strings.Join(strings.Fields(s), " "), 300) }

// backgroundTasks 统计 Stop 时仍在运行的后台任务（Claude Code 的 background_tasks），返回数量与简述。
func backgroundTasks(p map[string]any) (int, string) {
	list, _ := p["background_tasks"].([]any)
	n, brief := 0, ""
	for _, it := range list {
		m, _ := it.(map[string]any)
		if m == nil {
			continue
		}
		if st := str(m, "status"); st != "" && st != "running" && st != "pending" {
			continue
		}
		n++
		if brief == "" {
			brief = str(m, "description")
			if brief == "" {
				brief = str(m, "command")
			}
		}
	}
	return n, summary.Truncate(strings.Join(strings.Fields(brief), " "), 80)
}

// rememberToolUse 记录 MCP 工具调用（和 ks team tell 命令）来自哪个会话、哪个子任务（PreToolUse 先于 MCP 请求 / 命令运行到达）。
func (d *Daemon) rememberToolUse(id string, u toolUse) {
	d.mu.Lock()
	now := time.Now()
	for k, v := range d.toolUses {
		if now.Sub(v.at) > 10*time.Minute {
			delete(d.toolUses, k)
		}
	}
	u.at = now
	d.toolUses[id] = u
	d.mu.Unlock()
	d.toolCond.Broadcast()
}

// lookupToolUse 等待至多 wait，返回 tool_use_id 对应的调用。
func (d *Daemon) lookupToolUse(id string, wait time.Duration) toolUse {
	deadline := time.Now().Add(wait)
	stop := time.AfterFunc(wait, d.toolCond.Broadcast)
	defer stop.Stop()
	d.mu.Lock()
	defer d.mu.Unlock()
	for {
		if v, ok := d.toolUses[id]; ok {
			return v
		}
		if !time.Now().Before(deadline) {
			return toolUse{}
		}
		d.toolCond.Wait()
	}
}

// handleSessionLookup：ks mcp 用本次调用的 tool_use_id 查询会话（Claude Code 恢复会话后，MCP 进程环境里的会话 ID 会过期）。
// 也可以用 ppid（ks 命令的父进程）查：沿父进程找到 Agent 进程，再按它最近一次 hook 对应的会话（ks role 用）。
//
// 两种方式都顺带返回发起调用的子任务 agent_id（R-191，会话主线程为空）：MCP 按 tool_use_id 对上；
// 按 ppid 查时带 tell=1（ks team tell 用），取这个会话最近一条还没认领的 ks team tell 命令，认领后删掉。
func (d *Daemon) handleSessionLookup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var key, agent, hostTool string
	var inst string
	ppid, _ := strconv.Atoi(q.Get("ppid"))
	if ppid > 0 {
		inst, hostTool = d.agentHost(ppid)
	}
	// 按父进程树宿主工具隔离：只有宿主是 agy（或未识别出宿主工具）时才认 agy_cid，
	// 防止在 agy 终端里开的 claude / codex 误认到外层 agy，也防止 agy 里继承的 CLAUDE_CODE_SESSION_ID 屏蔽 agy_cid（R-643）。
	if cid := q.Get("agy_cid"); cid != "" && (hostTool == "" || hostTool == protocol.ToolAgy) {
		d.mu.Lock()
		key = d.agySessionByCIDLocked(cid)
		if q.Get("tell") != "" && key != "" {
			agent = d.claimTell(key)
		}
		d.mu.Unlock()
	}
	if key == "" {
		if ppid > 0 {
			if inst != "" {
				d.mu.Lock()
				cand := d.instances[inst]
				if cand != "" && (hostTool == "" || strings.HasPrefix(cand, hostTool+":")) {
					key = cand
					if q.Get("tell") != "" {
						agent = d.claimTell(key)
					}
				}
				d.mu.Unlock()
			}
		} else if mcpTool := q.Get("mcp_tool"); mcpTool != "" {
			argsHash := q.Get("args_hash")
			d.mu.Lock()
			key, agent = d.claimAgyMCPLocked(mcpTool, argsHash)
			d.mu.Unlock()
			if key != "" {
				d.noteTools(key, r.Header.Get(versionHeader))
			}
		} else {
			u := d.lookupToolUse(q.Get("tool_use_id"), time.Second)
			key, agent = u.session, u.agent
			d.noteTools(key, r.Header.Get(versionHeader)) // Claude 的 MCP 每次调用都先来这里查会话
		}
	}
	w.Header().Set("Content-Type", "application/json")
	out := map[string]string{"session_key": key}
	if agent != "" {
		out["agent_id"] = agent
	}
	if hostTool != "" {
		out["host_tool"] = hostTool
	}
	_ = json.NewEncoder(w).Encode(out)
}

// claimTell 取会话 key 最近两分钟内最新一条 ks team tell 命令的子任务 agent_id 并删掉这条记录；调用方持有 d.mu。
func (d *Daemon) claimTell(key string) string {
	var id string
	var best toolUse
	for k, v := range d.toolUses {
		if v.tell && v.session == key && time.Since(v.at) < 2*time.Minute && v.at.After(best.at) {
			id, best = k, v
		}
	}
	if id != "" {
		delete(d.toolUses, id)
	}
	return best.agent
}

var patchFileRe = regexp.MustCompile(`(?m)^\*\*\* (?:Update|Add|Delete) File: (.+)$`)

// toolBrief 从工具输入中提取一句动作简述：命令截断、文件名、搜索词等，不含文件内容与密钥（D3 / D13）。
func toolBrief(tool string, in map[string]any) string {
	clean := func(s string, n int) string { return summary.Truncate(strings.Join(strings.Fields(s), " "), n) }
	base := func(p string) string {
		if p == "" {
			return ""
		}
		return filepath.Base(p)
	}
	switch tool {
	case "Bash", "shell", "exec_command", "local_shell", "bash", "pwsh", "run_command":
		if c := str(in, "command"); c != "" {
			return clean(c, 200)
		}
		if c := str(in, "CommandLine"); c != "" {
			return clean(c, 200)
		}
		if arr, ok := in["command"].([]any); ok {
			parts := make([]string, 0, len(arr))
			for _, a := range arr {
				if s, ok := a.(string); ok {
					parts = append(parts, s)
				}
			}
			return clean(strings.Join(parts, " "), 200)
		}
		if ts := str(in, "toolSummary"); ts != "" {
			return clean(ts, 60)
		}
	case "Edit", "Write", "MultiEdit", "Read", "NotebookEdit",
		"read_file", "write_file", "edit_file", "view_file",
		"replace_file_content", "multi_replace_file_content", "view_file_outline", "view_code_item":
		for _, k := range []string{"file_path", "Path", "TargetFile", "AbsolutePath", "File", "notebook_path"} {
			if f := str(in, k); f != "" {
				if tool == "view_code_item" {
					if node := str(in, "NodePath"); node != "" {
						return clean(base(f)+" · "+node, 60)
					}
				}
				return base(f)
			}
		}
		return ""
	case "apply_patch":
		patch := str(in, "input")
		if patch == "" {
			patch = str(in, "patch")
		}
		files := patchFileRe.FindAllStringSubmatch(patch, -1)
		switch len(files) {
		case 0:
		case 1:
			return base(strings.TrimSpace(files[0][1]))
		default:
			return fmt.Sprintf("%s 等 %d 个文件", base(strings.TrimSpace(files[0][1])), len(files))
		}
	case "Grep", "Glob", "grep_search", "find_by_name":
		for _, k := range []string{"pattern", "Query", "Pattern"} {
			if p := str(in, k); p != "" {
				return clean(p, 60)
			}
		}
		for _, k := range []string{"SearchPath", "SearchDirectory"} {
			if p := str(in, k); p != "" {
				return base(p)
			}
		}
	case "list_dir":
		for _, k := range []string{"DirectoryPath", "Path", "path"} {
			if d := str(in, k); d != "" {
				return base(d)
			}
		}
	case "WebFetch", "read_url_content":
		rawURL := str(in, "url")
		if rawURL == "" {
			rawURL = str(in, "Url")
		}
		if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
			return u.Host
		}
	case "WebSearch", "search_web":
		q := str(in, "query")
		if q == "" {
			q = str(in, "Query")
		}
		return clean(q, 60)
	case "AskUserQuestion", "ask_question":
		if qs, ok := in["questions"].([]any); ok && len(qs) > 0 {
			if q, ok := qs[0].(map[string]any); ok {
				return clean(str(q, "question"), 80)
			}
		}
		return clean(str(in, "question"), 80)
	case "enter_plan_mode":
		return clean(str(in, "reason"), 60)
	case "ExitPlanMode", "exit_plan_mode":
		if r := str(in, "reason"); r != "" {
			return clean(r, 60)
		}
		if plan := str(in, "plan"); plan != "" {
			for _, ln := range strings.Split(plan, "\n") {
				ln = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(ln), "#"))
				if ln != "" {
					return clean(ln, 60)
				}
			}
		}
	case "Task", "Agent":
		return clean(str(in, "description"), 60)
	case "invoke_subagent":
		if role := str(in, "Role"); role != "" {
			return clean(role, 60)
		}
		if typ := str(in, "TypeName"); typ != "" {
			return clean(typ, 60)
		}
		return clean(str(in, "Prompt"), 60)
	case "define_subagent":
		if name := str(in, "Name"); name != "" {
			return clean(name, 60)
		}
		return clean(str(in, "Description"), 60)
	case "manage_subagents":
		return clean(str(in, "Action"), 60)
	case "manage_task":
		act := str(in, "Action")
		tid := shortAgyTaskID(str(in, "TaskId"))
		switch {
		case act != "" && tid != "":
			return clean(act+" · "+tid, 60)
		case act != "":
			return clean(act, 60)
		default:
			return clean(tid, 60)
		}
	case "schedule":
		if cron := str(in, "CronExpression"); cron != "" {
			return clean(cron, 60)
		}
		if sec, ok := firstInt(in, "DurationSeconds"); ok && sec > 0 {
			if p := clean(str(in, "Prompt"), 45); p != "" {
				return fmt.Sprintf("%ds · %s", sec, p)
			}
			return fmt.Sprintf("%ds", sec)
		}
		return clean(str(in, "Prompt"), 60)
	case "send_message":
		rec := strings.TrimSpace(str(in, "Recipient"))
		if agyUUIDStrictRe.MatchString(rec) {
			return rec[:8]
		}
		return clean(rec, 60)
	case "generate_image":
		if n := str(in, "ImageName"); n != "" {
			return clean(n, 60)
		}
		return clean(str(in, "Prompt"), 60)
	case "run_workflow":
		if d := str(in, "Description"); d != "" {
			return clean(d, 60)
		}
		return base(str(in, "ScriptPath"))
	case "list_resources", "read_resource":
		srv := str(in, "ServerName")
		uri := str(in, "Uri")
		if srv != "" && uri != "" {
			return clean(srv+" · "+uri, 60)
		}
		if srv != "" {
			return clean(srv, 60)
		}
		return clean(uri, 60)
	case "swarm":
		act := str(in, "action")
		name := str(in, "name")
		if name == "" {
			name = str(in, "title")
		}
		if act != "" && name != "" {
			return clean(act+" · "+name, 60)
		}
		if act != "" {
			return clean(act, 60)
		}
		return clean(name, 60)
	case "call_mcp_tool":
		if tn := str(in, "ToolName"); tn != "" {
			if args, ok := in["Arguments"].(map[string]any); ok {
				if b := mcpToolBrief(args, clean); b != "" {
					return clean(tn+" · "+b, 60)
				}
			}
			return clean(tn, 60)
		}
	}
	if _, isKS := protocol.NormalizeMCPToolName(tool); isKS || strings.HasPrefix(tool, "mcp__") {
		if b := mcpToolBrief(in, clean); b != "" {
			return b
		}
	}
	if d := str(in, "description"); d != "" {
		return clean(d, 60)
	}
	return ""
}

// mcpToolBrief 从 MCP 工具参数中仅提取安全的标识、目标和状态元数据，不读取秘密值与正文（D3 / D13）。
func mcpToolBrief(in map[string]any, clean func(string, int) string) string {
	if len(in) == 0 {
		return ""
	}
	firstStr := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(str(in, k)); v != "" {
				return v
			}
		}
		return ""
	}
	primary := firstStr("ref", "id", "code", "req", "requirement", "decision", "plan", "stage", "batch")
	if primary == "" {
		if sha := firstStr("sha"); sha != "" {
			if len(sha) > 8 {
				sha = sha[:8]
			}
			primary = sha
		}
	}
	target := firstStr("to", "to_session", "session", "role", "reply_to")
	if target == "" {
		if arr, ok := in["roles"].([]any); ok && len(arr) > 0 {
			var parts []string
			for _, a := range arr {
				if s, ok := a.(string); ok && strings.TrimSpace(s) != "" {
					parts = append(parts, strings.TrimSpace(s))
				}
			}
			target = strings.Join(parts, ",")
		}
	}
	state := firstStr("status", "verdict")
	desc := firstStr("title", "question", "name", "label", "summary")

	switch {
	case primary != "" && state != "":
		return clean(primary+" · "+state, 60)
	case primary != "" && target != "":
		return clean(primary+" · "+target, 60)
	case primary != "" && desc != "":
		return clean(primary+" · "+desc, 60)
	case primary != "":
		return clean(primary, 60)
	case target != "" && desc != "":
		return clean(target+" · "+desc, 60)
	case target != "":
		return clean(target, 60)
	case state != "":
		return clean(state, 60)
	case desc != "":
		return clean(desc, 60)
	}
	return ""
}

// noteDSHInstanceLocked 记下 DSH Host 实例承载的会话（R-251）；会话自己结束时从集合里去掉，
// 免得 Host 之后退出时再给它补一次结束。调用方持有 d.mu。
func (d *Daemon) noteDSHInstanceLocked(inst, key string, ended bool) {
	set := d.dshInst[inst]
	if ended {
		if set != nil {
			delete(set, key)
			if len(set) == 0 {
				delete(d.dshInst, inst)
			}
		}
		return
	}
	if set == nil {
		set = map[string]bool{}
		d.dshInst[inst] = set
	}
	set[key] = true
}
