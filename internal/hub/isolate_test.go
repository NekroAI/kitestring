package hub

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// HTML 附件在隔离环境打开（R-585）：签发要鉴权、只认 HTML；地址在原型的隔离路径下，带 sandbox CSP、不认登录；
// 签名绑定文件、范围与过期时刻；访客只能签分享范围里的文件，改密码后旧地址失效。下载接口不变。
func TestIsolatedHTML(t *testing.T) {
	e := newShareEnv(t)
	file := func(name, mime string, body []byte) store.FileRef {
		f, err := e.st.CreateFile(e.ctx, name, mime, "x", int64(len(body)), "user")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.h.filePath(f.ID), body, 0o600); err != nil {
			t.Fatal(err)
		}
		return f
	}
	page := file("report.html", "text/html; charset=utf-8", []byte("<html><head><title>t</title></head><body><script>document.title='ran'</script>报告</body></html>"))
	gbk := file("旧报告.htm", "application/octet-stream", []byte{'<', 'p', '>', 0xd6, 0xd0, 0xce, 0xc4})
	md := file("notes.md", "text/markdown", []byte("# 标题"))
	out := file("out.html", "text/html", []byte("<p>不在分享里</p>"))
	if _, err := e.st.AddEvidence(e.ctx, store.Evidence{RequirementID: e.ra.ID, SessionKey: e.dev1, Kind: "doc", Summary: "报告", Files: []store.FileRef{page, gbk, md}}); err != nil {
		t.Fatal(err)
	}

	// 下载接口不变：HTML 仍按下载返回，带 sandbox
	resp, _ := get(t, e.owner, e.srv.URL+"/api/files/"+page.ID)
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("下载接口应保持 attachment + sandbox：%v", resp.Header)
	}

	// 签发：要登录；只认 HTML
	e.do(e.guest(), "GET", "/api/files/"+page.ID+"/isolated", nil, nil, 401)
	e.do(e.owner, "GET", "/api/files/"+md.ID+"/isolated", nil, nil, 400)
	e.do(e.owner, "GET", "/api/files/nope/isolated", nil, nil, 404)
	var iso struct {
		URL string `json:"url"`
	}
	e.do(e.owner, "GET", "/api/files/"+page.ID+"/isolated", nil, &iso, 200)
	if !strings.HasPrefix(iso.URL, "/p/f/user/") || !strings.HasSuffix(iso.URL, "/"+page.ID+"/report.html") {
		t.Fatalf("隔离地址不对：%s", iso.URL)
	}

	// 打开：不带 cookie 也能看，带原型的 sandbox CSP 和外链提示脚本；内容原样（脚本只在无来源的沙箱里运行）
	anon := e.guest()
	resp, body := get(t, anon, e.srv.URL+iso.URL)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Security-Policy") != protoCSP || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("隔离地址 → %d %v", resp.StatusCode, resp.Header)
	}
	if !strings.Contains(body, "报告") || !strings.Contains(body, "原型里的外部链接已停用") {
		t.Fatalf("应返回原文并注入外链提示：%s", body)
	}
	// GB18030 编码的 HTML 标明编码
	var iso2 struct {
		URL string `json:"url"`
	}
	e.do(e.owner, "GET", "/api/files/"+gbk.ID+"/isolated", nil, &iso2, 200)
	if resp, _ := get(t, anon, e.srv.URL+iso2.URL); resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/html; charset=gb18030" {
		t.Fatalf("GBK 页面 → %d %v", resp.StatusCode, resp.Header)
	}

	// 篡改：换文件、换文件名（页面里的相对地址）、改范围、改签名、改过期时刻，一律拒绝；拒绝时也带 sandbox
	parts := strings.Split(strings.TrimPrefix(iso.URL, "/p/f/"), "/") // scope exp sig id name
	tampered := []string{
		"/p/f/" + strings.Join([]string{parts[0], parts[1], parts[2], md.ID, "notes.md"}, "/"),
		"/p/f/" + strings.Join([]string{parts[0], parts[1], parts[2], parts[3], "style.css"}, "/"),
		"/p/f/" + strings.Join([]string{"share:" + e.ra.ID, parts[1], parts[2], parts[3], parts[4]}, "/"),
		"/p/f/" + strings.Join([]string{parts[0], parts[1], strings.Repeat("0", 32), parts[3], parts[4]}, "/"),
		"/p/f/" + strings.Join([]string{parts[0], "1" + parts[1], parts[2], parts[3], parts[4]}, "/"),
	}
	for _, p := range tampered {
		resp, _ := get(t, anon, e.srv.URL+p)
		if resp.StatusCode == 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") {
			t.Errorf("篡改的地址应被拒且带 sandbox：%s → %d %v", p, resp.StatusCode, resp.Header)
		}
	}
	// 过期
	master, _ := e.h.accelMaster(e.ctx)
	old := time.Now().Add(-time.Minute).Unix()
	if resp, _ := get(t, anon, e.srv.URL+isolateURL(master, "user", old, "", page)); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("过期地址应被拒：%d", resp.StatusCode)
	}

	// 访客：要先输密码；只签分享范围里的文件；改密码后旧地址失效
	v := e.createShare(map[string]any{"name": "进展", "password": "kite-0821", "links": []string{"小王"},
		"items": []map[string]any{{"kind": "req", "ref": e.ra.Code}}})
	wang := linkByName(v, "小王")
	g := e.guest()
	e.do(g, "GET", "/api/share/"+wang.Token+"/files/"+page.ID+"/isolated", nil, nil, 401)
	e.do(g, "POST", "/api/share/"+wang.Token+"/unlock", map[string]any{"password": "kite-0821"}, nil, 200)
	e.do(g, "GET", "/api/share/"+wang.Token+"/files/"+out.ID+"/isolated", nil, nil, 404)
	var gi struct {
		URL string `json:"url"`
	}
	e.do(g, "GET", "/api/share/"+wang.Token+"/files/"+page.ID+"/isolated", nil, &gi, 200)
	if !strings.HasPrefix(gi.URL, "/p/f/share:"+wang.ID+"/") {
		t.Fatalf("访客的隔离地址应在分享范围下：%s", gi.URL)
	}
	if resp, _ := get(t, anon, e.srv.URL+gi.URL); resp.StatusCode != 200 {
		t.Fatalf("访客隔离地址 → %d", resp.StatusCode)
	}
	e.do(e.owner, "PUT", "/api/shares/"+v.ID, map[string]any{"password": "new-pass"}, nil, 200)
	if resp, _ := get(t, anon, e.srv.URL+gi.URL); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("改密码后旧的隔离地址应失效：%d", resp.StatusCode)
	}
}
