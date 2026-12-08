import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { Bot, ChevronDown, Copy, EyeOff, Globe, Link2, Plus, X } from 'lucide-react'
import { toast } from 'sonner'
import { errMsg, type Decision, type Session } from '../../api/client'
import { discussOps, inviteText, useDiscussInvites, useDiscussion, type BgWarning, type Discussion } from '../../api/discuss'
import { useSessions, useShareCandidates } from '../../api/queries'
import { t } from '../../i18n'
import { buildTree, expiryAt, keyOf, type ExpiryChoice, type ShareItem } from '../../lib/share'
import { copyText, cx, useNow } from '../../lib/util'
import { Badge, Button, Checkbox, Input, Skeleton, Textarea } from '../../ui/base'
import { ItemList } from '../../ui/overlay'
import { askedFirst, discussPickable } from '../../lib/discuss'
import { assignSort, sessionItems } from '../assign'
import { RefChip } from '../../ui/refmark'
import { displayState, RoleBadge, StatusPill as SessionPill } from '../../ui/marks'
import { DraftField, DraftHint, useDraft } from '../draft'
import { decDraftKey, decKey } from '../outbox'
import { done, PendingCover, schedule, usePending } from '../verdict'
import { useOpenSession } from '../nav'
import { useScopedTo } from '../scope'
import { sessionTitle } from '../SessionCard'
import { AddrPicker, ExpiryPicker, isoDay, TreePicker } from '../shares'

// 分享申请（R-556）：会话按你一句话拟好的「创建分享（含讨论）」，在审批抽屉里改后批准。
// 版式沿用凭据申请：申请方 → 你的原话 → 分享（标题、内容、有效期）→ 讨论（会话、访客、讨论背景两栏、空闲时限）→ 底部附言与批准 / 拒绝。

const A = t.discuss.ask
export const isDiscussReq = (d?: { request_kind?: string } | null) => d?.request_kind === 'discuss'

function Group({ name, hint }: { name: string; hint?: string }) {
  return (
    <div className="pt-2">
      <div className="flex items-center gap-2.5 text-[13px] font-semibold tracking-[0.2em] text-fg-2 after:h-px after:flex-1 after:bg-line">{name}</div>
      {hint && <p className="mt-1 text-xs leading-relaxed text-fg-3">{hint}</p>}
    </div>
  )
}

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

// Marked：对外背景里要标红的位置（内部背景里的词、分享范围外的编号、仓库路径）
function Marked({ text, warnings }: { text: string; warnings: BgWarning[] }) {
  const cs = [...text]
  const out: ReactNode[] = []
  let at = 0
  for (const w of [...warnings].sort((a, b) => a.start - b.start)) {
    if (w.start < at) continue
    if (w.start > at) out.push(cs.slice(at, w.start).join(''))
    out.push(
      <mark key={w.start} title={A.warnKind[w.kind]} className="rounded-[3px] bg-danger-soft px-0.5 text-danger underline decoration-danger/60 decoration-wavy underline-offset-2">
        {cs.slice(w.start, w.end).join('')}
      </mark>,
    )
    at = w.end
  }
  if (at < cs.length) out.push(cs.slice(at).join(''))
  return <>{out}</>
}

function BgEdit({ pub, value, onChange, warnings }: { pub: boolean; value: string; onChange: (v: string) => void; warnings?: BgWarning[] }) {
  const bad = !!warnings?.length
  return (
    <div data-ask-bg={pub ? 'public' : 'internal'} className={cx('flex flex-col rounded-xl border bg-surface', pub ? (bad ? 'border-danger/50' : 'border-line') : 'border-dashed border-line-strong')}>
      <div className="flex items-center gap-1.5 px-3 pt-2.5">
        {pub ? <Globe className="size-3.5 text-fg-3" /> : <EyeOff className="size-3.5 text-fg-3" />}
        <span className="text-[13px] font-semibold text-fg">{pub ? t.discuss.bgPublic : t.discuss.bgInternal}</span>
      </div>
      <p className="px-3 text-[11.5px] text-fg-3">{pub ? t.discuss.bgPublicSub : t.discuss.bgInternalSub}</p>
      <Textarea unstyled minRows={5} value={value} maxLength={1500} onChange={(e) => onChange(e.target.value)} placeholder={t.discuss.bgEmpty} className="mt-1.5 px-3 pb-2.5 text-[13px] leading-relaxed" />
      {bad && (
        <div data-bg-warn="" className="border-t border-danger/25 bg-danger-soft/40 px-3 py-2 text-[12.5px] leading-relaxed whitespace-pre-wrap text-fg-2">
          <div className="mb-1 text-xs font-medium text-danger">{A.warnHead(warnings!.length)}</div>
          <Marked text={value} warnings={warnings!} />
        </div>
      )}
    </div>
  )
}

type Form = {
  title: string
  items: ShareItem[]
  sessions: string[]
  sharedInvite: boolean
  maxGuests: number
  guests: string[]
  exp: ExpiryChoice
  date: string
  bgPublic: string
  bgInternal: string
  idle: number
  aiPauseEnabled: boolean
  aiPauseAfter: string
  addr: string // 发出地址（R-636）：空 = 默认值，每次打开重新算
}

const clampAIPause = (raw: string): number => {
  const v = Number(raw)
  return Number.isFinite(v) && v >= 1 ? Math.max(1, Math.min(100, Math.round(v))) : 10
}

function initForm(x: Discussion): Form {
  const r = x.request
  const exp = r?.expires_at
  // 申请写的是天数：7 天 / 30 天对上快捷项，其它天数用自定义日期
  const days = exp ? Math.round((new Date(exp).getTime() - new Date(x.created_at).getTime()) / 86_400_000) : 0
  const pauseRaw = r?.ai_pause_after ?? x.ai_pause_after ?? 10
  return {
    title: x.title,
    items: (r?.items ?? []).map((i) => ({ kind: i.kind, ref: i.ref, auto: !!i.auto, excluded: !!i.excluded })),
    sessions: r?.sessions ?? [],
    sharedInvite: r?.shared_invite ?? true,
    maxGuests: r?.max_guests ?? 10,
    guests: r?.guests ?? [],
    exp: !exp ? 'forever' : days === 7 ? '7' : days === 30 ? '30' : 'custom',
    date: exp ? isoDay(new Date(exp)) : isoDay(new Date(Date.now() + 7 * 86_400_000)),
    bgPublic: x.bg_public,
    bgInternal: x.bg_internal,
    idle: r?.idle_minutes || x.idle_minutes || 30,
    aiPauseEnabled: pauseRaw > 0,
    aiPauseAfter: String(pauseRaw > 0 ? pauseRaw : 10),
    addr: '',
  }
}

function ApprovedDiscussBody({ d, x, top }: { d: Decision; x: Discussion; top: ReactNode }) {
  const to = useScopedTo()
  const invites = useDiscussInvites(x.id, !!x.share_id)
  const shared = invites.data?.shared
  const exclusives = (invites.data?.invites ?? []).filter((i) => i.state !== 'removed')
  const [copyingAi, setCopyingAi] = useState(false)
  const copy = async (text: string, name?: string) => {
    if (await copyText(text)) toast.success(name ? t.discuss.invitedCopied(name) : t.discuss.sharedCopied)
    else toast.error(errMsg(new Error(''), t.discuss.fail.copy))
  }
  const copyForAi = async () => {
    if (copyingAi) return
    setCopyingAi(true)
    try {
      const text = await discussOps.forAI(x.id)
      if (await copyText(text)) toast.success(t.discuss.guestPage.copiedForAi)
      else throw new Error('')
    } catch (e) {
      toast.error(errMsg(e, t.discuss.fail.copy))
    } finally {
      setCopyingAi(false)
    }
  }
  return (
    <div data-discuss-approved={d.code} className="flex min-h-0 flex-1 flex-col">
      {top}
      <div className="min-h-0 flex-1 space-y-5 overflow-y-auto overscroll-contain px-4 pt-2 pb-6 sm:px-6">
        <div>
          <div className="flex items-center gap-2">
            {d.project_name && <span className="text-[12.5px] text-fg-3">{d.project_name}</span>}
            <Badge tone="run">{A.approvedHead}</Badge>
          </div>
          <h3 className="mt-1 font-display text-[22px] leading-snug font-semibold text-fg">{x.title}</h3>
          <p className="mt-1 text-[13px] text-fg-3">{A.approvedHint}</p>
        </div>
        {shared && !shared.revoked && (
          <div data-approved-shared="" className="rounded-xl border border-line bg-surface p-3.5">
            <div className="mb-2 flex flex-wrap items-center gap-2">
              <Link2 className="size-4 text-accent" />
              <span className="text-[13.5px] font-semibold text-fg">{t.discuss.sharedInvite}</span>
              <span className="text-xs text-fg-3 tabular">{t.discuss.sharedJoined(shared.joined, shared.max_guests)}</span>
              <Button size="sm" variant="primary" icon={<Copy className="size-3.5" />} className="ml-auto" onClick={() => void copy(inviteText(shared))}>
                {t.discuss.copyInvite}
              </Button>
            </div>
            <pre className="rounded-lg border border-line bg-surface-2 px-3 py-2.5 font-mono text-[12px] leading-relaxed break-all whitespace-pre-wrap text-fg-2">{inviteText(shared)}</pre>
          </div>
        )}
        {exclusives.length > 0 && (
          <div className="space-y-2.5">
            <div className="text-[13px] font-medium text-fg-2">{t.discuss.exclusiveInvites}</div>
            {exclusives.map((r) => (
              <div key={r.member_id} className="rounded-xl border border-line bg-surface p-3">
                <div className="mb-1.5 flex items-center gap-2">
                  <span className="text-[13.5px] font-semibold text-fg">{r.invite_name}</span>
                  <span className="text-xs text-fg-3">{t.discuss.memberState[r.state]}</span>
                  <Button size="sm" variant="secondary" icon={<Copy className="size-3.5" />} className="ml-auto" onClick={() => void copy(inviteText(r), r.invite_name)}>
                    {t.discuss.copyInvite}
                  </Button>
                </div>
                <pre className="rounded-lg border border-line bg-surface-2 px-3 py-2 font-mono text-[12px] leading-relaxed break-all whitespace-pre-wrap text-fg-2">{inviteText(r)}</pre>
              </div>
            ))}
          </div>
        )}
        {x.status === 'active' && (
          <div data-approved-for-ai="" className="flex flex-wrap items-center gap-3 rounded-xl border border-line bg-surface p-3.5">
            <Bot className="size-4 shrink-0 text-accent" />
            <span className="min-w-0 flex-1 text-[13px] text-fg-2">{t.discuss.guestPage.copyForAiTip}</span>
            <Button size="sm" variant="secondary" icon={<Copy className="size-3.5" />} loading={copyingAi} onClick={() => void copyForAi()}>
              {t.discuss.guestPage.copyForAi}
            </Button>
          </div>
        )}
      </div>
      <footer className="flex shrink-0 items-center justify-end gap-2 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-6">
        {x.share_id && (
          <Link to={to(`shares/${x.share_id}`)}>
            <Button variant="secondary">{t.discuss.manageShare}</Button>
          </Link>
        )}
        <Link to={to(`discuss/${x.id}`)}>
          <Button variant="primary">{A.openDiscuss}</Button>
        </Link>
      </footer>
    </div>
  )
}

export function DiscussRequestBody({ d, top }: { d: Decision; top: ReactNode }) {
  const q = useDiscussion(d.code)
  const x = q.data
  if (!x)
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        {top}
        <div className="space-y-3 px-5 py-6">
          <Skeleton className="h-6 w-1/2" />
          <Skeleton className="h-24" />
          <Skeleton className="h-24" />
        </div>
      </div>
    )
  if (d.verdict === 'approved' || x.status !== 'pending') return <ApprovedDiscussBody key={x.id + d.code} d={d} x={x} top={top} />
  return <AskForm key={x.id + d.code} d={d} x={x} top={top} />
}

function AskForm({ d, x, top }: { d: Decision; x: Discussion; top: ReactNode }) {
  const now = useNow()
  const sessions = useSessions()
  const openSession = useOpenSession()
  const [f, setF] = useState<Form>(() => initForm(x))
  const set = (p: Partial<Form>) => setF((v) => ({ ...v, ...p }))
  const [picking, setPicking] = useState(false)
  const cands = useShareCandidates(x.project_id, true)
  const tree = useMemo(() => buildTree(cands.data ?? []), [cands.data])
  const all = sessions.data?.sessions ?? []
  const asker = all.find((v) => v.key === d.session_key)
  // 会话选择器（R-578）：只列本项目在线的会话；申请里点名的（即使已结束 / 已交接）和已勾上的照旧列出，点名的排前面（勾选时不跳动）
  const asked = x.request?.sessions ?? []
  const projectSessions = askedFirst(assignSort(discussPickable(all, x.project_id, [...asked, ...f.sessions]), x.project_id), asked)
  const toggle = (s: Session) => set({ sessions: f.sessions.includes(s.key) ? f.sessions.filter((k) => k !== s.key) : [...f.sessions, s.key] })
  const key = decKey(d.code)
  const pend = usePending(key)
  const dr = useDraft<{ text: string }>(decDraftKey(d.code), { text: '' })
  const note = dr.value.text
  const guests = f.guests.map((g) => g.trim()).filter(Boolean)
  const shared = f.sharedInvite || f.items.length > 0 || guests.length > 0

  // 对外背景检查：停手 400 毫秒后问一次后端
  const [warnings, setWarnings] = useState<BgWarning[]>([])
  useEffect(() => {
    const tm = window.setTimeout(() => {
      discussOps
        .lint({ bg_public: f.bgPublic, bg_internal: f.bgInternal, items: f.items })
        .then(setWarnings)
        .catch(() => setWarnings([]))
    }, 400)
    return () => window.clearTimeout(tm)
  }, [f.bgPublic, f.bgInternal, f.items])

  const approve = () => {
    if (pend) return
    if (!f.title.trim()) return void toast.error(A.titleEmpty)
    const at = expiryAt(f.exp, f.date)
    const body = {
      title: f.title.trim(),
      items: f.items,
      sessions: f.sessions,
      guests,
      shared_invite: f.sharedInvite,
      ...(f.sharedInvite ? { max_guests: f.maxGuests } : {}),
      ...(at ? { expires_at: at.toISOString() } : { forever: true }),
      bg_public: f.bgPublic.trim(),
      bg_internal: f.bgInternal.trim(),
      idle_minutes: f.idle,
      ai_pause_after: f.aiPauseEnabled ? clampAIPause(f.aiPauseAfter) : 0,
      note: note.trim() || undefined,
      addr: (f.addr || undefined) as 'share' | 'public' | 'accel' | undefined,
    }
    schedule(key, {
      act: 'pass',
      scene: 'request',
      subject: d.code,
      commit: async () =>
        done(
          discussOps.approve(d.code, body).then(
            () => (toast.success(A.approved), true),
            (e) => (toast.error(errMsg(e, t.discuss.fail.approve)), false),
          ),
          dr.drop,
        ),
    })
  }
  // 拒绝和批准一样一键生效，附言可选（R-559：所有单点批准类决策）
  const reject = () => {
    if (pend) return
    const n = note.trim()
    schedule(key, {
      act: 'back',
      scene: 'request',
      subject: d.code,
      commit: async () =>
        done(
          discussOps.reject(d.code, n).then(
            () => (toast(A.rejected), true),
            (e) => (toast.error(errMsg(e, t.discuss.fail.reject)), false),
          ),
          dr.drop,
        ),
    })
  }

  const codeOf = (it: ShareItem) => tree.nodes.get(keyOf(it.kind, it.ref))?.code ?? it.ref
  return (
    <div data-discuss-request={d.code} className="flex min-h-0 flex-1 flex-col">
      {top}
      <div className="min-h-0 flex-1 space-y-6 overflow-y-auto overscroll-contain px-4 pt-2 pb-6 sm:px-6">
        <div>
          {d.project_name && <div className="text-[12.5px] text-fg-3">{d.project_name}</div>}
          <h3 className="mt-1 font-display text-[22px] leading-snug font-semibold text-fg">{f.title || x.title}</h3>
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
        {x.request?.quote && (
          <Sec title={A.your}>
            <blockquote className="rounded-lg border-l-2 border-seal/60 bg-surface-2 px-3 py-2 text-[14px] leading-relaxed whitespace-pre-wrap text-fg">{x.request.quote}</blockquote>
          </Sec>
        )}
        {x.request?.reason && (
          <Sec title={A.reason}>
            <p className="text-[14px] leading-relaxed whitespace-pre-wrap text-fg-2">{x.request.reason}</p>
          </Sec>
        )}
        <Group name={A.gShare} />
        <Sec title={A.title}>
          <Input value={f.title} maxLength={80} onChange={(e) => set({ title: e.target.value })} aria-label={A.title} />
        </Sec>
        <Sec
          title={A.content}
          right={
            <Button size="sm" variant="ghost" icon={picking ? undefined : <Plus className="size-3.5" />} className="ml-auto h-7" onClick={() => setPicking(!picking)}>
              {picking ? A.doneContent : A.addContent}
            </Button>
          }
        >
          {picking ? (
            <div className="rounded-xl border border-line bg-surface p-2">
              <TreePicker tree={tree} items={f.items} onChange={(items) => set({ items })} />
            </div>
          ) : (
            f.items.length > 0 && (
              <div className="grid gap-1 rounded-xl border border-line bg-surface p-1.5">
                {f.items.map((it) => (
                  <div key={keyOf(it.kind, it.ref)} className="flex min-w-0 items-center gap-2 rounded-lg px-1.5 py-1 hover:bg-hover">
                    <span className="min-w-0 flex-1">{/^[RP]-\d+$/.test(codeOf(it)) ? <RefChip code={codeOf(it)} size="row" /> : <span className="truncate text-[13px] text-fg-2">{tree.nodes.get(keyOf(it.kind, it.ref))?.title ?? it.ref}</span>}</span>
                    <button type="button" aria-label={A.removeItem} onClick={() => set({ items: f.items.filter((v) => v !== it) })} className="flex size-7 shrink-0 items-center justify-center rounded-md text-fg-3 hover:bg-hover hover:text-fg">
                      <X className="size-3.5" />
                    </button>
                  </div>
                ))}
              </div>
            )
          )}
        </Sec>
        <ExpiryPicker exp={f.exp} date={f.date} onChange={(exp, date) => set({ exp, date })} />
        {shared && <AddrPicker value={f.addr} onChange={(addr) => set({ addr })} />}
        <Group name={A.gDiscuss} hint={shared ? A.gDiscussHint : A.internalHint} />
        <Sec
          title={A.sessions}
          hint={
            f.sharedInvite || guests.length > 0 ? (
              <>
                {A.sessionsHint}
                <span data-guest-wake="">{t.discuss.guestWake}</span>
              </>
            ) : (
              A.sessionsHint
            )
          }
        >
          {projectSessions.length ? (
            <ItemList multi items={sessionItems(projectSessions, x.project_id, toggle, { checked: (s) => f.sessions.includes(s.key), doing: true })} />
          ) : (
            <p className="text-[13px] text-fg-3">{A.noSessions}</p>
          )}
        </Sec>
        <Sec title={t.discuss.sharedInvite} hint={A.sharedHint}>
          <div className="space-y-2.5 rounded-xl border border-line bg-surface px-3 py-2.5">
            <Checkbox checked={f.sharedInvite} onChange={(on) => set({ sharedInvite: on })}>
              {A.sharedLabel}
            </Checkbox>
            {f.sharedInvite && (
              <div className="flex flex-wrap items-center gap-2 pl-6">
                <span className="text-[13px] text-fg-2">{A.maxGuests}</span>
                <div className="flex w-[110px] items-center gap-1.5">
                  <Input
                    type="number"
                    min={0}
                    max={100}
                    value={String(f.maxGuests)}
                    aria-label={A.maxGuests}
                    onChange={(e) => {
                      const v = Number(e.target.value)
                      set({ maxGuests: Number.isFinite(v) ? Math.max(0, Math.min(100, Math.round(v))) : 0 })
                    }}
                    style={{ height: 30 }}
                  />
                  <span className="shrink-0 text-xs text-fg-3">{t.discuss.sharedLimitUnit}</span>
                </div>
                <span className="text-xs text-fg-3">{A.maxGuestsHint}</span>
              </div>
            )}
          </div>
        </Sec>
        <Sec
          title={A.guests}
          hint={A.guestsHint}
          right={
            <Button size="sm" variant="ghost" icon={<Plus className="size-3.5" />} className="ml-auto h-7" onClick={() => set({ guests: [...f.guests, ''] })}>
              {A.addExclusive}
            </Button>
          }
        >
          <div className="grid gap-2">
            {f.guests.map((g, i) => (
              <div key={i} className="flex items-center gap-2">
                <Input value={g} maxLength={40} placeholder={A.guestPh} onChange={(e) => set({ guests: f.guests.map((v, j) => (j === i ? e.target.value : v)) })} aria-label={A.guestPh} />
                <button type="button" aria-label={A.removeItem} className="flex size-9 shrink-0 items-center justify-center rounded-lg text-fg-3 hover:bg-hover hover:text-fg" onClick={() => set({ guests: f.guests.filter((_, j) => j !== i) })}>
                  <X className="size-4" />
                </button>
              </div>
            ))}
          </div>
        </Sec>
        <Sec title={A.bg} hint={A.bgHint}>
          <div className="grid gap-3 sm:grid-cols-2">
            <BgEdit pub value={f.bgPublic} onChange={(v) => set({ bgPublic: v })} warnings={warnings} />
            <BgEdit pub={false} value={f.bgInternal} onChange={(v) => set({ bgInternal: v })} />
          </div>
        </Sec>
        <Sec title={A.idle} hint={t.discuss.idleHint}>
          <div className="flex w-[160px] items-center gap-2">
            <Input type="number" min={1} max={1440} value={String(f.idle)} aria-label={A.idle} onChange={(e) => set({ idle: Math.max(1, Math.min(1440, Number(e.target.value) || 30)) })} />
            <span className="shrink-0 text-[13px] whitespace-nowrap text-fg-3">{t.discuss.idleUnit}</span>
          </div>
        </Sec>
        <Sec title={t.discuss.aiPause} hint={t.discuss.aiPauseHint}>
          <div data-ask-ai-pause="" className="space-y-2.5 rounded-xl border border-line bg-surface px-3 py-2.5">
            <Checkbox checked={f.aiPauseEnabled} onChange={(on) => set({ aiPauseEnabled: on })}>
              {t.discuss.aiPauseEnable}
            </Checkbox>
            {f.aiPauseEnabled && (
              <div className="flex flex-wrap items-center gap-2 pl-6">
                <span className="text-[13px] text-fg-2">{t.discuss.aiPauseLimit}</span>
                <div className="flex w-[110px] items-center gap-1.5">
                  <Input
                    type="number"
                    min={1}
                    max={100}
                    value={f.aiPauseAfter}
                    aria-label={t.discuss.aiPauseLimit}
                    onChange={(e) => set({ aiPauseAfter: e.target.value })}
                    onBlur={() => set({ aiPauseAfter: String(clampAIPause(f.aiPauseAfter)) })}
                    style={{ height: 30 }}
                  />
                  <span className="shrink-0 text-xs text-fg-3">{t.discuss.aiPauseUnit}</span>
                </div>
                <span className="text-xs text-fg-3">{t.discuss.aiPauseLimitHint}</span>
              </div>
            )}
          </div>
        </Sec>
      </div>
      <footer data-composer="" className="relative shrink-0 space-y-2.5 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-6">
        <DraftField h={dr}>
          {(pad) => (
            <Textarea
              minRows={1}
              value={note}
              placeholder={A.notePh}
              onChange={(e) => dr.set({ text: e.target.value })}
              className={pad}
            />
          )}
        </DraftField>
        <div className="flex items-center gap-2">
          <p className="min-w-0 flex-1 text-xs leading-relaxed text-fg-3 max-sm:hidden">
            <DraftHint h={dr}>{shared ? A.foot : A.footInternal}</DraftHint>
          </p>
          <Button variant="danger" onClick={reject} disabled={!!pend} className="max-sm:ml-auto">
            {A.reject}
          </Button>
          <Button variant="primary" onClick={approve} disabled={!!pend}>
            {A.approve}
          </Button>
        </div>
        <PendingCover k={key} />
      </footer>
    </div>
  )
}
