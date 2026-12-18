package hub

import (
	"fmt"
	"strings"

	"github.com/NekroAI/kitestring/internal/protocol"
	"github.com/NekroAI/kitestring/internal/store"
)

// 后端生成、显示在网页和推送上的文字集中在这里（R-277），按 docs/copywriting.md 写；copy_test.go 用
// docs/copywriting-rules.json（与前端 copy.test.ts 共用）逐条检查。
//
// 不在这里的：
//   - 网页和会话都读的文字（纸鸢提醒、团队消息、决策答复）：正文以会话为读者，按 copywriting.md 1.3 只改标签、标题和第一句，
//     写在各自的文件里；通讯页靠 comms.go 的 sysHead / watchHead 拆它们的前缀，改句式要一起改。
//   - 只给会话看的回执、报错和指令（ks / MCP 返回）：写法自定，术语与第 5 节一致。
//   - HTTP 错误说明：就近写在接口里，句式见 copywriting.md 3.8。

// ---------- 状态标签（copywriting.md 第 5 节的状态集合） ----------

// deliveryLabel 是团队消息的送达状态（5.5，statusSets.delivery）。
var deliveryLabel = map[string]string{DeliveredSt: "已送达", PendingWakeSt: "待送达", OfflineSt: "无法送达"}

// availLabel 是团队会话列表上的状态（5.2，statusSets.roster）。
var availLabel = map[string]string{store.AvailStandby: "待命", store.AvailBusy: "运行中", store.AvailOnline: "空闲", store.AvailOffline: "已结束"}

// lostLabel 是失联会话在团队会话列表上的状态（5.2）：和会话卡同一个词，不并进「已结束」（R-674）。
const lostLabel = "失联"

// rosterLabel 是会话 x 在团队会话列表上的状态标签：失联单列，其余按 status。
func rosterLabel(x store.Session, status string) string {
	if x.State == store.StateLost {
		return lostLabel
	}
	return availLabel[status]
}

// reqStatusZh 是需求状态（5.3，statusSets.req）；纸鸢提醒、时间线、离开报告共用。
var reqStatusZh = map[string]string{store.ReqDraft: "草稿", store.ReqReady: "待开始", store.ReqInProgress: "进行中", store.ReqBlocked: "受阻", store.ReqReview: "待验收", store.ReqDone: "已完成", store.ReqShelved: "已搁置"}

// riskZh 是决策的风险档。
var riskZh = map[string]string{store.RiskLow: "低风险", store.RiskMedium: "中风险", store.RiskHigh: "高风险"}

// ---------- 通讯页的类别（copywriting.md 3.7、5.8） ----------

// sysLabel 把纸鸢提醒前缀里写给会话的事件名换成网页上的类别名。
var sysLabel = map[string]string{"有人提决策": "新决策", "交验收": "待验收", "需求受阻": "受阻", "阶段交小结": "阶段小结", "用户改项目设置": "项目设置变更", "用户改需求状态": "需求状态变更"}

const (
	commsWatchLabel  = "订阅提醒" // 需求订阅提醒
	commsNoticeLabel = "通知"   // 其余纸鸢提醒
)

// ---------- 推送（copywriting.md 3.7：标题 = 事件名 + 空格 + 编号，正文 = 一条时间线句子） ----------

func pushDecisionTitle(code string) string { return "新决策 " + code }

func pushReviewTitle(code string) string { return "待验收 " + code }

// pushReviewBody 是需求待验收的推送正文；评审结果放在标题前。total 为 0 表示没有评审清单。
func pushReviewBody(title string, pass, total int) string {
	if total > 0 {
		return fmt.Sprintf("评审通过 %d / %d：%s", pass, total, title)
	}
	return title
}

// pushReviewUnfinishedBody 是评审超时、照常弹给用户验收时的推送正文。
func pushReviewUnfinishedBody(title string) string { return "评审未完成：" + title }

func pushStageTitle(code string, seq int) string {
	return fmt.Sprintf("待验收 %s 阶段 %d", code, seq)
}

func pushStageBody(plan, stage string) string { return plan + "：" + stage }

// pushPlanTitle 是会话提交计划、等用户批准的推送标题；revised 为按意见修改后重新提交。
func pushPlanTitle(code string, revised bool) string {
	if revised {
		return "待批准 " + code + "（已按意见修改）"
	}
	return "待批准 " + code
}

// pushSessionTitle 是会话等待授权 / 待回复的推送标题：事件名加会话所在项目。
func pushSessionTitle(event, project string) string { return event + "「" + project + "」" }

const (
	pushWaitApproval     = "等待授权"
	pushWaitReply        = "待回复"
	inferredApprovalNote = "纸鸢收不到这类确认，根据很久没有结果推测。"
)

// pushInferredApprovalTitle 是终端 agy 推测等待确认的推送标题（R-644 / D-11334）。
func pushInferredApprovalTitle(session string) string {
	return session + " 可能需要你在终端里确认"
}

// pushInferredApprovalBody 是终端 agy 推测等待确认的推送正文（R-644 / D-11334）：
// 几点起哪条命令没有结果、去哪台设备的哪个终端窗口查看，附推测说明。
func pushInferredApprovalBody(sinceHHMM, detail, device, terminal string) string {
	var what string
	if detail = strings.TrimSpace(detail); detail != "" {
		what = sinceHHMM + " 起「" + detail + "」没有结果"
	} else {
		what = sinceHHMM + " 起操作没有结果"
	}
	var where string
	switch {
	case device != "" && terminal != "":
		where = "到设备「" + device + "」的 " + terminal + " 终端窗口查看"
	case device != "":
		where = "到设备「" + device + "」的终端窗口查看"
	case terminal != "":
		where = "到 " + terminal + " 终端窗口查看"
	default:
		where = "到会话所在的终端窗口查看"
	}
	return what + "，" + where + "。" + inferredApprovalNote
}

// pushSessionBody：「设备」上的工具，加会话给的一句说明。
func pushSessionBody(tool, device, detail string) string {
	head := tool
	if device != "" {
		head = "「" + device + "」上的 " + tool
	}
	if detail = strings.TrimSpace(detail); detail == "" {
		return head
	}
	return head + "：" + detail
}

func pushDeviceLostTitle(device string) string { return "设备离线「" + device + "」" }

const pushDeviceLostBody = "设备上有未结束的会话。"

// pushNeedDevsTitle 是用户批准开开发会话后推送的接入语标题。
func pushNeedDevsTitle(n int, project string) string {
	return fmt.Sprintf("已批准开启 %d 个开发会话「%s」", n, project)
}

func pushNeedDevsBody(phrase string) string {
	return "在项目目录打开 Claude Code，输入：" + phrase
}

const (
	pushTestTitle   = "测试推送"
	pushTestBody    = "收到这条通知，说明这台设备的系统推送已开启。"
	notifyTestTitle = "纸鸢测试通知"
	notifyTestBody  = "收到这条消息，说明通知渠道配置正确。"
)

// ---------- 离开报告（copywriting.md 5.8） ----------

// 各事件在离开期间的默认推送原因（报告里显示）。
var awayEventReason = map[string]string{
	"decision": "新决策",
	"review":   "待验收",
	"reply":    "会话待回复",
	"approval": "等待授权",
	"device":   "设备离线",
	"guest":    "访客留言",
	"blocked":  "推进受阻",
	"draft":    "新草稿",
}

const (
	awaySettledTitle     = "可处理的事项已处理完"
	awaySettledPushTitle = "离开期间可处理的事项已处理完"
	awaySettledReason    = "阶段性报告"
	awayProxyQuiet       = "在授权范围内，主助理可以代答"
	awayNoGrant          = "主助理没有代答授权"
	awayPlanUserOnly     = "批准计划只由用户操作"
	awayNoAdvice         = "暂无主助理的验收建议"
)

// awayUnsure：决策提到了硬规则相关的词，主助理不代答。
func awayUnsure(word string) string { return "提到「" + word + "」，主助理不代答" }

// awayEscalated：主助理推给用户的决策，推送正文和原因。
func awayEscalatedBody(question, reason string) string {
	return brief(question, 80) + "（主助理：" + brief(reason, 60) + "）"
}

func awayEscalatedReason(reason string) string {
	return "主助理请你尽快查看：" + brief(reason, 60)
}

func awayAdvice(pass bool, reason string) string {
	if pass {
		return "主助理建议通过：" + reason
	}
	return "主助理建议退回：" + reason
}

// settledText 是「可处理的事项已处理完」的一句话汇总。
func settledText(c awayCounts) string {
	parts := []string{fmt.Sprintf("已交付 %d 条需求", c.Delivered), fmt.Sprintf("主助理处理 %d 项", c.Proxied+c.Released+c.Advised)}
	if c.Waiting > 0 {
		parts = append(parts, fmt.Sprintf("待处理 %d 项", c.Waiting))
	} else {
		parts = append(parts, "暂无待处理事项")
	}
	return strings.Join(parts, "，") + "。"
}

// 离开期间你在各设备上处理的事（报告里「你处理的」一行）。
const (
	awayPlanApproved = "批准了计划"
	awayPlanRejected = "退回了计划"
)

func awayStagePassed(seq int) string   { return fmt.Sprintf("通过了阶段 %d", seq) }
func awayStageReturned(seq int) string { return fmt.Sprintf("退回了阶段 %d", seq) }

// userStatusZh 是你改需求状态时报告里的一句话。
func userStatusZh(from, to string) string {
	switch {
	case from == store.ReqReview && to == store.ReqDone:
		return "验收通过"
	case from == store.ReqReview && to == store.ReqInProgress:
		return "退回修改"
	case from == store.ReqDraft && to == store.ReqReady:
		return "放行（草稿 → 待开始）"
	}
	return reqStatusZh[from] + " → " + reqStatusZh[to]
}

// 主助理没代答的原因（待处理决策卡上「主助理未代答」后面的一句）。
func holdHard(why string) string { return "硬规则：" + why }

func holdScope(risk string, unmarked bool, max string) string {
	if unmarked {
		return "超出授权：提问方未标风险档，按高风险计，授权上限为" + max
	}
	return "超出授权：" + risk + "，授权上限为" + max
}

func holdEnded(code string) string { return "授权窗口 " + code + " 已结束" }

// ---------- 会话时间线 ----------

// handoffHow：身份已由新会话接任（handed 为写了交接再接任）。
func handoffHow(by string, handed bool) string {
	if handed {
		return "已交接给「" + by + "」"
	}
	return "已由「" + by + "」接任"
}

// ---------- 分享链接的预览摘要（R-286）：IM 抓取 /s/<token> 时看到的标题和简介 ----------

const (
	// 通用宣传摘要：设了访问密码、失效、撤回、到期、链接无效时一律用它，不露分享名称和内容。
	ogPromoTitle = "纸鸢 Kitestring · 开源的多 agent 驾驶舱"
	ogPromoDesc  = "一块看板管住你每台机器上的 Claude Code 和 Codex 会话：看清每个会话在做什么，手机上就能回答会话等待的决策、指派下一条需求。AGPL-3.0 开源，github.com/NekroAI/kitestring"
	ogSiteName   = "纸鸢 Kitestring"
)

// ogShareDesc 是没设密码的有效分享的简介：几条需求、完成几条、最近更新时间（updated 为空表示没有更新记录）。
func ogShareDesc(reqs, done int, updated string) string {
	if reqs == 0 {
		return "暂无需求"
	}
	s := fmt.Sprintf("共 %d 条需求，已完成 %d 条", reqs, done)
	if updated != "" {
		s += "，最近更新 " + updated
	}
	return s
}

// copyTexts 列出本文件的全部文字（函数用占位参数取一次），给 copy_test.go 检查。
// ---------- 分享访客页（R-281）：免登录访客看到的提示 ----------

const (
	shareLinkInvalid    = "链接无效，请向分享者确认链接"
	shareLinkRevoked    = "这条链接已撤回"
	shareRevokedText    = "分享已撤回"
	shareExpiredText    = "分享已到期"
	shareExpiryPast     = "到期时间已过，改选以后的时间"
	shareAddrUnset      = "这个地址尚未填写，换一个地址，或先在「设置 → 访问地址」中填写" // R-636
	sharePasswordNeeded = "请输入访问密码"
	sharePasswordWrong  = "访问密码错误"
	shareNotIncluded    = "不在这个分享里"
	shareReadOnly       = "分享只能查看，不能修改"
	// 访客留言（R-281 第 4 段）
	shareCommentEmpty   = "留言不能为空"
	shareCommentTarget  = "只能在需求、决策、证据或阶段上留言"
	shareCommentTooMany = "留言过于频繁，10 分钟后再试"
	shareCommentPickReq = "选择要放入的需求（这个阶段里的需求）"
	// 资源库分享（R-365）
	shareCommentNoPerm     = "这条链接只能查看，不能留言"
	shareUploadNoPerm      = "这条链接不能上传文件"
	shareUploadUnavailable = "暂时不能上传，稍后再试"
	shareUploadTooMany     = "上传过于频繁，10 分钟后再试"
	shareUploadNoFile      = "没有收到文件"
	shareUploadType        = "只能上传 GLB 模型、FBX 动画、图片（PNG、JPEG、WebP、GIF、SVG）、音效（OGG、WAV）、字体（TTF、OTF、WOFF2）和录屏（MP4、WebM、MOV）"
	shareNoDownload        = "这个分享不提供原文件下载"
	shareUploadPickAs      = "选择收下为新版本还是附件"
	shareAssetPickAs       = "选择作为返工意见还是只送意见"
	// 挂在某一帧的留言（R-392）
	shareCommentShot = "截图只能是 PNG 或 JPEG，最大 5 MB"
)

// shareUploadTooBig 是访客上传的文件超出上限时的提示。
func shareUploadTooBig(glb, image, video int64) string {
	return fmt.Sprintf("文件太大：模型不能超过 %d MB、图片 %d MB、录屏 %d MB", glb, image, video)
}

// shareUploadKindMismatch：收下为新版本时类型要和素材一致。
func shareUploadKindMismatch(kind string) string {
	switch kind {
	case protocol.AssetPart:
		return "零件的新版本只能是 GLB 模型，可以收下为附件"
	case protocol.AssetAudio:
		return "音效的新版本只能是 OGG 或 WAV，可以收下为附件"
	case protocol.AssetFont:
		return "字体的新版本只能是 TTF、OTF 或 WOFF2，可以收下为附件"
	case protocol.AssetDoc:
		return "文档的新版本由会话重新推送，访客上传的文件可以收下为附件"
	}
	return "独立的图的新版本只能是图片，可以收下为附件"
}

// pushGuestCommentTitle / pushGuestUploadTitle / pushGuestBody 是访客留言、上传时的推送（R-365）。
func pushGuestCommentTitle(name string) string { return "访客「" + name + "」留言" }
func pushGuestUploadTitle(name string) string  { return "访客「" + name + "」上传了文件" }
func pushGuestBody(on, text string) string {
	if on == "" {
		return text
	}
	return on + "：" + text
}

// ---------- 凭据（R-295）：取用被拒的原因，记在取用记录里、显示在凭据详情的「结果」列 ----------

const (
	secretDenyPending    = "未填写值"
	secretDenyRevoked    = "授权已撤回"
	secretDenyExpired    = "授权已到期"
	secretDenyProject    = "项目不在授权范围内"
	secretDenyCommand    = "不在允许范围内"
	secretDenyDisk       = "未授权写入磁盘"
	secretDenyUnreadable = "值无法解密"
)

// shareCommentTooLong 是访客留言超出字数上限时的提示。
func shareCommentTooLong(n int) string { return fmt.Sprintf("留言最多 %d 字", n) }

// sharePasswordLocked 是访问密码错误次数过多后的提示。
func sharePasswordLocked(minutes int) string {
	return fmt.Sprintf("访问密码错误次数过多，请 %d 分钟后再试", minutes)
}

func copyTexts() map[string]string {
	out := map[string]string{}
	add := func(prefix string, m map[string]string) {
		for k, v := range m {
			out[prefix+"."+k] = v
		}
	}
	add("deliveryLabel", deliveryLabel)
	add("availLabel", availLabel)
	add("reqStatusZh", reqStatusZh)
	add("riskZh", riskZh)
	add("sysLabel", sysLabel)
	add("awayEventReason", awayEventReason)
	c := awayCounts{Delivered: 3, Proxied: 1, Released: 1, Advised: 1, Waiting: 2}
	for k, v := range map[string]string{
		"commsWatchLabel": commsWatchLabel, "commsNoticeLabel": commsNoticeLabel,
		"pushDecisionTitle": pushDecisionTitle("D-12"), "pushReviewTitle": pushReviewTitle("R-12"),
		"pushReviewBody": pushReviewBody("标题", 2, 3), "pushReviewBody0": pushReviewBody("标题", 0, 0),
		"pushReviewUnfinishedBody": pushReviewUnfinishedBody("标题"),
		"pushStageTitle":           pushStageTitle("P-3", 2), "pushStageBody": pushStageBody("计划", "阶段"),
		"pushPlanTitle": pushPlanTitle("P-3", false), "pushPlanTitleRevised": pushPlanTitle("P-3", true),
		"pushSessionTitle":          pushSessionTitle(pushWaitApproval, "甲") + pushSessionTitle(pushWaitReply, "甲"),
		"pushSessionBody":           pushSessionBody("Claude Code", "甲", "摘要。"), "pushSessionBody0": pushSessionBody("Codex", "", ""),
		"pushInferredApprovalTitle": pushInferredApprovalTitle("agy-pm"),
		"pushInferredApprovalBody":  pushInferredApprovalBody("17:00", "make test", "甲", "Ghostty"),
		"pushInferredApprovalBody0": pushInferredApprovalBody("17:00", "", "", ""),
		"pushDeviceLostTitle": pushDeviceLostTitle("甲"), "pushDeviceLostBody": pushDeviceLostBody,
		"pushNeedDevsTitle": pushNeedDevsTitle(2, "甲"), "pushNeedDevsBody": pushNeedDevsBody("甲"),
		"pushDraftTitle": pushDraftTitle([]string{"R-1", "R-2", "R-3"}), "pushDraftBody": pushDraftBody("主助理「甲」", []string{"标题"}, 0), "pushDraftBodyReleased": pushDraftBody("主助理「甲」", []string{"标题"}, 1),
		"pushDraftBodyMulti": pushDraftBody("主助理「甲」", []string{"标题一", "标题二"}, 1),
		"pushGuestCommentTitle": pushGuestCommentTitle("小王"), "pushGuestUploadTitle": pushGuestUploadTitle("小王"), "pushGuestBody": pushGuestBody("A-3「wheel」v2", "颜色再亮一点"),
		"shareUploadTooBig": shareUploadTooBig(50, 10, 50), "shareUploadKindMismatch": shareUploadKindMismatch(protocol.AssetPart), "shareUploadKindMismatch2": shareUploadKindMismatch(protocol.AssetImage), "shareUploadKindMismatch3": shareUploadKindMismatch(protocol.AssetAudio), "shareUploadKindMismatch4": shareUploadKindMismatch(protocol.AssetFont), "shareUploadKindMismatch5": shareUploadKindMismatch(protocol.AssetDoc),
		"pushTestTitle": pushTestTitle, "pushTestBody": pushTestBody, "notifyTestTitle": notifyTestTitle, "notifyTestBody": notifyTestBody,
		"awaySettledTitle": awaySettledTitle, "awaySettledPushTitle": awaySettledPushTitle, "awaySettledReason": awaySettledReason,
		"awayProxyQuiet": awayProxyQuiet, "awayNoGrant": awayNoGrant, "awayPlanUserOnly": awayPlanUserOnly, "awayNoAdvice": awayNoAdvice,
		"awayUnsure": awayUnsure("删除"), "awayEscalatedBody": awayEscalatedBody("问题", "理由"), "awayEscalatedReason": awayEscalatedReason("理由"),
		"awayAdvicePass": awayAdvice(true, "理由"), "awayAdviceReturn": awayAdvice(false, "理由"),
		"settledText": settledText(c), "settledText0": settledText(awayCounts{}),
		"awayPlanApproved": awayPlanApproved, "awayPlanRejected": awayPlanRejected,
		"awayStagePassed": awayStagePassed(2), "awayStageReturned": awayStageReturned(2),
		"userStatusZhPass": userStatusZh(store.ReqReview, store.ReqDone), "userStatusZhBack": userStatusZh(store.ReqReview, store.ReqInProgress),
		"userStatusZhRelease": userStatusZh(store.ReqDraft, store.ReqReady), "userStatusZhOther": userStatusZh(store.ReqReady, store.ReqBlocked),
		"holdHard": holdHard("验收只由用户决策"), "holdScope": holdScope("高风险", false, "中风险"), "holdScopeUnmarked": holdScope("", true, "低风险"),
		"holdEnded": holdEnded("G-3"), "handoffHow": handoffHow("甲", false), "handoffHowHanded": handoffHow("甲", true),
		"shareLinkInvalid": shareLinkInvalid, "shareLinkRevoked": shareLinkRevoked, "shareRevokedText": shareRevokedText, "shareExpiredText": shareExpiredText, "shareExpiryPast": shareExpiryPast, "shareAddrUnset": shareAddrUnset,
		"sharePasswordNeeded": sharePasswordNeeded, "sharePasswordWrong": sharePasswordWrong, "shareNotIncluded": shareNotIncluded, "shareReadOnly": shareReadOnly, "sharePasswordLocked": sharePasswordLocked(15),
		"ogPromoTitle": ogPromoTitle, "ogPromoDesc": ogPromoDesc, "ogSiteName": ogSiteName,
		"ogShareDesc": ogShareDesc(5, 2, "11-06 10:30"), "ogShareDesc0": ogShareDesc(0, 0, ""),
		"secretDenyPending": secretDenyPending, "secretDenyRevoked": secretDenyRevoked, "secretDenyExpired": secretDenyExpired, "secretDenyProject": secretDenyProject,
		"secretDenyCommand": secretDenyCommand, "secretDenyDisk": secretDenyDisk, "secretDenyUnreadable": secretDenyUnreadable,
		"shareCommentEmpty": shareCommentEmpty, "shareCommentTarget": shareCommentTarget, "shareCommentTooMany": shareCommentTooMany, "shareCommentPickReq": shareCommentPickReq, "shareCommentTooLong": shareCommentTooLong(2000),
		"shareCommentShot": shareCommentShot,
	} {
		out[k] = v
	}
	hookCopyTexts(out)
	discussCopyTexts(out)
	stallCopyTexts(out)
	residentRoleCopyTexts(out)
	stuckCopyTexts(out)
	silentCopyTexts(out)
	reqStallCopyTexts(out)
	codexWakeCopyTexts(out)
	compactCopyTexts(out)
	workspaceCopyTexts(out)
	return out
}

// ---------- 常驻身份异常变动与主助理不在线提醒（R-643，复用 R-642 推进受阻告警机制） ----------

const (
	alertNoAideTitle      = "主助理不在线"
	alertNoAideSummary    = "项目当前没有在线主助理，可开启主助理接任。"
	alertNoAideDetail     = "开启主助理后会继续协助整理需求与验收。"
	pushBlockedNoAideBody = "主助理不在线，可开启主助理接任。"
)

func alertResidentRoleChangedTitle(roleName, newRoleName string) string {
	if newRoleName != "" {
		return fmt.Sprintf("%s已变更为%s", roleName, newRoleName)
	}
	return fmt.Sprintf("%s身份已清除", roleName)
}

func alertResidentRoleChangedSummary(roleName string, waitingCodes []string) string {
	if len(waitingCodes) >= 3 {
		return fmt.Sprintf("当前没有在线%s，%s需求无法推进。", roleName, joinCodesZh(waitingCodes))
	}
	if len(waitingCodes) > 0 {
		return fmt.Sprintf("当前没有在线%s，%s 无法推进。", roleName, joinCodesZh(waitingCodes))
	}
	return fmt.Sprintf("当前没有在线%s，可开启%s接任。", roleName, roleName)
}

func alertResidentRoleChangedDetail(sessionTitle, roleName, newRoleName string, isPM, hasWaiting bool) string {
	var what string
	if newRoleName != "" {
		what = fmt.Sprintf("会话「%s」原为%s，现已变更为%s。", sessionTitle, roleName, newRoleName)
	} else {
		what = fmt.Sprintf("会话「%s」原为%s，现已清除身份。", sessionTitle, roleName)
	}
	if isPM {
		if hasWaiting {
			return what + "开启主调度后会继续推进，也可以把下面的需求直接指派给在线会话。"
		}
		return what + "开启主调度后会继续推进。"
	}
	return what + "开启主助理后会继续协助整理需求与验收。"
}

func pushResidentRoleChangedBody(sessionTitle, roleName, newRoleName string) string {
	if newRoleName != "" {
		return fmt.Sprintf("会话「%s」原为%s，现已变更为%s，当前没有在线%s。", sessionTitle, roleName, newRoleName, roleName)
	}
	return fmt.Sprintf("会话「%s」原为%s，现已清除身份，当前没有在线%s。", sessionTitle, roleName, roleName)
}

func residentRoleCopyTexts(out map[string]string) {
	for k, v := range map[string]string{
		"alertNoAideTitle":                 alertNoAideTitle,
		"alertNoAideSummary":               alertNoAideSummary,
		"alertNoAideDetail":                alertNoAideDetail,
		"pushBlockedNoAideBody":            pushBlockedNoAideBody,
		"alertResidentRoleChangedTitlePM":  alertResidentRoleChangedTitle("主调度", "开发"),
		"alertResidentRoleClearedTitlePM":  alertResidentRoleChangedTitle("主调度", ""),
		"alertResidentRoleChangedTitleAid": alertResidentRoleChangedTitle("主助理", "开发"),
		"alertResidentRoleSummary0":        alertResidentRoleChangedSummary("主调度", nil),
		"alertResidentRoleSummary1":        alertResidentRoleChangedSummary("主调度", []string{"R-641"}),
		"alertResidentRoleSummary3":        alertResidentRoleChangedSummary("主调度", []string{"R-641", "R-642", "R-643"}),
		"alertResidentRoleDetailPMWait":    alertResidentRoleChangedDetail("甲", "主调度", "开发", true, true),
		"alertResidentRoleDetailPMIdle":    alertResidentRoleChangedDetail("甲", "主调度", "", true, false),
		"alertResidentRoleDetailAide":      alertResidentRoleChangedDetail("甲", "主助理", "开发", false, false),
		"pushResidentRoleChangedBody":      pushResidentRoleChangedBody("甲", "主调度", "开发"),
		"pushResidentRoleClearedBody":      pushResidentRoleChangedBody("甲", "主助理", ""),
	} {
		out[k] = v
	}
}

// ---------- 推进受阻告警与推送（R-642） ----------

const (
	alertStorageAuthTitle   = "无法访问附件目录"
	alertStorageAuthSummary = "纸鸢无法访问附件目录，请在 Mac 上允许访问，恢复后自动消除。"
	alertStorageAuthPush    = "纸鸢无法访问附件目录，请在 Mac 上允许访问。"
	alertStorageDownTitle   = "附件目录不可用"
	alertStorageDownSummary = "纸鸢无法访问附件目录，检查外置硬盘或目录权限后会自动恢复。"

	alertNoPMSummary   = "项目无在线主调度，可开启主调度或手动指派。"
	alertIdlePMSummary = "项目有在线主调度，但待开始需求超过 10 分钟未指派，可查看或手动指派。"
)

// pushDraftTitle 是会话记下草稿的推送标题（R-668）：「新草稿 R-12」，合并的几条按 3.10 写「R-1、R-2」「R-1 等 3 条」。
func pushDraftTitle(codes []string) string { return "新草稿 " + joinCodesZh(codes) }

// pushDraftBody 是会话记下草稿的推送正文（R-668）：who 记下了几条、各是什么；released 条已被主调度 / 主助理放行。
func pushDraftBody(who string, titles []string, released int) string {
	if len(titles) == 1 {
		if released > 0 {
			return who + "记下并放行了：" + titles[0]
		}
		return who + "记下了草稿：" + titles[0]
	}
	s := fmt.Sprintf("%s记下了 %d 条草稿：%s", who, len(titles), strings.Join(titles, "；"))
	if released > 0 {
		s += fmt.Sprintf("。其中 %d 条已放行", released)
	}
	return s
}

// joinCodesZh 按 docs/copywriting.md 3.10 拼需求编号列表：2 条以内全写，3 条及以上写「R-1 等 3 条」。
func joinCodesZh(codes []string) string {
	switch len(codes) {
	case 0:
		return ""
	case 1:
		return codes[0]
	case 2:
		return codes[0] + "、" + codes[1]
	default:
		return fmt.Sprintf("%s 等 %d 条", codes[0], len(codes))
	}
}

func alertNoPMTitle(codes []string) string {
	if len(codes) >= 3 {
		return fmt.Sprintf("主调度不在线，%s需求无法推进", joinCodesZh(codes))
	}
	return fmt.Sprintf("主调度不在线，%s 无法推进", joinCodesZh(codes))
}

func alertNoPMDetail(project string, codes []string) string {
	return "开启主调度后会继续推进，也可以把下面的需求直接指派给在线会话。"
}

func alertIdlePMTitle(codes []string) string {
	if len(codes) >= 3 {
		return fmt.Sprintf("%s待开始需求长时间未指派", joinCodesZh(codes))
	}
	return fmt.Sprintf("%s 长时间未指派", joinCodesZh(codes))
}

func alertIdlePMDetail(project string, codes []string) string {
	who := "当前项目"
	if strings.TrimSpace(project) != "" {
		who = "项目「" + project + "」"
	}
	return fmt.Sprintf("%s当前没有运行中的任务，上述 %d 条待开始需求已等待超过 10 分钟仍未指派。可以查看主调度状态，或直接打开下方需求手动指派。", who, len(codes))
}

func pushBlockedProjectTitle(project string) string {
	if strings.TrimSpace(project) == "" {
		return "推进受阻"
	}
	return "推进受阻「" + project + "」"
}

func pushBlockedReqTitle(code string) string { return "推进受阻 " + code }

func pushBlockedNoPMBody(codes []string) string {
	return alertNoPMTitle(codes) + "，可开启主调度或手动指派。"
}

func pushBlockedIdlePMBody(codes []string) string {
	return alertIdlePMTitle(codes) + "，可查看主调度或手动指派。"
}

func pushUnstartedOverdueBody(code, sessionName string) string {
	if strings.TrimSpace(sessionName) != "" {
		return fmt.Sprintf("%s 已指派给%s，提醒后仍未开始处理。", code, sessionName)
	}
	return fmt.Sprintf("%s 已指派，提醒后仍未开始处理。", code)
}

func pushNoOwnerOverdueBody(code string) string {
	return fmt.Sprintf("%s 处于进行中但已无会话处理，且项目暂无在线主调度。", code)
}

func stallCopyTexts(out map[string]string) {
	for k, v := range map[string]string{
		"alertStorageAuthTitle":   alertStorageAuthTitle,
		"alertStorageAuthSummary": alertStorageAuthSummary,
		"alertStorageAuthPush":    alertStorageAuthPush,
		"alertStorageDownTitle":   alertStorageDownTitle,
		"alertStorageDownSummary": alertStorageDownSummary,
		"alertNoPMSummary":        alertNoPMSummary,
		"alertIdlePMSummary":      alertIdlePMSummary,
		"alertNoPMTitle1":         alertNoPMTitle([]string{"R-641"}),
		"alertNoPMTitle2":         alertNoPMTitle([]string{"R-641", "R-642"}),
		"alertNoPMTitle3":         alertNoPMTitle([]string{"R-641", "R-642", "R-643"}),
		"alertNoPMDetail":         alertNoPMDetail("纸鸢", []string{"R-641", "R-642"}),
		"alertIdlePMTitle1":       alertIdlePMTitle([]string{"R-641"}),
		"alertIdlePMTitle3":       alertIdlePMTitle([]string{"R-641", "R-642", "R-643"}),
		"alertIdlePMDetail":       alertIdlePMDetail("纸鸢", []string{"R-641", "R-642"}),
		"pushBlockedProjectTitle": pushBlockedProjectTitle("纸鸢"),
		"pushBlockedReqTitle":     pushBlockedReqTitle("R-641"),
		"pushBlockedNoPMBody":     pushBlockedNoPMBody([]string{"R-641", "R-642"}),
		"pushBlockedIdlePMBody":   pushBlockedIdlePMBody([]string{"R-641", "R-642"}),
		"pushUnstartedOverdue":    pushUnstartedOverdueBody("R-641", "「甲」"),
		"pushNoOwnerOverdue":      pushNoOwnerOverdueBody("R-641"),
	} {
		out[k] = v
	}
}

// ---------- 连接（R-507）：事件状态、处理记录、唤醒摘要、申请决策卡、接收密钥凭据（术语见 copywriting.md 5.13） ----------

// hookEventStatusZh 是外部事件的状态（statusSets.hookEvent），与前端 link.evStatus 一致。
var hookEventStatusZh = map[string]string{store.HookEvNew: "待查看", store.HookEvViewed: "已查看", store.HookEvIgnored: "已忽略"}

// hookActZh 是规则动作的显示名，与前端 link.act 一致。
var hookActZh = map[string]string{store.HookActArchive: "只存档", store.HookActWakePM: "唤醒主调度", store.HookActWakeAide: "唤醒主助理", store.HookActWakeWait: "唤醒等待的会话"}

// 事件详情「处理记录」里的条目（时间线句式，copywriting.md 3.7）。
const (
	hookLogReceived    = "纸鸢收到了事件"
	hookLogWakeSkipped = "未唤醒：同一去重键 10 分钟内已唤醒过"
)

func hookLogMerged(n int) string {
	return fmt.Sprintf("纸鸢第 %d 次收到同一去重键的事件，已合并", n)
}

// hookLogWoke：who 是身份名，或已加「」的会话名；corr 非空时注明关联号。
func hookLogWoke(who, corr string) string {
	s := "按规则唤醒了" + who
	if corr != "" {
		s += "（关联号 " + corr + "）"
	}
	return s
}

// hookLogStatus：actor 改了事件状态（status 为空表示只写备注）。
func hookLogStatus(actor, status, note string) string {
	s := actor
	if status != "" {
		s += "标为" + status
		if note != "" {
			s += "：" + note
		}
		return s
	}
	return s + "备注：" + note
}

// hookWokeSummary 是事件列表上「已唤醒」标记的悬停说明。
func hookWokeSummary(names []string) string { return "已唤醒" + strings.Join(names, "、") }

// 开通申请与唤醒规则的决策卡（问题写成陈述，与 need.go 等后端决策一致）。
func hookCreateQuestion(name, slug string) string {
	return fmt.Sprintf("开通接收地址「%s」（%s）", name, slug)
}

func hookCreateContext(reason string) string {
	return "申请理由：" + reason + "\n批准后生成接收地址和密钥，密钥存为凭据。之后可以随时暂停接收、更换密钥或撤销。"
}

func hookRuleQuestion(name string, n int) string {
	return fmt.Sprintf("为「%s」启用 %d 条唤醒规则", name, n)
}

func hookRuleContext(name, slug string, n int) string {
	return fmt.Sprintf("「%s」（%s）有 %d 条唤醒规则新增或修改。批准后生效，批准前不参与匹配。同一去重键 10 分钟内最多唤醒一次，唤醒消息只含来源、类型、标题和事件编号。", name, slug, n)
}

const (
	hookCreateTableTitle = "接收设置"
	hookTypesTableTitle  = "事件类型"
	hookRuleTableTitle   = "待批准的唤醒规则"
	hookAttachNone       = "不接收"
)

func hookAttachDesc(kinds string, fileMB, totalMB int64, n, days int) string {
	return fmt.Sprintf("%s · 单个不超过 %d MB · 每条最多 %d 个、合计不超过 %d MB · 保留 %d 天", kinds, fileMB, n, totalMB, days)
}

// 批准开通时生成的凭据：名称、用途和取用记录里的原因。
func hookSecretName(project, name, slug string) string {
	if project != "" {
		return fmt.Sprintf("接收密钥：%s / %s（%s）", project, name, slug)
	}
	return fmt.Sprintf("接收密钥：%s（%s）", name, slug)
}

func hookSecretPurpose(name, slug string) string {
	return fmt.Sprintf("接收地址「%s」（%s）的密钥和地址，外部服务部署时取用。", name, slug)
}

func hookSecretCreated(name, slug string) string {
	return fmt.Sprintf("批准接收地址「%s」（%s）时生成", name, slug)
}

const hookSecretRotated = "更换了接收密钥"

func hookSecretRevoked(name string) string { return fmt.Sprintf("接收地址「%s」已撤销", name) }

// hookCopyTexts 给 copyTexts 登记本节的文字。
func hookCopyTexts(out map[string]string) {
	for k, v := range hookEventStatusZh {
		out["hookEventStatusZh."+k] = v
	}
	for k, v := range hookActZh {
		out["hookActZh."+k] = v
	}
	for k, v := range map[string]string{
		"hookLogReceived": hookLogReceived, "hookLogWakeSkipped": hookLogWakeSkipped, "hookLogMerged": hookLogMerged(3),
		"hookLogWoke": hookLogWoke("主调度", ""), "hookLogWokeCorr": hookLogWoke("「甲」", "job-42"),
		"hookLogStatus": hookLogStatus("你", "已查看", ""), "hookLogStatusNote": hookLogStatus("主助理", "已忽略", "重复上报"), "hookLogNote": hookLogStatus("你", "", "已转需求"),
		"hookWokeSummary":    hookWokeSummary([]string{"主调度", "「甲」"}),
		"hookCreateQuestion": hookCreateQuestion("官网反馈", "site-feedback"), "hookCreateContext": hookCreateContext("收集反馈"),
		"hookRuleQuestion": hookRuleQuestion("官网反馈", 2), "hookRuleContext": hookRuleContext("官网反馈", "site-feedback", 2),
		"hookCreateTableTitle": hookCreateTableTitle, "hookTypesTableTitle": hookTypesTableTitle, "hookRuleTableTitle": hookRuleTableTitle,
		"hookAttachNone": hookAttachNone, "hookAttachDesc": hookAttachDesc("image/*、.log", 5, 20, 10, 30),
		"hookSecretName": hookSecretName("纸鸢", "官网反馈", "site-feedback"), "hookSecretName0": hookSecretName("", "官网反馈", "site-feedback"),
		"hookSecretPurpose": hookSecretPurpose("官网反馈", "site-feedback"), "hookSecretCreated": hookSecretCreated("官网反馈", "site-feedback"),
		"hookSecretRotated": hookSecretRotated, "hookSecretRevoked": hookSecretRevoked("官网反馈"),
	} {
		out[k] = v
	}
}

// ---------- Codex 原生队列唤醒状态文案（R-902，遵守 docs/copywriting.md） ----------

const (
	codexWakeReadyReason             = "Codex 队列可唤醒"
	codexWakeQueuedReason            = "已提交唤醒，等待会话开始新一轮"
	codexWakeExpiredReason           = "等待新一轮超时，尚未确认开始，等待下次对话时送达"
	codexWakeFailedFallbackReason    = "唤醒未成功，等待下次对话时送达"
	codexWakeNoCapReason             = "设备暂不支持 Codex 队列唤醒，等待下次对话时送达"
	codexWakeOldDaemonReason         = "设备上的纸鸢版本较旧，不支持 Codex 队列唤醒，等待下次对话时送达"
	codexWakeUnauthorizedReason      = "设备未允许 Codex 自动开启，不自动唤醒，等待下次对话时送达"
	codexWakeProjectBlockedReason    = "项目已禁止自动开启会话，不自动唤醒，等待下次对话时送达"
	codexWakeApprovalReason          = "等待授权，完成确认后送达"
	codexWakeOfflineDeviceReason     = "设备离线，无法确认会话状态，消息仅暂存"
	codexWakeBadUUIDReason           = "会话标识不可用于队列唤醒，等待下次对话时送达"
	codexWebUnmatchedDeliveredReason = "已送达，未匹配到新一轮"
)

func codexWakeFailedReason(reason string) string {
	return "唤醒未成功：" + strings.TrimSpace(reason) + "，等待下次对话时送达"
}

func codexWakeCopyTexts(out map[string]string) {
	for k, v := range map[string]string{
		"codexWakeReadyReason":             codexWakeReadyReason,
		"codexWakeQueuedReason":            codexWakeQueuedReason,
		"codexWakeExpiredReason":           codexWakeExpiredReason,
		"codexWakeFailedFallbackReason":    codexWakeFailedFallbackReason,
		"codexWakeFailedReason":            codexWakeFailedReason("未找到会话"),
		"codexWakeNoCapReason":             codexWakeNoCapReason,
		"codexWakeOldDaemonReason":         codexWakeOldDaemonReason,
		"codexWakeUnauthorizedReason":      codexWakeUnauthorizedReason,
		"codexWakeProjectBlockedReason":    codexWakeProjectBlockedReason,
		"codexWakeApprovalReason":          codexWakeApprovalReason,
		"codexWakeOfflineDeviceReason":     codexWakeOfflineDeviceReason,
		"codexWakeBadUUIDReason":           codexWakeBadUUIDReason,
		"codexWebUnmatchedDeliveredReason": codexWebUnmatchedDeliveredReason,
	} {
		out[k] = v
	}
}

// ---------- 按申请压缩上下文文案（R-904，遵守 docs/copywriting.md） ----------

const (
	compactStatusRequested   = "已申请"
	compactStatusWaitingIdle = "等待空闲"
	compactStatusRunning     = "压缩中"
	compactStatusConfirmed   = "已确认压缩"
	compactStatusRecovered   = "已恢复"
	compactStatusFailed      = "压缩失败"
	compactStatusCancelled   = "已取消"
	compactStatusUnknown     = "结果未知"

	compactUnsupportedHostReason = "仅纸鸢托管的 Antigravity 会话支持按申请压缩上下文"
	compactNotManagedReason      = "手动开启的会话不支持按申请压缩上下文，请在终端手动执行 /compact"
	compactDeviceRevokedReason   = "设备已移除"
	compactDeviceOfflineReason   = "设备当前离线"
	compactOldDaemonReason       = "设备上的纸鸢版本较旧，更新后可使用"
	compactNotInstalledReason    = "设备未安装 Antigravity"
	compactDeviceDisabledReason  = "设备未开启「允许按申请压缩上下文」，可在「设置 → 设备」开启"
	compactProjectDisabledReason = "当前项目已禁止按申请压缩上下文"
	compactNoLiveACPReason       = "当前会话未由纸鸢后台服务托管连接，请手动执行 /compact"
	compactNoCommandReason       = "当前会话未公布 compact 命令，请手动执行 /compact"
	compactNoVerifyReason        = "未读取到会话记录，无法确认压缩结果，请手动执行 /compact"
	compactNoReplyReason         = "会话尚未完成首轮回复，请完成一轮对话后再申请"
	compactPausedDeliveryReason  = "正在压缩上下文，完成后按序送达"
	compactACPReachableReason    = "后台连接可直接送达"
)

func compactLowVersionReason(ver string) string {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		return "未读到 Antigravity 版本，需更新至 " + protocol.AgyACPCompactMinVersion + " 及以上"
	}
	return "Antigravity 版本过低（当前 " + ver + "，需要 " + protocol.AgyACPCompactMinVersion + " 及以上）"
}

func compactCopyTexts(out map[string]string) {
	for k, v := range map[string]string{
		"compactStatusRequested":       compactStatusRequested,
		"compactStatusWaitingIdle":     compactStatusWaitingIdle,
		"compactStatusRunning":         compactStatusRunning,
		"compactStatusConfirmed":       compactStatusConfirmed,
		"compactStatusRecovered":       compactStatusRecovered,
		"compactStatusFailed":          compactStatusFailed,
		"compactStatusCancelled":       compactStatusCancelled,
		"compactStatusUnknown":         compactStatusUnknown,
		"compactUnsupportedHostReason": compactUnsupportedHostReason,
		"compactNotManagedReason":      compactNotManagedReason,
		"compactDeviceRevokedReason":   compactDeviceRevokedReason,
		"compactDeviceOfflineReason":   compactDeviceOfflineReason,
		"compactOldDaemonReason":       compactOldDaemonReason,
		"compactNotInstalledReason":    compactNotInstalledReason,
		"compactDeviceDisabledReason":  compactDeviceDisabledReason,
		"compactProjectDisabledReason": compactProjectDisabledReason,
		"compactNoLiveACPReason":       compactNoLiveACPReason,
		"compactNoCommandReason":       compactNoCommandReason,
		"compactNoVerifyReason":        compactNoVerifyReason,
		"compactNoReplyReason":         compactNoReplyReason,
		"compactPausedDeliveryReason":  compactPausedDeliveryReason,
		"compactACPReachableReason":    compactACPReachableReason,
		"compactLowVersionReason":      compactLowVersionReason("1.5.25"),
		"compactLowVersionReasonEmpty": compactLowVersionReason(""),
	} {
		out[k] = v
	}
}
