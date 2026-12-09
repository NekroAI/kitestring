import { useEffect, useMemo, useRef, useState } from 'react'
import { BellOff, ChevronDown, ChevronLeft, ChevronRight, Send } from 'lucide-react'
import type { Schemas, Session } from '../api/client'
import { useSessions, type Asset } from '../api/queries'
import { t } from '../i18n'
import { canReview, isAssetSessionLive, recipientOf, reviewKey, type AssetStatus, type Recipient } from '../lib/assets'
import { cx, relTime, useNow } from '../lib/util'
import { Thumbs, uploadFile, type FileRef } from '../ui/attach'
import { Button } from '../ui/base'
import { StatusDot, displayState } from '../ui/marks'
import { Menu, type MenuItem } from '../ui/overlay'
import { Linkify } from '../ui/refmark'
import { toast } from 'sonner'
import type { Frame } from '../lib/anim'
import { FrameChip, useFrameSink, type FrameMark } from './animBar'
import { useActions } from './actions'
import { assignSort, sessionItems } from './assign'
import { KeyCaps } from './command'
import { DraftHint, useDraft } from './draft'
import { sessionTitle } from './SessionCard'
import { done, PendingBar, schedule, usePending, Verdict } from './verdict'

// 资源库的审核（R-351 第 4 步，D-1714；R-700 放开 wip 与返工送达对象选择）：
// 素材抽屉底部的判断栏（通过 / 返工 / 标为待审，3 秒撤销期后生效）、审核记录、审片模式的顶栏。
// 默认意见送给同项目在线活跃的提交会话，离线时回退到同项目在线主调度；也可通过现有会话选择器切换目标会话或选「仅记意见」。
// 无在线会话或选择仅记意见时，返工可顺手勾选「记为需求草稿」。
// 草稿（docs/principles.md 第 9 条）按素材存：asset:A-x，翻到下一个、关抽屉后回来还在，提交成功才清。

type Review = Schemas['AssetReview']
type Author = { kind: string; ref?: string; name?: string }

export type TargetSelection = { mode: 'auto' } | { mode: 'session'; key: string } | { mode: 'none' }

export function resolveReviewTarget({
  projectId,
  sessions,
  value,
  defaultRecipient,
  batchTargets,
}: {
  projectId?: string | null
  sessions: Session[]
  value: TargetSelection
  defaultRecipient?: Recipient
  batchTargets?: { count: number; single?: Session }
}) {
  const live = assignSort(
    sessions.filter((s) => isAssetSessionLive(s) && (!projectId || (s.project_id ?? '') === projectId)),
    projectId,
  )
  if (value.mode === 'none') {
    return { live, noDelivery: true, activeKey: '', mode: 'none' as const, session: undefined as Session | undefined }
  }
  if (value.mode === 'session') {
    const picked = live.find((s) => s.key === value.key)
    if (picked) {
      return { live, noDelivery: false, activeKey: picked.key, mode: 'session' as const, session: picked }
    }
  }
  if (batchTargets) {
    if (batchTargets.count === 0) return { live, noDelivery: true, activeKey: '', mode: 'none' as const, session: undefined }
    if (batchTargets.count === 1 && batchTargets.single) {
      return { live, noDelivery: false, activeKey: batchTargets.single.key, mode: 'single' as const, session: batchTargets.single }
    }
    return { live, noDelivery: false, activeKey: '', mode: 'multi' as const, session: undefined }
  }
  if (defaultRecipient && defaultRecipient.kind !== 'none') {
    const s = live.find((x) => x.key === defaultRecipient.key)
    return { live, noDelivery: false, activeKey: defaultRecipient.key, mode: defaultRecipient.kind, session: s }
  }
  return { live, noDelivery: true, activeKey: '', mode: 'none' as const, session: undefined }
}

// ReviewTargetPicker：复用现有会话选择器（assignSort + sessionItems + Menu），在底部审核栏与批量返工弹窗里紧凑切换送达对象。
export function ReviewTargetPicker({
  projectId,
  sessions,
  value,
  onChange,
  defaultRecipient,
  batchTargets,
  className,
}: {
  projectId?: string | null
  sessions: Session[]
  value: TargetSelection
  onChange: (next: TargetSelection) => void
  defaultRecipient?: Recipient
  batchTargets?: { count: number; single?: Session }
  className?: string
}) {
  const R = t.asset.review
  const resolved = useMemo(
    () => resolveReviewTarget({ projectId, sessions, value, defaultRecipient, batchTargets }),
    [projectId, sessions, value, defaultRecipient, batchTargets],
  )

  const label = (() => {
    if (resolved.noDelivery) return R.noTargetShort
    if (resolved.mode === 'multi') return R.autoRouteCount(batchTargets?.count ?? 0)
    if (resolved.mode === 'pm') return R.sendToPM(resolved.session ? sessionTitle(resolved.session) : defaultRecipient?.kind === 'pm' ? defaultRecipient.name : '')
    const name = resolved.session ? sessionTitle(resolved.session) : defaultRecipient?.kind === 'submitter' ? defaultRecipient.name : ''
    return name ? R.sendTo(name) : R.sendToSession
  })()

  const tip = (() => {
    if (value.mode === 'none') return R.noNotifyHint
    if (resolved.noDelivery) return R.noTargetTip
    if (resolved.mode === 'pm') return R.sendToPMTip
    if (resolved.mode === 'multi') return R.autoRouteHint
    return label
  })()

  const items: MenuItem[] = []
  if (batchTargets && batchTargets.count > 1) {
    items.push({
      label: R.autoRoute,
      hint: R.autoRouteHint,
      checked: value.mode === 'auto',
      onSelect: () => onChange({ mode: 'auto' }),
    })
    items.push({ type: 'separator' })
  }
  if (resolved.live.length > 0) {
    items.push(
      ...sessionItems(resolved.live, projectId, (s) => onChange({ mode: 'session', key: s.key }), {
        doing: true,
        checked: (s) => resolved.activeKey === s.key,
      }),
    )
  } else {
    items.push({ type: 'label', label: R.noLiveSession })
  }
  items.push({ type: 'separator' })
  items.push({
    icon: <BellOff className="size-4" />,
    label: R.noNotify,
    hint: R.noNotifyHint,
    checked: resolved.noDelivery,
    onSelect: () => onChange({ mode: 'none' }),
  })

  return (
    <Menu
      align="start"
      width="w-80"
      trigger={
        <button
          type="button"
          title={tip}
          aria-label={R.pickTarget}
          data-review-target=""
          className={cx(
            'inline-flex h-7 max-w-[14rem] min-w-0 items-center gap-1.5 rounded-lg border border-transparent px-1.5 text-xs text-fg-2 transition hover:border-line hover:bg-hover hover:text-fg',
            resolved.noDelivery && 'text-fg-3',
            className,
          )}
        >
          {resolved.noDelivery ? (
            <BellOff className="size-3.5 shrink-0 text-fg-3" />
          ) : resolved.session ? (
            <StatusDot state={displayState(resolved.session)} />
          ) : (
            <Send className="size-3 shrink-0 text-accent" />
          )}
          <span className="truncate">{label}</span>
          <ChevronDown className="size-3 shrink-0 text-fg-3" />
        </button>
      }
      items={items}
    />
  )
}

// authorName：审核记录的作者（D-1782）——你 / 会话名 / 访客「名字」；访客给 R-365 资源库分享预留。
export function authorName(a?: Author) {
  const by = t.asset.review.by
  if (!a?.kind || a.kind === 'user') return by.user
  if (a.kind === 'guest') return by.guest(a.name || a.ref || '')
  return by.session(a.name ?? '')
}

// ReviewBar：抽屉底部的判断栏。制作中可直接通过、返工或标为待审；已通过可改判返工，已返工可改判通过。
export function ReviewBar({ a, shown, keys, barRef }: { a: Asset; shown: number; keys?: boolean; barRef?: React.RefObject<HTMLDivElement | null> }) {
  const { reviewAsset } = useActions()
  const sessions = useSessions()
  const allSessions = sessions.data?.sessions ?? []
  const k = reviewKey(a.code)
  const pend = usePending(k)
  const dr = useDraft<{ text: string; files: FileRef[]; frame?: Frame | null }>(`asset:${a.code}`, {
    text: '',
    files: [],
    frame: null,
  })
  const { text, files } = dr.value
  const frame = dr.value.frame ?? null
  const box = useRef<HTMLTextAreaElement>(null)
  const status = a.status as AssetStatus
  const R = t.asset.review

  const [target, setTarget] = useState<TargetSelection>({ mode: 'auto' })
  const [createReq, setCreateReq] = useState(false)
  useEffect(() => {
    setTarget({ mode: 'auto' })
    setCreateReq(false)
  }, [a.code])

  const def = useMemo(() => recipientOf(a.submitter, allSessions, a.project_id), [a.submitter, allSessions, a.project_id])
  const resolved = useMemo(
    () => resolveReviewTarget({ projectId: a.project_id, sessions: allSessions, value: target, defaultRecipient: def }),
    [a.project_id, allSessions, target, def],
  )

  const run = (verdict: 'approved' | 'rework' | 'pending') => {
    if (pend || !canReview(status, verdict)) return
    const isPending = verdict === 'pending'
    const noNotify = !isPending && resolved.noDelivery
    const targetSession = !isPending && !noNotify && target.mode === 'session' && resolved.activeKey ? resolved.activeKey : undefined
    const withReq = verdict === 'rework' && resolved.noDelivery && createReq
    const body = {
      verdict,
      comment: isPending ? undefined : text.trim() || undefined,
      files: isPending ? undefined : files.length ? files.map((f) => f.id) : undefined,
      version: a.version,
      from: status,
      frame: isPending ? undefined : frame ?? undefined,
      target_session: targetSession,
      no_notify: noNotify || undefined,
      create_requirement: withReq || undefined,
    }
    schedule(k, {
      act: verdict === 'approved' ? 'pass' : verdict === 'rework' ? 'back' : 'move',
      label: isPending ? R.markPending : undefined,
      scene: 'asset',
      subject: a.code,
      to: verdict,
      beacon: {
        method: 'POST',
        url: `/api/assets/${encodeURIComponent(a.code)}/review`,
        body,
      },
      commit: () =>
        done(
          reviewAsset(a.code, body).then((res) => {
            if (res?.requirement_code) toast.success(R.reqCreated(res.requirement_code))
            return res
          }),
          isPending ? undefined : dr.drop,
        ),
    })
  }
  const pass = () => run('approved')
  const back = () => {
    if (pend || !canReview(status, 'rework')) return
    if (!text.trim() && !files.length) return box.current?.focus()
    run('rework')
  }
  const markPending = () => run('pending')

  // 审片模式：P 通过、R 返工（没写意见时先聚焦意见框）；输入时、看图时不拦截
  const keyRef = useRef({ pass, back })
  keyRef.current = { pass, back }
  useEffect(() => {
    if (!keys) return
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.repeat || e.isComposing) return
      const el = e.target as HTMLElement
      if (el.closest?.('input, textarea, [contenteditable=true], [role=menu]')) return
      if ([...document.querySelectorAll('[data-ks-modal]')].some((m) => !barRef?.current || !m.contains(barRef.current))) return
      const key = e.key.toLowerCase()
      if (key === 'p') {
        e.preventDefault()
        keyRef.current.pass()
      } else if (key === 'r') {
        e.preventDefault()
        keyRef.current.back()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [keys, barRef])

  // 3D 查看里「标记此帧」（R-392）：帧记进草稿，当前画面上传后作为附图，光标落到意见框
  const latest = useRef(dr.value)
  latest.current = dr.value
  const formOpen = !(pend && pend.phase !== 'wait')
  useFrameSink(
    formOpen
      ? (m: FrameMark) => {
          dr.set({ frame: m.frame })
          box.current?.focus()
          uploadFile(new File([m.shot], `frame-${m.frame.anim}-${m.frame.t.toFixed(2)}.jpg`, { type: m.shot.type }))
            .then((f) => dr.set({ files: [...latest.current.files, f] }))
            .catch((e) => toast.error(e instanceof Error && e.message ? e.message : t.asset.anim.markFail))
        }
      : null,
  )

  const old = shown !== a.version ? R.latestOnly(t.asset.ver(a.version)) : ''
  return (
    <div className="shrink-0 border-t border-line px-5 pt-3 pb-4 max-pc:pb-[max(1rem,var(--safe-b))]" data-review-bar="">
      {pend && pend.phase !== 'wait' ? (
        <PendingBar k={k} />
      ) : (
        <Verdict
          pendingKey={k}
          scene="asset"
          stack
          noteRef={box}
          note={text}
          onNote={(v) => dr.set({ text: v })}
          files={files}
          onFiles={(v) => dr.set({ files: v })}
          draft={dr}
          placeholder={R.note}
          onPass={pass}
          onBack={canReview(status, 'rework') ? back : undefined}
          canPass={canReview(status, 'approved')}
          size="md"
          extraButtons={
            status === 'wip' ? (
              <Button size="md" variant="ghost" disabled={!!pend} onClick={markPending} data-mark-pending="">
                {R.markPending}
              </Button>
            ) : undefined
          }
          extra={
            <>
              {frame && (
                <div className="mb-1">
                  <FrameChip frame={frame} onRemove={() => dr.set({ frame: null })} />
                </div>
              )}
              <DraftHint h={dr}>
                <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                  <ReviewTargetPicker projectId={a.project_id} sessions={allSessions} value={target} onChange={setTarget} defaultRecipient={def} />
                  {resolved.noDelivery && canReview(status, 'rework') && (
                    <label
                      className="inline-flex cursor-pointer items-center gap-1 rounded-md px-1 py-0.5 text-xs text-fg-2 select-none transition hover:bg-hover hover:text-fg"
                      title={R.createReqTip}
                      data-create-req=""
                    >
                      <input type="checkbox" checked={createReq} onChange={(e) => setCreateReq(e.target.checked)} className="size-3.5 cursor-pointer rounded accent-accent" />
                      <span className="whitespace-nowrap">{R.createReq}</span>
                    </label>
                  )}
                  {old && (
                    <span className="shrink-0 text-[11px] text-wait" title={old}>
                      {R.latestShort(t.asset.ver(a.version))}
                    </span>
                  )}
                </div>
              </DraftHint>
            </>
          }
        />
      )}
    </div>
  )
}

// ReviewHistory：审核记录，新的在前。每条写谁、哪一版、通过还是返工、意见和附图，以及送到了哪里。
export function ReviewHistory({ reviews }: { reviews: Review[] }) {
  const now = useNow()
  const R = t.asset.review
  if (!reviews.length) return null
  return (
    <section className="mt-5" data-reviews="">
      <h3 className="mb-2 text-[13px] font-medium text-fg-3">{R.history}</h3>
      <ol className="space-y-2">
        {reviews.map((r) => {
          const verdict = t.asset.status[r.verdict]
          const guest = r.author?.kind === 'guest' // 访客的意见（R-365）：由你放入，写明经由的分享
          const head = guest
            ? r.verdict === 'note'
              ? R.noted(authorName(r.author))
              : R.reworkBy(authorName(r.author))
            : r.verdict === 'pending'
              ? R.markedPending(authorName(r.author))
              : R.did(authorName(r.author), verdict)
          const delivery = deliveryText(r)
          return (
            <li key={r.id} className="rounded-xl border border-line px-3 py-2.5 text-[13px]" data-review-author={r.author?.kind}>
              <div className="flex min-w-0 items-center gap-2">
                <span className={cx('size-1.5 shrink-0 rounded-full', r.verdict === 'approved' ? 'bg-run' : r.verdict === 'pending' ? 'bg-wait' : r.verdict === 'note' ? 'bg-fg-3' : 'bg-danger')} />
                <span className="min-w-0 flex-1 truncate text-fg">
                  {head} <b className="font-mono font-medium">{t.asset.ver(r.version)}</b>
                </span>
                <span className="shrink-0 text-xs text-fg-3">{relTime(r.created_at, now)}</span>
              </div>
              {guest && r.via && <div className="mt-0.5 truncate text-xs text-fg-3">{R.via(r.via)}</div>}
              {r.frame && <FrameChip frame={r.frame} className="mt-1.5" />}
              {r.comment && (
                <p className="mt-1.5 text-[13px] leading-relaxed whitespace-pre-wrap text-fg-2">
                  <Linkify text={r.comment} />
                </p>
              )}
              {r.addend && (
                <p className="mt-1.5 border-t border-dashed border-line pt-1.5 text-[13px] whitespace-pre-wrap text-fg-2">
                  <b className="mr-1 font-semibold">{R.addend}：</b>
                  <Linkify text={r.addend} />
                </p>
              )}
              {(r.files?.length ?? 0) > 0 && (
                <div className="mt-2">
                  <Thumbs files={r.files} size="sm" />
                </div>
              )}
              {delivery && <div className="mt-1.5 truncate text-xs text-fg-3">{delivery}</div>}
            </li>
          )
        })}
      </ol>
    </section>
  )
}

function deliveryText(r: Review): string {
  const R = t.asset.review
  if (r.verdict === 'pending') return ''
  if (r.sent_as === 'none') return R.notNotified
  if (!r.sent_to) return R.noTarget
  const name = r.sent_name || R.anySession
  const head = r.delivery === 'delivered' ? R.delivered(name) : r.delivery === 'closed' ? R.closed : R.waiting(name)
  return r.sent_as === 'pm' ? `${head}${t.common.sep}${R.viaPM}` : head
}

// ReviewNav：审片模式的顶栏——‹ › 切换、第几个、按键提示、退出。
export function ReviewNav({
  pos,
  total,
  prev,
  next,
  finished,
  onPrev,
  onNext,
  onExit,
}: {
  pos: number
  total: number
  prev: boolean
  next: boolean
  finished: boolean
  onPrev: () => void
  onNext: () => void
  onExit: () => void
}) {
  const R = t.asset.review
  const btn =
    'flex size-8 items-center justify-center rounded-lg text-fg-2 transition hover:bg-hover hover:text-fg active:scale-95 disabled:pointer-events-none disabled:opacity-30 pointer-coarse:size-10'
  return (
    <div className="flex shrink-0 items-center gap-1 border-b border-line bg-accent-soft/40 px-3 py-1.5" data-review-nav="">
      <button className={btn} disabled={!prev} aria-label={R.prev} onClick={onPrev}>
        <ChevronLeft className="size-[18px]" />
      </button>
      <button className={btn} disabled={!next} aria-label={R.next} onClick={onNext}>
        <ChevronRight className="size-[18px]" />
      </button>
      <span className="ml-1 text-xs font-medium whitespace-nowrap text-fg-2 tabular">{finished ? R.allDone : R.position(pos, total)}</span>
      <span className="ml-auto hidden items-center gap-3 text-[11px] text-fg-3 pc:flex">
        <span className="flex items-center gap-1">
          <KeyCaps keys={['←', '→']} />
          {R.keySwitch}
        </span>
        <span className="flex items-center gap-1">
          <KeyCaps keys={['P']} />
          {t.verdict.pass('asset')}
        </span>
        <span className="flex items-center gap-1">
          <KeyCaps keys={['R']} />
          {t.verdict.back('asset')}
        </span>
      </span>
      <button className="ml-3 h-7 shrink-0 rounded-lg px-2 text-xs font-medium text-fg-2 transition hover:bg-hover hover:text-fg max-pc:ml-auto" onClick={onExit}>
        {R.exit}
      </button>
    </div>
  )
}
