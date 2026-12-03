package protocol

import (
	"regexp"
	"strings"
)

var reqCodeRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9-])R-([0-9]+)(?:$|[^0-9A-Za-z])`)

// ReqCodesIn 取出一段文字里写的需求编号（R-x，按词边界），去重、规整成大写。
func ReqCodesIn(s string) []string {
	var out []string
	seen := map[string]bool{}
	// 相邻编号共用分隔符（「R-1、R-2」），逐个往后找
	for i := 0; i < len(s); {
		loc := reqCodeRe.FindStringSubmatchIndex(s[i:])
		if loc == nil {
			break
		}
		c := "R-" + strings.TrimLeft(s[i+loc[2]:i+loc[3]], "0")
		if c != "R-" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
		i += loc[3]
	}
	return out
}
