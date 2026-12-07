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
	if !x.StateSince.IsZero() {
		x.LastActiveAt = x.StateSince // 最近活动停在状态起点：无进展从这里算（R-679）
	}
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

// R-665：上下文超过模型上限立即提醒（主调度 / 主助理这类不是进行中需求处理会话的）；又跑起来算恢复，一轮结束仍超限再提醒。
// 长时间空闲已并入无进展（R-679，见 stall_test.go）。
func TestStuckContextTellsPM(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度会话", State: store.StateParked, Parked: true, StateSince: s.now}, roles.PM)
	s.save(store.Session{Key: "agy:aide", Name: "主助理会话", State: store.StateParked, Parked: true, StateSince: s.now}, roles.Aide)
	if err := s.e.st.SetContext(s.ctx, "agy:aide", 316891, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now)
	got := s.tells("claude:pm")
	if len(got) != 1 || !strings.Contains(got[0].Answer, "上下文超限") || !strings.Contains(got[0].Answer, "31.7 万") || !strings.Contains(got[0].Answer, "20 万") {
		t.Fatalf("上下文超限提醒不对：%+v", got)
	}
	if x := s.sess("agy:aide"); x.StuckKind != store.StuckContext {
		t.Fatalf("应记下上下文超限：%q", x.StuckKind)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(time.Minute))
	if n := len(s.tells("claude:pm")); n != 1 {
		t.Fatalf("同一次只提醒一次，实际 %d", n)
	}
	// 又跑起来：清空
	s.save(store.Session{Key: "agy:aide", Name: "主助理会话", State: store.StateRunning, StateSince: s.now.Add(2 * time.Minute)}, "")
	if err := s.e.st.SetContext(s.ctx, "agy:aide", 316891, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(2*time.Minute))
	if x := s.sess("agy:aide"); x.StuckKind != "" {
		t.Fatalf("运行中应清空：%q", x.StuckKind)
	}
	// 待命中一轮结束仍超限：再提醒
	s.save(store.Session{Key: "agy:aide", Name: "主助理会话", State: store.StateParked, Parked: true, StateSince: s.now.Add(3 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(3*time.Minute))
	if n := len(s.tells("claude:pm")); n != 2 {
		t.Fatalf("恢复后再超限应再提醒，实际 %d", n)
	}
	// 压缩后回到上限以内：清空
	if err := s.e.st.SetContext(s.ctx, "agy:aide", 50000, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(4*time.Minute))
	if x := s.sess("agy:aide"); x.StuckKind != "" {
		t.Fatalf("上下文回到上限以内应清空：%q", x.StuckKind)
	}
}

// R-665：主调度不在时上下文超限进用户「待处理」并推送，恢复后告警消失。
func TestStuckContextAlertsUserWhenNoPM(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "agy:aide", Name: "主助理会话", State: store.StateParked, Parked: true, StateSince: s.now}, roles.Aide)
	if err := s.e.st.SetContext(s.ctx, "agy:aide", 316891, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now)
	a, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:aide"))
	if err != nil || a.NotifiedAt == nil || !strings.Contains(a.Title, "上下文超限") || !strings.Contains(a.Detail, stuckWhyNoPM) {
		t.Fatalf("应进「待处理」：%v %+v", err, a)
	}
	if err := s.e.st.SetContext(s.ctx, "agy:aide", 50000, 200000); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(time.Minute))
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("agy:aide")); err == nil {
		t.Fatal("恢复后告警应消失")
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
	if !isManagedSession(s.sess("agy:managed")) || isManagedSession(s.sess("agy:term")) {
		t.Fatal("托管 / 终端会话判断不对")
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
	}{{"agy:managed", store.StuckContext, true}, {"agy:term", store.StuckIdle, false}} {
		text := stuckTellPM(s.sess(c.key), c.kind, 20*time.Minute, nil)
		if c.managed && (strings.Contains(text, "回终端") || !strings.Contains(text, "没有终端")) {
			t.Fatalf("托管会话的主调度提醒不应叫用户回终端：%q", text)
		}
		if !c.managed && !strings.Contains(text, "回终端") {
			t.Fatalf("终端会话的主调度提醒应写回终端：%q", text)
		}
	}
}
