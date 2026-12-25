// Package hub 实现 ks hub：事件接收、状态推导、决策下行、REST + SSE API、通知与摘要。
package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
	"github.com/NekroAI/kitestring/internal/summary"
	"github.com/NekroAI/kitestring/internal/version"
)

const (
	// lostGrace 是设备断线后把会话标为失联前的宽限期。
	lostGrace = 45 * time.Second
	// redeliverWindow 是恢复 / 压缩时补注入的已接收决策时间窗（D15）。
	redeliverWindow = 24 * time.Hour
	// unlinkedRedeliverWindow 是未关联需求的已送达旧决策/会话回复补发时间窗（R-435）。
	unlinkedRedeliverWindow = 6 * time.Hour
	// unlinkedRedeliverLimit 是单个会话未关联需求的已送达旧决策/会话回复在恢复/压缩时最多保留的条数（R-435）。
	unlinkedRedeliverLimit = 5
	// maxFeedbackAdviceChars 是退回通知里主助理验收建议的下行截断上限（字符，R-435）。
	maxFeedbackAdviceChars = 200
	// recentWindow 是工作台展示的会话活跃时间窗。
	recentWindow = 24 * time.Hour
)

// SetListenAddr 记录 Hub 实际监听的地址（R-635，供分享地址配置教程显示真实本机地址与端口）。
func (h *Hub) SetListenAddr(addr string) {
	addr = strings.TrimSpace(addr)
	h.listenAddr.Store(&addr)
}

// ListenAddr 返回 Hub 实际监听的地址；未启动时为空。
func (h *Hub) ListenAddr() string {
	if p := h.listenAddr.Load(); p != nil {
		return *p
	}
	return ""
}

// HubPlatform 返回运行 Hub 的设备系统（darwin / linux / windows，R-635）。
func (h *Hub) HubPlatform() string {
	if p := h.hubPlatform.Load(); p != nil && *p != "" {
		return *p
	}
	return runtime.GOOS
}

// SetHubPlatform 仅供测试覆盖运行 Hub 的设备系统（R-635）。
func (h *Hub) SetHubPlatform(p string) {
	p = strings.TrimSpace(p)
	h.hubPlatform.Store(&p)
}

// Settings 是保存在数据库里的 Hub 运行配置。
type Settings struct {
	PublicURL string `json:"public_url"`
	// AccelURL：加速地址（R-369），同一个 Hub 的另一条入口；空表示不用
	AccelURL string `json:"accel_url,omitempty"`
	// ShareURL：分享地址（R-622），给外人用的单独入口（分享链接、讨论邀请、访客 AI 接口、外部事件接收的默认地址）；空表示用对外地址
	ShareURL string `json:"share_url,omitempty"`
	// AccelOff：加速地址各链路的关闭开关（R-554）；零值表示全开
	AccelOff      AccelOff           `json:"accel_off,omitempty"`
	SummaryMode   string             `json:"summary_mode,omitempty"` // 旧版字段，仅用于迁移
	Summary       summary.Config     `json:"summary"`                // Hub 侧模型（OpenAI 兼容接口）
	AI            AIFeatures         `json:"ai"`
	NotifyDefault store.NotifyConfig `json:"notify_default"`
	Upload        UploadLimits       `json:"upload"`
	// DevRequestMinutes：PM 推荐开 Dev 会话的批准时限（分钟），到点没批视为拒绝（R-169）；0 = 默认 30
	DevRequestMinutes int `json:"dev_request_minutes,omitempty"`
	// CompactTokens：上下文超过它就提示「建议压缩」（R-224），也是会话圆环变红的线、一半处变黄（R-225）；0 = 默认 30 万
	CompactTokens int `json:"compact_tokens,omitempty"`
	// WaitMaxByTool：按 Harness 单独配置的 ks wait 单次待命时长（分钟，R-419）；键为 claude / codex / agy，0 或未设用各工具默认值
	WaitMaxByTool map[string]int `json:"wait_max_by_tool,omitempty"`
	// IdleOfflineByTool：按 Harness 全局配置的空等下线默认时长（分钟，R-436）；键为 claude / codex / agy，0 或未设用各工具默认值（240 分钟）
	IdleOfflineByTool map[string]int `json:"idle_offline_by_tool,omitempty"`
	// ContextRelayByTool：按 Harness 配置的 3 档上下文快满提醒阈值；键为 claude / codex / agy / dsh
	ContextRelayByTool map[string]protocol.ContextRelayPolicy `json:"context_relay_by_tool,omitempty"`
	// TellCoalesceSeconds：普通非 fyi 团队消息与系统自动通知的短窗口合并时长（秒，R-435）；nil = 默认 20 秒，0 = 立即唤醒不合并，范围 0～120
	TellCoalesceSeconds *int `json:"tell_coalesce_seconds,omitempty"`
}

const (
	defaultCompactTokens       = 300_000
	minCompactTokens           = 50_000
	maxCompactTokens           = 2_000_000
	defaultTellCoalesceSeconds = 20
	maxTellCoalesceSeconds     = 120
)

// tellCoalesceSeconds 返回生效的非 fyi 团队消息合并窗口（秒，R-435）。
func (s Settings) tellCoalesceSeconds() int {
	if s.TellCoalesceSeconds == nil {
		return defaultTellCoalesceSeconds
	}
	return min(max(*s.TellCoalesceSeconds, 0), maxTellCoalesceSeconds)
}

// tellCoalesceDelay 返回生效的非 fyi 团队消息合并窗口时长（R-435）。
func (s Settings) tellCoalesceDelay() time.Duration {
	return time.Duration(s.tellCoalesceSeconds()) * time.Second
}

// compactTokens 返回生效的建议压缩阈值。
func (s Settings) compactTokens() int {
	if s.CompactTokens <= 0 {
		return defaultCompactTokens
	}
	return min(max(s.CompactTokens, minCompactTokens), maxCompactTokens)
}

// waitMaxFor 返回工具 tool 生效的单次待命时长（R-419）。
func (s Settings) waitMaxFor(tool string) time.Duration {
	lim, ok := protocol.WaitLimits[tool]
	if !ok {
		return protocol.WaitDefault(tool)
	}
	if v := s.WaitMaxByTool[tool]; v > 0 {
		return time.Duration(min(max(v, lim.Min), lim.Max)) * time.Minute
	}
	return time.Duration(lim.Default) * time.Minute
}

// waitMaxByTool 返回补齐默认值的各工具单次待命时长映射（分钟，R-419）。
func (s Settings) waitMaxByTool() map[string]int {
	out := protocol.DefaultWaitMaxByTool()
	for _, tool := range protocol.WaitTools {
		lim := protocol.WaitLimits[tool]
		if v := s.WaitMaxByTool[tool]; v > 0 {
			out[tool] = min(max(v, lim.Min), lim.Max)
		}
	}
	return out
}

// mergeWaitMaxByTool 校验并合并按工具配置的单次待命时长（R-419）：
// patch 为 nil 时原样保留 cur；已知 key 值为 0 或未传时保留 cur 中已有值（未设则用默认）；非法超界返回错误。
func mergeWaitMaxByTool(cur, patch map[string]int) (map[string]int, error) {
	if patch == nil {
		return cur, nil
	}
	next := make(map[string]int, len(protocol.WaitTools))
	for _, tool := range protocol.WaitTools {
		if v := cur[tool]; v > 0 {
			next[tool] = v
		}
	}
	for tool, v := range patch {
		lim, ok := protocol.WaitLimits[tool]
		if !ok {
			continue
		}
		if v == 0 {
			continue
		}
		if v < lim.Min || v > lim.Max {
			return nil, fmt.Errorf("%s 单次待命时长需在 %d～%d 分钟之间", tool, lim.Min, lim.Max)
		}
		next[tool] = v
	}
	return next, nil
}

// waitMaxFor 读取全局设置并返回工具 tool 的单次待命时长。
func (h *Hub) waitMaxFor(ctx context.Context, tool string) time.Duration {
	s, err := h.Settings(ctx)
	if err != nil {
		return protocol.WaitDefault(tool)
	}
	return s.waitMaxFor(tool)
}

// idleOfflineFor 返回工具 tool 生效的全局默认空等下线时长（R-436）。
func (s Settings) idleOfflineFor(tool string) time.Duration {
	lim, ok := protocol.IdleOfflineLimits[tool]
	if !ok {
		return protocol.IdleOfflineDefault(tool)
	}
	if v := s.IdleOfflineByTool[tool]; v > 0 {
		return time.Duration(min(max(v, lim.Min), lim.Max)) * time.Minute
	}
	return time.Duration(lim.Default) * time.Minute
}

// idleOfflineByTool 返回补齐默认值的各工具全局空等下线时长映射（分钟，R-436）。
func (s Settings) idleOfflineByTool() map[string]int {
	out := protocol.DefaultIdleOfflineByTool()
	for _, tool := range protocol.IdleOfflineTools {
		lim := protocol.IdleOfflineLimits[tool]
		if v := s.IdleOfflineByTool[tool]; v > 0 {
			out[tool] = min(max(v, lim.Min), lim.Max)
		}
	}
	return out
}

// mergeIdleOfflineByTool 校验并合并按工具配置的全局空等下线时长（R-436）：
// patch 为 nil 时原样保留 cur；已知 key 值为 0 或未传时保留 cur 中已有值（未设则用默认）；非法超界返回错误。
func mergeIdleOfflineByTool(cur, patch map[string]int) (map[string]int, error) {
	if patch == nil {
		return cur, nil
	}
	next := make(map[string]int, len(protocol.IdleOfflineTools))
	for _, tool := range protocol.IdleOfflineTools {
		if v := cur[tool]; v > 0 {
			next[tool] = v
		}
	}
	for tool, v := range patch {
		lim, ok := protocol.IdleOfflineLimits[tool]
		if !ok {
			continue
		}
		if v == 0 {
			continue
		}
		if v < lim.Min || v > lim.Max {
			return nil, fmt.Errorf("%s 空等下线时长需在 %d～%d 分钟之间", tool, lim.Min, lim.Max)
		}
		next[tool] = v
	}
	return next, nil
}

// idleOfflineFor 按「项目级覆盖 > 全局按工具默认（默认 4 小时）」分层返回空等下线时长（R-436）。
// 无项目归属或项目未单独覆盖（idle_offline_minutes == 0）时走全局按工具默认。
func (h *Hub) idleOfflineFor(ctx context.Context, tool, projectID string) time.Duration {
	if projectID != "" {
		if p, err := h.store.GetProject(ctx, projectID); err == nil && p.IdleOfflineMinutes > 0 {
			return time.Duration(p.IdleOfflineMinutes) * time.Minute
		}
	}
	s, err := h.Settings(ctx)
	if err != nil {
		return protocol.IdleOfflineDefault(tool)
	}
	return s.idleOfflineFor(tool)
}

// UploadLimits 附件大小上限（MB），0 表示用默认值（R-72）；FileMB 是图片、录屏以外的文件（R-221）。
type UploadLimits struct {
	ImageMB int `json:"image_mb,omitempty"`
	VideoMB int `json:"video_mb,omitempty"`
	FileMB  int `json:"file_mb,omitempty"`
	// PrototypeMB：可交互原型包（zip）的上限（R-197），0 = 默认 20
	PrototypeMB int `json:"prototype_mb,omitempty"`
	// GLBMB：资源库的 GLB 模型上限（R-351），0 = 默认 50
	GLBMB int `json:"glb_mb,omitempty"`
}

const (
	defaultImageMB = 10
	defaultVideoMB = 50
	defaultFileMB  = 20
	defaultGLBMB   = 50
	maxUploadMB    = 4096
)

// bytes 返回生效的上限（字节）。
func (u UploadLimits) bytes() (image, video, file int64) {
	pick := func(v, def int) int64 {
		if v <= 0 {
			v = def
		}
		return int64(min(v, maxUploadMB)) << 20
	}
	return pick(u.ImageMB, defaultImageMB), pick(u.VideoMB, defaultVideoMB), pick(u.FileMB, defaultFileMB)
}

const settingsKey = "hub_settings"

// Hub 是服务端核心。
type Hub struct {
	store          *store.Store
	log            *slog.Logger
	broker         *broker
	logins         *loginLimiter
	guests         *loginLimiter          // 分享访问密码的错误次数（R-281），和网页登录分开计
	hookLimiter    *hookRateLimiter       // 外部事件接收地址频率限制（R-507）
	shareHostCache atomic.Pointer[string] // 分享地址的主机（R-622），读一次缓存，保存设置时刷新
	listenAddr     atomic.Pointer[string] // Hub 实际监听的地址（R-635），Start 时写入，供配置教程显示真实本机地址与端口
	hubPlatform    atomic.Pointer[string] // 运行 Hub 的设备系统覆盖值（R-635，默认取 runtime.GOOS）
	ai             aiGuard
	filesDir       string
	files          filesState     // 附件目录可用状态（R-353）
	draftQ         draftPushQueue // 会话连记草稿的合并推送（R-668）

	mu                sync.Mutex
	conns             map[string]*deviceConn // deviceID → 连接
	lostTmr           map[string]*time.Timer
	notified          map[string]time.Time   // 通知去重键 → 上次发送时间
	pushSent          map[string]time.Time   // 实际发过可见 Web Push 的条目标签 → 最近发送时间（R-647，避免给未推送过的条目发静默清除推）
	pushDismissed     []dismissedPushTag     // 近期已处理的推送条目标签（供 iOS 等随新推送顺带清旧通知，R-647）
	kicks             map[string]*time.Timer // 会话 → 待送达的整批需求（攒几秒再送，R-66）与延迟合并定时器
	tellHold          map[string]time.Time   // 会话 → 正在攒批的非 fyi 团队消息首条入窗时间（R-435）
	tellDelayOverride *time.Duration         // 测试可覆盖的非 fyi 团队消息合并窗口（R-435）
	dirty             map[string]bool        // 待推送最新数据的会话（R-56，300ms 内合并）
	dirtyTmr          *time.Timer
	orphans           map[string]deviceOrphans                    // deviceID → daemon 上报的残留进程 / 已脱离进程（R-209，只在内存里，daemon 连上就重报）
	stops             map[string]chan protocol.StopResult         // 停止请求 → 等 daemon 回结果
	kills             map[string]chan protocol.KillResult         // 远程结束会话请求（R-592）→ 等 daemon 回结果
	killTimers        map[string]*time.Timer                      // 写完交接后等待本轮 Stop 的兜底结束定时器（R-592）
	gits              map[string]chan protocol.GitResult          // 合入 / 部署查询（R-245）→ 等 daemon 回结果
	starts            map[string]chan protocol.StartSessionResult // 跨设备开新会话请求（R-627）→ 等 daemon 回结果
	dirProbes         map[string]chan protocol.ProbeDirsResult    // 跨设备目录扫描请求（R-627）→ 等 daemon 回结果
	toolProbes        map[string][]chan []protocol.DeviceToolInfo // 触发工具重新探测的等待通道（R-627）
	onlineWaiters     map[string][]chan store.Session             // 等待新会话上线的通道（R-627 --wait）
	inflightStarts    map[string]int                              // 每台设备正在下发中的开会话计数（R-627 并发防穿透）
	launchMu          sync.Mutex                                  // 串行化并发占位与会话入库的交接，不在等待设备时持锁
	pendingLaunches   map[string]*pendingLaunch                   // Rex 终端已开出、真实会话还没回报的开启（短期占并发位）
	codexWakeMu       sync.Mutex                                  // 串行化 Codex 原生队列唤醒状态读写与并发去重（R-902）
	codexWakes        map[string]*codexWakeRec                    // 会话键 → 最近一次 Codex 队列唤醒记录（R-902）
	codexWakesByID    map[string]*codexWakeRec                    // WakeID → Codex 队列唤醒记录（R-902）
	compactMu         sync.Mutex                                  // 串行化托管 agy ACP 压缩能力快照与同步接手回执（R-904）
	compactCaps       map[string]protocol.CompactCapability       // 会话键 → 设备实时上报的压缩运行态能力（R-904）
	compactCapDev     map[string]string                           // 会话键 → 上报该能力快照的设备 ID（R-904）
	compactAckWaiters map[string]chan protocol.CompactSessionAck  // request_id → 等待 daemon 接手回执通道（R-904）
	rexWaiters        map[string][]chan struct{}                  // 等设备上报 Rex 情况的通道
	rexInstallAt      map[string]time.Time                        // 设备最近一次发起 Rex 安装的时间（防重复点击）
	startDedupe       map[string]time.Time                        // 相同开启请求的去重（处理中）
	agyQuota          map[string]*protocol.AgyQuota               // 设备 ID → 最近上报的 Antigravity 剩余额度（R-626，只在内存）
	agyApproval       map[string]*agyApprovalEntry                // 会话键 → 终端 agy 主线程未结调用追踪（R-644）
	agyApprovalAfter  time.Duration                               // 测试可覆盖的推测等待确认阈值（R-644）
	deploy            string                                      // 正在运行的 ks 的构建提交（version.Commit；测试可改）
	lanes             *laneState                                  // 泳道时间线（R-205）
	watchMerges       map[string]*watchMerge                      // 需求|会话 → 60 秒内可并入的只告知订阅提醒（R-249 P4，只在内存里）
	accelKey          []byte                                      // 加速地址签名链接的主密钥（R-369），首次用到时生成并存进设置
	hubIDVal          string                                      // Hub 实例唯一标识（R-554），首次用到时生成并存进设置
	shareKey          []byte                                      // 访客输对密码后的 cookie 签名密钥（R-281），首次用到时生成并存进设置
	vault             *vault                                      // 凭据主密钥与已知值脱敏器（R-295）
	slowReq           atomic.Int64                                // 慢请求阈值（纳秒，R-374）；0 = 不记
	pricingMu         sync.Mutex                                  // 模型价格同步互斥（R-422）
	pricingURL        string                                      // 可在测试里覆盖的 models.dev 价格源地址
	pricingClient     *http.Client                                // 可在测试里覆盖的 HTTP 客户端
	updateBase        string                                      // 检查更新的下载源（R-544；空 = $KS_UPDATE_BASE 或 GitHub，测试可改）
	discuss           discussHub                                  // 访客讨论的等待通道（R-556）
	sharedJoinMu      sync.Mutex                                  // 访客讨论共用邀请首次加入互斥，防止并发超人数上限（R-582）
	stallSince        map[string]time.Time                        // 推进受阻告警宽限起点：dedup_key -> 首次观测时间（R-642）
	stuckMu           sync.Mutex                                  // 会话卡住巡查（R-665）：定时巡查与上报上下文超限时的即时巡查不并发，免得重复提醒
	projBusyAt        map[string]time.Time                        // 无进展（R-679）：各项目最近一次有会话在干活的巡查时刻（项目停滞计时，只在内存）；stuckMu 保护
	stagnant          map[string]*stagnantRec                     // 无进展（R-679）：停滞中的项目；stuckMu 保护
	aideEnded         map[string]time.Time                        // 主助理会话正常结束记录：project_id -> 结束时间，供 3 分钟宽限巡查（R-643）
}

// New 创建 Hub。
func New(st *store.Store, log *slog.Logger) *Hub {
	h := &Hub{
		store:           st,
		log:             log,
		broker:          newBroker(),
		logins:          newLoginLimiter(),
		guests:          newLoginLimiter(),
		hookLimiter:     newHookRateLimiter(),
		conns:           map[string]*deviceConn{},
		lostTmr:         map[string]*time.Timer{},
		notified:        map[string]time.Time{},
		kicks:           map[string]*time.Timer{},
		tellHold:        map[string]time.Time{},
		dirty:           map[string]bool{},
		orphans:         map[string]deviceOrphans{},
		stops:           map[string]chan protocol.StopResult{},
		kills:           map[string]chan protocol.KillResult{},
		killTimers:      map[string]*time.Timer{},
		gits:            map[string]chan protocol.GitResult{},
		starts:          map[string]chan protocol.StartSessionResult{},
		dirProbes:       map[string]chan protocol.ProbeDirsResult{},
		toolProbes:      map[string][]chan []protocol.DeviceToolInfo{},
		onlineWaiters:   map[string][]chan store.Session{},
		inflightStarts:  map[string]int{},
		pendingLaunches: map[string]*pendingLaunch{},
		codexWakes:        map[string]*codexWakeRec{},
		codexWakesByID:    map[string]*codexWakeRec{},
		compactCaps:       map[string]protocol.CompactCapability{},
		compactCapDev:     map[string]string{},
		compactAckWaiters: map[string]chan protocol.CompactSessionAck{},
		rexWaiters:      map[string][]chan struct{}{},
		rexInstallAt:    map[string]time.Time{},
		startDedupe:     map[string]time.Time{},
		agyQuota:        map[string]*protocol.AgyQuota{},
		agyApproval:     map[string]*agyApprovalEntry{},
		deploy:          version.Commit,
		lanes:           newLaneState(),
		watchMerges:     map[string]*watchMerge{},
		vault:           &vault{},
		stallSince:      map[string]time.Time{},
		aideEnded:       map[string]time.Time{},
	}
	if st != nil {
		h.restoreRexStarts()
		h.restoreCodexWakes()
		st.OnRequestVoided = h.onStatusRequestVoided // 改状态申请因状态被改动而作废，送回申请方（R-188）
		st.OnWaitSettled = h.onWaitSettled           // 等的需求完成 / 决策答复：受阻的需求自动解除（R-269）
	}
	return h
}

type summaryKeyStatus int

const (
	summaryKeyEmpty summaryKeyStatus = iota
	summaryKeyOK
	summaryKeyLegacy     // 旧版明文，读取兼容并在启动/保存时迁移为 v1: 密文
	summaryKeyUnreadable // v1: 密文解不开（主密钥丢失/更换或密文损坏）
)

type loadedSettings struct {
	settings Settings
	rawKey   string // settings 表中原始的 summary.api_key
	status   summaryKeyStatus
	keyErr   error
}

// loadSettings 读取配置并解密 summary.api_key，同时返回原始状态供迁移与接口层判定（R-439）。
func (h *Hub) loadSettings(ctx context.Context) (loadedSettings, error) {
	var ls loadedSettings
	raw, err := h.store.GetSetting(ctx, settingsKey)
	if err != nil || raw == "" {
		return ls, err
	}
	if err := json.Unmarshal([]byte(raw), &ls.settings); err != nil {
		return ls, err
	}
	// 迁移：旧版“在 Hub 上生成摘要”等价于只开启会话摘要；“在各设备上生成”已移除。
	if ls.settings.SummaryMode == "hub" && !ls.settings.AI.any() {
		ls.settings.AI.Summary = true
	}
	ls.settings.SummaryMode = ""
	ls.rawKey = ls.settings.Summary.APIKey
	if ls.rawKey == "" {
		ls.status = summaryKeyEmpty
		return ls, nil
	}
	plain, legacy, keyErr := h.openSummaryKey(ls.rawKey)
	if keyErr != nil {
		ls.settings.Summary.APIKey = ""
		ls.status = summaryKeyUnreadable
		ls.keyErr = keyErr
		return ls, nil
	}
	ls.settings.Summary.APIKey = plain
	if legacy {
		ls.status = summaryKeyLegacy
	} else {
		ls.status = summaryKeyOK
	}
	return ls, nil
}

// Settings 读取配置（summary.api_key 已解密；旧明文兼容可用；密文无法解密时清空该字段并记告警，不影响其它设置读写）。
func (h *Hub) Settings(ctx context.Context) (Settings, error) {
	ls, err := h.loadSettings(ctx)
	if err != nil {
		return ls.settings, err
	}
	if ls.status == summaryKeyUnreadable {
		h.log.Warn("摘要模型 API Key 无法解密，请在设置页重新填写", "err", ls.keyErr)
	}
	return ls.settings, nil
}

// SaveSettings 保存配置（summary.api_key 加密落库并刷新全局脱敏器）并把设备相关部分下发给在线 daemon。
func (h *Hub) SaveSettings(ctx context.Context, s Settings) error {
	return h.saveSettings(ctx, s, "")
}

// saveSettings 保存配置；preserveRaw 仅在原密文无法解密且本次未改 Key 时由 PUT /api/settings 传入，避免改其它设置破坏已存密文。
func (h *Hub) saveSettings(ctx context.Context, s Settings, preserveRaw string) error {
	stored := s
	switch {
	case stored.Summary.APIKey != "":
		sealed, err := h.sealSummaryKey(stored.Summary.APIKey)
		if err != nil {
			return err
		}
		stored.Summary.APIKey = sealed
	case preserveRaw != "" && strings.HasPrefix(preserveRaw, secretCipherV1):
		stored.Summary.APIKey = preserveRaw
	}
	b, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if err := h.store.SetSetting(ctx, settingsKey, string(b)); err != nil {
		return err
	}
	h.setShareHost(s.ShareURL)
	h.refreshRedactor(ctx)
	devs, _ := h.store.ListDevices(ctx)
	byID := make(map[string]store.Device, len(devs))
	for _, d := range devs {
		byID[d.ID] = d
	}
	hubID, _ := h.hubID(ctx)
	h.mu.Lock()
	for id, c := range h.conns {
		cfg := h.buildDeviceConfig(s, byID[id], hubID)
		c.send(protocol.Envelope{Type: protocol.MsgConfig, Config: &cfg})
	}
	h.mu.Unlock()
	return nil
}

// migrateSummaryKey 启动时把旧版明文存储的 summary.api_key 迁移为 secret.key 密文，并压缩数据库页清理旧明文残留（R-439）。
func (h *Hub) migrateSummaryKey(ctx context.Context) {
	ls, err := h.loadSettings(ctx)
	if err != nil {
		h.log.Warn("检查摘要模型配置失败", "err", err)
		return
	}
	switch ls.status {
	case summaryKeyLegacy:
		if err := h.saveSettings(ctx, ls.settings, ""); err != nil {
			h.log.Warn("迁移摘要模型 API Key 为密文失败", "err", err)
			return
		}
		if _, err := h.store.DB().ExecContext(ctx, `VACUUM`); err != nil {
			h.log.Warn("迁移摘要模型 API Key 后清理数据库空闲页失败", "err", err)
		}
		if _, err := h.store.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			h.log.Warn("迁移摘要模型 API Key 后同步 WAL 失败", "err", err)
		}
		h.log.Info("已将旧版明文摘要模型 API Key 迁移为加密存储")
	case summaryKeyUnreadable:
		h.log.Warn("摘要模型 API Key 无法解密，请在设置页重新填写", "err", ls.keyErr)
	}
}

const hubIDSetting = "hub_id"

// hubID 返回 Hub 实例唯一标识：首次用到时生成并存进设置，之后缓存在内存里（R-554）。
func (h *Hub) hubID(ctx context.Context) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.hubIDVal != "" {
		return h.hubIDVal, nil
	}
	if h.store == nil {
		return "", nil
	}
	v, err := h.store.GetSetting(ctx, hubIDSetting)
	if err != nil {
		return "", err
	}
	if v == "" {
		v = protocol.NewID()
		if err := h.store.SetSetting(ctx, hubIDSetting, v); err != nil {
			return "", err
		}
	}
	h.hubIDVal = v
	return h.hubIDVal, nil
}

func (h *Hub) buildDeviceConfig(s Settings, dev store.Device, hubID string) protocol.DeviceConfig {
	var mainURL string
	if dev.RouteConfig != nil {
		mainURL = dev.RouteConfig.MainURL
	}
	return protocol.DeviceConfig{
		SendLastReply: s.Summary.Enabled() && s.AI.needsReply(),
		ContextRelay:  s.contextRelayByTool(),
		AccelURL:      effectiveDeviceAccelURL(s, dev.RouteConfig),
		HubID:         hubID,
		MainURL:       mainURL,
		PublicURL:     strings.TrimSuffix(strings.TrimSpace(s.PublicURL), "/"),
	}
}

func (h *Hub) deviceConfigFor(ctx context.Context, s Settings, dev store.Device) protocol.DeviceConfig {
	id, _ := h.hubID(ctx)
	return h.buildDeviceConfig(s, dev, id)
}

func (h *Hub) deviceConfig(s Settings) protocol.DeviceConfig {
	return h.deviceConfigFor(context.Background(), s, store.Device{})
}

// Start 启动 HTTP 服务，阻塞直到 ctx 结束。
func (h *Hub) Start(ctx context.Context, addr string, web http.Handler) error {
	if err := h.store.ResetOnline(ctx); err != nil {
		return err
	}
	if n, err := h.store.RepairPrompts(ctx, protocol.CleanPrompt); err != nil {
		h.log.Warn("修复会话最后消息失败", "err", err)
	} else if n > 0 {
		h.log.Info("已修复会话最后消息", "count", n)
	}
	if n, err := h.store.BackfillBackground(ctx, protocol.IsBackgroundPrompt); err != nil {
		h.log.Warn("补标后台任务失败", "err", err)
	} else if n > 0 {
		h.log.Info("已把 Codex 后台任务标为后台任务", "count", n)
	}
	if keys, err := h.store.ReclaimLeakedSubagentSessions(ctx); err != nil {
		h.log.Warn("清理历史泄露子任务空壳失败", "err", err)
	} else if len(keys) > 0 {
		h.log.Info("已清理历史泄露子任务空壳", "count", len(keys))
	}
	// agy 命令行同进程里被换掉、一直没结束的旧会话（R-597）：每次启动按同一规则收掉，重复跑结果不变
	if keys, err := h.store.EndStaleAgyCLISessions(ctx); err != nil {
		h.log.Warn("收掉同进程旧的 agy 命令行会话失败", "err", err)
	} else if len(keys) > 0 {
		h.log.Info("已收掉同进程旧的 agy 命令行会话", "count", len(keys))
	}
	h.migrateSummaryKey(ctx) // R-439：旧版明文摘要模型 API Key 迁移为 secret.key 密文
	// 启动时所有设备视为离线，但给与运行中断线相同的宽限期：daemon 很快重连时会话状态保持不变。
	devs, err := h.store.ListDevices(ctx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	for _, d := range devs {
		if !d.Revoked {
			h.scheduleLostLocked(d)
		}
	}
	h.mu.Unlock()
	h.migrateAide(ctx) // 身份调整（R-190）：先清掉绑在非主助理上的窗口，再排到期通知
	h.resumeGrantExpiry(ctx)
	h.backfillNames(ctx) // 没结束的会话补上默认名（R-416）
	h.resumeRequestExpiry(ctx)
	go h.laneMaintenance(ctx)
	go h.reviewWatch(ctx)       // 提交评审 30 分钟没动静的，照常弹给用户（R-237）
	go h.devIdleWatch(ctx)      // 待命超时的开发会话：提示收尾，不再送订阅事件（R-229）
	go h.startWatch(ctx)        // 指派送达后迟迟没开始处理：再提醒一次，仍没开始就进「待处理」（R-278）
	go h.noOwnerWatch(ctx)      // 进行中需求关联会话全部结束超过 30 分钟：提醒主调度 / 主助理，无主调度时进「待处理」（R-537）
	go h.noticeWatch(ctx)       // 只告知的记录目标会话结束时直接关掉，不进待转交（R-265）
	go h.awayLoop(ctx)          // 暂时离开：每分钟判断一次能处理的是否都处理完（R-210）
	go h.filesWatch(ctx)        // 附件目录：后台检查、不阻塞监听，不可用时定期重查并告警（R-367、R-642）
	go h.stallWatch(ctx)        // 有待推进需求但无在线主调度 / 长时间未指派时告警并推送（R-642）
	go h.stuckWatch(ctx)        // 会话长时间空闲 / 上下文超限：提醒主调度，主调度不在或叫不醒时进「待处理」并推送（R-665）
	go h.pricingLoop(ctx)       // 模型价格：后台每日静默同步 models.dev，不阻塞启动（R-422）
	go h.hookRetentionLoop(ctx) // 外部事件与附件到期自动清理（R-507）
	go h.discussEndLoop(ctx)    // 讨论绑定的分享到期、撤回后结束讨论并通知参与会话（R-556）
	go h.agyApprovalWatch(ctx)  // 终端 agy 主线程长时无结果推测等待确认（R-644）
	listenAddr := addr
	if listenAddr == "" {
		listenAddr = ":http"
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	h.SetListenAddr(ln.Addr().String())
	srv := &http.Server{Addr: addr, Handler: h.slowRequests(h.Handler(web)), ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	h.log.Info("Hub 已启动", "addr", ln.Addr().String())
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// ingest 处理一条设备上报的事件：幂等落库、推导会话状态、触发摘要与通知。
func (h *Hub) ingest(ctx context.Context, dev store.Device, ev protocol.Event) error {
	if ev.ID == "" || ev.SessionID == "" || ev.Tool == "" {
		return fmt.Errorf("事件缺少必要字段")
	}
	if ev.Name == "UserPromptSubmit" {
		// 兼容旧版 daemon：Hub 侧再整理一次，并按 PromptMax 封顶（脱敏在读取响应时动态进行，保留凭据 plain 切换语义）。
		raw := ev.Prompt
		text, auto := protocol.CleanPrompt(raw)
		if r := []rune(text); len(r) > protocol.PromptMax+1 {
			text = string(r[:protocol.PromptMax]) + "…"
		}
		ev.Prompt = text
		if auto {
			ev.Source = protocol.SourceAuto
			ev.Wake, ev.WakeNote = protocol.AutoKind(raw)
		}
	}
	// 最后回复单独存在会话上，不写进事件记录（每轮一条，最长 2 万字，R-109）
	reply := ev.Reply
	ev.Reply = ""
	if r := []rune(reply); len(r) > protocol.ReplyMax+1 { // 兼容不截断的设备
		reply = string(r[:protocol.ReplyMax]) + "…"
	}
	if reply != "" {
		reply = string(h.redactBytes([]byte(reply)))
	}
	if ev.LastReply != "" {
		ev.LastReply = string(h.redactBytes([]byte(ev.LastReply)))
	}
	// 新提交（R-156）单独存进提交表，不写进事件记录
	commits := ev.Commits
	ev.Commits = nil
	key := protocol.SessionKey(ev.Tool, ev.SessionID)
	if ev.Name == protocol.EventLiveMessage {
		// 实时可见消息（R-909）：以正文与事件同一事务可靠落盘作为 ACK 前提，同时覆盖历史残缺（有事件无正文）重传恢复；
		// 绝不改动已有会话的运行、待命、唤醒或审批状态。
		var prev *store.Session
		if cur, err := h.store.GetSession(ctx, key); err == nil {
			prev = &cur
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if prev == nil {
			projectID := ""
			if ev.Cwd != "" {
				var err error
				if projectID, err = h.store.ResolveProject(ctx, dev.ID, ev.Cwd, ev.Git); err != nil {
					return err
				}
			}
			next := applyEvent(nil, dev.ID, projectID, ev)
			if err := h.store.SaveSession(ctx, next); err != nil {
				return err
			}
			h.ensureName(ctx, next)
		}
		var msg *store.TurnMessage
		if ev.AgentID == "" && strings.TrimSpace(reply) != "" {
			msg = &store.TurnMessage{
				ID:         ev.ID,
				SessionKey: key,
				SourceID:   ev.MsgID,
				TurnID:     ev.TurnID,
				Instance:   ev.Instance,
				Phase:      ev.MsgPhase,
				Seq:        ev.MsgSeq,
				At:         ev.Time,
				UpdatedAt:  time.Now().UTC(),
				Text:       reply,
				Origin:     ev.MsgOrigin,
			}
		}
		evInserted, saved, changed, err := h.store.IngestLiveMessageEvent(ctx, dev.ID, ev, msg)
		if err != nil {
			return err
		}
		if evInserted {
			h.laneEvent(ctx, key, ev)
		}
		if changed {
			tm := toHubTurnMessage(saved)
			h.broker.publishSessionMsg(SessionMsgPush{
				SessionKey: key,
				Kind:       "message",
				TurnID:     saved.TurnID,
				Message:    &tm,
			})
			if saved.Phase == protocol.MsgPhaseFinal {
				h.sessionChanged(key)
			}
		}
		return nil
	}
	inserted, err := h.store.InsertEvent(ctx, dev.ID, ev)
	if err != nil {
		return err
	}
	if !inserted {
		// 覆盖 Stop 事件此前先写 events 后写 turn_replies 失败的重传恢复
		if ev.Name == "Stop" && ev.AgentID == "" && reply != "" {
			if has, herr := h.store.HasTurnReply(ctx, ev.ID); herr == nil && !has {
				if err := h.store.SetLastReply(ctx, key, reply, ev.Time); err != nil {
					return err
				}
				if err := h.store.SaveTurnReply(ctx, ev.ID, key, ev.TurnID, reply, ev.Time); err != nil {
					return err
				}
				h.sessionChanged(key)
			}
		}
		return nil
	}
	h.laneEvent(ctx, key, ev) // 泳道时间线（R-205）：只更新这一分钟
	var prev *store.Session
	if cur, err := h.store.GetSession(ctx, key); err == nil {
		prev = &cur
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	projectID := ""
	if ev.Cwd != "" && (ev.AgentID == "" || prev == nil || prev.ProjectID == "") {
		// 每次都解析：路径映射有缓存，开销小；remote 后补时可按 D16 重新归并。
		// 子任务（含 share/branch worktree）的 cwd 不能覆盖已有父会话的项目归属（R-429）。
		if projectID, err = h.store.ResolveProject(ctx, dev.ID, ev.Cwd, ev.Git); err != nil {
			return err
		}
	}
	if len(commits) > 0 && projectID != "" {
		if n, err := h.store.RecordCommits(ctx, projectID, key, commits); err != nil {
			h.log.Warn("记录提交失败", "err", err)
		} else if n > 0 {
			h.broker.publish("requirements")
		}
	}
	next := applyEvent(prev, dev.ID, projectID, ev)
	// 合格的 Rex Codex 一轮结束（Stop）正常进入空闲，不标「待回复」也不发待回复推送（R-902）。
	if ev.Name == "Stop" && ev.AgentID == "" && next.Tool == protocol.ToolCodex && next.State == store.StateWaitReply && h.codexQueueSessionEligible(ctx, next) {
		next.State = store.StateIdle
	}
	// R-904：已登记受控压缩申请的托管 agy ACP 会话在本轮结束（单轮待命豁免）后进入空闲等待压缩，不标「待回复」也不发待回复推送。
	if ev.Name == "Stop" && ev.AgentID == "" && next.Tool == protocol.ToolAgy && next.State == store.StateWaitReply && (h.hasActiveCompactRequest(ctx, next.Key) || h.managedAgyACPReachable(ctx, next)) {
		next.State = store.StateIdle
	}
	h.keepAgyCLISuperseded(ctx, prev, &next, dev.ID, ev) // 已被同进程新会话换掉的 agy 命令行会话不被迟到事件拉回（R-597）
	// ks wait --on 改订阅（R-164）；default 恢复按身份默认。先于“挂起”存下，看到待命时订阅已生效
	setWaitOn := func() error {
		if ev.Name != protocol.EventWait || ev.WaitOn == "" {
			return nil
		}
		v := ev.WaitOn
		if v == protocol.OnDefault {
			v = ""
		}
		return h.store.SetWaitOn(ctx, key, v)
	}
	if prev != nil {
		if err := setWaitOn(); err != nil {
			return err
		}
	}
	if err := h.store.SaveSession(ctx, next); err != nil {
		return err
	}
	h.noteAgyApprovalEvent(next, ev) // 追踪终端 agy 主线程未结工具调用（R-644）
	h.silentOnEvent(ctx, prev, ev)   // 运行中无活动的会话收到新事件：立即撤掉标记（R-714）
	if prev == nil {
		if err := setWaitOn(); err != nil {
			return err
		}
	}
	h.ensureName(ctx, next)                      // 会话第一次归到项目时定下默认名（R-416），之后不再变
	defer h.sessionChanged(key)                  // 存完工具版本、上下文占用等再推
	h.endSupersededAgyCLI(ctx, dev.ID, next, ev) // agy 命令行同进程换了会话：收掉旧的（R-597）
	if ev.Name == "SubagentStart" && ev.AgentID != "" && ev.AgentID != "*" {
		if reclaimed, err := h.store.ReclaimLeakedSubagentSession(ctx, key, ev.Tool, ev.AgentID); err != nil {
			h.log.Warn("回收泄露子任务空壳失败", "parent", key, "agent_id", ev.AgentID, "err", err)
		} else if reclaimed != "" {
			h.mu.Lock()
			delete(h.dirty, reclaimed)
			h.mu.Unlock()
			h.broker.publish("sessions")
		}
	}
	h.trackIdleWait(ctx, prev, next, ev) // 会话连续空等起点与用户激活恢复（R-272、R-436）
	h.trackStopped(ctx, next, ev)        // 停下中的会话结束本轮、不再待命时记为已下线（R-291）
	h.maybeKillAfterStop(ctx, next, ev)  // 预约「收尾后结束」的会话本轮结束后自动结束进程（R-592）
	if next.State == store.StateEnded && next.KillAfterStop {
		h.cancelKillTimer(key)
		_ = h.store.SetKillAfterStop(ctx, key, false, false, false)
	}
	h.onSessionEnded(ctx, prev, next) // 有身份的会话结束：只告知本项目其他在线会话（R-319）
	if ev.Name == "Stop" && reply != "" {
		if err := h.store.SetLastReply(ctx, key, reply, ev.Time); err != nil {
			return err
		}
		// 每轮回复也按 Stop 存一份，会话详情页按轮显示（R-273）；子任务的 Stop 不算
		if ev.AgentID == "" {
			if err := h.store.SaveTurnReply(ctx, ev.ID, key, ev.TurnID, reply, ev.Time); err != nil {
				return err
			}
		}
	}
	// R-909：实时向前端 0ms 直推单会话增量（用户输入 / Stop 回复 / 可见工具 / 中途回答），不等待 sessionPushDelay 与整页补拉。
	switch {
	case ev.Name == "UserPromptSubmit" && ev.AgentID == "":
		src := "terminal"
		pText := ev.Prompt
		wake := ev.Wake
		if ev.Source == protocol.SourceAuto {
			src, pText = "wake", ""
			if wake == "" {
				// 与 turns.go 中 wakeTrack.kind 兜底一致，避免 SSE 无 wake 先与上轮纯工具合并、随后 /turns 带 wake="bg" 又拆开引起闪烁
				wake = protocol.WakeBg
			}
		}
		tid := ev.TurnID
		if tid == "" {
			tid = ev.ID
		}
		h.broker.publishSessionMsg(SessionMsgPush{
			SessionKey: key,
			Kind:       "prompt",
			TurnID:     tid,
			Prompt: &LivePromptPush{
				ID:       ev.ID,
				TurnID:   tid,
				Source:   src,
				Text:     pText,
				Wake:     wake,
				WakeNote: ev.WakeNote,
				At:       ev.Time,
			},
		})
	case ev.Name == "Stop" && ev.AgentID == "":
		stopReply, stopKind := reply, "full"
		if stopReply == "" && ev.LastReply != "" {
			stopReply, stopKind = ev.LastReply, "brief"
		}
		if stopReply == "" {
			stopKind = "none"
		}
		h.broker.publishSessionMsg(SessionMsgPush{
			SessionKey: key,
			Kind:       "stop",
			TurnID:     ev.TurnID,
			Stop: &LiveStopPush{
				ID:        ev.ID,
				TurnID:    ev.TurnID,
				At:        ev.Time,
				Reply:     stopReply,
				ReplyKind: stopKind,
			},
		})
	case ev.Name == "PreToolUse":
		if ev.AgentID == "" && asksUser(ev.ToolName) {
			h.broker.publishSessionMsg(SessionMsgPush{
				SessionKey: key,
				Kind:       "item",
				TurnID:     ev.TurnID,
				Item: &TurnItem{
					Act: store.Act{
						ID:   ev.ID,
						Kind: ItemAsk,
						At:   ev.Time,
						Text: ev.ToolBrief,
						Via:  ev.ToolName,
					},
					Refs: textRefs(ev.ToolBrief),
				},
			})
			break
		}
		h.broker.publishSessionMsg(SessionMsgPush{
			SessionKey: key,
			Kind:       "tool",
			TurnID:     ev.TurnID,
			Tool: &ToolCall{
				Name:  strings.TrimPrefix(ev.ToolName, "mcp__"),
				Brief: ev.ToolBrief,
				At:    ev.Time,
				Sub:   ev.AgentID != "",
			},
		})
	case ev.Name == protocol.EventMidReply && ev.AgentID == "" && strings.TrimSpace(ev.LastReply) != "":
		to := ""
		if id, err := h.store.ResolveMidReplyTarget(ctx, key, ev.Prompt, ev.Time, 3*time.Second); err == nil {
			to = id
		}
		h.broker.publishSessionMsg(SessionMsgPush{
			SessionKey: key,
			Kind:       "mid_reply",
			TurnID:     ev.TurnID,
			MidReply: &TurnNote{
				At:   ev.Time,
				Text: ev.LastReply,
				To:   to,
			},
		})
	}
	if ev.Context > 0 { // 上下文占用（R-60）
		if err := h.store.SetContext(ctx, key, ev.Context, ev.ContextMax); err != nil {
			return err
		}
		if ev.ContextMax > 0 && ev.Context > ev.ContextMax {
			h.triggerStuckSweep() // 上下文超过模型上限：立即巡查提醒，不等下一轮（R-665）
		}
	}
	if ev.Tools != "" { // 工具版本有变化（R-59）
		v := ev.Tools
		if v == "ok" {
			v = ""
		}
		if err := h.store.SetToolsStale(ctx, key, v); err != nil {
			return err
		}
	}
	h.notifySessionOnline(ctx, key)
	prevState := ""
	if prev != nil {
		prevState = prev.State
	}
	if !next.Background && next.State != prevState {
		if prevState == store.StateWaitApproval {
			h.dismissPush(next.ProjectID, notify.EventWaitingApproval, pushTagSession(key, notify.EventWaitingApproval))
		} else if prevState == store.StateWaitReply {
			h.dismissPush(next.ProjectID, notify.EventWaitingReply, pushTagSession(key, notify.EventWaitingReply))
		}
		if next.State == store.StateWaitApproval || next.State == store.StateWaitReply {
			full, err := h.store.GetSession(ctx, key)
			if err != nil {
				return err
			}
			if full.State == store.StateWaitApproval {
				h.notifySession(full, notify.EventWaitingApproval, pushWaitApproval, full.StateDetail)
			} else {
				h.notifySession(full, notify.EventWaitingReply, pushWaitReply, full.Summary)
			}
		}
	}
	switch {
	case next.Background:
		// 后台任务不生成标题 / 摘要，不占模型额度（R-179）
	case ev.Name == "UserPromptSubmit" && ev.Source == protocol.SourceAuto && ev.Wake == protocol.WakeKite:
		h.clearIdle(ctx, key)
		if next.DigestDone != "" {
			_ = h.store.ClearDigest(ctx, key)
		}
		if next.ReplyAsk != "" {
			_ = h.store.ClearReplyAsk(ctx, key)
		}
	case ev.Name == "UserPromptSubmit" && ev.Source != protocol.SourceAuto:
		h.clearIdle(ctx, key) // 你在终端给它发了消息：待命超时的开发恢复正常（R-229）
		if next.KillAfterStop {
			h.cancelKillTimer(key)
			_ = h.store.SetKillAfterStop(ctx, key, false, false, false)
		}
		if next.DigestDone != "" {
			_ = h.store.ClearDigest(ctx, key)
		}
		if next.ReplyAsk != "" { // 你在终端里回了它，ks wait 不再按上一轮的问句提醒它（R-117）
			_ = h.store.ClearReplyAsk(ctx, key)
		}
		go h.aiOnPrompt(key, ev.Prompt)
	case ev.Name == "Stop" && ev.LastReply != "":
		go h.aiOnStop(key, next.LastPrompt, ev.LastReply)
	}
	if next.State == store.StateEnded {
		h.closePendingToolPermsForSession(ctx, key, "会话已结束")
		h.cancelActiveCompactForSession(ctx, key, "会话已结束")
	}
	if next.Role == roles.Dev {
		online := next.Presence() != "offline" || h.sessionQueueReachable(ctx, next, ev.Time)
		wasOnline := prev != nil && (prev.Presence() != "offline" || h.sessionQueueReachable(ctx, *prev, ev.Time))
		switch {
		case online && (!wasOnline || ev.Name == protocol.EventWait):
			// 开发上线了：够数就清除“需要开发”的提醒（R-87）；这次在线第一次挂上 ks wait 时告诉 PM（R-116）
			h.devUp(ctx, key, ev.Name == protocol.EventWait || (ev.Name == "Stop" && h.sessionQueueReachable(ctx, next, ev.Time)))
		case !online && wasOnline:
			h.devDown(key)
		}
	}
	if next.Role == roles.Advisor && ev.Name == protocol.EventWait {
		h.aideHint(ctx, next, false) // 顾问常驻但项目没有主助理：提示一次（R-190）
	}
	// 一轮做完或挂起待命：把排给它的待开始需求整批送过去（R-66）
	if (ev.Name == "Stop" || ev.Name == protocol.EventWait) && next.State != store.StateEnded {
		h.dispatch(ctx, key)
	}
	// 合格的 Rex Codex 一轮结束进入空闲时，若运行期间积压了待送达且需唤醒的消息，触发一次队列唤醒（R-902）。
	if (ev.Name == "Stop" || ev.Name == "Interrupt") && ev.AgentID == "" && next.Tool == protocol.ToolCodex && next.State != store.StateEnded {
		h.maybeWakeCodexQueue(ctx, key)
	}
	return nil
}

// sessionChanged 把会话的最新数据推给网页（R-56）：Agent 事件很密，同一批 300ms 内的变化合并成一次，
// 每个会话推一条完整数据，网页就地替换，不用整表重拉。
func (h *Hub) sessionChanged(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dirty[key] = true
	if h.dirtyTmr != nil {
		return
	}
	h.dirtyTmr = time.AfterFunc(sessionPushDelay, func() {
		h.mu.Lock()
		keys := h.dirty
		h.dirty = map[string]bool{}
		h.dirtyTmr = nil
		h.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for k := range keys {
			// 先读数据、后分配序号：列表若在两者之间查询，拿到的数据只会更新，下一次推送会再纠正
			if x, err := h.store.GetSession(ctx, k); err == nil {
				if x.Parked || x.State == store.StateParked || x.State == store.StateIdle || x.State == store.StateEnded || x.State == store.StateLost {
					h.discuss.clearSessionKey(x.Key)
				}
				h.enrichSessionKillInfo(ctx, &x)
				h.enrichSessionWorkspace(ctx, &x)
				h.broker.publishSession(x)
			} else {
				h.broker.publish("sessions")
			}
		}
	})
}

var sessionPushDelay = 300 * time.Millisecond

// pushDecisions 把设备上待注入的决策全集下发给 daemon。同一设备的「查库 → 下发」整体串行（R-413），
// 否则几个 goroutine 各自查完再下发，旧全集会晚于新全集到达，daemon 会把已送达的消息当成被重置而重送。
func (h *Hub) pushDecisions(ctx context.Context, deviceID string) {
	h.mu.Lock()
	c := h.conns[deviceID]
	h.mu.Unlock()
	if c == nil || c.isAwaitingHello() {
		return
	}
	c.pushMu.Lock()
	defer c.pushMu.Unlock()
	claimCap := c.supportsMessageClaim()
	now := time.Now().UTC()
	list, err := h.store.DecisionsForDevice(ctx, deviceID, now.Add(-redeliverWindow))
	if err != nil {
		h.log.Warn("查询待注入决策失败", "err", err)
		return
	}
	stale := h.staleDelivered(ctx, list)
	stopped, err := h.store.StoppedOnDevice(ctx, deviceID)
	if err != nil {
		h.log.Warn("查询已停下的会话失败", "err", err)
	}
	heldTell := h.snapshotTellHold()
	out := make([]protocol.Decision, 0, len(list))
	for _, d := range list {
		if stale[d.ID] {
			continue
		}
		// 停下的会话（R-291）：没送达的消息里只下发停下提醒和收尾要用的答复，其余排队等接任
		if x, ok := stopped[d.SessionKey]; ok && d.Status != store.DecDelivered && !stoppedPasses(x, d) {
			continue
		}
		// 正在短窗口攒批合并中的普通非 fyi 团队消息 / 系统自动通知暂不下发，避免同设备其它事件提前打断攒批（R-435）
		if d.Status == store.DecAnswered && isCoalescableTell(d) && heldTell[d.SessionKey] {
			continue
		}
		isPendingWebReply := d.Status == store.DecAnswered && d.Kind == store.KindNote && d.Question == store.WebReplyQuestion && d.RequirementID == ""
		if isPendingWebReply && !claimCap {
			// 向不支持 CapMessageClaim 的旧端下发快照前原子锁定 legacy_sent_at，确保旧端拿到缓存后即便断线 Hub 也保守只读；
			// 若此时并发撤回已胜出，直接跳过绝不下发旧正文。
			ok, latest, err := h.store.MarkDecisionLegacySent(ctx, d.ID, now)
			if err != nil {
				h.log.Warn("标记旧端已下发缓存失败", "decision", d.ID, "err", err)
				continue
			}
			if !ok {
				continue
			}
			d = latest
		}
		ansText := proxyText(d)
		if d.Kind == store.KindNote && d.Quote != nil {
			ansText = formatQuotedPrompt(ansText, d.Quote)
		}
		pd := protocol.Decision{ID: d.ID, Code: d.Code, SessionKey: d.SessionKey, Question: d.Question, Answer: ansText, Delivered: d.Status == store.DecDelivered,
			Kind: d.Kind, ReqCode: d.RequirementCode, ReqTitle: d.RequirementTitle, Quiet: store.QuietKind(d.Kind) && d.FYI,
			Replyable: d.Kind == store.KindTell && d.AssignedBy != "",
			Version: d.Version, ClaimRequired: isPendingWebReply && claimCap}
		if d.Kind == store.KindFeedback {
			pd.Advice = summary.Truncate(strings.Join(strings.Fields(d.Context), " "), maxFeedbackAdviceChars)
		}
		if d.Guest != nil {
			pd.Answer = guestNoteText(d) // 放入的访客留言（R-281）：写明来自谁、经哪个分享、针对什么
		}
		pd.Answer += h.takenNote(ctx, d) // 说某个身份下线的消息：那个身份已由别的会话接任时注明（R-319）
		if d.Kind == store.KindPlan {
			pd.ReqCode, pd.ReqTitle = d.PlanCode, d.Question // 计划进展：编号与标题是计划的
		}
		for _, f := range d.AnswerFiles {
			pd.Files = append(pd.Files, protocol.File{ID: f.ID, Name: f.Name, Mime: f.Mime})
		}
		if d.AnsweredAt != nil {
			pd.AnsweredAt = *d.AnsweredAt
		}
		out = append(out, pd)
	}
	c.send(protocol.Envelope{Type: protocol.MsgDecisions, Decisions: out})
}

// refreshDelivered 在需求状态变化后刷新关联会话所在设备的下行决策：已完成 / 重新交验收后，
// 恢复 / 压缩时就不再补发它上面的旧意见（R-58）。
func (h *Hub) refreshDelivered(ctx context.Context, r store.Requirement) {
	seen := map[string]bool{}
	for _, k := range r.Sessions {
		if x, err := h.store.GetSession(ctx, k); err == nil && !seen[x.DeviceID] {
			seen[x.DeviceID] = true
			h.pushDecisions(ctx, x.DeviceID)
		}
	}
}

// staleDelivered 挑出已送达、但会话恢复 / 压缩时不必再补发的决策（R-58）：
// 需求已完成或搁置；修改意见对应的需求已重新交验收；交出 / 排队的需求已不在待开始或进行中；
// 同一计划只留最新一条进展，计划不在进行中时一条都不留。
func (h *Hub) staleDelivered(ctx context.Context, list []store.Decision) map[string]bool {
	stale := map[string]bool{}
	reqs := map[string]string{}
	status := func(id string) string {
		st, ok := reqs[id]
		if !ok {
			if r, err := h.store.GetRequirement(ctx, id); err == nil {
				st = r.Status
			}
			reqs[id] = st
		}
		return st
	}
	plans := map[string]bool{}
	latest := map[string]string{} // 计划 → 最新一条进展
	for _, d := range list {
		if d.Kind == store.KindPlan && d.PlanID != "" {
			latest[d.PlanID] = d.ID // list 按编号升序，后来的覆盖前面的
			if _, ok := plans[d.PlanID]; !ok {
				p, err := h.store.GetPlan(ctx, d.PlanID)
				plans[d.PlanID] = err == nil && p.Status == store.PlanActive
			}
		}
	}
	now := time.Now()
	unlinkedBySession := map[string][]string{}
	for _, d := range list {
		if d.Status != store.DecDelivered {
			continue
		}
		if d.Kind == store.KindPlan {
			stale[d.ID] = d.PlanID != "" && (latest[d.PlanID] != d.ID || !plans[d.PlanID])
			continue
		}
		if d.Kind == store.KindRole || d.Kind == store.KindTell {
			stale[d.ID] = true // 身份变更只送达一次；压缩后补发的是当前身份的提示词
			continue
		}
		if d.Kind == store.KindAssetReview {
			stale[d.ID] = h.assetReviewStale(ctx, d) // 资源库的审核意见（R-351）：只补还在返工、没有新版本的
			continue
		}
		if d.RequirementID == "" {
			// 未关联需求的旧决策/工作台回复增加时间窗与条数收口上限，避免 24h 内越滚越多（R-435）
			refTime := d.DeliveredAt
			if refTime == nil {
				refTime = d.AnsweredAt
			}
			if refTime != nil && now.Sub(*refTime) > unlinkedRedeliverWindow {
				stale[d.ID] = true
				continue
			}
			unlinkedBySession[d.SessionKey] = append(unlinkedBySession[d.SessionKey], d.ID)
			continue
		}
		if d.Kind == store.KindReviewTask {
			// 审查任务：需求搁置 / 删除，或审查员已经交过意见，就不再补发（R-88）
			r, err := h.store.GetRequirement(ctx, d.RequirementID)
			stale[d.ID] = err != nil || r.Status == store.ReqShelved || reviewDone(r, d)
			continue
		}
		switch st := status(d.RequirementID); {
		case st == "" || st == store.ReqDone || st == store.ReqShelved:
			stale[d.ID] = true
		case d.Kind == store.KindFeedback && st == store.ReqReview:
			stale[d.ID] = true
		case (d.Kind == store.KindAssign || d.Kind == store.KindQueue) && st != store.ReqReady && st != store.ReqInProgress && st != store.ReqBlocked:
			stale[d.ID] = true
		}
	}
	for _, ids := range unlinkedBySession {
		if len(ids) > unlinkedRedeliverLimit {
			for _, id := range ids[:len(ids)-unlinkedRedeliverLimit] {
				stale[id] = true
			}
		}
	}
	return stale
}

// isCoalescableTell 判断一条记录是否属于可短窗口合并的普通非 fyi 团队消息或系统自动通知（R-435）。
// 用户答复、留言、退回、停下以及带 reply_to 的裁定回复均返回 false（维持 0 延迟立刻唤醒）。
func isCoalescableTell(d store.Decision) bool {
	return d.Kind == store.KindTell && !d.FYI && d.ReplyTo == ""
}

// SetTellCoalesceDelay 覆盖本 Hub 实例的非 fyi 团队消息合并窗口（测试用，R-435）。
func (h *Hub) SetTellCoalesceDelay(d time.Duration) {
	h.mu.Lock()
	h.tellDelayOverride = &d
	h.mu.Unlock()
}

func (h *Hub) tellCoalesceDelay(ctx context.Context) time.Duration {
	h.mu.Lock()
	override := h.tellDelayOverride
	h.mu.Unlock()
	if override != nil {
		return *override
	}
	s, err := h.Settings(ctx)
	if err != nil {
		return time.Duration(defaultTellCoalesceSeconds) * time.Second
	}
	return s.tellCoalesceDelay()
}

func (h *Hub) snapshotTellHold() map[string]bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.tellHold) == 0 {
		return nil
	}
	out := make(map[string]bool, len(h.tellHold))
	for k := range h.tellHold {
		out[k] = true
	}
	return out
}

// flushTellHold 在 0 延迟事件即将立刻唤醒 sessionKey 时，取消其正在等待的 tell 合并定时器并解除暂存，
// 让攒着的普通非 fyi 团队消息随本次 0 延迟唤醒一并送达，避免额外再唤醒一次（R-435）。
func (h *Hub) flushTellHold(sessionKey string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.tellHold, sessionKey)
	key := "tell|" + sessionKey
	if t := h.kicks[key]; t != nil {
		t.Stop()
		delete(h.kicks, key)
	}
}

// decisionsChanged 在决策变化后刷新相关设备的下行缓存并通知 Web。
func (h *Hub) decisionsChanged(ctx context.Context, d store.Decision) {
	h.notifyDecision(ctx, d, false)
}

// decisionsChangedNow 同 decisionsChanged，但团队消息不进短窗口合并，立即唤醒（R-583）。
func (h *Hub) decisionsChangedNow(ctx context.Context, d store.Decision) {
	h.notifyDecision(ctx, d, true)
}

func (h *Hub) notifyDecision(ctx context.Context, d store.Decision, now bool) {
	if d.Kind == store.KindDecision && d.Status != store.DecPending && d.Code != "" {
		tags := []string{pushTagDecision(d.Code)}
		ev := notify.EventDecisionRaised
		if d.RequestKind == store.RequestToolPermission && d.SessionKey != "" {
			tags = append(tags, pushTagSession(d.SessionKey, notify.EventWaitingApproval))
			ev = notify.EventWaitingApproval
		}
		h.dismissPush(d.ProjectID, ev, tags...)
	}
	h.broker.publish("decisions", "sessions", "requirements")
	if d.SessionKey == "" {
		return
	}
	if d.Kind == store.KindAssetReview && !d.FYI && assetReviewDelay > 0 {
		h.deferAssetReview(d)
		return
	}
	if !now && d.Status == store.DecAnswered && isCoalescableTell(d) {
		if delay := h.tellCoalesceDelay(ctx); delay > 0 {
			h.deferTell(d, delay)
			return
		}
	}
	if !(store.QuietKind(d.Kind) && d.FYI) {
		h.clearIdle(ctx, d.SessionKey) // 点名给它的（指派、答复、指名消息）照常唤醒，同时恢复待命超时的开发（R-229）
		h.flushTellHold(d.SessionKey)
	}
	if x, err := h.store.GetSession(ctx, d.SessionKey); err == nil {
		h.pushDecisions(ctx, x.DeviceID)
		if d.Status == store.DecAnswered && !(store.QuietKind(d.Kind) && d.FYI) {
			h.maybeWakeCodexQueue(ctx, x.Key)
		}
	}
}

// deferTell 将普通非 fyi 团队消息与系统自动通知在短窗口内攒批合并为一次唤醒（R-435）。
// 连续到达时顺延防抖，但单批最长不超过 2 倍窗口，防止持续消息流饿死。
func (h *Hub) deferTell(d store.Decision, delay time.Duration) {
	key := "tell|" + d.SessionKey
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tellHold == nil {
		h.tellHold = map[string]time.Time{}
	}
	now := time.Now()
	firstAt, exists := h.tellHold[d.SessionKey]
	if !exists {
		firstAt = now
		h.tellHold[d.SessionKey] = firstAt
	}
	maxCap := delay * 2
	remain := firstAt.Add(maxCap).Sub(now)
	if t := h.kicks[key]; t != nil {
		if remain > 0 {
			t.Reset(min(delay, remain))
		}
		return
	}
	wait := delay
	if remain > 0 && remain < wait {
		wait = remain
	}
	sessionKey := d.SessionKey
	h.kicks[key] = time.AfterFunc(wait, func() {
		h.mu.Lock()
		delete(h.kicks, key)
		delete(h.tellHold, sessionKey)
		h.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		h.clearIdle(ctx, sessionKey)
		if x, err := h.store.GetSession(ctx, sessionKey); err == nil {
			h.pushDecisions(ctx, x.DeviceID)
			h.maybeWakeCodexQueue(ctx, sessionKey)
		}
	})
}

// assetReviewDelay：连着审多件素材时攒一攒（R-391）。返工意见一条条产生，每条都会唤醒待命的会话，
// 会话会被叫醒十次、收到十条消息；攒到这段时间内没有新意见再一起送（会话下一轮开始时的送达不受影响，本来就一次带上全部）。
var assetReviewDelay = 5 * time.Second

// SetAssetReviewDelay 调整审核意见攒批的等待时间（测试用）。
func SetAssetReviewDelay(d time.Duration) { assetReviewDelay = d }

// deferAssetReview 在最后一条意见之后 assetReviewDelay 再唤醒会话，期间新的意见顺延，合并成一次送达。
func (h *Hub) deferAssetReview(d store.Decision) {
	key := "asset_review|" + d.SessionKey
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.kicks[key]; t != nil {
		t.Reset(assetReviewDelay)
		return
	}
	h.kicks[key] = time.AfterFunc(assetReviewDelay, func() {
		h.mu.Lock()
		delete(h.kicks, key)
		h.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		h.clearIdle(ctx, d.SessionKey)
		if x, err := h.store.GetSession(ctx, d.SessionKey); err == nil {
			h.pushDecisions(ctx, x.DeviceID)
			h.maybeWakeCodexQueue(ctx, d.SessionKey)
		}
	})
}

// notifySession 按会话所在项目的工作空间路由通知；同一会话同一事件 60 秒内只发一次。
func (h *Hub) notifySession(x store.Session, event, title, body string) {
	dedup := event + "|" + x.Key
	h.mu.Lock()
	if t, ok := h.notified[dedup]; ok && time.Since(t) < time.Minute {
		h.mu.Unlock()
		return
	}
	h.notified[dedup] = time.Now()
	h.mu.Unlock()
	name := x.ProjectName
	if name == "" {
		name = x.Cwd
	}
	h.sendNotify(x.ProjectID, notify.Message{
		Event: event,
		Tag:   pushTagSession(x.Key, event),
		Title: pushSessionTitle(title, name),
		Body:  pushSessionBody(x.Tool, x.DeviceName, body),
		Group: "kitestring",
	}, projPath(x.ProjectID, "?s="+url.QueryEscape(x.Key)))
}

// sendNotify 发送通知：离开期间先按推送分级过滤（R-210，见 away.go），不在离开时照旧发送。
// meta 可指定分级、关联编号与原因；不给时按事件类型取默认分级。
func (h *Hub) sendNotify(projectID string, m notify.Message, path string, meta ...pushMeta) {
	var pm pushMeta
	if len(meta) > 0 {
		pm = meta[0]
	}
	if !h.awayGate(projectID, m, path, pm) {
		return
	}
	h.deliverNotify(projectID, m, path)
}

// deliverNotify 异步发送通知。projectID 为空或项目未归属工作空间时使用默认渠道。
func (h *Hub) deliverNotify(projectID string, m notify.Message, path string) {
	m.Title, m.Body = h.redactText(m.Title, nil), h.redactText(m.Body, nil) // 已知凭据值隐去（R-295）
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s, err := h.Settings(ctx)
		if err != nil {
			return
		}
		cfg := s.NotifyDefault
		if projectID != "" {
			if w, err := h.store.WorkspaceForProject(ctx, projectID); err == nil && notify.HasChannel(w.Notify) {
				cfg = w.Notify
			}
		}
		// 系统推送（R-49）不依赖 Bark / 企业微信渠道，事件规则相同
		if pushWants(cfg, m.Event) {
			if _, err := h.sendPush(ctx, m, path, ""); err != nil {
				h.log.Warn("系统推送失败", "event", m.Event, "err", err)
			}
		}
		if !notify.HasChannel(cfg) || !notify.Wants(cfg, m.Event) {
			return
		}
		if s.PublicURL != "" {
			m.URL = s.PublicURL + path
		}
		if err := notify.Send(ctx, cfg, m); err != nil {
			h.log.Warn("发送通知失败", "event", m.Event, "err", err)
		}
	}()
}
