// 空间切换下拉的分组（R-520，方向 C「题签」）：侧栏顶部的空间标题和手机顶栏点开的是同一份。
// 不搜索时：所有项目、置顶、最近活跃、工作空间；最下面「全部项目」进二级列表，以及新建 / 管理工作空间。
// 搜索时：只列命中的工作空间和项目（项目按名称或仓库地址）。
// 项目顺序一律沿用后端 ListProjects 给的（置顶在前、其余按最近活跃），这里不重新排。

import { searchProjects, type ProjectLite } from './scope.ts'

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
