import {
  Bot,
  CheckCircle2,
  ChevronDown,
  Hourglass,
  FileCode2,
  FileText,
  Globe,
  HelpCircle,
  Image,
  ListChecks,
  Plug,
  Search,
  ShieldAlert,
  Terminal,
  Wrench,
  type LucideIcon,
} from 'lucide-react'
import type { Session } from '../api/client'
import { t } from '../i18n'
import { duration, shortClock, shortPath, useNow } from '../lib/util'
import { baseSessionName } from '../lib/workspace'
import { Tip } from '../ui/base'
import { Menu } from '../ui/overlay'
import { displayState } from '../ui/marks'
import { useOpenReq } from './nav'
import { Linkify, RefChip, ReqGlyph } from '../ui/refmark'

// 工具名 → 图标。
export function toolIcon(label: string): LucideIcon {
  const name = label.split(' · ')[0]
  if (/^(Bash|shell|exec_command|local_shell|bash|pwsh|run_command|manage_task|schedule)$/.test(name)) return Terminal
  if (/^(Edit|Write|MultiEdit|NotebookEdit|apply_patch|write_file|edit_file|replace_file_content|multi_replace_file_content)$/.test(name)) return FileCode2
  if (/^(Read|read_file|view_file|view_file_outline|view_code_item)$/.test(name)) return FileText
  if (/^(Grep|Glob|grep_search|find_by_name|list_dir)$/.test(name)) return Search
  if (/^(Web|search_web|read_url_content)/.test(name)) return Globe
  if (/^(Task|Agent|invoke_subagent|define_subagent|manage_subagents|send_message|run_workflow|swarm)$/.test(name)) return Bot
  if (/^(AskUserQuestion|ask_question)$/.test(name)) return HelpCircle
  if (/^(ExitPlanMode|exit_plan_mode|enter_plan_mode)$/.test(name)) return ListChecks
  if (/^generate_image$/.test(name)) return Image
  if (name.includes('__') || /^(list_resources|read_resource|call_mcp_tool)$/.test(name)) return Plug
  return Wrench
}

// 拆分“工具 · 简述”。
export function splitTool(label: string): [string, string] {
  const [name, ...rest] = label.split(' · ')
  return [name.replace(/^(?:mcp__|mcp_kitestring_|mcp:kitestring:|kitestring\/)/, ''), rest.join(' · ')]
}

// sessionExtras：不常看的会话细节（轮数、工具、子任务、权限、worktree、工具过时），放在设备的悬停里（R-147）。
// 上下文占用常显在卡片的圆环上（R-225），这里不再重复。
export function sessionExtras(s: Session): string {
  return [
    t.session.device + '：' + s.device_name,
    s.turns > 0 && t.session.turns(s.turns),
    s.turn_tools > 0 && s.state !== 'ended' && t.session.toolsTip(s.turn_tools),
    s.subagents > 0 && t.session.subagentsTip(s.subagents),
    t.permMode[s.permission_mode],
    s.worktree && t.session.worktree,
    s.tools_stale && s.state !== 'ended' && t.session.toolsStaleTip(s.tools_stale),
  ]
    .filter(Boolean)
    .join(t.common.sep)
}

// sessionTitle：称呼会话的人类可读标题（工作台与会话工作区统一口径：显式自定义名 > 模型任务标题 > 说明 > 关联需求 > 首条真实提问 > 摘要 > 项目名）。
export function sessionTitle(s: Session): string {
  return baseSessionName(s) || shortPath(s.cwd, 28) || t.session.noProject
}

// sessionNow：此刻在做什么（模型生成的标题）；仅当不同于主标题时才单独副行展示，避免重复。
export function sessionNow(s: Session): string {
  const title = s.title?.trim() ?? ''
  return title && title !== sessionTitle(s) ? title : ''
}

// 等你处理时的提示块：在问你 / 请你确认计划 / 请求执行 / 回复要点。
export function Callout({ s }: { s: Session }) {
  const ds = displayState(s)
  const now = useNow()
  if (ds === 'waiting_approval' && s.approval_inferred) {
    return (
      <div className="flex items-start gap-2.5 rounded-xl bg-wait-soft px-3 py-2.5">
        <ShieldAlert className="mt-0.5 size-4 shrink-0 text-wait" />
        <div className="min-w-0 flex-1 space-y-1">
          <div className="text-xs font-medium text-wait">{t.session.inferredApproval}</div>
          <div className="text-[13px] leading-relaxed break-words text-fg">
            {t.ask.inferredLine(shortClock(s.state_since), s.state_detail, s.device_name, s.terminal ?? '')}
          </div>
        </div>
      </div>
    )
  }
  if (ds === 'waiting_approval') {
    return (
      <div className="flex items-start gap-2.5 rounded-xl bg-wait-soft px-3 py-2.5">
        <ShieldAlert className="mt-0.5 size-4 shrink-0 text-wait" />
        <div className="min-w-0 flex-1">
          <div className="font-mono text-[12px] leading-relaxed break-all text-fg">{s.state_detail}</div>
          <div className="mt-0.5 text-xs text-fg-3">{t.session.approvalHint}</div>
        </div>
      </div>
    )
  }
  if (ds === 'parked') {
    return (
      <div className="flex items-start gap-2.5 rounded-xl bg-accent-soft px-3 py-2.5">
        <Hourglass className="mt-0.5 size-4 shrink-0 animate-pulse text-accent" />
        <div className="min-w-0 flex-1 text-sm">
          <div className="flex flex-wrap items-baseline gap-x-2 text-xs">
            <span className="font-medium text-accent">{t.session.parked}</span>
            {/* 已等多久、最长等到何时（R-74、R-419）：按全局设置里的各工具单次待命时长 */}
            <span className="text-fg-3 tabular">
              {[t.session.parkedFor(duration(s.state_since, now)), s.parked_until && t.session.parkedUntil(shortClock(s.parked_until), duration(new Date(now).toISOString(), Date.parse(s.parked_until)))].filter(Boolean).join(t.common.sep)}
            </span>
          </div>
          <div className="mt-0.5 leading-relaxed text-fg">{s.tool === 'codex' ? t.session.parkedHintCodex : s.tool === 'dsh' ? t.session.parkedHintDSH : t.session.parkedHint}</div>
        </div>
      </div>
    )
  }
  if (ds === 'waiting_answer') {
    const [name, brief] = splitTool(s.state_detail)
    const plan = name === 'ExitPlanMode' || name === 'exit_plan_mode'
    const Icon = plan ? ListChecks : HelpCircle
    return (
      <div className="flex items-start gap-2.5 rounded-xl bg-reply-soft px-3 py-2.5">
        <Icon className="mt-0.5 size-4 shrink-0 text-reply" />
        <div className="min-w-0 flex-1 text-sm">
          <div className="text-xs font-medium text-reply">{plan ? t.session.planConfirm : t.session.asking}</div>
          {brief && <div className="mt-0.5 leading-relaxed text-fg">{brief}</div>}
          <div className="mt-0.5 text-xs text-fg-3">{t.session.approvalHint}</div>
        </div>
      </div>
    )
  }
  if (ds === 'background') {
    return (
      <Tip content={t.session.background}>
        <div className="flex items-center gap-2.5 rounded-xl bg-accent-soft px-3 py-2">
          <Hourglass className="size-4 shrink-0 animate-pulse text-accent" />
          <span className="min-w-0 flex-1 truncate text-[13px] text-fg">{s.state_detail}</span>
        </div>
      </Tip>
    )
  }
  // 一轮结束时模型提炼的「这一轮做了什么」；不再概括「在等你什么」（R-239：在不在等你只认明确记录）
  if (ds === 'waiting_reply' && s.digest_done) {
    return (
      <div className="flex items-start gap-2 rounded-xl bg-sunken px-3 py-2.5 text-sm">
        <CheckCircle2 className="mt-0.5 size-4 shrink-0 text-run" />
        <span className="leading-relaxed text-fg">
          <Linkify text={s.digest_done} />
        </span>
      </div>
    )
  }
  return null
}

export function ReqCount({ s }: { s: Session }) {
  const openReq = useOpenReq()
  const open = s.requirements.filter((r) => r.status !== 'done' && r.status !== 'shelved')
  if (!open.length) return null
  const shown = open.length > 2 ? open.slice(0, 1) : open
  const rest = open.slice(shown.length)
  return (
    <span className="inline-flex min-w-0 items-center gap-1" onPointerDown={(e) => e.stopPropagation()}>
      {shown.map((r) => (
        <RefChip key={r.id} code={r.code} status={r.status} title={r.title} onOpen={openReq} />
      ))}
      {rest.length > 0 && (
        <Menu
          align="start"
          width="w-72"
          trigger={
            <button onClick={(e) => e.stopPropagation()} className="inline-flex items-center gap-0.5 rounded-md border border-line bg-surface-2 px-1.5 text-[11px] leading-[18px] font-semibold text-fg-2 transition hover:border-accent pointer-coarse:py-0.5">
              {t.ref.more(rest.length)}
              <ChevronDown className="size-3 opacity-70 dark:opacity-100" />
            </button>
          }
          items={rest.map((r) => ({ label: r.title, hint: r.code, icon: <ReqGlyph status={r.status} />, onSelect: () => openReq(r.code) }))}
        />
      )}
    </span>
  )
}
