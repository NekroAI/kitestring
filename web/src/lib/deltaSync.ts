// 实时推送增量同步与本地缓存合并（R-536）：
// 需求列表与决策列表各自按 rev 增量拉取并局部更新，避免每次推送整份重拉（约 1MB + 700KB）。
// 版本对不上、服务端返回 reset、网络失败或满窗口删除时自动回退整份拉取，保证数据不丢不乱。

export type DeltaPayload<T> = {
  rev: number
  reset: boolean
  items?: T[] | null
  deleted?: string[] | null
}

export type ApplyDeltaResult<T> =
  | { status: 'reset' }
  | { status: 'stale' }
  | { status: 'noop'; rev: number }
  | { status: 'applied'; rev: number; list: T[]; changed: boolean }

// codeSeq 从 "R-536" / "D-8370" 提取数字序号；解析失败返回 0。
export function codeSeq(code: string): number {
  const m = /-(\d+)$/.exec(code)
  return m ? Number(m[1]) : 0
}

// 需求列表排序：与后端 SQL `ORDER BY r.priority, r.seq DESC` 保持逐条一致。
export function cmpRequirement(a: { priority: string; code: string }, b: { priority: string; code: string }): number {
  if (a.priority !== b.priority) return a.priority < b.priority ? -1 : 1
  return codeSeq(b.code) - codeSeq(a.code)
}

// 决策列表排序：与后端 SQL `ORDER BY x.seq DESC LIMIT 500` 保持逐条一致。
export function cmpDecision(a: { code: string }, b: { code: string }): number {
  return codeSeq(b.code) - codeSeq(a.code)
}

// applyListDelta 把一次增量响应局部合并到当前列表：
// - currentRev 缺失或 delta.reset 为真 → reset（回退整份拉取）
// - delta.rev < currentRev → stale（旧响应晚到，丢弃不覆盖新状态）
// - 带 limit 且满窗口列表发生删除 → reset（避免删空窗口末尾漏掉第 limit+1 条）
// - 无条目变更 → 保持原数组引用，仅在 rev 推进时更新 rev，减少无谓重算
export function applyListDelta<T extends { id: string }>(opts: {
  current: T[]
  currentRev: number | undefined
  delta: DeltaPayload<T>
  compare: (a: T, b: T) => number
  limit?: number
}): ApplyDeltaResult<T> {
  const { current, currentRev, delta, compare, limit } = opts
  if (currentRev === undefined || !Number.isFinite(currentRev) || delta.reset) {
    return { status: 'reset' }
  }
  if (delta.rev < currentRev) {
    return { status: 'stale' }
  }
  const items = delta.items ?? []
  const deleted = delta.deleted ?? []
  if (limit && deleted.length > 0 && current.length >= limit) {
    return { status: 'reset' }
  }
  if (items.length === 0 && deleted.length === 0) {
    if (delta.rev === currentRev) return { status: 'noop', rev: currentRev }
    return { status: 'applied', rev: delta.rev, list: current, changed: false }
  }
  const map = new Map<string, T>()
  for (const x of current) map.set(x.id, x)
  for (const id of deleted) map.delete(id)
  for (const x of items) map.set(x.id, x)
  let next = [...map.values()].sort(compare)
  if (limit && next.length > limit) next = next.slice(0, limit)
  return { status: 'applied', rev: delta.rev, list: next, changed: true }
}

export type DeltaSyncController = {
  sync: (opts?: { forceFull?: boolean }) => Promise<void>
  busy: () => boolean
}

// createDeltaSync：单飞串行增量同步器。
// 同一列表同时最多只有一个增量/全量同步在途；在途期间新到的推送合并成一轮后续同步，
// 收到 forceFull（断线重连 / 慢客户端 resync）或发生异常 / reset 时回退整份拉取。
export function createDeltaSync(deps: {
  getRev: () => number | undefined
  fetchDelta: (sinceRev: number) => Promise<'applied' | 'reset'>
  refetchFull: () => Promise<void>
}): DeltaSyncController {
  let running: Promise<void> | null = null
  let queued = false
  let needFull = false

  return {
    busy: () => running !== null,
    sync: (opts) => {
      if (opts?.forceFull) needFull = true
      if (running) {
        queued = true
        return running
      }
      running = (async () => {
        let first = true
        while (first || queued) {
          first = false
          queued = false
          const full = needFull
          needFull = false
          const rev = full ? undefined : deps.getRev()
          if (full || rev === undefined) {
            await deps.refetchFull()
            continue
          }
          try {
            const res = await deps.fetchDelta(rev)
            if (res === 'reset') {
              await deps.refetchFull()
            }
          } catch {
            await deps.refetchFull()
          }
        }
      })().finally(() => {
        running = null
      })
      return running
    },
  }
}
