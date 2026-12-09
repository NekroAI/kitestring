import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Check, ChevronRight, MessageSquarePlus, X } from 'lucide-react'
import type { BlockItem, Decision } from '../api/client'
import { t } from '../i18n'
import { currentPicks as currentPicksLib, hasVisualOptions, isApprovalReject, isPointDeviated, optionsGridClass, pickedOf, picksText as picksTextLib, pointNoteAt, pointReqCode } from '../lib/points'
import { cx } from '../lib/util'
import { recOf } from '../lib/waiting'
import { ThumbImg, ZoomButton } from '../ui/attach'
import { Badge, Input } from '../ui/base'
import { ProtoCover, ProtoOpen } from '../ui/proto'
import { Linkify, RefChip } from '../ui/refmark'

// 多点决策（R-112、R-433）：一个方案或一组相关事项里有几个点要决策时，每个点单独一组选项（R-97 的 options 块）或批准/拒绝子点，
// 支持子点背景说明（caption）和轻量可展开的逐点附言，默认选推荐，可以分别选。

// currentPicks：没动过的点默认选推荐（没有推荐时为 -1，要用户自己选）。
export function currentPicks(d: Decision, picks?: number[]) {
  return currentPicksLib(d, picks)
}

// picksText：发送前遮罩上显示的一行（批准 · 无身份 / 2 次 · 附言）。
export function picksText(d: Decision, picks: number[], note: string) {
  return picksTextLib(d, picks, note, t.decision.approve)
}

export function Points({
  d,
  picks,
  onPick,
  pointNotes,
  onPointNote,
  disabled,
}: {
  d: Decision
  picks: number[]
  onPick: (point: number, option: number) => void
  pointNotes?: string[]
  onPointNote?: (point: number, note: string) => void
  disabled?: boolean
}) {
  const [openNotes, setOpenNotes] = useState<Record<number, boolean>>({})
  const [focusIdx, setFocusIdx] = useState<number | null>(null)
  const noteRefs = useRef<Record<number, HTMLInputElement | null>>({})

  useEffect(() => {
    setOpenNotes({})
    setFocusIdx(null)
  }, [d.code])

  useEffect(() => {
    if (focusIdx == null) return
    noteRefs.current[focusIdx]?.focus()
    setFocusIdx(null)
  }, [focusIdx, openNotes])

  const toggleNote = (idx: number) => {
    setOpenNotes((prev) => {
      const next = !prev[idx]
      if (next) setFocusIdx(idx)
      return { ...prev, [idx]: next }
    })
  }

  return (
    <div className="grid gap-2.5">
      {(d.points ?? []).map((p, i) => {
        const noteVal = pointNotes?.[i] ?? ''
        const hasNote = noteVal.trim() !== ''
        const noteOpen = Boolean(openNotes[i]) || hasNote
        const rejected = isApprovalReject(p, picks[i] ?? -1)
        const deviated = isPointDeviated(p, picks[i] ?? -1)
        const items = p.items ?? []
        const visual = !p.approval && hasVisualOptions(items)
        const reqCode = pointReqCode(p, d.requirement_code)
        return (
          <fieldset key={p.id || i} className="m-0 grid min-w-0 gap-2 rounded-xl border border-line bg-surface-2 p-3 @container sm:p-3.5">
            <legend className="sr-only">{p.title ?? ''}</legend>
            <div className="flex min-w-0 items-start justify-between gap-2">
              <div className="min-w-0 flex-1 space-y-1">
                {reqCode && (
                  <div className="flex flex-wrap items-center gap-1.5">
                    <RefChip code={reqCode} label="title" />
                  </div>
                )}
                <div className="text-sm leading-snug font-semibold text-fg">
                  <span className="mr-1 text-fg-3 tabular">{i + 1}.</span>
                  <Linkify text={p.title ?? ''} />
                </div>
                {p.caption && (
                  <p className="text-[13px] leading-relaxed break-words text-fg-2">
                    <Linkify text={p.caption} />
                  </p>
                )}
              </div>
              {onPointNote && !hasNote && (
                <button
                  type="button"
                  disabled={disabled}
                  onClick={() => toggleNote(i)}
                  aria-expanded={noteOpen}
                  className={cx(
                    'inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-xs font-medium transition-colors disabled:opacity-50',
                    noteOpen
                      ? 'text-fg-2 hover:bg-hover'
                      : rejected
                        ? 'bg-danger-soft/70 text-danger hover:bg-danger-soft'
                        : deviated
                          ? 'bg-accent-soft/70 text-accent hover:bg-accent-soft'
                          : 'text-fg-3 hover:bg-hover hover:text-fg-2',
                  )}
                >
                  <MessageSquarePlus className="size-3.5" />
                  <span>{noteOpen ? t.decision.pointNoteFold : t.decision.pointNote}</span>
                </button>
              )}
            </div>

            {p.approval ? (
              <div className={optionsGridClass(items, { approval: true })} role="radiogroup" aria-label={p.title}>
                {items.map((o, k) => {
                  const on = picks[i] === k
                  const isReject = o.verdict === 'rejected' || (o.verdict !== 'approved' && k === 1)
                  return (
                    <div
                      key={k}
                      role="radio"
                      aria-checked={on}
                      aria-disabled={disabled}
                      tabIndex={0}
                      onClick={() => !disabled && onPick(i, k)}
                      onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), !disabled && onPick(i, k))}
                      className={cx(
                        'relative flex min-w-0 cursor-pointer items-center justify-center gap-1.5 rounded-[10px] border px-3 py-2 text-sm font-semibold transition-[border,background,box-shadow] duration-150 outline-none focus-visible:ring-2 focus-visible:ring-accent/40',
                        on
                          ? isReject
                            ? 'border-danger bg-danger-soft/60 text-fg shadow-[inset_0_0_0_1px_var(--danger)]'
                            : 'border-run bg-run-soft/60 text-fg shadow-[inset_0_0_0_1px_var(--run)]'
                          : 'border-line-strong bg-surface text-fg-2 hover:border-fg-3/50 hover:text-fg',
                      )}
                    >
                      {isReject ? (
                        <X className={cx('size-4 shrink-0', on ? 'text-danger' : 'text-fg-3')} strokeWidth={2.4} />
                      ) : (
                        <Check className={cx('size-4 shrink-0', on ? 'text-run' : 'text-fg-3')} strokeWidth={2.4} />
                      )}
                      <span className="min-w-0 leading-snug break-words">
                        <Linkify text={o.label ?? ''} />
                      </span>
                      {o.recommended && <span className="shrink-0 rounded bg-run-soft px-1.5 py-px text-[11px] font-bold text-run">{t.blocks.recommended}</span>}
                    </div>
                  )
                })}
              </div>
            ) : (
              <div className={optionsGridClass(items)} role="radiogroup" aria-label={p.title}>
                {items.map((o, k) => {
                  const on = picks[i] === k
                  return (
                    <div
                      key={k}
                      role="radio"
                      aria-checked={on}
                      aria-disabled={disabled}
                      tabIndex={0}
                      onClick={() => !disabled && onPick(i, k)}
                      onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), !disabled && onPick(i, k))}
                      className={cx(
                        'group/pt relative grid min-w-0 cursor-pointer content-start gap-0.5 overflow-hidden rounded-xl border px-3 py-2.5 text-left transition-[background,border,box-shadow] duration-150 outline-none focus-visible:ring-2 focus-visible:ring-accent/40',
                        visual
                          ? on
                            ? 'border-accent bg-surface shadow-xs ring-2 ring-accent/30'
                            : 'border-line bg-surface hover:border-line-strong hover:shadow-xs'
                          : on
                            ? 'border-accent bg-accent-soft text-fg shadow-xs'
                            : 'border-line bg-surface hover:border-line-strong hover:bg-hover',
                      )}
                    >
                      {o.prototype ? (
                        <ProtoOpen p={o.prototype} className="-mx-3 -mt-2.5 mb-2 border-b border-line">
                          <ProtoCover p={o.prototype} className="aspect-[16/10]" />
                        </ProtoOpen>
                      ) : o.image && (
                        <div className="relative -mx-3 -mt-2.5 mb-2 aspect-[16/10] overflow-hidden border-b border-line bg-sunken">
                          <ThumbImg id={o.image.id} alt={o.label} loading="lazy" className="size-full object-cover object-top" />
                          <span className="absolute top-2 right-2 opacity-0 transition group-hover/pt:opacity-100 pointer-coarse:opacity-100" onClick={(e) => e.stopPropagation()}>
                            <ZoomButton f={o.image} />
                          </span>
                        </div>
                      )}
                      <span className="flex min-w-0 items-start gap-2 text-sm font-semibold text-fg">
                        <span className={cx('mt-[3px] flex size-4 shrink-0 items-center justify-center rounded-full border transition-colors', on ? 'border-accent bg-accent' : 'border-line-strong')}>
                          {on && <span className="size-1.5 rounded-full bg-accent-fg" />}
                        </span>
                        <span className="min-w-0 flex-1 leading-snug break-words">
                          <Linkify text={o.label ?? ''} />
                        </span>
                        {o.recommended && <span className="mt-0.5 shrink-0 rounded bg-run-soft px-1.5 py-px text-[11px] font-bold text-run">{t.blocks.recommended}</span>}
                      </span>
                      {o.desc && (
                        <span className="pl-6 text-[13px] leading-relaxed break-words text-fg-3">
                          <Linkify text={o.desc} />
                        </span>
                      )}
                    </div>
                  )
                })}
              </div>
            )}

            {noteOpen && onPointNote && (
              <Input
                ref={(el) => {
                  noteRefs.current[i] = el
                }}
                value={noteVal}
                disabled={disabled}
                placeholder={t.decision.pointNotePlaceholder}
                aria-label={`${p.title ?? ''} ${t.decision.pointNote}`}
                onChange={(e) => onPointNote(i, e.target.value)}
                className="h-8 bg-surface text-[13px]"
              />
            )}
          </fieldset>
        )
      })}
    </div>
  )
}

// DecisionOutcome（R-241、R-433）：答完的决策当时的选项与已选结果（标出推荐）。
// 多点决策逐点列（含子点说明、批准/拒绝样式、逐点附言；整条拒绝时仍展示各点原题）；
// guest = true 时用于访客页，不出现「你」。
export function DecisionOutcome({ d, guest, className }: { d: Decision; guest?: boolean; className?: string }) {
  const pickedLabel = guest ? t.guest.picked : t.decision.picked
  const pts = d.points ?? []
  if (pts.length) {
    const ch = d.choices ?? []
    return (
      <ol className={cx('space-y-2.5', className)}>
        {pts.map((p, i) => {
          const pickedIdx = ch[i] != null && ch[i] >= 0 ? ch[i] : -1
          const pn = pointNoteAt(d, i)
          const reqCode = pointReqCode(p, d.requirement_code)
          return (
            <li key={p.id || i} className="space-y-1.5">
              <div className="space-y-0.5">
                {reqCode && (
                  <div className="flex flex-wrap items-center gap-1.5 pb-0.5">
                    <RefChip code={reqCode} label="title" />
                  </div>
                )}
                <p className="text-[13px] leading-snug font-medium break-words text-fg">
                  <span className="mr-1 text-fg-3 tabular">{i + 1}.</span>
                  <Linkify text={p.title ?? ''} />
                </p>
                {p.caption && (
                  <p className="text-xs leading-relaxed break-words text-fg-3">
                    <Linkify text={p.caption} />
                  </p>
                )}
              </div>
              <OptionRows
                items={p.items ?? []}
                approval={p.approval}
                picked={new Set(pickedIdx >= 0 ? [pickedIdx] : [])}
                rec={(p.items ?? []).findIndex((o) => o.recommended)}
                pickedLabel={pickedLabel}
              />
              {pn && (
                <p className="rounded-lg bg-sunken/70 px-2.5 py-1.5 text-xs leading-relaxed break-words text-fg-2">
                  <span className="mr-1 text-fg-3">{t.decision.noteLabel}：</span>
                  <Linkify text={pn} />
                </p>
              )}
            </li>
          )
        })}
      </ol>
    )
  }
  if (d.approval || !(d.options ?? []).length) return null
  return <OptionRows items={(d.options ?? []).map((label) => ({ label }))} picked={pickedOf(d)} rec={recOf(d)} pickedLabel={pickedLabel} className={className} />
}

function OptionRows({
  items,
  approval,
  picked,
  rec,
  pickedLabel,
  className,
}: {
  items: Pick<BlockItem, 'label' | 'desc' | 'verdict'>[]
  approval?: boolean
  picked: Set<number>
  rec: number
  pickedLabel: string
  className?: string
}) {
  if (approval) {
    return (
      <ul className={cx('grid grid-cols-2 gap-1.5', className)}>
        {items.map((o, i) => {
          const on = picked.has(i)
          const isReject = o.verdict === 'rejected' || (o.verdict !== 'approved' && i === 1)
          return (
            <li
              key={i}
              className={cx(
                'flex items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-[13px] leading-relaxed',
                on
                  ? isReject
                    ? 'border-danger/50 bg-danger-soft/50 text-fg'
                    : 'border-run/50 bg-run-soft/50 text-fg'
                  : 'border-line/70 text-fg-3',
              )}
            >
              {isReject ? (
                <X className={cx('size-3.5 shrink-0', on ? 'text-danger' : 'text-fg-3')} strokeWidth={2.5} />
              ) : (
                <Check className={cx('size-3.5 shrink-0', on ? 'text-run' : 'text-fg-3')} strokeWidth={2.5} />
              )}
              <span className="min-w-0 flex-1 leading-snug break-words font-medium">
                <Linkify text={o.label ?? ''} />
              </span>
              {on && <span className={cx('shrink-0 text-xs font-medium', isReject ? 'text-danger' : 'text-run')}>{pickedLabel}</span>}
              {!on && i === rec && <Badge tone="neutral">{t.decision.recommended}</Badge>}
            </li>
          )
        })}
      </ul>
    )
  }
  return (
    <ul className={cx('space-y-1', className)}>
      {items.map((o, i) => {
        const on = picked.has(i)
        return (
          <li key={i} className={cx('flex items-start gap-2 rounded-lg border px-2.5 py-1.5 text-[13px] leading-relaxed', on ? 'border-accent/50 bg-accent-soft/50 text-fg' : 'border-line/70 text-fg-3')}>
            <span className={cx('mt-[3px] flex size-3.5 shrink-0 items-center justify-center rounded-full border', on ? 'border-accent bg-accent text-accent-fg' : 'border-line-strong')}>
              {on && <Check className="size-2.5" strokeWidth={3} />}
            </span>
            <span className="min-w-0 flex-1 break-words">
              <Linkify text={o.label ?? ''} />
              {o.desc && (
                <span className="block text-xs text-fg-3">
                  <Linkify text={o.desc} />
                </span>
              )}
            </span>
            {on && <span className="shrink-0 text-xs font-medium text-accent">{pickedLabel}</span>}
            {i === rec && <Badge tone="neutral">{t.decision.recommended}</Badge>}
          </li>
        )
      })}
    </ul>
  )
}

// PlanSummary：方案要点（每条需求一行，编号自动画成印记），完整说明折叠在下面。
export function PlanSummary({ lines, full }: { lines: string[]; full?: ReactNode }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="space-y-1">
      {lines.map((x, k) => (
        <p key={k} className="text-sm leading-relaxed break-words text-fg-2">
          <Linkify text={x} />
        </p>
      ))}
      {full && (
        <div>
          <button onClick={() => setOpen(!open)} className="inline-flex items-center gap-1 text-[13px] font-medium text-accent hover:underline">
            <ChevronRight className={cx('size-3.5 transition-transform', open && 'rotate-90')} />
            {t.decision.fullPlan}
          </button>
          {open && <div className="mt-1.5 rounded-xl bg-surface-2 px-3 py-2.5">{full}</div>}
        </div>
      )}
    </div>
  )
}
