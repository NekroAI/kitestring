import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type SyntheticEvent } from 'react'
import { Dialog } from 'radix-ui'
import { AnimatePresence, motion } from 'motion/react'
import { ArrowUpRight, Check, PenLine, PenTool, Redo2, RotateCcw, Square, Trash2, Type, Undo2, X } from 'lucide-react'
import { toast } from 'sonner'
import { t } from '../i18n'
import { cx, usePref } from '../lib/util'
import { Button, Tip } from './base'
import { noAutofill } from '../lib/autofill'

// 圈画标注：在截图 / 效果图上画笔、框、箭头、写字，导出为一张新图片附在意见里（D-21 ②）。
// 移动端与桌面端统一体验：
// - 顶栏精简为「关闭 · 撤销 / 重做 / 清空 / 缩放复位 · 完成」，绝不在 320px/390px 手机屏上横向溢出；
// - 底部拇指区提供颜色、三档线宽、防误触开关与四个带文字标签的工具按钮；
// - 支持双指捏合缩放（1x–4x）与双指拖移画面（同时保留双指轻点撤销、三指轻点重做）；
// - 文字标注改用底部浮起输入栏（16px 防 iOS 放大），避免贴边裁切或被软键盘遮挡，且可轻点画布任意处即时调整锚点。
// - 手写笔：按压力度决定笔画粗细；画布区域非 passive 拦截系统手势，避免 Scribble 与双击放大干扰。

type Pt = { x: number; y: number; p: number }
type Shape =
  | { kind: 'pen'; color: string; w: number; pts: Pt[] }
  | { kind: 'rect' | 'arrow'; color: string; w: number; a: Pt; b: Pt }
  | { kind: 'text'; color: string; size: number; at: Pt; text: string }
type Tool = 'pen' | 'rect' | 'arrow' | 'text'
type StrokeSize = 'sm' | 'md' | 'lg'

const TAP_GAP = 160 // 多指“几乎同时”按下的间隔上限（毫秒）
const TAP_MS = 260 // 从第一根手指按下到全部抬起的时长上限
const TAP_MOVE = 12 // 判定轻点（而非捏合/拖移）的最大移动像素

const COLORS = ['#e5483a', '#f2b33d', '#3f78c4', '#ffffff', '#1f1d1a']
const STROKE_WIDTHS: { id: StrokeSize; w: number; dot: string; label: string }[] = [
  { id: 'sm', w: 0.004, dot: 'size-2', label: '细' },
  { id: 'md', w: 0.0075, dot: 'size-3', label: '中' },
  { id: 'lg', w: 0.013, dot: 'size-4', label: '粗' },
]

function clamp(v: number, lo: number, hi: number) {
  return Math.min(hi, Math.max(lo, v))
}

function draw(ctx: CanvasRenderingContext2D, shapes: Shape[], W: number, H: number) {
  const s = Math.max(W, H)
  ctx.lineCap = 'round'
  ctx.lineJoin = 'round'
  for (const sh of shapes) {
    ctx.strokeStyle = sh.color
    ctx.fillStyle = sh.color
    if (sh.kind === 'pen') {
      const pts = sh.pts
      if (pts.length === 1) {
        ctx.beginPath()
        ctx.arc(pts[0].x * W, pts[0].y * H, (sh.w * s * (0.5 + pts[0].p)) / 2, 0, Math.PI * 2)
        ctx.fill()
        continue
      }
      for (let i = 1; i < pts.length; i++) {
        const a = pts[i - 1]
        const b = pts[i]
        const c = pts[i + 1] ?? b
        ctx.lineWidth = sh.w * s * (0.5 + (a.p + b.p) / 2)
        ctx.beginPath()
        ctx.moveTo(((a.x + b.x) / 2) * W, ((a.y + b.y) / 2) * H)
        ctx.quadraticCurveTo(b.x * W, b.y * H, ((b.x + c.x) / 2) * W, ((b.y + c.y) / 2) * H)
        ctx.stroke()
      }
    } else if (sh.kind === 'rect') {
      ctx.lineWidth = sh.w * s
      const x = Math.min(sh.a.x, sh.b.x) * W
      const y = Math.min(sh.a.y, sh.b.y) * H
      ctx.beginPath()
      ctx.roundRect(x, y, Math.abs(sh.b.x - sh.a.x) * W, Math.abs(sh.b.y - sh.a.y) * H, 6 * (s / 1000))
      ctx.stroke()
    } else if (sh.kind === 'arrow') {
      const ax = sh.a.x * W
      const ay = sh.a.y * H
      const bx = sh.b.x * W
      const by = sh.b.y * H
      const lw = sh.w * s
      ctx.lineWidth = lw
      ctx.beginPath()
      ctx.moveTo(ax, ay)
      ctx.lineTo(bx, by)
      ctx.stroke()
      const ang = Math.atan2(by - ay, bx - ax)
      const head = Math.max(lw * 3.6, 16 * (s / 1000))
      ctx.beginPath()
      ctx.moveTo(bx, by)
      ctx.lineTo(bx - head * Math.cos(ang - 0.45), by - head * Math.sin(ang - 0.45))
      ctx.lineTo(bx - head * Math.cos(ang + 0.45), by - head * Math.sin(ang + 0.45))
      ctx.closePath()
      ctx.fill()
    } else if (sh.kind === 'text') {
      const fs = sh.size * s
      ctx.font = `600 ${fs}px -apple-system, "PingFang SC", sans-serif`
      ctx.textBaseline = 'top'
      ctx.lineWidth = fs / 6
      ctx.strokeStyle = sh.color === '#ffffff' ? '#1f1d1a' : '#ffffff'
      sh.text.split('\n').forEach((line, i) => {
        ctx.strokeText(line, sh.at.x * W, sh.at.y * H + i * fs * 1.25)
        ctx.fillText(line, sh.at.x * W, sh.at.y * H + i * fs * 1.25)
      })
    }
  }
}

export const PEN_ONLY_KEY = 'ks.annotate.penOnly'
export const usePenOnly = () => usePref(PEN_ONLY_KEY, false)

const stop = (e: SyntheticEvent) => e.stopPropagation()
export const shield = {
  onClick: stop,
  onPointerDown: stop,
  onPointerMove: stop,
  onPointerUp: stop,
  onPointerCancel: stop,
  onTouchStart: stop,
  onTouchMove: stop,
  onTouchEnd: stop,
  onMouseDown: stop,
  onDoubleClick: stop,
}

export function Annotator({ src, name, open, onClose, onDone }: { src: string; name: string; open: boolean; onClose: () => void; onDone: (f: File) => void }) {
  return (
    <Dialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <AnimatePresence>
        {open && (
          <Dialog.Portal forceMount>
            <Dialog.Overlay asChild forceMount>
              <motion.div className="ks-noselect fixed inset-0 z-[80] bg-black/94" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} />
            </Dialog.Overlay>
            <Dialog.Content
              forceMount
              aria-describedby={undefined}
              data-ks-modal=""
              data-no-edge-back=""
              data-kb="fill"
              {...shield}
              onContextMenu={(e) => e.preventDefault()}
              className="ks-noselect fixed inset-0 z-[80] outline-none"
            >
              <Dialog.Title className="sr-only">{t.annotate.title}</Dialog.Title>
              <Editor src={src} name={name} onClose={onClose} onDone={onDone} />
            </Dialog.Content>
          </Dialog.Portal>
        )}
      </AnimatePresence>
    </Dialog.Root>
  )
}

function Editor({ src, name, onClose, onDone }: { src: string; name: string; onClose: () => void; onDone: (f: File) => void }) {
  const img = useRef<HTMLImageElement | null>(null)
  const wrap = useRef<HTMLDivElement>(null)
  const cv = useRef<HTMLCanvasElement>(null)
  const [size, setSize] = useState<{ w: number; h: number } | null>(null)
  const [shapes, setShapes] = useState<Shape[]>([])
  const [redo, setRedo] = useState<Shape[]>([])
  const [tool, setTool] = useState<Tool>('pen')
  const [color, setColor] = useState(COLORS[0])
  const [strokeSize, setStrokeSize] = useState<StrokeSize>('md')
  const [typing, setTyping] = useState<{ at: Pt; text: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [view, setView] = useState<{ s: number; x: number; y: number }>({ s: 1, x: 0, y: 0 })
  const viewRef = useRef(view)
  viewRef.current = view

  const live = useRef<Shape | null>(null)
  const penSeen = useRef(false)
  const penHintAt = useRef(0)
  const [penOnly, setPenOnly] = usePenOnly()
  const active = useRef<number | null>(null)

  const strokeW = STROKE_WIDTHS.find((x) => x.id === strokeSize)?.w ?? 0.0075

  // 载入原图（同源，导出不会被污染）
  useEffect(() => {
    const im = new Image()
    im.onload = () => {
      img.current = im
      fit()
    }
    im.src = src
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [src])

  // 画布区域拦截 touch 默认手势（双击缩放、随手写、长按菜单），保留文字输入条正常交互
  useEffect(() => {
    const el = wrap.current
    if (!el) return
    const block = (e: TouchEvent) => {
      if ((e.target as HTMLElement).closest?.('textarea, input, button')) return
      if (e.cancelable) e.preventDefault()
    }
    const opts = { passive: false } as const
    el.addEventListener('touchstart', block, opts)
    el.addEventListener('touchmove', block, opts)
    el.addEventListener('touchend', block, opts)
    return () => {
      el.removeEventListener('touchstart', block)
      el.removeEventListener('touchmove', block)
      el.removeEventListener('touchend', block)
    }
  }, [])

  const fit = useCallback(() => {
    const im = img.current
    const box = wrap.current
    if (!im || !box) return
    const pad = 16
    const availW = Math.max(80, box.clientWidth - pad)
    const availH = Math.max(80, box.clientHeight - pad)
    const k = Math.min(availW / im.naturalWidth, availH / im.naturalHeight, 1)
    setSize({ w: Math.round(im.naturalWidth * k), h: Math.round(im.naturalHeight * k) })
  }, [])

  // ResizeObserver 监听画布舞台尺寸变动（弹窗动画结束、横竖屏切换、手机软键盘弹起/收起）
  useEffect(() => {
    const el = wrap.current
    if (!el) return
    fit()
    if (typeof ResizeObserver === 'undefined') {
      window.addEventListener('resize', fit)
      return () => window.removeEventListener('resize', fit)
    }
    const ro = new ResizeObserver(fit)
    ro.observe(el)
    return () => ro.disconnect()
  }, [fit])

  const clampView = useCallback(
    (s: number, x: number, y: number) => {
      const ns = clamp(s, 1, 4)
      if (!size || ns <= 1.005) return { s: 1, x: 0, y: 0 }
      const maxX = ((size.w * ns - size.w) / 2) + 80
      const maxY = ((size.h * ns - size.h) / 2) + 80
      return { s: ns, x: clamp(x, -maxX, maxX), y: clamp(y, -maxY, maxY) }
    },
    [size],
  )

  const render = useCallback(() => {
    const c = cv.current
    if (!c || !size) return
    const dpr = Math.min(window.devicePixelRatio || 1, 3)
    c.width = Math.round(size.w * dpr)
    c.height = Math.round(size.h * dpr)
    const ctx = c.getContext('2d')!
    ctx.scale(dpr, dpr)
    const all: Shape[] = [...shapes]
    if (live.current) all.push(live.current)
    if (typing && typing.text.trim()) {
      all.push({ kind: 'text', color, size: 0.026, at: typing.at, text: typing.text })
    }
    draw(ctx, all, size.w, size.h)
  }, [shapes, size, typing, color])
  useLayoutEffect(render, [render])

  const posFromClient = (clientX: number, clientY: number, pointerType: string, pressure: number): Pt => {
    const r = cv.current!.getBoundingClientRect()
    const pen = pointerType === 'pen'
    return {
      x: clamp((clientX - r.left) / Math.max(1, r.width), 0, 1),
      y: clamp((clientY - r.top) / Math.max(1, r.height), 0, 1),
      p: pen ? Math.max(0.05, pressure || 0.5) : 0.5,
    }
  }
  const pos = (e: ReactPointerEvent): Pt => posFromClient(e.clientX, e.clientY, e.pointerType, e.pressure)

  // 多指手势：支持双指捏合缩放 + 双指拖移，同时保留双指轻点撤销、三指轻点重做
  const fingers = useRef(new Map<number, { x: number; y: number; sx: number; sy: number }>())
  const tap = useRef<{ t0: number; n: number; ok: boolean } | null>(null)
  const pinch = useRef<{ dist: number; cx: number; cy: number; base: { s: number; x: number; y: number } } | null>(null)

  const beginPinch = () => {
    const pts = [...fingers.current.values()]
    if (pts.length !== 2) {
      pinch.current = null
      return
    }
    const [a, b] = pts
    pinch.current = {
      dist: Math.max(12, Math.hypot(b.x - a.x, b.y - a.y)),
      cx: (a.x + b.x) / 2,
      cy: (a.y + b.y) / 2,
      base: { ...viewRef.current },
    }
  }

  const trackDown = (e: ReactPointerEvent) => {
    const now = performance.now()
    if (fingers.current.size === 0) tap.current = { t0: now, n: 0, ok: true }
    fingers.current.set(e.pointerId, { x: e.clientX, y: e.clientY, sx: e.clientX, sy: e.clientY })
    const g = tap.current!
    g.n = Math.max(g.n, fingers.current.size)
    if (fingers.current.size > 1) {
      if (now - g.t0 > TAP_GAP) g.ok = false
      // 第二根手指落下时立即作废正在画的单指笔画，防止捏合缩放留下杂线
      if (live.current && active.current !== null && active.current !== e.pointerId && fingers.current.has(active.current)) {
        live.current = null
        active.current = null
        render()
      }
      if (fingers.current.size === 2) beginPinch()
      else pinch.current = null
    }
  }

  const trackMove = (e: ReactPointerEvent) => {
    const f = fingers.current.get(e.pointerId)
    if (!f) return
    f.x = e.clientX
    f.y = e.clientY
    if (tap.current && Math.hypot(f.x - f.sx, f.y - f.sy) > TAP_MOVE) tap.current.ok = false
    if (fingers.current.size === 2 && pinch.current) {
      const pts = [...fingers.current.values()]
      const [a, b] = pts
      const dist = Math.max(12, Math.hypot(b.x - a.x, b.y - a.y))
      const cxp = (a.x + b.x) / 2
      const cyp = (a.y + b.y) / 2
      const p0 = pinch.current
      const nextS = clamp(p0.base.s * (dist / p0.dist), 1, 4)
      const ratio = nextS / p0.base.s
      const dx = cxp - p0.cx
      const dy = cyp - p0.cy
      setView(clampView(nextS, p0.base.x * ratio + dx, p0.base.y * ratio + dy))
    }
  }

  const trackUp = (e: ReactPointerEvent) => {
    if (!fingers.current.delete(e.pointerId)) return
    if (fingers.current.size === 2) beginPinch()
    else pinch.current = null
    if (fingers.current.size) return
    const g = tap.current
    tap.current = null
    if (!g || !g.ok || e.type === 'pointercancel' || performance.now() - g.t0 > TAP_MS || typing) return
    if (g.n === 2) undo()
    else if (g.n === 3) again()
  }

  const down = (e: ReactPointerEvent) => {
    if (e.pointerType === 'touch') {
      trackDown(e)
      if (fingers.current.size > 1) return
    }
    if (e.pointerType === 'pen') {
      penSeen.current = true
      e.preventDefault()
    }
    if ((penOnly || penSeen.current) && e.pointerType === 'touch') {
      const now = performance.now()
      if (now - penHintAt.current > 2400) {
        penHintAt.current = now
        toast(penOnly ? '已开启「仅手写笔」，点击下方画笔图标可切回手指绘制' : '检测到手写笔，已自动忽略手指误触')
      }
      return
    }
    const p = pos(e)
    // 文字输入过程中点画布其他位置：立即把文字锚点移过去，方便精准摆放
    if (typing) {
      setTyping((cur) => (cur ? { ...cur, at: p } : cur))
      return
    }
    if (active.current !== null) return
    e.currentTarget.setPointerCapture(e.pointerId)
    active.current = e.pointerId
    if (tool === 'text') {
      setTyping({ at: p, text: '' })
      active.current = null
      return
    }
    live.current = tool === 'pen' ? { kind: 'pen', color, w: strokeW, pts: [p] } : { kind: tool, color, w: strokeW, a: p, b: p }
    render()
  }

  const move = (e: ReactPointerEvent) => {
    if (e.pointerType === 'touch') trackMove(e)
    if (e.pointerId !== active.current || !live.current) return
    const evs = (e.nativeEvent as PointerEvent).getCoalescedEvents?.() ?? [e.nativeEvent]
    const sh = live.current
    if (sh.kind === 'pen') {
      for (const ce of evs) sh.pts.push(posFromClient(ce.clientX, ce.clientY, ce.pointerType, ce.pressure))
    } else if (sh.kind === 'rect' || sh.kind === 'arrow') {
      sh.b = pos(e)
    }
    render()
  }

  const up = (e: ReactPointerEvent) => {
    if (e.pointerType === 'touch') trackUp(e)
    if (e.pointerId !== active.current) return
    active.current = null
    const sh = live.current
    live.current = null
    if (!sh) return
    if ((sh.kind === 'rect' || sh.kind === 'arrow') && Math.hypot(sh.b.x - sh.a.x, sh.b.y - sh.a.y) < 0.006) return render()
    setShapes((s) => [...s, sh])
    setRedo([])
  }

  const commitText = () => {
    if (typing && typing.text.trim()) {
      setShapes((s) => [...s, { kind: 'text', color, size: 0.026, at: typing.at, text: typing.text.trim() }])
      setRedo([])
    }
    setTyping(null)
  }

  const undo = () => {
    if (!shapes.length) return
    setRedo((r) => [shapes[shapes.length - 1], ...r])
    setShapes((s) => s.slice(0, -1))
  }

  const again = () => {
    if (!redo.length) return
    setShapes((s) => [...s, redo[0]])
    setRedo((r) => r.slice(1))
  }

  const clearAll = () => {
    if (!shapes.length) return
    setRedo([])
    setShapes([])
  }

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (typing) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'z') {
        e.preventDefault()
        if (e.shiftKey) again()
        else undo()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  const finish = async () => {
    const im = img.current
    if (!im) return
    const finalShapes =
      typing && typing.text.trim()
        ? [...shapes, { kind: 'text' as const, color, size: 0.026, at: typing.at, text: typing.text.trim() }]
        : shapes
    setBusy(true)
    const c = document.createElement('canvas')
    c.width = im.naturalWidth
    c.height = im.naturalHeight
    const ctx = c.getContext('2d')!
    ctx.drawImage(im, 0, 0)
    draw(ctx, finalShapes, c.width, c.height)
    const blob = await new Promise<Blob | null>((r) => c.toBlob(r, 'image/png'))
    setBusy(false)
    if (!blob) return
    onDone(new File([blob], `${name.replace(/\.[^.]+$/, '')}-${t.annotate.suffix}.png`, { type: 'image/png' }))
    onClose()
  }

  const tools: { id: Tool; icon: typeof PenLine; label: string }[] = [
    { id: 'pen', icon: PenLine, label: t.annotate.pen },
    { id: 'rect', icon: Square, label: t.annotate.rect },
    { id: 'arrow', icon: ArrowUpRight, label: t.annotate.arrow },
    { id: 'text', icon: Type, label: t.annotate.text },
  ]
  const topBtn =
    'inline-flex size-10 shrink-0 items-center justify-center rounded-xl text-white/85 transition hover:bg-white/12 hover:text-white active:scale-95 disabled:opacity-30 pointer-coarse:size-11'
  const hasAnything = shapes.length > 0 || !!(typing && typing.text.trim())

  return (
    <div data-annotator-editor="" className="flex h-full flex-col bg-[#0e0d0c] text-white">
      {/* 精简顶栏：关闭 / 撤销·重做·清空·缩放复位 / 完成，320px/390px 绝不溢出 */}
      <div className="flex shrink-0 items-center justify-between gap-1.5 border-b border-white/10 px-2.5 pt-[max(0.5rem,env(safe-area-inset-top))] pb-2 sm:px-4">
        <button type="button" className={topBtn} aria-label={t.common.cancel} onClick={onClose}>
          <X className="size-5" />
        </button>

        <div className="flex min-w-0 items-center gap-0.5 sm:gap-1">
          <Tip content={t.annotate.undoTip}>
            <button type="button" className={topBtn} aria-label={t.annotate.undo} disabled={!shapes.length} onClick={undo}>
              <Undo2 className="size-[19px]" />
            </button>
          </Tip>
          <Tip content={t.annotate.redoTip}>
            <button type="button" className={topBtn} aria-label={t.annotate.redo} disabled={!redo.length} onClick={again}>
              <Redo2 className="size-[19px]" />
            </button>
          </Tip>
          <Tip content="清空标注">
            <button type="button" className={topBtn} aria-label="清空标注" disabled={!shapes.length} onClick={clearAll}>
              <Trash2 className="size-[18px]" />
            </button>
          </Tip>
          <Tip content={penOnly ? t.annotate.penOnlyOn : t.annotate.penOnlyOff}>
            <button
              type="button"
              aria-label={t.annotate.penOnly}
              aria-pressed={penOnly}
              onClick={() => {
                const next = !penOnly
                setPenOnly(next)
                if (!next) penSeen.current = false
                toast(next ? '已开启仅手写笔模式' : '已切换为手指与手写笔均可用')
              }}
              className={cx(topBtn, penOnly && 'bg-accent text-white hover:bg-accent')}
            >
              <PenTool className="size-[18px]" />
            </button>
          </Tip>
          {view.s > 1.02 && (
            <button
              type="button"
              onClick={() => setView({ s: 1, x: 0, y: 0 })}
              className="ml-1 inline-flex h-8 shrink-0 items-center gap-1 rounded-full bg-white/14 px-2.5 text-xs font-medium text-white tabular transition hover:bg-white/22"
            >
              <RotateCcw className="size-3" />
              <span>{`${Math.round(view.s * 100)}%`}</span>
            </button>
          )}
        </div>

        <Button variant="primary" size="sm" icon={<Check className="size-4" />} loading={busy} disabled={!hasAnything} onClick={finish}>
          {t.annotate.done}
        </Button>
      </div>

      {/* 主画布舞台：支持双指捏合缩放与拖移，单指专注绘制 */}
      <div
        ref={wrap}
        onWheel={(e) => {
          if (!e.ctrlKey && !e.metaKey) return
          e.preventDefault()
          const nextS = clamp(viewRef.current.s * (e.deltaY < 0 ? 1.12 : 0.9), 1, 4)
          setView(clampView(nextS, viewRef.current.x, viewRef.current.y))
        }}
        className="relative flex min-h-0 flex-1 touch-none items-center justify-center overflow-hidden p-2 sm:p-4"
      >
        {size && (
          <div
            className="relative overflow-hidden rounded-lg shadow-pop will-change-transform"
            style={{
              width: size.w,
              height: size.h,
              transform: `translate3d(${view.x.toFixed(1)}px, ${view.y.toFixed(1)}px, 0) scale(${view.s.toFixed(3)})`,
            }}
          >
            <img src={src} alt={name} draggable={false} className="pointer-events-none absolute inset-0 size-full select-none" />
            <canvas
              ref={cv}
              onPointerDown={down}
              onPointerMove={move}
              onPointerUp={up}
              onPointerCancel={up}
              onDoubleClick={(e) => {
                e.preventDefault()
                setView({ s: 1, x: 0, y: 0 })
              }}
              className={cx('absolute inset-0 size-full touch-none', tool === 'text' ? 'cursor-text' : 'cursor-crosshair')}
            />
            {typing && (
              <span
                aria-hidden
                className="pointer-events-none absolute size-3.5 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-white shadow"
                style={{ left: `${typing.at.x * 100}%`, top: `${typing.at.y * 100}%`, background: color }}
              />
            )}
          </div>
        )}
      </div>

      {/* 文字输入浮起条：固定贴在底栏/键盘上方，16px 防 iOS 放大，永不越界或被键盘遮挡 */}
      {typing ? (
        <div className="shrink-0 border-t border-white/15 bg-[#1a1816] px-3 pt-2.5 pb-[max(0.75rem,var(--mv-safe-b))]">
          <div className="mx-auto flex max-w-xl items-center gap-2">
            <span className="size-4 shrink-0 rounded-full border border-white/60" style={{ background: color }} />
            <input
              {...noAutofill}
              autoFocus
              value={typing.text}
              placeholder="输入标注文字，点画布可改位置"
              onChange={(e) => setTyping({ ...typing, text: e.target.value })}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                  e.preventDefault()
                  commitText()
                }
                if (e.key === 'Escape') setTyping(null)
              }}
              className="h-10 min-w-0 flex-1 rounded-xl border border-white/20 bg-white/10 px-3 text-[16px] text-white placeholder:text-white/45 focus:border-white/50 focus:outline-none"
            />
            <button
              type="button"
              onClick={() => setTyping(null)}
              className="inline-flex h-10 shrink-0 items-center justify-center rounded-xl px-2.5 text-sm text-white/70 hover:bg-white/10 hover:text-white"
            >
              {t.common.cancel}
            </button>
            <Button variant="primary" size="sm" disabled={!typing.text.trim()} onClick={commitText}>
              {t.common.confirm}
            </Button>
          </div>
        </div>
      ) : (
        /* 底部拇指工具区：两行紧凑排布，零横向溢出 */
        <div
          data-annotator-dock=""
          className="shrink-0 border-t border-white/10 bg-[#151412]/96 px-3 pt-2 pb-[max(0.75rem,var(--mv-safe-b))] sm:px-5"
        >
          <div className="mx-auto max-w-xl space-y-2">
            {/* 第一行：颜色（左）+ 粗细（右），在 320px/390px 手机上零溢出且对称舒展 */}
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1 sm:gap-2">
                {COLORS.map((c) => (
                  <button
                    key={c}
                    type="button"
                    aria-label={c}
                    aria-pressed={color === c}
                    onClick={() => setColor(c)}
                    className="flex size-9 items-center justify-center rounded-full"
                  >
                    <span
                      className={cx('size-6 rounded-full border-2 transition-transform', color === c ? 'scale-115 border-white shadow-sm' : 'border-white/30')}
                      style={{ background: c }}
                    />
                  </button>
                ))}
              </div>

              <div className="flex items-center gap-1">
                {STROKE_WIDTHS.map((sw) => (
                  <button
                    key={sw.id}
                    type="button"
                    aria-label={`线宽：${sw.label}`}
                    aria-pressed={strokeSize === sw.id}
                    onClick={() => setStrokeSize(sw.id)}
                    className={cx(
                      'flex size-9 items-center justify-center rounded-lg transition',
                      strokeSize === sw.id ? 'bg-white/22 text-white' : 'text-white/60 hover:bg-white/10',
                    )}
                  >
                    <span className={cx('rounded-full bg-current', sw.dot)} />
                  </button>
                ))}
              </div>
            </div>

            {/* 第二行：四个大热区工具按钮（带文字标签，单手即可切换） */}
            <div className="grid grid-cols-4 gap-1.5">
              {tools.map((x) => {
                const activeTool = tool === x.id
                return (
                  <button
                    key={x.id}
                    type="button"
                    aria-label={x.label}
                    aria-pressed={activeTool}
                    onClick={() => setTool(x.id)}
                    className={cx(
                      'flex h-10 items-center justify-center gap-1.5 rounded-xl text-[13px] font-medium transition active:scale-[0.98] pointer-coarse:h-11',
                      activeTool ? 'bg-white/20 text-white shadow-xs' : 'bg-white/6 text-white/72 hover:bg-white/12 hover:text-white',
                    )}
                  >
                    <x.icon className="size-4 shrink-0" />
                    <span>{x.label}</span>
                  </button>
                )
              })}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

// 标注的结果送去哪里：需求抽屉 / 待验收行等提供一个“收件处”，看图时就能“标注并附上”。
export const AnnotateTarget = createContext<((f: File) => void) | null>(null)
export const useAnnotateTarget = () => useContext(AnnotateTarget)
