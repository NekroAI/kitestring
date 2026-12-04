// 通讯页「连接」页签（R-507）的纯逻辑：级别颜色深浅与显示、分流规则的顺序与覆盖、事件筛选参数。
// 与 Hub 的 matchHookRule 一致（internal/hub/hooks_rules.go）：按顺序命中第一条；含唤醒的规则未批准视为不存在；
// 级别由申请方在事件类型里按从高到低声明，留空时用默认三档。界面文字由调用方按 zh.ts 拼。

export const DEFAULT_LEVELS = ['严重', '警告', '提示']

export type TypeLike = { name: string; levels?: string[] | null }
export type RuleLike = {
  event_type: string
  level?: string
  level_gte?: boolean
  actions: string[] | null
  has_wake?: boolean
  approval_state?: string
}
export type HookAction = 'archive' | 'wake_pm' | 'wake_aide' | 'wake_wait'
export const ACTIONS: HookAction[] = ['archive', 'wake_pm', 'wake_aide', 'wake_wait']

// effectiveLevels：类型声明的级别（从高到低），未声明时用默认三档
export const effectiveLevels = (t?: TypeLike | null): string[] => (t?.levels?.length ? t.levels : DEFAULT_LEVELS)

// levelTier：按序号取颜色深浅。0 最深（最高级），3 最浅（最低级）；只有一级时取中间档。
export type LevelTier = 0 | 1 | 2 | 3
export function levelTier(index: number, count: number): LevelTier {
  if (count <= 1 || index < 0) return 1
  if (index === 0) return 0
  if (index >= count - 1) return 3
  return index / (count - 1) <= 0.5 ? 1 : 2
}

const anyLevel = (l?: string) => !l || l === '*'

// ruleLevel：规则的级别写法——全部 / 某级 / 某级及以上
export type RuleLevel = { kind: 'all' } | { kind: 'one'; level: string } | { kind: 'gte'; level: string }
export function ruleLevel(r: Pick<RuleLike, 'level' | 'level_gte'>): RuleLevel {
  if (anyLevel(r.level)) return { kind: 'all' }
  return r.level_gte ? { kind: 'gte', level: r.level! } : { kind: 'one', level: r.level! }
}

export const hasWake = (actions: readonly string[] | null | undefined) => (actions ?? []).some((a) => a.startsWith('wake'))

// ruleEffective：只存档规则总是生效；含唤醒的规则批准后才生效
export const ruleEffective = (r: RuleLike) => !(r.has_wake ?? hasWake(r.actions)) || r.approval_state === 'approved'

// levelsHit：规则在某个类型下命中的级别集合
function levelsHit(r: RuleLike, levels: string[]): Set<string> {
  if (anyLevel(r.level)) return new Set(levels)
  if (!r.level_gte) return new Set(levels.includes(r.level!) ? [r.level!] : [])
  const i = levels.indexOf(r.level!)
  return new Set(i < 0 ? [] : levels.slice(0, i + 1))
}

const typeOf = (types: TypeLike[], name: string) => types.find((t) => t.name === name)

// ruleMatches：规则是否命中一条事件（不看是否生效）
export function ruleMatches(r: RuleLike, ev: { event_type: string; level: string }, types: TypeLike[]): boolean {
  if (r.event_type !== '*' && r.event_type !== ev.event_type) return false
  const t = typeOf(types, ev.event_type)
  if (!t) return false
  return levelsHit(r, effectiveLevels(t)).has(ev.level)
}

// firstMatch：按顺序命中的第一条生效规则的下标，都不命中返回 -1（走「其余事件：只存档」）
export function firstMatch(rules: RuleLike[], ev: { event_type: string; level: string }, types: TypeLike[]): number {
  return rules.findIndex((r) => ruleEffective(r) && ruleMatches(r, ev, types))
}

// shadowedBy：第 i 条规则命中的事件都已被前面某条生效规则拿走时，返回那条的下标（这条永远不会命中），否则 -1
export function shadowedBy(rules: RuleLike[], i: number, types: TypeLike[]): number {
  const r = rules[i]
  const scope = r.event_type === '*' ? types : types.filter((t) => t.name === r.event_type)
  if (!scope.length) return -1
  for (let j = 0; j < i; j++) {
    const a = rules[j]
    if (!ruleEffective(a)) continue
    const covers = scope.every((t) => {
      const mine = levelsHit(r, effectiveLevels(t))
      if (!mine.size) return true
      if (a.event_type !== '*' && a.event_type !== t.name) return false
      const theirs = levelsHit(a, effectiveLevels(t))
      return [...mine].every((l) => theirs.has(l))
    })
    if (covers) return j
  }
  return -1
}

// sortRules：按匹配顺序排列
export const sortRules = <T extends { sort_order: number }>(rules: T[] | null | undefined): T[] => [...(rules ?? [])].sort((a, b) => a.sort_order - b.sort_order)

// moveRule：把第 i 条上移（-1）或下移（+1），越界不动
export function moveRule<T>(list: T[], i: number, d: -1 | 1): T[] {
  const j = i + d
  if (i < 0 || i >= list.length || j < 0 || j >= list.length) return list
  const next = [...list]
  ;[next[i], next[j]] = [next[j], next[i]]
  return next
}

// toggleAction：只存档与唤醒互斥；唤醒可多选，全部取消时回到只存档
export function toggleAction(actions: readonly string[] | null | undefined, a: HookAction): HookAction[] {
  const cur = (actions ?? []).filter((x): x is HookAction => (ACTIONS as string[]).includes(x))
  if (a === 'archive') return ['archive']
  const wakes: HookAction[] = cur.filter((x) => x !== 'archive')
  const next = wakes.includes(a) ? wakes.filter((x) => x !== a) : [...wakes, a]
  return next.length ? ACTIONS.filter((x) => next.includes(x)) : ['archive']
}

export type RuleIn = { event_type: string; level: string; level_gte: boolean; actions: string[] }
export const toRuleIn = (r: RuleLike): RuleIn => ({
  event_type: r.event_type || '*',
  level: anyLevel(r.level) ? '' : r.level!,
  level_gte: !anyLevel(r.level) && !!r.level_gte,
  actions: (r.actions ?? []).length ? [...r.actions!] : ['archive'],
})
const ruleKey = (r: RuleIn) => `${r.event_type}\0${r.level}\0${r.level_gte}\0${[...r.actions].sort().join(',')}`
export const sameRules = (a: RuleLike[], b: RuleLike[]) => a.length === b.length && a.every((r, i) => ruleKey(toRuleIn(r)) === ruleKey(toRuleIn(b[i])))

// draftNotes：编辑态里每条规则保存后的审批去向，与 Hub PUT /api/hooks/{id}/rules 一致（internal/hub/hooks.go hookRuleSig）：
// 和原有某条规则一模一样（不看位置，同样的规则按先后一一对应）的沿用原状态——待批准仍待批准（keep-pending）、被拒仍不生效（keep-rejected）、
// 已批准照旧（''）；新增或改过的含唤醒规则由你保存，直接生效（apply）；只存档规则总是 ''。
export type DraftNote = '' | 'apply' | 'keep-pending' | 'keep-rejected'
export function draftNotes(drafts: RuleLike[], existing: RuleLike[]): DraftNote[] {
  const pool = new Map<string, RuleLike[]>()
  for (const r of existing) {
    const k = ruleKey(toRuleIn(r))
    pool.set(k, [...(pool.get(k) ?? []), r])
  }
  return drafts.map((d) => {
    const k = ruleKey(toRuleIn(d))
    const q = pool.get(k)
    const from = q?.shift()
    if (!hasWake(d.actions)) return ''
    if (!from) return 'apply'
    const st = from.approval_state || 'pending'
    return st === 'pending' ? 'keep-pending' : st === 'rejected' ? 'keep-rejected' : ''
  })
}

// urlPartial：地址只是相对路径（Hub 还没配访问地址），不能复制出去用，也不在前端自行补全
export const urlPartial = (h: { url?: string; url_complete?: boolean }) => !!h.url && !h.url_complete

// levelOptions：级别筛选的选项。每种声明列表各列一遍：除最低级外先列「某级及以上」，再列各级；同名去重，保持声明顺序。
export type LevelOption = { level: string; gte: boolean }
export function levelOptions(types: TypeLike[]): LevelOption[] {
  const out: LevelOption[] = []
  const seen = new Set<string>()
  const add = (o: LevelOption) => {
    const k = `${o.gte ? '+' : '='}${o.level}`
    if (seen.has(k)) return
    seen.add(k)
    out.push(o)
  }
  const lists = types.length ? types.map(effectiveLevels) : [DEFAULT_LEVELS]
  for (const ls of lists) ls.slice(0, -1).forEach((level) => add({ level, gte: true }))
  for (const ls of lists) ls.forEach((level) => add({ level, gte: false }))
  return out
}

// 事件筛选
export type EventStatus = 'new' | 'viewed' | 'ignored'
export const EVENT_STATUSES: EventStatus[] = ['new', 'viewed', 'ignored']
export type EventRange = 'h1' | 'today' | 'week' | 'month' | 'all'
export const EVENT_RANGES: EventRange[] = ['h1', 'today', 'week', 'month', 'all']

export function rangeSince(range: EventRange, now: number): string | undefined {
  if (range === 'all') return undefined
  if (range === 'today') {
    const d = new Date(now)
    d.setHours(0, 0, 0, 0)
    return d.toISOString()
  }
  const ms = { h1: 3600_000, week: 7 * 86400_000, month: 30 * 86400_000 }[range]
  return new Date(now - ms).toISOString()
}

export type EventFilter = {
  hookId?: string
  type?: string
  level?: LevelOption | null
  status?: EventStatus | ''
  range: EventRange
  q?: string
}

// eventQuery：筛选条件 → /api/hooks/events 的查询参数；空条件不传
export function eventQuery(f: EventFilter, now: number, scope: { project_id?: string; space_id?: string }, limit: number) {
  const q: Record<string, string | number | boolean> = { limit }
  if (scope.project_id) q.project_id = scope.project_id
  if (scope.space_id) q.space_id = scope.space_id
  if (f.hookId) q.hook_id = f.hookId
  if (f.type) q.type = f.type
  if (f.level) {
    q.level = f.level.level
    if (f.level.gte) q.level_gte = true
  }
  if (f.status) q.status = f.status
  const since = rangeSince(f.range, now)
  if (since) q.since = since
  const kw = f.q?.trim()
  if (kw) q.q = kw
  return q
}

// filterActive：除时间范围外有没有别的筛选（决定显示「清除筛选」与空状态的说法）
export const filterActive = (f: EventFilter, fixedHook = false) => !!((!fixedHook && f.hookId) || f.type || f.level || f.status || f.q?.trim())

// groupByProject：按项目分组，组内保持原顺序；组按首次出现的顺序
export function groupByProject<T extends { project_id: string; project_name?: string }>(list: T[]): { id: string; name: string; items: T[] }[] {
  const m = new Map<string, { id: string; name: string; items: T[] }>()
  for (const x of list) {
    const g = m.get(x.project_id) ?? { id: x.project_id, name: x.project_name || x.project_id, items: [] }
    g.items.push(x)
    m.set(x.project_id, g)
  }
  return [...m.values()]
}
