package hub

import (
	"strings"
	"testing"

	"github.com/NekroAI/kitestring/internal/blocks"
	"github.com/NekroAI/kitestring/internal/store"
)

func TestPointsAnswerWithPointNotes(t *testing.T) {
	d := store.Decision{
		Code:     "D-99",
		Approval: true,
		Points: []blocks.Block{
			{
				ID:    "b1",
				Type:  blocks.Options,
				Title: "缓存策略",
				Items: []blocks.Item{{Label: "滑动 30 分钟", Recommended: true}, {Label: "固定 1 小时"}},
			},
			{
				ID:       "b2",
				Type:     blocks.Options,
				Title:    "清理旧数据",
				Approval: true,
				Items:    []blocks.Item{{Label: "批准", Recommended: true, Verdict: "approved"}, {Label: "拒绝", Verdict: "rejected"}},
			},
		},
	}

	got, err := pointsAnswer(d, []int{0, 1}, []string{"先在测试环境观察\n一天", "保留最近 7 天"}, "下周上线", false)
	if err != nil {
		t.Fatal(err)
	}
	want := "批准，按以下选择：\n1. 缓存策略 → 滑动 30 分钟（附言：先在测试环境观察 一天）\n2. 清理旧数据 → 拒绝（附言：保留最近 7 天）\n附言：下周上线"
	if got != want {
		t.Fatalf("pointsAnswer 输出不对：\ngot:\n%s\nwant:\n%s", got, want)
	}

	// 空逐点附言与老格式一致
	gotLegacy, err := pointsAnswer(d, []int{1, 0}, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gotLegacy, "（附言：") || strings.Contains(gotLegacy, "\n附言：") {
		t.Fatalf("无附言时不应带附言标记：\n%s", gotLegacy)
	}
}

func TestHardRuleChecksPointCaptionAndApproval(t *testing.T) {
	dCaption := store.Decision{
		Question: "本周配置调整",
		Points: []blocks.Block{
			{
				Type:    blocks.Options,
				Title:   "清理开关",
				Caption: "开启后会删除超过 30 天的历史数据",
				Items:   []blocks.Item{{Label: "开启"}, {Label: "关闭"}},
			},
		},
	}
	if w := unsureOf(dCaption); w != "删除" {
		t.Fatalf("unsureOf 应命中子点 caption 中的「删除」，得到 %q", w)
	}

	dApprovalPoint := store.Decision{
		Question: "发布前确认",
		Points: []blocks.Block{
			{
				Type:     blocks.Options,
				Title:    "同步切换流量",
				Approval: true,
				Items:    []blocks.Item{{Label: "批准", Recommended: true, Verdict: "approved"}, {Label: "拒绝", Verdict: "rejected"}},
			},
		},
	}
	if why := hardOf(dApprovalPoint); why == "" {
		t.Fatal("包含 approval 子点的决策应命中硬规则，不允许代答")
	}
}

func TestPointsAnswerWithPointRequirement(t *testing.T) {
	d := store.Decision{
		Code: "D-100",
		Points: []blocks.Block{
			{
				ID:          "b1",
				Type:        blocks.Options,
				Title:       "批准追加验收标准？",
				Approval:    true,
				Requirement: "R-468",
				Items:       []blocks.Item{{Label: "批准", Recommended: true, Verdict: "approved"}, {Label: "拒绝", Verdict: "rejected"}},
			},
		},
	}
	got, err := pointsAnswer(d, []int{0}, nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	want := "按以下选择：\n1. [R-468] 批准追加验收标准？ → 批准"
	if got != want {
		t.Fatalf("带 requirement 的 pointsAnswer 输出不对：\ngot:\n%s\nwant:\n%s", got, want)
	}
}
