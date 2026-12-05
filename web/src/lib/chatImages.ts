// 讨论里图片的排版算法（R-617）：纯函数，界面在 app/discuss/images.tsx。
export const GRID_MAX = 9
export type Dim = { w: number; h: number }

// singleBox：单张图的显示尺寸：长边受限，比例过长过宽时按 1:2.5 ~ 2.5:1 裁切，不放大小图。
export function singleBox(d: Dim | undefined, compact: boolean): { w: number; ratio: number } {
  const maxW = compact ? 220 : 280
  const maxH = compact ? 280 : 340
  const r = d ? Math.min(2.5, Math.max(0.4, d.w / d.h)) : 4 / 3
  let w = Math.min(maxW, maxH * r)
  if (d) w = Math.min(w, Math.max(96, d.w)) // 小图不放大（给 96 的下限，免得点不到）
  return { w: Math.round(w), ratio: r }
}

export const gridCols = (n: number) => (n <= 1 ? 1 : n === 2 || n === 4 ? 2 : 3)

