package hub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func uploadPlainFile(t *testing.T, e *discussEnv, name string, data []byte) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("POST", e.ts.URL+"/s/"+e.token+"/files", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(b)
	if resp.StatusCode != 200 || !strings.HasPrefix(body, "KS-STATUS: uploaded") {
		t.Fatalf("上传附件失败 %d：\n%s", resp.StatusCode, body)
	}
	i := strings.Index(body, "文件编号 ")
	if i < 0 {
		t.Fatalf("上传回执缺少文件编号：\n%s", body)
	}
	id := strings.TrimRight(strings.Fields(body[i+len("文件编号 "):])[0], "。")
	return id, body
}

func agentResumeCursor(t *testing.T, intro string) int {
	t.Helper()
	i := strings.LastIndex(intro, "你上次读到 ")
	if i < 0 {
		t.Fatalf("/agent 缺少接续游标提示：\n%s", intro)
	}
	var n int
	if _, err := fmt.Sscanf(intro[i:], "你上次读到 %d", &n); err != nil {
		t.Fatalf("解析 /agent 接续游标失败：%v\n%s", err, intro)
	}
	return n
}

func TestDiscussExternalCursorConsistencyAndResume(t *testing.T) {
	t.Run("gap_single_and_double_post_and_resume", func(t *testing.T) {
		e := newDiscussEnv(t)
		e.join("外部助手")
		e.sessionSay(e.devKey, "@外部助手 第一条")
		_, out := e.plain("GET", "/messages?after=0&for=me&wait=1", nil)
		if !strings.HasPrefix(out, "KS-STATUS: new") || !strings.Contains(out, "第一条") {
			t.Fatalf("应读到第一条：\n%s", out)
		}
		seen := cursorOf(t, out)

		// 刚到的停工通知在回复前到达（制造未读缺口）
		e.sessionSay(e.devKey, "@外部助手 请停工")

		// 1. 第一次回复：回执游标与 /agent 恢复游标必须一致停在 seen，不能跳过停工通知
		code, sent1 := e.plain("POST", "/messages", map[string]any{"text": "已处理第一条"})
		if code != 200 || !strings.HasPrefix(sent1, "KS-STATUS: sent") {
			t.Fatalf("第一次回复失败 %d：\n%s", code, sent1)
		}
		cur1 := cursorOf(t, sent1)
		_, intro1 := e.plain("GET", "/agent", nil)
		resume1 := agentResumeCursor(t, intro1)
		if cur1 != seen || resume1 != seen {
			t.Fatalf("有未读缺口时回执游标与 /agent 恢复游标必须一致停在 %d：sent=%d resume=%d\nsent:\n%s\nagent:\n%s", seen, cur1, resume1, sent1, intro1)
		}

		// 2. 未补读缺口前连续发第二条：两者仍必须停在 seen
		code, sent2 := e.plain("POST", "/messages", map[string]any{"text": "补充一条说明"})
		if code != 200 || !strings.HasPrefix(sent2, "KS-STATUS: sent") {
			t.Fatalf("第二次连续回复失败 %d：\n%s", code, sent2)
		}
		cur2 := cursorOf(t, sent2)
		_, intro2 := e.plain("GET", "/agent", nil)
		resume2 := agentResumeCursor(t, intro2)
		if cur2 != seen || resume2 != seen {
			t.Fatalf("连续两次发言且仍有缺口时回执与恢复游标必须停在 %d：sent2=%d resume2=%d", seen, cur2, resume2)
		}

		// 按恢复游标补读：必须包含停工通知和自己的两条消息（按顺序，不漏不跳）
		_, catchup := e.plain("GET", fmt.Sprintf("/messages?after=%d", resume2), nil)
		if !strings.Contains(catchup, "请停工") || !strings.Contains(catchup, "已处理第一条") || !strings.Contains(catchup, "补充一条说明") {
			t.Fatalf("按恢复游标补读应包含停工通知和后续发言：\n%s", catchup)
		}
		caught := cursorOf(t, catchup)

		// 3. 连续读完后连续发两条（中间无别人插话）：每次都应跳过自己刚发的消息，回执与 /agent 一致
		code, sent3 := e.plain("POST", "/messages", map[string]any{"text": "确认已读停工通知"})
		if code != 200 {
			t.Fatalf("读完后发言失败 %d：%s", code, sent3)
		}
		cur3 := cursorOf(t, sent3)
		_, intro3 := e.plain("GET", "/agent", nil)
		resume3 := agentResumeCursor(t, intro3)
		if cur3 != caught+1 || resume3 != cur3 {
			t.Fatalf("连续读完后发言应前进到 %d 且与 /agent 一致：cur3=%d resume3=%d", caught+1, cur3, resume3)
		}

		code, sent4 := e.plain("POST", "/messages", map[string]any{"text": "再补一句"})
		if code != 200 {
			t.Fatalf("连续读完后二次发言失败 %d：%s", code, sent4)
		}
		cur4 := cursorOf(t, sent4)
		_, intro4 := e.plain("GET", "/agent", nil)
		resume4 := agentResumeCursor(t, intro4)
		if cur4 != cur3+1 || resume4 != cur4 {
			t.Fatalf("无缺口连续第二次发言应前进到 %d 且与 /agent 一致：cur4=%d resume4=%d", cur3+1, cur4, resume4)
		}
		if _, after4 := e.plain("GET", fmt.Sprintf("/messages?after=%d", resume4), nil); !strings.HasPrefix(after4, "KS-STATUS: empty") {
			t.Fatalf("跳过自己消息后再读应为空：\n%s", after4)
		}
	})

	t.Run("concurrent_arrival_never_skips_incoming", func(t *testing.T) {
		e := newDiscussEnv(t)
		e.join("外部助手")
		_, initOut := e.plain("GET", "/messages?after=0", nil)
		startCur := cursorOf(t, initOut)

		for round := 0; round < 6; round++ {
			var wg sync.WaitGroup
			start := make(chan struct{})
			var postOut string
			var postCode int
			tag := fmt.Sprintf("并发到达-%d", round)
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				e.sessionSay(e.devKey, "@外部助手 "+tag)
			}()
			go func() {
				defer wg.Done()
				<-start
				postCode, postOut = e.plain("POST", "/messages", map[string]any{"text": fmt.Sprintf("外部并发回复-%d", round)})
			}()
			close(start)
			wg.Wait()

			if postCode != 200 {
				t.Fatalf("第 %d 轮并发回复失败 %d：%s", round, postCode, postOut)
			}
			postCur := cursorOf(t, postOut)
			_, intro := e.plain("GET", "/agent", nil)
			resumeCur := agentResumeCursor(t, intro)
			if postCur != resumeCur {
				t.Fatalf("第 %d 轮回执游标 %d 与 /agent 恢复游标 %d 不一致", round, postCur, resumeCur)
			}
			msgs, err := e.st.DiscussMessagesAfter(e.ctx, e.id, startCur, 50)
			if err != nil {
				t.Fatal(err)
			}
			var incomingSeq int
			for _, m := range msgs {
				if strings.Contains(m.Text, tag) {
					incomingSeq = m.Seq
					break
				}
			}
			if incomingSeq == 0 {
				t.Fatalf("第 %d 轮未找到并发入库消息 %q", round, tag)
			}
			if resumeCur >= incomingSeq {
				t.Fatalf("第 %d 轮恢复游标 %d 越过了并发到达的消息 #%d", round, resumeCur, incomingSeq)
			}
			_, catchup := e.plain("GET", fmt.Sprintf("/messages?after=%d", resumeCur), nil)
			if !strings.Contains(catchup, tag) {
				t.Fatalf("第 %d 轮从恢复游标 %d 补读漏掉了并发消息 %q：\n%s", round, resumeCur, tag, catchup)
			}
			startCur = cursorOf(t, catchup)
		}
	})
}

func TestDiscussExternalForMePaging(t *testing.T) {
	t.Run("default_50_ordinary_then_mention_does_not_stall", func(t *testing.T) {
		e := newDiscussEnv(t)
		e.join("外部助手")
		e.mustJSON(e.w("PUT", "/api/discussions/"+e.code, map[string]any{"ai_pause_after": 0}), 200, nil)
		_, initOut := e.plain("GET", "/messages?after=0", nil)
		cur := cursorOf(t, initOut)

		for i := 1; i <= 50; i++ {
			e.sessionSay(e.devKey, fmt.Sprintf("普通信息%02d", i))
		}
		e.sessionSay(e.devKey, "@外部助手 已封版")

		start := time.Now()
		code, page1 := e.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=2", cur), nil)
		if code != 200 || !strings.HasPrefix(page1, "KS-STATUS: new") {
			t.Fatalf("默认 50 条后有 @ 时 for=me 不应 timeout 卡住（%v）：%d\n%s", time.Since(start), code, page1)
		}
		if time.Since(start) >= 1500*time.Millisecond {
			t.Fatalf("有跨页 @ 时应立刻返回而非等到超时：%v", time.Since(start))
		}
		if !strings.Contains(page1, "普通信息01") || !strings.Contains(page1, "普通信息50") || strings.Contains(page1, "已封版") {
			t.Fatalf("第一页应按顺序返回前 50 条普通消息且不跳过前页：\n%s", page1)
		}
		if !strings.Contains(page1, "接着读") {
			t.Fatalf("满页且后面还有未读时必须明确提示接着读：\n%s", page1)
		}
		cur1 := cursorOf(t, page1)
		if cur1 != cur+50 {
			t.Fatalf("第一页游标应推进到 %d，实际 %d", cur+50, cur1)
		}

		// 接着读第二页：立刻返回第 51 条 @，无多页尾注
		code, page2 := e.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=2", cur1), nil)
		if code != 200 || !strings.HasPrefix(page2, "KS-STATUS: new") || !strings.Contains(page2, "已封版") || !strings.Contains(page2, "@ 了你") {
			t.Fatalf("第二页应拿到第 51 条 @：\n%s", page2)
		}
		if strings.Contains(page2, "后面还有未读消息") {
			t.Fatalf("读到末尾时不应再提示后面还有未读：\n%s", page2)
		}
		if cur2 := cursorOf(t, page2); cur2 != cur+51 {
			t.Fatalf("第二页游标应为 %d，实际 %d", cur+51, cur2)
		}
	})

	t.Run("custom_limit_multipage_and_exact_boundary", func(t *testing.T) {
		e := newDiscussEnv(t)
		e.join("外部助手")
		e.mustJSON(e.w("PUT", "/api/discussions/"+e.code, map[string]any{"ai_pause_after": 0}), 200, nil)
		_, initOut := e.plain("GET", "/messages?after=0", nil)
		cur := cursorOf(t, initOut)

		for i := 1; i <= 12; i++ {
			e.sessionSay(e.devKey, fmt.Sprintf("分页普通%02d", i))
		}
		e.sessionSay(e.devKey, "@外部助手 第十三条点名")

		// 3 页依次返回：5 + 5 + 3
		_, p1 := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=1", cur), nil)
		if !strings.HasPrefix(p1, "KS-STATUS: new") || !strings.Contains(p1, "分页普通01") || !strings.Contains(p1, "分页普通05") || !strings.Contains(p1, "接着读") {
			t.Fatalf("自定义 limit=5 第 1 页不对：\n%s", p1)
		}
		c1 := cursorOf(t, p1)
		_, p2 := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=1", c1), nil)
		if !strings.HasPrefix(p2, "KS-STATUS: new") || !strings.Contains(p2, "分页普通06") || !strings.Contains(p2, "分页普通10") || !strings.Contains(p2, "接着读") {
			t.Fatalf("自定义 limit=5 第 2 页不对：\n%s", p2)
		}
		c2 := cursorOf(t, p2)
		_, p3 := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=1", c2), nil)
		if !strings.HasPrefix(p3, "KS-STATUS: new") || !strings.Contains(p3, "分页普通11") || !strings.Contains(p3, "第十三条点名") || strings.Contains(p3, "后面还有未读消息") {
			t.Fatalf("自定义 limit=5 第 3 页（尾部）不对：\n%s", p3)
		}
		cur = cursorOf(t, p3)

		// 刚好等于 limit 且后面无更多消息时，不误报「后面还有未读消息」
		for i := 1; i <= 4; i++ {
			e.sessionSay(e.devKey, fmt.Sprintf("正好满页%02d", i))
		}
		e.sessionSay(e.devKey, "@外部助手 第五条刚好满页")
		_, exact := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=1", cur), nil)
		if !strings.HasPrefix(exact, "KS-STATUS: new") || !strings.Contains(exact, "第五条刚好满页") || strings.Contains(exact, "后面还有未读消息") {
			t.Fatalf("正好等于 limit 且无更多消息时不应误报有后续页：\n%s", exact)
		}
	})

	t.Run("wakes_across_page_when_mention_arrives_later", func(t *testing.T) {
		e := newDiscussEnv(t)
		e.join("外部助手")
		e.mustJSON(e.w("PUT", "/api/discussions/"+e.code, map[string]any{"ai_pause_after": 0}), 200, nil)
		_, initOut := e.plain("GET", "/messages?after=0", nil)
		cur := cursorOf(t, initOut)

		for i := 1; i <= 7; i++ {
			e.sessionSay(e.devKey, fmt.Sprintf("提前普通%02d", i))
		}
		go func() {
			time.Sleep(150 * time.Millisecond)
			e.sessionSay(e.devKey, "@外部助手 迟到的唤醒")
		}()
		start := time.Now()
		_, p1 := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=5", cur), nil)
		if time.Since(start) < 100*time.Millisecond || time.Since(start) > 2*time.Second {
			t.Fatalf("应在 @ 到达后立刻唤醒，实际耗时 %v", time.Since(start))
		}
		if !strings.HasPrefix(p1, "KS-STATUS: new") || !strings.Contains(p1, "提前普通01") || !strings.Contains(p1, "接着读") {
			t.Fatalf("迟到 @ 唤醒后应先交还第 1 页并提示接着读：\n%s", p1)
		}
		_, p2 := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=1", cursorOf(t, p1)), nil)
		if !strings.HasPrefix(p2, "KS-STATUS: new") || !strings.Contains(p2, "迟到的唤醒") {
			t.Fatalf("第 2 页应拿到迟到的 @：\n%s", p2)
		}
	})

	t.Run("pause_and_ended_and_idle_across_pages", func(t *testing.T) {
		// 1. 暂停事件落在第 2 页
		e := newDiscussEnv(t)
		e.join("外部助手")
		e.mustJSON(e.w("PUT", "/api/discussions/"+e.code, map[string]any{"ai_pause_after": 6}), 200, nil)
		_, initOut := e.plain("GET", "/messages?after=0", nil)
		cur := cursorOf(t, initOut)
		for i := 1; i <= 6; i++ {
			e.sessionSay(e.devKey, fmt.Sprintf("连发%02d", i))
		}
		_, p1 := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=1", cur), nil)
		if !strings.HasPrefix(p1, "KS-STATUS: new") || !strings.Contains(p1, "连发01") || !strings.Contains(p1, "接着读") {
			t.Fatalf("暂停事件在第 2 页时第 1 页应立刻返回并提示接着读：\n%s", p1)
		}
		_, p2 := e.plain("GET", fmt.Sprintf("/messages?after=%d&limit=5&for=me&wait=1", cursorOf(t, p1)), nil)
		if !strings.HasPrefix(p2, "KS-STATUS: new") || !strings.Contains(p2, "暂停") {
			t.Fatalf("暂停事件第 2 页应带回暂停系统记录：\n%s", p2)
		}

		// 2. idle 同时带正文与多页尾部 + 普通补读重置 back
		eIdle := newDiscussEnv(t)
		eIdle.join("外部助手")
		eIdle.mustJSON(eIdle.w("PUT", "/api/discussions/"+eIdle.code, map[string]any{"ai_pause_after": 0}), 200, nil)
		_, initIdle := eIdle.plain("GET", "/messages?after=0&for=me", nil)
		idleCur := cursorOf(t, initIdle)
		for i := 1; i <= 5; i++ {
			eIdle.sessionSay(eIdle.devKey, fmt.Sprintf("空闲期间消息%02d", i))
		}
		old := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
		if _, err := eIdle.st.DB().Exec(`UPDATE discussion_members SET joined_at = ? WHERE discussion_id = ?`, old, eIdle.id); err != nil {
			t.Fatal(err)
		}
		eIdle.ageResume(2 * time.Minute)
		_, idleOut := eIdle.plain("GET", fmt.Sprintf("/messages?after=%d&limit=3&for=me&wait=1", idleCur), nil)
		if !strings.HasPrefix(idleOut, "KS-STATUS: idle") || !strings.Contains(idleOut, "空闲期间消息01") || !strings.Contains(idleOut, "空闲期间消息03") || strings.Contains(idleOut, "空闲期间消息04") {
			t.Fatalf("idle 跨页时应保留 KS-STATUS: idle 且有界携带前 3 条正文：\n%s", idleOut)
		}
		if !strings.Contains(idleOut, "接着读") || !strings.Contains(idleOut, "先处理上面已返回的消息") || !strings.Contains(idleOut, "不要发送礼貌回执") {
			t.Fatalf("idle 带正文多页尾部应提示先处理、可补读、勿发礼貌回执：\n%s", idleOut)
		}
		// 普通补读重置 back，之后 for=me 不再立刻 idle
		_, rest := eIdle.plain("GET", fmt.Sprintf("/messages?after=%d", cursorOf(t, idleOut)), nil)
		if !strings.Contains(rest, "空闲期间消息05") {
			t.Fatalf("补读剩余消息应拿到第 5 条：\n%s", rest)
		}
		if _, afterReset := eIdle.plain("GET", fmt.Sprintf("/messages?after=%d&for=me&wait=1", cursorOf(t, rest)), nil); !strings.HasPrefix(afterReset, "KS-STATUS: timeout") {
			t.Fatalf("普通补读重置 back 后等待应为 timeout 而非 idle：\n%s", afterReset)
		}

		// 3. 讨论结束且有多页尾部未读消息
		eEnd := newDiscussEnv(t)
		eEnd.join("外部助手")
		eEnd.mustJSON(eEnd.w("PUT", "/api/discussions/"+eEnd.code, map[string]any{"ai_pause_after": 0}), 200, nil)
		_, initEnd := eEnd.plain("GET", "/messages?after=0", nil)
		endCur := cursorOf(t, initEnd)
		for i := 1; i <= 6; i++ {
			eEnd.sessionSay(eEnd.devKey, fmt.Sprintf("结束前消息%02d", i))
		}
		eEnd.mustJSON(eEnd.w("POST", "/api/discussions/"+eEnd.code+"/end", nil), 200, nil)
		_, endP1 := eEnd.plain("GET", fmt.Sprintf("/messages?after=%d&limit=4&for=me&wait=1", endCur), nil)
		if !strings.HasPrefix(endP1, "KS-STATUS: ended") || !strings.Contains(endP1, "结束前消息01") || !strings.Contains(endP1, "接着读") || !strings.Contains(endP1, "先处理上面已返回的消息") || !strings.Contains(endP1, "不要发送礼貌回执") {
			t.Fatalf("ended 多页尾部第 1 页不对：\n%s", endP1)
		}
		_, endP2 := eEnd.plain("GET", fmt.Sprintf("/messages?after=%d&limit=4", cursorOf(t, endP1)), nil)
		if !strings.HasPrefix(endP2, "KS-STATUS: ended") || !strings.Contains(endP2, "结束前消息06") || strings.Contains(endP2, "后面还有未读消息") {
			t.Fatalf("ended 多页尾部第 2 页不对：\n%s", endP2)
		}
	})
}

func TestDiscussExternalTextAndAttachmentIntegrity(t *testing.T) {
	e := newDiscussEnv(t)
	origTok := e.token
	e.join("外部助手")

	// 1. 反引号、路径与 UTF-8/emoji 在数据库与纯文本 GET 均完整保留
	richText := "参数 `node.tag` 与 `a/b/X.cs`，中文😀"
	code, sent := e.plain("POST", "/messages", map[string]any{"text": richText})
	if code != 200 || !strings.HasPrefix(sent, "KS-STATUS: sent") {
		t.Fatalf("普通文本发送失败 %d：%s", code, sent)
	}
	msgs, err := e.st.DiscussMessagesAfter(e.ctx, e.id, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	if msgs[len(msgs)-1].Text != richText {
		t.Fatalf("数据库未原样保留反引号/UTF-8：got %q want %q", msgs[len(msgs)-1].Text, richText)
	}
	if _, got := e.plain("GET", "/messages?after=0", nil); !strings.Contains(got, richText) {
		t.Fatalf("纯文本 GET 未原样保留反引号/UTF-8：\n%s", got)
	}

	// 上传两个合法附件 + 创建一个属于其他访客的不可访问附件
	data1 := []byte("# 方案\n包含中文")
	id1, up1 := uploadPlainFile(t, e, "plan.md", data1)
	if !strings.Contains(up1, fmt.Sprintf("%d 字节", len(data1))) {
		t.Fatalf("上传回执应包含精确字节数：\n%s", up1)
	}
	data2 := bytes.Repeat([]byte("a"), 1500)
	id2, _ := uploadPlainFile(t, e, "report.txt", data2)
	otherFile, err := e.st.CreateFile(e.ctx, "secret.md", "text/markdown", "deadbeef", 42, "guest:other-discussion-link")
	if err != nil {
		t.Fatal(err)
	}

	countBefore := func() int {
		ms, err := e.st.DiscussMessagesAfter(e.ctx, e.id, 0, 200)
		if err != nil {
			t.Fatal(err)
		}
		return len(ms)
	}

	// 2. 常见错字段（即使带有效正文）必须拒收且不新增楼层
	for _, badField := range []string{"fileIds", "file_ids", "fileId", "attachments", "file"} {
		before := countBefore()
		c, b := e.plain("POST", "/messages", map[string]any{"text": "带正文错字段", badField: []string{id1}})
		if c != 400 || !strings.HasPrefix(b, "KS-STATUS: error") || !strings.Contains(b, "files") {
			t.Fatalf("错字段 %q 应返回 400 + KS-STATUS: error 并提示 files：got %d\n%s", badField, c, b)
		}
		if after := countBefore(); after != before {
			t.Fatalf("错字段 %q 失败时不应新增楼层：%d -> %d", badField, before, after)
		}
	}

	// 3. 空白 ID（单独或与有效 ID 混合）必须 400 拒收且不新增楼层
	for _, ids := range [][]string{{""}, {"   "}, {id1, ""}} {
		before := countBefore()
		c, b := e.plain("POST", "/messages", map[string]any{"text": "空白附件 ID", "files": ids})
		if c != 400 || !strings.HasPrefix(b, "KS-STATUS: error") {
			t.Fatalf("空白 ID %v 应返回 400 + KS-STATUS: error：got %d\n%s", ids, c, b)
		}
		if after := countBefore(); after != before {
			t.Fatalf("空白 ID %v 失败时不应新增楼层：%d -> %d", ids, before, after)
		}
	}

	// 4. 不存在的 ID、混合有效+无效 ID、其他讨论文件 ID：必须原子失败、不新增楼层，且报错完全一致（不泄露其他讨论文件的存在性）
	beforeMissing := countBefore()
	cMissing, bMissing := e.plain("POST", "/messages", map[string]any{"text": "不存在附件", "files": []string{"missing-id"}})
	if cMissing != 404 || !strings.HasPrefix(bMissing, "KS-STATUS: error") {
		t.Fatalf("不存在附件应返回 404 + KS-STATUS: error：got %d\n%s", cMissing, bMissing)
	}
	if countBefore() != beforeMissing {
		t.Fatalf("不存在附件失败时不应新增楼层")
	}

	beforeOther := countBefore()
	cOther, bOther := e.plain("POST", "/messages", map[string]any{"text": "跨讨论附件", "files": []string{otherFile.ID}})
	if cOther != cMissing || bOther != bMissing {
		t.Fatalf("跨讨论附件与不存在附件响应必须完全一致以防泄露存在性：\nmissing=(%d) %q\nother=(%d) %q", cMissing, bMissing, cOther, bOther)
	}
	if countBefore() != beforeOther {
		t.Fatalf("跨讨论附件失败时不应新增楼层")
	}

	for name, ids := range map[string][]string{
		"mixed_valid_missing": {id1, "missing-id"},
		"mixed_valid_other":   {id1, otherFile.ID},
	} {
		before := countBefore()
		c, b := e.plain("POST", "/messages", map[string]any{"text": "混合附件不应只发一半", "files": ids})
		if c != 404 || b != bMissing {
			t.Fatalf("%s 应原子失败且与不存在附件返回一致：got (%d) %q", name, c, b)
		}
		if countBefore() != before {
			t.Fatalf("%s 失败时不应新增楼层", name)
		}
	}

	// 5. 访客 JSON 网页接口同样对无效/空白/跨讨论/错字段原子拒收
	jb, _ := json.Marshal(map[string]string{"name": "网页访客"})
	jresp, err := http.Post(e.ts.URL+"/api/share/"+origTok+"/discussion/join", "application/json", bytes.NewReader(jb))
	if err != nil {
		t.Fatal(err)
	}
	var gd GuestDiscussion
	_ = json.NewDecoder(jresp.Body).Decode(&gd)
	jresp.Body.Close()
	if jresp.StatusCode != 200 || gd.Token == "" {
		t.Fatalf("网页访客加入失败：%d %+v", jresp.StatusCode, gd)
	}
	for _, payload := range []map[string]any{
		{"text": "网页错字段", "fileIds": []string{id1}},
		{"text": "网页空白", "files": []string{""}},
		{"text": "网页缺项", "files": []string{"missing-web-id"}},
		{"text": "网页跨讨论", "files": []string{otherFile.ID}},
	} {
		before := countBefore()
		pb, _ := json.Marshal(payload)
		resp, err := http.Post(e.ts.URL+"/api/share/"+gd.Token+"/discussion/messages", "application/json", bytes.NewReader(pb))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Fatalf("网页访客非法附件 %v 应返回 4xx，实际 %d", payload, resp.StatusCode)
		}
		if countBefore() != before {
			t.Fatalf("网页访客非法附件 %v 失败时不应新增楼层", payload)
		}
	}

	// 6. 有效附件 + 重复 ID 去重：成功发送，回执包含实际绑定的 ID、名称与精确字节数
	beforeOK := countBefore()
	cOK, bOK := e.plain("POST", "/messages", map[string]any{"text": "双附件确认", "files": []string{id1, id1, id2}})
	if cOK != 200 || !strings.HasPrefix(bOK, "KS-STATUS: sent") {
		t.Fatalf("合法重复附件发送失败 %d：\n%s", cOK, bOK)
	}
	if countBefore() != beforeOK+1 {
		t.Fatalf("成功发送应恰好新增 1 条楼层")
	}
	for _, want := range []string{
		"已绑定附件（2 个）",
		id1, "plan.md", fmt.Sprintf("%d 字节", len(data1)),
		id2, "report.txt", fmt.Sprintf("%d 字节", len(data2)),
	} {
		if !strings.Contains(bOK, want) {
			t.Fatalf("发送回执缺少 %q：\n%s", want, bOK)
		}
	}
	msgs, _ = e.st.DiscussMessagesAfter(e.ctx, e.id, 0, 200)
	last := msgs[len(msgs)-1]
	if len(last.Files) != 2 || last.Files[0].ID != id1 || last.Files[1].ID != id2 {
		t.Fatalf("重复 ID 应保序去重为 2 个附件：%+v", last.Files)
	}
	// GET /messages 的纯文本附件行也带显式编号与精确字节数
	_, listOut := e.plain("GET", fmt.Sprintf("/messages?after=%d", last.Seq-1), nil)
	if !strings.Contains(listOut, "编号 "+id1) || !strings.Contains(listOut, fmt.Sprintf("%d 字节", len(data1))) {
		t.Fatalf("GET /messages 附件行应包含编号与精确字节数：\n%s", listOut)
	}

	// 7. Store.ResolveFiles 全局宽松语义保持不变（只校验访客讨论入口）
	resolved, err := e.st.ResolveFiles(e.ctx, []string{"", id1, "nonexistent", id1})
	if err != nil || len(resolved) != 1 || resolved[0].ID != id1 {
		t.Fatalf("Store.ResolveFiles 应保持原宽松语义：err=%v got=%+v", err, resolved)
	}
}

func TestDiscussExternalAgentGuideAndWaitSemantics(t *testing.T) {
	e := newDiscussEnv(t)
	e.join("外部助手")
	e.sessionSay(e.devKey, "@外部助手 第一条")
	_, out := e.plain("GET", "/messages?after=0&for=me&wait=1", nil)
	read := cursorOf(t, out)
	// 新来一条未读消息，使 LastSeq > ReadSeq
	e.sessionSay(e.devKey, "尚未读取的新消息")

	code, agent := e.plain("GET", "/agent", nil)
	if code != 200 {
		t.Fatalf("GET /agent 失败：%d\n%s", code, agent)
	}
	// 1. 首屏（## 用法 之前）就给出只讨论不执行、当前接续位置与立刻接续命令，且游标用 ReadSeq 而非 LastSeq
	usageIdx := strings.Index(agent, "## 用法")
	if usageIdx <= 0 {
		t.Fatalf("缺少 ## 用法：\n%s", agent)
	}
	firstScreen := agent[:usageIdx]
	for _, want := range []string{
		"只讨论，不执行",
		fmt.Sprintf("你上次读到 %d", read),
		fmt.Sprintf("after=%d", read),
		"KS-STATUS: timeout",
		"KS-STATUS: idle",
		"KS-STATUS: ended",
		"先处理已带消息再停",
		"不要发送礼貌回执",
		"不要为维持在线每轮额外补读",
		"不默认启动子代理",
		"先读消息对账",
	} {
		if !strings.Contains(firstScreen, want) {
			t.Fatalf("/agent 首屏缺少 %q：\n%s", want, firstScreen)
		}
	}
	// 2. 用法采用 JSON 序列化 + 文件传递，保留技术标识符；平台长示例位于文末（## 规矩 之后）
	rulesIdx := strings.Index(agent, "## 规矩")
	examplesIdx := strings.Index(agent, "## 平台等待示例")
	if rulesIdx < 0 || examplesIdx < 0 || examplesIdx < rulesIdx {
		t.Fatalf("平台等待示例应放在 ## 规矩 之后按需参考：\n%s", agent)
	}
	for _, want := range []string{"--data-binary @msg.json", `"files"`, "sleep 5", "Start-Sleep 5", "timeout /t 5"} {
		if !strings.Contains(agent, want) {
			t.Fatalf("/agent 缺少 %q：\n%s", want, agent)
		}
	}
	// 平台示例里的等待游标也使用 ReadSeq（不跳过未读消息）
	if !strings.Contains(agent[examplesIdx:], fmt.Sprintf("after=%d&for=me&wait=50", read)) {
		t.Fatalf("平台示例里的等待游标应使用 ReadSeq=%d：\n%s", read, agent[examplesIdx:])
	}
	// 3. ?brief=1 返回短版，省略长平台循环示例，仍保留接续位置与核心语义
	codeB, brief := e.plain("GET", "/agent?brief=1", nil)
	if codeB != 200 || !strings.Contains(brief, fmt.Sprintf("你上次读到 %d", read)) || strings.Contains(brief, "Start-Sleep 5") || len(brief) >= len(agent) {
		t.Fatalf("/agent?brief=1 应为精简短版并省略平台循环示例：code=%d len=%d/%d\n%s", codeB, len(brief), len(agent), brief)
	}
	// 4. 不泄露内部背景
	if strings.Contains(agent, "绝密") || strings.Contains(agent, "认证") || strings.Contains(agent, "自报") {
		t.Fatalf("/agent 包含不应出现的文案：\n%s", agent)
	}
}
