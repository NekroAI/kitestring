// 手机底部导航的历史栈（R-532）：底部导航各页是平级的，像原生 app 的标签栏——切换不新加历史记录，
// 历史里只有当前这一格的首页和从它打开的页面（详情、二级页、筛选）。左滑 / 返回只在这一格里后退，到底不会退到上一个导航页。
// 做法照搬 nekro-nxt apps/web/src/app/shell/tab-history.ts（同为 AGPL-3.0，NekroAI）：每条历史记录记下它在哪一格、离这一格的
// 起点几步（Level，存在这条记录的 history.state 里，刷新、后退回来还在）；切换时先退回这一格的起点，再把起点换成新的一格。
// 这里只放纯函数，接线在 app/tabHistory.ts。

export type Level = { tab: string; depth: number }

// 底部导航常驻的四格；其余范围内页面（资源库、用量、设置）和全局页面（凭据、设置、工作空间）都归「更多」
const TABS = ['', 'requirements', 'comms', 'shares']

// tabOf：网址属于底部导航的哪一格。范围前缀（/all、/proj/:id、/w/:id）去掉后看第一段
export function tabOf(pathname: string): string {
  const segs = pathname.split('/').filter(Boolean)
  if (!segs.length) return ''
  let rest: string[]
  if (segs[0] === 'all') rest = segs.slice(1)
  else if (segs[0] === 'proj' || segs[0] === 'w') rest = segs.slice(2)
  else return 'more'
  const first = rest[0] ?? ''
  return TABS.includes(first) ? first : 'more'
}

// nextLevel：这条记录在它那一格里的位置。
// - 后退 / 前进回来：用记录里存着的；
// - 底部导航切过来的：这一格的起点；
// - 在同一格里打开的（push）：比上一条深一步；同一格里改网址（replace，如筛选、重定向）：位置不变；
// - 其余（换了一格的链接、推送、直接打开）：起点。
export function nextLevel(o: { type: 'POP' | 'PUSH' | 'REPLACE'; stored?: Level; switching: boolean; prev?: Level; tab: string }): Level {
  if (o.type === 'POP' && o.stored) return o.stored
  if (o.switching && o.type !== 'POP') return { tab: o.tab, depth: 0 }
  if (o.type === 'PUSH' && o.prev?.tab === o.tab) return { tab: o.tab, depth: o.prev.depth + 1 }
  if (o.type === 'REPLACE' && o.prev?.tab === o.tab) return o.prev
  return { tab: o.tab, depth: 0 }
}

// switchPlan：点底部导航的某一格时怎么改历史。
// back：先退几步回到这一格的起点（历史里确实有这么多条时才退）；then：退完之后 replace 成新的一格，same 时只退不换（点自己这一格 = 回到它的首页）。
export function switchPlan(cur: Level | undefined, index: number | undefined, target: string): { back: number; then: 'replace' | 'none' } {
  const depth = cur?.depth ?? 0
  const back = depth > 0 && index !== undefined && index >= depth ? depth : 0
  if (back && cur?.tab === target) return { back, then: 'none' }
  return { back, then: 'replace' }
}

// parseLevel：从 history.state 里取出存着的 Level（格式不对就当没有）
export const LEVEL_KEY = 'ksLevel'
export function parseLevel(state: unknown): Level | undefined {
  if (typeof state !== 'object' || state === null || !(LEVEL_KEY in state)) return undefined
  const v = (state as Record<string, unknown>)[LEVEL_KEY]
  if (typeof v !== 'object' || v === null) return undefined
  const { tab, depth } = v as Record<string, unknown>
  return typeof tab === 'string' && typeof depth === 'number' ? { tab, depth } : undefined
}
