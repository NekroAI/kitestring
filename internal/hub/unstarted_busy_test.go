package hub

import (
	"context"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-479（D-6614）：接收方在忙（名下有进行中需求 / 子任务在跑 / 主调度名下有别的会话在做的进行中需求，且 30 分钟内有进展）时，
// 排着的待开始需求送达 2 小时内不提醒、不进待处理；超过 2 小时、30 分钟无进展、空闲或已结束时照旧兜底。
func TestUnstartedBusyExempt(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev, err := e.st.CreateDevice(ctx, "dev-r479", "hash-r479")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r479", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	save := func(x store.Session, role string) {
		t.Helper()
		x.Tool, x.SessionID, x.DeviceID, x.ProjectID = protocol.ToolClaude, x.Key, dev.ID, pid
		x.StartedAt, x.LastActiveAt = now.Add(-3*time.Hour), now
		if x.StateSince.IsZero() {
			x.StateSince = now.Add(-3 * time.Hour)
		}
		if err := e.st.SaveSession(ctx, x); err != nil {
			t.Fatal(err)
		}
		if role != "" {
			if _, err := e.st.SetRole(ctx, x.Key, role); err != nil {
				t.Fatal(err)
			}
		}
	}
	newReq := func(title, status string, link ...string) store.Requirement {
		t.Helper()
		r, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: title, Status: status, Priority: "P1"})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range link {
			if err := e.st.LinkSession(ctx, r.ID, k); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	// offer：指派给 key，送达时间记为 now
	offer := func(title, key string) store.Requirement {
		t.Helper()
		r := newReq(title, store.ReqReady)
		if err := e.st.SetOffered(ctx, r.ID, key); err != nil {
			t.Fatal(err)
		}
		if ok, err := e.st.SetOfferStage(ctx, r.ID, key, "offer_delivered_at", now); err != nil || !ok {
			t.Fatalf("记送达失败：%v %v", ok, err)
		}
		return r
	}
	get := func(r store.Requirement) store.Requirement {
		t.Helper()
		x, err := e.st.GetRequirement(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	expect := func(r store.Requirement, nudged, overdue bool, what string) {
		t.Helper()
		x := get(r)
		if (x.OfferNudgedAt != nil) != nudged || (x.OfferOverdueAt != nil) != overdue {
			t.Fatalf("%s：应 nudged=%v overdue=%v，实际 nudged=%v overdue=%v", what, nudged, overdue, x.OfferNudgedAt, x.OfferOverdueAt)
		}
	}
	at := func(d time.Duration) time.Time { return now.Add(d) }
	agent := func(id string, last time.Time) store.BgTask {
		return store.BgTask{ID: id, Kind: "agent", Label: "子任务", StartedAt: now.Add(-time.Minute), LastActionAt: &last}
	}

	// 1. 开发手上有进行中需求、运行中且一直有工具调用：送达 11 分钟、25 分钟都不提醒（忙碌豁免）；
	//    最后一次工具调用后 30 分钟没进展：照旧提醒，再过 10 分钟进待处理（30 分钟无进展兜底）
	tool := now
	save(store.Session{Key: "claude:r479-dev", State: store.StateRunning, LastToolAt: &tool}, roles.Dev)
	newReq("开发在做的", store.ReqInProgress, "claude:r479-dev")
	q1 := offer("排给开发的", "claude:r479-dev")
	e.h.StartSweep(ctx, at(11*time.Minute))
	expect(q1, false, false, "开发在忙，送达 11 分钟")
	e.h.StartSweep(ctx, at(25*time.Minute))
	expect(q1, false, false, "开发在忙，送达 25 分钟")
	e.h.StartSweep(ctx, at(31*time.Minute))
	expect(q1, true, false, "开发 30 分钟无进展")
	e.h.StartSweep(ctx, at(42*time.Minute))
	expect(q1, true, true, "开发 30 分钟无进展、提醒后再过 10 分钟")

	// 2. 主调度挂 ks wait 待命、名下没有进行中需求，但子任务在跑：算在忙，不提醒；
	//    子任务一直有动作也只豁免到送达后 2 小时，之后照旧提醒、再过 10 分钟进待处理
	save(store.Session{Key: "claude:r479-pm", State: store.StateParked, Parked: true, StateSince: now,
		Tasks: []store.BgTask{agent("a1", now)}}, roles.PM)
	q2 := offer("排给主调度的", "claude:r479-pm")
	e.h.StartSweep(ctx, at(11*time.Minute))
	expect(q2, false, false, "主调度待命、子任务在跑，送达 11 分钟")
	e.h.StartSweep(ctx, at(25*time.Minute))
	expect(q2, false, false, "主调度待命、子任务在跑，送达 25 分钟")
	save(store.Session{Key: "claude:r479-pm", State: store.StateParked, Parked: true, StateSince: now,
		Tasks: []store.BgTask{agent("a1", at(110*time.Minute))}}, roles.PM)
	e.h.StartSweep(ctx, at(119*time.Minute))
	expect(q2, false, false, "子任务仍有进展，送达不满 2 小时")
	e.h.StartSweep(ctx, at(121*time.Minute))
	expect(q2, true, false, "送达超 2 小时，照旧提醒")
	e.h.StartSweep(ctx, at(132*time.Minute))
	expect(q2, true, true, "送达超 2 小时，提醒后再过 10 分钟进待处理")

	// 3. 主调度待命、没有子任务，但名下有别的会话在做的进行中需求（复用 R-447 判断）且刚有状态变动：算在忙
	save(store.Session{Key: "claude:r479-pm2", State: store.StateParked, Parked: true, StateSince: now}, roles.PM)
	save(store.Session{Key: "claude:r479-dev2", State: store.StateRunning, LastToolAt: &tool, StateSince: now}, roles.Dev)
	newReq("开发二在做的", store.ReqInProgress, "claude:r479-dev2")
	q3 := offer("排给主调度二的", "claude:r479-pm2")
	e.h.StartSweep(ctx, at(11*time.Minute))
	expect(q3, false, false, "主调度名下有别的会话在做的进行中需求")

	// 4. 接收方空闲（即使名下挂着进行中需求、刚有工具调用）：照旧提醒
	save(store.Session{Key: "claude:r479-idle", State: store.StateIdle, LastToolAt: &tool, StateSince: now}, roles.Dev)
	newReq("空闲开发名下的", store.ReqInProgress, "claude:r479-idle")
	q4 := offer("排给空闲开发的", "claude:r479-idle")
	e.h.StartSweep(ctx, at(11*time.Minute))
	expect(q4, true, false, "接收方空闲")

	// 5. 接收方已结束（结束前子任务还在跑）：没法唤醒，直接进待处理
	end := now
	save(store.Session{Key: "claude:r479-ended", State: store.StateEnded, EndedAt: &end, LastToolAt: &tool, StateSince: now,
		Tasks: []store.BgTask{agent("a2", now)}}, roles.Dev)
	q5 := offer("排给已结束会话的", "claude:r479-ended")
	e.h.StartSweep(ctx, at(11*time.Minute))
	expect(q5, true, true, "接收方已结束")

	// 6. 待命、手上没活（没有进行中需求、没有子任务）：照旧提醒
	save(store.Session{Key: "claude:r479-free", State: store.StateParked, Parked: true, StateSince: now, LastToolAt: &tool}, roles.Dev)
	q6 := offer("排给手上没活的", "claude:r479-free")
	e.h.StartSweep(ctx, at(11*time.Minute))
	expect(q6, true, false, "待命且手上没活")
}

// receiverBusy 的子任务口径：子任务 30 分钟没有动作就不算在跑，也不算进展。
func TestReceiverBusySubagentQuiet(t *testing.T) {
	now := time.Now().UTC()
	old := now.Add(-40 * time.Minute)
	x := store.Session{Key: "k", State: store.StateParked, StateSince: old,
		Tasks: []store.BgTask{{ID: "a", Kind: "agent", StartedAt: old, LastActionAt: &old}}}
	if recentProgress(x, now) || len(liveAgentTasks(x, now)) != 0 {
		t.Fatal("子任务 40 分钟没动作：不算在跑、不算进展")
	}
	fresh := now.Add(-5 * time.Minute)
	x.Tasks[0].LastActionAt = &fresh
	if !recentProgress(x, now) || len(liveAgentTasks(x, now)) != 1 {
		t.Fatal("子任务 5 分钟前有动作：算在跑、算进展")
	}
	h := &Hub{}
	if !h.receiverBusy(context.Background(), x, nil, now) {
		t.Fatal("待命且子任务在跑：算在忙")
	}
	x.State = store.StateWaitReply
	if h.receiverBusy(context.Background(), x, nil, now) {
		t.Fatal("等你回复：不算在忙")
	}
}
