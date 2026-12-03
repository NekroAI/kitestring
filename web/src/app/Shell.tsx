import { useEffect, useMemo } from 'react'
import { Link, Outlet, useLocation, useNavigate } from 'react-router'
import { RefIndexProvider } from '../ui/refmark'
import { ArrowLeftRight, BarChart3, Box, FolderCog, FolderGit2, FolderKanban, KeyRound, Layers, LayoutDashboard, ListTodo, Monitor, MoreHorizontal, PanelLeftClose, PanelLeftOpen, Search, Settings2, Share2, WifiOff } from 'lucide-react'
import { useCommsPending, useLiveUpdates } from '../api/queries'
import { useScopesPending } from '../api/workspaces'
import { t } from '../i18n'
import { cx, relTime, useNow, usePref } from '../lib/util'
import { Tip } from '../ui/base'
import { useWorkbench } from './inbox'
import { useTodo } from './desk'
import { usePanelParams } from './nav'
import { AwayBar } from './brief'
import { planState, PlanPanel } from './plans'
import { ApprovalPanel } from './approval'
import { DecisionPanel } from './DecisionPanel'
import { useDecisions, usePlans, useRequirements } from '../api/queries'
import { ReqPanel } from './reqDrawer'
import { SessionPanel } from './SessionPanel'
import { useDraftSweep } from './draft'
import { useCompactSync } from './assign'
import { CommandProvider, KeyCaps, modKey, useCommand, withKey } from './command'
import { ScopeProvider, useScope, type ScopeValue } from './scope'
import { AllProjects, openAllProjects, ScopeSwitch } from './scopeSwitch'
import { countByProject, outsideCount, type Section } from '../lib/scope'
import { Menu, type MenuItem } from '../ui/overlay'
import { Card, Empty } from '../ui/base'

// 页面切换不做进出场动画：路由直接切换，避免闪烁与白屏。

// 侧栏（R-510）：上部是当前范围内的功能，下部是全局功能。
// 范围内：工作台、需求、通讯、资源库、分享、用量；单项目多「项目设置」，工作空间多「工作空间设置」。
type ScopedItem = { page: Section; label: string; icon: typeof Share2; keys?: string; mobile?: boolean }
function scopedNav(sc: ScopeValue): ScopedItem[] {
  const out: ScopedItem[] = [
    { page: '', label: t.nav.home, icon: LayoutDashboard, keys: 'G H', mobile: true },
    { page: 'requirements', label: t.nav.requirements, icon: ListTodo, keys: 'G R', mobile: true },
    { page: 'comms', label: t.nav.comms, icon: ArrowLeftRight, keys: 'G C', mobile: true },
    { page: 'assets', label: t.nav.assets, icon: Box },
    { page: 'shares', label: t.nav.shares, icon: Share2, mobile: true },
    { page: 'usage', label: t.nav.usage, icon: BarChart3 },
  ]
  if (sc.scope.kind === 'project') out.push({ page: 'settings', label: t.nav.projectSettings, icon: FolderCog })
  if (sc.scope.kind === 'workspace') out.push({ page: 'settings', label: t.nav.spaceSettings, icon: Layers })
  return out
}

// 全局：凭据、设备、全局设置（含通知设置）、工作空间管理、全部项目（打开完整列表）。
// 设备和全局设置是同一个设置页的不同分页：设备页签单独列出，其余页签算「全局设置」。
type GlobalItem = { to?: string; label: string; icon: typeof Share2; keys?: string; active: (pathname: string, tab: string | null) => boolean; onClick?: () => void }
const globalNav: GlobalItem[] = [
  { to: '/secrets', label: t.nav.secrets, icon: KeyRound, active: (p) => p === '/secrets' },
  { to: '/settings?tab=devices', label: t.nav.devices, icon: Monitor, active: (p, tab) => p === '/settings' && (!tab || tab === 'devices') },
  { to: '/workspaces', label: t.nav.spaces, icon: Layers, active: (p) => p === '/workspaces' },
  { label: t.nav.allProjects, icon: FolderKanban, keys: 'G P', active: () => false, onClick: openAllProjects },
  { to: '/settings?tab=harness', label: t.nav.globalSettings, icon: Settings2, keys: 'G S', active: (p, tab) => p === '/settings' && !!tab && tab !== 'devices' },
]

// Logo：折纸菱形鸢，四个折面靠明暗分出折痕。
export function Logo({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 128 128" className={className} aria-hidden>
      <g transform="rotate(-10 64 64)">
        <polygon points="64,10 22,54 64,54" fill="#D9503D" />
        <polygon points="64,10 64,54 106,54" fill="#EE7A60" />
        <polygon points="22,54 64,118 64,54" fill="#A9311F" />
        <polygon points="64,54 64,118 106,54" fill="#C2402D" />
      </g>
    </svg>
  )
}

function Count({ n, tone = 'seal' }: { n: number; tone?: 'seal' | 'wait' }) {
  if (!n) return null
  return <span key={n} className={cx('pop flex h-[18px] min-w-[18px] items-center justify-center rounded-full px-1 text-[11px] leading-none font-semibold tabular', tone === 'wait' ? 'bg-wait text-white dark:text-bg' : 'bg-seal text-seal-fg')}>{n > 99 ? '99+' : n}</span>
}

// 通讯旁的黄色数字（R-249，R-478）：长时间未送达、用户能处理的消息（常驻会话超过 30 分钟未收到）；只是排队的待送达不算。不进「待处理」，所以用黄色而不是朱砂
// 分享旁的数字只数待收的访客留言（R-281），同样用黄色：访客留言不挡进行中的工作
// 资源库旁的数字是待审素材数（R-351），同样用黄色：只是提示，不进「待处理」
type Counts = { todo: number; unsent: number; guests: number; assets: number }
function navCount(page: Section, c: Counts): { n: number; tone: 'seal' | 'wait'; tip?: string } {
  if (page === '') return { n: c.todo, tone: 'seal' }
  if (page === 'comms') return { n: c.unsent, tone: 'wait', tip: c.unsent ? t.nav.commsTip(c.unsent) : undefined }
  if (page === 'shares') return { n: c.guests, tone: 'wait', tip: c.guests ? t.share.inbox.pending(c.guests) : undefined }
  if (page === 'assets') return { n: c.assets, tone: 'wait', tip: c.assets ? t.nav.assetsTip(c.assets) : undefined }
  return { n: 0, tone: 'seal' }
}

const tabOf = (search: string) => new URLSearchParams(search).get('tab')

// 侧边栏可折叠成图标栏（R-18）：⌘\ 或底部按钮切换，记在本机。折叠后名称在悬停提示里。
type SideProps = { counts: Counts; commsSearch: string; byProject: Map<string, number>; total: number; outside: number; connected: boolean; collapsed: boolean; onToggle: () => void }
function Sidebar({ counts, commsSearch, byProject, total, outside, connected, collapsed, onToggle }: SideProps) {
  const wb = useWorkbench()
  const sc = useScope()
  const { pathname, search } = useLocation()
  const tab = tabOf(search)
  const now = useNow()
  const { openPalette } = useCommand()
  const c = collapsed
  const itemCls = (active: boolean) => cx('relative flex h-9 w-full items-center gap-2.5 rounded-lg text-sm font-medium whitespace-nowrap transition-colors', c ? 'justify-center' : 'px-2.5', active ? 'bg-surface text-fg shadow-xs' : 'text-fg-2 hover:bg-hover hover:text-fg')
  return (
    <aside className={cx('fixed inset-y-0 left-0 z-30 hidden flex-col overflow-x-hidden overflow-y-auto border-r border-line bg-sunken/60 py-4 transition-[width] duration-200 ease-out lg:flex', c ? 'w-16 px-2.5' : 'w-[232px] px-3')}>
      <div className={cx('mb-6 flex items-center gap-2.5', c ? 'justify-center' : 'px-2')}>
        <Logo className="size-8 shrink-0" />
        {!c && (
          <div className="leading-tight whitespace-nowrap">
            <div className="font-display text-[17px] font-semibold tracking-wider text-fg">{t.app.name}</div>
            <div className="text-[11px] text-fg-3">Kitestring</div>
          </div>
        )}
      </div>
      {/* 搜索与命令（R-127）：⌘K 也能打开 */}
      <Tip side="right" content={c ? withKey(t.cmd.open, 'mod K') : null}>
        <button
          onClick={openPalette}
          aria-label={t.cmd.open}
          className={cx('mb-3 flex h-9 w-full shrink-0 items-center gap-2.5 rounded-lg border border-line bg-surface/70 text-sm whitespace-nowrap text-fg-3 transition-colors hover:border-line-strong hover:text-fg-2', c ? 'justify-center' : 'px-2.5')}
        >
          <Search className="size-4 shrink-0" />
          {!c && (
            <>
              <span className="flex-1 text-left">{t.cmd.open}</span>
              <KeyCaps keys={[modKey, 'K']} />
            </>
          )}
        </button>
      </Tip>
      {/* 范围内的功能 */}
      <nav className="space-y-0.5" aria-label={t.nav.scoped}>
        {scopedNav(sc).map((n) => {
          const k = navCount(n.page, counts)
          const to = n.page === 'comms' ? sc.to('comms', commsSearch) : sc.to(n.page)
          const active = sc.section === n.page
          return (
            <Tip key={n.page} side="right" content={c ? (n.keys ? withKey(k.tip ? `${n.label} · ${k.tip}` : n.label, n.keys) : n.label) : null}>
              <div>
                <Link to={to} viewTransition aria-label={n.label} aria-current={active ? 'page' : undefined} className={itemCls(active)}>
                  <n.icon className="size-[18px] shrink-0" />
                  {!c && <span className="flex-1">{n.label}</span>}
                  {c ? k.n > 0 && <span className={cx('absolute top-1.5 right-2 size-2 rounded-full', k.tone === 'wait' ? 'bg-wait' : 'bg-seal')} /> : <Count n={k.n} tone={k.tone} />}
                </Link>
              </div>
            </Tip>
          )
        })}
      </nav>
      {/* 别的范围的待处理不能看不见（R-510）：点一下回到「全部」 */}
      {outside > 0 && (
        <Tip side="right" content={c ? t.scope.outside(outside) : null}>
          <Link to="/all/" className={cx('mt-2 flex items-center gap-2 rounded-lg text-xs text-seal transition-colors hover:bg-hover', c ? 'h-8 justify-center' : 'px-2.5 py-1.5')}>
            <span className="size-1.5 shrink-0 rounded-full bg-seal" />
            {!c && <span className="min-w-0 flex-1">{t.scope.outside(outside)}</span>}
          </Link>
        </Tip>
      )}

      {/* 全局功能 */}
      {!c && <div className="mt-7 px-2.5 text-xs font-medium whitespace-nowrap text-fg-3">{t.nav.global}</div>}
      <nav className={cx('space-y-0.5', c ? 'mt-5 border-t border-line pt-4' : 'mt-1.5')} aria-label={t.nav.global}>
        {globalNav.map((n) => {
          const active = n.active(pathname, tab)
          const body = (
            <>
              <n.icon className="size-[18px] shrink-0" />
              {!c && <span className="flex-1 text-left">{n.label}</span>}
            </>
          )
          return (
            <Tip key={n.label} side="right" content={c ? (n.keys ? withKey(n.label, n.keys) : n.label) : null}>
              <div>
                {n.to ? (
                  <Link to={n.to} aria-label={n.label} aria-current={active ? 'page' : undefined} className={itemCls(active)}>
                    {body}
                  </Link>
                ) : (
                  <button onClick={n.onClick} aria-label={n.label} className={itemCls(false)}>
                    {body}
                  </button>
                )}
              </div>
            </Tip>
          )
        })}
      </nav>
      {/* 设备在线状态：接在全局功能下面 */}
      <div className={cx('space-y-0.5', c ? 'mt-3' : 'mt-1 pl-3')}>
        {wb.devices
          .filter((d) => !d.revoked)
          .map((d) => {
            const n = wb.sessions.filter((s) => s.device_id === d.id && s.state !== 'ended').length
            const status = d.online ? t.device.online : d.last_seen ? t.device.lastSeen(relTime(d.last_seen, now)) : t.device.never
            return (
              <Tip key={d.id} side="right" content={c ? `${d.name} · ${status}${n ? ` · ${t.device.sessions(n)}` : ''}` : status}>
                <div className={cx('flex items-center gap-2.5 rounded-lg py-1 text-[13px] whitespace-nowrap', c ? 'justify-center' : 'px-2.5')}>
                  <span className={cx('size-2 shrink-0 rounded-full', d.online ? 'bg-run' : 'bg-fg-3/50')} />
                  {!c && <span className={cx('min-w-0 flex-1 truncate', d.online ? 'text-fg-2' : 'text-fg-3')}>{d.name}</span>}
                  {!c && n > 0 && <span className="text-xs text-fg-3 tabular">{n}</span>}
                </div>
              </Tip>
            )
          })}
      </div>

      {/* 左下角：范围切换（R-510） */}
      <div className={cx('mt-auto pt-4', c ? 'flex flex-col items-center gap-1' : '')}>
        <ScopeSwitch byProject={byProject} total={total} outside={outside} compact={c} className={c ? '' : 'w-full border border-line bg-surface/70'} />
        <div className={cx('mt-2 flex items-center gap-2', c ? 'flex-col' : 'px-1')}>
          <Tip side="right" content={connected ? t.conn.live : t.conn.offline}>
            <span className={cx('flex h-8 items-center gap-1.5 px-1.5 text-xs', connected ? 'text-fg-3' : 'text-danger')} aria-label={connected ? t.conn.live : t.conn.offline}>
              <span className={cx('size-1.5 shrink-0 rounded-full', connected ? 'breathe bg-run' : 'animate-pulse bg-danger')} />
              {!connected && !c && <span className="whitespace-nowrap">{t.conn.offlineShort}</span>}
            </span>
          </Tip>
          <Tip side="right" content={`${c ? t.nav.expand : t.nav.collapse} · ⌘\\`}>
            <button onClick={onToggle} aria-label={c ? t.nav.expand : t.nav.collapse} className={cx('flex size-8 items-center justify-center rounded-lg text-fg-3 transition hover:bg-hover hover:text-fg', !c && 'ml-auto')}>
              {c ? <PanelLeftOpen className="size-[18px]" /> : <PanelLeftClose className="size-[18px]" />}
            </button>
          </Tip>
        </div>
      </div>
    </aside>
  )
}

// 手机底部导航（R-510，D-7455）：工作台、需求、通讯、分享常驻，最后一格「更多」。
// 「更多」分两段：范围内（资源库、用量、项目设置 / 工作空间设置，段名写当前范围名）和全局（凭据、设备、工作空间管理、全部项目、全局设置），
// 两段的项目和顺序与桌面侧栏一致；当前所在的页面打勾。
function TabBar({ counts, commsSearch }: { counts: Counts; commsSearch: string }) {
  const sc = useScope()
  const nav = useNavigate()
  const { pathname, search } = useLocation()
  const tab = tabOf(search)
  const all = scopedNav(sc)
  const main = all.filter((n) => n.mobile)
  const rest = all.filter((n) => !n.mobile)
  const moreActive = sc.section === null || rest.some((n) => n.page === sc.section)
  const moreDot = rest.some((n) => navCount(n.page, counts).n > 0)
  const items: MenuItem[] = [
    { type: 'label', label: sc.name || t.nav.scoped },
    ...rest.map((n): MenuItem => ({ label: n.label, icon: <n.icon />, checked: sc.section === n.page, trailing: <Count n={navCount(n.page, counts).n} tone={navCount(n.page, counts).tone} />, onSelect: () => nav(sc.to(n.page)) })),
    { type: 'separator' },
    { type: 'label', label: t.nav.global },
    ...globalNav.map((n): MenuItem => ({ label: n.label, icon: <n.icon />, checked: n.active(pathname, tab), onSelect: () => (n.to ? nav(n.to) : n.onClick?.()) })),
  ]
  const cell = (active: boolean) => cx('flex flex-col items-center gap-0.5 pt-2 pb-1.5 text-[11px] font-medium transition-colors', active ? 'text-accent' : 'text-fg-3')
  return (
    <nav className="pb-safe fixed inset-x-0 bottom-0 z-30 border-t border-line bg-surface/90 backdrop-blur-xl lg:hidden">
      <div className="mx-auto grid max-w-md grid-cols-5">
        {main.map((n) => {
          const k = navCount(n.page, counts)
          return (
            <Link key={n.page} to={n.page === 'comms' ? sc.to('comms', commsSearch) : sc.to(n.page)} viewTransition className={cell(sc.section === n.page)}>
              <span className="relative">
                <n.icon className="size-[22px]" strokeWidth={1.8} />
                <span className="absolute -top-1.5 -right-2.5">
                  <Count n={k.n} tone={k.tone} />
                </span>
              </span>
              {n.label}
            </Link>
          )
        })}
        <Menu
          align="end"
          items={items}
          trigger={
            <button className={cell(moreActive)}>
              <span className="relative">
                <MoreHorizontal className="size-[22px]" strokeWidth={1.8} />
                {moreDot && <span className="absolute -top-0.5 -right-1 size-[7px] rounded-full bg-wait" />}
              </span>
              {t.nav.more}
            </button>
          }
        />
      </div>
    </nav>
  )
}

// 手机顶栏：范围切换放在标题位置（R-510）
function MobileHeader({ connected, byProject, total, outside }: { connected: boolean; byProject: Map<string, number>; total: number; outside: number }) {
  const { openPalette } = useCommand()
  return (
    <header className="pt-safe sticky top-0 z-20 border-b border-line/70 bg-bg/85 backdrop-blur-xl lg:hidden">
      <div className="flex h-12 items-center gap-1 px-4">
        <Logo className="size-6 shrink-0" />
        <ScopeSwitch byProject={byProject} total={total} outside={outside} className="-ml-1 max-w-[60vw]" />
        {!connected && (
          <span className="ml-auto flex items-center gap-1.5 text-xs text-danger">
            <WifiOff className="size-4" />
            {t.conn.offline}
          </span>
        )}
        <button onClick={openPalette} aria-label={t.cmd.open} className={cx('-mr-2 flex size-10 shrink-0 items-center justify-center rounded-lg text-fg-2 transition active:scale-95 active:bg-hover', connected && 'ml-auto')}>
          <Search className="size-5" />
        </button>
      </div>
    </header>
  )
}

// 网址里的项目不存在（合并、删除后的旧链接）
function ScopeMissing() {
  return (
    <Card>
      <Empty icon={<FolderGit2 />} title={t.scope.notFound} action={<Link to="/all/" className="text-sm text-accent">{t.scope.backAll}</Link>}>
        {t.scope.notFoundSub}
      </Empty>
    </Card>
  )
}

export function Shell() {
  return (
    <ScopeProvider>
      <ShellBody />
    </ScopeProvider>
  )
}

function ShellBody() {
  const sc = useScope()
  const now = useNow()
  const connected = useLiveUpdates(true)
  useDraftSweep() // 对象关闭后自动清掉它的输入草稿（R-202）
  useCompactSync() // 上下文圆环 / 建议压缩用设置里的阈值（R-224、R-225）
  const wb = useWorkbench()
  const todoAll = useTodo(wb) // 与工作台「待处理」同一口径（全部项目）
  const byProject = useMemo(() => countByProject(todoAll), [todoAll])
  const todo = todoAll.filter((a) => sc.inScope(a.projectId)).length
  const outside = outsideCount(todoAll, sc.scope, sc.members)
  const pending = useCommsPending().data
  const pendIn = (pending?.projects ?? []).filter((p) => sc.inScope(p.project_id))
  const unsent = pendIn.reduce((n, p) => n + p.count, 0)
  // 点「通讯」时有待送达就只看未送达（R-288）；通讯页按范围合并查看多个项目
  const commsSearch = pendIn.length ? 'unsent=1' : ''
  // 待收的访客留言按所属项目过滤；待审素材取后端各范围汇总（R-510）
  const sp = useScopesPending().data
  const cur = sc.scope
  const assets =
    cur.kind === 'all'
      ? (sp?.assets_pending ?? 0)
      : cur.kind === 'project'
        ? ((sp?.projects ?? []).find((x) => x.project_id === cur.id)?.assets_pending ?? 0)
        : ((sp?.spaces ?? []).find((x) => x.space_id === cur.id)?.assets_pending ?? 0)
  const counts: Counts = { todo, unsent, guests: wb.guests.filter((g) => sc.inScope(g.project_id)).length, assets }
  const { session, req, plan, ask, dec, close } = usePanelParams()
  // 在等你的计划（待批准、待阶段验收）一律在审批抽屉里处理（R-177）：?plan= 打开它时落到审批抽屉
  const plans = usePlans()
  const decisions = useDecisions()
  const reqs = useRequirements()
  const px = plan ? (plans.data ?? []).find((x) => x.code === plan) : undefined
  const planAsk = px && planState(px).needsYou ? `${planState(px).tone === 'approve' ? 'p' : 'g'}:${px.code}` : null
  // 待答复的决策经 ?d= 打开时同样落到审批抽屉；非 pending 历史决策在统一右侧抽屉展示只读详情（R-432）
  const dx = dec ? (decisions.data ?? []).find((x) => x.code === dec) : undefined
  const decAsk =
    dx && dx.status === 'pending'
      ? dx.requirement_code && (reqs.data ?? []).find((r) => r.code === dx.requirement_code)?.status === 'review'
        ? `r:${dx.requirement_code}`
        : `d:${dx.code}`
      : null
  const [collapsed, setCollapsed] = usePref('ks.sidebar.collapsed', false)
  // 侧边栏宽度给其它固定定位的元素用（如工作台底部的批量操作条）
  useEffect(() => document.documentElement.style.setProperty('--sidebar-w', collapsed ? '4rem' : '232px'), [collapsed])
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key === '\\') {
        e.preventDefault()
        setCollapsed(!collapsed)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [collapsed, setCollapsed])

  // 标签页标题：数字是全部范围的待处理，别的范围有事时也能从标签上看到
  const total = todoAll.length
  useEffect(() => {
    document.title = total ? `(${total}) ${t.app.fullName}` : t.app.fullName
  }, [total])
  const home = sc.section === ''
  const full = home || sc.section === 'assets' || sc.section === 'comms'

  return (
    <RefIndexProvider>
    <CommandProvider>
    <div className="min-h-dvh">
      <Sidebar counts={counts} commsSearch={commsSearch} byProject={byProject} total={total} outside={outside} connected={connected} collapsed={collapsed} onToggle={() => setCollapsed(!collapsed)} />
      <MobileHeader connected={connected} byProject={byProject} total={total} outside={outside} />
      <main className={cx('pb-24 transition-[padding] duration-200 ease-out', full ? 'lg:pb-5' : 'lg:pb-10', collapsed ? 'lg:pl-16' : 'lg:pl-[232px]')}>
        {/* 工作台是一屏驾驶舱，用满任意宽度（R-170，去掉原来 1880px 的上限）；资源库与通讯页同样铺满全屏、各栏独立滚动（R-383、R-424）；
            需求池盘面随屏幕一直放宽到 3600px（R-133，2K / 4K / 21:9 用满），其余页面保持 1360px 的阅读宽度 */}
        <div className={cx('mx-auto px-4 pt-5 sm:px-6 lg:px-10', full ? 'lg:pt-6' : 'lg:pt-9', full ? '' : sc.section === 'requirements' ? 'max-w-[3600px]' : 'max-w-[1360px]')}>
          {!home && <AwayBar now={now} />}
          {sc.missing && sc.section !== null ? <ScopeMissing /> : <Outlet />}
        </div>
      </main>
      <TabBar counts={counts} commsSearch={commsSearch} />
      <AllProjects byProject={byProject} />
      <SessionPanel sessionKey={session} onClose={close} />
      <ReqPanel refId={req} onClose={close} />
      <PlanPanel code={planAsk ? null : plan} onClose={close} />
      <DecisionPanel code={decAsk ? null : dec} onClose={close} />
      <ApprovalPanel askKey={ask ?? planAsk ?? decAsk} onClose={close} />
    </div>
    </CommandProvider>
    </RefIndexProvider>
  )
}
