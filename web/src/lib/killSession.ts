// 远程结束会话的纯逻辑（R-592 / D-9932 / D-9947），抽离到 lib 便于单测。

export type KillMode = 'graceful' | 'immediate'

export interface KillSessionLike {
  state: string
  background?: boolean
  tool: string
  client?: string
  parked?: boolean
  offline_at?: string | null
  retired_at?: string | null
  stopped_at?: string | null
  kill_after_stop?: boolean
  remote_kill?: boolean
  remote_kill_reason?: string
  remote_kill_terminal?: boolean
  remote_kill_bg_count?: number
  terminal_count?: number
  requirements?: Array<{ code: string; title: string; status: string }>
}

export interface KillResultLike {
  result: string
  message: string
  detail?: string
  terminal?: string
  terminal_detail?: string
  bg_total?: number
  bg_killed?: number
  bg_remain?: number
  bg_detail?: string
}

// canShowKill：未结束且非后台占位的会话在菜单里显示「结束」项（不支持或离线时置灰并写明原因）。
export function canShowKill(s: Pick<KillSessionLike, 'state' | 'background'>): boolean {
  return s.state !== 'ended' && !s.background
}

// killDisabledReason：不可远程结束时返回展示在菜单项下的置灰文案；可执行时返回 null。
export function killDisabledReason(
  s: Pick<KillSessionLike, 'state' | 'remote_kill' | 'remote_kill_reason'>,
  labels: { unsupported: string; offlineReason: string },
): string | null {
  if (s.remote_kill) return null
  const reason = (s.remote_kill_reason ?? '').trim()
  if (reason === '设备离线' || s.state === 'lost') return labels.offlineReason
  if (reason && reason !== labels.unsupported) return reason
  return labels.unsupported
}

// defaultKillMode：正在运行或待命中的会话默认「收尾后结束」，空闲 / 已下线 / 已预约收尾后结束时默认「立即结束」。
export function defaultKillMode(s: Pick<KillSessionLike, 'state' | 'parked' | 'offline_at' | 'retired_at' | 'kill_after_stop'>): KillMode {
  if (s.kill_after_stop || s.offline_at || s.retired_at) return 'immediate'
  if (s.state === 'running' || s.state === 'background' || s.state === 'waiting_approval' || s.state === 'waiting_answer' || s.parked) {
    return 'graceful'
  }
  return 'immediate'
}

export function activeKillReqs(s: Pick<KillSessionLike, 'requirements'>) {
  return (s.requirements ?? []).filter((r) => r.status === 'in_progress' || r.status === 'review' || r.status === 'blocked')
}

export function killBgCount(s: Pick<KillSessionLike, 'remote_kill_bg_count'>): number {
  return Math.max(0, s.remote_kill_bg_count ?? 0)
}

export function killHarnessLabel(
  s: Pick<KillSessionLike, 'tool' | 'client'>,
  toolNames: Record<string, string>,
  cliFmt: (name: string) => string,
): string {
  const base = toolNames[s.tool] ?? s.tool
  const client = (s.client ?? '').trim().toLowerCase()
  if (s.tool === 'agy' && client === 'cli') return cliFmt(base)
  return base
}

export function formatKillToast(res: KillResultLike): { title: string; description?: string } {
  const extras = [res.bg_detail, res.terminal_detail].map((x) => (x ?? '').trim()).filter(Boolean)
  return {
    title: res.message,
    description: extras.length ? extras.join('；') : undefined,
  }
}
