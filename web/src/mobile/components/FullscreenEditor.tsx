import { useEffect, useLayoutEffect, useRef, type ReactNode, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import { Minimize2 } from 'lucide-react'
import { t } from '../../i18n'
import { cx } from '../../lib/util'
import { noAutofill } from '../../lib/autofill'
import { scrollTextareaCaretIntoView } from '../composer/caret'
import { useMobileShell } from '../shell/MobileContext'

// FullscreenEditor：长文本全屏编辑覆盖层（Mobile V2 第二阶段，第 3.2 / 5.5 节）。
// 与原输入区共享同一份草稿、附件状态与提交回调，打开与收起时无损同步选区与光标位置。
export function FullscreenEditor({
  open,
  onClose,
  title,
  value,
  onChange,
  placeholder,
  disabled,
  sourceRef,
  attachments,
  footer,
  onKeyDown,
}: {
  open: boolean
  onClose: () => void
  title: ReactNode
  value: string
  onChange: (v: string) => void
  placeholder?: string
  disabled?: boolean
  sourceRef?: RefObject<HTMLTextAreaElement | null>
  attachments?: ReactNode
  footer?: ReactNode
  onKeyDown?: (e: React.KeyboardEvent<HTMLTextAreaElement>) => void
}) {
  const mobileShell = useMobileShell()
  const editorRef = useRef<HTMLTextAreaElement>(null)
  const savedSelRef = useRef<{ start: number; end: number } | null>(null)

  // 打开时从原输入框接手选区并聚焦，同时仅在 textarea 内部将光标滚入可见区域（绝不滚动背景文档）
  useLayoutEffect(() => {
    if (!open) return
    const src = sourceRef?.current
    if (src) {
      savedSelRef.current = { start: src.selectionStart ?? value.length, end: src.selectionEnd ?? value.length }
    } else {
      savedSelRef.current = { start: value.length, end: value.length }
    }
    const el = editorRef.current
    if (!el) return
    el.focus({ preventScroll: true })
    const sel = savedSelRef.current
    try {
      el.setSelectionRange(sel.start, sel.end)
    } catch {
      // 忽略选区越界
    }
    scrollTextareaCaretIntoView(el, sel.end)
    let cancelled = false
    const onUser = () => {
      cancelled = true
    }
    el.addEventListener('touchstart', onUser, { passive: true, once: true })
    el.addEventListener('wheel', onUser, { passive: true, once: true })
    el.addEventListener('input', onUser, { passive: true, once: true })
    const raf = requestAnimationFrame(() => {
      el.removeEventListener('touchstart', onUser)
      el.removeEventListener('wheel', onUser)
      el.removeEventListener('input', onUser)
      if (!cancelled && editorRef.current === el) {
        scrollTextareaCaretIntoView(el, sel.end)
      }
    })
    return () => {
      cancelled = true
      cancelAnimationFrame(raf)
      el.removeEventListener('touchstart', onUser)
      el.removeEventListener('wheel', onUser)
      el.removeEventListener('input', onUser)
    }
  }, [open]) // eslint-disable-line react-hooks/exhaustive-deps

  // Escape 收起全屏编辑（IME 中文组合输入中不拦截）
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => {
      if (e.isComposing || e.keyCode === 229) return
      if (e.key === 'Escape' && !e.defaultPrevented) {
        e.preventDefault()
        closeWithSelection()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  const closeWithSelection = () => {
    const ed = editorRef.current
    const start = ed?.selectionStart ?? value.length
    const end = ed?.selectionEnd ?? value.length
    onClose()
    requestAnimationFrame(() => {
      const src = sourceRef?.current
      if (!src || !src.isConnected) return
      src.focus({ preventScroll: true })
      try {
        src.setSelectionRange(start, end)
      } catch {
        // 忽略
      }
      scrollTextareaCaretIntoView(src, end)
    })
  }

  if (!open || typeof document === 'undefined') return null

  const host = mobileShell.active && mobileShell.stackHost ? mobileShell.stackHost : document.body
  const inMobileHost = host === mobileShell.stackHost

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={typeof title === 'string' ? title : t.common.edit}
      data-fullscreen-editor=""
      data-ks-modal=""
      style={
        inMobileHost
          ? undefined
          : {
              top: 'var(--mv-top, 0px)',
              left: 'var(--mv-left, 0px)',
              width: 'var(--mv-width, 100%)',
              height: 'var(--mv-height, 100dvh)',
            }
      }
      className={cx(
        'pointer-events-auto z-[75] flex flex-col overflow-hidden bg-surface text-fg',
        inMobileHost ? 'absolute inset-0' : 'fixed',
        'pt-[var(--mv-safe-t)] pr-[var(--mv-safe-r)] pl-[var(--mv-safe-l)]',
      )}
    >
      <header className="flex h-12 shrink-0 items-center gap-2 border-b border-line px-3">
        <button
          type="button"
          onClick={closeWithSelection}
          aria-label={t.draft.collapseEdit}
          className="press flex h-9 items-center gap-1.5 rounded-lg px-2.5 text-[13.5px] font-medium text-fg-2 hover:bg-hover hover:text-fg"
        >
          <Minimize2 className="size-4" />
          <span>{t.draft.collapseEdit}</span>
        </button>
        <div className="min-w-0 flex-1 truncate text-center text-[14px] font-semibold text-fg">{title}</div>
        <span className="w-16 shrink-0 text-right text-xs text-fg-3 tabular">{value.length}</span>
      </header>
      <div className="flex min-h-0 flex-1 flex-col px-4 py-3">
        <textarea
          ref={editorRef}
          {...noAutofill}
          value={value}
          disabled={disabled}
          placeholder={placeholder}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={onKeyDown}
          className="min-h-0 w-full flex-1 resize-none overflow-y-auto bg-transparent text-[16px] leading-relaxed text-fg outline-none placeholder:text-fg-3 sm:text-[15px]"
        />
      </div>
      {attachments && <div className="shrink-0 border-t border-line/60 px-4 py-2">{attachments}</div>}
      {footer && (
        <div className="shrink-0 border-t border-line bg-surface px-4 py-2.5 pb-[max(0.625rem,var(--mv-safe-b))]">
          {footer}
        </div>
      )}
    </div>,
    host,
  )
}
