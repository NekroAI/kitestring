import type { InfiniteData } from '@tanstack/react-query'
import type { Schemas } from '../api/client.ts'
import { replyKey } from './turns.ts'

export type Turn = Schemas['Turn']
export type TurnMessage = Schemas['TurnMessage']
export type ToolCall = Schemas['ToolCall']
export type TurnNote = Schemas['TurnNote']
export type TurnsPage = Schemas['TurnsOutBody']

export type SessionMsgPush = {
  rev: number
  session_key: string
  kind: 'message' | 'prompt' | 'stop' | 'tool' | 'mid_reply' | 'sync'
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
}

const SLACK_MS = 3000

function parseMs(iso?: string): number {
  if (!iso) return 0
  const n = Date.parse(iso)
  return Number.isFinite(n) ? n : 0
}

function normText(s?: string | null): string {
  return (s ?? '').replace(/\r\n/g, '\n').trim()
}

export type ResolvedTurnMessage = {
  key: string
  entryId: string
  phase: 'commentary' | 'final'
  text: string
  at: string
  briefNote?: boolean
  syntheticReply?: boolean
}

// resolveTurnMessages 将一轮里的 turn.messages 与历史/Stop turn.reply 去重合并为有序可见消息列表（R-909）：
//   - 若 turn.messages 已包含与 turn.reply 相同正文的 final，则不重复渲染 turn.reply；
//   - 若无 turn.messages（老数据或其他 Harness 仅靠 Stop），退回渲染 turn.reply，零回退。
export function resolveTurnMessages(x: Turn): ResolvedTurnMessage[] {
  const raw = x.messages ?? []
  const out: ResolvedTurnMessage[] = []
  const finalNorms = new Set<string>()
  for (const m of raw) {
    const txt = (m.text ?? '').trim()
    if (!txt) continue
    const phase: 'commentary' | 'final' = m.phase === 'commentary' ? 'commentary' : 'final'
    if (phase === 'final') finalNorms.add(normText(txt))
    out.push({
      key: m.source_id ? `src:${m.source_id}` : `id:${m.id}`,
      entryId: `m:${m.id}`,
      phase,
      text: txt,
      at: m.at,
    })
  }
  const rep = (x.reply ?? '').trim()
  if (rep && !finalNorms.has(normText(rep))) {
    out.push({
      key: `reply:${x.reply_id || x.id}`,
      entryId: replyKey(x) || `r:${x.id}`,
      phase: 'final',
      text: rep,
      at: x.end ?? x.start,
      briefNote: x.reply_kind === 'brief',
      syntheticReply: true,
    })
  }
  return out
}

// countVisibleTurnEntries 计算用于贴底跟随与历史阅读新消息计数（unseenCount）的总可见条目数，
// 覆盖同一开放轮内新增的多条 commentary / final / note / reply。
export function countVisibleTurnEntries(turns: readonly Turn[]): number {
  let n = 0
  for (const t of turns) {
    n += 1
    n += resolveTurnMessages(t).length
    n += t.notes?.length ?? 0
  }
  return n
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
    if (best >= 0) return best
  }
  let best = -1
  for (let i = 0; i < turns.length; i++) {
    if (parseMs(turns[i].start) > atMs + SLACK_MS) break
    best = i
  }
  return best
}

function sortMessages(list: TurnMessage[]): TurnMessage[] {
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
  if (list.some((c) => c.at === call.at && c.name === call.name && (c.brief ?? '') === (call.brief ?? ''))) {
    return base
  }
  if (list.length < 200) list.push(call)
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

// applyLiveSessionMsg 将 SSE 推送的 session_msg 0ms 原地合入当前会话 TurnsPage 缓存（R-909）。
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

  const commit = (nextTurns: Turn[]) => {
    const nextPages = [{ ...page0, turns: nextTurns }, ...old.pages.slice(1)]
    return { data: { ...old, pages: nextPages }, patched: true, needsRefetch: false }
  }

  switch (push.kind) {
    case 'prompt': {
      const p = push.prompt
      if (!p) return { data: old, patched: false, needsRefetch: false }
      if (turns.some((t) => t.prompt_id && t.prompt_id === p.id)) {
        return { data: old, patched: true, needsRefetch: false }
      }
      const nextTurn: Turn = {
        id: p.turn_id || p.id,
        start: p.at,
        source: p.source,
        prompt: p.text,
        prompt_id: p.id,
        wake: p.wake || undefined,
        wake_note: p.wake_note || undefined,
        inbox: [],
        items: [],
        tools: emptyToolSum(),
        reply_kind: 'none',
        after: [],
        after_tools: emptyToolSum(),
        messages: [],
      }
      turns.push(nextTurn)
      turns.sort((a, b) => parseMs(a.start) - parseMs(b.start))
      return commit(turns)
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

    case 'tool': {
      const tc = push.tool
      if (!tc) return { data: old, patched: false, needsRefetch: false }
      let idx = findHostTurnIndex(turns, tc.at, push.turn_id)
      if (idx < 0) {
        if (!turns.length) return { data: old, patched: false, needsRefetch: true }
        idx = turns.length - 1
      }
      const target = turns[idx]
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
      const idx = findHostTurnIndex(turns, mr.at, push.turn_id)
      if (idx < 0) return { data: old, patched: false, needsRefetch: true }
      const target = turns[idx]
      const notes = [...(target.notes ?? [])]
      if (!notes.some((n) => n.at === mr.at && normText(n.text) === normText(mr.text))) {
        notes.push(mr)
      }
      turns[idx] = { ...target, notes }
      return commit(turns)
    }
  }
}
