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
  disambiguateSessionIdentities,
  effectiveInteractionTime,
  EMPTY_WORKSPACE_FILTER,
  formatSessionPreview,
  groupSessionsByProject,
  isEndedOrArchived,
  matchesWorkspaceFilter,
  sessionHasDirectPending,
  sessionUnreadCount,
  splitAndSortWorkspaceSessions,
  teamCommsHref,
  threadHref,
  type SessionDisambig,
  type WorkspaceFilter,
} from '../../lib/workspace'
import { selectWorkspaceStatus } from '../../lib/workspaceStatus'
import { parseLiveToolText } from '../../lib/toolPresentation'
import { Input, Tip } from '../../ui/base'
import { Ctx } from '../../ui/contextMenu'
import { StatusDot } from '../../ui/marks'
import { Menu, SelectField } from '../../ui/overlay'
import { useSessionMenu } from '../menus'
import { SessionProjectAvatar } from './SessionAvatar'
import { ToolCategoryIcon } from './ToolCapsuleBlock'
import { WsButton, WsIconButton } from './wsControls'

// 统一会话工作区左栏列表：
// - 侧栏采用沉静底色（--ws-sidebar）与对话画布（--ws-canvas）形成清晰层差；
// - 统一有/无 role 头像审美体系（同一暖纸/黛蓝印记底板 + 文楷首字 + 角落轻工具徽标与严格优先级状态点）；
// - 唯一实例短码（#xxxx）独立 shrink-0 保宽永不截断（#23），离线角标严格高于运行态（#24）。

function shortListTime(iso: string, now: number): string {
  if (!iso) return ''
  const ms = Date.parse(iso)
  if (Number.isNaN(ms)) return ''
  const d = new Date(ms)
  const cur = new Date(now)
  if (d.toDateString() === cur.toDateString()) {
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${pad(d.getHours())}:${pad(d.getMinutes())}`
  }
  return formatAbsDate(ms, now)
}

const TOOL_OPTS = ['agy', 'codex', 'claude', 'dsh'] as const
const ROLE_OPTS = ['pm', 'aide', 'dev', 'reviewer', 'advisor', 'none'] as const
const STATUS_OPTS = ['pending', 'running', 'parked', 'idle', 'offline', 'ended'] as const

function SessionRowItem({
  s,
  href,
  active,
  showProjectTag,
  disambig,
  now,
  onSelect,
  onOpenDetail,
}: {
  s: Session
  href: string
  active: boolean
  showProjectTag: boolean
  disambig?: SessionDisambig
  now: number
  onSelect: (key: string) => void
  onOpenDetail: (key: string) => void
}) {
  const buildMenu = useSessionMenu()
  const items = buildMenu(s)
  const title = baseSessionName(s)
  const pending = sessionHasDirectPending(s)
  const unread = sessionUnreadCount(s)
  const status = selectWorkspaceStatus(s)
  const ds = status.displayState
  const when = shortListTime(effectiveInteractionTime(s), now)
  const preview = formatSessionPreview(s.last_preview || s.digest_done || s.last_prompt || s.summary)
  const statusFallback = status.isDeviceOffline ? t.ws.deviceOffline : (t.turns.st[ds] ?? t.state[ds] ?? ds)
  const ended = isEndedOrArchived(s)
  // V3 状态分配：未选中的运行会话展示实时动态便于全局巡检；已选中的当前会话右侧正文底栏已有实时动态，侧栏归还给最后一句消息预览
  const isActivelyWorking = !active && status.listBadge === 'running'
  const liveTool = useMemo(
    () => (isActivelyWorking && status.liveActivity?.kind === 'tool' ? parseLiveToolText(status.liveActivity.tool) : null),
    [isActivelyWorking, status.liveActivity],
  )

  const uniqueBadge = disambig?.uniqueBadge || disambig?.instanceTag || ''
  const contextLabel = disambig?.contextLabel || ''
  // A5：把真正区分设备的 contextLabel 放在共同项目名之前，并用 shrink-0 uniqueBadge 保底永不截断
  const redundantContext = !!uniqueBadge && uniqueBadge === contextLabel
  const secondaryContext = redundantContext ? '' : contextLabel
  const projNote = showProjectTag && s.project_name && !contextLabel.includes(s.project_name) ? s.project_name : ''
  const showMetaRow = !!uniqueBadge || !!secondaryContext || !!projNote

  return (
    <Ctx items={items} flat className="block">
      <div
        data-ws-row={s.key}
        data-active={active ? '1' : undefined}
        className={cx(
          'group/row relative mx-1.5 my-0.5 rounded-[10px] transition-colors duration-100',
          active
            ? "bg-[var(--ws-raised,var(--surface))] shadow-xs ring-1 ring-seal/25 before:absolute before:top-2.5 before:bottom-2.5 before:left-0 before:w-[3px] before:rounded-r-[3px] before:bg-seal before:content-[''] dark:ring-seal/35"
            : 'hover:bg-wash',
        )}
      >
        <Link
          to={href}
          aria-current={active ? 'true' : undefined}
          onClick={(e) => {
            if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return
            e.preventDefault()
            onSelect(s.key)
          }}
          className="flex min-h-[62px] w-full min-w-0 items-center gap-3 rounded-[10px] px-2.5 py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-(--ring) focus-visible:ring-inset max-sm:pr-11 pointer-coarse:pr-11"
        >
          <SessionProjectAvatar s={s} size="md" badge={status.listBadge} ringSurface="sidebar" dimmed={ended} />

          <div className="flex min-w-0 flex-1 flex-col gap-0.5">
            {/* 第一行：会话语义标题完整优先 + 置顶朱砂印 + 右对齐时间（桌面悬停平滑让位给更多按钮，不再永久截出右边空栏） */}
            <div className="flex min-w-0 items-baseline gap-1.5">
              <span className={cx('min-w-0 flex-1 truncate font-display text-[14.5px] leading-5', active || unread > 0 || pending ? 'font-semibold text-fg' : 'font-medium text-fg')}>
                {title}
              </span>
              {s.workspace_pinned && <Pin aria-hidden className="size-3 shrink-0 text-reply" />}
              <span
                className={cx(
                  'shrink-0 text-[11.5px] tabular transition-opacity duration-100 sm:group-focus-within/row:opacity-0 sm:group-hover/row:opacity-0 pointer-coarse:opacity-100',
                  active ? 'text-fg-2' : 'text-fg-3',
                )}
              >
                {when}
              </span>
            </div>

            {/* 第二行：工作中展示有生机的动态步骤；其余展示清洗后的纯文本预览 + 待处理 / 未读朱砂角标 */}
            <div className="flex min-w-0 items-center gap-1.5">
              {isActivelyWorking ? (
                <span
                  data-ws-row-working=""
                  className="flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden text-[12.5px] leading-[18px] text-run"
                >
                  {liveTool ? (
                    <ToolCategoryIcon category={liveTool.category} className="!size-3 shrink-0 text-run" />
                  ) : (
                    <span className="inline-flex shrink-0 items-center gap-[2px]" aria-hidden>
                      <span className="ks-live-dot size-1 rounded-full bg-run" />
                      <span className="ks-live-dot size-1 rounded-full bg-run [animation-delay:180ms]" />
                      <span className="ks-live-dot size-1 rounded-full bg-run [animation-delay:360ms]" />
                    </span>
                  )}
                  <span className="min-w-0 flex-1 overflow-hidden">
                    <span
                      key={liveTool ? liveTool.text : 'working'}
                      className="ws-ticker-in block truncate font-medium"
                    >
                      {liveTool ? liveTool.text : t.turns.running}
                    </span>
                  </span>
                </span>
              ) : (
                <span className={cx('min-w-0 flex-1 truncate text-[12.5px] leading-[18px]', active ? 'text-fg-2' : 'text-fg-3')}>
                  {preview || (
                    <span className="inline-flex items-center gap-1">
                      <StatusDot state={status.isDeviceOffline ? 'lost' : ds} />
                      {statusFallback}
                    </span>
                  )}
                </span>
              )}

              {pending && (
                <span
                  data-ws-tag=""
                  aria-label={t.ws.pendingLabel}
                  className="inline-flex h-5 shrink-0 items-center rounded-[5px] bg-reply px-1.5 text-[11px] leading-[18px] font-semibold text-seal-fg dark:bg-reply-soft dark:text-reply dark:ring-1 dark:ring-inset dark:ring-reply/35"
                >
                  {t.ws.pendingLabel}
                </span>
              )}
              {!pending && unread > 0 && (
                <span
                  aria-label={t.ws.unreadLabel(unread)}
                  className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-full bg-seal px-1.5 text-[11px] font-semibold text-seal-fg tabular"
                >
                  {unread > 99 ? '99+' : unread}
                </span>
              )}
            </div>

            {/* 第三行：唯一区分短标（#短码或最小设备后缀）独立 shrink-0 置前永不截断（#23 / A5），后跟辅助设备/项目上下文 */}
            {showMetaRow && (
              <div className="flex min-w-0 items-center gap-1.5 text-[11px] leading-[16px] text-fg-3">
                {uniqueBadge && (
                  <span
                    data-ws-instance-tag=""
                    className="max-w-[6.5rem] shrink-0 truncate rounded-[4px] bg-wash-2 px-1 py-px font-mono text-[10.5px] leading-[14px] font-semibold text-fg-2 tabular"
                  >
                    {uniqueBadge}
                  </span>
                )}
                {(secondaryContext || projNote) && (
                  <span className="min-w-0 flex-1 truncate">
                    {secondaryContext && (
                      <span data-ws-disambig="" className={cx(active ? 'font-medium text-fg-2' : 'text-fg-3')}>
                        {secondaryContext}
                      </span>
                    )}
                    {secondaryContext && projNote ? ' · ' : ''}
                    {projNote}
                  </span>
                )}
              </div>
            )}
          </div>
        </Link>

        <div
          className="pointer-events-none absolute top-1.5 right-1.5 opacity-0 transition-opacity duration-100 group-focus-within/row:pointer-events-auto group-focus-within/row:opacity-100 group-hover/row:pointer-events-auto group-hover/row:opacity-100 max-sm:pointer-events-auto max-sm:top-1/2 max-sm:right-0.5 max-sm:-translate-y-1/2 max-sm:opacity-100 pointer-coarse:pointer-events-auto pointer-coarse:top-1/2 pointer-coarse:right-0.5 pointer-coarse:-translate-y-1/2 pointer-coarse:opacity-100"
          onClick={(e) => e.stopPropagation()}
        >
          <Menu
            align="end"
            width="min-w-[200px]"
            trigger={
              <WsIconButton
                size="inline"
                variant="ghost"
                aria-label={t.turns.menu}
                data-ws-row-more={s.key}
                faceClassName="bg-[var(--ws-raised,var(--surface))]/90 shadow-xs"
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
  const hasMultiProjects = useMemo(() => new Set(sessions.map((s) => s.project_id || '')).size > 1, [sessions])
  // #23：基于当前授权范围全量会话计算消歧，搜索过滤时不跳名，且活跃会话不受折叠历史归档污染
  const disambig = useMemo(() => disambiguateSessionIdentities(sessions), [sessions])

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

  const showHistory = historyOpen || filter.status === 'ended' || (!!filter.q.trim() && pinned.length === 0 && recent.length === 0 && history.length > 0)
  const historyUnread = useMemo(() => history.reduce((n, s) => n + sessionUnreadCount(s), 0), [history])

  const renderRow = (s: Session) => (
    <SessionRowItem
      key={s.key}
      s={s}
      href={threadHref(scope, s.key, { projectId: s.project_id, members })}
      active={s.key === activeKey}
      showProjectTag={multi && !grouped && hasMultiProjects}
      disambig={disambig.get(s.key)}
      now={now}
      onSelect={onSelect}
      onOpenDetail={onOpenDetail}
    />
  )

  return (
    <aside
      data-ws-list=""
      aria-label={t.ws.title}
      className={cx('flex min-h-0 flex-col bg-[var(--ws-sidebar,var(--surface))]', !mobile && 'border-r border-line/80', className)}
    >
      <div className="flex h-[56px] shrink-0 items-center gap-1 border-b border-line/75 px-3.5 max-sm:gap-0 max-sm:pr-2">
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
            variant="primary"
            aria-label={t.ws.newSession}
            onClick={onNewSession}
            data-ws-new-session=""
          >
            <Plus />
          </WsIconButton>
        </Tip>
      </div>

      {scope.kind !== 'all' && (
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-line/60 bg-wash px-3.5 py-1.5 text-[12px] text-fg-2">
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

      <div className="shrink-0 border-b border-line/70 px-3 py-2">
        <div className="flex items-center gap-1.5 max-sm:gap-1">
          <label className="relative flex min-w-0 flex-1 items-center max-sm:min-h-[44px] pointer-coarse:min-h-[44px]">
            <Search aria-hidden className="pointer-events-none absolute left-2.5 size-4 text-fg-3" />
            <Input
              value={filter.q}
              onChange={(e) => setFilter((f) => ({ ...f, q: e.target.value }))}
              placeholder={t.ws.searchPlaceholder}
              aria-label={t.ws.searchPlaceholder}
              className="!h-9 rounded-[10px] border-line/80 bg-[var(--ws-raised,var(--surface))] pr-8 pl-9 text-[13px] shadow-none"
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
            <SelectField
              aria-label={t.ws.filterDevice}
              variant="raised"
              value={filter.device}
              onChange={(v) => setFilter((f) => ({ ...f, device: v }))}
              options={[
                { value: '', label: t.ws.filterAny, triggerLabel: `${t.ws.filterDevice}：${t.ws.filterAny}` },
                ...liveDevices.map((d) => ({ value: d.id, label: d.name })),
              ]}
              className="w-full text-[12.5px]"
            />
            <SelectField
              aria-label={t.ws.filterTool}
              variant="raised"
              value={filter.tool}
              onChange={(v) => setFilter((f) => ({ ...f, tool: v }))}
              options={[
                { value: '', label: t.ws.filterAny, triggerLabel: `${t.ws.filterTool}：${t.ws.filterAny}` },
                ...TOOL_OPTS.map((k) => ({ value: k, label: t.tool[k] ?? k })),
              ]}
              className="w-full text-[12.5px]"
            />
            <SelectField
              aria-label={t.ws.filterRole}
              variant="raised"
              value={filter.role}
              onChange={(v) => setFilter((f) => ({ ...f, role: v }))}
              options={[
                { value: '', label: t.ws.filterAny, triggerLabel: `${t.ws.filterRole}：${t.ws.filterAny}` },
                ...ROLE_OPTS.map((r) => ({ value: r, label: r === 'none' ? t.comms.noRole : (t.role[r] ?? r) })),
              ]}
              className="w-full text-[12.5px]"
            />
            <SelectField
              aria-label={t.ws.filterStatus}
              variant="raised"
              value={filter.status}
              onChange={(v) => setFilter((f) => ({ ...f, status: v }))}
              options={[
                { value: '', label: t.ws.filterAny, triggerLabel: `${t.ws.filterStatus}：${t.ws.filterAny}` },
                ...STATUS_OPTS.map((st) => ({ value: st, label: t.ws.statusFilter[st] })),
              ]}
              className="w-full text-[12.5px]"
            />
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
                <div className="px-3.5 pt-1.5 pb-1 text-[11px] font-semibold tracking-[0.04em] text-fg-3">
                  {t.ws.secPinned}
                </div>
                <div>{pinned.map(renderRow)}</div>
              </section>
            )}

            {recent.length > 0 && (
              <section aria-label={t.ws.secRecent} data-ws-sec="recent" className={cx(pinned.length > 0 && 'mt-2 border-t border-line/60 pt-1')}>
                <div className="px-3.5 pt-1.5 pb-1 text-[11px] font-semibold tracking-[0.04em] text-fg-3">
                  {t.ws.secRecent}
                </div>
                {recentGroups ? (
                  recentGroups.map((g) => (
                    <div key={g.projectId} className="mb-1.5">
                      <div className="px-3.5 py-1 text-[12px] font-medium text-fg-2">{g.projectName || t.session.noProject}</div>
                      <div>{g.items.map(renderRow)}</div>
                    </div>
                  ))
                ) : (
                  <div>{recent.map(renderRow)}</div>
                )}
              </section>
            )}

            {history.length > 0 && (
              <section aria-label={t.ws.secHistory} data-ws-sec="history" className="mt-2 border-t border-line/60 pt-1">
                <button
                  type="button"
                  onClick={() => setHistoryOpen((v) => !v)}
                  aria-expanded={showHistory}
                  data-ws-history-toggle=""
                  className="flex w-full items-center gap-1.5 px-3.5 py-2 text-left text-[12px] font-medium text-fg-3 transition hover:text-fg-2 max-sm:min-h-[44px]"
                >
                  {showHistory ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                  <span className="flex-1 truncate">{t.ws.historyCount(history.length)}</span>
                  {!showHistory && historyUnread > 0 && (
                    <span
                      data-ws-history-unread=""
                      className="shrink-0 rounded-full bg-reply-soft px-1.5 py-px text-[11px] font-semibold text-reply tabular"
                    >
                      {t.ws.historyUnread(historyUnread)}
                    </span>
                  )}
                </button>
                {showHistory && <div className="opacity-85 dark:opacity-95">{history.map(renderRow)}</div>}
              </section>
            )}
          </div>
        )}
      </div>

      <div
        className={cx(
          'flex shrink-0 items-center justify-between gap-2 border-t border-line/75 px-3 py-2',
          mobile
            ? 'sticky bottom-[calc(76px+var(--mv-safe-b))] z-10 bg-[var(--ws-sidebar,var(--surface))]/95 backdrop-blur-sm'
            : 'bg-wash/60',
        )}
      >
        <Link
          to={teamCommsHref(scope)}
          data-ws-team-link=""
          className="inline-flex h-8 items-center gap-1.5 rounded-[8px] px-2 text-[13px] font-medium text-fg-2 transition hover:bg-wash-2 hover:text-fg max-sm:min-h-[44px]"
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
              className="inline-flex h-5 items-center rounded-[5px] bg-wait-soft px-1.5 text-[11.5px] font-semibold text-wait tabular transition hover:opacity-90"
            >
              {t.nav.commsTeamTip(unsentCount)}
            </span>
          </Link>
        )}
      </div>
    </aside>
  )
}
