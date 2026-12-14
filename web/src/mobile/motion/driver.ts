import { springCurve } from '../../lib/strip'
import { MOTION_EASE, prefersReducedMotion } from './tokens'

// 统一可中断动效与动画所有权控制器（Mobile V2 第二阶段，第 3.6 节 & 第四节）。
// 核心不变量：
// 1. 同一元素的 transform / opacity 同一时刻只由一个 MotionController 控制，绝不使用 CSS animation-fill-mode: both 锁死内联手势 transform。
// 2. 任何动画结束后立即释放动画实例（cancel），还原或清理内联样式与临时 will-change。
// 3. 动画进行中若用户再次按下，stop() 读取当前真实屏幕视觉位移（DOMMatrix / 物理曲线插值），让手势从当前位置 1:1 接手。

export type MotionHandle = {
  // 立即中断并释放动画，返回中断瞬间真实视觉位移（px）
  stop: () => { x: number; y: number }
  readonly active: boolean
}

// 读取元素当前真实的视觉平移坐标（computedStyle DOMMatrix，兼顾 WAAPI 进行中帧）
export function readTranslate(el: HTMLElement | null): { x: number; y: number } {
  if (!el || typeof window === 'undefined') return { x: 0, y: 0 }
  const raw = getComputedStyle(el).transform
  if (!raw || raw === 'none') return { x: 0, y: 0 }
  try {
    if (typeof DOMMatrixReadOnly !== 'undefined') {
      const m = new DOMMatrixReadOnly(raw)
      return { x: Number.isFinite(m.m41) ? m.m41 : 0, y: Number.isFinite(m.m42) ? m.m42 : 0 }
    }
  } catch {
    // 退回手动解析 matrix(...)
  }
  const m2d = raw.match(/^matrix\(([^)]+)\)$/)
  if (m2d) {
    const parts = m2d[1].split(',').map((s) => Number(s.trim()))
    return { x: Number.isFinite(parts[4]) ? parts[4] : 0, y: Number.isFinite(parts[5]) ? parts[5] : 0 }
  }
  const m3d = raw.match(/^matrix3d\(([^)]+)\)$/)
  if (m3d) {
    const parts = m3d[1].split(',').map((s) => Number(s.trim()))
    return { x: Number.isFinite(parts[12]) ? parts[12] : 0, y: Number.isFinite(parts[13]) ? parts[13] : 0 }
  }
  return { x: 0, y: 0 }
}

// 清理元素由手势/动效留下的内联样式与临时合成层提示
export function clearTransformStyles(el: HTMLElement | null, extra?: { opacity?: boolean; shadow?: boolean }) {
  if (!el) return
  el.style.transform = ''
  el.style.transition = ''
  el.style.willChange = ''
  if (extra?.opacity) el.style.opacity = ''
  if (extra?.shadow) el.style.boxShadow = ''
}

// 使用真实物理弹簧曲线驱动单轴平移动画（WAAPI 合成线程，120Hz/60Hz 真实时间驱动，完成后自动释放所有权）
export function animateSpringAxis(
  el: HTMLElement,
  opts: {
    axis: 'x' | 'y'
    from: number
    to: number
    // 速度单位：px/ms（与 Pointer Events 一致，内部转为 px/s 供 springCurve 使用）
    velocityPxPerMs?: number
    // 可选物理硬边界：防止如边缘返回向左快甩时弹簧负向过冲露出右缘缝隙
    min?: number
    max?: number
    // 动画结束后是否清空 transform（回到 0 时建议清空，停在非 0 如展开态则保留最终 transform）
    clearOnDone?: boolean
    onFrame?: (pos: number) => void
    onDone?: () => void
  },
): MotionHandle {
  const { axis, from, to, velocityPxPerMs = 0, min = -Infinity, max = Infinity, clearOnDone = to === 0, onFrame, onDone } = opts
  const clampBound = (v: number) => Math.max(min, Math.min(max, v))
  const write = (v: number) => {
    el.style.transform = axis === 'x' ? `translate3d(${v.toFixed(2)}px, 0, 0)` : `translate3d(0, ${v.toFixed(2)}px, 0)`
  }

  if (prefersReducedMotion() || typeof el.animate !== 'function' || (Math.abs(to - from) < 0.5 && Math.abs(velocityPxPerMs) < 0.05)) {
    if (clearOnDone) clearTransformStyles(el)
    else write(to)
    onFrame?.(to)
    onDone?.()
    return { stop: () => readTranslate(el), active: false }
  }

  const curve = springCurve(from, to, velocityPxPerMs * 1000)
  const xs = curve.xs.map(clampBound)
  const duration = Math.max(16, Math.round(curve.duration))
  const keyframes = xs.map((v) => ({
    transform: axis === 'x' ? `translate3d(${v.toFixed(2)}px, 0, 0)` : `translate3d(0, ${v.toFixed(2)}px, 0)`,
  }))

  el.style.willChange = 'transform'
  const anim = el.animate(keyframes, { duration, easing: 'linear', fill: 'forwards' })
  let alive = true
  let rafId = 0
  const t0 = performance.now()

  const sampleAt = (now: number) => {
    const f = Math.min(xs.length - 1, Math.max(0, (now - t0) / curve.step))
    const i = Math.floor(f)
    const j = Math.min(xs.length - 1, i + 1)
    return xs[i] + (xs[j] - xs[i]) * (f - i)
  }

  if (onFrame) {
    const step = () => {
      if (!alive) return
      onFrame(sampleAt(performance.now()))
      rafId = requestAnimationFrame(step)
    }
    rafId = requestAnimationFrame(step)
  }

  const release = (finalPos: number | null) => {
    alive = false
    if (rafId) cancelAnimationFrame(rafId)
    try {
      anim.cancel()
    } catch {
      // 忽略已取消动画
    }
    el.style.willChange = ''
    if (finalPos === null) el.style.transform = ''
    else write(finalPos)
  }

  anim.onfinish = () => {
    if (!alive) return
    release(clearOnDone ? null : to)
    onFrame?.(to)
    onDone?.()
  }

  return {
    get active() {
      return alive
    },
    stop() {
      if (!alive) return readTranslate(el)
      const cur = sampleAt(performance.now())
      release(cur)
      return axis === 'x' ? { x: cur, y: 0 } : { x: 0, y: cur }
    },
  }
}

// 使用标准空间曲线驱动页面/弹层进出动画（完成后立刻 cancel 释放所有权，绝不留 forwards 覆盖内联手势 transform！）
export function animateTransformEase(
  el: HTMLElement,
  opts: {
    fromTransform: string
    toTransform: string
    fromOpacity?: number
    toOpacity?: number
    duration: number
    easing?: string
    clearOnDone?: boolean
    finalTransform?: string
    onDone?: () => void
  },
): MotionHandle {
  const {
    fromTransform,
    toTransform,
    fromOpacity,
    toOpacity,
    duration,
    easing = MOTION_EASE.spatial,
    clearOnDone = true,
    finalTransform,
    onDone,
  } = opts

  if (prefersReducedMotion() || typeof el.animate !== 'function' || duration <= 0) {
    if (clearOnDone) clearTransformStyles(el, { opacity: fromOpacity !== undefined })
    else if (finalTransform !== undefined) el.style.transform = finalTransform
    onDone?.()
    return { stop: () => readTranslate(el), active: false }
  }

  const fromFrame: Keyframe = { transform: fromTransform }
  const toFrame: Keyframe = { transform: toTransform }
  if (fromOpacity !== undefined) fromFrame.opacity = fromOpacity
  if (toOpacity !== undefined) toFrame.opacity = toOpacity

  el.style.willChange = fromOpacity !== undefined ? 'transform, opacity' : 'transform'
  const anim = el.animate([fromFrame, toFrame], { duration, easing, fill: 'forwards' })
  let alive = true

  const release = (keepVisual: boolean) => {
    alive = false
    const pos = keepVisual ? readTranslate(el) : { x: 0, y: 0 }
    try {
      anim.cancel()
    } catch {
      // 忽略
    }
    el.style.willChange = ''
    if (keepVisual) {
      el.style.transform = `translate3d(${pos.x.toFixed(2)}px, ${pos.y.toFixed(2)}px, 0)`
      if (fromOpacity !== undefined) el.style.opacity = ''
    } else if (clearOnDone) {
      el.style.transform = ''
      if (fromOpacity !== undefined) el.style.opacity = ''
    } else if (finalTransform !== undefined) {
      el.style.transform = finalTransform
    }
    return pos
  }

  anim.onfinish = () => {
    if (!alive) return
    release(false)
    onDone?.()
  }

  return {
    get active() {
      return alive
    },
    stop() {
      if (!alive) return readTranslate(el)
      return release(true)
    },
  }
}

// 精准一次性拖动后合成点击防护（绝不使用长时间窗口吞掉用户下一次独立轻点）：
// 仅在本次手势真正拖动并松手后，拦截紧随其后由浏览器同一次指针序列派发的那唯一一个 click（并在下一事件轮次或新 pointerdown 时自动解除）。
export function guardPostDragClick(target: EventTarget = window) {
  let active = true
  const disarm = () => {
    if (!active) return
    active = false
    target.removeEventListener('click', onClick, true)
    window.removeEventListener('pointerdown', disarm, true)
  }
  const onClick = (e: Event) => {
    if (!active) return
    disarm()
    e.preventDefault()
    e.stopPropagation()
  }
  target.addEventListener('click', onClick, { capture: true, once: true })
  window.addEventListener('pointerdown', disarm, { capture: true, once: true })
  // 浏览器合成 click 总在 pointerup 后的同一宏任务或下一帧到达；超过 60ms 自动失效，绝不吞独立点击
  window.setTimeout(disarm, 60)
}
