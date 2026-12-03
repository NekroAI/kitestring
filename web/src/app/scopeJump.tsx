import { useLocation, useNavigate } from 'react-router'
import { ArrowRightLeft } from 'lucide-react'
import { t } from '../i18n'
import { cx } from '../lib/util'
import { switchScopePath } from '../lib/scope'
import { ProjGlyph } from '../ui/refmark'
import { useScope } from './scope'

// 抽屉标明所属项目（R-510）：需求、决策、会话、计划、审批抽屉不受范围限制，在哪个范围都能打开；
// 当前范围不含这个项目时给「切到该项目」：留在同一页、抽屉照开，只换范围（全局页面回到该项目的工作台）。

// ScopeJump：只有按钮。项目名在抽屉别处已写过时用它（如需求抽屉的项目胶囊），不重复写名字（设计原则第 5 条）。
export function ScopeJump({ projectId, className }: { projectId?: string | null; className?: string }) {
  const sc = useScope()
  const nav = useNavigate()
  const { pathname, search } = useLocation()
  if (!projectId || sc.inScope(projectId)) return null
  return (
    <button
      type="button"
      data-scope-jump
      onClick={() => nav(switchScopePath(pathname, search, { kind: 'project', id: projectId }))}
      className={cx('inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-xs font-medium whitespace-nowrap text-accent transition hover:bg-accent-soft', className)}
    >
      <ArrowRightLeft className="size-3.5" />
      {t.scope.jump}
    </button>
  )
}

// ProjectMark：项目名 + 范围外时的「切到该项目」。没有项目时写「无项目」。
export function ProjectMark({ projectId, projectName, className }: { projectId?: string | null; projectName?: string | null; className?: string }) {
  return (
    <span data-project-mark className={cx('inline-flex min-w-0 items-center gap-1 text-fg-3', className)}>
      <ProjGlyph />
      <span className="min-w-0 truncate">{projectName || t.reqs.noProject}</span>
      <ScopeJump projectId={projectId} />
    </span>
  )
}
