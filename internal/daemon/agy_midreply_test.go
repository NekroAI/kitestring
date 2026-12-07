package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
)

// R-678：托管 agy 会话一轮进行中收到网页消息，按 nexus-win 真实记录的形状（第 164 步用户输入、第 165 步回答、之后接着干活）取出回答。
func TestAgyMidReply_FindsAnswerAfterUserStep(t *testing.T) {
	tp := filepath.Join(t.TempDir(), "transcript.jsonl")
	lines := []string{
		`{"step_index":162,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T09:10:33Z","content":""}`,
		`{"step_index":163,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T09:13:58Z","content":"Created file."}`,
		`{"step_index":164,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-07T09:13:54Z","content":"<USER_REQUEST>\n你还在工作吗？现在情况如何？\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-07T17:13:54+08:00.\n</ADDITIONAL_METADATA>"}`,
	}
	write := func(ls []string) {
		if err := os.WriteFile(tp, []byte(strings.Join(ls, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(lines)
	d := &Daemon{}
	key, sid := "agy:conv-mid", "conv-mid"
	now := time.Date(2026, 12, 7, 9, 14, 0, 0, time.UTC)
	d.noteAgyMidAsk(key, "  你还在工作吗？现在情况如何？ ", now.Add(-10*time.Second))

	// 还没有回答：不上报，继续等
	if evs := d.takeAgyMidRepliesLocked(key, sid, tp, now); len(evs) != 0 {
		t.Fatalf("还没回答时不应上报：%+v", evs)
	}
	lines = append(lines,
		`{"step_index":165,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-07T09:13:59Z","content":"正在持续推进 R-676，没有中断。"}`,
		`{"step_index":166,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-07T09:14:12Z","content":"OK"}`,
	)
	write(lines)
	evs := d.takeAgyMidRepliesLocked(key, sid, tp, now)
	if len(evs) != 1 {
		t.Fatalf("应上报一条中途回答：%+v", evs)
	}
	ev := evs[0]
	if ev.Name != protocol.EventMidReply || ev.SessionID != sid || ev.LastReply != "正在持续推进 R-676，没有中断。" || ev.Prompt != "你还在工作吗？现在情况如何？" {
		t.Fatalf("中途回答事件不对：%+v", ev)
	}
	if want := time.Date(2026, 12, 7, 9, 13, 59, 0, time.UTC); !ev.Time.Equal(want) {
		t.Fatalf("时间应取回答那一步的时间：%v", ev.Time)
	}
	// 只报一次
	if evs := d.takeAgyMidRepliesLocked(key, sid, tp, now); len(evs) != 0 {
		t.Fatalf("同一句不应重复上报：%+v", evs)
	}
}

func TestAgyMidReply_ExpiresAndStopsAtNextUserInput(t *testing.T) {
	tp := filepath.Join(t.TempDir(), "transcript.jsonl")
	body := strings.Join([]string{
		`{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-07T09:00:00Z","content":"<USER_REQUEST>\n插话\n</USER_REQUEST>"}`,
		`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-12-07T09:00:01Z","content":""}`,
		`{"step_index":3,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-07T09:00:02Z","content":"<USER_REQUEST>\n另一句\n</USER_REQUEST>"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-12-07T09:00:03Z","content":"答另一句"}`,
	}, "\n")
	if err := os.WriteFile(tp, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := findAgyMidReply([]byte(body), "插话"); ok {
		t.Fatal("下一次用户输入之后的回答不算这句话的")
	}
	d := &Daemon{}
	now := time.Now()
	d.noteAgyMidAsk("agy:x", "插话", now.Add(-agyMidAskTTL-time.Minute))
	if evs := d.takeAgyMidRepliesLocked("agy:x", "x", tp, now); len(evs) != 0 || len(d.agyMidAsks["agy:x"]) != 0 {
		t.Fatalf("过期的应丢掉：%+v %+v", evs, d.agyMidAsks)
	}
}
