// 用量页「子任务」区（R-649）：按派发身份 × 模型汇总子任务、子任务明细（谁派的、用了什么模型、有没有选模型、档位和理由、
// 时长、用量、费用），以及主会话按身份 × 模型汇总（含 agy 主线）。数据来自 /api/usage 的 subagents，跟随页面筛选；
// 拿不到的字段显示「看不到」，不推测。
import { useEffect, useMemo, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { type Schemas } from '../api/client'
import { t } from '../i18n'
import {
  filterSubagents,
  fmtApproxMoney,
  fmtSharePct,
  fmtTokens,
  sortSubagents,
  subagentShares,
  type SubagentPickFilter,
  type SubagentSortKey,
} from '../lib/usage'
import { cx, durationMs } from '../lib/util'
import { toolLabel } from '../lib/autoSession'
import { Badge, Button, Card, Tip } from '../ui/base'
import { ToolMark, displayUsageRole } from './UsageDrawers'
import { useOpenSession } from './nav'

const PAGE = 30
const PICKS: SubagentPickFilter[] = ['', 'set', 'inherit', 'unknown']
const SORTS: SubagentSortKey[] = ['cost', 'total', 'duration']

type Row = Schemas['UsageSubagentRow']
type Group = Schemas['UsageSubagentGroup']
type MainRow = Schemas['UsageMainModelRow']

function Select({ value, onChange, label, children }: { value: string; onChange: (v: string) => void; label: string; children: React.ReactNode }) {
  return (
    <div className="relative inline-flex max-w-full items-center">
      <select
        aria-label={label}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        className="h-7 max-w-[180px] appearance-none truncate rounded-lg border border-line bg-surface pr-6 pl-2 text-xs text-fg shadow-xs focus:border-accent focus:outline-none"
      >
        {children}
      </select>
      <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-fg-3" />
    </div>
  )
}

function Unseen() {
  return <span className="text-fg-3">{t.usage.sub.unseen}</span>
}

function Cost({ cost, priced, hasUnpriced, currency }: { cost?: number | null; priced: boolean; hasUnpriced: boolean; currency: string }) {
  const U = t.usage
  if (!priced || cost == null) return <Badge tone="wait">{U.unpriced}</Badge>
  return (
    <span className="inline-flex items-center gap-1">
      <span className="font-semibold text-fg">{fmtApproxMoney(cost, currency)}</span>
      {hasUnpriced && <Badge tone="wait">{U.hasUnpriced}</Badge>}
    </span>
  )
}

function Pick({ r }: { r: Row }) {
  const S = t.usage.sub
  if (r.pick === 'set') return <Badge tone="accent">{S.pickSet(r.pick_model || r.model)}</Badge>
  if (r.pick === 'inherit') return <Badge tone="wait">{S.pickInherit}</Badge>
  return <Unseen />
}

function TierReason({ r }: { r: Row }) {
  if (!r.tier && !r.reason) return <Unseen />
  const full = [r.tier, r.reason].filter(Boolean).join(' — ')
  return (
    <Tip truncated content={full}>
      <span className="block truncate">
        {r.tier && <span className="font-medium text-fg">{r.tier}</span>}
        {r.reason && <span className="text-fg-3">{r.tier ? ' — ' : ''}{r.reason}</span>}
      </span>
    </Tip>
  )
}

function Duration({ r }: { r: Row }) {
  if (r.duration_ms != null) return <span className="text-fg-2 tabular">{durationMs(r.duration_ms)}</span>
  if (r.running) return <Badge tone="run">{t.usage.sub.running}</Badge>
  return <Unseen />
}

function TaskName({ r, onOpen }: { r: Row; onOpen: () => void }) {
  return (
    <div className="min-w-0">
      {r.label ? (
        <Tip truncated content={r.label}>
          <span className="block truncate font-medium text-fg">{r.label}</span>
        </Tip>
      ) : (
        <Unseen />
      )}
      <button type="button" onClick={onOpen} className="mt-0.5 flex max-w-full min-w-0 items-center gap-1.5 text-left text-[11px] text-fg-3 hover:text-fg">
        <ToolMark tool={r.tool} className="size-[16px]" />
        <span className="truncate">{r.session_title}</span>
        <Badge tone="outline" className="shrink-0 text-[10.5px]">
          {displayUsageRole(r.role ?? '', r.role_label)}
        </Badge>
      </button>
    </div>
  )
}

// pickedText：选了模型的个数 / 看得到有没有选的个数；全都看不到时写「看不到」，不写成 0。
function pickedText(g: Group): string {
  const known = g.pick_set + g.pick_inherit
  return known === 0 ? t.usage.sub.unseen : t.usage.sub.picked(g.pick_set, known)
}

function GroupsTable({ groups, currency }: { groups: Group[]; currency: string }) {
  const S = t.usage.sub
  const share = useMemo(() => subagentShares(groups), [groups])
  if (groups.length === 0) return <div className="px-4 py-8 text-center text-sm text-fg-3">{S.empty}</div>
  return (
    <>
      <div className="divide-y divide-line md:hidden">
        {groups.map((g, i) => (
          <div key={g.key} className="px-3.5 py-2.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex min-w-0 items-center gap-1.5">
                <Badge tone="outline" className="shrink-0">
                  {displayUsageRole(g.role ?? '', g.role_label)}
                </Badge>
                <span className="truncate font-mono text-[12px] text-fg">{g.model}</span>
              </div>
              <div className="shrink-0 whitespace-nowrap">
                <Cost cost={g.estimated_cost} priced={g.priced} hasUnpriced={g.has_unpriced} currency={currency} />
              </div>
            </div>
            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px] text-fg-2 tabular">
              <span>{S.count(g.count)}</span>
              <span className="text-fg-3">
                {S.colPicked} {pickedText(g)}
              </span>
              <span className="text-fg-3">{fmtTokens(g.total_tokens)}</span>
              <span className="text-fg-3">
                {S.colAvgDur} {g.avg_duration_ms != null ? durationMs(g.avg_duration_ms) : S.unseen}
              </span>
              <span className="font-medium text-fg">{fmtSharePct(share.pcts[i])}</span>
            </div>
          </div>
        ))}
      </div>
      <div className="hidden overflow-x-auto md:block">
        <table className="w-full min-w-[820px] border-collapse text-[12.5px]">
          <thead>
            <tr className="border-b border-line bg-sunken/45 text-left text-[11.5px] text-fg-3">
              <th className="px-3.5 py-2 font-medium">{S.colRole}</th>
              <th className="px-2.5 py-2 font-medium">{S.colModel}</th>
              <th className="px-2.5 py-2 text-right font-medium">{S.colCount}</th>
              <th className="px-2.5 py-2 text-right font-medium">{S.colPicked}</th>
              <th className="px-2.5 py-2 text-right font-medium">{S.colTotal}</th>
              <th className="px-2.5 py-2 text-right font-medium">{S.colCost}</th>
              <th className="px-2.5 py-2 text-right font-medium">{S.colAvgDur}</th>
              <th className="px-3.5 py-2 text-right font-medium">
                <Tip content={S.shareBy[share.basis]}>
                  <span className="cursor-help underline decoration-dotted underline-offset-2">{S.colShare}</span>
                </Tip>
              </th>
            </tr>
          </thead>
          <tbody>
            {groups.map((g, i) => (
              <tr key={g.key} className="border-b border-line last:border-b-0">
                <td className="h-[44px] px-3.5 font-medium whitespace-nowrap text-fg">{displayUsageRole(g.role ?? '', g.role_label)}</td>
                <td className="h-[44px] max-w-[240px] px-2.5">
                  <Tip truncated content={g.model}>
                    <span className="block truncate font-mono text-[12px] text-fg">{g.model}</span>
                  </Tip>
                </td>
                <td className="h-[44px] px-2.5 text-right text-fg tabular">{g.count}</td>
                <td className="h-[44px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">
                  <Tip content={S.pickedTip(g.pick_set, g.pick_inherit, g.pick_unknown)}>
                    <span className={g.pick_set + g.pick_inherit === 0 ? 'text-fg-3' : undefined}>{pickedText(g)}</span>
                  </Tip>
                </td>
                <td className="h-[44px] px-2.5 text-right font-semibold whitespace-nowrap text-fg tabular">{fmtTokens(g.total_tokens)}</td>
                <td className="h-[44px] px-2.5 text-right whitespace-nowrap tabular">
                  <Cost cost={g.estimated_cost} priced={g.priced} hasUnpriced={g.has_unpriced} currency={currency} />
                </td>
                <td className="h-[44px] px-2.5 text-right whitespace-nowrap text-fg-2 tabular">
                  {g.avg_duration_ms != null ? durationMs(g.avg_duration_ms) : <Unseen />}
                </td>
                <td className="h-[44px] px-3.5">
                  <div className="flex items-center justify-end gap-2">
                    <div className="h-1.5 w-20 overflow-hidden rounded-full bg-sunken">
                      <div className="h-full rounded-full bg-accent" style={{ width: `${Math.min(100, share.pcts[i])}%` }} />
                    </div>
                    <span className="w-9 text-right font-medium text-fg tabular">{fmtSharePct(share.pcts[i])}</span>
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  )
}

function ItemsTable({ items, total, currency, resetKey }: { items: Row[]; total: number; currency: string; resetKey: unknown }) {
  const U = t.usage
  const S = U.sub
  const openSession = useOpenSession()
  const [role, setRole] = useState('')
  const [model, setModel] = useState('')
  const [pick, setPick] = useState<SubagentPickFilter>('')
  const [sort, setSort] = useState<SubagentSortKey>('cost')
  const [visible, setVisible] = useState(PAGE)
  useEffect(() => setVisible(PAGE), [role, model, pick, sort, resetKey])

  const roles = useMemo(() => {
    const m = new Map<string, string>()
    for (const r of items) m.set(r.role || '__none__', displayUsageRole(r.role ?? '', r.role_label))
    return [...m.entries()]
  }, [items])
  const models = useMemo(() => [...new Set(items.map((r) => r.model))].sort(), [items])
  const rows = useMemo(() => sortSubagents(filterSubagents(items, { role, model, pick }), sort), [items, role, model, pick, sort])
  const shown = rows.slice(0, visible)

  return (
    <>
      <div className="flex flex-wrap items-center gap-2 border-b border-line bg-sunken/35 px-3.5 py-2">
        <Select value={role} onChange={setRole} label={U.allRoles}>
          <option value="">{U.allRoles}</option>
          {roles.map(([k, label]) => (
            <option key={k} value={k}>
              {label}
            </option>
          ))}
        </Select>
        <Select value={model} onChange={setModel} label={U.allModels}>
          <option value="">{U.allModels}</option>
          {models.map((m) => (
            <option key={m} value={m}>
              {m}
            </option>
          ))}
        </Select>
        <Select value={pick} onChange={(v) => setPick(v as SubagentPickFilter)} label={S.colPick}>
          {PICKS.map((p) => (
            <option key={p} value={p}>
              {S.pickFilter[p]}
            </option>
          ))}
        </Select>
        <Select value={sort} onChange={(v) => setSort(v as SubagentSortKey)} label={S.sortLabel}>
          {SORTS.map((k) => (
            <option key={k} value={k}>
              {S.sort[k]}
            </option>
          ))}
        </Select>
        <span className="ml-auto text-[11.5px] text-fg-3 tabular">{S.shown(shown.length, rows.length)}</span>
      </div>

      {rows.length === 0 ? (
        <div className="px-4 py-8 text-center text-sm text-fg-3">{S.empty}</div>
      ) : (
        <>
          <div className="divide-y divide-line md:hidden">
            {shown.map((r) => (
              <div key={`${r.session_key}/${r.agent_id}`} className="px-3.5 py-2.5">
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0 flex-1">
                    <TaskName r={r} onOpen={() => openSession(r.session_key)} />
                  </div>
                  <div className="shrink-0 text-[13px] tabular">
                    <Cost cost={r.estimated_cost} priced={r.priced} hasUnpriced={r.has_unpriced} currency={currency} />
                  </div>
                </div>
                <div className="mt-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11.5px]">
                  <span className="max-w-full truncate font-mono text-[11px] text-fg">{r.model}</span>
                  <Pick r={r} />
                  <Duration r={r} />
                  <span className="text-fg-3 tabular">{fmtTokens(r.total_tokens)}</span>
                </div>
                <div className="mt-1 flex min-w-0 items-center gap-1 text-[11.5px]">
                  <span className="shrink-0 text-fg-3">{S.colTier}：</span>
                  <div className="min-w-0 flex-1">
                    <TierReason r={r} />
                  </div>
                </div>
              </div>
            ))}
          </div>
          <div className="hidden overflow-x-auto md:block">
            <table className="w-full min-w-[1040px] table-fixed border-collapse text-[12.5px]">
              <colgroup>
                <col className="w-[25%]" />
                <col className="w-[15%]" />
                <col className="w-[15%]" />
                <col className="w-[21%]" />
                <col className="w-[8%]" />
                <col className="w-[7%]" />
                <col className="w-[9%]" />
              </colgroup>
              <thead>
                <tr className="border-b border-line bg-sunken/45 text-left text-[11.5px] text-fg-3">
                  <th className="px-3.5 py-2 font-medium">
                    {S.colTask} · {S.colSession}
                  </th>
                  <th className="px-2.5 py-2 font-medium">{S.colActual}</th>
                  <th className="px-2.5 py-2 font-medium">{S.colPick}</th>
                  <th className="px-2.5 py-2 font-medium">{S.colTier}</th>
                  <th className="px-2.5 py-2 text-right font-medium">{S.colDuration}</th>
                  <th className="px-2.5 py-2 text-right font-medium">{S.colTotal}</th>
                  <th className="px-3.5 py-2 text-right font-medium">{S.colCost}</th>
                </tr>
              </thead>
              <tbody>
                {shown.map((r) => (
                  <tr key={`${r.session_key}/${r.agent_id}`} className="border-b border-line last:border-b-0">
                    <td className="h-[54px] px-3.5">
                      <TaskName r={r} onOpen={() => openSession(r.session_key)} />
                    </td>
                    <td className="h-[54px] px-2.5">
                      <Tip truncated content={(r.models ?? []).join('、')}>
                        <span className="block truncate font-mono text-[12px] text-fg">{r.model}</span>
                      </Tip>
                    </td>
                    <td className="h-[54px] px-2.5">
                      <Pick r={r} />
                    </td>
                    <td className="h-[54px] px-2.5">
                      <TierReason r={r} />
                    </td>
                    <td className="h-[54px] px-2.5 text-right whitespace-nowrap">
                      <Duration r={r} />
                    </td>
                    <td className="h-[54px] px-2.5 text-right font-semibold whitespace-nowrap text-fg tabular">{fmtTokens(r.total_tokens)}</td>
                    <td className="h-[54px] px-3.5 text-right whitespace-nowrap tabular">
                      <Cost cost={r.estimated_cost} priced={r.priced} hasUnpriced={r.has_unpriced} currency={currency} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
      {(rows.length > shown.length || total > items.length) && (
        <div className="flex flex-wrap items-center justify-center gap-3 border-t border-line bg-surface-2/60 px-4 py-2.5">
          {total > items.length && <span className="text-xs text-fg-3">{S.capped(items.length)}</span>}
          {rows.length > shown.length && (
            <Button size="sm" variant="secondary" onClick={() => setVisible((v) => v + PAGE)}>
              {U.dim.showMore}
            </Button>
          )}
        </div>
      )}
    </>
  )
}

function MainModelsTable({ rows, currency }: { rows: MainRow[]; currency: string }) {
  const S = t.usage.sub
  if (rows.length === 0) return <div className="px-4 py-8 text-center text-sm text-fg-3">{S.mainEmpty}</div>
  return (
    <div className="divide-y divide-line">
      {rows.map((m) => (
        <div key={m.key} className="flex h-[44px] items-center gap-3 px-3.5 text-[12.5px]">
          <div className="w-14 shrink-0">
            <Badge tone="outline">{displayUsageRole(m.role ?? '', m.role_label)}</Badge>
          </div>
          <div className="flex shrink-0 items-center gap-1">
            {(m.tools ?? []).map((tool) => (
              <Tip key={tool} content={toolLabel(tool)}>
                <span>
                  <ToolMark tool={tool} className="size-[18px]" />
                </span>
              </Tip>
            ))}
          </div>
          <Tip truncated content={m.model}>
            <span className="min-w-0 flex-1 truncate font-mono text-[12px] text-fg">{m.model}</span>
          </Tip>
          <span className="shrink-0 text-fg-3 tabular">
            {S.colSessions} {m.sessions}
          </span>
          <span className="w-14 shrink-0 text-right font-semibold text-fg tabular">{fmtTokens(m.total_tokens)}</span>
          <span className="w-24 shrink-0 text-right tabular">
            <Cost cost={m.estimated_cost} priced={m.priced} hasUnpriced={m.has_unpriced} currency={currency} />
          </span>
        </div>
      ))}
    </div>
  )
}

export function UsageSubagentsSection({ data, currency, resetKey }: { data: Schemas['UsageSubagents']; currency: string; resetKey: unknown }) {
  const S = t.usage.sub
  const groups = data.groups ?? []
  const items = data.items ?? []
  const mains = data.main_models ?? []
  const totalCount = groups.reduce((a, g) => a + g.count, 0)
  return (
    <section className="grid grid-cols-1 gap-3.5" data-usage-subagents="">
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-baseline gap-2.5 border-b border-line bg-surface-2 px-4 py-3">
          <h2 className="font-display text-[15.5px] font-semibold text-fg">{S.title}</h2>
          <span className="text-[12px] text-fg-3">{S.groupsTitle}</span>
          <span className="ml-auto text-[11.5px] text-fg-3 tabular">{S.count(totalCount)}</span>
        </div>
        <GroupsTable groups={groups} currency={currency} />
        <div className={cx('border-t border-line bg-surface-2 px-4 py-2.5')}>
          <h3 className="text-[13px] font-semibold text-fg">{S.itemsTitle}</h3>
        </div>
        <ItemsTable items={items} total={data.items_total} currency={currency} resetKey={resetKey} />
      </Card>
      <Card className="overflow-hidden">
        <div className="border-b border-line bg-surface-2 px-4 py-3">
          <h2 className="font-display text-[15.5px] font-semibold text-fg">{S.mainTitle}</h2>
        </div>
        <MainModelsTable rows={mains} currency={currency} />
      </Card>
    </section>
  )
}
