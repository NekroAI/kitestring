import type { Session } from '../../api/client'
import { useProjects } from '../../api/queries'
import { t } from '../../i18n'
import { colorOf, PALETTE } from '../../lib/projectColor'
import { cx } from '../../lib/util'
import type { ListBadgeKind } from '../../lib/workspaceStatus'
import { Tip } from '../../ui/base'
import { ToolGlyph } from '../../ui/marks'

const ROLE_MONOGRAM: Record<string, string> = {
  pm: '调',
  dev: '开',
  reviewer: '评',
  aide: '助',
  advisor: '顾',
  lite: '轻',
}

const BADGE_STYLE: Record<Exclude<ListBadgeKind, 'none'>, string> = {
  offline: 'bg-wait',
  waiting: 'bg-reply',
  compacting: 'bg-accent',
  running: 'bg-run',
  parked: 'bg-accent/80',
}

const SIZE_CLS = {
  sm: {
    box: 'size-8 rounded-[9px] text-[14px]',
    toolWrap: 'size-[17px] -bottom-1 -left-1',
    toolIcon: 'size-[11px]',
    dot: 'size-2.5 -top-0.5 -right-0.5',
  },
  md: {
    box: 'size-[38px] rounded-[10px] text-[15.5px]',
    toolWrap: 'size-[19px] -bottom-1 -left-1',
    toolIcon: 'size-3',
    dot: 'size-2.5 -top-0.5 -right-0.5',
  },
} as const

// SessionProjectAvatar：列表、对话顶栏与详情抽屉共用的项目方印头像。
// 直接复用纸鸢左侧项目切换器（ScopePanel / Seal）的同源项目印色板与首字体系：
// - 有所属项目时：铺项目方印渐变（kitestring=朱砂 K、vault=绀紫 V、rollcall-squad=赭金 R…），有身份时字标取身份中文单字（调/开/评/助）；
// - 无所属项目时：退为宣纸中性方印（有身份取身份字，无身份显示工具图标）；
// - 左下角柔和圆标标注运行工具（Antigravity / Codex / Claude / DSH），右上角显示实时状态点。
export function SessionProjectAvatar({
  s,
  size = 'md',
  badge = 'none',
  ringSurface = 'sidebar',
  dimmed = false,
  className,
}: {
  s: Pick<Session, 'project_id' | 'project_name' | 'role' | 'tool' | 'cwd'>
  size?: keyof typeof SIZE_CLS
  badge?: ListBadgeKind
  ringSurface?: 'sidebar' | 'canvas'
  dimmed?: boolean
  className?: string
}) {
  const projects = useProjects().data?.projects ?? []
  const project = s.project_id ? projects.find((p) => p.id === s.project_id) : undefined
  const projectName = (project?.name || s.project_name || '').trim()
  const hasProject = Boolean(s.project_id || projectName)
  const colorKey = hasProject ? colorOf(project, s.project_id || projectName) : null
  const gradStyle = colorKey
    ? { backgroundImage: `linear-gradient(145deg, ${PALETTE[colorKey][0]}, ${PALETTE[colorKey][1]})` }
    : undefined

  const roleChar = s.role ? ROLE_MONOGRAM[s.role] : ''
  const projChar = projectName ? ([...projectName][0] ?? '').toUpperCase() : ''
  const glyphChar = roleChar || projChar
  const sz = SIZE_CLS[size]

  const tip = [
    projectName || t.session.noProject,
    s.role ? (t.role[s.role] ?? s.role) : '',
    t.tool[s.tool] ?? s.tool,
  ]
    .filter(Boolean)
    .join(t.common.sep)

  return (
    <Tip content={tip}>
      <span
        aria-label={tip}
        data-ws-project-avatar={colorKey || 'none'}
        data-ws-role-avatar={s.role || 'none'}
        style={gradStyle}
        className={cx(
          'relative inline-flex shrink-0 items-center justify-center select-none transition-opacity',
          sz.box,
          colorKey
            ? cx('seal font-display font-semibold text-white uppercase', colorKey === 'ink' && 'seal-ink')
            : 'seal-paper border border-line/85 text-fg-2 dark:border-line-strong/55',
          dimmed && 'opacity-75 saturate-[0.75]',
          className,
        )}
      >
        {glyphChar ? (
          <span className={cx('leading-none', !colorKey && 'font-display font-semibold text-fg-2')}>
            {glyphChar}
          </span>
        ) : (
          <ToolGlyph tool={s.tool} className={cx(size === 'sm' ? 'size-4' : 'size-[17px]', s.tool !== 'claude' && 'text-fg')} />
        )}

        {/* 有字标时，左下角增大到 19px 清晰圆标展示 Harness 图标，一目了然 */}
        {glyphChar && (
          <span
            aria-hidden
            data-ws-avatar-tool={s.tool}
            className={cx(
              'absolute flex items-center justify-center rounded-full border border-line-strong/80 shadow-xs dark:border-line-strong/80',
              sz.toolWrap,
              ringSurface === 'canvas'
                ? 'bg-[var(--ws-raised,var(--surface))]'
                : 'bg-[var(--ws-raised,var(--surface))]',
            )}
          >
            <ToolGlyph tool={s.tool} className={cx(sz.toolIcon, s.tool !== 'claude' && 'text-fg')} />
          </span>
        )}

        {badge !== 'none' && (
          <span
            aria-hidden
            data-ws-badge={badge}
            className={cx(
              'absolute rounded-full ring-2',
              sz.dot,
              ringSurface === 'canvas' ? 'ring-[var(--ws-canvas-solid,var(--surface))]' : 'ring-[var(--ws-sidebar-solid,var(--surface))]',
              BADGE_STYLE[badge],
              badge === 'running' && 'ws-work-ring',
            )}
          />
        )}
      </span>
    </Tip>
  )
}
