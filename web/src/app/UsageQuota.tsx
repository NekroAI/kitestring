import { useState } from 'react'
import { ChevronDown, ChevronRight, TriangleAlert } from 'lucide-react'
import { useDevices } from '../api/queries'
import { t } from '../i18n'
import { AGY_5H_WARN, fmtQuotaPct, harnessQuotas, type HarnessQuotaView, type QuotaDevice } from '../lib/agyQuota'
import { absTime, cx, relTime, useNow } from '../lib/util'
import { Card } from '../ui/base'
import { ToolMark } from './UsageDrawers'

// 用量页下方「订阅额度」（R-626；用户 D-10843 / D-10872 退回，主助理 D-10845 给的结构）：
//   - 排在主要用量统计之后，和页面其他次要信息同一视觉层级：一张普通卡片，每个工具 × 设备一行，细进度条
//   - 每行写 5 小时、每周两种额度的剩余比例和恢复时间；各模型可展开；行尾写「更新于 …」
//   - 以后别的工具能取到额度时往下加一行，不改布局
//   - 5 小时额度剩余不到 20% 时进度条变警示色，配文「5 小时额度即将用完」
//   - 没有任何工具有额度数据时整栏不显示
export function UsageQuotaSection() {
  const devices = useDevices()
  const now = useNow()
  const list = harnessQuotas(devices.data as QuotaDevice[] | undefined)
  if (!list.length) return null
  const Q = t.usage.quota
  return (
    <Card className="p-4" data-usage-quota="">
      <div className="mb-1 flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
        <h2 className="font-display text-[15.5px] font-semibold text-fg">{Q.title}</h2>
        <span className="text-[12px] text-fg-3">{Q.sub}</span>
      </div>
      <div className="divide-y divide-line">
        {list.map((h) => (
          <QuotaRow key={`${h.harness}:${h.device}`} h={h} now={now} />
        ))}
      </div>
    </Card>
  )
}

function QuotaRow({ h, now }: { h: HarnessQuotaView; now: number }) {
  const Q = t.usage.quota
  const [open, setOpen] = useState(false)
  const multi = h.groups.length > 1
  return (
    <div className="py-2.5" data-quota-harness={h.harness}>
      <div className="grid min-w-0 grid-cols-1 items-center gap-x-6 gap-y-2 md:grid-cols-[minmax(160px,220px)_minmax(0,1fr)_minmax(0,1fr)_auto]">
        <div className="flex min-w-0 items-center gap-2">
          <ToolMark tool={h.harness} />
          <span className="truncate text-[13px] font-medium text-fg">{Q.harness[h.harness] ?? h.harness}</span>
          <span className="truncate font-mono text-[11.5px] text-fg-3">{h.device}</span>
        </div>
        {h.windows.map((w) => (
          <div key={w.window} className="min-w-0" data-quota-window={w.window}>
            <div className="flex items-baseline justify-between gap-2 text-[12px] tabular">
              <span className="text-fg-2">{Q.window[w.window] ?? w.window}</span>
              <span className={cx('font-medium', w.warn ? 'text-wait' : 'text-fg')}>{fmtQuotaPct(w.remaining)}</span>
            </div>
            <QuotaBar value={w.remaining} warn={w.warn} className="mt-1 h-1" />
            <div className="mt-1 flex min-w-0 items-center justify-between gap-2 text-[11px] text-fg-3 tabular">
              {w.warn ? (
                <span className="inline-flex min-w-0 items-center gap-1 text-wait">
                  <TriangleAlert className="size-3 shrink-0" aria-hidden />
                  <span className="truncate">{Q.warn5h}</span>
                </span>
              ) : (
                <span />
              )}
              <span className="shrink-0">{w.resetAt ? Q.resetAt(absTime(w.resetAt, now)) : Q.notStarted}</span>
            </div>
          </div>
        ))}
        <div className="flex items-center gap-3 text-[11.5px] md:flex-col md:items-end md:gap-0.5">
          {multi && (
            <button
              type="button"
              onClick={() => setOpen((v) => !v)}
              aria-expanded={open}
              className="inline-flex items-center gap-0.5 rounded-md text-fg-2 transition-colors hover:text-fg"
            >
              {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
              <span>{open ? Q.hideGroups : Q.showGroups}</span>
            </button>
          )}
          <span className="ml-auto shrink-0 text-fg-3 tabular md:ml-0">{Q.checked(relTime(h.checkedAt, now))}</span>
        </div>
      </div>

      {multi && open && (
        <div className="mt-2 grid grid-cols-1 gap-x-6 gap-y-1.5 md:pl-[244px] md:grid-cols-2" data-quota-groups="">
          {h.groups.map((g) => (
            <div key={g.name} className="min-w-0">
              <div className="mb-0.5 truncate text-[11.5px] text-fg-2">{g.name}</div>
              {g.buckets.map((b) => {
                const warn = b.window === '5h' && b.remaining < AGY_5H_WARN
                return (
                  <div key={b.window} className="grid grid-cols-[5em_minmax(0,1fr)_2.75em_10.5em] items-center gap-2 text-[11px] text-fg-3 tabular">
                    <span className="truncate">{Q.window[b.window] ?? b.window}</span>
                    <QuotaBar value={b.remaining} warn={warn} className="h-[3px]" />
                    <span className={cx('text-right', warn ? 'text-wait' : 'text-fg-2')}>{fmtQuotaPct(b.remaining)}</span>
                    <span className="text-right whitespace-nowrap">{b.reset_at ? Q.resetAt(absTime(b.reset_at, now)) : Q.notStarted}</span>
                  </div>
                )
              })}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

function QuotaBar({ value, warn, className }: { value: number; warn: boolean; className?: string }) {
  const pct = Math.max(0, Math.min(1, Number.isFinite(value) ? value : 0)) * 100
  return (
    <div className={cx('w-full overflow-hidden rounded-full bg-line', className)}>
      <div className={cx('h-full rounded-full transition-[width]', warn ? 'bg-wait' : 'bg-fg-3/70')} style={{ width: `${pct}%` }} />
    </div>
  )
}
