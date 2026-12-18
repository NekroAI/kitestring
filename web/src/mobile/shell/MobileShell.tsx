import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useLocation } from 'react-router'
import { scopeKey } from '../../lib/scope'
import { tabOf } from '../../lib/tabStack'
import { useScope } from '../../app/scope'
import { AwayBar } from '../../app/brief'
import { CommandProvider } from '../../app/command'
import { Crash } from '../../ui/crash'
import type { Counts } from '../../app/shellNav'
import { MobileHeader } from './MobileHeader'
import { MobileTabBar } from './MobileTabBar'
import { MobileShellProvider, useMobileShell } from './MobileContext'
import { useScrollAnchor } from '../scroll/useScrollAnchor'
import { rememberTabRoute } from '../scroll/store'
import { saveLastSafeRoute } from '../navigation/state'
import { MOTION_DURATION, MOTION_EASE, prefersReducedMotion } from '../motion'

// 独立移动端外壳（Mobile V2 第二阶段）：
// - 外壳占满可见视口（top/left/width/height 绑定到唯一视口管理器的 --mv-* 变量），文档本身无可滚动业务内容。
// - 二级全屏页（详情、审批、编辑、会话、搜索）挂载在同级 stackHost 上，进出时底层联动轻微视差与柔和暗幕，底层 scrollTop 纹丝不动。
// - 卸载或切回桌面外壳时完整清理 html[data-mobile-app] 状态与监听。

export function MobileShell({
  counts,
  commsSearch,
  outside,
  connected,
  now,
  home,
  missing,
  missingNode,
  children,
  overlays,
}: {
  counts: Counts
  commsSearch: string
  outside: number
  connected: boolean
  now: number
  home: boolean
  missing: boolean
  missingNode: ReactNode
  children: ReactNode
  overlays: ReactNode
}) {
  const [stackHost, setStackHost] = useState<HTMLDivElement | null>(null)
  const [contentEl, setContentEl] = useState<HTMLElement | null>(null)
  const baseLayerRef = useRef<HTMLDivElement | null>(null)
  const scrimRef = useRef<HTMLDivElement | null>(null)

  const setBackdropProgress = useCallback((progress: number | null, animateMs = 0) => {
    const base = baseLayerRef.current
    const scrim = scrimRef.current
    const useTransition = animateMs > 0 && !prefersReducedMotion()
    if (progress === null) {
      if (base) {
        base.style.transition = ''
        base.style.transform = ''
        base.style.willChange = ''
      }
      if (scrim) {
        scrim.style.transition = ''
        scrim.style.opacity = '0'
        scrim.style.visibility = 'hidden'
      }
      return
    }
    const p = Math.max(0, Math.min(1, progress))
    if (p <= 0.001 && !useTransition) {
      if (base) {
        base.style.transition = ''
        base.style.transform = ''
        base.style.willChange = ''
      }
      if (scrim) {
        scrim.style.transition = ''
        scrim.style.opacity = '0'
        scrim.style.visibility = 'hidden'
      }
      return
    }
    if (base && !prefersReducedMotion()) {
      base.style.transition = useTransition ? `transform ${animateMs}ms ${MOTION_EASE.exit}` : 'none'
      base.style.willChange = 'transform'
      base.style.transform = `translate3d(${(-16 * p).toFixed(2)}px, 0, 0)`
    }
    if (scrim) {
      scrim.style.transition = useTransition ? `opacity ${animateMs}ms ${MOTION_EASE.exit}` : 'none'
      scrim.style.visibility = 'visible'
      scrim.style.opacity = p.toFixed(3)
    }
  }, [])

  // 仅在 MobileShell 挂载期间锁定文档滚动，卸载或切换桌面模式时立即恢复
  useEffect(() => {
    const root = document.documentElement
    root.dataset.mobileApp = '1'
    return () => {
      delete root.dataset.mobileApp
    }
  }, [])

  return (
    <MobileShellProvider stackHost={stackHost} contentEl={contentEl} setBackdropProgress={setBackdropProgress}>
      <CommandProvider>
        <MobileShellFrame
          counts={counts}
          commsSearch={commsSearch}
          outside={outside}
          connected={connected}
          now={now}
          home={home}
          missing={missing}
          missingNode={missingNode}
          contentEl={contentEl}
          setContentEl={setContentEl}
          setStackHost={setStackHost}
          baseLayerRef={baseLayerRef}
          scrimRef={scrimRef}
          overlays={overlays}
        >
          {children}
        </MobileShellFrame>
      </CommandProvider>
    </MobileShellProvider>
  )
}

function MobileShellFrame({
  counts,
  commsSearch,
  outside,
  connected,
  now,
  home,
  missing,
  missingNode,
  contentEl,
  setContentEl,
  setStackHost,
  baseLayerRef,
  scrimRef,
  children,
  overlays,
}: {
  counts: Counts
  commsSearch: string
  outside: number
  connected: boolean
  now: number
  home: boolean
  missing: boolean
  missingNode: ReactNode
  contentEl: HTMLElement | null
  setContentEl: (el: HTMLElement | null) => void
  setStackHost: (el: HTMLDivElement | null) => void
  baseLayerRef: React.RefObject<HTMLDivElement | null>
  scrimRef: React.RefObject<HTMLDivElement | null>
  children: ReactNode
  overlays: ReactNode
}) {
  const sc = useScope()
  const loc = useLocation()
  const { layers, scrollOwned, setBackdropProgress } = useMobileShell()
  const hasOverlayScreen = layers.length > 0
  const [scrolled, setScrolled] = useState(false)
  const routeSwapRef = useRef<HTMLDivElement>(null)
  const prevRouteRef = useRef(loc.pathname)

  // 讨论页与手机会话对话层均为全屏对话页：隐藏一级顶栏与底栏，正文区域占满可见视口（R-905 §2 / §9.2）
  const isDiscussRoute =
    sc.section === 'discuss' ||
    (sc.section === 'comms' && !!new URLSearchParams(loc.search).get('thread') && new URLSearchParams(loc.search).get('view') !== 'team')

  // 一级入口切换时的克制衔接（轻微透明度过渡，不闪白、不过度横移、不阻塞点击）
  useLayoutEffect(() => {
    if (prevRouteRef.current === loc.pathname) return
    prevRouteRef.current = loc.pathname
    const el = routeSwapRef.current
    if (!el || isDiscussRoute || prefersReducedMotion() || typeof el.animate !== 'function') return
    const a = el.animate([{ opacity: 0.72 }, { opacity: 1 }], {
      duration: MOTION_DURATION.swap,
      easing: MOTION_EASE.soft,
    })
    return () => a.cancel()
  }, [loc.pathname, isDiscussRoute])

  // 当所有二级页彻底关闭且没有正在播放离场动画的层时，确保清理底层视差与暗幕
  useEffect(() => {
    if (!hasOverlayScreen && !document.querySelector('[data-mobile-screen="leaving"]')) {
      setBackdropProgress(null)
    }
  }, [hasOverlayScreen, setBackdropProgress])

  // 顶栏柔影随正文滚动显现（只跨越 4px 阈值时触发一次状态变化，零滚动负担）
  useEffect(() => {
    if (!contentEl || isDiscussRoute) {
      setScrolled(false)
      return
    }
    const sync = () => {
      const next = contentEl.scrollTop > 4
      setScrolled((prev) => (prev === next ? prev : next))
    }
    sync()
    contentEl.addEventListener('scroll', sync, { passive: true })
    return () => contentEl.removeEventListener('scroll', sync)
  }, [contentEl, isDiscussRoute])

  // 记录各入口最近子路径与安全冷启动上下文（绝不存敏感路径或写操作参数）
  useEffect(() => {
    const sk = scopeKey(sc.scope)
    const tab = tabOf(loc.pathname)
    const sp = new URLSearchParams(loc.search)
    for (const k of ['s', 'r', 'plan', 'a', 'd', 'q', 'qp', 'bk', 'pe', 'new', 'newplan', 'chat', 'msg', 'relay', 'recap', 'pricing', 'ud', 'addr', 'ev', 'detail', 'locate']) {
      sp.delete(k)
    }
    const clean = sp.toString() ? `${loc.pathname}?${sp.toString()}` : loc.pathname
    if (!isDiscussRoute) rememberTabRoute(sk, tab, clean)
    saveLastSafeRoute(loc.pathname, loc.search)
  }, [sc.scope, loc.pathname, loc.search, isDiscussRoute])

  // 一级页正文阅读位置锚点：仅在没有全屏栈遮盖、非讨论页且子页面未主动接管滚动归属权时管理主滚动区
  const anchorKey = `${scopeKey(sc.scope)}::${loc.pathname}`
  useScrollAnchor(contentEl, anchorKey, {
    enabled: !isDiscussRoute && !hasOverlayScreen && !scrollOwned,
    resetOnMissing: true,
  })

  const scrollToTop = useCallback(() => {
    contentEl?.scrollTo({ top: 0, behavior: 'smooth' })
  }, [contentEl])

  return (
    <div
      data-mobile-shell=""
      className="fixed z-10 overflow-hidden bg-bg text-fg"
      style={{
        top: 'var(--mv-top, 0px)',
        left: 'var(--mv-left, 0px)',
        width: 'var(--mv-width, 100%)',
        height: 'var(--mv-height, 100dvh)',
      }}
    >
      {/* 底层一级界面包装：二级页进出或左缘拖回时随进度产生轻微空间视差，绝不改 contentEl.scrollTop */}
      <div
        ref={baseLayerRef}
        data-mobile-base=""
        className="grid h-full w-full grid-rows-[auto_minmax(0,1fr)] overflow-hidden"
      >
        {/* 行 1：毛玻璃顶栏 */}
        {isDiscussRoute ? (
          <div aria-hidden />
        ) : (
          <div inert={hasOverlayScreen || undefined} aria-hidden={hasOverlayScreen || undefined}>
            <MobileHeader connected={connected} outside={outside} scrolled={scrolled} />
          </div>
        )}

        {/* 行 2：唯一主纵向滚动区（底部为悬浮毛玻璃底栏预留安全内边距，最后一行永不被遮） */}
        {isDiscussRoute ? (
          <main
            data-mobile-content-host=""
            inert={hasOverlayScreen || undefined}
            aria-hidden={hasOverlayScreen || undefined}
            className="flex min-h-0 min-w-0 flex-col overflow-hidden"
          >
            <Crash resetKey={loc.pathname}>{missing && sc.section !== null ? missingNode : children}</Crash>
          </main>
        ) : (
          <main
            ref={setContentEl}
            data-mobile-content=""
            inert={hasOverlayScreen || undefined}
            aria-hidden={hasOverlayScreen || undefined}
            className="min-h-0 min-w-0 overflow-x-clip overflow-y-auto overscroll-y-contain pr-[var(--mv-safe-r)] pl-[var(--mv-safe-l)]"
          >
            <div ref={routeSwapRef} className="mx-auto min-w-0 px-4 pt-3 pb-[calc(88px+var(--mv-safe-b))]">
              {!home && <AwayBar now={now} />}
              <Crash resetKey={loc.pathname}>{missing && sc.section !== null ? missingNode : children}</Crash>
            </div>
          </main>
        )}

        {/* 悬浮毛玻璃胶囊底栏：绝对定位在底层内，随一级界面一起被二级页空间覆盖 */}
        {!isDiscussRoute && (
          <div inert={hasOverlayScreen || undefined} aria-hidden={hasOverlayScreen || undefined} className="contents">
            <MobileTabBar counts={counts} commsSearch={commsSearch} onReselectCurrent={scrollToTop} />
          </div>
        )}
      </div>

      {/* 二级全屏页打开时的柔和背景暗幕，由 MobilePageHost 与左缘手势按实时进度驱动 */}
      <div
        ref={scrimRef}
        aria-hidden
        data-mobile-scrim=""
        style={{ opacity: 0, visibility: 'hidden' }}
        className="pointer-events-none absolute inset-0 z-25 bg-black/14 dark:bg-black/32"
      />

      {/* 全屏二级页面栈宿主：与主壳共享完全一致的可见视口几何，无需 fixed + data-kb 补丁 */}
      <div ref={setStackHost} data-mobile-stack-host="" className="pointer-events-none absolute inset-0 z-30 overflow-hidden" />

      {/* 业务详情与全局浮层挂载 */}
      {overlays}
    </div>
  )
}
