import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { ArrowUp, Check, CheckCheck, ChevronDown, CornerDownLeft, ChevronLeft, ChevronRight, ExternalLink, FolderGit2, Link2, Loader2, Maximize2, MoreHorizontal, ScanSearch, Share2, Trash2, X } from 'lucide-react'
import { toast } from 'sonner'
import { ApiError, type ReqFields, type Requirement } from '../api/client'
import { useDecisions, usePrefetchReqs, useProjects, useRequirement, useRequirements, useSessions } from '../api/queries'
import { t } from '../i18n'
import { cx, loadPref, relTime, savePref, useNow } from '../lib/util'
import { Button, ErrorState, Skeleton, Textarea, Tip } from '../ui/base'
import { AttachZone, useUploading, type FileRef } from '../ui/attach'
import { AnnotateTarget } from '../ui/annotate'
import { Collapse } from '../ui/motion'
import { Menu, Panel, PanelBack, usePageMode, useConfirm, type MenuItem } from '../ui/overlay'
import { Pager } from '../ui/gesture'
import { PriorityDot, StatusDot } from '../ui/marks'
import { useActions, useBusy } from './actions'
import { useGoBack, useOpenSession } from './nav'
import { PeekScope, RefPeek, usePeek } from './peek'
import { Who } from './who'
import { EditableMd, EditableText, priorities, ReleaseBadge, StatusMenu, toFields, useSetStatus } from './requirements'
import { sortDrafts } from './pool'
import { ReqTimeline } from './reqTimeline'
import { useReqCommits } from './commits'
import { AssignButton } from './assign'
import { ReviewerButton, useReviewerItems } from './reviewer'
import { DesignBadge } from './design'
import { PlanBadge } from './plans'
import { OwnLine, useOwnership } from './ownership'
import { useKsEvent } from './command'
import { PendingBar, Seal, useAdvance, usePending, usePendingMap, useReqVerdict, Verdict } from './verdict'
import { plainText } from '../ui/markdown'
import { DraftField, DraftHint, draftExists, useDraft } from './draft'
import { Linkify, ProjGlyph, RefChip, ReqGlyph } from '../ui/refmark'
import { ReviewBadge } from './verify'
import { useScopedTo } from './scope'
import { ScopeJump } from './scopeJump'
import { shouldOfferFullscreenEdit, useComposerMaxHeight } from '../mobile/composer/sizing'
import { useViewportState } from '../mobile/viewport/manager'
import { FullscreenEditor } from '../mobile/components/FullscreenEditor'
import { MOBILE_TEXTAREA_CLS, MOBILE_TEXTAREA_TIGHT_CLS, MobileAttachButton, MobileInputShell } from '../mobile/components/MobileInputShell'

// 需求抽屉：从上到下是“需求是什么”（固定）→ 来回的记录（滚动，最新在下）→ 轮到你做的事（固定在底部）。
// 验收时可以在同一个抽屉里连续处理同一项目的待验收：通过后自动滑到下一条，顶部左右按钮切换。

const prio: Record<string, number> = { P0: 0, P1: 1, P2: 2, P3: 3 }
const sortReqs = (a: Requirement, b: Requirement) => (prio[a.priority] ?? 9) - (prio[b.priority] ?? 9) || b.updated_at.localeCompare(a.updated_at)
const closed = (r: Requirement) => r.status === 'done' || r.status === 'shelved'

type Dir = 'next' | 'prev' | 'pass'

// ---------- 主体 ----------

// peek：左边那张只读预览纸（R-196）——不带底部的留言 / 验收。
// focus：从「要你处理」点开挂在这条需求上的待答决策（R-241）——顶部是状态和验收要点，时间线早期折叠、最后一步是这条决策，
// 在时间线里原地作答（答复草稿和决策卡同一份，切来切去不丢）；底部不再放留言框，免得两个输入框。
export function ReqView({ refId, top, banner, footer, peek, focus }: { refId: string; top?: ReactNode; banner?: ReactNode; footer?: (r: Requirement) => ReactNode; peek?: boolean; focus?: string }) {
  const q = useRequirement(refId)
  const decisions = useDecisions()
  const r = q.data
  // 手机全屏详情页（R-510）：标题、元信息、告警条随正文滚动，下面是「说明 / 证据 / 动态 / 提交」页签，正文占满剩余高度
  const page = usePageMode() && !peek && !focus
  const vp = useViewportState()
  const ultraTightPage = page && vp.visibleHeight <= 240
  const tabFor = (x?: Requirement): ReqTab => (x?.status === 'review' && (x.evidence?.length ?? 0) > 0 ? 'evidence' : 'brief')
  const [tab, setTab] = useState<ReqTab>(() => tabFor(r))
  const tabs = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (r) setTab(tabFor(r))
  }, [r?.id]) // eslint-disable-line react-hooks/exhaustive-deps
  const related = useMemo(() => (decisions.data ?? []).filter((d) => r && d.requirement_id === r.id), [decisions.data, r])
 const scroller = useRef<HTMLDivElement>(null)
  // 看图时“标注并附上”：标注后的图片送进底部输入区
  const [incoming, setIncoming] = useState<File[]>([])
  const count = (r?.evidence?.length ?? 0) + (r?.reviews?.length ?? 0) + (r?.feedback?.length ?? 0) + related.length
  const commitN = useReqCommits(refId).data?.commits?.length

  // 只有一条时间线（R-195）：打开时停在最新那份证据的开头（证据很长时，直接滚到底只能看到它的尾巴）；
  // 本轮还没有证据（刚被退回、还没开工）时停在最新的记录。之后有新记录、且本来就在底部附近时跟上去。
  const reviewing = r?.status === 'review'
  const customFooter = r && !peek && !focus ? footer?.(r) : null
  const coverMove = !!customFooter && r?.status === 'draft'
  const stick = useRef(true)
  // 记下需求说明区和底部操作区的高度，下次加载时骨架照这个画（R-211）
  const headBox = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!r) return
    const id = window.setTimeout(() => {
      const head = (headBox.current?.firstElementChild as HTMLElement | null)?.offsetHeight
      const foot = (scroller.current?.nextElementSibling as HTMLElement | null)?.offsetHeight // 底部操作区
      if (head) savePref('ks.skel.req', { head, foot: foot || loadPref<DrawerShape>('ks.skel.req', drawerFallback).foot })
    }, 600)
    return () => window.clearTimeout(id)
  }, [r?.id, r?.status]) // eslint-disable-line react-hooks/exhaustive-deps
  const toLatest = (smooth = false) => {
    const el = scroller.current
    if (!el) return
    if (page && tab !== 'evidence' && tab !== 'activity') return // 说明、提交从头看
    const target = el.querySelector<HTMLElement>('[data-latest]')
    const top = target ? target.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop - 12 : el.scrollHeight
    el.scrollTo({ top, behavior: smooth ? 'smooth' : 'auto' })
  }
  // 决策、提交、验收建议分头加载：用有界 ResizeObserver 取代多组固定延时，用户开始触摸 / 滚动即刻取消，不抢位置（Mobile V2 第 3.3 节）。
  const touched = useRef(false)
  const seen = useRef(0)
  const root = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (!r) return
    touched.current = false
    seen.current = count
    stick.current = false
    const el = scroller.current
    if (!el) return
    // 待验收或非 page 模式：打开时定位到最新证据开头；说明页签从顶部开始看
    if (!page || tab === 'evidence' || tab === 'activity') toLatest()
    else el.scrollTop = 0

    let stopped = false
    const stop = () => {
      touched.current = true
      stopped = true
      ro?.disconnect()
    }
    el.addEventListener('touchstart', stop, { passive: true, once: true })
    el.addEventListener('pointerdown', stop, { passive: true, once: true })
    el.addEventListener('wheel', stop, { passive: true, once: true })
    let ro: ResizeObserver | null = null
    if (typeof ResizeObserver !== 'undefined' && (!page || tab === 'evidence' || tab === 'activity')) {
      const start = performance.now()
      ro = new ResizeObserver(() => {
        if (stopped || touched.current || performance.now() - start > 900) {
          ro?.disconnect()
          return
        }
        toLatest()
      })
      if (el.firstElementChild) ro.observe(el.firstElementChild)
    }
    const maxTimer = window.setTimeout(() => ro?.disconnect(), 900)
    return () => {
      stopped = true
      window.clearTimeout(maxTimer)
      ro?.disconnect()
      el.removeEventListener('touchstart', stop)
      el.removeEventListener('pointerdown', stop)
      el.removeEventListener('wheel', stop)
    }
  }, [r?.id, focus]) // eslint-disable-line react-hooks/exhaustive-deps
  // 换页签：证据、动态停到最新证据；说明、提交回到页签栏
  const pick = (k: ReqTab) => {
    setTab(k)
    requestAnimationFrame(() => {
      const el = scroller.current
      if (!el) return
      if (k === 'evidence' || k === 'activity') {
        touched.current = false
        const target = el.querySelector<HTMLElement>('[data-latest]')
        if (target) return el.scrollTo({ top: target.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop - 56 })
      }
      const at = tabs.current?.offsetTop ?? 0
      if (el.scrollTop > at) el.scrollTo({ top: at })
    })
  }
  useEffect(() => {
    const el = scroller.current
    const grew = count > seen.current
    seen.current = count
    if (!el || !grew) return
    if (!touched.current && (!page || tab === 'evidence' || tab === 'activity')) toLatest()
    else if (stick.current) requestAnimationFrame(() => el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' }))
  }, [count]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <AnnotateTarget.Provider value={(f) => setIncoming((x) => [...x, f])}>
    <div ref={root} className="relative flex min-h-0 flex-1 flex-col">
      {r && <Seal k={r.code} className="bg-transparent" />}
      {top}
      {!page && banner}
      {q.isError && q.error instanceof ApiError && q.error.status === 404 ? null : q.isError ? ( // 刚被删除：列表马上会收起这一条，不闪报错
        <div className="p-5">
          <ErrorState error={q.error} onRetry={() => q.refetch()} />
        </div>
      ) : !r ? (
        <DrawerSkeleton peek={peek} />
      ) : page ? (
        <>
          <div
            ref={scroller}
            onScroll={(e) => {
              const el = e.currentTarget
              stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
            }}
            onTouchStart={() => (touched.current = true)}
            onPointerDown={() => (touched.current = true)}
            data-req-scroll=""
            className="min-h-0 flex-1 overflow-y-auto overscroll-y-contain bg-surface"
          >
            {banner}
            <PageHead r={r} hideMovePending={coverMove} />
            <div ref={tabs} role="tablist" className="sticky top-0 z-10 flex gap-6 border-b border-line bg-surface px-4">
              {(['brief', 'evidence', 'activity', 'commits'] as const).map((k) => {
                const n = k === 'evidence' ? (r.evidence?.length ?? 0) + (r.reviews?.length ?? 0) : k === 'commits' ? (commitN ?? 0) : 0
                return (
                  <button
                    key={k}
                    role="tab"
                    aria-selected={tab === k}
                    onClick={() => pick(k)}
                    className={cx(
                      'relative flex h-11 items-center gap-1 text-[16px] transition-colors',
                      tab === k ? 'font-semibold text-fg after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:rounded-full after:bg-seal' : 'text-fg-3',
                    )}
                  >
                    {t.reqs.tabs[k]}
                    {n > 0 && <span className="text-meta font-normal text-fg-3 tabular">{n}</span>}
                  </button>
                )
              })}
            </div>
            <div className="px-4 pt-4 pb-6" role="tabpanel">
              {tab === 'brief' ? (
                <div className="space-y-4 text-[15px]">
                  <BriefBody r={r} />
                </div>
              ) : (
                <ReqTimeline r={r} decisions={related} only={tab === 'evidence' ? 'evidence' : tab === 'commits' ? 'commits' : undefined} />
              )}
            </div>
          </div>
          <footer
            data-composer=""
            className={cx(
              'relative z-[1] shrink-0 border-t border-line bg-surface px-3',
              ultraTightPage ? 'py-1.5' : 'pt-2.5 pb-[max(0.625rem,var(--mv-safe-b))]',
            )}
          >
            {customFooter ?? (
              <Composer
                key={r.code}
                r={r}
                row
                pending={related.filter((d) => d.status === 'pending').length}
                onJump={() => pick('activity')}
                incoming={incoming}
                onIncoming={() => setIncoming([])}
              />
            )}
          </footer>
        </>
      ) : (
        <>
          <div ref={headBox} className="contents">
            <Brief r={r} compact={reviewing && !focus} focus={!!focus} hideMovePending={coverMove} />
          </div>
          <div
            ref={scroller}
            onScroll={(e) => {
              const el = e.currentTarget
              stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80
            }}
            onWheel={() => (touched.current = true)}
            onTouchStart={() => (touched.current = true)}
            onPointerDown={() => (touched.current = true)}
            onKeyDown={() => (touched.current = true)}
            data-req-scroll=""
            className={cx('min-h-0 flex-1 overflow-y-auto overscroll-contain bg-surface px-4 py-4 sm:px-5', (peek || focus) && 'pb-[max(1rem,var(--safe-b))]')}
          >
            <ReqTimeline r={r} decisions={related} focus={focus} />
          </div>
          {!peek && !focus && (
          <footer data-composer="" className="shrink-0 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-5">
            {customFooter ?? (
              <Composer
                key={r.code}
                r={r}
                pending={related.filter((d) => d.status === 'pending').length}
                onJump={() => (reviewing ? toLatest(true) : scroller.current?.scrollTo({ top: scroller.current.scrollHeight, behavior: 'smooth' }))}
                incoming={incoming}
                onIncoming={() => setIncoming([])}
              />
            )}
          </footer>
          )}
        </>
      )}
    </div>
    </AnnotateTarget.Provider>
  )
}

type ReqTab = 'brief' | 'evidence' | 'activity' | 'commits'

// PageHead：手机详情页的需求头部（R-510）——文楷标题、一行元信息（项目、谁创建、什么时候）、附带的标记，告警条右端是「指派」。
// 状态、优先级在顶栏的芯片里，项目、放行、邀请评审、分享、删除在顶栏的 ⋯ 里。
export function PageHead({ r, hideMovePending }: { r: Requirement; hideMovePending?: boolean }) {
  const { updateReq } = useActions()
  const now = useNow()
  const own = useOwnership()(r)
  const save = (patch: Partial<ReqFields>) => void updateReq(r.code, toFields(r, patch))
  // 先无条件订阅再判断（R-712）：写成 `!hide && usePending()` 时，草稿放行后 hide 由真变假，hook 数量变多，React 报 #310 整页白屏
  const pendingAct = usePending(r.code)?.act
  const movePending = !hideMovePending && pendingAct === 'move'
  const assignable = r.status !== 'done' && r.status !== 'shelved' && r.status !== 'review'
  const assign = assignable ? <AssignButton code={r.code} projectId={r.project_id} inline /> : null
  return (
    <div data-head-title="" className="px-4 pt-2 pb-4">
      <EditableText wrap draftKey={`edit:${r.code}:title`} value={r.title} placeholder={t.reqs.titlePlaceholder} onSave={(v) => v && save({ title: v })} boxClassName="-mx-3" className="h-auto py-1 font-display text-h-sheet" />
      <div className="mt-1 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-meta text-fg-3">
        <ProjGlyph />
        <span className="min-w-0 truncate">{r.project_name || t.reqs.noProject}</span>
        <ScopeJump projectId={r.project_id} />
        <span aria-hidden>·</span>
        <CreatedBy r={r} />
        <span aria-hidden>·</span>
        <span className="shrink-0 whitespace-nowrap">{relTime(r.created_at, now)}</span>
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-1.5 empty:hidden">
        <PlanBadge r={r} className="px-2 py-0.5 text-xs" />
        <DesignBadge r={r} className="px-2 py-0.5 text-xs" />
        <ReleaseBadge r={r} />
        <ReviewBadge r={r} />
      </div>
      {own ? (
        <OwnLine r={r} action={assign} className="mt-3 rounded-field px-3 py-2" />
      ) : (
        assign && (
          // 受阻等没有归属说明的状态：照样给一行状态，指派放在右端
          <div className="mt-3 flex items-center gap-2 rounded-field bg-wait-soft px-3 py-2 text-[13px] text-wait">
            <ReqGlyph status={r.status} />
            <span className="min-w-0 flex-1">{t.reqs.line[r.status] ?? t.reqStatus[r.status]}</span>
            {assign}
          </div>
        )
      )}
      {movePending && <PendingBar k={r.code} className="mt-2.5" />}
    </div>
  )
}

// DrawerSkeleton：需求抽屉 / 审批抽屉加载中（R-211）——和真实布局同一副骨架：标题、状态胶囊一排、两行摘要，
// 中间一张证据卡，底部留言框和操作按钮；说明区、底部区的高度取上次打开时记下的。
type DrawerShape = { head: number; foot: number }
const drawerFallback: DrawerShape = { head: 128, foot: 114 }
export function DrawerSkeleton({ peek }: { peek?: boolean }) {
  const [sh] = useState(() => loadPref<DrawerShape>('ks.skel.req', drawerFallback))
  return (
    <div aria-hidden className="flex min-h-0 flex-1 flex-col">
      <div className="shrink-0 overflow-hidden border-b border-line px-4 pt-2 pb-3 sm:px-5" style={{ height: sh.head }}>
        <Skeleton className="h-6 w-3/4" />
        <div className="mt-3.5 flex items-center gap-2">
          <Skeleton className="h-8 w-20" />
          <Skeleton className="h-8 w-20" />
          <Skeleton className="h-8 w-16" />
          <Skeleton className="h-8 w-24" />
          <Skeleton className="ml-auto h-6 w-12" />
        </div>
        <Skeleton className="mt-3.5 h-3.5 w-full" />
        <Skeleton className="mt-2 h-3.5 w-2/3" />
      </div>
      <div className="min-h-0 flex-1 overflow-hidden bg-surface px-4 py-4 sm:px-5">
        <div className="space-y-3 rounded-2xl px-4 py-4 ring-1 ring-line ring-inset">
          <Skeleton className="h-3.5 w-1/3" />
          <Skeleton className="h-5 w-3/5" />
          <Skeleton className="h-3.5 w-1/4" />
          {[0, 1, 2].map((i) => (
            <div key={i} className="space-y-2 pt-2">
              <Skeleton className="h-4 w-1/2" />
              <Skeleton className="h-3.5 w-5/6" />
            </div>
          ))}
        </div>
      </div>
      {!peek && (
        <div className="flex shrink-0 flex-col justify-between gap-3 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-5" style={{ height: sh.foot }}>
          <Skeleton className="h-11 w-full rounded-xl" />
          {sh.foot > 80 && (
            <div className="flex items-center justify-end gap-2">
              <Skeleton className="mr-auto h-3.5 w-28" />
              <Skeleton className="h-9 w-20" />
              <Skeleton className="h-9 w-20" />
            </div>
          )}
        </div>
      )}
    </div>
  )
}

// Brief：需求本身——标题、状态、可折叠的说明（描述、验收标准、关联会话、来源）。
// compact：验收时手机上不显示两行摘要，把第一屏留给证据（说明仍可展开）。
// focus：在这条需求上作答决策时（R-241），两行摘要换成验收要点——作答时要对照的是这条需求要做到什么。
export function Brief({ r, compact, focus, hideMovePending }: { r: Requirement; compact?: boolean; focus?: boolean; hideMovePending?: boolean }) {
  const projects = useProjects()
  const { updateReq } = useActions()
  // 每次打开需求都先收起说明，只显示两行摘要（R-76）；不再记住上次展开过。描述 / 验收标准有没保存的草稿时展开（R-202）
  const editing = () => draftExists(`edit:${r.code}:detail`) || draftExists(`edit:${r.code}:acceptance`)
  const [open, setOpen] = useState(editing)
  useEffect(() => setOpen(editing()), [r.id]) // eslint-disable-line react-hooks/exhaustive-deps
  const save = (patch: Partial<ReqFields>) => void updateReq(r.code, toFields(r, patch))
  const chip = 'inline-flex max-w-[220px] items-center gap-1.5 rounded-md bg-sunken px-2.5 py-1 text-sm text-fg-2 transition hover:text-fg active:scale-[0.97]'
  // 先无条件订阅再判断（R-712）：写成 `!hide && usePending()` 时，草稿放行后 hide 由真变假，hook 数量变多，React 报 #310 整页白屏
  const pendingAct = usePending(r.code)?.act
  const movePending = !hideMovePending && pendingAct === 'move'

  return (
    <header className="shrink-0 border-b border-line px-4 pt-1 pb-3 sm:px-5">
      <EditableText wrap draftKey={`edit:${r.code}:title`} value={r.title} placeholder={t.reqs.titlePlaceholder} onSave={(v) => v && save({ title: v })} boxClassName="-mx-3" className="h-auto py-1 font-display text-lg leading-snug" />
      <div className="mt-2 flex flex-wrap items-center gap-2">
        <StatusMenu r={r} size="md" />
        <PlanBadge r={r} className="px-2.5 py-1 text-sm" />
        <DesignBadge r={r} className="px-2.5 py-1 text-sm" />
        <ReleaseBadge r={r} />
        <ReviewBadge r={r} />
        <span className={cx('contents', compact && 'max-sm:hidden')}>
        <Menu
          align="start"
          trigger={
            <button className={chip}>
              <PriorityDot p={r.priority} />
              {t.priority[r.priority]}
              <ChevronDown className="size-3 opacity-70 dark:opacity-100" />
            </button>
          }
          items={priorities.map((p) => ({ label: t.priority[p], checked: p === r.priority, icon: <PriorityDot p={p} />, onSelect: () => save({ priority: p as ReqFields['priority'] }) }))}
        />
        <Menu
          align="start"
          trigger={
            <button className={chip}>
              <ProjGlyph />
              <span className="truncate">{r.project_name || t.reqs.noProject}</span>
              <ChevronDown className="size-3 shrink-0 opacity-70 dark:opacity-100" />
            </button>
          }
          items={[
            { label: t.reqs.noProject, checked: !r.project_id, onSelect: () => save({ project_id: undefined }) },
            ...(projects.data?.projects ?? []).filter((p) => !p.hidden || p.id === r.project_id).map((p) => ({ label: p.name, hint: p.remote, checked: p.id === r.project_id, onSelect: () => save({ project_id: p.id }) })),
          ]}
        />
        </span>
        {/* 当前范围不含这条需求的项目时（R-510）：项目已写在左边的胶囊里，这里只给切换 */}
        <ScopeJump projectId={r.project_id} />
        <button onClick={() => setOpen(!open)} className="ml-auto inline-flex items-center gap-1 rounded-md px-2 py-1 text-[13px] text-fg-3 transition hover:bg-hover hover:text-fg">
          {t.reqs.brief}
          <ChevronDown className={cx('size-3.5 transition-transform', open && 'rotate-180')} />
        </button>
      </div>
      <OwnLine r={r} />
      {!open && (
        <div
          role="button"
          tabIndex={0}
          onClick={() => setOpen(true)}
          onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), setOpen(true))}
          className={cx('mt-2 block w-full cursor-pointer text-left text-[13px] leading-relaxed text-fg-3 transition outline-none hover:text-fg-2 focus-visible:text-fg-2', compact && 'max-sm:hidden')}
        >
          {/* 截断放在里面的块上：WebKit（iPad Safari）不让 button 变成 -webkit-box，line-clamp 直接加在 button 上会失效（R-182） */}
          <span className="line-clamp-2">
            {focus && r.acceptance ? (
              <>
                <span className="mr-1.5 font-medium text-fg-2">{t.reqs.acceptance}</span>
                <Linkify text={plainText(r.acceptance)} />
              </>
            ) : (
              <Linkify text={plainText(r.detail || r.acceptance) || t.reqs.briefEmpty} />
            )}
          </span>
        </div>
      )}
      <Collapse show={open}>
        <div className="mt-3 max-h-[34dvh] space-y-3 overflow-y-auto overscroll-contain rounded-xl bg-surface-2 p-3 text-sm">
          <BriefBody r={r} />
        </div>
      </Collapse>
      {/* 在抽屉里改状态（R-201）：撤销条就在状态下面，不用去找盘面上被抽屉挡住的块 */}
      {movePending && <PendingBar k={r.code} className="mt-2.5" />}
    </header>
  )
}

// BriefBody：需求说明——描述、验收标准、关联会话、来源与方案文档。抽屉里收在「说明」折叠区，手机详情页是「说明」页签（R-510）。
function BriefBody({ r }: { r: Requirement }) {
  const sessions = useSessions()
  const { updateReq, linkReq } = useActions()
  const openSession = useOpenSession()
  const save = (patch: Partial<ReqFields>) => void updateReq(r.code, toFields(r, patch))
  const sessByKey = new Map((sessions.data?.sessions ?? []).map((s) => [s.key, s]))
  const linkable = (sessions.data?.sessions ?? []).filter((s) => !r.sessions.includes(s.key) && s.state !== 'ended')
  return (
    <>
      <section>
        <h3 className="mb-0.5 text-xs font-medium text-fg-3">{t.reqs.detail}</h3>
        <AttachZone value={r.files ?? []} onChange={(files) => save({ files: files.map((f) => f.id) })} compact className="-mx-3" listClassName="px-3">
          <EditableMd draftKey={`edit:${r.code}:detail`} value={r.detail} placeholder={t.reqs.detailPlaceholder} onSave={(v) => save({ detail: v })} />
        </AttachZone>
      </section>
      <section>
        <h3 className="mb-0.5 text-xs font-medium text-fg-3">{t.reqs.acceptance}</h3>
        <EditableMd draftKey={`edit:${r.code}:acceptance`} value={r.acceptance} placeholder={t.reqs.acceptancePlaceholder} onSave={(v) => save({ acceptance: v })} boxClassName="-mx-3" />
      </section>
      <section>
        <div className="mb-1 flex items-center justify-between">
          <h3 className="text-xs font-medium text-fg-3">{t.reqs.sessions}</h3>
          <Menu
            width="min-w-[280px]"
            trigger={
              <Button size="sm" variant="ghost" icon={<Link2 className="size-3.5" />} disabled={!linkable.length} className="-my-1">
                {t.session.link}
              </Button>
            }
            items={linkable.map((s) => ({
              label: [s.title || s.project_name || s.cwd, s.device_name].filter(Boolean).join(t.common.sep),
              hint: s.summary || s.last_prompt,
              icon: <StatusDot state={s.state} />,
              onSelect: () => void linkReq(r.code, s.key),
            }))}
          />
        </div>
        {r.sessions.length ? (
          <div className="flex flex-wrap gap-1.5">
            {r.sessions.map((k) => {
              const s = sessByKey.get(k)
              return (
                <span key={k} className="group inline-flex max-w-full items-center gap-1.5 rounded-lg border border-line bg-surface py-1 pr-1 pl-2 text-[13px]">
                  {s ? <StatusDot state={s.state} /> : <span className="size-2 rounded-full bg-line-strong" />}
                  <button onClick={() => s && openSession(k)} className="min-w-0 text-fg-2 hover:text-fg">
                    <span className="block truncate">{s ? [s.title || s.project_name, s.device_name].filter(Boolean).join(t.common.sep) : t.reqs.sessionGone}</span>
                  </button>
                  <button onClick={() => void linkReq(r.code, k, true)} aria-label={t.session.unlink} className="rounded p-0.5 text-fg-3 hover:bg-hover hover:text-fg">
                    <X className="size-3" />
                  </button>
                </span>
              )
            })}
          </div>
        ) : (
          <p className="text-[13px] text-fg-3">{t.reqs.noSessions}</p>
        )}
      </section>
      <div className="grid gap-3 sm:grid-cols-2">
        <section>
          <h3 className="mb-0.5 text-xs font-medium text-fg-3">{t.reqs.source}</h3>
          <EditableText value={r.source} placeholder={t.reqs.sourcePlaceholder} onSave={(v) => save({ source: v })} className="-mx-3" />
        </section>
        <section>
          <h3 className="mb-0.5 flex items-center gap-1 text-xs font-medium text-fg-3">
            {t.reqs.docLink}
            {/^https?:\/\//.test(r.doc_link) && (
              <a href={r.doc_link} target="_blank" rel="noreferrer" className="text-accent">
                <ExternalLink className="size-3" />
              </a>
            )}
          </h3>
          <EditableText value={r.doc_link} placeholder={t.reqs.docLinkPlaceholder} onSave={(v) => save({ doc_link: v })} className="-mx-3 font-mono text-[13px]" />
        </section>
      </div>
    </>
  )
}

// Composer：底部输入。待验收时是统一的 Verdict（R-161）：[附言（退回时必填）][退回][通过]，都先进撤销期，到点盖印；
// 连续验收时盖印后滑到下一条。其它状态——可以随时给 Agent 留言（只送达，不改需求状态）。
// row：手机详情页的一行输入区（R-510）——带回形针的圆角输入框和发送圆钮（有字才变朱砂）；指派、邀请评审挪到告警条和顶栏 ⋯
function Composer({ r, pending, onJump, incoming, onIncoming, row }: { r: Requirement; pending: number; onJump: () => void; incoming?: File[]; onIncoming?: () => void; row?: boolean }) {
  const vp = useViewportState()
  const { note } = useActions()
  const verdict = useReqVerdict()
  const own = useOwnership()(r)
  const [busy, wrap] = useBusy()
  const uploading = useUploading()
  // 草稿（R-202）：验收附言 / 退回意见 / 留言都存在 req:R-12，翻到下一件、关抽屉、刷新后回来还在；提交成功才清
  const dr = useDraft<{ text: string; files: FileRef[] }>(`req:${r.code}`, { text: '', files: [] })
  const { text, files } = dr.value
  const setText = (v: string) => dr.set({ text: v })
  const setFiles = (v: FileRef[]) => dr.set({ files: v })
  const reviewing = r.status === 'review'
  const dirty = dr.dirty
  // 主助理建议退回时，用户同意可以不写附言（R-242）
  const byAdvice = reviewing && r.advice?.verdict === 'return'
  const box = useRef<HTMLTextAreaElement>(null)
  const attachRef = useRef<(() => void) | null>(null)
  const [expanded, setExpanded] = useState(false)
  const canExpand = !reviewing && shouldOfferFullscreenEdit(text)
  const maxBoxH = useComposerMaxHeight({
    hasAttachments: files.length > 0,
    hasActionRow: !row,
    hasToolsBar: !!row && (canExpand || (dirty && dr.hint)),
    compact: !!row,
  })
  const pend = usePending(r.code)
  const clear = dr.drop
  const send = () =>
    wrap(async () => {
      if (await note(r.code, text, files.map((f) => f.id))) {
        setExpanded(false)
        toast(t.reqs.noteSent)
        clear()
      }
    })
  const ids = files.map((f) => f.id)
  // 通过时也可以带附言（作为留言送达，需求仍是已完成）。
  // 连续验收（docs/principles.md 第 8 条）：通过后停在这一条盖着撤销遮罩，撤销期走完才翻到下一条（ReqPanel 的 useAdvance，R-226）
  const pass = () => {
    if (pend) return
    verdict.pass(r.code, { comment: text, files: ids, after: clear })
  }
  const back = () => {
    if (pend) return
    if (!dirty && !byAdvice) return box.current?.focus()
    verdict.back(r.code, { comment: text, files: ids, after: clear })
  }
  // 快捷键 A / ⌘↵ 通过，R 只聚焦附言框（R-127），⌘⌫ 退回（没写意见时同样先聚焦附言框）
  useKsEvent('ks:pass', (code) => code === r.code && reviewing && pass())
  useKsEvent('ks:revise', (code) => {
    if (code === r.code && reviewing) box.current?.focus()
  })
  useKsEvent('ks:back', (code) => code === r.code && reviewing && back())
  const hint = pending ? (
    <button onClick={onJump} className="flex min-w-0 items-center gap-2 text-xs font-medium text-reply transition hover:opacity-80">
      <span className="kite-tug size-2 shrink-0 rotate-45 rounded-[1.5px] bg-reply" />
      <span className="truncate">{t.reqs.lineAsk(pending)}</span>
    </button>
  ) : own && !reviewing ? null : ( // 顶部 OwnLine 已经写了谁在负责，这里不再重复（R-138）
    <span className="flex min-w-0 items-center gap-2 text-xs text-fg-3">
      <ReqGlyph status={r.status} />
      <span className="truncate">{reviewing ? t.reqs.reviewBanner : (t.reqs.line[r.status] ?? t.reqStatus[r.status])}</span>
    </span>
  )
  const reviewer = r.status !== 'shelved' && <ReviewerButton code={r.code} projectId={r.project_id} projectName={r.project_name} />
  if (reviewing)
    // 撤销期里判断栏照原样留着，上面盖遮罩（R-218）；盖印后换成「已通过」
    return pend && pend.phase !== 'wait' ? (
      <PendingBar k={r.code} />
    ) : (
      <Verdict
        pendingKey={r.code}
        scene="accept"
        stack
        noteRef={box}
        note={text}
        onNote={setText}
        files={files}
        onFiles={setFiles}
        incoming={incoming}
        onIncoming={onIncoming}
        draft={dr}
        onPass={pass}
        onBack={back}
        backByAdvice={byAdvice}
        size="md"
        extra={
          <div className="flex min-w-0 items-center gap-2">
            <div className="min-w-0 flex-1">
              <DraftHint h={dr}>{hint}</DraftHint>
            </div>
            {reviewer}
          </div>
        }
      />
    )
  const onKey = (e: React.KeyboardEvent) => {
    if (e.nativeEvent.isComposing || e.keyCode === 229) return
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
      e.preventDefault()
      if (dirty) void send()
    }
  }
  const fullEditor = (
    <FullscreenEditor
      open={expanded}
      onClose={() => setExpanded(false)}
      title={t.reqs.noteSend}
      value={text}
      onChange={setText}
      placeholder={row ? t.reqs.notePlaceholderShort : t.reqs.notePlaceholder}
      sourceRef={box}
      footer={
        <div className="flex items-center justify-end gap-2">
          <div className="min-w-0 flex-1">
            <DraftHint h={dr}>{hint}</DraftHint>
          </div>
          <Button variant="primary" disabled={!dirty || uploading} loading={busy} icon={<CornerDownLeft className="size-4" />} onClick={() => void send()}>
            {t.reqs.noteSend}
          </Button>
        </div>
      }
    />
  )
  if (row) {
    const ultraTight = vp.visibleHeight <= 240
    return (
      <div onKeyDown={onKey}>
        {pending > 0 && !ultraTight && <div className="mb-2 px-1">{hint}</div>}
        <AttachZone value={files} onChange={setFiles} compact tight={ultraTight} hideTrigger stripAbove triggerRef={attachRef} incoming={incoming} onIncoming={onIncoming}>
          <div className="flex items-end gap-1.5">
            <MobileAttachButton tight={ultraTight} onClick={() => attachRef.current?.()} />
            <MobileInputShell
              tight={ultraTight}
              hint={!ultraTight && dr.hint ? <DraftHint h={dr} className="text-[11.5px]" /> : undefined}
              canClear={dirty}
              onClear={() => {
                dr.clear()
                box.current?.focus()
              }}
              canExpand={canExpand}
              onExpand={() => setExpanded(true)}
            >
              <Textarea
                ref={box}
                unstyled
                minRows={1}
                maxHeight={maxBoxH}
                value={text}
                placeholder={t.reqs.notePlaceholderShort}
                onChange={(e) => setText(e.target.value)}
                className={ultraTight ? MOBILE_TEXTAREA_TIGHT_CLS : MOBILE_TEXTAREA_CLS}
              />
            </MobileInputShell>
            <button
              onClick={() => void send()}
              disabled={!dirty || uploading || busy}
              aria-label={t.reqs.noteSend}
              className={cx('press flex shrink-0 items-center justify-center rounded-full transition-colors', ultraTight ? 'size-8' : 'size-10', dirty && !uploading ? 'bg-seal text-seal-fg' : 'bg-surface-2 text-fg-3')}
            >
              {busy ? <Loader2 className={cx(ultraTight ? 'size-4' : 'size-[18px]', 'animate-spin')} /> : <ArrowUp className={ultraTight ? 'size-4' : 'size-5'} strokeWidth={2.2} />}
            </button>
          </div>
        </AttachZone>
        {fullEditor}
      </div>
    )
  }
  return (
    <div onKeyDown={onKey}>
      <AttachZone value={files} onChange={setFiles} compact incoming={incoming} onIncoming={onIncoming}>
        <DraftField h={dr}>{(pad) => <Textarea ref={box} minRows={1} maxHeight={maxBoxH} value={text} placeholder={t.reqs.notePlaceholder} onChange={(e) => setText(e.target.value)} className={pad} />}</DraftField>
      </AttachZone>
      <div className="mt-2.5 flex items-center gap-2">
        <div className="min-w-0 flex-1">
          <DraftHint h={dr}>{hint}</DraftHint>
        </div>
        {canExpand && (
          <Button type="button" size="icon-sm" variant="ghost" data-expand-editor="" aria-label={t.draft.expandEdit} onClick={() => setExpanded(true)} className="shrink-0 text-fg-3 hover:text-fg">
            <Maximize2 className="size-4" />
          </Button>
        )}
        {reviewer}
        {r.status !== 'done' && r.status !== 'shelved' && <AssignButton code={r.code} projectId={r.project_id} />}
        <Button variant="primary" disabled={!dirty || uploading} loading={busy} icon={<CornerDownLeft className="size-4" />} onClick={send}>
          {t.reqs.noteSend}
        </Button>
      </div>
      {fullEditor}
    </div>
  )
}

// ---------- 抽屉：导航与切换 ----------


export function ReqPanel({ refId, onClose }: { refId: string | null; onClose: () => void }) {
  const now = useNow()
  const all = useRequirements().data ?? []
  const [params, setParams] = useSearchParams()
  const draftMode = params.get('q') === 'drafts' // 逐条确认草稿（R-133）
  const draftProject = params.get('qp') ?? ''
  const setStatus = useSetStatus()
  const [acting, setActing] = useState(false)
  const { deleteReq } = useActions()
  const confirm = useConfirm()
  const navigate = useNavigate()
  const to = useScopedTo()
  const [dir, setDir] = useState<Dir>('next')
  const [finished, setFinished] = useState<string | null>(null) // 连续处理完时显示的一句话（某项目的待验收 / 草稿都处理完了）
  const internal = useRef(false)
  const [anchor, setAnchor] = useState<{ project: string; review: boolean; drafts?: boolean } | null>(null)
  const cur = all.find((x) => x.code === refId)
  const peek = usePeek(refId, refId)
  const goBack = useGoBack()
  const pendMap = usePendingMap()

  // 从外部打开（不是抽屉内切换）时，确定这次要连续处理的范围：同一项目的待验收，或同一项目未关闭的需求。
  useEffect(() => {
    if (!refId) {
      setAnchor(null)
      setFinished(null)
      return
    }
    if (internal.current) {
      internal.current = false
      return
    }
    if (cur) setAnchor(draftMode ? { project: draftProject, review: false, drafts: true } : { project: cur.project_id || '', review: cur.status === 'review' })
  }, [refId, cur?.id, draftMode]) // eslint-disable-line react-hooks/exhaustive-deps

  const queue = useMemo(() => {
    if (!anchor) return cur ? [cur] : []
    // 草稿队列：范围内全部草稿（可跨项目），处理过的那条留在原位，前后顺序不乱
    if (anchor.drafts) return all.filter((x) => (!anchor.project || x.project_id === anchor.project) && (x.code === refId || x.status === 'draft')).sort(sortDrafts)
    return all.filter((x) => (x.project_id || '') === anchor.project && (x.code === refId || (anchor.review ? x.status === 'review' : !closed(x)))).sort(sortReqs)
  }, [all, anchor, refId, cur])
  const idx = queue.findIndex((x) => x.code === refId)
  const prev = idx > 0 ? queue[idx - 1] : undefined
  const next = idx >= 0 && idx < queue.length - 1 ? queue[idx + 1] : undefined
  usePrefetchReqs([prev?.code, next?.code, queue[idx - 2]?.code, idx >= 0 ? queue[idx + 2]?.code : undefined])

  const go = (code: string, d: Dir) => {
    internal.current = true
    setDir(d)
    setFinished(null)
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        n.set('r', code)
        return n
      },
      { replace: true },
    )
  }
  // 连续验收：这一条撤销期走完、盖印之后才滑到下一条；撤销期内自己翻走会取消这次自动跳转；浮动条里撤回时回到这一条（R-226）
  const onAdvance = (code: string) => {
    // 已经下了判断、还在撤销期里的不算下一件（它在服务端仍是待验收）
    const target = queue.filter((x) => x.code !== code && (!anchor?.review || x.status === 'review') && !pendMap.has(x.code))
    const after = target.find((x) => queue.indexOf(x) > idx) ?? target[target.length - 1]
    if (after) go(after.code, 'pass')
    else {
      setDir('pass')
      setFinished(t.reqs.allReviewed(cur?.project_name || t.reqs.noProject))
    }
  }
  const here = refId
  useAdvance(here ?? undefined, !!anchor?.review && !finished, () => here && onAdvance(here), () => here && go(here, 'prev'), 'pass')

  // 逐条确认：确认（改为待开始）或搁置后滑到下一条草稿；没有了就显示「草稿都处理完了」
  const draftAct = async (status: 'ready' | 'shelved') => {
    if (!cur || acting) return
    setActing(true)
    const ok = await setStatus(cur, status).finally(() => setActing(false))
    if (!ok) return
    const rest = queue.filter((x) => x.code !== cur.code && x.status === 'draft')
    const after = rest.find((x) => queue.indexOf(x) > idx) ?? rest[0]
    if (after) go(after.code, 'pass')
    else {
      setDir('pass')
      setFinished(t.pool.queue.allDone)
    }
  }

  // ← → 切换（输入时不拦截）
  useEffect(() => {
    if (!refId) return
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement
      if (el.closest('input, textarea, [contenteditable=true], [role=menu]')) return
      if (e.key === 'ArrowLeft' && prev) go(prev.code, 'prev')
      if (e.key === 'ArrowRight' && next) go(next.code, 'next')
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })
  // J / K（R-127）：与 ← → 同样切换上下一条
  useKsEvent('ks:req-step', (d) => {
    if (d === 1 && next) go(next.code, 'next')
    if (d === -1 && prev) go(prev.code, 'prev')
  }, !!refId)

  const navBtn = 'flex size-8 items-center justify-center rounded-lg text-fg-2 transition hover:bg-hover hover:text-fg active:scale-95 disabled:pointer-events-none disabled:opacity-30 pointer-coarse:size-10'
  // 顶栏按「哪一条」画：邻件在带子上露出来时，顶栏就已经是它自己的（第几条、编号、谁创建），切过来时不变
  // 分享、删除：抽屉顶栏和手机详情页的 ⋯ 共用
  const moreItems = (x: Requirement): MenuItem[] => [
    { label: t.share.menu, icon: <Share2 />, onSelect: () => navigate(to('shares/new', `with=${encodeURIComponent(x.code)}`)) },
    { type: 'separator' },
    {
      label: t.common.delete,
      icon: <Trash2 />,
      danger: true,
      onSelect: async () => {
        if (await confirm({ title: t.common.delete, description: t.reqs.deleteConfirm, confirmText: t.common.delete, danger: true })) {
          if (await deleteReq(x.code)) {
            toast(t.reqs.deleted)
            onClose()
          }
        }
      },
    },
  ]
  const topFor = (code: string | null) => {
    const x = queue.find((v) => v.code === code) ?? (code === cur?.code ? cur : undefined)
    const i = queue.findIndex((v) => v.code === code)
    const n = { i, prev: i > 0 ? queue[i - 1] : undefined, next: i >= 0 && i < queue.length - 1 ? queue[i + 1] : undefined }
    const pos = queue.length > 1 ? `${n.i + 1} / ${queue.length}` : ''
    return (
    <PageOrDesk
      page={
        <PageTop x={x} pos={pos} prev={n.prev} next={n.next} onNav={(y, d) => go(y.code, d)} onClose={onClose} more={x ? moreItems(x) : []} />
      }
    >
    <div className="flex shrink-0 items-center gap-1 px-3 pt-3 pb-1 sm:px-4">
      {goBack ? <BackButton back={goBack} /> : queue.length > 1 && (
        <>
          <Tip content={n.prev ? `${n.prev.code} ${n.prev.title}` : undefined}>
            <button className={navBtn} disabled={!n.prev} aria-label={t.reqs.prev} onClick={() => n.prev && go(n.prev.code, 'prev')}>
              <ChevronLeft className="size-[18px]" />
            </button>
          </Tip>
          <Tip content={n.next ? `${n.next.code} ${n.next.title}` : undefined}>
            <button className={navBtn} disabled={!n.next} aria-label={t.reqs.next} onClick={() => n.next && go(n.next.code, 'next')}>
              <ChevronRight className="size-[18px]" />
            </button>
          </Tip>
          <span className="ml-1 text-xs text-fg-3 tabular">{anchor?.drafts ? t.pool.queue.position(n.i + 1, queue.length) : t.reqs.position(n.i + 1, queue.length, !!anchor?.review)}</span>
        </>
      )}
      <span className="ml-auto flex min-w-0 items-center gap-1 truncate px-1 text-xs text-fg-3">
        {x && (
          <>
            <RefChip code={x.code} status={x.status} link={false} />
            {/* 谁创建的（R-195 第 5 点）：身份胶囊 + 当时的会话标题，点开是那个会话；老数据没记录会话的写「Agent（没记录是哪个会话）」 */}
            <span className="flex min-w-0 items-center gap-1 max-sm:hidden">
              <span className="shrink-0">·</span>
              <CreatedBy r={x} />
              <span className="shrink-0 whitespace-nowrap">{t.reqs.createdAt(relTime(x.created_at, now))}</span>
            </span>
          </>
        )}
      </span>
      {x && (
        <Menu
          trigger={
            <button className={navBtn} aria-label={t.common.more}>
              <MoreHorizontal className="size-4" />
            </button>
          }
          items={moreItems(x)}
        />
      )}
      <button className={navBtn} aria-label={t.common.close} onClick={onClose}>
        <X className="size-[18px]" />
      </button>
    </div>
    </PageOrDesk>
  )
  }
  const top = topFor(refId)
  // 逐条确认草稿的操作条：邻件也画上（不可点），切过来时版面不变
  const draftBarFor = (x: Requirement | undefined) => {
    if (!anchor?.drafts || !x || finished) return null
    const i = queue.findIndex((v) => v.code === x.code)
    const nx = i >= 0 && i < queue.length - 1 ? queue[i + 1] : undefined
    return (
    <div className="mx-3 mt-1 mb-1 flex shrink-0 flex-wrap items-center gap-2 rounded-xl bg-sunken/80 px-3 py-2 sm:mx-4">
      <span className="text-xs text-fg-3">{t.pool.draftHintShort}</span>
      <div className="ml-auto flex items-center gap-1.5">
        <Button size="sm" variant="ghost" disabled={!nx || acting} onClick={() => nx && go(nx.code, 'next')}>
          {t.pool.queue.skip}
        </Button>
        <Button size="sm" disabled={x.status !== 'draft' || acting} onClick={() => void draftAct('shelved')}>
          {t.pool.queue.shelve}
        </Button>
        <Button size="sm" variant="primary" icon={<Check className="size-3.5" />} disabled={x.status !== 'draft'} loading={acting} onClick={() => void draftAct('ready')}>
          {t.pool.queue.confirm}
        </Button>
      </div>
    </div>
  )
  }
  const headFor = (code: string) => {
    const x = queue.find((v) => v.code === code) ?? (code === cur?.code ? cur : undefined)
    const bar = draftBarFor(x)
    const tp = code === refId ? top : topFor(code)
    return bar ? (
      <>
        {tp}
        {bar}
      </>
    ) : (
      tp
    )
  }

  return (
    <PeekScope peek={peek}>
    <Panel
      open={!!refId}
      onClose={onClose}
      wide="approval"
      bare
      aside={peek.stack.length && refId ? <RefPeek peek={peek} from={`r:${refId}`} mainLabel={refId} /> : undefined}
      onAsideClose={peek.close}
      title={cur ? `${cur.code} ${cur.title}` : t.reqs.title}
    >
      {/* 左右拖 / 妙控板双指横滑切换上一条 / 下一条（R-73），和顶栏 ‹ ›、← → 同一条带子 */}
      <Pager
        k={finished ? 'finished' : (refId ?? '')}
        dir={dir === 'prev' ? -1 : 1}
        prev={finished ? undefined : prev?.code}
        next={finished ? undefined : next?.code}
        prevPreview={finished || !prev ? undefined : { code: prev.code, tag: t.reqStatus[prev.status], meta: prev.priority, title: prev.title }}
        nextPreview={finished || !next ? undefined : { code: next.code, tag: t.reqStatus[next.status], meta: next.priority, title: next.title }}
        onNav={(d) => {
          const x = d > 0 ? next : prev
          if (!x) return false
          go(x.code, d > 0 ? 'next' : 'prev')
        }}
        render={(code) => (code === 'finished' ? <AllDone message={finished || ''} onClose={onClose} top={top} /> : <ReqView refId={code} top={headFor(code)} />)}
      />
    </Panel>
    </PeekScope>
  )
}

// PageOrDesk：手机全屏详情页画 page，抽屉里画 children
function PageOrDesk({ page, children }: { page: ReactNode; children: ReactNode }) {
  return usePageMode() ? page : children
}

// PageTop：手机详情页的顶栏（R-510）——「‹」、编号 / 状态 / 优先级芯片（点按就地修改），右侧翻页 ‹ i / n › 和 ⋯。
// ⋯ 里是项目、邀请评审、分享、删除；「指派」在告警条右端。下拉关闭改成返回（「‹」、浏览器返回、主屏应用里左缘右拖）。
function PageTop({ x, pos, prev, next, onNav, onClose, more }: { x?: Requirement; pos: string; prev?: Requirement; next?: Requirement; onNav: (y: Requirement, d: Dir) => void; onClose: () => void; more: MenuItem[] }) {
  const vp = useViewportState()
  const ultraTight = vp.visibleHeight <= 240
  const projects = useProjects()
  const { updateReq } = useActions()
  const reviewers = useReviewerItems(x?.code ?? '', x?.project_id, x?.project_name)
  const save = (patch: Partial<ReqFields>) => x && void updateReq(x.code, toFields(x, patch))
  const btn = 'press tap flex size-8 shrink-0 items-center justify-center rounded-full text-fg-2 disabled:opacity-30'
  const items: MenuItem[] = x
    ? [
        {
          type: 'sub',
          label: t.reqs.project,
          icon: <FolderGit2 />,
          items: [
            { label: t.reqs.noProject, checked: !x.project_id, onSelect: () => save({ project_id: undefined }) },
            ...(projects.data?.projects ?? []).filter((p) => !p.hidden || p.id === x.project_id).map((p): MenuItem => ({ label: p.name, hint: p.remote, checked: p.id === x.project_id, onSelect: () => save({ project_id: p.id }) })),
          ],
        },
        ...(x.status !== 'shelved' ? [{ type: 'sub', label: t.reviewer.button, icon: <ScanSearch />, items: reviewers, width: 'w-80 max-w-[calc(100vw-16px)]' } as MenuItem] : []),
        ...more,
      ]
    : []
  return (
    <div data-req-header="" className={cx('flex shrink-0 items-center gap-1 border-b border-line bg-surface pr-1 pl-2', ultraTight ? 'h-10' : 'h-12')}>
      <PanelBack onClose={onClose} />
      {x && (
        <div className="flex min-w-0 items-center gap-1.5">
          <RefChip code={x.code} status={x.status} link={false} className="shrink-0" />
          <StatusMenu r={x} size="md" />
          <Menu
            align="start"
            trigger={
              <button aria-label={t.priority[x.priority]} className="press inline-flex h-[30px] shrink-0 items-center gap-1.5 rounded-chip bg-sunken px-2 text-sm font-medium text-fg-2 tabular">
                <PriorityDot p={x.priority} />
                {x.priority}
              </button>
            }
            items={priorities.map((p) => ({ label: t.priority[p], checked: p === x.priority, icon: <PriorityDot p={p} />, onSelect: () => save({ priority: p as ReqFields['priority'] }) }))}
          />
        </div>
      )}
      <span className="flex-1" />
      {pos && (
        <span className="flex shrink-0 items-center">
          <button className={btn} disabled={!prev} aria-label={t.reqs.prev} onClick={() => prev && onNav(prev, 'prev')}>
            <ChevronLeft className="size-[18px]" />
          </button>
          {/* 窄屏（< 380px）放不下「6 / 12」：只留翻页箭头，免得压到左边的优先级芯片 */}
          <span className="text-meta whitespace-nowrap text-fg-3 tabular max-[379px]:hidden">{pos}</span>
          <button className={btn} disabled={!next} aria-label={t.reqs.next} onClick={() => next && onNav(next, 'next')}>
            <ChevronRight className="size-[18px]" />
          </button>
        </span>
      )}
      {x && (
        <Menu
          width="min-w-[220px]"
          trigger={
            <button className={btn} aria-label={t.common.more}>
              <MoreHorizontal className="size-5" />
            </button>
          }
          items={items}
        />
      )}
    </div>
  )
}

// CreatedBy：谁创建的（R-195 第 5 点）——身份胶囊 + 当时的会话标题，点开是那个会话；老数据没记录会话的写「Agent（没记录是哪个会话）」。
// 自己取这一条的详情（和 ReqView 同一个查询），邻件的顶栏也能先画好。
function CreatedBy({ r }: { r: Requirement }) {
  const detail = useRequirement(r.code).data
  const created = detail?.status_changes?.find((c) => c.via === 'create')
  return created ? <Who actor={created.actor} session={created.session} role={created.role} title={created.session_title} className="max-w-[18em]" /> : <Who actor={r.created_by === 'user' ? 'user' : 'agent'} />
}

// BackButton：「在这里打开」之后，新抽屉顶上回到原来那个（R-196）。
export function BackButton({ back }: { back: NonNullable<ReturnType<typeof useGoBack>> }) {
  return (
    <button onClick={back.go} className="mr-1 inline-flex shrink-0 items-center gap-0.5 rounded-lg bg-sunken py-1 pr-2.5 pl-1.5 text-[13px] font-medium text-fg-2 transition hover:bg-hover hover:text-fg active:scale-[0.97] pointer-coarse:py-1.5">
      <ChevronLeft className="size-4" />
      {back.code ? t.peek.back(back.code) : t.peek.backPlain}
    </button>
  )
}

function AllDone({ message, onClose, top }: { message: string; onClose: () => void; top: ReactNode }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center">
        <span className="flex size-14 items-center justify-center rounded-2xl bg-run-soft text-run">
          <CheckCheck className="size-7" />
        </span>
        <div className="font-display text-lg text-fg">{message}</div>
        <Button className="mt-2" onClick={onClose}>
          {t.common.close}
        </Button>
      </div>
    </div>
  )
}
