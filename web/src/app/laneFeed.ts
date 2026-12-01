import { useEffect, useSyncExternalStore } from 'react'
import { api, unwrap } from '../api/client'
import { t } from '../i18n'
import { wan } from '../lib/util'
import { laneSink, serverNow, useCacheHolds, useTokenPrices } from '../api/queries'
import { LaneStore, makeAxis, priceComplete, zoomSpec, ZOOMS, WARM_SOON, type Holds, type LaneData, type LanePush, type Prices, type Zoom } from '../lib/lanedata'

// 泳道时间线的数据源（R-205）：一份全局的 LaneStore。
// 打开工作台先拉当前档位要的那段，再在空闲时把近 1 天的分钟和近 1 周的小时预取好，之后换档不再取数；
// 实时只收 lane 推送（变了的那几格），断线重连后补拉一次。

export const laneStore = new LaneStore()
const subs = new Set<() => void>()
const bump = () => subs.forEach((f) => f())

export function onLaneData(f: () => void) {
  subs.add(f)
  return () => {
    subs.delete(f)
  }
}

// useLaneSnap：按 pick 取一个快照（字符串 / 数字），只有它变了才重渲染。
export function useLaneSnap<T extends string | number>(pick: () => T): T {
  return useSyncExternalStore(onLaneData, pick)
}

laneSink.push = (p: unknown) => {
  laneStore.push(p as LanePush, serverNow())
  bump()
}
laneSink.resync = () => {
  // 断线期间的分钟补回来（已拉过的范围内）
  const now = serverNow()
  const jobs: Promise<void>[] = []
  if (Number.isFinite(laneStore.minFrom)) jobs.push(load(Math.max(laneStore.minFrom * 60000, now - 24 * 3600e3), 1))
  if (Number.isFinite(laneStore.hourFrom)) jobs.push(load(laneStore.hourFrom * 60000, 60))
  void Promise.all(jobs)
}

const inflight = new Map<string, Promise<void>>()

async function load(from: number, step: 1 | 60, to?: number) {
  const key = `${step}:${from}:${to ?? ''}`
  let p = inflight.get(key)
  if (!p) {
    p = unwrap(api.GET('/api/lanes', { params: { query: { from: Math.floor(from), to: to && Math.ceil(to), step } } }))
      .then((d) => {
        laneStore.merge(d as unknown as LaneData)
        bump()
      })
      .finally(() => inflight.delete(key))
    inflight.set(key, p)
  }
  return p
}

const spanMin: Record<Zoom, number> = { h1: 60, h6: 360, d1: 1440, w1: 7 * 1440 }

// ensureZoom：保证这一档要的数据在手里；只补还没拉过的那段（更早的部分）。
export function ensureZoom(z: Zoom): Promise<void> {
  const ax = makeAxis(z, 1e4, serverNow())
  const start = Math.min(ax.start, ax.end - spanMin[z])
  const hourly = zoomSpec[z].hourly
  const have = hourly ? laneStore.hourFrom : laneStore.minFrom
  if (have <= start) return Promise.resolve()
  return load(start * 60000, hourly ? 60 : 1, Number.isFinite(have) ? have * 60000 : undefined)
}

let prefetched = false
// prefetch：空闲时把各档要的数据都拉好（换档时不用等网络）。
export function prefetchLanes() {
  if (prefetched) return
  prefetched = true
  const idle = (f: () => void) => (typeof window.requestIdleCallback === 'function' ? window.requestIdleCallback(f, { timeout: 3000 }) : window.setTimeout(f, 800))
  idle(() => {
    void ZOOMS.reduce((p, z) => p.then(() => ensureZoom(z).catch(() => {})), Promise.resolve())
  })
}

// useLanePrices：把生效的模型价格（含 models.dev 同步价与用户手动覆盖，R-206 / R-422）交给时间线；未定价模型不算金额。
export function useLanePrices() {
  const q = useTokenPrices()
  useEffect(() => {
    const p: Prices = {}
    for (const x of q.data?.resolved ?? []) if (priceComplete(x)) p[x.model] = { in: x.in!, out: x.out!, cw: x.cw!, cr: x.cr! }
    for (const x of q.data?.prices ?? []) if (priceComplete(x)) p[x.model] = { in: x.in!, out: x.out!, cw: x.cw!, cr: x.cr! }
    currency = q.data?.currency || '$'
    laneStore.setPrices(p)
    bump()
  }, [q.data])
}

// useLaneHolds：设置里各来源手填的缓存保留时长（R-207）；没填的来源拿不到档位就不显示缓存余温。
export function useLaneHolds() {
  const q = useCacheHolds()
  useEffect(() => {
    const h: Holds = {}
    for (const x of q.data?.holds ?? []) if (x.minutes > 0) h[x.tool] = x.minutes
    laneStore.setHolds(h)
    bump()
  }, [q.data])
}

let currency = '$'
// money：金额文字（「约 $1.23」）；没有金额（没填价格、或这里面有模型没填全）时为空
export function money(cost: number | null | undefined) {
  if (cost == null || !Object.keys(laneStore.prices).length) return ''
  if (cost > 0 && cost < 0.01) return `<${currency}0.01`
  return `${currency}${cost >= 100 ? cost.toFixed(0) : cost.toFixed(2)}`
}

// ---------- 缓存提示（R-207） ----------
// 只在两种情况出现：缓存临近过期（剩不到 5 分钟）和已冷却；缓存正常、拿不到档位又没手填的来源什么都不显示。
// 剩余分钟、重算 token 量、是否按设置估算都放在悬停提示里。
export type WarmFlag = { cold: boolean; label: string; title: string }
export function warmFlag(k: string, nowMs: number): WarmFlag | null {
  const v = laneStore.warmOf(k, nowMs)
  if (!v) return null
  const L = t.warn
  const tail = v.manual ? `${t.common.sep}${L.manual}` : ''
  if (!v.warm) return { cold: true, label: L.cold, title: L.coldTip(wan(v.ctx)) + tail }
  if (v.left >= WARM_SOON) return null
  return { cold: false, label: L.soon, title: L.soonTip(Math.max(1, Math.round(v.left / 60000)), v.ctx > 0 ? wan(v.ctx) : '') + tail }
}

// 以分钟为单位的快照：剩余时间每分钟变一次，推送 / 拉取到了也变
export function useWarmFlag(k: string | undefined, now: number) {
  const minute = Math.floor(now / 60000)
  const sig = useLaneSnap(() => (void minute, k ? JSON.stringify(warmFlag(k, serverNow())) : 'null'))
  return sig === 'null' ? null : (JSON.parse(sig) as WarmFlag)
}
