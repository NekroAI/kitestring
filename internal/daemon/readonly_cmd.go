package daemon

import (
	"encoding/json"
	"runtime"
	"strings"
	"unicode"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/relay"
	"github.com/NekroAI/kitestring/internal/summary"
)

// 只读会话（评审 / 顾问）里放行的执行命令。
//
// R-709 / D-14212 第 1 点：agy 里的 ks 命令走 run_command，只读兜底原本把一切执行请求拒掉，连 ks role 都跑不了。
// 先放行「一条单纯的 ks 命令」：第一个词是 ks（或以 /、~/ 开头、末段为 ks 的路径），
// 整条命令不含任何 shell 拼接、替换、重定向、分组或换行字符（isPlainKsCommand，规则不变）。
//
// R-715 / D-14372：评审读代码离不开 grep 等命令，再放行一组只读命令，命令之间可用管道 | 相连，
// ks 也可参与管道（isReadOnlyPipeline）。判不准一律拒绝，宁可误拒也不放过。
//
// R-719 / D-14514：按 daemon 所在系统区分引号规则。macOS、Linux 上命令由 POSIX sh 类 shell 执行，
// 按 sh 的规则判断（单引号内全是字面量，双引号内只有 $ 和反引号会展开）；Windows 上可能经 cmd 或 PowerShell
// 执行，保持 R-715 的保守规则。放行的命令范围不变。

// readOnlyGOOS 是判断时依据的系统，默认取 daemon 所在系统；测试里按参数传入，不改它。
var readOnlyGOOS = runtime.GOOS

// readOnlyPOSIXShell 判断该系统上是否按 POSIX sh 的引号规则判断；其他系统一律按保守规则。
func readOnlyPOSIXShell(goos string) bool {
	return goos == "darwin" || goos == "linux"
}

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

// readOnlyAllowsCommand 判断只读会话发来的这条授权请求能否放行：单纯的 ks 命令（R-709），
// 或由只读命令经管道连成的一条命令（R-715）。
func readOnlyAllowsCommand(ev relay.ACPPermEvent) bool {
	return readOnlyAllowsCommandOn(ev, readOnlyGOOS)
}

// readOnlyAllowsCommandOn 同 readOnlyAllowsCommand，按指定系统（runtime.GOOS 的取值）的 shell 规则判断。
func readOnlyAllowsCommandOn(ev relay.ACPPermEvent, goos string) bool {
	if !isExecTool(ev.ToolName, ev.ToolKind) {
		return false
	}
	cmd := permCommandLine(ev.RawInput)
	return isPlainKsCommand(cmd) || isReadOnlyPipelineOn(cmd, goos)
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

// permCmdBrief 截取命令的前一段写日志，便于事后核对放行或拒绝了什么。
func permCmdBrief(ev relay.ACPPermEvent) string {
	return summary.Truncate(permCommandLine(ev.RawInput), 120)
}

// ---- R-715：只读命令与管道 ----
//
// 放行范围（D-14372）：grep、rg、cat、head、tail、ls、wc、find（不带写或执行的表达式），
// git log / show / diff / status / blame（全局选项只许 -C <路径> 和 --no-pager），以及 ks；之间只许用管道 | 相连。
//
// 逐字扫描，宁可误拒。两种系统共同的规则：
//   - 引号外：只认空格、制表符分词，| 分段；; & $ ` < > ( ) { } ^ 一律拒绝，|| 与空段拒绝，
//     词首的 # 拒绝（注释会吞掉后文，实际执行的与检查的不一致）；词首的 @ 和紧跟 - 或引号的逗号拒绝
//     （PowerShell 会展开变量、把 a,-b 拆成两个参数）。
//   - 双引号内：$ ` 会被 shell 展开，一律拒绝；| & < > ; 是字面量。
//   - 任何位置的控制字符、换行、弯引号（PowerShell 当引号用）拒绝；引号外的非 ASCII 空白和长短横线
//     （PowerShell 当空白、当 - 用）拒绝。引号没闭合拒绝。
// macOS、Linux（R-719，按 POSIX sh）：
//   - 单引号内全是字面量（含 \ " | & < > $）；但 \ 紧挨收尾的单引号时拒绝（fish 把 \' 当转义的引号，
//     引号边界与 sh 错开）。
//   - 双引号内 \ 只在后跟 " 或 \ 时转义该字符，后跟其他字符时连同该字符原样保留（"a\|b" 即 a\|b）；
//     \$ 与 \` 也拒绝。
//   - 引号外 \ 让下一个可打印 ASCII 字符变成字面量（该词按带引号处理）；后跟其他字符或在结尾拒绝。
// Windows 及其他系统（R-715 保守规则）：
//   - 引号外 \ 拒绝。
//   - 单引号内：字面量（PowerShell 单引号也一样）；但 cmd 不认单引号，所以其中的 " | & < > 拒绝，
//     要搜 a|b 这类模式请用双引号。
//   - 双引号内：\ 拒绝（各 shell 解释不一）。
// 各命令的选项按去掉引号后的值检查：shell 会去引号，"-delete" 与 -delete 对命令是一样的。

// shellWord 是解析后的一个词。
type shellWord struct {
	val     string // 去掉引号后的值
	quoted  bool   // 词里有引号
	unqGlob bool   // 引号外出现了 * ? [ ]，shell 会按文件名展开
}

// splitReadOnlyPipeline 把命令行切成管道段，每段是若干词；任何不确定的写法返回 ok=false。
func splitReadOnlyPipeline(cmd, goos string) (segs [][]shellWord, ok bool) {
	posix := readOnlyPOSIXShell(goos)
	var (
		cur    []shellWord
		w      shellWord
		val    strings.Builder
		inWord bool
		quote  rune // 0、'\'' 或 '"'
		prev   rune // 上一个字符（不论在不在引号里）
		esc    bool // POSIX：上一个字符是未被转义的 \（引号外或双引号内）
	)
	flushWord := func() {
		if inWord {
			w.val = val.String()
			cur = append(cur, w)
		}
		w = shellWord{}
		val.Reset()
		inWord = false
	}
	skipTo := 0 // 已按整体放行的 2>&1 / 2>/dev/null 跳过到的字节位置
	for bi, r := range cmd {
		if bi < skipTo {
			continue
		}
		p := prev
		prev = r
		if (r < 0x20 && r != '\t') || r == 0x7f || r == 0x85 || r == 0x2028 || r == 0x2029 {
			return nil, false
		}
		if r >= 0x2018 && r <= 0x201f { // ‘ ’ ‚ ‛ “ ” „ ‟
			return nil, false
		}
		if esc {
			esc = false
			if quote == '"' {
				// 双引号内：\ 只转义 " 和 \（$ ` 一律拒绝）；后跟其他字符时 \ 原样保留，该字符照常处理
				switch r {
				case '"', '\\':
					val.WriteRune(r)
					continue
				case '$', '`':
					return nil, false
				}
				val.WriteRune('\\')
			} else {
				// 引号外：只允许转义可打印 ASCII 字符，转义后是字面量
				if r < 0x20 || r > 0x7e {
					return nil, false
				}
				val.WriteRune(r)
				w.quoted = true
				inWord = true
				continue
			}
		}
		switch quote {
		case '\'':
			switch {
			case r == '\'' && posix && p == '\\':
				// sh 里 'a\' 在 \ 后结束，fish 却把 \' 当转义的引号、字符串继续：两种 shell 的引号边界错开，拒绝
				return nil, false
			case r == '\'':
				quote = 0
			case !posix && strings.ContainsRune("\"|&<>", r):
				// Windows cmd 不认单引号：其中的 | & < > 会被当成操作符，" 会让 cmd 的引号状态与这里错开
				return nil, false
			default:
				val.WriteRune(r)
			}
			continue
		case '"':
			switch r {
			case '"':
				quote = 0
			case '$', '`':
				return nil, false
			case '\\':
				if !posix {
					return nil, false
				}
				esc = true
			default:
				val.WriteRune(r)
			}
			continue
		}
		// 引号外
		if r == '\\' && posix {
			esc = true
			continue
		}
		if posix && !inWord && len(cur) > 0 && r == '2' {
			if n := stderrRedirectLen(cmd[bi:]); n > 0 {
				// R-745：词首独立的 2>&1 / 2>/dev/null 只改 stderr 去向，不写文件，放行（其余重定向仍拒绝）
				skipTo = bi + n
				continue
			}
		}
		switch {
		case r == ' ' || r == '\t':
			flushWord()
			continue
		case r == '|':
			flushWord()
			if len(cur) == 0 {
				return nil, false // 开头的 |、|| 或连续的 |
			}
			segs = append(segs, cur)
			cur = nil
			continue
		case r == '^' && posix:
			// R-745：POSIX sh 里 ^ 是普通字符（git 的 HEAD^ 写法）；PowerShell / cmd 里是转义，仍拒绝
		case strings.ContainsRune(";&$`<>(){}\\^", r):
			return nil, false
		case (r == '#' || r == '@') && !inWord:
			// 词首 # 是注释；PowerShell 里词首 @ 是展开变量作参数
			return nil, false
		case p == ',' && (r == '-' || r == '\'' || r == '"'):
			// PowerShell 把 a,b 当数组，元素拆成各自的参数：x,-delete 会变成单独的 -delete
			return nil, false
		case r > 0x7f && (unicode.IsSpace(r) || r == 0x2013 || r == 0x2014 || r == 0x2015 || r == 0x2212):
			return nil, false
		case r == '\'' || r == '"':
			quote = r
			w.quoted = true
			inWord = true
			continue
		case strings.ContainsRune("*?[]", r):
			w.unqGlob = true
		}
		val.WriteRune(r)
		inWord = true
	}
	if quote != 0 || esc {
		return nil, false // 引号没闭合，或结尾是 \
	}
	flushWord()
	if len(cur) == 0 {
		return nil, false // 空命令或结尾是 |
	}
	return append(segs, cur), true
}

// stderrRedirectLen 若 s 以独立的 2>&1 或 2>/dev/null 开头（后面紧跟空白、| 或结尾），返回其长度，否则 0（R-745）。
func stderrRedirectLen(s string) int {
	for _, t := range []string{"2>&1", "2>/dev/null"} {
		if strings.HasPrefix(s, t) {
			rest := s[len(t):]
			if rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '|' {
				return len(t)
			}
		}
	}
	return 0
}

// isReadOnlyPipeline 判断整条命令是不是只由放行的只读命令（及 ks）经管道连成（R-715 / D-14372）。
func isReadOnlyPipeline(cmd string) bool {
	return isReadOnlyPipelineOn(cmd, readOnlyGOOS)
}

// isReadOnlyPipelineOn 同 isReadOnlyPipeline，按指定系统的 shell 规则判断（R-719）。
func isReadOnlyPipelineOn(cmd, goos string) bool {
	segs, ok := splitReadOnlyPipeline(cmd, goos)
	if !ok {
		return false
	}
	for _, seg := range segs {
		if !isReadOnlySegment(seg) {
			return false
		}
	}
	return true
}

// isReadOnlySegment 判断管道中的一段命令是否放行。
func isReadOnlySegment(seg []shellWord) bool {
	head := seg[0]
	// 命令名不许带引号，与 ks 规则一致；带通配的命令名也匹配不上下面任何一个
	if head.quoted || head.unqGlob {
		return false
	}
	args := seg[1:]
	switch head.val {
	case "grep", "cat", "head", "tail", "ls", "wc":
		// 这些命令没有写文件或执行外部程序的选项，通配展开出的文件名充当选项也无害
		return true
	case "rg":
		return rgArgsReadOnly(args)
	case "find":
		return findArgsReadOnly(args)
	case "git":
		return gitArgsReadOnly(args)
	}
	return isKsBinaryWord(head.val)
}

// noGlob：rg、find、git 有能执行或写文件的选项，引号外的通配可能展开出以 - 开头的文件名充当选项，一律拒绝。
func noGlob(args []shellWord) bool {
	for _, a := range args {
		if a.unqGlob {
			return false
		}
	}
	return true
}

// rgForbiddenLongOpts 是 rg 会执行外部程序的长选项：--pre（对每个文件执行外部程序，--pre-glob 一并拒绝）、
// --hostname-bin（执行程序取主机名）、--search-zip（调用外部解压程序）。rg 不接受长选项缩写，按选项名精确匹配
// （R-719：原先按前缀会误拒 --pretty）。
var rgForbiddenLongOpts = map[string]bool{"--pre": true, "--pre-glob": true, "--hostname-bin": true, "--search-zip": true}

// rgArgsReadOnly：禁 rgForbiddenLongOpts 和 -z（同 --search-zip）。短选项可合写（如 -nz），凡以单个 - 开头且含 z 的都拒绝。
func rgArgsReadOnly(args []shellWord) bool {
	if !noGlob(args) {
		return false
	}
	for _, a := range args {
		v := a.val
		if strings.HasPrefix(v, "--") {
			name, _, _ := strings.Cut(v, "=")
			if rgForbiddenLongOpts[name] {
				return false
			}
			continue
		}
		if strings.HasPrefix(v, "-") && strings.ContainsRune(v, 'z') {
			return false
		}
	}
	return true
}

// findArgsReadOnly：禁 -exec、-execdir、-ok、-okdir、-delete、-fprint、-fprint0、-fprintf、-fls 等写或执行的表达式。
func findArgsReadOnly(args []shellWord) bool {
	if !noGlob(args) {
		return false
	}
	for _, a := range args {
		if !strings.HasPrefix(a.val, "-") {
			continue
		}
		v := strings.ToLower(strings.TrimLeft(a.val, "-"))
		for _, bad := range []string{"exec", "ok", "delete", "fprint", "fls"} {
			if strings.HasPrefix(v, bad) {
				return false
			}
		}
	}
	return true
}

// readOnlyGitSubcommands 是放行的 git 子命令。
var readOnlyGitSubcommands = map[string]bool{"log": true, "show": true, "diff": true, "status": true, "blame": true}

// gitForbiddenLongOpts 是子命令里会写文件或执行外部程序的长选项。git 接受无歧义的前缀缩写（如 --out），
// 所以这些选项本身及其前缀一并拒绝；gitExactLongOpts 是恰好是前缀、但本身是另一个完整选项的例外。
// 以它们开头的更长选项（如 --output-indicator-new）是另一个选项，不拒绝（R-719）。
var (
	gitForbiddenLongOpts = []string{"--output", "--ext-diff", "--textconv", "--open-files-in-pager"}
	gitExactLongOpts     = map[string]bool{"--text": true}
)

// gitArgsReadOnly：全局选项只许 -C <路径>（可重复）和 --no-pager；子命令只许 log、show、diff、status、blame；
// 子命令选项禁 --output、--ext-diff、--textconv 等（含缩写）。
func gitArgsReadOnly(args []shellWord) bool {
	if !noGlob(args) {
		return false
	}
	i := 0
globals:
	for i < len(args) {
		switch args[i].val {
		case "-C":
			if i+1 >= len(args) || args[i+1].val == "" || strings.HasPrefix(args[i+1].val, "-") {
				return false
			}
			i += 2
		case "--no-pager":
			i++
		default:
			break globals
		}
	}
	if i >= len(args) || args[i].quoted || !readOnlyGitSubcommands[args[i].val] {
		return false
	}
	for _, a := range args[i+1:] {
		v := a.val
		if !strings.HasPrefix(v, "--") || v == "--" {
			continue
		}
		name, _, _ := strings.Cut(v, "=")
		if gitExactLongOpts[name] {
			continue
		}
		if len(name) <= 2 {
			return false
		}
		for _, bad := range gitForbiddenLongOpts {
			if strings.HasPrefix(bad, name) {
				return false
			}
		}
	}
	return true
}
