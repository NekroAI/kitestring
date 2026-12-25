import type { InfiniteData } from '@tanstack/react-query'
import type { Schemas } from '../api/client.ts'
import { promptKey, replyKey } from './turns.ts'
import {
  buildTurnProcessEntries,
  classifyTurn,
  formatRealTurnDuration,
  type ClassifiedTurn,
  type TurnItem,
  type TurnProcessEntry,
} from './workspace.ts'

export type Turn = Schemas['Turn']
export type TurnMessage = Schemas['TurnMessage']
export type ToolCall = Schemas['ToolCall']
export type TurnNote = Schemas['TurnNote']
export type TurnsPage = Schemas['TurnsOutBody']

export type SessionMsgPush = {
  rev: number
  session_key: string
  kind: 'message' | 'prompt' | 'stop' | 'tool' | 'mid_reply' | 'item' | 'sync'
  turn_id?: string
  message?: TurnMessage
  prompt?: {
    id: string
    turn_id?: string
    source: '' | 'terminal' | 'web' | 'wake'
    text?: string
    wake?: '' | 'kite' | 'timeout' | 'bg' | 'agent' | 'output'
    wake_note?: string
    at: string
  }
  stop?: {
    id: string
    turn_id?: string
    at: string
    reply?: string
    reply_kind: 'full' | 'brief' | 'none'
  }
  tool?: ToolCall
  mid_reply?: TurnNote
  item?: TurnItem
}

const SLACK_MS = 3000

const ASK_TOOL_NAMES = new Set([
  'AskUserQuestion',
  'request_user_input',
  'ExitPlanMode',
  'ask_question',
  'exit_plan_mode',
])

function parseMs(iso?: string): number {
  if (!iso) return 0
  const n = Date.parse(iso)
  return Number.isFinite(n) ? n : 0
}

function normText(s?: string | null): string {
  return (s ?? '').replace(/\r\n/g, '\n').trim()
}

// turnCompositeKey：复用 mergePages 的 (id, start) 复合轮次键，彻底避免同 ID 不同 start 轮次面板与锚点碰撞（#17）。
export function turnCompositeKey(turn: Pick<Turn, 'id' | 'start'>): string {
  return `${turn.id}@${turn.start}`
}

export type ResolvedTurnMessage = {
  key: string
  entryId: string
  /** B7：当同文 final 取代 Stop reply 时保留旧 r:<reply_id> 别名，确保历史引用链接仍可定位。 */
  aliases?: string[]
  phase: 'commentary' | 'final'
  text: string
  at: string
  seq: number
  briefNote?: boolean
  syntheticReply?: boolean
}

// resolveTurnMessages 将一轮里的 turn.messages 与历史/Stop turn.reply 去重合并为有序可见消息列表（R-909 / #15 / #18 / B7）：
//   - 保留 turn.messages 内部 (at, seq, id) 原始顺序，绝不按文本去重两条真实的独立短答；
//   - 若 turn.messages 已包含与 turn.reply 相同正文的 final，则不重复渲染 turn.reply，但把 r:<reply_id> 记作该 final 的别名；
//   - 若无 turn.messages（老数据或其他 Harness 仅靠 Stop），退回渲染 turn.reply，零回退。
export function resolveTurnMessages(x: Turn): ResolvedTurnMessage[] {
  const raw = sortMessages(x.messages ?? [])
  const out: ResolvedTurnMessage[] = []
  const finalByNorm = new Map<string, ResolvedTurnMessage>()
  for (const m of raw) {
    const txt = (m.text ?? '').trim()
    if (!txt) continue
    const phase: 'commentary' | 'final' = m.phase === 'commentary' ? 'commentary' : 'final'
    const entry: ResolvedTurnMessage = {
      // 同条消息在 DB 内 id 恒定（包括 stop_blocked 后续补写 source_id 认领与渐进更新），优先用 id 作为稳定 React key 避免整段 Markdown 重挂
      key: m.id ? `id:${m.id}` : `src:${m.source_id}`,
      entryId: `m:${m.id}`,
      phase,
      text: txt,
      at: m.at,
      seq: m.seq ?? 0,
    }
    if (phase === 'final') finalByNorm.set(normText(txt), entry)
    out.push(entry)
  }
  const rep = (x.reply ?? '').trim()
  if (rep) {
    const matched = finalByNorm.get(normText(rep))
    const rk = replyKey(x) || `r:${x.id}`
    if (matched) {
      const aliases = matched.aliases ?? (matched.aliases = [])
      if (rk && rk !== matched.entryId && !aliases.includes(rk)) aliases.push(rk)
      const fallbackAlias = `r:${x.id}`
      if (fallbackAlias !== matched.entryId && !aliases.includes(fallbackAlias)) aliases.push(fallbackAlias)
    } else {
      out.push({
        key: `reply:${x.reply_id || x.id}`,
        entryId: rk,
        phase: 'final',
        text: rep,
        at: x.end ?? x.start,
        seq: Number.MAX_SAFE_INTEGER,
        briefNote: x.reply_kind === 'brief',
        syntheticReply: true,
      })
    }
  }
  return out
}

// resolveTurnNotes：统一历史（internal/hub/turns.go shouldDedupeMidReplyWithStop）与增量 SSE 对 note 与 Stop 的去重口径（#18 / B3 / V3 #10 / P1-10）：
// - 仅当 note 是本轮最后一条非空 note、与 Stop 正文完全一致、且之后无正文不同的 final 消息时才考虑去重；
// - 有明确 note.to 时：须指向本轮最后一条网页消息且与 Stop 时间间隔 <= 2 分钟（或未记录 end）；
// - 无 note.to 时：绝不仅凭文本相等删除，须同时具备有效时间戳、无晚于该回复的新网页消息且紧邻 Stop（<= 15 秒）才合并去重。
export function resolveTurnNotes(x: Turn, resolved?: readonly ResolvedTurnMessage[]): { note: TurnNote; index: number; entryId: string }[] {
  const notes = x.notes ?? []
  if (!notes.length) return []
  const tKey = turnCompositeKey(x)
  const stopReplyNorm = normText(x.reply)
  const endMs = parseMs(x.end)
  const inbox = x.inbox ?? []
  const lastWebInbox = (() => {
    for (let i = inbox.length - 1; i >= 0; i--) {
      if (inbox[i]?.web && inbox[i]?.id) return inbox[i]
    }
    return undefined
  })()
  const msgs = resolved ?? resolveTurnMessages(x)
  const realFinalMsgs = msgs.filter((m) => m.phase === 'final' && !m.syntheticReply)
  let lastNonEmptyIdx = -1
  for (let i = notes.length - 1; i >= 0; i--) {
    if (normText(notes[i]?.text)) {
      lastNonEmptyIdx = i
      break
    }
  }
  const out: { note: TurnNote; index: number; entryId: string }[] = []
  notes.forEach((note, idx) => {
    const nt = normText(note.text)
    if (!nt) return
    const noteMs = parseMs(note.at)
    const isLastNote = idx === lastNonEmptyIdx
    if (isLastNote && stopReplyNorm && stopReplyNorm === nt) {
      const hasLaterDifferentFinal =
        noteMs > 0 && realFinalMsgs.some((fm) => normText(fm.text) !== nt && parseMs(fm.at) > noteMs)
      if (!hasLaterDifferentFinal) {
        if (note.to) {
          const isLastTarget = !lastWebInbox || note.to === lastWebInbox.id
          const closeToStop = endMs <= 0 || noteMs <= 0 || Math.abs(endMs - noteMs) <= 120_000
          if (isLastTarget && closeToStop) return
        } else if (endMs > 0 && noteMs > 0) {
          const lastWebMs = lastWebInbox ? parseMs(lastWebInbox.delivered_at || lastWebInbox.at) : 0
          const hasNewerWeb = lastWebMs > 0 && lastWebMs > noteMs
          if (!hasNewerWeb && Math.abs(endMs - noteMs) <= 15_000) return
        }
      }
    }
    // 若无独立 to 关联且与某条真实 final 同文且同秒双路落盘，避免重复；有明确 note.to 的独立回应宁可保留
    const dupSameEvent =
      !note.to &&
      realFinalMsgs.some(
        (fm) => normText(fm.text) === nt && noteMs > 0 && Math.abs(parseMs(fm.at) - noteMs) <= 1000,
      )
    if (dupSameEvent) return
    out.push({
      note,
      index: idx,
      // #16: note 拥有独立条目 ID，绝不复写 note.to（被答网页消息 ID）导致 data-entry 冲突
      entryId: `n:${tKey}:${idx}`,
    })
  })
  return out
}

// countVisibleTurnEntries 计算真实可见条目数（#21：不再对空 wake 轮保底计 1）。
export function countVisibleTurnEntries(turns: readonly Turn[]): number {
  let n = 0
  for (const t of turns) {
    const c = classifyTurn(t)
    const resolved = resolveTurnMessages(t)
    const notes = resolveTurnNotes(t, resolved)
    const userInputs = (t.source === 'terminal' && t.prompt ? 1 : 0) + c.webInputs.length
    n += userInputs
    n += resolved.length
    n += notes.length
    n += c.urgentItems.length
    n += t.after?.length ?? 0
  }
  return n
}

export type TurnTimelineProcessBlock = {
  kind: 'process'
  key: string
  anchorKey: string
  segmentIndex: number
  toolCount: number
  internalTotal: number
  entries: TurnProcessEntry[]
  truncated: boolean
  toolNames: { name: string; n: number }[]
  duration: string
  at: string
  endAt: string
  isAfter?: boolean
}

export type TurnTimelineEntry =
  | { kind: 'terminal_prompt'; key: string; entryId: string; text: string; at: string }
  | { kind: 'web_input'; key: string; entryId: string; item: TurnItem; at: string; deliveredAt?: string }
  | { kind: 'note'; key: string; entryId: string; note: TurnNote; replyTo?: string; index: number }
  | { kind: 'urgent'; key: string; entryId: string; item: TurnItem }
  | { kind: 'message'; key: string; entryId: string; msg: ResolvedTurnMessage }
  | TurnTimelineProcessBlock

type SortableTimelineItem =
  | { kind: 'main'; entry: Exclude<TurnTimelineEntry, TurnTimelineProcessBlock> }
  | { kind: 'proc_item'; entry: TurnProcessEntry }

type SortableRow = {
  item: SortableTimelineItem
  sortMs: number
  subOrder: number
  rank: number
  order: number
}

function parseMsOr(iso: string | undefined | null, fallback: number): number {
  if (!iso) return fallback
  const n = Date.parse(iso)
  return Number.isFinite(n) ? n : fallback
}

function countToolNamesFromEntries(entries: readonly TurnProcessEntry[]): { name: string; n: number }[] {
  const counts = new Map<string, number>()
  const order: string[] = []
  for (const e of entries) {
    if (e.kind !== 'tool') continue
    const name = e.tool.name
    if (!counts.has(name)) order.push(name)
    counts.set(name, (counts.get(name) ?? 0) + 1)
  }
  return order.map((name) => ({ name, n: counts.get(name) ?? 0 })).sort((a, b) => b.n - a.n)
}

function insertProcessIntoMain(
  items: Exclude<TurnTimelineEntry, TurnTimelineProcessBlock>[],
  proc: TurnTimelineProcessBlock,
): TurnTimelineEntry[] {
  let insertAt = 0
  while (insertAt < items.length && (items[insertAt].kind === 'terminal_prompt' || items[insertAt].kind === 'web_input')) {
    insertAt++
  }
  return [...items.slice(0, insertAt), proc, ...items.slice(insertAt)]
}

// buildTurnTimeline 将同一轮内的用户输入、工具/内部过程、紧急节点、即时回应与公开进展/正式答复
// 按真实交错时序稳定投影（S9 / #14 / #15 / #16 / #17 / #18）：
//   - 完整明细（!truncated）：工具/内部事件参与真实时间线排序，只就地合并相邻过程事件，恢复「解释 → 动作 → 再解释 → 再动作」因果链；
//   - 截断明细（tools.n > tools.list.length）：不伪造分段统计，保留单一轮级权威过程摘要，其他发言保持真实时序；
//   - 同轮助手消息保留 (at, seq, id) 原始顺序，不按 commentary/final 强行重排（#15）；
//   - note 拥有独立 entryId，与 note.to 解耦（#16）；note 与 Stop 统一去重且不误吞真实重复短答（#18）。
export function buildTurnTimeline(
  turn: Turn,
  classified?: ClassifiedTurn,
  resolved?: readonly ResolvedTurnMessage[],
): TurnTimelineEntry[] {
  const tKey = turnCompositeKey(turn)
  const c = classified ?? classifyTurn(turn)
  const msgs = resolved ?? resolveTurnMessages(turn)
  const notes = resolveTurnNotes(turn, msgs)
  const turnStartMs = parseMsOr(turn.start, 0)
  const turnEndOrStartMs = parseMsOr(turn.end, turnStartMs)

  const totalTools = turn.tools?.n ?? 0
  const toolsListLen = turn.tools?.list?.length ?? 0
  const toolsTruncated = totalTools > toolsListLen
  const hasProcess = totalTools > 0 || c.internalTotal > 0
  const allProcessEntries = hasProcess ? buildTurnProcessEntries(turn, c) : []
  const realDuration = turn.end ? formatRealTurnDuration(turn.start, turn.end) : ''

  const rows: SortableRow[] = []

  if (turn.source === 'terminal' && turn.prompt) {
    const eid = promptKey(turn) || `p:${tKey}`
    rows.push({
      item: {
        kind: 'main',
        entry: {
          kind: 'terminal_prompt',
          key: eid,
          entryId: eid,
          text: turn.prompt,
          at: turn.start,
        },
      },
      sortMs: turnStartMs,
      subOrder: 0,
      rank: 0,
      order: 0,
    })
  }

  c.webInputs.forEach((item, idx) => {
    const sendAt = item.at || item.delivered_at || turn.start
    const sortMs = parseMsOr(sendAt, turnStartMs)
    const causalMs = parseMsOr(item.delivered_at || sendAt, sortMs)
    rows.push({
      item: {
        kind: 'main',
        entry: {
          kind: 'web_input',
          key: item.id,
          entryId: item.id,
          item,
          at: sendAt,
          deliveredAt: item.delivered_at || undefined,
        },
      },
      sortMs,
      subOrder: causalMs > sortMs ? 1 : 0,
      rank: 1,
      order: idx,
    })
  })

  c.urgentItems.forEach((item, idx) => {
    rows.push({
      item: {
        kind: 'main',
        entry: {
          kind: 'urgent',
          key: `urgent:${item.id}`,
          entryId: item.id,
          item,
        },
      },
      sortMs: parseMsOr(item.at, turnStartMs),
      subOrder: 0,
      rank: 2,
      order: idx,
    })
  })

  // 完整记录时，所有过程事件参与真实时间线交错排序，后续只合并相邻过程项（#14）
  if (hasProcess && !toolsTruncated) {
    allProcessEntries.forEach((pe, idx) => {
      rows.push({
        item: { kind: 'proc_item', entry: pe },
        sortMs: Number.isFinite(pe.sortMs) ? pe.sortMs : turnStartMs,
        subOrder: 0,
        rank: 3,
        order: idx,
      })
    })
  }

  notes.forEach(({ note, index, entryId }, idx) => {
    rows.push({
      item: {
        kind: 'main',
        entry: {
          kind: 'note',
          key: entryId,
          entryId,
          note,
          replyTo: note.to || undefined,
          index,
        },
      },
      sortMs: parseMsOr(note.at, turnStartMs),
      subOrder: 0,
      rank: 4,
      order: idx,
    })
  })

  // #15: commentary 与 final 使用同一 rank（5），完全保留同轮助手 (at, seq, id) 源顺序
  msgs.forEach((msg, idx) => {
    rows.push({
      item: {
        kind: 'main',
        entry: {
          kind: 'message',
          key: msg.key,
          entryId: msg.entryId,
          msg,
        },
      },
      sortMs: parseMsOr(msg.at, msg.phase === 'final' ? turnEndOrStartMs : turnStartMs),
      subOrder: 0,
      rank: 5,
      order: idx,
    })
  })

  rows.sort((a, b) => {
    if (a.sortMs !== b.sortMs) return a.sortMs - b.sortMs
    if (a.subOrder !== b.subOrder) return a.subOrder - b.subOrder
    if (a.rank !== b.rank) return a.rank - b.rank
    return a.order - b.order
  })

  // 截断态或无过程：主条目已按真实时序排好，仅在首段用户输入后放置单一权威轮级过程摘要
  if (!hasProcess || toolsTruncated) {
    const mainEntries = rows
      .filter((r): r is SortableRow & { item: { kind: 'main'; entry: Exclude<TurnTimelineEntry, TurnTimelineProcessBlock> } } => r.item.kind === 'main')
      .map((r) => r.item.entry)
    if (!hasProcess) return mainEntries
    const proc: TurnTimelineProcessBlock = {
      kind: 'process',
      key: `process:${tKey}:0`,
      anchorKey: `${tKey}:0`,
      segmentIndex: 0,
      toolCount: totalTools,
      internalTotal: c.internalTotal,
      entries: allProcessEntries,
      truncated: true,
      toolNames: turn.tools?.names ?? [],
      duration: realDuration,
      at: allProcessEntries[0]?.at || turn.start,
      endAt: allProcessEntries[allProcessEntries.length - 1]?.at || turn.end || turn.start,
    }
    return insertProcessIntoMain(mainEntries, proc)
  }

  // 完整记录：就地合并相邻过程事件为独立的过程胶囊（#14），并按前一条主条目锚点命名 key/anchorKey，
  // 防止前段延迟补入 internalInbox 时导致后续所有过程块序号顺移重挂载或误判新消息增量。
  const out: TurnTimelineEntry[] = []
  let run: TurnProcessEntry[] = []
  let segIndex = 0
  let prevMainAnchor = 'start'
  const anchorUsed = new Map<string, number>()

  const flushRun = () => {
    if (!run.length) return
    let segTools = 0
    let segInternal = 0
    for (const e of run) {
      if (e.kind === 'tool') segTools++
      else segInternal++
    }
    const curSeg = segIndex++
    const seen = anchorUsed.get(prevMainAnchor) ?? 0
    anchorUsed.set(prevMainAnchor, seen + 1)
    const stableSlot = seen === 0 ? prevMainAnchor : `${prevMainAnchor}:${seen}`
    out.push({
      kind: 'process',
      key: `process:${tKey}:p:${stableSlot}`,
      anchorKey: `${tKey}:p:${stableSlot}`,
      segmentIndex: curSeg,
      toolCount: segTools,
      internalTotal: segInternal,
      entries: run,
      truncated: false,
      toolNames: countToolNamesFromEntries(run),
      duration: '',
      at: run[0]?.at || turn.start,
      endAt: run[run.length - 1]?.at || run[0]?.at || turn.start,
    })
    run = []
  }

  for (const r of rows) {
    if (r.item.kind === 'proc_item') {
      run.push(r.item.entry)
    } else {
      flushRun()
      out.push(r.item.entry)
      prevMainAnchor = r.item.entry.entryId || r.item.entry.key || prevMainAnchor
    }
  }
  flushRun()

  // 若整轮只有一个过程胶囊，附带本轮真实耗时（不虚构分段耗时）
  if (segIndex === 1 && realDuration) {
    const only = out.find((e): e is TurnTimelineProcessBlock => e.kind === 'process')
    if (only) only.duration = realDuration
  }

  return out
}

// buildTurnAfterProcessBlock：将轮结束后子任务调用的 after_tools 投影为独立可展开/可搜索过程块（#19 / B4）。
export function buildTurnAfterProcessBlock(turn: Turn): TurnTimelineProcessBlock | null {
  const sum = turn.after_tools
  if (!sum || sum.n <= 0) return null
  const tKey = turnCompositeKey(turn)
  const list = sum.list ?? []
  const entries: TurnProcessEntry[] = list.map((tool, idx) => ({
    id: `after-tool:${tKey}:${idx}:${tool.at || ''}:${tool.name}`,
    kind: 'tool',
    at: tool.at || '',
    sortMs: parseMsOr(tool.at, Number.POSITIVE_INFINITY),
    order: idx,
    tool,
  }))
  const truncated = sum.n > list.length
  const firstAt = list[0]?.at || turn.end || turn.start
  const lastAt = list[list.length - 1]?.at || firstAt
  return {
    kind: 'process',
    key: `after-process:${tKey}`,
    anchorKey: `${tKey}:after`,
    segmentIndex: -1,
    toolCount: sum.n,
    internalTotal: 0,
    entries,
    truncated,
    toolNames: sum.names?.length ? sum.names : countToolNamesFromEntries(entries),
    duration: '',
    at: firstAt,
    endAt: lastAt,
    isAfter: true,
  }
}

export type TurnAfterSegment =
  | { kind: 'after_item'; item: TurnItem; at: string }
  | { kind: 'after_process'; block: TurnTimelineProcessBlock; at: string }

// buildTurnAfterSegments：按真实时间归并轮后 after 事件与 after_tools（B4）：
// - 完整明细（!truncated）：按时间交错排序并仅就地合并相邻工具，恢复真实轮间因果顺序且尾时间取末条工具；
// - 截断态（sum.n > list.length）：不伪造分段，输出单一明确范围的轮间过程摘要与有序 after 事件。
export function buildTurnAfterSegments(turn: Turn): TurnAfterSegment[] {
  const after = turn.after ?? []
  const sum = turn.after_tools
  const hasTools = !!sum && sum.n > 0
  if (!after.length && !hasTools) return []
  const fallbackAt = turn.end || turn.start
  const fallbackMs = parseMsOr(fallbackAt, 0)

  if (!hasTools) {
    return after.map((item) => ({ kind: 'after_item' as const, item, at: item.at || fallbackAt }))
  }

  const list = sum!.list ?? []
  const truncated = sum!.n > list.length
  if (truncated) {
    const proc = buildTurnAfterProcessBlock(turn)!
    const items = after.map((item) => ({ kind: 'after_item' as const, item, at: item.at || fallbackAt }))
    // 按首个工具时间决定单一截断摘要的相对位置
    const procMs = parseMsOr(proc.at, fallbackMs)
    const out: TurnAfterSegment[] = []
    let inserted = false
    for (const seg of items) {
      if (!inserted && parseMsOr(seg.at, fallbackMs) > procMs) {
        out.push({ kind: 'after_process', block: proc, at: proc.at })
        inserted = true
      }
      out.push(seg)
    }
    if (!inserted) out.push({ kind: 'after_process', block: proc, at: proc.at })
    return out
  }

  const tKey = turnCompositeKey(turn)
  type Row =
    | { kind: 'item'; item: TurnItem; sortMs: number; order: number }
    | { kind: 'tool'; entry: TurnProcessEntry; sortMs: number; order: number }

  const rows: Row[] = []
  after.forEach((item, idx) => {
    rows.push({ kind: 'item', item, sortMs: parseMsOr(item.at, fallbackMs), order: idx })
  })
  list.forEach((tool, idx) => {
    const sortMs = parseMsOr(tool.at, fallbackMs)
    rows.push({
      kind: 'tool',
      entry: {
        id: `after-tool:${tKey}:${idx}:${tool.at || ''}:${tool.name}`,
        kind: 'tool',
        at: tool.at || fallbackAt,
        sortMs,
        order: idx,
        tool,
      },
      sortMs,
      order: idx,
    })
  })

  rows.sort((a, b) => {
    if (a.sortMs !== b.sortMs) return a.sortMs - b.sortMs
    if (a.kind !== b.kind) return a.kind === 'tool' ? -1 : 1
    return a.order - b.order
  })

  const out: TurnAfterSegment[] = []
  let run: TurnProcessEntry[] = []
  let segIdx = 0
  const flushRun = () => {
    if (!run.length) return
    const curSeg = segIdx++
    const firstAt = run[0]?.at || fallbackAt
    const lastAt = run[run.length - 1]?.at || firstAt
    out.push({
      kind: 'after_process',
      at: firstAt,
      block: {
        kind: 'process',
        key: `after-process:${tKey}:${curSeg}`,
        anchorKey: curSeg === 0 ? `${tKey}:after` : `${tKey}:after:${curSeg}`,
        segmentIndex: -1 - curSeg,
        toolCount: run.length,
        internalTotal: 0,
        entries: run,
        truncated: false,
        toolNames: countToolNamesFromEntries(run),
        duration: '',
        at: firstAt,
        endAt: lastAt,
        isAfter: true,
      },
    })
    run = []
  }

  for (const r of rows) {
    if (r.kind === 'tool') {
      run.push(r.entry)
    } else {
      flushRun()
      out.push({ kind: 'after_item', item: r.item, at: r.item.at || fallbackAt })
    }
  }
  flushRun()
  return out
}

function emptyToolSum(): Schemas['ToolSum'] {
  return { n: 0, sub: 0, names: [], list: [] }
}

function findHostTurnIndex(turns: Turn[], atIso: string, turnId?: string): number {
  const atMs = parseMs(atIso)
  if (turnId) {
    let best = -1
    for (let i = 0; i < turns.length; i++) {
      if (parseMs(turns[i].start) > atMs + SLACK_MS) break
      if (turns[i].id === turnId) best = i
    }
    if (best >= 0) {
      // 对齐服务端 placeMidWeb/splitTurn：若进行中轮次在网页插话处切出了 id="web:<act.id>" 的后续半轮，
      // 晚于拆出起点的工具/消息应归属到该拆出半轮，避免先闪到用户气泡上方再被 /turns 搬回下方。
      let resolved = best
      for (let j = best + 1; j < turns.length; j++) {
        const cand = turns[j]
        if (parseMs(cand.start) > atMs + SLACK_MS) break
        if (cand.standalone) continue
        if (cand.source === 'web' && cand.id.startsWith('web:')) {
          resolved = j
          continue
        }
        break
      }
      return resolved
    }
  }
  let best = -1
  for (let i = 0; i < turns.length; i++) {
    if (parseMs(turns[i].start) > atMs + SLACK_MS) break
    best = i
  }
  return best
}

function sortMessages(list: readonly TurnMessage[]): TurnMessage[] {
  return [...list].sort((a, b) => {
    const dt = parseMs(a.at) - parseMs(b.at)
    if (dt !== 0) return dt
    const ds = (a.seq ?? 0) - (b.seq ?? 0)
    if (ds !== 0) return ds
    return a.id.localeCompare(b.id)
  })
}

function addToolCall(sum: Schemas['ToolSum'] | undefined, call: ToolCall): Schemas['ToolSum'] {
  const base = sum ?? emptyToolSum()
  const list = [...(base.list ?? [])]
  // B10：区分主代理调用与子任务调用（sub），绝不把同时间/同名的主调用与子调用错误合并为 1 次
  if (
    list.some(
      (c) =>
        c.at === call.at &&
        c.name === call.name &&
        (c.brief ?? '') === (call.brief ?? '') &&
        Boolean(c.sub) === Boolean(call.sub),
    )
  ) {
    return base
  }
  if (list.length < 200) {
    list.push(call)
    // 与服务端 EventsBetween ORDER BY time 保持同序，防止并发子代理工具时间戳交错导致胶囊 headline 来回切换闪烁
    list.sort((a, b) => parseMs(a.at) - parseMs(b.at))
  }
  const counts = new Map<string, number>()
  const order: string[] = []
  for (const c of list) {
    if (!counts.has(c.name)) order.push(c.name)
    counts.set(c.name, (counts.get(c.name) ?? 0) + 1)
  }
  const names = order
    .map((name) => ({ name, n: counts.get(name) ?? 0 }))
    .sort((a, b) => b.n - a.n)
  return {
    n: base.n + 1,
    sub: base.sub + (call.sub ? 1 : 0),
    names,
    list,
  }
}

function addTurnItem(items: readonly TurnItem[] | undefined | null, item: TurnItem): TurnItem[] {
  const list = [...(items ?? [])]
  if (list.some((x) => x.id === item.id)) return list
  list.push(item)
  list.sort((a, b) => parseMs(a.at) - parseMs(b.at))
  return list
}

// applyLiveSessionMsg 将 SSE 推送的 session_msg 0ms 原地合入当前会话 TurnsPage 缓存（R-909 / #20）。
export function applyLiveSessionMsg(
  old: InfiniteData<TurnsPage> | undefined,
  push: SessionMsgPush,
): { data: InfiniteData<TurnsPage> | undefined; patched: boolean; needsRefetch: boolean } {
  if (push.kind === 'sync') {
    return { data: old, patched: false, needsRefetch: true }
  }
  if (!old || !old.pages.length) {
    return { data: old, patched: false, needsRefetch: true }
  }
  const page0 = old.pages[0]
  const turns: Turn[] = [...(page0.turns ?? [])]

  const commit = (nextTurns: Turn[], needsRefetch = false, nextPending?: TurnItem[]) => {
    const nextPage0 = nextPending !== undefined ? { ...page0, turns: nextTurns, pending: nextPending } : { ...page0, turns: nextTurns }
    const nextPages = [nextPage0, ...old.pages.slice(1)]
    return { data: { ...old, pages: nextPages }, patched: true, needsRefetch }
  }

  switch (push.kind) {
    case 'prompt': {
      const p = push.prompt
      if (!p) return { data: old, patched: false, needsRefetch: false }
      if (turns.some((t) => t.prompt_id && t.prompt_id === p.id)) {
        return { data: old, patched: true, needsRefetch: false }
      }
      // 对齐服务端 turns.go echoTurn：若托管会话回显的 terminal prompt 正是 page0.pending 里的待送网页消息，
      // 直接将其从 pending 迁入新轮 inbox（source='web'），避免短暂闪出两个相同用户气泡。
      const pendingList = page0.pending ?? []
      let matchedPendingIdx = -1
      const pNorm = normText(p.text)
      if (p.source === 'terminal' && pNorm && pendingList.length > 0) {
        const pMs = parseMs(p.at)
        matchedPendingIdx = pendingList.findIndex((item) => {
          if (!item.web) return false
          const wNorm = normText(item.text)
          if (!wNorm) return false
          if (pMs > 0 && parseMs(item.at) > pMs + SLACK_MS) return false
          return pNorm.startsWith(wNorm) || wNorm.startsWith(pNorm)
        })
      }
      let nextPending: TurnItem[] | undefined
      const initialInbox: TurnItem[] = []
      let turnSource = p.source
      let turnPrompt = p.text
      if (matchedPendingIdx >= 0) {
        const matched = pendingList[matchedPendingIdx]
        nextPending = pendingList.filter((_, i) => i !== matchedPendingIdx)
        turnSource = 'web'
        turnPrompt = undefined
        initialInbox.push({
          ...matched,
          delivered_at: matched.delivered_at || p.at,
          delivery: {
            ...(matched.delivery ?? { status: 'woke', reason: '已送达，处理中' }),
            status: 'woke',
            stage: 'processing',
            mutable: false,
            reason: '已送达，处理中',
          },
        })
      }
      const resolvedWake = turnSource === 'wake' ? (p.wake || 'bg') : (p.wake || undefined)
      const nextTurn: Turn = {
        id: p.turn_id || p.id,
        start: p.at,
        source: turnSource,
        prompt: turnPrompt,
        prompt_id: p.id,
        wake: resolvedWake,
        wake_note: p.wake_note || undefined,
        inbox: initialInbox,
        items: [],
        tools: emptyToolSum(),
        reply_kind: 'none',
        after: [],
        after_tools: emptyToolSum(),
        messages: [],
      }
      turns.push(nextTurn)
      turns.sort((a, b) => parseMs(a.start) - parseMs(b.start))
      return commit(turns, false, nextPending)
    }

    case 'message': {
      const m = push.message
      if (!m || !m.text?.trim()) return { data: old, patched: false, needsRefetch: false }
      let idx = findHostTurnIndex(turns, m.at, push.turn_id)
      if (idx < 0) {
        if (!turns.length || turns[0].id !== 'pre') {
          turns.unshift({
            id: 'pre',
            start: m.at,
            source: '',
            inbox: [],
            items: [],
            tools: emptyToolSum(),
            reply_kind: 'none',
            after: [],
            after_tools: emptyToolSum(),
            messages: [],
          })
        }
        idx = 0
      }
      const target = turns[idx]
      const list = [...(target.messages ?? [])]
      const existIdx = list.findIndex((x) => (m.source_id && x.source_id === m.source_id) || x.id === m.id)
      if (existIdx >= 0) {
        list[existIdx] = { ...list[existIdx], ...m }
      } else {
        list.push(m)
      }
      turns[idx] = { ...target, messages: sortMessages(list) }
      return commit(turns)
    }

    case 'stop': {
      const st = push.stop
      if (!st) return { data: old, patched: false, needsRefetch: false }
      const idx = findHostTurnIndex(turns, st.at, st.turn_id)
      if (idx < 0) return { data: old, patched: false, needsRefetch: true }
      const target = turns[idx]
      turns[idx] = {
        ...target,
        end: st.at,
        reply_id: st.id,
        reply: st.reply || target.reply,
        reply_kind: st.reply ? st.reply_kind : target.reply_kind,
      }
      return commit(turns)
    }

    case 'item': {
      const it = push.item
      if (!it || !it.id) return { data: old, patched: false, needsRefetch: false }
      let idx = findHostTurnIndex(turns, it.at, push.turn_id)
      if (idx < 0) {
        if (!turns.length) return { data: old, patched: false, needsRefetch: true }
        idx = turns.length - 1
      }
      const target = turns[idx]
      turns[idx] = { ...target, items: addTurnItem(target.items, it) }
      return commit(turns)
    }

    case 'tool': {
      const tc = push.tool
      if (!tc) return { data: old, patched: false, needsRefetch: false }
      let idx = findHostTurnIndex(turns, tc.at, push.turn_id)
      if (idx < 0) {
        if (!turns.length) return { data: old, patched: false, needsRefetch: true }
        idx = turns.length - 1
      }
      const target = turns[idx]
      // #20 兜底：若旧版 Hub 仍以 tool 推送主代理提问，绝不埋入普通工具计数，转为独立 ask 节点并触发权威补拉
      if (!tc.sub && ASK_TOOL_NAMES.has(tc.name)) {
        const askItem: TurnItem = {
          id: `live-ask:${tc.at}:${tc.name}`,
          kind: 'ask',
          at: tc.at,
          text: tc.brief ?? '',
          via: tc.name,
          refs: [],
        }
        turns[idx] = { ...target, items: addTurnItem(target.items, askItem) }
        return commit(turns, true)
      }
      if (target.end) {
        turns[idx] = { ...target, after_tools: addToolCall(target.after_tools, tc) }
      } else {
        turns[idx] = { ...target, tools: addToolCall(target.tools, tc) }
      }
      return commit(turns)
    }

    case 'mid_reply': {
      const mr = push.mid_reply
      if (!mr || !mr.text?.trim()) return { data: old, patched: false, needsRefetch: false }
      let idx = mr.to
        ? turns.findIndex((t) => (t.inbox ?? []).some((it) => it.web && it.id === mr.to))
        : -1
      if (idx < 0) {
        idx = findHostTurnIndex(turns, mr.at, push.turn_id)
      }
      if (idx < 0) return { data: old, patched: false, needsRefetch: true }
      const target = turns[idx]
      const notes = [...(target.notes ?? [])]
      const existIdx = notes.findIndex((n) => n.at === mr.at && normText(n.text) === normText(mr.text))
      if (existIdx >= 0) {
        if (!notes[existIdx].to && mr.to) {
          notes[existIdx] = { ...notes[existIdx], to: mr.to }
        }
      } else {
        notes.push(mr)
        notes.sort((a, b) => parseMs(a.at) - parseMs(b.at))
      }
      turns[idx] = { ...target, notes }
      return commit(turns)
    }
  }
}
