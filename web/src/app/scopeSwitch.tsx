import { useEffect, useMemo, useState } from 'react'
import { useLocation, useNavigate } from 'react-router'
import { Dialog as RDialog } from 'radix-ui'
import { AnimatePresence, motion } from 'motion/react'
import { Check, ChevronDown, ChevronsUpDown, Folder, Globe, Layers, Pin, PinOff, Plus, Search } from 'lucide-react'
import { useProjects } from '../api/queries'
import { spaceCount, usePinAction, useSpaces } from '../api/workspaces'
import type { Project } from '../api/client'
import { t } from '../i18n'
import { ALL, recentProjects, sameScope, searchProjects, switchScopePath, type Scope } from '../lib/scope'
import { cx } from '../lib/util'
import { Badge, Input, Tip } from '../ui/base'
import { Menu, Modal, type MenuItem } from '../ui/overlay'
import { ProjGlyph } from '../ui/refmark'
import { useScope } from './scope'

// 范围切换（R-510）：桌面在侧栏左下角，手机在顶栏标题位置。
// 列出全部、最近活跃的 5 个项目（可置顶）、我的工作空间，最后一项「查看全部项目…」打开完整列表（可搜索，含隐藏项目）。
// 每项带待处理角标；单个项目的计数由「待处理」条目按项目分组算出（byProject）。

export function PendCount({ n, big, className }: { n: number; big?: boolean; className?: string }) {
  if (!n) return null
  return <span className={cx('flex items-center justify-center rounded-full bg-seal px-1 leading-none font-semibold text-seal-fg tabular', big ? 'h-5 min-w-5 text-xs' : 'h-[18px] min-w-[18px] text-[11px]', className)}>{n > 99 ? '99+' : n}</span>
}

// 打开「全部项目」列表：侧栏、手机「更多」、⌘K 都用同一个事件
export const openAllProjects = () => window.dispatchEvent(new CustomEvent('ks:all-projects'))

// 置顶的项目（存在项目上，R-510）：按置顶时间先后
function pinsOf(list: Project[] | undefined): string[] {
  return (list ?? [])
    .filter((p) => p.pinned)
    .sort((a, b) => (a.pinned_at ?? '').localeCompare(b.pinned_at ?? ''))
    .map((p) => p.id)
}

export function useGoScope() {
  const nav = useNavigate()
  const { pathname, search } = useLocation()
  return (to: Scope) => nav(switchScopePath(pathname, search, to))
}

export function ScopeSwitch({ byProject, total, outside: others, compact, className }: { byProject: Map<string, number>; total: number; outside: number; compact?: boolean; className?: string }) {
  const { scope, name } = useScope()
  const projects = useProjects()
  const spaces = useSpaces()
  const pins = pinsOf(projects.data?.projects)
  const go = useGoScope()
  const nav = useNavigate()
  const list = projects.data?.projects ?? []
  const recent = recentProjects(list, 5, scope.kind === 'project' ? scope.id : undefined)
  const items: MenuItem[] = [
    { label: t.scope.all, icon: <Globe />, checked: scope.kind === 'all', trailing: <PendCount n={total} />, onSelect: () => go({ kind: 'all' }) },
    { type: 'label', label: t.scope.recent },
    ...recent.map(
      (p): MenuItem => ({
        label: p.name,
        icon: pins.includes(p.id) ? <Pin /> : <ProjGlyph />,
        checked: sameScope(scope, { kind: 'project', id: p.id }),
        trailing: <PendCount n={byProject.get(p.id) ?? 0} />,
        onSelect: () => go({ kind: 'project', id: p.id }),
      }),
    ),
    { type: 'label', label: t.scope.spaces },
    ...((spaces.data ?? []).length
      ? (spaces.data ?? []).map(
          (w): MenuItem => ({
            label: w.name,
            icon: <Layers />,
            checked: sameScope(scope, { kind: 'workspace', id: w.id }),
            trailing: <PendCount n={spaceCount(w, byProject)} />,
            onSelect: () => go({ kind: 'workspace', id: w.id }),
          }),
        )
      : [{ label: t.spaces.create, icon: <Plus />, onSelect: () => nav('/workspaces') } as MenuItem]),
    { type: 'separator' },
    { label: t.scope.viewAll, icon: <Search />, onSelect: openAllProjects },
  ]
  const icon = scope.kind === 'all' ? <Globe className="size-4 shrink-0 text-fg-3" /> : scope.kind === 'workspace' ? <Layers className="size-4 shrink-0 text-fg-3" /> : <ProjGlyph className="size-4 shrink-0" />
  return (
    <Menu
      align="start"
      width="min-w-[240px] max-w-[300px]"
      items={items}
      trigger={
        compact ? (
          <button aria-label={t.scope.switch} className={cx('relative flex size-10 items-center justify-center rounded-lg text-fg-2 transition hover:bg-hover', className)}>
            {icon}
            {others > 0 && <span className="absolute top-1.5 right-1.5 size-2 rounded-full bg-seal" />}
          </button>
        ) : (
          <button aria-label={t.scope.switch} className={cx('flex h-10 min-w-0 items-center gap-2 rounded-lg px-2.5 text-left transition hover:bg-hover', className)}>
            {icon}
            <span className="min-w-0 flex-1 truncate font-display text-[15px] font-semibold text-fg">{name || '…'}</span>
            {/* 当前范围以外的待处理：切换按钮上标出，不用打开菜单就能看到 */}
            {others > 0 && (
              <Tip content={t.scope.outside(others)}>
                <span className="size-2 shrink-0 rounded-full bg-seal" aria-label={t.scope.outside(others)} />
              </Tip>
            )}
            <ChevronsUpDown className="size-4 shrink-0 text-fg-3" />
          </button>
        )
      }
    />
  )
}

// ---------- 手机：顶栏标题位的范围切换与落下的面板（R-510） ----------

// 项目字形方块的底色：按项目 ID 取一组渐变，同一个项目各处颜色一致
const GLYPH_TONES = [
  ['#e2604c', '#b5382a'],
  ['#5b93d3', '#2f5d8c'],
  ['#8f72db', '#5a3f9e'],
  ['#4cae85', '#2f7a5b'],
  ['#e0aa3e', '#a8710c'],
  ['#45a6bb', '#1f6a80'],
]
function toneOf(id: string) {
  let h = 0
  for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) >>> 0
  return GLYPH_TONES[h % GLYPH_TONES.length]
}

// ScopeGlyph：范围的字形方块。全部是地球，工作空间是层叠图标，项目是首字母渐变块。
const glyphSize = { sm: 'size-[26px] rounded-[8px] text-[13px] [&_svg]:size-[15px]', md: 'size-[30px] rounded-[9px] text-sm [&_svg]:size-4', lg: 'size-14 rounded-[16px] text-2xl [&_svg]:size-6' }
export function ScopeGlyph({ kind, id = '', name = '', size = 'md', className }: { kind: Scope['kind']; id?: string; name?: string; size?: keyof typeof glyphSize; className?: string }) {
  if (kind !== 'project')
    return (
      <span aria-hidden className={cx('flex shrink-0 items-center justify-center bg-surface-3 text-fg-2 hl', glyphSize[size], className)}>
        {kind === 'all' ? <Globe /> : <Layers />}
      </span>
    )
  const [a, b] = toneOf(id)
  return (
    <span aria-hidden style={{ backgroundImage: `linear-gradient(145deg, ${a}, ${b})` }} className={cx('flex shrink-0 items-center justify-center font-semibold text-white uppercase shadow-[inset_0_1px_0_rgb(255_255_255/0.25)]', glyphSize[size], className)}>
      {[...name.trim()][0] ?? '·'}
    </span>
  )
}

// 打开范围面板：顶栏和「更多」页的「切换」都用同一个事件
export const openScopePanel = () => window.dispatchEvent(new CustomEvent('ks:scope-panel'))

// MobileScopeTrigger：顶栏标题位——字形方块、范围名、▾
export function MobileScopeTrigger({ className }: { className?: string }) {
  const { scope, name } = useScope()
  const [open, setOpen] = useState(false)
  useEffect(() => {
    const on = (e: Event) => setOpen((e as CustomEvent<boolean>).detail)
    window.addEventListener('ks:scope-panel-state', on)
    return () => window.removeEventListener('ks:scope-panel-state', on)
  }, [])
  return (
    <button onClick={openScopePanel} aria-label={t.scope.switch} aria-expanded={open} className={cx('press tap flex h-9 min-w-0 items-center gap-2 rounded-[10px] pr-1.5 pl-1 text-left', className)}>
      <ScopeGlyph kind={scope.kind} id={scope.kind === 'all' ? '' : scope.id} name={name} size="sm" />
      <span className="min-w-0 truncate text-nav text-fg">{name || '…'}</span>
      <ChevronDown className={cx('size-4 shrink-0 text-fg-3 transition-transform duration-(--dur-2) ease-ks', open && 'rotate-180')} />
    </button>
  )
}

// ScopePanel：从顶栏下方落下的玻璃面板。搜索、全部、最近活跃、工作空间、查看全部项目…；每行右侧是待处理数。
export function ScopePanel({ byProject, total }: { byProject: Map<string, number>; total: number }) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const { scope } = useScope()
  const projects = useProjects()
  const spaces = useSpaces()
  const pins = pinsOf(projects.data?.projects)
  const go = useGoScope()
  const nav = useNavigate()
  const list = projects.data?.projects ?? []
  useEffect(() => {
    const on = () => {
      setQ('')
      setOpen(true)
    }
    window.addEventListener('ks:scope-panel', on)
    return () => window.removeEventListener('ks:scope-panel', on)
  }, [])
  useEffect(() => void window.dispatchEvent(new CustomEvent('ks:scope-panel-state', { detail: open })), [open])
  const pick = (to: Scope) => {
    setOpen(false)
    if (!sameScope(scope, to)) go(to)
  }
  const k = q.trim().toLowerCase()
  const shownProjects = k ? searchProjects(list, q) : recentProjects(list, 5, scope.kind === 'project' ? scope.id : undefined)
  const shownSpaces = (spaces.data ?? []).filter((w) => !k || w.name.toLowerCase().includes(k))
  const row = (o: { key: string; to: Scope; name: string; extra?: string; pinned?: boolean; hidden?: boolean; n: number }) => {
    const cur = sameScope(scope, o.to)
    return (
      <button
        key={o.key}
        onClick={() => pick(o.to)}
        aria-current={cur ? 'true' : undefined}
        className={cx('press flex h-12 w-full items-center gap-3 rounded-[14px] px-2.5 text-left', cur && 'bg-accent-soft/70')}
      >
        <ScopeGlyph kind={o.to.kind} id={o.to.kind === 'all' ? '' : o.to.id} name={o.name} />
        <span className="flex min-w-0 flex-1 items-baseline gap-1.5">
          <span className={cx('truncate text-[16px]', o.hidden ? 'text-fg-3' : 'text-fg')}>{o.name}</span>
          {o.pinned && <Pin aria-label={t.scope.pinned} className="size-3 shrink-0 self-center text-fg-3" />}
          {o.extra && <span className="shrink-0 text-meta text-fg-3 tabular">{o.extra}</span>}
        </span>
        <PendCount n={o.n} big />
        {cur && <Check className="size-4 shrink-0 text-accent" />}
      </button>
    )
  }
  const label = (s: string) => <div className="px-2.5 pt-3 pb-1 text-meta font-medium text-fg-3">{s}</div>
  return (
    <RDialog.Root open={open} onOpenChange={setOpen}>
      <AnimatePresence>
        {open && (
          <RDialog.Portal forceMount>
            <RDialog.Overlay asChild forceMount>
              <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: 0.2 }} className="fixed inset-x-0 top-(--chrome-top) bottom-0 z-40 bg-black/25 dark:bg-black/45" />
            </RDialog.Overlay>
            <RDialog.Content forceMount asChild aria-describedby={undefined} onOpenAutoFocus={(e) => e.preventDefault()}>
              <motion.div
                initial={{ opacity: 0, scale: 0.94, y: -8 }}
                animate={{ opacity: 1, scale: 1, y: 0 }}
                exit={{ opacity: 0, scale: 0.96, y: -6, transition: { duration: 0.16 } }}
                transition={{ duration: 0.24, ease: [0.2, 0.8, 0.2, 1] }}
                style={{ transformOrigin: '24px 0' }}
                className="glass fixed top-[calc(var(--chrome-top)+8px)] right-[calc(12px+var(--safe-r))] left-[calc(12px+var(--safe-l))] z-50 flex max-h-[calc(100dvh-var(--chrome-top)-var(--safe-b)-24px)] flex-col overflow-hidden rounded-float shadow-sh3 outline-none"
              >
                <RDialog.Title className="sr-only">{t.scope.switch}</RDialog.Title>
                <div className="shrink-0 p-2 pb-1">
                  <div className="relative">
                    <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-fg-3" />
                    <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t.scope.search} className="h-11 rounded-field bg-surface-2/70 pl-9" />
                  </div>
                </div>
                <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 pb-2">
                  {!k && row({ key: 'all', to: ALL, name: t.scope.all, n: total })}
                  {!k && label(t.scope.recent)}
                  {shownProjects.map((p) => row({ key: p.id, to: { kind: 'project', id: p.id }, name: p.name, pinned: !k && pins.includes(p.id), hidden: p.hidden, n: byProject.get(p.id) ?? 0 }))}
                  {k && !shownProjects.length && !shownSpaces.length && <p className="px-2.5 py-3 text-meta text-fg-3">{t.scope.noMatch}</p>}
                  {(!k || shownSpaces.length > 0) && label(t.scope.spaces)}
                  {shownSpaces.map((w) => row({ key: w.id, to: { kind: 'workspace', id: w.id }, name: w.name, extra: t.spaces.projectCount(w.project_ids.length), n: spaceCount(w, byProject) }))}
                  {!k && !(spaces.data ?? []).length && (
                    <button
                      onClick={() => {
                        setOpen(false)
                        nav('/workspaces')
                      }}
                      className="press flex h-12 w-full items-center gap-3 rounded-[14px] px-2.5 text-left text-[16px] text-fg-2"
                    >
                      <span className="flex size-[30px] items-center justify-center">
                        <Plus className="size-4" />
                      </span>
                      {t.spaces.create}
                    </button>
                  )}
                  <div className="mx-2.5 my-1.5 h-px bg-line" />
                  <button
                    onClick={() => {
                      setOpen(false)
                      openAllProjects()
                    }}
                    className="press flex h-12 w-full items-center gap-3 rounded-[14px] px-2.5 text-left"
                  >
                    <span className="flex size-[30px] items-center justify-center text-accent">
                      <Folder className="size-[18px]" />
                    </span>
                    <span className="min-w-0 flex-1 truncate text-[16px] text-accent">{t.scope.viewAll}</span>
                    <span className="text-meta text-fg-3 tabular">{list.length || ''}</span>
                  </button>
                </div>
              </motion.div>
            </RDialog.Content>
          </RDialog.Portal>
        )}
      </AnimatePresence>
    </RDialog.Root>
  )
}

// AllProjects：「查看全部项目」完整列表，可搜索、含隐藏项目，每项可置顶。
export function AllProjects({ byProject }: { byProject: Map<string, number> }) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const projects = useProjects()
  const pins = pinsOf(projects.data?.projects)
  const setPin = usePinAction()
  const { scope } = useScope()
  const go = useGoScope()
  useEffect(() => {
    const on = () => {
      setQ('')
      setOpen(true)
    }
    window.addEventListener('ks:all-projects', on)
    return () => window.removeEventListener('ks:all-projects', on)
  }, [])
  const list = useMemo(() => searchProjects(projects.data?.projects ?? [], q), [projects.data, q])
  return (
    <Modal open={open} onClose={() => setOpen(false)} title={t.nav.allProjects}>
      <div className="pb-4">
        <Input autoFocus value={q} placeholder={t.scope.search} onChange={(e) => setQ(e.target.value)} />
        <div className="mt-2 -mx-2">
          {list.length ? (
            list.map((p) => {
              const pinned = pins.includes(p.id)
              const cur = sameScope(scope, { kind: 'project', id: p.id })
              return (
                <div key={p.id} className={cx('group flex items-center gap-2 rounded-lg px-2 py-1.5', cur ? 'bg-hover' : 'hover:bg-hover/60')}>
                  <button
                    className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                    onClick={() => {
                      setOpen(false)
                      go({ kind: 'project', id: p.id })
                    }}
                  >
                    <ProjGlyph className="size-4 shrink-0" />
                    <span className="min-w-0 flex-1">
                      <span className="flex items-center gap-1.5">
                        <span className={cx('truncate text-sm', p.hidden ? 'text-fg-3' : 'text-fg')}>{p.name}</span>
                        {p.hidden && <Badge tone="neutral">{t.scope.hidden}</Badge>}
                        {cur && <Badge tone="accent">{t.scope.current}</Badge>}
                      </span>
                      {p.remote && <span className="block truncate font-mono text-xs text-fg-3">{p.remote}</span>}
                    </span>
                    <PendCount n={byProject.get(p.id) ?? 0} />
                  </button>
                  <Tip content={pinned ? t.scope.unpin : t.scope.pin}>
                    <button
                      aria-label={pinned ? t.scope.unpin : t.scope.pin}
                      onClick={() => void setPin(p.id, !pinned)}
                      className={cx('flex size-8 shrink-0 items-center justify-center rounded-lg transition hover:bg-hover', pinned ? 'text-accent' : 'text-fg-3 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 max-lg:opacity-100')}
                    >
                      {pinned ? <PinOff className="size-4" /> : <Pin className="size-4" />}
                    </button>
                  </Tip>
                </div>
              )
            })
          ) : (
            <p className="px-2 py-3 text-sm text-fg-3">{(projects.data?.projects ?? []).length ? t.scope.noMatch : t.scope.noProjects}</p>
          )}
        </div>
      </div>
    </Modal>
  )
}
