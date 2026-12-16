import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { cx } from '../../lib/util'
import { Leaving } from '../../ui/gesture'
import { useMobileShell } from '../shell/MobileContext'
import { useEdgeBack } from '../navigation/useEdgeBack'
import {
  animateTransformEase,
  clearTransformStyles,
  MOTION_DURATION,
  MOTION_EASE,
  prefersReducedMotion,
  readTranslate,
  type MotionHandle,
} from '../motion'

// MobilePageHost：移动端全屏二级页面容器（详情、审批、编辑、会话、搜索、设置子页等共用）。
// 第二阶段精修（第 3.6 / 5.2 节）：
// - 统一 WAAPI 空间进出（右侧自然滑入，返回沿一致反方向平滑滑出，绝不直接卸载闪消失）；
// - 入场完成后立即释放动画控制权，彻底消除 CSS animation-fill-mode: both 阻塞手势 transform；
// - 退出动画期间立刻从栈释放底层交互，不靠大面积锁等动画；中途重新打开可直接从当前视觉位置反向接回；
// - 联动底层 MobileShell 轻视差与暗幕，不改变底层阅读位置。

export function MobilePageHost({
  open,
  onClose,
  title,
  edgeBack = true,
  className,
  aside,
  children,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  edgeBack?: boolean
  className?: string
  aside?: ReactNode
  children: ReactNode
}) {
  const id = useId()
  const { active, stackHost, layers, pushLayer, setBackdropProgress } = useMobileShell()
  const [surfaceEl, setSurfaceEl] = useState<HTMLDivElement | null>(null)
  const [asideEl, setAsideEl] = useState<HTMLDivElement | null>(null)
  const [present, setPresent] = useState(open)
  const animRef = useRef<MotionHandle | null>(null)
  const asideAnimRef = useRef<MotionHandle | null>(null)
  const exitedByGestureRef = useRef(false)
  const wasOpenRef = useRef(false)
  // 退出动画期间保留最后一份打开态内容，防止路由参数清空瞬间退化成空白页右滑；
  // 退出结束、失活或卸载时立即释放引用，确保退出登录 / 权限撤销不残留敏感内容。
  const frozenChildrenRef = useRef<ReactNode>(null)
  const frozenAsideRef = useRef<ReactNode>(null)
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose
  const layersLenRef = useRef(layers.length)
  layersLenRef.current = layers.length
  const prevFocusRef = useRef<HTMLElement | null>(null)

  const isTop = open && layers.length > 0 && layers[layers.length - 1] === id

  // open 变 true 时立刻保持挂载并刷新内容；open 变 false 时等退出动画播完再卸载
  if (open && !present) setPresent(true)
  if (open && active) {
    frozenChildrenRef.current = children
    frozenAsideRef.current = aside ?? null
  } else if (!present || !active) {
    frozenChildrenRef.current = null
    frozenAsideRef.current = null
  }
  const renderedChildren = open ? children : frozenChildrenRef.current
  const renderedAside = open ? aside : frozenAsideRef.current
  const hasAside = !!renderedAside

  // 注册到页面栈并管理合理焦点归还（仅 open=true 时占栈，退场期间底层立即可交互）
  useEffect(() => {
    if (!open || !active) return
    exitedByGestureRef.current = false
    const cur = document.activeElement instanceof HTMLElement ? document.activeElement : null
    prevFocusRef.current = cur && !cur.closest('input, textarea, select, [contenteditable]') ? cur : null
    const pop = pushLayer(id)
    return () => {
      pop()
      const prev = prevFocusRef.current
      prevFocusRef.current = null
      if (prev && prev.isConnected && !prev.closest('[inert]')) {
        requestAnimationFrame(() => {
          if (prev.isConnected && !prev.closest('[inert]')) {
            try {
              prev.focus({ preventScroll: true })
            } catch {
              // 忽略焦点不可聚焦异常
            }
          }
        })
      }
    }
  }, [open, active, id, pushLayer])

  // 统一可中断空间进出动画（释放控制权，彻底无 animation-fill-mode: both 冲突）
  useLayoutEffect(() => {
    if (!active || !surfaceEl) {
      if (!open && present) setPresent(false)
      return
    }
    if (open) {
      const wasOpen = wasOpenRef.current
      wasOpenRef.current = true
      const current = animRef.current ? animRef.current.stop() : readTranslate(surfaceEl)
      animRef.current = null
      const w = surfaceEl.clientWidth || window.innerWidth || 390
      const fromX = !wasOpen && current.x === 0 ? w : current.x
      setBackdropProgress(1, fromX > 1 ? MOTION_DURATION.pageEnter : 0)
      if (prefersReducedMotion() || fromX <= 1) {
        clearTransformStyles(surfaceEl)
        return
      }
      animRef.current = animateTransformEase(surfaceEl, {
        fromTransform: `translate3d(${fromX.toFixed(2)}px, 0, 0)`,
        toTransform: 'translate3d(0, 0, 0)',
        duration: MOTION_DURATION.pageEnter,
        easing: MOTION_EASE.spatial,
        clearOnDone: true,
        onDone: () => {
          animRef.current = null
        },
      })
      return
    }

    // open === false：执行反方向退出动画（若已被左缘手势完整滑出，直接卸载不播第二段）
    wasOpenRef.current = false
    if (!present) return
    if (exitedByGestureRef.current || prefersReducedMotion()) {
      exitedByGestureRef.current = false
      animRef.current?.stop()
      animRef.current = null
      frozenChildrenRef.current = null
      frozenAsideRef.current = null
      if (layersLenRef.current === 0) setBackdropProgress(null)
      setPresent(false)
      return
    }
    const current = animRef.current ? animRef.current.stop() : readTranslate(surfaceEl)
    const w = surfaceEl.clientWidth || window.innerWidth || 390
    if (layersLenRef.current <= 1) setBackdropProgress(0, MOTION_DURATION.pageExit)
    animRef.current = animateTransformEase(surfaceEl, {
      fromTransform: `translate3d(${Math.max(0, current.x).toFixed(2)}px, 0, 0)`,
      toTransform: `translate3d(${w}px, 0, 0)`,
      duration: MOTION_DURATION.pageExit,
      easing: MOTION_EASE.exit,
      clearOnDone: false,
      finalTransform: `translate3d(${w}px, 0, 0)`,
      onDone: () => {
        animRef.current = null
        frozenChildrenRef.current = null
        frozenAsideRef.current = null
        if (layersLenRef.current === 0) setBackdropProgress(null)
        setPresent(false)
      },
    })
  }, [open, active, surfaceEl]) // eslint-disable-line react-hooks/exhaustive-deps

  // aside 第二层引用预览纸面也使用可中断 WAAPI 入场（完成后释放控制权）
  useLayoutEffect(() => {
    if (!hasAside || !asideEl) return
    asideAnimRef.current?.stop()
    const w = asideEl.clientWidth || window.innerWidth || 390
    asideAnimRef.current = animateTransformEase(asideEl, {
      fromTransform: `translate3d(${Math.round(w * 0.28)}px, 0, 0)`,
      toTransform: 'translate3d(0, 0, 0)',
      fromOpacity: 0.4,
      toOpacity: 1,
      duration: MOTION_DURATION.swap,
      easing: MOTION_EASE.spatial,
      clearOnDone: true,
      onDone: () => {
        asideAnimRef.current = null
      },
    })
    return () => {
      asideAnimRef.current?.stop()
      asideAnimRef.current = null
    }
  }, [hasAside, asideEl])

  // 组件卸载清理残留动画与冻结快照（退出登录 / 权限撤销立即释放）
  useEffect(() => () => {
    animRef.current?.stop()
    asideAnimRef.current?.stop()
    frozenChildrenRef.current = null
    frozenAsideRef.current = null
  }, [])

  // Escape 键支持（外接键盘场景，仅顶层响应）
  useEffect(() => {
    if (!open || !active || !isTop) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented) return
      if (document.querySelector('[data-ks-modal=""], [data-mobile-sheet=""]')) return
      e.preventDefault()
      onCloseRef.current()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open, active, isTop])

  // 主屏独立模式下的窄左边缘右滑返回（有 aside 覆盖时交给 aside 自己处理）
  useEdgeBack(surfaceEl, {
    enabled: open && active && isTop && edgeBack && !hasAside,
    onBack: onClose,
    animRef,
    onProgress: (p) => {
      // 只有当前是唯一覆盖层时驱动底层暗幕与视差
      if (layers.length <= 1) setBackdropProgress(p)
    },
    onGestureCommitted: () => {
      exitedByGestureRef.current = true
    },
  })

  if (!present || !active || !stackHost) return null

  const labelStr = typeof title === 'string' ? title : undefined
  const idx = layers.indexOf(id)
  // 退出中的页面放在已打开层下方（但仍高于底层一级页），确保退出途中重新打开另一页时新页立即覆盖在最上层
  const zIndex = open ? 10 + Math.max(0, idx >= 0 ? idx : layers.length) * 2 : 9

  return createPortal(
    <div
      ref={setSurfaceEl}
      role="region"
      aria-label={labelStr}
      data-mobile-screen={open ? (isTop ? 'active' : 'covered') : 'leaving'}
      inert={!open || !isTop || undefined}
      style={{ zIndex }}
      className={cx(
        'absolute inset-0 flex min-h-0 flex-col overflow-hidden bg-surface pt-[var(--mv-safe-t)] pr-[var(--mv-safe-r)] pl-[var(--mv-safe-l)] shadow-[-12px_0_32px_rgb(0_0_0/0.14)] outline-none dark:shadow-[-12px_0_32px_rgb(0_0_0/0.46)]',
        open ? 'pointer-events-auto' : 'pointer-events-none',
        className,
      )}
    >
      <Leaving value={!open}>
        <div
          inert={!open || hasAside || undefined}
          aria-hidden={!open || hasAside || undefined}
          className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
        >
          {renderedChildren}
        </div>
        {hasAside && (
          <div
            ref={setAsideEl}
            data-aside=""
            data-mobile-screen={open ? 'active' : 'leaving'}
            inert={!open || undefined}
            className="absolute inset-0 z-20 flex min-h-0 min-w-0 flex-col overflow-hidden bg-surface pt-[var(--mv-safe-t)] pr-[var(--mv-safe-r)] pl-[var(--mv-safe-l)] shadow-[-12px_0_32px_rgb(0_0_0/0.16)]"
          >
            {renderedAside}
          </div>
        )}
      </Leaving>
    </div>,
    stackHost,
  )
}
