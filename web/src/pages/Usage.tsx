import { useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { useScope } from '../app/scope'
import { ArrowDown, ArrowUp, ArrowUpDown, BarChart3, ChevronDown, ChevronRight, CircleDollarSign } from 'lucide-react'
import { type Schemas } from '../api/client'
import {
  useUsage,
  type UsageDim,
  type UsageDrilldownDim,
  type UsageGroupBy,
  type UsageRange,
  type UsageScope,
} from '../api/queries'
import { t } from '../i18n'
import {
  TOKEN_KIND_COLORS,
  USAGE_SERIES_COLORS,
  defaultCustomDates,
  fmtApproxMoney,
  fmtHitPct,
  fmtInt,
  fmtMoneyValue,
  fmtTokens,
  fmtTrendBucketRange,
  hitBadgeTone,
  sortUsageRows,
  splitPercents,
  trendAxisLabelSet,
  type UsageSortDir,
  type UsageSortKey,
} from '../lib/usage'
import { cx } from '../lib/util'
import { Badge, Blank, Button, Card, Empty, ErrorState, OrBlank, Segmented, Skeleton, Tip } from '../ui/base'
import { ModelPricingDrawer, TokenMixStrip, ToolMark, UsageDetailDrawer, displayUsageRole } from '../app/UsageDrawers'
import { useOpenSession, useParamPage } from '../app/nav'
import { UsageQuotaSection } from '../app/UsageQuota'
import { UsageSubagentsSection } from '../app/UsageSubagents'

type ChartMetric = 'cost' | 'total' | 'fresh' | 'reqs'
type WasteMode = 'cold' | 'fat'

const RANGES: UsageRange[] = ['today', '7d', '30d', '90d', 'month', 'all', 'custom']
const SCOPES: UsageScope[] = ['all', 'main', 'subagent']
const DIMS: UsageDim[] = ['device', 'harness', 'device_harness', 'model', 'project', 'req', 'role', 'session']
const SESSION_PAGE_SIZE = 30

function SelectBox({
  value,
  onChange,
  label,
  children,
}: {
  value: string
  onChange: (v: string) => void
  label: string
  children: React.ReactNode
}) {
  return (
    <div className="relative inline-flex max-w-full items-center">
      <select
        aria-label={label}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="h-8 max-w-[190px] appearance-none truncate rounded-lg border border-line bg-surface pr-7 pl-2.5 text-[12.5px] text-fg shadow-xs transition-colors hover:border-line-strong focus:border-accent focus:ring-3 focus:ring-[var(--ring)] focus:outline-none"
      >
        {children}
      </select>
      <ChevronDown className="pointer-events-none absolute right-2 size-3.5 text-fg-3" />
    </div>
  )
}

// ---------- 中部左栏：消耗趋势堆叠柱图 ----------

function TrendPanel({
  trend,
  currency,
  metric,
  onMetric,
  groupBy,
  onGroupBy,
}: {
  trend: Schemas['UsageTrend']
  currency: string
  metric: ChartMetric
  onMetric: (m: ChartMetric) => void
  groupBy: UsageGroupBy
  onGroupBy: (g: UsageGroupBy) => void
}) {
  const U = t.usage
  const stageRef = useRef<HTMLDivElement | null>(null)
  const [stageW, setStageW] = useState(560)
  const [hover, setHover] = useState<{ idx: number; x: number; y: number } | null>(null)

  useEffect(() => {
    const el = stageRef.current
    if (!el || typeof ResizeObserver === 'undefined') return
    const update = () => {
      const w = Math.floor(el.clientWidth)
      if (w > 120) setStageW(w)
    }
    update()
    const ro = new ResizeObserver(update)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const series = trend.series ?? []
  const buckets = trend.buckets ?? []
  const isTokenKind = groupBy === 'token_kind'
  const unstackedReqs = isTokenKind && metric === 'reqs'

  const seriesLabel = (s: Schemas['UsageTrendSeries']) => {
    if (groupBy === 'role') return displayUsageRole(s.key, s.label)
    if (isTokenKind) return U.tokenKind[s.key] ?? s.label
    return s.label
  }

  const colorMap = useMemo(() => {
    const m = new Map<string, string>()
    series.forEach((s, i) => {
      if (isTokenKind && TOKEN_KIND_COLORS[s.key]) {
        m.set(s.key, TOKEN_KIND_COLORS[s.key])
      } else {
        m.set(s.key, USAGE_SERIES_COLORS[i % USAGE_SERIES_COLORS.length])
      }
    })
    return m
  }, [series, isTokenKind])

  const segValue = (seg: Schemas['UsageTrendSegment']): number => {
    if (metric === 'cost') return seg.cost ?? 0
    if (metric === 'total') return seg.total_tokens
    if (metric === 'fresh') return seg.fresh_tokens
    return seg.requests
  }
  const bucketTotal = (b: Schemas['UsageTrendBucket']): number => {
    if (metric === 'cost') return b.cost ?? 0
    if (metric === 'total') return b.total_tokens
    if (metric === 'fresh') return b.fresh_tokens
    return b.requests
  }
  const seriesTotal = (s: Schemas['UsageTrendSeries']): number => {
    if (metric === 'cost') return s.cost ?? 0
    if (metric === 'total') return s.total_tokens
    if (metric === 'fresh') return s.fresh_tokens
    return s.requests
  }

  const maxVal = Math.max(1e-6, ...buckets.map(bucketTotal)) * 1.15
  const svgW = Math.max(280, stageW)
  const svgH = 196
  const padL = 50
  const padR = 10
  const padT = 10
  const padB = 24
  const plotW = Math.max(80, svgW - padL - padR)
  const plotH = svgH - padT - padB
  const stepX = buckets.length > 0 ? plotW / buckets.length : plotW
  const barW = Math.min(38, Math.max(6, stepX * 0.52))
  const labelIndices = trendAxisLabelSet(buckets.length, svgW < 420 ? 5 : 8)

  const fmtAxis = (v: number) => {
    if (metric === 'cost') {
      if (v <= 0) return `${currency}0`
      if (v < 1) return `${currency}${v.toFixed(2)}`
      return `${currency}${v >= 100 ? Math.round(v) : v.toFixed(1).replace(/\.0$/, '')}`
    }
    if (metric === 'total' || metric === 'fresh') return fmtTokens(Math.round(v))
    return String(Math.round(v))
  }

  const fmtTipVal = (v: number) => {
    if (metric === 'cost') return fmtApproxMoney(v, currency)
    if (metric === 'total' || metric === 'fresh') return fmtTokens(Math.round(v))
    return U.trend.reqsVal(Math.round(v))
  }

  const hasData = buckets.some((b) => bucketTotal(b) > 0)
  const hoveredBucket = hover != null ? buckets[hover.idx] : null

  return (
    <Card className="flex flex-col p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <h2 className="font-display text-[15.5px] font-semibold text-fg">{U.trend.title}</h2>
        <div className="flex flex-wrap items-center gap-1.5">
          <Segmented<ChartMetric>
            size="sm"
            value={metric}
            onChange={onMetric}
            options={[
              { value: 'cost', label: U.trend.metric.cost },
              { value: 'total', label: U.trend.metric.total },
              { value: 'fresh', label: U.trend.metric.fresh },
              { value: 'reqs', label: U.trend.metric.reqs },
            ]}
          />
          <Segmented<UsageGroupBy>
            size="sm"
            value={groupBy}
            onChange={onGroupBy}
            options={[
              { value: 'device', label: U.trend.group.device },
              { value: 'harness', label: U.trend.group.harness },
              { value: 'model', label: U.trend.group.model },
              { value: 'project', label: U.trend.group.project },
              { value: 'role', label: U.trend.group.role },
              { value: 'token_kind', label: U.trend.group.token_kind },
            ]}
          />
        </div>
      </div>

      <div ref={stageRef} className="relative h-[196px] w-full flex-1">
        {!hasData ? (
          <div className="flex h-full items-center justify-center text-sm text-fg-3">{U.trend.empty}</div>
        ) : (
          <svg className="block size-full overflow-visible" viewBox={`0 0 ${svgW} ${svgH}`} role="img" aria-label={U.trend.title}>
            {/* 网格线与纵轴 */}
            {[0, 1, 2, 3, 4].map((i) => {
              const y = padT + (plotH * i) / 4
              const tickVal = maxVal * (1 - i / 4)
              return (
                <g key={i}>
                  <line
                    x1={padL}
                    y1={y}
                    x2={svgW - padR}
                    y2={y}
                    stroke="var(--line)"
                    strokeDasharray={i === 4 ? undefined : '3 3'}
                  />
                  <text x={padL - 8} y={y + 4} textAnchor="end" fontSize="10.5" fill="var(--fg-3)" className="tabular">
                    {fmtAxis(tickVal)}
                  </text>
                </g>
              )
            })}

            {/* 悬停列背景 */}
            {hover != null && (
              <rect
                x={padL + stepX * hover.idx}
                y={padT}
                width={stepX}
                height={plotH}
                fill="currentColor"
                className="text-fg/[0.045]"
                pointerEvents="none"
              />
            )}

            {/* 堆叠柱 */}
            {buckets.map((b, bi) => {
              const cxPos = padL + stepX * bi + stepX / 2
              const x = cxPos - barW / 2
              let yCursor = padT + plotH
              const segs = unstackedReqs ? [] : (b.segments ?? []).filter((sg) => segValue(sg) > 0)
              return (
                <g key={b.start_ms}>
                  {unstackedReqs ? (
                    b.requests > 0 && (
                      <rect
                        x={x}
                        y={padT + plotH - Math.max(1.5, (b.requests / maxVal) * plotH)}
                        width={barW}
                        height={Math.max(1.5, (b.requests / maxVal) * plotH)}
                        rx={3}
                        fill={USAGE_SERIES_COLORS[0]}
                      />
                    )
                  ) : (
                    segs.map((sg, si) => {
                      const val = segValue(sg)
                      const h = Math.max(1.5, (val / maxVal) * plotH)
                      yCursor -= h
                      return (
                        <rect
                          key={sg.key}
                          x={x}
                          y={yCursor}
                          width={barW}
                          height={h}
                          rx={si === segs.length - 1 ? 3 : 0}
                          fill={colorMap.get(sg.key) ?? USAGE_SERIES_COLORS[0]}
                        />
                      )
                    })
                  )}
                  {labelIndices.has(bi) && (
                    <text x={cxPos} y={svgH - 6} textAnchor="middle" fontSize="10.5" fill="var(--fg-3)" className="tabular">
                      {b.label}
                    </text>
                  )}
                  <rect
                    x={padL + stepX * bi}
                    y={padT}
                    width={stepX}
                    height={plotH}
                    fill="transparent"
                    className="cursor-pointer"
                    onMouseMove={(e) => setHover({ idx: bi, x: e.clientX, y: e.clientY })}
                    onMouseLeave={() => setHover(null)}
                  />
                </g>
              )
            })}
          </svg>
        )}

        {/* 悬停浮窗 */}
        {hover != null && hoveredBucket && (
          <div
            className="pointer-events-none fixed z-50 min-w-[196px] rounded-xl bg-fg px-3 py-2 text-xs leading-relaxed text-bg shadow-pop tabular"
            style={{
              left: Math.min(hover.x + 14, (typeof window !== 'undefined' ? window.innerWidth : 1200) - 230),
              top: Math.max(12, hover.y - 24),
            }}
          >
            <div className="mb-1 flex items-center justify-between gap-3 border-b border-bg/20 pb-1 font-semibold">
              <span>{fmtTrendBucketRange(hoveredBucket.start_ms, hoveredBucket.end_ms, trend.granularity, hoveredBucket.label)}</span>
              <span>{fmtTipVal(bucketTotal(hoveredBucket))}</span>
            </div>
            {!unstackedReqs && (
              <div className="space-y-0.5">
                {(hoveredBucket.segments ?? [])
                  .filter((sg) => segValue(sg) > 0)
                  .map((sg) => {
                    const s = series.find((x) => x.key === sg.key)
                    return (
                      <div key={sg.key} className="flex items-center justify-between gap-3">
                        <span className="inline-flex min-w-0 items-center gap-1.5">
                          <span className="size-2 shrink-0 rounded-[2px]" style={{ background: colorMap.get(sg.key) }} />
                          <span className="max-w-[128px] truncate">{s ? seriesLabel(s) : sg.key}</span>
                        </span>
                        <span className="shrink-0">{fmtTipVal(segValue(sg))}</span>
                      </div>
                    )
                  })}
              </div>
            )}
          </div>
        )}
      </div>

      {/* 图例 */}
      {unstackedReqs ? (
        <div className="mt-2.5 flex items-center border-t border-line pt-2.5 text-xs text-fg-3">{U.trend.reqsNoSplit}</div>
      ) : (
        series.length > 0 && (
          <div className="mt-2.5 flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t border-line pt-2.5 text-xs text-fg-2">
            {series.slice(0, 6).map((s) => {
              const val = seriesTotal(s)
              const vText =
                metric === 'cost'
                  ? s.cost != null
                    ? fmtApproxMoney(s.cost, currency)
                    : U.unpriced
                  : metric === 'total' || metric === 'fresh'
                    ? fmtTokens(val)
                    : U.trend.reqsVal(val)
              return (
                <span key={s.key} className="inline-flex max-w-full items-center gap-1.5">
                  <span className="size-2 shrink-0 rounded-[2.5px]" style={{ background: colorMap.get(s.key) }} />
                  <span className="max-w-[150px] truncate">{seriesLabel(s)}</span>
                  <span className="text-[11.5px] text-fg-3 tabular">{vText}</span>
                </span>
              )
            })}
          </div>
        )
      )}
    </Card>
  )
}

// ---------- 中部右栏：浪费速览（缓存未命中 / 胖上下文） ----------

function WastePanel({
  waste,
  currency,
  mode,
  onMode,
}: {
  waste: Schemas['UsageWaste']
  currency: string
  mode: WasteMode
  onMode: (m: WasteMode) => void
}) {
  const U = t.usage
  const openSession = useOpenSession()
  const coldList = (waste.cold_sessions ?? []).slice(0, 5)
  const fatList = (waste.fat_sessions ?? []).slice(0, 5)
  const topCauseLabel = waste.cold_summary.top_cause ? U.waste.cause[waste.cold_summary.top_cause] ?? '' : ''

  return (
    <Card className="flex flex-col p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <h2 className="font-display text-[15.5px] font-semibold text-fg">{U.waste.title}</h2>
        <Segmented<WasteMode>
          size="sm"
          value={mode}
          onChange={onMode}
          options={[
            { value: 'cold', label: U.waste.mode.cold },
            { value: 'fat', label: U.waste.mode.fat },
          ]}
        />
      </div>

      {mode === 'cold' ? (
        <>
          <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-surface-2 px-2.5 py-1.5 text-xs text-fg-2 tabular">
            <span>{U.waste.coldSummary(waste.cold_summary.total_colds, topCauseLabel)}</span>
            {waste.cold_summary.estimated_extra_cost != null ? (
              <strong className="font-semibold text-reply">
                {U.waste.coldExtra(fmtApproxMoney(waste.cold_summary.estimated_extra_cost, currency))}
              </strong>
            ) : waste.cold_summary.total_colds > 0 ? (
              <span className="font-medium text-wait">{U.unpriced}</span>
            ) : null}
          </div>
          {coldList.length === 0 ? (
            <div className="flex flex-1 items-center justify-center py-8 text-sm text-fg-3">{U.waste.coldEmpty}</div>
          ) : (
            <div className="space-y-1.5">
              {coldList.map((r) => {
                const causeTone = r.top_cause === 'idle' ? 'reply' : r.top_cause === 'compact' ? 'wait' : r.top_cause === 'model' ? 'accent' : 'neutral'
                return (
                  <button
                    key={r.session_key}
                    type="button"
                    onClick={() => openSession(r.session_key)}
                    className="grid h-[54px] w-full grid-cols-[minmax(0,1fr)_auto] items-center gap-2.5 rounded-xl border border-line bg-surface-2 px-2.5 text-left transition-colors hover:border-line-strong hover:bg-hover"
                  >
                    <div className="min-w-0">
                      <Tip truncated content={r.title}>
                        <div className="truncate text-[13px] font-medium text-fg">{r.title}</div>
                      </Tip>
                      <div className="mt-0.5 flex items-center gap-1.5 overflow-hidden text-[11.5px] text-fg-3 tabular">
                        <Badge tone={causeTone} className="shrink-0 text-[11px]">
                          {U.waste.cause[r.top_cause] ?? U.waste.cause.other}
                        </Badge>
                        {r.device_name && <span className="truncate font-mono">{r.device_name}</span>}
                        <span className="shrink-0">·</span>
                        <span className="shrink-0">{U.waste.coldRecompute(fmtTokens(r.cold_tokens))}</span>
                      </div>
                    </div>
                    <div className="text-right whitespace-nowrap tabular">
                      <div className={cx('text-[13px] font-semibold', r.priced ? 'text-reply' : 'text-wait')}>
                        {r.priced && r.extra_cost != null ? fmtApproxMoney(r.extra_cost, currency) : U.unpriced}
                      </div>
                      <div className="text-[11px] text-fg-3">{U.waste.coldTimes(r.colds)}</div>
                    </div>
                  </button>
                )
              })}
            </div>
          )}
        </>
      ) : (
        <>
          <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-surface-2 px-2.5 py-1.5 text-xs text-fg-2">
            <span>{U.waste.fatSummaryLeft}</span>
            <span className="text-fg-3">{U.waste.fatSummaryRight}</span>
          </div>
          {fatList.length === 0 ? (
            <div className="flex flex-1 items-center justify-center py-8 text-sm text-fg-3">{U.waste.fatEmpty}</div>
          ) : (
            <div className="space-y-1.5">
              {fatList.map((r) => (
                <button
                  key={r.session_key}
                  type="button"
                  onClick={() => openSession(r.session_key)}
                  className="grid h-[54px] w-full grid-cols-[minmax(0,1fr)_auto] items-center gap-2.5 rounded-xl border border-line bg-surface-2 px-2.5 text-left transition-colors hover:border-line-strong hover:bg-hover"
                >
                  <div className="min-w-0">
                    <Tip truncated content={r.title}>
                      <div className="truncate text-[13px] font-medium text-fg">{r.title}</div>
                    </Tip>
                    <div className="mt-0.5 flex items-center gap-1.5 overflow-hidden text-[11.5px] text-fg-3 tabular">
                      {r.req_code && (
                        <span className="shrink-0 rounded border border-line bg-surface px-1.5 py-px font-mono text-[11px] font-medium text-accent">
                          {r.req_code}
                        </span>
                      )}
                      {r.advice && (
                        <Badge tone={r.advice === 'split' ? 'reply' : 'wait'} className="shrink-0 text-[11px]">
                          {U.waste.fatAdvice[r.advice]}
                        </Badge>
                      )}
                      <span className="truncate">{r.harness}</span>
                    </div>
                  </div>
                  <div className="text-right whitespace-nowrap tabular">
                    <div className="text-[13px] font-semibold text-fg">{fmtTokens(r.avg_context)}</div>
                    <div className="text-[11px] text-fg-3">
                      {U.waste.fatReqs(
                        r.requests,
                        r.priced && r.estimated_cost != null ? fmtApproxMoney(r.estimated_cost, currency) : U.unpriced,
                      )}
                    </div>
                  </div>
                </button>
              ))}
            </div>
          )}
        </>
      )}
    </Card>
  )
}

// ---------- 下部全宽：8 维归因与列头排序表 ----------

function SortHeader({
  label,
  col,
  sortKey,
  sortDir,
  onSort,
}: {
  label: string
  col: UsageSortKey
  sortKey: UsageSortKey
  sortDir: UsageSortDir
  onSort: (k: UsageSortKey) => void
}) {
  const active = sortKey === col
  return (
    <th
      aria-sort={active ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}
      className="px-2.5 py-2.5 text-right font-medium whitespace-nowrap"
    >
      <button
        type="button"
        onClick={() => onSort(col)}
        className={cx(
          'group inline-flex items-center justify-end gap-1 rounded px-1 py-0.5 transition-colors hover:bg-hover hover:text-fg',
          active ? 'font-semibold text-accent' : 'text-fg-3',
        )}
      >
        <span>{label}</span>
        {active ? (
          sortDir === 'asc' ? (
            <ArrowUp className="size-3 shrink-0" />
          ) : (
            <ArrowDown className="size-3 shrink-0" />
          )
        ) : (
          <ArrowUpDown className="size-3 shrink-0 opacity-40 transition-opacity group-hover:opacity-90" />
        )}
      </button>
    </th>
  )
}

function DimensionTable({
  dimensions,
  dim,
  onDim,
  currency,
  selectedKey,
  onSelect,
  sortKey,
  sortDir,
  onSort,
  onToggleDir,
  sessionVisible,
  onShowMoreSessions,
}: {
  dimensions: Schemas['UsageDimensions']
  dim: UsageDim
  onDim: (d: UsageDim) => void
  currency: string
  selectedKey: string | null
  onSelect: (dim: UsageDrilldownDim, key: string) => void
  sortKey: UsageSortKey
  sortDir: UsageSortDir
  onSort: (k: UsageSortKey) => void
  onToggleDir: () => void
  sessionVisible: number
  onShowMoreSessions: () => void
}) {
  const U = t.usage
  const openSession = useOpenSession()
  const isSession = dim === 'session'

  const aggRows = useMemo(
    () => (isSession ? [] : sortUsageRows(dimensions[dim] ?? [], sortKey, sortDir)),
    [dimensions, dim, isSession, sortKey, sortDir],
  )
  const sortedSessions = useMemo(
    () => (isSession ? sortUsageRows(dimensions.session ?? [], sortKey, sortDir) : []),
    [dimensions.session, isSession, sortKey, sortDir],
  )
  const shownSessions = isSession ? sortedSessions.slice(0, sessionVisible) : []

  const sortOptions: { value: UsageSortKey; label: string }[] = [
    { value: 'cost', label: U.dim.colCost },
    { value: 'total', label: U.dim.colTotal },
    { value: 'fresh', label: U.dim.colFresh },
    { value: 'input', label: U.dim.colInput },
    { value: 'output', label: U.dim.colOutput },
    { value: 'hit_rate', label: U.dim.colHit },
    { value: 'requests', label: U.dim.colReqs },
    { value: 'cold_starts', label: U.dim.colCold },
  ]

  const renderDimName = (r: Schemas['UsageDimRow']) => {
    if (dim === 'device') {
      return (
        <div className="flex min-w-0 items-center gap-2">
          <span className={cx('size-[7px] shrink-0 rounded-full', r.online ? 'bg-run' : 'bg-fg-3/45')} />
          <Tip truncated content={r.label}>
            <span className="truncate font-mono font-medium text-fg">{r.label}</span>
          </Tip>
        </div>
      )
    }
    if (dim === 'harness') {
      return (
        <div className="flex min-w-0 items-center gap-2">
          <ToolMark tool={r.tool} />
          <span className="truncate font-medium text-fg">{r.label}</span>
          {r.profile && (
            <Badge tone="outline" mono className="shrink-0">
              {r.profile}
            </Badge>
          )}
        </div>
      )
    }
    if (dim === 'device_harness') {
      return (
        <div className="min-w-0">
          <div className="flex min-w-0 items-center gap-1.5">
            <span className={cx('size-[6px] shrink-0 rounded-full', r.online ? 'bg-run' : 'bg-fg-3/45')} />
            <Tip truncated content={r.label}>
              <span className="truncate font-mono text-[12.5px] font-medium text-fg">{r.label}</span>
            </Tip>
          </div>
          <div className="mt-0.5 flex min-w-0 items-center gap-1.5 text-[11.5px] text-fg-3">
            <ToolMark tool={r.tool} className="size-[18px]" />
            <span className="truncate">{r.sub_label || r.tool}</span>
            {r.profile && (
              <Badge tone="outline" mono className="shrink-0 text-[10.5px]">
                {r.profile}
              </Badge>
            )}
          </div>
        </div>
      )
    }
    if (dim === 'model') {
      return (
        <div className="flex min-w-0 items-center gap-2">
          <Tip truncated content={r.label}>
            <span className="truncate font-mono font-medium text-fg">{r.label}</span>
          </Tip>
          {!r.priced && (
            <Badge tone="wait" className="shrink-0">
              {U.unpriced}
            </Badge>
          )}
        </div>
      )
    }
    if (dim === 'req') {
      return (
        <div className="flex min-w-0 items-center gap-2">
          {r.sub_label && (
            <span className="shrink-0 rounded border border-line bg-surface-2 px-1.5 py-px font-mono text-[11px] font-medium text-accent">
              {r.sub_label}
            </span>
          )}
          <Tip truncated content={r.label}>
            <span className="truncate font-medium text-fg">{r.label}</span>
          </Tip>
        </div>
      )
    }
    if (dim === 'role') {
      const lbl = displayUsageRole(r.key, r.label)
      return (
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate font-medium text-fg">{lbl}</span>
        </div>
      )
    }
    return (
      <div className="flex min-w-0 items-center gap-2">
        <Tip truncated content={r.label}>
          <span className="truncate font-medium text-fg">{r.label}</span>
        </Tip>
      </div>
    )
  }

  const renderSessionName = (s: Schemas['UsageSessionRow']) => (
    <div className="min-w-0">
      <div className="flex min-w-0 items-center gap-1.5">
        <ToolMark tool={s.tool} className="size-[19px]" />
        <Tip truncated content={s.title}>
          <span className="truncate font-medium text-fg">{s.title}</span>
        </Tip>
      </div>
      <div className="mt-0.5 flex items-center gap-1.5 overflow-hidden text-[11px] text-fg-3">
        {s.device_name && <span className="max-w-[96px] shrink-0 truncate font-mono">{s.device_name}</span>}
        <span className="max-w-[100px] min-w-0 truncate">{s.harness}</span>
        {(s.main_models?.length ?? 0) > 0 && (
          <Tip content={U.sub.mainModelsTip((s.main_models ?? []).join('、'))}>
            <span className="max-w-[170px] shrink-0 truncate font-mono text-[10.5px] text-fg-2">{s.main_models?.[0]}</span>
          </Tip>
        )}
        {s.role && (
          <Badge tone="outline" className="shrink-0 text-[10.5px]">
            {displayUsageRole(s.role, s.role_label)}
          </Badge>
        )}
        {s.req_code && (
          <span className="shrink-0 rounded border border-line bg-surface-2 px-1 py-px font-mono text-[10.5px] font-medium text-accent">
            {s.req_code}
          </span>
        )}
      </div>
    </div>
  )

  const renderCacheCell = (cw: number, cw1h: number, cr: number) => {
    const content = (
      <div className="leading-tight tabular">
        <div className="text-[12px] text-fg-2">{U.dim.writeShort(fmtTokens(cw))}</div>
        <div className="text-[11px] text-fg-3">{U.dim.readShort(fmtTokens(cr))}</div>
      </div>
    )
    if (cw1h > 0) {
      return <Tip content={U.kpi.cw1hHint(fmtTokens(cw1h))}>{content}</Tip>
    }
    return content
  }

  const renderFreshCell = (fresh: number, mainFresh: number, subFresh: number) => {
    if (subFresh <= 0) {
      return <span className="text-fg-2 tabular">{fmtTokens(fresh)}</span>
    }
    const sp = splitPercents(mainFresh, subFresh)
    return (
      <Tip content={U.dim.splitTip(sp.mainPct, sp.subPct)}>
        <div className="leading-tight tabular">
          <div className="text-fg-2">{fmtTokens(fresh)}</div>
          <div className="text-[11px] text-fg-3">{U.dim.subShort(sp.subPct)}</div>
        </div>
      </Tip>
    )
  }

  const renderCostCell = (priced: boolean, hasUnpriced: boolean, cost?: number | null) => {
    if (!priced || cost == null) return <Badge tone="wait">{U.unpriced}</Badge>
    return (
      <span className="inline-flex items-center gap-1">
        <span className="font-semibold text-fg">{fmtApproxMoney(cost, currency)}</span>
        {hasUnpriced && <Badge tone="wait">{U.hasUnpriced}</Badge>}
      </span>
    )
  }

  const isEmpty = isSession ? sortedSessions.length === 0 : aggRows.length === 0

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-line bg-surface-2 px-4 py-3">
        <div className="flex min-w-0 flex-wrap items-center gap-2.5">
          <h2 className="font-display text-[15.5px] font-semibold text-fg">{U.dim.title}</h2>
          <Segmented<UsageDim>
            size="sm"
            value={dim}
            onChange={onDim}
            options={DIMS.map((d) => ({ value: d, label: U.dim.tabs[d] }))}
          />
        </div>
        {isSession && sortedSessions.length > 0 && (
          <span className="text-[11.5px] text-fg-3 tabular">{U.dim.sessionCount(shownSessions.length, sortedSessions.length)}</span>
        )}
      </div>

      {/* 手机端排序栏 + 纵排卡片列表（390px 无横向溢出） */}
      <div className="md:hidden">
        {!isEmpty && (
          <div className="flex items-center justify-between gap-2 border-b border-line bg-sunken/35 px-3.5 py-2 text-xs">
            <div className="flex items-center gap-1.5">
              <span className="text-fg-3">{U.dim.sortBy}</span>
              <div className="relative inline-flex items-center">
                <select
                  aria-label={U.dim.sortBy}
                  value={sortKey}
                  onChange={(e) => onSort(e.target.value as UsageSortKey)}
                  className="h-7 appearance-none rounded-lg border border-line bg-surface pr-6 pl-2 text-xs font-medium text-fg focus:border-accent focus:outline-none"
                >
                  {sortOptions.map((o) => (
                    <option key={o.value} value={o.value}>
                      {o.label}
                    </option>
                  ))}
                </select>
                <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-fg-3" />
              </div>
            </div>
            <button
              type="button"
              onClick={onToggleDir}
              className="inline-flex h-7 items-center gap-1 rounded-lg border border-line bg-surface px-2 text-xs font-medium text-fg-2"
            >
              {sortDir === 'asc' ? <ArrowUp className="size-3 text-accent" /> : <ArrowDown className="size-3 text-accent" />}
              <span>{sortDir === 'asc' ? U.dim.sortAsc : U.dim.sortDesc}</span>
            </button>
          </div>
        )}
        {isEmpty ? (
          <div className="px-4 py-10 text-center text-sm text-fg-3">{U.dim.empty}</div>
        ) : isSession ? (
          <div className="divide-y divide-line">
            {shownSessions.map((s) => {
              const tone = hitBadgeTone(s.cache_hit_rate)
              return (
                <button
                  key={s.session_key}
                  type="button"
                  onClick={() => openSession(s.session_key)}
                  className="block w-full px-3.5 py-2.5 text-left transition-colors hover:bg-hover"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 flex-1">{renderSessionName(s)}</div>
                    <div className="flex shrink-0 items-center gap-1 whitespace-nowrap text-[13px] tabular">
                      {renderCostCell(s.priced, s.has_unpriced, s.estimated_cost)}
                      <ChevronRight className="size-3.5 text-fg-3" />
                    </div>
                  </div>
                  <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] text-fg-2 tabular">
                    <span className="font-medium text-fg">{U.detail.totalInline(fmtTokens(s.total_tokens))}</span>
                    <span className="text-fg-3">{U.detail.freshInline(fmtTokens(s.fresh_tokens))}</span>
                    <Badge tone={tone} className="text-[10.5px]">
                      {U.detail.hitInline(fmtHitPct(s.cache_hit_rate))}
                    </Badge>
                    <span className="text-fg-3">{U.dim.times(s.requests)}</span>
                    {s.cold_starts > 0 && <span className="text-fg-3">{U.detail.coldInline(s.cold_starts)}</span>}
                  </div>
                  <div className="mt-1 truncate text-[11px] text-fg-3 tabular">
                    {U.detail.inOutInline(fmtTokens(s.input_tokens), fmtTokens(s.output_tokens))} · {U.detail.cacheInline(fmtTokens(s.cache_write_tokens), fmtTokens(s.cache_read_tokens))}
                  </div>
                </button>
              )
            })}
          </div>
        ) : (
          <div className="divide-y divide-line">
            {aggRows.map((r) => {
              const tone = hitBadgeTone(r.cache_hit_rate)
              const selected = selectedKey === r.key
              return (
                <button
                  key={r.key}
                  type="button"
                  onClick={() => onSelect(dim, r.key)}
                  className={cx('block w-full px-3.5 py-2.5 text-left transition-colors', selected ? 'bg-accent-soft/65' : 'hover:bg-hover')}
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0 flex-1">{renderDimName(r)}</div>
                    <div className="flex shrink-0 items-center gap-1 whitespace-nowrap text-[13px] tabular">
                      {renderCostCell(r.priced, r.has_unpriced, r.estimated_cost)}
                      <ChevronRight className="size-3.5 text-fg-3" />
                    </div>
                  </div>
                  <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] text-fg-2 tabular">
                    <span className="font-medium text-fg">{U.detail.totalInline(fmtTokens(r.total_tokens))}</span>
                    <span className="text-fg-3">{U.detail.freshInline(fmtTokens(r.fresh_tokens))}</span>
                    <Badge tone={tone} className="text-[10.5px]">
                      {U.detail.hitInline(fmtHitPct(r.cache_hit_rate))}
                    </Badge>
                    <span className="text-fg-3">{U.dim.times(r.requests)}</span>
                    {r.cold_starts > 0 && <span className="text-fg-3">{U.detail.coldInline(r.cold_starts)}</span>}
                  </div>
                  <div className="mt-1 truncate text-[11px] text-fg-3 tabular">
                    {U.detail.inOutInline(fmtTokens(r.input_tokens), fmtTokens(r.output_tokens))} · {U.detail.cacheInline(fmtTokens(r.cache_write_tokens), fmtTokens(r.cache_read_tokens))}
                  </div>
                </button>
              )
            })}
          </div>
        )}
      </div>

      {/* 桌面端完整多列可排序表格 */}
      <div className="hidden overflow-x-auto md:block">
        <table className="w-full min-w-[900px] border-collapse text-[12.5px]">
          <thead>
            <tr className="border-b border-line bg-sunken/45 text-left text-[11.5px] font-medium text-fg-3">
              <th className="px-3.5 py-2.5 font-medium">{U.dim.tabs[dim]}</th>
              <SortHeader label={U.dim.colTotal} col="total" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <SortHeader label={U.dim.colFresh} col="fresh" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <SortHeader label={U.dim.colInput} col="input" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <SortHeader label={U.dim.colOutput} col="output" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <th className="px-2.5 py-2.5 text-right font-medium whitespace-nowrap">{U.dim.colCacheRW}</th>
              <SortHeader label={U.dim.colHit} col="hit_rate" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <SortHeader label={U.dim.colCost} col="cost" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <SortHeader label={U.dim.colReqs} col="requests" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <SortHeader label={U.dim.colCold} col="cold_starts" sortKey={sortKey} sortDir={sortDir} onSort={onSort} />
              <th className="w-7 px-2 py-2.5" />
            </tr>
          </thead>
          <tbody>
            {isEmpty ? (
              <tr>
                <td colSpan={11} className="h-[76px] text-center text-sm text-fg-3">
                  {U.dim.empty}
                </td>
              </tr>
            ) : isSession ? (
              shownSessions.map((s) => {
                const tone = hitBadgeTone(s.cache_hit_rate)
                return (
                  <tr
                    key={s.session_key}
                    onClick={() => openSession(s.session_key)}
                    className="cursor-pointer border-b border-line transition-colors last:border-b-0 hover:bg-hover"
                  >
                    <td className="h-[56px] max-w-[270px] px-3.5">{renderSessionName(s)}</td>
                    <td className="h-[56px] px-2.5 text-right font-semibold whitespace-nowrap text-fg tabular">{fmtTokens(s.total_tokens)}</td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap">
                      {renderFreshCell(s.fresh_tokens, s.main_fresh_tokens, s.sub_fresh_tokens)}
                    </td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{fmtTokens(s.input_tokens)}</td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{fmtTokens(s.output_tokens)}</td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap">
                      {renderCacheCell(s.cache_write_tokens, s.cache_write_1h_tokens, s.cache_read_tokens)}
                    </td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap">
                      <Badge tone={tone} className="tabular">
                        <OrBlank v={fmtHitPct(s.cache_hit_rate)} />
                      </Badge>
                    </td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap tabular">
                      {renderCostCell(s.priced, s.has_unpriced, s.estimated_cost)}
                    </td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{fmtInt(s.requests)}</td>
                    <td className="h-[56px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{U.dim.times(s.cold_starts)}</td>
                    <td className="h-[56px] w-7 px-2 text-right text-fg-3">
                      <ChevronRight className="inline size-3.5" />
                    </td>
                  </tr>
                )
              })
            ) : (
              aggRows.map((r) => {
                const tone = hitBadgeTone(r.cache_hit_rate)
                const selected = selectedKey === r.key
                return (
                  <tr
                    key={r.key}
                    onClick={() => onSelect(dim, r.key)}
                    className={cx(
                      'cursor-pointer border-b border-line transition-colors last:border-b-0',
                      selected ? 'bg-accent-soft/65' : 'hover:bg-hover',
                    )}
                  >
                    <td className="h-[52px] max-w-[240px] px-3.5">{renderDimName(r)}</td>
                    <td className="h-[52px] px-2.5 text-right font-semibold whitespace-nowrap text-fg tabular">{fmtTokens(r.total_tokens)}</td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap">
                      {renderFreshCell(r.fresh_tokens, r.main_fresh_tokens, r.sub_fresh_tokens)}
                    </td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{fmtTokens(r.input_tokens)}</td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{fmtTokens(r.output_tokens)}</td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap">
                      {renderCacheCell(r.cache_write_tokens, r.cache_write_1h_tokens, r.cache_read_tokens)}
                    </td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap">
                      <Badge tone={tone} className="tabular">
                        <OrBlank v={fmtHitPct(r.cache_hit_rate)} />
                      </Badge>
                    </td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap tabular">
                      {renderCostCell(r.priced, r.has_unpriced, r.estimated_cost)}
                    </td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{fmtInt(r.requests)}</td>
                    <td className="h-[52px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">{U.dim.times(r.cold_starts)}</td>
                    <td className="h-[52px] w-7 px-2 text-right text-fg-3">
                      <ChevronRight className="inline size-3.5" />
                    </td>
                  </tr>
                )
              })
            )}
          </tbody>
        </table>
      </div>

      {/* 会话维度「展开更多」底栏 */}
      {isSession && sortedSessions.length > shownSessions.length && (
        <div className="flex items-center justify-center gap-3 border-t border-line bg-surface-2/60 px-4 py-2.5">
          <span className="text-xs text-fg-3 tabular">{U.dim.sessionCount(shownSessions.length, sortedSessions.length)}</span>
          <Button size="sm" variant="secondary" onClick={onShowMoreSessions}>
            {U.dim.showMore}
          </Button>
        </div>
      )}
    </Card>
  )
}

// ---------- 用量主页面（方案 B：单页全览看板 + 双抽屉） ----------

export default function UsagePage() {
  const U = t.usage
  const [searchParams] = useSearchParams()
  const [range, setRange] = useState<UsageRange>(() => {
    const r = searchParams.get('range') as UsageRange | null
    return r && RANGES.includes(r) ? r : '7d'
  })
  const [customDates, setCustomDates] = useState(() => defaultCustomDates())
  const [deviceId, setDeviceId] = useState('')
  const [harness, setHarness] = useState('')
  const [model, setModel] = useState('')
  // 用量跟范围走（R-510）：去掉页内项目筛选，单项目范围直接用项目参数
  const scopeQ = useScope().query
  const projectId = scopeQ.project_id ?? ''
  const spaceId = scopeQ.space_id ?? ''
  const [role, setRole] = useState('')
  const [scope, setScope] = useState<UsageScope>('all')
  const [chartMetric, setChartMetric] = useState<ChartMetric>('cost')
  const [chartGroup, setChartGroup] = useState<UsageGroupBy>('harness')
  const [wasteMode, setWasteMode] = useState<WasteMode>('cold')
  const [dim, setDim] = useState<UsageDim>('device')
  const [sortKey, setSortKey] = useState<UsageSortKey>('cost')
  const [sortDir, setSortDir] = useState<UsageSortDir>('desc')
  const [sessionVisible, setSessionVisible] = useState(SESSION_PAGE_SIZE)

  // 定价、归因明细接进网址（?pricing=、?ud=维度:键，R-510）：手机上是全屏页，浏览器返回键能关
  const [pricingP, openPricing, closePricing] = useParamPage('pricing')
  const pricingOpen = pricingP === '1'
  const setPricingOpen = (open: boolean) => (open ? openPricing() : closePricing())
  const [udP, openUd, closeUd] = useParamPage('ud')
  const detail = useMemo(() => {
    const i = udP ? udP.indexOf(':') : -1
    return udP && i > 0 ? { dim: udP.slice(0, i) as UsageDrilldownDim, key: udP.slice(i + 1) } : null
  }, [udP])
  const setDetail = (d: { dim: UsageDrilldownDim; key: string } | null) => (d ? openUd(`${d.dim}:${d.key}`) : closeUd())

  const filterParams = useMemo(
    () => ({
      range,
      from: range === 'custom' ? customDates.from : undefined,
      to: range === 'custom' ? customDates.to : undefined,
      device_id: deviceId || undefined,
      harness: harness || undefined,
      model: model || undefined,
      project_id: projectId || undefined,
      space_id: spaceId || undefined,
      role: role || undefined,
      scope,
    }),
    [range, customDates.from, customDates.to, deviceId, harness, model, projectId, spaceId, role, scope],
  )

  useEffect(() => {
    setSessionVisible(SESSION_PAGE_SIZE)
  }, [filterParams, dim])

  const q = useUsage({ ...filterParams, group_by: chartGroup })
  const d = q.data
  const cur = d?.currency || '$'
  const dirty = range !== '7d' || !!deviceId || !!harness || !!model || !!role || scope !== 'all'

  const resetFilters = () => {
    setRange('7d')
    setDeviceId('')
    setHarness('')
    setModel('')
    setRole('')
    setScope('all')
  }

  const handleSort = (col: UsageSortKey) => {
    if (col === sortKey) {
      setSortDir((prev) => (prev === 'desc' ? 'asc' : 'desc'))
    } else {
      setSortKey(col)
      setSortDir('desc')
    }
  }

  const ov = d?.overview
  const hitTone = hitBadgeTone(ov?.cache_hit_rate)
  const unpricedCount = d?.unpriced_models_count ?? 0

  return (
    <div className="space-y-3">
      {/* 页头：标题 + 统计范围口径 + 右上角模型定价按钮 */}
      <header className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h1 className="font-display text-[24px] font-semibold tracking-wide text-fg lg:text-[26px]">{U.title}</h1>
          <span className="text-[12.5px] text-fg-3">{U.scope}</span>
        </div>
        <div className="flex items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            data-usage-pricing-btn=""
            icon={<CircleDollarSign className="size-3.5 text-fg-2" />}
            onClick={() => {
              setDetail(null)
              setPricingOpen(true)
            }}
          >
            <span>{U.pricingBtn}</span>
            {unpricedCount > 0 && (
              <Tip content={U.pricingAlert(unpricedCount)}>
                <span className="inline-flex items-center gap-1 rounded-full bg-wait-soft px-1.5 py-px text-[11px] font-semibold text-wait tabular">
                  <span className="size-1.5 rounded-full bg-wait" />
                  {unpricedCount}
                </span>
              </Tip>
            )}
          </Button>
        </div>
      </header>

      {/* 全局筛选栏 */}
      <div className="flex flex-wrap items-center gap-2">
        <Segmented<UsageRange>
          size="sm"
          value={range}
          onChange={setRange}
          options={RANGES.map((r) => ({ value: r, label: U.range[r] }))}
        />
        {range === 'custom' && (
          <div className="flex flex-wrap items-center gap-1.5">
            <input
              type="date"
              aria-label={U.customFrom}
              value={customDates.from}
              max={customDates.to}
              onChange={(e) => e.target.value && setCustomDates((prev) => ({ ...prev, from: e.target.value }))}
              className="h-8 rounded-lg border border-line bg-surface px-2 text-xs text-fg shadow-xs focus:border-accent focus:outline-none"
            />
            <span className="text-xs text-fg-3">–</span>
            <input
              type="date"
              aria-label={U.customTo}
              value={customDates.to}
              min={customDates.from}
              onChange={(e) => e.target.value && setCustomDates((prev) => ({ ...prev, to: e.target.value }))}
              className="h-8 rounded-lg border border-line bg-surface px-2 text-xs text-fg shadow-xs focus:border-accent focus:outline-none"
            />
          </div>
        )}
        <SelectBox value={deviceId} onChange={setDeviceId} label={U.allDevices}>
          <option value="">{U.allDevices}</option>
          {(d?.facets.devices ?? []).map((dev) => (
            <option key={dev.id} value={dev.id}>
              {dev.name}
            </option>
          ))}
        </SelectBox>
        <SelectBox value={harness} onChange={setHarness} label={U.allHarnesses}>
          <option value="">{U.allHarnesses}</option>
          {(d?.facets.harnesses ?? []).map((h) => (
            <option key={h.key} value={h.key}>
              {h.label}
            </option>
          ))}
        </SelectBox>
        <SelectBox value={model} onChange={setModel} label={U.allModels}>
          <option value="">{U.allModels}</option>
          {(d?.facets.models ?? []).map((m) => (
            <option key={m} value={m}>
              {m}
            </option>
          ))}
        </SelectBox>
        <SelectBox value={role} onChange={setRole} label={U.allRoles}>
          <option value="">{U.allRoles}</option>
          {(d?.facets.roles ?? []).map((rl) => (
            <option key={rl.key} value={rl.key}>
              {displayUsageRole(rl.key, rl.label)}
            </option>
          ))}
        </SelectBox>
        <Segmented<UsageScope>
          size="sm"
          value={scope}
          onChange={setScope}
          options={SCOPES.map((s) => ({ value: s, label: U.scopeFilter[s] }))}
        />
        {dirty && (
          <Button size="sm" variant="ghost" onClick={resetFilters}>
            {U.resetFilters}
          </Button>
        )}
      </div>

      {q.isPending && !d ? (
        <div className="space-y-3.5">
          <Skeleton className="h-[132px] rounded-2xl" />
          <div className="grid grid-cols-1 gap-3.5 xl:grid-cols-[minmax(0,1.38fr)_minmax(350px,1fr)]">
            <Skeleton className="h-[290px] rounded-2xl" />
            <Skeleton className="h-[290px] rounded-2xl" />
          </div>
          <Skeleton className="h-[260px] rounded-2xl" />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => q.refetch()} />
      ) : !d || !ov ? (
        <Card>
          <Empty icon={<BarChart3 />} title={U.dim.empty} />
        </Card>
      ) : (
        <>
          {/* 上部：4 格固定高度概览条 + Token 四项构成条 */}
          <section className="overflow-hidden rounded-2xl border border-line bg-surface shadow-card">
            <div className="grid grid-cols-2 lg:grid-cols-4">
              <div className="flex min-w-0 flex-col justify-between gap-0.5 border-r border-b border-line px-4 py-3 lg:border-b-0">
                <div className="flex items-center justify-between gap-1.5 text-xs text-fg-3">
                  <span className="truncate">{U.kpi.total}</span>
                  <span className="shrink-0">{U.range[range]}</span>
                </div>
                <div className="truncate text-[22px] leading-tight font-semibold tracking-tight text-fg tabular">
                  {fmtTokens(ov.total_tokens)}
                </div>
                <div className="truncate text-[11.5px] text-fg-3 tabular">{U.kpi.freshSub(fmtTokens(ov.fresh_tokens))}</div>
              </div>

              <div className="flex min-w-0 flex-col justify-between gap-0.5 border-b border-line px-4 py-3 lg:border-r lg:border-b-0">
                <div className="flex items-center justify-between gap-1.5 text-xs text-fg-3">
                  <span className="truncate">{U.kpi.cost}</span>
                  {ov.has_unpriced && <Badge tone="wait">{U.hasUnpriced}</Badge>}
                </div>
                <div className="truncate text-[22px] leading-tight font-semibold tracking-tight text-fg tabular">
                  {ov.total_tokens === 0
                    ? <Blank />
                    : ov.estimated_cost != null
                      ? fmtApproxMoney(ov.estimated_cost, cur)
                      : U.unpriced}
                </div>
                <div className="truncate text-[11.5px] text-fg-3 tabular">
                  {ov.has_unpriced && ov.unpriced_fresh_tokens > 0
                    ? U.kpi.unpricedNote(fmtTokens(ov.unpriced_fresh_tokens))
                    : U.kpi.pricedNote}
                </div>
              </div>

              <div className="flex min-w-0 flex-col justify-between gap-0.5 border-r border-line px-4 py-3">
                <div className="flex items-center justify-between gap-1.5 text-xs text-fg-3">
                  <span className="truncate">{U.kpi.hitRate}</span>
                  <Badge tone={hitTone}>{U.kpi.hitTone[hitTone]}</Badge>
                </div>
                <div
                  className={cx(
                    'truncate text-[22px] leading-tight font-semibold tracking-tight tabular',
                    hitTone === 'run' ? 'text-run' : hitTone === 'wait' ? 'text-wait' : hitTone === 'reply' ? 'text-reply' : 'text-fg',
                  )}
                >
                  <OrBlank v={fmtHitPct(ov.cache_hit_rate)} />
                </div>
                <div className="truncate text-[11.5px] text-fg-3 tabular">{U.kpi.totalReqs(fmtInt(ov.requests))}</div>
              </div>

              <div className="flex min-w-0 flex-col justify-between gap-0.5 px-4 py-3">
                <div className="flex items-center justify-between gap-1.5 text-xs text-fg-3">
                  <span className="truncate">{U.kpi.coldTitle}</span>
                </div>
                <div className="truncate text-[22px] leading-tight font-semibold tracking-tight text-fg tabular">
                  {fmtTokens(ov.cold_tokens)}
                </div>
                {(() => {
                  const coldSubText =
                    ov.cold_starts === 0
                      ? U.kpi.coldNone
                      : ov.cold_extra_cost != null
                        ? U.kpi.coldSub(U.approx(fmtMoneyValue(ov.cold_extra_cost, cur)), ov.cold_starts)
                        : U.kpi.coldSubUnpriced(ov.cold_starts)
                  return (
                    <Tip truncated content={coldSubText}>
                      <div className="truncate text-[11.5px] text-fg-3 tabular">{coldSubText}</div>
                    </Tip>
                  )
                })()}
              </div>
            </div>

            <div className="border-t border-line bg-surface-2/50 px-4 py-2.5">
              <TokenMixStrip
                total={ov.total_tokens}
                input={ov.input_tokens}
                output={ov.output_tokens}
                cacheWrite={ov.cache_write_tokens}
                cacheWrite1h={ov.cache_write_1h_tokens}
                cacheRead={ov.cache_read_tokens}
              />
            </div>
          </section>

          {/* 中部双栏：左消耗趋势 + 右浪费速览 */}
          <section className="grid grid-cols-1 gap-3.5 xl:grid-cols-[minmax(0,1.38fr)_minmax(350px,1fr)]">
            <TrendPanel
              trend={d.trend}
              currency={cur}
              metric={chartMetric}
              onMetric={setChartMetric}
              groupBy={chartGroup}
              onGroupBy={setChartGroup}
            />
            <WastePanel waste={d.waste} currency={cur} mode={wasteMode} onMode={setWasteMode} />
          </section>

          {/* 下部全宽：8 维归因与列头排序表 */}
          <DimensionTable
            dimensions={d.dimensions}
            dim={dim}
            onDim={setDim}
            currency={cur}
            selectedKey={detail?.dim === dim ? detail.key : null}
            onSelect={(selectedDim, key) => {
              setPricingOpen(false)
              setDetail({ dim: selectedDim, key })
            }}
            sortKey={sortKey}
            sortDir={sortDir}
            onSort={handleSort}
            onToggleDir={() => setSortDir((prev) => (prev === 'desc' ? 'asc' : 'desc'))}
            sessionVisible={sessionVisible}
            onShowMoreSessions={() => setSessionVisible((prev) => prev + SESSION_PAGE_SIZE)}
          />

          {/* R-649：子任务统计（身份 × 模型、明细）与主会话模型 */}
          {d.subagents && <UsageSubagentsSection data={d.subagents} currency={cur} resetKey={filterParams} />}
        </>
      )}

      {/* R-626：订阅额度排在主要用量统计之后，实时数据，不受筛选影响；没有数据时不显示 */}
      <UsageQuotaSection />

      {/* 右侧抽屉 1：归因明细抽屉 */}
      <UsageDetailDrawer
        dim={detail?.dim ?? null}
        itemKey={detail?.key ?? null}
        filter={filterParams}
        onClose={() => setDetail(null)}
      />

      {/* 右侧抽屉 2：模型定价抽屉 */}
      <ModelPricingDrawer open={pricingOpen} onClose={() => setPricingOpen(false)} />
    </div>
  )
}
