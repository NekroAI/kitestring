package hub

import "testing"

// R-493：按申请算新全文——新全文、清空、按整行增删（忽略开头的列表记号），写错时报错。
func TestWorkingStyleEdit(t *testing.T) {
	cur := "1. 全量测试加 nice\n- 中文提交说明\n· 验收后才推送"
	for _, c := range []struct {
		name        string
		text        string
		clear       bool
		add, remove []string
		want        string
		bad         bool
	}{
		{name: "新全文", text: "  新规矩  ", want: "新规矩"},
		{name: "清空", clear: true, want: ""},
		{name: "删一条（忽略编号）", remove: []string{"全量测试加 nice"}, want: "- 中文提交说明\n· 验收后才推送"},
		{name: "删一条（记号不同也认）", remove: []string{"- 验收后才推送"}, want: "1. 全量测试加 nice\n- 中文提交说明"},
		{name: "增删一起", add: []string{"- 新增一条"}, remove: []string{"中文提交说明"}, want: "1. 全量测试加 nice\n· 验收后才推送\n- 新增一条"},
		{name: "删不存在的", remove: []string{"没有这条"}, bad: true},
		{name: "什么都没写", bad: true},
		{name: "全文与增删混写", text: "x", add: []string{"y"}, bad: true},
		{name: "清空又写全文", clear: true, text: "x", bad: true},
	} {
		got, err := workingStyleEdit(cur, c.text, c.clear, c.add, c.remove)
		if c.bad {
			if err == nil {
				t.Errorf("%s：应报错，得到 %q", c.name, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s：得到 %q（%v），要 %q", c.name, got, err, c.want)
		}
	}
	if got, err := workingStyleEdit("", "", false, []string{"- 第一条"}, nil); err != nil || got != "- 第一条" {
		t.Errorf("空的项目工作方式上追加：%q %v", got, err)
	}
}
