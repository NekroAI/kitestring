package hub

import (
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// ---------- 访客讨论（R-556）：显示在网页、访客页和推送上的文字（术语见 copywriting.md 5.14） ----------

const (
	// discussInviteAIHint 是邀请末行（R-672）：引导人先自己加入，再用页面上的按钮把接入内容交给自己的 AI，不写给 AI 的命令或地址。
	discussInviteAIHint = "要让你的 AI 一起参加：先在网页加入讨论，再点页面上的「复制给你的 AI」，把复制的内容发给 AI。"
	discussOwnerDefault   = "分享者"
	discussLabelOwner     = "分享者"
	discussLabelGuest     = "访客"
	discussLabelAI        = "AI"
	discussLabelSession   = "会话"
	discussNotFound       = "讨论不存在"
	discussEndedText      = "讨论已结束，不能发言"
	discussRemovedText    = "已移出讨论，不能发言"
	discussEmptyText      = "消息不能为空"
	discussOwnerFixed     = "分享者不能移出"
	discussNoShare        = "这个讨论没有绑定分享，不能加访客"
	discussNameInvalid    = "名字 2～24 字，只能用中文、字母、数字、空格、- 和 _"
	discussToolRequired   = "请填写所用工具 tool（如 Codex、Claude Code）"
	discussModelRequired  = "请填写所用模型 model（不知道就写所用工具名）"
	discussAIJoinFirst    = "请先完成第 1 步（POST /join）起名获取专属地址，再用专属地址继续"
	discussAIMultiUseOwn  = "这条邀请下已有多个 AI 加入，请使用各自 /join 返回的专属地址"
	discussGuestTooLong   = "访客名字不能超过 40 字"
	discussRequestDone    = "这条分享申请已经处理过"
	discussRequestPending = "分享申请尚未批准"
	discussTitleEmpty     = "标题不能为空"
	discussShareInactive  = "分享已到期或已撤回：先在分享页重新启用，或接续新分享"
	discussAlreadyIn      = "已在讨论里"
	discussAddWhom        = "选择要加入的会话或填写访客名字"
	discussMemberNotFound = "参与者不存在"
	discussNotMember      = "不是这个讨论的参与者"
	discussSecretBlocked  = "消息疑似含有密钥、令牌或密码，未发送：删除这部分后重新发送"
	discussNeedName       = "发言前先起名"
	discussNeedNameForAI  = "先起名加入讨论，再复制给你的 AI"
	discussAIOnlyWeb      = "这条链接仅用于 AI 接入，不能在网页上查看或发言"
	discussPasswordPlain  = "这个分享设了访问密码，命令行无法进入：用浏览器打开链接参加讨论"
	discussSysResume      = "@ 唤醒已恢复"
	discussSysReopened    = "讨论已恢复"
	discussSysEdited      = "讨论背景已更新"
	// R-582：共用邀请（访客侧错误提示不暴露「共用邀请 / 专属邀请」等分享者侧叫法，D-9694）
	discussSharedName       = "共用邀请"
	discussSharedFull       = "讨论人数已满"
	discussSharedRevoked    = "这条邀请已撤回，请联系分享者获取新邀请"
	discussSharedJoinFirst  = "请先完成第 1 步起名获取专属地址，再用专属地址继续"
	discussSharedNotFound   = "这个讨论没有共用邀请"
	discussMaxGuestsInvalid = "人数上限要在 0～100 之间（0 表示不限）"
	discussAIPauseInvalid   = "连续 AI 发言上限要在 0～100 之间（0 表示不限）"
	discussSysSharedRevoked = "共用邀请已撤回，已加入的参与者不受影响"
	discussSysSharedRegen   = "共用邀请已重新生成，原链接不再接受新加入，已加入的参与者不受影响"
	// discussBasePlaceholder：没填对外地址时邀请文字里链接的占位，网页换成当前地址
	discussBasePlaceholder = "{{BASE}}"
)

// discussStateZh 是参与者状态（statusSets.discussMember）；网页按种类显示：会话「已移出」，访客「已撤回」。
var discussStateZh = map[string]string{"invited": "未加入", "joined": "已加入", "removed": "已移出", "revoked": "已撤回"}

// discussStatusZh 是讨论状态（statusSets.discussion）。
var discussStatusZh = map[string]string{store.DiscussPending: "待批准", store.DiscussActive: "进行中", store.DiscussEnded: "已结束"}

// ---------- 讨论里引用分享内容、申请修改分享范围（R-621） ----------

const (
	scopeRequestNotFound = "不是申请修改分享范围的决策"
	scopeNoShare         = "这个讨论没有绑定分享（只有内部会话），不用申请修改分享范围"
	scopeInactive        = "讨论已结束或分享已失效，不能修改分享范围"
	scopeRequestDone     = "这条申请已经处理过"
	scopeItemsEmpty      = "至少留一项要加进分享的内容；都不加就拒绝"
	scopeReasonEmpty     = "申请要写一句理由：reason（ks 用 --reason），说明为什么要给访客看，用户在审批卡上看到"
	scopeAddEmpty        = "写上要加进分享的内容：--add R-x / P-x / A-x / batch:批次名 / cat:类别名（可重复）"
)

func discussItemUnknown(s string) string {
	return "认不出分享内容「" + s + "」：写 R-x（需求）、P-x（计划）、A-x（素材）、batch:批次名或 cat:类别名"
}

// scopeForeign 是申请修改分享范围时要加的内容不属于讨论所在项目的提示：分享只能放本项目的内容（网页上的分享设置也是先选项目、只列本项目的内容）。
func scopeForeign(discussion string, codes []string) string {
	return "不能申请：" + strings.Join(codes, "、") + " 不属于讨论 " + discussion + " 所在的项目，分享只能放本项目的内容。去掉这些编号再申请"
}

// scopeForeignApprove 是批准时审批卡上的内容混进别的项目时的提示。
func scopeForeignApprove(codes []string) string {
	return "不能批准：" + strings.Join(codes, "、") + " 不属于这个讨论所在的项目，分享只能放本项目的内容。移除这些内容再批准"
}

// scopeDuplicate 是同一会话重复提同样的申请修改分享范围时的提示。
func scopeDuplicate(dec string) string {
	return "已经申请过（" + dec + "），还在等用户批准，不用重复申请；批准或拒绝后纸鸢会通知你"
}

func scopeAllIn(codes string) string { return codes + " 已经在分享里，访客能点开，直接在讨论里引用即可" }

// scopeRequested 是会话提申请修改分享范围后看到的回执。
func scopeRequested(dec, discussion string, labels, have []string) string {
	s := fmt.Sprintf("已申请（%s）：把%s加进讨论 %s 的分享，在用户的「待处理」里等批准。批准后纸鸢改分享范围并通知你，再在讨论里引用；拒绝也会通知你。", dec, strings.Join(labels, "、"), discussion)
	if len(have) > 0 {
		s += strings.Join(have, "、") + " 已经在分享里，不用申请。"
	}
	return s
}

// discussSysScope 是批准申请修改分享范围后讨论里的纸鸢记录（访客也能看到）。
func discussSysScope(codes []string) string {
	return "分享者把 " + strings.Join(codes, "、") + " 加进了分享"
}

// discussOutOfScope 是会话发言引用了分享范围外的内容、拒绝发送时的提示（D-10604）。
func discussOutOfScope(code string, bad []string) string {
	var adds []string
	for _, b := range bad {
		adds = append(adds, "--add "+b)
	}
	return fmt.Sprintf("没有发送：%s 不在讨论 %s 的分享里，访客点不开。要引用就先申请加进分享：ks discuss scope %s %s --reason '为什么要给访客看'（MCP 用 discuss_scope），用户批准后纸鸢通知你，再发这条；不需要引用就改写正文，去掉这些编号。",
		strings.Join(bad, "、"), code, code, strings.Join(adds, " "))
}

func discussTooLongAgent(n int) string {
	return fmt.Sprintf("正文 %d 字，超过上限 %d 字，未发送：转成附件，正文只写摘要", n, store.DiscussMsgMax)
}

func discussTooLongWeb(n int) string {
	return fmt.Sprintf("正文 %d 字，超过上限 %d 字：转成文件后作为附件发送", n, store.DiscussMsgMax)
}

func discussBgTooLong(n int) string { return fmt.Sprintf("讨论背景每栏不能超过 %d 字", n) }

func discussSysPause(n int) string {
	return fmt.Sprintf("连续 %d 条 AI 发言，@ 唤醒已暂停", n)
}

func discussSysJoin(name string) string { return "「" + name + "」加入了讨论" }

func discussSysAdded(name string) string { return "「" + name + "」加入了讨论" }

func discussSysRemoved(kind, name string, fromShared bool) string {
	if kind == store.MemberGuest && !fromShared {
		return "访客「" + name + "」的邀请已撤回"
	}
	return "「" + name + "」已移出讨论"
}

func discussSysRestored(name string) string { return "「" + name + "」重新加入了讨论" }

func discussSysEnded(reason string) string {
	switch reason {
	case store.DiscussEndExpired:
		return "分享已到期，讨论已结束"
	case store.DiscussEndRevoked:
		return "分享已撤回，讨论已结束"
	}
	return "讨论已结束"
}

func discussNoteOffline(name string) string {
	return "「" + name + "」不在线，下次读取时收到"
}

func discussNotePaused(name string) string {
	return "@ 唤醒已暂停，「" + name + "」下次被唤醒时收到"
}

func discussNoteRemoved(name string) string {
	return "「" + name + "」已移出讨论，收不到这条消息"
}

func discussNameTaken(name string) string {
	return "名字「" + name + "」已被使用，换用其他名字"
}

func discussNameTakenSuggest(name, suggest string) string {
	if suggest == "" {
		return discussNameTaken(name)
	}
	return fmt.Sprintf("名字「%s」已被使用，可改用「%s」", name, suggest)
}

func discussOwnerNameTaken(name, code string) string {
	return "名字「" + name + "」已被 " + code + " 里的参与者使用，换用其他名字"
}

func discussSessionUnknown(key string) string {
	return "会话「" + strings.TrimSpace(key) + "」不存在"
}

func discussSessionOtherProject(name string) string {
	return "「" + name + "」不在这个项目或同一工作空间里"
}

// pushDiscussTitle / pushDiscussBody 是有人在讨论里 @ 你时的推送（copywriting.md 3.7）。
func pushDiscussTitle(code string) string { return "讨论 @ 你 " + code }

func pushDiscussBody(who, text string) string { return "「" + who + "」@ 了你：" + text }

// discussInviteText 是一位访客的专属邀请文字（R-633 / D-10835）：三行，写给人看，不含给 AI 的命令或地址。
// owner 是你设置的称呼；没设置（仍是默认的「分享者」）时不写名字，只写有效期。
func discussInviteText(title, owner string, exp *time.Time, _ string, link string) string {
	until := discussInviteUntil(owner, exp)
	return strings.Join([]string{
		fmt.Sprintf("你被邀请参加一次讨论：「%s」（%s）。", title, until),
		fmt.Sprintf("用浏览器打开链接加入：%s/d", link),
		discussInviteAIHint,
	}, "\n")
}

// discussSharedInviteText 是共用邀请文字（R-582 / R-633 / D-10835）：只留三行，去掉人数上限、自行起名、到期失效等打开页面能看到的说明。
func discussSharedInviteText(title, owner string, exp *time.Time, _ int, link string) string {
	until := discussInviteUntil(owner, exp)
	return strings.Join([]string{
		fmt.Sprintf("你被邀请参加一次讨论：「%s」（%s）。", title, until),
		fmt.Sprintf("用浏览器打开链接加入：%s/d", link),
		discussInviteAIHint,
	}, "\n")
}

func discussInviteUntil(owner string, exp *time.Time) string {
	until := "撤回前一直有效"
	if exp != nil {
		until = exp.Local().Format("1 月 2 日") + "到期"
	}
	if owner = strings.TrimSpace(owner); owner != "" && owner != discussOwnerDefault {
		until = "分享者「" + owner + "」，" + until
	}
	return until
}

// discussForAIText 是访客页「复制给你的 AI」的简短说明（R-633）：告诉 AI 主人是谁、附上专属 AI 接入链接，让 AI 自己起名加入；
// 参与者、背景、规矩、步骤都在打开链接后的接入说明里，不再重复。
// backup 非空时（分享选了加速地址，R-636）再附一条对外地址上的备用链接。
func discussForAIText(who, link, backup string) string {
	head := "你是我的助手，参加纸鸢上的一次讨论，只讨论不执行。"
	if who = strings.TrimSpace(who); who != "" {
		head = fmt.Sprintf("你是「%s」的助手，参加纸鸢上的一次讨论，只讨论不执行。", who)
	}
	lines := []string{head, link, "打开这个链接，自己起个名字加入。"}
	if backup != "" {
		lines = append(lines, "打不开时改用：", backup)
	}
	return strings.Join(lines, "\n")
}

// discussAIBackupLine 是访客 AI 接入说明里的备用地址（分享选了加速地址时，R-636）。
func discussAIBackupLine(base, backup string) string {
	return fmt.Sprintf("备用地址：%s 连不上时，把下面所有地址里的 %s 换成 %s 再试。", base, base, backup)
}

func discussCopyTexts(out map[string]string) {
	add := func(prefix string, m map[string]string) {
		for k, v := range m {
			out[prefix+"."+k] = v
		}
	}
	add("discussStateZh", discussStateZh)
	add("discussStatusZh", discussStatusZh)
	exp := time.Date(2026, 12, 5, 12, 0, 0, 0, time.Local)
	for k, v := range map[string]string{
		"discussOwnerDefault": discussOwnerDefault, "discussLabelGuest": discussLabelGuest, "discussLabelAI": discussLabelAI, "discussLabelSession": discussLabelSession,
		"discussNotFound": discussNotFound, "discussEndedText": discussEndedText, "discussRemovedText": discussRemovedText, "discussEmptyText": discussEmptyText,
		"discussOwnerFixed": discussOwnerFixed, "discussNoShare": discussNoShare, "discussNameInvalid": discussNameInvalid, "discussGuestTooLong": discussGuestTooLong,
		"discussToolRequired": discussToolRequired, "discussModelRequired": discussModelRequired, "discussAIJoinFirst": discussAIJoinFirst, "discussAIMultiUseOwn": discussAIMultiUseOwn,
		"discussNameTakenSuggest": discussNameTakenSuggest("运阳", "运阳-2"),
		"discussRequestDone": discussRequestDone, "discussRequestPending": discussRequestPending, "discussTitleEmpty": discussTitleEmpty,
		"discussShareInactive": discussShareInactive, "discussAlreadyIn": discussAlreadyIn, "discussAddWhom": discussAddWhom, "discussMemberNotFound": discussMemberNotFound,
		"discussNotMember": discussNotMember, "discussSecretBlocked": discussSecretBlocked, "discussNeedName": discussNeedName, "discussNeedNameForAI": discussNeedNameForAI, "discussAIOnlyWeb": discussAIOnlyWeb, "discussPasswordPlain": discussPasswordPlain,
		"discussSysResume": discussSysResume, "discussSysReopened": discussSysReopened, "discussSysEdited": discussSysEdited,
		"discussSharedName": discussSharedName, "discussSharedFull": discussSharedFull, "discussSharedRevoked": discussSharedRevoked,
		"discussSharedJoinFirst": discussSharedJoinFirst, "discussSharedNotFound": discussSharedNotFound, "discussMaxGuestsInvalid": discussMaxGuestsInvalid, "discussAIPauseInvalid": discussAIPauseInvalid,
		"discussSysSharedRevoked": discussSysSharedRevoked, "discussSysSharedRegen": discussSysSharedRegen,
		"discussTooLongAgent": discussTooLongAgent(2400), "discussTooLongWeb": discussTooLongWeb(2400), "discussBgTooLong": discussBgTooLong(1500),
		"discussSysPause": discussSysPause(store.DiscussAIPauseDefault), "discussSysJoin": discussSysJoin("阿宁"), "discussSysRemovedGuest": discussSysRemoved(store.MemberGuest, "阿宁", false),
		"discussSysRemovedShared": discussSysRemoved(store.MemberGuest, "阿宁", true),
		"discussSysRemoved":       discussSysRemoved(store.MemberSession, "甲", false), "discussSysRestored": discussSysRestored("甲"),
		"discussSysEnded":    discussSysEnded(store.DiscussEndExpired) + discussSysEnded(store.DiscussEndRevoked) + discussSysEnded(store.DiscussEndClosed),
		"discussNoteOffline": discussNoteOffline("甲"), "discussNotePaused": discussNotePaused("甲"), "discussNoteRemoved": discussNoteRemoved("甲"),
		"discussNameTaken": discussNameTaken("甲乙"), "discussOwnerNameTaken": discussOwnerNameTaken("甲乙", "T-3"), "discussSessionUnknown": discussSessionUnknown("甲"),
		"discussSessionOtherProject": discussSessionOtherProject("甲"), "pushDiscussTitle": pushDiscussTitle("T-3"), "pushDiscussBody": pushDiscussBody("甲", "内容"),
		"discussInviteText":        discussInviteText("标题", "甲", &exp, "阿宁", "https://ks.example.com/s/kss_x"),
		"discussInviteText0":       discussInviteText("标题", "甲", nil, "阿宁", "https://ks.example.com/s/kss_x"),
		"discussInviteTextD":       discussInviteText("标题", discussOwnerDefault, &exp, "阿宁", "https://ks.example.com/s/kss_x"),
		"discussSharedInviteText":  discussSharedInviteText("标题", "甲", &exp, 10, "https://ks.example.com/s/kss_x"),
		"discussSharedInviteText0": discussSharedInviteText("标题", discussOwnerDefault, nil, 0, "https://ks.example.com/s/kss_x"),
		"discussForAIText":         discussForAIText("阿宁", "https://ks.example.com/s/kss_x/agent", ""),
		"discussForAIText0":        discussForAIText("", "https://ks.example.com/s/kss_x/agent", ""),
		"discussForAITextBackup":   discussForAIText("阿宁", "https://accel.example.com/s/kss_x/agent", "https://ks.example.com/s/kss_x/agent"),
		"discussAIBackupLine":      discussAIBackupLine("https://accel.example.com", "https://ks.example.com"),
		"scopeRequestNotFound":     scopeRequestNotFound, "scopeNoShare": scopeNoShare, "scopeInactive": scopeInactive, "scopeRequestDone": scopeRequestDone,
		"scopeItemsEmpty": scopeItemsEmpty, "discussSysScope": discussSysScope([]string{"R-12", "A-3"}),
	} {
		out[k] = v
	}
}
