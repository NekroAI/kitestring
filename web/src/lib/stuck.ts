// 会话无进展 / 上下文超限（R-665、R-679）：纸鸢托管的会话（纸鸢开的 agy / Codex）没有终端可回，提醒写纸鸢上能做的。
import { zh } from '../i18n/zh.ts'

export type StuckSessionLike = { tool: string; auto_started?: boolean; launch_mode?: string }

// isManagedSession：与后端 isManagedSession 一致。Rex 终端里开的会话是原生终端会话，不托管；运行方式为空的旧记录按 acp / exec 处理。
export const isManagedSession = (s: StuckSessionLike) =>
  !!s.auto_started && (s.tool === 'agy' || s.tool === 'codex') && (s.launch_mode === undefined || s.launch_mode === '' || s.launch_mode === 'exec' || s.launch_mode === 'acp')

// stuckIdleLine：主调度、主助理自己停下（R-679，原「长时间空闲」）时会话详情顶部的提醒条，按会话类型写能做的事。
export function stuckIdleLine(s: StuckSessionLike, dur: string, at: string, t = zh): string {
  if (!isManagedSession(s)) return t.session.stuck.idleLine(dur, at)
  // 托管 Codex（codex exec）未待命时消息送不进去，不写「发消息让会话继续」（R-678）
  return (s.tool === 'codex' ? t.session.stuck.idleLineManagedCodex : t.session.stuck.idleLineManaged)(dur, at)
}

// stalledLine：进行中需求的处理会话无进展（R-679）时会话详情顶部的提醒条，按会话类型写能做的事。
export function stalledLine(s: StuckSessionLike, dur: string, codes: string, t = zh): string {
  if (!isManagedSession(s)) return t.session.stuck.stalledLine(dur, codes)
  return (s.tool === 'codex' ? t.session.stuck.stalledLineManagedCodex : t.session.stuck.stalledLineManaged)(dur, codes)
}

// 需求上的无进展记录（R-679，后端 store.ReqStall）。
export type StallLike = { session: string; name: string; project_name?: string; why: string; since: string; recovered_at?: string; muted_by?: string; mute_reason?: string }

// stallShowing：需求进行中、有未恢复的无进展记录时显示「无进展」；恢复后 10 分钟内显示「已恢复」。
export function stallShowing(status: string, st: StallLike | undefined | null, now: number): '' | 'stalled' | 'recovered' {
  if (!st || status !== 'in_progress') return ''
  if (!st.recovered_at) return 'stalled'
  const at = Date.parse(st.recovered_at)
  return !Number.isNaN(at) && now - at < 10 * 60_000 ? 'recovered' : ''
}

// stallText：需求页、工作台需求进展上「哪个会话、停了多久、停在哪」的一句；跨项目时写会话所在项目；暂停了提醒的补一句。
export function stallText(st: StallLike, dur: string, roleName: (r: string) => string, t = zh): string {
  const why = t.own.stalledWhy[st.why] ?? t.own.stalledWhy.reply
  const line = st.project_name ? t.own.stalledCross(st.name, st.project_name, dur, why) : t.own.stalled(st.name, dur, why)
  return st.muted_by && st.mute_reason ? `${line}。${t.own.stalledMuted(roleName(st.muted_by), st.mute_reason)}` : line
}
