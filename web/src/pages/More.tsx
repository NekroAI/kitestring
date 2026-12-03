import type { ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { ArrowLeftRight, ChevronRight } from 'lucide-react'
import { useProjects, useSecrets } from '../api/queries'
import { useSpaces } from '../api/workspaces'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { useWorkbench } from '../app/inbox'
import { useScope } from '../app/scope'
import { openScopePanel, ScopeGlyph } from '../app/scopeSwitch'
import { globalNav, navCount, scopedNav, useShellInfo, type GlobalKey } from '../app/shellNav'

// 「更多」页（R-510，D-7548）：手机底部导航最后一格，替换原来的下拉菜单。
// 顶部是当前范围卡（可切换），下面两组：当前范围（资源库、用量、项目设置 / 工作空间设置）和全局（凭据、设备、工作空间管理、全部项目、全局设置）；
// 两组的项目和顺序与桌面侧栏一致。页脚是连接状态和版本号。

// 每行左侧的色块图标：有提示的项用对应的语义色，其余用中性底
const tileTone: Record<string, string> = {
  assets: 'bg-wait-soft text-wait',
  usage: 'bg-accent-soft text-accent',
  devices: 'bg-run-soft text-run',
}

function Row({ to, onClick, icon, tone, label, value, current }: { to?: string; onClick?: () => void; icon: ReactNode; tone?: string; label: string; value?: ReactNode; current?: boolean }) {
  const body = (
    <>
      <span className={cx('flex size-[30px] shrink-0 items-center justify-center rounded-chip [&_svg]:size-[17px]', tone ?? 'bg-surface-3 text-fg-2')}>{icon}</span>
      {/* 分隔线从图标右侧开始：画在每行文字区的上沿，第一行不画 */}
      <span className="flex h-[52px] min-w-0 flex-1 items-center gap-2 border-t border-line pr-3 group-first:border-t-0">
        <span className={cx('min-w-0 flex-1 truncate text-[16px]', current ? 'font-medium text-accent' : 'text-fg')}>{label}</span>
        {value != null && <span className="flex min-w-0 shrink items-center gap-1.5 truncate text-meta text-fg-3 tabular">{value}</span>}
        <ChevronRight className="size-4 shrink-0 text-fg-3" />
      </span>
    </>
  )
  const cls = 'press group flex w-full items-center gap-3 pl-3.5 text-left'
  return to ? (
    <Link to={to} aria-current={current ? 'page' : undefined} className={cls}>
      {body}
    </Link>
  ) : (
    <button onClick={onClick} className={cls}>
      {body}
    </button>
  )
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="mt-5">
      <h2 className="mb-2 px-1 text-meta font-medium text-fg-3">{title}</h2>
      <div className="overflow-hidden rounded-card bg-surface shadow-sh1">{children}</div>
    </section>
  )
}

export default function MorePage() {
  const sc = useScope()
  const { counts, connected, version } = useShellInfo()
  const { pathname, search } = useLocation()
  const tab = new URLSearchParams(search).get('tab')
  const projects = useProjects().data?.projects ?? []
  const spaces = useSpaces().data ?? []
  const secrets = useSecrets().data
  const wb = useWorkbench()
  const rest = scopedNav(sc).filter((n) => !n.mobile)
  const online = wb.devices.filter((d) => !d.revoked && d.online)

  // 范围卡的副标题：类型 + 所属工作空间 / 包含几个项目
  const sub =
    sc.scope.kind === 'all'
      ? [t.scope.all, t.spaces.projectCount(projects.length)]
      : sc.scope.kind === 'workspace'
        ? [t.scope.kind.workspace, t.spaces.projectCount(sc.members?.length ?? 0)]
        : [
            t.scope.kind.project,
            ...(() => {
              const id = sc.scope.kind === 'project' ? sc.scope.id : ''
              const names = spaces.filter((w) => w.project_ids.includes(id)).map((w) => w.name)
              return names.length ? [t.scope.inSpaces(names.join('、'))] : []
            })(),
          ]

  const globalValue: Record<GlobalKey, ReactNode> = {
    secrets: secrets?.length || null,
    devices: online.length ? (
      <>
        <span className="size-2 shrink-0 rounded-full bg-run" />
        <span className="truncate">{online.map((d) => d.name).join('、')}</span>
      </>
    ) : null,
    spaces: spaces.length || null,
    projects: projects.length || null,
    settings: null,
  }

  return (
    <div className="mx-auto max-w-xl">
      <h1 className="sr-only">{t.nav.more}</h1>
      {/* 当前范围卡 */}
      <div className="flex items-center gap-3.5 rounded-card bg-surface p-3.5 shadow-sh1">
        <ScopeGlyph kind={sc.scope.kind} id={sc.scope.kind === 'all' ? '' : sc.scope.id} name={sc.name} size="lg" />
        <div className="min-w-0 flex-1">
          <div className="truncate text-[19px] font-semibold text-fg">{sc.name || '…'}</div>
          <div className="mt-0.5 truncate text-meta text-fg-3">{sub.join(t.common.sep)}</div>
        </div>
        <button onClick={openScopePanel} className="press flex h-10 shrink-0 items-center gap-1.5 rounded-full bg-surface-2 px-4 text-[15px] font-medium text-fg hl">
          <ArrowLeftRight className="size-4" />
          {t.scope.switchShort}
        </button>
      </div>

      <Group title={t.nav.scoped}>
        {rest.map((n) => {
          const k = navCount(n.page, counts)
          return (
            <Row
              key={n.page}
              to={sc.to(n.page)}
              icon={<n.icon />}
              tone={tileTone[n.page]}
              label={n.label}
              value={k.n ? <span className="flex h-5 min-w-5 items-center justify-center rounded-full bg-wait px-1.5 text-xs font-semibold text-white dark:text-bg">{k.n > 99 ? '99+' : k.n}</span> : null}
            />
          )
        })}
      </Group>

      <Group title={t.nav.global}>
        {globalNav.map((n) => (
          <Row key={n.key} to={n.to} onClick={n.onClick} icon={<n.icon />} tone={tileTone[n.key]} label={n.label} value={globalValue[n.key]} current={n.active(pathname, tab)} />
        ))}
      </Group>

      <p className="mt-6 flex items-center justify-center gap-1.5 text-meta text-fg-3">
        <span className={cx('size-2 rounded-full', connected ? 'bg-run' : 'animate-pulse bg-danger')} />
        {[connected ? t.conn.live : t.conn.offlineShort, version && t.settings.account.version(version)].filter(Boolean).join(t.common.sep)}
      </p>
    </div>
  )
}
