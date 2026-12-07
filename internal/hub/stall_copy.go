package hub

import (
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/roles"
	"github.com/NekroAI/kitestring/internal/store"
)

// 无进展（R-679）进「待处理」、推送与提醒的文字（docs/copywriting.md 5.2 附加标记「无进展」）。
// 进「待处理」的标题 / 副行 / 详情按界面文案写；给会话的提醒正文第一句是不含工具名的事实（1.3）。

const (
	stallWhyNoLead       = "需求所在项目暂无能接收提醒的主调度、主助理。"
	stallWhyRepeated     = "已连续提醒主调度、主助理 %d 次，仍无进展。"
	stallWhyRepeatedLead = "已连续提醒%s %d 次，仍无进展。"
	stagnantWhyNoLead    = "项目暂无能接收提醒的主调度、主助理。"
	stagnantActUser      = "可以打开项目查看需求和会话，唤醒主调度或开新会话推进。"
)

// stallWhyZh：会话停在哪（用会话状态的标准叫法，5.2）。
func stallWhyZh(why string) string {
	switch why {
	case store.StallParked:
		return "待命，没有运行中的后台命令或子任务"
	case store.StallEnded:
		return "已结束"
	case store.StallLost:
		return "失联"
	case store.StallOffline:
		return "已下线"
	}
	return "本轮已结束，未待命"
}

func leadWhyNoOther(other string) string {
	return "项目暂无能接收提醒的" + roles.Name(other) + "。"
}

// alertStallTitle：「x」无进展（x 是会话名或项目名）。
func alertStallTitle(name string) string {
	return "「" + brief(name, 30) + "」无进展"
}

// alertStallSummary 是卡片副行：哪条需求、哪个会话、停了多久、停在哪。
func alertStallSummary(r store.Requirement, rec *store.ReqStall, waited time.Duration) string {
	where := ""
	if rec.ProjectName != "" {
		where = "（项目「" + rec.ProjectName + "」）"
	}
	return fmt.Sprintf("%s「%s」仍为进行中，处理会话%s无进展 %s：%s。", r.Code, brief(r.Title, 30), where, humanMinutes(waited), stallWhyZh(rec.Why))
}

func alertLeadSummary(x store.Session, waited time.Duration) string {
	return fmt.Sprintf("%s无进展 %s：本轮已结束，未待命。", roles.Name(x.Role), humanMinutes(waited))
}

func alertStagnantSummary(ready, prog int, waited time.Duration) string {
	return reqCountsZh(ready, prog) + "，" + humanMinutes(waited) + "内没有运行中的会话。"
}

func reqCountsZh(ready, prog int) string {
	var parts []string
	if prog > 0 {
		parts = append(parts, fmt.Sprintf("%d 条进行中", prog))
	}
	if ready > 0 {
		parts = append(parts, fmt.Sprintf("%d 条待开始", ready))
	}
	return "有 " + strings.Join(parts, "、") + "的需求"
}

// stallActUser：进「待处理」时写给用户能做什么。lead 为主调度 / 主助理自己停下（没有需求可改派）。
func stallActUser(x store.Session, lead bool) string {
	switch {
	case x.State == store.StateEnded || x.State == store.StateLost:
		return "可以开新会话接续，或把需求改为指派给其他会话。"
	case lead && isManagedSession(x):
		return "可以打开会话发消息让会话继续，或结束并开新会话。"
	case lead:
		return "可以回到终端让会话继续或待命。"
	case isManagedSession(x):
		return stuckActIdleManaged
	}
	return stuckActIdle
}

// sessionFacts 是提醒里的会话基本信息：工具、设备、上下文用量、最近动作、压缩次数，供决定唤醒继续还是换会话。
func sessionFacts(x store.Session, now time.Time) string {
	parts := []string{x.Harness()}
	if x.DeviceName != "" {
		parts = append(parts, "设备 "+x.DeviceName)
	}
	if x.ContextTokens > 0 {
		c := "上下文 " + wanZh(x.ContextTokens)
		if x.ContextMax > 0 {
			c += fmt.Sprintf(" / %s（%d%%）", wanZh(x.ContextMax), x.ContextTokens*100/x.ContextMax)
		}
		parts = append(parts, c)
	} else {
		parts = append(parts, "上下文用量未知")
	}
	if x.Compactions > 0 {
		parts = append(parts, fmt.Sprintf("已压缩 %d 次", x.Compactions))
	}
	if x.LastTool != "" && x.LastToolAt != nil {
		parts = append(parts, fmt.Sprintf("最近动作「%s」（%s前）", brief(x.LastTool, 40), humanMinutes(now.Sub(*x.LastToolAt))))
	}
	return "会话情况：" + strings.Join(parts, " · ") + "。"
}

func whoZh(x store.Session) string {
	who := sessionName(x)
	if n := roles.Name(x.Role); n != "" {
		who = n + who
	}
	return who
}

// stallTell 是给需求所在项目主调度、主助理的「要动手」提醒。
func stallTell(r store.Requirement, x store.Session, rec *store.ReqStall, waited time.Duration, act string, n int) string {
	where := ""
	if rec.ProjectName != "" {
		where = "，在项目「" + rec.ProjectName + "」"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "纸鸢提醒（stuck · 无进展）：%s「%s」仍为进行中，处理会话%s%s无进展 %s：%s。", r.Code, brief(r.Title, 30), whoZh(x), where, humanMinutes(waited), stallWhyZh(rec.Why))
	b.WriteString(sessionFacts(x, time.Now()))
	b.WriteString(act)
	fmt.Fprintf(&b, "仍无进展每 10 分钟再提醒一次（这是第 %d 次，连续 %d 次后同时列入用户「待处理」）；会话恢复后本提醒失效。", n, stallEscalate)
	return b.String()
}

func stallRecoveredTell(r store.Requirement, rec *store.ReqStall, waited time.Duration) string {
	return fmt.Sprintf("纸鸢提醒（stuck · 已恢复）：%s 的处理会话「%s」已恢复运行，此前无进展 %s。之前的无进展提醒不用再处理。只是告知，不必回复。", r.Code, brief(rec.Name, 30), humanMinutes(waited))
}

func stallWatchItem(x store.Session, rec *store.ReqStall, waited time.Duration) string {
	return fmt.Sprintf("处理会话「%s」无进展 %s（%s）", brief(x.DisplayName(), 30), humanMinutes(waited), stallWhyZh(rec.Why))
}

func stallRecoveredItem(rec *store.ReqStall, waited time.Duration) string {
	return fmt.Sprintf("处理会话「%s」已恢复运行（此前无进展 %s）", brief(rec.Name, 30), humanMinutes(waited))
}

// leadTell：主调度停了告诉主助理，主助理停了告诉主调度。
func leadTell(x store.Session, waited time.Duration, act string) string {
	return fmt.Sprintf("纸鸢提醒（stuck · 无进展）：%s无进展 %s：本轮已结束，未待命，收不到团队消息和指派。", whoZh(x), humanMinutes(waited)) +
		sessionFacts(x, time.Now()) + act + fmt.Sprintf("仍无进展每 10 分钟再提醒一次，连续 %d 次后同时列入用户「待处理」；会话恢复后本提醒失效。", stallEscalate)
}

// stagnantTell：项目停滞时唤醒主调度（主调度不在时给主助理）。
func stagnantTell(pname string, ready, prog int, waited time.Duration) string {
	return fmt.Sprintf("纸鸢提醒（stuck · 项目无进展）：项目「%s」%s，%s内没有运行中的会话。", pname, reqCountsZh(ready, prog), humanMinutes(waited)) +
		"请核对：能推进的指派或唤醒会话推进（req_assign / team_tell），需要另开会话的开会话（session_start），推进不了的更新需求状态或提决策问用户。" +
		fmt.Sprintf("仍无进展每 10 分钟再提醒一次，连续 %d 次后同时列入用户「待处理」。", stallEscalate)
}

func reqStallCopyTexts(out map[string]string) {
	r := store.Requirement{Code: "R-676", Title: "素材批量导入"}
	rec := &store.ReqStall{Name: "assets-agy", Why: store.StallReply, ProjectName: "rollcall-assets"}
	x := store.Session{Key: "agy:1", Name: "assets-agy", Tool: "agy", Role: roles.PM}
	for k, v := range map[string]string{
		"alertStallTitle":        alertStallTitle("assets-agy"),
		"alertStallSummary":      alertStallSummary(r, rec, 12*time.Minute),
		"alertStallSummaryLocal": alertStallSummary(r, &store.ReqStall{Why: store.StallParked}, 3*time.Minute),
		"alertStallSummaryEnded": alertStallSummary(r, &store.ReqStall{Why: store.StallEnded}, 3*time.Minute),
		"alertLeadSummary":       alertLeadSummary(x, 5*time.Minute),
		"alertStagnantSummary":   alertStagnantSummary(3, 2, 12*time.Minute),
		"stallDetailNoLead":      stallWhyNoLead + stallActUser(store.Session{}, false),
		"stallDetailRepeated":    fmt.Sprintf(stallWhyRepeated, stallEscalate) + stuckActIdleManaged,
		"stallDetailLead":        leadWhyNoOther(roles.Aide) + stallActUser(store.Session{}, true),
		"stallDetailLeadRepeat":  fmt.Sprintf(stallWhyRepeatedLead, "主助理", stallEscalate) + "可以打开会话发消息让会话继续，或结束并开新会话。",
		"stallDetailEnded":       stallWhyNoLead + stallActUser(store.Session{State: store.StateEnded}, false),
		"stagnantDetail":         stagnantWhyNoLead + stagnantActUser,
	} {
		out[k] = v
	}
}
