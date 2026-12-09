// 访客讨论（R-556）的纯函数：头像匹配、@ 解析与补全、长度上限、名字校验、侧栏未读 / @ 计数、读取时间。
// 和后端 internal/hub/discuss.go 的规则一致（名字 2～24 字只用中文、字母、数字、单空格、- 和 _；@ 取能匹配上的最长名字；正文上限 2000 字）。

import { linkURL } from './share.ts'
import { isSessionEnded, type SessionStateInput } from './sessionState.ts'

// MSG_MAX：消息正文字数上限（按字符数，和后端 utf8.RuneCountInString 一致）。
export const MSG_MAX = 2000

export const charCount = (s: string) => [...s.trim()].length
export const overLimit = (s: string) => charCount(s) > MSG_MAX

// longSummary：超长消息转成文件发送时，正文保留开头几行做摘要（全文在附件里）。
export const SUMMARY_LINES = 3
export const SUMMARY_MAX = 300
export function longSummary(text: string, lines = SUMMARY_LINES): string {
  const head = text
    .trim()
    .split('\n')
    .filter((l) => l.trim())
    .slice(0, lines)
    .join('\n')
  const cs = [...head]
  return cs.length > SUMMARY_MAX ? cs.slice(0, SUMMARY_MAX).join('') + '…' : head
}

// ---------- 名字 ----------

export const DISCUSS_NAME_MAX = 24
const NAME_CHAR = /[\p{Script=Han}A-Za-z0-9_-]/u
const asciiNameChar = (c: string) => /^[A-Za-z0-9_-]$/.test(c)

export type NameProblem = '' | 'empty' | 'length' | 'chars'
// nameProblem：@ 名的问题（R-589：2～24 字，可用中文、字母、数字、单空格、- 和 _，不支持连续空格或其它符号）。
export function nameProblem(raw: string): NameProblem {
  const s = raw.trim().replace(/^@/, '').trim()
  if (!s) return 'empty'
  const cs = [...s]
  if (s.includes('  ') || cs.some((c) => c !== ' ' && !NAME_CHAR.test(c))) return 'chars'
  if (cs.length < 2 || cs.length > DISCUSS_NAME_MAX) return 'length'
  return ''
}
export const validName = (s: string) => nameProblem(s) === ''

// ---------- 头像 ----------

export type Family = 'claude' | 'openai' | 'gemini' | 'deepseek' | 'other'
// modelFamily：按模型名前缀认出厂商，认不出的归「other」（兜底图标）；没报模型时按工具认；isAI 为真时兜底为 'other'（通用 AI 头像），人返回 null。
export function modelFamily(model?: string | null, tool?: string | null, isAI?: boolean | null): Family | null {
  const m = (model ?? '').trim().toLowerCase()
  if (m) {
    if (m.startsWith('claude') || m.startsWith('anthropic')) return 'claude'
    if (/^(gpt|chatgpt|codex|openai|o\d)/.test(m)) return 'openai'
    if (m.startsWith('gemini') || m.startsWith('google')) return 'gemini'
    if (m.startsWith('deepseek')) return 'deepseek'
    return 'other'
  }
  const tl = (tool ?? '').trim().toLowerCase()
  if (tl) {
    if (tl.includes('claude')) return 'claude'
    if (tl.includes('codex') || tl.includes('openai')) return 'openai'
    if (tl === 'agy' || tl.includes('gemini')) return 'gemini'
    if (tl === 'dsh' || tl.includes('deepseek')) return 'deepseek'
  }
  return isAI ? 'other' : null
}

// groupMembers：把声明了 parent_id 的访客 AI（或派生身份）挂到在列表里的对应本人下方，其余保持顶层顺序（R-589）。
export function groupMembers<T extends { id: string; parent_id?: string | null }>(members: T[]): { member: T; children: T[] }[] {
  const ids = new Set(members.map((m) => m.id))
  const kids = new Map<string, T[]>()
  const roots: T[] = []
  for (const m of members) {
    if (m.parent_id && m.parent_id !== m.id && ids.has(m.parent_id)) {
      const list = kids.get(m.parent_id) ?? []
      list.push(m)
      kids.set(m.parent_id, list)
    } else {
      roots.push(m)
    }
  }
  return roots.map((member) => ({ member, children: kids.get(member.id) ?? [] }))
}

// initial：名字首字（人的头像）。
export const initial = (name: string) => [...name.trim()][0]?.toUpperCase() ?? '?'

// ---------- @ ----------

export type Named = { id: string; name: string }
export type Segment = { text: string; id?: string }

// segments：把正文切成普通文字和 @ 标记。每个 @ 后取能匹配上的最长名字（不分大小写）；
// 名字后面紧跟的若还是字母、数字、- _，说明是另一个更长的名字，不算。名字后可以紧跟中文。
export function segments(text: string, members: Named[]): Segment[] {
  const cands = members.filter((m) => m.name).map((m) => ({ low: m.name.toLowerCase(), id: m.id })).sort((a, b) => b.low.length - a.low.length)
  const low = text.toLowerCase()
  const out: Segment[] = []
  let plain = 0
  for (let i = 0; i < text.length; i++) {
    if (text[i] !== '@') continue
    const rest = low.slice(i + 1)
    const hit = cands.find((c) => rest.startsWith(c.low) && !asciiNameChar(rest.charAt(c.low.length)))
    if (!hit) continue
    if (i > plain) out.push({ text: text.slice(plain, i) })
    const end = i + 1 + hit.low.length
    out.push({ text: text.slice(i, end), id: hit.id })
    plain = end
    i = end - 1
  }
  if (plain < text.length) out.push({ text: text.slice(plain) })
  return out
}

// mentioned：正文 @ 到的参与者 ID（去重，按出现顺序）。
export function mentioned(text: string, members: Named[]): string[] {
  const out: string[] = []
  for (const s of segments(text, members)) if (s.id && !out.includes(s.id)) out.push(s.id)
  return out
}

// mentionQuery：光标前正在输入的 @ 名（@ 后到光标只有名字字符）；@ 前面是字母数字（像邮箱）时不算。
export function mentionQuery(text: string, caret: number): { start: number; query: string } | null {
  let i = caret - 1
  while (i >= 0 && text[i] !== '@') {
    if (!NAME_CHAR.test(text[i])) return null
    i--
  }
  if (i < 0) return null
  if (i > 0 && asciiNameChar(text[i - 1])) return null
  const query = text.slice(i + 1, caret)
  if ([...query].length > DISCUSS_NAME_MAX) return null
  return { start: i, query }
}

// filterMentions：补全候选。前缀匹配在前，包含在后；不分大小写。
export function filterMentions<T extends Named>(list: T[], query: string): T[] {
  const q = query.toLowerCase()
  const pre = list.filter((m) => m.name && m.name.toLowerCase().startsWith(q))
  const mid = list.filter((m) => m.name && !m.name.toLowerCase().startsWith(q) && m.name.toLowerCase().includes(q))
  return [...pre, ...mid]
}

// applyMention：把 start..caret 的「@查询」换成「@名字 」，返回新正文和光标位置。
export function applyMention(text: string, start: number, caret: number, name: string): { text: string; caret: number } {
  const ins = `@${name} `
  const after = text.slice(caret).replace(/^ /, '')
  return { text: text.slice(0, start) + ins + after, caret: start + ins.length }
}

// ---------- 侧栏计数 ----------

export type DiscussMark = { unread: number; mention_count: number; paused: boolean; status: string }
// sideMark：侧栏一行的标记——有人 @ 你：朱砂 @；只是新消息：灰色数字；暂停另画暂停图标。
export function sideMark(d: DiscussMark): { mention: boolean; unread: number; paused: boolean } {
  return { mention: d.mention_count > 0, unread: d.mention_count > 0 ? 0 : d.unread, paused: d.status === 'active' && d.paused }
}
// anyMention：任意讨论有未读的 @ 你（手机「更多」胶囊的小点变朱砂）。
export const anyMention = (list: DiscussMark[]) => list.some((d) => d.mention_count > 0)
export const mentionTotal = (list: DiscussMark[]) => list.reduce((n, d) => n + d.mention_count, 0)

// ---------- 读取时间 ----------

export const ONLINE_MS = 2 * 60_000
export type ReadState = { kind: 'online' } | { kind: 'read'; at: string } | { kind: 'offline' }
// readState：参与者最近一次读取。会话按会话状态算在线；访客 2 分钟内读取过算在线（后端给 online）。
// 不在线时有读取记录写「x 前读取」，从没读过写「离线」。
export function readState(m: { online: boolean; last_read_at?: string | null; kind: string }): ReadState {
  if (m.online) return { kind: 'online' }
  if (m.last_read_at) return { kind: 'read', at: m.last_read_at }
  return { kind: 'offline' }
}

// offlineMentions：正文 @ 到、但不在线（或已停止等待）的参与者（不含自己、你本人）：发送前提示「对方下次读取时收到」。
export function offlineMentions<T extends Named & { online: boolean; kind: string; state?: string; ai_state?: string | null }>(text: string, members: T[], me: string): T[] {
  const ids = mentioned(text, members)
  return members.filter((m) => ids.includes(m.id) && m.id !== me && m.kind !== 'owner' && m.state !== 'removed' && (!m.online || m.ai_state === 'stopped' || m.ai_state === 'offline'))
}

// ---------- AI 实时状态与已读位置（R-588） ----------

// dropLiveReaders：这条消息正显示某些 AI 的处理中标记时，已读头像里去掉它们，免得同一个 AI 画两遍（R-632）；
// 标记不在这条消息上（liveAis 为空）时原样返回，别的 AI 不受影响。
export function dropLiveReaders<M extends { id: string }>(readers: M[] | undefined, liveAis: { id: string }[] | undefined): M[] | undefined {
  if (!readers || !liveAis?.length) return readers
  const ids = new Set(liveAis.map((m) => m.id))
  return readers.filter((r) => !ids.has(r.id))
}

// sideMarkLimits：消息气泡外侧底部的「正在回复 / 已读头像」显示上限（R-690）。
// 窄屏（compact）同时展示两者时收紧已读头像上限，避免 375px 宽屏长气泡外侧溢出视口。
export function sideMarkLimits(compact: boolean, hasLive: boolean): { liveMax: number; readMax: number } {
  if (compact) return { liveMax: 3, readMax: hasLive ? 1 : 2 }
  return { liveMax: 3, readMax: hasLive ? 3 : 4 }
}

// sliceSideMarks：把同条消息外侧轨道上的正在回复 AI 与已读 AI 统一去重并按上限裁切（R-690）。
// allReaders 保留去重后的完整已读名单，供悬停提示显示。
export function sliceSideMarks<M extends { id: string }>(
  readers: M[] | undefined,
  liveAis: M[] | undefined,
  compact: boolean,
): { live: M[]; read: M[]; readMore: number; allReaders: M[] } {
  const hasLive = !!liveAis?.length
  const { liveMax, readMax } = sideMarkLimits(compact, hasLive)
  const live = hasLive ? liveAis.slice(0, liveMax) : []
  const allReaders = dropLiveReaders(readers, live) ?? []
  const read = allReaders.slice(0, readMax)
  return { live, read, readMore: Math.max(0, allReaders.length - read.length), allReaders }
}

export type AIState = 'waiting' | 'replying' | 'processing' | 'stopped' | 'offline'

export const isAIMember = (m: { kind: string; is_ai?: boolean | null }) => m.kind === 'session' || !!m.is_ai

// aiReadMarks：按已有的 read_seq 算出每条文字消息外侧应显示的「已读到这里」的 AI 参与者（只含在场 AI，不含该条发言者自己）。
export function aiReadMarks<M extends { id: string; kind: string; is_ai?: boolean | null; state?: string; read_seq?: number | null }>(
  msgs: { seq: number; kind: string; member_id?: string }[],
  members: M[],
): Map<number, M[]> {
  const out = new Map<number, M[]>()
  const textMsgs = msgs.filter((m) => m.kind === 'text')
  if (!textMsgs.length) return out
  for (const p of members) {
    if (!isAIMember(p) || p.state === 'removed' || p.state === 'invited') continue
    const rseq = p.read_seq ?? 0
    if (rseq <= 0) continue
    let hit: { seq: number; member_id?: string } | undefined
    for (let i = textMsgs.length - 1; i >= 0; i--) {
      if (textMsgs[i].seq <= rseq) {
        hit = textMsgs[i]
        break
      }
    }
    if (!hit || hit.member_id === p.id) continue
    const list = out.get(hit.seq) ?? []
    list.push(p)
    out.set(hit.seq, list)
  }
  return out
}

// aiUnreadCount：一位 AI 参与者相对当前消息流的未读条数；讨论暂无文字消息返回 null，0 表示已读到最新。
export function aiUnreadCount(
  m: { id: string; kind: string; is_ai?: boolean | null; read_seq?: number | null },
  msgs: { seq: number; kind: string; member_id?: string }[],
  lastSeq = 0,
): number | null {
  if (!isAIMember(m)) return null
  const textMsgs = msgs.filter((x) => x.kind === 'text')
  const latest = textMsgs.length ? textMsgs[textMsgs.length - 1].seq : lastSeq
  if (latest <= 0) return null
  const rseq = m.read_seq ?? 0
  if (rseq >= latest) return 0
  if (textMsgs.length && (rseq === 0 || textMsgs[0].seq <= rseq + 1)) {
    const n = textMsgs.filter((x) => x.seq > rseq && x.member_id !== m.id).length
    if (n > 0 || textMsgs[0].seq <= rseq + 1) return n
  }
  return Math.max(0, latest - rseq)
}

// aiActivitySummary：输入框上方一行要展示的「正在回复 / 正在处理」AI 参与者。
export function aiActivitySummary<M extends { kind: string; is_ai?: boolean | null; state?: string; ai_state?: string | null }>(members: M[]): { replying: M[]; processing: M[] } {
  const replying: M[] = []
  const processing: M[] = []
  for (const m of members) {
    if (!isAIMember(m) || m.state === 'removed' || m.state === 'invited') continue
    if (m.ai_state === 'replying') replying.push(m)
    else if (m.ai_state === 'processing') processing.push(m)
  }
  return { replying, processing }
}

// ---------- 消息流 ----------

// firstUnread：第一条别人发的、序号大于已读的文字消息（未读分隔线画在它前面）；没有返回 0。
export function firstUnread(msgs: { seq: number; kind: string; member_id?: string }[], readSeq: number, me: string): number {
  return msgs.find((m) => m.seq > readSeq && m.kind === 'text' && m.member_id !== me)?.seq ?? 0
}
export function unreadAfter(msgs: { seq: number; kind: string; member_id?: string }[], from: number, me: string): number {
  return from ? msgs.filter((m) => m.seq >= from && m.kind === 'text' && m.member_id !== me).length : 0
}

// mergeMessages：按序号合并、去重、排序（实时补拉、往前翻页都走它）。
export function mergeMessages<T extends { seq: number }>(a: T[], b: T[]): T[] {
  const m = new Map<number, T>()
  for (const x of a) m.set(x.seq, x)
  for (const x of b) m.set(x.seq, x)
  return [...m.values()].sort((x, y) => x.seq - y.seq)
}

const pad2 = (n: number) => String(n).padStart(2, '0')
// clock：气泡里的时间「14:05」。
export const clock = (iso: string) => {
  const d = new Date(iso)
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}`
}
// dayKey / sameDay：按本地日期分组画日期分隔。
export const dayKey = (iso: string) => new Date(iso).toDateString()
// dayLabel：日期分隔的文字；今天返回空串（界面写「今天」），今年「11 月 5 日」，跨年「2025 年 11 月 5 日」。
export function dayLabel(iso: string, now = Date.now()): string {
  const d = new Date(iso)
  const n = new Date(now)
  if (d.toDateString() === n.toDateString()) return ''
  const md = `${d.getMonth() + 1} 月 ${d.getDate()} 日`
  return d.getFullYear() === n.getFullYear() ? md : `${d.getFullYear()} 年 ${md}`
}

// sameRun：同一个人 5 分钟内连续发的文字消息并成一组，头像和名字只画一次；中途换了模型（R-631）另起一组，好让模型标签跟着变。
export function sameRun(a: { member_id?: string; kind: string; created_at: string; model?: string }, b: { member_id?: string; kind: string; created_at: string; model?: string }): boolean {
  return (a.model ?? '') === (b.model ?? '') && a.kind === 'text' && b.kind === 'text' && !!a.member_id && a.member_id === b.member_id && dayKey(a.created_at) === dayKey(b.created_at) && new Date(b.created_at).getTime() - new Date(a.created_at).getTime() < 5 * 60_000
}

// inviteText：邀请文字里的访客链接。填了对外地址时接口直接给 url、text 已是完整文字；没填时 text 里是 {{BASE}}<path> 占位，
// 和分享页一样按 linkURL（url，没有时当前地址 + path）换成完整链接。
export const inviteText = (x: { text: string; path: string; url?: string }, origin: string = location.origin) =>
  x.text.split('{{BASE}}' + x.path).join(linkURL(x, origin))

// ---------- 参与讨论的会话（R-578） ----------

export type PickSession = SessionStateInput & { key: string; project_id?: string | null; ended_at?: string | null; offline_at?: string | null; stopped_at?: string | null }

// discussLive：能拉进讨论的会话——没结束、没交接、没归档、没失联、没下线、没在停下。
export const discussLive = (s: PickSession) => !s.ended_at && !isSessionEnded(s) && s.state !== 'lost' && !s.offline_at && !s.stopped_at

// discussPickable：会话选择器里列出的会话。只列本项目在线的；keep 里的（申请里预选的、已经勾上的）不论状态都留下，
// 免得预选悄悄丢掉；skip 里的（已在讨论里的）不列。保持传入顺序。
export function discussPickable<T extends PickSession>(sessions: T[], projectId: string | null | undefined, keep: readonly string[] = [], skip: readonly string[] = []): T[] {
  return sessions.filter((s) => (s.project_id ?? '') === (projectId ?? '') && !skip.includes(s.key) && (keep.includes(s.key) || discussLive(s)))
}

// askedFirst：申请里点名的会话排前面（按申请时的名单，勾选时不跳动），其余保持原顺序。
export function askedFirst<T extends { key: string }>(list: T[], asked: readonly string[]): T[] {
  return [...list].sort((a, b) => Number(asked.includes(b.key)) - Number(asked.includes(a.key)))
}

// ---------- 引用分享内容（R-621） ----------

const refRe = /(?<![A-Za-z0-9_-])([RPA]-\d+)(?![A-Za-z0-9_-])/g

// refCodesOf：正文里引用的需求、计划、素材编号（R-x / P-x / A-x），按出现顺序去重；和纸鸢拒绝范围外引用时认的一致。
export function refCodesOf(text: string): string[] {
  const out: string[] = []
  for (const m of text.matchAll(refRe)) if (!out.includes(m[1])) out.push(m[1])
  return out
}

// msgRefCodes：一组消息里引用到的全部编号，排好序（当查询键用，消息多了少了不乱序）；最多 60 个，取最近的。
export function msgRefCodes(msgs: { kind: string; text: string }[], max = 60): string[] {
  const seen = new Set<string>()
  for (let i = msgs.length - 1; i >= 0 && seen.size < max; i--) {
    if (msgs[i].kind !== 'text') continue
    for (const c of refCodesOf(msgs[i].text)) if (seen.size < max) seen.add(c)
  }
  return [...seen].sort((a, b) => a.localeCompare(b, 'en', { numeric: true }))
}

// assetCodesOf：正文里引用的素材编号（消息下方画素材卡片）。
export const assetCodesOf = (text: string) => refCodesOf(text).filter((c) => c.startsWith('A-'))

// scopeApproval（R-621）：审批卡上「申请修改分享范围」批准时提交的内容。adding 是要加的（列表里显示的）；
// 单独取消的（excluded，TreePicker 在带「包含以后新增的」的上级下取消某一项时生成）照原样带上，只从新加的上级里排除那一项，不当成加入。
export function scopeApproval<T extends { kind: string; ref: string; auto: boolean; excluded: boolean }>(items: T[]) {
  return {
    adding: items.filter((it) => !it.excluded),
    body: items.map((it) => ({ kind: it.kind, ref: it.ref, auto: it.auto, ...(it.excluded ? { excluded: true } : {}) })),
  }
}
