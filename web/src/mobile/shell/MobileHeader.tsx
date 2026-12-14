import { Search, WifiOff } from 'lucide-react'
import { t } from '../../i18n'
import { cx } from '../../lib/util'
import { useCommand } from '../../app/command'
import { MobileScopeTrigger, openScopePanel } from '../../app/scopeSwitch'

// 移动端顶栏（Mobile V2）：暖纸玻璃质感，参与外壳网格首行（零 sticky 错位），滚动时浮现柔影与细分割线。
export function MobileHeader({ connected, outside, scrolled = false }: { connected: boolean; outside: number; scrolled?: boolean }) {
  const { openPalette } = useCommand()
  return (
    <header
      data-mobile-header=""
      className={cx(
        'glass relative z-20 shrink-0 border-b pt-[var(--mv-safe-t)] pr-[var(--mv-safe-r)] pl-[var(--mv-safe-l)] transition-[border-color,box-shadow] duration-(--dur-1)',
        scrolled ? 'border-line shadow-[0_6px_18px_-14px_rgb(60_40_10/0.26)] dark:shadow-[0_6px_20px_-14px_rgb(0_0_0/0.6)]' : 'border-line/65',
      )}
    >
      <div className="flex h-12 items-center gap-1 pr-1.5 pl-2.5">
        <MobileScopeTrigger className="max-w-[60vw]" />
        <span className="flex-1" />
        {outside > 0 && (
          <button
            type="button"
            onClick={() => openScopePanel({ focusPending: true })}
            aria-label={t.scope.outside(outside)}
            className="press mr-1 flex h-8 min-w-[44px] shrink-0 items-center justify-center rounded-full bg-reply-soft px-2.5 text-[12.5px] font-semibold whitespace-nowrap text-reply tabular"
          >
            {t.scope.outsideChip(outside)}
          </button>
        )}
        {!connected && (
          <span role="status" aria-label={t.conn.offline} className="flex h-9 shrink-0 items-center gap-1 px-1.5 text-xs text-danger">
            <WifiOff className="size-4 animate-pulse" />
            <span className="max-[359px]:hidden">{t.conn.offlineShort}</span>
          </span>
        )}
        <button
          type="button"
          onClick={openPalette}
          aria-label={t.cmd.open}
          className="press flex size-11 shrink-0 items-center justify-center rounded-full text-fg-2"
        >
          <Search className="size-5" />
        </button>
      </div>
    </header>
  )
}
