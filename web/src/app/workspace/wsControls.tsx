import { forwardRef, type ButtonHTMLAttributes, type ReactNode } from 'react'
import { Loader2 } from 'lucide-react'
import { t } from '../../i18n'
import { cx } from '../../lib/util'
import { Tip } from '../../ui/base'
import { ToolGlyph } from '../../ui/marks'

// 会话工作区局部几何控件（R-905 §11.1）：
// - 触控点击区域（>= 44×44）与可见图形分离，禁用负边距和 44px 实色圆形；
// - 常规图标按钮：可见 32×32 / 圆角 8 / 图标 16；行内操作：24×24 / 圆角 6 / 图标 14；
// - 搜索与普通按钮：高 36 / 圆角 8；状态标签：高 20 / 圆角 4；桌面与手机共用同一套造型。

type IconBtnVariant = 'ghost' | 'soft' | 'active' | 'primary' | 'muted' | 'danger' | 'outline'
type IconBtnSize = 'ctrl' | 'search' | 'inline'

const ICON_FACE_VARIANT: Record<IconBtnVariant, string> = {
  ghost: 'text-fg-3 group-hover/wsbtn:bg-wash-2 group-hover/wsbtn:text-fg dark:text-fg-2 dark:group-hover/wsbtn:text-fg',
  soft: 'bg-accent-soft text-accent group-hover/wsbtn:brightness-95 dark:group-hover/wsbtn:brightness-110',
  active: 'bg-accent-soft text-accent',
  primary: 'bg-seal text-seal-fg shadow-[inset_0_1px_0_rgb(255_255_255/0.22),0_4px_12px_-6px_var(--seal)] group-hover/wsbtn:bg-seal-hover',
  muted: 'bg-sunken text-fg-3 border border-line/70 dark:bg-surface-3 dark:text-fg-3',
  danger: 'text-fg-3 group-hover/wsbtn:bg-danger-soft/80 group-hover/wsbtn:text-danger',
  outline: 'border border-line bg-surface text-fg-2 group-hover/wsbtn:border-line-strong group-hover/wsbtn:bg-hover group-hover/wsbtn:text-fg',
}

const ICON_FACE_SIZE: Record<IconBtnSize, string> = {
  ctrl: 'size-8 rounded-[8px] [&_svg]:size-4',
  search: 'size-9 rounded-[8px] [&_svg]:size-4',
  inline: 'size-6 rounded-[6px] [&_svg]:size-3.5',
}

const ICON_HIT_SIZE: Record<IconBtnSize, string> = {
  ctrl: 'size-8 max-sm:size-11 pointer-coarse:size-11',
  search: 'size-9 max-sm:size-11 pointer-coarse:size-11',
  inline: 'size-6 max-sm:size-11 pointer-coarse:size-11',
}

export interface WsIconButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: IconBtnVariant
  size?: IconBtnSize
  alwaysTouchHit?: boolean
  loading?: boolean
  faceClassName?: string
}

export const WsIconButton = forwardRef<HTMLButtonElement, WsIconButtonProps>(function WsIconButton(
  { variant = 'ghost', size = 'ctrl', alwaysTouchHit, loading, disabled, className, faceClassName, children, type = 'button', ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type={type}
      disabled={disabled || loading}
      className={cx(
        'group/wsbtn inline-flex shrink-0 items-center justify-center bg-transparent p-0 outline-none select-none disabled:cursor-default',
        alwaysTouchHit ? 'size-11' : ICON_HIT_SIZE[size],
        className,
      )}
      {...rest}
    >
      <span
        data-ws-face=""
        className={cx(
          'relative flex shrink-0 items-center justify-center transition-[background-color,border-color,color,transform] duration-120 group-active/wsbtn:scale-[0.97] group-focus-visible/wsbtn:ring-2 group-focus-visible/wsbtn:ring-(--ring) group-disabled/wsbtn:scale-100',
          ICON_FACE_SIZE[size],
          ICON_FACE_VARIANT[variant],
          disabled && variant !== 'muted' && 'opacity-45',
          faceClassName,
        )}
      >
        {loading ? <Loader2 className="animate-spin" /> : children}
      </span>
    </button>
  )
})

type BtnVariant = 'primary' | 'secondary' | 'soft' | 'ghost' | 'danger' | 'active'
type BtnSize = 'md' | 'compact'

const BTN_FACE_VARIANT: Record<BtnVariant, string> = {
  primary: 'bg-seal text-seal-fg shadow-[inset_0_1px_0_rgb(255_255_255/0.22),0_4px_12px_-6px_var(--seal)] group-hover/wsbtn:bg-seal-hover',
  secondary: 'border border-line bg-surface text-fg group-hover/wsbtn:border-line-strong group-hover/wsbtn:bg-hover',
  soft: 'bg-accent-soft text-accent group-hover/wsbtn:brightness-95 dark:group-hover/wsbtn:brightness-110',
  active: 'bg-accent-soft font-medium text-accent',
  ghost: 'text-fg-2 group-hover/wsbtn:bg-wash-2 group-hover/wsbtn:text-fg',
  danger: 'border border-line bg-surface text-danger group-hover/wsbtn:border-danger/40 group-hover/wsbtn:bg-danger-soft',
}

const BTN_FACE_SIZE: Record<BtnSize, string> = {
  md: 'h-9 rounded-[8px] px-3 text-[13px] gap-1.5 [&_svg]:size-4',
  compact: 'h-8 rounded-[8px] px-2.5 text-[13px] gap-1.5 [&_svg]:size-4',
}

export interface WsButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: BtnVariant
  size?: BtnSize
  alwaysTouchHit?: boolean
  loading?: boolean
  icon?: ReactNode
  faceClassName?: string
}

export const WsButton = forwardRef<HTMLButtonElement, WsButtonProps>(function WsButton(
  { variant = 'secondary', size = 'md', alwaysTouchHit, loading, disabled, icon, className, faceClassName, children, type = 'button', ...rest },
  ref,
) {
  return (
    <button
      ref={ref}
      type={type}
      disabled={disabled || loading}
      className={cx(
        'group/wsbtn inline-flex shrink-0 items-center justify-center bg-transparent p-0 outline-none select-none disabled:cursor-default',
        alwaysTouchHit ? 'min-h-[44px]' : 'max-sm:min-h-[44px] pointer-coarse:min-h-[44px]',
        className,
      )}
      {...rest}
    >
      <span
        data-ws-face=""
        className={cx(
          'inline-flex w-full shrink-0 items-center justify-center font-medium whitespace-nowrap transition-[background-color,border-color,color,transform] duration-120 group-active/wsbtn:scale-[0.98] group-focus-visible/wsbtn:ring-2 group-focus-visible/wsbtn:ring-(--ring) group-disabled/wsbtn:scale-100 group-disabled/wsbtn:opacity-45',
          BTN_FACE_SIZE[size],
          BTN_FACE_VARIANT[variant],
          faceClassName,
        )}
      >
        {loading ? <Loader2 className="animate-spin" /> : icon}
        {children}
      </span>
    </button>
  )
})

// WsToolBox：单层工具图标底板（避免 ToolMark 外再套一层圆角底板，R-905 §11.1）。
export function WsToolBox({
  tool,
  size = 'ctrl',
  badge,
  className,
}: {
  tool: string
  size?: 'ctrl' | 'inline'
  badge?: ReactNode
  className?: string
}) {
  const label = t.tool[tool] ?? tool
  const boxCls = size === 'inline' ? 'size-6 rounded-[6px]' : 'size-8 rounded-[8px]'
  const glyphCls = size === 'inline' ? 'size-3.5' : 'size-4'
  return (
    <Tip content={label}>
      <span
        aria-label={label}
        data-ws-tool-box=""
        className={cx(
          'relative inline-flex shrink-0 items-center justify-center border border-line/80 bg-surface-2 text-fg',
          boxCls,
          className,
        )}
      >
        <ToolGlyph tool={tool} className={cx(glyphCls, tool !== 'claude' && 'text-fg')} />
        {badge}
      </span>
    </Tip>
  )
}
