import type { Schemas, Session } from '../api/client.ts'
import { ALL, inScope, scopeKey, scopedPath, type Scope } from './scope.ts'

// 统一会话工作区纯逻辑（R-905）：
// 1. 规范路由解析与旧参数迁移（thread / view=team / chat / session / msg / relay / unsent / tab=link）；
// 2. 会话排序、置顶、分组、重名消歧、搜索筛选与未读口径；
// 3. 轮次内部动态与工具折叠归类（绝不折叠待审批、待答复决策、受阻与需人工介入失败）；
// 4. 乐观发送按 client_request_id 幂等对齐、引用清洗、工作台返回状态与阅读锚点本地记忆。

export type Turn = Schemas['Turn']
export type TurnItem = Schemas['TurnItem']
export type QuoteRef = Schemas['QuoteRef']
export type WebDelivery = Schemas['WebDelivery']
export type DeliveryCap = Schemas['SessionDeliveryCap']

export type CommsMode = 'workspace' | 'team'

export type ParsedCommsUrl = {
  mode: CommsMode
  thread: string | null
  locate: string | null
  detailOpen: boolean
  teamSession: string | null
  teamMsg: string | null
  teamRelay: string | null
  teamUnsent: boolean
  redirectLink: boolean
  redirectProject: string | null
  needsNormalize: boolean
}

// parseCommsUrl：解析 /comms 查询串，先认规范参数再兼容旧 chat / session / msg / relay / unsent / tab=link / project。
export function parseCommsUrl(search: string): ParsedCommsUrl {
  const p = new URLSearchParams(search)
  const rawProject = p.get('project')?.trim() || null
  if (p.get('tab') === 'link') {
    return {
      mode: 'workspace',
      thread: null,
      locate: null,
      detailOpen: false,
      teamSession: null,
      teamMsg: null,
      teamRelay: null,
      teamUnsent: false,
      redirectLink: true,
      redirectProject: rawProject,
      needsNormalize: true,
    }
  }

  const rawView = p.get('view')
  const rawThread = p.get('thread')
  const rawChat = p.get('chat')
  const rawSession = p.get('session')
  const rawMsg = p.get('msg')
  const rawRelay = p.get('relay')
  const rawUnsent = p.get('unsent') === '1'
  const rawLocate = p.get('locate')
  const detailOpen = p.get('detail') === '1'

  const hasTeamSignal = rawView === 'team' || !!rawMsg || !!rawRelay || rawUnsent || !!rawChat || (!!rawSession && !rawThread)

  if (hasTeamSignal) {
    const teamSession = rawSession || (rawChat && rawChat !== 'all' ? rawChat : null)
    // 规范化条件：需要显式 view=team、不能混带 thread、旧 chat 迁为 session
    const needsNormalize = rawView !== 'team' || !!rawThread || rawChat !== null || detailOpen
    return {
      mode: 'team',
      thread: null,
      locate: null,
      detailOpen: false,
      teamSession,
      teamMsg: rawMsg,
      teamRelay: rawRelay,
      teamUnsent: rawUnsent,
      redirectLink: false,
      redirectProject: rawProject,
      needsNormalize: needsNormalize || !!rawProject,
    }
  }

  const needsNormalize = (rawView !== null && rawView !== '') || !!rawProject
  return {
    mode: 'workspace',
    thread: rawThread || null,
    locate: rawLocate || null,
    detailOpen,
    teamSession: null,
    teamMsg: null,
    teamRelay: null,
    teamUnsent: false,
    redirectLink: false,
    redirectProject: rawProject,
    needsNormalize,
  }
}

// normalizeCommsSearch：按解析结果生成规范查询串，保留无关抽屉参数（如 r / plan / a / d / bk），杜绝循环重定向和团队链接混带 thread。
export function normalizeCommsSearch(search: string): string {
  const parsed = parseCommsUrl(search)
  const src = new URLSearchParams(search)
  const out = new URLSearchParams()

  // 保留跨页抽屉参数（?s=、?r=、?plan=、?a=、?d=、?bk=、?q=、?qp=、?new=）
  for (const k of ['s', 'r', 'plan', 'a', 'd', 'bk', 'q', 'qp', 'new']) {
    const v = src.get(k)
    if (v !== null) out.set(k, v)
  }

  if (parsed.mode === 'team') {
    out.set('view', 'team')
    if (parsed.teamSession) out.set('session', parsed.teamSession)
    if (parsed.teamMsg) out.set('msg', parsed.teamMsg)
    if (parsed.teamRelay) out.set('relay', parsed.teamRelay)
    if (parsed.teamUnsent) out.set('unsent', '1')
  } else {
    if (parsed.thread) out.set('thread', parsed.thread)
    if (parsed.locate) out.set('locate', parsed.locate)
    if (parsed.detailOpen && parsed.thread) out.set('detail', '1')
  }

  const s = out.toString()
  return s ? `?${s}` : ''
}

// threadHref：生成会话工作区规范地址，使用 URLSearchParams 正确编码会话键中的冒号等特殊字符。
export function threadHref(
  scope: Scope,
  sessionKey: string,
  opts?: { projectId?: string | null; members?: readonly string[]; locate?: string; detail?: boolean },
): string {
  const targetScope = opts?.projectId && !inScope(scope, opts.projectId, opts.members) ? ALL : scope
  const q = new URLSearchParams()
  q.set('thread', sessionKey)
  if (opts?.locate) q.set('locate', opts.locate)
  if (opts?.detail) q.set('detail', '1')
  return scopedPath(targetScope, 'comms', q.toString())
}

// teamCommsHref：生成团队记录规范地址（显式 view=team，不混带 thread）。
export function teamCommsHref(scope: Scope, opts?: { session?: string; unsent?: boolean; msg?: string; relay?: string }): string {
  const q = new URLSearchParams()
  q.set('view', 'team')
  if (opts?.session) q.set('session', opts.session)
  if (opts?.unsent) q.set('unsent', '1')
  if (opts?.msg) q.set('msg', opts.msg)
  if (opts?.relay) q.set('relay', opts.relay)
  return scopedPath(scope, 'comms', q.toString())
}

// ---------- 会话列表排序、分组、筛选与消歧 ----------

export type WorkspaceFilter = {
  q: string
  device: string
  tool: string
  role: string
  status: string
}

export const EMPTY_WORKSPACE_FILTER: WorkspaceFilter = {
  q: '',
  device: '',
  tool: '',
  role: '',
  status: '',
}

export function isEndedOrArchived(s: Pick<Session, 'state' | 'done_at' | 'retired_at'>): boolean {
  return s.state === 'ended' || !!s.done_at || !!s.retired_at
}

// effectiveInteractionTime：列表「最近」排序只按有效互动时间（用户发言 / 正式答复 / 待办决策），
// 绝不被后台心跳、工具计时器或费用刷新改排；无新字段时兜底 last_active_at。
export function effectiveInteractionTime(s: Pick<Session, 'last_interaction_at' | 'last_active_at' | 'started_at'>): string {
  return s.last_interaction_at || s.last_active_at || s.started_at || ''
}

// sortWorkspaceSessions：置顶在前（按置顶时间降序），最近在后（按有效互动时间降序），同时间按会话键稳定打破平局。
// 置顶项不会在最近区重复出现。
export function splitAndSortWorkspaceSessions(list: readonly Session[]): {
  pinned: Session[]
  recent: Session[]
  history: Session[]
} {
  const pinned: Session[] = []
  const recent: Session[] = []
  const history: Session[] = []

  for (const s of list) {
    if (s.workspace_pinned) pinned.push(s)
    else if (isEndedOrArchived(s)) history.push(s)
    else recent.push(s)
  }

  const byPin = (a: Session, b: Session) =>
    (b.workspace_pinned_at ?? '').localeCompare(a.workspace_pinned_at ?? '') ||
    effectiveInteractionTime(b).localeCompare(effectiveInteractionTime(a)) ||
    a.key.localeCompare(b.key)

  const byRecent = (a: Session, b: Session) =>
    effectiveInteractionTime(b).localeCompare(effectiveInteractionTime(a)) || a.key.localeCompare(b.key)

  pinned.sort(byPin)
  recent.sort(byRecent)
  history.sort(byRecent)
  return { pinned, recent, history }
}

// sessionDisplayName：会话基础称呼（名字优先，其次标题、项目名、目录末段）。
export function baseSessionName(s: Pick<Session, 'name' | 'title' | 'project_name' | 'cwd' | 'key'>): string {
  if (s.name?.trim()) return s.name.trim()
  if (s.title?.trim()) return s.title.trim()
  if (s.project_name?.trim()) return s.project_name.trim()
  const tail = s.cwd ? s.cwd.replace(/\/+$/, '').split('/').pop() : ''
  return tail || s.key
}

export function titleContainsRole(title: string, roleLabel: string): boolean {
  const r = roleLabel.trim()
  return !!r && title.includes(r)
}

// disambiguateSessionNames：当不同会话重名时补齐设备或工具后缀，防止同项目/跨项目同名会话误认与误投（R-905 §3.1 / §9.2）。
export function disambiguateSessionNames(list: readonly Session[]): Map<string, string> {
  const counts = new Map<string, Session[]>()
  for (const s of list) {
    const base = baseSessionName(s)
    const arr = counts.get(base)
    if (arr) arr.push(s)
    else counts.set(base, [s])
  }
  const out = new Map<string, string>()
  for (const [, group] of counts) {
    if (group.length === 1) {
      out.set(group[0].key, '')
      continue
    }
    const devCounts = new Map<string, number>()
    for (const s of group) {
      const k = s.device_name || ''
      devCounts.set(k, (devCounts.get(k) ?? 0) + 1)
    }
    for (const s of group) {
      const dev = s.device_name || ''
      if (dev && (devCounts.get(dev) ?? 0) === 1) {
        out.set(s.key, dev)
      } else {
        const parts = [dev, s.tool].filter(Boolean)
        out.set(s.key, parts.join(' · ') || s.key.slice(-6))
      }
    }
  }
  return out
}

export function sessionHasDirectPending(s: Pick<Session, 'state' | 'wait_kind' | 'pending_decisions'>): boolean {
  return (
    s.state === 'waiting_approval' ||
    s.state === 'waiting_answer' ||
    s.wait_kind === 'approval' ||
    s.wait_kind === 'question' ||
    (s.pending_decisions ?? 0) > 0
  )
}

export function sessionUnreadCount(s: Pick<Session, 'unread_count'>): number {
  return Math.max(0, s.unread_count ?? 0)
}

export function workspaceStatusBucket(s: Session): string {
  if (sessionHasDirectPending(s)) return 'pending'
  if (s.state === 'running' || s.state === 'background') return 'running'
  if (s.parked) return 'parked'
  if (s.state === 'ended' || s.retired_at || s.done_at) return 'ended'
  if (s.state === 'lost' || s.offline_at) return 'offline'
  return 'idle'
}

export function matchesWorkspaceFilter(s: Session, f: WorkspaceFilter, roleLabel?: string): boolean {
  if (f.device && s.device_id !== f.device && s.device_name !== f.device) return false
  if (f.tool && s.tool !== f.tool) return false
  if (f.role) {
    if (f.role === 'none' ? !!s.role : s.role !== f.role) return false
  }
  if (f.status && workspaceStatusBucket(s) !== f.status) return false
  const kw = f.q.trim().toLowerCase()
  if (!kw) return true
  const hay = [
    s.name,
    s.title,
    s.project_name,
    s.role,
    roleLabel,
    s.device_name,
    s.tool,
    s.model,
    s.key,
    s.last_preview,
    s.summary,
  ]
  return hay.some((v) => !!v && v.toLowerCase().includes(kw))
}

export function groupSessionsByProject(list: readonly Session[]): { projectId: string; projectName: string; items: Session[] }[] {
  const map = new Map<string, { projectId: string; projectName: string; items: Session[] }>()
  for (const s of list) {
    const pid = s.project_id || '_none'
    let g = map.get(pid)
    if (!g) {
      g = { projectId: pid, projectName: s.project_name || '', items: [] }
      map.set(pid, g)
    }
    g.items.push(s)
  }
  return [...map.values()]
}

// ---------- 轮次内部动态折叠与分类 ----------

export type ClassifiedTurn = {
  webInputs: TurnItem[]
  urgentItems: TurnItem[]
  internalInbox: TurnItem[]
  internalActions: TurnItem[]
  internalTotal: number
  internalHighlight: string
  toolCount: number
}

// isUrgentTurnItem：审批、待答复决策、提问、受阻状态与需人工介入的关键节点绝不折叠（R-905 §4 / §9.1）。
export function isUrgentTurnItem(it: TurnItem): boolean {
  if (it.kind === 'ask') return true
  if (it.kind === 'raise' && it.dec_status === 'pending' && !it.note) return true
  if (it.kind === 'status' && (it.to === 'blocked' || it.to === 'review')) return true
  if (it.kind === 'stop_by' || it.kind === 'ended') return true
  if (it.kind === 'handoff' || it.kind === 'takeover') return true
  return false
}

export function classifyTurn(x: Turn): ClassifiedTurn {
  const inbox = x.inbox ?? []
  const webInputs = inbox.filter((i) => i.web)
  const internalInbox = inbox.filter((i) => !i.web)
  const items = x.items ?? []
  const urgentItems: TurnItem[] = []
  const internalActions: TurnItem[] = []
  for (const it of items) {
    if (isUrgentTurnItem(it)) urgentItems.push(it)
    else internalActions.push(it)
  }

  const internalTotal = internalInbox.length + internalActions.length
  const firstMeaningful =
    internalInbox.find((i) => i.req || i.dec || i.text) ??
    internalActions.find((i) => i.req || i.dec || i.text)
  let internalHighlight = ''
  if (firstMeaningful) {
    const code = firstMeaningful.req || firstMeaningful.dec || ''
    const line = (firstMeaningful.text ?? '').trim().split('\n')[0] ?? ''
    const snippet = line.length > 42 ? `${line.slice(0, 42)}…` : line
    internalHighlight = [code, snippet].filter(Boolean).join(' ')
  }

  return {
    webInputs,
    urgentItems,
    internalInbox,
    internalActions,
    internalTotal,
    internalHighlight,
    toolCount: x.tools?.n ?? 0,
  }
}

export type TurnProcessEntry =
  | {
      id: string
      kind: 'tool'
      at: string
      sortMs: number
      order: number
      tool: Schemas['ToolCall']
    }
  | {
      id: string
      kind: 'inbox'
      at: string
      sortMs: number
      order: number
      item: TurnItem
    }
  | {
      id: string
      kind: 'action'
      at: string
      sortMs: number
      order: number
      item: TurnItem
    }

const PROCESS_KIND_RANK: Record<TurnProcessEntry['kind'], number> = {
  inbox: 0,
  tool: 1,
  action: 2,
}

function parseSortMs(iso?: string | null): number {
  if (!iso) return Number.POSITIVE_INFINITY
  const ms = Date.parse(iso)
  return Number.isFinite(ms) ? ms : Number.POSITIVE_INFINITY
}

// buildTurnProcessEntries：将本轮工具调用、内部 inbox 与非紧急动作合入同一时间序列，
// 按实际时间升序稳定混排（同毫秒按 inbox → tool → action，同类别按原序号保序，缺时间沉底不破坏排序稳定性，R-905 §10）。
export function buildTurnProcessEntries(x: Turn, classified?: ClassifiedTurn): TurnProcessEntry[] {
  const c = classified ?? classifyTurn(x)
  const entries: TurnProcessEntry[] = []

  c.internalInbox.forEach((item, idx) => {
    const at = item.delivered_at || item.at || ''
    entries.push({
      id: item.id,
      kind: 'inbox',
      at,
      sortMs: parseSortMs(at),
      order: idx,
      item,
    })
  })

  ;(x.tools?.list ?? []).forEach((tool, idx) => {
    const at = tool.at || ''
    entries.push({
      id: `tool:${idx}:${at}:${tool.name}`,
      kind: 'tool',
      at,
      sortMs: parseSortMs(at),
      order: idx,
      tool,
    })
  })

  c.internalActions.forEach((item, idx) => {
    const at = item.at || ''
    entries.push({
      id: item.id,
      kind: 'action',
      at,
      sortMs: parseSortMs(at),
      order: idx,
      item,
    })
  })

  entries.sort((a, b) => {
    if (a.sortMs !== b.sortMs) return a.sortMs - b.sortMs
    if (a.kind !== b.kind) return PROCESS_KIND_RANK[a.kind] - PROCESS_KIND_RANK[b.kind]
    if (a.kind === 'inbox' && b.kind === 'inbox') {
      const aOrig = parseSortMs(a.item.at)
      const bOrig = parseSortMs(b.item.at)
      if (aOrig !== bOrig) return aOrig - bOrig
    }
    return a.order - b.order
  })

  return entries
}

export function turnMatchesSearch(x: Turn, q: string): { matched: boolean; inInternal: boolean; inTools: boolean } {
  const kw = q.trim().toLowerCase()
  if (!kw) return { matched: false, inInternal: false, inTools: false }
  const c = classifyTurn(x)
  const has = (s?: string | null) => !!s && s.toLowerCase().includes(kw)

  const inMain =
    has(x.prompt) ||
    has(x.reply) ||
    (x.messages ?? []).some((m) => has(m.text)) ||
    c.webInputs.some((m) => has(m.text) || has(m.quote?.preview)) ||
    (x.notes ?? []).some((n) => has(n.text)) ||
    c.urgentItems.some((it) => has(it.text) || has(it.req) || has(it.dec) || has(it.req_title) || has(it.dec_title))

  const inInternal =
    c.internalInbox.some((it) => has(it.text) || has(it.req) || has(it.dec) || has(it.peer)) ||
    c.internalActions.some((it) => has(it.text) || has(it.req) || has(it.dec) || has(it.peer))

  const inTools = (x.tools?.list ?? []).some((c) => has(c.name) || has(c.brief))

  return { matched: inMain || inInternal || inTools, inInternal, inTools }
}

// ---------- 乐观发送对齐（严格按 client_request_id，绝不按文本去重） ----------

export type OptimisticSend = {
  clientRequestId: string
  sessionKey: string
  text: string
  files: Schemas['FileRef'][]
  quote?: QuoteRef
  at: string
  state: 'sending' | 'unknown' | 'failed'
  error?: string
}

export function reconcileOptimisticSends(
  optimistic: readonly OptimisticSend[],
  serverTurns: readonly Turn[],
  serverPending: readonly TurnItem[],
): OptimisticSend[] {
  if (!optimistic.length) return []
  const confirmedReqIds = new Set<string>()
  for (const p of serverPending) {
    if (p.client_request_id) confirmedReqIds.add(p.client_request_id)
  }
  for (const turn of serverTurns) {
    for (const m of turn.inbox ?? []) {
      if (m.client_request_id) confirmedReqIds.add(m.client_request_id)
    }
  }
  return optimistic.filter((o) => !confirmedReqIds.has(o.clientRequestId))
}

// sanitizeClientQuote：引用回复清洗（截断至 280 字，过滤内部提示与凭据命令，R-905 §4）。
const QUOTE_MAX = 280
export function sanitizeClientQuote(q: QuoteRef | null | undefined): QuoteRef | null {
  if (!q) return null
  const lines = q.preview
    .replace(/\r\n/g, '\n')
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l && !l.startsWith('[Kitestring]') && !l.includes('ks secret'))
  const merged = lines.join(' ').trim()
  if (!merged) return null
  const chars = [...merged]
  const preview = chars.length > QUOTE_MAX ? `${chars.slice(0, QUOTE_MAX).join('')}…` : merged
  const role = q.role === 'user' || q.role === 'assistant' ? q.role : ''
  return { id: q.id.trim(), role, preview }
}

// makeClientRequestId：生成单次发送意图的稳定请求标识。
export function makeClientRequestId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `web-${crypto.randomUUID()}`
  }
  return `web-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

// ---------- 本地浏览器持久化（按登录主体隔离，绝不跨账号泄露） ----------

const PRINCIPAL_PREFIX = 'ks.ws.v1.owner'

function safeStorage(): Storage | null {
  try {
    return window.localStorage
  } catch {
    return null
  }
}

export function readLastThread(scope: Scope, storage: Storage | null = safeStorage()): string | null {
  if (!storage) return null
  try {
    return storage.getItem(`${PRINCIPAL_PREFIX}.lastThread.${scopeKey(scope)}`) || null
  } catch {
    return null
  }
}

export function saveLastThread(scope: Scope, key: string, storage: Storage | null = safeStorage()): void {
  if (!storage || !key) return
  try {
    storage.setItem(`${PRINCIPAL_PREFIX}.lastThread.${scopeKey(scope)}`, key)
  } catch {
    // 忽略配额错误
  }
}

export type ThreadScrollMemory = {
  atBottom: boolean
  entryId?: string
  offsetTop?: number
  scrollTop: number
  savedAt: number
}

export function readThreadScroll(sessionKey: string, storage: Storage | null = safeStorage()): ThreadScrollMemory | null {
  if (!storage || !sessionKey) return null
  try {
    const raw = storage.getItem(`${PRINCIPAL_PREFIX}.scroll.${sessionKey}`)
    if (!raw) return null
    const parsed = JSON.parse(raw) as ThreadScrollMemory
    if (typeof parsed.scrollTop !== 'number') return null
    return parsed
  } catch {
    return null
  }
}

export function saveThreadScroll(sessionKey: string, mem: ThreadScrollMemory, storage: Storage | null = safeStorage()): void {
  if (!storage || !sessionKey) return
  try {
    storage.setItem(`${PRINCIPAL_PREFIX}.scroll.${sessionKey}`, JSON.stringify(mem))
  } catch {
    // 忽略配额错误
  }
}

export type WorkbenchReturnState = {
  q: string
  zoom: string
  showOlder: boolean
  tab: string
  scrollTop: number
  anchorKey?: string
  anchorOffset?: number
  savedAt: number
}

export function readWorkbenchReturnState(scope: Scope, storage: Storage | null = safeStorage()): WorkbenchReturnState | null {
  if (!storage) return null
  try {
    const raw = storage.getItem(`${PRINCIPAL_PREFIX}.wb.${scopeKey(scope)}`)
    if (!raw) return null
    const parsed = JSON.parse(raw) as WorkbenchReturnState
    if (typeof parsed.scrollTop !== 'number') return null
    return parsed
  } catch {
    return null
  }
}

export function saveWorkbenchReturnState(scope: Scope, state: WorkbenchReturnState, storage: Storage | null = safeStorage()): void {
  if (!storage) return
  try {
    storage.setItem(`${PRINCIPAL_PREFIX}.wb.${scopeKey(scope)}`, JSON.stringify(state))
  } catch {
    // 忽略配额错误
  }
}

export function clearWorkspaceBrowserState(storage: Storage | null = safeStorage()): void {
  if (!storage) return
  try {
    const keys: string[] = []
    for (let i = 0; i < storage.length; i++) {
      const k = storage.key(i)
      if (k && k.startsWith(PRINCIPAL_PREFIX)) keys.push(k)
    }
    for (const k of keys) storage.removeItem(k)
  } catch {
    // 忽略存储异常
  }
}

// ---------- 第二轮交互精修纯逻辑（R-905 §10）：图标语义、离线判定、输入区提示与真实耗时 ----------

export type DeliveryIconKind =
  | 'spinner'
  | 'clock'
  | 'check'
  | 'double_check'
  | 'unknown'
  | 'failed'
  | 'expired'
  | 'cancelled'
  | 'terminal'

export type DeliveryVisual = {
  icon: DeliveryIconKind
  stageKey: string
  tone: 'muted' | 'wait' | 'run' | 'danger'
  actionable: boolean
}

// resolveDeliveryVisual：严格遵循 §10 状态图标语义——
// 发送中短暂旋转、排队/暂存静态琥珀时钟、确认送入单勾、确认开始处理/已回复双勾、未知与失败单独表示。
export function resolveDeliveryVisual(
  d?: WebDelivery | null,
  optimistic?: OptimisticSend['state'],
  web?: boolean,
): DeliveryVisual {
  if (optimistic === 'sending') {
    return { icon: 'spinner', stageKey: 'sending', tone: 'muted', actionable: false }
  }
  if (optimistic === 'unknown') {
    return { icon: 'unknown', stageKey: 'timeout', tone: 'wait', actionable: true }
  }
  if (optimistic === 'failed') {
    return { icon: 'failed', stageKey: 'failed', tone: 'danger', actionable: true }
  }
  if (!d) {
    return web
      ? { icon: 'double_check', stageKey: 'replied', tone: 'muted', actionable: false }
      : { icon: 'terminal', stageKey: 'replied', tone: 'muted', actionable: false }
  }
  if (d.status === 'closed' || d.stage === 'cancelled') {
    return { icon: 'cancelled', stageKey: 'cancelled', tone: 'muted', actionable: false }
  }
  if (d.stage === 'failed') {
    return { icon: 'failed', stageKey: 'failed', tone: 'danger', actionable: true }
  }
  if (d.stage === 'timeout') {
    return { icon: 'unknown', stageKey: 'timeout', tone: 'wait', actionable: true }
  }
  if (d.stage === 'expired') {
    return { icon: 'expired', stageKey: 'expired', tone: 'wait', actionable: true }
  }
  if (d.status === 'woke' || d.stage === 'processing') {
    return { icon: 'double_check', stageKey: 'processing', tone: 'run', actionable: false }
  }
  if (d.status === 'delivered') {
    // 未匹配到新轮次的独立已送达（stage === 'claimed'）只给单勾，匹配到轮次并完成给双勾
    if (d.stage === 'claimed' || d.stage === 'dispatched') {
      return { icon: 'check', stageKey: d.stage, tone: 'muted', actionable: false }
    }
    return { icon: 'double_check', stageKey: 'replied', tone: 'muted', actionable: false }
  }
  if (d.stage === 'dispatched' || d.stage === 'claimed') {
    return {
      icon: 'check',
      stageKey: d.stage,
      tone: d.status === 'offline' ? 'wait' : 'muted',
      actionable: false,
    }
  }
  return {
    icon: 'clock',
    stageKey: 'saved',
    tone: 'wait',
    actionable: !!d.command,
  }
}

// isDeviceOfflineCap：统一判断当前会话是否处于「设备离线/失联」态（而非会话主动下线或停下）。
export function isDeviceOfflineCap(
  s: Pick<Session, 'delivery_cap' | 'state' | 'offline_at' | 'stopped_at' | 'retired_at'>,
): boolean {
  if (s.state === 'ended' || s.retired_at || s.offline_at || s.stopped_at) return false
  return s.state === 'lost' || s.delivery_cap?.mode === 'offline_queue'
}

// composerShowsCapNotice：常态立即送达（acp_immediate / rex_queue / standby_wake）不占输入区额外行；
// 仅在改变投递预期时（设备离线、未待命、运行中排队、压缩暂缓、只读）展示清晰提示（R-905 §10）。
export function composerShowsCapNotice(cap?: DeliveryCap | null): boolean {
  if (!cap) return false
  if (!cap.can_send) return true
  if (cap.can_wake_now && (cap.mode === 'acp_immediate' || cap.mode === 'rex_queue' || cap.mode === 'standby_wake')) {
    return false
  }
  return true
}

// formatRealTurnDuration：仅在真实起止时间有效且 >= 1 秒时输出英文单位短格式（如 38s、12m、1h 5m），
// 不加中文前缀，未知或无效时返回空串隐藏（R-905 §10，仅用于会话过程条，不改其他界面时间格式）。
export function formatRealTurnDuration(start?: string | null, end?: string | null): string {
  if (!start || !end) return ''
  const ms = Date.parse(end) - Date.parse(start)
  if (!Number.isFinite(ms) || ms < 1000) return ''
  const sec = Math.round(ms / 1000)
  if (sec < 60) return `${sec}s`
  const min = Math.floor(sec / 60)
  const remSec = sec % 60
  if (min < 60) {
    return remSec > 0 && min < 5 ? `${min}m ${remSec}s` : `${min}m`
  }
  const hr = Math.floor(min / 60)
  const remMin = min % 60
  return remMin > 0 ? `${hr}h ${remMin}m` : `${hr}h`
}

// ---------- 第三轮视觉减法纯逻辑（R-905 §11.2）：连续用户消息分组 ----------

export const CONSECUTIVE_GROUP_MS = 5 * 60 * 1000

export type UserGroupPos = 'single' | 'first' | 'middle' | 'last'

export type UserGroupMeta = {
  pos: UserGroupPos
  showMeta: boolean
  tightTop: boolean
}

export type ConsecutiveUserEntry = {
  key: string
  source: 'web' | 'terminal'
  at: string
  delivery?: WebDelivery | null
  hasFiles?: boolean
  mutable?: boolean
  optimisticState?: OptimisticSend['state']
}

export type UserGroupSegment =
  | { kind: 'user'; entry: ConsecutiveUserEntry }
  | { kind: 'break' }

// isUserMessageMergeable：待送、失败、未知、取消、超时、可变更排队与带附件的消息绝不合并（R-905 §11.2）。
export function isUserMessageMergeable(entry: ConsecutiveUserEntry): boolean {
  if (entry.hasFiles) return false
  if (entry.mutable) return false
  if (entry.optimisticState) return false
  const ms = Date.parse(entry.at)
  if (!Number.isFinite(ms)) return false
  const d = entry.delivery
  if (d) {
    if (d.mutable || d.command) return false
    if (d.status === 'queued' || d.status === 'offline' || d.status === 'closed') return false
    const vis = resolveDeliveryVisual(d, undefined, entry.source === 'web')
    if (vis.actionable) return false
    if (
      vis.icon === 'spinner' ||
      vis.icon === 'clock' ||
      vis.icon === 'unknown' ||
      vis.icon === 'failed' ||
      vis.icon === 'expired' ||
      vis.icon === 'cancelled'
    ) {
      return false
    }
  }
  return true
}

// computeUserGroupMap：同一来源、同一发送者、默认 5 分钟内无其他内容穿插的连续普通消息按组收紧，只在末尾显示普通时间。
export function computeUserGroupMap(
  segments: readonly UserGroupSegment[],
  windowMs: number = CONSECUTIVE_GROUP_MS,
): Map<string, UserGroupMeta> {
  const out = new Map<string, UserGroupMeta>()
  let run: { key: string; source: 'web' | 'terminal'; ms: number }[] = []

  const flush = () => {
    if (!run.length) return
    if (run.length === 1) {
      out.set(run[0].key, { pos: 'single', showMeta: true, tightTop: false })
    } else {
      run.forEach((item, idx) => {
        const pos: UserGroupPos = idx === 0 ? 'first' : idx === run.length - 1 ? 'last' : 'middle'
        out.set(item.key, {
          pos,
          showMeta: idx === run.length - 1,
          tightTop: idx > 0,
        })
      })
    }
    run = []
  }

  for (const seg of segments) {
    if (seg.kind === 'break') {
      flush()
      continue
    }
    const { entry } = seg
    if (!isUserMessageMergeable(entry)) {
      flush()
      out.set(entry.key, { pos: 'single', showMeta: true, tightTop: false })
      continue
    }
    const ms = Date.parse(entry.at)
    const prev = run[run.length - 1]
    if (prev && prev.source === entry.source && Math.abs(ms - prev.ms) <= windowMs) {
      run.push({ key: entry.key, source: entry.source, ms })
    } else {
      flush()
      run.push({ key: entry.key, source: entry.source, ms })
    }
  }
  flush()
  return out
}
