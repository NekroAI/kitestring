import { lazy, StrictMode, Suspense } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryCache, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { BrowserRouter } from 'react-router'
import { Toaster } from 'sonner'
import { ApiError, setUnauthorizedHandler } from './api/client'
import { liveQueued, qk } from './api/queries'
import { AssignPickerHost } from './app/assign'
import { KillSessionProvider } from './app/killSession'
import { OutboxProvider } from './app/outbox'
import { setSettle, UndoDock } from './app/verdict'
import { waitIdle } from './lib/settle'
import { initTheme } from './lib/theme'
import { installViewportManager } from './mobile/viewport/manager'
import { registerSW } from './lib/push'
import { accelReady, installAccel } from './lib/accel'
import { onShareHost } from './lib/sharehost'
import { ConfirmProvider } from './ui/overlay'
import { TipProvider } from './ui/base'
import { UpdateBanner } from './ui/UpdateBanner'
import { Crash } from './ui/crash'
import { installGestureLog, installWheelGuard } from './ui/gesture'
import App from './App'
import './index.css'

initTheme()
// 唯一视口管理器（Mobile V2）：统一处理可见视口、软键盘与安全区，不挂阻塞式文档触摸监听，不复位 window.scrollTo
installViewportManager()
// 分享地址与访客页（/s/*，R-622）不注册所有者 Service Worker（不缓存、不订阅推送）
const shareHost = onShareHost()
const guestMode = window.location.pathname.startsWith('/s/')
if (!shareHost && !guestMode) registerSW()
// 加速地址（R-369）：加载失败逐个回主地址
installAccel()
// 妙控板双指横滑归纸鸢，不触发浏览器前进 / 后退（R-73）
installWheelGuard()
// 地址带 ?gesturelog 时记录手势事件序列，供排查真机手感（不带参数时什么都不做）
installGestureLog()

// 访客页（R-281）：/s/<token> 走单独的根，不挂所有者的登录、导航、草稿和撤销条，也不调所有者的接口。
const GuestApp = lazy(() => import('./guest/GuestApp'))
const ShareHostDenied = lazy(() => import('./guest/ShareHostDenied'))

// 分享地址上打开根路径或所有者页面（R-622）：不显示登录页和所有者界面，只显示一句「链接无效或已过期」，也不调任何接口
function renderShareHostDenied() {
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <Suspense fallback={null}>
        <ShareHostDenied />
      </Suspense>
    </StrictMode>,
  )
}

function renderGuest() {
  const qc: QueryClient = new QueryClient({
    // 访客的接口返回 401（要重新输密码）或 410（链接已失效）时，重新确认访问信息，页面随之换成输密码或被拒绝
    queryCache: new QueryCache({
      onError: (err, q) => {
        if (q.queryKey[2] !== 'meta' && err instanceof ApiError && (err.status === 401 || err.status === 410)) void qc.invalidateQueries({ queryKey: ['guest', q.queryKey[1], 'meta'] })
      },
    }),
    defaultOptions: { queries: { staleTime: 15_000, refetchOnWindowFocus: true } },
  })
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <QueryClientProvider client={qc}>
        <BrowserRouter>
          <TipProvider delayDuration={700} skipDelayDuration={300}>
            <Suspense fallback={null}>
              <GuestApp />
            </Suspense>
            <UpdateBanner />
          </TipProvider>
          <Toaster position="top-center" richColors closeButton toastOptions={{ className: 'font-sans' }} />
        </BrowserRouter>
      </QueryClientProvider>
    </StrictMode>,
  )
}

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      refetchOnWindowFocus: true,
      retry: (count, err) => !(err instanceof ApiError && err.status < 500) && count < 2,
    },
  },
})

// 撤销期结束、提交成功后，等数据请求都回来再撤掉本地的「已处理」（R-266）
setSettle(() => waitIdle({ busy: () => queryClient.isFetching() > 0 || liveQueued(), sleep: (ms) => new Promise((ok) => window.setTimeout(ok, ms)), now: () => Date.now() }))

// 任何接口返回 401：把登录状态置为未登录，路由守卫会跳回登录页。
setUnauthorizedHandler(() => {
  const cur = queryClient.getQueryData<{ initialized: boolean; logged_in: boolean; version: string }>(qk.auth)
  if (cur?.logged_in !== false) queryClient.setQueryData(qk.auth, { initialized: true, version: cur?.version ?? '', logged_in: false })
})

function renderOwner() {
  createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <TipProvider delayDuration={700} skipDelayDuration={300}>
          <ConfirmProvider>
            <KillSessionProvider>
              <OutboxProvider>
                {/* 最后一道兜底（R-712）：页面框架本身出错时也显示可恢复的提示，不整页白屏 */}
                <Crash whole>
                  <App />
                </Crash>
              </OutboxProvider>
              {/* 撤销期的顶部浮动条：受影响的元素不在屏幕上时才出现（R-201） */}
              <UndoDock />
              <AssignPickerHost />
              <UpdateBanner />
            </KillSessionProvider>
          </ConfirmProvider>
        </TipProvider>
        <Toaster position="top-center" richColors closeButton toastOptions={{ className: 'font-sans' }} />
      </BrowserRouter>
    </QueryClientProvider>
  </StrictMode>,
  )
}

// 经加速地址加载时先等签名密钥（最多 2 秒），首屏的图直接从加速地址取
void accelReady().then(() => (guestMode ? renderGuest() : shareHost ? renderShareHostDenied() : renderOwner()))
