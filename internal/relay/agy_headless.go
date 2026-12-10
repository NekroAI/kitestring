package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-626：Antigravity 换班新建会话改走官方 headless（agy -p），不再默认调用 LS 内部接口。
//
//   - 换班：agy --print=<接班提示词> --output-format=stream-json --dangerously-skip-permissions [--model] [--project]
//     以独立后台进程运行（脱离 ks relay 与发起会话的进程组），从 stream-json 的 init 事件取新会话 ID。
//     新会话会常驻待命，进程不设运行时长上限（不套用唤醒的 10 分钟上限）。
//   - 唤醒：仍是 agy --conversation=<id> --print=…（见 agy.go Wake），唤醒前先确认目标会话没有被别的 agy 进程占着。
//   - 兜底：环境变量 KS_AGY_LS_SPAWN=1 时仍走 LS 内部接口 CreateConversation（默认关闭）；
//     agy 版本低于 agyHeadlessMinVersion、或 headless 启动失败时，自动退回 LS 路径并记日志。
//     TODO(R-626)：LS 路径与开关验证一个版本后删除。

const (
	// AgyLSSpawnEnv 为 1 / true 时换班仍走 LS 内部接口（R-626 兜底开关，默认关闭；验证一个版本后删除）。
	AgyLSSpawnEnv = "KS_AGY_LS_SPAWN"
	// agyHeadlessMinVersion：headless 换班要求的最低 agy 版本。
	// 依据 agy changelog：1.5.0 起 -p 不再有隐藏的 30 分钟上限，1.5.2 起 -p 带跳过权限时不再等交互，
	// 1.5.15 修了后台任务未完就结束轮次；本机实测 1.5.25。更低版本退回原路径。
	agyHeadlessMinVersion = protocol.AgyMinVersion
	// AgyUsageMinVersion：agy usage 子命令从 1.5.22 起才有。
	AgyUsageMinVersion = "1.5.22"

	defaultAgySpawnInitWait = 15 * time.Second
	agySpawnLogKeep         = 20
)

var agyVersionRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

// errAgyExitedEarly：agy 没给出新会话 ID 就报错或退出（可重试一次）。
var errAgyExitedEarly = errors.New("agy 未建成新会话就退出")

// ParseAgyVersion 从 agy --version 输出里取出 x.y.z。
func ParseAgyVersion(out string) string {
	return agyVersionRe.FindString(out)
}

// AgyVersionAtLeast 比较 x.y.z 版本号；解析失败按不满足处理。
func AgyVersionAtLeast(ver, min string) bool {
	a, okA := splitVer(ver)
	b, okB := splitVer(min)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

func splitVer(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func (d *AgyDriver) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

func (d *AgyDriver) runAgy(ctx context.Context, bin string, args ...string) ([]byte, error) {
	if d.RunAgy != nil {
		return d.RunAgy(ctx, bin, args...)
	}
	return RunAgyCommand(ctx, bin, args...)
}

// RunAgyCommand 运行一次短命令（--version、conversations list、usage），只取标准输出。
func RunAgyCommand(ctx context.Context, bin string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	cmd.Env = withToolDirInPath(agyChildEnv(os.Environ()), bin)
	stderr := &limitedBuffer{max: 2048}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := oneLineClip(stderr.String(), 200); msg != "" {
			return out, fmt.Errorf("%v：%s", err, msg)
		}
		return out, err
	}
	return out, nil
}

// AgyVersion 返回本机 agy 版本号（x.y.z）。
func (d *AgyDriver) AgyVersion(ctx context.Context, bin string) (string, error) {
	out, err := d.runAgy(ctx, bin, "--version")
	if err != nil {
		return "", err
	}
	v := ParseAgyVersion(string(out))
	if v == "" {
		return "", fmt.Errorf("无法识别 agy 版本：%s", oneLineClip(string(out), 80))
	}
	return v, nil
}

// SanitizeChildEnv 去掉发起会话注入的各工具会话环境变量，避免拉起的新会话（agy / codex / claude）
// 继承外层宿主会话的 ID / PID / 凭据而认错会话（R-643）。配置目录变量（如 CLAUDE_CONFIG_DIR、CODEX_HOME、KS_HOME）保留。
func SanitizeChildEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if isAgentSessionEnv(kv) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func isAgentSessionEnv(kv string) bool {
	if strings.HasPrefix(kv, "ANTIGRAVITY_") {
		return true
	}
	k, _, ok := strings.Cut(kv, "=")
	if !ok {
		return false
	}
	switch k {
	case "CLAUDE_CODE_SESSION_ID",
		"CLAUDE_PID",
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CLAUDE_CODE_SSE_PORT",
		"CODEX_THREAD_ID",
		"CODEX_SESSION_ID",
		"DSH_KITESTRING_SESSION",
		"DSH_KITESTRING_AGENT",
		"DSH_SESSION_ID":
		return true
	}
	return false
}

// agyChildEnv 去掉发起会话注入的各工具会话变量，避免新会话误继承旧会话或外层宿主的会话 ID、LS 地址与凭据。
func agyChildEnv(env []string) []string {
	return SanitizeChildEnv(env)
}

func lsSpawnForced(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// buildHeadlessSpawnArgs 组装换班新建会话的 agy 参数。
func buildHeadlessSpawnArgs(prompt, model, projectID string) []string {
	args := []string{
		"--print=" + prompt,
		"--output-format=stream-json",
		"--dangerously-skip-permissions",
	}
	if m := sanitizeExactModel(model); m != "" {
		args = append(args, "--model="+m)
	}
	if p := strings.TrimSpace(projectID); p != "" {
		args = append(args, "--project="+p)
	}
	return args
}

// spawnHeadless 用 agy -p 新建接班会话（R-626）。返回 error 时调用方退回原路径。
func (d *AgyDriver) spawnHeadless(ctx context.Context, bin string, req SpawnRequest) (SpawnResult, error) {
	prompt := buildSpawnPrompt(req)
	if prompt == "" {
		return SpawnResult{}, fmt.Errorf("缺少接班提示词")
	}
	_, _, projectID, _ := d.resolveConfig()
	args := buildHeadlessSpawnArgs(prompt, req.Model, projectID)
	cwd := strings.TrimSpace(req.Cwd)
	start := d.StartHeadless
	if start == nil {
		start = d.startDetachedAgy
	}
	cid, err := start(ctx, bin, args, cwd, req.HandoffCode)
	if err != nil && errors.Is(err, errAgyExitedEarly) && ctx.Err() == nil {
		// 实测 agy 偶发「backend returned an empty conversation id」后立即退出，重试一次再退回原路径。
		d.logf("换班：agy headless 第一次未建成会话（%v），重试一次", err)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
		cid, err = start(ctx, bin, args, cwd, req.HandoffCode)
	}
	if err != nil {
		return SpawnResult{}, err
	}
	cid = strings.TrimSpace(cid)
	if cid == "" {
		return SpawnResult{}, fmt.Errorf("agy 未返回新会话 ID")
	}
	return SpawnResult{
		Supported:      true,
		ConversationID: cid,
		Title:          strings.TrimSpace(req.Title),
		Tool:           protocol.ToolAgy,
		Headless:       true,
	}, nil
}

// spawnLogPath 返回本次换班新会话输出的记录文件（同目录只保留最近 agySpawnLogKeep 个）。
func (d *AgyDriver) spawnLogPath(handoff string) string {
	dir := strings.TrimSpace(d.LogDir)
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "kitestring-agy-relay")
	} else {
		dir = filepath.Join(dir, "agy-relay")
	}
	_ = os.MkdirAll(dir, 0o700)
	pruneOldLogs(dir, agySpawnLogKeep)
	name := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return -1
	}, handoff)
	if name == "" {
		name = "relay"
	}
	return filepath.Join(dir, fmt.Sprintf("%s-%s.jsonl", time.Now().Format("20060102-150405"), name))
}

func pruneOldLogs(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) < keep {
		return
	}
	// 文件名以时间开头，按名字排序即按时间排序（ReadDir 已排序）。
	for i := 0; i <= len(entries)-keep; i++ {
		if !entries[i].IsDir() {
			_ = os.Remove(filepath.Join(dir, entries[i].Name()))
		}
	}
}

// startDetachedAgy 以脱离当前进程组的后台进程运行 agy -p，标准输出写入记录文件，
// 读到 stream-json init 事件里的 conversation_id 即返回；进程不受 ks relay 退出影响，也不设运行时长上限。
func (d *AgyDriver) startDetachedAgy(ctx context.Context, bin string, args []string, cwd, handoff string) (string, error) {
	logPath := d.spawnLogPath(handoff)
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fmt.Errorf("创建换班记录文件失败：%w", err)
	}
	cmd := exec.Command(bin, args...)
	if cwd != "" {
		if st, serr := os.Stat(cwd); serr == nil && st.IsDir() {
			cmd.Dir = cwd
		}
	}
	cmd.Env = append(withToolDirInPath(agyChildEnv(os.Environ()), bin), "KS_MANAGED_BY_DAEMON=1")
	cmd.Stdin = nil
	cmd.Stdout = f
	cmd.Stderr = f
	detachProc(cmd)
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("启动 agy 失败：%w", err)
	}
	_ = f.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	d.logf("agy 换班新会话进程已启动 pid=%d 记录=%s", cmd.Process.Pid, logPath)

	wait := d.SpawnInitWait
	if wait <= 0 {
		wait = defaultAgySpawnInitWait
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		cid, errMsg := scanAgyInit(logPath)
		if cid != "" {
			// 进程交给系统托管，ks relay 退出后继续运行。
			_ = cmd.Process.Release()
			return cid, nil
		}
		select {
		case werr := <-exited:
			cid, errMsg = scanAgyInit(logPath)
			if cid != "" {
				return cid, nil
			}
			if errMsg == "" {
				errMsg = oneLineClip(readHead(logPath, 400), 200)
			}
			return "", fmt.Errorf("%w（%v）：%s", errAgyExitedEarly, werr, errMsg)
		case <-deadline.C:
			_ = cmd.Process.Kill()
			return "", fmt.Errorf("%s 内未收到 agy 新会话 ID", wait)
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return "", ctx.Err()
		case <-tick.C:
			if errMsg != "" {
				_ = cmd.Process.Kill()
				return "", fmt.Errorf("%w：agy 返回错误：%s", errAgyExitedEarly, errMsg)
			}
		}
	}
}

func readHead(path string, n int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, n)
	k, _ := io.ReadFull(f, b)
	return string(b[:k])
}

// scanAgyInit 在 stream-json 记录里找 init 事件的 conversation_id；遇到错误结果事件时返回错误说明。
func scanAgyInit(path string) (cid, errMsg string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	for i := 0; i < 50; i++ {
		line, rerr := br.ReadString('\n')
		if strings.HasSuffix(line, "\n") {
			if id := parseAgyInitLine(line); id != "" {
				return id, ""
			}
			if _, emsg := parseAgyStreamJSONLine(line); emsg != "" {
				return "", emsg
			}
		}
		if rerr != nil {
			return "", ""
		}
	}
	return "", ""
}

func parseAgyInitLine(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || line[0] != '{' {
		return ""
	}
	var ev struct {
		Event          string `json:"event"`
		ConversationID string `json:"conversation_id"`
	}
	if json.Unmarshal([]byte(line), &ev) != nil || ev.Event != "init" {
		return ""
	}
	return strings.TrimSpace(ev.ConversationID)
}

// ---- 唤醒前检查目标会话是否被进程占着（R-626） ----

var agyConvIDRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]{7,63}$`)

// ErrAgyBusyUnknown 表示查不到目标会话是否被占用。
var ErrAgyBusyUnknown = errors.New("查不到会话是否被 agy 进程占用")

// conversationBusy 判断目标会话是否正被某个 agy 进程（终端或 headless）打开。
// 首选 agy conversations list（1.5.19 起）的 STATUS 列：idle 为空闲，其余（active 等）视为占用；
// 列表命令不可用时，退回检测 agy 的会话占用锁文件（仅类 Unix）。两者都查不到时返回 ErrAgyBusyUnknown。
func (d *AgyDriver) conversationBusy(ctx context.Context, bin, cid string) (bool, error) {
	if d.BusyCheck != nil {
		return d.BusyCheck(ctx, bin, cid)
	}
	if !agyConvIDRe.MatchString(cid) {
		return false, fmt.Errorf("%w：会话 ID 格式不对", ErrAgyBusyUnknown)
	}
	out, err := d.runAgy(ctx, bin, "conversations", "list", "--limit", "0")
	if err == nil {
		if status, found := parseAgyConversationStatus(string(out), cid); found {
			return !strings.EqualFold(status, "idle"), nil
		}
		err = fmt.Errorf("会话列表里没有 %s", cid)
	}
	busy, lerr := presenceLockBusy(cid)
	if lerr == nil {
		return busy, nil
	}
	return false, fmt.Errorf("%w：%v；%v", ErrAgyBusyUnknown, err, lerr)
}

// parseAgyConversationStatus 解析 agy conversations list 的表格，取目标会话的 STATUS 列。
// 行格式：ID  SIZE(数值 单位)  MODIFIED(日期 时间)  STATUS  TITLE…
func parseAgyConversationStatus(out, cid string) (string, bool) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[0] != cid {
			continue
		}
		return fields[5], true
	}
	return "", false
}

func agyPresenceLockPath(cid string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("找不到用户目录")
	}
	return filepath.Join(home, ".gemini", "antigravity-cli", "presence", cid+".lock"), nil
}
