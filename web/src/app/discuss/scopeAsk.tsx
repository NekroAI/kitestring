import { useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { ChevronDown, Plus, X } from 'lucide-react'
import { toast } from 'sonner'
import { errMsg, type Decision } from '../../api/client'
import { scopeOps, useScopeRequest, type ScopeRequest } from '../../api/discuss'
import { useSessions, useShareCandidates } from '../../api/queries'
import { t } from '../../i18n'
import { buildTree, keyOf, type ShareItem } from '../../lib/share'
import { useNow } from '../../lib/util'
import { scopeApproval } from '../../lib/discuss'
import { Badge, Button, Skeleton, Textarea } from '../../ui/base'
import { Linkify, RefChip } from '../../ui/refmark'
import { answerNote } from '../../lib/points'
import { displayState, RoleBadge, StatusPill as SessionPill } from '../../ui/marks'
import { DraftField, DraftHint, useDraft } from '../draft'
import { decDraftKey, decKey } from '../outbox'
import { done, PendingCover, schedule, usePending } from '../verdict'
import { useOpenSession } from '../nav'
import { useScopedTo } from '../scope'
import { sessionTitle } from '../SessionCard'
import { TreePicker } from '../shares'

// 申请修改分享范围（R-621）：讨论里的会话要引用分享范围外的内容时申请，你在审批抽屉里看理由、增减内容后批准或拒绝。
// 只改分享范围（加内容），不改邀请、有效期等别的设置；结果由纸鸢送回申请的会话，讨论里也记一条。

const S = t.discuss.scope
export const isScopeReq = (d?: { request_kind?: string } | null) => d?.request_kind === 'share_scope'
// 待处理列表里的标题：类型词已写「申请修改分享范围」，标题只写讨论
export const scopeReqTitle = (d: { question: string }) => d.question.replace(/^申请修改分享范围：/, '')

const isCode = (s: string) => /^[RPA]-\d+$/.test(s)

function Sec({ title, hint, children, right }: { title: string; hint?: ReactNode; children: ReactNode; right?: ReactNode }) {
  return (
    <section>
      <div className="mb-2 flex items-center gap-2">
        <h4 className="text-[13px] font-medium text-fg-2">{title}</h4>
        {right}
      </div>
      {children}
      {hint && <p className="mt-1.5 text-xs leading-relaxed text-fg-3">{hint}</p>}
    </section>
  )
}

export function ScopeRequestBody({ d, top }: { d: Decision; top: ReactNode }) {
  const q = useScopeRequest(d.code)
  const x = q.data
  if (!x)
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        {top}
        <div className="space-y-3 px-5 py-6">
          <Skeleton className="h-6 w-1/2" />
          <Skeleton className="h-24" />
        </div>
      </div>
    )
  if (x.verdict || x.status !== 'pending') return <ScopeDone key={d.code} d={d} x={x} top={top} />
  return <ScopeForm key={d.code} d={d} x={x} top={top} />
}

function Head({ d, x }: { d: Decision; x: ScopeRequest }) {
  const now = useNow()
  const sessions = useSessions()
  const openSession = useOpenSession()
  const asker = (sessions.data?.sessions ?? []).find((v) => v.key === d.session_key)
  return (
    <div>
      {d.project_name && <div className="text-[12.5px] text-fg-3">{d.project_name}</div>}
      <h3 className="mt-1 font-display text-[22px] leading-snug font-semibold text-fg">{x.title}</h3>
      <div className="mt-1 text-[13px] text-fg-3">
        {S.discussion} <span className="font-mono">{x.discussion}</span>
      </div>
      {asker && (
        <button type="button" onClick={() => openSession(asker.key)} className="mt-3 flex w-full min-w-0 items-center gap-2 rounded-xl border border-line bg-surface px-3 py-2 text-left text-[13px] transition hover:border-line-strong">
          <RoleBadge s={asker} />
          <span className="min-w-0 truncate font-medium text-fg">「{sessionTitle(asker)}」</span>
          <span className="shrink-0 text-fg-3">{asker.device_name}</span>
          <SessionPill state={displayState(asker)} since={asker.state_since} now={now} />
          <ChevronDown className="ml-auto size-4 shrink-0 -rotate-90 text-fg-3" />
        </button>
      )}
    </div>
  )
}

// Row：一项要加的内容。需求、计划画印记；素材、批次、类别写说明（纸鸢拟好的「素材 A-3「…」（跟随新版本）」）。
function Row({ label, code, onRemove }: { label: string; code?: string; onRemove?: () => void }) {
  return (
    <div data-scope-item={code ?? label} className="flex min-w-0 items-center gap-2 rounded-lg px-1.5 py-1 hover:bg-hover">
      <span className="min-w-0 flex-1">{code && /^[RP]-\d+$/.test(code) ? <RefChip code={code} size="row" /> : <span className="block truncate text-[13px] text-fg">{label}</span>}</span>
      {onRemove && (
        <button type="button" aria-label={S.removeItem} onClick={onRemove} className="flex size-7 shrink-0 items-center justify-center rounded-md text-fg-3 hover:bg-hover hover:text-fg">
          <X className="size-3.5" />
        </button>
      )}
    </div>
  )
}

function ScopeForm({ d, x, top }: { d: Decision; x: ScopeRequest; top: ReactNode }) {
  const [items, setItems] = useState<ShareItem[]>(() => x.items.map((it) => ({ ...it, auto: !!it.auto, excluded: false }) as ShareItem))
  const [picking, setPicking] = useState(false)
  const cands = useShareCandidates(x.project_id || undefined, true)
  const tree = useMemo(() => buildTree(cands.data ?? []), [cands.data])
  const labels = useMemo(() => new Map(x.items.map((it, i) => [keyOf(it.kind, it.ref), x.labels[i] ?? it.ref])), [x])
  const key = decKey(d.code)
  const pend = usePending(key)
  const dr = useDraft<{ text: string }>(decDraftKey(d.code), { text: '' })
  const note = dr.value.text
  const codeOf = (it: ShareItem) => {
    const n = tree.nodes.get(keyOf(it.kind, it.ref))
    return n?.code ?? (isCode(it.ref) ? it.ref : undefined)
  }
  // 要加的：去掉单独取消的条目（它们只是从上级里排除，不是加入）
  const { adding } = scopeApproval(items)
  const labelOf = (it: ShareItem) => labels.get(keyOf(it.kind, it.ref)) ?? tree.nodes.get(keyOf(it.kind, it.ref))?.title ?? it.ref

  const approve = () => {
    if (pend) return
    if (!adding.length) return void toast.error(S.none)
    // 单独取消的（excluded）照原样带上：只从这次新加的上级里去掉那一项，纸鸢不会借此取消原有范围
    const { body } = scopeApproval(items)
    const n = note.trim()
    schedule(key, {
      act: 'pass',
      scene: 'request',
      subject: d.code,
      commit: async () =>
        done(
          scopeOps.approve(d.code, body as Parameters<typeof scopeOps.approve>[1], n).then(
            () => (toast.success(S.approved), true),
            (e) => (toast.error(errMsg(e, t.discuss.fail.scopeApprove)), false),
          ),
          dr.drop,
        ),
    })
  }
  const reject = () => {
    if (pend) return
    const n = note.trim()
    schedule(key, {
      act: 'back',
      scene: 'request',
      subject: d.code,
      commit: async () =>
        done(
          scopeOps.reject(d.code, n).then(
            () => (toast(S.rejected), true),
            (e) => (toast.error(errMsg(e, t.discuss.fail.scopeReject)), false),
          ),
          dr.drop,
        ),
    })
  }

  return (
    <div data-scope-request={d.code} className="flex min-h-0 flex-1 flex-col">
      {top}
      <div className="min-h-0 flex-1 space-y-6 overflow-y-auto overscroll-contain px-4 pt-2 pb-6 sm:px-6">
        <Head d={d} x={x} />
        {x.reason && (
          <Sec title={S.reason}>
            <blockquote className="rounded-lg border-l-2 border-seal/60 bg-surface-2 px-3 py-2 text-[14px] leading-relaxed whitespace-pre-wrap text-fg">{x.reason}</blockquote>
          </Sec>
        )}
        <Sec
          title={S.add}
          hint={S.addHint}
          right={
            <Button size="sm" variant="ghost" icon={picking ? undefined : <Plus className="size-3.5" />} className="ml-auto h-7" onClick={() => setPicking(!picking)}>
              {picking ? S.doneContent : S.addContent}
            </Button>
          }
        >
          {picking ? (
            <div className="rounded-xl border border-line bg-surface p-2">
              <TreePicker tree={tree} items={items} onChange={setItems} />
            </div>
          ) : adding.length ? (
            <div className="grid gap-1 rounded-xl border border-line bg-surface p-1.5">
              {adding.map((it) => (
                <Row key={keyOf(it.kind, it.ref)} code={codeOf(it)} label={labelOf(it)} onRemove={() => setItems(items.filter((v) => v !== it))} />
              ))}
            </div>
          ) : (
            <p className="rounded-xl border border-dashed border-line px-3 py-3 text-[13px] text-fg-3">{S.none}</p>
          )}
        </Sec>
        {!x.active && <p className="text-[13px] text-danger">{S.inactive}</p>}
      </div>
      <footer data-composer="" className="relative shrink-0 space-y-2.5 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-6">
        <DraftField h={dr}>{(pad) => <Textarea minRows={1} value={note} placeholder={S.notePh} onChange={(e) => dr.set({ text: e.target.value })} className={pad} />}</DraftField>
        <div className="flex items-center gap-2">
          <p className="min-w-0 flex-1 text-xs leading-relaxed text-fg-3 max-sm:hidden">
            <DraftHint h={dr}>{S.foot}</DraftHint>
          </p>
          <Button variant="danger" onClick={reject} disabled={!!pend} className="max-sm:ml-auto">
            {S.reject}
          </Button>
          <Button variant="primary" onClick={approve} disabled={!!pend || !x.active || !adding.length}>
            {S.approve}
          </Button>
        </div>
        <PendingCover k={key} />
      </footer>
    </div>
  )
}

// ScopeDone：处理过的申请。批准的列出实际加进分享的内容，和申请时比少了的列在「没有加」。
function ScopeDone({ d, x, top }: { d: Decision; x: ScopeRequest; top: ReactNode }) {
  const to = useScopedTo()
  const ok = x.verdict === 'approved'
  const dropped = ok && x.asked ? x.asked.filter((l) => !x.labels.includes(l)) : []
  // 你的附言（批准或拒绝时写的）：照拒绝决策卡的写法，取答复里选项之后的部分
  const note = answerNote(d)
  return (
    <div data-scope-done={d.code} className="flex min-h-0 flex-1 flex-col">
      {top}
      <div className="min-h-0 flex-1 space-y-6 overflow-y-auto overscroll-contain px-4 pt-2 pb-6 sm:px-6">
        <div className="flex items-center gap-2">
          <Badge tone={ok && !x.failed ? 'run' : 'reply'}>{x.failed ? S.failedHead : ok ? S.approvedHead : S.rejectedHead}</Badge>
        </div>
        {x.failed && <p data-scope-failed="" className="rounded-lg bg-danger-soft/70 px-3 py-2 text-[13px] leading-relaxed text-danger">{S.failed(x.failed)}</p>}
        <Head d={d} x={x} />
        {x.reason && (
          <Sec title={S.reason}>
            <p className="text-[14px] leading-relaxed whitespace-pre-wrap text-fg-2">{x.reason}</p>
          </Sec>
        )}
        <Sec title={ok && !x.failed ? S.added : S.add}>
          <div className="grid gap-1 rounded-xl border border-line bg-surface p-1.5">
            {x.labels.map((l, i) => (
              <Row key={i} label={l} code={x.items[i] ? codeIn(l) : undefined} />
            ))}
          </div>
        </Sec>
        {note && (
          <Sec title={t.decision.noteLabel}>
            <p data-scope-note="" className="rounded-lg border-l-2 border-line-strong bg-surface-2 px-3 py-2 text-[14px] leading-relaxed whitespace-pre-wrap text-fg">
              <Linkify text={note} />
            </p>
          </Sec>
        )}
        {dropped.length > 0 && (
          <Sec title={S.dropped}>
            <div className="grid gap-1 rounded-xl border border-line bg-surface p-1.5 opacity-70">
              {dropped.map((l, i) => (
                <Row key={i} label={l} />
              ))}
            </div>
          </Sec>
        )}
      </div>
      <footer className="flex shrink-0 items-center justify-end gap-2 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-6">
        {x.share_id && (
          <Link to={to(`shares/${x.share_id}`)}>
            <Button variant="secondary">{S.manageShare}</Button>
          </Link>
        )}
        {x.discussion_id && (
          <Link to={to(`discuss/${x.discussion_id}`)}>
            <Button variant="primary">{S.openDiscuss}</Button>
          </Link>
        )}
      </footer>
    </div>
  )
}

// codeIn：说明里的需求、计划编号（「需求 R-12「…」」→ R-12），用来画印记
const codeIn = (label: string) => label.match(/\b([RP]-\d+)\b/)?.[1]
