import { useEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown, ChevronRight, LayoutGrid, List, ListPlus, MessageCircleQuestion, MoreHorizontal, Plus, Search, X } from 'lucide-react'
import type { Requirement } from '../api/client'
import { usePlans, usePool, useProjects, useRequirements } from '../api/queries'
import { t } from '../i18n'
import { ReqView } from '../app/reqDrawer'
import { DesignBadge } from '../app/design'
import { PlanBadge, PlansView, needsApproval } from '../app/plans'
import { OwnBadge, useOwnership } from '../app/ownership'
import { Ctx } from '../ui/contextMenu'
import { useReqMenu } from '../app/menus'
import { useOpenDraftQueue, useParamPage } from '../app/nav'
import { Collapse, Item, List as MotionList } from '../ui/motion'
import { cx, relTime, useMedia, useNow, usePref } from '../lib/util'
import { scopeKey } from '../lib/scope'
import { useMobileShell } from '../mobile/shell/MobileContext'
import { useScrollAnchor } from '../mobile/scroll/useScrollAnchor'
import { loadPageState, savePageState } from '../mobile/scroll/store'
import { useTouchDrag } from '../ui/touchDrag'
import { Button, Card, CardSkeleton, Empty, ErrorState, Input, PageHeader, Segmented, Switch, Tip } from '../ui/base'
import { GhostSkeleton, useGhost } from '../ui/shape'
import { PriorityTag } from '../ui/marks'
import { Menu, type MenuItem } from '../ui/overlay'
import { allStatuses, ReleaseBadge, StatusMenu, useSetStatus } from '../app/requirements'
import { PlanGlyph, ProjGlyph, RefChip, ReqGlyph, statusCls, TurnSeal } from '../ui/refmark'
import { nextView, useKsEvent } from '../app/command'
import { Flights } from '../app/flight'
import { PendingCover, usePendingMap } from '../app/verdict'
import { DraftMark } from '../app/draft'
import { shownStatus } from '../lib/pending'
import { ReviewBadge } from '../app/verify'
import { useScope } from '../app/scope'
import { LineTabs } from '../ui/group'
import {
  catColor,
  COL_PAD,
  DRAFT_PAD,
  TILE_GAP,
  TILE_MIN,
  DistBar,
  DoneBody,
  DoneCol,
  DraftBlock,
  FoldRow,
  flowStatuses,
  Legend,
  MetricCards,
  Metrics,
  NarrowCol,
  openStatuses,
  PhoneList,
  PoolProvider,
  sortDrafts,
  sortRecent,
  sortReqs,
  StatusGrid,
  useColorOf,
  useFillHeight,
  useWidth,
  type ColorBy,
  type Pool,
} from '../app/pool'

// 需求页 = 需求池（R-133）：以需求为单位、跨项目看全量，回答「池子里有什么、堆在哪、在不在流动」。
// 默认视图是盘面；列表、计划保留为次级视图。

type View = 'pool' | 'list' | 'plans'

function ViewLabel({ icon, text }: { icon: React.ReactNode; text: string }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      {icon}
      <span className="text-[13px]">{text}</span>
    </span>
  )
}

// ---------- 列表视图 ----------

// 按项目分组，组内按状态；点开就地展开详情。
function ReqListRow({ r, expanded, onToggle }: { r: Requirement; expanded: boolean; onToggle: () => void }) {
  const now = useNow()
  const menu = useReqMenu()
  const own = useOwnership()(r)
  return (
    <div className={cx('rounded-xl transition-colors', expanded ? 'bg-surface shadow-card ring-1 ring-line' : 'hover:bg-hover/60')}>
      <Ctx items={menu(r)} className="rounded-xl">
        <div role="button" tabIndex={0} data-nav-item="" onClick={onToggle} onKeyDown={(e) => e.key === 'Enter' && onToggle()} className="relative flex cursor-pointer items-center gap-3 rounded-xl px-3 py-2.5">
          {/* 撤销期（R-201 / R-218）：这一行已显示新状态，整行盖同一层撤销遮罩 */}
          <PendingCover k={r.code} />
          <ChevronRight className={cx('size-4 shrink-0 text-fg-3 transition-transform', expanded && 'rotate-90')} />
          <span onClick={(e) => e.stopPropagation()}>
            <StatusMenu r={r} />
          </span>
          <PriorityTag p={r.priority} />
          <span className="w-[68px] shrink-0">
            <RefChip code={r.code} status={r.status} link={false} />
          </span>
          <span className="min-w-0 flex-1 truncate text-sm text-fg">{r.title}</span>
          <DraftMark owners={[r.code]} />
          <PlanBadge r={r} className="max-sm:hidden" />
          <DesignBadge r={r} className="max-sm:hidden" />
          <ReleaseBadge r={r} className="max-sm:hidden" />
          <ReviewBadge r={r} className="max-sm:hidden" />
          {r.pending_decisions > 0 && (
            <Tip content={t.reqs.decisionsTip(r.pending_decisions)}>
              <span className="inline-flex items-center gap-1 text-xs text-wait tabular">
                <MessageCircleQuestion className="size-3.5" />
                {r.pending_decisions}
              </span>
            </Tip>
          )}
          {/* 草稿左边的状态已经写着「草稿」，右边不再重复「待你确认」（R-129） */}
          {own && own.tone !== 'locked' && own.tone !== 'draft' && <OwnBadge own={own} className="max-sm:hidden" />}
          {!own && r.next_actor === 'user' && r.status !== 'done' && <TurnSeal />}
          <span className="hidden w-20 shrink-0 text-right text-xs text-fg-3 sm:block">{relTime(r.updated_at, now)}</span>
        </div>
      </Ctx>
      <Collapse show={expanded}>
        <div className="flex max-h-[min(680px,78dvh)] flex-col border-t border-line">
          <ReqView refId={r.code} />
        </div>
      </Collapse>
    </div>
  )
}

function ListView({ items, projects, mobile }: { items: Requirement[]; projects: { id: string; name: string }[]; mobile?: boolean }) {
  const [expanded, setExpanded] = useState<string | null>(null)
  const order = new Map(allStatuses.map((s, i) => [s as string, i]))
  const groups = new Map<string, Requirement[]>()
  for (const r of items) groups.set(r.project_id || '', [...(groups.get(r.project_id || '') ?? []), r])
  const name = (id: string) => projects.find((p) => p.id === id)?.name || t.reqs.noProject
  if (!items.length) return <p className="py-12 text-center text-sm text-fg-3">{t.pool.noMatch}</p>
  return (
    <div className="space-y-7">
      {[...groups.entries()]
        .sort((a, b) => name(a[0]).localeCompare(name(b[0])))
        .map(([pid, rs]) => (
          <section key={pid || 'none'} className="rise">
            <div className="mb-2 flex items-center gap-2.5 px-1">
              <ProjGlyph className="size-4" />
              <h2 className="font-display text-[17px] font-semibold text-fg">{name(pid)}</h2>
              <span className="text-xs text-fg-3 tabular">{rs.length}</span>
            </div>
            <Card className="p-1.5">
              {mobile ? (
                <div className="space-y-0.5">
                  {rs
                    .sort((a, b) => (order.get(a.status) ?? 9) - (order.get(b.status) ?? 9) || sortReqs(a, b))
                    .map((r) => (
                      <div key={r.id} data-anchor-id={r.code}>
                        <ReqListRow r={r} expanded={expanded === r.code} onToggle={() => setExpanded(expanded === r.code ? null : r.code)} />
                      </div>
                    ))}
                </div>
              ) : (
                <MotionList space={2}>
                  {rs
                    .sort((a, b) => (order.get(a.status) ?? 9) - (order.get(b.status) ?? 9) || sortReqs(a, b))
                    .map((r) => (
                      <Item key={r.id} space={2} layout>
                        <ReqListRow r={r} expanded={expanded === r.code} onToggle={() => setExpanded(expanded === r.code ? null : r.code)} />
                      </Item>
                    ))}
                </MotionList>
              )}
            </Card>
          </section>
        ))}
    </div>
  )
}

// ---------- 盘面 ----------

type BoardProps = {
  width: number
  pool: Pool
  items: Requirement[] // 已按项目、搜索筛过
  shelved: boolean
  active: string | null
  onAll: (status: string) => void
    onConfirmEach: () => void
}

const PHONE = 700 // 内容区窄于此用手机布局

function Board({ width, pool, items, shelved, active, onAll, onConfirmEach }: BoardProps) {
  const since = useMemo(() => new Map(pool.items.map((x) => [x.code, x])), [pool.items])
  const by = (s: string) => {
    const list = items.filter((r) => r.status === s)
    return list.sort(s === 'draft' ? sortDrafts : s === 'done' || s === 'shelved' ? sortRecent(since) : sortReqs)
  }
  const done = by('done')
  const week = pool.done_daily.reduce((n, d) => n + d.count, 0)

  if (active) return <div className="flex h-full"><StatusGrid status={active} items={by(active)} width={width} onConfirmEach={onConfirmEach} /></div>

  // 横排：草稿块、状态列、已完成列用同一个需求块宽度 tw（不小于 TILE_MIN）。
  // 取放得下的最多草稿列数 n，把剩余宽度均摊给所有块（越宽列数越多，块宽基本不变）；n < 2 就放不下，走纵向。
  const k = flowStatuses.length + (shelved ? 1 : 0)
  const GAP = 12
  let n = 0
  let tw = 0
  for (let c = 16; c >= 2; c--) {
    const w = (width - GAP * (k + 1) - DRAFT_PAD - TILE_GAP * (c - 1) - COL_PAD * (k + 1)) / (c + k + 1)
    if (w >= TILE_MIN) {
      n = c
      tw = Math.floor(w)
      break
    }
  }
  if (n) {
    const colW = tw + COL_PAD
    return (
      <div className="flex h-full items-stretch gap-3">
        <DraftBlock items={by('draft')} cols={n} width={n * tw + TILE_GAP * (n - 1) + DRAFT_PAD} onConfirmEach={onConfirmEach} />
        {flowStatuses.map((s) => (
          <NarrowCol key={s} status={s} items={by(s)} width={colW} fill />
        ))}
        <DoneCol items={done} days={pool.done_daily} onAll={() => onAll('done')} width={colW} fill />
        {shelved && <NarrowCol status="shelved" items={by('shelved')} width={colW} fill />}
      </div>
    )
  }
  // 纵向：先「在流转」一行，再草稿整块，最后已完成（与搁置）折叠成一行摘要。
  // 块宽仍是同一个：草稿按可用宽度取列数，在流转各列取同样的块宽，一行放不下四列就排成两行两列，不压窄。
  const dn = Math.max(1, Math.floor((width - DRAFT_PAD + TILE_GAP) / (TILE_MIN + TILE_GAP)))
  const vtw = Math.floor((width - DRAFT_PAD - TILE_GAP * (dn - 1)) / dn)
  const flowCol = vtw + COL_PAD
  const flowCols = 4 * flowCol + 3 * GAP <= width ? 4 : 2
  const flowing = flowStatuses.reduce((x, s) => x + by(s).length, 0)
  const sh = by('shelved')
  return (
    <div className="flex h-full flex-col gap-4">
      <section className={cx('flex shrink-0 flex-col', flowCols === 4 ? 'max-h-[40%]' : 'max-h-[50%]')}>
        <div className="mb-2 flex shrink-0 items-center gap-2 px-1">
          <span className="text-[13px] font-semibold text-fg">{t.pool.flowing}</span>
          <span className="text-xs text-fg-3 tabular">{flowing}</span>
        </div>
        <div className="grid min-h-0 auto-rows-[minmax(0,1fr)] justify-start gap-3" style={{ gridTemplateColumns: `repeat(${flowCols}, ${flowCol}px)` }}>
          {flowStatuses.map((s) => (
            <NarrowCol key={s} status={s} items={by(s)} fill />
          ))}
        </div>
      </section>
      <DraftBlock items={by('draft')} cols={dn} onConfirmEach={onConfirmEach} className="shrink" />
      <FoldRow status="done" n={done.length} summary={t.pool.doneSummary(week, pool.done_yesterday)}>
        <DoneBody items={done} days={pool.done_daily} onAll={() => onAll('done')} />
      </FoldRow>
      {shelved && (
        <FoldRow status="shelved" n={sh.length} summary={t.pool.shelvedSummary(sh.length)}>
          <StatusGrid status="shelved" items={sh} width={width - 24} onConfirmEach={onConfirmEach} bare />
        </FoldRow>
      )}
    </div>
  )
}

// 手机（Mobile V2）：仅页签条自身原生横滚，单击切换；唯一接管主滚动容器锚点，切页签前先保存旧状态快照，绝不把新 DOM 写进旧锚点。
function PhoneBoard({
  items,
  statuses,
  status,
  setStatus,
  pool,
  scopeId,
  searchKey,
}: {
  items: Requirement[]
  statuses: string[]
  status: string
  setStatus: (s: string) => void
  pool: Pool
  scopeId: string
  searchKey: string
}) {
  const mobileShell = useMobileShell()
  const since = useMemo(() => new Map(pool.items.map((x) => [x.code, x])), [pool.items])
  const count = (s: string) => items.filter((r) => r.status === s).length
  const list = items.filter((r) => r.status === status).sort(status === 'draft' ? sortDrafts : status === 'done' || status === 'shelved' ? sortRecent(since) : sortReqs)
  const strip = useRef<HTMLDivElement>(null)

  const anchorKey = searchKey ? `${scopeId}::reqs::${status}::q=${searchKey}` : `${scopeId}::reqs::${status}`
  const { saveNow } = useScrollAnchor(mobileShell.contentEl, anchorKey, {
    enabled: mobileShell.active && mobileShell.layers.length === 0,
    claimOwner: true,
    resetOnMissing: true,
    readySignal: list.length,
  })

  const switchStatus = (next: string) => {
    if (next === status) return
    saveNow()
    setStatus(next)
  }

  useEffect(() => {
    const box = strip.current?.querySelector<HTMLElement>('[role=tablist]')
    const el = box?.querySelector<HTMLElement>('[aria-selected=true]')
    if (el && box) box.scrollTo({ left: el.offsetLeft - box.clientWidth / 2 + el.clientWidth / 2, behavior: 'smooth' })
  }, [status])

  return (
    <div>
      <div ref={strip} className="glass sticky top-0 z-10 -mx-4 border-b border-line">
        <LineTabs value={status} onChange={switchStatus} items={statuses.map((s) => ({ v: s, label: t.reqStatus[s], n: count(s) }))} />
      </div>
      <div className="min-h-[40vh] pt-3 pb-4">
        <PhoneList status={status} items={list} />
      </div>
    </div>
  )
}

// PhoneBar：手机上 6px 的状态比例条（R-510），只表示比例，各状态的数写在页签上
function PhoneBar({ counts, statuses }: { counts: Record<string, number>; statuses: readonly string[] }) {
  const sum = statuses.reduce((n, s) => n + (counts[s] ?? 0), 0) || 1
  return (
    <span aria-hidden className="flex h-1.5 min-w-0 flex-1 gap-0.5 overflow-hidden rounded-full">
      {statuses.map((s) =>
        counts[s] ? <span key={s} style={{ flex: `${Math.max(counts[s] / sum, 0.012)} 1 0` }} className={cx('h-full', statusCls[s]?.dot, (s === 'draft' || s === 'shelved') && 'bg-fg-3/35')} /> : null,
      )}
    </span>
  )
}

// ---------- 页面 ----------

export default function RequirementsPage() {
  const q = useRequirements()
  const projects = useProjects()
  const plans = usePlans()
  const [measure, width] = useWidth()
  const [rootEl, setRootEl] = useState<HTMLElement | null>(null)
  const setStatus = useSetStatus()
  const openQueue = useOpenDraftQueue()
  // 需求页跟范围走（R-510）：去掉页内项目筛选。单项目范围直接用项目参数；工作空间范围按成员过滤
  const sc = useScope()
  const project = sc.projectId ?? ''
  const keep = sc.inScope
  const [shelved, setShelved] = usePref('ks.reqs.shelved', false)
  const [closedPlans, setClosedPlans] = usePref('ks.reqs.closedPlans', false)
  // 新键：盘面上线后默认视图改为盘面；旧的「看板」偏好不再存在，一律当盘面
  const [rawView, setView] = usePref<View | 'board'>('ks.reqs.view2', 'pool')
  const view: View = rawView === 'board' ? 'pool' : rawView
  const [colorBy, setColorBy] = usePref<ColorBy>('ks.reqs.color', 'priority')
  const [active, setActive] = useState<string | null>(null) // 分布条上点中的一段
  const [search, setSearch] = useState('')
  const [phoneSearch, setPhoneSearch] = useState(false)
  const [statsOpen, setStatsOpen] = usePref('ks.reqs.stats', false)
  // 新建需求 / 计划的面板挂在全站一份（app/command.tsx），这里只打开网址参数（R-510）
  const openNewReq = useParamPage('new')[1]
  const openNewPlan = useParamPage('newplan')[1]
  const searchRef = useRef<HTMLInputElement>(null)
  const mobileShell = useMobileShell()
  const pool = usePool(sc.query)
  const phone = mobileShell.active || (width > 0 && width < PHONE)
  // 桌面 / 平板的盘面占满视口剩余高度，各区域内滚动；手机维持整页纵向滚动
  const fillH = useFillHeight(rootEl, view === 'pool' && !phone && width > 0)
  // 加载骨架按上次的版面画（R-211）：需求池和计数一起到齐前都算加载中，否则分布条、计数会在需求块出来后再插进来
  const loading = q.isPending || (view !== 'plans' && pool.isPending) || !width
  const [contentEl, setContentEl] = useState<HTMLDivElement | null>(null)
  const ghost = useGhost(`ks.skel.pool.${view}.${phone ? 'p' : 'd'}`, contentEl, !loading && !search)
  const newItem = () => (view === 'plans' ? openNewPlan() : openNewReq())

  // V / 命令面板切换视图（R-127）
  useKsEvent('ks:reqs-view', (v) => setView((v === 'next' ? nextView(view) : v) as View))

  // / 聚焦搜索
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== '/' || e.metaKey || e.ctrlKey || e.altKey) return
      const el = e.target as HTMLElement
      if (el.closest('input, textarea, [contenteditable=true], [role=menu], [role=dialog]')) return
      e.preventDefault()
      if (phone) setPhoneSearch(true)
      window.setTimeout(() => searchRef.current?.focus(), 0)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [phone])

  const raw = useMemo(() => q.data ?? [], [q.data])
  // 结果立刻到位（R-201）：撤销期里的需求按操作后的状态显示——进新列、计数跟着变；撤回或提交失败时回到原列（同一套换列动画，R-200）
  const pend = usePendingMap()
  const over = new Map<string, string>()
  for (const r of raw) {
    const s = shownStatus(r.status, pend.get(r.code))
    if (s !== r.status) over.set(r.code, s)
  }
  const overKey = [...over].join()
  const all = useMemo(() => (over.size ? raw.map((r) => (over.has(r.code) ? { ...r, status: over.get(r.code)! } : r)) : raw), [raw, overKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const shownMap = useMemo(() => new Map(all.map((r) => [r.code, r.status])), [all])
  const overMap = useMemo(() => over, [overKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const projList = useMemo(() => projects.data?.projects ?? [], [projects.data])
  const filtered = useMemo(() => {
    const k = search.trim().toLowerCase()
    return all.filter((r) => keep(r.project_id) && (!k || r.title.toLowerCase().includes(k) || r.code.toLowerCase().includes(k)))
  }, [all, keep, search])
  const projName = sc.scope.kind === 'all' ? undefined : sc.name || undefined

  // 着色：项目按名称排序、计划按编号排序后分色
  const projIds = useMemo(() => [...projList].sort((a, b) => a.name.localeCompare(b.name)).map((p) => p.id), [projList])
  const planCodes = useMemo(() => [...new Set(all.map((r) => r.plan_code).filter(Boolean) as string[])].sort((a, b) => Number(a.slice(2)) - Number(b.slice(2))), [all])
  const colorOf = useColorOf(colorBy, projIds, planCodes)
  const legend = useMemo(() => {
    if (colorBy === 'priority') return []
    const shown = filtered.filter((r) => r.status !== 'done' && r.status !== 'shelved')
    if (colorBy === 'project') {
      const ids = new Set(shown.map((r) => r.project_id).filter(Boolean))
      return projIds.filter((id) => ids.has(id)).map((id) => ({ key: id, label: projList.find((p) => p.id === id)?.name ?? id, color: catColor(projIds.indexOf(id)) }))
    }
    const codes = new Set(shown.map((r) => r.plan_code).filter(Boolean))
    const title = (c: string) => (plans.data ?? []).find((x) => x.code === c)?.title
    return [...planCodes.filter((c) => codes.has(c)).map((c) => ({ key: c, label: [c, title(c)].filter(Boolean).join(' '), color: catColor(planCodes.indexOf(c)) })), { key: '-', label: t.pool.noPlan, color: 'var(--line-strong)' }]
  }, [colorBy, filtered, projIds, projList, planCodes, plans.data])

  const drop = (code: string, status: string) => {
    const r = raw.find((x) => x.code === code)
    if (r && shownMap.get(code) !== status) void setStatus(r, status)
  }
  const coarse = useMedia('(pointer: coarse)')
  const touchDragEnabled = coarse && !phone && !mobileShell.active
  const touch = useTouchDrag(drop, touchDragEnabled)
  const td = touchDragEnabled ? touch : null

  // 手机上的状态：按空间记住上次选中项（切到其他底部入口再回来不丢失），未选过时停在数量最多的未完成状态
  const scopeId = scopeKey(sc.scope)
  const statusStateKey = `${scopeId}::reqs::status`
  const phoneStatuses = useMemo(() => [...openStatuses, 'done', ...(shelved ? ['shelved'] : [])], [shelved])
  const [mStatus, setMStatusRaw] = useState<string | null>(() => loadPageState(statusStateKey) ?? null)
  useEffect(() => {
    setMStatusRaw(loadPageState(statusStateKey) ?? null)
  }, [statusStateKey])
  const setMStatus = (s: string) => {
    setMStatusRaw(s)
    savePageState(statusStateKey, s)
  }
  const autoStatus = useMemo(() => [...openStatuses].sort((a, b) => filtered.filter((r) => r.status === b).length - filtered.filter((r) => r.status === a).length)[0], [filtered])
  const phoneStatus = mStatus && phoneStatuses.includes(mStatus) ? mStatus : autoStatus

  // 计划视图的副标题说计划（R-131）：几个在推进、几个等你批准
  const planSummary = useMemo(() => {
    const list = (plans.data ?? []).filter((x) => keep(x.project_id))
    return t.plan.countLine(list.filter((x) => x.status === 'active').length, list.filter(needsApproval).length)
  }, [plans.data, keep])

  const since = useMemo(() => new Map((pool.data?.items ?? []).map((x) => [x.code, x])), [pool.data])
  const showAll = (status: string) => {
    setActive(status)
    setView('list')
  }
  const confirmEach = () => {
    const first = filtered.filter((r) => r.status === 'draft').sort(sortDrafts)[0]
    if (first) openQueue(first.code, project)
  }
  const pickSeg = (s: string | null) => {
    if (phone) {
      if (s) setMStatus(s)
      return
    }
    setActive(s)
  }
  // 列表视图：只看点中的一段；没点时看未关闭的（包含搁置时再加搁置）
  const listItems = filtered.filter((r) => (active ? r.status === active : r.status !== 'done' && (shelved || r.status !== 'shelved')))

  const colors: ColorBy[] = ['priority', 'project', 'plan']
  const colorItems: MenuItem[] = colors.map((c) => ({ label: t.pool.color[c], checked: colorBy === c, onSelect: () => setColorBy(c) }))
  const viewOptions: { value: View; label: React.ReactNode; text: string }[] = [
    { value: 'pool', text: t.pool.view, label: <ViewLabel icon={<LayoutGrid className="size-4" />} text={t.pool.view} /> },
    { value: 'list', text: t.reqs.viewList, label: <ViewLabel icon={<List className="size-4" />} text={t.reqs.viewList} /> },
    // 图标旁直接写字（R-131）
    { value: 'plans', text: t.plan.view, label: <ViewLabel icon={<PlanGlyph className="size-4 text-current" />} text={t.plan.view} /> },
  ]
  const searchBox = (
    <div className="relative w-full sm:w-60">
      <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-fg-3" />
      <Input ref={searchRef} value={search} onChange={(e) => setSearch(e.target.value)} placeholder={t.reqs.search} aria-label={t.reqs.search} className="pr-8 pl-9" onKeyDown={(e) => e.key === 'Escape' && (e.target as HTMLInputElement).blur()} />
      {!search && !coarse && (
        <kbd className="absolute top-1/2 right-2.5 -translate-y-1/2 rounded border border-line px-1.5 font-mono text-[11px] text-fg-3">/</kbd>
      )}
      {search && (
        <button aria-label={t.common.close} onClick={() => setSearch('')} className="absolute top-1/2 right-2 -translate-y-1/2 rounded p-0.5 text-fg-3 hover:text-fg">
          <X className="size-3.5" />
        </button>
      )}
    </div>
  )
  const subtitle = q.isPending ? '\u00a0' : view === 'plans' ? planSummary : projName ? t.pool.subtitleProject(projName) : t.pool.subtitle
  // 分布条的计数同样按操作后的状态（同一信息只在一处表达，列头和分布条不能对不上）
  const p0 = pool.data
  const p = useMemo(() => {
    if (!p0 || !overMap.size) return p0
    const counts = { ...p0.counts }
    for (const r of raw) {
      const to = overMap.get(r.code)
      if (!to || !keep(r.project_id)) continue
      counts[r.status] = Math.max(0, (counts[r.status] ?? 0) - 1)
      counts[to] = (counts[to] ?? 0) + 1
    }
    return { ...p0, counts }
  }, [p0, overMap, raw, keep])

  return (
    <div
      ref={(el) => {
        measure(el)
        setRootEl(el)
      }}
      className={fillH ? 'flex flex-col' : undefined}
      style={fillH ? { height: fillH } : undefined}
    >
      {phone ? (
        <div className="mb-3">
          {/* 手机（R-510）：文楷标题 + 一行摘要，下面一条比例条；点摘要或比例条展开统计卡与图例（D-7548） */}
          <div className="flex min-w-0 items-center gap-1">
            <h1 className="shrink-0 font-display text-h-page text-fg">{view === 'plans' ? t.plan.view : t.pool.title}</h1>
            {view !== 'plans' && p && !statsOpen && (
              <button onClick={() => setStatsOpen(true)} className="ml-2 min-w-0 truncate pt-1.5 text-meta text-fg-3 tabular">
                {t.pool.phoneSum(p.flowing, p.new_yesterday, p.done_yesterday)}
              </button>
            )}
            <span className="flex-1" />
            <Button variant="primary" size="sm" icon={<Plus className="size-4" />} onClick={newItem} className="mr-0.5 h-9 shrink-0">
              {view === 'plans' ? t.plan.new : t.reqs.new}
            </Button>
            <Button variant="ghost" size="icon" className="tap shrink-0" aria-label={t.reqs.search} onClick={() => setPhoneSearch(!phoneSearch)}>
              <Search className="size-[18px]" />
            </Button>
            <Menu
              trigger={
                <Button variant="ghost" size="icon" className="tap shrink-0" aria-label={t.common.more}>
                  <MoreHorizontal className="size-[18px]" />
                </Button>
              }
              items={[
                ...viewOptions.map((o) => ({ label: o.text, checked: view === o.value, onSelect: () => setView(o.value) })),
                { type: 'separator' as const },
                ...(view === 'pool' ? [{ type: 'sub' as const, label: t.pool.colorShort(t.pool.color[colorBy]), items: colorItems }] : []),
                view === 'plans'
                  ? { label: t.pool.closedPlans, checked: closedPlans, onSelect: () => setClosedPlans(!closedPlans) }
                  : { label: t.pool.shelved, checked: shelved, onSelect: () => setShelved(!shelved) },
              ]}
            />
          </div>
          {phoneSearch && <div className="mt-3">{searchBox}</div>}
        </div>
      ) : (
        <>
          <PageHeader
            title={view === 'plans' ? t.plan.view : t.pool.title}
            subtitle={subtitle}
            actions={
              <Button variant="primary" icon={<Plus className="size-4" />} onClick={newItem}>
                {view === 'plans' ? t.plan.new : t.reqs.new}
              </Button>
            }
          />
          <div className="mb-4 flex flex-wrap items-center gap-2">
            {searchBox}
            <Segmented size="sm" value={view} onChange={setView} options={viewOptions.map(({ value, label }) => ({ value, label }))} />
            {view === 'pool' && (
              <span className="flex items-center gap-1.5">
                <span className="pl-1 text-[13px] text-fg-3">{t.pool.colorBy}</span>
                <Segmented size="sm" value={colorBy} onChange={setColorBy} options={colors.map((c) => ({ value: c, label: <span className="text-[13px]">{t.pool.color[c]}</span> }))} />
              </span>
            )}
            <label className="ml-auto flex items-center gap-2 text-sm whitespace-nowrap text-fg-2">
              {view === 'plans' ? (
                <>
                  <Switch checked={closedPlans} onChange={setClosedPlans} />
                  {t.pool.closedPlans}
                </>
              ) : (
                <>
                  <Switch checked={shelved} onChange={setShelved} />
                  {t.pool.shelved}
                </>
              )}
            </label>
          </div>
        </>
      )}

      {q.isError ? (
        <ErrorState error={q.error} onRetry={() => q.refetch()} />
      ) : loading ? (
        ghost ? <GhostSkeleton ghost={ghost} /> : <CardSkeleton rows={2} />
      ) : view === 'plans' ? (
        <PlansView project={project || undefined} showClosed={closedPlans} onNew={() => openNewPlan()} />
      ) : !all.length ? (
        <Card>
          <Empty
            icon={<ListPlus />}
            title={t.reqs.emptyAll}
            action={
              <Button variant="primary" icon={<Plus className="size-4" />} onClick={() => openNewReq()}>
                {t.reqs.new}
              </Button>
            }
          >
            {t.reqs.emptyAllSub}
          </Empty>
        </Card>
      ) : (
        <div ref={setContentEl} className={fillH ? 'flex min-h-0 flex-1 flex-col' : undefined}>
          {p && phone && (
            <div data-skel-kids className="mb-1">
              <button aria-expanded={statsOpen} aria-label={t.pool.statsToggle} onClick={() => setStatsOpen(!statsOpen)} className="flex h-6 w-full items-center gap-2">
                <PhoneBar counts={p.counts} statuses={allStatuses} />
                <ChevronDown className={cx('size-4 shrink-0 text-fg-3 transition-transform duration-(--dur-2)', statsOpen && 'rotate-180')} />
              </button>
              <Collapse show={statsOpen}>
                <div className="space-y-3 pt-2 pb-2">
                  <MetricCards p={p} />
                  {view === 'pool' && <Legend items={legend} />}
                </div>
              </Collapse>
            </div>
          )}
          {p && !phone && (
            <div data-skel-kids className="mb-5 space-y-3">
              <DistBar counts={p.counts} statuses={allStatuses} active={active} onPick={pickSeg} />
              <Metrics p={p} />
              {active && (
                <div className="flex items-center gap-2 text-[13px] text-fg-2">
                  <ReqGlyph status={active} />
                  {t.pool.filtered(t.reqStatus[active])}
                  <button onClick={() => setActive(null)} className="text-accent hover:underline">
                    {t.pool.clearFilter}
                  </button>
                </div>
              )}
              {view === 'pool' && <Legend items={legend} />}
            </div>
          )}
          {view === 'list' ? (
            <ListView items={listItems} projects={projList} mobile={phone} />
          ) : (
            p && (
              <PoolProvider value={{ colorOf, since, td, phone, drop, colorBy }}>
                <Flights shown={shownMap} over={overMap}>
                {phone ? (
                  <PhoneBoard items={filtered} statuses={phoneStatuses} status={phoneStatus} setStatus={setMStatus} pool={p} scopeId={scopeId} searchKey={search.trim().toLowerCase()} />
                ) : (
                  <div className={fillH ? 'min-h-[260px] flex-1' : undefined}>
                  <Board width={width} pool={p} items={filtered} shelved={shelved} active={active} onAll={showAll} onConfirmEach={confirmEach} />
                  </div>
                )}
                </Flights>
              </PoolProvider>
            )
          )}
        </div>
      )}

      {td?.layer}
    </div>
  )
}
