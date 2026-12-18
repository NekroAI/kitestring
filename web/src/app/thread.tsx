import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { Info, MessageSquare, Monitor } from 'lucide-react'
import type { Session } from '../api/client'
import { t } from '../i18n'
import { cx, relTime } from '../lib/util'
import { displayState, isSessionEnded, RoleBadge, StatusPill, ToolMark } from '../ui/marks'
import { useOpenSessionDetail, useOpenThread, useThreadHref } from './nav'
import { sessionTitle, toolIcon } from './SessionCard'
import { Ticker } from './liveFeed'
import { useSessionMenu } from './menus'
import { Ctx } from '../ui/contextMenu'
import { Linkify } from '../ui/refmark'
import { bgCount } from './tasks'
import { KeepOnlineTag, OfflineTag } from './compact'

// SessionLine：会话在做什么的一行描述（摘要 → 最后动作 → 你最后说的话）。
function activity(s: Session): { icon: ReactNode; text: string; mono?: boolean } | null {
  const ds = displayState(s)
  if (ds === 'background' && s.state_detail) return { icon: null, text: s.state_detail }
  if (s.summary && ds !== 'waiting_reply') return { icon: null, text: s.summary }
  if (ds === 'running' && s.last_tool) {
    const I = toolIcon(s.last_tool)
    return { icon: <I className="size-3.5 shrink-0 text-run" />, text: s.last_tool, mono: true }
  }
  if (s.last_prompt) return { icon: <MessageSquare className="size-3.5 shrink-0 text-fg-3" />, text: s.last_prompt }
  return null
}

// SessionRow：不需要你处理的会话，一行展示；单击直达对话，悬浮 / 触屏按钮或右键查看详情（R-905 §1）。
export function SessionRow({ s, now, showProject }: { s: Session; now: number; showProject?: boolean }) {
  const openThread = useOpenThread()
  const openDetail = useOpenSessionDetail()
  const makeHref = useThreadHref()
  const href = makeHref(s.key, { projectId: s.project_id })
  const menu = useSessionMenu()
  const ds = displayState(s)
  const a = activity(s)
  const ended = isSessionEnded(s)
  const fade = ended && 'opacity-60 transition-opacity group-hover:opacity-100'
  return (
    <Ctx items={menu(s)} className="rounded-xl">
      <div className="group relative flex w-full items-center rounded-xl transition-colors hover:bg-hover/70">
        <Link
          to={href}
          onClick={(e) => {
            if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0) return
            if (window.getSelection()?.toString()) {
              e.preventDefault()
              return
            }
            e.preventDefault()
            openThread(s.key, { projectId: s.project_id })
          }}
          className="flex min-w-0 flex-1 items-center gap-3 rounded-xl py-2.5 pr-2 pl-3 text-left outline-none focus-visible:ring-2 focus-visible:ring-(--ring)"
        >
          {/* 结束的会话整行变淡，但工具图标不跟着淡，一眼认出是 Claude 还是 Codex（R-187） */}
          <ToolMark tool={s.tool} size="sm" />
          <div className={cx('min-w-0 flex-1', fade)}>
            <div className="flex min-w-0 items-center gap-2">
              <span className="truncate text-sm font-medium text-fg">{sessionTitle(s)}</span>
              {showProject && s.project_name && <span className="shrink-0 text-xs text-fg-3">{s.project_name}</span>}
              <RoleBadge s={s} />
              <KeepOnlineTag s={s} now={now} />
              <OfflineTag s={s} />
            </div>
            {a && (
              <Ticker id={a.text} className={cx('mt-0.5 h-5 text-[13px] text-fg-3', a.mono && 'font-mono text-[12px]')}>
                {a.icon}
                <span className="truncate">{a.mono ? a.text : <Linkify text={a.text} />}</span>
              </Ticker>
            )}
          </div>
          {/* 一行档只放：标题、身份、最后一句话、设备、状态（R-147） */}
          <span className={cx('hidden shrink-0 items-center gap-1 text-xs text-fg-3 @lg:flex', fade)}>
            <Monitor className="size-3.5" />
            {s.device_name}
          </span>
          <span className={cx('shrink-0', fade)}>
            {ended ? <span className="text-xs text-fg-3">{relTime(s.last_active_at, now)}</span> : <StatusPill state={ds} since={s.state_since} now={now} bg={bgCount(s)} inferred={s.approval_inferred} />}
          </span>
        </Link>
        <button
          type="button"
          aria-label={t.menu.openSession}
          onClick={() => openDetail(s.key)}
          className="mr-1.5 flex size-7 shrink-0 items-center justify-center rounded-lg text-fg-3 opacity-0 transition group-focus-within:opacity-100 group-hover:opacity-100 hover:bg-wash-2 hover:text-fg pointer-coarse:size-9 pointer-coarse:opacity-100"
        >
          <Info className="size-3.5" />
        </button>
      </div>
    </Ctx>
  )
}
