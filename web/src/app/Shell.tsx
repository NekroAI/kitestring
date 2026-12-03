import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, Outlet, useLocation } from 'react-router'
import { RefIndexProvider } from '../ui/refmark'
import { FolderGit2, MoreHorizontal, PanelLeftClose, PanelLeftOpen, Search, WifiOff } from 'lucide-react'
import { useAuthStatus, useCommsPending, useLiveUpdates } from '../api/queries'
import { useScopesPending } from '../api/workspaces'
import { t } from '../i18n'
import { cx, relTime, useMedia, useNow } from '../lib/util'
import { readCollapsed, tierOf, WIDE_MIN, writeCollapsed, type SideTier } from '../lib/sidebar'
import { Tip } from '../ui/base'
import { useWorkbench } from './inbox'
import { useTodo } from './desk'
import { useHistoryLog, usePanelParams } from './nav'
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
import { ScopeProvider, useScope } from './scope'
import { AllProjects, MobileScopeTrigger, openScopePanel, PendCount, ScopePanel, ScopeSwitch } from './scopeSwitch'
import { countByProject, outsideCount } from '../lib/scope'
import { Card, Empty } from '../ui/base'
import { globalNav, navCount, scopedNav, ShellCtx, type Counts } from './shellNav'

// 页面切换不做进出场动画：路由直接切换，避免闪烁与白屏。

// 侧栏（R-510）：上部是当前范围内的功能，下部是全局功能；导航项定义见 shellNav.tsx。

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
    <aside className={cx('fixed inset-y-0 left-0 z-30 hidden flex-col overflow-x-hidden overflow-y-auto border-r border-line bg-sunken/60 py-4 transition-[width] duration-200 ease-out pc:flex', c ? 'w-16 px-2.5' : 'w-[232px] px-3')}>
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

// 手机底部导航（R-510，D-7455）：悬浮玻璃胶囊，工作台、需求、通讯、分享常驻，最后一格「更多」（独立页 /…/more）。
// 选中项下面是一块滑块，换页时弹簧位移；胶囊上方一段底色渐隐，内容滑到栏下时不被硬切。
// 工作台旁是朱砂数字（待处理）；通讯、分享、更多（资源库待审）旁是藤黄小点，语义同侧栏。
function TabBar({ counts, commsSearch }: { counts: Counts; commsSearch: string }) {
  const sc = useScope()
  const all = scopedNav(sc)
  const main = all.filter((n) => n.mobile)
  const rest = all.filter((n) => !n.mobile)
  const moreTip = rest
    .map((n) => navCount(n.page, counts).tip)
    .filter(Boolean)
    .join(t.common.sep)
  const cells = [
    ...main.map((n) => {
      const k = navCount(n.page, counts)
      return { key: n.page, to: n.page === 'comms' ? sc.to('comms', commsSearch) : sc.to(n.page), label: n.label, icon: n.icon, active: sc.section === n.page, n: k.tone === 'seal' ? k.n : 0, dot: k.tone === 'wait' && k.n > 0, tip: k.tip }
    }),
    { key: 'more', to: sc.to('more'), label: t.nav.more, icon: MoreHorizontal, active: sc.section === 'more' || sc.section === null || rest.some((n) => n.page === sc.section), n: 0, dot: !!moreTip, tip: moreTip || undefined },
  ]
  const at = cells.findIndex((c) => c.active)
  return (
    <>
      {/* 渐隐照搬 nekro-nxt 的做法：胶囊下半段近乎不透明，往上淡到透明，文字滑到栏下不和标签叠在一起 */}
      <div
        aria-hidden
        data-tabbar=""
        className="pointer-events-none fixed inset-x-0 bottom-0 z-20 h-[calc(var(--chrome-bottom)+40px)] pc:hidden"
        style={{ background: 'linear-gradient(to top, color-mix(in srgb, var(--bg) 88%, transparent) var(--nav-gap), color-mix(in srgb, var(--bg) 50%, transparent) calc(var(--nav-gap) + 36px), transparent)' }}
      />
      <nav aria-label={t.nav.scoped} data-tabbar="" className="glass fixed right-[calc(12px+var(--safe-r))] bottom-(--nav-gap) left-[calc(12px+var(--safe-l))] z-30 h-(--nav-h) rounded-full shadow-sh3 pc:hidden">
        <div className="relative mx-auto grid h-full max-w-md grid-cols-5 p-1">
          {at >= 0 && (
            <span
              aria-hidden
              className="absolute inset-y-1 left-1 w-[calc((100%-8px)/5)] rounded-full bg-reply-soft transition-transform duration-(--dur-3) ease-(--spring) dark:bg-surface-3 dark:shadow-[var(--hl)]"
              style={{ transform: `translateX(${at * 100}%)` }}
            />
          )}
          {cells.map((c) => (
            <Link
              key={c.key}
              to={c.to}
              viewTransition
              aria-current={c.active ? 'page' : undefined}
              aria-label={c.tip ? `${c.label}${t.common.sep}${c.tip}` : c.label}
              className={cx('relative z-[1] flex flex-col items-center justify-center gap-0.5 rounded-full text-[11px] font-medium transition-[color,transform] duration-(--dur-1) active:scale-95', c.active ? 'text-seal dark:text-accent' : 'text-fg-3')}
            >
              <span className="relative">
                <c.icon className="size-[22px]" strokeWidth={c.active ? 2 : 1.8} />
                {c.n > 0 && (
                  <span className="absolute -top-1.5 -right-2.5">
                    <Count n={c.n} />
                  </span>
                )}
                {c.dot && <span className="absolute -top-0.5 -right-1 size-[7px] rounded-full bg-wait ring-2 ring-surface" />}
              </span>
              {c.label}
            </Link>
          ))}
        </div>
      </nav>
    </>
  )
}

// 手机顶栏（R-510）：44px 玻璃材质。标题位是范围切换（字形方块、名称、▾），点开从顶栏下方落下范围面板；
// 右侧依次是其他范围的待处理数（只在别的范围有事时出现，点开同一块面板看在哪个范围）、连接状态点、搜索。
function MobileHeader({ connected, outside }: { connected: boolean; outside: number }) {
  const { openPalette } = useCommand()
  const icon = 'press tap flex size-10 shrink-0 items-center justify-center rounded-full text-fg-2'
  return (
    <header className="glass sticky top-0 z-30 border-b border-line/70 pt-(--safe-t) pc:hidden">
      <div className="flex h-(--bar-h) items-center gap-1 pr-[calc(6px+var(--safe-r))] pl-[calc(10px+var(--safe-l))]">
        <MobileScopeTrigger className="max-w-[62vw]" />
        <span className="flex-1" />
        {outside > 0 && (
          <button onClick={openScopePanel} aria-label={t.scope.outside(outside)} className={icon}>
            <PendCount n={outside} big />
          </button>
        )}
        {connected ? (
          <span role="img" aria-label={t.conn.live} className="flex size-8 shrink-0 items-center justify-center">
            <span className="breathe size-2 rounded-full bg-run" />
          </span>
        ) : (
          <span role="img" aria-label={t.conn.offline} className="flex h-8 shrink-0 items-center gap-1 px-1 text-xs text-danger">
            <WifiOff className="size-4" />
            {t.conn.offlineShort}
          </span>
        )}
        <button onClick={openPalette} aria-label={t.cmd.open} className={icon}>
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

// 侧栏折叠（R-520）：768～1179 默认折叠、1180 以上默认展开；手动切换后按宽度档分别记住（lib/sidebar.ts）
const local = () => {
  try {
    return window.localStorage
  } catch {
    return null
  }
}
function useSidebarCollapsed(): [boolean, (v: boolean) => void] {
  const tier: SideTier = useMedia(`(min-width: ${WIDE_MIN}px)`) ? 'wide' : tierOf(0)
  const [st, setSt] = useState(() => ({ tier, v: readCollapsed(tier, local()) }))
  const v = st.tier === tier ? st.v : readCollapsed(tier, local())
  const set = useCallback(
    (nv: boolean) => {
      writeCollapsed(tier, nv, local())
      setSt({ tier, v: nv })
    },
    [tier],
  )
  return [v, set]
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
  const version = useAuthStatus().data?.version ?? ''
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
  useHistoryLog() // 手机全屏详情页的返回要知道上一条历史记录（R-510）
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
  const [collapsed, setCollapsed] = useSidebarCollapsed()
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

  const info = useMemo(() => ({ counts, byProject, total, outside, connected, version }), [counts.todo, counts.unsent, counts.guests, counts.assets, byProject, total, outside, connected, version]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <RefIndexProvider>
    <CommandProvider>
    <ShellCtx value={info}>
    <div className="min-h-dvh">
      <Sidebar counts={counts} commsSearch={commsSearch} byProject={byProject} total={total} outside={outside} connected={connected} collapsed={collapsed} onToggle={() => setCollapsed(!collapsed)} />
      <MobileHeader connected={connected} outside={outside} />
      <main className={cx('pb-chrome transition-[padding] duration-200 ease-out', full ? 'pc:pb-5' : 'pc:pb-10', collapsed ? 'pc:pl-16' : 'pc:pl-[232px]')}>
        {/* 工作台是一屏驾驶舱，用满任意宽度（R-170，去掉原来 1880px 的上限）；资源库与通讯页同样铺满全屏、各栏独立滚动（R-383、R-424）；
            需求池盘面随屏幕一直放宽到 3600px（R-133，2K / 4K / 21:9 用满），其余页面保持 1360px 的阅读宽度 */}
        <div className={cx('mx-auto px-4 pt-5 sm:px-6 lg:px-10', full ? 'pc:pt-6' : 'pc:pt-9', full ? '' : sc.section === 'requirements' ? 'max-w-[3600px]' : 'max-w-[1360px]')}>
          {!home && <AwayBar now={now} />}
          {sc.missing && sc.section !== null ? <ScopeMissing /> : <Outlet />}
        </div>
      </main>
      <TabBar counts={counts} commsSearch={commsSearch} />
      <AllProjects byProject={byProject} />
      <ScopePanel byProject={byProject} total={total} />
      <SessionPanel sessionKey={session} onClose={close} />
      <ReqPanel refId={req} onClose={close} />
      <PlanPanel code={planAsk ? null : plan} onClose={close} />
      <DecisionPanel code={decAsk ? null : dec} onClose={close} />
      <ApprovalPanel askKey={ask ?? planAsk ?? decAsk} onClose={close} />
    </div>
    </ShellCtx>
    </CommandProvider>
    </RefIndexProvider>
  )
}
