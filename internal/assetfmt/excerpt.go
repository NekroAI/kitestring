package assetfmt

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// ExcerptRunes 是文档开头一小段的上限（字数），图片墙封面最多显示七八行。
const ExcerptRunes = 240

var (
	exImageRe  = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	exLinkRe   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	exRefLink  = regexp.MustCompile(`\[([^\]]+)\]\[[^\]]*\]`)
	exAutoLink = regexp.MustCompile(`<(https?://[^>]+)>`)
	exHTMLRe   = regexp.MustCompile(`<[^>]+>`)
	exCodeRe   = regexp.MustCompile("`+([^`]*)`+")
	exEmphRe   = regexp.MustCompile(`(\*\*|__|\*|_|~~)([^*_~]+?)(\*\*|__|\*|_|~~)`)
	exListRe   = regexp.MustCompile(`^\s*(?:[-*+]|\d+[.)])\s+(?:\[[ xX]\]\s+)?`)
	exQuoteRe  = regexp.MustCompile(`^\s*(?:>\s?)+`)
	exHeadRe   = regexp.MustCompile(`^\s{0,3}#{1,6}\s+`)
	exRuleRe   = regexp.MustCompile(`^\s*(?:[-*_]\s*){3,}$`)
	exDefRe    = regexp.MustCompile(`^\s*\[[^\]]+\]:\s`)
	exTableSep = regexp.MustCompile(`^\s*\|?\s*:?-{2,}`)
)

// DocExcerpt 取文档开头一小段纯文本（R-586）：Markdown 去掉标记、代码块、表格和第一个一级标题（标题另外显示），
// 段落之间留一个换行，最多 ExcerptRunes 字；PDF 和取不出文字的返回空。
func DocExcerpt(b []byte, mime string) string {
	// 调用方可能只读了文件开头一段，截断处切在一个字中间时去掉末尾不完整的字节
	for i := 0; i < 3 && len(b) > 0 && !utf8.Valid(b); i++ {
		b = b[:len(b)-1]
	}
	if mime == MimePDF || !utf8.Valid(b) {
		return ""
	}
	s := strings.TrimPrefix(string(b), "\ufeff")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if mime != MimeMarkdown {
		return clip(paragraphs(strings.Split(s, "\n"), func(l string) string { return strings.TrimSpace(l) }))
	}
	lines := strings.Split(s, "\n")
	// YAML front matter
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if t := strings.TrimSpace(lines[i]); t == "---" || t == "..." {
				lines = lines[i+1:]
				break
			}
		}
	}
	var keep []string
	fence, h1 := "", false
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:3]
			continue
		}
		if !h1 && strings.HasPrefix(t, "# ") {
			h1 = true
			keep = append(keep, "")
			continue
		}
		if strings.HasPrefix(t, "|") || exTableSep.MatchString(t) && strings.Contains(t, "|") || exRuleRe.MatchString(t) || exDefRe.MatchString(t) || strings.HasPrefix(t, "<!--") {
			keep = append(keep, "")
			continue
		}
		keep = append(keep, l)
	}
	return clip(paragraphs(keep, stripMd))
}

func stripMd(l string) string {
	l = exHeadRe.ReplaceAllString(l, "")
	l = exQuoteRe.ReplaceAllString(l, "")
	l = exListRe.ReplaceAllString(l, "")
	l = exImageRe.ReplaceAllString(l, "")
	l = exLinkRe.ReplaceAllString(l, "$1")
	l = exRefLink.ReplaceAllString(l, "$1")
	l = exAutoLink.ReplaceAllString(l, "$1")
	l = exHTMLRe.ReplaceAllString(l, "")
	l = exCodeRe.ReplaceAllString(l, "$1")
	for range 2 {
		l = exEmphRe.ReplaceAllString(l, "$2")
	}
	l = strings.ReplaceAll(l, `\`, "")
	return strings.TrimSpace(strings.Join(strings.Fields(l), " "))
}

// paragraphs：每行经 f 处理后，连续非空行接成一段，段与段之间一个换行；Markdown 列表、标题各成一段。
func paragraphs(lines []string, f func(string) string) string {
	var out []string
	cur := ""
	flush := func() {
		if cur != "" {
			out = append(out, cur)
			cur = ""
		}
	}
	for _, raw := range lines {
		block := exHeadRe.MatchString(raw) || exListRe.MatchString(raw)
		l := f(raw)
		if l == "" {
			flush()
			continue
		}
		if block {
			flush()
		}
		if cur == "" {
			cur = l
		} else if isWide(cur) && isWide(l) {
			cur += l // 中文软换行不补空格
		} else {
			cur += " " + l
		}
		if block {
			flush()
		}
		if utf8.RuneCountInString(strings.Join(out, "\n")+cur) > ExcerptRunes*2 {
			break
		}
	}
	flush()
	return strings.Join(out, "\n")
}

func isWide(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r >= 0x2E80
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= ExcerptRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:ExcerptRunes]), " \n") + "…"
}
