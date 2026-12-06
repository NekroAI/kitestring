import { useEffect, useMemo, useState } from 'react'
import { AlertTriangle, ArrowRight, ArrowRightLeft, Check, ChevronDown, ChevronRight, Copy, CornerDownRight, CornerUpLeft, Lock, Radio } from 'lucide-react'
import { toast } from 'sonner'
import type { Schemas } from '../api/client'
import { useCommsMessage, useCommsRelay } from '../api/queries'
import { t } from '../i18n'
import { peerToolKey } from '../lib/comms'
import { hasDistinctRaw } from '../lib/fold'
import { absTime, copyText, cx, deadlineTime, duration, relTime, shortDuration, wan } from '../lib/util'
import { Badge, Button, ErrorState, Skeleton, Tip } from '../ui/base'
import { ToolGlyph } from '../ui/marks'
import { Panel } from '../ui/overlay'
import { Linkify, RefChip } from '../ui/refmark'
import { PeekScope, RefPeek, usePeek } from './peek'

export type CommsMsg = Schemas['CommsMsg']
export type CommsRelay = Schemas['CommsRelay']
export type CommsSess = Schemas['CommsSession']
export type CommsRcpt = Schemas['Delivery']

export const relayStatusTone: Record<string, 'run' | 'wait' | 'neutral' | 'danger'> = {
  completed: 'run',
  pending: 'wait',
  active: 'wait',
  confirm_pending: 'wait',
  deferred: 'wait',
  expired: 'danger',
  rejected: 'danger',
  canceled: 'neutral',
  revoked: 'neutral',
}

export function relayStatusLabel(r: Pick<CommsRelay, 'status' | 'directive_kind'>): string {
  const S = t.comms.relay.status
  if (r.status === 'completed' && (r.directive_kind === 'stop' || r.directive_kind === 'end' || r.directive_kind === 'role_handoff')) {
    return S.done ?? S.completed
  }
  return S[r.status] ?? r.status
}

export const commsStatusDot: Record<string, string> = { standby: 'bg-run', busy: 'bg-accent', online: 'bg-wait', offline: 'bg-fg-3/50' }
export const commsDeliverTone: Record<string, string> = { delivered: 'text-run', pending_wake: 'text-wait', offline: 'text-fg-3' }
export const commsDeliverDot: Record<string, string> = { delivered: 'bg-run', pending_wake: 'border border-wait', offline: 'bg-fg-3/50' }
export const commsDotOf = (r: CommsRcpt) => (r.held ? 'border border-fg-3' : commsDeliverDot[r.status])

const ts = (iso?: string | null) => (iso ? Date.parse(iso) : 0)
const roleName = (role?: string) => (role ? t.role[role] : '') || ''
const short = (s: string, n: number) => (s.length > n ? s.slice(0, n) + '…' : s)

function deliveryExtra(m: CommsMsg, r: CommsRcpt, now: number, fullUnit = false): string {
  if (r.status === 'delivered' && r.delivered_at) {
    const late = ts(r.delivered_at) - ts(m.created_at)
    if (late >= 2 * 60_000) return t.comms.late(fullUnit ? duration(m.created_at, ts(r.delivered_at)) : shortDuration(m.created_at, ts(r.delivered_at)))
  } else if (r.status === 'pending_wake' && !r.held) {
    return t.comms.waited(fullUnit ? duration(m.created_at, now) : shortDuration(m.created_at, now))
  }
  return ''
}

// PeerChip：通讯页与详情抽屉共用的会话胶囊（R-424）。
// 带在线状态色点、Harness 图标（覆盖 Claude Code / Codex / Antigravity / DSH 与已结束会话）和会话名 / 身份，20px 紧凑高度。
export function PeerChip({
  k,
  role,
  title,
  tool,
  toolKey,
  sessions,
  onPick,
  compact = true,
}: {
  k: string
  role?: string
  title?: string
  tool?: string
  toolKey?: string
  sessions: Map<string, CommsSess>
  onPick?: (k: string) => void
  compact?: boolean
}) {
  const s = sessions.get(k)
  const tk = peerToolKey(k, tool, toolKey, s?.tool)
  const name = s?.name || title
  const maxLen = compact ? 10 : 18
  const label = (s?.name && short(s.name, maxLen)) || roleName(role) || short(title || s?.title || t.comms.untitled(tool || s?.harness || ''), maxLen)
  const tip = [name, roleName(role) || t.comms.noRole, s?.note, tool || s?.harness, s ? s.status_label : t.comms.gone].filter(Boolean).join(t.common.sep)
  return (
    <Tip content={tip}>
      <button
        type="button"
        onClick={(e) => {
          e.stopPropagation()
          onPick?.(k)
        }}
        onKeyDown={(e) => {
          if (e.key === 'Enter' || e.key === ' ') e.stopPropagation()
        }}
        className={cx(
          'inline-flex h-[20px] shrink-0 items-center gap-1 rounded-full border border-line-strong px-1.5 text-[11px] font-medium whitespace-nowrap transition-colors hover:border-accent/60',
          compact ? 'max-w-[6.75rem] sm:max-w-[10.5rem]' : 'max-w-[16rem]',
          s ? 'text-fg-2' : 'text-fg-3',
        )}
      >
        <span className={cx('size-1.5 shrink-0 rounded-full', commsStatusDot[s?.status ?? 'offline'])} />
        {tk && <ToolGlyph tool={tk} className={cx('size-3 shrink-0', !s && 'opacity-70')} />}
        <span className="truncate">{label}</span>
      </button>
    </Tip>
  )
}

function ChainCard({
  m,
  sessions,
  now,
  onSelect,
  onPickSession,
}: {
  m: CommsMsg
  sessions: Map<string, CommsSess>
  now: number
  onSelect: (code: string) => void
  onPickSession: (k: string) => void
}) {
  const rs = m.recipients ?? []
  return (
    <div
      role="button"
      tabIndex={0}
      onClick={() => onSelect(m.code)}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          onSelect(m.code)
        }
      }}
      className="cursor-pointer rounded-xl border border-line bg-surface px-3 py-2.5 text-left transition-colors hover:border-line-strong hover:bg-hover/50 focus-visible:border-accent outline-none"
    >
      <div className="flex min-w-0 items-center gap-1.5 text-[11.5px]">
        {m.system ? (
          <span className="inline-flex h-[20px] shrink-0 items-center rounded-full border border-dashed border-line-strong px-2 text-[11px] whitespace-nowrap text-fg-3">
            {t.comms.system}
            {m.system_label && ` · ${m.system_label}`}
          </span>
        ) : (
          m.from && <PeerChip k={m.from.key} role={m.from.role} title={m.from.title} tool={m.from.tool} toolKey={m.from.tool_key} sessions={sessions} onPick={onPickSession} />
        )}
        <ArrowRight className="size-3 shrink-0 text-fg-3" />
        {m.broadcast ? (
          <span className="inline-flex h-[20px] shrink-0 items-center gap-1 rounded-full border border-line-strong px-2 text-[11px] font-medium whitespace-nowrap text-fg-2">
            <Radio className="size-3" />
            {t.comms.broadcast(rs.length)}
          </span>
        ) : (
          rs[0] && <PeerChip k={rs[0].to} role={rs[0].role} title={rs[0].title} tool={rs[0].tool} toolKey={rs[0].tool_key} sessions={sessions} onPick={onPickSession} />
        )}
        <span className="ml-auto flex shrink-0 items-center gap-1.5 text-fg-3 tabular">
          <span className="font-mono text-[11px]">{m.code}</span>
          <span>{relTime(m.created_at, now)}</span>
        </span>
      </div>
      <div className="mt-1.5 line-clamp-2 text-[12.5px] leading-snug text-fg-2">{m.text}</div>
    </div>
  )
}

function RecipientRow({
  m,
  r,
  sessions,
  now,
  onPickSession,
  showCode,
}: {
  m: CommsMsg
  r: CommsRcpt
  sessions: Map<string, CommsSess>
  now: number
  onPickSession: (k: string) => void
  showCode?: boolean
}) {
  const extra = deliveryExtra(m, r, now, true)
  return (
    <div className="px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <PeerChip k={r.to} role={r.role} title={r.title} tool={r.tool} toolKey={r.tool_key} sessions={sessions} onPick={onPickSession} compact={false} />
        {showCode && r.code && <span className="font-mono text-[11px] text-fg-3">{r.code}</span>}
        <span className={cx('ml-auto flex shrink-0 items-center gap-1.5 text-[12px] whitespace-nowrap', r.held ? 'text-fg-3' : commsDeliverTone[r.status])}>
          <span className={cx('size-1.5 rounded-full', commsDotOf(r))} />
          {r.held ? t.comms.held : r.status_label}
          {extra && <span className="text-fg-3">· {extra}</span>}
        </span>
      </div>
      {r.reason && <div className="mt-1 text-[12px] leading-relaxed text-fg-3">{r.reason}</div>}
    </div>
  )
}

export function CommsDrawer({
  code,
  initial,
  localAll,
  sessions,
  now,
  onClose,
  onSelect,
  onPickSession,
}: {
  code: string | null
  initial?: CommsMsg
  localAll: CommsMsg[]
  sessions: Map<string, CommsSess>
  now: number
  onClose: () => void
  onSelect: (code: string) => void
  onPickSession: (key: string) => void
}) {
  const q = useCommsMessage(code)
  const peek = usePeek(code, code)
  const [rawOpen, setRawOpen] = useState(false)
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    setRawOpen(false)
    setCopied(false)
  }, [code])

  const m = q.data?.message ?? initial

  // 接口返回前，用当前已加载列表即时补上已知的上下游上下文，避免闪烁
  const localIndex = useMemo(() => {
    const byCode = new Map<string, CommsMsg>()
    for (const x of localAll) {
      byCode.set(x.code, x)
      for (const c of x.codes ?? []) byCode.set(c, x)
    }
    return byCode
  }, [localAll])

  const ancestors = useMemo(() => {
    if (q.data) return q.data.ancestors ?? []
    if (!m?.reply_to) return []
    const out: CommsMsg[] = []
    const seen = new Set<string>([m.code, ...(m.codes ?? [])])
    let ref = m.reply_to
    for (let i = 0; i < 10 && ref; i++) {
      const p = localIndex.get(ref)
      if (!p || seen.has(p.code)) break
      seen.add(p.code)
      out.unshift(p)
      ref = p.reply_to ?? ''
    }
    return out
  }, [q.data, m, localIndex])

  const replies = useMemo(() => {
    if (q.data) return q.data.replies ?? []
    if (!m) return []
    const codes = new Set<string>([m.code, ...(m.codes ?? [])])
    return localAll
      .filter((x) => x.reply_to && codes.has(x.reply_to))
      .sort((a, b) => ts(a.created_at) - ts(b.created_at))
  }, [q.data, m, localAll])

  const rs = m?.recipients ?? []
  const castSum = useMemo(() => {
    if (!m?.broadcast) return ''
    const n = (st: string) => rs.filter((r) => r.status === st && !r.held).length
    return t.comms.castSum(n('delivered'), n('pending_wake'), rs.filter((r) => r.held).length, n('offline'))
  }, [m?.broadcast, rs])

  const onCopy = async () => {
    if (!m) return
    if (await copyText(m.text)) {
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1600)
    }
  }

  const titleNode = (
    <span className="flex flex-wrap items-center gap-2">
      <span className="font-mono text-[16px] font-semibold text-fg">{m?.code ?? code ?? t.comms.detail.title}</span>
      {m &&
        (m.system ? (
          <span className="inline-flex h-[20px] items-center rounded-full border border-dashed border-line-strong px-2 font-sans text-[11px] font-normal text-fg-3">
            {t.comms.system}
            {m.system_label && ` · ${m.system_label}`}
          </span>
        ) : (
          <span className={cx('inline-flex items-center rounded px-1.5 font-sans text-[11px] leading-[18px] font-medium', m.fyi ? 'border border-dashed border-line-strong text-fg-3' : 'bg-accent-soft text-accent')}>
            {m.fyi ? t.comms.kind.fyi : t.comms.kind.action}
          </span>
        ))}
      {m?.broadcast && (
        <span className="inline-flex h-[20px] items-center gap-1 rounded-full border border-line-strong px-2 font-sans text-[11px] font-medium text-fg-2">
          <Radio className="size-3" />
          {t.comms.broadcast(rs.length)}
        </span>
      )}
    </span>
  )

  const subtitleNode = m ? (
    <span className="tabular">
      {absTime(m.created_at)}
      {t.common.sep}
      {relTime(m.created_at, now)}
    </span>
  ) : undefined

  const aside = peek.stack.length > 0 ? <RefPeek peek={peek} from="" mainLabel={m?.code ?? code ?? undefined} /> : undefined
  const hasChain = !!(m && (m.reply_to || ancestors.length > 0 || replies.length > 0))
  const fromSess = m?.from ? sessions.get(m.from.key) : undefined
  const fromMeta = m?.from
    ? [roleName(m.from.role) || t.comms.noRole, m.from.tool || fromSess?.harness, m.from.note || fromSess?.note].filter(Boolean).join(t.common.sep)
    : ''

  return (
    <PeekScope peek={peek}>
      <Panel open={!!code} onClose={onClose} wide aside={aside} onAsideClose={peek.close} title={titleNode} subtitle={subtitleNode}>
        {!m && q.isPending ? (
          <div className="space-y-4">
            <Skeleton className="h-28 rounded-xl" />
            <Skeleton className="h-40 rounded-xl" />
          </div>
        ) : !m && q.isError ? (
          <ErrorState error={q.error} onRetry={() => q.refetch()} />
        ) : !m ? null : (
          <div className="space-y-5">
            {/* 收发双方与关联需求 */}
            <section className="space-y-3 rounded-xl border border-line bg-surface-2/50 p-3.5">
              {/* 发送方 */}
              <div className="space-y-1">
                <div className="text-[11.5px] font-medium text-fg-3">{t.comms.detail.from}</div>
                <div className="flex flex-wrap items-center gap-2">
                  {m.system ? (
                    <span className="inline-flex h-[20px] items-center rounded-full border border-dashed border-line-strong px-2 text-[11px] text-fg-3">
                      {t.comms.system}
                      {m.system_label && ` · ${m.system_label}`}
                    </span>
                  ) : (
                    m.from && (
                      <>
                        <PeerChip k={m.from.key} role={m.from.role} title={m.from.title} tool={m.from.tool} toolKey={m.from.tool_key} sessions={sessions} onPick={onPickSession} compact={false} />
                        {m.from.agent && (
                          <span className="inline-flex items-center rounded-md border border-line bg-surface px-1.5 py-0.5 text-[11.5px] text-fg-2">
                            {t.comms.sub} {m.from.agent_name || m.from.agent}
                          </span>
                        )}
                      </>
                    )
                  )}
                </div>
                {fromMeta && <div className="text-[12px] text-fg-3">{fromMeta}</div>}
              </div>

              {/* 收件方 */}
              <div className="space-y-1.5 border-t border-line/70 pt-3">
                <div className="flex flex-wrap items-center gap-2 text-[11.5px] font-medium text-fg-3">
                  <span>{m.broadcast ? t.comms.detail.toMany(rs.length) : t.comms.detail.to}</span>
                  {castSum && <span className="ml-auto font-normal text-fg-3 tabular">{castSum}</span>}
                </div>
                {rs.length > 0 && (
                  <div className="divide-y divide-line/60 overflow-hidden rounded-lg border border-line bg-surface">
                    {rs.map((r, i) => (
                      <RecipientRow key={r.code || `${r.to}-${i}`} m={m} r={r} sessions={sessions} now={now} onPickSession={onPickSession} showCode={m.broadcast} />
                    ))}
                  </div>
                )}
              </div>

              {/* 关联需求 */}
              {m.requirement && (
                <div className="space-y-1.5 border-t border-line/70 pt-3">
                  <div className="text-[11.5px] font-medium text-fg-3">{t.comms.detail.req}</div>
                  <RefChip code={m.requirement} title={m.requirement_title} size="row" showStatus />
                </div>
              )}
            </section>

            {/* 完整正文与原文折叠 */}
            <section className="space-y-2">
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-[12.5px] font-semibold text-fg-2">{t.comms.detail.body}</h3>
                <Button size="sm" variant="ghost" className="h-7 px-2 text-[12px]" icon={copied ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />} onClick={onCopy}>
                  {copied ? t.common.copied : t.comms.detail.copyBody}
                </Button>
              </div>
              <div className="rounded-xl border border-line bg-surface p-3.5 text-[13.5px] leading-relaxed break-words whitespace-pre-wrap text-fg">
                <Linkify text={m.text} flow />
              </div>
              {hasDistinctRaw(m.text, m.full) && (
                <div>
                  <button
                    type="button"
                    onClick={() => setRawOpen((v) => !v)}
                    aria-expanded={rawOpen}
                    className="inline-flex items-center gap-1 rounded-md px-1 py-0.5 text-[12px] text-fg-3 transition-colors hover:text-fg-2"
                  >
                    {rawOpen ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                    {rawOpen ? t.comms.detail.rawHide : t.comms.detail.rawShow}
                  </button>
                  {rawOpen && (
                    <pre className="mt-1.5 max-h-64 overflow-y-auto rounded-xl border border-line bg-sunken/70 p-3 font-mono text-[12px] leading-relaxed break-words whitespace-pre-wrap text-fg-2">
                      {m.full}
                    </pre>
                  )}
                </div>
              )}
            </section>

            {/* 上下文回复链 */}
            {hasChain && (
              <section className="space-y-3 border-t border-line pt-4">
                <h3 className="text-[12.5px] font-semibold text-fg-2">{t.comms.detail.chain}</h3>

                {(m.reply_to || ancestors.length > 0) && (
                  <div className="space-y-2">
                    <div className="flex items-center gap-1.5 text-[11.5px] text-fg-3">
                      <CornerUpLeft className="size-3.5" />
                      <span>{t.comms.detail.ancestors}</span>
                    </div>
                    {q.isPending && ancestors.length === 0 ? (
                      <Skeleton className="h-16 rounded-xl" />
                    ) : ancestors.length > 0 ? (
                      <div className="relative space-y-2 pl-3 before:absolute before:top-2 before:bottom-2 before:left-1 before:w-px before:bg-line-strong">
                        {ancestors.map((a) => (
                          <ChainCard key={a.code} m={a} sessions={sessions} now={now} onSelect={onSelect} onPickSession={onPickSession} />
                        ))}
                      </div>
                    ) : (
                      m.reply_to && <div className="rounded-xl border border-dashed border-line px-3 py-2.5 text-[12.5px] text-fg-3">{t.comms.detail.missingParent(m.reply_to)}</div>
                    )}
                  </div>
                )}

                {replies.length > 0 && (
                  <div className="space-y-2">
                    <div className="flex items-center gap-1.5 text-[11.5px] text-fg-3">
                      <CornerDownRight className="size-3.5" />
                      <span>{t.comms.detail.replies(replies.length)}</span>
                    </div>
                    <div className="relative space-y-2 pl-3 before:absolute before:top-2 before:bottom-2 before:left-1 before:w-px before:bg-line-strong">
                      {replies.map((r) => (
                        <ChainCard key={r.code} m={r} sessions={sessions} now={now} onSelect={onSelect} onPickSession={onPickSession} />
                      ))}
                    </div>
                  </div>
                )}
              </section>
            )}
          </div>
        )}
      </Panel>
    </PeekScope>
  )
}

// RelayResumeGuide：旧窗口防误关提醒与一键复制 /resume <8位短ID> 指引（D-5068），供交班抽屉与会话详情共用。
export function RelayResumeGuide({
  resumeCmd,
  resumeFullCmd,
  keepWindowTip,
  compact = false,
}: {
  resumeCmd?: string
  resumeFullCmd?: string
  keepWindowTip?: boolean
  compact?: boolean
}) {
  const [copiedKey, setCopiedKey] = useState<'short' | 'full' | null>(null)
  const R = t.comms.relay
  if (!resumeCmd && !resumeFullCmd) return null

  const copy = async (which: 'short' | 'full', text: string) => {
    if (await copyText(text)) {
      setCopiedKey(which)
      toast.success(t.common.copied)
      window.setTimeout(() => setCopiedKey((cur) => (cur === which ? null : cur)), 1600)
    }
  }

  return (
    <div
      data-relay-resume-guide
      className={cx(
        'space-y-2.5 rounded-xl border',
        keepWindowTip ? 'border-wait/45 bg-wait-soft/65' : 'border-line bg-surface-2/60',
        compact ? 'p-3' : 'p-3.5',
      )}
    >
      {keepWindowTip && (
        <div className="flex items-start gap-2">
          <AlertTriangle className="mt-0.5 size-4 shrink-0 text-wait" />
          <div className="min-w-0 flex-1 space-y-0.5">
            <div className="text-[13px] font-semibold text-fg">{R.windowWarnTitle}</div>
            <p className="text-[12px] leading-relaxed text-fg-2">{R.windowWarnBody}</p>
          </div>
        </div>
      )}
      {resumeCmd && (
        <div className="space-y-1">
          <div className="text-[11.5px] font-medium text-fg-3">{R.resumeHere}</div>
          <div className="flex items-center gap-2">
            <code className="min-w-0 flex-1 truncate rounded-lg border border-line bg-surface px-2.5 py-1.5 font-mono text-[12.5px] font-medium text-fg">
              {resumeCmd}
            </code>
            <Button
              size="sm"
              variant="primary"
              className="shrink-0"
              icon={copiedKey === 'short' ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
              onClick={() => void copy('short', resumeCmd)}
            >
              {copiedKey === 'short' ? t.common.copied : R.copyResume}
            </Button>
          </div>
        </div>
      )}
      {resumeFullCmd && !compact && (
        <div className="space-y-1">
          <div className="text-[11.5px] font-medium text-fg-3">{R.resumeOther}</div>
          <div className="flex items-center gap-2">
            <code className="min-w-0 flex-1 truncate rounded-lg border border-line bg-surface/80 px-2.5 py-1 font-mono text-[12px] text-fg-2">
              {resumeFullCmd}
            </code>
            <Button
              size="sm"
              variant="ghost"
              className="shrink-0"
              icon={copiedKey === 'full' ? <Check className="size-3.5 text-run" /> : <Copy className="size-3.5" />}
              onClick={() => void copy('full', resumeFullCmd)}
            >
              {copiedKey === 'full' ? t.common.copied : t.common.copy}
            </Button>
          </div>
        </div>
      )}
    </div>
  )
}

// CommsRelayDrawer：通讯页右侧交班详情抽屉（R-426），查看定向交接单 H-x、新旧会话、上下文占用、三栏交接及 /resume 指引。
export function CommsRelayDrawer({
  code,
  initial,
  sessions,
  now,
  onClose,
  onPickSession,
}: {
  code: string | null
  initial?: CommsRelay
  sessions: Map<string, CommsSess>
  now: number
  onClose: () => void
  onPickSession: (k: string) => void
}) {
  const peek = usePeek(code, code)
  const q = useCommsRelay(code)
  const r = q.data?.relay ?? initial
  const R = t.comms.relay

  const isDirective = !!r && !!r.directive_kind && r.directive_kind !== 'handoff'
  const kindLabel = r?.directive_kind ? (R.directiveKind[r.directive_kind] ?? R.badge) : R.badge

  const titleNode = (
    <span className="flex flex-wrap items-center gap-2">
      <ArrowRightLeft className="size-4 text-accent" />
      <span className="font-mono text-[16px] font-semibold text-fg">{r?.code ?? code ?? R.title}</span>
      {r && (
        <>
          <Badge tone={relayStatusTone[r.status] ?? 'neutral'}>{relayStatusLabel(r)}</Badge>
          {isDirective ? (
            <Badge tone="accent">{kindLabel}</Badge>
          ) : (
            <Badge tone="accent">{R.seq(r.relay_seq)}</Badge>
          )}
          {r.reason === 'card_boundary' ? (
            <Badge tone="accent">{R.cardBoundaryBadge}</Badge>
          ) : r.fresh ? (
            <Badge tone="neutral">{R.freshBadge}</Badge>
          ) : r.directive_kind === 'relay' ? (
            <Badge tone="neutral">{R.normalBadge}</Badge>
          ) : null}
          {r.spawn_mode && <Badge tone="neutral">{R.mode[r.spawn_mode] ?? r.spawn_mode}</Badge>}
        </>
      )}
    </span>
  )

  const subtitleNode = r ? (
    <span className="tabular">
      {absTime(r.created_at)}
      {t.common.sep}
      {relTime(r.created_at, now)}
      {r.reason && R.reason[r.reason] ? `${t.common.sep}${R.reason[r.reason]}` : ''}
    </span>
  ) : undefined

  const aside = peek.stack.length > 0 ? <RefPeek peek={peek} from="" mainLabel={r?.code ?? code ?? undefined} /> : undefined
  const parts = r
    ? ([
        { key: 'doing', label: t.handoff.sections.doing, text: r.doing },
        { key: 'agreements', label: t.handoff.sections.agreements, text: r.agreements },
        { key: 'caveats', label: t.handoff.sections.caveats, text: r.caveats },
      ] as const).filter((p) => (p.text ?? '').trim())
    : []

  return (
    <PeekScope peek={peek}>
      <Panel open={!!code} onClose={onClose} wide aside={aside} onAsideClose={peek.close} title={titleNode} subtitle={subtitleNode}>
        {!r && q.isPending ? (
          <div className="space-y-4">
            <Skeleton className="h-28 rounded-xl" />
            <Skeleton className="h-36 rounded-xl" />
          </div>
        ) : !r && q.isError ? (
          <ErrorState error={q.error} onRetry={() => q.refetch()} />
        ) : !r ? null : (
          <div className="space-y-5" data-comms-relay-drawer={r.code}>
            {/* 新旧会话对照与过户元数据 */}
            <section className="space-y-3 rounded-xl border border-line bg-surface-2/50 p-3.5">
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="space-y-1">
                  <div className="text-[11.5px] font-medium text-fg-3">{R.from}</div>
                  <div className="flex flex-wrap items-center gap-2">
                    <PeerChip
                      k={r.from.key}
                      role={r.from.role}
                      title={r.from.title}
                      tool={r.from.tool}
                      toolKey={r.from.tool_key}
                      sessions={sessions}
                      onPick={onPickSession}
                      compact={false}
                    />
                  </div>
                  <div className="text-[12px] text-fg-3">{[roleName(r.from.role) || t.comms.noRole, r.from.tool].filter(Boolean).join(t.common.sep)}</div>
                </div>

                <div className="space-y-1">
                  <div className="text-[11.5px] font-medium text-fg-3">{R.to}</div>
                  {r.to ? (
                    <>
                      <div className="flex flex-wrap items-center gap-2">
                        <PeerChip
                          k={r.to.key || r.to_conv_id || r.code}
                          role={r.to.role}
                          title={r.to_title || r.to.title}
                          tool={r.to.tool}
                          toolKey={r.to.tool_key}
                          sessions={sessions}
                          onPick={r.to.key ? onPickSession : undefined}
                          compact={false}
                        />
                        {r.to_short_id && <span className="font-mono text-[11.5px] text-fg-3">{r.to_short_id}</span>}
                      </div>
                      <div className="text-[12px] text-fg-3">{[roleName(r.to.role) || t.comms.noRole, r.to.tool].filter(Boolean).join(t.common.sep)}</div>
                    </>
                  ) : (
                    <div className="text-[12.5px] text-fg-3">{R.waitingTarget}</div>
                  )}
                </div>
              </div>
              {r.spawn_mode === 'headless' && r.to_conv_id && (
                <p className="text-[12px] leading-5 text-fg-2" data-relay-headless-hint>
                  {R.headlessHint(r.to_conv_id)}
                </p>
              )}

              <div className="flex flex-wrap items-center gap-x-5 gap-y-2 border-t border-line/70 pt-3 text-[12.5px]">
                {r.context_tokens > 0 && (
                  <div className="flex items-center gap-1.5">
                    <span className="text-fg-3">{R.context}</span>
                    <span className="font-medium text-fg tabular">
                      {R.contextVal(wan(r.context_tokens), r.context_max > 0 ? wan(r.context_max) : undefined)}
                    </span>
                  </div>
                )}
                {r.keep_online_until && (
                  <div className="flex items-center gap-1.5 text-accent">
                    <Lock className="size-3.5" />
                    <span>
                      {R.keepOnline} · {deadlineTime(r.keep_online_until, now)}
                    </span>
                  </div>
                )}
                {(r.auth_code || r.authorized_by) && (
                  <div className="flex flex-wrap items-center gap-1.5 text-fg-2">
                    <span className="text-fg-3">{isDirective ? R.issuer : R.auth}</span>
                    <span className="font-medium text-fg">
                      {r.auth_role === 'user' ? R.authByUser : r.authorized_by ? R.authByPM(r.authorized_by) : R.cardBoundaryBadge}
                    </span>
                    {r.auth_code && r.auth_code !== r.code && <span className="font-mono text-[11.5px] text-fg-3">{r.auth_code}</span>}
                    {r.auth_reason && <span className="text-fg-2">· {R.reasonPrefix(r.auth_reason)}</span>}
                  </div>
                )}
                {r.timeout_outcome && (
                  <div className="flex flex-wrap items-center gap-1.5 text-danger">
                    <span className="text-fg-3">{R.timeoutFallback}</span>
                    <span className="font-medium">{R.timeoutOutcome[r.timeout_outcome] ?? r.timeout_outcome}</span>
                  </div>
                )}
                {r.confirm_code && (
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="text-fg-3">{R.confirmRef}</span>
                    <RefChip code={r.confirm_code} />
                  </div>
                )}
              </div>

              {r.defer_reason && (
                <div className="space-y-1 border-t border-line/70 pt-3 text-[12.5px]">
                  <div className="flex items-center gap-2 text-[11.5px] font-medium text-wait">
                    <span>{R.deferReason}</span>
                    {r.deferred_at && <span className="text-fg-3 tabular">{absTime(r.deferred_at)}</span>}
                  </div>
                  <div className="break-words whitespace-pre-wrap text-fg-2">{r.defer_reason}</div>
                </div>
              )}

              {r.reject_reason && (
                <div className="space-y-1 border-t border-line/70 pt-3 text-[12.5px]">
                  <div className="text-[11.5px] font-medium text-danger">{R.rejectReason}</div>
                  <div className="break-words whitespace-pre-wrap text-fg-2">{r.reject_reason}</div>
                </div>
              )}

              {(r.requirements ?? []).length > 0 && (
                <div className="space-y-1.5 border-t border-line/70 pt-3">
                  <div className="text-[11.5px] font-medium text-fg-3">{R.reqs}</div>
                  <div className="flex flex-wrap gap-1.5">
                    {(r.requirements ?? []).map((reqCode) => (
                      <RefChip key={reqCode} code={reqCode} />
                    ))}
                  </div>
                </div>
              )}
            </section>

            {/* D-5068 旧窗口防误关提示与一键复制 /resume 命令 */}
            <RelayResumeGuide resumeCmd={r.resume_cmd} resumeFullCmd={r.resume_full_cmd} keepWindowTip={r.keep_window_tip} />

            {/* 附带新任务 */}
            {r.task && (
              <section className="space-y-2">
                <h3 className="text-[12.5px] font-semibold text-fg-2">{R.task}</h3>
                <div className="rounded-xl border border-line bg-surface p-3.5 text-[13.5px] leading-relaxed break-words whitespace-pre-wrap text-fg">
                  <Linkify text={r.task} flow />
                </div>
              </section>
            )}

            {/* 三栏交接内容 */}
            {parts.length > 0 && (
              <section className="space-y-2">
                <h3 className="text-[12.5px] font-semibold text-fg-2">{R.handoffBody}</h3>
                <div className="divide-y divide-line/70 overflow-hidden rounded-xl border border-line bg-surface">
                  {parts.map((p) => (
                    <div key={p.key} className="space-y-1 p-3.5">
                      <div className="text-[11.5px] font-medium text-fg-3">{p.label}</div>
                      <div className="text-[13.5px] leading-relaxed break-words whitespace-pre-wrap text-fg">
                        <Linkify text={p.text ?? ''} flow />
                      </div>
                    </div>
                  ))}
                </div>
              </section>
            )}
          </div>
        )}
      </Panel>
    </PeekScope>
  )
}
