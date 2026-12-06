package roles

import (
	"strings"
	"testing"
)

// R-654：需求只写行为、界面文字标示意；改界面文字前先读必看要点；证据附界面文字清单；主助理先看文字后看功能。
func TestCopyGuidanceR654(t *testing.T) {
	const draft = "示意，按文案规范定稿"
	for r, wants := range map[string][]string{
		Aide: {draft, "先看界面文字清单和截图文案，再看功能"},
		PM:   {draft, "开头的必看要点", "界面文字清单"},
		Dev:  {"开头的必看要点", "界面文字清单"},
	} {
		p := Prompt(r)
		for _, want := range wants {
			if !strings.Contains(p, want) {
				t.Errorf("%s 提示词缺失 R-654 引导 %q", r, want)
			}
		}
	}
	g, ok := FindGuide("evidence")
	if !ok || !strings.Contains(g.Text, "界面文字清单") {
		t.Errorf("ks help evidence 缺失「界面文字清单」")
	}
}
