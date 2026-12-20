package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/roles"
)

// 在本机 Rex 交互终端里开启 Claude Code / Codex：
// 1. 复用纸鸢为该项目建的 rex session（按完整 ID），没有就 rex new 直接建带首个命令的终端；每个会话一个窗口。
// 2. 首条指令作为官方 CLI 的启动参数传入（参数数组），不送键；只传一个不敏感的短标识 KS_LAUNCH_ID。
// 3. 终端里的会话第一次经 hook 回报时，按短标识（Claude 还核对预先指定的会话 ID）对上开启请求。
// 4. 不关闭终端、不托管进程：结束按原生终端会话处理。

const (
	rexBindTimeout = 10 * time.Minute // 终端建好后等真实会话回报的最长时间
	rexStateFile   = "rex-launch.json"
	rexLaunchKeep  = 24 * time.Hour
)

// rexInitWait：开启结果最多等真实会话回报这么久，之后先返回「终端已开出」（单测可改短）。
var rexInitWait = startSessionInitWait

type rexLaunch struct {
	LaunchID        string    `json:"launch_id"`
	ReqID           string    `json:"req_id"`
	Tool            string    `json:"tool"`
	ProjectID       string    `json:"project_id,omitempty"`
	Role            string    `json:"role,omitempty"`
	Cwd             string    `json:"cwd"`
	ReadOnly        bool      `json:"read_only,omitempty"`
	FullAccess      bool      `json:"full_access,omitempty"`
	ExpectSID       string    `json:"expect_sid,omitempty"`
	Terminal        string    `json:"terminal,omitempty"`
	RexSession      string    `json:"rex_session,omitempty"`
	RexWindow       string    `json:"rex_window,omitempty"`
	SessionKey      string    `json:"session_key,omitempty"`
	CID             string    `json:"cid,omitempty"`
	Created         time.Time `json:"created"`
	Bound           bool      `json:"bound,omitempty"`
	BlockID         string    `json:"block_id,omitempty"`
	Instance        string    `json:"instance,omitempty"` // 绑定的 Agent 进程实例（pid@lstart），用于核对 Rex 终端内进程存活（R-902）
	OriginalCwd     string    `json:"original_cwd,omitempty"`
	WorktreeCreated bool      `json:"worktree_created,omitempty"`
	Acked           bool      `json:"acked,omitempty"`     // Hub 已确认写入数据库
	TimedOut        bool      `json:"timed_out,omitempty"` // 提醒过用户，仍能接收迟到的上线事件
	watching        bool
	isolate         bool
	spawning        bool
	started         chan struct{}         // 并发重放在创建结束前不能抢先回复失败
	early           map[string]earlyBind  // block ID → 会话 ID 与进程实例，等 Rex 的创建回包后核对
	returned        bool
	done            chan struct{}
}

type earlyBind struct {
	sid  string
	inst string
}

// keepAlive 避免运行超过 24 小时的已绑定 Rex 会话在重启或存盘时丢失绑定记录（R-902）。
func (l *rexLaunch) keepAlive() bool {
	if !l.Bound || l.SessionKey == "" {
		return false
	}
	if l.Instance != "" {
		return instanceAlive(l.Instance)
	}
	return time.Since(l.Created) <= 7*24*time.Hour
}

type rexStateDisk struct {
	Sessions map[string]string     `json:"sessions"` // 项目键 → 纸鸢建的 rex session 完整 ID
	Launches map[string]*rexLaunch `json:"launches"`
}

type rexRuntime struct {
	mu        sync.Mutex
	loaded    bool
	state     rexStateDisk
	projLocks map[string]*sync.Mutex
	// 测试注入
	cliFn     func() (*relay.RexCLI, error)
	toolBinFn func(tool string) (string, error)
	installer func() *relay.RexInstaller
	probeFn   func(ctx context.Context) protocol.RexInfo
	// 安装
	installing  bool
	lastInstall *protocol.RexInstallState
	lastInfo    *protocol.RexInfo
}

// SetRexForTest 注入模拟的 rex 命令与工具路径（单测 / 隔离端到端测试用，不会碰真实 Rex）。
func (d *Daemon) SetRexForTest(cli func() (*relay.RexCLI, error), toolBin func(tool string) (string, error), probe func(ctx context.Context) protocol.RexInfo, installer func() *relay.RexInstaller) {
	d.rex.mu.Lock()
	d.rex.cliFn, d.rex.toolBinFn, d.rex.probeFn, d.rex.installer = cli, toolBin, probe, installer
	d.rex.mu.Unlock()
}

func (d *Daemon) rexFaked() bool {
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	return d.rex.cliFn != nil
}

func (r *rexRuntime) loadLocked() {
	if r.loaded {
		return
	}
	r.loaded = true
	r.state = rexStateDisk{Sessions: map[string]string{}, Launches: map[string]*rexLaunch{}}
	b, err := os.ReadFile(filepath.Join(Home(), rexStateFile))
	if err != nil {
		return
	}
	var s rexStateDisk
	if json.Unmarshal(b, &s) != nil {
		return
	}
	if s.Sessions != nil {
		r.state.Sessions = s.Sessions
	}
	for id, l := range s.Launches {
		if l == nil || (time.Since(l.Created) > rexLaunchKeep && !l.keepAlive()) {
			continue
		}
		l.returned = true // 重启前已返回过开启结果；之后对上就补发 MsgLaunchBound
		l.done = make(chan struct{})
		if l.Bound {
			close(l.done)
		}
		r.state.Launches[id] = l
	}
}

func (r *rexRuntime) saveLocked() error {
	for id, l := range r.state.Launches {
		if time.Since(l.Created) > rexLaunchKeep && !l.keepAlive() {
			delete(r.state.Launches, id)
		}
	}
	b, err := json.MarshalIndent(r.state, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(Home(), rexStateFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (r *rexRuntime) projectLock(key string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.projLocks == nil {
		r.projLocks = map[string]*sync.Mutex{}
	}
	m := r.projLocks[key]
	if m == nil {
		m = &sync.Mutex{}
		r.projLocks[key] = m
	}
	return m
}

// newUUID 生成 v4 UUID（claude --session-id 要求 UUID 格式）。
func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func (d *Daemon) rexCLI() (*relay.RexCLI, error) {
	d.rex.mu.Lock()
	fn := d.rex.cliFn
	d.rex.mu.Unlock()
	if fn != nil {
		return fn()
	}
	loc, ok := relay.FindRex()
	if !ok {
		return nil, errors.New("本机找不到 rex 命令")
	}
	return &relay.RexCLI{Bin: loc.Path}, nil
}

func (d *Daemon) rexToolBin(tool string) (string, error) {
	d.rex.mu.Lock()
	fn := d.rex.toolBinFn
	d.rex.mu.Unlock()
	if fn != nil {
		return fn(tool)
	}
	return relay.FindTool(tool)
}

// probeRex 检测本机 Rex（测试环境未注入时不碰真实 Rex）。
func (d *Daemon) probeRex(ctx context.Context) *protocol.RexInfo {
	d.rex.mu.Lock()
	fn := d.rex.probeFn
	d.rex.mu.Unlock()
	var info protocol.RexInfo
	switch {
	case fn != nil:
		info = fn(ctx)
	case testing.Testing():
		return nil
	default:
		var cli *relay.RexCLI
		if s := strings.TrimSpace(os.Getenv(relay.RexServerEnv)); s != "" {
			if loc, ok := relay.FindRex(); ok {
				cli = &relay.RexCLI{Bin: loc.Path, Server: s}
			}
		}
		info = relay.ProbeRex(ctx, cli)
	}
	d.rex.mu.Lock()
	if d.rex.installing {
		info.State = protocol.RexInstalling
	}
	if d.rex.lastInstall != nil {
		in := *d.rex.lastInstall
		info.Install = &in
	}
	cp := info
	d.rex.lastInfo = &cp
	d.rex.mu.Unlock()
	return &info
}

func (d *Daemon) reportRex(ctx context.Context) {
	if info := d.probeRex(ctx); info != nil {
		d.sendDirect(protocol.Envelope{Type: protocol.MsgDeviceRex, DeviceRex: info})
	}
}

func rexProjectKey(q protocol.StartSessionReq) string {
	if q.ProjectID != "" {
		return "p:" + q.ProjectID
	}
	return "d:" + strings.ToLower(filepath.Clean(q.Cwd))
}

func rexFail(q protocol.StartSessionReq, tool, cwd string, wt bool, msg string) protocol.StartSessionResult {
	return protocol.StartSessionResult{ReqID: q.ReqID, OK: false, Tool: tool, ActualCwd: cwd, WorktreeCreated: wt, Launch: protocol.LaunchRex, Stage: protocol.StageFailed, Error: msg}
}

// startRexSession 在本机 Rex 里开启交互式会话并等真实会话回报（最多 startSessionInitWait）。
func (d *Daemon) startRexSession(ctx context.Context, q protocol.StartSessionReq, tool, cwd string, wtCreated bool, l *rexLaunch) protocol.StartSessionResult {
	if tool != protocol.ToolClaude && tool != protocol.ToolCodex {
		return rexFail(q, tool, cwd, wtCreated, fmt.Sprintf("不支持在 Rex 终端里开启 %s", tool))
	}
	cli, err := d.rexCLI()
	if err != nil {
		go d.reportRex(context.Background())
		return rexFail(q, tool, cwd, wtCreated, "本机 Rex 未就绪："+err.Error())
	}
	// 启动前复核本机条件：Rex 服务可连、工具可执行
	if st, note := cli.ServerStatus(ctx); st != protocol.RexReady {
		go d.reportRex(context.Background())
		return rexFail(q, tool, cwd, wtCreated, "本机 Rex 未就绪："+note)
	}
	bin, err := d.rexToolBin(tool)
	if err != nil {
		return rexFail(q, tool, cwd, wtCreated, fmt.Sprintf("本机找不到 %s 命令", tool))
	}
	effectiveFullAccess := tool == protocol.ToolCodex && q.CodexFullAccess && !q.ReadOnly && !strings.EqualFold(strings.TrimSpace(q.Mode), protocol.SessionModePlan)
	codexCompactLimit := 0
	if tool == protocol.ToolCodex {
		codexCompactLimit = q.CodexAutoCompactTokenLimit
	}
	if !d.rexFaked() {
		// Hub 上一次快照与实际启动可能相隔很久。再检查本机的这个工具，不探测其他账号。
		info := relay.ProbeInteractiveTool(ctx, tool, bin)
		if tool == protocol.ToolCodex && !info.CodexNoDaemon {
			return rexFail(q, tool, cwd, wtCreated, protocol.CodexRexUnavailable)
		}
		if effectiveFullAccess && !info.CodexFullAccess {
			return rexFail(q, tool, cwd, wtCreated, "本机 Codex 版本不支持完整访问参数，请更新 Codex 后重新检测")
		}
		if codexCompactLimit > 0 && !info.CodexAutoCompact {
			return rexFail(q, tool, cwd, wtCreated, "本机 Codex 版本不支持传入自动压缩阈值，请更新 Codex 后重新检测")
		}
		if !info.MinVersionOK || info.WrapperOnly || (info.AuthState != protocol.AuthLoggedIn && !(q.ManualLogin && info.AuthState == protocol.AuthUnknown)) {
			return rexFail(q, tool, cwd, wtCreated, "本机工具版本或登录状态不满足开启条件，请重新检测")
		}
	}
	argv, err := relay.BuildInteractiveArgv(relay.InteractiveLaunch{
		Tool:                       tool,
		Bin:                        bin,
		SessionID:                  l.ExpectSID,
		Cwd:                        cwd,
		Model:                      q.Model,
		Mode:                       q.Mode,
		ReadOnly:                   q.ReadOnly,
		CodexFullAccess:            effectiveFullAccess,
		CodexAutoCompactTokenLimit: codexCompactLimit,
		Prompt:                     q.Prompt,
	})
	if err != nil {
		return rexFail(q, tool, cwd, wtCreated, err.Error())
	}
	roleName := "会话"
	if q.Role != "" {
		roleName = roles.Name(q.Role)
	}
	sessLabel := relay.RexLabel("纸鸢", q.ProjectName)
	winLabel := relay.RexLabel(roleName, tool)
	sp := relay.RexSpawn{
		SessionLabel: sessLabel,
		WindowLabel:  winLabel,
		Cwd:          cwd,
		Env:          []string{relay.LaunchIDEnv + "=" + l.LaunchID},
		Argv:         argv,
	}

	// 同一项目的首次创建串行，避免并发请求各建一个 session
	pk := rexProjectKey(q)
	lock := d.rex.projectLock(pk)
	lock.Lock()
	d.rex.mu.Lock()
	d.rex.loadLocked()
	saved := d.rex.state.Sessions[pk]
	// 开终端之前先持久化，重启或请求重放不能再启动一次。
	l.Cwd, l.WorktreeCreated = cwd, wtCreated
	if err := d.rex.saveLocked(); err != nil {
		d.rex.mu.Unlock()
		lock.Unlock()
		return rexFail(q, tool, cwd, wtCreated, "无法保存 Rex 开启记录："+err.Error())
	}
	d.rex.mu.Unlock()

	var term relay.RexTerminal
	if saved != "" {
		exists, xerr := cli.SessionExists(ctx, saved)
		if xerr != nil {
			lock.Unlock()
			return rexFail(q, tool, cwd, wtCreated, xerr.Error())
		}
		if exists {
			term, err = cli.NewWindow(ctx, saved, sp)
			if errors.Is(err, relay.ErrRexSessionGone) {
				saved = ""
			}
		} else {
			saved = ""
		}
	}
	if saved == "" {
		term, err = cli.NewSession(ctx, sp)
	}
	d.rex.mu.Lock()
	if err != nil {
		if errors.Is(err, relay.ErrRexUncertain) {
			// 创建命令的回包丢失不代表终端没开。保留编号，禁止自动再开。
			l.spawning = false
			l.returned = true
			l.Terminal = sessLabel + " / " + winLabel
			d.watchRexIfNeededLocked(l)
			d.rex.saveLocked()
			res := l.resultLocked()
			res.Stage = protocol.StageNeedsUser
			d.rex.mu.Unlock()
			lock.Unlock()
			return res
		}
		d.rex.mu.Unlock()
		lock.Unlock()
		return rexFail(q, tool, cwd, wtCreated, err.Error())
	}
	d.rex.state.Sessions[pk] = term.SessionID
	l.RexSession, l.RexWindow, l.BlockID = term.SessionID, term.WindowID, term.BlockID
	l.Terminal = sessLabel + " / " + winLabel
	l.spawning = false
	early := l.early[l.BlockID]
	l.early = nil
	if early.sid != "" {
		l.bindLocked(early.sid, early.inst)
	}
	d.rex.saveLocked()
	d.rex.mu.Unlock()
	lock.Unlock()
	if early.sid != "" && !q.ReadOnly && q.Role != roles.Lite {
		d.markWriteDirOccupied(cwd, protocol.SessionKey(tool, early.sid))
	}
	timer := time.NewTimer(rexInitWait)
	defer timer.Stop()
	select {
	case <-l.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	d.rex.mu.Lock()
	defer d.rex.mu.Unlock()
	l.returned = true
	d.watchRexIfNeededLocked(l)
	return l.resultLocked()
}

// handleRexInstall 执行固定的 Rex 安装 / 启动服务流程；同一时间只跑一个，重复请求只回报当前进度。
func (d *Daemon) handleRexInstall(q protocol.RexInstallReq) {
	d.rex.mu.Lock()
	if d.rex.installing {
		d.rex.mu.Unlock()
		d.reportRex(context.Background())
		return
	}
	mk := d.rex.installer
	if mk == nil && testing.Testing() {
		d.rex.mu.Unlock()
		d.setRexInstall(q, protocol.RexPhaseFailed, "测试环境禁止真实安装", "", nil, "")
		d.reportRex(context.Background())
		return
	}
	d.rex.installing = true
	d.rex.mu.Unlock()
	defer func() {
		d.rex.mu.Lock()
		d.rex.installing = false
		d.rex.mu.Unlock()
		d.reportRex(context.Background())
	}()
	var inst *relay.RexInstaller
	if mk != nil {
		inst = mk()
	} else {
		inst = &relay.RexInstaller{}
	}
	goos := inst.GOOS
	if goos == "" {
		goos = runtimeGOOS()
	}
	inst.Progress = func(phase, msg string) {
		d.setRexInstall(q, phase, msg, "", nil, "")
		d.reportRex(context.Background())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	d.setRexInstall(q, protocol.RexPhaseQueued, "开始处理", "", nil, "")
	d.reportRex(ctx)

	bin := ""
	version := ""
	action := q.Action
	if action == protocol.RexActionInstall {
		if cli, err := d.rexCLI(); err == nil && cli.Bin != "" {
			// 已有 rex：不重复安装，只启动服务
			bin = cli.Bin
			action = protocol.RexActionStartServer
			d.setRexInstall(q, protocol.RexPhaseStarting, "已找到 rex，跳过下载，直接启动服务", "", nil, "")
		} else {
			if !relay.RexInstallSupported() && inst.GOOS == "" {
				cmds, doc := relay.RexManualSteps(goos, q.Action)
				d.setRexInstall(q, protocol.RexPhaseFailed, "这台设备的系统或架构不能一键安装 Rex", "", cmds, doc)
				return
			}
			p, v, err := inst.Install(ctx)
			if err != nil {
				cmds, doc := relay.RexManualSteps(goos, q.Action)
				d.setRexInstall(q, protocol.RexPhaseFailed, err.Error(), "", cmds, doc)
				d.log.Warn("安装 Rex 失败", "err", err)
				return
			}
			bin, version = p, v
		}
	} else {
		cli, err := d.rexCLI()
		if err != nil {
			cmds, doc := relay.RexManualSteps(goos, protocol.RexActionInstall)
			d.setRexInstall(q, protocol.RexPhaseFailed, "本机找不到 rex 命令，请先安装", "", cmds, doc)
			return
		}
		bin = cli.Bin
	}
	d.setRexInstall(q, protocol.RexPhaseStarting, "启动 Rex 服务", version, nil, "")
	d.reportRex(ctx)
	persisted, note, err := inst.StartRexServer(ctx, bin, q.Persist)
	if err != nil {
		cmds, doc := relay.RexManualSteps(goos, protocol.RexActionStartServer)
		msg := "程序已就位，但服务没有启动：" + err.Error()
		if action == protocol.RexActionStartServer && version == "" {
			msg = err.Error()
		}
		d.setRexInstall(q, protocol.RexPhasePartial, msg, version, cmds, doc)
		return
	}
	// 命令退出码不代表相同账号下的本机端点已经可达。
	if mk == nil {
		probe := relay.ProbeRex(ctx, &relay.RexCLI{Bin: bin})
		if probe.State != protocol.RexReady {
			cmds, doc := relay.RexManualSteps(goos, protocol.RexActionStartServer)
			d.setRexInstall(q, protocol.RexPhasePartial, "Rex 服务尚未就绪，"+probe.Note, version, cmds, doc)
			return
		}
	}
	msg := "Rex 已就绪"
	if persisted {
		msg += "，已设为自动运行"
	}
	phase := protocol.RexPhaseDone
	if note != "" {
		msg += "。" + note
		if q.Persist && !persisted {
			phase = protocol.RexPhasePartial
		}
	}
	d.setRexInstall(q, phase, msg, version, nil, "")
}

func (d *Daemon) setRexInstall(q protocol.RexInstallReq, phase, msg, version string, cmds []string, doc string) {
	d.rex.mu.Lock()
	d.rex.lastInstall = &protocol.RexInstallState{
		ReqID: q.ReqID, Action: q.Action, Phase: phase, Message: msg, Version: version, Commands: cmds, DocURL: doc, UpdatedAt: time.Now().UTC(),
	}
	d.rex.mu.Unlock()
}

func runtimeGOOS() string { return runtime.GOOS }

// SetProbeToolsForTest 注入模拟的工具检测（端到端测试用，避免读本机真实工具）。
func (d *Daemon) SetProbeToolsForTest(fn func(ctx context.Context) ([]protocol.DeviceToolInfo, *protocol.AgyQuota)) {
	d.mu.Lock()
	d.probeToolsFn = fn
	d.mu.Unlock()
}
