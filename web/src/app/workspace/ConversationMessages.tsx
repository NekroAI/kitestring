import { memo, useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { Popover } from 'radix-ui'
import {
  Ban,
  Check,
  CheckCheck,
  ChevronRight,
  CircleAlert,
  Clock,
  Copy,
  HelpCircle,
  Loader2,
  MoreHorizontal,
  Paperclip,
  Pencil,
  Quote,
  RefreshCw,
  RotateCcw,
  Trash2,
  TriangleAlert,
  Undo2,
} from 'lucide-react'
import { toast } from 'sonner'
import type { Schemas } from '../../api/client'
import { t } from '../../i18n'
import {
  clearQueuedEdit,
  commitQueuedEditSave,
  getQueuedEditDraft,
  startQueuedEdit,
  updateQueuedEditText,
  useQueuedEditDraft,
  type QueuedEditDraft,
} from '../../lib/queuedEditStore'
import type { AssistantGroupItem, ConversationBlock } from '../../lib/workspaceView'
import { copyText, cx, useDesktop } from '../../lib/util'
import {
  formatFullTimestampWithZone,
  localClockHM,
  makeClientRequestId,
  resolveDeliveryVisual,
  type DeliveryIconKind,
  type OptimisticSend,
  type QuoteRef,
  type TurnItem,
  type UserGroupPos,
  type WebDelivery,
} from '../../lib/workspace'
import { Thumbs } from '../../ui/attach'
import { Tip } from '../../ui/base'
import { Md } from '../../ui/markdown'
import { Menu, useConfirm, type MenuItem } from '../../ui/overlay'
import { DecGlyph, Linkify } from '../../ui/refmark'
import { useActions, useBusy } from '../actions'
import { ItemNode } from '../sessionTurns'
import { ToolCapsuleBlock } from './ToolCapsuleBlock'
import { WsButton } from './wsControls'

// 会话工作区对话消息组件集合：
// - 轻量日期分隔线 + 局部 HH:mm（悬浮/详情提供完整年月日时分秒及时区，#25）；
// - 助手连续短答视觉分组：一次身份锚点 + 交错进展/中性工具胶囊/正式答复 + 安静组尾操作栏；
// - 公开进展与正式答复走同一 Markdown 渲染树，彻底消灭裸源码、字号跳变和宽度振荡（#08/#09）；
// - 排队消息编辑锁定 baseVersion/原正文/原附件，双版本冲突保护且支持仅保留附件保存（#03/#06）。

function useCopyFlash() {
  const [copied, setCopied] = useState(false)
  const timerRef = useRef<number | null>(null)
  useEffect(() => () => { if (timerRef.current !== null) window.clearTimeout(timerRef.current) }, [])
  const copy = useCallback(async (text: string): Promise<boolean> => {
    const ok = await copyText(text)
    if (!ok) return false
    setCopied(true)
    if (timerRef.current !== null) window.clearTimeout(timerRef.current)
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null
      setCopied(false)
    }, 1500)
    return true
  }, [])
  return [copied, copy] as const
}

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

export const DateDivider = memo(function DateDivider({ label, dateKey }: { label: string; dateKey: string }) {
  return (
    <div
      data-ws-date-divider={dateKey}
      className="my-5 flex items-center gap-3 first:mt-1 select-none"
      role="separator"
      aria-label={label}
    >
      <span aria-hidden className="h-px flex-1 bg-line/70" />
      <span className="shrink-0 text-[11.5px] font-medium text-fg-3">{label}</span>
      <span aria-hidden className="h-px flex-1 bg-line/70" />
    </div>
  )
})

function DeliveryIconGlyph({
  icon,
  tone,
  stageKey,
}: {
  icon: DeliveryIconKind
  tone: 'muted' | 'wait' | 'run' | 'danger'
  stageKey: string
}) {
  const toneCls =
    tone === 'danger'
      ? 'text-danger'
      : tone === 'wait'
        ? 'text-wait'
        : tone === 'run'
          ? 'text-run'
          : 'text-fg-3'
  const animKey = `${icon}:${stageKey}`
  // 仅在组件已挂载后送达状态真正切换时播放微过渡，初次渲染静态历史消息或父级重渲染时不闪动
  const prevAnimKeyRef = useRef(animKey)
  const shouldAnimate = prevAnimKeyRef.current !== animKey
  useEffect(() => {
    prevAnimKeyRef.current = animKey
  }, [animKey])
  const enterCls = shouldAnimate ? 'ws-state-enter' : undefined
  switch (icon) {
    case 'spinner':
      return <Loader2 aria-hidden className={cx('size-3.5 shrink-0 ws-send-spin', toneCls)} />
    case 'clock':
      return <Clock aria-hidden className={cx('size-3.5 shrink-0', enterCls, toneCls)} />
    case 'check':
      return <Check aria-hidden className={cx('size-3.5 shrink-0', enterCls, toneCls)} />
    case 'double_check':
    case 'terminal':
      return <CheckCheck aria-hidden className={cx('size-3.5 shrink-0', enterCls, toneCls)} />
    case 'unknown':
      return <HelpCircle aria-hidden className={cx('size-3.5 shrink-0', enterCls, toneCls)} />
    case 'failed':
      return <CircleAlert aria-hidden className={cx('size-3.5 shrink-0', enterCls, toneCls)} />
    case 'expired':
      return <TriangleAlert aria-hidden className={cx('size-3.5 shrink-0', enterCls, toneCls)} />
    case 'cancelled':
      return <Ban aria-hidden className={cx('size-3.5 shrink-0', enterCls, toneCls)} />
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
  deliveredAt,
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
  deliveredAt?: string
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
  const contentRef = useRef<HTMLDivElement>(null)

  const statusLabel =
    delivery?.status === 'offline' && vis.stageKey === 'saved'
      ? t.ws.offlineSavedStage
      : (t.ws.stage[vis.stageKey] ?? t.ws.stage.replied)
  const sourceLabel = web ? t.turns.fromWeb : t.turns.fromTerminal
  const clock = localClockHM(at)
  const fullAt = formatFullTimestampWithZone(at)
  const showDeliveredAt = !!deliveredAt && deliveredAt !== at
  const fullDelivered = showDeliveredAt ? formatFullTimestampWithZone(deliveredAt) : ''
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

  const ariaSummary = [
    clock,
    statusLabel,
    sourceLabel,
    fullAt,
    fullDelivered && `${t.ws.deliveredAtField} ${fullDelivered}`,
    reasonText,
    recoveryText,
  ]
    .filter(Boolean)
    .join(' · ')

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
            type="button"
            data-ws-status-btn="compact"
            data-delivery-icon={vis.icon}
            data-delivery-stage={vis.stageKey}
            aria-label={ariaSummary}
            title={ariaSummary}
            className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
          >
            <Clock aria-hidden className="size-3.5" />
          </button>
        ) : (
          <button
            type="button"
            data-ws-status-btn=""
            data-delivery-icon={vis.icon}
            data-delivery-stage={vis.stageKey}
            aria-label={ariaSummary}
            title={ariaSummary}
            onFocus={(e) => {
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
            className="group/st inline-flex h-6 items-center justify-end bg-transparent p-0 text-[11.5px] leading-4 text-fg-3 outline-none max-sm:min-h-[44px] max-sm:min-w-[44px] max-sm:items-start max-sm:pt-1 pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px] pointer-coarse:items-start pointer-coarse:pt-1"
          >
            <span
              data-ws-face=""
              className="inline-flex h-5 items-center gap-1 rounded-[6px] px-1.5 transition-colors duration-100 group-hover/st:bg-wash-2 group-hover/st:text-fg-2 group-focus-visible/st:ring-2 group-focus-visible/st:ring-(--ring)"
            >
              <span className="tabular">{clock}</span>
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
          className="z-50 w-[min(330px,calc(100vw-24px))] rounded-[14px] border border-line-strong/80 bg-[var(--ws-raised,var(--surface))] p-3.5 text-[12.5px] leading-relaxed text-fg shadow-lg outline-none"
        >
          <div className="mb-2 flex items-center gap-1.5 border-b border-line/70 pb-1.5 text-[12px] font-semibold text-fg">
            <DeliveryIconGlyph icon={vis.icon} tone={vis.tone} stageKey={vis.stageKey} />
            <span>{statusLabel}</span>
          </div>
          <dl className="space-y-1.5 text-[12px]">
            <div className="grid grid-cols-[58px_minmax(0,1fr)] gap-2">
              <dt className="text-fg-3">{showDeliveredAt ? t.ws.sentAtField : t.ws.timeField}</dt>
              <dd data-ws-status-sent="" className="text-fg tabular">{fullAt}</dd>
            </div>
            {showDeliveredAt && (
              <div className="grid grid-cols-[58px_minmax(0,1fr)] gap-2">
                <dt className="text-fg-3">{t.ws.deliveredAtField}</dt>
                <dd data-ws-status-delivered="" className="text-fg tabular">{fullDelivered}</dd>
              </div>
            )}
            <div className="grid grid-cols-[58px_minmax(0,1fr)] gap-2">
              <dt className="text-fg-3">{t.ws.sourceField}</dt>
              <dd className="text-fg">{sourceLabel}</dd>
            </div>
            {reasonText && (
              <div className="grid grid-cols-[58px_minmax(0,1fr)] gap-2">
                <dt className="text-fg-3">{t.ws.reasonField}</dt>
                <dd data-ws-status-reason="" className="break-words text-fg-2">
                  {reasonText}
                </dd>
              </div>
            )}
            {recoveryText && (
              <div className="grid grid-cols-[58px_minmax(0,1fr)] gap-2">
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
                    'inline-flex h-8 items-center gap-1 rounded-[8px] border border-line px-2 text-[12px] font-medium transition hover:bg-wash-2 disabled:opacity-45 max-sm:min-h-[44px] max-sm:px-3',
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

export const UserMessageBubble = memo(function UserMessageBubble({
  entryId,
  turnId,
  text,
  web,
  at,
  deliveredAt,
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
  onQuoteRef,
  onEdit,
  onWithdraw,
  withdrawing,
  actionableRow,
}: {
  entryId: string
  turnId?: string
  text: string
  web?: boolean
  at: string
  deliveredAt?: string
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
  onQuoteRef?: (q: QuoteRef) => void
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

  const handleQuote = onQuote ?? (onQuoteRef ? () => onQuoteRef({ id: entryId, role: 'user', preview: text }) : undefined)
  const mutable = !!onEdit || !!onWithdraw
  const hasDesktopActions = !!text || !!handleQuote || mutable || !showMeta
  const longPressHandlers = useTouchLongPress(() => setTouchMenuOpen(true), !desktop)

  const quickActions: PopoverQuickAction[] = []
  if (text) {
    quickActions.push({
      label: copied ? t.ws.copiedShort : t.common.copy,
      icon: copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />,
      onSelect: () => void doCopy(text),
    })
  }
  if (handleQuote && text) {
    quickActions.push({
      label: t.ws.quoteAction,
      icon: <Quote className="size-3.5" />,
      onSelect: handleQuote,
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

  const extraActionRow =
    actionableRow ??
    (delivery?.command ? (
      <div
        data-ws-actionable="takeover"
        className="mt-1 flex max-w-full flex-wrap items-center justify-end gap-1.5 rounded-[10px] border border-line bg-[var(--ws-raised,var(--surface))] px-3 py-1.5 text-[12px] text-fg-2"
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
        className="mt-1 flex items-center justify-end gap-1.5 rounded-[10px] bg-danger-soft/80 px-3 py-1.5 text-[12px] text-danger"
      >
        <CircleAlert className="size-3.5 shrink-0" />
        <span>{delivery.reason || t.ws.stage.failed}</span>
      </div>
    ) : delivery?.stage === 'expired' ? (
      <div
        data-ws-actionable="expired"
        className="mt-1 flex items-center justify-end gap-1.5 rounded-[10px] bg-wait-soft/80 px-3 py-1.5 text-[12px] text-wait"
      >
        <TriangleAlert className="size-3.5 shrink-0" />
        <span>{t.ws.expiredShort}</span>
      </div>
    ) : null)

  return (
    <div data-ws-turn={turnId} className={tightTop ? 'mt-1.5' : 'mt-5 first:mt-0'}>
      <div
        data-entry={entryId}
        data-ws-msg="user"
        data-ws-group-pos={groupPos}
        className={cx(
          'group/msg flex flex-col items-end',
          highlight && 'rounded-[14px] ring-2 ring-accent/55 ring-offset-4 ring-offset-[var(--ws-canvas,var(--bg))]',
        )}
      >
      <div className="flex w-full items-end justify-end gap-0.5">
        {!showMeta && (
          <div className="hidden shrink-0 max-sm:inline-flex pointer-coarse:inline-flex">
            <Menu
              open={touchMenuOpen}
              onOpenChange={setTouchMenuOpen}
              align="end"
              width="min-w-[184px]"
              trigger={
                <button
                  type="button"
                  aria-label={`${t.ws.moreActions} · ${localClockHM(at)}`}
                  data-ws-msg-more={entryId}
                  className="inline-flex size-11 items-center justify-center rounded-[10px] text-fg-3/70 transition-colors hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
                >
                  <MoreHorizontal aria-hidden className="size-4" />
                </button>
              }
              items={touchItems}
            />
          </div>
        )}

        <div
          className={cx(
            'relative flex items-center justify-end sm:max-w-[78%]',
            showMeta ? 'max-w-[92%]' : 'max-w-[calc(100%-48px)]',
          )}
        >
          {/* 非末尾合并气泡（无底部元信息行）的桌面快捷操作贴齐气泡左下角，避免悬空在气泡正中 */}
          {hasDesktopActions && !showMeta && (
            <div
              data-ws-msg-actions=""
              className="pointer-events-none absolute right-full bottom-0.5 hidden items-center gap-0.5 pr-1.5 opacity-0 transition-opacity duration-120 group-focus-within/msg:pointer-events-auto group-focus-within/msg:opacity-100 group-hover/msg:pointer-events-auto group-hover/msg:opacity-100 sm:flex pointer-coarse:hidden"
            >
              {text && (
                <Tip content={copied ? t.ws.copiedShort : t.common.copy}>
                  <button
                    type="button"
                    aria-label={copied ? t.ws.copiedShort : t.common.copy}
                    onClick={() => void doCopy(text)}
                    className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
                  >
                    {copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
                  </button>
                </Tip>
              )}
              {handleQuote && text && (
                <Tip content={t.ws.quoteAction}>
                  <button
                    type="button"
                    aria-label={t.ws.quoteAction}
                    onClick={handleQuote}
                    className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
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
                    className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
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
              <DeliveryStatusPopover
                at={at}
                deliveredAt={deliveredAt}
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
            className={cx(
              'ws-user-bubble w-fit max-w-full rounded-[18px] rounded-br-[6px] px-4 py-2.5 text-[15px] leading-[1.64] break-words text-fg transition-opacity duration-200 select-text',
              optimisticState === 'sending' && 'opacity-75',
              delivery?.status === 'closed' && 'opacity-55 line-through decoration-fg-3/60',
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
              <div className="mt-2">
                <Thumbs files={files} size="sm" />
              </div>
            )}
          </div>
        </div>
      </div>

      {showMeta && (
        <div
          data-ws-msg-meta=""
          className="mt-1 flex items-center justify-end gap-1.5 text-[11.5px] leading-4 text-fg-3"
        >
          {/* 触屏/窄屏操作入口同样归位到气泡右下方元信息行，与时间按钮共享 items-start pt-1 + h-5 内面基线对齐，保持完整 44×44 热区 */}
          <div className="hidden shrink-0 max-sm:inline-flex pointer-coarse:inline-flex">
            <Menu
              open={touchMenuOpen}
              onOpenChange={setTouchMenuOpen}
              align="end"
              width="min-w-[184px]"
              trigger={
                <button
                  type="button"
                  aria-label={`${t.ws.moreActions} · ${localClockHM(at)}`}
                  data-ws-msg-more={entryId}
                  className="group/um inline-flex size-11 items-start justify-center bg-transparent pt-1 text-fg-3/75 outline-none"
                >
                  <span className="inline-flex h-5 items-center justify-center rounded-[6px] px-1.5 transition-colors group-hover/um:bg-wash-2 group-hover/um:text-fg group-focus-visible/um:ring-2 group-focus-visible/um:ring-(--ring)">
                    <MoreHorizontal aria-hidden className="size-3.5" />
                  </span>
                </button>
              }
              items={touchItems}
            />
          </div>
          {/* 桌面快捷操作收拢到气泡右下方元信息行，与时间戳安静并排（悬停/聚焦显现，不浮在气泡左侧半空） */}
          {hasDesktopActions && (
            <div
              data-ws-msg-actions=""
              className="pointer-events-none hidden items-center gap-0.5 opacity-0 transition-opacity duration-120 group-focus-within/msg:pointer-events-auto group-focus-within/msg:opacity-100 group-hover/msg:pointer-events-auto group-hover/msg:opacity-100 sm:flex pointer-coarse:hidden"
            >
              {text && (
                <Tip content={copied ? t.ws.copiedShort : t.common.copy}>
                  <button
                    type="button"
                    aria-label={copied ? t.ws.copiedShort : t.common.copy}
                    onClick={() => void doCopy(text)}
                    className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
                  >
                    {copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
                  </button>
                </Tip>
              )}
              {handleQuote && text && (
                <Tip content={t.ws.quoteAction}>
                  <button
                    type="button"
                    aria-label={t.ws.quoteAction}
                    onClick={handleQuote}
                    className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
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
                    className="flex size-6 items-center justify-center rounded-[6px] text-fg-3 transition-colors duration-100 hover:bg-wash-2 hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none"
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
            </div>
          )}
          <DeliveryStatusPopover
            at={at}
            deliveredAt={deliveredAt}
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

      {!showMeta && !desktop && statusOpen && (
        <div className="flex justify-end">
          <DeliveryStatusPopover
            at={at}
            deliveredAt={deliveredAt}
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
    </div>
  )
})

// 排队消息编辑/撤回组件：行外草稿存储 + baseVersion/原附件锁定 + 剪贴板失败不丢草稿（#03 / #06 / A1 / A2）
export function QueuedMessageItem({
  sessionKey,
  item,
  highlight,
  onQuote,
  onMoveToComposer,
  onAfterMutate,
}: {
  sessionKey: string
  item: TurnItem
  highlight?: boolean
  onQuote: (q: QuoteRef) => void
  onMoveToComposer?: (text: string) => void
  onAfterMutate: () => void
}) {
  const { editQueuedMessage, withdrawQueuedMessage } = useActions()
  const confirm = useConfirm()
  const [copiedDraft, copyDraft] = useCopyFlash()
  const editSnap = useQueuedEditDraft(sessionKey, item.id)
  const draftText = editSnap?.draftText ?? ''
  const [conflictErr, setConflictErr] = useState<string | null>(null)
  const [copyFailed, setCopyFailed] = useState(false)
  const [savingEditId, setSavingEditId] = useState<string | null>(null)
  const saving = savingEditId !== null && savingEditId === editSnap?.editId
  const [withdrawing, wrapWithdraw] = useBusy()

  const dl = item.delivery
  const liveMutable = !!dl?.mutable && dl.status !== 'closed' && dl.status !== 'delivered'
  const liveVersion = dl?.version ?? item.version ?? 1
  const liveText = item.text ?? ''
  const liveFiles = item.files ?? []

  const startEdit = () => {
    startQueuedEdit({
      sessionKey,
      messageId: item.id,
      baseVersion: liveVersion,
      originalText: liveText,
      originalFiles: [...liveFiles],
      draftText: liveText,
    })
    setConflictErr(null)
    setCopyFailed(false)
  }

  const closeEdit = () => {
    clearQueuedEdit(sessionKey, item.id)
    setConflictErr(null)
    setCopyFailed(false)
  }

  const submitWithVersion = (expectedVersion: number) => {
    if (!editSnap || savingEditId === editSnap.editId) return
    const submittedEditId = editSnap.editId
    const submittedRevision = editSnap.revision
    const submittedFiles = [...editSnap.originalFiles]
    const next = draftText.trim()
    if (!next && submittedFiles.length === 0) return
    setConflictErr(null)
    setSavingEditId(submittedEditId)
    void (async () => {
      try {
        const res = await editQueuedMessage(sessionKey, item.id, {
          comment: next,
          expected_version: expectedVersion,
          client_request_id: makeClientRequestId(),
        })
        if (res) {
          const nextVersion = res.delivery?.version ?? expectedVersion + 1
          // V3 #01 / P0-01：按独立编辑生命周期 ID 与修订号确认保存，旧回执绝不清除或修改新草稿
          commitQueuedEditSave(
            sessionKey,
            item.id,
            submittedEditId,
            submittedRevision,
            nextVersion,
            next,
            submittedFiles,
          )
          if (getQueuedEditDraft(sessionKey, item.id)?.editId === submittedEditId) {
            setConflictErr(null)
            setCopyFailed(false)
          }
          onAfterMutate()
        } else {
          if (getQueuedEditDraft(sessionKey, item.id)?.editId === submittedEditId) {
            setConflictErr(t.ws.editConflictTitle)
          }
          onAfterMutate()
        }
      } finally {
        setSavingEditId((cur) => (cur === submittedEditId ? null : cur))
      }
    })()
  }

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
        expected_version: liveVersion,
        client_request_id: makeClientRequestId(),
      })
      if (res) {
        closeEdit()
        onAfterMutate()
      }
    })
  }

  const handleCopyAndAdopt = async () => {
    if (draftText.trim()) {
      const ok = await copyDraft(draftText)
      if (!ok) {
        // A2：剪贴板拒绝时绝不退出编辑、绝不清草稿，留在原位允许手工选中或转入输入框
        setCopyFailed(true)
        return
      }
    }
    closeEdit()
  }

  const handleCopyOnly = async () => {
    if (!draftText.trim()) return
    const ok = await copyDraft(draftText)
    if (!ok) setCopyFailed(true)
    else setCopyFailed(false)
  }

  if (editSnap) {
    const claimedWhileEditing = !liveMutable
    const versionDrifted = liveMutable && liveVersion !== editSnap.baseVersion
    const hasKeptFiles = editSnap.originalFiles.length > 0
    const canSave = !claimedWhileEditing && !versionDrifted && (draftText.trim().length > 0 || hasKeptFiles)

    return (
      <div
        data-entry={item.id}
        data-queued-editing={item.id}
        data-edit-id={editSnap.editId}
        data-edit-base-version={editSnap.baseVersion}
        data-edit-live-version={liveVersion}
        className="ws-composer-shell mt-4 ml-auto w-full max-w-[78%] rounded-[16px] p-3.5 max-sm:max-w-[94%]"
      >
        {claimedWhileEditing && (
          <div
            data-queued-edit-claimed=""
            className="mb-2.5 rounded-[10px] border border-wait/35 bg-wait-soft/75 px-3 py-2 text-[12.5px] text-fg-2"
          >
            {t.ws.editClaimedReadonly}
          </div>
        )}

        {versionDrifted && (
          <div
            data-queued-edit-conflict=""
            className="mb-2.5 space-y-2 rounded-[10px] border border-wait/40 bg-wait-soft/65 p-3 text-[12.5px]"
          >
            <div className="font-semibold text-wait">{`${t.ws.editConflictTitle}（v${editSnap.baseVersion} → v${liveVersion}）`}</div>
            <div className="space-y-1">
              <div className="text-[11.5px] font-medium text-fg-3">{t.ws.editConflictServer}</div>
              <div
                data-conflict-server-text=""
                className="rounded-[8px] border border-line bg-[var(--ws-raised,var(--surface))] px-2.5 py-1.5 whitespace-pre-wrap text-fg select-text"
              >
                {liveText || (liveFiles.length ? t.ws.attachedFilesKeep(liveFiles.length) : '-')}
              </div>
            </div>
            <div className="space-y-1">
              <div className="text-[11.5px] font-medium text-fg-3">{t.ws.editConflictMine}</div>
              <div
                data-conflict-local-text=""
                className="rounded-[8px] border border-line bg-[var(--ws-raised,var(--surface))] px-2.5 py-1.5 whitespace-pre-wrap text-fg select-text"
              >
                {draftText || (hasKeptFiles ? t.ws.attachedFilesKeep(editSnap.originalFiles.length) : '-')}
              </div>
            </div>
            <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
              <WsButton
                size="compact"
                variant="secondary"
                data-conflict-adopt-server=""
                onClick={() => void handleCopyAndAdopt()}
              >
                {t.ws.editConflictKeepServer}
              </WsButton>
              {onMoveToComposer && draftText.trim() && (
                <WsButton
                  size="compact"
                  variant="soft"
                  data-conflict-move-input=""
                  onClick={() => {
                    onMoveToComposer(draftText)
                    closeEdit()
                  }}
                >
                  {t.ws.moveToInput}
                </WsButton>
              )}
              <WsButton
                size="compact"
                variant="primary"
                loading={saving}
                disabled={!draftText.trim() && !hasKeptFiles}
                data-conflict-force-save=""
                onClick={() => submitWithVersion(liveVersion)}
              >
                {t.ws.editConflictOverwrite}
              </WsButton>
            </div>
          </div>
        )}

        {copyFailed && (
          <div
            data-queued-copy-failed=""
            className="mb-2.5 flex flex-wrap items-center justify-between gap-2 rounded-[10px] border border-danger/35 bg-danger-soft/75 px-3 py-2 text-[12px] text-danger"
          >
            <span>{t.ws.copyFailedKeep}</span>
            <WsButton size="compact" variant="ghost" data-conflict-discard-draft="" onClick={closeEdit}>
              {t.ws.discardDraft}
            </WsButton>
          </div>
        )}

        {conflictErr && !versionDrifted && !claimedWhileEditing && (
          <div className="mb-2 text-[12px] text-danger">{conflictErr}</div>
        )}

        <textarea
          value={draftText}
          readOnly={claimedWhileEditing || saving}
          onChange={(e) => {
            if (saving || claimedWhileEditing) return
            setCopyFailed(false)
            updateQueuedEditText(sessionKey, item.id, e.target.value)
          }}
          rows={3}
          data-queued-edit-textarea=""
          className="w-full resize-y rounded-[10px] border border-line bg-[var(--ws-canvas,var(--bg))] px-3 py-2 text-[14.5px] leading-relaxed text-fg focus:border-accent focus:outline-none read-only:opacity-85 select-text"
        />

        {hasKeptFiles && (
          <div data-queued-edit-files="" className="mt-2 space-y-1">
            <div className="inline-flex items-center gap-1 text-[11.5px] text-fg-3">
              <Paperclip className="size-3" />
              <span>{t.ws.attachedFilesKeep(editSnap.originalFiles.length)}</span>
            </div>
            <Thumbs files={editSnap.originalFiles} size="sm" />
          </div>
        )}

        <div className="mt-2.5 flex flex-wrap items-center justify-end gap-2">
          {claimedWhileEditing ? (
            <>
              {draftText.trim() && (
                <WsButton
                  size="md"
                  variant="soft"
                  data-queued-copy-draft=""
                  icon={copiedDraft ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
                  onClick={() => void handleCopyOnly()}
                >
                  {copiedDraft ? t.ws.copiedShort : t.ws.copyDraft}
                </WsButton>
              )}
              {onMoveToComposer && draftText.trim() && (
                <WsButton
                  size="md"
                  variant="secondary"
                  data-queued-move-input=""
                  onClick={() => {
                    onMoveToComposer(draftText)
                    closeEdit()
                  }}
                >
                  {t.ws.moveToInput}
                </WsButton>
              )}
              <WsButton size="md" variant="ghost" data-queued-discard-draft="" onClick={closeEdit}>
                {t.ws.discardDraft}
              </WsButton>
            </>
          ) : (
            <>
              <WsButton size="md" variant="ghost" onClick={closeEdit}>
                {t.ws.editCancel}
              </WsButton>
              {!versionDrifted && (
                <WsButton
                  size="md"
                  variant="primary"
                  loading={saving}
                  disabled={!canSave}
                  data-queued-edit-save=""
                  onClick={() => submitWithVersion(editSnap.baseVersion)}
                >
                  {t.ws.editSave}
                </WsButton>
              )}
            </>
          )}
        </div>
      </div>
    )
  }

  return (
    <UserMessageBubble
      entryId={item.id}
      text={liveText}
      web
      at={item.at}
      files={liveFiles}
      quote={item.quote}
      delivery={dl}
      highlight={highlight}
      onQuote={() => onQuote({ id: item.id, role: 'user', preview: liveText })}
      onEdit={liveMutable ? startEdit : undefined}
      onWithdraw={liveMutable ? () => void doWithdraw() : undefined}
      withdrawing={withdrawing}
    />
  )
}

// A1 / A2：当待送消息在编辑期间离开 pending（送达进入 turn.inbox 或被撤回）时，独立保留用户未保存草稿的恢复卡片
export function OrphanedEditDraftCard({
  draft,
  delivered,
  canMoveToComposer = true,
  onMoveToComposer,
  onDiscard,
}: {
  draft: QueuedEditDraft
  delivered: boolean
  canMoveToComposer?: boolean
  onMoveToComposer: (text: string) => boolean | void
  onDiscard: () => void
}) {
  const [copied, doCopy] = useCopyFlash()
  const [copyFailed, setCopyFailed] = useState(false)

  const handleCopy = async () => {
    const ok = await doCopy(draft.draftText)
    if (!ok) setCopyFailed(true)
    else setCopyFailed(false)
  }

  return (
    <div
      data-ws-orphaned-draft={draft.messageId}
      className="ws-composer-shell rounded-[14px] border border-wait/40 p-3 text-[12.5px]"
    >
      <div className="mb-1.5 flex items-center gap-1.5 font-medium text-wait">
        <TriangleAlert aria-hidden className="size-3.5 shrink-0" />
        <span>{delivered ? t.ws.orphanedDelivered : t.ws.orphanedChanged}</span>
      </div>
      {copyFailed && (
        <div data-orphaned-copy-failed="" className="mb-1.5 text-[12px] text-danger">
          {t.ws.copyFailedKeep}
        </div>
      )}
      <textarea
        readOnly
        value={draft.draftText}
        rows={Math.min(4, Math.max(2, draft.draftText.split('\n').length))}
        data-orphaned-draft-text=""
        className="w-full resize-y rounded-[8px] border border-line bg-[var(--ws-canvas,var(--bg))] px-2.5 py-1.5 text-[13.5px] leading-relaxed text-fg select-text focus:outline-none"
      />
      {draft.originalFiles.length > 0 && (
        <div className="mt-1.5">
          <Thumbs files={draft.originalFiles} size="sm" />
        </div>
      )}
      <div className="mt-2 flex flex-wrap items-center justify-end gap-1.5">
        {draft.draftText.trim() && (
          <WsButton
            size="compact"
            variant="soft"
            data-orphaned-copy-draft=""
            icon={copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
            onClick={() => void handleCopy()}
          >
            {copied ? t.ws.copiedShort : t.ws.copyDraft}
          </WsButton>
        )}
        {draft.draftText.trim() && canMoveToComposer && (
          <WsButton
            size="compact"
            variant="secondary"
            data-orphaned-move-input=""
            onClick={() => {
              const moved = onMoveToComposer(draft.draftText)
              if (moved !== false) onDiscard()
            }}
          >
            {t.ws.moveToInput}
          </WsButton>
        )}
        <WsButton size="compact" variant="ghost" data-orphaned-discard="" onClick={onDiscard}>
          {t.ws.discardDraft}
        </WsButton>
      </div>
    </div>
  )
}

export function OptimisticMessageRow({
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
        className="mt-1 flex flex-wrap items-center justify-end gap-2 rounded-[10px] bg-wait-soft/80 px-3 py-1.5 text-[12px] text-wait"
      >
        <span>{t.ws.timeoutHint}</span>
        <WsButton
          size="compact"
          variant="soft"
          loading={checking}
          icon={<RefreshCw className="!size-3.5" />}
          data-ws-check-status=""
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
          className="text-fg-3 hover:text-fg max-sm:min-h-[44px] max-sm:min-w-[44px] max-sm:px-2 pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px]"
        >
          {t.ws.discardFailed}
        </button>
      </div>
    ) : entry.state === 'failed' ? (
      <div
        data-ws-actionable="failed"
        className="mt-1 flex flex-wrap items-center justify-end gap-2 rounded-[10px] bg-danger-soft/80 px-3 py-1.5 text-[12px] text-danger"
      >
        <span>{entry.error || t.ws.stage.failed}</span>
        <WsButton
          size="compact"
          variant="soft"
          icon={<RotateCcw className="!size-3.5" />}
          data-ws-retry-send=""
          onClick={() => void onRetry(entry)}
        >
          {t.ws.retrySend}
        </WsButton>
        <button
          type="button"
          aria-label={t.ws.discardFailed}
          onClick={() => onDiscard(entry.clientRequestId)}
          className="inline-flex items-center justify-center gap-0.5 text-fg-3 hover:text-fg max-sm:min-h-[44px] max-sm:min-w-[44px] max-sm:px-2 pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px]"
        >
          <Trash2 className="size-3.5" />
          {t.ws.discardFailed}
        </button>
      </div>
    ) : null

  return (
    <UserMessageBubble
      entryId={entry.serverId || `opt:${entry.clientRequestId}`}
      text={entry.text}
      web
      at={entry.at}
      files={entry.files}
      quote={entry.quote}
      delivery={entry.delivery}
      optimisticState={entry.state}
      optimisticError={entry.error}
      actionableRow={actionableRow}
    />
  )
}

export function PendingDecisionCard({
  entryId,
  turnId,
  decCode,
  question,
  highlight,
  onOpen,
}: {
  entryId: string
  turnId?: string
  decCode: string
  question: string
  highlight?: boolean
  onOpen: () => void
}) {
  return (
    <div data-ws-turn={turnId} className="mt-4">
      <div
        data-entry={entryId}
        data-ws-pending-decision={decCode}
        className={cx(
          'flex flex-col gap-2.5 rounded-[14px] border border-reply/30 bg-reply-soft/75 px-4 py-3 sm:flex-row sm:items-center sm:gap-3',
          highlight && 'ring-2 ring-accent/55 ring-offset-2 ring-offset-[var(--ws-canvas,var(--bg))]',
        )}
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
    </div>
  )
}

export function BoundaryEventCard({
  block,
  models,
  decisionsByCode,
  highlight,
  onOpenAsk,
}: {
  block: Extract<ConversationBlock, { kind: 'boundary_card' }>
  models: Record<string, string>
  decisionsByCode: ReadonlyMap<string, string>
  highlight?: boolean
  onOpenAsk: (askKey: string) => void
}) {
  const it = block.item
  if (it.kind === 'raise' && it.dec && it.dec_status === 'pending' && !it.note) {
    return (
      <PendingDecisionCard
        entryId={it.id}
        turnId={block.turnId}
        decCode={it.dec}
        question={decisionsByCode.get(it.dec) || it.dec_title || it.text || it.dec}
        highlight={highlight}
        onOpen={() => onOpenAsk(`d:${it.dec}`)}
      />
    )
  }
  return (
    <div data-ws-turn={block.turnId} data-ws-urgent={block.turnId} className="mt-4">
      <div
        data-entry={it.id}
        className={cx(
          'rounded-[12px] border border-line/75 bg-[var(--ws-raised,var(--surface))] px-3.5 py-2 text-[13px]',
          it.kind === 'ask' && 'border-reply/30 bg-reply-soft/45',
          highlight && 'ring-2 ring-accent/55 ring-offset-2 ring-offset-[var(--ws-canvas,var(--bg))]',
        )}
      >
        <ItemNode x={it} models={models} now={Date.now()} />
      </div>
    </div>
  )
}

function previewSnippet(s: string, max = 20): string {
  const line = s.trim().split('\n')[0] ?? ''
  return line.length > max ? `${line.slice(0, max)}…` : line
}

function AssistantTimestampPopover({
  groupClock,
  groupFullTs,
  items,
}: {
  groupClock: string
  groupFullTs: string
  items: { key: string; at: string; preview: string }[]
}) {
  const [open, setOpen] = useState(false)
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger asChild>
        <button
          type="button"
          data-ws-group-time=""
          title={groupFullTs}
          aria-label={groupFullTs}
          className="group/tm inline-flex items-center justify-center bg-transparent p-0 font-mono text-[11.5px] text-fg-3/90 tabular outline-none max-sm:min-h-[44px] max-sm:min-w-[44px] pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px]"
        >
          <span className="inline-flex h-6 items-center rounded-[6px] px-1 transition-colors group-hover/tm:bg-wash-2 group-hover/tm:text-fg-2 group-focus-visible/tm:ring-2 group-focus-visible/tm:ring-(--ring)">
            {groupClock}
          </span>
        </button>
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          side="top"
          align="start"
          sideOffset={6}
          collisionPadding={10}
          data-ws-group-time-popover=""
          className="z-50 max-h-[min(360px,var(--radix-popover-content-available-height))] w-[min(320px,calc(100vw-24px))] overflow-y-auto overscroll-contain rounded-[12px] border border-line-strong/80 bg-[var(--ws-raised,var(--surface))] p-3 text-[12px] leading-relaxed text-fg shadow-lg outline-none"
        >
          <div className="font-mono text-[12px] text-fg tabular">{groupFullTs}</div>
          {items.length > 1 && (
            <div className="mt-2 space-y-1 border-t border-line/70 pt-2">
              <div className="text-[11px] font-medium text-fg-3">{t.ws.singleItemTimes}</div>
              {items.map((it, idx) => (
                <div key={it.key} className="flex items-baseline justify-between gap-2 text-[11.5px]">
                  <span className="min-w-0 truncate text-fg-2">{`${idx + 1}. ${it.preview}`}</span>
                  <span className="shrink-0 font-mono text-fg-3 tabular">{formatFullTimestampWithZone(it.at)}</span>
                </div>
              ))}
            </div>
          )}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
}

// 助手视觉回复组：连续同源进展/工具胶囊/短答共享一次顶部身份与安静组尾操作栏（390px 三句短答总高 <= 160px）
export const AssistantGroupBlock = memo(function AssistantGroupBlock({
  group,
  who,
  models,
  searchQuery,
  searchSessionKey,
  locateId,
  activeHitEntryId,
  activeRowId,
  tempExpandedProcesses,
  tempExpandEarly,
  allowRightPeek,
  onClearTempProcess,
  onQuote,
  onLockAnchor,
}: {
  group: Extract<ConversationBlock, { kind: 'assistant_group' }>
  who: string
  models: Record<string, string>
  searchQuery: string
  searchSessionKey?: string | number
  locateId: string | null
  activeHitEntryId: string | null
  activeRowId?: string | null
  tempExpandedProcesses: ReadonlySet<string>
  tempExpandEarly: boolean
  allowRightPeek?: boolean
  onClearTempProcess: (anchorKey: string) => void
  onQuote: (q: QuoteRef) => void
  onLockAnchor: (el: HTMLElement | null) => void
}) {
  const [groupCopied, copyGroup] = useCopyFlash()
  const [moreOpen, setMoreOpen] = useState(false)
  const [earlyExpanded, setEarlyExpanded] = useState(false)
  const earlyBtnRef = useRef<HTMLButtonElement>(null)

  const earlyKeySet = new Set(group.earlyFoldKeys)
  const showEarly = earlyExpanded || tempExpandEarly
  const hasFoldedEarly = !showEarly && earlyKeySet.size > 0
  let renderedEarlyToggle = false

  const finalOrNoteItems = group.items.filter(
    (it): it is Extract<AssistantGroupItem, { kind: 'final' | 'note' }> =>
      it.kind === 'final' || it.kind === 'note',
  )
  const hasMultipleFinals = finalOrNoteItems.length > 1
  const groupClock = localClockHM(group.endAt || group.at)
  const groupFullTs = formatFullTimestampWithZone(group.endAt || group.at)
  const quoteLabel = hasMultipleFinals ? t.ws.quoteLastAction : t.ws.quoteAction
  const perItemTimes = finalOrNoteItems.map((it) => ({
    key: it.key,
    at: it.kind === 'final' ? it.msg.at : it.note.at,
    preview: previewSnippet(it.kind === 'final' ? it.msg.text : it.note.text, 16),
  }))

  // 组尾「更多」菜单：始终保留整组复制/引用，多条短答时保留每一条的独立复制、引用与各自时间（#25）
  const moreItems: MenuItem[] = []
  if (group.primaryCopyText) {
    moreItems.push({
      label: groupCopied ? t.ws.copiedShort : hasMultipleFinals ? t.ws.copyGroupBody : t.ws.copyBody,
      icon: groupCopied ? <Check className="size-4 text-run" /> : <Copy className="size-4" />,
      onSelect: () => void copyGroup(group.primaryCopyText),
    })
  }
  if (group.primaryQuoteRef) {
    const q = group.primaryQuoteRef
    moreItems.push({
      label: quoteLabel,
      icon: <Quote className="size-4" />,
      onSelect: () => onQuote(q),
    })
  }
  if (hasMultipleFinals) {
    moreItems.push({ type: 'separator' })
    moreItems.push({ type: 'label', label: '单条操作' })
    finalOrNoteItems.forEach((it, idx) => {
      const text = it.kind === 'final' ? it.msg.text : it.note.text
      const at = it.kind === 'final' ? it.msg.at : it.note.at
      const itemClock = localClockHM(at)
      const labelPrefix = `${idx + 1}. ${previewSnippet(text, 16)}`
      moreItems.push({
        label: `${t.ws.copySingleBody}：${labelPrefix}`,
        hint: itemClock || undefined,
        icon: <Copy className="size-3.5" />,
        onSelect: async () => {
          if (await copyText(text)) toast.success(t.ws.copiedBody)
        },
      })
      moreItems.push({
        label: `${t.ws.quoteSingleBody}：${labelPrefix}`,
        hint: itemClock || undefined,
        icon: <Quote className="size-3.5" />,
        onSelect: () => onQuote({ id: it.entryId, role: 'assistant', preview: text }),
      })
    })
  }

  // 纯工具过程组不挂空时间戳尾栏；有正式回复或公开进展正文时才展示干净组尾工具栏
  const showFooter =
    group.finalEntryIds.length > 0 ||
    (!group.isRunning && Boolean(group.primaryCopyText))

  return (
    <section
      data-ws-assistant-group={group.key}
      data-ws-turn={group.turnId}
      data-ws-turn-key={group.turnKey}
      className="group/ag mt-3.5 first:mt-0 sm:mt-4"
    >
      {/* 顶栏已常驻会话头像与名称，对话正文流不再每组重复打印会话名 */}
      {/* 组内条目按真实交错顺序呈现：进展（完整 Markdown） / 轻中性工具胶囊 / 正式答复 */}
      <div className="space-y-1 sm:space-y-1.5">
        {group.items.map((item) => {
          // B1 / §3：已结束轮次的较早进展与对应过程一起柔和折叠，未结束（含等待授权）绝不折叠
          if (hasFoldedEarly && earlyKeySet.has(item.key)) {
            if (renderedEarlyToggle) return null
            renderedEarlyToggle = true
            return (
              <div key={`early-toggle:${group.key}`} className="py-0.5">
                <button
                  ref={earlyBtnRef}
                  type="button"
                  data-ws-earlier-progress=""
                  aria-expanded={false}
                  onClick={() => {
                    onLockAnchor(earlyBtnRef.current)
                    setEarlyExpanded(true)
                  }}
                  className="inline-flex min-h-[28px] items-center gap-1 rounded-[8px] px-2 -ml-2 text-[12.5px] font-medium text-fg-3 transition-colors hover:bg-wash hover:text-fg-2 focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
                >
                  <ChevronRight aria-hidden className="size-3.5 shrink-0" />
                  <span>{t.ws.earlierWork(group.earlyCommentaryCount, group.earlyToolCount)}</span>
                </button>
              </div>
            )
          }

          if (item.kind === 'commentary') {
            const isHit = locateId === item.entryId || activeHitEntryId === item.entryId
            return (
              <div
                key={item.key}
                data-entry={item.entryId}
                data-ws-msg="commentary"
                className={cx(
                  'min-w-0',
                  isHit && '-mx-2 rounded-[10px] bg-lit/40 px-2 py-1 ring-1 ring-accent/50',
                )}
              >
                <Md
                  text={item.msg.text}
                  className="ws-prose ws-prose-commentary"
                  richCode
                  refVariant="plain"
                  searchHighlight={isHit ? searchQuery : undefined}
                  searchSessionKey={isHit ? searchSessionKey : undefined}
                />
              </div>
            )
          }

          if (item.kind === 'process') {
            const isTemp = tempExpandedProcesses.has(item.anchorKey)
            const isHit = locateId === item.anchorKey || activeHitEntryId === item.anchorKey
            return (
              <div key={item.key}>
                <ToolCapsuleBlock
                  block={item.block}
                  models={models}
                  searchQuery={searchQuery}
                  locateId={locateId}
                  activeRowId={activeRowId}
                  tempExpanded={isTemp}
                  highlighted={isHit}
                  isRunning={group.isRunning && item === group.items[group.items.length - 1]}
                  allowRightPeek={allowRightPeek}
                  onClearTempExpand={onClearTempProcess}
                  onLockAnchor={onLockAnchor}
                />
              </div>
            )
          }

          if (item.kind === 'note') {
            const isHit = locateId === item.entryId || activeHitEntryId === item.entryId
            return (
              <div
                key={item.key}
                data-entry={item.entryId}
                data-reply-to={item.replyTo}
                data-ws-msg="note"
                className={cx(
                  'min-w-0',
                  isHit && '-mx-2 rounded-[10px] bg-lit/40 px-2 py-1 ring-1 ring-accent/50',
                )}
              >
                <Md
                  text={item.note.text}
                  className="ws-prose"
                  richCode
                  refVariant="plain"
                  searchHighlight={isHit ? searchQuery : undefined}
                  searchSessionKey={isHit ? searchSessionKey : undefined}
                />
              </div>
            )
          }

          // item.kind === 'final'
          const isHit = locateId === item.entryId || activeHitEntryId === item.entryId
          return (
            <div
              key={item.key}
              data-entry={item.entryId}
              data-ws-msg="assistant"
              className={cx(
                'min-w-0',
                isHit && '-mx-2 rounded-[10px] bg-lit/40 px-2 py-1 ring-1 ring-accent/50',
              )}
            >
              <Md
                text={item.msg.text}
                className="ws-prose"
                richCode
                refVariant="plain"
                searchHighlight={isHit ? searchQuery : undefined}
                searchSessionKey={isHit ? searchSessionKey : undefined}
              />
              {item.showBriefNote && (
                <p className="mt-1 text-[12px] text-fg-3">{t.turns.briefReply}</p>
              )}
            </div>
          )
        })}

        {earlyExpanded && !tempExpandEarly && earlyKeySet.size > 0 && (
          <div>
            <button
              type="button"
              data-ws-earlier-progress=""
              aria-expanded={true}
              onClick={() => {
                onLockAnchor(earlyBtnRef.current)
                setEarlyExpanded(false)
              }}
              className="inline-flex min-h-[26px] items-center gap-1 rounded-[8px] px-2 -ml-2 text-[12px] font-medium text-fg-3 transition-colors hover:bg-wash hover:text-fg-2 max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
            >
              <ChevronRight aria-hidden className="size-3.5 shrink-0 rotate-90" />
              <span>{t.ws.hideEarlierProgress}</span>
            </button>
          </div>
        )}
      </div>

      {/* 安静组尾工具栏：可点时间弹层 · 复制 · 引用 · 更多（触控热区 >= 44×44，无负 margin 重叠） */}
      {showFooter && (
        <div
          data-ws-group-footer=""
          className="mt-0.5 flex items-center gap-1 text-[12px] text-fg-3"
        >
          {groupClock && (
            <AssistantTimestampPopover
              groupClock={groupClock}
              groupFullTs={groupFullTs}
              items={perItemTimes}
            />
          )}

          {group.primaryCopyText && (
            <button
              type="button"
              data-copy-reply={group.turnId}
              aria-label={groupCopied ? t.ws.copiedShort : hasMultipleFinals ? t.ws.copyGroupBody : t.ws.copyBody}
              onClick={() => void copyGroup(group.primaryCopyText)}
              className="group/act inline-flex items-center justify-center bg-transparent p-0 text-fg-3 outline-none max-sm:min-h-[44px] max-sm:min-w-[44px] pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px]"
            >
              <span className="inline-flex h-6 items-center gap-1 rounded-[6px] px-1.5 text-[12px] transition-colors group-hover/act:bg-wash-2 group-hover/act:text-fg group-focus-visible/act:ring-2 group-focus-visible/act:ring-(--ring)">
                {groupCopied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
                <span className="hidden sm:inline">{groupCopied ? t.ws.copiedShort : t.common.copy}</span>
              </span>
            </button>
          )}

          {group.primaryQuoteRef && (
            <button
              type="button"
              data-quote-reply={group.turnId}
              aria-label={quoteLabel}
              onClick={() => onQuote(group.primaryQuoteRef!)}
              className="group/act hidden items-center justify-center bg-transparent p-0 text-fg-3 outline-none sm:inline-flex"
            >
              <span className="inline-flex h-6 items-center gap-1 rounded-[6px] px-1.5 text-[12px] transition-colors group-hover/act:bg-wash-2 group-hover/act:text-fg group-focus-visible/act:ring-2 group-focus-visible/act:ring-(--ring)">
                <Quote className="size-3.5" />
                <span>{quoteLabel}</span>
              </span>
            </button>
          )}

          {moreItems.length > 0 && (
            <Menu
              open={moreOpen}
              onOpenChange={setMoreOpen}
              align="start"
              width="min-w-[220px]"
              trigger={
                <button
                  type="button"
                  aria-label={`${who}${t.common.sep}${t.ws.moreActions}`}
                  data-ws-reply-more={group.turnId}
                  className="group/act inline-flex items-center justify-center bg-transparent p-0 text-fg-3 outline-none max-sm:min-h-[44px] max-sm:min-w-[44px] pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px]"
                >
                  <span className="inline-flex size-6 items-center justify-center rounded-[6px] transition-colors group-hover/act:bg-wash-2 group-hover/act:text-fg group-focus-visible/act:ring-2 group-focus-visible/act:ring-(--ring)">
                    <MoreHorizontal aria-hidden className="size-3.5" />
                  </span>
                </button>
              }
              items={moreItems}
            />
          )}
        </div>
      )}
    </section>
  )
})
