package hub

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// R-621：讨论正文里引用分享内容、范围外引用拒绝发送、会话申请修改分享范围。

func TestRefCodes(t *testing.T) {
	got := refCodes("看 R-12 和 A-3，P-7。不算：R-95-D、xR-1、R-、AR-2；重复 R-12；A-30（括号）")
	want := []string{"R-12", "A-3", "P-7", "A-30"}
	if !slices.Equal(got, want) {
		t.Fatalf("refCodes = %v，应为 %v", got, want)
	}
	if got := splitCodes("r-1, A-2,,X-3,A-2,R-9-x"); !slices.Equal(got, []string{"R-1", "A-2"}) {
		t.Fatalf("splitCodes = %v", got)
	}
}

func TestParseItemRefs(t *testing.T) {
	items, err := parseItemRefs("p1", []string{"r-3", "P-2", "A-9", "batch:G12", "类别：车轮", " "})
	if err != nil {
		t.Fatal(err)
	}
	want := []shareItemIn{
		{Kind: store.ShareKindReq, Ref: "R-3"},
		{Kind: store.ShareKindPlan, Ref: "P-2"},
		{Kind: store.ShareKindAsset, Ref: "A-9", Auto: true},
		{Kind: store.ShareKindAssetBatch, Ref: "p1/G12", Auto: true},
		{Kind: store.ShareKindAssetCat, Ref: "p1/车轮", Auto: true},
	}
	if !slices.Equal(items, want) {
		t.Fatalf("parseItemRefs = %+v", items)
	}
	if _, err := parseItemRefs("p1", []string{"D-3"}); err == nil {
		t.Fatal("D-x 不是分享内容，应拒绝")
	}
}

// refsEnv：讨论环境上再推一篇文档素材（在分享里）和一张图（不在分享里）。
type refsEnv struct {
	*discussEnv
	reqIn, reqOut string // 分享里 / 范围外的需求编号
	docIn, imgOut string // 分享里 / 范围外的素材编号
}

func newRefsEnv(t *testing.T) *refsEnv {
	t.Helper()
	e := &refsEnv{discussEnv: newDiscussEnv(t)}
	reqs, _ := e.st.ListRequirements(e.ctx, e.projID, nil)
	for _, r := range reqs {
		switch r.Title {
		case "接入说明":
			e.reqIn = r.Code
		case "范围外":
			e.reqOut = r.Code
		}
	}
	file := func(name, mime string, body []byte) protocol.AssetFile {
		f, err := e.st.CreateFile(e.ctx, name, mime, name+string(body), int64(len(body)), "device:x")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.h.filePath(f.ID), body, 0o600); err != nil {
			t.Fatal(err)
		}
		return protocol.AssetFile{ID: f.ID, Name: name, Size: int64(len(body))}
	}
	doc := file("north.md", "text/markdown", []byte("# 北境\n\n设定正文"))
	img := file("crate.png", "image/png", append(append([]byte{}, pngHead...), 'z'))
	sub := store.AssetSubmitter{Kind: store.SubmitterSession, Ref: e.devKey}
	if _, err := e.st.PushAssets(e.ctx, store.NewAssetPush{ProjectID: e.projID, Submitter: sub, Batch: "L1", Items: []protocol.AssetItem{
		{Key: "north", Kind: "doc", Category: "设定", File: &doc},
		{Key: "crate", Kind: protocol.AssetImage, Category: "概念图", File: &img},
	}}); err != nil {
		t.Fatal(err)
	}
	list, _ := e.st.ListAssets(e.ctx, store.AssetFilter{})
	for _, a := range list {
		switch a.Key {
		case "north":
			e.docIn = a.Code
		case "crate":
			e.imgOut = a.Code
		}
	}
	// 文档挂进分享（跟随新版本）
	c, err := e.h.loadDiscuss(e.ctx, e.code)
	if err != nil {
		t.Fatal(err)
	}
	sh, _ := e.st.GetShare(e.ctx, c.d.ShareID)
	items, err := e.st.NormShareItems(e.ctx, append(sh.Items, store.ShareItem{Kind: store.ShareKindAsset, Ref: e.docIn, Auto: true}), sh.Items...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateShare(e.ctx, sh.ID, store.ShareUpdate{Items: items}); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *refsEnv) guestGet(path string, out any) int {
	e.t.Helper()
	resp, err := http.Get(e.ts.URL + "/api/share/" + e.token + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if out != nil && resp.StatusCode == 200 {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("解析失败：%v：%s", err, b)
		}
	}
	return resp.StatusCode
}

func TestDiscussRefs(t *testing.T) {
	e := newRefsEnv(t)
	codes := strings.Join([]string{e.reqIn, e.reqOut, e.docIn, e.imgOut, "A-99999"}, ",")

	// 所有者：都能看到，标出在不在分享里
	var own struct{ Refs []DiscussRef }
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/refs?codes="+codes, nil), 200, &own)
	in := map[string]bool{}
	for _, r := range own.Refs {
		in[r.Code] = r.InScope
	}
	if len(own.Refs) != 4 || !in[e.reqIn] || in[e.reqOut] || !in[e.docIn] || in[e.imgOut] {
		t.Fatalf("所有者看到的引用不对：%+v", own.Refs)
	}

	// 访客：只有分享里的；素材带最新版本
	var g struct{ Refs []DiscussRef }
	if code := e.guestGet("/discussion/refs?codes="+codes, &g); code != 200 {
		t.Fatalf("访客取引用 → %d", code)
	}
	if len(g.Refs) != 2 {
		t.Fatalf("访客只应看到分享里的两项：%+v", g.Refs)
	}
	for _, r := range g.Refs {
		if r.Code == e.docIn && (r.Kind != "asset" || r.Version != 1 || r.Latest == nil || r.AssetKind != "doc") {
			t.Fatalf("素材引用应带最新版本：%+v", r)
		}
	}
	// 后端校验：访客点不开范围外的需求和素材
	if code := e.guestGet("/requirements/"+e.reqOut, nil); code != 404 {
		t.Fatalf("访客看范围外的需求应被拒：%d", code)
	}
	if code := e.guestGet("/assets/"+e.imgOut, nil); code != 404 {
		t.Fatalf("访客看范围外的素材应被拒：%d", code)
	}
	if code := e.guestGet("/assets/"+e.docIn, nil); code != 200 {
		t.Fatalf("访客看分享里的素材应能打开：%d", code)
	}
	// 外部 AI 读分享里的文档全文
	if code, out := e.plain("GET", "/content/"+e.docIn, nil); code != 200 || !strings.Contains(out, "设定正文") {
		t.Fatalf("外部 AI 读文档 %d：%s", code, out)
	}
	if code, _ := e.plain("GET", "/content/"+e.imgOut, nil); code == 200 {
		t.Fatal("外部 AI 不应读到范围外的素材")
	}
}

func TestDiscussOutOfScopeAndScopeRequest(t *testing.T) {
	e := newRefsEnv(t)

	// 会话引用范围内的内容照常发送
	resp, data := e.sessionSay(e.devKey, "设定见 "+e.docIn+"，需求见 "+e.reqIn)
	e.ok(resp, data)
	// 引用范围外的：拒绝发送，提示写明编号和怎样申请
	resp, data = e.sessionSay(e.devKey, "再看看 "+e.reqOut+" 和 "+e.imgOut+"，还有不存在的 A-99999")
	if resp.StatusCode != 422 {
		t.Fatalf("引用范围外的内容应拒绝发送：%d %s", resp.StatusCode, data)
	}
	msg := string(data)
	for _, want := range []string{e.reqOut, e.imgOut, "ks discuss scope " + e.code, "--add " + e.reqOut, "discuss_scope"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("拒绝提示缺「%s」：%s", want, msg)
		}
	}
	if strings.Contains(msg, "A-99999") {
		t.Fatalf("不存在的编号不算范围外：%s", msg)
	}
	// 网页上你发言不拦（访客看到的是虚线编号）
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/messages", map[string]any{"text": "我补充 " + e.reqOut}), 200, nil)

	// 申请修改分享范围：理由必填；已在分享里的不再申请
	e.mustJSON(e.a("POST", "/api/agent/discussions/"+e.code+"/scope", map[string]any{"session_key": e.devKey, "add": []string{e.reqOut}}), 400, nil)
	var bad struct{ Detail string }
	e.mustJSON(e.a("POST", "/api/agent/discussions/"+e.code+"/scope", map[string]any{"session_key": e.devKey, "add": []string{e.reqIn}, "reason": "给访客看"}), 400, &bad)
	if !strings.Contains(bad.Detail, "已经在分享里") {
		t.Fatalf("已在分享里的应提示不用申请：%+v", bad)
	}
	var out struct {
		Decision string `json:"decision"`
		Message  string `json:"message"`
	}
	e.mustJSON(e.a("POST", "/api/agent/discussions/"+e.code+"/scope", map[string]any{"session_key": e.devKey, "add": []string{e.reqOut, e.imgOut, e.reqIn}, "reason": "访客问到了这两项"}), 200, &out)
	if out.Decision == "" || !strings.Contains(out.Message, "待处理") || !strings.Contains(out.Message, e.reqIn+" 已经在分享里") {
		t.Fatalf("申请回执不对：%+v", out)
	}
	dec, err := e.st.GetDecision(e.ctx, out.Decision)
	if err != nil {
		t.Fatal(err)
	}
	if dec.RequestKind != store.RequestShareScope || !dec.Approval || dec.Hard != "permission" || !strings.Contains(dec.Context, "要加给访客看的内容") {
		t.Fatalf("申请应是批准类、硬规则 permission：%+v", dec)
	}
	var v ScopeRequestView
	e.mustJSON(e.w("GET", "/api/scope-requests/"+out.Decision, nil), 200, &v)
	if len(v.Items) != 2 || v.Discussion != e.code || !v.Active || v.Reason != "访客问到了这两项" {
		t.Fatalf("审批卡内容不对：%+v", v)
	}
	sh0, _ := e.st.GetShare(e.ctx, v.ShareID)

	// 审批卡上去掉范围外的图、只批准需求
	e.mustJSON(e.w("POST", "/api/scope-requests/"+out.Decision+"/approve", map[string]any{"items": []map[string]any{{"kind": "req", "ref": e.reqOut}}, "note": "图先不给"}), 200, &v)
	if v.Verdict != store.VerdictApproved || len(v.Items) != 1 {
		t.Fatalf("批准后应只加了需求：%+v", v)
	}
	sh1, _ := e.st.GetShare(e.ctx, v.ShareID)
	if len(sh1.Items) != len(sh0.Items)+1 || sh1.Name != sh0.Name || !sameTime(sh1.ExpiresAt, sh0.ExpiresAt) || len(sh1.Links) != len(sh0.Links) {
		t.Fatalf("只应加内容、不改别的设置：前 %+v 后 %+v", sh0, sh1)
	}
	dec, _ = e.st.GetDecision(e.ctx, out.Decision)
	text := approvalText(dec)
	if !strings.Contains(text, e.reqOut) || !strings.Contains(text, "没有加") || !strings.Contains(text, e.imgOut) || !strings.Contains(text, "图先不给") {
		t.Fatalf("送回会话的答复不对：%s", text)
	}
	// 范围生效：访客能点开，会话可以引用了；讨论里有一条纸鸢记录
	if code := e.guestGet("/requirements/"+e.reqOut, nil); code != 200 {
		t.Fatalf("批准后访客应能看到：%d", code)
	}
	resp, data = e.sessionSay(e.devKey, "补充 "+e.reqOut)
	e.ok(resp, data)
	msgs, _ := e.st.DiscussMessagesAfter(e.ctx, e.id, 0, 200)
	found := false
	for _, m := range msgs {
		if m.Sys == store.SysScope && strings.Contains(m.Text, e.reqOut) {
			found = true
		}
	}
	if !found {
		t.Fatal("讨论里应有分享范围改了的纸鸢记录")
	}
	e.mustJSON(e.w("POST", "/api/scope-requests/"+out.Decision+"/approve", map[string]any{"items": []map[string]any{{"kind": "req", "ref": e.reqOut}}}), 409, nil)

	// 拒绝：范围不变，答复写明
	e.mustJSON(e.a("POST", "/api/agent/discussions/"+e.code+"/scope", map[string]any{"session_key": e.devKey, "add": []string{e.imgOut}, "reason": "想给访客看图"}), 200, &out)
	e.mustJSON(e.w("POST", "/api/scope-requests/"+out.Decision+"/reject", map[string]any{"note": "图不对外"}), 200, nil)
	dec, _ = e.st.GetDecision(e.ctx, out.Decision)
	if text := approvalText(dec); !strings.Contains(text, "拒绝") || !strings.Contains(text, "图不对外") || !strings.Contains(text, "不要在讨论里引用") {
		t.Fatalf("拒绝的答复不对：%s", text)
	}
	if code := e.guestGet("/assets/"+e.imgOut, nil); code != 404 {
		t.Fatalf("拒绝后范围不变：%d", code)
	}

	// 通用作答接口批准（待处理里左滑通过）：按申请原样加
	e.mustJSON(e.a("POST", "/api/agent/discussions/"+e.code+"/scope", map[string]any{"session_key": e.devKey, "add": []string{e.imgOut}, "reason": "再申请一次"}), 200, &out)
	e.mustJSON(e.w("POST", "/api/decisions/answers", map[string]any{"answers": []map[string]any{{"ref": out.Decision, "answer": "批准", "verdict": "approved"}}}), 200, nil)
	if code := e.guestGet("/assets/"+e.imgOut, nil); code != 200 {
		t.Fatalf("通用批准后访客应能看到素材：%d", code)
	}
}

func sameTime(a, b *time.Time) bool { return (a == nil) == (b == nil) && (a == nil || a.Equal(*b)) }
