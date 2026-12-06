package daemon

import (
	"testing"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestDetectTerminal(t *testing.T) {
	origTmux := tmuxWindowFn
	origEnv := termEnvFn
	t.Cleanup(func() {
		tmuxWindowFn = origTmux
		termEnvFn = origEnv
	})

	tmuxWindowFn = func(socket, pane string) string {
		if socket == "/tmp/tmux-501/default" && pane == "%12" {
			return "main:agy-pm"
		}
		return ""
	}
	termEnvFn = func(pid int, keys ...string) map[string]string {
		if pid == 4242 {
			return map[string]string{"TERM_PROGRAM": "ghostty"}
		}
		return nil
	}

	// 1. tmux 窗口优先
	got := detectTerminal(protocol.HookRequest{
		Tool: protocol.ToolAgy,
		Env: map[string]string{
			"TMUX":         "/tmp/tmux-501/default,1234,0",
			"TMUX_PANE":    "%12",
			"TERM_PROGRAM": "iTerm.app",
		},
	}, "")
	if got != "tmux main:agy-pm" {
		t.Fatalf("tmux 窗口名应为 tmux main:agy-pm，实际 %q", got)
	}

	// 2. TERM_PROGRAM 映射为友好名称
	for raw, want := range map[string]string{
		"Apple_Terminal": "Terminal",
		"iTerm.app":      "iTerm2",
		"ghostty":        "Ghostty",
		"WezTerm":        "WezTerm",
		"WarpTerminal":   "Warp",
		"vscode":         "VS Code",
		"Alacritty":      "Alacritty",
	} {
		got := detectTerminal(protocol.HookRequest{
			Tool: protocol.ToolAgy,
			Env:  map[string]string{"TERM_PROGRAM": raw},
		}, "")
		if got != want {
			t.Fatalf("TERM_PROGRAM=%q -> %q，期望 %q", raw, got, want)
		}
	}

	// 3. req.Env 无终端变量时回退读进程环境；带 TERM_PROGRAM 但缺 TMUX 时也会回退读进程 TMUX
	got = detectTerminal(protocol.HookRequest{Tool: protocol.ToolAgy, Env: map[string]string{}}, "4242@Sun Dec 6 17:00:00 2026")
	if got != "Ghostty" {
		t.Fatalf("进程回退应得到 Ghostty，实际 %q", got)
	}
	termEnvFn = func(pid int, keys ...string) map[string]string {
		if pid == 4243 {
			return map[string]string{"TMUX": "/tmp/tmux-501/default,1234,0", "TMUX_PANE": "%12"}
		}
		return nil
	}
	got = detectTerminal(protocol.HookRequest{Tool: protocol.ToolAgy, Env: map[string]string{"TERM_PROGRAM": "tmux"}}, "4243@Sun Dec 6 17:00:00 2026")
	if got != "tmux main:agy-pm" {
		t.Fatalf("TERM_PROGRAM=tmux 缺 TMUX 时回退进程环境应得到 tmux main:agy-pm，实际 %q", got)
	}
}

func TestBuildEventCapturesTerminal(t *testing.T) {
	origTmux := tmuxWindowFn
	t.Cleanup(func() { tmuxWindowFn = origTmux })
	tmuxWindowFn = func(socket, pane string) string { return "work:rollcall" }

	d := newAgyDaemon(t, t.TempDir())
	defer d.q.close()
	ev, ok := d.buildEvent(protocol.HookRequest{
		Tool:  protocol.ToolAgy,
		Event: "SessionStart",
		Payload: map[string]any{
			"conversationId": "conv-term-1",
			"cwd":            "/tmp/demo",
		},
		Env: map[string]string{
			"TMUX":      "/tmp/tmux-501/default,99,0",
			"TMUX_PANE": "%7",
		},
	})
	if !ok {
		t.Fatal("buildEvent 应返回 ok")
	}
	if ev.Terminal != "tmux work:rollcall" {
		t.Fatalf("Event.Terminal = %q，期望 tmux work:rollcall", ev.Terminal)
	}

	// 后续事件即使没带 env，也沿用会话缓存的终端窗口名
	ev2, ok2 := d.buildEvent(protocol.HookRequest{
		Tool:  protocol.ToolAgy,
		Event: "PreToolUse",
		Payload: map[string]any{
			"conversationId": "conv-term-1",
			"toolCall": map[string]any{
				"id":   "tc-1",
				"name": "run_command",
				"args": map[string]any{"CommandLine": "tools/check/merge.sh"},
			},
		},
		Env: map[string]string{},
	})
	if !ok2 || ev2.Terminal != "tmux work:rollcall" {
		t.Fatalf("后续事件应沿用缓存终端名，实际 ok=%v terminal=%q", ok2, ev2.Terminal)
	}
}
