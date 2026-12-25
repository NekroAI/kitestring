import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { bareQuestion, titleOf } from '../lib/waiting'
import { useSearchParams } from 'react-router'
import { CheckCheck, ChevronLeft, ChevronRight, CircleCheck, OctagonAlert, PanelRight, RefreshCw, UserPlus, X } from 'lucide-react'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, unwrap, type Decision, type Session, type StallAlert } from '../api/client'
import { useAlerts, useAway, useDecisions, useMorning, usePlans, usePrefetchReqs, useRequirements, useSessions } from '../api/queries'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { Button, Skeleton, Tip } from '../ui/base'
import { NotInPage, Panel, PanelBack } from '../ui/overlay'
import { Pager } from '../ui/gesture'
import { RoleBadge } from '../ui/marks'
import { Md } from '../ui/markdown'
import { Linkify, RefChip } from '../ui/refmark'
import { askKindLabel, askTitle, buildAsks, decisionKind, offeredName, pendingKeyOf, roughDuration, type Ask } from './asks'
import { useActions } from './actions'
import { useCommand, useKsEvent } from './command'
import { DecisionComposer, OrphanCard } from './DecisionCard'
import { ProxyNote, OverrideBox } from './grant'
import { useWorkbench } from './inbox'
import { useGoBack, useOpenReq, useOpenSession } from './nav'
import { PeekScope, RefPeek, usePeek } from './peek'
import { AdviceTop } from './morning'
import { PlanBody } from './plans'
import { BackButton, DrawerSkeleton, ReqView } from './reqDrawer'
import { Callout, sessionTitle } from './SessionCard'
import { isStatusReq, StatusReqNote } from './statusReq'
import { isWorkingStyleReq, WorkingStyleReqNote } from './workingStyleReq'
import { isSecretReq, SecretRequestBody } from './secrets'
import { DiscussRequestBody, isDiscussReq } from './discuss/ask'
import { isScopeReq, ScopeRequestBody } from './discuss/scopeAsk'
import { findPendingToolPerm } from '../lib/toolPerm'
import { askQueue } from '../lib/askQueue'
import { useAdvance, usePendingMap } from './verdict'
import { GuestNoteBody } from './guestNote'
import { NoteBar } from './draftNote'
import { draftNoticeKind } from '../lib/waiton'
import { useScope } from './scope'
import { ProjectMark, ScopeJump } from './scopeJump'

// 审批抽屉（R-177）：所有要你下判断的事只在这里处理——需求验收、阶段验收、计划批准、批准类 / 选项类决策、
// Agent 的限时请求（R-169 推荐开 Dev 会话）、转交、会话在等你、推翻代答、访客留言（R-281）。同一个外壳（需求抽屉的版式：顶栏 → 中部滚动 → 底部固定的判断），
// 按类型换中部内容；底部统一是 R-161 的 Verdict，用词按 R-176 的场景。
// 从「要你处理」打开时按它的顺序排队：顶部 ‹ › 切换，← → / J K 同样切换；处理完显示「都处理完了」。
// 撤销期不挡用户的下一步（R-201），但系统替用户做的下一步要等撤销期结束（R-226，docs/principles.md 第 8 条）：点了通过 / 批准 / 回答，停在这一件盖着撤销遮罩，3 秒走完盖印后才滑到下一件；
// 撤回则不翻；撤销期内自己翻走会取消这次自动跳转，撤回挪到顶部浮动条（verdict.tsx 的 useAdvance）。

type Dir = 'next' | 'prev' | 'pass'


// useDecided：这件事已经下了判断（撤销期、盖印中或已提交）。
function useDecided(a: Ask | undefined) {
  const pend = usePendingMap()
  const k = pendingKeyOf(a)
  const e = k ? pend.get(k) : undefined
  return !!e && e.act !== 'move'
}

// useAskSource：按键找到这件事（已不在队列里的也能找到：刚处理完、从链接打开、推翻代答）。
function useAskSource() {
  const wb = useWorkbench()
  const decisions = useDecisions()
  const plans = usePlans()
  const sessions = useSessions()
  const alerts = useAlerts()
  const asks = useMemo(() => buildAsks(wb), [wb])
  const seen = useRef(new Map<string, Ask>())
  for (const a of asks) seen.current.set(a.key, a)
  const find = (key: string): Ask | undefined => {
    const live = asks.find((a) => a.key === key)
    if (live) return live
    const [p, ...rest] = key.split(':')
    const id = rest.join(':')
    const d = (decisions.data ?? []).find((x) => x.code === id)
    if (p === 'x' && d) return { key, kind: 'proxy', title: askTitle(d), at: d.proxy_at ?? d.answered_at ?? d.created_at, counted: false, code: d.code, d, projectId: d.project_id ?? '', projectName: d.project_name ?? '' }
    const old = seen.current.get(key)
    if (old) {
      // 用最新的数据刷新（决策、计划会变）
      if (old.d && d) return { ...old, d }
      const x = old.plan && (plans.data ?? []).find((v) => v.code === old.code)
      if (x) return { ...old, plan: x }
      return old
    }
    if ((p === 'd' || p === 'o') && d) return { key, kind: p === 'o' ? 'orphan' : decisionKind(d), title: askTitle(d), at: d.created_at, counted: true, code: d.code, d, projectId: d.project_id ?? '', projectName: d.project_name ?? '' }
    const x = (plans.data ?? []).find((v) => v.code === id)
    if ((p === 'p' || p === 'g') && x) return { key, kind: p === 'g' ? 'stage' : 'plan', title: x.title, at: x.updated_at, counted: true, code: x.code, plan: x, stage: x.current, projectId: x.project_id ?? '', projectName: x.project_name ?? '' }
    const s = (sessions.data?.sessions ?? []).find((v) => v.key === id)
    if (p === 's' && s) {
      const kind = s.state === 'waiting_approval' ? 'permit' : 'question'
      const title = kind === 'permit' && s.approval_inferred ? t.ask.inferredTitle(sessionTitle(s)) : sessionTitle(s)
      return { key, kind, title, at: s.state_since, counted: true, s, projectId: s.project_id ?? '', projectName: s.project_name ?? '' }
    }
    if (p === 'r') return { key, kind: 'review', title: id, at: '', counted: true, code: id, projectId: '', projectName: '' }
    if (p === 'al') {
      const al = (alerts.data ?? []).find((x) => x.id === id)
      if (al) return { key, kind: 'alert', title: al.title, at: al.created_at, counted: true, alert: al, projectId: al.project_id || '', projectName: al.project_name || '' }
    }
    // 等你的事（R-243）：已经不在队列里（刚处理完）时仍打开那条需求
    const reqKind = ({ b: 'blocked', w: 'waited', t: 'stalled', u: 'unstarted', n: 'unowned' } as const)[p as 'b' | 'w' | 't' | 'u' | 'n']
    if (reqKind) return { key, kind: reqKind, title: id, at: '', counted: true, code: id, projectId: '', projectName: '' }
    // 会话记下的草稿（R-668）：已经处理过（不在队列里）时仍打开那条需求
    if (p === 'f') return { key, kind: 'noted', title: id, at: '', counted: true, code: id, projectId: '', projectName: '' }
    return undefined
  }
  return { asks, find, loading: wb.loading }
}

export function ApprovalPanel({ askKey, onClose }: { askKey: string | null; onClose: () => void }) {
  const [, setParams] = useSearchParams()
  const { asks, find, loading } = useAskSource()
  const live = useMemo(() => new Set(asks.map((a) => a.key)), [asks])
  // 前后切换只在当前范围的「待处理」里走（R-510），和工作台左栏同一批；范围外的事项照样能打开，只是不排进队列
  const sc = useScope()
  const queue = useMemo(() => askQueue(asks, sc.inScope), [asks, sc]) // 只告知的条目不排进队列（R-668）
  const [order, setOrder] = useState<string[]>([])
  const [dir, setDir] = useState<Dir>('next')
  const [finished, setFinished] = useState(false)
  const internal = useRef(false)

  // 从外部打开时，按「要你处理」此刻的顺序排队；之后新进来的事接在后面，处理过的留在原位（前后顺序不乱）
  useEffect(() => {
    if (!askKey) {
      setOrder([])
      setFinished(false)
      return
    }
    if (internal.current) {
      internal.current = false
      return
    }
    setFinished(false)
    setOrder(queue.map((a) => a.key))
  }, [askKey]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    setOrder((o) => {
      const add = queue.map((a) => a.key).filter((k) => !o.includes(k))
      return add.length ? [...o, ...add] : o
    })
  }, [queue])

  const cur = askKey ? find(askKey) : undefined
  // 引用在左边再展开一张纸（R-196）
  const peek = usePeek(cur?.code, askKey)
  const goBack = useGoBack()
  const inQueue = !!askKey && order.includes(askKey) && cur?.kind !== 'proxy'
  const idx = askKey ? order.indexOf(askKey) : -1
  const prev = inQueue ? order.slice(0, idx).reverse().find((k) => live.has(k)) : undefined
  const next = inQueue ? order.slice(idx + 1).find((k) => live.has(k)) : undefined
  const liveOrder = order.filter((k) => live.has(k))
  // 再往外一件的需求详情先取好（邻件本身已画在带子上）
  const reviewCode = (k?: string) => {
    const a = k ? find(k) : undefined
    return a?.kind === 'review' || a?.kind === 'blocked' || a?.kind === 'waited' || a?.kind === 'stalled' || a?.kind === 'unstarted' || a?.kind === 'unowned' || a?.kind === 'noted' || a?.kind === 'released' ? a.code : a?.d?.requirement_code || undefined // 挂了需求的决策也打开需求（R-241）
  }
  const liveBefore = (k: string) => order.slice(0, order.indexOf(k)).reverse().find((x) => live.has(x))
  const liveAfter = (k: string) => order.slice(order.indexOf(k) + 1).find((x) => live.has(x))
  usePrefetchReqs([reviewCode(prev), reviewCode(next), reviewCode(prev && liveBefore(prev)), reviewCode(next && liveAfter(next))])

  const go = (key: string, d: Dir) => {
    internal.current = true
    setDir(d)
    setFinished(false)
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        n.delete('plan')
        n.set('a', key)
        return n
      },
      { replace: true },
    )
  }
  // 这一件处理完（盖印，或者在别处处理掉了）后滑到下一件；后面没有了就往前找，都没有就显示「都处理完了」
  // 已经下了判断、还在撤销期里的事仍在「要你处理」里，不算下一件
  const pendMap = usePendingMap()
  const open = (k: string) => {
    if (!live.has(k) || k === askKey) return false
    const pk = pendingKeyOf(find(k))
    return !pk || !pendMap.has(pk)
  }
  const advance = () => {
    const after = order.slice(idx + 1).find(open) ?? order.slice(0, Math.max(0, idx)).reverse().find(open)
    if (after) go(after, 'pass')
    else {
      setDir('pass')
      setFinished(true)
    }
  }
  const sealed = useDecided(cur)
  const awayOn = !!useAway().data?.away // 离开中：这里的处理照常生效，记进时段报告（R-210）
  // 下了判断停在这一件，撤销期走完盖印后翻到下一件；撤销期内撤回或自己翻走则不翻
  // 分享申请批准后留在审批卡上展示共用邀请的「复制邀请」（R-582）
  const here = askKey
  const pk = pendingKeyOf(cur)
  const stayDiscuss = !!cur?.d && isDiscussReq(cur.d) && (cur.d.verdict === 'approved' || (!!pk && pendMap.get(pk)?.act === 'pass'))
  useAdvance(pk, inQueue && !finished && !stayDiscuss, advance, () => here && go(here, 'prev'))
  const wasLive = useRef(false)
  const isLive = !!askKey && live.has(askKey)
  // 改状态申请在看的时候作废了（R-188）：停在这里显示「已作废」，不自动滑走
  const voided = (isStatusReq(cur?.d) || isWorkingStyleReq(cur?.d)) && !!cur?.d?.voided
  useEffect(() => {
    if (wasLive.current && !isLive && inQueue && !sealed && !finished && !voided && !stayDiscuss) advance()
    wasLive.current = isLive
  }, [isLive, askKey]) // eslint-disable-line react-hooks/exhaustive-deps

  // ← → / J K 切换（输入时不拦截）
  useEffect(() => {
    if (!askKey) return
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement
      if (e.metaKey || e.ctrlKey || e.altKey || el.closest('input, textarea, [contenteditable=true], [role=menu]')) return
      if (e.key === 'ArrowLeft' && prev) go(prev, 'prev')
      if (e.key === 'ArrowRight' && next) go(next, 'next')
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })
  useKsEvent(
    'ks:req-step',
    (d) => {
      if (d === 1 && next) go(next, 'next')
      if (d === -1 && prev) go(prev, 'prev')
    },
    !!askKey,
  )

  const navBtn = 'flex size-8 items-center justify-center rounded-lg text-fg-2 transition hover:bg-hover hover:text-fg active:scale-95 disabled:pointer-events-none disabled:opacity-30 pointer-coarse:size-10'
  const label = (k?: string) => {
    const a = k ? find(k) : undefined
    return a ? `${askKindLabel(a)} · ${a.title}` : undefined
  }
  // 顶栏按「哪一件」画：邻件在带子上露出来时，顶栏就已经是它自己的（第几件、类型、编号），切过来时不变
  const navOf = (key: string) => {
    const inQ = order.includes(key) && find(key)?.kind !== 'proxy'
    const i = order.indexOf(key)
    return {
      inQ,
      prev: inQ ? order.slice(0, i).reverse().find((k) => live.has(k)) : undefined,
      next: inQ ? order.slice(i + 1).find((k) => live.has(k)) : undefined,
      pos: live.has(key) ? liveOrder.indexOf(key) + 1 : 0,
    }
  }
  const topFor = (key: string) => {
    const a = find(key)
    const n = navOf(key)
    return (
      <div data-req-header="" className="flex shrink-0 items-center gap-1 border-b border-line bg-surface px-3 pt-3 pb-1 max-pc:h-12 max-pc:py-0 sm:px-4">
        <PanelBack onClose={onClose} />
        {goBack ? <BackButton back={goBack} /> : loading && !n.inQ ? (
          // 加载中先占住前后切换的位置（R-211）
          <span aria-hidden className="flex items-center gap-1">
            <span className={navBtn}>
              <ChevronLeft className="size-[18px] opacity-30" />
            </span>
            <span className={navBtn}>
              <ChevronRight className="size-[18px] opacity-30" />
            </span>
            <Skeleton className="ml-1 h-3 w-24" />
          </span>
        ) : n.inQ && (
          <>
            <Tip content={label(n.prev)}>
              <button className={navBtn} disabled={!n.prev} aria-label={t.ask.prev} onClick={() => n.prev && go(n.prev, 'prev')}>
                <ChevronLeft className="size-[18px]" />
              </button>
            </Tip>
            <Tip content={label(n.next)}>
              <button className={navBtn} disabled={!n.next} aria-label={t.ask.next} onClick={() => n.next && go(n.next, 'next')}>
                <ChevronRight className="size-[18px]" />
              </button>
            </Tip>
            <span className="ml-1 text-xs whitespace-nowrap text-fg-3 tabular">{n.pos ? `${t.ask.queue} · ${t.ask.position(n.pos, liveOrder.length)}` : t.ask.queue}</span>
          </>
        )}
        <span className="ml-auto flex min-w-0 items-center gap-1.5 truncate px-1 text-xs text-fg-3">
          {awayOn && <span className="truncate text-accent">{t.away.drawerNote}</span>}
          {a && (
            <>
              {projectBit(a)}
              <b className="shrink-0 font-semibold tracking-wider text-fg-2">{askKindLabel(a)}</b>
              {a.code && <RefChip code={a.code} link={false} />}
            </>
          )}
        </span>
        <NotInPage>
          <button className={navBtn} aria-label={t.common.close} onClick={onClose}>
            <X className="size-[18px]" />
          </button>
        </NotInPage>
      </div>
    )
  }
  const top = topFor(askKey ?? '')
  // 邻件是否已下了判断（撤销期 / 盖印中），和 useDecided 同一口径
  const decidedOf = (a: Ask | undefined) => {
    const pk = pendingKeyOf(a)
    const e = pk ? pendMap.get(pk) : undefined
    return !!e && e.act !== 'move'
  }
  // 带子上的任意一页：这一件、上一件、下一件同一个画法（邻件提前画好，拖出来就是真实内容）
  const page = (key: string) => {
    if (key === 'finished') return <AllDone top={topFor('')} onClose={onClose} />
    const a = find(key)
    const tp = key === askKey ? top : topFor(key)
    // 数据没到齐时先画骨架，不先闪一下「已经处理了」（R-211）
    if (a) return <AskBody a={a} top={tp} sealed={key === askKey ? sealed : decidedOf(a)} />
    if (loading)
      return (
        <div className="flex min-h-0 flex-1 flex-col">
          {tp}
          <DrawerSkeleton />
        </div>
      )
    return <Gone top={tp} />
  }

  const previewOf = (key: string | undefined) => {
    if (!key) return undefined
    const a = find(key)
    if (!a) return undefined
    return { tag: askKindLabel(a), code: a.code, meta: a.projectName || undefined, title: a.title }
  }

  return (
    <PeekScope peek={peek}>
    <Panel
      open={!!askKey}
      onClose={onClose}
      wide="approval"
      bare
      aside={peek.stack.length && askKey ? <RefPeek peek={peek} from={`a:${askKey}`} mainLabel={cur?.code} /> : undefined}
      onAsideClose={peek.close}
      title={cur ? `${askKindLabel(cur)} ${cur.title}` : t.ask.queue}
    >
      {/* 左右拖 / 妙控板双指横滑切换上一件 / 下一件（R-73），和顶栏 ‹ ›、← → 同一条带子 */}
      <Pager
        k={finished ? 'finished' : (askKey ?? '')}
        dir={dir === 'prev' ? -1 : 1}
        prev={finished ? undefined : prev}
        next={finished ? undefined : next}
        prevPreview={finished ? undefined : previewOf(prev)}
        nextPreview={finished ? undefined : previewOf(next)}
        onNav={(d) => {
          const k = d > 0 ? next : prev
          if (!k) return false
          go(k, d > 0 ? 'next' : 'prev')
        }}
        render={page}
      />
    </Panel>
    </PeekScope>
  )
}

// projectBit：审批抽屉顶栏标明所属项目（R-510）。打开需求的几类（待验收、受阻、挂了需求的决策等）在需求抽屉头部已写项目并带切换，
// 决策来源行已写项目名的只给切换，其余写项目名 + 范围外时的「切到该项目」（设计原则第 5 条）。
function projectBit(a: Ask) {
  if (a.kind === 'alert' && !a.projectId) return null
  if (a.kind === 'review' || a.kind === 'blocked' || a.kind === 'waited' || a.kind === 'stalled' || a.kind === 'unstarted' || a.kind === 'unowned' || a.kind === 'noted' || a.kind === 'released') return null
  const d = a.d
  if (d && (a.kind === 'decide' || a.kind === 'approve' || a.kind === 'request') && d.requirement_code && !isStatusReq(d) && !d.request_kind) return null
  if (d?.session_key) return <ScopeJump projectId={a.projectId} />
  return <ProjectMark projectId={a.projectId} projectName={a.projectName} className="max-w-[45%]" />
}

// AskBody：按类型换中部内容；每种内容自己把判断放在底部。
function AskBody({ a, top, sealed }: { a: Ask; top: ReactNode; sealed: boolean }) {
  const decisions = useDecisions()
  const plans = usePlans()
  const morning = useMorning()
  // 验收建议挂在抽屉顶上，到齐前先画骨架，免得建议后到把整页往下推（R-211）
  if (a.kind === 'review' && morning.isPending)
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        {top}
        <DrawerSkeleton />
      </div>
    )
  if (a.kind === 'review')
    return (
      <ReqView
        refId={a.code!}
        top={top}
        banner={<AdviceTop code={a.code!} />}
      />
    )
  // 等你的事（R-243）：打开这条需求，顶上一句写明为什么在这里、谁在等它；改状态、发消息都在需求里做
  if (a.kind === 'blocked' || a.kind === 'waited' || a.kind === 'stalled' || a.kind === 'unstarted' || a.kind === 'unowned')
    return (
      <ReqView
        refId={a.code!}
        top={top}
        banner={<WhyHere a={a} />}
      />
    )
  // 会话记下的草稿（R-668、R-697）：打开这条需求，底部固定判断区写谁记的、为什么记，放行 / 搁置（已放行的：撤回放行 / 标为已读）
  if (a.kind === 'noted' || a.kind === 'released')
    return (
      <ReqView
        refId={a.code!}
        top={top}
        footer={(r) => (draftNoticeKind(r) ? <NoteBar r={r} /> : null)}
      />
    )
  if (a.kind === 'plan' || a.kind === 'stage') {
    const x = (plans.data ?? []).find((v) => v.code === a.code) ?? a.plan
    return x ? <PlanBody key={x.code} x={x} top={top} /> : <Gone top={top} />
  }
  const d: Decision | undefined = a.d ? ((decisions.data ?? []).find((v) => v.code === a.d!.code) ?? a.d) : undefined
  if (a.kind === 'decide' || a.kind === 'approve' || a.kind === 'request') {
    if (d && (isStatusReq(d) || isWorkingStyleReq(d)) && d.voided) return <VoidedBody d={d} top={top} />
    if (d && isDiscussReq(d) && d.verdict === 'approved') return <DiscussRequestBody key={d.code} d={d} top={top} />
    if (d && isScopeReq(d) && d.verdict) return <ScopeRequestBody key={d.code} d={d} top={top} />
    if (!d || (d.status !== 'pending' && !sealed)) return <Gone top={top} />
    // 凭据申请（R-295）：填值、改授权后保存，或拒绝
    if (isSecretReq(d)) return <SecretRequestBody key={d.code} d={d} top={top} />
    // 分享申请（R-556）：改标题、内容、参与会话、访客、有效期、讨论背景后批准，或拒绝
    if (isDiscussReq(d)) return <DiscussRequestBody key={d.code} d={d} top={top} />
    // 申请修改分享范围（R-621）：看理由、增减要加的内容后批准，或拒绝
    if (isScopeReq(d)) return <ScopeRequestBody key={d.code} d={d} top={top} />
    // 挂了需求的决策（R-241）：打开这条需求，决策是时间线的最后一步，原地作答；改状态申请、限时请求照旧用决策卡
    if (d.requirement_code && !isStatusReq(d) && !d.request_kind) return <ReqView key={d.code} refId={d.requirement_code} top={top} focus={d.code} />
    return (
      <div className="flex min-h-0 flex-1 flex-col">
        {top}
        <DecisionComposer key={d.code} d={d} drawer />
      </div>
    )
  }
  if (a.kind === 'orphan' && d) return <OrphanBody d={d} top={top} />
  if (a.kind === 'guest' && a.gc) return <GuestNoteBody key={a.gc.id} c={a.gc} top={top} />
  if (a.kind === 'alert' && a.alert) return <AlertBody key={a.alert.id} al={a.alert} top={top} />
  if (a.kind === 'proxy' && d) return <ProxyBody d={d} top={top} />
  if (a.kind === 'permit' && a.s) {
    const perm = findPendingToolPerm(decisions.data ?? [], a.s.key)
    if (perm)
      return (
        <div className="flex min-h-0 flex-1 flex-col">
          {top}
          <DecisionComposer key={perm.code} d={perm} drawer />
        </div>
      )
  }
  if (a.s) return <SessionBody s={a.s} top={top} />
  return <Gone top={top} />
}

// WhyHere：等你的事为什么在「要你处理」里（R-243），一句话写在抽屉顶上。
function WhyHere({ a }: { a: Ask }) {
  const now = Date.now()
  const r = a.req
  const text =
    a.kind === 'waited'
      ? t.ask.whyWaited(a.waitedBy ?? [])
      : a.kind === 'stalled'
        ? t.ask.whyStalled(roughDuration(a.at, now))
        : a.kind === 'unstarted'
          ? t.ask.whyUnstarted(offeredName(a), roughDuration(a.at, now))
          : a.kind === 'unowned'
            ? t.ask.whyUnowned(roughDuration(a.at, now))
        : a.blockedWhy === 'gone' || a.blockedWhy === 'missing'
          ? t.ask.whyBlockedGone(r?.blocked_on ?? '')
          : t.ask.whyBlocked
  return (
    <p data-why-here={a.kind} className="mx-4 mb-1 shrink-0 rounded-lg border border-wait/25 bg-wait-soft px-3 py-2 text-[13px] leading-relaxed text-fg-2 sm:mx-5">
      {text}
    </p>
  )
}

function Scroll({ children, className }: { children: ReactNode; className?: string }) {
  return <div className={cx('min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain bg-bg/40 px-4 py-5 sm:px-5', className)}>{children}</div>
}

function Foot({ children }: { children: ReactNode }) {
  return <footer data-composer="" className="shrink-0 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-5">{children}</footer>
}

// VoidedBody：改状态申请已作废（R-188）——批准前需求状态被改动过，申请没有执行；只展示，不再作答。
function VoidedBody({ d, top }: { d: Decision; top: ReactNode }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <Scroll>
        <h3 className="font-display text-[17px] leading-snug font-semibold text-fg">
          <Linkify text={d.question} />
        </h3>
        {isWorkingStyleReq(d) ? <WorkingStyleReqNote d={d} /> : <StatusReqNote d={d} />}
      </Scroll>
    </div>
  )
}

function OrphanBody({ d, top }: { d: Decision; top: ReactNode }) {
  const sessions = useSessions()
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <Scroll>
        <OrphanCard d={d} sessions={sessions.data?.sessions ?? []} />
      </Scroll>
    </div>
  )
}

// ProxyBody：推翻参谋的代答（从离开期间小结打开）：问题、背景、代答留痕；底部写你的答复。
function ProxyBody({ d, top }: { d: Decision; top: ReactNode }) {
  const over = !!d.overridden_at
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <Scroll>
        <h3 className="font-display text-[17px] leading-snug font-semibold text-fg">
          <Linkify text={titleOf(d)} />
        </h3>
        {titleOf(d) !== bareQuestion(d) && (
          <p className="text-sm leading-relaxed text-fg-2">
            <Linkify text={d.question} />
          </p>
        )}
        {d.context && <Md text={d.context} className="text-sm leading-relaxed text-fg-2" />}
        <ProxyNote d={d} withOverride={false} />
      </Scroll>
      {!over && d.status !== 'closed' && (
        <Foot>
          <OverrideBox d={d} startOpen />
        </Foot>
      )}
    </div>
  )
}

// AlertBody：推进受阻告警详情（R-642）：附件目录不可用、项目无在线主调度或待开始需求长时间未指派。
function AlertBody({ al, top }: { al: StallAlert; top: ReactNode }) {
  const qc = useQueryClient()
  const reqs = useRequirements()
  const openReq = useOpenReq()
  const { openNewSession } = useCommand()
  const openSession = useOpenSession()
  const { dismissAlert } = useActions()
  const [checking, setChecking] = useState(false)
  const [dismissing, setDismissing] = useState(false)
  const codes = al.req_codes ?? []
  // 会话长时间空闲 / 上下文超限（R-665）：副行写卡住的情况，详情写为什么转给你和能做什么，两句都显示
  const stuck = al.kind === 'stuck'
  const reqMap = useMemo(() => new Map((reqs.data ?? []).map((r) => [r.code, r])), [reqs.data])

  const dismiss = async () => {
    setDismissing(true)
    try {
      const ok = await dismissAlert(al.id)
      if (ok) toast.success(t.ask.alert.dismissed)
    } finally {
      setDismissing(false)
    }
  }

  const recheckStorage = async () => {
    setChecking(true)
    try {
      const v = await unwrap(api.GET('/api/storage'))
      await Promise.all([
        qc.invalidateQueries({ queryKey: ['alerts'] }),
        qc.invalidateQueries({ queryKey: ['settings', 'storage'] }),
      ])
      if (v.ok) toast.success(t.ask.alert.recovered)
      else toast.info(t.ask.alert.stillUnavailable)
    } catch {
      toast.info(t.ask.alert.stillUnavailable)
    } finally {
      setChecking(false)
    }
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <Scroll>
        <div className="flex items-start gap-2.5">
          <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg bg-danger-soft text-danger">
            <OctagonAlert className="size-[18px]" />
          </span>
          <div className="min-w-0 flex-1">
            <h3 className="font-display text-[17px] leading-snug font-semibold text-fg">{al.title}</h3>
            {stuck && al.detail && al.summary && <p className="mt-1 text-sm leading-relaxed text-fg">{al.summary}</p>}
            <p className="mt-1 text-sm leading-relaxed text-fg-2">{al.detail || al.summary}</p>
          </div>
        </div>
        {al.action_hint && (
          <div className="rounded-xl border border-danger/25 bg-danger-soft/50 px-3.5 py-3 text-[13px] leading-relaxed text-fg">
            <div className="mb-1 text-xs font-semibold text-danger">{t.ask.alert.howToFix}</div>
            <p className="whitespace-pre-wrap">{al.action_hint}</p>
          </div>
        )}
        {codes.length > 0 && (
          <div className="space-y-2">
            <div className="text-xs font-medium text-fg-3">{stuck ? t.ask.alert.activeReqs : t.ask.alert.waitingReqs}</div>
            <div className="divide-y divide-line overflow-hidden rounded-xl border border-line bg-surface">
              {codes.map((code) => {
                const r = reqMap.get(code)
                return (
                  <button
                    key={code}
                    type="button"
                    onClick={() => openReq(code)}
                    className="flex w-full items-center gap-2 px-3 py-2.5 text-left text-sm transition hover:bg-hover"
                  >
                    <RefChip code={code} link={false} />
                    <span className="min-w-0 flex-1 truncate text-fg">{r?.title || code}</span>
                    {r && <span className="shrink-0 text-xs text-fg-3">{t.reqStatus[r.status] ?? r.status}</span>}
                  </button>
                )
              })}
            </div>
          </div>
        )}
        <p className="text-xs leading-relaxed text-fg-3">{t.ask.alert.autoResolve}</p>
      </Scroll>
      <Foot>
        <div className="flex flex-wrap items-center gap-2">
          {al.kind === 'storage' && (
            <Button variant="primary" disabled={checking || dismissing} icon={<RefreshCw className={cx('size-3.5', checking && 'animate-spin')} />} onClick={() => void recheckStorage()}>
              {checking ? t.ask.alert.rechecking : t.ask.alert.recheck}
            </Button>
          )}
          {al.kind === 'no_pm' && al.project_id && (
            <Button variant="primary" disabled={dismissing} icon={<UserPlus className="size-3.5" />} onClick={() => openNewSession({ projectId: al.project_id, role: 'pm' })}>
              {t.ask.alert.startPM}
            </Button>
          )}
          {stuck && al.session_key && (
            <Button variant="primary" disabled={dismissing} icon={<PanelRight className="size-3.5" />} onClick={() => openSession(al.session_key!)}>
              {t.ask.openSession}
            </Button>
          )}
          {al.kind === 'no_aide' && al.project_id && (
            <Button variant="primary" disabled={dismissing} icon={<UserPlus className="size-3.5" />} onClick={() => openNewSession({ projectId: al.project_id, role: 'aide' })}>
              {t.ask.alert.startAide}
            </Button>
          )}
          <Button
            data-dismiss-alert-drawer={al.id}
            loading={dismissing}
            disabled={checking}
            className="ml-auto"
            onClick={() => void dismiss()}
          >
            {t.ask.alert.dismiss}
          </Button>
        </div>
      </Foot>
    </div>
  )
}

// SessionBody：会话在等你——等授权 / 用提问工具在问你，要回终端处理。
function SessionBody({ s, top }: { s: Session; top: ReactNode }) {
  const open = useOpenSession()
  const inferred = s.state === 'waiting_approval' && !!s.approval_inferred
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <Scroll>
        <div className="flex min-w-0 items-center gap-2">
          <h3 className="min-w-0 truncate font-display text-[17px] font-semibold text-fg">{inferred ? t.ask.inferredTitle(sessionTitle(s)) : sessionTitle(s)}</h3>
          <RoleBadge s={s} />
          <Button size="sm" variant="ghost" icon={<PanelRight className="size-3.5" />} onClick={() => open(s.key)} className="ml-auto shrink-0">
            {t.ask.openSession}
          </Button>
        </div>
        <Callout s={s} />
        <p className="text-[13px] leading-relaxed text-fg-3">{inferred ? t.ask.inferredNote : t.ask.terminal}</p>
      </Scroll>
    </div>
  )
}

function Gone({ top }: { top: ReactNode }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center text-fg-3">
        <CircleCheck className="size-8 text-run" />
        <div className="font-display text-base text-fg-2">{t.ask.gone}</div>
      </div>
    </div>
  )
}

function AllDone({ top, onClose }: { top: ReactNode; onClose: () => void }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {top}
      <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center">
        <span className="flex size-14 items-center justify-center rounded-2xl bg-run-soft text-run">
          <CheckCheck className="size-7" />
        </span>
        <div className="font-display text-lg text-fg">{t.ask.allDone}</div>
        <p className="text-sm text-fg-3">{t.ask.allDoneSub}</p>
        <Button className="mt-2" onClick={onClose}>
          {t.common.close}
        </Button>
      </div>
    </div>
  )
}
