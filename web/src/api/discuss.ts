import { useCallback, useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api, ApiError, unwrap, type Schemas } from './client'
import { t } from '../i18n'
import { mergeMessages, inviteText } from '../lib/discuss'
import { shareHostTooBig } from '../lib/sharehost'
export { inviteText } from '../lib/discuss'

// 访客讨论（R-556）：所有者网页的讨论接口。挂在 discussions 主题下（有人发言、参与者变化、暂停 / 恢复时 Hub 推送），决策变了（分享申请批准 / 拒绝）也刷新。

export type Discussion = Omit<Schemas['DiscussionView'], 'members'> & { members: Member[] }
export type Member = Schemas['DiscussMemberView']
export type Msg = Omit<Schemas['DiscussMessageView'], 'files' | 'mentions'> & { files: Schemas['FileRef'][]; mentions: string[] }
export type MsgPage = Omit<Schemas['DiscussMessagesBody'], 'messages'> & { messages: Msg[] }
export type Invite = Schemas['DiscussInvite']
export type SharedInvite = Schemas['DiscussSharedInvite']
export type DiscussInvites = { shared?: SharedInvite; invites: Invite[] }
export type BgWarning = Schemas['BgWarning']
export type ApproveIn = Schemas['DiscussApproveIn']
export type GuestDiscussion = Omit<Schemas['GuestDiscussion'], 'members' | 'rules'> & { members: Member[]; rules: string[] }
export type DiscussRef = Schemas['DiscussRef']
export type ScopeRequest = Omit<Schemas['ScopeRequestView'], 'items' | 'labels'> & { items: Schemas['ShareItem'][]; labels: string[] }

export const normDiscussion = (d: Schemas['DiscussionView']): Discussion => ({ ...d, members: d.members ?? [] })
export const normMsg = (m: Schemas['DiscussMessageView']): Msg => ({ ...m, files: m.files ?? [], mentions: m.mentions ?? [] })
export const normPage = (p: Schemas['DiscussMessagesBody']): MsgPage => ({ ...p, messages: (p.messages ?? []).map(normMsg) })

type ScopeQ = { project_id?: string; space_id?: string }

// useDiscussions：侧栏、「更多」、分享页用的讨论列表；all 含已结束的。
export function useDiscussions(q: ScopeQ, all = false) {
  return useQuery({
    queryKey: ['discussions', 'list', q.project_id ?? '', q.space_id ?? '', all],
    queryFn: () => unwrap(api.GET('/api/discussions', { params: { query: { ...q, all: all || undefined } } })),
    select: (d) => (d.discussions ?? []).map(normDiscussion),
    placeholderData: (prev) => prev,
  })
}

// useDiscussion：ref 可以是 ID、编号 T-x 或分享申请的决策编号 D-x
export function useDiscussion(ref: string | undefined) {
  return useQuery({
    queryKey: ['discussions', 'detail', ref ?? ''],
    queryFn: () => unwrap(api.GET('/api/discussions/{ref}', { params: { path: { ref: ref! } } })),
    select: normDiscussion,
    enabled: !!ref,
    retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
  })
}

export function useDiscussInvites(ref: string | undefined, enabled = true) {
  return useQuery({
    queryKey: ['discussions', 'invites', ref ?? ''],
    queryFn: () => unwrap(api.GET('/api/discussions/{ref}/invites', { params: { path: { ref: ref! } } })),
    select: (d): DiscussInvites => ({ shared: d.shared, invites: d.invites ?? [] }),
    enabled: !!ref && enabled,
  })
}

export function useOwnerName() {
  return useQuery({
    queryKey: ['discussions', 'owner-name'],
    queryFn: () => unwrap(api.GET('/api/discussion-owner-name')),
  })
}

// useDiscussRefs（R-621）：讨论正文里引用的需求、计划、素材。挂在 assets 主题下：素材推了新版本时卡片跟着刷新。
export function useDiscussRefs(ref: string | undefined, codes: string[]) {
  const key = codes.join(',')
  return useQuery({
    queryKey: ['assets', 'discuss-refs', ref ?? '', key],
    queryFn: () => unwrap(api.GET('/api/discussions/{ref}/refs', { params: { path: { ref: ref! }, query: { codes: key } } })),
    select: (d) => d.refs ?? [],
    enabled: !!ref && codes.length > 0,
    placeholderData: (prev) => prev,
  })
}

// useScopeRequest（R-621）：申请修改分享范围的审批卡内容。决策变了（批准 / 拒绝）随 decisions 主题刷新。
export function useScopeRequest(code: string | undefined) {
  return useQuery({
    queryKey: ['decisions', 'scope-request', code ?? ''],
    queryFn: () => unwrap(api.GET('/api/scope-requests/{ref}', { params: { path: { ref: code! } } })),
    select: (d): ScopeRequest => ({ ...d, items: d.items ?? [], labels: d.labels ?? [] }),
    enabled: !!code,
  })
}

export const scopeOps = {
  approve: (code: string, items: Schemas['ShareItemIn'][], note: string) => unwrap(api.POST('/api/scope-requests/{ref}/approve', { params: { path: { ref: code } }, body: { items, note: note || undefined } })),
  reject: (code: string, note: string) => unwrap(api.POST('/api/scope-requests/{ref}/reject', { params: { path: { ref: code } }, body: { note: note || undefined } })),
}

// ---------- 所有者的写操作 ----------

export const discussOps = {
  post: (ref: string, text: string, files: string[]) => unwrap(api.POST('/api/discussions/{ref}/messages', { params: { path: { ref } }, body: { text, files } })),
  read: (ref: string, seq: number) => unwrap(api.POST('/api/discussions/{ref}/read', { params: { path: { ref } }, body: { seq } })),
  resume: (ref: string) => unwrap(api.POST('/api/discussions/{ref}/resume', { params: { path: { ref } } })),
  end: (ref: string) => unwrap(api.POST('/api/discussions/{ref}/end', { params: { path: { ref } } })),
  reopen: (ref: string) => unwrap(api.POST('/api/discussions/{ref}/reopen', { params: { path: { ref } } })),
  relink: (ref: string, body: { expires_at?: string; forever?: boolean }) => unwrap(api.POST('/api/discussions/{ref}/relink', { params: { path: { ref } }, body })),
  update: (ref: string, body: { title?: string; bg_public?: string; bg_internal?: string; idle_minutes?: number; ai_pause_after?: number }) => unwrap(api.PUT('/api/discussions/{ref}', { params: { path: { ref } }, body })),
  setRemoved: (ref: string, member: string, removed: boolean) => unwrap(api.PUT('/api/discussions/{ref}/members/{member}', { params: { path: { ref, member } }, body: { removed } })),
  add: (ref: string, body: { session_key?: string; guest?: string }) => unwrap(api.POST('/api/discussions/{ref}/members', { params: { path: { ref } }, body })),
  approve: (ref: string, body: ApproveIn) => unwrap(api.POST('/api/discussions/{ref}/approve', { params: { path: { ref } }, body })),
  reject: (ref: string, note: string) => unwrap(api.POST('/api/discussions/{ref}/reject', { params: { path: { ref } }, body: { note: note || undefined } })),
  lint: (body: { bg_public: string; bg_internal: string; items: Schemas['ShareItemIn'][] }) => unwrap(api.POST('/api/discussions/lint-background', { body })).then((d) => d.warnings ?? []),
  setOwnerName: (name: string) => unwrap(api.PUT('/api/discussion-owner-name', { body: { name } })),
  sharedUpdate: (ref: string, body: { max_guests?: number; revoked?: boolean }) => unwrap(api.PUT('/api/discussions/{ref}/shared-invite', { params: { path: { ref } }, body })),
  sharedRegenerate: (ref: string, body?: { max_guests?: number }) => unwrap(api.POST('/api/discussions/{ref}/shared-invite/regenerate', { params: { path: { ref } }, body: body ?? {} })),
  forAI: (ref: string) =>
    unwrap(api.GET('/api/discussions/{ref}/for-ai', { params: { path: { ref } } })).then((d) => (d.path ? inviteText({ text: d.text, path: d.path, url: d.url }) : d.text)),
}

// ---------- 访客的接口（只调 /api/share/<token>/discussion…，不用所有者的客户端） ----------

const gbase = (token: string) => `/api/share/${encodeURIComponent(token)}/discussion`

async function gcall<T>(url: string, init?: RequestInit): Promise<T> {
  const r = await fetch(url, { credentials: 'same-origin', ...init })
  if (!r.ok) {
    let msg = ''
    try {
      const j = (await r.json()) as { detail?: string; title?: string }
      msg = j.detail || j.title || ''
    } catch {
      // 不是 JSON
    }
    throw new ApiError(msg || t.common.withStatus(t.common.requestFailed, r.status), r.status)
  }
  return (await r.json()) as T
}
const json = (body: unknown): RequestInit => ({ method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })

export const guestDiscussKey = (token: string) => ['guest', token, 'discussion'] as const

// useGuestDiscussion：分享没有讨论时返回 404（目录里不显示「讨论」）。访客页的实时通道会按 ['guest', token] 前缀重取。
export function useGuestDiscussion(token: string) {
  return useQuery({
    queryKey: guestDiscussKey(token),
    queryFn: () => gcall<Schemas['GuestDiscussion']>(gbase(token)),
    select: (d): GuestDiscussion => ({ ...d, members: d.members ?? [], rules: d.rules ?? [] }),
    retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
  })
}

// useGuestDiscussRefs（R-621）：访客看到的引用，只有分享范围里的；实时通道按 ['guest', token] 前缀重取（素材更新后卡片跟着变）。
export function useGuestDiscussRefs(token: string, codes: string[]) {
  const key = codes.join(',')
  return useQuery({
    queryKey: ['guest', token, 'discuss-refs', key],
    queryFn: () => gcall<{ refs?: DiscussRef[] | null }>(`${gbase(token)}/refs?codes=${encodeURIComponent(key)}`).then((d) => d.refs ?? []),
    enabled: !!token && codes.length > 0,
    placeholderData: (prev) => prev,
  })
}

export const guestOps = {
  join: (token: string, name: string) => gcall<Schemas['GuestDiscussion']>(`${gbase(token)}/join`, json({ name })),
  post: (token: string, text: string, files: string[]) => gcall<Schemas['DiscussPostOutBody']>(`${gbase(token)}/messages`, json({ text, files })),
  forAI: (token: string) =>
    gcall<{ text: string; path?: string; url?: string }>(`${gbase(token)}/for-ai`).then((d) => (d.path ? inviteText({ text: d.text, path: d.path, url: d.url }) : d.text)),
  page: (token: string, q: PageQuery) => gcall<Schemas['DiscussMessagesBody']>(`${gbase(token)}/messages?${pageQS(q)}`).then(normPage),
  fileUrl: (token: string, id: string, download = false) => `${gbase(token)}/files/${encodeURIComponent(id)}${download ? '?download=1' : ''}`,
  // 访客页查看器取讨论附件（R-585）：缩略图档位、下载、隔离打开都在讨论附件地址下，不碰 /api/files
  fileOpt: (token: string, id: string, o: { w?: number; download?: boolean } = {}) => `${gbase(token)}/files/${encodeURIComponent(id)}${o.download ? '?download=1' : o.w ? `?w=${o.w}` : ''}`,
  isolatedUrl: (token: string, id: string) => `${gbase(token)}/files/${encodeURIComponent(id)}/isolated`,
  upload: async (token: string, file: File) => {
    const big = shareHostTooBig(file.size, t.guest.tooBigShareHost) // 分享地址经 Cloudflare 时先挡超过上限的文件（R-622）
    if (big) throw new Error(big)
    const fd = new FormData()
    fd.append('file', file, file.name)
    return gcall<Schemas['FileRef']>(`${gbase(token)}/files`, { method: 'POST', body: fd })
  },
}

// ---------- 消息流：先取最新一页，之后按游标补拉，往上翻时取更早的 ----------

export type PageQuery = { after?: number; before?: number; limit?: number }
const pageQS = (q: PageQuery) => {
  const p = new URLSearchParams()
  if (q.after !== undefined) p.set('after', String(q.after))
  if (q.before) p.set('before', String(q.before))
  if (q.limit) p.set('limit', String(q.limit))
  return p.toString()
}
export const ownerPage = (ref: string, q: PageQuery) =>
  unwrap(api.GET('/api/discussions/{ref}/messages', { params: { path: { ref }, query: { after: q.after, before: q.before, limit: q.limit } } })).then(normPage)

// useMessageFeed：key 变了重新取。lastSeq（讨论详情的 last_seq / 访客页的 cursor）比已取到的新时按游标补拉，不漏消息。
export function useMessageFeed(key: string, lastSeq: number | undefined, fetchPage: (q: PageQuery) => Promise<MsgPage>) {
  const [msgs, setMsgs] = useState<Msg[]>([])
  const [hasMore, setHasMore] = useState(false)
  const [ready, setReady] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const busy = useRef(false)
  const fetchRef = useRef(fetchPage)
  fetchRef.current = fetchPage
  const maxRef = useRef(0)
  maxRef.current = msgs.length ? msgs[msgs.length - 1].seq : 0

  useEffect(() => {
    let live = true
    setMsgs([])
    setReady(false)
    setError(null)
    fetchRef.current({ limit: 80 }).then(
      (p) => {
        if (!live) return
        setMsgs(p.messages)
        setHasMore(p.has_more)
        setReady(true)
      },
      (e) => live && setError(e),
    )
    return () => {
      live = false
    }
  }, [key])

  const catchUp = useCallback(async () => {
    if (busy.current) return
    busy.current = true
    try {
      for (let i = 0; i < 10; i++) {
        const p = await fetchRef.current({ after: maxRef.current, limit: 200 })
        if (!p.messages.length) break
        setMsgs((cur) => mergeMessages(cur, p.messages))
        maxRef.current = p.messages[p.messages.length - 1].seq
        if (p.messages.length < 200) break
      }
    } catch {
      // 下次推送或重新进入时再补
    } finally {
      busy.current = false
    }
  }, [])

  useEffect(() => {
    if (ready && lastSeq !== undefined && lastSeq > maxRef.current) void catchUp()
  }, [ready, lastSeq, catchUp])

  const loadOlder = useCallback(async () => {
    const first = msgs[0]?.seq
    if (!first || busy.current) return
    busy.current = true
    try {
      const p = await fetchRef.current({ before: first, limit: 80 })
      setMsgs((cur) => mergeMessages(p.messages, cur))
      setHasMore(p.has_more)
    } finally {
      busy.current = false
    }
  }, [msgs])

  const add = useCallback((m: Msg) => setMsgs((cur) => mergeMessages(cur, [m])), [])
  return { msgs, hasMore, ready, error, loadOlder, add, catchUp }
}
