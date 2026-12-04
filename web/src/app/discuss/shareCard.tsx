import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { Copy, Link2, MessagesSquare, PauseCircle, Plus, RotateCw } from 'lucide-react'
import { toast } from 'sonner'
import { errMsg } from '../../api/client'
import { discussOps, inviteText, useDiscussInvites, useDiscussions, type Discussion, type Member } from '../../api/discuss'
import { t } from '../../i18n'
import { groupMembers } from '../../lib/discuss'
import { copyText } from '../../lib/util'
import { Badge, Button, Card, Input } from '../../ui/base'
import { Modal, useConfirm } from '../../ui/overlay'
import { useScopedTo } from '../scope'
import { Avatar } from './avatar'
import { nameOf } from './chat'

// 分享页上的「讨论」卡片（R-556 / R-582）：讨论绑定这条分享时显示；默认展示共用邀请（可改人数上限、撤回、重新生成），
// 下方按需添加个人专属邀请；邀请只在网页上复制，不经过会话。

const D = t.discuss

async function copyInvite(text: string, label?: string) {
  if (await copyText(text)) toast.success(label ? D.invitedCopied(label) : D.sharedCopied)
  else toast.error(errMsg(new Error(''), D.fail.copy))
}

export function InviteModal({ d, open, onClose }: { d: Discussion; open: boolean; onClose: () => void }) {
  const invites = useDiscussInvites(d.id, open)
  const byId = new Map(d.members.map((m) => [m.id, m]))
  const shared = invites.data?.shared
  const rows = (invites.data?.invites ?? []).filter((i) => i.state !== 'removed')
  const hasShared = !!shared && !shared.revoked
  return (
    <Modal
      open={open}
      wide
      onClose={onClose}
      title={D.invitesTitle}
      description={D.invitesDesc}
      footer={
        <Button variant="secondary" onClick={onClose}>
          {t.common.close}
        </Button>
      }
    >
      <div className="grid gap-4" data-invites="">
        {!hasShared && !rows.length && <p className="text-[13px] text-fg-3">{D.noInvites}</p>}
        {hasShared && shared && (
          <div data-shared-invite-box="">
            <div className="mb-1.5 flex items-center gap-2">
              <Link2 className="size-4 text-accent" />
              <span className="text-[13.5px] font-semibold text-fg">{D.sharedInvite}</span>
              <span className="text-xs text-fg-3">{D.sharedJoined(shared.joined, shared.max_guests)}</span>
              <Button size="sm" variant="primary" icon={<Copy className="size-3.5" />} className="ml-auto" onClick={() => void copyInvite(inviteText(shared))}>
                {D.copyInvite}
              </Button>
            </div>
            <pre className="rounded-lg border border-line bg-surface-2 px-3 py-2.5 font-mono text-[12px] leading-relaxed break-all whitespace-pre-wrap text-fg-2">{inviteText(shared)}</pre>
          </div>
        )}
        {rows.map((r) => {
          const m = byId.get(r.member_id)
          const text = inviteText(r)
          return (
            <div key={r.member_id}>
              <div className="mb-1.5 flex items-center gap-2">
                {m && <Avatar p={m} size={22} />}
                <span className="text-[13.5px] font-semibold text-fg">{r.invite_name}</span>
                {m?.name && m.name !== r.invite_name && <span className="text-[13px] text-fg-3">@{m.name}</span>}
                <span className="text-xs text-fg-3">{D.memberState[r.state]}</span>
                <Button size="sm" variant="secondary" icon={<Copy className="size-3.5" />} className="ml-auto" onClick={() => void copyInvite(text, r.invite_name)}>
                  {D.copyInvite}
                </Button>
              </div>
              <pre className="rounded-lg border border-line bg-surface-2 px-3 py-2.5 font-mono text-[12px] leading-relaxed break-all whitespace-pre-wrap text-fg-2">{text}</pre>
            </div>
          )
        })}
      </div>
    </Modal>
  )
}

function SharedInviteSection({ d, onOpenModal }: { d: Discussion; onOpenModal: () => void }) {
  const confirm = useConfirm()
  const invites = useDiscussInvites(d.id, d.status === 'active' && !!d.shared_invite && !d.shared_invite.revoked)
  const [limitDraft, setLimitDraft] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const live = d.status === 'active'
  const si = d.shared_invite

  const copyShared = async () => {
    const s = invites.data?.shared ?? (await invites.refetch()).data?.shared
    if (!s || s.revoked) return void onOpenModal()
    await copyInvite(inviteText(s))
  }

  const saveLimit = async () => {
    if (!si || limitDraft === null) return
    const trimmed = limitDraft.trim()
    const n = trimmed === '' ? 0 : Math.round(Number(trimmed))
    if (!Number.isFinite(n) || n < 0 || n > 100 || n === si.max_guests) return setLimitDraft(null)
    setBusy(true)
    try {
      await discussOps.sharedUpdate(d.id, { max_guests: n })
      toast.success(D.sharedLimitSaved)
    } catch (e) {
      toast.error(errMsg(e, D.fail.shared))
    } finally {
      setBusy(false)
      setLimitDraft(null)
    }
  }

  const revokeShared = async () => {
    if (!(await confirm({ title: D.sharedRevokeTitle, description: D.sharedRevokeDesc, confirmText: D.sharedRevoke, danger: true }))) return
    setBusy(true)
    try {
      await discussOps.sharedUpdate(d.id, { revoked: true })
      toast.success(D.sharedRevokedToast)
    } catch (e) {
      toast.error(errMsg(e, D.fail.shared))
    } finally {
      setBusy(false)
    }
  }

  const regenShared = async () => {
    if (si && !si.revoked && !(await confirm({ title: D.sharedRegenTitle, description: D.sharedRegenDesc, confirmText: D.sharedRegen, danger: true }))) return
    setBusy(true)
    try {
      await discussOps.sharedRegenerate(d.id)
      toast.success(D.sharedRegenToast)
    } catch (e) {
      toast.error(errMsg(e, D.fail.shared))
    } finally {
      setBusy(false)
    }
  }

  if (!si) {
    if (!live) return null
    return (
      <div data-shared-invite="" className="mb-3 flex flex-wrap items-center gap-2 rounded-xl border border-dashed border-line-strong bg-surface-2/50 px-3 py-2.5">
        <span className="min-w-0 flex-1 text-[13px] text-fg-2">{D.sharedDesc}</span>
        <Button size="sm" variant="secondary" loading={busy} onClick={() => void regenShared()}>
          {D.sharedCreate}
        </Button>
      </div>
    )
  }

  return (
    <div data-shared-invite="" className="mb-3 rounded-xl border border-line bg-surface-2/60 p-3">
      <div className="flex flex-wrap items-center gap-2">
        <Link2 className="size-4 shrink-0 text-accent" />
        <span className="text-[13.5px] font-semibold text-fg">{D.sharedInvite}</span>
        <Badge tone={si.revoked ? 'neutral' : 'run'}>{si.revoked ? D.sharedRevoked : D.sharedActive}</Badge>
        <span className="text-xs text-fg-3 tabular">{D.sharedJoined(si.joined, si.max_guests)}</span>
        <span className="ml-auto flex flex-wrap items-center gap-1.5">
          {live && !si.revoked && (
            <Button size="sm" variant="primary" icon={<Copy className="size-3.5" />} disabled={busy} onClick={() => void copyShared()}>
              {D.copyInvite}
            </Button>
          )}
          {live && (
            <Button size="sm" variant="ghost" icon={<RotateCw className="size-3.5" />} disabled={busy} onClick={() => void regenShared()}>
              {D.sharedRegen}
            </Button>
          )}
          {live && !si.revoked && (
            <Button size="sm" variant="ghost" className="text-danger hover:text-danger" disabled={busy} onClick={() => void revokeShared()}>
              {D.sharedRevoke}
            </Button>
          )}
        </span>
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-xs text-fg-3">
        <span className="min-w-0 flex-1">{D.sharedDesc}</span>
        {live && !si.revoked && (
          <label className="flex shrink-0 items-center gap-1.5 text-fg-2">
            <span>{D.sharedLimit}</span>
            <Input
              type="number"
              min={0}
              max={100}
              value={limitDraft ?? String(si.max_guests)}
              aria-label={D.sharedLimit}
              onChange={(e) => setLimitDraft(e.target.value)}
              onBlur={() => void saveLimit()}
              onKeyDown={(e) => e.key === 'Enter' && (e.target as HTMLInputElement).blur()}
              style={{ height: 26, width: 64 }}
              className="text-right text-xs"
            />
            <span className="text-fg-3">{D.sharedLimitUnit}</span>
          </label>
        )}
      </div>
    </div>
  )
}

export function DiscussCard({ shareId }: { shareId: string }) {
  const to = useScopedTo()
  const confirm = useConfirm()
  const list = useDiscussions({}, true)
  const d = (list.data ?? []).find((x) => x.share_id === shareId)
  const [open, setOpen] = useState(false)
  const [adding, setAdding] = useState(false)
  const [guestName, setGuestName] = useState('')
  const [busyAdd, setBusyAdd] = useState(false)
  if (!d) return null
  const live = d.status === 'active'
  const sharedGuests = groupMembers(d.members.filter((m) => m.kind === 'guest' && m.from_shared && m.state !== 'removed'))
  const exclusiveGuests = groupMembers(d.members.filter((m) => m.kind === 'guest' && !m.from_shared && m.state !== 'removed'))
  const joined = d.members.filter((m) => m.state === 'joined').length

  const addExclusive = async (e: FormEvent) => {
    e.preventDefault()
    const g = guestName.trim()
    if (!g || busyAdd) return
    setBusyAdd(true)
    try {
      await discussOps.add(d.id, { guest: g })
      toast.success(D.added(g))
      setGuestName('')
      setAdding(false)
    } catch (err) {
      toast.error(errMsg(err, D.fail.add))
    } finally {
      setBusyAdd(false)
    }
  }

  const removeGuest = async (m: Member) => {
    const exclusive = !m.from_shared && !m.is_ai && !m.parent_id
    if (
      !(await confirm({
        title: exclusive ? D.revokeTitle(nameOf(m)) : D.removeGuestTitle(nameOf(m)),
        description: exclusive ? D.revokeDesc : D.removeGuestDesc,
        confirmText: exclusive ? D.revoke : D.remove,
        danger: true,
      }))
    )
      return
    try {
      await discussOps.setRemoved(d.id, m.id, true)
      toast.success(exclusive ? D.revokedToast(nameOf(m)) : D.removedToast(nameOf(m)))
    } catch (err) {
      toast.error(errMsg(err, D.fail.member))
    }
  }

  return (
    <Card className="p-4 sm:p-5" data-discuss-card="">
      <div className="mb-3 flex flex-wrap items-center gap-2">
        <h2 className="flex items-center gap-1.5 text-xs font-semibold tracking-wide text-fg-3">
          <MessagesSquare className="size-3.5" />
          {D.card.head}
        </h2>
        <span className="text-xs text-fg-3">{[D.status[d.status], D.people(joined)].join(t.common.sep)}</span>
        {d.status === 'active' && d.paused && (
          <span className="flex items-center gap-1 text-xs text-wait">
            <PauseCircle className="size-3.5" />
            {D.pausedTip}
          </span>
        )}
        <Link to={to(`discuss/${d.id}`)} className="ml-auto">
          <Button size="sm" variant="soft">
            {D.card.open}
          </Button>
        </Link>
      </div>
      <SharedInviteSection d={d} onOpenModal={() => setOpen(true)} />
      {sharedGuests.length > 0 && (
        <div className="mb-3 grid gap-1" data-shared-guests="">
          {sharedGuests.map(({ member: m, children }) => (
            <div key={m.id} className="min-w-0">
              <div className="flex min-w-0 items-center gap-2.5 rounded-lg py-1">
                <Avatar p={m} size={26} />
                <span className="flex min-w-0 flex-1 items-center gap-1.5 text-[13.5px] text-fg">
                  <span className="truncate">@{m.name || nameOf(m)}</span>
                  {m.is_ai && <span className="shrink-0 rounded-[4px] border border-line px-1 text-[11px] leading-[16px] text-fg-3">{D.guestAI}</span>}
                  {m.model && <span className="truncate text-xs text-fg-3">{m.model}</span>}
                </span>
                {live && (
                  <Button size="sm" variant="ghost" className="shrink-0 text-danger hover:text-danger" onClick={() => void removeGuest(m)}>
                    {D.remove}
                  </Button>
                )}
              </div>
              {children.length > 0 && (
                <div className="ml-4 min-w-0 border-l border-line pl-2.5">
                  {children.map((ch) => (
                    <div key={ch.id} className="flex min-w-0 items-center gap-2 rounded-lg py-1">
                      <Avatar p={ch} size={22} />
                      <span className="flex min-w-0 flex-1 items-center gap-1.5 text-[13px] text-fg">
                        <span className="truncate">@{ch.name || nameOf(ch)}</span>
                        {ch.is_ai && <span className="shrink-0 rounded-[4px] border border-line px-1 text-[11px] leading-[16px] text-fg-3">{D.guestAI}</span>}
                        {ch.model && <span className="truncate text-xs text-fg-3">{ch.model}</span>}
                      </span>
                      {live && (
                        <Button size="sm" variant="ghost" className="shrink-0 text-danger hover:text-danger" onClick={() => void removeGuest(ch)}>
                          {D.remove}
                        </Button>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
      )}
      <div className="mt-2 border-t border-line pt-2.5">
        <div className="mb-1.5 flex items-center gap-2">
          <span className="text-xs font-medium text-fg-3">{D.exclusiveInvites}</span>
          {live && (
            <Button size="sm" variant="ghost" icon={<Plus className="size-3.5" />} className="ml-auto h-7" onClick={() => setAdding((v) => !v)}>
              {D.addExclusive}
            </Button>
          )}
        </div>
        {adding && live && (
          <form onSubmit={addExclusive} className="mb-2 flex gap-2">
            <Input value={guestName} maxLength={40} placeholder={D.addGuestPh} aria-label={D.addGuestPh} onChange={(e) => setGuestName(e.target.value)} autoFocus />
            <Button type="submit" variant="primary" size="sm" loading={busyAdd} disabled={!guestName.trim()}>
              {D.addExclusive}
            </Button>
          </form>
        )}
        {exclusiveGuests.length > 0 ? (
          <div className="grid gap-1">
            {exclusiveGuests.map(({ member: m, children }) => (
              <div key={m.id} className="min-w-0">
                <div className="flex min-w-0 items-center gap-2.5 rounded-lg py-1">
                  <Avatar p={m} size={26} />
                  <span className="flex min-w-0 flex-1 items-center gap-1.5 text-[13.5px] text-fg">
                    <span className="truncate">
                      {m.invite_name || nameOf(m)}
                      {m.name && m.name !== m.invite_name && <span className="ml-1.5 text-fg-3">@{m.name}</span>}
                    </span>
                    {m.is_ai && <span className="shrink-0 rounded-[4px] border border-line px-1 text-[11px] leading-[16px] text-fg-3">{D.guestAI}</span>}
                    {m.state === 'invited' && <span className="shrink-0 text-xs text-fg-3">{D.memberState.invited}</span>}
                  </span>
                  {!m.is_ai && !m.parent_id && (
                    <Button size="sm" variant="ghost" className="shrink-0" icon={<Copy className="size-3.5" />} onClick={() => setOpen(true)}>
                      {D.copyInvite}
                    </Button>
                  )}
                  {live && (
                    <Button size="sm" variant="ghost" className="shrink-0 text-danger hover:text-danger" onClick={() => void removeGuest(m)}>
                      {!m.is_ai && !m.parent_id ? D.revoke : D.remove}
                    </Button>
                  )}
                </div>
                {children.length > 0 && (
                  <div className="ml-4 min-w-0 border-l border-line pl-2.5">
                    {children.map((ch) => (
                      <div key={ch.id} className="flex min-w-0 items-center gap-2 rounded-lg py-1">
                        <Avatar p={ch} size={22} />
                        <span className="flex min-w-0 flex-1 items-center gap-1.5 text-[13px] text-fg">
                          <span className="truncate">@{ch.name || nameOf(ch)}</span>
                          {ch.is_ai && <span className="shrink-0 rounded-[4px] border border-line px-1 text-[11px] leading-[16px] text-fg-3">{D.guestAI}</span>}
                          {ch.model && <span className="truncate text-xs text-fg-3">{ch.model}</span>}
                        </span>
                        {live && (
                          <Button size="sm" variant="ghost" className="shrink-0 text-danger hover:text-danger" onClick={() => void removeGuest(ch)}>
                            {D.remove}
                          </Button>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            ))}
          </div>
        ) : (
          <p className="text-xs text-fg-3">{D.exclusiveHint}</p>
        )}
      </div>
      <p className="mt-2.5 text-xs text-fg-3">{D.card.note}</p>
      <InviteModal d={d} open={open} onClose={() => setOpen(false)} />
    </Card>
  )
}
