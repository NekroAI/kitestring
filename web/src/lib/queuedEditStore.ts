import { useSyncExternalStore } from 'react'
import type { Schemas } from '../api/client.ts'

// A1：行外排队消息编辑草稿存储（按 sessionKey + messageId 持久化）。
// 当待送消息在编辑期间被服务端领取、送达迁入 turn.inbox、撤回或用户切会话时，
// 编辑器不会因行组件卸载而丢失用户未保存的草稿，始终保留明确的恢复/复制/填入输入框入口。

export type QueuedEditDraft = {
  /** P0-01：每次进入编辑态生成的独立生命周期 ID，隔离旧 PATCH 回执与重新打开的新草稿。 */
  editId: string
  sessionKey: string
  messageId: string
  baseVersion: number
  originalText: string
  originalFiles: Schemas['FileRef'][]
  draftText: string
  revision: number
  updatedAt: number
}

const STORAGE_KEY = 'ks.ws.queuedEdits.v1'
const EMPTY_LIST: readonly QueuedEditDraft[] = []

let draftsMap = new Map<string, QueuedEditDraft>()
let hydrated = false
let editIdSeq = 0
const sessionCache = new Map<string, readonly QueuedEditDraft[]>()
const listeners = new Set<() => void>()

function createEditId(): string {
  editIdSeq += 1
  const rand =
    typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
      ? crypto.randomUUID().slice(0, 8)
      : Math.random().toString(36).slice(2, 10)
  return `qe-${Date.now().toString(36)}-${editIdSeq}-${rand}`
}

function draftKey(sessionKey: string, messageId: string): string {
  return `${sessionKey}\0${messageId}`
}

function safeStorage(): Storage | null {
  try {
    return typeof window !== 'undefined' ? window.sessionStorage : null
  } catch {
    return null
  }
}

function hydrateOnce() {
  if (hydrated) return
  hydrated = true
  const st = safeStorage()
  if (!st) return
  try {
    const raw = st.getItem(STORAGE_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return
    for (const item of parsed) {
      if (
        item &&
        typeof item.sessionKey === 'string' &&
        typeof item.messageId === 'string' &&
        typeof item.draftText === 'string'
      ) {
        draftsMap.set(draftKey(item.sessionKey, item.messageId), {
          editId: typeof item.editId === 'string' && item.editId.trim() ? item.editId : createEditId(),
          sessionKey: item.sessionKey,
          messageId: item.messageId,
          baseVersion: typeof item.baseVersion === 'number' ? item.baseVersion : 1,
          originalText: typeof item.originalText === 'string' ? item.originalText : '',
          originalFiles: Array.isArray(item.originalFiles) ? item.originalFiles : [],
          draftText: item.draftText,
          revision: typeof item.revision === 'number' && item.revision > 0 ? item.revision : 1,
          updatedAt: typeof item.updatedAt === 'number' ? item.updatedAt : Date.now(),
        })
      }
    }
  } catch {
    // 忽略损坏缓存
  }
}

function persist() {
  const st = safeStorage()
  if (!st) return
  try {
    if (draftsMap.size === 0) st.removeItem(STORAGE_KEY)
    else st.setItem(STORAGE_KEY, JSON.stringify([...draftsMap.values()]))
  } catch {
    // 忽略存储配额限制
  }
}

function emit() {
  sessionCache.clear()
  persist()
  for (const fn of listeners) fn()
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => {
    listeners.delete(fn)
  }
}

export function startQueuedEdit(draft: Omit<QueuedEditDraft, 'editId' | 'updatedAt' | 'revision'>): QueuedEditDraft {
  hydrateOnce()
  const next: QueuedEditDraft = {
    ...draft,
    editId: createEditId(),
    originalFiles: [...draft.originalFiles],
    revision: 1,
    updatedAt: Date.now(),
  }
  draftsMap = new Map(draftsMap)
  draftsMap.set(draftKey(draft.sessionKey, draft.messageId), next)
  emit()
  return next
}

export function updateQueuedEditText(sessionKey: string, messageId: string, draftText: string): void {
  hydrateOnce()
  const k = draftKey(sessionKey, messageId)
  const cur = draftsMap.get(k)
  if (!cur || cur.draftText === draftText) return
  draftsMap = new Map(draftsMap)
  draftsMap.set(k, { ...cur, draftText, revision: cur.revision + 1, updatedAt: Date.now() })
  emit()
}

// 01 (P0) / P0-01：同时校验独立编辑生命周期 ID（editId）与修订号（revision）：
// - editId 不一致说明已取消并重新打开新草稿，旧 PATCH 回执完全忽略，绝不清除或修改新草稿；
// - 同一 editId 内仅当 revision 一致才清空；若保存期间继续输入，保留新草稿并单调推进 baseVersion。
export function commitQueuedEditSave(
  sessionKey: string,
  messageId: string,
  submittedEditId: string,
  submittedRevision: number,
  nextBaseVersion: number,
  savedText: string,
  savedFiles: readonly Schemas['FileRef'][],
): boolean {
  hydrateOnce()
  const k = draftKey(sessionKey, messageId)
  const cur = draftsMap.get(k)
  if (!cur) return true
  if (!submittedEditId || cur.editId !== submittedEditId) {
    return false
  }
  if (cur.revision === submittedRevision) {
    draftsMap = new Map(draftsMap)
    draftsMap.delete(k)
    emit()
    return true
  }
  if (nextBaseVersion < cur.baseVersion) {
    return false
  }
  draftsMap = new Map(draftsMap)
  draftsMap.set(k, {
    ...cur,
    baseVersion: nextBaseVersion,
    originalText: savedText,
    originalFiles: [...savedFiles],
    updatedAt: Date.now(),
  })
  emit()
  return false
}

export function clearQueuedEdit(sessionKey: string, messageId: string): void {
  hydrateOnce()
  const k = draftKey(sessionKey, messageId)
  if (!draftsMap.has(k)) return
  draftsMap = new Map(draftsMap)
  draftsMap.delete(k)
  emit()
}

export function getQueuedEditDraft(sessionKey: string, messageId: string): QueuedEditDraft | undefined {
  hydrateOnce()
  return draftsMap.get(draftKey(sessionKey, messageId))
}

export function getSessionQueuedEdits(sessionKey: string): readonly QueuedEditDraft[] {
  hydrateOnce()
  const cached = sessionCache.get(sessionKey)
  if (cached) return cached
  const list: QueuedEditDraft[] = []
  for (const d of draftsMap.values()) {
    if (d.sessionKey === sessionKey) list.push(d)
  }
  if (!list.length) {
    sessionCache.set(sessionKey, EMPTY_LIST)
    return EMPTY_LIST
  }
  list.sort((a, b) => a.updatedAt - b.updatedAt)
  sessionCache.set(sessionKey, list)
  return list
}

export function resetQueuedEditStoreForTest(): void {
  hydrated = true
  draftsMap = new Map()
  sessionCache.clear()
  const st = safeStorage()
  try {
    st?.removeItem(STORAGE_KEY)
  } catch {
    // 忽略
  }
  for (const fn of listeners) fn()
}

export function useQueuedEditDraft(sessionKey: string, messageId: string): QueuedEditDraft | undefined {
  return useSyncExternalStore(
    subscribe,
    () => getQueuedEditDraft(sessionKey, messageId),
    () => undefined,
  )
}

export function useSessionQueuedEdits(sessionKey: string): readonly QueuedEditDraft[] {
  return useSyncExternalStore(
    subscribe,
    () => getSessionQueuedEdits(sessionKey),
    () => EMPTY_LIST,
  )
}
