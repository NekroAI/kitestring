// 多点决策（R-112、R-433）的纯逻辑：默认选中、偏离推荐/拒绝判定、逐点附言规整与答复附言解析。
import { approvedOf } from './waiting.ts'

export type PointItemLike = {
  label?: string
  desc?: string
  recommended?: boolean
  verdict?: string
  image?: unknown
  prototype?: unknown
}

// hasVisualOptions：选项组里是否包含带效果图或原型的视觉选项。
export function hasVisualOptions(items?: readonly Pick<PointItemLike, 'image' | 'prototype'>[] | null): boolean {
  return Boolean(items?.some((o) => Boolean(o.image || o.prototype)))
}

// optionsGridClass：决策子点与 options 表达块共用的排版类名（无视觉项单列竖排，有视觉项窄屏 1 列、宽容器最多 2 列，批准/拒绝保持双列）。
export function optionsGridClass(items?: readonly Pick<PointItemLike, 'image' | 'prototype'>[] | null, opts?: { approval?: boolean }): string {
  if (opts?.approval) return 'grid grid-cols-2 gap-2'
  return hasVisualOptions(items) ? 'grid grid-cols-1 gap-2 @md:grid-cols-2' : 'grid grid-cols-1 gap-1.5'
}

export type PointBlockLike = {
  id?: string
  title?: string
  caption?: string
  approval?: boolean
  requirement?: string
  items?: PointItemLike[] | null
}

export type PointsDecisionLike = {
  approval?: boolean
  verdict?: string
  requirement_code?: string
  options?: string[] | null
  points?: PointBlockLike[] | null
  choices?: number[] | null
  point_notes?: string[] | null
  answer?: string
}

// pointReqCode：子点显式指向的需求编号（如 R-468）；未填或与顶层决策关联需求相同时返回空串（避免重复展示）。
export function pointReqCode(p: Pick<PointBlockLike, 'requirement'>, decisionReqCode?: string): string {
  const req = (p.requirement ?? '').trim().toUpperCase()
  if (!req) return ''
  const top = (decisionReqCode ?? '').trim().toUpperCase()
  if (top && req === top) return ''
  return req
}

// isApprovalReject：批准型子点当前是否选了「拒绝」。
export function isApprovalReject(p: PointBlockLike, pick: number): boolean {
  if (!p.approval || pick < 0) return false
  const item = p.items?.[pick]
  if (!item) return false
  if (item.verdict === 'rejected') return true
  if (item.verdict === 'approved') return false
  return pick === 1
}

// isPointDeviated：这一点的选择偏离了推荐（含批准型子点选了拒绝，或普通子点未选推荐项）。
export function isPointDeviated(p: PointBlockLike, pick: number): boolean {
  if (pick < 0) return false
  if (isApprovalReject(p, pick)) return true
  const items = p.items ?? []
  return items.some((o) => o.recommended) && !items[pick]?.recommended
}

// currentPicks：没动过的点默认选推荐（没有推荐时为 -1，要用户自己选）。
export function currentPicks(d: Pick<PointsDecisionLike, 'points'>, picks?: number[]): number[] {
  return (d.points ?? []).map((p, i) => picks?.[i] ?? (p.items ?? []).findIndex((o) => o.recommended))
}

// normalizePointNotes：规整逐点附言（去首尾空白，与 points 等长；全空返回 undefined，避免发送空数组）。
export function normalizePointNotes(count: number, notes?: string[]): string[] | undefined {
  if (count <= 0 || !notes?.length) return undefined
  const out = Array.from({ length: count }, (_, i) => (notes[i] ?? '').trim())
  return out.some(Boolean) ? out : undefined
}

// picksText：发送前遮罩与可提交判定的一行预览（批准 · 无身份 / 2 次 · 附言）。
export function picksText(d: Pick<PointsDecisionLike, 'approval' | 'points'>, picks: number[], note: string, approveLabel: string): string {
  const labels = (d.points ?? []).map((p, i) => p.items?.[picks[i]]?.label ?? '?').join(' / ')
  return [d.approval ? approveLabel : '', labels, note.trim()].filter(Boolean).join(' · ')
}

// pickedOf：单选/批准决策选了哪几个选项。批准类读 verdict（R-239）；选项类用 choices，没有时按答复开头的选项文字认。
export function pickedOf(d: PointsDecisionLike): Set<number> {
  const opts = d.options ?? []
  const ans = (d.answer || '').trim()
  const byAns = opts.findIndex((o) => !!o.trim() && ans.startsWith(o.trim()))
  const ok = approvedOf(d)
  return new Set(d.approval ? (ok === undefined ? [] : [ok ? 0 : 1]) : d.choices?.length ? d.choices : byAns >= 0 ? [byAns] : [])
}

// answerNote：答复里除去所选选项之外的整条附言。
// 兼容旧格式「按以下选择：\n1. 问题 → 选项\n附言：…」、新格式「按以下选择：\n1. 问题 → 选项（附言：…）\n附言：…」、
// 整体拒绝「拒绝：…」、以及普通单选「选项；附言」。
export function answerNote(d: PointsDecisionLike): string {
  const ans = (d.answer || '').trim()
  if (!ans) return ''
  if (d.points?.length) {
    if (/^(批准，)?按以下选择：/.test(ans)) {
      const i = ans.lastIndexOf('\n附言：')
      return i >= 0 ? ans.slice(i + 4).trim() : ''
    }
    return ans.replace(/^(批准|拒绝)[：:]?/, '').trim()
  }
  const opts = d.options ?? []
  const hit = [...pickedOf(d)].map((i) => opts[i]?.trim() ?? '').find((o) => o && ans.startsWith(o))
  if (hit) return ans.slice(hit.length).replace(/^[；;：:，,\s]+/, '').trim()
  return ans
}

// pointNoteAt：读取第 i 个子点的附言（只认明确存下的 point_notes 字段）。
export function pointNoteAt(d: Pick<PointsDecisionLike, 'point_notes'>, i: number): string {
  return (d.point_notes?.[i] ?? '').trim()
}

// hasStructuredPointsAnswer：这条多点决策是否已经以结构化形式作答（逐点 choices 或整条拒绝），
// 用于只读展示决定直接渲染 DecisionOutcome + 整条附言，避免重复渲染原始「按以下选择：…」正文。
export function hasStructuredPointsAnswer(d: PointsDecisionLike): boolean {
  if (!d.points?.length) return false
  return Boolean(d.choices?.length) || (Boolean(d.approval) && approvedOf(d) === false)
}
