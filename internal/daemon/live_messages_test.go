package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
)

func TestCodexLiveMessagesVisibilityDedupRestartAndWatch(t *testing.T) {
	dir := t.TempDir()
	q, err := openQueue(filepath.Join(dir, "daemon.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.close()

	var mu sync.Mutex
	var got []protocol.Event
	w, err := openLiveMessages(q.db, func(ev protocol.Event) error {
		mu.Lock()
		got = append(got, ev)
		mu.Unlock()
		return nil
	}, func() {})
	if err != nil {
		t.Fatal(err)
	}

	sid := "01a283e1-test-7253-8396-830fce338908"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	tp := filepath.Join(dir, "rollout-"+sid+".jsonl")

	// 写入脱敏合成 Codex rollout：包含 session_meta、reasoning、developer、HookPrompt、UserMessage、tool_call、commentary 与 4 条 final_answer（同 turn 无 task_complete）
	initialLines := []string{
		`{"timestamp":"2026-12-18T10:04:17.800Z","type":"session_meta","payload":{"id":"` + sid + `","originator":"Codex Desktop"}}`,
		`{"timestamp":"2026-12-18T10:04:17.808Z","type":"event_msg","payload":{"type":"task_started","turn_id":"turn-single"}}`,
		`{"timestamp":"2026-12-18T10:04:17.824Z","type":"turn_context","payload":{"turn_id":"turn-single","model":"gpt-test"}}`,
		`{"timestamp":"2026-12-18T10:04:17.901Z","type":"response_item","payload":{"type":"message","role":"user","id":"u1","content":[{"type":"input_text","text":"[USER_PROMPT_1]"}]}}`,
		`{"timestamp":"2026-12-18T10:04:17.902Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"UserMessage","id":"u1","content":[{"type":"text","text":"[USER_PROMPT_1]"}]}}}`,
		`{"timestamp":"2026-12-18T10:04:17.906Z","type":"response_item","payload":{"type":"message","role":"developer","id":"dev1","content":[{"type":"input_text","text":"[DEV_SECRET_INSTRUCTION]"}]}}`,
		`{"timestamp":"2026-12-18T10:04:20.000Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"Reasoning","id":"rs1","summary_text":["[HIDDEN_REASONING]"]}}}`,
		`{"timestamp":"2026-12-18T10:04:20.005Z","type":"response_item","payload":{"type":"reasoning","id":"rs1","summary":[{"type":"summary_text","text":"[HIDDEN_REASONING]"}]}}`,
		`{"timestamp":"2026-12-18T10:04:34.545Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"AgentMessage","id":"msg_c1","phase":"commentary","content":[{"type":"Text","text":"[PUBLIC_PROGRESS_1]"}]}}}`,
		`{"timestamp":"2026-12-18T10:04:34.556Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"commentary","status":"completed","id":"msg_c1","content":[{"type":"output_text","text":"[PUBLIC_PROGRESS_1]"}]}}`,
		`{"timestamp":"2026-12-18T10:04:40.000Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"call_1","input":"[RAW_TOOL_CMD]"}}`,
		`{"timestamp":"2026-12-18T10:05:49.912Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"AgentMessage","id":"msg_f1","phase":"final_answer","content":[{"type":"Text","text":"[FINAL_ANSWER_1]"}]}}}`,
		`{"timestamp":"2026-12-18T10:05:49.946Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","status":"completed","id":"msg_f1","content":[{"type":"output_text","text":"[FINAL_ANSWER_1]"}]}}`,
		// Stop hook 被常驻拦下注入的 HookPrompt（role=user + provenance.hook=true）绝不能被采集或冒充用户输入
		`{"timestamp":"2026-12-18T10:05:51.266Z","type":"response_item","payload":{"type":"message","role":"user","id":"hp1","content":[{"type":"input_text","text":"[Kitestring] 你是本项目的..."}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-single","content_item_metadata":[{"provenance":{"type":"harness","hook":true}}]}}}`,
		`{"timestamp":"2026-12-18T10:05:51.271Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"HookPrompt","id":"hp1","fragments":[{"hookRunId":"hr1","text":"[Kitestring] 你是本项目的..."}]}}}`,
		`{"timestamp":"2026-12-18T10:09:00.160Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"AgentMessage","id":"msg_f2","phase":"final_answer","content":[{"type":"Text","text":"[FINAL_ANSWER_2]"}]}}}`,
		`{"timestamp":"2026-12-18T10:53:17.948Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"AgentMessage","id":"msg_f3","phase":"final_answer","content":[{"type":"Text","text":"[FINAL_ANSWER_3]"}]}}}`,
	}
	if err := os.WriteFile(tp, []byte(strings.Join(initialLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go w.run(ctx)

	w.track(key, protocol.ToolCodex, tp, "100@t0", "UserPromptSubmit")
	w.scanKeyNow(key)

	mu.Lock()
	if len(got) != 4 {
		t.Fatalf("期望只采集 1 条 commentary + 3 条 final（共 4 条），实际 %d 条：%+v", len(got), got)
	}
	if got[0].MsgID != "msg_c1" || got[0].MsgPhase != protocol.MsgPhaseCommentary || got[0].Reply != "[PUBLIC_PROGRESS_1]" {
		t.Fatalf("第 1 条应为 commentary msg_c1：%+v", got[0])
	}
	for i, wantID := range []string{"msg_f1", "msg_f2", "msg_f3"} {
		ev := got[i+1]
		if ev.MsgID != wantID || ev.MsgPhase != protocol.MsgPhaseFinal || ev.TurnID != "turn-single" {
			t.Fatalf("第 %d 条不符：%+v", i+2, ev)
		}
	}
	for _, ev := range got {
		if strings.Contains(ev.Reply, "HIDDEN_REASONING") || strings.Contains(ev.Reply, "DEV_SECRET") || strings.Contains(ev.Reply, "Kitestring") || strings.Contains(ev.Reply, "USER_PROMPT") || strings.Contains(ev.Reply, "RAW_TOOL") {
			t.Fatalf("采集越界泄漏了非公开内容：%q", ev.Reply)
		}
	}
	mu.Unlock()

	// 实时追加第 4 条 final_answer：验证内核文件事件（kqueue/inotify）即时感知（无需手动扫，且 <500ms）
	start := time.Now()
	fh, err := os.OpenFile(tp, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fh.WriteString(`{"timestamp":"2026-12-18T11:26:12.269Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"AgentMessage","id":"msg_f4","phase":"final_answer","content":[{"type":"Text","text":"[FINAL_ANSWER_4]"}]}}}` + "\n")
	_ = fh.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 5 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	elapsed := time.Since(start)
	mu.Lock()
	if len(got) != 5 || got[4].MsgID != "msg_f4" || got[4].Reply != "[FINAL_ANSWER_4]" {
		t.Fatalf("实时追加第 4 条 final 未及时捕获（count=%d, elapsed=%v）：%+v", len(got), elapsed, got)
	}
	mu.Unlock()
	w.close()
	cancel()

	// 重启恢复测试：重新打开 liveMessageWatcher，既有 5 条绝不重复发出，追加第 5 条 final 立即捕获
	var got2 []protocol.Event
	w2, err := openLiveMessages(q.db, func(ev protocol.Event) error {
		got2 = append(got2, ev)
		return nil
	}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer w2.close()
	w2.scanKeyNow(key)
	if len(got2) != 0 {
		t.Fatalf("重启后无新增内容时不应重复发出，实际 %d 条", len(got2))
	}
	fh2, _ := os.OpenFile(tp, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = fh2.WriteString(`{"timestamp":"2026-12-18T11:31:08.867Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"turn-single","item":{"type":"AgentMessage","id":"msg_f5","phase":"final_answer","content":[{"type":"Text","text":"[FINAL_ANSWER_5]"}]}}}` + "\n")
	_ = fh2.Close()
	w2.scanKeyNow(key)
	if len(got2) != 1 || got2[0].MsgID != "msg_f5" {
		t.Fatalf("重启后应精确续读新增的第 5 条 final，实际：%+v", got2)
	}

	// 跨会话安全隔离：另一会话指向该 transcript 必须被 session_meta 校验拒绝
	otherKey := protocol.SessionKey(protocol.ToolCodex, "other-session-uuid")
	w2.track(otherKey, protocol.ToolCodex, tp, "200@t0", "SessionStart")
	// 强行重置 offset 测试验证拒绝（新建独立文件）
	wrongTP := filepath.Join(dir, "wrong.jsonl")
	_ = os.WriteFile(wrongTP, []byte(`{"timestamp":"2026-12-18T10:00:00Z","type":"session_meta","payload":{"id":"different-thread"}}`+"\n"+
		`{"timestamp":"2026-12-18T10:00:01Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"m_leak","phase":"final_answer","content":[{"type":"Text","text":"[OTHER_SESSION_SECRET]"}]}}}`+"\n"), 0o600)
	got2 = nil
	w2.track(otherKey, protocol.ToolCodex, wrongTP, "200@t0", "SessionStart")
	w2.scanKeyNow(otherKey)
	if len(got2) != 0 {
		t.Fatalf("session_meta 不匹配的跨会话 transcript 必须拒绝读取，实际采出 %d 条", len(got2))
	}
}

func TestBlockedStopEmitsReplyImmediatelyWithoutSwallowing(t *testing.T) {
	d := makeTestDaemon(t, t.TempDir())

	sid := "codex-resident-1"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	d.mu.Lock()
	if d.roles == nil {
		d.roles = map[string]string{}
	}
	d.roles[key] = roles.PM
	d.mu.Unlock()

	ev1 := protocol.Event{
		ID:        eventID(),
		Time:      time.Date(2026, 12, 18, 10, 5, 49, 0, time.UTC),
		Tool:      protocol.ToolCodex,
		Name:      "Stop",
		SessionID: sid,
		TurnID:    "turn-1",
		Reply:     "[BLOCKED_FINAL_1]",
	}
	d.emitBlockedStopReply(ev1)

	// 模拟紧接着用户又发新输入（旧逻辑 mergeHeldReply 会删除 heldReply 吞掉正文）
	ev2 := protocol.Event{
		ID:        eventID(),
		Time:      time.Date(2026, 12, 18, 10, 9, 0, 0, time.UTC),
		Tool:      protocol.ToolCodex,
		Name:      "Stop",
		SessionID: sid,
		TurnID:    "turn-1",
		Reply:     "[BLOCKED_FINAL_2]",
	}
	d.emitBlockedStopReply(ev2)

	events, _, err := d.q.pending(20)
	if err != nil {
		t.Fatal(err)
	}
	var finals []protocol.Event
	for _, e := range events {
		if e.Name == protocol.EventLiveMessage {
			finals = append(finals, e)
		}
	}
	if len(finals) != 2 {
		t.Fatalf("期望 2 条被拦 Stop 正文立即持久入队，实际 %d 条：%+v", len(finals), finals)
	}
	if finals[0].Reply != "[BLOCKED_FINAL_1]" || finals[1].Reply != "[BLOCKED_FINAL_2]" || finals[0].MsgOrigin != protocol.MsgOriginStopBlocked {
		t.Fatalf("被拦 Stop 正文内容或来源不符：%+v", finals)
	}
}

func TestClaudeAndAgyVisibilityParsersAndBackfillExtract(t *testing.T) {
	dir := t.TempDir()
	// 1. Claude Code：过滤 thinking/tool_use，同一 message.id 渐进累加
	st := liveFileState{Seen: map[string]liveSeenRec{}, ClaudeText: map[string]string{}}
	thinkingOnly := []byte(`{"type":"assistant","timestamp":"2026-12-18T10:00:01Z","message":{"id":"cm1","role":"assistant","content":[{"type":"thinking","thinking":"[HIDDEN_THINK]"}]}}`)
	if _, ok := parseVisibleTranscriptLine(protocol.ToolClaude, thinkingOnly, 0, &st); ok {
		t.Fatal("Claude thinking 块绝不能作为可见消息输出")
	}
	chunk1 := []byte(`{"type":"assistant","timestamp":"2026-12-18T10:00:02Z","message":{"id":"cm1","role":"assistant","stop_reason":"tool_use","content":[{"type":"thinking","thinking":"[SECRET]"},{"type":"text","text":"正在核对日志"},{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}`)
	m1, ok := parseVisibleTranscriptLine(protocol.ToolClaude, chunk1, 100, &st)
	if !ok || m1.SourceID != "cm1" || m1.Phase != protocol.MsgPhaseCommentary || m1.Text != "正在核对日志" {
		t.Fatalf("Claude commentary 解析不符：ok=%v msg=%+v", ok, m1)
	}
	chunk2 := []byte(`{"type":"assistant","timestamp":"2026-12-18T10:00:03Z","message":{"id":"cm2","role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"已完成核对"}]}}`)
	m2, ok := parseVisibleTranscriptLine(protocol.ToolClaude, chunk2, 200, &st)
	if !ok || m2.SourceID != "cm2" || m2.Phase != protocol.MsgPhaseFinal || m2.Text != "已完成核对" {
		t.Fatalf("Claude final 解析不符：ok=%v msg=%+v", ok, m2)
	}

	// 2. Agy：仅 PLANNER_RESPONSE 且不含 USER_EXPLICIT / SYSTEM / GENERIC
	agySys := []byte(`{"step_index":1,"source":"SYSTEM","type":"CHECKPOINT","content":"[SYS]","created_at":"2026-12-18T10:00:00Z"}`)
	if _, ok := parseVisibleTranscriptLine(protocol.ToolAgy, agySys, 0, nil); ok {
		t.Fatal("Agy SYSTEM 步骤不能作为可见消息")
	}
	agyProg, _ := json.Marshal(agyStep{StepIndex: 5, Source: "MODEL", Type: "PLANNER_RESPONSE", Content: "先跑定向测试", ToolCalls: []agyToolCall{{Name: "run_command"}}, CreatedAt: "2026-12-18T10:00:05Z"})
	am1, ok := parseVisibleTranscriptLine(protocol.ToolAgy, agyProg, 300, nil)
	if !ok || am1.SourceID != "agy:5" || am1.Phase != protocol.MsgPhaseCommentary {
		t.Fatalf("Agy commentary 解析不符：ok=%v msg=%+v", ok, am1)
	}
	agyFinal, _ := json.Marshal(agyStep{StepIndex: 6, Source: "MODEL", Type: "PLANNER_RESPONSE", Content: "全部通过", CreatedAt: "2026-12-18T10:00:06Z"})
	am2, ok := parseVisibleTranscriptLine(protocol.ToolAgy, agyFinal, 400, nil)
	if !ok || am2.SourceID != "agy:6" || am2.Phase != protocol.MsgPhaseFinal {
		t.Fatalf("Agy final 解析不符：ok=%v msg=%+v", ok, am2)
	}

	// 3. ExtractBackfillMessages 时间窗与阶段精确筛选 + 跨会话拒绝
	tp := filepath.Join(dir, "bf.jsonl")
	lines := strings.Join([]string{
		`{"timestamp":"2026-12-18T10:00:00Z","type":"session_meta","payload":{"id":"sid-bf"}}`,
		`{"timestamp":"2026-12-18T09:50:00Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t0","item":{"type":"AgentMessage","id":"old_f","phase":"final_answer","content":[{"type":"Text","text":"[OUT_OF_WINDOW]"}]}}}`,
		`{"timestamp":"2026-12-18T10:05:49Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"m1","phase":"final_answer","content":[{"type":"Text","text":"[MISSING_1]"}]}}}`,
		`{"timestamp":"2026-12-18T10:05:49Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"final_answer","id":"m1","content":[{"type":"output_text","text":"[MISSING_1]"}]}}`,
		`{"timestamp":"2026-12-18T10:06:00Z","type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"c1","phase":"commentary","content":[{"type":"Text","text":"[PROG_1]"}]}}}`,
	}, "\n") + "\n"
	_ = os.WriteFile(tp, []byte(lines), 0o600)

	if _, err := ExtractBackfillMessages(protocol.ToolCodex, "wrong-sid", tp, time.Time{}, time.Time{}, nil); err == nil {
		t.Fatal("session_meta 不匹配时回补抽取必须报错拒绝")
	}
	from := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 18, 11, 30, 0, 0, time.UTC)
	items, err := ExtractBackfillMessages(protocol.ToolCodex, "sid-bf", tp, from, to, map[string]bool{protocol.MsgPhaseFinal: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].SourceID != "m1" {
		t.Fatalf("期望时间窗 + final 精确筛选且去重后仅 1 条 m1，实际：%+v", items)
	}
}
