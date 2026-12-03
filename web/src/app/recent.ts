import { useMemo } from 'react'
import { useActivity, type ScopeQuery } from '../api/queries'
import { lineOf, recentTargetCode } from '../lib/activity'

// 最近动态（R-296）：后端动态接口按时间线记录给出最近 n 条（交证据、提交验收、提决策、受阻与解除、留言、指派、
// 提交评审、评审意见、你的答复与验收、阶段验收），句子由 lib/activity 组。项目页与工作台右栏共用。
export type RecentItem = { at: string; code: string; text: string; dot: string; stage?: boolean; decision?: boolean }

export function useRecent(projectId: string | ScopeQuery | undefined, limit: number, mine = false): { items: RecentItem[]; loading: boolean } {
  const q = useActivity(projectId, limit, mine)
  const items = useMemo(
    () =>
      (q.data ?? []).map((a) => {
        const { text, dot } = lineOf(a)
        const decision = a.kind === 'raise' || a.kind === 'answer'
        return { at: a.at, code: recentTargetCode(a), text, dot, stage: a.kind === 'stage', decision }
      }),
    [q.data],
  )
  return { items, loading: q.isPending }
}
