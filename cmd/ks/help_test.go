package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func captureHelpStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

// R-440：验证 ks help 覆盖轻接入服务、完整身份按需手册与二级子页。
func TestRunHelpTopicsAndSubpages(t *testing.T) {
	// 无参数：包含轻接入服务清单与完整身份手册清单
	out, err := captureHelpStdout(t, func() error { return runHelp(nil) })
	if err != nil {
		t.Fatalf("runHelp(nil) error: %v", err)
	}
	for _, want := range []string{"ks help decision", "ks help evidence", "ks help blocks", "ks help req", "ks help relay", "ks help team", "ks help plan", "ks help away"} {
		if !strings.Contains(out, want) {
			t.Errorf("ks help 首页缺少 %q", want)
		}
	}

	// 一级主题及中文别称
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"evidence"}, "evidence_attach"},
		{[]string{"证据"}, "review_submit"},
		{[]string{"blocks"}, `"type":"checklist"`},
		{[]string{"req"}, "req_request_status"},
		{[]string{"relay"}, "ks relay --fresh"},
		{[]string{"换班"}, "ks relay defer"},
		{[]string{"team"}, "team_broadcast"},
		{[]string{"plan"}, "stage_submit"},
		{[]string{"away"}, "hard_check"},
		// 二级子页
		{[]string{"asset", "compose"}, "display.attach"},
		{[]string{"decision", "detail"}, "irreversible"},
		{[]string{"决策", "detail"}, "option_image_sets"},
		{[]string{"secret", "detail"}, "add_allowed"},
		{[]string{"wait", "detail"}, "R-447"},
	}
	for _, tc := range cases {
		got, err := captureHelpStdout(t, func() error { return runHelp(tc.args) })
		if err != nil {
			t.Errorf("runHelp(%v) failed: %v", tc.args, err)
			continue
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("runHelp(%v) 缺少 %q：\n%s", tc.args, tc.want, got)
		}
	}

	if _, err := captureHelpStdout(t, func() error { return runHelp([]string{"no-such-topic"}) }); err == nil {
		t.Fatal("未知主题应返回错误")
	}
}
