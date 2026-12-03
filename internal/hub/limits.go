package hub

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
)

type fieldLimit struct {
	name string
	val  string
	max  int
	how  string
}

// checkFieldLimits 校验用户 / 会话提交的字段长度（R-513）：任一超限时整条拒绝并返回 400，
// 写明字段、实际字数、上限与改法，禁止静默截断。
func checkFieldLimits(what string, fields ...fieldLimit) error {
	var errs []string
	for _, f := range fields {
		s := strings.TrimSpace(f.val)
		if n := utf8.RuneCountInString(s); n > f.max {
			msg := fmt.Sprintf("%s超长（实际 %d 字，上限 %d 字）", f.name, n, f.max)
			if f.how != "" {
				msg += "：" + f.how
			}
			errs = append(errs, msg)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	if len(errs) == 1 {
		return huma.Error400BadRequest(fmt.Sprintf("%s没有保存（禁止静默截断）：%s", what, errs[0]))
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s有 %d 处超长，整条没有保存（禁止静默截断），请修改后重提：", what, len(errs))
	for _, e := range errs {
		sb.WriteString("\n- " + e)
	}
	return huma.Error400BadRequest(sb.String())
}
