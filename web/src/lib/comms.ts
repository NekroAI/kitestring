// 通讯页（R-249）的筛选：按会话、身份、需求、要动手 / 只告知 / 广播、没送到、关键词过滤消息；纸鸢提醒另由开关控制。

export type CommsRange = 'h1' | 'h6' | 'today' | 'week'
export type CommsKind = 'all' | 'action' | 'fyi' | 'cast' | 'relay'
export type HarnessToolKey = 'claude' | 'codex' | 'agy' | 'dsh'

export type CommsProjectLike = {
  id: string
  name: string
  last_message_at?: string | null
  last_session_at?: string | null
  last_active_at?: string | null
  brief_at?: string | null
  need_at?: string | null
  created_at?: string | null
}

const isoMs = (v?: string | null): number => {
  if (!v) return 0
  const ms = Date.parse(v)
  return Number.isNaN(ms) || ms <= 0 ? 0 : ms
}

// projectActivityTs：项目最近活跃时间戳（R-424）。
// 优先取项目最近团队消息时间与最近活跃会话时间的最新值；都没有时兜底项目自身最近更新时间（last_active_at / 简报 / 增员 / 创建时间）。
export function projectActivityTs(p: CommsProjectLike): number {
  const primary = Math.max(isoMs(p.last_message_at), isoMs(p.last_session_at))
  if (primary > 0) return primary
  return isoMs(p.last_active_at) || Math.max(isoMs(p.brief_at), isoMs(p.need_at), isoMs(p.created_at))
}

// sortCommsProjects：按项目最近活跃时间降序排列，活跃时间相同时按名称升序（R-424）。
export function sortCommsProjects<T extends CommsProjectLike>(list: readonly T[]): T[] {
  return [...list].sort((a, b) => projectActivityTs(b) - projectActivityTs(a) || a.name.localeCompare(b.name))
}

// pickDefaultCommsProject：未显式选择项目时的默认落点（R-424）：有待送达的项目优先，其次最近活跃项目。
export function pickDefaultCommsProject<T extends CommsProjectLike>(list: readonly T[], pending: readonly { project_id: string }[] = []): string {
  const sorted = sortCommsProjects(list)
  const visible = new Set(sorted.map((p) => p.id))
  const pendingHit = pending.find((x) => visible.has(x.project_id))?.project_id || pending[0]?.project_id
  return pendingHit || sorted[0]?.id || ''
}

function normToolName(raw?: string | null): HarnessToolKey | '' {
  const s = (raw ?? '').trim().toLowerCase()
  if (!s) return ''
  if (s === 'claude' || s.startsWith('claude')) return 'claude'
  if (s === 'codex' || s.startsWith('codex')) return 'codex'
  if (s === 'agy' || s.startsWith('antigravity') || s.startsWith('agy')) return 'agy'
  if (s === 'dsh' || s.startsWith('dsh')) return 'dsh'
  return ''
}

// peerToolKey：解析会话胶囊对应的 Harness 图标代号（R-424）。
// 依次取：在线会话记录的 tool、后端补齐的 tool_key、会话键前缀（claude: / codex: / agy: / dsh:）、展示用 tool 名称。
export function peerToolKey(key?: string, tool?: string, toolKey?: string, sessionTool?: string): HarnessToolKey | '' {
  const fromKey = key && key.includes(':') ? key.slice(0, key.indexOf(':')) : ''
  return normToolName(sessionTool) || normToolName(toolKey) || normToolName(fromKey) || normToolName(tool)
}

export type CommsMsgLike = {
  code?: string
  system: boolean
  broadcast: boolean
  fyi: boolean
  requirement?: string
  text: string
  full: string
  from?: { key: string; role: string; title?: string; agent_name?: string }
  recipients: { to: string; role?: string; title?: string; status: string; held?: boolean }[] | null
}

export type CommsFilter = {
  session?: string // 会话键：发的或收的
  role?: string // 身份；'none' = 无身份；空 = 不限
  req?: string // 需求编号
  kind: CommsKind
  unsent: boolean
  q: string
}

const rcpts = (m: CommsMsgLike) => m.recipients ?? []

// involves：会话 key 是这条消息的发送方或收件人之一。
export const involves = (m: CommsMsgLike, key: string) => m.from?.key === key || rcpts(m).some((r) => r.to === key)

// unsent：有收件人要动手却还没送到（等对方醒来或对方不在线）；只告知、按设计攒着的不算（R-294）。
export const unsent = (m: CommsMsgLike) => rcpts(m).some((r) => r.status !== 'delivered' && !r.held)

const roleOf = (r: string | undefined) => r || 'none'

export function matches(m: CommsMsgLike, f: CommsFilter): boolean {
  if (f.kind === 'relay') return false
  if (f.session && !involves(m, f.session)) return false
  if (f.role && roleOf(m.from?.role) !== f.role && !rcpts(m).some((r) => roleOf(r.role) === f.role)) return false
  if (f.req && m.requirement !== f.req) return false
  if (f.kind === 'action' && m.fyi) return false
  if (f.kind === 'fyi' && !m.fyi) return false
  if (f.kind === 'cast' && !m.broadcast) return false
  if (f.unsent && !unsent(m)) return false
  const q = f.q.trim().toLowerCase()
  if (q) {
    const hay = [m.code, m.full, m.text, m.requirement, m.from?.title, m.from?.agent_name, ...rcpts(m).map((r) => r.title)].filter(Boolean).join('\n').toLowerCase()
    if (!hay.includes(q)) return false
  }
  return true
}

export type CommsRelayLike = {
  code: string
  directive_kind?: string
  status: string
  from: { key: string; role: string; title?: string }
  to?: { key: string; role: string; title?: string } | null
  to_title?: string
  to_short_id?: string
  doing?: string
  agreements?: string
  caveats?: string
  fresh?: boolean
  task?: string
  auth_code?: string
  issuer_key?: string
  authorized_by?: string
  auth_reason?: string
  defer_reason?: string
  reject_reason?: string
  confirm_code?: string
  timeout_outcome?: string
  requirements?: string[] | null
  created_at: string
}

export function matchesRelay(r: CommsRelayLike, f: CommsFilter): boolean {
  if (f.unsent) return false
  if (f.kind !== 'all' && f.kind !== 'relay') return false
  if (f.session && r.from.key !== f.session && r.to?.key !== f.session && r.issuer_key !== f.session) return false
  if (f.role && roleOf(r.from.role) !== f.role && !(r.to && roleOf(r.to.role) === f.role)) return false
  if (f.req && !(r.requirements ?? []).includes(f.req)) return false
  const q = f.q.trim().toLowerCase()
  if (q) {
    const hay = [
      r.code,
      r.from.title,
      r.to?.title,
      r.to_title,
      r.to_short_id,
      r.doing,
      r.agreements,
      r.caveats,
      r.task,
      r.auth_code,
      r.authorized_by,
      r.auth_reason,
      r.defer_reason,
      r.reject_reason,
      r.confirm_code,
      ...(r.requirements ?? []),
    ]
      .filter(Boolean)
      .join('\n')
      .toLowerCase()
    if (!hay.includes(q)) return false
  }
  return true
}

export type CommsTimelineEntry<M extends { code: string; created_at: string }, R extends { code: string; created_at: string }> =
  | { kind: 'msg'; key: string; at: number; msg: M }
  | { kind: 'relay'; key: string; at: number; relay: R }

export function mergeCommsTimeline<M extends { code: string; created_at: string }, R extends { code: string; created_at: string }>(
  messages: readonly M[],
  relays: readonly R[],
): CommsTimelineEntry<M, R>[] {
  const out: CommsTimelineEntry<M, R>[] = [
    ...messages.map((msg) => ({ kind: 'msg' as const, key: `m:${msg.code}`, at: isoMs(msg.created_at), msg })),
    ...relays.map((relay) => ({ kind: 'relay' as const, key: `r:${relay.code}`, at: isoMs(relay.created_at), relay })),
  ]
  out.sort((a, b) => b.at - a.at)
  return out
}

// rangeStart：时间范围的起点（本地时间）。1 小时 / 6 小时按整分钟取，免得每次刷新都换一个查询。
export function rangeStart(range: CommsRange, now: number): Date {
  const minute = Math.floor(now / 60_000) * 60_000
  switch (range) {
    case 'h1':
      return new Date(minute - 3_600_000)
    case 'h6':
      return new Date(minute - 6 * 3_600_000)
    case 'week': {
      const d = dayStart(now)
      d.setDate(d.getDate() - 6)
      return d
    }
    default:
      return dayStart(now)
  }
}

// dayStart：本地今天零点。
export function dayStart(now: number): Date {
  const d = new Date(now)
  d.setHours(0, 0, 0, 0)
  return d
}
