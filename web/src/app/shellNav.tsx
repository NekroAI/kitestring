import { createContext, useContext } from 'react'
import { BarChart3, Box, FolderCog, KeyRound, Layers, LayoutDashboard, ListTodo, MessageSquare, Monitor, Settings2, Share2, Webhook } from 'lucide-react'
import { t } from '../i18n'
import type { Section } from '../lib/scope'
import { isGlobalNavActive } from '../lib/settingsNav'
import type { ScopeValue } from './scope'

// 导航项（R-510 / R-905）：侧栏、手机底部导航和「更多」页共用一份。

// 范围内：工作台、需求、会话、连接、资源库、分享、用量；单项目多「项目设置」，工作空间多「工作空间设置」。
export type ScopedItem = { page: Section; label: string; icon: typeof Share2; keys?: string; mobile?: boolean }
export function scopedNav(sc: ScopeValue): ScopedItem[] {
  const out: ScopedItem[] = [
    { page: '', label: t.nav.home, icon: LayoutDashboard, keys: 'G H', mobile: true },
    { page: 'requirements', label: t.nav.requirements, icon: ListTodo, keys: 'G R', mobile: true },
    { page: 'comms', label: t.nav.comms, icon: MessageSquare, keys: 'G C', mobile: true },
    { page: 'link', label: t.nav.link, icon: Webhook, keys: 'G L' },
    { page: 'assets', label: t.nav.assets, icon: Box },
    { page: 'shares', label: t.nav.shares, icon: Share2, mobile: true },
    { page: 'usage', label: t.nav.usage, icon: BarChart3 },
  ]
  if (sc.scope.kind === 'project') out.push({ page: 'settings', label: t.nav.projectSettings, icon: FolderCog })
  if (sc.scope.kind === 'workspace') out.push({ page: 'settings', label: t.nav.spaceSettings, icon: Layers })
  return out
}

export type GlobalKey = 'secrets' | 'devices' | 'settings'
export type GlobalItem = { key: GlobalKey; to: string; label: string; icon: typeof Share2; keys?: string; active: (pathname: string, tab: string | null) => boolean }
export const globalNav: GlobalItem[] = [
  { key: 'secrets', to: '/secrets', label: t.nav.secrets, icon: KeyRound, active: (p, tab) => isGlobalNavActive('secrets', p, tab) },
  { key: 'devices', to: '/settings?tab=devices', label: t.nav.devices, icon: Monitor, active: (p, tab) => isGlobalNavActive('devices', p, tab) },
  { key: 'settings', to: '/settings', label: t.nav.settings, icon: Settings2, keys: 'G S', active: (p, tab) => isGlobalNavActive('settings', p, tab) },
]

// 会话未读（unread）与团队投递异常（unsent）分别计数（R-905 §1 / §6）
export type Counts = { todo: number; unread: number; unsent: number; guests: number; assets: number }
export function navCount(page: Section, c: Counts): { n: number; tone: 'seal' | 'wait'; tip?: string } {
  if (page === '') return { n: c.todo, tone: 'seal' }
  if (page === 'comms') return { n: c.unread, tone: 'seal', tip: c.unread ? t.nav.commsUnreadTip(c.unread) : undefined }
  if (page === 'shares') return { n: c.guests, tone: 'wait', tip: c.guests ? t.share.inbox.pending(c.guests) : undefined }
  if (page === 'assets') return { n: c.assets, tone: 'wait', tip: c.assets ? t.nav.assetsTip(c.assets) : undefined }
  return { n: 0, tone: 'seal' }
}

export type ShellInfo = { counts: Counts; byProject: Map<string, number>; total: number; outside: number; connected: boolean; version: string }
export const ShellCtx = createContext<ShellInfo>({ counts: { todo: 0, unread: 0, unsent: 0, guests: 0, assets: 0 }, byProject: new Map(), total: 0, outside: 0, connected: true, version: '' })
export const useShellInfo = () => useContext(ShellCtx)
