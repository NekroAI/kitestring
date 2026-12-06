// Harness 剩余额度（R-626）：纯逻辑，供用量页「额度」区块与单测共用。目前只有 Antigravity 上报；
// 以后别的 Harness 上报额度时，在 harnessQuotas 里加一项即可。
// 数据来自设备上 agy usage --json 的覆盖式上报：groups[].buckets[]，window 为 5h / weekly，remaining 为 0~1。

export type AgyQuotaBucket = { window: string; remaining: number; reset_at?: string | null }
export type AgyQuotaGroup = { name: string; buckets?: AgyQuotaBucket[] | null }
export type AgyQuota = { groups?: AgyQuotaGroup[] | null; checked_at: string }
export type QuotaDevice = { id: string; name: string; revoked?: boolean; agy_quota?: AgyQuota | null }

// 5 小时额度剩余低于这个比例时提示「即将用完」。
export const AGY_5H_WARN = 0.2

export type AgyQuotaView = {
  device: string
  deviceCount: number
  checkedAt: string
  // 5 小时与每周两项里最紧的剩余比例（跨模型组取最小）
  tightest: number
  warn5h: boolean
  // 每种额度（5h / weekly）跨模型组取最紧的一项，作为卡片上的主进度条
  windows: QuotaWindowView[]
  groups: { name: string; buckets: AgyQuotaBucket[] }[]
}

export type QuotaWindowView = { window: string; remaining: number; resetAt: string | null; group: string; warn: boolean }

export type HarnessQuotaView = AgyQuotaView & { harness: string }

// harnessQuotas：按 Harness × 设备列出已上报的额度，每项一张卡；都没上报时返回空数组（区块整块不显示）。
// 多台设备各一张卡，按上报时间新的在前。
export function harnessQuotas(devices: readonly QuotaDevice[] | undefined | null): HarnessQuotaView[] {
  const withQ = (devices ?? []).filter((d) => !d.revoked && d.agy_quota && (d.agy_quota.groups ?? []).length > 0)
  const ts = (d: QuotaDevice) => new Date(d.agy_quota?.checked_at ?? 0).getTime() || 0
  return [...withQ]
    .sort((a, b) => ts(b) - ts(a))
    .map((d) => ({ harness: 'agy', ...(pickAgyQuota([d]) as AgyQuotaView), deviceCount: withQ.length }))
}

// pickAgyQuota：取最近一次上报额度的设备（同一账号多台设备时数据相同，取最新的）；没有设备上报时返回 null。
export function pickAgyQuota(devices: readonly QuotaDevice[] | undefined | null): AgyQuotaView | null {
  const withQ = (devices ?? []).filter((d) => !d.revoked && d.agy_quota && (d.agy_quota.groups ?? []).length > 0)
  if (!withQ.length) return null
  const ts = (d: QuotaDevice) => new Date(d.agy_quota?.checked_at ?? 0).getTime() || 0
  const best = withQ.reduce((a, b) => (ts(b) > ts(a) ? b : a))
  const q = best.agy_quota as AgyQuota
  const groups = (q.groups ?? [])
    .map((g) => ({ name: g.name, buckets: [...(g.buckets ?? [])].sort((a, b) => windowOrder(a.window) - windowOrder(b.window)) }))
    .filter((g) => g.buckets.length > 0)
  let tightest = 1
  let warn5h = false
  const byWin = new Map<string, QuotaWindowView>()
  for (const g of groups) {
    for (const b of g.buckets) {
      const r = clamp01(b.remaining)
      if (r < tightest) tightest = r
      if (b.window === '5h' && r < AGY_5H_WARN) warn5h = true
      const cur = byWin.get(b.window)
      if (!cur || r < cur.remaining) {
        byWin.set(b.window, { window: b.window, remaining: r, resetAt: b.reset_at ?? null, group: g.name, warn: b.window === '5h' && r < AGY_5H_WARN })
      }
    }
  }
  const windows = [...byWin.values()].sort((a, b) => windowOrder(a.window) - windowOrder(b.window))
  return { device: best.name, deviceCount: withQ.length, checkedAt: q.checked_at, tightest, warn5h, windows, groups }
}

export function fmtQuotaPct(r: number): string {
  return `${Math.floor(clamp01(r) * 100)}%`
}

function windowOrder(w: string): number {
  return w === '5h' ? 0 : w === 'weekly' ? 1 : 2
}

function clamp01(r: number): number {
  if (!Number.isFinite(r)) return 0
  return Math.min(1, Math.max(0, r))
}
