package assetfmt

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// 文档素材（R-586）：Markdown、纯文本和 PDF，每篇一件。PDF 按文件头 %PDF- 认；文本没有文件头，按扩展名认，
// 再查内容是文字（UTF-8，或带 UTF-16 BOM，或 GB18030 这类不含 NUL 的多字节编码；网页按 UTF-8 → GB18030 解码）。

const (
	MimePDF      = "application/pdf"
	MimeMarkdown = "text/markdown; charset=utf-8"
	MimeText     = "text/plain; charset=utf-8"
)

// DocExts 是推送端按扩展名认的文档；值是存进附件的类型（PDF 另按文件头校验）。
var DocExts = map[string]string{".md": MimeMarkdown, ".markdown": MimeMarkdown, ".txt": MimeText, ".pdf": MimePDF}

// IsDocMime：资源库收的文档类型。
func IsDocMime(m string) bool { return m == MimePDF || m == MimeMarkdown || m == MimeText }

// LooksPDF：文件头是 %PDF-。
func LooksPDF(head []byte) bool { return bytes.HasPrefix(head, []byte("%PDF-")) }

// DocMime 按文件名和开头认文档类型：PDF 看文件头；.md / .markdown / .txt 看开头是不是文字；别的返回空。
func DocMime(name string, head []byte) string {
	if LooksPDF(head) {
		return MimePDF
	}
	m := DocExts[strings.ToLower(filepath.Ext(name))]
	if m == "" || m == MimePDF || !looksText(head) {
		return ""
	}
	return m
}

// looksText：没有 NUL（UTF-16 带 BOM 的除外）。
func looksText(b []byte) bool {
	if bytes.HasPrefix(b, []byte{0xff, 0xfe}) || bytes.HasPrefix(b, []byte{0xfe, 0xff}) {
		return true
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return false
	}
	return true
}

// Doc 校验文档文件：PDF 查文件头和结尾的 %%EOF；文本查不含 NUL（UTF-16 带 BOM 的除外）。mime 是认出的类型。
func Doc(path, mime string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return DocBytes(b, mime)
}

// DocBytes 同 Doc，输入是整个文件内容。
func DocBytes(b []byte, mime string) error {
	switch mime {
	case MimePDF:
		if !LooksPDF(b) {
			return errors.New("不是 PDF（文件头不是 %PDF-）")
		}
		tail := b[max(0, len(b)-2048):]
		if !bytes.Contains(tail, []byte("%%EOF")) {
			return errors.New("PDF 不完整（结尾没有 %%EOF）")
		}
		return nil
	case MimeMarkdown, MimeText:
		if !looksText(b) {
			return errors.New("不是文字（含二进制内容）")
		}
		return nil
	}
	return errors.New("不是资源库收的文档（Markdown、纯文本或 PDF）")
}

// IsUTF8 报告文本是不是 UTF-8（推送端提示用：别的编码网页会按 GB18030 试着解）。
func IsUTF8(b []byte) bool {
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	return utf8.Valid(b)
}
