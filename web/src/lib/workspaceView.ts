import type { Schemas } from '../api/client.ts'
import { replyKey } from './turns.ts'
import {
  buildTurnAfterSegments,
  buildTurnTimeline,
  resolveTurnMessages,
  resolveTurnNotes,
  turnCompositeKey,
  type ResolvedTurnMessage,
  type Turn,
  type TurnNote,
  type TurnTimelineProcessBlock,
} from './liveTurns.ts'
import {
  classifyTurn,
  computeUserGroupMap,
  formatDateDividerLabel,
  formatRealTurnDuration,
  localDateKey,
  type OptimisticSend,
  type QuoteRef,
  type TurnItem,
  type UserGroupPos,
  type UserGroupSegment,
  type WebDelivery,
} from './workspace.ts'

// 会话工作区统一纯函数展示投影层（评审选择一 / #14–#19 / #21 / #25 / #28 / B1–B7）：
// 保留后端 Turn 协议与 p:/r:/m: 链接兼容，将原始轮次、排队队列与乐观发送一次投影为：
// 1. 有序可读的 Chat AI 展示块（日期分隔 + 用户气泡 + 明确边界的助手回复组 + 独立轮间工具块 + 业务边界卡）；
// 2. 统一可见条目 ID 列表与权威最后加载时间戳（用于未读新消息精准增量与严格已读守门）；
// 3. 统一逐行条目级搜索索引与别名定位映射（涵盖正文、进展、过程内每一行、内部动态、after 与 after_tools）。

export type AssistantGroupItem =
  | {
      kind: 'commentary'
      key: string
      entryId: string
      msg: ResolvedTurnMessage
      turnId: string
      turnKey: string
    }
  | {
      kind: 'final'
      key: string
      entryId: string
      aliases?: string[]
      msg: ResolvedTurnMessage
      turnId: string
      turnKey: string
      showBriefNote: boolean
    }
  | {
      kind: 'note'
      key: string
      entryId: string
      note: TurnNote
      replyTo?: string
      turnId: string
      turnKey: string
    }
  | {
      kind: 'process'
      key: string
      anchorKey: string
      block: TurnTimelineProcessBlock
      turnId: string
      turnKey: string
      isAfter?: boolean
    }

export type ConversationBlock =
  | {
      kind: 'date_divider'
      key: string
      dateKey: string
      label: string
      iso: string
    }
  | {
      kind: 'user_msg'
      key: string
      turnId?: string
      turnKey?: string
      entryId: string
      source: 'terminal' | 'web'
      text: string
      at: string
      deliveredAt?: string
      files?: Schemas['FileRef'][] | null
      quote?: QuoteRef | null
      delivery?: WebDelivery
      pendingItem?: TurnItem
      optimistic?: OptimisticSend
      groupPos: UserGroupPos
      showMeta: boolean
      tightTop: boolean
    }
  | {
      kind: 'assistant_group'
      key: string
      turnId: string
      turnKey: string
      at: string
      endAt: string
      isRunning: boolean
      /** B1：轮次是否尚未结束（含运行中、等待授权、等待回答、压缩中等开放态），开放轮绝不自动折叠早期进展。 */
      isOpenTurn: boolean
      items: AssistantGroupItem[]
      finalEntryIds: string[]
      finalCombinedText: string
      /** B1 / §3：已结束轮次且公开进展超过 2 段时，将较早进展与对应过程一起柔和折叠（保留最后一段进展与其后调用、及全部正式答复）。 */
      earlyFoldKeys: string[]
      earlyCommentaryCount: number
      earlyToolCount: number
      /** 兼容保留：较早进展本身的 key 列表。 */
      earlyCommentaryKeys: string[]
      /** 本组中用于锚点与复制/引用的代表正式条目（默认最后一条 final/note，或无 final 时最后一条 commentary）。 */
      primaryCopyText: string
      primaryQuoteRef: QuoteRef | null
    }
  | {
      /** B4：独立轮间工具块（after_tools），不并入上一轮正式答复组，也不冒充新助手回复头。 */
      kind: 'after_process'
      key: string
      turnId: string
      turnKey: string
      anchorKey: string
      at: string
      endAt: string
      block: TurnTimelineProcessBlock
    }
  | {
      kind: 'boundary_card'
      key: string
      turnId: string
      turnKey: string
      entryId: string
      at: string
      item: TurnItem
      isAfter?: boolean
    }
  | {
      kind: 'no_reply'
      key: string
      turnId: string
      turnKey: string
      entryId: string
      at: string
    }

export type ConversationProjection = {
  blocks: ConversationBlock[]
  visibleEntryIds: string[]
  /** A3 / P0-03：按服务端未读统计语义（formal final / Stop reply / pending decision）已加载正文覆盖到的安全已读游标时间；普通工具与内部过程绝不推进此游标。 */
  lastLoadedAt: string
  /** 最后一个活跃运行中轮次信息（若未阻塞且在运行）。 */
  activeOpenTurn?: Turn
  lastRealIdx: number
}

// 精确比较两个 RFC3339 / RFC3339Nano 时间戳（避免字符串比较把 "10:00:00Z" 判大于 "10:00:00.5Z"，同时保留纳秒序）
export function compareIsoTimestamps(a?: string | null, b?: string | null): number {
  if (!a && !b) return 0
  if (!a) return -1
  if (!b) return 1
  const aMs = Date.parse(a)
  const bMs = Date.parse(b)
  if (!Number.isFinite(aMs) || !Number.isFinite(bMs)) return a.localeCompare(b)
  if (aMs !== bMs) return aMs < bMs ? -1 : 1
  const subNs = (iso: string): string => {
    const m = iso.match(/\.(\d+)/)
    return (m?.[1] ?? '').padEnd(9, '0').slice(0, 9)
  }
  const aNs = subNs(a)
  const bNs = subNs(b)
  return aNs < bNs ? -1 : aNs > bNs ? 1 : 0
}

// 按服务端 internal/store/workspace.go 未读统计语义，仅待处理决策（kind='raise' 且 dec_status='pending'）计入未读
function isServerUnreadPendingDecision(item: TurnItem): boolean {
  return item.kind === 'raise' && item.dec_status === 'pending' && !item.note
}

export type ProjectConversationOptions = {
  isActivelyRunning: boolean
  /** B1：会话本身是否已结束（用于精确判断最后一轮是否处于开放态，绝不把 waiting_approval 当作已结束）。 */
  isSessionEnded?: boolean
  now?: number
}

type RawItem =
  | {
      kind: 'user'
      key: string
      turnId?: string
      turnKey?: string
      entryId: string
      source: 'terminal' | 'web'
      text: string
      at: string
      deliveredAt?: string
      files?: Schemas['FileRef'][] | null
      quote?: QuoteRef | null
      delivery?: WebDelivery
      pendingItem?: TurnItem
      optimistic?: OptimisticSend
    }
  | {
      kind: 'assistant_item'
      at: string
      turnRunning: boolean
      turnOpen: boolean
      item: AssistantGroupItem
    }
  | {
      kind: 'assistant_break'
    }
  | {
      kind: 'after_process'
      key: string
      turnId: string
      turnKey: string
      anchorKey: string
      at: string
      endAt: string
      block: TurnTimelineProcessBlock
    }
  | {
      kind: 'boundary'
      key: string
      turnId: string
      turnKey: string
      entryId: string
      at: string
      item: TurnItem
      isAfter?: boolean
    }
  | {
      kind: 'no_reply'
      key: string
      turnId: string
      turnKey: string
      entryId: string
      at: string
    }

function mergeProcessBlocks(
  a: TurnTimelineProcessBlock,
  b: TurnTimelineProcessBlock,
): TurnTimelineProcessBlock {
  const entries = [...a.entries, ...b.entries]
  const at = a.at || b.at
  const endAt = b.endAt || b.at || a.endAt || a.at
  const duration =
    a.duration || b.duration
      ? (formatRealTurnDuration(at, endAt) || b.duration || a.duration)
      : ''
  return {
    ...a,
    entries,
    toolCount: a.toolCount + b.toolCount,
    internalTotal: a.internalTotal + b.internalTotal,
    truncated: a.truncated || b.truncated,
    isAfter: Boolean(a.isAfter && b.isAfter),
    at,
    endAt,
    duration,
  }
}

function coalesceAdjacentProcessItems(items: AssistantGroupItem[]): AssistantGroupItem[] {
  const out: AssistantGroupItem[] = []
  for (const it of items) {
    const prev = out[out.length - 1]
    if (prev && prev.kind === 'process' && it.kind === 'process') {
      out[out.length - 1] = {
        ...prev,
        block: mergeProcessBlocks(prev.block, it.block),
      }
      continue
    }
    out.push(it)
  }
  return out
}

function finalizeAssistantGroup(
  rawItems: AssistantGroupItem[],
  turnRunning: boolean,
  turnOpen: boolean,
  stableKey?: string,
): Extract<ConversationBlock, { kind: 'assistant_group' }> {
  const items = coalesceAdjacentProcessItems(rawItems)
  const first = items[0]
  const last = items[items.length - 1]
  const itemStartAt = (it: AssistantGroupItem): string => {
    if (it.kind === 'commentary' || it.kind === 'final') return it.msg.at
    if (it.kind === 'note') return it.note.at
    return it.block.at
  }
  const itemEndAt = (it: AssistantGroupItem): string => {
    if (it.kind === 'commentary' || it.kind === 'final') return it.msg.at
    if (it.kind === 'note') return it.note.at
    return it.block.endAt || it.block.at
  }
  const at = itemStartAt(first) || ''
  let endAt = at
  for (let i = items.length - 1; i >= 0; i--) {
    const t = itemEndAt(items[i])
    if (t) {
      endAt = t
      break
    }
  }

  const finalItems = items.filter(
    (it): it is Extract<AssistantGroupItem, { kind: 'final' | 'note' }> => it.kind === 'final' || it.kind === 'note',
  )
  const finalEntryIds = finalItems.map((it) => it.entryId)
  const finalCombinedText = finalItems
    .map((it) => (it.kind === 'final' ? it.msg.text : it.note.text).trim())
    .filter(Boolean)
    .join('\n\n')

  const commentaryIndices: number[] = []
  items.forEach((it, idx) => {
    if (it.kind === 'commentary') commentaryIndices.push(idx)
  })

  // B1 / §3：
  // 1) 未结束轮次（含运行中、等待授权、等待回答、压缩中）绝不自动折叠早期进展，让决策所需说明留在原位；
  // 2) 仅在轮次明确结束后且公开进展超过 2 段时，将“较早进展 + 紧随它们的对应过程调用”一并柔和折叠，
  //    保留最后 1 段进展、其后的工具调用以及全部正式回复，避免“只藏解释、留下裸工具堆叠”。
  const earlyFoldKeys: string[] = []
  const earlyCommentaryKeys: string[] = []
  let earlyCommentaryCount = 0
  let earlyToolCount = 0

  if (!turnOpen && !turnRunning && commentaryIndices.length > 2) {
    const lastCommentaryIdx = commentaryIndices[commentaryIndices.length - 1]
    // 折叠区覆盖从首条条目直到最后一段进展之前的所有非正式答复条目（commentary 与其对应的 process）
    for (let i = 0; i < lastCommentaryIdx; i++) {
      const it = items[i]
      if (it.kind === 'final' || it.kind === 'note') continue
      earlyFoldKeys.push(it.key)
      if (it.kind === 'commentary') {
        earlyCommentaryKeys.push(it.key)
        earlyCommentaryCount += 1
      } else if (it.kind === 'process') {
        earlyToolCount += it.block.toolCount
      }
    }
  }

  let primaryCopyText = finalCombinedText
  let primaryQuoteRef: QuoteRef | null = null
  if (finalItems.length > 0) {
    const tail = finalItems[finalItems.length - 1]
    const tailText = tail.kind === 'final' ? tail.msg.text : tail.note.text
    primaryQuoteRef = { id: tail.entryId, role: 'assistant', preview: tailText }
  } else if (commentaryIndices.length > 0) {
    const tail = items[commentaryIndices[commentaryIndices.length - 1]] as Extract<AssistantGroupItem, { kind: 'commentary' }>
    primaryCopyText = commentaryIndices
      .map((idx) => (items[idx] as Extract<AssistantGroupItem, { kind: 'commentary' }>).msg.text.trim())
      .filter(Boolean)
      .join('\n\n')
    primaryQuoteRef = { id: tail.entryId, role: 'assistant', preview: tail.msg.text }
  }

  return {
    kind: 'assistant_group',
    key: stableKey ?? `ag:${first.turnKey}:${first.key}`,
    turnId: last.turnId,
    turnKey: last.turnKey,
    at,
    endAt,
    isRunning: turnRunning,
    isOpenTurn: turnOpen,
    items,
    finalEntryIds,
    finalCombinedText,
    earlyFoldKeys,
    earlyCommentaryCount,
    earlyToolCount,
    earlyCommentaryKeys,
    primaryCopyText,
    primaryQuoteRef,
  }
}

export function projectConversation(
  turns: readonly Turn[],
  pending: readonly TurnItem[],
  optimistic: readonly OptimisticSend[],
  opts: ProjectConversationOptions,
): ConversationProjection {
  const now = opts.now ?? Date.now()
  let lastRealIdx = -1
  for (let i = turns.length - 1; i >= 0; i--) {
    if (!turns[i].standalone) {
      lastRealIdx = i
      break
    }
  }
  const activeOpenTurn =
    lastRealIdx >= 0 && !turns[lastRealIdx].end && opts.isActivelyRunning ? turns[lastRealIdx] : undefined
  const briefAt = turns.findIndex((x) => !!x.reply && x.reply_kind === 'brief')

  // 1. 展开所有轮次、排队消息、乐观发送为线性原始流
  const raw: RawItem[] = []
  const userSegments: UserGroupSegment[] = []
  let lastLoadedAt = ''

  const noteLoadedTs = (iso?: string | null) => {
    if (!iso) return
    const ms = Date.parse(iso)
    if (!Number.isFinite(ms)) return
    if (!lastLoadedAt || compareIsoTimestamps(iso, lastLoadedAt) > 0) {
      lastLoadedAt = iso
    }
  }

  turns.forEach((turn, idx) => {
    const tKey = turnCompositeKey(turn)
    const c = classifyTurn(turn)
    const resolved = resolveTurnMessages(turn)
    const notes = resolveTurnNotes(turn, resolved)
    const timeline = buildTurnTimeline(turn, c, resolved)
    const afterSegments = buildTurnAfterSegments(turn)

    // B1：区分“本轮是否开放未结束”与“当前是否活跃运行中”
    const turnOpen = !turn.standalone && idx === lastRealIdx && !turn.end && !opts.isSessionEnded
    const turnRunning = turnOpen && opts.isActivelyRunning

    const empty = timeline.length === 0 && afterSegments.length === 0
    if (empty) return

    // V3 #03 / P0-03：严格按服务端未读语义（turn_messages(final) / turn_replies / pending decisions）计算安全已读游标，
    // 绝不用 turn.start、空 turn.end、普通工具、after_tools、commentary 或内部过程推高 lastLoadedAt。
    if (turn.reply?.trim() && turn.end) {
      noteLoadedTs(turn.end)
    }

    // B2：每一轮的助手输出与上一轮明确切组（Stop、独立 wake、跨轮绝不混进同一组或串联运行态）
    if (idx > 0) {
      raw.push({ kind: 'assistant_break' })
    }

    for (const entry of timeline) {
      if (entry.kind === 'terminal_prompt') {
        raw.push({
          kind: 'user',
          key: `u:${tKey}:${entry.entryId}`,
          turnId: turn.id,
          turnKey: tKey,
          entryId: entry.entryId,
          source: 'terminal',
          text: entry.text,
          at: entry.at,
        })
        userSegments.push({ kind: 'user', entry: { key: entry.entryId, source: 'terminal', at: entry.at } })
        continue
      }
      if (entry.kind === 'web_input') {
        const m = entry.item
        raw.push({
          kind: 'user',
          key: m.client_request_id ? `u:req:${m.client_request_id}` : `u:${tKey}:${m.id}`,
          turnId: turn.id,
          turnKey: tKey,
          entryId: m.id,
          source: 'web',
          text: m.text ?? '',
          at: entry.at,
          deliveredAt: entry.deliveredAt,
          files: m.files,
          quote: m.quote,
          delivery: m.delivery,
        })
        userSegments.push({
          kind: 'user',
          entry: {
            key: m.id,
            source: 'web',
            at: entry.at,
            delivery: m.delivery,
            hasFiles: (m.files?.length ?? 0) > 0,
          },
        })
        continue
      }
      if (entry.kind === 'urgent') {
        if (isServerUnreadPendingDecision(entry.item)) {
          noteLoadedTs(entry.item.at)
        }
        userSegments.push({ kind: 'break' })
        raw.push({
          kind: 'boundary',
          key: `bd:${tKey}:${entry.item.id}`,
          turnId: turn.id,
          turnKey: tKey,
          entryId: entry.item.id,
          at: entry.item.at || turn.start,
          item: entry.item,
        })
        continue
      }
      if (entry.kind === 'process') {
        userSegments.push({ kind: 'break' })
        raw.push({
          kind: 'assistant_item',
          at: entry.at || turn.start,
          turnRunning,
          turnOpen,
          item: {
            kind: 'process',
            key: entry.key,
            anchorKey: entry.anchorKey,
            block: entry,
            turnId: turn.id,
            turnKey: tKey,
          },
        })
        continue
      }
      if (entry.kind === 'note') {
        userSegments.push({ kind: 'break' })
        raw.push({
          kind: 'assistant_item',
          at: entry.note.at || turn.start,
          turnRunning,
          turnOpen,
          item: {
            kind: 'note',
            key: entry.key,
            entryId: entry.entryId,
            note: entry.note,
            replyTo: entry.replyTo,
            turnId: turn.id,
            turnKey: tKey,
          },
        })
        continue
      }
      // entry.kind === 'message'
      if (entry.msg.phase === 'final') {
        noteLoadedTs(entry.msg.at)
      }
      userSegments.push({ kind: 'break' })
      if (entry.msg.phase === 'commentary') {
        raw.push({
          kind: 'assistant_item',
          at: entry.msg.at || turn.start,
          turnRunning,
          turnOpen,
          item: {
            kind: 'commentary',
            key: `${tKey}:${entry.key}`,
            entryId: entry.entryId,
            msg: entry.msg,
            turnId: turn.id,
            turnKey: tKey,
          },
        })
      } else {
        raw.push({
          kind: 'assistant_item',
          at: entry.msg.at || turn.end || turn.start,
          turnRunning,
          turnOpen,
          item: {
            kind: 'final',
            key: `${tKey}:${entry.key}`,
            entryId: entry.entryId,
            aliases: entry.msg.aliases,
            msg: entry.msg,
            turnId: turn.id,
            turnKey: tKey,
            showBriefNote: idx === briefAt && !!entry.msg.briefNote,
          },
        })
      }
    }

    if (resolved.length === 0 && notes.length === 0 && turn.end && !turn.standalone) {
      userSegments.push({ kind: 'break' })
      raw.push({
        kind: 'no_reply',
        key: `noreply:${tKey}`,
        turnId: turn.id,
        turnKey: tKey,
        entryId: replyKey(turn) || `r:${tKey}`,
        at: turn.end,
      })
    }

    // B2 / B4：本轮主输出结束，切开助手分组后再按真实时间输出轮间 after 与 after_tools
    if (afterSegments.length > 0 || !!turn.end) {
      raw.push({ kind: 'assistant_break' })
    }

    for (const seg of afterSegments) {
      userSegments.push({ kind: 'break' })
      if (seg.kind === 'after_item') {
        if (isServerUnreadPendingDecision(seg.item)) {
          noteLoadedTs(seg.item.at || seg.at)
        }
        raw.push({
          kind: 'boundary',
          key: `after:${tKey}:${seg.item.id}`,
          turnId: turn.id,
          turnKey: tKey,
          entryId: seg.item.id,
          at: seg.at,
          item: seg.item,
          isAfter: true,
        })
      } else {
        raw.push({
          kind: 'after_process',
          key: seg.block.key,
          turnId: turn.id,
          turnKey: tKey,
          anchorKey: seg.block.anchorKey,
          at: seg.block.at,
          endAt: seg.block.endAt,
          block: seg.block,
        })
      }
    }

    if (turnRunning || !!turn.end) {
      userSegments.push({ kind: 'break' })
    }
  })

  for (const p of pending) {
    // pending 是未送达排队消息，不推进已读上限（V3 #03），避免掩盖同时到达但尚未加载的新回复
    userSegments.push({ kind: 'break' })
    raw.push({
      kind: 'user',
      key: p.client_request_id ? `u:req:${p.client_request_id}` : `pending:${p.id}`,
      entryId: p.id,
      source: 'web',
      text: p.text ?? '',
      at: p.at,
      files: p.files,
      quote: p.quote,
      delivery: p.delivery,
      pendingItem: p,
    })
  }

  for (const o of optimistic) {
    userSegments.push({ kind: 'break' })
    raw.push({
      kind: 'user',
      key: `u:req:${o.clientRequestId}`,
      entryId: o.serverId || `opt:${o.clientRequestId}`,
      source: 'web',
      text: o.text,
      at: o.at,
      files: o.files,
      quote: o.quote,
      delivery: o.delivery,
      optimistic: o,
    })
  }

  const userGroupMap = computeUserGroupMap(userSegments)

  // 2. 合并同轮连续助手条目为视觉回复组，并在本地日期变化处插入轻量日期分隔线（#25）
  const blocks: ConversationBlock[] = []
  let curDateKey = ''
  let pendingAssistant: AssistantGroupItem[] = []
  let pendingAssistantRunning = false
  let pendingAssistantOpen = false
  const groupOrdByTurn = new Map<string, number>()

  const flushAssistant = () => {
    if (!pendingAssistant.length) return
    // 按 (turnKey, 轮内组序) 生成稳定 React key，避免前段延迟补入 internalInbox/process 导致 first.key 突变而整组重挂
    const ownerTurnKey = pendingAssistant[0].turnKey
    const ord = groupOrdByTurn.get(ownerTurnKey) ?? 0
    groupOrdByTurn.set(ownerTurnKey, ord + 1)
    blocks.push(
      finalizeAssistantGroup(pendingAssistant, pendingAssistantRunning, pendingAssistantOpen, `ag:${ownerTurnKey}:${ord}`),
    )
    pendingAssistant = []
    pendingAssistantRunning = false
    pendingAssistantOpen = false
  }

  const ensureDateDivider = (iso: string) => {
    const dk = localDateKey(iso)
    if (!dk || dk === curDateKey) return
    flushAssistant()
    curDateKey = dk
    const label = formatDateDividerLabel(iso, now)
    if (label) {
      blocks.push({
        kind: 'date_divider',
        key: `date:${dk}`,
        dateKey: dk,
        label,
        iso,
      })
    }
  }

  for (const r of raw) {
    if (r.kind === 'assistant_break') {
      flushAssistant()
      continue
    }
    ensureDateDivider(r.at)
    if (r.kind === 'assistant_item') {
      pendingAssistant.push(r.item)
      if (r.turnRunning) pendingAssistantRunning = true
      if (r.turnOpen) pendingAssistantOpen = true
      continue
    }
    flushAssistant()
    if (r.kind === 'user') {
      const gm = r.pendingItem || r.optimistic ? undefined : userGroupMap.get(r.entryId)
      blocks.push({
        kind: 'user_msg',
        key: r.key,
        turnId: r.turnId,
        turnKey: r.turnKey,
        entryId: r.entryId,
        source: r.source,
        text: r.text,
        at: r.at,
        deliveredAt: r.deliveredAt,
        files: r.files,
        quote: r.quote,
        delivery: r.delivery,
        pendingItem: r.pendingItem,
        optimistic: r.optimistic,
        groupPos: gm?.pos ?? 'single',
        showMeta: gm?.showMeta ?? true,
        tightTop: gm?.tightTop ?? false,
      })
    } else if (r.kind === 'after_process') {
      blocks.push({
        kind: 'after_process',
        key: r.key,
        turnId: r.turnId,
        turnKey: r.turnKey,
        anchorKey: r.anchorKey,
        at: r.at,
        endAt: r.endAt,
        block: r.block,
      })
    } else if (r.kind === 'boundary') {
      blocks.push({
        kind: 'boundary_card',
        key: r.key,
        turnId: r.turnId,
        turnKey: r.turnKey,
        entryId: r.entryId,
        at: r.at,
        item: r.item,
        isAfter: r.isAfter,
      })
    } else if (r.kind === 'no_reply') {
      blocks.push({
        kind: 'no_reply',
        key: r.key,
        turnId: r.turnId,
        turnKey: r.turnKey,
        entryId: r.entryId,
        at: r.at,
      })
    }
  }
  flushAssistant()

  // 3. 合并相邻纯工具块：仅合并同属连续静默工具执行的相邻块（V3 #09）：
  // - 严禁把上一轮 Stop 后的轮间工具（after_process / isAfter）与下一轮或下一次 wake 的工具合并；
  // - 严禁跨超长间隔（> 5 分钟）合并不同阶段的任务调用。
  const MAX_CONTINUOUS_TOOL_GAP_MS = 5 * 60 * 1000
  const turnMetaByKey = new Map<string, { hasWake: boolean; isEnded: boolean }>()
  for (const tr of turns) {
    turnMetaByKey.set(turnCompositeKey(tr), {
      hasWake: !!tr.wake,
      isEnded: !!tr.end,
    })
  }
  const mergedBlocks: ConversationBlock[] = []
  const isPureProcessGroup = (
    b: ConversationBlock | undefined,
  ): b is Extract<ConversationBlock, { kind: 'assistant_group' }> =>
    !!b && b.kind === 'assistant_group' && b.items.length > 0 && b.items.every((it) => it.kind === 'process')

  const canCoalescePureProcessGroups = (
    prev: Extract<ConversationBlock, { kind: 'assistant_group' }>,
    blk: Extract<ConversationBlock, { kind: 'assistant_group' }>,
  ): boolean => {
    const prevLast = prev.items[prev.items.length - 1]
    const nextFirst = blk.items[0]
    if (!prevLast || prevLast.kind !== 'process' || !nextFirst || nextFirst.kind !== 'process') return false
    if (prevLast.isAfter || nextFirst.isAfter || prevLast.block.isAfter || nextFirst.block.isAfter) return false
    const nextMeta = turnMetaByKey.get(nextFirst.turnKey)
    if (nextMeta?.hasWake && prevLast.turnKey !== nextFirst.turnKey) return false
    const prevEndMs = Date.parse(prevLast.block.endAt || prevLast.block.at || prev.endAt || prev.at || '')
    const nextStartMs = Date.parse(nextFirst.block.at || blk.at || '')
    if (
      prevLast.turnKey !== nextFirst.turnKey &&
      Number.isFinite(prevEndMs) &&
      Number.isFinite(nextStartMs) &&
      nextStartMs - prevEndMs > MAX_CONTINUOUS_TOOL_GAP_MS
    ) {
      return false
    }
    return true
  }

  for (const blk of blocks) {
    const prev = mergedBlocks[mergedBlocks.length - 1]
    if (isPureProcessGroup(prev) && blk.kind === 'assistant_group' && canCoalescePureProcessGroups(prev, blk)) {
      const nextGroup = finalizeAssistantGroup(
        [...prev.items, ...blk.items],
        prev.isRunning || blk.isRunning,
        prev.isOpenTurn || blk.isOpenTurn,
        prev.key,
      )
      mergedBlocks[mergedBlocks.length - 1] = nextGroup
      continue
    }
    if (prev?.kind === 'after_process' && blk.kind === 'after_process' && prev.turnKey === blk.turnKey) {
      const merged = mergeProcessBlocks(prev.block, blk.block)
      mergedBlocks[mergedBlocks.length - 1] = {
        ...prev,
        at: merged.at,
        endAt: merged.endAt,
        block: merged,
      }
      continue
    }
    mergedBlocks.push(blk)
  }

  const visibleEntryIds = collectVisibleEntryIds(mergedBlocks)
  return { blocks: mergedBlocks, visibleEntryIds, lastLoadedAt, activeOpenTurn, lastRealIdx }
}

// collectVisibleEntryIds：按渲染顺序收集所有可见条目唯一 ID（用于新消息未读增量精准计算，#21 / B5）。
export function collectVisibleEntryIds(blocks: readonly ConversationBlock[]): string[] {
  const ids: string[] = []
  for (const b of blocks) {
    if (b.kind === 'user_msg' || b.kind === 'boundary_card' || b.kind === 'no_reply') {
      ids.push(b.entryId)
    } else if (b.kind === 'after_process') {
      ids.push(`proc:${b.anchorKey}`)
    } else if (b.kind === 'assistant_group') {
      for (const it of b.items) {
        if (it.kind === 'process') ids.push(`proc:${it.anchorKey}`)
        else ids.push(it.entryId)
      }
    }
  }
  return ids
}

export type SearchHit = {
  id: string
  entryId: string
  targetType: 'entry' | 'process_row'
  groupKey?: string
  processKey?: string
  /** B6：过程内具体命中的行 ID 与行号（支持超过首批 12 条的精准展开与滚到行）。 */
  rowId?: string
  rowIndex?: number
  earlyCommentaryGroupKey?: string
  turnKey?: string
}

function collectProcessSearchHits(
  block: TurnTimelineProcessBlock,
  kw: string,
  meta: { groupKey?: string; earlyCommentaryGroupKey?: string; turnKey?: string },
): SearchHit[] {
  const has = (s?: string | null) => !!s && s.toLowerCase().includes(kw)
  const hits: SearchHit[] = []
  block.entries.forEach((e, rowIndex) => {
    const matched =
      e.kind === 'tool'
        ? has(e.tool.name) || has(e.tool.brief)
        : has(e.item.text) || has(e.item.req) || has(e.item.dec) || has(e.item.peer) || has(e.item.req_title) || has(e.item.dec_title)
    if (!matched) return
    const rowId = e.kind === 'tool' ? e.id : e.item.id
    hits.push({
      id: `hit:proc:${block.anchorKey}:${rowIndex}:${rowId}`,
      entryId: rowId,
      targetType: 'process_row',
      groupKey: meta.groupKey,
      processKey: block.anchorKey,
      rowId,
      rowIndex,
      earlyCommentaryGroupKey: meta.earlyCommentaryGroupKey,
      turnKey: meta.turnKey,
    })
  })
  return hits
}

// searchConversationBlocks：按可见条目构建逐行搜索索引（含正文、进展、过程内每一行、内部动态、after、after_tools，#28 / B6）。
export function searchConversationBlocks(blocks: readonly ConversationBlock[], query: string): SearchHit[] {
  const kw = query.trim().toLowerCase()
  if (!kw) return []
  const has = (s?: string | null) => !!s && s.toLowerCase().includes(kw)
  const hits: SearchHit[] = []

  for (const b of blocks) {
    if (b.kind === 'user_msg') {
      if (has(b.text) || has(b.quote?.preview)) {
        hits.push({
          id: `hit:${b.entryId}`,
          entryId: b.entryId,
          targetType: 'entry',
          turnKey: b.turnKey,
        })
      }
      continue
    }
    if (b.kind === 'boundary_card') {
      const it = b.item
      if (has(it.text) || has(it.req) || has(it.dec) || has(it.req_title) || has(it.dec_title) || has(it.peer)) {
        hits.push({
          id: `hit:${b.entryId}`,
          entryId: b.entryId,
          targetType: 'entry',
          turnKey: b.turnKey,
        })
      }
      continue
    }
    if (b.kind === 'after_process') {
      hits.push(...collectProcessSearchHits(b.block, kw, { turnKey: b.turnKey }))
      continue
    }
    if (b.kind === 'assistant_group') {
      const earlySet = new Set(b.earlyFoldKeys)
      for (const item of b.items) {
        if (item.kind === 'commentary') {
          if (has(item.msg.text)) {
            hits.push({
              id: `hit:${item.entryId}`,
              entryId: item.entryId,
              targetType: 'entry',
              groupKey: b.key,
              earlyCommentaryGroupKey: earlySet.has(item.key) ? b.key : undefined,
              turnKey: item.turnKey,
            })
          }
        } else if (item.kind === 'final') {
          if (has(item.msg.text)) {
            hits.push({
              id: `hit:${item.entryId}`,
              entryId: item.entryId,
              targetType: 'entry',
              groupKey: b.key,
              turnKey: item.turnKey,
            })
          }
        } else if (item.kind === 'note') {
          if (has(item.note.text)) {
            hits.push({
              id: `hit:${item.entryId}`,
              entryId: item.entryId,
              targetType: 'entry',
              groupKey: b.key,
              turnKey: item.turnKey,
            })
          }
        } else if (item.kind === 'process') {
          hits.push(
            ...collectProcessSearchHits(item.block, kw, {
              groupKey: b.key,
              earlyCommentaryGroupKey: earlySet.has(item.key) ? b.key : undefined,
              turnKey: item.turnKey,
            }),
          )
        }
      }
    }
  }
  return hits
}

// findLocateTarget：支持直接 entryId、同文 final 取代 Stop 后的旧 r: 别名、独立 after_process 与过程内 item.id 查找（#29 / B7）。
export function findLocateTarget(
  blocks: readonly ConversationBlock[],
  locateId: string,
): { entryId: string; processKey?: string; rowId?: string; earlyCommentaryGroupKey?: string } | null {
  const id = locateId.trim()
  if (!id) return null
  for (const b of blocks) {
    if (b.kind === 'user_msg' || b.kind === 'boundary_card' || b.kind === 'no_reply') {
      if (b.entryId === id) return { entryId: b.entryId }
      continue
    }
    if (b.kind === 'after_process') {
      if (b.anchorKey === id || b.key === id) {
        return { entryId: b.anchorKey, processKey: b.anchorKey }
      }
      const inner = b.block.entries.find((e) => (e.kind === 'tool' ? e.id === id : e.item.id === id))
      if (inner) {
        const rid = inner.kind === 'tool' ? inner.id : inner.item.id
        return { entryId: rid, processKey: b.anchorKey, rowId: rid }
      }
      continue
    }
    if (b.kind === 'assistant_group') {
      const earlySet = new Set(b.earlyFoldKeys)
      for (const item of b.items) {
        if (item.kind === 'commentary') {
          if (item.entryId === id) {
            return {
              entryId: item.entryId,
              earlyCommentaryGroupKey: earlySet.has(item.key) ? b.key : undefined,
            }
          }
        } else if (item.kind === 'final') {
          if (item.entryId === id || item.aliases?.includes(id)) {
            return { entryId: item.entryId }
          }
        } else if (item.kind === 'note') {
          if (item.entryId === id) return { entryId: item.entryId }
        } else if (item.kind === 'process') {
          const earlyKey = earlySet.has(item.key) ? b.key : undefined
          if (item.anchorKey === id || item.key === id) {
            return { entryId: item.anchorKey, processKey: item.anchorKey, earlyCommentaryGroupKey: earlyKey }
          }
          const inner = item.block.entries.find((e) => (e.kind === 'tool' ? e.id === id : e.item.id === id))
          if (inner) {
            const rid = inner.kind === 'tool' ? inner.id : inner.item.id
            return {
              entryId: rid,
              processKey: item.anchorKey,
              rowId: rid,
              earlyCommentaryGroupKey: earlyKey,
            }
          }
        }
      }
    }
  }
  return null
}

// computeAppendedNewEntries：精准区分「历史前插 / 队列替换 / 真正新增条目（即使队尾存在待送或乐观消息）」（#21 / B5）：
// 历史翻页只会插在首个已知旧条目之前；首个已知旧条目及之后出现的任何全新 ID（排除已替换的乐观/自有队列 ID）均计为新消息。
export function computeAppendedNewEntries(
  prevIds: readonly string[],
  nextIds: readonly string[],
  replacedOptimisticIds?: ReadonlySet<string>,
): number {
  if (!prevIds.length || !nextIds.length) return 0
  const prevSet = new Set(prevIds)
  let firstOldPos = -1
  for (let i = 0; i < nextIds.length; i++) {
    if (prevSet.has(nextIds[i])) {
      firstOldPos = i
      break
    }
  }
  if (firstOldPos < 0) return 0
  let added = 0
  for (let i = firstOldPos + 1; i < nextIds.length; i++) {
    const id = nextIds[i]
    if (prevSet.has(id)) continue
    if (replacedOptimisticIds?.has(id)) continue
    added++
  }
  return added
}
