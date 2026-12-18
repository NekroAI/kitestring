import { createContext, useContext, useMemo, useState, useSyncExternalStore, type ReactNode } from 'react'
import { titleOf } from '../lib/waiting'
import { useNavigate } from 'react-router'
import { useAssets, useDecisions, usePlans, useProjects, useRequirements, useSecrets } from '../api/queries'
import { PeekContext, SideReqContext, useNavReq, useOpenAsk, useOpenDecision, useOpenPlan } from '../app/nav'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { buildDecWindow, isHistoricalDecRef, type DecWindow } from '../lib/refdec'
import { activateRefEvent, assetToRefInfo, discussRefPattern, refKind, refPattern, shortTitle, type RefInfo } from '../lib/refmark'
import { scopedPath } from '../lib/scope'
import { Tip } from './base'

export { discussRefPattern, refKind, refPattern, shortTitle, type RefInfo }

// 印记（R-96）：形状只表示类型（需求 = 折角纸片、计划 = 一根线串起阶段、决策 = 菱形、会话 = 圆、项目 = 页签），
// 颜色只表示状态；编号永远跟着形状出现。全站的需求 / 计划 / 决策编号都走 RefChip，别处不再手写编号样式。
// 引用别的对象时（正文、Markdown、关联、时间线）印记显示「图标 + 短标题 + 小编号」（R-151，D-183 方案 A）；
// 旁边已经写着完整标题的自身编号（列表行、抽屉头、⌘K、盘面卡片）和很窄的会话卡 ReqCount 仍只显示编号。

// 需求状态 → 纸片颜色。草稿、待开始灰，进行中靛蓝，阻塞藤黄，待验收朱砂，已完成石绿，搁置灰。
export const reqTone: Record<string, string> = {
  draft: 'text-fg-3',
  ready: 'text-fg-2',
  in_progress: 'text-accent',
  blocked: 'text-wait',
  review: 'text-reply', // 亮色下与朱砂同色；暗色下朱砂对比度不够 3:1，用更亮的 reply
  done: 'text-run',
  shelved: 'text-idle',
}

// 状态药丸与纸片同色（Tailwind 需要静态可见的类名，不能拼接）。
// dot 只给进度条这类色块用；表示单个需求的状态一律画纸片（ReqGlyph）。
export const statusCls: Record<string, { pill: string; dot: string }> = {
  draft: { pill: 'bg-idle-soft text-fg-3', dot: 'bg-fg-3/60' },
  ready: { pill: 'bg-sunken text-fg-2', dot: 'bg-fg-2/70' },
  in_progress: { pill: 'bg-accent-soft text-accent', dot: 'bg-accent' },
  blocked: { pill: 'bg-wait-soft text-wait', dot: 'bg-wait' },
  review: { pill: 'bg-reply-soft text-reply', dot: 'bg-reply' },
  done: { pill: 'bg-run-soft text-run', dot: 'bg-run' },
  shelved: { pill: 'bg-idle-soft text-idle', dot: 'bg-idle/60' },
}

const planTone: Record<string, string> = { draft: 'text-fg-3', active: 'text-fg-2', done: 'text-run', shelved: 'text-idle' }

const paper = 'M3 1.5h7l3 3v10H3z'
const fold = 'M10 1.5v3h3'

// ReqGlyph：需求纸片。虚线草稿 → 实线待开始 → 装一半进行中（阻塞时上方多一道杠）→ 装满待验收 → 打勾已完成；搁置画斜线。
export function ReqGlyph({ status, className }: { status: string; className?: string }) {
  const body = (() => {
    switch (status) {
      case 'draft':
        return <path d={paper} fill="none" stroke="currentColor" strokeWidth="1.3" strokeDasharray="2 1.6" />
      case 'in_progress':
      case 'blocked':
        return (
          <>
            <path d={paper} fill="none" stroke="currentColor" strokeWidth="1.4" />
            <path d="M3 9h10v5.5H3z" fill="currentColor" />
            {status === 'blocked' ? <path d="M5 6.2h6" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" /> : <path d={fold} fill="none" stroke="currentColor" strokeWidth="1.2" />}
          </>
        )
      case 'review':
        return (
          <>
            <path d={paper} fill="currentColor" />
            <circle cx="8" cy="9.5" r="2.2" fill="var(--surface)" />
          </>
        )
      case 'done':
        return (
          <>
            <path d={paper} fill="currentColor" />
            <path d="M5.4 9.2l1.9 1.9 3.4-3.6" fill="none" stroke="var(--surface)" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" />
          </>
        )
      case 'shelved':
        return (
          <>
            <path d={paper} fill="none" stroke="currentColor" strokeWidth="1.3" />
            <path d="M4 13.5l8-8" stroke="currentColor" strokeWidth="1.3" />
          </>
        )
      default:
        return (
          <>
            <path d={paper} fill="none" stroke="currentColor" strokeWidth="1.4" />
            <path d={fold} fill="none" stroke="currentColor" strokeWidth="1.2" />
          </>
        )
    }
  })()
  return (
    <svg viewBox="0 0 16 16" aria-hidden className={cx('size-3.5 shrink-0', reqTone[status] ?? 'text-fg-2', className)}>
      {body}
    </svg>
  )
}

// PlanGlyph：一根风筝线串起几个阶段。
export function PlanGlyph({ status, className }: { status?: string; className?: string }) {
  return (
    <svg viewBox="0 0 16 16" aria-hidden className={cx('size-3.5 shrink-0', planTone[status ?? ''] ?? 'text-fg-2', className)}>
      <path d="M2 12.5C5 12 7 4 14 3.5" fill="none" stroke="currentColor" strokeWidth="1.3" />
      <rect x="1" y="11" width="3.4" height="3.4" rx=".6" fill="currentColor" />
      <rect x="6.3" y="6.6" width="3.4" height="3.4" rx=".6" fill="currentColor" />
      <rect x="11.6" y="1.8" width="3.4" height="3.4" rx=".6" fill="none" stroke="currentColor" strokeWidth="1.2" />
    </svg>
  )
}

// DecGlyph：菱形加感叹号，和“等你回复”的菱形同一语言。等你作答时朱砂，答完变灰。
export function DecGlyph({ open, className }: { open?: boolean; className?: string }) {
  return (
    <svg viewBox="0 0 16 16" aria-hidden className={cx('size-3.5 shrink-0', open ? 'text-reply' : 'text-fg-3', className)}>
      <path d="M8 1.5l6.5 6.5L8 14.5 1.5 8z" fill="currentColor" />
      <path d="M8 5v3.6" stroke="var(--surface)" strokeWidth="1.6" strokeLinecap="round" />
      <circle cx="8" cy="10.9" r=".95" fill="var(--surface)" />
    </svg>
  )
}

// SecretGlyph：钥匙（R-326 凭据编号 S-x）。生效中靛蓝，其余灰。
export function SecretGlyph({ status, className }: { status?: string; className?: string }) {
  return (
    <svg viewBox="0 0 16 16" aria-hidden className={cx('size-3.5 shrink-0', status === 'active' ? 'text-accent' : 'text-fg-3', className)}>
      <circle cx="5.2" cy="8" r="3.2" fill="none" stroke="currentColor" strokeWidth="1.5" />
      <path d="M8.4 8h6M12.2 8v2.6M14.4 8v2" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  )
}

// AssetGlyph：资源库素材 A-x（R-621）：一张小画框，文档素材画成书页。状态色同素材状态：通过石绿、返工朱砂、待审藤黄。
const assetTone: Record<string, string> = { wip: 'text-fg-2', pending: 'text-wait', approved: 'text-run', rework: 'text-reply' }
export function AssetGlyph({ status, doc, className }: { status?: string; doc?: boolean; className?: string }) {
  return (
    <svg viewBox="0 0 16 16" aria-hidden className={cx('size-3.5 shrink-0', assetTone[status ?? ''] ?? 'text-fg-2', className)}>
      {doc ? (
        <>
          <path d="M3.5 1.8h9v12.4h-9z" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
          <path d="M5.8 5.2h4.4M5.8 8h4.4M5.8 10.8h2.8" stroke="currentColor" strokeWidth="1.3" strokeLinecap="round" />
        </>
      ) : (
        <>
          <rect x="1.8" y="2.5" width="12.4" height="11" rx="1.6" fill="none" stroke="currentColor" strokeWidth="1.4" />
          <circle cx="5.6" cy="6.2" r="1.3" fill="currentColor" />
          <path d="M2.6 12.4l3.6-3.6 2.4 2.2 2-1.8 2.8 3.2" fill="none" stroke="currentColor" strokeWidth="1.3" strokeLinejoin="round" />
        </>
      )}
    </svg>
  )
}

// ProjGlyph：页签。项目只做分组，不抢眼。
export function ProjGlyph({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 16 16" aria-hidden className={cx('size-3.5 shrink-0 text-fg-3', className)}>
      <path d="M1.8 4.2h4.4l1.3 1.6h6.7v8H1.8z" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinejoin="round" />
    </svg>
  )
}

// TurnSeal：“轮到你”朱印，全站唯一的实心朱砂小章。
export function TurnSeal({ className }: { className?: string }) {
  return <span className={cx('inline-flex shrink-0 items-center rounded-[4px] bg-seal px-1.5 py-px text-[11px] leading-[18px] font-semibold whitespace-nowrap text-seal-fg', className)}>{t.nextActor.user}</span>
}

// ReqStatus：状态词药丸，颜色与纸片一致。
export function ReqStatus({ status, className }: { status: string; className?: string }) {
  return <span className={cx('inline-flex shrink-0 items-center rounded-full px-2 py-0.5 text-xs font-medium whitespace-nowrap', statusCls[status]?.pill, className)}>{t.reqStatus[status] ?? status}</span>
}

// ---------- 编号 → 对象 ----------

export const RefIndexContext = createContext<Map<string, RefInfo> | null>(null)
// DecWindowContext（R-432）：/api/decisions 仅返回最近 500 条；满 500 条时，序号小于窗口下限的历史 D-x 仍识别为可点击印记，点开后经单条接口拉取。
const DecWindowContext = createContext<DecWindow | null>(null)
// DeadRefContext（R-281 访客页）：为真时，索引里没有的编号画成虚线框、不能点（不在分享里的内容只显示编号）。
export const DeadRefContext = createContext(false)

// RefIndexProvider：把需求、计划、决策、凭据、素材按编号建一次索引（挂在 Shell），所有印记共用。
export function RefIndexProvider({ children }: { children: ReactNode }) {
  const reqs = useRequirements()
  const plans = usePlans()
  const decs = useDecisions()
  const secrets = useSecrets()
  const assets = useAssets()
  const projects = useProjects()
  const { index, decWindow } = useMemo(() => {
    const m = new Map<string, RefInfo>()
    const projNames = new Map((projects.data?.projects ?? []).map((p) => [p.id, p.name]))
    for (const r of reqs.data ?? [])
      m.set(r.code, {
        kind: 'req',
        code: r.code,
        title: r.title,
        status: r.status,
        turn: r.next_actor === 'user' && r.status !== 'done' && r.status !== 'shelved',
        planCode: r.plan_code || undefined,
        stage: r.stage_seq || undefined,
        project: r.project_name || undefined,
      })
    for (const p of plans.data ?? []) m.set(p.code, { kind: 'plan', code: p.code, title: p.title, status: p.status, turn: false, project: p.project_name || undefined })
    for (const d of decs.data ?? [])
      m.set(d.code, {
        kind: 'dec',
        code: d.code,
        title: titleOf(d),
        status: d.status,
        turn: d.status === 'pending',
        reqCode: d.requirement_code || undefined,
        planCode: d.plan_code || undefined,
        project: d.project_name || undefined,
      })
    for (const x of secrets.data ?? []) if (x.code) m.set(x.code, { kind: 'secret', id: x.id, code: x.code, title: x.name, status: x.status, turn: false, project: x.project_names.join('、') || undefined })
    for (const a of assets.data?.assets ?? []) if (a.code) m.set(a.code, assetToRefInfo(a, projNames.get(a.project_id)))
    return { index: m, decWindow: buildDecWindow((decs.data ?? []).map((d) => d.code)) }
  }, [reqs.data, plans.data, decs.data, secrets.data, assets.data, projects.data])
  return (
    <RefIndexContext.Provider value={index}>
      <DecWindowContext.Provider value={decWindow}>{children}</DecWindowContext.Provider>
    </RefIndexContext.Provider>
  )
}

export function useRefInfo(code: string): RefInfo | undefined {
  return useContext(RefIndexContext)?.get(code)
}

// ---------- 悬停联动 ----------

let lit = ''
const litSubs = new Set<() => void>()
function setLit(code: string) {
  if (lit === code) return
  lit = code
  litSubs.forEach((f) => f())
}
function subscribeLit(f: () => void) {
  litSubs.add(f)
  return () => litSubs.delete(f)
}
function useLit(code: string) {
  return useSyncExternalStore(subscribeLit, () => lit === code)
}

// useOpenRef：点哪个印记都落到同一个地方。在抽屉里（R-196）交给左边那张纸；否则需求开需求抽屉，计划开计划抽屉，
// 待答的决策开审批抽屉，历史决策在右侧抽屉打开完整详情（R-432）。
export function useOpenRef() {
  const peek = useContext(PeekContext)
  const side = useContext(SideReqContext)
  const go = useGoRef()
  return (code: string) => {
    if (refKind(code) === 'secret') return go(code) // 凭据没有纸，直接开凭据页详情
    if (peek) return peek(code)
    if (side && refKind(code) === 'req') return side(code)
    go(code)
  }
}

// useGoRef：直接切过去（不经过左边那张纸）；back 是原来那个抽屉，新抽屉顶上出现「‹ 返回」（R-196「在这里打开」）。
export function useGoRef() {
  const openReq = useNavReq()
  const openPlan = useOpenPlan()
  const openDecision = useOpenDecision()
  const nav = useNavigate()
  const openAsk = useOpenAsk()
  const index = useContext(RefIndexContext)
  return (code: string, back?: string) => {
    const kind = refKind(code)
    if (kind === 'req') return openReq(code, back)
    if (kind === 'plan') return openPlan(code, back)
    if (kind === 'secret') return nav(`/secrets?k=${index?.get(code)?.id ?? code}`)
    if (kind === 'asset') {
      const pid = index?.get(code)?.projectId
      return nav(pid ? scopedPath({ kind: 'project', id: pid }, 'assets', `asset=${encodeURIComponent(code)}`) : `/assets?asset=${encodeURIComponent(code)}`)
    } // 素材（R-621、R-699）：抽屉内走 RefPeek，别处或「在资源库打开」落到资源库
    const d = index?.get(code)
    // 还在等你答的决策点开审批抽屉（R-177）；挂在待验收需求上的，落到那件验收
    if (d?.status === 'pending') return openAsk(d.reqCode && index?.get(d.reqCode)?.status === 'review' ? `r:${d.reqCode}` : `d:${code}`, back)
    // 历史决策（含超出最近 500 条索引窗口的早期决策）统一在右侧抽屉打开详情（R-432）
    if (kind === 'dec') return openDecision(code, back)
    nav('/')
  }
}

// RefGlyph：按编号画出对应形状（状态取自索引，可用 status 覆盖）。
export function RefGlyph({ code, status, className }: { code: string; status?: string; className?: string }) {
  const info = useRefInfo(code)
  const kind = refKind(code)
  const st = status ?? info?.status ?? ''
  if (kind === 'plan') return <PlanGlyph status={st} className={className} />
  if (kind === 'secret') return <SecretGlyph status={st} className={className} />
  if (kind === 'dec') return <DecGlyph open={st === 'pending'} className={className} />
  if (kind === 'asset') return <AssetGlyph status={st} doc={info?.doc} className={className} />
  return <ReqGlyph status={st} className={className} />
}

type ChipProps = {
  code: string
  size?: 'inline' | 'row' | 'card'
  status?: string // 调用方手里已有最新状态时传入（例如计划里的需求行）
  title?: string
  suffix?: ReactNode // 编号后面紧跟的补充（如“阶段 2”）
  hint?: string // 悬停提示里补一句
  turn?: boolean // 默认按数据判断
  showStatus?: boolean // row / card 是否带状态词
  link?: boolean // false：只展示，不可点
  onOpen?: (code: string) => void
  className?: string
  label?: 'code' | 'title' // title：图标 + 短标题 + 缩小变淡的编号（引用别的对象时用，R-151）；code：图标 + 编号
  flow?: boolean // 随句子一起折行（R-225）：窄栏里印记不再整块挤到下一行、把一句话切成几段
}

// RefChip：一个对象，三种尺寸，同一套零件。
// inline：印记 + 编号（或短标题 + 小编号），放在句子、会话卡、通知里；row：再加标题、状态词、朱印；card：一张小卡。
export function RefChip({ code, size = 'inline', status, title, suffix, hint, turn, showStatus, link = true, onOpen, className, label = 'code', flow }: ChipProps) {
  const info = useRefInfo(code)
  const open = useOpenRef()
  const on = useLit(code)
  const [count, setCount] = useState(1)
  const dead = useContext(DeadRefContext)
  if (dead && !info) return <DeadRef code={code} />
  const st = status ?? info?.status ?? ''
  const name = title ?? info?.title ?? ''
  const isTurn = turn ?? info?.turn ?? false
  const go = (e: React.SyntheticEvent) => activateRefEvent(e, onOpen ?? open, code)
  const byTitle = label === 'title' && !!name
  const tip = [byTitle ? `${code} ${name}` : name, hint, count > 1 ? t.ref.onPage(count) : ''].filter(Boolean).join(t.common.sep)
  const chip = (
    <span
      data-ref={code}
      role={link ? 'link' : undefined}
      tabIndex={link ? 0 : undefined}
      onClick={link ? go : undefined}
      onKeyDown={link ? (e) => (e.key === 'Enter' || e.key === ' ') && go(e) : undefined}
      onPointerEnter={(e) => {
        if (e.pointerType === 'touch') return
        setCount(document.querySelectorAll(`.ref-chip[data-ref="${code}"]`).length)
        setLit(code)
      }}
      onPointerLeave={() => setLit('')}
      onFocus={() => {
        setCount(document.querySelectorAll(`.ref-chip[data-ref="${code}"]`).length)
        setLit(code)
      }}
      onBlur={() => setLit('')}
      className={cx(
        'ref-chip rounded-md border border-line bg-surface-2 text-fg-2 transition-[background,border-color] outline-none',
        flow ? 'ref-flow' : 'inline-flex max-w-full shrink-0 items-center gap-1 whitespace-nowrap',
        byTitle ? cx('ref-title py-px pr-1.5 pl-1 text-[0.93em] leading-[1.35]', !flow && 'align-[-0.3em]') : cx('py-0 pr-1.5 pl-1 font-mono text-[11px] leading-4 font-semibold', !flow && 'align-[-3px]'),
        link && 'cursor-pointer hover:border-accent hover:bg-[var(--lit)] focus-visible:border-accent focus-visible:bg-[var(--lit)]',
        on && 'lit',
        size === 'inline' && className,
      )}
    >
      <RefGlyph code={code} status={st} />
      {byTitle ? (
        <>
          <span className={cx('font-medium text-fg', !flow && 'min-w-0 truncate')}>{shortTitle(name)}</span>
          {flow && ' '}
          <span className="shrink-0 font-mono text-[0.8em] whitespace-nowrap text-fg-3 dark:text-[max(10.5px,0.8em)]">{code}</span>
        </>
      ) : (
        code
      )}
      {suffix && <span className="inline-flex items-center gap-0.5 font-sans font-medium text-fg-3">{suffix}</span>}
    </span>
  )
  // 只有行内编号小标（只写编号或缩短的标题）悬停给全称；行 / 卡片形态旁边已经写着标题，不再弹（R-186）
  if (size === 'inline') return tip ? <Tip content={tip}>{chip}</Tip> : chip
  const tipped = chip
  const kind = refKind(code)
  const statusEl = showStatus && st && kind === 'req' ? <ReqStatus status={st} /> : null
  if (size === 'row')
    return (
      <span className={cx('flex min-w-0 items-center gap-2', className)}>
        {tipped}
        {name && <span className="min-w-0 flex-1 truncate text-sm text-fg">{name}</span>}
        {statusEl}
        {isTurn && <TurnSeal />}
      </span>
    )
  return (
    <div className={cx('grid gap-2 rounded-xl border border-line bg-surface p-3.5', className)}>
      <div className="flex flex-wrap items-center gap-2">
        {tipped}
        {statusEl}
        {isTurn && <TurnSeal />}
      </div>
      {name && <div className="text-sm font-semibold text-fg">{name}</div>}
      {(info?.planCode || info?.project) && (
        <div className="flex flex-wrap items-center gap-2 text-xs text-fg-3">
          {info?.planCode && <RefChip code={info.planCode} label="title" suffix={info.stage ? t.ref.stage(info.stage) : undefined} />}
          {info?.project && (
            <span className="inline-flex items-center gap-1">
              <ProjGlyph />
              {info.project}
            </span>
          )}
        </div>
      )}
    </div>
  )
}

// ---------- 文本里的编号 ----------

// PlainRefLink：会话正文与时间线里的轻量编号链接（R-905 §11.2）：
// 只把原始编号变为可聚焦链接，不扩写标题、不加文档图标或胶囊；悬停 / 聚焦预览标题与状态，点击或触屏直接查看。
export function PlainRefLink({ code, onOpen }: { code: string; onOpen?: (code: string) => void }) {
  const info = useRefInfo(code)
  const open = useOpenRef()
  const on = useLit(code)
  const go = (e: React.SyntheticEvent) => activateRefEvent(e, onOpen ?? open, code)
  const statusText = info
    ? info.kind === 'req'
      ? (t.reqStatus[info.status] ?? '')
      : info.kind === 'dec'
        ? (t.decision.status[info.status] ?? '')
        : ''
    : ''
  const preview = info ? (
    <div className="space-y-0.5 py-0.5">
      <div className="flex items-center gap-1.5 text-[11px]">
        <RefGlyph code={code} status={info.status} className="!size-3" />
        <span className="font-mono font-semibold">{code}</span>
        {statusText && <span className="opacity-75">{`${t.common.sep}${statusText}`}</span>}
      </div>
      {info.title && <div className="text-[12px] leading-snug font-medium">{info.title}</div>}
      {info.project && <div className="text-[11px] opacity-70">{info.project}</div>}
    </div>
  ) : (
    code
  )
  const linkEl = (
    <span
      data-ref={code}
      data-ref-plain=""
      role="link"
      tabIndex={0}
      aria-label={info?.title ? `${code} ${info.title}` : code}
      onClick={go}
      onKeyDown={(e) => (e.key === 'Enter' || e.key === ' ') && go(e)}
      onPointerEnter={(e) => {
        if (e.pointerType !== 'touch') setLit(code)
      }}
      onPointerLeave={() => setLit('')}
      onFocus={() => setLit(code)}
      onBlur={() => setLit('')}
      className={cx(
        'inline cursor-pointer rounded-[3px] font-mono text-[0.92em] font-medium text-accent underline decoration-accent/45 underline-offset-[3px] transition-colors hover:decoration-accent focus-visible:bg-accent-soft/60 focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:outline-none',
        on && 'bg-accent-soft/45 decoration-accent',
      )}
    >
      {code}
    </span>
  )
  return <Tip content={preview}>{linkEl}</Tip>
}

// RefText：文本里认出的一个编号。索引里有这个对象（或超出最近 500 条决策窗口的早期 D-x，R-432）画成印记，否则原样输出（不误伤）。
// 文本里的编号都是在引用别的对象，默认显示短标题（R-151）；variant="plain" 为会话正文轻量链接（R-905 §11.2）。
export function RefText({ code, label = 'title', flow, variant = 'chip' }: { code: string; label?: 'code' | 'title'; flow?: boolean; variant?: 'chip' | 'plain' }) {
  const info = useRefInfo(code)
  const dead = useContext(DeadRefContext)
  const decWindow = useContext(DecWindowContext)
  if (variant === 'plain') {
    if (info || isHistoricalDecRef(code, decWindow)) return <PlainRefLink code={code} />
    return <>{code}</>
  }
  if (info) return <RefChip code={code} className="mx-0.5" label={label} flow={flow} />
  if (dead) return <DeadRef code={code} />
  if (isHistoricalDecRef(code, decWindow)) return <RefChip code={code} className="mx-0.5" label={label} flow={flow} />
  return <>{code}</>
}

// DeadRef：不在分享里的编号，只显示编号，不能点开。
export function DeadRef({ code }: { code: string }) {
  return <span className="mx-0.5 inline-flex items-center rounded-md border border-dashed border-line-strong px-1.5 align-[-3px] font-mono text-[11px] leading-4 font-semibold whitespace-nowrap text-fg-3">{code}</span>
}

// Linkify：把一段纯文本里的 R-/P-/D- 编号换成印记。
// flow：印记随句子一起折行（窄栏里多行截断的句子用，R-225）。
export function Linkify({ text, label, flow, pattern = refPattern, variant = 'chip' }: { text: string; label?: 'code' | 'title'; flow?: boolean; pattern?: RegExp; variant?: 'chip' | 'plain' }) {
  if (!text) return null
  const parts = text.split(pattern)
  if (parts.length === 1) return <>{text}</>
  return <>{parts.map((p, i) => (i % 2 ? <RefText key={i} code={p} label={label} flow={flow} variant={variant} /> : p))}</>
}

// RefLine：一句动态。窄栏放不下时先截句尾（阶段名、留言），对象的印记收窄标题但不被整个吞掉（R-231：
// 以前整句一起截断，印记放不下时整个对象变成一个省略号，只剩「你通过了 …」）。
export function RefLine({ text, label }: { text: string; label?: 'code' | 'title' }) {
  const parts = text.split(refPattern)
  const last = parts.length - 1
  return (
    <span className="flex min-w-0 items-baseline gap-x-1 overflow-hidden whitespace-nowrap">
      {parts.map((p, i) =>
        i % 2 ? (
          // 印记最窄留「图标 + 编号」的宽度（标题先截），不再缩没、和后面的字叠在一起（R-296）
          <span key={i} className={label === 'code' ? 'flex shrink-0' : 'flex min-w-[5.5em] shrink [&>.ref-chip]:min-w-0 [&>.ref-chip]:shrink [&>.ref-chip]:overflow-hidden'}>
            <RefText code={p} label={label} />
          </span>
        ) : i === last && p.includes('：') ? (
          // 句尾「阶段 2：标题」「：留言内容」——冒号前的（阶段几）一定看全，冒号后的才截
          <span key={i} className="flex min-w-0 shrink-[3]">
            {p.slice(0, p.indexOf('：')).trim() && <span className="shrink-0">{p.slice(0, p.indexOf('：')).trim()}</span>}
            <span className="min-w-[2em] truncate">{p.slice(p.indexOf('：')).trim()}</span>
          </span>
        ) : i === last && i > 0 && p.trim() ? (
          // 印记后面的动词（「提交了证据并提交验收」）：先截印记的标题，实在放不下再截这里
          <span key={i} className="min-w-[2em] shrink-[0.2] truncate">
            {p.trim()}
          </span>
        ) : p.trim() ? (
          <span key={i} className="shrink-0">
            {p.trim()}
          </span>
        ) : null,
      )}
    </span>
  )
}
