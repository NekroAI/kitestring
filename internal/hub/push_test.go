package hub

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/notify"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestIsApplePushSubR647(t *testing.T) {
	cases := []struct {
		name string
		sub  store.PushSub
		want bool
	}{
		{"apple web push", store.PushSub{Endpoint: "https://web.push.apple.com/QABCDEF", Name: "iPhone · 主屏 App"}, true},
		{"apple safari mac", store.PushSub{Endpoint: "https://web.push.apple.com/QXYZ", Name: "Mac · Safari"}, true},
		{"apple subdomain", store.PushSub{Endpoint: "https://s1.push.apple.com/abc", Name: "设备"}, true},
		{"iphone name fallback", store.PushSub{Endpoint: "https://example.test/push/1", Name: "iPhone · 主屏 App"}, true},
		{"ipad name fallback", store.PushSub{Endpoint: "https://example.test/push/2", Name: "iPad · 主屏 App"}, true},
		{"android chrome fcm", store.PushSub{Endpoint: "https://fcm.googleapis.com/fcm/send/abc", Name: "Android · Chrome"}, false},
		{"mac chrome fcm", store.PushSub{Endpoint: "https://fcm.googleapis.com/fcm/send/def", Name: "Mac · Chrome"}, false},
		{"firefox mozilla", store.PushSub{Endpoint: "https://updates.push.services.mozilla.com/wpush/v2/abc", Name: "Mac · Firefox"}, false},
	}
	for _, tc := range cases {
		if got := isApplePushSub(tc.sub); got != tc.want {
			t.Errorf("%s: isApplePushSub(%+v) = %v, want %v", tc.name, tc.sub, got, tc.want)
		}
	}
}

func TestPushPayloadAndDismissRingR647(t *testing.T) {
	e := newR627Env(t)

	// 1. 按条目标签输出，避免同类通知互相覆盖
	raw := e.h.pushBody(notify.Message{Event: notify.EventDecisionRaised, Tag: pushTagDecision("D-42"), Title: "新决策 D-42", Body: "选方案"}, "/?d=D-42")
	var p pushPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	if p.Tag != "D-42" || p.Type != "" || len(p.Dismiss) != 0 {
		t.Fatalf("unexpected visible push payload: %+v", p)
	}

	// 2. 记录已处理标签：去重，不重复返回
	if fresh := e.h.recordPushDismissed([]string{"D-42", "R-10", "D-42"}); !slices.Equal(fresh, []string{"D-42", "R-10"}) {
		t.Fatalf("expected fresh [D-42 R-10], got %v", fresh)
	}
	if fresh := e.h.recordPushDismissed([]string{"D-42"}); len(fresh) != 0 {
		t.Fatalf("duplicate dismiss should not re-trigger: %v", fresh)
	}

	// 3. 下条可见推送顺带携带已处理标签（且排除自身 tag），满足 iOS D-11664
	gotDismiss := e.h.recentPushDismissed("D-43")
	if !slices.Equal(gotDismiss, []string{"R-10", "D-42"}) {
		t.Fatalf("expected dismiss list [R-10 D-42], got %v", gotDismiss)
	}
	raw2 := e.h.pushBodyWithDismiss(notify.Message{Event: notify.EventDecisionRaised, Tag: "D-43", Title: "新决策 D-43", Body: "确认"}, "/?d=D-43", gotDismiss)
	var p2 pushPayload
	if err := json.Unmarshal(raw2, &p2); err != nil {
		t.Fatal(err)
	}
	if p2.Tag != "D-43" || !slices.Equal(p2.Dismiss, []string{"R-10", "D-42"}) {
		t.Fatalf("unexpected piggyback payload: %+v", p2)
	}

	// 4. 重开条目（如退回后再次交验收 R-10）会移出已处理列表，避免后续新推送误关
	e.h.clearPushDismissed("R-10")
	if rem := e.h.recentPushDismissed("D-44"); !slices.Equal(rem, []string{"D-42"}) {
		t.Fatalf("R-10 should be removed after clearPushDismissed, got %v", rem)
	}

	// 5. 跨设备静默清除载荷格式
	var dp pushPayload
	if err := json.Unmarshal(pushDismissBody([]string{"D-42", "R-10"}), &dp); err != nil {
		t.Fatal(err)
	}
	if dp.Type != "dismiss" || !slices.Equal(dp.Tags, []string{"D-42", "R-10"}) || dp.Title != "" {
		t.Fatalf("unexpected dismiss payload: %+v", dp)
	}
}

func TestPushActiveTagsAndCrossDeviceDismissR647(t *testing.T) {
	e := newR627Env(t)
	ctx := context.Background()

	pid, err := e.st.ResolveProject(ctx, e.dev.ID, "/tmp/r647", nil)
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	hits := map[string]int{}
	svc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer svc.Close()
	SetPushClient(svc.Client())
	defer SetPushClient(http.DefaultClient)

	hitCount := func(path string) int {
		mu.Lock()
		defer mu.Unlock()
		return hits[path]
	}
	waitHit := func(path string, want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if hitCount(path) >= want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s hits >= %d, got %d", path, want, hitCount(path))
	}

	doWeb := func(method, path string, body any) (int, string) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, e.srv.URL+path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := e.owner.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// 注册桌面 Chrome 与 iPhone 主屏 App 两条推送订阅
	b64 := base64.RawURLEncoding.EncodeToString
	mkSub := func(path, name string) {
		key, _ := ecdh.P256().GenerateKey(rand.Reader)
		secret := make([]byte, 16)
		_, _ = rand.Read(secret)
		code, raw := doWeb("POST", "/api/push/subscribe", map[string]any{
			"endpoint": svc.URL + path,
			"p256dh":   b64(key.PublicKey().Bytes()),
			"auth":     b64(secret),
			"name":     name,
		})
		if code != 200 {
			t.Fatalf("subscribe %s failed: %d %s", name, code, raw)
		}
	}
	mkSub("/chrome", "Mac · Chrome")
	mkSub("/iphone", "iPhone · 主屏 App")

	// 1. 提出 3 条决策（D-1 已推送、D-2 已推送、D-unpushed 未推送如离开期间压住）+ 1 条待验收需求（R-1 已推送）
	d1, err := e.st.CreateDecision(ctx, store.Decision{Kind: store.KindDecision, ProjectID: pid, Question: "方案一？", Options: []string{"A", "B"}})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := e.st.CreateDecision(ctx, store.Decision{Kind: store.KindDecision, ProjectID: pid, Question: "方案二？", Options: []string{"C", "D"}})
	if err != nil {
		t.Fatal(err)
	}
	dUnpushed, err := e.st.CreateDecision(ctx, store.Decision{Kind: store.KindDecision, ProjectID: pid, Question: "被压住未推的决策？", Options: []string{"E", "F"}})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: pid, Title: "推送清理", Status: store.ReqReview})
	if err != nil {
		t.Fatal(err)
	}
	// 模拟 D-1、D-2、R-1 实际发出可见推送（双方各收 3 条），dUnpushed 未发出推送
	for _, msg := range []notify.Message{
		{Event: notify.EventDecisionRaised, Tag: pushTagDecision(d1.Code), Title: "新决策 " + d1.Code, Body: d1.Question},
		{Event: notify.EventDecisionRaised, Tag: pushTagDecision(d2.Code), Title: "新决策 " + d2.Code, Body: d2.Question},
		{Event: notify.EventRequirementReview, Tag: pushTagRequirement(r1.Code), Title: "待验收 " + r1.Code, Body: r1.Title},
	} {
		if sent, err := e.h.sendPush(ctx, msg, "/", ""); err != nil || sent != 2 {
			t.Fatalf("sendPush %s failed: sent=%d err=%v", msg.Tag, sent, err)
		}
	}
	waitHit("/chrome", 3)
	waitHit("/iphone", 3)

	getActive := func() []string {
		t.Helper()
		code, raw := doWeb("GET", "/api/push/active", nil)
		if code != 200 {
			t.Fatalf("GET /api/push/active failed: %d %s", code, raw)
		}
		var out struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out.Tags
	}

	got := getActive()
	for _, want := range []string{d1.Code, d2.Code, dUnpushed.Code, r1.Code} {
		if !slices.Contains(got, want) {
			t.Fatalf("active tags should contain %s, got %v", want, got)
		}
	}

	// 2. 答复从未推送过的 dUnpushed：不应给 Chrome 或 iPhone 发静默清除推（勿扰/代答不误推）
	code, raw := doWeb("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": dUnpushed.Code, "answer": "E"}},
	})
	if code != 200 {
		t.Fatalf("answer dUnpushed failed: %d %s", code, raw)
	}
	time.Sleep(120 * time.Millisecond)
	if n := hitCount("/chrome"); n != 3 {
		t.Fatalf("unpushed decision must NOT trigger silent dismiss push, chrome hits=%d", n)
	}
	if n := hitCount("/iphone"); n != 3 {
		t.Fatalf("iPhone must NOT receive silent dismiss push, iphone hits=%d", n)
	}

	// 3. 在工作台答复已推送的 D-1：Chrome 应收到 1 条静默清除推送，iPhone 绝不收到静默推送（防掉订阅）
	code, raw = doWeb("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": d1.Code, "answer": "A"}},
	})
	if code != 200 {
		t.Fatalf("answer D-1 failed: %d %s", code, raw)
	}
	waitHit("/chrome", 4)
	time.Sleep(120 * time.Millisecond)
	if n := hitCount("/iphone"); n != 3 {
		t.Fatalf("iPhone must NOT receive silent dismiss push, got %d", n)
	}
	got = getActive()
	if slices.Contains(got, d1.Code) || !slices.Contains(got, d2.Code) || !slices.Contains(got, r1.Code) {
		t.Fatalf("after answering D-1, active tags should drop D-1 and keep D-2/R-1, got %v", got)
	}

	// 4. 在工作台验收通过已推送的 R-1：Chrome 再收 1 条清除推送，iPhone 仍为 3，未处理的 D-2 保留
	code, raw = doWeb("POST", "/api/reviews", map[string]any{
		"items": []map[string]any{{"ref": r1.Code, "verdict": "accept"}},
	})
	if code != 200 {
		t.Fatalf("accept R-1 failed: %d %s", code, raw)
	}
	waitHit("/chrome", 5)
	time.Sleep(120 * time.Millisecond)
	if n := hitCount("/iphone"); n != 3 {
		t.Fatalf("iPhone must NOT receive silent dismiss push on review accept, got %d", n)
	}
	got = getActive()
	if slices.Contains(got, r1.Code) || !slices.Contains(got, d2.Code) {
		t.Fatalf("after accepting R-1, active tags should drop R-1 and keep D-2, got %v", got)
	}

	// 5. iOS 顺带清理列表包含已处理的 D-1 与 R-1，不含未处理的 D-2
	recent := e.h.recentPushDismissed("D-999")
	if !slices.Contains(recent, d1.Code) || !slices.Contains(recent, r1.Code) || slices.Contains(recent, d2.Code) {
		t.Fatalf("expected recent dismissed to include %s & %s (not %s), got %v", d1.Code, r1.Code, d2.Code, recent)
	}

	// 6. 下一条可见推送（如新决策 D-999）仍同时发给 Chrome 与 iPhone（携带 dismiss 顺带清理）
	if sent, err := e.h.sendPush(ctx, notify.Message{Event: notify.EventDecisionRaised, Tag: "D-999", Title: "新决策", Body: "确认"}, "/", ""); err != nil || sent != 2 {
		t.Fatalf("visible push should reach both Chrome and iPhone, sent=%d err=%v", sent, err)
	}
	waitHit("/chrome", 6)
	waitHit("/iphone", 4)
}
