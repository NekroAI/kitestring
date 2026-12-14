// 纸鸢 service worker（R-49 / R-369 / R-647 / Mobile V2 第 5.3 节）：
// - 严格缓存隔离：绝不缓存 /api/*、/api/stream*、/s/* 访客路径、私有附件或登录态 HTML。
// - 仅缓存公开带哈希静态资源（/assets/*）与最小公开离线回退页（/offline.html），并按版本键清理旧缓存。
// - 缓存读写失败时静默回退网络，绝不阻塞正常访问。
// - 通知点击：校验同源所有者路径、避开 /s/* 访客窗口，优先聚焦既有窗口并通过 postMessage 走站内 SPA 跳转（保留草稿与返回路径），超时再回退 navigate / openWindow。
const ACCEL = new URL(self.location.href).searchParams.get('accel') || ''
const PUBLIC_CACHE = 'ks-public-v1'
const ASSETS = 'ks-assets-v2'
const ASSET_MAX = 300
const DOWN_MS = 10 * 60 * 1000
const WAIT_MS = 5000
const NAV_ACK_MS = 450
const OFFLINE_URL = '/offline.html'
let downUntil = 0
const navAcks = {}

self.addEventListener('install', (e) => {
  const precache = async () => {
    try {
      const cache = await caches.open(PUBLIC_CACHE)
      if (cache && typeof cache.add === 'function') {
        await cache.add(OFFLINE_URL)
      }
    } catch {
      // 预缓存失败不阻塞 SW 安装
    }
    self.skipWaiting()
  }
  if (e && typeof e.waitUntil === 'function') e.waitUntil(precache())
  else void precache()
})

self.addEventListener('activate', (e) =>
  e.waitUntil(
    (async () => {
      try {
        for (const k of await caches.keys()) {
          if ((k.startsWith('ks-assets-') && k !== ASSETS) || (k.startsWith('ks-public-') && k !== PUBLIC_CACHE)) {
            await caches.delete(k)
          }
        }
      } catch {
        // 忽略旧缓存清理异常
      }
      await self.clients.claim()
    })(),
  ),
)

// 受管推送条目标签（R-647）：只对按条目追踪的通知做对账清理，避免误关测试推送或一次性提醒。
function isManagedTag(tag) {
  if (typeof tag !== 'string' || !tag) return false
  return (
    /^D-\d+$/.test(tag) ||
    /^R-\d+$/.test(tag) ||
    /^P-\d+(?::S\d+)?$/.test(tag) ||
    tag.startsWith('alert:') ||
    tag.startsWith('noowner:') ||
    tag.startsWith('unstarted:') ||
    tag.startsWith('session:') ||
    tag.startsWith('need:') ||
    tag.startsWith('device_lost:')
  )
}

async function closeNotificationsByTags(tags, exclude) {
  if (!Array.isArray(tags) || !tags.length) return
  const drop = new Set(tags.filter((x) => typeof x === 'string' && x && x !== exclude))
  if (!drop.size) return
  try {
    // 不传 filter 参数，避免部分 WebKit / iOS 版本对 getNotifications({ tag }) 过滤不稳
    const list = await self.registration.getNotifications()
    for (const n of list) {
      if (n.tag && drop.has(n.tag)) n.close()
    }
  } catch {
    // 忽略平台异常，不能影响后续 showNotification
  }
}

async function syncActiveNotifications(active) {
  if (!Array.isArray(active)) return
  const keep = new Set(active.filter((x) => typeof x === 'string' && x))
  try {
    const list = await self.registration.getNotifications()
    for (const n of list) {
      if (n.tag && isManagedTag(n.tag) && !keep.has(n.tag)) n.close()
    }
  } catch {
    // 忽略平台异常
  }
}

self.addEventListener('message', (e) => {
  const d = e.data
  if (!d || typeof d !== 'object') return
  if (d.type === 'accel-down') {
    downUntil = Math.max(downUntil, Number(d.until) || 0)
    return
  }
  if (d.type === 'ks-navigate-ack' && typeof d.id === 'string') {
    const fn = navAcks[d.id]
    if (fn) {
      delete navAcks[d.id]
      fn()
    }
    return
  }
  const hold = (p) => (typeof e.waitUntil === 'function' ? e.waitUntil(p) : void p)
  if (d.type === 'dismiss') {
    hold(closeNotificationsByTags(d.tags))
    return
  }
  if (d.type === 'sync-active') {
    hold(syncActiveNotifications(d.active))
  }
})

async function markDown() {
  downUntil = Date.now() + DOWN_MS
  for (const c of await self.clients.matchAll({ type: 'window' })) c.postMessage({ type: 'accel-down', until: downUntil })
}

// timed：等到响应头的时间超过 ms 就放弃
function timed(url, init, ms) {
  const ctl = new AbortController()
  const t = setTimeout(() => ctl.abort(), ms)
  return fetch(url, { ...init, signal: ctl.signal }).finally(() => clearTimeout(t))
}

async function trim(cache) {
  try {
    const keys = await cache.keys()
    if (keys.length > ASSET_MAX) {
      for (const k of keys.slice(0, keys.length - Math.floor(ASSET_MAX * 0.8))) await cache.delete(k)
    }
  } catch {
    // 忽略清理异常
  }
}

async function asset(rel, fromAccel) {
  const qIdx = rel.indexOf('?')
  const cleanRel = qIdx >= 0 ? rel.slice(0, qIdx) : rel
  const isRetry = qIdx >= 0 && /(?:^|[?&])retry=/.test(rel.slice(qIdx + 1))
  const key = self.location.origin + cleanRel
  let cache = null
  try {
    cache = await caches.open(ASSETS)
    if (!isRetry && cache && typeof cache.match === 'function') {
      const hit = await cache.match(key)
      if (hit) return hit
    }
  } catch {
    cache = null
  }
  let res = null
  if (ACCEL && fromAccel && Date.now() >= downUntil) {
    try {
      res = await timed(ACCEL + cleanRel, { mode: 'cors', credentials: 'omit' }, WAIT_MS)
      if (!res.ok) res = null
    } catch {
      res = null
    }
    if (!res) await markDown()
  }
  if (!res) res = await fetch(key, isRetry ? { cache: 'no-store' } : undefined)
  if (cache && typeof cache.put === 'function' && res.status === 200 && (res.type === 'basic' || res.type === 'cors')) {
    try {
      // 存一份不带来源地址的副本：命中缓存时文件的地址就是这次请求的地址
      await cache.put(key, new Response(await res.clone().blob(), { status: 200, headers: res.headers }))
      void trim(cache)
    } catch {
      // 缓存写入失败不影响正常返回
    }
  }
  return res
}

async function file(req) {
  if (Date.now() < downUntil) return Response.error()
  try {
    return await timed(req.url, { mode: 'cors', credentials: 'omit' }, WAIT_MS)
  } catch {
    await markDown()
    return Response.error()
  }
}

async function navigateFallback(req) {
  try {
    return await fetch(req)
  } catch {
    try {
      const cache = await caches.open(PUBLIC_CACHE)
      if (cache && typeof cache.match === 'function') {
        const hit = await cache.match(OFFLINE_URL)
        if (hit) return hit
      }
    } catch {
      // 忽略缓存读取失败
    }
    return new Response(
      '<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>纸鸢 · 离线</title><body style="font-family:sans-serif;padding:32px;text-align:center"><h1>当前无法连接纸鸢</h1><p>请检查网络后重新加载。</p></body>',
      { status: 503, headers: { 'Content-Type': 'text/html; charset=utf-8' } },
    )
  }
}

self.addEventListener('fetch', (e) => {
  const req = e.request
  if (!req || req.method !== 'GET' || (req.headers && req.headers.has('range'))) return
  const url = req.url
  const fromAccel = !!ACCEL && url.startsWith(ACCEL + '/')
  const rel = fromAccel ? url.slice(ACCEL.length) : url.startsWith(self.location.origin + '/') ? url.slice(self.location.origin.length) : null
  if (rel === null) return

  // 严格排除接口、实时推送、访客页、私有文件，绝不缓存
  if (rel.startsWith('/api/')) {
    if (fromAccel && rel.startsWith('/api/accel/f/')) return e.respondWith(file(req))
    return
  }
  if (rel === '/s' || rel.startsWith('/s/')) return

  // 公开带哈希静态资源：缓存优先（含加速回退）
  if (rel.startsWith('/assets/')) return e.respondWith(asset(rel, fromAccel))

  // 非访客页面导航：只走网络（不缓存登录态 HTML），断网时回退公开离线页
  if (!fromAccel && req.mode === 'navigate') {
    return e.respondWith(navigateFallback(req))
  }
})

self.addEventListener('push', (e) => {
  let d = {}
  try {
    d = e.data ? e.data.json() : {}
  } catch {
    d = { title: '纸鸢', body: e.data ? e.data.text() : '' }
  }
  // 跨设备静默清除推送（仅 Hub 发给非 Apple 订阅，R-647）：关掉对应旧通知、不弹新通知
  if (d && d.type === 'dismiss') {
    e.waitUntil(closeNotificationsByTags(d.tags))
    return
  }
  const tag = typeof d.tag === 'string' && d.tag ? d.tag : undefined
  // 可见推送：一定调用 showNotification（满足 iOS 规则不掉订阅），同时顺手清掉 dismiss 里列出的已处理旧通知（D-11664）
  e.waitUntil(
    Promise.all([
      closeNotificationsByTags(d.dismiss, tag),
      self.registration.showNotification(d.title || '纸鸢', {
        body: d.body || '',
        icon: '/icon-192.png',
        badge: '/icon-192.png',
        tag,
        renotify: !!tag,
        data: { url: d.url || '/', tag: tag || '' },
      }),
    ]),
  )
})

function safeOwnerTarget(raw) {
  try {
    const u = new URL(typeof raw === 'string' && raw ? raw : '/', self.location.origin)
    if (u.origin !== self.location.origin) return new URL('/', self.location.origin)
    if (u.pathname === '/s' || u.pathname.startsWith('/s/') || u.pathname.startsWith('/api/')) {
      return new URL('/', self.location.origin)
    }
    return u
  } catch {
    return new URL('/', self.location.origin)
  }
}

function isOwnerWindow(c) {
  try {
    const u = new URL(c.url)
    return u.origin === self.location.origin && u.pathname !== '/s' && !u.pathname.startsWith('/s/')
  } catch {
    return false
  }
}

function sendNavigateAndWait(win, path) {
  if (typeof win.postMessage !== 'function') return Promise.resolve(false)
  const id = String(Date.now()) + '-' + String(Math.random()).slice(2, 8)
  return new Promise((resolve) => {
    const tm = setTimeout(() => {
      delete navAcks[id]
      resolve(false)
    }, NAV_ACK_MS)
    navAcks[id] = () => {
      clearTimeout(tm)
      resolve(true)
    }
    try {
      win.postMessage({ type: 'ks-navigate', url: path, id })
    } catch {
      clearTimeout(tm)
      delete navAcks[id]
      resolve(false)
    }
  })
}

// 点通知：校验同源所有者地址，优先聚焦已有所有者窗口并通过 SPA 路由跳转（保留草稿），超时再回退 navigate / openWindow
self.addEventListener('notificationclick', (e) => {
  e.notification.close()
  const target = safeOwnerTarget(e.notification.data && e.notification.data.url)
  const rel = target.pathname + target.search + target.hash
  e.waitUntil(
    (async () => {
      const all = await self.clients.matchAll({ type: 'window', includeUncontrolled: true })
      const win = all.find(isOwnerWindow)
      if (win) {
        if (typeof win.focus === 'function') await win.focus()
        const acked = await sendNavigateAndWait(win, rel)
        if (!acked && 'navigate' in win && typeof win.navigate === 'function') {
          return win.navigate(target.href)
        }
        return
      }
      return self.clients.openWindow(target.href)
    })(),
  )
})
