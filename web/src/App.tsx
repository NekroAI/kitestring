import { Navigate, Route, Routes, useLocation } from 'react-router'
import { useAuthStatus } from './api/queries'
import { t } from './i18n'
import { useRoleLang } from './i18n/roles'
import { Shell } from './app/Shell'
import { ErrorState } from './ui/base'
import LoginPage from './pages/Login'
import RequirementsPage from './pages/Requirements'
import SettingsPage from './pages/Settings'
import WorkbenchPage from './pages/Workbench'
import ProjectSettingsPage from './pages/ProjectSettings'
import SpacesPage, { SpaceSettingsPage } from './pages/Spaces'
import { ScopeEntry, useScope } from './app/scope'
import CommsPage from './pages/Comms'
import LinkPage from './pages/Link'
import SharesPage from './pages/Shares'
import SecretsPage from './pages/Secrets'
import AssetsPage from './pages/Assets'
import UsagePage from './pages/Usage'
import MorePage from './pages/More'
import DiscussPage from './pages/Discuss'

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
  useRoleLang() // 身份名中英文切换（R-190）：订阅后整棵树跟着重画

  if (auth.isPending) return <Splash />
  if (auth.isError)
    return (
      <div className="mx-auto max-w-md p-6 pt-24">
        <ErrorState error={auth.error} onRetry={() => auth.refetch()} />
      </div>
    )

  const { logged_in, initialized, version, passkey_origins } = auth.data
  const next = loc.pathname === '/login' ? '/' : loc.pathname + loc.search

  return (
    <Routes>
      <Route path="/login" element={logged_in ? <Navigate to={new URLSearchParams(loc.search).get('next') || '/'} replace /> : <LoginPage initialized={initialized} passkey={(passkey_origins ?? []).includes(window.location.origin)} />} />
      <Route element={logged_in ? <Shell /> : <Navigate to={`/login?next=${encodeURIComponent(next)}`} replace />}>
        {/* 范围内的页面（R-510）：全部 /all、单个项目 /proj/:id、工作空间 /w/:id，后面接同一组页面 */}
        {['all', 'proj/:scopeId', 'w/:scopeId'].map((base) => (
          <Route key={base} path={base}>
            <Route index element={<WorkbenchPage />} />
            <Route path="requirements" element={<RequirementsPage />} />
            <Route path="comms" element={<CommsPage />} />
            <Route path="link" element={<LinkPage />} />
            <Route path="usage" element={<UsagePage />} />
            <Route path="shares" element={<SharesPage mode="list" />} />
            <Route path="shares/new" element={<SharesPage mode="new" />} />
            <Route path="shares/:id" element={<SharesPage mode="detail" />} />
            <Route path="shares/:id/edit" element={<SharesPage mode="edit" />} />
            <Route path="assets" element={<AssetsPage />} />
            <Route path="settings" element={<ScopeSettings />} />
            {/* 手机底部导航的「更多」页（R-510）：入口只在手机布局 */}
            <Route path="more" element={<MorePage />} />
            {/* 讨论（R-556）：侧栏 / 「更多」里的讨论 */}
            <Route path="discuss/:id" element={<DiscussPage />} />
            <Route path="*" element={<ScopeHome />} />
          </Route>
        ))}
        {/* 全局页面：不带范围前缀 */}
        <Route path="secrets" element={<SecretsPage />} />
        <Route path="settings" element={<SettingsPage version={version} />} />
        <Route path="workspaces" element={<SpacesPage />} />
        {/* 「/」和旧网址（/projects/:id、/requirements?r=、/comms?project= 等）转到新网址 */}
        <Route index element={<ScopeEntry />} />
        <Route path="*" element={<ScopeEntry />} />
      </Route>
    </Routes>
  )
}
