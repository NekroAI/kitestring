import { useEffect, useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { useSearchParams } from 'react-router'
import { ArrowRight, ArrowRightLeft, BellOff, ChevronDown, ChevronRight, Radio, Search, X } from 'lucide-react'
import { useComms, useCommsPending, useProjects } from '../api/queries'
import { api, unwrap } from '../api/client'
import { t } from '../i18n'
import { dayStart, matches, matchesRelay, mergeCommsTimeline, pickDefaultCommsProject, rangeStart, sortCommsProjects, type CommsFilter, type CommsKind, type CommsRange } from '../lib/comms'
import { cx, duration, relTime, shortDuration, useDesktop, useNow, usePref, wan } from '../lib/util'
import { Badge, Button, Card, ErrorState, Input, PageHeader, Segmented, Skeleton, Tip } from '../ui/base'
import { Menu, type MenuItem } from '../ui/overlay'
import { ToolMark } from '../ui/marks'
import { RefChip } from '../ui/refmark'
import { useFillHeight } from '../app/pool'
import { CommsDrawer, CommsRelayDrawer, PeerChip, commsDeliverTone, commsDotOf, commsStatusDot, relayStatusLabel, relayStatusTone, type CommsMsg, type CommsRcpt, type CommsRelay, type CommsSess } from '../app/CommsDrawer'

// 通讯页（R-249，D-1063 方案 B；R-424 全屏双栏独立滚动与消息详情抽屉）：左栏在线会话，右栏按时间列会话之间的消息和广播、送达状态。只看，不发。
// 纸鸢自动发的提醒默认收起，开关上写条数；打开后按时间插回原位、灰显。
// 还在等对方醒来的消息置顶（导航上的黄色数字也是它）；发给已结束会话的永远送不到，单独折叠（D-1071）。

type Msg = CommsMsg
type Sess = CommsSess
type Rcpt = CommsRcpt

const statusPill: Record<string, string> = { standby: 'bg-accent-soft text-accent', busy: 'bg-accent-soft text-accent', online: 'bg-wait-soft text-wait', offline: 'bg-sunken text-fg-3' }
const roleList = ['pm', 'aide', 'advisor', 'reviewer', 'dev']

const ts = (iso?: string | null) => (iso ? Date.parse(iso) : 0)
const isToday = (iso: string, now: number) => new Date(iso).toDateString() === new Date(now).toDateString()
const hm = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false })
const md = (iso: string) => new Date(iso).toLocaleDateString(undefined, { month: '2-digit', day: '2-digit' })
const when = (iso: string, now: number) => (isToday(iso, now) ? hm(iso) : md(iso))
const roleName = (role?: string) => (role ? t.role[role] : '') || ''

function Delivered({ m, now }: { m: Msg; now: number }) {
  const rs = m.recipients ?? []
  if (m.broadcast) {
    const n = (st: string) => rs.filter((r) => r.status === st && !r.held).length
    return (
      <Tip content={rs.map((r) => `${roleName(r.role) || r.title || r.to}：${r.held ? t.comms.held : r.status_label}${r.reason && r.status !== 'delivered' ? `（${r.reason}）` : ''}`).join('\n')}>
        <span className="flex items-center gap-1.5 text-[11.5px] whitespace-nowrap text-fg-3">
          <span className="flex items-center gap-0.5">
            {rs.map((r, i) => (
              <span key={i} className={cx('size-1.5 rounded-full', commsDotOf(r))} />
            ))}
          </span>
          {t.comms.castSum(n('delivered'), n('pending_wake'), rs.filter((r) => r.held).length, n('offline'))}
        </span>
      </Tip>
    )
  }
  const r = rs[0] as Rcpt | undefined
  if (!r) return null
  let extra = ''
  if (r.status === 'delivered' && r.delivered_at) {
    const late = ts(r.delivered_at) - ts(m.created_at)
    if (late >= 2 * 60_000) extra = t.comms.late(shortDuration(m.created_at, ts(r.delivered_at)))
  } else if (r.status === 'pending_wake' && !r.held) extra = t.comms.waited(shortDuration(m.created_at, now))
  return (
    <Tip content={r.reason}>
      <span className={cx('flex items-center gap-1.5 text-[11.5px] whitespace-nowrap', r.held ? 'text-fg-3' : commsDeliverTone[r.status])}>
        <span className={cx('size-1.5 rounded-full', commsDotOf(r))} />
        {r.held ? t.comms.held : r.status_label}
        {extra && <span className="hidden text-fg-3 sm:inline">· {extra}</span>}
      </span>
    </Tip>
  )
}

// 一条消息：固定两行高（原则第 3 条）。点击整行在右侧抽屉看详情；点击行内 PeerChip / RefChip 阻止冒泡，保留各自筛选与打开需求。
function Row({
  m,
  now,
  sessions,
  onPick,
  onOpen,
  selected,
  muted,
}: {
  m: Msg
  now: number
  sessions: Map<string, Sess>
  onPick: (k: string) => void
  onOpen: (m: Msg) => void
  selected?: boolean
  muted?: boolean
}) {
  const rs = m.recipients ?? []
  const dim = muted || m.system
  return (
    <div
      role="button"
      tabIndex={0}
      aria-selected={selected}
      data-comms-row={m.code}
      onClick={() => onOpen(m)}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          onOpen(m)
        }
      }}
      className={cx(
        'flex h-[58px] min-w-0 cursor-pointer flex-col justify-center gap-1 overflow-hidden border-b border-line/70 px-3 text-left transition-colors outline-none last:border-b-0 focus-visible:bg-hover/70 sm:px-4',
        selected ? 'bg-accent-soft/75 shadow-[inset_2px_0_0_var(--accent)]' : 'hover:bg-hover/55',
        dim && !selected && 'opacity-60',
      )}
    >
      <div className="flex min-w-0 items-center gap-1.5 overflow-hidden text-[12px]">
        <span className="w-10 shrink-0 text-fg-3 tabular sm:w-11">{when(m.created_at, now)}</span>
        {m.system ? (
          <span className="inline-flex h-[20px] shrink-0 items-center rounded-full border border-dashed border-line-strong px-2 text-[11px] whitespace-nowrap text-fg-3">
            {t.comms.system}
            {m.system_label && ` · ${m.system_label}`}
          </span>
        ) : (
          m.from && (
            <>
              <PeerChip k={m.from.key} role={m.from.role} title={m.from.title} tool={m.from.tool} toolKey={m.from.tool_key} sessions={sessions} onPick={onPick} />
              {m.from.agent && (
                <Tip content={`${t.comms.sub} ${m.from.agent_name || m.from.agent}`} truncated>
                  <span className="hidden max-w-[8rem] shrink truncate text-[11.5px] text-fg-3 sm:inline">
                    {t.comms.sub} {m.from.agent_name || m.from.agent}
                  </span>
                </Tip>
              )}
            </>
          )
        )}
        <ArrowRight className="size-3 shrink-0 text-fg-3" />
        {m.broadcast ? (
          <span className="inline-flex h-[20px] shrink-0 items-center gap-1 rounded-full border border-line-strong px-2 text-[11px] font-medium whitespace-nowrap text-fg-2">
            <Radio className="size-3" />
            {t.comms.broadcast(rs.length)}
          </span>
        ) : (
          rs[0] && <PeerChip k={rs[0].to} role={rs[0].role} title={rs[0].title} tool={rs[0].tool} toolKey={rs[0].tool_key} sessions={sessions} onPick={onPick} />
        )}
        {!m.system && (
          <span className={cx('hidden shrink-0 rounded px-1.5 text-[11px] leading-[18px] whitespace-nowrap sm:inline', m.fyi ? 'border border-dashed border-line-strong text-fg-3' : 'bg-accent-soft text-accent')}>
            {m.fyi ? t.comms.kind.fyi : t.comms.kind.action}
          </span>
        )}
        {m.reply_to && (
          <span className="hidden shrink-0 text-[11.5px] whitespace-nowrap text-fg-3 md:inline">
            {t.comms.replyTo} <span className="font-mono">{m.reply_to}</span>
          </span>
        )}
        {m.requirement && (
          <span className="hidden min-w-0 shrink sm:inline-flex" onClick={(e) => e.stopPropagation()}>
            <RefChip code={m.requirement} title={m.requirement_title} label="title" />
          </span>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-2 pl-1.5 sm:pl-2">
          <Delivered m={m} now={now} />
          <span className="hidden font-mono text-[11px] text-fg-3 sm:inline">{m.code}</span>
        </span>
      </div>
      <Tip content={<span className="whitespace-pre-wrap">{m.text}</span>} truncated>
        <div className="truncate pl-[2.875rem] text-[13.5px] text-fg sm:pl-[3.125rem]">{m.text}</div>
      </Tip>
    </div>
  )
}

// RelayRow：通讯页时间线中的「交班 / 指令」记录，固定两行高（原则第 3 条），展示发起人与理由，点击右侧抽屉查看详情。
function RelayRow({
  r,
  now,
  sessions,
  onPick,
  onOpen,
  selected,
}: {
  r: CommsRelay
  now: number
  sessions: Map<string, Sess>
  onPick: (k: string) => void
  onOpen: (r: CommsRelay) => void
  selected?: boolean
}) {
  const R = t.comms.relay
  const isDirective = !!r.directive_kind && r.directive_kind !== 'handoff'
  const kindLabel = r.directive_kind ? (R.directiveKind[r.directive_kind] ?? R.badge) : R.badge
  const issuerLabel = r.auth_role === 'user' ? R.authByUser : r.authorized_by ? R.authByPM(r.authorized_by) : ''
  const previewParts = [
    r.auth_reason ? R.reasonPrefix(r.auth_reason) : '',
    r.defer_reason ? `${R.deferReason}：${r.defer_reason}` : '',
    r.reject_reason ? `${R.rejectReason}：${r.reject_reason}` : '',
    r.timeout_outcome ? `${R.timeoutFallback}：${R.timeoutOutcome[r.timeout_outcome] ?? r.timeout_outcome}` : '',
    r.task || r.doing || r.caveats || r.agreements || '',
  ].filter(Boolean)
  const preview = (previewParts.join(t.common.sep) || (isDirective ? R.emptyDirective : r.fresh ? R.emptyFresh : R.emptyDoing)).trim()
  return (
    <div
      role="button"
      tabIndex={0}
      aria-selected={selected}
      data-comms-relay={r.code}
      onClick={() => onOpen(r)}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          onOpen(r)
        }
      }}
      className={cx(
        'flex h-[58px] min-w-0 cursor-pointer flex-col justify-center gap-1 overflow-hidden border-b border-line/70 px-3 text-left transition-colors outline-none last:border-b-0 focus-visible:bg-hover/70 sm:px-4',
        selected ? 'bg-accent-soft/75 shadow-[inset_2px_0_0_var(--accent)]' : 'hover:bg-hover/55',
      )}
    >
      <div className="flex min-w-0 items-center gap-1.5 overflow-hidden text-[12px]">
        <span className="w-10 shrink-0 text-fg-3 tabular sm:w-11">{when(r.created_at, now)}</span>
        <span className="inline-flex h-[20px] shrink-0 items-center gap-1 rounded-full bg-accent-soft px-2 text-[11px] font-medium whitespace-nowrap text-accent">
          <ArrowRightLeft className="size-3" />
          {isDirective ? kindLabel : `${R.badge} #${r.relay_seq}`}
        </span>
        <PeerChip k={r.from.key} role={r.from.role} title={r.from.title} tool={r.from.tool} toolKey={r.from.tool_key} sessions={sessions} onPick={onPick} />
        {!isDirective && (
          <>
            <ArrowRight className="size-3 shrink-0 text-fg-3" />
            {r.to ? (
              <PeerChip
                k={r.to.key || r.to_conv_id || r.code}
                role={r.to.role}
                title={r.to_title || r.to.title}
                tool={r.to.tool}
                toolKey={r.to.tool_key}
                sessions={sessions}
                onPick={r.to.key ? onPick : undefined}
              />
            ) : (
              <span className="truncate text-[11.5px] text-fg-3">{R.waitingTarget}</span>
            )}
          </>
        )}
        {issuerLabel && <span className="hidden truncate text-[11.5px] text-fg-2 lg:inline">{issuerLabel}</span>}
        {r.context_tokens > 0 && <span className="hidden shrink-0 text-[11.5px] text-fg-3 tabular md:inline">{wan(r.context_tokens)}</span>}
        <span className="ml-auto flex shrink-0 items-center gap-2 pl-1.5 sm:pl-2">
          {r.reason === 'card_boundary' ? (
            <Badge tone="accent">{R.cardBoundaryBadge}</Badge>
          ) : r.fresh ? (
            <Badge tone="neutral">{R.freshBadge}</Badge>
          ) : r.directive_kind === 'relay' ? (
            <Badge tone="neutral">{R.normalBadge}</Badge>
          ) : null}
          <Badge tone={relayStatusTone[r.status] ?? 'neutral'}>{relayStatusLabel(r)}</Badge>
          <span className="hidden font-mono text-[11px] text-fg-3 sm:inline">{r.code}</span>
        </span>
      </div>
      <Tip content={<span className="whitespace-pre-wrap">{preview}</span>} truncated>
        <div className="truncate pl-[2.875rem] text-[13.5px] text-fg sm:pl-[3.125rem]">{preview}</div>
      </Tip>
    </div>
  )
}

function SessionItem({ s, now, active, onClick }: { s: Sess; now: number; active: boolean; onClick: () => void }) {
  const open = s.open ?? []
  return (
    <button
      type="button"
      onClick={onClick}
      aria-pressed={active}
      className={cx('block h-[118px] w-full rounded-xl border bg-surface px-3.5 py-2.5 text-left transition-colors', active ? 'border-accent ring-1 ring-accent/40' : 'border-line hover:border-line-strong')}
    >
      <div className="flex min-w-0 items-center gap-2">
        <ToolMark tool={s.tool} size="sm" />
        {/* 名字（R-416）、身份、说明；此刻在做什么进悬停 */}
        <Tip content={[s.name || s.title, s.name && s.title && s.title !== s.name ? t.session.now(s.title) : ''].filter(Boolean).join('\n')}>
          <span className="max-w-[60%] min-w-0 shrink-0 truncate text-[14.5px] font-semibold text-fg">{s.name || s.title || t.comms.untitled(s.harness)}</span>
        </Tip>
        <span className={cx('inline-flex shrink-0 items-center rounded-full border border-line-strong px-2 text-[11px] leading-[18px] whitespace-nowrap', s.role ? 'text-fg-2' : 'text-fg-3')}>{s.role_name}</span>
        {s.note && (
          <Tip content={s.note} truncated>
            <span className="min-w-0 truncate text-[12px] text-fg-3">{s.note}</span>
          </Tip>
        )}
      </div>
      <div className="mt-1.5 flex min-w-0 items-center gap-2 text-[12.5px] text-fg-2">
        <span className={cx('inline-flex shrink-0 items-center gap-1 rounded-full px-2 leading-[20px]', statusPill[s.status])}>
          <span className={cx('size-1.5 rounded-full', commsStatusDot[s.status])} />
          {s.status_label} {shortDuration(s.last_active_at, now)}
        </span>
        <span className="truncate text-fg-3">
          {s.harness}
          {s.device && ` · ${s.device}`}
        </span>
      </div>
      <Tip content={s.wake_why} truncated>
        <div className={cx('mt-1 truncate text-[12px]', s.waiting ? 'text-wait' : 'text-fg-3')}>
          {s.waiting && s.waiting_since ? t.comms.waitingOn(s.waiting, duration(s.waiting_since, now)) : s.held ? t.comms.heldOn(s.held) : s.wake_now ? `${t.comms.wakeNow} · ${s.wake_why}` : s.wake_why}
        </div>
      </Tip>
      <div className="mt-1 flex min-w-0 items-center gap-2 text-[12px] text-fg-3">
        <span className="flex min-w-0 flex-1 items-center gap-1 overflow-hidden">
          {open.length === 0 ? t.comms.noReq : open.slice(0, 2).map((r) => <RefChip key={r.code} code={r.code} title={r.title} status={r.status} label="title" />)}
        </span>
        <span className="shrink-0 tabular">{t.comms.inOut(s.in, s.out)}</span>
      </div>
    </button>
  )
}

// 卡住的消息（R-478，D-6576）：常驻会话超过 30 分钟没收到别人发的消息，用户能处理——打开会话让它接着做，或标「不用送了」。
function StuckRows({ list, now, sessions, onPick, onOpen, onOpenSession, isSelected }: { list: Msg[]; now: number; sessions: Map<string, Sess>; onPick: (k: string) => void; onOpen: (m: Msg) => void; onOpenSession: (k: string) => void; isSelected: (m: Msg) => boolean }) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState('')
  const dismiss = async (code: string) => {
    setBusy(code)
    try {
      await unwrap(api.POST('/api/comms/deliveries/{code}/dismiss', { params: { path: { code } } }))
      await qc.invalidateQueries({ queryKey: ['decisions'] })
      toast.success(t.comms.stuck.dismissed)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy('')
    }
  }
  return (
    <>
      {list.map((m) => (
        <div key={m.code}>
          <Row m={m} now={now} sessions={sessions} onPick={onPick} onOpen={onOpen} selected={isSelected(m)} />
          {(m.recipients ?? []).filter((r) => r.stuck).map((r) => (
            <div key={r.code ?? r.to} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 pb-2.5 pl-8 text-[12.5px]">
              <span className="min-w-0 truncate text-fg-2">{t.comms.stuck.line(roleName(r.role) || r.title || r.to, shortDuration(m.created_at, now))}</span>
              <span className="flex items-center gap-1.5">
                <Button size="sm" variant="primary" onClick={() => onOpenSession(r.to)}>{t.comms.stuck.open}</Button>
                <Button size="sm" disabled={busy === r.code} onClick={() => r.code && void dismiss(r.code)}>{t.comms.stuck.dismiss}</Button>
              </span>
            </div>
          ))}
        </div>
      ))}
    </>
  )
}

export default function CommsPage() {
  const now = useNow()
  const desktop = useDesktop()
  const [bodyEl, setBodyEl] = useState<HTMLDivElement | null>(null)
  const fillH = useFillHeight(bodyEl, desktop)

  const projects = useProjects()
  // 按项目最近活跃时间降序排列（R-424）：最近团队消息 / 最近活跃会话优先，兜底项目更新时间
  const projList = useMemo(() => sortCommsProjects((projects.data?.projects ?? []).filter((p) => !p.hidden)), [projects.data])
  const [params, setParams] = useSearchParams()
  const [projectPref, setProject] = usePref<string>('ks.comms.project', '')
  const pending = useCommsPending().data
  const pendingOf = useMemo(() => new Map((pending?.projects ?? []).map((p) => [p.project_id, p.count])), [pending])
  // 未显式选择项目时的默认落点（R-424）：有待送达的项目优先，其次最近活跃项目
  const fallback = useMemo(() => pickDefaultCommsProject(projList, pending?.projects ?? []), [projList, pending?.projects])
  const validPref = projectPref && (!projects.isSuccess || projList.some((p) => p.id === projectPref)) ? projectPref : ''
  const project = params.get('project') || validPref || fallback
  const session = params.get('session') || ''
  const openMsgCode = params.get('msg') || null
  const openRelayCode = params.get('relay') || null
  const [range, setRange] = usePref<CommsRange>('ks.comms.range', 'today')
  const [ended, setEnded] = useState(false)
  const [kind, setKind] = useState<CommsKind>('all')
  const [role, setRole] = useState('')
  const [req, setReq] = useState('')
  const [onlyUnsent, setOnlyUnsent] = useState(params.get('unsent') === '1')
  const [showSys, setShowSys] = usePref('ks.comms.sys', false)
  const [q, setQ] = useState('')
  const [offOpen, setOffOpen] = useState(false)

  const since = rangeStart(range, now).toISOString()
  const day = dayStart(now).toISOString()
  const comms = useComms(project, since, day, ended)
  const d = comms.data

  const setParam = (k: string, v: string) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      if (v) n.set(k, v)
      else n.delete(k)
      return n
    })
  const pickProject = (id: string) => {
    setProject(id)
    setParams((p) => {
      const n = new URLSearchParams(p)
      n.delete('project')
      n.delete('session')
      n.delete('msg')
      n.delete('relay')
      return n
    })
    setReq('')
  }
  const pickSession = (k: string) => setParam('session', k === session ? '' : k)
  const openMsg = (m: Msg) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      n.delete('relay')
      n.set('msg', m.code)
      return n
    })
  const openRelay = (r: CommsRelay) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      n.delete('msg')
      n.set('relay', r.code)
      return n
    })
  const selectMsgCode = (code: string) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      n.delete('relay')
      n.set('msg', code)
      return n
    })
  const closeMsg = () => setParam('msg', '')
  const closeRelay = () => setParam('relay', '')

  // 从会话面板进来时带着 project：记住它，之后刷新也停在这个项目
  const fromLink = params.get('project')
  useEffect(() => {
    if (fromLink && fromLink !== projectPref) setProject(fromLink)
  }, [fromLink, projectPref, setProject])
  // 点导航上的待送达数字进来（?unsent=1）：打开「只看未送达」，参数用完就去掉，之后由按钮自己切换
  const unsentLink = params.get('unsent') === '1'
  useEffect(() => {
    if (!unsentLink) return
    setOnlyUnsent(true)
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        n.delete('unsent')
        return n
      },
      { replace: true },
    )
  }, [unsentLink, setParams])

  const sessions = useMemo(() => new Map((d?.sessions ?? []).map((s) => [s.key, s])), [d?.sessions])
  const localAll = useMemo(() => {
    const seen = new Set<string>()
    const out: Msg[] = []
    for (const list of [d?.waiting ?? [], d?.held ?? [], d?.offline ?? [], d?.messages ?? []]) {
      for (const m of list) {
        if (seen.has(m.code)) continue
        seen.add(m.code)
        out.push(m)
      }
    }
    return out
  }, [d?.waiting, d?.held, d?.offline, d?.messages])
  const selectedInitial = useMemo(
    () => (openMsgCode ? localAll.find((m) => m.code === openMsgCode || (m.codes ?? []).includes(openMsgCode)) : undefined),
    [openMsgCode, localAll],
  )
  const selectedRelayInitial = useMemo(
    () => (openRelayCode ? (d?.relays ?? []).find((r) => r.code === openRelayCode) : undefined),
    [openRelayCode, d?.relays],
  )

  const filter: CommsFilter = { session: session || undefined, role: role || undefined, req: req || undefined, kind, unsent: onlyUnsent, q }
  const waitingCodes = useMemo(() => new Set([...(d?.waiting ?? []), ...(d?.held ?? [])].map((m) => m.code)), [d?.waiting, d?.held])
  const all = (d?.messages ?? []).filter((m) => !waitingCodes.has(m.code)) // 置顶的不在下面重复（原则第 5 条）
  const scoped = all.filter((m) => matches(m, filter))
  const sysCount = scoped.filter((m) => m.system).length
  const shown = scoped.filter((m) => showSys || !m.system)
  const shownRelays = (d?.relays ?? []).filter((r) => matchesRelay(r, filter))
  const timeline = mergeCommsTimeline(shown, shownRelays)
  const isStuck = (m: Msg) => (m.recipients ?? []).some((r) => r.stuck)
  const stuck = (d?.waiting ?? []).filter((m) => isStuck(m) && matches(m, { ...filter, unsent: false }))
  const waiting = (d?.waiting ?? []).filter((m) => !isStuck(m) && matches(m, { ...filter, unsent: false }))
  const held = (d?.held ?? []).filter((m) => matches(m, { ...filter, unsent: false }))
  const offline = (d?.offline ?? []).filter((m) => matches(m, { ...filter, unsent: false }))
  const reqs = useMemo(() => {
    const seen = new Map<string, string>()
    for (const m of [...(d?.waiting ?? []), ...(d?.held ?? []), ...(d?.messages ?? [])]) if (m.requirement && !seen.has(m.requirement)) seen.set(m.requirement, m.requirement_title ?? '')
    return [...seen].sort((a, b) => Number(b[0].slice(2)) - Number(a[0].slice(2)))
  }, [d?.messages, d?.waiting, d?.held])
  const filtered = !!(session || role || req || kind !== 'all' || onlyUnsent || q.trim())
  const clear = () => {
    setParam('session', '')
    setRole('')
    setReq('')
    setKind('all')
    setOnlyUnsent(false)
    setQ('')
  }

  const isSelected = (m: Msg) => !!openMsgCode && (m.code === openMsgCode || (m.codes ?? []).includes(openMsgCode))
  const live = (d?.sessions ?? []).filter((s) => s.status !== 'offline')
  const standby = live.filter((s) => s.status === 'standby').length
  const projName = projList.find((p) => p.id === project)?.name ?? d?.project_name ?? ''
  const sessName = session ? sessions.get(session)?.name || sessions.get(session)?.title || session : ''

  const projectMenu = (
    <Menu
      align="start"
      width="min-w-[260px] max-w-[360px]"
      trigger={
        <button className="inline-flex items-center gap-1 rounded-md font-medium text-fg-2 hover:text-fg" aria-label={t.comms.pickProject}>
          {projName || t.comms.pickProject}
          <ChevronDown className="size-3.5" />
        </button>
      }
      items={projList.map((p) => {
        const activeIso = p.last_active_at || p.last_message_at || p.last_session_at
        const hint = [activeIso ? relTime(activeIso, now) : '', p.remote].filter(Boolean).join(t.common.sep)
        return {
          label: p.name,
          hint: hint || undefined,
          checked: p.id === project,
          trailing: pendingOf.get(p.id) ? <span className="text-[11.5px] text-wait tabular">{t.comms.pendingIn(pendingOf.get(p.id) ?? 0)}</span> : undefined,
          onSelect: () => pickProject(p.id),
        }
      })}
    />
  )
  const roleItems: MenuItem[] = [
    { label: t.comms.anyRole, checked: !role, onSelect: () => setRole('') },
    ...roleList.map((r) => ({ label: t.role[r], checked: role === r, onSelect: () => setRole(r) })),
    { label: t.comms.noRole, checked: role === 'none', onSelect: () => setRole('none') },
  ]
  const reqItems: MenuItem[] = [
    { label: t.comms.anyReq, checked: !req, onSelect: () => setReq('') },
    ...(reqs.length ? reqs.map(([code, title]) => ({ label: `${code} ${title}`, checked: req === code, onSelect: () => setReq(code) })) : [{ type: 'label' as const, label: t.comms.noReqs }]),
  ]
  const chipBtn = (on: boolean) => cx('inline-flex h-8 items-center gap-1 rounded-lg border px-2.5 text-[13px] font-medium whitespace-nowrap transition-colors', on ? 'border-accent/60 bg-accent-soft text-accent' : 'border-line bg-surface text-fg-2 hover:border-line-strong')

  if (projects.isSuccess && projList.length === 0) return <PageHeader title={t.comms.title} subtitle={t.comms.noProject} />

  return (
    <div className="min-w-0">
      <PageHeader
        title={t.comms.title}
        subtitle={
          <span className="flex flex-wrap items-center gap-1.5">
            {projectMenu}
            <span>· {t.comms.subtitle}</span>
          </span>
        }
        actions={<Segmented size="sm" value={range} onChange={setRange} options={(['h1', 'h6', 'today', 'week'] as const).map((v) => ({ value: v, label: t.comms.range[v] }))} />}
      />
      {comms.isError ? (
        <ErrorState error={comms.error} onRetry={() => comms.refetch()} />
      ) : (
        <div
          ref={setBodyEl}
          style={fillH ? { height: fillH } : undefined}
          className={cx('grid min-w-0 gap-5 lg:grid-cols-[310px_minmax(0,1fr)] xl:grid-cols-[336px_minmax(0,1fr)]', fillH && 'lg:overflow-hidden')}
        >
          {/* 左栏：在线会话（桌面端顶栏固定、会话卡片区内部独立滚动） */}
          <section className={cx('flex min-w-0 flex-col', fillH && 'min-h-0 overflow-hidden')}>
            <div className="mb-2.5 flex shrink-0 items-center gap-2">
              <h2 className="text-[15px] font-semibold text-fg">{t.comms.sessions}</h2>
              <span className="text-[12.5px] text-fg-3">{d ? t.comms.sessionsHint(live.length, standby) : ''}</span>
              <button type="button" onClick={() => setEnded(!ended)} aria-pressed={ended} className={cx('ml-auto', chipBtn(ended), 'h-7 text-[12.5px]')}>
                {t.comms.withEnded}
              </button>
            </div>
            <div data-comms-sessions="" className={cx('space-y-2.5', fillH && 'min-h-0 flex-1 overflow-y-auto overscroll-contain px-0.5 pt-0.5 pr-1.5 pb-1')}>
              <button
                type="button"
                onClick={() => setParam('session', '')}
                aria-pressed={!session}
                className={cx('flex h-11 w-full items-center gap-2 rounded-xl border bg-surface px-3.5 text-left', !session ? 'border-accent ring-1 ring-accent/40' : 'border-line hover:border-line-strong')}
              >
                <span className="text-[14px] font-semibold text-fg">{t.comms.allSessions}</span>
                <span className="ml-auto text-[12px] text-fg-3">{d ? t.comms.allHint(d.today, d.today_broadcasts) : ''}</span>
              </button>
              {!d ? (
                [0, 1, 2].map((i) => <Skeleton key={i} className="h-[118px] rounded-xl" />)
              ) : (
                (d.sessions ?? []).map((s) => <SessionItem key={s.key} s={s} now={now} active={s.key === session} onClick={() => pickSession(s.key)} />)
              )}
            </div>
          </section>

          {/* 右栏：消息流（桌面端筛选栏固定、消息区内部独立滚动） */}
          <section className={cx('flex min-w-0 flex-col', fillH && 'min-h-0 overflow-hidden')}>
            <div className="mb-2.5 flex shrink-0 flex-wrap items-center gap-1.5">
              <Segmented size="sm" value={kind} onChange={setKind} options={(['all', 'action', 'fyi', 'cast', 'relay'] as const).map((v) => ({ value: v, label: t.comms.kind[v] }))} />
              <Menu align="start" trigger={<button className={chipBtn(!!role)}>{role ? (role === 'none' ? t.comms.noRole : t.role[role]) : t.comms.role}<ChevronDown className="size-3.5" /></button>} items={roleItems} />
              <Menu align="start" width="min-w-[260px] max-w-[360px]" trigger={<button className={chipBtn(!!req)}>{req || t.comms.req}<ChevronDown className="size-3.5" /></button>} items={reqItems} />
              <button type="button" onClick={() => setOnlyUnsent(!onlyUnsent)} aria-pressed={onlyUnsent} className={chipBtn(onlyUnsent)}>
                {t.comms.onlyUnsent}
              </button>
              {session && (
                <span className={cx(chipBtn(true), 'max-w-[14rem]')}>
                  <span className="truncate">{sessName}</span>
                  <button type="button" aria-label={t.comms.clear} onClick={() => setParam('session', '')} className="-mr-1 rounded p-0.5 hover:bg-accent/10">
                    <X className="size-3.5" />
                  </button>
                </span>
              )}
              <span className="ml-auto flex flex-wrap items-center gap-1.5">
                <button type="button" onClick={() => setShowSys(!showSys)} aria-pressed={showSys} className={chipBtn(showSys)}>
                  <BellOff className={cx('size-3.5', showSys && 'hidden')} />
                  {t.comms.sys(sysCount)}
                </button>
                <span className="relative w-36">
                  <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-fg-3" />
                  <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t.comms.search} aria-label={t.comms.search} className="h-8 pl-8 text-[13px] sm:h-8" />
                </span>
              </span>
            </div>

            <div data-comms-feed="" className={cx('min-w-0', fillH && 'min-h-0 flex-1 overflow-y-auto overscroll-contain pr-1 pb-1')}>
              {/* 没送到：还在等对方醒来的置顶；对方已结束的折叠 */}
              {/* 卡住的：用户能处理的，置顶并写明能做什么（R-478） */}
              {stuck.length > 0 && (
                <Card className="mb-3 overflow-hidden border-wait/40 bg-wait-soft/60 p-0">
                  <div className="flex flex-wrap items-center gap-x-2 px-4 pt-2.5 pb-1 text-[13px]">
                    <span className="font-semibold text-wait">{t.comms.stuck.title(stuck.length)}</span>
                    <span className="text-fg-3">{t.comms.stuck.hint}</span>
                  </div>
                  <StuckRows list={stuck} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} onOpenSession={(k) => setParam('s', k)} isSelected={isSelected} />
                </Card>
              )}

              {/* 待送达：只是排队等对方下次接收，不需要你处理，灰色 */}
              {waiting.length > 0 && (
                <Card className="mb-3 overflow-hidden p-0">
                  <div className="flex items-center gap-2 px-4 pt-2.5 pb-1 text-[13px]">
                    <span className="font-semibold text-fg-2">{t.comms.waiting}</span>
                    <span className="text-fg-3">{t.comms.waitingHint(waiting.length)}</span>
                  </div>
                  {waiting.map((m) => (
                    <Row key={m.code} m={m} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} selected={isSelected(m)} />
                  ))}
                </Card>
              )}

              {/* 无法送达：默认收起，发给已结束会话的上线 / 下线等系统广播不列入 */}
              {offline.length > 0 && (
                <Card className="mb-3 overflow-hidden p-0">
                  <Tip content={t.comms.offlineHint}>
                    <button type="button" onClick={() => setOffOpen(!offOpen)} aria-expanded={offOpen} className="flex w-full items-center gap-1.5 px-4 py-2 text-left text-[12.5px] text-fg-3 hover:text-fg-2">
                      {offOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                      {t.comms.offline(offline.length)}
                    </button>
                  </Tip>
                  {offOpen && (
                    <div className="border-t border-line bg-surface/50 lg:max-h-[348px] lg:overflow-y-auto">
                      {offline.map((m) => (
                        <Row key={m.code} m={m} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} selected={isSelected(m)} muted />
                      ))}
                    </div>
                  )}
                </Card>
              )}

              {/* 只告知、按设计攒着：灰色说明，不算没送到（R-294） */}
              {held.length > 0 && !onlyUnsent && (
                <Card className="mb-3 overflow-hidden p-0">
                  <div className="flex items-center gap-2 px-4 pt-2.5 pb-1 text-[13px]">
                    <span className="font-semibold text-fg-2">{t.comms.held}</span>
                    <span className="text-fg-3">{t.comms.heldHint(held.length)}</span>
                  </div>
                  {held.map((m) => (
                    <Row key={m.code} m={m} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} selected={isSelected(m)} />
                  ))}
                </Card>
              )}

              <Card className="overflow-hidden p-0">
                <div className="flex items-center gap-2 border-b border-line px-4 py-2.5 text-[13px]">
                  <span className="font-semibold text-fg">{t.comms.rangeHead[range]}</span>
                  <span className="text-fg-3">{t.comms.listHead(scoped.length - sysCount + shownRelays.length, sysCount, showSys)}</span>
                  {filtered && (
                    <Button size="sm" variant="ghost" className="ml-auto h-7" onClick={clear}>
                      {t.comms.clear}
                    </Button>
                  )}
                </div>
                {!d ? (
                  <div className="space-y-2 p-4">
                    {[0, 1, 2, 3].map((i) => (
                      <Skeleton key={i} className="h-10" />
                    ))}
                  </div>
                ) : timeline.length === 0 ? (
                  <div className="px-4 py-10 text-center text-sm text-fg-3">{filtered || sysCount ? t.comms.emptyFiltered : t.comms.empty}</div>
                ) : (
                  timeline.map((item) =>
                    item.kind === 'relay' ? (
                      <RelayRow
                        key={item.key}
                        r={item.relay}
                        now={now}
                        sessions={sessions}
                        onPick={pickSession}
                        onOpen={openRelay}
                        selected={openRelayCode === item.relay.code}
                      />
                    ) : (
                      <Row key={item.key} m={item.msg} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} selected={isSelected(item.msg)} />
                    ),
                  )
                )}
                {d?.truncated && <div className="border-t border-line px-4 py-2 text-xs text-fg-3">{t.comms.truncated}</div>}
              </Card>
            </div>
          </section>
        </div>
      )}

      <CommsDrawer
        code={openMsgCode}
        initial={selectedInitial}
        localAll={localAll}
        sessions={sessions}
        now={now}
        onClose={closeMsg}
        onSelect={selectMsgCode}
        onPickSession={pickSession}
      />
      <CommsRelayDrawer
        code={openRelayCode}
        initial={selectedRelayInitial}
        sessions={sessions}
        now={now}
        onClose={closeRelay}
        onPickSession={pickSession}
      />
    </div>
  )
}
