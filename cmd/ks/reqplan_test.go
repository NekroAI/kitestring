package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestReqList(t *testing.T) {
	var gotPath string
	var gotQuery url.Values
	startFakeDaemonSock(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		if r.URL.Path != "/agent/requirements" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"requirements": []map[string]any{
				{
					"code":              "R-637",
					"title":             "ks 命令行好用一点",
					"detail":            "很长的说明正文不应该出现在默认单行列表里",
					"acceptance":        "很长的验收标准也不该出现在默认单行列表里",
					"status":            "in_progress",
					"priority":          "P2",
					"project_name":      "kitestring",
					"plan_code":         "P-12",
					"stage_seq":         2,
					"pending_decisions": 1,
				},
				{
					"code":         "R-638",
					"title":        "设计稿评审",
					"status":       "blocked",
					"priority":     "P1",
					"kind":         "design",
					"blocked_on":   "D-100",
					"project_name": "other-proj",
				},
			},
			"statuses": []string{"draft", "ready", "in_progress", "blocked", "review", "done", "shelved"},
		})
	})

	// 1. 默认一行一条：包含编号、状态、优先级、标题，不含长说明，不重复展示项目名
	out, err := captureStdout(t, func() error {
		return runReq([]string{"list", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks req list 失败：%v", err)
	}
	if gotPath != "/agent/requirements" || gotQuery.Get("session_key") != "claude:cli-1" {
		t.Fatalf("请求不对：path=%s query=%v", gotPath, gotQuery)
	}
	for _, want := range []string{
		"共 2 条（详情用 ks req get <编号>，完整 JSON 加 --json）：",
		"R-637 [进行中] P2 ks 命令行好用一点（P-12 阶段 2 · 1 个待决）",
		"R-638 [受阻] P1 设计稿评审（设计 · 等待 D-100）",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q：\n%s", want, out)
		}
	}
	if strings.Contains(out, "很长的说明正文") || strings.Contains(out, "kitestring") {
		t.Fatalf("默认输出不应含长说明或单项目名：\n%s", out)
	}

	// 2. --status 逗号与重复筛选 + --all 显示项目名
	outAll, err := captureStdout(t, func() error {
		return runReq([]string{"list", "--status", "ready,in_progress", "--status", "blocked", "--all", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks req list --status --all 失败：%v", err)
	}
	wantStatuses := []string{"ready", "in_progress", "blocked"}
	if !reflect.DeepEqual(gotQuery["status"], wantStatuses) || gotQuery.Get("all") != "true" {
		t.Fatalf("查询参数不对：%v", gotQuery)
	}
	if !strings.Contains(outAll, "kitestring") || !strings.Contains(outAll, "other-proj") {
		t.Fatalf("--all 输出应带项目名：\n%s", outAll)
	}

	// 3. --json 输出和原来一样的全量 JSON
	outJSON, err := captureStdout(t, func() error {
		return runReq([]string{"list", "--json", "--status", "in_progress", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks req list --json 失败：%v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(outJSON), &parsed); err != nil {
		t.Fatalf("--json 不是合法 JSON：%v\n%s", err, outJSON)
	}
	if !strings.Contains(outJSON, "很长的说明正文") || parsed["statuses"] == nil {
		t.Fatalf("--json 应输出全量 JSON：\n%s", outJSON)
	}

	// 4. 位置参数报错提示改用 --status
	if err := runReq([]string{"list", "ready"}); err == nil || !strings.Contains(err.Error(), "--status") {
		t.Fatalf("位置参数应报错并提示 --status，got: %v", err)
	}
}

func TestPlanList(t *testing.T) {
	var gotPath string
	var gotQuery url.Values
	startFakeDaemonSock(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		if r.URL.Path != "/agent/plans" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"plans": []map[string]any{
				{
					"code":         "P-12",
					"title":        "命令行体验优化",
					"goal":         "让 CLI 更省上下文",
					"status":       "active",
					"created_by":   "agent",
					"current":      2,
					"project_name": "kitestring",
					"stages": []map[string]any{
						{"seq": 1, "title": "梳理", "status": "passed"},
						{"seq": 2, "title": "核心实现", "status": "active"},
						{"seq": 3, "title": "收尾", "status": "locked"},
					},
				},
				{
					"code":         "P-11",
					"title":        "访客讨论上线",
					"status":       "done",
					"created_by":   "agent",
					"current":      0,
					"project_name": "kitestring",
					"stages": []map[string]any{
						{"seq": 1, "title": "原型", "status": "passed"},
						{"seq": 2, "title": "上线", "status": "passed"},
					},
				},
				{
					"code":         "P-10",
					"title":        "待改方案",
					"status":       "draft",
					"created_by":   "agent",
					"returned":     true,
					"current":      1,
					"project_name": "other-proj",
					"stages": []map[string]any{
						{"seq": 1, "title": "阶段一", "status": "locked"},
					},
				},
			},
		})
	})

	// 1. 默认一行一条：编号 / 状态 / 标题 / 当前阶段
	out, err := captureStdout(t, func() error {
		return runPlan([]string{"list", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks plan list 失败：%v", err)
	}
	if gotPath != "/agent/plans" || gotQuery.Get("session_key") != "claude:cli-1" {
		t.Fatalf("请求不对：path=%s query=%v", gotPath, gotQuery)
	}
	for _, want := range []string{
		"共 3 条（详情用 ks plan get <编号>，完整 JSON 加 --json）：",
		"P-12 [进行中] 命令行体验优化 · 阶段 2/3「核心实现」（进行中）",
		"P-11 [已完成] 访客讨论上线 · 全部 2 个阶段已通过",
		"P-10 [已退回] 待改方案 · 阶段 1/1「阶段一」（未解锁）",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("输出缺少 %q：\n%s", want, out)
		}
	}

	// 2. --status + --all
	outAll, err := captureStdout(t, func() error {
		return runPlan([]string{"list", "--status", "draft,active", "--all", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks plan list --status --all 失败：%v", err)
	}
	if !reflect.DeepEqual(gotQuery["status"], []string{"draft", "active"}) || gotQuery.Get("all") != "true" {
		t.Fatalf("查询参数不对：%v", gotQuery)
	}
	if !strings.Contains(outAll, "other-proj") {
		t.Fatalf("--all 应带项目名：\n%s", outAll)
	}

	// 3. --json 输出原始 JSON
	outJSON, err := captureStdout(t, func() error {
		return runPlan([]string{"list", "--json", "--session", "claude:cli-1"})
	})
	if err != nil {
		t.Fatalf("ks plan list --json 失败：%v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(outJSON), &parsed); err != nil {
		t.Fatalf("--json 不是合法 JSON：%v\n%s", err, outJSON)
	}
	if !strings.Contains(outJSON, "让 CLI 更省上下文") {
		t.Fatalf("--json 应包含完整计划字段：\n%s", outJSON)
	}

	// 4. 位置参数报错
	if err := runPlan([]string{"list", "P-12"}); err == nil || !strings.Contains(err.Error(), "--status") {
		t.Fatalf("位置参数应报错并提示 --status，got: %v", err)
	}
}
