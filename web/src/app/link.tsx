import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { Reorder, useDragControls } from 'motion/react'
import { AlertTriangle, Archive, ArrowDown, ArrowDownToLine, ArrowRight, ArrowUp, BellRing, ChevronDown, ChevronRight, Copy, GripVertical, Inbox, KeyRound, Pencil, Plus, Radio, Search, ShieldAlert, Trash2, Unplug } from 'lucide-react'
import { api, errMsg, unwrap } from '../api/client'
import { refreshTopics, useHookEvent, useHookEvents, useHooks, useSettings, type HookEvent, type HookEventType, type HookRule, type HookView } from '../api/queries'
import { t } from '../i18n'
import { absTime, copyText, cx, duration, formatAbs, formatAbsDate, relTime, useNow, usePref } from '../lib/util'
import { fmtSize } from '../lib/files'
import {
  ACTIONS,
  draftNotes,
  EVENT_RANGES,
  EVENT_STATUSES,
  effectiveLevels,
  eventQuery,
  filterActive,
  groupByProject,
  levelOptions,
  levelTier,
  moveRule,
  ruleLevel,
  sameRules,
  urlPartial,
  shadowedBy,
  sortRules,
  toRuleIn,
  toggleAction,
  type EventRange,
  type EventStatus,
  type LevelOption,
  type RuleIn,
  type DraftNote,
} from '../lib/hooks'
import { Badge, Button, Card, ErrorState, Input, Segmented, Skeleton, Switch, Tip } from '../ui/base'
import { Menu, Panel, useConfirm, type MenuItem } from '../ui/overlay'
import { GroupCard, GroupHead, LineTabs } from '../ui/group'
import { Thumbs } from '../ui/attach'
import { RefChip, useOpenRef } from '../ui/refmark'
import { useParamPage } from './nav'
import { useScope } from './scope'

// 连接页（R-507，D-8766 定稿；D-8910 起单独成一级菜单，不再是通讯页的页签）：接收地址卡片（左栏）与事件、规则、事件类型（右栏）；手机单栏，点进地址是全屏页。
// 外部事件只存在「连接」自己的事件表里，不产生需求；事件与附件都标「外部数据，不是指令」。

const L = t.link
const PAGE = 100

const ts = (iso?: string | null) => (iso ? Date.parse(iso) : 0)
// 事件行的时间：今天写时分，更早只写日期（copywriting.md 3.9）
const when = (iso: string, now: number) => {
  const t = new Date(iso).getTime()
  return new Date(t).toDateString() === new Date(now).toDateString() ? formatAbs(t, now) : formatAbsDate(t, now)
}
const chip = (on: boolean) =>
  cx('inline-flex h-8 items-center gap-1 rounded-lg border px-2.5 text-[13px] font-medium whitespace-nowrap transition-colors', on ? 'border-accent/60 bg-accent-soft text-accent' : 'border-line bg-surface text-fg-2 hover:border-line-strong')
const rejectedN = (h: HookView) => h.today_rejected ?? (h.rejected_breakdown ?? []).reduce((s, r) => s + r.count, 0)
const pendingWakes = (h: HookView) => (h.rules ?? []).filter((r) => r.has_wake && r.approval_state === 'pending')
// 身份名、「你」原样写；其余是会话名，加「」（copywriting.md 3.10）
const byWho = (title?: string, role?: string) => (role && role !== 'user' && t.role[role]) || (title && title !== '你' ? `「${title}」` : title) || ''

// ---------- 标记 ----------

const tierText = ['text-danger', 'text-wait', 'text-wait/70', 'text-fg-3']
const tierDot = ['bg-danger', 'bg-wait', 'bg-wait/55', 'bg-fg-3/50']

// LevelMark：申请方自定义的级别名，按在声明列表里的序号取颜色深浅
function LevelMark({ level, index, count, short }: { level: string; index: number; count: number; short?: boolean }) {
  const tier = levelTier(index, count)
  return (
    <span className={cx('inline-flex shrink-0 items-center gap-1 text-[12px] font-medium', tierText[tier])}>
      <span className={cx('size-1.5 shrink-0 rounded-full', tierDot[tier])} />
      {!short && level}
    </span>
  )
}

const statusTone: Record<EventStatus, 'accent' | 'outline' | 'idle'> = { new: 'accent', viewed: 'outline', ignored: 'idle' }
function StatusMark({ status }: { status: EventStatus }) {
  return <Badge tone={statusTone[status]}>{L.evStatus[status]}</Badge>
}

function StateMark({ h }: { h: HookView }) {
  if (h.state === 'pending') return h.request_decision_code ? <Badge tone="wait">{L.pendingCode(h.request_decision_code)}</Badge> : <Badge tone="wait">{L.state.pending}</Badge>
  if (h.state === 'revoked') return <Badge tone="idle">{L.state.revoked}</Badge>
  if (h.state === 'off') return <Badge tone="idle">{L.state.off}</Badge>
  return null
}

// ---------- 接口 ----------

type HooksData = { hooks?: HookView[] | null }
function useHookApi() {
  const qc = useQueryClient()
  const call = async <T,>(fn: () => Promise<T>, what: string) => {
    try {
      const r = await fn()
      refreshTopics(qc, ['hooks'])
      return r
    } catch (e) {
      toast.error(errMsg(e, what), { duration: 8000 })
      refreshTopics(qc, ['hooks'])
      return undefined
    }
  }
  const patchList = (id: string, fn: (h: HookView) => HookView) =>
    qc.setQueriesData<HooksData>({ queryKey: ['hooks', 'list'] }, (d) => (d ? { ...d, hooks: (d.hooks ?? []).map((x) => (x.id === id ? fn(x) : x)) } : d))
  return {
    toggle: async (h: HookView, enabled: boolean) => {
      patchList(h.id, (x) => ({ ...x, state: enabled ? 'on' : 'off' }))
      const r = await call(() => unwrap(api.PATCH('/api/hooks/{id}', { params: { path: { id: h.id } }, body: { enabled } })), L.fail.toggle(h.name, enabled))
      if (r) toast.success(enabled ? L.resumed : L.paused)
    },
    rotate: (h: HookView) => call(() => unwrap(api.POST('/api/hooks/{id}/rotate-secret', { params: { path: { id: h.id } } })), L.fail.rotate(h.name)),
    revoke: (h: HookView) => call(() => unwrap(api.POST('/api/hooks/{id}/revoke', { params: { path: { id: h.id } } })), L.fail.revoke(h.name)),
    setRules: (h: HookView, rules: RuleIn[]) => call(() => unwrap(api.PUT('/api/hooks/{id}/rules', { params: { path: { id: h.id } }, body: { rules } })), L.fail.rules),
    // 改用哪个地址接收（R-622）
    setAddr: async (h: HookView, addr: HookAddr) => {
      const r = await call(() => unwrap(api.PATCH('/api/hooks/{id}', { params: { path: { id: h.id } }, body: { addr } })), L.fail.addr(h.name))
      if (r) toast.success(L.addrSaved(L.addrOpt[addr]))
    },
    setStatus: (ev: HookEvent, status: EventStatus) => call(() => unwrap(api.PATCH('/api/hooks/events/{ref}', { params: { path: { ref: ev.code } }, body: { status } })), L.fail.status(ev.code)),
  }
}

// ---------- 接收地址卡片 ----------
// 平时四行同高；名称和来源名一律完整显示（原则第 13 条，D-8910 验收意见），太长时换行把卡片撑高，不截断。

function AddrCard({ h, now, active, onClick }: { h: HookView; now: number; active?: boolean; onClick: () => void }) {
  const api = useHookApi()
  const last = h.last_event
  const rej = rejectedN(h)
  const pend = pendingWakes(h).length
  const dim = h.state === 'revoked' || h.state === 'off'
  const who = byWho(h.requested_by_title, h.requested_by_role)
  return (
    <div
      role="button"
      tabIndex={0}
      data-hook-card={h.slug}
      aria-pressed={active}
      onClick={onClick}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          onClick()
        }
      }}
      className={cx(
        'flex min-h-[124px] w-full cursor-pointer flex-col gap-1.5 rounded-xl border bg-surface px-3.5 py-3 text-left transition-colors outline-none focus-visible:border-line-strong',
        active ? 'border-accent ring-1 ring-accent/40' : 'border-line hover:border-line-strong',
      )}
    >
      <div className="flex min-w-0 items-start gap-2">
        <span className={cx('mt-[7px] size-2 shrink-0 rounded-full', h.state === 'on' ? 'bg-run' : h.state === 'pending' ? 'bg-wait' : 'bg-fg-3/40')} />
        <span className="min-w-0 flex-1 leading-snug">
          <span className={cx('text-[14.5px] font-semibold break-words', dim ? 'text-fg-3' : 'text-fg')}>{h.name}</span>
          <span className="ml-1.5 font-mono text-[11.5px] [overflow-wrap:anywhere] text-fg-3">{h.slug}</span>
        </span>
        <span className="flex shrink-0 items-center gap-2" onClick={(e) => e.stopPropagation()}>
          <StateMark h={h} />
          {(h.state === 'on' || h.state === 'off') && <Switch checked={h.state === 'on'} onChange={(v) => void api.toggle(h, v)} aria-label={L.receive} />}
        </span>
      </div>
      <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 pl-4 text-[12px] text-fg-3">
        <span className="shrink-0">{L.typesN((h.types ?? []).length)}</span>
        <span>·</span>
        <span className="shrink-0">{L.rulesN((h.rules ?? []).length + 1)}</span>
        {pend > 0 && <span className="shrink-0 font-medium text-wait">· {L.wakePending(pend)}</span>}
        {(h.waiting ?? []).length > 0 && <span className="shrink-0">· {L.waitingN(h.waiting!.length)}</span>}
      </div>
      <div className="flex min-w-0 items-center gap-1.5 pl-4 text-[12.5px]">
        {last ? (
          <>
            <LevelMark level={last.level} index={last.level_index} count={last.level_count} short />
            <Tip content={last.title} truncated>
              <span className={cx('min-w-0 truncate', dim ? 'text-fg-3' : 'text-fg-2')}>{last.title}</span>
            </Tip>
            <span className="ml-auto shrink-0 pl-1 text-[11.5px] text-fg-3 tabular">{relTime(last.last_seen_at, now)}</span>
          </>
        ) : (
          <span className="truncate text-fg-3">{h.state === 'pending' ? L.pendingNote : h.state === 'revoked' ? L.revokedNote(absTime(h.revoked_at)) : L.noEvents}</span>
        )}
      </div>
      {h.state === 'pending' ? (
        <div className="mt-auto pl-4 text-[12px] text-fg-3">{who ? L.requestedBy(who, relTime(h.created_at, now)) : relTime(h.created_at, now)}</div>
      ) : (
        <div className="mt-auto flex items-center gap-3 pl-4 text-[12px] text-fg-3 tabular">
          <span>
            {L.today}
            {L.received} <span className="font-semibold text-fg-2">{h.today_received}</span>
          </span>
          <Tip content={(h.rejected_breakdown ?? []).filter((r) => r.count).map((r) => `${r.reason}：${r.count}`).join('\n') || L.rejectedNone}>
            <span>
              {L.rejected} <span className={cx('font-semibold', rej ? 'text-danger' : 'text-fg-2')}>{rej}</span>
            </span>
          </Tip>
        </div>
      )}
    </div>
  )
}

// ---------- 事件列表 ----------

// 一条事件：固定两行高（原则第 3 条），长标题截断、悬停看全文，详情进抽屉
function EvRow({ e, now, showSrc, onOpen, selected }: { e: HookEvent; now: number; showSrc: boolean; onOpen: () => void; selected?: boolean }) {
  return (
    <div
      role="button"
      tabIndex={0}
      data-hook-event={e.code}
      aria-selected={selected}
      onClick={onOpen}
      onKeyDown={(k) => {
        if (k.key === 'Enter' || k.key === ' ') {
          k.preventDefault()
          onOpen()
        }
      }}
      className={cx(
        'flex h-[60px] min-w-0 cursor-pointer flex-col justify-center gap-1 overflow-hidden border-b border-line/70 px-3 outline-none last:border-b-0 focus-visible:bg-hover/70 sm:px-4',
        selected ? 'bg-accent-soft/75 shadow-[inset_2px_0_0_var(--accent)]' : 'hover:bg-hover/55',
        e.status === 'ignored' && !selected && 'opacity-60',
      )}
    >
      <div className="flex min-w-0 items-center gap-1.5 text-[12px]">
        <span className="min-w-11 shrink-0 whitespace-nowrap text-fg-3 tabular">{when(e.last_seen_at, now)}</span>
        <LevelMark level={e.level} index={e.level_index} count={e.level_count} />
        {showSrc && (
          <Tip content={e.hook_name || e.hook_slug} truncated>
            <span className="min-w-0 shrink truncate font-medium text-fg-2">{e.hook_name || e.hook_slug}</span>
          </Tip>
        )}
        <Tip content={e.event_type} truncated>
          <span className="min-w-0 shrink-[2] truncate font-mono text-[11.5px] text-fg-3">{e.event_type}</span>
        </Tip>
        {e.count > 1 && (
          <Tip content={L.countTip(relTime(e.first_seen_at, now), relTime(e.last_seen_at, now))}>
            <span className="shrink-0 rounded-md bg-sunken px-1.5 text-[11.5px] font-semibold text-fg-2 tabular">×{e.count}</span>
          </Tip>
        )}
        {e.last_woke_at && (
          <Tip content={e.woke_summary || L.woke(relTime(e.last_woke_at, now))}>
            <BellRing className="size-3.5 shrink-0 text-accent" />
          </Tip>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-1.5 pl-1">
          <span className="hidden font-mono text-[11px] text-fg-3 sm:inline">{e.code}</span>
          <StatusMark status={e.status} />
        </span>
      </div>
      <Tip content={<span className="whitespace-pre-wrap">{e.title}</span>} truncated>
        <div className="truncate text-[13.5px] text-fg">{e.title}</div>
      </Tip>
    </div>
  )
}

// 范围内的事件类型（同名取第一个声明），供类型、级别筛选用
function scopeTypes(hooks: HookView[]): HookEventType[] {
  const m = new Map<string, HookEventType>()
  for (const h of hooks) for (const x of h.types ?? []) if (!m.has(x.name)) m.set(x.name, x)
  return [...m.values()]
}
const levelKey = (o: LevelOption | null) => (o ? `${o.gte ? '+' : '='}${o.level}` : '')

function EventList({ hooks, fixed, openEv, selected, desktop, fill }: { hooks: HookView[]; fixed?: HookView; openEv: (e: HookEvent) => void; selected: string | null; desktop: boolean; fill?: boolean }) {
  const now = useNow()
  const sc = useScope()
  const [src, setSrc] = useState('')
  const [type, setType] = useState('')
  const [level, setLevel] = useState<LevelOption | null>(null)
  const [status, setStatus] = useState<EventStatus | ''>('')
  const [range, setRange] = usePref<EventRange>('ks.link.range', 'week')
  const [qIn, setQIn] = useState('')
  const [q, setQ] = useState('')
  const [limit, setLimit] = useState(PAGE)
  useEffect(() => {
    const id = window.setTimeout(() => setQ(qIn), 300)
    return () => window.clearTimeout(id)
  }, [qIn])
  const hookId = fixed?.id || src
  const filter = { hookId, type, level, status, range, q }
  const fkey = JSON.stringify([hookId, type, levelKey(level), status, range, q])
  useEffect(() => setLimit(PAGE), [fkey])
  // 当前时间只取到分钟，避免每次重绘都换查询键
  const minute = Math.floor(now / 60_000) * 60_000
  const query = eventQuery(filter, minute, sc.query, limit)
  const evs = useHookEvents(query)
  const list = evs.data?.events ?? []
  const total = evs.data?.total ?? 0

  const pool = fixed ? [fixed] : src ? hooks.filter((h) => h.id === src) : hooks
  const types = scopeTypes(pool)
  const lvTypes = type ? types.filter((x) => x.name === type) : types
  const srcHook = hooks.find((h) => h.id === src)
  const srcItems: MenuItem[] = [
    { label: L.allSources, checked: !src, onSelect: () => setSrc('') },
    ...hooks.map((h) => ({ label: h.name, hint: sc.scope.kind !== 'project' ? h.project_name : undefined, checked: src === h.id, onSelect: () => setSrc(h.id) })),
  ]
  const typeItems: MenuItem[] = [{ label: L.allTypes, checked: !type, onSelect: () => setType('') }, ...types.map((x) => ({ label: x.name, hint: x.desc, checked: type === x.name, onSelect: () => setType(x.name) }))]
  const lvName = (o: LevelOption) => (o.gte ? L.levelGte(o.level) : o.level)
  const levelItems: MenuItem[] = [
    { label: L.allLevels, checked: !level, onSelect: () => setLevel(null) },
    ...levelOptions(lvTypes).map((o) => ({ label: lvName(o), checked: levelKey(level) === levelKey(o), onSelect: () => setLevel(o) })),
  ]
  const statusItems: MenuItem[] = [{ label: L.allStatus, checked: !status, onSelect: () => setStatus('') }, ...EVENT_STATUSES.map((s) => ({ label: L.evStatus[s], checked: status === s, onSelect: () => setStatus(s) }))]
  const active = filterActive(filter, !!fixed)
  const clear = () => {
    setSrc('')
    setType('')
    setLevel(null)
    setStatus('')
    setQIn('')
    setQ('')
  }

  return (
    <div className={cx('flex min-w-0 flex-col', fill && 'min-h-0 flex-1')}>
      <div className={cx('mb-2.5 flex shrink-0 items-center gap-1.5', desktop ? 'flex-wrap' : 'no-scrollbar -mx-4 overflow-x-auto px-4 pb-0.5 [&>*]:shrink-0')}>
        <Segmented size="sm" value={range} onChange={setRange} options={EVENT_RANGES.map((v) => ({ value: v, label: L.range[v] }))} />
        {!fixed && hooks.length > 1 && (
          <Menu align="start" width="min-w-[220px] max-w-[320px]" trigger={<button className={chip(!!src)}>{srcHook?.name || L.source}<ChevronDown className="size-3.5" /></button>} items={srcItems} />
        )}
        <Menu align="start" width="min-w-[200px] max-w-[320px]" trigger={<button className={chip(!!type)}>{type || L.type}<ChevronDown className="size-3.5" /></button>} items={typeItems} />
        <Menu align="start" trigger={<button className={chip(!!level)}>{level ? lvName(level) : L.level}<ChevronDown className="size-3.5" /></button>} items={levelItems} />
        <Menu align="start" trigger={<button className={chip(!!status)}>{status ? L.evStatus[status] : L.status}<ChevronDown className="size-3.5" /></button>} items={statusItems} />
        <span className={cx('relative w-36', desktop && 'ml-auto')}>
          <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-fg-3" />
          <Input value={qIn} onChange={(e) => setQIn(e.target.value)} placeholder={L.search} aria-label={L.search} className="h-8 pl-8 text-[13px] sm:h-8" />
        </span>
      </div>
      <Card data-hook-events="" className={cx('overflow-hidden p-0 max-pc:rounded-card max-pc:border-0 max-pc:shadow-sh1', fill && 'min-h-0 flex-1 overflow-y-auto overscroll-contain')}>
        {evs.isError ? (
          <div className="p-4">
            <ErrorState error={evs.error} onRetry={() => evs.refetch()} />
          </div>
        ) : !evs.data ? (
          <div className="space-y-2 p-4">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} className="h-10" />
            ))}
          </div>
        ) : list.length === 0 ? (
          <div className="px-4 py-10 text-center text-sm text-fg-3">
            {active ? L.emptyFiltered : L.emptyRange}
            {active && (
              <div className="mt-3">
                <Button size="sm" variant="ghost" onClick={clear}>
                  {L.clear}
                </Button>
              </div>
            )}
          </div>
        ) : (
          <>
            {list.map((e) => (
              <EvRow key={e.id} e={e} now={now} showSrc={!fixed} selected={selected === e.code} onOpen={() => openEv(e)} />
            ))}
            {total > list.length && (
              <div className="flex items-center gap-3 border-t border-line px-4 py-2 text-xs text-fg-3">
                <span className="tabular">{L.shown(list.length, total)}</span>
                <Button size="sm" variant="ghost" className="ml-auto h-7" onClick={() => setLimit(limit + PAGE)} disabled={evs.isFetching}>
                  {L.more}
                </Button>
              </div>
            )}
          </>
        )}
      </Card>
    </div>
  )
}

// ---------- 规则 ----------
// 规则是一条从上往下的流程（D-8910 重做）：左边一根细线串起带序号的节点，每条规则一句话读得通
// 「container_exit · 全部级别 → 唤醒主调度」，动作用印章（唤醒是朱砂印，只存档是墨印）；末尾「其余事件 → 只存档」是流程终点。
// 待批准、被拒的唤醒规则不生效：虚线边、淡一档，下面一行柔和地说明，不用醒目的徽标。编辑就在原处改，拖手柄或上下移调顺序。

const levelText = (r: { level?: string; level_gte?: boolean }) => {
  const lv = ruleLevel(r)
  return lv.kind === 'all' ? L.rules.anyLevel : lv.kind === 'gte' ? L.levelGte(lv.level) : lv.level
}

const isWake = (a: string) => a.startsWith('wake')
const stampBase = 'inline-flex shrink-0 items-center gap-1 rounded-[5px] border font-medium whitespace-nowrap tracking-[0.02em]'
const stampOn = (a: string) => (isWake(a) ? 'border-seal/45 bg-seal/[0.06] text-reply dark:border-reply/40 dark:bg-reply-soft/60' : 'border-line-strong bg-sunken/70 text-fg-2')

// Stamp：动作印章。浏览态只盖选中的；编辑态四个都摆出来，没选的是虚线空框，点一下盖上
function Stamp({ a, on = true, size = 'sm', onClick }: { a: string; on?: boolean; size?: 'sm' | 'md'; onClick?: () => void }) {
  const Icon = isWake(a) ? BellRing : Archive
  const cls = cx(stampBase, size === 'md' ? 'h-7 px-2 text-[12.5px]' : 'h-6 px-1.5 text-[12px]', on ? stampOn(a) : 'border-dashed border-line text-fg-3 hover:border-line-strong hover:text-fg-2')
  const body = (
    <>
      <Icon className="size-3 shrink-0" />
      {L.act[a] ?? a}
    </>
  )
  if (!onClick) return <span className={cls}>{body}</span>
  return (
    <button type="button" aria-pressed={on} onClick={onClick} className={cx(cls, 'transition-colors')}>
      {body}
    </button>
  )
}

// 流程：一根竖线串起各节点；节点有底色，盖住线
const flowList = 'relative space-y-2.5 before:absolute before:top-4 before:bottom-4 before:left-[13px] before:w-px before:bg-line-strong/80'
function Node({ n, dashed, children }: { n?: number; dashed?: boolean; children?: ReactNode }) {
  return (
    <span className={cx('relative z-[1] mt-2 flex size-[27px] shrink-0 items-center justify-center rounded-full border bg-surface font-display text-[13px] text-fg-2 tabular', dashed ? 'border-dashed border-line-strong text-fg-3' : 'border-line-strong')}>
      {children ?? n}
    </span>
  )
}

// 终点：其余事件 → 只存档
function FlowEnd() {
  return (
    <li data-hook-rule-end="" className="flex items-start gap-2 sm:gap-3">
      <span className="relative z-[1] mt-1 flex size-[27px] shrink-0 items-center justify-center rounded-full border border-line-strong bg-sunken">
        <span className="size-2 rounded-[2px] bg-fg-3/70" />
      </span>
      <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 py-1.5 pl-0.5">
        <span className="text-[13.5px] text-fg-2">{L.rules.rest}</span>
        <ArrowRight className="size-3.5 shrink-0 text-fg-3" />
        <Stamp a="archive" />
        <span className="ml-auto text-[12px] text-fg-3">
          {L.rules.endNote}
          {t.common.sep}
          {L.rules.byDefault}
        </span>
      </div>
    </li>
  )
}

function Sentence({ r }: { r: { event_type: string; level?: string; level_gte?: boolean } }) {
  return (
    <>
      <span className={cx('min-w-0 text-[13.5px] break-all', r.event_type === '*' ? 'text-fg-2' : 'font-mono text-fg')}>{r.event_type === '*' ? L.rules.anyType : r.event_type}</span>
      <span className="text-fg-3">·</span>
      <span className="text-[13.5px] text-fg-2">{levelText(r)}</span>
      <ArrowRight className="size-3.5 shrink-0 text-fg-3" />
    </>
  )
}

function Shadowed({ by }: { by: number }) {
  if (by < 0) return null
  return (
    <div className="mt-1.5 flex items-center gap-1 text-[12px] text-wait">
      <AlertTriangle className="size-3.5 shrink-0" />
      {L.rules.shadowed(by + 1)}
    </div>
  )
}

// 一条规则（浏览态）
function RuleStep({ r, i, shadow }: { r: HookRule; i: number; shadow: number }) {
  const st = r.has_wake ? r.approval_state || 'pending' : ''
  const off = st === 'pending' || st === 'rejected'
  const who = byWho(r.created_by_title, r.created_by_role)
  return (
    <li data-hook-rule={i + 1} data-state={st || undefined} className="flex items-start gap-2 sm:gap-3">
      <Node n={i + 1} dashed={off} />
      <div className={cx('min-w-0 flex-1 rounded-xl border px-3.5 py-2.5', off ? 'border-dashed border-line-strong/80 bg-surface/45' : 'border-line bg-surface shadow-sh1')}>
        <div className={cx('flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5', st === 'rejected' && 'opacity-55')}>
          <Sentence r={r} />
          {(r.actions?.length ? r.actions : ['archive']).map((a) => (
            <Stamp key={a} a={a} />
          ))}
        </div>
        <div className="mt-1.5 flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-[12px] text-fg-3">
          {st === 'pending' && (
            <>
              <span className="size-1.5 shrink-0 rounded-full bg-wait" />
              <span className="text-wait">{L.rules.pending}</span>
              <span>{L.rules.pendingNote}</span>
            </>
          )}
          {st === 'rejected' && (
            <>
              <span className="size-1.5 shrink-0 rounded-full bg-fg-3/60" />
              <span className="text-fg-2">{L.rules.rejected}</span>
              <span>{L.rules.rejectedNote}</span>
            </>
          )}
          {st === 'approved' && (
            <>
              <span className="size-1.5 shrink-0 rounded-full bg-run" />
              <span>{L.rules.approved}</span>
            </>
          )}
          {!st && who && <span>{L.rules.configuredBy(who)}</span>}
          {r.decision_code && <RefChip code={r.decision_code} />}
        </div>
        <Shadowed by={shadow} />
      </div>
    </li>
  )
}

type Draft = RuleIn & { key: number }
let draftSeq = 0
const toDraft = (r: HookRule | RuleIn): Draft => ({ ...toRuleIn(r), key: ++draftSeq })

const noteText: Record<DraftNote, string> = { '': '', apply: L.rules.applyOnSave, 'keep-pending': L.rules.keepPending, 'keep-rejected': L.rules.keepRejected }

// 一条规则（编辑态）：句子里的类型、级别就地点开改，印章点一下盖上 / 揭掉；左边手柄拖动，右边上下移、删除
function RuleStepEdit({ r, i, n, types, shadow, note, onChange, onMove, onRemove }: { r: Draft; i: number; n: number; types: HookEventType[]; shadow: number; note: DraftNote; onChange: (r: Draft) => void; onMove: (d: -1 | 1) => void; onRemove: () => void }) {
  const drag = useDragControls()
  const levels = r.event_type === '*' ? [...new Set(types.flatMap((x) => effectiveLevels(x)))] : effectiveLevels(types.find((x) => x.name === r.event_type))
  const typeItems: MenuItem[] = [
    { label: L.rules.anyType, checked: r.event_type === '*', onSelect: () => onChange({ ...r, event_type: '*' }) },
    ...types.map((x) => ({
      label: x.name,
      hint: x.desc,
      checked: r.event_type === x.name,
      onSelect: () => onChange({ ...r, event_type: x.name, ...(r.level && !effectiveLevels(x).includes(r.level) ? { level: '', level_gte: false } : {}) }),
    })),
  ]
  const levelItems: MenuItem[] = [
    { label: L.rules.anyLevel, checked: !r.level, onSelect: () => onChange({ ...r, level: '', level_gte: false }) },
    ...levels.slice(0, -1).map((l) => ({ label: L.levelGte(l), checked: r.level === l && r.level_gte, onSelect: () => onChange({ ...r, level: l, level_gte: true }) })),
    ...levels.map((l) => ({ label: l, checked: r.level === l && !r.level_gte, onSelect: () => onChange({ ...r, level: l, level_gte: false }) })),
  ]
  const pick = 'inline-flex h-7 max-w-full items-center gap-1 rounded-md border-b border-dashed border-line-strong px-1.5 text-[13.5px] transition-colors hover:bg-hover data-[state=open]:bg-hover'
  const iconBtn = 'tap flex size-7 items-center justify-center rounded-md text-fg-3 transition-colors hover:bg-hover hover:text-fg disabled:opacity-30 disabled:hover:bg-transparent disabled:hover:text-fg-3'
  return (
    <Reorder.Item
      as="li"
      value={r.key}
      dragListener={false}
      dragControls={drag}
      data-hook-rule-edit={i + 1}
      className="relative flex items-start gap-2 sm:gap-3"
      whileDrag={{ scale: 1.01, zIndex: 5 }}
    >
      <Node n={i + 1} />
      <div className="min-w-0 flex-1 rounded-xl border border-line-strong/80 bg-surface py-2 pr-1.5 pl-1 shadow-sh1">
        <div className="flex min-w-0 items-start gap-1">
          <Tip content={L.rules.drag}>
            <button
              type="button"
              aria-label={L.rules.drag}
              onPointerDown={(e) => drag.start(e)}
              className="mt-0.5 flex h-7 w-5 shrink-0 cursor-grab touch-none items-center justify-center rounded text-fg-3 hover:bg-hover hover:text-fg active:cursor-grabbing"
            >
              <GripVertical className="size-4" />
            </button>
          </Tip>
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-1.5 gap-y-1">
            <Menu align="start" width="min-w-[200px] max-w-[320px]" trigger={<button className={cx(pick, r.event_type === '*' ? 'text-fg-2' : 'font-mono text-fg')}><span className="min-w-0 break-all">{r.event_type === '*' ? L.rules.anyType : r.event_type}</span><ChevronDown className="size-3.5 shrink-0 text-fg-3" /></button>} items={typeItems} />
            <span className="text-fg-3">·</span>
            <Menu align="start" trigger={<button className={cx(pick, 'text-fg-2')}>{levelText(r)}<ChevronDown className="size-3.5 shrink-0 text-fg-3" /></button>} items={levelItems} />
          </div>
          <span className="flex shrink-0 items-center">
            <Tip content={L.rules.up}>
              <button type="button" aria-label={L.rules.up} className={iconBtn} disabled={i === 0} onClick={() => onMove(-1)}>
                <ArrowUp className="size-4" />
              </button>
            </Tip>
            <Tip content={L.rules.down}>
              <button type="button" aria-label={L.rules.down} className={iconBtn} disabled={i === n - 1} onClick={() => onMove(1)}>
                <ArrowDown className="size-4" />
              </button>
            </Tip>
            <Tip content={L.rules.remove}>
              <button type="button" aria-label={L.rules.remove} className={cx(iconBtn, 'hover:text-danger')} onClick={onRemove}>
                <Trash2 className="size-4" />
              </button>
            </Tip>
          </span>
        </div>
        <div className="mt-1.5 flex min-w-0 items-start gap-1.5 pl-6">
          <ArrowRight className="mt-[7px] size-3.5 shrink-0 text-fg-3" />
          <span className="flex flex-wrap gap-1.5">
            {ACTIONS.map((a) => (
              <Stamp key={a} a={a} size="md" on={r.actions.includes(a)} onClick={() => onChange({ ...r, actions: toggleAction(r.actions, a) })} />
            ))}
          </span>
        </div>
        {(note || shadow >= 0) && (
          <div className="pl-6">
            {note && (
              <div className={cx('mt-1.5 flex items-center gap-1.5 pl-1.5 text-[12px]', note === 'keep-pending' ? 'text-wait' : 'text-fg-3')}>
                <span className={cx('size-1.5 shrink-0 rounded-full', note === 'keep-pending' ? 'bg-wait' : note === 'apply' ? 'bg-run' : 'bg-fg-3/60')} />
                {noteText[note]}
              </div>
            )}
            <Shadowed by={shadow} />
          </div>
        )}
      </div>
    </Reorder.Item>
  )
}

function RulesView({ h }: { h: HookView }) {
  const api = useHookApi()
  const rules = useMemo(() => sortRules(h.rules), [h.rules])
  const types = h.types ?? []
  const [edit, setEdit] = useState<Draft[] | null>(null)
  const [busy, setBusy] = useState(false)
  const canEdit = h.state !== 'revoked'
  const save = async () => {
    if (!edit) return
    setBusy(true)
    const r = await api.setRules(h, edit.map(({ key: _k, ...x }) => x))
    setBusy(false)
    if (!r) return
    toast.success(L.rules.saved)
    setEdit(null)
  }
  const head = (right?: ReactNode) => (
    <div className="mb-3 flex min-w-0 flex-wrap items-center gap-2 px-0.5">
      <ArrowDownToLine className="size-3.5 shrink-0 text-fg-3" />
      <span className="min-w-0 flex-1 text-[12.5px] text-fg-3">{L.rules.flow}</span>
      {right}
    </div>
  )
  const note = <p className="mt-4 px-0.5 text-[12.5px] leading-relaxed text-fg-3">{L.rules.note}</p>
  if (edit) {
    const changed = !sameRules(rules, edit)
    const notes = draftNotes(edit, rules)
    return (
      <div data-hook-rules="edit">
        {head()}
        <Reorder.Group as="ol" axis="y" values={edit.map((r) => r.key)} onReorder={(keys: number[]) => setEdit(keys.map((k) => edit.find((x) => x.key === k)!))} className={flowList}>
          {edit.map((r, i) => (
            <RuleStepEdit
              key={r.key}
              r={r}
              i={i}
              n={edit.length}
              types={types}
              shadow={shadowedBy(edit, i, types)}
              note={notes[i]}
              onChange={(x) => setEdit(edit.map((y, j) => (j === i ? x : y)))}
              onMove={(d) => setEdit(moveRule(edit, i, d))}
              onRemove={() => setEdit(edit.filter((_, j) => j !== i))}
            />
          ))}
          <li className="flex items-start gap-2 sm:gap-3">
            <Node dashed>
              <Plus className="size-3.5" />
            </Node>
            <button
              type="button"
              onClick={() => setEdit([...edit, toDraft({ event_type: '*', level: '', level_gte: false, actions: ['archive'] })])}
              className="mt-0.5 flex h-10 min-w-0 flex-1 items-center gap-1.5 rounded-xl border border-dashed border-line-strong px-3.5 text-[13px] text-fg-3 transition-colors hover:border-fg-3 hover:bg-hover/50 hover:text-fg"
            >
              {L.rules.add}
            </button>
          </li>
          <FlowEnd />
        </Reorder.Group>
        <div className="mt-4 flex flex-wrap items-center justify-end gap-2">
          <Button size="sm" onClick={() => setEdit(null)}>
            {t.common.cancel}
          </Button>
          <Button size="sm" variant="primary" disabled={!changed || busy} onClick={() => void save()}>
            {L.rules.save}
          </Button>
        </div>
        {note}
      </div>
    )
  }
  return (
    <div data-hook-rules="view">
      {head(
        canEdit && (
          <Button size="sm" icon={<Pencil className="size-3.5" />} disabled={!types.length} onClick={() => setEdit(rules.map(toDraft))}>
            {L.rules.edit}
          </Button>
        ),
      )}
      <ol className={flowList}>
        {rules.map((r, i) => (
          <RuleStep key={r.id} r={r} i={i} shadow={shadowedBy(rules, i, types)} />
        ))}
        <FlowEnd />
      </ol>
      {note}
    </div>
  )
}

// ---------- 事件类型与接收设置 ----------

function TypesView({ h }: { h: HookView }) {
  const types = h.types ?? []
  const ap = h.attachment_policy
  return (
    <div className="space-y-3">
      <Card className="overflow-hidden p-0">
        {types.length === 0 && <div className="px-4 py-8 text-center text-sm text-fg-3">{L.rules.noTypes}</div>}
        {types.map((x) => {
          const lv = effectiveLevels(x)
          return (
            <div key={x.name} data-hook-type={x.name} className="flex min-h-[56px] flex-col justify-center gap-1 border-b border-line/70 px-4 py-2.5 last:border-b-0">
              <div className="flex min-w-0 items-center gap-3">
                <span className="min-w-0 shrink-0 font-mono text-[13px] break-all text-fg sm:w-40">{x.name}</span>
                <span className="hidden min-w-0 flex-1 text-[13px] text-fg-2 sm:block">{x.desc || <span className="text-fg-3">{L.types.noDesc}</span>}</span>
                <span className="ml-auto shrink-0 text-[12px] text-fg-3">{L.types.keep(x.retention_days || h.event_retention_days)}</span>
              </div>
              {x.desc && <div className="text-[13px] text-fg-2 sm:hidden">{x.desc}</div>}
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 sm:pl-[10.75rem]">
                <span className="text-[12px] text-fg-3">{L.types.levels}</span>
                {lv.map((l, i) => (
                  <LevelMark key={l} level={l} index={i} count={lv.length} />
                ))}
              </div>
            </div>
          )
        })}
      </Card>
      <Card className="p-4">
        <h3 className="mb-2 text-[13px] font-semibold text-fg">{L.types.settings}</h3>
        <dl className="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-3 gap-y-1.5 text-[13px]">
          <dt className="text-fg-3">{L.types.files}</dt>
          <dd className="text-fg-2">{ap?.enabled ? L.types.filesPolicy((ap.allowed_types ?? []).join('、'), fmtSize(ap.max_file_bytes || 5 << 20), fmtSize(ap.max_total_bytes || 20 << 20), ap.max_files || 10) : L.types.filesNone}</dd>
          <dt className="text-fg-3">{L.types.retentionLabel}</dt>
          <dd className="text-fg-2">{L.types.retention(h.event_retention_days, h.file_retention_days)}</dd>
          <dt className="text-fg-3">{L.types.limitsLabel}</dt>
          <dd className="text-fg-2">{L.types.limits(h.rate_limit_per_min, fmtSize(h.body_max_bytes))}</dd>
        </dl>
      </Card>
    </div>
  )
}

// ---------- 接收地址详情 ----------

type HookAddr = 'share' | 'public' | 'accel'

// AddrVia：这个来源用哪个地址接收（R-622）。默认分享地址，可改用对外地址、加速地址；只列设置里填了的，
// 选的地址没填（例如后来清空了）时写明暂用的是哪个。三个地址都能收，改了不影响原来的地址。
function AddrVia({ h }: { h: HookView }) {
  const api = useHookApi()
  const s = useSettings().data
  const cur = (h.addr || 'share') as HookAddr
  const opts: HookAddr[] = ['share', ...(s?.public_url ? (['public'] as const) : []), ...(s?.accel_url ? (['accel'] as const) : [])]
  if (!opts.includes(cur)) opts.push(cur)
  const used = h.addr_used as HookAddr | undefined
  if (opts.length < 2 && (!used || used === cur)) return null
  return (
    <>
      <span className="self-center text-fg-3">
        <Tip content={L.addrViaTip}>
          <span className="cursor-help underline decoration-dotted underline-offset-2">{L.addrVia}</span>
        </Tip>
      </span>
      <span className="flex min-w-0 flex-wrap items-center gap-2" data-hook-addr={cur}>
        <Segmented<HookAddr> size="sm" value={cur} onChange={(v) => v !== cur && void api.setAddr(h, v)} options={opts.map((v) => ({ value: v, label: L.addrOpt[v] }))} />
        {used && used !== cur && <span className="text-[12.5px] text-fg-3">{L.addrFallback(L.addrOpt[cur], L.addrOpt[used])}</span>}
      </span>
    </>
  )
}

function AddrHead({ h, compact, multi }: { h: HookView; compact?: boolean; multi: boolean }) {
  const now = useNow()
  const api = useHookApi()
  const confirm = useConfirm()
  const openRef = useOpenRef()
  const rej = rejectedN(h)
  const grace = h.prev_secret_until && ts(h.prev_secret_until) > now ? h.prev_secret_until : ''
  // 没配访问地址时 Hub 只给 /in/… 相对路径（url_complete=false），不自行补全，提示去设置里配
  const url = h.url || ''
  const partial = urlPartial(h)
  const rotate = async () => {
    if (!(await confirm({ title: L.rotateTitle(h.name), description: L.rotateDesc(h.secret_code || ''), confirmText: L.rotateOk }))) return
    if (await api.rotate(h)) toast.success(L.rotated)
  }
  const revoke = async () => {
    if (!(await confirm({ title: L.revokeTitle(h.name), description: L.revokeDesc, confirmText: L.revokeOk, danger: true }))) return
    if (await api.revoke(h)) toast.success(L.revokedToast)
  }
  return (
    <Card data-hook-head={h.slug} className="mb-3 shrink-0 p-4 max-pc:rounded-card max-pc:border-0 max-pc:shadow-sh1">
      {!compact && (
        <div className="mb-3 flex min-w-0 items-start gap-2">
          <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1">
            <h2 className="min-w-0 text-[17px] leading-snug font-semibold break-words text-fg">{h.name}</h2>
            <span className="min-w-0 font-mono text-[12px] [overflow-wrap:anywhere] text-fg-3">{h.slug}</span>
            {multi && <span className="rounded-md bg-sunken px-1.5 py-0.5 text-[12px] text-fg-2">{h.project_name}</span>}
            <StateMark h={h} />
          </span>
          {(h.state === 'on' || h.state === 'off') && (
            <span className="ml-auto flex shrink-0 items-center gap-2 text-[13px] text-fg-2">
              {L.receive}
              <Switch checked={h.state === 'on'} onChange={(v) => void api.toggle(h, v)} aria-label={L.receive} />
            </span>
          )}
        </div>
      )}
      {h.state === 'pending' ? (
        <div className="flex flex-wrap items-center gap-2 rounded-lg bg-wait-soft px-3 py-2.5 text-[13px] text-wait">
          <AlertTriangle className="size-4 shrink-0" />
          <span className="min-w-0 flex-1">{L.pendingBanner}</span>
          {h.request_decision_code && (
            <Button size="sm" variant="primary" onClick={() => openRef(h.request_decision_code!)}>
              {L.viewDecision}
            </Button>
          )}
        </div>
      ) : (
        <div className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2.5 text-[13px] sm:gap-x-6">
          <span className="text-fg-3">{L.addr}</span>
          <span className="flex min-w-0 items-center gap-1.5">
            <span className={cx('min-w-0 font-mono text-[12.5px] break-all', h.state === 'revoked' ? 'text-fg-3 line-through' : 'text-fg')}>{url}</span>
            {url && !partial && h.state !== 'revoked' && (
              <Tip content={L.copyAddr}>
                <button type="button" aria-label={L.copyAddr} onClick={async () => (await copyText(url)) && toast.success(L.copied)} className="shrink-0 rounded p-1 text-fg-3 hover:bg-hover hover:text-fg">
                  <Copy className="size-3.5" />
                </button>
              </Tip>
            )}
          </span>
          {partial && h.state !== 'revoked' && (
            <>
              <span />
              <span className="text-[12.5px] text-wait">
                {L.urlHint[0]}
                <Link to="/settings?tab=access" className="underline underline-offset-2 hover:text-fg">
                  {L.urlHint[1]}
                </Link>
                {L.urlHint[2]}
              </span>
            </>
          )}
          {h.state !== 'revoked' && <AddrVia h={h} />}
          <span className="text-fg-3">{L.secret}</span>
          <span className="flex min-w-0 flex-wrap items-center gap-1.5 text-fg-2">
            {h.secret_code && <RefChip code={h.secret_code} />}
            {h.secret_rotated_at && <span>{L.secretNote(absTime(h.secret_rotated_at))}</span>}
            {grace && <span className="text-wait">· {L.grace(absTime(grace))}</span>}
          </span>
          {h.state === 'revoked' ? (
            <>
              <span className="text-fg-3">{L.revokedAt}</span>
              <span className="text-fg-2">{absTime(h.revoked_at)}</span>
            </>
          ) : (
            <>
              <span className="text-fg-3">{L.today}</span>
              <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-fg-2 tabular">
                <span>
                  {L.received} <b className="font-semibold text-fg">{h.today_received}</b>
                </span>
                <span>
                  {L.rejected} <b className={cx('font-semibold', rej ? 'text-danger' : 'text-fg')}>{rej}</b>
                </span>
                {(h.rejected_breakdown ?? [])
                  .filter((r) => r.count)
                  .map((r) => (
                    <span key={r.code} className="text-[12px] text-fg-3">
                      {r.reason} {r.count}
                    </span>
                  ))}
              </span>
            </>
          )}
          {(h.waiting ?? []).length > 0 && (
            <>
              <span className="text-fg-3">{L.waiting}</span>
              <span className="flex min-w-0 flex-col gap-1 text-fg-2">
                {h.waiting!.map((w) => (
                  <span key={w.session_key + (w.correlation_id ?? '')} className="min-w-0">
                    {L.waitingOn(w.session_title, w.correlation_id ?? '', duration(w.since, now))}
                  </span>
                ))}
              </span>
            </>
          )}
        </div>
      )}
      {(h.state === 'on' || h.state === 'off') && (
        <div className="mt-3.5 flex flex-wrap items-center gap-2 border-t border-line pt-3">
          <Button size="sm" icon={<KeyRound className="size-3.5" />} onClick={() => void rotate()}>
            {L.rotate}
          </Button>
          <Button size="sm" variant="danger" icon={<Unplug className="size-3.5" />} onClick={() => void revoke()}>
            {L.revoke}
          </Button>
          <span className="ml-auto text-[12px] text-fg-3">{L.rotateHint}</span>
        </div>
      )}
    </Card>
  )
}

type DetailTab = 'ev' | 'rule' | 'type'
function AddrDetail({ h, hooks, openEv, selected, compact, multi, desktop, fill }: { h: HookView; hooks: HookView[]; openEv: (e: HookEvent) => void; selected: string | null; compact?: boolean; multi: boolean; desktop: boolean; fill?: boolean }) {
  const [tab, setTab] = useState<DetailTab>(h.state === 'pending' ? 'type' : 'ev')
  const pend = pendingWakes(h).length
  return (
    <div className={cx('flex min-w-0 flex-col', fill && 'min-h-0 flex-1')}>
      <AddrHead h={h} compact={compact} multi={multi} />
      <LineTabs
        className="mb-3 shrink-0 px-1"
        value={tab}
        onChange={setTab}
        items={[
          { v: 'ev', label: L.tab.ev },
          {
            v: 'rule',
            label: pend ? (
              <span className="flex items-center gap-1">
                {L.tab.rule}
                <span className="size-1.5 rounded-full bg-wait" />
              </span>
            ) : (
              L.tab.rule
            ),
            n: (h.rules ?? []).length + 1,
          },
          { v: 'type', label: L.tab.type, n: (h.types ?? []).length },
        ]}
      />
      {tab === 'ev' && <EventList hooks={hooks} fixed={h} openEv={openEv} selected={selected} desktop={desktop} fill={fill} />}
      {tab !== 'ev' && <div className={cx('min-w-0', fill && 'min-h-0 flex-1 overflow-y-auto overscroll-contain pr-1 pb-1')}>{tab === 'rule' ? <RulesView h={h} /> : <TypesView h={h} />}</div>}
    </div>
  )
}

// ---------- 事件详情抽屉 ----------

function EvDrawer({ code, initial, onClose, desktop }: { code: string | null; initial?: HookEvent; onClose: () => void; desktop: boolean }) {
  const now = useNow()
  const api = useHookApi()
  const q = useHookEvent(code)
  const e = q.data?.event ?? (initial && initial.code === code ? initial : undefined)
  const [busy, setBusy] = useState(false)
  const set = async (s: EventStatus) => {
    if (!e) return
    setBusy(true)
    await api.setStatus(e, s)
    setBusy(false)
  }
  const actions = e && (
    <>
      {e.status === 'new' && (
        <Button size="sm" disabled={busy} onClick={() => void set('viewed')}>
          {L.ev.markViewed}
        </Button>
      )}
      {e.status !== 'ignored' ? (
        <Button size="sm" disabled={busy} onClick={() => void set('ignored')}>
          {L.ev.ignore}
        </Button>
      ) : (
        <Button size="sm" disabled={busy} onClick={() => void set('viewed')}>
          {L.ev.unignore}
        </Button>
      )}
    </>
  )
  const files = e?.files ?? []
  const live = files.filter((f) => !f.expired)
  const gone = files.length - live.length
  const extra = Object.entries(e?.extra ?? {})
  const src = e?.hook_name || e?.hook_slug || ''
  return (
    <Panel open={!!code} onClose={onClose} title={src || code || ''} subtitle={e ? [e.event_type, e.code].join(t.common.sep) : undefined} actions={desktop ? actions : undefined}>
      {!e ? (
        q.isError ? (
          <div className="py-10 text-center text-sm text-fg-3">{L.ev.gone}</div>
        ) : (
          <div className="space-y-3">
            <Skeleton className="h-16" />
            <Skeleton className="h-24" />
          </div>
        )
      ) : (
        <div data-hook-drawer={e.code} className="space-y-4">
          <div className="flex items-start gap-2.5 rounded-xl border border-wait/40 bg-wait-soft px-3.5 py-3 text-[13px] text-wait">
            <ShieldAlert className="mt-0.5 size-4 shrink-0" />
            <div className="min-w-0">
              <div className="font-semibold">{L.ev.external}</div>
              <div className="mt-0.5 text-[12.5px] leading-relaxed opacity-90">{L.ev.externalHint(src)}</div>
            </div>
          </div>
          {/* 完整标题（原则第 13 条）：抽屉顶栏放来源，长标题在这里完整换行显示 */}
          <h2 className="text-[16px] leading-snug font-semibold [overflow-wrap:anywhere] text-fg">{e.title}</h2>
          <div className="flex flex-wrap items-center gap-2">
            <LevelMark level={e.level} index={e.level_index} count={e.level_count} />
            <StatusMark status={e.status} />
            {e.count > 1 && <Badge>{L.merged(e.count)}</Badge>}
            {e.last_woke_at && (
              <Badge tone="accent" icon={<BellRing className="size-3" />}>
                {L.woke(relTime(e.last_woke_at, now))}
              </Badge>
            )}
            {!desktop && <span className="ml-auto flex gap-2">{actions}</span>}
          </div>
          <dl className="grid grid-cols-[5.5rem_minmax(0,1fr)] gap-x-3 gap-y-2 text-[13px]">
            <dt className="text-fg-3">{L.ev.source}</dt>
            <dd className="min-w-0 text-fg">
              {src}
              {e.project_name && <span className="text-fg-3"> · {e.project_name}</span>}
            </dd>
            <dt className="text-fg-3">{L.ev.seen}</dt>
            <dd className="text-fg tabular">
              {absTime(e.first_seen_at)} / {absTime(e.last_seen_at)}
            </dd>
            {e.occurred_at && (
              <>
                <dt className="text-fg-3">{L.ev.occurred}</dt>
                <dd className="text-fg tabular">{absTime(e.occurred_at)}</dd>
              </>
            )}
            {e.dedup_key && (
              <>
                <dt className="text-fg-3">{L.ev.dedup}</dt>
                <dd className="font-mono text-[12.5px] break-all text-fg">{e.dedup_key}</dd>
              </>
            )}
            {e.correlation_id && (
              <>
                <dt className="text-fg-3">{L.ev.corr}</dt>
                <dd className="font-mono text-[12.5px] break-all text-fg">{e.correlation_id}</dd>
              </>
            )}
            {e.source_user && (
              <>
                <dt className="text-fg-3">{L.ev.user}</dt>
                <dd className="font-mono text-[12.5px] break-all text-fg">{e.source_user}</dd>
              </>
            )}
            <dt className="text-fg-3">{L.ev.keep}</dt>
            <dd className="text-fg-2 tabular">{absTime(e.expires_at)}</dd>
          </dl>
          <section>
            <h3 className="mb-1.5 text-[12.5px] font-medium text-fg-3">{L.ev.body}</h3>
            {e.body ? (
              <pre className="rounded-xl border border-line bg-sunken/60 px-3.5 py-3 font-sans text-[13.5px] leading-relaxed [overflow-wrap:anywhere] whitespace-pre-wrap text-fg">{e.body}</pre>
            ) : (
              <div className="text-[13px] text-fg-3">{L.ev.noBody}</div>
            )}
          </section>
          {extra.length > 0 && (
            <section>
              <h3 className="mb-1.5 text-[12.5px] font-medium text-fg-3">{L.ev.extra}</h3>
              <div className="overflow-hidden rounded-xl border border-line">
                {extra.map(([k, v]) => (
                  <div key={k} className="flex gap-3 border-b border-line/70 px-3.5 py-2 text-[13px] last:border-b-0">
                    <span className="w-24 shrink-0 break-all text-fg-3">{k}</span>
                    <span className="min-w-0 font-mono text-[12.5px] break-all whitespace-pre-wrap text-fg">{v}</span>
                  </div>
                ))}
              </div>
            </section>
          )}
          {files.length > 0 && (
            <section>
              <h3 className="mb-1.5 flex items-center gap-2 text-[12.5px] font-medium text-fg-3">
                {L.ev.files}
                <span className="inline-flex items-center gap-1 font-normal text-wait">
                  <ShieldAlert className="size-3" />
                  {L.ev.external}
                </span>
                {e.files_expires_at && live.length > 0 && <span className="ml-auto font-normal">{L.ev.filesKeep(absTime(e.files_expires_at))}</span>}
              </h3>
              <Thumbs files={live} />
              {gone > 0 && <div className="mt-1.5 text-[12.5px] text-fg-3">{L.ev.filesExpired(gone)}</div>}
            </section>
          )}
          {(e.logs ?? []).length > 0 && (
            <section>
              <h3 className="mb-1.5 text-[12.5px] font-medium text-fg-3">{L.ev.logs}</h3>
              <ol className="space-y-1.5">
                {e.logs!.map((l, i) => (
                  <li key={i} className="flex gap-3 text-[13px]">
                    <Tip content={absTime(l.at)}>
                      <span className="w-20 shrink-0 text-fg-3 tabular">{relTime(l.at, now)}</span>
                    </Tip>
                    <span className="min-w-0 text-fg-2">{l.text}</span>
                  </li>
                ))}
              </ol>
            </section>
          )}
        </div>
      )}
    </Panel>
  )
}

// ---------- 空状态 ----------

function EmptyLink() {
  return (
    <Card data-hook-empty="" className="mx-auto mt-2 max-w-2xl p-0">
      <div className="flex flex-col items-center px-6 pt-10 pb-6 text-center">
        <div className="mb-4 flex size-12 items-center justify-center rounded-2xl bg-accent-soft text-accent">
          <Inbox className="size-6" />
        </div>
        <div className="font-display text-base font-semibold text-fg">{L.empty.title}</div>
        <p className="mt-1.5 max-w-md text-sm text-fg-3">{L.empty.hint}</p>
      </div>
      <ol className="space-y-3 border-t border-line px-6 py-5 text-[13.5px] text-fg-2">
        {L.empty.steps.map((s, i) => (
          <li key={i} className="flex gap-3">
            <span className="flex size-6 shrink-0 items-center justify-center rounded-full bg-sunken text-[12px] font-semibold text-fg-2">{i + 1}</span>
            <span className="min-w-0 pt-0.5">{s}</span>
          </li>
        ))}
      </ol>
    </Card>
  )
}

// ---------- 页面主体 ----------

export function LinkBody({ desktop, fillH, setBodyEl }: { desktop: boolean; fillH?: number; setBodyEl?: (el: HTMLDivElement | null) => void }) {
  const now = useNow()
  const sc = useScope()
  const multi = sc.scope.kind !== 'project'
  const hq = useHooks(sc.query)
  const hooks = useMemo(() => hq.data?.hooks ?? [], [hq.data])
  const [params, setParams] = useSearchParams()
  const [addrPage, openAddr, closeAddr] = useParamPage('addr')
  const [evCode, openEvCode, closeEv] = useParamPage('ev')
  const [initial, setInitial] = useState<HookEvent>()
  const [showRevoked, setShowRevoked] = useState(false)
  const openEv = (e: HookEvent) => {
    setInitial(e)
    openEvCode(e.code)
  }
  const sel = desktop ? params.get('addr') || '' : addrPage || ''
  const selHook = hooks.find((h) => h.id === sel || h.slug === sel)
  const setSel = (id: string) =>
    setParams(
      (p) => {
        const n = new URLSearchParams(p)
        if (id) n.set('addr', id)
        else n.delete('addr')
        return n
      },
      { replace: true },
    )

  const live = hooks.filter((h) => h.state !== 'revoked')
  const revoked = hooks.filter((h) => h.state === 'revoked')
  const groups = groupByProject(live)
  const onN = live.filter((h) => h.state === 'on').length
  const pendN = live.filter((h) => h.state === 'pending').length
  const todayAll = hq.data?.today_received ?? live.reduce((s, h) => s + h.today_received, 0)
  const rejAll = hq.data?.today_rejected ?? live.reduce((s, h) => s + rejectedN(h), 0)
  const drawer = <EvDrawer code={evCode} initial={initial} onClose={closeEv} desktop={desktop} />

  if (hq.isError) return <ErrorState error={hq.error} onRetry={() => hq.refetch()} />
  if (!hq.data)
    return (
      <div className="grid gap-2.5 lg:grid-cols-[300px_minmax(0,1fr)]">
        {[0, 1, 2].map((i) => (
          <Skeleton key={i} className="h-[124px] rounded-xl" />
        ))}
      </div>
    )
  if (!hooks.length)
    return (
      <>
        <EmptyLink />
        {drawer}
      </>
    )

  const cards = (pick: (id: string) => void) => (
    <>
      {groups.map((g) => (
        <div key={g.id} className="space-y-2">
          {multi && <div className="px-1 pt-1 text-[12px] font-medium break-words text-fg-3">{g.name}</div>}
          {g.items.map((h) => (
            <AddrCard key={h.id} h={h} now={now} active={desktop && selHook?.id === h.id} onClick={() => pick(h.id)} />
          ))}
        </div>
      ))}
      {revoked.length > 0 && (
        <div className="space-y-2">
          <button type="button" onClick={() => setShowRevoked(!showRevoked)} aria-expanded={showRevoked} className="flex items-center gap-1 px-1 pt-1 text-[12px] font-medium text-fg-3">
            <ChevronRight className={cx('size-3.5 transition-transform', showRevoked && 'rotate-90')} />
            {L.showRevoked(revoked.length)}
          </button>
          {showRevoked && revoked.map((h) => <AddrCard key={h.id} h={h} now={now} active={desktop && selHook?.id === h.id} onClick={() => pick(h.id)} />)}
        </div>
      )}
    </>
  )

  if (!desktop) {
    const all = addrPage === 'all'
    return (
      <div className="space-y-3">
        <GroupHead>
          <span className="font-semibold text-fg-2">{L.addrs}</span>
          <span className="truncate tabular">{L.todaySum(todayAll, rejAll)}</span>
        </GroupHead>
        <GroupCard inset={62}>
          <button type="button" onClick={() => openAddr('all')} className="press flex h-[52px] w-full items-center gap-3 bg-surface px-3.5 text-left active:scale-100">
            <span className="flex size-9 shrink-0 items-center justify-center rounded-[10px] bg-accent-soft text-accent">
              <Radio className="size-[18px]" />
            </span>
            <span className="text-[15px] font-semibold text-fg">{L.allEvents}</span>
            <span className="ml-auto truncate text-meta text-fg-3">{L.addrsHint(onN, pendN)}</span>
            <ChevronRight className="size-4 shrink-0 text-fg-3" />
          </button>
        </GroupCard>
        {cards((id) => openAddr(id))}
        <Panel
          open={!!addrPage && (all || !!selHook)}
          onClose={closeAddr}
          title={all ? L.allEvents : (selHook?.name ?? '')}
          subtitle={all ? L.todaySum(todayAll, rejAll) : selHook ? [selHook.slug, multi ? selHook.project_name : ''].filter(Boolean).join(t.common.sep) : undefined}
          actions={selHook && !all && (selHook.state === 'on' || selHook.state === 'off') ? <HookSwitch h={selHook} /> : undefined}
        >
          {all ? <EventList hooks={live} openEv={openEv} selected={evCode} desktop={false} /> : selHook && <AddrDetail key={selHook.id} h={selHook} hooks={hooks} openEv={openEv} selected={evCode} compact multi={multi} desktop={false} />}
        </Panel>
        {drawer}
      </div>
    )
  }

  const fill = !!fillH
  return (
    <>
      <div ref={setBodyEl} style={fillH ? { height: fillH } : undefined} className={cx('grid min-w-0 gap-5 lg:grid-cols-[300px_minmax(0,1fr)] xl:grid-cols-[360px_minmax(0,1fr)]', fill && 'lg:overflow-hidden')}>
        <section className={cx('flex min-w-0 flex-col', fill && 'min-h-0 overflow-hidden')}>
          <div className="mb-2.5 flex shrink-0 items-center gap-2">
            <h2 className="text-[15px] font-semibold text-fg">{L.addrs}</h2>
            <span className="truncate text-[12.5px] text-fg-3">{L.addrsHint(onN, pendN)}</span>
          </div>
          <div data-hook-list="" className={cx('space-y-2.5', fill && 'min-h-0 flex-1 overflow-y-auto overscroll-contain px-0.5 pt-0.5 pr-1.5 pb-1')}>
            <button
              type="button"
              onClick={() => setSel('')}
              aria-pressed={!selHook}
              className={cx('flex h-11 w-full items-center gap-2 rounded-xl border bg-surface px-3.5 text-left', !selHook ? 'border-accent ring-1 ring-accent/40' : 'border-line hover:border-line-strong')}
            >
              <span className="text-[14px] font-semibold text-fg">{L.allAddrs}</span>
              <span className="ml-auto text-[12px] text-fg-3 tabular">{L.todaySum(todayAll, rejAll)}</span>
            </button>
            {cards(setSel)}
          </div>
        </section>
        <section className={cx('flex min-w-0 flex-col', fill && 'min-h-0 overflow-hidden')}>
          {selHook ? (
            <AddrDetail key={selHook.id} h={selHook} hooks={hooks} openEv={openEv} selected={evCode} multi={multi} desktop fill={fill} />
          ) : (
            <EventList hooks={live} openEv={openEv} selected={evCode} desktop fill={fill} />
          )}
        </section>
      </div>
      {drawer}
    </>
  )
}

function HookSwitch({ h }: { h: HookView }) {
  const api = useHookApi()
  return <Switch checked={h.state === 'on'} onChange={(v) => void api.toggle(h, v)} aria-label={L.receive} />
}

