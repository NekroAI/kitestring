package store

import "testing"

// R-480：决策标题去掉与已关联需求重复的编号开头，和网页 lib/waiting.ts titleOf 同一口径。
func TestDecisionTitleStripsReqPrefix(t *testing.T) {
	q := "R-478：导航「通讯」角标按什么规则亮起？"
	cases := []struct {
		d    Decision
		want string
	}{
		{Decision{Question: q, RequirementCode: "R-478"}, "导航「通讯」角标按什么规则亮起？"},
		{Decision{Question: q}, q},
		{Decision{Question: q, RequirementCode: "R-47"}, q},
		{Decision{Question: "【R-478】导航角标", RequirementCode: "R-478"}, "导航角标"},
		{Decision{Question: "R-478 导航角标", RequirementCode: "R-478"}, "导航角标"},
		{Decision{Question: "R-478、R-479 两条一起做吗", RequirementCode: "R-478"}, "R-478、R-479 两条一起做吗"},
		{Decision{Question: "R-478：", RequirementCode: "R-478"}, "R-478："},
		{Decision{Question: q, ShortTitle: "R-478：导航角标规则", RequirementCode: "R-478"}, "导航角标规则"},
	}
	for _, c := range cases {
		if got := DecisionTitle(c.d); got != c.want {
			t.Errorf("DecisionTitle(%q, %q) = %q, want %q", c.d.Question, c.d.ShortTitle, got, c.want)
		}
	}
}
