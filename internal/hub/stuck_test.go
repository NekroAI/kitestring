package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

type stuckEnv struct {
	t   *testing.T
	e   *shareEnv
	ctx context.Context
	dev string
	pid string
	now time.Time
}

func newStuckEnv(t *testing.T) *stuckEnv {
	e := newShareEnv(t)
	ctx := context.Background()
	d, err := e.st.CreateDevice(ctx, "dev-r665", HashToken("kst_r665"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.ResolveProject(ctx, d.ID, "/tmp/demo-r665", nil)
	if err != nil {
		t.Fatal(err)
	}
	return &stuckEnv{t: t, e: e, ctx: ctx, dev: d.ID, pid: pid, now: time.Now().UTC()}
}

func (s *stuckEnv) save(x store.Session, role string) {
	s.t.Helper()
	if x.Tool == "" {
		x.Tool = protocol.ToolAgy
	}
	x.SessionID, x.DeviceID, x.ProjectID = x.Key, s.dev, s.pid
	x.StartedAt, x.LastActiveAt = s.now.Add(-3*time.Hour), s.now
	if err := s.e.st.SaveSession(s.ctx, x); err != nil {
		s.t.Fatal(err)
	}
	if x.Name != "" {
		name := x.Name
		if err := s.e.st.SetSessionName(s.ctx, x.Key, &name, nil); err != nil {
			s.t.Fatal(err)
		}
	}
	if role != "" {
		if _, err := s.e.st.SetRole(s.ctx, x.Key, role); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s *stuckEnv) req(title string, links ...string) store.Requirement {
	s.t.Helper()
	r, err := s.e.st.CreateRequirement(s.ctx, store.Requirement{ProjectID: s.pid, Title: title, Status: store.ReqInProgress, Priority: "P1"})
	if err != nil {
		s.t.Fatal(err)
	}
	for _, k := range links {
		if err := s.e.st.LinkSession(s.ctx, r.ID, k); err != nil {
			s.t.Fatal(err)
		}
	}
	return r
}

// tells 返回发给 to 的会话卡住提醒（要动手档）。
func (s *stuckEnv) tells(to string) []store.Decision {
	s.t.Helper()
	list, err := s.e.st.ListDecisionsKind(s.ctx, []string{store.DecAnswered, store.DecDelivered, store.DecClosed}, 1000, store.KindTell)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []store.Decision
	for _, d := range list {
		if d.SessionKey == to && d.Question == stuckQ {
			out = append(out, d)
		}
	}
	return out
}

func (s *stuckEnv) sess(key string) store.Session {
	s.t.Helper()
	x, err := s.e.st.GetSession(s.ctx, key)
	if err != nil {
		s.t.Fatal(err)
	}
	return x
}

// R-665：进行中需求关联的开发空闲且未待命超过 15 分钟，主调度待命 → 用要动手档提醒主调度一次；
// 同一次卡住不重复提醒；恢复运行后清空，再卡再提醒；上下文超过模型上限立即提醒。
func TestStuckIdleTellsPMOnceAndAgainAfterRecover(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度会话", State: store.StateParked, Parked: true, StateSince: s.now}, roles.PM)
	s.save(store.Session{Key: "agy:dev1", Name: "开发甲", State: store.StateWaitReply, StateSince: s.now.Add(-20 * time.Minute)}, roles.Dev)
	r := s.req("移动端修复", "agy:dev1")

	s.e.h.StuckSweep(s.ctx, s.now)
	got := s.tells("claude:pm")
	if len(got) != 1 {
		t.Fatalf("应提醒主调度 1 次，实际 %d", len(got))
	}
	text := got[0].Answer
	for _, want := range []string{"长时间空闲", "开发甲", "agy:dev1", r.Code, "20 分钟", "未待命"} {
		if !strings.Contains(text, want) {
			t.Fatalf("提醒缺少「%s」：%s", want, text)
		}
	}
	if got[0].FYI {
		t.Fatal("给主调度的提醒应为要动手档（非只告知），才能唤醒")
	}
	if x := s.sess("agy:dev1"); x.StuckKind != store.StuckIdle || x.StuckAt == nil {
		t.Fatalf("应记下长时间空闲：%q %v", x.StuckKind, x.StuckAt)
	}
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:dev1")); err == nil {
		t.Fatal("主调度能收到提醒时不应进用户「待处理」")
	}

	// 同一次卡住：再巡查几次也不重复提醒
	s.e.h.StuckSweep(s.ctx, s.now.Add(time.Minute))
	s.e.h.StuckSweep(s.ctx, s.now.Add(30*time.Minute))
	if n := len(s.tells("claude:pm")); n != 1 {
		t.Fatalf("同一次卡住只提醒一次，实际 %d", n)
	}

	// 恢复运行：清空记录
	s.save(store.Session{Key: "agy:dev1", Name: "开发甲", State: store.StateRunning, StateSince: s.now.Add(31 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(32*time.Minute))
	if x := s.sess("agy:dev1"); x.StuckKind != "" {
		t.Fatalf("恢复后应清空：%q", x.StuckKind)
	}
	// 再次停住 16 分钟：再提醒
	s.save(store.Session{Key: "agy:dev1", Name: "开发甲", State: store.StateIdle, StateSince: s.now.Add(40 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(50*time.Minute))
	if n := len(s.tells("claude:pm")); n != 1 {
		t.Fatalf("未满 15 分钟不应提醒，实际 %d", n)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(56*time.Minute))
	if n := len(s.tells("claude:pm")); n != 2 {
		t.Fatalf("恢复后再卡应再提醒，实际 %d", n)
	}

	// 上下文超过模型上限：会话待命中也立即提醒（另一次卡住）
	s.save(store.Session{Key: "agy:dev2", Name: "开发乙", State: store.StateParked, Parked: true, StateSince: s.now.Add(55 * time.Minute)}, roles.Dev)
	s.req("推送修复", "agy:dev2")
	if err := s.e.st.SetContext(s.ctx, "agy:dev2", 316891, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(56*time.Minute))
	var ctxTell string
	for _, d := range s.tells("claude:pm") {
		if strings.Contains(d.Answer, "开发乙") {
			ctxTell = d.Answer
		}
	}
	if !strings.Contains(ctxTell, "上下文超限") || !strings.Contains(ctxTell, "31.7 万") || !strings.Contains(ctxTell, "20 万") {
		t.Fatalf("上下文超限提醒不对：%q", ctxTell)
	}
	if x := s.sess("agy:dev2"); x.StuckKind != store.StuckContext {
		t.Fatalf("应记下上下文超限：%q", x.StuckKind)
	}
	// 又跑起来（上下文只在一轮结束时上报，仍是超限的旧值）：算恢复，清空
	s.save(store.Session{Key: "agy:dev2", Name: "开发乙", State: store.StateRunning, StateSince: s.now.Add(56 * time.Minute)}, "")
	if err := s.e.st.SetContext(s.ctx, "agy:dev2", 316891, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(57*time.Minute))
	if x := s.sess("agy:dev2"); x.StuckKind != "" {
		t.Fatalf("会话运行中应清空上下文超限：%q", x.StuckKind)
	}
	// 一轮结束仍超限：再提醒一次
	s.save(store.Session{Key: "agy:dev2", Name: "开发乙", State: store.StateWaitReply, StateSince: s.now.Add(57 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(57*time.Minute+30*time.Second))
	if x := s.sess("agy:dev2"); x.StuckKind != store.StuckContext {
		t.Fatalf("一轮结束仍超限应再记下：%q", x.StuckKind)
	}
	// 压缩后回到上限以内：清空
	if err := s.e.st.SetContext(s.ctx, "agy:dev2", 50000, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(57*time.Minute))
	if x := s.sess("agy:dev2"); x.StuckKind != "" {
		t.Fatalf("上下文回到上限以内应清空：%q", x.StuckKind)
	}
}

// R-665：主调度不在线时进用户「待处理」（推进受阻告警）并只推一次，恢复后自动消失；
// 主调度自己空闲未待命时同样进「待处理」；无身份会话、没有进行中需求的开发不盯；项目设置的时长生效。
func TestStuckAlertsUserWhenNoReachablePM(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "agy:dev1", Name: "开发甲", State: store.StateWaitReply, StateSince: s.now.Add(-20 * time.Minute)}, roles.Dev)
	s.save(store.Session{Key: "agy:dev-free", Name: "空闲开发", State: store.StateWaitReply, StateSince: s.now.Add(-60 * time.Minute)}, roles.Dev)
	s.save(store.Session{Key: "claude:plain", Tool: protocol.ToolClaude, Name: "无身份", State: store.StateWaitReply, StateSince: s.now.Add(-60 * time.Minute)}, "")
	r := s.req("移动端修复", "agy:dev1", "claude:plain")

	s.e.h.StuckSweep(s.ctx, s.now)
	a, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:dev1"))
	if err != nil {
		t.Fatalf("无在线主调度应进「待处理」：%v", err)
	}
	if a.Kind != store.AlertStuck || a.SessionKey != "agy:dev1" || a.NotifiedAt == nil || len(a.ReqCodes) != 1 || a.ReqCodes[0] != r.Code {
		t.Fatalf("告警内容不对：%+v", a)
	}
	if !strings.Contains(a.Title, "长时间空闲") || !strings.Contains(a.Detail, stuckWhyNoPM) {
		t.Fatalf("告警文字不对：%q / %q", a.Title, a.Detail)
	}
	for _, k := range []string{"agy:dev-free", "claude:plain"} {
		if x := s.sess(k); x.StuckKind != "" {
			t.Fatalf("%s 不应被盯：%q", k, x.StuckKind)
		}
	}
	// 再巡查不新建
	s.e.h.StuckSweep(s.ctx, s.now.Add(time.Minute))
	list, _ := s.e.st.ListActiveAlerts(s.ctx)
	n := 0
	for _, x := range list {
		if x.Kind == store.AlertStuck {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("同一次卡住只一条告警，实际 %d", n)
	}
	// 会话待命：告警消失
	s.save(store.Session{Key: "agy:dev1", Name: "开发甲", State: store.StateParked, Parked: true, StateSince: s.now.Add(2 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(3*time.Minute))
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:dev1")); err == nil {
		t.Fatal("会话恢复待命后告警应自动消失")
	}

	// 主调度自己空闲未待命：进「待处理」，说明卡住的是主调度
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度会话", State: store.StateWaitReply, StateSince: s.now.Add(-16 * time.Minute)}, roles.PM)
	s.e.h.StuckSweep(s.ctx, s.now.Add(4*time.Minute))
	pa, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("claude:pm"))
	if err != nil || !strings.Contains(pa.Detail, stuckWhySelfPM) {
		t.Fatalf("主调度自己卡住应进「待处理」：%v %+v", err, pa)
	}
	// 开发再卡：主调度叫不醒，同样进「待处理」，说明主调度也空闲
	s.save(store.Session{Key: "agy:dev1", Name: "开发甲", State: store.StateIdle, StateSince: s.now.Add(5 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(21*time.Minute))
	da, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:dev1"))
	if err != nil || !strings.Contains(da.Detail, stuckWhyPMIdle) {
		t.Fatalf("主调度叫不醒时应进「待处理」：%v %+v", err, da)
	}

	// 项目设置调到 60 分钟：另一条 30 分钟的空闲不提醒
	p, _ := s.e.st.GetProject(s.ctx, s.pid)
	p.StuckIdleMinutes = 60
	if err := s.e.st.UpdateProject(s.ctx, p); err != nil {
		t.Fatal(err)
	}
	s.save(store.Session{Key: "agy:dev3", Name: "开发丙", State: store.StateWaitReply, StateSince: s.now.Add(-9 * time.Minute)}, roles.Dev)
	s.req("另一条", "agy:dev3")
	s.e.h.StuckSweep(s.ctx, s.now.Add(21*time.Minute))
	if x := s.sess("agy:dev3"); x.StuckKind != "" {
		t.Fatalf("未到项目设置的 60 分钟不应提醒：%q", x.StuckKind)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(52*time.Minute))
	if x := s.sess("agy:dev3"); x.StuckKind != store.StuckIdle {
		t.Fatalf("超过项目设置的 60 分钟应提醒：%q", x.StuckKind)
	}
}

func TestWanZh(t *testing.T) {
	for in, want := range map[int]string{9999: "9999", 200000: "20 万", 316891: "31.7 万", 1000000: "100 万", 2576900: "258 万"} {
		if got := wanZh(in); got != want {
			t.Fatalf("wanZh(%d) = %q, want %q", in, got, want)
		}
	}
}

// R-665 退回意见：纸鸢托管的会话（纸鸢开的 agy / Codex）没有终端可回，待处理说明和主调度提醒写纸鸢上能做的；
// 终端里的会话才写回到终端。
func TestStuckCopyByManagedOrTerminal(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "agy:managed", Name: "托管开发", State: store.StateWaitReply, StateSince: s.now.Add(-20 * time.Minute)}, roles.Dev)
	if err := s.e.st.MarkSessionAutoStarted(s.ctx, "agy:managed", protocol.ToolAgy, "managed", s.dev, s.pid, "/tmp/demo-r665", roles.Dev); err != nil {
		t.Fatal(err)
	}
	s.save(store.Session{Key: "agy:term", Name: "终端开发", State: store.StateWaitReply, StateSince: s.now.Add(-20 * time.Minute)}, roles.Dev)
	s.req("托管", "agy:managed")
	s.req("终端", "agy:term")
	if !isManagedSession(s.sess("agy:managed")) || isManagedSession(s.sess("agy:term")) {
		t.Fatal("托管 / 终端会话判断不对")
	}

	// 无主调度：进「待处理」
	s.e.h.StuckSweep(s.ctx, s.now)
	ma, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:managed"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ma.Detail, "终端") || !strings.Contains(ma.Detail, "打开会话发消息") {
		t.Fatalf("托管会话的说明不应写回到终端：%q", ma.Detail)
	}
	ta, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:term"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ta.Detail, "回到终端") {
		t.Fatalf("终端会话的说明应写回到终端：%q", ta.Detail)
	}
	// 上下文超限两种写法
	for _, c := range []struct {
		managed bool
		want    string
	}{{true, "打开会话结束并开新会话"}, {false, "回到终端结束会话"}} {
		d := alertStuckDetail(store.StuckContext, stuckWhyNoPM, c.managed)
		if !strings.Contains(d, c.want) || (c.managed && strings.Contains(d, "终端")) {
			t.Fatalf("上下文超限说明不对（托管=%v）：%q", c.managed, d)
		}
	}
	// 给主调度的提醒
	for _, c := range []struct {
		key, kind string
		managed   bool
	}{{"agy:managed", store.StuckIdle, true}, {"agy:managed", store.StuckContext, true}, {"agy:term", store.StuckIdle, false}} {
		text := stuckTellPM(s.sess(c.key), c.kind, 20*time.Minute, nil)
		if c.managed && (strings.Contains(text, "回终端") || !strings.Contains(text, "没有终端")) {
			t.Fatalf("托管会话的主调度提醒不应叫用户回终端：%q", text)
		}
		if !c.managed && !strings.Contains(text, "回终端") {
			t.Fatalf("终端会话的主调度提醒应写回终端：%q", text)
		}
	}
}
