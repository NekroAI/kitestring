import type { Device, DeviceToolConfig, DeviceToolInfo, Session } from '../api/client'

export type AutoTool = 'agy' | 'codex' | 'claude'

export const AUTO_TOOLS: readonly AutoTool[] = ['agy', 'codex', 'claude']
export const DEFAULT_MAX_CONCURRENT = 3
export const MIN_MAX_CONCURRENT = 1
export const MAX_MAX_CONCURRENT = 32

export function toolLabel(tool: string): string {
  switch (tool.trim().toLowerCase()) {
    case 'agy':
      return 'Antigravity'
    case 'codex':
      return 'Codex'
    case 'claude':
      return 'Claude Code'
    default:
      return tool || 'Antigravity'
  }
}

export function defaultToolAutoEnabled(tool: string): boolean {
  return tool.trim().toLowerCase() === 'agy'
}

export function effectiveToolAutoEnabled(tool: string, cfg?: DeviceToolConfig | null): boolean {
  const k = tool.trim().toLowerCase()
  if (k === 'claude') return false
  const user = cfg?.tools?.[k]
  if (user && typeof user.auto_enabled === 'boolean') return user.auto_enabled
  return defaultToolAutoEnabled(k)
}

export function effectiveToolAuthState(
  tool: string,
  info?: DeviceToolInfo | null,
  cfg?: DeviceToolConfig | null,
): { state: 'logged_in' | 'logged_out' | 'unknown'; source: 'auto' | 'manual' } {
  const k = tool.trim().toLowerCase()
  const manual = cfg?.tools?.[k]?.manual_auth_state
  if (manual === 'logged_in' || manual === 'logged_out') {
    return { state: manual, source: 'manual' }
  }
  if (info && (info.auth_state === 'logged_in' || info.auth_state === 'logged_out' || info.auth_state === 'unknown')) {
    return { state: info.auth_state, source: info.auth_source || 'auto' }
  }
  return { state: 'unknown', source: 'auto' }
}

export function effectiveMaxConcurrent(cfg?: DeviceToolConfig | null): number {
  const v = cfg?.max_concurrent ?? 0
  if (!v || v < MIN_MAX_CONCURRENT) return DEFAULT_MAX_CONCURRENT
  if (v > MAX_MAX_CONCURRENT) return MAX_MAX_CONCURRENT
  return Math.round(v)
}

export function deviceToolInfo(d: Device, tool: string): DeviceToolInfo | undefined {
  const k = tool.trim().toLowerCase()
  return (d.tools ?? []).find((x) => x.tool === k)
}

export type ReadinessKind =
  | 'ready'
  | 'observe'
  | 'revoked'
  | 'offline'
  | 'old'
  | 'off'
  | 'not_installed'
  | 'low_version'
  | 'logged_out'
  | 'unknown_auth'

export type DeviceToolReadiness = {
  ready: boolean
  kind: ReadinessKind
  reason: string
}

// 与后端 internal/hub/session_start.go checkDeviceToolReady 保持同一口径。
export function checkDeviceToolReady(d: Device, tool: string): DeviceToolReadiness {
  const k = tool.trim().toLowerCase()
  if (k === 'claude') {
    return { ready: false, kind: 'observe', reason: '仅观察，不支持自动开启' }
  }
  if (d.revoked) {
    return { ready: false, kind: 'revoked', reason: '设备已移除' }
  }
  if (!d.online) {
    return { ready: false, kind: 'offline', reason: '设备当前离线' }
  }
  if (!d.supports_auto_session) {
    return { ready: false, kind: 'old', reason: '设备版本较旧，更新后可用' }
  }
  if (!effectiveToolAutoEnabled(k, d.tool_config)) {
    return { ready: false, kind: 'off', reason: '未开启自动开启' }
  }
  const info = deviceToolInfo(d, k)
  if (info) {
    if (!info.installed) {
      return { ready: false, kind: 'not_installed', reason: `未安装 ${toolLabel(k)}` }
    }
    if (!info.min_version_ok) {
      return { ready: false, kind: 'low_version', reason: `${toolLabel(k)} 版本过低` }
    }
    const auth = effectiveToolAuthState(k, info, d.tool_config)
    if (auth.state === 'logged_out') {
      return { ready: false, kind: 'logged_out', reason: '未登录' }
    }
    if (auth.state !== 'logged_in') {
      return { ready: false, kind: 'unknown_auth', reason: '登录状态未知' }
    }
  } else {
    const auth = effectiveToolAuthState(k, null, d.tool_config)
    if (auth.state === 'logged_out') {
      return { ready: false, kind: 'logged_out', reason: '未登录' }
    }
  }
  return { ready: true, kind: 'ready', reason: '' }
}

// 按 D-11072 #2 解析默认目标设备：只选本项目主调度所在设备，不隐式漂移到其他设备。
export function resolvePmDevice(
  projectId: string | undefined,
  sessions: readonly Session[],
  devices: readonly Device[],
): { device?: Device; reason?: string } {
  if (!projectId) {
    return { reason: '未选择项目，无法自动选定主调度所在设备' }
  }
  const pmList = sessions
    .filter((s) => s.project_id === projectId && s.role === 'pm')
    .sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))
  const activePm = pmList.find((s) => s.state !== 'ended' && s.state !== 'lost') ?? pmList[0]
  if (!activePm?.device_id) {
    return { reason: '当前项目暂无主调度会话，请明确指定设备' }
  }
  const dev = devices.find((d) => d.id === activePm.device_id)
  if (!dev) {
    return { reason: '主调度所在设备不可用，请明确指定设备' }
  }
  return { device: dev }
}

// 查找项目可用于快速自动开启评审的设备：优先主调度所在设备（若就绪），其次任意就绪的 Antigravity / Codex 设备。
export function pickQuickReviewerTarget(
  projectId: string | undefined,
  sessions: readonly Session[],
  devices: readonly Device[],
): { device: Device; tool: 'agy' | 'codex' } | null {
  const pm = resolvePmDevice(projectId, sessions, devices).device
  if (pm) {
    for (const tool of ['agy', 'codex'] as const) {
      if (checkDeviceToolReady(pm, tool).ready) return { device: pm, tool }
    }
  }
  for (const tool of ['agy', 'codex'] as const) {
    const found = devices.find((d) => !d.revoked && checkDeviceToolReady(d, tool).ready)
    if (found) return { device: found, tool }
  }
  return null
}

// 生成手动开启步骤提示语（供 Claude Code、禁止自动开启的项目或开关关闭时使用）。
export function manualJoinPhrase(role: string, projectName: string, task?: string): string {
  const proj = projectName || '本项目'
  const roleMap: Record<string, string> = {
    pm: '主调度',
    aide: '主助理',
    dev: '开发',
    reviewer: '评审',
    advisor: '顾问',
    lite: '轻接入',
  }
  const roleLabel = roleMap[role]
  const base = roleLabel
    ? `连接到纸鸢，做「${proj}」的${roleLabel}（运行 ks role ${role}）`
    : `连接到纸鸢，接入项目「${proj}」`
  const trimmed = task?.trim()
  return trimmed ? `${base}\n任务：${trimmed}` : base
}

export function manualStartCommand(tool: string, role: string, projectName: string, task?: string): string {
  const phrase = manualJoinPhrase(role, projectName, task)
  const k = tool.trim().toLowerCase()
  const escaped = phrase.replace(/"/g, '\\"')
  if (k === 'claude') return `claude "${escaped}"`
  if (k === 'codex') return `codex "${escaped}"`
  if (k === 'agy') return `agy -i "${escaped}"`
  return phrase
}
