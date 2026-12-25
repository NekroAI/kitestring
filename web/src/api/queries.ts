import { keepPreviousData, useInfiniteQuery, useQuery, useQueryClient, type InfiniteData, type QueryClient } from '@tanstack/react-query'
import { useEffect, useState, useSyncExternalStore } from 'react'
import type { CatNames } from '../lib/assets'
import { applyListDelta, cmpDecision, cmpRequirement, createDeltaSync, type DeltaSyncController } from '../lib/deltaSync'
import { LiveLink, LiveRefused, POLL_WAIT, type LiveEvent } from '../lib/live'
import { flushDelay } from '../lib/liveGate'
import { applyLiveSessionMsg, type SessionMsgPush } from '../lib/liveTurns'
import { applySessionPreviewUpdate } from '../lib/workspace'
import { classifyQueryWave, createWakeCoalescer } from '../lib/recovery'
import { schedulePushSync } from '../lib/push'
import { api, unwrap, type Plan, type Requirement, type Schemas, type Session } from './client'
import type { paths } from './schema'

const normSession = (x: Omit<Session, 'requirements' | 'activity'> & { requirements?: Session['requirements'] | null; activity?: number[] | null }): Session => ({ ...x, requirements: x.requirements ?? [], activity: x.activity ?? [], ticks: x.ticks ?? [] })
const normReq = (x: Omit<Requirement, 'sessions'> & { sessions?: string[] | null }): Requirement => ({ ...x, sessions: x.sessions ?? [] })
const normPlan = (x: Schemas['Plan']): Plan => ({ ...x, stages: (x.stages ?? []).map((st) => ({ ...st, requirements: st.requirements ?? [] })) })

// 查询键按 SSE 主题组织，便于收到 changed 事件时整组失效。
export const qk = {
  auth: ['auth'] as const,
  sessions: ['sessions'] as const,
  session: (key: string) => ['sessions', 'detail', key] as const,
  turns: (key: string) => ['session-turns', key] as const,
  bgSessions: ['sessions', 'background'] as const,
  decisions: ['decisions', 'all'] as const,
  decision: (ref: string) => ['decisions', 'detail', ref] as const,
  requirements: ['requirements', 'all'] as const,
  requirement: (ref: string) => ['requirements', 'detail', ref] as const,
  plans: ['plans'] as const,
  devices: ['devices'] as const,
  projects: ['projects'] as const,
  projectPaths: (id: string) => ['projects', 'paths', id] as const,
  settings: ['settings'] as const,
  tokenPrices: ['settings', 'token-prices'] as const,
  cacheHolds: ['settings', 'cache-holds'] as const,
  rolePrompts: ['role-prompts'] as const,
  usage: ['usage'] as const,
  alerts: ['alerts'] as const,
}

// 范围查询参数（R-510）：单个项目可直接传 ID；工作空间传 { space_id }；不传为全部项目
export type ScopeQuery = { project_id?: string; space_id?: string }
type ScopeArg = string | ScopeQuery | undefined
const sq = (x: ScopeArg): ScopeQuery => (typeof x === 'string' ? (x ? { project_id: x } : {}) : { project_id: x?.project_id || undefined, space_id: x?.space_id || undefined })

export function useAuthStatus() {
  return useQuery({
    queryKey: qk.auth,
    queryFn: () => unwrap(api.GET('/api/auth/status')),
    staleTime: Infinity,
  })
}

// 会话增量推送（R-56）：Hub 每推一个会话就带一个递增序号。列表接口返回查询开始时的序号；
// 列表请求在途期间收到的、序号更大的推送，在列表回来后重新叠加上去，旧列表不会盖掉新推送。
type RawSessions = Awaited<ReturnType<typeof fetchSessions>>
type RawSession = RawSessions['sessions'] extends (infer T)[] | null | undefined ? T : never
type RawSessionDetail = Awaited<ReturnType<typeof fetchSessionDetail>>
const fetchSessions = () => unwrap(api.GET('/api/sessions'))
const patches = new Map<string, { rev: number; session: RawSession }>()
const lastLivePatchAt = new Map<string, number>()
function upsert(list: RawSession[], s: RawSession): RawSession[] {
  const next = list.some((x) => x.key === s.key) ? list.map((x) => (x.key === s.key ? s : x)) : [s, ...list]
  return next.sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))
}
async function loadSessions(): Promise<RawSessions> {
  const d = await fetchSessions()
  let list = d.sessions ?? []
  for (const [k, p] of patches) {
    if (p.rev <= d.rev) patches.delete(k)
    else list = upsert(list, p.session)
  }
  return { ...d, sessions: list }
}
function applySessionPatch(qc: QueryClient, rev: number, s: RawSession) {
  if (s.background) {
    // 后台任务（R-179）或回收的泄露空壳（R-429）不进主列表，并清掉已缓存的增量补丁
    patches.delete(s.key)
    qc.setQueryData<RawSessions>(qk.sessions, (old) => (old ? { ...old, sessions: (old.sessions ?? []).filter((x) => x.key !== s.key) } : old))
    void qc.invalidateQueries({ queryKey: qk.bgSessions, refetchType: 'active' })
    void qc.invalidateQueries({ queryKey: qk.session(s.key), exact: true, refetchType: 'active' })
    return
  }
  const cur = patches.get(s.key)
  if (cur && cur.rev >= rev) return // 同一会话只认更新的推送
  const prev = cur?.session
  patches.set(s.key, { rev, session: s })
  qc.setQueryData<RawSessions>(qk.sessions, (old) => (old ? { ...old, sessions: upsert(old.sessions ?? [], s) } : old))
  // 同步原地更新单会话详情缓存中的 session 字段，避免 ConversationPane 的 detailQ 与 listSession/turnsQ 错拍闪烁
  qc.setQueryData<RawSessionDetail>(qk.session(s.key), (old) => (old ? { ...old, session: s } : old))
  const structurallySame = !!prev && prev.state === s.state && prev.parked === s.parked && prev.turns === s.turns && (prev.unread_count ?? 0) === (s.unread_count ?? 0)
  const detailMetaChanged =
    !prev ||
    !structurallySame ||
    prev.retired_at !== s.retired_at ||
    prev.done_at !== s.done_at ||
    prev.last_interaction_at !== s.last_interaction_at ||
    prev.last_preview !== s.last_preview ||
    prev.compact?.status !== s.compact?.status
  if (detailMetaChanged) {
    void qc.invalidateQueries({ queryKey: qk.session(s.key), exact: true, refetchType: 'active' })
  }
  // R-909：若刚通过 session_msg 0ms 原地合入且会话状态/轮数/待命未变，或仅上下文/心跳字段变动，跳过重复整页 turns 补拉，避免高频全量反复刷新
  const liveAt = lastLivePatchAt.get(s.key) ?? 0
  const turnsRelevantChanged =
    detailMetaChanged ||
    prev.last_tool !== s.last_tool ||
    prev.last_tool_at !== s.last_tool_at ||
    prev.state_detail !== s.state_detail
  if (turnsRelevantChanged && !(liveAt > 0 && performance.now() - liveAt < 1500 && structurallySame)) {
    void qc.invalidateQueries({ queryKey: qk.turns(s.key), refetchType: 'active' })
  }
}

function oneLineLivePreview(s: string): string {
  for (const raw of s.trim().split('\n')) {
    const line = raw.replace(/^[#>\-*\s]+/, '').trim()
    if (line) return line.length > 120 ? `${line.slice(0, 120)}…` : line
  }
  return ''
}

function applySessionMsgPush(qc: QueryClient, push: SessionMsgPush) {
  if (!push.session_key) return
  if (push.kind === 'sync') {
    void qc.invalidateQueries({ queryKey: qk.turns(push.session_key), refetchType: 'active' })
    return
  }
  let needsRefetch = false
  qc.setQueryData<InfiniteData<TurnsPage>>(qk.turns(push.session_key), (old) => {
    const res = applyLiveSessionMsg(old, push)
    needsRefetch = res.needsRefetch
    if (res.patched) lastLivePatchAt.set(push.session_key, performance.now())
    return res.data
  })
  if (push.kind === 'message' && push.message?.phase === 'final' && push.message.text) {
    const preview = oneLineLivePreview(push.message.text)
    const at = push.message.at
    qc.setQueryData<RawSessions>(qk.sessions, (old) => {
      if (!old?.sessions) return old
      const idx = old.sessions.findIndex((x) => x.key === push.session_key)
      if (idx < 0) return old
      const cur = old.sessions[idx]
      const updated = applySessionPreviewUpdate(cur, preview, at)
      if (updated === cur) return old
      const next = [...old.sessions]
      next[idx] = updated
      return { ...old, sessions: next }
    })
  }
  if (needsRefetch) {
    void qc.invalidateQueries({ queryKey: qk.turns(push.session_key), refetchType: 'active' })
  }
}

// select 一律放在模块级（R-531）：写在调用处时每次渲染都是新函数，react-query 会对每个用到它的组件重新跑一遍 select
// 再做一次深比较（需求列表约 1MB），实时推送一来主线程就卡上百毫秒；函数不变时只在数据变了才重算。
const selSessions = (d: RawSessions) => ({ sessions: (d.sessions ?? []).map(normSession), devices: d.devices ?? [] })
const fetchBgSessions = () => unwrap(api.GET('/api/sessions', { params: { query: { background: true } } }))
const selBgSessions = (d: Awaited<ReturnType<typeof fetchBgSessions>>) => (d.sessions ?? []).map(normSession)
const fetchSessionDetail = (key: string) => unwrap(api.GET('/api/sessions/{key}', { params: { path: { key } } }))
const selSessionDetail = (d: Awaited<ReturnType<typeof fetchSessionDetail>>) => ({ session: normSession(d.session), events: d.events ?? [], lastReply: d.last_reply, handoffs: d.handoffs ?? [], relays: d.relays ?? [] })

export function useSessions() {
  return useQuery({
    queryKey: qk.sessions,
    queryFn: loadSessions,
    select: selSessions,
  })
}

// 后台任务（桌面应用自己发起的，如 Codex 项目建议，R-179）：不在 useSessions 里，只在 ⌘K 里按需拉取。
export function useBackgroundSessions(enabled: boolean) {
  return useQuery({
    queryKey: qk.bgSessions,
    queryFn: fetchBgSessions,
    select: selBgSessions,
    enabled,
  })
}

// 系统推送的公钥与已订阅的设备（R-49）
export function usePush() {
  return useQuery({ queryKey: ['settings', 'push'], queryFn: () => unwrap(api.GET('/api/push')), select: (d) => ({ publicKey: d.public_key, subs: d.subs ?? [] }) })
}

export function useSessionDetail(key: string | null) {
  return useQuery({
    queryKey: qk.session(key ?? ''),
    queryFn: () => fetchSessionDetail(key!),
    select: selSessionDetail,
    enabled: !!key,
  })
}

// 会话按轮的时间线（R-273）：最新一页在前，往上滚动时按 before 取更早的一页。
export type TurnsPage = Schemas['TurnsOutBody']
export function useSessionTurns(key: string | null) {
  return useInfiniteQuery({
    queryKey: qk.turns(key ?? ''),
    queryFn: ({ pageParam }) => unwrap(api.GET('/api/sessions/{key}/turns', { params: { path: { key: key! }, query: pageParam ? { before: pageParam } : {} } })),
    initialPageParam: '',
    getNextPageParam: (last) => (last.more && last.before ? last.before : undefined),
    enabled: !!key,
  })
}

export type DecisionStatus = 'pending' | 'answered' | 'delivered' | 'closed'

// 全部决策一次取回，在前端按状态分组；实时推送后按 rev 增量同步（R-536）。
type RawDecisions = Awaited<ReturnType<typeof fetchDecisions>>
const fetchDecisions = () => unwrap(api.GET('/api/decisions'))
const selDecisions = (d: RawDecisions) => d.decisions ?? []
export function useDecisions() {
  return useQuery({
    queryKey: qk.decisions,
    queryFn: fetchDecisions,
    select: selDecisions,
  })
}

// 单条决策详情（R-432）：不受最近 500 条列表上限限制；列表里已有时先直接用，避免闪烁。
export function useDecision(ref: string | null) {
  const qc = useQueryClient()
  return useQuery({
    queryKey: qk.decision(ref ?? ''),
    queryFn: () => unwrap(api.GET('/api/decisions/{ref}', { params: { path: { ref: ref! } } })),
    initialData: () => {
      if (!ref) return undefined
      const list = qc.getQueryData<RawDecisions>(qk.decisions)?.decisions
      return list?.find((x) => x.code === ref || x.id === ref)
    },
    initialDataUpdatedAt: () => qc.getQueryState(qk.decisions)?.dataUpdatedAt,
    enabled: !!ref,
    retry: false,
  })
}

// 推进受阻告警（R-642）：附件目录不可用、项目无在线主调度等
const fetchAlerts = () => unwrap(api.GET('/api/alerts'))
const selAlerts = (d: Awaited<ReturnType<typeof fetchAlerts>>) => d.alerts ?? []
export function useAlerts() {
  return useQuery({
    queryKey: qk.alerts,
    queryFn: fetchAlerts,
    select: selAlerts,
  })
}

// 参谋授权窗口与代答记录（R-163），projectId 为空时为全部项目。
const fetchGrants = (projectId?: string) => unwrap(api.GET('/api/grants', { params: { query: { project_id: projectId || undefined } } }))
const selGrants = (d: Awaited<ReturnType<typeof fetchGrants>>) => ({ grants: d.grants ?? [], proxied: d.proxied ?? [] })
export function useGrants(projectId?: string) {
  return useQuery({
    queryKey: ['grants', projectId ?? ''],
    queryFn: () => fetchGrants(projectId),
    select: selGrants,
  })
}

// 当前安排（R-245）：各项目生效中的安排，新的在前。
const fetchArrangements = () => unwrap(api.GET('/api/arrangements', { params: { query: {} } }))
const selArrangements = (d: Awaited<ReturnType<typeof fetchArrangements>>) => d.arrangements ?? []
export function useArrangements() {
  return useQuery({
    queryKey: ['arrangements'],
    queryFn: fetchArrangements,
    select: selArrangements,
  })
}

// 离开期间小结（R-165）：各项目离开期间的汇总、待验收需求上的参谋建议、参谋没代答的原因。
const fetchMorning = () => unwrap(api.GET('/api/morning'))
const selMorning = (d: Awaited<ReturnType<typeof fetchMorning>>) => ({ reports: d.reports ?? [], advice: d.advice ?? [], holds: d.holds ?? [] })
export function useMorning() {
  return useQuery({
    queryKey: ['morning'],
    queryFn: fetchMorning,
    select: selMorning,
  })
}

// 暂时离开（R-210）：离开中 / 最近一次离开，离开多久、主助理处理几件、推送几条。
export function useAway() {
  return useQuery({
    queryKey: ['away'],
    queryFn: () => unwrap(api.GET('/api/away')),
  })
}

// 离开时段报告（R-210）：你在各设备上处理了什么等；enabled 为 false 时不取。
export function useAwayReport(enabled: boolean) {
  return useQuery({
    queryKey: ['away', 'report'],
    queryFn: () => unwrap(api.GET('/api/away/report', { params: { query: {} } })),
    enabled,
  })
}

// 最近动态（R-296）：后端按时间线记录取最近 limit 条；mine 只看你做的。需求、决策、计划一变就刷新，
// 条数随栏高变化时保留上一份，不闪空。
const fetchActivity = (q: ScopeQuery, limit: number, mine: boolean) => unwrap(api.GET('/api/activity', { params: { query: { ...q, limit, mine: mine || undefined } } }))
const selActivity = (d: Awaited<ReturnType<typeof fetchActivity>>) => d.items ?? []
export function useActivity(scope: ScopeArg, limit: number, mine: boolean) {
  const q = sq(scope)
  return useQuery({
    queryKey: ['activity', q.project_id ?? '', q.space_id ?? '', limit, mine],
    queryFn: () => fetchActivity(q, limit, mine),
    select: selActivity,
    placeholderData: keepPreviousData,
  })
}

type RawRequirements = Awaited<ReturnType<typeof fetchRequirements>>
const fetchRequirements = () => unwrap(api.GET('/api/requirements'))
const selRequirements = (d: RawRequirements) => (d.requirements ?? []).map(normReq)
export function useRequirements() {
  return useQuery({
    queryKey: qk.requirements,
    queryFn: fetchRequirements,
    select: selRequirements,
  })
}

// 需求池盘面指标（R-133）：各状态条数、昨天新增 / 完成、草稿积压、近 7 天每日完成、每条进入当前状态的时间。
// 挂在 requirements 主题下，需求一变就跟着刷新；按浏览器时区算「昨天」。
const fetchPool = (q: ScopeQuery) => unwrap(api.GET('/api/requirement-pool', { params: { query: { ...q, tz_offset: String(-new Date().getTimezoneOffset()) } } }))
const selPool = (d: Awaited<ReturnType<typeof fetchPool>>) => ({ ...d, items: d.items ?? [], done_daily: d.done_daily ?? [] })
export function usePool(scope?: ScopeArg) {
  const q = sq(scope)
  return useQuery({
    queryKey: ['requirements', 'pool', q.project_id ?? '', q.space_id ?? ''],
    queryFn: () => fetchPool(q),
    select: selPool,
  })
}

// 今日情况汇总（R-516）：工作台左栏无待处理事项时展示今天验收通过的需求与 commits 表的提交（含 CI）。
// 挂在 requirements 主题下，需求验收、提交采集、CI 刷新时自动失效重取。
export type TodaySummary = Schemas['TodaySummary']
export type TodayAccepted = Schemas['TodayAccepted']
export type TodayCommit = Schemas['TodayCommit']

const fetchToday = (q: ScopeQuery, tzOffset: number) => unwrap(api.GET('/api/today', { params: { query: { ...q, tz_offset: tzOffset, limit: 12 } } }))
const selToday = (d: Awaited<ReturnType<typeof fetchToday>>) => ({ ...d, accepted: d.accepted ?? [], commits: (d.commits ?? []).map((c) => ({ ...c, req_codes: c.req_codes ?? [] })) })
export function useToday(scope?: ScopeArg, enabled = true) {
  const q = sq(scope)
  const tzOffset = -new Date().getTimezoneOffset()
  return useQuery({
    queryKey: ['requirements', 'today', q.project_id ?? '', q.space_id ?? '', tzOffset],
    queryFn: () => fetchToday(q, tzOffset),
    select: selToday,
    enabled,
    placeholderData: keepPreviousData,
  })
}

export const requirementQuery = (ref: string) => ({
  queryKey: qk.requirement(ref),
  queryFn: () => unwrap(api.GET('/api/requirements/{ref}', { params: { path: { ref } } })),
})

export function useRequirement(ref: string | null) {
  return useQuery({
    ...requirementQuery(ref ?? ''),
    select: normReq,
    enabled: !!ref,
  })
}

// usePrefetchReqs：抽屉里提前取再往外一件的详情（邻件本身已经画在带子上，数据随之取好），连续翻页时露出来的不是骨架（R-73）
export function usePrefetchReqs(codes: (string | undefined)[]) {
  const qc = useQueryClient()
  const key = codes.filter(Boolean).join(',')
  useEffect(() => {
    for (const c of key ? key.split(',') : []) void qc.prefetchQuery({ ...requirementQuery(c), staleTime: 15_000 })
  }, [key, qc])
}

const fetchPlans = () => unwrap(api.GET('/api/plans'))
const selPlans = (d: Awaited<ReturnType<typeof fetchPlans>>) => (d.plans ?? []).map(normPlan)
export function usePlans() {
  return useQuery({
    queryKey: qk.plans,
    queryFn: fetchPlans,
    select: selPlans,
  })
}

// 分享（R-281）：所有者的分享列表、单个分享、新建 / 编辑时的勾选列表。挂在 shares 主题下，需求和计划变了也跟着刷新（标题、状态、范围）。
export type ShareView = Schemas['ShareView']
export type ShareLinkView = Schemas['ShareLinkView']
const normShare = (x: ShareView) => ({ ...x, items: x.items ?? [], links: x.links ?? [], scope: { ...x.scope, nodes: x.scope.nodes ?? [] } })
export type Share = ReturnType<typeof normShare>

// 分享列表按范围过滤（R-510）
const fetchShares = (q: ScopeQuery) => unwrap(api.GET('/api/shares', { params: { query: q } }))
const selShares = (d: Awaited<ReturnType<typeof fetchShares>>) => (d.shares ?? []).map(normShare)
export function useShares(scope?: ScopeArg) {
  const q = sq(scope)
  return useQuery({
    queryKey: ['shares', 'list', q.project_id ?? '', q.space_id ?? ''],
    queryFn: () => fetchShares(q),
    select: selShares,
  })
}

export function useShare(id: string | undefined) {
  return useQuery({
    queryKey: ['shares', 'detail', id ?? ''],
    queryFn: () => unwrap(api.GET('/api/shares/{id}', { params: { path: { id: id! } } })),
    select: normShare,
    enabled: !!id,
  })
}

// 凭据（R-295）：列表和单条（详情时间线）；值永不下发。挂在 secrets 主题下，决策变了（申请被处理）也刷新。
export type Secret = Schemas['Secret']
export type SecretLog = Schemas['SecretLog']
const normSecret = (x: Secret) => ({ ...x, fields: x.fields ?? [], projects: x.projects ?? [], project_names: x.project_names ?? [], allowed: x.allowed ?? [] })
export type SecretView = ReturnType<typeof normSecret>

const fetchSecrets = () => unwrap(api.GET('/api/secrets'))
const selSecrets = (d: Awaited<ReturnType<typeof fetchSecrets>>) => (d.secrets ?? []).map(normSecret)
export function useSecrets() {
  return useQuery({
    queryKey: ['secrets', 'list'],
    queryFn: fetchSecrets,
    select: selSecrets,
  })
}

// useSecret：ref 可以是 ID、名字或申请的决策编号 D-x
export function useSecret(ref: string | undefined) {
  return useQuery({
    queryKey: ['secrets', 'detail', ref ?? ''],
    queryFn: () => unwrap(api.GET('/api/secrets/{ref}', { params: { path: { ref: ref! } } })),
    select: (d) => ({ secret: normSecret(d.secret), logs: d.logs ?? [] }),
    enabled: !!ref,
    retry: false,
  })
}

// 待收的访客留言（R-281 第 4 段）：全部分享的，早的在前；进「待处理」，侧边栏「分享」的数字也数它。
export type ShareComment = Schemas['ShareCommentView']
const fetchShareComments = () => unwrap(api.GET('/api/share-comments'))
const selShareComments = (d: Awaited<ReturnType<typeof fetchShareComments>>) => (d.comments ?? []).map((c) => ({ ...c, choices: c.choices ?? [] }))
export function useShareComments() {
  return useQuery({
    queryKey: ['shares', 'comments'],
    queryFn: fetchShareComments,
    select: selShareComments,
  })
}

export function useShareCandidates(projectId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: ['shares', 'candidates', projectId ?? ''],
    queryFn: () => unwrap(api.GET('/api/shares/candidates', { params: { query: { project_id: projectId || undefined } } })),
    select: (d) => (d.nodes ?? []).map((n) => ({ ...n, parents: n.parents ?? [] })),
    enabled,
  })
}

// 发出地址（R-636）：设置里填了的地址和默认值；每次打开都重新取，默认值不记上次的选择。
export type ShareAddrChoice = Schemas['ShareAddrChoice']
export function useShareAddrs() {
  return useQuery({
    queryKey: ['shares', 'addrs'],
    queryFn: () => unwrap(api.GET('/api/shares/addrs')),
    staleTime: 0,
  })
}

// 资源库（R-351）：一次取全部项目的素材（带最新版本），项目、批次、类别、状态在页面里筛（lib/assets）；
// 素材详情带全部版本，抽屉里看大图、3D、版本对比用。推送后 Hub 发 assets 主题，两者都重新取。
export type Asset = Schemas['Asset']
export type AssetVersion = Schemas['AssetVersion']
export const normVersion = (v: AssetVersion) => ({ ...v, previews: v.previews ?? [], size: v.size ?? [], pixels: v.pixels ?? [] })

const fetchAssets = () => unwrap(api.GET('/api/assets'))
// byProject（R-510）：各项目自己的类别 / 细类中文名，资源库分段和单项目浏览用它；categoryNames 是全部项目合在一起的（同名类别取先读到的项目）
const selAssets = (d: Awaited<ReturnType<typeof fetchAssets>>) => ({
  assets: (d.assets ?? []).map((a) => ({ ...a, latest: a.latest ? normVersion(a.latest) : undefined })),
  statuses: d.statuses ?? [],
  categoryNames: (d.facets?.category_names ?? {}) as CatNames,
  byProject: (d.facets?.category_names_by_project ?? {}) as Record<string, CatNames | undefined>,
})
export function useAssets() {
  return useQuery({
    queryKey: ['assets', 'list'],
    queryFn: fetchAssets,
    select: selAssets,
  })
}

// useAssetReviewers（R-393）：授权了批量审素材的会话键（ks asset review，默认没有）。授权变化时 Hub 推送 sessions。
export function useAssetReviewers() {
  return useQuery({
    queryKey: ['sessions', 'asset-reviewers'],
    queryFn: () => unwrap(api.GET('/api/asset-reviewers')),
    select: (d) => d.sessions ?? [],
  })
}

// normAssetDetail：素材详情的空数组补齐（访客页 R-365 也用）。
export const normAssetDetail = (d: Schemas['AssetDetail']) => ({
  ...d,
  latest: d.latest ? normVersion(d.latest) : undefined,
  versions: (d.versions ?? []).map(normVersion),
  reviews: (d.reviews ?? []).map((r) => ({ ...r, files: r.files ?? [] })),
  attachments: d.attachments ?? [],
})

export function useAsset(ref: string | null) {
  return useQuery({
    queryKey: ['assets', 'detail', ref ?? ''],
    queryFn: () => unwrap(api.GET('/api/assets/{ref}', { params: { path: { ref: ref! } } })),
    select: normAssetDetail,
    enabled: !!ref,
    retry: false,
  })
}

// 侧边栏「资源库」旁的待审数（R-351 第 4 步）：全部项目各状态的素材数，推送、审核后随 assets 主题刷新。
export function useAssetCounts() {
  return useQuery({
    queryKey: ['assets', 'counts'],
    queryFn: () => unwrap(api.GET('/api/asset-counts')),
    select: (d) => d.counts ?? {},
  })
}

const fetchDevices = () => unwrap(api.GET('/api/devices'))
const selDevices = (d: Awaited<ReturnType<typeof fetchDevices>>) => d.devices ?? []
export function useDevices() {
  return useQuery({
    queryKey: qk.devices,
    queryFn: fetchDevices,
    select: selDevices,
  })
}

const fetchProjects = () => unwrap(api.GET('/api/projects'))
const selProjects = (d: Awaited<ReturnType<typeof fetchProjects>>) => ({ projects: d.projects ?? [], workspaces: d.workspaces ?? [] })
export function useProjects() {
  return useQuery({
    queryKey: qk.projects,
    queryFn: fetchProjects,
    select: selProjects,
  })
}

// 项目在各设备上的本机路径映射（R-627），挂在 projects 主题下随项目更新刷新。
const fetchProjectPaths = (id: string) => unwrap(api.GET('/api/projects/{id}/paths', { params: { path: { id } } }))
const selProjectPaths = (d: Awaited<ReturnType<typeof fetchProjectPaths>>) => d.paths ?? []
export function useProjectPaths(id: string | undefined) {
  return useQuery({
    queryKey: qk.projectPaths(id ?? ''),
    queryFn: () => fetchProjectPaths(id!),
    select: selProjectPaths,
    enabled: !!id,
  })
}

export function useSettings() {
  return useQuery({
    queryKey: qk.settings,
    queryFn: () => unwrap(api.GET('/api/settings')),
  })
}

// 各模型的价格（R-206，选填）：四项都填了的模型才显示金额
export function useTokenPrices() {
  return useQuery({
    queryKey: qk.tokenPrices,
    queryFn: () => unwrap(api.GET('/api/token-prices')),
    staleTime: 5 * 60_000,
  })
}

// 各来源手填的缓存保留时长（R-207，选填）：拿不到档位的来源填了才显示缓存余温
export function useCacheHolds() {
  return useQuery({
    queryKey: qk.cacheHolds,
    queryFn: () => unwrap(api.GET('/api/cache-holds')),
    staleTime: 5 * 60_000,
  })
}

export type UsageRange = 'today' | '7d' | '30d' | '90d' | 'month' | 'all' | 'custom'
export type UsageGroupBy = 'device' | 'harness' | 'model' | 'project' | 'role' | 'token_kind'
export type UsageDim = 'device' | 'harness' | 'device_harness' | 'model' | 'project' | 'req' | 'role' | 'session'
export type UsageDrilldownDim = Exclude<UsageDim, 'session'>
export type UsageScope = 'all' | 'main' | 'subagent'

export type UsageQueryParams = {
  range: UsageRange
  from?: string
  to?: string
  device_id?: string
  harness?: string
  model?: string
  project_id?: string
  space_id?: string // 工作空间范围（R-510）
  role?: string
  scope?: UsageScope
  group_by?: UsageGroupBy
}

// 用量统计页聚合（R-422、R-423）：概览、趋势、8 维归因与浪费诊断
export function useUsage(params: UsageQueryParams, opts?: { enabled?: boolean; refetchInterval?: number }) {
  const tzOffset = -new Date().getTimezoneOffset()
  const enabled = (opts?.enabled ?? true) && (params.range !== 'custom' || (!!params.from && !!params.to))
  return useQuery({
    queryKey: [
      'usage',
      'overview',
      params.range,
      params.from ?? '',
      params.to ?? '',
      params.device_id ?? '',
      params.harness ?? '',
      params.model ?? '',
      params.project_id ?? '',
      params.space_id ?? '',
      params.role ?? '',
      params.scope ?? 'all',
      params.group_by ?? 'harness',
      tzOffset,
    ],
    queryFn: () =>
      unwrap(
        api.GET('/api/usage', {
          params: {
            query: {
              range: params.range,
              from: params.range === 'custom' ? params.from : undefined,
              to: params.range === 'custom' ? params.to : undefined,
              tz_offset: tzOffset,
              device_id: params.device_id || undefined,
              harness: params.harness || undefined,
              model: params.model || undefined,
              project_id: params.project_id || undefined,
              space_id: params.space_id || undefined,
              role: params.role || undefined,
              scope: params.scope || 'all',
              group_by: params.group_by || 'harness',
            },
          },
        }),
      ),
    enabled,
    refetchInterval: opts?.refetchInterval,
    placeholderData: keepPreviousData,
  })
}

// 用量归因下钻（R-422、R-423）：某维度条目下的四项 Token 构成、模型拆解与高耗会话列表
export function useUsageDrilldown(params: Omit<UsageQueryParams, 'group_by'>, dim: UsageDrilldownDim | null, key: string | null) {
  const tzOffset = -new Date().getTimezoneOffset()
  const enabled = !!dim && !!key && (params.range !== 'custom' || (!!params.from && !!params.to))
  return useQuery({
    queryKey: [
      'usage',
      'drilldown',
      dim ?? '',
      key ?? '',
      params.range,
      params.from ?? '',
      params.to ?? '',
      params.device_id ?? '',
      params.harness ?? '',
      params.model ?? '',
      params.project_id ?? '',
      params.space_id ?? '',
      params.role ?? '',
      params.scope ?? 'all',
      tzOffset,
    ],
    queryFn: () =>
      unwrap(
        api.GET('/api/usage/drilldown', {
          params: {
            query: {
              dim: dim!,
              key: key!,
              range: params.range,
              from: params.range === 'custom' ? params.from : undefined,
              to: params.range === 'custom' ? params.to : undefined,
              tz_offset: tzOffset,
              device_id: params.device_id || undefined,
              harness: params.harness || undefined,
              model: params.model || undefined,
              project_id: params.project_id || undefined,
              space_id: params.space_id || undefined,
              role: params.role || undefined,
              scope: params.scope || 'all',
            },
          },
        }),
      ),
    enabled,
  })
}

// 通讯页（R-249）：项目里的在线会话、消息与广播、送达状态。挂在 decisions 主题下，团队消息一变就重取；
// 送达状态还跟着会话状态变（会话待命 / 结束），会话推送不走 changed 主题，另外每 30 秒补拉一次。
// 通讯（R-510）：按范围查询，全部 / 工作空间范围合并查看多个项目
export function useComms(scope: ScopeArg, since: string, dayStart: string, ended: boolean) {
  const q = sq(scope)
  return useQuery({
    queryKey: ['decisions', 'comms', q.project_id ?? '', q.space_id ?? '', since, dayStart, ended],
    queryFn: () => unwrap(api.GET('/api/comms', { params: { query: { ...q, since, day_start: dayStart, ended: ended || undefined } } })),
    refetchInterval: 30_000,
    placeholderData: (prev) => prev,
  })
}

// 连接（R-507）：外部事件接收地址与事件。挂在 hooks 主题下（Hub 收到事件、改规则、审批后推送），决策变了（开通、唤醒规则审批）也刷新。
export type HookView = Schemas['HookView']
export type HookEvent = Schemas['HookEvent']
export type HookRule = Schemas['HookRule']
export type HookEventType = Schemas['HookEventType']
export function useHooks(scope: ScopeArg) {
  const q = sq(scope)
  return useQuery({
    queryKey: ['hooks', 'list', q.project_id ?? '', q.space_id ?? ''],
    queryFn: () => unwrap(api.GET('/api/hooks', { params: { query: q } })),
    select: (d) => ({ ...d, hooks: d.hooks ?? [] }),
    placeholderData: (prev) => prev,
  })
}

export type HookEventsQuery = NonNullable<paths['/api/hooks/events']['get']['parameters']['query']>
export function useHookEvents(query: HookEventsQuery) {
  return useQuery({
    queryKey: ['hooks', 'events', JSON.stringify(query)],
    queryFn: () => unwrap(api.GET('/api/hooks/events', { params: { query } })),
    select: (d) => ({ ...d, events: d.events ?? [] }),
    placeholderData: keepPreviousData,
  })
}

export function useHookEvent(ref: string | null) {
  return useQuery({
    queryKey: ['hooks', 'event', ref ?? ''],
    queryFn: () => unwrap(api.GET('/api/hooks/events/{ref}', { params: { path: { ref: ref! } } })),
    enabled: !!ref,
    retry: false,
  })
}

// 导航「通讯」旁的黄色数字：所有项目里长时间未送达、用户能处理的消息（R-478，D-6576）。
export function useCommsPending() {
  return useQuery({
    queryKey: ['decisions', 'comms-pending'],
    queryFn: () => unwrap(api.GET('/api/comms/pending')),
    select: (d) => ({ count: d.count, projects: d.projects ?? [] }),
    refetchInterval: 60_000,
  })
}

// 单条团队消息详情与上下文回复链（R-424）：抽屉打开时拉取原消息链与后续回复，超出时间窗也不剪断。
export function useCommsMessage(code: string | null) {
  return useQuery({
    queryKey: ['decisions', 'comms-message', code ?? ''],
    queryFn: () => unwrap(api.GET('/api/comms/messages/{code}', { params: { path: { code: code! } } })),
    enabled: !!code,
    retry: false,
  })
}

// 单条定向交班记录详情（R-426）：抽屉打开时拉取完整三栏交接与 /resume 指引。
export function useCommsRelay(code: string | null) {
  return useQuery({
    queryKey: ['decisions', 'comms-relay', code ?? ''],
    queryFn: () => unwrap(api.GET('/api/comms/relays/{code}', { params: { path: { code: code! } } })),
    enabled: !!code,
    retry: false,
  })
}

// 增量同步控制器（R-536）：需求列表与决策列表按 rev 增量拉取并局部更新，
// 版本对不上 / reset / 网络失败 / 慢客户端 resync 时自动回退整份拉取。
const DECISION_LIST_LIMIT = 500
const reqSyncMap = new WeakMap<QueryClient, DeltaSyncController>()
const decSyncMap = new WeakMap<QueryClient, DeltaSyncController>()
let deltaInFlight = 0

function trackDelta<T>(fn: () => Promise<T>): Promise<T> {
  deltaInFlight++
  return fn().finally(() => {
    deltaInFlight--
  })
}

function getReqSync(qc: QueryClient): DeltaSyncController {
  let ctrl = reqSyncMap.get(qc)
  if (!ctrl) {
    ctrl = createDeltaSync({
      getRev: () => qc.getQueryData<RawRequirements>(qk.requirements)?.rev,
      fetchDelta: (sinceRev) =>
        trackDelta(async () => {
          const delta = await unwrap(api.GET('/api/requirements/changes', { params: { query: { since_rev: sinceRev } } }))
          const old = qc.getQueryData<RawRequirements>(qk.requirements)
          if (!old) return 'reset'
          const prevList = old.requirements ?? []
          const res = applyListDelta({
            current: prevList,
            currentRev: old.rev,
            delta,
            compare: cmpRequirement,
          })
          if (res.status === 'reset') return 'reset'
          if (res.status === 'applied') {
            qc.setQueryData<RawRequirements>(qk.requirements, { ...old, rev: res.rev, requirements: res.list })
            const affectedSessions = new Set<string>()
            const noteReqSessions = (r?: { sessions?: string[] | null; offered_to?: string; created_by?: string }) => {
              if (!r) return
              for (const k of r.sessions ?? []) if (k) affectedSessions.add(k)
              if (r.offered_to) affectedSessions.add(r.offered_to)
              if (r.created_by && r.created_by.includes(':')) affectedSessions.add(r.created_by)
            }
            for (const r of delta.items ?? []) {
              noteReqSessions(r)
              noteReqSessions(prevList.find((x) => x.id === r.id))
              void qc.invalidateQueries({ queryKey: qk.requirement(r.code), exact: true })
              void qc.invalidateQueries({ queryKey: qk.requirement(r.id), exact: true })
            }
            for (const id of delta.deleted ?? []) {
              const prev = prevList.find((x) => x.id === id)
              noteReqSessions(prev)
              if (prev) qc.removeQueries({ queryKey: qk.requirement(prev.code), exact: true })
              qc.removeQueries({ queryKey: qk.requirement(id), exact: true })
            }
            // 仅精准失效与本次需求变更相关的会话 turns，避免多项目并行时无关需求触发当前聊天流频繁重拉
            for (const key of affectedSessions) {
              void qc.invalidateQueries({ queryKey: qk.turns(key), refetchType: 'active' })
            }
          }
          return 'applied'
        }),
      refetchFull: () =>
        trackDelta(async () => {
          await qc.invalidateQueries({ queryKey: qk.requirements, exact: true })
          void qc.invalidateQueries({ queryKey: ['requirements', 'detail'] })
          void qc.invalidateQueries({ queryKey: ['session-turns'], refetchType: 'active' })
        }),
    })
    reqSyncMap.set(qc, ctrl)
  }
  return ctrl
}

function getDecSync(qc: QueryClient): DeltaSyncController {
  let ctrl = decSyncMap.get(qc)
  if (!ctrl) {
    ctrl = createDeltaSync({
      getRev: () => qc.getQueryData<RawDecisions>(qk.decisions)?.rev,
      fetchDelta: (sinceRev) =>
        trackDelta(async () => {
          const delta = await unwrap(api.GET('/api/decisions/changes', { params: { query: { since_rev: sinceRev } } }))
          const old = qc.getQueryData<RawDecisions>(qk.decisions)
          if (!old) return 'reset'
          const prevList = old.decisions ?? []
          const res = applyListDelta({
            current: prevList,
            currentRev: old.rev,
            delta,
            compare: cmpDecision,
            limit: DECISION_LIST_LIMIT,
          })
          if (res.status === 'reset') return 'reset'
          if (res.status === 'applied') {
            qc.setQueryData<RawDecisions>(qk.decisions, { ...old, rev: res.rev, decisions: res.list })
            const affectedSessions = new Set<string>()
            const noteDecSessions = (d?: { session_key?: string; origin_session?: string; assigned_by?: string }) => {
              if (!d) return
              if (d.session_key) affectedSessions.add(d.session_key)
              if (d.origin_session) affectedSessions.add(d.origin_session)
              if (d.assigned_by) affectedSessions.add(d.assigned_by)
            }
            for (const d of delta.items ?? []) {
              noteDecSessions(d)
              noteDecSessions(prevList.find((x) => x.id === d.id))
              // 单条详情结构与列表项完全一致，若已打开则原地更新，省去二次请求
              if (qc.getQueryData(qk.decision(d.code)) !== undefined) qc.setQueryData(qk.decision(d.code), d)
              if (qc.getQueryData(qk.decision(d.id)) !== undefined) qc.setQueryData(qk.decision(d.id), d)
            }
            for (const id of delta.deleted ?? []) {
              const prev = prevList.find((x) => x.id === id)
              noteDecSessions(prev)
              if (prev) qc.removeQueries({ queryKey: qk.decision(prev.code), exact: true })
              qc.removeQueries({ queryKey: qk.decision(id), exact: true })
            }
            // 仅精准失效与本次决策/团队消息变更相关的会话 turns，避免其他项目消息惊动当前聊天页
            for (const key of affectedSessions) {
              void qc.invalidateQueries({ queryKey: qk.turns(key), refetchType: 'active' })
            }
          }
          return 'applied'
        }),
      refetchFull: () =>
        trackDelta(async () => {
          await qc.invalidateQueries({ queryKey: qk.decisions, exact: true })
          void qc.invalidateQueries({ queryKey: ['decisions', 'detail'] })
          void qc.invalidateQueries({ queryKey: ['session-turns'], refetchType: 'active' })
        }),
    })
    decSyncMap.set(qc, ctrl)
  }
  return ctrl
}

// 需求 / 决策的轻量派生查询（主列表 ['requirements', 'all'] 与 ['decisions', 'all'] 走上面的增量同步，不放进这里）
const reqDerivedKeys: readonly (readonly string[])[] = [
  ['requirements', 'pool'],
  ['requirements', 'today'],
  ['requirements', 'commits'],
]
const commsOnlyKeys: readonly (readonly string[])[] = [
  ['decisions', 'comms'],
  ['decisions', 'comms-pending'],
  ['decisions', 'comms-message'],
  ['decisions', 'comms-relay'],
]
const decDerivedKeys: readonly (readonly string[])[] = [...commsOnlyKeys, ['decisions', 'chain']]

// 主题 → 需要失效的查询前缀（全量需求 / 决策列表由增量同步器处理，受影响会话的 session-turns 由增量同步精准定向失效，避免跨项目广播引发当前聊天区频繁重拉）。
const topicKeys: Record<string, readonly (readonly string[])[]> = {
  sessions: [['sessions'], ['scopes'], ['discussions']],
  decisions: [...decDerivedKeys, ['grants'], ['morning'], ['activity'], ['secrets'], ['scopes'], ['hooks'], ['discussions']],
  comms: [...commsOnlyKeys, ['scopes']],
  grants: [['grants'], ['morning']],
  morning: [['morning']],
  away: [['away'], ['morning'], ['grants']],
  requirements: [...reqDerivedKeys, ['plans'], ['morning'], ['shares'], ['activity'], ['scopes']],
  plans: [['plans'], ['shares'], ['activity']],
  shares: [['shares'], ['discussions']],
  // 访客讨论（R-556）：有人发言、参与者变化、暂停 / 恢复
  discussions: [['discussions']],
  secrets: [['secrets']],
  devices: [['devices'], ['sessions']],
  projects: [['projects'], ['sessions'], ...reqDerivedKeys, ['plans'], ['morning'], ['activity'], ['scopes']],
  // 工作空间（R-510）
  spaces: [['spaces'], ['scopes']],
  settings: [['settings'], ['usage']],
  orphans: [['orphans']],
  arrangements: [['arrangements']],
  assets: [['assets'], ['scopes']],
  alerts: [['alerts']],
}

// laneSink：泳道时间线（R-205）的实时推送与断线后补拉，由 app/laneFeed 接上。
export const laneSink: { push: (p: unknown) => void; resync: () => void } = { push: () => {}, resync: () => {} }

// refreshTopics：按主题刷新缓存；需求与决策主列表默认增量拉取，带 resync 标记时强制整份重拉。
// 供 SSE 推送与前端写操作（actions.ts）共用，避免写操作后也整份重拉 1MB+ 列表。
export function refreshTopics(qc: QueryClient, topics: string[]) {
  const resync = topics.includes('resync')
  const wantReq = resync || topics.includes('requirements') || topics.includes('projects')
  const wantDec = resync || topics.includes('decisions') || topics.includes('comms')
  if (wantReq) void getReqSync(qc).sync({ forceFull: resync })
  if (wantDec) void getDecSync(qc).sync({ forceFull: resync })

  const seen = new Set<string>()
  const invalidate = (key: readonly string[]) => {
    const id = key.join('\0')
    if (seen.has(id)) return
    seen.add(id)
    // session-turns 仅刷新当前活跃会话视图，防止切换后后台会话反复全量补拉（R-909）
    if (key[0] === 'session-turns') {
      void qc.invalidateQueries({ queryKey: key, refetchType: 'active' })
      return
    }
    void qc.invalidateQueries({ queryKey: key })
  }
  for (const topic of topics) {
    if (topic === 'resync') continue
    if (topic === 'lanes') {
      laneSink.resync() // 推送丢过（慢客户端），泳道时间线补拉一次
      continue
    }
    const mapped = topicKeys[topic]
    if (mapped) {
      for (const key of mapped) invalidate(key)
    } else {
      invalidate([topic])
    }
  }
}

// 推送来的补拉避开正在进行的触摸、滚动与输入法组合态（R-531 / Mobile V2，lib/liveGate.ts）：
// 手指按着、刚滚过或正在中文输入法拼字时先攒着，停手后一起拉，最多攒 2 秒。
const queued = new Set<string>()
let queuedSince = 0
let flushTimer: number | undefined
let touching = 0
let composing = false
let lastInput = 0
let gateQc: QueryClient | null = null
// liveQueued：有攒着还没补拉的主题或正在进行的增量同步（提交后等数据到位时一并等它，lib/settle.ts）
export const liveQueued = () => queued.size > 0 || deltaInFlight > 0
const flush = () => {
  flushTimer = undefined
  if (!gateQc || !queued.size) return
  const wait = flushDelay({ now: performance.now(), active: touching > 0 || composing, lastInput, since: queuedSince })
  if (wait > 0) {
    flushTimer = window.setTimeout(flush, wait)
    return
  }
  const topics = [...queued]
  queued.clear()
  refreshTopics(gateQc, topics)
}
function queueTopics(qc: QueryClient, topics: string[]) {
  gateQc = qc
  if (!queued.size) queuedSince = performance.now()
  for (const t of topics) queued.add(t)
  if (flushTimer === undefined) flush()
}
if (typeof document !== 'undefined') {
  const opts = { capture: true, passive: true } as const
  const input = () => (lastInput = performance.now())
  document.addEventListener('touchstart', (e) => ((touching = e.touches.length), input()), opts)
  document.addEventListener('touchend', (e) => ((touching = e.touches.length), input()), opts)
  document.addEventListener('touchcancel', (e) => ((touching = e.touches.length), input()), opts)
  document.addEventListener('compositionstart', () => ((composing = true), input()), opts)
  document.addEventListener('compositionend', () => ((composing = false), input()), opts)
  document.addEventListener('scroll', input, opts)
  document.addEventListener('wheel', input, opts)
}

// 服务端每 20 秒发一次心跳；超过这么久什么都没收到，就认定连接已经悄悄断了（手机切后台再回来常见）。
const SILENT_MS = 50_000

// 实时连接的状态与服务端时钟（R-170）：工作台断线时整体静止变灰；时间线按服务端时间画，
// 本机时钟偏了也不会把刻度画到「现在」右边。偏差取自 hello / ping 里带的服务端时间。
let liveOn = true
let skew = 0
const liveSubs = new Set<() => void>()
const setLive = (on: boolean) => {
  if (on === liveOn) return
  liveOn = on
  liveSubs.forEach((f) => f())
}
const syncClock = (data: string) => {
  try {
    const n = (JSON.parse(data) as { now?: number }).now
    if (typeof n === 'number' && n > 0) skew = n - Date.now()
  } catch {
    /* 旧版 Hub 的心跳不带时间 */
  }
}
// serverNow：按服务端时钟的「现在」（毫秒）
export const serverNow = () => Date.now() + skew
export const useConnected = () =>
  useSyncExternalStore(
    (f) => {
      liveSubs.add(f)
      return () => liveSubs.delete(f)
    },
    () => liveOn,
  )

// 实时推送被反向代理缓冲、已改用长轮询（R-556）：只在设置页「访问地址」的实时推送一行标明，界面别处不提示。
let streamBuffered = false
const bufferedSubs = new Set<() => void>()
export const useStreamBuffered = () =>
  useSyncExternalStore(
    (f) => {
      bufferedSubs.add(f)
      return () => bufferedSubs.delete(f)
    },
    () => streamBuffered,
  )

type StreamPoll = { hello?: boolean; boot: string; rev: number; now: number; events: LiveEvent[] }
async function getPoll(url: string, signal: AbortSignal): Promise<StreamPoll> {
  const res = await fetch(url, { signal, cache: 'no-store' })
  if (!res.ok) throw res.status >= 400 && res.status < 500 ? new LiveRefused(String(res.status)) : new Error(String(res.status))
  return (await res.json()) as StreamPoll
}

// useLiveUpdates 订阅 /api/stream，收到 changed 事件时让对应查询失效；断线自动重连。
// 浏览器在切后台、换网络后常常留着一条“看似打开、其实已断”的连接，不报错也不重连（R-65）：
// 心跳超时、回到前台、网络恢复时都主动重连，并在重连后补拉全部数据。
// 事件流被反向代理缓冲（3 秒收不到 hello）时改用 /api/stream/poll 长轮询，消息走同一套处理（R-556，lib/live.ts）。
export function useLiveUpdates(enabled: boolean) {
  const qc = useQueryClient()
  const [connected, setConnected] = useState(true)
  useEffect(() => {
    if (!enabled) return
    let everConnected = false
    let lastBoot = ''
    let wave2Timer: number | undefined
    let lastSeen = Date.now()
    const wake = createWakeCoalescer({ minGapMs: 1500, silentMs: 20_000 })
    const seen = () => {
      lastSeen = Date.now()
    }
    // 长轮询的游标：握手给出，之后每次换成响应里的 rev
    let cursor = { rev: 0, boot: '' }

    const handlers: Record<string, (data: string) => void> = {
      ping: (data) => syncClock(data),
      session_msg: (data) => {
        try {
          const p = JSON.parse(data) as SessionMsgPush
          applySessionMsgPush(qc, p)
        } catch {
          void qc.invalidateQueries({ queryKey: ['session-turns'], refetchType: 'active' })
        }
      },
      session: (data) => {
        try {
          const p = JSON.parse(data) as { rev: number; session: RawSession }
          applySessionPatch(qc, p.rev, p.session)
          // R-588：当前打开的讨论里有这个会话且其在线 / 状态变化时，及时刷新讨论详情以更新 AI 实时状态（延迟 < 3 秒）
          const hit = qc.getQueriesData<{ members?: { session_key?: string; session_state?: string; online?: boolean }[] }>({ queryKey: ['discussions', 'detail'] }).some(([, d]) =>
            d?.members?.some((m) => m.session_key === p.session.key && (m.session_state !== p.session.state || m.online !== (!p.session.ended_at && p.session.state !== 'ended' && p.session.state !== 'lost'))),
          )
          if (hit) void qc.invalidateQueries({ queryKey: ['discussions', 'detail'] })
        } catch {
          void qc.invalidateQueries({ queryKey: qk.sessions })
        }
      },
      lane: (data) => {
        try {
          laneSink.push(JSON.parse(data))
        } catch {
          laneSink.resync()
        }
      },
      changed: (data) => {
        let raw = data
        try {
          raw = JSON.parse(raw) as string
        } catch {
          // 非 JSON 字符串时按原文处理
        }
        const topics = String(raw).split(',').map((s) => s.trim()).filter(Boolean)
        queueTopics(qc, topics)
        if (topics.some((tp) => tp === 'decisions' || tp === 'requirements' || tp === 'plans' || tp === 'sessions' || tp === 'alerts' || tp === 'projects' || tp === 'devices')) {
          schedulePushSync()
        }
      },
    }

    const link = new LiveLink({
      sse: '/api/stream',
      events: Object.keys(handlers),
      handshake: async (signal) => {
        const r = await getPoll('/api/stream/poll', signal)
        cursor = { rev: r.rev, boot: r.boot }
        return JSON.stringify({ now: r.now })
      },
      poll: async (signal) => {
        const r = await getPoll(`/api/stream/poll?after=${cursor.rev}&boot=${encodeURIComponent(cursor.boot)}&wait=${POLL_WAIT}`, signal)
        cursor = { rev: r.rev, boot: r.boot }
        // 响应里的服务端时间按心跳处理：对齐时钟、刷新看门狗
        return { events: [...r.events, { event: 'ping', data: JSON.stringify({ now: r.now }) }] }
      },
      onHello: (data) => {
        seen()
        syncClock(data)
        setConnected(true)
        setLive(true)
        let boot = ''
        try {
          boot = String((JSON.parse(data) as { boot?: string }).boot ?? '')
        } catch {
          // 忽略无 boot 字段的旧版握手
        }
        const bootChanged = !!lastBoot && !!boot && boot !== lastBoot
        if (boot) lastBoot = boot
        // 重连后分级补齐断线期间错过的变化（Mobile V2 第 5.1 节）：
        // 第 1 波立即恢复当前关键视图与增量同步（服务端重启过才强制全量），第 2 波错峰 250ms 补齐次级活跃视图，避免一次重连打出全站请求风暴。
        if (everConnected) {
          queued.clear()
          if (flushTimer !== undefined) {
            window.clearTimeout(flushTimer)
            flushTimer = undefined
          }
          if (wave2Timer !== undefined) {
            window.clearTimeout(wave2Timer)
            wave2Timer = undefined
          }
          void getReqSync(qc).sync({ forceFull: bootChanged })
          void getDecSync(qc).sync({ forceFull: bootChanged })
          void qc.invalidateQueries({
            refetchType: 'active',
            predicate: (q) => classifyQueryWave(q.queryKey) === 1,
          })
          wave2Timer = window.setTimeout(() => {
            wave2Timer = undefined
            void qc.invalidateQueries({
              refetchType: 'active',
              predicate: (q) => {
                if (classifyQueryWave(q.queryKey) !== 2) return false
                if (q.queryKey[0] === 'requirements' && q.queryKey[1] === 'all') return false
                if (q.queryKey[0] === 'decisions' && q.queryKey[1] === 'all') return false
                return true
              },
            })
            laneSink.resync()
            schedulePushSync(0)
          }, 250)
        }
        everConnected = true
      },
      onEvent: (event, data) => {
        seen()
        handlers[event]?.(data)
      },
      onDown: (refused) => {
        setConnected(false)
        setLive(false)
        // 服务端拒绝（例如登录失效）：检查登录状态，连接层 3 秒后重连。
        if (refused) void qc.invalidateQueries({ queryKey: qk.auth })
      },
      onBuffered: () => {
        streamBuffered = true
        bufferedSubs.forEach((f) => f())
      },
    })
    // 本页已改用过长轮询就直接用它，不再试 SSE（页面重新加载时再试）
    if (streamBuffered) link.mode = 'poll'

    const triggerWake = (force = false) => {
      const now = Date.now()
      const visible = document.visibilityState === 'visible'
      if (!wake.shouldReconnect({ now, silentForMs: now - lastSeen, connected: liveOn && link.open, force, visible })) return
      seen()
      link.reconnect()
    }
    const onWake = () => triggerWake(false)
    const onOnline = () => triggerWake(true)
    const watchdog = window.setInterval(() => {
      if (document.visibilityState === 'visible' && Date.now() - lastSeen > SILENT_MS) triggerWake(true)
    }, 10_000)
    document.addEventListener('visibilitychange', onWake)
    window.addEventListener('online', onOnline)
    window.addEventListener('pageshow', onWake)
    link.start()
    return () => {
      link.stop()
      if (wave2Timer !== undefined) window.clearTimeout(wave2Timer)
      window.clearInterval(watchdog)
      document.removeEventListener('visibilitychange', onWake)
      window.removeEventListener('online', onOnline)
      window.removeEventListener('pageshow', onWake)
    }
  }, [enabled, qc])
  return connected
}
