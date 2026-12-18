import type { ReactNode } from 'react'
import { ChevronRight, CircleDashed, Clock3, Hourglass, Inbox, Loader, Lock, PauseCircle, UserX } from 'lucide-react'
import type { Requirement, Session } from '../api/client'
import { useDecisions, useProjects, useRequirements, useSessions } from '../api/queries'
import { t } from '../i18n'
import { cx, duration, durationMs } from '../lib/util'
import { stallShowing, stallText } from '../lib/stuck'
import { roleName } from '../i18n/roles'
import { StatusDot, displayState, isSessionEnded } from '../ui/marks'
import { useOpenSession } from './nav'
import { sessionTitle } from './SessionCard'
import { Linkify } from '../ui/refmark'

// 这条需求现在谁在管、什么时候会动（R-66）。和后端的排队规则一一对应：
// 待开始的需求归关联会话里最近活跃、没结束 / 没被收起的那个；它空闲时整批送达；没有这样的会话就是“没人接手”。
// 顾问 / 审查员不参与自动排队，关联的只有它们时交给项目 PM（R-150）。

export type OwnTone = 'draft' | 'locked' | 'queued' | 'sent' | 'working' | 'nobody' | 'off' | 'stalled'
// sessionKey：会话不在当前列表里（如跨项目的处理会话，R-679）时仍可点开
export type Own = { tone: OwnTone; short: string; text: string; session?: Session; sessionKey?: string; canAssign?: boolean }

const live = (s?: Session) => !!s && !isSessionEnded(s) && s.state !== 'lost' && !s.offline_at && !s.stopped_at

export function useOwnership() {
  const sessions = useSessions()
  const decisions = useDecisions()
  const reqs = useRequirements()
  const projects = useProjects()
  const byKey = new Map((sessions.data?.sessions ?? []).map((s) => [s.key, s]))
  const owner = (r: Requirement) =>
    r.sessions
      .map((k) => byKey.get(k))
      .filter((s) => live(s) && s!.role !== 'advisor' && s!.role !== 'reviewer' && s!.role !== 'aide') // 退回意见也不送主助理 / 顾问 / 评审（R-167、R-190）
      // PM 只管派活：需求同时关联了开发等其他会话时，看板显示真正在做的那个（R-86）
      .sort((a, b) => Number(a!.role === 'pm') - Number(b!.role === 'pm') || b!.last_active_at.localeCompare(a!.last_active_at))[0]
  // 排队归属：和后端 queueOwner 一致，跳过顾问 / 审查员（R-150）
  const queueOwner = (r: Requirement) =>
    r.sessions
      .map((k) => byKey.get(k))
      .filter((s) => live(s) && s!.role !== 'advisor' && s!.role !== 'reviewer' && s!.role !== 'aide')
      .sort((a, b) => b!.last_active_at.localeCompare(a!.last_active_at))[0]
  const autoOff = (pid?: string) => !!pid && projects.data?.projects.find((p) => p.id === pid)?.auto_dispatch === false

  return (r: Requirement): Own | null => {
    if (r.stage_status === 'locked' && r.stage_seq)
      return { tone: 'locked', short: t.own.lockedShort, text: r.stage_seq > 1 ? t.own.locked(r.plan_code ?? '', r.stage_seq - 1) : t.own.planNotStarted(r.plan_code ?? '') }
    if (r.status === 'draft') return { tone: 'draft', short: t.own.draftShort, text: t.own.draft }
    if (r.status === 'in_progress') {
      // 进行中却无进展（R-679）：后端记下的处理会话没在做，写明哪个会话、停了多久、停在哪；恢复后 10 分钟内写「已恢复」
      const st = r.stall
      const show = stallShowing(r.status, st, Date.now())
      if (st && show === 'stalled') {
        const text = stallText(st, duration(st.since), (x) => roleName(x) ?? x)
        return { tone: 'stalled', short: t.own.stalledShort, text, session: byKey.get(st.session), sessionKey: st.session, canAssign: true }
      }
      const s = owner(r)
      if (st && show === 'recovered' && s) return { tone: 'working', short: t.own.workingShort, text: t.own.recovered(st.name, durationMs(Date.parse(st.recovered_at!) - Date.parse(st.since))), session: s }
      return s ? { tone: 'working', short: t.own.workingShort, text: t.own.working(sessionTitle(s)), session: s } : { tone: 'nobody', short: t.own.nobodyShort, text: t.own.workingGone, canAssign: true }
    }
    if (r.status !== 'ready') return null
    if (r.offered_to) {
      const s = byKey.get(r.offered_to)
      const name = s ? sessionTitle(s) : r.offered_to
      const sent = (decisions.data ?? []).some((d) => d.requirement_id === r.id && d.session_key === r.offered_to && (d.kind === 'queue' || d.kind === 'assign') && d.status === 'delivered')
      if (sent) return { tone: 'sent', short: t.own.sentShort, text: t.own.sent(name), session: s }
      if (s && !live(s)) return { tone: 'nobody', short: t.own.nobodyShort, text: t.own.offeredGone(name), canAssign: true }
      return { tone: 'queued', short: t.own.offeredShort, text: s && displayState(s) === 'parked' ? t.own.offeredNow(name) : t.own.offeredNext(name), session: s }
    }
    // 没有关联会话的需求归项目的 PM（R-85），和后端排队规则一致
    const s = queueOwner(r) ?? (sessions.data?.sessions ?? []).find((x) => x.role === 'pm' && x.project_id === r.project_id && live(x))
    if (!s) {
      const onlyAdvRev = r.sessions.map((k) => byKey.get(k)).some((x) => live(x) && (x!.role === 'advisor' || x!.role === 'reviewer' || x!.role === 'aide'))
      return { tone: 'nobody', short: t.own.nobodyShort, text: onlyAdvRev ? t.own.nobodyNoPM : r.sessions.length ? t.own.nobodyGone : t.own.nobody, canAssign: true }
    }
    if (autoOff(r.project_id)) return { tone: 'off', short: t.own.offShort, text: t.own.off(sessionTitle(s)), session: s, canAssign: true }
    const n = (reqs.data ?? []).filter((x) => x.status === 'ready' && !x.offered_to && x.stage_status !== 'locked' && (queueOwner(x)?.key ?? (s.role === 'pm' && x.project_id === s.project_id ? s.key : '')) === s.key).length
    const running = s.state === 'running' || s.state === 'background'
    return { tone: 'queued', short: t.own.queuedShort, text: running ? t.own.queuedRunning(sessionTitle(s), n) : t.own.queuedSoon(sessionTitle(s), n), session: s }
  }
}

const toneCls: Record<OwnTone, string> = {
  draft: 'bg-idle-soft text-idle',
  locked: 'bg-sunken text-fg-3',
  queued: 'bg-accent-soft text-accent',
  sent: 'bg-accent-soft text-accent',
  working: 'bg-run-soft text-run',
  nobody: 'bg-wait-soft text-wait',
  off: 'bg-sunken text-fg-2',
  stalled: 'bg-wait-soft text-wait',
}
const toneIcon: Record<OwnTone, typeof Clock3> = { draft: CircleDashed, locked: Lock, queued: Clock3, sent: Inbox, working: Loader, nobody: UserX, off: PauseCircle, stalled: Hourglass }

// OwnBadge：看板卡片上的短标签，替代原来笼统的“轮到 Agent”。
export function OwnBadge({ own, who, className }: { own: Own; who?: string; className?: string }) {
  const Icon = toneIcon[own.tone]
  return (
    <span title={own.text} className={cx('inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-xs font-medium', toneCls[own.tone], className)}>
      <Icon className="size-3 shrink-0" />
      <span className="shrink-0">{own.short}</span>
      {who && <span className="min-w-0 truncate font-normal opacity-80 dark:opacity-100">· {who}</span>}
    </span>
  )
}

// OwnLine：需求详情顶部常驻的一行，说清现在谁在管、什么时候会动（没人接手时用底部的“交给会话”）。
// 有负责的会话时，后面跟一个可点的会话名（带设备），点开会话详情（R-71）。
// action：手机详情页把「指派」并进这一行的右端（R-510）；className 覆盖外边距
export function OwnLine({ r, action, className }: { r: Requirement; action?: ReactNode; className?: string }) {
  const own = useOwnership()(r)
  const openSession = useOpenSession()
  if (!own) return null
  const Icon = toneIcon[own.tone]
  const s = own.session
  const key = s?.key ?? own.sessionKey
  return (
    <div className={cx('flex flex-wrap items-center gap-x-2 gap-y-1.5 rounded-lg px-2.5 py-1.5 text-[13px]', className ?? 'mt-2.5', toneCls[own.tone])}>
      <Icon className="size-3.5 shrink-0" />
      {/* 基准宽度：窄屏放不下时会话按钮换到下一行，而不是把说明挤成一列（R-72） */}
      <span className="min-w-0 flex-1 basis-[13rem]">
        <Linkify text={own.text} />
      </span>
      {!s && key && (
        <button
          onClick={() => openSession(key)}
          className="-my-0.5 inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-md bg-surface/70 py-0.5 pr-1 pl-2 text-fg-2 transition hover:bg-surface hover:text-fg"
        >
          <span className="truncate">{t.ask.openSession}</span>
          <ChevronRight className="size-3.5 shrink-0 text-fg-3" />
        </button>
      )}
      {s && (
        <button
          onClick={() => openSession(s.key)}
          className="-my-0.5 inline-flex max-w-full min-w-0 items-center gap-1.5 rounded-md bg-surface/70 py-0.5 pr-1 pl-2 text-fg-2 transition hover:bg-surface hover:text-fg"
        >
          <StatusDot state={s.state} />
          <span className="truncate">{[sessionTitle(s), s.device_name].filter(Boolean).join(t.common.sep)}</span>
          <ChevronRight className="size-3.5 shrink-0 text-fg-3" />
        </button>
      )}
      {action}
    </div>
  )
}

