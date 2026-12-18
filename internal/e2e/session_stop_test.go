package e2e

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/client"
	"github.com/NekroAI/kitestring/internal/store"
)

type agentStopResp struct {
	Result     string `json:"result"`
	SessionKey string `json:"session_key"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	Notice     string `json:"notice"`
}

// R-656：主调度、主助理结束本项目的会话（ks session stop / MCP session_stop）。
func TestAgentStopSession(t *testing.T) {
	e := setup(t)
	cwd, _ := os.Getwd()
	c := client.New(30 * time.Second)
	ctx := context.Background()
	ev := func(sid, name string, extra map[string]any) string {
		p := map[string]any{"session_id": sid, "cwd": cwd, "hook_event_name": name}
		for k, v := range extra {
			p[k] = v
		}
		return hook(t, "claude", p)
	}
	for _, sid := range []string{"ss-pm", "ss-aide", "ss-dev", "ss-plain", "ss-far"} {
		ev(sid, "UserPromptSubmit", map[string]any{"prompt": "上线", "prompt_id": "p0"})
	}
	e.waitFor("会话入库", func() bool { return e.session("claude:ss-far").ProjectID != "" })
	for _, kr := range [][2]string{{"claude:ss-pm", "pm"}, {"claude:ss-aide", "aide"}, {"claude:ss-dev", "dev"}} {
		if err := c.Do(ctx, "POST", "/agent/sessions/role", map[string]any{"session_key": kr[0], "role": kr[1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	pm := e.session("claude:ss-pm")
	pid, dev := pm.ProjectID, pm.DeviceID
	db := e.store.DB()
	stop := func(caller, target string, extra map[string]any) (agentStopResp, error) {
		body := map[string]any{"session_key": caller, "target": target}
		for k, v := range extra {
			body[k] = v
		}
		var out agentStopResp
		err := c.Do(ctx, "POST", "/agent/sessions/stop", body, &out)
		return out, err
	}
	mustErr := func(err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("应被拒绝并说明「%s」：%v", want, err)
		}
	}

	// 1. 其他身份、认不出会话、跨项目：拒绝并说明原因
	_, err := stop("claude:ss-dev", "claude:ss-plain", nil)
	mustErr(err, "只有项目的主调度或主助理可以结束会话")
	_, err = stop("", "claude:ss-plain", nil)
	mustErr(err, "认不出调用的会话")
	if _, err := db.Exec(`INSERT INTO projects(id, name, created_at) VALUES('p-far', '远方项目', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET project_id = 'p-far' WHERE key = 'claude:ss-far'`); err != nil {
		t.Fatal(err)
	}
	_, err = stop("claude:ss-pm", "claude:ss-far", map[string]any{"confirm": true})
	mustErr(err, "不能结束其他项目的会话")
	_, err = stop("claude:ss-pm", "没有这个会话", nil)
	mustErr(err, "本项目没有叫「没有这个会话」的未结束会话")
	long := strings.Repeat("长", 201)
	_, err = stop("claude:ss-pm", "claude:ss-plain", map[string]any{"reason": long, "confirm": true})
	mustErr(err, "超过 200 字上限")

	// 2. 纸鸢开的托管会话：空闲时直接结束，不送停下提醒
	if err := e.store.MarkSessionAutoStarted(ctx, "agy:mg-idle", "agy", "mg-idle", dev, pid, cwd, "dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sessions SET state = ? WHERE key = 'agy:mg-idle'`, store.StateWaitReply); err != nil {
		t.Fatal(err)
	}
	out, err := stop("claude:ss-aide", "agy:mg-idle", map[string]any{"reason": "R-1 已验收，待命无事"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "ended" || !strings.Contains(out.Message, "没有唤醒会话") || out.Code == "" {
		t.Fatalf("空闲的托管会话应直接结束：%+v", out)
	}
	if x := e.session("agy:mg-idle"); x.State != store.StateEnded {
		t.Fatalf("托管会话应记为已结束：%s", x.State)
	}
	if pending, _ := e.store.StopNoticePending(ctx, "agy:mg-idle"); pending {
		t.Fatal("直接结束不应给会话送停下提醒")
	}
	auths, _ := e.store.RelayAuthsOfSession(ctx, "agy:mg-idle", 5)
	if len(auths) != 1 || auths[0].Kind != store.RelayDirectiveEnd || auths[0].IssuerSession != "claude:ss-aide" || auths[0].IssuerRole != "aide" ||
		auths[0].Reason != "R-1 已验收，待命无事" || auths[0].Status != store.RelayAuthUsed {
		t.Fatalf("应记下谁、何时、理由：%+v", auths)
	}
	_, err = stop("claude:ss-pm", "agy:mg-idle", nil)
	mustErr(err, "已结束")

	// 3. 托管会话运行中：默认送停下提醒、停在稳妥的点后结束；--force 立即中止
	if err := e.store.MarkSessionAutoStarted(ctx, "agy:mg-busy", "agy", "mg-busy", dev, pid, cwd, "dev"); err != nil {
		t.Fatal(err)
	}
	out, err = stop("claude:ss-pm", "agy:mg-busy", map[string]any{"reason": "换人做"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "stopping" || !strings.Contains(out.Message, "--force") {
		t.Fatalf("运行中的托管会话默认应先送停下提醒：%+v", out)
	}
	if x := e.session("agy:mg-busy"); x.StoppedAt == nil || !x.KillAfterStop || x.State == store.StateEnded {
		t.Fatalf("应记为停下中并预约停下后结束：%+v", x)
	}
	if pending, _ := e.store.StopNoticePending(ctx, "agy:mg-busy"); !pending {
		t.Fatal("运行中的托管会话应收到停下提醒")
	}
	out, err = stop("claude:ss-pm", "agy:mg-busy", map[string]any{"force": true, "reason": "等不及了"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "ended" || !strings.Contains(out.Message, "立即中止") {
		t.Fatalf("--force 应立即中止：%+v", out)
	}
	if x := e.session("agy:mg-busy"); x.State != store.StateEnded {
		t.Fatalf("--force 后应已结束：%s", x.State)
	}

	// 4. 纸鸢无法重新开启的会话（Claude Code）：不带确认拒绝；带确认走工作台「停下」同一套
	_, err = stop("claude:ss-pm", "claude:ss-plain", nil)
	mustErr(err, "结束后纸鸢无法重新开启（设备「test-device」未开启 Claude Code 自动开启），需要确认")
	ev("ss-dev", "UserPromptSubmit", map[string]any{"prompt": "做 R-2", "prompt_id": "d1"})
	e.waitFor("开发运行中", func() bool { return e.session("claude:ss-dev").State == store.StateRunning })
	out, err = stop("claude:ss-pm", "claude:ss-dev", map[string]any{"confirm": true, "force": true, "reason": "R-2 改派"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Result != "stopping" || !strings.Contains(out.Message, "--force 对它不起作用") {
		t.Fatalf("终端会话应只送停下提醒：%+v", out)
	}
	var first string
	e.waitFor("提醒下发到后台服务", func() bool {
		first = ev("ss-dev", "Stop", nil)
		return strings.Contains(first, "让你停下")
	})
	if !strings.Contains(first, "主调度「") || !strings.Contains(first, "理由：R-2 改派") || strings.Contains(first, "用户让你停下") {
		t.Fatalf("停下提醒应写明发起人和理由：%s", first)
	}
	if strings.Contains(ev("ss-dev", "Stop", nil), "block") {
		t.Fatal("收到提醒后再结束本轮不应被拦")
	}
	e.waitFor("开发记为已下线", func() bool { return e.session("claude:ss-dev").OfflineAt != nil })

	// 5. 主调度结束自己：提醒随回执当场给出，本轮结束时不拦、不再要求挂 ks wait
	ev("ss-pm", "UserPromptSubmit", map[string]any{"prompt": "全员下线", "prompt_id": "p1"})
	e.waitFor("主调度运行中", func() bool { return e.session("claude:ss-pm").State == store.StateRunning })
	_, err = stop("claude:ss-pm", "claude:ss-pm", nil)
	mustErr(err, "需要确认")
	out, err = stop("claude:ss-pm", "claude:ss-pm", map[string]any{"confirm": true, "reason": "按安排全员下线"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Message, "已记下你停下") || !strings.Contains(out.Notice, "handoff_write") {
		t.Fatalf("结束自己应当场给出停下提醒：%+v", out)
	}
	if pending, _ := e.store.StopNoticePending(ctx, "claude:ss-pm"); pending {
		t.Fatal("结束自己时提醒应记为已送达")
	}
	flushed()
	if res := ev("ss-pm", "Stop", nil); strings.Contains(res, "block") {
		t.Fatalf("结束自己后本轮结束不应被拦：%s", res)
	}
	e.waitFor("主调度记为已下线", func() bool { return e.session("claude:ss-pm").OfflineAt != nil })

	// 6. 会话时间线：谁、何时、理由
	var turns struct {
		Turns []struct {
			Items []struct {
				Kind     string `json:"kind"`
				Via      string `json:"via"`
				Text     string `json:"text"`
				PeerRole string `json:"peer_role"`
				At       string `json:"at"`
			} `json:"items"`
		} `json:"turns"`
	}
	e.call("GET", "/api/sessions/claude:ss-dev/turns", nil, &turns)
	found := false
	for _, tn := range turns.Turns {
		for _, it := range tn.Items {
			if it.Kind == store.ActStopBy && it.Via == store.RelayDirectiveStop && it.PeerRole == "pm" && it.Text == "R-2 改派" && it.At != "" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("开发的会话时间线应有主调度发出停下提醒的记录：%+v", turns)
	}
}
