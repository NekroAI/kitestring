// 详情页的网址与返回（R-510）。详情（需求、会话、计划、审批、决策）都用网址参数打开：?r=、?s=、?plan=、?a=、?d=，
// 外加 bk（「‹ 返回 R-x」要回去的那一件）、q / qp（逐条确认草稿的队列）和 pe（计划详情上开着的编辑页）。任何页面都能打开，链接可分享。
// 桌面是右侧抽屉；手机上是一层全屏页面，「‹」和浏览器返回键都回到打开前的样子。这里只放纯函数，hook 见 app/nav.ts。

export const PANEL_KEYS = ['s', 'r', 'plan', 'a', 'd', 'q', 'qp', 'bk', 'pe'] as const

// 打开详情的参数（不含 bk / q / qp 这类附属参数）
const OPEN_KEYS = ['s', 'r', 'plan', 'a', 'd'] as const

// hasPanel：网址里有没有打开着的详情
export function hasPanel(search: string): boolean {
  const p = new URLSearchParams(search)
  return OPEN_KEYS.some((k) => p.has(k))
}

// stripPanel：去掉详情参数，页面自己的参数（筛选等）留着。返回带「?」的查询串，没有参数时为空串
export function stripPanel(search: string): string {
  const p = new URLSearchParams(search)
  for (const k of PANEL_KEYS) p.delete(k)
  const s = p.toString()
  return s ? `?${s}` : ''
}

export type Loc = { pathname: string; search: string }

// closeMode：关掉详情时怎么改网址。
// - 桌面（抽屉）：照旧新加一条去掉详情参数的记录（push）。
// - 手机（全屏页）：上一条记录是同一个页面时退回去（pop）——打开详情时加了一条记录，退回去就回到打开前，
//   浏览器的前进 / 后退也和「‹」一致；从别的地方直接进来（分享的链接、推送、刷新后记录丢了）时，
//   原地去掉详情参数（replace），不新加记录，免得浏览器返回又把详情打开。
export function closeMode(cur: Loc, prev: Loc | undefined, mobile: boolean): 'push' | 'pop' | 'replace' {
  if (!mobile) return 'push'
  if (prev && prev.pathname === cur.pathname) return 'pop'
  return 'replace'
}

// 记下本标签页每条历史记录（按 react-router 写在 history.state 里的序号 idx）对应的网址，关详情时判断上一条是什么。
// 只存在内存里：刷新后记录清空，按「直接进来」处理。
export class HistoryLog {
  private m = new Map<number, Loc>()
  record(idx: number | null | undefined, loc: Loc) {
    if (idx == null || idx < 0) return
    this.m.set(idx, loc)
  }
  prev(idx: number | null | undefined): Loc | undefined {
    if (idx == null || idx <= 0) return undefined
    return this.m.get(idx - 1)
  }
}
