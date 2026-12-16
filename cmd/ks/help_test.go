package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// R-440：验证 ks help 覆盖轻接入服务、完整身份按需手册与二级子页。
func TestRunHelpTopicsAndSubpages(t *testing.T) {
	// 无参数：包含轻接入服务清单与完整身份手册清单
	out, err := captureStdout(t, func() error { return runHelp(nil) })
	if err != nil {
		t.Fatalf("runHelp(nil) error: %v", err)
	}
	for _, want := range []string{"--active", "--view status|work", "ks help decision", "ks help evidence", "ks help blocks", "ks help req", "ks help handoff", "ks help team", "ks help plan", "ks help away"} {
		if !strings.Contains(out, want) {
			t.Errorf("ks help 首页缺少 %q", want)
		}
	}
	for _, banned := range []string{"换班", "ks relay"} {
		if strings.Contains(out, banned) {
			t.Errorf("ks help 首页不应包含 %q", banned)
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
		{[]string{"req"}, "ks req list"},
		{[]string{"handoff"}, "handoff_write"},
		{[]string{"交接"}, "ks session start"},
		{[]string{"team"}, "team_broadcast"},
		{[]string{"plan"}, "ks plan list"},
		{[]string{"away"}, "hard_check"},
		// 二级子页
		{[]string{"asset", "compose"}, "display.attach"},
		{[]string{"decision", "detail"}, "irreversible"},
		{[]string{"决策", "detail"}, "option_image_sets"},
		{[]string{"secret", "detail"}, "add_allowed"},
		{[]string{"wait", "detail"}, "R-447"},
	}
	for _, tc := range cases {
		got, err := captureStdout(t, func() error { return runHelp(tc.args) })
		if err != nil {
			t.Errorf("runHelp(%v) failed: %v", tc.args, err)
			continue
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("runHelp(%v) 缺少 %q：\n%s", tc.args, tc.want, got)
		}
		for _, banned := range []string{"换班", "ks relay"} {
			if strings.Contains(got, banned) {
				t.Errorf("runHelp(%v) 不应包含 %q：\n%s", tc.args, banned, got)
			}
		}
	}

	for _, removed := range []string{"relay", "换班"} {
		if _, err := captureStdout(t, func() error { return runHelp([]string{removed}) }); err == nil {
			t.Errorf("已删除主题 %q 应返回错误", removed)
		}
	}

	if _, err := captureStdout(t, func() error { return runHelp([]string{"no-such-topic"}) }); err == nil {
		t.Fatal("未知主题应返回错误")
	}
}

// R-455：验证大输出（>64 KB）写入 stdout 时并发读取不阻塞且内容完整无损。
func TestCaptureStdoutLargeOutput(t *testing.T) {
	const size = 128 * 1024
	payload := strings.Repeat("0123456789abcdef", size/16)
	out, err := captureStdout(t, func() error {
		_, err := fmt.Print(payload)
		return err
	})
	if err != nil {
		t.Fatalf("captureStdout failed: %v", err)
	}
	if len(out) != size {
		t.Fatalf("output length = %d, want %d", len(out), size)
	}
	if out != payload {
		t.Fatal("captured output content mismatch")
	}
}

// R-455：验证 fn 返回错误或 panic 时都能恢复 os.Stdout。
func TestCaptureStdoutRestoresOnErrorAndPanic(t *testing.T) {
	orig := os.Stdout
	wantErr := errors.New("boom")

	out, err := captureStdout(t, func() error {
		fmt.Print("partial")
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
	if out != "partial" {
		t.Fatalf("out = %q, want %q", out, "partial")
	}
	if os.Stdout != orig {
		t.Fatal("os.Stdout was not restored after error")
	}

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_, _ = captureStdout(t, func() error {
			fmt.Print("before-panic")
			panic("boom-panic")
		})
	}()
	if os.Stdout != orig {
		t.Fatal("os.Stdout was not restored after panic")
	}
}
