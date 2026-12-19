import type { Schemas, Session } from '../api/client.ts'
import { displayState } from './sessionState.ts'
import { composerShowsCapNotice, isDeviceOfflineCap, type DeliveryCap } from './workspace.ts'

// 会话状态与投递事实统一选择器（#24 / 评审选择二）：
// 将「目标与生命周期 / 阻塞与异常 / 当前可信活动 / 下一条投递预期 / 列表角标优先级」拆成清晰维度，
// 顶栏、侧栏、对话流与输入区消费同一份派生事实，杜绝「等待授权却亮绿色当前步骤 Bash」「离线却显运行中」。

export type ListBadgeKind = 'offline' | 'waiting' | 'compacting' | 'running' | 'parked' | 'none'

export type BlockingKind =
  | 'waiting_approval'
  | 'waiting_answer'
  | 'device_offline'
  | 'compacting'
  | 'lost'
  | 'none'

export type LiveActivityFact =
  | { kind: 'tool'; tool: string; since?: string; toolAt?: string }
  | { kind: 'turn'; since?: string }
  | null

export type WorkspaceStatusFacts = {
  displayState: string
  isEnded: boolean
  isRetired: boolean
  isDeviceOffline: boolean
  isCompacting: boolean
  isWaitingApproval: boolean
  isWaitingAnswer: boolean
  isLost: boolean
  /** 仅在明确运行中且无阻塞/离线/压缩时为真（绝不把 waiting_approval / waiting_answer 混入运行态）。 */
  isActivelyRunning: boolean
  /** 主阻塞或异常类别（按优先级派生，同时保留上述布尔字段供并存异常分别提示）。 */
  primaryBlocker: BlockingKind
  /** 列表头像角标（优先级：离线 > 等待授权/回答 > 压缩中 > 运行中 > 待命）。 */
  listBadge: ListBadgeKind
  /** 可信当前活动：等待授权、等待回答、设备离线、压缩中、已结束一律为 null，不因旧 last_tool 假报正在执行。 */
  liveActivity: LiveActivityFact
  /** 是否在底部输入区展示下一条投递预期（常态立即送达时不占行）。 */
  showCapNotice: boolean
  cap: DeliveryCap | undefined
}

export function selectWorkspaceStatus(
  s: Session,
  opts?: { activeTurnStart?: string; hasOpenTurn?: boolean },
): WorkspaceStatusFacts {
  const ds = displayState(s)
  const isEnded = ds === 'ended' || s.state === 'ended'
  const isRetired = !!s.retired_at
  const isDeviceOffline = isDeviceOfflineCap(s)
  const compactStatus = s.compact && s.compact.status !== 'recovered' ? s.compact.status : ''
  const isCompacting = compactStatus === 'running' || compactStatus === 'confirmed'
  const isWaitingApproval = !isEnded && ds === 'waiting_approval'
  const isWaitingAnswer = !isEnded && ds === 'waiting_answer'
  const isLost = !isEnded && ds === 'lost'

  // 严格区分“真正正在执行”与“等待授权/等待回答/离线/压缩中”（#24）
  const isActivelyRunning =
    !isEnded &&
    !isDeviceOffline &&
    !isCompacting &&
    !isWaitingApproval &&
    !isWaitingAnswer &&
    !isLost &&
    (ds === 'running' || ds === 'background')

  let primaryBlocker: BlockingKind = 'none'
  if (isDeviceOffline) primaryBlocker = 'device_offline'
  else if (isWaitingApproval) primaryBlocker = 'waiting_approval'
  else if (isWaitingAnswer) primaryBlocker = 'waiting_answer'
  else if (isCompacting) primaryBlocker = 'compacting'
  else if (isLost) primaryBlocker = 'lost'

  // 列表角标严格优先级：设备离线/失联/下线 > 等待处理 > 压缩中 > 运行中 > 待命（#24）
  let listBadge: ListBadgeKind = 'none'
  if (isDeviceOffline || isLost || ds === 'offline') listBadge = 'offline'
  else if (isWaitingApproval || isWaitingAnswer) listBadge = 'waiting'
  else if (isCompacting) listBadge = 'compacting'
  else if (isActivelyRunning) listBadge = 'running'
  else if (!isEnded && ds === 'parked') listBadge = 'parked'

  // B9 / #24：只有真正可信运行态才派生当前活动，并严格排除早于当前开放轮次的陈旧 last_tool_at；
  // PreToolUse 不含结束生命周期，计时仅绑定可靠的本轮起始或状态起始，绝不显示「上轮旧命令 3d」。
  let liveActivity: LiveActivityFact = null
  if (isActivelyRunning) {
    const toolName = s.last_tool?.trim()
    const toolAtMs = s.last_tool_at ? Date.parse(s.last_tool_at) : Number.NaN
    const turnStartMs = opts?.activeTurnStart ? Date.parse(opts.activeTurnStart) : Number.NaN
    const stateSinceMs = s.state_since ? Date.parse(s.state_since) : Number.NaN
    const minValidMs = Number.isFinite(turnStartMs)
      ? turnStartMs - 2000
      : Number.isFinite(stateSinceMs)
        ? stateSinceMs - 2000
        : Number.NaN
    const toolBelongsToCurrentTurn =
      !!toolName &&
      Number.isFinite(toolAtMs) &&
      (!Number.isFinite(minValidMs) || toolAtMs >= minValidMs)

    const reliableSince = opts?.activeTurnStart || s.state_since || undefined
    if (toolBelongsToCurrentTurn) {
      liveActivity = {
        kind: 'tool',
        tool: toolName,
        since: reliableSince,
        toolAt: s.last_tool_at || undefined,
      }
    } else if (opts?.hasOpenTurn || reliableSince) {
      liveActivity = { kind: 'turn', since: reliableSince }
    }
  }

  return {
    displayState: ds,
    isEnded,
    isRetired,
    isDeviceOffline,
    isCompacting,
    isWaitingApproval,
    isWaitingAnswer,
    isLost,
    isActivelyRunning,
    primaryBlocker,
    listBadge,
    liveActivity,
    showCapNotice: composerShowsCapNotice(s.delivery_cap),
    cap: s.delivery_cap,
  }
}

export type ActiveBgTask = Schemas['RunTask']
