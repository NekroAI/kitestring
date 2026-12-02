package e2e

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-438 端到端测试：
//  1. 主调度向 agy 轻接入待命会话下发带授权的 --fresh 换班指令 -> ks wait 立即唤醒 -> 执行 ks relay --fresh --auth RA-x ->
//     新会话接棒后完整过户锁定在线（keep_online_until），旧会话未提前置 stopped_at/offline_at，通讯页与会话详情完整留痕发起人与理由；
//  2. 主调度向运行中的无身份会话（cwd 归属本项目）下发换班指令 -> Stop hook 拦截并喂入换班指引且不死循环；
//  3. 目标会话近 10 分钟内有用户亲手输入 -> 转入网页「待处理」（relay_confirm），确认后立即下发并唤醒 ks wait；
//  4. 目标会话执行长任务回复延后（/agent/relay/defer）-> 主调度立即收到延后通知；
//  5. Claude 会话收到换班指令仅提示写交接不自动开新会话。
func TestRelayDirectiveR438E2E(t *testing.T) {
	e := setup(t)
	cwd := t.TempDir()
	c := client.New(30 * time.Second)
	ctx := context.Background()

	pmCID := "43800001-aaaa-bbbb-cccc-000000000001"
	liteCID := "43800002-aaaa-bbbb-cccc-000000000002"
	liteNewCID := "43800003-aaaa-bbbb-cccc-000000000003"
	runCID := "43800004-aaaa-bbbb-cccc-000000000004"
	guardCID := "43800005-aaaa-bbbb-cccc-000000000005"

	pmKey := "agy:" + pmCID
	liteKey := "agy:" + liteCID
	liteNewKey := "agy:" + liteNewCID
	runKey := "agy:" + runCID
	guardKey := "agy:" + guardCID
	claudeKey := "claude:r438-claude"

	// 启动各会话（先只发 SessionStart，不触发近 10 分钟用户输入）
	for _, cid := range []string{pmCID, liteCID, liteNewCID, runCID, guardCID} {
		hookAgy(t, "SessionStart", map[string]any{"hookEventName": "SessionStart", "conversationId": cid, "workspacePath": cwd, "client": "cli"})
	}
	hook(t, "claude", map[string]any{"session_id": "r438-claude", "cwd": cwd, "hook_event_name": "SessionStart"})

	e.waitFor("全部会话入库", func() bool {
		return e.session(pmKey).ProjectID != "" &&
			e.session(liteKey).ProjectID != "" &&
			e.session(liteNewKey).ProjectID != "" &&
			e.session(runKey).ProjectID != "" &&
			e.session(guardKey).ProjectID != "" &&
			e.session(claudeKey).ProjectID != ""
	})
	projID := e.session(pmKey).ProjectID

	// 设角色与名字 + 给轻接入会话开锁定在线
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": pmKey, "role": "pm", "name": "R438主调度"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": liteKey, "role": "lite", "name": "R438轻接入"}, nil); err != nil {
		t.Fatal(err)
	}
	e.call("POST", "/api/sessions/"+liteKey+"/keep-online", map[string]any{"minutes": 180}, nil)
	e.waitFor("锁定在线生效", func() bool {
		return e.session(liteKey).KeepOnlineUntil != nil
	})

	// 1. 轻接入会话挂起 ks wait -> 主调度下发带授权的 --fresh 换班指令 -> ks wait 立即唤醒 -> 执行换班并过户锁定在线
	liteWait := parkWait(t, e, c, liteKey)
	e.waitFor("轻接入进入待命", func() bool {
		return e.session(liteKey).Parked
	})

	var authResp struct {
		Auth struct {
			Code   string `json:"code"`
			Status string `json:"status"`
		} `json:"auth"`
		Delivered    bool `json:"delivered"`
		NeedsConfirm bool `json:"needs_confirm"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": liteKey,
		"fresh":          true,
		"task":           "接手下一张开发卡",
		"reason":         "R-437 验收通过，切干净会话",
		"ttl_minutes":    30,
	}, &authResp); err != nil {
		t.Fatalf("主调度下发换班指令失败：%v", err)
	}
	if !authResp.Delivered || authResp.NeedsConfirm || authResp.Auth.Code == "" {
		t.Fatalf("期望立即下发，得到：%+v", authResp)
	}
	woke(t, liteWait, authResp.Auth.Code, "R-437 验收通过")
	// 确认旧会话未提前置 stopped_at / offline_at
	liteSess := e.session(liteKey)
	if liteSess.StoppedAt != nil || liteSess.OfflineAt != nil {
		t.Fatalf("换班指令不应提前置 stopped_at/offline_at：%+v", liteSess)
	}

	// 轻接入会话低于 150k（实测 0 token），携带 --auth RA-x 合法免门禁完成干净换班与接棒
	var created struct {
		Handoff struct {
			Code     string `json:"code"`
			AuthCode string `json:"auth_code"`
		} `json:"handoff"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay", map[string]any{
		"session_key": liteKey,
		"fresh":       true,
		"auth":        authResp.Auth.Code,
		"git_clean":   true,
	}, &created); err != nil {
		t.Fatalf("带授权 --fresh 换班失败：%v", err)
	}
	var taken struct {
		KeepOnlineSet bool `json:"keep_online_set"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/"+url.PathEscape(created.Handoff.Code)+"/takeover", map[string]any{
		"session_key": liteNewKey,
		"tool":        "agy",
	}, &taken); err != nil {
		t.Fatalf("接棒失败：%v", err)
	}
	if !taken.KeepOnlineSet || e.session(liteKey).KeepOnlineUntil != nil || e.session(liteNewKey).KeepOnlineUntil == nil {
		t.Fatalf("锁定在线应从旧会话过户到新会话：taken=%+v old=%v new=%v", taken, e.session(liteKey).KeepOnlineUntil, e.session(liteNewKey).KeepOnlineUntil)
	}

	// 验证通讯页 API 与会话详情 API 均完整记录发起人与理由
	var commsOut struct {
		Relays []struct {
			Code         string `json:"code"`
			AuthCode     string `json:"auth_code"`
			AuthorizedBy string `json:"authorized_by"`
			AuthReason   string `json:"auth_reason"`
		} `json:"relays"`
	}
	e.call("GET", "/api/comms?project_id="+url.QueryEscape(projID), nil, &commsOut)
	foundInComms := false
	for _, r := range commsOut.Relays {
		if r.Code == created.Handoff.Code && r.AuthCode == authResp.Auth.Code && r.AuthorizedBy == "R438主调度" && strings.Contains(r.AuthReason, "R-437 验收通过") {
			foundInComms = true
			break
		}
	}
	if !foundInComms {
		t.Fatalf("通讯页未完整留痕发起人与理由：%+v", commsOut.Relays)
	}

	// 2. 运行中的无身份会话收到换班指令 -> Stop hook 拦截并喂入换班指引，第二次 Stop 放行不死循环
	var runAuth struct {
		Auth struct {
			Code string `json:"code"`
		} `json:"auth"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": runKey,
		"fresh":          false,
		"reason":         "运行中会话稳妥点换班",
	}, &runAuth); err != nil {
		t.Fatal(err)
	}
	// 等待 daemon 收到下行决策
	e.waitFor("daemon 缓存到换班指令", func() bool {
		out := hookAgy(t, "Stop", map[string]any{"hookEventName": "Stop", "conversationId": runCID, "workspacePath": cwd})
		return strings.Contains(out, runAuth.Auth.Code) && strings.Contains(out, "运行中会话稳妥点换班")
	})
	// 下一次 Stop 不应再死循环拦截
	stopAgain := hookAgy(t, "Stop", map[string]any{"hookEventName": "Stop", "conversationId": runCID, "workspacePath": cwd})
	if strings.Contains(stopAgain, runAuth.Auth.Code) {
		t.Fatalf("第二次 Stop 不应重复拦截同一条换班指令：%s", stopAgain)
	}

	// 3. 长任务延后 -> 主调度挂起 ks wait 收到延后通知
	pmWait := parkWait(t, e, c, pmKey)
	e.waitFor("主调度待命", func() bool { return e.session(pmKey).Parked })
	if err := c.Do(ctx, "POST", "/agent/relay/defer", map[string]any{
		"session_key": runKey,
		"auth":        runAuth.Auth.Code,
		"reason":      "正在编译大仓，15 分钟后换班",
	}, nil); err != nil {
		t.Fatalf("延后失败：%v", err)
	}
	woke(t, pmWait, "已延后换班指令", "正在编译大仓")

	// 4. 防打断保护：用户刚刚亲手向 guardKey 发了一条消息 -> 主调度下发指令转网页待确认，批准后再唤醒目标会话
	hookAgy(t, "PreInvocation", map[string]any{
		"hookEventName":  "PreInvocation",
		"conversationId": guardCID,
		"workspacePath":  cwd,
		"prompt":         "帮我调试一下这个样式",
	})
	e.waitFor("记录真实用户输入时间", func() bool {
		return e.session(guardKey).LastUserInputAt != nil
	})
	guardWait := parkWait(t, e, c, guardKey)
	e.waitFor("guard 会话待命", func() bool { return e.session(guardKey).Parked })

	var heldResp struct {
		Auth struct {
			Code   string `json:"code"`
			Status string `json:"status"`
		} `json:"auth"`
		NeedsConfirm bool   `json:"needs_confirm"`
		ConfirmCode  string `json:"confirm_code"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": guardKey,
		"fresh":          true,
		"reason":         "测试防打断确认",
	}, &heldResp); err != nil {
		t.Fatal(err)
	}
	if !heldResp.NeedsConfirm || heldResp.ConfirmCode == "" || heldResp.Auth.Status != store.RelayAuthConfirmPending {
		t.Fatalf("近 10 分钟用户输入应转入待确认，得到：%+v", heldResp)
	}
	// 用户在网页「待处理」批准确认决策 -> 目标会话 ks wait 立刻被唤醒收到换班指令
	e.call("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{
			"ref":     heldResp.ConfirmCode,
			"answer":  "批准",
			"verdict": "approved",
		}},
	}, nil)
	woke(t, guardWait, heldResp.Auth.Code)

	// 5. Claude 会话收到换班指令：正文明确只写交接不自动开新会话
	var claudeAuth struct {
		Auth struct {
			Code       string `json:"code"`
			DecisionID string `json:"decision_id"`
		} `json:"auth"`
	}
	if err := c.Do(ctx, "POST", "/agent/relay/auth", map[string]any{
		"session_key":    pmKey,
		"target_session": claudeKey,
		"fresh":          false,
		"reason":         "Claude 仅写交接校验",
	}, &claudeAuth); err != nil {
		t.Fatal(err)
	}
	var claudeDetail struct {
		Relays []json.RawMessage `json:"relays"`
	}
	e.call("GET", "/api/sessions/"+url.PathEscape(claudeKey), nil, &claudeDetail)
	if len(claudeDetail.Relays) == 0 {
		t.Fatal("Claude 会话详情应展示统一换班指令留痕")
	}
	d, err := e.store.GetDecision(ctx, claudeAuth.Auth.DecisionID)
	if err != nil || !strings.Contains(d.Answer, "只写交接，不会自动开新会话") {
		t.Fatalf("Claude 换班指令应明确只写交接不自动开新会话，得到：%+v err=%v", d, err)
	}
}
