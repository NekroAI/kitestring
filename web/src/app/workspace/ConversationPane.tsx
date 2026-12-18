import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Popover } from 'radix-ui'
import {
  ArrowDown,
  ArrowLeft,
  ArrowRightLeft,
  Ban,
  Check,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  ChevronUp,
  CircleAlert,
  Clock,
  Copy,
  FileText,
  GitBranch,
  HelpCircle,
  Inbox,
  Layers,
  ListChecks,
  Loader2,
  MessageSquare,
  MoreHorizontal,
  PanelRight,
  Pencil,
  Quote,
  RefreshCw,
  RotateCcw,
  Search,
  ShieldAlert,
  Trash2,
  TriangleAlert,
  Undo2,
  WifiOff,
  Wrench,
  X,
} from 'lucide-react'
import { toast } from 'sonner'
import type { Schemas, Session } from '../../api/client'
import { useDecisions, useSessionDetail, useSessionTurns } from '../../api/queries'
import { t } from '../../i18n'
import { modelShort } from '../../lib/model'
import { findPendingToolPerm } from '../../lib/toolPerm'
import { mergePages, promptKey, replyKey, toolLine } from '../../lib/turns'
import { countVisibleTurnEntries, resolveTurnMessages, type ResolvedTurnMessage } from '../../lib/liveTurns'
import { absTime, copyText, cx, shortDuration, useDesktop, useNow } from '../../lib/util'
import {
  baseSessionName,
  buildTurnProcessEntries,
  classifyTurn,
  computeUserGroupMap,
  effectiveInteractionTime,
  formatRealTurnDuration,
  isDeviceOfflineCap,
  makeClientRequestId,
  readThreadScroll,
  reconcileOptimisticSends,
  resolveDeliveryVisual,
  sanitizeClientQuote,
  saveThreadScroll,
  titleContainsRole,
  turnMatchesSearch,
  type DeliveryIconKind,
  type OptimisticSend,
  type QuoteRef,
  type Turn,
  type TurnItem,
  type UserGroupMeta,
  type UserGroupPos,
  type UserGroupSegment,
  type WebDelivery,
} from '../../lib/workspace'
import { Thumbs } from '../../ui/attach'
import { ErrorState, Input, Skeleton, Tip } from '../../ui/base'
import { Md } from '../../ui/markdown'
import { displayState, RoleBadge, StatusDot } from '../../ui/marks'
import { Menu, useConfirm, type MenuItem } from '../../ui/overlay'
import { DecGlyph, Linkify, PlainRefLink, RefChip } from '../../ui/refmark'
import { useActions, useBusy } from '../actions'
import { CtxRing, ctxLoad } from '../assign'
import { type CommsRelay } from '../CommsDrawer'
import { type Handoff } from '../compact'
import { useSessionMenu } from '../menus'
import { useOpenAsk, useOpenThread, useParamPage } from '../nav'
import { sessionStateLine } from '../SessionDetail'
import { hm, ItemNode } from '../sessionTurns'
import { WorkspaceComposer } from './WorkspaceComposer'
import { WsButton, WsIconButton, WsToolBox } from './wsControls'

// 统一会话工作区对话阅读区（R-905 §2 / §4 / §5 / §9.1–9.3）：
// - 严格绑定当前 sessionKey：切换 A→B→A 绝不在 B 标题下闪现 A 的内容；
// - 正式答复全文直接排版在阅读面上（.ws-prose），无 360px 截断、无圆角套卡；
// - 内部动态与工具调用合为单一整行可点过程条，展开后按实际时间稳定混排，待审批/待答复/受阻/交接绝不折叠；
// - 锚点恢复误差 <= 4px，向上翻看历史来新消息时显示计数与一键回到底部；
// - 排队网页消息支持原子编辑与撤回、超时状态查询（绝不盲目重发）、已读游标仅在页面可见且主动打开读到底时推进。

type RunTask = Schemas['RunTask']

const oneLine = (s: string) => {
  const line = s.trim().split('\n')[0] ?? ''
  return line.length > 180 ? `${line.slice(0, 180)}…` : line
}

function useCopyFlash() {
  const [copied, setCopied] = useState(false)
  const timerRef = useRef<number | null>(null)
  useEffect(() => () => { if (timerRef.current !== null) window.clearTimeout(timerRef.current) }, [])
  const copy = useCallback(async (text: string) => {
    if (!(await copyText(text))) return
    setCopied(true)
    if (timerRef.current !== null) window.clearTimeout(timerRef.current)
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null
      setCopied(false)
    }, 1500)
  }, [])
  return [copied, copy] as const
}

// 触屏长按手势：仅在手指静止 >= 480ms 且未选中任何文字时打开更多菜单，绝不干扰拖动选字与滚动（R-905 §10）
function useTouchLongPress(onTrigger: () => void, enabled: boolean) {
  const timerRef = useRef<number | null>(null)
  const originRef = useRef<{ x: number; y: number } | null>(null)
  const clear = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current)
      timerRef.current = null
    }
    originRef.current = null
  }, [])
  useEffect(() => clear, [clear])
  if (!enabled) return {}
  return {
    onTouchStart: (e: React.TouchEvent) => {
      if (e.touches.length !== 1) return
      const pt = e.touches[0]
      originRef.current = { x: pt.clientX, y: pt.clientY }
      clear()
      originRef.current = { x: pt.clientX, y: pt.clientY }
      timerRef.current = window.setTimeout(() => {
        timerRef.current = null
        if (typeof window !== 'undefined' && window.getSelection()?.toString().trim()) return
        onTrigger()
      }, 480)
    },
    onTouchMove: (e: React.TouchEvent) => {
      if (!originRef.current || e.touches.length !== 1) {
        clear()
        return
      }
      const pt = e.touches[0]
      if (Math.hypot(pt.clientX - originRef.current.x, pt.clientY - originRef.current.y) > 8) {
        clear()
      }
    },
    onTouchEnd: clear,
    onTouchCancel: clear,
  }
}

function DeliveryIconGlyph({ icon, tone, stageKey }: { icon: DeliveryIconKind; tone: 'muted' | 'wait' | 'run' | 'danger'; stageKey: string }) {
  const toneCls =
    tone === 'danger'
      ? 'text-danger'
      : tone === 'wait'
        ? 'text-wait'
        : tone === 'run'
          ? 'text-run'
          : 'text-fg-3'
  const animKey = `${icon}:${stageKey}`
  switch (icon) {
    case 'spinner':
      return <Loader2 key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-send-spin', toneCls)} />
    case 'clock':
      return <Clock key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-state-enter', toneCls)} />
    case 'check':
      return <Check key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-state-enter', toneCls)} />
    case 'double_check':
    case 'terminal':
      return <CheckCheck key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-state-enter', toneCls)} />
    case 'unknown':
      return <HelpCircle key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-state-enter', toneCls)} />
    case 'failed':
      return <CircleAlert key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-state-enter', toneCls)} />
    case 'expired':
      return <TriangleAlert key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-state-enter', toneCls)} />
    case 'cancelled':
      return <Ban key={animKey} aria-hidden className={cx('size-3.5 shrink-0 ws-state-enter', toneCls)} />
  }
}

type PopoverQuickAction = {
  label: string
  icon: ReactNode
  onSelect: () => void
  danger?: boolean
  disabled?: boolean
}

function DeliveryStatusPopover({
  at,
  web,
  delivery,
  optimisticState,
  optimisticError,
  mutable,
  open,
  onOpenChange,
  compact,
  quickActions,
}: {
  at: string
  web?: boolean
  delivery?: WebDelivery
  optimisticState?: OptimisticSend['state']
  optimisticError?: string
  mutable?: boolean
  open: boolean
  onOpenChange: (o: boolean) => void
  compact?: boolean
  quickActions?: PopoverQuickAction[]
}) {
  const vis = resolveDeliveryVisual(delivery, optimisticState, web)
  const [cmdCopied, copyCmd] = useCopyFlash()
  const closeOnBlurRef = useRef(false)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const contentRef = useRef<HTMLDivElement>(null)

  const statusLabel =
    delivery?.status === 'offline' && vis.stageKey === 'saved'
      ? t.ws.offlineSavedStage
      : (t.ws.stage[vis.stageKey] ?? t.ws.stage.replied)
  const sourceLabel = web ? t.turns.fromWeb : t.turns.fromTerminal
  const abs = (() => {
    const ms = Date.parse(at)
    if (!Number.isFinite(ms)) return absTime(at)
    const d = new Date(ms)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
  })()
  const reasonText =
    optimisticState === 'unknown'
      ? t.ws.timeoutHint
      : optimisticState === 'failed'
        ? (optimisticError || t.ws.stage.failed)
        : (delivery?.reason || '')
  const recoveryText = delivery?.command
    ? t.ws.takeoverHint
    : mutable
      ? t.ws.mutableHint
      : delivery?.readonly_reason && delivery.status !== 'delivered' && delivery.status !== 'closed'
        ? delivery.readonly_reason
        : ''

  const ariaSummary = [hm(at), statusLabel, sourceLabel, abs, reasonText, recoveryText].filter(Boolean).join(' · ')

  return (
    <Popover.Root
      open={open}
      onOpenChange={(next) => {
        if (!next) closeOnBlurRef.current = false
        onOpenChange(next)
      }}
    >
      <Popover.Trigger asChild>
        {compact ? (
          <button
            ref={triggerRef}
            type="button"
            data-ws-status-btn="compact"
            data-delivery-icon={vis.icon}
            data-delivery-stage={vis.stageKey}
            aria-label={ariaSummary}
            title={ariaSummary}
            className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-hover hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
          >
            <Clock aria-hidden className="size-3.5" />
          </button>
        ) : (
          <button
            ref={triggerRef}
            type="button"
            data-ws-status-btn=""
            data-delivery-icon={vis.icon}
            data-delivery-stage={vis.stageKey}
            aria-label={ariaSummary}
            title={ariaSummary}
            onFocus={(e) => {
              // 键盘聚焦直接展示状态详情弹层但不抢焦点，按下 Tab 可平滑移走（R-905 §10）
              if (e.currentTarget.matches(':focus-visible') && !open) {
                closeOnBlurRef.current = true
                onOpenChange(true)
              }
            }}
            onBlur={(e) => {
              if (!closeOnBlurRef.current) return
              const next = e.relatedTarget as Node | null
              if (next && contentRef.current?.contains(next)) return
              closeOnBlurRef.current = false
              onOpenChange(false)
            }}
            className="group/st inline-flex h-6 items-center justify-end bg-transparent p-0 text-[12px] leading-4 text-fg-3 outline-none max-sm:h-auto max-sm:min-h-[44px] max-sm:min-w-[44px] max-sm:items-start max-sm:pt-1 pointer-coarse:h-auto pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px] pointer-coarse:items-start pointer-coarse:pt-1"
          >
            <span
              data-ws-face=""
              className="inline-flex h-6 items-center gap-1 rounded-[6px] px-1 transition-colors duration-100 group-hover/st:bg-hover/80 group-hover/st:text-fg-2 group-focus-visible/st:ring-2 group-focus-visible/st:ring-(--ring) max-sm:h-5 pointer-coarse:h-5"
            >
              <span className="tabular">{hm(at)}</span>
              <DeliveryIconGlyph icon={vis.icon} tone={vis.tone} stageKey={vis.stageKey} />
            </span>
          </button>
        )}
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          ref={contentRef}
          side="top"
          align="end"
          sideOffset={6}
          collisionPadding={10}
          onOpenAutoFocus={(e) => {
            if (closeOnBlurRef.current) e.preventDefault()
          }}
          onPointerDownOutside={() => {
            closeOnBlurRef.current = false
          }}
          data-ws-status-popover=""
          className="z-50 w-[min(320px,calc(100vw-24px))] rounded-[12px] border border-line-strong bg-surface p-3 text-[12.5px] leading-relaxed text-fg shadow-lg outline-none"
        >
          <div className="mb-2 flex items-center gap-1.5 border-b border-line/70 pb-1.5 text-[12px] font-semibold text-fg">
            <DeliveryIconGlyph icon={vis.icon} tone={vis.tone} stageKey={vis.stageKey} />
            <span>{statusLabel}</span>
          </div>
          <dl className="space-y-1.5 text-[12px]">
            <div className="grid grid-cols-[56px_minmax(0,1fr)] gap-2">
              <dt className="text-fg-3">{t.ws.timeField}</dt>
              <dd className="text-fg tabular">{abs}</dd>
            </div>
            <div className="grid grid-cols-[56px_minmax(0,1fr)] gap-2">
              <dt className="text-fg-3">{t.ws.sourceField}</dt>
              <dd className="text-fg">{sourceLabel}</dd>
            </div>
            {reasonText && (
              <div className="grid grid-cols-[56px_minmax(0,1fr)] gap-2">
                <dt className="text-fg-3">{t.ws.reasonField}</dt>
                <dd data-ws-status-reason="" className="break-words text-fg-2">
                  {reasonText}
                </dd>
              </div>
            )}
            {recoveryText && (
              <div className="grid grid-cols-[56px_minmax(0,1fr)] gap-2">
                <dt className="text-fg-3">{t.ws.recoveryField}</dt>
                <dd className="space-y-1.5 break-words text-fg-2">
                  <span>{recoveryText}</span>
                  {delivery?.command && (
                    <div className="flex items-center gap-1.5 rounded-[8px] border border-line bg-surface-2 px-2 py-1 text-[11.5px]">
                      <code className="min-w-0 flex-1 truncate font-mono text-fg">{delivery.command}</code>
                      <button
                        type="button"
                        onClick={() => void copyCmd(delivery.command!)}
                        className="shrink-0 font-medium text-accent hover:underline"
                      >
                        {cmdCopied ? t.ws.copiedShort : t.turns.copy}
                      </button>
                    </div>
                  )}
                </dd>
              </div>
            )}
          </dl>
          {quickActions && quickActions.length > 0 && (
            <div className="mt-2.5 flex flex-wrap items-center gap-1.5 border-t border-line/70 pt-2">
              {quickActions.map((act, idx) => (
                <button
                  key={idx}
                  type="button"
                  disabled={act.disabled}
                  onClick={() => {
                    onOpenChange(false)
                    act.onSelect()
                  }}
                  className={cx(
                    'inline-flex h-8 items-center gap-1 rounded-[8px] border border-line px-2 text-[12px] font-medium transition hover:bg-hover disabled:opacity-45 max-sm:min-h-[36px]',
                    act.danger ? 'text-danger hover:border-danger/40 hover:bg-danger-soft/70' : 'text-fg-2 hover:text-fg',
                  )}
                >
                  {act.icon}
                  <span>{act.label}</span>
                </button>
              ))}
            </div>
          )}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}

// ProgressMessageRow：公开进展（commentary）轻量单行摘要，多行或较长时可按需展开全文（R-909，保留 R-905 单行摘要与轻量交互）
function ProgressMessageRow({ msg, highlight }: { msg: ResolvedTurnMessage; highlight?: boolean }) {
  const [open, setOpen] = useState(false)
  const summary = oneLine(msg.text)
  const expandable = msg.text.includes('\n') || msg.text.trim().length > 100
  return (
    <div
      data-entry={msg.entryId}
      data-ws-msg="commentary"
      className={cx(
        'text-[12.5px] leading-5 text-[var(--ws-fg-quiet)]',
        highlight && '-mx-1.5 rounded-[8px] bg-lit/45 px-1.5 py-0.5 ring-1 ring-accent/50',
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        {expandable ? (
          <button
            type="button"
            data-ws-progress-toggle=""
            aria-expanded={open}
            aria-label={open ? t.ws.foldProgress : t.ws.expandProgress}
            onClick={() => setOpen((v) => !v)}
            className="flex min-h-[24px] min-w-0 flex-1 items-center gap-1.5 rounded-[6px] py-0.5 pr-1 text-left transition-colors duration-100 hover:bg-hover/60 hover:text-fg-2 focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[36px]"
          >
            <ChevronRight aria-hidden className={cx('size-3.5 shrink-0 transition-transform duration-150', open && 'rotate-90')} />
            <span className="min-w-0 flex-1 truncate">{summary}</span>
          </button>
        ) : (
          <div className="flex min-w-0 flex-1 items-center gap-1.5 py-0.5">
            <span aria-hidden className="ml-1 size-1.5 shrink-0 rounded-full bg-fg-3/60" />
            <span className="min-w-0 flex-1 truncate">{summary}</span>
          </div>
        )}
        {msg.at && (
          <Tip content={absTime(msg.at)}>
            <span className="shrink-0 font-mono text-[11.5px] tabular">{hm(msg.at)}</span>
          </Tip>
        )}
      </div>
      {open && expandable && (
        <div className="mt-1 ml-5 border-l border-line pl-3 text-[13px] leading-relaxed text-fg-2">
          <Md text={msg.text} className="ws-prose" richCode refVariant="plain" />
        </div>
      )}
    </div>
  )
}

// AssistantReplyBlock：单条正式答复全文块（支持同轮多条正式答复与无 Stop 实时展示，R-909）
function AssistantReplyBlock({
  turnId,
  msg,
  who,
  desktop,
  locateId,
  showBriefNote,
  onQuote,
}: {
  turnId: string
  msg: ResolvedTurnMessage
  who: string
  desktop: boolean
  locateId: string | null
  showBriefNote: boolean
  onQuote: (q: QuoteRef) => void
}) {
  const [replyCopied, copyReply] = useCopyFlash()
  const [replyMenuOpen, setReplyMenuOpen] = useState(false)
  const replyLongPress = useTouchLongPress(() => setReplyMenuOpen(true), !desktop && !!msg.text)
  return (
    <div
      data-entry={msg.entryId}
      data-ws-msg="assistant"
      {...replyLongPress}
      className={cx(
        'group/reply space-y-2',
        locateId === msg.entryId && 'rounded-[12px] ring-2 ring-accent/50 ring-offset-4 ring-offset-bg',
      )}
    >
      <div className="flex items-center justify-between gap-2 text-[12.5px] text-fg-3">
        <span className="font-semibold text-fg-2">{who}</span>
        <div className="relative flex items-center gap-1">
          <div
            data-ws-reply-actions=""
            className="pointer-events-none absolute top-1/2 right-full hidden -translate-y-1/2 items-center gap-0.5 pr-1.5 opacity-0 transition-opacity duration-120 group-focus-within/reply:pointer-events-auto group-focus-within/reply:opacity-100 group-hover/reply:pointer-events-auto group-hover/reply:opacity-100 sm:flex pointer-coarse:hidden"
          >
            <Tip content={replyCopied ? t.ws.copiedShort : t.ws.copyBody}>
              <button
                type="button"
                aria-label={replyCopied ? t.ws.copiedShort : t.ws.copyBody}
                data-copy-reply={turnId}
                onClick={() => void copyReply(msg.text)}
                className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-hover hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
              >
                {replyCopied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
              </button>
            </Tip>
            <Tip content={t.ws.quoteAction}>
              <button
                type="button"
                aria-label={t.ws.quoteAction}
                data-quote-reply={turnId}
                onClick={() => onQuote({ id: msg.entryId, role: 'assistant', preview: msg.text })}
                className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-hover hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
              >
                <Quote className="size-3.5" />
              </button>
            </Tip>
          </div>
          {msg.at && (
            <Tip content={absTime(msg.at)}>
              <span className="tabular max-sm:hidden pointer-coarse:hidden">{hm(msg.at)}</span>
            </Tip>
          )}
          <div className="hidden max-sm:inline-flex pointer-coarse:inline-flex">
            <Menu
              open={replyMenuOpen}
              onOpenChange={setReplyMenuOpen}
              align="end"
              width="min-w-[168px]"
              trigger={
                <button
                  type="button"
                  aria-label={msg.at ? `${hm(msg.at)}${t.common.sep}${t.ws.moreActions}` : t.ws.moreActions}
                  data-ws-reply-more={turnId}
                  className="inline-flex min-h-[44px] min-w-[44px] items-center justify-end rounded-[6px] px-1 text-[12px] text-fg-3 transition hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
                >
                  {msg.at ? <span className="tabular">{hm(msg.at)}</span> : <MoreHorizontal className="size-4" />}
                </button>
              }
              items={[
                {
                  label: replyCopied ? t.ws.copiedShort : t.ws.copyBody,
                  icon: replyCopied ? <Check className="size-4 text-run" /> : <Copy className="size-4" />,
                  onSelect: () => void copyReply(msg.text),
                },
                {
                  label: t.ws.quoteAction,
                  icon: <Quote className="size-4" />,
                  onSelect: () => onQuote({ id: msg.entryId, role: 'assistant', preview: msg.text }),
                },
              ]}
            />
          </div>
        </div>
      </div>
      <Md text={msg.text} className="ws-prose" richCode refVariant="plain" />
      {showBriefNote && (
        <p className="text-[12px] text-fg-3">{t.turns.briefReply}</p>
      )}
    </div>
  )
}

const TIMELINE_TRUNCATE_LEN = 96

function TimelineRowFrame({
  icon,
  at,
  entryAttr,
  kind,
  highlight,
  children,
}: {
  icon: ReactNode
  at?: string
  entryAttr?: string
  kind: 'tool' | 'inbox' | 'action'
  highlight?: boolean
  children: ReactNode
}) {
  return (
    <div
      data-entry={entryAttr}
      data-ws-process-item={kind}
      data-ws-process-at={at ?? ''}
      className={cx(
        'grid grid-cols-[18px_minmax(0,1fr)_auto] items-start gap-x-2.5 py-0.5 text-[12px] leading-[18px] text-[var(--ws-fg-quiet)]',
        highlight && '-mx-1.5 rounded-[6px] bg-lit/50 px-1.5 ring-1 ring-accent/50',
      )}
    >
      <span className="relative z-[1] mt-[1px] flex size-[18px] items-center justify-center bg-bg text-[var(--ws-fg-quiet)]">
        {icon}
      </span>
      <div className="min-w-0 break-words">{children}</div>
      {at ? (
        <Tip content={absTime(at)}>
          <span className="shrink-0 font-mono text-[11.5px] text-[var(--ws-fg-quiet)] tabular">{hm(at)}</span>
        </Tip>
      ) : (
        <span />
      )}
    </div>
  )
}

function TimelineToolRow({ call }: { call: Schemas['ToolCall'] }) {
  const [expanded, setExpanded] = useState(false)
  const rawBrief = (call.brief || '').trim()
  const isLong = rawBrief.length > TIMELINE_TRUNCATE_LEN || rawBrief.includes('\n')
  return (
    <TimelineRowFrame icon={<Wrench aria-hidden className="size-3.5" />} at={call.at} kind="tool">
      <div className={cx('flex min-w-0 items-baseline gap-2', expanded && 'flex-wrap')}>
        <span className={cx('shrink-0 font-medium', call.sub ? 'text-[var(--ws-fg-quiet)]' : 'text-fg-2')}>{call.name}</span>
        <span
          className={cx(
            'min-w-0 font-mono text-[12px] text-[var(--ws-fg-quiet)]',
            expanded ? 'w-full whitespace-pre-wrap break-all' : 'flex-1 truncate',
          )}
          title={!expanded ? rawBrief : undefined}
        >
          {rawBrief || t.turns.noBrief}
        </span>
        {isLong && (
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="shrink-0 text-[11.5px] font-medium text-accent hover:underline"
          >
            {expanded ? t.turns.fold : t.turns.expand}
          </button>
        )}
      </div>
    </TimelineRowFrame>
  )
}

function TimelineInboxRow({ x, at, highlight }: { x: TurnItem; at?: string; highlight?: boolean }) {
  const [expanded, setExpanded] = useState(false)
  const role = x.peer_role && x.peer_role !== 'user' && t.role[x.peer_role] ? t.role[x.peer_role] : ''
  const sender = x.peer_role === 'user' ? t.turns.user : role || x.peer || t.turns.kite
  const displayAt = at ?? x.delivered_at ?? x.at
  const refCode = x.via === 'decision' ? x.dec : x.req
  const rawText = (x.text ?? '').trim()
  const isLong = rawText.length > TIMELINE_TRUNCATE_LEN || rawText.includes('\n')
  const shownText = expanded ? rawText : oneLine(rawText)
  const showRefPrefix = !!refCode && !shownText.includes(refCode)
  return (
    <TimelineRowFrame
      icon={<Inbox aria-hidden className="size-3.5 text-accent" />}
      at={displayAt}
      entryAttr={x.id}
      kind="inbox"
      highlight={highlight}
    >
      <div className={cx('min-w-0', !expanded && 'line-clamp-2')}>
        <span className="mr-1.5 font-medium text-fg-2">{sender}</span>
        {showRefPrefix && (
          <span className="mr-1.5">
            <PlainRefLink code={refCode} />
          </span>
        )}
        {shownText && (
          <span className={expanded ? 'whitespace-pre-wrap' : undefined}>
            <Linkify text={shownText} variant="plain" />
          </span>
        )}
        {isLong && (
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="ml-1.5 font-medium text-accent hover:underline"
          >
            {expanded ? t.turns.fold : t.turns.expand}
          </button>
        )}
      </div>
    </TimelineRowFrame>
  )
}

function TimelineActionRow({
  x,
  at,
  models,
  now,
  highlight,
}: {
  x: TurnItem
  at?: string
  models: Record<string, string>
  now: number
  highlight?: boolean
}) {
  const [expanded, setExpanded] = useState(false)
  const rawText = (x.text ?? '').trim()
  const isLong = rawText.length > TIMELINE_TRUNCATE_LEN || rawText.includes('\n')
  const shownText = expanded ? rawText : oneLine(rawText)
  const peerLabel = x.peer_role === 'user' ? t.turns.user : (x.peer_role && t.role[x.peer_role]) || x.peer || t.turns.kite

  const { icon, summary } = (() => {
    switch (x.kind) {
      case 'status': {
        const fromL = x.from ? (t.reqStatus[x.from] ?? x.from) : ''
        const toL = x.to ? (t.reqStatus[x.to] ?? x.to) : ''
        const verb = x.via === 'link' ? t.turns.startReq : x.to === 'review' ? t.turns.review : t.turns.status
        return {
          icon: <ArrowRightLeft aria-hidden className="size-3.5" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{verb}</span>
              {x.req && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {x.from !== x.to && toL && <span>{fromL ? `${fromL} → ${toL}` : toL}</span>}
            </>
          ),
        }
      }
      case 'evidence':
        return {
          icon: <ListChecks aria-hidden className="size-3.5 text-reply" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.evidence}</span>
              {x.req && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {x.note === 'voided' && <span className="mr-1">{t.turns.voided}</span>}
              {shownText && <Linkify text={shownText} variant="plain" />}
            </>
          ),
        }
      case 'raise':
        return {
          icon: <DecGlyph open={x.dec_status === 'pending'} className="size-3.5" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.raise}</span>
              {x.dec && <span className="mr-1"><PlainRefLink code={x.dec} /></span>}
              {x.req && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {x.note && <span>{t.turns.withdrawn}</span>}
            </>
          ),
        }
      case 'tell_out':
        return {
          icon: <MessageSquare aria-hidden className="size-3.5" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{x.agent ? t.turns.subTellTo(peerLabel) : t.turns.tellTo(peerLabel)}</span>
              {x.req && !shownText.includes(x.req) && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {shownText && <Linkify text={shownText} variant="plain" />}
            </>
          ),
        }
      case 'comment':
        return {
          icon: <MessageSquare aria-hidden className="size-3.5" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.comment}</span>
              {x.req && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {shownText && <Linkify text={shownText} variant="plain" />}
            </>
          ),
        }
      case 'edit':
        return {
          icon: <FileText aria-hidden className="size-3.5" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.edit}</span>
              {x.req && <PlainRefLink code={x.req} />}
            </>
          ),
        }
      case 'release':
        return {
          icon: <FileText aria-hidden className="size-3.5" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.release}</span>
              {x.req && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {shownText && <Linkify text={shownText} variant="plain" />}
            </>
          ),
        }
      case 'agent': {
        const m = x.model || (x.agent ? models?.[x.agent] : '')
        const dur = x.ended_at ? shortDuration(x.at, Date.parse(x.ended_at)) : `${t.turns.agentRunning} ${shortDuration(x.at, now)}`
        return {
          icon: <GitBranch aria-hidden className="size-3.5 text-accent" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.agent}</span>
              <span className="mr-1">{x.text || x.note || t.session.taskUnnamed}</span>
              <span className="opacity-80">{[m && modelShort(m), dur].filter(Boolean).join(t.common.sep)}</span>
            </>
          ),
        }
      }
      case 'brief':
        return {
          icon: <FileText aria-hidden className="size-3.5" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.brief}</span>
              {shownText && <span>{shownText}</span>}
            </>
          ),
        }
      case 'compact':
        return {
          icon: <Layers aria-hidden className="size-3.5" />,
          summary: <span>{t.turns.compact}</span>,
        }
      default:
        return {
          icon: <FileText aria-hidden className="size-3.5" />,
          summary: (
            <>
              {x.req && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {x.dec && <span className="mr-1"><PlainRefLink code={x.dec} /></span>}
              {shownText && <Linkify text={shownText} variant="plain" />}
            </>
          ),
        }
    }
  })()

  return (
    <TimelineRowFrame icon={icon} at={at ?? x.at} entryAttr={x.id} kind="action" highlight={highlight}>
      <div className={cx('min-w-0', !expanded && 'line-clamp-2')}>
        {summary}
        {isLong && (
          <button
            type="button"
            onClick={() => setExpanded((v) => !v)}
            className="ml-1.5 font-medium text-accent hover:underline"
          >
            {expanded ? t.turns.fold : t.turns.expand}
          </button>
        )}
      </div>
    </TimelineRowFrame>
  )
}

function UserBubble({
  entryId,
  text,
  web,
  at,
  files,
  quote,
  delivery,
  optimisticState,
  optimisticError,
  highlight,
  groupPos = 'single',
  showMeta = true,
  tightTop = false,
  onQuote,
  onEdit,
  onWithdraw,
  withdrawing,
  actionableRow,
}: {
  entryId: string
  text: string
  web?: boolean
  at: string
  files?: Schemas['FileRef'][] | null
  quote?: QuoteRef | null
  delivery?: WebDelivery
  optimisticState?: OptimisticSend['state']
  optimisticError?: string
  highlight?: boolean
  groupPos?: UserGroupPos
  showMeta?: boolean
  tightTop?: boolean
  onQuote?: () => void
  onEdit?: () => void
  onWithdraw?: () => void
  withdrawing?: boolean
  actionableRow?: ReactNode
}) {
  const [copied, doCopy] = useCopyFlash()
  const [cmdCopied, doCopyCmd] = useCopyFlash()
  const [statusOpen, setStatusOpen] = useState(false)
  const [touchMenuOpen, setTouchMenuOpen] = useState(false)
  const desktop = useDesktop()

  const mutable = !!onEdit || !!onWithdraw
  const hasDesktopActions = !!text || !!onQuote || mutable || !showMeta
  const longPressHandlers = useTouchLongPress(() => setTouchMenuOpen(true), !desktop)

  const quickActions: PopoverQuickAction[] = []
  if (text) {
    quickActions.push({
      label: copied ? t.ws.copiedShort : t.common.copy,
      icon: copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />,
      onSelect: () => void doCopy(text),
    })
  }
  if (onQuote && text) {
    quickActions.push({
      label: t.ws.quoteAction,
      icon: <Quote className="size-3.5" />,
      onSelect: onQuote,
    })
  }
  if (onEdit) {
    quickActions.push({
      label: t.ws.editQueued,
      icon: <Pencil className="size-3.5" />,
      onSelect: onEdit,
    })
  }
  if (onWithdraw) {
    quickActions.push({
      label: t.ws.withdrawQueued,
      icon: <Undo2 className="size-3.5" />,
      danger: true,
      disabled: withdrawing,
      onSelect: onWithdraw,
    })
  }

  const touchItems: MenuItem[] = quickActions.map((act) => ({
    label: act.label,
    icon: act.icon,
    danger: act.danger,
    disabled: act.disabled,
    onSelect: act.onSelect,
  }))
  if (touchItems.length) touchItems.push({ type: 'separator' })
  touchItems.push({
    label: t.ws.viewStatusDetail,
    icon: <Clock className="size-4" />,
    onSelect: () => setStatusOpen(true),
  })

  // 仅在需要用户采取行动时额外显示短文案与动作（失败、未知、超时或需新会话接任命令，R-905 §10）
  const extraActionRow =
    actionableRow ??
    (delivery?.command ? (
      <div
        data-ws-actionable="takeover"
        className="flex max-w-full flex-wrap items-center justify-end gap-1.5 rounded-[8px] border border-line bg-surface-2 px-2.5 py-1 text-[12px] text-fg-2"
      >
        <span>{t.ws.takeoverHint}</span>
        <code className="max-w-[200px] truncate font-mono text-fg">{delivery.command}</code>
        <button
          type="button"
          onClick={() => void doCopyCmd(delivery.command!)}
          className="shrink-0 font-medium text-accent hover:underline max-sm:min-h-[44px] max-sm:px-2"
        >
          {cmdCopied ? t.ws.copiedShort : t.turns.copy}
        </button>
      </div>
    ) : delivery?.stage === 'failed' ? (
      <div
        data-ws-actionable="failed"
        className="flex items-center justify-end gap-1.5 rounded-[8px] bg-danger-soft/80 px-2.5 py-1 text-[12px] text-danger"
      >
        <CircleAlert className="size-3.5 shrink-0" />
        <span>{delivery.reason || t.ws.stage.failed}</span>
      </div>
    ) : delivery?.stage === 'expired' ? (
      <div
        data-ws-actionable="expired"
        className="flex items-center justify-end gap-1.5 rounded-[8px] bg-wait-soft/80 px-2.5 py-1 text-[12px] text-wait"
      >
        <TriangleAlert className="size-3.5 shrink-0" />
        <span>{t.ws.expiredShort}</span>
      </div>
    ) : null)

  const desktopActionButtons = (
    <>
      {text && (
        <Tip content={copied ? t.ws.copiedShort : t.common.copy}>
          <button
            type="button"
            aria-label={copied ? t.ws.copiedShort : t.common.copy}
            onClick={() => void doCopy(text)}
            className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-hover hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
          >
            {copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
          </button>
        </Tip>
      )}
      {onQuote && text && (
        <Tip content={t.ws.quoteAction}>
          <button
            type="button"
            aria-label={t.ws.quoteAction}
            onClick={onQuote}
            className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-hover hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
          >
            <Quote className="size-3.5" />
          </button>
        </Tip>
      )}
      {onEdit && (
        <Tip content={t.ws.editQueued}>
          <button
            type="button"
            aria-label={t.ws.editQueued}
            data-queued-edit={entryId}
            onClick={onEdit}
            className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-hover hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
          >
            <Pencil className="size-3.5" />
          </button>
        </Tip>
      )}
      {onWithdraw && (
        <Tip content={t.ws.withdrawQueued}>
          <button
            type="button"
            aria-label={t.ws.withdrawQueued}
            data-queued-withdraw={entryId}
            disabled={withdrawing}
            onClick={onWithdraw}
            className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-danger-soft/70 hover:text-danger focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none disabled:opacity-50"
          >
            <Undo2 className="size-3.5" />
          </button>
        </Tip>
      )}
    </>
  )

  return (
    <div
      data-entry={entryId}
      data-ws-msg="user"
      data-ws-group-pos={groupPos}
      className={cx(
        'group/msg flex flex-col items-end',
        showMeta ? 'gap-1 max-sm:gap-0 pointer-coarse:gap-0' : 'gap-0',
        tightTop && 'mt-1',
        highlight && 'rounded-[12px] ring-2 ring-accent/50 ring-offset-4 ring-offset-bg',
      )}
    >
      <div className="relative flex max-w-[75%] items-center justify-end max-sm:max-w-[88%]">
        {/* 连续消息非末条：单条精确时间与行内操作悬浮/聚焦在气泡左侧，绝不占位（R-905 §11.2） */}
        {!showMeta && hasDesktopActions && (
          <div
            data-ws-msg-actions=""
            className="pointer-events-none absolute top-1/2 right-full hidden -translate-y-1/2 items-center gap-0.5 pr-1.5 opacity-0 transition-opacity duration-120 group-focus-within/msg:pointer-events-auto group-focus-within/msg:opacity-100 group-hover/msg:pointer-events-auto group-hover/msg:opacity-100 sm:flex pointer-coarse:hidden"
          >
            {desktopActionButtons}
            <DeliveryStatusPopover
              at={at}
              web={web}
              delivery={delivery}
              optimisticState={optimisticState}
              optimisticError={optimisticError}
              mutable={mutable}
              open={statusOpen}
              onOpenChange={setStatusOpen}
              compact
              quickActions={quickActions}
            />
          </div>
        )}

        <div
          data-ws-bubble=""
          {...longPressHandlers}
          onClick={(e) => {
            if (desktop) return
            const target = e.target as HTMLElement | null
            if (target?.closest('a,button,[role="link"],img')) return
            if (typeof window !== 'undefined' && window.getSelection()?.toString().trim()) return
            setTouchMenuOpen(true)
          }}
          className={cx(
            'w-fit max-w-full rounded-[12px] bg-accent-soft/85 px-3 py-2 text-[15px] leading-[1.68] break-words text-fg',
            delivery?.status === 'closed' && 'opacity-60 line-through decoration-fg-3/60',
          )}
        >
          {quote?.preview && (
            <div className="mb-1.5 border-l-2 border-accent/55 pl-2.5 text-[12.5px] leading-relaxed text-fg-2">
              <div className="text-[11px] font-medium text-fg-3">{t.ws.quoteLabel}</div>
              <div className="line-clamp-3">{quote.preview}</div>
            </div>
          )}
          {text && (
            <div className="whitespace-pre-wrap">
              <Linkify text={text} variant="plain" />
            </div>
          )}
          {files && files.length > 0 && (
            <div className="mt-1.5">
              <Thumbs files={files} size="sm" />
            </div>
          )}
        </div>

        {/* 移动端操作菜单：减少常驻省略号，点击或长按气泡即开，键盘/读屏仍可聚焦触发（R-905 §11.2） */}
        <div className="hidden max-sm:block pointer-coarse:block">
          <Menu
            open={touchMenuOpen}
            onOpenChange={setTouchMenuOpen}
            align="end"
            width="min-w-[184px]"
            trigger={
              <button
                type="button"
                aria-label={`${t.ws.moreActions} · ${hm(at)}`}
                data-ws-msg-more={entryId}
                className="sr-only focus:not-sr-only focus:ml-1 focus:inline-flex focus:size-8 focus:items-center focus:justify-center focus:rounded-[8px] focus:bg-surface focus:text-fg focus:ring-2 focus:ring-(--ring) focus:outline-none"
              >
                <MoreHorizontal className="size-4" />
              </button>
            }
            items={touchItems}
          />
        </div>
      </div>

      {/* 组尾消息时间与状态（气泡与时间视觉间隔约 4px）；桌面悬浮/聚焦操作绝对定位在左侧绝不偏移（R-905 §10 / §11.2） */}
      {showMeta && (
        <div data-ws-msg-meta="" className="relative flex items-center justify-end gap-0.5 text-[12px] leading-4 text-fg-3">
          {hasDesktopActions && (
            <div
              data-ws-msg-actions=""
              className="pointer-events-none absolute top-1/2 right-full hidden -translate-y-1/2 items-center gap-0.5 pr-1.5 opacity-0 transition-opacity duration-120 group-focus-within/msg:pointer-events-auto group-focus-within/msg:opacity-100 group-hover/msg:pointer-events-auto group-hover/msg:opacity-100 sm:flex pointer-coarse:hidden"
            >
              {desktopActionButtons}
            </div>
          )}

          <DeliveryStatusPopover
            at={at}
            web={web}
            delivery={delivery}
            optimisticState={optimisticState}
            optimisticError={optimisticError}
            mutable={mutable}
            open={statusOpen}
            onOpenChange={setStatusOpen}
            quickActions={quickActions}
          />
        </div>
      )}

      {/* 移动端查看连续组非末条单条精确时间的隐藏挂载状态弹层 */}
      {!showMeta && !desktop && statusOpen && (
        <div className="flex justify-end">
          <DeliveryStatusPopover
            at={at}
            web={web}
            delivery={delivery}
            optimisticState={optimisticState}
            optimisticError={optimisticError}
            mutable={mutable}
            open={statusOpen}
            onOpenChange={setStatusOpen}
            quickActions={quickActions}
          />
        </div>
      )}

      {extraActionRow}
    </div>
  )
}

function QueuedMessageItem({
  sessionKey,
  item,
  onQuote,
  onAfterMutate,
}: {
  sessionKey: string
  item: TurnItem
  onQuote: (q: QuoteRef) => void
  onAfterMutate: () => void
}) {
  const { editQueuedMessage, withdrawQueuedMessage } = useActions()
  const confirm = useConfirm()
  const [editing, setEditing] = useState(false)
  const [draftText, setDraftText] = useState(item.text ?? '')
  const [saving, wrapSave] = useBusy()
  const [withdrawing, wrapWithdraw] = useBusy()

  const dl = item.delivery
  const mutable = !!dl?.mutable && dl.status !== 'closed' && dl.status !== 'delivered'
  const version = dl?.version ?? item.version ?? 1

  const startEdit = () => {
    setDraftText(item.text ?? '')
    setEditing(true)
  }

  const saveEdit = () =>
    void wrapSave(async () => {
      const next = draftText.trim()
      if (!next && !(item.files?.length)) return
      const res = await editQueuedMessage(sessionKey, item.id, {
        comment: next,
        expected_version: version,
        client_request_id: makeClientRequestId(),
      })
      if (res) {
        setEditing(false)
        onAfterMutate()
      }
    })

  const doWithdraw = async () => {
    const ok = await confirm({
      title: t.ws.withdrawConfirmTitle,
      description: t.ws.withdrawConfirmDesc,
      confirmText: t.ws.withdrawQueued,
      danger: true,
    })
    if (!ok) return
    await wrapWithdraw(async () => {
      const res = await withdrawQueuedMessage(sessionKey, item.id, {
        expected_version: version,
        client_request_id: makeClientRequestId(),
      })
      if (res) {
        onAfterMutate()
      }
    })
  }

  if (editing) {
    return (
      <div data-entry={item.id} data-queued-editing={item.id} className="ml-auto w-full max-w-[75%] rounded-[12px] border border-accent/60 bg-surface p-3 max-sm:max-w-[92%]">
        <textarea
          value={draftText}
          onChange={(e) => setDraftText(e.target.value)}
          rows={3}
          className="w-full resize-y rounded-[8px] border border-line bg-bg/40 px-3 py-2 text-[14.5px] leading-relaxed text-fg focus:border-accent focus:outline-none"
        />
        <div className="mt-2 flex items-center justify-end gap-2">
          <WsButton size="md" variant="ghost" onClick={() => setEditing(false)}>
            {t.ws.editCancel}
          </WsButton>
          <WsButton size="md" variant="primary" loading={saving} disabled={!draftText.trim()} onClick={saveEdit}>
            {t.ws.editSave}
          </WsButton>
        </div>
      </div>
    )
  }

  return (
    <UserBubble
      entryId={item.id}
      text={item.text ?? ''}
      web
      at={item.at}
      files={item.files}
      quote={item.quote}
      delivery={dl}
      onQuote={() => onQuote({ id: item.id, role: 'user', preview: item.text ?? '' })}
      onEdit={mutable ? startEdit : undefined}
      onWithdraw={mutable ? () => void doWithdraw() : undefined}
      withdrawing={withdrawing}
    />
  )
}

function OptimisticRow({
  entry,
  onCheckStatus,
  onRetry,
  onDiscard,
}: {
  entry: OptimisticSend
  onCheckStatus: (e: OptimisticSend) => Promise<void>
  onRetry: (e: OptimisticSend) => Promise<void>
  onDiscard: (clientRequestId: string) => void
}) {
  const [checking, setChecking] = useState(false)
  const actionableRow =
    entry.state === 'unknown' ? (
      <div
        data-ws-actionable="unknown"
        className="flex flex-wrap items-center justify-end gap-2 rounded-[8px] bg-wait-soft/80 px-2.5 py-1.5 text-[12px] text-wait"
      >
        <span>{t.ws.timeoutHint}</span>
        <WsButton
          size="md"
          variant="soft"
          loading={checking}
          icon={<RefreshCw className="!size-3.5" />}
          onClick={async () => {
            setChecking(true)
            try {
              await onCheckStatus(entry)
            } finally {
              setChecking(false)
            }
          }}
        >
          {t.ws.checkStatus}
        </WsButton>
        <button
          type="button"
          onClick={() => onDiscard(entry.clientRequestId)}
          className="text-fg-3 hover:text-fg max-sm:min-h-[44px] max-sm:px-2"
        >
          {t.ws.discardFailed}
        </button>
      </div>
    ) : entry.state === 'failed' ? (
      <div
        data-ws-actionable="failed"
        className="flex flex-wrap items-center justify-end gap-2 rounded-[8px] bg-danger-soft/80 px-2.5 py-1.5 text-[12px] text-danger"
      >
        <span>{entry.error || t.ws.stage.failed}</span>
        <WsButton
          size="md"
          variant="soft"
          icon={<RotateCcw className="!size-3.5" />}
          onClick={() => void onRetry(entry)}
        >
          {t.ws.retrySend}
        </WsButton>
        <button
          type="button"
          aria-label={t.ws.discardFailed}
          onClick={() => onDiscard(entry.clientRequestId)}
          className="inline-flex items-center gap-0.5 text-fg-3 hover:text-fg max-sm:min-h-[44px] max-sm:px-2"
        >
          <Trash2 className="size-3.5" />
          {t.ws.discardFailed}
        </button>
      </div>
    ) : null

  return (
    <UserBubble
      entryId={`opt:${entry.clientRequestId}`}
      text={entry.text}
      web
      at={entry.at}
      files={entry.files}
      quote={entry.quote}
      optimisticState={entry.state}
      optimisticError={entry.error}
      actionableRow={actionableRow}
    />
  )
}

function PendingDecisionCard({
  entryId,
  decCode,
  question,
  onOpen,
}: {
  entryId: string
  decCode: string
  question: string
  onOpen: () => void
}) {
  return (
    <div
      data-entry={entryId}
      data-ws-pending-decision={decCode}
      className="flex flex-col gap-2.5 rounded-[12px] border border-reply/30 bg-reply-soft/70 px-3.5 py-3 sm:flex-row sm:items-center sm:gap-3"
    >
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex items-center gap-1.5 text-[12px]">
          <DecGlyph open className="size-3.5 shrink-0 text-reply" />
          <span className="font-semibold text-reply">{t.turns.pendingMark}</span>
          <span className="font-mono text-fg-3">{decCode}</span>
        </div>
        <div className="line-clamp-3 text-[14px] leading-snug font-medium break-words text-fg">
          {question}
        </div>
      </div>
      <WsButton
        size="md"
        variant="primary"
        onClick={onOpen}
        className="shrink-0 self-end max-sm:w-full sm:self-center"
      >
        {t.ws.detail.openApproval}
      </WsButton>
    </div>
  )
}

const TIMELINE_INITIAL = 12
const TIMELINE_STEP = 20

function WorkspaceTurn({
  x,
  who,
  last,
  busy,
  hasLiveStrip,
  models,
  now,
  briefNote,
  searchQuery,
  locateId,
  decisionsByCode,
  userGroupMap,
  tightTop,
  onQuote,
  onOpenAsk,
  onBeforeProcessToggle,
}: {
  x: Turn
  who: string
  last: boolean
  busy: boolean
  hasLiveStrip: boolean
  models: Record<string, string>
  now: number
  briefNote: boolean
  searchQuery: string
  locateId: string | null
  decisionsByCode: ReadonlyMap<string, string>
  userGroupMap: ReadonlyMap<string, UserGroupMeta>
  tightTop?: boolean
  onQuote: (q: QuoteRef) => void
  onOpenAsk: (askKey: string) => void
  onBeforeProcessToggle?: (turnId: string, nextOpen: boolean) => void
}) {
  const desktop = useDesktop()
  const c = useMemo(() => classifyTurn(x), [x])
  const searchHit = useMemo(() => (searchQuery ? turnMatchesSearch(x, searchQuery) : null), [x, searchQuery])
  const locateInProcess = !!locateId && (c.internalInbox.some((i) => i.id === locateId) || c.internalActions.some((i) => i.id === locateId))

  const [processOpen, setProcessOpen] = useState(false)
  const [timelineLimit, setTimelineLimit] = useState(TIMELINE_INITIAL)
  const showProcess = processOpen || !!searchHit?.inInternal || !!searchHit?.inTools || locateInProcess
  const processEntries = useMemo(() => (showProcess ? buildTurnProcessEntries(x, c) : []), [showProcess, x, c])

  // 搜索或定位命中深层条目时自动扩展分段，绝不遗漏任何记录（R-905 §11.2）
  const effectiveTimelineLimit = useMemo(() => {
    if (!showProcess || processEntries.length <= timelineLimit) return timelineLimit
    let need = timelineLimit
    if (locateId) {
      const idx = processEntries.findIndex((e) => e.kind !== 'tool' && e.item.id === locateId)
      if (idx >= need) need = idx + 1
    }
    const kw = searchQuery.trim().toLowerCase()
    if (kw) {
      for (let i = processEntries.length - 1; i >= need; i--) {
        const e = processEntries[i]
        const hit =
          e.kind === 'tool'
            ? (e.tool.name || '').toLowerCase().includes(kw) || (e.tool.brief || '').toLowerCase().includes(kw)
            : (e.item.text || '').toLowerCase().includes(kw) ||
              (e.item.req || '').toLowerCase().includes(kw) ||
              (e.item.dec || '').toLowerCase().includes(kw) ||
              (e.item.peer || '').toLowerCase().includes(kw)
        if (hit) {
          need = i + 1
          break
        }
      }
    }
    return need
  }, [showProcess, processEntries, timelineLimit, locateId, searchQuery])

  const visibleProcessEntries = useMemo(
    () => processEntries.slice(0, effectiveTimelineLimit),
    [processEntries, effectiveTimelineLimit],
  )
  const remainingProcessCount = Math.max(0, processEntries.length - visibleProcessEntries.length)

  const notes = x.notes ?? []
  const resolvedMessages = useMemo(() => resolveTurnMessages(x), [x])
  const after = x.after ?? []
  const running = !x.standalone && last && !x.end && busy
  const toolNames = toolLine(x.tools?.names ?? null)
  const realDuration = useMemo(() => (x.end ? formatRealTurnDuration(x.start, x.end) : ''), [x.start, x.end])
  const processAriaLabel = [
    c.toolCount > 0 ? t.ws.toolsGroup(c.toolCount) : '',
    c.internalTotal > 0 ? t.ws.internalGroup(c.internalTotal) : '',
    realDuration,
  ]
    .filter(Boolean)
    .join(t.common.sep)
  const processPanelId = `ws-process-panel-${x.id}`

  const empty =
    !x.source &&
    c.webInputs.length === 0 &&
    c.internalTotal === 0 &&
    c.urgentItems.length === 0 &&
    c.toolCount === 0 &&
    resolvedMessages.length === 0 &&
    notes.length === 0 &&
    after.length === 0 &&
    (x.after_tools?.n ?? 0) === 0
  if (empty) return null

  const hasTerminalPrompt = x.source === 'terminal' && !!x.prompt
  const hasUserInputs = hasTerminalPrompt || c.webInputs.length > 0

  return (
    <article
      data-ws-turn={x.id}
      className={cx(
        'space-y-3',
        tightTop ? 'mt-1' : 'mt-6 first:mt-0',
        searchHit?.matched && '-mx-2 rounded-[12px] bg-lit/35 p-2',
      )}
    >
      {/* 1. 用户输入（终端 / 网页）：连续同源消息收紧间距并按组只在末尾显示普通时间（R-905 §11.2） */}
      {hasUserInputs && (
        <div className="flex flex-col">
          {hasTerminalPrompt && (() => {
            const eid = promptKey(x)
            const gm = userGroupMap.get(eid)
            return (
              <UserBubble
                entryId={eid}
                text={x.prompt ?? ''}
                at={x.start}
                highlight={locateId === eid}
                groupPos={gm?.pos ?? 'single'}
                showMeta={gm?.showMeta ?? true}
                tightTop={false}
                onQuote={() => onQuote({ id: eid, role: 'user', preview: x.prompt ?? '' })}
              />
            )
          })()}
          {c.webInputs.map((m, mIdx) => {
            const gm = userGroupMap.get(m.id)
            const firstInTurn = !hasTerminalPrompt && mIdx === 0
            return (
              <div key={m.id} className={cx(!firstInTurn && (gm?.tightTop ? 'mt-1' : 'mt-3'))}>
                <UserBubble
                  entryId={m.id}
                  text={m.text ?? ''}
                  web
                  at={x.standalone ? m.at : (m.delivered_at ?? m.at)}
                  files={m.files}
                  quote={m.quote}
                  delivery={m.delivery}
                  highlight={locateId === m.id}
                  groupPos={gm?.pos ?? 'single'}
                  showMeta={gm?.showMeta ?? true}
                  tightTop={false}
                  onQuote={() => onQuote({ id: m.id, role: 'user', preview: m.text ?? '' })}
                />
              </div>
            )
          })}
        </div>
      )}

      {/* 2. 托管会话本轮进行中对网页消息的即时回应 */}
      {notes.map((n, i) => (
        <div key={`n-${i}`} data-entry={n.to || `${replyKey(x)}:n${i}`} className="group/reply space-y-1.5">
          <div className="flex items-center justify-between gap-2 text-[12.5px] text-fg-3">
            <span className="font-semibold text-fg-2">{who}</span>
            <span className="tabular">{hm(n.at)}</span>
          </div>
          <Md text={n.text} className="ws-prose" richCode refVariant="plain" />
        </div>
      ))}

      {/* 3. 单一整合过程条 + 展开无外卡细竖线时间线（R-905 §10 / §11.2） */}
      {(c.internalTotal > 0 || c.toolCount > 0) && (
        <div className="space-y-1" data-ws-process={x.id}>
          <Tip content={processAriaLabel}>
            <button
              type="button"
              data-ws-process-bar=""
              data-ws-fold="process"
              aria-label={processAriaLabel}
              aria-expanded={showProcess}
              aria-controls={processPanelId}
              onClick={() => {
                onBeforeProcessToggle?.(x.id, !showProcess)
                setProcessOpen((v) => !v)
              }}
              className="flex min-h-[28px] w-full flex-nowrap items-center gap-x-3 rounded-[6px] py-1 pr-2 pl-0.5 text-left text-[12px] leading-4 whitespace-nowrap text-[var(--ws-fg-quiet)] transition-colors duration-100 hover:bg-hover/70 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[44px] max-sm:gap-x-2.5 pointer-coarse:min-h-[44px]"
            >
              <ChevronRight
                data-ws-process-chevron=""
                aria-hidden
                className={cx('size-3.5 shrink-0 transition-transform duration-150', showProcess && 'rotate-90')}
              />
              {c.toolCount > 0 && (
                <span data-ws-process-count="tools" className="inline-flex shrink-0 items-center gap-1">
                  <Wrench aria-hidden className="size-3.5 shrink-0" />
                  <span className="font-mono font-medium tabular">{c.toolCount}</span>
                </span>
              )}
              {c.internalTotal > 0 && (
                <span data-ws-process-count="internal" className="inline-flex shrink-0 items-center gap-1">
                  <RefreshCw aria-hidden className="size-3.5 shrink-0" />
                  <span className="font-mono font-medium tabular">{c.internalTotal}</span>
                </span>
              )}
              {realDuration && (
                <span
                  data-ws-turn-duration=""
                  className="inline-flex shrink-0 items-center gap-1 font-mono tabular"
                >
                  <Clock aria-hidden className="size-3.5 shrink-0" />
                  <span>{realDuration}</span>
                </span>
              )}
            </button>
          </Tip>

          {showProcess && (
            <div
              id={processPanelId}
              data-ws-fold-panel="process"
              data-ws-process-timeline=""
              className="relative pl-0.5 pt-1 pb-0.5"
            >
              {visibleProcessEntries.length > 0 ? (
                <>
                  <div className="relative space-y-1 before:pointer-events-none before:absolute before:top-2.5 before:bottom-2.5 before:left-[8.5px] before:w-px before:bg-line-strong/75">
                    {visibleProcessEntries.map((entry) => {
                      if (entry.kind === 'tool') {
                        return <TimelineToolRow key={entry.id} call={entry.tool} />
                      }
                      if (entry.kind === 'inbox') {
                        return (
                          <TimelineInboxRow
                            key={entry.id}
                            x={entry.item}
                            at={entry.at}
                            highlight={locateId === entry.item.id}
                          />
                        )
                      }
                      return (
                        <TimelineActionRow
                          key={entry.id}
                          x={entry.item}
                          at={entry.at}
                          models={models}
                          now={now}
                          highlight={locateId === entry.item.id}
                        />
                      )
                    })}
                  </div>
                  {remainingProcessCount > 0 && (
                    <div className="flex flex-wrap items-center gap-3 pt-1.5 pl-[28px] text-[12px]">
                      <button
                        type="button"
                        data-ws-timeline-more=""
                        onClick={() => {
                          onBeforeProcessToggle?.(x.id, true)
                          setTimelineLimit((n) => n + TIMELINE_STEP)
                        }}
                        className="inline-flex items-center gap-1 font-medium text-accent hover:underline focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
                      >
                        <span>{t.ws.timelineMore}</span>
                        <span className="font-normal text-[var(--ws-fg-quiet)]">{`（${t.ws.timelineRemaining(remainingProcessCount)}）`}</span>
                      </button>
                      <button
                        type="button"
                        data-ws-timeline-all=""
                        onClick={() => {
                          onBeforeProcessToggle?.(x.id, true)
                          setTimelineLimit(processEntries.length)
                        }}
                        className="text-[var(--ws-fg-quiet)] hover:text-fg hover:underline focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
                      >
                        {t.ws.timelineShowAll}
                      </button>
                    </div>
                  )}
                </>
              ) : (
                <div className="py-0.5 pl-[28px] text-[12px] text-[var(--ws-fg-quiet)]">
                  {toolNames.join(t.common.sep) || processAriaLabel}
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {/* 4. 审批、待答复决策、受阻与交接等绝不折叠的关键条目 */}
      {c.urgentItems.length > 0 && (
        <div className="space-y-1.5" data-ws-urgent={x.id}>
          {c.urgentItems.map((it) => {
            if (it.kind === 'raise' && it.dec && it.dec_status === 'pending' && !it.note) {
              const question = decisionsByCode.get(it.dec) || it.dec_title || it.text || it.dec
              return (
                <PendingDecisionCard
                  key={it.id}
                  entryId={it.id}
                  decCode={it.dec}
                  question={question}
                  onOpen={() => onOpenAsk(`d:${it.dec}`)}
                />
              )
            }
            return (
              <div key={it.id} data-entry={it.id} className="rounded-[8px] border border-line/70 bg-surface-2/50 px-3 py-1.5">
                <ItemNode x={it} models={models} now={now} />
              </div>
            )
          })}
        </div>
      )}

      {/* 5. Agent 公开进展与正式回复（支持同轮多条正式答复与无 Stop 实时展示，R-909） */}
      {resolvedMessages.length > 0 && (
        <div className="space-y-3" data-ws-messages={x.id}>
          {resolvedMessages.map((m) =>
            m.phase === 'commentary' ? (
              <ProgressMessageRow key={m.key} msg={m} highlight={locateId === m.entryId} />
            ) : (
              <AssistantReplyBlock
                key={m.key}
                turnId={x.id}
                msg={m}
                who={who}
                desktop={desktop}
                locateId={locateId}
                showBriefNote={!!briefNote && !!m.briefNote}
                onQuote={onQuote}
              />
            ),
          )}
        </div>
      )}
      {running && !hasLiveStrip ? (
        <div className="flex items-center gap-2 py-1 text-[13px] text-run">
          <span className="ks-live-dot size-1.5 rounded-full bg-run" />
          <span>{t.turns.running}</span>
        </div>
      ) : resolvedMessages.length === 0 && x.end ? (
        <div data-entry={replyKey(x)} className="text-[13px] text-fg-3">
          {t.turns.noReply}
        </div>
      ) : null}

      {/* 6. 轮间子任务与系统记录（待答复决策同样直接给出处理待办入口） */}
      {(after.length > 0 || (x.after_tools?.n ?? 0) > 0) && (
        <div className="space-y-1.5">
          {after.map((it) =>
            it.kind === 'raise' && it.dec && it.dec_status === 'pending' && !it.note ? (
              <PendingDecisionCard
                key={it.id}
                entryId={it.id}
                decCode={it.dec}
                question={decisionsByCode.get(it.dec) || it.dec_title || it.text || it.dec}
                onOpen={() => onOpenAsk(`d:${it.dec}`)}
              />
            ) : (
              <div key={it.id} data-entry={it.id} className="rounded-[8px] border border-line/60 bg-sunken/45 px-3 py-1.5 text-[12.5px]">
                <ItemNode x={it} models={models} now={now} />
              </div>
            ),
          )}
        </div>
      )}
    </article>
  )
}

export function ConversationPane({
  sessionKey,
  listSession,
  disambig,
  explicitOpen,
  locateId,
  detailOpen,
  onToggleDetail,
  onBackMobile,
  showMobileBack,
  optimisticList,
  onOptimisticSend,
  onSendConfirmed,
  onSendUnknown,
  onSendFailed,
  onDiscardOptimistic,
}: {
  sessionKey: string
  listSession?: Session
  disambig?: string
  explicitOpen: boolean
  locateId?: string | null
  detailOpen: boolean
  onToggleDetail: () => void
  onBackMobile?: () => void
  showMobileBack?: boolean
  optimisticList: readonly OptimisticSend[]
  onOptimisticSend: (entry: OptimisticSend) => void
  onSendConfirmed: (sessionKey: string, clientRequestId: string) => void
  onSendUnknown: (sessionKey: string, clientRequestId: string) => void
  onSendFailed: (sessionKey: string, clientRequestId: string, error: string) => void
  onDiscardOptimistic: (sessionKey: string, clientRequestId: string) => void
}) {
  const now = useNow()
  const desktop = useDesktop()
  const openAsk = useOpenAsk()
  const openThread = useOpenThread()
  const openNewReq = useParamPage('new')[1]
  const buildMenu = useSessionMenu()
  const { markSessionRead, queryReplyStatus, replySessionRaw, cancelSessionCompact } = useActions()
  const [cancellingCompact, wrapCancelCompact] = useBusy()

  const detailQ = useSessionDetail(sessionKey)
  const turnsQ = useSessionTurns(sessionKey)
  const decisionsQ = useDecisions()

  const decisionsByCode = useMemo(() => {
    const map = new Map<string, string>()
    for (const d of decisionsQ.data ?? []) {
      if (d.code) map.set(d.code, (d.question || d.short_title || '').trim())
    }
    return map
  }, [decisionsQ.data])

  // 严格保证 session 对象归属当前 sessionKey，防止慢请求或切换瞬间串实例（R-905 §9.3）
  const s: Session | undefined =
    detailQ.data?.session?.key === sessionKey
      ? detailQ.data.session
      : listSession?.key === sessionKey
        ? listSession
        : undefined
  const handoffs = (detailQ.data?.session?.key === sessionKey ? detailQ.data.handoffs : []) as Handoff[]
  const relays = (detailQ.data?.session?.key === sessionKey ? detailQ.data.relays : []) as CommsRelay[]

  // 仅当 turns 查询当前不是为旧会话占位数据时使用 pages，否则展示本会话同尺寸骨架
  const pages = useMemo(() => (turnsQ.isPending ? [] : (turnsQ.data?.pages ?? [])), [turnsQ.isPending, turnsQ.data])
  const turns = useMemo(() => mergePages(pages), [pages])
  const pending = useMemo(() => pages[0]?.pending ?? [], [pages])
  const runningTasks = useMemo<RunTask[]>(() => (s && displayState(s) === 'done' ? [] : (pages[0]?.running ?? [])), [s, pages])
  const models = pages[0]?.agent_models ?? {}
  const briefAt = useMemo(() => turns.findIndex((x) => !!x.reply && x.reply_kind === 'brief'), [turns])
  const pendingOptimistic = useMemo(
    () => reconcileOptimisticSends(optimisticList, turns, pending),
    [optimisticList, turns, pending],
  )

  const [quote, setQuote] = useState<QuoteRef | null>(null)
  const [searchOpen, setSearchOpen] = useState(false)
  const [searchQ, setSearchQ] = useState('')
  const [hitIndex, setHitIndex] = useState(0)
  const [unseenCount, setUnseenCount] = useState(0)
  const [returnScrollTop, setReturnScrollTop] = useState<number | null>(null)
  const [headerEl, setHeaderEl] = useState<HTMLDivElement | null>(null)
  const [headerHeight, setHeaderHeight] = useState<number | undefined>(undefined)

  const scrollRef = useRef<HTMLDivElement>(null)
  const listInnerRef = useRef<HTMLDivElement>(null)
  const topSentinelRef = useRef<HTMLDivElement>(null)
  const atBottomRef = useRef(true)
  const anchorRef = useRef<{ entry: string; top: number } | null>(null)
  const anchorTimerRef = useRef<number | null>(null)
  const prevPagesRef = useRef(0)
  const prevScrollHRef = useRef(0)
  const lastClientHRef = useRef(0)
  const prevItemCountRef = useRef(0)
  const restoredForKeyRef = useRef<string | null>(null)
  const lastReadSentRef = useRef<string>('')

  // 切换会话时重置会话内瞬态，防止引用/搜索/计数串到新会话
  useEffect(() => {
    setQuote(null)
    setSearchOpen(false)
    setSearchQ('')
    setHitIndex(0)
    setUnseenCount(0)
    setReturnScrollTop(null)
    prevPagesRef.current = 0
    prevScrollHRef.current = 0
    prevItemCountRef.current = 0
    restoredForKeyRef.current = null
    atBottomRef.current = true
    anchorRef.current = null
    lastReadSentRef.current = ''
  }, [sessionKey])

  // 测量移动端顶栏高度给输入区动态高度使用
  useLayoutEffect(() => {
    if (!headerEl || desktop) {
      setHeaderHeight(undefined)
      return
    }
    const sync = () => {
      const h = Math.round(headerEl.getBoundingClientRect().height)
      setHeaderHeight((prev) => (prev === h ? prev : h))
    }
    sync()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(sync)
    ro.observe(headerEl)
    return () => ro.disconnect()
  }, [headerEl, desktop])

  // 二分法捕获当前可视顶部消息节点与精确像素偏移（<= 4px 锚点保持，R-905 §4 / K）
  const captureAnchor = useCallback((el: HTMLDivElement) => {
    const nodes = el.querySelectorAll<HTMLElement>('[data-entry]:not([data-entry=""])')
    const len = nodes.length
    if (!len) {
      anchorRef.current = null
      return
    }
    const er = el.getBoundingClientRect()
    const cutoff = er.top + 8
    let lo = 0
    let hi = len - 1
    let found: { entry: string; top: number } | null = null
    while (lo <= hi) {
      const mid = (lo + hi) >> 1
      const node = nodes[mid]
      const r = node.getBoundingClientRect()
      if (r.bottom >= cutoff) {
        const entry = node.dataset.entry || ''
        if (entry) found = { entry, top: r.top - er.top }
        hi = mid - 1
      } else {
        lo = mid + 1
      }
    }
    if (found) {
      anchorRef.current = found
      saveThreadScroll(sessionKey, {
        atBottom: false,
        entryId: found.entry,
        offsetTop: found.top,
        scrollTop: el.scrollTop,
        savedAt: Date.now(),
      })
    }
  }, [sessionKey])

  const restoreAnchor = useCallback((el: HTMLDivElement) => {
    const a = anchorRef.current
    if (!a) return
    const node = a.entry.startsWith('proc:')
      ? el.querySelector<HTMLElement>(`[data-ws-process="${CSS.escape(a.entry.slice(5))}"]`)
      : el.querySelector<HTMLElement>(`[data-entry="${CSS.escape(a.entry)}"]`)
    if (!node) return
    const er = el.getBoundingClientRect()
    const delta = node.getBoundingClientRect().top - er.top - a.top
    if (Math.abs(delta) > 0.5) {
      el.scrollTop = Math.max(0, el.scrollTop + delta)
    }
    if (a.entry.startsWith('proc:') && el.scrollHeight - el.scrollTop - el.clientHeight < 44) {
      atBottomRef.current = true
      anchorRef.current = null
    }
  }, [])

  // 展开/收起过程条时锁住该按钮在视口中的相对位置，防止被贴底逻辑顶出视口或引起阅读跳动（R-905 §9.1 / §10）
  const handleBeforeProcessToggle = useCallback((turnId: string, _nextOpen: boolean) => {
    const el = scrollRef.current
    if (!el) return
    const bar = el.querySelector<HTMLElement>(`[data-ws-process="${CSS.escape(turnId)}"]`)
    if (!bar) return
    const er = el.getBoundingClientRect()
    const br = bar.getBoundingClientRect()
    if (br.bottom >= er.top && br.top <= er.bottom) {
      atBottomRef.current = false
      anchorRef.current = { entry: `proc:${turnId}`, top: br.top - er.top }
    }
  }, [])

  // 推进已读游标：仅在页面可见、用户主动打开该会话、且已读到底部时调用服务端单调推进（R-905 §3.4）
  const maybeAdvanceRead = useCallback(() => {
    if (!explicitOpen || !s || !atBottomRef.current) return
    if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return
    const latest = effectiveInteractionTime(s) || new Date().toISOString()
    const needRead = (s.unread_count ?? 0) > 0 || (s.read_cursor_at ? latest > s.read_cursor_at : true)
    if (!needRead) return
    const token = `${s.key}@${latest}`
    if (lastReadSentRef.current === token) return
    lastReadSentRef.current = token
    void markSessionRead(s.key, latest)
  }, [explicitOpen, s, markSessionRead])

  useEffect(() => {
    const onVis = () => {
      if (document.visibilityState === 'visible') maybeAdvanceRead()
    }
    document.addEventListener('visibilitychange', onVis)
    return () => document.removeEventListener('visibilitychange', onVis)
  }, [maybeAdvanceRead])

  // 首次加载或切回本会话：优先定位 locateId，其次恢复本地阅读位置，默认落到底部（含开放轮内多条实时消息计数，R-909）
  const totalVisibleEntries = useMemo(
    () => countVisibleTurnEntries(turns) + pending.length + pendingOptimistic.length,
    [turns, pending.length, pendingOptimistic.length],
  )
  useLayoutEffect(() => {
    const el = scrollRef.current
    if (!el || turnsQ.isPending) return

    if (restoredForKeyRef.current !== sessionKey) {
      restoredForKeyRef.current = sessionKey
      if (locateId) {
        const target = el.querySelector<HTMLElement>(`[data-entry="${CSS.escape(locateId)}"]`)
        if (target) {
          const er = el.getBoundingClientRect()
          const tr = target.getBoundingClientRect()
          el.scrollTop = Math.max(0, el.scrollTop + tr.top - er.top - Math.round(el.clientHeight * 0.25))
          atBottomRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40
          captureAnchor(el)
        } else {
          el.scrollTop = el.scrollHeight
          atBottomRef.current = true
        }
      } else {
        const saved = readThreadScroll(sessionKey)
        if (saved && !saved.atBottom) {
          atBottomRef.current = false
          if (saved.entryId) {
            const node = el.querySelector<HTMLElement>(`[data-entry="${CSS.escape(saved.entryId)}"]`)
            if (node && typeof saved.offsetTop === 'number') {
              const er = el.getBoundingClientRect()
              const nr = node.getBoundingClientRect()
              el.scrollTop = Math.max(0, el.scrollTop + (nr.top - er.top) - saved.offsetTop)
              anchorRef.current = { entry: saved.entryId, top: saved.offsetTop }
            } else {
              el.scrollTop = saved.scrollTop
            }
          } else {
            el.scrollTop = saved.scrollTop
          }
        } else {
          el.scrollTop = el.scrollHeight
          atBottomRef.current = true
          maybeAdvanceRead()
        }
      }
      prevPagesRef.current = pages.length
      prevScrollHRef.current = el.scrollHeight
      lastClientHRef.current = el.clientHeight
      prevItemCountRef.current = totalVisibleEntries
      return
    }

    // 加载更早一页：精确维持当前阅读锚点
    if (pages.length > prevPagesRef.current && prevPagesRef.current > 0) {
      if (anchorRef.current) restoreAnchor(el)
      else el.scrollTop += el.scrollHeight - prevScrollHRef.current
    } else if (totalVisibleEntries > prevItemCountRef.current) {
      const added = totalVisibleEntries - prevItemCountRef.current
      if (atBottomRef.current) {
        el.scrollTop = el.scrollHeight
        maybeAdvanceRead()
      } else {
        // 正在翻看历史时来新消息：保持原阅读锚点不动，增加新消息计数提示（R-905 §4 / K）
        restoreAnchor(el)
        setUnseenCount((n) => n + added)
      }
    } else if (atBottomRef.current && el.scrollHeight !== prevScrollHRef.current) {
      el.scrollTop = el.scrollHeight
      maybeAdvanceRead()
    } else if (!atBottomRef.current && el.scrollHeight !== prevScrollHRef.current) {
      restoreAnchor(el)
    }

    prevPagesRef.current = pages.length
    prevScrollHRef.current = el.scrollHeight
    lastClientHRef.current = el.clientHeight
    prevItemCountRef.current = totalVisibleEntries
  })

  // 容器尺寸变化（详情展开/收起、软键盘升降、图片加载、过程块展开）：底部贴底，读历史时按锚点纠偏
  useEffect(() => {
    const el = scrollRef.current
    const inner = listInnerRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const sync = () => {
      if (atBottomRef.current) {
        el.scrollTop = el.scrollHeight
      } else {
        restoreAnchor(el)
      }
      lastClientHRef.current = el.clientHeight
      prevScrollHRef.current = el.scrollHeight
    }
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    if (inner) ro.observe(inner)
    return () => {
      ro.disconnect()
      if (anchorTimerRef.current !== null) window.clearTimeout(anchorTimerRef.current)
    }
  }, [restoreAnchor])

  // 顶部滚近时自动加载更早历史
  const loadOlder = useCallback(() => void turnsQ.fetchNextPage(), [turnsQ])
  useEffect(() => {
    const sentinel = topSentinelRef.current
    if (!sentinel || !turnsQ.hasNextPage) return
    const io = new IntersectionObserver(
      (es) => {
        if (es.some((e) => e.isIntersecting) && !turnsQ.isFetchingNextPage) {
          if (scrollRef.current) captureAnchor(scrollRef.current)
          loadOlder()
        }
      },
      { root: scrollRef.current, rootMargin: '180px 0px 0px 0px' },
    )
    io.observe(sentinel)
    return () => io.disconnect()
  }, [turnsQ.hasNextPage, turnsQ.isFetchingNextPage, loadOlder, captureAnchor])

  // 会话内已加载记录搜索
  const matchedTurnIds = useMemo(() => {
    const q = searchQ.trim()
    if (!q) return []
    return turns.filter((x) => turnMatchesSearch(x, q).matched).map((x) => x.id)
  }, [turns, searchQ])

  const jumpToMatch = useCallback(
    (idx: number) => {
      const el = scrollRef.current
      if (!el || !matchedTurnIds.length) return
      const clamped = ((idx % matchedTurnIds.length) + matchedTurnIds.length) % matchedTurnIds.length
      setHitIndex(clamped)
      if (returnScrollTop === null) setReturnScrollTop(el.scrollTop)
      const turnEl = el.querySelector<HTMLElement>(`[data-ws-turn="${CSS.escape(matchedTurnIds[clamped])}"]`)
      if (turnEl) {
        const er = el.getBoundingClientRect()
        const tr = turnEl.getBoundingClientRect()
        el.scrollTo({ top: Math.max(0, el.scrollTop + tr.top - er.top - 64), behavior: 'smooth' })
        atBottomRef.current = false
      }
    },
    [matchedTurnIds, returnScrollTop],
  )

  const scrollToBottom = () => {
    const el = scrollRef.current
    if (!el) return
    atBottomRef.current = true
    anchorRef.current = null
    setUnseenCount(0)
    el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
    saveThreadScroll(sessionKey, { atBottom: true, scrollTop: el.scrollHeight, savedAt: Date.now() })
    maybeAdvanceRead()
  }

  const handleReturnOrigin = () => {
    const el = scrollRef.current
    if (!el || returnScrollTop === null) return
    el.scrollTo({ top: returnScrollTop, behavior: 'smooth' })
    setReturnScrollTop(null)
  }

  // 超时后先查原请求状态，命中则并入服务端记录，未命中才提示重新发送
  const handleCheckOptimisticStatus = async (entry: OptimisticSend) => {
    const res = await queryReplyStatus(entry.sessionKey, entry.clientRequestId)
    if (!res) return
    if (res.found) {
      onSendConfirmed(entry.sessionKey, entry.clientRequestId)
      void turnsQ.refetch()
      toast.success(t.ws.stage[res.delivery?.stage || 'saved'] || t.ws.stage.saved)
    } else {
      onSendFailed(entry.sessionKey, entry.clientRequestId, t.ws.stage.failed)
    }
  }

  const handleRetryOptimistic = async (entry: OptimisticSend) => {
    const newReqId = makeClientRequestId()
    onDiscardOptimistic(entry.sessionKey, entry.clientRequestId)
    onOptimisticSend({ ...entry, clientRequestId: newReqId, at: new Date().toISOString(), state: 'sending', error: undefined })
    try {
      const res = await replySessionRaw(
        entry.sessionKey,
        entry.text,
        entry.files.map((f) => f.id),
        { clientRequestId: newReqId, quote: entry.quote },
      )
      if (res) onSendConfirmed(entry.sessionKey, newReqId)
      else onSendFailed(entry.sessionKey, newReqId, t.attach.wait)
    } catch (err) {
      onSendFailed(entry.sessionKey, newReqId, err instanceof Error ? err.message : t.common.requestFailed)
    }
  }

  if (detailQ.isError && !s) {
    return (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center p-6">
        <ErrorState error={detailQ.error} onRetry={() => detailQ.refetch()} />
      </div>
    )
  }

  if (!s) {
    return (
      <div data-ws-loading={sessionKey} className="flex min-h-0 flex-1 flex-col bg-bg/40">
        <div className="h-[52px] shrink-0 border-b border-line bg-surface px-5 py-3">
          <Skeleton className="h-5 w-48" />
        </div>
        <div className="mx-auto w-full max-w-[760px] flex-1 space-y-4 px-6 py-6">
          <Skeleton className="ml-auto h-10 w-44 rounded-[12px]" />
          <Skeleton className="h-28 w-full" />
          <Skeleton className="h-20 w-5/6" />
        </div>
      </div>
    )
  }

  const st = sessionStateLine(s, handoffs, now)
  const ds = displayState(s)
  const busy = ds === 'running' || ds === 'background' || ds === 'waiting_approval' || ds === 'waiting_answer'
  const titleText = baseSessionName(s)
  const roleLabel = s.role ? (t.role[s.role] ?? '') : ''
  const showRoleBadge = !!roleLabel && !titleContainsRole(titleText, roleLabel)
  const deviceOffline = isDeviceOfflineCap(s)
  const compactReq = s.compact && s.compact.status !== 'recovered' ? s.compact : undefined
  const compactRunning = compactReq?.status === 'running' || compactReq?.status === 'confirmed'
  const who = roleLabel || titleText
  const activeReqs = (s.requirements ?? []).filter((r) => r.status === 'in_progress' || r.status === 'review' || r.status === 'blocked')
  const primaryReq = activeReqs[0]
  const ctx = s.state !== 'ended' ? ctxLoad(s) : null
  const permDec = ds === 'waiting_approval' ? findPendingToolPerm(decisionsQ.data ?? [], s.key) : undefined
  const outRelay = relays.find((r) => r.from.key === s.key && (r.status === 'completed' || r.status === 'pending'))
  const successorKey = outRelay?.to?.key || ''
  const successorTitle = outRelay?.to_title || outRelay?.to?.title || outRelay?.to_short_id || ''
  const subMeta = [s.project_name, s.device_name, t.tool[s.tool] ?? s.tool, s.model && modelShort(s.model)]
    .filter(Boolean)
    .join(t.common.sep)
  const menuItems = buildMenu(s)
  const liveTool = busy && s.last_tool ? s.last_tool : ''
  const bgTasks = runningTasks.filter((tk) => tk.kind === 'shell' || tk.kind === 'agent')

  // 顶栏单一首要状态：设备离线优先，其次压缩中，其余取会话状态；项目/设备/模型按需通过悬停或详情查看（R-905 §10）
  const headerStatusKey = deviceOffline ? 'device_offline' : compactRunning ? 'compacting' : st.dot
  const headerStatusLabel = deviceOffline ? t.ws.deviceOffline : compactRunning ? t.ws.compactingTag : st.label
  const headerStatusTip = [subMeta, deviceOffline && s.delivery_cap?.reason ? s.delivery_cap.reason : st.detail]
    .filter(Boolean)
    .join('\n')

  let lastRealIdx = -1
  for (let i = turns.length - 1; i >= 0; i--) {
    if (!turns[i].standalone) {
      lastRealIdx = i
      break
    }
  }
  const activeOpenTurn = lastRealIdx >= 0 && !turns[lastRealIdx].end && busy ? turns[lastRealIdx] : undefined
  const showLiveStrip = !!liveTool || !!activeOpenTurn || bgTasks.length > 0

  // 计算连续同源普通用户消息分组（默认 5 分钟内、无其他内容穿插，待送/失败/附件不合并，R-905 §11.2）
  const { userGroupMap, turnTightTop } = useMemo(() => {
    const segments: UserGroupSegment[] = []
    const firstKeyByTurn = new Map<string, string>()
    turns.forEach((turn, idx) => {
      const cls = classifyTurn(turn)
      const tHasPrompt = turn.source === 'terminal' && !!turn.prompt
      if (tHasPrompt) {
        const eid = promptKey(turn)
        firstKeyByTurn.set(turn.id, eid)
        segments.push({ kind: 'user', entry: { key: eid, source: 'terminal', at: turn.start } })
      }
      cls.webInputs.forEach((m) => {
        if (!firstKeyByTurn.has(turn.id)) firstKeyByTurn.set(turn.id, m.id)
        segments.push({
          kind: 'user',
          entry: {
            key: m.id,
            source: 'web',
            at: turn.standalone ? m.at : (m.delivered_at ?? m.at),
            delivery: m.delivery,
            hasFiles: (m.files?.length ?? 0) > 0,
          },
        })
      })
      const turnRunning = !turn.standalone && idx === lastRealIdx && !turn.end && busy
      const hasAfterUser =
        (turn.notes?.length ?? 0) > 0 ||
        cls.internalTotal > 0 ||
        cls.toolCount > 0 ||
        cls.urgentItems.length > 0 ||
        !!turn.reply ||
        (turn.after?.length ?? 0) > 0 ||
        (turn.after_tools?.n ?? 0) > 0 ||
        turnRunning ||
        !!turn.end
      if (hasAfterUser) {
        segments.push({ kind: 'break' })
      }
    })
    const map = computeUserGroupMap(segments)
    const tightSet = new Set<string>()
    for (const [tid, firstKey] of firstKeyByTurn) {
      if (map.get(firstKey)?.tightTop) tightSet.add(tid)
    }
    return { userGroupMap: map, turnTightTop: tightSet }
  }, [turns, lastRealIdx, busy])

  return (
    <section
      data-ws-conversation={s.key}
      aria-label={baseSessionName(s)}
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-bg/45"
    >
      {/* 常态单行顶栏（52px）：单层工具图标、可辨认对象、单一首要状态、右侧 32/8 统一控件与 44×44 触控分离（R-905 §10 / §11.1） */}
      <div ref={setHeaderEl} className="shrink-0">
        <header
          data-ws-header=""
          className="flex h-[52px] items-center gap-2 border-b border-line bg-surface/95 px-2 sm:px-5"
        >
          {showMobileBack && onBackMobile && (
            <WsIconButton
              size="ctrl"
              variant="ghost"
              aria-label={t.ws.backToList}
              onClick={onBackMobile}
              data-ws-mobile-back=""
            >
              <ArrowLeft />
            </WsIconButton>
          )}

          <div className="flex min-w-0 flex-1 items-center gap-2">
            <WsToolBox tool={s.tool} size="inline" />
            <Tip content={subMeta || titleText}>
              <h2 className="min-w-0 truncate font-display text-[15.5px] leading-snug font-semibold text-fg">
                {titleText}
                {disambig && <span className="ml-1 font-sans text-[12px] font-normal text-fg-3">({disambig})</span>}
              </h2>
            </Tip>
            {showRoleBadge && (
              <span className="hidden shrink-0 md:inline-flex">
                <RoleBadge s={s} />
              </span>
            )}
            <Tip content={headerStatusTip || headerStatusLabel}>
              <span
                data-ws-primary-status={headerStatusKey}
                data-ws-device-offline={deviceOffline ? '' : undefined}
                className={cx(
                  'inline-flex shrink-0 items-center gap-1 text-[12px] font-medium',
                  deviceOffline ? 'text-danger' : compactRunning ? 'text-accent' : 'text-fg-2',
                )}
              >
                <span aria-hidden className="text-fg-3/50">·</span>
                {deviceOffline ? (
                  <WifiOff aria-hidden className="size-3.5 shrink-0" />
                ) : (
                  <StatusDot state={compactRunning ? 'running' : st.dot} />
                )}
                <span>{headerStatusLabel}</span>
              </span>
            </Tip>
          </div>

          {/* 右侧：最多一个当前需求标签（高 20 / 圆角 4）+ 上下文进度环 + 统一 32/8 图标操作 */}
          <div className="flex shrink-0 items-center gap-0 sm:gap-1">
            {primaryReq && (
              <span className="hidden max-w-[14rem] lg:inline-flex">
                <RefChip code={primaryReq.code} title={primaryReq.title} status={primaryReq.status} label="code" className="!h-5 !rounded-[4px]" />
              </span>
            )}
            {ctx && (
              <Tip content={ctx.label}>
                <span className="hidden items-center px-1 sm:inline-flex">
                  <CtxRing c={ctx} />
                </span>
              </Tip>
            )}
            <Tip content={t.ws.inThreadSearchBtn}>
              <WsIconButton
                size="ctrl"
                variant={searchOpen ? 'active' : 'ghost'}
                aria-label={t.ws.inThreadSearchBtn}
                aria-pressed={searchOpen}
                onClick={() => setSearchOpen((v) => !v)}
                className="max-sm:hidden"
                data-ws-inthread-search-toggle=""
              >
                <Search />
              </WsIconButton>
            </Tip>
            <Tip content={detailOpen ? t.ws.detailClose : t.ws.detailOpen}>
              <WsButton
                size="compact"
                variant={detailOpen ? 'active' : 'ghost'}
                aria-label={detailOpen ? t.ws.detailClose : t.ws.detailOpen}
                aria-pressed={detailOpen}
                onClick={onToggleDetail}
                data-ws-detail-toggle=""
                className="max-sm:size-11"
                faceClassName="max-sm:!size-8 max-sm:!px-0"
                icon={<PanelRight />}
              >
                <span className="max-sm:hidden">{t.ws.detailOpen}</span>
              </WsButton>
            </Tip>
            <Menu
              align="end"
              width="min-w-[210px]"
              trigger={
                <WsIconButton size="ctrl" variant="ghost" aria-label={t.turns.menu} data-ws-header-more="">
                  <MoreHorizontal />
                </WsIconButton>
              }
              items={[
                ...(!desktop
                  ? [
                      {
                        label: t.ws.inThreadSearchBtn,
                        icon: <Search className="size-4" />,
                        onSelect: () => setSearchOpen((v) => !v),
                      } as MenuItem,
                      { type: 'separator' as const },
                    ]
                  : []),
                ...menuItems.filter((x) => x.type !== 'label'),
              ]}
            />
          </div>
        </header>

        {/* 仅在需要立刻处理的问题时常驻紧凑提示条（常态不占位） */}
        {ds === 'waiting_approval' && (
          <div className="flex items-center gap-2 border-b border-wait/25 bg-wait-soft/75 px-4 py-1.5 text-[12.5px] text-fg-2 sm:px-5">
            <ShieldAlert className="size-3.5 shrink-0 text-wait" />
            <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-fg">{s.state_detail}</span>
            {permDec ? (
              <WsButton size="compact" variant="soft" onClick={() => openAsk(`d:${permDec.code}`)}>
                {t.ws.detail.openApproval}
              </WsButton>
            ) : (
              <span className="shrink-0 text-fg-3">{t.session.approvalHint}</span>
            )}
          </div>
        )}
        {ds === 'waiting_answer' && (
          <div className="flex items-center gap-2 border-b border-reply/25 bg-reply-soft/75 px-4 py-1.5 text-[12.5px] text-fg-2 sm:px-5">
            <HelpCircle className="size-3.5 shrink-0 text-reply" />
            <span className="min-w-0 flex-1 truncate text-fg">{s.state_detail || t.session.asking}</span>
          </div>
        )}
        {/* 按申请压缩上下文状态条（R-904 / R-905 §5）：压缩进行中、失败或结果未知常驻可见，支持所有者取消 */}
        {compactReq && (() => {
          const cst = compactReq.status
          const canCancelCompact = cst === 'requested' || cst === 'waiting_idle' || cst === 'running'
          const label =
            cst === 'requested'
              ? t.session.compactReq.requested
              : cst === 'waiting_idle'
                ? t.session.compactReq.waiting_idle
                : cst === 'running'
                  ? t.session.compactReq.running
                  : cst === 'confirmed'
                    ? t.session.compactReq.confirmed
                    : cst === 'failed'
                      ? t.session.compactReq.failed(compactReq.reason ?? '')
                      : cst === 'cancelled'
                        ? t.session.compactReq.cancelled(compactReq.reason ?? '')
                        : cst === 'unknown'
                          ? t.session.compactReq.unknown(compactReq.reason ?? '')
                          : ''
          if (!label) return null
          const isDanger = cst === 'failed' || cst === 'unknown'
          const isAccent = cst === 'running' || cst === 'confirmed'
          return (
            <div
              data-ws-compact-banner={cst}
              className={cx(
                'flex items-center gap-2 border-b px-4 py-1.5 text-[12.5px] sm:px-5',
                isDanger
                  ? 'border-danger/25 bg-danger-soft/75 text-danger'
                  : isAccent
                    ? 'border-accent/25 bg-accent-soft/75 text-accent'
                    : 'border-wait/25 bg-wait-soft/75 text-wait',
              )}
            >
              {isDanger ? (
                <TriangleAlert className="size-3.5 shrink-0" />
              ) : isAccent ? (
                <span aria-hidden className="ks-live-dot size-2 shrink-0 rounded-full bg-accent" />
              ) : (
                <Clock className="size-3.5 shrink-0" />
              )}
              <span data-compact-status={cst} className="min-w-0 flex-1 text-fg">
                {label}
              </span>
              {canCancelCompact && (
                <WsButton
                  size="compact"
                  variant="soft"
                  loading={cancellingCompact}
                  onClick={() =>
                    void wrapCancelCompact(async () => {
                      if (await cancelSessionCompact(s.key)) toast.success(t.session.compactCancelled)
                    })
                  }
                  data-compact-cancel=""
                >
                  {t.session.compactCancel}
                </WsButton>
              )}
            </div>
          )
        })()}

        {/* 会话内搜索条（高 36 / 圆角 8 与列表搜索保持一致，R-905 §11.1） */}
        {searchOpen && (
          <div className="flex flex-wrap items-center gap-2 border-b border-line bg-surface-2/85 px-4 py-2 text-[12.5px] sm:px-5" data-ws-inthread-search="">
            <label className="relative flex min-w-[180px] flex-1 items-center max-sm:min-h-[44px] pointer-coarse:min-h-[44px]">
              <Search aria-hidden className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-fg-3" />
              <Input
                autoFocus
                value={searchQ}
                onChange={(e) => {
                  setSearchQ(e.target.value)
                  setHitIndex(0)
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && matchedTurnIds.length) {
                    e.preventDefault()
                    jumpToMatch(e.shiftKey ? hitIndex - 1 : hitIndex + 1)
                  } else if (e.key === 'Escape') {
                    setSearchOpen(false)
                    setSearchQ('')
                  }
                }}
                placeholder={t.ws.inThreadSearchPlaceholder}
                className="!h-9 rounded-[8px] pl-9 text-[13px] shadow-none"
              />
            </label>
            {searchQ.trim() ? (
              matchedTurnIds.length > 0 ? (
                <div className="flex items-center gap-0.5">
                  <span className="mr-1 text-fg-2 tabular">{t.ws.inThreadSearchCount(hitIndex + 1, matchedTurnIds.length)}</span>
                  <WsIconButton size="ctrl" variant="ghost" aria-label={t.ask.prev} onClick={() => jumpToMatch(hitIndex - 1)}>
                    <ChevronUp />
                  </WsIconButton>
                  <WsIconButton size="ctrl" variant="ghost" aria-label={t.ask.next} onClick={() => jumpToMatch(hitIndex + 1)}>
                    <ChevronDown />
                  </WsIconButton>
                </div>
              ) : (
                <span className="text-fg-3">{t.ws.inThreadSearchEmpty}</span>
              )
            ) : (
              <span className="text-fg-3">{t.ws.inThreadSearchScope}</span>
            )}
            {turnsQ.hasNextPage && (
              <button type="button" onClick={loadOlder} className="font-medium text-accent hover:underline max-sm:min-h-[44px] max-sm:px-2">
                {t.turns.loadOlder}
              </button>
            )}
            <WsIconButton size="ctrl" variant="ghost" aria-label={t.common.close} onClick={() => { setSearchOpen(false); setSearchQ('') }}>
              <X />
            </WsIconButton>
          </div>
        )}
      </div>

      {/* 主消息滚动区（桌面常态 >= 75% 工作区高度，唯一纵向滚动容器） */}
      <div className="relative flex min-h-0 flex-1 flex-col">
        <div
          ref={scrollRef}
          data-ws-timeline=""
          onScroll={(e) => {
            const el = e.currentTarget
            const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 44
            atBottomRef.current = nearBottom
            if (nearBottom) {
              setUnseenCount(0)
              anchorRef.current = null
              if (anchorTimerRef.current !== null) {
                window.clearTimeout(anchorTimerRef.current)
                anchorTimerRef.current = null
              }
              saveThreadScroll(sessionKey, { atBottom: true, scrollTop: el.scrollTop, savedAt: Date.now() })
              maybeAdvanceRead()
            } else {
              if (anchorTimerRef.current !== null) window.clearTimeout(anchorTimerRef.current)
              anchorTimerRef.current = window.setTimeout(() => {
                anchorTimerRef.current = null
                if (!atBottomRef.current && scrollRef.current === el) captureAnchor(el)
              }, 120)
            }
          }}
          className="desk-scroll min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain"
        >
          <div ref={listInnerRef} className="mx-auto w-full max-w-[760px] px-4 py-5 sm:px-6">
            <div ref={topSentinelRef} className="pb-4 text-center text-[12px] text-fg-3">
              {turnsQ.hasNextPage ? (
                turnsQ.isFetchingNextPage ? (
                  t.turns.loading
                ) : (
                  <button type="button" onClick={loadOlder} className="hover:text-fg-2 hover:underline">
                    {t.turns.loadOlder}
                  </button>
                )
              ) : turns.length > 0 ? (
                t.turns.start
              ) : null}
            </div>

            {turnsQ.isError ? (
              <ErrorState error={turnsQ.error} onRetry={() => turnsQ.refetch()} />
            ) : turnsQ.isPending ? (
              <div className="space-y-4">
                <Skeleton className="ml-auto h-10 w-44 rounded-[12px]" />
                <Skeleton className="h-28 w-full" />
                <Skeleton className="h-20 w-5/6" />
              </div>
            ) : turns.length === 0 && pending.length === 0 && pendingOptimistic.length === 0 ? (
              <div className="py-16 text-center text-[14px] text-fg-3">{t.turns.noTurns}</div>
            ) : (
              <div>
                {turns.map((turn, idx) => (
                  <WorkspaceTurn
                    key={`${turn.id}@${turn.start}`}
                    x={turn}
                    who={who}
                    last={idx === lastRealIdx}
                    busy={busy}
                    hasLiveStrip={showLiveStrip}
                    models={models}
                    now={now}
                    briefNote={idx === briefAt}
                    searchQuery={searchQ}
                    locateId={locateId ?? null}
                    decisionsByCode={decisionsByCode}
                    userGroupMap={userGroupMap}
                    tightTop={idx > 0 && turnTightTop.has(turn.id)}
                    onQuote={(q) => setQuote(sanitizeClientQuote(q))}
                    onOpenAsk={openAsk}
                    onBeforeProcessToggle={handleBeforeProcessToggle}
                  />
                ))}

                {/* 服务端未送入具体轮次的排队网页消息（待送绝不合并，支持安全原子编辑与撤回） */}
                {pending.length > 0 && (
                  <div className="mt-4 space-y-3" data-ws-pending-queue="">
                    {pending.map((p) => (
                      <QueuedMessageItem
                        key={p.id}
                        sessionKey={s.key}
                        item={p}
                        onQuote={(q) => setQuote(sanitizeClientQuote(q))}
                        onAfterMutate={() => void turnsQ.refetch()}
                      />
                    ))}
                  </div>
                )}

                {/* 客户端刚刚提交、等待回执或超时状态未知的临时消息行（绝不合并） */}
                {pendingOptimistic.length > 0 && (
                  <div className="mt-4 space-y-3" data-ws-optimistic="">
                    {pendingOptimistic.map((entry) => (
                      <OptimisticRow
                        key={entry.clientRequestId}
                        entry={entry}
                        onCheckStatus={handleCheckOptimisticStatus}
                        onRetry={handleRetryOptimistic}
                        onDiscard={(id) => onDiscardOptimistic(s.key, id)}
                      />
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>

        {/* 向上阅读历史时的新消息跳转与回到原位置浮标（高 36 / 圆角 8，靠近底部不抢焦点） */}
        {(unseenCount > 0 || returnScrollTop !== null) && (
          <div className="pointer-events-none absolute inset-x-0 bottom-3 z-10 flex justify-center gap-2 px-4">
            {returnScrollTop !== null && (
              <WsButton
                size="md"
                variant="secondary"
                onClick={handleReturnOrigin}
                className="pointer-events-auto"
                faceClassName="shadow-md"
                icon={<RotateCcw className="!size-3.5 text-accent" />}
              >
                {t.ws.returnOrigin}
              </WsButton>
            )}
            {unseenCount > 0 && (
              <WsButton
                size="md"
                variant="secondary"
                data-ws-new-msg-pill=""
                onClick={scrollToBottom}
                className="pointer-events-auto"
                faceClassName="border-accent/40 text-accent shadow-md hover:bg-accent-soft"
                icon={<ArrowDown className="!size-3.5" />}
              >
                {t.ws.newMsgJump(unseenCount)}
              </WsButton>
            )}
          </div>
        )}
      </div>

      {/* 单一真实运行进展条（运行时只呈现一个真实当前步骤，不编造进度，后台任务独立标注，R-905 §10） */}
      {showLiveStrip && (
        <div
          data-ws-live-strip=""
          className="shrink-0 border-t border-line/70 bg-surface/80 px-4 py-1.5 sm:px-6"
          aria-live="off"
        >
          <div className="mx-auto flex w-full max-w-[760px] flex-wrap items-center gap-x-3 gap-y-0.5 text-[12px] text-fg-2">
            {liveTool ? (
              <span data-ws-live-step="tool" className="inline-flex min-w-0 items-center gap-1.5">
                <span aria-hidden className="ks-live-dot size-1.5 shrink-0 rounded-full bg-run" />
                <span className="shrink-0 font-medium text-run">{t.ws.currentStep}</span>
                <span className="min-w-0 truncate font-mono text-fg">{liveTool}</span>
                {s.last_tool_at && <span className="shrink-0 text-fg-3 tabular">{shortDuration(s.last_tool_at, now)}</span>}
              </span>
            ) : activeOpenTurn ? (
              <span data-ws-live-step="turn" className="inline-flex min-w-0 items-center gap-1.5">
                <span aria-hidden className="ks-live-dot size-1.5 shrink-0 rounded-full bg-run" />
                <span className="shrink-0 font-medium text-run">{t.turns.running}</span>
                {activeOpenTurn.start && <span className="shrink-0 text-fg-3 tabular">{shortDuration(activeOpenTurn.start, now)}</span>}
              </span>
            ) : null}
            {bgTasks.length > 0 && (
              <span className="inline-flex min-w-0 items-center gap-1.5 text-fg-3">
                <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-accent" />
                <span>{`${t.ws.bgActivity} ${bgTasks.length}`}</span>
                <span className="truncate">
                  {bgTasks[0].name ||
                    (bgTasks[0].kind === 'shell'
                      ? (t.desk.tl.sh.kind[bgTasks[0].type || ''] ?? t.desk.tl.sh.command)
                      : (bgTasks[0].type || t.desk.tl.subAgg(bgTasks.length)))}
                </span>
              </span>
            )}
          </div>
        </div>
      )}

      {/* 底部输入区 */}
      <WorkspaceComposer
        s={s}
        who={who}
        quote={quote}
        onClearQuote={() => setQuote(null)}
        onNewReq={() => openNewReq(`s:${s.key}`)}
        onOptimisticSend={onOptimisticSend}
        onSendConfirmed={onSendConfirmed}
        onSendUnknown={onSendUnknown}
        onSendFailed={onSendFailed}
        onOpenSuccessor={successorKey ? () => openThread(successorKey, { projectId: s.project_id }) : undefined}
        successorTitle={successorTitle}
        headerReserve={headerHeight}
      />
    </section>
  )
}
