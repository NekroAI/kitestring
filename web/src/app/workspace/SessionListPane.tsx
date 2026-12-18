import { useMemo, useRef, useState } from 'react'
import { Link } from 'react-router'
import {
  ArrowLeftRight,
  ChevronDown,
  ChevronRight,
  FolderKanban,
  Globe,
  ListFilter,
  MoreHorizontal,
  Pin,
  Plus,
  Search,
  X,
} from 'lucide-react'
import type { Device, Session } from '../../api/client'
import { t } from '../../i18n'
import type { Scope } from '../../lib/scope'
import { cx, formatAbsDate, useNow, usePref } from '../../lib/util'
import {
  baseSessionName,
  disambiguateSessionNames,
  effectiveInteractionTime,
  EMPTY_WORKSPACE_FILTER,
  groupSessionsByProject,
  isDeviceOfflineCap,
  matchesWorkspaceFilter,
  sessionHasDirectPending,
  sessionUnreadCount,
  splitAndSortWorkspaceSessions,
  teamCommsHref,
  threadHref,
  type WorkspaceFilter,
} from '../../lib/workspace'
import { Input, Tip } from '../../ui/base'
import { Ctx } from '../../ui/contextMenu'
import { displayState, StatusDot } from '../../ui/marks'
import { Menu } from '../../ui/overlay'
import { useSessionMenu } from '../menus'
import { WsButton, WsIconButton, WsToolBox } from './wsControls'

// 统一会话工作区左栏列表（R-905 §2 / §3 / §9.1 / §9.2）：
// - 置顶在前、最近在后，置顶不在最近重复出现；支持按项目分组；历史默认收起可展开；
// - 行高约 68px，预留右侧更多按钮位置避免悬停位移；支持原生 <Link>（Cmd/Ctrl+点击、中键、复制链接）与右键菜单；
// - 未读与直接待办用不同形态清晰区分，长标题不挤掉未读数和时间；底部提供团队记录与未送达异常入口。

function shortListTime(iso: string, now: number): string {
  if (!iso) return ''
  const ms = Date.parse(iso)
  if (Number.isNaN(ms)) return ''
  const d = new Date(ms)
  const cur = new Date(now)
  if (d.toDateString() === cur.toDateString()) {
    return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', hour12: false })
  }
  return formatAbsDate(ms)
}

const TOOL_OPTS = ['agy', 'codex', 'claude', 'dsh'] as const
const ROLE_OPTS = ['pm', 'aide', 'dev', 'reviewer', 'advisor', 'none'] as const
const STATUS_OPTS = ['pending', 'running', 'parked', 'idle', 'offline', 'ended'] as const

function SessionRowItem({
  s,
  href,
  active,
  multi,
  disambig,
  now,
  onSelect,
  onOpenDetail,
}: {
  s: Session
  href: string
  active: boolean
  multi: boolean
  disambig: string
  now: number
  onSelect: (key: string) => void
  onOpenDetail: (key: string) => void
}) {
  const buildMenu = useSessionMenu()
  const items = buildMenu(s)
  const title = baseSessionName(s)
  const pending = sessionHasDirectPending(s)
  const unread = sessionUnreadCount(s)
  const ds = displayState(s)
  const isRunning = ds === 'running' || ds === 'background'
  const isParked = ds === 'parked'
  const isOfflineDev = isDeviceOfflineCap(s) || ds === 'lost' || ds === 'offline'
  const when = shortListTime(effectiveInteractionTime(s), now)
  const preview = (s.last_preview || s.digest_done || s.last_prompt || s.summary || '').trim().replace(/\s+/g, ' ')
  const statusFallback = isOfflineDev && isDeviceOfflineCap(s) ? t.ws.deviceOffline : (t.turns.st[ds] ?? t.state[ds] ?? ds)

  return (
    <Ctx items={items} flat className="block">
      <div
        data-ws-row={s.key}
        data-active={active ? '1' : undefined}
        className={cx(
          'group/row relative rounded-none transition-colors duration-100',
          active
            ? "bg-accent-soft/85 before:absolute before:inset-y-0 before:left-0 before:w-[3px] before:rounded-none before:bg-accent before:content-['']"
            : 'hover:bg-hover/65',
        )}
      >
        <Link
          to={href}
          aria-current={active ? 'true' : undefined}
          onClick={(e) => {
            // 保留浏览器原生 Cmd/Ctrl+点击、Shift+点击、中键新开标签页行为（R-905 §1）
            if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return
            e.preventDefault()
            onSelect(s.key)
          }}
          className="flex min-h-[64px] w-full min-w-0 items-center gap-3 rounded-none py-2 pr-10 pl-3.5 text-left outline-none focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:ring-inset max-sm:pr-12"
        >
          <WsToolBox
            tool={s.tool}
            size="ctrl"
            badge={
              isRunning ? (
                <span aria-hidden data-ws-badge="running" className="absolute -right-0.5 -bottom-0.5 size-2 rounded-full bg-run ring-2 ring-surface" />
              ) : isParked ? (
                <span aria-hidden data-ws-badge="parked" className="absolute -right-0.5 -bottom-0.5 size-2 rounded-full bg-accent ring-2 ring-surface" />
              ) : isOfflineDev ? (
                <span aria-hidden data-ws-badge="offline" className="absolute -right-0.5 -bottom-0.5 size-2 rounded-full bg-wait ring-2 ring-surface" />
              ) : null
            }
          />

          <div className="flex min-w-0 flex-1 flex-col gap-1">
            {/* 第一行：标题 + 消歧 + 时间（时间永不被挤掉） */}
            <div className="flex min-w-0 items-baseline gap-1.5">
              <span className={cx('min-w-0 flex-1 truncate text-[14px] leading-5', active || unread > 0 || pending ? 'font-semibold text-fg' : 'font-medium text-fg')}>
                {title}
                {disambig && (
                  <span className={cx('ml-1 text-[12px] font-normal', active ? 'text-fg-2' : 'text-fg-3')}>({disambig})</span>
                )}
              </span>
              {s.workspace_pinned && <Pin aria-hidden className="size-3 shrink-0 text-accent" />}
              <span className={cx('shrink-0 text-[11.5px] tabular', active ? 'text-fg-2' : 'text-fg-3')}>{when}</span>
            </div>

            {/* 第二行让给消息摘要；未分组跨项目时仅保留项目前缀，分组内不重复项目名（R-905 §10） */}
            <div className="flex min-w-0 items-center gap-1.5">
              <span className={cx('min-w-0 flex-1 truncate text-[12.5px] leading-[18px]', active ? 'text-fg-2' : 'text-fg-3')}>
                {multi && s.project_name && <span className={cx('font-medium', active ? 'text-fg' : 'text-fg-2')}>{s.project_name}</span>}
                {multi && s.project_name && preview && <span className="mx-1 opacity-70">·</span>}
                {preview || (
                  <span className="inline-flex items-center gap-1">
                    <StatusDot state={ds} />
                    {statusFallback}
                  </span>
                )}
              </span>

              {pending && (
                <span
                  data-ws-tag=""
                  aria-label={t.ws.pendingLabel}
                  className="inline-flex h-5 shrink-0 items-center rounded-[4px] bg-reply px-1.5 text-[11px] leading-[18px] font-semibold text-seal-fg dark:bg-reply-soft dark:text-reply dark:ring-1 dark:ring-inset dark:ring-reply/35"
                >
                  {t.ws.pendingLabel}
                </span>
              )}
              {!pending && unread > 0 && (
                <span
                  aria-label={t.ws.unreadLabel(unread)}
                  className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-accent px-1.5 text-[11px] font-semibold text-accent-fg tabular"
                >
                  {unread > 99 ? '99+' : unread}
                </span>
              )}
            </div>
          </div>
        </Link>

        {/* 预留右侧位置：悬停或聚焦不引起文字位移，触屏常显；可见 32/8 与 44×44 触控分离（R-905 §11.1） */}
        <div
          className="absolute top-1/2 right-1 -translate-y-1/2 opacity-0 transition-opacity duration-100 group-focus-within/row:opacity-100 group-hover/row:opacity-100 max-sm:right-0.5 pointer-coarse:right-0.5 pointer-coarse:opacity-100"
          onClick={(e) => e.stopPropagation()}
        >
          <Menu
            align="end"
            width="min-w-[200px]"
            trigger={
              <WsIconButton
                size="ctrl"
                variant="ghost"
                aria-label={t.turns.menu}
                data-ws-row-more={s.key}
              >
                <MoreHorizontal />
              </WsIconButton>
            }
            items={[
              { label: t.menu.openSession, onSelect: () => onOpenDetail(s.key) },
              ...items.filter((x) => x.type !== 'label' && !(x.type !== 'separator' && x.type !== 'sub' && x.label === t.menu.openSession)),
            ]}
          />
        </div>
      </div>
    </Ctx>
  )
}

export function SessionListPane({
  sessions,
  devices,
  scope,
  scopeName,
  members,
  activeKey,
  unsentCount,
  mobile,
  onSelect,
  onOpenDetail,
  onNewSession,
  onSwitchAllSpaces,
  className,
}: {
  sessions: readonly Session[]
  devices: readonly Device[]
  scope: Scope
  scopeName?: string
  members?: readonly string[]
  activeKey: string | null
  unsentCount: number
  mobile?: boolean
  onSelect: (key: string) => void
  onOpenDetail: (key: string) => void
  onNewSession: () => void
  onSwitchAllSpaces: () => void
  className?: string
}) {
  const now = useNow()
  const [filter, setFilter] = useState<WorkspaceFilter>(EMPTY_WORKSPACE_FILTER)
  const [filtersOpen, setFiltersOpen] = useState(false)
  const [grouped, setGrouped] = usePref('ks.ws.groupByProject', false)
  const [historyOpen, setHistoryOpen] = useState(false)
  const listRef = useRef<HTMLDivElement>(null)

  const multi = scope.kind !== 'project'
  const disambig = useMemo(() => disambiguateSessionNames(sessions), [sessions])

  const activeFilterCount =
    Number(!!filter.device) + Number(!!filter.tool) + Number(!!filter.role) + Number(!!filter.status)
  const hasAnyFilter = !!filter.q.trim() || activeFilterCount > 0

  const filtered = useMemo(
    () =>
      sessions.filter((s) =>
        matchesWorkspaceFilter(s, filter, s.role ? t.role[s.role] : ''),
      ),
    [sessions, filter],
  )

  const { pinned, recent, history } = useMemo(
    () => splitAndSortWorkspaceSessions(filtered),
    [filtered],
  )

  const recentGroups = useMemo(() => (grouped && multi ? groupSessionsByProject(recent) : null), [grouped, multi, recent])
  const liveDevices = useMemo(() => devices.filter((d) => !d.revoked), [devices])

  // 当筛选明确选了「已结束」或搜索关键词只命中历史会话时自动展开历史区
  const showHistory = historyOpen || filter.status === 'ended' || (!!filter.q.trim() && pinned.length === 0 && recent.length === 0 && history.length > 0)

  const renderRow = (s: Session) => (
    <SessionRowItem
      key={s.key}
      s={s}
      href={threadHref(scope, s.key, { projectId: s.project_id, members })}
      active={s.key === activeKey}
      multi={multi && !grouped}
      disambig={disambig.get(s.key) ?? ''}
      now={now}
      onSelect={onSelect}
      onOpenDetail={onOpenDetail}
    />
  )

  const selectCls =
    'h-9 min-w-0 rounded-[8px] border border-line bg-surface px-2.5 text-[12.5px] text-fg-2 outline-none focus:border-accent'

  return (
    <aside
      data-ws-list=""
      aria-label={t.ws.title}
      className={cx('flex min-h-0 flex-col bg-surface', !mobile && 'border-r border-line', className)}
    >
      {/* 顶栏（52px 与对话顶栏平齐）：标题 + 按项目分组 + 新建会话 */}
      <div className="flex h-[52px] shrink-0 items-center gap-1 border-b border-line px-3.5 max-sm:gap-0 max-sm:pr-2">
        <h1 className="min-w-0 flex-1 truncate font-display text-[17px] font-bold tracking-wide text-fg">{t.ws.title}</h1>
        {multi && (
          <Tip content={grouped ? t.ws.flatList : t.ws.groupByProject}>
            <WsIconButton
              size="ctrl"
              variant={grouped ? 'active' : 'ghost'}
              aria-label={grouped ? t.ws.flatList : t.ws.groupByProject}
              aria-pressed={grouped}
              onClick={() => setGrouped(!grouped)}
              data-ws-group-toggle=""
            >
              <FolderKanban />
            </WsIconButton>
          </Tip>
        )}
        <Tip content={t.ws.newSession}>
          <WsIconButton
            size="ctrl"
            variant="soft"
            aria-label={t.ws.newSession}
            onClick={onNewSession}
            data-ws-new-session=""
          >
            <Plus />
          </WsIconButton>
        </Tip>
      </div>

      {/* 空间提示条：显式项目/工作空间范围下可一键切到全部授权项目 */}
      {scope.kind !== 'all' && (
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-line/70 bg-surface-2/60 px-3.5 py-1.5 text-[12px] text-fg-2">
          <span className="min-w-0 truncate">{scopeName ? t.ws.scopeNotice(scopeName) : ''}</span>
          <button
            type="button"
            onClick={onSwitchAllSpaces}
            className="inline-flex shrink-0 items-center gap-1 font-medium text-accent hover:underline"
          >
            <Globe className="size-3" />
            {t.ws.allSpaces}
          </button>
        </div>
      )}

      {/* 搜索与筛选（高 36 / 圆角 8 对齐，触控热区分离无重叠，R-905 §11.1） */}
      <div className="shrink-0 border-b border-line/80 px-3 py-2">
        <div className="flex items-center gap-2 max-sm:gap-1">
          <label className="relative flex min-w-0 flex-1 items-center max-sm:min-h-[44px] pointer-coarse:min-h-[44px]">
            <Search aria-hidden className="pointer-events-none absolute left-2.5 size-4 text-fg-3" />
            <Input
              value={filter.q}
              onChange={(e) => setFilter((f) => ({ ...f, q: e.target.value }))}
              placeholder={t.ws.searchPlaceholder}
              aria-label={t.ws.searchPlaceholder}
              className="!h-9 rounded-[8px] pr-8 pl-9 text-[13px] shadow-none"
              data-ws-search=""
            />
            {filter.q && (
              <WsIconButton
                size="inline"
                variant="ghost"
                aria-label={t.ws.filterClear}
                onClick={() => setFilter((f) => ({ ...f, q: '' }))}
                className="absolute right-1.5 max-sm:right-0"
              >
                <X />
              </WsIconButton>
            )}
          </label>
          <WsIconButton
            size="search"
            variant={filtersOpen || activeFilterCount > 0 ? 'active' : 'outline'}
            aria-label={t.ws.filterStatus}
            aria-expanded={filtersOpen}
            onClick={() => setFiltersOpen((v) => !v)}
            data-ws-filter-toggle=""
          >
            <ListFilter />
            {activeFilterCount > 0 && (
              <span className="absolute top-1.5 right-1.5 size-1.5 rounded-full bg-accent" />
            )}
          </WsIconButton>
        </div>

        {filtersOpen && (
          <div className="mt-2 grid grid-cols-2 gap-1.5" data-ws-filters="">
            <select
              aria-label={t.ws.filterDevice}
              value={filter.device}
              onChange={(e) => setFilter((f) => ({ ...f, device: e.target.value }))}
              className={selectCls}
            >
              <option value="">{`${t.ws.filterDevice}：${t.ws.filterAny}`}</option>
              {liveDevices.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.name}
                </option>
              ))}
            </select>
            <select
              aria-label={t.ws.filterTool}
              value={filter.tool}
              onChange={(e) => setFilter((f) => ({ ...f, tool: e.target.value }))}
              className={selectCls}
            >
              <option value="">{`${t.ws.filterTool}：${t.ws.filterAny}`}</option>
              {TOOL_OPTS.map((k) => (
                <option key={k} value={k}>
                  {t.tool[k] ?? k}
                </option>
              ))}
            </select>
            <select
              aria-label={t.ws.filterRole}
              value={filter.role}
              onChange={(e) => setFilter((f) => ({ ...f, role: e.target.value }))}
              className={selectCls}
            >
              <option value="">{`${t.ws.filterRole}：${t.ws.filterAny}`}</option>
              {ROLE_OPTS.map((r) => (
                <option key={r} value={r}>
                  {r === 'none' ? t.comms.noRole : (t.role[r] ?? r)}
                </option>
              ))}
            </select>
            <select
              aria-label={t.ws.filterStatus}
              value={filter.status}
              onChange={(e) => setFilter((f) => ({ ...f, status: e.target.value }))}
              className={selectCls}
            >
              <option value="">{`${t.ws.filterStatus}：${t.ws.filterAny}`}</option>
              {STATUS_OPTS.map((st) => (
                <option key={st} value={st}>
                  {t.ws.statusFilter[st]}
                </option>
              ))}
            </select>
            {hasAnyFilter && (
              <button
                type="button"
                onClick={() => setFilter(EMPTY_WORKSPACE_FILTER)}
                className="col-span-2 py-0.5 text-right text-[12px] font-medium text-accent hover:underline"
              >
                {t.ws.filterClear}
              </button>
            )}
          </div>
        )}
      </div>

      {/* 列表滚动体（移动端由外层 MobileShell 唯一主滚区统一滚动，杜绝双层纵向滚动） */}
      <div ref={listRef} className={cx('min-h-0 flex-1', !mobile && 'desk-scroll overflow-y-auto overscroll-contain')}>
        {pinned.length === 0 && recent.length === 0 && history.length === 0 ? (
          <div className="px-4 py-10 text-center">
            <div className="text-[14px] font-medium text-fg-2">{hasAnyFilter ? t.ws.emptyFiltered : t.ws.emptyTitle}</div>
            <p className="mt-1 text-[12.5px] leading-relaxed text-fg-3">
              {hasAnyFilter ? t.ws.emptyFilteredSub : t.ws.emptySub}
            </p>
            {hasAnyFilter ? (
              <WsButton size="md" variant="soft" className="mt-3" onClick={() => setFilter(EMPTY_WORKSPACE_FILTER)}>
                {t.ws.filterClear}
              </WsButton>
            ) : (
              <WsButton size="md" variant="primary" className="mt-3" icon={<Plus />} onClick={onNewSession}>
                {t.ws.newSession}
              </WsButton>
            )}
          </div>
        ) : (
          <div className="py-1.5">
            {pinned.length > 0 && (
              <section aria-label={t.ws.secPinned} data-ws-sec="pinned">
                <div className="px-3.5 pt-1.5 pb-1 text-[11.5px] font-semibold tracking-[0.04em] text-fg-3">
                  {t.ws.secPinned}
                </div>
                <div className="divide-y divide-line/50">{pinned.map(renderRow)}</div>
              </section>
            )}

            {recent.length > 0 && (
              <section aria-label={t.ws.secRecent} data-ws-sec="recent" className={cx(pinned.length > 0 && 'mt-2 border-t border-line/70 pt-1')}>
                <div className="px-3.5 pt-1.5 pb-1 text-[11.5px] font-semibold tracking-[0.04em] text-fg-3">
                  {t.ws.secRecent}
                </div>
                {recentGroups ? (
                  recentGroups.map((g) => (
                    <div key={g.projectId} className="mb-1.5">
                      <div className="px-3.5 py-1 text-[12px] font-medium text-fg-2">{g.projectName || t.session.noProject}</div>
                      <div className="divide-y divide-line/50">{g.items.map(renderRow)}</div>
                    </div>
                  ))
                ) : (
                  <div className="divide-y divide-line/50">{recent.map(renderRow)}</div>
                )}
              </section>
            )}

            {history.length > 0 && (
              <section aria-label={t.ws.secHistory} data-ws-sec="history" className="mt-2 border-t border-line/70 pt-1">
                <button
                  type="button"
                  onClick={() => setHistoryOpen((v) => !v)}
                  aria-expanded={showHistory}
                  data-ws-history-toggle=""
                  className="flex w-full items-center gap-1.5 px-3.5 py-2 text-left text-[12px] font-medium text-fg-3 transition hover:text-fg-2 max-sm:min-h-[44px]"
                >
                  {showHistory ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                  <span>{t.ws.historyCount(history.length)}</span>
                </button>
                {showHistory && <div className="divide-y divide-line/50 opacity-85 dark:opacity-100">{history.map(renderRow)}</div>}
              </section>
            )}
          </div>
        )}
      </div>

      {/* 底部次级入口：团队记录与异常直达（移动端吸附于悬浮底栏之上，永不被底栏遮挡） */}
      <div
        className={cx(
          'flex shrink-0 items-center justify-between gap-2 border-t border-line px-3 py-2',
          mobile
            ? 'sticky bottom-[calc(76px+var(--mv-safe-b))] z-10 bg-surface/95 backdrop-blur-sm'
            : 'bg-surface-2/40',
        )}
      >
        <Link
          to={teamCommsHref(scope)}
          data-ws-team-link=""
          className="inline-flex h-8 items-center gap-1.5 rounded-[8px] px-2 text-[13px] font-medium text-fg-2 transition hover:bg-hover hover:text-fg max-sm:min-h-[44px]"
        >
          <ArrowLeftRight className="size-4 text-fg-3" />
          <span>{t.ws.teamRecords}</span>
        </Link>
        {unsentCount > 0 && (
          <Link
            to={teamCommsHref(scope, { unsent: true })}
            data-ws-unsent-badge=""
            className="inline-flex items-center max-sm:min-h-[44px] pointer-coarse:min-h-[44px]"
          >
            <span
              data-ws-tag=""
              className="inline-flex h-5 items-center rounded-[4px] bg-wait-soft px-1.5 text-[11.5px] font-semibold text-wait tabular transition hover:opacity-90"
            >
              {t.nav.commsTeamTip(unsentCount)}
            </span>
          </Link>
        )}
      </div>
    </aside>
  )
}
