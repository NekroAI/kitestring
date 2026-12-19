import { Fragment, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link, Outlet, useLocation } from 'react-router'
import { DropdownMenu } from 'radix-ui'
import { RefIndexProvider } from '../ui/refmark'
import { Crash } from '../ui/crash'
import { lazyNamed } from '../ui/lazy'
import { Check, Contrast, FolderGit2, Moon, PanelLeftClose, PanelLeftOpen, Search, Sun, WifiOff } from 'lucide-react'
import { useAuthStatus, useCommsPending, useLiveUpdates } from '../api/queries'
import { useScopesPending } from '../api/workspaces'
import { t } from '../i18n'
import { cx, relTime, useMedia, useNow } from '../lib/util'
import { readSidebarCollapsed, tierOf, WIDE_MIN, writeSidebarCollapsed, type SideContext, type SideTier } from '../lib/sidebar'
import { useTheme, type ThemePref } from '../lib/theme'
import { Tip } from '../ui/base'
import { useWorkbench } from './inbox'
import { useTodo } from './desk'
import { useHistoryLog, usePanelParams } from './nav'
import { useTabHistory } from './tabHistory'
import { useMobileMode } from '../mobile/mode'
import { MobileShell } from '../mobile/shell/MobileShell'
import { AwayBar } from './brief'
import { planState, PlanPanel } from './plans'
import { ReqPanel } from './reqDrawer'
import { useDecisions, usePlans, useRequirements } from '../api/queries'
import { useDraftSweep } from './draft'
import { useCompactSync } from './assign'
import { usePushNotificationSync } from '../lib/push'
import { CommandProvider, modKey, useCommand, withKey } from './command'
import { ScopeProvider, useScope } from './scope'
import { Num, ScopePanel, ScopeTitle } from './scopeSwitch'
import { countByProject, outsideCount } from '../lib/scope'
import { parseCommsUrl, sessionUnreadCount, teamCommsHref } from '../lib/workspace'
import { Card, Empty } from '../ui/base'
import { globalNav, navCount, scopedNav, ShellCtx, type Counts } from './shellNav'
import { SideChannels } from './discuss/side'
import { SessionRenameHost } from './SessionRenameDialog'

// 重型会话与审批面板按需分包：首屏冷启动不解析这些模块；首次打开后保留挂载，桌面退出动效不受影响。
const SessionPanel = lazyNamed(() => import('./SessionPanel'), (m) => m.SessionPanel, { fallback: null })
const DecisionPanel = lazyNamed(() => import('./DecisionPanel'), (m) => m.DecisionPanel, { fallback: null })
const ApprovalPanel = lazyNamed(() => import('./approval'), (m) => m.ApprovalPanel, { fallback: null })

// 页面切换不做进出场动画：路由直接切换，避免闪烁与白屏。

// 导航项定义见 shellNav.tsx：侧栏、手机底部导航和「更多」页共用。

// Logo：折纸菱形鸢，四个折面靠明暗分出折痕。
export function Logo({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 128 128" className={className} aria-hidden>
      <g transform="rotate(-10 64 64)">
        <polygon points="64,10 22,54 64,54" fill="#D9503D" />
        <polygon points="64,10 64,54 106,54" fill="#EE7A60" />
        <polygon points="22,54 64,118 64,54" fill="#A9311F" />
        <polygon points="64,54 106,54 64,118" fill="#C2402D" />
      </g>
    </svg>
  )
}

const tabOf = (search: string) => new URLSearchParams(search).get('tab')

// 主题切换（R-538）：深色（月亮）/ 浅色（太阳）/ 跟随系统（半圆），点开三选一小菜单，与「设置 → 外观」共享同一份状态。
const THEME_OPTS: { v: ThemePref; icon: typeof Sun; label: () => string }[] = [
  { v: 'system', icon: Contrast, label: () => t.theme.system },
  { v: 'light', icon: Sun, label: () => t.theme.light },
  { v: 'dark', icon: Moon, label: () => t.theme.dark },
]

function ThemeToggle({ collapsed }: { collapsed: boolean }) {
  const [pref, setPref] = useTheme()
  const [open, setOpen] = useState(false)
  const Icon = pref === 'dark' ? Moon : pref === 'light' ? Sun : Contrast
  const tip = t.theme.label(t.theme[pref])
  return (
    <DropdownMenu.Root open={open} onOpenChange={setOpen}>
      <Tip side={collapsed ? 'right' : 'top'} content={tip} disabled={open}>
        <DropdownMenu.Trigger asChild>
          <button
            type="button"
            data-theme-toggle=""
            data-theme-pref={pref}
            aria-label={tip}
            className={cx('flex size-[30px] items-center justify-center rounded-lg text-fg-3 transition hover:bg-wash-2 hover:text-fg dark:text-fg-2 dark:hover:text-fg', open && 'bg-wash-2 text-fg dark:text-fg')}
          >
            <Icon className="size-4" />
          </button>
        </DropdownMenu.Trigger>
      </Tip>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          side={collapsed ? 'right' : 'top'}
          align={collapsed ? 'end' : 'start'}
          sideOffset={6}
          collisionPadding={8}
          onCloseAutoFocus={(e) => e.preventDefault()}
          className="menu-pop z-50 min-w-[144px] rounded-xl border border-line bg-surface p-1 shadow-pop"
        >
          {THEME_OPTS.map((o) => {
            const active = pref === o.v
            return (
              <DropdownMenu.Item
                key={o.v}
                data-theme-opt={o.v}
                onSelect={() => setPref(o.v)}
                className="flex cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm text-fg outline-none select-none data-[highlighted]:bg-hover pointer-coarse:py-2.5"
              >
                <span className={cx('flex size-4 shrink-0 items-center justify-center [&_svg]:size-4', active ? 'text-accent' : 'text-fg-3')}>
                  <o.icon />
                </span>
                <span className="min-w-0 flex-1 truncate">{o.label()}</span>
                {active && <Check className="size-4 shrink-0 text-accent" />}
              </DropdownMenu.Item>
            )
          })}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}

// 侧栏（R-520，方向 C「题签」；R-538 底部区域）：
// 顶部是当前空间的题签（点开空间切换）与搜索，中间是当前空间内的导航（独立纵向滚动，窗口矮时不与底部重叠），
// 底部固定区域是「— 全局 —」三格（凭据、设备、设置）紧贴最底一行（左主题切换、右收起按钮，断线时显示红色提示）。
// 可折叠成图标栏（R-18）：⌘\ 或底部按钮切换，按宽度档记在本机（lib/sidebar.ts）；折叠后空间变成一枚「印」，全局三图标和主题按钮在收起按钮正上方。
type SideProps = { counts: Counts; commsSearch: string; outside: number; connected: boolean; collapsed: boolean; sideContext: SideContext; animate: boolean; onToggle: () => void }
function Sidebar({ counts, outside, connected, collapsed, sideContext, animate, onToggle }: SideProps) {
  const sc = useScope()
  const { pathname, search } = useLocation()
  const tab = tabOf(search)
  const { openPalette } = useCommand()
  const c = collapsed
  // 选中项左侧的朱砂竖线贴着侧栏边：展开时侧栏左内边距 14px，折叠时 14px（68 宽、40 宽的条目居中）
  const bar = "before:absolute before:top-[9px] before:bottom-[9px] before:left-[-14px] before:w-[3px] before:rounded-r-[3px] before:bg-seal before:content-['']"
  const itemCls = (active: boolean) =>
    cx(
      'relative flex shrink-0 items-center rounded-[9px] whitespace-nowrap transition-colors outline-none focus-visible:ring-2 focus-visible:ring-(--ring) [&_svg]:shrink-0',
      c ? 'h-[38px] w-10 justify-center [&_svg]:size-[18px]' : 'h-[35px] w-full gap-[11px] px-2.5 text-sm [&_svg]:size-4',
      active ? cx('bg-wash-2 font-semibold text-fg [&_svg]:text-fg', bar) : 'text-fg-2 hover:bg-wash hover:text-fg [&_svg]:text-fg-3 dark:[&_svg]:text-fg-2 dark:hover:[&_svg]:text-fg',
    )
  return (
    <aside
      data-sidebar-collapsed={collapsed ? '1' : '0'}
      data-sidebar-context={sideContext}
      className={cx(
        'side-paper fixed inset-y-0 left-0 z-30 hidden flex-col overflow-hidden pc:flex',
        animate && 'transition-[width] duration-200 ease-out',
        c ? 'w-[68px]' : 'w-[248px]',
      )}
    >
      <div className={cx('flex shrink-0 flex-col px-3.5', c && 'items-center')}>
        <ScopeTitle collapsed={c} outside={outside} />
        {/* 搜索与命令（R-127）：⌘K 也能打开 */}
        <Tip side="right" content={c ? withKey(t.cmd.open, 'mod K') : null}>
          <button
            onClick={openPalette}
            aria-label={t.cmd.open}
            className={cx(
              'flex shrink-0 items-center rounded-[9px] text-[13px] whitespace-nowrap text-fg-3 transition-colors hover:text-fg-2',
              c ? 'mt-2.5 mb-1.5 h-9 w-10 justify-center hover:bg-wash' : 'mt-3 mb-3.5 h-8 w-full gap-[9px] bg-wash px-2.5 hover:bg-wash-2',
            )}
          >
            <Search className="size-4 shrink-0 dark:text-fg-2" />
            {!c && (
              <>
                <span className="flex-1 text-left">{t.cmd.open}</span>
                <span className="text-[11px] tracking-[0.08em] text-fg-3/70 dark:text-fg-3">{modKey}K</span>
              </>
            )}
          </button>
        </Tip>
      </div>

      {/* 范围内的功能：独立纵向滚动，窗口矮时不与底部区域重叠 */}
      <nav data-sidebar-nav="" className={cx('flex min-h-0 flex-1 flex-col gap-px overflow-x-hidden overflow-y-auto px-3.5 pb-2', c && 'items-center')} aria-label={t.nav.scoped}>
        {scopedNav(sc).map((n) => {
          const k = navCount(n.page, counts)
          const to = sc.to(n.page)
          const active = sc.section === n.page
          const isCommsWithUnsent = n.page === 'comms' && counts.unsent > 0
          return (
            <div key={n.page} className={cx('relative flex items-center', c ? 'w-10 justify-center' : 'w-full')}>
              <Tip side="right" content={c ? (n.keys ? withKey(k.tip ? `${n.label} · ${k.tip}` : n.label, n.keys) : k.tip ? `${n.label} · ${k.tip}` : n.label) : (k.tip ?? null)}>
                <Link to={to} viewTransition aria-label={k.tip ? `${n.label}${t.common.sep}${k.tip}` : n.label} aria-current={active ? 'page' : undefined} className={cx(itemCls(active), !c && isCommsWithUnsent && 'pr-8')}>
                  <n.icon />
                  {!c && <span className="flex-1">{n.label}</span>}
                  {c ? (
                    (k.n > 0 || isCommsWithUnsent) && (
                      <span className={cx('absolute top-[7px] right-[7px] size-1.5 rounded-full ring-2 ring-sunken', k.n > 0 ? 'bg-reply' : 'bg-wait')} />
                    )
                  ) : (
                    <Num n={k.n} tone={k.tone} />
                  )}
                </Link>
              </Tip>
              {/* 导航上的团队未送达异常徽标独立直达 view=team&unsent=1，不再劫持普通会话导航（R-905 §1） */}
              {!c && isCommsWithUnsent && (
                <Tip side="right" content={t.nav.commsTeamTip(counts.unsent)}>
                  <Link
                    to={teamCommsHref(sc.scope, { unsent: true })}
                    data-nav-unsent-badge=""
                    aria-label={t.nav.commsTeamTip(counts.unsent)}
                    className="absolute right-1.5 flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-wait px-1 text-[11px] font-semibold text-bg tabular transition hover:opacity-90"
                  >
                    {counts.unsent > 99 ? '99+' : counts.unsent}
                  </Link>
                </Tip>
              )}
            </div>
          )
        })}
        {/* 进行中的讨论（R-556）：排在当前空间的菜单下面，细线隔开 */}
        <SideChannels collapsed={c} itemCls={itemCls} />
      </nav>

      {/* 底部区域（R-538）：固定在侧栏底部，包含「全局」三格与最底一行（主题切换 + 收起按钮） */}
      <div data-sidebar-bottom="" className={cx('flex shrink-0 flex-col px-3.5', c && 'items-center')}>
        {/* 全局：展开态细线标题下三格横排；折叠态三图标在分界线上方，与下方主题 / 展开按钮分隔 */}
        {!c && (
          <div className="mx-0.5 mt-2 mb-2 flex shrink-0 items-center gap-2.5 text-[11px] tracking-[0.3em] text-fg-3/75 dark:text-fg-3 before:h-px before:flex-1 before:bg-linear-to-r before:from-transparent before:to-line-strong after:h-px after:flex-1 after:bg-linear-to-r after:from-line-strong after:to-transparent">
            {t.nav.global}
          </div>
        )}
        <nav className={cx('shrink-0', c ? 'flex flex-col gap-0.5 pt-2' : 'grid grid-cols-3 gap-1')} aria-label={t.nav.global}>
          {globalNav.map((n) => {
            const active = n.active(pathname, tab)
            const tip = n.key === 'devices' ? <DevicesTip /> : c ? (n.keys ? withKey(n.label, n.keys) : n.label) : null
            return (
              <Tip key={n.key} side="right" content={tip}>
                <Link
                  to={n.to}
                  aria-label={n.label}
                  aria-current={active ? 'page' : undefined}
                  className={cx(
                    'relative flex items-center justify-center rounded-[11px] transition-colors outline-none focus-visible:ring-2 focus-visible:ring-(--ring) [&_svg]:size-[18px]',
                    c ? 'h-[38px] w-10' : 'h-[58px] flex-col gap-1.5 text-[12.5px]',
                    active ? cx('bg-wash-2 font-semibold text-fg [&_svg]:text-fg', c && bar) : 'text-fg-2 hover:bg-wash hover:text-fg [&_svg]:text-fg-3 dark:[&_svg]:text-fg-2 dark:hover:[&_svg]:text-fg',
                  )}
                >
                  <n.icon />
                  {!c && <span>{n.label}</span>}
                  {n.key === 'devices' && <DevicesDot className={c ? 'top-2 right-2' : 'top-3 left-[calc(50%+6px)]'} />}
                </Link>
              </Tip>
            )
          })}
        </nav>
        {c && <div aria-hidden data-collapsed-divider="" className="mx-auto my-2 h-px w-6 shrink-0 bg-line-strong" />}

        {/* 最底一行：连接正常时不显示状态（R-520 D-7878），断线时出现红色提示；展开态左主题右收起，折叠态主题在收起正上方 */}
        <div className={cx('flex shrink-0 items-center gap-1 pb-3', c ? 'flex-col' : 'w-full pt-2.5')}>
          {!c && <ThemeToggle collapsed={false} />}
          {!connected && (
            <Tip side="right" content={t.conn.offline}>
              <span role="status" className="flex h-7 items-center gap-1.5 rounded-[7px] px-1.5 text-xs whitespace-nowrap text-danger">
                <WifiOff className="size-3.5 shrink-0 animate-pulse" />
                {!c && t.conn.offlineShort}
              </span>
            </Tip>
          )}
          {c && <ThemeToggle collapsed={true} />}
          <Tip side="right" content={withKey(c ? t.nav.expand : t.nav.collapse, 'mod \\')}>
            <button onClick={onToggle} aria-label={c ? t.nav.expand : t.nav.collapse} className={cx('flex size-[30px] items-center justify-center rounded-lg text-fg-3 transition hover:bg-wash-2 hover:text-fg dark:text-fg-2 dark:hover:text-fg', !c && 'ml-auto')}>
              {c ? <PanelLeftOpen className="size-4" /> : <PanelLeftClose className="size-4" />}
            </button>
          </Tip>
        </div>
      </div>
    </aside>
  )
}

// 设备格（R-520）：设备页是唯一入口；有设备在线时格子上一个石绿点，悬停列出每台设备的在线状态和会话数（运行中、待命、空闲，不含失联）
function useDeviceRows() {
  const wb = useWorkbench()
  const now = useNow()
  return wb.devices
    .filter((d) => !d.revoked)
    .map((d) => ({
      id: d.id,
      name: d.name,
      online: !!d.online,
      status: d.online ? t.device.online : d.last_seen ? t.device.lastSeen(relTime(d.last_seen, now)) : t.device.never,
      sessions: wb.sessions.filter((s) => s.device_id === d.id && s.state !== 'ended' && s.state !== 'lost').length,
    }))
}
function DevicesDot({ className }: { className?: string }) {
  const on = useDeviceRows().some((d) => d.online)
  if (!on) return null
  return <span aria-hidden className={cx('absolute size-1.5 rounded-full bg-run ring-2 ring-sunken', className)} />
}
function DevicesTip() {
  const rows = useDeviceRows()
  if (!rows.length) return <span>{t.nav.devicesNone}</span>
  return (
    <div className="py-0.5">
      <div className="mb-1 font-medium">{t.nav.devicesHead(rows.filter((d) => d.online).length, rows.length)}</div>
      <div className="grid grid-cols-[auto_auto_auto] items-center gap-x-3 gap-y-0.5">
        {rows.map((d) => (
          <Fragment key={d.id}>
            <span className="flex min-w-0 items-center gap-1.5">
              <span className={cx('size-1.5 shrink-0 rounded-full', d.online ? 'bg-run' : 'bg-bg/40')} />
              <span className="truncate">{d.name}</span>
            </span>
            <span className={d.online ? '' : 'opacity-70'}>{d.status}</span>
            <span className="text-right tabular opacity-70">{d.sessions ? t.device.sessions(d.sessions) : ''}</span>
          </Fragment>
        ))}
      </div>
      <div className="mt-1.5 opacity-70">{t.nav.devicesNote}</div>
    </div>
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

// 侧栏折叠（R-520 / R-905 §11.2）：
// - 普通页面：768～1179 默认折叠、1180 以上默认展开；
// - 会话工作区（/comms）：桌面初次默认 68px 图标模式，与普通页面偏好完全隔离，切路由不闪宽栏。
const local = () => {
  try {
    return window.localStorage
  } catch {
    return null
  }
}
function useSidebarCollapsed(context: SideContext): [boolean, (v: boolean) => void] {
  const tier: SideTier = useMedia(`(min-width: ${WIDE_MIN}px)`) ? 'wide' : tierOf(0)
  const [st, setSt] = useState(() => ({ tier, context, v: readSidebarCollapsed(tier, context, local()) }))
  const v = st.tier === tier && st.context === context ? st.v : readSidebarCollapsed(tier, context, local())
  const set = useCallback(
    (nv: boolean) => {
      writeSidebarCollapsed(tier, context, nv, local())
      setSt({ tier, context, v: nv })
    },
    [tier, context],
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
  const { pathname, search } = useLocation()
  const now = useNow()
  const connected = useLiveUpdates(true)
  const version = useAuthStatus().data?.version ?? ''
  useDraftSweep() // 对象关闭后自动清掉它的输入草稿（R-202）
  useCompactSync() // 上下文圆环 / 建议压缩用设置里的阈值（R-224、R-225）
  usePushNotificationSync(true) // 打开纸鸢或回到前台时清理已处理的系统推送通知（R-647）
  const wb = useWorkbench()
  const todoAll = useTodo(wb) // 与工作台「待处理」同一口径（全部项目）
  const byProject = useMemo(() => countByProject(todoAll), [todoAll])
  const todo = todoAll.filter((a) => (a.kind === 'alert' && !a.projectId) || sc.inScope(a.projectId)).length
  const outside = outsideCount(
    todoAll.filter((a) => !(a.kind === 'alert' && !a.projectId)),
    sc.scope,
    sc.members,
  )
  const pending = useCommsPending().data
  const pendIn = (pending?.projects ?? []).filter((p) => sc.inScope(p.project_id))
  const unsent = pendIn.reduce((n, p) => n + p.count, 0)
  const unread = wb.sessions.filter((s) => sc.inScope(s.project_id)).reduce((n, s) => n + sessionUnreadCount(s), 0)
  // 普通导航不再被未送达劫持（R-905 §1），团队异常徽标独立入口见 Sidebar
  const commsSearch = ''
  // 待收的访客留言按所属项目过滤；待审素材取后端各范围汇总（R-510）
  const sp = useScopesPending().data
  const cur = sc.scope
  const assets =
    cur.kind === 'all'
      ? (sp?.assets_pending ?? 0)
      : cur.kind === 'project'
        ? ((sp?.projects ?? []).find((x) => x.project_id === cur.id)?.assets_pending ?? 0)
        : ((sp?.spaces ?? []).find((x) => x.space_id === cur.id)?.assets_pending ?? 0)
  const counts: Counts = { todo, unread, unsent, guests: wb.guests.filter((g) => sc.inScope(g.project_id)).length, assets }
  useHistoryLog() // 手机全屏详情页的返回要知道上一条历史记录（R-510）
  useTabHistory() // 底部导航各格平级：切换不压栈，返回只在当前这一格里后退（R-532）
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
  const sideContext: SideContext = sc.section === 'comms' ? 'workspace' : 'default'
  const [collapsed, setCollapsed] = useSidebarCollapsed(sideContext)
  const prevSideContextRef = useRef<SideContext>(sideContext)
  const sidebarAnimate = prevSideContextRef.current === sideContext
  useLayoutEffect(() => {
    prevSideContextRef.current = sideContext
  }, [sideContext])
  // 侧边栏宽度给其它固定定位的元素用（如工作台底部的批量操作条）；使用 useLayoutEffect 同步更新避免闪动
  useLayoutEffect(() => document.documentElement.style.setProperty('--sidebar-w', collapsed ? '68px' : '248px'), [collapsed])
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
  const isWorkspaceRoute = sc.section === 'comms' && parseCommsUrl(search).mode === 'workspace'
  const full = home || sc.section === 'assets' || sc.section === 'comms' || sc.section === 'link' || sc.section === 'discuss'

  const mobile = useMobileMode()
  const info = useMemo(() => ({ counts, byProject, total, outside, connected, version }), [counts.todo, counts.unread, counts.unsent, counts.guests, counts.assets, byProject, total, outside, connected, version]) // eslint-disable-line react-hooks/exhaustive-deps

  const activeAsk = ask ?? planAsk ?? decAsk
  const activePlan = planAsk ? null : plan
  const activeDec = decAsk ? null : dec
  const seenPanels = useRef({ session: false, dec: false, ask: false })
  if (session) seenPanels.current.session = true
  if (activeDec) seenPanels.current.dec = true
  if (activeAsk) seenPanels.current.ask = true

  const overlays = (
    <>
      <ScopePanel byProject={byProject} total={total} />
      <SessionRenameHost />
      <ReqPanel refId={req} onClose={close} />
      <PlanPanel code={activePlan} onClose={close} />
      <Suspense fallback={null}>
        {seenPanels.current.session && <SessionPanel sessionKey={session} onClose={close} />}
        {seenPanels.current.dec && <DecisionPanel code={activeDec} onClose={close} />}
        {seenPanels.current.ask && <ApprovalPanel askKey={activeAsk} onClose={close} />}
      </Suspense>
    </>
  )

  return (
    <RefIndexProvider>
      <ShellCtx value={info}>
        {mobile ? (
          <MobileShell
            counts={counts}
            commsSearch={commsSearch}
            outside={outside}
            connected={connected}
            now={now}
            home={home}
            missing={sc.missing}
            missingNode={<ScopeMissing />}
            overlays={overlays}
          >
            <Outlet />
          </MobileShell>
        ) : (
          <CommandProvider>
            <div data-desk-shell="" className="min-h-dvh">
              <Sidebar counts={counts} commsSearch={commsSearch} outside={outside} connected={connected} collapsed={collapsed} sideContext={sideContext} animate={sidebarAnimate} onToggle={() => setCollapsed(!collapsed)} />
              <main className={cx(sidebarAnimate && 'transition-[padding] duration-200 ease-out', isWorkspaceRoute ? 'h-dvh overflow-hidden' : cx('pb-chrome', full ? 'pc:pb-5' : 'pc:pb-10'), collapsed ? 'pc:pl-[68px]' : 'pc:pl-[248px]')}>
                <div className={cx(isWorkspaceRoute ? 'h-full w-full' : cx('mx-auto px-4 pt-5 sm:px-6 lg:px-10', full ? 'pc:pt-6' : 'pc:pt-9', full ? '' : sc.section === 'requirements' ? 'max-w-[3600px]' : 'max-w-[1360px]'))}>
                  {!home && !isWorkspaceRoute && <AwayBar now={now} />}
                  <Crash resetKey={pathname}>{sc.missing && sc.section !== null ? <ScopeMissing /> : <Outlet />}</Crash>
                </div>
              </main>
              {overlays}
            </div>
          </CommandProvider>
        )}
      </ShellCtx>
    </RefIndexProvider>
  )
}
