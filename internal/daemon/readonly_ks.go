package daemon

import (
	"encoding/json"
	"strings"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 只读会话（评审 / 顾问）里放行 ks 命令（R-709 / D-14212 第 1 点）。
//
// agy 里的 ks 命令走 run_command，只读兜底原本把一切执行请求拒掉，连 ks role 都跑不了，会话一启动就停。
// 这里只放行「一条单纯的 ks 命令」：第一个词是 ks（或以 /、~/ 开头、末段为 ks 的路径），
// 整条命令不含任何 shell 拼接、替换、重定向、分组或换行字符。判不准一律拒绝，宁可误拒也不放过。

// readOnlyKsForbidden 是只读放行时整条命令里一律不许出现的字符：
// 拼接 / 管道 / 后台（; | &）、替换（$ `）、重定向（< >）、分组与 PowerShell 子表达式（( ) { }）、
// 转义（\，防止拼出被拆开的操作符或改写首词）、引号以外的一切控制字符另行检查。
const readOnlyKsForbidden = ";|&$`<>(){}\\"

// isExecTool 判断是不是执行命令类的工具请求（只有这类才可能按 ks 命令放行）。
func isExecTool(toolName, toolKind string) bool {
	if strings.EqualFold(strings.TrimSpace(toolKind), "execute") {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(toolName)) {
	case "run_command", "bash", "shell", "exec_command", "local_shell":
		return true
	}
	return false
}

// permCommandLine 从授权请求的原始输入里取出要执行的命令行；取不到或格式不对返回空串（随后按拒绝处理）。
func permCommandLine(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return ""
	}
	// 同一请求里出现多个命令字段且不一致时不猜，直接拒绝
	var cmd string
	for _, k := range []string{"CommandLine", "command", "cmd"} {
		v, ok := in[k]
		if !ok {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return ""
		}
		if cmd != "" && s != cmd {
			return ""
		}
		cmd = s
	}
	return cmd
}

// isKsBinaryWord 判断命令的第一个词是不是 ks 本身：裸 ks，或以 /、~/ 开头且最后一段是 ks 的路径。
func isKsBinaryWord(w string) bool {
	if w == "ks" {
		return true
	}
	var rest string
	switch {
	case strings.HasPrefix(w, "~/"):
		rest = w[2:]
	case strings.HasPrefix(w, "/"):
		rest = w[1:]
	default:
		return false
	}
	// 路径里不许有引号、通配、波浪号或等号，免得首词被 shell 改写成别的东西
	if strings.ContainsAny(rest, "\"'*?[]~=") {
		return false
	}
	i := strings.LastIndex(rest, "/")
	return rest[i+1:] == "ks"
}

// isPlainKsCommand 判断整条命令是不是一条单纯的 ks 命令（R-709）。
func isPlainKsCommand(cmd string) bool {
	if cmd == "" || strings.ContainsAny(cmd, readOnlyKsForbidden) {
		return false
	}
	for _, r := range cmd {
		// 除空格和制表符外的一切控制字符（含换行、回车）以及 Unicode 行 / 段分隔符都不许出现
		if r == ' ' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 {
			return false
		}
	}
	// 只按空格和制表符切词（与 shell 一致），不把不换行空格等当分隔
	fields := strings.FieldsFunc(cmd, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(fields) == 0 {
		return false
	}
	// 首词必须紧贴命令开头（允许前导空白），不能是 FOO=1 ks 这种带环境变量的形式（首词就不是 ks，自然被拒）
	return isKsBinaryWord(fields[0])
}

// readOnlyAllowsKsCommand 判断只读会话发来的这条授权请求能否按 ks 命令放行。
func readOnlyAllowsKsCommand(ev relay.ACPPermEvent) bool {
	if !isExecTool(ev.ToolName, ev.ToolKind) {
		return false
	}
	return isPlainKsCommand(permCommandLine(ev.RawInput))
}

// pickAllowOnceOption 只选「仅本次允许」（kind 为 allow_once，或 optionId 为 allow 且不是 allow_always）；
// 没有就返回空串，调用方按拒绝处理——绝不用「总是允许」，免得一次放行变成以后所有执行命令都放行。
func pickAllowOnceOption(options []protocol.PermOption) string {
	for _, o := range options {
		if o.Kind == "allow_once" {
			return o.OptionID
		}
	}
	for _, o := range options {
		if o.OptionID == "allow" && o.Kind != "allow_always" {
			return o.OptionID
		}
	}
	return ""
}

// permCmdBrief 截取放行命令的前一段写日志，便于事后核对放行了什么。
func permCmdBrief(ev relay.ACPPermEvent) string {
	return summary.Truncate(permCommandLine(ev.RawInput), 120)
}
