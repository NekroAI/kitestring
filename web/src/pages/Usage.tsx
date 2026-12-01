import { useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { BarChart3, ChevronDown, ChevronRight, CircleDollarSign } from 'lucide-react'
import { type Schemas } from '../api/client'
import { useUsage, type UsageDim, type UsageGroupBy, type UsageRange } from '../api/queries'
import { t } from '../i18n'
import {
  USAGE_SERIES_COLORS,
  defaultCustomDates,
  fmtApproxMoney,
  fmtHitPct,
  fmtInt,
  fmtMoneyValue,
  fmtTokens,
  hitBadgeTone,
  splitPercents,
  trendAxisLabelSet,
} from '../lib/usage'
import { cx } from '../lib/util'
import { Badge, Button, Card, Empty, ErrorState, Segmented, Skeleton, Tip } from '../ui/base'
import { ModelPricingDrawer, ToolMark, UsageDetailDrawer } from '../app/UsageDrawers'
import { useOpenSession } from '../app/nav'

type ChartMetric = 'cost' | 'fresh' | 'reqs'
type WasteMode = 'cold' | 'fat'

const RANGES: UsageRange[] = ['today', '7d', '30d', 'month', 'custom']
const DIMS: UsageDim[] = ['device', 'harness', 'model', 'project', 'req']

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
  const colorMap = useMemo(() => {
    const m = new Map<string, string>()
    series.forEach((s, i) => m.set(s.key, USAGE_SERIES_COLORS[i % USAGE_SERIES_COLORS.length]))
    return m
  }, [series])

  const segValue = (seg: Schemas['UsageTrendSegment']): number => {
    if (metric === 'cost') return seg.cost ?? 0
    if (metric === 'fresh') return seg.fresh_tokens
    return seg.requests
  }
  const bucketTotal = (b: Schemas['UsageTrendBucket']): number => {
    if (metric === 'cost') return b.cost ?? 0
    if (metric === 'fresh') return b.fresh_tokens
    return b.requests
  }
  const seriesTotal = (s: Schemas['UsageTrendSeries']): number => {
    if (metric === 'cost') return s.cost ?? 0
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
    if (metric === 'fresh') return fmtTokens(Math.round(v))
    return String(Math.round(v))
  }

  const fmtTipVal = (v: number) => {
    if (metric === 'cost') return fmtApproxMoney(v, currency)
    if (metric === 'fresh') return fmtTokens(Math.round(v))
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
              const segs = (b.segments ?? []).filter((sg) => segValue(sg) > 0)
              return (
                <g key={b.start_ms}>
                  {segs.map((sg, si) => {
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
                  })}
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
            className="pointer-events-none fixed z-50 min-w-[176px] rounded-xl bg-fg px-3 py-2 text-xs leading-relaxed text-bg shadow-pop tabular"
            style={{
              left: Math.min(hover.x + 14, (typeof window !== 'undefined' ? window.innerWidth : 1200) - 210),
              top: Math.max(12, hover.y - 24),
            }}
          >
            <div className="mb-1 flex items-center justify-between gap-3 border-b border-bg/20 pb-1 font-semibold">
              <span>{hoveredBucket.label}</span>
              <span>{fmtTipVal(bucketTotal(hoveredBucket))}</span>
            </div>
            <div className="space-y-0.5">
              {(hoveredBucket.segments ?? [])
                .filter((sg) => segValue(sg) > 0)
                .map((sg) => {
                  const s = series.find((x) => x.key === sg.key)
                  return (
                    <div key={sg.key} className="flex items-center justify-between gap-3">
                      <span className="inline-flex min-w-0 items-center gap-1.5">
                        <span className="size-2 shrink-0 rounded-[2px]" style={{ background: colorMap.get(sg.key) }} />
                        <span className="max-w-[120px] truncate">{s?.label ?? sg.key}</span>
                      </span>
                      <span className="shrink-0">{fmtTipVal(segValue(sg))}</span>
                    </div>
                  )
                })}
            </div>
          </div>
        )}
      </div>

      {/* 图例 */}
      {series.length > 0 && (
        <div className="mt-2.5 flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t border-line pt-2.5 text-xs text-fg-2">
          {series.slice(0, 6).map((s) => {
            const val = seriesTotal(s)
            const vText =
              metric === 'cost'
                ? s.cost != null
                  ? fmtApproxMoney(s.cost, currency)
                  : U.unpriced
                : metric === 'fresh'
                  ? fmtTokens(val)
                  : U.trend.reqsVal(val)
            return (
              <span key={s.key} className="inline-flex max-w-full items-center gap-1.5">
                <span className="size-2 shrink-0 rounded-[2.5px]" style={{ background: colorMap.get(s.key) }} />
                <span className="max-w-[150px] truncate">{s.label}</span>
                <span className="text-[11.5px] text-fg-3 tabular">{vText}</span>
              </span>
            )
          })}
        </div>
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

// ---------- 下部全宽：多维归因表 ----------

function DimensionTable({
  dimensions,
  dim,
  onDim,
  currency,
  selectedKey,
  onSelect,
}: {
  dimensions: Schemas['UsageDimensions']
  dim: UsageDim
  onDim: (d: UsageDim) => void
  currency: string
  selectedKey: string | null
  onSelect: (dim: UsageDim, key: string) => void
}) {
  const U = t.usage
  const rows: Schemas['UsageDimRow'][] = dimensions[dim] ?? []

  const renderName = (r: Schemas['UsageDimRow']) => {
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
    return (
      <div className="flex min-w-0 items-center gap-2">
        <Tip truncated content={r.label}>
          <span className="truncate font-medium text-fg">{r.label}</span>
        </Tip>
      </div>
    )
  }

  return (
    <Card className="overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-line bg-surface-2 px-4 py-3">
        <div className="flex flex-wrap items-center gap-3">
          <h2 className="font-display text-[15.5px] font-semibold text-fg">{U.dim.title}</h2>
          <Segmented<UsageDim>
            size="sm"
            value={dim}
            onChange={onDim}
            options={DIMS.map((d) => ({ value: d, label: U.dim.tabs[d] }))}
          />
        </div>
        <div className="flex items-center gap-3 text-[11.5px] text-fg-3">
          <span className="inline-flex items-center gap-1.5">
            <span className="size-2 rounded-[2.5px] bg-accent" />
            {U.dim.mainSession}
          </span>
          <span className="inline-flex items-center gap-1.5">
            <span className="size-2 rounded-[2.5px] bg-[#a8997c]" />
            {U.dim.subSession}
          </span>
        </div>
      </div>

      <div className="overflow-x-auto">
        <table className="w-full min-w-[680px] border-collapse text-[13px]">
          <thead>
            <tr className="border-b border-line bg-sunken/45 text-left text-[11.5px] font-medium text-fg-3">
              <th className="px-3.5 py-2.5 font-medium">{U.dim.tabs[dim]}</th>
              <th className="px-3.5 py-2.5 text-right font-medium whitespace-nowrap">{U.dim.colTokens}</th>
              <th className="px-3.5 py-2.5 text-right font-medium whitespace-nowrap">{U.dim.colHit}</th>
              <th className="px-3.5 py-2.5 text-right font-medium whitespace-nowrap">{U.dim.colCost}</th>
              <th className="px-3.5 py-2.5 font-medium whitespace-nowrap">{U.dim.colSplit}</th>
              <th className="px-3.5 py-2.5 text-right font-medium whitespace-nowrap">{U.dim.colCold}</th>
              <th className="w-7 px-2 py-2.5" />
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 ? (
              <tr>
                <td colSpan={7} className="h-[76px] text-center text-sm text-fg-3">
                  {U.dim.empty}
                </td>
              </tr>
            ) : (
              rows.map((r) => {
                const tone = hitBadgeTone(r.cache_hit_rate)
                const sp = splitPercents(r.main_fresh_tokens, r.sub_fresh_tokens)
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
                    <td className="h-12 max-w-[260px] px-3.5">{renderName(r)}</td>
                    <td className="h-12 px-3.5 text-right whitespace-nowrap tabular">
                      <span className="text-fg">{fmtTokens(r.fresh_tokens)}</span>{' '}
                      <span className="text-[11.5px] text-fg-3">/ {U.dim.readShort(fmtTokens(r.cache_read_tokens))}</span>
                    </td>
                    <td className="h-12 px-3.5 text-right whitespace-nowrap">
                      <Badge tone={tone} className="tabular">
                        {fmtHitPct(r.cache_hit_rate)}
                      </Badge>
                    </td>
                    <td className="h-12 px-3.5 text-right whitespace-nowrap tabular">
                      {!r.priced || r.estimated_cost == null ? (
                        <Badge tone="wait">{U.unpriced}</Badge>
                      ) : (
                        <span className="inline-flex items-center gap-1.5">
                          <span className="font-semibold text-fg">{fmtApproxMoney(r.estimated_cost, currency)}</span>
                          {r.has_unpriced && <Badge tone="wait">{U.hasUnpriced}</Badge>}
                        </span>
                      )}
                    </td>
                    <td className="h-12 px-3.5">
                      <div className="flex min-w-[126px] items-center gap-2">
                        <div className="flex h-1.5 flex-1 overflow-hidden rounded-full bg-sunken">
                          <div className="h-full bg-accent" style={{ width: `${sp.mainPct}%` }} />
                          <div className="h-full bg-[#a8997c]" style={{ width: `${sp.subPct}%` }} />
                        </div>
                        <span className="w-[62px] text-right text-[11.5px] text-fg-3 whitespace-nowrap tabular">
                          {sp.mainPct}% / {sp.subPct}%
                        </span>
                      </div>
                    </td>
                    <td className="h-12 px-3.5 text-right whitespace-nowrap text-fg-2 tabular">{U.dim.times(r.cold_starts)}</td>
                    <td className="h-12 w-7 px-2 text-right text-fg-3">
                      <ChevronRight className="inline size-3.5" />
                    </td>
                  </tr>
                )
              })
            )}
          </tbody>
        </table>
      </div>
    </Card>
  )
}

// ---------- 用量主页面（方案 B：单页全览看板 + 双抽屉） ----------

export default function UsagePage() {
  const U = t.usage
  const [params, setParams] = useSearchParams()
  const [range, setRange] = useState<UsageRange>('7d')
  const [customDates, setCustomDates] = useState(() => defaultCustomDates())
  const [deviceId, setDeviceId] = useState('')
  const [harness, setHarness] = useState('')
  const [projectId, setProjectId] = useState('')
  const [chartMetric, setChartMetric] = useState<ChartMetric>('cost')
  const [chartGroup, setChartGroup] = useState<UsageGroupBy>('harness')
  const [wasteMode, setWasteMode] = useState<WasteMode>('cold')
  const [dim, setDim] = useState<UsageDim>('device')
  const [detail, setDetail] = useState<{ dim: UsageDim; key: string } | null>(null)

  const pricingOpen = params.get('pricing') === '1'
  const setPricingOpen = (open: boolean) => {
    const next = new URLSearchParams(params)
    if (open) next.set('pricing', '1')
    else next.delete('pricing')
    setParams(next, { replace: true })
  }

  const filterParams = useMemo(
    () => ({
      range,
      from: range === 'custom' ? customDates.from : undefined,
      to: range === 'custom' ? customDates.to : undefined,
      device_id: deviceId || undefined,
      harness: harness || undefined,
      project_id: projectId || undefined,
    }),
    [range, customDates.from, customDates.to, deviceId, harness, projectId],
  )

  const q = useUsage({ ...filterParams, group_by: chartGroup })
  const d = q.data
  const cur = d?.currency || '$'
  const dirty = range !== '7d' || !!deviceId || !!harness || !!projectId

  const resetFilters = () => {
    setRange('7d')
    setDeviceId('')
    setHarness('')
    setProjectId('')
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
        <SelectBox value={projectId} onChange={setProjectId} label={U.allProjects}>
          <option value="">{U.allProjects}</option>
          {(d?.facets.projects ?? []).map((p) => (
            <option key={p.id} value={p.id}>
              {p.name}
            </option>
          ))}
        </SelectBox>
        {dirty && (
          <Button size="sm" variant="ghost" onClick={resetFilters}>
            {U.resetFilters}
          </Button>
        )}
      </div>

      {q.isPending && !d ? (
        <div className="space-y-3.5">
          <Skeleton className="h-[88px] rounded-2xl" />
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
          {/* 上部：4 格固定高度概览条 */}
          <section className="grid grid-cols-2 overflow-hidden rounded-2xl border border-line bg-surface shadow-card lg:grid-cols-4">
            <div className="flex min-w-0 flex-col justify-between gap-0.5 border-r border-b border-line px-4 py-3 lg:border-b-0">
              <div className="flex items-center justify-between gap-1.5 text-xs text-fg-3">
                <span className="truncate">{U.kpi.fresh}</span>
                <span className="shrink-0">{U.range[range]}</span>
              </div>
              <div className="truncate text-[22px] leading-tight font-semibold tracking-tight text-fg tabular">
                {fmtTokens(ov.fresh_tokens)}
              </div>
              <div className="truncate text-[11.5px] text-fg-3 tabular">{U.kpi.cacheRead(fmtTokens(ov.cache_read_tokens))}</div>
            </div>

            <div className="flex min-w-0 flex-col justify-between gap-0.5 border-b border-line px-4 py-3 lg:border-r lg:border-b-0">
              <div className="flex items-center justify-between gap-1.5 text-xs text-fg-3">
                <span className="truncate">{U.kpi.cost}</span>
                {ov.has_unpriced && <Badge tone="wait">{U.hasUnpriced}</Badge>}
              </div>
              <div className="truncate text-[22px] leading-tight font-semibold tracking-tight text-fg tabular">
                {ov.total_tokens === 0
                  ? '—'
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
                {fmtHitPct(ov.cache_hit_rate)}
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
              <div className="truncate text-[11.5px] text-fg-3 tabular">
                {ov.cold_starts === 0
                  ? U.kpi.coldNone
                  : ov.cold_extra_cost != null
                    ? U.kpi.coldSub(U.approx(fmtMoneyValue(ov.cold_extra_cost, cur)), ov.cold_starts)
                    : U.kpi.coldSubUnpriced(ov.cold_starts)}
              </div>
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

          {/* 下部全宽：多维归因表 */}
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
          />
        </>
      )}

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
