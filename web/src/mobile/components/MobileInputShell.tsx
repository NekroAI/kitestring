import type { ReactNode } from 'react'
import { Maximize2, Paperclip, X } from 'lucide-react'
import { t } from '../../i18n'
import { cx } from '../../lib/util'

// 移动端统一圆角输入容器（绝不使用 position: absolute 图标叠在 textarea 文字上，也绝不加 pb-11 假底行）：
// - 短输入（1～2 行）：仅呈现纯文本输入区，输入 1 行就是 1 行高度；
// - 长文本（满足展开编辑条件时）：在 textarea 滚动视口外部下方出现独立细巧工具条（清空 × / 全屏编辑 ⤢），
//   既不会挤压输入框横向宽度，也彻底杜绝滚动文字与图标重叠。
export function MobileInputShell({
  children,
  hint,
  canClear,
  onClear,
  canExpand,
  onExpand,
  invalid,
  disabled,
  tight,
  className,
}: {
  children: ReactNode
  hint?: ReactNode
  canClear?: boolean
  onClear?: () => void
  canExpand?: boolean
  onExpand?: () => void
  invalid?: boolean
  disabled?: boolean
  tight?: boolean
  className?: string
}) {
  const showTools = !disabled && (!!canExpand || (!!canClear && !!hint))
  return (
    <div
      data-mobile-input-shell=""
      className={cx(
        'flex min-w-0 flex-1 flex-col overflow-hidden border bg-surface-2/65 transition-[border-color,background-color,box-shadow]',
        tight ? 'rounded-[16px]' : 'rounded-[20px]',
        invalid
          ? 'border-danger/60 ring-2 ring-danger/20'
          : 'border-line focus-within:border-line-strong focus-within:bg-surface focus-within:ring-2 focus-within:ring-[var(--ring)]',
        disabled && 'opacity-60',
        className,
      )}
    >
      {children}
      {showTools && (
        <div
          data-mobile-input-tools=""
          className={cx('flex items-center justify-between gap-2 border-t border-line/60 px-3', tight ? 'py-0.5' : 'py-1')}
        >
          <span className="min-w-0 flex-1 truncate text-[11.5px] text-fg-3">{hint}</span>
          <div className="flex shrink-0 items-center gap-0.5">
            {canClear && onClear && (
              <button
                type="button"
                aria-label={t.draft.clear}
                onMouseDown={(e) => e.preventDefault()}
                onClick={onClear}
                className={cx('press flex items-center justify-center rounded-full text-fg-3 active:bg-hover active:text-fg', tight ? 'size-6' : 'size-7')}
              >
                <X className="size-3.5" />
              </button>
            )}
            {canExpand && onExpand && (
              <button
                type="button"
                data-expand-editor=""
                aria-label={t.draft.expandEdit}
                onMouseDown={(e) => e.preventDefault()}
                onClick={onExpand}
                className={cx('press flex items-center justify-center rounded-full text-fg-3 active:bg-hover active:text-fg', tight ? 'size-6' : 'size-7')}
              >
                <Maximize2 className="size-3.5" />
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

// 移动端统一左置附件触发按钮（与讨论页、会话面板、需求留言、审批附言一致）
export function MobileAttachButton({
  disabled,
  onClick,
  label,
  tight,
}: {
  disabled?: boolean
  onClick: () => void
  label?: string
  tight?: boolean
}) {
  return (
    <button
      type="button"
      aria-label={label ?? t.attach.add}
      disabled={disabled}
      onMouseDown={(e) => e.preventDefault()}
      onClick={onClick}
      className={cx(
        'press flex shrink-0 items-center justify-center rounded-full text-fg-2 transition-colors active:bg-hover active:text-fg disabled:opacity-40',
        tight ? 'size-9' : 'size-10',
      )}
    >
      <Paperclip className={tight ? 'size-[17px]' : 'size-[19px]'} />
    </button>
  )
}

// 移动端纯文本 Textarea 默认类（无边框、无 pb-11 假底白、16px 防 iOS 放大、自然行高）
export const MOBILE_TEXTAREA_CLS =
  'block w-full min-w-0 resize-none bg-transparent px-3.5 py-2 text-[16px] leading-[1.45] text-fg outline-none placeholder:text-fg-3 disabled:cursor-not-allowed'
export const MOBILE_TEXTAREA_TIGHT_CLS =
  'block w-full min-w-0 resize-none bg-transparent px-3 py-1.5 text-[16px] leading-[1.35] text-fg outline-none placeholder:text-fg-3 disabled:cursor-not-allowed'
