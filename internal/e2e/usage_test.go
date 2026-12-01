package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 端到端验证 R-422：Codex 主会话与子任务 transcript 用量采集 -> Hub 落盘 device_id ->
// models.dev 同步与手动覆盖 -> /api/usage 与 /api/usage/drilldown 聚合查询。
func TestUsageDashboardAndCodexSubagentE2E(t *testing.T) {
	e := setup(t)

	priceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"openai": {
				"id": "openai",
				"models": {
					"gpt-6.1-sol": {"id": "gpt-6.1-sol", "cost": {"input": 2, "output": 10, "cache_write": 2.5, "cache_read": 0.1}}
				}
			}
		}`))
	}))
	defer priceSrv.Close()
	e.hub.SetPricingURL(priceSrv.URL)

	// 1. 触发一次 models.dev 同步
	var synced struct {
		Currency string `json:"currency"`
		Sync     struct {
			CatalogCount int `json:"catalog_count"`
		} `json:"sync"`
	}
	e.call("POST", "/api/token-prices/sync", nil, &synced)
	if synced.Sync.CatalogCount != 1 {
		t.Fatalf("同步模型数 = %d，期望 1", synced.Sync.CatalogCount)
	}

	// 2. 写入 Codex 主会话与派生子任务 rollout 文件，通过 hook 仅登记主会话
	now := time.Now().UTC()
	dayDir := filepath.Join(t.TempDir(), "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mainID := "01a29999-0000-7000-8000-000000000010"
	subID := "01a29999-0000-7000-8000-000000000011"
	tsStr := now.Add(-2 * time.Minute).Format(time.RFC3339Nano)
	mainPath := filepath.Join(dayDir, "rollout-main-"+mainID+".jsonl")
	subPath := filepath.Join(dayDir, "rollout-sub-"+subID+".jsonl")

	mainBody := fmt.Sprintf(
		`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"source":"cli"}}`+"\n"+
			`{"timestamp":%q,"type":"turn_context","payload":{"model":"gpt-6.1-sol"}}`+"\n"+
			`{"timestamp":%q,"type":"token_usage_record","payload":{"response_id":"resp_m1","usage":{"input_tokens":40000,"cached_input_tokens":30000,"cache_write_input_tokens":0,"output_tokens":2000}}}`+"\n",
		tsStr, mainID, tsStr, tsStr,
	)
	subBody := fmt.Sprintf(
		`{"timestamp":%q,"type":"session_meta","payload":{"id":%q,"source":{"subagent":{"thread_spawn":{"parent_thread_id":%q,"depth":1}}}}}`+"\n"+
			`{"timestamp":%q,"type":"turn_context","payload":{"model":"gpt-6.1-sol"}}`+"\n"+
			`{"timestamp":%q,"type":"token_usage_record","payload":{"response_id":"resp_s1","usage":{"input_tokens":15000,"cached_input_tokens":5000,"cache_write_input_tokens":0,"output_tokens":1000}}}`+"\n",
		tsStr, subID, mainID, tsStr, tsStr,
	)
	if err := os.WriteFile(mainPath, []byte(mainBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(subPath, []byte(subBody), 0o600); err != nil {
		t.Fatal(err)
	}

	hook(t, "codex", map[string]any{
		"hook_event_name": "SessionStart",
		"session_id":      mainID,
		"cwd":             t.TempDir(),
		"transcript_path": mainPath,
	})

	// 3. 等待 daemon 采集并上报至 Hub（usageEvery 为 15s，给足等待）
	type usageResp struct {
		Overview struct {
			FreshTokens     int64    `json:"fresh_tokens"`
			MainFreshTokens int64    `json:"main_fresh_tokens"`
			SubFreshTokens  int64    `json:"sub_fresh_tokens"`
			EstimatedCost   *float64 `json:"estimated_cost"`
		} `json:"overview"`
		Dimensions struct {
			Device []struct {
				Key   string `json:"key"`
				Label string `json:"label"`
			} `json:"device"`
			Harness []struct {
				Key             string `json:"key"`
				MainFreshTokens int64  `json:"main_fresh_tokens"`
				SubFreshTokens  int64  `json:"sub_fresh_tokens"`
			} `json:"harness"`
		} `json:"dimensions"`
	}
	var got usageResp
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		e.call("GET", "/api/usage?range=today", nil, &got)
		if got.Overview.MainFreshTokens == 12000 && got.Overview.SubFreshTokens == 11000 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if got.Overview.MainFreshTokens != 12000 || got.Overview.SubFreshTokens != 11000 || got.Overview.EstimatedCost == nil || *got.Overview.EstimatedCost <= 0 {
		t.Fatalf("Codex 主/子任务端到端用量聚合不对：%+v", got.Overview)
	}
	if len(got.Dimensions.Device) != 1 || got.Dimensions.Device[0].Label != "test-device" {
		t.Fatalf("设备维度落盘不对：%+v", got.Dimensions.Device)
	}

	// 4. 下钻查询验证子任务拆分
	var dd struct {
		Sessions []struct {
			SessionKey      string `json:"session_key"`
			MainFreshTokens int64  `json:"main_fresh_tokens"`
			SubFreshTokens  int64  `json:"sub_fresh_tokens"`
			SubagentCount   int    `json:"subagent_count"`
		} `json:"sessions"`
	}
	e.call("GET", "/api/usage/drilldown?range=today&dim=harness&key=codex", nil, &dd)
	if len(dd.Sessions) != 1 || dd.Sessions[0].SessionKey != "codex:"+mainID || dd.Sessions[0].SubagentCount != 1 || dd.Sessions[0].SubFreshTokens != 11000 {
		t.Fatalf("下钻会话主/子拆分不对：%+v", dd.Sessions)
	}
}
