import { useState } from 'react'
import { Link } from 'react-router'
import { Copy, MessagesSquare, PauseCircle } from 'lucide-react'
import { toast } from 'sonner'
import { errMsg } from '../../api/client'
import { inviteText, useDiscussInvites, useDiscussions, type Discussion } from '../../api/discuss'
import { t } from '../../i18n'
import { copyText } from '../../lib/util'
import { Button, Card } from '../../ui/base'
import { Modal } from '../../ui/overlay'
import { useScopedTo } from '../scope'
import { Avatar } from './avatar'
import { nameOf } from './chat'

// 分享页上的「讨论」卡片（R-556）：讨论绑定这条分享时显示；每位访客一条邀请，只在网页上复制，不经过会话。

const D = t.discuss

async function copyInvite(text: string, name: string) {
  if (await copyText(text)) toast.success(D.invitedCopied(name))
  else toast.error(errMsg(new Error(''), D.fail.copy))
}

export function InviteModal({ d, open, onClose }: { d: Discussion; open: boolean; onClose: () => void }) {
  const invites = useDiscussInvites(d.id, open)
  const byId = new Map(d.members.map((m) => [m.id, m]))
  const rows = (invites.data ?? []).filter((i) => i.state !== 'removed')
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
        {!rows.length && <p className="text-[13px] text-fg-3">{D.noInvites}</p>}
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

export function DiscussCard({ shareId }: { shareId: string }) {
  const to = useScopedTo()
  const list = useDiscussions({}, true)
  const d = (list.data ?? []).find((x) => x.share_id === shareId)
  const [open, setOpen] = useState(false)
  if (!d) return null
  const guests = d.members.filter((m) => m.kind === 'guest' && m.state !== 'removed')
  const joined = d.members.filter((m) => m.state === 'joined').length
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
      {guests.length > 0 && (
        <div className="grid gap-1">
          {guests.map((m) => (
            <div key={m.id} className="flex items-center gap-2.5 rounded-lg py-1">
              <Avatar p={m} size={26} />
              <span className="min-w-0 flex-1 truncate text-[13.5px] text-fg">
                {m.invite_name || nameOf(m)}
                {m.name && <span className="ml-1.5 text-fg-3">@{m.name}</span>}
                {m.state === 'invited' && <span className="ml-1.5 text-xs text-fg-3">{D.memberState.invited}</span>}
              </span>
              <Button size="sm" variant="ghost" icon={<Copy className="size-3.5" />} onClick={() => setOpen(true)}>
                {D.copyInvite}
              </Button>
            </div>
          ))}
        </div>
      )}
      <p className="mt-2 text-xs text-fg-3">{D.card.note}</p>
      <InviteModal d={d} open={open} onClose={() => setOpen(false)} />
    </Card>
  )
}
