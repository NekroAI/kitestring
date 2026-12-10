package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// silentEnv：在 stuckEnv 上用真实事件建会话（经 ingest），事件记录与会话状态一致。
type silentEnv struct {
	*stuckEnv
	devc store.Device
	t0   time.Time
}

func newSilentEnv(t *testing.T) *silentEnv {
	s := newStuckEnv(t)
	d, err := s.e.st.GetDevice(s.ctx, s.dev)
	if err != nil {
		t.Fatal(err)
	}
	return &silentEnv{stuckEnv: s, devc: d, t0: s.now.Add(-time.Hour)}
}

// ev 经 ingest 写入一条事件；sid 为会话 ID（会话键 agy:<sid>）。
func (s *silentEnv) ev(sid, name string, at time.Time, mod ...func(*protocol.Event)) {
	s.t.Helper()
	e := protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolAgy, SessionID: sid, Name: name, Time: at, Cwd: "/tmp/demo-r665"}
	for _, m := range mod {
		m(&e)
	}
	if err := s.e.h.ingest(s.ctx, s.devc, e); err != nil {
		s.t.Fatal(err)
	}
}

// running 建一个运行中的会话，最后一个事件在 at；role 非空时设身份。
func (s *silentEnv) running(sid, role string, at time.Time) string {
	s.t.Helper()
	s.ev(sid, "UserPromptSubmit", at, func(e *protocol.Event) { e.Prompt = "继续" })
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	if role != "" {
		if _, err := s.e.st.SetRole(s.ctx, key, role); err != nil {
			s.t.Fatal(err)
		}
	}
	return key
}

// parked 建一个待命中的会话（在线主调度 / 主助理）。
func (s *silentEnv) parked(sid, role string) string {
	s.t.Helper()
	key := s.running(sid, role, s.t0)
	s.ev(sid, protocol.EventWait, s.t0.Add(time.Second))
	s.ev(sid, "Stop", s.t0.Add(2*time.Second)) // agy 的待命在本轮结束（Stop）后生效
	if x := s.sess(key); x.State != store.StateParked {
		s.t.Fatalf("应为待命：%q", x.State)
	}
	return key
}

func (s *silentEnv) silentTells(to string) []store.Decision {
	s.t.Helper()
	list, err := s.e.st.ListDecisionsKind(s.ctx, []string{store.DecAnswered, store.DecDelivered, store.DecClosed}, 1000, store.KindTell)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []store.Decision
	for _, d := range list {
		if d.Question == silentQ && (to == "" || d.SessionKey == to) {
			out = append(out, d)
		}
	}
	return out
}

// R-714：运行中满 20 分钟没有任何事件才标出（差 1 秒不标），状态不改。
func TestSilentThreshold(t *testing.T) {
	s := newSilentEnv(t)
	pm := s.parked("pm", roles.PM)
	key := s.running("dev", roles.Dev, s.t0)

	s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter-time.Second))
	if x := s.sess(key); x.StuckKind != "" {
		t.Fatalf("未满 20 分钟不应标出：%q", x.StuckKind)
	}
	if n := len(s.silentTells(pm)); n != 0 {
		t.Fatalf("未满 20 分钟不应提醒，实际 %d", n)
	}
	s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter))
	x := s.sess(key)
	if x.StuckKind != store.StuckSilent || x.StuckAt == nil || !x.StuckAt.Equal(s.t0) {
		t.Fatalf("满 20 分钟应标出、起点为最后一个事件：%q %v", x.StuckKind, x.StuckAt)
	}
	if x.State != store.StateRunning {
		t.Fatalf("只标出，不改状态：%q", x.State)
	}
	if silentAfter != 20*time.Minute {
		t.Fatalf("阈值固定 20 分钟（D-14254 改定），实际 %v", silentAfter)
	}
}

// R-714：三级提醒对象——主调度在线告知主调度；只有主助理时告知主助理；都不在时进用户「待处理」并推送。
func TestSilentNotifyOrder(t *testing.T) {
	t.Run("主调度在线", func(t *testing.T) {
		s := newSilentEnv(t)
		pm := s.parked("pm", roles.PM)
		aide := s.parked("aide", roles.Aide)
		key := s.running("dev", roles.Dev, s.t0)
		s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+time.Minute))
		got := s.silentTells(pm)
		if len(got) != 1 || !got[0].FYI || got[0].AboutKey != key || !strings.Contains(got[0].Answer, "无活动") {
			t.Fatalf("应只告知主调度：%+v", got)
		}
		if n := len(s.silentTells(aide)); n != 0 {
			t.Fatalf("主调度在线时不告知主助理，实际 %d", n)
		}
		if _, err := s.e.st.GetActiveAlertByKey(s.ctx, silentAlertKey(key)); err == nil {
			t.Fatal("主调度在线时不进用户「待处理」")
		}
	})
	t.Run("只有主助理", func(t *testing.T) {
		s := newSilentEnv(t)
		aide := s.parked("aide", roles.Aide)
		key := s.running("dev", roles.Dev, s.t0)
		s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+time.Minute))
		if got := s.silentTells(aide); len(got) != 1 || !got[0].FYI {
			t.Fatalf("主调度不在时应告知主助理：%+v", got)
		}
		if _, err := s.e.st.GetActiveAlertByKey(s.ctx, silentAlertKey(key)); err == nil {
			t.Fatal("主助理在线时不进用户「待处理」")
		}
	})
	t.Run("被标的是主调度自己", func(t *testing.T) {
		s := newSilentEnv(t)
		aide := s.parked("aide", roles.Aide)
		s.running("pm", roles.PM, s.t0)
		s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+time.Minute))
		if got := s.silentTells(aide); len(got) != 1 {
			t.Fatalf("主调度自己无活动时应告知主助理：%+v", got)
		}
	})
	t.Run("都不在", func(t *testing.T) {
		s := newSilentEnv(t)
		key := s.running("dev", roles.Dev, s.t0)
		s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+time.Minute))
		if n := len(s.silentTells("")); n != 0 {
			t.Fatalf("都不在时不发团队消息，实际 %d", n)
		}
		a, err := s.e.st.GetActiveAlertByKey(s.ctx, silentAlertKey(key))
		if err != nil || a.NotifiedAt == nil || a.Kind != store.AlertStuck || a.SessionKey != key || !strings.Contains(a.Title, "无活动") || !strings.Contains(a.Detail, silentWhyUser) {
			t.Fatalf("都不在时应进「待处理」并推送：%v %+v", err, a)
		}
	})
}

// R-714：同一次只提醒一次；一有新事件就撤掉标记、关掉还没送达的提醒、消掉告警；之后再无活动算新的一次。
func TestSilentDedupAndClearOnEvent(t *testing.T) {
	s := newSilentEnv(t)
	pm := s.parked("pm", roles.PM)
	key := s.running("dev", roles.Dev, s.t0)
	s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter))
	s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+time.Minute))
	s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+10*time.Minute))
	if n := len(s.silentTells(pm)); n != 1 {
		t.Fatalf("同一次只提醒一次，实际 %d", n)
	}

	// 后台服务定时上报的后台命令全集不算活动
	t1 := s.t0.Add(silentAfter + 11*time.Minute)
	s.ev("dev", protocol.EventTasks, t1)
	if x := s.sess(key); x.StuckKind != store.StuckSilent {
		t.Fatalf("后台命令全集不算新活动：%q", x.StuckKind)
	}

	// 新事件：立即撤掉（不等巡查），状态仍是运行中
	s.ev("dev", "PreToolUse", t1, func(e *protocol.Event) { e.ToolName = "Bash"; e.ToolBrief = "go test ./..." })
	x := s.sess(key)
	if x.StuckKind != "" || x.State != store.StateRunning {
		t.Fatalf("新事件应撤掉标记、不改状态：%q %q", x.StuckKind, x.State)
	}
	got := s.silentTells(pm)
	if len(got) != 1 || got[0].Status != store.DecClosed {
		t.Fatalf("还没送达的提醒应关掉：%+v", got)
	}

	// 之后又 20 分钟无活动：新的一次，再提醒
	s.e.h.StuckSweep(s.ctx, t1.Add(silentAfter))
	if x := s.sess(key); x.StuckKind != store.StuckSilent || !x.StuckAt.Equal(t1) {
		t.Fatalf("再次无活动应重新标出：%q %v", x.StuckKind, x.StuckAt)
	}
	if n := len(s.silentTells(pm)); n != 2 {
		t.Fatalf("新的一次应再提醒，实际 %d", n)
	}
}

// R-714：都不在时进「待处理」的告警，在会话结束这一轮（离开运行中）后消失。
func TestSilentAlertResolvesWhenTurnEnds(t *testing.T) {
	s := newSilentEnv(t)
	key := s.running("dev", roles.Dev, s.t0)
	s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter))
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, silentAlertKey(key)); err != nil {
		t.Fatal("应进「待处理」")
	}
	s.ev("dev", "Stop", s.t0.Add(silentAfter+time.Minute))
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, silentAlertKey(key)); err == nil {
		t.Fatal("收到 Stop 后告警应消失")
	}
	if x := s.sess(key); x.StuckKind == store.StuckSilent {
		t.Fatalf("收到 Stop 后标记应撤掉：%q", x.StuckKind)
	}
}

// R-714：最后一个事件是还没结束的工具调用时，提醒写正在运行什么、已运行多久；工具已结束的不写。
func TestSilentRunningToolInTell(t *testing.T) {
	s := newSilentEnv(t)
	pm := s.parked("pm", roles.PM)
	s.running("dev", roles.Dev, s.t0)
	s.ev("dev", "PreToolUse", s.t0.Add(time.Minute), func(e *protocol.Event) {
		e.ToolName, e.ToolBrief, e.ToolUseID = "Bash", "go test ./internal/hub/...", "tu1"
	})
	s.running("dev2", roles.Dev, s.t0)
	s.ev("dev2", "PreToolUse", s.t0.Add(time.Minute), func(e *protocol.Event) { e.ToolName, e.ToolUseID = "Read", "tu2" })
	s.ev("dev2", "PostToolUse", s.t0.Add(2*time.Minute), func(e *protocol.Event) { e.ToolName, e.ToolUseID = "Read", "tu2" })

	s.e.h.StuckSweep(s.ctx, s.t0.Add(time.Minute+25*time.Minute))
	var withTool, noTool string
	for _, d := range s.silentTells(pm) {
		switch d.AboutKey {
		case "agy:dev":
			withTool = d.Answer
		case "agy:dev2":
			noTool = d.Answer
		}
	}
	if !strings.Contains(withTool, "正在运行「Bash · go test ./internal/hub/...」，已运行 25 分钟") || !strings.Contains(withTool, silentJudgeTool) {
		t.Fatalf("未结束的命令应写正在运行什么、已运行多久：%q", withTool)
	}
	if !strings.Contains(withTool, "已 25 分钟无活动") {
		t.Fatalf("应写无活动多久：%q", withTool)
	}
	if noTool == "" || strings.Contains(noTool, "正在运行「") || !strings.Contains(noTool, silentJudgeNoTool) {
		t.Fatalf("工具已结束的不写正在运行：%q", noTool)
	}
	// 第一句是不含工具名的事实（copywriting.md 1.3）
	first := strings.SplitN(withTool, "。", 2)[0]
	if strings.Contains(first, "Bash") || strings.Contains(first, "req_") || strings.Contains(first, "session_") {
		t.Fatalf("第一句不应含工具名：%q", first)
	}
}

// R-714：只盯运行中的会话；待命、待回复的不标。
func TestSilentOnlyRunning(t *testing.T) {
	s := newSilentEnv(t)
	s.parked("pm", roles.PM)
	key := s.running("dev", roles.Dev, s.t0)
	s.ev("dev", "Stop", s.t0.Add(time.Second))
	s.e.h.StuckSweep(s.ctx, s.t0.Add(2*silentAfter))
	if x := s.sess(key); x.StuckKind == store.StuckSilent {
		t.Fatalf("待回复的会话不应标「无活动」：%q", x.StuckKind)
	}
	if x := s.sess("agy:pm"); x.StuckKind == store.StuckSilent {
		t.Fatalf("待命的会话不应标「无活动」：%q", x.StuckKind)
	}
}

// D-14348：轻接入和无身份会话只在网页上标出，不发团队消息、不进「待处理」。
func TestSilentLiteAndNoRoleMarkOnly(t *testing.T) {
	for _, role := range []string{roles.Lite, ""} {
		t.Run("role="+role, func(t *testing.T) {
			s := newSilentEnv(t)
			s.parked("pm", roles.PM)
			key := s.running("solo", role, s.t0)
			s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+time.Minute))
			if x := s.sess(key); x.StuckKind != store.StuckSilent {
				t.Fatalf("应标出：%q", x.StuckKind)
			}
			if n := len(s.silentTells("")); n != 0 {
				t.Fatalf("不应发团队消息，实际 %d", n)
			}
			if _, err := s.e.st.GetActiveAlertByKey(s.ctx, silentAlertKey(key)); err == nil {
				t.Fatal("不应进「待处理」")
			}
		})
	}
	// 没有主调度、主助理时也一样不进「待处理」
	s := newSilentEnv(t)
	key := s.running("solo", "", s.t0)
	s.e.h.StuckSweep(s.ctx, s.t0.Add(silentAfter+time.Minute))
	if _, err := s.e.st.GetActiveAlertByKey(s.ctx, silentAlertKey(key)); err == nil {
		t.Fatal("无身份会话不应进「待处理」")
	}
	if x := s.sess(key); x.StuckKind != store.StuckSilent {
		t.Fatalf("应标出：%q", x.StuckKind)
	}
}
