package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-537 / R-624：主调度接任（ks role pm）及 ks relay 定向接棒时，上一任名下进行中 / 受阻需求自动关联到接任会话，
// 接手概览单列「上一任手上的需求」，并清除无会话处理标记；
// 开发上线（ks role dev）无论旧开发是否写过交接，都不接任上一个开发、不接手别人名下需求（R-624）。
func TestRoleTakeoverTransfersActiveReqs(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	devToken := "kst_r537-token"
	dev, err := e.st.CreateDevice(ctx, "dev-r537", HashToken(devToken))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r537", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	save := func(x store.Session, role string) {
		t.Helper()
		x.Tool, x.SessionID, x.DeviceID, x.ProjectID = protocol.ToolClaude, x.Key, dev.ID, pid
		x.StartedAt, x.LastActiveAt = now.Add(-2*time.Hour), now
		if x.StateSince.IsZero() {
			x.StateSince = now.Add(-2 * time.Hour)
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
	newReq := func(title, status string, links ...string) store.Requirement {
		t.Helper()
		r, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: title, Status: status, Priority: "P1"})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range links {
			if err := e.st.LinkSession(ctx, r.ID, k); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	callRole := func(key, role string) roleOut {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"session_key": key, "role": role})
		req := httptest.NewRequest(http.MethodPost, "/api/agent/sessions/role", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+devToken)
		w := httptest.NewRecorder()
		e.h.Handler(nil).ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /api/agent/sessions/role %s %s -> %d %s", key, role, w.Code, w.Body.String())
		}
		var out roleOut
		if err := json.Unmarshal(w.Body.Bytes(), &out.Body); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// 1. 原主调度下线 / 结束（未写交接），名下有进行中、受阻、待开始、已完成 4 条需求；进行中那条已标无会话处理超时
	endedAt := now.Add(-1 * time.Hour)
	save(store.Session{Key: "claude:old-pm", Name: "原主调度", State: store.StateEnded, EndedAt: &endedAt}, roles.PM)
	save(store.Session{Key: "claude:new-pm", Name: "新主调度", State: store.StateRunning}, "")
	rProg := newReq("进行中的移动端修复", store.ReqInProgress, "claude:old-pm")
	rBlk := newReq("受阻的增量推送", store.ReqBlocked, "claude:old-pm")
	_ = e.st.SetBlockedOn(ctx, rBlk.ID, "D-99", "等待用户确认方案")
	rReady := newReq("待开始需求", store.ReqReady, "claude:old-pm")
	rDone := newReq("已完成需求", store.ReqDone, "claude:old-pm")
	if ok, err := e.st.SetNoOwnerStage(ctx, rProg.ID, "no_owner_overdue_at", now.Add(-10*time.Minute)); err != nil || !ok {
		t.Fatalf("SetNoOwnerStage failed: ok=%v err=%v", ok, err)
	}

	outPM := callRole("claude:new-pm", roles.PM)
	if !strings.Contains(outPM.Body.Prompt, "### 上一任手上的需求（已自动关联给你）") {
		t.Fatalf("新主调度接手概览应单列上一任手上的需求：\n%s", outPM.Body.Prompt)
	}
	if !strings.Contains(outPM.Body.Prompt, rProg.Code) || !strings.Contains(outPM.Body.Prompt, rBlk.Code) || !strings.Contains(outPM.Body.Prompt, "等待用户确认方案") {
		t.Fatalf("新主调度接手概览缺少转交的需求详情：\n%s", outPM.Body.Prompt)
	}
	gotProg, _ := e.st.GetRequirement(ctx, rProg.ID)
	gotBlk, _ := e.st.GetRequirement(ctx, rBlk.ID)
	gotReady, _ := e.st.GetRequirement(ctx, rReady.ID)
	gotDone, _ := e.st.GetRequirement(ctx, rDone.ID)
	if !slices.Contains(gotProg.Sessions, "claude:new-pm") || !slices.Contains(gotProg.Sessions, "claude:old-pm") {
		t.Fatalf("进行中需求应自动关联新主调度且保留旧会话历史：%+v", gotProg.Sessions)
	}
	if gotProg.NoOwnerOverdueAt != nil || gotProg.NoOwnerNotifiedAt != nil {
		t.Fatalf("接任后应清除无会话处理超时标记：overdue=%v notified=%v", gotProg.NoOwnerOverdueAt, gotProg.NoOwnerNotifiedAt)
	}
	if !slices.Contains(gotBlk.Sessions, "claude:new-pm") {
		t.Fatalf("受阻需求应自动关联新主调度：%+v", gotBlk.Sessions)
	}
	if slices.Contains(gotReady.Sessions, "claude:new-pm") || slices.Contains(gotDone.Sessions, "claude:new-pm") {
		t.Fatalf("待开始 / 已完成需求不应随接任自动转交：ready=%v done=%v", gotReady.Sessions, gotDone.Sessions)
	}

	// 2. 开发无交接直接 ks role dev：不自动接手已结束旧开发名下的需求（Aide 裁定 1B）
	save(store.Session{Key: "claude:old-dev", Name: "旧开发", State: store.StateEnded, EndedAt: &endedAt}, roles.Dev)
	save(store.Session{Key: "claude:fresh-dev", Name: "新开开发", State: store.StateRunning}, "")
	rDev := newReq("旧开发手上的卡", store.ReqInProgress, "claude:old-dev")
	outFresh := callRole("claude:fresh-dev", roles.Dev)
	if strings.Contains(outFresh.Body.Prompt, "上一任手上的需求") {
		t.Fatalf("无交接新开开发不应列出上一任手上的需求：\n%s", outFresh.Body.Prompt)
	}
	gotDev, _ := e.st.GetRequirement(ctx, rDev.ID)
	if slices.Contains(gotDev.Sessions, "claude:fresh-dev") {
		t.Fatalf("无交接新开开发不应自动关联旧开发需求：%+v", gotDev.Sessions)
	}

	// 3. 开发通过 handoff_write 写交接后，新开发 ks role dev 上线（R-624）：
	//    不再接任上一任开发，不显示交接、不降级旧开发、不自动转交旧开发名下需求，只报到并列出当前在线情况
	save(store.Session{Key: "claude:hand-dev", Name: "交接开发", State: store.StateParked}, roles.Dev)
	save(store.Session{Key: "claude:take-dev", Name: "新上线开发", State: store.StateRunning}, "")
	rHandProg := newReq("交接中的开发卡", store.ReqInProgress, "claude:hand-dev")
	rHandBlk := newReq("交接中的受阻卡", store.ReqBlocked, "claude:hand-dev")
	hdDev, err := e.st.WriteHandoff(ctx, pid, roles.Dev, "claude:hand-dev", store.Handoff{Doing: "写到一半", Caveats: "别碰旧分支"})
	if err != nil {
		t.Fatal(err)
	}
	outTakeDev := callRole("claude:take-dev", roles.Dev)
	if outTakeDev.Body.Handoff || len(outTakeDev.Body.Demoted) != 0 {
		t.Fatalf("新开发上线不应接任交接或降级其他开发：handoff=%v demoted=%v", outTakeDev.Body.Handoff, outTakeDev.Body.Demoted)
	}
	for _, forbidden := range []string{"## 交接", "上一任开发", "写到一半", "别碰旧分支", "上一任手上的需求", "## 接手概览"} {
		if strings.Contains(outTakeDev.Body.Prompt, forbidden) {
			t.Fatalf("新开发上线输出不应包含 %q：\n%s", forbidden, outTakeDev.Body.Prompt)
		}
	}
	for _, want := range []string{"## 上线概览", "### 当前在线", "开发 claude:hand-dev", "开发 claude:take-dev（你）"} {
		if !strings.Contains(outTakeDev.Body.Prompt, want) {
			t.Fatalf("新开发上线输出应包含 %q：\n%s", want, outTakeDev.Body.Prompt)
		}
	}
	if oldDev, _ := e.st.GetSession(ctx, "claude:hand-dev"); oldDev.Role != roles.Dev || oldDev.RetiredAt != nil {
		t.Fatalf("新开发上线不应卸下或退场原有开发：role=%q retired=%v", oldDev.Role, oldDev.RetiredAt)
	}
	if gotHD, _ := e.st.GetHandoff(ctx, hdDev.ID); gotHD.Status != store.HandoffWritten || gotHD.TakenBy != "" {
		t.Fatalf("旧开发的交接不应被新开发自动认领：status=%q takenBy=%q", gotHD.Status, gotHD.TakenBy)
	}
	if g, _ := e.st.GetRequirement(ctx, rHandProg.ID); slices.Contains(g.Sessions, "claude:take-dev") || !slices.Contains(g.Sessions, "claude:hand-dev") {
		t.Fatalf("新开发上线不应自动关联旧开发进行中需求：%+v", g.Sessions)
	}
	if g, _ := e.st.GetRequirement(ctx, rHandBlk.ID); slices.Contains(g.Sessions, "claude:take-dev") || !slices.Contains(g.Sessions, "claude:hand-dev") {
		t.Fatalf("新开发上线不应自动关联旧开发受阻需求：%+v", g.Sessions)
	}

	// 4. ks relay 定向交接接棒（开发）：接棒后清除无会话处理标记，接手概览单列上一任手上的需求
	save(store.Session{Key: "claude:relay-dev-1", Name: "接力开发1", State: store.StateRunning}, roles.Dev)
	save(store.Session{Key: "claude:relay-dev-2", Name: "接力开发2", State: store.StateRunning}, "")
	rRelay := newReq("接力换班中的卡", store.ReqInProgress, "claude:relay-dev-1")
	if ok, err := e.st.SetNoOwnerStage(ctx, rRelay.ID, "no_owner_overdue_at", now.Add(-5*time.Minute)); err != nil || !ok {
		t.Fatalf("SetNoOwnerStage failed: ok=%v err=%v", ok, err)
	}
	hd, _, err := e.st.CreateRelayHandoff(ctx, store.RelayHandoff{
		ProjectID:    pid,
		FromSession:  "claude:relay-dev-1",
		FromRole:     roles.Dev,
		FromTool:     protocol.ToolClaude,
		Doing:        "继续推进",
		Requirements: []string{rRelay.Code},
		ExpiresAt:    now.Add(10 * time.Minute),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	takeIn := &relayTakeoverIn{Code: hd.Code}
	takeIn.Body.SessionKey = "claude:relay-dev-2"
	takeOut, err := e.h.takeoverRelay(ctx, takeIn)
	if err != nil {
		t.Fatalf("takeoverRelay failed: %v", err)
	}
	if !strings.Contains(takeOut.Body.Prompt, "### 上一任手上的需求（已自动关联给你）") || !strings.Contains(takeOut.Body.Prompt, rRelay.Code) {
		t.Fatalf("relay 接棒概览应单列上一任手上的需求：\n%s", takeOut.Body.Prompt)
	}
	if g, _ := e.st.GetRequirement(ctx, rRelay.ID); !slices.Contains(g.Sessions, "claude:relay-dev-2") || g.NoOwnerOverdueAt != nil {
		t.Fatalf("relay 接棒后应关联新会话并清除无会话处理标记：sessions=%v overdue=%v", g.Sessions, g.NoOwnerOverdueAt)
	}
}

// R-537：进行中需求的关联会话全部结束超过 30 分钟且无人接任时：
//   - 有在线主调度：主调度收到非 fyi 提醒，主助理收到 fyi 只告知，不进用户待处理，且不重复发；
//   - 无在线主调度（含主调度空等下线）：需求记 no_owner_overdue_at 进用户待处理，主助理收到 fyi 只告知，scopesPending 计入 Unowned 且不与 Stalled 重复；
//   - 有人接手或离开进行中后，标记清空且未送达提醒自动关闭。
func TestNoOwnerSweepAlertsAndEscalation(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	dev, err := e.st.CreateDevice(ctx, "dev-r537-sweep", "hash-r537-sweep")
	if err != nil {
		t.Fatal(err)
	}
	p1, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r537-p1", nil)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r537-p2", nil)
	if err != nil {
		t.Fatal(err)
	}
	// 基准取相对当前时间：scopesPending 按真实时钟筛活跃会话，写死日期会随时间推移而失效
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	save := func(pid string, x store.Session, role string) {
		t.Helper()
		x.Tool, x.SessionID, x.DeviceID, x.ProjectID = protocol.ToolClaude, x.Key, dev.ID, pid
		x.StartedAt, x.LastActiveAt = base.Add(-2*time.Hour), base
		if x.StateSince.IsZero() {
			x.StateSince = base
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
	newReq := func(pid, title, status string, links ...string) store.Requirement {
		t.Helper()
		r, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: title, Status: status, Priority: "P1"})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range links {
			if err := e.st.LinkSession(ctx, r.ID, k); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}

	// 项目 1：有在线主调度 + 在线主助理；关联的开发会话在 base 结束
	save(p1, store.Session{Key: "claude:p1-pm", Name: "项目1主调度", State: store.StateParked, Parked: true}, roles.PM)
	save(p1, store.Session{Key: "claude:p1-aide", Name: "项目1主助理", State: store.StateParked, Parked: true}, roles.Aide)
	save(p1, store.Session{Key: "claude:p1-dev", Name: "已结束开发", State: store.StateEnded, EndedAt: &base}, roles.Dev)
	r1 := newReq(p1, "开发已退出的需求", store.ReqInProgress, "claude:p1-dev", "claude:p1-aide")

	// 项目 2：主调度已空等下线（不算在线主调度！）+ 在线主助理；原主调度已结束
	save(p2, store.Session{Key: "claude:p2-pm-off", Name: "下线主调度", State: store.StateEnded, EndedAt: &base, OfflineAt: &base}, roles.PM)
	save(p2, store.Session{Key: "claude:p2-aide", Name: "项目2主助理", State: store.StateParked, Parked: true}, roles.Aide)
	r2 := newReq(p2, "无主调度的无人处理需求", store.ReqInProgress, "claude:p2-pm-off", "claude:p2-aide")

	// 1. 仅过 20 分钟：未达 30 分钟阈值，不提醒、不进待处理
	e.h.NoOwnerSweep(ctx, base.Add(20*time.Minute))
	if g, _ := e.st.GetRequirement(ctx, r1.ID); g.NoOwnerNotifiedAt != nil || g.NoOwnerOverdueAt != nil {
		t.Fatalf("20 分钟不应触发提醒：%+v", g)
	}
	if g, _ := e.st.GetRequirement(ctx, r2.ID); g.NoOwnerNotifiedAt != nil || g.NoOwnerOverdueAt != nil {
		t.Fatalf("20 分钟不应进待处理：%+v", g)
	}

	// 2. 过 31 分钟：
	//   - p1：提醒主调度（非 fyi），主助理收到 fyi，不进用户待处理
	//   - p2：无在线主调度（空等下线不算在线），r2 记 no_owner_overdue_at 进用户待处理，主助理收到 fyi，不给下线主调度发提醒
	e.h.NoOwnerSweep(ctx, base.Add(31*time.Minute))
	g1, _ := e.st.GetRequirement(ctx, r1.ID)
	if g1.NoOwnerNotifiedAt == nil || g1.NoOwnerOverdueAt != nil {
		t.Fatalf("p1 有在线主调度时应仅记 notified_at：notified=%v overdue=%v", g1.NoOwnerNotifiedAt, g1.NoOwnerOverdueAt)
	}
	g2, _ := e.st.GetRequirement(ctx, r2.ID)
	if g2.NoOwnerOverdueAt == nil || g2.NoOwnerNotifiedAt != nil {
		t.Fatalf("p2 无在线主调度时应记 overdue_at 进用户待处理：notified=%v overdue=%v", g2.NoOwnerNotifiedAt, g2.NoOwnerOverdueAt)
	}

	tells, err := e.st.ListDecisionsKind(ctx, []string{store.DecAnswered}, 100, store.KindTell)
	if err != nil {
		t.Fatal(err)
	}
	pmCount, aide1Count, aide2Count, pmOffCount := 0, 0, 0, 0
	var pmTellID string
	for _, d := range tells {
		switch d.SessionKey {
		case "claude:p1-pm":
			if d.RequirementID == r1.ID && d.Question == noOwnerQ {
				if d.FYI {
					t.Fatalf("发给主调度的无人处理提醒必须是非 fyi：%+v", d)
				}
				pmCount++
				pmTellID = d.ID
			}
		case "claude:p1-aide":
			if d.RequirementID == r1.ID {
				if !d.FYI {
					t.Fatalf("发给主助理的通知必须是 fyi 只告知：%+v", d)
				}
				aide1Count++
			}
		case "claude:p2-aide":
			if d.RequirementID == r2.ID {
				if !d.FYI || !strings.Contains(d.Answer, "待处理") {
					t.Fatalf("无主调度时发给主助理应为 fyi 并写明转入待处理：%+v", d)
				}
				aide2Count++
			}
		case "claude:p2-pm-off":
			if d.RequirementID == r2.ID {
				pmOffCount++
			}
		}
	}
	if pmCount != 1 || aide1Count != 1 || aide2Count != 1 || pmOffCount != 0 {
		t.Fatalf("提醒计数不符：pm=%d aide1=%d aide2=%d pmOff=%d", pmCount, aide1Count, aide2Count, pmOffCount)
	}

	// 3. 再次巡查（45 分钟）：不重复发送提醒
	e.h.NoOwnerSweep(ctx, base.Add(45*time.Minute))
	tells2, _ := e.st.ListDecisionsKind(ctx, []string{store.DecAnswered}, 100, store.KindTell)
	if len(tells2) != len(tells) {
		t.Fatalf("重复巡查不应重复发送提醒：before=%d after=%d", len(tells), len(tells2))
	}

	// 4. scopesPending：p2 计入 Unowned=1 且不与 Stalled 重复计入
	oldTS := time.Now().UTC().Add(-5 * time.Hour).Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`UPDATE requirements SET updated_at = ? WHERE id = ?`, oldTS, r2.ID); err != nil {
		t.Fatal(err)
	}
	getScopesPending := func() scopesPendingOut {
		t.Helper()
		resp, err := e.owner.Get(e.srv.URL + "/api/scopes/pending")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /api/scopes/pending -> %d", resp.StatusCode)
		}
		var out scopesPendingOut
		if err := json.NewDecoder(resp.Body).Decode(&out.Body); err != nil {
			t.Fatal(err)
		}
		return out
	}
	sp := getScopesPending()
	foundP2 := false
	for _, p := range sp.Body.Projects {
		if p.ProjectID == p2 {
			foundP2 = true
			if p.Unowned != 1 || p.Stalled != 0 || p.Todo != 1 {
				t.Fatalf("p2 待处理口径应为 Unowned=1 Stalled=0 Todo=1，实际：%+v", p)
			}
		}
	}
	if !foundP2 {
		t.Fatalf("scopesPending 应包含 p2：%+v", sp.Body.Projects)
	}

	// 5. 新开发关联 r1 后：清除 r1 的 no_owner_notified_at 并关闭未送达的主调度提醒
	save(p1, store.Session{Key: "claude:p1-dev2", Name: "新开发", State: store.StateRunning}, roles.Dev)
	_ = e.st.LinkSession(ctx, r1.ID, "claude:p1-dev2")
	e.h.clearNoOwnerOnLink(ctx, r1.ID, "claude:p1-dev2")
	if g, _ := e.st.GetRequirement(ctx, r1.ID); g.NoOwnerNotifiedAt != nil {
		t.Fatalf("新开发接手后应清除 r1 的 notified_at：%v", g.NoOwnerNotifiedAt)
	}
	if d, _ := e.st.GetDecision(ctx, pmTellID); d.Status != store.DecClosed {
		t.Fatalf("新开发接手后未送达的主调度提醒应自动关闭：status=%s", d.Status)
	}

	// 6. 新主调度接任 p2：自动接手 r2、清除 no_owner_overdue_at，scopesPending 归零
	save(p2, store.Session{Key: "claude:p2-pm-new", Name: "新主调度", State: store.StateRunning}, "")
	if _, _, _, inherited, err := e.h.setRole(ctx, "claude:p2-pm-new", roles.PM); err != nil {
		t.Fatal(err)
	} else if len(inherited) != 1 || inherited[0].ID != r2.ID {
		t.Fatalf("新主调度应自动接手 r2：%+v", inherited)
	}
	if g, _ := e.st.GetRequirement(ctx, r2.ID); g.NoOwnerOverdueAt != nil || !slices.Contains(g.Sessions, "claude:p2-pm-new") {
		t.Fatalf("新主调度接任后 r2 应关联且清空 overdue_at：sessions=%v overdue=%v", g.Sessions, g.NoOwnerOverdueAt)
	}
	spAfter := getScopesPending()
	for _, p := range spAfter.Body.Projects {
		if p.ProjectID == p2 && (p.Unowned != 0 || p.Todo != 0) {
			t.Fatalf("新主调度接任后 p2 待处理应归零：%+v", p)
		}
	}
}
