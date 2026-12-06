import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Bot, ChevronDown, MessagesSquare, Users } from 'lucide-react'
import { toast } from 'sonner'
import { ApiError, errMsg } from '../api/client'
import { guestDiscussKey, guestOps, useGuestDiscussion, useMessageFeed, type GuestDiscussion, type PageQuery } from '../api/discuss'
import { t } from '../i18n'
import { firstUnread, nameProblem } from '../lib/discuss'
import { copyText, cx, useMedia } from '../lib/util'
import { Button, Input, Tip } from '../ui/base'
import { BottomSheet } from '../ui/overlay'
import { Avatar } from '../app/discuss/avatar'
import { Composer, Stream } from '../app/discuss/chat'
import { PeoplePanel, shareUntil } from '../app/discuss/people'
import { Failed, Loading } from './views'
import { GuestRefs } from './discussRefs'
import type { FileSrc } from '../ui/attach'

// 访客讨论页（R-556）：/s/<token>/d。对方不装纸鸢，浏览器打开邀请里的链接即可。
// 可以先看对话，发言前在输入框处起名（也是别人 @ 你的名字）。「复制给你的 AI」复制接入说明（不含最近消息，AI 接入后通过接口读取），由人转贴给网页上的 AI。

const D = t.discuss
const G = t.discuss.guestPage

// 访客读到哪里记在本机（访客页不登录），用来画未读分隔线和目录里的「有新消息」
const seenKey = (token: string) => `ks.guest.discuss.seen.${token}`
export function loadSeen(token: string): number {
  try {
    return Number(localStorage.getItem(seenKey(token))) || 0
  } catch {
    return 0
  }
}
function saveSeen(token: string, seq: number) {
  try {
    if (seq > loadSeen(token)) localStorage.setItem(seenKey(token), String(seq))
  } catch {
    // 无痕模式等：不记
  }
}

// 访客首次加入后在本机记住 Hub 签发的个人身份凭证（连同名字），同一浏览器再次打开原邀请链接时直接接上原身份，不用重新起名（R-582 / R-589 / D-9625）。
// 兼容 R-582 旧键格式（纯 token 字符串）；本地存储读写失败（无痕模式等）时页面照常可用。
const guestJoinedKey = (token: string) => `ks.guest.shared.joined.${token}`
export function loadGuestJoined(token: string): string {
  try {
    const raw = localStorage.getItem(guestJoinedKey(token))
    if (!raw) return ''
    if (raw.startsWith('{')) {
      const parsed = JSON.parse(raw) as { token?: string }
      return typeof parsed.token === 'string' ? parsed.token : ''
    }
    return raw
  } catch {
    return ''
  }
}
export function saveGuestJoined(inviteToken: string, personalToken: string, name?: string) {
  try {
    localStorage.setItem(guestJoinedKey(inviteToken), JSON.stringify({ token: personalToken, name: name ?? '' }))
  } catch {
    // 无痕模式等：不记
  }
}
export function clearGuestJoined(inviteToken: string) {
  try {
    localStorage.removeItem(guestJoinedKey(inviteToken))
  } catch {
    // 无痕模式等：忽略
  }
}

function HeadMeta({ g }: { g: GuestDiscussion }) {
  const live = g.members.filter((m) => m.state === 'joined')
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
      <span className="truncate">{[D.people(live.length), shareUntil(g.expires_at)].join(t.common.sep)}</span>
    </span>
  )
}

function NameGate({ token, compact }: { token: string; compact: boolean }) {
  const nav = useNavigate()
  const qc = useQueryClient()
  const [name, setName] = useState('')
  const [touched, setTouched] = useState(false)
  const [serverErr, setServerErr] = useState('')
  const [busy, setBusy] = useState(false)
  const problem = nameProblem(name)
  const shown = serverErr || (touched && problem && problem !== 'empty' ? G.nameErr[problem] : name && problem === 'chars' ? G.nameErr[problem] : '')
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setTouched(true)
    setServerErr('')
    if (problem || busy) return
    setBusy(true)
    try {
      const res = await guestOps.join(token, name.trim().replace(/^@/, ''))
      if (res.token) {
        saveGuestJoined(token, res.token, res.me.name)
        toast.success(G.joined)
        nav(`/s/${encodeURIComponent(res.token)}/d`, { replace: true, state: { fromInvite: token } })
        return
      }
      toast.success(G.joined)
      await qc.invalidateQueries({ queryKey: guestDiscussKey(token) })
    } catch (e) {
      setServerErr(e instanceof ApiError && e.status < 500 ? e.message : errMsg(e, D.fail.join))
    } finally {
      setBusy(false)
    }
  }
  return (
    <form data-name-gate="" onSubmit={submit} className={cx('shrink-0 border-t border-line bg-surface pt-3 pb-[max(0.875rem,var(--safe-b))]', compact ? 'px-4' : 'px-5')}>
      <div className="text-[13.5px] font-semibold text-fg">{G.gateTitle}</div>
      <p className="mt-0.5 text-[12.5px] text-fg-3">{G.gateSub}</p>
      <div className="mt-2.5 flex max-w-lg items-center gap-2">
        <Input
          className="min-w-0 flex-1"
          value={name}
          onChange={(e) => {
            setName(e.target.value)
            if (serverErr) setServerErr('')
          }}
          onBlur={() => name && setTouched(true)}
          aria-invalid={!!shown}
          maxLength={25}
          aria-label={G.name}
          placeholder={G.name}
        />
        <Button type="submit" variant="primary" loading={busy} disabled={!!problem}>
          {G.join}
        </Button>
      </div>
      <p className={cx('mt-1.5 max-w-lg truncate text-[12px] leading-snug', shown ? 'text-danger' : 'text-fg-3')}>{shown || G.nameHint}</p>
    </form>
  )
}

export default function GuestDiscuss({ token }: { token: string }) {
  const q = useGuestDiscussion(token)
  const g = q.data
  const pc = useMedia('(min-width: 1024px)')
  const narrow = !useMedia('(min-width: 640px)')
  const [people, setPeople] = useState(false)
  const [bgOpen, setBgOpen] = useState(true)
  const [atBottom, setAtBottom] = useState(true)
  const fetchPage = useCallback((p: PageQuery) => guestOps.page(token, p), [token])
  const feed = useMessageFeed(token, g?.cursor, fetchPage)
  const me = g?.me.id ?? ''
  const seenAtOpen = useRef<number | null>(null)
  if (seenAtOpen.current === null) seenAtOpen.current = loadSeen(token)
  const unreadFrom = useMemo(() => (feed.ready && seenAtOpen.current ? firstUnread(feed.msgs, seenAtOpen.current, me) : 0), [feed.ready, feed.msgs, me])
  const lastSeq = feed.msgs.length ? feed.msgs[feed.msgs.length - 1].seq : 0
  useEffect(() => {
    if (atBottom && lastSeq && document.visibilityState === 'visible') saveSeen(token, lastSeq)
  }, [atBottom, lastSeq, token])
  // 第一次进来时背景展开；读过、消息也多了以后默认收起（按打开页面时记下的读到位置判断）
  useEffect(() => {
    if (feed.ready && feed.msgs.length > 6 && seenAtOpen.current) setBgOpen(false)
  }, [feed.ready]) // eslint-disable-line react-hooks/exhaustive-deps

  if (q.isPending) return <Loading />
  if (q.isError) return <Failed error={q.error} onRetry={() => q.refetch()} />
  const gd = g!
  const active = gd.status === 'active'
  const removed = gd.me.state === 'removed'
  const named = !!gd.me.name
  const canForAI = active && !removed && (!gd.shared || named)
  const forAI = async () => {
    try {
      const text = await guestOps.forAI(token)
      if (await copyText(text)) toast.success(G.copiedForAi)
      else throw new Error('')
    } catch (e) {
      toast.error(errMsg(e, D.fail.copy))
    }
  }
  const send = async (text: string, files: string[]) => {
    const r = await guestOps.post(token, text, files)
    feed.add({ ...r.message, files: r.message.files ?? [], mentions: r.message.mentions ?? [] })
    return r.notes
  }
  // 讨论附件只走讨论附件的地址（R-585）：查看器、缩略图、下载、隔离打开都不碰 /api/files
  const src: FileSrc = { file: (id, o) => guestOps.fileOpt(token, id, o), isolated: (id) => guestOps.isolatedUrl(token, id) }
  const panel = <PeoplePanel me={me} viewer="guest" members={gd.members} bgPublic={gd.bg_public} rules={gd.rules} msgs={feed.msgs} lastSeq={gd.cursor} onClose={pc ? () => setPeople(false) : undefined} />
  return (
    <div data-guest-discuss="" className="relative flex h-full">
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-12 shrink-0 items-center gap-2 border-b border-line bg-surface px-4 sm:px-5">
          <MessagesSquare className="size-4 shrink-0 text-fg-3" />
          <div className="min-w-0 flex-1">
            <HeadMeta g={gd} />
          </div>
          {canForAI ? (
            <Tip content={G.copyForAiTip}>
              <Button size="sm" variant="secondary" icon={<Bot className="size-4" />} aria-label={G.copyForAi} onClick={() => void forAI()}>
                {narrow ? undefined : G.copyForAi}
              </Button>
            </Tip>
          ) : (
            active &&
            !removed && (
              <Tip content={G.copyForAiNeedJoin}>
                <span>
                  <Button size="sm" variant="secondary" icon={<Bot className="size-4" />} aria-label={G.copyForAi} disabled>
                    {narrow ? undefined : G.copyForAi}
                  </Button>
                </span>
              </Tip>
            )
          )}
          <Tip content={D.peopleHead}>
            <Button size="icon-sm" variant="ghost" aria-label={D.peopleHead} aria-pressed={people} onClick={() => setPeople(!people)} className={cx(people && 'bg-wash-2 text-fg')}>
              <Users className="size-4" />
            </Button>
          </Tip>
        </header>
        {(gd.bg_public || gd.title) && (
          <div data-bg-bar="" className="shrink-0 border-b border-line bg-surface-2 px-4 py-2 text-[12.5px] text-fg-2 sm:px-5">
            <button type="button" onClick={() => setBgOpen(!bgOpen)} aria-expanded={bgOpen} className="flex w-full min-w-0 items-center gap-1.5 text-left font-semibold text-fg">
              <ChevronDown className={cx('size-3.5 shrink-0 text-fg-3 transition-transform', !bgOpen && '-rotate-90')} />
              <span className="shrink-0">{D.bg}</span>
              {!bgOpen && <span className="min-w-0 truncate font-normal text-fg-3">{gd.bg_public.split('\n')[0]}</span>}
            </button>
            {bgOpen && <p className="mt-1 pl-5 leading-relaxed whitespace-pre-wrap">{gd.bg_public || D.bgEmpty}</p>}
          </div>
        )}
        <div className="flex min-h-0 flex-1 flex-col bg-bg/50">
          <GuestRefs token={token} msgs={feed.msgs}>
          <Stream
            msgs={feed.msgs}
            members={gd.me.id && !gd.members.some((m) => m.id === gd.me.id) ? gd.members.concat([gd.me]) : gd.members}
            me={me}
            viewer="guest"
            paused={gd.paused}
            active={active}
            unreadFrom={unreadFrom}
            hasMore={feed.hasMore}
            onOlder={feed.loadOlder}
            src={src}
            compact={narrow}
            ready={feed.ready}
            onBottom={setAtBottom}
          />
          </GuestRefs>
        </div>
        {active && !removed && !named ? (
          <NameGate token={token} compact={narrow} />
        ) : (
          <Composer
            draftKey={`guestd:${token}`}
            members={gd.members}
            me={me}
            viewer="guest"
            compact={narrow}
            disabled={!active ? G.ended : removed ? G.removed : undefined}
            upload={(f) => guestOps.upload(token, f)}
            src={src}
            send={send}
          />
        )}
      </div>
      {pc && people && <div className="w-[300px] shrink-0 border-l border-line bg-surface">{panel}</div>}
      {!pc && (
        <BottomSheet open={people} onClose={() => setPeople(false)} title={D.peopleHead} className="flex max-h-[82dvh] flex-col rounded-t-3xl border-t border-line bg-surface pb-[max(1rem,var(--safe-b))]">
          {panel}
        </BottomSheet>
      )}
    </div>
  )
}
