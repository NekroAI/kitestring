package assetfmt

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDocExcerpt(t *testing.T) {
	md := "---\ntitle: x\n---\n# 前线草案\n\n> 这一版**只**定节奏，\n> 不定数值。\n\n## 目标\n\n- 第一条 [链接](a.md)\n- `代码` 第二条\n\n```go\nfunc x() {}\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n![图](x.png)正文 *强调* 结束。\n"
	got := DocExcerpt([]byte(md), MimeMarkdown)
	want := "这一版只定节奏，不定数值。\n目标\n第一条 链接\n代码 第二条\n正文 强调 结束。"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if DocExcerpt([]byte("%PDF-1.4"), MimePDF) != "" {
		t.Fatal("pdf should be empty")
	}
	txt := DocExcerpt([]byte("第一行\n第二行\n\nsecond para"), MimeText)
	if txt != "第一行第二行\nsecond para" {
		t.Fatalf("txt %q", txt)
	}
	if cut := []byte("开头一段"); DocExcerpt(cut[:len(cut)-1], MimeText) != "开头一" {
		t.Fatal("截断在字中间时去掉残字")
	}
	long := DocExcerpt([]byte(strings.Repeat("字", 1000)), MimeText)
	if utf8.RuneCountInString(long) != ExcerptRunes+1 || !strings.HasSuffix(long, "…") {
		t.Fatalf("long %d", utf8.RuneCountInString(long))
	}
}
