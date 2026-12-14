import type { ReactNode } from 'react'
import { cx } from '../lib/util'

// 手机端的分组列表原语（R-510，D-7548）：条目合进一张分组卡，靠明度、阴影和内高光分层，卡内用细分隔线隔开，不再各自描边。
// 桌面不用这些；页面在手机分支里引用。

// GroupHead：分组卡上方的小标题（左标题、右侧可放「全部 ›」之类的链接）
export function GroupHead({ children, right, className }: { children: ReactNode; right?: ReactNode; className?: string }) {
  return (
    <div className={cx('flex min-h-7 items-center gap-2 px-1 text-meta text-fg-3', className)}>
      <span className="flex min-w-0 flex-1 items-center gap-1.5 truncate">{children}</span>
      {right}
    </div>
  )
}

// 分隔线画在后一行的顶上、从 --gi 处开始；行包在 List 之类的容器里时，把它加在那个容器上
export const groupDivide =
  '[&>*+*]:relative [&>*+*]:before:pointer-events-none [&>*+*]:before:absolute [&>*+*]:before:top-0 [&>*+*]:before:right-0 [&>*+*]:before:left-(--gi) [&>*+*]:before:z-[1] [&>*+*]:before:h-px [&>*+*]:before:bg-line'

// GroupCard：一张卡装一组固定高度的行；行与行之间是缩进的细分隔线（inset 是分隔线左缩进，px）
export function GroupCard({ children, className, inset = 14 }: { children: ReactNode; className?: string; inset?: number }) {
  return (
    <div
      style={{ ['--gi' as string]: `${inset}px` }}
      className={cx(
        'overflow-hidden rounded-card bg-surface shadow-sh1',
        groupDivide,
        className,
      )}
    >
      {children}
    </div>
  )
}

// SegTabs：分段控件（工作台「待处理 / 运行中 / 风向」）。选中项是一块抬起的底，数字按 tone 着色。
export function SegTabs<T extends string>({ value, onChange, items, className }: { value: T; onChange: (v: T) => void; items: { v: T; label: ReactNode; n?: ReactNode; hot?: boolean }[]; className?: string }) {
  return (
    <div role="tablist" className={cx('grid h-11 rounded-field bg-sunken p-1 hl', className)} style={{ gridTemplateColumns: `repeat(${items.length}, minmax(0,1fr))` }}>
      {items.map((x) => {
        const on = x.v === value
        return (
          <button
            key={x.v}
            role="tab"
            aria-selected={on}
            onClick={() => onChange(x.v)}
            className={cx('flex min-w-0 items-center justify-center gap-1.5 rounded-[9px] text-[15px] transition-[background,color,box-shadow] duration-(--dur-1)', on ? 'bg-surface-3 font-semibold text-fg shadow-sh1 dark:bg-surface-2' : 'text-fg-3')}
          >
            <span className="truncate">{x.label}</span>
            {x.n !== undefined && x.n !== null && x.n !== '' && (
              <span className={cx('shrink-0 tabular', x.hot ? 'flex h-5 min-w-5 items-center justify-center rounded-full bg-seal px-1.5 text-[12px] font-semibold text-seal-fg' : 'text-meta font-normal text-fg-3')}>{x.n}</span>
            )}
          </button>
        )
      })}
    </div>
  )
}

// LineTabs：下划线页签（需求状态、设置），可横滑；sticky 时吸在顶栏下面
export function LineTabs<T extends string>({
  value,
  onChange,
  items,
  className,
  sticky,
}: {
  value: T
  onChange: (v: T) => void
  items: { v: T; label: ReactNode; n?: number; tip?: string; drop?: boolean }[]
  className?: string
  sticky?: boolean
}) {
  return (
    <div data-no-edge-back="" role="tablist" className={cx('no-scrollbar flex gap-5 overflow-x-auto border-b border-line px-4', sticky && 'glass sticky top-0 z-20', className)}>
      {items.map((x) => {
        const on = x.v === value
        return (
          <button
            key={x.v}
            role="tab"
            aria-selected={on}
            aria-label={x.tip}
            data-drop={x.drop ? x.v : undefined}
            onClick={(e) => {
              onChange(x.v)
              const parent = e.currentTarget.parentElement
              if (parent) {
                const target = e.currentTarget.offsetLeft - (parent.clientWidth - e.currentTarget.offsetWidth) / 2
                parent.scrollTo({ left: Math.max(0, target), behavior: 'smooth' })
              }
            }}
            className={cx(
              'relative flex h-11 shrink-0 items-center gap-1 text-[16px] whitespace-nowrap transition-colors',
              on ? 'font-semibold text-fg after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:rounded-full after:bg-seal' : 'text-fg-3',
            )}
          >
            {x.label}
            {x.n !== undefined && <span className="text-meta font-normal text-fg-3 tabular">{x.n}</span>}
          </button>
        )
      })}
    </div>
  )
}
