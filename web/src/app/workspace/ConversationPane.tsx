import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import {
  ArrowDown,
  ArrowLeft,
  ChevronDown,
  ChevronUp,
  Clock,
  HelpCircle,
  Loader2,
  MoreHorizontal,
  PanelRight,
  RotateCcw,
  Search,
  ShieldAlert,
  TriangleAlert,
  WifiOff,
  X,
} from 'lucide-react'
import { toast } from 'sonner'
import type { Schemas, Session } from '../../api/client'
import { useDecisions, useSessionDetail, useSessionTurns } from '../../api/queries'
import { t } from '../../i18n'
import { modelShort } from '../../lib/model'
import { findPendingToolPerm } from '../../lib/toolPerm'
import { mergePages } from '../../lib/turns'
import { cx, shortDuration, useDesktop, useNow } from '../../lib/util'
import {
  baseSessionName,
  effectiveInteractionTime,
  findMatchedOptimisticIds,
  isTimeoutOrNetworkError,
  readThreadScroll,
  reconcileOptimisticSends,
  sanitizeClientQuote,
  saveThreadScroll,
  titleContainsRole,
  type OptimisticSend,
  type QuoteRef,
  type SessionDisambig,
  type WebDelivery,
} from '../../lib/workspace'
import { canMessage } from '../messageBox'
import { clearQueuedEdit, useSessionQueuedEdits } from '../../lib/queuedEditStore'
import { selectWorkspaceStatus } from '../../lib/workspaceStatus'
import {
  compareIsoTimestamps,
  computeAppendedNewEntries,
  findLocateTarget,
  projectConversation,
  searchConversationBlocks,
} from '../../lib/workspaceView'
import { ErrorState, Skeleton, Tip } from '../../ui/base'
import { useMobileShell } from '../../mobile/shell/MobileContext'
import { MdScrollAnchorContext } from '../../ui/markdown'
import { RoleBadge, StatusDot } from '../../ui/marks'
import { Menu, type MenuItem } from '../../ui/overlay'
import { RefChip } from '../../ui/refmark'
import { useActions, useBusy } from '../actions'
import { type CommsRelay } from '../CommsDrawer'
import { type Handoff } from '../compact'
import { useSessionMenu } from '../menus'
import { useOpenAsk, useOpenThread, useParamPage } from '../nav'
import { sessionStateLine } from '../SessionDetail'
import {
  AssistantGroupBlock,
  BoundaryEventCard,
  DateDivider,
  OptimisticMessageRow,
  OrphanedEditDraftCard,
  QueuedMessageItem,
  UserMessageBubble,
} from './ConversationMessages'
import { parseLiveToolText } from '../../lib/toolPresentation'
import { ToolCapsuleBlock, ToolCategoryIcon } from './ToolCapsuleBlock'
import { SessionProjectAvatar } from './SessionAvatar'
import { WorkspaceComposer } from './WorkspaceComposer'
import { WsButton, WsIconButton } from './wsControls'

// 统一会话工作区对话阅读区（全面重构版）：
// - #01：外层加载/错误壳与已就绪正文组件 ConversationPaneReady（按 key={sessionKey} 控生命周期）完全拆分，零 Hook 顺序错误；
// - #04/#05：统一重试控制器沿用原 clientRequestId，断网入 unknown，POST 成功原地确认待快照接管去重；
// - #07/#13：时钟 useNow() 下沉至耗时叶节点，任意手动展开前统一锁锚（<= 4px）；
// - #21/#23/#24：可见条目 ID 增量计数、无碰撞 shrink-0 实例短码、单一状态派生优先级；
// - #27/#28/#29/#30：统一搜索关闭与临时展开分离、条目级索引与首按 Enter 跳 1/N、有界向前翻页定位、严格可见视口已读推进。

type RunTask = Schemas['RunTask']
type ScrollIntent = 'following' | 'reading' | 'locating'

const MAX_LOCATE_PAGES = 6

// 仅在实时耗时叶节点订阅 5s 时钟，杜绝整窗重渲染导致展开的代码块收起或表格横滚重置（#07）
function LiveElapsed({ iso }: { iso: string }) {
  const now = useNow()
  return <span className="shrink-0 text-fg-3 tabular">{shortDuration(iso, now)}</span>
}

export type ConversationPaneProps = {
  sessionKey: string
  listSession?: Session
  disambig?: SessionDisambig | string
  explicitOpen: boolean
  isObscured?: boolean
  locateId?: string | null
  detailOpen: boolean
  onToggleDetail: () => void
  onBackMobile?: () => void
  showMobileBack?: boolean
  optimisticList: readonly OptimisticSend[]
  onOptimisticSend: (entry: OptimisticSend) => void
  onSendConfirmed: (sessionKey: string, clientRequestId: string, ack?: { id?: string; delivery?: WebDelivery }) => void
  onSendUnknown: (sessionKey: string, clientRequestId: string) => void
  onSendFailed: (sessionKey: string, clientRequestId: string, error: string) => void
  onDiscardOptimistic: (sessionKey: string, clientRequestId: string) => void
  /** A4：权威快照接管已确认消息后从父级存储永久回收，防止滑出窗口后旧 v1 复活。 */
  onReclaimOptimistic?: (sessionKey: string, clientRequestIds: readonly string[]) => void
  /** B7：关闭定位未找到横幅时同步清理 URL ?locate= 参数。 */
  onClearLocate?: () => void
}

function normalizeDisambig(d?: SessionDisambig | string): SessionDisambig {
  if (!d) return { label: '', instanceTag: '', uniqueBadge: '', contextLabel: '' }
  if (typeof d === 'string') {
    const m = d.match(/^(#[a-zA-Z0-9]+)(?:\s*·\s*(.*))?$/)
    if (m) return { label: d, instanceTag: m[1], uniqueBadge: m[1], contextLabel: m[2] ?? '' }
    return { label: d, instanceTag: '', uniqueBadge: d, contextLabel: d }
  }
  return {
    ...d,
    uniqueBadge: d.uniqueBadge || d.instanceTag || d.label,
  }
}

// #01：外层加载与错误壳——所有 Hook 顺序恒定，未就绪或错误时绝不挂载内层对话正文，杜绝 React #310 / #300 崩溃
export function ConversationPane(props: ConversationPaneProps) {
  const { sessionKey, listSession } = props
  const detailQ = useSessionDetail(sessionKey)
  const turnsQ = useSessionTurns(sessionKey)
  const decisionsQ = useDecisions()

  const s: Session | undefined =
    detailQ.data?.session?.key === sessionKey
      ? detailQ.data.session
      : listSession?.key === sessionKey
        ? listSession
        : undefined

  if (detailQ.isError && !s) {
    return (
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center bg-[var(--ws-canvas,var(--bg))] p-6">
        <ErrorState error={detailQ.error} onRetry={() => detailQ.refetch()} />
      </div>
    )
  }

  if (!s) {
    return (
      <div data-ws-loading={sessionKey} className="flex min-h-0 flex-1 flex-col bg-[var(--ws-canvas,var(--bg))]">
        <div className="h-[56px] shrink-0 border-b border-line/75 bg-[var(--ws-canvas,var(--bg))] px-5 py-3">
          <Skeleton className="h-5 w-48" />
        </div>
        <div className="mx-auto w-full max-w-[760px] flex-1 space-y-4 px-6 py-6">
          <Skeleton className="ml-auto h-10 w-44 rounded-[16px]" />
          <Skeleton className="h-28 w-full rounded-[12px]" />
          <Skeleton className="h-20 w-5/6 rounded-[12px]" />
        </div>
      </div>
    )
  }

  const handoffs = (detailQ.data?.session?.key === sessionKey ? detailQ.data.handoffs : []) as Handoff[]
  const relays = (detailQ.data?.session?.key === sessionKey ? detailQ.data.relays : []) as CommsRelay[]

  return (
    <ConversationPaneReady
      key={sessionKey}
      {...props}
      s={s}
      handoffs={handoffs}
      relays={relays}
      turnsQ={turnsQ}
      decisions={decisionsQ.data ?? []}
    />
  )
}

function ConversationPaneReady({
  sessionKey,
  s,
  handoffs,
  relays,
  turnsQ,
  decisions,
  disambig: rawDisambig,
  explicitOpen,
  isObscured = false,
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
  onReclaimOptimistic,
  onClearLocate,
}: ConversationPaneProps & {
  s: Session
  handoffs: Handoff[]
  relays: CommsRelay[]
  turnsQ: ReturnType<typeof useSessionTurns>
  decisions: Schemas['Decision'][]
}) {
  const desktop = useDesktop()
  const mobileShell = useMobileShell()
  const useFloatingDock = !mobileShell.active
  const openAsk = useOpenAsk()
  const openThread = useOpenThread()
  const openNewReq = useParamPage('new')[1]
  const buildMenu = useSessionMenu()
  const { markSessionRead, queryReplyStatus, replySessionRaw, cancelSessionCompact } = useActions()
  const [cancellingCompact, wrapCancelCompact] = useBusy()

  const disambig = useMemo(() => normalizeDisambig(rawDisambig), [rawDisambig])

  const decisionsByCode = useMemo(() => {
    const map = new Map<string, string>()
    for (const d of decisions) {
      if (d.code) map.set(d.code, (d.question || d.short_title || '').trim())
    }
    return map
  }, [decisions])

  const pages = useMemo(() => (turnsQ.isPending ? [] : (turnsQ.data?.pages ?? [])), [turnsQ.isPending, turnsQ.data])
  const turns = useMemo(() => mergePages(pages), [pages])
  const pending = useMemo(() => pages[0]?.pending ?? [], [pages])
  const models = pages[0]?.agent_models ?? {}

  // A4：服务端权威 turns / pending 一旦匹配到已确认记录，立刻从父级存储永久回收，避免滑出缓存窗后旧 v1 复活
  const matchedOptimisticIds = useMemo(
    () => findMatchedOptimisticIds(optimisticList, turns, pending),
    [optimisticList, turns, pending],
  )
  useEffect(() => {
    if (matchedOptimisticIds.length > 0 && onReclaimOptimistic) {
      onReclaimOptimistic(sessionKey, matchedOptimisticIds)
    }
  }, [matchedOptimisticIds, onReclaimOptimistic, sessionKey])

  const pendingOptimistic = useMemo(
    () => reconcileOptimisticSends(optimisticList, turns, pending),
    [optimisticList, turns, pending],
  )

  // A1：行外持久化队列编辑草稿——若正在编辑的待送消息已移出 pending（送达进入 turn.inbox 或被撤回），保留独立恢复卡
  const sessionQueuedEdits = useSessionQueuedEdits(sessionKey)
  const pendingIdSet = useMemo(() => new Set(pending.map((p) => p.id)), [pending])
  const deliveredInboxIdSet = useMemo(() => {
    const ids = new Set<string>()
    for (const turn of turns) {
      for (const m of turn.inbox ?? []) {
        if (m.id) ids.add(m.id)
      }
    }
    return ids
  }, [turns])
  const orphanedDrafts = useMemo(
    () => sessionQueuedEdits.filter((d) => !pendingIdSet.has(d.messageId)),
    [sessionQueuedEdits, pendingIdSet],
  )

  // 先粗判最后一个真实开放轮，再经统一状态选择器派生 5 类事实（#24 / B9）
  const lastOpenTurn = useMemo(() => {
    for (let i = turns.length - 1; i >= 0; i--) {
      if (!turns[i].standalone) return !turns[i].end ? turns[i] : undefined
    }
    return undefined
  }, [turns])

  const statusFacts = useMemo(
    () =>
      selectWorkspaceStatus(s, {
        hasOpenTurn: !!lastOpenTurn,
        activeTurnStart: lastOpenTurn?.start,
      }),
    [s, lastOpenTurn],
  )

  const runningTasks = useMemo<RunTask[]>(
    () => (statusFacts.displayState === 'done' || statusFacts.isEnded ? [] : (pages[0]?.running ?? [])),
    [statusFacts.displayState, statusFacts.isEnded, pages],
  )
  const bgTasks = useMemo(
    () => (statusFacts.isActivelyRunning ? runningTasks.filter((tk) => tk.kind === 'shell' || tk.kind === 'agent') : []),
    [statusFacts.isActivelyRunning, runningTasks],
  )

  const projection = useMemo(
    () =>
      projectConversation(turns, pending, pendingOptimistic, {
        isActivelyRunning: statusFacts.isActivelyRunning,
        isSessionEnded: statusFacts.isEnded,
      }),
    [turns, pending, pendingOptimistic, statusFacts.isActivelyRunning, statusFacts.isEnded],
  )

  // 会话内瞬态状态（因 key={sessionKey} 挂载即隔离，切会话零污染）
  const [quote, setQuote] = useState<QuoteRef | null>(null)
  const [searchOpen, setSearchOpen] = useState(false)
  const [searchQ, setSearchQ] = useState('')
  const [searchEpoch, setSearchEpoch] = useState(0)
  const [hitIndex, setHitIndex] = useState(-1)
  const [tempExpandedProcesses, setTempExpandedProcesses] = useState<Set<string>>(() => new Set())
  const [tempExpandedEarly, setTempExpandedEarly] = useState<Set<string>>(() => new Set())
  const [unseenCount, setUnseenCount] = useState(0)
  const [awayFromBottom, setAwayFromBottom] = useState(false)
  const [returnScrollTop, setReturnScrollTop] = useState<number | null>(null)
  const [headerEl, setHeaderEl] = useState<HTMLDivElement | null>(null)
  const [headerHeight, setHeaderHeight] = useState<number | undefined>(undefined)
  const [dockHeight, setDockHeight] = useState<number>(0)

  // locateId 状态机（#29 / B7）
  const [locateState, setLocateState] = useState<'idle' | 'searching' | 'found' | 'not_found'>('idle')
  const [locateActiveId, setLocateActiveId] = useState<string | null>(null)
  const [locateActiveRowId, setLocateActiveRowId] = useState<string | null>(null)
  const [locateBudget, setLocateBudget] = useState(MAX_LOCATE_PAGES)
  const locateFetchedRef = useRef(0)
  const locateCancelledRef = useRef(false)
  const lastLocateKeyRef = useRef<string>('')
  const dismissedLocateKeyRef = useRef<string>('')

  const scrollWrapRef = useRef<HTMLDivElement>(null)
  const scrollRef = useRef<HTMLDivElement>(null)
  const listInnerRef = useRef<HTMLDivElement>(null)
  const topSentinelRef = useRef<HTMLDivElement>(null)
  const bottomSentinelRef = useRef<HTMLDivElement>(null)
  const fillComposerRef = useRef<((text: string) => boolean) | null>(null)
  const scrollIntentRef = useRef<ScrollIntent>('following')
  const anchorRef = useRef<{ entry?: string; proc?: string; el?: HTMLElement | null; top: number } | null>(null)
  const preSearchAnchorRef = useRef<{ entry?: string; proc?: string; offsetTop?: number; scrollTop: number; intent: ScrollIntent } | null>(null)
  const anchorTimerRef = useRef<number | null>(null)
  const prevPagesRef = useRef(0)
  const prevScrollHRef = useRef(0)
  const prevClientHRef = useRef(0)
  const prevScrollTopRef = useRef(0)
  const [rightPeekFits, setRightPeekFits] = useState(false)
  const programmaticScrollBottomRef = useRef(false)
  const prevVisibleIdsRef = useRef<string[]>([])
  const prevOptimisticIdsRef = useRef<Set<string>>(new Set())
  const seenOptimisticReqIdsRef = useRef<Set<string>>(new Set())
  const restoredRef = useRef(false)
  const lastReadSentRef = useRef<string>('')
  const readInFlightRef = useRef(false)

  // B8：统一重算离底距离，不仅依赖 scroll 事件，在展开过程/进展/代码块或容器尺寸变化后也立即刷新「回到最新」
  const syncBottomDistance = useCallback((el: HTMLDivElement | null) => {
    if (!el) return
    const dist = el.scrollHeight - el.scrollTop - el.clientHeight
    setAwayFromBottom(dist > 64)
  }, [])

  // 测量移动端顶栏高度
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

  // 二分法捕获当前可视顶部消息节点与精确像素偏移（<= 4px 锚点保持）
  const captureAnchor = useCallback(
    (el: HTMLDivElement) => {
      const nodes = el.querySelectorAll<HTMLElement>('[data-entry]:not([data-entry=""]), [data-ws-process]:not([data-ws-process=""])')
      const len = nodes.length
      if (!len) {
        anchorRef.current = null
        return
      }
      const er = el.getBoundingClientRect()
      const cutoff = er.top + 8
      let lo = 0
      let hi = len - 1
      let found: { entry?: string; proc?: string; el: HTMLElement; top: number } | null = null
      while (lo <= hi) {
        const mid = (lo + hi) >> 1
        const node = nodes[mid]
        const r = node.getBoundingClientRect()
        if (r.bottom >= cutoff) {
          const entry = node.dataset.entry || ''
          const proc = node.dataset.wsProcess || ''
          if (entry || proc) found = { entry: entry || undefined, proc: proc || undefined, el: node, top: r.top - er.top }
          hi = mid - 1
        } else {
          lo = mid + 1
        }
      }
      if (found) {
        anchorRef.current = found
        if (found.entry) {
          saveThreadScroll(sessionKey, {
            atBottom: false,
            entryId: found.entry,
            offsetTop: found.top,
            scrollTop: el.scrollTop,
            savedAt: Date.now(),
          })
        }
      }
    },
    [sessionKey],
  )

  const restoreAnchor = useCallback((el: HTMLDivElement) => {
    const a = anchorRef.current
    if (!a) return
    let node: HTMLElement | null = a.el && el.contains(a.el) ? a.el : null
    if (!node && a.proc) {
      node = el.querySelector<HTMLElement>(`[data-ws-process="${CSS.escape(a.proc)}"]`)
    }
    if (!node && a.entry) {
      node = el.querySelector<HTMLElement>(`[data-entry="${CSS.escape(a.entry)}"]`)
    }
    if (!node) return
    const er = el.getBoundingClientRect()
    const delta = node.getBoundingClientRect().top - er.top - a.top
    // 2px 死区：避免静止状态下浏览器亚像素取整反复微调 scrollTop 引发轻微上下抖动
    if (Math.abs(delta) >= 2) {
      el.scrollTop = Math.max(0, el.scrollTop + delta)
    }
  }, [])

  // #13 / B8：所有手动展开（过程胶囊、工具明细、内部消息、较早进展、长代码块）统一先锁起点、退出贴底，并在下一帧刷新离底距离
  const lockAnchor = useCallback((targetEl: HTMLElement | null) => {
    const el = scrollRef.current
    if (!el || !targetEl) return
    const er = el.getBoundingClientRect()
    const tr = targetEl.getBoundingClientRect()
    const entry = targetEl.dataset.entry || targetEl.closest<HTMLElement>('[data-entry]')?.dataset.entry || undefined
    const proc = targetEl.dataset.wsProcess || targetEl.closest<HTMLElement>('[data-ws-process]')?.dataset.wsProcess || undefined
    scrollIntentRef.current = 'reading'
    anchorRef.current = {
      el: targetEl,
      entry,
      proc,
      top: tr.top - er.top,
    }
    window.requestAnimationFrame(() => {
      if (scrollRef.current === el) {
        restoreAnchor(el)
        syncBottomDistance(el)
      }
    })
  }, [restoreAnchor, syncBottomDistance])

  // #30 / A3 / P0-02：严格已读守门——必须满足：显式打开 + 正文加载成功且非错误/加载态 + 已覆盖可见内容 + 无详情遮挡 + 页面可见 + 真实尾项露出在真实未遮挡视口内
  const turnsLoaded = turnsQ.isSuccess && !turnsQ.isPending && !turnsQ.isError
  const turnsReadyForRead =
    turnsLoaded &&
    !turnsQ.isFetching &&
    (projection.blocks.length > 0 || (s.unread_count ?? 0) === 0)

  // P0-02：直接读取真实 DOM 布局矩形计算悬浮底栏/状态条/草稿恢复卡的遮挡边界，绝不依赖可能滞后一帧的 dockHeight 状态
  const computeVisibleViewportBounds = useCallback((): { top: number; bottom: number; hasLayout: boolean } | null => {
    const el = scrollRef.current
    if (!el) return null
    const er = el.getBoundingClientRect()
    if (er.height <= 0) {
      return { top: er.top, bottom: er.bottom, hasLayout: false }
    }
    let visibleBottom = er.bottom
    if (useFloatingDock) {
      const scope = scrollWrapRef.current
      const occluders = scope?.querySelectorAll<HTMLElement>('[data-ws-dock-body], [data-ws-dock-above], [data-ws-status-bar]')
      let foundDockRect = false
      if (occluders) {
        for (const occ of occluders) {
          const r = occ.getBoundingClientRect()
          if (r.height > 0 && r.width > 0) {
            foundDockRect = true
            visibleBottom = Math.min(visibleBottom, r.top)
          }
        }
      }
      if (!foundDockRect && dockHeight > 0) {
        visibleBottom = Math.min(visibleBottom, er.bottom - dockHeight)
      }
    }
    return { top: er.top, bottom: visibleBottom, hasLayout: true }
  }, [dockHeight, useFloatingDock])

  const isTailVisibleInViewport = useCallback((): boolean => {
    const el = scrollRef.current
    const sentinel = bottomSentinelRef.current
    if (!el || !sentinel) return false
    const bounds = computeVisibleViewportBounds()
    if (!bounds) return false
    const sr = sentinel.getBoundingClientRect()
    // jsdom 无真实布局（高度和坐标全为 0）时退回 scrollTop 距离判定
    if (!bounds.hasLayout && sr.top === 0) {
      return el.scrollHeight - el.scrollTop - el.clientHeight < 44
    }
    // 悬浮底栏/恢复卡已盖满滚动视口时，绝不标已读
    if (bounds.bottom <= bounds.top + 8) return false
    // 末尾哨兵必须位于真实遮挡区上方（仅留 2px 亚像素容差）
    if (sr.top > bounds.bottom + 2 || sr.bottom < bounds.top) return false
    // 同时校验最后一条渲染节点（正文或过程块）确实已在未遮挡视口内露出主体
    const tailNodes = el.querySelectorAll<HTMLElement>('[data-entry]:not([data-entry=""]), [data-ws-process]:not([data-ws-process=""])')
    const lastNode = tailNodes.length > 0 ? tailNodes[tailNodes.length - 1] : null
    if (lastNode) {
      const lr = lastNode.getBoundingClientRect()
      if (lr.height > 0) {
        if (lr.bottom > bounds.bottom + 2) return false
        const visibleOverlap = Math.min(lr.bottom, bounds.bottom) - Math.max(lr.top, bounds.top)
        if (visibleOverlap < Math.min(lr.height, 16)) return false
      }
    }
    return true
  }, [computeVisibleViewportBounds])

  const maybeAdvanceRead = useCallback(() => {
    if (!explicitOpen || isObscured || readInFlightRef.current || !turnsReadyForRead) return
    if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return
    if (!isTailVisibleInViewport()) return

    // A3 / V3 #03 / P0-03：仅以符合服务端未读语义的已加载正式答复/待处理决策时间作为安全已读上限，
    // 绝不因普通工具、内部过程或未加载正文时的元信息回退提前推进 cursor_at。
    const loadedLatest = projection.lastLoadedAt
    if (!loadedLatest || projection.blocks.length === 0) return

    const metaLatest = effectiveInteractionTime(s)
    let cursor = loadedLatest
    if (metaLatest && compareIsoTimestamps(metaLatest, loadedLatest) < 0) {
      cursor = metaLatest
    }
    if (!cursor) return

    if (s.read_cursor_at && compareIsoTimestamps(cursor, s.read_cursor_at) <= 0) return
    const token = `${s.key}@${cursor}`
    if (lastReadSentRef.current === token) return
    lastReadSentRef.current = token
    readInFlightRef.current = true
    void markSessionRead(s.key, cursor).then(
      (res) => {
        readInFlightRef.current = false
        if (!res) {
          if (lastReadSentRef.current === token) lastReadSentRef.current = ''
        }
      },
      () => {
        readInFlightRef.current = false
        if (lastReadSentRef.current === token) lastReadSentRef.current = ''
      },
    )
  }, [
    explicitOpen,
    isObscured,
    turnsReadyForRead,
    isTailVisibleInViewport,
    s,
    projection.lastLoadedAt,
    projection.blocks.length,
    markSessionRead,
  ])

  useEffect(() => {
    const onVis = () => {
      if (document.visibilityState === 'visible') maybeAdvanceRead()
    }
    document.addEventListener('visibilitychange', onVis)
    return () => document.removeEventListener('visibilitychange', onVis)
  }, [maybeAdvanceRead])

  // 详情遮挡解除、悬浮底栏高度更新（含恢复卡出现/收起）或会话元信息补齐后重新校验真实可见性
  useEffect(() => {
    if (!isObscured) maybeAdvanceRead()
  }, [isObscured, dockHeight, maybeAdvanceRead])

  // 滚动容器同步：首次恢复位置 / 加载历史保锚 / 新消息增量计数（按可见条目 ID，#21）
  useLayoutEffect(() => {
    const el = scrollRef.current
    if (!el || turnsQ.isPending) return

    const curIds = projection.visibleEntryIds
    const curOptIds = new Set(pendingOptimistic.map((o) => o.serverId || `opt:${o.clientRequestId}`))

    if (!restoredRef.current) {
      restoredRef.current = true
      if (!locateId) {
        const saved = readThreadScroll(sessionKey)
        if (saved && !saved.atBottom) {
          scrollIntentRef.current = 'reading'
          if (saved.entryId) {
            const node = el.querySelector<HTMLElement>(`[data-entry="${CSS.escape(saved.entryId)}"]`)
            if (node && typeof saved.offsetTop === 'number') {
              const er = el.getBoundingClientRect()
              const nr = node.getBoundingClientRect()
              el.scrollTop = Math.max(0, el.scrollTop + (nr.top - er.top) - saved.offsetTop)
              anchorRef.current = { entry: saved.entryId, el: node, top: saved.offsetTop }
            } else {
              el.scrollTop = saved.scrollTop
            }
          } else {
            el.scrollTop = saved.scrollTop
          }
          setAwayFromBottom(el.scrollHeight - el.scrollTop - el.clientHeight > 64)
        } else {
          el.scrollTop = el.scrollHeight
          scrollIntentRef.current = 'following'
          setAwayFromBottom(false)
          maybeAdvanceRead()
        }
      }
      prevPagesRef.current = pages.length
      prevScrollHRef.current = el.scrollHeight
      prevClientHRef.current = el.clientHeight
      prevScrollTopRef.current = el.scrollTop
      prevVisibleIdsRef.current = curIds
      prevOptimisticIdsRef.current = curOptIds
      for (const o of optimisticList) seenOptimisticReqIdsRef.current.add(o.clientRequestId)
      return
    }

    // V3 #05：用 clientRequestId 串联乐观行、HTTP 回执、服务端 pending 与 turn.inbox，任意先后顺序同一发送最多计 1 次
    const replacedServerIds = new Set<string>()
    for (const o of optimisticList) {
      seenOptimisticReqIdsRef.current.add(o.clientRequestId)
      if (o.serverId) replacedServerIds.add(o.serverId)
    }
    for (const p of pending) {
      if (p.client_request_id && seenOptimisticReqIdsRef.current.has(p.client_request_id)) {
        replacedServerIds.add(p.id)
      }
    }
    for (const tr of turns) {
      for (const m of tr.inbox ?? []) {
        if (m.client_request_id && seenOptimisticReqIdsRef.current.has(m.client_request_id)) {
          replacedServerIds.add(m.id)
        }
      }
    }

    if (pages.length > prevPagesRef.current && prevPagesRef.current > 0) {
      // 加载更早一页：精确维持当前阅读锚点
      if (anchorRef.current) restoreAnchor(el)
      else el.scrollTop += el.scrollHeight - prevScrollHRef.current
    } else {
      const added = computeAppendedNewEntries(prevVisibleIdsRef.current, curIds, replacedServerIds)
      if (added > 0) {
        if (scrollIntentRef.current === 'following') {
          el.scrollTop = el.scrollHeight
          setAwayFromBottom(false)
          maybeAdvanceRead()
        } else {
          restoreAnchor(el)
          setUnseenCount((n) => n + added)
        }
      } else if (scrollIntentRef.current === 'following' && Math.abs(el.scrollHeight - prevScrollHRef.current) >= 2) {
        el.scrollTop = el.scrollHeight
        maybeAdvanceRead()
      } else if (scrollIntentRef.current !== 'following' && Math.abs(el.scrollHeight - prevScrollHRef.current) >= 2) {
        restoreAnchor(el)
        syncBottomDistance(el)
      }
    }

    if (scrollIntentRef.current !== 'following' && Math.abs(el.scrollHeight - prevScrollHRef.current) >= 2) {
      syncBottomDistance(el)
    }

    prevPagesRef.current = pages.length
    prevScrollHRef.current = el.scrollHeight
    prevClientHRef.current = el.clientHeight
    prevScrollTopRef.current = el.scrollTop
    prevVisibleIdsRef.current = curIds
    prevOptimisticIdsRef.current = curOptIds
  })

  // 容器尺寸变化（详情开合、视口缩放、软键盘升降、图片加载、过程/代码展开）：
  // V3 #06：同时追踪 scrollHeight 与 clientHeight 变化，视口单独缩小时保持贴底或及时弹出「回到最新」；
  // V3 #12：实测右侧真实可用留白宽度决定是否开启超宽悬停速览，杜绝 1680px 含侧栏右缘裁切。
  useEffect(() => {
    const el = scrollRef.current
    const inner = listInnerRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const syncPeek = () => {
      if (!inner) return
      const gutter = (el.clientWidth - inner.clientWidth) / 2
      setRightPeekFits((prev) => {
        const next = gutter >= 328
        return prev === next ? prev : next
      })
    }
    syncPeek()
    const sync = () => {
      syncPeek()
      const nextH = el.scrollHeight
      const nextClientH = el.clientHeight
      const hChanged = Math.abs(nextH - prevScrollHRef.current) >= 2
      const cChanged = Math.abs(nextClientH - prevClientHRef.current) >= 2
      if (!hChanged && !cChanged) return
      if (scrollIntentRef.current === 'following') {
        el.scrollTop = nextH
        setAwayFromBottom(false)
        maybeAdvanceRead()
      } else {
        restoreAnchor(el)
        syncBottomDistance(el)
      }
      prevScrollHRef.current = nextH
      prevClientHRef.current = nextClientH
    }
    const ro = new ResizeObserver(sync)
    ro.observe(el)
    if (inner) ro.observe(inner)
    return () => {
      ro.disconnect()
      if (anchorTimerRef.current !== null) window.clearTimeout(anchorTimerRef.current)
    }
  }, [restoreAnchor, syncBottomDistance, maybeAdvanceRead])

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

  // #29 / B7：响应同会话 locateId 变化与有界向前翻页定位，关闭未找到横幅后不再重复触发
  useEffect(() => {
    const target = (locateId ?? '').trim()
    const composite = `${sessionKey}::${target}`
    if (!target) {
      setLocateState('idle')
      setLocateActiveId(null)
      setLocateActiveRowId(null)
      lastLocateKeyRef.current = ''
      dismissedLocateKeyRef.current = ''
      return
    }
    if (lastLocateKeyRef.current !== composite) {
      lastLocateKeyRef.current = composite
      dismissedLocateKeyRef.current = ''
      locateFetchedRef.current = 0
      locateCancelledRef.current = false
      setLocateBudget(MAX_LOCATE_PAGES)
      setLocateState('searching')
      setLocateActiveId(null)
      setLocateActiveRowId(null)
    }
  }, [sessionKey, locateId])

  useEffect(() => {
    const target = (locateId ?? '').trim()
    const composite = `${sessionKey}::${target}`
    if (!target || turnsQ.isPending || locateCancelledRef.current) return
    if (dismissedLocateKeyRef.current === composite) return
    if (locateState === 'found' && locateActiveId) return

    const found = findLocateTarget(projection.blocks, target)
    if (found) {
      setLocateState('found')
      setLocateActiveId(found.entryId)
      setLocateActiveRowId(found.rowId ?? null)
      if (found.processKey) {
        setTempExpandedProcesses((prev) => new Set(prev).add(found.processKey!))
      }
      if (found.earlyCommentaryGroupKey) {
        setTempExpandedEarly((prev) => new Set(prev).add(found.earlyCommentaryGroupKey!))
      }
      scrollIntentRef.current = 'locating'
      window.requestAnimationFrame(() => {
        window.requestAnimationFrame(() => {
          const el = scrollRef.current
          if (!el) return
          const node =
            (found.rowId ? el.querySelector<HTMLElement>(`[data-ws-row-id="${CSS.escape(found.rowId)}"]`) : null) ??
            el.querySelector<HTMLElement>(`[data-entry="${CSS.escape(found.entryId)}"]`) ??
            el.querySelector<HTMLElement>(`[data-ws-process="${CSS.escape(found.entryId)}"]`)
          if (node) {
            const er = el.getBoundingClientRect()
            const nr = node.getBoundingClientRect()
            const targetOffset = Math.round(Math.max(72, (el.clientHeight - dockHeight) * 0.28))
            el.scrollTop = Math.max(0, el.scrollTop + nr.top - er.top - targetOffset)
            anchorRef.current = { el: node, entry: found.entryId, proc: found.processKey, top: targetOffset }
            syncBottomDistance(el)
          }
        })
      })
      return
    }

    if (turnsQ.hasNextPage && locateFetchedRef.current < locateBudget) {
      setLocateState('searching')
      if (!turnsQ.isFetchingNextPage) {
        locateFetchedRef.current += 1
        void turnsQ.fetchNextPage()
      }
      return
    }

    setLocateState('not_found')
  }, [
    sessionKey,
    locateId,
    locateState,
    locateActiveId,
    locateBudget,
    turnsQ,
    projection.blocks,
    dockHeight,
    syncBottomDistance,
  ])

  // #27 / #28 / B6：统一逐行搜索索引、首次 Enter 跳 1/N、关闭清词并按条目锚点恢复原位
  const searchHits = useMemo(() => searchConversationBlocks(projection.blocks, searchQ), [projection.blocks, searchQ])
  const activeHit = hitIndex >= 0 && hitIndex < searchHits.length ? searchHits[hitIndex] : null

  const openSearch = useCallback(() => {
    const el = scrollRef.current
    if (el && !searchOpen) {
      captureAnchor(el)
      const a = anchorRef.current
      preSearchAnchorRef.current = {
        entry: a?.entry,
        proc: a?.proc,
        offsetTop: a?.top,
        scrollTop: el.scrollTop,
        intent: scrollIntentRef.current,
      }
    }
    setSearchEpoch((n) => n + 1)
    setSearchOpen(true)
  }, [searchOpen, captureAnchor])

  const closeSearch = useCallback(() => {
    setSearchOpen(false)
    setSearchQ('')
    setSearchEpoch((n) => n + 1)
    setHitIndex(-1)
    setTempExpandedProcesses(new Set())
    setTempExpandedEarly(new Set())
    setReturnScrollTop(null)
    const saved = preSearchAnchorRef.current
    preSearchAnchorRef.current = null
    const el = scrollRef.current
    if (saved && el) {
      scrollIntentRef.current = saved.intent
      window.requestAnimationFrame(() => {
        if (scrollRef.current !== el) return
        if (saved.intent === 'following') {
          el.scrollTop = el.scrollHeight
          setAwayFromBottom(false)
          return
        }
        let restored = false
        if ((saved.entry || saved.proc) && typeof saved.offsetTop === 'number') {
          const node =
            (saved.entry ? el.querySelector<HTMLElement>(`[data-entry="${CSS.escape(saved.entry)}"]`) : null) ??
            (saved.proc ? el.querySelector<HTMLElement>(`[data-ws-process="${CSS.escape(saved.proc)}"]`) : null)
          if (node) {
            const er = el.getBoundingClientRect()
            const nr = node.getBoundingClientRect()
            el.scrollTop = Math.max(0, el.scrollTop + (nr.top - er.top) - saved.offsetTop)
            restored = true
          }
        }
        if (!restored) el.scrollTop = saved.scrollTop
        syncBottomDistance(el)
      })
    }
  }, [syncBottomDistance])

  const toggleSearch = useCallback(() => {
    if (searchOpen) closeSearch()
    else openSearch()
  }, [searchOpen, closeSearch, openSearch])

  const jumpToMatch = useCallback(
    (rawIdx: number) => {
      const el = scrollRef.current
      if (!el || !searchHits.length) return
      const clamped = ((rawIdx % searchHits.length) + searchHits.length) % searchHits.length
      const hit = searchHits[clamped]
      setHitIndex(clamped)
      // P1-08：每次显式搜索跳转推进搜索生命周期，确保先前手动收起的代码块重新展开
      setSearchEpoch((n) => n + 1)
      if (returnScrollTop === null) setReturnScrollTop(el.scrollTop)

      // 仅临时展开当前命中的折叠块（含早期进展与过程内超 12 条行），绝不覆盖用户手动收起态（#27 / B6）
      setTempExpandedProcesses(hit.processKey ? new Set([hit.processKey]) : new Set())
      setTempExpandedEarly(hit.earlyCommentaryGroupKey ? new Set([hit.earlyCommentaryGroupKey]) : new Set())
      scrollIntentRef.current = 'locating'

      const findMatchTextRect = (
        root: HTMLElement,
        kwLower: string,
      ): { rect: DOMRect; hScroller: HTMLElement | null } | null => {
        if (!kwLower || typeof document.createTreeWalker !== 'function') return null
        const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
        const textNodes: { node: Text; start: number; end: number }[] = []
        let combinedLower = ''
        let cur: Node | null = walker.nextNode()
        while (cur) {
          const textNode = cur as Text
          const parentEl = textNode.parentElement
          if (parentEl && !parentEl.closest('[data-ws-code-chrome]')) {
            const txt = textNode.textContent ?? ''
            if (txt) {
              const idx = txt.toLowerCase().indexOf(kwLower)
              if (idx >= 0) {
                try {
                  const range = document.createRange()
                  range.setStart(textNode, idx)
                  range.setEnd(textNode, Math.min(txt.length, idx + kwLower.length))
                  const rr = range.getBoundingClientRect()
                  if (rr.height > 0 || rr.width > 0) {
                    return { rect: rr, hScroller: parentEl.closest<HTMLElement>('[data-ws-hscroll]') }
                  }
                } catch {
                  // 忽略异常节点范围
                }
              }
              const start = combinedLower.length
              combinedLower += txt.toLowerCase()
              textNodes.push({ node: textNode, start, end: combinedLower.length })
            }
          }
          cur = walker.nextNode()
        }
        // 跨节点匹配（如含行内强调或编号印记拆分文本节点）
        const crossIdx = combinedLower.indexOf(kwLower)
        if (crossIdx >= 0) {
          const crossEnd = crossIdx + kwLower.length
          const startSeg = textNodes.find((s) => crossIdx >= s.start && crossIdx < s.end)
          const endSeg = textNodes.find((s) => crossEnd > s.start && crossEnd <= s.end)
          if (startSeg && endSeg) {
            try {
              const range = document.createRange()
              range.setStart(startSeg.node, crossIdx - startSeg.start)
              range.setEnd(endSeg.node, crossEnd - endSeg.start)
              const rr = range.getBoundingClientRect()
              if (rr.height > 0 || rr.width > 0) {
                return {
                  rect: rr,
                  hScroller: startSeg.node.parentElement?.closest<HTMLElement>('[data-ws-hscroll]') ?? null,
                }
              }
            } catch {
              // 忽略异常范围
            }
          }
        }
        return null
      }

      // 等两帧让折叠过程/代码/较早进展完成展开与布局，再精准滚到实际匹配文字
      window.requestAnimationFrame(() => {
        window.requestAnimationFrame(() => {
          const container = scrollRef.current
          if (!container) return
          const node =
            hit.targetType === 'process_row' && hit.rowId
              ? container.querySelector<HTMLElement>(`[data-ws-row-id="${CSS.escape(hit.rowId)}"]`) ??
                (hit.processKey ? container.querySelector<HTMLElement>(`[data-ws-process="${CSS.escape(hit.processKey)}"]`) : null)
              : container.querySelector<HTMLElement>(`[data-entry="${CSS.escape(hit.entryId)}"]`)
          if (node) {
            const er = container.getBoundingClientRect()
            let targetRect = node.getBoundingClientRect()
            let hScroller: HTMLElement | null = null
            // V3 #08 / P1-08：精确定位到正文/展开长代码块内首个实际匹配文字节点（跳过代码块工具栏/收起按钮）
            const kw = searchQ.trim().toLowerCase()
            if (hit.targetType === 'entry' && kw) {
              const matched = findMatchTextRect(node, kw)
              if (matched) {
                targetRect = matched.rect
                hScroller = matched.hScroller
              }
            }
            if (hScroller && hScroller.scrollWidth > hScroller.clientWidth) {
              const hr = hScroller.getBoundingClientRect()
              if (targetRect.left < hr.left + 16 || targetRect.right > hr.right - 16) {
                const desiredLeft = Math.max(0, hScroller.scrollLeft + (targetRect.left - hr.left) - 40)
                hScroller.scrollLeft = desiredLeft
              }
            }
            const bounds = computeVisibleViewportBounds()
            const visibleH =
              bounds && bounds.hasLayout
                ? Math.max(120, bounds.bottom - bounds.top)
                : Math.max(120, container.clientHeight - (useFloatingDock ? dockHeight : 0))
            const desiredTop = Math.round(Math.min(Math.max(56, visibleH * 0.35), visibleH - 56))
            const targetTop = Math.max(0, container.scrollTop + targetRect.top - er.top - desiredTop)
            container.scrollTo({ top: targetTop, behavior: 'auto' })
            // 记录滚动后 node 的真实相对偏移（而非 targetRect 的 desiredTop），避免下一次 ResizeObserver 把视口拉回块顶
            const postNodeTop = node.getBoundingClientRect().top - er.top
            anchorRef.current = {
              el: node,
              entry: hit.targetType === 'entry' ? hit.entryId : undefined,
              proc: hit.processKey,
              top: postNodeTop,
            }
            syncBottomDistance(container)
          }
        })
      })
    },
    [searchHits, searchQ, returnScrollTop, dockHeight, useFloatingDock, computeVisibleViewportBounds, syncBottomDistance],
  )

  const handleClearTempProcess = useCallback((anchorKey: string) => {
    setTempExpandedProcesses((prev) => {
      if (!prev.has(anchorKey)) return prev
      const next = new Set(prev)
      next.delete(anchorKey)
      return next
    })
  }, [])

  const handleQuote = useCallback((q: QuoteRef) => {
    setQuote(sanitizeClientQuote(q))
  }, [])

  const handleMoveToComposer = useCallback((txt: string) => {
    fillComposerRef.current?.(txt)
  }, [])

  const handleAfterMutate = useCallback(() => {
    void turnsQ.refetch()
  }, [turnsQ])

  const scrollToBottom = () => {
    const el = scrollRef.current
    if (!el) return
    scrollIntentRef.current = 'following'
    programmaticScrollBottomRef.current = true
    anchorRef.current = null
    setUnseenCount(0)
    el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
    saveThreadScroll(sessionKey, { atBottom: true, scrollTop: el.scrollHeight, savedAt: Date.now() })
    // #30：不在此处乐观标已读，仅在已实际贴底且末条进入视口时推进
    window.requestAnimationFrame(() => {
      if (scrollIntentRef.current === 'following' && isTailVisibleInViewport()) {
        programmaticScrollBottomRef.current = false
        setAwayFromBottom(false)
        maybeAdvanceRead()
      }
    })
  }

  const handleReturnOrigin = () => {
    const el = scrollRef.current
    if (!el || returnScrollTop === null) return
    scrollIntentRef.current = 'reading'
    el.scrollTo({ top: returnScrollTop, behavior: 'smooth' })
    setReturnScrollTop(null)
  }

  // #04 / #05：统一状态查询与重试控制器——重放同一意图严格沿用原 clientRequestId，断网同样入 unknown
  const handleCheckOptimisticStatus = async (entry: OptimisticSend) => {
    const res = await queryReplyStatus(entry.sessionKey, entry.clientRequestId)
    if (!res) return
    if (res.found) {
      onSendConfirmed(entry.sessionKey, entry.clientRequestId, { id: res.id, delivery: res.delivery })
      void turnsQ.refetch()
      toast.success(t.ws.stage[res.delivery?.stage || 'saved'] || t.ws.stage.saved)
    } else {
      onSendFailed(entry.sessionKey, entry.clientRequestId, t.ws.stage.failed)
    }
  }

  const handleRetryOptimistic = async (entry: OptimisticSend) => {
    // #04：严禁丢弃并换新 ID！沿用原 clientRequestId 原地重试，确保后端幂等去重
    const sameReqId = entry.clientRequestId
    onOptimisticSend({
      ...entry,
      clientRequestId: sameReqId,
      state: 'sending',
      error: undefined,
    })
    try {
      const res = await replySessionRaw(
        entry.sessionKey,
        entry.text,
        entry.files.map((f) => f.id),
        { clientRequestId: sameReqId, quote: entry.quote },
      )
      if (res) {
        onSendConfirmed(entry.sessionKey, sameReqId, { id: res.id, delivery: res.delivery })
      } else {
        onSendFailed(entry.sessionKey, sameReqId, t.attach.wait)
      }
    } catch (err) {
      if (isTimeoutOrNetworkError(err)) {
        onSendUnknown(entry.sessionKey, sameReqId)
      } else {
        onSendFailed(entry.sessionKey, sameReqId, err instanceof Error ? err.message : t.common.requestFailed)
      }
    }
  }

  // 顶栏与状态展示派生（基于单一 statusFacts，#23 / #24）
  const st = sessionStateLine(s, handoffs, Date.now())
  const titleText = baseSessionName(s)
  const roleLabel = s.role ? (t.role[s.role] ?? '') : ''
  const showRoleBadge = !!roleLabel && !titleContainsRole(titleText, roleLabel)
  const deviceOffline = statusFacts.isDeviceOffline
  const compactReq = s.compact && s.compact.status !== 'recovered' ? s.compact : undefined
  const compactRunning = statusFacts.isCompacting
  const who = titleText || roleLabel
  const activeReqs = (s.requirements ?? []).filter((r) => r.status === 'in_progress' || r.status === 'review' || r.status === 'blocked')
  const primaryReq = activeReqs[0]
  const permDec = statusFacts.isWaitingApproval ? findPendingToolPerm(decisions, s.key) : undefined
  const outRelay = relays.find((r) => r.from.key === s.key && (r.status === 'completed' || r.status === 'pending'))
  const successorKey = outRelay?.to?.key || ''
  const successorTitle = outRelay?.to_title || outRelay?.to?.title || outRelay?.to_short_id || ''
  const toolDisplay = t.tool[s.tool] ?? s.tool
  const subMeta = [s.project_name, s.device_name, toolDisplay, s.model && modelShort(s.model)]
    .filter(Boolean)
    .join(t.common.sep)

  // #23 / A5：所有重名目标在标题行固定展示 shrink-0 的 uniqueBadge（#短码 或 最小唯一设备后缀），
  // 第二行把真正区分设备的 contextLabel 放在共同项目名之前，避免长项目名把设备尾号挤出屏幕。
  const headerUniqueBadge = disambig.uniqueBadge
  const headerSubLineParts = [
    disambig.contextLabel && disambig.contextLabel !== headerUniqueBadge ? disambig.contextLabel : '',
    s.project_name && (!disambig.contextLabel || !disambig.contextLabel.includes(s.project_name)) ? s.project_name : '',
    !disambig.contextLabel.includes(s.tool) && !disambig.contextLabel.includes(toolDisplay) ? toolDisplay : '',
  ].filter(Boolean)

  const menuItems = buildMenu(s)
  const showLiveStrip = !!statusFacts.liveActivity || bgTasks.length > 0

  const headerStatusKey = deviceOffline ? 'device_offline' : compactRunning ? 'compacting' : st.dot
  const headerStatusLabel = deviceOffline ? t.ws.deviceOffline : compactRunning ? t.ws.compactingTag : st.label
  const headerStatusTip = [subMeta, deviceOffline && s.delivery_cap?.reason ? s.delivery_cap.reason : st.detail]
    .filter(Boolean)
    .join('\n')
  const isUrgentHeaderStatus =
    deviceOffline || compactRunning || statusFacts.isWaitingApproval || statusFacts.isWaitingAnswer || statusFacts.isLost
  // 顶栏始终保持与右栏详情一致的运行状态（不再因底部有动态条就把顶栏状态藏掉）
  const showHeaderStatusText = true

  const liveToolParsed = useMemo(
    () => (statusFacts.liveActivity?.kind === 'tool' ? parseLiveToolText(statusFacts.liveActivity.tool) : null),
    [statusFacts.liveActivity],
  )

  // #24：仅当 statusFacts.liveActivity 非空（真正运行中且无等待授权/等待回答/离线/压缩阻塞）时呈现可信运行态；
  // 用语义中文动作 + 真实分类图标 + 纵向滑入过渡呈现，告别「最近调用 write_file · …」和生硬切换。
  const liveStatusSlot = showLiveStrip ? (
    <div
      data-ws-live-pill=""
      className="inline-flex max-w-full items-center gap-2 rounded-full border border-line/80 bg-[var(--ws-raised,var(--surface))]/96 px-3 py-1 shadow-xs backdrop-blur-md dark:border-line-strong/55"
    >
      {statusFacts.liveActivity?.kind === 'tool' && liveToolParsed ? (
        <span data-ws-live-step="tool" className="inline-flex min-w-0 items-center gap-1.5">
          <span aria-hidden className="ws-work-ring size-1.5 shrink-0 rounded-full bg-run" />
          <ToolCategoryIcon category={liveToolParsed.category} className="!size-3.5 text-run" />
          <span className="shrink-0 text-[11px] text-fg-3">最近</span>
          <span className="min-w-0 overflow-hidden">
            <span
              title={liveToolParsed.fullBrief || liveToolParsed.text}
              className="block truncate text-[12px] font-medium text-fg"
            >
              {liveToolParsed.text}
            </span>
          </span>
          {statusFacts.liveActivity.since && <LiveElapsed iso={statusFacts.liveActivity.since} />}
        </span>
      ) : statusFacts.liveActivity?.kind === 'turn' ? (
        <span data-ws-live-step="turn" className="inline-flex min-w-0 items-center gap-1.5">
          <span aria-hidden className="ws-work-ring size-1.5 shrink-0 rounded-full bg-run" />
          <span className="shrink-0 text-[12px] font-medium text-run">{t.turns.running}</span>
          <span className="inline-flex items-center gap-[2px]" aria-hidden>
            <span className="ks-live-dot size-1 rounded-full bg-run/80" />
            <span className="ks-live-dot size-1 rounded-full bg-run/80 [animation-delay:180ms]" />
            <span className="ks-live-dot size-1 rounded-full bg-run/80 [animation-delay:360ms]" />
          </span>
          {statusFacts.liveActivity.since && <LiveElapsed iso={statusFacts.liveActivity.since} />}
        </span>
      ) : null}
      {bgTasks.length > 0 && (
        <span className="inline-flex min-w-0 items-center gap-1.5 border-l border-line/70 pl-2 text-[11.5px] text-fg-3">
          <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-accent" />
          <span className="shrink-0">{`${t.ws.bgActivity} ${bgTasks.length}`}</span>
          <span className="truncate">
            {bgTasks[0].name ||
              (bgTasks[0].kind === 'shell'
                ? (t.desk.tl.sh.kind[bgTasks[0].type || ''] ?? t.desk.tl.sh.command)
                : (bgTasks[0].type || t.desk.tl.subAgg(bgTasks.length)))}
          </span>
        </span>
      )}
    </div>
  ) : undefined

  const highlightId = activeHit?.entryId ?? locateActiveId

  return (
    <section
      data-ws-conversation={s.key}
      aria-label={baseSessionName(s)}
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-[var(--ws-canvas,var(--bg))]"
    >
      {/* 顶栏（56px）：会话名 + 独立 shrink-0 实例短码永不截断（#23）+ 非重复状态（#24） */}
      <div ref={setHeaderEl} className="shrink-0">
        <header
          data-ws-header=""
          className="flex min-h-[56px] items-center gap-2 border-b border-line/75 bg-[var(--ws-canvas-solid,var(--surface))]/92 px-2 py-1.5 backdrop-blur-xs sm:px-5"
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

          <div className="flex min-w-0 flex-1 items-center gap-2 sm:gap-2.5">
            <SessionProjectAvatar
              s={s}
              size="sm"
              badge={statusFacts.listBadge}
              ringSurface="canvas"
              className="max-[380px]:hidden"
            />
            <div className="flex min-w-0 flex-1 flex-col justify-center">
              <div className="flex min-w-0 items-center gap-1.5">
                <Tip content={subMeta || titleText}>
                  <h2 data-ws-title="" className="min-w-[4.5em] flex-1 truncate font-display text-[15.5px] leading-[1.25] font-semibold text-fg sm:flex-initial">
                    {titleText}
                  </h2>
                </Tip>
                {headerUniqueBadge && (
                  <span
                    data-ws-instance-tag=""
                    className="max-w-[7rem] shrink-0 truncate rounded-[5px] bg-wash-2 px-1.5 py-px font-mono text-[11.5px] leading-4 font-semibold text-fg-2 tabular"
                  >
                    {headerUniqueBadge}
                  </span>
                )}
                {showRoleBadge && (
                  <span className="hidden shrink-0 md:inline-flex">
                    <RoleBadge s={s} />
                  </span>
                )}
                {showHeaderStatusText ? (
                  <Tip content={headerStatusTip || headerStatusLabel}>
                    <span
                      data-ws-primary-status={headerStatusKey}
                      data-ws-device-offline={deviceOffline ? '' : undefined}
                      className={cx(
                        'hidden shrink-0 items-center gap-1.5 rounded-full px-2 py-0.5 text-[11.5px] leading-4 font-medium sm:inline-flex',
                        deviceOffline
                          ? 'bg-danger-soft/75 text-danger'
                          : compactRunning
                            ? 'bg-accent-soft/75 text-accent'
                            : isUrgentHeaderStatus
                              ? 'bg-wait-soft/80 text-wait'
                              : st.dot === 'running'
                                ? 'bg-run-soft/70 text-run'
                                : 'bg-wash-2/75 text-fg-2',
                      )}
                    >
                      {deviceOffline ? (
                        <WifiOff aria-hidden className="size-3 shrink-0" />
                      ) : (
                        <StatusDot state={compactRunning ? 'running' : st.dot} />
                      )}
                      <span>{headerStatusLabel}</span>
                    </span>
                  </Tip>
                ) : (
                  <span className="sr-only" data-ws-primary-status={headerStatusKey}>
                    {headerStatusLabel}
                  </span>
                )}
              </div>

              {(headerSubLineParts.length > 0 || showHeaderStatusText) && (
                <div
                  data-ws-header-sub=""
                  className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11.5px] leading-[1.3] text-fg-3"
                >
                  {showHeaderStatusText && (
                    <span
                      className={cx(
                        'inline-flex shrink-0 items-center gap-1 font-medium sm:hidden',
                        deviceOffline ? 'text-danger' : compactRunning ? 'text-accent' : isUrgentHeaderStatus ? 'text-wait' : 'text-fg-2',
                      )}
                    >
                      {deviceOffline ? (
                        <WifiOff aria-hidden className="size-3.5 shrink-0" />
                      ) : (
                        <StatusDot state={compactRunning ? 'running' : st.dot} />
                      )}
                      <span>{headerStatusLabel}</span>
                      {headerSubLineParts.length > 0 && <span aria-hidden className="text-fg-3/50">·</span>}
                    </span>
                  )}
                  <span className="min-w-0 truncate">
                    {headerSubLineParts.map((part, i) => (
                      <span key={i}>
                        {i > 0 && <span aria-hidden className="mx-1 opacity-55">·</span>}
                        <span>{part}</span>
                      </span>
                    ))}
                  </span>
                </div>
              )}
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-0 sm:gap-1">
            {primaryReq && (
              <span className="hidden max-w-[14rem] lg:inline-flex">
                <RefChip code={primaryReq.code} title={primaryReq.title} status={primaryReq.status} label="code" className="!h-5 !rounded-[4px]" />
              </span>
            )}
            <Tip content={t.ws.inThreadSearchBtn}>
              <WsIconButton
                size="ctrl"
                variant={searchOpen ? 'active' : 'ghost'}
                aria-label={t.ws.inThreadSearchBtn}
                aria-pressed={searchOpen}
                onClick={toggleSearch}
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
                        onSelect: toggleSearch,
                      } as MenuItem,
                      { type: 'separator' as const },
                    ]
                  : []),
                ...menuItems.filter((x) => x.type !== 'label'),
              ]}
            />
          </div>
        </header>

        {/* 并存的阻塞/异常提示条（等待授权 / 等待回答 / 设备离线 / 压缩态各自独立不互相吞噬，#24） */}
        {statusFacts.isWaitingApproval && (
          <div
            data-ws-blocker="waiting_approval"
            className="flex items-center gap-2 border-b border-wait/25 bg-wait-soft/75 px-4 py-1.5 text-[12.5px] text-fg-2 sm:px-5"
          >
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
        {statusFacts.isWaitingAnswer && (
          <div
            data-ws-blocker="waiting_answer"
            className="flex items-center gap-2 border-b border-reply/25 bg-reply-soft/75 px-4 py-1.5 text-[12.5px] text-fg-2 sm:px-5"
          >
            <HelpCircle className="size-3.5 shrink-0 text-reply" />
            <span className="min-w-0 flex-1 truncate text-fg">{s.state_detail || t.session.asking}</span>
          </div>
        )}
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

        {/* #29：locateId 查找中 / 未找到反馈条 */}
        {locateState === 'searching' && (
          <div
            data-ws-locate-banner="searching"
            className="flex items-center gap-2 border-b border-line/75 bg-wash px-4 py-1.5 text-[12.5px] text-fg-2 sm:px-5"
          >
            <Loader2 className="size-3.5 shrink-0 animate-spin text-accent" />
            <span className="min-w-0 flex-1 truncate">{t.ws.locatingTarget}</span>
            <button
              type="button"
              onClick={() => {
                locateCancelledRef.current = true
                setLocateState('not_found')
              }}
              className="shrink-0 font-medium text-accent hover:underline max-sm:min-h-[44px] max-sm:px-2"
            >
              {t.ws.stopLocating}
            </button>
          </div>
        )}
        {locateState === 'not_found' && (
          <div
            data-ws-locate-banner="not_found"
            className="flex flex-wrap items-center gap-2 border-b border-wait/30 bg-wait-soft/65 px-4 py-1.5 text-[12.5px] text-fg-2 sm:px-5"
          >
            <TriangleAlert className="size-3.5 shrink-0 text-wait" />
            <span className="min-w-0 flex-1">{t.ws.locateNotFound}</span>
            {turnsQ.hasNextPage && (
              <button
                type="button"
                data-ws-locate-continue=""
                onClick={() => {
                  locateCancelledRef.current = false
                  setLocateBudget((b) => b + MAX_LOCATE_PAGES)
                  setLocateState('searching')
                }}
                className="shrink-0 font-medium text-accent hover:underline max-sm:min-h-[44px] max-sm:px-2"
              >
                {t.ws.locateKeepSearching}
              </button>
            )}
            <button
              type="button"
              data-ws-locate-dismiss=""
              onClick={() => {
                const target = (locateId ?? '').trim()
                if (target) dismissedLocateKeyRef.current = `${sessionKey}::${target}`
                locateCancelledRef.current = true
                setLocateState('idle')
                setLocateActiveId(null)
                setLocateActiveRowId(null)
                onClearLocate?.()
              }}
              className="shrink-0 text-fg-3 hover:text-fg max-sm:min-h-[44px] max-sm:px-2"
            >
              {t.common.close}
            </button>
          </div>
        )}

      </div>

      {/* 主消息滚动区 + 悬浮紧凑搜索舱 + 悬浮输入舱（共享同一无硬切对话画布） */}
      <div ref={scrollWrapRef} className="relative flex min-h-0 flex-1 flex-col overflow-hidden">
        {/* #27 / #28：精致悬浮右上角搜索舱（去除整行冗余说明文字，紧致高效） */}
        {searchOpen && (
          <div
            data-ws-inthread-search=""
            className="pointer-events-auto absolute top-2.5 right-3 z-30 flex w-[min(340px,calc(100%-1.5rem))] items-center gap-1 rounded-[12px] border border-line-strong/80 bg-[var(--ws-raised,var(--surface))]/96 px-2.5 py-1 text-[12.5px] shadow-sh2 backdrop-blur-md sm:right-5 dark:border-line-strong/65"
          >
            <Search aria-hidden className="size-3.5 shrink-0 text-fg-3" />
            <input
              autoFocus
              value={searchQ}
              onChange={(e) => {
                setSearchQ(e.target.value)
                setSearchEpoch((n) => n + 1)
                setHitIndex(-1)
                setTempExpandedProcesses(new Set())
                setTempExpandedEarly(new Set())
              }}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && searchHits.length) {
                  e.preventDefault()
                  if (hitIndex < 0) {
                    jumpToMatch(e.shiftKey ? searchHits.length - 1 : 0)
                  } else {
                    jumpToMatch(e.shiftKey ? hitIndex - 1 : hitIndex + 1)
                  }
                } else if (e.key === 'Escape') {
                  e.preventDefault()
                  closeSearch()
                }
              }}
              placeholder={t.ws.inThreadSearchPlaceholder}
              aria-label={t.ws.inThreadSearchPlaceholder}
              data-ws-inthread-search-input=""
              className="h-7 min-w-0 flex-1 bg-transparent px-1 text-[13px] text-fg placeholder:text-fg-3/85 focus:outline-none max-sm:h-9 max-sm:text-[16px]"
            />
            {searchQ.trim() && (
              searchHits.length > 0 ? (
                <span data-ws-search-count="" className="shrink-0 px-1 text-[11.5px] text-fg-3 tabular">
                  {hitIndex < 0
                    ? t.ws.inThreadSearchMatchedCount(searchHits.length)
                    : t.ws.inThreadSearchCount(hitIndex + 1, searchHits.length)}
                </span>
              ) : (
                <span className="inline-flex shrink-0 items-center gap-1.5 px-1 text-[11.5px] text-fg-3">
                  <span>{t.ws.inThreadSearchEmpty}</span>
                  {turnsQ.hasNextPage && (
                    <button
                      type="button"
                      onClick={loadOlder}
                      className="font-medium text-accent hover:underline"
                    >
                      {t.turns.loadOlder}
                    </button>
                  )}
                </span>
              )
            )}
            {searchHits.length > 0 && (
              <div className="flex shrink-0 items-center">
                <WsIconButton
                  size="inline"
                  variant="ghost"
                  aria-label={t.ask.prev}
                  onClick={() => jumpToMatch(hitIndex < 0 ? searchHits.length - 1 : hitIndex - 1)}
                >
                  <ChevronUp />
                </WsIconButton>
                <WsIconButton
                  size="inline"
                  variant="ghost"
                  aria-label={t.ask.next}
                  onClick={() => jumpToMatch(hitIndex < 0 ? 0 : hitIndex + 1)}
                >
                  <ChevronDown />
                </WsIconButton>
              </div>
            )}
            <WsIconButton
              size="inline"
              variant="ghost"
              aria-label={t.common.close}
              data-ws-inthread-search-close=""
              onClick={closeSearch}
            >
              <X />
            </WsIconButton>
          </div>
        )}
        <MdScrollAnchorContext.Provider value={lockAnchor}>
          <div
            ref={scrollRef}
            data-ws-timeline=""
            onWheel={(e) => {
              if (e.deltaY < 0) {
                programmaticScrollBottomRef.current = false
                if (scrollIntentRef.current === 'following') {
                  scrollIntentRef.current = 'reading'
                }
              }
            }}
            onTouchStart={() => {
              programmaticScrollBottomRef.current = false
              if (scrollIntentRef.current === 'following') {
                const el = scrollRef.current
                if (el && el.scrollHeight - el.scrollTop - el.clientHeight > 64) {
                  scrollIntentRef.current = 'reading'
                }
              }
            }}
            onScroll={(e) => {
              const el = e.currentTarget
              const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight
              const movingUp = el.scrollTop < prevScrollTopRef.current - 2
              prevScrollTopRef.current = el.scrollTop

              if (movingUp && distFromBottom > 44) {
                programmaticScrollBottomRef.current = false
                scrollIntentRef.current = 'reading'
              }

              const nearBottom = distFromBottom < 44
              setAwayFromBottom(distFromBottom > 64)

              if (nearBottom) {
                programmaticScrollBottomRef.current = false
                scrollIntentRef.current = 'following'
                setUnseenCount(0)
                anchorRef.current = null
                if (anchorTimerRef.current !== null) {
                  window.clearTimeout(anchorTimerRef.current)
                  anchorTimerRef.current = null
                }
                saveThreadScroll(sessionKey, { atBottom: true, scrollTop: el.scrollTop, savedAt: Date.now() })
                maybeAdvanceRead()
              } else {
                if (scrollIntentRef.current === 'following' && !programmaticScrollBottomRef.current) {
                  scrollIntentRef.current = 'reading'
                }
                if (anchorTimerRef.current !== null) window.clearTimeout(anchorTimerRef.current)
                anchorTimerRef.current = window.setTimeout(() => {
                  anchorTimerRef.current = null
                  if (scrollIntentRef.current !== 'following' && scrollRef.current === el) {
                    captureAnchor(el)
                  }
                }, 120)
              }
            }}
            className="desk-scroll min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain"
          >
            <div
              ref={listInnerRef}
              style={{ paddingBottom: useFloatingDock ? (dockHeight > 0 ? dockHeight + 68 : 176) : 20 }}
              className="mx-auto w-full max-w-[780px] px-4 pt-5 sm:px-6 xl:max-w-[840px] 2xl:max-w-[920px]"
            >
              <div ref={topSentinelRef} className="pb-4 text-center text-[12px] text-fg-3">
                {turnsQ.hasNextPage ? (
                  turnsQ.isFetchingNextPage ? (
                    t.turns.loading
                  ) : (
                    <button
                      type="button"
                      onClick={loadOlder}
                      className="inline-flex items-center justify-center hover:text-fg-2 hover:underline max-sm:min-h-[44px] max-sm:min-w-[44px] max-sm:px-3 pointer-coarse:min-h-[44px]"
                    >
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
                  <Skeleton className="ml-auto h-10 w-44 rounded-[16px]" />
                  <Skeleton className="h-28 w-full rounded-[12px]" />
                  <Skeleton className="h-20 w-5/6 rounded-[12px]" />
                </div>
              ) : projection.blocks.length === 0 ? (
                <div className="py-16 text-center text-[14px] text-fg-3">{t.turns.noTurns}</div>
              ) : (
                <div>
                  {projection.blocks.map((block) => {
                    if (block.kind === 'date_divider') {
                      return <DateDivider key={block.key} label={block.label} dateKey={block.dateKey} />
                    }
                    if (block.kind === 'user_msg') {
                      if (block.pendingItem) {
                        return (
                          <QueuedMessageItem
                            key={block.key}
                            sessionKey={s.key}
                            item={block.pendingItem}
                            highlight={highlightId === block.entryId}
                            onQuote={handleQuote}
                            onMoveToComposer={handleMoveToComposer}
                            onAfterMutate={handleAfterMutate}
                          />
                        )
                      }
                      if (block.optimistic) {
                        return (
                          <OptimisticMessageRow
                            key={block.key}
                            entry={block.optimistic}
                            onCheckStatus={handleCheckOptimisticStatus}
                            onRetry={handleRetryOptimistic}
                            onDiscard={(id) => onDiscardOptimistic(s.key, id)}
                          />
                        )
                      }
                      return (
                        <UserMessageBubble
                          key={block.key}
                          entryId={block.entryId}
                          turnId={block.turnId}
                          text={block.text}
                          web={block.source === 'web'}
                          at={block.at}
                          deliveredAt={block.deliveredAt}
                          files={block.files}
                          quote={block.quote}
                          delivery={block.delivery}
                          highlight={highlightId === block.entryId}
                          groupPos={block.groupPos}
                          showMeta={block.showMeta}
                          tightTop={block.tightTop}
                          onQuoteRef={handleQuote}
                        />
                      )
                    }
                    if (block.kind === 'assistant_group') {
                      return (
                        <AssistantGroupBlock
                          key={block.key}
                          group={block}
                          who={who}
                          models={models}
                          searchQuery={searchQ}
                          searchSessionKey={searchEpoch}
                          locateId={locateActiveId}
                          activeHitEntryId={activeHit?.entryId ?? null}
                          activeRowId={activeHit?.rowId ?? locateActiveRowId}
                          tempExpandedProcesses={tempExpandedProcesses}
                          tempExpandEarly={tempExpandedEarly.has(block.key)}
                          allowRightPeek={!detailOpen && rightPeekFits}
                          onClearTempProcess={handleClearTempProcess}
                          onQuote={handleQuote}
                          onLockAnchor={lockAnchor}
                        />
                      )
                    }
                    if (block.kind === 'after_process') {
                      return (
                        <div key={block.key} data-ws-turn={block.turnId} className="mt-3">
                          <ToolCapsuleBlock
                            block={block.block}
                            models={models}
                            searchQuery={searchQ}
                            locateId={locateActiveId}
                            activeRowId={activeHit?.rowId ?? locateActiveRowId}
                            tempExpanded={tempExpandedProcesses.has(block.anchorKey)}
                            highlighted={highlightId === block.anchorKey}
                            allowRightPeek={!detailOpen && rightPeekFits}
                            onClearTempExpand={handleClearTempProcess}
                            onLockAnchor={lockAnchor}
                          />
                        </div>
                      )
                    }
                    if (block.kind === 'boundary_card') {
                      return (
                        <BoundaryEventCard
                          key={block.key}
                          block={block}
                          models={models}
                          decisionsByCode={decisionsByCode}
                          highlight={highlightId === block.entryId}
                          onOpenAsk={openAsk}
                        />
                      )
                    }
                    // no_reply
                    return (
                      <div key={block.key} data-ws-turn={block.turnId} className="mt-3">
                        <div data-entry={block.entryId} className="text-[13px] text-fg-3">
                          {t.turns.noReply}
                        </div>
                      </div>
                    )
                  })}
                </div>
              )}

              {/* A3 / #30：冷加载完成前不挂载末尾哨兵；加载成功后常驻 DOM 避免后台 refetch 闪烁增删，已读判定仍由 turnsReadyForRead 严格守门 */}
              {turnsLoaded && (
                <div ref={bottomSentinelRef} data-ws-bottom-sentinel="" className="h-px w-full" aria-hidden />
              )}
            </div>
          </div>
        </MdScrollAnchorContext.Provider>

        {/* 桌面/平板为悬浮式输入舱，手机端改为常规 flex 底栏以彻底消除底部遮挡与 iOS 软键盘光标错位 */}
        <WorkspaceComposer
          s={s}
          who={who}
          instanceTag={disambig.instanceTag}
          targetBadge={disambig.uniqueBadge}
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
          liveStatusSlot={liveStatusSlot}
          floating={useFloatingDock}
          onHeightChange={setDockHeight}
          fillTextRef={fillComposerRef}
          dockAbove={
            orphanedDrafts.length > 0 ? (
              <>
                {orphanedDrafts.map((draft) => {
                  const canMove = s.delivery_cap ? s.delivery_cap.can_send : canMessage(s)
                  return (
                    <OrphanedEditDraftCard
                      key={draft.messageId}
                      draft={draft}
                      delivered={deliveredInboxIdSet.has(draft.messageId)}
                      canMoveToComposer={canMove}
                      onMoveToComposer={(txt) => Boolean(fillComposerRef.current?.(txt))}
                      onDiscard={() => clearQueuedEdit(sessionKey, draft.messageId)}
                    />
                  )
                })}
              </>
            ) : undefined
          }
          floatingAbove={
            awayFromBottom || unseenCount > 0 || returnScrollTop !== null ? (
              <div className="pointer-events-none flex justify-center gap-2">
                {returnScrollTop !== null && (
                  <WsButton
                    size="md"
                    variant="secondary"
                    onClick={handleReturnOrigin}
                    className="pointer-events-auto"
                    faceClassName="rounded-full shadow-md"
                    icon={<RotateCcw className="!size-3.5 text-accent" />}
                  >
                    {t.ws.returnOrigin}
                  </WsButton>
                )}
                {(awayFromBottom || unseenCount > 0) && (
                  <WsButton
                    size="md"
                    variant="secondary"
                    data-ws-new-msg-pill=""
                    data-ws-scroll-latest=""
                    onClick={scrollToBottom}
                    className="pointer-events-auto"
                    faceClassName="rounded-full border-line-strong/85 bg-[var(--ws-raised,var(--surface))] shadow-sh2 hover:bg-hover"
                    icon={<ArrowDown className="!size-3.5 text-reply" />}
                  >
                    {unseenCount > 0 ? t.ws.newMsgJump(unseenCount) : t.ws.scrollToLatest}
                  </WsButton>
                )}
              </div>
            ) : undefined
          }
        />
      </div>
    </section>
  )
}
