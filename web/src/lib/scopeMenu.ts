// 空间切换下拉的分组（R-520，方向 C「题签」）：侧栏顶部的空间标题和手机顶栏点开的是同一份。
// 不搜索时：所有项目、置顶、最近活跃、工作空间；最下面「全部项目」进二级列表，以及新建 / 管理工作空间。
// 搜索时：只列命中的工作空间和项目（项目按名称或仓库地址）。
// 项目顺序一律沿用后端 ListProjects 给的（置顶在前、其余按最近活跃），这里不重新排。

import { searchProjects, type ProjectLite, type Scope } from './scope.ts'

export type SpaceLite = { id: string; name: string; project_ids: readonly string[] }

export type ScopeMenu<P, W> = {
  searching: boolean
  pinned: P[] // 置顶（按置顶先后）
  recent: P[] // 最近活跃，不含置顶的
  spaces: W[]
  projects: P[] // 搜索命中的项目（只在搜索时有）
}

type Pinnable = ProjectLite & { remote?: string; pinned_at?: string }

export const RECENT_MAX = 5

// pinnedProjects：置顶的项目，按置顶时间先后；隐藏的不列（当前范围的项目除外）
export function pinnedProjects<P extends Pinnable>(list: readonly P[], current?: string): P[] {
  return list.filter((p) => p.pinned && (!p.hidden || p.id === current)).sort((a, b) => (a.pinned_at ?? '').localeCompare(b.pinned_at ?? ''))
}

export function scopeMenu<P extends Pinnable, W extends SpaceLite>(list: readonly P[], spaces: readonly W[], q: string, current?: string, recentMax = RECENT_MAX): ScopeMenu<P, W> {
  const k = q.trim().toLowerCase()
  if (k) {
    return {
      searching: true,
      pinned: [],
      recent: [],
      spaces: spaces.filter((w) => w.name.toLowerCase().includes(k)),
      projects: searchProjects(list, q),
    }
  }
  const pinned = pinnedProjects(list, current)
  const recent = list.filter((p) => !p.pinned && (!p.hidden || p.id === current)).slice(0, recentMax)
  return { searching: false, pinned, recent, spaces: [...spaces], projects: [] }
}

// allProjectsList：二级列表「全部项目」：搜索名称或仓库地址，隐藏的排在最后；hidden 计数给分组标题用
export function allProjectsList<P extends Pinnable>(list: readonly P[], q: string): { shown: P[]; hidden: P[] } {
  const hit = searchProjects(list, q)
  return { shown: hit.filter((p) => !p.hidden), hidden: hit.filter((p) => p.hidden) }
}

// outsidePendingTarget（R-545）：点按侧栏「其他空间 n 项待处理」打开空间切换时，找出第一个有待处理的范围外空间：
// 优先在主下拉列表（置顶 → 最近活跃 → 工作空间）里定位；如果不在主下拉里（例如排在最近 5 个之外的项目），则提示进入二级「全部项目」定位。
export type PendingTarget = { kind: 'project' | 'workspace'; id: string; inMenu: boolean }
export function outsidePendingTarget<P extends Pinnable, W extends SpaceLite>(
  list: readonly P[],
  spaces: readonly W[],
  scope: Scope,
  members: readonly string[] | undefined,
  byProject: ReadonlyMap<string, number>,
  recentMax = RECENT_MAX,
): PendingTarget | null {
  if (scope.kind === 'all') return null
  const inScope = (pid: string) => (scope.kind === 'project' ? pid === scope.id : !!members?.includes(pid))
  const hasOut = (pid: string) => !inScope(pid) && (byProject.get(pid) ?? 0) > 0
  const curId = scope.kind === 'project' ? scope.id : undefined
  const m = scopeMenu(list, spaces, '', curId, recentMax)
  for (const p of m.pinned) if (hasOut(p.id)) return { kind: 'project', id: p.id, inMenu: true }
  for (const p of m.recent) if (hasOut(p.id)) return { kind: 'project', id: p.id, inMenu: true }
  for (const w of m.spaces) {
    if (scope.kind === 'workspace' && w.id === scope.id) continue
    if (w.project_ids.some(hasOut)) return { kind: 'workspace', id: w.id, inMenu: true }
  }
  const all = allProjectsList(list, '')
  for (const p of [...all.shown, ...all.hidden]) if (hasOut(p.id)) return { kind: 'project', id: p.id, inMenu: false }
  return null
}
