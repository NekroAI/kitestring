import { useState } from 'react'
import { ChevronDown, ChevronRight, TriangleAlert } from 'lucide-react'
import { useDevices } from '../api/queries'
import { t } from '../i18n'
import { AGY_5H_WARN, fmtQuotaPct, harnessQuotas, type HarnessQuotaView, type QuotaDevice } from '../lib/agyQuota'
import { absTime, cx, relTime, useNow } from '../lib/util'
import { Card } from '../ui/base'
import { ToolMark } from './UsageDrawers'

// 用量页顶部「订阅额度」一栏（R-626；用户 D-10843 退回，主助理 D-10845 给的版式）：
//   - 每个工具 × 设备一张卡，电脑上横排自动换行、手机上竖排；以后别的工具能取到额度时往后加卡，不改布局
//   - 卡内每个额度（5 小时、每周）一行进度条，写剩余比例和「几点恢复」；各模型组折叠在下方；右下角写「更新于 …」
//   - 5 小时额度剩余不到 20% 时进度条变警示色，配文「5 小时额度即将用完」
//   - 额度是实时上报，不受下方筛选影响；没有上报额度的工具不出卡，都没有时整栏不显示
export function UsageQuotaSection() {
  const devices = useDevices()
  const now = useNow()
  const list = harnessQuotas(devices.data as QuotaDevice[] | undefined)
  if (!list.length) return null
  const Q = t.usage.quota
  return (
    <section data-usage-quota="">
      <div className="mb-2 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5 px-0.5">
        <h2 className="font-display text-[15.5px] font-semibold text-fg">{Q.title}</h2>
        <span className="text-[12px] text-fg-3">{Q.sub}</span>
      </div>
      <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2 xl:grid-cols-3">
        {list.map((h) => (
          <QuotaCard key={`${h.harness}:${h.device}`} h={h} now={now} />
        ))}
      </div>
    </section>
  )
}

function QuotaCard({ h, now }: { h: HarnessQuotaView; now: number }) {
  const Q = t.usage.quota
  const [open, setOpen] = useState(false)
  const multi = h.groups.length > 1
  return (
    <Card className="flex min-w-0 flex-col p-4" data-quota-harness={h.harness}>
      <div className="mb-3 flex min-w-0 items-center gap-2">
        <ToolMark tool={h.harness} />
        <span className="truncate text-[14px] font-semibold text-fg">{Q.harness[h.harness] ?? h.harness}</span>
        <span className="truncate font-mono text-[12px] text-fg-3">{h.device}</span>
      </div>

      <div className="space-y-3.5">
        {h.windows.map((w) => (
          <div key={w.window} className="min-w-0" data-quota-window={w.window}>
            <div className="flex items-baseline justify-between gap-2">
              <span className="text-[12.5px] text-fg-2">{Q.window[w.window] ?? w.window}</span>
              <span className={cx('text-[19px] leading-none font-semibold tracking-tight tabular', w.warn ? 'text-wait' : 'text-fg')}>
                <span className="mr-1 text-[11.5px] font-normal tracking-normal text-fg-3">{Q.remaining}</span>
                {fmtQuotaPct(w.remaining)}
              </span>
            </div>
            <QuotaBar value={w.remaining} warn={w.warn} className="mt-1.5 h-1.5" />
            <div className="mt-1 flex min-w-0 items-center justify-between gap-2 text-[11.5px] tabular">
              {w.warn ? (
                <span className="inline-flex min-w-0 items-center gap-1 font-medium text-wait">
                  <TriangleAlert className="size-3 shrink-0" aria-hidden />
                  <span className="truncate">{Q.warn5h}</span>
                </span>
              ) : (
                <span className="truncate text-fg-3">{multi ? Q.tightestGroup(w.group) : ''}</span>
              )}
              <span className="shrink-0 text-fg-3">{w.resetAt ? Q.resetAt(absTime(w.resetAt, now)) : Q.notStarted}</span>
            </div>
          </div>
        ))}
      </div>

      {multi && open && (
        <div className="mt-3 space-y-2" data-quota-groups="">
          {h.groups.map((g) => (
            <div key={g.name} className="min-w-0 rounded-lg border border-line bg-surface-2 px-3 py-2">
              <div className="mb-1.5 truncate text-[12px] font-medium text-fg">{g.name}</div>
              <div className="space-y-1.5">
                {g.buckets.map((b) => {
                  const warn = b.window === '5h' && b.remaining < AGY_5H_WARN
                  return (
                    <div key={b.window} className="grid grid-cols-[5em_minmax(0,1fr)_2.75em_10.5em] items-center gap-2 text-[11.5px] text-fg-3 tabular">
                      <span className="truncate">{Q.window[b.window] ?? b.window}</span>
                      <QuotaBar value={b.remaining} warn={warn} className="h-1" />
                      <span className={cx('text-right', warn ? 'text-wait' : 'text-fg-2')}>{fmtQuotaPct(b.remaining)}</span>
                      <span className="text-right text-[11px] whitespace-nowrap">{b.reset_at ? Q.resetAt(absTime(b.reset_at, now)) : Q.notStarted}</span>
                    </div>
                  )
                })}
              </div>
            </div>
          ))}
        </div>
      )}

      <div className="mt-auto pt-3">
        <div className="flex items-center gap-2 border-t border-line pt-2 text-[11.5px]">
          {multi && (
            <button
              type="button"
              onClick={() => setOpen((v) => !v)}
              aria-expanded={open}
              className="inline-flex items-center gap-1 rounded-md py-0.5 text-fg-2 transition-colors hover:text-fg"
            >
              {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
              <span>{open ? Q.hideGroups : Q.showGroups(h.groups.length)}</span>
            </button>
          )}
          <span className="ml-auto shrink-0 text-fg-3 tabular">{Q.checked(relTime(h.checkedAt, now))}</span>
        </div>
      </div>
    </Card>
  )
}

function QuotaBar({ value, warn, className }: { value: number; warn: boolean; className?: string }) {
  const pct = Math.max(0, Math.min(1, Number.isFinite(value) ? value : 0)) * 100
  return (
    <div className={cx('w-full overflow-hidden rounded-full bg-line', className)}>
      <div className={cx('h-full rounded-full transition-[width]', warn ? 'bg-wait' : 'bg-run')} style={{ width: `${pct}%` }} />
    </div>
  )
}
