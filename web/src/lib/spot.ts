// 工作台事项连线（R-506，取代 R-215 的聚光淡出）：
// 悬停 / Tab 聚焦「待处理」卡片或会话泳道时，在关联的卡片与泳道之间画一条 1px 低对比细线，其余内容不淡出。

export type Rect = { left: number; top: number; right: number; bottom: number }

export type LinkGeom = {
  id: string
  x1: number
  y1: number
  x2: number
  y2: number
  d: string
}

// 转义写进属性选择器引号里的会话键 / 卡片键（含引号与反斜杠）。
export function escapeAttr(v: string): string {
  return v.replace(/["\\]/g, '\\$&')
}

const round1 = (n: number) => Math.round(n * 10) / 10

// 计算元素在滚动容器可见区间内的纵向中点；完全滚出视野时返回 null（不画指向栏外的线）。
export function visibleMidY(item: Rect, clip: Rect): number | null {
  const top = Math.max(item.top, clip.top)
  const bottom = Math.min(item.bottom, clip.bottom)
  if (bottom - top <= 1) return null
  return (top + bottom) / 2
}

// 由一张待处理卡片与对应会话泳道的位置算一条平滑的水平切线三次贝塞尔曲线。
// 卡片在左、泳道在右（lane.left > ask.right - 2）；竖排 / 重叠（如手机）不画线。
export function buildLink(
  id: string,
  ask: Rect,
  askClip: Rect,
  lane: Rect,
  laneClip: Rect,
  origin: { left: number; top: number },
): LinkGeom | null {
  if (lane.left <= ask.right - 2) return null
  const askY = visibleMidY(ask, askClip)
  const laneY = visibleMidY(lane, laneClip)
  if (askY === null || laneY === null) return null
  const x1 = round1(ask.right - origin.left)
  const y1 = round1(askY - origin.top)
  const x2 = round1(lane.left - origin.left)
  const y2 = round1(laneY - origin.top)
  const c = round1(Math.max(0, x2 - x1) * 0.5)
  const d = `M ${x1} ${y1} C ${round1(x1 + c)} ${y1}, ${round1(x2 - c)} ${y2}, ${x2} ${y2}`
  return { id, x1, y1, x2, y2, d }
}

export function buildLinks(
  asks: { id: string; rect: Rect }[],
  askClip: Rect,
  lane: Rect,
  laneClip: Rect,
  origin: { left: number; top: number },
): LinkGeom[] {
  const out: LinkGeom[] = []
  for (const a of asks) {
    const link = buildLink(a.id, a.rect, askClip, lane, laneClip, origin)
    if (link) out.push(link)
  }
  return out
}
