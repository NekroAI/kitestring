import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useSyncExternalStore } from 'react'
import { toast } from 'sonner'
import { t } from '../i18n'
import { errMsg } from './client'
import { loadPref, savePref } from '../lib/util'

// 工作空间（R-510）：新概念，一个工作空间放几个有关联、要协同开发的项目，一个项目可同时属于多个工作空间。
// 和设置里按组发通知的旧「工作区」（现名「通知设置」，接口仍是 /api/workspaces）无关。
//
// 后端（工作空间表与接口、各范围待处理计数、项目置顶）由另一位开发并行实现，尚未合入。这里先把类型和调用处写好，
// 数据先返回空、写操作先报「尚未接入」，接口到了只改本文件。

export type Space = {
  id: string
  name: string
  project_ids: string[]
}

// SPACES_READY：后端接口合入后改为 true（或删掉这个开关）。为 false 时工作空间范围不校验是否存在。
// TODO(R-510 后端)：工作空间接口合入后删掉
export const SPACES_READY = false

const spacesKey = ['spaces'] as const

// useSpaces：我的工作空间（范围切换器、工作空间管理页）。
// TODO(R-510 后端)：改为 unwrap(api.GET('/api/spaces'))，SSE 主题同步加到 api/queries.ts 的失效表
export function useSpaces() {
  return useQuery({
    queryKey: spacesKey,
    queryFn: async (): Promise<Space[]> => [],
    staleTime: 60_000,
  })
}

class NotReady extends Error {
  constructor() {
    super(t.spaces.notReady)
  }
}

// 写操作：成功后刷新列表，失败按 R-236 句式提示。
export function useSpaceActions() {
  const qc = useQueryClient()
  const run = useCallback(
    async <T,>(fn: () => Promise<T>, what: string): Promise<T | undefined> => {
      try {
        const r = await fn()
        void qc.invalidateQueries({ queryKey: spacesKey })
        return r
      } catch (e) {
        toast.error(errMsg(e, what), { duration: 8000 })
        return undefined
      }
    },
    [qc],
  )
  // 改名、删除、调整项目成功时返回 true，失败返回 undefined
  return {
    // TODO(R-510 后端)：POST /api/spaces { name, project_ids }
    create: (name: string, projectIds: string[]) =>
      run<Space>(async () => {
        void name
        void projectIds
        throw new NotReady()
      }, t.fail.createSpace),
    // TODO(R-510 后端)：PUT /api/spaces/{id} { name }
    rename: (id: string, name: string) =>
      run<true>(async () => {
        void id
        void name
        throw new NotReady()
      }, t.fail.renameSpace),
    // TODO(R-510 后端)：DELETE /api/spaces/{id}
    remove: (id: string) =>
      run<true>(async () => {
        void id
        throw new NotReady()
      }, t.fail.deleteSpace),
    // TODO(R-510 后端)：PUT /api/spaces/{id}/projects { project_ids }
    setProjects: (id: string, projectIds: string[]) =>
      run<true>(async () => {
        void id
        void projectIds
        throw new NotReady()
      }, t.fail.saveSpaceProjects),
  }
}

// ---------- 项目置顶 ----------
// 范围切换器里「最近活跃」可手动置顶。先存在本机浏览器里占位。
// TODO(R-510 后端)：置顶改存后端（项目字段或用户偏好），多设备一致；本机记录届时迁移一次后删除

const PIN_KEY = 'ks.scope.pins'
let pins: string[] = loadPref<string[]>(PIN_KEY, [])
if (!Array.isArray(pins)) pins = []
const subs = new Set<() => void>()

export function usePins(): [string[], (id: string, on: boolean) => void] {
  const v = useSyncExternalStore(
    (fn) => {
      subs.add(fn)
      return () => subs.delete(fn)
    },
    () => pins,
  )
  const set = useCallback((id: string, on: boolean) => {
    pins = on ? [...pins.filter((x) => x !== id), id] : pins.filter((x) => x !== id)
    savePref(PIN_KEY, pins)
    subs.forEach((fn) => fn())
  }, [])
  return [v, set]
}

// ---------- 各范围的待处理计数 ----------
// 单个项目的待处理数网页上能从现有数据算（app/scope.tsx 按项目分组「待处理」条目）；
// 工作空间的成员要等后端，届时用成员表把项目计数加起来即可，不需要另开接口。
// TODO(R-510 后端)：若后端另给各范围计数（推送、多设备一致），在这里接上并替换前端分组计数
export function spaceCount(s: Space, byProject: Map<string, number>): number {
  return s.project_ids.reduce((n, id) => n + (byProject.get(id) ?? 0), 0)
}
