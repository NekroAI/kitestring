import { createContext, useCallback, useContext, useEffect, useRef, useState, useSyncExternalStore, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode } from 'react'
import { Crash, CrashClose } from './crash'
import { Dialog as RDialog, DropdownMenu } from 'radix-ui'
import { AnimatePresence, motion, useMotionValue, useTransform, type AnimationPlaybackControls, type MotionValue } from 'motion/react'
import { Check, ChevronDown, ChevronLeft, ChevronRight, X } from 'lucide-react'
import { cx, useDesktop } from '../lib/util'
import { asideFitsSideBySide, asideSideWidth, dragNextWidth, panelDragBounds, panelKindOf, panelWidthStorageKey, parseSavedWidth, resolvePanelWidth, type PanelKind } from '../lib/panelWidth'
import { t } from '../i18n'
import { Button, Input, Textarea } from './base'
import { DraftField, useDraft } from '../app/draft'
import { clamp, G, noDrag, PagerBind, rub, scrollerOf, scrollsX, spring, springTo, useDrag, type DragStart, type PagerHandle } from './gesture'
import { useMobileShell } from '../mobile/shell/MobileContext'
import { MobilePageHost } from '../mobile/components/MobilePageHost'
import { MobileSheet } from '../mobile/components/MobileSheet'

// FullSheet：手机上的全屏编辑 / 搜索页（Mobile V2）。
// 在 MobileShell 内直接挂载为页面栈上的完整页面，继承精确的 visualViewport 几何（顶栏与输入焦点稳定，不锁文档滚）。
export function FullSheet({ open, onClose, title, header, children }: { open: boolean; onClose: () => void; title: string; header: ReactNode; children: ReactNode }) {
  const mobileShell = useMobileShell()
  if (mobileShell.active) {
    return (
      <MobilePageHost open={open} onClose={onClose} title={title} edgeBack={false}>
        <div className="flex shrink-0 items-center gap-2 border-b border-line bg-surface px-3 py-2">{header}</div>
        <div data-mobile-panel-scroll="" className="min-h-0 flex-1 overflow-y-auto overscroll-y-contain pb-[var(--mv-safe-b)]">
          {children}
        </div>
      </MobilePageHost>
    )
  }
  return (
    <RDialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <AnimatePresence>
        {open && (
          <RDialog.Portal forceMount>
            <RDialog.Content forceMount asChild aria-describedby={undefined} data-ks-modal="" onOpenAutoFocus={(e) => e.preventDefault()}>
              <motion.div
                initial={{ opacity: 0, y: 16 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0, y: 16 }}
                transition={{ duration: 0.18, ease: [0.2, 0.8, 0.2, 1] }}
                data-kb="fill"
                className="fixed inset-x-0 top-0 z-50 flex h-[100dvh] flex-col bg-surface outline-none"
              >
                <RDialog.Title className="sr-only">{title}</RDialog.Title>
                <div className="flex shrink-0 items-center gap-2 border-b border-line px-3 pt-[max(0.5rem,var(--mv-safe-t))] pb-2">{header}</div>
                <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[var(--mv-safe-b)]">{children}</div>
              </motion.div>
            </RDialog.Content>
          </RDialog.Portal>
        )}
      </AnimatePresence>
    </RDialog.Root>
  )
}

// AsideStackedContext（R-196）：左边那张纸此刻是不是盖在面板上（放不下并排时 / 手机），纸顶据此写「‹ 返回 R-x」。
export const AsideStackedContext = createContext(false)

// ---------- 面板宽屏自适配与左边缘拖拽调宽（R-698）----------
const vpSubs = new Set<() => void>()
function notifyViewport() {
  vpSubs.forEach((f) => f())
}
function subViewport(cb: () => void) {
  vpSubs.add(cb)
  if (vpSubs.size === 1 && typeof window !== 'undefined') window.addEventListener('resize', notifyViewport)
  return () => {
    vpSubs.delete(cb)
    if (vpSubs.size === 0 && typeof window !== 'undefined') window.removeEventListener('resize', notifyViewport)
  }
}
export function useViewportWidth(): number {
  return useSyncExternalStore(
    subViewport,
    () => (typeof window === 'undefined' ? 1440 : window.innerWidth),
    () => 1440,
  )
}

const widthSubs = new Set<() => void>()
const widthMem = new Map<PanelKind, number | null>()
function subSavedWidth(cb: () => void) {
  widthSubs.add(cb)
  return () => widthSubs.delete(cb)
}
function readSavedWidth(kind: PanelKind): number | null {
  if (widthMem.has(kind)) return widthMem.get(kind) ?? null
  try {
    const v = parseSavedWidth(localStorage.getItem(panelWidthStorageKey(kind)))
    widthMem.set(kind, v)
    return v
  } catch {
    return null
  }
}
function writeSavedWidth(kind: PanelKind, v: number | null) {
  widthMem.set(kind, v)
  try {
    const k = panelWidthStorageKey(kind)
    if (v == null) localStorage.removeItem(k)
    else localStorage.setItem(k, String(v))
  } catch {
    // 隐私模式等情况下只保留在内存
  }
  widthSubs.forEach((f) => f())
}

// useResizableWidth：桌面端面板与分栏左边缘拖拽调宽（双击还原默认，按面板类型持久化到 localStorage）。
export function useResizableWidth(kind: PanelKind, containerWidth?: number) {
  const viewport = useViewportWidth()
  const saved = useSyncExternalStore(
    subSavedWidth,
    () => readSavedWidth(kind),
    () => null,
  )
  const [dragging, setDragging] = useState<number | null>(null)
  const bounds = panelDragBounds(kind, viewport, containerWidth)
  const width = dragging ?? resolvePanelWidth(kind, saved, viewport, containerWidth)
  const cleanupRef = useRef<(() => void) | null>(null)
  useEffect(() => () => cleanupRef.current?.(), [])

  const onPointerDown = useCallback(
    (e: ReactPointerEvent<HTMLDivElement>) => {
      if (e.button !== 0) return
      e.preventDefault()
      e.stopPropagation()
      cleanupRef.current?.()
      const startX = e.clientX
      const startW = width
      let cur = startW
      setDragging(startW)
      const prevCursor = document.body.style.cursor
      const prevSelect = document.body.style.userSelect
      document.body.style.cursor = 'col-resize'
      document.body.style.userSelect = 'none'
      const onMove = (ev: PointerEvent) => {
        cur = dragNextWidth(startW, startX, ev.clientX, bounds)
        setDragging(cur)
      }
      const finish = (commit: boolean) => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        window.removeEventListener('pointercancel', onCancel)
        document.body.style.cursor = prevCursor
        document.body.style.userSelect = prevSelect
        cleanupRef.current = null
        setDragging(null)
        if (commit && cur !== startW) writeSavedWidth(kind, cur)
      }
      const onUp = () => finish(true)
      const onCancel = () => finish(false)
      cleanupRef.current = () => finish(false)
      window.addEventListener('pointermove', onMove)
      window.addEventListener('pointerup', onUp)
      window.addEventListener('pointercancel', onCancel)
    },
    [bounds, kind, width],
  )

  const onDoubleClick = useCallback(() => {
    writeSavedWidth(kind, null)
  }, [kind])

  const onKeyDown = useCallback(
    (e: ReactKeyboardEvent<HTMLDivElement>) => {
      if (e.key === 'ArrowLeft') {
        e.preventDefault()
        writeSavedWidth(kind, Math.min(bounds.max, width + 24))
      } else if (e.key === 'ArrowRight') {
        e.preventDefault()
        writeSavedWidth(kind, Math.max(bounds.min, width - 24))
      } else if (e.key === 'Home' || e.key === 'Enter') {
        e.preventDefault()
        writeSavedWidth(kind, null)
      }
    },
    [bounds.max, bounds.min, kind, width],
  )

  return {
    width,
    resizing: dragging !== null,
    bounds,
    handleProps: { onPointerDown, onDoubleClick, onKeyDown },
  }
}

// ResizeHandle：贴在面板 / 分栏左边缘的无感拖拽调宽手柄；悬停显细亮线，双击还原默认宽度。
export function ResizeHandle({
  resizing,
  handleProps,
  className,
}: {
  resizing: boolean
  handleProps: ReturnType<typeof useResizableWidth>['handleProps']
  className?: string
}) {
  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={t.common.resizePanel}
      title={t.common.resizePanelTip}
      tabIndex={0}
      data-no-drag=""
      data-resize-handle=""
      data-resizing={resizing || undefined}
      {...handleProps}
      className={cx(
        'group/resize absolute inset-y-0 left-0 z-20 flex w-2.5 cursor-col-resize items-stretch justify-start touch-none select-none outline-none',
        className,
      )}
    >
      <span
        className={cx(
          'my-3 ml-0.5 w-[2px] rounded-full transition-colors duration-150',
          resizing ? 'bg-accent' : 'bg-transparent group-hover/resize:bg-accent/65 group-focus-visible/resize:bg-accent/65',
        )}
      />
    </div>
  )
}

// ---------- 抽屉手势（R-73）----------
// 一种弹簧、按下即打断（ui/gesture.tsx）：
// - 手机底部抽屉：按住顶部（把手、顶栏）或内容已滚到顶时往下拉，跟手；松手拖过 G.closeDist 或下甩够快就关，否则弹回。
// - iPad / 桌面右侧面板：按住顶栏向右拖关闭（触屏和鼠标都行）；没有上一件 / 下一件的面板，内容区横向右拖同样关闭。
// - 内容区左右拖：交给里面的 Pager 切换上一件 / 下一件。
// - 左边那张引用预览纸（R-196）：在纸上向右拖收起纸。
// - 屏幕左缘 G.edge 内起手的横滑不接，留给浏览器返回。

// XDrag：一次横向拖动交给谁。
type XDrag = { move: (dx: number) => void; end: (vx: number, cancel: boolean) => void }

// closeDrag：把 v 往右拖（往左越拖越沉），松手够远 / 够快就弹出去并 onGone，否则弹回。
function closeDrag(v: MotionValue<number>, onGone: (vx: number) => void, anim: { current: AnimationPlaybackControls | null }): XDrag {
  const from = v.get()
  return {
    move: (dx) => {
      const x = from + dx
      v.set(x < 0 ? -rub(-x, 120) : x)
    },
    end: (vx, cancel) => {
      anim.current?.stop()
      if (!cancel && ((v.get() > G.closeDist && vx > -200) || vx > G.closeV)) onGone(vx)
      else anim.current = springTo(v, 0, vx)
    },
  }
}

const grabH = 56 // 顶部这么高算「按住顶栏」

// usePanelDrag：Panel 的拖动分派（桌面右侧面板与手机底部抽屉共用）。
function usePanelDrag(
  el: HTMLElement | null,
  o: {
    sheet: boolean
    pager: { current: PagerHandle | null }
    aside: () => XDrag | null
    close: () => XDrag | null
    pull?: (s: DragStart) => { move: (dy: number) => void; end: (vy: number, cancel: boolean) => void } | null
    resume?: () => void
    // 手机全屏详情页（R-510）：主屏应用里没有浏览器的边缘返回手势，从左缘往右拖就是返回
    edgeBack?: () => XDrag | null
  },
) {
  type S = { p: DragStart; grab: boolean; inAside: boolean; scroller: HTMLElement | null; d0?: number; x?: XDrag | null; y?: ReturnType<NonNullable<typeof o.pull>> }
  useDrag<S>(el, {
    mouse: (p) => !o.sheet && !p.target.closest('button, a, input, textarea, select, [role="button"], [data-aside]') && p.y0 - el!.getBoundingClientRect().top < grabH,
    start: (p) => {
      if (noDrag(p.target)) return null
      const r = el!.getBoundingClientRect()
      const inAside = !!p.target.closest('[data-aside]')
      return { p, grab: p.y0 - r.top < grabH, inAside, scroller: scrollerOf(p.target, el) }
    },
    lock: (s, axis, dx, dy) => {
      if (axis === 'y') {
        if (!o.pull || dy < 0) return false
        if (!s.grab && s.scroller && s.scroller.scrollTop > 0) return false
        s.y = o.pull(s.p)
        s.d0 = dy
        return !!s.y
      }
      s.d0 = dx
      if (s.p.touch && s.p.x0 < G.edge) {
        s.x = dx > 0 && o.edgeBack ? o.edgeBack() : null
        return !!s.x
      }
      // 手指下能横向滚动的代码块、表格、流程图：照常横滚
      if (s.p.touch && scrollsX(s.p.target, -dx, el)) return false
      if (!s.p.touch) {
        s.x = o.close()
        return !!s.x
      }
      if (s.inAside) s.x = dx > 0 ? o.aside() : null
      else if (!o.sheet && s.grab) s.x = dx > 0 ? o.close() : null
      else if (o.pager.current) {
        const h = o.pager.current
        h.begin()
        s.x = { move: h.move, end: (vx) => h.end(vx) }
      } else s.x = !o.sheet && dx > 0 ? o.close() : null
      return !!s.x
    },
    early: (s, dx, dy) => {
      if (!s.p.touch) return false
      if (Math.abs(dx) >= 3 && Math.abs(dx) > Math.abs(dy) * G.ratio) {
        if (s.p.x0 < G.edge) return dx > 0 && !!o.edgeBack
        if (scrollsX(s.p.target, -dx, el)) return false
        return s.inAside || (!o.sheet && s.grab) ? dx > 0 : !!o.pager.current || (!o.sheet && dx > 0)
      }
      if (o.pull && dy >= 3 && dy > Math.abs(dx) * G.ratio) return s.grab || !s.scroller || s.scroller.scrollTop <= 0
      return false
    },
    // 位移从定下方向的那一刻算起：接管时内容不跳一下
    move: (s, dx, dy) => (s.y ? s.y.move(dy - (s.d0 ?? 0)) : s.x?.move(dx - (s.d0 ?? 0))),
    end: (s, v, cancel) => (s.y ? s.y.end(v.y, cancel) : s.x?.end(v.x, cancel)),
    tap: () => o.resume?.(),
  })
}

// useAsideDrag：左边那张纸跟手向右拖收起。出现 / 收起本身也用这个值（从右边一点滑进来）。
function useAsideDrag(onAsideClose?: () => void) {
  const x = useMotionValue(0)
  const anim = useRef<AnimationPlaybackControls | null>(null)
  const el = useRef<HTMLDivElement | null>(null)
  const make = (): XDrag | null => {
    if (!onAsideClose || !el.current) return null
    anim.current?.stop()
    return closeDrag(x, (vx) => {
      anim.current = springTo(x, (el.current?.offsetWidth ?? 600) + 24, vx, () => {
        onAsideClose()
      })
    }, anim)
  }
  return { x, el, make }
}

// ---------- 手机全屏详情页（R-510）----------
// 手机上点开需求、决策、会话、计划等，进入一层全屏页面（网址参数打开，可分享；「‹」和浏览器返回键都回到打开前，见 lib/detailNav.ts），
// 不再用底部弹出抽屉；只有操作少、内容少的明确行为（长按菜单、确认、单项选择）还用底部弹层。桌面保持右侧抽屉。

// PageModeContext：内容是不是画在手机全屏页里。自己画顶栏的详情（bare）据此把右上角的 ✕ 换成左上角的「‹」
export const PageModeContext = createContext(false)
export const usePageMode = () => useContext(PageModeContext)

const backCls = 'press tap -ml-1 flex size-10 shrink-0 items-center justify-center rounded-full text-fg-2'

// PanelBack：全屏页顶栏左侧的返回；抽屉里不画
export function PanelBack({ onClose, className }: { onClose: () => void; className?: string }) {
  if (!usePageMode()) return null
  return (
    <button onClick={onClose} aria-label={t.common.back} className={cx(backCls, className)}>
      <ChevronLeft className="size-6" strokeWidth={2} />
    </button>
  )
}

// PanelX：抽屉右上角的关闭；全屏页里不画（返回在左上角）
export function PanelX({ onClose, className }: { onClose: () => void; className?: string }) {
  if (usePageMode()) return null
  return (
    <Button size="icon-sm" variant="ghost" aria-label={t.common.close} onClick={onClose} className={className}>
      <X className="size-4" />
    </Button>
  )
}

// NotInPage：只在抽屉里画（全屏页里不画），给各自样式的 ✕ 按钮用
export function NotInPage({ children }: { children: ReactNode }) {
  return usePageMode() ? null : children
}

// MobileGuestPage：访客页等不在 MobileShell 内的移动全屏页（例如访客讨论引用预览），无非被动触摸监听，直接对齐 --mv-* 可见视口。
function MobileGuestPage({ open, onClose, title, extra, children }: { open: boolean; onClose: () => void; title: ReactNode; extra?: ReactNode; children: ReactNode }) {
  if (!open) return null
  return (
    <RDialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <RDialog.Portal>
        <RDialog.Content
          aria-describedby={undefined}
          onOpenAutoFocus={(e) => e.preventDefault()}
          {...keepForDock}
          style={{
            top: 'var(--mv-top, 0px)',
            left: 'var(--mv-left, 0px)',
            width: 'var(--mv-width, 100%)',
            height: 'var(--mv-height, 100dvh)',
          }}
          className="fixed z-50 flex flex-col overflow-hidden bg-surface pt-[var(--mv-safe-t)] outline-none"
        >
          <RDialog.Title className="sr-only">{title}</RDialog.Title>
          <PageModeContext value>
            {children}
            {extra}
          </PageModeContext>
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  )
}

// Panel：详情面板。桌面端从右侧滑出；手机上是全屏详情页（R-510，MobilePage）。
// bare：内容自己负责标题栏与滚动（例如需求抽屉：顶部固定、中间滚动、底部输入），title 只给读屏用。
// aside：宽屏时在面板左侧并排再开一层（例如计划里选中的需求），和面板同属一个对话框，焦点与点外关闭都按一层算。
// 手机键盘（R-531，取代 R-72 的交给 iOS 原生处理）：键盘弹起时全屏页、抽屉、底部弹层按键盘上方的可见区重排（data-kb，lib/keyboard.ts），
// 底部的输入框贴在键盘上方，收起后复原。
// 里面放 Pager 时，左右拖 / 妙控板双指横滑切换上一件 / 下一件（R-73）。
export function Panel({ open, onClose, title, subtitle, children, actions, wide, bare, aside, onAsideClose }: { open: boolean; onClose: () => void; title: ReactNode; subtitle?: ReactNode; children: ReactNode; actions?: ReactNode; wide?: boolean | 'approval'; bare?: boolean; aside?: ReactNode; onAsideClose?: () => void }) {
  // 抽屉内容出错时只换掉内容，显示可恢复的提示，抽屉和底下的工作台照常（R-712）；切到下一件（标题变了）自动重来
  const content = (
    <CrashClose value={onClose}>
      <Crash resetKey={typeof title === 'string' ? title : undefined} onClose={onClose}>
        {children}
      </Crash>
    </CrashClose>
  )
  const desktop = useDesktop()
  const mobileShell = useMobileShell()
  const vp = useViewportWidth()
  const kind = panelKindOf(wide)
  const { width: mainW, resizing, handleProps } = useResizableWidth(kind)
  const side = asideFitsSideBySide(vp, mainW)
  const asideW = side ? asideSideWidth(vp, mainW) : undefined
  const stacked = !!aside && !side
  const pager = useRef<PagerHandle | null>(null)
  const bindPager = useCallback((h: PagerHandle | null) => void (pager.current = h), [])
  const ax = useAsideDrag(onAsideClose)
  const asideExit = { opacity: 0, transition: { duration: 0.18 } }
  // 桌面：面板整体右拖关闭
  const px = useMotionValue(0)
  const pAnim = useRef<AnimationPlaybackControls | null>(null)
  const [panelEl, setPanelEl] = useState<HTMLDivElement | null>(null)
  const [flung, setFlung] = useState(false)
  useEffect(() => {
    if (open) {
      pAnim.current?.stop()
      px.set(0)
      setFlung(false)
    }
  }, [open, px])
  const scrim = useTransform(px, (v) => clamp(1 - v / Math.max(1, panelEl?.offsetWidth ?? 600), 0, 1))
  usePanelDrag(desktop ? panelEl : null, {
    sheet: false,
    pager,
    aside: () => (aside ? ax.make() : null),
    close: () => {
      pAnim.current?.stop()
      return closeDrag(px, (vx) => {
        setFlung(true) // 弹出去之后不再播关闭动画
        pAnim.current = springTo(px, (panelEl?.offsetWidth ?? 600) + 24, vx, onClose)
      }, pAnim)
    },
    resume: () => {
      // 只是按了一下：被打断的弹回 / 弹出接着走完
      if (px.get() > 0.5) {
        setFlung(false)
        pAnim.current = springTo(px, 0)
      }
    },
  })
  const paper = 'flex flex-col overflow-hidden rounded-2xl border border-line shadow-pop'
  const asidePaper = (cls: string, initialX: number | string) => (
    <AnimatePresence initial={false}>
      {aside && (
        <motion.div
          key={cls.includes('absolute') ? 'aside-stack' : 'aside'}
          ref={ax.el}
          data-aside=""
          initial={{ opacity: 0, x: initialX }}
          animate={{ opacity: 1, x: 0, transition: spring() }}
          exit={asideExit}
          style={{ x: ax.x, ['--panel-w' as string]: `${mainW}px`, ...(asideW ? { width: asideW } : {}) }}
          className={cls}
        >
          {aside}
        </motion.div>
      )}
    </AnimatePresence>
  )
  const body = bare ? (
    <div className="flex min-h-0 flex-1 flex-col">{content}</div>
  ) : null
  if (desktop) {
    return (
      <PagerBind value={bindPager}>
        <RDialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
          <RDialog.Portal>
            {/* 全屏遮罩不用 backdrop-filter：带鱼屏上全屏模糊是一张很大的合成纹理，底下工作台一直重绘时 Chrome 偶尔丢掉这层及其上层一帧，抽屉和遮罩一起闪没（R-184）；用略深的底色代替 */}
            <RDialog.Overlay asChild>
              <motion.div style={{ opacity: scrim }} data-flung={flung ? '' : undefined} className="fixed inset-0 z-40 bg-black/25 data-[flung]:!animate-none data-[state=closed]:animate-out data-[state=open]:animate-in dark:bg-black/45" />
            </RDialog.Overlay>
            <RDialog.Content
              asChild
              aria-describedby={undefined}
              onOpenAutoFocus={(e) => e.preventDefault()}
              {...keepForDock}
              onEscapeKeyDown={(e) => {
                if (aside && onAsideClose) {
                  e.preventDefault()
                  onAsideClose()
                }
              }}
            >
              <motion.div ref={setPanelEl} style={{ x: px }} data-flung={flung ? '' : undefined} data-kb="inset" className="panel-slide fixed top-2 right-2 bottom-2 z-50 flex gap-2 outline-none">
                <AsideStackedContext value={stacked}>
                  {asidePaper(
                    cx(
                      paper,
                      'bg-surface-2',
                      // 并排：纸宽随视口放宽（上限 960）且动态让出主面板宽度；盖在上面：和面板左边对齐，右边让出 28px 露出后面那张
                      stacked ? 'absolute inset-y-0 right-7 left-0 z-10' : '',
                    ),
                    28,
                  )}
                </AsideStackedContext>
                <div
                  style={{ width: mainW }}
                  className={cx(
                    paper,
                    'relative bg-surface',
                    resizing ? 'transition-[transform,filter] duration-300 ease-out' : 'transition-[width,transform,filter] duration-300 ease-out',
                    // 纸盖在上面时，后面这张略缩、变暗，往左让一点（R-196）
                    stacked && '-translate-x-3.5 scale-[.985] brightness-[.93]',
                  )}
                  onClickCapture={(e) => {
                    // 盖在上面时，点后面那张露出的边 = 收起纸回到它
                    if (!stacked || !onAsideClose) return
                    e.stopPropagation()
                    e.preventDefault()
                    onAsideClose()
                  }}
                >
                  {!stacked && <ResizeHandle resizing={resizing} handleProps={handleProps} />}
                  {bare ? (
                    <>
                      <RDialog.Title className="sr-only">{title}</RDialog.Title>
                      {body}
                    </>
                  ) : (
                    <>
                      <div className="flex items-start gap-3 border-b border-line px-5 py-4">
                        <div className="min-w-0 flex-1">
                          <RDialog.Title className="font-display text-[17px] font-semibold text-fg">{title}</RDialog.Title>
                          {subtitle && <div className="mt-1 text-[13px] text-fg-3">{subtitle}</div>}
                        </div>
                        {actions}
                        <RDialog.Close asChild>
                          <Button variant="ghost" size="icon-sm" aria-label={t.common.close}>
                            <X className="size-4" />
                          </Button>
                        </RDialog.Close>
                      </div>
                      <div className="flex-1 overflow-y-auto overscroll-contain px-5 py-4">{content}</div>
                    </>
                  )}
                </div>
              </motion.div>
            </RDialog.Content>
          </RDialog.Portal>
        </RDialog.Root>
      </PagerBind>
    )
  }
  const mobileInner = bare ? (
    body
  ) : (
    <>
      <div data-mobile-header="" className="flex min-h-12 shrink-0 items-center gap-1.5 border-b border-line bg-surface px-2 py-1">
        <PanelBack onClose={onClose} />
        <div className="min-w-0 flex-1">
          <div className="truncate text-title text-fg">{title}</div>
          {subtitle && <div className="truncate text-caption text-fg-3">{subtitle}</div>}
        </div>
        {actions}
      </div>
      <div data-mobile-panel-scroll="" className="min-h-0 flex-1 overflow-y-auto overscroll-y-contain px-4 pt-3 pb-[max(1.5rem,var(--mv-safe-b))]">
        {content}
      </div>
    </>
  )
  if (mobileShell.active) {
    return (
      <MobilePageHost
        open={open}
        onClose={onClose}
        title={title}
        aside={aside ? <AsideStackedContext value>{aside}</AsideStackedContext> : undefined}
      >
        <PageModeContext value>{mobileInner}</PageModeContext>
      </MobilePageHost>
    )
  }
  return (
    <MobileGuestPage
      open={open}
      onClose={onClose}
      title={title}
      extra={
        aside ? (
          <AsideStackedContext value>
            <div data-aside="" className="absolute inset-0 z-10 flex flex-col overflow-hidden bg-surface pt-[var(--mv-safe-t)]">
              {aside}
            </div>
          </AsideStackedContext>
        ) : null
      }
    >
      {mobileInner}
    </MobileGuestPage>
  )
}

type DragOpts = Parameters<typeof usePanelDrag>[1]

// BottomSheet：移动端短弹层（长按菜单、参与者面板、单项选择等）。
// 仅把手允许下拉关闭，内容区上下滑永远原生滚动，位置与最大高度自动感知唯一视口管理器。
export function BottomSheet({
  open,
  onClose,
  title,
  className,
  z = 'z-50',
  scrimClass = 'bg-black/30 dark:bg-black/50',
  onClosed,
  extra,
  children,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  className?: string
  z?: string
  scrimClass?: string
  handleOnly?: boolean
  onClosed?: () => void
  extend?: (o: DragOpts) => DragOpts
  extra?: ReactNode
  children: ReactNode
}) {
  return (
    <MobileSheet open={open} onClose={onClose} onClosed={onClosed} title={title} z={z} scrimClass={scrimClass} className={className}>
      {children}
      {extra}
    </MobileSheet>
  )
}

// Modal：居中对话框（表单、确认）。移动端同样居中，宽度自适应。
// 点顶部撤销浮动条（R-201）不算点到抽屉外面：撤回时抽屉不关
const keepForDock = { onInteractOutside: (e: Event) => (e.target as HTMLElement | null)?.closest?.('[data-undo-dock]') && e.preventDefault() }

export function Modal({ open, onClose, title, description, children, footer, wide }: { open: boolean; onClose: () => void; title: ReactNode; description?: ReactNode; children?: ReactNode; footer?: ReactNode; wide?: boolean }) {
  return (
    <RDialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <RDialog.Portal>
        <RDialog.Overlay className="modal-fade fixed inset-0 z-[65] bg-black/35 dark:bg-black/55" />
        <RDialog.Content
          aria-describedby={undefined}
          data-ks-modal=""
          data-kb="center"
          className={cx('modal-pop fixed top-1/2 left-1/2 z-[65] flex max-h-[88dvh] w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 flex-col overflow-hidden rounded-2xl border border-line bg-surface shadow-pop outline-none', wide ? 'max-w-xl' : 'max-w-md')}
        >
          <div className="px-5 pt-5">
            <RDialog.Title className="font-display text-[17px] font-semibold text-fg">{title}</RDialog.Title>
            {description && <RDialog.Description className="mt-1.5 text-sm leading-relaxed text-fg-2">{description}</RDialog.Description>}
          </div>
          {children && <div className="overflow-y-auto px-5 pt-4">{children}</div>}
          <div className="flex items-center justify-end gap-2 px-5 pt-5 pb-5">{footer}</div>
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  )
}

// ---------- 确认框 ----------

// cancelText：取消按钮的说法（默认「取消」；R-539 跨项目指派用「重选会话」）
type ConfirmOpts = { title: ReactNode; description?: ReactNode; confirmText?: string; cancelText?: string; danger?: boolean }
const ConfirmCtx = createContext<(o: ConfirmOpts) => Promise<boolean>>(async () => false)

export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [opts, setOpts] = useState<ConfirmOpts | null>(null)
  const resolver = useRef<(v: boolean) => void>(undefined)
  const confirm = useCallback((o: ConfirmOpts) => {
    setOpts(o)
    return new Promise<boolean>((res) => {
      resolver.current = res
    })
  }, [])
  const done = (v: boolean) => {
    resolver.current?.(v)
    setOpts(null)
  }
  return (
    <ConfirmCtx.Provider value={confirm}>
      <ReasonProvider>{children}</ReasonProvider>
      <Modal
        open={!!opts}
        onClose={() => done(false)}
        title={opts?.title}
        description={opts?.description}
        footer={
          <>
            <Button onClick={() => done(false)}>{opts?.cancelText ?? t.common.cancel}</Button>
            <Button variant={opts?.danger ? 'danger' : 'primary'} onClick={() => done(true)} autoFocus>
              {opts?.confirmText ?? t.common.confirm}
            </Button>
          </>
        }
      />
    </ConfirmCtx.Provider>
  )
}

export const useConfirm = () => useContext(ConfirmCtx)

// ---------- 原因框（R-157，例如搁置需求；R-161 菜单 / 拖拽退回时的意见）----------
// 点选一个类别、写一句话，默认都可以不填；required 时必须写（退回意见），multiline 时是多行输入（⌘↵ 提交）。
// 返回 null 表示取消，否则返回选的类别与文字。

// draft：草稿键（R-202，如 reason:R-12:back）——取消、点外面关掉后再打开还在；提交成功后由调用方 dropDraft
export type ReasonOpts = { title: ReactNode; description?: ReactNode; confirmText: string; placeholder: string; kinds: { value: string; label: string }[]; required?: boolean; multiline?: boolean; draft?: string }
export type ReasonResult = { kind: string; note: string }
const ReasonCtx = createContext<(o: ReasonOpts) => Promise<ReasonResult | null>>(async () => null)
export const useAskReason = () => useContext(ReasonCtx)

function ReasonProvider({ children }: { children: ReactNode }) {
  const [opts, setOpts] = useState<ReasonOpts | null>(null)
  const dr = useDraft<{ kind: string; note: string }>(opts?.draft, { kind: '', note: '' })
  const { kind, note } = dr.value
  const setKind = (v: string) => dr.set({ kind: v })
  const setNote = (v: string) => dr.set({ note: v })
  const reset = dr.drop
  const resolver = useRef<(v: ReasonResult | null) => void>(undefined)
  const ask = useCallback((o: ReasonOpts) => {
    reset() // 没有草稿键时（关着的时候）只清组件里的
    setOpts(o)
    return new Promise<ReasonResult | null>((res) => {
      resolver.current = res
    })
  }, [])
  const done = (v: ReasonResult | null) => {
    resolver.current?.(v)
    setOpts(null)
  }
  const blank = !!opts?.required && !note.trim()
  const submit = () => !blank && done({ kind, note: note.trim() })
  return (
    <ReasonCtx.Provider value={ask}>
      {children}
      <Modal
        open={!!opts}
        onClose={() => done(null)}
        title={opts?.title}
        description={opts?.description}
        footer={
          <>
            <Button onClick={() => done(null)}>{t.common.cancel}</Button>
            <Button variant="primary" disabled={blank} onClick={submit}>
              {opts?.confirmText}
            </Button>
          </>
        }
      >
        <div className="space-y-3 pb-1">
          {!!opts?.kinds.length && (
          <div className="flex flex-wrap gap-1.5" role="radiogroup">
            {opts.kinds.map((k) => (
              <button
                key={k.value}
                role="radio"
                aria-checked={kind === k.value}
                onClick={() => setKind(kind === k.value ? '' : k.value)}
                className={cx(
                  'rounded-full border px-3 py-1 text-sm transition-colors',
                  kind === k.value ? 'border-accent bg-accent-soft text-fg' : 'border-line bg-surface text-fg-2 hover:border-line-strong hover:bg-hover',
                )}
              >
                {k.label}
              </button>
            ))}
          </div>
          )}
          {/* 清空（R-317）只清文字，已选的类别保留 */}
          <DraftField h={dr} empty={{ note: '' }} noClear={!opts?.draft} single={!opts?.multiline}>
            {(pad) =>
              opts?.multiline ? (
                <Textarea
                  value={note}
                  minRows={3}
                  placeholder={opts.placeholder}
                  onChange={(e) => setNote(e.target.value)}
                  onKeyDown={(e) => (e.metaKey || e.ctrlKey) && e.key === 'Enter' && !e.nativeEvent.isComposing && (e.preventDefault(), submit())}
                  autoFocus
                  className={pad}
                />
              ) : (
                <Input
                  value={note}
                  maxLength={200}
                  placeholder={opts?.placeholder}
                  onChange={(e) => setNote(e.target.value)}
                  onKeyDown={(e) => e.key === 'Enter' && !e.nativeEvent.isComposing && (e.preventDefault(), submit())}
                  autoFocus
                  className={pad}
                />
              )
            }
          </DraftField>
        </div>
      </Modal>
    </ReasonCtx.Provider>
  )
}

// ---------- 下拉菜单 ----------

export type MenuItem =
  | { type?: 'item'; label: ReactNode; icon?: ReactNode; onSelect: () => void; danger?: boolean; checked?: boolean; hint?: ReactNode; trailing?: ReactNode; disabled?: boolean }
  | { type: 'separator' }
  | { type: 'label'; label: ReactNode }
  | { type: 'sub'; label: ReactNode; icon?: ReactNode; items: MenuItem[]; disabled?: boolean; width?: string }

const itemCls = 'flex cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm outline-none select-none data-[disabled]:opacity-40 data-[highlighted]:bg-hover pointer-coarse:py-2.5'
const contentCls = 'menu-pop z-[65] overflow-y-auto rounded-xl border border-line bg-surface p-1 shadow-pop'

function MenuItems({ items }: { items: MenuItem[] }) {
  return items.map((it, i) =>
    it.type === 'separator' ? (
      <DropdownMenu.Separator key={i} className="my-1 h-px bg-line" />
    ) : it.type === 'label' ? (
      <DropdownMenu.Label key={i} className="px-2.5 pt-1.5 pb-1 text-xs font-medium text-fg-3">
        {it.label}
      </DropdownMenu.Label>
    ) : it.type === 'sub' ? (
      // 子菜单（R-510）：手机详情页把次要操作收进 ⋯，指派、邀请评审、改项目这类带候选列表的操作放进子菜单
      <DropdownMenu.Sub key={i}>
        <DropdownMenu.SubTrigger disabled={it.disabled} className={cx(itemCls, 'text-fg data-[state=open]:bg-hover')}>
          {it.icon && <span className="flex size-4 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-4">{it.icon}</span>}
          <span className="min-w-0 flex-1 truncate">{it.label}</span>
          <ChevronRight className="size-4 shrink-0 text-fg-3" />
        </DropdownMenu.SubTrigger>
        <DropdownMenu.Portal>
          <DropdownMenu.SubContent sideOffset={4} collisionPadding={8} className={cx(contentCls, 'max-h-[min(420px,var(--radix-dropdown-menu-content-available-height))]', it.width ?? 'min-w-[220px] max-w-[min(320px,calc(100vw-16px))]')}>
            <MenuItems items={it.items} />
          </DropdownMenu.SubContent>
        </DropdownMenu.Portal>
      </DropdownMenu.Sub>
    ) : (
      <DropdownMenu.Item key={i} disabled={it.disabled} onSelect={it.onSelect} className={cx(itemCls, it.danger ? 'text-danger' : 'text-fg')}>
        {it.icon && <span className="flex size-4 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-4">{it.icon}</span>}
        <span className="min-w-0 flex-1">
          <span className="block truncate">{it.label}</span>
          {it.hint && <span className="block truncate text-xs text-fg-3">{it.hint}</span>}
        </span>
        {it.trailing && <span className="flex shrink-0 items-center gap-1.5">{it.trailing}</span>}
        {it.checked && <Check className="size-4 shrink-0 text-accent" />}
      </DropdownMenu.Item>
    ),
  )
}

// ItemList：把菜单条目就地排成常驻列表（R-578），和下拉菜单同一套条目与样式。讨论参与者这类要一直展开的会话选择器用它；
// multi 时是多选：行首一个勾选框，点一行切换，checked 表示已选。
export function ItemList({ items, multi, className }: { items: MenuItem[]; multi?: boolean; className?: string }) {
  return (
    <div role="group" className={cx('min-w-0 rounded-xl border border-line bg-surface p-1', className)}>
      {items.map((it, i) =>
        it.type === 'separator' ? (
          <div key={i} className="my-1 h-px bg-line" />
        ) : it.type === 'label' ? (
          <div key={i} className="px-2.5 pt-1.5 pb-1 text-xs font-medium text-fg-3">
            {it.label}
          </div>
        ) : it.type === 'sub' ? null : (
          <button
            key={i}
            type="button"
            disabled={it.disabled}
            role={multi ? 'checkbox' : undefined}
            aria-checked={multi ? !!it.checked : undefined}
            onClick={it.onSelect}
            className={cx(itemCls, 'w-full text-left hover:bg-hover focus-visible:bg-hover disabled:opacity-40', it.danger ? 'text-danger' : 'text-fg')}
          >
            {multi && (
              <span className={cx('flex size-4 shrink-0 items-center justify-center rounded-[4px] border', it.checked ? 'border-accent bg-accent text-bg' : 'border-line-strong')}>
                {it.checked && <Check className="size-3" strokeWidth={3} />}
              </span>
            )}
            {it.icon && <span className="flex size-4 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-4">{it.icon}</span>}
            <span className="min-w-0 flex-1">
              <span className="block truncate">{it.label}</span>
              {it.hint && <span className="block truncate text-xs text-fg-3">{it.hint}</span>}
            </span>
            {it.trailing && <span className="flex shrink-0 items-center gap-1.5">{it.trailing}</span>}
            {!multi && it.checked && <Check className="size-4 shrink-0 text-accent" />}
          </button>
        ),
      )}
    </div>
  )
}

// open / onOpenChange：可选受控（R-539：跨项目确认框里点「重选会话」重新打开会话列表）
export function Menu({ trigger, items, align = 'end', width, open, onOpenChange }: { trigger: ReactNode; items: MenuItem[]; align?: 'start' | 'end' | 'center'; width?: string; open?: boolean; onOpenChange?: (o: boolean) => void }) {
  return (
    <DropdownMenu.Root open={open} onOpenChange={onOpenChange}>
      <DropdownMenu.Trigger asChild>{trigger}</DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align={align}
          sideOffset={6}
          collisionPadding={8}
          className={cx(contentCls, 'max-h-[min(420px,var(--radix-dropdown-menu-content-available-height))]', width ?? 'min-w-[200px]')}
        >
          <MenuItems items={items} />
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}

// ---------- 统一单选下拉选择器 ----------
// 取代浏览器原生 <select>（原生控件在各平台/暗色模式下箭头易错位、弹出菜单割裂）：
// 复用与 Menu 一致的 Radix DropdownMenu、.menu-pop 动效、纸面/黛蓝皮肤、朱红勾选与键盘导航。
export type SelectOption<T extends string = string> = {
  value: T
  label: ReactNode
  triggerLabel?: ReactNode
  hint?: ReactNode
  icon?: ReactNode
  trailing?: ReactNode
  disabled?: boolean
}

export function SelectField<T extends string = string>({
  value,
  onChange,
  options,
  placeholder,
  disabled,
  size = 'md',
  variant = 'default',
  align = 'start',
  menuWidth,
  className,
  'aria-label': ariaLabel,
  id,
  ...rest
}: {
  value: T
  onChange: (value: T) => void
  options: readonly SelectOption<T>[]
  placeholder?: ReactNode
  disabled?: boolean
  size?: 'xs' | 'sm' | 'md'
  variant?: 'default' | 'raised' | 'glass'
  align?: 'start' | 'end' | 'center'
  menuWidth?: string
  className?: string
  'aria-label'?: string
  id?: string
} & Record<`data-${string}`, string | boolean | undefined>) {
  const current = options.find((o) => o.value === value)
  const isGlass = variant === 'glass'
  const sizeCls =
    size === 'xs'
      ? 'h-7 gap-1.5 rounded-lg px-2 text-xs'
      : size === 'sm'
        ? 'h-8 gap-2 rounded-lg px-2.5 text-[12.5px]'
        : 'h-9 gap-2 rounded-lg px-2.5 text-sm'
  const variantCls =
    variant === 'glass'
      ? 'border-white/15 bg-white/5 text-[#f3eee6] hover:bg-white/12 focus-visible:border-white/35 data-[state=open]:bg-white/15'
      : variant === 'raised'
        ? 'border-line bg-[var(--ws-raised,var(--surface))] text-fg-2 hover:border-line-strong hover:text-fg focus-visible:border-accent focus-visible:ring-3 focus-visible:ring-[var(--ring)] data-[state=open]:border-accent'
        : 'border-line bg-surface text-fg shadow-2xs hover:border-line-strong focus-visible:border-accent focus-visible:ring-3 focus-visible:ring-[var(--ring)] data-[state=open]:border-accent data-[state=open]:ring-3 data-[state=open]:ring-[var(--ring)]'

  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild disabled={disabled}>
        <button
          id={id}
          type="button"
          disabled={disabled}
          aria-label={ariaLabel}
          data-select-field=""
          data-value={value}
          data-options={options.map((o) => o.value).join(',')}
          {...rest}
          className={cx(
            'group/select inline-flex min-w-0 items-center justify-between border text-left transition-colors outline-none disabled:cursor-not-allowed disabled:opacity-55',
            sizeCls,
            variantCls,
            className,
          )}
        >
          <span className="flex min-w-0 flex-1 items-center gap-1.5">
            {current?.icon && <span className="flex size-3.5 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-3.5">{current.icon}</span>}
            <span className={cx('min-w-0 flex-1 truncate', !current && 'text-fg-3')}>
              {current ? (current.triggerLabel ?? current.label) : (placeholder ?? '')}
            </span>
          </span>
          <ChevronDown
            aria-hidden
            className={cx(
              'shrink-0 transition-transform duration-150 group-data-[state=open]/select:rotate-180',
              size === 'xs' ? 'size-3' : 'size-3.5',
              isGlass ? 'text-[#f3eee6]/70' : 'text-fg-3',
            )}
          />
        </button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content
          align={align}
          sideOffset={5}
          collisionPadding={8}
          className={cx(
            'menu-pop overflow-y-auto rounded-xl border p-1 shadow-pop',
            isGlass
              ? 'z-[90] border-white/15 bg-[#26221d] text-[#f3eee6]'
              : 'z-[85] border-line bg-surface text-fg',
            'max-h-[min(360px,var(--radix-dropdown-menu-content-available-height))]',
            menuWidth ?? 'min-w-[max(150px,var(--radix-dropdown-menu-trigger-width))] max-w-[min(340px,calc(100vw-16px))]',
          )}
        >
          {options.map((opt) => {
            const selected = opt.value === value
            return (
              <DropdownMenu.Item
                key={opt.value}
                disabled={opt.disabled}
                onSelect={() => {
                  if (opt.value !== value) onChange(opt.value)
                }}
                className={cx(
                  'flex cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-2 text-[13px] outline-none select-none data-[disabled]:opacity-40 pointer-coarse:py-2.5',
                  isGlass
                    ? cx('text-[#f3eee6] data-[highlighted]:bg-white/10', selected && 'bg-white/12 font-medium')
                    : cx('text-fg data-[highlighted]:bg-hover', selected && 'bg-accent-soft/50 font-medium'),
                )}
              >
                {opt.icon && (
                  <span className={cx('flex size-4 shrink-0 items-center justify-center [&_svg]:size-4', isGlass ? 'text-[#f3eee6]/65' : 'text-fg-3')}>
                    {opt.icon}
                  </span>
                )}
                <span className="min-w-0 flex-1">
                  <span className="block truncate">{opt.label}</span>
                  {opt.hint && (
                    <span className={cx('block truncate text-[11.5px] font-normal', isGlass ? 'text-[#f3eee6]/60' : 'text-fg-3')}>
                      {opt.hint}
                    </span>
                  )}
                </span>
                {opt.trailing && <span className="flex shrink-0 items-center gap-1.5">{opt.trailing}</span>}
                {selected && <Check className={cx('size-3.5 shrink-0', isGlass ? 'text-[#efe7d8]' : 'text-accent')} />}
              </DropdownMenu.Item>
            )
          })}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}
