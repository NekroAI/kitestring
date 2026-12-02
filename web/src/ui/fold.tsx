import { useCallback, useLayoutEffect, useRef, useState, type CSSProperties, type Dispatch, type ReactNode, type RefObject, type SetStateAction } from 'react'
import { t } from '../i18n'
import { isOverflowing, observeOverflow, type FoldMode } from '../lib/fold'
import { cx } from '../lib/util'

// 全站统一的文案折叠 Hook 与组件（R-434）：
// 支持 line-clamp（按行数省略）与 maxHeight（按像素限高 + 渐变遮罩）两种模式，
// 通过真实 DOM 溢出测量 + ResizeObserver 响应内容与宽度变化，无隐藏内容时不渲染「展开 / 收起」按钮。

const CLAMP_CLASS: Record<number, string> = {
  1: 'line-clamp-1',
  2: 'line-clamp-2',
  3: 'line-clamp-3',
  4: 'line-clamp-4',
  5: 'line-clamp-5',
  6: 'line-clamp-6',
}

export type UseOverflowFoldOptions = FoldMode & {
  /** 禁用折叠（如外部强制展开）；禁用时不裁剪、不监听、overflow 恒为 false。 */
  disabled?: boolean
  /** 内容变化时用于重置展开状态并重测的键（通常传入文本内容）。 */
  contentKey?: string | number | null
}

export type UseOverflowFoldResult<T extends HTMLElement = HTMLDivElement> = {
  ref: RefObject<T | null>
  /** 折叠态下是否确实存在溢出截断 */
  overflow: boolean
  /** 当前是否处于展开态 */
  open: boolean
  /** 当前是否处于实际裁剪折叠态（overflow && !open && !disabled） */
  folded: boolean
  setOpen: Dispatch<SetStateAction<boolean>>
  toggle: () => void
  /** 需挂到测量容器上的 className（clamp 模式折叠时加 line-clamp） */
  clampClassName: string
  /** 需挂到测量容器上的 inline style（height 模式折叠时加 maxHeight / overflow，或 clamp 模式自定义行数） */
  clampStyle: CSSProperties | undefined
}

export function useOverflowFold<T extends HTMLElement = HTMLDivElement>(opts: UseOverflowFoldOptions): UseOverflowFoldResult<T> {
  const { disabled = false, contentKey } = opts
  const ref = useRef<T>(null)
  const [open, setOpen] = useState(false)
  const [overflow, setOverflow] = useState(false)
  const [prevKey, setPrevKey] = useState(contentKey)
  if (prevKey !== contentKey) {
    setPrevKey(contentKey)
    if (open) setOpen(false)
  }

  const openRef = useRef(open)
  openRef.current = open
  const collapsedHeightRef = useRef<number | null>(null)

  const mode = opts.mode
  const lines = opts.mode === 'clamp' ? opts.lines : 0
  const maxHeight = opts.mode === 'height' ? opts.maxHeight : 0
  const tolerance = opts.tolerance

  useLayoutEffect(() => {
    collapsedHeightRef.current = null
    if (disabled) {
      setOverflow(false)
      return
    }
    const el = ref.current
    if (!el) {
      setOverflow(false)
      return
    }
    const modeOpts: FoldMode = mode === 'clamp' ? { mode: 'clamp', lines, tolerance } : { mode: 'height', maxHeight, tolerance }
    const measure = () => {
      const node = ref.current
      if (!node) return
      const next = isOverflowing(node, modeOpts, {
        open: openRef.current,
        collapsedHeight: collapsedHeightRef.current,
      })
      collapsedHeightRef.current = next.collapsedHeight
      setOverflow(next.overflow)
      if (!next.overflow && openRef.current) {
        openRef.current = false
        setOpen(false)
      }
    }
    return observeOverflow(el, measure, { observeInner: mode === 'height' })
  }, [disabled, contentKey, mode, lines, maxHeight, tolerance])

  const toggle = useCallback(() => setOpen((v) => !v), [])
  const folded = !disabled && overflow && !open

  let clampClassName = ''
  let clampStyle: CSSProperties | undefined
  if (!disabled) {
    if (opts.mode === 'clamp' && !open) {
      const cls = CLAMP_CLASS[opts.lines]
      if (cls) {
        clampClassName = cls
      } else {
        clampStyle = {
          display: '-webkit-box',
          WebkitBoxOrient: 'vertical',
          WebkitLineClamp: opts.lines,
          overflow: 'hidden',
        }
      }
    } else if (opts.mode === 'height' && folded) {
      clampStyle = { maxHeight: opts.maxHeight, overflow: 'hidden' }
    }
  }

  return { ref, overflow: disabled ? false : overflow, open: disabled ? true : open, folded, setOpen, toggle, clampClassName, clampStyle }
}

export type OverflowFoldProps = UseOverflowFoldOptions & {
  children: ReactNode
  moreLabel?: string
  lessLabel?: string
  className?: string
  bodyClassName?: string
  buttonClassName?: string
  /** 折叠态底部渐隐效果：true 使用通用 mask-image（适配任意底色），或传入自定义绝对定位遮罩节点。 */
  fade?: boolean | ReactNode
}

export function OverflowFold({
  children,
  moreLabel = t.common.showAll,
  lessLabel = t.common.collapse,
  className,
  bodyClassName,
  buttonClassName,
  fade,
  ...opts
}: OverflowFoldProps) {
  const { ref, overflow, open, folded, toggle, clampClassName, clampStyle } = useOverflowFold<HTMLDivElement>(opts)
  const useMask = folded && fade === true
  const customFade = folded && fade && fade !== true ? fade : null

  return (
    <div className={className}>
      <div className="relative">
        <div
          ref={ref}
          className={cx(bodyClassName, clampClassName, useMask && '[mask-image:linear-gradient(#000_68%,transparent)]')}
          style={clampStyle}
        >
          {children}
        </div>
        {customFade}
      </div>
      {overflow && (
        <button type="button" aria-expanded={open} onClick={toggle} className={buttonClassName}>
          {open ? lessLabel : moreLabel}
        </button>
      )}
    </div>
  )
}
