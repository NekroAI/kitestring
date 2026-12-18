import { useEffect, useRef, useState } from 'react'
import { ArrowUp, ClipboardList, Clock, Maximize2, Paperclip, Plus, Quote, Square, WifiOff, X } from 'lucide-react'
import { toast } from 'sonner'
import type { Session } from '../../api/client'
import { useRequirements } from '../../api/queries'
import { t } from '../../i18n'
import { canCancelSessionTurn } from '../../lib/toolPerm'
import { cx, useDesktop } from '../../lib/util'
import { composerShowsCapNotice, isDeviceOfflineCap, makeClientRequestId, sanitizeClientQuote, type OptimisticSend, type QuoteRef } from '../../lib/workspace'
import { AttachZone, useUploading, type FileRef } from '../../ui/attach'
import { Textarea, Tip } from '../../ui/base'
import { Menu, type MenuItem } from '../../ui/overlay'
import { ReqGlyph } from '../../ui/refmark'
import { FullscreenEditor } from '../../mobile/components/FullscreenEditor'
import { shouldOfferFullscreenEdit, useComposerMaxHeight } from '../../mobile/composer/sizing'
import { useActions, useBusy } from '../actions'
import { useAssign } from '../assign'
import { useDraft } from '../draft'
import { canMessage, sendHint } from '../messageBox'
import { WsButton, WsIconButton } from './wsControls'

// 统一会话工作区输入区（R-905 §4 / §5 / §9 / §10）：
// - 空闲严格单行：左侧「+」收纳附件与指派需求，右侧发送；输入多行自然增长；
// - 正常可达不再占额外行；仅在改变投递预期（设备离线、未待命、运行中排队、压缩暂缓）时清晰提示；
// - 忙碌且支持停止本轮时，停止键与发送键清晰分开，绝不原地顶替正在点击的发送键；
// - 异步上传与发送回执严格绑定 (sessionKey, draftVersion)，切会话不串稿；中文输入法合成期回车绝不误发。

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
}: {
  s: Session
  who: string
  quote: QuoteRef | null
  onClearQuote: () => void
  onNewReq: () => void
  onOptimisticSend: (entry: OptimisticSend) => void
  onSendConfirmed: (sessionKey: string, clientRequestId: string) => void
  onSendUnknown: (sessionKey: string, clientRequestId: string) => void
  onSendFailed: (sessionKey: string, clientRequestId: string, error: string) => void
  onOpenSuccessor?: () => void
  successorTitle?: string
  headerReserve?: number
  tight?: boolean
}) {
  const desktop = useDesktop()
  const { replySessionRaw, cancelSessionTurn } = useActions()
  const [cancelling, wrapCancel] = useBusy()
  const uploading = useUploading()
  const [expanded, setExpanded] = useState(false)
  const boxRef = useRef<HTMLTextAreaElement>(null)
  const attachTriggerRef = useRef<(() => void) | null>(null)

  // 草稿严格按会话实例隔离（reply:<sessionKey>），切会话自动保存与恢复（R-905 §3.4 / §9.3）
  const dr = useDraft<{ text: string; files: FileRef[] }>(`reply:${s.key}`, { text: '', files: [] })
  const { text, files } = dr.value
  // 草稿版本防并发串写：上传或发送回执只作用于原会话原版本
  const sessionKeyRef = useRef(s.key)
  useEffect(() => {
    sessionKeyRef.current = s.key
  }, [s.key])

  const cap = s.delivery_cap
  const canSend = cap ? cap.can_send : canMessage(s)
  const canCancel = cap ? cap.can_cancel_turn : canCancelSessionTurn(s)
  const cleanQuote = sanitizeClientQuote(quote)
  const hasContent = (text.trim().length > 0 || files.length > 0) && canSend
  const canExpand = canSend && shouldOfferFullscreenEdit(text)

  const maxBoxH = useComposerMaxHeight({
    hasAttachments: files.length > 0 || !!cleanQuote,
    hasActionRow: true,
    hasToolsBar: !desktop && canExpand,
    headerReserve,
    compact: true,
  })
  const desktopMaxH = Math.min(240, typeof window !== 'undefined' ? Math.round(window.innerHeight * 0.3) : 220)

  const capLabel = cap?.label || sendHint(s)
  const capReason = cap?.reason || ''
  const showCapNotice = composerShowsCapNotice(cap)
  const isOfflineDev = isDeviceOfflineCap(s)
  const capTip = [capReason, cap?.target_hint ? t.ws.sendTarget(cap.target_hint) : ''].filter(Boolean).join('\n')

  const handleSend = async () => {
    if (!hasContent || uploading) return
    const targetKey = s.key
    const clientRequestId = makeClientRequestId()
    const payloadText = text
    const payloadFiles = [...files]
    const payloadQuote = cleanQuote ?? undefined

    // 立即清理草稿、取消引用并写入带 clientRequestId 的临时发送行，避免慢回执覆盖用户后续新输入（R-905 §9.2）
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
        onSendConfirmed(targetKey, clientRequestId)
      } else {
        onSendFailed(targetKey, clientRequestId, t.attach.wait)
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : ''
      const isTimeoutOrNet =
        err instanceof DOMException ||
        (err instanceof TypeError && /fetch|network/i.test(msg)) ||
        /timeout|abort|超时|网络/i.test(msg)
      if (isTimeoutOrNet) {
        // 超时状态未知：不自动重发，交给用户在消息旁先查 /reply-status（R-905 §5）
        onSendUnknown(targetKey, clientRequestId)
      } else {
        onSendFailed(targetKey, clientRequestId, msg || t.common.requestFailed)
      }
    }
  }

  const handleCancelTurn = () =>
    void wrapCancel(async () => {
      if (await cancelSessionTurn(s.key)) toast.success(t.session.turnCancelled)
    })

  const coarse = typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches
  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key !== 'Enter' || e.nativeEvent.isComposing || e.keyCode === 229) return
    if (e.metaKey || e.ctrlKey || (!coarse && !e.shiftKey)) {
      e.preventDefault()
      void handleSend()
    }
  }

  // 只读态（已结束 / 已交接）：明确展示原因与接任会话入口，绝不私自把草稿或消息转发给别的会话
  if (!canSend) {
    return (
      <div
        data-composer-readonly=""
        className="shrink-0 border-t border-line bg-surface/95 pt-2.5 pb-[max(0.75rem,var(--mv-safe-b))]"
      >
        <div className="mx-auto w-full max-w-[760px] px-4 sm:px-6">
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-[14px] border border-line bg-surface-2/70 px-3.5 py-2.5 text-[13px] text-fg-2">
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
    )
  }

  const capturedKey = s.key
  const onFilesChange = (nextFiles: FileRef[]) => {
    // 异步上传完成时如已切换会话，仅忽略写回当前组件状态，防止串会话
    if (sessionKeyRef.current !== capturedKey) return
    dr.set({ files: nextFiles })
  }

  return (
    <div
      data-composer=""
      data-delivery-cap={cap?.mode ?? 'fallback'}
      data-delivery-reason={capReason}
      className={cx(
        'relative z-[1] shrink-0 bg-bg/50',
        tight ? 'pt-1.5 pb-[max(0.375rem,var(--mv-safe-b))]' : 'pt-2 pb-[max(0.625rem,var(--mv-safe-b))] sm:pt-2 sm:pb-3',
      )}
    >
      <div className="mx-auto w-full max-w-[760px] px-4 sm:px-6">
        <AttachZone value={files} onChange={onFilesChange} compact tight={tight} hideTrigger stripAbove triggerRef={attachTriggerRef}>
          {/* 仅当改变投递预期时展示紧凑提示（设备离线 / 未待命 / 排队 / 压缩暂缓），常态直达不占行（R-905 §10） */}
          {showCapNotice && (
            <Tip content={capTip || capLabel}>
              <div
                data-ws-cap-notice=""
                className={cx(
                  'mb-1.5 flex items-center gap-1.5 px-1 text-[12px] leading-4',
                  cap?.mode === 'offline_queue' ? 'text-wait' : 'text-fg-3',
                )}
              >
                {isOfflineDev ? (
                  <WifiOff aria-hidden className="size-3.5 shrink-0 text-wait" />
                ) : (
                  <Clock aria-hidden className="size-3.5 shrink-0 text-wait" />
                )}
                <span className="min-w-0 truncate">{capLabel}</span>
              </div>
            </Tip>
          )}

          {/* 空闲单行输入容器（48px / 圆角 14px，内置 32/8 发送与加号、左右各 8px 对称间隙、44×44 触控热区无溢出，R-905 §11.1） */}
          <div
            data-ws-composer-box=""
            className="rounded-[14px] border border-line-strong/85 bg-surface shadow-xs transition-[border-color,box-shadow] focus-within:border-accent/70 focus-within:ring-2 focus-within:ring-(--ring)"
          >
            {cleanQuote && (
              <div
                data-composer-quote=""
                className="flex items-start gap-2 border-b border-line/70 px-3 py-2 text-[12.5px] text-fg-2"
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

            <div className="flex items-end gap-0.5 px-[2px] py-[1px]" onKeyDown={onKeyDown}>
              <ComposerPlusMenu
                s={s}
                onAttach={() => attachTriggerRef.current?.()}
                onNewReq={onNewReq}
              />

              <div className="min-w-0 flex-1 px-1 py-[10px]">
                <Textarea
                  ref={boxRef}
                  unstyled
                  minRows={1}
                  maxHeight={desktop ? desktopMaxH : maxBoxH}
                  value={text}
                  placeholder={t.turns.to(who)}
                  onChange={(e) => dr.set({ text: e.target.value })}
                  data-ws-input=""
                  className={cx(
                    'block w-full min-w-0 resize-none bg-transparent text-fg placeholder:text-fg-3/85 focus:outline-none disabled:cursor-not-allowed dark:placeholder:text-fg-3',
                    desktop ? 'text-[15px] leading-[24px]' : 'text-[16px] leading-[24px]',
                  )}
                />
              </div>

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

              {canCancel && (
                <Tip content={t.session.cancelTurnHint}>
                  <WsButton
                    alwaysTouchHit
                    size="compact"
                    variant="soft"
                    loading={cancelling}
                    icon={<Square className="!size-3 fill-current" />}
                    onClick={handleCancelTurn}
                    data-cancel-turn=""
                    className="px-0.5"
                  >
                    {t.ws.stopTurn}
                  </WsButton>
                </Tip>
              )}

              <WsIconButton
                alwaysTouchHit
                size="ctrl"
                variant={hasContent && !uploading ? 'primary' : 'muted'}
                aria-label={t.turns.send}
                disabled={!hasContent || uploading}
                onClick={() => void handleSend()}
                data-ws-send=""
                data-ws-send-active={hasContent && !uploading ? '1' : '0'}
              >
                <ArrowUp />
              </WsIconButton>
            </div>
          </div>
        </AttachZone>
      </div>

      <FullscreenEditor
        open={expanded}
        onClose={() => setExpanded(false)}
        title={t.turns.send}
        value={text}
        onChange={(v) => dr.set({ text: v })}
        placeholder={t.turns.to(who)}
        sourceRef={boxRef}
        footer={
          <div className="flex items-center justify-between gap-2">
            <span className="truncate text-[12px] text-fg-3">{capLabel}</span>
            <WsButton size="md" variant="primary" disabled={!hasContent || uploading} icon={<ArrowUp />} onClick={() => void handleSend()}>
              {t.turns.send}
            </WsButton>
          </div>
        }
      />
    </div>
  )
}
