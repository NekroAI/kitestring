import { useMemo } from 'react'
import { Ban, ScrollText } from 'lucide-react'
import type { Decision } from '../api/client'
import { useProjects } from '../api/queries'
import { t } from '../i18n'
import { diffStat, lineDiff } from '../lib/lineDiff'
import { cx } from '../lib/util'
import { Linkify } from '../ui/refmark'

// 会话申请改项目工作方式（R-493）：请求类审批（request_kind = working_style），request_from 是申请时的全文，request_to 是申请改成的全文。
// 卡片和审批抽屉都显示改前改后对比（按行：删去的标红、新增的标绿），加上理由；批准后纸鸢写入这条决策所属的项目，拒绝不改。
// 批准前项目工作方式被改动过的申请自动作废，显示已作废。

export const isWorkingStyleReq = (d?: Decision | null) => d?.request_kind === 'working_style'

// WorkingStyleDiff：改前改后对比。
export function WorkingStyleDiff({ before, after }: { before: string; after: string }) {
  const lines = useMemo(() => lineDiff(before, after), [before, after])
  if (!lines.length) return <p className="text-sm text-fg-3">{t.ask.workingStyle.empty}</p>
  return (
    <div data-ws-diff className="overflow-hidden rounded-lg border border-line text-[13px] leading-relaxed">
      {lines.map((l, i) => (
        <div
          key={i}
          data-diff={l.kind}
          className={cx(
            'flex gap-2 px-2.5 py-0.5 break-words whitespace-pre-wrap',
            l.kind === 'del' && 'bg-danger/10 text-danger line-through decoration-danger/50',
            l.kind === 'add' && 'bg-run/10 text-fg',
            l.kind === 'same' && 'text-fg-2',
          )}
        >
          <span aria-hidden className={cx('w-3 shrink-0 select-none text-center font-mono', l.kind === 'add' ? 'text-run' : l.kind === 'del' ? 'text-danger' : 'text-fg-3')}>
            {l.kind === 'add' ? '+' : l.kind === 'del' ? '−' : ''}
          </span>
          <span className="min-w-0 flex-1">{l.text || ' '}</span>
        </div>
      ))}
    </div>
  )
}

// WorkingStyleReqLine：「要你处理」卡片的下一行——改了几行 + 理由。
export function WorkingStyleReqLine({ d }: { d: Decision }) {
  const s = diffStat(lineDiff(d.request_from ?? '', d.request_to ?? ''))
  return (
    <span className="min-w-0 truncate">
      {t.ask.workingStyle.stat(s.add, s.del)}
      {d.context ? t.common.sep + d.context : ''}
    </span>
  )
}

// WorkingStyleReqNote：审批抽屉 / 决策卡里的申请内容——项目、改前改后对比、理由、批准 / 拒绝的后果。
export function WorkingStyleReqNote({ d }: { d: Decision }) {
  const projects = useProjects()
  const p = projects.data?.projects.find((x) => x.id === d.project_id)
  const before = d.request_from ?? ''
  const after = d.request_to ?? ''
  const s = diffStat(lineDiff(before, after))
  const changed = !!p && d.status === 'pending' && (p.working_style ?? '') !== before
  const project = p?.name ?? d.project_name ?? ''
  return (
    <div className="space-y-3">
      <div data-ws-req className="space-y-2.5 rounded-xl border border-line bg-surface px-3.5 py-3">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <ScrollText className="size-4 shrink-0 text-fg-3" />
          <span className="text-[15px] font-semibold text-fg">{t.ask.workingStyle.head}</span>
          {project && <span className="text-sm text-fg-3">{project}</span>}
          <span className="ml-auto text-xs text-fg-3 tabular">{t.ask.workingStyle.stat(s.add, s.del)}</span>
        </div>
        <WorkingStyleDiff before={before} after={after} />
        {changed && <p className="text-xs text-danger">{t.ask.workingStyle.changedNow}</p>}
        {d.context && (
          <p className="border-t border-line pt-2.5 text-sm leading-relaxed break-words text-fg">
            <span className="mr-1.5 text-fg-3">{t.ask.status.why}</span>
            <Linkify text={d.context} />
          </p>
        )}
      </div>
      {d.voided ? (
        <div data-voided className="flex items-start gap-2.5 rounded-xl border border-line-strong bg-sunken/70 px-3 py-2.5 text-sm">
          <Ban className="mt-0.5 size-4 shrink-0 text-fg-3" />
          <div className="min-w-0 flex-1 leading-relaxed">
            <div className="font-medium text-fg">{t.ask.workingStyle.voided}</div>
            <div className="text-[13px] text-fg-2">{t.ask.workingStyle.voidedWhy}</div>
          </div>
        </div>
      ) : (
        <p className="text-[13px] leading-relaxed text-fg-3">{t.ask.workingStyle.rule(project)}</p>
      )}
    </div>
  )
}
