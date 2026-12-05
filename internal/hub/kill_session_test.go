package hub

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestFillSessionKillInfoAndBgCount(t *testing.T) {
	connOK := &deviceConn{helloSeen: true, caps: map[string]bool{protocol.CapKillSession: true}}
	connOld := &deviceConn{helloSeen: true, caps: map[string]bool{}}

	// 1. Claude Code + 2 个运行中后台任务（其中 1 个 ks wait 不算）+ 1 个已脱离进程 + 1 个重叠 PID（去重）
	s := store.Session{
		Key:            "claude:s1",
		Tool:           protocol.ToolClaude,
		Client:         "cli",
		DeviceID:       "d1",
		DevicePlatform: "darwin/arm64",
		State:          store.StateRunning,
		Instance:       "1000@Thu Dec 4 10:00:00 2026",
		PrevInstance:   "900@Thu Dec 4 09:00:00 2026",
		Tasks: []store.BgTask{
			{ID: "sh-2001", Kind: "shell", Label: "pnpm dev"},
			{ID: "sh-2002", Kind: "shell", Label: "ks wait --timeout 2h"},
			{ID: "ag-1", Kind: "agent", Label: "子任务"},
		},
	}
	orphans := []protocol.OrphanProc{
		{ID: "2001@t", Pid: 2001, SessionKey: "claude:s1", Cmd: "pnpm dev"},          // 与 sh-2001 去重
		{ID: "2003@t", Pid: 2003, SessionKey: "claude:s1", Cmd: "python3 -m http"},   // 独立已脱离任务
		{ID: "2004@t", Pid: 2004, SessionKey: "claude:other", Cmd: "other session"}, // 其他会话不算
	}
	fillSessionKillInfo(&s, connOK, map[string]int{}, orphans)
	if !s.RemoteKill || !s.RemoteKillTerm || s.TerminalCount != 2 || s.RemoteKillBgCount != 2 {
		t.Fatalf("Claude 会话远程结束能力与后台任务计数不对：%+v", s)
	}

	// 2. agy 命令行支持，agy 桌面版 / app / ide 不支持
	agyCLI := store.Session{Key: "agy:c1", Tool: protocol.ToolAgy, Client: "cli", DeviceID: "d1", DevicePlatform: "darwin/arm64", State: store.StateRunning, Instance: "100@t"}
	fillSessionKillInfo(&agyCLI, connOK, map[string]int{}, nil)
	if !agyCLI.RemoteKill {
		t.Fatalf("agy 命令行应支持远程结束：%+v", agyCLI)
	}
	agyApp := store.Session{Key: "agy:c2", Tool: protocol.ToolAgy, Client: "app", DeviceID: "d1", DevicePlatform: "darwin/arm64", State: store.StateRunning, Instance: "101@t"}
	fillSessionKillInfo(&agyApp, connOK, map[string]int{}, nil)
	if agyApp.RemoteKill || agyApp.RemoteKillReason != "该会话不支持远程结束" {
		t.Fatalf("agy 桌面版应不支持远程结束：%+v", agyApp)
	}

	// 3. Windows 平台 RemoteKillTerm=false；设备离线 / 旧 daemon / 共享进程实例均不可结束
	win := store.Session{Key: "codex:w1", Tool: protocol.ToolCodex, Client: "cli", DeviceID: "d2", DevicePlatform: "windows/amd64", State: store.StateRunning, Instance: "500@t"}
	fillSessionKillInfo(&win, connOK, map[string]int{}, nil)
	if !win.RemoteKill || win.RemoteKillTerm {
		t.Fatalf("Windows 应支持结束进程但不支持关终端：%+v", win)
	}
	fillSessionKillInfo(&win, nil, map[string]int{}, nil)
	if win.RemoteKill || win.RemoteKillReason != "设备离线" {
		t.Fatalf("设备离线应写明设备离线：%+v", win)
	}
	fillSessionKillInfo(&win, connOld, map[string]int{}, nil)
	if win.RemoteKill || win.RemoteKillReason == "" {
		t.Fatalf("旧版 daemon 无 CapKillSession 时应不可结束：%+v", win)
	}
	fillSessionKillInfo(&win, connOK, map[string]int{"d2|500@t": 2}, nil)
	if win.RemoteKill || win.RemoteKillReason != sharedProcessKillReason {
		t.Fatalf("共享进程实例应拒绝远程结束：%+v", win)
	}
}

func TestKillSessionAPIImmediateAndGraceful(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev, err := e.st.CreateDevice(ctx, "dev-r592", "hash-r592")
	if err != nil {
		t.Fatal(err)
	}
	projID, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r592", nil)
	if err != nil {
		t.Fatal(err)
	}

	// 模拟已连接的设备 WS（带 CapKillSession）
	sent := make(chan protocol.Envelope, 8)
	dc := &deviceConn{
		dev:       dev,
		out:       sent,
		helloSeen: true,
		caps:      map[string]bool{protocol.CapKillSession: true},
	}
	e.h.mu.Lock()
	e.h.conns[dev.ID] = dc
	e.h.mu.Unlock()

	now := time.Now().UTC()
	// 创建常驻开发会话（含主终端 + 旧终端 + 1 个后台任务）
	key := protocol.SessionKey(protocol.ToolClaude, "kill-imm-1")
	if err := e.st.SaveSession(ctx, store.Session{
		Key:          key,
		Tool:         protocol.ToolClaude,
		SessionID:    "kill-imm-1",
		DeviceID:     dev.ID,
		ProjectID:    projID,
		Client:       "cli",
		State:        store.StateRunning,
		Role:         roles.Dev,
		Instance:     "4000@Thu Dec 4 10:00:00 2026",
		PrevInstance: "3999@Thu Dec 4 09:00:00 2026",
		Tasks:        []store.BgTask{{ID: "sh-4010", Kind: "shell", Label: "pnpm dev", StartedAt: now}},
		StartedAt:    now,
		LastActiveAt: now,
		StateSince:   now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SetRole(ctx, key, roles.Dev); err != nil {
		t.Fatal(err)
	}

	// 异步模拟 daemon 收到 MsgKillSession 并回传成功
	gotReq := make(chan protocol.KillSession, 1)
	go func() {
		for env := range sent {
			if env.Type == protocol.MsgKillSession && env.KillSession != nil {
				gotReq <- *env.KillSession
				e.h.killDone(protocol.KillResult{
					ReqID:          env.KillSession.ReqID,
					Result:         protocol.StopExited,
					Signal:         "SIGTERM",
					Terminal:       protocol.TermClosed,
					TerminalDetail: "已关闭对应 tmux 窗格",
					BgTotal:        1,
					BgKilled:       1,
					BgDetail:       "已同时结束 1 个后台任务",
				})
				return
			}
		}
	}()

	var out struct {
		Result         string `json:"result"`
		Message        string `json:"message"`
		Terminal       string `json:"terminal"`
		TerminalDetail string `json:"terminal_detail"`
		BgTotal        int    `json:"bg_total"`
		BgKilled       int    `json:"bg_killed"`
		BgDetail       string `json:"bg_detail"`
	}
	e.do(e.owner, "POST", "/api/sessions/"+key+"/kill", map[string]any{
		"mode":           "immediate",
		"close_terminal": true,
		"kill_bg_tasks":  true,
	}, &out, 200)

	if out.Result != protocol.StopExited || out.Terminal != protocol.TermClosed || out.BgTotal != 1 || out.BgKilled != 1 {
		t.Fatalf("立即结束返回不对：%+v", out)
	}
	req := <-gotReq
	if len(req.Targets) != 2 || !req.CloseTerminal || !req.KillBgTasks {
		t.Fatalf("发给 daemon 的 KillSession 载荷不对：%+v", req)
	}
	after, err := e.st.GetSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != store.StateEnded || after.OfflineAt == nil {
		t.Fatalf("常驻开发会话结束后应标为已结束并记为已下线：state=%s offline=%v", after.State, after.OfflineAt)
	}

	// 测试「收尾后结束」：先返回 draining 并持久化 kill_after_stop / kill_close_terminal / kill_bg_tasks
	key2 := protocol.SessionKey(protocol.ToolCodex, "kill-grace-1")
	if err := e.st.SaveSession(ctx, store.Session{
		Key:          key2,
		Tool:         protocol.ToolCodex,
		SessionID:    "kill-grace-1",
		DeviceID:     dev.ID,
		ProjectID:    projID,
		Client:       "cli",
		State:        store.StateRunning,
		Role:         roles.Dev,
		Instance:     "5000@Thu Dec 4 10:00:00 2026",
		StartedAt:    now,
		LastActiveAt: now,
		StateSince:   now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SetRole(ctx, key2, roles.Dev); err != nil {
		t.Fatal(err)
	}

	var drainOut map[string]any
	e.do(e.owner, "POST", "/api/sessions/"+key2+"/kill", map[string]any{
		"mode":           "graceful",
		"close_terminal": true,
		"kill_bg_tasks":  true,
	}, &drainOut, 200)
	if drainOut["result"] != "draining" {
		b, _ := json.Marshal(drainOut)
		t.Fatalf("收尾后结束运行中会话应返回 draining：%s", b)
	}
	mid, err := e.st.GetSession(ctx, key2)
	if err != nil {
		t.Fatal(err)
	}
	if !mid.KillAfterStop || !mid.KillCloseTerminal || !mid.KillBgTasks || mid.StoppedAt == nil {
		t.Fatalf("收尾后结束应记录待结束标记与停下状态：%+v", mid)
	}
}
