import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useLocation, useNavigate } from 'react-router'
import { Dialog as RDialog } from 'radix-ui'
import { AnimatePresence, motion } from 'motion/react'
import { Check, ChevronDown, ChevronLeft, ChevronRight, FolderGit2, Layers, Pin, Plus, Search } from 'lucide-react'
import { useProjects } from '../api/queries'
import { spaceCount, useColorAction, usePinAction, useSpaces, type Space } from '../api/workspaces'
import type { Project } from '../api/client'
import { t } from '../i18n'
import { ALL, sameScope, switchScopePath, type Scope } from '../lib/scope'
import { allProjectsList, outsidePendingTarget, scopeMenu } from '../lib/scopeMenu'
import { autoColor, COLOR_KEYS, colorOf, frameRing, isColorKey, PALETTE, spaceCells, type ColorKey } from '../lib/projectColor'
import { Ctx, type CtxItem } from '../ui/contextMenu'
import { cx, useDesktop } from '../lib/util'
import { Tip } from '../ui/base'
import { Logo } from './Shell'
import { useScope } from './scope'
import { noAutofill } from '../lib/autofill'

// 空间切换（R-520，方向 C「题签」）：
// 项目条目右键（手机长按）可改项目印的颜色（R-535）。
// - 桌面：侧栏顶部的空间标题（小字「纸鸢」+ 文楷大字空间名 + 一行说明），折叠后是一枚「印」；
// - 手机：顶栏标题位的空间名 ▾。
// 两处点开的是同一份下拉：搜索、所有项目、置顶、最近活跃、工作空间；底部「全部项目」进二级列表（可搜索、可置顶、含隐藏项目），以及新建 / 管理工作空间。
// 每行右侧的朱砂数字是该空间的待处理数；单个项目的计数由「待处理」条目按项目分组算出（byProject）。分组见 lib/scopeMenu.ts。

// 计数（R-520）：不用色块，直接写朱砂 / 藤黄数字
export function Num({ n, tone = 'seal', className }: { n: number; tone?: 'seal' | 'wait'; className?: string }) {
  if (!n) return null
  return <span className={cx('text-xs font-semibold tabular', tone === 'wait' ? 'text-wait' : 'text-reply', className)}>{n > 99 ? '99+' : n}</span>
}

// 打开空间切换：侧栏、手机顶栏、「更多」页、⌘K 都用同一个事件；drill 直接进「全部项目」二级列表；anchor 是桌面下拉贴着的触发区；focusPending 定位到有待处理的其他空间（R-545）
type OpenDetail = { drill?: boolean; anchor?: DOMRect; collapsed?: boolean; focusPending?: boolean }
export const openScopePanel = (d: OpenDetail = {}) => window.dispatchEvent(new CustomEvent<OpenDetail>('ks:scope-panel', { detail: d }))
export const openAllProjects = () => {
  const el = document.querySelector<HTMLElement>('[data-scope-title]')
  openScopePanel({ drill: true, anchor: el?.offsetParent ? el.getBoundingClientRect() : undefined, collapsed: el?.dataset.collapsed != null })
}

export function useGoScope() {
  const nav = useNavigate()
  const { pathname, search } = useLocation()
  return (to: Scope) => nav(switchScopePath(pathname, search, to))
}

// ---------- 印：范围的字形方块 ----------

// 印的颜色（R-535）：项目用自己的颜色（服务端项目设置，空 = 按 ID 自动取色，自动池不含朱砂）；
// 所有项目是纸面中性底 + 朱砂原色纸鸢，和 kitestring 的朱砂实底印区分开；
// 工作空间是朱文框印：宣纸底、墨色首字，印框按前 2～4 个成员项目的颜色分段（见 frameRing），1 个成员整圈一色，空工作空间淡灰框。
const sealSize = {
  xs: 'size-[22px] rounded-[7px] text-[12px] [&_svg]:size-[13px]',
  sm: 'size-[26px] rounded-[8px] text-[14px] [&_svg]:size-[15px]',
  lg: 'size-[38px] rounded-[11px] text-[19px] [&_svg]:size-[19px]',
}
// 纸鸢图形在 viewBox 里四周留白，比线条图标放大一些才和首字一样醒目
const kiteSize = { xs: 'size-[19px]!', sm: 'size-[22px]!', lg: 'size-[32px]!' }
const grad = (k: ColorKey | readonly [string, string]) => {
  const [a, b] = typeof k === 'string' ? PALETTE[k] : k
  return `linear-gradient(145deg, ${a}, ${b})`
}

// 工作空间朱文框印的框宽（框的分段着色见 lib/projectColor.ts 的 frameRing）
const frameWidth = { xs: 2, sm: 2, lg: 3 }

export function Seal({ kind, id = '', name = '', size = 'xs', className }: { kind: Scope['kind']; id?: string; name?: string; size?: keyof typeof sealSize; className?: string }) {
  const projects = useProjects().data?.projects ?? []
  const spaces = useSpaces().data ?? []
  const shell = cx('seal shrink-0 overflow-hidden font-display text-white uppercase', sealSize[size], className)
  const box = cx(shell, 'flex items-center justify-center')
  if (kind === 'all')
    return (
      <span aria-hidden data-seal="all" className={cx(box, 'seal-paper')}>
        <Logo className={kiteSize[size]} />
      </span>
    )
  if (kind === 'workspace') {
    const cells = spaceCells(spaces.find((w) => w.id === id)?.project_ids ?? [], projects)
    return (
      <span aria-hidden data-seal="workspace" data-cells={cells.join(' ')} className={cx('seal-frame relative flex shrink-0 items-center justify-center overflow-hidden font-display uppercase', sealSize[size], className)}>
        <span className="seal-frame-ring absolute inset-0" style={{ padding: frameWidth[size], background: frameRing(cells) }} />
        <span className="relative leading-none">{[...name.trim()][0] ?? '·'}</span>
      </span>
    )
  }
  const c = colorOf(projects.find((p) => p.id === id), id)
  return (
    <span aria-hidden data-seal="project" data-color={c} style={{ backgroundImage: grad(c) }} className={cx(box, c === 'ink' && 'seal-ink')}>
      {[...name.trim()][0] ?? '·'}
    </span>
  )
}

// 当前空间的说明行：所有项目写项目数；工作空间写「工作空间 · n 个项目」；项目写「项目」和所属工作空间
function useScopeMeta(): string {
  const sc = useScope()
  const projects = useProjects().data?.projects ?? []
  const spaces = useSpaces().data ?? []
  if (sc.scope.kind === 'all') return t.spaces.projectCount(projects.filter((p) => !p.hidden).length)
  if (sc.scope.kind === 'workspace') return [t.scope.kind.workspace, t.spaces.projectCount(sc.members?.length ?? 0)].join(t.common.sep)
  const id = sc.scope.id
  const names = spaces.filter((w) => w.project_ids.includes(id)).map((w) => w.name)
  return [t.scope.kind.project, ...(names.length ? [t.scope.inSpaces(names.join('、'))] : [])].join(t.common.sep)
}

// 下拉开着时触发区保持按下的样子
function usePanelOpen() {
  const [open, setOpen] = useState(false)
  useEffect(() => {
    const on = (e: Event) => setOpen((e as CustomEvent<boolean>).detail)
    window.addEventListener('ks:scope-panel-state', on)
    return () => window.removeEventListener('ks:scope-panel-state', on)
  }, [])
  return open
}

// ScopeTitle：侧栏顶部的题签；折叠时是一枚印。
// R-545：说明行完整显示（太长允许换两行，不省略）；「其他空间 n 项待处理」单独一行放在说明下面，点按打开空间切换并定位到有待处理的空间，没有时不占位。
export function ScopeTitle({ collapsed, outside }: { collapsed: boolean; outside: number }) {
  const sc = useScope()
  const meta = useScopeMeta()
  const open = usePanelOpen()
  const btnRef = useRef<HTMLButtonElement>(null)
  const wrapRef = useRef<HTMLDivElement>(null)
  const fire = (focusPending = false) => openScopePanel({ anchor: (collapsed ? btnRef.current : wrapRef.current)?.getBoundingClientRect(), collapsed, focusPending })
  if (collapsed)
    return (
      <Tip side="right" content={<span className="whitespace-pre-line">{[sc.name, outside ? t.scope.outside(outside) : '', t.scope.switchTip].filter(Boolean).join('\n')}</span>}>
        <button
          ref={btnRef}
          data-scope-title=""
          data-collapsed=""
          onClick={() => fire(false)}
          aria-label={`${t.scope.switch}${t.common.sep}${sc.name}`}
          aria-expanded={open}
          aria-haspopup="dialog"
          className={cx('relative mt-4 flex size-12 shrink-0 items-center justify-center rounded-[14px] transition-colors hover:bg-wash', open && 'bg-wash')}
        >
          <Seal kind={sc.scope.kind} id={sc.scope.kind === 'all' ? '' : sc.scope.id} name={sc.name} size="lg" />
          {outside > 0 && <span className="absolute top-0.5 right-0.5 size-2 rounded-full bg-reply ring-2 ring-sunken" />}
        </button>
      </Tip>
    )
  return (
    <div ref={wrapRef} className="-mx-1.5 mt-[18px] flex w-[calc(100%+12px)] shrink-0 flex-col">
      <button
        ref={btnRef}
        data-scope-title=""
        onClick={() => fire(false)}
        aria-label={`${t.scope.switch}${t.common.sep}${sc.name}`}
        aria-expanded={open}
        aria-haspopup="dialog"
        className={cx('block w-full rounded-[14px] px-2.5 pt-2.5 pb-[11px] text-left transition-colors hover:bg-wash', open && 'bg-wash')}
      >
        <span className="mb-[7px] flex items-center gap-1.5 text-[11.5px] tracking-[0.12em] text-fg-3">
          <Logo className="size-[13px]" />
          {t.app.name}
        </span>
        <span className="flex items-center gap-1.5 font-display text-[22px] leading-[1.2] text-fg">
          <span className="min-w-0 truncate">{sc.name || '…'}</span>
          <ChevronDown className={cx('mt-[3px] size-[15px] shrink-0 text-fg-3 transition-transform duration-(--dur-2) ease-ks dark:text-fg-2', open && 'rotate-180')} />
        </span>
        <span data-scope-meta="" className="mt-1.5 block text-xs leading-[1.45] break-words text-fg-3">
          {meta}
        </span>
      </button>
      {outside > 0 && (
        <button
          type="button"
          data-scope-outside=""
          onClick={() => fire(true)}
          aria-label={t.scope.outsideShort(outside)}
          className="mt-1 flex w-full items-center gap-1.5 rounded-[10px] bg-reply-soft/65 px-2.5 py-1.5 text-left text-xs font-medium text-reply tabular transition-colors hover:bg-reply-soft"
        >
          <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-reply" />
          <span className="min-w-0 flex-1">{t.scope.outsideShort(outside)}</span>
          <ChevronRight className="size-3.5 shrink-0 opacity-75 dark:opacity-100" />
        </button>
      )}
    </div>
  )
}

// MobileScopeTrigger：手机顶栏标题位——文楷空间名 ▾
export function MobileScopeTrigger({ className }: { className?: string }) {
  const { name } = useScope()
  const open = usePanelOpen()
  return (
    <button onClick={() => openScopePanel()} aria-label={`${t.scope.switch}${t.common.sep}${name}`} aria-expanded={open} className={cx('press tap flex h-10 min-w-0 items-center gap-1.5 rounded-[10px] pr-1.5 pl-1 text-left', className)}>
      <span className="min-w-0 truncate font-display text-[19px] text-fg">{name || '…'}</span>
      <ChevronDown className={cx('size-4 shrink-0 text-fg-3 transition-transform duration-(--dur-2) ease-ks dark:text-fg-2', open && 'rotate-180')} />
    </button>
  )
}

// ---------- 下拉 ----------

// ScopePanel：桌面贴着空间标题落下（折叠时在印的右侧），手机从顶栏下方落下；内容同一份
export function ScopePanel({ byProject, total }: { byProject: Map<string, number>; total: number }) {
  const desktop = useDesktop()
  const sc = useScope()
  const projects = useProjects().data?.projects ?? []
  const spaces = useSpaces().data ?? []
  const [open, setOpen] = useState(false)
  const [drill, setDrill] = useState(false)
  const [q, setQ] = useState('')
  const [at, setAt] = useState<OpenDetail>({})
  const [focusKey, setFocusKey] = useState<string | null>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const latestRef = useRef({ projects, spaces, scope: sc.scope, members: sc.members, byProject })
  latestRef.current = { projects, spaces, scope: sc.scope, members: sc.members, byProject }
  useEffect(() => {
    const on = (e: Event) => {
      const d = (e as CustomEvent<OpenDetail>).detail ?? {}
      setQ('')
      if (d.focusPending) {
        const cur = latestRef.current
        const hit = outsidePendingTarget(cur.projects, cur.spaces, cur.scope, cur.members, cur.byProject)
        setDrill(!!d.drill || (!!hit && !hit.inMenu))
        setFocusKey(hit ? `${hit.kind}:${hit.id}` : null)
      } else {
        setDrill(!!d.drill)
        setFocusKey(null)
      }
      setAt(d)
      setOpen(true)
    }
    window.addEventListener('ks:scope-panel', on)
    return () => window.removeEventListener('ks:scope-panel', on)
  }, [])
  useEffect(() => void window.dispatchEvent(new CustomEvent('ks:scope-panel-state', { detail: open })), [open])
  useEffect(() => {
    if (!open || !focusKey) return
    const id = window.requestAnimationFrame(() => {
      const el = panelRef.current?.querySelector<HTMLElement>('[data-pending-focus="1"]')
      if (!el) return
      el.scrollIntoView({ block: 'nearest' })
      el.focus()
    })
    return () => window.cancelAnimationFrame(id)
  }, [open, drill, focusKey])
  const close = () => {
    setOpen(false)
    setFocusKey(null)
  }

  // 桌面位置：展开时在题签下方，折叠时在印的右侧；没有锚点（⌘K 打开）时贴左上
  const r = at.anchor
  const pos = !r ? { left: 12, top: 14 } : at.collapsed ? { left: r.right + 10, top: r.top } : { left: r.left, top: r.bottom + 6 }

  return (
    <RDialog.Root open={open} onOpenChange={(v) => (!v ? close() : setOpen(true))}>
      <AnimatePresence>
        {open && (
          <RDialog.Portal forceMount>
            <RDialog.Overlay asChild forceMount>
              <motion.div
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0 }}
                transition={{ duration: 0.2 }}
                className={cx('fixed z-40', desktop ? 'inset-0' : 'inset-0 bg-black/25 dark:bg-black/45')}
              />
            </RDialog.Overlay>
            <RDialog.Content forceMount asChild aria-describedby={undefined} onOpenAutoFocus={(e) => (!desktop || !!focusKey) && e.preventDefault()}>
              <motion.div
                ref={panelRef}
                initial={{ opacity: 0, scale: 0.985, y: -6 }}
                animate={{ opacity: 1, scale: 1, y: 0 }}
                exit={{ opacity: 0, scale: 0.985, y: -4, transition: { duration: 0.14 } }}
                transition={{ duration: 0.24, ease: [0.2, 0.8, 0.2, 1] }}
                style={
                  desktop
                    ? { ...pos, maxHeight: `calc(100dvh - ${pos.top + 14}px)`, transformOrigin: at.collapsed ? '0 20px' : '24px 0' }
                    : {
                        top: 'calc(var(--mv-top, 0px) + var(--mv-safe-t) + 52px)',
                        maxHeight: 'calc(var(--mv-height, 100dvh) - var(--mv-safe-t) - 64px)',
                        transformOrigin: '24px 0',
                      }
                }
                className={cx(
                  'pop-paper fixed z-50 flex flex-col overflow-hidden border border-line shadow-sh3 outline-none',
                  desktop
                    ? 'w-[316px] rounded-card p-2'
                    : 'right-[calc(8px+var(--mv-safe-r))] left-[calc(8px+var(--mv-safe-l))] rounded-float p-2.5',
                )}
              >
                <RDialog.Title className="sr-only">{t.scope.switch}</RDialog.Title>
                {drill ? (
                  <AllProjectsList q={q} setQ={(v) => (setQ(v), setFocusKey(null))} byProject={byProject} big={!desktop} focusKey={focusKey} onBack={() => (setDrill(false), setQ(''), setFocusKey(null))} onDone={close} />
                ) : (
                  <MenuBody q={q} setQ={(v) => (setQ(v), setFocusKey(null))} byProject={byProject} total={total} big={!desktop} focusKey={focusKey} onDrill={() => (setDrill(true), setQ(''), setFocusKey(null))} onDone={close} />
                )}
              </motion.div>
            </RDialog.Content>
          </RDialog.Portal>
        )}
      </AnimatePresence>
    </RDialog.Root>
  )
}

function SearchBox({ q, setQ, placeholder, big }: { q: string; setQ: (v: string) => void; placeholder: string; big: boolean }) {
  return (
    <label className={cx('mb-1 flex shrink-0 items-center gap-2.5 rounded-[10px] bg-wash px-3 text-fg-3 focus-within:ring-2 focus-within:ring-(--ring)', big ? 'h-[42px]' : 'h-9')}>
      <Search className="size-4 shrink-0" />
      <input {...noAutofill} value={q} onChange={(e) => setQ(e.target.value)} placeholder={placeholder} aria-label={placeholder} className={cx('min-w-0 flex-1 bg-transparent text-fg outline-none placeholder:text-fg-3', big ? 'text-[16px]' : 'text-[13.5px]')} />
    </label>
  )
}

const GroupLabel = ({ children, right }: { children: ReactNode; right?: ReactNode }) => (
  <div className="flex h-[30px] items-center px-2.5 pt-2 text-[11px] tracking-[0.24em] text-fg-3/80 dark:text-fg-3">
    {children}
    {right != null && <span className="ml-auto tracking-normal tabular">{right}</span>}
  </div>
)

// 色块：右键颜色菜单里每种颜色前面的小方块
const Swatch = ({ c }: { c: ColorKey }) => <span style={{ backgroundImage: grad(c) }} className={cx('seal block size-4 rounded-[5px]', c === 'ink' && 'seal-ink')} />

// colorItems：项目条目右键（手机长按）的颜色菜单：色板 + 「自动」（R-535）
function useColorItems() {
  const setColor = useColorAction()
  return (p: Project): CtxItem[] => {
    const cur = isColorKey(p.color) ? p.color : ''
    return [
      { type: 'label', label: `${p.name}${t.common.sep}${t.scope.color}` },
      ...COLOR_KEYS.map((k): CtxItem => ({ label: t.scope.colorNames[k], icon: <Swatch c={k} />, checked: cur === k, onSelect: () => cur !== k && void setColor(p.id, k) })),
      { type: 'separator' },
      { label: t.scope.colorAuto, hint: t.scope.colorAutoHint, icon: <Swatch c={autoColor(p.id)} />, checked: !cur, onSelect: () => cur && void setColor(p.id, '') },
    ]
  }
}

type RowProps = { to: Scope; name: string; sub?: string; n: number; big: boolean; hidden?: boolean; pin?: { on: boolean; toggle: () => void }; menu?: CtxItem[]; highlight?: boolean; onDone: () => void }
function ScopeRow({ menu, ...props }: RowProps) {
  if (!menu) return <ScopeRowBody {...props} />
  return (
    <Ctx items={menu} className="rounded-[10px]">
      <ScopeRowBody {...props} />
    </Ctx>
  )
}
function ScopeRowBody({ to, name, sub, n, big, hidden, pin, highlight, onDone }: Omit<RowProps, 'menu'>) {
  const { scope } = useScope()
  const go = useGoScope()
  const cur = sameScope(scope, to)
  return (
    <div className={cx('group relative flex items-center rounded-[10px] transition-colors hover:bg-wash', cur && 'bg-wash-2 hover:bg-wash-2', highlight && !cur && 'bg-reply-soft/55 ring-1 ring-reply/35 hover:bg-reply-soft/80')}>
      <button
        data-pending-focus={highlight ? '1' : undefined}
        onClick={() => {
          onDone()
          if (!cur) go(to)
        }}
        aria-current={cur ? 'true' : undefined}
        className={cx('flex min-w-0 flex-1 items-center gap-[11px] rounded-[10px] px-2.5 text-left outline-none focus-visible:ring-2 focus-visible:ring-(--ring)', big ? 'h-[46px] text-[15.5px]' : 'h-[38px] text-sm')}
      >
        <Seal kind={to.kind} id={to.kind === 'all' ? '' : to.id} name={name} size={big ? 'sm' : 'xs'} />
        <span className={cx('min-w-0 truncate', hidden ? 'text-fg-3' : 'text-fg')}>{name}</span>
        {sub && <span className="shrink-0 text-xs whitespace-nowrap text-fg-3 tabular">{sub}</span>}
        <span className="ml-auto flex shrink-0 items-center gap-2 pl-2">
          <Num n={n} />
          {cur && <Check className="size-[15px] text-accent" aria-label={t.scope.current} />}
        </span>
      </button>
      {pin && (
        <Tip content={pin.on ? t.scope.unpin : t.scope.pin}>
          <button
            onClick={pin.toggle}
            aria-label={pin.on ? t.scope.unpin : t.scope.pin}
            aria-pressed={pin.on}
            className={cx('mr-1.5 flex size-7 shrink-0 items-center justify-center rounded-md transition hover:bg-wash-2', pin.on ? 'text-accent' : 'text-fg-3/70 dark:text-fg-2', !big && !pin.on && 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100')}
          >
            <Pin className="size-3.5" />
          </button>
        </Tip>
      )}
    </div>
  )
}

function ActionRow({ icon, label, end, onClick, big }: { icon: ReactNode; label: string; end?: ReactNode; onClick: () => void; big: boolean }) {
  return (
    <button onClick={onClick} className={cx('flex w-full shrink-0 items-center gap-[11px] rounded-[10px] px-2.5 text-left text-fg-2 transition-colors outline-none hover:bg-wash hover:text-fg focus-visible:ring-2 focus-visible:ring-(--ring)', big ? 'h-11 text-[15px]' : 'h-9 text-[13.5px]')}>
      <span className="flex w-[22px] justify-center text-fg-3 [&_svg]:size-4">{icon}</span>
      {label}
      {end && <span className="ml-auto flex items-center gap-1 text-xs text-fg-3 tabular">{end}</span>}
    </button>
  )
}

type BodyProps = { q: string; setQ: (v: string) => void; byProject: Map<string, number>; big: boolean; focusKey: string | null; onDone: () => void }

function usePin() {
  const setPin = usePinAction()
  return (p: Project) => ({ on: !!p.pinned, toggle: () => void setPin(p.id, !p.pinned) })
}

function MenuBody({ q, setQ, byProject, total, big, focusKey, onDrill, onDone }: BodyProps & { total: number; onDrill: () => void }) {
  const { scope } = useScope()
  const nav = useNavigate()
  const projects = useProjects().data?.projects ?? []
  const spaces = useSpaces().data ?? []
  const pin = usePin()
  const colors = useColorItems()
  const m = scopeMenu(projects, spaces, q, scope.kind === 'project' ? scope.id : undefined)
  const prow = (p: Project) => <ScopeRow key={p.id} to={{ kind: 'project', id: p.id }} name={p.name} hidden={p.hidden} n={byProject.get(p.id) ?? 0} big={big} pin={pin(p)} menu={colors(p)} highlight={focusKey === `project:${p.id}`} onDone={onDone} />
  const wrow = (w: Space) => <ScopeRow key={w.id} to={{ kind: 'workspace', id: w.id }} name={w.name} sub={t.spaces.projectCount(w.project_ids.length)} n={spaceCount(w, byProject)} big={big} highlight={focusKey === `workspace:${w.id}`} onDone={onDone} />
  const goSpaces = (search = '') => {
    onDone()
    nav(`/workspaces${search}`)
  }
  return (
    <>
      <SearchBox q={q} setQ={setQ} placeholder={t.scope.findAll} big={big} />
      <div className="-mx-2 min-h-0 flex-1 overflow-y-auto overscroll-contain px-2">
        {m.searching ? (
          <>
            {m.spaces.length > 0 && <GroupLabel>{t.scope.spaces}</GroupLabel>}
            {m.spaces.map(wrow)}
            {m.projects.length > 0 && <GroupLabel>{t.scope.projectsGroup}</GroupLabel>}
            {m.projects.map(prow)}
            {!m.spaces.length && !m.projects.length && <p className="px-2.5 py-3 text-meta text-fg-3">{t.scope.noMatch}</p>}
          </>
        ) : (
          <>
            <ScopeRow to={ALL} name={t.scope.all} sub={t.spaces.projectCount(projects.filter((p) => !p.hidden).length)} n={total} big={big} onDone={onDone} />
            {m.pinned.length > 0 && <GroupLabel>{t.scope.pinnedGroup}</GroupLabel>}
            {m.pinned.map(prow)}
            {m.recent.length > 0 && <GroupLabel>{t.scope.recent}</GroupLabel>}
            {m.recent.map(prow)}
            {m.spaces.length > 0 && <GroupLabel>{t.scope.spaces}</GroupLabel>}
            {m.spaces.map(wrow)}
          </>
        )}
      </div>
      {!m.searching && (
        <div className="mt-1.5 shrink-0 border-t border-line pt-1.5">
          <ActionRow
            icon={<FolderGit2 />}
            label={t.nav.allProjects}
            end={
              <>
                {projects.length || ''}
                <ChevronRight className="size-4" />
              </>
            }
            onClick={onDrill}
            big={big}
          />
          <ActionRow icon={<Plus />} label={t.spaces.create} onClick={() => goSpaces('?new=1')} big={big} />
          <ActionRow icon={<Layers />} label={t.scope.manageSpaces} onClick={() => goSpaces()} big={big} />
        </div>
      )}
    </>
  )
}

// AllProjectsList：「全部项目」二级列表：可搜索名称或仓库地址，每项可置顶，隐藏的项目单列在最后
function AllProjectsList({ q, setQ, byProject, big, focusKey, onBack, onDone }: BodyProps & { onBack: () => void }) {
  const projects = useProjects().data?.projects ?? []
  const pin = usePin()
  const colors = useColorItems()
  const { shown, hidden } = allProjectsList(projects, q)
  const row = (p: Project) => <ScopeRow key={p.id} to={{ kind: 'project', id: p.id }} name={p.name} hidden={p.hidden} n={byProject.get(p.id) ?? 0} big={big} pin={pin(p)} menu={colors(p)} highlight={focusKey === `project:${p.id}`} onDone={onDone} />
  return (
    <>
      <div className="mb-1 flex h-[34px] shrink-0 items-center gap-1.5 text-sm font-semibold text-fg">
        <button onClick={onBack} aria-label={t.common.back} className="flex size-[30px] items-center justify-center rounded-lg text-fg-3 transition hover:bg-wash-2 hover:text-fg">
          <ChevronLeft className="size-4" />
        </button>
        {t.nav.allProjects}
        <span className="ml-auto pr-2 text-xs font-normal text-fg-3 tabular">{t.scope.projectCount(projects.length)}</span>
      </div>
      <SearchBox q={q} setQ={setQ} placeholder={t.scope.search} big={big} />
      <div className="-mx-2 min-h-0 flex-1 overflow-y-auto overscroll-contain px-2">
        {shown.map(row)}
        {hidden.length > 0 && <GroupLabel right={hidden.length}>{t.scope.hiddenGroup}</GroupLabel>}
        {hidden.map(row)}
        {!shown.length && !hidden.length && <p className="px-2.5 py-3 text-meta text-fg-3">{projects.length ? t.scope.noMatch : t.scope.noProjects}</p>}
      </div>
    </>
  )
}
