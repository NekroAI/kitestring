// 用量统计页的纯计算与格式化工具（R-422），不依赖 React，方便单测。

export const USAGE_SERIES_COLORS = ['#2f5d8c', '#2f7a5b', '#b07b28', '#c25b43', '#6c568c', '#8b8170'] as const

export function fmtTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0'
  if (n >= 1e9) return `${(n / 1e9).toFixed(2).replace(/\.?0+$/, '')}B`
  if (n >= 1e6) return `${(n / 1e6).toFixed(n >= 1e7 ? 1 : 2).replace(/\.0$/, '')}M`
  if (n >= 1e3) return `${Math.round(n / 1e3)}k`
  return String(Math.round(n))
}

export function fmtMoneyValue(v: number, currency = '$'): string {
  const cur = currency || '$'
  if (v > 0 && v < 0.01) return `<${cur}0.01`
  return `${cur}${v >= 1000 ? v.toFixed(0) : v.toFixed(2)}`
}

export function fmtApproxMoney(v: number | null | undefined, currency = '$'): string {
  if (v == null || !Number.isFinite(v)) return ''
  return `约 ${fmtMoneyValue(v, currency)}`
}

export function fmtHitPct(rate: number | null | undefined): string {
  if (rate == null || !Number.isFinite(rate)) return '—'
  const v = rate * 100
  if (v >= 99 && v < 100) return `${v.toFixed(1)}%`
  return `${Math.round(v)}%`
}

export function hitBadgeTone(rate: number | null | undefined): 'run' | 'wait' | 'reply' | 'neutral' {
  if (rate == null || !Number.isFinite(rate)) return 'neutral'
  if (rate >= 0.9) return 'run'
  if (rate >= 0.6) return 'wait'
  return 'reply'
}

export function splitPercents(mainFresh: number, subFresh: number): { mainPct: number; subPct: number } {
  const total = mainFresh + subFresh
  if (total <= 0) return { mainPct: 100, subPct: 0 }
  const mainPct = Math.round((mainFresh / total) * 100)
  return { mainPct, subPct: Math.max(0, 100 - mainPct) }
}

export function fmtInt(n: number): string {
  return Math.round(n).toLocaleString('en-US')
}

export function fmtDateISO(d: Date): string {
  const y = d.getFullYear()
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  return `${y}-${m}-${day}`
}

export function defaultCustomDates(now = new Date()): { from: string; to: string } {
  const end = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const start = new Date(end)
  start.setDate(start.getDate() - 6)
  return { from: fmtDateISO(start), to: fmtDateISO(end) }
}

// trendAxisLabelSet 计算横轴最多显示 maxLabels 个刻度下标（始终含首尾），避免 30 天柱图横轴拥挤重叠。
export function trendAxisLabelSet(count: number, maxLabels = 8): Set<number> {
  const out = new Set<number>()
  if (count <= 0) return out
  if (count <= maxLabels) {
    for (let i = 0; i < count; i++) out.add(i)
    return out
  }
  const step = Math.ceil((count - 1) / (maxLabels - 1))
  for (let i = 0; i < count; i += step) out.add(i)
  out.add(count - 1)
  return out
}
