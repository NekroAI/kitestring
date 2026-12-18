// 侧栏折叠按宽度档记住（R-520）。
// 桌面外壳（≥ 768px）分两档：平板档 768～1179 默认折叠、宽屏档 ≥ 1180 默认展开。
// 手动切换后只记当前这一档（同一台电脑把窗口拉窄、拉宽时各用各的习惯）；没记过就按这一档的默认值。
// 存储读写都可能抛错（隐私模式、禁用站点数据），一律包 try/catch：读不到就按默认，写不进就只在内存里。

export type SideTier = 'tablet' | 'wide'
export type SideContext = 'default' | 'workspace'

export const WIDE_MIN = 1180

export const tierOf = (width: number): SideTier => (width >= WIDE_MIN ? 'wide' : 'tablet')

export const sidebarKey = (tier: SideTier) => `ks.sidebar.collapsed.${tier}`

// 会话工作区全局导航独立偏好（R-905 §11.2）：初次默认 68px 图标模式，读写与其他页面完全隔离。
export const workspaceSidebarKey = (tier: SideTier) => `ks.sidebar.workspace.collapsed.${tier}`

// R-520 之前只有一个键，那时只有 ≥ 1024 才有侧栏：旧值只沿用到宽屏档
export const LEGACY_KEY = 'ks.sidebar.collapsed'

type Store = Pick<Storage, 'getItem' | 'setItem'>

function parse(v: string | null): boolean | null {
  if (v === 'true') return true
  if (v === 'false') return false
  return null
}

// readCollapsed：这一档是否折叠。记过的值 > 旧键（只宽屏档） > 默认（平板折叠、宽屏展开）。
export function readCollapsed(tier: SideTier, store: Store | null | undefined): boolean {
  try {
    const v = parse(store?.getItem(sidebarKey(tier)) ?? null)
    if (v !== null) return v
    if (tier === 'wide') {
      const old = parse(store?.getItem(LEGACY_KEY) ?? null)
      if (old !== null) return old
    }
  } catch {
    /* 读不到按默认 */
  }
  return tier === 'tablet'
}

export function writeCollapsed(tier: SideTier, v: boolean, store: Store | null | undefined) {
  try {
    store?.setItem(sidebarKey(tier), JSON.stringify(v))
  } catch {
    /* 写不进就只在内存里 */
  }
}

export function readSidebarCollapsed(tier: SideTier, context: SideContext, store: Store | null | undefined): boolean {
  if (context === 'workspace') {
    try {
      const v = parse(store?.getItem(workspaceSidebarKey(tier)) ?? null)
      if (v !== null) return v
    } catch {
      /* 读不到按工作区默认收窄 */
    }
    return true
  }
  return readCollapsed(tier, store)
}

export function writeSidebarCollapsed(tier: SideTier, context: SideContext, v: boolean, store: Store | null | undefined) {
  if (context === 'workspace') {
    try {
      store?.setItem(workspaceSidebarKey(tier), JSON.stringify(v))
    } catch {
      /* 写不进就只在内存里 */
    }
    return
  }
  writeCollapsed(tier, v, store)
}
