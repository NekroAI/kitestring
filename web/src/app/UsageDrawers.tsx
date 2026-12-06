import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ChevronDown, ChevronRight, RefreshCw } from 'lucide-react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type Schemas } from '../api/client'
import { qk, useTokenPrices, useUsageDrilldown, type UsageDrilldownDim, type UsageQueryParams } from '../api/queries'
import { t } from '../i18n'
import { roleName } from '../i18n/roles'
import { TOKEN_KIND_COLORS, fmtApproxMoney, fmtHitPct, fmtInt, fmtTokens, hitBadgeTone, splitPercents, tokenSharePct } from '../lib/usage'
import { BLANK, cx, relTime, useNow } from '../lib/util'
import { Badge, Button, ErrorState, Input, OrBlank, Skeleton, Tip } from '../ui/base'
import { AgyGlyph, ClaudeGlyph, CodexGlyph, DshGlyph } from '../ui/brand'
import { Panel } from '../ui/overlay'
import { useOpenSession } from './nav'
import { noAutofill } from '../lib/autofill'

export function ToolMark({ tool, className }: { tool?: string; className?: string }) {
  const icon =
    tool === 'claude' ? (
      <ClaudeGlyph className="size-3.5" />
    ) : tool === 'codex' ? (
      <CodexGlyph className="size-3.5 text-fg" />
    ) : tool === 'agy' ? (
      <AgyGlyph className="size-3.5 text-fg" />
    ) : (
      <DshGlyph className="size-3.5 text-fg" />
    )
  return (
    <span className={cx('inline-flex size-[22px] shrink-0 items-center justify-center rounded-md border border-line bg-surface-2', className)}>
      {icon}
    </span>
  )
}

export function TokenMixStrip({
  total,
  input,
  output,
  cacheWrite,
  cacheWrite1h = 0,
  cacheRead,
  layout = 'inline',
}: {
  total: number
  input: number
  output: number
  cacheWrite: number
  cacheWrite1h?: number
  cacheRead: number
  layout?: 'inline' | 'grid'
}) {
  const U = t.usage
  const items = [
    { key: 'input', label: U.tokenKind.input, value: input, color: TOKEN_KIND_COLORS.input },
    { key: 'output', label: U.tokenKind.output, value: output, color: TOKEN_KIND_COLORS.output },
    { key: 'cache_write', label: U.tokenKind.cache_write, value: cacheWrite, color: TOKEN_KIND_COLORS.cache_write },
    { key: 'cache_read', label: U.tokenKind.cache_read, value: cacheRead, color: TOKEN_KIND_COLORS.cache_read },
  ] as const

  const bar = (
    <div className="flex h-1.5 w-full overflow-hidden rounded-full bg-sunken">
      {total > 0 &&
        items.map((it) => {
          if (it.value <= 0) return null
          const pct = (it.value / total) * 100
          return (
            <div
              key={it.key}
              className="h-full"
              style={{
                width: `${pct}%`,
                minWidth: '2px',
                background: it.color,
              }}
            />
          )
        })}
    </div>
  )

  if (layout === 'grid') {
    return (
      <div className="space-y-2.5">
        {bar}
        <div className="grid grid-cols-2 gap-2 tabular">
          {items.map((it) => (
            <div key={it.key} className="rounded-lg border border-line bg-surface px-2.5 py-2">
              <div className="flex items-center justify-between gap-1.5 text-[11.5px] text-fg-3">
                <span className="inline-flex items-center gap-1.5">
                  <span className="size-2 shrink-0 rounded-[2.5px]" style={{ background: it.color }} />
                  <span>{it.label}</span>
                </span>
                <span>{tokenSharePct(it.value, total)}</span>
              </div>
              <div className="mt-0.5 text-[13.5px] font-semibold text-fg">{fmtTokens(it.value)}</div>
              {it.key === 'cache_write' && cacheWrite1h > 0 && (
                <div className="mt-0.5 truncate text-[11px] text-fg-3">{U.kpi.cw1hHint(fmtTokens(cacheWrite1h))}</div>
              )}
            </div>
          ))}
        </div>
      </div>
    )
  }

  return (
    <div className="space-y-2">
      {bar}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-fg-2 tabular">
        {items.map((it) => (
          <span key={it.key} className="inline-flex items-center gap-1.5">
            <span className="size-2 shrink-0 rounded-[2.5px]" style={{ background: it.color }} />
            <span className="text-fg-3">{it.label}</span>
            <span className="font-medium text-fg">{fmtTokens(it.value)}</span>
            <span className="text-[11px] text-fg-3">{tokenSharePct(it.value, total)}</span>
            {it.key === 'cache_write' && cacheWrite1h > 0 && (
              <span className="text-[11px] text-fg-3">（{U.kpi.cw1hHint(fmtTokens(cacheWrite1h))}）</span>
            )}
          </span>
        ))}
      </div>
    </div>
  )
}

export function displayUsageRole(key: string, fallback?: string): string {
  if (!key || key === '__none__') return t.usage.noRole
  return roleName(key) ?? fallback ?? key
}

// ---------- 右侧抽屉 1：归因明细抽屉 ----------

export function UsageDetailDrawer({
  dim,
  itemKey,
  filter,
  onClose,
}: {
  dim: UsageDrilldownDim | null
  itemKey: string | null
  filter: Omit<UsageQueryParams, 'group_by'>
  onClose: () => void
}) {
  const open = !!dim && !!itemKey
  const q = useUsageDrilldown(filter, dim, itemKey)
  const openSession = useOpenSession()
  const U = t.usage
  const d = q.data
  const cur = d?.currency || '$'

  const rangeLabel = U.range[filter.range] ?? filter.range
  const dimLabel = dim ? U.dim.tabs[dim] ?? dim : ''

  const titleNode = d ? (
    <span className="flex min-w-0 items-center gap-2">
      {(d.dim === 'harness' || d.dim === 'device_harness') && <ToolMark tool={d.tool} />}
      {d.dim === 'req' && d.sub_label && (
        <span className="shrink-0 rounded-md border border-line bg-surface-2 px-1.5 py-0.5 font-mono text-xs font-medium text-accent">{d.sub_label}</span>
      )}
      <span className={cx('truncate', (d.dim === 'device' || d.dim === 'device_harness' || d.dim === 'model') && 'font-mono text-base')}>
        {d.dim === 'role' ? displayUsageRole(d.key, d.label) : d.label}
      </span>
      {d.dim === 'device_harness' && d.sub_label && (
        <>
          <span className="text-fg-3">·</span>
          <span className="shrink-0 text-sm font-medium text-fg-2">{d.sub_label}</span>
        </>
      )}
      {(d.dim === 'harness' || d.dim === 'device_harness') && d.profile && (
        <Badge tone="outline" mono>
          {d.profile}
        </Badge>
      )}
    </span>
  ) : (
    <span>{dimLabel}</span>
  )

  const subtitle = d ? U.detail.sub(dimLabel, rangeLabel, d.summary.sessions) : undefined
  const hitTone = hitBadgeTone(d?.summary.cache_hit_rate)
  const models = d?.models ?? []
  const sessions = d?.sessions ?? []
  const maxModelTotal = Math.max(1, ...models.map((m) => m.total_tokens))

  return (
    <Panel open={open} onClose={onClose} title={titleNode} subtitle={subtitle}>
      {q.isPending ? (
        <div className="space-y-4">
          <div className="grid grid-cols-2 gap-2.5">
            <Skeleton className="h-[72px] rounded-xl" />
            <Skeleton className="h-[72px] rounded-xl" />
            <Skeleton className="h-[72px] rounded-xl" />
            <Skeleton className="h-[72px] rounded-xl" />
          </div>
          <Skeleton className="h-32 rounded-xl" />
          <Skeleton className="h-44 rounded-xl" />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => q.refetch()} />
      ) : !d ? null : (
        <div className="space-y-5">
          {/* 4 格摘要（2×2 固定高度） */}
          <div className="grid grid-cols-2 gap-2.5 tabular">
            <div className="rounded-xl border border-line bg-surface-2 px-3 py-2.5">
              <div className="text-[11.5px] text-fg-3">{U.kpi.total}</div>
              <div className="mt-0.5 text-base font-semibold text-fg">{fmtTokens(d.summary.total_tokens)}</div>
              <div className="mt-0.5 truncate text-[11px] text-fg-3">{U.kpi.freshSub(fmtTokens(d.summary.fresh_tokens))}</div>
            </div>
            <div className="rounded-xl border border-line bg-surface-2 px-3 py-2.5">
              <div className="text-[11.5px] text-fg-3">{U.kpi.cost}</div>
              <div className="mt-0.5 truncate text-base font-semibold text-fg">
                {d.summary.estimated_cost != null ? fmtApproxMoney(d.summary.estimated_cost, cur) : U.unpriced}
              </div>
              <div className="mt-0.5 truncate text-[11px] text-fg-3">
                {d.summary.has_unpriced && d.summary.unpriced_fresh_tokens > 0
                  ? U.kpi.unpricedNote(fmtTokens(d.summary.unpriced_fresh_tokens))
                  : U.kpi.pricedNote}
              </div>
            </div>
            <div className="rounded-xl border border-line bg-surface-2 px-3 py-2.5">
              <div className="text-[11.5px] text-fg-3">{U.kpi.hitRate}</div>
              <div
                className={cx(
                  'mt-0.5 text-base font-semibold',
                  hitTone === 'run' ? 'text-run' : hitTone === 'wait' ? 'text-wait' : hitTone === 'reply' ? 'text-reply' : 'text-fg',
                )}
              >
                <OrBlank v={fmtHitPct(d.summary.cache_hit_rate)} />
              </div>
              <div className="mt-0.5 truncate text-[11px] text-fg-3">{U.kpi.totalReqs(fmtInt(d.summary.requests))}</div>
            </div>
            <div className="rounded-xl border border-line bg-surface-2 px-3 py-2.5">
              <div className="text-[11.5px] text-fg-3">{U.kpi.coldTitle}</div>
              <div className="mt-0.5 text-base font-semibold text-fg">{fmtTokens(d.summary.cold_tokens)}</div>
              <div className="mt-0.5 truncate text-[11px] text-fg-3">{U.detail.coldInline(d.summary.cold_starts)}</div>
            </div>
          </div>

          {/* Token 四项构成明细 */}
          <div className="rounded-xl border border-line bg-surface-2 px-3 py-3">
            <div className="mb-2 text-[12.5px] font-semibold text-fg-2">{U.detail.tokenMixTitle}</div>
            <TokenMixStrip
              total={d.summary.total_tokens}
              input={d.summary.input_tokens}
              output={d.summary.output_tokens}
              cacheWrite={d.summary.cache_write_tokens}
              cacheWrite1h={d.summary.cache_write_1h_tokens}
              cacheRead={d.summary.cache_read_tokens}
              layout="grid"
            />
          </div>

          {d.summary.has_unpriced && d.summary.unpriced_fresh_tokens > 0 && (
            <div className="flex items-center gap-2 rounded-xl border border-line bg-wait-soft/50 px-3 py-2 text-xs text-wait tabular">
              <Badge tone="wait">{U.hasUnpriced}</Badge>
              <span>{U.kpi.unpricedNote(fmtTokens(d.summary.unpriced_fresh_tokens))}</span>
            </div>
          )}

          {/* 模型拆解 */}
          {models.length > 0 && (
            <div>
              <div className="mb-2 text-[12.5px] font-semibold text-fg-2">{U.detail.modelsTitle}</div>
              <div className="space-y-2.5">
                {models.map((m) => {
                  const pct = Math.max(2, Math.round((m.total_tokens / maxModelTotal) * 100))
                  return (
                    <div key={m.model} className="space-y-1 text-[12.5px]">
                      <div className="grid grid-cols-[minmax(0,148px)_minmax(0,1fr)_auto] items-center gap-2.5">
                        <Tip truncated content={m.model}>
                          <span className="truncate font-mono text-fg">{m.model}</span>
                        </Tip>
                        <div className="h-[7px] overflow-hidden rounded-full bg-sunken">
                          <div className="h-full rounded-full bg-accent" style={{ width: `${pct}%` }} />
                        </div>
                        <span className="whitespace-nowrap text-right font-medium text-fg tabular">
                          <span className="font-normal text-fg-3">
                            {U.detail.totalInline(fmtTokens(m.total_tokens))}
                            {t.common.sep}
                          </span>
                          {m.priced && m.estimated_cost != null ? fmtApproxMoney(m.estimated_cost, cur) : <span className="text-wait">{U.unpriced}</span>}
                        </span>
                      </div>
                      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5 text-[11px] text-fg-3 tabular">
                        <span>{U.detail.freshInline(fmtTokens(m.fresh_tokens))}</span>
                        <span>·</span>
                        <span>{U.detail.inOutInline(fmtTokens(m.input_tokens), fmtTokens(m.output_tokens))}</span>
                        <span>·</span>
                        <span>{U.detail.cacheInline(fmtTokens(m.cache_write_tokens), fmtTokens(m.cache_read_tokens))}</span>
                      </div>
                    </div>
                  )
                })}
              </div>
            </div>
          )}

          {/* 高耗会话列表 */}
          <div>
            <div className="mb-2 text-[12.5px] font-semibold text-fg-2">{U.detail.sessionsTitle(sessions.length)}</div>
            {sessions.length === 0 ? (
              <p className="py-6 text-center text-sm text-fg-3">{U.detail.empty}</p>
            ) : (
              <div className="space-y-2">
                {sessions.map((s) => {
                  const tone = hitBadgeTone(s.cache_hit_rate)
                  const sp = splitPercents(s.main_fresh_tokens, s.sub_fresh_tokens)
                  return (
                    <button
                      key={s.session_key}
                      type="button"
                      onClick={() => openSession(s.session_key)}
                      className="block w-full rounded-xl border border-line bg-surface-2 px-3 py-2.5 text-left transition-colors hover:border-line-strong hover:bg-hover"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <ToolMark tool={s.tool} />
                          <Tip truncated content={s.title}>
                            <span className="truncate text-[13px] font-medium text-fg">{s.title}</span>
                          </Tip>
                        </div>
                        <div className="flex shrink-0 items-center gap-1.5 whitespace-nowrap tabular">
                          {s.priced && s.estimated_cost != null ? (
                            <span className="text-[13px] font-semibold text-fg">{fmtApproxMoney(s.estimated_cost, cur)}</span>
                          ) : (
                            <Badge tone="wait">{U.unpriced}</Badge>
                          )}
                          <ChevronRight className="size-3.5 text-fg-3" />
                        </div>
                      </div>
                      <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] text-fg-3 tabular">
                        {s.req_code && (
                          <span className="rounded border border-line bg-surface px-1.5 py-px font-mono text-[11px] font-medium text-accent">{s.req_code}</span>
                        )}
                        {s.role && (
                          <Badge tone="outline" className="text-[11px]">
                            {displayUsageRole(s.role, s.role_label)}
                          </Badge>
                        )}
                        {s.model && <span className="max-w-[150px] truncate font-mono">{s.model}</span>}
                        <span className="font-medium text-fg-2">{U.detail.totalInline(fmtTokens(s.total_tokens))}</span>
                        <span>{U.detail.freshInline(fmtTokens(s.fresh_tokens))}</span>
                        <Badge tone={tone} className="text-[11px]">
                          {U.detail.hitInline(fmtHitPct(s.cache_hit_rate))}
                        </Badge>
                      </div>
                      <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[11px] text-fg-3 tabular">
                        <span>{U.detail.inOutInline(fmtTokens(s.input_tokens), fmtTokens(s.output_tokens))}</span>
                        <span>·</span>
                        <span>{U.detail.cacheInline(fmtTokens(s.cache_write_tokens), fmtTokens(s.cache_read_tokens))}</span>
                        <span>·</span>
                        <span>{U.detail.reqsInline(s.requests)}</span>
                        {s.sub_fresh_tokens > 0 && <span>· {U.detail.subInline(Math.max(1, s.subagent_count), sp.subPct)}</span>}
                        {s.cold_starts > 0 && <span>· {U.detail.coldInline(s.cold_starts)}</span>}
                      </div>
                    </button>
                  )
                })}
              </div>
            )}
          </div>
        </div>
      )}
    </Panel>
  )
}

// ---------- 右侧抽屉 2：模型定价抽屉 ----------

type EditDraft = { in: string; out: string; cw: string; cr: string }
type ResolvedItem = Schemas['ResolvedModelPrice']

const CURRENCIES = [
  { value: '$', label: '$ USD' },
  { value: '¥', label: '¥ CNY' },
  { value: '€', label: '€ EUR' },
  { value: '£', label: '£ GBP' },
]

export function ModelPricingDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const q = useTokenPrices()
  const qc = useQueryClient()
  const now = useNow()
  const P = t.usage.pricing
  const [syncing, setSyncing] = useState(false)
  const [saving, setSaving] = useState(false)
  const [editingModel, setEditingModel] = useState<string | null>(null)
  const [draft, setDraft] = useState<EditDraft>({ in: '', out: '', cw: '', cr: '' })
  const [newModel, setNewModel] = useState('')
  const [pendingModels, setPendingModels] = useState<string[]>([])

  useEffect(() => {
    if (!open) {
      setEditingModel(null)
      setNewModel('')
    }
  }, [open])

  const data = q.data
  const currency = data?.currency || '$'
  const resolvedBase: ResolvedItem[] = data?.resolved ?? []
  const manualPrices = data?.prices ?? []

  // 把刚添加但尚未保存的自定义模型合并到列表末尾
  const rows: ResolvedItem[] = [
    ...resolvedBase,
    ...pendingModels
      .filter((m) => !resolvedBase.some((r) => r.model === m))
      .map<ResolvedItem>((m) => ({ model: m, source: 'unpriced' })),
  ]

  const nSync = rows.filter((r) => r.source === 'synced').length
  const nMan = rows.filter((r) => r.source === 'manual').length
  const nUnp = rows.filter((r) => r.source === 'unpriced').length

  const startEdit = (r: ResolvedItem) => {
    setEditingModel(r.model)
    setDraft({
      in: r.in != null ? String(r.in) : '',
      out: r.out != null ? String(r.out) : '',
      cw: r.cw != null ? String(r.cw) : '',
      cr: r.cr != null ? String(r.cr) : '',
    })
  }

  const refreshAll = async () => {
    await Promise.all([
      qc.invalidateQueries({ queryKey: qk.tokenPrices }),
      qc.invalidateQueries({ queryKey: qk.usage }),
    ])
  }

  const persistManual = async (nextCurrency: string, nextManual: Schemas['TokenPrice'][], okMsg: string) => {
    setSaving(true)
    try {
      await unwrap(api.PUT('/api/token-prices', { body: { currency: nextCurrency, prices: nextManual } }))
      await refreshAll()
      toast.success(okMsg)
      return true
    } catch (e) {
      toast.error(errMsg(e, t.fail.savePrices))
      return false
    } finally {
      setSaving(false)
    }
  }

  const handleCurrencyChange = async (nextCur: string) => {
    await persistManual(nextCur, manualPrices, P.currencyChanged(nextCur))
  }

  const handleSyncNow = async () => {
    setSyncing(true)
    try {
      await unwrap(api.POST('/api/token-prices/sync'))
      await refreshAll()
      toast.success(P.syncDone)
    } catch (e) {
      toast.error(errMsg(e, t.fail.syncPrices))
    } finally {
      setSyncing(false)
    }
  }

  const parseNum = (s: string): number | undefined => {
    const v = s.trim()
    if (v === '') return undefined
    const n = Number(v)
    return Number.isFinite(n) && n >= 0 ? n : undefined
  }

  const handleSaveRow = async (model: string) => {
    const inp = parseNum(draft.in)
    const out = parseNum(draft.out)
    const cw = parseNum(draft.cw)
    const cr = parseNum(draft.cr)
    const filledCount = [inp, out, cw, cr].filter((x) => x != null).length
    if (filledCount > 0 && filledCount < 4) {
      toast.error(P.incompleteTip)
      return
    }
    const others = manualPrices.filter((p) => p.model.toLowerCase() !== model.toLowerCase())
    const nextManual =
      filledCount === 4
        ? [...others, { model, in: inp, out, cw, cr }]
        : others
    const ok = await persistManual(currency, nextManual, P.saved(model))
    if (ok) {
      setEditingModel(null)
      setPendingModels((prev) => prev.filter((x) => x !== model))
    }
  }

  const handleRestore = async (model: string) => {
    const nextManual = manualPrices.filter((p) => p.model.toLowerCase() !== model.toLowerCase())
    const ok = await persistManual(currency, nextManual, P.restored(model))
    if (ok && editingModel === model) setEditingModel(null)
  }

  const handleAddModel = () => {
    const name = newModel.trim()
    if (!name) return
    const existing = rows.find((r) => r.model.toLowerCase() === name.toLowerCase())
    if (existing) {
      startEdit(existing)
      setNewModel('')
      return
    }
    setPendingModels((prev) => [...prev, name])
    setEditingModel(name)
    setDraft({ in: '', out: '', cw: '', cr: '' })
    setNewModel('')
  }

  const syncTimeText = data?.sync?.synced_at ? P.syncedAt(relTime(data.sync.synced_at, now)) : P.neverSynced
  const fmtPrice = (v?: number) => (v == null ? BLANK : `${currency}${v >= 100 ? v.toFixed(0) : Number(v.toFixed(4))}`)

  return (
    <Panel open={open} onClose={onClose} wide title={P.title} subtitle={P.subtitle}>
      {q.isPending ? (
        <div className="space-y-4">
          <Skeleton className="h-16 rounded-xl" />
          <Skeleton className="h-60 rounded-xl" />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => q.refetch()} />
      ) : (
        <div className="space-y-4">
          {/* 同步状态与货币符号栏 */}
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-line bg-surface-2 px-3.5 py-3">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5 text-[12.5px] text-fg-2">
                <span className={cx('size-[7px] shrink-0 rounded-full', data?.sync?.synced_at ? 'bg-run' : 'bg-fg-3/50')} />
                <span className="font-medium text-fg">{P.sourceLabel}</span>
                <span className="text-fg-3">·</span>
                <span>{syncTimeText}</span>
              </div>
              <div className="mt-0.5 pl-3.5 text-[11.5px] text-fg-3 tabular">{P.counts(nSync, nMan, nUnp)}</div>
              {data?.sync?.last_error && (
                <div className="mt-1 pl-3.5 text-[11.5px] text-wait">{P.syncError(data.sync.last_error)}</div>
              )}
            </div>
            <div className="flex items-center gap-2">
              <div className="relative inline-flex items-center">
                <select
                  aria-label={P.currencyLabel}
                  value={currency}
                  disabled={saving}
                  onChange={(e) => void handleCurrencyChange(e.target.value)}
                  className="h-8 appearance-none rounded-lg border border-line bg-surface pr-7 pl-2.5 text-xs font-medium text-fg shadow-xs hover:border-line-strong focus:border-accent focus:outline-none"
                >
                  {CURRENCIES.map((c) => (
                    <option key={c.value} value={c.value}>
                      {c.label}
                    </option>
                  ))}
                  {!CURRENCIES.some((c) => c.value === currency) && <option value={currency}>{currency}</option>}
                </select>
                <ChevronDown className="pointer-events-none absolute right-2 size-3.5 text-fg-3" />
              </div>
              <Button
                size="sm"
                variant="secondary"
                loading={syncing}
                icon={<RefreshCw className="size-3.5" />}
                onClick={() => void handleSyncNow()}
              >
                {P.syncNow}
              </Button>
            </div>
          </div>

          <p className="text-xs text-fg-3">{P.cw1hNote}</p>

          {/* 模型价格表 */}
          <div className="overflow-hidden rounded-xl border border-line bg-surface">
            {rows.length === 0 ? (
              <div className="px-4 py-10 text-center text-sm text-fg-3">{P.empty}</div>
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full min-w-[540px] border-collapse text-[12.5px]">
                  <thead>
                    <tr className="border-b border-line bg-sunken/45 text-left text-[11.5px] font-medium text-fg-3">
                      <th className="px-2.5 py-2 font-medium">{P.colModel}</th>
                      <th className="px-2 py-2 font-medium">{P.colSource}</th>
                      <th className="px-2 py-2 text-right font-medium">{P.colIn}</th>
                      <th className="px-2 py-2 text-right font-medium">{P.colOut}</th>
                      <th className="px-2 py-2 text-right font-medium">{P.colCW}</th>
                      <th className="px-2 py-2 text-right font-medium">{P.colCR}</th>
                      <th className="px-2.5 py-2 text-right font-medium">{P.colAction}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((r) => {
                      const editing = editingModel === r.model
                      const srcTone = r.source === 'synced' ? 'run' : r.source === 'manual' ? 'accent' : 'wait'
                      const srcLabel = P.srcBadge[r.source] ?? r.source
                      if (editing) {
                        return (
                          <tr key={r.model} className="border-b border-line bg-surface-2 last:border-b-0">
                            <td className="h-12 max-w-[160px] px-2.5">
                              <Tip truncated content={r.model}>
                                <div className="truncate font-mono font-medium text-fg">{r.model}</div>
                              </Tip>
                            </td>
                            <td className="px-2">
                              <Badge tone={srcTone}>{srcLabel}</Badge>
                            </td>
                            {(['in', 'out', 'cw', 'cr'] as const).map((field) => (
                              <td key={field} className="px-1 text-right">
                                <input {...noAutofill}
                                  type="number"
                                  inputMode="decimal"
                                  step="any"
                                  min="0"
                                  aria-label={`${r.model} ${field}`}
                                  value={draft[field]}
                                  placeholder="0.00"
                                  onChange={(e) => setDraft((prev) => ({ ...prev, [field]: e.target.value }))}
                                  className="h-7 w-[62px] rounded-md border border-line-strong bg-surface px-1.5 text-right font-mono text-xs text-fg tabular focus:border-accent focus:outline-none"
                                />
                              </td>
                            ))}
                            <td className="px-2.5 text-right whitespace-nowrap">
                              <div className="inline-flex items-center gap-1">
                                <Button size="sm" variant="primary" loading={saving} className="h-7 px-2 text-xs" onClick={() => void handleSaveRow(r.model)}>
                                  {t.common.save}
                                </Button>
                                <Button size="sm" variant="ghost" className="h-7 px-2 text-xs" onClick={() => setEditingModel(null)}>
                                  {t.common.cancel}
                                </Button>
                              </div>
                            </td>
                          </tr>
                        )
                      }
                      return (
                        <tr
                          key={r.model}
                          onClick={() => startEdit(r)}
                          className="cursor-pointer border-b border-line transition-colors last:border-b-0 hover:bg-hover"
                        >
                          <td className="h-12 max-w-[160px] px-2.5">
                            <Tip truncated content={r.matched_id && r.matched_id !== r.model.toLowerCase() ? `${r.model} → ${r.matched_id}` : r.model}>
                              <div className="truncate font-mono font-medium text-fg">{r.model}</div>
                            </Tip>
                          </td>
                          <td className="px-2">
                            <Badge tone={srcTone}>{srcLabel}</Badge>
                          </td>
                          <td className={cx('px-2 text-right font-mono tabular', r.in == null && 'text-fg-3')}><OrBlank v={fmtPrice(r.in)} /></td>
                          <td className={cx('px-2 text-right font-mono tabular', r.out == null && 'text-fg-3')}><OrBlank v={fmtPrice(r.out)} /></td>
                          <td className={cx('px-2 text-right font-mono tabular', r.cw == null && 'text-fg-3')}><OrBlank v={fmtPrice(r.cw)} /></td>
                          <td className={cx('px-2 text-right font-mono tabular', r.cr == null && 'text-fg-3')}><OrBlank v={fmtPrice(r.cr)} /></td>
                          <td className="px-2.5 text-right whitespace-nowrap" onClick={(e) => e.stopPropagation()}>
                            <div className="inline-flex items-center gap-1">
                              {r.source === 'manual' && r.sync_base && (
                                <Button size="sm" variant="ghost" disabled={saving} className="h-7 px-2 text-xs" onClick={() => void handleRestore(r.model)}>
                                  {P.restore}
                                </Button>
                              )}
                              <Button size="sm" variant="secondary" className="h-7 px-2.5 text-xs" onClick={() => startEdit(r)}>
                                {r.source === 'unpriced' ? P.fill : P.edit}
                              </Button>
                            </div>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}

            {/* 添加自定义模型 */}
            <div className="flex items-center gap-2 border-t border-line bg-surface-2 px-3 py-2.5">
              <Input
                value={newModel}
                placeholder={P.addPlaceholder}
                onChange={(e) => setNewModel(e.target.value)}
                onKeyDown={(e) => e.key === 'Enter' && handleAddModel()}
                className="h-8 flex-1 font-mono text-xs"
              />
              <Button size="sm" variant="secondary" disabled={!newModel.trim()} onClick={handleAddModel}>
                {P.addModel}
              </Button>
            </div>
          </div>
        </div>
      )}
    </Panel>
  )
}
