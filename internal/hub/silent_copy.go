package hub

import (
	"time"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 运行中无活动（R-714）的提醒、「待处理」与推送文字（docs/copywriting.md 5.2 附加标记「无活动」）。

const (
	silentMark  = "无活动"
	silentLabel = "stuck · " + silentMark

	silentJudgeTool   = "可能是命令运行时间较长，也可能命令异常未结束。"
	silentJudgeNoTool = "没有正在运行的命令，推测本轮已结束，但纸鸢未收到结束记录。"

	silentWhyUser = "项目暂无在线主调度和主助理。"

	// 有未结束的命令时先写可以等
	silentActWait = "命令运行时间较长的可继续等待；"
	// 给主调度、主助理的处理建议（正文以会话为读者，可以写工具名）
	silentActTell        = "可发团队消息让会话继续，或请用户到会话所在的终端查看，已无法继续的改派需求（req_assign）。"
	silentActTellManaged = "这是纸鸢托管的会话，没有终端：可发团队消息让会话继续，已无法继续的结束会话（session_stop）后改派需求（req_assign）。"
	// 给用户的处理建议
	silentActUser        = "可到会话所在的终端查看，或把需求改为指派给其他会话。"
	silentActUserManaged = "可打开会话发消息让会话继续，或结束会话后开新会话。"
)

// silentToolLine：最后一个事件是还没结束的工具调用时，写正在运行什么、已运行多久。
func silentToolLine(tool string, ran time.Duration) string {
	return "正在运行「" + brief(tool, 80) + "」，已运行 " + humanMinutes(ran)
}

// silentTell 是给主调度（不在时主助理）的只告知；第一句是不含工具名的事实（copywriting.md 1.3）。
func silentTell(x store.Session, quiet time.Duration, tool string, ran time.Duration, hasTool bool) string {
	who := sessionName(x)
	if n := roles.Name(x.Role); n != "" {
		who = n + who
	}
	s := "纸鸢提醒（" + silentLabel + "）：" + who + "显示运行中，已 " + humanMinutes(quiet) + "无活动。"
	if hasTool {
		s += silentToolLine(tool, ran) + "，" + silentJudgeTool
	} else {
		s += silentJudgeNoTool
	}
	act := silentActTell
	if isManagedSession(x) {
		act = silentActTellManaged
	}
	if hasTool {
		act = silentActWait + act
	}
	return s + act + "会话有新活动后标记自动消失，同一次只提醒一次。只是告知，不必回复。"
}

func alertSilentTitle(name string) string {
	return "「" + brief(name, 30) + "」" + silentMark
}

// alertSilentSummary 是「待处理」卡片副行：无活动多久；有未结束的命令时改写正在运行什么、已运行多久。
func alertSilentSummary(quiet time.Duration, tool string, ran time.Duration, hasTool bool) string {
	if hasTool {
		return silentToolLine(tool, ran) + "，期间无其他活动。" // 无活动的起点就是命令开始，时长只写一遍
	}
	return "运行中，已 " + humanMinutes(quiet) + "无活动。"
}

// alertSilentDetail：为什么转给你 + 怎么判断 + 能做什么；managed 为纸鸢托管的会话（没有终端可回）。
func alertSilentDetail(hasTool, managed bool) string {
	judge := silentJudgeNoTool
	if hasTool {
		judge = silentJudgeTool
	}
	act := silentActUser
	if managed {
		act = silentActUserManaged
	}
	if hasTool {
		act = silentActWait + act
	}
	return silentWhyUser + judge + act
}

func pushSilentBody(name string, quiet time.Duration, tool string, ran time.Duration, hasTool bool) string {
	return alertSilentTitle(name) + "：" + alertSilentSummary(quiet, tool, ran, hasTool)
}

func silentCopyTexts(out map[string]string) {
	x := store.Session{Key: "agy:demo", Name: "kitestring-agy", Role: roles.Dev, Tool: "agy"}
	for k, v := range map[string]string{
		"silentTellTool":           silentTell(x, 23*time.Minute, "Bash · go test ./internal/hub", 23*time.Minute, true),
		"silentTellNoTool":         silentTell(x, 25*time.Minute, "", 0, false),
		"alertSilentTitle":         alertSilentTitle("kitestring-agy"),
		"alertSilentSummaryTool":   alertSilentSummary(23*time.Minute, "Bash · go test ./internal/hub", 23*time.Minute, true),
		"alertSilentSummaryNoTool": alertSilentSummary(25*time.Minute, "", 0, false),
		"alertSilentDetail":        alertSilentDetail(false, false),
		"alertSilentDetailManaged": alertSilentDetail(true, true),
		"pushSilentBody":           pushSilentBody("kitestring-agy", 23*time.Minute, "Bash · go test ./internal/hub", 23*time.Minute, true),
	} {
		out[k] = v
	}
}
