import { useEffect, useLayoutEffect, useRef, useState, type FocusEvent, type PointerEvent } from 'react'
import { buildLinks, escapeAttr, type LinkGeom } from '../lib/spot'

// 事项连线（R-506，取代 R-215 的聚光淡出）：
// 悬停 / Tab 聚焦「待处理」卡片或会话泳道（含后台任务行）时，在卡片与对应会话泳道之间画一条 1px 低对比细线；
// 其余卡片与泳道保持原样不淡出，没有对应项时不画线、只保留元素本身的悬停反馈。
// 触屏点卡片开审批抽屉（或点泳道开会话抽屉）期间保持连线，关闭即消失。
// 防「离开后连线不消失」：
//  - pointerover 每次重算，落到非卡片 / 非泳道区域立刻清除；
//  - 工作台容器 pointerleave、鼠标离开窗口（relatedTarget 为空）、窗口失焦、页面隐藏均清除；
//  - 滚动时按指针位置用 elementFromPoint 复核悬停目标：另一栏滚动或目标仍在光标下时连线平滑跟随，目标滚走即更新或清除；
//  - Tab 聚焦只认 :focus-visible，鼠标点击留下的焦点不算。

export type SpotTarget = {
  session: string
  ask?: string // 悬停 / 聚焦 / 点开某张待处理卡片时只连该卡片；泳道则连该会话的全部待处理卡片
}

const sameSpot = (a: SpotTarget | null, b: SpotTarget | null) => a?.session === b?.session && a?.ask === b?.ask

const targetOf = (t: EventTarget | null): SpotTarget | null => {
  const el = t instanceof Element ? t.closest('[data-spot-key]') : null
  const session = el?.getAttribute('data-spot-key')
  if (!session) return null
  const ask = el?.getAttribute('data-ask') || undefined
  return { session, ask }
}

const sameLinks = (a: LinkGeom[], b: LinkGeom[]) =>
  a.length === b.length && a.every((x, i) => x.id === b[i].id && x.d === b[i].d)

export function useSpotlight(pinned: SpotTarget | null) {
  const [hover, setHover] = useState<SpotTarget | null>(null)
  const [focus, setFocus] = useState<SpotTarget | null>(null)
  const [touch, setTouch] = useState(false) // 最近一次按下的是不是手指
  const lastPtr = useRef<{ x: number; y: number } | null>(null)
  const clear = useRef(() => {})
  clear.current = () => {
    lastPtr.current = null
    setHover(null)
    setFocus(null)
  }
  useEffect(() => {
    const off = () => clear.current()
    const scrolled = () => {
      const p = lastPtr.current
      if (!p) return
      const next = targetOf(document.elementFromPoint(p.x, p.y))
      setHover((prev) => (sameSpot(prev, next) ? prev : next))
    }
    const out = (e: MouseEvent) => !e.relatedTarget && off() // 鼠标离开窗口
    const hidden = () => document.hidden && off()
    window.addEventListener('blur', off)
    document.addEventListener('visibilitychange', hidden)
    document.addEventListener('scroll', scrolled, { capture: true, passive: true })
    document.documentElement.addEventListener('mouseleave', off)
    document.addEventListener('mouseout', out)
    return () => {
      window.removeEventListener('blur', off)
      document.removeEventListener('visibilitychange', hidden)
      document.removeEventListener('scroll', scrolled, { capture: true })
      document.documentElement.removeEventListener('mouseleave', off)
      document.removeEventListener('mouseout', out)
    }
  }, [])
  const spot = touch ? pinned : hover ?? focus ?? pinned
  return {
    spot,
    handlers: {
      onPointerDownCapture: (e: PointerEvent) => setTouch(e.pointerType === 'touch'),
      onPointerOver: (e: PointerEvent) => {
        if (e.pointerType === 'touch') return
        lastPtr.current = { x: e.clientX, y: e.clientY }
        const next = targetOf(e.target)
        setHover((prev) => (sameSpot(prev, next) ? prev : next))
      },
      onPointerMove: (e: PointerEvent) => {
        if (e.pointerType === 'touch') return
        lastPtr.current = { x: e.clientX, y: e.clientY }
      },
      onPointerLeave: (e: PointerEvent) => {
        if (e.pointerType === 'touch') return
        lastPtr.current = null
        setHover(null)
      },
      onFocus: (e: FocusEvent) => {
        const el = e.target instanceof Element ? e.target : null
        const next = el?.matches(':focus-visible') ? targetOf(el) : null
        setFocus((prev) => (sameSpot(prev, next) ? prev : next))
      },
      onBlur: () => setFocus(null),
    },
  }
}

// SpotLinks：覆盖在桌面三栏 / 双栏网格上的 SVG 细线层（pointer-events-none），
// 实时跟随左右栏滚动、窗口与侧栏缩放、以及列表增删 / 子泳道高度变化。
export function SpotLinks({
  spot,
  root,
  askBox,
  laneBox,
}: {
  spot: SpotTarget | null
  root: HTMLElement | null
  askBox: HTMLElement | null
  laneBox: HTMLElement | null
}) {
  const [links, setLinks] = useState<LinkGeom[]>([])

  useLayoutEffect(() => {
    if (!spot || !root || !askBox || !laneBox) {
      setLinks((prev) => (prev.length ? [] : prev))
      return
    }
    const sk = escapeAttr(spot.session)
    const askSel = spot.ask ? `[data-ask="${escapeAttr(spot.ask)}"][data-spot-key="${sk}"]` : `[data-ask][data-spot-key="${sk}"]`
    const laneSel = `[data-lane][data-spot-key="${sk}"]`

    let raf = 0
    const observed = new Set<Element>()
    const ro = new ResizeObserver(() => schedule())

    const syncObserved = (els: Element[]) => {
      const next = new Set<Element>([root, askBox, laneBox, ...els])
      for (const el of observed) {
        if (!next.has(el)) {
          ro.unobserve(el)
          observed.delete(el)
        }
      }
      for (const el of next) {
        if (!observed.has(el)) {
          ro.observe(el)
          observed.add(el)
        }
      }
    }

    const measure = () => {
      raf = 0
      const laneEl = laneBox.querySelector<HTMLElement>(laneSel)
      const askEls = Array.from(askBox.querySelectorAll<HTMLElement>(askSel))
      if (!laneEl || !askEls.length) {
        syncObserved([])
        setLinks((prev) => (prev.length ? [] : prev))
        return
      }
      syncObserved([laneEl, ...askEls])
      const origin = root.getBoundingClientRect()
      const askClip = askBox.getBoundingClientRect()
      const laneClip = laneBox.getBoundingClientRect()
      const laneRect = laneEl.getBoundingClientRect()
      const next = buildLinks(
        askEls.map((el) => ({ id: el.getAttribute('data-ask') || '', rect: el.getBoundingClientRect() })),
        askClip,
        laneRect,
        laneClip,
        origin,
      )
      setLinks((prev) => (sameLinks(prev, next) ? prev : next))
    }

    const schedule = () => {
      if (!raf) raf = window.requestAnimationFrame(measure)
    }

    measure()
    const mo = new MutationObserver(schedule)
    mo.observe(askBox, { childList: true, subtree: true })
    mo.observe(laneBox, { childList: true, subtree: true })
    document.addEventListener('scroll', schedule, { capture: true, passive: true })
    window.addEventListener('resize', schedule, { passive: true })
    return () => {
      if (raf) window.cancelAnimationFrame(raf)
      ro.disconnect()
      mo.disconnect()
      document.removeEventListener('scroll', schedule, { capture: true })
      window.removeEventListener('resize', schedule)
    }
  }, [spot, root, askBox, laneBox])

  if (!spot || !links.length) return null
  return (
    <svg aria-hidden="true" data-spot-links="" className="pointer-events-none absolute inset-0 z-10 size-full overflow-hidden">
      {links.map((l) => (
        <g key={l.id}>
          <path d={l.d} data-spot-link={l.id} fill="none" stroke="var(--accent)" strokeWidth={1.15} strokeOpacity={0.46} strokeLinecap="round" />
          <circle cx={l.x1} cy={l.y1} r={2} fill="var(--accent)" fillOpacity={0.52} />
          <circle cx={l.x2} cy={l.y2} r={2} fill="var(--accent)" fillOpacity={0.52} />
        </g>
      ))}
    </svg>
  )
}
