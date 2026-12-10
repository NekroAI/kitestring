import { Fragment, useCallback, useEffect, useMemo, useState } from 'react'
import { Link, Outlet, useLocation } from 'react-router'
import { DropdownMenu } from 'radix-ui'
import { RefIndexProvider } from '../ui/refmark'
import { Crash } from '../ui/crash'
import { Check, Contrast, FolderGit2, Moon, MoreHorizontal, PanelLeftClose, PanelLeftOpen, Search, Sun, WifiOff } from 'lucide-react'
import { useAuthStatus, useCommsPending, useLiveUpdates } from '../api/queries'
import { useScopesPending } from '../api/workspaces'
import { t } from '../i18n'
import { cx, relTime, useMedia, useNow } from '../lib/util'
import { readCollapsed, tierOf, WIDE_MIN, writeCollapsed, type SideTier } from '../lib/sidebar'
import { useTheme, type ThemePref } from '../lib/theme'
import { Tip } from '../ui/base'
import { useWorkbench } from './inbox'
import { useTodo } from './desk'
import { useHistoryLog, usePanelParams } from './nav'
import { useTabDrag } from './tabDrag'
import { useSwitchTab, useTabHistory } from './tabHistory'
import { AwayBar } from './brief'
import { planState, PlanPanel } from './plans'
import { ApprovalPanel } from './approval'
import { DecisionPanel } from './DecisionPanel'
import { useDecisions, usePlans, useRequirements } from '../api/queries'
import { ReqPanel } from './reqDrawer'
import { SessionPanel } from './SessionPanel'
import { useDraftSweep } from './draft'
import { useCompactSync } from './assign'
import { usePushNotificationSync } from '../lib/push'
import { CommandProvider, modKey, useCommand, withKey } from './command'
import { ScopeProvider, useScope } from './scope'
import { MobileScopeTrigger, Num, openScopePanel, ScopePanel, ScopeTitle } from './scopeSwitch'
import { countByProject, outsideCount } from '../lib/scope'
import { Card, Empty } from '../ui/base'
import { globalNav, navCount, scopedNav, ShellCtx, type Counts } from './shellNav'
import { SideChannels, useMentionDot } from './discuss/side'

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
            className={cx('flex size-[30px] items-center justify-center rounded-lg text-fg-3 transition hover:bg-wash-2 hover:text-fg', open && 'bg-wash-2 text-fg')}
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
type SideProps = { counts: Counts; commsSearch: string; outside: number; connected: boolean; collapsed: boolean; onToggle: () => void }
function Sidebar({ counts, commsSearch, outside, connected, collapsed, onToggle }: SideProps) {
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
      active ? cx('bg-wash-2 font-semibold text-fg [&_svg]:text-fg', bar) : 'text-fg-2 hover:bg-wash hover:text-fg [&_svg]:text-fg-3',
    )
  return (
    <aside className={cx('side-paper fixed inset-y-0 left-0 z-30 hidden flex-col overflow-hidden transition-[width] duration-200 ease-out pc:flex', c ? 'w-[68px]' : 'w-[248px]')}>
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
            <Search className="size-4 shrink-0" />
            {!c && (
              <>
                <span className="flex-1 text-left">{t.cmd.open}</span>
                <span className="text-[11px] tracking-[0.08em] text-fg-3/70">{modKey}K</span>
              </>
            )}
          </button>
        </Tip>
      </div>

      {/* 范围内的功能：独立纵向滚动，窗口矮时不与底部区域重叠 */}
      <nav data-sidebar-nav="" className={cx('flex min-h-0 flex-1 flex-col gap-px overflow-x-hidden overflow-y-auto px-3.5 pb-2', c && 'items-center')} aria-label={t.nav.scoped}>
        {scopedNav(sc).map((n) => {
          const k = navCount(n.page, counts)
          const to = n.page === 'comms' ? sc.to('comms', commsSearch) : sc.to(n.page)
          const active = sc.section === n.page
          return (
            <Tip key={n.page} side="right" content={c ? (n.keys ? withKey(k.tip ? `${n.label} · ${k.tip}` : n.label, n.keys) : k.tip ? `${n.label} · ${k.tip}` : n.label) : (k.tip ?? null)}>
              <Link to={to} viewTransition aria-label={k.tip ? `${n.label}${t.common.sep}${k.tip}` : n.label} aria-current={active ? 'page' : undefined} className={itemCls(active)}>
                <n.icon />
                {!c && <span className="flex-1">{n.label}</span>}
                {c ? k.n > 0 && <span className={cx('absolute top-[7px] right-[7px] size-1.5 rounded-full ring-2 ring-sunken', k.tone === 'wait' ? 'bg-wait' : 'bg-reply')} /> : <Num n={k.n} tone={k.tone} />}
              </Link>
            </Tip>
          )
        })}
        {/* 进行中的讨论（R-556）：排在当前空间的菜单下面，细线隔开 */}
        <SideChannels collapsed={c} itemCls={itemCls} />
      </nav>

      {/* 底部区域（R-538）：固定在侧栏底部，包含「全局」三格与最底一行（主题切换 + 收起按钮） */}
      <div data-sidebar-bottom="" className={cx('flex shrink-0 flex-col px-3.5', c && 'items-center')}>
        {/* 全局：展开态细线标题下三格横排；折叠态三图标在分界线上方，与下方主题 / 展开按钮分隔 */}
        {!c && (
          <div className="mx-0.5 mt-2 mb-2 flex shrink-0 items-center gap-2.5 text-[11px] tracking-[0.3em] text-fg-3/75 before:h-px before:flex-1 before:bg-linear-to-r before:from-transparent before:to-line-strong after:h-px after:flex-1 after:bg-linear-to-r after:from-line-strong after:to-transparent">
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
                    active ? cx('bg-wash-2 font-semibold text-fg [&_svg]:text-fg', c && bar) : 'text-fg-2 hover:bg-wash hover:text-fg [&_svg]:text-fg-3',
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
            <button onClick={onToggle} aria-label={c ? t.nav.expand : t.nav.collapse} className={cx('flex size-[30px] items-center justify-center rounded-lg text-fg-3 transition hover:bg-wash-2 hover:text-fg', !c && 'ml-auto')}>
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

// 手机底部导航（R-510，D-7455）：悬浮玻璃胶囊，工作台、需求、通讯、分享常驻，最后一格「更多」（独立页 /…/more）。
// 选中项下面是一块滑块，换页时弹簧位移；胶囊上方一段底色渐隐，内容滑到栏下时不被硬切。
// 按住横拖切换（R-531，app/tabDrag.ts）：滑块跟手，松手吸附到最近一格；轻点时滑块先过去，不等新页面画完。
// 各格平级（R-532，app/tabHistory.ts）：切换不压历史栈，左滑 / 返回只在当前这一格里后退；切换不播整页的视图过渡，内容直接换上（原生标签栏的做法），
// 整页过渡在慢机上会把画面冻住到新页面画完，滑块也跟着停住。
// 工作台旁是朱砂数字（待处理）；通讯、分享、更多（资源库待审）旁是藤黄小点，语义同侧栏。
function TabBar({ counts, commsSearch }: { counts: Counts; commsSearch: string }) {
  const sc = useScope()
  const all = scopedNav(sc)
  const main = all.filter((n) => n.mobile)
  const rest = all.filter((n) => !n.mobile)
  const mention = useMentionDot() // 讨论里有人 @ 你：「更多」的小点变朱砂（R-556）
  const moreTip = rest
    .map((n) => navCount(n.page, counts).tip)
    .filter(Boolean)
    .join(t.common.sep)
  const cells = [
    ...main.map((n) => {
      const k = navCount(n.page, counts)
      return { key: n.page, to: n.page === 'comms' ? sc.to('comms', commsSearch) : sc.to(n.page), label: n.label, icon: n.icon, active: sc.section === n.page, n: k.tone === 'seal' ? k.n : 0, dot: k.tone === 'wait' && k.n > 0, tip: k.tip }
    }),
    { key: 'more', to: sc.to('more'), label: t.nav.more, icon: MoreHorizontal, active: sc.section === 'more' || sc.section === 'discuss' || sc.section === null || rest.some((n) => n.page === sc.section), n: 0, dot: !!moreTip || mention, tip: [mention ? t.discuss.mentionTip : '', moreTip].filter(Boolean).join(t.common.sep) || undefined },
  ]
  const at = cells.findIndex((c) => c.active)
  const switchTab = useSwitchTab()
  const drag = useTabDrag({ count: cells.length, at, onPick: (i) => switchTab(cells[i].to) })
  const lit = drag.over ?? drag.shown
  return (
    <>
      {/* 渐隐照搬 nekro-nxt 的做法：胶囊下半段近乎不透明，往上淡到透明，文字滑到栏下不和标签叠在一起 */}
      <div
        aria-hidden
        data-tabbar=""
        className="pointer-events-none fixed inset-x-0 bottom-0 z-20 h-[calc(var(--chrome-bottom)+40px)] pc:hidden"
        style={{ background: 'linear-gradient(to top, color-mix(in srgb, var(--bg) 88%, transparent) var(--nav-gap), color-mix(in srgb, var(--bg) 50%, transparent) calc(var(--nav-gap) + 36px), transparent)' }}
      />
      <nav aria-label={t.nav.scoped} data-tabbar="" className="glass fixed right-[calc(12px+var(--safe-r))] bottom-(--nav-gap) left-[calc(12px+var(--safe-l))] z-30 h-(--nav-h) touch-none rounded-full shadow-sh3 select-none pc:hidden">
        <div ref={drag.bar} {...drag.handlers} className="group/tabs relative mx-auto grid h-full max-w-md grid-cols-5 p-1">
          {drag.shown >= 0 && (
            <span
              ref={drag.knob}
              aria-hidden
              className="absolute inset-y-1 left-1 w-[calc((100%-8px)/5)] rounded-full bg-reply-soft will-change-transform data-[ready]:transition-transform data-[ready]:duration-(--dur-3) data-[ready]:ease-(--spring) data-[follow]:!transition-none dark:bg-surface-3 dark:shadow-[var(--hl)]"
            />
          )}
          {cells.map((c, i) => (
            <Link
              key={c.key}
              to={c.to}
              data-tab={i}
              draggable={false}
              onClick={(e) => {
                // 底部导航切换不压历史栈（R-532）；带修饰键时照旧交给浏览器（新标签页打开等）
                if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
                e.preventDefault()
                switchTab(c.to) // 点的是自己这一格：回到这一格的首页
              }}
              aria-current={c.active ? 'page' : undefined}
              aria-label={c.tip ? `${c.label}${t.common.sep}${c.tip}` : c.label}
              className={cx(
                'relative z-[1] flex flex-col items-center justify-center gap-0.5 rounded-full text-[11px] font-medium transition-[color,transform] duration-(--dur-1) active:scale-95 group-data-[dragging]/tabs:active:scale-100',
                i === lit ? 'text-seal dark:text-accent' : 'text-fg-3',
              )}
            >
              <span key={i === drag.shown ? 'on' : 'off'} className={cx('relative', i === drag.shown && drag.over === null && 'tab-pop')}>
                <c.icon className="size-[22px]" strokeWidth={i === lit ? 2 : 1.8} />
                {c.n > 0 && (
                  <span className="absolute -top-1.5 -right-2.5">
                    <Count n={c.n} />
                  </span>
                )}
                {c.dot && <span className={cx('absolute -top-0.5 -right-1 size-[7px] rounded-full ring-2 ring-surface', c.key === 'more' && mention ? 'bg-reply' : 'bg-wait')} />}
              </span>
              {c.label}
            </Link>
          ))}
        </div>
      </nav>
    </>
  )
}

// 手机顶栏（R-510，R-520）：玻璃材质。标题位是文楷空间名 ▾，点开从顶栏下方落下空间切换（和桌面侧栏同一份）；
// 右侧依次是其他空间的待处理（「其他 3」，只在别的空间有事时出现，点开同一块面板看在哪个空间）、断线提示（连接正常时不显示，D-7878）、搜索。
function MobileHeader({ connected, outside }: { connected: boolean; outside: number }) {
  const { openPalette } = useCommand()
  const icon = 'press tap flex size-10 shrink-0 items-center justify-center rounded-full text-fg-2'
  return (
    <header className="glass sticky top-0 z-30 border-b border-line/70 pt-(--safe-t) pc:hidden">
      <div className="flex h-(--bar-h) items-center gap-1 pr-[calc(6px+var(--safe-r))] pl-[calc(10px+var(--safe-l))]">
        <MobileScopeTrigger className="max-w-[62vw]" />
        <span className="flex-1" />
        {outside > 0 && (
          <button onClick={() => openScopePanel({ focusPending: true })} aria-label={t.scope.outside(outside)} className="press mr-1 flex h-[26px] shrink-0 items-center rounded-full bg-reply-soft px-2.5 text-[12.5px] font-semibold whitespace-nowrap text-reply tabular">
            {t.scope.outsideChip(outside)}
          </button>
        )}
        {!connected && (
          <span role="status" aria-label={t.conn.offline} className="flex h-8 shrink-0 items-center gap-1 px-1 text-xs text-danger">
            <WifiOff className="size-4 animate-pulse" />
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
  const { pathname } = useLocation()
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
  const [collapsed, setCollapsed] = useSidebarCollapsed()
  // 侧边栏宽度给其它固定定位的元素用（如工作台底部的批量操作条）
  useEffect(() => document.documentElement.style.setProperty('--sidebar-w', collapsed ? '68px' : '248px'), [collapsed])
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
  const full = home || sc.section === 'assets' || sc.section === 'comms' || sc.section === 'link' || sc.section === 'discuss'

  const info = useMemo(() => ({ counts, byProject, total, outside, connected, version }), [counts.todo, counts.unsent, counts.guests, counts.assets, byProject, total, outside, connected, version]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <RefIndexProvider>
    <CommandProvider>
    <ShellCtx value={info}>
    <div className="min-h-dvh">
      <Sidebar counts={counts} commsSearch={commsSearch} outside={outside} connected={connected} collapsed={collapsed} onToggle={() => setCollapsed(!collapsed)} />
      <MobileHeader connected={connected} outside={outside} />
      <main className={cx('pb-chrome transition-[padding] duration-200 ease-out', full ? 'pc:pb-5' : 'pc:pb-10', collapsed ? 'pc:pl-[68px]' : 'pc:pl-[248px]')}>
        {/* 工作台是一屏驾驶舱，用满任意宽度（R-170，去掉原来 1880px 的上限）；资源库与通讯页同样铺满全屏、各栏独立滚动（R-383、R-424）；
            需求池盘面随屏幕一直放宽到 3600px（R-133，2K / 4K / 21:9 用满），其余页面保持 1360px 的阅读宽度 */}
        <div className={cx('mx-auto px-4 pt-5 sm:px-6 lg:px-10', full ? 'pc:pt-6' : 'pc:pt-9', full ? '' : sc.section === 'requirements' ? 'max-w-[3600px]' : 'max-w-[1360px]')}>
          {!home && <AwayBar now={now} />}
          {/* 页面主体出错时只换掉主体，侧栏、底栏和抽屉照常；换页面自动重来（R-712） */}
          <Crash resetKey={pathname}>{sc.missing && sc.section !== null ? <ScopeMissing /> : <Outlet />}</Crash>
        </div>
      </main>
      <TabBar counts={counts} commsSearch={commsSearch} />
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
