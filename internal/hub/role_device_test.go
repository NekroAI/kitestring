package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-430：ks role（含 lite 与全部常驻身份）接入输出紧凑自报设备与系统；接手概览「当前在线」展示核心分发信息且不含次要长字段。
func TestRoleSelfDeviceAndOnlineSection(t *testing.T) {
	// 1. nameNote 空值与多场景纯函数校验
	for _, c := range []struct {
		name     string
		x        store.Session
		suffixed bool
		want     string
	}{
		{
			"完整设备与平台",
			store.Session{Name: "kitestring-agy", DeviceName: "nexus-mini", DevicePlatform: "darwin/arm64"},
			false,
			"[Kitestring] 本会话名「kitestring-agy」 · 设备 nexus-mini（darwin/arm64）；别的会话用 ks team tell --to kitestring-agy 给你发消息。\n",
		},
		{
			"仅设备名无平台",
			store.Session{Name: "win-dev", Note: "构建", DeviceName: "nexus-win"},
			false,
			"[Kitestring] 本会话名「win-dev」 · 设备 nexus-win，说明：构建；别的会话用 ks team tell --to win-dev 给你发消息。\n",
		},
		{
			"设备和平台均为空优雅省略",
			store.Session{Name: "solo"},
			false,
			"[Kitestring] 本会话名「solo」；别的会话用 ks team tell --to solo 给你发消息。\n",
		},
		{
			"无会话名但有设备信息仍自报",
			store.Session{DeviceName: "nexus-win", DevicePlatform: "windows/amd64"},
			false,
			"[Kitestring] 设备 nexus-win（windows/amd64）。\n",
		},
		{
			"全空返回空串",
			store.Session{},
			false,
			"",
		},
	} {
		if got := nameNote(c.x, c.suffixed); got != c.want {
			t.Errorf("%s: nameNote = %q，应为 %q", c.name, got, c.want)
		}
	}

	// 2. HTTP /api/agent/sessions/role：覆盖 lite 与常驻身份（pm / dev）及接手概览「当前在线」
	e := newShareEnv(t)
	devTok := NewDeviceToken()
	devMac, err := e.st.CreateDevice(e.ctx, "nexus-mini", HashToken(devTok))
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.SetDeviceOnline(e.ctx, devMac.ID, true, &protocol.Hello{Hostname: "Mini-Host-Hidden", Platform: "darwin/arm64", Version: "0.5.3"})
	devWin, err := e.st.CreateDevice(e.ctx, "nexus-win", "hw-role")
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.SetDeviceOnline(e.ctx, devWin.ID, false, &protocol.Hello{Hostname: "Win-Host-Hidden", Platform: "windows/amd64", Version: "0.5.2"})
	pid, err := e.st.ResolveProject(e.ctx, devMac.ID, "/repo/role-dev", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ts := func(tm time.Time) string { return tm.UTC().Format(time.RFC3339Nano) }
	keep := now.Add(90 * time.Minute)
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, model, cwd, branch, name, state, parked, context_tokens, context_max, started_at, last_active_at)
		VALUES('agy:self', 'agy', 'self', ?, ?, 'cli', 'gemini-4-neon-high', '/Users/secret/path/self', 'main', 'kitestring-agy', 'parked', 1, 118000, 1000000, ?, ?),
		      ('claude:peer', 'claude', 'peer', ?, ?, 'cli', 'claude-opus-5-5', 'C:\secret\path\peer', 'feat/win', '开发辅助-2', 'running', 0, 50000, 200000, ?, ?)`,
		devMac.ID, pid, ts(now), ts(now), devWin.ID, pid, ts(now), ts(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE sessions SET keep_online_until = ?, subagents = 1 WHERE key = 'claude:peer'`, ts(keep)); err != nil {
		t.Fatal(err)
	}
	// 已交班退场会话：不应出现在「当前在线」
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, project_id, client, name, state, retired_at, started_at, last_active_at)
		VALUES('claude:old-pm', 'claude', 'old-pm', ?, ?, 'cli', '旧主调度', 'waiting_reply', ?, ?, ?)`,
		devMac.ID, pid, ts(now), ts(now), ts(now)); err != nil {
		t.Fatal(err)
	}
	callRole := func(body any) string {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/agent/sessions/role", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+devTok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("POST /api/agent/sessions/role → %d：%s", resp.StatusCode, raw)
		}
		var out struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.Prompt
	}

	// 2a. lite 轻接入：自报行含设备与系统，且无多余接手概览段落
	litePrompt := callRole(map[string]any{"session_key": "agy:self", "role": "lite"})
	if !strings.Contains(litePrompt, "本会话名「kitestring-agy」 · 设备 nexus-mini（darwin/arm64）") {
		t.Fatalf("lite 接入输出应紧凑写明自身设备与系统：%s", litePrompt)
	}
	if strings.Contains(litePrompt, "### 当前在线") {
		t.Fatalf("lite 轻接入不应附带接手概览：%s", litePrompt)
	}

	// 2b. pm 接入：自报行含设备与系统，接手概览「当前在线」紧凑含 Harness/模型/设备架构/上下文/分支/负载，且不含次要字段与退场会话
	pmPrompt := callRole(map[string]any{"session_key": "agy:self", "role": "pm"})
	if !strings.Contains(pmPrompt, "本会话名「kitestring-agy」 · 设备 nexus-mini（darwin/arm64）") {
		t.Fatalf("pm 接入输出应紧凑写明自身设备与系统：%s", pmPrompt)
	}
	idx := strings.Index(pmPrompt, "### 当前在线")
	if idx < 0 {
		t.Fatalf("pm 接入输出缺少「当前在线」段落：%s", pmPrompt)
	}
	online := pmPrompt[idx:]
	if j := strings.Index(online[4:], "### "); j >= 0 {
		online = online[:j+4]
	}
	for _, want := range []string{
		"主调度 agy:self（你）「kitestring-agy」 · Antigravity 终端 · gemini-4-neon-high · nexus-mini (darwin/arm64) · 118k/1M · 分支 main · 待命",
		"无身份 claude:peer「开发辅助-2」 · Claude Code · claude-opus-5-5 · nexus-win (windows/amd64 · 设备离线) · 50k/200k · 分支 feat/win · 锁定至 " + keep.Local().Format("15:04") + " · 子任务 1 · 运行中",
	} {
		if !strings.Contains(online, want) {
			t.Errorf("当前在线缺少「%s」：\n%s", want, online)
		}
	}
	for _, forbidden := range []string{devMac.ID, devWin.ID, "Mini-Host-Hidden", "Win-Host-Hidden", "/Users/secret/path/self", `C:\secret\path\peer`, "0.5.3", "0.5.2", "claude:old-pm"} {
		if strings.Contains(online, forbidden) {
			t.Errorf("当前在线不应包含次要字段或退场会话「%s」：\n%s", forbidden, online)
		}
	}
}
