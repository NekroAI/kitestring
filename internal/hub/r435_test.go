package hub

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestSettingsTellCoalesceSeconds(t *testing.T) {
	e := newShareEnv(t)

	// 1. 默认值 20 秒
	var sv SettingsView
	e.do(e.owner, "GET", "/api/settings", nil, &sv, 200)
	if sv.TellCoalesceSeconds != defaultTellCoalesceSeconds {
		t.Fatalf("默认 tell_coalesce_seconds 应为 %d，得到 %d", defaultTellCoalesceSeconds, sv.TellCoalesceSeconds)
	}

	baseBody := func(extra map[string]any) map[string]any {
		m := map[string]any{
			"public_url":       "",
			"ai":               map[string]any{},
			"summary_base_url": "",
			"summary_model":    "",
			"notify_default":   map[string]any{},
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// 2. 更新为 15 秒并持久化
	e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{"tell_coalesce_seconds": 15}), &sv, 200)
	if sv.TellCoalesceSeconds != 15 {
		t.Fatalf("更新为 15 秒后应返回 15，得到 %d", sv.TellCoalesceSeconds)
	}

	// 3. 省略字段保持当前值
	e.do(e.owner, "PUT", "/api/settings", baseBody(nil), &sv, 200)
	if sv.TellCoalesceSeconds != 15 {
		t.Fatalf("未传 tell_coalesce_seconds 时应保持 15，得到 %d", sv.TellCoalesceSeconds)
	}

	// 4. 显式设为 0（关闭合并，立即唤醒）
	e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{"tell_coalesce_seconds": 0}), &sv, 200)
	if sv.TellCoalesceSeconds != 0 {
		t.Fatalf("设为 0 后应返回 0，得到 %d", sv.TellCoalesceSeconds)
	}

	// 5. 越界拒绝（huma schema 返回 422 或 handler 返回 400）
	for _, bad := range []int{-1, 121} {
		e.do(e.owner, "PUT", "/api/settings", baseBody(map[string]any{"tell_coalesce_seconds": bad}), nil, 422)
	}
}

func TestStaleDeliveredUnlinkedCapAndAdviceTruncate(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir() + "/hub.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))

	now := time.Now()
	oldTime := now.Add(-8 * time.Hour)
	recentTime := now.Add(-10 * time.Minute)

	// 1. 构造 2 条超龄（>6h）+ 8 条近期未关联需求的已送达决策，以及 1 条关联进行中需求的已送达决策
	r, err := st.CreateRequirement(ctx, store.Requirement{Title: "进行中需求", Status: store.ReqInProgress})
	if err != nil {
		t.Fatal(err)
	}

	var list []store.Decision
	for i := 1; i <= 2; i++ {
		at := oldTime.Add(time.Duration(i) * time.Minute)
		list = append(list, store.Decision{
			ID: fmt.Sprintf("old-%d", i), SessionKey: "claude:s1", Kind: store.KindDecision,
			Status: store.DecDelivered, DeliveredAt: &at, Answer: "旧结论",
		})
	}
	for i := 1; i <= 8; i++ {
		at := recentTime.Add(time.Duration(i) * time.Second)
		list = append(list, store.Decision{
			ID: fmt.Sprintf("rec-%d", i), SessionKey: "claude:s1", Kind: store.KindDecision,
			Status: store.DecDelivered, DeliveredAt: &at, Answer: fmt.Sprintf("近期结论-%d", i),
		})
	}
	linkedAt := now.Add(-12 * time.Hour)
	list = append(list, store.Decision{
		ID: "linked-1", SessionKey: "claude:s1", Kind: store.KindDecision, RequirementID: r.ID,
		Status: store.DecDelivered, DeliveredAt: &linkedAt, Answer: "关联需求仍进行中",
	})

	stale := h.staleDelivered(ctx, list)
	// 2 条超龄均应标为 stale
	for i := 1; i <= 2; i++ {
		if !stale[fmt.Sprintf("old-%d", i)] {
			t.Fatalf("超过 %v 的未关联需求旧决策 old-%d 应被收口", unlinkedRedeliverWindow, i)
		}
	}
	// 8 条近期未关联决策中，最老的 3 条（rec-1..3）应标为 stale，最新的 5 条（rec-4..8）保留
	for i := 1; i <= 3; i++ {
		if !stale[fmt.Sprintf("rec-%d", i)] {
			t.Fatalf("超出条数上限（%d）的较早未关联决策 rec-%d 应被收口", unlinkedRedeliverLimit, i)
		}
	}
	for i := 4; i <= 8; i++ {
		if stale[fmt.Sprintf("rec-%d", i)] {
			t.Fatalf("最近 %d 条内的未关联决策 rec-%d 应保留", unlinkedRedeliverLimit, i)
		}
	}
	if stale["linked-1"] {
		t.Fatal("关联进行中需求的决策不应被未关联上限误收口")
	}

	// 2. 验证 pushDecisions 截断过长的 feedback.Advice
	dev, err := st.CreateDevice(ctx, "mac", "tok-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(ctx, store.Session{Key: "claude:s1", DeviceID: dev.ID, Tool: protocol.ToolClaude, State: store.StateRunning}); err != nil {
		t.Fatal(err)
	}
	longAdvice := "主助理的验收建议（不是用户原话）：" + strings.Repeat("这是很长的退回细节说明文字", 30)
	if _, err := st.CreateDecision(ctx, store.Decision{
		Kind: store.KindFeedback, SessionKey: "claude:s1", RequirementID: r.ID,
		Question: r.Title, Answer: "退回修改", Context: longAdvice,
	}); err != nil {
		t.Fatal(err)
	}
	ch := make(chan protocol.Envelope, 4)
	h.mu.Lock()
	h.conns[dev.ID] = &deviceConn{dev: dev, out: ch}
	h.mu.Unlock()

	h.pushDecisions(ctx, dev.ID)
	select {
	case env := <-ch:
		if len(env.Decisions) != 1 {
			t.Fatalf("期望下发 1 条退回反馈，得到 %d 条", len(env.Decisions))
		}
		gotAdv := env.Decisions[0].Advice
		if utf8.RuneCountInString(gotAdv) > maxFeedbackAdviceChars+2 {
			t.Fatalf("feedback.Advice 应截断到约 %d 字内，实际 %d 字：%q", maxFeedbackAdviceChars, utf8.RuneCountInString(gotAdv), gotAdv)
		}
		if !strings.HasPrefix(gotAdv, "主助理的验收建议") {
			t.Fatalf("截断后应保留前缀，得到：%q", gotAdv)
		}
	case <-time.After(time.Second):
		t.Fatal("未收到 pushDecisions 下行")
	}
}
