package relay

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// AgyACPMinVersion 是启用 agy acp --stdio 托管会话的最低版本（R-639，实测 1.5.25）。
const AgyACPMinVersion = "1.5.25"

// SupportsAgyACP 检查本机是否安装了满足最低版本要求的 agy 以支持 ACP 托管会话（R-639）。
func SupportsAgyACP(ctx context.Context) bool {
	drv := &AgyDriver{}
	bin, err := drv.resolveAgyBin()
	if err != nil {
		return false
	}
	ver, err := drv.AgyVersion(ctx, bin)
	if err != nil {
		return false
	}
	return AgyVersionAtLeast(ver, AgyACPMinVersion)
}

// ACPImageMaxBytes 是通过 ACP image content block 直传图片的最大字节数（4MB，超限降级为传路径）。
const ACPImageMaxBytes = 4 << 20

// ACPImage 是随 session/prompt 直传的图片内容块。
type ACPImage struct {
	Data     []byte
	MimeType string
	Path     string
}

// ACPPermEvent 是 agy acp 服务端发来的 session/request_permission 请求（R-639）。
type ACPPermEvent struct {
	RPCID      json.RawMessage
	SessionID  string
	ToolCallID string
	ToolName   string
	ToolKind   string
	Title      string
	Summary    string
	RawInput   string
	Reason     string
	Mode       string
	Options    []protocol.PermOption
}

// ACPUpdateEvent 是 agy acp session/update 通知中的结构化摘要。
type ACPUpdateEvent struct {
	SessionID     string
	Kind          string // tool_call | tool_call_update | usage_update | current_mode_update | agent_message_chunk | available_commands_update | config_option_update
	ToolCallID    string
	ToolName      string
	ToolKind      string
	ToolStatus    string
	ToolTitle     string
	ModeID        string
	ModelID       string
	ContextUsed   int
	ContextMax    int
	TextChunk     string
	Commands      []string
	HasCompactCmd bool
}

// ACPPromptResult 是单轮 session/prompt 的完成结果。
type ACPPromptResult struct {
	StopReason string
	ReplyText  string
}

// StartACPOpts 是启动或接回一个 agy acp --stdio 会话的参数。
type StartACPOpts struct {
	Bin      string
	Cwd      string
	Model    string
	Mode     string
	ReadOnly bool
	// SkipPermissions 为 true 时带 --dangerously-skip-permissions 启动，agy 不再发 session/request_permission（R-652）。
	// 只给开发等可写会话用；只读会话（评审 / 顾问）不带，靠 plan 模式和 daemon 兜底拒绝写 / 执行。
	SkipPermissions bool
	ResumeSessionID string // 非空时通过 session/resume（退回 session/load）接回原会话
	InitTimeout     time.Duration
	Logf            func(format string, args ...any)
	OnPermission    func(ev ACPPermEvent)
	OnUpdate        func(ev ACPUpdateEvent)
	OnExit          func(err error)
	// CmdFactory 可选：测试注入自定义 stdio 子进程，替代真实 agy acp --stdio。
	CmdFactory func(ctx context.Context, cwd string) (*exec.Cmd, error)
}

// ACPClient 维护单个 agy acp --stdio 子进程的 JSON-RPC 2.0 通信与生命周期（R-639）。
type ACPClient struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	cwd       string
	readOnly  bool
	sessionID string
	mode      string
	model     string // 实际生效的模型 ID（指定了模型且切换成功时），没指定为空
	agentName string
	agentVer  string
	canImage  bool
	canResume bool
	canLoad   bool
	// available_commands_update 快照（R-904）：保留命令清单与 compact 命令可用性，供设备端判定压缩能力。
	commandsSeen      bool
	hasCompactCmd     bool
	availableCommands []string
	commandsUpdatedAt time.Time

	logf   func(format string, args ...any)
	onPerm func(ev ACPPermEvent)
	onUpd  func(ev ACPUpdateEvent)
	onExit func(err error)

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  atomic.Int64
	pending map[int64]chan rpcResponse
	closed  bool
	done    chan struct{}
	exitErr error

	// 当前轮次的回复文本缓冲（供无 hook 兜底与诊断用）
	replyMu  sync.Mutex
	replyBuf strings.Builder
}

type rpcResponse struct {
	Result json.RawMessage
	Err    *rpcError
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("ACP RPC error %d: %s", e.Code, e.Message)
}

// agyACPArgs 返回启动 agy acp 的参数；skipPerms 为 true 时跳过权限确认（R-652，与终端 agy 一致）。
func agyACPArgs(skipPerms bool) []string {
	args := []string{"acp", "--stdio"}
	if skipPerms {
		args = append(args, "--dangerously-skip-permissions")
	}
	return args
}

// StartACP 启动 agy acp --stdio，完成 initialize + session/new（或 session/resume）+ session/set_mode。
func StartACP(ctx context.Context, opts StartACPOpts) (*ACPClient, error) {
	cwd := strings.TrimSpace(opts.Cwd)
	if cwd == "" {
		return nil, errors.New("启动 agy acp 缺少工作目录")
	}
	initWait := opts.InitTimeout
	if initWait <= 0 {
		initWait = 35 * time.Second
	}
	initCtx, cancel := context.WithTimeout(ctx, initWait)
	defer cancel()

	var cmd *exec.Cmd
	var err error
	if opts.CmdFactory != nil {
		cmd, err = opts.CmdFactory(context.Background(), cwd)
		if err != nil {
			return nil, err
		}
	} else {
		bin := strings.TrimSpace(opts.Bin)
		if bin == "" {
			drv := &AgyDriver{}
			bin, err = drv.resolveAgyBin()
			if err != nil {
				return nil, fmt.Errorf("未找到 agy 命令：%w", err)
			}
		}
		cmd = exec.Command(bin, agyACPArgs(opts.SkipPermissions && !opts.ReadOnly)...)
		cmd.Dir = cwd
		cmd.Env = append(withToolDirInPath(agyChildEnv(os.Environ()), bin), "KS_MANAGED_BY_DAEMON=1")
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("创建 agy acp stdin 管道失败：%w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("创建 agy acp stdout 管道失败：%w", err)
	}
	stderrBuf := &limitedBuffer{max: 4096}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("启动 agy acp 失败：%w", err)
	}

	c := &ACPClient{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		cwd:      cwd,
		readOnly: opts.ReadOnly,
		mode:     protocol.NormalizeAgyACPMode(opts.Mode, opts.ReadOnly),
		logf:     opts.Logf,
		onPerm:   opts.OnPermission,
		onUpd:    opts.OnUpdate,
		onExit:   opts.OnExit,
		pending:  make(map[int64]chan rpcResponse),
		done:     make(chan struct{}),
	}
	go c.readLoop()

	cleanup := func(e error) (*ACPClient, error) {
		_ = c.Close()
		if msg := oneLineClip(stderrBuf.String(), 200); msg != "" {
			return nil, fmt.Errorf("%w（stderr: %s）", e, msg)
		}
		return nil, e
	}

	// 1. initialize
	initRes, err := c.call(initCtx, "initialize", map[string]any{
		"protocolVersion": 1,
		"clientInfo":      map[string]string{"name": "kitestring", "version": "1.0"},
	})
	if err != nil {
		return cleanup(fmt.Errorf("agy acp initialize 失败：%w", err))
	}
	var initParsed struct {
		AgentInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"agentInfo"`
		AgentCapabilities struct {
			LoadSession        bool `json:"loadSession"`
			PromptCapabilities struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
			SessionCapabilities struct {
				Resume map[string]any `json:"resume"`
				Load   map[string]any `json:"load"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(initRes, &initParsed) == nil {
		c.agentName = strings.TrimSpace(initParsed.AgentInfo.Name)
		c.agentVer = ParseAgyVersion(initParsed.AgentInfo.Version)
		if c.agentVer == "" {
			c.agentVer = strings.TrimSpace(initParsed.AgentInfo.Version)
		}
		c.canImage = initParsed.AgentCapabilities.PromptCapabilities.Image
		c.canLoad = initParsed.AgentCapabilities.LoadSession || initParsed.AgentCapabilities.SessionCapabilities.Load != nil
		c.canResume = initParsed.AgentCapabilities.SessionCapabilities.Resume != nil
	}

	// 2. session/new 或 session/resume（退回 session/load）
	var sessModels acpSessionModels
	if rid := strings.TrimSpace(opts.ResumeSessionID); rid != "" {
		resParams := map[string]any{
			"sessionId":  rid,
			"cwd":        cwd,
			"mcpServers": []any{},
		}
		resumeRes, rerr := c.call(initCtx, "session/resume", resParams)
		if rerr == nil {
			sessModels = parseACPSessionModels(resumeRes)
		}
		if rerr != nil {
			if c.logf != nil {
				c.logf("agy acp session/resume 失败，尝试 session/load：%v", rerr)
			}
			loadRes, lerr := c.call(initCtx, "session/load", resParams)
			if lerr != nil {
				return cleanup(fmt.Errorf("agy acp 接回会话 %s 失败（resume: %v; load: %v）", rid, rerr, lerr))
			}
			sessModels = parseACPSessionModels(loadRes)
		}
		c.sessionID = rid
	} else {
		newParams := map[string]any{
			"cwd":        cwd,
			"mcpServers": []any{},
		}
		newRes, nerr := c.call(initCtx, "session/new", newParams)
		if nerr != nil {
			return cleanup(fmt.Errorf("agy acp session/new 失败：%w", nerr))
		}
		var sessOut struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(newRes, &sessOut); err != nil || strings.TrimSpace(sessOut.SessionID) == "" {
			return cleanup(fmt.Errorf("agy acp session/new 未返回 sessionId"))
		}
		c.sessionID = strings.TrimSpace(sessOut.SessionID)
		sessModels = parseACPSessionModels(newRes)
	}

	// 3. session/set_mode（必须每次新建和 resume 后都显式下发：实测 resume 会重置为 default！）
	if _, merr := c.call(initCtx, "session/set_mode", map[string]any{
		"sessionId": c.sessionID,
		"modeId":    c.mode,
	}); merr != nil {
		return cleanup(fmt.Errorf("agy acp session/set_mode(%s) 失败：%w", c.mode, merr))
	}

	// 4. 可选：显式指定模型（R-731）。按 session/new 返回的可选模型把简写（如 carbon）对到完整模型 ID；
	// 新开的会话对不上或切换失败就报错并列出可选值，不再静默沿用默认模型。
	// 接回的会话（重启恢复）只记日志，不因模型问题接不回来。
	if m := sanitizeExactModel(opts.Model); m != "" {
		resumed := strings.TrimSpace(opts.ResumeSessionID) != ""
		id, rerr := resolveAgyModel(m, sessModels)
		if rerr != nil {
			if !resumed {
				_ = c.Close()
				return nil, rerr
			}
			if c.logf != nil {
				c.logf("agy acp 接回会话时模型 %s 对不上（沿用会话原模型）：%v", m, rerr)
			}
		} else {
			if _, err := c.call(initCtx, "session/set_model", map[string]any{
				"sessionId": c.sessionID,
				"modelId":   id,
			}); err != nil {
				if !resumed {
					_ = c.Close()
					return nil, fmt.Errorf("无法切换到模型「%s」：%v", id, err)
				}
				if c.logf != nil {
					c.logf("agy acp session/set_model(%s) 未生效（沿用会话原模型）：%v", id, err)
				}
			} else {
				c.model = id
				if id != m && c.logf != nil {
					c.logf("agy acp 模型 %s 对应到 %s", m, id)
				}
			}
		}
	}

	return c, nil
}

func (c *ACPClient) SessionID() string { return c.sessionID }
func (c *ACPClient) Mode() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mode
}

// Model 返回指定模型时实际生效的模型 ID；没指定或没切换成功时为空。
func (c *ACPClient) Model() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.model
}
func (c *ACPClient) AgentName() string    { return c.agentName }
func (c *ACPClient) AgentVersion() string { return c.agentVer }

// HasCompactCommand 返回最近一次 available_commands_update 是否声明了 compact 命令（R-904）。
func (c *ACPClient) HasCompactCommand() (has bool, seen bool, updatedAt time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hasCompactCmd, c.commandsSeen, c.commandsUpdatedAt
}
func (c *ACPClient) ReadOnly() bool { return c.readOnly }
func (c *ACPClient) Cwd() string    { return c.cwd }
func (c *ACPClient) CanImage() bool { return c.canImage }
func (c *ACPClient) Done() <-chan struct{} {
	return c.done
}

func (c *ACPClient) PID() int {
	if c.cmd != nil && c.cmd.Process != nil {
		return c.cmd.Process.Pid
	}
	return 0
}

func (c *ACPClient) Alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// Prompt 向当前 ACP 会话发送一轮消息（支持文本 + 图片内容块），阻塞到该轮完成或 ctx 取消。
func (c *ACPClient) Prompt(ctx context.Context, text string, images []ACPImage) (ACPPromptResult, error) {
	return c.PromptWithOnSent(ctx, text, images, nil)
}

func (c *ACPClient) PromptWithOnSent(ctx context.Context, text string, images []ACPImage, onSent func()) (ACPPromptResult, error) {
	blocks := make([]map[string]any, 0, 1+len(images))
	var fallbackPaths []string
	for _, img := range images {
		if c.canImage && len(img.Data) > 0 && len(img.Data) <= ACPImageMaxBytes && strings.HasPrefix(img.MimeType, "image/") {
			blocks = append(blocks, map[string]any{
				"type":     "image",
				"data":     base64.StdEncoding.EncodeToString(img.Data),
				"mimeType": img.MimeType,
			})
		} else if img.Path != "" {
			fallbackPaths = append(fallbackPaths, img.Path)
		}
	}
	fullText := strings.TrimSpace(text)
	if len(fallbackPaths) > 0 {
		if fullText != "" {
			fullText += "\n"
		}
		fullText += "附件路径：" + strings.Join(fallbackPaths, "、")
	}
	if fullText != "" || len(blocks) == 0 {
		blocks = append([]map[string]any{{"type": "text", "text": fullText}}, blocks...)
	}

	c.replyMu.Lock()
	c.replyBuf.Reset()
	c.replyMu.Unlock()

	raw, err := c.callWithOnSent(ctx, "session/prompt", map[string]any{
		"sessionId": c.sessionID,
		"prompt":    blocks,
	}, onSent)
	if err != nil {
		return ACPPromptResult{}, err
	}
	var out struct {
		StopReason string `json:"stopReason"`
	}
	_ = json.Unmarshal(raw, &out)

	c.replyMu.Lock()
	reply := strings.TrimSpace(c.replyBuf.String())
	c.replyMu.Unlock()

	return ACPPromptResult{
		StopReason: out.StopReason,
		ReplyText:  reply,
	}, nil
}

// Cancel 发送 session/cancel 通知，干净中止当前正在执行的轮次（保留会话本身）。
func (c *ACPClient) Cancel() error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params": map[string]any{
			"sessionId": c.sessionID,
		},
	})
}

// ReplyPermission 回复 agy acp 发来的 session/request_permission 请求。
func (c *ACPClient) ReplyPermission(rpcID json.RawMessage, optionID string, cancelled bool) error {
	outcome := map[string]any{"outcome": "cancelled"}
	if !cancelled {
		if strings.TrimSpace(optionID) == "" {
			optionID = "deny"
		}
		outcome = map[string]any{
			"outcome":  "selected",
			"optionId": optionID,
		}
	}
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      rpcID,
		"result": map[string]any{
			"outcome": outcome,
		},
	})
}

// Close 优雅结束 agy acp 子进程（先关闭 stdin + SIGTERM，2s 未退再 SIGKILL）。
func (c *ACPClient) Close() error {
	c.mu.Lock()
	already := c.closed
	c.closed = true
	c.mu.Unlock()
	if !already {
		_ = c.stdin.Close()
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Signal(syscall.SIGTERM)
		}
	}
	select {
	case <-c.done:
		return nil
	case <-time.After(2 * time.Second):
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		<-c.done
		return nil
	}
}

func (c *ACPClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.callWithOnSent(ctx, method, params, nil)
}

func (c *ACPClient) callWithOnSent(ctx context.Context, method string, params any, onSent func()) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcResponse, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("ACP 连接已关闭")
	}
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		return nil, err
	}
	if onSent != nil {
		onSent()
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("agy acp 进程已退出")
		}
		if resp.Err != nil {
			return nil, resp.Err
		}
		return resp.Result, nil
	case <-c.done:
		if c.exitErr != nil {
			return nil, fmt.Errorf("agy acp 进程已退出：%w", c.exitErr)
		}
		return nil, errors.New("agy acp 进程已退出")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *ACPClient) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(b)
	return err
}

func (c *ACPClient) readLoop() {
	defer func() {
		werr := c.cmd.Wait()
		c.mu.Lock()
		c.closed = true
		c.exitErr = werr
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.done)
		if c.onExit != nil {
			c.onExit(werr)
		}
	}()

	br := bufio.NewReaderSize(c.stdout, 128*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(string(line))
			if trimmed != "" && trimmed[0] == '{' {
				c.dispatchLine([]byte(trimmed))
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *ACPClient) dispatchLine(raw []byte) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}

	// 1. Server → Client JSON-RPC Request（带 method 且带 id）
	if msg.Method != "" && len(msg.ID) > 0 && string(msg.ID) != "null" {
		if msg.Method == "session/request_permission" {
			ev := parseACPPermRequest(msg.ID, msg.Params, c.mode)
			if c.onPerm != nil {
				go c.onPerm(ev)
			} else {
				_ = c.ReplyPermission(msg.ID, "deny", false)
			}
			return
		}
		// 其他未知服务端请求返回 Method Not Found，避免对方死等
		_ = c.writeJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      msg.ID,
			"error":   map[string]any{"code": -32601, "message": "method not handled: " + msg.Method},
		})
		return
	}

	// 2. Server → Client Notification（带 method 无 id）
	if msg.Method != "" {
		if msg.Method == "session/update" {
			ev, ok := parseACPUpdate(msg.Params)
			if ok {
				if ev.Kind == "agent_message_chunk" && ev.TextChunk != "" {
					c.replyMu.Lock()
					if c.replyBuf.Len() < protocol.ReplyMax {
						c.replyBuf.WriteString(ev.TextChunk)
					}
					c.replyMu.Unlock()
				}
				if ev.Kind == "current_mode_update" && ev.ModeID != "" {
					c.mu.Lock()
					c.mode = ev.ModeID
					c.mu.Unlock()
				}
				if ev.Kind == "available_commands_update" {
					c.mu.Lock()
					c.commandsSeen = true
					c.hasCompactCmd = ev.HasCompactCmd
					c.availableCommands = append([]string(nil), ev.Commands...)
					c.commandsUpdatedAt = time.Now().UTC()
					c.mu.Unlock()
				}
				if ev.Kind == "config_option_update" {
					c.mu.Lock()
					if ev.ModeID != "" {
						c.mode = ev.ModeID
					}
					if ev.ModelID != "" {
						c.model = ev.ModelID
					}
					c.mu.Unlock()
				}
				if c.onUpd != nil {
					c.onUpd(ev)
				}
			}
		}
		return
	}

	// 3. Client Request 的 Response（无 method，有数字 id）
	if len(msg.ID) > 0 {
		var id int64
		if json.Unmarshal(msg.ID, &id) == nil {
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- rpcResponse{Result: msg.Result, Err: msg.Error}
			}
		}
	}
}

func parseACPPermRequest(rpcID json.RawMessage, params json.RawMessage, fallbackMode string) ACPPermEvent {
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Name       string          `json:"name"`
			Kind       string          `json:"kind"`
			Title      string          `json:"title"`
			Args       map[string]any  `json:"args"`
			RawInput   json.RawMessage `json:"rawInput"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
		Meta struct {
			Antigravity struct {
				AutoReview struct {
					Decision string `json:"decision"`
					Mode     string `json:"mode"`
					Trigger  struct {
						Type   string `json:"type"`
						Detail string `json:"detail"`
					} `json:"trigger"`
				} `json:"autoReview"`
			} `json:"antigravity"`
		} `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)

	ev := ACPPermEvent{
		RPCID:      append(json.RawMessage(nil), rpcID...),
		SessionID:  p.SessionID,
		ToolCallID: p.ToolCall.ToolCallID,
		ToolName:   p.ToolCall.Name,
		ToolKind:   p.ToolCall.Kind,
		Title:      p.ToolCall.Title,
		Mode:       p.Meta.Antigravity.AutoReview.Mode,
	}
	if ev.Mode == "" {
		ev.Mode = fallbackMode
	}
	if d := strings.TrimSpace(p.Meta.Antigravity.AutoReview.Trigger.Detail); d != "" {
		ev.Reason = d
	} else if t := strings.TrimSpace(p.Meta.Antigravity.AutoReview.Trigger.Type); t != "" {
		ev.Reason = t
	}
	for _, o := range p.Options {
		ev.Options = append(ev.Options, protocol.PermOption{
			OptionID: o.OptionID,
			Name:     o.Name,
			Kind:     o.Kind,
		})
	}
	if len(ev.Options) == 0 {
		ev.Options = []protocol.PermOption{
			{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
			{OptionID: "deny", Name: "Deny", Kind: "reject_once"},
		}
	}

	// 构造完整不截断的操作摘要（遵守原则第 13 条）
	if len(p.ToolCall.RawInput) > 0 && string(p.ToolCall.RawInput) != "null" {
		ev.RawInput = string(p.ToolCall.RawInput)
	} else if len(p.ToolCall.Args) > 0 {
		if b, err := json.Marshal(p.ToolCall.Args); err == nil {
			ev.RawInput = string(b)
		}
	}
	ev.Summary = extractPermSummary(p.ToolCall.Name, p.ToolCall.Title, p.ToolCall.Args, p.ToolCall.Locations)
	return ev
}

func extractPermSummary(name, title string, args map[string]any, locs []struct {
	Path string `json:"path"`
}) string {
	strArg := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := args[k]; ok {
				if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}
	if cmd := strArg("CommandLine", "command", "cmd"); cmd != "" {
		return cmd
	}
	if path := strArg("Path", "path", "TargetFile", "file_path"); path != "" {
		return path
	}
	if len(locs) > 0 && strings.TrimSpace(locs[0].Path) != "" {
		return strings.TrimSpace(locs[0].Path)
	}
	if strings.TrimSpace(title) != "" {
		return strings.TrimSpace(title)
	}
	return strings.TrimSpace(name)
}

func parseACPUpdate(params json.RawMessage) (ACPUpdateEvent, bool) {
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string `json:"sessionUpdate"`
			ToolCallID    string `json:"toolCallId"`
			Name          string `json:"name"`
			Kind          string `json:"kind"`
			Status        string `json:"status"`
			Title         string `json:"title"`
			CurrentModeID string `json:"currentModeId"`
			Used          int    `json:"used"`
			Size          int    `json:"size"`
			Content       struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			AvailableCommands []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"availableCommands"`
			ConfigOptions []struct {
				ID           string `json:"id"`
				CurrentValue string `json:"currentValue"`
			} `json:"configOptions"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil || p.Update.SessionUpdate == "" {
		return ACPUpdateEvent{}, false
	}
	ev := ACPUpdateEvent{
		SessionID:   p.SessionID,
		Kind:        p.Update.SessionUpdate,
		ToolCallID:  p.Update.ToolCallID,
		ToolName:    p.Update.Name,
		ToolKind:    p.Update.Kind,
		ToolStatus:  p.Update.Status,
		ToolTitle:   p.Update.Title,
		ModeID:      p.Update.CurrentModeID,
		ContextUsed: p.Update.Used,
		ContextMax:  p.Update.Size,
		TextChunk:   p.Update.Content.Text,
	}
	if ev.Kind == "available_commands_update" {
		ev.Commands = make([]string, 0, len(p.Update.AvailableCommands))
		for _, cmd := range p.Update.AvailableCommands {
			name := strings.TrimSpace(cmd.Name)
			if name == "" {
				continue
			}
			ev.Commands = append(ev.Commands, name)
			if strings.EqualFold(name, "compact") {
				ev.HasCompactCmd = true
			}
		}
	}
	if ev.Kind == "config_option_update" {
		for _, opt := range p.Update.ConfigOptions {
			switch strings.ToLower(strings.TrimSpace(opt.ID)) {
			case "model":
				if v := strings.TrimSpace(opt.CurrentValue); v != "" {
					ev.ModelID = v
				}
			case "mode":
				if v := strings.TrimSpace(opt.CurrentValue); v != "" {
					ev.ModeID = v
				}
			}
		}
	}
	return ev, true
}
