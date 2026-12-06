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

	"github.com/NekroAI/kitestring/internal/copyrules"
	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-624 验收标准 1、2、3：
// 1. 新开 ks role dev 不显示、不接手「上一任开发」的交接、积压消息和需求，只报到并列出当前在线情况；
// 2. 多个开发同时在线时，新开发上线不会改动其他开发名下需求的归属；
// 3. 无人处理的进行中需求由主调度收到提醒（devUp 顺带提示 + NoOwnerSweep 定时提醒）并重新指派，而不是被新上线开发自动接走。
func TestDevCheckinMultiDevAndUnownedReqs(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	devToken := "kst_r624-token"
	dev, err := e.st.CreateDevice(ctx, "dev-r624", HashToken(devToken))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r624", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	endedAt := now.Add(-45 * time.Minute)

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
		if x.OfflineAt != nil {
			if _, err := e.st.SetOffline(ctx, x.Key, x.OfflineAt); err != nil {
				t.Fatal(err)
			}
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

	// 在线主调度 + 在线主助理 + 两个在线开发 + 一个已下线并写过交接的旧开发
	save(store.Session{Key: "claude:pm-1", Name: "主调度", State: store.StateParked, Parked: true}, roles.PM)
	save(store.Session{Key: "claude:aide-1", Name: "主助理", State: store.StateParked, Parked: true}, roles.Aide)
	save(store.Session{Key: "claude:dev-a", Name: "开发甲", State: store.StateRunning}, roles.Dev)
	save(store.Session{Key: "claude:dev-b", Name: "开发乙", State: store.StateParked, Parked: true}, roles.Dev)
	save(store.Session{Key: "claude:dev-old", Name: "旧开发", State: store.StateEnded, EndedAt: &endedAt, OfflineAt: &endedAt}, roles.Dev)

	// 旧开发写过交接，且名下有一条已无人处理的进行中需求和一条下线期间积压的消息
	hdOld, err := e.st.WriteHandoff(ctx, pid, roles.Dev, "claude:dev-old", store.Handoff{Doing: "旧开发未完任务", Caveats: "旧注意事项"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateDecision(ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "claude:dev-old", ProjectID: pid, Question: "团队消息", Answer: "发给旧开发的积压消息",
	}); err != nil {
		t.Fatal(err)
	}
	rOrphan := newReq("无人处理的进行中需求", store.ReqInProgress, "claude:dev-old")
	rA := newReq("开发甲正在做的需求", store.ReqInProgress, "claude:dev-a")
	rB := newReq("开发乙受阻的需求", store.ReqBlocked, "claude:dev-b")

	// 新开发上线：ks role dev
	save(store.Session{Key: "claude:dev-new", Name: "新开发", State: store.StateRunning}, "")
	out := callRole("claude:dev-new", roles.Dev)

	// 验收 1：不显示、不接手上一任开发的交接 / 积压消息 / 需求，只报到并列出当前在线情况
	if out.Body.Handoff || len(out.Body.Demoted) != 0 {
		t.Fatalf("新开发上线不应接任交接或降级他人：handoff=%v demoted=%v", out.Body.Handoff, out.Body.Demoted)
	}
	for _, forbidden := range []string{"## 交接", "## 接手概览", "上一任开发", "旧开发未完任务", "旧注意事项", "上一任手上的需求", "积压的"} {
		if strings.Contains(out.Body.Prompt, forbidden) {
			t.Fatalf("新开发上线输出不应包含 %q：\n%s", forbidden, out.Body.Prompt)
		}
	}
	for _, want := range []string{"## 上线概览", "### 当前在线", "主调度 claude:pm-1", "主助理 claude:aide-1", "开发 claude:dev-a", "开发 claude:dev-b", "开发 claude:dev-new（你）"} {
		if !strings.Contains(out.Body.Prompt, want) {
			t.Fatalf("新开发上线输出缺少 %q：\n%s", want, out.Body.Prompt)
		}
	}
	if hd, _ := e.st.GetHandoff(ctx, hdOld.ID); hd.Status != store.HandoffWritten || hd.TakenBy != "" {
		t.Fatalf("旧开发的交接不应被新开发接手：%+v", hd)
	}
	// 上线广播应写「担任开发，已上线」而非「接任开发」
	tells, err := e.st.ListDecisionsKind(ctx, []string{store.DecAnswered}, 100, store.KindTell)
	if err != nil {
		t.Fatal(err)
	}
	sawPresence := false
	sawDevUpWithOrphan := false
	for _, d := range tells {
		if d.SessionKey == "claude:aide-1" && strings.Contains(d.Answer, "claude:dev-new") {
			if strings.Contains(d.Answer, "接任开发") {
				t.Fatalf("开发上线广播不应写「接任开发」：%s", d.Answer)
			}
			if strings.Contains(d.Answer, "担任开发，已上线") {
				sawPresence = true
			}
		}
		if d.SessionKey == "claude:pm-1" && strings.Contains(d.Answer, "claude:dev-new") && strings.Contains(d.Answer, "已上线待命") {
			if strings.Contains(d.Answer, rOrphan.Code) && strings.Contains(d.Answer, "无会话处理") && strings.Contains(d.Answer, "req_assign") {
				sawDevUpWithOrphan = true
			}
			if strings.Contains(d.Answer, rA.Code) || strings.Contains(d.Answer, rB.Code) {
				t.Fatalf("已有在线开发处理的需求不应被列入无会话处理提醒：%s", d.Answer)
			}
		}
		if d.SessionKey == "claude:dev-new" && strings.Contains(d.Answer, "发给旧开发的积压消息") {
			t.Fatalf("旧开发下线积压消息不应转给新上线开发：%+v", d)
		}
	}
	if !sawPresence {
		t.Fatalf("主助理应收到「担任开发，已上线」只告知广播")
	}
	if !sawDevUpWithOrphan {
		t.Fatalf("主调度收到的开发上线通知应顺带提醒无人处理的进行中需求 %s", rOrphan.Code)
	}

	// 验收 2：多个开发同时在线时，新开发上线不改动其他开发状态和需求归属
	for _, k := range []string{"claude:dev-a", "claude:dev-b"} {
		s, err := e.st.GetSession(ctx, k)
		if err != nil || s.Role != roles.Dev || s.RetiredAt != nil {
			t.Fatalf("原有在线开发 %s 不应受新开发上线影响：role=%q retired=%v err=%v", k, s.Role, s.RetiredAt, err)
		}
	}
	if gotA, _ := e.st.GetRequirement(ctx, rA.ID); !slices.Equal(gotA.Sessions, []string{"claude:dev-a"}) {
		t.Fatalf("开发甲名下需求归属被改动：%v", gotA.Sessions)
	}
	if gotB, _ := e.st.GetRequirement(ctx, rB.ID); !slices.Equal(gotB.Sessions, []string{"claude:dev-b"}) {
		t.Fatalf("开发乙名下需求归属被改动：%v", gotB.Sessions)
	}

	// 验收 3：无人处理的进行中需求不被新上线开发自动接走，仍由主调度收到 NoOwnerSweep 提醒并重新指派
	if gotOrphan, _ := e.st.GetRequirement(ctx, rOrphan.ID); slices.Contains(gotOrphan.Sessions, "claude:dev-new") {
		t.Fatalf("无人处理的进行中需求不应被新上线开发自动接走：%v", gotOrphan.Sessions)
	}
	e.h.NoOwnerSweep(ctx, now)
	gotOrphan, _ := e.st.GetRequirement(ctx, rOrphan.ID)
	if gotOrphan.NoOwnerNotifiedAt == nil {
		t.Fatalf("NoOwnerSweep 应对无人处理的进行中需求记下提醒主调度时间")
	}
	tellsAfter, _ := e.st.ListDecisionsKind(ctx, []string{store.DecAnswered}, 100, store.KindTell)
	var noOwnerAlertID string
	for _, d := range tellsAfter {
		if d.SessionKey == "claude:pm-1" && d.RequirementID == rOrphan.ID && d.Question == noOwnerQ && !d.FYI {
			noOwnerAlertID = d.ID
		}
	}
	if noOwnerAlertID == "" {
		t.Fatalf("主调度应收到非 fyi 的 no_owner 提醒以重新指派 %s", rOrphan.Code)
	}
	// 主调度显式改派 / 新开发主动关联后，才归属新开发并清除无会话处理标记
	if err := e.st.LinkSession(ctx, rOrphan.ID, "claude:dev-new"); err != nil {
		t.Fatal(err)
	}
	e.h.clearNoOwnerOnLink(ctx, rOrphan.ID, "claude:dev-new")
	if g, _ := e.st.GetRequirement(ctx, rOrphan.ID); g.NoOwnerNotifiedAt != nil || !slices.Contains(g.Sessions, "claude:dev-new") {
		t.Fatalf("改派关联新开发后应清空无会话处理标记并建立关联：sessions=%v notified=%v", g.Sessions, g.NoOwnerNotifiedAt)
	}
	if d, _ := e.st.GetDecision(ctx, noOwnerAlertID); d.Status != store.DecClosed {
		t.Fatalf("改派关联后未送达的 no_owner 提醒应自动关闭：status=%s", d.Status)
	}
}

// R-624 验收标准 4：主调度、主助理的接任行为不变（接任交接、卸任旧会话、转交下线积压消息、主调度自动转交进行中/受阻需求）；
// 顾问 / 评审等其他多实例身份同样按 roles.Unique 收口，上线不自动接任交接。
func TestUniqueRolesTakeoverUnchangedAndNonUniqueCheckin(t *testing.T) {
	e := newShareEnv(t)
	ctx := context.Background()
	devToken := "kst_r624-unique-token"
	dev, err := e.st.CreateDevice(ctx, "dev-r624-unique", HashToken(devToken))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := e.st.ResolveProject(ctx, dev.ID, "/tmp/demo-r624-unique", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	offAt := now.Add(-20 * time.Minute)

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
		if x.OfflineAt != nil {
			if _, err := e.st.SetOffline(ctx, x.Key, x.OfflineAt); err != nil {
				t.Fatal(err)
			}
		}
		if role != "" {
			if _, err := e.st.SetRole(ctx, x.Key, role); err != nil {
				t.Fatal(err)
			}
		}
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

	// 1. 主调度接任：交接 + 下线积压消息 + 进行中需求 + 接手概览 + 卸任旧主调度
	save(store.Session{Key: "claude:old-pm", Name: "旧主调度", State: store.StateIdle, OfflineAt: &offAt}, roles.PM)
	save(store.Session{Key: "claude:new-pm", Name: "新主调度", State: store.StateRunning}, "")
	rPM, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "主调度跟进中的卡", Status: store.ReqInProgress, Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.LinkSession(ctx, rPM.ID, "claude:old-pm")
	if _, err := e.st.WriteHandoff(ctx, pid, roles.PM, "claude:old-pm", store.Handoff{Doing: "主调度交接内容"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateDecision(ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "claude:old-pm", ProjectID: pid, Question: "团队消息", Answer: "发给旧主调度的积压消息",
	}); err != nil {
		t.Fatal(err)
	}
	pmOut := callRole("claude:new-pm", roles.PM)
	if !pmOut.Body.Handoff || !slices.Equal(pmOut.Body.Demoted, []string{"claude:old-pm"}) {
		t.Fatalf("主调度接任应认领交接并卸任旧主调度：handoff=%v demoted=%v", pmOut.Body.Handoff, pmOut.Body.Demoted)
	}
	for _, want := range []string{"## 接手概览", "### 上一任手上的需求（已自动关联给你）", rPM.Code, "## 交接（上一任主调度", "主调度交接内容", "积压的 1 条"} {
		if !strings.Contains(pmOut.Body.Prompt, want) {
			t.Fatalf("主调度接任输出缺少 %q：\n%s", want, pmOut.Body.Prompt)
		}
	}
	if oldPM, _ := e.st.GetSession(ctx, "claude:old-pm"); oldPM.Role != "" || oldPM.RetiredAt == nil {
		t.Fatalf("旧主调度应已卸任：role=%q retired=%v", oldPM.Role, oldPM.RetiredAt)
	}

	// 2. 主助理接任：交接 + 下线积压消息 + 接手概览 + 卸任旧主助理
	save(store.Session{Key: "claude:old-aide", Name: "旧主助理", State: store.StateIdle, OfflineAt: &offAt}, roles.Aide)
	save(store.Session{Key: "claude:new-aide", Name: "新主助理", State: store.StateRunning}, "")
	if _, err := e.st.WriteHandoff(ctx, pid, roles.Aide, "claude:old-aide", store.Handoff{Doing: "主助理交接内容"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateDecision(ctx, store.Decision{
		Kind: store.KindTell, SessionKey: "claude:old-aide", ProjectID: pid, Question: "团队消息", Answer: "发给旧主助理的积压消息",
	}); err != nil {
		t.Fatal(err)
	}
	aideOut := callRole("claude:new-aide", roles.Aide)
	if !aideOut.Body.Handoff || !slices.Equal(aideOut.Body.Demoted, []string{"claude:old-aide"}) {
		t.Fatalf("主助理接任应认领交接并卸任旧主助理：handoff=%v demoted=%v", aideOut.Body.Handoff, aideOut.Body.Demoted)
	}
	for _, want := range []string{"## 接手概览", "## 交接（上一任主助理", "主助理交接内容", "积压的 1 条"} {
		if !strings.Contains(aideOut.Body.Prompt, want) {
			t.Fatalf("主助理接任输出缺少 %q：\n%s", want, aideOut.Body.Prompt)
		}
	}
	if oldAide, _ := e.st.GetSession(ctx, "claude:old-aide"); oldAide.Role != "" || oldAide.RetiredAt == nil {
		t.Fatalf("旧主助理应已卸任：role=%q retired=%v", oldAide.Role, oldAide.RetiredAt)
	}

	// 3. 顾问 / 评审按 roles.Unique 收口：上线只报到，不自动接任交接
	for _, role := range []string{roles.Advisor, roles.Reviewer} {
		oldKey := "claude:old-" + role
		newKey := "claude:new-" + role
		save(store.Session{Key: oldKey, Name: "旧" + roles.Name(role), State: store.StateParked, Parked: true}, role)
		save(store.Session{Key: newKey, Name: "新" + roles.Name(role), State: store.StateRunning}, "")
		if _, err := e.st.WriteHandoff(ctx, pid, role, oldKey, store.Handoff{Doing: role + "未完内容"}); err != nil {
			t.Fatal(err)
		}
		ro := callRole(newKey, role)
		if ro.Body.Handoff || len(ro.Body.Demoted) != 0 || !strings.Contains(ro.Body.Prompt, "## 上线概览") || strings.Contains(ro.Body.Prompt, "## 交接") {
			t.Fatalf("%s 上线不应自动接任交接：handoff=%v demoted=%v", role, ro.Body.Handoff, ro.Body.Demoted)
		}
	}
}

// R-624：开发下线 / 停下 / 送达状态文案去掉「等新会话接任 / ks takeover dev」，改为提示主调度重新指派；主调度 / 主助理不变；网页展示文案过 copyrules。
func TestDevOfflineStopWordingAndCopyRules(t *testing.T) {
	// 1. 开发空等下线与停下提示：不提 ks takeover dev、不要求 handoff_write、引导主调度重新指派
	for name, text := range map[string]string{
		"offlineHint(dev)":        offlineHint(roles.Dev, 4*time.Hour),
		"offlineDoneHint(dev)":    offlineDoneHint(roles.Dev, false),
		"stopAsk(dev)":            stopAsk(roles.Dev, "纸鸢", 0),
		"stopDoneHint(dev)":       stopDoneHint(roles.Dev, false),
	} {
		for _, forbidden := range []string{"ks takeover", "handoff_write", "等新会话接任", "新会话接任时"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("%s 不应包含 %q：%s", name, forbidden, text)
			}
		}
		if !strings.Contains(text, "主调度") || !strings.Contains(text, "重新指派") {
			t.Errorf("%s 应提示由主调度重新指派：%s", name, text)
		}
	}

	// 2. 主调度 / 主助理提示不变
	for _, role := range []string{roles.PM, roles.Aide} {
		if got := offlineHint(role, 4*time.Hour); !strings.Contains(got, "ks takeover "+role) || !strings.Contains(got, "handoff_write") {
			t.Errorf("offlineHint(%s) 应保留交接与接任指引：%s", role, got)
		}
		if got := stopAsk(role, "纸鸢", 0); !strings.Contains(got, "ks takeover "+role) || !strings.Contains(got, "handoff_write") {
			t.Errorf("stopAsk(%s) 应保留交接与接任指引：%s", role, got)
		}
	}

	// 3. webDelivery 与 wakeAbilityAt：开发下线不给 ks takeover dev 命令、不说接任；主调度保留；全部过 copyrules
	now := time.Now().UTC()
	devOff := store.Session{Key: "claude:d1", Role: roles.Dev, OfflineAt: &now}
	devStop := store.Session{Key: "claude:d2", Role: roles.Dev, StoppedAt: &now}
	pmOff := store.Session{Key: "claude:p1", Role: roles.PM, OfflineAt: &now}

	wdDev := webDelivery(store.Act{Status: store.DecAnswered}, devOff, false)
	if wdDev.Command != "" || strings.Contains(wdDev.Reason, "接任") {
		t.Fatalf("开发下线的 webDelivery 不应带 takeover 命令或提接任：%+v", wdDev)
	}
	wdPM := webDelivery(store.Act{Status: store.DecAnswered}, pmOff, false)
	if wdPM.Command != "ks takeover pm" || !strings.Contains(wdPM.Reason, "接任") {
		t.Fatalf("主调度下线的 webDelivery 应保留接任命令：%+v", wdPM)
	}
	_, whyDevOff := wakeAbilityAt(devOff, now)
	_, whyDevStop := wakeAbilityAt(devStop, now)
	_, whyPMOff := wakeAbilityAt(pmOff, now)
	if strings.Contains(whyDevOff, "接任") || strings.Contains(whyDevStop, "接任") {
		t.Fatalf("开发下线 / 停下的 wakeAbilityAt 不应提接任：off=%q stop=%q", whyDevOff, whyDevStop)
	}
	if !strings.Contains(whyPMOff, "接任") {
		t.Fatalf("主调度下线的 wakeAbilityAt 应保留接任说法：%q", whyPMOff)
	}

	// 4. 网页可见新文案过 copyrules.Check
	r, err := copyrules.Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{
		"wdDev.Reason":     wdDev.Reason,
		"whyDevOff":        whyDevOff,
		"whyDevStop":       whyDevStop,
		"presenceDevUp":    "「新开发」 担任开发，已上线。",
		"presenceDevOff":   "开发「旧开发」 已连续待命 4 小时，按项目设置自动下线。名下若有进行中需求，由主调度核对并重新指派。",
		"presenceDevStop":  "开发「旧开发」 已停下并下线。名下若有进行中需求，由主调度核对并重新指派。",
		"presenceDevKill":  "开发「旧开发」 已被远程结束并下线。名下若有进行中需求，由主调度核对并重新指派。",
	} {
		if bad := r.Check(s); len(bad) > 0 {
			t.Errorf("文案 %s「%s」未通过 copyrules：%s", name, s, strings.Join(bad, "；"))
		}
	}
}
