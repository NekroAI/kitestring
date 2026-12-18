import { useEffect, useMemo, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Link, useSearchParams } from 'react-router'
import { useScope } from '../scope'
import { ArrowLeft, ArrowRight, ArrowRightLeft, BellOff, ChevronDown, ChevronRight, Radio, Search, X } from 'lucide-react'
import { refreshTopics, useComms, useProjects } from '../../api/queries'
import { api, unwrap } from '../../api/client'
import { t } from '../../i18n'
import { dayStart, matches, matchesRelay, mergeCommsTimeline, rangeStart, sortCommsProjects, type CommsFilter, type CommsKind, type CommsRange } from '../../lib/comms'
import { cx, duration, formatAbsDate, shortDuration, useDesktop, useMedia, useNow, usePref, wan } from '../../lib/util'
import { Badge, Button, Card, ErrorState, Input, PageHeader, Segmented, Skeleton, Tip } from '../../ui/base'
import { Menu, type MenuItem } from '../../ui/overlay'
import { ToolMark } from '../../ui/marks'
import { RefChip } from '../../ui/refmark'
import { useFillHeight } from '../pool'
import { useOpenThread, useParamPage } from '../nav'
import { Panel } from '../../ui/overlay'
import { GroupCard, GroupHead } from '../../ui/group'
import { CommsDrawer, CommsRelayDrawer, PeerChip, commsDeliverTone, commsDotOf, commsStatusDot, relayStatusLabel, relayStatusTone, type CommsMsg, type CommsRcpt, type CommsRelay, type CommsSess } from '../CommsDrawer'

// 通讯页（R-249，D-1063 方案 B；R-424 全屏双栏独立滚动与消息详情抽屉）：左栏在线会话，右栏按时间列会话之间的消息和广播、送达状态。只看，不发。
// 纸鸢自动发的提醒默认收起，开关上写条数；打开后按时间插回原位、灰显。
// 长时间未送达（常驻会话超过 30 分钟未收到，用户能处理）置顶，导航上的黄色数字只数它（R-478，D-6576）；
// 只是排队的待送达、攒着收进灰色的送达队列；发给已结束会话的永远送不到，默认收起在队列底部（D-1071）。

type Msg = CommsMsg
type Sess = CommsSess
type Rcpt = CommsRcpt

const statusPill: Record<string, string> = { standby: 'bg-accent-soft text-accent', busy: 'bg-accent-soft text-accent', online: 'bg-wait-soft text-wait', offline: 'bg-sunken text-fg-3' }
const roleList = ['pm', 'aide', 'advisor', 'reviewer', 'dev']

const ts = (iso?: string | null) => (iso ? Date.parse(iso) : 0)
const isToday = (iso: string, now: number) => new Date(iso).toDateString() === new Date(now).toDateString()
const hm = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false })
const md = (iso: string) => formatAbsDate(Date.parse(iso))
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
      data-anchor-id={`msg:${m.code}`}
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
        dim && !selected && 'opacity-60 dark:opacity-85',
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
      data-anchor-id={`relay:${r.code}`}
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

function SessionItem({ s, multi, now, active, stuck, onClick }: { s: Sess; multi?: boolean; now: number; active: boolean; stuck: boolean; onClick: () => void }) {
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
          {/* 多项目合并查看时写明所属项目（R-510） */}
          {multi && s.project_name && `${s.project_name} · `}
          {s.harness}
          {s.device && ` · ${s.device}`}
        </span>
      </div>
      <Tip content={s.wake_why} truncated>
        <div className={cx('mt-1 truncate text-[12px]', s.waiting && stuck ? 'text-wait' : 'text-fg-3')}>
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

// SessionLine：手机列表页的一行（R-510）：左边工具色块，中间名字 / 身份与状态，右边时间和收发数；固定 68px，点进对话页
function SessionLine({ s, multi, now, stuck, onClick }: { s: Sess; multi?: boolean; now: number; stuck: boolean; onClick: () => void }) {
  const open = s.open ?? []
  const why = s.waiting && s.waiting_since ? t.comms.waitingOn(s.waiting, duration(s.waiting_since, now)) : s.held ? t.comms.heldOn(s.held) : s.wake_now ? `${t.comms.wakeNow} · ${s.wake_why}` : s.wake_why
  return (
    <button type="button" data-anchor-id={`sess:${s.key}`} onClick={onClick} className="press flex h-[68px] w-full min-w-0 items-center gap-3 bg-surface px-3.5 text-left active:scale-100">
      <span className="flex size-9 shrink-0 items-center justify-center rounded-[10px] bg-sunken">
        <ToolMark tool={s.tool} size="sm" />
      </span>
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="min-w-0 truncate text-[15px] font-semibold text-fg">{s.name || s.title || t.comms.untitled(s.harness)}</span>
          <span className={cx('shrink-0 rounded-md bg-sunken px-1.5 text-[12px] leading-5', s.role ? 'text-fg-2' : 'text-fg-3')}>{s.role_name}</span>
          {multi && s.project_name && <span className="min-w-0 truncate text-meta text-fg-3">{s.project_name}</span>}
        </span>
        <span className="flex min-w-0 items-center gap-1.5 text-meta text-fg-3">
          <span className={cx('size-1.5 shrink-0 rounded-full', commsStatusDot[s.status])} />
          <span className="shrink-0">{s.status_label}</span>
          {open[0] && <span className="shrink-0 font-mono text-[12px]">{open[0].code}</span>}
          <span className={cx('min-w-0 truncate', s.waiting && stuck && 'text-wait')}>{why}</span>
        </span>
      </span>
      <span className="flex shrink-0 flex-col items-end gap-0.5 text-meta text-fg-3 tabular">
        <span>{shortDuration(s.last_active_at, now)}</span>
        {s.waiting > 0 && stuck ? <span className="rounded-full bg-wait px-1.5 text-[12px] leading-[18px] font-semibold text-bg">{s.waiting}</span> : <span className="text-caption">{t.comms.inOut(s.in, s.out)}</span>}
      </span>
    </button>
  )
}

// 长时间未送达（R-478，D-6576 方案 A）：常驻会话超过 30 分钟未收到别人发的消息，用户能处理——打开会话继续处理，或标「不用送了」。
// 按「消息 × 卡住的收件方」逐行列出（广播里只列卡住的那几个），一行固定高：左边两行与时间线同一排版，右边两个操作（原则第 3 条）。
function StuckCard({ list, now, sessions, onPick, onOpen, onOpenSession, isSelected, className }: { className?: string; list: Msg[]; now: number; sessions: Map<string, Sess>; onPick: (k: string) => void; onOpen: (m: Msg) => void; onOpenSession: (k: string) => void; isSelected: (m: Msg) => boolean }) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState('')
  const dismiss = async (code: string) => {
    setBusy(code)
    try {
      await unwrap(api.POST('/api/comms/deliveries/{code}/dismiss', { params: { path: { code } } }))
      refreshTopics(qc, ['comms'])
      toast.success(t.comms.stuck.dismissed)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy('')
    }
  }
  const rows = list.flatMap((m) => (m.recipients ?? []).filter((r) => r.stuck).map((r) => ({ m, r })))
  return (
    <Card data-comms-stuck="" className={cx('overflow-hidden border-wait/45 p-0', className)}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 border-b border-wait/20 bg-wait-soft/55 px-3 py-2.5 sm:px-4">
        <span className="flex items-center gap-2 text-[13.5px] font-semibold text-fg">
          <span className="size-2 rounded-full bg-wait" />
          {t.comms.stuck.title}
          <span className="text-wait tabular">{rows.length}</span>
        </span>
        <span className="min-w-0 text-[12.5px] text-fg-3">{t.comms.stuck.hint}</span>
      </div>
      {rows.map(({ m, r }) => {
        const selected = isSelected(m)
        return (
          <div
            key={`${m.code}:${r.code ?? r.to}`}
            data-comms-row={m.code}
            className={cx(
              'flex min-w-0 flex-col border-b border-line/70 transition-colors last:border-b-0 sm:h-[64px] sm:flex-row sm:items-center sm:gap-3 sm:pr-4',
              selected ? 'bg-accent-soft/75 shadow-[inset_2px_0_0_var(--accent)]' : 'hover:bg-hover/55',
            )}
          >
            <div
              role="button"
              tabIndex={0}
              aria-selected={selected}
              onClick={() => onOpen(m)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault()
                  onOpen(m)
                }
              }}
              className="flex min-w-0 flex-1 cursor-pointer flex-col justify-center gap-1 self-stretch px-3 pt-2.5 outline-none focus-visible:bg-hover/70 sm:pt-0 sm:pr-0 sm:pl-4"
            >
              <div className="flex min-w-0 items-center gap-1.5 overflow-hidden text-[12px]">
                <span className="w-10 shrink-0 text-fg-3 tabular sm:w-11">{when(m.created_at, now)}</span>
                {m.from && <PeerChip k={m.from.key} role={m.from.role} title={m.from.title} tool={m.from.tool} toolKey={m.from.tool_key} sessions={sessions} onPick={onPick} />}
                <ArrowRight className="size-3 shrink-0 text-fg-3" />
                <PeerChip k={r.to} role={r.role} title={r.title} tool={r.tool} toolKey={r.tool_key} sessions={sessions} onPick={onPick} />
                {m.requirement && (
                  <span className="hidden min-w-0 shrink md:inline-flex" onClick={(e) => e.stopPropagation()}>
                    <RefChip code={m.requirement} title={m.requirement_title} label="title" />
                  </span>
                )}
                <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-1.5 text-[11.5px] whitespace-nowrap text-wait">
                  <span className="size-1.5 rounded-full border border-wait" />
                  {t.comms.waited(shortDuration(m.created_at, now))}
                </span>
              </div>
              <Tip content={<span className="whitespace-pre-wrap">{m.text}</span>} truncated>
                <div className="truncate pl-[2.875rem] text-[13.5px] text-fg sm:pl-[3.125rem]">{m.text}</div>
              </Tip>
            </div>
            <div className="flex shrink-0 items-center gap-1.5 px-3 pt-2 pb-2.5 pl-[3.625rem] sm:p-0">
              <Button size="sm" onClick={() => onOpenSession(r.to)}>
                {t.comms.stuck.open}
              </Button>
              <Button size="sm" variant="ghost" loading={busy === r.code} disabled={!r.code} onClick={() => r.code && void dismiss(r.code)}>
                {t.comms.stuck.dismiss}
              </Button>
            </div>
          </div>
        )
      })}
    </Card>
  )
}

// 送达队列里一组的小标题：状态点 + 名称 + 条数 + 一句说明（灰色，不需要处理）
function QueueHead({ dot, label, n, hint }: { dot: string; label: string; n: number; hint: string }) {
  return (
    <div className="flex h-9 min-w-0 items-center gap-2 border-b border-line/70 bg-sunken/45 px-3 text-[12.5px] sm:px-4">
      <span className={cx('size-1.5 shrink-0 rounded-full', dot)} />
      <span className="shrink-0 font-medium text-fg-2">{label}</span>
      <span className="shrink-0 text-fg-3 tabular">{n}</span>
      <Tip content={hint} truncated>
        <span className="min-w-0 truncate text-fg-3">{hint}</span>
      </Tip>
    </div>
  )
}

export function TeamCommsView() {
  return <CommsBody />
}

function CommsBody() {
  const now = useNow()
  const desktop = useDesktop()
  const openThread = useOpenThread()
  const twoCol = useMedia('(min-width: 1024px)')
  const [bodyEl, setBodyEl] = useState<HTMLDivElement | null>(null)
  const fillH = useFillHeight(bodyEl, twoCol)

  const projects = useProjects()
  // 按项目最近活跃时间降序排列（R-424）：最近团队消息 / 最近活跃会话优先，兜底项目更新时间
  const projList = useMemo(() => sortCommsProjects((projects.data?.projects ?? []).filter((p) => !p.hidden)), [projects.data])
  const [params, setParams] = useSearchParams()
  // 通讯跟范围走（R-510）：去掉页内项目切换；全部 / 工作空间范围合并查看多个项目，会话卡片和消息上标出所属项目
  const sc = useScope()
  const multi = sc.scope.kind !== 'project'
  // 手机两级（R-510）：列表页 → 点进全屏对话页（?chat=会话键，全部会话为 all），浏览器返回键关掉；桌面按会话筛选同一个值
  const [chat, openChat, closeChat] = useParamPage('chat')
  const session = params.get('session') || (chat && chat !== 'all' ? chat : '')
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
  const comms = useComms(sc.query, since, day, ended)
  const d = comms.data

  const setParam = (k: string, v: string) =>
    setParams((p) => {
      const n = new URLSearchParams(p)
      if (v) n.set(k, v)
      else n.delete(k)
      return n
    })
  const pickSession = (k: string) => {
    if (!desktop) {
      // 手机：对话页里点会话名换成看那个会话，不再叠一层
      if (chat) setParams((p) => {
        const n = new URLSearchParams(p)
        n.set('chat', k === session ? 'all' : k)
        n.delete('session')
        return n
      }, { replace: true })
      else openChat(k)
      return
    }
    setParam('session', k === session ? '' : k)
  }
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
  // 消息 / 接力详情在手机上也是全屏页：关掉时退回打开前那条记录（R-510）
  const closeMsg = useParamPage('msg')[2]
  const closeRelay = useParamPage('relay')[2]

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
  const stuckCard = stuck.length > 0 && (
    <StuckCard list={stuck} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} onOpenSession={(k) => openThread(k)} isSelected={isSelected} className={desktop ? 'mb-3' : 'mb-5'} />
  )
  // 有长时间未送达的会话：左栏卡片上「待送达 N 条」才用黄色，其余排队的灰色（黄色只表示能处理的事）
  const stuckTo = useMemo(() => new Set((d?.waiting ?? []).flatMap((m) => (m.recipients ?? []).filter((r) => r.stuck).map((r) => r.to))), [d?.waiting])
  const live = (d?.sessions ?? []).filter((s) => s.status !== 'offline')
  const standby = live.filter((s) => s.status === 'standby').length
  const sessName = session ? sessions.get(session)?.name || sessions.get(session)?.title || session : ''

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

  const filterBar = (
    <div data-no-edge-back="" className={cx('mb-2.5 flex shrink-0 items-center gap-1.5', desktop ? 'flex-wrap' : 'no-scrollbar -mx-4 overflow-x-auto px-4 pb-0.5 [&>*]:shrink-0')}>
      <Segmented size="sm" value={kind} onChange={setKind} options={(['all', 'action', 'fyi', 'cast', 'relay'] as const).map((v) => ({ value: v, label: t.comms.kind[v] }))} />
      <Menu align="start" trigger={<button className={chipBtn(!!role)}>{role ? (role === 'none' ? t.comms.noRole : t.role[role]) : t.comms.role}<ChevronDown className="size-3.5" /></button>} items={roleItems} />
      <Menu align="start" width="min-w-[260px] max-w-[360px]" trigger={<button className={chipBtn(!!req)}>{req || t.comms.req}<ChevronDown className="size-3.5" /></button>} items={reqItems} />
      <button type="button" onClick={() => setOnlyUnsent(!onlyUnsent)} aria-pressed={onlyUnsent} className={chipBtn(onlyUnsent)}>
        {t.comms.onlyUnsent}
      </button>
      {session && desktop && (
        <span className={cx(chipBtn(true), 'max-w-[14rem]')}>
          <span className="truncate">{sessName}</span>
          <button type="button" aria-label={t.comms.clear} onClick={() => setParam('session', '')} className="-mr-1 rounded p-0.5 hover:bg-accent/10">
            <X className="size-3.5" />
          </button>
        </span>
      )}
      <span className={cx('flex items-center gap-1.5', desktop ? 'ml-auto flex-wrap' : 'shrink-0')}>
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
  )
  const feed = (
    <div data-comms-feed="" className={cx('min-w-0', fillH && 'min-h-0 flex-1 overflow-y-auto overscroll-contain pr-1 pb-1')}>
      {/* 长时间未送达：用户能处理的置顶（R-478）；手机上放到页首，见上方 */}
      {desktop && stuckCard}

      {/* 送达队列：待送达、攒着只是排队，不需要处理，灰色小标题；无法送达默认收起在最底下（R-478） */}
      {(waiting.length > 0 || (held.length > 0 && !onlyUnsent) || offline.length > 0) && (
        <Card data-comms-queue="" className="mb-3 overflow-hidden p-0 max-pc:rounded-card max-pc:border-0 max-pc:shadow-sh1">
          {waiting.length > 0 && (
            <>
              <QueueHead dot="border border-wait" label={t.comms.waiting} n={waiting.length} hint={t.comms.waitingHint} />
              {waiting.map((m) => (
                <Row key={m.code} m={m} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} selected={isSelected(m)} />
              ))}
            </>
          )}
          {held.length > 0 && !onlyUnsent && (
            <>
              <QueueHead dot="border border-fg-3" label={t.comms.held} n={held.length} hint={t.comms.heldHint} />
              {held.map((m) => (
                <Row key={m.code} m={m} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} selected={isSelected(m)} />
              ))}
            </>
          )}
          {offline.length > 0 && (
            <>
              <button
                type="button"
                onClick={() => setOffOpen(!offOpen)}
                aria-expanded={offOpen}
                className={cx('flex h-9 w-full min-w-0 items-center gap-2 px-3 text-left text-[12.5px] transition-colors hover:bg-hover/55 sm:px-4', offOpen ? 'border-b border-line/70 bg-sunken/45' : '')}
              >
                <ChevronRight className={cx('size-3.5 shrink-0 text-fg-3 transition-transform', offOpen && 'rotate-90')} />
                <span className="shrink-0 font-medium text-fg-2">{t.comms.offline}</span>
                <span className="shrink-0 text-fg-3 tabular">{offline.length}</span>
                <span className="min-w-0 truncate text-fg-3">{t.comms.offlineHint}</span>
              </button>
              {offOpen && (
                <div className="pc:max-h-[348px] pc:overflow-y-auto">
                  {offline.map((m) => (
                    <Row key={m.code} m={m} now={now} sessions={sessions} onPick={pickSession} onOpen={openMsg} selected={isSelected(m)} muted />
                  ))}
                </div>
              )}
            </>
          )}
        </Card>
      )}

      <Card className="overflow-hidden p-0 max-pc:rounded-card max-pc:border-0 max-pc:shadow-sh1">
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
  )

  if (projects.isSuccess && projList.length === 0) return <PageHeader title={t.comms.title} subtitle={t.comms.noProject} />

  const chatName = chat === 'all' || !chat ? t.comms.allSessions : sessName
  const chatSess = session ? sessions.get(session) : undefined
  const chatPage = (
    <Panel open={!!chat} onClose={closeChat} title={chatName} subtitle={chatSess ? [chatSess.role_name, chatSess.status_label, t.comms.inOut(chatSess.in, chatSess.out)].filter(Boolean).join(t.common.sep) : d ? t.comms.allHint(d.today, d.today_broadcasts) : undefined}>
      {filterBar}
      {feed}
    </Panel>
  )

  // 手机（R-510）：列表页只放会话，点进去是全屏对话页；长时间未送达放在页首，进来先看到能处理的事
  if (!desktop)
    return (
      <div className="min-w-0" data-team-comms-view="">
        <div className="mb-3 flex min-w-0 items-center gap-2">
          <Link
            to={sc.to('comms')}
            className="inline-flex h-9 shrink-0 items-center gap-1 rounded-lg px-2 text-[13.5px] font-medium text-accent hover:bg-hover"
          >
            <ArrowLeft className="size-4" />
            <span>{t.ws.backToWorkspace}</span>
          </Link>
          <h1 className="min-w-0 flex-1 truncate font-display text-[17px] font-semibold text-fg">{t.ws.teamRecords}</h1>
          <Segmented size="sm" value={range} onChange={setRange} options={(['h1', 'h6', 'today', 'week'] as const).map((v) => ({ value: v, label: t.comms.range[v] }))} />
        </div>
        {stuckCard}
        {comms.isError ? (
          <ErrorState error={comms.error} onRetry={() => comms.refetch()} />
        ) : (
          <section>
            <GroupHead
              right={
                <button type="button" onClick={() => setEnded(!ended)} aria-pressed={ended} className={cx('tap shrink-0 text-meta', ended ? 'font-semibold text-accent' : 'text-fg-3')}>
                  {t.comms.withEnded}
                </button>
              }
            >
              <span className="font-semibold text-fg-2">{t.comms.sessions}</span>
              <span className="truncate">{d ? t.comms.sessionsHint(live.length, standby) : ''}</span>
            </GroupHead>
            <GroupCard className="mt-1.5" inset={62}>
              <button type="button" onClick={() => openChat('all')} className="press flex h-[52px] w-full items-center gap-3 bg-surface px-3.5 text-left active:scale-100">
                <span className="flex size-9 shrink-0 items-center justify-center rounded-[10px] bg-accent-soft text-accent">
                  <Radio className="size-[18px]" />
                </span>
                <span className="text-[15px] font-semibold text-fg">{t.comms.allSessions}</span>
                <span className="ml-auto truncate text-meta text-fg-3">{d ? t.comms.allHint(d.today, d.today_broadcasts) : ''}</span>
                <ChevronRight className="size-4 shrink-0 text-fg-3" />
              </button>
              {!d
                ? [0, 1, 2].map((i) => <Skeleton key={i} className="h-[68px] rounded-none" />)
                : (d.sessions ?? []).map((s) => <SessionLine key={s.key} s={s} multi={multi} now={now} stuck={stuckTo.has(s.key)} onClick={() => openChat(s.key)} />)}
            </GroupCard>
          </section>
        )}
        {chatPage}
        <CommsDrawer code={openMsgCode} initial={selectedInitial} localAll={localAll} sessions={sessions} now={now} onClose={closeMsg} onSelect={selectMsgCode} onPickSession={pickSession} />
        <CommsRelayDrawer code={openRelayCode} initial={selectedRelayInitial} sessions={sessions} now={now} onClose={closeRelay} onPickSession={pickSession} />
      </div>
    )

  return (
    <div className="min-w-0" data-team-comms-view="">
      <PageHeader
        title={t.ws.teamRecords}
        subtitle={t.comms.subtitle}
        actions={
          <div className="flex items-center gap-2">
            <Link
              to={sc.to('comms')}
              data-team-back-ws=""
              className="inline-flex h-8 items-center gap-1.5 rounded-lg border border-line bg-surface px-3 text-[13px] font-medium text-fg-2 transition hover:border-line-strong hover:text-fg"
            >
              <ArrowLeft className="size-3.5" />
              <span>{t.ws.backToWorkspace}</span>
            </Link>
            <Segmented size="sm" value={range} onChange={setRange} options={(['h1', 'h6', 'today', 'week'] as const).map((v) => ({ value: v, label: t.comms.range[v] }))} />
          </div>
        }
      />
      {/* 手机上会话列表很长：长时间未送达放到页首，进来先看到能处理的事 */}
      {!desktop && stuckCard}
      {comms.isError ? (
        <ErrorState error={comms.error} onRetry={() => comms.refetch()} />
      ) : (
        <div
          ref={setBodyEl}
          style={fillH ? { height: fillH } : undefined}
          className={cx('grid min-w-0 gap-5 lg:grid-cols-[276px_minmax(0,1fr)] xl:grid-cols-[336px_minmax(0,1fr)]', fillH && 'lg:overflow-hidden')}
        >
          {/* 左栏：在线会话（桌面端顶栏固定、会话卡片区内部独立滚动；768～1023 纵向排避免右栏消息被挤裁） */}
          <section className={cx('flex min-w-0 flex-col', fillH && 'min-h-0 overflow-hidden')}>
            <div className="mb-2.5 flex shrink-0 items-center gap-2">
              <h2 className="text-[15px] font-semibold text-fg">{t.comms.sessions}</h2>
              <span className="text-[12.5px] text-fg-3">{d ? t.comms.sessionsHint(live.length, standby) : ''}</span>
              <button type="button" onClick={() => setEnded(!ended)} aria-pressed={ended} className={cx('ml-auto', chipBtn(ended), 'h-7 text-[12.5px]')}>
                {t.comms.withEnded}
              </button>
            </div>
            <div data-comms-sessions="" className={cx('grid gap-2.5 sm:grid-cols-2 lg:block lg:space-y-2.5', fillH && 'min-h-0 flex-1 overflow-y-auto overscroll-contain px-0.5 pt-0.5 pr-1.5 pb-1')}>
              <button
                type="button"
                onClick={() => setParam('session', '')}
                aria-pressed={!session}
                className={cx('flex h-11 w-full items-center gap-2 rounded-xl border bg-surface px-3.5 text-left sm:col-span-2', !session ? 'border-accent ring-1 ring-accent/40' : 'border-line hover:border-line-strong')}
              >
                <span className="text-[14px] font-semibold text-fg">{t.comms.allSessions}</span>
                <span className="ml-auto text-[12px] text-fg-3">{d ? t.comms.allHint(d.today, d.today_broadcasts) : ''}</span>
              </button>
              {!d ? (
                [0, 1, 2].map((i) => <Skeleton key={i} className="h-[118px] rounded-xl" />)
              ) : (
                (d.sessions ?? []).map((s) => <SessionItem key={s.key} s={s} multi={multi} now={now} active={s.key === session} stuck={stuckTo.has(s.key)} onClick={() => pickSession(s.key)} />)
              )}
            </div>
          </section>

          {/* 右栏：消息流（桌面端筛选栏固定、消息区内部独立滚动） */}
          <section className={cx('flex min-w-0 flex-col', fillH && 'min-h-0 overflow-hidden')}>
            {filterBar}
            {feed}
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
