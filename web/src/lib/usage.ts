// 用量统计页的纯计算与格式化工具（R-422、R-423），不依赖 React，方便单测。

export const USAGE_SERIES_COLORS = ['#2f5d8c', '#2f7a5b', '#b07b28', '#c25b43', '#6c568c', '#8b8170'] as const

export const TOKEN_KIND_COLORS: Record<string, string> = {
  input: '#2f5d8c',
  output: '#2f7a5b',
  cache_write: '#b07b28',
  cache_read: '#8b8170',
}

export type UsageSortKey = 'cost' | 'total' | 'fresh' | 'input' | 'output' | 'hit_rate' | 'requests' | 'cold_starts'
export type UsageSortDir = 'asc' | 'desc'

export type SortableUsageRow = {
  estimated_cost?: number | null
  total_tokens: number
  fresh_tokens: number
  input_tokens: number
  output_tokens: number
  cache_hit_rate?: number | null
  requests: number
  cold_starts: number
}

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

// tokenSharePct 计算某项 token 占总量的百分比文案（用于概览与抽屉四项构成）。
export function tokenSharePct(part: number, total: number): string {
  if (!Number.isFinite(part) || !Number.isFinite(total) || total <= 0 || part <= 0) return '0%'
  const pct = (part / total) * 100
  if (pct < 0.5) return '<1%'
  if (pct >= 99.5 && part < total) return '99.9%'
  return `${Math.round(pct)}%`
}

// sortUsageRows 按指定列头与方向排序归因行或会话行；空值（未定价/无命中率）始终排在末尾。
export function sortUsageRows<T extends SortableUsageRow>(rows: readonly T[], key: UsageSortKey, dir: UsageSortDir): T[] {
  const val = (r: T): number | null => {
    switch (key) {
      case 'cost':
        return r.estimated_cost != null && Number.isFinite(r.estimated_cost) ? r.estimated_cost : null
      case 'total':
        return r.total_tokens
      case 'fresh':
        return r.fresh_tokens
      case 'input':
        return r.input_tokens
      case 'output':
        return r.output_tokens
      case 'hit_rate':
        return r.cache_hit_rate != null && Number.isFinite(r.cache_hit_rate) ? r.cache_hit_rate : null
      case 'requests':
        return r.requests
      case 'cold_starts':
        return r.cold_starts
    }
  }
  const mul = dir === 'asc' ? 1 : -1
  return [...rows].sort((a, b) => {
    const va = val(a)
    const vb = val(b)
    if (va == null && vb == null) return (b.total_tokens - a.total_tokens)
    if (va == null) return 1
    if (vb == null) return -1
    if (va !== vb) return (va - vb) * mul
    if (a.total_tokens !== b.total_tokens) return b.total_tokens - a.total_tokens
    return b.requests - a.requests
  })
}

const pad2 = (n: number) => String(n).padStart(2, '0')

// fmtTrendBucketRange 为趋势图悬停浮窗格式化具体周期起止（小时 / 天 / 周 / 月）。
export function fmtTrendBucketRange(startMs: number, endMs: number, granularity: string, fallbackLabel: string): string {
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs) return fallbackLabel
  const s = new Date(startMs)
  const eInc = new Date(endMs - 1)
  const eEx = new Date(endMs)
  const sameDay = s.getFullYear() === eInc.getFullYear() && s.getMonth() === eInc.getMonth() && s.getDate() === eInc.getDate()
  if (granularity === 'hour') {
    const sTime = `${pad2(s.getHours())}:${pad2(s.getMinutes())}`
    const eTime = `${pad2(eEx.getHours())}:${pad2(eEx.getMinutes())}`
    if (sameDay) return `${pad2(s.getMonth() + 1)}/${pad2(s.getDate())} ${sTime} – ${eTime}`
    return `${pad2(s.getMonth() + 1)}/${pad2(s.getDate())} ${sTime} – ${pad2(eEx.getMonth() + 1)}/${pad2(eEx.getDate())} ${eTime}`
  }
  if (granularity === 'day') {
    return `${s.getFullYear()}-${pad2(s.getMonth() + 1)}-${pad2(s.getDate())}`
  }
  if (granularity === 'week') {
    if (sameDay) return `${s.getFullYear()}/${pad2(s.getMonth() + 1)}/${pad2(s.getDate())}`
    if (s.getFullYear() !== eInc.getFullYear()) {
      return `${s.getFullYear()}/${pad2(s.getMonth() + 1)}/${pad2(s.getDate())} – ${eInc.getFullYear()}/${pad2(eInc.getMonth() + 1)}/${pad2(eInc.getDate())}`
    }
    return `${s.getFullYear()}/${pad2(s.getMonth() + 1)}/${pad2(s.getDate())} – ${pad2(eInc.getMonth() + 1)}/${pad2(eInc.getDate())}`
  }
  if (granularity === 'month') {
    return `${s.getFullYear()} 年 ${s.getMonth() + 1} 月（${pad2(s.getMonth() + 1)}/${pad2(s.getDate())} – ${pad2(eInc.getMonth() + 1)}/${pad2(eInc.getDate())}）`
  }
  return fallbackLabel
}
