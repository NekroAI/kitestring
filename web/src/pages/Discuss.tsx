import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { OwnerRefs } from '../app/discuss/refs'
import { Link, useParams } from 'react-router'
import { Bot, ChevronLeft, MessagesSquare, MoreHorizontal, Share2, Users } from 'lucide-react'
import { toast } from 'sonner'
import { errMsg } from '../api/client'
import { discussOps, ownerPage, useDiscussion, useMessageFeed, type Discussion } from '../api/discuss'
import { t } from '../i18n'
import { expiryAt, type ExpiryChoice } from '../lib/share'
import { firstUnread } from '../lib/discuss'
import { copyText, cx, useMedia, usePref } from '../lib/util'
import { Button, Empty, ErrorState, Tip } from '../ui/base'
import { BottomSheet, Menu, Modal, useConfirm } from '../ui/overlay'
import { defaultSrc, uploadFile } from '../ui/attach'
import { useScope } from '../app/scope'
import { ExpiryPicker, isoDay } from '../app/shares'
import { Avatar } from '../app/discuss/avatar'
import { Composer, Stream } from '../app/discuss/chat'
import { PeoplePanel, shareUntil } from '../app/discuss/people'

// 讨论界面（R-556）：侧栏（手机在「更多」）点讨论进入。
// 桌面：左边消息流 + 输入框，右边参与者面板（可收起，记在本机）；手机：全屏，参与者从底部抽屉打开。

const D = t.discuss

export function HeadMeta({ d }: { d: Discussion }) {
  const live = d.members.filter((m) => m.state === 'joined')
  return (
    <span className="flex min-w-0 items-center gap-2 text-[12.5px] text-fg-3">
      <span data-head-avatars="" className="flex shrink-0 items-center gap-1">
        {live.slice(0, 5).map((m) => {
          const tip = m.ai_state ? `${m.name}${t.common.sep}${D.aiState[m.ai_state] ?? ''}` : m.name
          return (
            <Tip key={m.id} content={tip}>
              <span className="inline-flex">
                <Avatar p={m} size={20} statusDot className="ring-1 ring-surface" />
              </span>
            </Tip>
          )
        })}
      </span>
      <span className="truncate">{[D.people(live.length), d.share ? shareUntil(d.share.expires_at) : D.internalOnly].join(t.common.sep)}</span>
    </span>
  )
}

function useReadMark(d: Discussion | undefined, lastSeq: number, atBottom: boolean) {
  const sent = useRef(0)
  useEffect(() => {
    if (!d || !atBottom || lastSeq <= Math.max(d.read_seq, sent.current)) return
    const go = () => {
      if (document.visibilityState !== 'visible') return
      sent.current = lastSeq
      void discussOps.read(d.id, lastSeq).catch(() => {})
    }
    const tm = window.setTimeout(go, 600)
    document.addEventListener('visibilitychange', go)
    return () => {
      window.clearTimeout(tm)
      document.removeEventListener('visibilitychange', go)
    }
  }, [d, lastSeq, atBottom])
}

function RelinkDialog({ open, onClose, id }: { open: boolean; onClose: () => void; id: string }) {
  const [exp, setExp] = useState<ExpiryChoice>('7')
  const [date, setDate] = useState(() => isoDay(new Date(Date.now() + 7 * 86_400_000)))
  const [busy, setBusy] = useState(false)
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={D.relinkTitle}
      description={D.relinkDesc}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            {t.common.cancel}
          </Button>
          <Button
            variant="primary"
            loading={busy}
            onClick={async () => {
              const at = expiryAt(exp, date)
              setBusy(true)
              try {
                await discussOps.relink(id, at ? { expires_at: at.toISOString() } : { forever: true })
                toast.success(D.relinked)
                onClose()
              } catch (e) {
                toast.error(errMsg(e, D.fail.relink))
              } finally {
                setBusy(false)
              }
            }}
          >
            {D.relink}
          </Button>
        </>
      }
    >
      <ExpiryPicker
        exp={exp}
        date={date}
        onChange={(e, v) => {
          setExp(e)
          setDate(v)
        }}
      />
    </Modal>
  )
}

// EndedBar：讨论已结束时替换输入框上方的一条：写原因，给「恢复讨论」或「接续新分享」
function EndedBar({ d, compact }: { d: Discussion; compact?: boolean }) {
  const [relink, setRelink] = useState(false)
  const shareGone = !!d.share && d.share.status !== 'active'
  const reopen = async () => {
    try {
      await discussOps.reopen(d.id)
      toast.success(D.reopened)
    } catch (e) {
      toast.error(errMsg(e, D.fail.reopen))
    }
  }
  return (
    <div data-ended="" className={cx('flex shrink-0 flex-wrap items-center gap-2 border-t border-line bg-surface-2 py-2.5 text-[13px] text-fg-2', compact ? 'px-3' : 'px-5')}>
      <span className="min-w-0 flex-1">
        <span className="font-medium text-fg">{D.endedReason[d.ended_reason || 'closed'] ?? D.ended}</span>
        <span className="ml-1.5 text-fg-3">{D.endedHint}</span>
      </span>
      {shareGone || (d.share_id && !d.share) ? (
        <Button size="sm" variant="soft" onClick={() => setRelink(true)}>
          {D.relink}
        </Button>
      ) : (
        <Button size="sm" variant="soft" onClick={() => void reopen()}>
          {D.reopen}
        </Button>
      )}
      <RelinkDialog open={relink} onClose={() => setRelink(false)} id={d.id} />
    </div>
  )
}

function useEnd(d: Discussion | undefined) {
  const confirm = useConfirm()
  return async () => {
    if (!d || !(await confirm({ title: D.endTitle, description: D.endDesc, confirmText: D.endOk, danger: true }))) return
    try {
      await discussOps.end(d.id)
      toast(D.ended)
    } catch (e) {
      toast.error(errMsg(e, D.fail.end))
    }
  }
}

export default function DiscussPage() {
  const { id = '' } = useParams()
  const sc = useScope()
  const pc = useMedia('(min-width: 768px)')
  const q = useDiscussion(id)
  const d = q.data
  const [panel, setPanel] = usePref<boolean>('ks.discuss.panel', true)
  const [sheet, setSheet] = useState(false)
  const [atBottom, setAtBottom] = useState(true)
  const [copyingAi, setCopyingAi] = useState(false)
  const fetchPage = useCallback((p: Parameters<typeof ownerPage>[1]) => ownerPage(id, p), [id])
  const feed = useMessageFeed(id, d?.last_seq, fetchPage)
  const me = d?.owner_member_id ?? ''
  // 未读分隔线按进入时的已读位置画，读过以后不跟着移动
  const readAtOpen = useRef<{ id: string; seq: number } | null>(null)
  if (d && readAtOpen.current?.id !== d.id) readAtOpen.current = { id: d.id, seq: d.read_seq }
  const unreadFrom = useMemo(() => (feed.ready ? firstUnread(feed.msgs, readAtOpen.current?.seq ?? 0, me) : 0), [feed.ready, feed.msgs, me])
  const lastSeq = feed.msgs.length ? feed.msgs[feed.msgs.length - 1].seq : 0
  useReadMark(d, lastSeq, atBottom)
  const end = useEnd(d)

  useEffect(() => {
    if (d?.title) document.title = `${d.title}${t.common.sep}${t.app.name}`
  }, [d?.title])

  if (q.isError)
    return q.error && (q.error as { status?: number }).status === 404 ? (
      <Empty icon={<MessagesSquare className="size-5" />} title={D.notFound}>
        {D.notFoundHint}
      </Empty>
    ) : (
      <ErrorState error={q.error} onRetry={() => q.refetch()} />
    )

  const active = d?.status === 'active'
  const meMember = d?.members.find((m) => m.id === me)
  const disabled = !d ? ' ' : !active ? D.placeholderEnded : meMember?.state === 'removed' ? D.placeholderRemoved : undefined
  const forAI = async () => {
    if (!d || copyingAi) return
    setCopyingAi(true)
    try {
      const text = await discussOps.forAI(d.id)
      if (await copyText(text)) toast.success(D.guestPage.copiedForAi)
      else throw new Error('')
    } catch (e) {
      toast.error(errMsg(e, D.fail.copy))
    } finally {
      setCopyingAi(false)
    }
  }
  const resume = async () => {
    try {
      await discussOps.resume(id)
      toast.success(D.resumed)
    } catch (e) {
      toast.error(errMsg(e, D.fail.resume))
    }
  }
  const send = async (text: string, files: string[]) => {
    const r = await discussOps.post(id, text, files)
    feed.add({ ...r.message, files: r.message.files ?? [], mentions: r.message.mentions ?? [] })
    return r.notes
  }
  const stream = d && (
    <OwnerRefs id={d.id} msgs={feed.msgs}>
    <Stream
      msgs={feed.msgs}
      members={d.members}
      me={me}
      viewer="owner"
      paused={d.paused}
      active={!!active}
      unreadFrom={unreadFrom}
      hasMore={feed.hasMore}
      onOlder={feed.loadOlder}
      onResume={resume}
      src={defaultSrc}
      compact={!pc}
      ready={feed.ready}
      onBottom={setAtBottom}
    />
    </OwnerRefs>
  )
  const composer = d && (active ? <Composer draftKey={`discuss:${d.id}`} members={d.members} me={me} viewer="owner" disabled={disabled} compact={!pc} upload={uploadFile} src={defaultSrc} send={send} /> : <EndedBar d={d} compact={!pc} />)
  const more = d && (
    <Menu
      trigger={
        <Button size="icon-sm" variant="ghost" aria-label={t.common.more}>
          <MoreHorizontal className="size-4" />
        </Button>
      }
      items={[active ? { label: D.end, danger: true, onSelect: () => void end() } : { label: D.reopen, onSelect: () => void discussOps.reopen(d.id).then(() => toast.success(D.reopened), (e) => toast.error(errMsg(e, D.fail.reopen))) }]}
    />
  )

  if (!pc)
    return (
      <div data-discuss-page="" className="fixed inset-0 z-40 flex flex-col bg-bg">
        <header className="glass flex shrink-0 items-center gap-1 border-b border-line/70 pt-(--safe-t) pr-2 pl-1">
          <div className="flex h-14 min-w-0 flex-1 items-center gap-1">
            <Link to={sc.to('more')} aria-label={t.common.back} className="flex size-10 shrink-0 items-center justify-center rounded-full text-fg-2">
              <ChevronLeft className="size-6" />
            </Link>
            <div className="min-w-0 flex-1">
              <div className="truncate font-display text-[16px] font-semibold text-fg">{d?.title ?? ''}</div>
              {d && <HeadMeta d={d} />}
            </div>
            {active && (
              <button type="button" data-copy-for-ai="" aria-label={D.guestPage.copyForAi} disabled={copyingAi} onClick={() => void forAI()} className="flex size-10 shrink-0 items-center justify-center rounded-full text-fg-2 disabled:opacity-50">
                <Bot className="size-5" />
              </button>
            )}
            <button aria-label={D.peopleHead} onClick={() => setSheet(true)} className="flex size-10 shrink-0 items-center justify-center rounded-full text-fg-2">
              <Users className="size-5" />
            </button>
          </div>
        </header>
        {stream}
        {composer}
        <BottomSheet open={sheet} onClose={() => setSheet(false)} title={D.peopleHead} className="flex max-h-[82dvh] flex-col rounded-t-3xl border-t border-line bg-surface pb-[max(1rem,var(--safe-b))]">
          {d && <PeoplePanel d={d} me={me} viewer="owner" msgs={feed.msgs} lastSeq={d.last_seq} />}
        </BottomSheet>
      </div>
    )
  return (
    <div data-discuss-page="" className="-mt-1 flex h-[calc(100dvh-44px)] overflow-hidden rounded-[14px] border border-line bg-surface/70 shadow-sh1">
      <section className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-[60px] shrink-0 items-center gap-2 border-b border-line bg-surface px-5">
          <div className="min-w-0 flex-1">
            <h1 className="truncate font-display text-[18px] font-semibold tracking-wide text-fg">{d?.title ?? ''}</h1>
            {d && <HeadMeta d={d} />}
          </div>
          {active && (
            <Tip content={D.guestPage.copyForAiTip}>
              <Button data-copy-for-ai="" size="sm" variant="secondary" icon={<Bot className="size-4" />} aria-label={D.guestPage.copyForAi} loading={copyingAi} onClick={() => void forAI()}>
                {D.guestPage.copyForAi}
              </Button>
            </Tip>
          )}
          {d?.share_id && (
            <Link to={sc.to(`shares/${d.share_id}`)}>
              <Button size="sm" variant="ghost" icon={<Share2 className="size-4" />}>
                {D.manageShare}
              </Button>
            </Link>
          )}
          <Tip content={D.peopleHead}>
            <Button size="icon-sm" variant="ghost" aria-label={D.peopleHead} aria-pressed={panel} onClick={() => setPanel(!panel)} className={cx(panel && 'bg-wash-2 text-fg')}>
              <Users className="size-4" />
            </Button>
          </Tip>
          {more}
        </header>
        <div className="flex min-h-0 flex-1 flex-col bg-bg/50">{stream}</div>
        {composer}
      </section>
      {panel && d && <PeoplePanel d={d} me={me} viewer="owner" msgs={feed.msgs} lastSeq={d.last_seq} className="w-[300px] shrink-0 border-l border-line bg-surface" />}
    </div>
  )
}
