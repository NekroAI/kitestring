package hub

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// 讨论背景检查（D-8998 第 1 点）：对外一栏出现内部背景里的词、分享范围外的需求 / 决策等编号、仓库路径时标红提醒；
// 分享范围内的编号不标红（D-9021 第 8 点）。只是提醒，不拦保存。

var (
	lintCodeRe = regexp.MustCompile(`\b[RDPSAETNH]-\d+\b`)
	// 仓库路径：含目录分隔的相对路径（internal/hub、web/src/x.ts）、绝对路径、~ 开头、Windows 盘符
	lintPathRe = regexp.MustCompile(`(?:~|[A-Za-z]:\\|/)?[A-Za-z0-9_.\-]+(?:[/\\][A-Za-z0-9_.\-]+)+`)
	lintWordRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9_\-]{3,}`)
	// lintCodeOnly：整个词就是一个编号（R-554）。编号由编号检查按分享范围判断，不当作内部背景里的词
	lintCodeOnly = regexp.MustCompile(`^[RDPSAETNH]-\d+$`)
)

// lintBackground 返回对外背景里要标红的位置（按字计）；同一处只报一种，按位置排序。
func lintBackground(public, internal string, inScope map[string]bool) []BgWarning {
	pub := []rune(public)
	var out []BgWarning
	taken := make([]bool, len(pub))
	add := func(kind string, start, end int) {
		for i := start; i < end; i++ {
			if taken[i] {
				return
			}
		}
		for i := start; i < end; i++ {
			taken[i] = true
		}
		out = append(out, BgWarning{Kind: kind, Text: string(pub[start:end]), Start: start, End: end})
	}
	byteToRune := func(s string, b int) int { return len([]rune(s[:b])) }
	for _, m := range lintCodeRe.FindAllStringIndex(public, -1) {
		if code := public[m[0]:m[1]]; !inScope[strings.ToUpper(code)] {
			add("out_of_scope", byteToRune(public, m[0]), byteToRune(public, m[1]))
		}
	}
	for _, m := range lintPathRe.FindAllStringIndex(public, -1) {
		p := public[m[0]:m[1]]
		if strings.Contains(p, "://") || looksLikeFraction(p) {
			continue
		}
		add("path", byteToRune(public, m[0]), byteToRune(public, m[1]))
	}
	// 内部背景里的词：英文词（4 个字母起）原样比；中文按连续的汉字段取 4 字以上的片段，取最长的那个
	low := strings.ToLower(public)
	for _, w := range uniqueStrings(lintWordRe.FindAllString(internal, -1)) {
		if lintCodeOnly.MatchString(strings.ToUpper(w)) {
			continue
		}
		lw := strings.ToLower(w)
		for i := 0; ; {
			j := strings.Index(low[i:], lw)
			if j < 0 {
				break
			}
			s := i + j
			add("internal_term", byteToRune(public, s), byteToRune(public, s+len(lw)))
			i = s + len(lw)
		}
	}
	for _, seg := range hanRuns(internal) {
		r := []rune(seg)
		// 从长到短找出在对外背景里出现的片段
		for n := len(r); n >= 4; n-- {
			for i := 0; i+n <= len(r); i++ {
				frag := string(r[i : i+n])
				for at := 0; ; {
					k := strings.Index(public[at:], frag)
					if k < 0 {
						break
					}
					s := at + k
					add("internal_term", byteToRune(public, s), byteToRune(public, s+len(frag)))
					at = s + len(frag)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	if out == nil {
		out = []BgWarning{}
	}
	return out
}

// hanRuns 取出连续的汉字段（按标点、空白、非汉字断开）。
func hanRuns(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) >= 4 {
			out = append(out, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func looksLikeFraction(p string) bool {
	for _, r := range p {
		if !(r >= '0' && r <= '9') && r != '/' && r != '.' {
			return false
		}
	}
	return true
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		k := strings.ToLower(s)
		if !seen[k] {
			seen[k] = true
			out = append(out, s)
		}
	}
	return out
}
