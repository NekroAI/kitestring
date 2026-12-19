import { useMemo, useState, type ReactNode } from 'react'
import { useNavigate } from 'react-router'
import {
  Archive,
  ArchiveRestore,
  ArrowLeft,
  ArrowLeftRight,
  ChevronDown,
  ChevronRight,
  Copy,
  HelpCircle,
  Hourglass,
  ListChecks,
  Lock,
  LockOpen,
  MessageSquare,
  MonitorDot,
  Pencil,
  Pin,
  PinOff,
  RefreshCw,
  ShieldAlert,
  Square,
  Terminal,
  TimerOff,
  TriangleAlert,
  Unlink,
  X,
} from 'lucide-react'
import { toast } from 'sonner'
import type { Session } from '../api/client'
import { useDecisions, useSessionDetail } from '../api/queries'
import { t } from '../i18n'
import { canShowKill, killDisabledReason } from '../lib/killSession'
import { modelShort } from '../lib/model'
import { resumeCommand, resumeNeedsLogin } from '../lib/resume'
import { ALL, scopedPath } from '../lib/scope'
import { stalledLine, stuckIdleLine } from '../lib/stuck'
import { canCancelSessionTurn, findPendingToolPerm } from '../lib/toolPerm'
import { absTime, copyText, cx, deadlineTime, duration, shortDuration, shortPath, useNow, wan } from '../lib/util'
import { dedupeCapReason, sessionHandle, teamCommsHref, titleContainsRole } from '../lib/workspace'
import { Badge, Blank, ErrorState, Skeleton, Tip } from '../ui/base'
import { displayState, isRetiredQuiet, RoleBadge, StatusDot } from '../ui/marks'
import { Linkify, RefChip } from '../ui/refmark'
import { SessionProjectAvatar } from './workspace/SessionAvatar'
import { WsButton, WsIconButton } from './workspace/wsControls'
import { useActions, useBusy } from './actions'
import { CtxRing, ctxLoad } from './assign'
import {
  canHandoff,
  canKeepOnline,
  canStop,
  compactCommand,
  HandoffCard,
  HandoffIcon,
  isMemberRole,
  KEEP_ONLINE_PRESETS,
  keepOnlineActive,
  offlineOf,
  silentTail,
  silentTool,
  stalledCodes,
  StopIcon,
  stoppingOf,
  stuckOf,
  stuckSince,
  useEndAndNewSession,
  useRequestHandoff,
  useStopSession,
  type Handoff,
} from './compact'
import { RelayResumeGuide, relayStatusLabel, relayStatusTone, type CommsRelay } from './CommsDrawer'
import { KillIcon, useKillSession } from './killSession'
import { useOpenAsk, useOpenThread, useParamPage } from './nav'
import { useScope } from './scope'
import { ProjectMark } from './scopeJump'
import { sessionNow, sessionTitle, splitTool } from './SessionCard'
import { openSessionRename } from './SessionRenameDialog'
import { hm } from './sessionTurns'

// 统一会话详情组件（R-905 §6 / §9.2）：
// 同一份详情挂到工作台抽屉（?s=）、会话工作区右栏与移动端详情层。
// 按需拉取 /api/sessions/{key}，绝不拉取 turns，也不含聊天记录或输入框。

const offlineHanded = (s: Session, hs: Handoff[]) =>
  hs.some((h) => h.from_session === s.key && (h.status === 'written' || h.status === 'taken'))

export function sessionStateLine(s: Session, hs: Handoff[], now: number): { dot: string; label: string; detail: string } {
  const off = offlineOf(s)
  if (off && s.state === 'ended')
    return s.retired_at
      ? { dot: 'ended', label: t.turns.st.retired, detail: t.turns.retiredBy }
      : { dot: 'ended', label: t.turns.st.ended, detail: t.turns.endedAt(hm(off)) }
  if (off)
    return {
      dot: 'ended',
      label: t.turns.st.offline,
      detail: isMemberRole(s.role) && offlineHanded(s, hs) ? t.turns.offlineHanded(hm(off)) : t.turns.offlineBare(hm(off)),
    }
  if (stoppingOf(s)) return { dot: displayState(s), label: t.turns.st.stopping, detail: t.stop.stoppingDetail }
  if (s.retired_at && (s.state === 'ended' || isRetiredQuiet(s)))
    return { dot: 'ended', label: t.turns.st.retired, detail: t.turns.retiredBy }
  const ds = displayState(s)
  const label = ds === 'waiting_approval' && s.approval_inferred ? t.session.inferredApproval : (t.turns.st[ds] ?? t.state[ds] ?? ds)
  if (ds === 'parked') return { dot: ds, label, detail: s.parked_until ? t.turns.parkedUntil(hm(s.parked_until)) : t.turns.parkedPlain }
  if (ds === 'ended' || ds === 'done') return { dot: ds, label, detail: '' }
  return { dot: ds, label, detail: s.state_since ? duration(s.state_since, now) : '' }
}

function NoticeRow({ icon, tone, children, action }: { icon: ReactNode; tone: 'wait' | 'danger' | 'accent' | 'reply'; children: ReactNode; action?: ReactNode }) {
  const cls = {
    wait: 'bg-wait-soft/75 text-wait border border-wait/20',
    danger: 'bg-danger-soft/75 text-danger border border-danger/25',
    accent: 'bg-accent-soft/75 text-accent border border-accent/20',
    reply: 'bg-reply-soft/75 text-reply border border-reply/20',
  }[tone]
  return (
    <div className={cx('rounded-[10px] px-3 py-2.5 text-[12.5px] leading-relaxed', cls)}>
      <div className="flex items-start gap-2">
        <span className="mt-[2px] shrink-0">{icon}</span>
        <div className="min-w-0 flex-1 text-fg-2">{children}</div>
      </div>
      {action && <div className="mt-2 flex flex-wrap items-center gap-2 pl-5.5">{action}</div>}
    </div>
  )
}

function SectionTitle({ children, className }: { children: ReactNode; className?: string }) {
  return <h3 className={cx('text-[11.5px] font-semibold tracking-[0.04em] text-fg-3', className)}>{children}</h3>
}

function KV({ label, children, mono }: { label: string; children: ReactNode; mono?: boolean }) {
  return (
    <div className="grid grid-cols-[76px_minmax(0,1fr)] items-baseline gap-2 py-1 text-[13px]">
      <dt className="shrink-0 text-fg-3">{label}</dt>
      <dd className={cx('min-w-0 break-words text-fg', mono && 'font-mono text-[12.5px]')}>{children || <Blank />}</dd>
    </div>
  )
}

function ActivityBars({ activity }: { activity: readonly number[] }) {
  const vals = activity.slice(-16)
  const max = Math.max(...vals, 0)
  if (max <= 0) return null
  return (
    <div className="mt-2.5 flex h-7 items-end gap-[3px]" aria-hidden data-detail-activity-bars="">
      {vals.map((v, i) => {
        const pct = v > 0 ? Math.max(20, Math.round((v / max) * 100)) : 10
        return (
          <span
            key={i}
            style={{ height: `${pct}%` }}
            className={cx(
              'flex-1 rounded-[2px]',
              v > 0 ? 'bg-accent/85 dark:bg-accent/90' : 'bg-line-strong/45 dark:bg-white/12',
            )}
          />
        )
      })}
    </div>
  )
}

export function SessionDetailBody({
  sessionKey,
  showEnterSession,
  onClose,
  showBack,
  showHeader = true,
  className,
}: {
  sessionKey: string
  showEnterSession?: boolean
  onClose?: () => void
  showBack?: boolean
  showHeader?: boolean
  className?: string
}) {
  const now = useNow()
  const sc = useScope()
  const navigate = useNavigate()
  const openThread = useOpenThread()
  const openAsk = useOpenAsk()
  const openNewReq = useParamPage('new')[1]
  const q = useSessionDetail(sessionKey)
  const decisions = useDecisions()
  const { linkReq, keepOnline, markDone, pinSession, cancelSessionTurn, cancelSessionCompact } = useActions()
  const [cancelling, wrapCancel] = useBusy()
  const [cancellingCompact, wrapCancelCompact] = useBusy()
  const [pinning, wrapPin] = useBusy()
  const endAndNew = useEndAndNewSession()
  const requestHandoff = useRequestHandoff()
  const stopSession = useStopSession()
  const killSession = useKillSession()
  const [diagOpen, setDiagOpen] = useState(false)

  const s = q.data?.session
  const handoffs = (q.data?.handoffs ?? []) as Handoff[]
  const relays = (q.data?.relays ?? []) as CommsRelay[]

  const pendingDecisions = useMemo(
    () => (decisions.data ?? []).filter((d) => d.session_key === sessionKey && d.status === 'pending'),
    [decisions.data, sessionKey],
  )

  if (q.isError) {
    return (
      <div className={cx('p-4', className)}>
        <ErrorState error={q.error} onRetry={() => q.refetch()} />
      </div>
    )
  }

  if (!s) {
    return (
      <div className={cx('space-y-3 p-4', className)}>
        <Skeleton className="h-6 w-44" />
        <Skeleton className="h-16" />
        <Skeleton className="h-24" />
      </div>
    )
  }

  const st = sessionStateLine(s, handoffs, now)
  const ds = displayState(s)
  const stuck = stuckOf(s)
  const ctx = s.state !== 'ended' ? ctxLoad(s) : null
  const cap = s.delivery_cap
  const permDec = ds === 'waiting_approval' ? findPendingToolPerm(decisions.data ?? [], s.key) : undefined
  const activeReqs = (s.requirements ?? []).filter((r) => r.status !== 'done' && r.status !== 'shelved')
  const bgTasks = s.tasks ?? []
  const canCancel = cap ? cap.can_cancel_turn : canCancelSessionTurn(s)
  const locked = keepOnlineActive(s, now)
  const killReason = canShowKill(s) ? killDisabledReason(s, t.kill) : null
  const outRelay = relays.find((r) => r.from.key === s.key && (r.status === 'completed' || r.status === 'pending'))
  const inRelay = !outRelay ? relays.find((r) => r.to?.key === s.key) : undefined
  const activeRelay = outRelay ?? inRelay
  const successorKey = outRelay?.to?.key || ''
  const successorTitle = outRelay?.to_title || outRelay?.to?.title || outRelay?.to_short_id || ''

  const launchLabel = s.launch_mode ? (t.ws.detail.launchModes[s.launch_mode] ?? s.launch_mode) : ''
  const toolLine = [t.tool[s.tool] ?? s.tool, launchLabel].filter(Boolean).join(t.common.sep)
  const busy = s.state === 'running' || s.state === 'background'
  const teamScope = s.project_id ? { kind: 'project' as const, id: s.project_id } : (sc.scope ?? ALL)

  const handleEnterSession = () => {
    openThread(s.key, { projectId: s.project_id, fromDetail: true })
  }

  const handlePin = () =>
    void wrapPin(async () => {
      const next = !s.workspace_pinned
      if (await pinSession(s.key, next)) {
        toast.success(next ? t.ws.pinnedToast : t.ws.unpinnedToast)
      }
    })

  const handleCancelTurn = () =>
    void wrapCancel(async () => {
      if (await cancelSessionTurn(s.key)) toast.success(t.session.turnCancelled)
    })

  // 紧急提醒（只在真正需要用户处理或异常时展示，不常驻普通状态红条）
  const notices: ReactNode[] = []
  if (s.state !== 'ended') {
    if (ds === 'waiting_approval' && s.approval_inferred) {
      notices.push(
        <NoticeRow key="appr-inf" tone="wait" icon={<ShieldAlert className="size-3.5" />}>
          <div className="text-fg">{t.ask.inferredLine(hm(s.state_since), s.state_detail, s.device_name, s.terminal ?? '')}</div>
          <div className="mt-0.5 text-[11.5px] text-fg-3">{t.ask.inferredNote}</div>
        </NoticeRow>,
      )
    } else if (ds === 'waiting_approval') {
      notices.push(
        <NoticeRow
          key="appr"
          tone="wait"
          icon={<ShieldAlert className="size-3.5" />}
          action={
            permDec && (
              <button type="button" onClick={() => openAsk(`d:${permDec.code}`)} className="shrink-0 font-medium text-wait hover:underline">
                {t.ws.detail.openApproval}
              </button>
            )
          }
        >
          <span className="font-mono text-[12px] break-all text-fg">{s.state_detail}</span>
          <span className="ml-1.5 text-fg-3">{permDec ? t.session.approvalWebHint : t.session.approvalHint}</span>
        </NoticeRow>,
      )
    }
    if (ds === 'waiting_answer') {
      const [name, brief] = splitTool(s.state_detail)
      notices.push(
        <NoticeRow key="ans" tone="reply" icon={name === 'ExitPlanMode' ? <ListChecks className="size-3.5" /> : <HelpCircle className="size-3.5" />}>
          <span className="font-medium text-reply">{name === 'ExitPlanMode' ? t.session.planConfirm : t.session.asking}</span>
          {brief && <span className="ml-1.5 text-fg">{brief}</span>}
        </NoticeRow>,
      )
    }
    if (s.tools_stale) {
      notices.push(
        <NoticeRow key="stale" tone="wait" icon={<RefreshCw className="size-3.5" />}>
          {t.session.toolsStaleTip(s.tools_stale)}
        </NoticeRow>,
      )
    }
    if (s.other_terminal) {
      notices.push(
        <NoticeRow key="term" tone="accent" icon={<MonitorDot className="size-3.5" />}>
          {t.session.otherTerminalShort}
        </NoticeRow>,
      )
    }
    // 按申请上下文压缩状态（R-904）：显示进行中状态、失败或结果未知；等待空闲 / 压缩中支持所有者取消。
    if (s.compact && s.compact.status !== 'recovered') {
      const req = s.compact
      const cst = req.status
      const canCancelCompact = cst === 'requested' || cst === 'waiting_idle' || cst === 'running'
      const tone: 'wait' | 'danger' | 'accent' = cst === 'failed' || cst === 'unknown' ? 'danger' : cst === 'running' || cst === 'confirmed' ? 'accent' : 'wait'
      const compactLabel =
        cst === 'requested'
          ? t.session.compactReq.requested
          : cst === 'waiting_idle'
            ? t.session.compactReq.waiting_idle
            : cst === 'running'
              ? t.session.compactReq.running
              : cst === 'confirmed'
                ? t.session.compactReq.confirmed
                : cst === 'failed'
                  ? t.session.compactReq.failed(req.reason ?? '')
                  : cst === 'cancelled'
                    ? t.session.compactReq.cancelled(req.reason ?? '')
                    : cst === 'unknown'
                      ? t.session.compactReq.unknown(req.reason ?? '')
                      : ''
      if (compactLabel) {
        notices.push(
          <NoticeRow
            key="compact-req"
            tone={tone}
            icon={cst === 'failed' || cst === 'unknown' ? <TriangleAlert className="size-3.5" /> : <RefreshCw className={cx('size-3.5', (cst === 'running' || cst === 'confirmed') && 'animate-spin')} />}
            action={
              canCancelCompact ? (
                <button
                  type="button"
                  disabled={cancellingCompact}
                  onClick={() =>
                    void wrapCancelCompact(async () => {
                      if (await cancelSessionCompact(s.key)) toast.success(t.session.compactCancelled)
                    })
                  }
                  className="shrink-0 font-medium hover:underline disabled:opacity-50 max-sm:min-h-[44px] max-sm:px-2"
                  data-compact-cancel=""
                >
                  {t.session.compactCancel}
                </button>
              ) : undefined
            }
          >
            <span data-compact-status={cst}>{compactLabel}</span>
          </NoticeRow>,
        )
      }
    }
    if (stuck === 'context') {
      notices.push(
        <NoticeRow
          key="ctx-over"
          tone="danger"
          icon={<TriangleAlert className="size-3.5" />}
          action={
            <button type="button" onClick={() => endAndNew(s)} className="shrink-0 font-medium text-danger hover:underline">
              {t.session.endAndNew}
            </button>
          }
        >
          {t.session.stuck.contextLine(wan(s.context_tokens), wan(s.context_max), absTime(s.stuck_at, now))}
        </NoticeRow>,
      )
    } else if (stuck === 'idle') {
      notices.push(
        <NoticeRow key="stuck-idle" tone="wait" icon={<Hourglass className="size-3.5" />}>
          {stuckIdleLine(s, duration(s.state_since, now), absTime(s.stuck_at, now))}
        </NoticeRow>,
      )
    } else if (stuck === 'stalled') {
      notices.push(
        <NoticeRow key="stuck-stalled" tone="wait" icon={<Hourglass className="size-3.5" />}>
          {stalledLine(s, duration(stuckSince(s), now), stalledCodes(s))}
        </NoticeRow>,
      )
    } else if (stuck === 'silent') {
      const dur = duration(stuckSince(s), now)
      const tool = silentTool(s)
      notices.push(
        <NoticeRow key="stuck-silent" tone="wait" icon={<Hourglass className="size-3.5" />}>
          {(tool ? t.session.stuck.silentLineTool(dur, tool) : t.session.stuck.silentLine(dur, absTime(s.stuck_at, now))) + silentTail(s)}
        </NoticeRow>,
      )
    }
    if (ctx?.level === 'high' && stuck !== 'context') {
      const cmd = compactCommand(s)
      notices.push(
        <NoticeRow
          key="ctx-high"
          tone="danger"
          icon={<CtxRing c={ctx} />}
          action={
            <>
              <button
                type="button"
                onClick={async () => (await copyText(cmd)) && toast.success(t.session.compactCopied)}
                className="inline-flex h-7 items-center rounded-[7px] border border-danger/30 bg-surface/75 px-2.5 text-[12px] font-medium text-danger transition hover:bg-danger-soft"
              >
                {t.session.compactCopy}
              </button>
              <button
                type="button"
                onClick={() => endAndNew(s)}
                className="inline-flex h-7 items-center rounded-[7px] border border-danger/30 bg-surface/75 px-2.5 text-[12px] font-medium text-danger transition hover:bg-danger-soft"
              >
                {t.session.endAndNew}
              </button>
            </>
          }
        >
          <div className="font-medium text-fg">{t.session.compactLine(wan(ctx.used))}</div>
          {s.tool === 'agy' && (
            <div className="mt-0.5 text-[11.5px] text-fg-3" data-auto-compact-cap={s.supports_auto_compact ? 'on' : 'manual'}>
              {s.supports_auto_compact ? t.session.compactReq.supportedHint : t.session.compactReq.manualOnlyHint(s.auto_compact_reason ?? '')}
            </div>
          )}
        </NoticeRow>,
      )
    }
    if (s.idle_at && s.role === 'dev') {
      notices.push(
        <NoticeRow key="idle-dev" tone="wait" icon={<TimerOff className="size-3.5" />}>
          {t.session.idleLine}
        </NoticeRow>,
      )
    }
  }

  return (
    <div data-session-detail={s.key} className={cx('ws-scope flex min-h-0 flex-1 flex-col overflow-hidden bg-surface', className)}>
      {showHeader && (
        <header className="flex shrink-0 items-center gap-2 border-b border-line px-3 py-2.5 max-sm:gap-1 sm:px-4">
          {showBack && onClose && (
            <WsIconButton size="ctrl" variant="ghost" aria-label={t.common.back} onClick={onClose}>
              <ArrowLeft />
            </WsIconButton>
          )}
          <SessionProjectAvatar s={s} size="sm" ringSurface="canvas" />
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5">
              <h2 className="min-w-0 truncate font-display text-[16px] font-semibold text-fg">{sessionTitle(s)}</h2>
              {!(s.role && titleContainsRole(sessionTitle(s), t.role[s.role] ?? '')) && <RoleBadge s={s} />}
            </div>
            <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[12px] text-fg-3">
              <StatusDot state={st.dot} />
              <span className="font-medium text-fg-2">{st.label}</span>
              {cap?.mode === 'offline_queue' && s.state !== 'lost' && !s.offline_at && !s.stopped_at && (
                <span className="font-medium text-danger">{t.ws.deviceOffline}</span>
              )}
              {st.detail && <span className="truncate">{st.detail}</span>}
            </div>
          </div>
          <Tip content={t.menu.renameSession}>
            <WsIconButton
              size="ctrl"
              variant="ghost"
              aria-label={t.menu.renameSession}
              onClick={() => openSessionRename(s)}
            >
              <Pencil />
            </WsIconButton>
          </Tip>
          <Tip content={s.workspace_pinned ? t.menu.unpin : t.menu.pin}>
            <WsIconButton
              size="ctrl"
              variant={s.workspace_pinned ? 'active' : 'ghost'}
              loading={pinning}
              aria-label={s.workspace_pinned ? t.menu.unpin : t.menu.pin}
              aria-pressed={!!s.workspace_pinned}
              onClick={handlePin}
            >
              {s.workspace_pinned ? <PinOff /> : <Pin />}
            </WsIconButton>
          </Tip>
          {onClose && (
            <WsIconButton
              size="ctrl"
              variant="ghost"
              aria-label={t.common.close}
              onClick={onClose}
              className={cx(showBack && 'max-pc:hidden')}
            >
              <X />
            </WsIconButton>
          )}
        </header>
      )}

      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-3.5">
        {showEnterSession && (
          <div className="mb-3.5 flex items-center gap-2">
            <WsButton
              size="md"
              variant="primary"
              className="flex-1"
              icon={<MessageSquare />}
              onClick={handleEnterSession}
              data-detail-enter-session=""
            >
              {t.ws.detail.enterSession}
            </WsButton>
            <WsButton
              size="md"
              variant="soft"
              icon={<ArrowLeftRight />}
              onClick={() => navigate(teamCommsHref(teamScope, { session: s.key }))}
            >
              {t.ws.teamRecords}
            </WsButton>
          </div>
        )}

        {notices.length > 0 && <div className="mb-4 space-y-1.5">{notices}</div>}

        {activeRelay && (
          <div className="mb-4 space-y-1.5 rounded-[12px] border border-line bg-surface-2/60 p-3 text-[12.5px]">
            <div className="flex flex-wrap items-center gap-1.5">
              <HandoffIcon className="size-3.5 shrink-0 text-accent" />
              <span className="font-medium text-fg">
                {outRelay
                  ? outRelay.status === 'completed'
                    ? t.comms.relay.handedTo(successorTitle || t.comms.relay.waitingTarget)
                    : t.comms.relay.pendingTo(successorTitle || t.comms.relay.waitingTarget)
                  : t.comms.relay.takenFrom(activeRelay.from.title || activeRelay.from.key)}
              </span>
              <Badge tone={relayStatusTone[activeRelay.status] ?? 'neutral'} className="!h-5 !rounded-[4px]">{relayStatusLabel(activeRelay)}</Badge>
            </div>
            {successorKey && (
              <button
                type="button"
                onClick={() => openThread(successorKey, { projectId: s.project_id, fromDetail: !!showEnterSession })}
                className="text-[12.5px] font-medium text-accent hover:underline"
              >
                {t.ws.openSuccessor}
              </button>
            )}
            {outRelay && (outRelay.resume_cmd || outRelay.resume_full_cmd) && (
              <RelayResumeGuide resumeCmd={outRelay.resume_cmd} resumeFullCmd={outRelay.resume_full_cmd} keepWindowTip={outRelay.keep_window_tip} compact />
            )}
          </div>
        )}

        {/* 1. 当前工作与关联事项（高优先级置顶，减少冗余分隔线，U6） */}
        {(() => {
          const workingText = [s.note, sessionNow(s)].filter(Boolean).join(t.common.sep)
          const hasWork =
            !!workingText ||
            !!s.summary ||
            locked ||
            pendingDecisions.length > 0 ||
            activeReqs.length > 0 ||
            bgTasks.length > 0
          return (
            <section className="mb-4 space-y-2.5" data-detail-sec="work">
              <SectionTitle>{t.ws.detail.secWork}</SectionTitle>
              {workingText && (
                <p className="text-[13.5px] leading-relaxed font-medium text-fg">{workingText}</p>
              )}
              {s.summary && (
                <div className="rounded-[10px] border border-line/70 bg-sunken/55 px-3 py-2 text-[12.5px] leading-relaxed text-fg-2 dark:border-line-strong/45 dark:bg-surface-2/65">
                  <span className="mr-1.5 inline-block rounded-[4px] border border-line-strong/70 px-1 py-0.5 text-[10.5px] leading-none text-fg-3">
                    {t.turns.guess}
                  </span>
                  <Linkify text={s.summary} variant="plain" />
                </div>
              )}
              {locked && (
                <div className="inline-flex items-center gap-1.5 rounded-[8px] bg-accent-soft/75 px-2.5 py-1 text-[12px] font-medium text-accent tabular">
                  <Lock className="size-3.5 shrink-0" />
                  <span>{t.keepOnline.tagUntil(deadlineTime(s.keep_online_until, now))}</span>
                </div>
              )}
              {pendingDecisions.length > 0 && (
                <div className="space-y-1.5">
                  {pendingDecisions.map((d) => (
                    <div key={d.id} className="flex items-center gap-2 rounded-[10px] bg-reply-soft/80 px-3 py-2 text-[12.5px]">
                      <span className="font-mono font-semibold text-reply">{d.code}</span>
                      <span className="min-w-0 flex-1 truncate text-fg">{d.short_title || d.question}</span>
                      <button
                        type="button"
                        onClick={() => openAsk(`d:${d.code}`)}
                        className="inline-flex shrink-0 items-center font-medium text-reply hover:underline max-sm:min-h-[44px] max-sm:px-2 pointer-coarse:min-h-[44px] pointer-coarse:px-2"
                      >
                        {t.ws.detail.openApproval}
                      </button>
                    </div>
                  ))}
                </div>
              )}
              {activeReqs.length > 0 && (
                <div className="space-y-1.5">
                  {activeReqs.map((r) => (
                    <div key={r.id} className="flex items-center gap-1.5">
                      <span className="min-w-0 flex-1">
                        <RefChip code={r.code} title={r.title} status={r.status} label="title" className="max-w-full" />
                      </span>
                      <Tip content={t.turns.unlink(r.code)}>
                        <WsIconButton size="inline" variant="ghost" aria-label={t.turns.unlink(r.code)} onClick={() => void linkReq(r.code, s.key, true)}>
                          <Unlink />
                        </WsIconButton>
                      </Tip>
                    </div>
                  ))}
                </div>
              )}
              {bgTasks.length > 0 && (
                <div className="space-y-1 pt-0.5">
                  {bgTasks.map((tk) => (
                    <div key={tk.id} className="flex items-center gap-1.5 text-[12px] text-fg-2">
                      <span className="size-1.5 shrink-0 animate-pulse rounded-full bg-run" />
                      <span className="shrink-0 text-fg-3">{t.ws.bgActivity}</span>
                      <span className="min-w-0 flex-1 truncate">{tk.label || tk.kind}</span>
                      <span className="shrink-0 text-fg-3 tabular">{shortDuration(tk.started_at, now)}</span>
                    </div>
                  ))}
                </div>
              )}
              {!hasWork && <p className="text-[12.5px] text-fg-3">{t.ws.detail.noReq}</p>}
            </section>
          )
        })()}

        {/* 2. 消息可达性与上下文余量（合并重复文案、明确空态、卡片式成组替代密集分隔线，U6） */}
        <div className="mb-4 space-y-2.5">
          {cap && (() => {
            const extraReason = dedupeCapReason(cap.label, cap.reason, st.label)
            return (
              <section
                data-detail-sec="delivery"
                className="rounded-[10px] border border-line/80 bg-surface-2/55 p-3 dark:border-line-strong/45 dark:bg-surface-2/60"
              >
                <SectionTitle className="mb-2">{t.ws.detail.secDelivery}</SectionTitle>
                <div className="space-y-1.5 text-[13px]">
                  <div className="flex items-center gap-2">
                    <span
                      className={cx(
                        'size-2 shrink-0 rounded-full',
                        cap.mode === 'readonly'
                          ? 'bg-idle'
                          : cap.can_wake_now
                            ? 'bg-run'
                            : cap.mode === 'offline_queue'
                              ? 'bg-danger'
                              : 'bg-wait',
                      )}
                    />
                    <span className="font-medium text-fg">{cap.label}</span>
                  </div>
                  {extraReason && (
                    <p data-detail-cap-reason="" className="text-[12.5px] leading-relaxed text-fg-2">
                      {extraReason}
                    </p>
                  )}
                  {cap.can_send && (
                    <div className="text-[12px] leading-relaxed text-fg-3">
                      {cap.queue_mutable ? t.ws.detail.queueMutableYes : cap.queue_readonly_reason || t.ws.detail.queueMutableNo}
                    </div>
                  )}
                </div>
              </section>
            )
          })()}

          <section
            data-detail-sec="context"
            className="rounded-[10px] border border-line/80 bg-surface-2/55 p-3 dark:border-line-strong/45 dark:bg-surface-2/60"
          >
            <div className="mb-2 flex items-center justify-between gap-2">
              <SectionTitle>{t.ws.detail.secContext}</SectionTitle>
              {s.turns > 0 && <span className="text-[12px] text-fg-3 tabular">{t.session.turns(s.turns)}</span>}
            </div>
            <div className="flex items-center gap-2.5 text-[13px]">
              {ctx ? (
                <>
                  <CtxRing c={ctx} />
                  <span className="font-medium text-fg tabular">{ctx.label}</span>
                </>
              ) : s.context_tokens > 0 && s.context_max <= 0 ? (
                <span className="text-fg-2 tabular">
                  {wan(s.context_tokens)} <span className="text-[12px] text-fg-3">{t.ws.detail.unknownMax}</span>
                </span>
              ) : (
                <span data-detail-no-context="" className="text-[12.5px] text-fg-3">
                  {t.ws.detail.noContext}
                </span>
              )}
            </div>
            <ActivityBars activity={s.activity} />
            {s.tool === 'agy' && s.state !== 'ended' && (
              <div
                className="mt-2 text-[12px] leading-relaxed text-fg-3"
                data-detail-auto-compact={s.supports_auto_compact ? 'on' : 'manual'}
              >
                {s.supports_auto_compact ? t.session.compactReq.supportedHint : t.session.compactReq.manualOnlyHint(s.auto_compact_reason ?? '')}
              </div>
            )}
          </section>
        </div>

        {/* 3. 常用操作（分层：主要动作 vs 次要动作，不与停止/结束等生命周期动作混排，U6） */}
        <section className="mb-4" data-detail-sec="actions">
          <SectionTitle className="mb-2">{t.ws.detail.secActions}</SectionTitle>
          <div className="flex flex-wrap items-center gap-2">
            <WsButton size="md" variant="secondary" icon={<ListChecks />} onClick={() => openNewReq(`s:${s.key}`)}>
              {t.turns.giveNew}
            </WsButton>
            {!showEnterSession && (
              <WsButton size="md" variant="ghost" icon={<ArrowLeftRight />} onClick={() => navigate(teamCommsHref(teamScope, { session: s.key }))}>
                {t.ws.detail.teamLog}
              </WsButton>
            )}
            {canKeepOnline(s) && !locked && (
              <WsButton
                size="md"
                variant="ghost"
                icon={<Lock />}
                onClick={async () => {
                  const h = KEEP_ONLINE_PRESETS[0] ?? 2
                  const res = await keepOnline(s.key, { minutes: h * 60 })
                  if (res?.keep_online_until) {
                    const at = deadlineTime(res.keep_online_until, Date.now())
                    toast.success(res.next_turn ? t.keepOnline.lockedNextTurn(at) : t.keepOnline.locked(at))
                  }
                }}
              >
                {t.keepOnline.action}
              </WsButton>
            )}
            {locked && (
              <WsButton
                size="md"
                variant="soft"
                icon={<LockOpen />}
                onClick={async () => {
                  if (await keepOnline(s.key, { clear: true })) toast.success(t.keepOnline.cleared)
                }}
              >
                {t.keepOnline.clear}
              </WsButton>
            )}
          </div>
        </section>

        {/* 4. 停止、交接与结束（清晰隔离危险/状态变更动作并写明后果，U6） */}
        {(canCancel || canHandoff(s) || canStop(s) || canShowKill(s) || s.state !== 'ended') && (
          <section
            data-detail-sec="danger"
            className="mb-4 rounded-[10px] border border-line/85 bg-sunken/40 p-3 dark:border-line-strong/45 dark:bg-surface-2/40"
          >
            <SectionTitle className="mb-2">{t.ws.detail.secDanger}</SectionTitle>
            <div className="divide-y divide-line/60">
              {canCancel && (
                <div className="flex items-start justify-between gap-3 py-2 first:pt-0 last:pb-0">
                  <span className="min-w-0 flex-1 text-[12px] leading-relaxed text-fg-2">{t.session.cancelTurnHint}</span>
                  <WsButton size="compact" variant="secondary" loading={cancelling} icon={<Square className="!size-3 fill-current" />} onClick={handleCancelTurn}>
                    {t.ws.stopTurn}
                  </WsButton>
                </div>
              )}
              {canHandoff(s) && (
                <div className="flex items-start justify-between gap-3 py-2 first:pt-0 last:pb-0">
                  <span className="min-w-0 flex-1 text-[12px] leading-relaxed text-fg-2">{t.menu.handoffHint}</span>
                  <WsButton size="compact" variant="secondary" icon={<HandoffIcon className="size-3.5" />} onClick={() => void requestHandoff(s)}>
                    {t.handoff.action}
                  </WsButton>
                </div>
              )}
              {canStop(s) && (
                <div className="flex items-start justify-between gap-3 py-2 first:pt-0 last:pb-0">
                  <span className="min-w-0 flex-1 text-[12px] leading-relaxed text-fg-2">{t.ws.detail.stopConsequence}</span>
                  <WsButton size="compact" variant="secondary" icon={<StopIcon className="size-3.5" />} onClick={() => void stopSession(s, sessionTitle(s))}>
                    {t.stop.action}
                  </WsButton>
                </div>
              )}
              {s.state !== 'ended' && (
                <div className="flex items-start justify-between gap-3 py-2 first:pt-0 last:pb-0">
                  <span className="min-w-0 flex-1 text-[12px] leading-relaxed text-fg-3">
                    {s.done_at ? t.menu.markDoneHint : busy ? t.menu.markStoppedHint : t.menu.markDoneHint}
                  </span>
                  <WsButton
                    size="compact"
                    variant="secondary"
                    icon={s.done_at ? <ArchiveRestore className="size-3.5" /> : <Archive className="size-3.5" />}
                    onClick={async () => {
                      if (s.done_at) {
                        await markDone(s.key, false)
                      } else if (await markDone(s.key, true)) {
                        toast.success(t.menu.markedDone)
                      }
                    }}
                  >
                    {s.done_at ? t.menu.undoDone : busy ? t.menu.markStopped : t.menu.markDone}
                  </WsButton>
                </div>
              )}
              {canShowKill(s) && (
                <div className="flex items-start justify-between gap-3 py-2 first:pt-0 last:pb-0">
                  <span className="min-w-0 flex-1 text-[12px] leading-relaxed text-fg-3">{killReason || t.ws.detail.killConsequence}</span>
                  <WsButton
                    size="compact"
                    variant="danger"
                    disabled={!!killReason}
                    icon={<KillIcon className="size-3.5" />}
                    onClick={() => !killReason && killSession(s)}
                  >
                    {t.kill.action}
                  </WsButton>
                </div>
              )}
            </div>
          </section>
        )}

        {/* 5. 运行环境与低频诊断（默认折叠为单行摘要，展开看设备/启动方式/模型/目录/恢复命令，U6） */}
        <section className="border-t border-line/80 pt-3" data-detail-sec="diagnostics">
          <button
            type="button"
            onClick={() => setDiagOpen((v) => !v)}
            aria-expanded={diagOpen}
            data-detail-diag-toggle=""
            className="flex w-full items-start gap-1.5 py-1 text-left transition-colors hover:text-fg max-sm:min-h-[44px]"
          >
            {diagOpen ? <ChevronDown className="mt-0.5 size-3.5 shrink-0 text-fg-3" /> : <ChevronRight className="mt-0.5 size-3.5 shrink-0 text-fg-3" />}
            <span className="min-w-0 flex-1">
              <span className="block text-[12.5px] font-medium text-fg-2">
                {diagOpen ? t.ws.detail.hideDiagnostics : t.ws.detail.showDiagnostics}
              </span>
              {!diagOpen && (
                <span className="mt-0.5 block truncate text-[11.5px] text-fg-3">
                  {[s.project_name, s.device_name, toolLine, s.model && modelShort(s.model)].filter(Boolean).join(t.common.sep)}
                </span>
              )}
            </span>
          </button>
          {diagOpen && (
            <div className="mt-2 space-y-3">
              <dl className="divide-y divide-line/60">
                <KV label={t.nav.projects}>
                  {s.project_id ? <ProjectMark projectId={s.project_id} projectName={s.project_name} /> : <Blank />}
                </KV>
                {sessionHandle(s) && <KV label={t.ws.detail.handle} mono>{sessionHandle(s)}</KV>}
                <KV label={t.session.device}>{s.device_name}</KV>
                <KV label={t.ws.detail.launchMode}>{toolLine}</KV>
                <KV label={t.session.model} mono>
                  {s.model ? modelShort(s.model) : ''}
                </KV>
                <KV label={t.session.cwd} mono>
                  <span title={s.cwd}>{shortPath(s.cwd, 52)}</span>
                </KV>
                <KV label={t.session.branch} mono>
                  {s.branch ? `${s.branch}${s.dirty ? ` ±${s.dirty}` : ''}` : ''}
                </KV>
                <KV label={t.session.permMode}>{t.permMode[s.permission_mode] || s.permission_mode}</KV>
                <KV label={t.session.startedAt}>{`${absTime(s.started_at)}（${duration(s.started_at, now)}）`}</KV>
                <KV label={t.session.sessionId} mono>
                  <span className="flex items-center gap-1.5">
                    <span className="min-w-0 flex-1 truncate">{s.session_id}</span>
                    <WsIconButton
                      size="inline"
                      variant="ghost"
                      aria-label={t.common.copy}
                      onClick={async () => (await copyText(s.session_id)) && toast.success(t.common.copied)}
                    >
                      <Copy />
                    </WsIconButton>
                  </span>
                </KV>
              </dl>
              {s.tool !== 'dsh' && (
                <div className="rounded-lg bg-sunken/70 p-2.5 text-[12px]">
                  <div className="mb-1 flex items-center justify-between gap-2 text-fg-3">
                    <span className="inline-flex items-center gap-1">
                      <Terminal className="size-3.5" />
                      {t.menu.copyResume}
                    </span>
                    <button
                      type="button"
                      onClick={async () => (await copyText(resumeCommand(s))) && toast.success(t.common.copied)}
                      className="font-medium text-accent hover:underline"
                    >
                      {t.ws.detail.copyCmd}
                    </button>
                  </div>
                  <code className="block overflow-x-auto font-mono text-[11.5px] text-fg">{resumeCommand(s)}</code>
                  {resumeNeedsLogin(s) && <div className="mt-1 text-[11.5px] text-fg-3">{t.menu.resumeLoginHint}</div>}
                </div>
              )}
              {handoffs.length > 0 && (
                <div className="space-y-2">
                  <div className="text-[11.5px] font-semibold text-fg-3">{t.turns.handoffs}</div>
                  {handoffs.slice(0, 3).map((h) => (
                    <HandoffCard key={h.id} h={h} me={s.key} />
                  ))}
                </div>
              )}
              {s.project_id && (
                <div className="pt-1 text-[12px] text-fg-3">
                  <button
                    type="button"
                    onClick={() => navigate(scopedPath({ kind: 'project', id: s.project_id ?? '' }))}
                    className="text-accent hover:underline"
                  >
                    {s.project_name}
                  </button>
                </div>
              )}
            </div>
          )}
        </section>
      </div>
    </div>
  )
}
