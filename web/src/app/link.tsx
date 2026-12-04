import { useEffect, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { AlertTriangle, ArrowDown, ArrowUp, BellRing, ChevronDown, ChevronRight, Copy, Inbox, KeyRound, Pencil, Plus, Radio, Search, ShieldAlert, Trash2, Unplug } from 'lucide-react'
import { api, errMsg, unwrap } from '../api/client'
import { refreshTopics, useHookEvent, useHookEvents, useHooks, type HookEvent, type HookEventType, type HookRule, type HookView } from '../api/queries'
import { t } from '../i18n'
import { absTime, copyText, cx, duration, relTime, useNow, usePref } from '../lib/util'
import { fmtSize } from '../lib/files'
import {
  ACTIONS,
  EVENT_RANGES,
  EVENT_STATUSES,
  effectiveLevels,
  eventQuery,
  filterActive,
  groupByProject,
  levelOptions,
  levelTier,
  moveRule,
  ruleEffective,
  ruleLevel,
  sameRules,
  shadowedBy,
  sortRules,
  toRuleIn,
  toggleAction,
  wakeChanged,
  type EventRange,
  type EventStatus,
  type LevelOption,
  type RuleIn,
} from '../lib/hooks'
import { Badge, Button, Card, ErrorState, Input, Segmented, Skeleton, Switch, Tip } from '../ui/base'
import { Menu, Panel, useConfirm, type MenuItem } from '../ui/overlay'
import { GroupCard, GroupHead, LineTabs } from '../ui/group'
import { Thumbs } from '../ui/attach'
import { RefChip, useOpenRef } from '../ui/refmark'
import { useParamPage } from './nav'
import { useScope } from './scope'

// 通讯页「连接」页签（R-507，D-8766 定稿）：接收地址卡片（左栏）与事件、规则、事件类型（右栏）；手机单栏，点进地址是全屏页。
// 外部事件只存在「连接」自己的事件表里，不产生需求；事件与附件都标「外部数据，不是指令」。

const L = t.comms.link
const PAGE = 100

const ts = (iso?: string | null) => (iso ? Date.parse(iso) : 0)
const isToday = (iso: string, now: number) => new Date(iso).toDateString() === new Date(now).toDateString()
const hm = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false })
const md = (iso: string) => new Date(iso).toLocaleDateString(undefined, { month: '2-digit', day: '2-digit' })
const when = (iso: string, now: number) => (isToday(iso, now) ? hm(iso) : md(iso))
const chip = (on: boolean) =>
  cx('inline-flex h-8 items-center gap-1 rounded-lg border px-2.5 text-[13px] font-medium whitespace-nowrap transition-colors', on ? 'border-accent/60 bg-accent-soft text-accent' : 'border-line bg-surface text-fg-2 hover:border-line-strong')
const rejectedN = (h: HookView) => h.today_rejected ?? (h.rejected_breakdown ?? []).reduce((s, r) => s + r.count, 0)
const pendingWakes = (h: HookView) => (h.rules ?? []).filter((r) => r.has_wake && r.approval_state === 'pending')
const absUrl = (u?: string) => (u && u.startsWith('/') ? `${window.location.origin}${u}` : u || '')
const byWho = (title?: string, role?: string) => (role && role !== 'user' && t.role[role]) || title || ''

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
      const r = await call(() => unwrap(api.PATCH('/api/hooks/{id}', { params: { path: { id: h.id } }, body: { enabled } })), L.fail.toggle(h.name))
      if (r) toast.success(enabled ? L.resumed : L.paused)
    },
    rotate: (h: HookView) => call(() => unwrap(api.POST('/api/hooks/{id}/rotate-secret', { params: { path: { id: h.id } } })), L.fail.rotate(h.name)),
    revoke: (h: HookView) => call(() => unwrap(api.POST('/api/hooks/{id}/revoke', { params: { path: { id: h.id } } })), L.fail.revoke(h.name)),
    setRules: (h: HookView, rules: RuleIn[]) => call(() => unwrap(api.PUT('/api/hooks/{id}/rules', { params: { path: { id: h.id } }, body: { rules } })), L.fail.rules),
    setStatus: (ev: HookEvent, status: EventStatus) => call(() => unwrap(api.PATCH('/api/hooks/events/{ref}', { params: { path: { ref: ev.code } }, body: { status } })), L.fail.status(ev.code)),
  }
}

// ---------- 接收地址卡片（固定高度，原则第 3 条） ----------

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
        'flex h-[124px] w-full cursor-pointer flex-col gap-1.5 rounded-xl border bg-surface px-3.5 py-3 text-left transition-colors outline-none focus-visible:border-line-strong',
        active ? 'border-accent ring-1 ring-accent/40' : 'border-line hover:border-line-strong',
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        <span className={cx('size-2 shrink-0 rounded-full', h.state === 'on' ? 'bg-run' : h.state === 'pending' ? 'bg-wait' : 'bg-fg-3/40')} />
        <Tip content={h.name} truncated>
          <span className={cx('min-w-0 truncate text-[14.5px] font-semibold', dim ? 'text-fg-3' : 'text-fg')}>{h.name}</span>
        </Tip>
        <span className="hidden min-w-0 shrink-[2] truncate font-mono text-[11.5px] text-fg-3 sm:inline">{h.slug}</span>
        <span className="ml-auto flex shrink-0 items-center gap-2" onClick={(e) => e.stopPropagation()}>
          <StateMark h={h} />
          {(h.state === 'on' || h.state === 'off') && <Switch checked={h.state === 'on'} onChange={(v) => void api.toggle(h, v)} aria-label={L.receive} />}
        </span>
      </div>
      <div className="flex min-w-0 items-center gap-1.5 overflow-hidden text-[12px] whitespace-nowrap text-fg-3">
        <span className="shrink-0">{L.typesN((h.types ?? []).length)}</span>
        <span>·</span>
        <span className="shrink-0">{L.rulesN((h.rules ?? []).length + 1)}</span>
        {pend > 0 && <span className="shrink-0 font-medium text-wait">· {L.wakePending(pend)}</span>}
        {(h.waiting ?? []).length > 0 && <span className="truncate">· {L.waitingN(h.waiting!.length)}</span>}
      </div>
      <div className="flex min-w-0 items-center gap-1.5 text-[12.5px]">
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
        <div className="mt-auto truncate text-[12px] text-fg-3">{who ? L.requestedBy(who, relTime(h.created_at, now)) : relTime(h.created_at, now)}</div>
      ) : (
        <div className="mt-auto flex items-center gap-3 text-[12px] text-fg-3 tabular">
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
        <span className="w-11 shrink-0 text-fg-3 tabular">{when(e.last_seen_at, now)}</span>
        <LevelMark level={e.level} index={e.level_index} count={e.level_count} />
        {showSrc && <span className="min-w-0 shrink truncate font-medium text-fg-2">{e.hook_name || e.hook_slug}</span>}
        <span className="min-w-0 shrink-[2] truncate font-mono text-[11.5px] text-fg-3">{e.event_type}</span>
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

const levelText = (r: { level?: string; level_gte?: boolean }) => {
  const lv = ruleLevel(r)
  return lv.kind === 'all' ? L.rules.anyLevel : lv.kind === 'gte' ? L.levelGte(lv.level) : lv.level
}

function Actions({ actions }: { actions: string[] | null }) {
  return (
    <span className="flex min-w-0 flex-wrap gap-1">
      {(actions?.length ? actions : ['archive']).map((x) => (
        <Badge key={x} tone={x.startsWith('wake') ? 'accent' : 'neutral'} icon={x.startsWith('wake') ? <BellRing className="size-3" /> : undefined}>
          {L.act[x] ?? x}
        </Badge>
      ))}
    </span>
  )
}

function Approval({ r }: { r: HookRule }) {
  if (!r.has_wake) {
    const who = byWho(r.created_by_title, r.created_by_role)
    return <span className="truncate text-[12px] text-fg-3">{who ? L.rules.configuredBy(who) : ''}</span>
  }
  const st = r.approval_state || 'pending'
  return (
    <span className="flex shrink-0 items-center gap-1.5">
      <Badge tone={st === 'approved' ? 'run' : st === 'rejected' ? 'danger' : 'wait'}>{L.rules[st as 'approved' | 'pending' | 'rejected']}</Badge>
      {r.decision_code && <RefChip code={r.decision_code} />}
    </span>
  )
}

const ruleGrid = 'sm:grid sm:grid-cols-[1.5rem_minmax(0,1.1fr)_minmax(0,0.8fr)_minmax(0,1.4fr)_10rem] sm:items-center sm:gap-3'

function RuleRowView({ r, i, shadow, rest }: { r: HookRule | null; i: number; shadow: number; rest?: boolean }) {
  const dim = r ? !ruleEffective(r) : false
  return (
    <div data-hook-rule={i + 1} className={cx('flex min-h-[52px] flex-col justify-center gap-1.5 border-b border-line/70 px-4 py-2.5 last:border-b-0', ruleGrid)}>
      <span className="hidden text-[12px] text-fg-3 tabular sm:inline">{rest ? '' : i + 1}</span>
      <span className={cx('flex min-w-0 items-center gap-2', dim && 'opacity-60')}>
        <span className="text-[12px] text-fg-3 tabular sm:hidden">{rest ? '' : `${i + 1}.`}</span>
        <span className={cx('truncate text-[13px]', rest || r?.event_type === '*' ? 'text-fg-2' : 'font-mono text-fg')}>{rest ? L.rules.rest : r!.event_type === '*' ? L.rules.anyType : r!.event_type}</span>
        <span className="truncate text-[13px] text-fg-2 sm:hidden">· {rest ? L.rules.anyLevel : levelText(r!)}</span>
      </span>
      <span className={cx('hidden truncate text-[13px] text-fg-2 sm:inline', dim && 'opacity-60')}>{rest ? L.rules.anyLevel : levelText(r!)}</span>
      <span className={cx('flex min-w-0 items-center justify-between gap-2 sm:contents')}>
        <span className={cx('min-w-0', dim && 'opacity-60')}>
          <Actions actions={rest ? ['archive'] : r!.actions} />
        </span>
        <span className="flex min-w-0 justify-end">{rest ? <span className="text-[12px] text-fg-3">{L.rules.byDefault}</span> : <Approval r={r!} />}</span>
      </span>
      {shadow >= 0 && (
        <span className="flex items-center gap-1 text-[12px] text-wait sm:col-span-4 sm:col-start-2">
          <AlertTriangle className="size-3.5 shrink-0" />
          {L.rules.shadowed(shadow + 1)}
        </span>
      )}
    </div>
  )
}

type Draft = RuleIn & { key: number }
let draftSeq = 0
const toDraft = (r: HookRule | RuleIn): Draft => ({ ...toRuleIn(r), key: ++draftSeq })

function RuleRowEdit({ r, i, n, types, shadow, onChange, onMove, onRemove }: { r: Draft; i: number; n: number; types: HookEventType[]; shadow: number; onChange: (r: Draft) => void; onMove: (d: -1 | 1) => void; onRemove: () => void }) {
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
  const iconBtn = 'flex size-7 items-center justify-center rounded-md text-fg-3 transition-colors hover:bg-hover hover:text-fg disabled:opacity-35 disabled:hover:bg-transparent'
  return (
    <div data-hook-rule-edit={i + 1} className="flex flex-col gap-2 border-b border-line/70 px-4 py-3 last:border-b-0">
      <div className="flex min-w-0 flex-wrap items-center gap-1.5">
        <span className="w-5 shrink-0 text-[12px] text-fg-3 tabular">{i + 1}</span>
        <Menu align="start" width="min-w-[200px] max-w-[320px]" trigger={<button className={cx(chip(false), r.event_type !== '*' && 'font-mono')}>{r.event_type === '*' ? L.rules.anyType : r.event_type}<ChevronDown className="size-3.5" /></button>} items={typeItems} />
        <Menu align="start" trigger={<button className={chip(false)}>{levelText(r)}<ChevronDown className="size-3.5" /></button>} items={levelItems} />
        <span className="ml-auto flex items-center">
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
      <div className="flex flex-wrap gap-1.5 pl-[26px]">
        {ACTIONS.map((a) => {
          const on = r.actions.includes(a)
          return (
            <button key={a} type="button" aria-pressed={on} onClick={() => onChange({ ...r, actions: toggleAction(r.actions, a) })} className={cx(chip(on), 'h-7 text-[12.5px]')}>
              {a.startsWith('wake') && <BellRing className="size-3" />}
              {L.act[a]}
            </button>
          )
        })}
      </div>
      {shadow >= 0 && (
        <span className="flex items-center gap-1 pl-[26px] text-[12px] text-wait">
          <AlertTriangle className="size-3.5 shrink-0" />
          {L.rules.shadowed(shadow + 1)}
        </span>
      )}
    </div>
  )
}

function RulesView({ h }: { h: HookView }) {
  const api = useHookApi()
  const rules = useMemo(() => sortRules(h.rules), [h.rules])
  const types = h.types ?? []
  const [edit, setEdit] = useState<Draft[] | null>(null)
  const [busy, setBusy] = useState(false)
  const pend = pendingWakes(h)
  const lock = pend.length > 0 ? L.rules.pendingLock(pend[0].decision_code || '') : ''
  const canEdit = h.state !== 'revoked'
  const save = async () => {
    if (!edit) return
    setBusy(true)
    const r = await api.setRules(h, edit.map(({ key: _k, ...x }) => x))
    setBusy(false)
    if (!r) return
    toast.success(r.decision?.code ? L.rules.submitted(r.decision.code) : L.rules.saved)
    setEdit(null)
  }
  const head = (
    <div className={cx('hidden border-b border-line bg-sunken/60 px-4 py-2 text-[12px] text-fg-3', ruleGrid)}>
      <span />
      <span>{L.rules.type}</span>
      <span>{L.rules.level}</span>
      <span>{L.rules.action}</span>
      <span className="text-right">{L.rules.approval}</span>
    </div>
  )
  if (edit) {
    const changed = !sameRules(rules, edit)
    return (
      <div className="space-y-3">
        <Card className="overflow-hidden p-0">
          {edit.map((r, i) => (
            <RuleRowEdit
              key={r.key}
              r={r}
              i={i}
              n={edit.length}
              types={types}
              shadow={shadowedBy(edit, i, types)}
              onChange={(x) => setEdit(edit.map((y, j) => (j === i ? x : y)))}
              onMove={(d) => setEdit(moveRule(edit, i, d))}
              onRemove={() => setEdit(edit.filter((_, j) => j !== i))}
            />
          ))}
          <RuleRowView r={null} i={edit.length} shadow={-1} rest />
        </Card>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" icon={<Plus className="size-3.5" />} onClick={() => setEdit([...edit, toDraft({ event_type: '*', level: '', level_gte: false, actions: ['archive'] })])}>
            {L.rules.add}
          </Button>
          {wakeChanged(rules, edit) && <span className="text-[12.5px] text-wait">{L.rules.wakeNote}</span>}
          <span className="ml-auto flex gap-2">
            <Button size="sm" onClick={() => setEdit(null)}>
              {t.common.cancel}
            </Button>
            <Button size="sm" variant="primary" disabled={!changed || busy} onClick={() => void save()}>
              {L.rules.save}
            </Button>
          </span>
        </div>
        <p className="px-1 text-[12.5px] leading-relaxed text-fg-3">{L.rules.note}</p>
      </div>
    )
  }
  return (
    <div className="space-y-3">
      <Card className="overflow-hidden p-0">
        {head}
        {rules.map((r, i) => (
          <RuleRowView key={r.id} r={r} i={i} shadow={shadowedBy(rules, i, types)} />
        ))}
        <RuleRowView r={null} i={rules.length} shadow={-1} rest />
      </Card>
      <div className="flex flex-wrap items-center gap-2">
        {canEdit && (
          <Tip content={lock} disabled={!lock}>
            <span>
              <Button size="sm" icon={<Pencil className="size-3.5" />} disabled={!!lock || !types.length} onClick={() => setEdit(rules.map(toDraft))}>
                {L.rules.edit}
              </Button>
            </span>
          </Tip>
        )}
        {lock && <span className="text-[12.5px] text-wait">{lock}</span>}
      </div>
      <p className="px-1 text-[12.5px] leading-relaxed text-fg-3">{L.rules.note}</p>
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
                <span className="min-w-0 shrink-0 truncate font-mono text-[13px] text-fg sm:w-40">{x.name}</span>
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

function AddrHead({ h, compact, multi }: { h: HookView; compact?: boolean; multi: boolean }) {
  const now = useNow()
  const api = useHookApi()
  const confirm = useConfirm()
  const openRef = useOpenRef()
  const rej = rejectedN(h)
  const grace = h.prev_secret_until && ts(h.prev_secret_until) > now ? h.prev_secret_until : ''
  // 没配访问地址时 Hub 给的是 /in/… 路径，补上当前网址的来源，复制出去就能用
  const url = absUrl(h.url)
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
        <div className="mb-3 flex min-w-0 items-center gap-2">
          <h2 className="min-w-0 truncate text-[17px] font-semibold text-fg">{h.name}</h2>
          <span className="min-w-0 shrink-[2] truncate font-mono text-[12px] text-fg-3">{h.slug}</span>
          {multi && <span className="shrink-0 rounded-md bg-sunken px-1.5 py-0.5 text-[12px] text-fg-2">{h.project_name}</span>}
          <StateMark h={h} />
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
            <Tip content={url} truncated>
              <span className={cx('min-w-0 truncate font-mono text-[12.5px]', h.state === 'revoked' ? 'text-fg-3 line-through' : 'text-fg')}>{url}</span>
            </Tip>
            {url && h.state !== 'revoked' && (
              <Tip content={L.copyAddr}>
                <button type="button" aria-label={L.copyAddr} onClick={async () => (await copyText(url)) && toast.success(L.copied)} className="shrink-0 rounded p-1 text-fg-3 hover:bg-hover hover:text-fg">
                  <Copy className="size-3.5" />
                </button>
              </Tip>
            )}
          </span>
          <span className="text-fg-3">{L.secret}</span>
          <span className="flex min-w-0 flex-wrap items-center gap-1.5 text-fg-2">
            {h.secret_code && <RefChip code={h.secret_code} />}
            {h.secret_rotated_at && <span>{L.secretNote(absTime(h.secret_rotated_at))}</span>}
            {grace && <span className="text-wait">· {L.grace(absTime(grace))}</span>}
          </span>
          {h.state === 'revoked' ? (
            <>
              <span className="text-fg-3">{L.state.revoked}</span>
              <span className="text-fg-2">{L.revokedNote(absTime(h.revoked_at))}</span>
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

// ---------- 页签主体 ----------

export function LinkTab({ desktop, fillH, setBodyEl }: { desktop: boolean; fillH?: number; setBodyEl?: (el: HTMLDivElement | null) => void }) {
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
          {multi && <div className="truncate px-1 pt-1 text-[12px] font-medium text-fg-3">{g.name}</div>}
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

