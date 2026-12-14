import { createContext, useContext, useEffect, useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { animate, motion, useMotionValue, useMotionValueEvent, useTransform, type AnimationPlaybackControls, type MotionValue, type Transition } from 'motion/react'
import { cx, useDesktop } from '../lib/util'
import { Crash } from './crash'
import { clamp, G, rebase, rub } from '../lib/gesture'
import { springCurve, StripCore, type StripOpts } from '../lib/strip'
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
} from '../mobile/motion'

// 全站手势（R-73，D-491 定稿）：一套参数、一种弹簧、按下即打断。
// - 参数与纯逻辑（松手判定、妙控板一段手势的聚合）在 lib/gesture.ts，这里是接到 DOM / React 上的部分。
// - 所有跟手的动画（看图胶片带、抽屉切换上一件 / 下一件、抽屉下拉 / 右拖关闭、列表左滑、长按菜单面板）都用 spring()，
//   松手时的速度带进弹簧；动画进行中手指一按下，动画停在当前位置，手势从这里接着走（像 macOS 的可中断动画）。
// - 拖动过程中不触发 React 渲染：位移写进 motion value / 直接写 transform。
// - 长按（菜单、拖拽、提示）统一 G.longPress；判定方向前先过 G.slop 死区。
// - 触屏横滑在屏幕左缘 G.edge 内起手时不接，留给浏览器的侧滑返回。
// - 妙控板双指横滑全站归纸鸢（installWheelGuard）：抽屉 / 看图里是上一件 / 下一件，能横向滚动的区域照常横滚，其它地方吃掉。
// 系统开了「减少动态效果」时不做弹簧动画（直接到位，和全站 CSS 动效的处理一致），手势本身照常跟手。

export { clamp, G, rub }

export const reducedMotion = () => typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches

// spring：全站唯一一种弹簧（刚度 380、阻尼 38，接近临界阻尼、几乎不回弹）；velocity 是松手时的速度。减少动态效果时直接到位。
export function spring(velocity = 0): Transition {
  return reducedMotion() ? { duration: 0 } : { type: 'spring', stiffness: G.stiffness, damping: G.damping, velocity }
}

// springTo：把一个值用这种弹簧带到 to；返回的控制可以 stop()（按下即打断）。
export const springTo = (v: MotionValue<number>, to: number, velocity = 0, onComplete?: () => void): AnimationPlaybackControls =>
  animate(v, to, { ...(spring(velocity) as object), onComplete } as never)

// ---------- 手势日志（排查真机手感用）----------
// 地址带 ?gesturelog 时才启用（本标签页之后一直开着）：记录原始的 wheel / pointer / touch 事件序列和每帧带子位置、判定，
// 右下角一个只有图标的按钮导出 JSON（下载，同时尽量复制到剪贴板）。不带参数时什么都不做、什么都不显示。
type LogRow = Record<string, unknown>
const LOG_MAX = 40000
const logRows: LogRow[] = []
let logOn = false
export const glog = (row: LogRow) => {
  if (!logOn) return
  logRows.push({ t: Math.round(performance.now() * 10) / 10, ...row })
  if (logRows.length > LOG_MAX) logRows.splice(0, logRows.length - LOG_MAX)
}
export function installGestureLog() {
  if (typeof window === 'undefined') return
  try {
    if (new URLSearchParams(location.search).has('gesturelog')) sessionStorage.setItem('ks.gesturelog', '1')
    logOn = sessionStorage.getItem('ks.gesturelog') === '1'
  } catch {
    logOn = new URLSearchParams(location.search).has('gesturelog')
  }
  if (!logOn) return
  const r = (n: number) => Math.round(n * 100) / 100
  const opts = { capture: true, passive: true } as const
  window.addEventListener('wheel', (e) => glog({ k: 'wheel', dx: r(e.deltaX), dy: r(e.deltaY), mode: e.deltaMode, x: e.clientX, y: e.clientY, ctrl: e.ctrlKey || undefined }), opts)
  for (const type of ['pointerdown', 'pointermove', 'pointerup', 'pointercancel'] as const)
    window.addEventListener(type, (e) => glog({ k: type, pt: e.pointerType, id: e.pointerId, x: r(e.clientX), y: r(e.clientY) }), opts)
  for (const type of ['touchstart', 'touchmove', 'touchend', 'touchcancel'] as const)
    window.addEventListener(type, (e) => glog({ k: type, n: e.touches.length, c: e.cancelable, pts: [...e.changedTouches].map((p) => [r(p.clientX), r(p.clientY)]) }), opts)
  // 事件之后还有没有被拦下（defaultPrevented）：冒泡阶段最后再记一次
  window.addEventListener('wheel', (e) => glog({ k: 'wheel-end', prevented: e.defaultPrevented }), { passive: true })
  window.addEventListener('touchmove', (e) => glog({ k: 'touchmove-end', prevented: e.defaultPrevented }), { passive: true })
  const env = { ua: navigator.userAgent, w: innerWidth, h: innerHeight, dpr: devicePixelRatio, touch: navigator.maxTouchPoints, reduced: reducedMotion() }
  const exportLog = () => {
    const json = JSON.stringify({ env, at: new Date().toISOString(), rows: logRows })
    try {
      void navigator.clipboard?.writeText(json)
    } catch {
      /* 剪贴板不可用时只下载 */
    }
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([json], { type: 'application/json' }))
    a.download = `gesturelog-${Date.now()}.json`
    document.body.appendChild(a)
    a.click()
    a.remove()
  }
  const mount = () => {
    const b = document.createElement('button')
    b.setAttribute('aria-label', 'export')
    b.style.cssText = 'position:fixed;right:10px;bottom:calc(10px + env(safe-area-inset-bottom));z-index:2147483647;width:34px;height:34px;border-radius:17px;border:1px solid rgba(0,0,0,.15);background:rgba(255,255,255,.85);display:flex;align-items:center;justify-content:center;opacity:.7;pointer-events:auto'
    b.innerHTML = '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="#333" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3v12"/><path d="m7 10 5 5 5-5"/><path d="M5 21h14"/></svg>'
    // 抽屉开着时（模态）点它不算点到抽屉外面
    for (const type of ['pointerdown', 'mousedown', 'touchstart'] as const) b.addEventListener(type, (e) => e.stopPropagation())
    b.addEventListener('click', (e) => {
      e.stopPropagation()
      exportLog()
    })
    document.body.appendChild(b)
  }
  if (document.body) mount()
  else window.addEventListener('DOMContentLoaded', mount)
  ;(window as unknown as { ksGestureLog: unknown }).ksGestureLog = { rows: logRows, export: exportLog }
}

// tracker：最近 100ms 的位置采样，松手时算速度；停住再松手 = 没有速度。
export function tracker() {
  const s: { x: number; y: number; t: number }[] = []
  return {
    add(x: number, y: number, t = performance.now()) {
      s.push({ x, y, t })
      while (s.length > 2 && t - s[0].t > 100) s.shift()
    },
    v() {
      if (s.length < 2) return { x: 0, y: 0 }
      const a = s[0]
      const b = s[s.length - 1]
      if (performance.now() - b.t > 80) return { x: 0, y: 0 }
      const dt = (b.t - a.t) / 1000 || 1
      return { x: (b.x - a.x) / dt, y: (b.y - a.y) / dt }
    },
  }
}

// swallowClick：只拦截本次成功拖动松手后紧跟着派发的同一次合成 click（<= 80ms），不吞掉取消后或 135ms 后的独立点击（Mobile V2 第 3.4 节）。
export function swallowClick() {
  const armedAt = performance.now()
  const f = (e: Event) => {
    window.removeEventListener('click', f, { capture: true })
    if (performance.now() - armedAt > 80) return
    e.stopPropagation()
    e.preventDefault()
  }
  window.addEventListener('click', f, { capture: true, once: true })
  window.setTimeout(() => window.removeEventListener('click', f, { capture: true }), 80)
}

// scrollsX：el 往 dx 方向（正数向右）还能横向滚动的最近祖先（到 stop 为止）；没有返回 null。
export function scrollsX(target: EventTarget | null, dx: number, stop?: Element | null): HTMLElement | null {
  let el = target instanceof Element ? target : null
  while (el && el !== stop && el !== document.body && el !== document.documentElement) {
    if (el instanceof HTMLElement && el.scrollWidth > el.clientWidth + 1) {
      const ox = getComputedStyle(el).overflowX
      if (ox === 'auto' || ox === 'scroll') {
        const max = el.scrollWidth - el.clientWidth
        if (dx > 0 ? el.scrollLeft < max - 1 : el.scrollLeft > 1) return el
      }
    }
    el = el.parentElement
  }
  return null
}

// scrollerOf：手指下最近的竖向滚动区（下拉关闭时看它是否已在顶部）。
export function scrollerOf(target: EventTarget | null, stop?: Element | null): HTMLElement | null {
  let el = target instanceof Element ? target : null
  while (el && el !== stop) {
    if (el instanceof HTMLElement && el.scrollHeight > el.clientHeight + 1) {
      const oy = getComputedStyle(el).overflowY
      if (oy === 'auto' || oy === 'scroll') return el
    }
    el = el.parentElement
  }
  return null
}

const unit = (e: WheelEvent) => (e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? 400 : 1)
export const wheelDelta = (e: WheelEvent) => ({ dx: e.deltaX * unit(e), dy: e.deltaY * unit(e) })

// installWheelGuard：妙控板双指横滑全站归纸鸢（D-491）。配合根元素的 overscroll-behavior-x: none：
// 抽屉、看图自己的监听先处理（切换上一件 / 下一件）并 preventDefault；能横向滚动的区域照常横滚；
// 其它地方的横向滚动一律吃掉，不触发浏览器的前进 / 后退。
export function installWheelGuard() {
  window.addEventListener(
    'wheel',
    (e) => {
      if (e.defaultPrevented || e.ctrlKey) return
      const { dx, dy } = wheelDelta(e)
      if (Math.abs(dx) <= Math.abs(dy)) return
      if (scrollsX(e.target, dx)) return
      e.preventDefault()
    },
    { passive: false },
  )
}

// ---------- 胶片带 ----------

export type Strip = {
  pos: MotionValue<number>
  snapTo: (page: number, velocity?: number, then?: () => void) => void
  go: (d: number) => void
  begin: () => void
  move: (dx: number) => void
  end: (velocity?: number) => void
  wheel: (dx: number, dy: number, t?: number) => boolean
  shift: (dx: number, settleTo?: number) => void
  dragging: () => boolean
  stop: () => void
}

// useStrip：一条按页排的带子（第 k 页在 k × W）。逻辑在 lib/strip.ts 的 StripCore（可回放测试），这里接上 motion：
// 位置是 motion value（拖动中只写它，不触发 React 渲染），弹簧是全站同一种（spring()）。
// limit：带子能走的范围 [lo, hi]（px），超出部分越拖越沉；land：决定落到哪一页（默认直接弹过去）；onRest：动画停下。
// compositorSpring：同一种弹簧，但按轨迹生成关键帧交给 WAAPI（合成线程跑，不吃主线程帧率）。
// 被打断（stop）时按当前时刻在轨迹上插值出位置，写回 motion value，再取消动画——屏幕上接得住；
// 跑的过程中每 16ms 把当前位置报给 tick（抽屉切换「走过半页就切」用），不改 motion value、不触发渲染。
function compositorSpring(el: HTMLElement, pos: MotionValue<number>, to: number, velocity: number, onDone: () => void, tick: (v: number) => void, expose: (f: (() => { x: number; v: number }) | null) => void): AnimationPlaybackControls {
  const from = pos.get()
  const curve = springCurve(from, to, velocity)
  const t0 = performance.now()
  const at = (now: number) => {
    const f = Math.min(curve.xs.length - 1, Math.max(0, (now - t0) / curve.step))
    const i = Math.floor(f)
    const j = Math.min(curve.xs.length - 1, i + 1)
    const x = curve.xs[i] + (curve.xs[j] - curve.xs[i]) * (f - i)
    return { x, v: ((curve.xs[j] - curve.xs[i]) / curve.step) * 1000 }
  }
  const a = el.animate(
    curve.xs.map((x) => ({ transform: `translate3d(${-x}px,0,0)` })),
    { duration: Math.max(1, curve.duration), easing: 'linear', fill: 'forwards' },
  )
  a.startTime = t0
  let alive = true
  const probe = window.setInterval(() => alive && tick(at(performance.now()).x), 16)
  expose(() => at(performance.now()))
  const finish = (x: number) => {
    alive = false
    window.clearInterval(probe)
    expose(null)
    pos.set(x)
    a.cancel()
  }
  a.onfinish = () => {
    if (!alive) return
    finish(to)
    onDone()
  }
  glog({ k: 'compositor', from: Math.round(from), to: Math.round(to), ms: Math.round(curve.duration) })
  return { stop: () => alive && finish(at(performance.now()).x) } as unknown as AnimationPlaybackControls
}

// el：带子对应的元素（transform = translate3d(-位置)）。给了就把松手后的弹簧交给 WAAPI，由合成线程跑：
// iPadOS / iOS Safari 默认把页面渲染（含 requestAnimationFrame）限制在 60Hz 左右（设置里的「Prefer Page Rendering
// Updates near 60fps」默认开），而 Core Animation 跑的 transform 动画在 ProMotion 上能到 120Hz（WebKit bug 257862 / 267541）。
export function useStrip(W: number, o: Omit<StripOpts, 'W'> & { el?: () => HTMLElement | null } = {}): Strip {
  const pos = useMotionValue(0)
  const w = useRef(W)
  w.current = W || 1
  const opts = useRef(o)
  opts.current = o
  const ref = useRef<Strip>(null!)
  const live = useRef<(() => { x: number; v: number }) | null>(null) // 合成线程上的弹簧此刻的位置 / 速度
  if (!ref.current) {
    const core = new StripCore(
      {
        get: () => pos.get(),
        set: (v) => pos.set(v),
        velocity: () => live.current?.().v ?? pos.getVelocity(),
        spring: (to, velocity, onDone) => {
          const el = opts.current.el?.()
          return el && !reducedMotion() && typeof el.animate === 'function' ? compositorSpring(el, pos, to, velocity, onDone, (v) => core.tick(v), (fn) => (live.current = fn)) : springTo(pos, to, velocity, onDone)
        },
        now: () => performance.now(),
        setTimer: (fn, ms) => window.setTimeout(fn, ms),
        clearTimer: (id) => window.clearTimeout(id),
        log: (row) => glog(row),
      },
      {
        W: () => w.current,
        limit: () => opts.current.limit?.() ?? null,
        land: (page, v) => (opts.current.land ? opts.current.land(page, v) : core.snapTo(page, v)),
        onRest: () => opts.current.onRest?.(),
        get name() {
          return opts.current.name
        },
      },
    )
    pos.on('change', (v) => {
      if (logOn) glog({ k: 'pos', src: opts.current.name, v: Math.round(v * 10) / 10 })
      core.tick(v)
    })
    ref.current = {
      pos,
      snapTo: (page, v, then) => core.snapTo(page, v, then),
      go: (d) => core.go(d),
      begin: () => core.begin(),
      move: (dx) => core.move(dx),
      end: (v) => core.end(v),
      wheel: (dx, dy, t) => core.wheel(dx, dy, t),
      shift: (dx, to) => core.shift(dx, to),
      dragging: () => core.dragging(),
      stop: () => core.stop(),
    }
  }
  return ref.current
}

// ---------- 统一的拖动识别 ----------

export type DragStart = { x0: number; y0: number; target: Element; touch: boolean }
export type DragHandlers<S> = {
  // 按下：返回 null 表示这次不接（例如点在按钮上）；返回的状态在 move / end 里带着
  start: (p: DragStart) => S | null
  // 过了死区之后第一次判定方向：返回 false 表示交还浏览器（竖向滚动、选字……）
  lock: (s: S, axis: 'x' | 'y', dx: number, dy: number) => boolean
  move: (s: S, dx: number, dy: number) => void
  end: (s: S, v: { x: number; y: number }, cancel: boolean) => void
  // 没有接成拖动就结束（只是点了一下，或交还了浏览器）：被按下打断的动画在这里接着走完
  tap?: (s: S) => void
  mouse?: (p: DragStart) => boolean // 鼠标也接（例如右侧面板按住顶栏右拖关闭）；默认只接触屏
  early?: (s: S, dx: number, dy: number) => boolean // 还在死区里时是否先拦下浏览器默认
}

// useDrag：触屏（以及按需的鼠标）拖动识别——先过死区再定方向，定下来之后吃掉浏览器默认（不滚动页面）。
// 用原生非被动监听：iOS 只有这样才能在确定横向后 preventDefault 掉竖向滚动。多指触摸时放弃。
export function useDrag<S>(el: HTMLElement | null, h: DragHandlers<S>) {
  const hr = useRef(h)
  hr.current = h
  useEffect(() => {
    if (!el) return
    type A = { s: S; x0: number; y0: number; tr: ReturnType<typeof tracker>; axis: 'x' | 'y' | null; dropped: boolean }
    let a: A | null = null
    let lastTouch = 0
    const begin = (x: number, y: number, target: Element, touch: boolean) => {
      const s = hr.current.start({ x0: x, y0: y, target, touch })
      if (s === null) return (a = null)
      a = { s, x0: x, y0: y, tr: tracker(), axis: null, dropped: false }
      a.tr.add(x, y)
    }
    const step = (x: number, y: number, ev: Event) => {
      if (!a || a.dropped) return
      a.tr.add(x, y)
      const dx = x - a.x0
      const dy = y - a.y0
      if (!a.axis) {
        if (Math.hypot(dx, dy) < G.slop) {
          // 死区里方向已经很明确、而且会接：先拦下浏览器默认，免得 iOS 先开始竖向滚动、之后的 touchmove 拦不住
          if (ev.cancelable && hr.current.early?.(a.s, dx, dy)) ev.preventDefault()
          return
        }
        const axis = Math.abs(dx) > Math.abs(dy) * G.ratio ? 'x' : 'y'
        if (!hr.current.lock(a.s, axis, dx, dy)) {
          a.dropped = true
          return
        }
        a.axis = axis
      }
      if (ev.cancelable) ev.preventDefault()
      if (ev instanceof MouseEvent) getSelection()?.removeAllRanges() // 鼠标拖顶栏时不顺带选中文字
      hr.current.move(a.s, dx, dy)
    }
    const finish = (cancel: boolean) => {
      const cur = a
      a = null
      if (!cur) return
      if (cur.axis) {
        if (!cancel) swallowClick()
        hr.current.end(cur.s, cancel ? { x: 0, y: 0 } : cur.tr.v(), cancel)
      } else hr.current.tap?.(cur.s)
    }
    const ts = (e: TouchEvent) => {
      lastTouch = performance.now()
      if (e.touches.length !== 1) return finish(true)
      const t = e.touches[0]
      begin(t.clientX, t.clientY, e.target as Element, true)
    }
    const tm = (e: TouchEvent) => {
      if (e.touches.length !== 1) return finish(true)
      const t = e.touches[0]
      step(t.clientX, t.clientY, e)
    }
    const te = () => {
      lastTouch = performance.now()
      finish(false)
    }
    const tc = () => finish(true)
    const md = (e: MouseEvent) => {
      if (e.button !== 0 || performance.now() - lastTouch < 800) return
      const p = { x0: e.clientX, y0: e.clientY, target: e.target as Element, touch: false }
      if (!hr.current.mouse?.(p)) return
      begin(e.clientX, e.clientY, p.target, false)
      if (!a) return
      const mm = (ev: MouseEvent) => step(ev.clientX, ev.clientY, ev)
      const mu = () => {
        window.removeEventListener('mousemove', mm)
        window.removeEventListener('mouseup', mu)
        finish(false)
      }
      window.addEventListener('mousemove', mm)
      window.addEventListener('mouseup', mu)
    }
    el.addEventListener('touchstart', ts, { passive: true })
    el.addEventListener('touchmove', tm, { passive: false })
    el.addEventListener('touchend', te)
    el.addEventListener('touchcancel', tc)
    el.addEventListener('mousedown', md)
    return () => {
      el.removeEventListener('touchstart', ts)
      el.removeEventListener('touchmove', tm)
      el.removeEventListener('touchend', te)
      el.removeEventListener('touchcancel', tc)
      el.removeEventListener('mousedown', md)
    }
  }, [el])
}

// 不接拖动的地方：输入框、正在选文字、标注画布（R-180）
export const noDrag = (target: Element) => !!target.closest('input, textarea, select, [contenteditable="true"], .touch-none, [data-no-drag]') || (() => {
  const sel = typeof getSelection === 'function' ? getSelection() : null
  return !!sel && !sel.isCollapsed && !!sel.anchorNode && target.contains(sel.anchorNode)
})()

// ---------- 抽屉里的上一件 / 下一件 ----------

// PagerHandle：抽屉（ui/overlay.tsx 的 Panel）把横向拖动交给里面的 Pager。
export type PagerHandle = { begin: () => void; move: (dx: number) => void; end: (vx: number) => void }

// Leaving：Pager 里不是这一件的页（邻件、刚离开的那一件）。撤销条不把它当作锚点，撤回挪到顶部浮动条（R-201）
export const Leaving = createContext(false)

// PagerBind：Panel 提供，里面的 Pager 登记自己
export const PagerBind = createContext<((h: PagerHandle | null) => void) | null>(null)

type Leave = { k: string; side: number }

// Pager：抽屉内容按「上一件 / 这一件 / 下一件」排成一条带子（看图胶片带的同一套 useStrip）。
// - 三页都是真实内容：打开这一件时上一件、下一件就已经渲染好（数据也随之取好），拖出来看到的就是它们本身，不是骨架；
//   邻件不可交互（inert），也不登记撤销锚点。页按 key 挂在同一个父元素下，切换只是改它们的位置，不重新挂载。
// - 左右拖 / 妙控板双指横滑：带子跟手（位移直接写 transform，拖动中不触发 React 渲染）；松手按位移与速度决定切换还是弹回，
//   两端没有邻件时越拖越沉。决定切换时从当前位移、带当前速度用弹簧走到邻件，走完的那一刻才交给抽屉切换（onNav），
//   邻件变成这一件、带子位置在同一帧换参照归零，屏幕上不动。
// - 按钮、← →、盖印后自动翻到下一件：k 直接变了，带子从原位置换参照后弹过来；动画中途再变也接着当前速度走。
// - 动画中途再按住：停在手指下面接着拖。
// render(key)：画任意一件（这一件和邻件同一个函数）。dir：k 不是邻件时（跳着前进）从哪边来。
export type PagerPreview = { title: string; code?: string; tag?: string; meta?: string }

export function Pager({
  k,
  dir,
  prev,
  next,
  prevPreview,
  nextPreview,
  onNav,
  render,
}: {
  k: string
  dir: number
  prev?: string
  next?: string
  prevPreview?: PagerPreview
  nextPreview?: PagerPreview
  onNav: (d: 1 | -1) => boolean | void
  render: (key: string) => ReactNode
}) {
  const desktop = useDesktop()
  if (!desktop) {
    return (
      <MobilePager
        k={k}
        dir={dir}
        prev={prev}
        next={next}
        prevPreview={prevPreview}
        nextPreview={nextPreview}
        onNav={onNav}
        render={render}
      />
    )
  }
  return <DesktopPager k={k} dir={dir} prev={prev} next={next} onNav={onNav} render={render} />
}

// MobilePager：单页零膨胀（绝不挂载 inert 邻页），基于 touch-action: pan-y + 纯局部 Pointer Events 实现无阻塞左右轻滑切上一条/下一条，
// 拖动时在边缘展示目标条目的毛玻璃摘要胶囊（类型 / 编号 / 标题），松手前即可预见将要切换的内容。
function MobilePager({
  k,
  dir,
  prev,
  next,
  prevPreview,
  nextPreview,
  onNav,
  render,
}: {
  k: string
  dir: number
  prev?: string
  next?: string
  prevPreview?: PagerPreview
  nextPreview?: PagerPreview
  onNav: (d: 1 | -1) => boolean | void
  render: (key: string) => ReactNode
}) {
  const SLOP = GESTURE_PHYSICS.pagerSlop
  const THRESHOLD = GESTURE_PHYSICS.pagerThreshold
  const FLICK_MIN = GESTURE_PHYSICS.pagerFlickMinPx
  const FLICK_V = GESTURE_PHYSICS.pagerFlickVx
  const EDGE_OFF = GESTURE_PHYSICS.pagerEdgePreviewOffset

  const pageRef = useRef<HTMLDivElement>(null)
  const hintBoxRef = useRef<HTMLDivElement>(null)
  const pageAnimRef = useRef<MotionHandle | null>(null)
  const prevKeyRef = useRef(k)
  const navDirRef = useRef<'next' | 'prev' | null>(null)
  const resetTimerRef = useRef<number | null>(null)
  const [hint, setHint] = useState<{ side: 'left' | 'right'; armed: boolean } | null>(null)
  const dragRef = useRef<{
    id: number
    x0: number
    y0: number
    lockX: number
    startShift: number
    lastX: number
    lastT: number
    side: 'left' | 'right' | null
    pull: number
    pullV: number
    canPrev: boolean
    canNext: boolean
  } | null>(null)

  const clearResetTimer = () => {
    if (resetTimerRef.current !== null) {
      window.clearTimeout(resetTimerRef.current)
      resetTimerRef.current = null
    }
  }

  const applyHintFrame = (el: HTMLDivElement | null, side: 'left' | 'right', pull: number) => {
    if (!el) return
    const p = clamp(pull / THRESHOLD, 0, 1)
    const over = Math.max(0, pull - THRESHOLD)
    const edgeSign = side === 'left' ? -1 : 1
    // 0 -> THRESHOLD 从屏幕边缘外随手指连续滑入到位，越过阈值后带轻微橡皮筋超程
    const baseTx = edgeSign * EDGE_OFF * (1 - p)
    const overTx = -edgeSign * Math.min(12, rub(over, 24))
    const scale = 0.85 + 0.15 * p + Math.min(0.03, over / 700)
    const opacity = clamp((p - 0.03) / 0.75, 0, 1)
    el.style.transition = 'none'
    el.style.transform = `translate3d(${(baseTx + overTx).toFixed(2)}px, 0, 0) scale(${scale.toFixed(4)})`
    el.style.opacity = opacity.toFixed(3)
  }

  // 切页后用可中断 WAAPI 顺向推入（完成后立刻释放控制权，彻底避免 CSS animation 阻塞下一次手势 transform）
  useLayoutEffect(() => {
    if (prevKeyRef.current === k) return
    prevKeyRef.current = k
    const el = pageRef.current
    if (!el) return
    pageAnimRef.current?.stop()
    pageAnimRef.current = null
    const moveDir = navDirRef.current ?? (dir < 0 ? 'prev' : 'next')
    navDirRef.current = null
    const w = el.clientWidth || window.innerWidth || 390
    const fromX = moveDir === 'next' ? Math.round(w * 0.24) : -Math.round(w * 0.24)
    pageAnimRef.current = animateTransformEase(el, {
      fromTransform: `translate3d(${fromX}px, 0, 0)`,
      toTransform: 'translate3d(0, 0, 0)',
      fromOpacity: 0.52,
      toOpacity: 1,
      duration: MOTION_DURATION.swap,
      easing: MOTION_EASE.spatial,
      clearOnDone: true,
      onDone: () => {
        pageAnimRef.current = null
      },
    })
  }, [k, dir])

  // 胶囊挂载首帧在绘制前对齐到当前手势行程
  useLayoutEffect(() => {
    if (!hint) return
    const d = dragRef.current
    const pull = d && d.side === hint.side ? d.pull : 0
    applyHintFrame(hintBoxRef.current, hint.side, pull)
  }, [hint?.side]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => () => {
    clearResetTimer()
    pageAnimRef.current?.stop()
    pageAnimRef.current = null
  }, [])

  const inHorizontalScroller = (target: Element | null, boundary: Element | null) => {
    let cur = target
    while (cur && cur !== boundary) {
      if (cur instanceof HTMLElement && cur.scrollWidth > cur.clientWidth + 4) {
        const ox = getComputedStyle(cur).overflowX
        if (ox === 'auto' || ox === 'scroll') return true
      }
      cur = cur.parentElement
    }
    return false
  }

  const resetVisual = (springBack: boolean, releaseVx = 0) => {
    clearResetTimer()
    const el = pageRef.current
    const hEl = hintBoxRef.current
    const side = dragRef.current?.side ?? hint?.side ?? null
    dragRef.current = null

    if (springBack && el && !reducedMotion()) {
      const curPos = pageAnimRef.current ? pageAnimRef.current.stop() : readTranslate(el)
      pageAnimRef.current = animateSpringAxis(el, {
        axis: 'x',
        from: curPos.x,
        to: 0,
        velocityPxPerMs: releaseVx,
        clearOnDone: true,
        onDone: () => {
          pageAnimRef.current = null
        },
      })
      if (hEl && side) {
        const edgeSign = side === 'left' ? -1 : 1
        hEl.style.transition = `transform ${MOTION_DURATION.swap}ms ${MOTION_EASE.soft}, opacity 170ms ease`
        hEl.style.transform = `translate3d(${edgeSign * EDGE_OFF}px, 0, 0) scale(0.85)`
        hEl.style.opacity = '0'
      }
      setHint((cur) => (cur && cur.armed ? { ...cur, armed: false } : cur))
      resetTimerRef.current = window.setTimeout(() => {
        resetTimerRef.current = null
        if (!dragRef.current) setHint(null)
      }, MOTION_DURATION.swap + 20)
    } else {
      pageAnimRef.current?.stop()
      pageAnimRef.current = null
      clearTransformStyles(el, { opacity: true })
      setHint(null)
    }
  }

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if ((e.pointerType !== 'touch' && e.pointerType !== 'pen') || !e.isPrimary) return
    // 屏幕左缘留给主屏独立模式边缘返回与 Safari 系统返回
    if (e.clientX < GESTURE_PHYSICS.edgeWidth + 2) return
    const target = e.target instanceof Element ? e.target : null
    if (!target || noDrag(target) || target.closest('[data-no-edge-back]')) return
    if (inHorizontalScroller(target, e.currentTarget)) return
    if (!prev && !next) return
    clearResetTimer()
    const pos = pageAnimRef.current ? pageAnimRef.current.stop() : { x: 0, y: 0 }
    pageAnimRef.current = null
    if (hint) setHint(null)
    dragRef.current = {
      id: e.pointerId,
      x0: e.clientX,
      y0: e.clientY,
      lockX: e.clientX,
      startShift: pos.x,
      lastX: e.clientX,
      lastT: performance.now(),
      side: null,
      pull: 0,
      pullV: 0,
      canPrev: !!prev,
      canNext: !!next,
    }
  }

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId) return
    const dx = e.clientX - d.x0
    const dy = e.clientY - d.y0
    if (!d.side) {
      if (Math.hypot(dx, dy) < SLOP) return
      // 纵向滚动优先：立刻放弃，让浏览器 pan-y 合成线程满帧接管
      if (Math.abs(dy) * 1.35 > Math.abs(dx)) {
        if (Math.abs(d.startShift) > 0.5 && pageRef.current) {
          pageAnimRef.current = animateSpringAxis(pageRef.current, { axis: 'x', from: d.startShift, to: 0, clearOnDone: true })
        }
        dragRef.current = null
        return
      }
      // 单次手势锁定方向：松手前不再翻转到另一侧，反悔往回推只平滑收回到 0
      const side: 'left' | 'right' = dx > 0 ? 'left' : 'right'
      d.side = side
      d.lockX = e.clientX
      d.lastX = e.clientX
      d.lastT = performance.now()
      try {
        e.currentTarget.setPointerCapture(e.pointerId)
      } catch {
        /* 合成事件或已释放时忽略 */
      }
      const hasTarget = side === 'left' ? d.canPrev : d.canNext
      if (hasTarget) setHint({ side, armed: false })
      return
    }

    const now = performance.now()
    const dt = Math.max(1, now - d.lastT)
    const stepX = e.clientX - d.lastX
    const rawV = (d.side === 'left' ? stepX : -stepX) / dt
    d.pullV = d.pullV * 0.4 + rawV * 0.6
    d.lastX = e.clientX
    d.lastT = now

    const pull = Math.max(0, d.side === 'left' ? e.clientX - d.lockX : d.lockX - e.clientX)
    d.pull = pull

    const hasTarget = d.side === 'left' ? d.canPrev : d.canNext
    const maxShift = hasTarget ? 52 : 14
    const pageSign = d.side === 'left' ? 1 : -1
    const damped = pageSign * Math.min(maxShift, rub(pull, maxShift * 1.6))
    if (pageRef.current) {
      pageRef.current.style.transition = 'none'
      pageRef.current.style.willChange = 'transform'
      pageRef.current.style.transform = `translate3d(${damped.toFixed(2)}px, 0, 0)`
    }

    if (hasTarget) {
      applyHintFrame(hintBoxRef.current, d.side, pull)
      const armed = pull >= THRESHOLD
      setHint((cur) => (cur && cur.side === d.side && cur.armed === armed ? cur : { side: d.side!, armed }))
    }
  }

  const onPointerUp = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId) return
    if (e.currentTarget.hasPointerCapture(e.pointerId)) {
      try {
        e.currentTarget.releasePointerCapture(e.pointerId)
      } catch {
        /* 忽略 */
      }
    }
    if (!d.side) {
      if (Math.abs(d.startShift) > 0.5 && pageRef.current) {
        pageAnimRef.current = animateSpringAxis(pageRef.current, { axis: 'x', from: d.startShift, to: 0, clearOnDone: true })
      }
      dragRef.current = null
      return
    }
    guardPostDragClick(window)
    const hasTarget = d.side === 'left' ? d.canPrev : d.canNext
    const liveV = performance.now() - d.lastT > 90 ? 0 : d.pullV
    const reversing = liveV < -0.25
    const commit = hasTarget && !reversing && (d.pull >= THRESHOLD || (d.pull >= FLICK_MIN && liveV >= FLICK_V))
    if (commit) {
      const goPrev = d.side === 'left'
      navDirRef.current = goPrev ? 'prev' : 'next'
      // 直接切页并清除提示，不先把当前页弹回 0 再播第二段入场动画（第 5.3 节）
      dragRef.current = null
      clearResetTimer()
      setHint(null)
      onNav(goPrev ? -1 : 1)
    } else {
      const pageSign = d.side === 'left' ? 1 : -1
      resetVisual(true, pageSign * liveV)
    }
  }

  const preview = hint ? (hint.side === 'left' ? prevPreview : nextPreview) : undefined

  return (
    <div
      className="relative flex min-h-0 flex-1 touch-pan-y flex-col overflow-hidden bg-surface"
      data-page={k}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={onPointerUp}
      onPointerCancel={() => resetVisual(true, 0)}
    >
      <div
        ref={pageRef}
        key={k}
        className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden"
      >
        <Crash>{k ? render(k) : null}</Crash>
      </div>
      {hint && (
        <div
          aria-hidden
          className={cx(
            'pointer-events-none absolute top-[40%] z-20 -translate-y-1/2',
            hint.side === 'left' ? 'left-3' : 'right-3',
          )}
        >
          <div
            ref={hintBoxRef}
            className="will-change-[transform,opacity]"
          >
            <div
              data-pager-preview={hint.side}
              data-armed={hint.armed ? '1' : '0'}
              className={cx(
                'flex items-center gap-2.5 border bg-surface/94 shadow-sh3 backdrop-blur-xl transition-[border-color,background-color] duration-150 dark:bg-surface-2/92',
                hint.side === 'right' && 'flex-row-reverse text-right',
                preview
                  ? hint.side === 'right'
                    ? 'max-w-[min(264px,calc(100vw-32px))] rounded-2xl py-2.5 pr-2.5 pl-3.5'
                    : 'max-w-[min(264px,calc(100vw-32px))] rounded-2xl py-2.5 pr-3.5 pl-2.5'
                  : 'size-10 justify-center rounded-full',
                hint.armed ? 'border-seal/50 dark:border-reply/60' : 'border-line-strong/75',
              )}
            >
              <span
                className={cx(
                  'flex size-8 shrink-0 items-center justify-center rounded-full transition-[background-color,color,transform] duration-150',
                  hint.armed ? 'scale-110 bg-seal text-seal-fg shadow-xs' : 'bg-sunken text-fg-2',
                )}
              >
                {hint.side === 'left' ? <ChevronLeft className="size-[18px]" /> : <ChevronRight className="size-[18px]" />}
              </span>
              {preview && (
                <div className="min-w-0 flex-1">
                  {(preview.tag || preview.code || preview.meta) && (
                    <div className={cx('flex items-center gap-1.5 text-[11px] leading-4', hint.side === 'right' && 'justify-end')}>
                      {preview.tag && <span className={cx('shrink-0 font-semibold transition-colors duration-150', hint.armed ? 'text-reply' : 'text-fg-2')}>{preview.tag}</span>}
                      {preview.code && <span className="shrink-0 font-mono text-fg-3">{preview.code}</span>}
                      {preview.meta && <span className="min-w-0 truncate text-fg-3">{preview.meta}</span>}
                    </div>
                  )}
                  <div className="line-clamp-2 text-[13px] leading-[1.35] font-medium text-fg">{preview.title}</div>
                </div>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

function DesktopPager({ k, dir, prev, next, onNav, render }: { k: string; dir: number; prev?: string; next?: string; onNav: (d: 1 | -1) => boolean | void; render: (key: string) => ReactNode }) {
  const bind = useContext(PagerBind)
  const [root, setRoot] = useState<HTMLDivElement | null>(null)
  const track = useRef<HTMLDivElement>(null)
  const [W, setW] = useState(0)
  const GAP = 16
  useLayoutEffect(() => {
    if (!root) return
    const measure = () => setW(root.clientWidth + GAP)
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(root)
    return () => ro.disconnect()
  }, [root])
  const [st, setSt] = useState<{ k: string; leave: Leave | null }>({ k, leave: null })
  const lastNb = useRef({ prev, next })
  const pendingShift = useRef(0)
  const nb = useRef({ prev, next, leave: st.leave })
  nb.current = { prev, next, leave: st.leave }
  const navRef = useRef(onNav)
  navRef.current = onNav
  const strip = useStrip(W, {
    name: 'pager',
    el: () => track.current,
    limit: () => [nb.current.prev || nb.current.leave?.side === -1 ? -W : 0, nb.current.next || nb.current.leave?.side === 1 ? W : 0],
    land: (page, v) => {
      if (page === 0) return strip.snapTo(0, v)
      const d = page > 0 ? 1 : -1
      // 先走到邻件，走完才切换：切换前后屏幕上不动
      strip.snapTo(page, v, () => {
        glog({ k: 'nav', d })
        if (navRef.current(d) === false && !strip.dragging()) strip.snapTo(0)
      })
    },
    onRest: () => setSt((s) => (s.leave && Math.abs(strip.pos.get()) < 1 ? { ...s, leave: null } : s)),
  })
  // 带子位置直接写 transform（同步，不等下一帧）：换参照的那一帧页的新位置和带子的新位置一起生效
  useLayoutEffect(() => {
    const el = track.current
    if (!el) return
    const write = (v: number) => (el.style.transform = `translate3d(${-v}px,0,0)`)
    write(strip.pos.get())
    return strip.pos.on('change', write)
  }, [strip])
  // k 变了：在渲染时就算出新旧关系（新的这一件原来在哪边），布局生效前换参照
  if (st.k !== k) {
    const old = st.k
    const adj = k === lastNb.current.next ? 1 : k === lastNb.current.prev ? -1 : 0
    const d = adj || (dir < 0 ? -1 : 1)
    pendingShift.current = old && k ? d : 0
    setSt({ k, leave: old && k && !adj ? { k: old, side: -d } : null })
  }
  useLayoutEffect(() => {
    lastNb.current = { prev, next }
  })
  useLayoutEffect(() => {
    const d = pendingShift.current
    pendingShift.current = 0
    glog({ k: 'key', key: st.k, d })
    if (!d) {
      strip.stop()
      strip.pos.set(0)
      return
    }
    strip.shift(rebase(0, d, W), 0)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [st.k])
  useEffect(() => {
    bind?.({ begin: strip.begin, move: strip.move, end: (vx) => strip.end(-vx) })
    return () => bind?.(null)
  }, [bind, strip])
  // 妙控板：一段手势开头落在能横向滚动的代码块、表格上时，这一整段都交给它横滚；否则整段归带子
  useEffect(() => {
    if (!root) return
    let last = 0
    let owner: 'scroll' | 'strip' = 'strip'
    const onWheel = (e: WheelEvent) => {
      if (e.defaultPrevented || e.ctrlKey) return
      const { dx, dy } = wheelDelta(e)
      const now = performance.now()
      if (now - last > G.wheelIdle && !strip.dragging()) owner = Math.abs(dx) > Math.abs(dy) && scrollsX(e.target, dx, root) ? 'scroll' : 'strip'
      last = now
      if (owner === 'scroll') return
      if (strip.wheel(dx, dy, e.timeStamp)) e.preventDefault()
    }
    root.addEventListener('wheel', onWheel, { passive: false })
    return () => root.removeEventListener('wheel', onWheel)
  }, [root, strip])
  const slots: { key: string; off: number }[] = []
  if (prev) slots.push({ key: prev, off: -1 })
  if (k) slots.push({ key: k, off: 0 })
  if (next) slots.push({ key: next, off: 1 })
  const lv = st.leave
  if (lv && !slots.some((s) => s.key === lv.k || s.off === lv.side)) slots.push({ key: lv.k, off: lv.side })
  return (
    <div ref={setRoot} className="ks-pager relative flex min-h-0 flex-1 flex-col overflow-hidden">
      <div ref={track} className="absolute inset-0 will-change-transform">
        {slots.map((s) => (
          <div
            key={s.key}
            data-page={s.key}
            className="absolute inset-0 flex min-h-0 flex-col bg-surface"
            style={{ transform: `translate3d(${s.off * W}px,0,0)`, visibility: s.off && !W ? 'hidden' : undefined }}
            inert={s.off !== 0}
            aria-hidden={s.off !== 0 || undefined}
          >
            <Leaving value={s.off !== 0}>
              {/* 逐页兜底（R-712）：预先画好的上一件 / 下一件出错，不连累正在看的这一件 */}
              <Crash>{render(s.key)}</Crash>
            </Leaving>
          </div>
        ))}
      </div>
    </div>
  )
}

// ---------- 列表左滑 ----------

export type RowAction = { label: ReactNode; icon?: ReactNode; tone: 'primary' | 'plain'; run: () => void }

let openRow: { close: () => void; el: HTMLElement } | null = null
if (typeof document !== 'undefined')
  document.addEventListener(
    'touchstart',
    (e) => {
      // 点到别处：收起开着的那一行
      if (openRow && !openRow.el.contains(e.target as Node)) openRow.close()
    },
    { passive: true, capture: true },
  )

const ACT_W = 84

// SwipeRow：列表条目左滑露出快捷操作（D-491：「通过 / 退回」，再点一下才执行）。
// - 移动端采用纯 touch-action: pan-y + 局部 Pointer Events（零非被动 touchmove），纵向滚屏永远由浏览器合成线程满帧接管，
//   明确左滑时才跟手露出操作条并带弹簧回弹；
// - 桌面 / 平板保留原 DesktopSwipeRow。
export function SwipeRow({ actions, disabled, children, className, flat }: { actions: RowAction[]; disabled?: boolean; children: ReactNode; className?: string; flat?: boolean }) {
  const desktop = useDesktop()
  if (!desktop) {
    if (disabled || !actions.length) return <div className={cx('relative', className)}>{children}</div>
    return (
      <MobileSwipeRow actions={actions} disabled={disabled} className={className} flat={flat}>
        {children}
      </MobileSwipeRow>
    )
  }
  return <DesktopSwipeRow actions={actions} disabled={disabled} className={className} flat={flat}>{children}</DesktopSwipeRow>
}

function MobileSwipeRow({ actions, disabled, children, className, flat }: { actions: RowAction[]; disabled?: boolean; children: ReactNode; className?: string; flat?: boolean }) {
  const wrapRef = useRef<HTMLDivElement>(null)
  const fgRef = useRef<HTMLDivElement>(null)
  const actRef = useRef<HTMLDivElement>(null)
  const actInnerRef = useRef<HTMLDivElement>(null)
  const animRef = useRef<MotionHandle | null>(null)
  const curX = useRef(0)
  const [opened, setOpened] = useState(false)
  const [clip, setClip] = useState(false)
  const dragRef = useRef<{ id: number; x0: number; y0: number; from: number; lastX: number; lastT: number; vx: number; locked: boolean } | null>(null)
  const full = ACT_W * actions.length

  const syncVisual = (px: number) => {
    curX.current = px
    const fg = fgRef.current
    const act = actRef.current
    const inner = actInnerRef.current
    if (fg) {
      fg.style.transform = Math.abs(px) < 0.25 ? '' : `translate3d(${px.toFixed(2)}px, 0, 0)`
    }
    const openW = Math.max(0, -px)
    if (act) {
      act.style.width = `${openW.toFixed(2)}px`
    }
    // 快捷按钮跟随卡片平滑渐显与微放，避免窄缝挤压或突兀露出（第 5.4 节）
    if (inner) {
      const p = clamp(openW / Math.max(1, full), 0, 1)
      const op = clamp((p - 0.1) / 0.62, 0, 1)
      const sc = 0.88 + 0.12 * p
      inner.style.opacity = op.toFixed(3)
      inner.style.transform = `scale(${sc.toFixed(4)})`
    }
  }

  const settle = (target: number, releaseVx = 0) => {
    const fg = fgRef.current
    const isOpen = target !== 0
    setOpened(isOpen)
    if (isOpen) setClip(true)
    const fromX = animRef.current ? animRef.current.stop().x : curX.current
    animRef.current = null
    if (fg) {
      animRef.current = animateSpringAxis(fg, {
        axis: 'x',
        from: fromX,
        to: target,
        velocityPxPerMs: releaseVx,
        clearOnDone: target === 0,
        onFrame: (pos) => syncVisual(pos),
        onDone: () => {
          animRef.current = null
          syncVisual(target)
          if (!isOpen && !dragRef.current) setClip(false)
        },
      })
    } else {
      syncVisual(target)
      if (!isOpen) setClip(false)
    }
    const el = wrapRef.current
    if (isOpen && el) {
      if (openRow && openRow.el !== el) openRow.close()
      openRow = { el, close: () => settle(0) }
    } else if (openRow?.el === el) {
      openRow = null
    }
  }

  const settleRef = useRef(settle)
  settleRef.current = settle

  useEffect(() => {
    if (disabled && curX.current !== 0) settleRef.current(0)
  }, [disabled])

  useEffect(() => {
    const el = wrapRef.current
    return () => {
      animRef.current?.stop()
      animRef.current = null
      if (openRow?.el === el) openRow = null
    }
  }, [])

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if (disabled || (e.pointerType !== 'touch' && e.pointerType !== 'pen') || !e.isPrimary) return
    if (e.clientX < GESTURE_PHYSICS.edgeWidth) return
    const target = e.target instanceof Element ? e.target : null
    if (target?.closest('[data-row-act], [data-ask-actions]')) return
    // 若正在回弹或展开途中再次按下，立刻中断并从当前视觉位置接手
    const pos = animRef.current ? animRef.current.stop() : { x: curX.current, y: 0 }
    animRef.current = null
    curX.current = pos.x
    dragRef.current = {
      id: e.pointerId,
      x0: e.clientX,
      y0: e.clientY,
      from: pos.x,
      lastX: e.clientX,
      lastT: performance.now(),
      vx: 0,
      locked: false,
    }
  }

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId) return
    const dx = e.clientX - d.x0
    const dy = e.clientY - d.y0
    if (!d.locked) {
      if (Math.hypot(dx, dy) < GESTURE_PHYSICS.rowSlop) return
      // 纵向优先或闭合态右滑：立刻交还浏览器原生滚屏
      if (Math.abs(dy) > Math.abs(dx) * 0.7 || (Math.abs(d.from) < 1 && dx > 0)) {
        if (Math.abs(d.from) >= 1) settle(opened ? -full : 0, 0)
        dragRef.current = null
        return
      }
      d.locked = true
      d.x0 = e.clientX
      setClip(true)
      if (fgRef.current) {
        fgRef.current.style.willChange = 'transform'
        if (!fgRef.current.hasPointerCapture(e.pointerId)) {
          try {
            fgRef.current.setPointerCapture(e.pointerId)
          } catch {
            // 忽略捕获失败
          }
        }
      }
    }
    const now = performance.now()
    const dt = Math.max(1, now - d.lastT)
    const stepV = (e.clientX - d.lastX) / dt
    d.vx = d.vx * 0.4 + stepV * 0.6
    d.lastX = e.clientX
    d.lastT = now
    let next = d.from + (e.clientX - d.x0)
    if (next > 0) next = rub(next, 90)
    if (next < -full) next = -full - rub(-full - next, 90)
    syncVisual(next)
  }

  const onPointerEnd = (e: ReactPointerEvent<HTMLDivElement>, cancelled: boolean) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId) return
    if (fgRef.current?.hasPointerCapture(e.pointerId)) {
      try {
        fgRef.current.releasePointerCapture(e.pointerId)
      } catch {
        // 忽略释放失败
      }
    }
    dragRef.current = null
    if (!d.locked) {
      if (Math.abs(curX.current) >= 1 && !opened) settle(0, 0)
      return
    }
    if (fgRef.current) fgRef.current.style.willChange = ''
    if (cancelled) {
      settle(d.from < -full / 2 ? -full : 0, 0)
      return
    }
    guardPostDragClick(fgRef.current ?? window)
    const liveVx = performance.now() - d.lastT > 90 ? 0 : d.vx
    if (liveVx > GESTURE_PHYSICS.rowFlickVx) settle(0, liveVx)
    else if (liveVx < -GESTURE_PHYSICS.rowFlickVx || curX.current < -Math.min(56, full * GESTURE_PHYSICS.rowOpenRatio)) settle(-full, liveVx)
    else settle(0, liveVx)
  }

  return (
    <div ref={wrapRef} data-swipe-row="" className={cx('relative touch-pan-y select-none', !flat && 'rounded-[14px]', clip && 'overflow-hidden', className)}>
      <div ref={actRef} className="absolute inset-y-0 right-0 flex w-0 overflow-hidden" aria-hidden={!opened}>
        <div ref={actInnerRef} className="flex h-full w-full origin-right" style={{ minWidth: full }}>
          {actions.map((a, i) => (
            <button
              key={i}
              type="button"
              data-row-act=""
              tabIndex={opened ? 0 : -1}
              onClick={(e) => {
                e.stopPropagation()
                settle(0)
                a.run()
              }}
              className={cx(
                'flex h-full flex-1 flex-col items-center justify-center gap-1 text-[13px] font-medium whitespace-nowrap [&_svg]:size-[18px]',
                a.tone === 'primary' ? 'bg-seal text-seal-fg' : 'bg-sunken text-fg-2',
              )}
            >
              {a.icon}
              {a.label}
            </button>
          ))}
        </div>
      </div>
      <div
        ref={fgRef}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={(e) => onPointerEnd(e, false)}
        onPointerCancel={(e) => onPointerEnd(e, true)}
        onClickCapture={(e) => {
          if (Math.abs(curX.current) >= 1) {
            e.preventDefault()
            e.stopPropagation()
            settle(0)
          }
        }}
        className="relative rounded-[inherit]"
      >
        {children}
      </div>
    </div>
  )
}

function DesktopSwipeRow({ actions, disabled, children, className, flat }: { actions: RowAction[]; disabled?: boolean; children: ReactNode; className?: string; flat?: boolean }) {
  const [el, setEl] = useState<HTMLDivElement | null>(null)
  const x = useMotionValue(0)
  const reveal = useTransform(x, (v) => Math.max(0, -v))
  const anim = useRef<AnimationPlaybackControls | null>(null)
  const [opened, setOpened] = useState(false)
  // 只在拖开时裁剪（收着时不裁掉卡片的阴影和选中描边）
  const [clip, setClip] = useState(false)
  useMotionValueEvent(x, 'change', (v) => setClip(Math.abs(v) > 0.5))
  const full = ACT_W * actions.length
  const to = (target: number, v = 0) => {
    anim.current?.stop()
    anim.current = springTo(x, target, v)
    const open = target !== 0
    setOpened(open)
    if (open && el) {
      if (openRow && openRow.el !== el) openRow.close()
      openRow = { el, close: () => to(0) }
    } else if (openRow?.el === el) openRow = null
  }
  const self = useRef(to)
  self.current = to
  useEffect(() => {
    if (disabled && x.get() !== 0) self.current(0)
  }, [disabled, x])
  useEffect(() => () => void (openRow?.el === el && (openRow = null)), [el])
  useDrag<{ from: number; edge: boolean }>(disabled || !actions.length ? null : el, {
    start: (p) => {
      if (!p.touch || p.target.closest('[data-row-act]')) return null
      anim.current?.stop()
      return { from: x.get(), edge: p.x0 < G.edge }
    },
    // 只接横向；收着的时候往右滑不接，左缘起手留给浏览器返回
    lock: (s, axis, dx) => axis === 'x' && !s.edge && !(s.from === 0 && dx > 0),
    early: (s, dx, dy) => !s.edge && Math.abs(dx) >= 3 && Math.abs(dx) > Math.abs(dy) * G.ratio && !(s.from === 0 && dx > 0),
    move: (s, dx) => {
      let v = s.from + dx
      if (v > 0) v = rub(v, 120)
      if (v < -full) v = -full - rub(-full - v, 120)
      x.set(v)
    },
    end: (_s, v) => {
      const cur = x.get()
      if (v.x > G.fling) to(0, v.x)
      else if (v.x < -G.fling || cur < -G.rowOpen) to(-full, v.x)
      else to(0, v.x)
    },
  })
  return (
    <div ref={setEl} className={cx('relative touch-pan-y', !flat && 'rounded-[14px]', clip && 'overflow-hidden', className)}>
      <motion.div className="absolute inset-y-0 right-0 flex overflow-hidden" style={{ width: reveal }} aria-hidden={!opened}>
        {actions.map((a, i) => (
          <button
            key={i}
            type="button"
            data-row-act=""
            tabIndex={opened ? 0 : -1}
            onClick={(e) => {
              e.stopPropagation()
              to(0)
              a.run()
            }}
            className={cx(
              'flex h-full flex-1 flex-col items-center justify-center gap-1 text-[13px] font-medium whitespace-nowrap [&_svg]:size-[18px]',
              a.tone === 'primary' ? 'bg-seal text-seal-fg' : 'bg-sunken text-fg-2',
            )}
          >
            {a.icon}
            {a.label}
          </button>
        ))}
      </motion.div>
      <motion.div
        style={{ x }}
        className="relative rounded-[inherit]"
        onClickCapture={(e) => {
          // 开着的时候点条目本身：先收起，不打开
          if (x.get() === 0) return
          e.preventDefault()
          e.stopPropagation()
          to(0)
        }}
      >
        {children}
      </motion.div>
    </div>
  )
}
