import type { Device, Schemas, Session, StartSessionResp } from '../api/client'

export type AutoTool = 'agy' | 'codex' | 'claude'
export type HarnessStatus = Schemas['HarnessStatus']
export type RexInfo = Schemas['RexInfo']
export type RexInstallState = Schemas['RexInstallState']
export type DeviceToolPatch = Schemas['DeviceToolPatchBody']

// 新建会话面板里工具的排列（Antigravity 在前，沿用原顺序）
export const AUTO_TOOLS: readonly AutoTool[] = ['agy', 'codex', 'claude']
// 「设置 → 设备」里三行工具的排列
export const HARNESS_TOOL_ORDER: readonly AutoTool[] = ['claude', 'codex', 'agy']
export const DEFAULT_MAX_CONCURRENT = 3
export const MIN_MAX_CONCURRENT = 1
export const MAX_MAX_CONCURRENT = 32
export const MIN_CODEX_AUTO_COMPACT_LIMIT = 1000
export const MAX_CODEX_AUTO_COMPACT_LIMIT = 10_000_000

export type CodexAutoCompactParseResult =
  | { ok: true; value: number }
  | { ok: false; code: 'format' | 'fraction' | 'range' }

// 与后端 protocol.ParseCodexAutoCompactTokenLimit 保持一致：
// 留空返回 0（沿用本机默认）；支持 250k、250K、250000、250,000、0.25m 等格式；非法或超范围明确报错。
export function parseCodexAutoCompactLimit(raw: string): CodexAutoCompactParseResult {
  const trimmed = raw.trim()
  if (trimmed === '') return { ok: true, value: 0 }
  const cleaned = trimmed.replace(/[,_]/g, '').trim()
  if (!cleaned) return { ok: false, code: 'format' }

  let mult = 1
  let body = cleaned
  const last = cleaned[cleaned.length - 1]
  if (last === 'k' || last === 'K') {
    mult = 1000
    body = cleaned.slice(0, -1).trim()
  } else if (last === 'm' || last === 'M') {
    mult = 1_000_000
    body = cleaned.slice(0, -1).trim()
  }
  if (!body || body.startsWith('+') || body.startsWith('-')) return { ok: false, code: 'format' }

  let total: number
  if (body.includes('.')) {
    if (mult === 1) return { ok: false, code: 'format' }
    const parts = body.split('.')
    if (parts.length !== 2 || !/^\d+$/.test(parts[0]) || !/^\d+$/.test(parts[1])) return { ok: false, code: 'format' }
    const fracTrim = parts[1].replace(/0+$/, '')
    let scale = 1
    for (let i = 0; i < fracTrim.length; i++) {
      scale *= 10
      if (scale > mult) return { ok: false, code: 'fraction' }
    }
    if (mult % scale !== 0) return { ok: false, code: 'fraction' }
    const iv = Number(parts[0])
    const fv = fracTrim ? Number(fracTrim) : 0
    if (!Number.isSafeInteger(iv) || !Number.isSafeInteger(fv)) return { ok: false, code: 'range' }
    total = iv * mult + fv * (mult / scale)
  } else {
    if (!/^\d+$/.test(body)) return { ok: false, code: 'format' }
    const iv = Number(body)
    if (!Number.isSafeInteger(iv)) return { ok: false, code: 'range' }
    total = iv * mult
  }

  if (!Number.isSafeInteger(total) || total < MIN_CODEX_AUTO_COMPACT_LIMIT || total > MAX_CODEX_AUTO_COMPACT_LIMIT) {
    return { ok: false, code: 'range' }
  }
  return { ok: true, value: total }
}

export function formatCodexTokenLimit(n: number): string {
  return n.toLocaleString('en-US')
}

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

export function isAutoTool(tool: string): tool is AutoTool {
  return tool === 'agy' || tool === 'codex' || tool === 'claude'
}

export function effectiveMaxConcurrent(cfg?: Device['tool_config'] | null): number {
  const v = cfg?.max_concurrent ?? 0
  if (!v || v < MIN_MAX_CONCURRENT) return DEFAULT_MAX_CONCURRENT
  if (v > MAX_MAX_CONCURRENT) return MAX_MAX_CONCURRENT
  return Math.round(v)
}

// ---------- 工具状态：一律读 Hub 算好的 device.harness（两个设置入口与新建会话共用这一份） ----------

export type BlockCode =
  | 'unsupported_tool'
  | 'revoked'
  | 'offline'
  | 'old_daemon'
  | 'disabled'
  | 'not_probed'
  | 'not_installed'
  | 'version'
  | 'logged_out'
  | 'auth_unknown'
  | 'rex_not_ready'
  | 'project_disabled'
  | 'quota'

// Hub 没给出这个工具的状态时（老版本 Hub）的兜底：不可用、未检测。
function missingHarness(d: Device, tool: AutoTool): HarnessStatus {
  const offline = d.revoked ? 'revoked' : !d.online ? 'offline' : 'not_probed'
  return {
    tool,
    installed: false,
    version_ok: false,
    probed: false,
    auth_state: 'unknown',
    auth_source: 'auto',
    auto_enabled: false,
    auto_is_default: true,
    auto_compact_enabled: false,
    auto_compact_supported: false,
    codex_full_access: false,
    codex_full_access_supported: false,
    codex_auto_compact_supported: false,
    launch_mode: tool === 'agy' ? 'acp' : tool === 'codex' ? 'exec' : 'rex',
    launch_modes: [],
    launch_mode_set: false,
    needs_rex: tool === 'claude',
    ready: false,
    block: offline,
  }
}

export function deviceHarness(d: Device, tool: string): HarnessStatus {
  const k = tool.trim().toLowerCase()
  const hit = (d.harness ?? []).find((h) => h.tool === k)
  if (hit) return hit
  return missingHarness(d, (isAutoTool(k) ? k : 'agy') as AutoTool)
}

export type DeviceToolReadiness = {
  ready: boolean
  block: BlockCode | ''
  // Hub 写的完整原因；界面上的短说法按 block 取 zh.ts（见 app/deviceHarness.tsx 的 blockText）
  reason: string
  harness: HarnessStatus
}

export function checkDeviceToolReady(d: Device, tool: string): DeviceToolReadiness {
  const h = deviceHarness(d, tool)
  return { ready: !!h.ready, block: h.ready ? '' : ((h.block || 'not_probed') as BlockCode), reason: h.reason ?? '', harness: h }
}

// 「设置 → Harness」默认只列装了这个工具、或为它单独设置过的设备
export function toolShownByDefault(h: HarnessStatus): boolean {
  return (
    h.installed ||
    !h.auto_is_default ||
    !!h.auto_compact_enabled ||
    !!h.codex_full_access ||
    (h.codex_auto_compact_token_limit ?? 0) > 0 ||
    !!h.manual_auth_state ||
    h.launch_mode_set
  )
}

// 登录标记可用的操作：「标为已登录」只在自动检测结果未知时有意义；「标为未登录」随时可收紧；有标记时可恢复自动检测。
export function authActions(h: HarnessStatus): { markIn: boolean; markOut: boolean; restore: boolean } {
  return {
    markIn: h.auth_source === 'auto' && h.auth_state === 'unknown',
    markOut: h.manual_auth_state !== 'logged_out',
    restore: !!h.manual_auth_state,
  }
}

// 不能开启时给出的下一步
export type NextStep = 'rex' | 'enable' | 'probe' | 'probe_mark' | 'none'

export function nextStep(h: HarnessStatus): NextStep {
  if (h.ready) return 'none'
  switch (h.block) {
    case 'rex_not_ready':
      return 'rex'
    case 'disabled':
      return 'enable'
    case 'auth_unknown':
      return 'probe_mark'
    case 'not_probed':
    case 'not_installed':
    case 'version':
    case 'logged_out':
      return 'probe'
    default:
      return 'none'
  }
}

// ---------- Rex ----------

export type RexAction = 'install' | 'start_server'
export type RexDisabled = '' | 'offline' | 'old' | 'not_installable' | 'busy'
export type RexView = {
  state: RexInfo['state'] | 'unknown'
  ready: boolean
  busy: boolean
  action: RexAction | null
  disabled: RexDisabled
  install?: RexInstallState
  result: 'done' | 'partial' | 'failed' | null
  // 这台设备上有工具按 Rex 终端开启、且允许了自动开启
  needed: boolean
  windows: boolean
}

const BUSY_PHASES = new Set(['queued', 'downloading', 'verifying', 'installing', 'starting'])

export function rexView(d: Device): RexView {
  const rex = d.rex
  const install = rex?.install
  const busy = rex?.state === 'installing' || (!!install && BUSY_PHASES.has(install.phase))
  const state: RexView['state'] = busy ? 'installing' : (rex?.state ?? 'unknown')
  let action: RexAction | null = null
  if (state === 'not_installed') action = 'install'
  else if (state === 'server_stopped' || state === 'unreachable') action = 'start_server'
  else if (state === 'installing' && install?.action === 'start_server') action = 'start_server'
  else if (state === 'installing') action = 'install'
  let disabled: RexDisabled = ''
  if (busy) disabled = 'busy'
  else if (!d.online) disabled = 'offline'
  else if (!d.supports_rex_install) disabled = 'old'
  else if (action === 'install' && rex && !rex.installable) disabled = 'not_installable'
  const phase = install?.phase
  const result = phase === 'done' || phase === 'partial' || phase === 'failed' ? phase : null
  const plat = (rex?.platform || d.platform || '').toLowerCase()
  const needed = (d.harness ?? []).some((h) => h.needs_rex && h.auto_enabled)
  return { state, ready: state === 'ready', busy, action, disabled, install, result, needed, windows: plat.startsWith('windows') }
}

// ---------- 设备对象替换：PATCH / 安装返回新的设备后，两个设置入口读到的是同一份 ----------

export function replaceDevice<T extends { id: string }>(list: readonly T[] | null | undefined, next: T): T[] | null | undefined {
  if (!list) return list
  let hit = false
  const out = list.map((d) => {
    if (d.id !== next.id) return d
    hit = true
    return next
  })
  return hit ? out : list.slice()
}

// ---------- 新建会话：设备与工具 ----------

// 设备上默认选哪个工具：先挑能开启的，再挑装了的；都没有时不预选（不固定选中未安装的 Antigravity）。
export function defaultToolFor(d: Device | undefined): AutoTool | '' {
  if (!d) return ''
  for (const tool of AUTO_TOOLS) if (deviceHarness(d, tool).ready) return tool
  for (const tool of AUTO_TOOLS) if (deviceHarness(d, tool).installed) return tool
  return ''
}

export type DrawerPick = { tool: AutoTool | ''; toolExplicit: boolean; cwd: string; model: string }

// 切换设备：工具若是你明确选的就保留（不可用时界面写明原因），否则按新设备重新挑；
// 目录和模型不带到另一台设备（绝对路径因设备而异）。
export function onDeviceSwitch(prev: DrawerPick, next: Device | undefined): DrawerPick {
  const tool = prev.toolExplicit && prev.tool ? prev.tool : defaultToolFor(next)
  return { tool, toolExplicit: prev.toolExplicit && !!prev.tool, cwd: '', model: '' }
}

// 新建会话里设备按可用排在前面，同等时保持原顺序
export function sortDevicesForTool(devices: readonly Device[], tool: AutoTool | ''): Device[] {
  if (!tool) return devices.slice()
  return devices
    .map((d, i) => ({ d, i, r: deviceHarness(d, tool).ready ? 0 : 1 }))
    .sort((a, b) => a.r - b.r || a.i - b.i)
    .map((x) => x.d)
}

// 开启后的反馈
export type StartFeedback =
  | { kind: 'pending'; code: string }
  | { kind: 'online'; device: string; sessionKey?: string }
  | { kind: 'terminal'; device: string; terminal: string }
  | { kind: 'needs_user'; device: string; terminal: string; message: string }
  | { kind: 'failed'; device: string; message: string }
  | { kind: 'accepted'; device: string; sessionKey?: string }

export function startFeedback(res: StartSessionResp, fallbackDevice = ''): StartFeedback {
  const device = res.device_name || fallbackDevice
  if (res.status === 'pending_approval') return { kind: 'pending', code: res.decision_code || '' }
  const stage = res.stage || (res.online ? 'online' : '')
  if (stage === 'online' || res.online) return { kind: 'online', device, sessionKey: res.session_key }
  if (stage === 'terminal_created') return { kind: 'terminal', device, terminal: res.terminal || '' }
  if (stage === 'needs_user') return { kind: 'needs_user', device, terminal: res.terminal || '', message: res.message || '' }
  if (stage === 'failed') return { kind: 'failed', device, message: res.message || '' }
  return { kind: 'accepted', device, sessionKey: res.session_key }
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

// 生成手动开启步骤提示语（供禁止自动开启的项目、或设备上暂不能自动开启时使用）。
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
