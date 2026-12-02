export const RELAY_EXEMPT_PRESETS = [2, 4, 8, 12, 24] as const

export type RelayExemptSessionLike = {
  state: string
  tool: string
  role?: string | null
  project_id?: string | null
  stopped_at?: string | null
  offline_at?: string | null
  retired_at?: string | null
  done_at?: string | null
  background?: boolean
  relay_exempt_until?: string | null
}

export const canRelayExempt = (s: RelayExemptSessionLike) =>
  s.state !== 'ended' && s.tool !== 'dsh' && !s.stopped_at && !s.offline_at && !s.retired_at && !s.background

export const relayExemptActive = (s: RelayExemptSessionLike, now = Date.now()) =>
  s.state !== 'ended' && !s.stopped_at && !s.offline_at && !s.retired_at && !!s.relay_exempt_until && Date.parse(s.relay_exempt_until) > now

// 无主调度项目（或目标即为主调度自身 / 无项目会话）由用户在网页发起卡边界干净换班（R-437）。
export const canWebFreshRelay = (s: RelayExemptSessionLike, hasLiveProjectPM: boolean) =>
  s.state !== 'ended' &&
  s.state !== 'lost' &&
  s.tool !== 'dsh' &&
  !s.stopped_at &&
  !s.offline_at &&
  !s.retired_at &&
  !s.done_at &&
  !s.background &&
  (!s.project_id || s.role === 'pm' || !hasLiveProjectPM)
