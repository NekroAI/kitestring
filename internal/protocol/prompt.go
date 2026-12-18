package protocol

import (
	"regexp"
	"strings"
)

var (
	// 由 agent 自动注入、并非用户输入的消息（后台任务通知、子 Agent 交回结果等）。
	autoPromptRe = regexp.MustCompile(`(?s)^\s*<(task-notification|agent-message|local-command-stdout|local-command-stderr|bash-stdout|bash-stderr)\b`)
	// 系统提示块，任何位置出现都去掉。
	systemBlockRe = regexp.MustCompile(`(?s)<(system-reminder|local-command-caveat)>.*?</(system-reminder|local-command-caveat)>`)
	cmdNameRe     = regexp.MustCompile(`(?s)<command-name>\s*(.*?)\s*</command-name>`)
	cmdArgsRe     = regexp.MustCompile(`(?s)<command-args>\s*(.*?)\s*</command-args>`)
	cmdTagsRe     = regexp.MustCompile(`(?s)<command-(message|name|args)>.*?</command-(message|name|args)>`)
	bashInputRe = regexp.MustCompile(`(?s)<bash-input>\s*(.*?)\s*</bash-input>`)
	// Antigravity (agy) transcript/prompt envelopes: user input is wrapped in <USER_REQUEST>,
	// followed by <ADDITIONAL_METADATA>, <USER_SETTINGS_CHANGE>, or compaction <CONTEXT_SUMMARY>.
	agyUserReqRe    = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
	agyNoiseBlockRe = regexp.MustCompile(`(?s)<(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE|CONTEXT_SUMMARY|SYSTEM_MESSAGE)>.*?</(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE|CONTEXT_SUMMARY|SYSTEM_MESSAGE)>`)
	agySysMsgRe     = regexp.MustCompile(`(?s)<SYSTEM_MESSAGE>\s*\[Message\][^\n]*?sender=([^\s]+)[^\n]*?content=(.*?)\s*</SYSTEM_MESSAGE>`)
	agyTaskDoneRe   = regexp.MustCompile(`Task id "[^"]*/(task-\d+)" finished`)
	agyUUIDOnlyRe   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// SourceAuto 标记由 agent 自动注入（非用户输入）的 UserPromptSubmit。
const SourceAuto = "auto"

// SourceRelay 标记由 ks relay 自动拉起新会话时投递的首轮接班 prompt（非用户亲手输入，R-438 / D-5932）。
const SourceRelay = "relay"

// RelayWakePrefix 标记由纸鸢经 agy -r -p 唤醒空闲会话执行换班指令的提示词前缀（R-470）。
const RelayWakePrefix = "[Kitestring 换班唤醒]"

// CodexQueueWakePrefix 是经 codex queue --thread <UUID> --message 传入的无敏感信息关联标记前缀（R-902）。
// 仅携带唤醒编号，绝不含消息正文、需求内容或凭据；实际消息由匹配的 UserPromptSubmit hook 注入一次。
const CodexQueueWakePrefix = "[Kitestring 唤醒:"

var codexQueueWakeRe = regexp.MustCompile(`^\[Kitestring 唤醒:([A-Za-z0-9_-]{8,64})\]`)

// FormatCodexQueueWakeMessage 生成传给 codex queue --message 的无敏感信息关联唤醒文案（R-902）。
func FormatCodexQueueWakeMessage(wakeID string) string {
	return CodexQueueWakePrefix + strings.TrimSpace(wakeID) + "] 纸鸢有新消息待处理，请阅读本轮附带的上下文后继续。"
}

// ExtractCodexQueueWakeToken 从 UserPromptSubmit 的 prompt 中提取 Codex 原生队列唤醒关联标记。
func ExtractCodexQueueWakeToken(p string) (string, bool) {
	s := strings.TrimSpace(p)
	if m := codexQueueWakeRe.FindStringSubmatch(s); m != nil {
		return m[1], true
	}
	return "", false
}

// IsCodexQueueWakePrompt 判断一条 prompt 是否为纸鸢经 codex queue 写入的关联唤醒提示词（非用户亲手输入）。
func IsCodexQueueWakePrompt(p string) bool {
	_, ok := ExtractCodexQueueWakeToken(p)
	return ok
}

// relaySpawnPromptRe 匹配 ks relay 自动拉起新会话时由 buildRelayTakeoverPrompt 生成的首轮接班 prompt。
var relaySpawnPromptRe = regexp.MustCompile(`^你是「[^」]+」的(?:干净)?接班会话（定向交接单 H-\d+`)

// IsRelaySpawnPrompt 判断一条 prompt 是否为 ks relay 自动拉起新会话时投递的首轮接班提示词（非用户亲手输入）。
func IsRelaySpawnPrompt(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return false
	}
	if relaySpawnPromptRe.MatchString(s) {
		return true
	}
	cleaned, _ := CleanPrompt(s)
	return relaySpawnPromptRe.MatchString(strings.TrimSpace(cleaned))
}

// IsRelayWakePrompt 判断一条 prompt 是否为纸鸢唤醒空闲会话执行换班指令的自动提示词（非用户亲手输入，R-470）。
func IsRelayWakePrompt(p string) bool {
	s := strings.TrimSpace(p)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, RelayWakePrefix) {
		return true
	}
	cleaned, _ := CleanPrompt(s)
	return strings.HasPrefix(strings.TrimSpace(cleaned), RelayWakePrefix)
}

// 自动注入消息的来源（R-287），记在 UserPromptSubmit 的 Event.Wake 上：
// WakeBg 后台命令结束、监视有输出；WakeAgent 子任务交回结果；WakeOutput 终端 ! 命令 / 斜杠命令的输出。
// 「纸鸢送达」「待命到时」不在这里判：ks wait 本身也是后台命令，要靠 KsWaitEnd 记录（Hub 拼轮时判）。
const (
	WakeBg     = "bg"
	WakeAgent  = "agent"
	WakeOutput = "output"
	WakeKite   = "kite"
)

var (
	wakeSummaryRe = regexp.MustCompile(`(?s)<summary>\s*(.*?)\s*</summary>`)
	wakeQuotedRe  = regexp.MustCompile(`"([^"]*)"`)
)

// AutoKind 判断一条自动注入消息的来源，并取出一句说明（后台命令 / 监视 / 子任务的描述，截到 80 字）。
// 不是自动注入的消息返回空。
func AutoKind(p string) (kind, note string) {
	if IsCodexQueueWakePrompt(p) {
		return WakeKite, ""
	}
	if m := agySysMsgRe.FindStringSubmatch(p); m != nil {
		sender := strings.TrimSpace(m[1])
		body := strings.TrimSpace(m[2])
		if idx := strings.LastIndex(sender, "/task-"); idx >= 0 {
			return WakeBg, truncateRunes(sender[idx+1:], 80)
		}
		if tm := agyTaskDoneRe.FindStringSubmatch(body); tm != nil {
			return WakeBg, truncateRunes(tm[1], 80)
		}
		if agyUUIDOnlyRe.MatchString(sender) {
			return WakeAgent, sender
		}
		return WakeBg, ""
	}
	m := autoPromptRe.FindStringSubmatch(p)
	if m == nil {
		return "", ""
	}
	switch m[1] {
	case "agent-message":
		return WakeAgent, ""
	case "task-notification":
	default:
		return WakeOutput, ""
	}
	sum := ""
	if s := wakeSummaryRe.FindStringSubmatch(p); s != nil {
		sum = s[1]
	}
	if q := wakeQuotedRe.FindStringSubmatch(sum); q != nil {
		note = truncateRunes(q[1], 80)
	}
	if strings.HasPrefix(sum, "Agent ") {
		return WakeAgent, note
	}
	return WakeBg, note
}

func truncateRunes(s string, maxLen int) string {
	if r := []rune(s); len(r) > maxLen {
		return string(r[:maxLen]) + "…"
	}
	return s
}

// SourceStandby 标在 DSH 插件的 Stop / Interrupt 上：插件开着待命，这一轮结束后马上挂 /wait，
// Hub 直接记成待命，不再先记“等你回复”再转待命（R-251）。
const SourceStandby = "standby"

// CleanPrompt 把 UserPromptSubmit 的原始文本整理成用户可读的形式。
// auto 为真表示这不是用户输入（如后台任务完成通知），不应当作“你最后说的话”。
func CleanPrompt(p string) (text string, auto bool) {
	if IsCodexQueueWakePrompt(p) {
		return "", true
	}
	if autoPromptRe.MatchString(p) {
		return "", true
	}
	if matches := agyUserReqRe.FindAllStringSubmatch(p, -1); len(matches) > 0 {
		var parts []string
		for _, m := range matches {
			if s := strings.TrimSpace(m[1]); s != "" {
				parts = append(parts, s)
			}
		}
		p = strings.Join(parts, "\n")
	} else if agySysMsgRe.MatchString(p) || (strings.Contains(p, "<SYSTEM_MESSAGE>") && strings.TrimSpace(agyNoiseBlockRe.ReplaceAllString(systemBlockRe.ReplaceAllString(p, ""), "")) == "") {
		return "", true
	}
	p = systemBlockRe.ReplaceAllString(p, "")
	p = agyNoiseBlockRe.ReplaceAllString(p, "")
	if m := bashInputRe.FindStringSubmatch(p); m != nil {
		return "! " + strings.TrimSpace(m[1]), false
	}
	if m := cmdNameRe.FindStringSubmatch(p); m != nil {
		name := strings.TrimSpace(m[1])
		if !strings.HasPrefix(name, "/") {
			name = "/" + name
		}
		args := ""
		if a := cmdArgsRe.FindStringSubmatch(p); a != nil {
			args = strings.TrimSpace(a[1])
		}
		rest := strings.TrimSpace(cmdTagsRe.ReplaceAllString(p, ""))
		out := strings.TrimSpace(name + " " + args)
		if rest != "" {
			out += " " + rest
		}
		return out, false
	}
	return strings.TrimSpace(p), false
}

// ambientPromptHead 是 Codex 桌面版「项目建议」后台任务第一条提示词的固定开头（R-179）。
// client 都是 app-server，和用户自己开的对话分不开，只能靠提示词；统一压成单个空格再比对，不怕换行 / 缩进差异。
const ambientPromptHead = "# Overview Generate 0 to 3 hyperpersonalized suggestions for what this user can do with Codex"

// IsBackgroundPrompt 判断一条会话的第一条提示词是不是桌面应用自己在后台发起的任务
// （目前只认 Codex 的「项目建议」）。用户自己的对话永远不会以这段固定文字开头。
func IsBackgroundPrompt(tool, prompt string) bool {
	if tool != ToolCodex {
		return false
	}
	return strings.HasPrefix(strings.Join(strings.Fields(prompt), " "), ambientPromptHead)
}
