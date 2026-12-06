import { useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { t } from '../i18n'
import { watchUpdate } from '../lib/update'

// 有新版本提示（R-630）：部署后已打开的页面（所有者页、访客页、主屏应用）不用自己想起来刷新。只提示，点了才刷新。
export function UpdateBanner() {
  const [fresh, setFresh] = useState(false)
  useEffect(() => watchUpdate(() => setFresh(true)), [])
  if (!fresh) return null
  return (
    <div role="status" data-update-banner="" className="pointer-events-none fixed inset-x-0 top-0 z-[80] flex justify-center px-4 pt-[calc(env(safe-area-inset-top)+10px)]">
      <button
        type="button"
        onClick={() => window.location.reload()}
        className="pointer-events-auto flex items-center gap-2 rounded-full border border-line-strong bg-surface px-4 py-2 text-sm font-medium text-fg shadow-lg"
      >
        <RefreshCw className="size-4 text-accent" />
        <span>{t.update.ready}</span>
        <span className="rounded-full bg-accent px-2.5 py-0.5 text-xs text-white">{t.update.reload}</span>
      </button>
    </div>
  )
}
