// 工作台「需求进展」（R-482，D-6626 做法 A）：按项目数流转中的需求——进行中、待开始、受阻、待验收各几条，
// 展开列出每条。口径与需求页相同：同一份需求列表，只按状态数，撤销期里按操作后的状态算（lib/pending 的 shownStatus）。
// 这里只做纯计算，便于单测；界面见 app/progress.tsx。

export type ProgStatus = 'in_progress' | 'ready' | 'blocked' | 'review'

// 面板上状态的先后：数字一行与色条都按这个顺序（效果图定稿）
export const progOrder: ProgStatus[] = ['in_progress', 'ready', 'blocked', 'review']

export type ProgReq = {
  code: string
  title: string
  status: string
  priority: string
  updated_at: string
  project_id?: string
  project_name?: string
}

export type ProgProject<R extends ProgReq = ProgReq> = {
  key: string // 项目 ID；没有项目的需求归 'none'
  name: string
  counts: Record<ProgStatus, number>
  total: number
  lists: Record<ProgStatus, R[]>
}

const prio: Record<string, number> = { P0: 0, P1: 1, P2: 2, P3: 3 }
const isProg = (s: string): s is ProgStatus => (progOrder as string[]).includes(s)

// progressByProject：since 是每条需求进入当前状态的时间（需求池接口给的），没有时按最后更新时间。
// 列表排序：待开始与需求页一致（优先级、再最近更新）；其余按进入当前状态的先后，放得最久的在前，容易看出谁拖着。
// 项目按流转中条数从多到少，条数相同按名称，数字小幅变动时行不乱跳。
export function progressByProject<R extends ProgReq>(reqs: R[], since: (code: string) => string | undefined = () => undefined): ProgProject<R>[] {
  const map = new Map<string, ProgProject<R>>()
  for (const r of reqs) {
    if (!isProg(r.status)) continue
    const key = r.project_id || 'none'
    let p = map.get(key)
    if (!p) {
      p = { key, name: r.project_name || '', counts: { in_progress: 0, ready: 0, blocked: 0, review: 0 }, total: 0, lists: { in_progress: [], ready: [], blocked: [], review: [] } }
      map.set(key, p)
    }
    if (!p.name && r.project_name) p.name = r.project_name
    p.counts[r.status]++
    p.total++
    p.lists[r.status].push(r)
  }
  const at = (r: R) => since(r.code) || r.updated_at
  for (const p of map.values()) {
    p.lists.ready.sort((a, b) => (prio[a.priority] ?? 9) - (prio[b.priority] ?? 9) || b.updated_at.localeCompare(a.updated_at))
    for (const s of ['in_progress', 'blocked', 'review'] as const) p.lists[s].sort((a, b) => at(a).localeCompare(at(b)) || a.code.localeCompare(b.code))
  }
  return [...map.values()].sort((a, b) => b.total - a.total || Number(a.key === 'none') - Number(b.key === 'none') || a.name.localeCompare(b.name))
}

// defaultOpen：没记过展开状态时，项目不多（≤ 2 个）全部展开；多了只展开有进行中或受阻的。
export function defaultOpen(projects: ProgProject[], key: string) {
  const p = projects.find((x) => x.key === key)
  if (!p) return false
  if (projects.length <= 2) return true
  return p.counts.in_progress + p.counts.blocked > 0
}

// roundDur：时长只取最大单位（「2 分钟」「3 小时」「2 天」），窄栏里放得下；不足 1 分钟算 1 分钟。
export function roundDur(ms: number): { unit: 'm' | 'h' | 'd'; n: number } {
  const m = Math.max(1, Math.floor(Math.max(0, ms) / 60000))
  if (m < 60) return { unit: 'm', n: m }
  const h = Math.floor(m / 60)
  if (h < 48) return { unit: 'h', n: h }
  return { unit: 'd', n: Math.floor(h / 24) }
}
