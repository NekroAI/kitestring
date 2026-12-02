// Harness 配置元数据、能力矩阵与校验/合并工具（R-425）。
// 纯逻辑模块（不依赖 DOM / React），供 HarnessSettings 渲染与单测共用。

export const HARNESS_IDS = ['claude', 'codex', 'agy', 'dsh'] as const
export type HarnessId = (typeof HARNESS_IDS)[number]

export type WaitMode = 'background' | 'foreground' | 'auto'

export type WaitMaxSpec = {
  readonly def: number
  readonly min: number
  readonly max: number
}

export type IdleOfflineSpec = {
  readonly def: number
  readonly min: number
  readonly max: number
}

export type CacheHoldSpec = {
  readonly min: number
  readonly max: number
  // 会话记录本身是否自带缓存档位（例如 Claude Code 通常自带 5 分钟 / 1 小时档位）
  readonly hasNativeTier: boolean
}

export type ContextRelayPolicy = {
  readonly enabled: boolean
  readonly warn: number
  readonly advise: number
  readonly limit: number
}

export type ContextRelaySpec = {
  readonly autoSpawn: boolean
  readonly def: ContextRelayPolicy
}

export type HarnessCapabilities = {
  readonly waitMode: WaitMode
  // 为 null 表示该 Harness 不支持配置单次待命时长（例如 DSH 由插件自动待命）
  readonly waitMax: WaitMaxSpec | null
  // 为 null 表示该 Harness 不适用空等下线（例如 DSH 由插件自动待命，R-436）
  readonly idleOffline: IdleOfflineSpec | null
  readonly cacheHold: CacheHoldSpec
  readonly contextRelay: ContextRelaySpec
}

export type HarnessSpec = {
  readonly id: HarnessId
  readonly capabilities: HarnessCapabilities
}

export type CacheHoldEntry = {
  readonly tool: string
  readonly minutes: number
}

export const CACHE_HOLD_MIN = 1
export const CACHE_HOLD_MAX = 10080
export const CONTEXT_RELAY_MAX = 10_000_000

const DEFAULT_RELAY_THRESHOLDS = { warn: 240_000, advise: 300_000, limit: 400_000 } as const
const DEFAULT_AGY_RELAY_THRESHOLDS = { warn: 150_000, advise: 300_000, limit: 400_000 } as const

const DEFAULT_IDLE_OFFLINE: IdleOfflineSpec = { def: 240, min: 60, max: 1440 } as const

export const HARNESS_SPECS: readonly HarnessSpec[] = [
  {
    id: 'claude',
    capabilities: {
      waitMode: 'background',
      waitMax: { def: 55, min: 5, max: 720 },
      idleOffline: DEFAULT_IDLE_OFFLINE,
      cacheHold: { min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX, hasNativeTier: true },
      contextRelay: { autoSpawn: false, def: { enabled: false, ...DEFAULT_RELAY_THRESHOLDS } },
    },
  },
  {
    id: 'codex',
    capabilities: {
      waitMode: 'foreground',
      waitMax: { def: 480, min: 5, max: 1440 },
      idleOffline: DEFAULT_IDLE_OFFLINE,
      cacheHold: { min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX, hasNativeTier: false },
      contextRelay: { autoSpawn: false, def: { enabled: false, ...DEFAULT_RELAY_THRESHOLDS } },
    },
  },
  {
    id: 'agy',
    capabilities: {
      waitMode: 'background',
      waitMax: { def: 480, min: 5, max: 1440 },
      idleOffline: DEFAULT_IDLE_OFFLINE,
      cacheHold: { min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX, hasNativeTier: false },
      contextRelay: { autoSpawn: true, def: { enabled: true, ...DEFAULT_AGY_RELAY_THRESHOLDS } },
    },
  },
  {
    id: 'dsh',
    capabilities: {
      waitMode: 'auto',
      waitMax: null,
      idleOffline: null,
      cacheHold: { min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX, hasNativeTier: false },
      contextRelay: { autoSpawn: false, def: { enabled: false, ...DEFAULT_RELAY_THRESHOLDS } },
    },
  },
] as const

const HARNESS_SET = new Set<string>(HARNESS_IDS)
const HARNESS_BY_ID = new Map<HarnessId, HarnessSpec>(HARNESS_SPECS.map((s) => [s.id, s]))

export function isHarnessId(id: string): id is HarnessId {
  return HARNESS_SET.has(id)
}

export function harnessSpecOf(id: string): HarnessSpec | undefined {
  return isHarnessId(id) ? HARNESS_BY_ID.get(id) : undefined
}

export function parseStrictInt(raw: string): number | null {
  const s = raw.trim()
  if (!/^\d+$/.test(s)) return null
  const n = Number(s)
  return Number.isSafeInteger(n) ? n : null
}

export type WaitMaxValidation = { ok: true; value: number } | { ok: false; min: number; max: number }

export function validateWaitMax(spec: HarnessSpec, raw: string): WaitMaxValidation | null {
  const lim = spec.capabilities.waitMax
  if (!lim) return null
  const n = parseStrictInt(raw)
  if (n == null || n < lim.min || n > lim.max) return { ok: false, min: lim.min, max: lim.max }
  return { ok: true, value: n }
}

export type IdleOfflineValidation = { ok: true; value: number } | { ok: false; min: number; max: number }

export function validateIdleOffline(spec: HarnessSpec, raw: string): IdleOfflineValidation | null {
  const lim = spec.capabilities.idleOffline
  if (!lim) return null
  const n = parseStrictInt(raw)
  if (n == null || n < lim.min || n > lim.max) return { ok: false, min: lim.min, max: lim.max }
  return { ok: true, value: n }
}

export type CacheHoldValidation = { ok: true; value: number | undefined } | { ok: false; min: number; max: number }

export function validateCacheHold(raw: string, spec: CacheHoldSpec = { min: CACHE_HOLD_MIN, max: CACHE_HOLD_MAX, hasNativeTier: false }): CacheHoldValidation {
  if (raw.trim() === '') return { ok: true, value: undefined }
  const n = parseStrictInt(raw)
  if (n == null || n < spec.min || n > spec.max) return { ok: false, min: spec.min, max: spec.max }
  return { ok: true, value: n }
}

export function serverWaitMaxOf(spec: HarnessSpec, waitMaxByTool?: Record<string, number>): number | undefined {
  const lim = spec.capabilities.waitMax
  if (!lim) return undefined
  const v = waitMaxByTool?.[spec.id]
  return typeof v === 'number' && v > 0 ? v : lim.def
}

export function serverIdleOfflineOf(spec: HarnessSpec, idleOfflineByTool?: Record<string, number>): number | undefined {
  const lim = spec.capabilities.idleOffline
  if (!lim) return undefined
  const v = idleOfflineByTool?.[spec.id]
  return typeof v === 'number' && v > 0 ? v : lim.def
}

export function cacheHoldMapOf(holds?: readonly CacheHoldEntry[] | null): Record<string, number> {
  const out: Record<string, number> = {}
  for (const h of holds ?? []) {
    const key = h.tool.trim()
    if (key && h.minutes > 0) out[key] = h.minutes
  }
  return out
}

// 兼容历史或自定义来源：返回存在于 /api/cache-holds 但不在内置 4 个 Harness 中的来源名。
export function extraCacheHoldTools(data?: { tools?: readonly string[] | null; holds?: readonly CacheHoldEntry[] | null } | null): string[] {
  const seen = new Set<string>()
  for (const t of data?.tools ?? []) {
    const k = t.trim()
    if (k && !HARNESS_SET.has(k)) seen.add(k)
  }
  for (const h of data?.holds ?? []) {
    const k = h.tool.trim()
    if (k && !HARNESS_SET.has(k)) seen.add(k)
  }
  return [...seen].sort()
}

// 合并单个或多个来源的缓存保留时长，避免保存一个 Harness 卡片时误清空其他来源。
export function mergeCacheHolds(existing: readonly CacheHoldEntry[], patch: Record<string, number | undefined>): { tool: string; minutes: number }[] {
  const map = new Map<string, number>()
  for (const h of existing) {
    const k = h.tool.trim()
    if (k && h.minutes > 0) map.set(k, h.minutes)
  }
  for (const [rawKey, val] of Object.entries(patch)) {
    const k = rawKey.trim()
    if (!k) continue
    if (val == null || val <= 0) map.delete(k)
    else map.set(k, Math.min(CACHE_HOLD_MAX, Math.max(CACHE_HOLD_MIN, Math.round(val))))
  }
  return [...map.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([tool, minutes]) => ({ tool, minutes }))
}

// 构造提交给 PUT /api/settings 的 wait_max_by_tool，保留其他支持工具的当前/默认值。
export function mergeWaitMaxPatch(current: Record<string, number> | undefined, id: HarnessId, value: number): Record<string, number> {
  const next: Record<string, number> = {}
  for (const spec of HARNESS_SPECS) {
    if (!spec.capabilities.waitMax) continue
    next[spec.id] = spec.id === id ? value : (serverWaitMaxOf(spec, current) ?? spec.capabilities.waitMax.def)
  }
  return next
}

// 构造提交给 PUT /api/settings 的 idle_offline_by_tool，保留其他支持工具的当前/默认值（R-436）。
export function mergeIdleOfflinePatch(current: Record<string, number> | undefined, id: HarnessId, value: number): Record<string, number> {
  const next: Record<string, number> = {}
  for (const spec of HARNESS_SPECS) {
    if (!spec.capabilities.idleOffline) continue
    next[spec.id] = spec.id === id ? value : (serverIdleOfflineOf(spec, current) ?? spec.capabilities.idleOffline.def)
  }
  return next
}

export function isHarnessCardDirty(
  spec: HarnessSpec,
  draft: { waitMax: string; idleOffline?: string; cacheHold: string },
  server: { waitMax?: number; idleOffline?: number; cacheHold?: number },
): boolean {
  if (spec.capabilities.waitMax) {
    const curWait = server.waitMax ?? spec.capabilities.waitMax.def
    const parsedWait = parseStrictInt(draft.waitMax)
    if (parsedWait !== curWait) return true
  }
  if (spec.capabilities.idleOffline && draft.idleOffline !== undefined) {
    const curIdle = server.idleOffline ?? spec.capabilities.idleOffline.def
    const parsedIdle = parseStrictInt(draft.idleOffline)
    if (parsedIdle !== curIdle) return true
  }
  const curHold = server.cacheHold
  const holdRes = validateCacheHold(draft.cacheHold, spec.capabilities.cacheHold)
  if (!holdRes.ok) return true
  return holdRes.value !== curHold
}

export type ContextRelayDraft = {
  enabled: boolean
  warn: string
  advise: string
  limit: string
}

export type ContextRelayValidation =
  | { ok: true; value: ContextRelayPolicy }
  | { ok: false; code: 'positive' | 'order' | 'max' }

export function serverContextRelayOf(spec: HarnessSpec, byTool?: Record<string, ContextRelayPolicy>): ContextRelayPolicy {
  const cur = byTool?.[spec.id]
  if (cur && cur.warn > 0 && cur.advise > cur.warn && cur.limit > cur.advise) {
    return { enabled: !!cur.enabled, warn: cur.warn, advise: cur.advise, limit: cur.limit }
  }
  return spec.capabilities.contextRelay.def
}

export function validateContextRelay(draft: ContextRelayDraft): ContextRelayValidation {
  const warn = parseStrictInt(draft.warn)
  const advise = parseStrictInt(draft.advise)
  const limit = parseStrictInt(draft.limit)
  if (warn == null || advise == null || limit == null || warn <= 0 || advise <= 0 || limit <= 0) {
    return { ok: false, code: 'positive' }
  }
  if (limit > CONTEXT_RELAY_MAX) {
    return { ok: false, code: 'max' }
  }
  if (!(warn < advise && advise < limit)) {
    return { ok: false, code: 'order' }
  }
  return { ok: true, value: { enabled: draft.enabled, warn, advise, limit } }
}

export function mergeContextRelayPatch(
  current: Record<string, ContextRelayPolicy> | undefined,
  id: HarnessId,
  value: ContextRelayPolicy,
): Record<string, ContextRelayPolicy> {
  const next: Record<string, ContextRelayPolicy> = {}
  for (const spec of HARNESS_SPECS) {
    next[spec.id] = spec.id === id ? value : serverContextRelayOf(spec, current)
  }
  return next
}

export function isContextRelayDirty(draft: ContextRelayDraft, server: ContextRelayPolicy): boolean {
  if (draft.enabled !== server.enabled) return true
  const res = validateContextRelay(draft)
  if (!res.ok) return true
  return res.value.warn !== server.warn || res.value.advise !== server.advise || res.value.limit !== server.limit
}
