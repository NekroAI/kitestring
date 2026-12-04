package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

type hookTestEnv struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	h      *Hub
	ts     *httptest.Server
	cookie string
	devTok string
	projID string
	pmKey  string
	aideKey string
	devKey string
}

func newHookTestEnv(t *testing.T) *hookTestEnv {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	filesDir := filepath.Join(dir, "files")
	_ = os.MkdirAll(filesDir, 0o700)
	h.SetFilesDir(filesDir)
	h.SetSecretKeyFile(filepath.Join(dir, "secret.key"))

	// 初始化登录态与设备令牌
	if err := h.SetPassword(ctx, "password123"); err != nil {
		t.Fatal(err)
	}
	webTok := "test-web-token"
	if err := st.CreateWebSession(ctx, sha256Hex(webTok), 24*time.Hour); err != nil {
		t.Fatal(err)
	}
	devTok := devicePrefix + "test-dev-token"
	dev, err := st.CreateDevice(ctx, "dev-mac", HashToken(devTok))
	if err != nil {
		t.Fatal(err)
	}
	projID, err := st.ResolveProject(ctx, dev.ID, "/tmp/demo", &protocol.Git{Remote: "github.com/example/demo"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pmKey := "claude:pm-1"
	aideKey := "claude:aide-1"
	devKey := "claude:dev-1"
	for _, s := range []store.Session{
		{Key: pmKey, Tool: "claude", SessionID: "pm-1", DeviceID: dev.ID, ProjectID: projID, Title: "demo-pm", Role: roles.PM, State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now},
		{Key: aideKey, Tool: "claude", SessionID: "aide-1", DeviceID: dev.ID, ProjectID: projID, Title: "demo-aide", Role: roles.Aide, State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now},
		{Key: devKey, Tool: "claude", SessionID: "dev-1", DeviceID: dev.ID, ProjectID: projID, Title: "demo-worker", Role: roles.Dev, State: store.StateParked, Parked: true, StartedAt: now, LastActiveAt: now, StateSince: now},
	} {
		if err := st.SaveSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetRole(ctx, s.Key, s.Role); err != nil {
			t.Fatal(err)
		}
	}

	ts := httptest.NewServer(h.Handler(nil))
	t.Cleanup(ts.Close)

	return &hookTestEnv{
		t:       t,
		ctx:     ctx,
		st:      st,
		h:       h,
		ts:      ts,
		cookie:  "ks_session=" + webTok,
		devTok:  devTok,
		projID:  projID,
		pmKey:   pmKey,
		aideKey: aideKey,
		devKey:  devKey,
	}
}

func (e *hookTestEnv) doAgent(method, path string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, r)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.devTok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func (e *hookTestEnv) doWeb(method, path string, body any) (*http.Response, []byte) {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.ts.URL+path, r)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Cookie", e.cookie)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func (e *hookTestEnv) answerDecision(ref string, approve bool) {
	e.t.Helper()
	verdict := store.VerdictApproved
	ans := "批准"
	if !approve {
		verdict = store.VerdictRejected
		ans = "拒绝"
	}
	resp, data := e.doWeb(http.MethodPost, "/api/decisions/answers", map[string]any{
		"answers": []map[string]any{{
			"ref":     ref,
			"answer":  ans,
			"verdict": verdict,
			"reject":  !approve,
		}},
	})
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("answerDecision(%s) status=%d body=%s", ref, resp.StatusCode, string(data))
	}
}

func (e *hookTestEnv) createAndApproveHook(slug string, types []store.HookEventType, ap store.HookAttachmentPolicy, rateLimit int) (HookView, string) {
	e.t.Helper()
	resp, data := e.doAgent(http.MethodPost, "/api/agent/hooks/request", map[string]any{
		"session_key":       e.pmKey,
		"source":            slug,
		"name":              "测试来源-" + slug,
		"reason":            "自动化测试开通",
		"types":             types,
		"attachment_policy": ap,
		"rate_limit_per_min": rateLimit,
	})
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("hook request failed: status=%d body=%s", resp.StatusCode, string(data))
	}
	var reqOut struct {
		Hook     HookView       `json:"hook"`
		Decision store.Decision `json:"decision"`
	}
	if err := json.Unmarshal(data, &reqOut); err != nil {
		e.t.Fatal(err)
	}
	if reqOut.Hook.State != store.HookStatePending {
		e.t.Fatalf("want pending hook, got %s", reqOut.Hook.State)
	}
	e.answerDecision(reqOut.Decision.Code, true)

	resp, data = e.doWeb(http.MethodGet, "/api/hooks/"+reqOut.Hook.ID, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("get approved hook failed: %d %s", resp.StatusCode, string(data))
	}
	var hv HookView
	if err := json.Unmarshal(data, &hv); err != nil {
		e.t.Fatal(err)
	}
	// 从凭据库解出密钥值供测试发送事件
	sec, err := e.st.GetSecret(e.ctx, hv.SecretID)
	if err != nil {
		e.t.Fatalf("secret not found in vault: %v", err)
	}
	vals, err := e.h.secretValues(sec)
	if err != nil {
		e.t.Fatalf("open secret failed: %v", err)
	}
	rawSecret := vals[hookSecretEnvBase(slug)+"_SECRET"]
	if rawSecret == "" {
		e.t.Fatalf("empty secret value in vault: %v", vals)
	}
	return hv, rawSecret
}

func (e *hookTestEnv) postEvent(token, secret, headerMode string, payload map[string]any) (*http.Response, []byte) {
	e.t.Helper()
	b, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, e.ts.URL+"/in/"+token, bytes.NewReader(b))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		if headerMode == "bearer" {
			req.Header.Set("Authorization", "Bearer "+secret)
		} else {
			req.Header.Set("X-Kitestring-Secret", secret)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, data
}

func TestHookRequestApprovalAuthRotationPauseRevoke(t *testing.T) {
	e := newHookTestEnv(t)

	// 1. 拒绝申请 → 待批准接收地址被清理
	resp, data := e.doAgent(http.MethodPost, "/api/agent/hooks/request", map[string]any{
		"session_key": e.pmKey,
		"source":      "rejected-src",
		"reason":      "测试拒绝",
		"types":       []store.HookEventType{{Name: "ping", Desc: "心跳"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("request failed: %d %s", resp.StatusCode, string(data))
	}
	var rejOut struct {
		Hook     HookView       `json:"hook"`
		Decision store.Decision `json:"decision"`
	}
	_ = json.Unmarshal(data, &rejOut)
	e.answerDecision(rejOut.Decision.Code, false)
	if _, err := e.st.GetHook(e.ctx, rejOut.Hook.ID); err != store.ErrNotFound {
		t.Fatalf("rejected pending hook should be deleted, got err=%v", err)
	}

	// 2. 批准申请 → 生成地址与凭据（S-x）
	hv, secret1 := e.createAndApproveHook("site-feedback", []store.HookEventType{
		{Name: "feedback", Desc: "玩家反馈", Levels: []string{"严重", "警告", "提示"}},
	}, store.HookAttachmentPolicy{}, 60)
	if hv.State != store.HookStateOn || hv.Token == "" || hv.SecretCode == "" {
		t.Fatalf("approved hook invalid: %+v", hv)
	}

	// 3. 两种请求头鉴权成功 + 错误密钥拒收
	resp, _ = e.postEvent(hv.Token, "wrong-secret", "header", map[string]any{"type": "feedback", "level": "提示", "title": "t1"})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong secret want 401, got %d", resp.StatusCode)
	}
	resp, data = e.postEvent(hv.Token, secret1, "header", map[string]any{"type": "feedback", "level": "提示", "title": "正常事件1"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("header auth want 201, got %d: %s", resp.StatusCode, string(data))
	}
	resp, data = e.postEvent(hv.Token, secret1, "bearer", map[string]any{"type": "feedback", "level": "提示", "title": "正常事件2"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bearer auth want 201, got %d: %s", resp.StatusCode, string(data))
	}

	// 4. 换密钥 → 新旧密钥在 24h 宽限期内都有效；宽限过期后旧密钥被拒
	resp, data = e.doWeb(http.MethodPost, "/api/hooks/"+hv.ID+"/rotate-secret", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate failed: %d %s", resp.StatusCode, string(data))
	}
	sec, _ := e.st.GetSecret(e.ctx, hv.SecretID)
	vals, _ := e.h.secretValues(sec)
	secret2 := vals[hookSecretEnvBase("site-feedback")+"_SECRET"]
	if secret2 == secret1 || secret2 == "" {
		t.Fatalf("secret did not rotate")
	}
	if resp, _ = e.postEvent(hv.Token, secret2, "header", map[string]any{"type": "feedback", "level": "提示", "title": "新密钥"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("new secret failed: %d", resp.StatusCode)
	}
	if resp, _ = e.postEvent(hv.Token, secret1, "header", map[string]any{"type": "feedback", "level": "提示", "title": "宽限旧密钥"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("old secret in grace failed: %d", resp.StatusCode)
	}
	// 模拟宽限到期
	hk0, _ := e.st.GetHook(e.ctx, hv.ID)
	expired := time.Now().UTC().Add(-time.Minute)
	hk0.PrevSecretUntil = &expired
	_, _ = e.st.SaveHook(e.ctx, hk0)
	if resp, _ = e.postEvent(hv.Token, secret1, "header", map[string]any{"type": "feedback", "level": "提示", "title": "过期旧密钥"}); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired old secret want 401, got %d", resp.StatusCode)
	}

	// 5. 开关暂停接收 → 拒收并计数，恢复后继续接收
	resp, _ = e.doWeb(http.MethodPatch, "/api/hooks/"+hv.ID, map[string]any{"enabled": false})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pause failed: %d", resp.StatusCode)
	}
	if resp, _ = e.postEvent(hv.Token, secret2, "header", map[string]any{"type": "feedback", "level": "提示", "title": "暂停期间"}); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("paused hook want 503, got %d", resp.StatusCode)
	}
	resp, _ = e.doWeb(http.MethodPatch, "/api/hooks/"+hv.ID, map[string]any{"enabled": true})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("resume failed: %d", resp.StatusCode)
	}
	if resp, _ = e.postEvent(hv.Token, secret2, "header", map[string]any{"type": "feedback", "level": "提示", "title": "恢复后"}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("resumed hook want 201, got %d", resp.StatusCode)
	}

	// 6. 撤销 → 永久拒收，凭据同步撤销
	resp, _ = e.doWeb(http.MethodPost, "/api/hooks/"+hv.ID+"/revoke", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke failed: %d", resp.StatusCode)
	}
	if resp, _ = e.postEvent(hv.Token, secret2, "header", map[string]any{"type": "feedback", "level": "提示", "title": "撤销后"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked hook want 403, got %d", resp.StatusCode)
	}
	secAfter, _ := e.st.GetSecret(e.ctx, hv.SecretID)
	if secAfter.RevokedAt == nil {
		t.Fatalf("associated secret should be revoked")
	}
}

func TestHookValidationRateLimitPIIAndDedup(t *testing.T) {
	e := newHookTestEnv(t)
	hv, secret := e.createAndApproveHook("game-alerts", []store.HookEventType{
		{Name: "mem_high", Desc: "内存告警", Levels: []string{"P0", "P1", "P2"}},
	}, store.HookAttachmentPolicy{}, 3)

	// 1. 类型未声明
	resp, data := e.postEvent(hv.Token, secret, "header", map[string]any{"type": "cpu_high", "level": "P1", "title": "未声明类型"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "undeclared_type") {
		t.Fatalf("want undeclared_type 400, got %d %s", resp.StatusCode, string(data))
	}

	// 2. 级别未声明（自定义级别 P0/P1/P2，传 "严重" 必须拒收）
	resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{"type": "mem_high", "level": "严重", "title": "未声明级别"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "undeclared_level") {
		t.Fatalf("want undeclared_level 400, got %d %s", resp.StatusCode, string(data))
	}

	// 3. 来源用户像邮箱或手机号 → 拒收（此时已用 3 次限流，先放宽限流测试 PII 与大小与去重）
	resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{"type": "mem_high", "level": "P1", "title": "邮箱测试", "source_user": "player@example.com"})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "pii_rejected") {
		t.Fatalf("want pii_rejected for email, got %d %s", resp.StatusCode, string(data))
	}

	// 4. 第 4 次触发限流（rate_limit_per_min = 3）
	resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{"type": "mem_high", "level": "P1", "title": "超限"})
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(data), "rate_limited") {
		t.Fatalf("want rate_limited 429, got %d %s", resp.StatusCode, string(data))
	}

	// 调高限流继续测手机号 PII、正文超大小、同去重键合并
	_, _ = e.doWeb(http.MethodPatch, "/api/hooks/"+hv.ID, map[string]any{"rate_limit_per_min": 100})

	for _, pii := range []string{"13800138000", "+86 139-1234-5678", "(555) 123-4567"} {
		resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{"type": "mem_high", "level": "P1", "title": "手机测试", "source_user": pii})
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "pii_rejected") {
			t.Fatalf("want pii_rejected for %q, got %d %s", pii, resp.StatusCode, string(data))
		}
	}

	// 正文超 16KB
	resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "mem_high", "level": "P1", "title": "超大正文", "body": strings.Repeat("x", 17*1024),
	})
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(string(data), "body_too_large") {
		t.Fatalf("want body_too_large 413, got %d %s", resp.StatusCode, string(data))
	}

	// 匿名 ID + 去重键合并计次
	resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "mem_high", "level": "P1", "title": "节点内存高", "dedup_key": "node1:mem", "source_user": "anon-3f9c2a",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("first dedup event want 201, got %d %s", resp.StatusCode, string(data))
	}
	var first map[string]any
	_ = json.Unmarshal(data, &first)

	resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "mem_high", "level": "P1", "title": "节点内存高", "dedup_key": "node1:mem", "source_user": "anon-3f9c2a",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second dedup event want 200, got %d %s", resp.StatusCode, string(data))
	}
	var second map[string]any
	_ = json.Unmarshal(data, &second)
	if second["code"] != first["code"] || int(second["count"].(float64)) != 2 || second["deduped"] != true {
		t.Fatalf("dedup merge failed: first=%v second=%v", first, second)
	}

	// 拒收统计已累计
	resp, data = e.doWeb(http.MethodGet, "/api/hooks/"+hv.ID, nil)
	var after HookView
	_ = json.Unmarshal(data, &after)
	if after.TodayRejected < 7 || len(after.RejectedBreakdown) == 0 {
		t.Fatalf("expected rejection stats >= 7, got %d breakdown=%+v", after.TodayRejected, after.RejectedBreakdown)
	}
}

func TestHookRulesOrderCustomLevelsWakeApprovalAndCooldown(t *testing.T) {
	e := newHookTestEnv(t)
	hv, secret := e.createAndApproveHook("ops-alert", []store.HookEventType{
		{Name: "crash", Desc: "崩溃", Levels: []string{"P0", "P1", "P2"}},
	}, store.HookAttachmentPolicy{}, 100)

	// 1. Agent 提交两条规则：第 1 条 P1+ → 唤醒主调度；第 2 条 全部 → 只存档
	resp, data := e.doAgent(http.MethodPut, "/api/agent/hooks/"+hv.Slug+"/rules", map[string]any{
		"session_key": e.pmKey,
		"reason":      "P0/P1 崩溃立即唤醒主调度",
		"rules": []map[string]any{
			{"event_type": "crash", "level": "P1", "level_gte": true, "actions": []string{store.HookActWakePM}},
			{"event_type": "crash", "level": "", "level_gte": false, "actions": []string{store.HookActArchive}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set rules failed: %d %s", resp.StatusCode, string(data))
	}
	var rulesOut struct {
		Rules    []store.HookRule `json:"rules"`
		Decision *store.Decision  `json:"decision"`
	}
	_ = json.Unmarshal(data, &rulesOut)
	if rulesOut.Decision == nil || rulesOut.Rules[0].ApprovalState != store.HookRulePending {
		t.Fatalf("wake rule must require approval: %+v", rulesOut)
	}

	// 2. 批准前，第 1 条唤醒规则视为不存在 → P0 事件只存档、不唤醒主调度
	resp, data = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "crash", "level": "P0", "title": "未批前崩溃", "body": "SECRET_BODY_DO_NOT_LEAK",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("event failed: %d %s", resp.StatusCode, string(data))
	}
	tellsBefore, _ := e.st.ListDecisions(e.ctx, nil, -1)
	countPMWakes := func(list []store.Decision) []store.Decision {
		var out []store.Decision
		for _, d := range list {
			if d.Kind == store.KindTell && d.SessionKey == e.pmKey && strings.Contains(d.Answer, "收到外部事件") {
				out = append(out, d)
			}
		}
		return out
	}
	if len(countPMWakes(tellsBefore)) != 0 {
		t.Fatalf("unapproved wake rule should NOT wake PM")
	}

	// 3. 用户批准唤醒规则
	e.answerDecision(rulesOut.Decision.Code, true)

	// 4. P2 不命中 P1+ → 只存档
	_, _ = e.postEvent(hv.Token, secret, "header", map[string]any{"type": "crash", "level": "P2", "title": "低级崩溃"})
	tellsP2, _ := e.st.ListDecisions(e.ctx, nil, -1)
	if len(countPMWakes(tellsP2)) != 0 {
		t.Fatalf("P2 should not match P1+ rule")
	}

	// 5. P0 命中 P1+ → 唤醒主调度，且唤醒消息不含正文、含外部数据标记
	_, data = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "crash", "level": "P0", "title": "核心崩溃", "body": "RAW_BODY_CONTENT_123", "dedup_key": "crash:core",
	})
	var evResp map[string]any
	_ = json.Unmarshal(data, &evResp)
	tellsAfter, _ := e.st.ListDecisions(e.ctx, nil, -1)
	wakes := countPMWakes(tellsAfter)
	if len(wakes) != 1 {
		t.Fatalf("expected 1 PM wake, got %d", len(wakes))
	}
	if strings.Contains(wakes[0].Answer, "RAW_BODY_CONTENT_123") {
		t.Fatalf("wake message must NOT contain event body: %s", wakes[0].Answer)
	}
	if !strings.Contains(wakes[0].Answer, "外部数据") || !strings.Contains(wakes[0].Answer, evResp["code"].(string)) {
		t.Fatalf("wake message missing external marker or event code: %s", wakes[0].Answer)
	}

	// 6. 同一去重键 10 分钟内再次到达 → 计次累加为 2，但不再重复唤醒
	_, data2 := e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "crash", "level": "P0", "title": "核心崩溃", "dedup_key": "crash:core",
	})
	var evResp2 map[string]any
	_ = json.Unmarshal(data2, &evResp2)
	if int(evResp2["count"].(float64)) != 2 {
		t.Fatalf("expected count=2, got %v", evResp2["count"])
	}
	tellsCool, _ := e.st.ListDecisions(e.ctx, nil, -1)
	if len(countPMWakes(tellsCool)) != 1 {
		t.Fatalf("dedup wake cooldown failed: expected still 1 wake, got %d", len(countPMWakes(tellsCool)))
	}

	// 7. 模拟超过 10 分钟后再次到达 → 重新唤醒一次
	evObj, _ := e.st.GetHookEvent(e.ctx, evResp["code"].(string))
	oldWoke := time.Now().UTC().Add(-11 * time.Minute)
	evObj.LastWokeAt = &oldWoke
	_, _ = e.st.SaveHookEvent(e.ctx, evObj)
	_, _ = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "crash", "level": "P0", "title": "核心崩溃", "dedup_key": "crash:core",
	})
	tellsAfterCool, _ := e.st.ListDecisions(e.ctx, nil, -1)
	if len(countPMWakes(tellsAfterCool)) != 2 {
		t.Fatalf("after 10m cooldown should wake again, got %d", len(countPMWakes(tellsAfterCool)))
	}

	// 8. D-8797：外部事件绝不产生任何需求
	reqs, _ := e.st.ListRequirements(e.ctx, e.projID, nil)
	if len(reqs) != 0 {
		t.Fatalf("D-8797 violated: hook events must never create requirements, got %d", len(reqs))
	}
}

func TestHookWaitOnAndDirectWake(t *testing.T) {
	e := newHookTestEnv(t)
	hv, secret := e.createAndApproveHook("gpu-jobs", []store.HookEventType{
		{Name: "job_done", Desc: "作业完成"},
	}, store.HookAttachmentPolicy{}, 60)

	// 配置并批准 wake_wait 规则
	resp, data := e.doWeb(http.MethodPut, "/api/hooks/"+hv.ID+"/rules", map[string]any{
		"rules": []map[string]any{
			{"event_type": "job_done", "level": "", "actions": []string{store.HookActWakeWait}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set web rule failed: %d %s", resp.StatusCode, string(data))
	}

	// 校验 wait-check：不存在的地址被拒，已批准的地址通过
	resp, _ = e.doAgent(http.MethodPost, "/api/agent/sessions/"+e.devKey+"/wait-check", map[string]any{
		"wait_on": "hook:not-exist:job-1",
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unapproved/nonexistent hook wait want 404, got %d", resp.StatusCode)
	}
	resp, data = e.doAgent(http.MethodPost, "/api/agent/sessions/"+e.devKey+"/wait-check", map[string]any{
		"wait_on": "hook:gpu-jobs:job-8812",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approved hook wait want 200, got %d %s", resp.StatusCode, string(data))
	}

	// 设置 dev 会话等待 hook:gpu-jobs:job-8812
	if err := e.st.SetWaitOn(e.ctx, e.devKey, "hook:gpu-jobs:job-8812"); err != nil {
		t.Fatal(err)
	}
	// 检查 HookView.Waiting 显示正在等待的会话
	resp, data = e.doWeb(http.MethodGet, "/api/hooks/"+hv.ID, nil)
	var hvNow HookView
	_ = json.Unmarshal(data, &hvNow)
	if len(hvNow.Waiting) != 1 || hvNow.Waiting[0].SessionKey != e.devKey || hvNow.Waiting[0].CorrelationID != "job-8812" {
		t.Fatalf("HookView.Waiting mismatch: %+v", hvNow.Waiting)
	}

	// 发送不匹配关联号的事件 → 不唤醒 dev
	_, _ = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "job_done", "title": "别的作业完成", "correlation_id": "job-9999",
	})
	decs, _ := e.st.ListDecisions(e.ctx, nil, -1)
	for _, d := range decs {
		if d.Kind == store.KindTell && d.SessionKey == e.devKey {
			t.Fatalf("should not wake dev for different correlation_id")
		}
	}

	// 发送匹配关联号的事件 → 直接唤醒 dev，不经过 PM
	_, _ = e.postEvent(hv.Token, secret, "header", map[string]any{
		"type": "job_done", "title": "作业 job-8812 完成", "correlation_id": "job-8812",
	})
	decs, _ = e.st.ListDecisions(e.ctx, nil, -1)
	devWoken, pmWoken := false, false
	for _, d := range decs {
		if d.Kind == store.KindTell && strings.Contains(d.Answer, "job-8812") {
			if d.SessionKey == e.devKey {
				devWoken = true
			}
			if d.SessionKey == e.pmKey {
				pmWoken = true
			}
		}
	}
	if !devWoken || pmWoken {
		t.Fatalf("expected direct wake to dev only: devWoken=%v pmWoken=%v", devWoken, pmWoken)
	}
}

// buildJPEGWithExif 生成一张带模拟 EXIF APP1 隐私段（含 GPS 标记字符串）的合法 JPEG。
func buildJPEGWithExif(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 640, 480))
	for y := 0; y < 480; y++ {
		for x := 0; x < 640; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 120, A: 255})
		}
	}
	var base bytes.Buffer
	if err := jpeg.Encode(&base, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	raw := base.Bytes()
	// 在 SOI (FF D8) 后面插入一个 APP1 (FF E1) EXIF GPS 隐私段
	exifPayload := []byte("Exif\x00\x00FAKE_GPS_LOCATION_39.9042N_116.4074E")
	segLen := len(exifPayload) + 2
	var withExif bytes.Buffer
	withExif.Write(raw[:2])
	withExif.Write([]byte{0xFF, 0xE1, byte(segLen >> 8), byte(segLen & 0xFF)})
	withExif.Write(exifPayload)
	withExif.Write(raw[2:])
	return withExif.Bytes()
}

func TestHookAttachmentsExifStripThumbAndRetention(t *testing.T) {
	e := newHookTestEnv(t)
	hv, secret := e.createAndApproveHook("crash-files", []store.HookEventType{
		{Name: "crash", Desc: "崩溃带截图和压缩包"},
	}, store.HookAttachmentPolicy{
		Enabled:       true,
		AllowedTypes:  []string{"image/jpeg", ".zip"},
		MaxFileBytes:  2 << 20,
		MaxTotalBytes: 4 << 20,
		MaxFiles:      3,
	}, 60)

	postMultipart := func(payload map[string]any, files map[string][]byte) (*http.Response, []byte) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		pb, _ := json.Marshal(payload)
		_ = mw.WriteField("payload", string(pb))
		for fname, content := range files {
			fw, err := mw.CreateFormFile("file", fname)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = fw.Write(content)
		}
		_ = mw.Close()
		req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/in/"+hv.Token, &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-Kitestring-Secret", secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		d, _ := io.ReadAll(resp.Body)
		return resp, d
	}

	// 1. 未声明的附件类型（.exe）拒收
	resp, data := postMultipart(
		map[string]any{"type": "crash", "title": "非法附件"},
		map[string][]byte{"evil.exe": []byte("MZ\x90\x00binary")},
	)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(data), "file_type_not_allowed") {
		t.Fatalf("undeclared file type want 400 file_type_not_allowed, got %d %s", resp.StatusCode, string(data))
	}

	// 2. 合法 JPEG（含 EXIF GPS）+ 已声明的 .zip 压缩包 → 接收成功、EXIF 剥离、缩略图生成
	jpgWithExif := buildJPEGWithExif(t)
	if !bytes.Contains(jpgWithExif, []byte("FAKE_GPS_LOCATION")) {
		t.Fatal("test fixture missing exif marker")
	}
	resp, data = postMultipart(
		map[string]any{"type": "crash", "title": "带截图和日志压缩包"},
		map[string][]byte{
			"shot.jpg": jpgWithExif,
			"dump.zip": []byte("PK\x03\x04fakezipcontent"),
		},
	)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("multipart upload failed: %d %s", resp.StatusCode, string(data))
	}
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	ev, err := e.st.GetHookEvent(e.ctx, out["code"].(string))
	if err != nil || len(ev.Files) != 2 {
		t.Fatalf("expected 2 stored files, got err=%v files=%+v", err, ev.Files)
	}
	var imgFileID string
	for _, f := range ev.Files {
		if f.Name == "shot.jpg" {
			imgFileID = f.ID
		}
	}
	if imgFileID == "" {
		t.Fatal("shot.jpg not found in stored files")
	}
	storedBytes, err := os.ReadFile(e.h.filePath(imgFileID))
	if err != nil {
		t.Fatalf("read stored image failed: %v", err)
	}
	if bytes.Contains(storedBytes, []byte("FAKE_GPS_LOCATION")) {
		t.Fatalf("EXIF/GPS privacy metadata was NOT stripped from uploaded image")
	}
	// 验证缩略图已生成且可通过 /api/files/{id}?w=480 读取
	resp, _ = e.doWeb(http.MethodGet, "/api/files/"+imgFileID+"?w=480", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download thumb failed: %d", resp.StatusCode)
	}

	// 3. 保留期清理：先到期 30 天附件（事件仍在、附件标记已过期并删除文件），再到期 90 天事件（整条删除）
	e.h.runHookRetention(e.ctx, time.Now().UTC().Add(31*24*time.Hour))
	evAfterFilePrune, err := e.st.GetHookEvent(e.ctx, ev.Code)
	if err != nil {
		t.Fatalf("event should still exist after 31 days: %v", err)
	}
	for _, f := range evAfterFilePrune.Files {
		if !f.Expired {
			t.Fatalf("file %s should be marked expired after 31 days", f.Name)
		}
	}
	if _, err := os.Stat(e.h.filePath(imgFileID)); !os.IsNotExist(err) {
		t.Fatalf("expired attachment file should be removed from disk")
	}

	e.h.runHookRetention(e.ctx, time.Now().UTC().Add(91*24*time.Hour))
	if _, err := e.st.GetHookEvent(e.ctx, ev.Code); err != store.ErrNotFound {
		t.Fatalf("event should be deleted after 91 days, got err=%v", err)
	}
}

func TestHookEventsQueryAndRoleStatusUpdate(t *testing.T) {
	e := newHookTestEnv(t)
	hv, secret := e.createAndApproveHook("feedback-src", []store.HookEventType{
		{Name: "feedback", Desc: "反馈", Levels: []string{"严重", "警告", "提示"}},
	}, store.HookAttachmentPolicy{}, 60)

	_, d1 := e.postEvent(hv.Token, secret, "header", map[string]any{"type": "feedback", "level": "严重", "title": "闪退问题", "body": "复现步骤"})
	_, _ = e.postEvent(hv.Token, secret, "header", map[string]any{"type": "feedback", "level": "提示", "title": "界面建议"})
	var r1 map[string]any
	_ = json.Unmarshal(d1, &r1)
	code1 := r1["code"].(string)

	// 查询筛选 + 外部数据声明
	resp, data := e.doAgent(http.MethodGet, "/api/agent/hooks/events?session_key="+e.aideKey+"&source=feedback-src&level=警告&level_gte=true", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("query events failed: %d %s", resp.StatusCode, string(data))
	}
	var listOut struct {
		Events             []store.HookEvent `json:"events"`
		Total              int               `json:"total"`
		ExternalDataNotice string            `json:"external_data_notice"`
	}
	_ = json.Unmarshal(data, &listOut)
	if listOut.Total != 1 || listOut.Events[0].Code != code1 || !strings.Contains(listOut.ExternalDataNotice, "外部数据") {
		t.Fatalf("unexpected query result: %+v", listOut)
	}

	// Dev 无权改状态 → 403
	resp, _ = e.doAgent(http.MethodPatch, "/api/agent/hooks/events/"+code1, map[string]any{
		"session_key": e.devKey, "status": store.HookEvViewed,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("dev updating event status want 403, got %d", resp.StatusCode)
	}

	// 主助理改状态为 viewed → 成功
	resp, data = e.doAgent(http.MethodPatch, "/api/agent/hooks/events/"+code1, map[string]any{
		"session_key": e.aideKey, "status": store.HookEvViewed, "note": "已查阅",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("aide updating event status want 200, got %d %s", resp.StatusCode, string(data))
	}
	var updOut struct {
		Event store.HookEvent `json:"event"`
	}
	_ = json.Unmarshal(data, &updOut)
	if updOut.Event.Status != store.HookEvViewed {
		t.Fatalf("want status viewed, got %s", updOut.Event.Status)
	}
}

func TestHookUserSetRulesPreservesApprovalState(t *testing.T) {
	e := newHookTestEnv(t)
	hv, _ := e.createAndApproveHook("rules-preserve", []store.HookEventType{
		{Name: "crash", Desc: "崩溃", Levels: []string{"P0", "P1", "P2"}},
		{Name: "bug", Desc: "缺陷", Levels: []string{"P0", "P1", "P2"}},
	}, store.HookAttachmentPolicy{}, 60)

	// 1. Agent 申请两条含唤醒规则：先提交一条被拒的 bug/P1→wake_aide，再保留它并新增待批准的 crash/P0→wake_pm + 只存档规则
	resp, data := e.doAgent(http.MethodPut, "/api/agent/hooks/"+hv.Slug+"/rules", map[string]any{
		"session_key": e.pmKey,
		"reason":      "bug P1 唤醒主助理",
		"rules": []map[string]any{
			{"event_type": "bug", "level": "P1", "level_gte": false, "actions": []string{store.HookActWakeAide}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent set rule 1 failed: %d %s", resp.StatusCode, string(data))
	}
	var out1 struct {
		Rules    []store.HookRule `json:"rules"`
		Decision *store.Decision  `json:"decision"`
	}
	_ = json.Unmarshal(data, &out1)
	if out1.Decision == nil {
		t.Fatalf("expected decision for wake rule")
	}
	// 拒绝第一条规则 → approval_state=rejected
	e.answerDecision(out1.Decision.Code, false)

	// 直接补一条待批准唤醒规则（保持被拒规则也在列表里）
	rejectedRule, err := e.st.ListHookRules(e.ctx, hv.ID)
	if err != nil || len(rejectedRule) != 1 || rejectedRule[0].ApprovalState != store.HookRuleRejected {
		t.Fatalf("expected 1 rejected rule, got %+v err=%v", rejectedRule, err)
	}
	pendingDec, err := e.st.CreateDecision(e.ctx, store.Decision{
		Kind:        store.KindDecision,
		SessionKey:  e.pmKey,
		ProjectID:   e.projID,
		Question:    "批准 crash P0 唤醒主调度",
		Approval:    true,
		RequestKind: store.RequestHookRule,
	})
	if err != nil {
		t.Fatal(err)
	}
	initial := []store.HookRule{
		{
			HookID:         hv.ID,
			EventType:      "crash",
			Level:          "P0",
			Actions:        []string{store.HookActWakePM},
			HasWake:        true,
			ApprovalState:  store.HookRulePending,
			DecisionID:     pendingDec.ID,
			CreatedBy:      e.pmKey,
			CreatedByRole:  "pm",
			CreatedByTitle: "PM",
		},
		rejectedRule[0],
		{
			HookID:         hv.ID,
			EventType:      "crash",
			Level:          "P2",
			Actions:        []string{store.HookActArchive},
			HasWake:        false,
			CreatedBy:      e.pmKey,
			CreatedByRole:  "pm",
			CreatedByTitle: "PM",
		},
	}
	if _, err := e.st.ReplaceHookRules(e.ctx, hv.ID, initial); err != nil {
		t.Fatal(err)
	}

	// 2. 用户只修改第 3 条只存档规则，并新增第 4 条用户唤醒规则，原样保留前两条（待批准 + 被拒）
	resp, data = e.doWeb(http.MethodPut, "/api/hooks/"+hv.ID+"/rules", map[string]any{
		"rules": []map[string]any{
			{"event_type": "crash", "level": "P0", "level_gte": false, "actions": []string{store.HookActWakePM}},
			{"event_type": "bug", "level": "P1", "level_gte": false, "actions": []string{store.HookActWakeAide}},
			{"event_type": "crash", "level": "", "level_gte": false, "actions": []string{store.HookActArchive}},
			{"event_type": "bug", "level": "P0", "level_gte": false, "actions": []string{store.HookActWakePM}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user PUT rules failed: %d %s", resp.StatusCode, string(data))
	}
	var savedOut struct {
		Rules    []store.HookRule `json:"rules"`
		Decision *store.Decision  `json:"decision"`
	}
	_ = json.Unmarshal(data, &savedOut)
	if savedOut.Decision != nil {
		t.Fatalf("user PUT rules should not raise decision: %+v", savedOut.Decision)
	}
	if len(savedOut.Rules) != 4 {
		t.Fatalf("want 4 rules, got %d", len(savedOut.Rules))
	}
	// 原样保留的待批准规则仍是 pending 且保留原 decision_id
	if savedOut.Rules[0].ApprovalState != store.HookRulePending || savedOut.Rules[0].DecisionID != pendingDec.ID {
		t.Fatalf("unchanged pending rule must stay pending with decision_id=%s, got %+v", pendingDec.ID, savedOut.Rules[0])
	}
	// 原样保留的被拒规则仍是 rejected 且保留原 decision_id
	if savedOut.Rules[1].ApprovalState != store.HookRuleRejected || savedOut.Rules[1].DecisionID != out1.Decision.ID {
		t.Fatalf("unchanged rejected rule must stay rejected with decision_id=%s, got %+v", out1.Decision.ID, savedOut.Rules[1])
	}
	// 修改后的只存档规则归属用户
	if savedOut.Rules[2].CreatedBy != "user" || savedOut.Rules[2].HasWake {
		t.Fatalf("modified archive rule unexpected: %+v", savedOut.Rules[2])
	}
	// 用户新增的唤醒规则直接批准生效
	if savedOut.Rules[3].ApprovalState != store.HookRuleApproved || savedOut.Rules[3].CreatedBy != "user" || savedOut.Rules[3].DecisionID != "" {
		t.Fatalf("user-added wake rule must be directly approved: %+v", savedOut.Rules[3])
	}

	// 3. 原待批准决策仍能正常批准生效（decision_id 没丢）
	e.answerDecision(pendingDec.Code, true)
	afterApprove, _ := e.st.ListHookRules(e.ctx, hv.ID)
	if afterApprove[0].ApprovalState != store.HookRuleApproved {
		t.Fatalf("approving preserved decision should approve rule 0, got %+v", afterApprove[0])
	}

	// 4. 用户直接修改被拒规则（P1 → P1+）→ 视为用户改动，直接批准生效
	resp, data = e.doWeb(http.MethodPut, "/api/hooks/"+hv.ID+"/rules", map[string]any{
		"rules": []map[string]any{
			{"event_type": "crash", "level": "P0", "level_gte": false, "actions": []string{store.HookActWakePM}},
			{"event_type": "bug", "level": "P1", "level_gte": true, "actions": []string{store.HookActWakeAide}},
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user modify rejected rule failed: %d %s", resp.StatusCode, string(data))
	}
	var modOut struct {
		Rules []store.HookRule `json:"rules"`
	}
	_ = json.Unmarshal(data, &modOut)
	if modOut.Rules[0].ApprovalState != store.HookRuleApproved {
		t.Fatalf("rule 0 should remain approved: %+v", modOut.Rules[0])
	}
	if modOut.Rules[1].ApprovalState != store.HookRuleApproved || modOut.Rules[1].CreatedBy != "user" || modOut.Rules[1].DecisionID != "" {
		t.Fatalf("user-modified wake rule must become directly approved: %+v", modOut.Rules[1])
	}
}

func TestHookViewURLAndCompleteness(t *testing.T) {
	e := newHookTestEnv(t)

	// 1. 待批准地址尚无 token：url 为空，url_complete=false
	resp, data := e.doAgent(http.MethodPost, "/api/agent/hooks/request", map[string]any{
		"session_key": e.pmKey,
		"source":      "url-check",
		"name":        "地址检查",
		"reason":      "验证完整地址与相对路径",
		"types":       []store.HookEventType{{Name: "ping", Desc: "测试"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("request hook failed: %d %s", resp.StatusCode, string(data))
	}
	var reqOut struct {
		Hook     HookView       `json:"hook"`
		Decision store.Decision `json:"decision"`
	}
	_ = json.Unmarshal(data, &reqOut)
	if reqOut.Hook.URL != "" || reqOut.Hook.URLComplete {
		t.Fatalf("pending hook want empty url & url_complete=false, got url=%q complete=%v", reqOut.Hook.URL, reqOut.Hook.URLComplete)
	}

	// 2. 批准后、未配 public_url：回相对路径 /in/<token> 且 url_complete=false
	e.answerDecision(reqOut.Decision.Code, true)
	resp, data = e.doWeb(http.MethodGet, "/api/hooks/"+reqOut.Hook.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get hook failed: %d %s", resp.StatusCode, string(data))
	}
	if !strings.Contains(string(data), `"url_complete":false`) {
		t.Fatalf("expected explicit url_complete:false in json: %s", string(data))
	}
	var hvNoBase HookView
	_ = json.Unmarshal(data, &hvNoBase)
	if hvNoBase.URL != "/in/"+hvNoBase.Token || hvNoBase.URLComplete {
		t.Fatalf("without public_url want relative /in/<token> & url_complete=false, got url=%q complete=%v", hvNoBase.URL, hvNoBase.URLComplete)
	}
	if hvNoBase.URLHint != protocol.PublicURLHookHint {
		t.Fatalf("without public_url want url_hint=%q, got %q", protocol.PublicURLHookHint, hvNoBase.URLHint)
	}
	// Agent 接口同样返回 url_hint（单个与列表一致）
	resp, data = e.doAgent(http.MethodGet, "/api/agent/hooks/url-check?session_key="+e.pmKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent get hook failed: %d %s", resp.StatusCode, string(data))
	}
	var agentNoBase HookView
	_ = json.Unmarshal(data, &agentNoBase)
	if agentNoBase.URL != "/in/"+hvNoBase.Token || agentNoBase.URLComplete || agentNoBase.URLHint != protocol.PublicURLHookHint {
		t.Fatalf("agent get without public_url mismatch: url=%q complete=%v hint=%q", agentNoBase.URL, agentNoBase.URLComplete, agentNoBase.URLHint)
	}
	resp, data = e.doAgent(http.MethodGet, "/api/agent/hooks?session_key="+e.pmKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent list hooks failed: %d %s", resp.StatusCode, string(data))
	}
	var agentListNoBase struct {
		Hooks     []HookView `json:"hooks"`
		PublicURL string     `json:"public_url"`
		URLHint   string     `json:"url_hint"`
	}
	_ = json.Unmarshal(data, &agentListNoBase)
	if agentListNoBase.PublicURL != "" || agentListNoBase.URLHint != protocol.PublicURLHookHint || len(agentListNoBase.Hooks) != 1 || agentListNoBase.Hooks[0].URLHint != protocol.PublicURLHookHint {
		t.Fatalf("agent list without public_url mismatch: %+v", agentListNoBase)
	}
	if got := e.h.deviceConfig(Settings{}).PublicURL; got != "" {
		t.Fatalf("empty settings deviceConfig.PublicURL want empty, got %q", got)
	}

	// 3. 配了 public_url 后：回完整地址且 url_complete=true、无 url_hint（单个与列表接口一致）
	resp, data = e.doWeb(http.MethodPut, "/api/settings", map[string]any{
		"public_url":       "https://ks.example.com/",
		"summary_base_url": "",
		"summary_model":    "",
		"notify_default":   map[string]any{},
		"ai":               map[string]any{},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("set public_url failed: %d %s", resp.StatusCode, string(data))
	}
	if s, err := e.h.Settings(context.Background()); err != nil || e.h.deviceConfig(s).PublicURL != "https://ks.example.com" {
		t.Fatalf("deviceConfig.PublicURL mismatch: err=%v got=%q", err, e.h.deviceConfig(s).PublicURL)
	}
	resp, data = e.doWeb(http.MethodGet, "/api/hooks/"+reqOut.Hook.ID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get hook with public_url failed: %d %s", resp.StatusCode, string(data))
	}
	var hvFull HookView
	_ = json.Unmarshal(data, &hvFull)
	wantURL := "https://ks.example.com/in/" + hvNoBase.Token
	if hvFull.URL != wantURL || !hvFull.URLComplete || hvFull.URLHint != "" {
		t.Fatalf("with public_url want url=%q complete=true empty hint, got url=%q complete=%v hint=%q", wantURL, hvFull.URL, hvFull.URLComplete, hvFull.URLHint)
	}
	resp, data = e.doAgent(http.MethodGet, "/api/agent/hooks?session_key="+e.pmKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agent list hooks with public_url failed: %d %s", resp.StatusCode, string(data))
	}
	var agentListFull struct {
		Hooks     []HookView `json:"hooks"`
		PublicURL string     `json:"public_url"`
		URLHint   string     `json:"url_hint"`
	}
	_ = json.Unmarshal(data, &agentListFull)
	if agentListFull.PublicURL != "https://ks.example.com" || agentListFull.URLHint != "" || len(agentListFull.Hooks) != 1 || agentListFull.Hooks[0].URL != wantURL || !agentListFull.Hooks[0].URLComplete || agentListFull.Hooks[0].URLHint != "" {
		t.Fatalf("agent list with public_url mismatch: %+v", agentListFull)
	}
	resp, data = e.doWeb(http.MethodGet, "/api/hooks?project="+e.projID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list hooks failed: %d %s", resp.StatusCode, string(data))
	}
	var listOut struct {
		Hooks     []HookView `json:"hooks"`
		PublicURL string     `json:"public_url"`
		URLHint   string     `json:"url_hint"`
	}
	_ = json.Unmarshal(data, &listOut)
	if len(listOut.Hooks) != 1 || listOut.Hooks[0].URL != wantURL || !listOut.Hooks[0].URLComplete || listOut.PublicURL != "https://ks.example.com" || listOut.URLHint != "" {
		t.Fatalf("list hooks mismatch: %+v", listOut)
	}
}

// R-559：自动生成的开通申请 / 唤醒规则审批带「批准 / 拒绝」选项，网页只给结论不给正文也能作答；
// options 为 null 的旧决策读取时补齐，同样能直接作答。
func TestHookAutoApprovalAnswerWithoutText(t *testing.T) {
	e := newHookTestEnv(t)
	answerBare := func(ref, verdict string) {
		t.Helper()
		resp, data := e.doWeb(http.MethodPost, "/api/decisions/answers", map[string]any{
			"answers": []map[string]any{{"ref": ref, "answer": "", "verdict": verdict, "reject": verdict == store.VerdictRejected}},
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("answer %s status=%d body=%s", ref, resp.StatusCode, string(data))
		}
	}
	req := func(slug string) store.Decision {
		t.Helper()
		resp, data := e.doAgent(http.MethodPost, "/api/agent/hooks/request", map[string]any{
			"session_key": e.pmKey, "source": slug, "name": "测试来源-" + slug, "reason": "测试",
			"types": []store.HookEventType{{Name: "crash", Desc: "崩溃", Levels: []string{"P0"}}}, "rate_limit_per_min": 60,
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request: %d %s", resp.StatusCode, string(data))
		}
		var out struct {
			Decision store.Decision `json:"decision"`
		}
		_ = json.Unmarshal(data, &out)
		if len(out.Decision.Options) != 2 || out.Decision.Options[0] != "批准" || out.Decision.Options[1] != "拒绝" {
			t.Fatalf("options = %v", out.Decision.Options)
		}
		return out.Decision
	}
	d1 := req("bare-a")
	answerBare(d1.Code, store.VerdictApproved)
	got, _ := e.st.GetDecision(e.ctx, d1.ID)
	if got.Answer != "批准" || got.Verdict != store.VerdictApproved {
		t.Fatalf("answer=%q verdict=%q", got.Answer, got.Verdict)
	}
	d2 := req("bare-b")
	answerBare(d2.Code, store.VerdictRejected)
	got, _ = e.st.GetDecision(e.ctx, d2.ID)
	if got.Answer != "拒绝" || got.Verdict != store.VerdictRejected {
		t.Fatalf("answer=%q verdict=%q", got.Answer, got.Verdict)
	}

	// 唤醒规则审批
	hv, _ := e.createAndApproveHook("bare-rule", []store.HookEventType{{Name: "crash", Desc: "崩溃", Levels: []string{"P0"}}}, store.HookAttachmentPolicy{}, 60)
	resp, data := e.doAgent(http.MethodPut, "/api/agent/hooks/"+hv.Slug+"/rules", map[string]any{
		"session_key": e.pmKey, "reason": "唤醒",
		"rules": []map[string]any{{"event_type": "crash", "level": "P0", "actions": []string{store.HookActWakePM}}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rules: %d %s", resp.StatusCode, string(data))
	}
	var ro struct {
		Decision *store.Decision `json:"decision"`
	}
	_ = json.Unmarshal(data, &ro)
	if ro.Decision == nil || len(ro.Decision.Options) != 2 {
		t.Fatalf("rule decision = %+v", ro.Decision)
	}
	answerBare(ro.Decision.Code, store.VerdictApproved)

	// 旧数据：options 存成 null
	d3 := req("bare-c")
	if _, err := e.st.DB().ExecContext(e.ctx, `UPDATE decisions SET options = 'null' WHERE id = ?`, d3.ID); err != nil {
		t.Fatal(err)
	}
	old, _ := e.st.GetDecision(e.ctx, d3.ID)
	if len(old.Options) != 2 {
		t.Fatalf("legacy options = %v", old.Options)
	}
	answerBare(d3.Code, store.VerdictApproved)
}
