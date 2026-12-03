import { useEffect, useLayoutEffect, useRef, useState, type MouseEvent, type PointerEvent } from 'react'
import { intent, nearest, outside, shrink, slide } from '../lib/tabDrag'

// useTabDrag：手机底部导航胶囊的按住拖动（R-531，纯逻辑见 lib/tabDrag.ts）。
// - 轻点：滑块立刻移到点的那一格（不等新页面画完），随后 Link 照常切页；
// - 按住横拖：滑块跟着手指（直接写 transform，不经过 React），经过的格子亮起，安卓上轻震一下；松手吸附到最近一格并切页；
// - 竖着滑、手指离开胶囊太远：放弃，滑块回到原处；拖过之后紧跟的 click 吞掉，不会再切一次。
// 滑块的位置由这里写（transform: translateX(n * 100%)），CSS 过渡负责弹簧；跟手时加 data-follow 关掉过渡。
export function useTabDrag({ count, at, onPick }: { count: number; at: number; onPick: (i: number) => void }) {
  const bar = useRef<HTMLDivElement>(null)
  const knob = useRef<HTMLSpanElement>(null)
  // steer：轻点 / 拖动选中、页面还没切过来的那一格；over：拖动中手指下的那一格
  const [steer, setSteer] = useState<number | null>(null)
  const [over, setOver] = useState<number | null>(null)
  type Press = { id: number; x0: number; y0: number; origin: number; cell: number; rect: DOMRect; dragging: boolean; cancelled: boolean; catchUp: number; target: number }
  const press = useRef<Press | null>(null)
  const suppress = useRef(0)
  const pick = useRef(onPick)
  pick.current = onPick
  const shown = steer ?? at

  const place = (i: number) => {
    const k = knob.current
    if (!k || i < 0) return
    k.style.transform = `translateX(${i * 100}%)`
    // 第一次摆好、画出来之后才开过渡，滑块不会从第一格滑进来
    if (k.dataset.ready === undefined) requestAnimationFrame(() => requestAnimationFrame(() => (k.dataset.ready = '')))
  }
  // 页面切过来了：以路由为准
  useEffect(() => setSteer(null), [at])
  useLayoutEffect(() => {
    if (!press.current?.dragging) place(shown)
  }, [shown])

  const cellOf = (t: EventTarget | null) => {
    const el = t instanceof Element ? t.closest<HTMLElement>('[data-tab]') : null
    return el && bar.current?.contains(el) ? Number(el.dataset.tab) : -1
  }
  const buzz = () => {
    try {
      navigator.vibrate?.(8)
    } catch {
      /* 不支持就算了（iOS Safari 没有振动接口） */
    }
  }
  const stopFollow = (e: PointerEvent) => {
    knob.current?.removeAttribute('data-follow')
    bar.current?.removeAttribute('data-dragging')
    if (bar.current?.hasPointerCapture(e.pointerId)) bar.current.releasePointerCapture(e.pointerId)
  }
  const cancel = (e: PointerEvent) => {
    const p = press.current
    if (!p) return
    if (p.dragging) stopFollow(e)
    p.cancelled = true
    p.dragging = false
    setOver(null)
    place(shown)
  }

  return {
    bar,
    knob,
    shown,
    over,
    handlers: {
      onPointerDown: (e: PointerEvent<HTMLElement>) => {
        if (!e.isPrimary || e.button !== 0 || !bar.current) return
        const i = cellOf(e.target)
        if (i < 0) return
        const rect = bar.current.getBoundingClientRect()
        const style = getComputedStyle(bar.current)
        const inner = rect.width - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)
        press.current = { id: e.pointerId, x0: e.clientX, y0: e.clientY, origin: i, cell: inner / count, rect, dragging: false, cancelled: false, catchUp: 0, target: i }
      },
      onPointerMove: (e: PointerEvent<HTMLElement>) => {
        const p = press.current
        if (!p || p.cancelled || p.id !== e.pointerId) return
        const dx = e.clientX - p.x0
        const dy = e.clientY - p.y0
        if (!p.dragging) {
          const w = intent(dx, dy)
          if (w === 'cancel') return cancel(e)
          if (w === 'wait') return
          p.dragging = true
          bar.current?.setPointerCapture(e.pointerId)
          bar.current?.setAttribute('data-dragging', '')
          const k = knob.current
          if (k) {
            // 从滑块此刻的位置捡起来（可能正滑到一半），差距随后几次移动收拢
            const m = new DOMMatrixReadOnly(getComputedStyle(k).transform)
            p.catchUp = m.m41 - p.origin * p.cell
            k.setAttribute('data-follow', '')
          }
        }
        if (outside(e.clientX, e.clientY, p.rect)) return cancel(e)
        p.catchUp = shrink(p.catchUp)
        const x = slide(p.origin, dx, p.cell, count, p.catchUp)
        if (knob.current) knob.current.style.transform = `translateX(${x}px)`
        const n = nearest(x, p.cell, count)
        if (n !== p.target) {
          p.target = n
          setOver(n)
          buzz()
        }
      },
      onPointerUp: (e: PointerEvent<HTMLElement>) => {
        const p = press.current
        if (!p || p.id !== e.pointerId) return
        press.current = null
        if (p.cancelled) {
          suppress.current = performance.now() + 600
          return
        }
        if (p.dragging) {
          stopFollow(e)
          suppress.current = performance.now() + 600
          setOver(null)
          place(p.target) // 过渡接着从手指放开的位置弹到格子上
          if (p.target !== at) {
            setSteer(p.target)
            pick.current(p.target)
          }
          return
        }
        // 轻点：滑块先过去，随后的 click 由 Link 切页
        if (p.origin !== at && cellOf(e.target) === p.origin) setSteer(p.origin)
      },
      onPointerCancel: (e: PointerEvent<HTMLElement>) => {
        if (press.current?.id !== e.pointerId) return
        cancel(e)
        press.current = null
      },
      onClickCapture: (e: MouseEvent<HTMLElement>) => {
        // 键盘回车（detail 为 0）从来不属于拖动
        if (e.detail === 0 || performance.now() >= suppress.current) return
        suppress.current = 0
        e.preventDefault()
        e.stopPropagation()
      },
      onDragStart: (e: MouseEvent<HTMLElement>) => e.preventDefault(),
    },
  }
}
