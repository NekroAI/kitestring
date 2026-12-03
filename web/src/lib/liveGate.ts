// 实时推送让列表补拉的时机（R-531）：手指按着、正在滚动或刚停下时，先把要补拉的主题攒着，停手 SETTLE 毫秒后一起补拉。
// 补拉一次就是解析、比较、重画整份需求 / 决策列表（各几百 KB），落在滑动中间就是一下卡顿；攒一下还能把连着来的几次合成一次。
// 最多攒 MAX_WAIT 毫秒：一直在滑也照样刷新，数据不会旧太久。
export const SETTLE = 250
export const MAX_WAIT = 2000

// flushDelay：现在离可以补拉还差多少毫秒（0 = 现在就拉）。
// active：有手指按在屏幕上；lastInput：最近一次触摸 / 滚动的时刻；since：最早一个还没补拉的主题攒进来的时刻。
export function flushDelay(o: { now: number; active: boolean; lastInput: number; since: number }): number {
  const cap = Math.max(0, o.since + MAX_WAIT - o.now)
  if (cap === 0) return 0
  if (o.active) return Math.min(cap, SETTLE)
  const quiet = Math.max(0, o.lastInput + SETTLE - o.now)
  return Math.min(cap, quiet)
}
