package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// stallTells 返回发给 to、标题为 q 的提醒（不论是否送达 / 关闭）。
func (s *stuckEnv) stallTells(to, q string) []store.Decision {
	s.t.Helper()
	list, err := s.e.st.ListDecisionsKind(s.ctx, []string{store.DecAnswered, store.DecDelivered, store.DecClosed}, 1000, store.KindTell)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []store.Decision
	for _, d := range list {
		if d.SessionKey == to && d.Question == q {
			out = append(out, d)
		}
	}
	return out
}

func (s *stuckEnv) reqOf(id string) store.Requirement {
	s.t.Helper()
	r, err := s.e.st.GetRequirement(s.ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

// project 新建另一个项目，返回项目 ID。
func (s *stuckEnv) project(dir string) string {
	s.t.Helper()
	pid, err := s.e.st.ResolveProject(s.ctx, s.dev, dir, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return pid
}

// saveIn 同 save，但会话归属项目 pid。
func (s *stuckEnv) saveIn(pid string, x store.Session, role string) {
	s.t.Helper()
	old := s.pid
	s.pid = pid
	defer func() { s.pid = old }()
	s.save(x, role)
}

// R-679：需求在项目 A、处理会话在项目 B（跨项目）。会话一轮结束未待命：30 秒内不算，满 30 秒提醒项目 A 的主调度、主助理
// （要动手档，带会话情况和上下文用量），项目 B 的主调度不收；跨项目订阅者收到只告知；需求和会话记下无进展。
// 每 10 分钟再提醒一次，没送达的旧提醒关掉；恢复后记恢复时间、未送达的关掉、已送达的补一句已恢复，过 10 分钟记录清掉。
func TestStallCrossProjectTellsRequirementProject(t *testing.T) {
	s := newStuckEnv(t)
	pidB := s.project("/tmp/demo-r679-assets")
	s.save(store.Session{Key: "claude:pmA", Tool: protocol.ToolClaude, Name: "主调度A", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.PM)
	s.save(store.Session{Key: "claude:aideA", Tool: protocol.ToolClaude, Name: "主助理A", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.Aide)
	s.saveIn(pidB, store.Session{Key: "claude:pmB", Tool: protocol.ToolClaude, Name: "主调度B", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.PM)
	s.saveIn(pidB, store.Session{Key: "claude:watchB", Tool: protocol.ToolClaude, Name: "订阅者B", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.Advisor)
	s.saveIn(pidB, store.Session{Key: "agy:assets", Name: "assets-agy", State: store.StateWaitReply, StateSince: s.now.Add(-10 * time.Second), LastTool: "Bash go test ./...", Compactions: 1}, roles.Dev)
	if err := s.e.st.SetContext(s.ctx, "agy:assets", 123000, 200000); err != nil {
		t.Fatal(err)
	}
	r := s.req("素材批量导入", "agy:assets")
	if _, err := s.e.st.SetWatch(s.ctx, r.ID, "claude:watchB", store.WatchAll, false); err != nil {
		t.Fatal(err)
	}

	// 停了 10 秒：防抖，不算
	s.e.h.StuckSweep(s.ctx, s.now)
	if r2 := s.reqOf(r.ID); r2.Stall != nil || len(s.stallTells("claude:pmA", stallQ)) != 0 {
		t.Fatalf("未满 15 秒不应判无进展：%+v", r2.Stall)
	}
	// 满 15 秒：只提醒主调度，主调度在线时不同时叫醒主助理
	s.e.h.StuckSweep(s.ctx, s.now.Add(6*time.Second))
	if n := len(s.stallTells("claude:aideA", stallQ)); n != 0 {
		t.Fatalf("主调度在线时主助理不应收到无进展提醒，实际 %d", n)
	}
	for _, k := range []string{"claude:pmA"} {
		got := s.stallTells(k, stallQ)
		if len(got) != 1 {
			t.Fatalf("%s 应收到 1 条无进展提醒，实际 %d", k, len(got))
		}
		d := got[0]
		if d.FYI || d.RequirementID != r.ID || d.AboutKey != "agy:assets" {
			t.Fatalf("提醒应为要动手档、挂在需求上：%+v", d)
		}
		for _, want := range []string{r.Code, "无进展", "assets-agy", "agy:assets", "demo-r679-assets", "本轮已结束，未待命", "上下文 12.3 万 / 20 万（61%）", "已压缩 1 次", "session_stop", "第 1 次"} {
			if !strings.Contains(d.Answer, want) {
				t.Fatalf("提醒缺少「%s」：%s", want, d.Answer)
			}
		}
	}
	if n := len(s.stallTells("claude:pmB", stallQ)); n != 0 {
		t.Fatalf("会话所在项目的主调度不应收到（提醒需求所在项目），实际 %d", n)
	}
	rs := s.reqOf(r.ID).Stall
	if !rs.Active() || rs.Session != "agy:assets" || rs.Why != store.StallReply || rs.ProjectName == "" || rs.Told != 1 {
		t.Fatalf("需求应记下无进展：%+v", rs)
	}
	if x := s.sess("agy:assets"); x.StuckKind != store.StuckStalled || x.StuckAt == nil || !x.StuckAt.Equal(rs.Since) {
		t.Fatalf("会话应标无进展：%q %v", x.StuckKind, x.StuckAt)
	}
	w := s.stallTells("claude:watchB", watchTellQ)
	if len(w) != 1 || !w[0].FYI || !strings.Contains(w[0].Answer, "无进展") {
		t.Fatalf("跨项目订阅者应收到只告知：%+v", w)
	}

	// 5 分钟后：不重复
	s.e.h.StuckSweep(s.ctx, s.now.Add(5*time.Minute))
	if n := len(s.stallTells("claude:pmA", stallQ)); n != 1 {
		t.Fatalf("10 分钟内不再提醒，实际 %d", n)
	}
	// 10 分钟后：再提醒，没送达的旧提醒关掉
	s.e.h.StuckSweep(s.ctx, s.now.Add(10*time.Minute+16*time.Second))
	got := s.stallTells("claude:pmA", stallQ)
	if len(got) != 2 {
		t.Fatalf("10 分钟后应再提醒，实际 %d", len(got))
	}
	closed := 0
	for _, d := range got {
		if d.Status == store.DecClosed {
			closed++
		}
	}
	if closed != 1 || !strings.Contains(got[0].Answer+got[1].Answer, "第 2 次") {
		t.Fatalf("旧提醒应关掉、新提醒写第 2 次：%+v", got)
	}
	if n := len(s.stallTells("claude:watchB", watchTellQ)); n != 1 {
		t.Fatalf("订阅者只在第一次告知，实际 %d", n)
	}

	// 主调度收到了新提醒（已送达）；主助理的还没送达
	for _, d := range got {
		if d.Status == store.DecAnswered {
			if _, err := s.e.st.MarkDelivered(s.ctx, d.ID, "claude:pmA", "ks-wait", s.now.Add(11*time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 恢复运行
	s.saveIn(pidB, store.Session{Key: "agy:assets", Name: "assets-agy", State: store.StateRunning, StateSince: s.now.Add(12 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(12*time.Minute))
	rs = s.reqOf(r.ID).Stall
	if rs == nil || rs.RecoveredAt == nil {
		t.Fatalf("恢复后应记下恢复时间：%+v", rs)
	}
	if x := s.sess("agy:assets"); x.StuckKind != "" {
		t.Fatalf("恢复后会话的无进展标记应清掉：%q", x.StuckKind)
	}
	for _, d := range s.stallTells("claude:aideA", stallQ) {
		if d.Status == store.DecAnswered {
			t.Fatalf("没送达的提醒应关掉：%+v", d)
		}
	}
	var told bool
	for _, d := range s.stallTells("claude:pmA", quietTellQ) {
		if strings.Contains(d.Answer, "已恢复") && d.FYI {
			told = true
		}
	}
	if !told {
		t.Fatal("已送达提醒的主调度应收到已恢复的告知")
	}
	if w := s.stallTells("claude:watchB", watchTellQ); len(w) != 2 || !strings.Contains(w[1].Answer+w[0].Answer, "已恢复运行") {
		t.Fatalf("订阅者应收到已恢复的告知：%+v", w)
	}
	// 10 分钟后记录清掉
	s.e.h.StuckSweep(s.ctx, s.now.Add(23*time.Minute))
	if rs := s.reqOf(r.ID).Stall; rs != nil {
		t.Fatalf("恢复 10 分钟后记录应清掉：%+v", rs)
	}
}

// R-679：在做或在等别人时不算无进展。
func TestStallNotWhenWorkingOrWaiting(t *testing.T) {
	old := time.Minute
	cases := []struct {
		name  string
		ago   time.Duration // 停下多久；不写为 1 分钟
		x     store.Session
		setup func(s *stuckEnv, r store.Requirement)
		want  bool
	}{
		{name: "本轮在跑（模型思考）", x: store.Session{State: store.StateRunning}},
		{name: "后台运行", x: store.Session{State: store.StateBackground}},
		{name: "待命但后台命令在跑", x: store.Session{State: store.StateParked, Parked: true, Tasks: []store.BgTask{{ID: "1", Kind: "shell", Label: "go test ./...", StartedAt: time.Now().UTC()}}}},
		{name: "待命但子任务在跑", x: store.Session{State: store.StateParked, Parked: true, Tasks: []store.BgTask{{ID: "a", Kind: "agent", Label: "跑测试", StartedAt: time.Now().UTC()}}}},
		{name: "等待授权", x: store.Session{State: store.StateWaitApproval}},
		{name: "等待回答", x: store.Session{State: store.StateWaitReply, WaitKind: store.WaitQuestion}},
		{name: "用户正亲自对话", x: store.Session{State: store.StateWaitReply, LastUserInputAt: ptrTime(time.Now().UTC().Add(-3 * time.Minute))}},
		{name: "需求有待答复的决策", x: store.Session{State: store.StateParked, Parked: true}, setup: func(s *stuckEnv, r store.Requirement) {
			if _, err := s.e.st.CreateDecision(s.ctx, store.Decision{Kind: store.KindDecision, SessionKey: "agy:dev", ProjectID: s.pid, RequirementID: r.ID, Question: "选哪个"}); err != nil {
				s.t.Fatal(err)
			}
		}},
		{name: "问主调度的话还没回", x: store.Session{State: store.StateParked, Parked: true}, setup: func(s *stuckEnv, r store.Requirement) {
			if _, err := s.e.st.CreateDecision(s.ctx, store.Decision{Kind: store.KindTell, SessionKey: "claude:pm", AssignedBy: "agy:dev", ProjectID: s.pid, Question: "提问", Answer: "这里用哪个接口？"}); err != nil {
				s.t.Fatal(err)
			}
		}},
		{name: "另一个会话在做", x: store.Session{State: store.StateWaitReply}, setup: func(s *stuckEnv, r store.Requirement) {
			s.save(store.Session{Key: "agy:dev2", Name: "开发乙", State: store.StateRunning, StateSince: s.now}, roles.Dev)
			if err := s.e.st.LinkSession(s.ctx, r.ID, "agy:dev2"); err != nil {
				s.t.Fatal(err)
			}
		}},
		{name: "待命无命令无子任务未满 10 分钟", x: store.Session{State: store.StateParked, Parked: true}},
		{name: "待命无命令无子任务", ago: 11 * time.Minute, x: store.Session{State: store.StateParked, Parked: true}, want: true},
		{name: "本轮已结束未待命", x: store.Session{State: store.StateWaitReply}, want: true},
		{name: "已结束", x: store.Session{State: store.StateEnded}, want: true},
		{name: "失联", x: store.Session{State: store.StateLost}, want: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newStuckEnv(t)
			s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.PM)
			ago := old
			if c.ago > 0 {
				ago = c.ago
			}
			x := c.x
			x.Key, x.Name, x.StateSince = "agy:dev", "开发甲", s.now.Add(-ago)
			if x.State == store.StateEnded {
				x.EndedAt = ptrTime(s.now.Add(-ago))
			}
			s.save(x, roles.Dev)
			r := s.req("某需求", "agy:dev")
			if c.setup != nil {
				c.setup(s, r)
			}
			s.e.h.StuckSweep(s.ctx, s.now)
			got := s.reqOf(r.ID).Stall.Active()
			if got != c.want {
				t.Fatalf("无进展判定 = %v，应为 %v", got, c.want)
			}
			if n := len(s.stallTells("claude:pm", stallQ)); (n > 0) != c.want {
				t.Fatalf("提醒主调度 %d 条，应为 %v", n, c.want)
			}
		})
	}
}

// R-679：主调度、主助理都不在时直接进用户「待处理」；连续提醒 3 次仍无进展同时进「待处理」；
// 主调度可写理由暂停（告警收回、不再提醒），会话状态一变暂停自动作废、照常提醒。
// 主调度不在时，无进展提醒改发主助理（主调度在线时只发主调度，见 TestStallCrossProjectTellsRequirementProject）。
func TestStallFallsBackToAideWithoutPM(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "claude:aide", Tool: protocol.ToolClaude, Name: "主助理", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.Aide)
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateWaitReply, StateSince: s.now.Add(-time.Minute)}, roles.Dev)
	r := s.req("某需求", "agy:dev")
	s.e.h.StuckSweep(s.ctx, s.now)
	if !s.reqOf(r.ID).Stall.Active() {
		t.Fatal("应判无进展")
	}
	if n := len(s.stallTells("claude:aide", stallQ)); n != 1 {
		t.Fatalf("没有主调度时主助理应收到 1 条无进展提醒，实际 %d", n)
	}
}

func TestStallEscalateAndMute(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateWaitReply, StateSince: s.now.Add(-time.Minute)}, roles.Dev)
	r := s.req("移动端修复", "agy:dev")
	s.e.h.StuckSweep(s.ctx, s.now)
	a, err := s.e.st.GetActiveAlertByKey(s.ctx, stallAlertKey(r.ID))
	if err != nil || a.NotifiedAt == nil || a.SessionKey != "agy:dev" || !strings.Contains(a.Title, "无进展") || !strings.Contains(a.Detail, stallWhyNoLead) || !strings.Contains(a.Summary, r.Code) {
		t.Fatalf("无主调度、主助理时应进「待处理」：%v %+v", err, a)
	}
	if !s.reqOf(r.ID).Stall.ToUser {
		t.Fatal("应记下已列入待处理")
	}
	// 会话恢复：告警消失
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateRunning, StateSince: s.now.Add(time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(time.Minute))
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, stallAlertKey(r.ID)); err == nil {
		t.Fatal("恢复后告警应消失")
	}

	// 主调度在：前 3 次只提醒主调度，第 4 次同时进「待处理」
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度", State: store.StateParked, Parked: true, StateSince: s.now}, roles.PM)
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateWaitReply, StateSince: s.now.Add(2 * time.Minute)}, "")
	base := s.now.Add(3 * time.Minute)
	for i := 0; i < 3; i++ {
		s.e.h.StuckSweep(s.ctx, base.Add(time.Duration(i)*stallRepeat))
		if _, err := s.e.st.GetActiveAlertByKey(s.ctx, stallAlertKey(r.ID)); err == nil {
			t.Fatalf("第 %d 次提醒不应进「待处理」", i+1)
		}
	}
	if n := len(s.stallTells("claude:pm", stallQ)); n != 3 {
		t.Fatalf("应提醒主调度 3 次，实际 %d", n)
	}
	s.e.h.StuckSweep(s.ctx, base.Add(3*stallRepeat))
	a, err = s.e.st.GetActiveAlertByKey(s.ctx, stallAlertKey(r.ID))
	if err != nil || !strings.Contains(a.Detail, "已连续提醒") {
		t.Fatalf("连续 3 次仍无进展应同时进「待处理」：%v %+v", err, a)
	}

	// 主调度暂停提醒：要写理由；暂停后告警收回，之后不再提醒
	in := &agentMuteIn{}
	in.Body.SessionKey, in.Body.Target = "claude:pm", "agy:dev"
	if _, err := s.e.h.handleAgentStallMute(s.ctx, in); err == nil {
		t.Fatal("暂停不写理由应被拒")
	}
	in.Body.Reason = "在等外部账号开通"
	if _, err := s.e.h.handleAgentStallMute(s.ctx, in); err != nil {
		t.Fatal(err)
	}
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, stallAlertKey(r.ID)); err == nil {
		t.Fatal("暂停后告警应收回")
	}
	n := len(s.stallTells("claude:pm", stallQ))
	s.e.h.StuckSweep(s.ctx, base.Add(5*stallRepeat))
	if m := len(s.stallTells("claude:pm", stallQ)); m != n {
		t.Fatalf("暂停后不应再提醒：%d → %d", n, m)
	}
	if rs := s.reqOf(r.ID).Stall; rs.MutedBy != roles.PM || rs.MuteReason != "在等外部账号开通" {
		t.Fatalf("需求记录应写明暂停：%+v", rs)
	}
	// 非主调度、主助理不能暂停
	s.save(store.Session{Key: "agy:other", Name: "开发乙", State: store.StateParked, Parked: true, StateSince: s.now}, roles.Dev)
	in2 := &agentMuteIn{}
	in2.Body.SessionKey, in2.Body.Target, in2.Body.Reason = "agy:other", "agy:dev", "x"
	if _, err := s.e.h.handleAgentStallMute(s.ctx, in2); err == nil {
		t.Fatal("开发不能暂停提醒")
	}
	// 会话状态变了（仍没在做）：暂停作废，照常提醒
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateIdle, StateSince: base.Add(5 * stallRepeat)}, "")
	s.e.h.StuckSweep(s.ctx, base.Add(6*stallRepeat))
	if m := len(s.stallTells("claude:pm", stallQ)); m != n+1 {
		t.Fatalf("会话状态变了暂停应作废、照常提醒：%d → %d", n, m)
	}
}

// R-679：主调度既没在运行也没待命：满 30 秒提醒主助理（要动手档）并标无进展；恢复待命后清掉。
// 主助理停了、主调度也不在：进「待处理」。
func TestStallLeadStopped(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度", State: store.StateWaitReply, StateSince: s.now.Add(-time.Minute)}, roles.PM)
	s.save(store.Session{Key: "claude:aide", Tool: protocol.ToolClaude, Name: "主助理", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.Aide)
	s.e.h.StuckSweep(s.ctx, s.now)
	got := s.stallTells("claude:aide", leadStopQ)
	if len(got) != 1 || got[0].FYI || !strings.Contains(got[0].Answer, "主调度") || !strings.Contains(got[0].Answer, "无进展") {
		t.Fatalf("主调度停了应提醒主助理（要动手档）：%+v", got)
	}
	if x := s.sess("claude:pm"); x.StuckKind != store.StuckIdle {
		t.Fatalf("主调度应标无进展：%q", x.StuckKind)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(5*time.Minute))
	if n := len(s.stallTells("claude:aide", leadStopQ)); n != 1 {
		t.Fatalf("10 分钟内不重复，实际 %d", n)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(11*time.Minute))
	if n := len(s.stallTells("claude:aide", leadStopQ)); n != 2 {
		t.Fatalf("10 分钟后再提醒，实际 %d", n)
	}
	// 主调度待命：恢复
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度", State: store.StateParked, Parked: true, StateSince: s.now.Add(12 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(12*time.Minute))
	if x := s.sess("claude:pm"); x.StuckKind != "" {
		t.Fatalf("待命后应清掉：%q", x.StuckKind)
	}

	// 主助理停了，主调度在待命：提醒主调度
	s.save(store.Session{Key: "claude:aide", Tool: protocol.ToolClaude, Name: "主助理", State: store.StateIdle, StateSince: s.now.Add(12 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(13*time.Minute))
	if n := len(s.stallTells("claude:pm", leadStopQ)); n != 1 {
		t.Fatalf("主助理停了应提醒主调度，实际 %d", n)
	}
	// 主调度也停了：主助理进「待处理」
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度", State: store.StateWaitReply, StateSince: s.now.Add(13 * time.Minute)}, "")
	s.save(store.Session{Key: "claude:aide", Tool: protocol.ToolClaude, Name: "主助理", State: store.StateIdle, StateSince: s.now.Add(14 * time.Minute)}, "")
	s.e.h.StuckSweep(s.ctx, s.now.Add(15*time.Minute))
	if a, err := s.e.st.GetActiveAlertByKey(s.ctx, stuckAlertKey("claude:pm")); err != nil || !strings.Contains(a.Title, "无进展") || !strings.Contains(a.Detail, "主助理") {
		t.Fatalf("主助理也停着时主调度停下应进「待处理」：%v %+v", err, a)
	}
}

// R-679：项目有待开始 / 进行中的需求却 10 分钟没有会话在干活：主调度在待命也唤醒（要动手档）；有会话干活即恢复；
// 项目有待答复的决策（在等用户）时不算。
func TestStallProjectStagnant(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.PM)
	if _, err := s.e.st.CreateRequirement(s.ctx, store.Requirement{ProjectID: s.pid, Title: "待开始的需求", Status: store.ReqReady, Priority: "P1"}); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now)
	s.e.h.StuckSweep(s.ctx, s.now.Add(9*time.Minute))
	if n := len(s.stallTells("claude:pm", stagnantQ)); n != 0 {
		t.Fatalf("未满 10 分钟不应提醒，实际 %d", n)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(10*time.Minute))
	got := s.stallTells("claude:pm", stagnantQ)
	if len(got) != 1 || got[0].FYI || !strings.Contains(got[0].Answer, "1 条待开始") || !strings.Contains(got[0].Answer, "没有运行中的会话") {
		t.Fatalf("项目停滞应唤醒待命的主调度：%+v", got)
	}
	// 有会话干活：恢复，没送达的提醒关掉
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateRunning, StateSince: s.now.Add(11 * time.Minute)}, roles.Dev)
	s.e.h.StuckSweep(s.ctx, s.now.Add(11*time.Minute))
	if d := s.stallTells("claude:pm", stagnantQ); d[0].Status != store.DecClosed {
		t.Fatalf("恢复后没送达的提醒应关掉：%+v", d[0])
	}
	// 在等用户（有待答复的决策）：不算停滞
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateEnded, StateSince: s.now.Add(12 * time.Minute), EndedAt: ptrTime(s.now.Add(12 * time.Minute))}, "")
	if _, err := s.e.st.CreateDecision(s.ctx, store.Decision{Kind: store.KindDecision, SessionKey: "claude:pm", ProjectID: s.pid, Question: "要不要做"}); err != nil {
		t.Fatal(err)
	}
	s.e.h.StuckSweep(s.ctx, s.now.Add(30*time.Minute))
	if n := len(s.stallTells("claude:pm", stagnantQ)); n != 1 {
		t.Fatalf("在等用户时不算停滞，实际 %d", n)
	}
}

// R-679：需求无进展记录期间，R-537「进行中无会话处理」不另提醒。
func TestStallSuppressesNoOwner(t *testing.T) {
	s := newStuckEnv(t)
	s.save(store.Session{Key: "claude:pm", Tool: protocol.ToolClaude, Name: "主调度", State: store.StateParked, Parked: true, StateSince: s.now.Add(-time.Hour)}, roles.PM)
	ended := s.now.Add(-40 * time.Minute)
	s.save(store.Session{Key: "agy:dev", Name: "开发甲", State: store.StateEnded, StateSince: ended, EndedAt: &ended}, roles.Dev)
	r := s.req("某需求", "agy:dev")
	s.e.h.StuckSweep(s.ctx, s.now)
	if !s.reqOf(r.ID).Stall.Active() {
		t.Fatal("处理会话已结束应判无进展")
	}
	s.e.h.NoOwnerSweep(s.ctx, s.now)
	if n := len(s.stallTells("claude:pm", noOwnerQ)); n != 0 {
		t.Fatalf("已按无进展提醒，R-537 不应另提醒，实际 %d", n)
	}
	if !strings.Contains(s.stallTells("claude:pm", stallQ)[0].Answer, "无法唤醒") {
		t.Fatal("已结束的会话提醒应写无法唤醒、另开或改派")
	}
}
