package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

// R-709：评审、顾问、开发三种身份在 agy 下的首句和模式；只读身份传 auto 时仍只读并提示（D-14212 第 2 点）。
func TestR709_AgyStartPromptModeAndNotice(t *testing.T) {
	e := newR627Env(t)
	dc, ch := attachTestConn(e, e.dev, protocol.CapAutoSession)
	now := time.Now().UTC()
	e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{
		Type: protocol.MsgDeviceTools,
		DeviceTools: []protocol.DeviceToolInfo{
			{Tool: protocol.ToolAgy, Installed: true, Version: "1.5.25", MinVersionOK: true, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
		},
	})
	pid, err := e.h.store.ResolveProject(e.ctx, e.dev.ID, "/Users/test/r709", &protocol.Git{Available: true, Root: "/Users/test/r709", Remote: "github.com/org/r709"})
	if err != nil {
		t.Fatal(err)
	}

	// 五个用例连开五个会话，放宽单台设备同时运行上限，免得后面的转成限时审批
	e.do(e.owner, "PUT", "/api/devices/"+e.dev.ID+"/tools", protocol.DeviceToolConfig{MaxConcurrent: 16}, nil, http.StatusOK)

	started := make(chan protocol.StartSessionReq, 1)
	go func() {
		n := 0
		for env := range ch {
			if env.Type == protocol.MsgStartSession && env.StartSession != nil {
				n++
				started <- *env.StartSession
				e.h.startDone(protocol.StartSessionResult{
					ReqID:          env.StartSession.ReqID,
					OK:             true,
					Tool:           protocol.ToolAgy,
					SessionKey:     "agy:r709-" + string(rune('a'+n)),
					ConversationID: "r709",
					ActualCwd:      "/Users/test/r709",
				})
			}
		}
	}()

	for _, tc := range []struct {
		name, role, mode string
		wantMode         string
		wantReadOnly     bool
		wantNotice       string // 空串表示不应有提示
	}{
		{"reviewer_auto", roles.Reviewer, "auto", "plan", true, "评审不改文件，已按计划模式开启，未采用「自动处理，越界时确认」。"},
		{"advisor_auto", roles.Advisor, "auto", "plan", true, "顾问不改文件，已按计划模式开启，未采用「自动处理，越界时确认」。"},
		{"reviewer_default_mode", roles.Reviewer, "", "plan", true, ""},
		{"reviewer_plan", roles.Reviewer, "plan", "plan", true, ""},
		{"dev_auto", roles.Dev, "auto", "auto", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out StartSessionResp
			body := map[string]any{"project_id": pid, "role": tc.role, "tool": "agy", "device": e.dev.Name, "cwd": "/Users/test/r709", "task": "看一下 R-709"}
			if tc.mode != "" {
				body["mode"] = tc.mode
			}
			e.do(e.owner, "POST", "/api/sessions/start", body, &out, http.StatusOK)
			var req protocol.StartSessionReq
			select {
			case req = <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("等不到下发的开会话请求")
			}
			if req.Mode != tc.wantMode || req.ReadOnly != tc.wantReadOnly {
				t.Fatalf("mode=%q readOnly=%v，期望 %q / %v", req.Mode, req.ReadOnly, tc.wantMode, tc.wantReadOnly)
			}
			first := strings.SplitN(req.Prompt, "\n", 2)[0]
			if !strings.Contains(first, "ks role "+tc.role) {
				t.Fatalf("首句应要求运行 ks role %s：%q", tc.role, first)
			}
			hasRO := strings.Contains(req.Prompt, "当前为只读模式")
			if hasRO != tc.wantReadOnly {
				t.Fatalf("只读说明出现=%v，期望 %v：%q", hasRO, tc.wantReadOnly, req.Prompt)
			}
			if tc.wantReadOnly && !strings.Contains(req.Prompt, "ks 命令（如 ks role、ks req）可以照常运行") {
				t.Fatalf("只读会话首轮应写明 ks 命令可以照常运行：%q", req.Prompt)
			}
			// R-715：读代码优先用 agy 自带工具
			if tc.wantReadOnly && !strings.Contains(req.Prompt, "读代码优先用 agy 自带的读文件和搜索工具") {
				t.Fatalf("只读会话首轮应提示优先用 agy 自带的读文件和搜索工具：%q", req.Prompt)
			}
			if out.ModeNotice != tc.wantNotice {
				t.Fatalf("mode_notice=%q，期望 %q", out.ModeNotice, tc.wantNotice)
			}
			if tc.wantNotice != "" && !strings.Contains(out.Message, tc.wantNotice) {
				t.Fatalf("message 应带上提示，CLI 才打印得出来：%q", out.Message)
			}
		})
	}
}

func TestR709_ReadOnlyModeNotice(t *testing.T) {
	for _, tc := range []struct{ role, mode, want string }{
		{roles.Reviewer, "auto", "评审不改文件，已按计划模式开启，未采用「自动处理，越界时确认」。"},
		{roles.Advisor, "accept_edits", "顾问不改文件，已按计划模式开启，未采用「自动接受编辑」。"},
		{roles.Reviewer, "default", "评审不改文件，已按计划模式开启，未采用「默认确认」。"},
		{roles.Reviewer, "PLAN", ""},
		{roles.Reviewer, " ", ""},
		{roles.Dev, "auto", ""},
		{roles.PM, "auto", ""},
	} {
		if got := readOnlyModeNotice(tc.role, tc.mode); got != tc.want {
			t.Errorf("readOnlyModeNotice(%q,%q)=%q，期望 %q", tc.role, tc.mode, got, tc.want)
		}
	}
}
