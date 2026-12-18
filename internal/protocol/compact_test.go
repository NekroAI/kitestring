package protocol

import (
	"strings"
	"testing"
)

func TestValidateCompactFields(t *testing.T) {
	focus, files, nextStep, err := ValidateCompactFields(
		"  已完成 R-904 观测修复  ",
		[]string{" internal/daemon/agy.go ", "./internal/hub/compact.go", "internal/daemon/agy.go", ""},
		"  核对恢复消息去重 ",
	)
	if err != nil {
		t.Fatalf("合法输入不应报错：%v", err)
	}
	if focus != "已完成 R-904 观测修复" {
		t.Fatalf("focus=%q", focus)
	}
	if len(files) != 2 || files[0] != "internal/daemon/agy.go" || files[1] != "internal/hub/compact.go" {
		t.Fatalf("files=%v", files)
	}
	if nextStep != "核对恢复消息去重" {
		t.Fatalf("nextStep=%q", nextStep)
	}

	// 原则第 13 条：超限必须拒收，不得静默截断。
	if _, _, _, err := ValidateCompactFields(strings.Repeat("字", CompactFocusMaxRunes+1), nil, ""); err == nil {
		t.Fatal("focus 超 300 字应报错")
	}
	if _, _, _, err := ValidateCompactFields("", nil, strings.Repeat("a", CompactNextStepMaxRunes+1)); err == nil {
		t.Fatal("next_step 超 300 字应报错")
	}
	tooMany := make([]string, CompactKeepFilesMax+1)
	for i := range tooMany {
		tooMany[i] = "a.go"
	}
	if _, _, _, err := ValidateCompactFields("", tooMany, ""); err == nil {
		t.Fatal("keep_files 超 10 条应报错")
	}
	if _, _, _, err := ValidateCompactFields("", []string{strings.Repeat("a", CompactKeepFileMaxRunes+1)}, ""); err == nil {
		t.Fatal("keep_files 单条超 200 字应报错")
	}
	for _, bad := range []string{"/etc/passwd", "~/.kitestring/hub.db", "../outside.txt", "a/../../b", "C:\\Windows\\win.ini", "a\nb.go"} {
		if _, _, _, err := ValidateCompactFields("", []string{bad}, ""); err == nil {
			t.Fatalf("非法路径 %q 应被拒绝", bad)
		}
	}
}

func TestEffectiveToolAutoCompactEnabled(t *testing.T) {
	yes := true
	no := false

	// 默认关闭，即使自动开会话（AutoEnabled）默认或显式打开也绝不视作压缩许可。
	if EffectiveToolAutoCompactEnabled(ToolAgy, nil) {
		t.Fatal("nil 配置下 agy 压缩授权必须默认关闭")
	}
	cfgOnlyAutoStart := &DeviceToolConfig{
		Tools: map[string]ToolUserConfig{
			ToolAgy: {AutoEnabled: &yes},
		},
	}
	if EffectiveToolAutoCompactEnabled(ToolAgy, cfgOnlyAutoStart) {
		t.Fatal("仅开启自动开会话（AutoEnabled=true）不能开启自动压缩")
	}

	cfgCompactOn := &DeviceToolConfig{
		Tools: map[string]ToolUserConfig{
			ToolAgy:    {AutoCompactEnabled: &yes},
			ToolCodex:  {AutoCompactEnabled: &yes},
			ToolClaude: {AutoCompactEnabled: &yes},
		},
	}
	if !EffectiveToolAutoCompactEnabled(ToolAgy, cfgCompactOn) {
		t.Fatal("显式开启 agy AutoCompactEnabled 后应返回 true")
	}
	if EffectiveToolAutoCompactEnabled(ToolCodex, cfgCompactOn) {
		t.Fatal("第一期非 agy 工具（codex）即使配置了也不应放行")
	}
	if EffectiveToolAutoCompactEnabled(ToolClaude, cfgCompactOn) {
		t.Fatal("第一期非 agy 工具（claude）即使配置了也不应放行")
	}

	cfgCompactOff := &DeviceToolConfig{
		Tools: map[string]ToolUserConfig{
			ToolAgy: {AutoEnabled: &yes, AutoCompactEnabled: &no},
		},
	}
	if EffectiveToolAutoCompactEnabled(ToolAgy, cfgCompactOff) {
		t.Fatal("显式关闭 AutoCompactEnabled 后应返回 false")
	}
}
