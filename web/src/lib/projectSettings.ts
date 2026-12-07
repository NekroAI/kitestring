// 项目设置里的「开发待命超时」与「空等下线」开关及数值解析（R-475 / D-6559 / R-687）。

export type IdleTogglePatch = {
  dev_idle_enabled: boolean
  dev_idle_auto_stop?: boolean
  dev_idle_minutes?: number
  idle_offline_enabled: boolean
  idle_offline_minutes?: number
}

export function clampDevIdleMinutes(raw: string): number {
  return Math.min(720, Math.max(5, Math.round(Number(raw)) || 30))
}

export function parseIdleOfflineMinutes(raw: string): { ok: true; value: number } | { ok: false } {
  const trimmed = raw.trim()
  if (trimmed === '') return { ok: true, value: 0 }
  if (!/^\d+$/.test(trimmed)) return { ok: false }
  const n = Math.round(Number(trimmed))
  if (!Number.isFinite(n) || n < 60 || n > 1440) return { ok: false }
  return { ok: true, value: n }
}

// buildIdleTogglePatch 生成提交给 PUT /api/projects/{id} 的两项超时配置：
// 开关关闭时省略分钟数与自动结束子开关，保留服务端原有的自定义设置不丢失；且关闭态不因输入框中的非法草稿阻塞保存。
export function buildIdleTogglePatch(input: {
  devIdleEnabled: boolean
  devIdleAutoStop?: boolean
  devIdleRaw: string
  idleOfflineEnabled: boolean
  idleOfflineRaw: string
}): { ok: true; patch: IdleTogglePatch } | { ok: false; offlineBad: boolean } {
  const offlineRes = parseIdleOfflineMinutes(input.idleOfflineRaw)
  if (input.idleOfflineEnabled && !offlineRes.ok) {
    return { ok: false, offlineBad: true }
  }
  const patch: IdleTogglePatch = {
    dev_idle_enabled: input.devIdleEnabled,
    idle_offline_enabled: input.idleOfflineEnabled,
  }
  if (input.devIdleEnabled) {
    patch.dev_idle_minutes = clampDevIdleMinutes(input.devIdleRaw)
    if (input.devIdleAutoStop !== undefined) {
      patch.dev_idle_auto_stop = input.devIdleAutoStop
    }
  }
  if (input.idleOfflineEnabled && offlineRes.ok) {
    patch.idle_offline_minutes = offlineRes.value
  }
  return { ok: true, patch }
}
