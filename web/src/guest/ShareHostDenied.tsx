import { useEffect } from 'react'
import { Ban } from 'lucide-react'
import { t } from '../i18n'
import { Logo } from '../app/Shell'

// 分享地址（R-622）上打开根路径或所有者页面时显示的页面：不出现登录页和所有者界面，不调接口，
// 也不说明这是谁的 Hub，只说链接不能用，样式和访客页的「无法查看」一致。
export default function ShareHostDenied() {
  useEffect(() => {
    document.title = t.app.name
    const m = document.createElement('meta')
    m.name = 'robots'
    m.content = 'noindex, nofollow'
    document.head.appendChild(m)
    return () => m.remove()
  }, [])
  return (
    <div className="flex min-h-dvh flex-col bg-bg" data-share-host-denied="">
      <header className="sticky top-0 z-30 flex h-12 shrink-0 items-center gap-2 border-b border-line bg-bg/90 px-3 backdrop-blur sm:px-5">
        <Logo className="size-[22px] shrink-0" />
        <span className="truncate font-display text-[16px] tracking-[0.02em] text-fg">{t.app.name}</span>
      </header>
      <div className="grid flex-1 place-items-center px-4 py-10">
        <div className="grid w-full max-w-[360px] justify-items-center gap-3 rounded-[14px] border border-line bg-surface px-6 py-8 text-center shadow-[0_1px_2px_rgb(70_50_18/0.05)]">
          <Ban className="size-8 text-fg-3" aria-hidden />
          <h1 className="font-display text-[20px] text-fg">{t.guest.shareHostTitle}</h1>
          <p className="text-[13px] text-fg-3">{t.guest.shareHostHint}</p>
        </div>
      </div>
    </div>
  )
}
