package hub

import (
	"net/url"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-678：托管 agy 会话一轮进行中从网页发消息。按 nexus-win 真实记录的时间线：
// 17:09:41 后台任务通知开启一轮 → 17:13:54 网页消息送进去 → 17:13:59 agy 当场回答 → 17:14:23 agy 把这句话记成提问。
func TestTurns_MidTurnWebMessage(t *testing.T) {
	e := newShareEnv(t)
	ctx := e.ctx
	dev, err := e.st.CreateDevice(ctx, "win", "nexus-win")
	if err != nil {
		t.Fatal(err)
	}
	sid := "conv-r678"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, role, title, state, cwd, last_prompt, started_at, last_active_at, auto_started) VALUES(?, 'agy', ?, ?, 'dev', '', 'running', '/w', '', ?, ?, 1)`,
		key, sid, dev.ID, base.Format(time.RFC3339Nano), base.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	n := 0
	put := func(ev protocol.Event) {
		t.Helper()
		n++
		ev.ID = "ev-" + time.Now().Format("150405.000000000") + string(rune('a'+n%26))
		ev.Tool, ev.SessionID = protocol.ToolAgy, sid
		if _, err := e.st.InsertEvent(ctx, dev.ID, ev); err != nil {
			t.Fatal(err)
		}
	}
	put(protocol.Event{Name: "UserPromptSubmit", Time: at(0), Source: protocol.SourceAuto, Wake: protocol.WakeBg})
	put(protocol.Event{Name: "PreToolUse", Time: at(9), ToolName: "run_command"})
	put(protocol.Event{Name: "PreToolUse", Time: at(250), ToolName: "team_tell"})

	// 网页上发一句话（托管会话的设备不在线，hub 不转发；送达由下面模拟 daemon 记下）
	var sent struct {
		ID string `json:"id"`
	}
	e.do(e.owner, "POST", "/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{"comment": "你还在工作吗？现在情况如何？"}, &sent, 200)
	if _, err := e.st.MarkDelivered(ctx, sent.ID, key, "acp-prompt", at(253)); err != nil {
		t.Fatal(err)
	}
	put(protocol.Event{Name: "PreToolUse", Time: at(257), ToolName: "write_file"})

	turns := func() []Turn {
		t.Helper()
		out, err := e.h.sessionTurns(ctx, key, time.Time{}, 12)
		if err != nil {
			t.Fatal(err)
		}
		return out.Body.Turns
	}

	// 1. agy 还没把这句话记成提问：在送达时刻切开这一轮，消息排在送达前的工具之后
	ts := turns()
	if len(ts) != 2 {
		t.Fatalf("应切成两段：%+v", ts)
	}
	if ts[0].Tools.N != 2 || len(ts[0].Inbox) != 0 {
		t.Fatalf("送达前的一段只留送达前的工具：%+v", ts[0])
	}
	if ts[1].Source != "web" || len(ts[1].Inbox) != 1 || !ts[1].Inbox[0].Web || ts[1].Tools.N != 1 || ts[1].Tools.List[0].Name != "write_file" {
		t.Fatalf("送达后的一段应以这句话开头、带送达后的工具：%+v", ts[1])
	}
	if d := ts[1].Inbox[0].Delivery; d == nil || d.Status != "woke" {
		t.Fatalf("送进正在跑的这一轮应为已送达、处理中：%+v", d)
	}

	// 2. agy 当场回答，随后把这句话记成提问：不再多画终端气泡，回答挂在这句话下面
	put(protocol.Event{Name: protocol.EventMidReply, Time: at(258), Prompt: "你还在工作吗？现在情况如何？", LastReply: "正在持续推进 R-676，没有中断。"})
	put(protocol.Event{Name: "UserPromptSubmit", Time: at(282), Prompt: "你还在工作吗？现在情况如何？"})
	put(protocol.Event{Name: "PreToolUse", Time: at(298), ToolName: "edit_file"})
	ts = turns()
	if len(ts) != 2 {
		t.Fatalf("应为两轮：%+v", ts)
	}
	last := ts[1]
	if last.Source != "web" || last.Prompt != "" || len(last.Inbox) != 1 || last.Inbox[0].ID != sent.ID {
		t.Fatalf("agy 记下的提问就是网页消息，这一轮应算网页开启、只有一个气泡：%+v", last)
	}
	if len(last.Notes) != 1 || last.Notes[0].Text != "正在持续推进 R-676，没有中断。" || last.Notes[0].To != sent.ID {
		t.Fatalf("当场回答应挂在这句话所在的轮：%+v", last.Notes)
	}
	if ts[0].Tools.N != 2 || len(ts[0].Notes) != 0 || last.Tools.N != 2 {
		t.Fatalf("agy 晚记下的提问并进送达后的这一段：前一段只有送达前的工具，后一段带送达后的全部工具：%+v / %+v", ts[0].Tools, last.Tools)
	}
	for i := 1; i < len(ts); i++ {
		if ts[i].Start.Before(ts[i-1].Start) {
			t.Fatalf("轮应按时间排序：%v 在 %v 之后", ts[i].Start, ts[i-1].Start)
		}
	}

	// 3. 回答完这一轮就结束了：回答就是这一轮的回复，不再重复显示
	put(protocol.Event{Name: "Stop", Time: at(320), LastReply: "正在持续推进 R-676，没有中断。"})
	ts = turns()
	if last := ts[len(ts)-1]; last.Reply == "" || len(last.Notes) != 0 {
		t.Fatalf("回复与当场回答相同时只显示回复：reply=%q notes=%+v", last.Reply, last.Notes)
	}

	// 4. 中途回答不改会话状态
	x, err := e.st.GetSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	y := applyEvent(&x, dev.ID, "", protocol.Event{Tool: protocol.ToolAgy, SessionID: sid, Name: protocol.EventMidReply, Time: time.Now(), LastReply: "好"})
	if y.State != x.State || !y.LastActiveAt.Equal(x.LastActiveAt) {
		t.Fatalf("中途回答不应改状态：%s → %s", x.State, y.State)
	}
}

// R-678：托管 Codex 会话这一轮结束、没待命时消息送不进去，送达原因如实写。
func TestWakeAbility_ManagedCodexIdle(t *testing.T) {
	x := store.Session{Key: "codex:m", Tool: protocol.ToolCodex, State: store.StateIdle, AutoStarted: true}
	now, why := wakeAbilityAt(x, time.Now())
	if now || why != "未待命，纸鸢托管的 Codex 会话无法在后台接收" {
		t.Fatalf("托管 Codex 空闲：now=%v why=%q", now, why)
	}
}

// R-678：本机隔离实例实测的另一种时间线：网页消息送达时这一轮在跑，agy 当场回答后这一轮就结束（命令转到后台）；
// 后台命令结束时 agy 才把这句话记成提问——那一轮是后台任务通知，不是你又说了一遍。
func TestTurns_MidTurnWebMessage_TurnEndsThenLateEcho(t *testing.T) {
	e := newShareEnv(t)
	ctx := e.ctx
	dev, err := e.st.CreateDevice(ctx, "mac2", "mac2")
	if err != nil {
		t.Fatal(err)
	}
	sid := "conv-r678b"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	base := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }
	if _, err := e.st.DB().Exec(`INSERT INTO sessions(key, tool, session_id, device_id, role, title, state, cwd, last_prompt, started_at, last_active_at, auto_started) VALUES(?, 'agy', ?, ?, 'dev', '', 'running', '/w', '', ?, ?, 1)`,
		key, sid, dev.ID, base.Format(time.RFC3339Nano), base.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	n := 0
	put := func(ev protocol.Event) {
		t.Helper()
		n++
		ev.ID = "evb-" + time.Now().Format("150405.000000000") + string(rune('a'+n%26))
		ev.Tool, ev.SessionID = protocol.ToolAgy, sid
		if _, err := e.st.InsertEvent(ctx, dev.ID, ev); err != nil {
			t.Fatal(err)
		}
	}
	put(protocol.Event{Name: "UserPromptSubmit", Time: at(0), Prompt: "初始任务"})
	put(protocol.Event{Name: "PreToolUse", Time: at(16), ToolName: "run_command"})
	var sent struct {
		ID string `json:"id"`
	}
	e.do(e.owner, "POST", "/api/sessions/"+url.PathEscape(key)+"/reply", map[string]any{"comment": "你还在工作吗？"}, &sent, 200)
	if _, err := e.st.MarkDelivered(ctx, sent.ID, key, "acp-prompt", at(26)); err != nil {
		t.Fatal(err)
	}
	put(protocol.Event{Name: protocol.EventMidReply, Time: at(26), LastReply: "还在工作。"})
	put(protocol.Event{Name: "Stop", Time: at(33), LastReply: "还在工作。"})
	put(protocol.Event{Name: "PostToolUse", Time: at(76), ToolName: "run_command"})
	put(protocol.Event{Name: "UserPromptSubmit", Time: at(77), Prompt: "你还在工作吗？"})
	out, err := e.h.sessionTurns(ctx, key, time.Time{}, 12)
	if err != nil {
		t.Fatal(err)
	}
	ts := out.Body.Turns
	if len(ts) != 3 {
		t.Fatalf("应为三段：初始任务、你的消息和回答、后台任务通知：%+v", ts)
	}
	if ts[0].Source != "terminal" || ts[0].End != nil || ts[0].Tools.N != 1 {
		t.Fatalf("第一段：%+v", ts[0])
	}
	if ts[1].Source != "web" || len(ts[1].Inbox) != 1 || ts[1].Reply != "还在工作。" || len(ts[1].Notes) != 0 {
		t.Fatalf("第二段应是你的消息和回答（回答就是这一轮的回复，不重复）：%+v", ts[1])
	}
	if ts[2].Source != "wake" || ts[2].Wake != "bg" || ts[2].Prompt != "" {
		t.Fatalf("agy 晚记下的提问应改记为后台任务通知：%+v", ts[2])
	}
}
