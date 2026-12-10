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
import { installKeyboardFlag } from './lib/keyboard'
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
// 屏幕键盘弹起时标 data-keyboard，弹层按键盘上方的可见区重排；页面本身和底部导航不改排版（R-510，R-531，R-543）
installKeyboardFlag()
// 分享地址上（R-622）只有访客页：不注册 Service Worker（不缓存、不订阅推送）
const shareHost = onShareHost()
if (!shareHost) registerSW()
// 加速地址（R-369）：加载失败逐个回主地址
installAccel()
// 妙控板双指横滑归纸鸢，不触发浏览器前进 / 后退（R-73）
installWheelGuard()
// 地址带 ?gesturelog 时记录手势事件序列，供排查真机手感（不带参数时什么都不做）
installGestureLog()

// iOS Safari 无视 viewport 的 user-scalable=no：拦下页面级的捏合与多指缩放（gesturestart 是 Safari 的捏合手势，html 上另有
// touch-action: pan-x pan-y）。看图器用指针事件自己算缩放，不受影响。
// 不再在 document 上挂非被动的 touchmove（R-531）：有它在，浏览器每次滑动都要先等主线程跑完这个监听才能滚，
// 主线程正忙（推送来的列表补拉、重画）时滚动就卡住、不跟手。
document.addEventListener('gesturestart', (e) => e.preventDefault())
// 连点两下会触发 iOS 的双击放大：第二下拦掉默认行为，自己补发点击。看图器、批注板（touch-none）自己处理双击。
let lastTap = { t: 0, x: 0, y: 0 }
document.addEventListener(
  'touchend',
  (e) => {
    const p = e.changedTouches[0]
    if (!p || e.touches.length) return
    const quick = e.timeStamp - lastTap.t < 350 && Math.abs(p.clientX - lastTap.x) < 40 && Math.abs(p.clientY - lastTap.y) < 40
    lastTap = { t: e.timeStamp, x: p.clientX, y: p.clientY }
    const el = e.target as HTMLElement
    if (!quick || el.closest('input, textarea, select, [contenteditable], .touch-none')) return
    e.preventDefault()
    el.click()
  },
  { passive: false },
)

// 访客页（R-281）：/s/<token> 走单独的根，不挂所有者的登录、导航、草稿和撤销条，也不调所有者的接口。
const GuestApp = lazy(() => import('./guest/GuestApp'))
const ShareHostDenied = lazy(() => import('./guest/ShareHostDenied'))
const guestMode = window.location.pathname.startsWith('/s/')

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
