package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/fsperm"
	"github.com/NekroAI/kitestring/internal/store"
	"github.com/NekroAI/kitestring/internal/summary"
)

// TestSummaryKeySealingAndAAD 覆盖摘要 API Key 的密文格式、secret.key 权限、固定 AAD 绑定、损坏密文与旧明文识别（R-439）。
func TestSummaryKeySealingAndAAD(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "secret.key")
	h := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.SetSecretKeyFile(keyPath)

	// 空值原样返回
	if got, err := h.sealSummaryKey(""); err != nil || got != "" {
		t.Fatalf("空值加密应返回空串：%q %v", got, err)
	}
	if plain, legacy, err := h.openSummaryKey(""); err != nil || plain != "" || legacy {
		t.Fatalf("空值解密不对：%q %v %v", plain, legacy, err)
	}

	const sampleKey = "sk-deepseek-unit-0123456789"
	sealed, err := h.sealSummaryKey(sampleKey)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sealed, secretCipherV1) || strings.Contains(sealed, sampleKey) {
		t.Fatalf("密文应以 v1: 开头且不含明文：%s", sealed)
	}
	if private, err := fsperm.IsPrivate(keyPath); err != nil || !private {
		t.Fatalf("主密钥文件应为 0600 仅本人可读写：%v %v", private, err)
	}

	// 正常解密
	plain, legacy, err := h.openSummaryKey(sealed)
	if err != nil || legacy || plain != sampleKey {
		t.Fatalf("解密不对：%q legacy=%v err=%v", plain, legacy, err)
	}

	// 重开 Hub 复用同一 secret.key
	h2 := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h2.SetSecretKeyFile(keyPath)
	if plain, legacy, err := h2.openSummaryKey(sealed); err != nil || legacy || plain != sampleKey {
		t.Fatalf("重开 Hub 应能解开：%q legacy=%v err=%v", plain, legacy, err)
	}

	// 错误 AAD（其它凭据密文挪过来）应解不开
	wrongAAD, err := h.sealSecret("S1", map[string]string{summaryKeyField: sampleKey})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.openSummaryKey(wrongAAD); err != errSecretUnreadable {
		t.Fatalf("不同 AAD 的密文应解不开：%v", err)
	}

	// 相同 AAD 但缺字段（结构损坏）应解不开
	missingField, err := h.sealSecret(summaryKeyAAD, map[string]string{"other": sampleKey})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.openSummaryKey(missingField); err != errSecretUnreadable {
		t.Fatalf("缺少 api_key 字段的密文应解不开：%v", err)
	}

	// 损坏的 v1: 密文应解不开
	for _, bad := range []string{"v1:!!!not-base64!!!", "v1:AAAA", sealed[:len(sealed)-2] + "XX"} {
		if _, _, err := h.openSummaryKey(bad); err != errSecretUnreadable {
			t.Fatalf("损坏密文 %q 应返回 errSecretUnreadable，实际 %v", bad, err)
		}
	}

	// 主密钥更换应解不开
	h3 := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h3.SetSecretKeyFile(filepath.Join(dir, "other.key"))
	if _, _, err := h3.openSummaryKey(sealed); err != errSecretUnreadable {
		t.Fatalf("主密钥更换后应解不开：%v", err)
	}

	// 旧明文（非 v1: 前缀）应识别为 legacy=true 并可用
	if plain, legacy, err := h.openSummaryKey("sk-legacy-plain-9999"); err != nil || !legacy || plain != "sk-legacy-plain-9999" {
		t.Fatalf("旧明文识别不对：%q legacy=%v err=%v", plain, legacy, err)
	}
}

// TestSummaryKeySaveReadAndNoPlaintextInDB 验证密文落库、数据库文件无明文、更新与清空（R-439）。
func TestSummaryKeySaveReadAndNoPlaintextInDB(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "hub.db")
	keyPath := filepath.Join(dir, "secret.key")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.SetSecretKeyFile(keyPath)
	ctx := t.Context()

	const key1 = "sk-deepseek-dbtest-111111"
	const key2 = "sk-deepseek-dbtest-222222"

	s := Settings{
		PublicURL: "https://ks.example",
		Summary:   summary.Config{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", APIKey: key1},
	}
	if err := h.SaveSettings(ctx, s); err != nil {
		t.Fatal(err)
	}

	// settings 表中必须是 v1: 密文，不含明文
	rawJSON, err := st.GetSetting(ctx, settingsKey)
	if err != nil {
		t.Fatal(err)
	}
	var stored Settings
	if err := json.Unmarshal([]byte(rawJSON), &stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored.Summary.APIKey, secretCipherV1) || strings.Contains(rawJSON, key1) {
		t.Fatalf("settings 表不应落明文：%s", rawJSON)
	}

	// checkpoint 后检查原始数据库与 WAL 文件无明文
	if _, err := st.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"hub.db", "hub.db-wal"} {
		b, _ := os.ReadFile(filepath.Join(dir, f))
		if strings.Contains(string(b), key1) {
			t.Fatalf("%s 原始字节里出现了明文", f)
		}
	}

	// 重启后用同一 secret.key 读取应能还原明文
	h2 := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h2.SetSecretKeyFile(keyPath)
	got, err := h2.Settings(ctx)
	if err != nil || got.Summary.APIKey != key1 {
		t.Fatalf("重开读取不对：%q err=%v", got.Summary.APIKey, err)
	}

	// 更新为新 Key
	got.Summary.APIKey = key2
	if err := h2.SaveSettings(ctx, got); err != nil {
		t.Fatal(err)
	}
	got2, err := h2.Settings(ctx)
	if err != nil || got2.Summary.APIKey != key2 {
		t.Fatalf("更新后读取不对：%q err=%v", got2.Summary.APIKey, err)
	}

	// 清空 Key
	got2.Summary.APIKey = ""
	if err := h2.SaveSettings(ctx, got2); err != nil {
		t.Fatal(err)
	}
	rawCleared, _ := st.GetSetting(ctx, settingsKey)
	var storedCleared Settings
	_ = json.Unmarshal([]byte(rawCleared), &storedCleared)
	if storedCleared.Summary.APIKey != "" {
		t.Fatalf("清空后数据库应存空串，实际 %q", storedCleared.Summary.APIKey)
	}
	got3, err := h2.Settings(ctx)
	if err != nil || got3.Summary.APIKey != "" {
		t.Fatalf("清空后读取应为空串：%q err=%v", got3.Summary.APIKey, err)
	}
}

// TestSummaryKeyLegacyMigrationOnStart 验证旧明文读取兼容、启动自动迁移为密文并清理 SQLite 页面残留（R-439）。
func TestSummaryKeyLegacyMigrationOnStart(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "hub.db")
	keyPath := filepath.Join(dir, "secret.key")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := t.Context()
	const legacyKey = "sk-deepseek-legacy-plain-888888"
	legacyJSON, _ := json.Marshal(Settings{
		PublicURL: "https://ks.legacy",
		Summary:   summary.Config{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", APIKey: legacyKey},
	})
	if err := st.SetSetting(ctx, settingsKey, string(legacyJSON)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}

	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.SetSecretKeyFile(keyPath)

	// 迁移前：读取直接可用，且脱敏器也能识别并隐去旧明文
	got, err := h.Settings(ctx)
	if err != nil || got.Summary.APIKey != legacyKey {
		t.Fatalf("迁移前读取旧明文失败：%q err=%v", got.Summary.APIKey, err)
	}
	if red := h.redactText("leak "+legacyKey, nil); strings.Contains(red, legacyKey) || !strings.Contains(red, SecretRedacted) {
		t.Fatalf("迁移前旧明文也应参与脱敏：%s", red)
	}

	// 启动迁移：转密文 + VACUUM + wal_checkpoint
	h.migrateSummaryKey(ctx)

	rawAfter, err := st.GetSetting(ctx, settingsKey)
	if err != nil {
		t.Fatal(err)
	}
	var stored Settings
	if err := json.Unmarshal([]byte(rawAfter), &stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored.Summary.APIKey, secretCipherV1) || strings.Contains(rawAfter, legacyKey) {
		t.Fatalf("迁移后 settings 表应为密文且无明文：%s", rawAfter)
	}
	gotAfter, err := h.Settings(ctx)
	if err != nil || gotAfter.Summary.APIKey != legacyKey {
		t.Fatalf("迁移后读取应仍返回原明文：%q err=%v", gotAfter.Summary.APIKey, err)
	}
	// 数据库原始文件与 WAL 均不应再有旧明文残留（VACUUM 清理 freeblock）
	for _, f := range []string{"hub.db", "hub.db-wal"} {
		b, _ := os.ReadFile(filepath.Join(dir, f))
		if strings.Contains(string(b), legacyKey) {
			t.Fatalf("迁移后 %s 仍残留旧明文", f)
		}
	}
}

// TestSummaryKeyWebAPIAndUnreadableRecovery 验证设置页接口不泄密、旧明文保存自动迁移、改其它设置不破坏密文、密文损坏优雅降级与恢复（R-439）。
func TestSummaryKeyWebAPIAndUnreadableRecovery(t *testing.T) {
	e := newShareEnv(t)
	e.h.SetSecretKeyFile(filepath.Join(t.TempDir(), "secret.key"))

	baseBody := func(extra map[string]any) map[string]any {
		m := map[string]any{
			"public_url":       "https://ks.example",
			"ai":               map[string]any{},
			"summary_base_url": "",
			"summary_model":    "",
			"notify_default":   map[string]any{},
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	rawCall := func(method, path string, body any) (int, string) {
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
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. 写入旧明文，通过 PUT /api/settings 修改其它字段（不传 summary_api_key）应自动迁移为密文且不丢失
	const legacyKey = "sk-deepseek-web-legacy-7777"
	legacyJSON, _ := json.Marshal(Settings{
		PublicURL: "https://old.example",
		Summary:   summary.Config{BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", APIKey: legacyKey},
	})
	if err := e.st.SetSetting(e.ctx, settingsKey, string(legacyJSON)); err != nil {
		t.Fatal(err)
	}
	code, respBody := rawCall("PUT", "/api/settings", baseBody(map[string]any{
		"public_url":       "https://new.example",
		"summary_base_url": "https://api.deepseek.com/v1",
		"summary_model":    "deepseek-chat",
	}))
	if code != 200 {
		t.Fatalf("PUT /api/settings 失败 %d：%s", code, respBody)
	}
	if strings.Contains(respBody, legacyKey) || strings.Contains(respBody, secretCipherV1) {
		t.Fatalf("PUT /api/settings 响应绝不应包含明文或密文 Key：%s", respBody)
	}
	var sv SettingsView
	_ = json.Unmarshal([]byte(respBody), &sv)
	if !sv.SummaryKeySet {
		t.Fatalf("应返回 summary_api_key_set=true")
	}
	rawDB, _ := e.st.GetSetting(e.ctx, settingsKey)
	if strings.Contains(rawDB, legacyKey) || !strings.Contains(rawDB, secretCipherV1) {
		t.Fatalf("保存其它设置后应已迁移为密文：%s", rawDB)
	}
	if s, err := e.h.Settings(e.ctx); err != nil || s.Summary.APIKey != legacyKey {
		t.Fatalf("迁移后解密值应不变：%q err=%v", s.Summary.APIKey, err)
	}

	// 2. GET /api/settings 不返回明文或密文
	code, getBody := rawCall("GET", "/api/settings", nil)
	if code != 200 || strings.Contains(getBody, legacyKey) || strings.Contains(getBody, secretCipherV1) {
		t.Fatalf("GET /api/settings 响应异常(%d)：%s", code, getBody)
	}

	// 3. POST /api/settings/test-summary 发送解密后的 Bearer Key；若上游报错回显了 Key，响应中必须脱敏
	var gotAuth string
	failEcho := false
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if failEcho {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("invalid api key: " + legacyKey))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"已完成配置校验"}}]}`))
	}))
	defer mockLLM.Close()

	code, _ = rawCall("PUT", "/api/settings", baseBody(map[string]any{
		"summary_base_url": mockLLM.URL + "/v1",
		"summary_model":    "deepseek-chat",
	}))
	if code != 200 {
		t.Fatalf("更新 mock base_url 失败：%d", code)
	}
	code, testBody := rawCall("POST", "/api/settings/test-summary", nil)
	if code != 200 || gotAuth != "Bearer "+legacyKey {
		t.Fatalf("test-summary 应带解密后的 Key：code=%d auth=%q body=%s", code, gotAuth, testBody)
	}
	failEcho = true
	code, errBody := rawCall("POST", "/api/settings/test-summary", nil)
	if code != 502 || strings.Contains(errBody, legacyKey) || !strings.Contains(errBody, SecretRedacted) {
		t.Fatalf("test-summary 错误响应应脱敏 Key：code=%d body=%s", code, errBody)
	}

	// 4. 主密钥更换（密文损坏/不可解密）时：
	//    - GET /api/settings 正常返回 200 且 summary_api_key_set=false
	//    - test-summary 返回 422 提示重填，不把密文发给上游
	//    - 修改其它设置不破坏已有密文
	//    - 重新提交新 summary_api_key 可恢复
	beforeCipher, _ := e.st.GetSetting(e.ctx, settingsKey)
	var beforeSettings Settings
	_ = json.Unmarshal([]byte(beforeCipher), &beforeSettings)

	e.h.SetSecretKeyFile(filepath.Join(t.TempDir(), "rotated.key"))

	code, getBody = rawCall("GET", "/api/settings", nil)
	if code != 200 {
		t.Fatalf("密文无法解密时 GET /api/settings 不应报错：%d %s", code, getBody)
	}
	_ = json.Unmarshal([]byte(getBody), &sv)
	if sv.SummaryKeySet {
		t.Fatalf("密文无法解密时 summary_api_key_set 应为 false")
	}

	gotAuth = ""
	code, _ = rawCall("POST", "/api/settings/test-summary", nil)
	if code != 422 || gotAuth != "" {
		t.Fatalf("密文无法解密时 test-summary 应返回 422 且不发上游请求：code=%d auth=%q", code, gotAuth)
	}

	code, _ = rawCall("PUT", "/api/settings", baseBody(map[string]any{
		"public_url":       "https://keep-cipher.example",
		"summary_base_url": mockLLM.URL + "/v1",
		"summary_model":    "deepseek-chat",
	}))
	if code != 200 {
		t.Fatalf("密文无法解密时改其它设置不应失败：%d", code)
	}
	afterOtherRaw, _ := e.st.GetSetting(e.ctx, settingsKey)
	var afterOther Settings
	_ = json.Unmarshal([]byte(afterOtherRaw), &afterOther)
	if afterOther.Summary.APIKey != beforeSettings.Summary.APIKey {
		t.Fatalf("改其它设置不应破坏已有密文：got=%q want=%q", afterOther.Summary.APIKey, beforeSettings.Summary.APIKey)
	}

	// 重新填入新 Key 恢复
	const recoveredKey = "sk-deepseek-recovered-3333"
	code, recBody := rawCall("PUT", "/api/settings", baseBody(map[string]any{
		"summary_base_url": mockLLM.URL + "/v1",
		"summary_model":    "deepseek-chat",
		"summary_api_key":  recoveredKey,
	}))
	if code != 200 || strings.Contains(recBody, recoveredKey) || strings.Contains(recBody, secretCipherV1) {
		t.Fatalf("重填新 Key 失败或泄露：%d %s", code, recBody)
	}
	_ = json.Unmarshal([]byte(recBody), &sv)
	if !sv.SummaryKeySet {
		t.Fatalf("重填新 Key 后 summary_api_key_set 应为 true")
	}
	if s, err := e.h.Settings(e.ctx); err != nil || s.Summary.APIKey != recoveredKey {
		t.Fatalf("重填新 Key 后解密不对：%q err=%v", s.Summary.APIKey, err)
	}
}

// TestSummaryKeyRedactorLifecycle 验证 summary_api_key 在写入、更新、清空以及与凭据共存时的全局脱敏同步（R-439）。
func TestSummaryKeyRedactorLifecycle(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.SetSecretKeyFile(filepath.Join(dir, "secret.key"))
	ctx := t.Context()

	// 初始无凭据无摘要 Key
	if r := h.currentRedactor(); r != nil {
		t.Fatalf("初始应无脱敏器")
	}

	const key1 = "sk-redact-first-111111"
	const key2 = "sk-redact-second-222222"

	// 1. 写入 key1 后自动进入脱敏器（覆盖 redactText、redactBytes、withRedact）
	if err := h.SaveSettings(ctx, Settings{Summary: summary.Config{APIKey: key1}}); err != nil {
		t.Fatal(err)
	}
	if got := h.redactText("err: "+key1, nil); strings.Contains(got, key1) || !strings.Contains(got, SecretRedacted) {
		t.Fatalf("redactText 应隐去 key1：%s", got)
	}
	if got := string(h.redactBytes([]byte(`{"msg":"` + key1 + `"}`))); strings.Contains(got, key1) || !strings.Contains(got, SecretRedacted) {
		t.Fatalf("redactBytes 应隐去 key1：%s", got)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/echo", nil)
	h.withRedact(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"` + key1 + `"}`))
	})).ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), key1) || !strings.Contains(rec.Body.String(), SecretRedacted) {
		t.Fatalf("withRedact 应隐去 key1：%s", rec.Body.String())
	}

	// 2. 更新为 key2 后同步刷新脱敏器
	if err := h.SaveSettings(ctx, Settings{Summary: summary.Config{APIKey: key2}}); err != nil {
		t.Fatal(err)
	}
	if got := h.redactText("err: "+key2, nil); strings.Contains(got, key2) || !strings.Contains(got, SecretRedacted) {
		t.Fatalf("更新后应隐去 key2：%s", got)
	}
	if got := h.redactText("old: "+key1, nil); !strings.Contains(got, key1) {
		t.Fatalf("更新后旧 key1 已从脱敏器移除：%s", got)
	}

	// 3. 同时有常规凭据时，清空 summary_api_key 仅移除摘要 Key，不影响凭据脱敏
	const secVal = "vault-token-secret-9999"
	x, err := st.CreateSecret(ctx, store.Secret{Name: "甲", Fields: []store.SecretField{{Env: "TOKEN", Label: "Token", Filled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	if x.Cipher, err = h.sealSecret(x.ID, map[string]string{"TOKEN": secVal}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSecret(ctx, x); err != nil {
		t.Fatal(err)
	}
	h.refreshRedactor(ctx)

	if got := h.redactText(key2+" "+secVal, nil); strings.Contains(got, key2) || strings.Contains(got, secVal) {
		t.Fatalf("两者应同时脱敏：%s", got)
	}

	// 清空 summary_api_key
	if err := h.SaveSettings(ctx, Settings{}); err != nil {
		t.Fatal(err)
	}
	if got := h.redactText(key2+" "+secVal, nil); !strings.Contains(got, key2) || strings.Contains(got, secVal) {
		t.Fatalf("清空摘要 Key 后应不再隐去 key2、继续隐去常规凭据：%s", got)
	}
}
