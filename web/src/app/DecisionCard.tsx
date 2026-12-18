import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { ArrowRightLeft, Check, ChevronRight, Keyboard, PenLine, RotateCcw, Sparkles, Timer } from 'lucide-react'
import { toast } from 'sonner'
import type { Decision, Requirement, Session } from '../api/client'
import { useDevices, useProjects, useRequirements, useSessions } from '../api/queries'
import { AUTO_TOOLS, checkDeviceToolReady, resolvePmDevice, toolLabel } from '../lib/autoSession'
import { blockText } from './deviceHarness'
import { t } from '../i18n'
import { absTime, cx, relTime, useNow } from '../lib/util'
import { Badge, Button, Card, Input, Tip } from '../ui/base'
import { Menu, useConfirm } from '../ui/overlay'
import { RoleTag, StatusDot, ToolMark } from '../ui/marks'
import { ProxyNote } from './grant'
import { HoldNote } from './morning'
import { ThumbImg, Thumbs, uploadsBusy, ZoomButton } from '../ui/attach'
import { isImage } from '../lib/files'
import { BlockList } from '../ui/blocks'
import { ProtoCover, ProtoList, ProtoOpen } from '../ui/proto'
import { AnnotateTarget } from '../ui/annotate'
import { useActions, useBusy } from './actions'
import { composeAnswer, decDraftKey, decKey, emptyDraft, useOutbox, type Draft } from './outbox'
import { DraftHint, useDraft } from './draft'
import { DEC_CLEAR } from '../lib/drafts'
import { answerNote, hasStructuredPointsAnswer, normalizePointNotes, pickedOf } from '../lib/points'
import { currentPicks, DecisionOutcome, picksText, PlanSummary, Points } from './points'
import { useOpenReq, useOpenSession } from './nav'
import { sessionTitle } from './SessionCard'
import { targetItems } from './assign'
import { Md } from '../ui/markdown'
import { OverflowFold } from '../ui/fold'
import { Linkify, ProjGlyph, RefChip } from '../ui/refmark'
import { DecisionChain } from './chain'
import { PendingBar, Seal, usePending, Verdict, verdictKey } from './verdict'
import { requestLeft } from './asks'
import { isStatusReq, StatusReqNote, VoidedNote } from './statusReq'
import { isWorkingStyleReq, WorkingStyleReqNote } from './workingStyleReq'
import { isToolPermReq, ToolPermReqNote } from './toolPermReq'
import { defaultAllowOptionId, defaultRejectOptionId } from '../lib/toolPerm'
import { Who } from './who'
import { approvedOf, bareQuestion, recOf, titleOf } from '../lib/waiting'

// 推荐内容与某个选项一致时，返回该选项序号。

// 来源行：独立展示时显示项目、设备与需求；嵌在需求时间线里时只显示编号、来源决策与时间。
function Source({ d, now, embedded }: { d: Decision; now: number; embedded?: boolean }) {
  const openSession = useOpenSession()
  const openReq = useOpenReq()
  const tool = d.session_key?.split(':')[0] ?? ''
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-[13px] text-fg-3">
      <RefChip code={d.code} status={d.status} link={false} />
      {!embedded && d.session_key && (
        <button onClick={() => openSession(d.session_key!)} className="inline-flex min-w-0 items-center gap-1.5 hover:text-fg">
          {tool && <ToolMark tool={tool} size="sm" />}
          <span className="truncate">{[d.project_name, d.device_name].filter(Boolean).join(t.common.sep)}</span>
        </button>
      )}
      {/* 嵌在需求时间线里时，需求就是这一页本身，不再重复（设计原则第 5 条） */}
      {d.requirement_code && !embedded && (
        <RefChip code={d.requirement_code} label="title" onOpen={openReq} />
      )}
      {d.from_decision && (
        <span className="inline-flex items-center gap-1">
          <span className={d.overturns ? 'text-danger' : ''}>{d.overturns ? t.chain.overturnsFrom : t.chain.follows}</span>
          <RefChip code={d.from_decision} label="title" />
        </span>
      )}
      <span className="ml-auto tabular">{relTime(d.created_at, now)}</span>
    </div>
  )
}

// AskerLine（R-241）：没挂需求的决策，卡片顶部一行带上提问会话最近在做什么——会话标题、在做的需求、最近交付的几件；点开是那个会话。
// 只读已有记录：会话关联的需求和它们的状态，不猜会话在想什么。
export function AskerLine({ d }: { d: Decision }) {
  const sessions = useSessions()
  const reqs = useRequirements()
  const openSession = useOpenSession()
  const key = d.origin_session || d.session_key || ''
  if (!key) return null
  const s = (sessions.data?.sessions ?? []).find((x) => x.key === key)
  const title = s ? sessionTitle(s) : d.by_title || d.project_name || ''
  const mine = (reqs.data ?? []).filter((r) => r.sessions.includes(key))
  const recent = (a: Requirement, b: Requirement) => b.updated_at.localeCompare(a.updated_at)
  const working = mine.filter((r) => r.status === 'in_progress' || r.status === 'blocked').sort(recent).slice(0, 2)
  const delivered = mine.filter((r) => r.status === 'review' || r.status === 'done').sort(recent).slice(0, 3)
  const tool = key.split(':')[0]
  return (
    <div
      role="button"
      tabIndex={0}
      onClick={() => openSession(key)}
      onKeyDown={(e) => e.key === 'Enter' && openSession(key)}
      aria-label={t.decision.asker.open}
      className="group/asker flex min-w-0 cursor-pointer items-center gap-2 rounded-xl border border-line bg-surface-2/70 px-3 py-2 text-[13px] text-fg-3 transition hover:border-line-strong hover:bg-hover"
    >
      {s ? <StatusDot state={s.state} /> : tool && <ToolMark tool={tool} size="sm" />}
      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
        <span className="max-w-full min-w-0 truncate font-medium text-fg-2 group-hover/asker:text-fg">{title}</span>
        {working.length ? (
          <span className="inline-flex min-w-0 max-w-full items-center gap-1">
            <span className="shrink-0">{t.decision.asker.working}</span>
            {working.map((r) => (
              <RefChip key={r.code} code={r.code} status={r.status} label="title" className="max-w-[16em]" />
            ))}
          </span>
        ) : (
          <span className="shrink-0">{t.decision.asker.idle}</span>
        )}
        {delivered.length > 0 && (
          <span className="inline-flex min-w-0 max-w-full items-center gap-1">
            <span className="shrink-0">{t.decision.asker.delivered}</span>
            {delivered.map((r) => (
              <RefChip key={r.code} code={r.code} status={r.status} />
            ))}
          </span>
        )}
      </span>
      <ChevronRight className="size-4 shrink-0 opacity-60 group-hover/asker:opacity-100" />
    </div>
  )
}

// Context：决策背景（R-434）。折叠态与展开态统一渲染 Markdown，按真实 DOM 高度（约 3 行）实测溢出；
// 宽屏、含长 URL 或空行时若未截断，不显示「展开」按钮。
const CONTEXT_MAX_HEIGHT = 76
function Context({ text, expanded }: { text: string; expanded?: boolean }) {
  return (
    <OverflowFold
      mode="height"
      maxHeight={CONTEXT_MAX_HEIGHT}
      disabled={!!expanded}
      contentKey={text}
      fade
      className="text-sm leading-relaxed text-fg-2"
      buttonClassName="mt-0.5 text-[13px] font-medium text-accent hover:underline"
      moreLabel={t.common.showAll}
      lessLabel={t.common.collapse}
    >
      <Md text={text} className="break-words" />
    </OverflowFold>
  )
}

// DecisionComposer：待决策，像回复消息一样作答。
// drawer：在审批抽屉里（R-177）——正文在抽屉中部滚动，附言与判断按钮固定在抽屉底部；打开时焦点放进来，⌘↵ / 数字键直接可用。
// RequestNote：Agent 的限时请求（R-169 / R-627，推荐开会话或超限审批）。
function RequestNote({
  d,
  now,
  startDevice,
  startTool,
  onStartDevice,
  onStartTool,
}: {
  d: Decision
  now: number
  startDevice?: string
  startTool?: string
  onStartDevice?: (v: string) => void
  onStartTool?: (v: string) => void
}) {
  const devicesQ = useDevices()
  const projectsQ = useProjects()
  const sessionsQ = useSessions()
  // 接收地址的开通申请、唤醒规则（R-507）不限时，批准后的效果写在正文里，不套开发会话的限时说明
  if (d.request_kind === 'hook_create' || d.request_kind === 'hook_rule' || d.request_kind === 'discuss' || d.request_kind === 'share_scope') return null
  const R = t.ask.request
  const left = requestLeft(d, now)
  const meta = d.start_meta
  const devices = (devicesQ.data ?? []).filter((x) => !x.revoked)
  const sessions = sessionsQ.data?.sessions ?? []
  const project = (projectsQ.data?.projects ?? []).find((p) => p.id === d.project_id)
  const curTool = (startTool || meta?.tool || 'agy').toLowerCase()
  const curDevRef = startDevice ?? meta?.device_id ?? ''
  const pmResolved = resolvePmDevice(d.project_id || undefined, sessions, devices)
  const chosenDevice = curDevRef ? devices.find((x) => x.id === curDevRef || x.name === curDevRef) : pmResolved.device
  const readiness = chosenDevice ? checkDeviceToolReady(chosenDevice, curTool) : null
  const willAuto = !project?.disable_auto_start && !!chosenDevice && !!readiness?.ready
  const isOverflow = d.request_kind === 'session_start'
  const editable = !!onStartDevice && !!onStartTool && (d.request_kind === 'devs' || isOverflow) && d.status === 'pending'

  return (
    <div className="flex items-start gap-2.5 rounded-xl border border-wait/25 bg-wait-soft/60 px-3 py-2.5 text-sm" data-start-request-note={d.request_kind}>
      <Timer className="mt-0.5 size-4 shrink-0 text-wait" />
      <div className="min-w-0 flex-1 space-y-2 leading-relaxed">
        <div className="font-medium text-fg">
          {isOverflow ? R.sessionStartWhat(chosenDevice?.name || meta?.device_name || '') : R.what(d.request_count ?? meta?.count ?? 1, meta?.role)}
          {left && <span className="ml-2 font-semibold text-wait tabular">{left}</span>}
        </div>
        {(meta || editable) && (
          <div className="flex flex-wrap items-center gap-2 text-xs">
            {editable ? (
              <>
                <label className="flex items-center gap-1.5 text-fg-2">
                  <span>{R.toolLabel}</span>
                  <select
                    aria-label={R.toolLabel}
                    value={curTool}
                    onChange={(e) => onStartTool(e.target.value)}
                    className="h-7 rounded-md border border-line bg-surface px-2 text-xs text-fg outline-none focus:border-accent"
                    data-request-tool-select=""
                  >
                    {AUTO_TOOLS.map((k) => (
                      <option key={k} value={k}>
                        {toolLabel(k)}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="flex items-center gap-1.5 text-fg-2">
                  <span>{R.deviceLabel}</span>
                  <select
                    aria-label={R.deviceLabel}
                    value={curDevRef}
                    onChange={(e) => onStartDevice(e.target.value)}
                    className="h-7 max-w-[14rem] rounded-md border border-line bg-surface px-2 text-xs text-fg outline-none focus:border-accent"
                    data-request-device-select=""
                  >
                    <option value="">
                      {pmResolved.device ? `${R.followPm}（${pmResolved.device.name}）` : R.followPm}
                    </option>
                    {devices.map((dev) => {
                      const st = checkDeviceToolReady(dev, curTool)
                      return (
                        <option key={dev.id} value={dev.id}>
                          {dev.name}
                          {st.ready ? '' : `（${blockText(dev, st.harness)}）`}
                        </option>
                      )
                    })}
                  </select>
                </label>
              </>
            ) : (
              <>
                {meta?.tool && <Badge tone="neutral">{`${R.toolLabel}：${toolLabel(meta.tool)}`}</Badge>}
                {(meta?.device_name || chosenDevice?.name) && (
                  <Badge tone="neutral">{`${R.deviceLabel}：${meta?.device_name || chosenDevice?.name}`}</Badge>
                )}
              </>
            )}
            {meta?.model && <Badge tone="neutral">{`${R.modelLabel}：${meta.model}`}</Badge>}
            {meta?.cwd && (
              <span className="truncate font-mono text-[11px] text-fg-3" title={meta.cwd}>
                {`${R.cwdLabel}：${meta.cwd}`}
              </span>
            )}
          </div>
        )}
        <div className="text-[13px] text-fg-2">
          {isOverflow
            ? R.sessionStartRule
            : `${R.rule}；${willAuto && chosenDevice ? R.autoAfter(chosenDevice.name, toolLabel(curTool)) : R.manualAfter(toolLabel(curTool))}`}
        </div>
      </div>
    </div>
  )
}

// autoFocus：在需求时间线上作答这一条（R-241，从「要你处理」打开）时，焦点放进来，⌘↵ / 数字键直接可用。
export function DecisionComposer({ d, embedded, drawer, autoFocus }: { d: Decision; embedded?: boolean; drawer?: boolean; autoFocus?: boolean }) {
  const now = useNow()
  const { send } = useOutbox()
  const dr = useDraft<Draft>(decDraftKey(d.code), emptyDraft)
  const setDraft = (_: string, patch: Partial<Draft>) => dr.set(patch)
  const { closeDecision } = useActions()
  const confirm = useConfirm()
  const closeIt = async () => {
    if (await confirm({ title: `${t.decision.closeIt} ${d.code}`, description: t.decision.closeConfirm, confirmText: t.decision.closeIt, danger: true })) {
      if (await closeDecision(d.code)) toast(t.decision.closed)
    }
  }
  const draft = dr.value
  const options = useMemo(() => d.options ?? [], [d.options])
  const rec = d.recommendation?.trim() ?? ''
  const ri = recOf(d) // 推荐选项读字段 rec_option（R-239），不拿推荐文字去匹配
  // 多点决策（R-112）：逐点选择，默认选推荐；附言和附图照旧
  const multi = !!d.points?.length
  // 背景附件：图片大图显示，其它文件（R-221）显示为文件块
  const ctxImgs = (d.context_files ?? []).filter((f) => isImage(f.mime))
  const ctxOther = (d.context_files ?? []).filter((f) => !isImage(f.mime))
  const approval = !!d.approval
  // 用词场景（R-176）：批准类决策「批准 / 拒绝」，选项类「回答」
  const scene = d.request_kind ? 'request' : approval ? 'approval' : 'answer' // Agent 的限时请求（R-169）同样是「批准 / 拒绝」
  const picks = multi ? currentPicks(d, draft.picks) : []
  const picked = multi && picks.every((c) => c >= 0)
  const verdictOpts = options.length >= 2 ? options : ['批准', '拒绝'] // 批准类单点：选项缺失（旧数据）也一键生效（R-559）
  const answer = multi ? (picked ? picksText(d, picks, draft.note) : '') : composeAnswer(draft, options)
  // 没选推荐项时，给一个可选的一句话理由框（R-157）：不填照常发送，不增加必填步骤
  const deviates = multi
    ? picked && (d.points ?? []).some((p, i) => (p.items ?? []).some((o) => o.recommended) && !p.items?.[picks[i]]?.recommended)
    : !!rec && !approval && ((typeof draft.choice === 'number' && ri >= 0 && draft.choice !== ri) || (draft.choice === 'other' && options.length > 0))
  const reason = deviates ? (draft.reason ?? '').trim() : ''
  // 撤销期 / 盖印中（R-201：和需求验收同一个调度器，键是 dec:D-8）
  const pendE = usePending(decKey(d.code))
  const sendingAt = !!pendE
  const noteRef = useRef<HTMLTextAreaElement>(null)
  const free = !multi && (options.length === 0 || draft.choice === 'other')
  const title = titleOf(d)
  // 方案对比：任一选项带效果图或原型（R-197）时，选项改为看图点选的卡片
  const optProto = (i: number) => d.option_prototypes?.[i]?.[0]
  const visual = (d.option_files ?? []).some((f) => f?.length) || (d.option_prototypes ?? []).some((p) => p?.length)
  // 在选项效果图上“标注并附上”：把标注图附进答复（附言框常驻，R-161）
  const [incoming, setIncoming] = useState<File[]>([])
  // 推荐开会话或超限审批时，允许在批准前改选设备与工具（R-627）
  const isStartRequest = d.request_kind === 'devs' || d.request_kind === 'session_start'
  const isToolPerm = isToolPermReq(d)
  const [startDevice, setStartDevice] = useState(d.start_meta?.device_id || '')
  const [startTool, setStartTool] = useState(d.start_meta?.tool || 'agy')
  const [permOption, setPermOption] = useState(() => defaultAllowOptionId(d.perm_meta?.options))
  useEffect(() => {
    setStartDevice(d.start_meta?.device_id || '')
    setStartTool(d.start_meta?.tool || 'agy')
  }, [d.code, d.start_meta?.device_id, d.start_meta?.tool])
  useEffect(() => {
    setPermOption(defaultAllowOptionId(d.perm_meta?.options))
  }, [d.code, d.perm_meta?.perm_id])

  useEffect(() => {
    if (draft.choice === 'other' || draft.noteOpen) noteRef.current?.focus()
  }, [draft.choice, draft.noteOpen])
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (drawer || autoFocus) box.current?.focus({ preventScroll: true })
  }, [drawer, autoFocus, d.code])

  const choose = (c: number | 'other') => setDraft(d.code, { choice: draft.choice === c ? null : c })
  // 回答 / 批准 / 拒绝（R-161、R-176）：都先进撤销期（发件箱），卡片底部换成同一个撤销条。
  // 批准类单点：批准 = 选项 0，拒绝 = 选项 1（发出去的答复是后端给的选项文字，后端送给 Agent 时写明是用户明确拒绝）；拒绝与批准一样一键生效，附言可选（R-559）。
  const files = draft.files?.map((f) => f.id)
  const busyUpload = () => (uploadsBusy() ? (toast(t.attach.wait), true) : false) // 附件没传完先不发
  const submit = () => {
    if (busyUpload()) return
    if (approval && !multi)
      return send([
        {
          code: d.code,
          answer: composeAnswer({ ...draft, choice: 0 }, verdictOpts),
          files,
          startDevice: isStartRequest ? startDevice || undefined : undefined,
          startTool: isStartRequest ? startTool || undefined : undefined,
          permOption: isToolPerm ? permOption || undefined : undefined,
          act: 'pass',
          scene,
        },
      ])
    if (!answer) return
    const act = approval ? 'pass' : 'answer'
    if (multi) {
      const pointNotes = normalizePointNotes(d.points?.length ?? 0, draft.pointNotes)
      send([{ code: d.code, answer: draft.note.trim(), files, choices: picks, pointNotes, reason: reason || undefined, act, scene }])
    } else send([{ code: d.code, answer, files, reason: reason || undefined, act, scene }])
  }
  const back = () => {
    if (busyUpload()) return
    if (multi) send([{ code: d.code, answer: draft.note.trim(), files, reject: true, act: 'back', scene }])
    else
      send([
        {
          code: d.code,
          answer: composeAnswer({ ...draft, choice: 1 }, verdictOpts),
          files,
          permOption: isToolPerm ? defaultRejectOptionId(d.perm_meta?.options) || undefined : undefined,
          act: 'back',
          scene,
        },
      ])
  }
  const onKey = (e: KeyboardEvent) => {
    if (sendingAt) return
    if (verdictKey(e, { pass: submit, back: approval ? back : undefined })) return
    if ((e.target as HTMLElement).tagName === 'TEXTAREA' || multi || approval) return
    const k = Number(e.key)
    if (k >= 1 && k <= options.length) choose(k - 1)
    else if (e.key === '0' && options.length) choose('other')
  }

  const body = (
    <>
        {!embedded && !d.requirement_code && !isStatusReq(d) && <AskerLine d={d} />}
        <Source d={d} now={now} embedded={embedded} />
        <HoldNote code={d.code} />
        <div>
          <h3 className="font-display text-base leading-snug font-semibold text-fg sm:text-[17px]">
            <Linkify text={title} />
          </h3>
          {titleOf(d) !== bareQuestion(d) && (
            <p className="mt-1 text-sm leading-relaxed text-fg-2">
              <Linkify text={d.question} />
            </p>
          )}
        </div>
        {isStatusReq(d) ? (
          <StatusReqNote d={d} />
        ) : isWorkingStyleReq(d) ? (
          <WorkingStyleReqNote d={d} />
        ) : isToolPerm ? (
          <ToolPermReqNote d={d} now={now} permOption={permOption} onPermOption={setPermOption} />
        ) : (
          d.request_kind && (
            <RequestNote
              d={d}
              now={now}
              startDevice={isStartRequest ? startDevice : undefined}
              startTool={isStartRequest ? startTool : undefined}
              onStartDevice={isStartRequest ? setStartDevice : undefined}
              onStartTool={isStartRequest ? setStartTool : undefined}
            />
          )
        )}
        {isStatusReq(d) || isWorkingStyleReq(d) || isToolPerm ? null : d.summary?.length ? (
          <PlanSummary lines={d.summary} full={d.context ? <Context text={d.context} expanded /> : undefined} />
        ) : (
          d.context && <Context text={d.context} />
        )}
        <BlockList blocks={d.blocks} />

        {!!ctxImgs.length && (
          <div className={cx('grid gap-2.5', ctxImgs.length > 1 && 'grid-cols-2')}>
            {ctxImgs.map((f) => (
              <div key={f.id} className="group/ctx relative overflow-hidden rounded-xl border border-line bg-sunken">
                <ThumbImg id={f.id} alt={f.name} loading="lazy" className="max-h-[360px] w-full object-cover object-top" />
                <span className="absolute top-2 right-2 opacity-0 transition group-hover/ctx:opacity-100 pointer-coarse:opacity-100">
                  <ZoomButton f={f} group={ctxImgs} />
                </span>
              </div>
            ))}
          </div>
        )}
        {ctxOther.length > 0 && <Thumbs files={ctxOther} />}
        <ProtoList ps={d.prototypes} />

        {multi && (
          <Points
            d={d}
            picks={picks}
            onPick={(i, k) => setDraft(d.code, { picks: picks.map((c, j) => (j === i ? k : c)) })}
            pointNotes={draft.pointNotes}
            onPointNote={(i, v) => {
              const len = d.points?.length ?? 0
              const next = Array.from({ length: len }, (_, j) => (j === i ? v : (draft.pointNotes?.[j] ?? '')))
              setDraft(d.code, { pointNotes: next.some((s) => s !== '') ? next : [] })
            }}
          />
        )}

        {options.length > 0 && visual && (
          <div className="grid grid-cols-1 gap-2.5 @md:grid-cols-2" role="radiogroup">
            {options.map((o, i) => {
              const on = draft.choice === i
              const imgs = d.option_files?.[i] ?? []
              const img = imgs[0]
              const pr = optProto(i)
              if (!img && !pr) return null // 没有效果图、原型的选项放到下面的列表里
              return (
                <div
                  key={i}
                  role="radio"
                  aria-checked={on}
                  tabIndex={0}
                  onClick={() => choose(i)}
                  onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), choose(i))}
                  className={cx(
                    'group/opt flex cursor-pointer flex-col overflow-hidden rounded-xl border bg-surface text-left transition-[border,box-shadow,transform] duration-150 active:scale-[0.99]',
                    on ? 'border-accent shadow-xs ring-2 ring-accent/30' : 'border-line hover:border-line-strong hover:shadow-xs',
                  )}
                >
                  {pr ? (
                    <ProtoOpen p={pr} className="border-b border-line">
                      <ProtoCover p={pr} className="aspect-[16/10]" />
                    </ProtoOpen>
                  ) : (
                    img && (
                      <div className="relative aspect-[16/10] overflow-hidden border-b border-line bg-sunken">
                        <ThumbImg id={img.id} alt={o} loading="lazy" className="size-full object-cover object-top transition-transform duration-300 group-hover/opt:scale-[1.02]" />
                        <span className={cx('absolute top-2 right-2 transition group-hover/opt:opacity-100 pointer-coarse:opacity-100', imgs.length > 1 ? 'opacity-100' : 'opacity-0')} onClick={(e) => e.stopPropagation()}>
                          <ZoomButton f={img} group={imgs} />
                        </span>
                        {imgs.length > 1 && (
                          <span className="pointer-events-none absolute bottom-2 left-2 rounded-md bg-black/55 px-1.5 py-0.5 text-[11px] font-medium text-white tabular backdrop-blur">{t.decision.imageCount(imgs.length)}</span>
                        )}
                      </div>
                    )
                  )}
                  <div className="flex items-start gap-2.5 px-3 py-2.5 text-sm">
                    <span className={cx('mt-px flex size-5 shrink-0 items-center justify-center rounded-full border text-[11px] font-semibold tabular transition-colors', on ? 'border-accent bg-accent text-accent-fg' : 'border-line-strong text-fg-3')}>{i + 1}</span>
                    <span className="min-w-0 flex-1 leading-relaxed break-words">
                      <Linkify text={o} />
                      {pr && <span className="mt-0.5 block text-xs text-fg-3">{t.proto.tapToOpen(pr.version)}</span>}
                    </span>
                    {i === ri && (
                      <Badge tone="accent" icon={<Sparkles className="size-3" />}>
                        {t.decision.recommended}
                      </Badge>
                    )}
                  </div>
                </div>
              )
            })}
          </div>
        )}

        {options.length > 0 && !approval && (
          <div className="space-y-1.5" role={visual ? undefined : 'radiogroup'}>
            {options.map((o, i) => {
              if (visual && (d.option_files?.[i]?.length || optProto(i))) return null
              const on = draft.choice === i
              return (
                <div
                  key={i}
                  role="radio"
                  aria-checked={on}
                  tabIndex={0}
                  onClick={() => choose(i)}
                  onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), choose(i))}
                  className={cx(
                    'flex w-full cursor-pointer items-start gap-3 rounded-xl border px-3 py-2.5 text-left text-sm transition-[background,border,box-shadow] duration-150 outline-none focus-visible:ring-2 focus-visible:ring-accent/40',
                    on ? 'border-accent bg-accent-soft text-fg shadow-xs' : 'border-line bg-surface hover:border-line-strong hover:bg-hover',
                  )}
                >
                  <span className={cx('mt-px flex size-5 shrink-0 items-center justify-center rounded-full border text-[11px] font-semibold tabular transition-colors', on ? 'border-accent bg-accent text-accent-fg' : 'border-line-strong text-fg-3')}>{i + 1}</span>
                  <span className="min-w-0 flex-1 leading-relaxed break-words">
                    <Linkify text={o} />
                  </span>
                  {i === ri && (
                    <Tip content={rec !== o ? rec : undefined}>
                      <span className="shrink-0">
                        <Badge tone="accent" icon={<Sparkles className="size-3" />}>
                          {t.decision.recommended}
                        </Badge>
                      </span>
                    </Tip>
                  )}
                </div>
              )
            })}
            <button
              role="radio"
              aria-checked={draft.choice === 'other'}
              onClick={() => choose('other')}
              className={cx(
                'flex w-full items-center gap-3 rounded-xl border border-dashed px-3 py-2.5 text-left text-sm transition-[background,border]',
                draft.choice === 'other' ? 'border-accent bg-accent-soft text-fg' : 'border-line-strong text-fg-2 hover:bg-hover hover:text-fg',
              )}
            >
              <span className={cx('flex size-5 shrink-0 items-center justify-center rounded-full border', draft.choice === 'other' ? 'border-accent bg-accent text-accent-fg' : 'border-line-strong text-fg-3')}>
                <PenLine className="size-3" />
              </span>
              {t.decision.other}
            </button>
          </div>
        )}

        {rec && ri < 0 && (
          <div className="flex items-start gap-2.5 rounded-xl bg-accent-soft/60 px-3 py-2.5 text-sm">
            <Sparkles className="mt-0.5 size-4 shrink-0 text-accent" />
            <div className="min-w-0 flex-1 leading-relaxed break-words text-fg-2">
              <Linkify text={rec} />
            </div>
            {options.length === 0 && !approval && (
              <Button size="sm" variant="soft" onClick={() => setDraft(d.code, { note: rec })}>
                {t.decision.useRecommendation}
              </Button>
            )}
          </div>
        )}

    </>
  )
  const foot = (
    <>
        {deviates && !sendingAt && (
          <Input
            value={draft.reason ?? ''}
            maxLength={500}
            placeholder={t.decision.reasonPlaceholder}
            aria-label={t.decision.reasonPlaceholder}
            onChange={(e) => setDraft(d.code, { reason: e.target.value })}
          />
        )}

        {pendE && pendE.phase !== 'wait' ? (
          <PendingBar k={decKey(d.code)} />
        ) : (
          <Verdict
            pendingKey={decKey(d.code)}
            mode={approval ? 'verdict' : 'answer'}
            scene={scene}
            stack={free || drawer}
            size={drawer ? 'md' : undefined}
            noteRef={noteRef}
            note={draft.note}
            onNote={(v) => setDraft(d.code, { note: v })}
            files={draft.files ?? []}
            onFiles={(f) => setDraft(d.code, { files: f })}
            incoming={incoming}
            onIncoming={() => setIncoming([])}
            draft={dr}
            draftEmpty={DEC_CLEAR}
            placeholder={free ? t.decision.freePlaceholder : undefined}
            minRows={free ? 3 : 1}
            canPass={approval && !multi ? true : !!answer}
            onPass={submit}
            onBack={approval ? back : undefined}
            backNoteOptional={approval && !multi}
            extra={
              <div className={cx('flex items-center gap-1', !free && 'w-full sm:w-auto')}>
                <Button size="sm" variant="ghost" className="text-fg-3 hover:text-danger" onClick={closeIt}>
                  {t.decision.closeIt}
                </Button>
                {options.length > 0 && !multi && !approval && (
                  <Tip content={t.decision.keyTip}>
                    <span className="hidden text-fg-3 pc:inline-flex" aria-label={t.decision.keyTip}>
                      <Keyboard className="size-4" />
                    </span>
                  </Tip>
                )}
                {(free || drawer) && <DraftHint h={dr} className="ml-1" />}
              </div>
            }
          />
        )}
    </>
  )
  return (
    <AnnotateTarget.Provider
      value={(f) => {
        setIncoming((x) => [...x, f])
      }}
    >
    <div
      ref={box}
      tabIndex={-1}
      onKeyDown={onKey}
      onClick={(e) => e.stopPropagation()}
      className={cx(
        'group relative outline-none',
        drawer ? 'flex min-h-0 flex-1 flex-col' : 'overflow-hidden rounded-2xl border bg-surface transition-[box-shadow,border] focus-within:shadow-pop',
        !drawer && (answer && !sendingAt ? 'border-accent/50' : 'border-line'),
        !embedded && !drawer && 'shadow-card',
      )}
    >
      {drawer ? (
        <>
          <div className="min-h-0 flex-1 space-y-3 overflow-y-auto overscroll-contain bg-bg/40 px-4 py-5 sm:px-5">
            {body}
          </div>
          <footer data-composer="" className="shrink-0 space-y-2.5 border-t border-line bg-surface px-4 pt-3 pb-[max(0.875rem,var(--safe-b))] sm:px-5">
            {foot}
          </footer>
        </>
      ) : (
        <div className={cx('space-y-3', embedded ? 'p-3.5 sm:p-4' : 'p-4 sm:p-5')}>
        {body}
        {foot}
        </div>
      )}
      <Seal k={decKey(d.code)} />
    </div>
    </AnnotateTarget.Provider>
  )
}

// OrphanCard：已答复但提问会话已结束，需要转交或关闭（D15）。
export function OrphanCard({ d, sessions }: { d: Decision; sessions: Session[] }) {
  const now = useNow()
  const { reassign, closeDecision } = useActions()
  const [busy, wrap] = useBusy()
  const active = sessions.filter((s) => s.state !== 'ended' && s.state !== 'lost' && s.key !== d.session_key)
  return (
    <Card className="flex h-full flex-col gap-3 p-4">
      <Source d={d} now={now} />
      <div className="text-[15px] font-semibold text-fg">
        <Linkify text={titleOf(d)} />
      </div>
      <AnswerBlock d={d} />
      <div className="mt-auto flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs text-fg-3">{t.decision.orphan}</span>
        <div className="flex gap-2">
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => wrap(async () => (await closeDecision(d.code)) && toast(t.decision.closed))}>
            {t.decision.closeIt}
          </Button>
          <Menu
            width="w-80"
            trigger={
              <Button size="sm" variant="primary" icon={<ArrowRightLeft className="size-3.5" />} disabled={busy || !active.length}>
                {active.length ? t.decision.reassign : t.decision.noActive}
              </Button>
            }
            items={targetItems(sessions, d.project_id, (s) => void wrap(async () => (await reassign(d.code, s.key)) && toast.success(t.decision.reassigned)), { exclude: d.session_key ?? undefined })}
          />
        </div>
      </div>
    </Card>
  )
}

export function AnswerBlock({ d }: { d: Decision }) {
  return (
    <div className="space-y-2 rounded-xl border border-line bg-surface-2 px-3 py-2.5">
      <div>
        <div className="text-xs font-medium text-fg-3">{d.kind === 'feedback' ? t.review.history : d.kind === 'note' ? t.timeline.note : d.kind === 'assign' ? t.assign.timeline : t.decision.answer}</div>
        <div className="mt-0.5 text-sm leading-relaxed break-words whitespace-pre-wrap text-fg">
          <Linkify text={d.answer} />
        </div>
      </div>
      {d.answer_reason && (
        <div>
          <div className="text-xs font-medium text-fg-3">{t.decision.reasonLabel}</div>
          <div className="mt-0.5 text-sm leading-relaxed break-words text-fg-2">
            <Linkify text={d.answer_reason} />
          </div>
        </div>
      )}
      <Thumbs files={d.answer_files} size="sm" />
    </div>
  )
}

// PointsAnswerSummary：结构化多点决策在 DecisionRow / DecisionPeek 中的整条结论与附言（逐点选项与逐点附言已由 DecisionOutcome 展示）。
function PointsAnswerSummary({ d }: { d: Decision }) {
  const ok = d.status !== 'closed' ? approvedOf(d) : undefined
  const note = answerNote(d)
  if (ok === undefined && !note && !d.answer_reason && !d.answer_files?.length) return null
  return (
    <div className="space-y-2 rounded-xl border border-line bg-surface-2 px-3 py-2.5">
      {ok !== undefined && (
        <div>
          <Badge tone={ok ? 'run' : 'danger'}>{t.decision.verdict[ok ? 'approved' : 'rejected']}</Badge>
        </div>
      )}
      {note && (
        <div>
          <div className="text-xs font-medium text-fg-3">{t.decision.noteLabel}</div>
          <div className="mt-0.5 text-sm leading-relaxed break-words whitespace-pre-wrap text-fg">
            <Linkify text={note} />
          </div>
        </div>
      )}
      {d.answer_reason && (
        <div>
          <div className="text-xs font-medium text-fg-3">{t.decision.reasonLabel}</div>
          <div className="mt-0.5 text-sm leading-relaxed break-words text-fg-2">
            <Linkify text={d.answer_reason} />
          </div>
        </div>
      )}
      <Thumbs files={d.answer_files} size="sm" />
    </div>
  )
}

// DecisionRow：决策记录里的一行，点击展开。
export function DecisionRow({ d }: { d: Decision }) {
  const now = useNow()
  const { resendDecision } = useActions()
  const [open, setOpen] = useState(false)
  const tone = d.status === 'delivered' ? 'run' : d.status === 'answered' ? 'reply' : d.status === 'pending' ? 'wait' : 'neutral'
  const when = d.status === 'delivered' ? t.decision.deliveredAt(relTime(d.delivered_at, now)) : d.status === 'answered' ? t.decision.answeredAt(relTime(d.answered_at, now)) : relTime(d.created_at, now)
  const structuredPts = hasStructuredPointsAnswer(d)
  return (
    <div className="border-b border-line last:border-0">
      <div
        role="button"
        tabIndex={0}
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && (e.preventDefault(), setOpen(!open))}
        className="flex w-full cursor-pointer items-center gap-3 px-3.5 py-2.5 text-left outline-none hover:bg-hover/60 focus-visible:bg-hover/60"
      >
        <span className="w-[68px] shrink-0">
          <RefChip code={d.code} status={d.status} link={false} />
        </span>
        <span className="min-w-0 flex-1">
          <Tip truncated content={titleOf(d)}>
            <span className="block truncate text-sm text-fg">
              <Linkify text={titleOf(d)} />
            </span>
          </Tip>
          {d.answer && (
            <Tip truncated content={d.answer}>
              <span className="block truncate text-[13px] text-fg-3">
                <Linkify text={d.answer} />
              </span>
            </Tip>
          )}
        </span>
        {d.proxy_by && !d.overridden_at && <RoleTag role="aide" />}
        <Tip content={when}>
          <span>
            <Badge tone={tone}>{t.decision.status[d.status]}</Badge>
          </span>
        </Tip>
      </div>
      {open && (
        <div className="rise space-y-3 px-3.5 pb-3.5 sm:pl-[60px]">
          {titleOf(d) !== bareQuestion(d) && (
            <p className="text-sm text-fg-2">
              <Linkify text={d.question} />
            </p>
          )}
          {d.context && <Context text={d.context} />}
          <BlockList blocks={d.blocks} />
          {!!d.points?.length && <DecisionOutcome d={d} />}
          {d.proxy_by ? <ProxyNote d={d} /> : structuredPts ? <PointsAnswerSummary d={d} /> : d.answer && <AnswerBlock d={d} />}
          {d.kind === 'decision' && <DecisionChain code={d.code} />}
          <div className="flex items-center justify-between text-xs text-fg-3">
            <span>{when}</span>
            {d.status === 'delivered' && (
              <Button size="sm" variant="ghost" icon={<RotateCcw className="size-3.5" />} onClick={async () => (await resendDecision(d.code)) && toast(t.decision.resent)}>
                {t.decision.resend}
              </Button>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

export { answerNote, DecisionOutcome }

// DecisionPeek：只读决策详情——用于引用预览纸（R-196）与历史决策抽屉（R-432）。
// 展示完整问答、提问方、背景与附件 / 原型、表达块、多点选择 / 选项、代答记录、作废 / 关闭说明与后果链。
export function DecisionPeek({ d, inDrawer, onAnswer }: { d: Decision; inDrawer?: boolean; onAnswer?: () => void }) {
  const now = useNow()
  const opts = d.options ?? []
  const rec = recOf(d)
  const picked = pickedOf(d)
  const ok = !d.proxy_by && !d.voided && !d.timed_out && d.status !== 'closed' ? approvedOf(d) : undefined
  const tone = d.status === 'delivered' ? 'run' : d.status === 'answered' ? 'reply' : d.status === 'pending' ? 'wait' : 'neutral'
  const ctxImgs = (d.context_files ?? []).filter((f) => isImage(f.mime))
  const ctxOther = (d.context_files ?? []).filter((f) => !isImage(f.mime))
  const optProto = (i: number) => d.option_prototypes?.[i]?.[0]
  const hasVisualOpt = (d.option_files ?? []).some((f) => f?.length) || (d.option_prototypes ?? []).some((p) => p?.length)
  const showOptions = opts.length > 0 && !d.points?.length && (!d.approval || hasVisualOpt)
  const stamp = d.answered_at || d.created_at
  const statusReq = isStatusReq(d)
  const askerKey = d.origin_session || d.session_key || ''
  const structuredPts = hasStructuredPointsAnswer(d)
  return (
    <div className="space-y-3.5">
      <div className="flex flex-wrap items-center gap-2 text-xs text-fg-3">
        {!inDrawer && <RefChip code={d.code} status={d.status} link={false} />}
        <Badge tone={tone}>{t.decision.status[d.status]}</Badge>
        {d.voided && <Badge tone="neutral">{t.ask.status.voided}</Badge>}
        {ok !== undefined && <Badge tone={ok ? 'run' : 'danger'}>{t.decision.verdict[ok ? 'approved' : 'rejected']}</Badge>}
        {d.requirement_code && <RefChip code={d.requirement_code} title={d.requirement_title} label="title" />}
        {d.plan_code && <RefChip code={d.plan_code} label="title" />}
        <Tip content={absTime(stamp)}>
          <span className="ml-auto tabular">{relTime(stamp, now)}</span>
        </Tip>
      </div>

      {(askerKey || d.project_name || d.from_decision) && (
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-3">
          {askerKey && <Who actor="agent" session={askerKey} role={d.from_role} title={d.by_title} className="max-w-[18em]" />}
          {d.project_name && (
            <span className="inline-flex items-center gap-1">
              <ProjGlyph />
              {d.project_name}
            </span>
          )}
          {d.from_decision && (
            <span className="inline-flex items-center gap-1">
              <span className={d.overturns ? 'text-danger' : ''}>{d.overturns ? t.chain.overturnsFrom : t.chain.follows}</span>
              <RefChip code={d.from_decision} label="title" />
            </span>
          )}
        </div>
      )}

      <div className="space-y-1.5">
        <h3 className="font-display text-[17px] leading-snug font-semibold text-fg">
          <Linkify text={titleOf(d)} />
        </h3>
        {titleOf(d) !== bareQuestion(d) && (
          <p className="text-sm leading-relaxed break-words text-fg-2">
            <Linkify text={d.question} />
          </p>
        )}
      </div>

      {statusReq ? (
        <StatusReqNote d={d} />
      ) : isWorkingStyleReq(d) ? (
        <WorkingStyleReqNote d={d} />
      ) : isToolPermReq(d) ? (
        <>
          {d.timed_out && (
            <div className="flex items-start gap-2 rounded-xl border border-line bg-sunken/70 px-3 py-2.5 text-[13px] text-fg-2">
              <Timer className="mt-0.5 size-4 shrink-0 text-fg-3" />
              <span>{t.projects.evTimeout(d.code)}</span>
            </div>
          )}
          <ToolPermReqNote d={d} now={now} />
        </>
      ) : (
        <>
          {d.voided && <VoidedNote d={d} />}
          {d.timed_out && (
            <div className="flex items-start gap-2 rounded-xl border border-line bg-sunken/70 px-3 py-2.5 text-[13px] text-fg-2">
              <Timer className="mt-0.5 size-4 shrink-0 text-fg-3" />
              <span>{t.projects.evTimeout(d.code)}</span>
            </div>
          )}
          {d.summary?.length ? (
            <PlanSummary lines={d.summary} full={d.context ? <Context text={d.context} expanded /> : undefined} />
          ) : (
            d.context && <Context text={d.context} expanded={inDrawer} />
          )}
        </>
      )}

      <BlockList blocks={d.blocks} />
      {!!ctxImgs.length && (
        <div className={cx('grid gap-2.5', ctxImgs.length > 1 && 'grid-cols-2')}>
          {ctxImgs.map((f) => (
            <div key={f.id} className="group/ctx relative overflow-hidden rounded-xl border border-line bg-sunken">
              <ThumbImg id={f.id} alt={f.name} loading="lazy" className="max-h-[360px] w-full object-cover object-top" />
              <span className="absolute top-2 right-2 opacity-0 transition group-hover/ctx:opacity-100 pointer-coarse:opacity-100">
                <ZoomButton f={f} group={ctxImgs} />
              </span>
            </div>
          ))}
        </div>
      )}
      {ctxOther.length > 0 && <Thumbs files={ctxOther} />}
      <ProtoList ps={d.prototypes} />

      {!!d.points?.length && <DecisionOutcome d={d} />}

      {showOptions && (
        <ol className="space-y-1.5">
          {opts.map((o, i) => {
            const on = picked.has(i)
            const imgs = d.option_files?.[i] ?? []
            const pr = optProto(i)
            return (
              <li key={i} className={cx('overflow-hidden rounded-xl border text-sm leading-relaxed', on ? 'border-accent/50 bg-accent-soft/50 text-fg' : 'border-line bg-surface text-fg-2')}>
                {pr ? (
                  <ProtoOpen p={pr} className="border-b border-line">
                    <ProtoCover p={pr} className="aspect-[16/10]" />
                  </ProtoOpen>
                ) : (
                  imgs.length > 0 && (
                    <div className="border-b border-line bg-sunken/40 p-2">
                      <Thumbs files={imgs} size="sm" />
                    </div>
                  )
                )}
                <div className="flex items-start gap-2.5 px-3 py-2">
                  <span className={cx('mt-[3px] flex size-4 shrink-0 items-center justify-center rounded-full border text-[10px] font-semibold tabular', on ? 'border-accent bg-accent text-accent-fg' : 'border-line-strong text-fg-3')}>
                    {on ? <Check className="size-2.5" strokeWidth={3} /> : i + 1}
                  </span>
                  <span className="min-w-0 flex-1 break-words">
                    <Linkify text={o} />
                  </span>
                  {on && <span className="shrink-0 text-xs font-medium text-accent">{t.decision.picked}</span>}
                  {i === rec && <Badge tone="neutral">{t.decision.recommended}</Badge>}
                </div>
              </li>
            )
          })}
        </ol>
      )}

      {d.recommendation && rec < 0 && (
        <p className="text-sm leading-relaxed text-fg-2">
          <span className="mr-1.5 text-fg-3">{t.decision.recommendation}</span>
          <Linkify text={d.recommendation} />
        </p>
      )}
      {d.status === 'closed' && (d.close_reason || d.closed_by) && (
        <div className="rounded-xl border border-line bg-sunken/70 px-3 py-2.5 text-sm leading-relaxed text-fg-2">
          {d.closed_by && (
            <p>
              <span className="mr-1.5 text-xs font-medium text-fg-3">{t.timeline.withdrawnBy}</span>
              {d.closed_by}
            </p>
          )}
          {d.close_reason && (
            <p>
              <span className="mr-1.5 text-xs font-medium text-fg-3">{t.timeline.withdrawnReason}</span>
              <Linkify text={d.close_reason} />
            </p>
          )}
        </div>
      )}

      {d.proxy_by ? (
        <ProxyNote d={d} />
      ) : structuredPts && !d.voided ? (
        <PointsAnswerSummary d={d} />
      ) : d.answer && !d.voided ? (
        <AnswerBlock d={d} />
      ) : d.status === 'pending' ? (
        onAnswer ? (
          <div>
            <Button size="sm" variant="primary" onClick={onAnswer}>
              {t.desk.decide}
            </Button>
          </div>
        ) : (
          <p className="text-[13px] text-fg-3">{t.peek.pending}</p>
        )
      ) : null}
      {d.kind === 'decision' && <DecisionChain code={d.code} />}

      {inDrawer && (d.delivered_at || d.answered_at) && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-line pt-2.5 text-xs text-fg-3 tabular">
          {d.answered_at && <span>{t.decision.answeredAt(`${absTime(d.answered_at)} `)}</span>}
          {d.delivered_at && <span>{t.decision.deliveredAt(`${absTime(d.delivered_at)} `)}</span>}
        </div>
      )}
    </div>
  )
}
