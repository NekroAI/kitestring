import { useEffect, useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from 'react'
import { Link, useLocation } from 'react-router'
import { MoreHorizontal } from 'lucide-react'
import { t } from '../../i18n'
import { cx } from '../../lib/util'
import { tabOf } from '../../lib/tabStack'
import { scopeKey } from '../../lib/scope'
import { useScope } from '../../app/scope'
import { navCount, scopedNav, type Counts } from '../../app/shellNav'
import { useSwitchTab } from '../../app/tabHistory'
import { useMentionDot } from '../../app/discuss/side'
import { recallTabRoute } from '../scroll/store'
import { flushActiveScrollAnchor } from '../scroll/useScrollAnchor'
import { useViewportState } from '../viewport/manager'
import { animateSpringAxis, GESTURE_PHYSICS, guardPostDragClick, readTranslate, type MotionHandle } from '../motion'

function TabCount({ n }: { n: number }) {
  if (!n) return null
  return (
    <span className="flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-seal px-1 text-[11px] leading-none font-semibold text-seal-fg tabular">
      {n > 99 ? '99+' : n}
    </span>
  )
}

// 移动端悬浮毛玻璃胶囊底栏（Mobile V2 第二阶段，第 5.1 节）：
// - 挂载在 MobileShell 内部（position: absolute），带独立合成层提示，避免长列表滚动掉帧；
// - 选中滑块使用统一可中断 WAAPI 弹簧（animateSpringAxis）：点击立刻响应滑块、内容随后衔接；
//   滑块运动途中按住可从当前真实视觉位置直接抓住拖动；松手继承手指实际速度自然吸附；
// - 拖动后仅精准拦截同一次指针序列的合成 click（guardPostDragClick），绝不吞掉下一次独立轻点；
// - 软键盘显著遮挡时收起底栏，不与输入区叠高。
export function MobileTabBar({
  counts,
  commsSearch,
  onReselectCurrent,
}: {
  counts: Counts
  commsSearch: string
  onReselectCurrent?: () => void
}) {
  const sc = useScope()
  const loc = useLocation()
  const switchTab = useSwitchTab()
  const vp = useViewportState()
  const mention = useMentionDot()

  const barRef = useRef<HTMLDivElement>(null)
  const knobRef = useRef<HTMLSpanElement>(null)
  const knobAnimRef = useRef<MotionHandle | null>(null)
  const knobReadyRef = useRef(false)
  const knobPxRef = useRef(0)
  const knobTargetRef = useRef(-1)
  const lastBarWidthRef = useRef(0)
  const [over, setOver] = useState<number | null>(null)
  const [optimistic, setOptimistic] = useState<number | null>(null)
  const dragRef = useRef<{
    id: number
    x0: number
    y0: number
    barLeft: number
    barWidth: number
    cellW: number
    grabOffset: number
    dragging: boolean
    curPx: number
    lastX: number
    lastT: number
    vx: number
    lastIdx: number
    wasMoving: boolean
  } | null>(null)

  const all = scopedNav(sc)
  const main = all.filter((n) => n.mobile)
  const rest = all.filter((n) => !n.mobile)
  const moreTip = rest
    .map((n) => navCount(n.page, counts).tip)
    .filter(Boolean)
    .join(t.common.sep)

  const curTab = tabOf(loc.pathname)
  const sk = scopeKey(sc.scope)

  const cells = [
    ...main.map((n) => {
      const k = navCount(n.page, counts)
      const rootTo = n.page === 'comms' ? sc.to('comms', commsSearch) : sc.to(n.page)
      return {
        key: n.page,
        tabId: n.page,
        rootTo,
        label: n.label,
        icon: n.icon,
        active: sc.section === n.page,
        n: k.tone === 'seal' ? k.n : 0,
        dot: k.tone === 'wait' && k.n > 0,
        tip: k.tip,
      }
    }),
    {
      key: 'more',
      tabId: 'more',
      rootTo: sc.to('more'),
      label: t.nav.more,
      icon: MoreHorizontal,
      active: sc.section === 'more' || sc.section === 'discuss' || sc.section === null || rest.some((n) => n.page === sc.section),
      n: 0,
      dot: !!moreTip || mention,
      tip: [mention ? t.discuss.mentionTip : '', moreTip].filter(Boolean).join(t.common.sep) || undefined,
    },
  ]

  const activeIdx = cells.findIndex((c) => c.active)
  const shown = optimistic !== null && optimistic !== activeIdx ? optimistic : activeIdx
  const shownRef = useRef(shown)
  shownRef.current = shown
  const lit = over ?? shown
  const hiddenForKeyboard = vp.occluded && vp.editing

  const cellWidth = () => {
    const bar = barRef.current
    if (!bar) return 0
    return Math.max(1, bar.clientWidth - 8) / cells.length
  }

  const placeKnobImmediate = (idx: number) => {
    const knob = knobRef.current
    if (!knob || idx < 0) return
    const w = cellWidth()
    const px = idx * w
    knobPxRef.current = px
    knob.style.transform = `translate3d(${px.toFixed(2)}px, 0, 0)`
  }

  const springKnobTo = (idx: number, velocityPxPerMs = 0) => {
    const knob = knobRef.current
    if (!knob || idx < 0) return
    const cur = knobAnimRef.current ? knobAnimRef.current.stop() : readTranslate(knob)
    knobAnimRef.current = null
    const toPx = idx * cellWidth()
    knobAnimRef.current = animateSpringAxis(knob, {
      axis: 'x',
      from: cur.x,
      to: toPx,
      velocityPxPerMs,
      clearOnDone: false,
      onFrame: (p) => {
        knobPxRef.current = p
      },
      onDone: () => {
        knobAnimRef.current = null
        knobPxRef.current = toPx
      },
    })
  }

  // 路由切换完成后清除乐观索引
  useLayoutEffect(() => {
    setOptimistic(null)
  }, [activeIdx, loc.pathname])

  // 滑块跟随目标索引（首次渲染直接落位；点击/拖动松手与外部路由变化共享同一根弹簧，绝不重复覆盖速度或提前取消）
  useLayoutEffect(() => {
    if (hiddenForKeyboard || shown < 0 || dragRef.current?.dragging) return
    if (!knobReadyRef.current) {
      knobReadyRef.current = true
      knobTargetRef.current = shown
      lastBarWidthRef.current = barRef.current?.clientWidth ?? 0
      placeKnobImmediate(shown)
      return
    }
    if (knobTargetRef.current === shown) return
    knobTargetRef.current = shown
    springKnobTo(shown, 0)
  }, [shown, hiddenForKeyboard]) // eslint-disable-line react-hooks/exhaustive-deps

  // 仅在实际宽度变化（横竖屏旋转、窗口缩放）时重新对齐滑块像素位置，绝不在切换 tab 时重建观察器或取消正在运行的弹簧
  useEffect(() => {
    if (hiddenForKeyboard) return
    const bar = barRef.current
    if (!bar || typeof ResizeObserver === 'undefined') return
    lastBarWidthRef.current = bar.clientWidth
    const ro = new ResizeObserver(() => {
      const w = bar.clientWidth
      if (w <= 0 || Math.abs(w - lastBarWidthRef.current) <= 0.5) return
      lastBarWidthRef.current = w
      const curShown = shownRef.current
      if (dragRef.current?.dragging || curShown < 0) return
      knobAnimRef.current?.stop()
      knobAnimRef.current = null
      knobTargetRef.current = curShown
      placeKnobImmediate(curShown)
    })
    ro.observe(bar)
    return () => {
      ro.disconnect()
      knobAnimRef.current?.stop()
      knobAnimRef.current = null
    }
  }, [hiddenForKeyboard])

  if (hiddenForKeyboard) {
    knobReadyRef.current = false
    knobTargetRef.current = -1
    return null
  }

  const resolveTarget = (cell: (typeof cells)[number]) => {
    if (cell.tabId === curTab) return cell.rootTo
    const saved = recallTabRoute(sk, cell.tabId)
    if (saved) return saved
    return cell.rootTo
  }

  const pickCell = (idx: number, releaseVx = 0) => {
    const cell = cells[idx]
    if (!cell) return
    setOptimistic(idx)
    knobTargetRef.current = idx
    springKnobTo(idx, releaseVx)
    if (cell.active) {
      const isAtRoot = loc.pathname === new URL(cell.rootTo, window.location.origin).pathname && !loc.search
      if (isAtRoot) onReselectCurrent?.()
      else {
        flushActiveScrollAnchor()
        switchTab(cell.rootTo)
      }
    } else {
      flushActiveScrollAnchor()
      switchTab(resolveTarget(cell))
    }
  }

  const onPointerDown = (e: ReactPointerEvent<HTMLDivElement>) => {
    if ((e.pointerType !== 'touch' && e.pointerType !== 'pen') || !e.isPrimary) return
    const bar = barRef.current
    const knob = knobRef.current
    if (!bar || !knob) return
    const rect = bar.getBoundingClientRect()
    const innerW = Math.max(1, rect.width - 8)
    const cw = innerW / cells.length
    // 按住正在运动的滑块时，立刻中断并从当前真实视觉坐标接手
    const wasMoving = !!knobAnimRef.current?.active
    const visual = knobAnimRef.current ? knobAnimRef.current.stop() : readTranslate(knob)
    knobAnimRef.current = null
    if (wasMoving) knobTargetRef.current = -1
    const startPx = wasMoving ? visual.x : Math.max(0, shown) * cw
    knobPxRef.current = startPx
    const pointerInBar = e.clientX - (rect.left + 4)
    // 如果按在滑块本身上保留指尖相对偏心距，否则中心平滑贴向手指
    const insideKnob = pointerInBar >= startPx && pointerInBar <= startPx + cw
    const grabOffset = insideKnob ? pointerInBar - startPx : cw / 2

    dragRef.current = {
      id: e.pointerId,
      x0: e.clientX,
      y0: e.clientY,
      barLeft: rect.left + 4,
      barWidth: innerW,
      cellW: cw,
      grabOffset,
      dragging: false,
      curPx: startPx,
      lastX: e.clientX,
      lastT: performance.now(),
      vx: 0,
      lastIdx: Math.max(0, activeIdx),
      wasMoving,
    }
  }

  const onPointerMove = (e: ReactPointerEvent<HTMLDivElement>) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId) return
    const dx = e.clientX - d.x0
    const dy = e.clientY - d.y0
    if (!d.dragging) {
      if (Math.hypot(dx, dy) < GESTURE_PHYSICS.tabDragSlop) return
      if (Math.abs(dy) > Math.abs(dx) * 1.2) {
        const resume = d.wasMoving
        dragRef.current = null
        if (resume && shownRef.current >= 0) {
          knobTargetRef.current = shownRef.current
          springKnobTo(shownRef.current, 0)
        }
        return
      }
      d.dragging = true
      if (barRef.current && !barRef.current.hasPointerCapture(e.pointerId)) {
        try {
          barRef.current.setPointerCapture(e.pointerId)
        } catch {
          /* 忽略捕获失败 */
        }
      }
      if (knobRef.current) knobRef.current.style.willChange = 'transform'
    }

    const now = performance.now()
    const dt = Math.max(1, now - d.lastT)
    const stepV = (e.clientX - d.lastX) / dt
    d.vx = d.vx * 0.4 + stepV * 0.6
    d.lastX = e.clientX
    d.lastT = now

    const rawPos = e.clientX - d.barLeft - d.grabOffset
    const maxPos = d.barWidth - d.cellW
    let px = rawPos
    if (px < 0) px = px * GESTURE_PHYSICS.tabRubFactor
    else if (px > maxPos) px = maxPos + (px - maxPos) * GESTURE_PHYSICS.tabRubFactor
    d.curPx = px
    knobPxRef.current = px

    if (knobRef.current) {
      knobRef.current.style.transform = `translate3d(${px.toFixed(2)}px, 0, 0) scale(1.03)`
    }
    const centerInBar = px + d.cellW / 2
    const idx = Math.max(0, Math.min(cells.length - 1, Math.floor((centerInBar / d.barWidth) * cells.length)))
    if (idx !== d.lastIdx) {
      d.lastIdx = idx
      setOver(idx)
    }
  }

  const finishDrag = (e: ReactPointerEvent<HTMLDivElement>, commit: boolean) => {
    const d = dragRef.current
    if (!d || d.id !== e.pointerId) return
    if (barRef.current?.hasPointerCapture(e.pointerId)) {
      try {
        barRef.current.releasePointerCapture(e.pointerId)
      } catch {
        /* 忽略释放失败 */
      }
    }
    const wasDragging = d.dragging
    const wasMoving = d.wasMoving
    const idx = d.lastIdx
    const liveVx = performance.now() - d.lastT > 90 ? 0 : d.vx
    dragRef.current = null
    setOver(null)
    if (!wasDragging) {
      if (wasMoving && shownRef.current >= 0) {
        if (!commit) {
          knobTargetRef.current = shownRef.current
          springKnobTo(shownRef.current, 0)
        } else {
          // 轻点若落在 Link 上，随后的 onClick 会设置新目标并启动弹簧；若落在空白边缘则自动收回当前项，避免滑块停在中途
          requestAnimationFrame(() => {
            if (!dragRef.current && !knobAnimRef.current && knobTargetRef.current < 0 && shownRef.current >= 0) {
              knobTargetRef.current = shownRef.current
              springKnobTo(shownRef.current, 0)
            }
          })
        }
      }
      return
    }

    // 精准一次性拦截本次拖动尾随的合成 click，新一次独立轻点绝不受影响
    guardPostDragClick(barRef.current ?? window)
    if (commit) {
      pickCell(idx, liveVx)
    } else if (shown >= 0) {
      knobTargetRef.current = shown
      springKnobTo(shown, liveVx)
    }
  }

  return (
    <>
      {/* 底部暖纸柔和渐隐：列表文字滑入胶囊背后自然淡出，不硬切 */}
      <div
        aria-hidden
        className="pointer-events-none absolute inset-x-0 bottom-0 z-20"
        style={{
          height: 'calc(92px + var(--mv-safe-b))',
          background:
            'linear-gradient(to top, color-mix(in srgb, var(--bg) 90%, transparent) max(10px, var(--mv-safe-b)), color-mix(in srgb, var(--bg) 52%, transparent) calc(max(10px, var(--mv-safe-b)) + 40px), transparent)',
        }}
      />
      <nav
        aria-label={t.nav.scoped}
        data-mobile-tabbar=""
        className="glass pointer-events-auto absolute z-20 h-[58px] rounded-full shadow-sh3 select-none"
        style={{
          bottom: 'max(10px, var(--mv-safe-b))',
          left: 'calc(12px + var(--mv-safe-l))',
          right: 'calc(12px + var(--mv-safe-r))',
          contain: 'layout style',
        }}
      >
        <div
          ref={barRef}
          data-dragging={over !== null ? '' : undefined}
          onPointerDown={onPointerDown}
          onPointerMove={onPointerMove}
          onPointerUp={(e) => finishDrag(e, true)}
          onPointerCancel={(e) => finishDrag(e, false)}
          className="group/tabs relative mx-auto grid h-full max-w-md touch-none grid-cols-5 p-1"
        >
          {shown >= 0 && (
            <span
              ref={knobRef}
              data-tab-knob=""
              aria-hidden
              className="pointer-events-none absolute inset-y-1 left-1 w-[calc((100%-8px)/5)] rounded-full bg-reply-soft dark:bg-surface-3 dark:shadow-[var(--hl)]"
            />
          )}
          {cells.map((c, i) => {
            const target = resolveTarget(c)
            const isLit = i === lit
            return (
              <Link
                key={c.key}
                to={target}
                data-tab={i}
                draggable={false}
                onClick={(e) => {
                  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
                  e.preventDefault()
                  pickCell(i)
                }}
                aria-current={c.active ? 'page' : undefined}
                aria-label={c.tip ? `${c.label}${t.common.sep}${c.tip}` : c.label}
                className={cx(
                  'relative z-[1] flex min-h-[44px] flex-col items-center justify-center gap-0.5 rounded-full text-[11px] font-medium transition-[color,transform] duration-(--dur-1) active:scale-95 group-data-[dragging]/tabs:active:scale-100',
                  isLit ? 'text-seal dark:text-accent' : 'text-fg-3 dark:[&_svg]:text-fg-2',
                )}
              >
                <span key={i === shown ? 'on' : 'off'} className={cx('relative flex items-center justify-center', i === shown && over === null && 'tab-pop')}>
                  <c.icon className="size-[21px]" strokeWidth={isLit ? 2.05 : 1.8} />
                  {c.n > 0 && (
                    <span className="absolute -top-1.5 -right-2.5">
                      <TabCount n={c.n} />
                    </span>
                  )}
                  {c.n === 0 && c.dot && <span className="absolute -top-0.5 -right-1 size-2 rounded-full bg-wait ring-2 ring-surface" />}
                </span>
                <span className="leading-none">{c.label}</span>
              </Link>
            )
          })}
        </div>
      </nav>
    </>
  )
}
