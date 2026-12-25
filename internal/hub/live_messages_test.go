package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestLiveMessagesMultiFinalNoStopCrossTurnAndStateSemantics(t *testing.T) {
	e := newR627Env(t)
	ctx := context.Background()
	sid := "01a283e1-iso-7253-8396-830fce338908"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	t0 := time.Date(2026, 12, 18, 10, 4, 17, 0, time.UTC)

	// 订阅 broker 验证 session_msg 0ms 直推
	sub := &sub{ch: make(chan string, 32)}
	e.h.broker.mu.Lock()
	e.h.broker.subs[sub] = struct{}{}
	e.h.broker.mu.Unlock()
	defer func() {
		e.h.broker.mu.Lock()
		delete(e.h.broker.subs, sub)
		e.h.broker.mu.Unlock()
	}()

	ingest := func(ev protocol.Event) {
		t.Helper()
		if ev.ID == "" {
			ev.ID = protocol.NewID()
		}
		ev.Tool = protocol.ToolCodex
		ev.SessionID = sid
		ev.Cwd = "/repo/kitestring"
		if err := e.h.ingest(ctx, e.dev, ev); err != nil {
			t.Fatalf("ingest %s failed: %v", ev.Name, err)
		}
	}

	// 1. 用户输入 #1 开启 turn-shared
	ingest(protocol.Event{Name: "UserPromptSubmit", TurnID: "turn-shared", Time: t0, Prompt: "[USER_INPUT_1]", Instance: "100@a"})
	// 2. commentary + final #1（无 Stop！）
	ingest(protocol.Event{Name: protocol.EventLiveMessage, TurnID: "turn-shared", Time: t0.Add(17 * time.Second), MsgID: "msg_c1", MsgPhase: protocol.MsgPhaseCommentary, MsgSeq: 1, Reply: "[PROGRESS_1]", Instance: "100@a"})
	ingest(protocol.Event{Name: protocol.EventLiveMessage, TurnID: "turn-shared", Time: t0.Add(92 * time.Second), MsgID: "msg_f1", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 2, Reply: "[FINAL_1]", Instance: "100@a"})

	// 验证状态机未被改变（仍在 running，未提前结束）
	sess, err := e.h.store.GetSession(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if sess.State != store.StateRunning {
		t.Fatalf("无 Stop 的实时消息不应改变运行状态，得到 %s", sess.State)
	}

	// 3. 同一 turn_id 下用户插话输入 #2，再连续产生 3 条 final（无 Stop）+ ks wait（不吞正文不改待命）
	t2 := t0.Add(146 * time.Second)
	ingest(protocol.Event{Name: "UserPromptSubmit", TurnID: "turn-shared", Time: t2, Prompt: "[USER_INPUT_2]", Instance: "100@a"})
	ingest(protocol.Event{Name: protocol.EventLiveMessage, TurnID: "turn-shared", Time: t2.Add(137 * time.Second), MsgID: "msg_f2", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 3, Reply: "[FINAL_2]", Instance: "100@a"})
	until := t2.Add(8 * time.Hour)
	ingest(protocol.Event{Name: protocol.EventWait, Time: t2.Add(150 * time.Second), Until: &until, Instance: "100@a"})
	// 待命期间到达迟到/渐进更新的同条消息：绝不破坏 Parked 待命状态
	ingest(protocol.Event{Name: protocol.EventLiveMessage, TurnID: "turn-shared", Time: t2.Add(137 * time.Second), MsgID: "msg_f2", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 3, Reply: "[FINAL_2] 补充完成", Instance: "100@a"})
	sessAfterWait, _ := e.h.store.GetSession(ctx, key)
	if sessAfterWait.State != store.StateParked || !sessAfterWait.Parked {
		t.Fatalf("实时消息绝不能破坏 ks wait 待命状态，得到 state=%s parked=%v", sessAfterWait.State, sessAfterWait.Parked)
	}
	// 同轮继续产生第 3、4 条 final（仍无 Stop），测试乱序到达（先到 f4，再到 f3）
	ingest(protocol.Event{Name: protocol.EventLiveMessage, TurnID: "turn-shared", Time: t2.Add(4769 * time.Second), MsgID: "msg_f4", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 5, Reply: "[FINAL_4]", Instance: "100@a"})
	ingest(protocol.Event{Name: protocol.EventLiveMessage, TurnID: "turn-shared", Time: t2.Add(2794 * time.Second), MsgID: "msg_f3", MsgPhase: protocol.MsgPhaseFinal, MsgSeq: 4, Reply: "[FINAL_3]", Instance: "100@a"})

	// 验证 sessionTurns 精确归属轮次与有序去重
	out, err := e.h.sessionTurns(ctx, key, time.Time{}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Body.Turns) != 2 {
		t.Fatalf("期望 2 轮，实际 %d 轮", len(out.Body.Turns))
	}
	turn1 := out.Body.Turns[0]
	if len(turn1.Messages) != 2 || turn1.Messages[0].SourceID != "msg_c1" || turn1.Messages[1].SourceID != "msg_f1" {
		t.Fatalf("第 1 轮应准确归属 msg_c1 和 msg_f1，实际：%+v", turn1.Messages)
	}
	if turn1.End != nil {
		t.Fatal("无 Stop 的轮次不应伪造 End")
	}
	turn2 := out.Body.Turns[1]
	if len(turn2.Messages) != 3 {
		t.Fatalf("第 2 轮应含 3 条无 Stop final（msg_f2/f3/f4），实际 %d 条：%+v", len(turn2.Messages), turn2.Messages)
	}
	if turn2.Messages[0].SourceID != "msg_f2" || turn2.Messages[0].Text != "[FINAL_2] 补充完成" ||
		turn2.Messages[1].SourceID != "msg_f3" || turn2.Messages[2].SourceID != "msg_f4" {
		t.Fatalf("第 2 轮消息顺序或同条渐进更新不符：%+v", turn2.Messages)
	}

	// 验证 SSE 通道立即收到了 session_msg 直推事件
	gotMsgSSE := 0
	for {
		select {
		case raw := <-sub.ch:
			if len(raw) > 0 && (raw[:18] == "event: session_msg") {
				gotMsgSSE++
			}
		default:
			goto doneDrain
		}
	}
doneDrain:
	if gotMsgSSE < 6 {
		t.Fatalf("期望至少收到 6 条 session_msg 直推事件，实际 %d", gotMsgSSE)
	}
}

func TestBackfillDryRunIdempotentAndPreservesExisting(t *testing.T) {
	e := newR627Env(t)
	ctx := context.Background()
	sid := "01a283e1-bf-7253-8396-830fce338908"
	key := protocol.SessionKey(protocol.ToolCodex, sid)
	tBase := time.Date(2026, 12, 18, 10, 2, 0, 0, time.UTC)

	// 建立会话，并模拟 1 条已存在的历史 Stop 回复 + 1 条已存在的实时消息
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolCodex, SessionID: sid, Name: "UserPromptSubmit", TurnID: "t0", Time: tBase, Prompt: "[P0]", Cwd: "/repo/kitestring"})
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolCodex, SessionID: sid, Name: "Stop", TurnID: "t0", Time: tBase.Add(58 * time.Second), Reply: "[EXISTING_STOP_REPLY]", Cwd: "/repo/kitestring"})
	_ = e.h.ingest(ctx, e.dev, protocol.Event{ID: protocol.NewID(), Tool: protocol.ToolCodex, SessionID: sid, Name: protocol.EventLiveMessage, TurnID: "t1", Time: tBase.Add(154 * time.Second), MsgID: "msg_c_exist", MsgPhase: protocol.MsgPhaseCommentary, Reply: "[EXISTING_LIVE_COMMENTARY]", Cwd: "/repo/kitestring"})

	// 构造 6 条候选：2 条已存在 + 4 条对应卡上 4 个缺失时点的 final_answer
	candidates := []protocol.BackfillMessage{
		{SourceID: "msg_stop_0", TurnID: "t0", Phase: protocol.MsgPhaseFinal, Seq: 1, At: tBase.Add(58 * time.Second), Text: "[EXISTING_STOP_REPLY]"},
		{SourceID: "msg_c_exist", TurnID: "t1", Phase: protocol.MsgPhaseCommentary, Seq: 2, At: tBase.Add(154 * time.Second), Text: "[SHOULD_NOT_OVERWRITE]"},
		{SourceID: "msg_missing_1", TurnID: "t1", Phase: protocol.MsgPhaseFinal, Seq: 3, At: time.Date(2026, 12, 18, 10, 5, 49, 0, time.UTC), Text: "[MISSING_FINAL_180549]"},
		{SourceID: "msg_missing_2", TurnID: "t1", Phase: protocol.MsgPhaseFinal, Seq: 4, At: time.Date(2026, 12, 18, 10, 9, 0, 0, time.UTC), Text: "[MISSING_FINAL_180900]"},
		{SourceID: "msg_missing_3", TurnID: "t1", Phase: protocol.MsgPhaseFinal, Seq: 5, At: time.Date(2026, 12, 18, 10, 53, 17, 0, time.UTC), Text: "[MISSING_FINAL_185317]"},
		{SourceID: "msg_missing_4", TurnID: "t1", Phase: protocol.MsgPhaseFinal, Seq: 6, At: time.Date(2026, 12, 18, 11, 26, 12, 0, time.UTC), Text: "[MISSING_FINAL_192612]"},
	}

	// 1. 预演（dry_run=true）：精确检出 4 条缺失、2 条跳过、0 写入
	var dry protocol.BackfillResult
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/"+key+"/messages/backfill", map[string]any{
		"dry_run":  true,
		"from":     "2026-12-18T18:00:00+08:00",
		"to":       "2026-12-18T19:35:00+08:00",
		"phases":   []string{"final", "commentary"},
		"messages": candidates,
	}, &dry, http.StatusOK)
	if !dry.DryRun || dry.MissingCount != 4 || dry.SkippedExisting != 2 || dry.InsertedCount != 0 {
		b, _ := json.Marshal(dry)
		t.Fatalf("预演结果不符：%s", b)
	}

	// 2. 首次执行回补（dry_run=false）：写入 4 条，保留已有正文不被覆盖
	var apply1 protocol.BackfillResult
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/"+key+"/messages/backfill", map[string]any{
		"dry_run":  false,
		"messages": candidates,
	}, &apply1, http.StatusOK)
	if apply1.DryRun || apply1.InsertedCount != 4 || apply1.SkippedExisting != 2 {
		b, _ := json.Marshal(apply1)
		t.Fatalf("首次回补结果不符：%s", b)
	}
	msgs, err := e.h.store.TurnMessages(ctx, key, time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Fatalf("期望库内共 5 条 turn_messages（1 条原 commentary + 4 条回补 final），实际 %d 条", len(msgs))
	}
	if msgs[0].SourceID != "msg_c_exist" || msgs[0].Text != "[EXISTING_LIVE_COMMENTARY]" {
		t.Fatalf("回补不得覆盖已有正文，实际：%+v", msgs[0])
	}

	// 3. 第二次回补：零新增！
	var apply2 protocol.BackfillResult
	e.do(e.agent, http.MethodPost, "/api/agent/sessions/"+key+"/messages/backfill", map[string]any{
		"dry_run":  false,
		"messages": candidates,
	}, &apply2, http.StatusOK)
	if apply2.InsertedCount != 0 || apply2.MissingCount != 0 || apply2.SkippedExisting != 6 {
		b, _ := json.Marshal(apply2)
		t.Fatalf("第二次回补必须零新增，实际：%s", b)
	}
}

func TestMidWebSplitTurnAttachesPostSplitLiveMessagesAndPromptWakeDefault(t *testing.T) {
	e := newR627Env(t)
	ctx := context.Background()
	sid := "01a283e1-split-7253-8396-830fce338908"
	key := protocol.SessionKey(protocol.ToolAgy, sid)
	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	sub := &sub{ch: make(chan string, 32)}
	e.h.broker.mu.Lock()
	e.h.broker.subs[sub] = struct{}{}
	e.h.broker.mu.Unlock()
	defer func() {
		e.h.broker.mu.Lock()
		delete(e.h.broker.subs, sub)
		e.h.broker.mu.Unlock()
	}()

	// 1. 自动唤醒无显式 wake 字段时，SSE session_msg(prompt) 应兜底 wake="bg"（与 turns.go 一致）
	if err := e.h.ingest(ctx, e.dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolAgy,
		SessionID: sid,
		Name:      "UserPromptSubmit",
		Source:    protocol.SourceAuto,
		TurnID:    "turn-agy-1",
		Time:      t0,
		Cwd:       "/repo/kitestring",
	}); err != nil {
		t.Fatal(err)
	}

	gotWake := ""
	for {
		select {
		case raw := <-sub.ch:
			const prefix = "event: session_msg\ndata: "
			if len(raw) > len(prefix) && raw[:len(prefix)] == prefix {
				var p SessionMsgPush
				if json.Unmarshal([]byte(raw[len(prefix):]), &p) == nil && p.Kind == "prompt" && p.Prompt != nil {
					gotWake = p.Prompt.Wake
				}
			}
		default:
			goto checkedWake
		}
	}
checkedWake:
	if gotWake != protocol.WakeBg {
		t.Fatalf("SSE prompt(wake) 应兜底 %q 以对齐 /turns，实际 %q", protocol.WakeBg, gotWake)
	}

	// 2. 运行中收到一条经 ACP 插话送达的网页消息（DeliveredTurn=acp-prompt），placeMidWeb 会拆出 web:<act.ID> 半轮
	if err := e.h.ingest(ctx, e.dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolAgy,
		SessionID: sid,
		Name:      protocol.EventLiveMessage,
		TurnID:    "turn-agy-1",
		Time:      t0.Add(5 * time.Second),
		MsgID:     "agy:1",
		MsgPhase:  protocol.MsgPhaseCommentary,
		MsgSeq:    1,
		Reply:     "插话前的进展",
		Cwd:       "/repo/kitestring",
	}); err != nil {
		t.Fatal(err)
	}

	d, err := e.h.store.CreateDecision(ctx, store.Decision{
		Kind:       store.KindNote,
		SessionKey: key,
		Question:   store.WebReplyQuestion,
		Answer:     "重新开一下 codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	delivAt := t0.Add(20 * time.Second)
	if _, err := e.h.store.MarkDelivered(ctx, d.ID, key, acpPromptTurn, delivAt); err != nil {
		t.Fatal(err)
	}

	// 3. 插话之后、仍携带原 turn_id="turn-agy-1" 的 live 消息应归属到拆出的 web:<d.ID> 半轮（用户气泡下方）
	if err := e.h.ingest(ctx, e.dev, protocol.Event{
		ID:        protocol.NewID(),
		Tool:      protocol.ToolAgy,
		SessionID: sid,
		Name:      protocol.EventLiveMessage,
		TurnID:    "turn-agy-1",
		Time:      t0.Add(30 * time.Second),
		MsgID:     "agy:2",
		MsgPhase:  protocol.MsgPhaseFinal,
		MsgSeq:    2,
		Reply:     "已重新拉起 codex",
		Cwd:       "/repo/kitestring",
	}); err != nil {
		t.Fatal(err)
	}

	out, err := e.h.sessionTurns(ctx, key, time.Time{}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Body.Turns) != 2 {
		t.Fatalf("期望拆分为 2 段轮次，实际 %d", len(out.Body.Turns))
	}
	if len(out.Body.Turns[0].Messages) != 1 || out.Body.Turns[0].Messages[0].SourceID != "agy:1" {
		t.Fatalf("前半轮只应包含插话前消息 agy:1，实际：%+v", out.Body.Turns[0].Messages)
	}
	if out.Body.Turns[1].ID != "web:"+d.ID {
		t.Fatalf("后半轮 ID 应为 web:%s，实际 %q", d.ID, out.Body.Turns[1].ID)
	}
	if len(out.Body.Turns[1].Messages) != 1 || out.Body.Turns[1].Messages[0].SourceID != "agy:2" {
		t.Fatalf("插话后携带原 turn_id 的消息 agy:2 应归属拆出的后半轮，实际：%+v", out.Body.Turns[1].Messages)
	}
}
