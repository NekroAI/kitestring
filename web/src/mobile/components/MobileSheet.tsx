import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { Dialog as RDialog } from 'radix-ui'
import { X } from 'lucide-react'
import { cx } from '../../lib/util'
import { t } from '../../i18n'
import {
  animateSpringAxis,
  animateTransformEase,
  clearTransformStyles,
  GESTURE_PHYSICS,
  MOTION_DURATION,
  MOTION_EASE,
  prefersReducedMotion,
  readTranslate,
  type MotionHandle,
} from '../motion'

// MobileSheet：移动端短弹层（操作菜单、选择器、参与者面板、确认单等）。
// 第二阶段精修（第 3.6 / 四节）：
// - 统一使用可中断 WAAPI 进出动画，入场后立即释放控制权，彻底无 CSS animation-fill-mode: both 阻塞把手拖动；
// - 只有顶部把手允许拖动（Pointer Events + touch-action: none），按下可随时打断入场或回弹动画并从真实位置接手；
// - 下拉支持按位移、实际速度与反向趋势决定关闭或继承速度弹簧回弹；关闭时播放完整顺向退出动画；
// - 内容区上下滑永远走浏览器原生滚动，零触摸冲突；自动感知 --mv-kb-inset / --mv-height。

const keepForDock = {
  onInteractOutside: (e: Event) => {
    if ((e.target as HTMLElement | null)?.closest?.('[data-undo-dock]')) e.preventDefault()
  },
}

export function MobileSheet({
  open,
  onClose,
  title,
  showHeader = false,
  className,
  z = 'z-[60]',
  scrimClass = 'bg-black/35 dark:bg-black/55',
  onClosed,
  children,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  showHeader?: boolean
  className?: string
  z?: string
  scrimClass?: string
  onClosed?: () => void
  children: ReactNode
}) {
  const [sheetEl, setSheetEl] = useState<HTMLDivElement | null>(null)
  const [present, setPresent] = useState(open)
  const animRef = useRef<MotionHandle | null>(null)
  const dragRef = useRef<{
    id: number
    y0: number
    startY: number
    lastY: number
    lastT: number
    curY: number
    vy: number
  } | null>(null)
  const exitedByGestureRef = useRef(false)
  const wasOpenRef = useRef(false)
  const frozenChildrenRef = useRef<ReactNode>(null)

  if (open && !present) setPresent(true)
  if (open) frozenChildrenRef.current = children
  else if (!present) frozenChildrenRef.current = null
  const renderedChildren = open ? children : frozenChildrenRef.current

  useEffect(() => {
    if (!present) onClosed?.()
  }, [present, onClosed])

  // 统一可中断进出动画（无 fill-mode: both 锁死 transform）
  useLayoutEffect(() => {
    if (!sheetEl) {
      if (!open && present) setPresent(false)
      return
    }
    if (open) {
      exitedByGestureRef.current = false
      const wasOpen = wasOpenRef.current
      wasOpenRef.current = true
      const cur = animRef.current ? animRef.current.stop() : readTranslate(sheetEl)
      animRef.current = null
      const h = sheetEl.offsetHeight || 360
      const fromY = !wasOpen && cur.y === 0 ? h : cur.y
      if (prefersReducedMotion() || fromY <= 1) {
        clearTransformStyles(sheetEl)
        return
      }
      animRef.current = animateSpringAxis(sheetEl, {
        axis: 'y',
        from: fromY,
        to: 0,
        clearOnDone: true,
        onDone: () => {
          animRef.current = null
        },
      })
      return
    }

    wasOpenRef.current = false
    if (!present) return
    if (exitedByGestureRef.current || prefersReducedMotion()) {
      exitedByGestureRef.current = false
      animRef.current?.stop()
      animRef.current = null
      setPresent(false)
      return
    }
    const cur = animRef.current ? animRef.current.stop() : readTranslate(sheetEl)
    const h = sheetEl.offsetHeight || 360
    animRef.current = animateTransformEase(sheetEl, {
      fromTransform: `translate3d(0, ${Math.max(0, cur.y).toFixed(2)}px, 0)`,
      toTransform: `translate3d(0, ${h}px, 0)`,
      duration: MOTION_DURATION.sheetExit,
      easing: MOTION_EASE.exit,
      clearOnDone: false,
      finalTransform: `translate3d(0, ${h}px, 0)`,
      onDone: () => {
        animRef.current = null
        frozenChildrenRef.current = null
        setPresent(false)
      },
    })
  }, [open, sheetEl]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => () => {
    animRef.current?.stop()
    frozenChildrenRef.current = null
  }, [])

  const springBack = (fromY: number, vy: number) => {
    dragRef.current = null
    if (!sheetEl) return
    animRef.current = animateSpringAxis(sheetEl, {
      axis: 'y',
      from: fromY,
      to: 0,
      velocityPxPerMs: vy,
      clearOnDone: true,
      onDone: () => {
        animRef.current = null
      },
    })
  }

  const onHandleDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (!e.isPrimary || !sheetEl) return
    const pos = animRef.current ? animRef.current.stop() : readTranslate(sheetEl)
    animRef.current = null
    dragRef.current = {
      id: e.pointerId,
      y0: e.clientY,
      startY: pos.y,
      lastY: e.clientY,
      lastT: performance.now(),
      curY: pos.y,
      vy: 0,
    }
    try {
      e.currentTarget.setPointerCapture(e.pointerId)
    } catch {
      /* 忽略合成事件 */
    }
    sheetEl.style.transition = 'none'
    sheetEl.style.willChange = 'transform'
  }

  const onHandleMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId || !sheetEl) return
    const now = performance.now()
    const dt = Math.max(1, now - d.lastT)
    const rawVy = (e.clientY - d.lastY) / dt
    d.vy = d.vy * 0.4 + rawVy * 0.6
    d.lastY = e.clientY
    d.lastT = now
    const raw = d.startY + (e.clientY - d.y0)
    // 向上拉给予柔和橡皮筋阻尼，向下拉 1:1 跟手
    const visualY = raw < 0 ? -Math.min(GESTURE_PHYSICS.sheetUpRubLimit, Math.abs(raw) * 0.2) : raw
    d.curY = visualY
    sheetEl.style.transform = `translate3d(0, ${visualY.toFixed(2)}px, 0)`
  }

  const onHandleUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId || !sheetEl) return
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      try {
        e.currentTarget.releasePointerCapture(e.pointerId)
      } catch {
        /* 忽略 */
      }
    }
    const liveVy = performance.now() - d.lastT > 90 ? 0 : d.vy
    const reversing = liveVy < -0.25
    const shouldClose = !reversing && (d.curY >= GESTURE_PHYSICS.sheetClosePx || (d.curY >= 24 && liveVy >= GESTURE_PHYSICS.sheetCloseVy))
    dragRef.current = null
    if (shouldClose) {
      const h = sheetEl.offsetHeight || 360
      const remain = Math.max(0, h - Math.max(0, d.curY))
      const dur = Math.max(100, Math.min(MOTION_DURATION.sheetExit, Math.round(remain / Math.max(0.9, liveVy))))
      animRef.current = animateTransformEase(sheetEl, {
        fromTransform: `translate3d(0, ${Math.max(0, d.curY).toFixed(2)}px, 0)`,
        toTransform: `translate3d(0, ${h}px, 0)`,
        duration: dur,
        easing: MOTION_EASE.exit,
        clearOnDone: false,
        finalTransform: `translate3d(0, ${h}px, 0)`,
        onDone: () => {
          animRef.current = null
          exitedByGestureRef.current = true
          onClose()
        },
      })
    } else {
      springBack(d.curY, liveVy)
    }
  }

  if (!present) return null

  return (
    <RDialog.Root open={present} onOpenChange={(o) => !o && onClose()}>
      <RDialog.Portal>
        <RDialog.Overlay className={cx('modal-fade fixed inset-0 transition-opacity duration-200', !open && 'opacity-0', z, scrimClass)} />
        <RDialog.Content
          aria-describedby={undefined}
          data-mobile-sheet={open ? 'open' : 'leaving'}
          data-ks-modal=""
          onOpenAutoFocus={(e) => e.preventDefault()}
          {...keepForDock}
          ref={setSheetEl}
          style={{
            bottom: 'var(--mv-kb-inset, 0px)',
            maxHeight: 'calc(var(--mv-height, 100dvh) - max(12px, var(--mv-safe-t)))',
          }}
          className={cx(
            'fixed inset-x-0 flex flex-col overflow-hidden rounded-t-3xl border-t border-line bg-surface shadow-pop outline-none',
            'pr-[var(--mv-safe-r)] pb-[max(0.75rem,var(--mv-safe-b))] pl-[var(--mv-safe-l)]',
            !open && 'pointer-events-none',
            z,
            className,
          )}
        >
          {/* 只有顶部把手区域允许拖动，内容区上下滑永远原生滚动 */}
          <div
            data-sheet-handle=""
            onPointerDown={onHandleDown}
            onPointerMove={onHandleMove}
            onPointerUp={onHandleUp}
            onPointerCancel={() => dragRef.current && springBack(dragRef.current.curY, 0)}
            className="flex shrink-0 cursor-grab touch-none flex-col items-center pt-2.5 pb-1.5 select-none active:cursor-grabbing"
          >
            <div className="h-1.5 w-10 rounded-full bg-line-strong" />
          </div>
          {showHeader ? (
            <div className="flex shrink-0 items-center gap-2 border-b border-line px-4 pb-2.5">
              <RDialog.Title className="min-w-0 flex-1 truncate text-title text-fg">{title}</RDialog.Title>
              <button
                type="button"
                onClick={onClose}
                aria-label={t.common.close}
                className="press flex size-9 shrink-0 items-center justify-center rounded-full text-fg-3 hover:bg-hover hover:text-fg"
              >
                <X className="size-4" />
              </button>
            </div>
          ) : (
            <RDialog.Title className="sr-only">{title}</RDialog.Title>
          )}
          <div inert={!open || undefined} className="min-h-0 flex-1 overflow-y-auto overscroll-y-contain">{renderedChildren}</div>
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  )
}
