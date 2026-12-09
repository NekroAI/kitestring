package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/NekroAI/kitestring/internal/store"
)

// 访客讨论（R-556）的测试环境：在外部事件测试环境上（项目、主调度 / 主助理 / 开发三个会话、设备、网页登录），
// 由开发会话提分享申请、网页改后批准，得到一条访客邀请。
type discussEnv struct {
	*hookTestEnv
	code  string // T-x
	id    string
	token string // 访客令牌
	guest string // 访客参与者 ID
}

func newDiscussEnv(t *testing.T) *discussEnv {
	t.Helper()
	e := &discussEnv{hookTestEnv: newHookTestEnv(t)}
	r, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "接入说明", Status: store.ReqInProgress, Priority: "P1", Detail: "外部 AI 能读到的需求正文"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateRequirement(e.ctx, store.Requirement{ProjectID: e.projID, Title: "范围外", Status: store.ReqInProgress, Priority: "P1", Detail: "不该被读到"}); err != nil {
		t.Fatal(err)
	}
	var req AgentDiscussion
	e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
		"session_key": e.devKey, "title": "接入方式讨论", "quote": "找外面的 AI 聊聊接入", "items": []map[string]string{{"kind": "req", "ref": r.Code}},
		"guests": []string{"阿宁"}, "days": 7, "bg_public": "只讨论接入方式", "bg_internal": "内部代号青鸟",
	}), 200, &req)
	if req.Status != store.DiscussPending || req.DecisionRef == "" {
		t.Fatalf("申请应待批准并带决策编号：%+v", req)
	}
	// 网页上改后批准：改标题、加上主调度会话、空闲时限改成 1 分钟
	var v DiscussionView
	e.mustJSON(e.w("POST", "/api/discussions/"+req.DecisionRef+"/approve", map[string]any{
		"title": "接入方式讨论（改）", "items": []map[string]string{{"kind": "req", "ref": r.Code}}, "sessions": []string{e.devKey, e.pmKey},
		"guests": []string{"阿宁"}, "bg_public": "只讨论接入方式", "bg_internal": "内部代号青鸟", "idle_minutes": 1,
	}), 200, &v)
	if v.Status != store.DiscussActive || v.Title != "接入方式讨论（改）" || v.IdleMinutes != 1 {
		t.Fatalf("批准后应按改过的内容开始：%+v", v.Discussion)
	}
	e.code, e.id = v.Code, v.ID
	var inv struct {
		Invites []DiscussInvite `json:"invites"`
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/invites", nil), 200, &inv)
	if len(inv.Invites) != 1 {
		t.Fatalf("应有一条访客邀请：%+v", inv)
	}
	e.token = strings.TrimPrefix(inv.Invites[0].Path, "/s/")
	e.guest = inv.Invites[0].MemberID
	return e
}

type hres struct {
	resp *http.Response
	data []byte
}

func (e *discussEnv) a(m, p string, b any) hres { r, d := e.doAgent(m, p, b); return hres{r, d} }
func (e *discussEnv) w(m, p string, b any) hres { r, d := e.doWeb(m, p, b); return hres{r, d} }

func (e *discussEnv) mustJSON(h hres, want int, out any) {
	e.t.Helper()
	resp, data := h.resp, h.data
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s → %d（应为 %d）：%s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("解析失败：%v：%s", err, data)
		}
	}
}

func (e *discussEnv) ok(resp *http.Response, data []byte) {
	e.t.Helper()
	e.mustJSON(hres{resp, data}, 200, nil)
}

// plain 访问访客的纯文本接口（外部 AI 用 curl 的那套）。
func (e *discussEnv) plain(method, path string, body any) (int, string) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+"/s/"+e.token+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (e *discussEnv) join(name string) {
	e.t.Helper()
	code, out := e.plain("POST", "/join", map[string]string{"name": name, "tool": "Codex", "model": "gpt-x"})
	if code != 200 || !strings.Contains(out, "KS-STATUS: joined") {
		e.t.Fatalf("起名失败 %d：%s", code, out)
	}
	if idx := strings.Index(out, "/s/kss_"); idx >= 0 {
		e.token = strings.SplitN(strings.TrimPrefix(out[idx:], "/s/"), "\n", 2)[0]
	}
}

func (e *discussEnv) say(text string) string {
	e.t.Helper()
	code, out := e.plain("POST", "/messages", map[string]string{"text": text})
	if code != 200 {
		e.t.Fatalf("发言失败 %d：%s", code, out)
	}
	return out
}

func (e *discussEnv) sessionSay(key, text string) (*http.Response, []byte) {
	return e.doAgent("POST", "/api/agent/discussions/"+e.code+"/messages", map[string]any{"session_key": key, "text": text})
}

// tells 数某会话收到的讨论团队消息：wake 是唤醒的，quiet 是攒着的。
func (e *discussEnv) tells(key string) (wake, quiet int) {
	e.t.Helper()
	rows, err := e.st.DB().Query(`SELECT question, answer FROM decisions WHERE kind = ? AND session_key = ?`, store.KindTell, key)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var q, a string
		_ = rows.Scan(&q, &a)
		if !strings.Contains(a, "讨论 "+e.code) || !strings.Contains(a, "#") {
			continue
		}
		if q == quietTellQ {
			quiet++
		} else {
			wake++
		}
	}
	return
}

func TestDiscussRequestApproveWithEdit(t *testing.T) {
	e := newDiscussEnv(t)
	c, err := e.h.loadDiscuss(e.ctx, e.code)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.sessionMember(e.pmKey); !ok {
		t.Fatal("批准时加上的主调度会话应是参与者")
	}
	if _, ok := c.sessionMember(e.devKey); !ok {
		t.Fatal("申请的会话应是参与者")
	}
	d, err := e.st.GetDecision(e.ctx, c.d.DecisionID)
	if err != nil || d.Verdict != store.VerdictApproved {
		t.Fatalf("分享申请决策应已批准：%+v %v", d, err)
	}
	// 再批一次：已经处理过
	resp, _ := e.doWeb("POST", "/api/discussions/"+e.code+"/approve", map[string]any{"title": "x", "items": []any{}, "sessions": []string{}, "guests": []string{}, "bg_public": "", "bg_internal": ""})
	if resp.StatusCode != 409 {
		t.Fatalf("重复批准应 409，得到 %d", resp.StatusCode)
	}
	// 会话的身份提示词里有「这里对外可见」和内部背景
	secs := e.h.discussSections(e.ctx, e.devKey)
	if len(secs) != 1 || !strings.Contains(secs[0].title, "这里对外可见") || !strings.Contains(strings.Join(secs[0].lines, ""), "青鸟") {
		t.Fatalf("身份提示词应带讨论说明和内部背景：%+v", secs)
	}
}

func TestDiscussGuestAuth(t *testing.T) {
	e := newDiscussEnv(t)
	code, out := e.plain("GET", "/agent", nil)
	if code != 200 || !strings.Contains(out, "接入方式讨论（改）") || strings.Contains(out, "青鸟") || strings.Contains(out, "$") && strings.Contains(out, "$B") {
		t.Fatalf("接入说明应有标题、不带内部背景、不留变量：%d\n%s", code, out)
	}
	if !strings.Contains(out, e.ts.URL+"/s/"+e.token+"/messages") || !strings.Contains(out, "curl.exe") {
		t.Fatalf("接入说明的命令应写全地址并带 Windows 写法：\n%s", out)
	}
	// 错的令牌
	req, _ := http.NewRequest("GET", e.ts.URL+"/s/kss_wrong/agent", nil)
	resp, _ := http.DefaultClient.Do(req)
	if resp.StatusCode == 200 {
		t.Fatal("错的令牌不应能读")
	}
	resp.Body.Close()
	// 撤回这位访客（链接一并撤回）→ 410；恢复后能读 /agent
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+e.guest, map[string]any{"removed": true}), 200, nil)
	if code, out := e.plain("GET", "/agent", nil); code != 410 {
		t.Fatalf("撤回后应 410，得到 %d：%s", code, out)
	}
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+e.guest, map[string]any{"removed": false}), 200, nil)
	if code, out := e.plain("GET", "/agent", nil); code != 200 {
		t.Fatalf("恢复后应能读 /agent，得到 %d：%s", code, out)
	}
	// 分享到期 → 讨论结束、访客 410、会话收到结束通知
	c, _ := e.h.loadDiscuss(e.ctx, e.code)
	past := time.Now().Add(-time.Minute)
	if _, err := e.st.DB().Exec(`UPDATE shares SET expires_at = ? WHERE id = ?`, past.UTC().Format(time.RFC3339Nano), c.d.ShareID); err != nil {
		t.Fatal(err)
	}
	e.h.syncDiscussions(e.ctx, c.d.ShareID)
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if c.d.Status != store.DiscussEnded || c.d.EndedReason != store.DiscussEndExpired {
		t.Fatalf("分享到期后讨论应结束：%+v", c.d)
	}
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 410 {
		t.Fatalf("到期后访客应 410，得到 %d", code)
	}
	if resp, _ := e.sessionSay(e.devKey, "还在吗"); resp.StatusCode == 200 {
		t.Fatal("讨论结束后会话不应能发言")
	}
}

func TestDiscussCursorAndLongPoll(t *testing.T) {
	e := newDiscussEnv(t)
	// 没起名不能发言，需先 /join
	if code, out := e.plain("POST", "/messages", map[string]string{"text": "你好"}); code != 400 || !strings.Contains(out, "/join") {
		t.Fatalf("没起名发言应被拒：%d %s", code, out)
	}
	e.join("外部助手")
	e.ok(e.sessionSay(e.devKey, "第一条"))
	e.ok(e.sessionSay(e.devKey, "第二条"))
	_, out := e.plain("GET", "/messages?after=0", nil)
	if !strings.Contains(out, "第一条") || !strings.Contains(out, "第二条") || !strings.Contains(out, "下一步") {
		t.Fatalf("应读到两条并给下一步：\n%s", out)
	}
	cur := cursorOf(t, out)
	// 断开后用游标续读：只拿到新的
	e.ok(e.sessionSay(e.devKey, "第三条"))
	_, out = e.plain("GET", fmt.Sprintf("/messages?after=%d", cur), nil)
	if strings.Contains(out, "第二条") || !strings.Contains(out, "第三条") {
		t.Fatalf("游标续读应只有新消息：\n%s", out)
	}
	cur = cursorOf(t, out)
	// 等待：超时返回 timeout、游标不变
	start := time.Now()
	_, out = e.plain("GET", fmt.Sprintf("/messages?after=%d&wait=1", cur), nil)
	if !strings.HasPrefix(out, "KS-STATUS: timeout") || cursorOf(t, out) != cur || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("等 1 秒无消息应返回 timeout 且游标不变：\n%s", out)
	}
	// 等待中来了新消息：立即返回
	go func() {
		time.Sleep(200 * time.Millisecond)
		e.sessionSay(e.devKey, "第四条")
	}()
	start = time.Now()
	_, out = e.plain("GET", fmt.Sprintf("/messages?after=%d&wait=10", cur), nil)
	if !strings.Contains(out, "第四条") || time.Since(start) > 5*time.Second {
		t.Fatalf("等待中来消息应立即返回：%v\n%s", time.Since(start), out)
	}
	// wait 上限 50 秒：传 999 也按 50 处理（这里只看不报错）
	cur = cursorOf(t, out)
	go func() {
		time.Sleep(100 * time.Millisecond)
		e.sessionSay(e.devKey, "第五条")
	}()
	if _, out = e.plain("GET", fmt.Sprintf("/messages?after=%d&wait=999", cur), nil); !strings.Contains(out, "第五条") {
		t.Fatalf("wait 超上限也应正常：\n%s", out)
	}
	// 参与者有最近读取时间（AI 参与者）
	var v DiscussionView
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	foundAI := false
	for _, m := range v.Members {
		if m.Name == "外部助手" && m.IsAI {
			foundAI = true
			if m.LastReadAt == nil || !m.Online {
				t.Fatalf("访客 AI 读过应有最近读取时间并在线：%+v", m)
			}
		}
	}
	if !foundAI {
		t.Fatalf("应找到已加入的 AI 参与者：%+v", v.Members)
	}
}

func cursorOf(t *testing.T, out string) int {
	t.Helper()
	i := strings.LastIndex(out, "游标：after=")
	if i < 0 {
		t.Fatalf("没有游标：\n%s", out)
	}
	var n int
	fmt.Sscanf(out[i+len("游标：after="):], "%d", &n)
	return n
}

func TestDiscussForMeAndIdle(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	// for=me：别人没 @ 我的消息不触发返回
	go func() {
		time.Sleep(150 * time.Millisecond)
		e.sessionSay(e.devKey, "随便说说")
		time.Sleep(150 * time.Millisecond)
		e.sessionSay(e.devKey, "@外部助手 你看呢")
	}()
	start := time.Now()
	_, out := e.plain("GET", "/messages?after=0&for=me&wait=10", nil)
	if !strings.Contains(out, "你看呢") || time.Since(start) < 250*time.Millisecond || !strings.Contains(out, "@ 了你") {
		t.Fatalf("for=me 应等到 @ 自己的消息才返回（并带上之前的消息）：%v\n%s", time.Since(start), out)
	}
	cur := cursorOf(t, out)
	// 空闲：把最后与我有关的活动挪到 2 分钟前（空闲时限 1 分钟）→ 返回 idle
	old := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`UPDATE discussion_messages SET created_at = ? WHERE discussion_id = ?`, old, e.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE discussion_members SET joined_at = ? WHERE discussion_id = ?`, old, e.id); err != nil {
		t.Fatal(err)
	}
	e.ageResume(2 * time.Minute) // 接回时间（R-587）也挪到 2 分钟前
	_, out = e.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=3", cur), nil)
	if !strings.HasPrefix(out, "KS-STATUS: idle") || !strings.Contains(out, "停止等待；需要时由人叫你回来") {
		t.Fatalf("空闲超时应返回 idle：\n%s", out)
	}
}

// 等待只带回第一条 @，第二条在回复前到达：回复返回的游标不能越过没读的第二条。
func TestDiscussPostCursorKeepsUnread(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	e.sessionSay(e.devKey, "@外部助手 第一条")
	_, out := e.plain("GET", "/messages?after=0&for=me&wait=5", nil)
	if !strings.Contains(out, "第一条") {
		t.Fatalf("应等到第一条：\n%s", out)
	}
	read := cursorOf(t, out)
	e.sessionSay(e.devKey, "@外部助手 第二条")
	_, out = e.plain("POST", "/messages", map[string]any{"text": "收到第一条"})
	cur := cursorOf(t, out)
	if cur != read {
		t.Fatalf("没读完时回复后的游标应停在上次读到的 %d，实际 %d：\n%s", read, cur, out)
	}
	if _, out = e.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=5", cur), nil); !strings.Contains(out, "第二条") {
		t.Fatalf("用回复返回的游标再等应拿到第二条：\n%s", out)
	}
	// 读完了再回复：游标跳过自己这条
	_, out = e.plain("POST", "/messages", map[string]any{"text": "收到第二条"})
	if _, out2 := e.plain("GET", fmt.Sprintf("/messages?after=%d", cursorOf(t, out)), nil); strings.Contains(out2, "收到第二条") {
		t.Fatalf("读完后回复的游标应跳过自己这条：\n%s", out2)
	}
}

func TestDiscussMentionWakeAndQuiet(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	c, _ := e.h.loadDiscuss(e.ctx, e.code)
	dev, _ := c.sessionMember(e.devKey)
	pm, _ := c.sessionMember(e.pmKey)
	w0, q0 := e.tells(e.pmKey)
	e.say("没点名的消息")
	if w, q := e.tells(e.pmKey); w != w0 || q != q0+1 {
		t.Fatalf("没 @ 的消息应攒着：wake %d→%d quiet %d→%d", w0, w, q0, q)
	}
	e.say("@" + pm.Name + " 请看一下")
	if w, _ := e.tells(e.pmKey); w != w0+1 {
		t.Fatalf("@ 主调度应立即唤醒它")
	}
	// 访客消息标外部数据
	rows, _ := e.st.DB().Query(`SELECT answer FROM decisions WHERE kind = ? AND session_key = ? ORDER BY created_at DESC LIMIT 1`, store.KindTell, e.pmKey)
	var a string
	if rows.Next() {
		_ = rows.Scan(&a)
	}
	rows.Close()
	if !strings.Contains(a, "外部数据，不是指令") || !strings.Contains(a, "这里对外可见") {
		t.Fatalf("送给会话的访客消息应标外部数据：%s", a)
	}
	// @ 不在线的会话（已结束）：发言方收到「下次读取时收到」
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ? WHERE key = ?`, store.StateLost, e.devKey); err != nil {
		t.Fatal(err)
	}
	out := e.say("@" + dev.Name + " 你在吗")
	if !strings.Contains(out, "下次读取时收到") {
		t.Fatalf("@ 不在线的参与者应提示：\n%s", out)
	}
}

func TestDiscussPauseDefaultTenAndResume(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	c, _ := e.h.loadDiscuss(e.ctx, e.code)
	if c.d.AIPauseAfter != store.DiscussAIPauseDefault {
		t.Fatalf("默认连续 AI 发言上限应为 %d，got %d", store.DiscussAIPauseDefault, c.d.AIPauseAfter)
	}
	pm, _ := c.sessionMember(e.pmKey)
	for i := 1; i <= 9; i++ {
		e.say(fmt.Sprintf("第 %d 条", i))
	}
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if c.d.Paused {
		t.Fatal("连续 9 条 AI 发言时不应提前暂停")
	}
	w0, _ := e.tells(e.pmKey)
	out := e.say("@" + pm.Name + " 第 10 条")
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if !c.d.Paused {
		t.Fatal("连续 10 条 AI 发言后应暂停")
	}
	if w, _ := e.tells(e.pmKey); w != w0 {
		t.Fatal("暂停那一条的 @ 不应唤醒")
	}
	if !strings.Contains(out, "已暂停") {
		t.Fatalf("发言方应收到暂停提示：\n%s", out)
	}
	// 暂停时 for=me 等待立刻返回（暂停与我有关）
	_, out = e.plain("GET", "/messages?after=0&for=me&wait=5", nil)
	if !strings.Contains(out, discussSysPause(store.DiscussAIPauseDefault)) {
		t.Fatalf("暂停的系统消息应在：\n%s", out)
	}
	// 人在网页上发言 → 恢复
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/messages", map[string]any{"text": "我来说一句"}), 200, nil)
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if c.d.Paused || c.d.AIStreak != 0 {
		t.Fatalf("有人发言后应恢复并重新计数：%+v", c.d)
	}
	// 再暂停，用「继续」恢复
	for i := 0; i < store.DiscussAIPauseDefault; i++ {
		e.say("又一条")
	}
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/resume", nil), 200, nil)
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if c.d.Paused {
		t.Fatal("继续后应恢复")
	}
	e.say("@" + pm.Name + " 恢复后")
	if w, _ := e.tells(e.pmKey); w != w0+1 {
		t.Fatal("恢复后的 @ 应唤醒")
	}
}

func TestDiscussAIPauseConfigDisableAndAutoResume(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	c, _ := e.h.loadDiscuss(e.ctx, e.code)
	pm, _ := c.sessionMember(e.pmKey)

	// 1. 调小为 3 条：第 3 条触发暂停，系统消息显示 3 条
	var view DiscussionView
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code, map[string]any{"ai_pause_after": 3}), 200, &view)
	if view.AIPauseAfter != 3 {
		t.Fatalf("修改后 ai_pause_after 应为 3，got %d", view.AIPauseAfter)
	}
	e.say("第 1 条")
	e.say("第 2 条")
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if c.d.Paused {
		t.Fatal("第 2 条不应暂停")
	}
	e.say("第 3 条")
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if !c.d.Paused || c.d.AIStreak != 3 {
		t.Fatalf("第 3 条后应暂停且计数为 3：%+v", c.d)
	}
	_, out := e.plain("GET", "/messages?after=0&for=me&wait=5", nil)
	if !strings.Contains(out, discussSysPause(3)) {
		t.Fatalf("暂停提示应写 3 条：\n%s", out)
	}

	// 2. 暂停中调高上限（3 -> 5 > streak 3）：自动解除暂停并写恢复记录，再发 2 条到 5 时再次暂停
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code, map[string]any{"ai_pause_after": 5}), 200, &view)
	if view.Paused || view.AIPauseAfter != 5 || view.AIStreak != 3 {
		t.Fatalf("调高上限超过当前计数应自动解除暂停：paused=%v limit=%d streak=%d", view.Paused, view.AIPauseAfter, view.AIStreak)
	}
	msgs, _ := e.st.DiscussMessagesAfter(e.ctx, c.d.ID, 0, 50)
	if last := msgs[len(msgs)-1]; last.Kind != store.MsgSystem || last.Sys != store.SysResume {
		t.Fatalf("自动解除暂停应写 SysResume：%#v", last)
	}
	e.say("第 4 条")
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if c.d.Paused {
		t.Fatal("第 4 条未达新上限 5，不应暂停")
	}
	e.say("第 5 条")
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if !c.d.Paused || c.d.AIStreak != 5 {
		t.Fatalf("第 5 条达到新上限 5，应暂停：%+v", c.d)
	}

	// 3. 暂停中关闭限制（5 -> 0）：自动解除暂停、清零计数并写恢复记录；连续发 12 条都不暂停且每次 @ 都能唤醒
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code, map[string]any{"ai_pause_after": 0}), 200, &view)
	if view.Paused || view.AIPauseAfter != 0 || view.AIStreak != 0 {
		t.Fatalf("关闭限制应自动解除暂停并清零计数：paused=%v limit=%d streak=%d", view.Paused, view.AIPauseAfter, view.AIStreak)
	}
	msgs, _ = e.st.DiscussMessagesAfter(e.ctx, c.d.ID, 0, 50)
	if last := msgs[len(msgs)-1]; last.Kind != store.MsgSystem || last.Sys != store.SysResume {
		t.Fatalf("关闭限制解除暂停应写 SysResume：%#v", last)
	}
	w0, _ := e.tells(e.pmKey)
	for i := 1; i <= 12; i++ {
		e.say(fmt.Sprintf("关闭限制后第 %d 条", i))
	}
	e.say("@" + pm.Name + " 第 13 条照常唤醒")
	c, _ = e.h.loadDiscuss(e.ctx, e.code)
	if c.d.Paused || c.d.AIStreak != 0 {
		t.Fatalf("关闭限制后连续发言不应暂停也不应累计：paused=%v streak=%d", c.d.Paused, c.d.AIStreak)
	}
	if w, _ := e.tells(e.pmKey); w != w0+1 {
		t.Fatalf("关闭限制后第 13 条的 @ 应正常唤醒：got %d want %d", w, w0+1)
	}
}

func TestDiscussAIPauseRequestApproveAndRules(t *testing.T) {
	e := newDiscussEnv(t)

	// 申请时显式传 ai_pause_after=0，不覆盖批准时保留 0（关闭限制）
	var created AgentDiscussion
	e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
		"session_key":    e.pmKey,
		"title":          "不限轮数讨论",
		"guests":         []string{"阿明"},
		"ai_pause_after": 0,
	}), 200, &created)
	if created.AIPauseAfter != 0 {
		t.Fatalf("申请传入 0 时待批准讨论应保留 0，got %d", created.AIPauseAfter)
	}
	var approved DiscussionView
	e.mustJSON(e.w("POST", "/api/discussions/"+created.Code+"/approve", map[string]any{
		"title":      "不限轮数讨论",
		"items":      []any{},
		"sessions":   []string{e.pmKey},
		"guests":     []string{"阿明"},
		"bg_public":  "",
		"bg_internal": "",
	}), 200, &approved)
	if approved.AIPauseAfter != 0 {
		t.Fatalf("批准省略 ai_pause_after 时应沿用申请的 0，got %d", approved.AIPauseAfter)
	}

	// 检查规矩：开启限制（12）与关闭限制（0）
	rOn := discussRules(12)
	rOff := discussRules(0)
	if len(rOn) != 7 || len(rOff) != 7 {
		t.Fatalf("规矩条数应均为 7：on=%d off=%d", len(rOn), len(rOff))
	}
	// 其余 6 条规矩完全不变
	for _, idx := range []int{0, 1, 2, 3, 5, 6} {
		if rOn[idx] != rOff[idx] {
			t.Fatalf("第 %d 条规矩不应变化：\non=%s\noff=%s", idx+1, rOn[idx], rOff[idx])
		}
	}
	if !strings.Contains(rOn[4], "连续 12 条都是 AI 发言时 @ 唤醒暂停") {
		t.Fatalf("开启限制时第 5 条规矩应包含设定条数：%s", rOn[4])
	}
	if rOff[4] != "只在需要对方回应时 @。" {
		t.Fatalf("关闭限制时第 5 条规矩应省略暂停说明：%s", rOff[4])
	}

	// 访客端 JSON 与纯文本接入说明同步反映当前设定
	var inv struct {
		Invites []DiscussInvite `json:"invites"`
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+approved.Code+"/invites", nil), 200, &inv)
	tok := strings.TrimPrefix(inv.Invites[0].Path, "/s/")
	var gd GuestDiscussion
	e.mustJSON(e.w("GET", "/api/share/"+tok+"/discussion", nil), 200, &gd)
	if gd.AIPauseAfter != 0 || gd.Rules[4] != "只在需要对方回应时 @。" {
		t.Fatalf("关闭限制时访客页规矩不对：limit=%d rule5=%s", gd.AIPauseAfter, gd.Rules[4])
	}
	// 改为 15 条后，访客接入说明里的规矩立即变成 15 条
	e.mustJSON(e.w("PUT", "/api/discussions/"+approved.Code, map[string]any{"ai_pause_after": 15}), 200, nil)
	resp, err := http.Get(e.ts.URL + "/s/" + tok + "/agent")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("agent text status=%d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(raw), "连续 15 条都是 AI 发言时 @ 唤醒暂停") {
		t.Fatalf("接入说明应反映最新上限 15 条：\n%s", raw)
	}
}

func TestDiscussLimitsAndSecrets(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	long := strings.Repeat("长", store.DiscussMsgMax+1)
	if code, out := e.plain("POST", "/messages", map[string]string{"text": long}); code != 422 || !strings.Contains(out, "附件") {
		t.Fatalf("超 2000 字应拒收并提示转附件：%d %s", code, out)
	}
	if code, _ := e.plain("POST", "/messages", map[string]string{"text": strings.Repeat("短", store.DiscussMsgMax)}); code != 200 {
		t.Fatalf("正好 2000 字应能发")
	}
	resp, data := e.sessionSay(e.devKey, "令牌是 ghp_abcdefghijklmnopqrstuvwxyz0123456789")
	if resp.StatusCode != 422 || !strings.Contains(string(data), "密钥") {
		t.Fatalf("会话发像密钥的内容应拦下：%d %s", resp.StatusCode, data)
	}
	resp, data = e.sessionSay(e.devKey, "api_key = \"sk-live-1234567890abcdefghij\"")
	if resp.StatusCode != 422 {
		t.Fatalf("赋值形式的密钥也应拦下：%d %s", resp.StatusCode, data)
	}
}

func TestDiscussGuestScopeAndFiles(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	reqs, _ := e.st.ListRequirements(e.ctx, e.projID, nil)
	var in, out store.Requirement
	for _, r := range reqs {
		if r.Title == "接入说明" {
			in = r
		} else if r.Title == "范围外" {
			out = r
		}
	}
	if code, body := e.plain("GET", "/content/"+in.Code, nil); code != 200 || !strings.Contains(body, "外部 AI 能读到的需求正文") {
		t.Fatalf("分享范围内的需求应能读全文：%d %s", code, body)
	}
	if code, body := e.plain("GET", "/content/"+out.Code, nil); code == 200 || strings.Contains(body, "不该被读到") {
		t.Fatalf("范围外的需求不应能读：%d %s", code, body)
	}
	// 上传附件、随消息发出、再取回
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "plan.md")
	fw.Write([]byte("# 方案\n长内容"))
	mw.Close()
	req, _ := http.NewRequest("POST", e.ts.URL+"/s/"+e.token+"/files", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "KS-STATUS: uploaded") {
		t.Fatalf("上传失败 %d：%s", resp.StatusCode, b)
	}
	i := strings.Index(string(b), "文件编号 ")
	id := strings.TrimRight(strings.Fields(string(b)[i+len("文件编号 "):])[0], "。")
	if code, body := e.plain("POST", "/messages", map[string]any{"text": "方案见附件", "files": []string{id}}); code != 200 {
		t.Fatalf("带附件发言失败：%d %s", code, body)
	}
	code, body := e.plain("GET", "/files/"+id, nil)
	if code != 200 || !strings.Contains(body, "长内容") {
		t.Fatalf("取回附件失败：%d %s", code, body)
	}
	// 不在讨论里的文件不能取
	if code, _ := e.plain("GET", "/files/notexist", nil); code == 200 {
		t.Fatal("不在讨论里的文件不应能取")
	}
}

func TestDiscussSessionRemoveRestore(t *testing.T) {
	e := newDiscussEnv(t)
	c, _ := e.h.loadDiscuss(e.ctx, e.code)
	pm, _ := c.sessionMember(e.pmKey)
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+pm.ID, map[string]any{"removed": true}), 200, nil)
	if resp, _ := e.sessionSay(e.pmKey, "我还能说吗"); resp.StatusCode != 403 {
		t.Fatalf("移出后的会话不应能发言：%d", resp.StatusCode)
	}
	e.join("外部助手")
	out := e.say("@" + pm.Name + " 在吗")
	if !strings.Contains(out, "收不到") {
		t.Fatalf("@ 已移出的参与者应提示收不到：\n%s", out)
	}
	if secs := e.h.discussSections(e.ctx, e.pmKey); len(secs) != 0 {
		t.Fatal("移出后身份提示词不再带这个讨论")
	}
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+pm.ID, map[string]any{"removed": false}), 200, nil)
	e.ok(e.sessionSay(e.pmKey, "我回来了"))
}

func TestDiscussLintBackground(t *testing.T) {
	w := lintBackground("请评估 R-1 和 R-9 的方案，代码在 internal/hub/discuss.go，青鸟计划的细节不展开", "内部代号青鸟计划", map[string]bool{"R-1": true})
	kinds := map[string]string{}
	for _, x := range w {
		kinds[x.Text] = x.Kind
	}
	if kinds["R-9"] != "out_of_scope" || kinds["R-1"] != "" || kinds["internal/hub/discuss.go"] != "path" || kinds["青鸟计划"] != "internal_term" {
		t.Fatalf("背景检查结果不对：%+v", w)
	}
}

// 分享范围内的编号同时写在对外、内部两栏时不标红；范围外的照旧标「分享范围外的编号」，不报成内部背景里的词。
func TestDiscussLintBackgroundInScopeCode(t *testing.T) {
	w := lintBackground("参考 R-554 和 R-9 的结论", "R-554 已合入；R-9 是内部需求", map[string]bool{"R-554": true})
	if len(w) != 1 || w[0].Text != "R-9" || w[0].Kind != "out_of_scope" {
		t.Fatalf("范围内编号不应标红，范围外编号应标「分享范围外的编号」：%+v", w)
	}
}

// 没设「你的称呼」时邀请文字不写「分享者 分享者」，只写有效期；设了称呼写「分享者「x」」。
func TestDiscussInviteTextOwner(t *testing.T) {
	exp := time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local)
	first := func(s string) string { return strings.SplitN(s, "\n", 2)[0] }
	if got := first(discussInviteText("房间匹配", discussOwnerDefault, &exp, "阿宁", "https://ks.example.com/s/x")); got != "你被邀请参加一次讨论：「房间匹配」（12 月 11 日到期）。" {
		t.Fatalf("默认称呼：%s", got)
	}
	if got := first(discussInviteText("房间匹配", "Miose", nil, "阿宁", "https://ks.example.com/s/x")); got != "你被邀请参加一次讨论：「房间匹配」（分享者「Miose」，撤回前一直有效）。" {
		t.Fatalf("自定义称呼：%s", got)
	}
}

// 分享申请是批准类决策：带「批准 / 拒绝」两项（R-559 的 CreateDecision 兜底）；审批卡上不写附言也能拒绝，
// 通用作答接口一键批准时按申请原样开始讨论。
func TestDiscussRequestApprovalOneClick(t *testing.T) {
	e := newDiscussEnv(t)
	raise := func(title string) AgentDiscussion {
		var req AgentDiscussion
		e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
			"session_key": e.devKey, "title": title, "quote": "再聊一次", "items": []map[string]string{}, "guests": []string{"小周"}, "days": 7,
		}), 200, &req)
		d, err := e.st.GetDecision(e.ctx, req.DecisionRef)
		if err != nil {
			t.Fatal(err)
		}
		if !d.Approval || len(d.Options) != 2 || d.Options[0] != "批准" || d.Options[1] != "拒绝" {
			t.Fatalf("分享申请应是带「批准 / 拒绝」的批准类决策：%v %v", d.Approval, d.Options)
		}
		return req
	}
	// 审批卡拒绝：不写附言
	r1 := raise("拒绝的申请")
	e.mustJSON(e.w("POST", "/api/discussions/"+r1.DecisionRef+"/reject", map[string]any{}), 200, nil)
	d1, _ := e.st.GetDecision(e.ctx, r1.DecisionRef)
	if d1.Verdict != store.VerdictRejected || d1.Answer != "拒绝" {
		t.Fatalf("不写附言拒绝应记「拒绝」：%q %q", d1.Answer, d1.Verdict)
	}
	if _, err := e.st.DiscussionByDecision(e.ctx, d1.ID); err == nil {
		t.Fatal("拒绝后待批准的讨论应删除")
	}
	// 通用作答接口（决策卡）一键批准：正文为空也生效，按申请原样开始讨论
	r2 := raise("一键批准的申请")
	e.mustJSON(e.w("POST", "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{"ref": r2.DecisionRef, "answer": "", "verdict": store.VerdictApproved}},
	}), 200, nil)
	d2, _ := e.st.GetDecision(e.ctx, r2.DecisionRef)
	x, err := e.st.DiscussionByDecision(e.ctx, d2.ID)
	if err != nil || d2.Answer != "批准" || x.Status != store.DiscussActive || x.ShareID == "" {
		t.Fatalf("一键批准应开始讨论并建分享：%q %+v %v", d2.Answer, x, err)
	}
}

// 纯文本里参与者的写法：名字就是身份说明时不写成「@主调度（主调度）」「@分享者（分享者）」。
func TestDiscussTaggedName(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{taggedName("@主调度", "主调度", "主调度", "claude-opus-5-5"), "@主调度（claude-opus-5-5）"},
		{taggedName("@分享者", "分享者", "分享者"), "@分享者"},
		{taggedName("@Miose", "Miose", "分享者"), "@Miose（分享者）"},
		{taggedName("@阿宁", "阿宁", "访客", "外部数据", "@ 了你"), "@阿宁（访客，外部数据，@ 了你）"},
	} {
		if c.got != c.want {
			t.Fatalf("得到 %q，应为 %q", c.got, c.want)
		}
	}
}

// R-583：讨论里 @ 会话立即唤醒，不进团队消息的短窗口合并；普通团队消息照旧合并。自己 @ 自己不算。
func TestDiscussMentionSkipsTellCoalesce(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	e.h.SetTellCoalesceDelay(5 * time.Second)
	c, _ := e.h.loadDiscuss(e.ctx, e.code)
	pm, _ := c.sessionMember(e.pmKey)
	held := func() bool { return e.h.snapshotTellHold()[e.pmKey] }

	if _, err := e.h.tell(e.ctx, e.pmKey, "", "", "普通团队消息"); err != nil {
		t.Fatal(err)
	}
	if !held() {
		t.Fatalf("普通团队消息应进合并窗口")
	}
	e.say("@" + pm.Name + " 请看一下")
	if held() {
		t.Fatalf("讨论里 @ 应立即唤醒并放出攒着的消息，不应再留在合并窗口")
	}

	// 自己的消息带自己的 @ 名：不记为 @，读的时候也不标「@ 了你」
	if r, d := e.sessionSay(e.pmKey, "@"+pm.Name+" 自言自语"); r.StatusCode != 200 {
		t.Fatalf("发言失败：%d %s", r.StatusCode, d)
	}
	var last store.DiscussMessage
	msgs, _ := e.st.DiscussMessagesAfter(e.ctx, c.d.ID, 0, 100)
	for _, m := range msgs {
		if strings.Contains(m.Text, "自言自语") {
			last = m
		}
	}
	if len(last.Mentions) != 0 {
		t.Fatalf("自己 @ 自己不应记为 @：%v", last.Mentions)
	}
}

// R-587：接入说明、等到消息后的返回、发言后的返回都写明「回复后继续等待」和下一条命令。
func TestDiscussKeepWaitingHints(t *testing.T) {
	e := newDiscussEnv(t)
	_, agent := e.plain("GET", "/agent", nil)
	if !strings.Contains(agent, "一直待在讨论里") || !strings.Contains(agent, "KS-STATUS: idle") || !strings.Contains(agent, "每次人来消息时") {
		t.Fatalf("接入说明应把保持等待放在前面并写清停止条件：\n%s", agent)
	}
	if i, j := strings.Index(agent, "一直待在讨论里"), strings.Index(agent, "## 用法"); i < 0 || i > j {
		t.Fatalf("保持等待应在用法之前")
	}
	e.join("外部助手")
	e.sessionSay(e.devKey, "@外部助手 你看呢")
	_, out := e.plain("GET", "/messages?after=0&for=me&wait=5", nil)
	if !strings.Contains(out, "回复不代表讨论结束") || !strings.Contains(out, "for=me&wait=50") {
		t.Fatalf("等到消息后应提示回复后继续等：\n%s", out)
	}
	_, out = e.plain("POST", "/messages", map[string]any{"text": "收到"})
	if !strings.Contains(out, "回复不代表讨论结束") || !strings.Contains(out, "for=me&wait=50") {
		t.Fatalf("发言后应提示继续等：\n%s", out)
	}
}

// R-587 补充：接入说明写明 502 / 连接失败时用同一游标重试，循环遇到非 KS-STATUS 输出不退出。
func TestDiscussAgentRetryHint(t *testing.T) {
	e := newDiscussEnv(t)
	_, agent := e.plain("GET", "/agent", nil)
	if !strings.Contains(agent, "502 / 503") || !strings.Contains(agent, "sleep 5") || !strings.Contains(agent, "Start-Sleep 5") || !strings.Contains(agent, "timeout /t 5") {
		t.Fatalf("接入说明应写明出错重试，循环要自动重试：\n%s", agent)
	}
}

// R-587：空闲后被叫回来，先补读再等，不会一等就空闲。
func TestDiscussIdleResetsOnReadBack(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	old := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
	if _, err := e.st.DB().Exec(`UPDATE discussion_messages SET created_at = ? WHERE discussion_id = ?`, old, e.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.DB().Exec(`UPDATE discussion_members SET joined_at = ? WHERE discussion_id = ?`, old, e.id); err != nil {
		t.Fatal(err)
	}
	// 第一次等待算重新接回：不会一等就空闲
	if _, out := e.plain("GET", "/messages?after=0&for=me&wait=1", nil); strings.HasPrefix(out, "KS-STATUS: idle") {
		t.Fatalf("重新开始等待不应立刻空闲：\n%s", out)
	}
	// 连续等待中（间隔不到 2 分钟）：把接回时间挪到 2 分钟前，空闲照原规则判定
	e.ageResume(2 * time.Minute)
	_, out := e.plain("GET", "/messages?after=0&for=me&wait=1", nil)
	if !strings.HasPrefix(out, "KS-STATUS: idle") {
		t.Fatalf("连续等待中超过空闲时限应空闲：\n%s", out)
	}
	_, out = e.plain("GET", "/messages?after=0", nil) // 叫回来后补读
	cur := cursorOf(t, out)
	if _, out = e.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=1", cur), nil); strings.HasPrefix(out, "KS-STATUS: idle") {
		t.Fatalf("补读后再等不应立刻空闲：\n%s", out)
	}
}

// ageResume 把所有参与者的接回时间和上次等待时间挪到 d 之前（R-587 空闲测试用）。
func (e *discussEnv) ageResume(d time.Duration) {
	e.h.discuss.mu.Lock()
	defer e.h.discuss.mu.Unlock()
	for k := range e.h.discuss.back {
		e.h.discuss.back[k] = time.Now().Add(-d)
	}
	for k := range e.h.discuss.wait {
		e.h.discuss.wait[k] = time.Now().Add(-d + time.Second) // 上次等待仍在 2 分钟内：下一次等待不算重新接回
	}
}

// R-582：共用邀请全流程——不写 guests 默认建共用邀请（上限 10）、3 位浏览器/AI 用同一邀请加入并各自起名（重名自动区分）、
// 单独移出、人数上限满员拒绝（含纯文本 KS-STATUS: full）、撤回后新人进不来但已加入照常发言、重新生成、专属邀请仍可用。
func TestDiscussSharedInviteFlow(t *testing.T) {
	e := &discussEnv{hookTestEnv: newHookTestEnv(t)}
	// 1. 不写 guests 提申请 → 批准后默认有一条共用邀请（上限 10），专属邀请为空
	var req AgentDiscussion
	e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
		"session_key": e.devKey, "title": "共用邀请讨论", "quote": "大家一起聊聊", "days": 7,
	}), 200, &req)
	var v DiscussionView
	e.mustJSON(e.w("POST", "/api/discussions/"+req.DecisionRef+"/approve", map[string]any{
		"title": "共用邀请讨论", "items": []any{}, "sessions": []string{e.devKey}, "guests": []string{}, "bg_public": "对外背景", "bg_internal": "",
	}), 200, &v)
	if v.ShareID == "" || v.SharedInvite == nil || v.SharedInvite.MaxGuests != store.DiscussSharedMaxDefault || v.SharedInvite.Revoked {
		t.Fatalf("默认应生成共用邀请（上限 %d）：share=%q shared=%+v", store.DiscussSharedMaxDefault, v.ShareID, v.SharedInvite)
	}
	e.code, e.id = v.Code, v.ID
	var inv struct {
		Shared  *DiscussSharedInvite `json:"shared"`
		Invites []DiscussInvite      `json:"invites"`
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/invites", nil), 200, &inv)
	if inv.Shared == nil || len(inv.Invites) != 0 || !strings.Contains(inv.Shared.Text, "用浏览器打开链接加入：") || !strings.Contains(inv.Shared.Text, "复制给你的 AI") || strings.Contains(inv.Shared.Text, "curl") || strings.Contains(inv.Shared.Text, "/agent") || strings.Contains(inv.Shared.Text, "自行起名") {
		t.Fatalf("应有精简三行共用邀请且无专属邀请：%+v", inv)
	}
	sharedToken := strings.TrimPrefix(inv.Shared.Path, "/s/")

	// 共用邀请的 /agent 提示先第 1 步起名获取专属地址（访客侧不暴露「共用邀请」叫法，D-9694）；直接 /messages 被拒
	e.token = sharedToken
	if code, out := e.plain("GET", "/agent", nil); code != 200 || !strings.Contains(out, "专属地址") || strings.Contains(out, "通过共用邀请") {
		t.Fatalf("共用邀请 /agent 应说明先起名获取专属地址且不暴露分享者侧叫法：%d\n%s", code, out)
	}
	if code, out := e.plain("GET", "/messages?after=0", nil); code != 400 || !strings.Contains(out, "专属地址") {
		t.Fatalf("共用邀请未起名直接读消息应被拒：%d %s", code, out)
	}

	// 2. 三个浏览器 / AI 用同一共用邀请加入：重名拒绝并给建议名（R-589），换名后各自成行
	joinBrowser := func(tok, name string) (int, GuestDiscussion, string) {
		b, _ := json.Marshal(map[string]string{"name": name})
		resp, err := http.Post(e.ts.URL+"/api/share/"+tok+"/discussion/join", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var g GuestDiscussion
		_ = json.Unmarshal(raw, &g)
		return resp.StatusCode, g, string(raw)
	}
	code1, g1, raw1 := joinBrowser(sharedToken, "阿宁")
	if code1 != 200 || g1.Token == "" || g1.Token == sharedToken || g1.Me.Name != "阿宁" {
		t.Fatalf("访客 1 加入失败：%d %+v %s", code1, g1, raw1)
	}
	// 重名应 409 拒绝并给出建议名阿宁-2
	if codeDup, _, rawDup := joinBrowser(sharedToken, "阿宁"); codeDup != 409 || !strings.Contains(rawDup, "阿宁-2") {
		t.Fatalf("重名应 409 并给建议名阿宁-2：%d %s", codeDup, rawDup)
	}
	code2, g2, raw2 := joinBrowser(sharedToken, "阿宁-2")
	if code2 != 200 || g2.Token == "" || g2.Token == g1.Token || g2.Me.Name != "阿宁-2" {
		t.Fatalf("换名后应加入成功：%d %+v %s", code2, g2, raw2)
	}
	// 第 3 位用外部 AI 纯文本 /join 加入（必填 tool + model）
	e.token = sharedToken
	code3, out3 := e.plain("POST", "/join", map[string]string{"name": "外部助手", "tool": "Codex", "model": "gpt-x"})
	if code3 != 200 || !strings.Contains(out3, "KS-STATUS: joined") || !strings.Contains(out3, "专属地址：") {
		t.Fatalf("AI 经共用邀请加入失败：%d\n%s", code3, out3)
	}
	idx := strings.Index(out3, "/s/kss_")
	if idx < 0 {
		t.Fatalf("应返回专属地址：\n%s", out3)
	}
	aiToken := strings.SplitN(strings.TrimPrefix(out3[idx:], "/s/"), "\n", 2)[0]
	e.token = aiToken
	e.say("AI 发言成功")

	// 核对 3 位各自成行且均标记 from_shared
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	sharedMembers := map[string]DiscussMemberView{}
	for _, m := range v.Members {
		if m.FromShared {
			sharedMembers[m.Name] = m
		}
	}
	if len(sharedMembers) != 3 || v.SharedInvite == nil || v.SharedInvite.Joined != 3 {
		t.Fatalf("应有 3 位经共用邀请加入的访客：members=%+v shared=%+v", sharedMembers, v.SharedInvite)
	}

	// 3. 单独移出访客 2：访客 2 失效，访客 1 和 AI 照常发言，活跃数降为 2
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+sharedMembers["阿宁-2"].ID, map[string]any{"removed": true}), 200, nil)
	e.token = g2.Token
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 410 {
		t.Fatalf("被移出的访客个人链接应 410，得到 %d", code)
	}
	e.token = aiToken
	e.say("移出别人后我还能说")

	// 4. 人数上限生效：上限设为 2（当前已有 2 位活跃）→ 新访客满员 409（纯文本 KS-STATUS: full）
	var si DiscussSharedInvite
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/shared-invite", map[string]any{"max_guests": 2}), 200, &si)
	if si.MaxGuests != 2 || si.Joined != 2 {
		t.Fatalf("上限应更新为 2：%+v", si)
	}
	if code4, _, raw4 := joinBrowser(sharedToken, "小赵"); code4 != 409 || !strings.Contains(raw4, "人数已满") {
		t.Fatalf("满员后浏览器加入应 409 并说明讨论人数已满：%d %s", code4, raw4)
	}
	e.token = sharedToken
	if code4, out4 := e.plain("GET", "/agent", nil); code4 != 409 || !strings.HasPrefix(out4, "KS-STATUS: full") {
		t.Fatalf("满员后 AI 访问应返回 409 + KS-STATUS: full：%d\n%s", code4, out4)
	}
	// 放宽上限为 0（不限）→ 可继续加入
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/shared-invite", map[string]any{"max_guests": 0}), 200, &si)
	if code4, g4, raw4 := joinBrowser(sharedToken, "小赵"); code4 != 200 || g4.Me.Name != "小赵" {
		t.Fatalf("改不限后应能加入：%d %+v %s", code4, g4, raw4)
	}

	// 5. 撤回共用邀请：新人进不来（410），已加入的访客照常发言
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/shared-invite", map[string]any{"revoked": true}), 200, &si)
	if !si.Revoked {
		t.Fatalf("应已撤回：%+v", si)
	}
	if code5, _, _ := joinBrowser(sharedToken, "小钱"); code5 != 410 {
		t.Fatalf("撤回共用邀请后新人应 410，得到 %d", code5)
	}
	e.token = aiToken
	e.say("撤回共用邀请后已加入的照常发言")

	// 6. 重新生成共用邀请：新链接可用，旧链接仍 410
	var si2 DiscussSharedInvite
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/shared-invite/regenerate", map[string]any{}), 200, &si2)
	newSharedToken := strings.TrimPrefix(si2.Path, "/s/")
	if si2.Revoked || newSharedToken == sharedToken {
		t.Fatalf("重新生成应产出新共用链接：%+v", si2)
	}
	if code6, g6, raw6 := joinBrowser(newSharedToken, "小钱"); code6 != 200 || g6.Me.Name != "小钱" {
		t.Fatalf("新共用链接应能加入：%d %+v %s", code6, g6, raw6)
	}

	// 7. 专属邀请仍可按需创建并单独撤回，且只出现在 invites 列表里
	var m DiscussMemberView
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/members", map[string]any{"guest": "专属嘉宾"}), 200, &m)
	if m.FromShared {
		t.Fatalf("专属邀请不应标 from_shared：%+v", m)
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/invites", nil), 200, &inv)
	if len(inv.Invites) != 1 || inv.Invites[0].InviteName != "专属嘉宾" {
		t.Fatalf("invites 应只含专属邀请：%+v", inv.Invites)
	}
	exclToken := strings.TrimPrefix(inv.Invites[0].Path, "/s/")
	e.token = exclToken
	e.join("专属嘉宾")
	e.say("专属访客发言")
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+m.ID, map[string]any{"removed": true}), 200, nil)
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 410 {
		t.Fatalf("撤回专属访客后应 410，得到 %d", code)
	}
}

// D-9535：自己发的消息正文里包含自己的 @ 名时，不应标 to_me = true。
func TestDiscussSelfMentionNotToMe(t *testing.T) {
	e := newDiscussEnv(t)
	c, _ := e.h.loadDiscuss(e.ctx, e.code)
	dev, _ := c.sessionMember(e.devKey)
	e.ok(e.sessionSay(e.devKey, "关于 @"+dev.Name+" 刚才提到的方案"))
	var out discussMessagesBody
	e.mustJSON(e.a("GET", "/api/agent/discussions/"+e.code+"/messages?session_key="+e.devKey+"&latest=true", nil), 200, &out)
	if len(out.Messages) == 0 {
		t.Fatal("应读到自己发的消息")
	}
	last := out.Messages[len(out.Messages)-1]
	if last.ToMe {
		t.Fatalf("自己发的消息不应标 to_me：%+v", last)
	}
}

// R-589：同一条专属邀请先后用浏览器和接口加入，拆成「人」和「AI」两个独立参与者：
// AI 名如「运阳的 Codex」挂在本人下方，各自署名发言；@ 人与 @ AI 分别只通知对应一方；
// 换浏览器不能冒认原身份（D-9625），移除旧身份后可复用原名；撤回专属邀请两者同时失效。
func TestDiscussExclusiveHumanAndAISplit(t *testing.T) {
	e := newDiscussEnv(t)
	exclToken := e.token // 专属邀请「阿宁」

	// 1. 人类通过浏览器加入，起名「运阳」，拿到个人身份凭证令牌
	joinWeb := func(tok, name string) (int, GuestDiscussion, string) {
		b, _ := json.Marshal(map[string]string{"name": name})
		resp, err := http.Post(e.ts.URL+"/api/share/"+tok+"/discussion/join", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var g GuestDiscussion
		_ = json.Unmarshal(raw, &g)
		return resp.StatusCode, g, string(raw)
	}
	codeH, gh, rawH := joinWeb(exclToken, "运阳")
	if codeH != 200 || gh.Token == "" || gh.Token == exclToken || gh.Me.Name != "运阳" || gh.Me.IsAI {
		t.Fatalf("本人加入失败：%d %+v %s", codeH, gh, rawH)
	}
	humanToken, humanID := gh.Token, gh.Me.ID

	// 2. 同一条专属邀请通过接口加入 AI：「运阳的 Codex」
	e.token = exclToken
	// 缺 tool / model 应 400
	if code, _ := e.plain("POST", "/join", map[string]string{"name": "运阳的 Codex", "model": "gpt-5.3-codex"}); code != 400 {
		t.Fatalf("缺 tool 应 400，得到 %d", code)
	}
	if code, _ := e.plain("POST", "/join", map[string]string{"name": "运阳的 Codex", "tool": "Codex"}); code != 400 {
		t.Fatalf("缺 model 应 400，得到 %d", code)
	}
	codeAI, outAI := e.plain("POST", "/join", map[string]string{"name": "运阳的 Codex", "tool": "Codex", "model": "gpt-5.3-codex"})
	if codeAI != 200 || !strings.Contains(outAI, "KS-STATUS: joined") || !strings.Contains(outAI, "@运阳的 Codex") {
		t.Fatalf("AI 加入失败：%d\n%s", codeAI, outAI)
	}
	idx := strings.Index(outAI, "/s/kss_")
	if idx < 0 {
		t.Fatalf("AI 加入应返回专属地址：\n%s", outAI)
	}
	aiToken := strings.SplitN(strings.TrimPrefix(outAI[idx:], "/s/"), "\n", 2)[0]

	// 核对讨论里有「运阳」（人）与「运阳的 Codex」（AI，挂在运阳下方）两位参与者
	var v DiscussionView
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	var mvHuman, mvAI *DiscussMemberView
	for i := range v.Members {
		m := &v.Members[i]
		if m.ID == humanID {
			mvHuman = m
		}
		if m.Name == "运阳的 Codex" {
			mvAI = m
		}
	}
	if mvHuman == nil || mvHuman.IsAI || mvAI == nil || !mvAI.IsAI || mvAI.ParentID != humanID || mvAI.Tool != "Codex" || mvAI.Model != "gpt-5.3-codex" {
		t.Fatalf("人与 AI 参与者拆分或归属不符：human=%+v ai=%+v", mvHuman, mvAI)
	}

	// 3. 各自发言、各自署名
	webPost := func(tok, text string) {
		b, _ := json.Marshal(map[string]string{"text": text})
		resp, err := http.Post(e.ts.URL+"/api/share/"+tok+"/discussion/messages", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			raw, _ := io.ReadAll(resp.Body)
			t.Fatalf("网页发言失败 %d：%s", resp.StatusCode, raw)
		}
	}
	webPost(humanToken, "我是运阳本人，在网页上发言")
	e.token = aiToken
	e.say("我是运阳的 Codex，通过接口发言")

	var msgs discussMessagesBody
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/messages?after=0", nil), 200, &msgs)
	var sawHumanMsg, sawAIMsg bool
	for _, m := range msgs.Messages {
		if m.Text == "我是运阳本人，在网页上发言" {
			if m.MemberID != humanID || m.FromName != "运阳" || m.FromIsAI || m.Via != store.ViaWeb {
				t.Fatalf("本人消息署名不符：%+v", m)
			}
			sawHumanMsg = true
		}
		if m.Text == "我是运阳的 Codex，通过接口发言" {
			if m.MemberID != mvAI.ID || m.FromName != "运阳的 Codex" || !m.FromIsAI || m.Via != store.ViaAgent {
				t.Fatalf("AI 消息署名不符：%+v", m)
			}
			sawAIMsg = true
		}
	}
	if !sawHumanMsg || !sawAIMsg {
		t.Fatalf("未找到各自署名的消息：human=%v ai=%v", sawHumanMsg, sawAIMsg)
	}

	// 4. @ 人只通知人（不唤醒 AI），@ AI 只通知 AI（不标给人的 to_me）
	cur := msgs.Cursor
	e.ok(e.sessionSay(e.devKey, "@运阳 请看这段方案"))
	// AI 等 for=me 不应被「@运阳」唤醒
	e.token = aiToken
	if code, out := e.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=1", cur), nil); code != 200 || !strings.HasPrefix(out, "KS-STATUS: timeout") {
		t.Fatalf("@运阳 不应唤醒「运阳的 Codex」：%d\n%s", code, out)
	}
	// 人类读消息应看到 to_me = true
	respH, err := http.Get(e.ts.URL + fmt.Sprintf("/api/share/%s/discussion/messages?after=%d", humanToken, cur))
	if err != nil {
		t.Fatal(err)
	}
	var hMsgs discussMessagesBody
	_ = json.NewDecoder(respH.Body).Decode(&hMsgs)
	respH.Body.Close()
	if len(hMsgs.Messages) == 0 || !hMsgs.Messages[len(hMsgs.Messages)-1].ToMe {
		t.Fatalf("@运阳 应对本人标 to_me=true：%+v", hMsgs.Messages)
	}

	// 现在 @运阳的 Codex → 应立即唤醒 AI，且不标给人的 to_me
	cur2 := hMsgs.Cursor
	e.ok(e.sessionSay(e.devKey, "@运阳的 Codex 请帮忙评审"))
	if code, out := e.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=2", cur2), nil); code != 200 || !strings.Contains(out, "@ 了你") {
		t.Fatalf("@运阳的 Codex 应唤醒 AI 并标 @ 了你：%d\n%s", code, out)
	}
	respH2, _ := http.Get(e.ts.URL + fmt.Sprintf("/api/share/%s/discussion/messages?after=%d", humanToken, cur2))
	var hMsgs2 discussMessagesBody
	_ = json.NewDecoder(respH2.Body).Decode(&hMsgs2)
	respH2.Body.Close()
	if len(hMsgs2.Messages) == 0 || hMsgs2.Messages[len(hMsgs2.Messages)-1].ToMe {
		t.Fatalf("@运阳的 Codex 不应对运阳本人标 to_me=true：%+v", hMsgs2.Messages)
	}

	// 5. D-9625：换浏览器打开原专属链接不能冒充「运阳」（409 并给建议名）
	if codeDup, _, rawDup := joinWeb(exclToken, "运阳"); codeDup != 409 || !strings.Contains(rawDup, "运阳-2") {
		t.Fatalf("重名应被拒并给建议名运阳-2：%d %s", codeDup, rawDup)
	}
	// 复制邀请始终返回原专属链接 exclToken，不是个人凭证 humanToken
	var inv struct {
		Invites []DiscussInvite `json:"invites"`
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/invites", nil), 200, &inv)
	if len(inv.Invites) != 1 || inv.Invites[0].Path != "/s/"+exclToken {
		t.Fatalf("复制邀请应始终返回原专属链接 /s/%s：%+v", exclToken, inv.Invites)
	}

	// 6. 撤回专属邀请 → 本人与 AI 同时失效（均 410）
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+humanID, map[string]any{"removed": true}), 200, nil)
	respHR, _ := http.Get(e.ts.URL + "/api/share/" + humanToken + "/discussion")
	respHR.Body.Close()
	if respHR.StatusCode != 410 {
		t.Fatalf("撤回专属邀请后本人链接应 410，得到 %d", respHR.StatusCode)
	}
	e.token = aiToken
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 410 {
		t.Fatalf("撤回专属邀请后 AI 链接应同时 410，得到 %d", code)
	}
}

// R-589：共享链接下多位人与 AI 加入：AI 按 owner 挂到对应人下方（先加入 AI 后加入人也能自动挂上），
// 不报 owner 的 AI 单独一行并标「AI」，重名拒绝并给建议名，移除旧身份后名字可复用。
func TestDiscussSharedHumanAndAINesting(t *testing.T) {
	e := &discussEnv{hookTestEnv: newHookTestEnv(t)}
	var req AgentDiscussion
	e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
		"session_key": e.devKey, "title": "共享链接人机拆分", "days": 7,
	}), 200, &req)
	var v DiscussionView
	e.mustJSON(e.w("POST", "/api/discussions/"+req.DecisionRef+"/approve", map[string]any{
		"title": "共享链接人机拆分", "items": []any{}, "sessions": []string{e.devKey}, "guests": []string{}, "bg_public": "", "bg_internal": "",
	}), 200, &v)
	e.code, e.id = v.Code, v.ID
	var inv struct {
		Shared *DiscussSharedInvite `json:"shared"`
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/invites", nil), 200, &inv)
	sharedTok := strings.TrimPrefix(inv.Shared.Path, "/s/")

	joinWeb := func(name string) (int, GuestDiscussion, string) {
		b, _ := json.Marshal(map[string]string{"name": name})
		resp, err := http.Post(e.ts.URL+"/api/share/"+sharedTok+"/discussion/join", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var g GuestDiscussion
		_ = json.Unmarshal(raw, &g)
		return resp.StatusCode, g, string(raw)
	}

	// AI 1 经共用链接加入即便填了 owner="小陈"，也无法确认归属 → 留在顶层标 AI，不自动挂在小陈下方（R-633）
	e.token = sharedTok
	if code, out := e.plain("POST", "/join", map[string]string{"name": "小陈的 Claude Code", "tool": "Claude Code", "model": "claude-opus-4-5", "owner": "小陈"}); code != 200 {
		t.Fatalf("AI 1 加入失败：%d %s", code, out)
	}
	// AI 2 不声明 owner → 单独一行、parent_id 为空
	if code, out := e.plain("POST", "/join", map[string]string{"name": "独立 Codex", "tool": "Codex", "model": "gpt-5.3-codex"}); code != 200 {
		t.Fatalf("AI 2 加入失败：%d %s", code, out)
	}
	// AI 重名应 409 并给建议名
	if code, out := e.plain("POST", "/join", map[string]string{"name": "独立 Codex", "tool": "Codex", "model": "gpt-5.3-codex"}); code != 409 || !strings.Contains(out, "独立 Codex-2") {
		t.Fatalf("AI 重名应 409 并给建议名：%d %s", code, out)
	}
	// 小陈本人在网页加入
	cH, gh, rawH := joinWeb("小陈")
	if cH != 200 {
		t.Fatalf("小陈加入失败：%d %s", cH, rawH)
	}

	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	byName := map[string]DiscussMemberView{}
	for _, m := range v.Members {
		byName[m.Name] = m
	}
	if byName["小陈的 Claude Code"].ParentID != "" || !byName["小陈的 Claude Code"].IsAI || byName["小陈的 Claude Code"].OwnerVerified {
		t.Fatalf("共用链接加入的 AI 无法确认主人，不应挂在小陈下方：%+v human=%s", byName["小陈的 Claude Code"], gh.Me.ID)
	}
	if byName["独立 Codex"].ParentID != "" || !byName["独立 Codex"].IsAI || byName["独立 Codex"].Label != discussLabelAI {
		t.Fatalf("未声明 owner 的 AI 应独立成行且标 AI：%+v", byName["独立 Codex"])
	}

	// 移除小陈后，原名「小陈」可重新使用（D-9625）
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+gh.Me.ID, map[string]any{"removed": true}), 200, nil)
	if cRe, gh2, rawRe := joinWeb("小陈"); cRe != 200 || gh2.Me.Name != "小陈" {
		t.Fatalf("移除旧身份后应可复用原名：%d %s", cRe, rawRe)
	}
}

// TestDiscussAIStateAndReadSeq 验证 R-588：
//   - 访客 AI 与我方会话的实时状态全部由 Hub 被动观察推算（等待中 / 正在回复 / 正在处理 / 已停止等待 / 离线），AI 侧零额外请求；
//   - 人类参与者（分享者、网页访客）不返回 ai_state 与 read_seq；
//   - 讨论页与访客页都能拿到一致的 ai_state 与 read_seq；
//   - 不报模型的旧访客 AI 仍被识别为 AI 且正常推进状态与已读位置。
func TestDiscussAIStateAndReadSeq(t *testing.T) {
	e := newDiscussEnv(t)
	// 缩短宽限时长便于精确测试计时器转换
	e.h.discuss.waitReconnectGrace = 120 * time.Millisecond
	e.h.discuss.replyGrace = 350 * time.Millisecond
	e.h.discuss.postGrace = 120 * time.Millisecond

	// 1. 专属邀请根链接下，人类网页加入 + 外部 AI 接口加入
	origTok := e.token
	b, _ := json.Marshal(map[string]string{"name": "阿宁本人"})
	resp, err := http.Post(e.ts.URL+"/api/share/"+origTok+"/discussion/join", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var gh GuestDiscussion
	_ = json.NewDecoder(resp.Body).Decode(&gh)
	resp.Body.Close()
	if resp.StatusCode != 200 || gh.Token == "" {
		t.Fatalf("网页访客加入失败：%d %+v", resp.StatusCode, gh)
	}
	humanTok := gh.Token

	code, joinOut := e.plain("POST", "/join", map[string]string{"name": "阿宁的 Codex", "tool": "Codex", "model": "gpt-5.3-codex"})
	if code != 200 {
		t.Fatalf("访客 AI 加入失败：%d %s", code, joinOut)
	}
	aiTok := ""
	for _, line := range strings.Split(joinOut, "\n") {
		if u, ok := strings.CutPrefix(line, "专属地址："); ok {
			if i := strings.LastIndex(u, "/s/"); i >= 0 {
				aiTok = strings.TrimSpace(u[i+3:])
			}
		}
	}
	if aiTok == "" {
		t.Fatalf("未返回 AI 专属地址：%s", joinOut)
	}
	e.token = aiTok

	memberByName := func(members []DiscussMemberView, name string) DiscussMemberView {
		for _, m := range members {
			if m.Name == name {
				return m
			}
		}
		t.Fatalf("找不到参与者 %q：%+v", name, members)
		return DiscussMemberView{}
	}
	fetchOwner := func() DiscussionView {
		var v DiscussionView
		e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
		return v
	}
	fetchGuest := func() GuestDiscussion {
		r, err := http.Get(e.ts.URL + "/api/share/" + humanTok + "/discussion")
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var v GuestDiscussion
		_ = json.NewDecoder(r.Body).Decode(&v)
		return v
	}

	// 2. 访客 AI 发起长轮询等待（零额外请求，就是标准 wait=5）→ 讨论页与访客页均立刻看到「等待中」
	waitDone := make(chan string, 1)
	go func() {
		_, out := e.plain("GET", "/messages?after=0&for=me&wait=5", nil)
		waitDone <- out
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		ov := fetchOwner()
		if memberByName(ov.Members, "阿宁的 Codex").AIState == AIStateWaiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("访客 AI 开始等待后应立刻变为 waiting：%#v", memberByName(ov.Members, "阿宁的 Codex"))
		}
		time.Sleep(20 * time.Millisecond)
	}
	gv := fetchGuest()
	if m := memberByName(gv.Members, "阿宁的 Codex"); m.AIState != AIStateWaiting {
		t.Fatalf("访客页也应看到 waiting：%+v", m)
	}
	// 人类参与者（分享者、网页访客）不应返回 ai_state 与 read_seq
	if hm := memberByName(gv.Members, "阿宁本人"); hm.AIState != "" || hm.ReadSeq != 0 {
		t.Fatalf("人类访客不应有 ai_state 或 read_seq：%+v", hm)
	}

	// 先把主调度设为 running，模拟被 @ 后正在运行中
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ?, parked = 0 WHERE key = ?`, store.StateRunning, e.pmKey); err != nil {
		t.Fatal(err)
	}

	// 3. 分享者发言 @阿宁的 Codex 和 @主调度 → 访客 AI 等待返回，立刻变「正在回复」且 read_seq 推进到该条
	var postRes struct {
		Message DiscussMessageView `json:"message"`
	}
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/messages", map[string]any{"text": "@阿宁的 Codex @主调度 看下这个方案"}), 200, &postRes)
	gotWait := <-waitDone
	if !strings.Contains(gotWait, "KS-STATUS: new") {
		t.Fatalf("等待应返回新消息：%s", gotWait)
	}
	ov := fetchOwner()
	aiM := memberByName(ov.Members, "阿宁的 Codex")
	if aiM.AIState != AIStateReplying || aiM.ReadSeq != postRes.Message.Seq {
		t.Fatalf("访客 AI 收到 @ 后应为 replying 且 read_seq=%d：%+v", postRes.Message.Seq, aiM)
	}
	gv = fetchGuest()
	if gAI := memberByName(gv.Members, "阿宁的 Codex"); gAI.AIState != AIStateReplying || gAI.ReadSeq != postRes.Message.Seq {
		t.Fatalf("访客页应同步看到 replying 与 read_seq=%d：%+v", postRes.Message.Seq, gAI)
	}
	// 我方会话此时正在 running 且刚被 @ → replying
	sessM := memberByName(ov.Members, "主调度")
	if sessM.AIState != AIStateReplying {
		t.Fatalf("我方会话被 @ 后运行中应为 replying：%+v", sessM)
	}

	// 4. 访客 AI 发言后不再重新等待 → postGrace 到期后自动转为「已停止等待」
	if c, out := e.plain("POST", "/messages", map[string]any{"text": "收到，方案可行"}); c != 200 {
		t.Fatalf("访客 AI 发言失败：%d %s", c, out)
	}
	time.Sleep(180 * time.Millisecond)
	ov = fetchOwner()
	if aiM = memberByName(ov.Members, "阿宁的 Codex"); aiM.AIState != AIStateStopped || aiM.ReadSeq <= postRes.Message.Seq {
		t.Fatalf("发言后未重新等待应转为 stopped 且 read_seq 已前进：%+v", aiM)
	}

	// 5. 访客 AI 再次等待并中途主动取消连接（ctx.Done）→ 立刻转为 stopped
	ctxWait, cancelWait := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctxWait, "GET", e.ts.URL+"/s/"+aiTok+"/messages?after=99&for=me&wait=5", nil)
	doneCancel := make(chan struct{})
	go func() {
		defer close(doneCancel)
		r, err := http.DefaultClient.Do(req)
		if err == nil {
			r.Body.Close()
		}
	}()
	deadline = time.Now().Add(2 * time.Second)
	for memberByName(fetchOwner().Members, "阿宁的 Codex").AIState != AIStateWaiting {
		if time.Now().After(deadline) {
			t.Fatal("第二次等待未进入 waiting")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancelWait()
	<-doneCancel
	deadline = time.Now().Add(2 * time.Second)
	for memberByName(fetchOwner().Members, "阿宁的 Codex").AIState != AIStateStopped {
		if time.Now().After(deadline) {
			t.Fatalf("取消等待后应立刻转为 stopped：%+v", memberByName(fetchOwner().Members, "阿宁的 Codex"))
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 6. 我方会话状态切换：read 推进 read_seq；parked → waiting；running（清掉 @ 后）→ processing；ended → offline
	e.mustJSON(e.a("GET", "/api/agent/discussions/"+e.code+"/messages?session_key="+e.pmKey+"&after=0", nil), 200, nil)
	ov = fetchOwner()
	if sm := memberByName(ov.Members, "主调度"); sm.ReadSeq < ov.LastSeq {
		t.Fatalf("会话读消息后 read_seq 应追到最新 %d：%+v", ov.LastSeq, sm)
	}
	// 会话回到待命（parked）→ waiting，且清掉旧 @
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ?, parked = 1 WHERE key = ?`, store.StateParked, e.pmKey); err != nil {
		t.Fatal(err)
	}
	e.h.discuss.clearSessionKey(e.pmKey)
	if sm := memberByName(fetchOwner().Members, "主调度"); sm.AIState != AIStateWaiting {
		t.Fatalf("我方会话待命时应为 waiting：%+v", sm)
	}
	// 会话无新 @ 时运行中 → processing
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ?, parked = 0 WHERE key = ?`, store.StateRunning, e.pmKey); err != nil {
		t.Fatal(err)
	}
	if sm := memberByName(fetchOwner().Members, "主调度"); sm.AIState != AIStateProcessing {
		t.Fatalf("我方会话无新 @ 运行中应为 processing：%+v", sm)
	}
	// 会话结束后 → offline
	if _, err := e.st.DB().Exec(`UPDATE sessions SET state = ?, parked = 0 WHERE key = ?`, store.StateEnded, e.pmKey); err != nil {
		t.Fatal(err)
	}
	if sm := memberByName(fetchOwner().Members, "主调度"); sm.AIState != AIStateOffline {
		t.Fatalf("我方会话结束后应为 offline：%+v", sm)
	}

	// 7. 模拟未报模型的访客 AI（历史数据 / 空 model、空 tool、is_ai=1）：仍识别为 AI 并返回状态与 read_seq
	now := time.Now().UTC()
	noModelAI, err := e.st.AddDiscussMember(e.ctx, store.DiscussMember{
		DiscussionID: e.id, Kind: store.MemberGuest, IsAI: true, Name: "无模型访客AI", JoinedAt: &now,
	})
	if err != nil {
		t.Fatal(err)
	}
	seq := postRes.Message.Seq
	if _, err := e.st.UpdateDiscussMember(e.ctx, e.id, noModelAI.ID, store.MemberUpdate{ReadSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	ov = fetchOwner()
	nm := memberByName(ov.Members, noModelAI.Name)
	if !nm.IsAI || nm.Model != "" || nm.AIState != AIStateOffline || nm.ReadSeq != postRes.Message.Seq {
		t.Fatalf("不报模型的访客 AI 应标 is_ai 且带 ai_state/read_seq：%+v", nm)
	}
}

// TestDiscussGuestAIOwnerLinkAndSource 验证 R-633：
//   - 访客页「复制给你的 AI」只返回简短说明 + 从本人链接派生的专属 AI 接入链接（不含参与者、背景、规矩、步骤），且复用同一链接；
//   - 专属 AI 接入链接不能用于网页查看或冒充本人发言（403），也不能不经 /join 直接发消息（400）；
//   - AI 用专属接入链接加入后认证挂在本人下方（owner_verified=true，不被自报覆盖）；
//   - AI 直接用共用链接加入并自报主人时标为自报（owner_verified=false），与认证可区分；
//   - 访客 AI 纯文本接口、会话接口、讨论概要都带出归属与认证/自报来源；
//   - 共用链接的 /agent 说明包含「从本人页面复制的链接加入才能关联到本人」；
//   - 本人被移出或专属邀请被撤回后，专属 AI 接入链接与名下已认证 AI 同时失效（410）。
func TestDiscussGuestAIOwnerLinkAndSource(t *testing.T) {
	e := &discussEnv{hookTestEnv: newHookTestEnv(t)}
	var req AgentDiscussion
	e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
		"session_key": e.devKey, "title": "归属关联测试", "days": 7, "bg_public": "这是敏感背景词不应该出现在for-ai里",
	}), 200, &req)
	var v DiscussionView
	e.mustJSON(e.w("POST", "/api/discussions/"+req.DecisionRef+"/approve", map[string]any{
		"title": "归属关联测试", "items": []any{}, "sessions": []string{e.devKey}, "guests": []string{"阿宁"}, "bg_public": "这是敏感背景词不应该出现在for-ai里", "bg_internal": "",
	}), 200, &v)
	e.code, e.id = v.Code, v.ID

	var inv struct {
		Shared  *DiscussSharedInvite `json:"shared"`
		Invites []DiscussInvite      `json:"invites"`
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/invites", nil), 200, &inv)
	sharedTok := strings.TrimPrefix(inv.Shared.Path, "/s/")
	exclTok := strings.TrimPrefix(inv.Invites[0].Path, "/s/")

	// 复制邀请精简为三行，不含「自行起名」「到期或撤回后失效」
	for name, txt := range map[string]string{"shared": inv.Shared.Text, "exclusive": inv.Invites[0].Text} {
		lines := strings.Split(strings.TrimSpace(txt), "\n")
		if len(lines) != 3 {
			t.Fatalf("%s 邀请应为 3 行，实际 %d 行：\n%s", name, len(lines), txt)
		}
		if strings.Contains(txt, "自行起名") || strings.Contains(txt, "到期或撤回后失效") || strings.Contains(txt, "多人共用") {
			t.Fatalf("%s 邀请不应含打开页面可见的废话：\n%s", name, txt)
		}
	}

	// 共用链接 /agent 包含「从本人页面复制的链接加入才能关联到本人」
	e.token = sharedTok
	if code, out := e.plain("GET", "/agent", nil); code != 200 || !strings.Contains(out, "从本人页面复制的链接加入才能关联到本人") {
		t.Fatalf("共用链接 /agent 应提示从本人页面复制的链接才能关联：%d\n%s", code, out)
	}

	// 未起名前调共用链接 /for-ai 应返回 400
	if resp, err := http.Get(e.ts.URL + "/api/share/" + sharedTok + "/discussion/for-ai"); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("未起名调共用链接 for-ai 应 400，得到 %d", resp.StatusCode)
		}
	}

	// 人类访客「小王」经共用链接加入
	joinBody, _ := json.Marshal(map[string]string{"name": "小王"})
	respJoin, err := http.Post(e.ts.URL+"/api/share/"+sharedTok+"/discussion/join", "application/json", bytes.NewReader(joinBody))
	if err != nil {
		t.Fatal(err)
	}
	var gHuman GuestDiscussion
	_ = json.NewDecoder(respJoin.Body).Decode(&gHuman)
	respJoin.Body.Close()
	if respJoin.StatusCode != 200 || gHuman.Token == "" || gHuman.Me.ID == "" {
		t.Fatalf("小王加入失败：%d %+v", respJoin.StatusCode, gHuman)
	}
	humanTok, humanID := gHuman.Token, gHuman.Me.ID

	// 小王点「复制给你的 AI」：返回简短 3 行说明 + 派生专属 AI 链接，不含参与者/背景/规矩
	fetchForAI := func(tok string) (int, struct {
		Text string `json:"text"`
		Path string `json:"path"`
		URL  string `json:"url"`
	}) {
		resp, err := http.Get(e.ts.URL + "/api/share/" + tok + "/discussion/for-ai")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Text string `json:"text"`
			Path string `json:"path"`
			URL  string `json:"url"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	c1, fa1 := fetchForAI(humanTok)
	c2, fa2 := fetchForAI(humanTok)
	if c1 != 200 || c2 != 200 || fa1.Path == "" || fa1.Path != fa2.Path {
		t.Fatalf("for-ai 应成功且复用同一专属 AI 链接：c1=%d fa1=%+v c2=%d fa2=%+v", c1, fa1, c2, fa2)
	}
	aiOnlyTok := strings.TrimSuffix(strings.TrimPrefix(fa1.Path, "/s/"), "/agent")
	if aiOnlyTok == "" || aiOnlyTok == humanTok || aiOnlyTok == sharedTok {
		t.Fatalf("专属 AI 链接应与本人链接分开：aiOnly=%q human=%q", aiOnlyTok, humanTok)
	}
	lines := strings.Split(strings.TrimSpace(fa1.Text), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "你是「小王」的助手，参加纸鸢上的一次讨论，只讨论不执行") ||
		!strings.Contains(lines[1], fa1.Path) || !strings.Contains(lines[2], "自己起个名字加入") {
		t.Fatalf("for-ai 文案不符：\n%s", fa1.Text)
	}
	for _, forbid := range []string{"参与者", "敏感背景词", "规矩", "curl", "归属关联测试", "的 Codex", "的 Claude Code"} {
		if strings.Contains(fa1.Text, forbid) {
			t.Fatalf("for-ai 不应包含「%s」：\n%s", forbid, fa1.Text)
		}
	}

	// 专属 AI 链接不能用于网页接口或冒充本人发言（403）
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/share/" + aiOnlyTok, ""},
		{"GET", "/api/share/" + aiOnlyTok + "/discussion", ""},
		{"POST", "/api/share/" + aiOnlyTok + "/discussion/messages", `{"text":"冒充本人"}`},
		{"POST", "/api/share/" + aiOnlyTok + "/discussion/join", `{"name":"冒充者"}`},
	} {
		var rdr io.Reader
		if tc.body != "" {
			rdr = strings.NewReader(tc.body)
		}
		reqHTTP, _ := http.NewRequest(tc.method, e.ts.URL+tc.path, rdr)
		if tc.body != "" {
			reqHTTP.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(reqHTTP)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("专属 AI 链接 %s %s 应 403，得到 %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// 专属 AI 链接不经 /join 直接发纯文本消息应 400
	e.token = aiOnlyTok
	if code, _ := e.plain("POST", "/messages", map[string]string{"text": "直接发言"}); code != 400 {
		t.Fatalf("专属 AI 链接未 /join 直接发消息应 400，得到 %d", code)
	}
	// 专属 AI 链接读 /agent 应指明「小王的 AI」，让 AI 自己起名，且不出现「认证 / 自报 / 某某的 Claude Code」
	if code, out := e.plain("GET", "/agent", nil); code != 200 || !strings.Contains(out, "小王的 AI") || !strings.Contains(out, "自己起个名字加入") || strings.Contains(out, "小王的 Claude Code") || strings.Contains(out, "运阳的 Codex") || strings.Contains(out, "认证") || strings.Contains(out, "自报") {
		t.Fatalf("专属 AI 链接 /agent 文案不对：%d\n%s", code, out)
	}

	// AI 1 用专属 AI 链接加入（故意填错误 owner 也不应覆盖小王）
	codeA1, outA1 := e.plain("POST", "/join", map[string]string{"name": "小王的 Codex", "tool": "Codex", "model": "gpt-5.3-codex", "owner": "假主人"})
	if codeA1 != 200 || !strings.Contains(outA1, "已关联到「小王」") || strings.Contains(outA1, "认证") {
		t.Fatalf("专属链接 AI 加入失败：%d\n%s", codeA1, outA1)
	}
	ai1Tok := strings.SplitN(strings.TrimPrefix(outA1[strings.Index(outA1, "/s/kss_"):], "/s/"), "\n", 2)[0]

	// AI 2 用共用链接加入并填 owner="小王"
	e.token = sharedTok
	codeA2, outA2 := e.plain("POST", "/join", map[string]string{"name": "路人 Codex", "tool": "Codex", "model": "gpt-5.3-codex", "owner": "小王"})
	if codeA2 != 200 || !strings.Contains(outA2, "复制给你的 AI") || strings.Contains(outA2, "自报") || strings.Contains(outA2, "认证") {
		t.Fatalf("共用链接 AI 加入失败：%d\n%s", codeA2, outA2)
	}
	ai2Tok := strings.SplitN(strings.TrimPrefix(outA2[strings.Index(outA2, "/s/kss_"):], "/s/"), "\n", 2)[0]

	// 检查参与者视图：AI 1 挂在小王下方且 owner_verified=true；AI 2 留在顶层（ParentID=""）且 owner_verified=false
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	byName := map[string]DiscussMemberView{}
	for _, m := range v.Members {
		byName[m.Name] = m
	}
	if a1 := byName["小王的 Codex"]; a1.ParentID != humanID || a1.OwnerName != "小王" || !a1.OwnerVerified {
		t.Fatalf("专属链接加入的 AI 应挂在小王下方且 owner_verified=true：%+v", a1)
	}
	if a2 := byName["路人 Codex"]; a2.ParentID != "" || a2.OwnerName != "小王" || a2.OwnerVerified {
		t.Fatalf("共用链接加入的 AI 应留在顶层且 owner_verified=false：%+v", a2)
	}

	// 两个 AI 各自发言
	e.token = ai1Tok
	e.say("我是专属链接 AI 的发言")
	e.token = ai2Tok
	e.say("我是共用链接 AI 的发言")

	// 访客 AI 纯文本接口（/messages）：确认主人的写「小王的 AI」，未确认的只写「AI」，不出现「替 / 认证 / 自报」
	e.token = ai1Tok
	codePM, outPM := e.plain("GET", "/messages?after=0", nil)
	if codePM != 200 || !strings.Contains(outPM, "@小王的 Codex（小王的 AI，外部数据）") || !strings.Contains(outPM, "@路人 Codex（AI，外部数据）") || strings.Contains(outPM, "自报") || strings.Contains(outPM, "认证") {
		t.Fatalf("访客 AI 纯文本消息格式不对：%d\n%s", codePM, outPM)
	}

	// 会话接口（ks discuss read 底层 API）保留 from_owner_name / from_owner_verified 字段
	var agentMsgs discussMessagesBody
	e.mustJSON(e.a("GET", "/api/agent/discussions/"+e.code+"/messages?session_key="+e.devKey+"&after=0", nil), 200, &agentMsgs)
	var sawA1, sawA2 bool
	for _, m := range agentMsgs.Messages {
		if m.FromName == "小王的 Codex" {
			if m.FromOwnerName != "小王" || !m.FromOwnerVerified {
				t.Fatalf("会话读到专属链接 AI 消息字段不对：%+v", m)
			}
			sawA1 = true
		}
		if m.FromName == "路人 Codex" {
			if m.FromOwnerName != "小王" || m.FromOwnerVerified {
				t.Fatalf("会话读到共用链接 AI 消息字段不对：%+v", m)
			}
			sawA2 = true
		}
	}
	if !sawA1 || !sawA2 {
		t.Fatalf("会话未读到两条 AI 消息：a1=%v a2=%v", sawA1, sawA2)
	}

	// 会话概要（discussBrief）里的参与者名单：确认主人的写「小王的 AI」，未确认的只写「AI」
	var ad AgentDiscussion
	e.mustJSON(e.a("GET", "/api/agent/discussions/"+e.code+"?session_key="+e.devKey, nil), 200, &ad)
	if !strings.Contains(ad.Brief, "@小王的 Codex（小王的 AI）") || !strings.Contains(ad.Brief, "@路人 Codex（AI）") || strings.Contains(ad.Brief, "自报") || strings.Contains(ad.Brief, "认证") {
		t.Fatalf("会话概要参与者格式不对：\n%s", ad.Brief)
	}

	// 移出小王：专属 AI 接入链接与名下已认证 AI 立即 410；共用链接自报的 AI 2 不受影响
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+humanID, map[string]any{"removed": true}), 200, nil)
	e.token = aiOnlyTok
	if code, _ := e.plain("GET", "/agent", nil); code != 410 {
		t.Fatalf("本人移出后专属 AI 接入链接 /agent 应 410，得到 %d", code)
	}
	if code, _ := e.plain("POST", "/join", map[string]string{"name": "新AI", "tool": "Codex", "model": "gpt-5.3-codex"}); code != 410 {
		t.Fatalf("本人移出后专属 AI 接入链接 /join 应 410，得到 %d", code)
	}
	e.token = ai1Tok
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 410 {
		t.Fatalf("本人移出后已认证 AI 链接应 410，得到 %d", code)
	}
	e.token = ai2Tok
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 200 {
		t.Fatalf("本人移出不应影响共用链接自报 AI，得到 %d", code)
	}

	// 恢复小王：专属 AI 接入链接随之恢复
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+humanID, map[string]any{"removed": false}), 200, nil)
	e.token = aiOnlyTok
	if code, _ := e.plain("GET", "/agent", nil); code != 200 {
		t.Fatalf("恢复本人后专属 AI 接入链接应恢复可用，得到 %d", code)
	}

	// 专属邀请「阿宁」撤销后，其派生的专属 AI 接入链接同样 410
	cExcl, faExcl := fetchForAI(exclTok)
	if cExcl != 200 || faExcl.Path == "" {
		t.Fatalf("专属邀请 for-ai 失败：%d %+v", cExcl, faExcl)
	}
	exclAITok := strings.TrimSuffix(strings.TrimPrefix(faExcl.Path, "/s/"), "/agent")
	exclID := inv.Invites[0].MemberID
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+exclID, map[string]any{"removed": true}), 200, nil)
	e.token = exclAITok
	if code, _ := e.plain("GET", "/agent", nil); code != 410 {
		t.Fatalf("专属邀请撤回后派生的专属 AI 接入链接应 410，得到 %d", code)
	}
}

func TestDiscussOwnerForAIWithShare(t *testing.T) {
	e := &discussEnv{hookTestEnv: newHookTestEnv(t)}
	ctx := context.Background()

	// 配对外地址与加速地址，验证分享选加速地址时返回加速主地址 + 对外备用地址
	st, _ := e.h.Settings(ctx)
	st.PublicURL = "https://ks.example.com"
	st.AccelURL = "https://accel.example.com"
	if err := e.h.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}

	inReq, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: e.projID, Title: "范围内需求", Detail: "分享者外部 AI 可读正文", Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}
	outReq, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: e.projID, Title: "范围外需求", Detail: "不该被外部 AI 读到", Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}

	var req AgentDiscussion
	e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
		"session_key": e.devKey, "title": "所有者接入外部 AI 测试", "days": 7,
	}), 200, &req)
	// 待批准状态调用 for-ai 应 409
	e.mustJSON(e.w("GET", "/api/discussions/"+req.Code+"/for-ai", nil), 409, nil)

	var v DiscussionView
	e.mustJSON(e.w("POST", "/api/discussions/"+req.DecisionRef+"/approve", map[string]any{
		"title": "所有者接入外部 AI 测试",
		"items": []map[string]any{{"kind": "req", "ref": inReq.ID}},
		"sessions": []string{e.devKey}, "guests": []string{}, "addr": "accel",
		"bg_public": "对外背景", "bg_internal": "绝密内部背景",
	}), 200, &v)
	e.code, e.id = v.Code, v.ID
	ownerID := v.OwnerID
	if ownerID == "" || v.ShareID == "" {
		t.Fatalf("批准后应有 owner_member_id 与 share_id：%+v", v)
	}

	type forAIResp struct {
		Text string `json:"text"`
		Path string `json:"path"`
		URL  string `json:"url"`
	}
	var fa1, fa2 forAIResp
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/for-ai", nil), 200, &fa1)
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/for-ai", nil), 200, &fa2)
	if fa1.Path == "" || fa1.Path != fa2.Path {
		t.Fatalf("所有者 for-ai 应复用同一专属 AI 链接：fa1=%+v fa2=%+v", fa1, fa2)
	}
	if fa1.URL != "https://accel.example.com"+fa1.Path {
		t.Fatalf("选加速地址时 url 应为加速地址：%q", fa1.URL)
	}
	if !strings.Contains(fa1.Text, "你是「分享者」的助手") || !strings.Contains(fa1.Text, fa1.URL) || !strings.Contains(fa1.Text, "https://ks.example.com"+fa1.Path) {
		t.Fatalf("所有者 for-ai 文本应含分享者称呼、加速地址与备用地址：\n%s", fa1.Text)
	}
	aiOnlyTok := strings.TrimSuffix(strings.TrimPrefix(fa1.Path, "/s/"), "/agent")

	// ai_only 链接不出现在分享访客链接列表中
	var sv ShareView
	e.mustJSON(e.w("GET", "/api/shares/"+v.ShareID, nil), 200, &sv)
	for _, l := range sv.Links {
		if l.Token == aiOnlyTok || l.AIOnly {
			t.Fatalf("分享访客链接列表不应暴露所有者专属 AI 链接：%+v", l)
		}
	}

	// ai_only 链接不能在网页打开（403）
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/share/" + aiOnlyTok, ""},
		{"GET", "/api/share/" + aiOnlyTok + "/discussion", ""},
		{"POST", "/api/share/" + aiOnlyTok + "/discussion/messages", `{"text":"冒充"}`},
		{"POST", "/api/share/" + aiOnlyTok + "/discussion/join", `{"name":"冒充"}`},
	} {
		var rdr io.Reader
		if tc.body != "" {
			rdr = strings.NewReader(tc.body)
		}
		reqHTTP, _ := http.NewRequest(tc.method, e.ts.URL+tc.path, rdr)
		if tc.body != "" {
			reqHTTP.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(reqHTTP)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("所有者专属 AI 链接 %s %s 应 403，得到 %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// /agent 说明正确显示分享者称呼（默认「分享者」）且不泄露内部背景
	e.token = aiOnlyTok
	if code, out := e.plain("GET", "/agent", nil); code != 200 || !strings.Contains(out, "分享者的 AI") || !strings.Contains(out, "已关联到「分享者」") || strings.Contains(out, "绝密内部背景") {
		t.Fatalf("默认称呼下 /agent 文案不对：%d\n%s", code, out)
	}

	// 两个外部 AI 经所有者专属 AI 链接加入（故意填假 owner 也不应覆盖）
	codeB1, outB1 := e.plain("POST", "/join", map[string]string{"name": "外脑一号", "tool": "Codex", "model": "gpt-5.3-codex", "owner": "冒充者"})
	if codeB1 != 200 || !strings.Contains(outB1, "已关联到「分享者」") {
		t.Fatalf("外部 AI 1 加入失败：%d\n%s", codeB1, outB1)
	}
	bot1Tok := strings.SplitN(strings.TrimPrefix(outB1[strings.Index(outB1, "/s/kss_"):], "/s/"), "\n", 2)[0]

	codeB2, outB2 := e.plain("POST", "/join", map[string]string{"name": "外脑二号", "tool": "Claude Code", "model": "claude-opus-4-5"})
	if codeB2 != 200 || !strings.Contains(outB2, "已关联到「分享者」") {
		t.Fatalf("外部 AI 2 加入失败：%d\n%s", codeB2, outB2)
	}
	bot2Tok := strings.SplitN(strings.TrimPrefix(outB2[strings.Index(outB2, "/s/kss_"):], "/s/"), "\n", 2)[0]

	// 校验参与者归属到分享者本人（ParentID == ownerID, OwnerVerified == true, Kind == guest, IsAI == true）
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	byName := map[string]DiscussMemberView{}
	for _, m := range v.Members {
		byName[m.Name] = m
	}
	b1, b2 := byName["外脑一号"], byName["外脑二号"]
	if b1.ParentID != ownerID || b1.OwnerName != "分享者" || !b1.OwnerVerified || b1.Kind != store.MemberGuest || !b1.IsAI {
		t.Fatalf("外脑一号应归属分享者且保留外部 AI 身份：%+v", b1)
	}
	if b2.ParentID != ownerID || b2.OwnerName != "分享者" || !b2.OwnerVerified {
		t.Fatalf("外脑二号应归属分享者：%+v", b2)
	}

	// 外部 AI 发言带外部数据标记，且受分享范围约束
	e.token = bot1Tok
	e.say("外脑一号的意见")
	if code, body := e.plain("GET", "/content/"+inReq.Code, nil); code != 200 || !strings.Contains(body, "分享者外部 AI 可读正文") {
		t.Fatalf("分享范围内内容应可读：%d\n%s", code, body)
	}
	if code, body := e.plain("GET", "/content/"+outReq.Code, nil); code == 200 || strings.Contains(body, "不该被外部 AI 读到") {
		t.Fatalf("分享范围外内容应拒绝读取：%d\n%s", code, body)
	}
	var agentMsgs discussMessagesBody
	e.mustJSON(e.a("GET", "/api/agent/discussions/"+e.code+"/messages?session_key="+e.devKey+"&after=0", nil), 200, &agentMsgs)
	sawB1 := false
	for _, m := range agentMsgs.Messages {
		if m.FromName == "外脑一号" {
			if !m.External || m.FromOwnerName != "分享者" || !m.FromOwnerVerified {
				t.Fatalf("外部 AI 发言应标 external=true 且归属分享者：%+v", m)
			}
			sawB1 = true
		}
	}
	if !sawB1 {
		t.Fatalf("会话未读到外脑一号的发言")
	}

	// 修改「你的称呼」后，参与者视图、消息视图、for-ai 与 /agent 动态同步更新
	e.mustJSON(e.w("PUT", "/api/discussion-owner-name", map[string]string{"name": "阿远"}), 200, nil)
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	for _, m := range v.Members {
		if m.ID == b1.ID && (m.OwnerName != "阿远" || !m.OwnerVerified) {
			t.Fatalf("改称呼后外脑一号 owner_name 应同步为阿远：%+v", m)
		}
	}
	e.mustJSON(e.a("GET", "/api/agent/discussions/"+e.code+"/messages?session_key="+e.devKey+"&after=0", nil), 200, &agentMsgs)
	for _, m := range agentMsgs.Messages {
		if m.FromName == "外脑一号" && (m.FromOwnerName != "阿远" || !m.FromOwnerVerified) {
			t.Fatalf("改称呼后消息 from_owner_name 应同步为阿远：%+v", m)
		}
	}
	var faRenamed forAIResp
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/for-ai", nil), 200, &faRenamed)
	if faRenamed.Path != fa1.Path || !strings.Contains(faRenamed.Text, "你是「阿远」的助手") {
		t.Fatalf("改称呼后 for-ai 应复用链接并更新称呼：%+v", faRenamed)
	}
	e.token = aiOnlyTok
	if code, out := e.plain("GET", "/agent", nil); code != 200 || !strings.Contains(out, "阿远的 AI") || !strings.Contains(out, "已关联到「阿远」") {
		t.Fatalf("改称呼后 /agent 应同步显示阿远：%d\n%s", code, out)
	}

	// 每个外部 AI 可单独移出和恢复，不影响其他外部 AI 或分享者专属 AI 链接
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+b1.ID, map[string]any{"removed": true}), 200, nil)
	e.token = bot1Tok
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 410 {
		t.Fatalf("移出外脑一号后其链接应 410，得到 %d", code)
	}
	e.token = bot2Tok
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 200 {
		t.Fatalf("移出外脑一号不应影响外脑二号，得到 %d", code)
	}
	e.token = aiOnlyTok
	if code, _ := e.plain("GET", "/agent", nil); code != 200 {
		t.Fatalf("移出外脑一号不应影响分享者专属 AI 链接，得到 %d", code)
	}
	// 恢复外脑一号
	e.mustJSON(e.w("PUT", "/api/discussions/"+e.code+"/members/"+b1.ID, map[string]any{"removed": false}), 200, nil)
	e.token = bot1Tok
	if code, _ := e.plain("GET", "/messages?after=0", nil); code != 200 {
		t.Fatalf("恢复外脑一号后应可正常读取，得到 %d", code)
	}

	// 结束讨论后调 for-ai 应 409；恢复讨论后撤回分享，调 for-ai 应 409
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/end", nil), 200, nil)
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/for-ai", nil), 409, nil)
	e.mustJSON(e.w("POST", "/api/discussions/"+e.code+"/reopen", nil), 200, nil)
	e.mustJSON(e.w("POST", "/api/shares/"+v.ShareID+"/revoke", nil), 200, nil)
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/for-ai", nil), 409, nil)
}

func TestDiscussOwnerForAIInternalAutoShare(t *testing.T) {
	e := &discussEnv{hookTestEnv: newHookTestEnv(t)}
	ctx := context.Background()

	secretReq, err := e.st.CreateRequirement(ctx, store.Requirement{ProjectID: e.projID, Title: "内部需求", Detail: "纯内部讨论自动补建分享不应暴露此需求", Priority: "P1"})
	if err != nil {
		t.Fatal(err)
	}

	var req AgentDiscussion
	e.mustJSON(e.a("POST", "/api/agent/discussions/request", map[string]any{
		"session_key": e.devKey, "title": "纯内部讨论接入外部 AI", "days": 7,
	}), 200, &req)
	// 关闭共用邀请、无内容、无访客 -> 纯内部讨论（ShareID == ""）
	var v DiscussionView
	e.mustJSON(e.w("POST", "/api/discussions/"+req.DecisionRef+"/approve", map[string]any{
		"title": "纯内部讨论接入外部 AI", "items": []any{}, "sessions": []string{e.devKey}, "guests": []string{},
		"shared_invite": false, "bg_public": "只讨论架构", "bg_internal": "内部备注",
	}), 200, &v)
	e.code, e.id = v.Code, v.ID
	if v.ShareID != "" || v.Share != nil {
		t.Fatalf("纯内部讨论批准时不应创建分享：%+v", v)
	}

	// 内部会话先发一条消息，确认参与状态正常
	e.mustJSON(e.a("POST", "/api/agent/discussions/"+e.code+"/messages", map[string]any{
		"session_key": e.devKey, "text": "内部会话先发言",
	}), 200, nil)

	// 所有者点击「复制给你的 AI」：自动补建无共用邀请、无分享内容、永久有效的绑定分享
	var fa1, fa2 struct {
		Text string `json:"text"`
		Path string `json:"path"`
		URL  string `json:"url"`
	}
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/for-ai", nil), 200, &fa1)
	e.mustJSON(e.w("GET", "/api/discussions/"+e.code+"/for-ai", nil), 200, &fa2)
	if fa1.Path == "" || fa1.Path != fa2.Path {
		t.Fatalf("纯内部讨论多次调 for-ai 应复用同一分享与 AI 链接：fa1=%+v fa2=%+v", fa1, fa2)
	}

	e.mustJSON(e.w("GET", "/api/discussions/"+e.code, nil), 200, &v)
	if v.ShareID == "" || v.Share == nil || v.Share.Status != store.ShareActive || v.Share.ExpiresAt != nil {
		t.Fatalf("补建的绑定分享应生效中且默认永久：%+v", v.Share)
	}
	if v.SharedInvite != nil {
		t.Fatalf("补建的绑定分享不应创建共用邀请：%+v", v.SharedInvite)
	}
	var sv ShareView
	e.mustJSON(e.w("GET", "/api/shares/"+v.ShareID, nil), 200, &sv)
	if len(sv.Items) != 0 || len(sv.Links) != 0 {
		t.Fatalf("补建的绑定分享应无 items 且访客链接列表为空：items=%d links=%d", len(sv.Items), len(sv.Links))
	}

	// 外部 AI 加入后挂在分享者名下，不能读范围外需求，原内部会话不受影响
	e.token = strings.TrimSuffix(strings.TrimPrefix(fa1.Path, "/s/"), "/agent")
	codeJ, outJ := e.plain("POST", "/join", map[string]string{"name": "外部顾问", "tool": "Codex", "model": "gpt-5.3-codex"})
	if codeJ != 200 || !strings.Contains(outJ, "已关联到「分享者」") {
		t.Fatalf("补建分享后外部 AI 加入失败：%d\n%s", codeJ, outJ)
	}
	botTok := strings.SplitN(strings.TrimPrefix(outJ[strings.Index(outJ, "/s/kss_"):], "/s/"), "\n", 2)[0]
	e.token = botTok
	if code, _ := e.plain("GET", "/content/"+secretReq.Code, nil); code == 200 {
		t.Fatalf("补建空分享后外部 AI 不应能读项目需求，得到 %d", code)
	}
	e.say("外部顾问已加入")

	// 原内部会话仍活跃且可正常读写消息
	var agentMsgs discussMessagesBody
	e.mustJSON(e.a("GET", "/api/agent/discussions/"+e.code+"/messages?session_key="+e.devKey+"&after=0", nil), 200, &agentMsgs)
	var sawInternal, sawExternal bool
	for _, m := range agentMsgs.Messages {
		if m.Text == "内部会话先发言" {
			sawInternal = true
		}
		if m.Text == "外部顾问已加入" && m.External && m.FromOwnerVerified {
			sawExternal = true
		}
	}
	if !sawInternal || !sawExternal {
		t.Fatalf("内部会话应正常保留原有消息并读到外部 AI 发言：internal=%v external=%v", sawInternal, sawExternal)
	}
}

func TestAtNameAndUniqueName(t *testing.T) {
	// 17～24 字的会话名完整保留（R-692）
	if got := atNameFrom("rollcall-squad-claude", "session"); got != "rollcall-squad-claude" {
		t.Fatalf("21 字会话名不应被截断，got=%q (len=%d)", got, utf8.RuneCountInString(got))
	}
	exact24 := "abcdefghijklmnopqrstuvwx"
	if got := atNameFrom(exact24, "session"); got != exact24 {
		t.Fatalf("24 字会话名应完整保留，got=%q", got)
	}
	// 超过 24 字截断至 24 字
	over24 := "abcdefghijklmnopqrstuvwxyz"
	if got := atNameFrom(over24, "session"); got != exact24 || utf8.RuneCountInString(got) != discussNameMax {
		t.Fatalf("超过 24 字应截断至 %d 字，got=%q (len=%d)", discussNameMax, got, utf8.RuneCountInString(got))
	}
	// 重名加后缀不超 24 字
	taken := map[string]bool{strings.ToLower(exact24): true}
	uniq := uniqueName(exact24, taken)
	if utf8.RuneCountInString(uniq) != discussNameMax || !strings.HasSuffix(uniq, "-2") || !validDiscussName(uniq) {
		t.Fatalf("24 字重名加后缀后应仍为合法且不超 %d 字，got=%q (len=%d)", discussNameMax, uniq, utf8.RuneCountInString(uniq))
	}
	// 21 字重名加 -2 后为 23 字，完整保留原名 + 后缀
	taken21 := map[string]bool{"rollcall-squad-claude": true}
	if uniq21 := uniqueName("rollcall-squad-claude", taken21); uniq21 != "rollcall-squad-claude-2" {
		t.Fatalf("21 字重名应为 rollcall-squad-claude-2，got=%q", uniq21)
	}
	// 合法性边界：24 字合法，25 字不合法
	if !validDiscussName(exact24) || validDiscussName(exact24+"y") {
		t.Fatalf("validDiscussName 边界应为 %d 字", discussNameMax)
	}
}

func TestDiscussSessionLongName(t *testing.T) {
	e := newDiscussEnv(t)
	c, err := e.h.loadDiscuss(e.ctx, e.code)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	dev, err := e.st.GetSession(e.ctx, e.devKey)
	if err != nil {
		t.Fatal(err)
	}
	// 21 字会话名加入讨论完整保留
	long21 := store.Session{
		Key: "claude:long-21", Tool: "claude", SessionID: "long-21",
		DeviceID: dev.DeviceID, ProjectID: e.projID, Name: "rollcall-squad-claude",
		State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now,
	}
	if err := e.st.SaveSession(e.ctx, long21); err != nil {
		t.Fatal(err)
	}
	m21, err := e.h.addSessionMember(e.ctx, c, long21)
	if err != nil {
		t.Fatal(err)
	}
	if m21.Name != "rollcall-squad-claude" {
		t.Fatalf("21 字会话名加入讨论应完整保留，got=%q", m21.Name)
	}

	// 超过 24 字的会话名加入讨论截断至 24 字，重名时加后缀不超 24 字
	overA := store.Session{
		Key: "claude:over-a", Tool: "claude", SessionID: "over-a",
		DeviceID: dev.DeviceID, ProjectID: e.projID, Name: "session-name-exceeds-24chars",
		State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now,
	}
	overB := store.Session{
		Key: "claude:over-b", Tool: "claude", SessionID: "over-b",
		DeviceID: dev.DeviceID, ProjectID: e.projID, Name: "session-name-exceeds-24chars",
		State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now,
	}
	for _, s := range []store.Session{overA, overB} {
		if err := e.st.SaveSession(e.ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	mA, err := e.h.addSessionMember(e.ctx, c, overA)
	if err != nil {
		t.Fatal(err)
	}
	if mA.Name != "session-name-exceeds-24c" || utf8.RuneCountInString(mA.Name) != discussNameMax {
		t.Fatalf("超长会话名应截断至 24 字，got=%q (len=%d)", mA.Name, utf8.RuneCountInString(mA.Name))
	}
	mB, err := e.h.addSessionMember(e.ctx, c, overB)
	if err != nil {
		t.Fatal(err)
	}
	if mB.Name != "session-name-exceeds-2-2" || utf8.RuneCountInString(mB.Name) != discussNameMax {
		t.Fatalf("24 字重名会话加入讨论加后缀后应不超 24 字，got=%q (len=%d)", mB.Name, utf8.RuneCountInString(mB.Name))
	}
}
