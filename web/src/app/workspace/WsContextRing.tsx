import { memo, useState } from 'react'
import { Popover } from 'radix-ui'
import { Check, Copy, Loader2 } from 'lucide-react'
import { toast } from 'sonner'
import type { Session } from '../../api/client'
import { t } from '../../i18n'
import { copyText, cx, wan } from '../../lib/util'
import { Tip } from '../../ui/base'
import { useActions, useBusy } from '../actions'
import { ctxLoad } from '../assign'
import { compactCommand } from '../compact'
import { WsButton, WsIconButton } from './wsControls'

// 输入舱可点击上下文用量环（吸收 nexus-ai context-usage-ring 交互，严守纸鸢后端事实）：
// - 仅在上下文已上报（context_tokens > 0）且会话未结束时渲染；
// - 仅当已知上限（context_max > 0）时绘制比例弧与百分比；未知上限不画假百分比；
// - 仅在压缩能力确实可用或进行中时展示对应的真实操作（取消压缩 / 复制对应宿主压缩命令）。

const RING_SIZE = 18
const RING_STROKE = 2
const RING_RADIUS = (RING_SIZE - RING_STROKE) / 2
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS

export const WsContextRing = memo(function WsContextRing({ s }: { s: Session }) {
  const [open, setOpen] = useState(false)
  const [copied, setCopied] = useState(false)
  const { cancelSessionCompact } = useActions()
  const [cancelling, wrapCancel] = useBusy()

  if (s.state === 'ended' || (s.context_tokens ?? 0) <= 0) return null

  const used = s.context_tokens ?? 0
  const max = s.context_max ?? 0
  const hasKnownMax = max > 0
  const load = ctxLoad(s)
  const compactReq = s.compact && s.compact.status !== 'recovered' ? s.compact : undefined
  const compacting = compactReq?.status === 'running' || compactReq?.status === 'confirmed'
  const canCancelCompact =
    compactReq?.status === 'requested' ||
    compactReq?.status === 'waiting_idle' ||
    compactReq?.status === 'running'

  const ratio = hasKnownMax ? Math.min(1, Math.max(0, used / max)) : 0
  const percent = hasKnownMax ? Math.round(ratio * 100) : null
  const dashOffset = RING_CIRCUMFERENCE * (1 - ratio)

  const tone: 'normal' | 'warn' | 'danger' =
    load?.level === 'high' ? 'danger' : load?.level === 'mid' ? 'warn' : 'normal'
  const toneTextCls =
    tone === 'danger' ? 'text-danger' : tone === 'warn' ? 'text-wait' : 'text-fg-3'
  const toneBarCls =
    tone === 'danger' ? 'bg-danger' : tone === 'warn' ? 'bg-wait' : 'bg-accent'

  const limit = load?.limit ?? 0
  const thresholdRatio = hasKnownMax && limit > 0 && limit < max ? limit / max : null
  const thresholdPct = thresholdRatio !== null ? Math.round(thresholdRatio * 100) : null

  const usedText = wan(used)
  const maxText = hasKnownMax ? wan(max) : ''
  const tooltipText = compacting
    ? t.ws.contextCompacting
    : hasKnownMax
      ? `${t.ws.contextTitle} ${percent}%（${usedText} / ${maxText}）`
      : t.ws.contextUsedUnknown(usedText)

  // 仅当宿主持有真实的压缩命令或正在压缩时展示压缩操作，不展示假按钮
  const showCopyCompact = s.tool === 'claude' || s.tool === 'codex' || s.tool === 'agy'
  const cmd = showCopyCompact ? compactCommand(s) : ''

  const handleCopyCmd = async () => {
    if (!cmd) return
    if (await copyText(cmd)) {
      setCopied(true)
      toast.success(t.session.compactCopied)
      window.setTimeout(() => setCopied(false), 1500)
    }
  }

  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Tip content={tooltipText} disabled={open}>
        <Popover.Trigger asChild>
          <WsIconButton
            alwaysTouchHit
            size="ctrl"
            variant="ghost"
            aria-label={tooltipText}
            data-ws-context-ring=""
            data-context-known-max={hasKnownMax ? '1' : '0'}
            data-context-tone={tone}
          >
            {compacting ? (
              <Loader2 className="size-4 animate-spin text-accent" />
            ) : (
              <svg
                width={RING_SIZE}
                height={RING_SIZE}
                viewBox={`0 0 ${RING_SIZE} ${RING_SIZE}`}
                aria-hidden="true"
                className={cx('-rotate-90', toneTextCls)}
              >
                <circle
                  cx={RING_SIZE / 2}
                  cy={RING_SIZE / 2}
                  r={RING_RADIUS}
                  fill="none"
                  stroke="currentColor"
                  strokeOpacity={0.28}
                  strokeWidth={RING_STROKE}
                />
                {hasKnownMax && (
                  <circle
                    cx={RING_SIZE / 2}
                    cy={RING_SIZE / 2}
                    r={RING_RADIUS}
                    fill="none"
                    stroke="currentColor"
                    strokeWidth={RING_STROKE}
                    strokeLinecap="round"
                    strokeDasharray={RING_CIRCUMFERENCE}
                    strokeDashoffset={dashOffset}
                  />
                )}
              </svg>
            )}
          </WsIconButton>
        </Popover.Trigger>
      </Tip>
      <Popover.Portal>
        <Popover.Content
          side="top"
          align="end"
          sideOffset={8}
          collisionPadding={12}
          data-ws-context-popover=""
          className="z-50 w-[264px] rounded-[14px] border border-line-strong/80 bg-[var(--ws-raised,var(--surface))] p-3.5 text-[12.5px] text-fg shadow-lg outline-none"
        >
          <div className="space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="font-semibold text-fg">{t.ws.contextTitle}</span>
              <span className={cx('font-semibold tabular', toneTextCls)}>
                {compacting ? t.ws.compactingTag : percent !== null ? `${percent}%` : usedText}
              </span>
            </div>

            {hasKnownMax && (
              <div className="relative h-1.5 w-full rounded-full bg-sunken">
                <div
                  className={cx('h-full rounded-full transition-all', toneBarCls)}
                  style={{ width: `${Math.min(100, Math.round(ratio * 100))}%` }}
                />
                {thresholdRatio !== null && (
                  <span
                    aria-hidden="true"
                    className="pointer-events-none absolute -top-0.5 h-2.5 w-px bg-fg-3"
                    style={{ left: `${Math.min(99, Math.max(1, Math.round(thresholdRatio * 100)))}%` }}
                  />
                )}
              </div>
            )}

            <div className="space-y-1 text-[12px] text-fg-3 tabular">
              <div>
                {hasKnownMax ? t.ws.contextUsedOf(usedText, maxText) : t.ws.contextUsedUnknown(usedText)}
              </div>
              {thresholdPct !== null && (
                <div>{t.ws.contextThresholdHint(thresholdPct, wan(limit))}</div>
              )}
              {s.tool === 'agy' && (
                <div className="text-[11.5px] leading-snug text-fg-3">
                  {s.supports_auto_compact
                    ? t.session.compactReq.supportedHint
                    : t.session.compactReq.manualOnlyHint(s.auto_compact_reason ?? '')}
                </div>
              )}
            </div>

            {(canCancelCompact || showCopyCompact) && (
              <div className="flex flex-col gap-1.5 border-t border-line/70 pt-2.5">
                {canCancelCompact && (
                  <WsButton
                    size="compact"
                    variant="soft"
                    loading={cancelling}
                    className="w-full"
                    onClick={() =>
                      void wrapCancel(async () => {
                        if (await cancelSessionCompact(s.key)) {
                          toast.success(t.session.compactCancelled)
                          setOpen(false)
                        }
                      })
                    }
                  >
                    {t.ws.contextCancelCompact}
                  </WsButton>
                )}
                {showCopyCompact && !compacting && (
                  <WsButton
                    size="compact"
                    variant="secondary"
                    className="w-full"
                    icon={copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
                    onClick={() => void handleCopyCmd()}
                  >
                    {copied ? t.ws.copiedShort : t.ws.contextCopyCompact}
                  </WsButton>
                )}
              </div>
            )}
          </div>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  )
})
