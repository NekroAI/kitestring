package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-667：开 agy 会话的额度检查只看所选模型所在的组。
func TestAgy5hLowByModel(t *testing.T) {
	mk := func(withModels bool, def string) *protocol.AgyQuota {
		q := &protocol.AgyQuota{DefaultModel: def, Groups: []protocol.AgyQuotaGroup{
			{Name: "Claude and GPT models", Buckets: []protocol.AgyQuotaBucket{{Window: "5h", Remaining: 0.05}, {Window: "weekly", Remaining: 0.9}}},
			{Name: "Gemini Models", Buckets: []protocol.AgyQuotaBucket{{Window: "5h", Remaining: 0.8}}},
		}}
		if withModels {
			q.Groups[0].Models = []string{"Claude Opus 5.5", "Claude Sonnet 5.5"}
			q.Groups[1].Models = []string{"Gemini 4 Neon", "Gemini 4 Carbon"}
		}
		return q
	}
	for _, withModels := range []bool{true, false} {
		q := mk(withModels, "")
		if low, _ := agy5hLow(q, "gemini-4-neon-high"); low {
			t.Fatalf("Gemini 组充足，开 Gemini 应放行（models=%v）", withModels)
		}
		if low, g := agy5hLow(q, "claude-opus-5-5"); !low || g != "Claude and GPT models" {
			t.Fatalf("开 Claude 应被拦并写明组：%v %q", low, g)
		}
		if low, g := agy5hLow(q, "unknown-model"); !low || g != "Claude and GPT models" {
			t.Fatalf("对不上组按任一组不足拦：%v %q", low, g)
		}
	}
	// 没指定模型且读不到默认模型：从严，任一组不足就拦
	if low, g := agy5hLow(mk(true, ""), ""); !low || g != "Claude and GPT models" {
		t.Fatalf("读不到默认模型应从严拦下：%v %q", low, g)
	}
	// 读得到默认模型：按它所在组判断
	if low, _ := agy5hLow(mk(true, "Gemini 4 Neon (High)"), ""); low {
		t.Fatal("默认模型在 Gemini 组，应放行")
	}
	if low, g := agy5hLow(mk(true, "Claude Opus 5.5"), ""); !low || g != "Claude and GPT models" {
		t.Fatalf("默认模型在 Claude 组应被拦：%v %q", low, g)
	}
	if low, _ := agy5hLow(nil, "x"); low {
		t.Fatal("无额度数据不拦")
	}
}

// R-626：设备上报 Antigravity 剩余额度，Hub 只存内存，设备列表与会话列表都带上；没上报的设备省略。
func TestDeviceAgyQuotaReport(t *testing.T) {
	e := newShareEnv(t)
	withQ, err := e.h.store.CreateDevice(e.ctx, "mac-agy", HashToken("tok-agy"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.h.store.CreateDevice(e.ctx, "mac-plain", HashToken("tok-plain")); err != nil {
		t.Fatal(err)
	}
	reset := time.Date(2026, 12, 6, 9, 4, 29, 0, time.UTC)
	c := &deviceConn{dev: withQ, out: make(chan protocol.Envelope, 8)}
	e.h.handleDeviceMsg(e.ctx, c, protocol.Envelope{Type: protocol.MsgAgyQuota, AgyQuota: &protocol.AgyQuota{
		CheckedAt: time.Now().UTC(),
		Groups: []protocol.AgyQuotaGroup{{Name: "Gemini Models", Buckets: []protocol.AgyQuotaBucket{
			{Window: "5h", Remaining: 0.12, ResetAt: &reset},
			{Window: "weekly", Remaining: 0.99},
		}}},
	}})

	var out struct {
		Devices []store.Device `json:"devices"`
	}
	e.do(e.owner, "GET", "/api/devices", nil, &out, 200)
	got := map[string]store.Device{}
	for _, d := range out.Devices {
		got[d.Name] = d
	}
	q := got["mac-agy"].AgyQuota
	if q == nil || len(q.Groups) != 1 || q.Groups[0].Buckets[0].Remaining != 0.12 || q.Groups[0].Buckets[0].ResetAt == nil {
		t.Fatalf("mac-agy 应带额度：%+v", q)
	}
	if got["mac-plain"].AgyQuota != nil {
		t.Fatalf("未上报的设备应省略额度：%+v", got["mac-plain"].AgyQuota)
	}

	var sess struct {
		Devices []store.Device `json:"devices"`
	}
	e.do(e.owner, "GET", "/api/sessions", nil, &sess, 200)
	found := false
	for _, d := range sess.Devices {
		if d.Name == "mac-agy" && d.AgyQuota != nil {
			found = true
		}
	}
	if !found {
		t.Fatal("会话列表里的设备也应带额度")
	}
}

// R-626：headless 拉起时，旧会话的退场通知不再让用户「勿关窗口 / 本窗口 /resume」，改写接手办法。
func TestRelayExitNoteHeadless(t *testing.T) {
	hd := store.RelayHandoff{Code: "H-9", FromTool: "agy", FromSession: "agy:old", ToTitle: "开发 · 接班 #1", SpawnMode: store.RelaySpawnHeadless}
	sess := store.Session{Key: "agy:abcdef12-0000"}
	note := relayOldSessionExitNote(hd, sess, "abcdef12-0000", "abcdef12")
	if strings.Contains(note, "/resume") || strings.Contains(note, "请勿关闭") || !strings.Contains(note, "先在工作台结束会话") || !strings.Contains(note, "agy -r abcdef12-0000") {
		t.Fatalf("unexpected headless exit note:\n%s", note)
	}
	hd.SpawnMode = store.RelaySpawnAuto
	if note := relayOldSessionExitNote(hd, sess, "abcdef12-0000", "abcdef12"); !strings.Contains(note, "/resume abcdef12") {
		t.Fatalf("LS 路径仍应给 /resume 指引：\n%s", note)
	}
}
