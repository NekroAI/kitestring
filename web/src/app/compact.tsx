import { ArrowRightLeft, Copy, Hand, Hourglass, Lock, Plus, PowerOff, TimerOff, TriangleAlert } from 'lucide-react'
import { toast } from 'sonner'
import { api, errMsg, unwrap, type Session } from '../api/client'
import { t } from '../i18n'
import { absTime, copyText, cx, deadlineTime, duration, relTime, wan } from '../lib/util'
import { Button, Tip } from '../ui/base'
import { BLANK } from '../lib/blank'
import { ctxColor, ctxLoad, ctxTip, CtxRing } from './assign'
import { useCommand } from './command'
import { sessionTitle } from './SessionCard'
import { useQueryClient } from '@tanstack/react-query'
import { schedule } from './verdict'

// 上下文过长时以压缩为主（R-224）：超过设置里的阈值标「建议压缩」，点一下复制按身份写好的 /compact 命令。
// /compact 是终端里的用户命令，纸鸢不替你执行，只提示和给出命令。

// compactCommand：按身份生成的压缩命令（Claude Code 的 /compact 可带「保留什么」；Codex / Antigravity 的不带）。
export function compactCommand(s: Session): string {
  if (s.tool === 'codex' || s.tool === 'agy') return '/compact'
  return t.compactCmd(s.role, s.project_name || t.session.noProject)
}

async function copyCompact(s: Session) {
  if (await copyText(compactCommand(s))) toast.success(t.session.compactCopied)
}

function CompactTip({ s }: { s: Session }) {
  const c = ctxLoad(s)!
  return (
    <div className="space-y-1">
      <div>{ctxTip(c)}</div>
      {c.level === 'high' && <div className="opacity-80">{s.tool === 'codex' || s.tool === 'agy' ? t.session.compactCopyTipCodex : t.session.compactCopyTip}</div>}
    </div>
  )
}

// CtxBadge：工作台泳道标题旁常显的上下文圆环（R-225），不带「上下文」字样，悬停看用量和比例。
// 超过阈值时圆环变红、后面跟「建议压缩」，点它复制命令；标题行放不下时只留红圆环（点圆环同样复制）。已结束的会话不显示。
export function CtxBadge({ s }: { s: Session }) {
  const c = s.state !== 'ended' ? ctxLoad(s) : null
  if (!c) return null
  // 上下文超限（R-665）已由 StuckTag 标出，这里只留圆环，不再重复「建议压缩」
  if (c.level !== 'high' || stuckOf(s) === 'context') {
    return (
      <Tip content={<CompactTip s={s} />}>
        <span className={cx('inline-flex shrink-0', ctxColor(c))} aria-label={ctxTip(c)}>
          <CtxRing c={c} />
        </span>
      </Tip>
    )
  }
  return (
    <Tip content={<CompactTip s={s} />}>
      <button
        type="button"
        onClick={(e) => {
          e.stopPropagation()
          void copyCompact(s)
        }}
        onKeyDown={(e) => e.stopPropagation()}
        className="-mx-1 inline-flex shrink-0 items-center gap-1 rounded-full px-1 py-px text-danger transition hover:bg-danger-soft"
        aria-label={t.session.compactLine(wan(c.used))}
      >
        <CtxRing c={c} />
        <span className="text-[11.5px] leading-4 font-medium whitespace-nowrap @max-[15.5rem]:hidden">{t.session.compact}</span>
      </button>
    </Tip>
  )
}

// useEndAndNewSession：上下文快满时的「结束并开新会话」动作（R-640）：
// 若当前会话可停下则发出停下提醒（写交接并下线），同时打开「新建会话」抽屉并预填项目、身份、工具与设备。
export function useEndAndNewSession() {
  const stop = useStopSession()
  const { openNewSession } = useCommand()
  return (s: Session) => {
    if (canStop(s)) stop(s, sessionTitle(s))
    openNewSession({
      projectId: s.project_id || undefined,
      role: s.role || 'dev',
      tool: s.tool === 'agy' || s.tool === 'codex' || s.tool === 'claude' ? s.tool : 'agy',
      device: s.device_id || undefined,
    })
  }
}

// CompactRow：会话面板顶部的一行上下文快满提醒，给出「复制压缩命令」与「结束并开新会话」两个动作（R-224 / R-640）。
export function CompactRow({ s }: { s: Session }) {
  const endAndNew = useEndAndNewSession()
  const c = s.state !== 'ended' ? ctxLoad(s) : null
  if (!c || c.level !== 'high') return null
  const cmd = compactCommand(s)
  return (
    <div className="flex flex-wrap items-center gap-2.5 rounded-xl bg-danger-soft px-3 py-2">
      <CtxRing c={c} className="text-danger" />
      <div className="min-w-0 flex-1">
        <div className="text-[13px] font-medium text-danger">{t.session.compactLine(wan(c.used))}</div>
        <Tip truncated content={cmd}>
          <code className="block truncate font-mono text-[11.5px] text-fg-2">{cmd}</code>
        </Tip>
      </div>
      <div className="flex shrink-0 items-center gap-1.5">
        <Button size="sm" variant="ghost" onClick={() => void copyCompact(s)}>
          <Copy className="size-3.5" />
          {t.session.compactCopy}
        </Button>
        <Button size="sm" variant="ghost" onClick={() => endAndNew(s)}>
          <Plus className="size-3.5" />
          {t.session.endAndNew}
        </Button>
      </div>
    </div>
  )
}

// ---------- 待命超时（R-229） ----------

// 开发会话待命超过项目设置的时长、手上没有排给它的需求：Hub 记下 idle_at（明确记录，不在网页上猜）。
const idleOf = (s: Session) => (s.idle_at && s.role === 'dev' && s.state !== 'ended' ? s.idle_at : '')

// IdleTag：泳道状态标后面的「待命超时 · 建议收尾」；窄处只留沙漏。
export function IdleTag({ s }: { s: Session }) {
  if (!idleOf(s)) return null
  return (
    <Tip content={t.session.idleTip}>
      <span className="inline-flex shrink-0 items-center gap-1 text-[11.5px] leading-4 font-medium whitespace-nowrap text-wait" aria-label={t.session.idle}>
        <TimerOff className="size-3.5" />
        <span className="@max-[12rem]:hidden">{t.session.idle}</span>
      </span>
    </Tip>
  )
}

// IdleRow：会话面板顶部一行「待命超时、没有排给它的需求 · 建议收尾」，右侧是标记时间。
export function IdleRow({ s, now }: { s: Session; now: number }) {
  if (!idleOf(s)) return null
  return (
    <div className="flex items-start gap-2.5 rounded-xl bg-wait-soft px-3 py-2">
      <TimerOff className="mt-0.5 size-4 shrink-0 text-wait" />
      <div className="min-w-0 flex-1">
        <div className="flex items-baseline gap-2">
          <span className="min-w-0 flex-1 text-[13px] font-medium text-wait">{t.session.idleLine}</span>
          <span className="shrink-0 text-[11.5px] text-fg-3 tabular">{t.session.idleSince(relTime(s.idle_at, now))}</span>
        </div>
        <div className="text-[12px] leading-relaxed text-fg-2">{t.session.idleTip}</div>
      </div>
    </div>
  )
}

// ---------- 无进展 / 上下文超限（R-665、R-679） ----------

// 纸鸢巡查时记下 stuck_kind / stuck_at（明确记录，不在网页上猜）；会话恢复后后端清空，标记随之消失。
// idle：主调度、主助理既没在运行也没待命；stalled：进行中需求的处理会话无进展（stuck_at 是无进展的起点）；context：上下文超限；
// silent：运行中却连续 20 分钟没有任何事件（stuck_at 是最后一个事件的时间，R-714）。
export type StuckKind = '' | 'idle' | 'context' | 'stalled' | 'silent'
export const stuckOf = (s: Session): StuckKind =>
  s.state !== 'ended' && (s.stuck_kind === 'idle' || s.stuck_kind === 'context' || s.stuck_kind === 'stalled' || s.stuck_kind === 'silent') ? s.stuck_kind : ''

// stuckSince：无进展从什么时候算——stalled 取记下的起点，silent 取最后一个事件的时间，idle 取状态起点。
export const stuckSince = (s: Session) => ((stuckOf(s) === 'stalled' || stuckOf(s) === 'silent') && s.stuck_at ? s.stuck_at : s.state_since)

// silentTail：担任身份的会话（主调度、主助理、开发、评审、顾问）纸鸢已发提醒；轻接入、无身份的只标出（D-14348，与后端 silentNotified 一致）。
export const silentTail = (s: Session) =>
  ['pm', 'aide', 'dev', 'reviewer', 'advisor'].includes(s.role ?? '') ? t.session.stuck.silentTold : t.session.stuck.silentUntold

// silentTool：运行中无活动时，最后一个事件是还没结束的工具调用（主线程最近一次工具调用就是最后一个事件）则返回它的简述（R-714）。
export function silentTool(s: Session): string {
  if (stuckOf(s) !== 'silent' || !s.last_tool || !s.last_tool_at || !s.stuck_at) return ''
  return Math.abs(Date.parse(s.last_tool_at) - Date.parse(s.stuck_at)) < 1000 ? s.last_tool : ''
}

// stalledCodes：会话名下进行中的需求编号（无进展提醒里写「R-x 未推进」）。
export const stalledCodes = (s: Session) =>
  (s.requirements ?? [])
    .filter((r) => r.status === 'in_progress')
    .map((r) => r.code)
    .join('、') || BLANK

// stuckTip：悬停与会话面板共用的一句事实。
export function stuckTip(s: Session, now: number): string {
  const at = absTime(s.stuck_at, now)
  const kind = stuckOf(s)
  if (kind === 'context') return t.session.stuck.contextTip(wan(s.context_tokens ?? 0), wan(s.context_max ?? 0), at)
  if (kind === 'stalled') return t.session.stuck.stalledTip(stalledCodes(s))
  if (kind === 'silent') {
    const dur = duration(stuckSince(s), now)
    const tool = silentTool(s)
    return (tool ? t.session.stuck.silentToolTip(tool, dur) : t.session.stuck.silentTip(dur)) + silentTail(s)
  }
  return t.session.stuck.idleTip(duration(s.state_since, now), at)
}

// StuckTag：泳道与会话列表上的「无进展 12 分钟」「无活动 23 分钟」「上下文超限」标记，醒目底色；窄处只留图标。
export function StuckTag({ s, now }: { s: Session; now: number }) {
  const kind = stuckOf(s)
  if (!kind) return null
  const ctx = kind === 'context'
  const dur = duration(stuckSince(s), now)
  const label = ctx ? t.session.stuck.context : kind === 'silent' ? t.session.stuck.silentFor(dur) : t.session.stuck.noProgressFor(dur)
  const Icon = ctx ? TriangleAlert : Hourglass
  return (
    <Tip content={stuckTip(s, now)}>
      <span
        data-stuck={kind}
        className={cx(
          'inline-flex shrink-0 items-center gap-1 rounded-full px-1.5 py-px text-[11.5px] leading-4 font-medium whitespace-nowrap',
          ctx ? 'bg-danger-soft text-danger' : 'bg-wait-soft text-wait',
        )}
        aria-label={label}
      >
        <Icon className="size-3 shrink-0" />
        <span className="@max-[10rem]:hidden">{label}</span>
      </span>
    </Tip>
  )
}

// ---------- 空等下线（R-272、R-436） ----------

// 会话连续空等累计超过配置时长：Hub 记下 offline_at（明确记录）；有身份会话保留身份等接任，轻接入/无身份会话待下次激活或接班。
// 停下（R-291）：用户让会话停下后先是「停下中」（stopped_at），写完交接或结束本轮不再待命时才记 offline_at。
export const isMemberRole = (role?: string) => !!role && role !== 'lite'
export const offlineOf = (s: Session) => (s.offline_at ? s.offline_at : '')
export const stoppingOf = (s: Session) => (s.stopped_at && !s.offline_at ? s.stopped_at : '')

export const takeoverCommand = (role: string) => `ks takeover ${role}`

// OfflineTag：泳道状态标后面的「已下线」；窄处只留图标。
export function OfflineTag({ s }: { s: Session }) {
  if (stoppingOf(s))
    return (
      <Tip content={t.stop.stoppingTip}>
        <span className="inline-flex shrink-0 items-center gap-1 text-[11.5px] leading-4 font-medium whitespace-nowrap text-wait" aria-label={t.stop.stopping}>
          <Hand className="size-3.5" />
          <span className="@max-[12rem]:hidden">{t.stop.stopping}</span>
        </span>
      </Tip>
    )
  if (!offlineOf(s)) return null
  const member = isMemberRole(s.role)
  const tip = s.stopped_at ? (member ? t.stop.offlineTip : t.stop.offlineTipPlain) : member ? t.session.offlineTip : t.session.offlineTipPlain
  return (
    <Tip content={tip}>
      <span className="inline-flex shrink-0 items-center gap-1 text-[11.5px] leading-4 font-medium whitespace-nowrap text-fg-3" aria-label={t.session.offline}>
        <PowerOff className="size-3.5" />
        <span className="@max-[12rem]:hidden">{t.session.offline}</span>
      </span>
    </Tip>
  )
}

// OfflineCmd：接任命令 + 复制按钮。
export function OfflineCmd({ role }: { role: string }) {
  const cmd = takeoverCommand(role)
  return (
    <div className="flex items-center gap-1.5">
      <code className="min-w-0 flex-1 truncate rounded-md bg-surface px-2 py-1.5 font-mono text-[12px] text-fg">{cmd}</code>
      <Button size="sm" variant="ghost" onClick={async () => (await copyText(cmd)) && toast.success(t.common.copied)}>
        <Copy className="size-3.5" />
        {t.handoff.copyCmd}
      </Button>
    </div>
  )
}

// OfflineRow：会话面板顶部一行下线状态；有身份会话展示交接与接任命令，轻接入 / 无身份不展示接任命令（R-436）。
export function OfflineRow({ s, now, handed }: { s: Session; now: number; handed: boolean }) {
  if (!offlineOf(s)) return null
  const member = isMemberRole(s.role)
  return (
    <div className="flex items-start gap-2.5 rounded-xl bg-sunken px-3 py-2.5">
      <PowerOff className="mt-0.5 size-4 shrink-0 text-fg-2" />
      <div className="min-w-0 flex-1 space-y-1.5">
        <div className="flex items-baseline gap-2">
          <span className="min-w-0 flex-1 text-[13px] font-medium text-fg">{member ? t.session.offlineLine(s.role) : t.session.offlineLinePlain}</span>
          <span className="shrink-0 text-[11.5px] text-fg-3 tabular">{t.session.offlineSince(relTime(s.offline_at, now))}</span>
        </div>
        <div className="text-[12px] leading-relaxed text-fg-2">
          {member ? (
            <>
              {t.session.offlineTip}
              {!handed && <span className="text-wait">{'。' + t.session.offlineNoHandoff}</span>}
            </>
          ) : (
            t.session.offlineTipPlain
          )}
        </div>
        {member && <OfflineCmd role={s.role} />}
      </div>
    </div>
  )
}

// ---------- 交接 ----------

type HandoffOut = { command: string; waiting: number }

// useRequestHandoff：请会话交接——纸鸢通知它写 handoff_write，返回新会话接任的命令（复制到剪贴板）。
export function useRequestHandoff() {
  const qc = useQueryClient()
  return async (s: Session) => {
    try {
      const out = (await unwrap(api.POST('/api/sessions/{key}/handoff', { params: { path: { key: s.key } } }))) as HandoffOut
      void qc.invalidateQueries({ queryKey: ['sessions'] })
      const copied = await copyText(out.command)
      toast.success(out.waiting ? t.handoff.askedWait(out.waiting) : t.handoff.asked, { description: copied ? t.handoff.copiedCmd(out.command) : t.handoff.runCmd(out.command) })
      return out
    } catch (e) {
      toast.error(errMsg(e, t.fail.compact))
      return undefined
    }
  }
}

export const canHandoff = (s: Session) => isMemberRole(s.role) && !!s.project_id && s.state !== 'ended' && !s.retired_at && !s.offline_at && !s.stopped_at

// ---------- 停下（R-291） ----------

// canStop：还没结束、没交接、没下线、没在停下中的会话可以停下（与后端 unstoppable 一致）。
export const canStop = (s: Session) => s.state !== 'ended' && s.state !== 'lost' && !s.retired_at && !s.offline_at && !s.stopped_at && !s.background

// ---------- 锁定在线（R-421） ----------

export { canKeepOnline, KEEP_ONLINE_PRESETS, keepOnlineActive } from '../lib/keepOnline'
import { keepOnlineActive } from '../lib/keepOnline'

// KeepOnlineTag：工作台泳道与会话列表上的锁定在线标记（单行不增高，窄处渐进折叠，悬停看完整截止时间）。
export function KeepOnlineTag({ s, now }: { s: Session; now: number }) {
  if (!keepOnlineActive(s, now)) return null
  const until = deadlineTime(s.keep_online_until, now)
  return (
    <Tip content={t.keepOnline.tip(until)}>
      <span
        data-keep-online
        className="inline-flex max-w-[12.5rem] shrink-0 items-center gap-1 rounded-full bg-accent-soft px-1.5 py-px text-[11.5px] leading-4 font-medium whitespace-nowrap text-accent tabular"
        aria-label={t.keepOnline.tagUntil(until)}
      >
        <Lock className="size-3 shrink-0" />
        <span className="shrink-0 @max-[10rem]:hidden">{t.keepOnline.mark}</span>
        <span className="truncate opacity-85 @max-[13rem]:hidden dark:opacity-100">{t.keepOnline.until(until)}</span>
      </span>
    </Tip>
  )
}

export const StopIcon = Hand

// useStopSession：让会话停下。走全站撤销期（3 秒，D-1381），撤销期内不发提醒；到点后纸鸢送停下提醒。
export function useStopSession() {
  const qc = useQueryClient()
  return (s: Session, title: string) =>
    schedule(`stop:${s.key}`, {
      act: 'move',
      label: t.stop.act,
      subject: title,
      beacon: { method: 'POST', url: `/api/sessions/${encodeURIComponent(s.key)}/stop`, body: {} },
      commit: async () => {
        try {
          const out = (await unwrap(api.POST('/api/sessions/{key}/stop', { params: { path: { key: s.key } } }))) as { message: string }
          void qc.invalidateQueries({ queryKey: ['sessions'] })
          toast.success(t.stop.sent(title), { description: out.message })
          return true
        } catch (e) {
          toast.error(errMsg(e, t.fail.stopSession))
          return false
        }
      },
    })
}

export const HandoffIcon = ArrowRightLeft

export type Handoff = {
  id: string
  role: string
  from_session: string
  from_title: string
  status: 'requested' | 'written' | 'taken'
  doing: string
  agreements?: string
  caveats?: string
  waiting: string
  rules: string
  next: string
  notes: string
  requested_at?: string
  written_at?: string
  taken_by?: string
  taken_title?: string
  taken_at?: string
}

// HandoffCard：会话面板里的交接进度与内容（R-224）：等它写 → 已写好（复制接任命令）→ 已由谁接任；
// 内容按三栏列出（R-245：做到一半的事、口头约定、注意事项），老交接的旧栏目照样显示。
export function HandoffCard({ h, me }: { h: Handoff; me: string }) {
  const cmd = `ks takeover ${h.role}`
  const mine = h.from_session === me
  const head =
    h.status === 'requested' ? t.handoff.requested : h.status === 'written' ? t.handoff.written : mine ? t.handoff.taken(h.taken_title || h.taken_by || '') : t.handoff.takenFrom(h.from_title || h.from_session)
  const parts = (['doing', 'agreements', 'caveats', 'notes', 'waiting', 'rules', 'next'] as const).filter((k) => (h[k] ?? '').trim())
  return (
    <div className={cx('space-y-2.5 rounded-2xl border p-3.5', h.status === 'taken' ? 'border-line' : 'border-accent/40 bg-accent-soft/40')}>
      <div className="flex items-center gap-2">
        <HandoffIcon className={cx('size-4 shrink-0', h.status === 'taken' ? 'text-fg-3' : 'text-accent')} />
        <span className="min-w-0 flex-1 text-[13px] font-medium text-fg">{head}</span>
        {h.status === 'written' && mine && (
          <Button size="sm" variant="ghost" onClick={async () => (await copyText(cmd)) && toast.success(t.common.copied)}>
            <Copy className="size-3.5" />
            {t.handoff.copyCmd}
          </Button>
        )}
      </div>
      {h.status === 'written' && mine && <code className="block truncate rounded-lg bg-sunken px-2.5 py-1.5 font-mono text-[12px] text-fg">{cmd}</code>}
      {parts.length > 0 && (
        <dl className="space-y-1.5 text-[13px] leading-relaxed">
          {parts.map((k) => (
            <div key={k}>
              <dt className="text-xs text-fg-3">{t.handoff.sections[k]}</dt>
              <dd className="break-words whitespace-pre-wrap text-fg-2">{h[k]}</dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  )
}
