package relay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// agy 1.5.28 session/new 实测返回的可选模型（节选，R-731）。
var testAgyModels = acpSessionModels{
	Current: "gemini-4-neon-high",
	Available: []acpModel{
		{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon (High)"},
		{ID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon (XHigh)"},
		{ID: "gemini-4-neon-low", Name: "Gemini 4 Neon (Low)"},
		{ID: "gemini-4-carbon-medium", Name: "Gemini 4 Carbon (Medium)"},
		{ID: "gemini-4-carbon-high", Name: "Gemini 4 Carbon (High)"},
		{ID: "gemini-4-carbon-low", Name: "Gemini 4 Carbon (Low)"},
		{ID: "gemini-pro-orchestrator", Name: "Orchestrator (Carbon)"},
		{ID: "claude-opus-5-5-low", Name: "Claude Opus 5.5 (Low)"},
		{ID: "claude-opus-5-5-high", Name: "Claude Opus 5.5 (High)"},
	},
}

func TestResolveAgyModel(t *testing.T) {
	for _, tc := range []struct{ in, want, errHas string }{
		{"gemini-4-carbon-high", "gemini-4-carbon-high", ""},
		{"GEMINI-4-CARBON-LOW", "gemini-4-carbon-low", ""},
		{"Gemini 4 Carbon (Medium)", "gemini-4-carbon-medium", ""},
		{"carbon", "gemini-4-carbon-high", ""},          // 简写：多个候选，取与默认模型同档位（high）的
		{"gemini-4-carbon", "gemini-4-carbon-high", ""}, // agy 配置项里的系列名
		{"opus", "claude-opus-5-5-high", ""},
		{"orchestrator", "gemini-pro-orchestrator", ""},
		{"xhigh", "gemini-4-neon-xhigh", ""},
		{"neon", "gemini-4-neon-high", ""},
		{"gpt-5", "", "Antigravity 不支持模型「gpt-5」，可选：gemini-4-neon-high、"},
		{"low", "", "模型「low」对应多个，需写完整模型名：gemini-4-neon-low、gemini-4-carbon-low、claude-opus-5-5-low"},
	} {
		got, err := resolveAgyModel(tc.in, testAgyModels)
		if tc.errHas != "" {
			if err == nil || !strings.Contains(err.Error(), tc.errHas) {
				t.Fatalf("%q: want error containing %q, got %q / %v", tc.in, tc.errHas, got, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("%q: want %q, got %q / %v", tc.in, tc.want, got, err)
		}
	}
	// agy 没返回可选模型（旧版本）：原样交给 set_model
	if got, err := resolveAgyModel("whatever", acpSessionModels{}); err != nil || got != "whatever" {
		t.Fatalf("no model list: got %q / %v", got, err)
	}
}

// R-731：指定简写模型时按可选模型对到完整 ID 再 set_model；对不上时开启失败并列出可选值，不静默沿用默认模型。
func TestStartACP_ResolvesModelOrFails(t *testing.T) {
	ws := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	logPath := filepath.Join(ws, "ok.log")
	c, err := StartACP(ctx, StartACPOpts{
		Cwd: ws, Model: "carbon", Mode: "plan", ReadOnly: true,
		CmdFactory: fakeACPFactory(t, "KS_TEST_ACP_MODELS=1", "KS_TEST_ACP_LOG="+logPath),
	})
	if err != nil {
		t.Fatalf("StartACP carbon: %v", err)
	}
	if c.Model() != "gemini-4-carbon-high" {
		t.Fatalf("Model() = %q, want gemini-4-carbon-high", c.Model())
	}
	_ = c.Close()
	raw, _ := os.ReadFile(logPath)
	if !strings.Contains(string(raw), "set_model=gemini-4-carbon-high") {
		t.Fatalf("expected set_model with resolved ID, log:\n%s", raw)
	}

	logPath2 := filepath.Join(ws, "bad.log")
	_, err = StartACP(ctx, StartACPOpts{
		Cwd: ws, Model: "gpt-5", Mode: "plan", ReadOnly: true,
		CmdFactory: fakeACPFactory(t, "KS_TEST_ACP_MODELS=1", "KS_TEST_ACP_LOG="+logPath2),
	})
	if err == nil || !strings.Contains(err.Error(), "Antigravity 不支持模型「gpt-5」，可选：gemini-4-neon-high、gemini-4-neon-low、gemini-4-carbon-medium") {
		t.Fatalf("expected unknown-model error listing choices, got %v", err)
	}
	raw2, _ := os.ReadFile(logPath2)
	if strings.Contains(string(raw2), "set_model=") {
		t.Fatalf("unknown model must not reach set_model, log:\n%s", raw2)
	}

	// agy 没返回可选模型且 set_model 报错：新开的会话同样报错，不静默沿用默认模型
	_, err = StartACP(ctx, StartACPOpts{
		Cwd: ws, Model: "carbon", Mode: "plan", ReadOnly: true,
		CmdFactory: fakeACPFactory(t),
	})
	if err == nil || !strings.Contains(err.Error(), "无法切换到模型「carbon」") || !strings.Contains(err.Error(), "Unknown model ID: carbon") {
		t.Fatalf("expected set_model failure to surface, got %v", err)
	}
}
