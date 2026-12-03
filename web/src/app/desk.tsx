import { useEffect, useMemo, useState } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import type { Plan, Session } from '../api/client'
import { usePlans } from '../api/queries'
import { buildAsks, useStaying, type Ask } from './asks'
import { t } from '../i18n'
import { cx, loadPref, relTime, savePref } from '../lib/util'
import { Skeleton, Tip } from '../ui/base'
import { useSettled } from '../ui/motion'
import { spring } from '../ui/gesture'
import { displayState } from '../ui/marks'
import { Linkify, PlanGlyph, shortTitle, useOpenRef } from '../ui/refmark'
import type { ProjectGroup, useWorkbench } from './inbox'
import { useOpenPlan } from './nav'
import { needsApproval, planState, StageRail } from './plans'
import { useRecent } from './recent'
import { RecentFilter, showRecentFilter, useRecentMine } from './recentFilter'
import { OfflineSeat, offlineSeats, Team } from './team'
import { useScope } from './scope'

// 工作台的周边部件（R-113 → R-147 → R-170）：顶部唯一的简报位（离开期间小结 / PM 简报，背后一条随活跃度起伏的风）、
// 窄窗的计划胶囊、右栏「风向」（进行中的计划、最近动态串成一条竖线）、左栏「待处理」下方的「常驻身份」（R-506）。
// 左栏底部原有「刚处理」，与「风向 · 只看我的」列同一批事，R-480 去掉。
// 会话泳道见 app/lanes.tsx，版面见 pages/Workbench.tsx。

type WB = ReturnType<typeof useWorkbench>

// ---------- 要你处理的事有几件（标题、侧栏角标同一口径） ----------

// asking：会话在等你授权，或在正式问你（提问 / 计划确认）。
export const asking = (s: Session) => {
  const ds = displayState(s)
  return ds === 'waiting_approval' || ds === 'waiting_answer'
}

// useTodo：计入件数的「要你处理」条目（R-177，app/asks.tsx）：一件事算一件——待验收需求连同挂在它上面的决策算一件，
// 会话等授权、用提问工具在问你各算一件；只在对话里写了问句、没有正式记录的会话不进来（R-239）。
export function useTodo(wb: WB): Ask[] {
  const all = useMemo(() => buildAsks(wb), [wb])
  return useStaying(all).filter((a) => a.counted)
}

// ---------- 进行中的计划：右栏 + 手机胶囊 ----------

function usePlansInFlight() {
  const plans = usePlans()
  const sc = useScope() // 工作台按范围过滤（R-510）
  // 进行中与等你批准的都留着，批准后不会从工作台消失（R-147）
  return (plans.data ?? []).filter((x) => sc.inScope(x.project_id) && (x.status === 'active' || needsApproval(x)))
}

const finished = (r: { status: string }) => r.status === 'done' || r.status === 'shelved'

// stageLine：当前阶段名 + 进度，如「阶段 2 / 3 · 印记与统一用词 · 3/5」；未开工的计划只写状态。
function stageLine(x: Plan, label: string) {
  const cur = x.stages.find((s) => s.seq === x.current)
  if (x.status !== 'active' || !cur) return label
  const n = cur.requirements.length
  return [t.desk.planAt(x.current, x.stages.length), cur.title, n ? `${cur.requirements.filter(finished).length}/${n}` : '', label].filter(Boolean).join(t.common.sep)
}

function StageDetail({ x }: { x: Plan }) {
  return (
    <div className="space-y-0.5">
      {x.stages.map((s) => (
        <div key={s.id} className="flex justify-between gap-3">
          <span className="truncate">{t.ref.stage(s.seq) + t.common.sep + s.title}</span>
          <span className="shrink-0 tabular opacity-80">
            {s.requirements.filter(finished).length}/{s.requirements.length}
          </span>
        </div>
      ))}
    </div>
  )
}

const toneText: Record<string, string> = { review: 'text-reply', approve: 'text-wait', paused: 'text-danger', active: 'text-accent' }

// fill：在栏里撑满剩余高度，加载骨架里也照这样画（R-211，ui/shape.tsx 的 data-fill）
export function Panel({ title, children, className, fill, right }: { title: string; children: React.ReactNode; className?: string; fill?: boolean; right?: React.ReactNode }) {
  return (
    <section data-fill={fill ? '' : undefined} className={cx('rounded-[14px] bg-surface px-3.5 py-3 shadow-card', className)}>
      {right ? (
        <div className="-mt-1 mb-2 flex items-center justify-between gap-2">
          <h3 className="font-display text-[13.5px] font-bold tracking-wide text-fg">{title}</h3>
          {right}
        </div>
      ) : (
        <h3 className="mb-2.5 font-display text-[13.5px] font-bold tracking-wide text-fg">{title}</h3>
      )}
      {children}
    </section>
  )
}

export function PlansRail({ className }: { className?: string }) {
  const list = usePlansInFlight()
  const open = useOpenPlan()
  if (!list.length) return null
  return (
    <Panel title={t.desk.plansTitle} className={className}>
      <div className="space-y-3">
        {list.map((x) => {
          const st = planState(x)
          return (
            // 计划行只写阶段名 + 进度，不逐个列需求编号；悬停看各阶段明细（D-171）
            <Tip key={x.id} content={<StageDetail x={x} />} side="left">
              <button onClick={() => open(x.code)} className="group block w-full text-left">
                <div className="flex min-w-0 items-center gap-2">
                  <PlanGlyph status={x.status} />
                  <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-fg group-hover:text-accent">{x.title}</span>
                </div>
                <div className={cx('mt-1 truncate text-xs', toneText[st.tone] ?? 'text-fg-3')}>{stageLine(x, st.label)}</div>
                <StageRail x={x} className="mt-1.5" />
              </button>
            </Tip>
          )
        })}
      </div>
    </Panel>
  )
}

// PlanChips：右栏放不下时（手机、窄窗），计划排成一排可横滑的胶囊，点开计划。
// 加载中按上次的个数先画胶囊骨架（R-211），这一排后出来会把下面三栏往下推。
export function PlanChips({ className }: { className?: string }) {
  const list = usePlansInFlight()
  const pending = usePlans().isPending
  const open = useOpenPlan()
  const [last] = useState(() => loadPref('ks.skel.chips', 0))
  useEffect(() => {
    if (!pending) savePref('ks.skel.chips', list.length)
  }, [pending, list.length])
  if (pending)
    return last ? (
      <div aria-hidden className={cx('flex gap-2 overflow-hidden pb-0.5', className)}>
        {Array.from({ length: Math.min(last, 4) }).map((_, i) => (
          <Skeleton key={i} className="h-[26px] w-52 shrink-0 rounded-full" />
        ))}
      </div>
    ) : null
  if (!list.length) return null
  return (
    <div className={cx('flex gap-2 overflow-x-auto pb-0.5 [scrollbar-width:none]', className)}>
      {list.map((x) => {
        const st = planState(x)
        return (
          <button key={x.id} onClick={() => open(x.code)} className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-line bg-surface px-3 py-1 text-xs shadow-xs">
            <PlanGlyph status={x.status} />
            <span className="whitespace-nowrap text-fg">{shortTitle(x.title)}</span>
            <span className={cx('whitespace-nowrap', toneText[st.tone] ?? 'text-fg-3')}>{st.label}</span>
          </button>
        )
      })}
    </div>
  )
}

// 圆点的颜色（最近动态给的是底色类名）→ 竖线上空心节点的描边色
const ringOf: Record<string, string> = { 'bg-run': 'ring-run', 'bg-accent': 'ring-accent', 'bg-reply': 'ring-reply', 'bg-wait': 'ring-wait', 'bg-danger': 'ring-danger' }

// RecentRail：最近动态串成一条竖线，内容多时在卡片内部滚动。
// fill：按列表区的可用高度算条数（R-187），把卡片填满；窗口 / 栏高变化时跟着重算。
export function RecentRail({ now, className, limit = 14, fill }: { now: number; className?: string; limit?: number; fill?: boolean }) {
  const [box, setBox] = useState<HTMLUListElement | null>(null)
  const [fit, setFit] = useState(0)
  useEffect(() => {
    if (!box || !fill) return
    const calc = () => {
      const row = box.querySelector('li')?.getBoundingClientRect().height || 29
      setFit(Math.max(4, Math.floor((box.clientHeight - 2) / row)))
    }
    const ro = new ResizeObserver(calc)
    ro.observe(box)
    calc()
    return () => ro.disconnect()
  }, [box, fill])
  const openRef = useOpenRef()
  const [mine, setMine] = useRecentMine()
  // 按范围查询（R-510）：单项目传项目，工作空间传工作空间
  const { query } = useScope()
  const { items: recent, loading } = useRecent(query, fill && fit ? fit : limit, mine)
  // 首次加载（数据陆续到齐、按栏高算出条数）这段时间里的出现不算进场（R-216）
  const still = !useSettled(recent.length > 0 && (!fill || fit > 0))
  return (
    <Panel title={t.desk.recentTitle} fill={fill} className={cx('flex min-h-0 flex-col', className)} right={showRecentFilter(recent.length, mine) && <RecentFilter mine={mine} onChange={setMine} />}>
      {recent.length ? (
        <ul ref={setBox} className="desk-scroll relative -ml-1.5 -mr-2 min-h-0 flex-1 overflow-y-auto pr-2">
          <span aria-hidden className="absolute top-2.5 bottom-2.5 left-[10px] w-px bg-line-strong" />
          <AnimatePresence initial={false}>
            {recent.map((e) => (
              <motion.li
                key={`${e.at}|${e.text}`}
                layout="position"
                initial={still ? false : { height: 0, opacity: 0, overflow: 'hidden' }}
                animate={{ height: 'auto', opacity: 1, transitionEnd: { overflow: 'visible' } }}
                exit={still ? undefined : { height: 0, opacity: 0, overflow: 'hidden' }}
                transition={spring()}
              >
                <div
                  role={e.code ? 'button' : undefined}
                  tabIndex={e.code ? 0 : undefined}
                  onClick={e.code ? () => openRef(e.code) : undefined}
                  onKeyDown={
                    e.code
                      ? (ev) => {
                          if (ev.target === ev.currentTarget && (ev.key === 'Enter' || ev.key === ' ')) {
                            ev.preventDefault()
                            openRef(e.code)
                          }
                        }
                      : undefined
                  }
                  className={cx(
                    'relative grid grid-cols-[9px_minmax(0,1fr)_auto] items-baseline gap-2.5 rounded-lg px-1.5 py-[5px] text-[12.5px] text-fg-2 transition-colors outline-none',
                    e.code && 'cursor-pointer hover:bg-hover/60 hover:text-fg focus-visible:bg-hover/60 focus-visible:text-fg',
                  )}
                >
                  <span className={cx('size-[9px] translate-y-px rounded-full bg-surface ring-2 ring-inset', ringOf[e.dot] ?? 'ring-line-strong')} />
                  {/* 窄栏里一句放不下时折成两行，印记随句子折行（R-296：会话动作的句子里印记在中间，单行时动词被截掉） */}
                  <p className="line-clamp-2 leading-snug">
                    <Linkify text={e.text} label={e.stage ? 'code' : 'title'} flow />
                  </p>
                  <span className="text-[11px] text-fg-3 tabular">{relTime(e.at, now)}</span>
                </div>
              </motion.li>
            ))}
          </AnimatePresence>
        </ul>
      ) : (
        !loading && <p className="text-xs text-fg-3">{mine ? t.projects.noRecentMine : t.projects.noRecent}</p>
      )}
    </Panel>
  )
}

// 常驻身份看的会话：进行中的，加上空等下线、等新会话接任的主调度 / 主助理（R-272，它们已算结束，不在 active 里）
const groupSessions = (g: ProjectGroup) => [...g.active, ...g.threads.map((th) => th.s).filter((x): x is Session => !!x), ...offlineSeats(g.ended)]

// TeamRail：左栏最底部的「常驻身份」（R-506 → R-516）：无底色、无阴影的贴底轻量信息区，
// 用顶部分隔线与上方待处理工作卡明显隔离，一眼看出不是待办；主调度 / 主助理空等下线时下面接接任命令。
export function TeamRail({ groups, now, className, flat }: { groups: ProjectGroup[]; now: number; className?: string; flat?: boolean }) {
  const sc = useScope()
  const rows = groups.filter((g) => groupSessions(g).some((s) => s.role === 'pm' || s.role === 'dev' || s.role === 'aide'))
  if (!rows.length) return null
  const singleProject = sc.scope.kind === 'project' && rows.length === 1
  // 手机（R-516）：贴在「待处理」页签最底部，不用分组卡底色，与上方待处理 / 运行中卡片明显区分
  if (flat)
    return (
      <section aria-label={t.desk.teamTitle} className={cx('border-t border-line px-1 pt-3', className)}>
        <h3 className="text-meta font-medium text-fg-3">{t.desk.teamTitle}</h3>
        <div className="mt-2 space-y-2.5">
          {rows.map((g) => {
            const ss = groupSessions(g)
            const off = offlineSeats(ss)
            return (
              <div key={g.key}>
                <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-1">
                  {!singleProject && <span className="min-w-0 shrink truncate text-[13px] font-medium text-fg-2">{g.name}</span>}
                  <Team sessions={ss} />
                </div>
                {off.length > 0 && (
                  <div className="mt-2 space-y-1.5">
                    {off.map((s) => (
                      <OfflineSeat key={s.key} s={s} now={now} />
                    ))}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      </section>
    )
  // 桌面（R-516）：固定贴在左栏最底部（滚动区外），透明底 + 顶部细分隔线，明显区别于上方待处理卡片
  return (
    <section aria-label={t.desk.teamTitle} className={cx('shrink-0 border-t border-line px-1 pt-2.5', className)}>
      {singleProject ? (
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <span className="text-[11px] font-medium tracking-wide text-fg-3">{t.desk.teamTitle}</span>
            <Team sessions={groupSessions(rows[0])} />
          </div>
          {offlineSeats(groupSessions(rows[0])).map((s) => (
            <OfflineSeat key={s.key} s={s} now={now} />
          ))}
        </div>
      ) : (
        <>
          <h3 className="mb-1.5 text-[11px] font-medium tracking-wide text-fg-3">{t.desk.teamTitle}</h3>
          <div className="desk-scroll max-h-36 space-y-1.5 overflow-y-auto pr-1">
            {rows.map((g) => {
              const ss = groupSessions(g)
              return (
                <div key={g.key} className="space-y-1.5">
                  <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-[12px] text-fg-3">
                    <span className="max-w-[8.5rem] truncate font-medium text-fg-2">{g.name}</span>
                    <Team sessions={ss} />
                  </div>
                  {offlineSeats(ss).map((s) => (
                    <OfflineSeat key={s.key} s={s} now={now} />
                  ))}
                </div>
              )
            })}
          </div>
        </>
      )}
    </section>
  )
}
