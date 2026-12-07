import { useEffect, useMemo, useState } from 'react'
import type { Decision, Requirement, Session } from '../api/client'
import { useAlerts, useDecisions, usePlans, useProjects, useRequirements, useSessions, useShareComments } from '../api/queries'
import { attention, draftNoticeKind, stallLimit } from '../lib/waiton'
import { shouldSuppressSessionPermit } from '../lib/toolPerm'
import { displayState, isSessionEnded } from '../ui/marks'
import { usePlanTodo } from './plans'
import { reviewHeld } from './verify'

// 工作台数据模型：项目 → 对话。
// 一个“线程”是一个需要你处理的对话，汇集它所有在等你的事：决策、待验收、待转交、提问 / 授权 / 回复。

export type Thread = {
  key: string
  s?: Session // 没有会话时为项目级（例如需求未关联任何会话）
  decisions: Decision[]
  reviews: Requirement[]
  orphans: Decision[]
  urgency: number
  items: number // 计入“要你处理”的数量
}

export type ProjectGroup = {
  key: string
  name: string
  threads: Thread[]
  active: Session[] // 不需要你处理、仍在进行的会话
  ended: Session[]
  urgency: number
  lastActive: string
}

// 越小越紧急：有决策 / 授权 > 提问 > 待验收 / 待转交 > 等你回复。
function sessionUrgency(s: Session): number {
  const ds = displayState(s)
  if (ds === 'waiting_approval') return 1
  if (ds === 'waiting_answer') return 2
  if (ds === 'waiting_reply') return 5
  return 9
}

const activeRank: Record<string, number> = { running: 0, parked: 1, background: 2, idle: 3, lost: 4 }

// keep（R-510）：只留范围内项目的数据（工作台按范围过滤）；不传时为全部项目（侧栏角标、各范围计数用）。
export function useWorkbench(keep?: (projectId: string | null | undefined) => boolean) {
  const sessions = useSessions()
  const decisions = useDecisions()
  const reqs = useRequirements()
  const plans = usePlanTodo()
  const plansQ = usePlans() // 计划也进「要你处理」（待批准、待阶段验收），到齐前算加载中（R-211）
  const projectsQ = useProjects() // 停滞阈值按项目设置（R-243）
  const minute = useMinute() // 停滞按时间算：每分钟重算一次
  const guestQ = useShareComments() // 待收的访客留言（R-281）也进「待处理」
  const alertsQ = useAlerts() // 推进受阻告警（R-642）：附件目录不可用、无在线主调度等

  return useMemo(() => {
    const ss = (sessions.data?.sessions ?? []).filter((x) => !keep || keep(x.project_id))
    const ds = (decisions.data ?? []).filter((x) => !keep || keep(x.project_id))
    const rs = (reqs.data ?? []).filter((x) => !keep || keep(x.project_id))
    const pl = keep ? plans.filter((x) => keep(x.project_id)) : plans
    // 全局系统级受阻告警（project_id 为空，如附件目录不可用）在任何空间下都保留展示（R-642）
    const als = (alertsQ.data ?? []).filter((x) => !x.project_id || !keep || keep(x.project_id))
    const byKey = new Map(ss.map((s) => [s.key, s]))
    const projectOf = (s?: Session) => (s ? s.project_id || `cwd:${s.cwd}` : '')
    const threads = new Map<string, Thread>()
    const projectNames = new Map<string, string>()
    const threadProject = new Map<string, string>()

    const thread = (key: string, project: string, s?: Session) => {
      let th = threads.get(key)
      if (!th) {
        th = { key, s, decisions: [], reviews: [], orphans: [], urgency: s ? sessionUrgency(s) : 9, items: 0 }
        threads.set(key, th)
        threadProject.set(key, project)
      }
      return th
    }
    const projectThread = (pid: string, name: string) => {
      projectNames.set(pid || 'none', name)
      return thread(`proj:${pid || 'none'}`, pid || 'none')
    }

    // 待决策
    for (const d of ds.filter((x) => x.status === 'pending').sort((a, b) => a.created_at.localeCompare(b.created_at))) {
      const s = d.session_key ? byKey.get(d.session_key) : undefined
      const th = s ? thread(s.key, projectOf(s), s) : projectThread(d.project_id ?? '', d.project_name ?? '')
      th.decisions.push(d)
      th.urgency = Math.min(th.urgency, 0)
    }
    // 待验收：归到最近活跃的关联会话。交给评审的，评审交意见前不进「要你处理」（R-237）
    const now = Date.now()
    for (const r of rs.filter((x) => x.status === 'review' && !reviewHeld(x, now))) {
      const linked = r.sessions.map((k) => byKey.get(k)).filter((x): x is Session => !!x)
      linked.sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))
      const s = linked.find((x) => x.state !== 'ended') ?? linked[0]
      const th = s ? thread(s.key, projectOf(s), s) : projectThread(r.project_id ?? '', r.project_name ?? '')
      th.reviews.push(r)
      th.urgency = Math.min(th.urgency, 3)
    }
    // 待转交：已答复但目标会话已结束（改状态申请 R-188、改项目工作方式申请 R-493 不算：批准时纸鸢已经改好，结果只是告诉申请方）
    // 资源库里「通过」的审核意见只告知（R-351）：提交的会话结束了也不用转交
    for (const d of ds.filter((x) => x.status === 'answered' && x.kind !== 'role' && x.kind !== 'tell' && x.request_kind !== 'status' && x.request_kind !== 'working_style' && x.request_kind !== 'relay_timeout' && x.request_kind !== 'relay_undeliverable' && x.request_kind !== 'tool_permission' && !(x.kind === 'asset_review' && x.fyi))) {
      const s = d.session_key ? byKey.get(d.session_key) : undefined
      if (s && s.state !== 'ended' && s.state !== 'lost') continue
      const th = s ? thread(s.key, projectOf(s), s) : projectThread(d.project_id ?? '', d.project_name ?? '')
      th.orphans.push(d)
      th.urgency = Math.min(th.urgency, 4)
    }
    // 自身在等你的会话（授权 / 提问 / 回复）
    for (const s of ss) {
      if (!isSessionEnded(s) && sessionUrgency(s) < 9) thread(s.key, projectOf(s), s)
    }
    for (const th of threads.values()) {
      const s = th.s
      const sessionAskCount = s && !isSessionEnded(s) && sessionUrgency(s) < 9 && !shouldSuppressSessionPermit(displayState(s), th.decisions) ? 1 : 0
      th.items = th.decisions.length + th.reviews.length + th.orphans.length + sessionAskCount
    }

    // 组装项目
    const groups = new Map<string, ProjectGroup>()
    const group = (key: string, name: string) => {
      let g = groups.get(key)
      if (!g) {
        g = { key, name, threads: [], active: [], ended: [], urgency: 9, lastActive: '' }
        groups.set(key, g)
      }
      if (!g.name && name) g.name = name
      return g
    }
    for (const s of ss) {
      const g = group(projectOf(s), s.project_name ?? "")
      if (s.last_active_at > g.lastActive) g.lastActive = s.last_active_at
      if (threads.has(s.key)) continue
      if (isSessionEnded(s)) g.ended.push(s)
      else g.active.push(s)
    }
    for (const th of threads.values()) {
      const pk = threadProject.get(th.key) ?? 'none'
      const g = group(pk, th.s?.project_name || projectNames.get(pk) || '')
      g.threads.push(th)
      g.urgency = Math.min(g.urgency, th.urgency)
    }
    for (const g of groups.values()) {
      g.threads.sort((a, b) => a.urgency - b.urgency || (b.s?.last_active_at ?? '').localeCompare(a.s?.last_active_at ?? ''))
      g.active.sort((a, b) => (activeRank[a.state] ?? 9) - (activeRank[b.state] ?? 9) || b.last_active_at.localeCompare(a.last_active_at))
      g.ended.sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))
    }
    const projects = [...groups.values()].sort((a, b) => a.urgency - b.urgency || b.lastActive.localeCompare(a.lastActive))
    const all = [...threads.values()]
    // 等你的事（R-243）：受阻指向落到你身上的、没写等什么的受阻、被等着定稿的草稿、停滞的进行中需求
    const stall = new Map((projectsQ.data?.projects ?? []).map((p) => [p.id, stallLimit(p.stall_minutes)]))
    const raw = attention(rs, ds, ss, minute, (pid) => stall.get(pid) ?? stallLimit(0))
    // 会话记下的草稿（R-668）：要你处理的（noted）计件，已放行只告知的（released）不计；同一条被受阻需求等着时只算草稿条目
    const notes = rs.filter((r) => !!draftNoticeKind(r))
    const noted = new Set(notes.filter((r) => draftNoticeKind(r) === 'noted').map((r) => r.code))
    const att = noted.size ? { ...raw, drafts: raw.drafts.filter((r) => !noted.has(r.code)) } : raw

    return {
      loading: sessions.isPending || decisions.isPending || reqs.isPending || plansQ.isPending,
      error: sessions.error || decisions.error || reqs.error,
      refetch: () => {
        void sessions.refetch()
        void decisions.refetch()
        void reqs.refetch()
      },
      sessions: ss,
      devices: sessions.data?.devices ?? [],
      decisions: ds,
      projects,
      threads: all,
      running: ss.filter((s) => {
        const ds = displayState(s)
        return ds === 'running' || ds === 'background'
      }),
      plans: pl, // 在等你的计划：待批准、待阶段验收
      attention: att,
      notes, // 会话记下的草稿（R-668）
      reqs: rs,
      guests: guestQ.data ?? [],
      alerts: als,
      todo: all.reduce((n, th) => n + th.items, 0) + pl.length + att.blocked.length + att.drafts.length + noted.size + att.stalled.length + att.unstarted.length + att.unowned.length + (guestQ.data?.length ?? 0) + als.length,
    }
  }, [sessions, decisions, reqs, plans, plansQ.isPending, projectsQ.data, minute, guestQ.data, alertsQ.data, keep])
}

// useMinute：每分钟变一次的当前时间（停滞判断用，R-243）。
function useMinute() {
  const [m, setM] = useState(() => Math.floor(Date.now() / 60000) * 60000)
  useEffect(() => {
    const id = window.setInterval(() => setM(Math.floor(Date.now() / 60000) * 60000), 30_000)
    return () => window.clearInterval(id)
  }, [])
  return m
}
