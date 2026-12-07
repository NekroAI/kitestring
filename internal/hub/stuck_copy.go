package hub

import (
	"fmt"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// 会话卡住提醒（R-665）进「待处理」与推送的文字（docs/copywriting.md 5.2 附加标记「长时间空闲」「上下文超限」）。

const (
	stuckWhyNoPM   = "项目暂无在线主调度。"
	stuckWhySelfPM = "这是主调度会话，团队消息和指派暂时无法推进。"
	stuckWhyPMIdle = "主调度也处于空闲，未待命，无法接收提醒。"

	// 终端里的会话：用户回到终端处理
	stuckActIdle    = "可以打开会话查看，回到终端让会话继续，或把需求改为指派给其他会话。"
	stuckActContext = "上下文超过上限后会话通常无法继续，可以回到终端结束会话后开新会话接续，或把需求改为指派给其他会话。"
	// 纸鸢托管的会话（纸鸢开的 agy / Codex，没有终端可回）：写纸鸢上能做的
	stuckActIdleManaged    = "可以打开会话发消息让会话继续，或把需求改为指派给其他会话。"
	stuckActContextManaged = "上下文超过上限后会话通常无法继续，可以打开会话结束并开新会话，或把需求改为指派给其他会话。"
)

func stuckMarkZh(kind string) string {
	if kind == store.StuckContext {
		return "上下文超限"
	}
	return "长时间空闲"
}

func alertStuckTitle(name, kind string) string {
	return "「" + brief(name, 30) + "」" + stuckMarkZh(kind)
}

// alertStuckSummary 是卡片副行：卡住的情况和仍在进行中的需求；长时间空闲写设定时长，不写实时时长，免得每轮巡查都改。
func alertStuckSummary(kind string, limit time.Duration, used, max int, codes []string) string {
	var s string
	if kind == store.StuckContext {
		s = fmt.Sprintf("上下文 %s，已超过模型上限 %s", wanZh(used), wanZh(max))
	} else {
		s = fmt.Sprintf("空闲超过 %s，未待命", humanMinutes(limit))
	}
	if len(codes) > 0 {
		s += "，" + joinCodesZh(codes) + " 仍为进行中"
	}
	return s + "。"
}

// alertStuckDetail：为什么转给你 + 能做什么；managed 为纸鸢托管的会话（没有终端可回，R-665 退回意见）。
func alertStuckDetail(kind, why string, managed bool) string {
	switch {
	case kind == store.StuckContext && managed:
		return why + stuckActContextManaged
	case kind == store.StuckContext:
		return why + stuckActContext
	case managed:
		return why + stuckActIdleManaged
	}
	return why + stuckActIdle
}

func pushStuckBody(name, kind string, limit time.Duration, used, max int, codes []string) string {
	return alertStuckTitle(name, kind) + "：" + alertStuckSummary(kind, limit, used, max, codes)
}

func stuckCopyTexts(out map[string]string) {
	for k, v := range map[string]string{
		"alertStuckTitleIdle":         alertStuckTitle("kitestring-agy", store.StuckIdle),
		"alertStuckTitleContext":      alertStuckTitle("kitestring-agy", store.StuckContext),
		"alertStuckSummaryIdle":       alertStuckSummary(store.StuckIdle, 15*time.Minute, 0, 0, []string{"R-663"}),
		"alertStuckSummaryIdle0":      alertStuckSummary(store.StuckIdle, 15*time.Minute, 0, 0, nil),
		"alertStuckSummaryCtx":        alertStuckSummary(store.StuckContext, 0, 316891, 200000, []string{"R-663", "R-664", "R-665"}),
		"alertStuckDetailNoPM":        alertStuckDetail(store.StuckIdle, stuckWhyNoPM, false),
		"alertStuckDetailSelfPM":      alertStuckDetail(store.StuckIdle, stuckWhySelfPM, false),
		"alertStuckDetailPMIdle":      alertStuckDetail(store.StuckContext, stuckWhyPMIdle, false),
		"alertStuckDetailManagedIdle": alertStuckDetail(store.StuckIdle, stuckWhyNoPM, true),
		"alertStuckDetailManagedCtx":  alertStuckDetail(store.StuckContext, stuckWhyNoPM, true),
		"pushStuckBodyIdle":           pushStuckBody("kitestring-agy", store.StuckIdle, 15*time.Minute, 0, 0, []string{"R-663"}),
		"pushStuckBodyContext":        pushStuckBody("kitestring-agy", store.StuckContext, 0, 316891, 200000, []string{"R-663"}),
	} {
		out[k] = v
	}
}
