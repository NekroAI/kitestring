import { useEffect, useLayoutEffect, useRef, useState, type MutableRefObject, type ReactNode } from 'react'
import { ArrowUp, ClipboardList, Maximize2, Paperclip, Plus, Quote, Square, WifiOff, X } from 'lucide-react'
import { toast } from 'sonner'
import type { Session } from '../../api/client'
import { useRequirements } from '../../api/queries'
import { t } from '../../i18n'
import { canCancelSessionTurn } from '../../lib/toolPerm'
import { cx, useDesktop } from '../../lib/util'
import {
  composerShowsCapNotice,
  isDeviceOfflineCap,
  isTimeoutOrNetworkError,
  makeClientRequestId,
  resolveComposerSendAction,
  sanitizeClientQuote,
  type OptimisticSend,
  type QuoteRef,
  type WebDelivery,
} from '../../lib/workspace'
import { AttachZone, useUploading, type FileRef } from '../../ui/attach'
import { Textarea, Tip } from '../../ui/base'
import { Menu, type MenuItem } from '../../ui/overlay'
import { ReqGlyph } from '../../ui/refmark'
import { FullscreenEditor } from '../../mobile/components/FullscreenEditor'
import { shouldOfferFullscreenEdit, useComposerMaxHeight } from '../../mobile/composer/sizing'
import { useActions, useBusy } from '../actions'
import { useAssign } from '../assign'
import { useDraft } from '../draft'
import { canMessage } from '../messageBox'
import { WsContextRing } from './WsContextRing'
import { WsButton, WsIconButton } from './wsControls'

// 悬浮式会话工作区输入舱（参考 Codex / nexus-ai ChatBottomDock）：
// - 绝对定位悬浮于对话画布底部并配柔和半透明渐隐衬底（ws-bottom-scrim），彻底消除分块硬切；
// - 借助 ResizeObserver 将实测高度回传给对话流容器（padding-bottom），确保末条消息与滚动锚点始终稳定；
// - 取消「留到终端下一轮 / 本轮结束后送达」常驻提示条，正常投递语义静默落入发送按钮无障碍文案与提示；
// - 快捷键严格绑定在 Textarea 本身，聚焦 + / 全屏 / 停止 / 发送按钮按 Enter 绝不误发（#02）；
// - 320px 窄屏「停止本轮」收敛为标准 44×44 触控停止图标，彻底消除与全屏/上下文环热区重叠（B11）；
// - A5：目标占位与全屏标题固定携带 uniqueBadge，多设备同名会话永不混淆。

const rank: Record<string, number> = { P0: 0, P1: 1, P2: 2, P3: 3 }

function ComposerPlusMenu({
  s,
  onAttach,
  onNewReq,
}: {
  s: Session
  onAttach: () => void
  onNewReq: () => void
}) {
  const reqs = useRequirements()
  const assign = useAssign()
  const [open, setOpen] = useState(false)
  const givable = (reqs.data ?? [])
    .filter(
      (r) =>
        ['draft', 'ready', 'in_progress', 'blocked'].includes(r.status) &&
        r.stage_status !== 'locked' &&
        !(r.status === 'in_progress' && r.sessions.includes(s.key)) &&
        r.offered_to !== s.key,
    )
    .sort(
      (a, b) =>
        Number(b.project_id === s.project_id) - Number(a.project_id === s.project_id) ||
        (rank[a.priority] ?? 9) - (rank[b.priority] ?? 9) ||
        a.code.localeCompare(b.code, undefined, { numeric: true }),
    )

  const assignSubItems: MenuItem[] = [
    { label: t.turns.giveNew, icon: <Plus className="size-3.5" />, onSelect: onNewReq },
    ...(givable.length ? [{ type: 'separator' as const }, { type: 'label' as const, label: t.session.givePick }] : []),
    ...givable.slice(0, 30).map((r) => ({
      label: `${r.code} ${r.title}`,
      icon: <ReqGlyph status={r.status} />,
      hint: [t.reqStatus[r.status], r.priority, r.project_id !== s.project_id && r.project_name].filter(Boolean).join(t.common.sep),
      onSelect: () => void assign(r.code, s, { projectId: r.project_id, reselect: () => setOpen(true) }),
    })),
  ]

  const items: MenuItem[] = [
    {
      label: t.attach.add,
      icon: <Paperclip className="size-4" />,
      onSelect: onAttach,
    },
    {
      type: 'sub',
      label: t.ws.assignReqMenu,
      icon: <ClipboardList className="size-4" />,
      width: 'min-w-[280px]',
      items: assignSubItems,
    },
  ]

  return (
    <Menu
      align="start"
      width="min-w-[180px]"
      open={open}
      onOpenChange={setOpen}
      trigger={
        <span className="inline-flex shrink-0">
          <Tip content={t.ws.composerMore}>
            <WsIconButton
              alwaysTouchHit
              size="ctrl"
              variant="ghost"
              aria-label={t.ws.composerMore}
              data-ws-composer-plus=""
            >
              <Plus />
            </WsIconButton>
          </Tip>
        </span>
      }
      items={items}
    />
  )
}

export function WorkspaceComposer({
  s,
  who,
  instanceTag,
  targetBadge,
  quote,
  onClearQuote,
  onNewReq,
  onOptimisticSend,
  onSendConfirmed,
  onSendUnknown,
  onSendFailed,
  onOpenSuccessor,
  successorTitle,
  headerReserve,
  tight,
  liveStatusSlot,
  dockAbove,
  floatingAbove,
  floating = false,
  onHeightChange,
  fillTextRef,
}: {
  s: Session
  who: string
  /** 兼容旧调用方（优先使用 targetBadge）。 */
  instanceTag?: string
  /** A5：重名会话组保证唯一的短区分标识（如 #2abcd 或 上海-01）。 */
  targetBadge?: string
  quote: QuoteRef | null
  onClearQuote: () => void
  onNewReq: () => void
  onOptimisticSend: (entry: OptimisticSend) => void
  onSendConfirmed: (sessionKey: string, clientRequestId: string, ack?: { id?: string; delivery?: WebDelivery }) => void
  onSendUnknown: (sessionKey: string, clientRequestId: string) => void
  onSendFailed: (sessionKey: string, clientRequestId: string, error: string) => void
  onOpenSuccessor?: () => void
  successorTitle?: string
  headerReserve?: number
  tight?: boolean
  liveStatusSlot?: ReactNode
  /** V3 #02：持久占位附着面板（如孤儿草稿恢复卡），计入 dockRef 实测高度，确保正文留白与已读可见区绝不被遮挡。 */
  dockAbove?: ReactNode
  /** 置于输入舱正上方的瞬态悬浮浮标（如「回到最新」胶囊），不计入 dockRef 避免高度回环抖动。 */
  floatingAbove?: ReactNode
  /** 是否采用 Codex / nexus-ai 悬浮底栏模式（带底部渐隐衬底，无硬切分界线）。 */
  floating?: boolean
  /** 悬浮模式下将整个底栏实测高度回传给滚动区预留 padding-bottom。 */
  onHeightChange?: (height: number) => void
  /** A1 / V3 #04：允许外部将未保存的队列草稿安全填入当前会话输入框，仅当输入框真实可用并接收成功时返回 true。 */
  fillTextRef?: MutableRefObject<((incoming: string) => boolean) | null>
}) {
  const desktop = useDesktop()
  const { replySessionRaw, cancelSessionTurn } = useActions()
  const [cancelling, wrapCancel] = useBusy()
  const uploading = useUploading()
  const [expanded, setExpanded] = useState(false)
  const dockRef = useRef<HTMLDivElement>(null)
  const boxRef = useRef<HTMLTextAreaElement>(null)
  const attachTriggerRef = useRef<(() => void) | null>(null)

  const dr = useDraft<{ text: string; files: FileRef[] }>(`reply:${s.key}`, { text: '', files: [] })
  const { text, files } = dr.value
  const sessionKeyRef = useRef(s.key)
  useEffect(() => {
    sessionKeyRef.current = s.key
  }, [s.key])

  const cap = s.delivery_cap
  const canSend = cap ? cap.can_send : canMessage(s)

  // A1 / V3 #04：仅当当前会话可输入且输入框真实挂载时才接受移交并返回 true，只读态拒绝移交绝不销毁恢复卡
  useEffect(() => {
    if (!fillTextRef) return
    if (!canSend) {
      fillTextRef.current = null
      return
    }
    fillTextRef.current = (incoming: string) => {
      const clean = incoming.trim()
      if (!clean || !boxRef.current) return false
      const cur = dr.value.text
      const next = cur.trim() ? `${cur}\n${clean}` : clean
      dr.set({ text: next })
      window.requestAnimationFrame(() => boxRef.current?.focus())
      return true
    }
    return () => {
      fillTextRef.current = null
    }
  }, [fillTextRef, dr, canSend])

  // 悬浮模式只实测输入舱本体到容器底边的真实占高（含底部安全区/pb-4，刻意排除上方悬浮的「回到最新」胶囊，避免胶囊显隐 ↔ paddingBottom 形成死循环上下抖动），
  // 并设 2px 死区过滤实时耗时数字切换引发的亚像素微颤；手机端流式底栏无需额外底部留白。
  const lastReportedDockHRef = useRef(-1)
  const hasDockAbove = Boolean(dockAbove)
  const reportDockHeightRef = useRef<() => void>(() => {})

  useLayoutEffect(() => {
    if (!onHeightChange) return
    if (!floating) {
      reportDockHeightRef.current = () => {}
      lastReportedDockHRef.current = 0
      onHeightChange(0)
      return
    }
    const el = dockRef.current
    if (!el) return
    const report = () => {
      const dr = el.getBoundingClientRect()
      const sr = el.parentElement?.getBoundingClientRect()
      const h = Math.round(sr && sr.bottom > dr.top && dr.height > 0 ? sr.bottom - dr.top : dr.height)
      if (lastReportedDockHRef.current >= 0 && Math.abs(h - lastReportedDockHRef.current) < 2) return
      lastReportedDockHRef.current = h
      onHeightChange(h)
    }
    reportDockHeightRef.current = report
    report()
    if (typeof ResizeObserver === 'undefined')
      return () => {
        reportDockHeightRef.current = () => {}
        lastReportedDockHRef.current = -1
        onHeightChange(0)
      }
    const ro = new ResizeObserver(report)
    ro.observe(el)
    return () => {
      ro.disconnect()
      reportDockHeightRef.current = () => {}
      lastReportedDockHRef.current = -1
      onHeightChange(0)
    }
  }, [floating, onHeightChange, canSend])

  // 草稿恢复卡等附着面板显隐变化时立即同步重测一次，无需等待下一帧 ResizeObserver 回调
  useLayoutEffect(() => {
    if (floating) reportDockHeightRef.current()
  }, [floating, hasDockAbove])

  const canCancel = cap ? cap.can_cancel_turn : canCancelSessionTurn(s)
  const cleanQuote = sanitizeClientQuote(quote)
  const hasContent = (text.trim().length > 0 || files.length > 0) && canSend
  const canExpand = canSend && shouldOfferFullscreenEdit(text)

  // A5：占位与全屏标题均包含唯一目标区分标识（#短码 或 唯一设备/项目后缀）
  const badge = (targetBadge || instanceTag || '').trim()
  const targetLabel = badge
    ? badge.startsWith('#')
      ? `${who} ${badge}`
      : `${who}${t.common.sep}${badge}`
    : who

  const maxBoxH = useComposerMaxHeight({
    hasAttachments: files.length > 0 || !!cleanQuote,
    hasActionRow: true,
    hasToolsBar: true,
    headerReserve,
    compact: true,
  })
  const desktopMaxH = Math.min(240, typeof window !== 'undefined' ? Math.round(window.innerHeight * 0.3) : 220)

  const capLabel = cap?.label || ''
  const capReason = cap?.reason || ''
  const showCapNotice = composerShowsCapNotice(cap)
  const isOfflineDev = isDeviceOfflineCap(s)
  const capTip = [capReason, cap?.target_hint ? t.ws.sendTarget(cap.target_hint) : ''].filter(Boolean).join('\n')

  const sendActionKind = resolveComposerSendAction(cap)
  const sendActionLabel =
    sendActionKind === 'queue'
      ? t.ws.sendQueue
      : sendActionKind === 'save'
        ? t.ws.sendSave
        : t.turns.send
  const sendActionTip =
    sendActionKind === 'queue'
      ? t.ws.sendQueueTip
      : sendActionKind === 'save'
        ? (isOfflineDev && capLabel ? capLabel : t.ws.sendSaveTip)
        : t.turns.send

  const handleSend = async () => {
    if (!hasContent || uploading) return
    const targetKey = s.key
    const clientRequestId = makeClientRequestId()
    const payloadText = text
    const payloadFiles = [...files]
    const payloadQuote = cleanQuote ?? undefined

    setExpanded(false)
    dr.drop()
    onClearQuote()

    onOptimisticSend({
      clientRequestId,
      sessionKey: targetKey,
      text: payloadText,
      files: payloadFiles.map((f) => ({ id: f.id, name: f.name, mime: f.mime, size: f.size })),
      quote: payloadQuote,
      at: new Date().toISOString(),
      state: 'sending',
    })

    try {
      const res = await replySessionRaw(
        targetKey,
        payloadText,
        payloadFiles.map((f) => f.id),
        { clientRequestId, quote: payloadQuote },
      )
      if (res) {
        onSendConfirmed(targetKey, clientRequestId, { id: res.id, delivery: res.delivery })
      } else {
        onSendFailed(targetKey, clientRequestId, t.attach.wait)
      }
    } catch (err) {
      if (isTimeoutOrNetworkError(err)) {
        onSendUnknown(targetKey, clientRequestId)
      } else {
        const msg = err instanceof Error ? err.message : ''
        onSendFailed(targetKey, clientRequestId, msg || t.common.requestFailed)
      }
    }
  }

  const handleCancelTurn = () =>
    void wrapCancel(async () => {
      if (await cancelSessionTurn(s.key)) toast.success(t.session.turnCancelled)
    })

  // #02：仅绑定在 Textarea 本身上，绝不在外层容器监听 Enter，避免聚焦 + / 全屏 / 停止 / 发送按钮按 Enter 误发
  const coarse = typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches
  const onTextareaKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.defaultPrevented || e.key !== 'Enter' || e.nativeEvent.isComposing || e.keyCode === 229) return
    if (e.metaKey || e.ctrlKey || (!coarse && !e.shiftKey)) {
      e.preventDefault()
      void handleSend()
    }
  }

  const dockShellCls = floating
    ? cx(
        'pointer-events-none absolute inset-x-0 bottom-0 z-20 flex flex-col justify-end',
        tight ? 'pb-[max(0.5rem,var(--mv-safe-b))]' : 'pb-[max(0.75rem,var(--mv-safe-b))] sm:pb-4',
      )
    : cx(
        'relative z-20 shrink-0 bg-[var(--ws-canvas-solid,var(--ws-canvas))]',
        tight ? 'px-3 pt-1.5 pb-[max(0.5rem,var(--mv-safe-b))]' : 'px-3 pt-1.5 pb-[max(0.75rem,var(--mv-safe-b))] sm:px-6 sm:pt-2 sm:pb-4',
      )

  const colWrapCls = floating
    ? cx('mx-auto w-full max-w-[780px] xl:max-w-[840px] 2xl:max-w-[920px]', tight ? 'px-3' : 'px-3 sm:px-6')
    : 'mx-auto w-full max-w-[780px] xl:max-w-[840px] 2xl:max-w-[920px]'

  const floatingAboveCls = floating
    ? cx('pointer-events-none relative z-10 mb-2.5 flex flex-col gap-2', colWrapCls)
    : 'pointer-events-none absolute inset-x-0 bottom-full z-10 flex flex-col gap-2 px-3 pb-2'

  if (!canSend) {
    return (
      <div
        data-composer-readonly=""
        data-floating-composer={floating ? '1' : undefined}
        data-ws-bottom-dock={floating ? 'floating' : 'flow'}
        className={dockShellCls}
      >
        {floatingAbove && <div className={floatingAboveCls}>{floatingAbove}</div>}
        <div ref={dockRef} data-ws-dock-body="" className="relative w-full">
          {floating && (
            <div
              aria-hidden
              data-ws-bottom-scrim=""
              className="ws-bottom-scrim pointer-events-none absolute inset-x-0 -top-12 bottom-[calc(-1*max(1rem,var(--mv-safe-b)))]"
            />
          )}
          <div className={cx('relative', colWrapCls)}>
            {dockAbove && (
              <div
                data-ws-dock-above=""
                className="pointer-events-auto mb-2 max-h-[min(36vh,240px)] space-y-2 overflow-y-auto overscroll-contain"
              >
                {dockAbove}
              </div>
            )}
            <div className="ws-composer-shell pointer-events-auto relative flex flex-wrap items-center justify-between gap-2 rounded-[16px] px-4 py-3 text-[13px] text-fg-2">
              <span>
                {s.retired_at
                  ? successorTitle
                    ? t.ws.handedOffNotice(successorTitle)
                    : t.ws.handedOffNoTarget
                  : capReason || t.turns.phEnded}
              </span>
              {onOpenSuccessor && (
                <WsButton size="md" variant="primary" onClick={onOpenSuccessor}>
                  {t.ws.openSuccessor}
                </WsButton>
              )}
            </div>
          </div>
        </div>
      </div>
    )
  }

  const capturedKey = s.key
  const onFilesChange = (nextFiles: FileRef[]) => {
    if (sessionKeyRef.current !== capturedKey) return
    dr.set({ files: nextFiles })
  }

  const hasStatusStrip = Boolean(liveStatusSlot) || showCapNotice

  const statusStripNode = hasStatusStrip ? (
    <div
      data-ws-status-bar=""
      data-ws-live-strip={liveStatusSlot ? '' : undefined}
      aria-live="off"
      className="mb-2 flex min-h-[30px] items-center justify-between gap-2 text-[12px] leading-[18px]"
    >
      {liveStatusSlot && (
        <div className="flex min-w-0 max-w-full items-center gap-2 overflow-hidden text-fg-2">
          {liveStatusSlot}
        </div>
      )}
      {showCapNotice && capLabel && (
        <Tip content={capTip || capLabel}>
          <div
            data-ws-cap-notice=""
            className={cx(
              'inline-flex min-w-0 items-center gap-1.5 rounded-full border border-wait/30 bg-[var(--ws-raised,var(--surface))]/96 px-2.5 py-1 font-medium text-wait shadow-xs backdrop-blur-md',
              liveStatusSlot && 'ml-auto',
            )}
          >
            {isOfflineDev && <WifiOff aria-hidden className="size-3.5 shrink-0 text-wait" />}
            <span className="truncate">{capLabel}</span>
          </div>
        </Tip>
      )}
    </div>
  ) : null

  return (
    <div
      data-composer=""
      data-floating-composer={floating ? '1' : undefined}
      data-ws-bottom-dock={floating ? 'floating' : 'flow'}
      data-delivery-cap={cap?.mode ?? 'fallback'}
      data-delivery-reason={capReason}
      className={dockShellCls}
    >
      {floatingAbove && <div className={floatingAboveCls}>{floatingAbove}</div>}

      {/* 桌面悬浮模式下，瞬态状态条置于 dockRef 外正上方（不牵动 dockHeight 变化），配合正文恒定底部留白彻底消除运行↔待命切换时的 38px 整体上下跳动 */}
      {floating && statusStripNode && (
        <div className={cx('pointer-events-auto relative z-10', colWrapCls)}>
          {statusStripNode}
        </div>
      )}

      <div ref={dockRef} data-ws-dock-body="" className="relative w-full">
        {/* 悬浮式输入舱渐隐衬底：底部一直延伸过安全区（--mv-safe-b），顶部盖过状态条区域平滑柔化，绝不硬切 */}
        {floating && (
          <div
            aria-hidden
            data-ws-bottom-scrim=""
            className="ws-bottom-scrim pointer-events-none absolute inset-x-0 -top-24 bottom-[calc(-1*max(1rem,var(--mv-safe-b)))]"
          />
        )}

        <div className={cx('pointer-events-auto relative', colWrapCls)}>
          {dockAbove && (
            <div
              data-ws-dock-above=""
              className="mb-2 max-h-[min(36vh,240px)] space-y-2 overflow-y-auto overscroll-contain"
            >
              {dockAbove}
            </div>
          )}
          <AttachZone value={files} onChange={onFilesChange} compact tight={tight} hideTrigger stripAbove triggerRef={attachTriggerRef}>
            {!floating && statusStripNode}

            {/* 悬浮圆角输入舱：编辑区 + 底部单行无重叠工具栏 */}
            <div data-ws-composer-box="" className="ws-composer-shell rounded-[18px]">
              {cleanQuote && (
                <div
                  data-composer-quote=""
                  className="flex items-start gap-2 border-b border-line/65 px-3.5 py-2 text-[12.5px] text-fg-2"
                >
                  <Quote className="mt-0.5 size-3.5 shrink-0 text-accent" />
                  <div className="min-w-0 flex-1">
                    <span className="mr-1.5 font-medium text-fg-3">{t.ws.quoteLabel}</span>
                    <span className="line-clamp-2 break-words">{cleanQuote.preview}</span>
                  </div>
                  <WsIconButton
                    size="inline"
                    variant="ghost"
                    aria-label={t.common.cancel}
                    onClick={onClearQuote}
                  >
                    <X />
                  </WsIconButton>
                </div>
              )}

              <div className="px-3.5 pt-2.5 pb-1 sm:px-4 sm:pt-3">
                <Textarea
                  ref={boxRef}
                  unstyled
                  minRows={1}
                  maxHeight={desktop ? desktopMaxH : maxBoxH}
                  value={text}
                  placeholder={t.turns.to(targetLabel)}
                  onChange={(e) => dr.set({ text: e.target.value })}
                  onKeyDown={onTextareaKeyDown}
                  data-ws-input=""
                  className={cx(
                    'block min-h-[26px] w-full min-w-0 resize-none bg-transparent text-fg placeholder:text-fg-3/85 focus:outline-none disabled:cursor-not-allowed dark:placeholder:text-fg-3/80',
                    desktop ? 'text-[15px] leading-[25px]' : 'text-[16px] leading-[25px]',
                  )}
                />
              </div>

              {/* B11：320px 窄屏 5 个按钮均为固定热区（44×44）且总宽 <= 236px，零交叠 */}
              <div
                data-ws-composer-toolbar=""
                className="flex items-center justify-between gap-1 px-1.5 pb-1.5 sm:px-2 sm:pb-2"
              >
                <div className="flex shrink-0 items-center gap-0.5">
                  <ComposerPlusMenu
                    s={s}
                    onAttach={() => attachTriggerRef.current?.()}
                    onNewReq={onNewReq}
                  />
                  {canExpand && (
                    <Tip content={t.draft.expandEdit}>
                      <WsIconButton
                        alwaysTouchHit
                        size="ctrl"
                        variant="ghost"
                        data-expand-editor=""
                        aria-label={t.draft.expandEdit}
                        onClick={() => setExpanded(true)}
                      >
                        <Maximize2 />
                      </WsIconButton>
                    </Tip>
                  )}
                </div>

                <div className="flex shrink-0 items-center gap-0.5 sm:gap-1">
                  <WsContextRing s={s} />

                  {canCancel && (
                    <>
                      {/* 窄屏（<640px）用标准 44×44 停止图标避免挤压重叠（B11），宽屏展示带文字胶囊 */}
                      <Tip content={t.session.cancelTurnHint}>
                        <span className="inline-flex sm:hidden">
                          <WsIconButton
                            alwaysTouchHit
                            size="ctrl"
                            variant="soft"
                            disabled={cancelling}
                            aria-label={t.ws.stopTurn}
                            onClick={handleCancelTurn}
                            data-cancel-turn=""
                            faceClassName="rounded-full"
                          >
                            <Square className="!size-3 fill-current" />
                          </WsIconButton>
                        </span>
                      </Tip>
                      <Tip content={t.session.cancelTurnHint}>
                        <span className="hidden sm:inline-flex">
                          <WsButton
                            size="compact"
                            variant="soft"
                            loading={cancelling}
                            icon={<Square className="!size-3 fill-current" />}
                            onClick={handleCancelTurn}
                            data-cancel-turn=""
                            faceClassName="rounded-full px-3"
                          >
                            {t.ws.stopTurn}
                          </WsButton>
                        </span>
                      </Tip>
                    </>
                  )}

                  {/* V3 #11：即时发送保持简洁朱红箭头；当输入非空且处于排队/待送延迟投递模式时，在按钮旁给出克制可见的短语义胶囊，避免手机端误判为已立即执行 */}
                  {hasContent && !uploading && sendActionKind !== 'send' ? (
                    <Tip content={sendActionTip}>
                      <span className="inline-flex shrink-0">
                        <WsButton
                          size="compact"
                          variant="primary"
                          aria-label={sendActionLabel}
                          onClick={() => void handleSend()}
                          data-ws-send=""
                          data-ws-send-mode={sendActionKind}
                          data-ws-send-active="1"
                          className="max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
                          faceClassName="rounded-full px-3 gap-1"
                          icon={<ArrowUp className="!size-3.5" />}
                        >
                          <span>{sendActionKind === 'queue' ? '排队' : '待送'}</span>
                        </WsButton>
                      </span>
                    </Tip>
                  ) : (
                    <Tip content={sendActionTip}>
                      <span className="inline-flex shrink-0">
                        <WsIconButton
                          alwaysTouchHit
                          size="ctrl"
                          variant={hasContent && !uploading ? 'primary' : 'muted'}
                          aria-label={sendActionLabel}
                          disabled={!hasContent || uploading}
                          onClick={() => void handleSend()}
                          data-ws-send=""
                          data-ws-send-mode={sendActionKind}
                          data-ws-send-active={hasContent && !uploading ? '1' : '0'}
                          faceClassName="rounded-full"
                        >
                          <ArrowUp />
                        </WsIconButton>
                      </span>
                    </Tip>
                  )}
                </div>
              </div>
            </div>
          </AttachZone>
        </div>
      </div>

      <FullscreenEditor
        open={expanded}
        onClose={() => setExpanded(false)}
        title={`${t.turns.send}${t.common.sep}${targetLabel}`}
        value={text}
        onChange={(v) => dr.set({ text: v })}
        placeholder={t.turns.to(targetLabel)}
        sourceRef={boxRef}
        footer={
          <div className="flex items-center justify-between gap-2">
            <span className="truncate text-[12px] text-fg-3">
              {showCapNotice && capLabel ? capLabel : targetLabel}
            </span>
            <WsButton
              size="md"
              variant="primary"
              disabled={!hasContent || uploading}
              icon={<ArrowUp />}
              onClick={() => void handleSend()}
            >
              {sendActionLabel}
            </WsButton>
          </div>
        }
      />
    </div>
  )
}
