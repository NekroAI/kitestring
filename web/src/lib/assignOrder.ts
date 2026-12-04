// 指派列表的顺序（R-539）：本项目在前，其他项目在后；每段里在线的主助理第一、在线的主调度第二，再是其他在线的会话
// （待命中的先、上下文轻的先、最近活跃的先），已归档的靠后。「在线」= 没归档的活跃会话（待命 / 运行中 / 空闲）。
// 纯函数放这里便于单测；送达时机分组（targetGroup）、上下文轻重由 app/assign.tsx 算好传进来。

export type AssignGroup = 'now' | 'later' | 'stale'
export type AssignKey = {
  project_id?: string | null
  role?: string | null
  group: AssignGroup
  heavy: number
  last_active_at: string
}

const groupOrder: Record<AssignGroup, number> = { now: 0, later: 1, stale: 2 }
const roleRank = (s: AssignKey) => (s.group === 'stale' ? 3 : s.role === 'aide' ? 0 : s.role === 'pm' ? 1 : 2)

export const sameProject = (s: { project_id?: string | null }, projectId?: string | null) => (s.project_id ?? '') === (projectId ?? '')

export function assignOrder(a: AssignKey, b: AssignKey, projectId?: string | null): number {
  return (
    Number(sameProject(b, projectId)) - Number(sameProject(a, projectId)) ||
    roleRank(a) - roleRank(b) ||
    groupOrder[a.group] - groupOrder[b.group] ||
    a.heavy - b.heavy ||
    b.last_active_at.localeCompare(a.last_active_at)
  )
}

// readyOrder：新建需求默认交给谁时按能不能马上接手排（不看身份：主助理排在列表第一，但不该默认把活交给它）
export function readyOrder(a: AssignKey, b: AssignKey): number {
  return groupOrder[a.group] - groupOrder[b.group] || a.heavy - b.heavy || b.last_active_at.localeCompare(a.last_active_at)
}

// crossProject：需求和会话分属两个项目（都有项目且不同）时，指派前要确认把需求移过去
export const crossProject = (projectId: string | null | undefined, sessionProject: string | null | undefined) => !!projectId && !!sessionProject && sessionProject !== projectId
