import { useEffect, useRef, useState, type ReactNode } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { ChevronDown, Pin, Plane, WifiOff } from 'lucide-react'
import { toast } from 'sonner'
import type { Arrangement, MorningReport, Session } from '../api/client'
import { useArrangements, useAway, useAwayReport, useConnected, useMorning, useProjects } from '../api/queries'
import { t } from '../i18n'
import type { Zoom } from '../lib/lanedata'
import { previewTip } from '../lib/arrange'
import { BRIEF_TTL, buildTopTicker, type BriefItem } from '../lib/brief'
import { cx, duration, relTime, useMedia, useNow, usePref } from '../lib/util'
import { Button, Checkbox, Segmented, Tip } from '../ui/base'
import { presence, RoleTag } from '../ui/marks'
import { AsideStackedContext, Modal } from '../ui/overlay'
import { Linkify, RefChip, useOpenRef } from '../ui/refmark'
import { OverflowFold } from '../ui/fold'
import { useActions } from './actions'
import { AddArrange, ArrangeSection, fmtArrangeAt } from './arrange'
import { PeekScope, RefPeek, usePeek } from './peek'
import { TokBrief, Wind } from './lanes'
import { ProxyLine, ReleaseLine } from './morning'
import { usePendingMap } from './verdict'

// 工作台顶部整合条（R-212 → R-490，D-6984 方案 A）：
//   - 单行固定高度（h-11），整合「当前安排 + 项目简报 + 离开状态/报告」，去掉单独一行的安排条与重复的红底「待处理」胶囊。
//   - 统一滚动流顺序：未读离开报告 → 生效中的当前安排 → 项目简报（新到旧）；悬停 / 触摸 / 展开时暂停。
//   - 只有一处展开入口（点击滚动区或右侧箭头）：展开合并面板，包含「当前安排」（查看全部、添加、撤销）、「项目简报」以及离开期间的「代答 / 阶段完成」（不再重复左栏「待处理」与右栏「需求进展」）。
//   - 离开中整条切换为离开状态条（带「结束离开」），仍可点击展开查看安排与离开期间汇总。

const awayFold = 2 * 3600e3 // 没有离开记录的老数据：授权窗口结束超过这么久，小结收起
const rotateMs = 6000
const layerLimit = 4

// 没有离开记录时，老数据的小结按授权窗口 / 总述时间算新旧
function legacyEnd(r: MorningReport): string | undefined {
  const g = r.grant
  if (g) return g.status === 'active' ? undefined : g.revoked_at && g.revoked_at < g.expires_at ? g.revoked_at : g.expires_at
  return r.note?.at
}

function useAwayView(now: number) {
  const q = useAway()
  const active = q.data?.away
  const last = q.data?.last
  const startMs = active ? Date.parse(active.started_at) : 0
  const elapsed = active ? duration(active.started_at, now) : ''
  const over = !!active && active.expect_minutes > 0 && now - startMs > active.expect_minutes * 60_000
  return { status: q.data, active, last, elapsed, over }
}

// ---------- 开始离开 ----------

function AwayStart({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { startAway } = useActions()
  const [expect, setExpect] = useState('120')
  const [scope, setScope] = useState<'none' | 'low' | 'medium'>('low')
  const [hold, setHold] = useState(false)
  const [busy, setBusy] = useState(false)
  const go = async () => {
    setBusy(true)
    const r = await startAway({ expect_minutes: Number(expect) as 30 | 120 | 480 | 0, scope, hold_push: hold })
    setBusy(false)
    if (r) {
      toast.success(t.away.started)
      onClose()
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={t.away.title}
      description={t.away.intro}
      footer={
        <>
          <Button onClick={onClose}>{t.common.cancel}</Button>
          <Button variant="primary" icon={<Plane className="size-4" />} disabled={busy} onClick={go}>
            {t.away.confirm}
          </Button>
        </>
      }
    >
      <div className="space-y-4 pb-1">
        <section className="space-y-1.5">
          <h4 className="text-[13px] font-medium text-fg-2">{t.away.expect}</h4>
          <Segmented value={expect} onChange={setExpect} options={t.away.expects} />
          <p className="text-xs text-fg-3">{t.away.expectHint}</p>
        </section>
        <section className="space-y-1.5">
          <h4 className="text-[13px] font-medium text-fg-2">{t.away.scope}</h4>
          <Segmented value={scope} onChange={setScope} options={t.away.scopes as { value: 'none' | 'low' | 'medium'; label: string }[]} />
          <p className="text-xs leading-relaxed text-fg-3">{t.away.scopeHint}</p>
        </section>
        <Checkbox checked={hold} onChange={setHold} hint={t.away.holdHint}>
          {t.away.hold}
        </Checkbox>
      </div>
    </Modal>
  )
}

// 结束离开：只有手动能结束（R-210）
function useEndAway() {
  const { endAway } = useActions()
  const [busy, setBusy] = useState(false)
  return {
    busy,
    end: async () => {
      setBusy(true)
      const r = await endAway()
      setBusy(false)
      if (r) toast(t.away.ended)
    },
  }
}

// AwayBar：非工作台页面顶部的离开状态条（工作台上由简报条自己变成它）。
export function AwayBar({ now }: { now?: number }) {
  const liveNow = useNow()
  const v = useAwayView(now ?? liveNow)
  const e = useEndAway()
  if (!v.active) return null
  return (
    <div className="mb-4 flex min-w-0 items-center gap-2.5 rounded-xl border border-accent/30 bg-accent-soft/60 px-3.5 py-2 text-sm">
      <Plane className="size-4 shrink-0 text-accent" />
      <span className="shrink-0 font-medium text-fg">{t.away.active}</span>
      <span className="min-w-0 flex-1 truncate text-fg-2">{[t.away.elapsed(v.elapsed), v.over ? t.away.over : ''].filter(Boolean).join(t.common.sep)}</span>
      <Button size="sm" disabled={e.busy} onClick={e.end}>
        {t.away.end}
      </Button>
    </div>
  )
}

// ---------- 展开面板 ----------

function Layer({ title, n, empty, children }: { title: string; n: number; empty: string; children: ReactNode[] }) {
  const [all, setAll] = useState(false)
  const rows = all ? children : children.slice(0, layerLimit)
  return (
    <section className="min-w-0">
      <h4 className="mb-1.5 flex items-baseline gap-2 text-[13px] font-semibold text-fg-2">
        {title}
        <span className="text-xs font-normal text-fg-3 tabular">{n}</span>
      </h4>
      {n ? (
        <>
          <ul className="space-y-0.5">{rows}</ul>
          {n > layerLimit && (
            <button onClick={() => setAll(!all)} className="mt-1 text-xs text-fg-3 hover:text-fg-2">
              {all ? t.brief.fewer : t.brief.more(n - layerLimit)}
            </button>
          )}
        </>
      ) : (
        <p className="text-[13px] text-fg-3">{empty}</p>
      )}
    </section>
  )
}

function Row({ children, onClick }: { children: ReactNode; onClick?: () => void }) {
  const cls = 'flex min-h-8 min-w-0 items-center gap-2 rounded-lg px-2 text-[13px]'
  return (
    <li>
      {onClick ? (
        <button onClick={onClick} className={cx(cls, 'w-full text-left hover:bg-hover/60')}>
          {children}
        </button>
      ) : (
        <div className={cls}>{children}</div>
      )}
    </li>
  )
}

function ItemRow({ x, who, multi, now }: { x: BriefItem; who?: Session; multi: boolean; now: number }) {
  const hasBody = !!x.text && x.text.trim() !== x.head.trim()
  return (
    <div className="space-y-1 rounded-xl bg-surface px-3.5 py-2.5 shadow-xs">
      <div className="flex min-w-0 items-center gap-2">
        <RoleTag role={x.role} presence={who ? presence(who, x.role === 'aide') || undefined : undefined} />
        {multi && x.projectName && <span className="shrink-0 text-xs text-fg-3">{x.projectName}</span>}
        <span className="min-w-0 flex-1 truncate text-sm font-medium text-fg">
          <Linkify text={x.head} />
        </span>
        <span className="shrink-0 text-xs text-fg-3 tabular">{relTime(x.at, now)}</span>
      </div>
      {x.look.length > 0 && (
        <ul className="space-y-0.5 pl-1 text-[13px] leading-relaxed text-fg-2">
          {x.look.map((l, i) => (
            <li key={i} className="flex gap-1.5">
              <span className="text-fg-3">·</span>
              <span className="min-w-0">
                <Linkify text={l} />
              </span>
            </li>
          ))}
        </ul>
      )}
      {hasBody && (
        <OverflowFold
          mode="clamp"
          lines={2}
          contentKey={x.text}
          bodyClassName="text-[13px] leading-relaxed text-fg-3"
          buttonClassName="mt-1 text-xs text-fg-3 hover:text-fg-2"
          moreLabel={t.brief.textMore}
          lessLabel={t.brief.textLess}
        >
          <Linkify text={x.text} />
        </OverflowFold>
      )}
    </div>
  )
}

function Panel({
  arrangements,
  briefs,
  multiProject,
  sessions,
  reports,
  now,
  close,
  active,
  onAddArrange,
}: {
  arrangements: Arrangement[]
  briefs: BriefItem[]
  multiProject: boolean
  sessions: Session[]
  reports: MorningReport[]
  now: number
  close: () => void
  active: boolean
  onAddArrange: () => void
}) {
  const openRef = useOpenRef()
  const away = useAway()
  const showReport = active || !!away.data?.last
  const rep = useAwayReport(showReport)
  const find = (k?: string) => (k ? sessions.find((x) => x.key === k) : undefined)
  const proxied = reports.flatMap((r) => r.proxied ?? [])
  const releases = reports.flatMap((r) => r.releases ?? [])
  const done = reports.flatMap((r) => r.done ?? [])
  const tells = reports.reduce((a, r) => a + (r.tell_count ?? 0), 0)
  const yours = (rep.data?.yours ?? []).slice(-3)
  const hasAwaySummary = active || proxied.length > 0 || releases.length > 0 || done.length > 0 || tells > 0 || yours.length > 0

  return (
    <div className="space-y-4">
      <ArrangeSection list={arrangements} multi={multiProject} onAdd={onAddArrange} />

      {briefs.length > 0 && (
        <section className="space-y-2">
          <div className="flex items-center justify-between gap-2 px-1">
            <h4 className="flex items-baseline gap-2 text-[13px] font-semibold text-fg-2">
              <span>{t.brief.sectionTitle}</span>
              <span className="text-xs font-normal text-fg-3 tabular">{t.brief.count(briefs.length)}</span>
            </h4>
          </div>
          <div className="space-y-2">
            {briefs.map((x) => (
              <ItemRow key={x.id} x={x} who={find(x.bySession)} multi={multiProject} now={now} />
            ))}
          </div>
        </section>
      )}

      {hasAwaySummary && (
        <section className="space-y-3 border-t border-line pt-3">
          <h4 className="px-1 text-[13px] font-semibold text-fg-2">{t.brief.awayTitle}</h4>
          <div className="grid grid-cols-1 gap-x-8 gap-y-4 lg:grid-cols-2">
            <Layer title={t.brief.layers.decided} n={proxied.length + releases.length} empty={t.brief.empty.decided}>
              {[
                ...proxied.map((d) => (
                  <li key={d.id}>
                    <ProxyLine d={d} onOpen={close} />
                  </li>
                )),
                ...releases.map((x) => (
                  <li key={x.code}>
                    <ReleaseLine x={x} />
                  </li>
                )),
              ]}
            </Layer>
            <Layer title={t.brief.layers.done} n={done.length} empty={t.brief.empty.done}>
              {done.map((x) => (
                <Row key={x.requirement_code} onClick={() => openRef(x.requirement_code)}>
                  <RefChip code={x.requirement_code} status={x.status} />
                  <span className="min-w-0 flex-1 truncate text-fg">{x.requirement_title}</span>
                  <span className="shrink-0 text-xs text-fg-3 tabular">{relTime(x.at, now)}</span>
                </Row>
              ))}
            </Layer>
          </div>
          {(tells > 0 || yours.length > 0) && (
            <div className="space-y-1 border-t border-line pt-3 text-xs text-fg-3">
              {tells > 0 && <p>{t.brief.tells(tells)}</p>}
              {yours.length > 0 && (
                <>
                  <p>{t.brief.yours(rep.data?.counts.user ?? yours.length)}</p>
                  <ul className="space-y-0.5 text-fg-2">
                    {yours.map((e, i) => (
                      <li key={i} className="flex min-w-0 gap-2">
                        <span className="shrink-0">{t.brief.yoursItem(e.device ?? '')}</span>
                        <span className="min-w-0 truncate">{e.title || e.ref}</span>
                      </li>
                    ))}
                  </ul>
                </>
              )}
            </div>
          )}
        </section>
      )}
    </div>
  )
}

// ---------- 顶部整合滚动条 ----------

export function BriefStrip({ sessions, now, zoom }: { sessions: Session[]; now: number; zoom: Zoom }) {
  const morning = useMorning()
  const projects = useProjects()
  const arrQ = useArrangements()
  const pend = usePendingMap()
  const connected = useConnected()
  const av = useAwayView(now)
  const e = useEndAway()
  const [seen, setSeen] = usePref<string>('ks.away.seen', '')
  const [open, setOpen] = useState(false)
  const [starting, setStarting] = useState(false)
  const [addingArrange, setAddingArrange] = useState(false)
  const peek = usePeek(null, open)
  const wide = useMedia('(min-width: 1280px)')
  const [idx, setIdx] = useState(0)
  const [paused, setPaused] = useState(false)
  const touchTimer = useRef<number | undefined>(undefined)

  const find = (k?: string) => (k ? sessions.find((x) => x.key === k) : undefined)
  const reports = morning.data?.reports ?? []
  const last = av.last
  const lastEnd = last?.ended_at ? Date.parse(last.ended_at) : 0
  const recent = !av.active && !!last && lastEnd > 0 && now - lastEnd < BRIEF_TTL
  const reportFresh = recent && seen !== last?.id
  // 离开中、或离开结束后还没看过时段报告：小结在条上；看过一次就让位给主调度简报。没有离开记录的老数据照旧按窗口算
  const shown = reports.filter((r) => {
    if (av.active) return true
    if (recent) return reportFresh
    const end = legacyEnd(r)
    return !end || now - Date.parse(end) < awayFold
  })

  const { arrangements, briefs, ticker, multiProject } = buildTopTicker({
    arrangements: arrQ.data ?? [],
    pending: pend,
    projects: projects.data?.projects ?? [],
    reports: shown,
    now,
    awayReport:
      reportFresh && last
        ? { id: last.id, head: t.brief.reportReady(duration(last.started_at, lastEnd)), at: last.ended_at ?? last.started_at }
        : null,
  })
  const n = ticker.length
  const cur = n ? ticker[idx % n] : undefined

  useEffect(() => {
    if (n < 2 || paused || open) return
    const id = window.setInterval(() => setIdx((i) => i + 1), rotateMs)
    return () => window.clearInterval(id)
  }, [n, paused, open])
  useEffect(() => {
    if (!open) return
    const onKey = (ev: KeyboardEvent) => ev.key === 'Escape' && close()
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open])
  useEffect(() => () => window.clearTimeout(touchTimer.current), [])

  const close = () => {
    setOpen(false)
    if (reportFresh && last) setSeen(last.id) // 离开报告看过一次就让位给安排与项目简报
  }
  const hold = {
    onPointerEnter: (ev: React.PointerEvent) => ev.pointerType === 'mouse' && setPaused(true),
    onPointerLeave: (ev: React.PointerEvent) => ev.pointerType === 'mouse' && setPaused(false),
    onTouchStart: () => {
      window.clearTimeout(touchTimer.current)
      setPaused(true)
    },
    onTouchEnd: () => {
      touchTimer.current = window.setTimeout(() => setPaused(false), 4000)
    },
  }
  const away = av.active

  const arrangeTooltip = (a: Arrangement) => {
    const base = previewTip(a, multiProject, t.common.sep)
    const expiry = a.expires_at ? t.arrange.until_(fmtArrangeAt(a.expires_at)) : t.arrange.forever
    return [base, expiry, a.reason ? t.arrange.reasonTip(a.reason) : ''].filter(Boolean).join('\n')
  }

  return (
    <div className="relative min-w-0">
      <div className={cx('relative flex h-11 w-full min-w-0 items-center gap-2 overflow-hidden rounded-xl pr-2 pl-3.5 shadow-card', away ? 'border border-accent/30 bg-accent-soft/60' : 'bg-surface')} {...hold}>
        {!away && <Wind />}
        {!connected && (
          <span className="relative inline-flex shrink-0 items-center gap-1.5 rounded-full bg-danger-soft px-2 py-0.5 text-[11.5px] font-medium text-danger">
            <WifiOff className="size-3.5" />
            {t.desk.offline}
          </span>
        )}
        <button
          type="button"
          onClick={() => setOpen(!open)}
          aria-expanded={open}
          className="relative flex h-full min-w-0 flex-1 cursor-pointer items-center gap-2.5 overflow-hidden text-left"
        >
          {away ? (
            <>
              <Plane className="size-4 shrink-0 text-accent" />
              <span className="shrink-0 text-[13px] font-semibold text-fg">{t.away.active}</span>
              <span className="min-w-0 flex-1 truncate text-[13px] text-fg-2">
                {[t.away.elapsed(av.elapsed), av.over ? t.away.over : av.active && av.active.expect_minutes ? t.away.expectShort(av.active.expect_minutes) : '', t.away.handled(av.status?.handled ?? 0), t.away.pushed(av.status?.pushed ?? 0)]
                  .filter(Boolean)
                  .join(t.common.sep)}
              </span>
            </>
          ) : cur ? (
            <>
              <AnimatePresence mode="wait" initial={false}>
                <motion.span
                  key={cur.id}
                  initial={{ opacity: 0, y: 6 }}
                  animate={{ opacity: 1, y: 0 }}
                  exit={{ opacity: 0, y: -6 }}
                  transition={{ duration: 0.18 }}
                  className="flex min-w-0 flex-1 items-center gap-2.5 overflow-hidden"
                >
                  {cur.kind === 'arrange' ? (
                    <>
                      <span className="inline-flex shrink-0 items-center gap-1 rounded-full bg-accent-soft px-2 py-0.5 text-[11.5px] font-medium text-accent">
                        <Pin className="size-3" />
                        {t.arrange.badge}
                      </span>
                      {multiProject && cur.projectName && <span className="shrink-0 text-xs text-fg-3 max-sm:hidden">{cur.projectName}</span>}
                      <Tip content={arrangeTooltip(cur.arrange)} truncated>
                        <span className="min-w-0 flex-1 truncate text-[13px] text-fg">
                          <Linkify text={cur.arrange.text} />
                        </span>
                      </Tip>
                    </>
                  ) : (
                    <>
                      <RoleTag
                        role={cur.brief.role}
                        presence={find(cur.brief.bySession) ? presence(find(cur.brief.bySession)!, cur.brief.role === 'aide') || undefined : undefined}
                        className="shrink-0 bg-surface"
                      />
                      {multiProject && cur.projectName && <span className="shrink-0 text-xs text-fg-3 max-sm:hidden">{cur.projectName}</span>}
                      <span className="min-w-0 flex-1 truncate text-[13px] text-fg">
                        <Linkify text={cur.brief.head} />
                      </span>
                      {cur.kind === 'brief' && <span className="shrink-0 text-[11.5px] text-fg-3 tabular max-2xl:hidden">{relTime(cur.brief.at, now)}</span>}
                    </>
                  )}
                </motion.span>
              </AnimatePresence>
              {n > 1 && <span className="shrink-0 text-[11.5px] text-fg-3 tabular max-sm:hidden">{t.brief.pageOf((idx % n) + 1, n)}</span>}
            </>
          ) : (
            connected &&
            !morning.isPending &&
            !projects.isPending &&
            !arrQ.isPending && <span className="min-w-0 flex-1 truncate text-[12.5px] text-fg-3">{t.desk.noBrief}</span>
          )}
        </button>
        <TokBrief zoom={zoom} className="relative shrink-0 text-[11.5px] text-fg-3 max-xl:hidden" />
        {away ? (
          <Button size="sm" className="relative shrink-0" disabled={e.busy} onClick={e.end}>
            {t.away.end}
          </Button>
        ) : (
          <Button size="sm" variant="ghost" className="relative shrink-0" onClick={() => setStarting(true)} title={t.away.startTip} aria-label={t.away.start}>
            <Plane className="size-4" />
            <span className="max-md:hidden">{t.away.start}</span>
          </Button>
        )}
        <button
          type="button"
          onClick={() => setOpen(!open)}
          aria-expanded={open}
          aria-label={open ? t.common.collapse : t.desk.briefOpen}
          className="relative -mr-1 flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-lg text-fg-2 hover:bg-hover/60"
        >
          <ChevronDown className={cx('size-4 transition-transform', open && 'rotate-180')} />
        </button>
      </div>
      {open && (
        <>
          <div className="fixed inset-0 z-30" onClick={close} />
          <PeekScope peek={peek}>
            {/* 点条目：报告面板不关，在它左边展开 R-196 的只读预览纸；放不下时盖在面板上 */}
            {peek.stack.length > 0 && (
              <AsideStackedContext value={!wide}>
                <div className={cx('absolute top-full z-50 mt-2 flex h-[70vh] flex-col overflow-hidden rounded-2xl border border-line bg-surface shadow-pop', wide ? 'right-full mr-2 w-[460px]' : 'inset-x-0')}>
                  <RefPeek peek={peek} from="brief" />
                </div>
              </AsideStackedContext>
            )}
            <div className="desk-scroll absolute inset-x-0 top-full z-40 mt-2 max-h-[70vh] overflow-y-auto rounded-2xl border border-line bg-bg p-3.5 shadow-pop">
              <Panel
                arrangements={arrangements}
                briefs={briefs}
                multiProject={multiProject}
                sessions={sessions}
                reports={reports}
                now={now}
                close={close}
                active={!!away}
                onAddArrange={() => setAddingArrange(true)}
              />
            </div>
          </PeekScope>
        </>
      )}
      <AwayStart open={starting} onClose={() => setStarting(false)} />
      <AddArrange open={addingArrange} onClose={() => setAddingArrange(false)} sessions={sessions} />
    </div>
  )
}
