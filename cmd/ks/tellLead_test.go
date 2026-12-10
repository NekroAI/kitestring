package main

import "testing"

// R-732：没写 --to / --to-session / --reply / --project / --body 且有两个以上位置参数时，第一个参数放进 lead 交 hub 判断；
// 只有一个参数（只有会话键没有正文）、写了 --to 或 --body 时不拆，行为与以前一致。
func TestTellLeadSplit(t *testing.T) {
	d := startFakeDaemon(t)
	cases := []struct {
		args []string
		want map[string]any
	}{
		{[]string{"tell", "claude:fb03", "看下", "--session", "claude:t1"}, map[string]any{"lead": "claude:fb03", "text": "看下"}},
		{[]string{"tell", "开发甲", "看", "下", "--session", "claude:t1"}, map[string]any{"lead": "开发甲", "text": "看 下"}},
		{[]string{"tell", "claude:fb03", "--session", "claude:t1"}, map[string]any{"text": "claude:fb03"}},
		{[]string{"tell", "claude:fb03", "看下", "--to", "pm", "--session", "claude:t1"}, map[string]any{"text": "claude:fb03 看下", "to": "pm"}},
		{[]string{"tell", "--body", "看下", "--session", "claude:t1"}, map[string]any{"text": "看下"}},
	}
	for _, c := range cases {
		if err := runTeam(c.args); err != nil {
			t.Fatalf("%v 出错：%v", c.args, err)
		}
		_, body := d.last(t)
		for k, v := range c.want {
			if body[k] != v {
				t.Fatalf("%v：%s = %v，应为 %v（%v）", c.args, k, body[k], v, body)
			}
		}
		if _, ok := c.want["lead"]; !ok {
			if _, has := body["lead"]; has {
				t.Fatalf("%v：不应带 lead（%v）", c.args, body)
			}
		}
	}
}
