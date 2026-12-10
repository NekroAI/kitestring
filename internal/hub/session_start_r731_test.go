package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

func TestToolVersionNotice(t *testing.T) {
	for _, tc := range []struct{ tool, ver, want string }{
		{protocol.ToolAgy, "", "读不到设备「nexus-mini」上的 Antigravity 版本（需要 1.5.15 或更高），可在「设置 → 设备」重新检测"},
		{protocol.ToolAgy, "1.4.2", "设备「nexus-mini」上的 Antigravity 版本过低（当前 1.4.2，需要 1.5.15 或更高）"},
		{protocol.ToolCodex, "0.0.9", "设备「nexus-mini」上的 Codex 版本过低（当前 0.0.9，需要 0.1.0 或更高）"},
	} {
		if got := toolVersionNotice("nexus-mini", tc.tool, tc.ver); got != tc.want {
			t.Fatalf("%s %q:\n got %q\nwant %q", tc.tool, tc.ver, got, tc.want)
		}
	}
}

// R-731：设备上报 agy 已安装但版本为空（检测时 --version 偶发失败）时，开启会话前先让设备重新检测一次；
// 重新检测读到版本就照常开启，仍读不到才报错，报错写明所需版本，不再出现「版本过低（）」。
func TestR731_StartSessionReprobesUnreadVersion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reprobed string // 重新检测上报的版本
		wantOK   bool
		wantErr  string
	}{
		{"reprobe_reads_version", "1.5.28", true, ""},
		{"still_unread", "", false, "读不到设备「nexus-mini」上的 Antigravity 版本（需要 1.5.15 或更高）"},
		{"too_old", "1.4.2", false, "设备「nexus-mini」上的 Antigravity 版本过低（当前 1.4.2，需要 1.5.15 或更高）"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newR627Env(t)
			dc, ch := attachTestConn(e, e.dev, protocol.CapAutoSession)
			now := time.Now().UTC()
			e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{
				{Tool: protocol.ToolAgy, Installed: true, AuthState: protocol.AuthUnknown, AuthSource: protocol.AuthSourceAuto, CheckedAt: now},
			}})

			probed := make(chan struct{}, 1)
			go func() {
				for env := range ch {
					switch env.Type {
					case protocol.MsgProbeTools:
						probed <- struct{}{}
						info := protocol.DeviceToolInfo{Tool: protocol.ToolAgy, Installed: true, Version: tc.reprobed, AuthState: protocol.AuthLoggedIn, AuthSource: protocol.AuthSourceAuto, CheckedAt: time.Now().UTC()}
						info.MinVersionOK = tc.reprobed == "1.5.28"
						e.h.handleDeviceMsg(e.ctx, dc, protocol.Envelope{Type: protocol.MsgDeviceTools, DeviceTools: []protocol.DeviceToolInfo{info}})
					case protocol.MsgStartSession:
						e.h.startDone(protocol.StartSessionResult{
							ReqID: env.StartSession.ReqID, OK: true, Tool: protocol.ToolAgy,
							SessionKey: "agy:r731-conv", ConversationID: "r731-conv", ActualCwd: "/Users/test/repo",
						})
						return
					}
				}
			}()

			resp, err := e.h.startSession(e.ctx, startSessionIn{
				Tool: protocol.ToolAgy, Device: e.dev.ID, Cwd: "/Users/test/repo", Role: "reviewer", ByUser: true,
			})
			select {
			case <-probed:
			default:
				t.Fatal("hub should ask the device to probe tools again when the version is unread")
			}
			if tc.wantOK {
				if err != nil || resp.SessionKey != "agy:r731-conv" {
					t.Fatalf("want started, got %+v / %v", resp, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error %q, got %v", tc.wantErr, err)
			}
			if strings.Contains(err.Error(), "（）") {
				t.Fatalf("error must not contain empty parentheses: %v", err)
			}
		})
	}
}
