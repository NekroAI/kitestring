import { useEffect, useRef, type MutableRefObject } from 'react'
import { isStandaloneDisplay } from './state'
import {
  animateSpringAxis,
  animateTransformEase,
  clearTransformStyles,
  GESTURE_PHYSICS,
  guardPostDragClick,
  MOTION_DURATION,
  MOTION_EASE,
  readTranslate,
  type MotionHandle,
} from '../motion'

// 窄左边缘跟手右滑返回（Mobile V2 第二阶段，第 3.6 / 5.2 节）：
// - 仅在主屏独立模式（standalone）、可返回且当前不在编辑 / 媒体画布 / 横滚区时启用；浏览器模式交给 Safari 系统原生边缘返回。
// - 纯 Pointer Events（零非被动 touchmove），真实改变元素 transform（无 CSS animation-fill-mode: both 阻塞）；
// - 动画进行中按下可立刻中断并从当前真实视觉位移继续；松手综合位移、实际速度与反方向趋势决定返回或弹回；
// - 实时回调 onProgress(1 -> 0) 驱动底层页面轻视差与暗幕联动；取消时不导航、绝不误吞后续独立点击。

export function useEdgeBack(
  el: HTMLElement | null,
  opts: {
    enabled: boolean
    onBack: () => void
    // 可选共享当前页面动画句柄：手指按下时可打断入场或回弹动画并从当前视觉位置接手
    animRef?: MutableRefObject<MotionHandle | null>
    // 实时覆盖进度（1 = 全覆盖，0 = 完全移出），用于驱动底层暗幕与轻微视差
    onProgress?: (p: number | null) => void
    // 手势已完成离场动画，通知宿主无需重复播放退出动画
    onGestureCommitted?: () => void
  },
) {
  const onBackRef = useRef(opts.onBack)
  onBackRef.current = opts.onBack
  const onProgressRef = useRef(opts.onProgress)
  onProgressRef.current = opts.onProgress
  const onCommittedRef = useRef(opts.onGestureCommitted)
  onCommittedRef.current = opts.onGestureCommitted
  const ownAnimRef = useRef<MotionHandle | null>(null)
  const animRef = opts.animRef ?? ownAnimRef

  useEffect(() => {
    if (!el || !opts.enabled || !isStandaloneDisplay()) return

    let activeId: number | null = null
    let x0 = 0
    let y0 = 0
    let startVisualX = 0
    let lastX = 0
    let lastT = 0
    let vx = 0
    let locked = false
    let curX = 0

    const stopRunning = () => {
      const h = animRef.current
      if (!h) return { x: readTranslate(el).x, y: 0 }
      animRef.current = null
      return h.stop()
    }

    const emitProgress = (x: number) => {
      const w = el.clientWidth || window.innerWidth || 390
      onProgressRef.current?.(Math.max(0, Math.min(1, 1 - x / w)))
    }

    const cancelSpringBack = (releaseVx = 0) => {
      activeId = null
      const wasLocked = locked
      const fromX = curX
      locked = false
      curX = 0
      vx = 0
      if (!wasLocked) return
      animRef.current = animateSpringAxis(el, {
        axis: 'x',
        from: fromX,
        to: 0,
        min: 0,
        velocityPxPerMs: releaseVx,
        clearOnDone: true,
        onFrame: (pos) => emitProgress(Math.max(0, pos)),
        onDone: () => {
          animRef.current = null
          clearTransformStyles(el, { shadow: true })
          onProgressRef.current?.(1)
        },
      })
    }

    const onDown = (e: PointerEvent) => {
      if ((e.pointerType !== 'touch' && e.pointerType !== 'pen') || !e.isPrimary) return
      if (e.clientX > GESTURE_PHYSICS.edgeWidth) return
      const target = e.target instanceof Element ? e.target : null
      if (!target) return
      if (target.closest('input, textarea, select, [contenteditable="true"], .touch-none, [data-no-edge-back]')) return
      const pos = stopRunning()
      activeId = e.pointerId
      x0 = e.clientX
      y0 = e.clientY
      startVisualX = Math.max(0, pos.x)
      curX = startVisualX
      lastX = e.clientX
      lastT = performance.now()
      vx = 0
      locked = startVisualX > 2
      if (locked) {
        el.style.transition = 'none'
        el.style.willChange = 'transform'
        el.style.transform = `translate3d(${curX.toFixed(2)}px, 0, 0)`
      }
    }

    const onMove = (e: PointerEvent) => {
      if (activeId === null || e.pointerId !== activeId) return
      const rawDx = e.clientX - x0
      const rawDy = Math.abs(e.clientY - y0)
      if (!locked) {
        if (Math.hypot(rawDx, rawDy) < GESTURE_PHYSICS.edgeSlop) return
        if (rawDx <= 0 || rawDy > rawDx * GESTURE_PHYSICS.edgeMaxRatioY) {
          activeId = null
          return
        }
        locked = true
        // 锁定瞬间以当前指针为起点，避免跳变
        x0 = e.clientX - startVisualX
        try {
          el.setPointerCapture(e.pointerId)
        } catch {
          /* 合成事件忽略 */
        }
        el.style.transition = 'none'
        el.style.willChange = 'transform'
        el.style.boxShadow = '-14px 0 36px rgb(0 0 0 / 0.16)'
      }
      const now = performance.now()
      const dt = Math.max(1, now - lastT)
      const stepV = (e.clientX - lastX) / dt
      vx = vx * 0.4 + stepV * 0.6
      lastX = e.clientX
      lastT = now

      const maxW = el.clientWidth || window.innerWidth || 390
      curX = Math.max(0, Math.min(maxW, e.clientX - x0))
      el.style.transform = `translate3d(${curX.toFixed(2)}px, 0, 0)`
      emitProgress(curX)
    }

    const onEnd = (e: PointerEvent) => {
      if (activeId === null || e.pointerId !== activeId) return
      if (el.hasPointerCapture(e.pointerId)) {
        try {
          el.releasePointerCapture(e.pointerId)
        } catch {
          /* 忽略 */
        }
      }
      if (!locked) {
        activeId = null
        return
      }
      guardPostDragClick(window)

      const w = el.clientWidth || window.innerWidth || 390
      const liveVx = performance.now() - lastT > 90 ? 0 : vx
      const commitDist = Math.max(GESTURE_PHYSICS.edgeCommitMinPx, Math.round(w * GESTURE_PHYSICS.edgeCommitRatio))
      // 反方向趋势保护：松手前明显往左拉回时尊重用户取消意图
      const reversing = liveVx < -0.25
      const shouldCommit = !reversing && (curX >= commitDist || (curX >= 32 && liveVx >= GESTURE_PHYSICS.edgeCommitVx))

      if (!shouldCommit) {
        cancelSpringBack(liveVx)
        return
      }

      activeId = null
      locked = false
      const fromX = curX
      const remain = Math.max(0, w - fromX)
      // 按剩余距离与实际松手速度计算自然收尾时长（110ms ~ pageExit）
      const speedPxMs = Math.max(0.9, liveVx)
      const dur = Math.max(110, Math.min(MOTION_DURATION.pageExit, Math.round(remain / speedPxMs)))
      onProgressRef.current?.(0)
      animRef.current = animateTransformEase(el, {
        fromTransform: `translate3d(${fromX.toFixed(2)}px, 0, 0)`,
        toTransform: `translate3d(${w}px, 0, 0)`,
        duration: dur,
        easing: MOTION_EASE.exit,
        clearOnDone: false,
        finalTransform: `translate3d(${w}px, 0, 0)`,
        onDone: () => {
          animRef.current = null
          clearTransformStyles(el, { shadow: true })
          onProgressRef.current?.(null)
          onCommittedRef.current?.()
          onBackRef.current()
        },
      })
    }

    const onCancel = () => {
      if (activeId === null) return
      cancelSpringBack(0)
    }

    el.addEventListener('pointerdown', onDown, { passive: true })
    el.addEventListener('pointermove', onMove, { passive: true })
    el.addEventListener('pointerup', onEnd, { passive: true })
    el.addEventListener('pointercancel', onCancel, { passive: true })
    return () => {
      if (activeId !== null || locked) {
        activeId = null
        locked = false
        clearTransformStyles(el, { shadow: true })
      }
      el.removeEventListener('pointerdown', onDown)
      el.removeEventListener('pointermove', onMove)
      el.removeEventListener('pointerup', onEnd)
      el.removeEventListener('pointercancel', onCancel)
    }
  }, [el, opts.enabled, animRef])
}
