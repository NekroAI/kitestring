package main

import (
	"fmt"
	"strings"

	"github.com/NekroAI/kitestring/internal/assetpush"
	"github.com/NekroAI/kitestring/internal/roles"
)

// runHelp：ks help [服务|主题]（R-359、R-440）。不带参数打印总帮助、轻接入服务清单与完整身份按需手册清单；
// 带服务或主题名只打印对应说明，带二段名（如 asset compose / decision detail）打印子页。
func runHelp(args []string) error {
	if len(args) == 0 {
		fmt.Println(usage)
		fmt.Print("\n按需取用的服务说明（轻接入用）：\n" + roles.ServiceIndex())
		fmt.Print("\n完整身份详细手册（按需查阅）：\n" + roles.GuideIndex())
		return nil
	}
	// 子页（R-407、R-440）：ks help asset compose / decision detail / secret detail / wait detail
	if len(args) == 2 {
		if page, ok := helpPage(args[0], args[1]); ok {
			fmt.Print(page)
			if !strings.HasSuffix(page, "\n") {
				fmt.Println()
			}
			return nil
		}
	}
	s, ok := roles.FindHelp(strings.Join(args, " "))
	if !ok {
		return fmt.Errorf("没有帮助主题 %q，可选：\n%s%s", strings.Join(args, " "), roles.ServiceIndex(), roles.GuideIndex())
	}
	fmt.Println(s.Text)
	return nil
}

// helpPages 是服务下的子页：细节放子页，服务主页只写一行指过去，控制常驻和按需取用的字数。
var helpPages = map[string]map[string]string{
	"asset":    {"compose": assetpush.ComposeHelp},
	"decision": {"detail": roles.DecisionDetailHelp},
	"secret":   {"detail": roles.SecretDetailHelp},
	"wait":     {"detail": roles.WaitDetailHelp},
}

func helpPage(service, page string) (string, bool) {
	s, ok := roles.FindHelp(service)
	if !ok {
		return "", false
	}
	text, ok := helpPages[s.Name][strings.ToLower(strings.TrimSpace(page))]
	return text, ok
}
