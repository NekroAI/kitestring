import { createContext, useContext } from 'react'
import { ArrowLeftRight, BarChart3, Box, FolderCog, KeyRound, Layers, LayoutDashboard, ListTodo, Monitor, Settings2, Share2, Webhook } from 'lucide-react'
import { t } from '../i18n'
import type { Section } from '../lib/scope'
import { isGlobalNavActive } from '../lib/settingsNav'
import type { ScopeValue } from './scope'

// 导航项（R-510）：侧栏、手机底部导航和「更多」页共用一份。

// 范围内：工作台、需求、通讯、连接、资源库、分享、用量；连接（R-507）紧跟通讯：一个是会话之间的消息，一个是外部服务发进来的事件。单项目多「项目设置」，工作空间多「工作空间设置」。
// mobile：手机底部导航常驻的四项，其余进「更多」页（胶囊只有五格，连接和资源库、用量一样放「更多」）。
export type ScopedItem = { page: Section; label: string; icon: typeof Share2; keys?: string; mobile?: boolean }
export function scopedNav(sc: ScopeValue): ScopedItem[] {
  const out: ScopedItem[] = [
    { page: '', label: t.nav.home, icon: LayoutDashboard, keys: 'G H', mobile: true },
    { page: 'requirements', label: t.nav.requirements, icon: ListTodo, keys: 'G R', mobile: true },
    { page: 'comms', label: t.nav.comms, icon: ArrowLeftRight, keys: 'G C', mobile: true },
    { page: 'link', label: t.nav.link, icon: Webhook, keys: 'G L' },
    { page: 'assets', label: t.nav.assets, icon: Box },
    { page: 'shares', label: t.nav.shares, icon: Share2, mobile: true },
    { page: 'usage', label: t.nav.usage, icon: BarChart3 },
  ]
  if (sc.scope.kind === 'project') out.push({ page: 'settings', label: t.nav.projectSettings, icon: FolderCog })
  if (sc.scope.kind === 'workspace') out.push({ page: 'settings', label: t.nav.spaceSettings, icon: Layers })
  return out
}

// 全局（R-520）：凭据、设备、设置，侧栏里「— 全局 —」细线下三格横排，点开都是切换页面。
// 全部项目、工作空间管理收进顶部的空间切换。设备和设置是同一个设置页的不同分页：设备页签单独列出，其余页签算「设置」。
export type GlobalKey = 'secrets' | 'devices' | 'settings'
export type GlobalItem = { key: GlobalKey; to: string; label: string; icon: typeof Share2; keys?: string; active: (pathname: string, tab: string | null) => boolean }
export const globalNav: GlobalItem[] = [
  { key: 'secrets', to: '/secrets', label: t.nav.secrets, icon: KeyRound, active: (p, tab) => isGlobalNavActive('secrets', p, tab) },
  { key: 'devices', to: '/settings?tab=devices', label: t.nav.devices, icon: Monitor, active: (p, tab) => isGlobalNavActive('devices', p, tab) },
  { key: 'settings', to: '/settings', label: t.nav.settings, icon: Settings2, keys: 'G S', active: (p, tab) => isGlobalNavActive('settings', p, tab) },
]

// 通讯旁的黄色数字（R-249，R-478）：长时间未送达、用户能处理的消息（常驻会话超过 30 分钟未收到）；只是排队的待送达不算。不进「待处理」，所以用黄色而不是朱砂
// 分享旁的数字只数待收的访客留言（R-281），同样用黄色：访客留言不挡进行中的工作
// 资源库旁的数字是待审素材数（R-351），同样用黄色：只是提示，不进「待处理」
export type Counts = { todo: number; unsent: number; guests: number; assets: number }
export function navCount(page: Section, c: Counts): { n: number; tone: 'seal' | 'wait'; tip?: string } {
  if (page === '') return { n: c.todo, tone: 'seal' }
  if (page === 'comms') return { n: c.unsent, tone: 'wait', tip: c.unsent ? t.nav.commsTip(c.unsent) : undefined }
  if (page === 'shares') return { n: c.guests, tone: 'wait', tip: c.guests ? t.share.inbox.pending(c.guests) : undefined }
  if (page === 'assets') return { n: c.assets, tone: 'wait', tip: c.assets ? t.nav.assetsTip(c.assets) : undefined }
  return { n: 0, tone: 'seal' }
}

// 外壳算好的计数，给「更多」页等外壳之下的页面用，不再各算一遍
export type ShellInfo = { counts: Counts; byProject: Map<string, number>; total: number; outside: number; connected: boolean; version: string }
export const ShellCtx = createContext<ShellInfo>({ counts: { todo: 0, unsent: 0, guests: 0, assets: 0 }, byProject: new Map(), total: 0, outside: 0, connected: true, version: '' })
export const useShellInfo = () => useContext(ShellCtx)
