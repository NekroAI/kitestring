import { useState } from 'react'
import { ShieldAlert, Timer } from 'lucide-react'
import type { Decision } from '../api/client'
import { t } from '../i18n'
import { allowOptionsOf, isToolPermReq, type PermOptionLike } from '../lib/toolPerm'
import { cx } from '../lib/util'
import { Badge } from '../ui/base'
import { requestLeft } from './asks'

// 越界操作授权请求（R-639 / D-11072 #5）：纸鸢开启的 agy 会话触发越界或高风险操作时进入「待处理」，
// 仅用户本人可在网页批准或拒绝，15 分钟内未处理自动拒绝。

export { isToolPermReq }

function permOptionText(o: PermOptionLike) {
  const P = t.ask.toolPerm.opt
  if (o.kind === 'allow_once') return P.allowOnce
  if (o.kind === 'allow_always') return P.allowAlways
  if (o.kind === 'reject_once') return P.rejectOnce
  if (o.kind === 'reject_always') return P.rejectAlways
  return o.name || o.option_id
}

export function ToolPermReqNote({
  d,
  now,
  permOption,
  onPermOption,
}: {
  d: Decision
  now: number
  permOption?: string
  onPermOption?: (id: string) => void
}) {
  const [showRaw, setShowRaw] = useState(false)
  const meta = d.perm_meta
  const P = t.ask.toolPerm
  const left = d.status === 'pending' ? requestLeft(d, now) : ''
  const allowOpts = allowOptionsOf(meta?.options)
  const canPickScope = allowOpts.length > 1 && d.status === 'pending' && !!onPermOption
  const summary = (meta?.summary || meta?.title || '').trim()
  const rawInput = (meta?.raw_input || '').trim()
  const hasExtraRaw = !!rawInput && rawInput !== summary
  const modeLabel = meta?.mode ? (t.permMode[meta.mode] ?? meta.mode) : ''

  return (
    <div className="space-y-2.5" data-tool-perm-req={meta?.perm_id || d.code}>
      <div className="flex items-start gap-2.5 rounded-xl border border-wait/30 bg-wait-soft/65 px-3.5 py-3 text-sm">
        <ShieldAlert className="mt-0.5 size-4 shrink-0 text-wait" />
        <div className="min-w-0 flex-1 space-y-2.5 leading-relaxed">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span className="font-medium text-fg">{P.heading}</span>
            {left && (
              <span className="inline-flex items-center gap-1 text-xs font-semibold text-wait tabular">
                <Timer className="size-3.5" />
                {left}
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            {meta?.tool_name && <Badge tone="neutral">{`${P.toolLabel}：${meta.tool_name}`}</Badge>}
            {modeLabel && <Badge tone="neutral">{`${P.modeLabel}：${modeLabel}`}</Badge>}
            {meta?.reason && <Badge tone="wait">{`${P.reasonLabel}：${meta.reason}`}</Badge>}
          </div>
          {summary && (
            <div className="space-y-1">
              <div className="text-xs font-medium text-fg-3">{P.opLabel}</div>
              <pre className="max-h-48 overflow-auto rounded-lg border border-line bg-surface px-3 py-2 font-mono text-[12px] leading-relaxed break-all whitespace-pre-wrap text-fg">
                {summary}
              </pre>
            </div>
          )}
          {hasExtraRaw && (
            <div>
              <button type="button" aria-expanded={showRaw} onClick={() => setShowRaw(!showRaw)} className="text-xs font-medium text-accent hover:underline">
                {showRaw ? P.hideRaw : P.showRaw}
              </button>
              {showRaw && (
                <pre className="mt-1.5 max-h-56 overflow-auto rounded-lg border border-line bg-surface px-3 py-2 font-mono text-[11.5px] leading-relaxed break-all whitespace-pre-wrap text-fg-2">
                  {rawInput}
                </pre>
              )}
            </div>
          )}
          {canPickScope && (
            <div className="space-y-1.5 pt-0.5">
              <div className="text-xs font-medium text-fg-3">{P.scopeLabel}</div>
              <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label={P.scopeLabel}>
                {allowOpts.map((o) => {
                  const on = permOption === o.option_id
                  return (
                    <button
                      key={o.option_id}
                      type="button"
                      role="radio"
                      aria-checked={on}
                      data-perm-option={o.option_id}
                      onClick={() => onPermOption(o.option_id)}
                      className={cx(
                        'rounded-lg border px-2.5 py-1 text-xs font-medium transition',
                        on ? 'border-accent bg-accent-soft text-accent' : 'border-line bg-surface text-fg-2 hover:border-line-strong hover:text-fg',
                      )}
                    >
                      {permOptionText(o)}
                    </button>
                  )
                })}
              </div>
            </div>
          )}
          <div className="text-[12.5px] text-fg-2">{P.rule}</div>
        </div>
      </div>
    </div>
  )
}
