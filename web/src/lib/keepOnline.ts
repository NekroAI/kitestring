export const KEEP_ONLINE_PRESETS = [2, 4, 8, 12, 24] as const

export type KeepOnlineSessionLike = {
  state: string
  tool: string
  stopped_at?: string | null
  offline_at?: string | null
  keep_online_until?: string | null
}

// deadlineTime：按 copywriting.md 3.9 格式化截止时刻——今天「14:05」，今年「11 月 5 日 14:05」，跨年「2025 年 11 月 5 日 14:05」。
export function deadlineTime(iso?: string | null, now = Date.now()): string {
  if (!iso) return ''
  const v = new Date(iso).getTime()
  if (Number.isNaN(v) || v <= 0) return ''
  const d = new Date(v)
  const n = new Date(now)
  const clock = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
  if (d.getFullYear() === n.getFullYear() && d.getMonth() === n.getMonth() && d.getDate() === n.getDate()) return clock
  if (d.getFullYear() === n.getFullYear()) return `${d.getMonth() + 1} 月 ${d.getDate()} 日 ${clock}`
  return `${d.getFullYear()} 年 ${d.getMonth() + 1} 月 ${d.getDate()} 日 ${clock}`
}

export const canKeepOnline = (s: KeepOnlineSessionLike) => s.state !== 'ended' && s.tool !== 'dsh' && !s.stopped_at && !s.offline_at

export const keepOnlineActive = (s: KeepOnlineSessionLike, now = Date.now()) =>
  s.state !== 'ended' && !s.stopped_at && !s.offline_at && !!s.keep_online_until && Date.parse(s.keep_online_until) > now
