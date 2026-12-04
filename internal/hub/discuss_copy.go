package hub

import (
	"fmt"
	"strings"
	"time"

	"github.com/NekroAI/kitestring/internal/store"
)

// ---------- 访客讨论（R-556）：显示在网页、访客页和推送上的文字（术语见 copywriting.md 5.14） ----------

const (
	discussOwnerDefault   = "分享者"
	discussLabelOwner     = "分享者"
	discussLabelGuest     = "访客"
	discussLabelSession   = "会话"
	discussNotFound       = "讨论不存在"
	discussEndedText      = "讨论已结束，不能发言"
	discussRemovedText    = "已移出讨论，不能发言"
	discussEmptyText      = "消息不能为空"
	discussOwnerFixed     = "分享者不能移出"
	discussNoShare        = "这个讨论没有绑定分享，不能加访客"
	discussNameInvalid    = "名字 2～16 字，只能用中文、字母、数字、- 和 _"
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
	discussPasswordPlain  = "这个分享设了访问密码，命令行无法进入：用浏览器打开链接参加讨论"
	discussSysResume      = "@ 唤醒已恢复"
	discussSysReopened    = "讨论已恢复"
	discussSysEdited      = "讨论背景已更新"
	// discussBasePlaceholder：没填对外地址时邀请文字里链接的占位，网页换成当前地址
	discussBasePlaceholder = "{{BASE}}"
)

// discussStateZh 是参与者状态（statusSets.discussMember）；网页按种类显示：会话「已移出」，访客「已撤回」。
var discussStateZh = map[string]string{"invited": "未加入", "joined": "已加入", "removed": "已移出", "revoked": "已撤回"}

// discussStatusZh 是讨论状态（statusSets.discussion）。
var discussStatusZh = map[string]string{store.DiscussPending: "待批准", store.DiscussActive: "进行中", store.DiscussEnded: "已结束"}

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

func discussSysRemoved(kind, name string) string {
	if kind == store.MemberGuest {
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

// discussInviteText 是一位访客的邀请文字：AI 运行 curl、人用浏览器打开两种用法（D-9021 第 4 点）。
// owner 是你设置的称呼；没设置（仍是默认的「分享者」）时不写名字，只写有效期。
func discussInviteText(title, owner string, exp *time.Time, invite, link string) string {
	until := "撤回前一直有效"
	if exp != nil {
		until = exp.Local().Format("1 月 2 日") + "到期"
	}
	if owner = strings.TrimSpace(owner); owner != "" && owner != discussOwnerDefault {
		until = "分享者「" + owner + "」，" + until
	}
	return strings.Join([]string{
		fmt.Sprintf("你被邀请参加一次讨论：「%s」（%s）。", title, until),
		fmt.Sprintf("AI 助手：运行 curl -s %s/agent 读取接入说明，按说明参与。", link),
		fmt.Sprintf("本人参加：用浏览器打开 %s/d", link),
		fmt.Sprintf("这条邀请只给「%s」使用，到期或撤回后失效。", invite),
	}, "\n")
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
		"discussOwnerDefault": discussOwnerDefault, "discussLabelGuest": discussLabelGuest, "discussLabelSession": discussLabelSession,
		"discussNotFound": discussNotFound, "discussEndedText": discussEndedText, "discussRemovedText": discussRemovedText, "discussEmptyText": discussEmptyText,
		"discussOwnerFixed": discussOwnerFixed, "discussNoShare": discussNoShare, "discussNameInvalid": discussNameInvalid, "discussGuestTooLong": discussGuestTooLong,
		"discussRequestDone": discussRequestDone, "discussRequestPending": discussRequestPending, "discussTitleEmpty": discussTitleEmpty,
		"discussShareInactive": discussShareInactive, "discussAlreadyIn": discussAlreadyIn, "discussAddWhom": discussAddWhom, "discussMemberNotFound": discussMemberNotFound,
		"discussNotMember": discussNotMember, "discussSecretBlocked": discussSecretBlocked, "discussNeedName": discussNeedName, "discussPasswordPlain": discussPasswordPlain,
		"discussSysResume": discussSysResume, "discussSysReopened": discussSysReopened, "discussSysEdited": discussSysEdited,
		"discussTooLongAgent": discussTooLongAgent(2400), "discussTooLongWeb": discussTooLongWeb(2400), "discussBgTooLong": discussBgTooLong(1500),
		"discussSysPause": discussSysPause(8), "discussSysJoin": discussSysJoin("阿宁"), "discussSysRemovedGuest": discussSysRemoved(store.MemberGuest, "阿宁"),
		"discussSysRemoved": discussSysRemoved(store.MemberSession, "甲"), "discussSysRestored": discussSysRestored("甲"),
		"discussSysEnded":    discussSysEnded(store.DiscussEndExpired) + discussSysEnded(store.DiscussEndRevoked) + discussSysEnded(store.DiscussEndClosed),
		"discussNoteOffline": discussNoteOffline("甲"), "discussNotePaused": discussNotePaused("甲"), "discussNoteRemoved": discussNoteRemoved("甲"),
		"discussNameTaken": discussNameTaken("甲乙"), "discussOwnerNameTaken": discussOwnerNameTaken("甲乙", "T-3"), "discussSessionUnknown": discussSessionUnknown("甲"),
		"discussSessionOtherProject": discussSessionOtherProject("甲"), "pushDiscussTitle": pushDiscussTitle("T-3"), "pushDiscussBody": pushDiscussBody("甲", "内容"),
		"discussInviteText":  discussInviteText("标题", "甲", &exp, "阿宁", "https://ks.example.com/s/kss_x"),
		"discussInviteText0": discussInviteText("标题", "甲", nil, "阿宁", "https://ks.example.com/s/kss_x"),
		"discussInviteTextD": discussInviteText("标题", discussOwnerDefault, &exp, "阿宁", "https://ks.example.com/s/kss_x"),
	} {
		out[k] = v
	}
}
