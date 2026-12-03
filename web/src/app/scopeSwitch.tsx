import { useEffect, useMemo, useState } from 'react'
import { useLocation, useNavigate } from 'react-router'
import { ChevronsUpDown, Globe, Layers, Pin, PinOff, Plus, Search } from 'lucide-react'
import { useProjects } from '../api/queries'
import { spaceCount, usePinAction, useSpaces } from '../api/workspaces'
import type { Project } from '../api/client'
import { t } from '../i18n'
import { recentProjects, sameScope, searchProjects, switchScopePath, type Scope } from '../lib/scope'
import { cx } from '../lib/util'
import { Badge, Input, Tip } from '../ui/base'
import { Menu, Modal, type MenuItem } from '../ui/overlay'
import { ProjGlyph } from '../ui/refmark'
import { useScope } from './scope'

// 范围切换（R-510）：桌面在侧栏左下角，手机在顶栏标题位置。
// 列出全部、最近活跃的 5 个项目（可置顶）、我的工作空间，最后一项「查看全部项目…」打开完整列表（可搜索，含隐藏项目）。
// 每项带待处理角标；单个项目的计数由「待处理」条目按项目分组算出（byProject）。

export function PendCount({ n, className }: { n: number; className?: string }) {
  if (!n) return null
  return <span className={cx('flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-seal px-1 text-[11px] leading-none font-semibold text-seal-fg tabular', className)}>{n > 99 ? '99+' : n}</span>
}

// 打开「全部项目」列表：侧栏、手机「更多」、⌘K 都用同一个事件
export const openAllProjects = () => window.dispatchEvent(new CustomEvent('ks:all-projects'))

// 置顶的项目（存在项目上，R-510）：按置顶时间先后
function pinsOf(list: Project[] | undefined): string[] {
  return (list ?? [])
    .filter((p) => p.pinned)
    .sort((a, b) => (a.pinned_at ?? '').localeCompare(b.pinned_at ?? ''))
    .map((p) => p.id)
}

export function useGoScope() {
  const nav = useNavigate()
  const { pathname, search } = useLocation()
  return (to: Scope) => nav(switchScopePath(pathname, search, to))
}

export function ScopeSwitch({ byProject, total, outside: others, compact, className }: { byProject: Map<string, number>; total: number; outside: number; compact?: boolean; className?: string }) {
  const { scope, name } = useScope()
  const projects = useProjects()
  const spaces = useSpaces()
  const pins = pinsOf(projects.data?.projects)
  const go = useGoScope()
  const nav = useNavigate()
  const list = projects.data?.projects ?? []
  const recent = recentProjects(list, pins, 5, scope.kind === 'project' ? scope.id : undefined)
  const items: MenuItem[] = [
    { label: t.scope.all, icon: <Globe />, checked: scope.kind === 'all', trailing: <PendCount n={total} />, onSelect: () => go({ kind: 'all' }) },
    { type: 'label', label: t.scope.recent },
    ...recent.map(
      (p): MenuItem => ({
        label: p.name,
        icon: pins.includes(p.id) ? <Pin /> : <ProjGlyph />,
        checked: sameScope(scope, { kind: 'project', id: p.id }),
        trailing: <PendCount n={byProject.get(p.id) ?? 0} />,
        onSelect: () => go({ kind: 'project', id: p.id }),
      }),
    ),
    { type: 'label', label: t.scope.spaces },
    ...((spaces.data ?? []).length
      ? (spaces.data ?? []).map(
          (w): MenuItem => ({
            label: w.name,
            icon: <Layers />,
            checked: sameScope(scope, { kind: 'workspace', id: w.id }),
            trailing: <PendCount n={spaceCount(w, byProject)} />,
            onSelect: () => go({ kind: 'workspace', id: w.id }),
          }),
        )
      : [{ label: t.spaces.create, icon: <Plus />, onSelect: () => nav('/workspaces') } as MenuItem]),
    { type: 'separator' },
    { label: t.scope.viewAll, icon: <Search />, onSelect: openAllProjects },
  ]
  const icon = scope.kind === 'all' ? <Globe className="size-4 shrink-0 text-fg-3" /> : scope.kind === 'workspace' ? <Layers className="size-4 shrink-0 text-fg-3" /> : <ProjGlyph className="size-4 shrink-0" />
  return (
    <Menu
      align="start"
      width="min-w-[240px] max-w-[300px]"
      items={items}
      trigger={
        compact ? (
          <button aria-label={t.scope.switch} className={cx('relative flex size-10 items-center justify-center rounded-lg text-fg-2 transition hover:bg-hover', className)}>
            {icon}
            {others > 0 && <span className="absolute top-1.5 right-1.5 size-2 rounded-full bg-seal" />}
          </button>
        ) : (
          <button aria-label={t.scope.switch} className={cx('flex h-10 min-w-0 items-center gap-2 rounded-lg px-2.5 text-left transition hover:bg-hover', className)}>
            {icon}
            <span className="min-w-0 flex-1 truncate font-display text-[15px] font-semibold text-fg">{name || '…'}</span>
            {/* 当前范围以外的待处理：切换按钮上标出，不用打开菜单就能看到 */}
            {others > 0 && (
              <Tip content={t.scope.outside(others)}>
                <span className="size-2 shrink-0 rounded-full bg-seal" aria-label={t.scope.outside(others)} />
              </Tip>
            )}
            <ChevronsUpDown className="size-4 shrink-0 text-fg-3" />
          </button>
        )
      }
    />
  )
}

// AllProjects：「查看全部项目」完整列表，可搜索、含隐藏项目，每项可置顶。
export function AllProjects({ byProject }: { byProject: Map<string, number> }) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const projects = useProjects()
  const pins = pinsOf(projects.data?.projects)
  const setPin = usePinAction()
  const { scope } = useScope()
  const go = useGoScope()
  useEffect(() => {
    const on = () => {
      setQ('')
      setOpen(true)
    }
    window.addEventListener('ks:all-projects', on)
    return () => window.removeEventListener('ks:all-projects', on)
  }, [])
  const list = useMemo(() => searchProjects(projects.data?.projects ?? [], q), [projects.data, q])
  return (
    <Modal open={open} onClose={() => setOpen(false)} title={t.nav.allProjects}>
      <div className="pb-4">
        <Input autoFocus value={q} placeholder={t.scope.search} onChange={(e) => setQ(e.target.value)} />
        <div className="mt-2 -mx-2">
          {list.length ? (
            list.map((p) => {
              const pinned = pins.includes(p.id)
              const cur = sameScope(scope, { kind: 'project', id: p.id })
              return (
                <div key={p.id} className={cx('group flex items-center gap-2 rounded-lg px-2 py-1.5', cur ? 'bg-hover' : 'hover:bg-hover/60')}>
                  <button
                    className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
                    onClick={() => {
                      setOpen(false)
                      go({ kind: 'project', id: p.id })
                    }}
                  >
                    <ProjGlyph className="size-4 shrink-0" />
                    <span className="min-w-0 flex-1">
                      <span className="flex items-center gap-1.5">
                        <span className={cx('truncate text-sm', p.hidden ? 'text-fg-3' : 'text-fg')}>{p.name}</span>
                        {p.hidden && <Badge tone="neutral">{t.scope.hidden}</Badge>}
                        {cur && <Badge tone="accent">{t.scope.current}</Badge>}
                      </span>
                      {p.remote && <span className="block truncate font-mono text-xs text-fg-3">{p.remote}</span>}
                    </span>
                    <PendCount n={byProject.get(p.id) ?? 0} />
                  </button>
                  <Tip content={pinned ? t.scope.unpin : t.scope.pin}>
                    <button
                      aria-label={pinned ? t.scope.unpin : t.scope.pin}
                      onClick={() => void setPin(p.id, !pinned)}
                      className={cx('flex size-8 shrink-0 items-center justify-center rounded-lg transition hover:bg-hover', pinned ? 'text-accent' : 'text-fg-3 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 max-lg:opacity-100')}
                    >
                      {pinned ? <PinOff className="size-4" /> : <Pin className="size-4" />}
                    </button>
                  </Tip>
                </div>
              )
            })
          ) : (
            <p className="px-2 py-3 text-sm text-fg-3">{(projects.data?.projects ?? []).length ? t.scope.noMatch : t.scope.noProjects}</p>
          )}
        </div>
      </div>
    </Modal>
  )
}
