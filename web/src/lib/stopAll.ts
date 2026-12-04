// 全部停下（R-291 / R-546）：按项目汇总当前可停下的未结束会话（不含已归档、失联、已下线、停下中、后台占位会话），
// 供 ⌘K 命令面板和「设置 → Harness」底部操作区共用。

export type StoppableSessionLite = {
  project_id?: string | null
  project_name?: string | null
  state?: string | null
  retired_at?: string | null
  offline_at?: string | null
  stopped_at?: string | null
  background?: boolean | null
  done_at?: string | null
}

export type StopProjectGroup = {
  id: string
  name: string
  count: number
}

export function isStoppableForAll(s: StoppableSessionLite): boolean {
  return !!s.project_id && s.state !== 'ended' && s.state !== 'lost' && !s.retired_at && !s.offline_at && !s.stopped_at && !s.background && !s.done_at
}

export function stoppableByProject(
  sessions: readonly StoppableSessionLite[],
  projects: readonly { id: string; name: string }[],
): StopProjectGroup[] {
  const names = new Map(projects.map((p) => [p.id, p.name]))
  const map = new Map<string, StopProjectGroup>()
  for (const s of sessions) {
    if (!isStoppableForAll(s) || !s.project_id) continue
    const cur = map.get(s.project_id)
    if (cur) cur.count++
    else map.set(s.project_id, { id: s.project_id, name: names.get(s.project_id) ?? s.project_name ?? s.project_id, count: 1 })
  }
  return [...map.values()].sort((a, b) => b.count - a.count || a.name.localeCompare(b.name))
}
