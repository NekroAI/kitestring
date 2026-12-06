import { useEffect } from 'react'
import { api, unwrap } from '../api/client'
import { accelDownloadBase } from './accel'

// 系统推送（R-49 / R-647）：在这台设备上订阅 / 退订浏览器推送，并在处理条目或打开纸鸢时同步清掉已处理的系统通知。iPhone / iPad 上必须先“添加到主屏幕”。

export type PushState = 'unsupported' | 'needs-install' | 'denied' | 'off' | 'on'

const standalone = () => matchMedia('(display-mode: standalone)').matches || (navigator as Navigator & { standalone?: boolean }).standalone === true
const ios = () => /iPad|iPhone|iPod/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)

// 设了加速地址且网页下载经它走时（R-369、R-554）把它写进 Service Worker 的地址：Service Worker 据此缓存两边的静态文件、给加速地址上的请求加超时和回退。
// 没设时注册地址与改动前相同，Service Worker 不拦截任何请求。
export function registerSW() {
  const accel = accelDownloadBase()
  const url = accel ? `/sw.js?accel=${encodeURIComponent(accel)}` : '/sw.js'
  if ('serviceWorker' in navigator && window.isSecureContext) void navigator.serviceWorker.register(url).catch(() => {})
}

async function reg() {
  return navigator.serviceWorker.ready
}

export async function pushState(): Promise<{ state: PushState; endpoint?: string }> {
  if (!('serviceWorker' in navigator) || !('PushManager' in window) || !('Notification' in window)) return { state: ios() && !standalone() ? 'needs-install' : 'unsupported' }
  if (Notification.permission === 'denied') return { state: 'denied' }
  const sub = await (await reg()).pushManager.getSubscription()
  return sub ? { state: 'on', endpoint: sub.endpoint } : { state: 'off' }
}

const b64url = (buf: ArrayBuffer | null) => (buf ? btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '') : '')
function fromB64url(s: string): Uint8Array<ArrayBuffer> {
  const raw = atob(s.replace(/-/g, '+').replace(/_/g, '/') + '='.repeat((4 - (s.length % 4)) % 4))
  const out = new Uint8Array(new ArrayBuffer(raw.length))
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i)
  return out
}

// 设备说明：给设置页的列表看，区分是哪台设备
export function deviceName(): string {
  const ua = navigator.userAgent
  const dev = /iPad/.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1) ? 'iPad' : /iPhone/.test(ua) ? 'iPhone' : /Android/.test(ua) ? 'Android' : /Mac/.test(ua) ? 'Mac' : /Windows/.test(ua) ? 'Windows' : '设备'
  const app = standalone() ? '主屏 App' : /Edg\//.test(ua) ? 'Edge' : /Chrome\//.test(ua) ? 'Chrome' : /Firefox\//.test(ua) ? 'Firefox' : /Safari\//.test(ua) ? 'Safari' : '浏览器'
  return `${dev} · ${app}`
}

export async function enablePush(): Promise<string> {
  const perm = await Notification.requestPermission()
  if (perm !== 'granted') throw new Error(perm === 'denied' ? '你拒绝了通知权限，需要在系统设置里重新允许' : '没有获得通知权限')
  const { public_key } = await unwrap(api.GET('/api/push'))
  const r = await reg()
  const sub = (await r.pushManager.getSubscription()) ?? (await r.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: fromB64url(public_key) }))
  await unwrap(api.POST('/api/push/subscribe', { body: { endpoint: sub.endpoint, p256dh: b64url(sub.getKey('p256dh')), auth: b64url(sub.getKey('auth')), name: deviceName() } }))
  return sub.endpoint
}

export async function disablePush(): Promise<void> {
  const sub = await (await reg()).pushManager.getSubscription()
  if (!sub) return
  await unwrap(api.POST('/api/push/unsubscribe', { body: { ref: sub.endpoint } })).catch(() => {})
  await sub.unsubscribe()
}

// ---------- 已处理推送通知自动清理（R-647） ----------

function canManageNotifications(): boolean {
  return (
    typeof window !== 'undefined' &&
    window.isSecureContext &&
    'serviceWorker' in navigator &&
    'Notification' in window &&
    Notification.permission === 'granted'
  )
}

async function postToSW(msg: unknown): Promise<void> {
  if (!canManageNotifications()) return
  try {
    const r = await navigator.serviceWorker.ready
    const target = navigator.serviceWorker.controller ?? r.active
    target?.postMessage(msg)
  } catch {
    // 忽略 SW 未就绪或被测试环境屏蔽时的异常
  }
}

// dismissNotifications：本机处理完某条决策、验收或计划后，立即通知 Service Worker 关掉对应的系统通知。
export async function dismissNotifications(tags: string[]): Promise<void> {
  const clean = Array.from(new Set(tags.map((x) => x.trim()).filter(Boolean)))
  if (!clean.length) return
  await postToSW({ type: 'dismiss', tags: clean })
}

let syncInFlight: Promise<void> | null = null
let syncPending = false
let syncTimer: number | undefined

// syncActiveNotifications：向 Hub 取当前仍未处理的受管条目标签，通知 Service Worker 关掉已处理的通知、保留未处理的通知。
export async function syncActiveNotifications(): Promise<void> {
  if (!canManageNotifications()) return
  if (syncInFlight) {
    syncPending = true
    return syncInFlight
  }
  syncInFlight = (async () => {
    try {
      const res = await unwrap(api.GET('/api/push/active'))
      await postToSW({ type: 'sync-active', active: res.tags ?? [] })
    } catch {
      // 未登录、断网或测试环境跳过，不影响主流程
    } finally {
      syncInFlight = null
      if (syncPending) {
        syncPending = false
        void syncActiveNotifications()
      }
    }
  })()
  return syncInFlight
}

// schedulePushSync：合并短时间内的多次 SSE 变更，防抖后对账清理一次。
export function schedulePushSync(delayMs = 250): void {
  if (!canManageNotifications()) return
  if (syncTimer !== undefined) window.clearTimeout(syncTimer)
  syncTimer = window.setTimeout(() => {
    syncTimer = undefined
    void syncActiveNotifications()
  }, delayMs)
}

// usePushNotificationSync：打开纸鸢、从后台回到前台或窗口重获焦点时，自动清掉已处理的旧推送通知。
export function usePushNotificationSync(enabled: boolean): void {
  useEffect(() => {
    if (!enabled) return
    void syncActiveNotifications()
    const onVisible = () => {
      if (document.visibilityState === 'visible') void syncActiveNotifications()
    }
    const onShow = () => void syncActiveNotifications()
    document.addEventListener('visibilitychange', onVisible)
    window.addEventListener('pageshow', onShow)
    window.addEventListener('focus', onShow)
    return () => {
      document.removeEventListener('visibilitychange', onVisible)
      window.removeEventListener('pageshow', onShow)
      window.removeEventListener('focus', onShow)
    }
  }, [enabled])
}
