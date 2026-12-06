import { useState } from 'react'
import { Link } from 'react-router'
import { ChevronRight, CircleCheck, ExternalLink, Undo2 } from 'lucide-react'
import { useToday, useUsage, type TodayCommit } from '../api/queries'
import { t } from '../i18n'
import { fmtApproxMoney, fmtHitPct, fmtInt, fmtTokens, hitBadgeTone } from '../lib/usage'
import { cx } from '../lib/util'
import { OrBlank, Skeleton, Tip } from '../ui/base'
import { RefChip } from '../ui/refmark'
import { shortSha } from './commits'
import { useOpenReq } from './nav'
import { useScope } from './scope'

// 工作台左栏无待处理事项时的「今日情况」汇总（R-516，D-7674、D-7794）：
//   - 不做悬浮卡片：直接置于左栏留白空间内居中排版，去掉卡片底色、描边与阴影，与画布融为一体
//   - 今天验收通过的需求（总条数 + 最近几条，点开进右侧需求抽屉）
//   - commits 表里今天的提交（总条数 + 已有正式记录的 CI 结论说明 + 最近几条，可点开）
//   - 今日用量（总 Token / 新计算、估算花费、缓存命中率，无框分隔排布，可点进用量页）
// 只用纸鸢有正式记录的数据，不显示部署、发版（原则 11）；不重复页头与右栏（原则 5）；样式克制、不刻意。

const PREVIEW = 3

const ciText: Record<string, string> = {
  success: 'text-run',
  failure: 'text-danger',
  pending: 'text-wait',
}

const ciDot: Record<string, string> = {
  success: 'bg-run',
  failure: 'bg-danger',
  pending: 'bg-wait',
}

const hitText: Record<ReturnType<typeof hitBadgeTone>, string> = {
  run: 'text-run',
  wait: 'text-wait',
  reply: 'text-reply',
  neutral: 'text-fg-3',
}

function fmtClock(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

// CommitCISummary：仅在有正式 CI 记录时展示；若只有部分提交有 CI 记录，写明「其中 n 条 CI 通过」，避免误读为其余失败。
function CommitCISummary({ total, ci }: { total: number; ci?: { success: number; failure: number; pending: number } }) {
  if (!ci) return null
  const recorded = ci.success + ci.failure + ci.pending
  if (recorded <= 0) return null
  const T = t.desk.today
  const partial = recorded < total
  const parts: { key: string; cls: string; label: string }[] = []
  if (ci.failure > 0) parts.push({ key: 'f', cls: 'text-danger', label: partial ? T.ciPartFail(ci.failure) : T.ciFail(ci.failure) })
  if (ci.pending > 0) parts.push({ key: 'p', cls: 'text-wait', label: partial ? T.ciPartPend(ci.pending) : T.ciPend(ci.pending) })
  if (ci.success > 0) parts.push({ key: 's', cls: 'text-run', label: partial ? T.ciPartPass(ci.success) : T.ciPass(ci.success) })
  return (
    <span className="inline-flex flex-wrap items-baseline gap-1 text-[11px] font-normal">
      <span aria-hidden className="text-line-strong">·</span>
      {partial && <span className="text-fg-3">{T.ciAmong}</span>}
      {parts.map((p, i) => (
        <span key={p.key} className="inline-flex items-baseline gap-1">
          {i > 0 && <span aria-hidden className="text-line-strong">·</span>}
          <span className={p.cls}>{p.label}</span>
        </span>
      ))}
    </span>
  )
}

function CommitRow({ c, onOpenReq, phone, multiProject }: { c: TodayCommit; onOpenReq: (code: string) => void; phone?: boolean; multiProject: boolean }) {
  const sha = shortSha(c.sha)
  const codes = c.req_codes ?? []
  const reqCode = codes[0]
  const text = c.subject || codes.join('、') || sha
  const tip = [multiProject && c.project_name ? `「${c.project_name}」` : '', text].filter(Boolean).join(' ')

  const content = (
    <>
      {c.reverts && <Undo2 className="size-3 shrink-0 text-fg-3" />}
      <code className="shrink-0 rounded bg-fg/[0.06] px-1 py-px font-mono text-[11px] leading-4 text-fg-2 dark:bg-fg/[0.09]">{sha}</code>
      <span className="min-w-0 flex-1 truncate text-fg-2 group-hover:text-fg" title={tip}>
        {text}
      </span>
      {c.ci && (
        c.ci.url ? (
          <a
            href={c.ci.url}
            target="_blank"
            rel="noreferrer"
            onClick={(e) => e.stopPropagation()}
            title={t.commits.ci[c.ci.state]}
            className={cx('inline-flex shrink-0 items-center gap-1 text-[11px] hover:underline', ciText[c.ci.state] ?? 'text-fg-3')}
          >
            <span className={cx('size-1.5 rounded-full', ciDot[c.ci.state] ?? 'bg-fg-3')} />
            <span>{t.commits.ci[c.ci.state]}</span>
            <ExternalLink className="size-2.5 opacity-70" />
          </a>
        ) : (
          <span className={cx('inline-flex shrink-0 items-center gap-1 text-[11px]', ciText[c.ci.state] ?? 'text-fg-3')}>
            <span className={cx('size-1.5 rounded-full', ciDot[c.ci.state] ?? 'bg-fg-3')} />
            <span>{t.commits.ci[c.ci.state]}</span>
          </span>
        )
      )}
      <span className="shrink-0 text-[11px] text-fg-3 tabular">{fmtClock(c.at)}</span>
    </>
  )

  const cls = cx(
    'group flex w-full min-w-0 items-center gap-1.5 rounded-lg px-1.5 text-left transition-colors outline-none',
    phone ? 'min-h-[34px] py-1 text-[13px]' : 'py-[4px] text-[12.5px]',
  )
  const hoverCls = 'hover:bg-fg/[0.04] focus-visible:bg-fg/[0.04] dark:hover:bg-fg/[0.06] dark:focus-visible:bg-fg/[0.06]'

  if (reqCode) {
    return (
      <li>
        <div
          role="button"
          tabIndex={0}
          onClick={() => onOpenReq(reqCode)}
          onKeyDown={(e) => {
            if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
              e.preventDefault()
              onOpenReq(reqCode)
            }
          }}
          className={cx(cls, 'cursor-pointer', hoverCls)}
        >
          {content}
        </div>
      </li>
    )
  }

  if (c.url) {
    return (
      <li>
        <a href={c.url} target="_blank" rel="noreferrer" className={cx(cls, hoverCls)}>
          {content}
        </a>
      </li>
    )
  }

  return (
    <li>
      <div className={cls}>{content}</div>
    </li>
  )
}

export function TodaySummary({ phone }: { phone?: boolean }) {
  const sc = useScope()
  const openReq = useOpenReq()
  const todayQ = useToday(sc.query)
  const usageQ = useUsage({ range: 'today', ...sc.query }, { refetchInterval: 60_000 })
  const [accOpen, setAccOpen] = useState(false)
  const [comOpen, setComOpen] = useState(false)

  const T = t.desk.today
  const d = todayQ.data
  const ov = usageQ.data?.overview
  const currency = usageQ.data?.currency || '$'
  const multiProject = sc.scope.kind !== 'project'

  const acceptedCount = d?.accepted_count ?? 0
  const accepted = d?.accepted ?? []
  const commitsCount = d?.commits_count ?? 0
  const commits = d?.commits ?? []
  const ci = d?.commits_ci
  const hasUsage = !!ov && (ov.total_tokens > 0 || ov.requests > 0)
  const loading = todayQ.isPending && usageQ.isPending
  const allEmpty = !loading && acceptedCount === 0 && commitsCount === 0 && !hasUsage

  const shownAccepted = accOpen ? accepted : accepted.slice(0, PREVIEW)
  const shownCommits = comOpen ? commits : commits.slice(0, PREVIEW)
  const accMore = accepted.length - PREVIEW
  const comMore = commits.length - PREVIEW

  const costText = (() => {
    if (!ov) return null
    if (ov.estimated_cost != null) return fmtApproxMoney(ov.estimated_cost, currency)
    if (ov.has_unpriced) return t.usage.unpriced
    return null
  })()

  return (
    <section
      aria-label={T.title}
      className={cx(
        'w-full shrink-0',
        phone ? 'mx-auto max-w-[420px] px-1 py-1.5' : 'my-auto px-2.5 py-5',
      )}
    >
      {/* 居中克制页眉：直接置于画布留白内，无悬浮卡片层 */}
      <header className="flex flex-col items-center text-center">
        <CircleCheck className="size-5 text-run/85" strokeWidth={1.75} />
        <h3 className="mt-1.5 font-display text-[16px] font-bold tracking-wider text-fg">{t.desk.allClear}</h3>
        <div className="mt-1 flex items-center gap-2 text-[11.5px] tracking-widest text-fg-3">
          <span aria-hidden className="h-px w-4 bg-line-strong/80" />
          <span>{T.title}</span>
          <span aria-hidden className="h-px w-4 bg-line-strong/80" />
        </div>
      </header>

      {loading ? (
        <div className="mt-5 space-y-2.5 border-t border-dashed border-line pt-4">
          <Skeleton className="h-4 w-2/3" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-10 w-full rounded-lg" />
        </div>
      ) : allEmpty ? (
        <p className="mt-4 text-center text-[12.5px] text-fg-3">{T.empty}</p>
      ) : (
        <div className={cx('border-t border-dashed border-line', phone ? 'mt-3.5 space-y-3 pt-3' : 'mt-5 space-y-3.5 pt-4')}>
          {/* 1. 今天验收通过的需求 */}
          {acceptedCount > 0 && (
            <div>
              <div className="mb-1 flex items-center justify-between gap-2 text-[12px]">
                <span className="flex items-baseline gap-1.5 font-medium text-fg-2 tabular">
                  <span>{T.accepted}</span>
                  <span className="font-semibold text-fg">{acceptedCount}</span>
                </span>
                {accMore > 0 ? (
                  <button
                    type="button"
                    onClick={() => setAccOpen((v) => !v)}
                    className="rounded px-1 text-[11.5px] text-fg-3 transition-colors outline-none hover:text-accent focus-visible:text-accent"
                  >
                    {accOpen ? t.common.collapse : acceptedCount > accepted.length ? T.expandMore : T.expand(accMore)}
                  </button>
                ) : (
                  acceptedCount > accepted.length && (
                    <Link to={sc.to('requirements')} className="inline-flex items-center gap-0.5 text-[11.5px] text-fg-3 hover:text-accent">
                      {T.allReqs}
                      <ChevronRight className="size-3" />
                    </Link>
                  )
                )}
              </div>
              <ul className="-mx-1.5">
                {shownAccepted.map((r) => (
                  <li key={r.code}>
                    <div
                      role="button"
                      tabIndex={0}
                      onClick={() => openReq(r.code)}
                      onKeyDown={(e) => {
                        if (e.target === e.currentTarget && (e.key === 'Enter' || e.key === ' ')) {
                          e.preventDefault()
                          openReq(r.code)
                        }
                      }}
                      className={cx(
                        'group flex w-full min-w-0 cursor-pointer items-center gap-1.5 rounded-lg px-1.5 text-left transition-colors outline-none hover:bg-fg/[0.04] focus-visible:bg-fg/[0.04] dark:hover:bg-fg/[0.06] dark:focus-visible:bg-fg/[0.06]',
                        phone ? 'min-h-[34px] py-1 text-[13px]' : 'py-[4px] text-[12.5px]',
                      )}
                    >
                      <RefChip code={r.code} status="done" title="" link={false} />
                      <span
                        className="min-w-0 flex-1 truncate text-fg-2 group-hover:text-fg"
                        title={[multiProject && r.project_name ? `「${r.project_name}」` : '', r.title].filter(Boolean).join(' ')}
                      >
                        {r.title}
                      </span>
                      <span className="shrink-0 text-[11px] text-fg-3 tabular">{fmtClock(r.at)}</span>
                    </div>
                  </li>
                ))}
              </ul>
              {accOpen && acceptedCount > accepted.length && (
                <div className="mt-1 flex items-center justify-between text-[11px] text-fg-3 tabular">
                  <span>{T.shownOf(accepted.length, acceptedCount)}</span>
                  <Link to={sc.to('requirements')} className="inline-flex items-center gap-0.5 text-accent hover:underline">
                    {T.allReqs}
                    <ChevronRight className="size-3" />
                  </Link>
                </div>
              )}
            </div>
          )}

          {/* 2. 今天提交到主干的提交（commits 表，带 CI 状态） */}
          {commitsCount > 0 && (
            <div className={cx(acceptedCount > 0 && (phone ? 'border-t border-dashed border-line pt-3' : 'border-t border-dashed border-line pt-3.5'))}>
              <div className="mb-1 flex flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-[12px]">
                <span className="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5 font-medium text-fg-2 tabular">
                  <span>{T.commits}</span>
                  <span className="font-semibold text-fg">{commitsCount}</span>
                  <CommitCISummary total={commitsCount} ci={ci} />
                </span>
                {comMore > 0 && (
                  <button
                    type="button"
                    onClick={() => setComOpen((v) => !v)}
                    className="rounded px-1 text-[11.5px] text-fg-3 transition-colors outline-none hover:text-accent focus-visible:text-accent"
                  >
                    {comOpen ? t.common.collapse : commitsCount > commits.length ? T.expandMore : T.expand(comMore)}
                  </button>
                )}
              </div>
              <ul className="-mx-1.5">
                {shownCommits.map((c) => (
                  <CommitRow key={`${c.project_id ?? ''}:${c.sha}`} c={c} onOpenReq={openReq} phone={phone} multiProject={multiProject} />
                ))}
              </ul>
              {comOpen && commitsCount > commits.length && (
                <div className="mt-1 text-[11px] text-fg-3 tabular">{T.shownOf(commits.length, commitsCount)}</div>
              )}
            </div>
          )}

          {/* 3. 今日用量（无框三栏排版，细竖线分隔） */}
          {hasUsage && ov && (
            <div className={cx((acceptedCount > 0 || commitsCount > 0) && (phone ? 'border-t border-dashed border-line pt-3' : 'border-t border-dashed border-line pt-3.5'))}>
              <div className="mb-2 flex items-center justify-between gap-2 text-[12px]">
                <span className="font-medium text-fg-2">{T.usage}</span>
                <Link
                  to={sc.to('usage', 'range=today')}
                  className="inline-flex items-center gap-0.5 text-[11.5px] text-fg-3 transition-colors hover:text-accent"
                >
                  {T.usageDetail}
                  <ChevronRight className="size-3" />
                </Link>
              </div>
              <div className="grid grid-cols-3 divide-x divide-line/90 py-1 text-center">
                <Tip content={T.fresh(fmtTokens(ov.fresh_tokens))}>
                  <div className="min-w-0 px-1.5">
                    <div className="truncate text-[11px] text-fg-3">{T.tokens}</div>
                    <div className="mt-0.5 truncate text-[14px] font-semibold text-fg tabular">{fmtTokens(ov.total_tokens)}</div>
                  </div>
                </Tip>
                <div className="min-w-0 px-1.5">
                  <div className="truncate text-[11px] text-fg-3">{T.cost}</div>
                  <div className="mt-0.5 truncate text-[14px] font-semibold text-fg tabular" title={ov.has_unpriced ? t.usage.hasUnpriced : undefined}>
                    <OrBlank v={costText} />
                  </div>
                </div>
                <div className="min-w-0 px-1.5">
                  <div className="truncate text-[11px] text-fg-3">{T.hitRate}</div>
                  <div className={cx('mt-0.5 truncate text-[14px] font-semibold tabular', hitText[hitBadgeTone(ov.cache_hit_rate)])}>
                    <OrBlank v={fmtHitPct(ov.cache_hit_rate)} />
                  </div>
                </div>
              </div>
              <div className="mt-1.5 flex flex-wrap items-center justify-center gap-x-1.5 gap-y-0.5 text-[11px] text-fg-3 tabular">
                <span>{T.fresh(fmtTokens(ov.fresh_tokens))}</span>
                <span aria-hidden className="text-line-strong">·</span>
                <span>{T.reqs(fmtInt(ov.requests))}</span>
                {ov.has_unpriced && ov.estimated_cost != null && (
                  <>
                    <span aria-hidden className="text-line-strong">·</span>
                    <span>{t.usage.hasUnpriced}</span>
                  </>
                )}
              </div>
            </div>
          )}
        </div>
      )}
    </section>
  )
}
