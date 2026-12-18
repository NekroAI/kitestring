import { useEffect } from 'react'
import { Navigate, Route, Routes, useLocation, useNavigate } from 'react-router'
import { useAuthStatus } from './api/queries'
import { t } from './i18n'
import { useRoleLang } from './i18n/roles'
import { sanitizeNotificationTarget } from './lib/recovery'
import { clearLastSafeRoute } from './mobile/navigation/state'
import { clearWorkspaceBrowserState } from './lib/workspace'
import { Shell } from './app/Shell'
import { ErrorState } from './ui/base'
import { lazyNamed, RouteSuspense } from './ui/lazy'
import { ScopeEntry, useScope } from './app/scope'
import WorkbenchPage from './pages/Workbench'

// 非首屏页面按需分包，压缩移动端冷启动首屏体积；加载失败由 RouteSuspense 提供重试与刷新恢复。
const LoginPage = lazyNamed(() => import('./pages/Login'))
const RequirementsPage = lazyNamed(() => import('./pages/Requirements'))
const SettingsPage = lazyNamed(() => import('./pages/Settings'))
const ProjectSettingsPage = lazyNamed(() => import('./pages/ProjectSettings'))
const SpacesPage = lazyNamed(() => import('./pages/Spaces'))
const SpaceSettingsPage = lazyNamed(() => import('./pages/Spaces'), (m) => m.SpaceSettingsPage)
const CommsPage = lazyNamed(() => import('./pages/Comms'))
const LinkPage = lazyNamed(() => import('./pages/Link'))
const SharesPage = lazyNamed(() => import('./pages/Shares'))
const SecretsPage = lazyNamed(() => import('./pages/Secrets'))
const AssetsPage = lazyNamed(() => import('./pages/Assets'))
const UsagePage = lazyNamed(() => import('./pages/Usage'))
const MorePage = lazyNamed(() => import('./pages/More'))
const DiscussPage = lazyNamed(() => import('./pages/Discuss'))

function Splash() {
  return (
    <div className="flex min-h-dvh items-center justify-center">
      <div className="size-8 animate-pulse rounded-xl bg-accent/70" aria-label={t.app.name} />
    </div>
  )
}

// 范围设置页：单项目是项目设置，工作空间是工作空间设置，全部范围没有设置页
function ScopeSettings() {
  const { scope, to } = useScope()
  if (scope.kind === 'project') return <ProjectSettingsPage />
  if (scope.kind === 'workspace') return <SpaceSettingsPage />
  return <Navigate to={to()} replace />
}

function ScopeHome() {
  const { to } = useScope()
  return <Navigate to={to()} replace />
}

export default function App() {
  const auth = useAuthStatus()
  const loc = useLocation()
  const navigate = useNavigate()
  useRoleLang() // 身份名中英文切换（R-190）：订阅后整棵树跟着重画

  const loggedIn = auth.data?.logged_in === true

  // 确认未登录时清掉安全冷启动记忆与会话本地记忆，防止退出后重登或跨账号串数据（R-905 §3.4）
  useEffect(() => {
    if (auth.data && !auth.data.logged_in) {
      clearLastSafeRoute()
      clearWorkspaceBrowserState()
    }
  }, [auth.data])

  // 已登录工作期间若 auth 探测遇到短暂 5xx / 断网 / 超时：不卸载工作台，网络恢复或回前台后静默复核
  useEffect(() => {
    if (!loggedIn || !auth.isError) return
    const retry = () => {
      if (document.visibilityState === 'visible') void auth.refetch()
    }
    window.addEventListener('online', retry)
    document.addEventListener('visibilitychange', retry)
    return () => {
      window.removeEventListener('online', retry)
      document.removeEventListener('visibilitychange', retry)
    }
  }, [loggedIn, auth.isError, auth.refetch])

  // 接收 Service Worker 通知点击的站内 SPA 跳转，保留当前草稿与连接，并回发确认
  useEffect(() => {
    if (!loggedIn || !('serviceWorker' in navigator)) return
    const onMessage = (e: MessageEvent) => {
      const d = e.data as { type?: string; url?: unknown; id?: string } | null
      if (!d || d.type !== 'ks-navigate') return
      const target = sanitizeNotificationTarget(d.url, window.location.origin)
      if (!target) return
      if (d.id) {
        try {
          const reply = e.source ?? navigator.serviceWorker.controller
          reply?.postMessage({ type: 'ks-navigate-ack', id: d.id })
        } catch {
          // 忽略回执失败
        }
      }
      navigate(target)
    }
    navigator.serviceWorker.addEventListener('message', onMessage)
    return () => navigator.serviceWorker.removeEventListener('message', onMessage)
  }, [loggedIn, navigate])

  if (auth.isPending && !auth.data) return <Splash />
  // 只有冷启动尚无已确认登录态时的错误才整页展示错误态；已登录后短暂 503/超时保留现有工作区
  if (!auth.data && auth.isError)
    return (
      <div className="mx-auto max-w-md p-6 pt-24">
        <ErrorState error={auth.error} onRetry={() => auth.refetch()} />
      </div>
    )
  if (!auth.data) return <Splash />

  const { logged_in, initialized, version, passkey_origins } = auth.data
  const next = loc.pathname === '/login' ? '/' : loc.pathname + loc.search
  const wrap = (node: React.ReactNode) => <RouteSuspense resetKey={loc.pathname}>{node}</RouteSuspense>

  return (
    <Routes>
      <Route
        path="/login"
        element={
          logged_in ? (
            <Navigate to={new URLSearchParams(loc.search).get('next') || '/'} replace />
          ) : (
            wrap(<LoginPage initialized={initialized} passkey={(passkey_origins ?? []).includes(window.location.origin)} />)
          )
        }
      />
      <Route element={logged_in ? <Shell /> : <Navigate to={`/login?next=${encodeURIComponent(next)}`} replace />}>
        {/* 范围内的页面（R-510）：全部 /all、单个项目 /proj/:id、工作空间 /w/:id，后面接同一组页面 */}
        {['all', 'proj/:scopeId', 'w/:scopeId'].map((base) => (
          <Route key={base} path={base}>
            <Route index element={<WorkbenchPage />} />
            <Route path="requirements" element={wrap(<RequirementsPage />)} />
            <Route path="comms" element={wrap(<CommsPage />)} />
            <Route path="link" element={wrap(<LinkPage />)} />
            <Route path="usage" element={wrap(<UsagePage />)} />
            <Route path="shares" element={wrap(<SharesPage mode="list" />)} />
            <Route path="shares/new" element={wrap(<SharesPage mode="new" />)} />
            <Route path="shares/:id" element={wrap(<SharesPage mode="detail" />)} />
            <Route path="shares/:id/edit" element={wrap(<SharesPage mode="edit" />)} />
            <Route path="assets" element={wrap(<AssetsPage />)} />
            <Route path="settings" element={wrap(<ScopeSettings />)} />
            {/* 手机底部导航的「更多」页（R-510）：入口只在手机布局 */}
            <Route path="more" element={wrap(<MorePage />)} />
            {/* 讨论（R-556）：侧栏 / 「更多」里的讨论 */}
            <Route path="discuss/:id" element={wrap(<DiscussPage />)} />
            <Route path="*" element={<ScopeHome />} />
          </Route>
        ))}
        {/* 全局页面：不带范围前缀 */}
        <Route path="secrets" element={wrap(<SecretsPage />)} />
        <Route path="settings" element={wrap(<SettingsPage version={version} />)} />
        <Route path="workspaces" element={wrap(<SpacesPage />)} />
        {/* 「/」和旧网址（/projects/:id、/requirements?r=、/comms?project= 等）转到新网址 */}
        <Route index element={<ScopeEntry />} />
        <Route path="*" element={<ScopeEntry />} />
      </Route>
    </Routes>
  )
}
