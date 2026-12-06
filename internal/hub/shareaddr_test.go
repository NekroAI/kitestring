package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestShareAddrSettings(t *testing.T) {
	all := Settings{ShareURL: "https://share.example.com", PublicURL: "https://ks.example.com", AccelURL: "https://accel.example.com:8443"}
	if got := strings.Join(all.shareAddrs(), ","); got != "share,public,accel" {
		t.Fatalf("可选地址 = %s", got)
	}
	if all.defaultShareAddr() != "share" {
		t.Fatalf("填了分享地址时默认应是分享地址")
	}
	noShare := Settings{PublicURL: "https://ks.example.com", AccelURL: "https://accel.example.com:8443"}
	if noShare.defaultShareAddr() != "public" {
		t.Fatalf("没填分享地址时默认应是对外地址")
	}
	// 只有加速地址没对外地址：不能选加速地址（入口要用对外地址）
	if got := (Settings{ShareURL: "https://share.example.com", AccelURL: "https://a.example.com"}).shareAddrs(); len(got) != 1 {
		t.Fatalf("没填对外地址时不应能选加速地址：%v", got)
	}
	if _, err := noShare.pickShareAddr("share"); err == nil {
		t.Fatalf("选了没填的地址应报错")
	}
	if a, err := noShare.pickShareAddr(""); err != nil || a != "public" {
		t.Fatalf("不选时用默认值：%q %v", a, err)
	}
	cases := []struct{ addr, base, ai, fb string }{
		{"", "https://share.example.com", "https://share.example.com", ""},
		{"share", "https://share.example.com", "https://share.example.com", ""},
		{"public", "https://ks.example.com", "https://ks.example.com", ""},
		{"accel", "https://ks.example.com", "https://accel.example.com:8443", "https://ks.example.com"},
	}
	for _, c := range cases {
		if all.shareBase(c.addr) != c.base || all.shareAIBase(c.addr) != c.ai || all.shareAIFallback(c.addr) != c.fb {
			t.Errorf("addr=%q：base=%s ai=%s fb=%s", c.addr, all.shareBase(c.addr), all.shareAIBase(c.addr), all.shareAIFallback(c.addr))
		}
	}
	// 所选地址后来被清空：退回默认取法
	if got := noShare.shareBase("share"); got != "https://ks.example.com" {
		t.Fatalf("分享地址清空后应退回对外地址：%s", got)
	}
}

// 新建、修改分享时选地址；链接和网页入口按所选地址（R-636）。
func TestShareAddrFlow(t *testing.T) {
	e := newShareEnv(t)
	s, _ := e.h.Settings(e.ctx)
	s.AccelURL, s.ShareURL, s.PublicURL = "https://accel.example.com:8443", "https://share.example.com", "https://ks.example.com"
	if err := e.h.SaveSettings(e.ctx, s); err != nil {
		t.Fatal(err)
	}
	var addrs struct {
		Choices []ShareAddrChoice `json:"choices"`
		Default string            `json:"default"`
	}
	e.do(e.owner, "GET", "/api/shares/addrs", nil, &addrs, 200)
	if len(addrs.Choices) != 3 || addrs.Default != "share" || addrs.Choices[2].URL != "https://accel.example.com:8443" {
		t.Fatalf("可选地址：%+v", addrs)
	}
	items := []map[string]any{{"kind": "req", "ref": e.ra.Code}}
	want := map[string]string{"": "https://share.example.com", "share": "https://share.example.com", "public": "https://ks.example.com", "accel": "https://ks.example.com"}
	tokens, ids := map[string]string{}, map[string]string{}
	for addr, base := range want {
		body := map[string]any{"name": "地址" + addr, "links": []string{"小王"}, "items": items}
		if addr != "" {
			body["addr"] = addr
		}
		v := e.createShare(body)
		l := linkByName(v, "小王")
		if l.URL != base+l.Path {
			t.Errorf("addr=%q 链接 = %s", addr, l.URL)
		}
		if addr == "" && (v.Addr != "share" || v.AddrUsed != "share") {
			t.Errorf("不选时应存默认值：%q %q", v.Addr, v.AddrUsed)
		}
		tokens[addr], ids[addr] = l.Token, v.ID
	}

	// 网页入口：选了分享地址 / 对外地址的分享不改写成经加速地址加载，选了加速地址的照旧
	web := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(accelTestIndex))
	})
	page := e.h.shareHostPage(e.h.accelPage(e.h.shareMeta(web)))
	serve := func(path string) string {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		r.Host = "ks.example.com"
		page.ServeHTTP(rec, r)
		return rec.Body.String()
	}
	for _, a := range []string{"share", "public"} {
		if got := serve("/s/" + tokens[a]); strings.Contains(got, "__KS_ACCEL") || strings.Contains(got, "accel.example.com") {
			t.Errorf("选了 %s 的分享不应出现加速地址", a)
		}
	}
	if got := serve("/s/" + tokens["share"]); !strings.Contains(got, `og:url" content="https://share.example.com/s/`) {
		t.Errorf("分享页元信息应按所选地址：\n%s", got)
	}
	if got := serve("/s/" + tokens["accel"] + "/discuss"); !strings.Contains(got, "__KS_ACCEL") {
		t.Errorf("选了加速地址的分享应经加速地址加载")
	}
	if got := serve("/settings"); !strings.Contains(got, "__KS_ACCEL") {
		t.Errorf("所有者页面照旧经加速地址加载")
	}

	// 修改：改成加速地址后链接入口仍是对外地址；选没填的地址拒收
	var v ShareView
	e.do(e.owner, "PUT", "/api/shares/"+ids["public"], map[string]any{"addr": "accel"}, &v, 200)
	if v.Addr != "accel" || v.AddrUsed != "accel" || linkByName(v, "小王").URL != "https://ks.example.com"+linkByName(v, "小王").Path {
		t.Fatalf("改地址：%q %q %s", v.Addr, v.AddrUsed, linkByName(v, "小王").URL)
	}
	s.ShareURL = ""
	if err := e.h.SaveSettings(e.ctx, s); err != nil {
		t.Fatal(err)
	}
	e.do(e.owner, "PUT", "/api/shares/"+ids["public"], map[string]any{"addr": "share"}, nil, 400)
	e.do(e.owner, "POST", "/api/shares", map[string]any{"name": "x", "addr": "share", "items": items}, nil, 400)
	// 分享地址清空后，原来选分享地址的分享退回对外地址
	e.do(e.owner, "GET", "/api/shares/"+ids["share"], nil, &v, 200)
	if v.AddrUsed != "public" || linkByName(v, "小王").URL != "https://ks.example.com"+linkByName(v, "小王").Path {
		t.Fatalf("分享地址清空后应退回对外地址：%q %s", v.AddrUsed, linkByName(v, "小王").URL)
	}
}

// AI 提分享申请不能选地址；批准时选加速地址：邀请入口是对外地址，访客 AI 接入说明用加速地址并附对外地址作备用（R-636）。
func TestShareAddrDiscuss(t *testing.T) {
	e := &discussEnv{hookTestEnv: newHookTestEnv(t)}
	s, _ := e.h.Settings(e.ctx)
	s.AccelURL, s.ShareURL, s.PublicURL = "https://accel.example.com:8443", "https://share.example.com", "https://ks.example.com"
	if err := e.h.SaveSettings(e.ctx, s); err != nil {
		t.Fatal(err)
	}
	apply := func(addr string) (string, DiscussionView) {
		in := map[string]any{"session_key": e.devKey, "title": "地址" + addr, "guests": []string{"阿宁"}, "days": 7, "addr": "accel"}
		e.mustJSON(e.a("POST", "/api/agent/discussions/request", in), 422, nil) // 申请方不能选地址
		delete(in, "addr")
		var req AgentDiscussion
		e.mustJSON(e.a("POST", "/api/agent/discussions/request", in), 200, &req)
		body := map[string]any{"title": "地址" + addr, "items": []any{}, "sessions": []string{e.devKey}, "guests": []string{"阿宁"}, "bg_public": "", "bg_internal": ""}
		if addr != "" {
			body["addr"] = addr
		}
		var v DiscussionView
		e.mustJSON(e.w("POST", "/api/discussions/"+req.DecisionRef+"/approve", body), 200, &v)
		return req.DecisionRef, v
	}
	invite := func(code string) DiscussInvite {
		var inv struct {
			Invites []DiscussInvite      `json:"invites"`
			Shared  *DiscussSharedInvite `json:"shared"`
		}
		e.mustJSON(e.w("GET", "/api/discussions/"+code+"/invites", nil), 200, &inv)
		if len(inv.Invites) != 1 || inv.Shared == nil {
			t.Fatalf("应有专属邀请和共用邀请：%+v", inv)
		}
		if !strings.HasPrefix(inv.Shared.URL, strings.SplitN(inv.Invites[0].URL, "/s/", 2)[0]) {
			t.Fatalf("共用邀请和专属邀请应用同一地址：%s / %s", inv.Shared.URL, inv.Invites[0].URL)
		}
		return inv.Invites[0]
	}
	// 不选：按默认的分享地址
	_, v := apply("")
	if i := invite(v.Code); !strings.HasPrefix(i.URL, "https://share.example.com/s/") || !strings.Contains(i.Text, "https://share.example.com/s/") {
		t.Fatalf("默认应用分享地址：%s", i.URL)
	}
	// 选加速地址
	_, v = apply("accel")
	i := invite(v.Code)
	if !strings.HasPrefix(i.URL, "https://ks.example.com/s/") || strings.Contains(i.Text, "accel.example.com") {
		t.Fatalf("选加速地址时邀请入口应是对外地址：%s\n%s", i.URL, i.Text)
	}
	e.token = strings.TrimPrefix(i.Path, "/s/")
	code, out := e.plain("GET", "/agent", nil)
	if code != 200 || !strings.Contains(out, "https://accel.example.com:8443/s/") || !strings.Contains(out, "换成 https://ks.example.com") {
		t.Fatalf("访客 AI 接入说明应用加速地址并附备用：%d\n%s", code, out)
	}
	// 选对外地址：接入说明只出现对外地址
	_, v = apply("public")
	i = invite(v.Code)
	e.token = strings.TrimPrefix(i.Path, "/s/")
	_, out = e.plain("GET", "/agent", nil)
	if !strings.Contains(out, "https://ks.example.com/s/") || strings.Contains(out, "accel.example.com") || strings.Contains(out, "share.example.com") {
		t.Fatalf("选对外地址时只应出现对外地址：\n%s", out)
	}
}
