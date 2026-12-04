// 最近动态按栏高填满（R-187）的条数计算，抽成纯函数便于单测（R-562）。

// 一行的最小高度（单行条目约 29px）。量到的首行比这还矮时按它算：首行正在进场动画（高度从 0 长起）时量到的值不能用。
export const RECENT_ROW_MIN = 29
// 填满模式下一次查询的条数按这个粒度取整，栏高小幅变化只改显示条数、不换查询（R-562）
export const RECENT_QUERY_STEP = 20

// 列表区高度 ÷ 行高，至少 4 条
export function fitRows(boxHeight: number, rowHeight: number | undefined): number {
  const row = Math.max(RECENT_ROW_MIN, rowHeight || 0)
  return Math.max(4, Math.floor((boxHeight - 2) / row))
}

// 查询条数：填满模式固定多取（按 STEP 取整、至少 STEP 条），显示时再按算出的条数截取；
// 查询条件不随显示条数变，切换按钮是否出现也按查到的条数定，不会因显示条数来回变（R-562）。
export function recentQueryLimit(fill: boolean | undefined, fit: number, limit: number): number {
  if (!fill) return limit
  return Math.max(RECENT_QUERY_STEP, Math.ceil(Math.max(fit, limit) / RECENT_QUERY_STEP) * RECENT_QUERY_STEP)
}
