// 会话长时间空闲 / 上下文超限（R-665）：纸鸢托管的会话（纸鸢开的 agy / Codex）没有终端可回，提醒写纸鸢上能做的。
import { zh } from '../i18n/zh.ts'

export type StuckSessionLike = { tool: string; auto_started?: boolean }

// isManagedSession：与后端 isManagedSession 一致。
export const isManagedSession = (s: StuckSessionLike) => !!s.auto_started && (s.tool === 'agy' || s.tool === 'codex')

// stuckIdleLine：会话详情顶部「长时间空闲」提醒条，按会话类型写能做的事。
export function stuckIdleLine(s: StuckSessionLike, dur: string, at: string, t = zh): string {
  if (!isManagedSession(s)) return t.session.stuck.idleLine(dur, at)
  // 托管 Codex（codex exec）未待命时消息送不进去，不写「发消息让会话继续」（R-678）
  return (s.tool === 'codex' ? t.session.stuck.idleLineManagedCodex : t.session.stuck.idleLineManaged)(dur, at)
}
