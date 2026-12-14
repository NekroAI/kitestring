import type { ScrollAnchor } from './anchor'

// 轻量页面阅读位置与安全 UI 状态缓存（Mobile V2 第二阶段，第 3.3 节）。
// 按「空间 + 路由 + 子页签/筛选」隔离，仅存轻量锚点与安全 UI 选择，带版本校验和容量上限。
// 绝不持久化凭据、令牌、私密正文或完整查询结果。

const STORE_KEY = 'ks.m2.anchors.v1'
const STORE_VER = 1
const MAX_ENTRIES = 80

type PersistedMap = {
  v: number
  entries: Record<string, ScrollAnchor>
}

const mem = new Map<string, ScrollAnchor>()
let loaded = false

function loadOnce() {
  if (loaded) return
  loaded = true
  try {
    const raw = sessionStorage.getItem(STORE_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw) as Partial<PersistedMap>
    if (parsed?.v !== STORE_VER || !parsed.entries || typeof parsed.entries !== 'object') return
    for (const [k, v] of Object.entries(parsed.entries)) {
      if (v && typeof v.fallbackScrollTop === 'number' && typeof v.savedAt === 'number') {
        mem.set(k, v)
      }
    }
  } catch {
    // 存储禁用或损坏时退回纯内存
  }
}

function flush() {
  try {
    if (mem.size > MAX_ENTRIES) {
      const sorted = [...mem.entries()].sort((a, b) => b[1].savedAt - a[1].savedAt).slice(0, MAX_ENTRIES)
      mem.clear()
      for (const [k, v] of sorted) mem.set(k, v)
    }
    const payload: PersistedMap = { v: STORE_VER, entries: Object.fromEntries(mem) }
    sessionStorage.setItem(STORE_KEY, JSON.stringify(payload))
  } catch {
    // 隐私模式或超限时静默退回内存
  }
}

export function saveScrollAnchor(key: string, anchor: ScrollAnchor) {
  loadOnce()
  mem.set(key, anchor)
  flush()
}

export function getScrollAnchor(key: string): ScrollAnchor | undefined {
  loadOnce()
  return mem.get(key)
}

export function clearScrollAnchors() {
  mem.clear()
  loaded = true
  try {
    sessionStorage.removeItem(STORE_KEY)
  } catch {
    // 忽略
  }
}

// 每个一级入口（工作台 / 需求 / 通讯 / 分享 / 更多）在当前空间下的最近安全子路径记忆
const TAB_SUB_KEY = 'ks.m2.tabsub.v1'
const tabSubMem = new Map<string, string>()
let tabSubLoaded = false

function loadTabSubs() {
  if (tabSubLoaded) return
  tabSubLoaded = true
  try {
    const raw = sessionStorage.getItem(TAB_SUB_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw) as { v?: number; map?: Record<string, string> }
    if (parsed?.v !== 1 || !parsed.map) return
    for (const [k, v] of Object.entries(parsed.map)) {
      if (typeof v === 'string' && v.startsWith('/')) tabSubMem.set(k, v)
    }
  } catch {
    // 忽略
  }
}

export function rememberTabRoute(scopeKey: string, tab: string, pathWithSearch: string) {
  loadTabSubs()
  const key = `${scopeKey}::${tab}`
  tabSubMem.set(key, pathWithSearch)
  try {
    if (tabSubMem.size > 40) {
      const keep = [...tabSubMem.entries()].slice(-40)
      tabSubMem.clear()
      for (const [k, v] of keep) tabSubMem.set(k, v)
    }
    sessionStorage.setItem(TAB_SUB_KEY, JSON.stringify({ v: 1, map: Object.fromEntries(tabSubMem) }))
  } catch {
    // 忽略
  }
}

export function recallTabRoute(scopeKey: string, tab: string): string | undefined {
  loadTabSubs()
  return tabSubMem.get(`${scopeKey}::${tab}`)
}

// 轻量安全 UI 状态（如需求池选中的状态页签、工作台分段），按空间隔离保存在 sessionStorage
const PAGE_STATE_KEY = 'ks.m2.pagestate.v1'
const pageStateMem = new Map<string, string>()
let pageStateLoaded = false

function loadPageStates() {
  if (pageStateLoaded) return
  pageStateLoaded = true
  try {
    const raw = sessionStorage.getItem(PAGE_STATE_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw) as { v?: number; map?: Record<string, string> }
    if (parsed?.v !== 1 || !parsed.map) return
    for (const [k, v] of Object.entries(parsed.map)) {
      if (typeof v === 'string' && v.length <= 64) pageStateMem.set(k, v)
    }
  } catch {
    // 忽略
  }
}

export function savePageState(key: string, value: string) {
  loadPageStates()
  if (value.length > 64) return
  pageStateMem.set(key, value)
  try {
    if (pageStateMem.size > 60) {
      const keep = [...pageStateMem.entries()].slice(-60)
      pageStateMem.clear()
      for (const [k, v] of keep) pageStateMem.set(k, v)
    }
    sessionStorage.setItem(PAGE_STATE_KEY, JSON.stringify({ v: 1, map: Object.fromEntries(pageStateMem) }))
  } catch {
    // 忽略
  }
}

export function loadPageState(key: string): string | undefined {
  loadPageStates()
  return pageStateMem.get(key)
}
