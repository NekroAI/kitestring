package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// AgyDriver 是 Antigravity 的自动拉起驱动（R-426 / R-428）：
// 读取 agy 终端 shell 已注入的环境变量 ANTIGRAVITY_LS_ADDRESS、ANTIGRAVITY_CSRF_TOKEN、ANTIGRAVITY_PROJECT_ID（缺失时通过
// GetConversation 从原会话 metadata 补齐 projectId / environmentId），调用本地 Connect HTTP+JSON 接口
// POST http://$ANTIGRAVITY_LS_ADDRESS/product.v1.ConversationService/CreateConversation
// 创建继承项目环境与精确模型 ID、带规范标题与接班首条 prompt 的新对话；
// 若 CreateConversation 响应未体现规范标题，再以 UpdateConversation 兜底重命名（失败降级不阻断主流程）。无 LS 环境时优雅降级。
type AgyDriver struct {
	LSAddress      string
	CSRFToken      string
	ProjectID      string
	EnvironmentID  string
	ConversationID string
	HTTPClient     *http.Client
	Getenv         func(string) string
	// 空闲会话唤醒配置（R-470）：默认用本机 agy CLI 执行 agy --conversation=<cid> --print=<prompt> --dangerously-skip-permissions --output-format=stream-json。
	AgyBin          string
	WakeConfirmWait time.Duration
	StartWake       func(ctx context.Context, bin string, args []string, cwd string) error

	// R-626 headless 换班与唤醒前检查（测试可替换）。
	// Logf 记录降级与检查结果；LogDir 为换班新会话输出记录的目录（默认系统临时目录）。
	Logf          func(format string, args ...any)
	LogDir        string
	SpawnInitWait time.Duration
	RunAgy        func(ctx context.Context, bin string, args ...string) ([]byte, error)
	StartHeadless func(ctx context.Context, bin string, args []string, cwd, handoff string) (string, error)
	BusyCheck     func(ctx context.Context, bin, cid string) (bool, error)
}

type agyConversation struct {
	ID       string `json:"id"`
	Metadata struct {
		ProjectID     string `json:"projectId"`
		EnvironmentID string `json:"environmentId"`
	} `json:"metadata"`
	Annotations struct {
		Title               string `json:"title"`
		ConversationGroupID string `json:"conversationGroupId"`
	} `json:"annotations"`
}

func (d *AgyDriver) Tool() string            { return protocol.ToolAgy }
func (d *AgyDriver) SupportsAutoSpawn() bool { return true }
func (d *AgyDriver) SupportsWakeIdle() bool  { return true }

func (d *AgyDriver) env(key string) string {
	if d.Getenv != nil {
		return strings.TrimSpace(d.Getenv(key))
	}
	return strings.TrimSpace(os.Getenv(key))
}

func (d *AgyDriver) resolveConfig() (addr, csrf, projectID, envID string) {
	addr = strings.TrimSpace(d.LSAddress)
	if addr == "" {
		addr = d.env("ANTIGRAVITY_LS_ADDRESS")
	}
	csrf = strings.TrimSpace(d.CSRFToken)
	if csrf == "" {
		csrf = d.env("ANTIGRAVITY_CSRF_TOKEN")
	}
	projectID = strings.TrimSpace(d.ProjectID)
	if projectID == "" {
		projectID = d.env("ANTIGRAVITY_PROJECT_ID")
	}
	envID = strings.TrimSpace(d.EnvironmentID)
	if envID == "" {
		envID = d.env("ANTIGRAVITY_ENVIRONMENT_ID")
	}
	return addr, csrf, projectID, envID
}

func (d *AgyDriver) resolveCallerConvID(fromSession string) string {
	if cid := strings.TrimSpace(d.ConversationID); cid != "" {
		return cid
	}
	if cid := d.env("ANTIGRAVITY_CONVERSATION_ID"); cid != "" {
		return cid
	}
	fromSession = strings.TrimSpace(fromSession)
	if i := strings.IndexByte(fromSession, ':'); i >= 0 && i+1 < len(fromSession) {
		return strings.TrimSpace(fromSession[i+1:])
	}
	return ""
}

func (d *AgyDriver) client() *http.Client {
	if d.HTTPClient != nil {
		return d.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func buildLSURL(addr, method string) string {
	addr = strings.TrimRight(strings.TrimSpace(addr), "/")
	if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
		addr = "http://" + addr
	}
	return addr + "/product.v1.ConversationService/" + method
}

func sanitizeExactModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" || model == "<synthetic>" || strings.EqualFold(model, "auto") {
		return ""
	}
	return model
}

func (d *AgyDriver) callLS(ctx context.Context, addr, csrf, method string, payload any) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, buildLSURL(addr, method), bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Connect-Protocol-Version", "1")
	httpReq.Header.Set("x-antigravity-csrf-token", csrf)

	resp, err := d.client().Do(httpReq)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, body, nil
}

func parseAgyConversation(body []byte) (agyConversation, error) {
	var wrapped struct {
		Conversation agyConversation `json:"conversation"`
		agyConversation
	}
	if err := json.Unmarshal(body, &wrapped); err != nil {
		return agyConversation{}, err
	}
	if strings.TrimSpace(wrapped.Conversation.ID) != "" {
		return wrapped.Conversation, nil
	}
	return wrapped.agyConversation, nil
}

func (d *AgyDriver) getConversation(ctx context.Context, addr, csrf, convID string) (agyConversation, bool) {
	status, body, err := d.callLS(ctx, addr, csrf, "GetConversation", map[string]any{
		"conversationId": convID,
	})
	if err != nil || status < 200 || status >= 300 {
		return agyConversation{}, false
	}
	conv, err := parseAgyConversation(body)
	if err != nil {
		return agyConversation{}, false
	}
	return conv, true
}

func (d *AgyDriver) updateAnnotations(ctx context.Context, addr, csrf, convID string, annotations map[string]any) (agyConversation, error) {
	status, body, err := d.callLS(ctx, addr, csrf, "UpdateConversation", map[string]any{
		"conversationId": strings.TrimSpace(convID),
		"annotations":    annotations,
	})
	if err != nil {
		return agyConversation{}, err
	}
	if status < 200 || status >= 300 {
		return agyConversation{}, fmt.Errorf("UpdateConversation HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	conv, _ := parseAgyConversation(body)
	return conv, nil
}

func oneLineClip(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

const legacyStandbyClause = "；若当前无待立即执行的动作，按你的身份规则挂起 ks wait 待命"

// buildSpawnPrompt 组装投递给 Antigravity CreateConversation 的首条拉起提示词（R-469）：
// 当 req.Doing 非空且原提示词尚未覆盖 doing 里的需求编号与进度内容时，显式点名需求编号、引用 doing 并封住待命出口；
// 当 req.Doing 为空时保持原提示词不变（允许按原提示词待命）。
func buildSpawnPrompt(req SpawnRequest) string {
	prompt := strings.TrimSpace(req.Prompt)
	doing := strings.TrimSpace(req.Doing)
	if doing == "" {
		return prompt
	}
	doingBrief := oneLineClip(doing, 200)
	reqs := protocol.ReqCodesIn(doing)
	if prompt != "" && promptCoversDoing(prompt, doingBrief, reqs) {
		return prompt
	}
	// 兼容旧版 Hub 下发的提示词：doing 非空时剔除条件待命出口，避免与继续推进指引冲突。
	prompt = strings.ReplaceAll(prompt, legacyStandbyClause, "")
	var note string
	if len(reqs) > 0 {
		reqList := strings.Join(reqs, "、")
		note = fmt.Sprintf("【接棒后立即继续】交接单中有进行中需求 %s（doing：%s）。执行 ks takeover 后请立即在本轮继续推进 %s，先动手执行下一步动作，不要停在待命状态。", reqList, doingBrief, reqList)
	} else {
		note = fmt.Sprintf("【接棒后立即继续】交接单中有进行中事项（doing：%s）。执行 ks takeover 后请立即在本轮先继续推进上述事项，不要停在待命状态。", doingBrief)
	}
	if prompt == "" {
		return note
	}
	return prompt + "\n\n" + note
}

func promptCoversDoing(prompt, doingBrief string, reqs []string) bool {
	if strings.Contains(prompt, "若当前无待立即执行的动作") {
		return false
	}
	if !strings.Contains(prompt, doingBrief) {
		return false
	}
	for _, r := range reqs {
		if !strings.Contains(prompt, r) {
			return false
		}
	}
	return true
}

// Spawn 自动拉起接班新会话（R-626）：默认用官方 headless（agy -p）新建会话；
// 兜底开关 KS_AGY_LS_SPAWN=1、agy 版本过低或 headless 启动失败时退回原路径（LS 内部接口 CreateConversation）并记日志。
func (d *AgyDriver) Spawn(ctx context.Context, req SpawnRequest) (SpawnResult, error) {
	if lsSpawnForced(d.env(AgyLSSpawnEnv)) {
		d.logf("换班：%s 已开启，走 LS 内部接口（兜底路径）", AgyLSSpawnEnv)
		return d.spawnViaLS(ctx, req)
	}
	bin, err := d.resolveAgyBin()
	if err != nil {
		d.logf("换班：%v，退回 LS 内部接口", err)
		return d.spawnViaLS(ctx, req)
	}
	ver, verr := d.AgyVersion(ctx, bin)
	if verr != nil {
		d.logf("换班：读取 agy 版本失败（%v），退回 LS 内部接口", verr)
		return d.spawnViaLS(ctx, req)
	}
	if !AgyVersionAtLeast(ver, agyHeadlessMinVersion) {
		d.logf("换班：agy %s 低于 headless 换班所需的 %s，退回 LS 内部接口", ver, agyHeadlessMinVersion)
		return d.spawnViaLS(ctx, req)
	}
	res, herr := d.spawnHeadless(ctx, bin, req)
	if herr == nil {
		d.logf("换班：agy %s headless 新建会话 %s", ver, res.ConversationID)
		return res, nil
	}
	d.logf("换班：agy headless 新建会话失败（%v），退回 LS 内部接口", herr)
	return d.spawnViaLS(ctx, req)
}

// spawnViaLS 调用 Antigravity ConversationService/CreateConversation 自动拉起接班新会话。
// R-626 起只作兜底：KS_AGY_LS_SPAWN=1、agy 版本过低或 headless 失败时才走。TODO(R-626)：验证一个版本后删除。
func (d *AgyDriver) spawnViaLS(ctx context.Context, req SpawnRequest) (SpawnResult, error) {
	addr, csrf, projectID, envID := d.resolveConfig()
	if addr == "" || csrf == "" {
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("当前环境未检测到 Antigravity LS（缺少 ANTIGRAVITY_LS_ADDRESS 或 ANTIGRAVITY_CSRF_TOKEN），已降级为手动接力：请在新会话中运行 ks takeover --handoff %s", req.HandoffCode),
		}, nil
	}

	// 若未注入 ANTIGRAVITY_PROJECT_ID，尝试通过 GetConversation 从原会话 metadata 补齐 projectId / environmentId（失败降级不阻断）。
	callerGroupID := ""
	if projectID == "" {
		if callerID := d.resolveCallerConvID(req.FromSession); callerID != "" {
			if caller, ok := d.getConversation(ctx, addr, csrf, callerID); ok {
				if pid := strings.TrimSpace(caller.Metadata.ProjectID); pid != "" {
					projectID = pid
				}
				if envID == "" {
					envID = strings.TrimSpace(caller.Metadata.EnvironmentID)
				}
				callerGroupID = strings.TrimSpace(caller.Annotations.ConversationGroupID)
			}
		}
	}

	tags := []string{"kitestring-relay"}
	if code := strings.TrimSpace(req.HandoffCode); code != "" {
		tags = append(tags, code)
	}
	payload := map[string]any{
		"tags": tags,
	}
	if projectID != "" {
		payload["projectId"] = projectID
		if envID != "" {
			payload["environmentId"] = envID
		}
	}
	desiredTitle := strings.TrimSpace(req.Title)
	if desiredTitle != "" {
		payload["title"] = desiredTitle
	}
	if model := sanitizeExactModel(req.Model); model != "" {
		payload["model"] = model
	}
	if prompt := buildSpawnPrompt(req); prompt != "" {
		payload["prompt"] = []map[string]string{{"text": prompt}}
	}

	status, body, err := d.callLS(ctx, addr, csrf, "CreateConversation", payload)
	if err != nil {
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("调用本地 Antigravity ConversationService 失败（%v），已降级为手动接力：请在新会话中运行 ks takeover --handoff %s", err, req.HandoffCode),
		}, err
	}
	if status < 200 || status >= 300 {
		msg := strings.TrimSpace(string(body))
		return SpawnResult{
			Supported:      false,
			Tool:           protocol.ToolAgy,
			DegradedReason: fmt.Sprintf("Antigravity CreateConversation 返回 HTTP %d（%s），已降级为手动接力：ks takeover --handoff %s", status, msg, req.HandoffCode),
		}, fmt.Errorf("CreateConversation HTTP %d: %s", status, msg)
	}

	conv, err := parseAgyConversation(body)
	if err != nil {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, fmt.Errorf("解析 CreateConversation 响应失败：%w", err)
	}
	cid := strings.TrimSpace(conv.ID)
	if cid == "" {
		return SpawnResult{Supported: true, Tool: protocol.ToolAgy}, fmt.Errorf("CreateConversation 响应缺少 conversation.id")
	}

	// 若 CreateConversation 响应未落入规范标题（或需继承原会话分组），补调一次 UpdateConversation（失败降级不阻断主流程）。
	title := strings.TrimSpace(conv.Annotations.Title)
	patch := map[string]any{}
	if desiredTitle != "" && title != desiredTitle {
		patch["title"] = desiredTitle
	}
	if callerGroupID != "" && strings.TrimSpace(conv.Annotations.ConversationGroupID) != callerGroupID {
		patch["conversationGroupId"] = callerGroupID
	}
	if len(patch) > 0 {
		if updated, uerr := d.updateAnnotations(ctx, addr, csrf, cid, patch); uerr == nil {
			if ut := strings.TrimSpace(updated.Annotations.Title); ut != "" {
				title = ut
			}
		}
	}
	if title == "" {
		title = desiredTitle
	}
	return SpawnResult{
		Supported:      true,
		ConversationID: cid,
		Title:          title,
		Tool:           protocol.ToolAgy,
	}, nil
}

// SetTitle 通过 UpdateConversation 设置会话标题（失败返回 error，由调用方决定是否降级）。
func (d *AgyDriver) SetTitle(ctx context.Context, conversationID, title string) error {
	addr, csrf, _, _ := d.resolveConfig()
	if addr == "" || csrf == "" || strings.TrimSpace(conversationID) == "" || strings.TrimSpace(title) == "" {
		return nil
	}
	_, err := d.updateAnnotations(ctx, addr, csrf, conversationID, map[string]any{"title": strings.TrimSpace(title)})
	return err
}

// ArchiveConversation 可选地通过 UpdateConversation 将旧会话标记为已归档。
func (d *AgyDriver) ArchiveConversation(ctx context.Context, conversationID string) error {
	addr, csrf, _, _ := d.resolveConfig()
	if addr == "" || csrf == "" || strings.TrimSpace(conversationID) == "" {
		return nil
	}
	_, err := d.updateAnnotations(ctx, addr, csrf, conversationID, map[string]any{"archived": true})
	return err
}

const (
	defaultAgyWakeConfirmWait = 8 * time.Second
	defaultAgyWakeMaxRun      = 10 * time.Minute
)

func (d *AgyDriver) resolveAgyBin() (string, error) {
	if custom := strings.TrimSpace(d.AgyBin); custom != "" {
		return custom, nil
	}
	if p, err := exec.LookPath("agy"); err == nil && p != "" {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	var cands []string
	if runtime.GOOS == "windows" {
		if home != "" {
			cands = append(cands,
				filepath.Join(home, ".local", "bin", "agy.exe"),
				filepath.Join(home, "AppData", "Local", "Programs", "agy", "agy.exe"),
			)
		}
	} else {
		if home != "" {
			cands = append(cands, filepath.Join(home, ".local", "bin", "agy"))
		}
		cands = append(cands, "/opt/homebrew/bin/agy", "/usr/local/bin/agy")
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("未找到 agy 命令（已检查 PATH 与常见安装目录）")
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() < b.max {
		rem := b.max - b.buf.Len()
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// parseAgyStreamJSONLine 解析 agy --output-format=stream-json 输出的单行事件：
// 返回 ok=true 表示收到非错误的真实轮次事件；errMsg 非空表示收到明确的错误结果事件。
func parseAgyStreamJSONLine(line string) (ok bool, errMsg string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return false, ""
	}
	var env struct {
		Event  string `json:"event"`
		Type   string `json:"type"`
		Error  string `json:"error"`
		Status string `json:"status"`
		Result *struct {
			Status         string `json:"status"`
			Error          string `json:"error"`
			FinishedReason string `json:"finished_reason"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return false, ""
	}
	if msg := strings.TrimSpace(env.Error); msg != "" {
		return false, msg
	}
	if env.Result != nil {
		if msg := strings.TrimSpace(env.Result.Error); msg != "" {
			return false, msg
		}
		if strings.EqualFold(strings.TrimSpace(env.Result.Status), "ERROR") ||
			strings.EqualFold(strings.TrimSpace(env.Result.FinishedReason), "error") {
			return false, "agy 返回错误状态"
		}
	}
	if strings.EqualFold(strings.TrimSpace(env.Status), "ERROR") {
		return false, "agy 返回错误状态"
	}
	if strings.TrimSpace(env.Event) != "" || strings.TrimSpace(env.Type) != "" {
		return true, ""
	}
	return false, ""
}

func formatAgyWakeFailure(werr error, streamErr, stderrText string) string {
	msg := oneLineClip(streamErr, 200)
	if msg == "" {
		msg = oneLineClip(stderrText, 200)
	}
	if werr != nil {
		detail := fmt.Sprintf("agy 唤醒进程退出失败（%v）", werr)
		if msg != "" {
			detail += "：" + msg
		}
		return detail
	}
	if msg != "" {
		return "agy 唤醒失败：" + msg
	}
	return "agy 唤醒失败"
}

// Wake 通过 agy --conversation=<cid> --print=<prompt> --dangerously-skip-permissions --output-format=stream-json
// 唤醒空闲的 Antigravity 会话执行换班指令（R-470）。
// 必须收到真实启动信号（daemon hook 新轮次事件、stream-json 非错误事件或进程 0 退出码）才返回 Started=true；
// 超时未收到真实信号或进程出错退出一律取消子进程并返回 Started=false，不再盲等短时间就判成功。
func (d *AgyDriver) Wake(ctx context.Context, req WakeRequest) (WakeResult, error) {
	cid := strings.TrimSpace(req.ConversationID)
	if cid == "" {
		if sk := strings.TrimSpace(req.SessionKey); sk != "" {
			if i := strings.IndexByte(sk, ':'); i >= 0 && i+1 < len(sk) {
				cid = strings.TrimSpace(sk[i+1:])
			}
		}
	}
	if cid == "" {
		err := fmt.Errorf("缺少目标 Antigravity 会话 ID")
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: err.Error()}, err
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		err := fmt.Errorf("缺少唤醒提示词")
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: err.Error()}, err
	}
	bin, err := d.resolveAgyBin()
	if err != nil {
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: err.Error()}, err
	}
	// R-626：目标会话若正被别的 agy 进程（终端 agy -r 或 headless）打开，两边各写各的、后写覆盖，会静默丢轮次。
	// 唤醒前先查；被占用或查不到都不唤醒，并记日志。
	if busy, berr := d.conversationBusy(ctx, bin, cid); berr != nil || busy {
		var detail string
		if berr != nil {
			detail = "查不到对方会话是否已在终端打开，为避免记录互相覆盖，未自动唤醒"
			d.logf("唤醒：%s 未唤醒，%v", cid, berr)
		} else {
			detail = "对方会话已在终端打开，为避免记录互相覆盖，未自动唤醒"
			d.logf("唤醒：%s 正被 agy 进程占用，未唤醒", cid)
		}
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: detail}, fmt.Errorf("%s", detail)
	}
	args := []string{
		"--conversation=" + cid,
		"--print=" + prompt,
		"--dangerously-skip-permissions",
		"--output-format=stream-json",
	}
	cwd := strings.TrimSpace(req.Cwd)

	if d.StartWake != nil {
		if err := d.StartWake(ctx, bin, args, cwd); err != nil {
			return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: err.Error()}, err
		}
		return WakeResult{Supported: true, Started: true, Tool: protocol.ToolAgy}, nil
	}

	runCtx, cancel := context.WithTimeout(context.Background(), defaultAgyWakeMaxRun)
	cmd := exec.CommandContext(runCtx, bin, args...)
	if cwd != "" {
		if st, serr := os.Stat(cwd); serr == nil && st.IsDir() {
			cmd.Dir = cwd
		}
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		detail := fmt.Sprintf("创建 agy 唤醒输出管道失败：%v", err)
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: detail}, fmt.Errorf("%s", detail)
	}
	stderr := &limitedBuffer{max: 4096}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		cancel()
		detail := fmt.Sprintf("启动 agy 唤醒进程失败：%v", err)
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: detail}, fmt.Errorf("%s", detail)
	}

	streamOK := make(chan struct{}, 1)
	streamErrCh := make(chan string, 1)
	var streamErrMu sync.Mutex
	var streamErrStr string
	setStreamErr := func(msg string) {
		streamErrMu.Lock()
		if streamErrStr == "" {
			streamErrStr = msg
		}
		streamErrMu.Unlock()
		select {
		case streamErrCh <- msg:
		default:
		}
	}
	getStreamErr := func() string {
		streamErrMu.Lock()
		defer streamErrMu.Unlock()
		return streamErrStr
	}

	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		br := bufio.NewReaderSize(stdoutPipe, 64*1024)
		for {
			line, rerr := br.ReadString('\n')
			if line != "" {
				if ok, emsg := parseAgyStreamJSONLine(line); emsg != "" {
					setStreamErr(emsg)
				} else if ok {
					select {
					case streamOK <- struct{}{}:
					default:
					}
				}
			}
			if rerr != nil {
				if !errors.Is(rerr, io.EOF) {
					_, _ = io.Copy(io.Discard, br)
				}
				return
			}
		}
	}()

	done := make(chan error, 1)
	go func() {
		<-stdoutDone
		werr := cmd.Wait()
		cancel()
		done <- werr
		close(done)
	}()

	confirmWait := d.WakeConfirmWait
	if confirmWait <= 0 {
		confirmWait = defaultAgyWakeConfirmWait
	}
	timer := time.NewTimer(confirmWait)
	defer timer.Stop()

	select {
	case werr := <-done:
		errMsg := getStreamErr()
		if werr != nil || errMsg != "" {
			detail := formatAgyWakeFailure(werr, errMsg, stderr.String())
			return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: detail}, fmt.Errorf("%s", detail)
		}
		return WakeResult{Supported: true, Started: true, Tool: protocol.ToolAgy}, nil
	case errMsg := <-streamErrCh:
		cancel()
		detail := formatAgyWakeFailure(nil, errMsg, stderr.String())
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: detail}, fmt.Errorf("%s", detail)
	case <-req.Confirmed:
		return WakeResult{Supported: true, Started: true, Tool: protocol.ToolAgy, Done: done}, nil
	case <-streamOK:
		return WakeResult{Supported: true, Started: true, Tool: protocol.ToolAgy, Done: done}, nil
	case <-timer.C:
		cancel()
		msg := oneLineClip(stderr.String(), 200)
		detail := fmt.Sprintf("等待 agy 唤醒确认超时（%s 内未收到新轮次信号）", confirmWait)
		if msg != "" {
			detail += "：" + msg
		}
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: detail}, fmt.Errorf("%s", detail)
	case <-ctx.Done():
		cancel()
		return WakeResult{Supported: true, Started: false, Tool: protocol.ToolAgy, Detail: ctx.Err().Error()}, ctx.Err()
	}
}
