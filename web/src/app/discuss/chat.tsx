import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ArrowDown, AtSign, Check, Download, Eye, FileText, Loader2, Paperclip, PauseCircle, SendHorizontal, X } from 'lucide-react'
import { toast } from 'sonner'
import { errMsg } from '../../api/client'
import type { Member, Msg } from '../../api/discuss'
import { t } from '../../i18n'
import { aiActivitySummary, aiReadMarks, applyMention, charCount, clock, dayKey, dayLabel, dropLiveReaders, filterMentions, longSummary, MSG_MAX, mentionQuery, offlineMentions, overLimit, sameRun, segments, unreadAfter } from '../../lib/discuss'
import { fmtSize, isImage } from '../../lib/files'
import { modelShort } from '../../lib/model'
import { cx } from '../../lib/util'
import { Button, Kbd, Tip } from '../../ui/base'
import { Modal } from '../../ui/overlay'
import { roleName } from '../../i18n/roles'
import { useDraft } from '../draft'
import { defaultSrc, FileSrcContext, Lightbox, ThumbImg, type FileSrc } from '../../ui/attach'
import { Avatar, aiDotClass, colorOf } from './avatar'
import { ChatImages } from './images'
import { AssetRefCards } from './refs'
import { discussRefPattern, Linkify } from '../../ui/refmark'

// 讨论界面（R-556 / R-588）：所有者网页和访客讨论页共用。viewer 决定「自己」是谁、能不能点「继续」。
// 形式参照聊天软件：别人的消息在左（头像、名字、身份），自己的在右；同一个人 5 分钟内连发的并成一组；消息下方显示已读到这里的 AI 头像。

const D = t.discuss
export type FileRef = { id: string; name: string; mime: string; size: number; w?: number; h?: number }
export type Viewer = 'owner' | 'guest'

export const nameOf = (m: Member) => m.name || m.invite_name || ''
// tagOf：名字旁的小标签。会话写身份，访客写「访客」；你本人在访客页写「分享者」（没设称呼、名字就是「分享者」时不重复），在自己的网页上不写。
// 主调度、主助理的 @ 名就是身份名，不再重复写身份。已有「替某某」归属标签的访客 AI 不再重复堆「AI」标签（R-633）。
export function tagOf(m: Pick<Member, 'kind' | 'role' | 'label' | 'name' | 'is_ai' | 'owner_name'>, viewer: Viewer): string {
  if (m.kind === 'owner') return viewer === 'guest' && m.name !== D.owner ? D.owner : ''
  if (m.kind === 'guest') {
    if (m.is_ai && m.owner_name) return ''
    return m.is_ai ? D.guestAI : D.guest
  }
  const r = (m.role && roleName(m.role)) || m.label
  return r === m.name ? '' : r
}

// OwnerBadge：访客 AI 的「替某某」标签（R-633），区分链接认证（实框淡绿 + 对勾）与共用链接自报（虚框淡灰 +「自报」）。
export function OwnerBadge({ ownerName, verified }: { ownerName?: string; verified?: boolean }) {
  const name = ownerName?.trim()
  if (!name) return null
  if (verified) {
    return (
      <Tip content={D.ownerVerifiedTip(name)}>
        <span
          data-owner-source="verified"
          className="inline-flex max-w-[120px] shrink-0 items-center gap-0.5 rounded-[4px] border border-run/30 bg-run-soft/70 px-1 text-[11px] leading-[16px] whitespace-nowrap text-run"
        >
          <Check className="size-2.5 shrink-0 stroke-[2.5]" aria-hidden />
          <span className="truncate">{D.ownerFor(name)}</span>
        </span>
      </Tip>
    )
  }
  return (
    <Tip content={D.ownerClaimedTip(name)}>
      <span
        data-owner-source="claimed"
        className="inline-flex max-w-[140px] shrink-0 items-center gap-0.5 rounded-[4px] border border-dashed border-line-strong px-1 text-[11px] leading-[16px] whitespace-nowrap text-fg-3"
      >
        <span className="truncate">{D.ownerFor(name)}</span>
        <span aria-hidden>{t.common.sep}</span>
        <span className="shrink-0">{D.ownerClaimed}</span>
      </span>
    </Tip>
  )
}

// Body：正文里的 @ 画成带颜色的标记；@ 的是正在看的人时用朱砂底。引用的 R-x / P-x / A-x 画成印记（R-621），点开在讨论页里看。
function Body({ text, members, me }: { text: string; members: Member[]; me: string }) {
  const named = useMemo(() => members.map((m) => ({ id: m.id, name: m.name })), [members])
  const byId = useMemo(() => new Map(members.map((m) => [m.id, m])), [members])
  return (
    <>
      {segments(text, named).map((s, i) => {
        const p = s.id ? byId.get(s.id) : undefined
        if (!p)
          return (
            <Fragment key={i}>
              <Linkify text={s.text} pattern={discussRefPattern} flow />
            </Fragment>
          )
        if (p.id === me)
          return (
            <span key={i} data-mention-me="" className="rounded-[5px] bg-seal px-1 py-px font-medium text-seal-fg">
              {s.text}
            </span>
          )
        const c = colorOf(p)
        return (
          <span key={i} className="rounded-[5px] px-1 py-px font-medium" style={{ color: c.fg, background: c.soft }}>
            {s.text}
          </span>
        )
      })}
    </>
  )
}

// FileCard：讨论里的文件卡。点卡片或「查看」进统一查看器（R-585），整个讨论的附件为一组左右切换；
// md（含正文过长转成的「消息全文.md」）、PDF 等都在页面里看，不再在新标签打开原文件（那样会直接下载）。
export function FileCard({ f, src, group }: { f: FileRef; src: FileSrc; group: FileRef[] }) {
  const img = isImage(f.mime)
  return (
    <FileSrcContext.Provider value={src}>
      <Lightbox f={f} group={group}>
        <div data-file-card="" role="button" tabIndex={0} aria-label={t.attach.previewOf(f.name)} className="mt-2 flex cursor-pointer items-center gap-3 rounded-[10px] border border-line bg-surface px-3 py-2.5 whitespace-normal transition hover:border-line-strong">
          {img ? (
            <span className="block size-9 shrink-0 overflow-hidden rounded-lg bg-surface-2">
              <ThumbImg id={f.id} alt="" className="size-full object-cover" loading="lazy" />
            </span>
          ) : (
            <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-kind-font-soft text-kind-font">
              <FileText className="size-[18px]" />
            </span>
          )}
          <div className="min-w-0 flex-1">
            <div className="truncate text-[13.5px] font-medium text-fg">{f.name}</div>
            <div className="text-xs text-fg-3 tabular">{fmtSize(f.size)}</div>
          </div>
          <Tip content={D.preview}>
            <span aria-hidden className="flex size-8 items-center justify-center rounded-lg text-fg-3 hover:bg-hover hover:text-fg">
              <Eye className="size-4" />
            </span>
          </Tip>
          <Tip content={D.download}>
            <a href={src.file(f.id, { download: true })} download={f.name} aria-label={D.download} onClick={(e) => e.stopPropagation()} className="flex size-8 items-center justify-center rounded-lg text-fg-3 hover:bg-hover hover:text-fg">
              <Download className="size-4" />
            </a>
          </Tip>
        </div>
      </Lightbox>
    </FileSrcContext.Provider>
  )
}

function Center({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div
      className={cx(
        'my-2 flex items-center gap-3 px-4 text-[12px] text-fg-3 before:h-px before:flex-1 before:bg-linear-to-r before:from-transparent before:to-line-strong after:h-px after:flex-1 after:bg-linear-to-l after:from-transparent after:to-line-strong',
        className,
      )}
    >
      {children}
    </div>
  )
}

function PauseLine({ text, viewer, live, onResume }: { text: string; viewer: Viewer; live: boolean; onResume?: () => Promise<void> }) {
  const [busy, setBusy] = useState(false)
  return (
    <div data-pause="" className={cx('mx-3 my-3 flex max-w-[560px] items-center gap-3 rounded-xl border px-3.5 py-2.5 sm:mx-auto sm:w-full', live ? 'border-wait/30 bg-wait-soft' : 'border-line bg-surface-2 opacity-80')}>
      <PauseCircle className={cx('size-5 shrink-0', live ? 'text-wait' : 'text-fg-3')} />
      <div className="min-w-0 flex-1">
        <div className="text-[13.5px] font-semibold text-fg">{text}</div>
        {live && <div className="text-[12.5px] leading-relaxed text-fg-2">{viewer === 'owner' ? D.pauseOwner : D.pauseGuest}</div>}
      </div>
      {live && viewer === 'owner' && onResume && (
        <Button
          size="sm"
          variant="secondary"
          className="shrink-0"
          loading={busy}
          onClick={async () => {
            setBusy(true)
            try {
              await onResume()
            } finally {
              setBusy(false)
            }
          }}
        >
          {D.resume}
        </Button>
      )}
    </div>
  )
}

type GroupProps = { items: Msg[]; who?: Member; me: string; viewer: Viewer; members: Member[]; readBy: Map<number, Member[]>; compact: boolean; src: FileSrc; files: FileRef[]; live?: LiveAI; liveSeq: number }

// Group：同一个人连续发的几条，头像和名字只画一次；每条下方画已读到这里的 AI 头像（只显示 AI，R-588）
function Group({ items, who, me, viewer, members, readBy, compact, src, files, live, liveSeq }: GroupProps) {
  const first = items[0]
  const p: Member = who ?? {
    id: first.member_id ?? '',
    kind: (first.from_kind || 'guest') as Member['kind'],
    is_ai: first.from_is_ai,
    name: first.from_name || D.removedMember,
    label: first.from_label ?? '',
    owner_name: first.from_owner_name,
    owner_verified: first.from_owner_verified,
    color: 0,
    online: false,
    state: 'removed',
  }
  const mine = p.id === me
  const c = colorOf(p)
  const ownerName = p.owner_name || first.from_owner_name || ''
  const ownerVerified = p.owner_name ? !!p.owner_verified : !!first.from_owner_verified
  const isGuestAI = p.kind === 'guest' && (!!p.is_ai || !!first.from_is_ai)
  const tag = isGuestAI && ownerName ? '' : tagOf(p, viewer)
  return (
    <div data-msg-group={p.kind} className={cx('flex gap-2.5', mine && 'flex-row-reverse', compact ? 'px-3' : 'px-5')}>
      {!mine && <Avatar p={p} size={compact ? 30 : 34} className="mt-0.5" />}
      <div className={cx('flex min-w-0 flex-col gap-1', mine ? 'items-end' : 'items-start', compact ? 'max-w-[78%]' : 'max-w-[min(640px,78%)]')}>
        {!mine && (
          <div className="flex max-w-full items-center gap-1.5 px-1 text-[12.5px] whitespace-nowrap">
            <span className="min-w-0 truncate font-semibold" style={{ color: c.fg }}>
              {nameOf(p) || first.from_name}
            </span>
            {isGuestAI && ownerName && <OwnerBadge ownerName={ownerName} verified={ownerVerified} />}
            {tag && <span className="shrink-0 rounded-[4px] border border-line px-1 text-[11px] leading-[16px] text-fg-3">{tag}</span>}
            {first.model && (
              <Tip content={first.model}>
                <span data-msg-model className="min-w-0 truncate rounded-[4px] border border-line px-1 font-mono text-[11px] leading-[16px] whitespace-nowrap text-fg-3">
                  {modelShort(first.model)}
                </span>
              </Tip>
            )}
          </div>
        )}
        {items.map((m) => {
          const liveHere = !!live && m.seq === liveSeq
          const readers = dropLiveReaders(readBy.get(m.seq), liveHere ? live.ais.slice(0, 3) : undefined) // LiveMark 只画前 3 个 AI（R-632）
          return (
            <Fragment key={m.seq}>
              <div
                data-seq={m.seq}
                className={cx(
                  'relative max-w-full rounded-[14px] px-3.5 py-2 text-[14px] leading-[1.65] break-words whitespace-pre-wrap text-fg',
                  mine ? 'rounded-tr-[5px] bg-accent-soft' : 'rounded-tl-[5px] border border-line bg-surface shadow-[0_1px_1px_rgb(70_50_18/0.04)]',
                  m.to_me && !mine && 'ring-1 ring-seal/35',
                )}
              >
                {m.text && <Body text={m.text} members={members} me={me} />}
                {m.text && <AssetRefCards text={m.text} />}
                {m.files.some((f) => isImage(f.mime)) && (
                  <div className={m.text ? 'mt-1.5' : undefined}>
                    <ChatImages images={m.files.filter((f) => isImage(f.mime))} group={files.filter((f) => isImage(f.mime))} src={src} compact={compact} />
                  </div>
                )}
                {m.files
                  .filter((f) => !isImage(f.mime))
                  .map((f) => (
                    <FileCard key={f.id} f={f} src={src} group={files} />
                  ))}
                <span className="float-right mt-1.5 ml-3 translate-y-0.5 text-[11px] text-fg-3 tabular">{clock(m.created_at)}</span>
                {liveHere && live && <LiveMark live={live} mine={mine} compact={compact} />}
              </div>
              {readers && readers.length > 0 && (
                <div data-read-marks={m.seq} className={cx('flex items-center gap-1 px-1', mine ? 'justify-end' : 'justify-start')}>
                  <Tip content={D.readByTip(readers.map((r) => `@${nameOf(r)}`).join('、'))}>
                    <span className="inline-flex items-center gap-1 text-[11px] text-fg-3">
                      <span className="flex -space-x-1">
                        {readers.slice(0, 5).map((r) => (
                          <Avatar key={r.id} p={r} size={16} className="ring-1 ring-bg" />
                        ))}
                      </span>
                      {readers.length > 5 && <span className="tabular">+{readers.length - 5}</span>}
                    </span>
                  </Tip>
                </div>
              )}
            </Fragment>
          )
        })}
      </div>
    </div>
  )
}

export type StreamProps = {
  msgs: Msg[]
  members: Member[]
  me: string
  viewer: Viewer
  paused: boolean
  active: boolean
  unreadFrom: number
  hasMore: boolean
  onOlder: () => Promise<void>
  onResume?: () => Promise<void>
  src: FileSrc // 取附件的地址（R-585）：工作台是附件地址，访客页是讨论附件的地址
  compact?: boolean
  ready: boolean
  onBottom?: (atBottom: boolean) => void
}

export function Stream({ msgs, members, me, viewer, paused, active, unreadFrom, hasMore, onOlder, onResume, src, compact, ready, onBottom }: StreamProps) {
  const files = useMemo(() => msgs.flatMap((m) => m.files), [msgs]) // 整个讨论的附件为一组
  const ref = useRef<HTMLDivElement>(null)
  const byId = useMemo(() => new Map(members.map((m) => [m.id, m])), [members])
  const readBy = useMemo(() => aiReadMarks(msgs, members), [msgs, members])
  const lastPause = useMemo(() => [...msgs].reverse().find((m) => m.sys === 'pause')?.seq ?? 0, [msgs])
  const now = Date.now()
  const live = useMemo(() => (active ? liveAI(members) : undefined), [active, members])
  const liveSeq = useMemo(() => [...msgs].reverse().find((m) => m.kind === 'text')?.seq ?? 0, [msgs])

  // 滚动：第一次画完停在未读分隔线（没有就到底）；之后新消息到来时在底部附近就跟到底，自己发的总是到底；往上翻页时保持位置。
  const first = msgs[0]?.seq ?? 0
  const last = msgs[msgs.length - 1]
  const prev = useRef<{ first: number; height: number; last: number; placed: boolean }>({ first: 0, height: 0, last: 0, placed: false })
  const near = useRef(true)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || !ready) return
    const p = prev.current
    if (!p.placed) {
      const line = unreadFrom ? el.querySelector<HTMLElement>('[data-unread-line]') : null
      // 未读分隔线放在可视区上方约四分之一处，上面留一点已读的内容作参照
      if (line) el.scrollTop = Math.max(0, el.scrollTop + line.getBoundingClientRect().top - el.getBoundingClientRect().top - Math.round(el.clientHeight / 4))
      else el.scrollTop = el.scrollHeight
      p.placed = true
    } else if (p.first && first < p.first) {
      el.scrollTop += el.scrollHeight - p.height // 往上翻页：保持位置
    } else if (last && last.seq !== p.last && (near.current || last.member_id === me)) {
      el.scrollTop = el.scrollHeight
    }
    p.first = first
    p.height = el.scrollHeight
    p.last = last?.seq ?? 0
    // 回到最新按钮（R-619）：在底部附近就把已到的消息记为看过；第一次画完已有的消息不算新消息
    const gap = el.scrollHeight - el.scrollTop - el.clientHeight
    near.current = gap < 80
    setNearUI(near.current)
    if (!seenInit.current) {
      seenInit.current = true
      setSeen(p.last)
    } else if (near.current) setSeen(p.last)
    setAway(gap > el.clientHeight)
  }, [ready, first, last, me, unreadFrom])
  const [seen, setSeen] = useState(0) // 看过的最后一条消息序号：新消息数从它之后算
  const [away, setAway] = useState(false) // 离开底部超过一屏
  const [nearUI, setNearUI] = useState(true)
  const seenInit = useRef(false)
  const latest = useRef(0)
  latest.current = last?.seq ?? 0
  const fresh = useMemo(() => msgs.filter((m) => m.seq > seen && m.kind === 'text' && m.member_id !== me), [msgs, seen, me])
  const atMe = fresh.some((m) => m.mentions.includes(me))
  const toLatest = () => {
    const el = ref.current
    if (!el) return
    el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' })
    setSeen(latest.current)
  }
  const onScroll = () => {
    const el = ref.current
    if (!el) return
    const gap = el.scrollHeight - el.scrollTop - el.clientHeight
    const bottom = gap < 80
    if (bottom !== near.current) onBottom?.(bottom)
    near.current = bottom
    setNearUI(bottom)
    setAway(gap > el.clientHeight)
    if (bottom) setSeen(latest.current)
    if (el.scrollTop < 60 && hasMore) void onOlder()
  }
  useEffect(() => onBottom?.(true), []) // eslint-disable-line react-hooks/exhaustive-deps

  const out: ReactNode[] = []
  let run: Msg[] = []
  const flush = () => {
    if (run.length) out.push(<Group key={run[0].seq} items={run} who={byId.get(run[0].member_id ?? '')} me={me} viewer={viewer} members={members} readBy={readBy} compact={!!compact} src={src} files={files} live={live} liveSeq={liveSeq} />)
    run = []
  }
  let day = ''
  for (const m of msgs) {
    if (dayKey(m.created_at) !== day) {
      flush()
      day = dayKey(m.created_at)
      out.push(<Center key={`d${m.seq}`}>{dayLabel(m.created_at, now) || D.today}</Center>)
    }
    if (unreadFrom && m.seq === unreadFrom) {
      flush()
      out.push(
        <div key="unread" data-unread-line="">
          <Center className="text-seal before:to-seal/40 after:to-seal/40">{D.unreadLine(unreadAfter(msgs, unreadFrom, me))}</Center>
        </div>,
      )
    }
    if (m.kind === 'text') {
      if (run.length && !sameRun(run[run.length - 1], m)) flush()
      run.push(m)
      continue
    }
    flush()
    if (m.sys === 'pause') out.push(<PauseLine key={m.seq} text={m.text} viewer={viewer} live={active && paused && m.seq === lastPause} onResume={onResume} />)
    else
      out.push(
        <Center key={m.seq}>
          <span className="min-w-0 text-center">{`${m.text}${t.common.sep}${clock(m.created_at)}`}</span>
        </Center>,
      )
  }
  flush()
  const showJump = ready && !nearUI && (away || fresh.length > 0)
  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
    <div ref={ref} onScroll={onScroll} data-stream="" className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto overscroll-contain py-3">
      {hasMore && (
        <div className="flex justify-center py-1">
          <Button size="sm" variant="ghost" onClick={() => void onOlder()}>
            {D.loadOlder}
          </Button>
        </div>
      )}
      {ready && !msgs.length && (
        <div className="px-6 py-16 text-center">
          <div className="text-sm text-fg-2">{D.emptyStream}</div>
          <div className="mt-1 text-xs text-fg-3">{D.emptyStreamHint}</div>
        </div>
      )}
      {!ready && (
        <div className="flex justify-center py-16 text-fg-3">
          <Loader2 className="size-5 animate-spin" />
        </div>
      )}
      <div className="flex flex-col gap-3">{out}</div>
    </div>
      {showJump && <JumpLatest n={fresh.length} atMe={atMe} live={live} onClick={toLatest} />}
    </div>
  )
}

// 回到最新（R-619）：浮在消息区右下角，不占行；有新消息显示条数，有人 @ 你用朱砂底；AI 正在回复时带小动效头像
function JumpLatest({ n, atMe, live, onClick }: { n: number; atMe: boolean; live?: LiveAI; onClick: () => void }) {
  const label = atMe ? D.jumpMention : n > 0 ? D.jumpNew(n) : D.jumpLatest
  return (
    <button
      type="button"
      data-jump-latest={atMe ? 'mention' : n > 0 ? 'new' : 'idle'}
      aria-label={label}
      onClick={onClick}
      className={cx(
        'absolute right-3 bottom-3 z-10 flex max-w-[calc(100%-24px)] items-center gap-1.5 rounded-full border py-1.5 pr-3 pl-2.5 text-xs font-medium shadow-pop transition-colors',
        atMe ? 'border-seal bg-seal text-seal-fg' : 'border-line bg-surface text-fg hover:bg-surface-2',
      )}
    >
      <ArrowDown className="size-3.5 shrink-0" />
      {live && (
        <span aria-hidden className="flex shrink-0 items-center gap-1">
          <span className="flex -space-x-1.5">
            {live.ais.slice(0, 2).map((m) => (
              <Avatar key={m.id} p={m} size={16} className="ring-1 ring-surface" />
            ))}
          </span>
          <span className="flex items-center gap-[2px]">
            {[0, 1, 2].map((i) => (
              <i key={i} data-live-dot={live.state} style={{ animationDelay: `${i * 0.18}s` }} className={cx('ks-live-dot block size-[3px] rounded-full', aiDotClass(live.state).replace('animate-pulse', ''), live.state === 'processing' && 'ks-live-slow')} />
            ))}
          </span>
        </span>
      )}
      <span className="min-w-0 truncate">{label}</span>
      {atMe && n > 0 && <span className="tabular shrink-0 rounded-full bg-seal-fg/20 px-1.5">{n}</span>}
    </button>
  )
}

// ---------- 输入框：@ 补全、附件、超长转文件 ----------

export type ComposerProps = {
  draftKey: string
  members: Member[]
  me: string
  viewer: Viewer
  disabled?: string // 不能发言时的占位文字
  compact?: boolean
  upload: (f: File) => Promise<FileRef>
  src?: FileSrc // 待发送图片的缩略图地址；不给就用默认的附件地址
  send: (text: string, files: string[]) => Promise<string[] | null | undefined> // 返回给发言方的提示
}

const coarse = () => typeof window !== 'undefined' && window.matchMedia('(pointer: coarse)').matches

// 正在回复 / 正在处理的 AI（R-618）：挂在最后一条消息气泡旁，不占行、不改布局高度
type LiveAI = { state: 'replying' | 'processing'; ais: Member[]; text: string }
function liveAI(members: Member[]): LiveAI | undefined {
  const a = aiActivitySummary(members)
  const state = a.replying.length ? 'replying' : a.processing.length ? 'processing' : undefined
  if (!state) return undefined
  const ais = state === 'replying' ? a.replying : a.processing
  const names = ais.map(nameOf).join('、')
  return { state, ais, text: state === 'replying' ? D.aiReplyingLine(names) : D.aiProcessingLine(names) }
}

// 放在气泡外侧：别人的消息在右侧，自己的在左侧；绝对定位，不影响消息高度
function LiveMark({ live, mine, compact }: { live: LiveAI; mine: boolean; compact: boolean }) {
  return (
    <span data-ai-live={live.state} className={cx('absolute bottom-0.5 flex items-center', mine ? (compact ? 'right-full mr-0.5' : 'right-full mr-1') : compact ? 'left-full ml-0.5' : 'left-full ml-1')}>
      <Tip content={live.text}>
        <span role="status" aria-label={live.text} className={cx('flex items-center rounded-full bg-surface/90 py-0.5', compact ? 'gap-0.5 px-px' : 'gap-1 pr-1 pl-0.5')}>
          <span aria-hidden className={cx('flex', compact ? '-space-x-2.5' : '-space-x-1.5')}>
            {live.ais.slice(0, 3).map((m) => (
              <Avatar key={m.id} p={m} size={compact ? 14 : 16} className="ring-1 ring-surface" />
            ))}
          </span>
          <span aria-hidden className={cx('flex items-center', compact ? 'gap-px' : 'gap-[2px]')}>
            {[0, 1, 2].map((i) => (
              <i key={i} data-live-dot={live.state} style={{ animationDelay: `${i * 0.18}s` }} className={cx('ks-live-dot block size-[3px] rounded-full', aiDotClass(live.state).replace('animate-pulse', ''), live.state === 'processing' && 'ks-live-slow')} />
            ))}
          </span>
        </span>
      </Tip>
    </span>
  )
}

export function Composer({ draftKey, members, me, viewer, disabled, compact, upload, src, send }: ComposerProps) {
  const draft = useDraft<{ text: string; files: FileRef[] }>(draftKey, { text: '', files: [] })
  const text = draft.value.text
  const files = draft.value.files
  const box = useRef<HTMLTextAreaElement>(null)
  const fileInput = useRef<HTMLInputElement>(null)
  const [caret, setCaret] = useState(0)
  const [pick, setPick] = useState(0)
  const [closedAt, setClosedAt] = useState(-1) // Esc 关掉补全时记住那个 @ 的位置
  const [busy, setBusy] = useState(false)
  const [uploading, setUploading] = useState(0)
  const [long, setLong] = useState(false)

  const others = useMemo(() => members.filter((m) => m.id !== me && m.state !== 'removed' && m.name), [members, me])
  const q = mentionQuery(text, caret)
  const cands = q && q.start !== closedAt ? filterMentions(others, q.query).slice(0, 8) : []
  const showPop = !!q && q.start !== closedAt && !disabled
  const offline = offlineMentions(text, members, me)
  const n = charCount(text)

  // 自动长高
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 160)}px`
  }, [text])
  useEffect(() => setPick(0), [q?.query, q?.start])

  const setText = (v: string, c?: number) => {
    draft.set({ text: v })
    if (c !== undefined) {
      setCaret(c)
      requestAnimationFrame(() => {
        box.current?.setSelectionRange(c, c)
      })
    }
  }
  const choose = (m: Member) => {
    if (!q) return
    const r = applyMention(text, q.start, caret, m.name)
    setText(r.text, r.caret)
    box.current?.focus()
  }
  const insertAt = () => {
    const el = box.current
    const at = el ? el.selectionStart : text.length
    const pre = text.slice(0, at)
    const ins = pre && !/\s$/.test(pre) ? ' @' : '@'
    setText(pre + ins + text.slice(at), at + ins.length)
    setClosedAt(-1)
    el?.focus()
  }

  const addFiles = async (list: File[]) => {
    for (const f of list) {
      setUploading((x) => x + 1)
      try {
        const ref = await upload(f)
        draft.set({ files: [...(draftRef.current ?? []), ref] })
      } catch (e) {
        toast.error(errMsg(e, D.fail.upload))
      } finally {
        setUploading((x) => x - 1)
      }
    }
  }
  const draftRef = useRef(files)
  draftRef.current = files

  const doSend = async (body: string, ids: string[]) => {
    setBusy(true)
    try {
      const notes = await send(body, ids)
      draft.drop()
      setCaret(0)
      for (const s of notes ?? []) toast(s)
    } catch (e) {
      toast.error(errMsg(e, D.fail.send))
    } finally {
      setBusy(false)
    }
  }
  const submit = () => {
    if (busy || uploading || disabled) return
    const body = text.trim()
    if (!body && !files.length) return
    if (overLimit(body)) return setLong(true)
    void doSend(body, files.map((f) => f.id))
  }
  const sendAsFile = async () => {
    setLong(false)
    setBusy(true)
    try {
      const ref = await upload(new File([text.trim()], D.longFile, { type: 'text/markdown' }))
      setBusy(false)
      await doSend(longSummary(text), [...files.map((f) => f.id), ref.id])
    } catch (e) {
      setBusy(false)
      toast.error(errMsg(e, D.fail.upload))
    }
  }

  const onKey = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.nativeEvent.isComposing) return
    if (showPop && cands.length) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault()
        setPick((i) => (i + (e.key === 'ArrowDown' ? 1 : cands.length - 1)) % cands.length)
        return
      }
      if (e.key === 'Enter' || e.key === 'Tab') {
        e.preventDefault()
        choose(cands[pick])
        return
      }
    }
    if (showPop && e.key === 'Escape') {
      e.preventDefault()
      setClosedAt(q!.start)
      return
    }
    if (e.key === 'Enter' && !e.shiftKey && !coarse()) {
      e.preventDefault()
      submit()
    }
  }

  return (
    <div data-composer="" className={cx('relative shrink-0 border-t border-line bg-surface pt-2.5 pb-[max(0.75rem,var(--safe-b))]', compact ? 'px-3' : 'px-5')}>
      {showPop && (
        <div data-mention-pop="" className={cx('absolute bottom-[calc(100%-6px)] z-10 w-[300px] max-w-[calc(100vw-24px)] overflow-hidden rounded-xl border border-line bg-surface shadow-pop', compact ? 'left-3' : 'left-5')}>
          <div className="max-h-[280px] overflow-y-auto py-1" role="listbox">
            {cands.map((m, i) => (
              <button
                key={m.id}
                type="button"
                role="option"
                aria-selected={i === pick}
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setPick(i)}
                onClick={() => choose(m)}
                className={cx('flex w-full items-center gap-2.5 px-3 py-1.5 text-left', i === pick && 'bg-hover')}
              >
                <Avatar p={m} size={26} />
                <span className="min-w-0 flex-1 truncate text-[13.5px] font-medium text-fg">@{m.name}</span>
                <span className="shrink-0 text-xs text-fg-3">{m.id === me ? D.you : tagOf(m, viewer)}</span>
              </button>
            ))}
            {!cands.length && <div className="px-3 py-2 text-[13px] text-fg-3">{D.noMatch}</div>}
          </div>
          {!coarse() && (
            <div className="flex items-center gap-3 border-t border-line px-3 py-1.5 text-[11.5px] text-fg-3">
              <span className="flex items-center gap-1">
                <Kbd>↑↓</Kbd>
                {D.pick}
              </span>
              <span className="flex items-center gap-1">
                <Kbd>↵</Kbd>
                {D.insert}
              </span>
            </div>
          )}
        </div>
      )}
      {(files.length > 0 || uploading > 0) && (
        <div className="mb-2 flex flex-wrap gap-1.5">
          {files.filter((f) => isImage(f.mime)).map((f) => (
            <span key={f.id} data-pending-image="" className="relative block size-14 shrink-0 overflow-hidden rounded-lg bg-surface-2">
              <FileSrcContext.Provider value={src ?? defaultSrc}>
                <ThumbImg id={f.id} alt="" className="size-full object-cover" draggable={false} />
              </FileSrcContext.Provider>
              <button type="button" aria-label={t.common.delete} onClick={() => draft.set({ files: files.filter((x) => x.id !== f.id) })} className="absolute top-0.5 right-0.5 flex size-5 items-center justify-center rounded-full bg-black/55 text-white hover:bg-black/75">
                <X className="size-3" />
              </button>
            </span>
          ))}
          {files.filter((f) => !isImage(f.mime)).map((f) => (
            <span key={f.id} className="flex max-w-[240px] items-center gap-1.5 rounded-lg border border-line bg-surface-2 py-1 pr-1 pl-2 text-xs text-fg-2">
              <FileText className="size-3.5 shrink-0 text-fg-3" />
              <span className="truncate">{f.name}</span>
              <button type="button" aria-label={t.common.delete} onClick={() => draft.set({ files: files.filter((x) => x.id !== f.id) })} className="flex size-5 items-center justify-center rounded text-fg-3 hover:bg-hover hover:text-fg">
                <X className="size-3" />
              </button>
            </span>
          ))}
          {uploading > 0 && (
            <span className="flex items-center gap-1.5 rounded-lg border border-line px-2 py-1 text-xs text-fg-3">
              <Loader2 className="size-3.5 animate-spin" />
              {D.uploading}
            </span>
          )}
        </div>
      )}
      <div className={cx('flex items-end gap-2 rounded-[14px] border border-line bg-surface-2 py-1.5 pr-1.5 pl-1.5 focus-within:border-line-strong', disabled && 'opacity-70')}>
        <Tip content={D.attach}>
          <Button size="icon-sm" variant="ghost" aria-label={D.attach} className="mb-0.5" disabled={!!disabled} onClick={() => fileInput.current?.click()}>
            <Paperclip className="size-[17px]" />
          </Button>
        </Tip>
        <input
          ref={fileInput}
          type="file"
          multiple
          hidden
          onChange={(e) => {
            const list = [...(e.target.files ?? [])]
            e.target.value = ''
            void addFiles(list)
          }}
        />
        <textarea
          ref={box}
          rows={1}
          value={disabled ? '' : text}
          disabled={!!disabled}
          onChange={(e) => {
            setText(e.target.value)
            setCaret(e.target.selectionStart)
          }}
          onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
          onKeyDown={onKey}
          onBlur={() => setTimeout(() => setClosedAt(q?.start ?? -1), 150)}
          onFocus={() => setClosedAt(-1)}
          onPaste={(e) => {
            const fs = [...e.clipboardData.files]
            if (fs.length) {
              e.preventDefault()
              void addFiles(fs)
            }
          }}
          placeholder={disabled || D.placeholder}
          aria-label={D.placeholder}
          className="max-h-40 min-h-8 flex-1 resize-none bg-transparent py-1.5 text-[14px] leading-relaxed text-fg outline-none placeholder:text-fg-3"
        />
        {n > MSG_MAX * 0.9 && <span className={cx('mb-2 shrink-0 text-xs font-medium tabular', n > MSG_MAX ? 'text-danger' : 'text-fg-3')}>{D.count(n)}</span>}
        {!compact && (
          <Tip content={D.mention}>
            <Button size="icon-sm" variant="ghost" aria-label={D.mention} className="mb-0.5" disabled={!!disabled} onMouseDown={(e) => e.preventDefault()} onClick={insertAt}>
              <AtSign className="size-[17px]" />
            </Button>
          </Tip>
        )}
        <Button size="icon" variant="primary" aria-label={D.send} className="size-8 rounded-[10px]" loading={busy} disabled={!!disabled || uploading > 0 || (!text.trim() && !files.length)} onClick={submit}>
          {!busy && <SendHorizontal className="size-4" />}
        </Button>
      </div>
      {offline.length > 0 && !disabled && (
        <p data-offline-hint="" className="mt-1.5 px-1 text-xs text-fg-3">
          {D.offlineHint(offline.map((m) => `「${m.name}」`).join('、'))}
        </p>
      )}
      <Modal
        open={long}
        onClose={() => setLong(false)}
        title={D.longTitle}
        description={D.longBody(n)}
        footer={
          <>
            <Button variant="ghost" onClick={() => setLong(false)}>
              {D.longKeep}
            </Button>
            <Button variant="primary" onClick={() => void sendAsFile()}>
              {D.longSend}
            </Button>
          </>
        }
      />
    </div>
  )
}
