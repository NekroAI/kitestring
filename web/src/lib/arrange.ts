import type { Arrangement } from '../api/client'

export type PendingPhase = { phase: 'wait' | 'send' | string }

/** Compute collapsed/expanded display state for ArrangeStrip without duplicating logic in JSX. */
export function arrangeStripState(
  items: Arrangement[],
  pending: ReadonlyMap<string, PendingPhase>,
  open: boolean,
) {
  // 撤销期走完（已提交或在提交）就在本地离开小条，不等重新取数；提交失败时放回
  const list = items.filter((a) => {
    const e = pending.get(`arrange:${a.code}`)
    return !e || e.phase === 'wait'
  })
  const multi = new Set(list.map((a) => a.project_id)).size > 1
  const expanded = open && list.length > 0
  return { list, multi, head: list[0], expanded }
}

/** Build tooltip text for the collapsed preview line, keeping project context when multi-project. */
export function previewTip(head: Arrangement, multi: boolean, sep: string) {
  return multi && head.project_name ? `${head.project_name}${sep}${head.text}` : head.text
}

/** Return true when the selected arrangement TTL exceeds 24 hours and requires a reason (R-481). */
export function arrangeNeedsReason(until: string): boolean {
  const s = until.trim()
  if (!s) return false
  const dm = /^(\d+)d$/.exec(s)
  if (dm) return Number(dm[1]) > 1
  const hm = /^(\d+)h$/.exec(s)
  if (hm) return Number(hm[1]) > 24
  return false
}
