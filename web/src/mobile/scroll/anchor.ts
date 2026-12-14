// 阅读位置锚点纯函数（Mobile V2，第 3.3 节）。
// 优先以稳定条目 ID + 相对正文可见上沿偏移作为锚点，绝对 scrollTop 仅作后备。
// 条目删除时自动回退到最近的仍存在邻项，或夹紧到合法滚动范围。

export type ScrollAnchor = {
  // 锚定条目的稳定 ID（如 data-anchor-id="R-17"）
  itemId: string | null
  // 锚定条目上沿相对滚动容器可视区上沿的偏移（CSS px，通常接近 0 或略负）
  offsetFromTop: number
  // 条目删除时的邻项候选（前后各取若干个）
  neighbors: string[]
  // 后备绝对偏移
  fallbackScrollTop: number
  // 筛选 / 子页签上下文标识
  contextKey: string
  // 采集时间
  savedAt: number
}

export type ItemBox = {
  id: string
  top: number
  bottom: number
}

// pickAnchorFromBoxes：从滚动容器内可见的条目中挑选最靠上沿的稳定锚点，并记录邻项。
// items 的 top / bottom 是相对于滚动容器上沿（即 itemRect.top - scrollerRect.top）的坐标。
export function pickAnchorFromBoxes(
  items: ItemBox[],
  scrollerHeight: number,
  scrollTop: number,
  contextKey: string,
  now = Date.now(),
): ScrollAnchor {
  if (!items.length || scrollerHeight <= 0) {
    return { itemId: null, offsetFromTop: 0, neighbors: [], fallbackScrollTop: Math.max(0, Math.round(scrollTop)), contextKey, savedAt: now }
  }
  // 找到第一个底边进入可视区（bottom > 4）的条目作为锚点
  let idx = items.findIndex((x) => x.bottom > 4 && x.top < scrollerHeight)
  if (idx < 0) idx = 0
  const target = items[idx]
  const neighbors: string[] = []
  for (let d = 1; d <= 3; d++) {
    if (idx + d < items.length) neighbors.push(items[idx + d].id)
    if (idx - d >= 0) neighbors.push(items[idx - d].id)
  }
  return {
    itemId: target.id,
    offsetFromTop: Math.round(target.top),
    neighbors,
    fallbackScrollTop: Math.max(0, Math.round(scrollTop)),
    contextKey,
    savedAt: now,
  }
}

// computeRestoredScrollTop：根据当前 DOM 中锚点条目或邻项的新位置，计算目标 scrollTop。
// 返回 { targetTop, matchedId, usedFallback }。
export function computeRestoredScrollTop(opts: {
  anchor: ScrollAnchor
  currentScrollTop: number
  maxScrollTop: number
  findItemTop: (id: string) => number | null
}): { targetTop: number; matchedId: string | null; usedFallback: boolean } {
  const clamp = (v: number) => Math.max(0, Math.min(Math.max(0, Math.round(opts.maxScrollTop)), Math.round(v)))

  if (opts.anchor.itemId) {
    const curTop = opts.findItemTop(opts.anchor.itemId)
    if (curTop !== null) {
      // 目标：使条目上沿重新落到 offsetFromTop
      const delta = curTop - opts.anchor.offsetFromTop
      return { targetTop: clamp(opts.currentScrollTop + delta), matchedId: opts.anchor.itemId, usedFallback: false }
    }
    for (const nb of opts.anchor.neighbors) {
      const nbTop = opts.findItemTop(nb)
      if (nbTop !== null) {
        const delta = nbTop - Math.max(0, opts.anchor.offsetFromTop)
        return { targetTop: clamp(opts.currentScrollTop + delta), matchedId: nb, usedFallback: false }
      }
    }
  }
  return { targetTop: clamp(opts.anchor.fallbackScrollTop), matchedId: null, usedFallback: true }
}

// clampAnchorError：评估恢复误差（仅在非边界截断时严格对齐）。
export function withinTolerance(actual: number, expected: number, tolerancePx = 2): boolean {
  return Math.abs(actual - expected) <= tolerancePx
}
