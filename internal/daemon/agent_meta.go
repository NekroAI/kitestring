package daemon

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 子任务派发信息（R-649）：Claude Code 每个子任务记录 agent-<id>.jsonl 旁边有 agent-<id>.meta.json，
// 记着派发时的 description、subagent_type 和指定的 model（没指定时没有这个键）；任务说明第一行按约定写「模型：档位 — 理由」。
// usageScanner 读子任务用量时顺带读这两样，每个子任务只读一次、随用量批次发给 Hub；不带任务说明正文。
// 读不到的（老版本没有 meta.json、agy / Codex 子任务）留空，Hub 显示「看不到」。

const (
	agentTierMax   = 40
	agentReasonMax = 200
	agentLabelMax  = 120
	promptLineMax  = 4 << 20 // 第一行（第一条提示词）最多读这么多
)

// subagentFirstPrompt 读子任务记录第一行里的提示词文字。ok 为 false 表示第一行还没写完整或读不出（下一轮再试）。
func subagentFirstPrompt(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if err == bufio.ErrBufferFull {
			if len(line) >= promptLineMax {
				return "", true // 太长不读了：派发信息按读不到算，不再重试
			}
			continue
		}
		if err == io.EOF {
			if !json.Valid(line) {
				return "", false // 第一行还没写完
			}
		} else if err != nil {
			return "", false
		}
		break
	}
	var m struct {
		Message struct {
			Content any `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil {
		return "", false
	}
	switch c := m.Message.Content.(type) {
	case string:
		return c, true
	case []any:
		for _, b := range c {
			if bm, ok := b.(map[string]any); ok {
				if s, _ := bm["text"].(string); s != "" {
					return s, true
				}
			}
		}
	}
	return "", true
}

// parseTierLine 从任务说明第一行取「模型：档位 — 理由」。第一行不是这个格式时都为空。
func parseTierLine(prompt string) (tier, reason string) {
	line := ""
	for _, l := range strings.Split(prompt, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			line = l
			break
		}
	}
	rest, ok := strings.CutPrefix(line, "模型")
	if !ok {
		return "", ""
	}
	rest = strings.TrimSpace(rest)
	if r, ok := strings.CutPrefix(rest, "："); ok {
		rest = r
	} else if r, ok := strings.CutPrefix(rest, ":"); ok {
		rest = r
	} else {
		return "", ""
	}
	rest = strings.TrimSpace(rest)
	tier = rest
	best, sepLen := -1, 0
	for _, sep := range []string{"——", "—", " -- ", " - ", "–"} {
		if i := strings.Index(rest, sep); i >= 0 && (best < 0 || i < best) {
			best, sepLen = i, len(sep)
		}
	}
	if best >= 0 {
		tier = strings.TrimSpace(rest[:best])
		reason = strings.TrimSpace(strings.TrimLeft(rest[best+sepLen:], "—–- "))
	}
	return summary.Truncate(tier, agentTierMax), summary.Truncate(reason, agentReasonMax)
}

// readClaudeAgentMeta 读一个 Claude Code 子任务的派发信息。ok 为 false 表示还读不全（记录第一行没写完），下一轮再读。
func readClaudeAgentMeta(path, key, agent string) (protocol.AgentMeta, bool) {
	am := protocol.AgentMeta{Key: key, Agent: agent}
	prompt, ok := subagentFirstPrompt(path)
	if !ok {
		return am, false
	}
	am.Tier, am.Reason = parseTierLine(prompt)
	b, err := os.ReadFile(strings.TrimSuffix(path, ".jsonl") + ".meta.json")
	if err != nil {
		return am, true // 老版本 Claude Code 没有 meta.json：有没有选模型看不到
	}
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return am, true
	}
	if s, _ := m["description"].(string); s != "" {
		am.Label = summary.Truncate(strings.Join(strings.Fields(s), " "), agentLabelMax)
	}
	am.Type, _ = m["agentType"].(string)
	// meta.json 记的是派发时的参数：有 model 键就是指定了模型（inherit 表示明确跟主会话），没有就是没指定
	am.Pick = protocol.AgentPickInherit
	if s, _ := m["model"].(string); s != "" && s != "inherit" {
		am.Pick, am.Model = protocol.AgentPickSet, s
	}
	return am, true
}
