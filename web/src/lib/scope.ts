// 当前范围（R-510）：面板围绕「范围」运转——全部 / 单个项目 / 工作空间。范围写在网址前缀里，只对当前标签页生效：
//   全部       /all/…
//   单个项目   /proj/<项目 ID>/…（/p/ 已被原型沙箱占用）
//   工作空间   /w/<工作空间 ID>/…
// 前缀后面是范围内的页面：工作台（空）、需求、通讯、资源库、分享、用量、设置（项目设置 / 工作空间设置）。
// 凭据、设备、全局设置、工作空间管理不带前缀。这里只放纯函数，网页上的 context 见 app/scope.tsx。

export type Scope = { kind: 'all' } | { kind: 'project'; id: string } | { kind: 'workspace'; id: string }

export const ALL: Scope = { kind: 'all' }

// 范围内的页面（第一段）。settings 只在单项目 / 工作空间范围里有：全部范围下落到工作台。
export const SECTIONS = ['', 'requirements', 'comms', 'assets', 'shares', 'usage', 'settings'] as const
export type Section = (typeof SECTIONS)[number]

const isSection = (s: string): s is Section => (SECTIONS as readonly string[]).includes(s)

export function sameScope(a: Scope, b: Scope): boolean {
  if (a.kind !== b.kind) return false
  return a.kind === 'all' || a.id === (b as { id: string }).id
}

export function scopePrefix(s: Scope): string {
  if (s.kind === 'project') return `/proj/${encodeURIComponent(s.id)}`
  if (s.kind === 'workspace') return `/w/${encodeURIComponent(s.id)}`
  return '/all'
}

// scopedPath：范围 + 页面（可带子路径，如 shares/new）+ 查询串。工作台写成前缀本身加「/」。
export function scopedPath(s: Scope, page = '', search = ''): string {
  const p = page.replace(/^\/+/, '')
  const q = !search ? '' : search.startsWith('?') ? search : `?${search}`
  return `${scopePrefix(s)}/${p}${q}`
}

// parseScope：从路径取出范围和余下的部分（rest 以「/」开头或为空）。不是范围路径时返回 null。
export function parseScope(pathname: string): { scope: Scope; rest: string } | null {
  const m = /^\/(all|proj|w)(?:\/([^/]*))?(\/.*)?$/.exec(pathname)
  if (!m) return null
  if (m[1] === 'all') {
    // /all/<页面>…：第二段是页面
    const rest = (m[2] !== undefined ? `/${m[2]}` : '') + (m[3] ?? '')
    return { scope: ALL, rest: rest === '/' ? '' : rest }
  }
  if (!m[2]) return null
  let id: string
  try {
    id = decodeURIComponent(m[2])
  } catch {
    return null
  }
  const rest = m[3] ?? ''
  return { scope: { kind: m[1] === 'proj' ? 'project' : 'workspace', id }, rest: rest === '/' ? '' : rest }
}

// sectionOf：余下部分的第一段，认不出时为工作台。
export function sectionOf(rest: string): Section {
  const first = rest.replace(/^\/+/, '').split('/')[0] ?? ''
  return isSection(first) ? first : ''
}

// 存储用的键：all、p:<ID>、w:<ID>
export function scopeKey(s: Scope): string {
  return s.kind === 'all' ? 'all' : `${s.kind === 'project' ? 'p' : 'w'}:${s.id}`
}

export function parseScopeKey(k: string | null | undefined): Scope | null {
  if (!k) return null
  if (k === 'all') return ALL
  const m = /^([pw]):(.+)$/.exec(k)
  if (!m) return null
  return m[1] === 'p' ? { kind: 'project', id: m[2] } : { kind: 'workspace', id: m[2] }
}

// entryScope：打开「/」时进哪个范围——本标签页记过的 → 浏览器里最后关闭的标签页的 → 全部。
export function entryScope(tab: string | null | undefined, lastClosed: string | null | undefined): Scope {
  return parseScopeKey(tab) ?? parseScopeKey(lastClosed) ?? ALL
}

// 抽屉参数：抽屉不受范围限制，换范围时带着走。
const DRAWER_KEYS = ['s', 'r', 'plan', 'a', 'd', 'bk', 'q', 'qp']

function keepDrawers(search: string): string {
  const from = new URLSearchParams(search)
  const out = new URLSearchParams()
  for (const k of DRAWER_KEYS) {
    const v = from.get(k)
    if (v !== null) out.set(k, v)
  }
  const s = out.toString()
  return s ? `?${s}` : ''
}

// switchScopePath：在当前页面换范围。页面保留（分享详情等子页回到列表）；目标范围没有的页面（全部范围的设置）回工作台；
// 页面自己的查询参数（筛选等）丢掉，抽屉参数保留。
export function switchScopePath(pathname: string, search: string, to: Scope): string {
  const cur = parseScope(pathname)
  let sec: Section = cur ? sectionOf(cur.rest) : ''
  if (sec === 'settings' && to.kind === 'all') sec = ''
  return scopedPath(to, sec, keepDrawers(search))
}

// inScope：项目是否在范围里。工作空间按成员表判断（members 为 undefined 表示还没取到，先全放行）。
export function inScope(s: Scope, projectId: string | null | undefined, members?: readonly string[]): boolean {
  if (s.kind === 'all') return true
  if (!projectId) return false
  if (s.kind === 'project') return s.id === projectId
  return !members || members.includes(projectId)
}

// ---------- 旧链接 ----------

// legacyTarget：旧网址（推送、团队消息、证据里散落的 /projects/:id、/requirements?r=、/comms?project= 等）对应的新网址。
// fallback 是没写项目时落到的范围（打开「/」时的范围）。返回 null 表示不是旧网址（已是新网址或全局页面）。
export function legacyTarget(pathname: string, search: string, fallback: Scope): string | null {
  const path = pathname.replace(/\/+$/, '') || '/'
  const q = new URLSearchParams(search)
  const qs = (p: URLSearchParams) => {
    const s = p.toString()
    return s ? `?${s}` : ''
  }
  const take = (key: string): Scope | null => {
    const v = q.get(key)
    q.delete(key)
    return v ? { kind: 'project', id: v } : null
  }

  if (path === '/') return scopedPath(fallback, '', qs(q))
  // 旧的会话 / 决策页早已并进工作台
  if (path === '/sessions' || path === '/decisions') return scopedPath(fallback, '', qs(q))

  // 项目页去掉：列表回到全部范围，单个项目进它的工作台
  if (path === '/projects') return scopedPath(ALL, '', qs(q))
  const pm = /^\/projects\/([^/]+)(\/.*)?$/.exec(path)
  if (pm) {
    let id = pm[1]
    try {
      id = decodeURIComponent(id)
    } catch {
      /* 保持原样 */
    }
    return scopedPath({ kind: 'project', id }, '', qs(q))
  }

  // 通讯：?project= 变成范围
  if (path === '/comms') {
    const s = take('project') ?? fallback
    return scopedPath(s, 'comms', qs(q))
  }
  // 资源库：?p= 是项目
  if (path === '/assets') {
    const s = take('p') ?? fallback
    return scopedPath(s, 'assets', qs(q))
  }
  // 需求、用量：可带 ?project=（以前的页内筛选没进网址，留着兼容手写链接）
  if (path === '/requirements' || path === '/usage') {
    const s = take('project') ?? fallback
    return scopedPath(s, path.slice(1), qs(q))
  }
  // 分享：列表、新建、详情、编辑
  if (path === '/shares' || path.startsWith('/shares/')) return scopedPath(fallback, path.slice(1), qs(q))

  return null
}

// ---------- 最近活跃的项目 ----------

export type ProjectLite = { id: string; name: string; hidden?: boolean; last_active_at?: string | null; created_at?: string }

// recentProjects：范围切换器里的「最近活跃」——置顶的在前（按置顶顺序），其余按后端算的最近活跃时间（ListProjects 的 last_active_at），
// 隐藏的项目不列（当前范围的项目除外）。
export function recentProjects<P extends ProjectLite>(list: readonly P[], pins: readonly string[], n = 5, current?: string): P[] {
  const visible = list.filter((p) => !p.hidden || p.id === current)
  const pinned = pins.map((id) => visible.find((p) => p.id === id)).filter((p): p is P => !!p)
  const rest = visible
    .filter((p) => !pins.includes(p.id))
    .sort((a, b) => (b.last_active_at ?? b.created_at ?? '').localeCompare(a.last_active_at ?? a.created_at ?? '') || a.name.localeCompare(b.name))
  return [...pinned, ...rest].slice(0, Math.max(n, pinned.length))
}

// searchProjects：「查看全部项目」里的搜索，名称或远程地址包含关键词（不分大小写）；隐藏的排在后面。
export function searchProjects<P extends ProjectLite & { remote?: string }>(list: readonly P[], q: string): P[] {
  const k = q.trim().toLowerCase()
  const hit = list.filter((p) => !k || p.name.toLowerCase().includes(k) || (p.remote ?? '').toLowerCase().includes(k))
  return [...hit].sort((a, b) => Number(!!a.hidden) - Number(!!b.hidden) || (b.last_active_at ?? '').localeCompare(a.last_active_at ?? '') || a.name.localeCompare(b.name))
}

// countByProject：待处理条目按项目计数（侧栏角标、范围切换器）。
export function countByProject(items: readonly { projectId: string }[]): Map<string, number> {
  const m = new Map<string, number>()
  for (const x of items) if (x.projectId) m.set(x.projectId, (m.get(x.projectId) ?? 0) + 1)
  return m
}

// outsideCount：当前范围以外的待处理数（侧栏「其他范围还有 N 项待处理」）。
export function outsideCount(items: readonly { projectId: string }[], s: Scope, members?: readonly string[]): number {
  if (s.kind === 'all') return 0
  return items.filter((x) => !inScope(s, x.projectId, members)).length
}

// ---------- 写操作落到哪个项目 ----------

// writeDefault：新建需求、建分享这类写操作默认落到哪个项目（R-510）。单项目范围就是它；
// 全部 / 工作空间范围用上次用的，但上次用的必须在候选里（工作空间只含其中的项目，隐藏的项目不算），不在就不预选、要你明确选。
export function writeDefault(s: Scope, candidates: readonly string[], last: string | null | undefined): string | undefined {
  if (s.kind === 'project') return s.id
  return last && candidates.includes(last) ? last : undefined
}
