import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import { motion } from 'motion/react'
import { ChevronRight, History, MonitorSmartphone, Moon, Plus, Search } from 'lucide-react'
import type { Session } from '../api/client'
import { useConnected, useProjects, useSettings } from '../api/queries'
import { t } from '../i18n'
import { cx, loadPref, relTime, savePref, useNow, usePref } from '../lib/util'
import { Button, Card, Empty, ErrorState, Input, Kbd, Skeleton, Tip } from '../ui/base'
import { ShapeSkeleton, useShape, type Shape } from '../ui/shape'
import { isSessionEnded } from '../ui/marks'
import { ProjGlyph } from '../ui/refmark'
import { useWorkbench } from '../app/inbox'
import { RecapPanel } from '../app/Recap'
import { sessionNow, sessionTitle } from '../app/SessionCard'
import { SessionRow } from '../app/thread'
import { AskItem, askLine, useAsks, useOpenAsk, useStaying, type Ask } from '../app/asks'
import { BriefStrip } from '../app/brief'
import { PlanChips, PlansRail, RecentRail, TeamRail } from '../app/desk'
import { TodaySummary } from '../app/today'
import { NeedDevs } from '../app/team'
import { ProgressRail } from '../app/progress'
import { EndedLane, lampColor, Lane, LaneAxis, laneTone, setLaneZoom, setOffline, workReq, youLine, ZoomSwitch, type LaneMode, type Tone } from '../app/lanes'
import { ensureZoom, laneStore, prefetchLanes, useLaneHolds, useLanePrices, useLaneSnap } from '../app/laneFeed'
import { coarse, makeAxis, ZOOMS, type SessionMeta, type Zoom } from '../lib/lanedata'
import { serverNow, usePlans, useRequirements } from '../api/queries'
import { useFillHeight } from '../app/pool'
import { OrphanProcs } from '../app/orphans'
import { Collapse, Item, List, useSettled } from '../ui/motion'
import { SpotLinks, useSpotlight, type SpotTarget } from '../app/spotlight'
import { useScope } from '../app/scope'
import { useCommand } from '../app/command'
import { useOpenSessionDetail, useOpenThread, useParamPage, useThreadHref } from '../app/nav'
import { formatSessionPreview, readWorkbenchReturnState, saveWorkbenchReturnState } from '../lib/workspace'
import { RoleBadge } from '../ui/marks'
import { GroupCard, GroupHead, groupDivide, SegTabs } from '../ui/group'
import { scopeKey, scopedPath } from '../lib/scope'
import { useMobileShell } from '../mobile/shell/MobileContext'
import { useScrollAnchor } from '../mobile/scroll/useScrollAnchor'

// 工作台（R-170，D-228 原型；R-170 返工按真实运行截图改）：一屏驾驶舱，整页不滚动，各栏在区域内滚动。
//   左「待处理」：只放固定高度的条目（R-177），点开右侧的审批抽屉处理；没有待办时放概况，下方接「常驻身份」（R-506），栏宽不变（R-211）。
//   原项目页的内容（R-510）：「需要开发」接在「待处理」最上面，「全部停下…」在单项目范围的顶栏，下线的主调度 / 主助理接任命令在「常驻身份」里。
//   中「会话」泳道（app/lanes.tsx）：按内容给高度、不拉伸，下面接着最近结束的会话；多个项目同时有活跃会话时按项目分组；
//   右「风向」：需求进展（R-482，按项目数流转中的需求）、进行中的计划、最近动态（一条竖线）。
// 按容器宽度排版（R-133）；不做等比放大，字号与留白和其它页面同一比例；超宽屏多出来的宽度按内容分给各列。
// 宽 ≥ 1180 三栏；960～1180 三栏但右栏窄；640～960 右栏收成顶部计划胶囊、需求进展接在「待处理」下面；更窄（手机）分「要你处理 / 在跑 / 风向」页签，整页纵向滚动。
// 三栏宽度只由容器宽度决定，不随内容变（R-211）；加载时各栏按上次的样子画骨架（ui/shape.tsx），加载完不跳。

const match = (s: Session | undefined, k: string) =>
  !k ||
  (!!s &&
    [sessionTitle(s), s.name, s.first_prompt, s.project_name, s.branch, s.cwd, s.last_prompt, s.summary, s.device_name, s.model].some((v) =>
      v?.toLowerCase().includes(k),
    ))

// 分组键是项目 ID 时才有项目页（没有识别出项目的会话按目录分组）
// 项目页去掉后（R-510），分组标题点进该项目的范围
const projectHref = (key: string) => (key && !key.startsWith('cwd:') && key !== 'none' ? scopedPath({ kind: 'project', id: key }) : undefined)

// ---------- 数据 ----------

type LaneRow = { s: Session; pk: string; name: string; tone: Tone; you?: string; pend?: Ask[] }
type Group = { pk: string; name: string; rows: LaneRow[]; done: SessionMeta[] }

const toneRank: Record<Tone, number> = { you: 0, run: 1, bg: 2, park: 3, idle: 4, sub: 9 }
const endedTTL = 24 * 3600e3 // 泳道下面自动列出这么久之内结束的会话
const endedMax = 6
const endedLaneMax = 6 // 长档位里每组最多画几条已结束的泳道（R-205）

// activeEnded：近 1 天 / 1 周档里这段时间干过活的会话（键，逗号分隔），其中不在跑的画成「已结束」泳道（R-205）
function activeEnded(zoom: Zoom) {
  if (!coarse(zoom)) return ''
  const ax = makeAxis(zoom, 720, serverNow())
  const out: string[] = []
  for (const m of laneStore.sessions.values()) if (!m.background && laneStore.active(m.k, ax)) out.push(m.k)
  return out.sort().join(',')
}

const matchMeta = (m: SessionMeta, k: string) => !k || [m.title, m.project_name, m.cwd].some((v) => v?.toLowerCase().includes(k))

function useDesk(wb: ReturnType<typeof useWorkbench>, asks: Ask[], k: string, now: number, doneSig: string) {
  const minute = Math.floor(now / 60000)
  return useMemo(() => {
    const lanes: LaneRow[] = []
    const ended: Session[] = []
    // 每个会话在「要你处理」里的条目（已按先后排好）：泳道「等你」那一行写第一条明确记录本身（R-239）
    const mine = new Map<string, Ask[]>()
    for (const a of asks) if (a.s && a.counted) mine.set(a.s.key, [...(mine.get(a.s.key) ?? []), a])
    const youOf = (k: string) => {
      const list = mine.get(k)
      return list?.length ? askLine(list[0]) + (list.length > 1 ? t.desk.lane.more(list.length - 1) : '') : undefined
    }
    const seen = new Set<string>()
    const place = (s: Session, pk: string, name: string) => {
      if (seen.has(s.key) || !match(s, k)) return
      seen.add(s.key)
      if (isSessionEnded(s)) ended.push(s)
      else lanes.push({ s, pk, name, tone: laneTone(s), you: youOf(s.key), pend: mine.get(s.key) })
    }
    for (const g of wb.projects) {
      for (const th of g.threads) if (th.s) place(th.s, g.key, g.name)
      for (const s of g.active) place(s, g.key, g.name)
      for (const s of g.ended) place(s, g.key, g.name)
    }
    // 泳道按状态排：等你 → 在跑 → 后台 → 待命 → 空闲；同状态有「待处理」事项的在前（R-480），再 PM 在前，再按最近活跃
    lanes.sort(
      (a, b) =>
        toneRank[a.tone] - toneRank[b.tone] ||
        Number(!!b.pend?.length) - Number(!!a.pend?.length) ||
        Number(b.s.role === 'pm') - Number(a.s.role === 'pm') ||
        b.s.last_active_at.localeCompare(a.s.last_active_at),
    )
    // 多个项目同时有活跃会话时按项目分组（顾问意见）：组按最急的泳道排，组内仍按状态排
    const groups = new Map<string, Group>()
    for (const r of lanes) {
      let g = groups.get(r.pk)
      if (!g) groups.set(r.pk, (g = { pk: r.pk, name: r.name, rows: [], done: [] }))
      if (!g.name && r.name) g.name = r.name
      g.rows.push(r)
    }
    // 长档位：这段时间干过活、已不在跑的会话也画成泳道，排在组里活跃泳道后面，每组最多 6 条；其余照旧在下面的「最近结束」里
    const shown = new Set<string>()
    const live = new Set(lanes.map((r) => r.s.key))
    const metas = doneSig
      .split(',')
      .map((x) => laneStore.sessions.get(x))
      .filter((m): m is SessionMeta => !!m && !live.has(m.k) && matchMeta(m, k))
      .sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))
    for (const m of metas) {
      const pk = m.project_id || 'none'
      let g = groups.get(pk)
      if (!g) groups.set(pk, (g = { pk, name: m.project_name, rows: [], done: [] }))
      if (g.done.length >= endedLaneMax) continue
      g.done.push(m)
      shown.add(m.k)
    }
    const rest = ended.filter((s) => !shown.has(s.key)).sort((a, b) => b.last_active_at.localeCompare(a.last_active_at))
    const cut = minute * 60000 - endedTTL
    const recent = rest.filter((s) => Date.parse(s.last_active_at) > cut).slice(0, endedMax)
    return { lanes, ended: rest, recent, older: rest.length - recent.length, groups: [...groups.values()], doneLanes: shown.size }
  }, [wb.projects, asks, k, minute, doneSig])
}

// ---------- 宽度与缩放 ----------

function useBox() {
  const [el, setEl] = useState<HTMLDivElement | null>(null)
  const [w, setW] = useState(0)
  useEffect(() => {
    if (!el) return
    const ro = new ResizeObserver(([e]) => setW(e.contentRect.width))
    ro.observe(el)
    return () => ro.disconnect()
  }, [el])
  return [el, setEl, w] as const
}

// ---------- 版面 ----------

// 宽版泳道三列的上限（标题 19rem + 时间线 34rem + 动作 44rem）加上滚动区的内边距，见 app/lanes.tsx 的 cols.full
const laneMax = (19 + 34 + 44) * 16 + 12

function PaneHead({ title, n, children }: { title: string; n?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <header data-skel-skip className="flex h-8 min-w-0 shrink-0 items-center gap-2 px-0.5">
      {title && <h2 className="shrink-0 font-display text-[16px] font-bold tracking-wide text-fg">{title}</h2>}
      {n !== undefined && n !== null && <span className="min-w-0 truncate text-[12.5px] text-fg-3 tabular">{n}</span>}
      {children}
    </header>
  )
}

// NoRun：没有会话在跑时，泳道区顶部一句话（最后一次动作在什么时候）；完全没有会话时是整块空状态。
function NoRun({ sessions, now, full }: { sessions: Session[]; now: number; full?: boolean }) {
  const last = sessions.reduce((m, s) => (s.last_tool_at && s.last_tool_at > m ? s.last_tool_at : m), '')
  if (full)
    return (
      <div className="flex shrink-0 flex-col items-center gap-2 rounded-[14px] px-6 py-10 text-center ring-1 ring-line ring-inset">
        <span className="flex size-11 items-center justify-center rounded-2xl bg-sunken text-fg-3">
          <Moon className="size-5" />
        </span>
        <div className="font-display text-[17px] font-bold text-fg-2">{t.desk.noRun}</div>
        <p className="max-w-md text-[13px] leading-relaxed text-fg-3">
          {last ? `${t.desk.noRunSub(relTime(last, now))}。` : ''}
          {t.desk.noRunHint}
        </p>
      </div>
    )
  return (
    <div className="flex shrink-0 items-center gap-2 px-1 text-[12.5px] text-fg-3">
      <Moon className="size-3.5 shrink-0" />
      <span className="font-medium text-fg-2">{t.desk.noRun}</span>
      <span className="truncate">{t.desk.noRunSub(last ? relTime(last, now) : '')}</span>
    </div>
  )
}

// Held：加载中先占住上次那段文字的宽度（只画微光条，不显示旧数字），加载完换成真实文字，旁边的东西不跳。
function Held({ k, text, loading }: { k: string; text: string; loading: boolean }) {
  const [last] = useState(() => loadPref(k, text))
  useEffect(() => {
    if (!loading) savePref(k, text)
  }, [k, text, loading])
  if (!loading) return <>{text}</>
  return (
    <span aria-hidden className="relative inline-block align-middle">
      <span className="invisible">{last || text}</span>
      <Skeleton className="absolute inset-x-0 top-1/2 h-3 -translate-y-1/2" />
    </span>
  )
}

// 没记过形状时的默认骨架：两条待办；时间轴 + 一条在跑 + 一条待命；需求进展 + 计划 + 最近动态
const askFallback: Shape = [
  { h: 86, card: true },
  { h: 86, card: true },
]
const laneFallback: Shape = [{ h: 20 }, { h: 110, card: true }, { h: 74, card: true }]
const sideFallback: Shape = [{ h: 150, card: true }, { h: 92, card: true }, { h: 0, card: true, fill: true }]

// RunPreview：手机「待处理」页签下的「运行中」分组卡（R-510，workbench.png）：在跑和等你的会话各一行，固定 60px；
// 件数只写在分段控件上（原则 5），这里不再重复；「全部」进「运行中」页签看完整泳道。
const runPreviewMax = 4
function RunPreview({ rows, now, onAll }: { rows: LaneRow[]; now: number; onAll: () => void }) {
  const openThread = useOpenThread()
  const openDetail = useOpenSessionDetail()
  const makeHref = useThreadHref()
  const list = rows.filter((r) => r.tone === 'you' || r.tone === 'run' || r.tone === 'bg').slice(0, runPreviewMax)
  if (!list.length) return null
  return (
    <section>
      <GroupHead
        right={
          <button onClick={onAll} className="tap flex shrink-0 items-center text-meta text-accent">
            {t.desk.runAll}
            <ChevronRight className="size-4" />
          </button>
        }
      >
        {t.desk.tabRun}
      </GroupHead>
      <GroupCard className="mt-1.5" inset={44}>
        {list.map(({ s, tone, you }) => {
          const req = workReq(s)
          const line =
            tone === 'you'
              ? youLine(s, you)
              : sessionNow(s) || req?.title || formatSessionPreview(s.summary || s.last_prompt) || sessionTitle(s)
          const href = makeHref(s.key, { projectId: s.project_id })
          return (
            <div key={s.key} data-anchor-id={`run:${s.key}`} className="relative flex h-[60px] w-full min-w-0 items-center bg-surface">
              <Link
                to={href}
                onClick={(e) => {
                  if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return
                  e.preventDefault()
                  openThread(s.key, { projectId: s.project_id })
                }}
                className="press flex h-full min-w-0 flex-1 items-center gap-3 pr-2 pl-3.5 text-left active:scale-100"
              >
                <i className="desk-lamp mx-1 shrink-0" style={{ ['--lamp' as string]: lampColor[tone] }} />
                <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className={cx('truncate text-[15px] leading-5', tone === 'you' ? 'text-reply' : 'text-fg')}>{line}</span>
                  <span className="flex min-w-0 items-center gap-1.5 text-meta leading-5 text-fg-3">
                    <RoleBadge s={s} />
                    <span className="min-w-0 truncate">{sessionTitle(s)}</span>
                    {req && <span className="shrink-0 font-mono text-[12px]">{`${t.common.sep.trimStart()}${req.code}`}</span>}
                  </span>
                </span>
                <span className="shrink-0 text-meta text-fg-3 tabular">{relTime(s.state_since || s.last_active_at, now)}</span>
              </Link>
              <button
                type="button"
                aria-label={t.menu.openSession}
                onClick={() => openDetail(s.key)}
                className="flex size-11 shrink-0 items-center justify-center text-fg-3 hover:text-fg"
              >
                <ChevronRight className="size-4" />
              </button>
            </div>
          )
        })}
      </GroupCard>
    </section>
  )
}

type Tab = 'ask' | 'run' | 'side'

export default function WorkbenchPage() {
  const now = useNow()
  const sc = useScope()
  const { openNewSession } = useCommand()
  const wb = useWorkbench(sc.scope.kind === 'all' ? undefined : sc.inScope) // 按范围过滤（R-510）
  const settings = useSettings()
  const connected = useConnected()
  const asks = useStaying(useAsks(wb)) // 撤销期一结束就在本地离开（R-230）
  const todo = asks.filter((a) => a.counted)
  const openAsk = useOpenAsk()
  const [params] = useSearchParams()
  const openKey = params.get('a')
  const openSession = params.get('s')
  const savedWb = useMemo(() => readWorkbenchReturnState(sc.scope), [sc.scope])
  const [showOlder, setShowOlder] = usePref('ks.home.ended', savedWb?.showOlder ?? false)
  const [tab, setTab] = usePref<Tab>('ks.home.tab', (savedWb?.tab as Tab) || 'ask')
  const [q, setQ] = useState(() => savedWb?.q ?? '')
  // 回顾面板接进网址（?recap=，R-510）：手机上是全屏页，浏览器返回键能关
  const [recapP, openRecap, closeRecap] = useParamPage('recap')
  const recap = !!recapP
  const k = q.trim().toLowerCase()
  const recapOn = !!settings.data?.ai?.recap
  const [zoomPref, setZoom] = usePref<Zoom>('ks.home.zoom', 'h1')
  const zoom: Zoom = ZOOMS.includes(zoomPref) ? zoomPref : 'h1'
  const doneSig = useLaneSnap(() => activeEnded(zoom))
  useLanePrices() // 设置里填全了的模型价格（R-206，选填）
  useLaneHolds() // 设置里手填的缓存保留时长（R-207，选填）
  const desk = useDesk(wb, asks, k, now, doneSig)
  const search = useRef<HTMLInputElement>(null)
  const [el, setEl, w] = useBox()
  const mobileShell = useMobileShell()
  const phone = mobileShell.active || (w > 0 && w < 640)
  const wbScopeId = scopeKey(sc.scope)
  const { saveNow: saveWbAnchor } = useScrollAnchor(mobileShell.contentEl, `${wbScopeId}::wb::${tab}`, {
    enabled: mobileShell.active && mobileShell.layers.length === 0,
    claimOwner: true,
    resetOnMissing: true,
    readySignal: tab === 'ask' ? todo.length : tab === 'run' ? desk.lanes.length : 0,
  })
  const switchWbTab = (next: Tab) => {
    if (next === tab) return
    saveWbAnchor()
    setTab(next)
  }
  const fillH = useFillHeight(el, !phone && w > 0)
  const W = w
  const rail = W >= 960
  const roomy = W >= 1800
  const plansQ = usePlans()
  // 泳道的子任务、时间线来自另一份数据（laneFeed），第一次到齐前泳道区也算加载中，否则泳道会在加载完后再长高
  const [laneReady, setLaneReady] = useState(false)
  const laneLoading = wb.loading || !laneReady
  const reqsQ = useRequirements()
  const projectsQ = useProjects()
  const sideLoading = wb.loading || plansQ.isPending || reqsQ.isPending

  // 左右栏宽度（rem 按 16px 算），中栏拿剩下的；泳道版式按中栏宽度定。
  // 只看容器宽度，不看「要你处理」有没有内容（R-211：处理完只剩「一切正常」时栏宽不变）
  let leftW = (roomy ? 26 : W >= 1180 ? 23 : rail ? 20 : 19) * 16
  let rightW = rail ? (roomy ? 23 : W >= 1180 ? 21 : 16.5) * 16 : 0
  const gaps = roomy ? 40 : W >= 1180 ? 32 : 28
  // 超宽屏（带鱼屏）：中栏比泳道三列的上限还宽时封顶（R-187），不让动作列拉出大片空白；多出来的宽度按 6:4 先分给
  // 「要你处理」（最多 48rem）和「风向」（最多 36rem），一边到顶就给另一边，两边都到顶后剩下的才还给中栏。1920 及以下不触发。
  if (rail) {
    const extra = W - leftW - rightW - gaps - laneMax
    if (extra > 0) {
      const lCap = 48 * 16
      const rCap = 36 * 16
      let l = Math.min(lCap - leftW, extra * 0.6)
      let r = Math.min(rCap - rightW, extra - l)
      l = Math.min(lCap - leftW, extra - r)
      leftW += l
      rightW += r
    }
  }
  const centerW = W - leftW - rightW - gaps
  const mode: LaneMode = phone ? 'phone' : centerW >= 720 ? 'full' : centerW >= 440 ? 'mid' : 'narrow'

  // 断线：时间线停在最后一帧并变灰
  useEffect(() => setOffline(!connected), [connected])

  // 分度值（R-205）：所有泳道一起切；先补这一档要的数据，空闲时把其它档预取好，之后换档不再等网络
  useEffect(() => {
    setLaneZoom(zoom)
    void ensureZoom(zoom)
      .catch(() => {})
      .then(() => {
        setLaneReady(true)
        prefetchLanes()
      })
  }, [zoom])
  // 泳道数据迟迟不来（断线等）时不一直挂骨架
  useEffect(() => {
    const id = window.setTimeout(() => setLaneReady(true), 4000)
    return () => window.clearTimeout(id)
  }, [])
  const pickZoom = (z: Zoom) => {
    performance.mark('lane-zoom')
    setZoom(z)
    // 换档到画完的耗时（R-205 验收：近 1 周档 < 200ms），可在性能面板 / 自动化里读 lane-zoom 这条测量
    requestAnimationFrame(() => requestAnimationFrame(() => performance.measure('lane-zoom', 'lane-zoom')))
  }

  // 「/」聚焦搜索
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement
      if (e.key !== '/' || e.metaKey || e.ctrlKey || el.closest('input, textarea, [contenteditable="true"]')) return
      e.preventDefault()
      if (phone) setTab('run')
      window.setTimeout(() => search.current?.focus(), 0)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [phone, setTab])

  // 首次加载（骨架换成内容）这段时间里的出现不算进场，不播动画；之后各栏的增、删、换位置才用弹簧过渡（R-216）
  const still = !useSettled(!wb.loading && laneReady)

  // 事项连线（R-506）：悬停 / Tab 聚焦卡片或泳道时，在关联卡片与泳道间画细线，其余不淡出；触屏点开抽屉期间保持
  const pinnedSpot = useMemo<SpotTarget | null>(() => {
    if (openKey) {
      const s = asks.find((a) => a.key === openKey)?.s?.key
      return s ? { session: s, ask: openKey } : null
    }
    return openSession ? { session: openSession } : null
  }, [openKey, openSession, asks])
  const { spot, handlers: spotHandlers } = useSpotlight(pinnedSpot)

  // 各栏的骨架按上次加载完的样子画（R-211）；搜索过滤时的样子不记
  const lay = phone ? 'p' : mode
  const [gridBox, setGridBox] = useState<HTMLDivElement | null>(null)
  const [askBox, setAskBox] = useState<HTMLDivElement | null>(null)
  const [laneBox, setLaneBox] = useState<HTMLDivElement | null>(null)
  const [sideBox, setSideBox] = useState<HTMLElement | null>(null)
  const wbRestoredRef = useRef<string | null>(null)

  // 工作台返回状态保存与按稳定 ID 恢复（R-905 §1 / A）：
  // 离开工作台前持续记录筛选、时间窗、展开态与首个可见泳道的锚点像素偏移，返回异步加载后自动恢复。
  useEffect(() => {
    const capture = () => {
      let anchorKey: string | undefined
      let anchorOffset: number | undefined
      const scrollTop = laneBox?.scrollTop ?? 0
      if (laneBox) {
        const er = laneBox.getBoundingClientRect()
        const nodes = laneBox.querySelectorAll<HTMLElement>('[data-lane]')
        for (const node of nodes) {
          const r = node.getBoundingClientRect()
          if (r.bottom >= er.top + 4) {
            anchorKey = node.dataset.lane
            anchorOffset = Math.round(r.top - er.top)
            break
          }
        }
      }
      saveWorkbenchReturnState(sc.scope, {
        q,
        zoom,
        showOlder,
        tab,
        scrollTop,
        anchorKey,
        anchorOffset,
        savedAt: Date.now(),
      })
    }
    capture()
    if (!laneBox) return
    let timer: number | null = null
    const onScroll = () => {
      if (timer !== null) window.clearTimeout(timer)
      timer = window.setTimeout(capture, 80)
    }
    laneBox.addEventListener('scroll', onScroll, { passive: true })
    return () => {
      laneBox.removeEventListener('scroll', onScroll)
      if (timer !== null) window.clearTimeout(timer)
      capture()
    }
  }, [sc.scope, q, zoom, showOlder, tab, laneBox])

  useEffect(() => {
    const sk = scopeKey(sc.scope)
    if (laneLoading || !laneBox || phone || wbRestoredRef.current === sk) return
    wbRestoredRef.current = sk
    const saved = readWorkbenchReturnState(sc.scope)
    if (!saved) return
    if (saved.anchorKey) {
      const node = laneBox.querySelector<HTMLElement>(`[data-lane="${CSS.escape(saved.anchorKey)}"]`)
      if (node && typeof saved.anchorOffset === 'number') {
        const er = laneBox.getBoundingClientRect()
        const nr = node.getBoundingClientRect()
        laneBox.scrollTop = Math.max(0, laneBox.scrollTop + (nr.top - er.top) - saved.anchorOffset)
        return
      }
    }
    if (saved.scrollTop > 0) {
      laneBox.scrollTop = saved.scrollTop
    }
  }, [sc.scope, laneLoading, laneBox, phone])
  const askShape = useShape(`ks.skel.ask.${phone ? 'p' : 'd'}`, askBox, !wb.loading && W > 0, askFallback)
  const laneShape = useShape(`ks.skel.lane.${lay}`, laneBox, !laneLoading && W > 0, laneFallback, !k)
  const sideShape = useShape('ks.skel.side', sideBox, !sideLoading && W > 0 && !phone, sideFallback)
  const recapLast = loadPref('ks.skel.recap', false)
  useEffect(() => {
    if (settings.data) savePref('ks.skel.recap', recapOn)
  }, [settings.data, recapOn])
  const showRecap = settings.data ? recapOn : recapLast

  if (wb.error) return <ErrorState error={wb.error} onRetry={wb.refetch} />

  const run = desk.lanes.filter((x) => x.tone === 'run' || x.tone === 'bg').length
  const park = desk.lanes.filter((x) => x.tone === 'park').length
  const quiet = desk.lanes.filter((x) => x.tone === 'idle').length
  const multi = desk.groups.length > 1
  const multiAsk = new Set(asks.map((a) => a.projectId)).size > 1
  // 需要开发（原项目页，R-510 搬来）：范围内你批准了开启开发会话、还没上线够数的项目，接在「待处理」最上面
  const needDevs = (projectsQ.data?.projects ?? []).filter((p) => p.need_devs > 0 && sc.inScope(p.id))

  // ---- 左：要你处理 ----
  const askPane = (
    <section className="flex min-h-0 min-w-0 flex-col gap-2.5">
      {!phone && (
        <PaneHead title={t.desk.paneAsk} n={wb.loading || asks.length ? <Held k="ks.skel.askN" text={String(todo.length)} loading={wb.loading} /> : undefined} />
      )}
      <motion.div layoutScroll={!phone} ref={setAskBox} className={cx('desk-scroll flex min-h-0 flex-col', phone ? 'gap-4' : 'flex-1 gap-2 overflow-y-auto overscroll-contain p-0.5 pr-1.5')}>
        {wb.loading ? (
          <ShapeSkeleton shape={askShape} />
        ) : phone ? (
          <>
            {needDevs.map((p) => (
              <NeedDevs key={p.id} p={p} now={now} showName={sc.scope.kind !== 'project'} />
            ))}
            {/* 手机（R-510 / Mobile V2）：待处理合成一张分组卡，取消列表项布局动画，滚动跟手 */}
            {asks.length ? (
              <GroupCard inset={62}>
                <div className={groupDivide}>
                  {asks.map((a) => (
                    <AskItem key={a.key} a={a} now={now} onOpen={openAsk} active={openKey === a.key} showProject={multiAsk} flat />
                  ))}
                </div>
              </GroupCard>
            ) : (
              <TodaySummary phone />
            )}
            <RunPreview rows={desk.lanes} now={now} onAll={() => switchWbTab('run')} />
            <TeamRail groups={wb.projects} flat />
          </>
        ) : (
          <>
            {needDevs.map((p) => (
              <NeedDevs key={p.id} p={p} now={now} showName={sc.scope.kind !== 'project'} />
            ))}
            {asks.length ? (
              <List space={8}>
                {asks.map((a) => (
                  <Item key={a.key} space={8} layout fluid still={still}>
                    <AskItem
                      a={a}
                      now={now}
                      onOpen={openAsk}
                      active={openKey === a.key}
                      showProject={multiAsk}
                    />
                  </Item>
                ))}
              </List>
            ) : (
              <TodaySummary />
            )}
            {/* 640～960 没有右栏：需求进展接在「待处理」下面，同一栏里滚动（R-482） */}
            {!rail && !phone && <ProgressRail now={now} className="mt-1 shrink-0" />}
          </>
        )}
      </motion.div>
      {/* 桌面常驻身份固定在左栏最底部（滚动区外），无底色轻量信息区，一眼区分于待处理卡片（R-516） */}
      {!phone && !wb.loading && <TeamRail groups={wb.projects} />}
    </section>
  )

  // ---- 中：会话泳道 ----
  // 泳道、分组标题、已结束的泳道排成一维列表，增、删、换位置都用同一套弹簧（R-216）
  const laneEls = desk.groups.flatMap((g) => {
    const href = projectHref(g.pk)
    const gr = g.rows.filter((x) => x.tone === 'run' || x.tone === 'bg').length
    const gp = g.rows.filter((x) => x.tone === 'park').length
    return [
      multi && (
        <Item key={`g:${g.pk}`} space={8} layout fluid still={still}>
          <div className="flex shrink-0 items-center gap-2 px-1 pt-1 text-[12px] text-fg-3">
            <ProjGlyph />
            {href ? (
              <Link to={href} className="shrink-0 font-medium text-fg-2 hover:text-accent">
                {g.name || t.thread.noProject}
              </Link>
            ) : (
              <span className="shrink-0 font-medium text-fg-2">{g.name || t.thread.noProject}</span>
            )}
            <span className="shrink-0 tabular">{t.desk.groupSub(gr, gp)}</span>
            <span aria-hidden className="h-0 min-w-4 flex-1 border-t border-dashed border-line" />
          </div>
        </Item>
      ),
      ...g.rows.map((r) => (
        <Item key={r.s.key} space={8} layout={!phone} fluid still={still || phone}>
          <div data-anchor-id={`lane:${r.s.key}`}>
            <Lane s={r.s} tone={r.tone} now={now} mode={mode} zoom={zoom} still={still || phone} you={r.you} pend={r.pend} />
          </div>
        </Item>
      )),
      ...g.done.map((m) => (
        <Item key={`e:${m.k}`} space={8} layout={!phone} fluid still={still || phone}>
          <EndedLane m={m} now={now} mode={mode} zoom={zoom} />
        </Item>
      )),
    ]
  })
  const endedEls = (desk.recent.length > 0 || (showOlder && desk.older > 0)) && (
    <div className="shrink-0">
      <div className="flex items-center gap-2 px-1 pt-2 pb-1 text-[12px] text-fg-3">
        <span className="font-medium text-fg-2">{t.desk.recentEnded}</span>
        <span aria-hidden className="h-0 min-w-4 flex-1 border-t border-dashed border-line" />
      </div>
      <div className="@container rounded-[14px] p-1 ring-1 ring-line ring-inset">
        <List>
          {(showOlder ? desk.ended : desk.recent).map((s) => (
            <Item key={s.key} layout={!phone} fluid still={still || phone}>
              <SessionRow s={s} now={now} showProject={multi} />
            </Item>
          ))}
        </List>
      </div>
    </div>
  )
  const lanePane = (
    <section className="flex min-h-0 min-w-0 flex-col gap-2.5">
      <PaneHead title={phone ? '' : t.desk.paneLanes} n={<Held k={`ks.skel.laneN.${mode === 'full' ? 'f' : 's'}`} text={mode === 'full' ? t.desk.laneSub(run, park, quiet) : t.desk.laneSubShort(run, desk.lanes.length)} loading={laneLoading} />}>
        <ZoomSwitch zoom={zoom} onChange={pickZoom} short={mode !== 'full'} />
        <span className="flex-1" />
        <div className={cx('relative min-w-[5.5rem] shrink', mode === 'full' ? 'w-56' : 'w-36')}>
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-fg-3" />
          <Input ref={search} value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={(e) => e.key === 'Escape' && (setQ(''), e.currentTarget.blur())} placeholder={t.home.search} className="h-8 pr-8 pl-8 text-[13px]" />
          <span className={cx('pointer-events-none absolute top-1/2 right-2 -translate-y-1/2', mode !== 'full' && 'hidden')}>
            <Kbd>/</Kbd>
          </span>
        </div>
        <Button
          size="sm"
          variant="primary"
          icon={<Plus className="size-3.5" />}
          onClick={() => openNewSession(sc.projectId ? { projectId: sc.projectId } : undefined)}
          className="shrink-0"
          data-new-session-trigger=""
        >
          <span className={cx(phone && 'sr-only')}>{t.settings.newSession.button}</span>
        </Button>
      </PaneHead>
      <motion.div layoutScroll={!phone} ref={setLaneBox} className={cx('desk-scroll flex min-h-0 flex-col gap-2', !phone && 'flex-1 overflow-y-auto overscroll-contain p-0.5 pr-1.5')}>
        {laneLoading ? (
          <ShapeSkeleton shape={laneShape} />
        ) : !wb.devices.length ? (
          <Card>
            <Empty
              icon={<MonitorSmartphone />}
              title={t.home.noDevices}
              action={
                <Link to="/settings?tab=devices">
                  <Button variant="primary">{t.home.addDevice}</Button>
                </Link>
              }
            >
              {t.home.noDevicesSub}
            </Empty>
          </Card>
        ) : desk.lanes.length || desk.doneLanes ? (
          <>
            <Collapse show={run === 0 && !k} fluid still={still}>
              <NoRun sessions={wb.sessions} now={now} />
            </Collapse>
            {!phone && <LaneAxis zoom={zoom} mode={mode} now={now} />}
            <List space={8}>{laneEls}</List>
          </>
        ) : k ? (
          <p className="px-4 py-10 text-center font-display text-[15px] text-fg-3">{t.home.noMatch}</p>
        ) : wb.sessions.length ? (
          <NoRun sessions={wb.sessions} now={now} full />
        ) : (
          <p className="px-4 py-10 text-center font-display text-[15px] text-fg-3">{t.desk.noLanes}</p>
        )}
        {!laneLoading && endedEls}
        {!laneLoading && <OrphanProcs now={now} />}
      </motion.div>
      {!laneLoading && desk.older > 0 && (
        <div className="flex shrink-0 items-center gap-2 px-0.5 text-xs text-fg-3">
          <button onClick={() => setShowOlder(!showOlder)} aria-expanded={showOlder} className="inline-flex shrink-0 items-center gap-1 hover:text-fg-2">
            <ChevronRight className={cx('size-3.5 transition-transform', showOlder && 'rotate-90')} />
            {t.desk.olderEnded(desk.older)}
          </button>
        </div>
      )}
    </section>
  )

  // ---- 右：风向 ----
  const sidePane = (
    <aside ref={setSideBox} className="flex min-h-0 min-w-0 flex-col gap-2.5">
      {!phone && <PaneHead title={t.desk.paneWind} />}
      {sideLoading && !phone ? (
        <ShapeSkeleton shape={sideShape} />
      ) : (
        <>
          {/* 需求进展与计划在栏里各有上限、超出在卡片内滚动，最近动态至少留 8rem（R-482） */}
          <ProgressRail now={now} className={cx('shrink-0', !phone && 'desk-scroll max-h-[55%] overflow-y-auto')} />
          <PlansRail className={cx('shrink-0', !phone && 'desk-scroll max-h-[30%] overflow-y-auto')} />
          <RecentRail now={now} fill={!phone} className={cx(!phone ? 'min-h-[8rem] flex-1' : 'max-h-[60vh]')} />
        </>
      )}
    </aside>
  )

  // 移动端按当前激活分段按需挂载，避免三个分栏同时驻留 DOM 与重复订阅
  const body = phone ? (
    <div className="min-w-0">
      {tab === 'ask' && askPane}
      {tab === 'run' && lanePane}
      {tab === 'side' && sidePane}
    </div>
  ) : (
    <div
      ref={setGridBox}
      className="relative grid min-h-0 flex-1"
      // 列宽按容器宽度（R-133），不按视口：侧栏展开 / 收起时跟着变
      style={{ gridTemplateColumns: [`minmax(250px,${leftW}px)`, 'minmax(0,1fr)', rail ? `minmax(230px,${rightW}px)` : ''].filter(Boolean).join(' '), columnGap: gaps / (rail ? 2 : 1) }}
    >
      {askPane}
      {lanePane}
      {rail && sidePane}
      <SpotLinks spot={spot} root={gridBox} askBox={askBox} laneBox={laneBox} />
    </div>
  )

  return (
    <div ref={setEl} style={fillH ? { height: fillH } : undefined} className="min-w-0" {...spotHandlers}>
      <div style={{ height: fillH }} className={cx('flex min-w-0 flex-col', phone ? 'gap-3' : 'gap-3.5')}>
        {/* 顶栏：标题与件数 · 简报位（背后的风，最多两行）；不放状态图例（R-187） */}
        <div className={cx('grid min-w-0 items-start gap-x-4', phone ? 'grid-cols-1 gap-y-4' : 'grid-cols-[auto_minmax(0,1fr)] gap-y-2.5')}>
          {/* 手机（R-510）不放页面大标题：底部导航已指明当前页，件数在分段控件上；回顾挪到分段控件右边 */}
          {!phone && <div className="flex min-w-0 items-baseline gap-3 pt-2">
            <h1 className="shrink-0 font-display text-2xl leading-none font-bold tracking-wider text-fg">{t.home.title}</h1>
            <span className="truncate text-[13px] whitespace-nowrap text-fg-3 tabular">
              <Held k="ks.skel.sum" text={t.desk.sumLine(todo.length, run)} loading={laneLoading} />
            </span>
            {showRecap && (
              <span className="ml-auto flex shrink-0 items-center gap-1.5 self-center">
                <Tip content={t.home.recap}>
                  <Button size="icon-sm" variant="ghost" aria-label={t.home.recap} disabled={!recapOn} onClick={() => openRecap()}>
                    <History className="size-4" />
                  </Button>
                </Tip>
              </span>
            )}
          </div>}
          <BriefStrip sessions={wb.sessions} now={now} zoom={zoom} />
          {!rail && <PlanChips className={cx(!phone && 'col-span-2')} />}
        </div>
        {phone && (
          <div className="glass sticky top-0 z-10 -mx-4 flex min-w-0 items-center gap-2 border-b border-line/70 px-4 py-2">
            <SegTabs
              className="min-w-0 flex-1"
              value={tab}
              onChange={switchWbTab}
              items={[
                { v: 'ask', label: t.desk.paneAsk, n: todo.length || (wb.loading ? <Held k="ks.skel.tab.ask" text="0" loading /> : undefined), hot: todo.length > 0 },
                { v: 'run', label: t.desk.tabRun, n: run || (wb.loading ? <Held k="ks.skel.tab.run" text="0" loading /> : undefined) },
                { v: 'side', label: t.desk.paneWind },
              ]}
            />
            {showRecap && (
              <Button size="icon" variant="ghost" className="tap size-11 shrink-0 rounded-field" aria-label={t.home.recap} disabled={!recapOn} onClick={() => openRecap()}>
                <History className="size-5" />
              </Button>
            )}
          </div>
        )}
        <div className={cx('flex min-h-0 min-w-0 flex-1 flex-col', !connected && 'desk-offline')}>{body}</div>
        {recapOn && <RecapPanel open={recap} onClose={closeRecap} />}
      </div>
    </div>
  )
}
