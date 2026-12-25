import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import {
  ArrowRightLeft,
  Bot,
  ChevronRight,
  FilePenLine,
  FilePlus2,
  FileText,
  GitBranch,
  Globe,
  HelpCircle,
  Image,
  Inbox,
  Layers,
  ListChecks,
  MessageSquare,
  Plug,
  Search,
  Terminal,
  Wrench,
} from 'lucide-react'
import type { Schemas } from '../../api/client'
import { t } from '../../i18n'
import { modelShort } from '../../lib/model'
import type { TurnTimelineProcessBlock } from '../../lib/liveTurns'
import { formatToolCapsuleSummary, presentToolCall, type ToolCategory } from '../../lib/toolPresentation'
import { cx, shortDuration, useNow } from '../../lib/util'
import {
  formatFullTimestampWithZone,
  localClockHM,
  type TurnItem,
} from '../../lib/workspace'
import { Tip } from '../../ui/base'
import { DecGlyph, Linkify, PlainRefLink } from '../../ui/refmark'

// 中性柔和工具与过程胶囊（#10 / #11 / #12 / #13 / #17 / #19 / #25 / #27）：
// - 折叠态低对比圆角中性胶囊，主文突出动作与关键对象/尾部文件名，绝不伪造完成勾/错误态/耗时；
// - 超过 200 条明细上限时忠实披露轮级总数与已记录条数，不假称第 200 条为最后一步；
// - 展开采用平滑 grid-template-rows 过渡并在收起后卸载明细 DOM；
// - 320px 窄屏工具行优先显示尾部文件名且整行可点看完整路径/brief；内部消息展开按钮独立置于裁切盒外并满足 >=44×44 热区。

const TIMELINE_INITIAL = 12
const TIMELINE_STEP = 20
const COLLAPSE_UNMOUNT_MS = 240

// ToolCategoryIcon：按真实工具语义类别渲染直观图标（文件查看/修改/写入、终端命令、检索、任务清单、子任务、网页等），替代千篇一律的扳手。
export function ToolCategoryIcon({ category, className }: { category: ToolCategory; className?: string }) {
  const cls = cx('size-3.5 shrink-0', className)
  switch (category) {
    case 'read':
      return <FileText aria-hidden className={cls} />
    case 'edit':
      return <FilePenLine aria-hidden className={cls} />
    case 'write':
      return <FilePlus2 aria-hidden className={cls} />
    case 'shell':
      return <Terminal aria-hidden className={cls} />
    case 'search':
      return <Search aria-hidden className={cls} />
    case 'plan':
      return <ListChecks aria-hidden className={cls} />
    case 'agent':
      return <Bot aria-hidden className={cls} />
    case 'web':
      return <Globe aria-hidden className={cls} />
    case 'ask':
      return <HelpCircle aria-hidden className={cls} />
    case 'media':
      return <Image aria-hidden className={cls} />
    case 'mcp':
      return <Plug aria-hidden className={cls} />
    default:
      return <Wrench aria-hidden className={cls} />
  }
}

function safePanelId(anchorKey: string): string {
  return `ws-process-panel-${anchorKey.replace(/[^a-zA-Z0-9_-]/g, '_')}`
}

// 仅在运行中子任务叶节点订阅时钟，避免整条时间线每 5 秒重渲染（#07）
function LiveAgentElapsed({ startedAt }: { startedAt: string }) {
  const now = useNow()
  return <>{`${t.turns.agentRunning} ${shortDuration(startedAt, now)}`}</>
}

// 真实溢出检测可展开文本：控制按钮始终在 line-clamp-2 裁切盒外，且按实际渲染溢出显隐（#11 / #12）
function ClampableRowContent({
  expanded,
  onToggle,
  children,
}: {
  expanded: boolean
  onToggle: () => void
  children: ReactNode
}) {
  const boxRef = useRef<HTMLDivElement>(null)
  const [overflows, setOverflows] = useState(false)

  useLayoutEffect(() => {
    if (expanded) return
    const el = boxRef.current
    if (!el) return
    const measure = () => {
      const next = el.scrollHeight > el.clientHeight + 1 || el.scrollWidth > el.clientWidth + 1
      setOverflows((prev) => (prev === next ? prev : next))
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [expanded, children])

  return (
    <div className="min-w-0">
      <div ref={boxRef} className={cx('min-w-0 break-words', !expanded && 'line-clamp-2')}>
        {children}
      </div>
      {(overflows || expanded) && (
        <div className="mt-0.5">
          <button
            type="button"
            data-ws-row-expand=""
            aria-expanded={expanded}
            onClick={onToggle}
            className="inline-flex min-h-[24px] items-center rounded-[6px] px-1 -ml-1 text-[11.5px] font-medium text-accent transition hover:bg-hover/70 hover:underline focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[44px] max-sm:min-w-[44px] max-sm:px-2 pointer-coarse:min-h-[44px] pointer-coarse:min-w-[44px] pointer-coarse:px-2"
          >
            {expanded ? t.turns.fold : t.turns.expand}
          </button>
        </div>
      )}
    </div>
  )
}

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
  const fullTs = at ? formatFullTimestampWithZone(at) : ''
  const clock = at ? localClockHM(at) : ''
  return (
    <div
      data-entry={entryAttr}
      data-ws-process-item={kind}
      data-ws-process-at={at ?? ''}
      className={cx(
        'grid grid-cols-[16px_minmax(0,1fr)_auto] items-start gap-x-2 py-1 text-[12.5px] leading-[18px] text-[var(--ws-fg-quiet)]',
        highlight && '-mx-1.5 rounded-[8px] bg-lit/50 px-1.5 ring-1 ring-accent/50',
      )}
    >
      <span className="mt-[2px] flex size-4 items-center justify-center text-fg-3">
        {icon}
      </span>
      <div className="min-w-0">{children}</div>
      {clock ? (
        <Tip content={fullTs}>
          <span className="shrink-0 font-mono text-[11px] leading-[18px] text-fg-3 tabular">{clock}</span>
        </Tip>
      ) : (
        <span />
      )}
    </div>
  )
}

// 整行可点的工具明细行：320px 窄屏优先展示尾部文件名，点整行展开完整路径 / brief 与技术工具名（#10 / #12 / B6）
function TimelineToolRow({
  rowId,
  call,
  highlight,
  forceExpanded,
  onBeforeExpand,
}: {
  rowId: string
  call: Schemas['ToolCall']
  highlight?: boolean
  forceExpanded?: boolean
  onBeforeExpand?: (el: HTMLElement | null) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const rowRef = useRef<HTMLDivElement>(null)
  const p = useMemo(() => presentToolCall(call), [call])
  const fullTs = call.at ? formatFullTimestampWithZone(call.at) : ''
  const clock = call.at ? localClockHM(call.at) : ''
  const canToggle = Boolean(p.fullBrief)
  const isOpen = expanded || (canToggle && Boolean(forceExpanded))

  const handleToggle = () => {
    if (!canToggle) return
    onBeforeExpand?.(rowRef.current)
    setExpanded((v) => !v)
  }

  return (
    <div
      ref={rowRef}
      data-ws-row-id={rowId}
      data-ws-process-item="tool"
      data-ws-process-at={call.at ?? ''}
      data-ws-tool-row=""
      className={cx('min-w-0', highlight && '-mx-1.5 rounded-[8px] bg-lit/50 px-1.5 ring-1 ring-accent/55')}
    >
      <button
        type="button"
        disabled={!canToggle}
        aria-expanded={canToggle ? isOpen : undefined}
        onClick={handleToggle}
        title={!isOpen ? p.fullBrief || p.technical : undefined}
        className={cx(
          'grid w-full grid-cols-[16px_minmax(0,1fr)_auto] items-center gap-x-2 rounded-[8px] px-1.5 py-1 text-left text-[12.5px] leading-[18px] text-[var(--ws-fg-quiet)] transition-colors max-sm:min-h-[44px] pointer-coarse:min-h-[44px]',
          canToggle
            ? 'hover:bg-wash focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none'
            : 'cursor-default',
        )}
      >
        <span className="flex size-4 items-center justify-center text-fg-3">
          <ToolCategoryIcon category={p.category} />
        </span>

        <span className="flex min-w-0 items-baseline gap-1.5 overflow-hidden">
          <span className="shrink-0 font-medium text-fg-2">{p.verb}</span>
          {p.isPath ? (
            <span className="flex min-w-0 flex-1 items-baseline overflow-hidden font-mono text-[12px]">
              {/* 尾部文件名（shrink-0 最大宽度兜底）始终优先可见，目录前缀在宽屏优雅补充，320px 永不退化为只剩目录前缀（#10） */}
              <span data-ws-tool-tail="" className="max-w-full shrink-0 truncate font-medium text-fg">
                {p.primaryObject}
              </span>
              {p.dirPrefix && (
                <span className="ml-1.5 hidden min-w-0 flex-1 truncate text-[11px] text-fg-3 sm:inline">
                  {p.dirPrefix}
                </span>
              )}
            </span>
          ) : p.primaryObject ? (
            <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-[var(--ws-fg-quiet)]">
              {p.primaryObject}
            </span>
          ) : !p.recognized ? (
            <span className="min-w-0 flex-1 truncate text-[12px] text-fg-3">{t.turns.noBrief}</span>
          ) : null}
          {p.sub && (
            <span className="shrink-0 rounded-[4px] bg-wash-2 px-1 py-px text-[10.5px] text-fg-3">
              {t.turns.betweenSub}
            </span>
          )}
        </span>

        <span className="flex shrink-0 items-center gap-1.5">
          {clock && (
            <Tip content={fullTs}>
              <span className="font-mono text-[11px] text-fg-3 tabular">{clock}</span>
            </Tip>
          )}
          {canToggle && (
            <ChevronRight
              aria-hidden
              className={cx('size-3 text-fg-3 transition-transform duration-150', isOpen && 'rotate-90')}
            />
          )}
        </span>
      </button>

      {isOpen && p.fullBrief && (
        <div
          data-ws-tool-detail=""
          className="mt-1 mb-1.5 ml-6 space-y-1 rounded-[8px] border border-line/70 bg-[var(--ws-raised,var(--surface))] px-2.5 py-2 text-[12px] text-fg-2"
        >
          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-fg-3">
            <span className="font-mono font-medium text-fg-2">{p.technical}</span>
            {p.sub && <span>{t.turns.betweenSub}</span>}
            {fullTs && <span className="tabular">{fullTs}</span>}
          </div>
          <div className="font-mono text-[12px] leading-relaxed break-all whitespace-pre-wrap text-fg select-text">
            {p.fullBrief}
          </div>
        </div>
      )}
    </div>
  )
}

function TimelineInboxRow({
  x,
  at,
  highlight,
  forceExpanded,
  onBeforeExpand,
}: {
  x: TurnItem
  at?: string
  highlight?: boolean
  forceExpanded?: boolean
  onBeforeExpand?: (el: HTMLElement | null) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const rowRef = useRef<HTMLDivElement>(null)
  const role = x.peer_role && x.peer_role !== 'user' && t.role[x.peer_role] ? t.role[x.peer_role] : ''
  const sender = x.peer_role === 'user' ? t.turns.user : role || x.peer || t.turns.kite
  const displayAt = at ?? x.delivered_at ?? x.at
  const refCode = x.via === 'decision' ? x.dec : x.req
  const rawText = (x.text ?? '').trim()
  const showRefPrefix = !!refCode && !rawText.includes(refCode)
  const isOpen = expanded || Boolean(forceExpanded)

  return (
    <div ref={rowRef} data-ws-row-id={x.id}>
      <TimelineRowFrame
        icon={<Inbox aria-hidden className="size-3.5 text-accent" />}
        at={displayAt}
        entryAttr={x.id}
        kind="inbox"
        highlight={highlight}
      >
        <ClampableRowContent
          expanded={isOpen}
          onToggle={() => {
            onBeforeExpand?.(rowRef.current)
            setExpanded((v) => !v)
          }}
        >
          <span className="mr-1.5 font-medium text-fg-2">{sender}</span>
          {showRefPrefix && (
            <span className="mr-1.5">
              <PlainRefLink code={refCode} />
            </span>
          )}
          {rawText && (
            <span className={isOpen ? 'whitespace-pre-wrap' : undefined}>
              <Linkify text={rawText} variant="plain" />
            </span>
          )}
        </ClampableRowContent>
      </TimelineRowFrame>
    </div>
  )
}

function TimelineActionRow({
  x,
  at,
  models,
  highlight,
  forceExpanded,
  onBeforeExpand,
}: {
  x: TurnItem
  at?: string
  models: Record<string, string>
  highlight?: boolean
  forceExpanded?: boolean
  onBeforeExpand?: (el: HTMLElement | null) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const rowRef = useRef<HTMLDivElement>(null)
  const rawText = (x.text ?? '').trim()
  const peerLabel = x.peer_role === 'user' ? t.turns.user : (x.peer_role && t.role[x.peer_role]) || x.peer || t.turns.kite
  const isOpen = expanded || Boolean(forceExpanded)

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
              {rawText && <Linkify text={rawText} variant="plain" />}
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
              {x.req && !rawText.includes(x.req) && <span className="mr-1"><PlainRefLink code={x.req} /></span>}
              {rawText && <Linkify text={rawText} variant="plain" />}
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
              {rawText && <Linkify text={rawText} variant="plain" />}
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
              {rawText && <Linkify text={rawText} variant="plain" />}
            </>
          ),
        }
      case 'agent': {
        const m = x.model || (x.agent ? models?.[x.agent] : '')
        return {
          icon: <GitBranch aria-hidden className="size-3.5 text-accent" />,
          summary: (
            <>
              <span className="mr-1 font-medium text-fg-2">{t.turns.agent}</span>
              <span className="mr-1">{x.text || x.note || t.session.taskUnnamed}</span>
              <span className="opacity-80">
                {m ? `${modelShort(m)}${t.common.sep}` : ''}
                {x.ended_at ? shortDuration(x.at, Date.parse(x.ended_at)) : <LiveAgentElapsed startedAt={x.at} />}
              </span>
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
              {rawText && <span>{rawText}</span>}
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
              {rawText && <Linkify text={rawText} variant="plain" />}
            </>
          ),
        }
    }
  })()

  return (
    <div ref={rowRef} data-ws-row-id={x.id}>
      <TimelineRowFrame icon={icon} at={at ?? x.at} entryAttr={x.id} kind="action" highlight={highlight}>
        <ClampableRowContent
          expanded={isOpen}
          onToggle={() => {
            onBeforeExpand?.(rowRef.current)
            setExpanded((v) => !v)
          }}
        >
          {summary}
        </ClampableRowContent>
      </TimelineRowFrame>
    </div>
  )
}

export const ToolCapsuleBlock = memo(function ToolCapsuleBlock({
  block,
  models,
  searchQuery,
  locateId,
  activeRowId,
  tempExpanded,
  highlighted,
  isRunning,
  allowRightPeek,
  onClearTempExpand,
  onLockAnchor,
}: {
  block: TurnTimelineProcessBlock
  models: Record<string, string>
  searchQuery: string
  locateId: string | null
  /** B6：当前搜索或定位命中的过程内具体行 ID，自动扩展可见上限并高亮/展开该行。 */
  activeRowId?: string | null
  /** 由当前搜索命中或定位触发的临时展开，与用户手动开关解耦（#27）。 */
  tempExpanded: boolean
  highlighted?: boolean
  isRunning?: boolean
  /** 宽屏且右栏未打开时，悬停折叠胶囊在右侧留白区悬浮展示最近步骤预览，充分利用宽屏左右空间。 */
  allowRightPeek?: boolean
  onClearTempExpand?: (anchorKey: string) => void
  onLockAnchor?: (el: HTMLElement | null) => void
}) {
  const rootRef = useRef<HTMLDivElement>(null)
  const [userOpen, setUserOpen] = useState(false)
  const [peekActive, setPeekActive] = useState(false)
  const [timelineLimit, setTimelineLimit] = useState(TIMELINE_INITIAL)
  const isOpen = userOpen || tempExpanded

  // 延迟卸载明细 DOM，保持 grid-template-rows 收起过渡流畅同时零隐形 Tab 聚焦节点
  const [detailMounted, setDetailMounted] = useState(isOpen)
  const [detailOpen, setDetailOpen] = useState(isOpen)

  useEffect(() => {
    if (isOpen) {
      setDetailMounted(true)
      const raf = window.requestAnimationFrame(() => setDetailOpen(true))
      return () => window.cancelAnimationFrame(raf)
    }
    setDetailOpen(false)
    const timer = window.setTimeout(() => setDetailMounted(false), COLLAPSE_UNMOUNT_MS)
    return () => window.clearTimeout(timer)
  }, [isOpen])

  const tools = useMemo(
    () => block.entries.filter((e): e is Extract<typeof e, { kind: 'tool' }> => e.kind === 'tool').map((e) => e.tool),
    [block.entries],
  )
  const capsule = useMemo(
    () =>
      formatToolCapsuleSummary({
        tools,
        toolCount: block.toolCount,
        internalTotal: block.internalTotal,
        truncated: block.truncated,
        isAfterTurn: block.isAfter,
      }),
    [tools, block.toolCount, block.internalTotal, block.truncated, block.isAfter],
  )

  const effectiveLimit = useMemo(() => {
    if (!isOpen || block.entries.length <= timelineLimit) return timelineLimit
    let need = timelineLimit
    const targetRow = activeRowId || locateId
    if (targetRow) {
      const idx = block.entries.findIndex((e) => (e.kind === 'tool' ? e.id === targetRow : e.item.id === targetRow))
      if (idx >= need) need = idx + 1
    }
    const kw = searchQuery.trim().toLowerCase()
    if (kw) {
      for (let i = block.entries.length - 1; i >= need; i--) {
        const e = block.entries[i]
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
  }, [isOpen, block.entries, timelineLimit, activeRowId, locateId, searchQuery])

  const visibleEntries = useMemo(
    () => (detailMounted ? block.entries.slice(0, effectiveLimit) : []),
    [detailMounted, block.entries, effectiveLimit],
  )
  const remainingCount = Math.max(0, block.entries.length - visibleEntries.length)
  const panelId = safePanelId(block.anchorKey)

  const compactCount = capsule.meta || capsule.internalLabel || ''
  const ariaLabel = [capsule.headline, capsule.meta, capsule.internalLabel, block.duration]
    .filter(Boolean)
    .join(t.common.sep)

  const handleToggle = () => {
    onLockAnchor?.(rootRef.current)
    if (isOpen) {
      setUserOpen(false)
      if (tempExpanded) onClearTempExpand?.(block.anchorKey)
    } else {
      setUserOpen(true)
    }
  }

  const peekTools = useMemo(() => (tools.length > 0 ? tools.slice(-5).map((call) => ({ call, p: presentToolCall(call) })) : []), [tools])
  const canRightPeek = Boolean(allowRightPeek && !isOpen && peekTools.length > 0)
  const showRightPeek = canRightPeek && peekActive

  return (
    <div
      ref={rootRef}
      data-ws-process={block.anchorKey}
      data-ws-after-tools={block.isAfter ? '1' : undefined}
      onMouseEnter={canRightPeek ? () => setPeekActive(true) : undefined}
      onMouseLeave={peekActive ? () => setPeekActive(false) : undefined}
      onFocus={canRightPeek ? () => setPeekActive(true) : undefined}
      onBlur={peekActive ? (e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setPeekActive(false)
      } : undefined}
      className={cx(
        'group/proc relative min-w-0',
        highlighted && '-mx-1.5 rounded-[12px] bg-lit/35 p-1.5 ring-1 ring-accent/45',
      )}
    >
      {/* B12：外层保 44px 移动触控热区，内层压轻为 28–30px 四列网格底板（真实语义图标 / 稳定原地更新主文 / 步数 / 居中箭头），箭头永不落单换行 */}
      <Tip content={capsule.breakdown || capsule.headline || ' '} disabled={!capsule.breakdown || isOpen || canRightPeek}>
        <button
          type="button"
          data-ws-process-bar=""
          data-ws-fold="process"
          aria-label={ariaLabel}
          aria-expanded={isOpen}
          aria-controls={panelId}
          onClick={handleToggle}
          className="group/cap inline-flex max-w-full items-center bg-transparent p-0 text-left outline-none max-sm:min-h-[44px] max-sm:py-1.5 pointer-coarse:min-h-[44px] pointer-coarse:py-1.5"
        >
          <span
            data-ws-capsule-face=""
            data-open={isOpen ? 'true' : 'false'}
            className="ws-tool-capsule grid min-h-[28px] max-w-full grid-cols-[14px_minmax(0,1fr)_auto_14px] items-center gap-x-2 rounded-[9px] px-2.5 py-1 text-[12.5px] leading-[18px] text-[var(--ws-fg-quiet)] transition-colors group-focus-visible/cap:ring-2 group-focus-visible/cap:ring-(--ring)"
          >
            <ToolCategoryIcon
              category={capsule.category}
              className={cx(isRunning ? 'text-run' : 'text-fg-3')}
            />
            <span className="min-w-0 overflow-hidden">
              <span className="block truncate font-medium text-fg-2">
                {capsule.headline}
              </span>
            </span>
            {compactCount || block.duration ? (
              <span className="inline-flex shrink-0 items-center gap-1 text-[11.5px] whitespace-nowrap text-fg-3 tabular">
                {capsule.meta && <span data-ws-process-count="tools">{capsule.meta}</span>}
                {capsule.meta && capsule.internalLabel && <span aria-hidden className="hidden opacity-50 sm:inline">·</span>}
                {capsule.internalLabel && (
                  <span data-ws-process-count="internal" className={capsule.meta ? 'hidden sm:inline' : undefined}>
                    {capsule.internalLabel}
                  </span>
                )}
                {block.duration && (
                  <span data-ws-turn-duration="" className="hidden font-mono text-[11px] sm:inline">
                    {(capsule.meta || capsule.internalLabel) && <span aria-hidden className="mr-1 opacity-50">·</span>}
                    {block.duration}
                  </span>
                )}
              </span>
            ) : (
              <span />
            )}
            <ChevronRight
              data-ws-process-chevron=""
              aria-hidden
              className={cx('size-3.5 shrink-0 text-fg-3 transition-transform duration-200', isOpen && 'rotate-90')}
            />
          </span>
        </button>
      </Tip>

      {/* V3 #12：仅当实测右侧留白充足且当前胶囊处于悬停/聚焦态时按需挂载速览，避免长对话流常驻几十个 backdrop-blur-md 合成层 */}
      {showRightPeek && (
        <aside
          aria-hidden
          data-ws-right-peek=""
          className="pointer-events-none absolute top-0 left-[calc(100%+20px)] z-20 block w-[300px] rounded-[12px] border border-line/85 bg-[var(--ws-raised,var(--surface))]/96 p-3 text-[12px] leading-[17px] shadow-sh2 backdrop-blur-md dark:border-line-strong/60"
        >
          <div className="mb-1.5 flex items-center justify-between gap-2 text-[11.5px] text-fg-3">
            <span className="truncate font-medium text-fg-2">{capsule.breakdown || capsule.headline}</span>
            {block.duration && <span className="shrink-0 font-mono tabular">{block.duration}</span>}
          </div>
          <div className="space-y-1">
            {peekTools.map(({ call, p }, i) => (
              <div key={`${call.at}-${i}`} className="grid grid-cols-[14px_minmax(0,1fr)_auto] items-center gap-x-1.5 text-[11.5px]">
                <ToolCategoryIcon category={p.category} className="!size-3 text-fg-3" />
                <span className="min-w-0 truncate text-fg-2">
                  <span className="font-medium text-fg">{p.verb}</span>
                  {p.primaryObject && <span className="ml-1 font-mono text-fg-3">{p.primaryObject}</span>}
                </span>
                {call.at ? <span className="shrink-0 font-mono text-[10.5px] text-fg-3 tabular">{localClockHM(call.at)}</span> : <span />}
              </div>
            ))}
          </div>
          {block.toolCount > peekTools.length && (
            <div className="mt-2 border-t border-line/60 pt-1.5 text-[11px] text-fg-3">
              {`点击展开全部 ${block.toolCount} 步`}
            </div>
          )}
        </aside>
      )}

      <div
        id={panelId}
        data-ws-fold-panel="process"
        data-ws-process-timeline=""
        data-open={detailOpen ? 'true' : 'false'}
        className="ws-tool-detail"
      >
        <div className="ws-tool-detail-inner">
          {detailMounted && (
            <div className="ml-2 border-l border-line-strong/60 pl-2.5 pt-0.5 pb-1">
              {visibleEntries.length > 0 ? (
                <>
                  <div className="space-y-0.5">
                    {visibleEntries.map((entry) => {
                      if (entry.kind === 'tool') {
                        const rowHit = activeRowId === entry.id || locateId === entry.id
                        return (
                          <TimelineToolRow
                            key={entry.id}
                            rowId={entry.id}
                            call={entry.tool}
                            highlight={rowHit}
                            forceExpanded={rowHit}
                            onBeforeExpand={onLockAnchor}
                          />
                        )
                      }
                      if (entry.kind === 'inbox') {
                        const rowHit = activeRowId === entry.item.id || locateId === entry.item.id
                        return (
                          <TimelineInboxRow
                            key={entry.id}
                            x={entry.item}
                            at={entry.at}
                            highlight={rowHit}
                            forceExpanded={rowHit}
                            onBeforeExpand={onLockAnchor}
                          />
                        )
                      }
                      const rowHit = activeRowId === entry.item.id || locateId === entry.item.id
                      return (
                        <TimelineActionRow
                          key={entry.id}
                          x={entry.item}
                          at={entry.at}
                          models={models}
                          highlight={rowHit}
                          forceExpanded={rowHit}
                          onBeforeExpand={onLockAnchor}
                        />
                      )
                    })}
                  </div>
                  {remainingCount > 0 && (
                    <div className="flex flex-wrap items-center gap-3 pt-1.5 pl-2 text-[12px]">
                      <button
                        type="button"
                        data-ws-timeline-more=""
                        onClick={() => {
                          onLockAnchor?.(rootRef.current)
                          setTimelineLimit((n) => n + TIMELINE_STEP)
                        }}
                        className="inline-flex items-center gap-1 font-medium text-accent hover:underline focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
                      >
                        <span>{t.ws.timelineMore}</span>
                        <span className="font-normal text-fg-3">{`（${t.ws.timelineRemaining(remainingCount)}）`}</span>
                      </button>
                      <button
                        type="button"
                        data-ws-timeline-all=""
                        onClick={() => {
                          onLockAnchor?.(rootRef.current)
                          setTimelineLimit(block.entries.length)
                        }}
                        className="text-fg-3 hover:text-fg hover:underline focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
                      >
                        {t.ws.timelineShowAll}
                      </button>
                    </div>
                  )}
                  {block.truncated && remainingCount === 0 && (
                    <div data-ws-process-truncated="" className="pt-1.5 pl-2 text-[11.5px] text-fg-3">
                      {t.ws.processTruncated(tools.length, block.toolCount)}
                    </div>
                  )}
                </>
              ) : (
                <div className="py-1 pl-1 text-[12px] text-fg-3">
                  {block.truncated
                    ? t.ws.processTruncated(0, block.toolCount)
                    : ariaLabel}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  )
})
