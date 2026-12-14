import { clsx, type ClassValue } from 'clsx'
import { useEffect, useState, useSyncExternalStore } from 'react'
import { t } from '../i18n'
import { formatAbs, formatAbsDate } from './absTime'

export const cx = (...v: ClassValue[]) => clsx(v)

// ---------- 时间 ----------

function ts(iso?: string | null): number {
  if (!iso) return 0
  const v = new Date(iso).getTime()
  return Number.isNaN(v) || v <= 0 ? 0 : v
}

// relTime：「3 分钟前」。
export function relTime(iso?: string | null, now = Date.now()): string {
  const v = ts(iso)
  if (!v) return t.time.never
  const s = Math.max(0, Math.round((now - v) / 1000))
  if (s < 10) return t.time.justNow
  if (s < 60) return t.time.secondsAgo(s)
  const m = Math.floor(s / 60)
  if (m < 60) return t.time.minutesAgo(m)
  const h = Math.floor(m / 60)
  if (h < 48) return t.time.hoursAgo(h)
  return t.time.daysAgo(Math.floor(h / 24))
}

// duration：从 iso 到 now 的时长，「12 分钟」「1 小时 5 分钟」。
export function duration(iso?: string | null, now = Date.now()): string {
  const v = ts(iso)
  if (!v) return ''
  const s = Math.max(0, Math.round((now - v) / 1000))
  if (s < 60) return t.time.durSeconds(s)
  const m = Math.floor(s / 60)
  if (m < 60) return t.time.durMinutes(m)
  const h = Math.floor(m / 60)
  if (h < 24) return t.time.durHours(h, m % 60)
  return t.time.durDays(Math.floor(h / 24), h % 24)
}

// durationMs：一段毫秒数的时长，写法同 duration（R-649 子任务时长）。
export function durationMs(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return t.time.durSeconds(s)
  const m = Math.floor(s / 60)
  if (m < 60) return t.time.durMinutes(m)
  const h = Math.floor(m / 60)
  if (h < 24) return t.time.durHours(h, m % 60)
  return t.time.durDays(Math.floor(h / 24), h % 24)
}

// shortDuration：只保留最大单位、用 d h m s 缩写，只用在状态胶囊等放不下汉字单位的位置（完整时长放在悬停提示里，D-1162）。
export function shortDuration(iso?: string | null, now = Date.now()): string {
  const v = ts(iso)
  if (!v) return ''
  const s = Math.max(0, Math.round((now - v) / 1000))
  if (s < 60) return t.time.shortSeconds(s)
  const m = Math.floor(s / 60)
  if (m < 60) return t.time.shortMinutes(m)
  const h = Math.floor(m / 60)
  if (h < 24) return t.time.shortHours(h)
  return t.time.shortDays(Math.floor(h / 24))
}

export { formatAbs, formatAbsDate }

export function absTime(iso?: string | null, now: number = Date.now()): string {
  const v = ts(iso)
  if (!v) return t.time.never
  return formatAbs(v, now)
}

export function clockTime(iso?: string | null): string {
  const v = ts(iso)
  if (!v) return ''
  return new Date(v).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
}

export function shortClock(iso?: string | null): string {
  const v = ts(iso)
  if (!v) return ''
  return new Date(v).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false })
}

export { deadlineTime } from './keepOnline'

// useNow：每 5 秒刷新一次的当前时间，所有组件共享一个计时器；页面在后台时暂停，回到前台立即同步一次。
const nowListeners = new Set<() => void>()
let nowValue = Date.now()
let nowTimer: number | undefined
let nowVisBound = false
const tickNow = () => {
  if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
  nowValue = Date.now()
  nowListeners.forEach((l) => l())
}
function subscribeNow(fn: () => void) {
  nowListeners.add(fn)
  if (!nowTimer) {
    nowTimer = window.setInterval(tickNow, 5000)
  }
  if (!nowVisBound && typeof document !== 'undefined') {
    nowVisBound = true
    document.addEventListener('visibilitychange', tickNow)
  }
  return () => {
    nowListeners.delete(fn)
    if (!nowListeners.size && nowTimer) {
      window.clearInterval(nowTimer)
      nowTimer = undefined
    }
    if (!nowListeners.size && nowVisBound && typeof document !== 'undefined') {
      nowVisBound = false
      document.removeEventListener('visibilitychange', tickNow)
    }
  }
}
export function useNow(): number {
  return useSyncExternalStore(subscribeNow, () => nowValue)
}

// ---------- 响应式 ----------

export function useMedia(query: string): boolean {
  const [match, setMatch] = useState(() => (typeof window === 'undefined' ? false : window.matchMedia(query).matches))
  useEffect(() => {
    const m = window.matchMedia(query)
    const on = () => setMatch(m.matches)
    on()
    m.addEventListener('change', on)
    return () => m.removeEventListener('change', on)
  }, [query])
  return match
}

// 桌面外壳（侧栏）从 768px 起（R-520）：768～1179 默认折叠侧栏，更窄或手机横屏（宽 <= 1023 且高 <= 500）走手机外壳。
export const PC_MIN = 768
export const useDesktop = () => useMedia(`(min-width: 1024px), (min-width: ${PC_MIN}px) and (min-height: 501px)`)

// noKbd：触屏设备上去掉提示文字里的键盘快捷键（“ · ⌘↵ …”）。
const coarse = typeof matchMedia !== 'undefined' && matchMedia('(pointer: coarse)').matches
export const noKbd = (s: string) => (coarse ? s.replace(/\s*·?\s*⌘↵.*$/, '') : s)

// ---------- 本机偏好（失败时静默） ----------

export function loadPref<T>(key: string, fallback: T): T {
  try {
    const v = localStorage.getItem(key)
    return v == null ? fallback : (JSON.parse(v) as T)
  } catch {
    return fallback
  }
}

export function savePref(key: string, v: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(v))
  } catch {
    // 隐私模式等情况下忽略
  }
}

export function usePref<T>(key: string, fallback: T): [T, (v: T) => void] {
  const [v, setV] = useState<T>(() => loadPref(key, fallback))
  return [
    v,
    (nv: T) => {
      setV(nv)
      savePref(key, nv)
    },
  ]
}

// ---------- 文本 ----------

export { pathBase, shortPath } from './paths'

// shortRemote：github.com/owner/repo → owner/repo
export function shortRemote(r: string): string {
  const parts = r.split('/')
  return parts.length >= 3 ? parts.slice(1).join('/') : r
}

export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    return false
  }
}

// wan：token 数的写法（不到 1 万写原数，之后按「万」）
export function wan(n: number) {
  if (n < 1e4) return String(Math.round(n))
  const w = n / 1e4
  return `${w < 100 ? w.toFixed(1).replace(/\.0$/, '') : Math.round(w)} 万`
}

export { BLANK } from './blank'
