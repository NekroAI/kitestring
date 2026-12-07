import { useMemo } from 'react'
import { useNavigate } from 'react-router'
import { ChevronRight } from 'lucide-react'
import type { Requirement } from '../api/client'
import { usePool, useRequirements } from '../api/queries'
import { t } from '../i18n'
import { shownStatus } from '../lib/pending'
import { defaultOpen, progOrder, progressByProject, roundDur, type ProgProject, type ProgStatus } from '../lib/progress'
import { cx, usePref } from '../lib/util'
import { Collapse } from '../ui/motion'
import { RefChip } from '../ui/refmark'
import { Panel } from './desk'
import { useOpenReq } from './nav'
import { useOwnership } from './ownership'
import { sessionTitle } from './SessionCard'
import { usePendingMap } from './verdict'
import { useScope } from './scope'
import { scopedPath } from '../lib/scope'

// 工作台右栏「需求进展」（R-482，D-6626 做法 A；R-520 改紧凑）：每个项目一行写名字和非零的进行中 / 待开始 / 受阻 / 待验收条数，比例色条紧贴其下，
// 展开列出进行中的谁在处理、进入该状态多久，受阻的在等待什么，待开始按优先级列前几条；点条目打开需求抽屉。只看不操作。
// 待验收只写条数，不逐条列出：那些条目已在左栏「待处理」里（设计原则第 5 条）。
// 数字与需求页同一口径（同一份需求列表、撤销期按操作后的状态），需求一变随 SSE 刷新；时长取需求池接口的「进入当前状态的时间」。
// 手机放在「风向」页签。计算见 lib/progress.ts。

const bar: Record<ProgStatus, string> = { in_progress: 'bg-accent', blocked: 'bg-wait', review: 'bg-reply', ready: 'bg-line-strong' }
const barOrder: ProgStatus[] = ['in_progress', 'blocked', 'review', 'ready']
const listMax = 5 // 进行中 / 受阻每段最多列几条，其余写「另有 n 条」
const readyMax = 3 // 待开始只列优先级最高的几条

function durText(iso: string, now: number) {
  const at = Date.parse(iso)
  if (Number.isNaN(at)) return ''
  const d = roundDur(now - at) // 刚变的状态时间可能比本机时钟略晚，按不足 1 分钟算
  return d.unit === 'm' ? t.time.durMinutes(d.n) : d.unit === 'h' ? t.time.durHours(d.n, 0) : t.time.durDays(d.n, 0)
}

export function ProgressRail({ now, className }: { now: number; className?: string }) {
  const reqs = useRequirements()
  const pool = usePool()
  const pend = usePendingMap()
  const own = useOwnership()
  const open = useOpenReq()
  const nav = useNavigate()
  const sc = useScope() // 工作台按范围过滤（R-510）
  const [fold, setFold] = usePref<Record<string, boolean>>('ks.home.prog', {})

  // 撤销期里的需求按操作后的状态算，和需求页的列、计数同一刻变（R-201）
  const overKey = (reqs.data ?? []).map((r) => (shownStatus(r.status, pend.get(r.code)) !== r.status ? r.code + shownStatus(r.status, pend.get(r.code)) : '')).join('')
  const shown = useMemo(
    () =>
      (reqs.data ?? [])
        .filter((r) => sc.inScope(r.project_id))
        .map((r) => {
          const s = shownStatus(r.status, pend.get(r.code))
          return s === r.status ? r : { ...r, status: s }
        }),
    [reqs.data, overKey, sc], // eslint-disable-line react-hooks/exhaustive-deps
  )
  // 进入当前状态的时间：需求池里记的状态和眼下一致才用，否则（刚变、还没刷新到）按最后更新时间
  const sinceMap = useMemo(() => {
    const items = new Map((pool.data?.items ?? []).map((x) => [x.code, x]))
    const m = new Map<string, string>()
    for (const r of shown) {
      const it = items.get(r.code)
      m.set(r.code, it && it.status === r.status ? it.since : r.updated_at)
    }
    return m
  }, [pool.data, shown])
  const projects = useMemo(() => progressByProject(shown, (code) => sinceMap.get(code)), [shown, sinceMap])
  const sinceOf = (r: Requirement) => sinceMap.get(r.code) ?? r.updated_at
  const total = projects.reduce((n, p) => n + p.total, 0)

  if (reqs.isPending) return null
  const isOpen = (p: ProgProject) => fold[p.key] ?? defaultOpen(projects, p.key)
  const toggle = (p: ProgProject) => setFold({ ...fold, [p.key]: !isOpen(p) })
  const showAll = (p: ProgProject) => {
    // 需求页跟范围走（R-510）：从全部 / 工作空间进某个项目的全部需求时切到该项目
    nav(p.key === 'none' || sc.scope.kind === 'project' ? sc.to('requirements') : scopedPath({ kind: 'project', id: p.key }, 'requirements'))
  }
  const name = (p: ProgProject) => p.name || t.reqs.noProject

  return (
    <Panel title={t.desk.prog.title} className={className} right={total > 0 && <span className="text-[12px] text-fg-3 tabular">{t.desk.prog.flowing(total)}</span>}>
      {projects.length === 0 ? (
        <p className="text-xs text-fg-3">{t.desk.prog.empty}</p>
      ) : (
        <div className="@container -mx-1">
          {projects.map((p, i) => {
            const on = isOpen(p)
            return (
              <div key={p.key} className={cx(i > 0 && 'mt-1.5 border-t border-dashed border-line pt-1.5')}>
                {/* 统计行（R-520）：项目名和非零的状态计数同一行，比例色条紧贴在下面，数字和色条不脱开 */}
                <button
                  onClick={() => toggle(p)}
                  aria-expanded={on}
                  className="group block w-full min-w-0 rounded-lg px-1 pt-1 pb-1.5 text-left transition-colors outline-none hover:bg-hover/60 focus-visible:bg-hover/60"
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    <ChevronRight className={cx('size-3.5 shrink-0 text-fg-3 transition-transform duration-200', on && 'rotate-90')} />
                    <span className="min-w-0 flex-1 truncate text-[13px] font-semibold text-fg">{name(p)}</span>
                    <span className="flex shrink-0 items-center gap-x-2.5 text-[12px] whitespace-nowrap text-fg-3 tabular">
                      {progOrder
                        .filter((s) => p.counts[s])
                        .map((s) => (
                          <span key={s} className="inline-flex items-center gap-1">
                            <i aria-hidden className={cx('size-1.5 rounded-[2px]', bar[s])} />
                            {t.reqStatus[s]}
                            <b className="font-semibold text-fg">{p.counts[s]}</b>
                          </span>
                        ))}
                    </span>
                  </span>
                  <span aria-hidden className="mt-1.5 ml-5 flex h-1 gap-[2px] overflow-hidden rounded-full">
                    {barOrder
                      .filter((s) => p.counts[s])
                      .map((s) => (
                        <i key={s} className={cx('block h-full transition-[flex-grow] duration-300', bar[s])} style={{ flexGrow: p.counts[s], flexBasis: 0 }} />
                      ))}
                  </span>
                </button>
                <Collapse show={on} fluid>
                  <div className="pt-1 pb-0.5 pl-[19px]">
                    <Section label={t.reqStatus.in_progress} list={p.lists.in_progress} max={listMax} onMore={() => showAll(p)}>
                      {(r) => {
                        const o = own(r)
                        const who = o?.tone === 'working' && o.session ? sessionTitle(o.session) : ''
                        // 进行中却无进展（R-679）：写「无进展」和停着的会话，悬停看停了多久、停在哪
                        const stalled = o?.tone === 'stalled' ? r.stall : undefined
                        return (
                          <Row key={r.code} r={r} onOpen={open}>
                            {stalled ? (
                              <span className="inline-flex max-w-[11rem] min-w-0 items-center gap-1 text-wait" title={o?.text} data-stall={r.code}>
                                <span className="shrink-0 font-medium">{t.own.stalledShort}</span>
                                <span className="min-w-0 truncate">{stalled.name}</span>
                              </span>
                            ) : who ? (
                              <span className="max-w-[9rem] min-w-0 truncate text-fg-2">{who}</span>
                            ) : (
                              <span className="text-wait">{t.desk.prog.noOwner}</span>
                            )}
                            {stalled ? (
                              <span className="tabular text-wait" title={o?.text}>
                                {durText(stalled.since, now)}
                              </span>
                            ) : (
                              <Dur r={r} at={sinceOf(r)} now={now} />
                            )}
                          </Row>
                        )
                      }}
                    </Section>
                    <Section label={t.reqStatus.blocked} list={p.lists.blocked} max={listMax} onMore={() => showAll(p)}>
                      {(r) => (
                        <Row key={r.code} r={r} onOpen={open} sub={r.blocked_reason}>
                          {r.blocked_on && (
                            <span className="inline-flex min-w-0 items-center gap-1 text-wait">
                              {t.desk.prog.waitOn}
                              <RefChip code={r.blocked_on} title="" />
                            </span>
                          )}
                          <Dur r={r} at={sinceOf(r)} now={now} />
                        </Row>
                      )}
                    </Section>
                    <Section
                      label={t.reqStatus.ready}
                      n={p.counts.ready}
                      list={p.lists.ready}
                      max={readyMax}
                      action={
                        p.counts.ready > readyMax && (
                          <button onClick={() => showAll(p)} title={t.desk.prog.allTip(name(p))} className="rounded px-1 text-accent outline-none hover:underline focus-visible:underline">
                            {t.desk.prog.all}
                          </button>
                        )
                      }
                    >
                      {(r) => (
                        <Row key={r.code} r={r} onOpen={open} inline>
                          <span className={cx('rounded border px-1 text-[10.5px] leading-[15px]', r.priority === 'P0' ? 'border-danger/40 text-danger' : r.priority === 'P1' ? 'border-wait/40 text-wait' : 'border-line text-fg-3')}>{r.priority}</span>
                        </Row>
                      )}
                    </Section>
                  </div>
                </Collapse>
              </div>
            )
          })}
        </div>
      )}
    </Panel>
  )
}

// Dur：进入当前状态多久；悬停说明这段时长指什么（「进行中已 2 小时」）。
function Dur({ r, at, now }: { r: Requirement; at: string; now: number }) {
  const d = durText(at, now)
  return (
    <span className="tabular" title={t.desk.prog.sinceTip(t.reqStatus[r.status] ?? r.status, d)}>
      {d}
    </span>
  )
}

// Section：一段状态（小标题 + 条目）；没有条目不画。n 写在小标题后（待开始只列几条时让人知道总数）。
function Section({ label, n, list, max, onMore, action, children }: { label: string; n?: number; list: Requirement[]; max: number; onMore?: () => void; action?: React.ReactNode; children: (r: Requirement) => React.ReactNode }) {
  if (!list.length) return null
  const rest = list.length - max
  return (
    <div className="mt-1 first:mt-0">
      <div className="flex items-center justify-between gap-2 px-1.5 pt-1 pb-0.5 text-[11px] tracking-wide text-fg-3">
        <span className="tabular">
          {label}
          {n !== undefined && <span className="ml-1">{n}</span>}
        </span>
        {action}
      </div>
      <ul>{list.slice(0, max).map(children)}</ul>
      {rest > 0 && !action && onMore && (
        <button onClick={onMore} className="ml-1.5 rounded px-0.5 text-[11.5px] text-fg-3 outline-none hover:text-accent focus-visible:text-accent">
          {t.desk.prog.more(rest)}
        </button>
      )}
    </div>
  )
}

// Row：一条需求。编号（带状态纸片）、标题、右侧信息；栏不到 24rem 时右侧信息折到标题下面一行（行高固定为两行），标题不被挤成几个字。sub 是标题下的一句说明（受阻原因）；inline：右侧只有优先级这类短标记时不折行。
function Row({ r, onOpen, sub, inline, children }: { r: Requirement; onOpen: (code: string) => void; sub?: string; inline?: boolean; children: React.ReactNode }) {
  return (
    <li>
      <div
        role="button"
        tabIndex={0}
        onClick={() => onOpen(r.code)}
        onKeyDown={(e) => {
          if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
            e.preventDefault()
            onOpen(r.code)
          }
        }}
        className="group grid cursor-pointer grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2 gap-y-0.5 rounded-lg px-1.5 py-[3px] text-[12.5px] transition-colors outline-none hover:bg-hover/60 focus-visible:bg-hover/60"
      >
        <RefChip code={r.code} status={r.status} title="" link={false} />
        <span className="min-w-0 truncate text-fg-2 group-hover:text-fg">{r.title}</span>
        <span className={cx('flex min-w-0 items-center justify-end gap-1.5 text-[11.5px] whitespace-nowrap text-fg-3', !inline && '@max-[24rem]:col-[2/-1] @max-[24rem]:justify-start')}>{children}</span>
        {sub && <span className="col-[2/-1] min-w-0 truncate text-[11.5px] text-fg-3">{sub}</span>}
      </div>
    </li>
  )
}
