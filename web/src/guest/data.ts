import { useEffect, useState } from 'react'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, type Schemas } from '../api/client'
import { normAssetDetail, normVersion } from '../api/queries'
import { t } from '../i18n'
import { accelPostForm } from '../lib/accel'
import { shareHostTooBig } from '../lib/sharehost'
import { LiveLink, LiveRefused, POLL_WAIT } from '../lib/live'

// 访客页的数据（R-281 第 3 段）：只调 /api/share/<token>/…（免登录、只读），不用所有者的接口客户端，
// 也不会触发所有者的「未登录跳登录页」。设了访问密码时，输对后服务端发一个只在这条链接路径下有效的 cookie。

export type GuestMeta = Schemas['GuestMetaOutBody']
export type GuestOverview = Schemas['GuestOverviewOutBody']
export type GuestReq = Schemas['GuestReqOutBody']
export type GuestSession = Schemas['GuestSession']
export type GuestTurn = Schemas['GuestTurn']
export type GuestItem = Schemas['GuestItem']
export type GuestSessionPage = Schemas['GuestSessionOutBody']
export type ShareActivity = Schemas['ShareActivity']
export type GuestPlan = Schemas['Plan']
export type GuestComment = Schemas['GuestComment']
export type GuestAssets = Schemas['GuestAssetsView']

const base = (token: string) => `/api/share/${encodeURIComponent(token)}`

async function call<T>(url: string, init?: RequestInit): Promise<T> {
  return parse<T>(await fetch(url, { credentials: 'same-origin', ...init }))
}

async function parse<T>(r: Response): Promise<T> {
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

export const gk = {
  all: (token: string) => ['guest', token] as const,
  meta: (token: string) => ['guest', token, 'meta'] as const,
  overview: (token: string) => ['guest', token, 'overview'] as const,
  req: (token: string, code: string) => ['guest', token, 'req', code] as const,
  plan: (token: string, code: string) => ['guest', token, 'plan', code] as const,
  session: (token: string, key: string) => ['guest', token, 'session', key] as const,
  comments: (token: string) => ['guest', token, 'comments'] as const,
  assets: (token: string) => ['guest', token, 'assets'] as const,
  asset: (token: string, ref: string) => ['guest', token, 'asset', ref] as const,
}

const noRetry = (n: number, e: unknown) => !(e instanceof ApiError && e.status < 500) && n < 2

// useGuestMeta：分享名称、访客名字、要不要输密码。每次调用记一次访问，所以只在打开页面、输完密码、链接失效时取。
export function useGuestMeta(token: string) {
  return useQuery({ queryKey: gk.meta(token), queryFn: () => call<GuestMeta>(base(token)), enabled: !!token, staleTime: Infinity, refetchOnWindowFocus: false, retry: noRetry })
}

export async function unlock(token: string, password: string) {
  return call<{ ok: boolean }>(`${base(token)}/unlock`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ password }) })
}

const norm = <T>(v: T[] | null | undefined): T[] => v ?? []

export function useOverview(token: string) {
  return useQuery({
    queryKey: gk.overview(token),
    queryFn: () => call<GuestOverview>(`${base(token)}/overview`),
    select: (d) => ({ ...d, nodes: norm(d.nodes), codes: norm(d.codes), sessions: norm(d.sessions), activity: norm(d.activity), decs: norm(d.decs) }),
    retry: noRetry,
  })
}

export function useGuestReq(token: string, code: string) {
  return useQuery({
    queryKey: gk.req(token, code),
    queryFn: () => call<GuestReq>(`${base(token)}/requirements/${encodeURIComponent(code)}`),
    select: (d) => ({ ...d, requirement: { ...d.requirement, sessions: norm(d.requirement.sessions) }, decisions: norm(d.decisions), sessions: norm(d.sessions), activity: norm(d.activity) }),
    retry: noRetry,
  })
}

// 访客留言（R-281 第 4 段）：这条链接写过的留言和处理结果（分享者放入 / 忽略后随实时通道刷新）
export function useMyComments(token: string) {
  return useQuery({
    queryKey: gk.comments(token),
    queryFn: () => call<{ comments?: GuestComment[] | null }>(`${base(token)}/comments`),
    select: (d) => d.comments ?? [],
    retry: noRetry,
  })
}

export async function postComment(token: string, body: { target_kind: string; target_ref: string; text: string; version?: number; frame?: { anim: string; t: number; v: number }; shot?: string }) {
  return call<GuestComment>(`${base(token)}/comments`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
}

export function useGuestPlan(token: string, code: string) {
  return useQuery({ queryKey: gk.plan(token, code), queryFn: () => call<GuestPlan>(`${base(token)}/plans/${encodeURIComponent(code)}`), retry: noRetry })
}

// useGuestSession：会话详情，最新一页在前取；「加载更早的记录」往上翻。实时更新时整组重取。
export function useGuestSession(token: string, key: string) {
  return useInfiniteQuery({
    queryKey: gk.session(token, key),
    initialPageParam: '',
    queryFn: ({ pageParam }) => call<GuestSessionPage>(`${base(token)}/sessions/${encodeURIComponent(key)}${pageParam ? `?before=${encodeURIComponent(pageParam)}` : ''}`),
    getNextPageParam: (last) => (last.more && last.before ? last.before : undefined),
    retry: noRetry,
  })
}

// useGuestLive：访客的实时通道。内容有变化（changed）时重取这条链接下的数据（不重取访问信息，免得每次都记一次访问）；
// 链接撤回、分享撤回或到期、改了密码（gone）时重取访问信息，页面随之换成被拒绝或输密码。断线自动重连。
// 事件流被反向代理缓冲（3 秒收不到 hello）时改用 /poll 长轮询（R-556，lib/live.ts），访客页不提示。
export function useGuestLive(token: string, enabled: boolean) {
  const qc = useQueryClient()
  const [live, setLive] = useState(true)
  useEffect(() => {
    if (!enabled) return
    let ever = false
    let cursor = { rev: 0, boot: '' }
    const refresh = () => qc.invalidateQueries({ predicate: (q) => q.queryKey[0] === 'guest' && q.queryKey[1] === token && q.queryKey[2] !== 'meta' })
    const recheck = () => qc.invalidateQueries({ queryKey: gk.meta(token) })
    const get = async (q: string, signal: AbortSignal) => {
      const res = await fetch(`${base(token)}/poll${q}`, { signal, cache: 'no-store' })
      if (!res.ok) throw res.status >= 400 && res.status < 500 ? new LiveRefused(String(res.status)) : new Error(String(res.status))
      const r = (await res.json()) as { event: string; rev: number; boot: string }
      cursor = { rev: r.rev, boot: r.boot }
      return r
    }
    const link = new LiveLink({
      sse: `${base(token)}/stream`,
      events: ['changed', 'gone'],
      handshake: async (signal) => {
        await get('', signal)
        return ''
      },
      poll: async (signal) => {
        const r = await get(`?after=${cursor.rev}&boot=${encodeURIComponent(cursor.boot)}&wait=${POLL_WAIT}`, signal)
        if (r.event === 'changed') return { events: [{ event: 'changed', data: '' }], delay: 2000 } // 与 SSE 一样最多 2 秒刷新一次
        if (r.event === 'gone') return { events: [{ event: 'gone', data: '' }] }
        return { events: [] }
      },
      onHello: () => {
        setLive(true)
        if (ever) void refresh() // 重连后补上断线期间的变化
        ever = true
      },
      onEvent: (event) => {
        if (event === 'changed') void refresh()
        if (event === 'gone') {
          link.stop()
          void recheck()
        }
      },
      onDown: (refused) => {
        setLive(false)
        // 服务端拒绝（链接失效、要重新输密码）：先确认链接还能用，连接层 3 秒后重连
        if (refused) void recheck()
      },
    })
    link.start()
    const onWake = () => {
      if (document.visibilityState === 'visible' && !link.open) link.reconnect()
    }
    document.addEventListener('visibilitychange', onWake)
    return () => {
      link.stop()
      document.removeEventListener('visibilitychange', onWake)
    }
  }, [token, enabled, qc])
  return live
}

// 资源库（R-365）：分享里的素材。图片墙、详情都随实时通道刷新（权限、下载开关改了也随之更新）。
export function useGuestAssets(token: string) {
  return useQuery({
    queryKey: gk.assets(token),
    queryFn: () => call<GuestAssets>(`${base(token)}/assets`),
    select: (d) => ({ ...d, assets: (d.assets ?? []).map((a) => ({ ...a, latest: a.latest ? normVersion(a.latest) : undefined })), statuses: d.statuses ?? [] }),
    retry: noRetry,
  })
}

// guestAssetDetail：和所有者的 useAsset 同样的形状，给共用的素材抽屉用。
export function guestAssetDetail(token: string) {
  return function useGuestAsset(ref: string | null) {
    return useQuery({
      queryKey: gk.asset(token, ref ?? ''),
      queryFn: () => call<Schemas['AssetDetail']>(`${base(token)}/assets/${encodeURIComponent(ref!)}`),
      select: normAssetDetail,
      enabled: !!ref,
      retry: noRetry,
    })
  }
}

// postUpload：访客上传一个文件给素材的某一版（可上传的链接），先进分享者的待收队列。
export async function postUpload(token: string, asset: string, version: number, file: File, note: string) {
  const big = shareHostTooBig(file.size, t.guest.tooBigShareHost) // 分享地址经 Cloudflare 时先挡超过上限的文件（R-622）
  if (big) throw new Error(big)
  const fd = new FormData()
  fd.set('asset', asset)
  fd.set('version', String(version))
  fd.set('note', note)
  fd.set('file', file)
  return parse<GuestComment>(await accelPostForm(`${base(token)}/uploads`, fd)) // 访客上传可经加速地址（R-554）
}
