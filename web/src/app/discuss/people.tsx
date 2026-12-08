import { useMemo, useState, type ReactNode } from 'react'
import { Copy, EyeOff, Globe, Link2, Plus, X } from 'lucide-react'
import { toast } from 'sonner'
import { errMsg } from '../../api/client'
import { discussOps, inviteText, useDiscussInvites, type Discussion, type Member, type Msg } from '../../api/discuss'
import { useSessions, useShare } from '../../api/queries'
import { t } from '../../i18n'
import { aiUnreadCount, discussPickable, groupMembers, isAIMember, readState } from '../../lib/discuss'
import { copyText, cx, relTime, useNow } from '../../lib/util'
import { Button, Input, Switch, Textarea, Tip } from '../../ui/base'
import { ItemList, Modal, useConfirm } from '../../ui/overlay'
import { assignSort, sessionItems } from '../assign'
import { sessionTitle } from '../SessionCard'
import { RefChip } from '../../ui/refmark'
import { Avatar, aiDotClass } from './avatar'
import { nameOf, tagOf, type Viewer } from './chat'

// 参与者面板（R-556）：参与者（最近读取时间、复制邀请、撤回 / 移出 / 恢复）、分享内容、讨论背景（对外 / 内部两栏，可编辑）、空闲时限。
// 访客页只显示已加入的参与者和对外背景。

const D = t.discuss

export function readText(m: Member, now: number): string {
  if (m.kind === 'session') {
    if (m.online) return t.state[m.session_state ?? ''] ?? ''
    return t.state[m.session_state ?? ''] ?? t.state.ended
  }
  const r = readState(m)
  if (r.kind === 'online') return D.readOnline
  if (r.kind === 'read') return D.readAgo(relTime(r.at, now))
  return D.readNever
}

function Head({ children, right }: { children: ReactNode; right?: ReactNode }) {
  return (
    <div className="mx-2 mt-5 mb-2 flex items-center gap-2">
      <span className="text-xs font-semibold tracking-wide text-fg-3">{children}</span>
      {right && <span className="ml-auto">{right}</span>}
    </div>
  )
}

function useMemberOps(d: Discussion | undefined) {
  const confirm = useConfirm()
  const invites = useDiscussInvites(d?.id, !!d?.share_id)
  const copyInvite = async (m: Member) => {
    const x = (invites.data?.invites ?? []).find((i) => i.member_id === m.id) ?? (await invites.refetch()).data?.invites.find((i) => i.member_id === m.id)
    if (!x) return
    if (await copyText(inviteText(x))) toast.success(D.invitedCopied(nameOf(m)))
    else toast.error(errMsg(new Error(''), D.fail.copy))
  }
  const copyShared = async () => {
    const s = invites.data?.shared ?? (await invites.refetch()).data?.shared
    if (!s || s.revoked) return
    if (await copyText(inviteText(s))) toast.success(D.sharedCopied)
    else toast.error(errMsg(new Error(''), D.fail.copy))
  }
  const setRemoved = async (m: Member, removed: boolean) => {
    const guest = m.kind === 'guest'
    const exclusive = guest && !m.from_shared && !m.is_ai && !m.parent_id
    if (
      removed &&
      !(await confirm({
        title: exclusive ? D.revokeTitle(nameOf(m)) : guest ? D.removeGuestTitle(nameOf(m)) : D.removeTitle(nameOf(m)),
        description: exclusive ? D.revokeDesc : guest ? D.removeGuestDesc : D.removeDesc,
        confirmText: exclusive ? D.revoke : D.remove,
        danger: true,
      }))
    )
      return
    try {
      await discussOps.setRemoved(d!.id, m.id, removed)
      toast.success(removed ? (exclusive ? D.revokedToast(nameOf(m)) : D.removedToast(nameOf(m))) : D.restored(nameOf(m)))
    } catch (e) {
      toast.error(errMsg(e, D.fail.member))
    }
  }
  return { copyInvite, copyShared, setRemoved }
}

function PersonRow({ m, me, viewer, now, ops, live, msgs, lastSeq, nested = false }: { m: Member; me: string; viewer: Viewer; now: number; ops?: ReturnType<typeof useMemberOps>; live: boolean; msgs?: Msg[]; lastSeq?: number; nested?: boolean }) {
  const gone = m.state === 'removed'
  const exclusiveGuest = m.kind === 'guest' && !m.from_shared && !m.is_ai && !m.parent_id
  const ai = isAIMember(m) && !gone && m.state !== 'invited'
  const aiState = ai ? (m.ai_state || (m.online ? 'waiting' : 'offline')) : ''
  const aiStateLabel = aiState ? (D.aiState[aiState] ?? '') : ''
  const aiUnread = ai ? aiUnreadCount(m, msgs ?? [], lastSeq ?? 0) : null
  const aiReadLabel = aiUnread === null ? '' : aiUnread === 0 ? D.readLatest : D.readUnread(aiUnread)
  const tag = m.id === me ? D.you : m.kind === 'owner' ? (m.name === D.owner ? '' : D.owner) : tagOf(m, viewer, !!m.model)
  const metaParts = [
    m.kind === 'session' && m.session_title ? `「${m.session_title}」` : '',
    m.kind === 'guest' && m.is_ai ? m.tool : '',
    m.model,
  ].filter((v, i, arr) => !!v && (i === 0 || arr[i - 1] !== v))
  const sub = ai
    ? metaParts.join(t.common.sep)
    : [...metaParts, m.kind === 'owner' ? '' : readText(m, now)].filter((v, i, arr) => !!v && (i === 0 || arr[i - 1] !== v)).join(t.common.sep)
  const stateTag = gone ? (exclusiveGuest ? D.memberState.revoked : D.memberState.removed) : m.state === 'invited' ? D.memberState.invited : ''
  const stateTone = aiState === 'replying' || aiState === 'processing' ? 'font-medium text-accent' : aiState === 'waiting' ? 'text-fg-2' : 'text-fg-3'
  return (
    <div data-member={m.is_ai ? 'guest-ai' : m.kind} data-nested={nested ? '' : undefined} className={cx('group flex items-center gap-2.5 rounded-lg px-2', nested ? 'py-1.5' : 'py-2', gone && 'opacity-70')}>
      <Avatar p={m} size={nested ? 26 : 32} statusDot={ai} />
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-1.5">
          <span className={cx('truncate text-[13.5px] font-medium', gone ? 'text-fg-3' : 'text-fg')}>{m.name ? `@${m.name}` : nameOf(m)}</span>
          {tag && <span className="shrink-0 rounded-[4px] border border-line px-1 text-[11px] leading-[16px] text-fg-3">{tag}</span>}
          {stateTag && <span className="shrink-0 rounded-full bg-idle-soft px-1.5 text-[11px] leading-[16px] text-idle">{stateTag}</span>}
        </div>
        {ai && aiStateLabel && (
          <div data-ai-status={aiState} className="flex min-w-0 items-center gap-1 text-xs">
            <span aria-hidden className={cx('size-1.5 shrink-0 rounded-full', aiDotClass(aiState))} />
            <span className={cx('shrink-0', stateTone)}>{aiStateLabel}</span>
            {aiReadLabel && (
              <>
                <span aria-hidden className="text-fg-3">{t.common.sep}</span>
                <span data-ai-read="" className="truncate text-fg-3 tabular">{aiReadLabel}</span>
              </>
            )}
          </div>
        )}
        {sub && (
          <div className={cx('flex min-w-0 items-center gap-1 text-fg-3', ai ? 'text-[11px]' : 'text-xs')}>
            {!ai && m.online && m.kind !== 'owner' && <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-run" />}
            <span className="truncate">{sub}</span>
          </div>
        )}
      </div>
      {ops && live && m.kind !== 'owner' && (
        <span className="flex shrink-0 items-center">
          {gone ? (
            <Button size="sm" variant="ghost" onClick={() => void ops.setRemoved(m, false)}>
              {D.restore}
            </Button>
          ) : (
            <>
              {exclusiveGuest && (
                <Tip content={D.copyInvite}>
                  <Button size="icon-sm" variant="ghost" aria-label={D.copyInvite} onClick={() => void ops.copyInvite(m)}>
                    <Copy className="size-[15px]" />
                  </Button>
                </Tip>
              )}
              <Button size="sm" variant="ghost" className="px-2 text-danger hover:text-danger" onClick={() => void ops.setRemoved(m, true)}>
                {exclusiveGuest ? D.revoke : D.remove}
              </Button>
            </>
          )}
        </span>
      )}
    </div>
  )
}

function AddMember({ d }: { d: Discussion }) {
  const [open, setOpen] = useState(false)
  const [guest, setGuest] = useState('')
  const sessions = useSessions()
  // 会话选择器同审批卡（R-578）：只列本项目在线、还没在讨论里的会话
  const inIt = d.members.map((m) => m.session_key ?? '').filter(Boolean)
  const cands = assignSort(discussPickable(sessions.data?.sessions ?? [], d.project_id, [], inIt), d.project_id)
  const add = async (body: { session_key?: string; guest?: string }, label: string) => {
    try {
      await discussOps.add(d.id, body)
      toast.success(D.added(label))
      setGuest('')
      setOpen(false)
    } catch (e) {
      toast.error(errMsg(e, D.fail.add))
    }
  }
  return (
    <>
      <Button size="sm" variant="ghost" icon={<Plus className="size-3.5" />} className="h-7" onClick={() => setOpen(true)}>
        {D.addMember}
      </Button>
      <Modal open={open} onClose={() => setOpen(false)} title={D.addMember}>
        <div className="grid grid-cols-[minmax(0,1fr)] gap-5">
          <div>
            <div className="mb-1.5 text-[13px] font-medium text-fg-2">{D.addSession}</div>
            {cands.length ? (
              <ItemList items={sessionItems(cands, d.project_id, (s) => void add({ session_key: s.key }, sessionTitle(s)), { doing: true })} />
            ) : (
              <p className="text-xs text-fg-3">{D.noSessionLeft}</p>
            )}
          </div>
          {d.share_id && (
            <div>
              <div className="mb-1.5 text-[13px] font-medium text-fg-2">{D.addExclusive}</div>
              <form
                className="flex gap-2"
                onSubmit={(e) => {
                  e.preventDefault()
                  if (guest.trim()) void add({ guest: guest.trim() }, guest.trim())
                }}
              >
                <Input value={guest} maxLength={40} placeholder={D.addGuestPh} aria-label={D.addGuestPh} onChange={(e) => setGuest(e.target.value)} />
                <Button type="submit" variant="primary" disabled={!guest.trim()}>
                  {D.addExclusive}
                </Button>
              </form>
              <p className="mt-1.5 text-xs text-fg-3">{D.addGuestHint}</p>
            </div>
          )}
        </div>
      </Modal>
    </>
  )
}

// BgBox：讨论背景的一栏；所有者可以直接改，失焦或点保存时提交
export function BgBox({ kind, value, onSave, editable }: { kind: 'public' | 'internal'; value: string; onSave?: (v: string) => Promise<void>; editable: boolean }) {
  const [draft, setDraft] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const pub = kind === 'public'
  const v = draft ?? value
  return (
    <div data-bg={kind} className={cx('flex flex-col rounded-lg border px-2.5 py-2', pub ? 'border-line' : 'border-dashed border-line-strong')}>
      <div className="flex items-center gap-1.5">
        {pub ? <Globe className="size-3.5 text-fg-3" /> : <EyeOff className="size-3.5 text-fg-3" />}
        <span className="text-[12px] font-semibold text-fg-2">{pub ? D.bgPublic : D.bgInternal}</span>
      </div>
      <p className="text-[11.5px] text-fg-3">{pub ? D.bgPublicSub : D.bgInternalSub}</p>
      {editable ? (
        <>
          <Textarea unstyled minRows={3} value={v} maxLength={1500} placeholder={D.bgEmpty} onChange={(e) => setDraft(e.target.value)} className="mt-1 text-[12.5px] leading-relaxed" />
          {draft !== null && draft !== value && (
            <div className="mt-1 flex justify-end gap-1.5">
              <Button size="sm" variant="ghost" onClick={() => setDraft(null)}>
                {t.common.cancel}
              </Button>
              <Button
                size="sm"
                variant="primary"
                loading={busy}
                onClick={async () => {
                  setBusy(true)
                  try {
                    await onSave?.(draft)
                    setDraft(null)
                  } finally {
                    setBusy(false)
                  }
                }}
              >
                {t.common.save}
              </Button>
            </div>
          )}
        </>
      ) : (
        <p className={cx('mt-1 text-[12.5px] leading-relaxed whitespace-pre-wrap', value ? 'text-fg-2' : 'text-fg-3')}>{value || D.bgEmpty}</p>
      )}
    </div>
  )
}

function IdleRow({ d, editable }: { d: Discussion; editable: boolean }) {
  const [v, setV] = useState<string | null>(null)
  const save = async () => {
    const n = Number(v)
    if (!v || !Number.isFinite(n) || n < 1 || n > 1440 || n === d.idle_minutes) return setV(null)
    try {
      await discussOps.update(d.id, { idle_minutes: Math.round(n) })
      toast.success(D.idleSaved)
    } catch (e) {
      toast.error(errMsg(e, D.fail.save))
    }
    setV(null)
  }
  return (
    <div className="mx-2 mt-4 flex items-center gap-2 text-[12.5px] text-fg-2">
      <Tip content={D.idleHint}>
        <span className="underline decoration-dotted underline-offset-2">{D.idle}</span>
      </Tip>
      {editable ? (
        <span className="ml-auto flex items-center gap-1.5">
          <Input
            type="number"
            min={1}
            max={1440}
            value={v ?? String(d.idle_minutes)}
            aria-label={D.idle}
            onChange={(e) => setV(e.target.value)}
            onBlur={() => void save()}
            onKeyDown={(e) => e.key === 'Enter' && (e.target as HTMLInputElement).blur()}
            style={{ height: 28, width: 72 }}
            className="text-right text-[12.5px]"
          />
          <span className="text-fg-3">{D.idleUnit}</span>
        </span>
      ) : (
        <span className="ml-auto text-fg-3">{D.idleValue(d.idle_minutes)}</span>
      )}
    </div>
  )
}

function AIPauseRow({ d, editable }: { d: Discussion; editable: boolean }) {
  const enabled = d.ai_pause_after > 0
  const [v, setV] = useState<string | null>(null)
  const [lastLimit, setLastLimit] = useState(() => (d.ai_pause_after > 0 ? d.ai_pause_after : 10))
  const [busy, setBusy] = useState(false)
  const commit = async (next: number) => {
    setBusy(true)
    try {
      const updated = await discussOps.update(d.id, { ai_pause_after: next })
      if (next > 0) setLastLimit(next)
      toast.success(d.paused && !updated.paused ? D.aiPauseResumed : D.aiPauseSaved)
    } catch (e) {
      toast.error(errMsg(e, D.fail.save))
    } finally {
      setBusy(false)
    }
  }
  const toggle = async (on: boolean) => {
    if (busy) return
    if (enabled && d.ai_pause_after > 0) setLastLimit(d.ai_pause_after)
    setV(null)
    await commit(on ? (lastLimit > 0 ? lastLimit : 10) : 0)
  }
  const saveNum = async () => {
    const n = Math.round(Number(v))
    if (!v || !Number.isFinite(n) || n < 1 || n > 100 || n === d.ai_pause_after) return setV(null)
    await commit(n)
    setV(null)
  }
  return (
    <div data-ai-pause-row="" className="mx-2 mt-3.5 text-[12.5px] text-fg-2">
      <div className="flex items-center gap-2">
        <Tip content={D.aiPauseHint}>
          <span className="underline decoration-dotted underline-offset-2">{D.aiPause}</span>
        </Tip>
        {editable ? (
          <span className="ml-auto flex items-center gap-2">
            {!enabled && <span className="text-xs text-fg-3">{D.aiPauseOff}</span>}
            <Switch checked={enabled} disabled={busy} aria-label={D.aiPause} onChange={(on) => void toggle(on)} />
          </span>
        ) : (
          <span className="ml-auto text-fg-3">{D.aiPauseValue(d.ai_pause_after)}</span>
        )}
      </div>
      {editable && enabled && (
        <div className="mt-2 flex items-center gap-2">
          <span className="text-xs text-fg-3">{D.aiPauseLimit}</span>
          <span className="ml-auto flex items-center gap-1.5">
            <Input
              type="number"
              min={1}
              max={100}
              disabled={busy}
              value={v ?? String(d.ai_pause_after)}
              aria-label={D.aiPauseLimit}
              onChange={(e) => setV(e.target.value)}
              onBlur={() => void saveNum()}
              onKeyDown={(e) => e.key === 'Enter' && (e.target as HTMLInputElement).blur()}
              style={{ height: 28, width: 72 }}
              className="text-right text-[12.5px]"
            />
            <span className="text-fg-3">{D.aiPauseUnit}</span>
          </span>
        </div>
      )}
    </div>
  )
}

function ShareContent({ id }: { id: string }) {
  const x = useShare(id)
  const nodes = (x.data?.scope.nodes ?? []).filter((n) => (n.kind === 'req' || n.kind === 'plan') && n.code)
  const seen = new Set<string>()
  const list = nodes.filter((n) => !seen.has(n.code!) && seen.add(n.code!))
  return list.length ? (
    <div className="grid gap-1.5 px-2">
      {list.map((n) => (
        <RefChip key={n.code} code={n.code!} size="row" />
      ))}
    </div>
  ) : (
    <p className="px-2 text-xs text-fg-3">{D.noContent}</p>
  )
}

export function PeoplePanel({ d, me, viewer, onClose, className, bgPublic, rules, members: guestMembers, msgs, lastSeq }: { d?: Discussion; me: string; viewer: Viewer; onClose?: () => void; className?: string; bgPublic?: string; rules?: string[]; members?: Member[]; msgs?: Msg[]; lastSeq?: number }) {
  const now = useNow()
  const members = d?.members ?? guestMembers ?? []
  const live = d ? d.status === 'active' : true
  const owner = viewer === 'owner' && !!d
  const memberOps = useMemberOps(owner ? d : undefined)
  const ops = owner ? memberOps : undefined
  const grouped = useMemo(() => {
    const rank = (m: Member) => (m.kind === 'owner' ? 0 : m.kind === 'session' ? 1 : 2) + (m.state === 'removed' ? 10 : 0)
    const sorted = [...members].sort((a, b) => rank(a) - rank(b))
    return groupMembers(sorted)
  }, [members])
  const count = members.filter((m) => m.state !== 'removed' && m.state !== 'invited').length
  const saveBg = (k: 'bg_public' | 'bg_internal') => async (v: string) => {
    try {
      await discussOps.update(d!.id, { [k]: v })
      toast.success(D.bgSaved)
    } catch (e) {
      toast.error(errMsg(e, D.fail.save))
      throw e
    }
  }
  return (
    <div data-people-panel="" className={cx('flex min-h-0 flex-col', className)}>
      <div className="flex h-12 shrink-0 items-center gap-2 px-4">
        <span className="text-[13px] font-semibold text-fg">{D.peopleHead}</span>
        <span className="text-[13px] text-fg-3 tabular">{count}</span>
        {owner && live && (
          <span className="ml-auto">
            <AddMember d={d!} />
          </span>
        )}
        {onClose && (
          <button onClick={onClose} aria-label={t.common.close} className={cx('flex size-8 items-center justify-center rounded-lg text-fg-3 hover:bg-hover hover:text-fg', !(owner && live) && 'ml-auto')}>
            <X className="size-4" />
          </button>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-4">
        {owner && live && d!.shared_invite && !d!.shared_invite.revoked && (
          <div data-people-shared="" className="mx-1 mb-2 flex items-center gap-2 rounded-lg border border-line bg-surface-2/60 px-2.5 py-2">
            <Link2 className="size-3.5 shrink-0 text-accent" />
            <div className="min-w-0 flex-1">
              <div className="text-[12.5px] font-medium text-fg">{D.sharedInvite}</div>
              <div className="text-[11.5px] text-fg-3 tabular">{D.sharedJoined(d!.shared_invite.joined, d!.shared_invite.max_guests)}</div>
            </div>
            <Button size="sm" variant="secondary" icon={<Copy className="size-3.5" />} onClick={() => void ops?.copyShared()}>
              {D.copyInvite}
            </Button>
          </div>
        )}
        {owner && live && d!.share_id && (
          <p data-guest-wake="" className="mx-2 mb-2 text-[11.5px] leading-relaxed text-fg-3">
            {D.guestWake}
          </p>
        )}
        {grouped.map(({ member: m, children }) => (
          <div key={m.id}>
            <PersonRow m={m} me={me} viewer={viewer} now={now} ops={ops} live={!!live} msgs={msgs} lastSeq={lastSeq ?? d?.last_seq} />
            {children.length > 0 && (
              <div className="ml-5 border-l border-line pl-1.5">
                {children.map((ch) => (
                  <PersonRow key={ch.id} m={ch} me={me} viewer={viewer} now={now} ops={ops} live={!!live} msgs={msgs} lastSeq={lastSeq ?? d?.last_seq} nested />
                ))}
              </div>
            )}
          </div>
        ))}
        {owner && d!.share_id && (
          <>
            <Head>{D.content}</Head>
            <ShareContent id={d!.share_id} />
            {d!.share && <div className="mx-2 mt-2 text-xs text-fg-3">{d!.share.expires_at ? t.share.until(dayOf(d!.share.expires_at)) : t.share.expForever}</div>}
          </>
        )}
        <Head>{D.bg}</Head>
        <div className="grid gap-2 px-2">
          <BgBox kind="public" value={d ? d.bg_public : (bgPublic ?? '')} editable={owner && !!live} onSave={owner ? saveBg('bg_public') : undefined} />
          {owner && <BgBox kind="internal" value={d!.bg_internal} editable={!!live} onSave={saveBg('bg_internal')} />}
        </div>
        {rules && rules.length > 0 && (
          <>
            <Head>{t.discuss.guestPage.rules}</Head>
            <ul className="mx-2 list-disc space-y-0.5 pl-4 text-[12px] leading-relaxed text-fg-2">
              {rules.map((r) => (
                <li key={r}>{r}</li>
              ))}
            </ul>
          </>
        )}
        {owner && (
          <>
            <IdleRow key={`idle-${d!.id}`} d={d!} editable={!!live} />
            <AIPauseRow key={`pause-${d!.id}`} d={d!} editable={!!live} />
          </>
        )}
      </div>
    </div>
  )
}

const dayOf = (iso: string) => {
  const d = new Date(iso)
  const md = `${d.getMonth() + 1} 月 ${d.getDate()} 日`
  return d.getFullYear() === new Date().getFullYear() ? md : `${d.getFullYear()} 年 ${md}`
}
export const shareUntil = (iso?: string | null) => (iso ? t.share.until(dayOf(iso)) : t.share.expForever.replace(/。$/, ''))
