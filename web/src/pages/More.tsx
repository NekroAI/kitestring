import type { ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { ChevronRight } from 'lucide-react'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { useWorkbench } from '../app/inbox'
import { useScope } from '../app/scope'
import { Num } from '../app/scopeSwitch'
import { globalNav, navCount, scopedNav, useShellInfo } from '../app/shellNav'
import { MoreChannels } from '../app/discuss/side'

// 「更多」页（R-510，R-520 方向 C）：手机底部导航最后一格。当前空间在顶栏标题位（点开空间切换），这里不再重复。
// 两组：当前空间（资源库、用量、项目设置 / 工作空间设置）是一张列表卡；全局（凭据、设备、设置）是三个等宽小格，和桌面侧栏的层级一致。
// 全部项目、工作空间管理收进空间切换。页脚在断线时显示红色断线提示，连接正常时只显示版本号（D-7878）。

function Row({ to, icon, label, value }: { to: string; icon: ReactNode; label: string; value?: ReactNode }) {
  return (
    <Link to={to} className="press group flex w-full items-center gap-3.5 pl-4 text-left">
      <span className="flex shrink-0 text-fg-3 dark:text-fg-2 [&_svg]:size-[19px]">{icon}</span>
      {/* 分隔线从图标右侧开始：画在每行文字区的上沿，第一行不画 */}
      <span className="flex h-[54px] min-w-0 flex-1 items-center gap-2 border-t border-line pr-3.5 group-first:border-t-0">
        <span className="min-w-0 flex-1 truncate text-[16px] text-fg">{label}</span>
        {value}
        <ChevronRight className="size-4 shrink-0 text-fg-3/70 dark:text-fg-3" />
      </span>
    </Link>
  )
}

const Head = ({ children }: { children: ReactNode }) => <h2 className="mx-1 mt-6 mb-2.5 text-[11.5px] font-normal tracking-[0.28em] text-fg-3/80 first:mt-1 dark:text-fg-3">{children}</h2>

export default function MorePage() {
  const sc = useScope()
  const { counts, connected, version } = useShellInfo()
  const { pathname, search } = useLocation()
  const tab = new URLSearchParams(search).get('tab')
  const wb = useWorkbench()
  const rest = scopedNav(sc).filter((n) => !n.mobile)
  const online = wb.devices.filter((d) => !d.revoked && d.online).length

  return (
    <div className="mx-auto max-w-xl">
      <h1 className="sr-only">{t.nav.more}</h1>
      {/* 讨论（R-556）：进行中的讨论放在最上面一组 */}
      <MoreChannels Head={Head} />
      <Head>{t.nav.scoped}</Head>
      <div className="overflow-hidden rounded-card bg-surface shadow-sh1">
        {rest.map((n) => {
          const k = navCount(n.page, counts)
          return <Row key={n.page} to={sc.to(n.page)} icon={<n.icon />} label={n.label} value={<Num n={k.n} tone={k.tone} className="text-[13px]" />} />
        })}
      </div>

      <Head>{t.nav.global}</Head>
      <div className="grid grid-cols-3 gap-2.5">
        {globalNav.map((n) => {
          const active = n.active(pathname, tab)
          return (
            <Link
              key={n.key}
              to={n.to}
              aria-current={active ? 'page' : undefined}
              className={cx('press relative flex h-[92px] flex-col items-center gap-2 rounded-card bg-surface pt-5 text-[14px] shadow-sh1 [&_svg]:size-[21px]', active ? 'font-semibold text-fg' : 'text-fg-2 [&_svg]:text-fg-3 dark:[&_svg]:text-fg-2')}
            >
              <n.icon />
              {n.label}
              {n.key === 'devices' && online > 0 && (
                <span className="absolute bottom-2.5 flex items-center gap-1 text-[11px] text-run tabular">
                  <span className="size-1.5 rounded-full bg-run" />
                  {t.nav.devicesOnline(online)}
                </span>
              )}
            </Link>
          )
        })}
      </div>

      {(!connected || version) && (
        <p className="mt-6 flex items-center justify-center gap-1.5 text-meta text-fg-3">
          {!connected && (
            <span role="status" className="inline-flex items-center gap-1.5 text-danger">
              <span className="size-1.5 animate-pulse rounded-full bg-danger" />
              {t.conn.offlineShort}
            </span>
          )}
          {!connected && version && <span aria-hidden>·</span>}
          {version && <span>{t.settings.account.version(version)}</span>}
        </p>
      )}
    </div>
  )
}
