package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/daemon"
	"github.com/NekroAI/kitestring/internal/store"
)

type waitCheckOut struct {
	Retired  bool   `json:"retired"`
	Offline  bool   `json:"offline"`
	Hint     string `json:"hint"`
	MaxWait  string `json:"max_wait"`
	IdleLeft string `json:"idle_left"`
}

// R-272：ks wait 单次等待不超过 55 分钟（项目设置可调）；常驻会话连续空等累计超过项目设置的时长后，
// 超时醒来时收到写交接下线的指示、记为下线（Stop 不再拦、ks wait 直接返回）；有要动手的事或用户发消息时空等重新计时；
// 下线后点名给它的消息照常入队，新会话接任时拿到交接、接手概览和积压的消息。
func TestIdleOffline(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()
	ev := func(sid, name string, extra map[string]any) string {
		p := map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": name}
		for k, v := range extra {
			p[k] = v
		}
		return hook(t, "claude", p)
	}
	for _, sid := range []string{"io-pm", "io-aide", "io-new"} {
		ev(sid, "UserPromptSubmit", map[string]any{"prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:io-new").ProjectID != "" })
	for _, kr := range [][2]string{{"claude:io-pm", "pm"}, {"claude:io-aide", "aide"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	pid := e.session("claude:io-pm").ProjectID
	check := func(after bool) waitCheckOut {
		t.Helper()
		q := "/wait/check?session_key=claude:io-pm"
		if after {
			q += "&after=timeout"
		}
		var out waitCheckOut
		if err := c.Do(ctx, "GET", q, nil, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. 单次等待上限（R-419）：默认 Claude 55 分钟；daemon 放行合法长超时（如 3h），超过 Claude 允许上限（12h）才截断；全局设置可调
	if out := check(false); out.MaxWait != "55m0s" || out.IdleLeft != "4h0m0s" {
		t.Fatalf("默认单次等待应为 55 分钟、离下线 4 小时：%+v", out)
	}
	long := make(chan daemon.WaitResult, 1)
	go func() {
		var res daemon.WaitResult
		_ = c.Do(ctx, "GET", "/wait?session_key=claude:io-pm&timeout=15h", nil, &res)
		long <- res
	}()
	e.waitFor("挂起等待", func() bool { return e.session("claude:io-pm").Parked })
	if u := e.session("claude:io-pm").ParkedUntil; u == nil || time.Until(*u) > 721*time.Minute || time.Until(*u) < 715*time.Minute {
		t.Fatalf("Claude --timeout 15h 应被截到允许上限 12 小时：%v", u)
	}
	x := e.session("claude:io-pm")
	if x.IdleWaitSince == nil {
		t.Fatal("挂上 ks wait 应记下空等起点")
	}
	p, err := e.store.GetProject(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	// 全局设置修改 Claude 单次待命时长为 30 分钟
	e.call("PUT", "/api/settings", map[string]any{
		"public_url":       "",
		"ai":               map[string]any{},
		"summary_base_url": "",
		"summary_model":    "",
		"notify_default":   map[string]any{},
		"wait_max_by_tool": map[string]int{"claude": 30},
	}, nil)
	// 项目设置仅空等下线生效，旧 wait_max_minutes 字段传了不报错也不覆盖全局设置
	e.call("PUT", "/api/projects/"+pid, map[string]any{"name": p.Name, "doc_root": p.DocRoot, "wait_max_minutes": 15, "idle_offline_minutes": 120}, nil)
	if out := check(false); out.MaxWait != "30m0s" {
		t.Fatalf("全局设成 30 分钟后单次等待应为 30 分钟：%+v", out)
	}

	// 2. 有要动手的事（主助理发来团队消息）：等待被叫醒，空等起点清除
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{"session_key": "claude:io-aide", "to": "pm", "text": "R-1 先做哪个？"}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-long:
		if res.Reason != "delivered" {
			t.Fatalf("应被团队消息叫醒：%+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("团队消息没有叫醒主调度")
	}
	e.waitFor("叫醒后空等重新计时", func() bool { return e.session("claude:io-pm").IdleWaitSince == nil })

	// 3. 用户在终端发消息也重新计时
	short := func() {
		t.Helper()
		var res daemon.WaitResult
		if err := c.Do(ctx, "GET", "/wait?session_key=claude:io-pm&timeout=300ms", nil, &res); err != nil || res.Reason != "timeout" {
			t.Fatalf("短等待应超时：%+v %v", res, err)
		}
		flushed()
	}
	short()
	e.waitFor("超时续等时仍在累计", func() bool { return e.session("claude:io-pm").IdleWaitSince != nil })
	ev("io-pm", "UserPromptSubmit", map[string]any{"prompt": "看看进度", "prompt_id": "p1"})
	e.waitFor("用户发消息后空等重新计时", func() bool { return e.session("claude:io-pm").IdleWaitSince == nil })
	// 后台任务通知（自动消息，例如 ks wait 自己超时）不算
	short()
	ev("io-pm", "UserPromptSubmit", map[string]any{"prompt": "<task-notification>ks wait 结束</task-notification>", "prompt_id": "p2"})
	if e.session("claude:io-pm").IdleWaitSince == nil {
		t.Fatal("自动消息不应打断空等")
	}

	// 4. 没到点：超时复查不下线，照常续等
	if out := check(true); out.Offline {
		t.Fatalf("空等没到点不应下线：%+v", out)
	}
	if err := e.store.ResetIdleWait(ctx, "claude:io-pm", time.Now().Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if out := check(false); !strings.HasPrefix(out.IdleLeft, "1h29m") && !strings.HasPrefix(out.IdleLeft, "1h30m") {
		t.Fatalf("应按累计空等算出离下线还剩多久：%+v", out)
	}
	// 下线前 Stop 照常拦（常驻会话没挂 ks wait）
	if !strings.Contains(ev("io-pm", "Stop", nil), "block") {
		t.Fatal("下线前没挂 ks wait 结束应被拦")
	}

	// 5. 空等累计到 2 小时（项目设置）：超时复查记为下线，给出写交接下线的指示
	if err := e.store.ResetIdleWait(ctx, "claude:io-pm", time.Now().Add(-2*time.Hour-time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := check(true)
	if !out.Offline || !out.Retired || !strings.Contains(out.Hint, "handoff_write") || !strings.Contains(out.Hint, "不要再运行 ks wait") || !strings.Contains(out.Hint, "ks takeover pm") {
		t.Fatalf("空等到点应下线并给出写交接的指示：%+v", out)
	}
	if x := e.session("claude:io-pm"); x.OfflineAt == nil || x.Role != "pm" {
		t.Fatalf("应记为下线、身份保留：%+v", x)
	}
	// 下线后：ks wait 直接返回；Stop 不再拦，结束这一轮记为空闲而不是等你回复
	if out := check(false); !out.Retired || !strings.Contains(out.Hint, "还没写交接") {
		t.Fatalf("下线后 ks wait 应直接返回并提醒写交接：%+v", out)
	}
	e.waitFor("Stop 不再拦", func() bool { return !strings.Contains(ev("io-pm", "Stop", nil), "block") })
	if st := e.session("claude:io-pm").State; st != store.StateIdle {
		t.Fatalf("下线后结束本轮应记为空闲：%s", st)
	}
	// 主助理收到一条只告知
	e.waitFor("主助理收到下线通知", func() bool {
		for _, d := range tellsTo(e, "claude:io-aide") {
			if d.FYI && strings.Contains(d.Answer, "交接后下线") {
				return true
			}
		}
		return false
	})
	// 写交接
	if err := c.Do(ctx, "POST", "/agent/handoff", map[string]any{"session_key": "claude:io-pm", "doing": "R-9 做到联调，分支 io-line", "caveats": "别停 5199"}, nil); err != nil {
		t.Fatal(err)
	}
	if out := check(false); !out.Retired || !strings.Contains(out.Hint, "你已交接下线") {
		t.Fatalf("写完交接后 ks wait 应直接返回：%+v", out)
	}

	// 6. 下线后点名给主调度的消息照常入队（送达状态写明已下线、接任时转给新会话）；终端关掉后仍然入队
	ev("io-pm", "SessionEnd", nil)
	e.waitFor("旧会话结束", func() bool { return e.session("claude:io-pm").State == store.StateEnded })
	var told struct {
		Delivered  bool   `json:"delivered"`
		To         string `json:"to"`
		Message    string `json:"message"`
		Recipients []struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"recipients"`
	}
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{"session_key": "claude:io-aide", "to": "pm", "text": "R-9 用户说先别合"}, &told); err != nil {
		t.Fatal(err)
	}
	if !told.Delivered || told.To != "claude:io-pm" || len(told.Recipients) != 1 || !strings.Contains(told.Recipients[0].Reason, "已下线") {
		t.Fatalf("下线后点名消息应照常入队：%+v", told)
	}
	// 会话面板 / 工作台：会话带 offline_at
	var detail struct {
		Session  store.Session   `json:"session"`
		Handoffs []store.Handoff `json:"handoffs"`
	}
	e.call("GET", "/api/sessions/claude:io-pm", nil, &detail)
	if detail.Session.OfflineAt == nil || len(detail.Handoffs) != 1 || detail.Handoffs[0].Status != store.HandoffWritten {
		t.Fatalf("会话详情应带下线时间和写好的交接：%+v %+v", detail.Session.OfflineAt, detail.Handoffs)
	}

	// 7. 新会话接任：交接、接手概览、积压消息都交给它；旧会话卸任、下线标记清除
	var role struct {
		Prompt  string   `json:"prompt"`
		Demoted []string `json:"demoted"`
		Handoff bool     `json:"handoff"`
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:io-new", "role": "pm"}, &role); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## 交接", "R-9 做到联调", "别停 5199", "接手概览", "积压的 1 条"} {
		if !strings.Contains(role.Prompt, want) {
			t.Fatalf("接任提示词应含 %q：%s", want, role.Prompt)
		}
	}
	if !role.Handoff || len(role.Demoted) != 1 || role.Demoted[0] != "claude:io-pm" {
		t.Fatalf("应接任下线的主调度：%+v", role)
	}
	if old := e.session("claude:io-pm"); old.Role != "" || old.RetiredAt == nil || old.OfflineAt != nil {
		t.Fatalf("旧会话应卸任、下线标记清除：role=%q retired=%v offline=%v", old.Role, old.RetiredAt, old.OfflineAt)
	}
	got := false
	for _, d := range tellsTo(e, "claude:io-new") {
		got = got || strings.Contains(d.Answer, "用户说先别合")
	}
	if !got {
		t.Fatal("积压的消息应转给新会话")
	}
	// 新会话第一次挂 ks wait 就收到积压的消息
	var res daemon.WaitResult
	if err := c.Do(ctx, "GET", "/wait?session_key=claude:io-new&timeout=5s", nil, &res); err != nil || res.Reason != "delivered" || !strings.Contains(res.Text, "用户说先别合") {
		t.Fatalf("新会话应收到积压的消息：%+v %v", res, err)
	}
}

// R-272：主助理接手概览列出别的会话提的、还没答的决策（主助理订阅 decision 是为了查冲突，上一任下线期间新提的会漏查）。
func TestAideOverviewOtherDecisions(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()
	for _, sid := range []string{"ov-dev", "ov-aide"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:ov-aide").ProjectID != "" })
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:ov-dev", "role": "dev"}, nil); err != nil {
		t.Fatal(err)
	}
	var d store.Decision
	if err := c.Do(ctx, "POST", "/agent/decisions", map[string]any{"session_key": "claude:ov-dev", "question": "导出用逗号还是分号", "requirement": "none"}, &d); err != nil {
		t.Fatal(err)
	}
	var role struct {
		Prompt string `json:"prompt"`
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "claude:ov-aide", "role": "aide"}, &role); err != nil {
		t.Fatal(err)
	}
	i := strings.Index(role.Prompt, "别的会话提的、还没答的决策")
	if i < 0 || !strings.Contains(role.Prompt[i:], d.Code) || !strings.Contains(role.Prompt[i:], "Dev") {
		t.Fatalf("主助理接手概览应列出别的会话提的决策 %s：%s", d.Code, role.Prompt)
	}
}

// R-419：按 Harness（claude / codex / agy）单独配置全局单次待命时长：
// /wait-check 按会话 tool 下发对应 max_wait；常驻会话保留 idle_left，轻接入不截断；daemon 放行各工具合法长超时。
func TestWaitMaxByTool(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	hook(t, "claude", map[string]any{"session_id": "wm-claude", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	hook(t, "codex", map[string]any{"session_id": "wm-codex", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "turn_id": "t0"})
	hook(t, "agy", map[string]any{"conversation_id": "wm-agy-pm", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线"})
	hook(t, "agy", map[string]any{"conversation_id": "wm-agy-lite", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线"})
	e.waitFor("四个会话入库", func() bool {
		return e.session("claude:wm-claude").ProjectID != "" &&
			e.session("codex:wm-codex").ProjectID != "" &&
			e.session("agy:wm-agy-pm").ProjectID != "" &&
			e.session("agy:wm-agy-lite").ProjectID != ""
	})
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "agy:wm-agy-pm", "role": "pm"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": "agy:wm-agy-lite", "role": "lite"}, nil); err != nil {
		t.Fatal(err)
	}

	check := func(key string) waitCheckOut {
		t.Helper()
		var out waitCheckOut
		if err := c.Do(ctx, "GET", "/wait/check?session_key="+key, nil, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. 默认值：claude 55m、codex 8h、agy 8h；R-436 起所有非 DSH 会话（含轻接入与无身份）均按默认 4h 返回 idle_left
	if out := check("claude:wm-claude"); out.MaxWait != "55m0s" || out.IdleLeft != "4h0m0s" {
		t.Fatalf("claude 默认应为 max_wait=55m0s, idle_left=4h0m0s：%+v", out)
	}
	if out := check("codex:wm-codex"); out.MaxWait != "8h0m0s" || out.IdleLeft != "4h0m0s" {
		t.Fatalf("codex 默认应为 max_wait=8h0m0s, idle_left=4h0m0s：%+v", out)
	}
	if out := check("agy:wm-agy-pm"); out.MaxWait != "8h0m0s" || out.IdleLeft != "4h0m0s" {
		t.Fatalf("agy 常驻默认应为 max_wait=8h0m0s, idle_left=4h0m0s：%+v", out)
	}
	if out := check("agy:wm-agy-lite"); out.MaxWait != "8h0m0s" || out.IdleLeft != "4h0m0s" {
		t.Fatalf("agy 轻接入默认应为 max_wait=8h0m0s, idle_left=4h0m0s：%+v", out)
	}

	// 2. 调整全局单次待命时长与按工具空等下线时长后各工具分别生效
	e.call("PUT", "/api/settings", map[string]any{
		"public_url":           "",
		"ai":                   map[string]any{},
		"summary_base_url":     "",
		"summary_model":        "",
		"notify_default":       map[string]any{},
		"wait_max_by_tool":     map[string]int{"claude": 120, "codex": 600, "agy": 720},
		"idle_offline_by_tool": map[string]int{"claude": 180, "codex": 600, "agy": 720},
	}, nil)
	if out := check("claude:wm-claude"); out.MaxWait != "2h0m0s" || out.IdleLeft != "3h0m0s" {
		t.Fatalf("claude 更新后应为 max_wait=2h0m0s, idle_left=3h0m0s：%+v", out)
	}
	if out := check("codex:wm-codex"); out.MaxWait != "10h0m0s" || out.IdleLeft != "10h0m0s" {
		t.Fatalf("codex 更新后应为 max_wait=10h0m0s, idle_left=10h0m0s：%+v", out)
	}
	if out := check("agy:wm-agy-pm"); out.MaxWait != "12h0m0s" || out.IdleLeft != "12h0m0s" {
		t.Fatalf("agy 常驻更新后应为 max_wait=12h0m0s, idle_left=12h0m0s：%+v", out)
	}
	if out := check("agy:wm-agy-lite"); out.MaxWait != "12h0m0s" || out.IdleLeft != "12h0m0s" {
		t.Fatalf("agy 轻接入更新后应为 max_wait=12h0m0s, idle_left=12h0m0s：%+v", out)
	}

	// 3. Daemon /wait 放行 Codex 10h 与 Agy 12h 长超时，不再截回 55m / 30m
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		var res daemon.WaitResult
		_ = c.Do(wctx, "GET", "/wait?session_key=codex:wm-codex&timeout=10h", nil, &res)
	}()
	go func() {
		var res daemon.WaitResult
		_ = c.Do(wctx, "GET", "/wait?session_key=agy:wm-agy-lite&timeout=12h", nil, &res)
	}()
	e.waitFor("codex 和 agy 挂起长待命", func() bool {
		return e.session("codex:wm-codex").Parked && e.session("agy:wm-agy-lite").Parked
	})
	if u := e.session("codex:wm-codex").ParkedUntil; u == nil || time.Until(*u) < 595*time.Minute || time.Until(*u) > 601*time.Minute {
		t.Fatalf("codex 10h 长超时应被放行：%v", u)
	}
	if u := e.session("agy:wm-agy-lite").ParkedUntil; u == nil || time.Until(*u) < 715*time.Minute || time.Until(*u) > 721*time.Minute {
		t.Fatalf("agy 12h 长超时应被放行：%v", u)
	}
}

// R-436：agy 轻接入会话空等满门槛后正常下线，下线提示不要求 handoff_write、不误报 ks takeover，
// 后续送达消息正确入队保留并在下次激活后送达；开启锁定在线的会话不被空等下线（D-5932）。
func TestIdleOfflineLiteAndKeepOnline(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	hook(t, "agy", map[string]any{"conversation_id": "io-agy-lite", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线"})
	hook(t, "agy", map[string]any{"conversation_id": "io-agy-locked", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线"})
	hook(t, "claude", map[string]any{"session_id": "io-sender", "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	e.waitFor("三个会话入库", func() bool {
		return e.session("agy:io-agy-lite").ProjectID != "" &&
			e.session("agy:io-agy-locked").ProjectID != "" &&
			e.session("claude:io-sender").ProjectID != ""
	})
	for _, key := range []string{"agy:io-agy-lite", "agy:io-agy-locked"} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": key, "role": "lite"}, nil); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 全局设置 agy 空等下线时长为 120 分钟（2 小时），确认轻接入会话收到 idle_left=2h0m0s
	e.call("PUT", "/api/settings", map[string]any{
		"public_url":           "",
		"ai":                   map[string]any{},
		"summary_base_url":     "",
		"summary_model":        "",
		"notify_default":       map[string]any{},
		"idle_offline_by_tool": map[string]int{"agy": 120},
	}, nil)

	check := func(key string, after bool) waitCheckOut {
		t.Helper()
		q := "/wait/check?session_key=" + key
		if after {
			q += "&after=timeout"
		}
		var out waitCheckOut
		if err := c.Do(ctx, "GET", q, nil, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := check("agy:io-agy-lite", false); out.IdleLeft != "2h0m0s" {
		t.Fatalf("agy 轻接入应读取全局 2 小时空等下线时长：%+v", out)
	}

	// 2. 开启锁定在线的轻接入会话豁免空等下线（D-5932）
	e.call("POST", "/api/sessions/agy:io-agy-locked/keep-online", map[string]any{"minutes": 240}, nil)
	if err := e.store.ResetIdleWait(ctx, "agy:io-agy-locked", time.Now().Add(-3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if out := check("agy:io-agy-locked", true); out.Offline || out.Retired {
		t.Fatalf("开启锁定在线的轻接入会话不应空等下线：%+v", out)
	}
	if e.session("agy:io-agy-locked").OfflineAt != nil {
		t.Fatal("锁定在线会话 OfflineAt 应保持为空")
	}

	// 3. agy 轻接入会话挂短 wait 记下空等起点，满 2 小时门槛后超时复查正常下线
	var shortRes daemon.WaitResult
	if err := c.Do(ctx, "GET", "/wait?session_key=agy:io-agy-lite&timeout=300ms", nil, &shortRes); err != nil || shortRes.Reason != "timeout" {
		t.Fatalf("短等待应超时：%+v %v", shortRes, err)
	}
	flushed()
	e.waitFor("轻接入挂起后记下空等起点", func() bool { return e.session("agy:io-agy-lite").IdleWaitSince != nil })

	if err := e.store.ResetIdleWait(ctx, "agy:io-agy-lite", time.Now().Add(-2*time.Hour-time.Minute)); err != nil {
		t.Fatal(err)
	}
	out := check("agy:io-agy-lite", true)
	if !out.Offline || !out.Retired {
		t.Fatalf("agy 轻接入满门槛应下线：%+v", out)
	}
	if strings.Contains(out.Hint, "handoff_write") || strings.Contains(out.Hint, "ks takeover") {
		t.Fatalf("轻接入下线提示不应要求 handoff_write 或 ks takeover：%s", out.Hint)
	}
	if !strings.Contains(out.Hint, "ks wait") || strings.Contains(out.Hint, "ks relay") {
		t.Fatalf("轻接入下线提示应指导停止 ks wait 且不再提及 ks relay：%s", out.Hint)
	}
	if e.session("agy:io-agy-lite").OfflineAt == nil {
		t.Fatal("agy 轻接入应记下 OfflineAt")
	}
	// Stop hook 不再拦，结束本轮记为空闲
	if stopOut := hook(t, "agy", map[string]any{"conversation_id": "io-agy-lite", "cwd": cwd, "hook_event_name": "Stop"}); strings.Contains(stopOut, "block") {
		t.Fatalf("下线后 Stop 不应再拦：%s", stopOut)
	}
	e.waitFor("下线后记为空闲", func() bool { return e.session("agy:io-agy-lite").State == store.StateIdle })

	// 4. 下线后发给该轻接入会话的 team_tell 正常入队保留，不误报 ks takeover
	var told struct {
		Delivered  bool   `json:"delivered"`
		To         string `json:"to"`
		Recipients []struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"recipients"`
	}
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": "claude:io-sender", "to": "agy:io-agy-lite", "text": "下线期间给轻接入的留言",
	}, &told); err != nil {
		t.Fatal(err)
	}
	if !told.Delivered || told.To != "agy:io-agy-lite" || len(told.Recipients) != 1 ||
		told.Recipients[0].Status != "pending_wake" || !strings.Contains(told.Recipients[0].Reason, "已下线") ||
		strings.Contains(told.Recipients[0].Reason, "ks takeover") {
		t.Fatalf("下线后给轻接入发消息应正常入队且不误报 ks takeover：%+v", told)
	}

	// 5. 用户下次激活该会话（Antigravity 的 PreInvocation hook）后解除下线，下线期间排队的消息随激活送达
	var activateOut string
	e.waitFor("排队消息下发到后台服务并随激活送达", func() bool {
		activateOut = hook(t, "agy", map[string]any{"conversation_id": "io-agy-lite", "cwd": cwd, "hook_event_name": "PreInvocation", "prompt": "回来继续"})
		return strings.Contains(activateOut, "下线期间给轻接入的留言")
	})
	e.waitFor("用户激活后解除下线", func() bool { return e.session("agy:io-agy-lite").OfflineAt == nil })
	// 激活后再收到新消息时，ks wait 照常立即唤醒
	if err := c.Do(ctx, "POST", "/agent/team/tell", map[string]any{
		"session_key": "claude:io-sender", "to": "agy:io-agy-lite", "text": "激活后的新消息",
	}, nil); err != nil {
		t.Fatal(err)
	}
	var res daemon.WaitResult
	if err := c.Do(ctx, "GET", "/wait?session_key=agy:io-agy-lite&timeout=5s", nil, &res); err != nil || res.Reason != "delivered" || !strings.Contains(res.Text, "激活后的新消息") {
		t.Fatalf("激活后挂 ks wait 应照常收到新消息：%+v %v", res, err)
	}
}

// R-447：主调度派给开发会话的需求还在进行中时，主调度挂 ks wait 不累计空等、做卡超过门槛也不下线；
// 需求交回待验收或搁置后，照常开始累计空等并在满门槛后下线。
func TestPMIdleOfflineWithActiveDevReq(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	for _, sid := range []string{"pm-wait", "dev-work"} {
		hook(t, "claude", map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": "UserPromptSubmit", "prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool {
		return e.session("claude:pm-wait").ProjectID != "" && e.session("claude:dev-work").ProjectID != ""
	})
	for _, kr := range [][2]string{{"claude:pm-wait", "pm"}, {"claude:dev-work", "dev"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}

	// 由用户创建待开始需求，主调度指派给开发并由开发置为进行中
	pid := e.session("claude:pm-wait").ProjectID
	var req store.Requirement
	e.call("POST", "/api/requirements", map[string]any{
		"project_id": pid, "title": "通宵长卡", "status": "ready", "priority": "P1",
	}, &req)
	if err := c.Do(ctx, "POST", "/agent/requirements/"+req.Code+"/assign", map[string]any{
		"session_key": "claude:pm-wait", "to": "claude:dev-work",
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/requirements/"+req.Code+"/status", map[string]any{
		"session_key": "claude:dev-work", "status": "in_progress",
	}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. 先消费掉开发上线通知，再挂起短等待：开发做卡期间超时后不累计空等，超过门槛也不下线
	var shortRes daemon.WaitResult
	for i := 0; i < 5; i++ {
		if err := c.Do(ctx, "GET", "/wait?session_key=claude:pm-wait&timeout=300ms", nil, &shortRes); err != nil {
			t.Fatal(err)
		}
		if shortRes.Reason == "timeout" {
			break
		}
	}
	if shortRes.Reason != "timeout" {
		t.Fatalf("主调度短等待应超时：%+v", shortRes)
	}
	flushed()
	if e.session("claude:pm-wait").IdleWaitSince != nil {
		t.Fatal("开发在做需求期间，主调度挂 ks wait 不应累计空等起点")
	}
	if err := e.store.ResetIdleWait(ctx, "claude:pm-wait", time.Now().Add(-5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var out waitCheckOut
	if err := c.Do(ctx, "GET", "/wait/check?session_key=claude:pm-wait&after=timeout", nil, &out); err != nil {
		t.Fatal(err)
	}
	if out.Offline || out.Retired || e.session("claude:pm-wait").OfflineAt != nil {
		t.Fatalf("开发做卡超过门槛时，主调度不应下线：%+v", out)
	}

	// 2. 开发交回待验收后，主调度照常开始累计空等并在满门槛后下线
	if err := c.Do(ctx, "POST", "/agent/requirements/"+req.Code+"/status", map[string]any{
		"session_key": "claude:dev-work", "status": "review",
	}, nil); err != nil {
		t.Fatal(err)
	}
	// 先消费掉交验收唤醒通知，再重新挂起待命
	var wakeRes daemon.WaitResult
	if err := c.Do(ctx, "GET", "/wait?session_key=claude:pm-wait&timeout=5s", nil, &wakeRes); err != nil || wakeRes.Reason != "delivered" {
		t.Fatalf("开发交验收应唤醒主调度：%+v %v", wakeRes, err)
	}
	flushed()
	if err := c.Do(ctx, "GET", "/wait?session_key=claude:pm-wait&timeout=300ms", nil, &shortRes); err != nil || shortRes.Reason != "timeout" {
		t.Fatalf("交回后主调度重新挂起短等待应超时：%+v %v", shortRes, err)
	}
	flushed()
	e.waitFor("需求交回后主调度开始累计空等", func() bool { return e.session("claude:pm-wait").IdleWaitSince != nil })
	if err := e.store.ResetIdleWait(ctx, "claude:pm-wait", time.Now().Add(-5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "GET", "/wait/check?session_key=claude:pm-wait&after=timeout", nil, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Offline || !out.Retired || e.session("claude:pm-wait").OfflineAt == nil {
		t.Fatalf("需求交回且空等满门槛后，主调度应照常下线：%+v", out)
	}
}
