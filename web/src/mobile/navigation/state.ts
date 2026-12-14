// 主屏独立模式冷启动安全上下文恢复（Mobile V2，第 4.1 节第 5、6 条）。
// 规则：
// - 只存极轻量的安全路径（不含密码、凭据、分享令牌、签名链接、写操作参数或查询缓存）。
// - 带版本校验与过期时间（24 小时），仅允许恢复受信任的所有者站内页面。
// - 普通浏览器打开或显式 URL / 深链接 / 通知 / 访客 / 登录回跳永远优先于冷启动恢复。

const COLD_KEY = 'ks.m2.lastRoute.v1'
const COLD_VER = 1
const COLD_MAX_AGE_MS = 24 * 3600_000

// 禁止在冷启动自动重开的敏感或写操作参数
const UNSAFE_PARAMS = new Set(['new', 'newplan', 'pe', 'password', 'token', 'code', 'sig'])
const SAFE_PREFIXES = ['/all', '/proj/', '/w/', '/secrets', '/settings', '/workspaces']

export type SavedRoute = {
  v: number
  path: string
  at: number
}

export function sanitizeRestorablePath(pathname: string, search: string): string | null {
  if (!pathname.startsWith('/')) return null
  if (pathname === '/' || pathname.startsWith('/login') || pathname.startsWith('/s/')) return null
  if (!SAFE_PREFIXES.some((p) => pathname === p || pathname.startsWith(p))) return null
  // 不恢复全局凭据页或敏感设置，只恢复安全的工作视图
  if (pathname.startsWith('/secrets')) return null

  const sp = new URLSearchParams(search)
  for (const k of [...sp.keys()]) {
    if (UNSAFE_PARAMS.has(k)) sp.delete(k)
  }
  const qs = sp.toString()
  return qs ? `${pathname}?${qs}` : pathname
}

export function saveLastSafeRoute(pathname: string, search: string, now = Date.now(), storage: Storage | null = safeLocalStorage()): void {
  if (!storage) return
  const safe = sanitizeRestorablePath(pathname, search)
  if (!safe) return
  try {
    const rec: SavedRoute = { v: COLD_VER, path: safe, at: now }
    storage.setItem(COLD_KEY, JSON.stringify(rec))
  } catch {
    // 忽略存储异常
  }
}

export function readColdStartRoute(opts: {
  standalone: boolean
  pathname: string
  search: string
  now?: number
  storage?: Storage | null
}): string | null {
  // 只有主屏独立模式从根路径「/」且无查询参数冷启动时才考虑恢复
  if (!opts.standalone || opts.pathname !== '/' || opts.search) return null
  const storage = opts.storage === undefined ? safeLocalStorage() : opts.storage
  if (!storage) return null
  try {
    const raw = storage.getItem(COLD_KEY)
    if (!raw) return null
    const rec = JSON.parse(raw) as Partial<SavedRoute>
    if (rec?.v !== COLD_VER || typeof rec.path !== 'string' || typeof rec.at !== 'number') return null
    const now = opts.now ?? Date.now()
    if (now - rec.at > COLD_MAX_AGE_MS || now < rec.at - 60_000) return null
    const u = new URL(rec.path, 'http://localhost')
    return sanitizeRestorablePath(u.pathname, u.search)
  } catch {
    return null
  }
}

export function clearLastSafeRoute(storage: Storage | null = safeLocalStorage()): void {
  if (!storage) return
  try {
    storage.removeItem(COLD_KEY)
  } catch {
    // 忽略
  }
}

export function isStandaloneDisplay(): boolean {
  if (typeof window === 'undefined') return false
  return (
    window.matchMedia?.('(display-mode: standalone)').matches ||
    (navigator as Navigator & { standalone?: boolean }).standalone === true
  )
}

function safeLocalStorage(): Storage | null {
  try {
    return typeof localStorage !== 'undefined' ? localStorage : null
  } catch {
    return null
  }
}
