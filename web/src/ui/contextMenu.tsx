import { useEffect, useRef, useState, type ReactNode } from 'react'
import { DRAG_START, dragState } from './touchDrag'
import { ContextMenu } from 'radix-ui'
import { Check, ChevronRight } from 'lucide-react'
import { cx, useMedia } from '../lib/util'
import { t } from '../i18n'
import { G } from './gesture'
import { BottomSheet } from './overlay'

// 右键（桌面）/ 长按（iPad、手机）菜单：对一个对象的深入操作，不用精确点小按钮。
// 菜单项和下拉菜单同一种样式；支持一层子菜单（例如“改状态”）。

export type CtxItem =
  | { type?: 'item'; label: ReactNode; icon?: ReactNode; onSelect: () => void; danger?: boolean; checked?: boolean; hint?: ReactNode; trailing?: ReactNode; disabled?: boolean }
  | { type: 'sub'; label: ReactNode; icon?: ReactNode; items: CtxItem[] }
  | { type: 'separator' }
  | { type: 'label'; label: ReactNode }

const itemCls = 'flex cursor-pointer items-center gap-2.5 rounded-lg px-2.5 py-2 text-sm outline-none select-none data-[disabled]:opacity-40 data-[highlighted]:bg-hover pointer-coarse:py-2.5'
const contentCls = 'menu-pop z-50 min-w-[220px] max-h-[min(460px,var(--radix-context-menu-content-available-height))] overflow-y-auto rounded-xl border border-line bg-surface p-1 shadow-pop'

function Items({ items }: { items: CtxItem[] }) {
  return (
    <>
      {items.map((it, i) =>
        it.type === 'separator' ? (
          <ContextMenu.Separator key={i} className="my-1 h-px bg-line" />
        ) : it.type === 'label' ? (
          <ContextMenu.Label key={i} className="truncate px-2.5 pt-1.5 pb-1 text-xs font-medium text-fg-3">
            {it.label}
          </ContextMenu.Label>
        ) : it.type === 'sub' ? (
          <ContextMenu.Sub key={i}>
            <ContextMenu.SubTrigger className={cx(itemCls, 'text-fg data-[state=open]:bg-hover')}>
              {it.icon && <span className="flex size-4 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-4">{it.icon}</span>}
              <span className="min-w-0 flex-1 truncate">{it.label}</span>
              <ChevronRight className="size-4 text-fg-3" />
            </ContextMenu.SubTrigger>
            <ContextMenu.Portal>
              <ContextMenu.SubContent sideOffset={4} collisionPadding={8} className={contentCls}>
                <Items items={it.items} />
              </ContextMenu.SubContent>
            </ContextMenu.Portal>
          </ContextMenu.Sub>
        ) : (
          <ContextMenu.Item key={i} disabled={it.disabled} onSelect={it.onSelect} className={cx(itemCls, it.danger ? 'text-danger' : 'text-fg')}>
            {it.icon && <span className="flex size-4 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-4">{it.icon}</span>}
            <span className="min-w-0 flex-1">
              <span className="block truncate">{it.label}</span>
              {it.hint && <span className="block truncate text-xs text-fg-3">{it.hint}</span>}
            </span>
            {it.trailing && <span className="flex shrink-0 items-center gap-1.5">{it.trailing}</span>}
            {it.checked && <Check className="size-4 shrink-0 text-accent" />}
          </ContextMenu.Item>
        ),
      )}
    </>
  )
}

// Sheet：触屏上的操作面板——从底部升起、整行可点，比浮动菜单好按，也不会超出屏幕。
export function Sheet({ items, open, onClose }: { items: CtxItem[]; open: boolean; onClose: () => void }) {
  const [sub, setSub] = useState<number | null>(null)
  const run = (fn: () => void) => {
    onClose()
    window.setTimeout(fn, 120)
  }
  const row = 'flex w-full items-center gap-3 rounded-xl px-3 py-3 text-left text-[15px] active:bg-hover disabled:opacity-40'
  return (
    // handleOnly：只有顶部把手能拖。整块可拖时，点菜单项手指稍微一动就被当成拖动，点击被吞掉、面板弹一下又回来
    <BottomSheet open={open} onClose={onClose} onClosed={() => setSub(null)} handleOnly title={t.common.more} z="z-[60]" scrimClass="bg-black/40" className="overflow-y-auto px-3">
          {items.map((it, i) =>
            it.type === 'separator' ? (
              <div key={i} className="mx-3 my-1 h-px bg-line" />
            ) : it.type === 'label' ? (
              <div key={i} className="truncate px-3 pt-1 pb-2 text-sm font-medium text-fg-3">
                {it.label}
              </div>
            ) : it.type === 'sub' ? (
              <div key={i}>
                <button className={cx(row, 'text-fg')} onClick={() => setSub(sub === i ? null : i)}>
                  {it.icon && <span className="flex size-5 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-5">{it.icon}</span>}
                  <span className="min-w-0 flex-1 truncate">{it.label}</span>
                  <ChevronRight className={cx('size-5 text-fg-3 transition-transform', sub === i && 'rotate-90')} />
                </button>
                {sub === i && (
                  <div className="mb-1 ml-8 border-l border-line pl-2">
                    {it.items.map((x, j) =>
                      x.type === 'item' || x.type === undefined ? (
                        <button key={j} disabled={x.disabled} className={cx(row, x.danger ? 'text-danger' : 'text-fg')} onClick={() => run(x.onSelect)}>
                          {x.icon && <span className="flex size-5 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-5">{x.icon}</span>}
                          <span className="min-w-0 flex-1">
                            <span className="block truncate">{x.label}</span>
                            {x.hint && <span className="block truncate text-xs text-fg-3">{x.hint}</span>}
                          </span>
                          {x.trailing && <span className="flex shrink-0 items-center gap-1.5">{x.trailing}</span>}
                          {x.checked && <Check className="size-5 shrink-0 text-accent" />}
                        </button>
                      ) : x.type === 'label' ? (
                        <div key={j} className="px-3 pt-2 pb-1 text-xs text-fg-3">
                          {x.label}
                        </div>
                      ) : x.type === 'separator' ? (
                        <div key={j} className="mx-3 my-1 h-px bg-line" />
                      ) : null,
                    )}
                  </div>
                )}
              </div>
            ) : (
              <button key={i} disabled={it.disabled} className={cx(row, it.danger ? 'text-danger' : 'text-fg')} onClick={() => run(it.onSelect)}>
                {it.icon && <span className="flex size-5 shrink-0 items-center justify-center text-fg-3 [&_svg]:size-5">{it.icon}</span>}
                <span className="min-w-0 flex-1">
                  <span className="block truncate">{it.label}</span>
                  {it.hint && <span className="block truncate text-xs text-fg-3">{it.hint}</span>}
                </span>
                {it.trailing && <span className="flex shrink-0 items-center gap-1.5">{it.trailing}</span>}
                {it.checked && <Check className="size-5 shrink-0 text-accent" />}
              </button>
            ),
          )}
    </BottomSheet>
  )
}

// useLongPress：触屏长按（全站统一 G.longPress、手指移动不超过死区，R-73）时触发，并吞掉随后的那次点击。
function useLongPress(onLong: () => void) {
  const timer = useRef(0)
  const start = useRef<{ x: number; y: number } | null>(null)
  const fired = useRef(false)
  const cancel = () => {
    window.clearTimeout(timer.current)
    start.current = null
  }
  return {
    onPointerDown: (e: React.PointerEvent) => {
      if (e.pointerType !== 'touch') return
      fired.current = false
      start.current = { x: e.clientX, y: e.clientY }
      timer.current = window.setTimeout(() => {
        fired.current = true
        navigator.vibrate?.(8)
        onLong()
      }, G.longPress)
    },
    onPointerMove: (e: React.PointerEvent) => {
      if (start.current && Math.hypot(e.clientX - start.current.x, e.clientY - start.current.y) > G.slop) cancel()
    },
    onPointerUp: cancel,
    onPointerCancel: cancel,
    onClickCapture: (e: React.MouseEvent) => {
      if (fired.current) {
        e.preventDefault()
        e.stopPropagation()
        fired.current = false
      }
    },
    onContextMenu: (e: React.MouseEvent) => {
      if (start.current || fired.current) e.preventDefault() // 触屏长按不要再弹系统菜单
    },
  }
}

// Ctx：包住一个元素，让它支持右键（桌面，浮动菜单）/ 长按（触屏，底部操作面板）。
// flat：连续列表行变体（R-905 §11），移除默认 rounded-2xl 与缩放，保持直角轮廓在普通/悬浮/选中/菜单打开态一致。
export function Ctx({ items, children, className, flat }: { items: CtxItem[]; children: ReactNode; className?: string; flat?: boolean }) {
  const coarse = useMedia('(pointer: coarse)')
  const [open, setOpen] = useState(false)
  const press = useLongPress(() => !dragState.active && setOpen(true))
  // 触屏拖拽开始时收起长按菜单（R-55）
  useEffect(() => {
    const close = () => setOpen(false)
    document.addEventListener(DRAG_START, close)
    return () => document.removeEventListener(DRAG_START, close)
  }, [])
  if (!items.length) return <>{children}</>
  const target = cx(
    flat
      ? 'ctx-target rounded-none transition-[background-color,box-shadow] duration-150'
      : 'ctx-target rounded-2xl transition-[transform,box-shadow] duration-200',
    className,
  )
  const openCls = flat
    ? 'data-[state=open]:bg-accent-soft/55 data-[state=open]:ring-2 data-[state=open]:ring-inset data-[state=open]:ring-accent/45'
    : 'data-[state=open]:scale-[0.985] data-[state=open]:ring-2 data-[state=open]:ring-accent/40'
  if (coarse)
    return (
      <>
        <div {...press} data-state={open ? 'open' : 'closed'} className={cx(target, openCls)}>
          {children}
        </div>
        <Sheet items={items} open={open} onClose={() => setOpen(false)} />
      </>
    )
  return (
    <ContextMenu.Root onOpenChange={(o) => o && navigator.vibrate?.(8)}>
      <ContextMenu.Trigger asChild>
        <div className={cx(target, openCls)}>{children}</div>
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content collisionPadding={8} className={contentCls}>
          <Items items={items} />
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}
