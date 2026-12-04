import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { toast } from 'sonner'
import { t } from '../i18n'
import { api, errMsg, unwrap, type Schemas } from './client'

// 工作空间（R-510）：一个工作空间放几个有关联、要协同开发的项目，一个项目可同时属于多个工作空间。
// 和设置里按组发通知的旧「工作区」（现名「通知设置」，接口仍是 /api/workspaces）无关。

export type Space = Omit<Schemas['Space'], 'project_ids'> & { project_ids: string[] }
export type ScopesPending = Schemas['ScopesPendingOutBody']

const spacesKey = ['spaces'] as const

// useSpaces：我的工作空间（范围切换器、工作空间管理页、范围解析）。SSE 主题 spaces 到达时刷新。
export function useSpaces() {
  return useQuery({
    queryKey: spacesKey,
    queryFn: () => unwrap(api.GET('/api/spaces')),
    select: (d): Space[] => (d.spaces ?? []).map((s) => ({ ...s, project_ids: s.project_ids ?? [] })),
    staleTime: 60_000,
  })
}

// useScopesPending：各项目 / 工作空间的计数汇总（R-510）。
// 「待处理」角标仍按工作台同一口径在网页上分组算（app/scope.tsx），这里只取通讯卡住的消息、待审素材这类黄标计数。
export function useScopesPending() {
  return useQuery({
    queryKey: ['scopes', 'pending'],
    queryFn: () => unwrap(api.GET('/api/scopes/pending')),
    refetchInterval: 60_000,
  })
}

// 写操作：成功后刷新列表，失败按 R-236 句式提示。成功时返回 true（新建返回工作空间），失败返回 undefined。
export function useSpaceActions() {
  const qc = useQueryClient()
  const run = useCallback(
    async <T,>(fn: () => Promise<T>, what: string): Promise<T | undefined> => {
      try {
        const r = await fn()
        void qc.invalidateQueries({ queryKey: spacesKey })
        void qc.invalidateQueries({ queryKey: ['scopes'] })
        return r
      } catch (e) {
        toast.error(errMsg(e, what), { duration: 8000 })
        return undefined
      }
    },
    [qc],
  )
  return {
    create: (name: string, projectIds: string[]) =>
      run(async (): Promise<Space> => {
        const s = await unwrap(api.POST('/api/spaces', { body: { name, project_ids: projectIds } }))
        return { ...s, project_ids: s.project_ids ?? [] }
      }, t.fail.createSpace),
    // 改名和调整项目同一个接口：project_ids 不传时保持不变
    update: (s: Space, patch: { name?: string; project_ids?: string[] }) =>
      run(async (): Promise<true> => {
        await unwrap(api.PUT('/api/spaces/{id}', { params: { path: { id: s.id } }, body: { name: patch.name ?? s.name, description: s.description || undefined, project_ids: patch.project_ids } }))
        return true
      }, patch.project_ids ? t.fail.saveSpaceProjects : t.fail.renameSpace),
    remove: (id: string) =>
      run(async (): Promise<true> => {
        await unwrap(api.DELETE('/api/spaces/{id}', { params: { path: { id } } }))
        return true
      }, t.fail.deleteSpace),
  }
}

// usePinAction：范围切换器「最近活跃」里的置顶（存在项目上，多设备一致）。
export function usePinAction() {
  const qc = useQueryClient()
  return useCallback(
    async (id: string, pinned: boolean) => {
      try {
        await unwrap(api.POST('/api/projects/{id}/pin', { params: { path: { id } }, body: { pinned } }))
        void qc.invalidateQueries({ queryKey: ['projects'] })
      } catch (e) {
        toast.error(errMsg(e, pinned ? t.fail.pinProject : t.fail.unpinProject), { duration: 8000 })
      }
    },
    [qc],
  )
}

// useColorAction：项目印改色（R-535），存在项目上，多设备一致；color 为空恢复自动。先改本地缓存让各处项目印立即变色，失败回滚。
export function useColorAction() {
  const qc = useQueryClient()
  return useCallback(
    async (id: string, color: string) => {
      type Data = { projects?: { id: string; color?: string }[] | null }
      const prev = qc.getQueryData<Data>(['projects'])
      qc.setQueryData<Data>(['projects'], (d) => (d ? { ...d, projects: (d.projects ?? []).map((p) => (p.id === id ? { ...p, color } : p)) } : d))
      try {
        await unwrap(api.POST('/api/projects/{id}/color', { params: { path: { id } }, body: { color } }))
      } catch (e) {
        qc.setQueryData(['projects'], prev)
        toast.error(errMsg(e, t.fail.colorProject), { duration: 8000 })
      } finally {
        void qc.invalidateQueries({ queryKey: ['projects'] })
      }
    },
    [qc],
  )
}

// spaceCount：工作空间的待处理数 = 成员项目的计数之和（与工作台同一口径）。
export function spaceCount(s: Space, byProject: Map<string, number>): number {
  return s.project_ids.reduce((n, id) => n + (byProject.get(id) ?? 0), 0)
}
