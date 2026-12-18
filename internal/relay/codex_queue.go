package relay

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const codexQueueCmdTimeout = 15 * time.Second

var (
	strictUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// 官方 `codex queue --thread <UUID> --message <TEXT>` 输出示例：
	// Queued message 01a28738-1b81-7b62-bbb6-839e6b04b150 for thread 01a28738-1636-7892-ac81-e8e40814c937.
	codexQueueOutRe = regexp.MustCompile(`(?i)Queued\s+message\s+([0-9a-fA-F-]{8,64})\s+for\s+thread\s+([0-9a-fA-F-]{8,64})`)
)

// IsStrictUUID 严格校验标准 UUID 字符串。codex queue --thread 同时接受 UUID 和会话名，
// 纸鸢只传严格 UUID，杜绝同名会话串话（R-902）。
func IsStrictUUID(s string) bool {
	return strictUUIDRe.MatchString(strings.TrimSpace(s))
}

// BuildCodexQueueArgv 组装官方 `codex queue --thread <UUID> --message <TEXT>` 参数数组（R-902）。
// 明确不传 --resume，不经 shell，不接受脚本包装，只接受严格 UUID。
func BuildCodexQueueArgv(bin, threadUUID, message string) ([]string, error) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return nil, errors.New("缺少 codex 可执行文件")
	}
	if interactiveWrapper(bin) {
		return nil, fmt.Errorf("本机 codex 是脚本包装（%s），不能安全执行队列唤醒", filepath.Base(bin))
	}
	threadUUID = strings.TrimSpace(threadUUID)
	if !IsStrictUUID(threadUUID) {
		return nil, errors.New("会话标识不是有效 UUID，拒绝按名称排队")
	}
	if strings.TrimSpace(message) == "" {
		return nil, errors.New("缺少队列唤醒关联标记")
	}
	return []string{bin, "queue", "--thread", threadUUID, "--message", message}, nil
}

// ParseCodexQueueOutput 解析 codex queue 的标准输出，提取队列项 ID 与目标线程 ID（仅用于诊断，不等同于 hook turn_id）。
func ParseCodexQueueOutput(stdout string) (queueID, threadID string) {
	if m := codexQueueOutRe.FindStringSubmatch(stdout); m != nil {
		return strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
	}
	return "", ""
}

// CodexQueueOut 是执行一次 codex queue 的返回。
// Uncertain 为真表示命令超时、被中止或响应丢失，服务端可能已写入队列，调用方不得自动重发。
type CodexQueueOut struct {
	QueueID   string
	ThreadID  string
	Uncertain bool
}

// RunCodexQueue 用参数数组执行 `codex queue --thread <UUID> --message <TEXT>`（不带 --resume，R-902）。
func RunCodexQueue(ctx context.Context, bin, cwd, threadUUID, message string) (CodexQueueOut, error) {
	argv, err := BuildCodexQueueArgv(bin, threadUUID, message)
	if err != nil {
		return CodexQueueOut{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, codexQueueCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	if dir := strings.TrimSpace(cwd); dir != "" {
		if st, serr := os.Stat(dir); serr == nil && st.IsDir() {
			cmd.Dir = dir
		}
	}
	cmd.Env = codexQueueEnv(os.Environ(), bin)
	stderr := &limitedBuffer{max: 4096}
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		s := strings.ToLower(stderr.String() + " " + err.Error())
		if errors.Is(cctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, context.Canceled) || strings.Contains(s, "timeout") ||
			strings.Contains(s, "timed out") || strings.Contains(s, "signal: killed") || strings.Contains(s, "eof") {
			return CodexQueueOut{Uncertain: true}, errors.New("执行 codex queue 超时或响应丢失，无法确认是否已入队")
		}
		detail := oneLineClip(stderr.String(), 160)
		if detail == "" {
			detail = oneLineClip(err.Error(), 160)
		}
		return CodexQueueOut{}, fmt.Errorf("codex queue 执行失败：%s", detail)
	}
	qid, tid := ParseCodexQueueOutput(string(out))
	if tid != "" && !strings.EqualFold(tid, strings.TrimSpace(threadUUID)) {
		return CodexQueueOut{QueueID: qid, ThreadID: tid, Uncertain: true}, errors.New("codex queue 返回的线程标识与目标不一致")
	}
	return CodexQueueOut{QueueID: qid, ThreadID: tid}, nil
}

// codexQueueEnv 清理 daemon 自身可能继承的 Rex / 启动标识变量，保留常规环境与工具目录，不读取或注入任何凭据。
func codexQueueEnv(env []string, bin string) []string {
	cleaned := make([]string, 0, len(env))
	for _, kv := range env {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		switch strings.ToUpper(k) {
		case "REX_BLOCK", "REX_SESSION", "REX_WINDOW", "REX_CLIENT", "REX_SERVER", "REX_AUTOSTART", LaunchIDEnv:
			continue
		}
		cleaned = append(cleaned, kv)
	}
	return withToolDirInPath(cleaned, bin)
}
